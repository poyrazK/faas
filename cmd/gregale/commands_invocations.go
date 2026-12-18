// commands_invocations.go — `gregale invocations <list|get|wait>` (Tier C)
// plus the Tier B `--replay` extension on `get` (issue #315).
//
// The Tier C list/get surface closes the audit gap for
// /v1/invocations (issue #394 follow-up: the per-account
// invocation ledger was SDK-only). The dashboard renders the same
// list under the invocation-log panel; this leaf is the scriptable
// twin.
//
// `gregale invocations get <id> --replay` extends the Tier C get
// shape with the Tier B replay action (POST
// /v1/invocations/{id}/replay, server enforces the failed/dead_letter
// state allow-list). The Tier C read half (`gregale invocations get
// <id>`) replaces the standalone Tier B `gregale invocation <id>`
// command that previously occupied this file.
//
// Auth: self (route is auth + requireMFA + ScopesReadSurface).
// Replay: requires ScopesDeployWriteSurface (server-enforced).

package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

// invocationCmdUsage is the top-of-failure-line shown for
// `gregale invocations get` errors. Mirrors PrintUsage's docs URL
// convention (output.go:144) so the line carries the stable docs
// site pointer.
const invocationGetCmdUsage = "usage: gregale invocation get [--json] [--replay|--replay-keyed] <id>"

const invocationWaitCmdUsage = "usage: gregale invocation wait [--json] [--timeout D] [--interval D] <id>"

// invocationCmdDocsTopic is the docs topic slug appended to
// PrintUsage when it emits the trailing "Docs:" row. Kept
// on the plural "invocations" namespace since the singular form is
// gone (issue #315 collapsed into `invocations get`).
const invocationCmdDocsTopic = "invocations"

func cmdInvocations(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale invocations <list|get [--replay]|wait>", "invocations")
		return 1
	}
	if strings.HasPrefix(args[0], "-") {
		return cmdInvocationsList(args)
	}
	switch args[0] {
	case subList:
		return cmdInvocationsList(args[1:])
	case "get":
		return cmdInvocationsGet(args[1:])
	case "wait":
		return cmdInvocationsWait(args[1:])
	}
	printUnknownCommandValidation(os.Stderr, "invocations", args[0], "unknown invocations subcommand %q\n", args[0])
	return unknownSubcommandChoices(os.Stderr, "invocations", nestedCliCommand("invocations"), args[0])
}

// cmdInvocationsWait polls the durable status endpoint until the invocation
// reaches a terminal state. The timeout is optional because async invocations
// may legitimately wait for a long time in the durable queue; Ctrl-C exits
// promptly with the conventional 130 status.
func cmdInvocationsWait(args []string) int {
	fs := newFlagSet("invocations wait", flag.ContinueOnError)
	timeout := fs.Duration("timeout", 0, "stop waiting after this duration (0 waits indefinitely)")
	interval := fs.Duration("interval", time.Second, "time between status checks")
	// Accept flags before or after the id (`invocations wait <id> --timeout 1m`).
	flagArgs, positional := splitArgsForFlags(args)
	if err := fs.Parse(flagArgs); err != nil {
		return 1
	}
	if rejectArgumentCount(fs.Name(), invocationWaitCmdUsage, invocationCmdDocsTopic, len(positional), 1, 1, "ID") {
		return 1
	}
	if fs.NArg() != 0 || validateInvocationWaitDurations(*timeout, *interval) != nil {
		PrintUsage(os.Stderr, invocationWaitCmdUsage, invocationCmdDocsTopic)
		return 1
	}

	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if *timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, *timeout)
		defer cancel()
	}

	id := positional[0]
	if !jsonOutput {
		PrintProgress(osStderr, "Waiting for invocation %s…", id)
	}
	inv, err := waitForInvocation(ctx, client, id, *interval)
	return renderInvocationWaitOutcome(ctx, id, inv, err, false)
}

func renderInvocationWaitOutcome(ctx context.Context, id string, inv api.Invocation, err error, accepted bool) int {
	if err != nil {
		if errors.Is(err, context.Canceled) && ctx.Err() != nil {
			if accepted || jsonOutput {
				return renderInvocationWaitProblem(api.Problem{
					Code: "invocation_wait_interrupted", Title: "Invocation wait interrupted",
					Detail: fmt.Sprintf("stopped waiting for invocation %s; it may still be running", id),
					Hint:   invocationResumeHint(id), DocsURL: cliDocsURL,
				}, 130, id)
			}
			return 130
		}
		if errors.Is(err, context.DeadlineExceeded) {
			if inv.ID != "" {
				if code := renderInvocationWaitResult(inv); code != 0 {
					return code
				}
			}
			problem := api.Problem{
				Status:  http.StatusRequestTimeout,
				Code:    "invocation_wait_timeout",
				Title:   "Invocation wait timed out",
				Detail:  fmt.Sprintf("timed out waiting for invocation %s; it may still be running", id),
				Hint:    fmt.Sprintf("Inspect it with 'gregale invocation get %s'.", id),
				DocsURL: cliDocsURL,
			}
			if accepted {
				problem.Hint = invocationResumeHint(id)
			}
			// The CLI wait deadline keeps its conventional exit status; it
			// does not cancel the durable invocation on the server.
			_ = renderInvocationWaitProblem(problem, 124, id)
			return 124
		}
		var remote *APIError
		if errors.As(err, &remote) {
			code := 1
			if remote.Problem.Status == 401 {
				code = 2
			} else if remote.Problem.Status >= 500 {
				code = 3
			}
			problem := diagnosticProblem(remote.Problem)
			if accepted {
				problem.Hint = strings.TrimSpace(problem.Hint + " " + invocationResumeHint(id))
			}
			return renderInvocationWaitProblem(problem, code, id)
		}
		return renderInvocationWaitError(err, id, accepted)
	}

	if code := renderInvocationWaitResult(inv); code != 0 {
		return code
	}
	if inv.State != "completed" {
		return 1
	}
	return 0
}

func waitForInvocation(ctx context.Context, client *api.Client, id string, interval time.Duration) (api.Invocation, error) {
	var latest api.Invocation
	for {
		inv, err := client.GetInvocation(ctx, id)
		if err != nil {
			return latest, err
		}
		if inv.ID != id {
			return latest, errors.New("invocation status response does not match the requested ID")
		}
		latest = inv
		if invocationStateTerminal(inv.State) {
			return inv, nil
		}

		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			return latest, ctx.Err()
		case <-timer.C:
		}
	}
}

func invocationStateTerminal(state string) bool {
	switch state {
	case "completed", "failed", "cancelled", "dead_letter":
		return true
	default:
		return false
	}
}

func renderInvocationWaitResult(inv api.Invocation) int {
	if jsonOutput {
		return jsonOut(writeJSON(inv))
	}
	renderInvocation(osStdout, inv)
	return 0
}

// cmdInvocationsList implements `gregale invocations list
// [--before <cursor>] [--limit N]`. Newest first. Auth surface same
// as cmdAuditEventsList but the server emits invocation rows, not
// audit-event rows, so the renderer shape is different.
func cmdInvocationsList(args []string) int {
	// The ledger is account-wide; `invocations list --app h14-py` answered
	// only "unknown flag --app" on production-us rc.294 (Hunt 14 H14-64).
	if argsPassAppFlag(args) {
		// Name `debug requests` only where it is offered: it belongs to the
		// production-debugger preview, hidden on production-us rc.297
		// (Hunt 14 H14-89).
		perApp := "`gregale debug requests list <slug>` or `gregale logs <slug> --source http`"
		if discoveryCapabilityView().hidesPath("debug requests") {
			perApp = "`gregale logs <slug> --source http`"
		}
		PrintUsage(os.Stderr, "gregale invocation list lists every invocation in the account and names each row's app; it has no --app filter. For one app's requests use "+perApp+".\nusage: gregale invocation list [--cursor C] [--limit N] [--all]", "invocations")
		return 1
	}
	fs := newFlagSet("invocations list", flag.ContinueOnError)
	before := fs.String("before", "", "opaque pagination cursor (alias for --cursor)")
	fs.StringVar(before, "cursor", "", "start after the cursor from a prior page")
	all := fs.Bool("all", false, "walk every page using --limit and --cursor")
	stream := fs.Bool("stream", false, "emit rows as JSON Lines as pages arrive (stdout requires --json --all)")
	outputPath := fs.String("output", "", "publish a new JSON Lines file after all pages complete (requires --all)")
	progress := fs.String("progress", "off", "export progress on stderr: off, plain or ndjson (requires --all --output)")
	timeout := fs.Duration("timeout", 0, "overall list read budget including page requests and retries (positive duration)")
	limit := fs.Int("limit", 50, "max rows (1..100; server caps at 100)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 0 {
		printCommandValidation(os.Stderr, "usage: gregale invocation list [--cursor C] [--limit N] [--all]\n")
		return 1
	}
	if err := validateCLILimit("limit", *limit, 100); err != nil {
		PrintUsage(os.Stderr, "usage: gregale invocation list [--cursor C] [--limit N] [--all] (1 <= N <= 100)", "invocations")
		return 1
	}
	if err := validateListTimeout(*timeout, flagWasSet(fs, "timeout")); err != nil {
		return printErr("Invalid list timeout", err)
	}
	progressMode, err := parseListExportProgress(*progress)
	if err != nil {
		return printErr("Invalid list progress", err)
	}
	if violation := listFlagRuleViolation(listProgressRequiresExport, listFlagRuleState{Progress: progressMode != listExportProgressOff, Output: flagWasSet(fs, "output"), All: *all}, "invocation list"); violation != nil {
		return printErr("Invalid list progress", violation)
	}
	output, err := prepareListOutput(*outputPath, flagWasSet(fs, "output"), *all, "invocation list")
	if err != nil {
		return printErr("Invalid list output", err)
	}
	if output != nil {
		defer output.Close()
	} else if !validateListStream(*stream, *all, "invocation list") {
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, cancel := listReadContext(context.Background(), *timeout)
	defer cancel()
	// The ledger is account-wide, so a row needs its app: "POST /healthz
	// failed" named no app (Hunt 12 H12-33).
	var slugs map[string]string
	if !jsonOutput && output == nil {
		slugs = appSlugsByIDContext(ctx, client)
	}
	fetch := func(ctx context.Context, cursor string) ([]api.Invocation, string, error) {
		page, err := client.ListInvocations(ctx, cursor, *limit)
		return page.Invocations, page.NextBefore, err
	}
	if output != nil {
		return runListFileExport(ctx, "Could not list invocations", *before, output, progressMode, fetch)
	}
	if *stream {
		return runStreamList(ctx, "Could not list invocations", *before, fetch)
	}
	items, next, err := collectListPages(ctx, *before, *all, fetch)
	err = listReadError(ctx, err)
	resp := api.ListInvocationsResponse{Invocations: items, NextBefore: next}
	if err != nil {
		return printErr("Could not list invocations", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(struct {
			api.ListInvocationsResponse
			NextCursor string `json:"next_cursor,omitempty"`
		}{resp, next}))
	}
	if len(resp.Invocations) == 0 {
		_, _ = fmt.Fprintln(osStdout, "(no invocations)")
		if next != "" {
			_, _ = fmt.Fprintf(osStdout, "... more — pass --cursor %s\n", next)
		}
		return 0
	}
	for _, inv := range resp.Invocations {
		_, _ = fmt.Fprintf(osStdout, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n", inv.ID, inv.CreatedAt.Format("2006-01-02T15:04:05Z07:00"), inv.State, inv.Method, inv.Path, appLabel(slugs, inv.AppID), invocationSourceLabel(inv))
	}
	if resp.NextBefore != "" {
		_, _ = fmt.Fprintf(osStdout, "... more — pass --cursor %s\n", resp.NextBefore)
	}
	return 0
}

// cmdInvocationsGet fetches one invocation by id. Same posture as
// cmdAuditEventsGet: the list is newest-first capped at 100, so a
// deeply old row is unreachable via scrolling.
//
// --replay (issue #315, tier-2 DX) re-issues a failed or dead_letter
// invocation. The new invocation's payload/method/path match the
// original verbatim; the operator renders the original row first
// (so they can confirm the target id), then the new
// AsyncInvokeResponse underneath. JSON mode emits a single
// {"original": ..., "replay": ...} envelope so scripts have a stable
// shape regardless of --replay presence.
func cmdInvocationsGet(args []string) int {
	fs := newFlagSet("invocations get", flag.ContinueOnError)
	replay := fs.Bool("replay", false, "re-issue a failed invocation (returns the new async invocation)")
	replayKeyed := fs.Bool("replay-keyed", false, "recover failed keyed work in its captured policy lane")
	// Flags may follow the ID (prod hunt r55: `invocation get ID --replay`
	// printed usage), in either dash spelling.
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	positional := fs.Args()
	if rejectArgumentCount(fs.Name(), invocationGetCmdUsage, invocationCmdDocsTopic, len(positional), 1, 1, "ID") {
		return 1
	}
	if *replay && *replayKeyed {
		PrintUsage(os.Stderr, invocationGetCmdUsage, invocationCmdDocsTopic)
		return 1
	}
	id := positional[0]
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	inv, err := client.GetInvocation(ctx, id)
	if err != nil {
		var ae *APIError
		if !jsonOutput && errors.As(err, &ae) {
			renderAPIError(os.Stderr, ae)
			return exitCodeForStatus(ae.Problem.Status)
		}
		return printErr("Could not fetch invocation", err)
	}
	if *replay || *replayKeyed {
		var resp api.AsyncInvokeResponse
		if *replayKeyed {
			resp, err = client.ReplayKeyedInvocation(ctx, id)
		} else {
			resp, err = client.ReplayInvocation(ctx, id)
		}
		if err != nil {
			var ae *APIError
			if !jsonOutput && errors.As(err, &ae) {
				renderAPIError(os.Stderr, ae)
				return exitCodeForStatus(ae.Problem.Status)
			}
			return printErr("Could not replay invocation", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(map[string]any{
				"original": inv,
				"replay":   resp,
			}))
		}
		renderInvocation(osStdout, inv)
		_, _ = fmt.Fprintln(osStdout)
		renderReplayResponse(osStdout, resp)
		return 0
	}
	if jsonOutput {
		return jsonOut(writeJSON(inv))
	}
	// Prod hunt r98: the block named the app by UUID only.
	renderInvocationForApp(osStdout, inv, appLabel(appSlugsByIDContext(ctx, client), inv.AppID))
	return 0
}

// renderInvocation writes the human-mode labelled block for an
// api.Invocation. Mirrors the dashboard panel's per-invocation
// detail view so a customer toggling between terminal and browser
// sees the same labels.
//
// Empty Optional fields (InstanceID, ScheduledAt, Result, etc.) are
// omitted so the block stays terse for in-progress rows. CompletedAt
// formats as "<rfc3339> (<ago>)" — the ago delta is what a customer
// usually wants ("how long ago did this finish?") and the absolute
// timestamp is the fallback for scripts / cross-references.
//
// Method and Path are empty for queue and cron invocations and are then
// left out; they printed as blank lines (prod hunt r31).
func renderInvocation(w io.Writer, inv api.Invocation) {
	renderInvocationForApp(w, inv, inv.AppID)
}

// renderInvocationForApp is renderInvocation with the app's label (its slug
// when known).
func renderInvocationForApp(w io.Writer, inv api.Invocation, app string) {
	if inv.AppID != "" && !strings.Contains(app, inv.AppID) {
		app += " (" + inv.AppID + ")"
	}
	_, _ = fmt.Fprintf(w, "Invocation: %s\n", inv.ID)
	_, _ = fmt.Fprintf(w, "App:        %s\n", app)
	if inv.InstanceID != "" {
		_, _ = fmt.Fprintf(w, "Instance:   %s\n", inv.InstanceID)
	}
	_, _ = fmt.Fprintf(w, "Source:     %s\n", invocationSourceLabel(inv))
	_, _ = fmt.Fprintf(w, "State:      %s\n", inv.State)
	if inv.Method != "" {
		_, _ = fmt.Fprintf(w, "Method:     %s\n", inv.Method)
	}
	if inv.Path != "" {
		_, _ = fmt.Fprintf(w, "Path:       %s\n", inv.Path)
	}
	_, _ = fmt.Fprintf(w, "Attempts:   %d\n", inv.Attempts)
	_, _ = fmt.Fprintf(w, "Created:    %s\n", inv.CreatedAt.UTC().Format(time.RFC3339))
	if inv.ScheduledAt != nil {
		_, _ = fmt.Fprintf(w, "Scheduled:  %s\n", inv.ScheduledAt.UTC().Format(time.RFC3339))
	}
	if inv.CompletedAt != nil {
		ago := time.Since(*inv.CompletedAt).Truncate(time.Millisecond)
		_, _ = fmt.Fprintf(w, "Completed:  %s (%s ago)\n",
			inv.CompletedAt.UTC().Format(time.RFC3339), ago)
	}
	if inv.LastError != "" {
		_, _ = fmt.Fprintf(w, "Last err:   %s\n", oneLine(inv.LastError))
	}
	if len(inv.Payload) > 0 {
		_, _ = fmt.Fprintf(w, "Payload:    %s\n", oneLine(string(inv.Payload)))
	}
	if len(inv.Result) > 0 {
		_, _ = fmt.Fprintf(w, "Result:     %s\n", oneLine(string(inv.Result)))
	}
}

// renderReplayResponse writes the two-line replay summary that
// follows the original row when --replay is set. Mirrors the
// AsyncInvokeResponse wire shape so the customer sees the same
// fields the SDK polls. Status URL is rendered as a relative path
// because the dashboard's invocation page lives on the same host;
// the SDK call returned the path verbatim from the server.
func renderReplayResponse(w io.Writer, r api.AsyncInvokeResponse) {
	_, _ = fmt.Fprintf(w, "Replay id:        %s\n", r.ID)
	_, _ = fmt.Fprintf(w, "Replay status:    %s\n", r.StatusURL)
	_, _ = fmt.Fprintln(w, "Poll with:        gregale invocation get", r.ID)
}

// oneLine collapses a multi-line string into a single line for the
// labelled-block view. Newlines become spaces so a stack-trace dump
// or a JSON string with embedded '\n' doesn't break the column
// alignment. Long payloads (>120 chars) are truncated with "…" so a
// stray base64 blob doesn't blow past the terminal width — the JSON
// path carries the full string verbatim.
//
// Truncation honours rune boundaries: a byte slice at max-1 can
// split a multibyte UTF-8 sequence and emit invalid UTF-8 to a
// terminal that handles all-writes-as-bytes. We always truncate on
// a rune boundary so the output is always valid UTF-8. (A 4-byte
// CJK glyph at the cut means we keep one fewer rune than the byte
// ceiling — acceptable; the cap is a terminal-width hint, not a
// wire contract.)
func oneLine(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.TrimSpace(s)
	const max = 120
	// Rune count is what the terminal sees; byte length would
	// over-count multibyte sequences and trip the cap on short
	// UTF-8 strings.
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	var b strings.Builder
	b.Grow(max + 3) // worst-case "…" + slack
	count := 0
	for _, r := range s {
		if count == max-1 {
			break
		}
		b.WriteRune(r)
		count++
	}
	b.WriteString("…")
	return b.String()
}

// invocationSourceLabel names a synchronous `gregale invoke` sync_invoke. The
// row is stored with the async source and retry_policy.sync_invoke, so lists
// showed every sync call as async_invoke (Hunt 33 H33-16). --json keeps the
// stored values.
func invocationSourceLabel(inv api.Invocation) string {
	if inv.Source != "async_invoke" || len(inv.RetryPolicyJSON) == 0 {
		return inv.Source
	}
	var policy struct {
		SyncInvoke bool `json:"sync_invoke"`
	}
	if json.Unmarshal(inv.RetryPolicyJSON, &policy) == nil && policy.SyncInvoke {
		return "sync_invoke"
	}
	return inv.Source
}
