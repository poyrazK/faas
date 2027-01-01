// Deployments list/get commands. Two top-level subcommands dispatched
// from main.go (cases `dispatchDeployments` and `dispatchDeployment`).
//
// Design notes (kept short so the handlers stay under the 50-line cap):
//
//   - `gregale deployments` lists a single page (50 rows by default) so
//     the customer sees what just shipped without thinking about
//     pagination. `--limit N` and `--before CURSOR` thread through to
//     the API; `--cursor` aliases `--before`, and `--all` uses bounded
//     traversal with repeated-cursor detection.
//
//   - JSON output for the list path is the *envelope* ({items,next_before})
//     rather than NDJSON per record. This is a deliberate break from
//     the apps/crons/keys convention; the endpoint is paginated and
//     dropping next_before is worse for automation. The singular
//     `gregale deployment <id>` JSON path is the dotted envelope object
//     (one indented JSON object), matching AccountResponse / AppResponse.
//
//   - `gregale deployment <id>` validates the 32-hex shape locally so
//     `--json` users get `validation_failed` instead of a 404. The
//     server enforces the same shape.
//
// Field set tracks pkg/api/dto.go:86 DeploymentResponse verbatim; update
// the human table when the DTO grows (e.g. commit_sha when function
// runners land). The OpenAPI example block is currently stale against
// the DTO; spec cleanup is a separate PR.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
)

// deploymentIDPattern enforces the 32-hex deployment id shape the API
// uses everywhere (DeploymentResponse.ID, also the path segment of
// /v1/deployments/{id} and the --deployment flag on `gregale logs`).
// Local validation lets the CLI return a fast validation_failed error
// instead of a 404 round-trip — UX §3.3 "first error is the right one".
var deploymentIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{32}$|^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// deploymentRowFmt is the human list-table column layout. Widths assume
// 32-hex deployment ids (32 chars), 32-hex app ids (32 chars), short
// status strings ("succeeded" / "failed" / "rolling_out"), and the
// app/function kind discriminator. If the DTO grows an id longer than
// 32 hex chars this layout has to shift; covered by
// TestRenderDeploymentRow pin on the column count.
const deploymentRowFmt = "%-32s %-32s %-12s %-10s %s\n"

// deploymentRowFmtWide extends the table with annotation columns
// (issue #977 / ADR-116). Layout:
//
//	id | app | status | kind | by | pr | tag | reason (40c) | created
//
// `by` is d.DeployedBy (max 16 chars rendered); `pr` is the PR
// number or "-"; `tag` is the closed-set enum (≤24 chars) or "-";
// `reason` is d.Reason truncated to 40 chars + "…" when over.
// `--wide` (`-w`) toggles this layout in cmdDeployments; the default
// table stays the old 5-column shape so existing scripts / dashboard
// scrapers don't break.
const deploymentRowFmtWide = "%-32s %-6s %-32s %-12s %-10s %-16s %-6s %-24s %-41s %s\n"

// renderDeploymentRow writes one deployment row to w. The fmt.Printf
// inside writes to os.Stdout by default; tests that need the rendered
// row in a buffer must use the osStdout package seam (see
// commands_test.go for the equivalent helper). The Fprintf return is
// intentionally discarded: writer failures (closed pipe, broken TTY)
// are unrecoverable here, matching writeStatus / output.go's convention.
// renderDeploymentHeader names the columns. Only a terminal gets it:
// scripts scrape the headerless table (prod 2026-11-19: `release list`
// printed two unlabeled 32-hex columns and no version, so the app ID read as
// a second deployment ID).
func renderDeploymentHeader(w io.Writer, wide bool) {
	if wide {
		_, _ = fmt.Fprintf(w, deploymentRowFmtWide, "DEPLOYMENT", "REV", "APP ID", "STATUS", "KIND", "BY", "PR", "TAG", "REASON", "CREATED")
		return
	}
	_, _ = fmt.Fprintf(w, deploymentRowFmt, "DEPLOYMENT", "APP ID", "STATUS", "KIND", "CREATED")
}

func renderDeploymentRow(w io.Writer, d api.DeploymentResponse) {
	_, _ = fmt.Fprintf(w, deploymentRowFmt, d.ID, d.AppID, d.Status, d.Kind, d.CreatedAt)
}

// renderDeploymentRowWide writes one deployment row using the wide
// annotation layout. Empty annotation fields render as "-" so columns
// stay aligned (a `-` dash, not a space) — the pr_number cell is
// "-" for the common push-to-main path where the column is NULL.
func renderDeploymentRowWide(w io.Writer, d api.DeploymentResponse) {
	by := d.DeployedBy
	if by == "" {
		by = "-"
	}
	pr := "-"
	if d.PRNumber > 0 {
		pr = fmt.Sprintf("%d", d.PRNumber)
	}
	tag := d.Tag
	if tag == "" {
		tag = "-"
	}
	// Reason column also gets the dash treatment so a mixed fleet
	// (some pre-feature rows, some with annotations) lines up in
	// the terminal. truncateReason already handles ""→""; we map
	// that to "-" here so the column is visually present.
	reason := truncateReason(d.Reason, 40)
	if reason == "" {
		reason = "-"
	}
	// ADR-198: the revision is what rollback --to and deploys show take;
	// without it the list gave no way to map vN to a row.
	revision := "-"
	if d.Revision > 0 {
		revision = fmt.Sprintf("v%d", d.Revision)
	}
	_, _ = fmt.Fprintf(w, deploymentRowFmtWide,
		d.ID, revision, d.AppID, d.Status, d.Kind, by, pr, tag, reason, d.CreatedAt)
}

// truncateReason returns s truncated to max runes with "…" appended
// when the input is longer. Empty string returns "" (the caller
// renders "-" elsewhere). Operates on runes (not bytes) so a multi-
// byte reason isn't sliced mid-character.
func truncateReason(s string, max int) string {
	if s == "" {
		return s
	}
	runes := []rune(s)
	if len(runes) <= max {
		return s
	}
	return string(runes[:max]) + "…"
}

// cmdDeployments implements `gregale deployments [--app SLUG] [--limit N] [--before C] [--all]`
// and the `exclude` subcommand family
// (`gregale deployments exclude clear --slug=... [--project-slug=...]`).
// Mirrors cmdApps (commands.go:251) except pagination is exposed.
// Wire shape: GET /v1/deployments (paginated; cursor=before, limit=limit),
// GET /v1/apps/{slug}/deployments for --app, and DELETE
// /v1/projects/{slug}/exclusions/{slug} (ADR-124 code-review fix #2
// escape hatch).
func cmdDeployments(args []string) int {
	// Subcommand dispatch — must run BEFORE flag parsing or the
	// FlagSet chokes on the unrecognised "exclude" verb.
	if len(args) > 0 {
		switch args[0] {
		case "alias":
			return cmdDeploymentAliases(args[1:])
		case "exclude":
			return cmdDeploymentsExclude(args[1:])
		}
	}
	fs := newFlagSet("deployments", flag.ContinueOnError)
	app := fs.String("app", "", "app slug (use app-scoped deployment history)")
	limit := fs.Int("limit", 50, "page size (1-200)")
	before := fs.String("before", "", "opaque pagination cursor (alias for --cursor)")
	fs.StringVar(before, "cursor", "", "start after the cursor from a prior page")
	failedOnly := fs.Bool("failed-only", false, "show only failed deployments from fetched history")
	all := fs.Bool("all", false, "walk every page using --limit and --cursor")
	// Issue #977 / ADR-116: --wide / -w toggles the annotation columns
	// (by / pr / tag / reason). Default stays the old 5-column shape so
	// existing scripts / dashboard scrapers don't break. Single-letter
	// `-w` because the human-viewable "wide" output is a daily-driver
	// for ops; matches the awk-flavoured shape other CLI list commands
	// use (e.g. `kubectl get pods -w` watch flag — semantically
	// different but the user mental model is "show me more").
	wide := fs.Bool("wide", false, "include the revision (vN) and annotation columns (by / pr / tag / reason)")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	// Other app commands take the slug positionally; `deployments h14-py`
	// answered with bare usage (Hunt 14 H14-63).
	positional, mergeErr := mergeAppFlag(fs.Args(), *app, 1)
	if mergeErr != nil || len(positional) > 1 {
		PrintUsage(os.Stderr, "usage: gregale release list [SLUG | --app SLUG] [--limit N] [--cursor CURSOR] [--all] [--wide] [--failed-only]", "deployments")
		return 1
	}
	if len(positional) == 1 {
		*app = positional[0]
	}
	if err := validateCLILimit("limit", *limit, 200); err != nil {
		PrintUsage(os.Stderr, "usage: gregale release list --limit N (1 <= N <= 200)", "deployments")
		return 1
	}
	resolvedApp, resolveErr := resolveAppFlagOrContext(*app)
	if resolveErr == nil {
		*app = resolvedApp
	} else if !errors.Is(resolveErr, errProjectContextNotFound) && !linkedProjectOnlyHere() {
		// A checkout linked to a whole project names no one app, like an
		// unlinked one: list the account's releases. It failed "project has
		// multiple or no workloads" in every Compose checkout (prod hunt r27).
		return printErr("Could not read local project context", resolveErr)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	var nextBefore string
	items, next, err := collectListPages(ctx, *before, *all, func(ctx context.Context, cursor string) ([]api.DeploymentResponse, string, error) {
		var page api.DeploymentListResponse
		var err error
		if *app != "" {
			page, err = client.ListAppDeployments(ctx, *app, cursor, *limit)
		} else {
			page, err = client.ListDeployments(ctx, cursor, *limit)
		}
		if err != nil {
			return nil, "", err
		}
		nextBefore = page.NextBefore
		continuation, err := page.Continuation(cursor)
		return page.Items, continuation, err
	})
	if *failedOnly {
		failed := make([]api.DeploymentResponse, 0)
		for _, deployment := range items {
			if deployment.Status == "failed" {
				failed = append(failed, deployment)
			}
		}
		items = failed
	}
	page := api.DeploymentListResponse{Items: items, NextBefore: nextBefore, NextCursor: next}
	if err != nil {
		return printErr("Could not list deployments", err)
	}
	if jsonOutput {
		// Envelope (not NDJSON) so `next_before` survives; see file header.
		if *all {
			return jsonOut(writeNDJSON(items))
		}
		return jsonOut(writeJSON(page))
	}
	if *failedOnly {
		return renderFailedDeploymentHistory(page, *app, *limit, *wide)
	}
	if len(page.Items) == 0 {
		target := "deployments in the selected account"
		nextCommand := recoveryCLI() + " release list"
		if *app != "" {
			target = "deployments for app " + *app
			nextCommand += " --app " + recoveryArgument(*app)
		}
		if *before == "" {
			if *app != "" {
				nextCommand = recoveryCLI() + " app " + recoveryArgument(*app)
			} else {
				nextCommand = recoveryCLI() + " app list"
			}
		}
		if *before == "" && next == "" {
			_, _ = fmt.Fprintln(osStdout, "No deployments yet.")
		}
		printEmptyResult(target, "starting cursor="+*before+" (blank starts at newest)", nextCommand)
		if *before != "" {
			_, _ = fmt.Fprintln(osStdout, "This page is empty; it does not mean deployment history is empty. The next command starts at the newest page.")
		}
		if page.NextCursor != "" {
			_, _ = fmt.Fprintf(osStdout, "... more — pass --cursor %s\n", page.NextCursor)
		}
		return 0
	}
	parked := parkedAppsForDeployments(ctx, client, *app, page.Items)
	if stdoutIsTTY() {
		renderDeploymentHeader(osStdout, *wide)
	}
	serving := servingReleaseApps(page.Items)
	for _, d := range page.Items {
		d.Status = listedReleaseStatus(d)
		if d.Status == "live" && d.TrafficPercent == 0 && serving[d.AppID] {
			d.Status = "standby"
		}
		if parkedApp, ok := parked[d.ID]; ok && parkedApp.ID == d.AppID {
			d.Status = parkedReleaseStatus(d.Status)
		}
		if *wide {
			renderDeploymentRowWide(osStdout, d)
		} else {
			renderDeploymentRow(osStdout, d)
		}
	}
	if page.NextCursor != "" {
		_, _ = fmt.Fprintf(osStdout, "... more — pass --cursor %s\n", page.NextCursor)
	}
	for _, parkedApp := range orderedParkedApps(page.Items, parked) {
		writeParkedNotice(osStdout, parkedApp)
	}
	return 0
}

// parkedAppsForDeployments maps the live deployments in items that their app
// is parked on to that app. A live release of a parked app was listed as
// plain "live" while callers got timeouts (2026-11-12 agent feedback). The
// lookup is best effort: on error the list renders as before.
func parkedAppsForDeployments(ctx context.Context, client *Client, appSlug string, items []api.DeploymentResponse) map[string]api.AppResponse {
	hasLive := false
	for _, d := range items {
		if d.Status == "live" {
			hasLive = true
			break
		}
	}
	if !hasLive {
		return nil
	}
	var apps []api.AppResponse
	if appSlug != "" {
		app, err := client.GetApp(ctx, appSlug)
		if err != nil {
			return nil
		}
		apps = []api.AppResponse{app}
	} else {
		listed, err := client.ListApps(ctx)
		if err != nil {
			return nil
		}
		apps = listed
	}
	out := make(map[string]api.AppResponse)
	for _, app := range apps {
		if id := parkedDeploymentID(app); id != "" {
			out[id] = app
		}
	}
	return out
}

// orderedParkedApps lists each parked app once, in row order.
func orderedParkedApps(items []api.DeploymentResponse, parked map[string]api.AppResponse) []api.AppResponse {
	var out []api.AppResponse
	seen := make(map[string]bool)
	for _, d := range items {
		app, ok := parked[d.ID]
		if !ok || app.ID != d.AppID || d.Status != "live" || seen[app.ID] {
			continue
		}
		seen[app.ID] = true
		out = append(out, app)
	}
	return out
}

// cmdDeploymentsExclude dispatches the `exclude` verb family.
// Today: `clear` (ADR-124 code-review fix #2 escape hatch — drop a
// stale persisted exclusion that no longer exists in the repo).
// Future: `list` (render the persisted exclusion table for a project)
// lands here when the dashboard drill-down needs a CLI sibling.
func cmdDeploymentsExclude(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale release list exclude clear --slug=NAME [--project-slug=SLUG]", "deployments exclude")
		return 1
	}
	switch args[0] {
	case "clear":
		return cmdDeploymentsExcludeClear(args[1:])
	default:
		PrintUsage(os.Stderr, "usage: gregale release list exclude clear --slug=NAME [--project-slug=SLUG]", "deployments exclude")
		return 1
	}
}

// cmdDeploymentsExcludeClear implements
// `gregale deployments exclude clear --slug=NAME [--project-slug=SLUG]`.
// ADR-124 code-review fix #2 — escape hatch for operators locked
// out by a stale persisted exclusion (workload renamed or deleted
// in the repo). Without this command, the only option was psql +
// hand-DELETE; the CLI surface is the operator-grade path. The
// server responds 404 when no row matches (already cleared), so
// the command is idempotent and safe to re-run.
//
// --project-slug defaults to the slug carried in FAAS_PROJECT_SLUG
// (the same default every other gregale subcommand uses); the
// optional flag is here for shell scripts that batch-clear across
// projects without env-mutating each iteration.
func cmdDeploymentsExcludeClear(args []string) int {
	fs := newFlagSet("deployments exclude clear", flag.ContinueOnError)
	slug := fs.String("slug", "", "lowercase workload slug to clear from deployment_scope_exclusions (required)")
	projectSlug := fs.String("project-slug", "", "project slug (defaults to FAAS_PROJECT_SLUG env)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	if *slug == "" {
		PrintUsage(os.Stderr, "usage: gregale release list exclude clear --slug=NAME [--project-slug=SLUG]", "deployments exclude")
		return 1
	}
	if *projectSlug == "" {
		*projectSlug = os.Getenv("FAAS_PROJECT_SLUG")
	}
	if *projectSlug == "" {
		PrintUsage(os.Stderr, "usage: gregale release list exclude clear --slug=NAME --project-slug=SLUG (or set FAAS_PROJECT_SLUG)", "deployments exclude")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	// Normalise to lowercase — the schema's CHECK slug = lower(slug)
	// rejects mixed case, and the server's lookup is case-folded too.
	*slug = strings.ToLower(strings.TrimSpace(*slug))
	*projectSlug = strings.ToLower(strings.TrimSpace(*projectSlug))
	if err := client.DeleteDeploymentScopeExclusion(ctx, *projectSlug, *slug); err != nil {
		// 404 is fine — already cleared is the same observable end state.
		// Server returns Problem{Code: "scope_exclusion_not_found"} wrapped
		// in *APIError; branch on the code via errors.As so the same
		// surface handles both transports (HTTP 404 + any future
		// local-cache miss with the same code).
		var apiErr *api.APIError
		if errors.As(err, &apiErr) && apiErr.Problem.Code == "scope_exclusion_not_found" {
			_, _ = fmt.Fprintf(osStdout, "no persisted exclusion for %q in project %q (already clear)\n", *slug, *projectSlug)
			return 0
		}
		return printErr("Could not clear deployment exclusion", err)
	}
	_, _ = fmt.Fprintf(osStdout, "cleared persisted exclusion: project=%q slug=%q\n", *projectSlug, *slug)
	return 0
}

// cmdDeployment dispatches deployment inspection and lifecycle commands.
func cmdDeployment(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale deployment <id> [--show-scan] | gregale release runtime <id> [--target RELEASE_ID] | gregale release summary <id> --app SLUG | gregale release diff <id> [--against <id>] | gregale release notes <id> [--markdown] [--summary] | gregale release cause <id> [--open-revert [--commit SHA]] | gregale release migrations <id> [--check] | gregale release notes-delivery [--app SLUG] [--notify CHANNEL,...] | gregale release report [--app SLUG] [--days N] | gregale release visual-check [--app SLUG] [--pages /] | gregale release visual <id> [--accept] | gregale release timeline <id> | gregale release wait <id> [--rollout] [--progress] [--timeout SECONDS] | gregale deployment advance <id> --expected-step N | gregale deployment set-min-instances <id> --min N", "deployment")
		return 1
	}
	switch args[0] {
	case "verify":
		return cmdDeploymentCheckResponse(args[1:])
	case "retry-hold":
		return cmdDeploymentRetryHold(args[1:])
	case "runtime":
		return cmdDeploymentRuntime(args[1:])
	case "advance":
		return cmdDeploymentAdvance(args[1:])
	case "set-min-instances":
		return cmdDeploymentSetMinInstances(args[1:])
	case "summary":
		return cmdDeploymentSummary(args[1:])
	case "diff":
		return cmdDeploymentDiff(args[1:])
	case "notes":
		return cmdDeploymentNotes(args[1:])
	case "cause":
		return cmdDeploymentCause(args[1:])
	case "notes-delivery":
		return cmdDeploymentNotesDelivery(args[1:])
	case "migrations":
		return cmdDeploymentMigrations(args[1:])
	case "report":
		return cmdDeploymentReport(args[1:])
	case "visual-check":
		return cmdDeploymentVisualCheck(args[1:])
	case "visual":
		return cmdDeploymentVisual(args[1:])
	case "timeline":
		return cmdDeploymentTimeline(args[1:])
	case "diagnose":
		return cmdPromotionDiagnose(args[1:])
	case "repair":
		return cmdPromotionRepair(args[1:])
	case "submit-fix":
		return cmdPromotionSubmitFix(args[1:])
	case "verify-fix":
		return cmdPromotionVerifyFix(args[1:])
	case "event-recovery":
		return cmdReleaseEventRecovery(args[1:])
	case "event-check":
		return cmdReleaseEventHandlerCheck(args[1:])
	case "resolve":
		return cmdDeploymentResolve(args[1:])
	case "wait":
		return cmdDeploymentWait(args[1:])
	case subStatus:
		return cmdDeploymentStatus(args[1:])
	case "get":
		// inspect and deploy recovery hints print `deployment get <id>`;
		// it is the explicit spelling of the default read (H10-6).
		return cmdDeploymentGet(args[1:])
	}
	return cmdDeploymentGet(args)
}

// cmdDeploymentWait polls a deployment until it is live or terminal. With
// --rollout, a deployment must complete its rollout and take all traffic in
// the weighted default scope. --progress prints only lifecycle/rollout
// transitions in human mode; JSON remains a single terminal deployment row.
// It is intentionally a separate verb so CI callers do not have to reconstruct
// the platform's status vocabulary (or mistake an HTTP 200 for a successful
// deployment). --timeout is expressed in seconds to keep the GitHub Action
// input and CLI contract identical.
func cmdDeploymentWait(args []string) int {
	flags, pos := splitArgsForFlags(args, "progress", "rollout")
	fs := newFlagSet("deployment wait", flag.ContinueOnError)
	appFlag := fs.String("app", "", "app slug; needed for vN or latest outside a linked project")
	rollout := fs.Bool("rollout", false, "wait for a safe rollout to reach 100% traffic")
	progress := fs.Bool("progress", false, "print rollout transitions while waiting (human output only)")
	timeoutSeconds := secondsOrDurationFlag(fs, "timeout", defaultDeployWaitTimeoutSeconds, fmt.Sprintf("maximum wait (seconds or a duration such as 10m) (default %d)", defaultDeployWaitTimeoutSeconds))
	forFlag := fs.String("for", "", "wait for Ready, Progressing, RolledOut, or ProductionVerified")
	attempt := fs.String("attempt", "", "pin a promotion attempt when waiting for ProductionVerified")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if len(pos) != 1 || *timeoutSeconds <= 0 || !validDeploymentReadRef(pos[0]) {
		PrintUsage(os.Stderr, "usage: gregale release wait <id|vN|latest> [--app SLUG] [--rollout] [--progress] [--for CONDITION] [--attempt ID] [--timeout SECONDS]", "deployment")
		return 1
	}
	condition := strings.TrimSpace(*forFlag)
	production := condition == api.ConditionProductionVerified || condition == api.ConditionProductionVerified+"="+api.ConditionTrue
	if *attempt != "" && (!production || !api.ValidDeploymentAttemptID(*attempt)) {
		return printErr("Invalid wait options", fmt.Errorf("--attempt requires a promotion attempt ID and --for ProductionVerified"))
	}
	if *forFlag != "" {
		if *rollout || *progress {
			return printErr("Invalid wait options", fmt.Errorf("--for cannot be combined with --rollout or --progress"))
		}
		if production {
			return waitProductionVerification(*appFlag, pos[0], *attempt, time.Duration(*timeoutSeconds)*time.Second)
		}
		return waitDeploymentCondition(*appFlag, pos[0], *forFlag, time.Duration(*timeoutSeconds)*time.Second)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(*timeoutSeconds)*time.Second)
	defer cancel()
	// ADR-198 — resolve inside the command's own deadline so a slow lookup
	// is bounded by --timeout like every other call this command makes.
	resolvedID, resolveErr := resolveDeploymentReadArg(ctx, client, *appFlag, pos[0])
	if resolveErr != nil {
		return printErr("Could not resolve deployment", resolveErr)
	}
	pos[0] = resolvedID
	waitTarget := "live"
	if *rollout {
		waitTarget = "live and rollout-complete"
	}
	var progressState *deploymentProgressSnapshot
	var held rolloutHeldNotice
	transientFailures := 0

	for {
		d, getErr := client.GetDeployment(ctx, pos[0])
		if getErr != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return printErr("Deployment wait timed out", fmt.Errorf("deployment %s did not become %s within %ds", pos[0], waitTarget, *timeoutSeconds))
			}
			// A long wait outlives one dropped connection or gateway blip:
			// a rollout wait on prod exited after 84 s on a single
			// "connection reset by peer" (Hunt 14 H14-99).
			if transientDeploymentWaitError(getErr) && transientFailures < deploymentWaitTransientRetries {
				transientFailures++
				if transientFailures == 1 && !jsonOutput {
					_, _ = fmt.Fprintf(osStderr, "warning: could not reach Gregale (%v); still waiting\n", getErr)
				}
				if !sleepOrDone(ctx, 2*time.Second) {
					return printErr("Deployment wait timed out", fmt.Errorf("deployment %s did not become %s within %ds", pos[0], waitTarget, *timeoutSeconds))
				}
				continue
			}
			return printErr("Could not fetch deployment", getErr)
		}
		transientFailures = 0
		if *progress && !jsonOutput {
			progressState = renderDeploymentProgress(osStdout, d, progressState)
		}
		if *rollout && !jsonOutput {
			held.maybeWarn(osStderr, d, time.Now())
		}
		if isCompletedDeployment(d) {
			if d.Status != statusLive {
				if jsonOutput {
					_ = writeJSON(d)
				}
				detail := fmt.Sprintf("deployment %s reached terminal status %s: %s", d.ID, d.Status, d.Error)
				if d.ErrorCode != "" {
					return printErr("Deployment did not become live", &APIError{Problem: api.Problem{
						Status: 400, Code: d.ErrorCode, Title: "Deployment did not become live",
						Detail: detail, Hint: d.ErrorHint, Fix: d.ErrorFix, Why: d.ErrorWhy,
					}})
				}
				return printErr("Deployment did not become live", errors.New(detail))
			}
			if *rollout && d.RolloutState == rolloutStateAborted {
				if jsonOutput {
					_ = writeJSON(d)
				}
				reason := d.RolloutAbortedReason
				if reason == "" {
					reason = "the rollout was aborted"
				}
				if why := rolloutDecisionOfKind(d, api.RolloutDecisionAbort); why != "" {
					reason += " (" + why + ")"
				}
				return printErr("Safe rollout did not complete", fmt.Errorf("deployment %s stopped before 100%% traffic: %s", d.ID, reason))
			}
			// Named project environments route by release membership, so
			// their deployments can serve with a weight of zero.
			if !*rollout || (deploymentRolloutComplete(d) &&
				(trafficScope(d) != api.DefaultEnvScope || d.TrafficPercent == 100)) {
				if jsonOutput {
					return jsonOut(writeJSON(d))
				}
				if *rollout {
					PrintOK(osStdout, "Deployment %s rollout is complete.", d.ID)
				} else if deploymentRolloutComplete(d) && d.TrafficPercent >= 100 {
					PrintOK(osStdout, "Deployment %s is live.", d.ID)
				} else {
					// A canary at 1% is "live" while the previous release
					// serves the rest: saying only "is live" hid a broken
					// v1 serving 99% (boa multi-service deploy, 2026-11-21).
					PrintOK(osStdout, "Deployment %s is live but serves %s; other releases serve the rest.", d.ID, deploymentTrafficShare(d))
					if deploymentRolloutComplete(d) {
						PrintWarn(osStderr, "Not at 100%% traffic: see `%s release traffic status <app>`.", recoveryCLI())
					} else {
						PrintWarn(osStderr, "Its rollout is still in progress: wait for 100%% traffic with `%s release wait %s --rollout`, or see `%s release traffic status <app>`.", recoveryCLI(), d.ID, recoveryCLI())
					}
				}
				return 0
			}
		}

		timer := time.NewTimer(2 * time.Second)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			if *rollout {
				return printErr("Deployment wait timed out", fmt.Errorf("deployment %s did not reach 100%% traffic within %ds", d.ID, *timeoutSeconds))
			}
			return printErr("Deployment wait timed out", fmt.Errorf("deployment %s did not become live within %ds", d.ID, *timeoutSeconds))
		case <-timer.C:
		}
	}
}

// deploymentTrafficShare names a live deployment's share of traffic and, for
// a canary, its ladder position.
func deploymentTrafficShare(d api.DeploymentResponse) string {
	share := fmt.Sprintf("%d%% of traffic", d.TrafficPercent)
	if d.CanaryTotalSteps > 0 {
		share += " (canary step " + api.CanaryStepOf(d.CanaryStep, d.CanaryTotalSteps) + ")"
	}
	return share
}

// deploymentWaitTransientRetries bounds consecutive transient read failures
// a deployment wait rides out before it gives up (~10 s at the 2 s poll).
const deploymentWaitTransientRetries = 5

// transientDeploymentWaitError reports a read failure worth retrying: the
// request never reached the API or the edge answered 429/502/503/504.
func transientDeploymentWaitError(err error) bool {
	var ae *APIError
	if errors.As(err, &ae) {
		switch ae.Problem.Status {
		case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
			return true
		}
		return false
	}
	return isTransportError(err) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

// sleepOrDone waits d, or returns false when ctx ends first.
func sleepOrDone(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// cmdDeploymentGet implements
// `gregale deployment <id> [--show-scan] [--show-secret-scan]`
// (GET /v1/deployments/{id}, plus the per-deploy drill-down
// surfaces when their flags are set). Mirrors the read branch
// of cmdApp (commands2.go:69) — single positional id, JSON
// single record, human multi-line detail block.
//
// --show-scan is a flag (not a separate `gregale scan <id>`
// subcommand) because `gregale scan` is already taken by the
// Phase 3 repo-decomposition dry-run surface at
// cmd/gregale/commands_decompose.go:49. The flag-vs-subcommand
// split is the smallest-mess resolution of the name collision.
//
// --show-secret-scan mirrors --show-scan for the PR-A
// image-layer secret scan drill-down
// (`GET /v1/deployments/{id}/secret-scan`). Both flags may be
// passed together; the JSON output struct gains a
// `secret_scan` field, the text rendering prints both blocks
// in order.
func cmdDeploymentGet(args []string) int {
	// splitArgsForFlags, not a bare fs.Parse: Go's flag package stops at the
	// first positional, so `gregale deployment v42 --app my-api` would treat
	// --app as another positional and fail. The id-first ordering is what a
	// customer copying a v42 handle out of `traffic status` will type.
	flags, pos := splitArgsForFlags(args, "show-scan", "show-secret-scan")
	fs := newFlagSet("deployment", flag.ContinueOnError)
	appFlag := fs.String("app", "", "app slug; needed for vN or latest outside a linked project")
	showScan := fs.Bool("show-scan", false, "fetch + print the per-deploy grype scan payload (GET /v1/deployments/{id}/scan)")
	showSecretScan := fs.Bool("show-secret-scan", false,
		"fetch + print the per-deploy image-layer secret-scan payload (GET /v1/deployments/{id}/secret-scan)")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if len(pos) != 1 {
		PrintUsage(os.Stderr, "usage: gregale deployment <id|vN|latest> [--app SLUG] [--show-scan] [--show-secret-scan]", "deployment")
		return 1
	}
	id := pos[0]
	if id == "list" || id == "ls" || id == "history" {
		// Prod hunt r30: `deployment list --app X` printed the one-release
		// usage; the list lives under `release`.
		hint := "gregale release list"
		if *appFlag != "" {
			hint += " --app " + *appFlag
		}
		return printErr("Unknown deployment verb", fmt.Errorf("deployment shows one release; to list releases run: %s", hint))
	}
	if !validDeploymentReadRef(id) {
		PrintUsage(os.Stderr, "usage: gregale deployment <id|vN|latest> [--app SLUG] [--show-scan] [--show-secret-scan]   (id is 32 hex chars, a vN revision, or latest)", "deployment")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	// ADR-198: a vN handle resolves against --app, else the linked project.
	// A uuid short-circuits without a lookup.
	ctx := context.Background()
	if id == "latest" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
	}
	id, err = resolveDeploymentReadArg(ctx, client, *appFlag, id)
	if err != nil {
		return printErr("Could not resolve deployment", err)
	}
	d, err := client.GetDeployment(ctx, id)
	if err != nil {
		return printErr("Could not fetch deployment", err)
	}
	if jsonOutput {
		if !*showScan && !*showSecretScan {
			return jsonOut(writeJSON(d))
		}
		// Build the JSON envelope with only the surfaces the
		// caller asked for. A missing drill-down is
		// non-fatal in JSON mode (the deployment row is
		// always emitted so a script never silently loses
		// data); the fetch error is logged at WARN.
		type envelope struct {
			Deployment any `json:"deployment"`
			Scan       any `json:"scan,omitempty"`
			SecretScan any `json:"secret_scan,omitempty"`
		}
		env := envelope{Deployment: d}
		if *showScan {
			sc, scanErr := client.GetDeploymentScan(context.Background(), id)
			if scanErr != nil {
				_, _ = fmt.Fprintf(osStderr, "warning: scan unavailable: %v\n", scanErr)
			} else {
				env.Scan = sc
			}
		}
		if *showSecretScan {
			ssc, secErr := client.GetDeploymentSecretScan(context.Background(), id)
			if secErr != nil {
				_, _ = fmt.Fprintf(osStderr, "warning: secret-scan unavailable: %v\n", secErr)
			} else {
				env.SecretScan = ssc
			}
		}
		return jsonOut(writeJSON(env))
	}
	_, _ = fmt.Fprintf(osStdout, "%-14s %s\n", "id:", d.ID)
	_, _ = fmt.Fprintf(osStdout, "%-14s %s\n", "app_id:", d.AppID)
	if d.BuildID != "" {
		_, _ = fmt.Fprintf(osStdout, "%-14s %s\n", "build_id:", d.BuildID)
	}
	if cache := formatArtifactCacheSummary(d.BuildCacheStatus, d.CacheKeySHA256); cache != "" {
		_, _ = fmt.Fprintf(osStdout, "%-14s %s\n", "artifact_cache:", cache)
	}
	_, _ = fmt.Fprintf(osStdout, "%-14s %s\n", "image_digest:", d.ImageDigest)
	_, _ = fmt.Fprintf(osStdout, "%-14s %s\n", "kind:", d.Kind)
	_, _ = fmt.Fprintf(osStdout, "%-14s %s\n", "status:", d.Status)
	// A safe rollout a release gate stopped stays "live" with 0% traffic
	// while its predecessor serves again; the detail printed neither the
	// traffic nor why (Hunt 12 H12-35).
	if d.Status == statusLive {
		_, _ = fmt.Fprintf(osStdout, "%-14s %d%%\n", "traffic:", d.TrafficPercent)
	}
	if d.RolloutState != "" {
		_, _ = fmt.Fprintf(osStdout, "%-14s %s\n", "rollout:", d.RolloutState)
	}
	if staged := apihostingreceipt.StagedDeploymentResponse(d); staged != nil {
		_, _ = fmt.Fprintf(osStdout, "candidate:     %s\n", staged.Status)
		if staged.HTTPStatus != 0 {
			_, _ = fmt.Fprintf(osStdout, "response:      HTTP %d\n", staged.HTTPStatus)
		}
		if staged.BrowserCheckRequired {
			_, _ = fmt.Fprintln(osStdout, staged.BrowserCheckDetail())
		}
		_, _ = fmt.Fprintf(osStdout, "predecessor:   %s\nlogs:          gregale release logs %s\n", staged.PredecessorDeploymentID, d.ID)
	}
	if d.RolloutAbortedReason != "" {
		_, _ = fmt.Fprintf(osStdout, "%-14s %s\n", "rollout_stop:", d.RolloutAbortedReason)
	}
	renderDeploymentConfiguration(d)
	_, _ = fmt.Fprintf(osStdout, "%-14s %s\n", "created_at:", d.CreatedAt)
	// Issue #977 / ADR-116: annotation block. Each field is
	// conditional on non-empty so pre-feature rows render the
	// same shape as before (no `-` placeholders for legacy data).
	if d.DeployedBy != "" {
		_, _ = fmt.Fprintf(osStdout, "%-14s %s\n", "deployed_by:", d.DeployedBy)
	}
	if d.Tag != "" {
		_, _ = fmt.Fprintf(osStdout, "%-14s %s\n", "tag:", d.Tag)
	}
	if d.PRNumber > 0 {
		_, _ = fmt.Fprintf(osStdout, "%-14s #%d\n", "pr_number:", d.PRNumber)
	}
	if d.Reason != "" {
		_, _ = fmt.Fprintf(osStdout, "%-14s %s\n", "reason:", d.Reason)
	}
	if d.Error != "" {
		_, _ = fmt.Fprintf(osStdout, "%-14s %s\n", "error:", d.Error)
	}
	if d.ErrorCode != "" {
		_, _ = fmt.Fprintf(osStdout, "%-14s %s\n", "error_code:", d.ErrorCode)
	}
	// Prod hunt r70: a failed deployment carried hint/why/fix from the
	// scheduler, but this view printed only error and error_code, so the
	// remedy (raise startup_deadline_s, read the logs) never reached the
	// customer. `inspect` already renders the same rows.
	if d.ErrorHint != "" {
		RenderHintRow(osStdout, d.ErrorHint)
	}
	if probe := d.StartupProbeFailure; probe != nil {
		path := probe.Path
		if path == "" {
			path = "(path omitted)"
		}
		_, _ = fmt.Fprintf(osStdout, "%-14s %s %s -> HTTP %d\n", "startup probe:", probe.Method, path, probe.HTTPStatus)
	}
	if d.ErrorWhy != "" {
		RenderWhyRow(osStdout, d.ErrorWhy)
	}
	if d.ErrorFix != "" {
		RenderFixRow(osStdout, d.ErrorFix)
	}
	// Prod hunt r35: the error named only a raw task API path; show the
	// release command's captured output as `deploys status` does.
	printReleaseTaskOutput(ctx, client, osStdout, *appFlag, d)
	if drain := d.WorkerDrain; drain != nil {
		_, _ = fmt.Fprintf(osStdout, "%-14s active=%d completed=%d timed_out=%d failed=%d overdue=%d\n", "worker_drain:", drain.Active, drain.Completed, drain.TimedOut, drain.Failed, drain.Overdue)
		if drain.Deadline != nil {
			_, _ = fmt.Fprintf(osStdout, "%-14s %s\n", "drain_deadline:", drain.Deadline.Format(time.RFC3339))
		}
	}
	if d.PromotionHold != nil {
		_, _ = fmt.Fprintf(osStdout, "%-14s %s\n%-14s %s\n", "promotion_hold:", d.PromotionHold.Code, "hold_detail:", d.PromotionHold.Detail)
		h := d.PromotionHold
		_, _ = fmt.Fprintf(osStdout, "%-14s %s\n%-14s %d\n%-14s %t\n", "held_since:", h.HeldAt.Format(time.RFC3339), "hold_retries:", h.RecoveryAttempts, "retry_running:", h.RecoveryInProgress)
		if h.NextRetryAt != nil {
			_, _ = fmt.Fprintf(osStdout, "%-14s %s\n", "next_retry:", h.NextRetryAt.Format(time.RFC3339))
		}
		if h.LastRecoveryOutcome != "" {
			_, _ = fmt.Fprintf(osStdout, "%-14s %s\n", "last_recovery:", h.LastRecoveryOutcome)
		}
		if h.LastRecoveryErrorCode != "" {
			_, _ = fmt.Fprintf(osStdout, "%-14s %s\n", "recovery_error:", h.LastRecoveryErrorCode)
		}
	}
	renderDeploymentHostingReceipt(osStdout, d.APIHostingReceipt)
	if *showScan {
		sc, scanErr := client.GetDeploymentScan(context.Background(), id)
		if scanErr != nil {
			_, _ = fmt.Fprintf(osStdout, "%-14s (scan unavailable: %v)\n", "scan:", scanErr)
		} else {
			_, _ = fmt.Fprintf(osStdout, "\n%-14s %s\n", "scan_status:", sc.Status)
			if sc.ScannedAt != "" {
				_, _ = fmt.Fprintf(osStdout, "%-14s %s\n", "scanned_at:", sc.ScannedAt)
			}
			if sc.ScannerVersion != "" {
				_, _ = fmt.Fprintf(osStdout, "%-14s %s\n", "scanner_version:", sc.ScannerVersion)
			}
			if sc.ImageDigest != "" {
				_, _ = fmt.Fprintf(osStdout, "%-14s %s\n", "image_digest:", sc.ImageDigest)
			}
			_, _ = fmt.Fprintf(osStdout, "%-14s C=%d H=%d M=%d L=%d U=%d\n", "severity_counts:", sc.SeverityCounts.Critical, sc.SeverityCounts.High, sc.SeverityCounts.Medium, sc.SeverityCounts.Low, sc.SeverityCounts.Unknown)
			if sc.Error != "" {
				_, _ = fmt.Fprintf(osStdout, "%-14s %s\n", "scan_error:", sc.Error)
			}
			if len(sc.Vulnerabilities) > 0 {
				_, _ = fmt.Fprintf(os.Stdout, "%-14s %d\n", "vulnerabilities:", len(sc.Vulnerabilities))
				for _, v := range sc.Vulnerabilities {
					_, _ = fmt.Fprintf(os.Stdout, "  - %s [%s] %s %s (fixed in %s)\n", v.ID, v.Severity, v.Package, v.Version, v.FixedIn)
				}
			}
		}
	}
	if *showSecretScan {
		ssc, secErr := client.GetDeploymentSecretScan(context.Background(), id)
		if secErr != nil {
			_, _ = fmt.Fprintf(os.Stdout, "%-14s (secret scan unavailable: %v)\n", "secret_scan:", secErr)
		} else {
			_, _ = fmt.Fprintf(os.Stdout, "\n%-14s %s\n", "secret_scan_status:", ssc.Status)
			if ssc.ScannedAt != "" {
				_, _ = fmt.Fprintf(os.Stdout, "%-14s %s\n", "secret_scanned_at:", ssc.ScannedAt)
			}
			if ssc.ImageDigest != "" {
				_, _ = fmt.Fprintf(os.Stdout, "%-14s %s\n", "secret_scan_image_digest:", ssc.ImageDigest)
			}
			_, _ = fmt.Fprintf(os.Stdout, "%-14s %d\n", "secret_findings:", len(ssc.Findings))
			for _, f := range ssc.Findings {
				layer := f.Layer
				if layer == "" {
					// Older rows (pre-PR-A, apid source-tree
					// stamped) carry no layer label — render as
					// "source" so the operator knows which
					// pipeline produced the finding.
					layer = "source"
				}
				_, _ = fmt.Fprintf(os.Stdout, "  - [%s] %s in %s:%d (provider=%s layer=%s)\n",
					f.Severity, f.Key, f.File, f.Line, f.Provider, layer)
				if f.Snippet != "" {
					_, _ = fmt.Fprintf(os.Stdout, "      snippet: %s\n", f.Snippet)
				}
			}
		}
	}
	return 0
}

// renderDeploymentHostingReceipt prints the durable post-readiness evidence
// when the server has one. Legacy and in-flight deployments have an empty or
// default receipt, which intentionally produces no extra output.
func renderDeploymentHostingReceipt(w io.Writer, raw json.RawMessage) {
	renderDeploymentHostingReceiptFor(w, raw, false)
}

// renderDeploymentHostingReceiptFor leaves out the container profile (port,
// package manager, start command) for a function app: the function runner
// serves it, so `profile: node (port 3000)` and `start_command: node
// handler.js` described something that does not run (Hunt 33 H33-51).
func renderDeploymentHostingReceiptFor(w io.Writer, raw json.RawMessage, function bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("{}")) {
		return
	}
	receipt, err := apihostingreceipt.Decode(raw)
	if err != nil {
		_, _ = fmt.Fprintf(w, "%-14s unavailable (%v)\n", "hosting_receipt:", err)
		return
	}
	_, _ = fmt.Fprintln(w)
	_, _ = fmt.Fprintf(w, "%-14s %s\n", "hosting_status:", receipt.Smoke.Status)
	if receipt.Smoke.Verification != "" {
		_, _ = fmt.Fprintf(w, "%-14s %s\n", "hosting_check:", receipt.Smoke.Verification)
	}
	if receipt.Smoke.Authentication != "" {
		_, _ = fmt.Fprintf(w, "%-14s %s\n", "probe_access:", receipt.Smoke.Authentication)
	}
	probeLabel := "health"
	if receipt.Smoke.Verification == apihostingreceipt.VerificationRouteConnectivity {
		probeLabel = "route"
		_, _ = fmt.Fprintln(w, "  Candidate connectivity check; endpoint health and anonymous access are not verified.")
	}
	if receipt.AppURL != "" {
		_, _ = fmt.Fprintf(w, "%-14s %s\n", "hosting_app_url:", receipt.AppURL)
	}
	if receipt.Smoke.Path != "" {
		_, _ = fmt.Fprintf(w, "%-14s %s\n", probeLabel+"_path:", receipt.Smoke.Path)
	}
	if receipt.Smoke.StatusCode != 0 {
		_, _ = fmt.Fprintf(w, "%-14s %d\n", probeLabel+"_status:", receipt.Smoke.StatusCode)
	}
	if receipt.Smoke.LatencyMS != 0 {
		_, _ = fmt.Fprintf(w, "%-14s %dms\n", probeLabel+"_latency:", receipt.Smoke.LatencyMS)
	}
	if !receipt.Smoke.VerifiedAt.IsZero() {
		_, _ = fmt.Fprintf(w, "%-14s %s\n", "verified_at:", receipt.Smoke.VerifiedAt.UTC().Format(time.RFC3339))
	}
	if function {
		receipt.Profile = frameworkprofile.Profile{}
	}
	if receipt.Profile.Framework != "" {
		profile := receipt.Profile.Framework
		if receipt.Profile.FrameworkVer != "" {
			profile += " " + receipt.Profile.FrameworkVer
		}
		_, _ = fmt.Fprintf(w, "%-14s %s (port %d)\n", "profile:", profile, receipt.Profile.Port)
	}
	if receipt.Profile.PackageManager != "" {
		_, _ = fmt.Fprintf(w, "%-14s %s\n", "package_manager:", receipt.Profile.PackageManager)
	}
	if receipt.Profile.StartCommand != "" {
		_, _ = fmt.Fprintf(w, "%-14s %s\n", "start_command:", frameworkprofile.DeployedStartCommand(receipt.Profile))
	}
	if receipt.Source.CommitSHA != "" {
		_, _ = fmt.Fprintf(w, "%-14s %s\n", "source_sha:", receipt.Source.CommitSHA)
	}
	if receipt.Source.ImageDigest != "" {
		_, _ = fmt.Fprintf(w, "%-14s %s\n", "image_digest:", receipt.Source.ImageDigest)
	}
	if receipt.Smoke.ErrorCode != "" {
		_, _ = fmt.Fprintf(w, "%-14s %s\n", "hosting_error:", receipt.Smoke.ErrorCode)
	}
	if receipt.Smoke.Error != "" {
		_, _ = fmt.Fprintf(w, "%-14s %s\n", "hosting_detail:", receipt.Smoke.Error)
	}
	renderVerificationContractReport(w, receipt.Smoke.VerificationContract)
}

// cmdDeploymentSetMinInstances implements `gregale deployment
// set-min-instances <id> --min N` (PATCH /v1/deployments/{id}, issue #557,
// ADR-072 — per-deployment cold-wake floor override).
//
// --min N sets min_instances on the deployment. The server treats
// min_instances=0 as "inherit parent app floor" (per
// pkg/api/client.go:417-419 — the SDK emits {"min_instances":0} verbatim,
// and handlers_ext.go:1051-1093 validates against acct.Plan.MaxMinInstances).
//
// The 3-word verb shape mirrors cmdWebhookRotateSecret
// (commands_webhooks.go:361) — grep-friendly and matches the kebab-case
// surface in api/openapi.yaml.
//
// Local --min >= 0 gate runs before authedClient() so a CLI typo costs
// zero latency (mirrors validateAlertClosedSets, commands_alerts.go:172).
func cmdDeploymentSetMinInstances(args []string) int {
	// splitArgsForFlags: Go's flag.Parse halts at the first non-flag
	// positional, so `gregale deployment set-min-instances <id> --min 5`
	// would silently drop --min 5 and send min_instances:0 to the
	// server (resetting the cold-wake floor). The reorder helper
	// pulls --min to the front so the parser sees it. Mirrors
	// cmdDelayedTaskAdd (commands_delayed_task.go:118).
	flags, pos := splitArgsForFlags(args)
	fs := newFlagSet("deployment set-min-instances", flag.ContinueOnError)
	appFlag := fs.String("app", "", "app slug; only needed to resolve a vN revision outside a linked project")
	min := fs.Int("min", 0, "min_instances floor (>= 0; 0 inherits the parent app floor)")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	minSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "min" {
			minSet = true
		}
	})
	if len(pos) != 1 {
		PrintUsage(os.Stderr, "usage: gregale deployment set-min-instances <id> --min N", "deployment")
		return 1
	}
	if !minSet {
		PrintUsage(os.Stderr, "usage: gregale deployment set-min-instances <id> --min N", "deployment")
		return 1
	}
	if *min < 0 {
		return printErr("Invalid --min", fmt.Errorf("--min must be >= 0; got %d", *min))
	}
	id := pos[0]
	if !validDeploymentRef(id) {
		PrintUsage(os.Stderr, "usage: gregale deployment set-min-instances <id|vN> [--app SLUG] --min N   (id is 32 hex chars, or a vN revision)", "deployment")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	// ADR-198 — see cmdDeploymentGet.
	id, err = resolveDeploymentArg(context.Background(), client, *appFlag, id)
	if err != nil {
		return printErr("Could not resolve deployment", err)
	}
	d, err := client.PatchDeployment(context.Background(), id, api.UpdateDeploymentRequest{MinInstances: min})
	if err != nil {
		return printErr("Could not update deployment", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(d))
	}
	PrintOK(osStdout, "Deployment %s updated.", d.ID)
	_, _ = fmt.Fprintf(osStdout, "  min_instances: %d\n", d.MinInstances)
	return 0
}

// Bounded history searches and interactive pickers share the same tie-safe
// boundary as the list command. Older servers can return opaque cursor cycles.
func nextDeploymentCursor(page api.DeploymentListResponse, before string, seen map[string]bool) (string, error) {
	next, err := page.Continuation(before)
	if err != nil || next == "" {
		return "", err
	}
	if seen[next] {
		return "", errors.New("deployment history repeated a cursor")
	}
	seen[next] = true
	return next, nil
}
