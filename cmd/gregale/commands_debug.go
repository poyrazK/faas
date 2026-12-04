// commands_debug.go — ADR-127 PR-B CLI surface for the
// production debugger. Mirrors commands_invocations.go's shape:
// 3-word subcommands, --since / --route / --source / --mirror /
// --limit flags, --json / --ndjson output modes.
//
// Subcommand surface:
//
//	gregale debug requests list <slug> [--since <dur>] [--route <pattern>] [--deployment-id UUID] [--status N] [--cold-boot true|false] [--consumer-id UUID|__anonymous__] [--min-latency-ms N] [--cursor C] [--limit N]
//	gregale debug requests export <slug> [--since <dur>] [--route <pattern>] [--format ndjson|csv] [--limit N] [--output PATH]
//	gregale debug requests watch <slug> [--since <dur>] [--route <pattern>] [--deployment-id UUID] [--status N] [--cold-boot true|false] [--consumer-id UUID|__anonymous__] [--min-latency-ms N] [--limit N] [--interval D] [--once]
//	gregale debug requests get <slug> <request-id-or-row-id>
//	gregale debug requests show <slug> <request-id-or-row-id>
//	gregale debug requests evidence <slug> <request-id-or-row-id>
//	gregale debug requests explain <slug> <request-id-or-row-id>
//	gregale debug requests trace <slug> <request-id-or-row-id>
//	gregale debug requests inspect <slug> [<request-id-or-row-id>] [--latest] [--since <dur>] [--route <pattern>] [--deployment-id UUID] [--status N] [--cold-boot true|false] [--consumer-id UUID|__anonymous__] [--min-latency-ms N]
//	gregale debug requests replay <slug> <request-id-or-row-id> [--deployment-id UUID]
//	gregale debug coverage <slug> [--since <dur>]
//	gregale debug dependencies <slug> [--since <dur>]
//	gregale debug running <slug> [--since <dur>] [--limit <n>]
//	gregale debug status [<slug>] [--environment <environment>] [--since <dur>] [--routes]
//	gregale debug status --incident-dir DIR
//	gregale debug status --latest [--app SLUG] [--environment ENV] [--root DIR]
//	gregale debug start [<slug>] [--app SLUG] [--environment ENV] [--wait DURATION]
//	gregale debug incidents [--root DIR] [--app SLUG] [--environment ENV] [--actionable | --follow-ups [--completed | --activity [--since DURATION|RFC3339] [--until RFC3339] [--summary [--export DIR]]]]
//	gregale debug incidents compare --archive PATH [--incident-dir DIR | --root DIR]
//	gregale debug incidents compare --package DIR [--root DIR]
//	gregale debug incidents export [--incident-dir DIR | --latest [--app SLUG] [--environment ENV] [--root DIR]] --output PATH
//	gregale debug incidents import <archive> --incident-dir DIR
//	gregale debug incidents merge <archive> --incident-dir DIR [--dry-run] [--expect-plan SHA256]
//	gregale debug incidents note --incident-dir DIR --kind KIND --text TEXT [--verification-sha256 SHA256] [--source JSON] [--for-follow-up NOTE_ID | --completes NOTE_ID]
//	gregale debug incidents note --incident-dir DIR --completes NOTE_ID --from-result RESULT_NOTE_ID
//	gregale debug incidents note --incident-dir DIR --reopens COMPLETION_NOTE_ID --text REASON
//	gregale debug continue [--incident-dir DIR [--expect-plan SHA256] | --latest [--actionable] [--app SLUG] [--environment ENV] [--root DIR]] [--after RFC3339 | --rollback-operation UUID | --follow-replacement DEPLOYMENT_ID] [--wait DURATION] [--save-on-failure] [--dry-run]
//	gregale debug investigate [--incident-dir DIR [--verification-sha256 SHA256] | --latest [--app SLUG] [--environment ENV] [--root DIR]] [--offline | --save | --retry-missing]
//	gregale debug investigate --incident-dir DIR --verification-sha256 RECOVERED_SHA --against-sha256 FAILED_SHA --save
//	gregale debug rollout <slug> [--deployment-id UUID]
//	gregale debug verify --from PATH [--after RFC3339 | --rollback-operation UUID] [--startup-group warm|cold-start] [--wait DURATION] [--output PATH]
//	gregale debug verify --from PATH --resume REPORT [--wait DURATION] [--output PATH]
//	gregale debug verify --report PATH [--against PATH]
//	gregale debug verify --incident-dir DIR [--resume-latest] [--wait DURATION]
//	gregale debug verify (--incident-dir DIR | --archive PATH) --verification-sha256 SHA256 [--against-sha256 SHA256]
//	gregale debug bundle [<slug>] [--environment <environment>] [--top-route | --route 'METHOD /path'] [--signal errors|latency|auto] [--wait DURATION] [--startup-group warm|cold-start] [--output PATH]
//	gregale debug bundle <slug> <request-id-or-row-id> [--since <dur>] [--source <id> --mirror <id>] [--output PATH]
//	gregale debug bundle --report PATH
//	gregale debug bundle [<slug>] --incident-dir DIR
//	gregale debug bundle --incident-dir DIR --resume-capture [--wait DURATION]
//	gregale debug handoff --from PATH [--verification PATH]...
//	gregale debug handoff --archive PATH [--follow-up NOTE_ID [--until RFC3339]]
//	gregale debug handoff --package DIR
//	gregale debug handoff --incident-dir DIR [--follow-up NOTE_ID [--until RFC3339]]
//	gregale debug handoff --latest [--app SLUG] [--environment ENV] [--root DIR] [--follow-up NOTE_ID [--until RFC3339]]
//	gregale debug evidence (--incident-dir DIR | --archive PATH) (--source JSON | --summary [--verification-sha256 SHA256])
//	gregale debug regressions watch <slug> [--since <dur>] [--interval D] [--once]
//	gregale debug regressions <slug> [--since <dur>]
//	gregale debug regressions --all [--since <dur>]
//	gregale debug regressions <acknowledge|dismiss|resolve|reopen> <slug> --deployment-id UUID --route P [--dismissed-until RFC3339]
//	gregale debug regressions rollback <slug> [--to <deployment_id>] --yes
//	gregale debug compare <slug> --source <id> --mirror <id> [--route <pattern>] [--since <dur>] [--until <timestamp>]
//
// The request verbs are direct API lookups: "get" returns metadata,
// "evidence" returns bounded span evidence plus the deterministic
// explanation, "inspect" composes request selection with the complete
// investigation view, and "replay" queues metadata-only execution through
// the request's enabled mirror rule.

package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// debugHelpLines are the `debug --help` rows; the first word names the
// subcommand whose capability decides whether the row is shown.
var debugHelpLines = []string{
	"  status            show current app health or the next step for a saved incident",
	"  start             capture and save a debugging incident automatically",
	"  incidents         list or transfer saved incidents offline",
	"  rollout           explain a rolled-back or held release with request evidence",
	"  requests list     list recent request telemetry",
	"  requests watch    watch request telemetry for new or changed rows",
	"  requests export   export metadata-only request telemetry",
	"  requests get      show one request's metadata",
	"  requests show     show request timeline and evidence",
	"  requests evidence show request evidence and explanation",
	"  requests explain  synthesize root-cause findings and next actions",
	"  requests trace    show the linked OTel span tree",
	"  requests replay   queue a request replay",
	"  requests inspect  select a request and render the complete investigation",
	"  coverage          show observed debugger signal coverage",
	"  running           explain why an app is still running",
	"  regressions       list detected regressions (use --all for every app)",
	"  regressions watch watch live regression events (--poll for polling)",
	"  regressions acknowledge|dismiss|resolve|reopen change regression triage state",
	"  compare           compare two deployments",
	"  bundle            export the scoped finding and available evidence",
	"  verify            compare post-change 5xx with a captured incident",
	"  continue          advance a saved incident by one step",
	"  investigate       open the evidence behind a saved investigation lead",
	"  handoff           review a saved incident or portable shift handoff",
	"  evidence          open verified fields from saved incident evidence",
	"  profiles          CPU profiles and deployment comparison",
	"  capture           capture CPU or heap profiles from a running instance now",
	"  captures          list or show on-demand profile captures",
	"  capture-diff      compare a capture with an earlier one to see what grew",
	"  dependencies      show historical dependency latency and regressions",
}

// debugUsage leaves out the subcommands whose capability is hidden for the
// account: `debug requests` and `compare` belong to the
// production-debugger preview, hidden on production-us rc.297, and answered
// only "no such API route" (Hunt 14 H14-89).
func debugUsage(help bool) string {
	view := discoveryCapabilityView()
	var shown []string
	for _, sub := range []string{"status", "start", "incidents", "rollout", "requests", "coverage", "dependencies", "running", "regressions", "compare", "bundle", "verify", "continue", "investigate", "handoff", "evidence"} {
		if !view.hidesPath("debug " + sub) {
			shown = append(shown, sub)
		}
	}
	usage := "usage: gregale debug <" + strings.Join(shown, "|") + "> ..."
	if !help {
		return usage
	}
	lines := []string{usage, ""}
	for _, line := range debugHelpLines {
		if fields := strings.Fields(line); len(fields) > 0 && !view.hidesPath("debug "+fields[0]) {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

const debugRequestsCmdUsage = "usage: gregale debug requests <list|export|watch|get|show|evidence|explain|trace|inspect|replay> ..."

// debugCmdDocsTopic is the docs topic slug for the debug
// namespace. Resolves to cli_meta.go's "debug" cliCommand entry;
// TestUsageDocSlugParity scans PrintUsage calls for this string.
const debugCmdDocsTopic = "debug"

// debugOfflineSubcommands read saved incidents, so run() dispatches them
// before checking the connection profile. A set, not case arms in main.go:
// TestCompletion_ManifestDrift reads every string case in main.go as a
// top-level command.
var debugOfflineSubcommands = map[string]bool{
	"continue": true, "handoff": true, "incidents": true, "investigate": true, "evidence": true, "verify": true,
}

func cmdDebug(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, debugUsage(false), debugCmdDocsTopic)
		return 1
	}
	if args[0] == "--help" || args[0] == "-h" {
		PrintUsage(os.Stderr, debugUsage(true), debugCmdDocsTopic)
		return 0
	}
	switch args[0] {
	case "requests":
		return cmdDebugRequests(args[1:])
	case "profiles":
		return cmdDebugProfiles(args[1:])
	case "capture":
		return cmdDebugCapture(args[1:])
	case "captures":
		return cmdDebugCaptures(args[1:])
	case "capture-diff":
		return cmdDebugCaptureDiff(args[1:])
	case "coverage":
		return cmdDebugCoverage(args[1:])
	case "dependencies":
		return cmdDebugDependencies(args[1:])
	case "running":
		return cmdDebugRunning(args[1:])
	case "status":
		return cmdDebugStatus(args[1:])
	case "start":
		return cmdDebugStart(args[1:])
	case "incidents":
		return cmdDebugIncidents(args[1:])
	case "rollout":
		return cmdDebugRollout(args[1:])
	case "regressions":
		return cmdDebugRegressions(args[1:])
	case "compare":
		return cmdDebugCompare(args[1:])
	case "bundle":
		return cmdDebugBundle(args[1:])
	case "verify":
		return cmdDebugVerify(args[1:])
	case "continue":
		return cmdDebugContinue(args[1:])
	case "investigate":
		return cmdDebugInvestigate(args[1:])
	case "handoff":
		return cmdDebugHandoff(args[1:])
	case "evidence":
		return cmdDebugEvidence(args[1:])
	}
	printCommandValidation(os.Stderr, "unknown debug subcommand %q\n", args[0])
	return unknownSubcommandChoices(os.Stderr, "debug", nestedCliCommand("debug"), args[0])
}

// cmdDebugCoverage renders the observed debugger signal coverage for a slug.
// The human form makes the distinction between aggregate rows and represented
// requests explicit; --json is the stable automation format.
func cmdDebugCoverage(args []string) int {
	fs := newFlagSet("debug coverage", flag.ContinueOnError)
	since := fs.String("since", "", "lookback window (e.g. 30m, 24h, 3d)")
	flagArgs, positional := normalizeDebugFlagArgs(args, map[string]bool{"since": true})
	if err := fs.Parse(flagArgs); err != nil {
		return 1
	}
	if len(positional) != 1 {
		PrintUsage(os.Stderr, "usage: gregale debug coverage [--since D] <slug>", debugCmdDocsTopic)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	resp, err := client.GetAppDebugCoverage(context.Background(), positional[0], *since)
	if err != nil {
		return printErr("Could not get debug coverage", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	renderDebugCoverage(osStdout, resp)
	return 0
}

// cmdDebugDependencies renders the bounded historical dependency view. The
// API uses the same plan retention and debugger scope as request evidence.
func cmdDebugDependencies(args []string) int {
	fs := newFlagSet("debug dependencies", flag.ContinueOnError)
	since := fs.String("since", "", "lookback window (e.g. 30m, 24h, 3d)")
	flagArgs, positional := normalizeDebugFlagArgs(args, map[string]bool{"since": true})
	if err := fs.Parse(flagArgs); err != nil {
		return 1
	}
	if len(positional) != 1 {
		PrintUsage(os.Stderr, "usage: gregale debug dependencies [--since D] <slug>", debugCmdDocsTopic)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	resp, err := client.GetAppDebugDependencyLatency(context.Background(), positional[0], *since)
	if err != nil {
		return printErr("Could not get debug dependency latency", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	renderDebugDependencies(osStdout, resp)
	return 0
}

func cmdDebugRequests(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, debugRequestsCmdUsage, debugCmdDocsTopic)
		return 1
	}
	if args[0] == "--help" || args[0] == "-h" {
		PrintUsage(os.Stderr, debugRequestsCmdUsage+"\n\n  list      list recent request telemetry\n  export    export metadata-only request telemetry\n  watch     watch request telemetry for new or changed rows\n  get       show one request's metadata\n  show      show request timeline and evidence\n  evidence  show request evidence and explanation\n  explain   synthesize root-cause findings and next actions\n  trace     show the linked OTel span tree\n  replay    queue a request replay", debugCmdDocsTopic)
		_, _ = fmt.Fprintln(os.Stderr, "  inspect   select a request and render the complete investigation")
		return 0
	}
	switch args[0] {
	case subList:
		return cmdDebugRequestsList(args[1:])
	case "export":
		return cmdDebugRequestsExport(args[1:])
	case "watch":
		return cmdDebugRequestsWatch(args[1:])
	case "get":
		return cmdDebugRequestsGet(args[1:])
	case "show":
		return cmdDebugRequestsEvidence(args[1:])
	case "evidence":
		return cmdDebugRequestsEvidence(args[1:])
	case "explain":
		return cmdDebugRequestsExplain(args[1:])
	case "trace":
		return cmdDebugRequestsTrace(args[1:])
	case "inspect":
		return cmdDebugRequestsInspect(args[1:])
	case "replay":
		return cmdDebugRequestsReplay(args[1:])
	}
	return printUnknownSubcommand(os.Stderr, "debug requests", cliCommand{Name: "debug", Subcommands: debugRequestsCLISubcommand().Subcommands}, args[0])
}

// debugRequestRefArgs accepts `<slug> <request-id>` or `--app <slug>
// <request-id>` (in either order) for the single-request leaves.
// production-us hunt #4: `debug requests list` took --app, but `get`,
// `explain`, `evidence` and `trace` rejected it with their usage line.
func debugRequestRefArgs(args []string) ([]string, bool) {
	var app string
	positional := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		switch a := args[i]; {
		case a == "--app":
			if i+1 >= len(args) {
				return nil, false
			}
			i++
			app = args[i]
		case strings.HasPrefix(a, "--app="):
			app = strings.TrimPrefix(a, "--app=")
		default:
			positional = append(positional, a)
		}
	}
	merged, err := mergeAppFlag(positional, strings.TrimSpace(app), 2)
	return merged, err == nil && len(merged) == 2
}

// cmdDebugRequestsExplain renders the structured root-cause synthesis from
// the same bounded evidence endpoint used by `show` and `evidence`.
func cmdDebugRequestsExplain(args []string) int {
	args, ok := debugRequestRefArgs(args)
	if !ok {
		PrintUsage(os.Stderr, "usage: gregale debug requests explain <slug> <request-id-or-row-id>", debugCmdDocsTopic)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	resp, err := client.GetAppDebugRequestEvidence(context.Background(), args[0], args[1])
	if err != nil {
		return printErr("Could not synthesize debug explanation", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp.Explanation))
	}
	renderDebugRequestExplanation(osStdout, resp.Explanation)
	return 0
}

// cmdDebugRequestsEvidence renders bounded span evidence and the server's
// deterministic explanation for one request. Human output is the default;
// --json remains the stable machine-readable representation.
func cmdDebugRequestsEvidence(args []string) int {
	args, ok := debugRequestRefArgs(args)
	if !ok {
		PrintUsage(os.Stderr, "usage: gregale debug requests evidence <slug> <request-id-or-row-id>", debugCmdDocsTopic)
		return 1
	}
	slug, reqID := args[0], args[1]
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	resp, err := client.GetAppDebugRequestEvidence(context.Background(), slug, reqID)
	if err != nil {
		return printErr("Could not get debug request evidence", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	renderDebugRequestEvidence(osStdout, resp)
	return 0
}

// cmdDebugRequestsList renders the recent request telemetry for
// a slug. PR-A's ListAppDebugRequests backs this verb.
func cmdDebugRequestsList(args []string) int {
	fs := newFlagSet("debug requests list", flag.ContinueOnError)
	since := fs.String("since", "", "lookback window (e.g. 30m, 24h, 3d)")
	route := fs.String("route", "", "route filter: /path matches every method, \"METHOD /path\" one")
	deploymentID := fs.String("deployment-id", "", "deployment UUID filter")
	status := fs.Int("status", 0, "exact HTTP status filter (100..599)")
	coldBoot := fs.String("cold-boot", "", "cold-start filter (true or false)")
	consumerID := fs.String("consumer-id", "", "consumer UUID or __anonymous__")
	minLatencyMS := fs.Int("min-latency-ms", 0, "minimum latency bucket in milliseconds")
	cursor := fs.String("cursor", "", "opaque cursor from the previous page")
	limit := fs.Int("limit", 20, "max rows (1..200)")
	all := fs.Bool("all", false, "walk every retained page")
	app := fs.String("app", "", appSlugFlagUsage)
	flagArgs, positional := normalizeDebugFlagArgs(args, map[string]bool{
		"since": true, "route": true, "deployment-id": true, "status": true,
		"cold-boot": true, "consumer-id": true, "min-latency-ms": true,
		"cursor": true, "limit": true, "all": false, "app": true,
	})
	if err := fs.Parse(flagArgs); err != nil {
		return 1
	}
	positional, mergeErr := mergeAppFlag(positional, *app, 1)
	if mergeErr == nil {
		positional = withLinkedApp(positional, 1)
	}
	if mergeErr != nil || len(positional) != 1 {
		PrintUsage(os.Stderr, "usage: gregale debug requests list [--all] [--since D] [--route P] [--release UUID] [--status N] [--cold-boot true|false] [--consumer-id UUID|__anonymous__] [--min-latency-ms N] [--cursor C] [--limit N] <slug>", debugCmdDocsTopic)
		return 1
	}
	if *limit < 1 || *limit > 200 {
		printCommandValidation(os.Stderr, "--limit must be between 1 and 200\n")
		return 1
	}
	options, err := debugTelemetryOptionsFromFlags(*since, *route, *deploymentID, *status, *coldBoot, *consumerID, *minLatencyMS, *cursor, *limit)
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	slug := positional[0]
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	if *all {
		requests, err := client.ListAppDebugRequestsAll(ctx, slug, options)
		if err != nil {
			return printErr("Could not list all debug requests", err)
		}
		if jsonOutput {
			return jsonOut(writeNDJSON(requests))
		}
		renderDebugRequestsTable(osStdout, api.DebugTelemetryListResponse{
			Since: *since, Complete: true, Requests: requests,
		})
		return 0
	}
	resp, err := client.ListAppDebugRequestsWithOptions(ctx, slug, options)
	if err != nil {
		return printErr("Could not list debug requests", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	renderDebugRequestsTable(osStdout, resp)
	return 0
}

// cmdDebugRequestsExport writes the bounded metadata-only export already
// exposed by the API. A file is owner-readable so an exported request log is
// not accidentally left world-readable on a shared machine.
func cmdDebugRequestsExport(args []string) int {
	fs := newFlagSet("debug requests export", flag.ContinueOnError)
	since := fs.String("since", "", "lookback window (e.g. 30m, 24h, 3d)")
	route := fs.String("route", "", "route filter: /path matches every method, \"METHOD /path\" one")
	deploymentID := fs.String("deployment-id", "", "deployment UUID filter")
	status := fs.Int("status", 0, "exact HTTP status filter (100..599)")
	coldBoot := fs.String("cold-boot", "", "cold-start filter (true or false)")
	consumerID := fs.String("consumer-id", "", "consumer UUID or __anonymous__")
	minLatencyMS := fs.Int("min-latency-ms", 0, "minimum latency bucket in milliseconds")
	format := fs.String("format", "ndjson", "export format (ndjson or csv)")
	limit := fs.Int("limit", 10000, "max rows (1..10000)")
	output := fs.String("output", "", "write to PATH instead of stdout (use - for stdout)")
	flagArgs, positional := normalizeDebugFlagArgs(args, map[string]bool{
		"since": true, "route": true, "format": true, "limit": true, "output": true,
		"deployment-id": true, "status": true, "cold-boot": true,
		"consumer-id": true, "min-latency-ms": true,
	})
	if err := fs.Parse(flagArgs); err != nil {
		return 1
	}
	if len(positional) != 1 {
		PrintUsage(os.Stderr, "usage: gregale debug requests export [--since D] [--route P] [--release UUID] [--status N] [--cold-boot true|false] [--consumer-id UUID|__anonymous__] [--min-latency-ms N] [--format ndjson|csv] [--limit N] [--output PATH] <slug>", debugCmdDocsTopic)
		return 1
	}
	filters, err := debugTelemetryOptionsFromFlags(*since, *route, *deploymentID, *status, *coldBoot, *consumerID, *minLatencyMS, "", 1)
	if err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	if *format != "ndjson" && *format != "csv" {
		return printErr("Invalid export format", fmt.Errorf("--format must be ndjson or csv"))
	}
	if *limit < 1 || *limit > 10000 {
		return printErr("Invalid export limit", fmt.Errorf("--limit must be between 1 and 10000"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	export, err := client.ExportAppDebugRequestsWithInfo(context.Background(), positional[0], api.DebugTelemetryExportOptions{
		Since: *since, Route: *route, Format: *format, Limit: *limit,
		DeploymentID: filters.DeploymentID, Status: filters.Status, ColdBoot: filters.ColdBoot,
		ConsumerID: filters.ConsumerID, MinLatencyMS: filters.MinLatencyMS,
	})
	if err != nil {
		return printErr("Could not export debug requests", err)
	}
	data := export.Data
	if export.Truncated {
		// stderr, so a piped export stays a clean document.
		_, _ = fmt.Fprintf(os.Stderr, "warning: the export stopped at %d rows; narrow --since or the filters to get the rest\n", *limit)
	}
	if *output == "" || *output == "-" {
		_, err = osStdout.Write(data)
		if err != nil {
			return printErr("Could not write debug request export", err)
		}
		return 0
	}
	if err := writeDebugExportFile(*output, data); err != nil {
		return printErr("Could not write debug request export", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{
			"path": *output, "format": *format, "bytes": len(data), "truncated": export.Truncated,
		}))
	}
	PrintOK(osStdout, "Wrote %s debug request export (%d bytes) to %s.", *format, len(data), *output)
	return 0
}

func writeDebugExportFile(path string, data []byte) error {
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return err
	}
	return os.Chmod(path, 0o600)
}

// debugTelemetryOptionsFromFlags converts the CLI's optional string form for
// cold_boot into the pointer form used by the SDK, preserving false versus an
// omitted filter. The server repeats UUID validation so scripts get the same
// canonical validation even when they bypass the CLI.
func debugTelemetryOptionsFromFlags(since, route, deploymentID string, status int, coldBoot, consumerID string, minLatencyMS int, cursor string, limit int) (api.DebugTelemetryListOptions, error) {
	if status != 0 && (status < 100 || status > 599) {
		return api.DebugTelemetryListOptions{}, fmt.Errorf("--status must be between 100 and 599")
	}
	if minLatencyMS < 0 || minLatencyMS > 86_400_000 {
		return api.DebugTelemetryListOptions{}, fmt.Errorf("--min-latency-ms must be between 0 and 86400000")
	}
	var coldBootValue *bool
	if raw := strings.TrimSpace(coldBoot); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			return api.DebugTelemetryListOptions{}, fmt.Errorf("--cold-boot must be true or false")
		}
		coldBootValue = &value
	}
	return api.DebugTelemetryListOptions{
		Since: since, Route: route, DeploymentID: deploymentID, Status: status,
		ColdBoot: coldBootValue, ConsumerID: consumerID, MinLatencyMS: minLatencyMS,
		Cursor: cursor, Limit: limit,
	}, nil
}

// cmdDebugRequestsGet renders a single request's metadata by id.
func cmdDebugRequestsGet(args []string) int {
	args, ok := debugRequestRefArgs(args)
	if !ok {
		PrintUsage(os.Stderr, "usage: gregale debug requests get <slug> <request-id-or-row-id>", debugCmdDocsTopic)
		return 1
	}
	slug, reqID := args[0], args[1]
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	resp, err := client.GetAppDebugRequest(context.Background(), slug, reqID)
	if err != nil {
		return printErr("Could not get debug request", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	renderDebugRequestMetadata(osStdout, resp)
	return 0
}

// cmdDebugRequestsReplay queues a metadata-only replay through the request's
// enabled mirror rule. The response includes the durable invocation ID.
func cmdDebugRequestsReplay(args []string) int {
	fs := newFlagSet("debug requests replay", flag.ContinueOnError)
	deploymentID := fs.String("deployment-id", "", "enabled mirror target deployment UUID")
	// --deployment is a short alias for the same customer-facing concept.
	fs.StringVar(deploymentID, "deployment", "", "alias for --deployment-id")
	wait := fs.Bool("wait", false, "wait for the replay invocation to reach a terminal state")
	timeout := fs.Duration("timeout", time.Minute, "maximum wait time (1s..1h)")
	interval := fs.Duration("interval", time.Second, "poll interval (250ms..1m)")
	flagArgs, positional := normalizeDebugFlagArgs(args, map[string]bool{
		"deployment-id": true, "deployment": true,
		"wait": false, "timeout": true, "interval": true,
	})
	if err := fs.Parse(flagArgs); err != nil {
		return 1
	}
	if len(positional) != 2 {
		PrintUsage(os.Stderr, "usage: gregale debug requests replay [--deployment-id UUID] [--wait] [--timeout D] [--interval D] <slug> <request-id-or-row-id>", debugCmdDocsTopic)
		return 1
	}
	if *timeout < time.Second || *timeout > time.Hour {
		return printErr("Invalid replay timeout", fmt.Errorf("--timeout must be between 1s and 1h"))
	}
	if *interval < 250*time.Millisecond || *interval > time.Minute {
		return printErr("Invalid replay interval", fmt.Errorf("--interval must be between 250ms and 1m"))
	}
	slug, reqID := positional[0], positional[1]
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	resp, err := client.ReplayAppDebugRequestWithTarget(context.Background(), slug, reqID, *deploymentID)
	if err != nil {
		return printErr("Could not queue replay", err)
	}
	if resp.Status == "" {
		resp.Status = "queued"
	}
	if !*wait {
		if jsonOutput {
			return jsonOut(writeJSON(resp))
		}
		renderDebugReplayQueued(osStdout, resp)
		return 0
	}
	invocation, err := waitForDebugReplay(context.Background(), client, resp.MirrorInvocationID, *timeout, *interval)
	if err != nil {
		return printErr("Could not wait for debug replay", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{
			"replay": resp, "invocation": invocation,
		}))
	}
	renderDebugReplayQueued(osStdout, resp)
	_, _ = fmt.Fprintln(osStdout)
	renderInvocation(osStdout, invocation)
	if comparison, ok := decodeDebugReplayComparison(invocation.Result); ok {
		_, _ = fmt.Fprintln(osStdout)
		renderDebugReplayComparison(osStdout, comparison)
	}
	if invocation.State == "failed" || invocation.State == "dead_letter" {
		return 3
	}
	if invocation.State == "cancelled" {
		return 1
	}
	return 0
}

func renderDebugReplayQueued(w io.Writer, resp api.DebugReplayResponse) {
	_, _ = fmt.Fprintf(w, "Replay queued: %s\n", resp.MirrorInvocationID)
	_, _ = fmt.Fprintf(w, "Status:        %s\n", resp.Status)
	if resp.SourceDeploymentID != "" {
		_, _ = fmt.Fprintf(w, "Source:        %s\n", resp.SourceDeploymentID)
	}
	if resp.MirrorDeploymentID != "" {
		_, _ = fmt.Fprintf(w, "Target:        %s\n", resp.MirrorDeploymentID)
	}
	_, _ = fmt.Fprintf(w, "Poll with:     gregale invocation get %s\n", resp.MirrorInvocationID)
}

func decodeDebugReplayComparison(raw []byte) (api.DebugReplayComparison, bool) {
	var comparison api.DebugReplayComparison
	if len(raw) == 0 || json.Unmarshal(raw, &comparison) != nil {
		return api.DebugReplayComparison{}, false
	}
	if comparison.SourceStatusCode == 0 && comparison.MirrorStatusCode == 0 &&
		!comparison.ComparisonIncomplete && !comparison.StatusDiff && !comparison.BodyDiff && !comparison.Crashed &&
		comparison.SourceDeploymentID == "" && comparison.MirrorDeploymentID == "" {
		return api.DebugReplayComparison{}, false
	}
	return comparison, true
}

func renderDebugReplayComparison(w io.Writer, comparison api.DebugReplayComparison) {
	_, _ = fmt.Fprintln(w, "Replay comparison:")
	if comparison.SourceStatusCode == 0 {
		_, _ = fmt.Fprintln(w, "  Source: no status expectation supplied")
	} else if comparison.SourceDeploymentID != "" {
		_, _ = fmt.Fprintf(w, "  Source: %s · HTTP %d · %d ms\n", comparison.SourceDeploymentID, comparison.SourceStatusCode, comparison.SourceLatencyMS)
	} else {
		_, _ = fmt.Fprintf(w, "  Source: HTTP %d · %d ms\n", comparison.SourceStatusCode, comparison.SourceLatencyMS)
	}
	if comparison.MirrorDeploymentID != "" {
		_, _ = fmt.Fprintf(w, "  Target: %s · HTTP %d · %d ms\n", comparison.MirrorDeploymentID, comparison.MirrorStatusCode, comparison.MirrorLatencyMS)
	} else {
		_, _ = fmt.Fprintf(w, "  Target: HTTP %d · %d ms\n", comparison.MirrorStatusCode, comparison.MirrorLatencyMS)
	}
	_, _ = fmt.Fprintf(w, "  Latency delta: %+d ms\n", comparison.MirrorLatencyMS-comparison.SourceLatencyMS)
	_, _ = fmt.Fprintf(w, "  Status changed: %t\n", comparison.StatusDiff)
	_, _ = fmt.Fprintf(w, "  Body changed:   %t\n", comparison.BodyDiff)
	_, _ = fmt.Fprintf(w, "  Target crashed: %t\n", comparison.Crashed)
	if comparison.ComparisonIncomplete {
		_, _ = fmt.Fprintln(w, "  Comparison:     incomplete (missing source expectations or mirror response)")
	}
}

func waitForDebugReplay(ctx context.Context, client *api.Client, id string, timeout, interval time.Duration) (api.Invocation, error) {
	if id == "" {
		return api.Invocation{}, fmt.Errorf("replay response did not include an invocation id")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for {
		invocation, err := client.GetInvocation(ctx, id)
		if err != nil {
			return api.Invocation{}, err
		}
		if debugInvocationTerminal(invocation.State) {
			return invocation, nil
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			if ctx.Err() == context.DeadlineExceeded {
				return api.Invocation{}, fmt.Errorf("timed out after %s waiting for invocation %s", timeout, id)
			}
			return api.Invocation{}, ctx.Err()
		case <-timer.C:
		}
	}
}

func debugInvocationTerminal(state string) bool {
	switch state {
	case "completed", "failed", "dead_letter", "cancelled":
		return true
	default:
		return false
	}
}

// cmdDebugRegressions renders the active regression observations
// for a slug. Powers the dashboard regression banner feed.
func cmdDebugRegressions(args []string) int {
	if len(args) > 0 && args[0] == "rollback" {
		return cmdDebugRegressionRollback(args[1:])
	}
	if len(args) > 0 && args[0] == "watch" {
		return cmdDebugRegressionsWatch(args[1:])
	}
	if len(args) > 0 {
		switch args[0] {
		case "ack", "acknowledge", "dismiss", "resolve", "reopen":
			return cmdDebugRegressionAction(args[1:], args[0])
		}
	}
	fs := newFlagSet("debug regressions", flag.ContinueOnError)
	since := fs.String("since", "", "lookback window (e.g. 30m, 24h, 3d)")
	all := fs.Bool("all", false, "list regressions for every app in the account")
	flagArgs, positional := normalizeDebugFlagArgs(args, map[string]bool{"since": true, "all": false})
	if err := fs.Parse(flagArgs); err != nil {
		return 1
	}
	if (*all && len(positional) != 0) || (!*all && len(positional) != 1) {
		PrintUsage(os.Stderr, "usage: gregale debug regressions [--all] [--since D] [<slug>]", debugCmdDocsTopic)
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if *all {
		return cmdDebugRegressionsAll(context.Background(), client, *since)
	}
	slug := positional[0]
	resp, err := client.ListAppDebugRegressions(context.Background(), slug, *since)
	if err != nil {
		return printErr("Could not list regressions", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	renderDebugRegressionsTable(osStdout, resp)
	return 0
}

// cmdDebugRegressionAction changes the triage state of one regression. The
// deployment and route form the observation key, so actions stay precise even
// when several routes regress on the same deployment.
func cmdDebugRegressionAction(args []string, action string) int {
	if action == "ack" {
		action = "acknowledge"
	}
	fs := newFlagSet("debug regressions "+action, flag.ContinueOnError)
	deploymentID := fs.String("deployment-id", "", "regression deployment UUID")
	route := fs.String("route", "", "regression route")
	dismissedUntil := fs.String("dismissed-until", "", "dismissal expiry (RFC3339; default 24h)")
	flagArgs, positional := normalizeDebugFlagArgs(args, map[string]bool{
		"deployment-id": true, "route": true, "dismissed-until": true,
	})
	if err := fs.Parse(flagArgs); err != nil {
		return 1
	}
	if len(positional) != 1 {
		PrintUsage(os.Stderr, "usage: gregale debug regressions "+action+" [--deployment-id UUID] [--route P] [--dismissed-until RFC3339] <slug>", debugCmdDocsTopic)
		return 1
	}
	if *deploymentID == "" || *route == "" {
		return printErr("Incomplete debugger regression key", fmt.Errorf("--deployment-id and --route are required"))
	}
	if action != "dismiss" && *dismissedUntil != "" {
		return printErr("Invalid dismissal expiry", fmt.Errorf("--dismissed-until is only valid with dismiss"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	resp, err := client.UpdateAppDebugRegression(context.Background(), positional[0], api.DebugRegressionActionRequest{
		DeploymentID:   *deploymentID,
		Route:          *route,
		Action:         action,
		DismissedUntil: *dismissedUntil,
	})
	if err != nil {
		return printErr("Could not update debugger regression", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	PrintOK(osStdout, "Regression %s for %s is now %s.", resp.Regression.Route, positional[0], resp.Regression.State)
	return 0
}

// cmdDebugRegressionRollback makes the remediation step discoverable from
// the debugger while retaining the existing rollback API and its explicit
// confirmation guard. Without --to the platform selects its normal rollback
// target; --to is useful when the regression table identifies the intended
// prior deployment directly.
func cmdDebugRegressionRollback(args []string) int {
	fs := newFlagSet("debug regressions rollback", flag.ContinueOnError)
	to := fs.String("to", "", "target superseded deployment id (default: most recent)")
	yes := fs.Bool("yes", false, "confirm the rollback")
	flagArgs, positional := normalizeDebugFlagArgs(args, map[string]bool{"to": true, "yes": false})
	if err := fs.Parse(flagArgs); err != nil {
		return 1
	}
	if len(positional) != 1 {
		PrintUsage(os.Stderr, "usage: gregale debug regressions rollback [--to DEPLOYMENT_ID] --yes <slug>", debugCmdDocsTopic)
		return 1
	}
	if !*yes {
		return printErr("Rollback not confirmed", fmt.Errorf("pass --yes to roll back from the debugger"))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	deployment, err := client.RollbackTo(context.Background(), positional[0], *to)
	if err != nil {
		return printErr("Debugger rollback failed", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(deployment))
	}
	if *to != "" {
		PrintOK(osStdout, "Rolled back %s to %s via debugger.", positional[0], *to)
	} else {
		PrintOK(osStdout, "Rolled back %s to %s via debugger.", positional[0], deployment.ID)
	}
	return 0
}

// cmdDebugCompare renders the per-route compare between two
// deployments. POSTs the body shape and renders the merged
// per-route stats.
func cmdDebugCompare(args []string) int {
	fs := newFlagSet("debug compare", flag.ContinueOnError)
	since := fs.String("since", "", "lookback window (e.g. 30m, 24h, 3d)")
	until := fs.String("until", "", "end of comparison window (RFC3339; default now)")
	route := fs.String("route", "", "route filter: /path matches every method, \"METHOD /path\" one")
	source := fs.String("source", "", "source deployment id")
	mirror := fs.String("mirror", "", "mirror deployment id")
	flagArgs, positional := normalizeDebugFlagArgs(args, map[string]bool{
		"since":  true,
		"until":  true,
		"route":  true,
		"source": true,
		"mirror": true,
	})
	if err := fs.Parse(flagArgs); err != nil {
		return 1
	}
	if len(positional) != 1 || *source == "" || *mirror == "" {
		PrintUsage(os.Stderr, "usage: gregale debug compare --source <id> --mirror <id> [--route P] [--since D] [--until RFC3339] <slug>", debugCmdDocsTopic)
		return 1
	}
	if *until != "" {
		if _, err := time.Parse(time.RFC3339, *until); err != nil {
			return printErr("Invalid comparison end", fmt.Errorf("--until must be an RFC3339 timestamp"))
		}
	}
	slug := positional[0]
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	resp, err := client.CompareAppDebugDeployments(context.Background(), slug, *source, *mirror, *route, *since, *until)
	if err != nil {
		return printErr("Could not compare deployments", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(resp))
	}
	renderDebugCompareTable(osStdout, resp)
	return 0
}

// renderDebugRequestsTable prints the request list. Rows are collapsed
// per-minute telemetry buckets (COUNT requests each), so the list API
// usually carries no public request ID. The REQUEST_ID column is shown only
// when a row has one. It used to print "—" on every row, which suggested the
// IDs were lost; they are retained in the request-ID journal and resolve
// through `debug requests get`.
func renderDebugRequestsTable(w io.Writer, resp api.DebugTelemetryListResponse) {
	showRequestID := false
	for _, r := range resp.Requests {
		if r.RequestID != "" {
			showRequestID = true
			break
		}
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	if showRequestID {
		_, _ = fmt.Fprintln(tw, "ROW_ID\tREQUEST_ID\tTRACE_ID\tROUTE\tMETHOD\tSTATUS\tLATENCY_MS\tCOUNT\tCOLD\tCONSUMER\tRECEIVED_AT")
	} else {
		_, _ = fmt.Fprintln(tw, "ROW_ID\tTRACE_ID\tROUTE\tMETHOD\tSTATUS\tLATENCY_MS\tCOUNT\tCOLD\tCONSUMER\tRECEIVED_AT")
	}
	for _, r := range resp.Requests {
		cold := ""
		if r.ColdBoot {
			cold = "yes"
		}
		consumer := r.ConsumerID
		if consumer == "" {
			consumer = "anonymous"
		}
		requestID := r.RequestID
		if requestID == "" {
			requestID = "—"
		}
		traceID := "—"
		if r.TraceID != nil && *r.TraceID != "" {
			traceID = *r.TraceID
		}
		if showRequestID {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t", r.ID, requestID)
		} else {
			_, _ = fmt.Fprintf(tw, "%s\t", r.ID)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\t%d\t%s\t%s\t%s\n",
			traceID, r.Route, r.Method, r.Status, r.LatencyMS, r.Count, cold, consumer, r.ReceivedAt)
	}
	_ = tw.Flush()
	if !showRequestID && len(resp.Requests) > 0 {
		_, _ = fmt.Fprintln(w, "look up one request by its x-faas-request-id: gregale debug requests get <slug> <request-id>")
	}
	if resp.RetentionClamped {
		_, _ = fmt.Fprintln(w, "window clamped to the plan's telemetry retention")
	}
	if resp.Complete {
		_, _ = fmt.Fprintln(w, "page complete for the retained window")
	} else if resp.NextCursor != "" {
		_, _ = fmt.Fprintf(w, "more rows available; next_cursor=%s\n", resp.NextCursor)
	}
}

func renderDebugRequestMetadata(w io.Writer, r api.DebugTelemetryRequestItem) {
	if r.ID != "" {
		_, _ = fmt.Fprintf(w, "Row ID:     %s\n", r.ID)
	}
	if r.RequestID != "" {
		_, _ = fmt.Fprintf(w, "Public ID:  %s\n", r.RequestID)
	}
	if r.EvidenceStatus == "request_id_only" {
		_, _ = fmt.Fprintln(w, "Evidence:   request ID is retained, but detailed request telemetry is unavailable")
		if r.TraceID != nil && *r.TraceID != "" {
			_, _ = fmt.Fprintf(w, "Trace ID:   %s\n", *r.TraceID)
		}
		_, _ = fmt.Fprintf(w, "Received:   %s\n", r.ReceivedAt)
		return
	}
	if r.TraceID != nil && *r.TraceID != "" {
		_, _ = fmt.Fprintf(w, "Trace ID:   %s\n", *r.TraceID)
	}
	_, _ = fmt.Fprintf(w, "Route:      %s\n", requestLine(r.Method, r.Route))
	_, _ = fmt.Fprintf(w, "Status:     %d\n", r.Status)
	_, _ = fmt.Fprintf(w, "Latency:    %d ms\n", r.LatencyMS)
	_, _ = fmt.Fprintf(w, "Count:      %d\n", r.Count)
	_, _ = fmt.Fprintf(w, "Deployment: %s\n", r.DeploymentID)
	if r.InstanceID != "" {
		_, _ = fmt.Fprintf(w, "Instance:   %s\n", r.InstanceID)
	}
	if r.WakeID != "" {
		_, _ = fmt.Fprintf(w, "Wake:       %s\n", r.WakeID)
	}
	if r.ConsumerID != "" {
		_, _ = fmt.Fprintf(w, "Consumer:   %s\n", r.ConsumerID)
	}
	if r.ColdBoot {
		_, _ = fmt.Fprintln(w, "Cold boot:  yes")
	}
	if r.Guest != nil {
		_, _ = fmt.Fprintf(w, "Guest:      %s · %d ms · %s\n", r.Guest.Runtime, r.Guest.DurationMS, r.Guest.Outcome)
	}
	_, _ = fmt.Fprintf(w, "Received:   %s\n", r.ReceivedAt)
}

func renderDebugCoverage(w io.Writer, resp api.DebugCoverageResponse) {
	_, _ = fmt.Fprintf(w, "Debugger coverage · window %s → %s\n", resp.WindowStart, resp.WindowEnd)
	_, _ = fmt.Fprintf(w, "app %s · since %s · plan retention %d days\n", resp.AppID, resp.Since, resp.PlanRetentionDays)
	// ErrorRequests counts every status >= 400; `debug status` counts server
	// errors (5xx) only, so an unlabelled "errors" read as a contradiction.
	_, _ = fmt.Fprintf(w, "telemetry rows: %d · represented requests: %d · 4xx/5xx responses: %d\n", resp.TelemetryRows, resp.RepresentedRequests, resp.ErrorRequests)
	if resp.RequestsNotRetained != nil && *resp.RequestsNotRetained > 0 {
		_, _ = fmt.Fprintf(w, "not kept: at least %d requests counted by analytics; the plan's per-minute debugger limit turned them away\n", *resp.RequestsNotRetained)
	}
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "SIGNAL\tROWS\tREQUESTS\tRATE")
	for _, item := range []struct {
		name   string
		signal api.DebugCoverageSignal
	}{
		{name: "trace linked", signal: resp.TraceLinked},
		{name: "span evidence", signal: resp.SpanEvidence},
		{name: "wake evidence", signal: resp.WakeEvidence},
		{name: "guest evidence", signal: resp.GuestEvidence},
	} {
		_, _ = fmt.Fprintf(tw, "%s\t%d\t%d\t%.1f%%\n", item.name, item.signal.Rows, item.signal.Requests, item.signal.RatePct)
	}
	_ = tw.Flush()
	if resp.OldestTelemetryAt == "" {
		_, _ = fmt.Fprintln(w, "observed range: no telemetry in this window")
	} else {
		_, _ = fmt.Fprintf(w, "observed range: %s → %s\n", resp.OldestTelemetryAt, resp.LatestTelemetryAt)
	}
}

func renderDebugDependencies(w io.Writer, resp api.DebugDependencyLatencyResponse) {
	_, _ = fmt.Fprintf(w, "Dependency latency · window %s → %s\n", resp.WindowStart, resp.WindowEnd)
	_, _ = fmt.Fprintf(w, "app %s · since %s · telemetry rows: %d · represented requests: %d · span samples: %d\n", resp.AppID, resp.Since, resp.TelemetryRows, resp.RepresentedRequests, resp.SpanSamples)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "REGRESSION\tTYPE\tKIND\tDEPENDENCY\tCALLS\tERROR_RATE\tP50\tP95\tP99\tEXCL_P95\tCURRENT_EXCL\tEXCL_DELTA\tBASE_P95\tCURRENT_P95\tDELTA")
	for _, dependency := range resp.Dependencies {
		regression := ""
		if dependency.Regression {
			regression = fmt.Sprintf("yes (%.2fx)", dependency.RegressionFactor)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%.2f%%\t%dms\t%dms\t%dms\t%dms\t%dms\t%dms\t%dms\t%dms\t%dms\n",
			regression, dependency.Type, dependency.Kind, dependency.Name, dependency.Calls, dependency.ErrorRatePct,
			dependency.P50MS, dependency.P95MS, dependency.P99MS, dependency.ExclusiveP95MS, dependency.CurrentExclusiveP95MS, dependency.ExclusiveP95DeltaMS,
			dependency.BaselineP95MS, dependency.CurrentP95MS, dependency.P95DeltaMS)
	}
	_ = tw.Flush()
	if len(resp.Edges) > 0 {
		_, _ = fmt.Fprintln(w, "\nDependency impact edges")
		edges := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(edges, "REGRESSION\tFROM\tTO\tCALLS\tERROR_RATE\tP95\tEXCL_P95\tCURRENT_EXCL\tEXCL_DELTA\tEXAMPLES")
		for _, edge := range resp.Edges {
			regression := ""
			if edge.Regression {
				regression = fmt.Sprintf("yes (%.2fx)", edge.RegressionFactor)
			}
			from := edge.From.Type + "/" + edge.From.Name
			if edge.From.Kind != "" {
				from = from + " (" + edge.From.Kind + ")"
			}
			to := edge.To.Type + "/" + edge.To.Name
			if edge.To.Kind != "" {
				to = to + " (" + edge.To.Kind + ")"
			}
			examples := make([]string, 0, len(edge.Exemplars))
			for _, exemplar := range edge.Exemplars {
				examples = append(examples, exemplar.Window+":"+exemplar.RequestID)
			}
			_, _ = fmt.Fprintf(edges, "%s\t%s\t%s\t%d\t%.2f%%\t%dms\t%dms\t%dms\t%dms\t%s\n",
				regression, from, to, edge.Calls, edge.ErrorRatePct, edge.P95MS, edge.ExclusiveP95MS, edge.CurrentExclusiveP95MS, edge.ExclusiveP95DeltaMS, strings.Join(examples, ","))
		}
		_ = edges.Flush()
	}
	if resp.RetentionClamped {
		_, _ = fmt.Fprintln(w, "window clamped to the plan's telemetry retention")
	}
	if resp.Truncated || !resp.Complete {
		_, _ = fmt.Fprintln(w, "result truncated by the debugger row/cardinality cap")
	} else {
		_, _ = fmt.Fprintln(w, "result complete for the retained span evidence")
	}
}

// renderDebugRequestEvidence keeps the request investigation loop useful
// without requiring jq. It deliberately renders only the bounded fields
// returned by the evidence endpoint; request payloads and raw attributes are
// not part of this surface.
func renderDebugRequestEvidence(w io.Writer, resp api.DebugRequestEvidenceResponse) {
	r := resp.Request
	_, _ = fmt.Fprintf(w, "%s · HTTP %d · %d ms\n", requestLine(r.Method, r.Route), r.Status, r.LatencyMS)
	_, _ = fmt.Fprintf(w, "telemetry row %s", r.ID)
	if r.RequestID != "" {
		_, _ = fmt.Fprintf(w, " · public request %s", compactInspectFailureText(r.RequestID))
	}
	if r.TraceID != nil && *r.TraceID != "" {
		_, _ = fmt.Fprintf(w, " · trace %s", *r.TraceID)
	}
	if r.DeploymentID != "" {
		_, _ = fmt.Fprintf(w, " · deployment %s", r.DeploymentID)
	}
	if r.InstanceID != "" {
		_, _ = fmt.Fprintf(w, " · instance %s", r.InstanceID)
	}
	if r.WakeID != "" {
		_, _ = fmt.Fprintf(w, " · wake %s", r.WakeID)
	}
	_, _ = fmt.Fprintln(w)
	if r.ReceivedAt != "" {
		_, _ = fmt.Fprintf(w, "received %s", r.ReceivedAt)
		if r.Count > 1 {
			_, _ = fmt.Fprintf(w, " · collapsed count %d", r.Count)
		}
		_, _ = fmt.Fprintln(w)
	}
	if r.ColdBoot {
		_, _ = fmt.Fprintln(w, "signal cold boot")
	}
	if r.Guest != nil {
		_, _ = fmt.Fprintf(w, "guest: %s · %d ms · %s", r.Guest.Runtime, r.Guest.DurationMS, r.Guest.Outcome)
		if r.Guest.ErrorClass != "" {
			_, _ = fmt.Fprintf(w, " · error %s", r.Guest.ErrorClass)
		}
		_, _ = fmt.Fprintln(w)
	}
	if r.Status >= 500 && r.Status < 600 && resp.Explanation.Status != "regression_detected" &&
		!slices.ContainsFunc(resp.Explanation.Findings, func(finding api.DebugEvidenceFinding) bool {
			return finding.Code != "request_failure" && finding.Code != "evidence_gap"
		}) {
		_, _ = fmt.Fprintln(w, "The recorded evidence does not establish why this request failed.")
	}
	renderDebugRequestExplanation(w, resp.Explanation)

	if len(resp.Timeline) == 0 {
		_, _ = fmt.Fprintln(w, "timeline: no retained markers")
	} else {
		_, _ = fmt.Fprintln(w, "TIMELINE")
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "AT\tPHASE\tEVENT\tDETAILS")
		for _, event := range resp.Timeline {
			at := event.At
			if event.Approximate {
				at = "~" + at
			}
			details := event.Summary
			if event.DurationMS > 0 {
				details += fmt.Sprintf(" · %d ms", event.DurationMS)
			}
			if event.Status > 0 {
				details += fmt.Sprintf(" · HTTP %d", event.Status)
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", at, event.Phase, event.Kind, details)
		}
		_ = tw.Flush()
	}

	if len(resp.Correlation.Stages) > 0 {
		_, _ = fmt.Fprintln(w, "CORRELATION")
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "PHASE\tSTATUS\tDURATION_MS\tEVIDENCE\tDETAILS")
		for _, stage := range resp.Correlation.Stages {
			duration := "-"
			if stage.DurationMS > 0 {
				duration = fmt.Sprintf("%d", stage.DurationMS)
			}
			evidence := "-"
			if stage.EvidenceCount > 0 {
				evidence = fmt.Sprintf("%d", stage.EvidenceCount)
			}
			details := stage.Reason
			if details == "" {
				details = "-"
			}
			if stage.Approximate {
				details = "~ " + details
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", stage.Phase, stage.Status, duration, evidence, details)
		}
		_ = tw.Flush()
		if !resp.Correlation.Complete {
			_, _ = fmt.Fprintln(w, "correlation incomplete: missing or partial stages are shown above")
		}
	}

	if len(resp.DependencyLatency) == 0 {
		_, _ = fmt.Fprintln(w, "dependency latency: no retained dependency spans")
	} else {
		_, _ = fmt.Fprintln(w, "DEPENDENCY LATENCY")
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "TYPE\tKIND\tSPAN\tCALLS\tERRORS\tTOTAL_MS\tMAX_MS")
		for _, dependency := range resp.DependencyLatency {
			kind := dependency.Kind
			if kind == "" {
				kind = "-"
			}
			errors := "-"
			if dependency.Errors > 0 {
				errors = fmt.Sprintf("%d", dependency.Errors)
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%s\t%d\t%d\n",
				dependency.Type, kind, dependency.Name, dependency.Calls, errors,
				dependency.TotalDurationMS, dependency.MaxDurationMS)
		}
		_ = tw.Flush()
		if resp.DependencyLatencyTruncated {
			_, _ = fmt.Fprintln(w, "dependency latency truncated to the slowest retained groups")
		}
		if resp.SpansTruncated {
			_, _ = fmt.Fprintln(w, "dependency latency is based on the slowest retained spans")
		}
	}

	if len(resp.Spans) == 0 {
		_, _ = fmt.Fprintln(w, "span evidence: no linked OTel spans")
	} else {
		_, _ = fmt.Fprintln(w, "SPAN EVIDENCE")
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "SPAN\tKIND\tDURATION_MS\tSTATUS\tDB_FINGERPRINT")
		for _, span := range resp.Spans {
			status := span.Status
			if status == "" {
				status = "-"
			}
			dbFingerprint := span.DBStatement
			if dbFingerprint == "" {
				dbFingerprint = "-"
			}
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\n", span.Name, span.Kind, span.DurationNanos/1_000_000, status, dbFingerprint)
		}
		_ = tw.Flush()
		if resp.SpansTruncated {
			_, _ = fmt.Fprintln(w, "span evidence truncated to the slowest retained spans")
		}
	}
	if resp.GeneratedAt != "" {
		_, _ = fmt.Fprintf(w, "evidence generated %s\n", resp.GeneratedAt)
	}
}

func renderDebugRequestExplanation(w io.Writer, explanation api.DebugEvidenceExplanation) {
	if headline := strings.TrimSpace(explanation.Headline); headline != "" {
		_, _ = fmt.Fprintf(w, "explanation: %s\n", headline)
	}
	if explanation.Diagnosis != "" || explanation.Confidence != "" {
		_, _ = fmt.Fprintf(w, "diagnosis: %s", explanation.Diagnosis)
		if explanation.Confidence != "" {
			_, _ = fmt.Fprintf(w, " (%s confidence)", explanation.Confidence)
		}
		_, _ = fmt.Fprintln(w)
	}
	if len(explanation.Findings) > 0 {
		_, _ = fmt.Fprintln(w, "FINDINGS")
		for _, finding := range explanation.Findings {
			_, _ = fmt.Fprintf(w, "- %s [%s] %s\n", finding.Title, finding.Confidence, finding.Detail)
		}
	}
	if len(explanation.Recommendations) > 0 {
		_, _ = fmt.Fprintln(w, "NEXT ACTIONS")
		for _, recommendation := range explanation.Recommendations {
			_, _ = fmt.Fprintf(w, "- %s: %s\n", recommendation.Action, recommendation.Detail)
		}
	}
}

// normalizeDebugFlagArgs lets the debug commands accept a slug either before
// or after flags. The standard flag package stops parsing at the first
// positional argument, which made the documented `... <slug> --since ...`
// form silently ignore filters. Only known value-taking flags consume the
// following argument; unknown flags are left for flag.FlagSet to report.
func normalizeDebugFlagArgs(args []string, valueFlags map[string]bool) (flagArgs, positional []string) {
	for len(args) > 0 {
		arg := args[0]
		args = args[1:]
		if arg == "--" {
			positional = append(positional, args...)
			break
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			flagArgs = append(flagArgs, arg)
			name := strings.TrimLeft(arg, "-")
			if strings.IndexByte(name, '=') < 0 && valueFlags[name] && len(args) > 0 {
				flagArgs = append(flagArgs, args[0])
				args = args[1:]
			}
			continue
		}
		positional = append(positional, arg)
	}
	return flagArgs, positional
}

func renderDebugRegressionsTable(w io.Writer, resp api.DebugRegressionsResponse) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "DEPLOYMENT\tROUTE\tKIND\tSTATE\tFACTOR\tP95_MS\tP95_BASE_MS\tERRORS\tAFFECTED\tLAST_DETECTED\tSUSPECTED")
	for _, r := range resp.Regressions {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\t%d\t%s\t%d\t%s\t%s\n",
			r.DeploymentID, r.Route, regressionKind(r.Kind), r.State, r.Factor, r.P95MS, r.P95BaseMS, formatRegressionErrors(r), r.AffectedCount, r.LastDetectedAt, formatSuspectedDependency(r.SuspectedDependency))
	}
	_ = tw.Flush()
}

// regressionKind reads an absent kind (an older server) as latency.
func regressionKind(kind string) string {
	if kind == "" {
		return "latency"
	}
	return kind
}

// formatRegressionErrors renders the 5xx share before→after the deployment
// (`0→12.5%`) for observations that include the error signal, else "-".
func formatRegressionErrors(r api.DebugRegressionItem) string {
	if r.Kind != "errors" && r.Kind != "latency_and_errors" {
		return "-"
	}
	return fmt.Sprintf("%s→%s%%", strconv.FormatFloat(r.ErrorRateBasePct, 'f', -1, 64), strconv.FormatFloat(r.ErrorRatePct, 'f', -1, 64))
}

// formatSuspectedDependency renders `postgresql "SELECT orders" 82→191ms`
// for a latency suspect, `postgresql "SELECT orders" errors 0→12.5% QueryTimeout`
// for a failure suspect, or "-" when the detector named no dependency.
func formatSuspectedDependency(suspect *api.DebugSuspectedDependency) string {
	if suspect == nil {
		return "-"
	}
	kind := suspect.Kind
	if kind == "" {
		kind = suspect.Type
	}
	if suspect.Reason == "failures" {
		out := fmt.Sprintf("%s %q errors %s→%s%%", kind, suspect.Name,
			strconv.FormatFloat(suspect.BaselineErrorRatePct, 'f', -1, 64), strconv.FormatFloat(suspect.ErrorRatePct, 'f', -1, 64))
		if suspect.ErrorType != "" {
			out += " " + suspect.ErrorType
		}
		return out
	}
	return fmt.Sprintf("%s %q %d→%dms", kind, suspect.Name, suspect.P95BaseMS, suspect.P95MS)
}

func renderDebugCompareTable(w io.Writer, resp api.DebugCompareResponse) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintf(tw, "Source: %s\n", resp.Source)
	_, _ = fmt.Fprintf(tw, "Mirror: %s\n", resp.Mirror)
	_, _ = fmt.Fprintln(tw, "ROUTE\tSOURCE_P50\tSOURCE_P95\tSOURCE_P99\tSOURCE_N\tMIRROR_P50\tMIRROR_P95\tMIRROR_P99\tMIRROR_N\tP95_DELTA")
	for _, r := range resp.Routes {
		// A side with no samples has no p95; its zero is not a measurement,
		// and "-846" read as the mirror being 846 ms faster.
		delta := "-"
		if r.SourceN > 0 && r.MirrorN > 0 {
			delta = fmt.Sprintf("%+d", r.MirrorP95-r.SourceP95)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%d\t%s\n",
			r.Route, r.SourceP50, r.SourceP95, r.SourceP99, r.SourceN,
			r.MirrorP50, r.MirrorP95, r.MirrorP99, r.MirrorN, delta)
	}
	_ = tw.Flush()
}

// requestLine renders a request as "METHOD /path". Request telemetry stores
// the route with its method already ("GET /"), so prefixing the method again
// printed "GET GET /" in every debugger and trace view (hunt #8).
func requestLine(method, route string) string {
	method = strings.TrimSpace(method)
	route = strings.TrimSpace(route)
	switch {
	case route == "":
		return method
	case method == "" || strings.HasPrefix(route, method+" "):
		return route
	}
	return method + " " + route
}
