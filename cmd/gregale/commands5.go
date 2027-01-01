// commands5.go — UX §3.1 commands that landed in issue #63:
//
//   gregale ps <app>          instances + state (humanizes parked → sleeping)
//   gregale status            personal SLO snapshot from GET /status/slo.json
//   gregale env pull|push     local .env <-> sealed secrets (key-only pull per §11/G2)
//                              with optional --restart after a push
//   gregale app <slug> scale  per-app scale knobs (--ram/--max-concurrency/--idle/--min)
//   gregale app <slug> rename atomic slug swap (full-stack: server + state + CLI)
//   gregale app <slug> restart park + fresh snapshot + wake
//   gregale plan <plan>       top-level plan change (account-scoped)
//   gregale dashboard         opens the account-level dashboard in the browser
//
// main.go wires the top-level dispatch; cmdAppDispatch (here) routes
// the `gregale app` subcommand form. Reuses the authedClient / printErr
// helpers from commands.go and the dashboard URL helpers from
// commands2.go.

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/internal/localfile"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/appmetrics"
	"github.com/onebox-faas/faas/pkg/secretscan"
	"github.com/onebox-faas/faas/pkg/workpolicy"
)

// `gregale app` subcommand names — lifted to constants so goconst stops
// flagging the repeated "scale"/"rename" string literals across the
// dispatch table (cmdAppDispatch) and the usage hints. subSecurity
// lives in commands_app_security.go (its verb constant is colocated
// with the leaf it dispatches to); subRoutes follows the same
// colocated pattern in commands_app_routes.go.
const (
	subScale   = "scale"
	subRename  = "rename"
	subRestart = "restart"
)

// previewCLISlugMaxLen is the longest PR preview slug the CLI accepts: one
// DNS label.
const previewCLISlugMaxLen = 63

// validCLISlug matches the server-side validSlug regex in cmd/apid/handlers.go.
// Duplicated here so the CLI can reject malformed slugs before paying a
// network round-trip — the server still re-validates as defence in depth.
// A PR preview slug is pr-<N>- plus its parent's slug of up to 40
// characters, so it may run past 40; it still fits one DNS label.
func validCLISlug(s string) bool {
	maxLen := 40
	if api.IsPreviewAppSlug(s) {
		maxLen = previewCLISlugMaxLen
	}
	if len(s) < 3 || len(s) > maxLen {
		return false
	}
	for i, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= '0' && r <= '9':
		case r == '-':
			if i == 0 || i == len(s)-1 {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// --- ps --------------------------------------------------------------------

// cmdPS lists an app's live instances + state. The schema state
// vocabulary is parked | waking | cold_booting | running | snapshotting |
// stopped | failed (migrations/00001_init.sql:85). Parked instances
// are rendered as "sleeping" because that's how the dashboard badge
// (§6) talks about them to humans — the wire value stays unchanged.
func cmdPS(args []string) int {
	fs := newFlagSet("ps", flag.ContinueOnError)
	setFlagOutput(fs, os.Stderr)
	history := fs.Bool("all", false, "include the newest 100 retained history rows (parked rows expire after 30d by default)")
	app := fs.String("app", "", appSlugFlagUsage)
	flags, positional := splitArgsForFlags(args, "all")
	if err := fs.Parse(flags); err != nil || len(positional) > 1 {
		PrintUsage(os.Stderr, "usage: gregale app instances [--all] [<app>]", "ps")
		return 1
	}
	positional, err := mergeAppFlag(positional, *app, 1)
	if err != nil {
		PrintUsage(os.Stderr, "usage: gregale app instances [--all] [<app>]\nerror: "+err.Error(), "ps")
		return 1
	}
	slug := ""
	if len(positional) == 1 {
		slug = positional[0]
	} else {
		var resolveErr error
		slug, resolveErr = resolveRequiredAppSlug("")
		if resolveErr != nil {
			if errors.Is(resolveErr, errProjectContextNotFound) {
				PrintUsage(os.Stderr, "usage: gregale app instances [--all] [<app>] (or run `gregale link <project-slug>`)", "ps")
				return 1
			}
			return printErr("Could not read local project context", resolveErr)
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ins, err := client.ListInstancesWithHistory(context.Background(), slug, *history)
	if err != nil {
		return printErr("Could not list instances", err)
	}
	if *history && len(ins) == api.DefaultInstanceHistoryLimit {
		_, _ = fmt.Fprintf(osStderr, "Showing the newest %d retained instance rows; parked history expires after %d days by default.\n",
			api.DefaultInstanceHistoryLimit, api.DefaultInstanceRetention/(24*time.Hour))
	}
	if jsonOutput {
		// NDJSON: empty slice renders as zero lines (no header), which
		// `jq -c '.'` handles gracefully.
		if *history {
			rows := make([]psArchivePreviewRow, 0, len(ins))
			for _, instance := range ins {
				rows = append(rows, psArchivePreviewRow{
					InstanceResponse:      instance,
					ArchivePreviewCommand: psArchivePreviewCommand(slug, instance.ID),
					ArchiveAvailability:   "not_checked",
				})
			}
			return jsonOut(writeNDJSON(rows))
		}
		return jsonOut(writeNDJSON(ins))
	}
	if len(ins) == 0 {
		_, _ = fmt.Fprintf(osStdout, "%s: no instances (app is parked)\n", slug)
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, "%-36s %-12s %6s %-20s %-20s %-36s\n", "ID", "STATE", "RAM_MB", "STARTED", "LAST_REQUEST", "WAKE_ID")
	for _, i := range ins {
		_, _ = fmt.Fprintf(osStdout, "%-36s %-12s %6d %-20s %-20s %-36s\n",
			i.ID, humanizeInstanceState(i.State), i.RAMMB,
			i.StartedAt, i.LastRequestAt, i.WakeID)
	}
	if *history {
		_, _ = fmt.Fprintln(osStdout, "Archive query previews (POSIX shells; archive availability and retention not checked):")
		for _, instance := range ins {
			if command := psArchivePreviewCommand(slug, instance.ID); command != "" {
				_, _ = fmt.Fprintf(osStdout, "  Instance %s:\n    %s\n", oneLine(instance.ID), command)
			}
		}
	}
	return 0
}

type psArchivePreviewRow struct {
	api.InstanceResponse
	ArchivePreviewCommand string `json:"archive_preview_command,omitempty"`
	ArchiveAvailability   string `json:"archive_availability"`
}

func psArchivePreviewCommand(slug, instance string) string {
	if !api.ValidAppSlug(slug) || !archiveLogInstancePattern.MatchString(instance) {
		return ""
	}
	return savedNameSuggestionCommand([]string{"logs", "--app", slug, "--archive", "--instance", instance, "--date", "yesterday", "--dry-run"})
}

// humanizeInstanceState maps the wire-level state string to a
// user-friendly rendering. The full vocabulary lives in
// pkg/state/machine.go:14-26 (parked / waking / cold_booting / running
// / snapshotting / stopped / failed) — issue #63 §1 lists the
// customer-facing subset (running | cold-booting | waking | sleeping |
// parked).
//
// Two translations:
//
//	parked → sleeping    (the dashboard badge wording; §6 uses the
//	                      euphemism so customers don't see a
//	                      stop-anxiety signal)
//	cold_booting → cold-booting  (snake → kebab so it reads as a
//	                              single hyphenated word, matching the
//	                              spec)
//
// All other states render verbatim — waking, running, snapshotting,
// stopped, failed — they read naturally and any silent rename would
// hide the wire vocabulary from operators tailing `gregale ps`.
func humanizeInstanceState(state string) string {
	switch state {
	case "parked":
		return "sleeping"
	case "cold_booting":
		return "cold-booting"
	}
	return state
}

// --- status ----------------------------------------------------------------

// cmdStatus prints the personal SLO snapshot from GET /status/slo.json.
// The endpoint is unauthenticated (spec §12 public status page), so a
// fresh CLI without a stored token still works. With a token, the
// numbers are the same fleet-wide ones; personal account SLOs land in
// a follow-up.
//
// --json (issue #63 §2) emits the raw api.StatusPage so pipelines can
// jq the SLO numbers. JSON tag set lives on the struct in
// pkg/api/dto.go — renames there propagate here automatically.
func cmdStatus(args []string) int {
	fs := newFlagSet(statusLiteral, flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "emit the raw status page as JSON")
	platform := fs.Bool("platform", false, "show Gregale's platform status")
	app := fs.String("app", "", "show this app instead of the linked one")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || *platform && *app != "" {
		PrintUsage(os.Stderr, "usage: gregale status [--app SLUG] | --platform [--json]", "status")
		return 1
	}
	if !*platform {
		target, ok, err := statusTarget(*app)
		if err != nil {
			return printErr("Could not read the linked project", err)
		}
		if ok {
			if *asJSON {
				jsonOutput = true
			}
			return cmdStatusCheckout(target)
		}
	}
	// Use the raw Client (not authedClient) so the public endpoint
	// works without a stored token. The Client still sends the bearer
	// header if present; apid mounts /status/slo.json on the PUBLIC
	// mux (server.go:359) before any auth middleware, so the token is
	// never inspected.
	client := NewClient(apiBase(), loadToken())
	page, err := client.GetStatusSLO(context.Background())
	if err != nil {
		return printErr("Status failed", err)
	}
	if *asJSON || jsonOutput {
		// Per-command --json (PR #66) OR top-level --json (issue #64 D1).
		// Marshal via the shared writeJSON helper so the DTO JSON tags
		// in pkg/api/dto.go are the single source of truth.
		return jsonOut(writeJSON(page))
	}
	// Each indicator names its target, so "degraded" says how far off it is
	// (retail-store feedback B8, 2026-11-17).
	_, _ = fmt.Fprintf(osStdout, "availability: %.2f%% (target ≥ %g%%)\n", page.APIAvailabilityPct, api.StatusTargetAPIAvailabilityPct)
	if page.WakeP95MS == nil {
		// The status query reports a p95 only from 20 platform wakes in 30
		// minutes, and omits it when Prometheus is unreachable (H10-46).
		_, _ = fmt.Fprintln(osStdout, "wake p95:     — (fewer than 20 wakes in the last 30 min, or wake metrics unavailable)")
	} else {
		_, _ = fmt.Fprintf(osStdout, "wake p95:     %.0f ms (target ≤ %d ms, platform wakes, last 30 min)\n", *page.WakeP95MS, api.StatusTargetWakeP95MS)
	}
	_, _ = fmt.Fprintf(osStdout, "deployments ok: %.2f%% (target ≥ %d%%, last 24 h; failures caused by customer code are not counted)\n", page.BuildSuccessPct, api.StatusTargetDeploymentSuccessPct)
	_, _ = fmt.Fprintf(osStdout, "as of:        %s\n", page.AsOf.Format("2006-01-02 15:04:05 UTC"))
	// A healthy page's source names the telemetry backend, which is noise for
	// customers; a degraded one carries the reason the numbers are partial.
	if reason, degraded := strings.CutPrefix(page.Source, appmetrics.SourceDegradedPrefix); degraded {
		_, _ = fmt.Fprintf(osStdout, "degraded:     %s\n", reason)
	}
	return 0
}

// --- env -------------------------------------------------------------------

// cmdEnv dispatches environment and app-runtime environment workflows. The pull path
// writes a KEY-only .env template (empty values) per the §11/G2
// sealed-secrets boundary — the server never returns plaintext. The
// push path re-uses the secrets API PUT with the same rotation-hint
// flow as `gregale secrets set`; `--restart` opts into an immediate
// park-and-wake after every requested key has been persisted.
func cmdEnv(args []string) int {
	if len(args) == 0 || args[0] == "clone-status" && !fullEnvironmentCloneCLI() ||
		args[0] == "resume-automation" && !fullEnvironmentCloneCLI() && !environmentBranchCLI() {
		usage := "usage: gregale env <set|unset|list|create|pull|push|import|sync|diff|history|rollback|exec>"
		switch {
		case fullEnvironmentCloneCLI():
			usage = "usage: gregale env <set|unset|list|create|clone-status|resume-automation|pull|push|import|sync|diff|history|rollback|exec>"
		case environmentBranchCLI():
			// Branches copy their parent's automation paused too
			// (ADR-20261031193635 amendment 2026-11-17).
			usage = "usage: gregale env <set|unset|list|create|resume-automation|pull|push|import|sync|diff|history|rollback|exec>"
		}
		PrintUsage(osStderr, usage, "env")
		return 1
	}
	switch args[0] {
	case "history":
		return envHistory(args[1:])
	case "rollback":
		return envRollback(args[1:])
	case "exec":
		return envExec(args[1:])
	case "create":
		return envCreate(args[1:])
	case "clone-status":
		return envCloneStatus(args[1:])
	case "resume-automation":
		return envResumeAutomation(args[1:])
	case "pull":
		return envPull(args[1:])
	case "push":
		return envPush(args[1:])
	case "import":
		return envImport(args[1:])
	case "sync":
		return envSync(args[1:])
	case "diff":
		// ADR-117 PR-C: env-diff matrix as a text table.
		// Renders the same wire surface as GET /v1/apps/{slug}/env-diff
		// (the handler added in Commit 11). Security: secret
		// cells never reveal plaintext; env cells emit the
		// literal value (env is public). The renderer lives
		// in commands_env_diff.go.
		return envDiff(args[1:])
	}
	printCommandValidation(os.Stderr, "gregale env: unknown subcommand %q\n", args[0])
	// `env list` named no verb (Hunt 14 H14-63).
	parent, _ := lookupCliCommand("env")
	return unknownSubcommandChoices(os.Stderr, "env", parent, args[0])
}

func envAssignmentKeys(data []byte) map[string]struct{} {
	keys := make(map[string]struct{})
	for _, raw := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if pair, err := parseSecretsPair(stripDotenvExport(line)); err == nil {
			key := strings.TrimSpace(pair.Key)
			if api.ValidateSecretKey(key) == nil {
				keys[key] = struct{}{}
			}
		}
	}
	return keys
}

type envPushReceipt struct {
	AppSlug         string   `json:"app_slug"`
	Scope           string   `json:"scope"`
	Result          string   `json:"result"`
	UpdatedKeys     []string `json:"updated_keys"`
	UpdatedKeyCount int      `json:"updated_key_count"`
	// Plain reports `env push --plain`: the keys were written readable.
	Plain                    bool             `json:"plain,omitempty"`
	ApplyMode                string           `json:"apply_mode"`
	RestartRequested         bool             `json:"restart_requested"`
	WakeID                   string           `json:"wake_id,omitempty"`
	FailedKey                string           `json:"failed_key,omitempty"`
	WaitForAckRequested      bool             `json:"wait_for_ack_requested,omitempty"`
	AcknowledgementStatus    string           `json:"acknowledgement_status,omitempty"`
	AcknowledgedKeys         []string         `json:"acknowledged_keys,omitempty"`
	InstanceID               string           `json:"instance_id,omitempty"`
	ObservedDeliveryVersions map[string]int64 `json:"observed_delivery_versions,omitempty"`
	Warnings                 []string         `json:"warnings,omitempty"`
}

func envPushFailure(receipt envPushReceipt, message string, err error) int {
	if jsonOutput {
		if code := jsonOut(writeJSON(receipt)); code != 0 {
			return code
		}
	}
	if len(receipt.UpdatedKeys) > 0 {
		return printConfigurationPartialError(message, err, receipt.AppSlug, receipt.Scope, "Environment values saved for the confirmed keys.", receipt.UpdatedKeys, receipt.WakeID)
	}
	return printErr(message, err)
}

func envPush(args []string) int {
	fs := newFlagSet("env push", flag.ContinueOnError)
	dryRun := fs.Bool("dry-run", false, "preview key changes, scan findings, and quota without uploading")
	app := fs.String("app", "", "app slug")
	scope := fs.String("scope", "", "env scope (defaults to linked project environment)")
	in := fs.String("f", ".env", "input file (default .env)")
	fromStdin := fs.Bool("from-stdin", false, "read KEY=VALUE pairs from stdin (one per line)")
	waitForAck := fs.Bool("wait-for-ack", false, "wait for application acknowledgements for uploaded keys")
	timeout := fs.Duration("timeout", 2*time.Minute, "with --wait-for-ack: maximum restart and acknowledgement wait after uploading")
	restart := fs.Bool("restart", false, "restart app after applying changes (otherwise changes apply on next cold wake)")
	// --secret-scan reports pairs that look like known credentials. env push
	// seals every value, so in the default mode a finding is a note and the
	// pair is still pushed; strict refuses the whole push.
	secretScan := fs.String("secret-scan", "on", "note pairs that match known credential patterns; all pushed values are sealed (on|off|strict|source-tree; strict refuses the push)")
	noGuard := fs.Bool("no-guard", false, "do not open a config guard for these changes (ADR-1451)")
	plain := fs.Bool("plain", false, "store the pairs as readable, non-secret variables; refuses values that look like credentials")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	timeoutSpecified := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "timeout" {
			timeoutSpecified = true
		}
	})
	if *timeout <= 0 || (timeoutSpecified && !*waitForAck) {
		return printErr("Invalid env wait options", errors.New("--timeout applies only with --wait-for-ack (add it to wait for the restart and acknowledgements); --restart alone does not wait"))
	}
	if *plain && *waitForAck {
		return printErr("Invalid --plain", errors.New("--wait-for-ack waits for sealed secret delivery; plain variables apply on the next cold wake or with --restart"))
	}
	secretScanMode, secretScanErr := parseSecretScanFlag(*secretScan)
	if secretScanErr != nil {
		PrintFail(os.Stderr, "%s", secretScanErr)
		return 1
	}
	resolvedApp, resolveErr := resolveAppFlagOrContext(*app)
	appSource := targetValueSource(*app, resolvedApp)
	if resolveErr == nil {
		*app = resolvedApp
	} else if !errors.Is(resolveErr, errProjectContextNotFound) {
		return printErr("Could not read local project context", resolveErr)
	}
	if *app == "" {
		PrintUsage(os.Stderr, "usage: gregale env push --app <slug> [--env <name>] [-f .env | --from-stdin] [--restart] [--dry-run] (or run `gregale link <project-slug>`)", "env")
		return 1
	}
	resolvedScope, scopeErr := resolveEnvironmentFlagOrContext(*scope)
	if scopeErr != nil {
		return printErr("Could not read local project context", scopeErr)
	}
	scopeSource := targetValueSource(*scope, resolvedScope)
	*scope = resolvedScope
	if *fromStdin && *in != ".env" {
		// fs.Changed isn't available pre-Go-1.21 in some toolchains;
		// the default for -f is ".env", so anything else means the
		// customer explicitly named a file. Mutually exclusive with
		// --from-stdin so we never read both.
		PrintFail(os.Stderr, "--from-stdin and -f are mutually exclusive")
		return 1
	}
	type pair struct{ k, v string }
	var pairs []pair
	if *fromStdin {
		// Issue #63 §3: respect the --from-stdin semantics already used
		// by `gregale secrets set` (commands3.go:92). Tests pipe a string
		// into osStdin (commands5_test.go); customers pipe a heredoc
		// or process substitution. Same line cap (64 KB) — Scale's
		// SecretValueMaxBytes (32 KB) plus the key name fits, anything
		// larger truncates and the apid byte cap rejects.
		scanner := newKeyValueScanner(bufio.NewScanner(osStdin))
		lineNo := 0
		for scanner.Scan() {
			lineNo++
			line := strings.TrimSpace(scanner.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			startLine := lineNo
			line, err := joinDotenvQuotedLines(scanner, line, &lineNo)
			if err != nil {
				return printErr("Bad stdin line", err)
			}
			p, err := parseDotenvLine(line)
			if err != nil {
				return printErr("Bad stdin line", fmt.Errorf("line %d: %w", startLine, err))
			}
			pairs = append(pairs, pair{k: p.Key, v: p.Value})
		}
		if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
			return printErr("Read stdin", keyValueScanErr(err))
		}
	} else {
		f, err := openCustomerFile(*in)
		if err != nil {
			return printErr("Could not read .env", err)
		}
		defer func() { _ = f.Close() }()
		// Reuse parseSecretsPair from commands3.go (single '=' split, same
		// edge cases). Skip blanks + comments ourselves so the parser sees
		// only candidate lines.
		scanner := newKeyValueScanner(bufio.NewScanner(f))
		lineNo := 0
		for scanner.Scan() {
			lineNo++
			line := strings.TrimSpace(scanner.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			startLine := lineNo
			line, err := joinDotenvQuotedLines(scanner, line, &lineNo)
			if err != nil {
				return printErr("Bad .env line", err)
			}
			p, err := parseDotenvLine(line)
			if err != nil {
				return printErr("Bad .env line", fmt.Errorf("line %d: %w", startLine, err))
			}
			pairs = append(pairs, pair{k: p.Key, v: p.Value})
		}
		if err := scanner.Err(); err != nil {
			return printErr("Read .env", keyValueScanErr(err))
		}
	}
	if len(pairs) == 0 {
		PrintFail(os.Stderr, "no KEY=VALUE pairs in input")
		return 1
	}
	// Every key is checked before the first write: a bad key on line 3
	// stopped the push after lines 1 and 2 were saved (Hunt 32 H32-68).
	for i, p := range pairs {
		if problem := api.ValidateSecretKey(p.k); problem != nil {
			return printErr("Invalid secret key", fmt.Errorf("pair %d (%s): %s; nothing was written", i+1, p.k, problem.Detail))
		}
	}
	// ADR-20261128195037 §1.4: a plain value is readable, so --plain refuses
	// the whole push when any value looks like a credential.
	if *plain && secretScanMode.isScanEnabled() {
		values := make([][2]string, len(pairs))
		for i, p := range pairs {
			values[i] = [2]string{p.k, p.v}
		}
		if err := refusePlainCredentials(values); err != nil {
			return printErr("Refusing to store a credential as plain", fmt.Errorf("%w; nothing was written", err))
		}
	}
	if *dryRun {
		previewPairs := make([]secretsPair, len(pairs))
		for i, p := range pairs {
			previewPairs[i] = secretsPair{Key: p.k, Value: p.v}
		}
		origin := *in
		if *fromStdin {
			origin = "<stdin>"
		}
		return previewEnvPush(*app, *scope, previewPairs, origin, secretScanMode, *restart, secretSetWaitOptions{enabled: *waitForAck, timeout: *timeout})
	}
	// Secret-scan pass: scan the parsed pairs (in-memory; no file I/O
	// because the values are already in hand) for known credential
	// patterns. Without --plain env push writes every pair to the sealed
	// store, so a finding is reported as a note on what is being sealed
	// and the pair is still pushed; dropping it left apps without the
	// credential the .env file was pushed to deliver. Strict mode still
	// refuses the push. A --plain push is checked above instead.
	if secretScanMode.isScanEnabled() && !*plain {
		origin := envPushOrigin(*in, *fromStdin)
		scanPairs := make([]secretscan.Pair, len(pairs))
		for i, p := range pairs {
			scanPairs[i] = secretscan.Pair{Key: p.k, Value: p.v}
		}
		findings := secretscan.ScanEnvPairs(scanPairs, origin)
		// Strict mode: same shape as deploy's StrictSecretScanError so
		// the printErr dispatcher renders the unified 422 envelope.
		// ScanEnvPairs already stamps a 1-indexed Line on each
		// Finding (the pair-index in the .env file), so we forward
		// it as-is rather than rewriting Line=0 — the JSON envelope's
		// `secret_findings[].line` and the text-mode `:N` renderer
		// both depend on the contract documented in
		// pkg/secretscan/scan.go.
		if secretScanMode.isStrict() && len(findings) > 0 {
			wireFindings := make([]secretscan.Finding, 0, len(findings))
			for _, f := range findings {
				wireFindings = append(wireFindings, secretscan.Finding{
					File:     origin,
					Line:     f.Line,
					Key:      f.Key,
					Provider: f.Provider,
					Severity: f.Severity,
					Snippet:  f.Snippet,
				})
			}
			return printErr("Secret scan rejected the push",
				&StrictSecretScanError{Findings: wireFindings,
					Hint: "move detected secrets to `gregale env set` (see " + cliDocsURL + ")"})
		}
		renderEnvPushScanNotes(findings, osStderr)
	}
	// prod 2026-11-20: an `EMPTY=` line was refused by the API after the
	// keys before it were saved, so the push half-applied and --restart
	// never ran. Empty values are skipped up front instead.
	nonEmpty := make([]pair, 0, len(pairs))
	for _, p := range pairs {
		if p.v == "" {
			PrintWarn(osStderr, "%s has no value and was not pushed; to remove it, run `gregale env unset %s %s`", p.k, *app, p.k)
			continue
		}
		nonEmpty = append(nonEmpty, p)
	}
	if len(nonEmpty) == 0 {
		PrintFail(os.Stderr, "every KEY=VALUE pair has an empty value; nothing was pushed")
		return 1
	}
	pairs = nonEmpty
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if *noGuard {
		client = client.WithoutConfigGuard()
	}
	printMutationTarget(*app, *scope, appSource, scopeSource)
	receipt := envPushReceipt{
		AppSlug: *app, Scope: scopeOrDefault(*scope), Result: "applied",
		UpdatedKeys: []string{}, ApplyMode: "next_cold_wake", Plain: *plain,
	}
	write := client.SetSecretWithScope
	if *plain {
		write = func(ctx context.Context, app, key, value, scope string) error {
			return client.PutAppEnvInScope(ctx, app, scope, key, value)
		}
	}
	for _, p := range pairs {
		if err := write(context.Background(), *app, p.k, p.v, *scope); err != nil {
			receipt.Result, receipt.FailedKey = "partial", p.k
			return envPushFailure(receipt, "Set "+p.k+" failed", err)
		}
		receipt.UpdatedKeys = append(receipt.UpdatedKeys, p.k)
		receipt.UpdatedKeyCount++
		if !jsonOutput {
			PrintOK(osStdout, "%s set (scope=%s)", p.k, scopeOrDefault(*scope))
			warnPlatformOwnedEnvKey(p.k)
		}
	}
	printConfigGuardNotice(context.Background(), client, *app, *scope)
	if *waitForAck {
		return finishEnvPushWait(context.Background(), client, receipt, *restart, *timeout)
	}
	if *restart {
		// Runtime configuration must not use the ordinary snapshot restart:
		// capturing process memory would preserve the previous environment.
		// Like `env set --restart`, only the pushed scope's workloads restart.
		wakeID, parked, err := restartAfterSecretChange(context.Background(), client, *app, *scope)
		if err != nil {
			receipt.Result = "restart_failed"
			return envPushFailure(receipt, "Restart failed", err)
		}
		if parked {
			receipt.Warnings = append(receipt.Warnings, parkedSecretChangeNote)
			if jsonOutput {
				return jsonOut(writeJSON(receipt))
			}
			PrintOK(osStdout, "%s", parkedSecretChangeNote)
			return 0
		}
		receipt.ApplyMode = "fresh_restart_requested"
		receipt.RestartRequested, receipt.WakeID = true, wakeID
		if jsonOutput {
			return jsonOut(writeJSON(receipt))
		}
		PrintOK(osStdout, "Restart requested after env update (wake_id=%s)", wakeID)
		printSecretUpdateNextSteps(*app, *scope, wakeID, receipt.UpdatedKeys...)
		return 0
	}
	// Default semantics are deliberately lazy: the API keeps live
	// instances on their existing environment and the next cold wake picks up
	// the persisted values. Say this even when no key was a re-PUT — a new
	// key is just as invisible to already-running processes as a rotation.
	if jsonOutput {
		return jsonOut(writeJSON(receipt))
	}
	PrintWarn(osStdout, "Updated env values apply on the next cold wake; running instances keep their current environment. Use --restart to apply now.")
	printSecretUpdateNextSteps(*app, *scope, "", receipt.UpdatedKeys...)
	return 0
}

// envPushOrigin names the push input the way scan findings and hints show it.
func envPushOrigin(path string, fromStdin bool) string {
	if fromStdin {
		return "<stdin>"
	}
	return path
}

// renderEnvPushScanNotes tells the caller which pushed values look like
// known credentials. They are sealed like every env push value, so this is
// information, not a warning to act on. Stderr-only so
// `gregale env push --json | jq` keeps a clean stdout JSON envelope.
//
//	→ STRIPE_SECRET_KEY (.env:12) looks like a stripe_live credential; sealed
func renderEnvPushScanNotes(findings []secretscan.Finding, w io.Writer) {
	for _, f := range findings {
		writeStatus(w, GlyphProgress, "%s (%s:%d) looks like a %s credential; sealed", f.Key, f.File, f.Line, f.Provider)
	}
}

// openCustomerFile opens any customer-supplied file path with defense
// against symlink-mediated content exfiltration. Used by both:
//
//	gregale env push -f .env --app x        (cmdEnvPush)
//	gregale deploy --tarball source.tar.gz  (Client.DeployTarball)
//
// Without this guard, a customer could `ln -s /etc/passwd .env` (or
// any other readable file) and then `gregale env push -f .env --app x`.
// The scanner would feed the file's lines through parseSecretsPair;
// anything matching KEY=VALUE would be PUT to the server. The parallel
// `gregale deploy --tarball` attack is byte-exfiltration: whatever the
// symlink points at gets streamed verbatim into the multipart source
// part and ends up in the build artefact the builder microVM ingests.
//
// Validate the final component before opening so a non-regular path cannot
// block the CLI. Open with no-follow and nonblocking flags to protect the
// same boundary if a path is replaced before open. Match the opened file
// and the path to the file that passed the pre-open check. Parent directory
// symlinks are supported, including macOS's /var alias.
func openCustomerFile(path string) (*os.File, error) {
	return localfile.OpenRegular(path)
}

// --- app scale / rename (called from cmdAppDispatch) ------------------------

const appScaleUsage = "usage: gregale app scale <slug> [--interactive | --plan [--out PATH] [--postgres-pool-max N] | --apply PLAN.json --confirm] [--environment SLUG] [--size micro|small|medium|large|xlarge] [--ram N] [--cpu-millicores 250|500|1000] [--max-concurrency N] [--spare-instances N] [--concurrency-overflow queue|drop] [--max-queue-depth N] [--max-queue-wait DURATION|--max-queue-wait-ms N] [--wake-max-queue-depth N] [--wake-max-queue-wait-seconds N] [--idle SEC] [--request-timeout SEC] [--min N] [--warm-pool-size N] [--autoscale-target-rps N] [--autoscale-target-cpu-pct N] [--warm-snapshot] [--no-warm-snapshot] [--warm-snapshot-min-requests N] [--warm-snapshot-min-ms N] [--require-authn] [--no-require-authn] [--head-wakes[=true|false]] [--crawler-policy wake|cached|block] [--health-path PATH] [--health-path-wakes] [--no-health-path-wakes] [--app-protocol http1|http2|grpc]"

// cmdAppScale is the subcommand form of `gregale app <slug> scale ...`.
// Uses the same fs.Visit pattern so 0 is distinguishable from "unset".
func cmdAppScale(slug string, args []string) int {
	for _, arg := range args {
		if isAppScaleSplitArg(arg) {
			return cmdAppScaleSuggest(slug, args)
		}
	}
	if hasHelpFlag(args) {
		command, _ := lookupCliCommand("app")
		printManifestHelp(osStdout, command, append([]string{slug, "scale"}, args...))
		return 0
	}
	fs := newFlagSet("app scale", flag.ContinueOnError)
	interactive := fs.Bool("interactive", false, "choose resource settings with a guided preview and confirmation")
	planOnly := fs.Bool("plan", false, "show the proposed change, plan limits and resident-usage estimate without applying it")
	planOutput := fs.String("out", "", "write a reusable reviewed plan to a new JSON file (requires --plan)")
	postgresPoolMax := fs.Int("postgres-pool-max", 0, "total PostgreSQL connections per replica per bound database (preview assumption)")
	applyPlan := fs.String("apply", "", "apply a saved scale plan JSON file")
	confirmPlan := fs.Bool("confirm", false, "confirm applying the saved plan (requires --apply)")
	// app scale applies without a prompt; --yes is accepted so scripts that
	// pass it to every mutating command do not fail (prod 2026-11-15).
	_ = fs.Bool("yes", false, "accepted for scripts; app scale applies without a prompt")
	environment := fs.String("environment", "", "edit this project environment's workload settings")
	workloadRevision := int64(-1)
	ram := fs.Int("ram", 0, "update RAM (MB)")
	cpuMillicores := fs.Int("cpu-millicores", 0, "cap CPU at 250 or 500 millicores; 1000 leaves it uncapped")
	profile := new(string)
	resourceSizeFlag(fs, profile, "update named resource size: micro|small|medium|large|xlarge")
	conc := fs.Int("max-concurrency", 0, "update the maximum instances (replicas) the app scales to")
	concurrencyOverflow := fs.String("concurrency-overflow", "", "saturated concurrency behavior: queue|drop")
	maxQueueDepth := fs.Int("max-queue-depth", 0, "maximum queued requests at warm saturation (0 = plan default)")
	maxQueueWait := fs.Duration("max-queue-wait", 0, "maximum warm-saturation wait as a duration, for example 750ms or 2s (0 = plan default)")
	maxQueueWaitMS := fs.Int("max-queue-wait-ms", 0, "maximum queued concurrency wait in milliseconds (0 = plan default)")
	wakeMaxQueueDepth := fs.Int("wake-max-queue-depth", 0, "per-app cold-wake waiter cap (0 = plan default)")
	wakeMaxQueueWaitSeconds := fs.Int("wake-max-queue-wait-seconds", 0, "per-app cold-wake wait budget in seconds (0 = plan default, max 60)")
	// ADR-20261022203523 dark launch: a hidden flag. It parses, but stays
	// out of help, completions, man pages and the generated reference until
	// FAAS_PER_INSTANCE_CONCURRENCY_ACCOUNTS admits every account; apid
	// answers an unlisted account as for an unknown field.
	perInstanceConcurrency := fs.Int("per-instance-concurrency", 0, "requests one instance serves at once; the next request scales out (0 = the platform default)")
	spareInstances := fs.Int("spare-instances", 0, "ready instances to keep above current demand while the app is serving; billed as running (Pro and Scale)")
	idle := fs.Int("idle", 0, "update idle timeout (seconds)")
	requestTimeout := fs.Int("request-timeout", 0, "per-app request timeout in seconds (0 = plan default, max 30)")
	min := fs.Int("min", 0, "min instances kept warm (Pro/Scale only; 0 = scale to zero)")
	rps := fs.Int("autoscale-target-rps", 0, "per-instance RPS target for reactive scale-up (Hobby+/0 = disable)")
	cpu := fs.Int("autoscale-target-cpu-pct", 0, "per-instance CPU%% target for reactive scale-up (Pro+ only; 1-100; 0 = disable)")
	// Issue #470 / PR C / ADR-074: warm-snapshot opt-in flags.
	// Mirror commands2.go:cmdApp so `gregale app <slug> scale --warm-snapshot`
	// is the canonical ES-2.4 form.
	warm := fs.Bool("warm-snapshot", false, "enable warm-snapshot tier (Pro/Scale only)")
	noWarm := fs.Bool("no-warm-snapshot", false, "disable warm-snapshot tier")
	warmMinReq := fs.Int("warm-snapshot-min-requests", 0, "warm-snapshot min-request gate (1..100; 0 = use server default)")
	warmMinMs := fs.Int("warm-snapshot-min-ms", 0, "warm-snapshot min-ms-since-ready gate (100..60000; 0 = use server default)")
	warmPool := fs.Int("warm-pool-size", 0, "paused warm-pool size (Hobby+; 0 = disable)")
	// Issue #560: per-deployment token gate. Mirror commands2.go:cmdApp
	// so the canonical `gregale app <slug> scale --require-authn` form
	// keeps parity with the top-level `gregale app <slug> --require-authn`
	// form. Pro/Scale only — the API rejects Free/Hobby with 403
	// plan_require_authn_not_allowed, which surfaces as a "Scale failed"
	// error with the API's problem code.
	requireAuthn := fs.Bool("require-authn", false, "require Authorization: Bearer <token> on every request (Pro/Scale only)")
	noRequireAuthn := fs.Bool("no-require-authn", false, "drop the token requirement; a bearer-protected public URL opens, an IP allowlist, basic auth or internal_only setting stays")
	headWakes := fs.Bool("head-wakes", false, "wake a parked app for HEAD / instead of using the cached edge answer")
	crawlerPolicy := fs.String("crawler-policy", "", "known monitor/crawler policy: wake|cached|block")
	healthPath := fs.String("health-path", "", "monitor-facing health path (default /healthz)")
	healthPathWakes := fs.Bool("health-path-wakes", false, "allow health probes to wake the app (Pro/Scale only)")
	noHealthPathWakes := fs.Bool("no-health-path-wakes", false, "answer health probes at the edge without waking")
	// ADR-124: per-app wire-protocol selector (scale path).
	// Mirrors commands2.go:cmdApp — single string flag, empty
	// value = no change. Free + grpc = 403 server-side.
	appProtocol := fs.String("app-protocol", "", "wire-protocol selector: http1|http2|grpc (omit to leave unchanged)")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	if *warm && *noWarm {
		return printErr("Invalid flags", fmt.Errorf("--warm-snapshot and --no-warm-snapshot are mutually exclusive"))
	}
	// Issue #560: mutual exclusion check for the require-authn pair.
	// Mirrors the warm-snapshot guard above — symmetric flag pairs
	// intentionally use a usage error (not a silent last-one-wins) so
	// the customer sees the conflict instead of an unexpected PATCH.
	// The plan gate runs server-side; the CLI's job is to keep the
	// flag pair consistent.
	if *requireAuthn && *noRequireAuthn {
		return printErr("Invalid flags", fmt.Errorf("--require-authn and --no-require-authn are mutually exclusive"))
	}
	explicit := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	if explicit["postgres-pool-max"] {
		if !*planOnly || !explicit["max-concurrency"] {
			return printErr("Invalid scale plan flags", fmt.Errorf("--postgres-pool-max requires --plan and --max-concurrency"))
		}
		if *postgresPoolMax < 1 || *postgresPoolMax > api.PostgresPoolMaxAccepted {
			return printErr("Invalid --postgres-pool-max", fmt.Errorf("must be between 1 and %d", api.PostgresPoolMaxAccepted))
		}
	}
	if *interactive {
		if explicit["plan"] || explicit["out"] || explicit["apply"] || explicit["confirm"] || appScaleHasSettingFlags(explicit) {
			return printErr("Invalid interactive scale flags", fmt.Errorf("--interactive accepts only --environment; enter settings in the guided flow"))
		}
		if jsonOutput || nonInteractive || !stdinIsTTY() || !stdoutIsTTY() {
			return printErr("Interactive terminal required", fmt.Errorf("--interactive requires terminal input and output; use --plan with setting flags for scripts or JSON"))
		}
		return cmdAppScaleInteractive(slug, *environment)
	}
	if explicit["apply"] {
		if *applyPlan == "" || !*confirmPlan || explicit["plan"] || explicit["out"] || explicit["environment"] || appScaleHasSettingFlags(explicit) {
			return printErr("Invalid scale plan flags", fmt.Errorf("--apply requires a plan file and --confirm; do not combine it with --plan, --out, --environment or setting flags"))
		}
		return cmdAppScaleApplyPlan(slug, *applyPlan)
	}
	if explicit["confirm"] {
		return printErr("Invalid scale plan flags", fmt.Errorf("--confirm requires --apply PLAN.json"))
	}
	if explicit["out"] && (*planOutput == "" || !*planOnly) {
		return printErr("Invalid scale plan flags", fmt.Errorf("--out PATH requires --plan"))
	}
	queueWaitMS, setQueueWait, err := cliQueueWaitMilliseconds(*maxQueueWaitMS, *maxQueueWait, explicit["max-queue-wait-ms"], explicit["max-queue-wait"])
	if err != nil {
		return printErr("Invalid concurrency policy", err)
	}
	var req api.UpdateAppRequest
	if explicit["ram"] {
		if *ram <= 0 {
			return printErr("Invalid --ram", fmt.Errorf("must be greater than zero; got %d", *ram))
		}
		v := *ram
		req.RAMMB = &v
	}
	if explicit["cpu-millicores"] {
		v := *cpuMillicores
		req.CPUMillicores = &v
	}
	if resourceSizeSet(explicit) {
		req.ResourceProfile = profile
	}
	if explicit["max-concurrency"] {
		v := *conc
		req.MaxConcurrency = &v
	}
	if explicit["concurrency-overflow"] || explicit["max-queue-depth"] || setQueueWait || explicit["wake-max-queue-depth"] || explicit["wake-max-queue-wait-seconds"] || explicit["per-instance-concurrency"] || explicit["spare-instances"] {
		if explicit["per-instance-concurrency"] && *perInstanceConcurrency < 0 {
			return printErr("Invalid concurrency policy", errNegativePerInstanceConcurrency(*perInstanceConcurrency))
		}
		client, err := authedClient()
		if err != nil {
			return printErr("Not logged in", err)
		}
		policy, err := cliScalingPolicyPatchWithQueues(context.Background(), environmentAppClient{Client: client, environment: *environment, revision: &workloadRevision}, slug, *concurrencyOverflow, queueWaitMS, *maxQueueDepth, explicit["concurrency-overflow"], setQueueWait, explicit["max-queue-depth"], *wakeMaxQueueDepth, *wakeMaxQueueWaitSeconds, explicit["wake-max-queue-depth"], explicit["wake-max-queue-wait-seconds"])
		if err != nil {
			return printErr("Invalid concurrency policy", err)
		}
		if explicit["per-instance-concurrency"] {
			policy.PerInstanceConcurrency = *perInstanceConcurrency
		}
		if explicit["spare-instances"] {
			policy.SpareInstances = *spareInstances
		}
		if explicit["min"] {
			// The policy was copied from the app, so it holds the old floor.
			policy.MinInstances = *min
		}
		req.ScalingPolicy = policy
	}
	if explicit["idle"] {
		v := *idle
		req.IdleTimeoutS = &v
	}
	if explicit["request-timeout"] {
		v := *requestTimeout
		req.RequestTimeoutS = &v
	}
	if explicit["min"] {
		v := *min
		req.MinInstances = &v
	}
	if explicit["autoscale-target-rps"] {
		v := *rps
		req.AutoscaleTargetRPS = &v
	}
	if explicit["autoscale-target-cpu-pct"] {
		v := *cpu
		req.AutoscaleTargetCPUPct = &v
	}
	if explicit["warm-snapshot"] {
		v := true
		req.WarmSnapshotEnabled = &v
	}
	if explicit["no-warm-snapshot"] {
		v := false
		req.WarmSnapshotEnabled = &v
	}
	if explicit["warm-snapshot-min-requests"] {
		v := *warmMinReq
		req.WarmSnapshotMinRequests = &v
	}
	if explicit["warm-snapshot-min-ms"] {
		v := *warmMinMs
		req.WarmSnapshotMinMs = &v
	}
	if explicit["warm-pool-size"] {
		v := *warmPool
		req.WarmPoolSize = &v
	}
	// Issue #560: require-authn pair coalesces to a single *bool on
	// the wire so the apid side sees one canonical field. Each flag
	// of the pair sets an explicit value; the no-op guard below
	// checks `req.RequireAuthn == nil` to keep an unrelated `scale`
	// invocation (e.g. `--ram`) on the Update path.
	if explicit["require-authn"] {
		v := true
		req.RequireAuthn = &v
	}
	if explicit["no-require-authn"] {
		v := false
		req.RequireAuthn = &v
		client, err := authedClient()
		if err != nil {
			return printErr("Not logged in", err)
		}
		current, err := (environmentAppClient{Client: client, environment: *environment, revision: &workloadRevision}).GetApp(context.Background(), slug)
		if err != nil {
			return printErr("Could not fetch app", err)
		}
		req.PublicAuth = openPublicAuthAfterTokenRemoval(current)
		if req.PublicAuth == nil {
			fmt.Fprintf(os.Stderr, "Public URL access stays %s; use `gregale app %s --public-auth open` to remove it.\n", current.PublicAuth.Mode, slug)
		}
	}
	if explicit["head-wakes"] {
		v := *headWakes
		req.HeadWakes = &v
	}
	if explicit["crawler-policy"] {
		v := *crawlerPolicy
		switch v {
		case api.CrawlerPolicyWake, api.CrawlerPolicyCached, api.CrawlerPolicyBlock:
		default:
			return printErr("Invalid --crawler-policy", fmt.Errorf("must be 'wake', 'cached', or 'block'; got %q", v))
		}
		req.CrawlerPolicy = &v
	}
	if *healthPathWakes && *noHealthPathWakes {
		return printErr("Invalid flags", fmt.Errorf("--health-path-wakes and --no-health-path-wakes are mutually exclusive"))
	}
	if explicit["health-path"] {
		v := *healthPath
		req.HealthPath = &v
		warnRootHealthPath(v)
	}
	if explicit["health-path-wakes"] {
		v := true
		req.HealthPathWakes = &v
	}
	if explicit["no-health-path-wakes"] {
		v := false
		req.HealthPathWakes = &v
	}
	// ADR-124: per-app wire-protocol selector. Closed-set
	// validation mirrors commands2.go:cmdApp — local check
	// surfaces a usage error before the round-trip.
	if explicit["app-protocol"] {
		v := *appProtocol
		if !api.IsValidAppProtocol(v) {
			return printErr("Invalid --app-protocol",
				fmt.Errorf("must be 'http1', 'http2', or 'grpc'; got %q", v))
		}
		req.AppProtocol = &v
	}
	if req.RAMMB == nil && req.CPUMillicores == nil && req.ResourceProfile == nil && req.MaxConcurrency == nil && req.ScalingPolicy == nil && req.RequestTimeoutS == nil &&
		req.IdleTimeoutS == nil && req.MinInstances == nil &&
		req.AutoscaleTargetRPS == nil && req.AutoscaleTargetCPUPct == nil &&
		req.WarmSnapshotEnabled == nil && req.WarmSnapshotMinRequests == nil && req.WarmSnapshotMinMs == nil && req.WarmPoolSize == nil &&
		req.RequireAuthn == nil && req.PublicAuth == nil && req.AppProtocol == nil && req.HeadWakes == nil && req.CrawlerPolicy == nil && req.HealthPath == nil && req.HealthPathWakes == nil {
		PrintUsage(os.Stderr, appScaleUsage, "apps")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	appClient := environmentAppClient{Client: client, environment: *environment, revision: &workloadRevision}
	if *planOnly {
		var expectedWorkloadRevision *int64
		if *environment != "" && workloadRevision >= 0 {
			revision := workloadRevision
			expectedWorkloadRevision = &revision
		}
		// The preview's read pins its own revision, so a change since the
		// merge reads above shows up as a different one.
		observed := int64(-1)
		previewClient := environmentAppClient{Client: client, environment: *environment, revision: &observed}
		return cmdAppScalePlan(client, previewClient, slug, *environment, req, *planOutput, expectedWorkloadRevision, *postgresPoolMax)
	}
	printAppSettingsTarget(slug, *environment, "explicit --environment", req)
	updated, err := appClient.UpdateApp(context.Background(), slug, req)
	if err != nil {
		return printErr("Scale failed", explainPerInstanceConcurrencyRefusal(err, explicit["per-instance-concurrency"]))
	}
	if jsonOutput {
		return jsonOut(writeJSON(updated))
	}
	printAppSettingsReceipt(slug, *environment, req)
	if explicit["min"] && *min > 0 && updated.Status == "evicted_cold" {
		// A parked app keeps parked until a real wake (H5-54), so the floor
		// does not start an instance on its own (Hunt 14 H14-94).
		PrintOK(osStdout, "%s", parkedMinInstancesNote(slug, *min))
	}
	if explicit["min"] && *min > 0 {
		// Silent on Whoami failure (mid-rotation token, transient
		// API blip). The cost echo is a transparency affordance;
		// don't surface an unrelated auth issue right after a
		// successful update.
		if acct, err := client.Whoami(context.Background()); err == nil {
			printResidentCostEcho(api.Plan(acct.Plan), updated.RAMMB, *min)
		}
	}
	return 0
}

// parkedMinInstancesNote tells the owner that a floor set on a parked app
// waits for the next wake.
func parkedMinInstancesNote(slug string, floor int) string {
	return fmt.Sprintf("App is parked; the floor of %d starts holding after its next wake. Run gregale app wake %s to start it now.", floor, slug)
}

// cmdAppRename swaps an app's slug atomically. The server validates the
// new slug (same regex as CreateApp) and returns 409 CodeAppRenameFailed
// on collisions, which client.go surfaces as APIError.
func cmdAppRename(slug, newSlug string) int {
	if !validCLISlug(newSlug) {
		PrintFail(os.Stderr, "invalid slug (3-40 chars, lowercase letters/digits/hyphens, no leading/trailing hyphen)")
		return 1
	}
	if newSlug == slug {
		// Idempotent no-op so the customer can re-run safely.
		if jsonOutput {
			return jsonOut(writeJSON(map[string]any{"slug": slug, "renamed": false}))
		}
		PrintOK(osStdout, "%s already has that slug", slug)
		return 0
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	updated, err := client.RenameApp(context.Background(), slug, newSlug)
	if err != nil {
		return printErr("Rename failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(updated))
	}
	// The mid-string `→` here is a semantic from-to arrow (rename
	// from old slug to new slug), not the §3.2 "in-progress" symbol.
	// It stays as a literal even when stdout is not a TTY: in pipes
	// and CI logs the arrow is still load-bearing for distinguishing
	// "old" from "new". The leading glyph goes through PrintOK so the
	// §3.2 NO_COLOR rule still applies to the status-indicator half.
	PrintOK(osStdout, "Renamed %s → %s", slug, updated.Slug)
	// The old hostname answers 404 at once (prod hunt r58); help said so,
	// the result did not, so clients kept the dead URL.
	if newURL := canonicalAppURL(updated); strings.Contains(newURL, "://"+updated.Slug+".") {
		oldURL := strings.Replace(newURL, "://"+updated.Slug+".", "://"+slug+".", 1)
		_, _ = fmt.Fprintf(osStdout, "Now serving at %s; %s no longer routes.\n", newURL, oldURL)
	}
	if path, ok := followRenameInSavedContext(".", slug, updated.Slug); ok {
		PrintOK(osStdout, "Updated %s to the new name", path)
	}
	return 0
}

// followRenameInSavedContext points the saved context that covers dir at the
// renamed app. A context still naming the old slug made the next plain
// `gregale deploy` create a new app under the old name, without the renamed
// app's database, bucket or crons (prod 2026-11-19). A committed gregale.yaml
// is the customer's file and is left alone.
func followRenameInSavedContext(dir, oldSlug, newSlug string) (string, bool) {
	link, path, err := findProjectContext(dir)
	if err != nil || link.App != oldSlug || newSlug == "" {
		return "", false
	}
	link.App = newSlug
	root := filepath.Dir(filepath.Dir(path))
	if projectContextPath(root) != path {
		return "", false
	}
	saved, err := saveProjectContext(root, link)
	if err != nil {
		_, _ = fmt.Fprintf(osStderr, "warning: renamed %s but could not update %s: %v; run `gregale link --app %s` there\n", oldSlug, path, err, newSlug)
		return "", false
	}
	return saved, true
}

// cmdAppRestart requests a fresh snapshot restart for an app. The server
// performs the park and replacement wake asynchronously and returns a wake id
// for correlation with the wake timeline.
// cmdAppDispatch routes `gregale app <slug> ...` to either the new
// subcommand form (scale / rename / exec / security / routes / tcp) or the legacy
// flag-form (`gregale app <slug> --ram N`, `gregale app <slug>`).
// Pulled out of main.go so the switch stays small.
// linkedAppBeforeSettingsFlags puts the linked app in front of a settings
// change that names none: `gregale app --min 1` in a linked checkout took
// --min as the slug and refused "1" as a stray argument (prod hunt r40).
func linkedAppBeforeSettingsFlags(args []string) []string {
	if len(args) == 0 || !strings.HasPrefix(args[0], "-") || hasHelpFlag(args) {
		return args
	}
	for _, arg := range args {
		if arg == "--" {
			break
		}
		if arg == "--app" || strings.HasPrefix(arg, "--app=") || arg == "-app" || strings.HasPrefix(arg, "-app=") {
			return args
		}
	}
	if linked := linkedAppForMissingSlug(); linked != "" {
		return append([]string{linked}, args...)
	}
	return args
}

func cmdAppDispatch(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale app <slug> [scale|costs [--month YYYY-MM] [--json]|rename <new>|restart|exec -- <command> [args...]|security [--posture|--require-signed=true|false|--security-policy=off|warn|enforce]|egress-allowlist {show|add <cidr>|remove <cidr>|clear}|egress-ports {show|add <port>|remove <port>|clear}|network {show|doctor|blocked [--since 24h] [--limit N]|attach <network-id> --region REGION --cidrs CIDR[,CIDR...]|detach}|traffic-status|routes|tcp|streaming-cap|--ram N|--max-concurrency N|--idle SEC|--min N|--maintenance|--no-maintenance|--streaming-enabled|--no-streaming-enabled|--websocket-enabled|--no-websocket|--route-metrics|--no-route-metrics|--consumer-auth-mode optional|required|--platform-tenant-required|--no-platform-tenant-required]", "apps")
		return 1
	}
	if args[0] == subWait && hasSelectorFlag(args[1:]) {
		return cmdAppWaitSelected(args[1:])
	}
	if isAppProjectCommand(args) {
		return cmdAppProject(args)
	}
	args = linkedAppBeforeSettingsFlags(args)
	slug := args[0]
	if code, ok := cmdAppConditions(slug, args[1:]); ok {
		return code
	}
	if code, ok := cmdAppLabels(slug, args[1:]); ok {
		return code
	}
	if len(args) >= 2 {
		commandArgs := args[2:]
		switch args[1] {
		case subHealth:
			return cmdAppHealth(slug, commandArgs)
		case subChanges:
			return cmdAppChanges(slug, commandArgs)
		case subScale:
			return cmdAppScale(slug, commandArgs)
		case "scaling":
			return cmdAppScaling(slug, commandArgs)
		case "costs":
			return cmdAppCosts(slug, commandArgs)
		case subRename:
			// Rename does not prompt; --yes is accepted for scripts that pass
			// it to every mutating command (r145: it printed bare usage).
			renameArgs := make([]string, 0, len(args))
			for _, a := range args {
				if a != "--yes" && a != "-y" {
					renameArgs = append(renameArgs, a)
				}
			}
			if len(renameArgs) != 3 {
				PrintUsage(os.Stderr, "usage: gregale app <slug> rename <new-slug>", "apps")
				return 1
			}
			return cmdAppRename(slug, renameArgs[2])
		case subRestart:
			return cmdAppRestart(slug, commandArgs)
		case subExec:
			return cmdAppExec(slug, commandArgs)
		case "cp":
			return cmdAppCopy(slug, commandArgs)
		case "port-forward":
			return cmdAppPortForward(slug, commandArgs)
		case "tasks":
			return cmdAppTasks(slug, commandArgs)
		case subSecurity:
			return cmdAppSecurity(slug, commandArgs)
		case subEgressAllowlist:
			return cmdAppEgressAllowlist(slug, commandArgs)
		case subEgressPorts:
			return cmdAppEgressPorts(slug, commandArgs)
		case subNetwork:
			return cmdAppNetwork(slug, commandArgs)
		case "traffic-status":
			return cmdAppTrafficStatus(slug, commandArgs)
		case subRoutes:
			return cmdAppsRoutes(slug, commandArgs)
		case subTCPListeners:
			return cmdAppsTCP(slug, commandArgs)
		case subUDPListeners:
			return cmdAppsUDP(slug, commandArgs)
		case subStreamingCap:
			return cmdAppsStreamingCap(slug, commandArgs)
		case subProtection:
			return cmdAppProtection(slug, commandArgs)
		case subStaticEgressIP:
			return cmdAppStaticEgressIP(slug, commandArgs)
		}
	}
	// Backwards-compat: legacy flag-form dispatch is the existing cmdApp.
	return cmdApp(args)
}

// --- plan ------------------------------------------------------------------

// planRank assigns an ordinal for downgrade-detection. We only
// confirm on paid→downgrade transitions because going free→paid or
// hobby→pro is harmless; the Stripe webhook handles the money side
// regardless.
var planRank = map[api.Plan]int{
	api.PlanFree:  0,
	api.PlanHobby: 1,
	api.PlanPro:   2,
	api.PlanScale: 3,
}

// cmdPlan is `gregale plan <plan>`. Validates the plan name against the
// 4 known constants, then asks Whoami to check the current plan and
// prompts for y/N on paid→downgrade transitions.
func cmdPlan(args []string) int {
	fs := newFlagSet("plan", flag.ContinueOnError)
	yes := fs.Bool("yes", false, "confirm a plan downgrade without prompting")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	args = fs.Args()
	if len(args) != 1 {
		PrintUsage(os.Stderr, "usage: gregale billing plan <free|hobby|pro|scale>", "plan")
		return 1
	}
	target := api.Plan(args[0])
	if !target.Valid() {
		PrintFail(os.Stderr, "unknown plan %q (expected: free|hobby|pro|scale)", args[0])
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	acct, err := client.Whoami(context.Background())
	if err != nil {
		return printErr("Could not fetch account", err)
	}
	asAgent := agentKeyCredential(acct)
	if org := client.ProjectOrganization(); org != "" {
		if asAgent {
			return printErr("Plan change refused", api.ErrAgentOrganizationPlan(org))
		}
		// gregale --org <slug> billing plan: the client sends the change to
		// the organization, so compare against the organization's plan.
		current, err := client.GetOrg(context.Background(), org)
		if err != nil {
			return printErr("Could not fetch organization", err)
		}
		acct.Plan = current.Plan
	}
	if acct.Plan != "" && planRank[api.Plan(acct.Plan)] > planRank[target] && !*yes {
		question := fmt.Sprintf("Downgrade from %s to %s: existing apps may exceed the new plan's limits. Continue?", acct.Plan, target)
		if code := confirmYesNo(question, "--yes", "the plan downgrade"); code != 0 {
			return code
		}
	}
	updated, response, err := changePlanFor(client, target, asAgent)
	if err != nil {
		// 402 with a checkout / portal URL is not a failure: the provider
		// must confirm the paid upgrade, and the URL is where the customer
		// does that. Hand off instead of printing a bare error.
		var ae *APIError
		if errors.As(err, &ae) && ae.Problem.Status == http.StatusPaymentRequired &&
			(ae.Problem.CheckoutURL != "" || ae.Problem.BillingPortalURL != "") {
			return renderPlanCheckoutHandoff(ae, target)
		}
		if errors.As(err, &ae) && ae.Problem.Code == api.CodeBillingSubscriptionEnding && !jsonOutput && acct.Plan != "" {
			PrintWarn(osStderr, "Keep the subscription first: %s", billingPlanCommand(acct.Plan))
		}
		return printErr("Plan change failed", err)
	}
	if jsonOutput {
		// The account as apid returned it: plan, plus plan_change_status,
		// requested_plan and effective_at when the change is scheduled or
		// a scheduled change was undone. Scripts branch on these instead
		// of the human lines below. Under --org it is the organization's
		// plan result (org_id, plan, ...), not an account.
		return jsonOut(writeJSON(response))
	}
	if updated.PlanChangeStatus == "scheduled_change_undone" {
		PrintOK(osStdout, "Kept the %s subscription: its scheduled cancellation or plan change was undone", updated.Plan)
		return 0
	}
	if string(target) == acct.Plan && updated.Plan == acct.Plan {
		PrintOK(osStdout, "Already on %s; nothing was scheduled to change", target)
		return 0
	}
	if updated.PlanChangeStatus == "pending_provider_confirmation" {
		if updated.EffectiveAt != nil {
			PrintOK(osStdout, "Plan change to %s scheduled for %s; current plan remains %s",
				updated.RequestedPlan, updated.EffectiveAt.Format(time.RFC3339), updated.Plan)
		} else {
			PrintOK(osStdout, "Plan change to %s scheduled; current plan remains %s",
				updated.RequestedPlan, updated.Plan)
		}
		return 0
	}
	PrintOK(osStdout, "Plan changed to %s", updated.Plan)
	return 0
}

// changePlanFor changes the personal account's plan, or under --org the
// organization's (ADR-20261127200000). It returns the fields the human output
// reads and the response as apid sent it, for --json.
func changePlanFor(client *Client, target api.Plan, asAgent bool) (api.AccountResponse, any, error) {
	ctx := context.Background()
	if asAgent {
		// An agent key upgrades through its own route: under the person's plan
		// mandate, or after they approve it (ADR-20261225143614 §2).
		res, err := client.AgentUpgradePlan(ctx, target)
		return res, res, err
	}
	if org := client.ProjectOrganization(); org != "" {
		res, err := client.ChangeOrgPlan(ctx, org, target)
		if err != nil {
			return api.AccountResponse{}, nil, err
		}
		return api.AccountResponse{Plan: string(res.Plan), PlanChangeStatus: res.PlanChangeStatus,
			RequestedPlan: res.RequestedPlan, EffectiveAt: res.EffectiveAt}, res, nil
	}
	res, err := client.ChangePlan(ctx, string(target))
	return res, res, err
}

// --- dashboard -------------------------------------------------------------

// cmdDashboard opens the account-level dashboard in the browser. Same
// fallback-to-URL pattern as the (now-removed) M7.5 repo-picker
// browser flow — the URL is always printed so a missing $DISPLAY
// degrades gracefully. Tests substitute browser.Default via
// withRecorder.
//
// --stateless (Move 1 PR-A) opens /dashboard/stateless instead — the
// customer-facing landing page for the stateless contract (the
// contract copy, the 8-base denylist, the 10 closed paths, and the
// account's 50 most recent advisory rows). The flag exists so a
// customer who just got an advisory row in their terminal can
// land on the explanation page without clicking through the
// account nav.
//
// Exit code on browser-open failure: 0, intentionally. The URL is
// printed to stderr so the customer can paste it into a browser
// themselves — the work the customer asked for (giving them the
// dashboard URL) is done. Mirrors the (now-removed) repo-picker
// fallback pattern and matches the §11
// "open the URL, fall back gracefully" UX convention. Exit 1 here
// would make CI scripts and `&&`-chained shell commands treat a
// missing $DISPLAY as a hard failure, which is the wrong signal.
func cmdDashboard(args []string) int {
	fs := newFlagSet("dashboard", flag.ContinueOnError)
	stateless := fs.Bool("stateless", false, "open the stateless-advisory landing page instead of the account page")
	if err := fs.Parse(args); err != nil {
		return 1
	}
	if fs.NArg() != 0 {
		PrintUsage(os.Stderr, "usage: gregale open dashboard [--stateless]", "dashboard")
		return 1
	}
	if _, err := authedClient(); err != nil {
		return printErr("Not logged in", err)
	}
	target := dashboardAccountURL(apiBase())
	if *stateless {
		target = dashboardStatelessURL(apiBase())
	}
	if jsonOutput {
		return jsonOut(writeJSON(struct {
			URL       string `json:"url"`
			Stateless bool   `json:"stateless"`
		}{target, *stateless}))
	}
	_, _ = fmt.Fprintf(osStdout, "Opening %s\n", target)
	if err := openBrowser(target); err != nil {
		PrintFail(os.Stderr, "Could not open browser: %v", err)
		fmt.Fprintf(os.Stderr, "  Open this URL manually:\n  %s\n", target)
		return 0
	}
	return 0
}

// --- tail / queue tail -----------------------------------------------------

// cmdQueueDispatch routes `gregale queue <sub>` to the right handler.
// Subcommands (Tier C, issue #394):
//
//	tail         long-poll /v1/events for queue rows (existing)
//	send         enqueue one payload via POST /v1/apps/{slug}/queues/send
//	receive      wait for the next delivered row via POST .../queues/receive
//	state        depth + cap via GET .../queues/state
//	status       queue doctor view (depth, scaling, bindings, and liveness)
//	peek         inspect up to N rows without draining
//	dead-letter  rows that exhausted attempts
//	ack          acknowledge a processed message's result
//	setup        configure a simple push workload with queue-depth scaling
//	bindings     manage first-class queue bindings
func cmdQueueDispatch(args []string) int {
	parent, _ := lookupCliCommand("queue")
	if len(args) == 0 {
		PrintUsage(os.Stderr, queueDispatchUsage, "queue")
		return 1
	}
	switch args[0] {
	case "tail":
		return cmdQueueTail(args[1:])
	case "send":
		return cmdQueueSend(args[1:])
	case "receive":
		return cmdQueueReceive(args[1:])
	case "state":
		return cmdQueueState(args[1:])
	case statusLiteral:
		return cmdQueueStatus(args[1:])
	case "peek":
		return cmdQueuePeek(args[1:])
	case "dead-letter":
		return cmdQueueDeadLetter(args[1:])
	case "dead-letter-replay":
		return cmdQueueDeadLetterReplay(args[1:])
	case "dlq":
		// `queue dlq list|replay` and `queue dlq <slug>` (a list) are
		// rewritten before this switch.
		return cmdQueueDeadLetter(args[1:])
	case "ack":
		return cmdQueueAck(args[1:])
	case "setup":
		return cmdQueueSetup(args[1:])
	case "bindings":
		return cmdQueueBindings(args[1:])
	default:
		// `queue get nope` printed the usage without saying "get" was the
		// word it could not use (prod hunt r75).
		return printUnknownSubcommand(os.Stderr, "queue", parent, args[0])
	}
}

// queueDispatchUsage names queue's verbs as `gregale queue --help` does.
const queueDispatchUsage = "usage: gregale queue <subcommand> <slug> [args]\n\n" +
	"  watch <slug>           long-poll the unified event stream (queue drain signals)\n" +
	"  send <slug> --payload J [--queue-name Q] enqueue one row\n" +
	"  receive <slug>         wait for the next delivered row (blocks)\n" +
	"  state <slug>           depth + cap (no lease)\n" +
	"  status <slug>          queue depth, scaling, bindings, and liveness\n" +
	"  peek <slug> [--limit N] inspect up to N rows without draining\n" +
	"  dlq list <slug>        rows that exhausted attempts\n" +
	"  dlq replay <slug> <row-id> send one of them again\n" +
	"  ack <slug> <row-id>    acknowledge a processed message's result\n" +
	"  setup <slug>           configure push delivery (needs an HTTP listener) + queue-depth scaling\n" +
	"  bindings <verb> <slug> manage queue bindings\n"

func cmdQueueBindings(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, "usage: gregale queue bindings <list|create|update|rm> <slug> [args]", "queue")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	switch args[0] {
	case "list":
		return cmdQueueBindingList(client, args[1:])
	case "create":
		return cmdQueueBindingCreate(client, args[1:])
	case "update":
		return cmdQueueBindingUpdate(client, args[1:])
	case "rm", "delete":
		if len(args) != 3 {
			PrintUsage(os.Stderr, "usage: gregale queue bindings rm <slug> <binding-id|name>", "queue")
			return 1
		}
		id, err := queueBindingID(context.Background(), client, args[1], args[2])
		if err != nil {
			return printErr("Queue binding delete failed", err)
		}
		if err := client.DeleteQueueBinding(context.Background(), args[1], id); err != nil {
			return printErr("Queue binding delete failed", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(map[string]any{"id": id, "deleted": true}))
		}
		PrintOK(osStdout, "Queue binding %s deleted.", args[2])
		return 0
	default:
		PrintUsage(os.Stderr, "usage: gregale queue bindings <list|create|update|rm> <slug> [args]", "queue")
		return 1
	}
}

// queueBindingID accepts a binding's name as well as its ID.
func queueBindingID(ctx context.Context, client queueBindingListClient, slug, ref string) (string, error) {
	if _, err := uuid.Parse(ref); err == nil {
		return ref, nil
	}
	rows, err := client.ListQueueBindings(ctx, slug)
	if err != nil {
		return "", err
	}
	found := ""
	for _, row := range rows {
		if row.Name != ref {
			continue
		}
		if found != "" {
			return "", fmt.Errorf("%s has several queue bindings named %q, one per environment; pass the ID that `gregale queue bindings list %s` shows", slug, ref, slug)
		}
		found = row.ID
	}
	if found == "" {
		return "", fmt.Errorf("%s has no queue binding with the ID or name %q; run `gregale queue bindings list %s`", slug, ref, slug)
	}
	return found, nil
}

func cmdQueueBindingCreate(client *api.Client, args []string) int {
	fs := newFlagSet("queue bindings create", flag.ContinueOnError)
	environment := fs.String("environment", "", "registered project environment (omitted creates a shared binding)")
	name := fs.String("name", "", "binding name")
	queueName := fs.String("queue-name", "", "logical queue name")
	mode := fs.String("mode", "", "delivery mode: pull|push (default push for a function, pull otherwise)")
	workloadClass := fs.String("workload-class", "", "workload class: worker|job|http (default http for a function, worker otherwise; http requires push and a function)")
	maxConcurrency := fs.Int("max-concurrency", 1, "maximum concurrent deliveries")
	flags, pos := splitArgsForFlags(args)
	if err := fs.Parse(flags); err != nil || len(pos) != 1 || *name == "" || *queueName == "" {
		PrintUsage(os.Stderr, "usage: gregale queue bindings create <slug> --name NAME --queue-name QUEUE [--environment ENV] [--mode pull|push] [--workload-class worker|job|http] [--max-concurrency N]", "queue")
		return 1
	}
	row, err := client.CreateQueueBinding(context.Background(), pos[0], api.CreateQueueBindingRequest{Environment: *environment, Name: *name, QueueName: *queueName, Mode: *mode, WorkloadClass: *workloadClass, MaxConcurrency: *maxConcurrency})
	if err != nil {
		return printErr("Queue binding create failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(row))
	}
	PrintOK(osStdout, "Queue binding %s created.", row.ID)
	return 0
}

func cmdQueueBindingUpdate(client *api.Client, args []string) int {
	fs := newFlagSet("queue bindings update", flag.ContinueOnError)
	queueName := fs.String("queue-name", "", "logical queue name")
	mode := fs.String("mode", "", "delivery mode: pull|push")
	workloadClass := fs.String("workload-class", "", "workload class: worker|job|http (http requires push and a function)")
	maxConcurrency := fs.Int("max-concurrency", 0, "maximum concurrent deliveries")
	// queue setup keeps a disabled binding disabled; this turns it back on
	// (ADR-20261113180000, R5-9).
	enabled := fs.String("enabled", "", "turn delivery on or off: true|false")
	flags, pos := splitArgsForFlags(args)
	if err := fs.Parse(flags); err != nil || len(pos) != 2 || (*enabled != "" && *enabled != "true" && *enabled != "false") {
		PrintUsage(os.Stderr, "usage: gregale queue bindings update <slug> <binding-id|name> [--queue-name QUEUE] [--mode pull|push] [--workload-class worker|job|http] [--max-concurrency N] [--enabled true|false]", "queue")
		return 1
	}
	req := api.UpdateQueueBindingRequest{}
	if *queueName != "" {
		req.QueueName = queueName
	}
	if *mode != "" {
		req.Mode = mode
	}
	if *workloadClass != "" {
		req.WorkloadClass = workloadClass
	}
	maxConcurrencySet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "max-concurrency" {
			maxConcurrencySet = true
		}
	})
	if maxConcurrencySet {
		req.MaxConcurrency = maxConcurrency
	}
	if *enabled != "" {
		on := *enabled == "true"
		req.Enabled = &on
	}
	id, err := queueBindingID(context.Background(), client, pos[0], pos[1])
	if err != nil {
		return printErr("Queue binding update failed", err)
	}
	row, err := client.UpdateQueueBinding(context.Background(), pos[0], id, req)
	if err != nil {
		return printErr("Queue binding update failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(row))
	}
	PrintOK(osStdout, "Queue binding %s updated.", row.ID)
	return 0
}

// cmdQueueSend enqueues one payload. Mirrors cmdInvoke's
// --payload semantics (inline JSON / @file / stdin).
func cmdQueueSend(args []string) int {
	fs := newFlagSet("queue send", flag.ContinueOnError)
	appFlag := fs.String("app", "", appSlugFlagUsage)
	payload := fs.String("payload", "", "JSON payload (inline | @file | -)")
	environment := fs.String("environment", "", "registered project environment with an enabled queue binding")
	queueName := fs.String("queue-name", "", "logical queue name (optional when the app has one active binding)")
	workPolicy := fs.String("work-policy", "", "named app work policy (requires --work-key and an unnamed queue)")
	workKey := fs.String("work-key", "", "JSON scalar identifying related work")
	workFairnessKey := fs.String("work-fairness-key", "", "JSON scalar shared by related work keys")
	groupKey := fs.String("group-key", "", "deliver messages with this key one at a time, in send order (preview)")
	flags, pos := splitArgsForFlags(args)
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	pos, mergeErr := mergeAppFlag(pos, strings.TrimSpace(*appFlag), 1)
	if mergeErr == nil {
		pos = withLinkedApp(pos, 1)
	}
	if mergeErr != nil {
		return printErr("Invalid arguments", mergeErr)
	}
	if len(pos) != 1 {
		PrintUsage(os.Stderr, "usage: gregale queue send <slug> --payload <json|@file|-> [--queue-name QUEUE] [--environment ENV] [--group-key KEY | --work-policy NAME --work-key JSON [--work-fairness-key JSON]]", "queue")
		return 1
	}
	work, err := queueWorkFromFlags(*workPolicy, *workKey, *workFairnessKey)
	if err != nil {
		return printErr("Invalid queue work", err)
	}
	if *groupKey != "" && work != nil {
		return printErr("Invalid queue work", errors.New("--group-key cannot be combined with --work-policy"))
	}
	slug := pos[0]
	body, err := resolveQueuePayload(*payload)
	if err != nil {
		return printErr("Invalid payload", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	warning := ""
	if *environment == "" {
		warning = unconsumedQueueWarning(context.Background(), client, slug, *queueName)
	}
	resp, err := client.QueueSend(context.Background(), slug, api.QueueSendRequest{Environment: *environment, Payload: body, QueueName: *queueName, Work: work, GroupKey: *groupKey})
	if err != nil {
		return printErr("Queue send failed", err)
	}
	if warning != "" && resp.QueueBindingID == "" {
		PrintWarn(osStderr, "%s", warning)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	PrintOK(osStdout, "Enqueued row %s on %s.", resp.ID, slug)
	// A push delivery can finish before `queue receive` starts, and receive
	// waits for the next one: on prod it reported nothing while this row had
	// already completed with its result (hunt 2026-11-21).
	_, _ = fmt.Fprintf(osStdout, "Check its result: %s invocation get %s\n", recoveryCLI(), recoveryArgument(resp.ID))
	return 0
}

func queueWorkFromFlags(policy, key, fairnessKey string) (*api.InvokeWork, error) {
	if policy == "" && key == "" && fairnessKey == "" {
		return nil, nil
	}
	if policy == "" || key == "" {
		return nil, errors.New("--work-policy and a JSON --work-key must be used together")
	}
	if _, err := workpolicy.CanonicalScalar(json.RawMessage(key)); err != nil {
		return nil, fmt.Errorf("invalid --work-key: %w", err)
	}
	work := &api.InvokeWork{Policy: policy, Key: json.RawMessage(key)}
	if fairnessKey != "" {
		if _, err := workpolicy.CanonicalScalar(json.RawMessage(fairnessKey)); err != nil {
			return nil, fmt.Errorf("invalid --work-fairness-key: %w", err)
		}
		work.FairnessKey = json.RawMessage(fairnessKey)
	}
	return work, nil
}

// cmdQueueReceive drains the next row. The server long-polls up to
// the SDK-side timeout; a 204 No Content (empty queue) returns
// `empty`. Mirrors the existing cmdQueueTail long-poll framing —
// same signal.NotifyContext wiring.
// queueReceiveEmpty explains an empty receive: it returns processed
// messages' results, and pending messages are delivered to the app, so a
// queue with depth > 0 can still receive nothing (Hunt 32 H32-44).
const queueReceiveEmpty = "(empty: no message finished processing in the wait window; pending messages are delivered to the app, not to receive)"

func cmdQueueReceive(args []string) int {
	fs := newFlagSet("queue receive", flag.ContinueOnError)
	appFlag := fs.String("app", "", appSlugFlagUsage)
	flags, pos := splitArgsForFlags(args)
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	pos, mergeErr := mergeAppFlag(pos, strings.TrimSpace(*appFlag), 1)
	if mergeErr == nil {
		pos = withLinkedApp(pos, 1)
	}
	if mergeErr != nil {
		return printErr("Invalid arguments", mergeErr)
	}
	if len(pos) != 1 {
		PrintUsage(os.Stderr, "usage: gregale queue receive <slug>", "queue")
		return 1
	}
	slug := pos[0]
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	resp, err := client.QueueReceive(ctx, slug)
	if err != nil {
		// Long-poll timeout is the "empty queue" sentinel — the
		// server waited the full window and nothing arrived. SDK
		// raises ErrLongPollTimeout (pkg/api/errors.go:2036-2047)
		// which is *api.Problem{Code:"long_poll_timeout",
		// Status:504}. Treat as a successful empty result so
		// polling shell loops exit cleanly.
		var p *api.Problem
		if errors.As(err, &p) && p.Code == "long_poll_timeout" {
			if jsonOutput {
				return jsonOut(writeJSON(api.QueueReceiveResponse{}))
			}
			_, _ = fmt.Fprintln(osStdout, queueReceiveEmpty)
			return 0
		}
		return printErr("Queue receive failed", err)
	}
	if resp.ID == "" {
		// Empty branch — server returned 204 / no row available.
		// --json consumers MUST receive valid JSON (jq contract);
		// human consumers get a one-line hint so they don't think
		// the queue is broken.
		if jsonOutput {
			return jsonOut(writeJSON(resp))
		}
		_, _ = fmt.Fprintln(osStdout, queueReceiveEmpty)
		return 0
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	PrintOK(osStdout, "Row %s leased.", resp.ID)
	if len(resp.Payload) > 0 {
		_, _ = fmt.Fprintln(osStdout, string(resp.Payload))
	}
	return 0
}

// cmdQueueState returns the depth + cap without acquiring a lease.
// Read-only; safe to call on a hot path.
func cmdQueueState(args []string) int {
	fs := newFlagSet("queue state", flag.ContinueOnError)
	appFlag := fs.String("app", "", appSlugFlagUsage)
	flags, pos := splitArgsForFlags(args)
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	pos, mergeErr := mergeAppFlag(pos, strings.TrimSpace(*appFlag), 1)
	if mergeErr == nil {
		pos = withLinkedApp(pos, 1)
	}
	if mergeErr != nil {
		return printErr("Invalid arguments", mergeErr)
	}
	if len(pos) != 1 {
		PrintUsage(os.Stderr, "usage: gregale queue state <slug>", "queue")
		return 1
	}
	slug := pos[0]
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	resp, err := client.QueueState(context.Background(), slug)
	if err != nil {
		return printErr("Queue state failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	fmt.Printf("app:        %s\n", resp.AppSlug)
	fmt.Printf("plan:       %s\n", resp.Plan)
	fmt.Printf("plan_cap:   %d\n", resp.PlanCap)
	fmt.Printf("depth:      %d\n", resp.Depth)
	fmt.Printf("in_flight:  %d\n", resp.InFlight)
	if resp.OldestPendingAt != nil {
		fmt.Printf("oldest_pending_at: %s\n", resp.OldestPendingAt.Format("2006-01-02T15:04:05Z07:00"))
	}
	return 0
}

// cmdQueuePeek inspects up to N rows without acquiring a lease.
// Cursor pagination via --before mirrors cmdAuditEventsList.
func cmdQueuePeek(args []string) int {
	fs := newFlagSet("queue peek", flag.ContinueOnError)
	appFlag := fs.String("app", "", appSlugFlagUsage)
	limit := fs.Int("limit", 50, "max rows (1..100)")
	before := fs.String("before", "", "pagination cursor (NextBefore from a prior call)")
	fs.StringVar(before, "cursor", "", "alias for --before")
	all := fs.Bool("all", false, "walk every page using --limit and --cursor")
	flags, pos := splitArgsForFlags(args, "all")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	pos, mergeErr := mergeAppFlag(pos, strings.TrimSpace(*appFlag), 1)
	if mergeErr == nil {
		pos = withLinkedApp(pos, 1)
	}
	if mergeErr != nil {
		return printErr("Invalid arguments", mergeErr)
	}
	if len(pos) != 1 || rejectUnexpectedFlagArgs(fs) {
		PrintUsage(os.Stderr, "usage: gregale queue peek <slug> [--limit N] [--cursor C] [--all]", "queue")
		return 1
	}
	if err := validateCLILimit("limit", *limit, 100); err != nil {
		PrintUsage(os.Stderr, "usage: gregale queue peek <slug> [--limit N] (1 <= N <= 100)", "queue")
		return 1
	}
	slug := pos[0]
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var resp api.QueuePeekResponse
	items, next, err := collectListPages(context.Background(), *before, *all, func(ctx context.Context, cursor string) ([]api.QueuePeekMessage, string, error) {
		page, err := client.QueuePeek(ctx, slug, *limit, cursor)
		resp = page
		return page.Messages, page.NextBefore, err
	})
	resp.Messages, resp.NextBefore = items, next
	if err != nil {
		return printErr("Queue peek failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(struct {
			api.QueuePeekResponse
			NextCursor string `json:"next_cursor,omitempty"`
		}{resp, next}))
	}
	if len(resp.Messages) == 0 {
		_, _ = fmt.Fprintln(osStdout, "(no rows peekable)")
	}
	for _, m := range resp.Messages {
		_, _ = fmt.Fprintf(osStdout, "%-32s %d attempts  %s\n", m.ID, m.Attempts, m.CreatedAt.Format("2006-01-02T15:04:05Z07:00"))
	}
	if next != "" {
		_, _ = fmt.Fprintf(osStdout, "... more — pass --cursor %s\n", next)
	}
	return 0
}

// cmdQueueDeadLetter lists rows that exhausted attempts. Same
// pagination shape as cmdQueuePeek (cursor via --before).
func cmdQueueDeadLetter(args []string) int {
	fs := newFlagSet("queue dead-letter", flag.ContinueOnError)
	appFlag := fs.String("app", "", appSlugFlagUsage)
	limit := fs.Int("limit", 50, "max rows (1..100)")
	before := fs.String("before", "", "pagination cursor")
	fs.StringVar(before, "cursor", "", "alias for --before")
	all := fs.Bool("all", false, "walk every page using --limit and --cursor")
	flags, pos := splitArgsForFlags(args, "all")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	pos, mergeErr := mergeAppFlag(pos, strings.TrimSpace(*appFlag), 1)
	if mergeErr == nil {
		pos = withLinkedApp(pos, 1)
	}
	if mergeErr != nil {
		return printErr("Invalid arguments", mergeErr)
	}
	if len(pos) != 1 || rejectUnexpectedFlagArgs(fs) {
		PrintUsage(os.Stderr, "usage: gregale queue dlq list <slug> [--limit N] [--cursor C] [--all]", "queue")
		return 1
	}
	if err := validateCLILimit("limit", *limit, 100); err != nil {
		PrintUsage(os.Stderr, "usage: gregale queue dlq list <slug> --limit N (1 <= N <= 100)", "queue")
		return 1
	}
	slug := pos[0]
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	var resp api.QueueDeadLetterResponse
	items, next, err := collectListPages(context.Background(), *before, *all, func(ctx context.Context, cursor string) ([]api.QueueDeadLetterMessage, string, error) {
		page, err := client.QueueDeadLetter(ctx, slug, *limit, cursor)
		resp = page
		return page.Messages, page.NextBefore, err
	})
	resp.Messages, resp.NextBefore = items, next
	if err != nil {
		return printErr("Queue dead-letter failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(struct {
			api.QueueDeadLetterResponse
			NextCursor string `json:"next_cursor,omitempty"`
		}{resp, next}))
	}
	if len(resp.Messages) == 0 {
		_, _ = fmt.Fprintln(osStdout, "(no dead-letter rows)")
	}
	for _, m := range resp.Messages {
		_, _ = fmt.Fprintf(osStdout, "%-32s %d attempts  failed %s  err=%q\n", m.ID, m.Attempts, m.FailedAt.Format("2006-01-02T15:04:05Z07:00"), m.LastError)
	}
	if next != "" {
		_, _ = fmt.Fprintf(osStdout, "... more — pass --cursor %s\n", next)
	}
	if len(resp.Messages) > 0 {
		_, _ = fmt.Fprintf(osStdout, "Replay one: gregale queue dlq replay %s ID\n", slug)
	}
	return 0
}

// cmdQueueDeadLetterReplay sends one dead-lettered queue message again. It
// uses the queue's own route, so it works for an account that has queues but
// not the account-wide dead-letter console (`gregale dlq`).
func cmdQueueDeadLetterReplay(args []string) int {
	fs := newFlagSet("queue dlq replay", flag.ContinueOnError)
	appFlag := fs.String("app", "", appSlugFlagUsage)
	flags, pos := splitArgsForFlags(args)
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	pos, mergeErr := mergeAppFlag(pos, strings.TrimSpace(*appFlag), 2)
	if mergeErr != nil {
		return printErr("Invalid arguments", mergeErr)
	}
	pos = withLinkedApp(pos, 2)
	if len(pos) != 2 {
		PrintUsage(os.Stderr, "usage: gregale queue dlq replay <slug> <row-id>", "queue")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	resp, err := client.ReplayQueueDeadLetter(context.Background(), pos[0], pos[1])
	if err != nil {
		return printErr("Queue replay failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	PrintOK(osStdout, "Message %s queued again.", pos[1])
	return 0
}

// cmdQueueAck releases a leased row. Idempotent on already-released
// ids — server returns 200. Use after cmdQueueReceive to free the
// row before the lease expires.
func cmdQueueAck(args []string) int {
	fs := newFlagSet("queue ack", flag.ContinueOnError)
	appFlag := fs.String("app", "", appSlugFlagUsage)
	flags, pos := splitArgsForFlags(args)
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	pos, mergeErr := mergeAppFlag(pos, strings.TrimSpace(*appFlag), 2)
	if mergeErr == nil {
		pos = withLinkedApp(pos, 2)
	}
	if mergeErr != nil {
		return printErr("Invalid arguments", mergeErr)
	}
	if len(pos) != 2 {
		PrintUsage(os.Stderr, "usage: gregale queue ack <slug> <row-id>", "queue")
		return 1
	}
	slug := pos[0]
	id := pos[1]
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.AckQueueRow(context.Background(), slug, id); err != nil {
		return printErr("Queue ack failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"id": id, "acked": true}))
	}
	PrintOK(osStdout, "Row %s acked.", id)
	return 0
}

// resolveQueuePayload is a local alias for resolvePayload — kept
// here so future queue-payload semantics (e.g. message deduplication
// keys) don't have to import the invoke leaf.
func resolveQueuePayload(s string) ([]byte, error) { return resolvePayload(s) }

// splitArgsForFlags accepts the leaf's args slice and returns a
// reordered copy with every `--flag value` (or `--flag=value`) pair
// pulled to the FRONT. Go's stdlib flag.Parse stops at the first
// non-flag token; without this helper the help text "queue send
// <slug> --payload J" silently drops the payload. The reorder is
// a one-pass scan: positional tokens land in `pos`, flag tokens
// (and their values, when separated) land in `flags`. Callers pass
// the names of bool flags so their following positional argument is
// not mistaken for a flag value. Bare `--` markers pass through
// unchanged.
//
// `--` is treated as "everything after this is positional" so the
// queue subcommand can carry messages that themselves contain
// leading dashes (rare but possible for JSON payloads starting
// with `-`).
func splitArgsForFlags(args []string, boolFlags ...string) (flags, pos []string) {
	boolFlag := make(map[string]struct{}, len(boolFlags))
	for _, name := range boolFlags {
		boolFlag[name] = struct{}{}
	}
	flags = make([]string, 0, len(args))
	pos = make([]string, 0, len(args))
	i := 0
	for i < len(args) {
		a := args[i] //nolint:gosec // G602: i starts at zero and the loop condition bounds it by len(args).
		if a == "--" {
			i++
			for i < len(args) {
				pos = append(pos, args[i])
				i++
			}
			return
		}
		if len(a) >= 2 && a[0] == '-' && a[1] == '-' {
			// --flag=value: one token, both halves intact.
			if eq := indexByte(a, '='); eq >= 0 {
				flags = append(flags, a)
				i++
				continue
			}
			// --flag value: peek the next token; if it's not
			// flag-shaped it belongs to this flag.
			flags = append(flags, a)
			if _, ok := boolFlag[a[2:]]; ok {
				i++
				continue
			}
			if i+1 < len(args) && !looksLikeFlag(args[i+1]) {
				flags = append(flags, args[i+1])
				i += 2
				continue
			}
			i++
			continue
		}
		pos = append(pos, a)
		i++
	}
	return
}

// looksLikeFlag returns true when a token begins with `-` and is
// more than a single dash (avoiding negative-number false-positives
// on positional int args). Used by splitArgsForFlags to decide
// whether the token after `--flag` is the flag's value or the next
// flag.
func looksLikeFlag(s string) bool {
	if len(s) < 2 || s[0] != '-' {
		return false
	}
	// A negative numeric token is a value for the preceding flag (for
	// example, --limit -1), not another flag. Let the command's range
	// validation produce the useful bounds error instead of reporting a
	// misleading missing-argument parse failure.
	if _, err := strconv.ParseFloat(s, 64); err == nil {
		return false
	}
	// So is a comma-separated list of numbers, such as a southern
	// coordinate (--geolocation -33.86,151.2).
	if indexByte(s, ',') > 0 && numberList(s) {
		return false
	}
	return true
}

// numberList reports whether every comma-separated part of s is a number.
func numberList(s string) bool {
	for s != "" {
		part := s
		if i := indexByte(s, ','); i >= 0 {
			part, s = s[:i], s[i+1:]
		} else {
			s = ""
		}
		if _, err := strconv.ParseFloat(part, 64); err != nil {
			return false
		}
	}
	return true
}

// indexByte is a strings.IndexByte alias kept local to this file to
// avoid pulling strings into commands5.go's import block for one
// call site. (Future maintainer: if more byte-search helpers land
// here, promote to strings.IndexByte and drop this.)
func indexByte(s string, c byte) int {
	for i := 0; i < len(s); i++ {
		if s[i] == c {
			return i
		}
	}
	return -1
}

// cmdTail subscribes to /v1/events and prints one line per
// `invocation_done` frame: "<invocation_id> <app_slug> <state>". With
// `--include-stateless`, also prints one line per `stateless_advisory`
// frame: "stateless <app_id> <n> <sample_path>". Exits 130 on Ctrl-C
// so a chained shell command can detect a deliberate interrupt
// (POSIX 128 + SIGINT(2)); exits 0 on a clean SSE close.
//
// Authentication is the dashboard Bearer token; apid's
// eventsFrameForAccount filter (handlers_events.go:148-167) ensures the
// caller only sees their own account's frames. There is no escalation
// path — a customer's `gregale tail` will never see another customer's
// invocations or stateless advisories.
//
// Move 3 / M7.5 prep: the dashboard uses the same /v1/events route via
// the browser EventSource; this command is the CLI twin.
//
// Wave 0 PR-C / ADR-047: `--include-stateless` surfaces the runtime
// stateless-advisory signal the same way the dashboard's "Stateless
// advisories" tab does. Default OFF — the common `gregale tail` use case
// is watching invocations, and advisory frames are noisy (one per
// debounce window per state-shaped path).
func cmdTail(args []string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	return cmdTailContext(ctx, args)
}

func cmdTailContext(ctx context.Context, args []string) int {
	fs := newFlagSet("tail", flag.ContinueOnError)
	onlySlug := fs.String("app", "", "filter to a single app slug (optional)")
	includeStateless := fs.Bool("include-stateless", false, "also print stateless.advisory frames (default: hide)")
	// `tail <slug>` failed with a usage error although logs, ps and invoke
	// take the slug positionally (Hunt 12 H12-45).
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	slugArg, rest := peelLeadingSlug(fs.Args())
	if len(rest) != 0 {
		PrintUsage(os.Stderr, "usage: gregale invocation watch [<slug> | --app <slug>] [--include-stateless]", "tail")
		return 1
	}
	if err := mergeLeadingSlug(onlySlug, slugArg); err != nil {
		return printErr("Invalid tail arguments", err)
	}
	resolvedApp, resolveErr := resolveAppFlagOrContext(*onlySlug)
	if resolveErr == nil {
		*onlySlug = resolvedApp
	} else if !errors.Is(resolveErr, errProjectContextNotFound) {
		return printErr("Could not read local project context", resolveErr)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}

	// Event frames carry app_id only. Resolve --app to its id so the filter
	// matches, and keep an id→slug map so lines name the app.
	filter := tailFilter{includeStateless: *includeStateless, slugs: map[string]string{}, seen: &tailSeen{}}
	if apps, listErr := client.ListApps(ctx); listErr == nil {
		for _, a := range apps {
			filter.slugs[a.ID] = a.Slug
		}
	}
	if *onlySlug != "" {
		app, getErr := client.GetApp(ctx, *onlySlug)
		if getErr != nil {
			return printErr("Could not resolve app", getErr)
		}
		filter.appID = app.ID
		filter.slugs[app.ID] = app.Slug
	}

	if !jsonOutput && *includeStateless {
		_, _ = fmt.Fprintln(osStdout, "Tailing invocations + stateless advisories… Ctrl-C to exit.")
	} else if !jsonOutput {
		// Move 1 PR-A: stamp a discoverability hint so a customer
		// who hits the tail and gets only invocation lines knows
		// stateless advisories are a separate stream with their
		// own flag. Keeps the default invocation list un-cluttered.
		_, _ = fmt.Fprintln(osStdout, "Tailing invocations… Ctrl-C to exit.")
		_, _ = fmt.Fprintln(osStdout, "Tip: pass --include-stateless to also see stateless advisories from your app's audit row stream.")
	}
	// The server ends a stream on restarts and write timeouts; a tail is a
	// session, so reconnect until Ctrl-C. Events published while
	// reconnecting are not replayed.
	backoff := tailReconnectMin
	for {
		attached, code := tailStreamOnce(ctx, client, filter)
		if code >= 0 {
			return code
		}
		if attached {
			backoff = tailReconnectMin
		}
		PrintWarn(os.Stderr, "event stream ended; reconnecting in %s", backoff)
		select {
		case <-ctx.Done():
			return 130
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, tailReconnectMax)
	}
}

// Reconnect backoff for `gregale tail`; variables so tests can shorten them.
var (
	tailReconnectMin = time.Second
	tailReconnectMax = 30 * time.Second
)

// tailFilter selects and labels the frames `gregale tail` prints.
type tailFilter struct {
	appID            string
	includeStateless bool
	slugs            map[string]string
	// seen dedups invocation_done frames. apid publishes each one twice
	// (DB trigger + schedd drain) and consumers must dedup on
	// (invocation_id, state); tail printed every completion twice
	// (production hunt #8, H8-30). Nil disables dedup.
	seen *tailSeen
}

// tailSeen remembers recently printed (invocation_id, state) keys, bounded so
// a long tail session cannot grow without limit.
type tailSeen struct {
	keys  map[string]struct{}
	order []string
}

const tailSeenMax = 4096

// first reports whether key is new, and records it.
func (s *tailSeen) first(key string) bool {
	if s == nil {
		return true
	}
	if s.keys == nil {
		s.keys = make(map[string]struct{}, tailSeenMax)
	}
	if _, ok := s.keys[key]; ok {
		return false
	}
	if len(s.order) == tailSeenMax {
		delete(s.keys, s.order[0])
		s.order = s.order[1:]
	}
	s.keys[key] = struct{}{}
	s.order = append(s.order, key)
	return true
}

func (f tailFilter) label(appID string) string {
	if slug := f.slugs[appID]; slug != "" {
		return slug
	}
	return appID
}

// tailStreamOnce consumes one /v1/events connection. It returns code >= 0
// to exit with that code, or -1 to reconnect; attached reports whether the
// stream opened.
func tailStreamOnce(ctx context.Context, client *Client, filter tailFilter) (attached bool, code int) {
	body, err := client.StreamEvents(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return false, 130
		}
		var ae *APIError
		if errors.As(err, &ae) && ae.Problem.Status >= 400 && ae.Problem.Status < 500 {
			return false, printErr("Could not open events stream", err)
		}
		PrintWarn(os.Stderr, "could not open events stream: %v", err)
		return false, -1
	}
	defer func() { _ = body.Close() }()
	dec := api.NewDecoder(body)
	dec.SetCloseFn(body.Close)
	defer func() { _ = dec.Close() }()
	return true, consumeTailStream(ctx, dec, filter)
}

// consumeTailStream prints frames from one decoded stream. It returns an exit
// code, or -1 to reconnect.
func consumeTailStream(ctx context.Context, dec *api.Decoder, filter tailFilter) int {
	for {
		select {
		case <-ctx.Done():
			return 130
		case e, ok := <-dec.Events():
			if !ok {
				return -1
			}
			if writeErr := writeTailFrame(e, filter); writeErr != nil {
				return printErr("Could not write event", writeErr)
			}
		case err := <-dec.Errors():
			if err != nil && !errors.Is(err, io.EOF) && ctx.Err() == nil {
				PrintWarn(os.Stderr, "stream closed: %v", err)
			}
			if ctx.Err() != nil {
				return 130
			}
			// The decoder buffers frames before it publishes the terminal
			// error, and select picks a ready case at random, so the last
			// frames of a stream that ends right after them were dropped.
			// The decoder closes Events right after Errors.
			for e := range dec.Events() {
				if writeErr := writeTailFrame(e, filter); writeErr != nil {
					return printErr("Could not write event", writeErr)
				}
			}
			return -1
		}
	}
}

// writeTailFrame prints one event frame when it passes the filter.
func writeTailFrame(e api.Event, filter tailFilter) error {
	switch e.Event {
	case "invocation_done":
		var p struct {
			InvocationID string `json:"invocation_id"`
			AppID        string `json:"app_id"`
			AppSlug      string `json:"app_slug"`
			State        string `json:"state"`
		}
		if err := json.Unmarshal([]byte(e.Data), &p); err != nil {
			// Unparseable frame — print raw so the customer can see it;
			// the next frame is independent.
			return writeRawTailFrame(e)
		}
		if filter.appID != "" && p.AppID != filter.appID {
			return nil
		}
		if !filter.seen.first(p.InvocationID + "\x00" + p.State) {
			return nil
		}
		slug := p.AppSlug
		if slug == "" {
			slug = filter.slugs[p.AppID]
		}
		if jsonOutput {
			return json.NewEncoder(osStdout).Encode(map[string]any{
				"event": e.Event, "invocation_id": p.InvocationID,
				"app_id": p.AppID, "app_slug": slug, "state": p.State,
			})
		}
		if slug == "" {
			slug = p.AppID
		}
		_, _ = fmt.Fprintf(osStdout, "%s %s %s\n", p.InvocationID, slug, p.State)
	case "stateless_advisory":
		if !filter.includeStateless {
			return nil
		}
		var p struct {
			AppID      string `json:"app_id"`
			Instance   string `json:"instance"`
			N          int    `json:"n"`
			SamplePath string `json:"sample_path"`
		}
		if err := json.Unmarshal([]byte(e.Data), &p); err != nil {
			return writeRawTailFrame(e)
		}
		if filter.appID != "" && p.AppID != filter.appID {
			return nil
		}
		if jsonOutput {
			return json.NewEncoder(osStdout).Encode(map[string]any{
				"event": e.Event, "app_id": p.AppID, "instance": p.Instance,
				"n": p.N, "sample_path": p.SamplePath,
			})
		}
		_, _ = fmt.Fprintf(osStdout, "stateless %s %d %s\n", filter.label(p.AppID), p.N, p.SamplePath)
	}
	return nil
}

func writeRawTailFrame(e api.Event) error {
	if jsonOutput {
		return json.NewEncoder(osStdout).Encode(map[string]any{"event": e.Event, "data": e.Data})
	}
	_, _ = fmt.Fprintln(osStdout, e.Data)
	return nil
}

// cmdQueueTail long-polls POST /v1/apps/{slug}/queues/invocations:receive
// and prints one line per dequeued row: "<id> <payload-or-pretty>". On
// the 30s server-side timeout the client sleeps 500 ms and retries; on
// Ctrl-C the context cancels and the in-flight HTTP request aborts
// within ~50 ms.
//
// This is the customer's "watch the queue drain" surface for §4.5
// webhook-style use cases: enqueue rows from any producer, tail on
// the consumer side, see payloads land in real time without polling
// the invocations read API.
//
// Move 3 / M7.5 prep: pairs with gregale queue send; together they form
// the UX surface for queues without forcing the customer to learn
// long-poll semantics.
func cmdQueueTail(args []string) int {
	fs := newFlagSet("queue tail", flag.ContinueOnError)
	appFlag := fs.String("app", "", appSlugFlagUsage)
	flags, pos := splitArgsForFlags(args)
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	pos, mergeErr := mergeAppFlag(pos, strings.TrimSpace(*appFlag), 1)
	if mergeErr == nil {
		pos = withLinkedApp(pos, 1)
	}
	if mergeErr != nil {
		return printErr("Invalid arguments", mergeErr)
	}
	if len(pos) != 1 {
		PrintUsage(os.Stderr, "usage: gregale queue watch <slug>", "queue")
		return 1
	}
	slug := pos[0]
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	_, _ = fmt.Fprintf(osStdout, "Tailing queue for %s… Ctrl-C to exit.\n", slug)
	for {
		select {
		case <-ctx.Done():
			return 130
		default:
		}
		// Use a per-call deadline slightly under the server-side 30s
		// cap so a hung connection returns before Ctrl-C has to wait
		// for the OS TCP keepalive. 25s leaves headroom for the
		// apid-side pg_notify fan-in latency.
		callCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
		row, err := client.QueueReceive(callCtx, slug)
		cancel()
		if err != nil {
			if isLongPollTimeout(err) {
				// 30s with no rows — normal idle, retry.
				continue
			}
			if errors.Is(err, context.Canceled) {
				return 130
			}
			PrintWarn(os.Stderr, "queue receive failed: %v", err)
			return 3
		}
		if row.ID == "" {
			// An empty receive (204) is an idle poll like a long-poll
			// timeout. production-us hunt #4: it printed a blank line
			// every poll.
			continue
		}
		payload := strings.TrimSpace(string(row.Payload))
		if payload == "" || !json.Valid(row.Payload) {
			_, _ = fmt.Fprintf(osStdout, "%s %s\n", row.ID, payload)
		} else {
			var pretty any
			if json.Unmarshal(row.Payload, &pretty) == nil {
				buf, _ := json.MarshalIndent(pretty, "", "  ")
				_, _ = fmt.Fprintf(osStdout, "%s %s\n", row.ID, string(buf))
			} else {
				_, _ = fmt.Fprintf(osStdout, "%s %s\n", row.ID, payload)
			}
		}
	}
}

// isLongPollTimeout recognises the apid ErrLongPollTimeout sentinel
// without importing the package's internal Problem type — we only
// need the *APIError.Problem.Code to discriminate.
func isLongPollTimeout(err error) bool {
	var ae *api.APIError
	if errors.As(err, &ae) {
		return ae.Problem.Code == "long_poll_timeout"
	}
	return false
}

// openCustomerDirectoryForSync opens only a directory whose final component
// retains its identity across the open. Recovery journals use the descriptor
// solely for directory fsync after creating a durable file entry.
func openCustomerDirectoryForSync(path string) (*os.File, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve recovery directory: %w", err)
	}
	before, err := os.Lstat(absolute)
	if err != nil {
		return nil, err
	}
	if !before.IsDir() {
		return nil, fmt.Errorf("refusing non-directory %q", path)
	}
	//nolint:forbidigo // Guarded directory fsync boundary: Lstat before/after and descriptor identity checks; no customer bytes are read.
	directory, err := os.Open(absolute)
	if err != nil {
		return nil, err
	}
	after, err := os.Lstat(absolute)
	if err != nil {
		_ = directory.Close()
		return nil, err
	}
	opened, err := directory.Stat()
	if err != nil {
		_ = directory.Close()
		return nil, err
	}
	if !after.IsDir() || !opened.IsDir() || !os.SameFile(before, after) || !os.SameFile(after, opened) {
		_ = directory.Close()
		return nil, fmt.Errorf("recovery directory changed during open: %q", path)
	}
	return directory, nil
}

// dotenvValue reads a .env value the way dotenv and Docker Compose do: a
// value wrapped in double quotes loses them and has \n, \" and \\ unescaped;
// one in single quotes loses them and stays literal. prod 2026-11-20:
// API_URL="https://…" reached the app with the quotes, so every quoted URL
// or token in a pushed .env was wrong. A ` # comment` after a quoted value,
// or after an unquoted one, is dropped as those tools drop it:
// `PORT=3000 # web` reached the app as "3000 # web" and `URL="x" # c` kept
// its quotes (prod hunt r48). A # with no space before it is part of the
// value. Other values are unchanged.
func dotenvValue(v string) string {
	if len(v) > 0 && (v[0] == '\'' || v[0] == '"') {
		unquote := func(inner string) string {
			if v[0] == '"' {
				return strings.NewReplacer(`\n`, "\n", `\"`, `"`, `\\`, `\`).Replace(inner)
			}
			return inner
		}
		// The quote that closes the opening one ends the value when only a
		// comment follows it; checked first so a comment that itself ends in
		// a quote (`"x" # see "docs"`) is not read as part of the value.
		if end := dotenvClosingQuote(v); end > 0 {
			if rest := strings.TrimSpace(v[end+1:]); rest == "" || strings.HasPrefix(rest, "#") {
				return unquote(v[1:end])
			}
		}
		if len(v) >= 2 && v[len(v)-1] == v[0] {
			return unquote(v[1 : len(v)-1])
		}
		return v
	}
	for i := 1; i < len(v); i++ {
		if v[i] == '#' && (v[i-1] == ' ' || v[i-1] == '\t') {
			return strings.TrimRight(v[:i], " \t")
		}
	}
	return v
}

// dotenvClosingQuote returns the index of the quote that closes v's opening
// quote, or -1. Inside double quotes a backslash escapes the next byte.
func dotenvClosingQuote(v string) int {
	for i := 1; i < len(v); i++ {
		switch {
		case v[0] == '"' && v[i] == '\\':
			i++
		case v[i] == v[0]:
			return i
		}
	}
	return -1
}

// parseDotenvLine parses one line of a .env file or KEY=VALUE stdin: an
// optional `export ` prefix, then KEY=VALUE with dotenv quoting. Every file and
// stdin input reads values this way, so a .env pushes, deploys and runs under
// `gregale dev` alike; KEY=VALUE arguments are left as the shell passed them.
func parseDotenvLine(line string) (secretsPair, error) {
	p, err := parseSecretsPair(stripDotenvExport(line))
	if err != nil {
		return p, err
	}
	p.Value = dotenvValue(p.Value)
	return p, nil
}

// stripDotenvExport drops a dotenv `export ` prefix, so a file a shell can
// source (`export KEY="value"`) pushes like `KEY="value"` (Hunt 32 H32-68).
func stripDotenvExport(line string) string {
	if rest, ok := strings.CutPrefix(line, "export "); ok {
		return strings.TrimLeft(rest, " \t")
	}
	return line
}
