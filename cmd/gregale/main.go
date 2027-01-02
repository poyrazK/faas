// Command gregale is the customer-facing CLI and the primary interface to the
// platform (docs/faas_ux_spec.md §3). Everything the platform does is
// possible from here.
//
// Exit codes follow docs/faas_ux_spec.md §3.2: 0 ok, 1 user error, 2 auth,
// 3 platform/infra. See also the brand-residue sweep that landed in the
// same PR as the rename — every string in this file should say `gregale`,
// not `faas`. Top-level help is rendered from cli_meta.go, so a new
// dispatcher arm must add a matching manifest entry.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/wire"
)

// docsURL is the canonical link printed at the bottom of the usage string.
var docsURL = docsSiteURL

// topLevelUsage renders root help in the command tree's names
// (ADR-20261026145832). The default view is the first screen for a new
// customer; showAll lists the shortcuts and every noun by family, and
// showOperator adds operator commands and today's earlier names.
func topLevelUsage(showAll, showOperator bool) string {
	var b strings.Builder
	discovery := newCliTreeDiscovery()
	b.WriteString("gregale — deploy apps and functions that scale to zero.\n\n")
	b.WriteString("Usage:\n  gregale <command> [flags]\n")
	if showAll {
		writeCliTreeCommands(&b, discovery)
		if showOperator {
			b.WriteString("\nOperator and compatibility:\n")
			for _, command := range advancedCliCommands() {
				writeRootHelpEntry(&b, command.Name, command.Short)
			}
			writeCliEarlierNames(&b, discovery)
		}
		b.WriteString("\nRun 'gregale <command> --help' for command details.\n")
	} else {
		b.WriteString("\nGet started:\n")
		writeCliTreeDailyCommands(&b, discovery)
		b.WriteString("\nExamples:\n")
		b.WriteString("  gregale start\n  gregale deploy --preview\n")
		b.WriteString("  gregale preview checkout '<failed-release-url>' --path ../preview-repair --fetch --reproduce --json\n")
		b.WriteString("\nRun 'gregale help --all' for every command, or 'gregale <command> --help' for details.\n")
	}
	if showAll && !showOperator {
		b.WriteString("Run 'gregale help --all --operator' to include operator and compatibility commands.\n")
	}
	writeGlobalFlagHelp(&b)
	fmt.Fprintf(&b, "Docs: %s\n", docsURL)
	return b.String()
}

func writeRootHelpEntry(b *strings.Builder, name, short string) {
	fmt.Fprintf(b, "  %-22s %s\n", name, short)
}

// leadingWords returns the arguments before the first flag, joined.
func leadingWords(args []string) string {
	var words []string
	for _, arg := range args {
		if strings.HasPrefix(arg, "-") {
			break
		}
		words = append(words, arg)
	}
	return strings.Join(words, " ")
}

func hasHelpFlag(args []string) bool {
	for _, arg := range args {
		if arg == "--" {
			return false
		}
		if arg == "--help" || arg == "-h" {
			return true
		}
	}
	return false
}

func main() {
	os.Exit(run(os.Args[1:]))
}

func init() {
	// Tier A8 / ADR-083: gregaleVersion is the value substituted into
	// the man page header (`.TH GREGALE 1 "date" "gregale" "version"`). Wired once
	// at process boot from wire.Version so the man page reflects the
	// binary the user is running, not a hardcoded literal.
	gregaleVersion = wire.Version
}

// debugOfflineVerbs are the `gregale debug` verbs that read saved incidents
// and so run before the connection profile is checked.
var debugOfflineVerbs = map[string]bool{
	"continue": true, "handoff": true, "incidents": true,
	"investigate": true, "evidence": true, "verify": true,
}

func run(args []string) (status int) {
	args = protectImageRunCommandArgs(args)
	previousHTTPTimeout := httpRequestTimeout
	httpRequestTimeout = 0
	defer func() { httpRequestTimeout = previousHTTPTimeout }()
	previousDebug, previousTrace := httpDebugEnabled, activeHTTPDebug.Load()
	httpDebugEnabled = false
	activeHTTPDebug.Store(nil)
	var invocationTrace *httpDebugRecorder
	defer func() {
		if invocationTrace != nil {
			invocationTrace.close()
		}
		httpDebugEnabled = previousDebug
		activeHTTPDebug.Store(previousTrace)
	}()
	resetCapabilityView()
	previousJSON, previousUsageHelp, previousPath := jsonOutput, jsonUsageHelp, invokedCommandPath
	previousFlagHelpPath := invokedFlagHelpPath
	defer func() {
		jsonOutput = previousJSON
		jsonUsageHelp = previousUsageHelp
		invokedCommandPath = previousPath
		invokedFlagHelpPath = previousFlagHelpPath
	}()
	previousRetries := httpReadRetries
	httpReadRetries = 0
	defer func() { httpReadRetries = previousRetries }()
	previousAutomation, previousWait, previousOrg, previousReason := nonInteractive, approvalWaitEnabled, projectOrganization, agentReason
	defer func() {
		nonInteractive, approvalWaitEnabled, projectOrganization, agentReason = previousAutomation, previousWait, previousOrg, previousReason
	}()
	nonInteractive = false
	projectOrganization = ""
	agentReason = os.Getenv("GREGALE_AGENT_REASON")
	approvalWaitEnabled = os.Getenv("GREGALE_WAIT_FOR_APPROVAL") == "1"
	previousInsecureWarned := insecureAPIWarned
	defer func() { insecureAPIWarned = previousInsecureWarned }()
	insecureAPIWarned = false
	var automationErr error
	args, automationErr = extractAutomationFlag(args)
	previousProfile := profileOverride
	defer func() { profileOverride = previousProfile }()
	profileOverride = ""
	var profileErr error
	args, profileErr = extractConnectionProfile(args)
	invalidJSON := invalidJSONFlagValue(args)
	// Issue #64 D1: every command accepts --json (top-level). Strip
	// it before dispatch and set jsonOutput so per-command printers
	// switch to NDJSON/indented JSON. FAAS_JSON=1 env also works.
	args = applyJSONFlag(args)
	if invalidJSON != "" {
		PrintUsage(os.Stderr, "invalid --json value "+invalidJSON+"; use true or false", "cli")
		return 1
	}
	if automationErr != nil {
		return printErr("Invalid automation option", automationErr)
	}
	if profileErr != nil {
		return printErr("Invalid connection profile", profileErr)
	}
	// The explicit help command offers structured discovery before argument
	// rewriting or connection validation. --help keeps its human usage contract.
	if jsonOutput && len(args) > 0 && args[0] == "help" {
		return runJSONHelp(args[1:])
	}
	if httpDebugEnabled {
		invocationTrace = &httpDebugRecorder{out: osStderr}
		activeHTTPDebug.Store(invocationTrace)
	}
	// ADR-20261112223000 §5: help read by a coding agent starts with a
	// pointer to the task guide, on stderr so help's stdout is unchanged.
	if hasHelpFlag(args) || (len(args) > 0 && args[0] == "help") || len(args) == 0 {
		printAgentHint(osStderr)
	}
	// ADR-20261026145832: a path in the new command tree runs the command
	// that implements it today, so help, gating and dispatch see that path.
	typed := args
	previousTypedNoun := typedNoun
	typedNoun = ""
	if len(typed) > 0 {
		typedNoun = typed[0]
	}
	defer func() { typedNoun = previousTypedNoun }()
	args, err := rewriteCliTree(args)
	if err != nil {
		if errors.As(err, new(errFoldFlagRequired)) {
			return printErr("Missing required flag", err)
		}
		if errors.As(err, new(errTreeVerbMissing)) {
			return printErr("Unknown subcommand", err)
		}
		return printErr("Invalid app target", err)
	}
	if code, moved := movedOperatorCommand(args); moved {
		return code
	}
	if slices.Equal(typed, args) {
		printCliTreeHint(osStderr, typed)
	}
	args = normalizeTreeFlags(args)
	// A flag that reaches another capability answers like an unknown flag
	// while that capability is hidden for the account (cliFlag.Capability).
	if len(args) > 0 {
		if name, hidden := hiddenFlagArg(manifestLeafFlags(args), args[1:]); hidden {
			return printErr("Unknown flag", fmt.Errorf("gregale: unknown flag %s; run 'gregale %s --help' for its options", name, leadingWords(typed)))
		}
	}
	// A bare group that has nothing to run on its own lists its commands, as
	// its --help does; `gregale bucket` printed one subcommand's usage and
	// `gregale mcp` the usage of `mcp server` (Hunt 32 H32-2).
	if len(typed) == 1 && bareGroupListsCommands[typed[0]] {
		if printTreeManifestHelp(osStderr, typed) {
			return 1
		}
	}
	// Help under a tree noun or a shortcut comes from the tree manifest the
	// reference renders, so it names the same verbs at every depth.
	if words, ok := treeHelpWords(typed); ok {
		if cliTreeTopicHidden(cliTreeTopic{Path: leadingTreeWords(words)}) {
			return unavailableHelp(strings.Join(leadingTreeWords(words), " "), args)
		}
		if printTreeManifestHelp(osStdout, words) {
			return 0
		}
	}
	// A topic is what the user typed: `mcp server --help` rewrites to `mcp
	// --help`, whose topic is another page.
	if topic, ok := cliTreeHelpTopic(args); ok && slices.Equal(typed, args) {
		if cliTreeTopicHidden(topic) {
			return unavailableHelp(strings.Join(leadingTreeWords(typed), " "), args)
		}
		printCliTreeHelp(osStdout, topic)
		return 0
	}
	previousUsageFrom, previousUsageTo := treeUsageFrom, treeUsageTo
	treeUsageFrom, treeUsageTo = "", ""
	if from, to, ok := cliTreeHelpRename(typed, args); ok {
		treeUsageFrom, treeUsageTo = from, to
	}
	defer func() { treeUsageFrom, treeUsageTo = previousUsageFrom, previousUsageTo }()
	if len(args) > 0 {
		if noun, ok := lookupCliTreeNoun(args[0]); ok && oldPathDepth(args[:1]) == 0 {
			if len(args) > 1 {
				if path := nestedVerbPath(noun, args[1]); path != "" {
					return printErr("Unknown command", commandDiagnosticError(fmt.Sprintf("gregale: unknown command %q; did you mean 'gregale %s'? Run 'gregale %s --help' for its usage", leadingWords(args), path, path), cliUnknownCommand, strings.Fields(leadingWords(args))))
				}
			}
			return printErr("Unknown command", commandDiagnosticError(fmt.Sprintf("gregale: unknown command %q; run 'gregale %s --help' for its commands", leadingWords(args), noun.Name), cliUnknownCommand, strings.Fields(leadingWords(args))))
		}
	}
	jsonUsageHelp = hasHelpFlag(args)
	invokedCommandPath = publicCommandPath(args)
	invokedFlagHelpPath = ""
	if jsonOutput {
		invokedFlagHelpPath = flagDiagnosticInvocationPath(typed)
	}
	previousHelpPrinted, previousHelpPath := flagHelpPrinted, helpRequestPath
	flagHelpPrinted, helpRequestPath = false, ""
	if jsonUsageHelp {
		helpRequestPath = cliTreeSpellPath(leadingWords(typed))
	}
	defer func() {
		// A parser that printed --help reports the request as a parse error;
		// the user asked for help, so the run succeeded.
		if flagHelpPrinted {
			status = 0
		}
		flagHelpPrinted, helpRequestPath = previousHelpPrinted, previousHelpPath
	}()
	if len(args) == 0 {
		_, _ = fmt.Fprint(osStdout, topLevelUsage(false, false))
		return 0
	}
	if !cliCommandAvailable(args[0]) {
		return unknownCommand(args[0])
	}
	// Saved incident status can be read even when the connection or its
	// capability cache is unusable.
	if len(args) > 2 && args[0] == "debug" && args[1] == "status" && !jsonUsageHelp {
		if usesSavedDebugIncidentStatus(args[2:]) {
			return cmdDebugStatus(args[2:])
		}
	}
	// ADR-20261023115741: a command whose capability is off for the account
	// does not run; unavailableCommand says so.
	if args[0] != "help" {
		if path, capability, hidden := hiddenCommandCapability(args, hasHelpFlag(args[1:])); hidden {
			if !slices.Equal(typed, args) {
				path = strings.Join(leadingTreeWords(typed), " ") // the name the user typed
			}
			// A bare noun whose own command is hidden still lists what the
			// account has under it (`gregale sandbox` on the Free plan).
			if words := leadingTreeWords(typed); len(words) == 1 && !hasHelpFlag(args[1:]) {
				if _, ok := lookupCliTreeNoun(words[0]); ok && !cliTreePathHidden(words) && printTreeManifestHelp(osStderr, words) {
					return 1
				}
			}
			return unavailableCommand(path, capability)
		}
	}
	// Help is always local and comes from the same manifest as completion and
	// the generated reference. This also handles flags preceding --help.
	if len(args) > 1 && args[0] != "help" && hasHelpFlag(args[1:]) {
		if command, ok := lookupNamedHelpCommand(args[0]); ok {
			if printManifestHelpAs(typed, args, command, args[1:]) {
				return 0
			}
		}
	}
	// A command that names its app only with --app also takes the app as the
	// first argument after its verb.
	rewritten, err := appArgumentAsFlag(args)
	if err == nil {
		// …and a command that takes the app only as its first argument also
		// takes --app.
		rewritten, err = appFlagAsArgument(rewritten)
	}
	if err != nil {
		return printErr("Invalid app target", err)
	}
	// …and in a linked checkout the app may be left out entirely.
	args = linkedAppAsArgument(rewritten)
	// Help and version must remain available when saved configuration is broken.
	switch args[0] {
	case "events":
		if len(args) > 1 && args[1] == "test" {
			return cmdEvents(args[1:])
		}
	case "version", "--version", "-v":
		// `gregale version --help` prints usage + docs link; bare
		// `gregale version foo` still prints the version string (POSIX
		// convention — git does the same).
		if len(args) > 1 && (args[1] == "--help" || args[1] == "-h") {
			PrintUsage(os.Stderr, "usage: gregale version", "version")
			return 0
		}
		if jsonOutput {
			// production-us hunt #4: --json version printed "gregale dev".
			return jsonOut(writeJSON(map[string]string{
				"version": wire.Version, "git_sha": wire.GitSHA, "build_time": wire.BuildTime,
			}))
		}
		_, _ = fmt.Fprintf(osStdout, "gregale %s\n", wire.Version)
		return 0
	case "help", "--help", "-h":
		if showAll, showOperator, ok := rootHelpFlags(args[1:]); ok {
			_, _ = fmt.Fprint(osStdout, topLevelUsage(showAll, showOperator))
			return 0
		}
		if command, ok := lookupNamedHelpCommand(args[1]); ok && cliCommandAvailable(command.Name) {
			if printManifestHelpAs(typed, args, command, args[2:]) {
				return 0
			}
		}
		message := "unknown help topic: " + strings.Join(args[1:], " ")
		if len(args) == 2 {
			if suggestion, ok := suggestCommand(args[1]); ok {
				message += fmt.Sprintf("; did you mean 'gregale help %s'?", suggestion)
			}
		}
		PrintUsage(os.Stderr, message, "cli")
		return 1
	case "update":
		// Updating the CLI must work when saved configuration is broken:
		// a newer CLI may be the fix.
		return cmdUpdate(args[1:])
	case "export":
		// Local integrity checks work without a usable connection profile.
		return cmdExport(args[1:])
	case "completion":
		// Tier A8 / ADR-083. Routes to one of bash|zsh|fish|powershell
		// via cmdCompletion; the dispatcher is in completion.go. Like help,
		// it must work with a broken profile: shells source it at startup.
		return cmdCompletion(args[1:])
	case "man":
		// Tier A8 / ADR-083. No arg → gregale(1); one arg →
		// gregale-<command>(1). Dispatcher is in man.go.
		return cmdMan(args[1:])
	case "guide":
		// ADR-20261112223000 §4: the task index; offline, like man.
		return cmdGuide(args[1:])
	case "debug":
		// Saved incidents can be read before checking the connection. A set,
		// not a nested switch: TestCompletion_ManifestDrift reads every case
		// arm in this file as a top-level command.
		if len(args) > 1 && debugOfflineVerbs[args[1]] {
			return cmdDebug(args[1:])
		}
	}
	if err := validateSelectedProfile(); err != nil {
		return printErr("Invalid connection profile", err)
	}
	if code, stop := connectionPreflight(args[0]); stop {
		return code
	}
	switch args[0] {
	case "profile":
		return cmdProfile(args[1:])
	case "config":
		return cmdConfig(args[1:])
	case "link":
		return cmdLink(args[1:])
	case "unlink":
		return cmdUnlink(args[1:])
	case "context":
		return cmdContext(args[1:])
	case "capabilities":
		return cmdCapabilities(args[1:])
	case "login":
		return cmdLogin(args[1:])
	case dispatchSignup:
		return cmdSignup(args[1:])
	case "logout":
		if len(args) > 1 {
			PrintUsage(os.Stderr, "usage: gregale logout", "auth")
			return 1
		}
		return cmdLogout()
	case "claim":
		return cmdClaim(args[1:])
	case "whoami":
		if len(args) > 1 {
			PrintUsage(os.Stderr, "usage: gregale whoami", "auth")
			return 1
		}
		return cmdWhoami()
	case "add":
		return cmdAdd(args[1:])
	case "bucket":
		return cmdBucket(args[1:])
	case "app-volumes":
		return cmdAppVolumes(args[1:])
	case "bindings":
		return cmdBindings(args[1:])
	case "deploy":
		return cmdDeployTarball(args[1:])
	case "start":
		return cmdStart(args[1:])
	case "resume", "promote":
		return cmdGitRecovery(args[0], args[1:])
	case "menu":
		return cmdMenu(args[1:])
	case "diff":
		return environmentDiff(args[1:])
	case "dev":
		return cmdDev(args[1:])
	case "canary":
		return cmdCanary(args[1:])
	case "preview":
		// Mega-C PR-1 / issue #961 leaf 3: `gregale preview
		// destroy <slug>`. Currently a single sub-command;
		// future sub-commands (list, inspect) extend the
		// switch in cmdPreview itself rather than living as
		// siblings in main.go.
		return cmdPreview(args[1:])
	case "previews":
		// ADR 20261021080640: join or leave self-serve platform previews.
		return cmdPreviews(args[1:])
	case "scan":
		// Phase 3 (repo decomposition) — dry-run entry point. Prints
		// the plan as a table or --json, never writes. The
		// transactional apply path lives in cmdDeployTarball when
		// --yes/--json/--only/--project-slug are set.
		return cmdScan(args[1:])
	case "projects":
		return cmdProjects(args[1:])
	case "init":
		return cmdInit(args[1:])
	case "mcp":
		// Both limit verbs share the legacy command and its help page.
		// Preserve the explicit intent when dispatching the canonical path.
		if len(typed) >= 4 && slices.Equal(typed[:3], []string{"mcp", "connection", "limit"}) && (typed[3] == "get" || typed[3] == "set") {
			return cmdMCPConnectionLimits(typed[3], typed[4:])
		}
		return cmdMCP(args[1:])
	case "connect":
		return cmdConnect(args[1:])
	case "github":
		return cmdGithub(args[1:])
	case "functions":
		return cmdFunction(args[1:])
	case "open":
		return cmdOpen(args[1:])
	case dispatchDoctor:
		// Error-explanations cluster (spec §6.4 amendment 1):
		// customer preflight that scans the local cwd for the
		// 8 source-side failure modes. Routes to commands_doctor.go.
		return cmdDoctor(args[1:])
	case dispatchApps:
		// `gregale apps ls` (or `list`, as `projects list` spells it) is an
		// alias for the default list action.
		if len(args) > 1 && (args[1] == "ls" || args[1] == "list") {
			if len(args) != 2 && !hasSelectorFlag(args[2:]) {
				PrintUsage(os.Stderr, "usage: gregale app list [ls|list] [-l SELECTOR]", "apps")
				return 1
			}
			return cmdApps(args[2:])
		}
		if len(args) > 1 && hasSelectorFlag(args[1:2]) {
			return cmdApps(args[1:])
		}
		if len(args) > 1 && args[1] == subRestore {
			return cmdAppsRestore(args[2:])
		}
		if len(args) > 1 && args[1] == "purge" {
			return cmdAppsPurge(args[2:])
		}
		if len(args) > 1 && args[1] == "move" {
			return cmdAppsMove(args[2:])
		}
		// `gregale apps routes <slug>` — ADR-093 Tier B item #2
		// operator entry point. Must come before the default
		// fall-through so a slug-shaped token ("routes") is never
		// misread as the delete path. The delete path requires
		// `-q`/`--quiet`; the routes path takes the slug as args[2]
		// (a 3-token form, distinct from the 2-token delete form).
		if len(args) > 1 && args[1] == "routes" {
			// CR-B1: CodeQL off-by-one (alerts #208 + #209) flagged
			// the unguarded `args[2]` / `args[3:]` access below.
			// Outer guard verifies args[1] == "routes" but does not
			// bounds-check args[2]. Forwarding an empty slug to the leaf
			// gives a usage error instead of listing every app.
			if len(args) < 3 {
				return cmdAppsRoutes("", nil)
			}
			return cmdAppsRoutes(args[2], args[3:])
		}
		// `gregale apps tcp <slug> [list|add|enable|disable|rm]` —
		// app-owned raw TCP listener management. Keep this before the
		// delete fall-through so the subcommand is never parsed as a slug.
		if len(args) > 1 && args[1] == subTCPListeners {
			if len(args) < 3 {
				return cmdAppsTCP("", nil)
			}
			return cmdAppsTCP(args[2], args[3:])
		}
		if len(args) > 1 && args[1] == subUDPListeners {
			if len(args) < 3 {
				return cmdAppsUDP("", nil)
			}
			return cmdAppsUDP(args[2], args[3:])
		}
		// `gregale apps streaming-cap <slug>` — ADR-102 D6 operator
		// entry point. Same shape as the routes arm above: 3-token
		// form (`apps streaming-cap <slug>`), placed BEFORE the
		// `-q`/`--quiet` delete fall-through so a slug-shaped token
		// never hits the delete path. Mirrors the routes CodeQL
		// off-by-one guard (`len(args) < 3` falls through).
		if len(args) > 1 && args[1] == subStreamingCap {
			if len(args) < 3 {
				return cmdAppsStreamingCap("", nil)
			}
			return cmdAppsStreamingCap(args[2], args[3:])
		}
		// `gregale apps rm <slug>` / `apps delete <slug>` name the delete
		// path as a subcommand; flags after the slug keep their meaning.
		if len(args) > 1 && (args[1] == "rm" || args[1] == "delete") {
			return cmdAppsRm(args[2:])
		}
		// `gregale apps -q <slug>` is the delete path.
		if len(args) > 1 && (strings.SplitN(args[1], "=", 2)[0] == "-q" || strings.SplitN(args[1], "=", 2)[0] == "--quiet" || strings.SplitN(args[1], "=", 2)[0] == "--yes" || strings.SplitN(args[1], "=", 2)[0] == "--dry-run") {
			// Preserve the quiet flag for cmdAppsRm. Dropping it here
			// made the documented `gregale apps -q <slug>` command
			// unexpectedly enter the typed-confirmation path.
			return cmdAppsRm(args[1:])
		}
		if len(args) > 1 {
			// `app list --limit 0` printed only the usage line, never that
			// list takes no flags (prod hunt r76).
			if strings.HasPrefix(args[1], "-") {
				printCommandValidation(os.Stderr, "app list does not take %s: it lists every app on one page. Use --json and filter, or `gregale app SLUG` for one app.\n", strings.SplitN(args[1], "=", 2)[0])
			}
			PrintUsage(os.Stderr, "usage: gregale app list [ls|list|rm <slug>|restore <slug>|routes <slug>|tcp <slug>|udp <slug>|streaming-cap <slug>|-q|--quiet|--yes <slug>]", "apps")
			return 1
		}
		return cmdApps(nil)
	case dispatchDeployments:
		// `gregale deployments [--app SLUG] [--limit N|--before C|--all]` — list.
		// Place before appSlugFallback so the singular never shadows it.
		return cmdDeployments(args[1:])
	case dispatchDeployment:
		// `gregale deployment <id>` — get one. Must come before appSlugFallback
		// so the singular is never misread as an app slug.
		return cmdDeployment(args[1:])
	case "pipeline":
		return cmdPipeline(args[1:])
	case "data-api":
		return cmdDataAPI(args[1:])
	case "secret-group":
		return cmdSecretGroup(args[1:])
	case "auth":
		if !applicationAuthForAccount() {
			return unknownCommand(args[0])
		}
		return cmdAuth(args[1:])
	case dispatchPostgres:
		return cmdPostgres(args[1:])
	case "redis":
		return cmdRedis(args[1:])
	case "email":
		return cmdEmail(args[1:])
	case "realtime":
		return cmdRealtime(args[1:])
	case dispatchDeploys:
		// ADR-117 companion read surface (post-stream stage
		// summary). Routes to cmdDeploys in deploys_show.go,
		// which dispatches `deploys show <id>` to the new
		// GET /v1/deployments/{id}/stages endpoint. Distinct
		// from the singular `deployment` (flag-shaped drill-downs)
		// and plural `deployments` (paginated list) on purpose:
		// the noun-form `deploys` is the read-only cluster verb
		// for future siblings (timeline, events, artifacts).
		return cmdDeploys(args[1:])
	case dispatchBuild:
		// `gregale build provenance <id>` — ADR-038 / Tier 3 / issue
		// #197 B3.10-read half. The parent dispatch is in
		// commands_builds.go::cmdBuild; future build-surface
		// subcommands (`logs`, `sbom`) land there without
		// touching this switch.
		return cmdBuild(args[1:])
	case dispatchInspect:
		// Issue #952 — `gregale inspect <slug> --upstreams`
		// (ADR-098 §9.A cluster follow-up). Read-only operator
		// surface for diagnosing why schedd places a given app
		// where it does. The verb-level dispatcher lives in
		// commands_inspect.go; future leaves (--env, --crons)
		// add their own flag to cmdInspect and a sibling
		// commands_inspect_<noun>.go file.
		return cmdInspect(args[1:])
	case appSlugFallback:
		// Routes to cmdAppDispatch which knows the new scale/rename
		// subcommand form and falls back to the legacy flag-form
		// (commands2.go::cmdApp) for backwards compat.
		return cmdAppDispatch(args[1:])
	case "ps":
		return cmdPS(args[1:])
	case statusLiteral:
		return cmdStatus(args[1:])
	case "env":
		return cmdEnv(args[1:])
	case "freeze":
		return cmdFreeze(args[1:])
	case "verify":
		return cmdVerify(args[1:])
	case "release-automation":
		return cmdReleaseAutomation(args[1:])
	case "release-follow":
		return cmdGitHubPushFollow(args[1:])
	case "release-open":
		return cmdReleaseOpen(args[1:])
	case "release-stop":
		return cmdReleaseStop(args[1:])
	case "release-rebuild":
		return cmdDeploymentRebuild(args[1:])
	case "release-checks":
		return cmdDeploymentCheckPolicy(args[1:])
	case "release-gates":
		return cmdReleaseGates(args[1:])
	case "approvals":
		return cmdApprovals(args[1:])
	case "scheduled-releases":
		return cmdScheduledReleases(args[1:])
	case "plan":
		return cmdPlan(args[1:])
	case "dashboard":
		return cmdDashboard(args[1:])
	case "rollback":
		return cmdRollback(args[1:])
	case "rollouts":
		// SAFE-RELEASES-R (issue #976 / ADR-122) — operator
		// manual-recovery escape hatch. See
		// cmd/gregale/commands_rollouts.go.
		return cmdRollouts(args[1:])
	case "park":
		return cmdPark(args[1:])
	case "wake":
		if isAppProjectCommand(args) {
			return cmdAppProject(args)
		}
		return cmdWake(args[1:])
	case "wake-ahead":
		return cmdWakeAhead(args[1:])
	case "test":
		return cmdTest(args[1:])
	case "chaos":
		return cmdChaos(args[1:])
	case "traffic":
		return cmdTraffic(args[1:])
	case "mirror":
		return cmdMirror(args[1:])
	case "log-drains":
		return cmdLogDrains(args[1:])
	case "cache":
		return cmdCache(args[1:])
	case dispatchUploadCache:
		return cmdUploadCache(args[1:])
	case "domains":
		return cmdDomains(args[1:])
	case "deploy-tokens":
		return cmdDeployTokens(args[1:])
	case "sandbox-templates":
		return cmdSandboxTemplates(args[1:])
	case "sandbox-jobs":
		return cmdSandboxJobs(args[1:])
	case "sandbox-sessions":
		return cmdSandboxSessions(args[1:])
	case "agent-contexts":
		return cmdAgentContexts(args[1:])
	case "sandbox-checkpoints":
		return cmdSandboxCheckpoints(args[1:])
	case "sandbox-volumes":
		return cmdSandboxVolumes(args[1:])
	case "sandbox-tools":
		return cmdSandboxTools(args[1:])
	case "sandbox-browser":
		return cmdSandboxBrowser(args[1:])
	case "sandbox-preview-domains":
		return cmdSandboxPreviewDomains(args[1:])
	case "sandbox-connector":
		return cmdSandboxConnector(args[1:])
	case "sandbox-preview-policy":
		return cmdSandboxPreviewPolicy(args[1:])
	case "sandbox-telemetry":
		return cmdSandboxTelemetry(args[1:])
	case "sandbox-network-policy":
		return cmdSandboxNetworkPolicy(args[1:])
	case "sandbox-egress-policy":
		return cmdSandboxEgressPolicy(args[1:])
	case "sandbox-egress-addresses":
		return cmdSandboxEgressAddresses(args[1:])
	case "sandbox-dev":
		return cmdSandboxDev(args[1:])
	case "sandbox-handoff":
		return cmdSandboxHandoff(args[1:])
	case "sandbox-sdk":
		return cmdSandboxSDK(args[1:])
	case "sandbox-desktop":
		return cmdSandboxDesktop(args[1:])
	case "agents":
		// Hosted agent runs' approvals (ADR-20261027090016 amendment 2).
		return cmdAgents(args[1:])
	case "web-agents":
		// Agents for websites and apps (ADR-20261223163000).
		return cmdWebAgents(args[1:])
	case "sites":
		return cmdSites(args[1:])
	case "tenant-surfaces":
		return cmdTenantSurfaces(args[1:])
	case "insights":
		return cmdInsights(args[1:])
	case "flags":
		return cmdFlags(args[1:])
	case "product":
		return cmdProduct(args[1:])
	case "platform-tenants":
		return cmdPlatformTenants(args[1:])
	case "consumers":
		return cmdConsumers(args[1:])
	case "edge-rules":
		// PR 2 of Edge Rules rollout: customer CLI wrapper around the
		// /v1/apps/{slug}/edge-rules CRUD surface (PR 1 #799). Sub-
		// commands live in commands_edge_rules.go; the dispatcher
		// itself is cmdEdgeRules. --json round-trips through the
		// pkg/api SDK methods (ListEdgeRules / CreateEdgeRule / etc.).
		return cmdEdgeRules(args[1:])
	case "edge-rule-lists":
		// ADR-963 reusable lists referenced from edge-rule match conditions.
		return cmdEdgeRuleLists(args[1:])
	case "openapi":
		// Issue #976 / ADR-122 / SAFE-RELEASES-D: pre-publish
		// schema-drift gate. Single subcommand `diff`
		// (commands_openapi.go) compares two openapi.yaml files
		// using the same pkg/openapidiff.Compare the apid
		// deploy-diff engine uses — exits non-zero on BREAKING
		// rows so CI can pin a contract across a service bump.
		return cmdOpenapi(args[1:])
	case "routes":
		return cmdRoutes(args[1:])
	case "cors":
		// CORS improvements D5: thin shim over the typed SDK
		// helper CreateCORSEdgeRule. Sub-commands live in
		// commands_cors.go; the dispatcher is cmdCors. Not a
		// parallel wire surface - customers who need the full
		// edge-rule power (priority, enable/disable, multi-host)
		// still go through `gregale edge-rules create --kind cors`.
		return cmdCors(args[1:])
	case "crons":
		return cmdCrons(args[1:])
	case "triggers":
		return cmdTriggers(args[1:])
	case "workers":
		return cmdWorkers(args[1:])
	case "delayed-task":
		// Tier D: scheduled-at deferred invocations (issue #557 /
		// ADR-072 sibling). Mirrors crons for dispatcher shape
		// (add|get|cancel); cmdDelayedTask lives in
		// commands_delayed_task.go.
		return cmdDelayedTask(args[1:])
	case "registry":
		// Tier D: per-app private container registry credentials
		// (issue #461 / ADR-062). Mirrors alerts for the
		// list|set|rm dispatcher shape; cmdRegistry lives in
		// commands_registry.go.
		return cmdRegistry(args[1:])
	case "ai":
		// ADR-988/989/990/991 — AI gateway settings, prices, usage and routes.
		return cmdAI(args[1:])
	case "webhooks":
		// Issue #476 / ADR-076 — outbound webhook subscriptions
		// and delivery ledger. Mirrors the crons surface (list /
		// add / update / rm + deliveries / retry). Routes through
		// authedClient() the same way crons does; the dispatcher
		// itself lives in schedd (pkg/webhook/dispatcher.go).
		return cmdWebhooks(args[1:])
	case "keys":
		return cmdKeys(args[1:])
	case dispatchTrustedPublishers:
		// Issue #472 / ADR-054 — operator CLI for the per-app
		// cosign trusted-publisher list. Admin API key required;
		// every leaf calls authedClient() and hits apid. The
		// operator-only surfaces (sign-keys, node-key, pki,
		// host-age, manifest, release, backup) moved to
		// `gregalectl` in PR-6.5, and admin credit/refund/abuse-hold,
		// github-webhook-secret and the Postgres accounting verbs
		// followed (commands_moved_operator.go). This one stays: its
		// routes check the customer's own account-admin scope.
		return cmdTrustedPublishers(args[1:])
	case "secrets":
		return cmdSecrets(args[1:])
	case "account":
		return cmdAccount(args[1:])
	case "channels":
		// ADR-749: Slack, PagerDuty and email alert destinations.
		return cmdChannels(args[1:])
	case "market":
		// ADR-20261224104108: the service marketplace.
		return cmdMarket(args[1:])
	case "dashboards":
		// ADR-20261022173833: saved custom dashboards.
		return cmdDashboards(args[1:])
	case "incidents":
		// ADR-20261022193512: the unified incident list.
		return cmdIncidents(args[1:])
	case "slos":
		// ADR-747: customer-defined SLO definitions (distinct from `slo`).
		return cmdSLOs(args[1:])
	case "synthetics":
		// ADR-748: scheduled HTTP checks against the app.
		return cmdSynthetics(args[1:])
	case "alerts":
		// Tier C: per-app alert rules (list|add|info|update|rm|
		// rotate-secret). Mirrors `webhooks` for dispatcher shape;
		// MFA-required writes, server-validated closed-set enums.
		return cmdAlerts(args[1:])
	case "usage":
		// cmdUsage dispatches: bare `gregale usage` → per-app rows;
		// `gregale usage daily [--day X]` → per-day breakdown;
		// `gregale usage storage [--day X]` → per-app storage bytes;
		// `gregale usage summary [--month X]` → account roll-up.
		// Unknown positionals are rejected by the dispatcher.
		return cmdUsage(args[1:])
	case "wake-timeline":
		// Tier D: per-wake event stream (issue #517 PR-C / ADR-064).
		// Mirrors cmdAuditEventsGet for the positional shape;
		// cmdWakeTimeline lives in commands_wake_timeline.go.
		return cmdWakeTimeline(args[1:])
	case "invoke":
		// Tier C: functional smoke test. POST /v1/apps/{slug}/invoke
		// (sync drain through the gateway) or /invoke/async (returns
		// the status_url). Same handler the dashboard's "Test" button
		// uses; auth + MFA + deploy:write scope.
		return cmdInvoke(args[1:])
	case "run":
		// ADR-171: execute untrusted source in a fresh, networkless
		// disposable microVM and tear it down after the terminal result.
		// ADR-1161: --image runs one command from an OCI image instead.
		if runImageRequested(args[1:]) {
			return cmdRunImage(args[1:])
		}
		return cmdRun(args[1:])
	case "runs":
		// ADR-171 lifecycle reads/cancellation for disposable runs.
		return cmdRuns(args[1:])
	case "invocations":
		// Tier C: per-account invocation ledger (issue #394 follow-up).
		// Mirrors `audit-events` for dispatcher shape.
		return cmdInvocations(args[1:])
	case "entities":
		return cmdEntities(args[1:])
	case "customer-operations":
		return cmdCustomerOperations(args[1:])
	case "operations":
		// Durable exclusive operations: reconcile coordination policies and
		// trigger bindings, submit work, inspect ownership, or cancel it.
		return cmdOperations(args[1:])
	case "invoices":
		return cmdInvoices(args[1:])
	case "jobs":
		// Issue #1184 Workstream A: run-to-completion jobs
		// (list|add|info|update|rm|run|runs|cancel|tasks|logs).
		// Mirrors `crons` for dispatcher shape. Implementation
		// lives in commands_jobs.go (cmdJobs).
		return cmdJobs(args[1:])
	case "workflows":
		// ADR-081: durable execution workflows (list|run|status|steps|resume|resumes|cancel|events).
		return cmdWorkflows(args[1:])
	case "stored-workflows":
		// Manage stored workflow definitions: validate, save a draft, publish.
		return cmdStoredWorkflows(args[1:])
	case "commit":
		return cmdCommit(args[1:])
	case "postgres-changes":
		// Capture Postgres row changes into an app queue (ADR-20261112140000).
		return cmdPostgresChanges(args[1:])
	case "data-repair":
		return cmdDataRepair(args[1:])
	case "events":
		// EPIC #1278: publish a tenant-scoped CloudEvents envelope into
		// the internal matcher and async fan-out path.
		return cmdEvents(args[1:])
	case "send":
		return cmdSend(args[1:])
	case "deliver":
		return cmdDeliver(args[1:])
	case "issues":
		return cmdIssues(args[1:])
	case "debug":
		// ADR-127: production debugger (request evidence, regression
		// watch, deployment compare, safe replay, and incident bundles).
		// Mirrors `invocations` for dispatcher shape.
		return cmdDebug(args[1:])
	case "trace":
		// Account-scoped W3C trace lookup composed from redacted debugger
		// evidence for each app.
		return cmdTrace(args[1:])
	case "billing":
		// Issue #253: dashboard's "Open Stripe billing portal"
		// button has a CLI twin. Subcommands live in
		// commands_billing.go.
		return cmdBilling(args[1:])
	case "logs":
		return cmdLogs(args[1:])
	case "tail":
		return cmdTail(args[1:])
	case "audit-events":
		// Wave 0 PR-C / ADR-047: customer/operator CLI for the
		// /v1/audit-events surface. Default scope = caller's own
		// account; --kind-prefix filters (stateless.advisory is
		// the Wave 0 use case); --include-anonymous surfaces the
		// rare subject=NULL defensive rows. Singular `get <id>`
		// closes the Tier B audit gap (operator post-mortem).
		return cmdAuditEvents(args[1:])
	case "metrics":
		// Move 1 PR-A: CLI twin for GET /v1/apps/{slug}/metrics.
		// Same data shape the dashboard panel renders, in the
		// terminal where the rest of the debugging happens.
		// Tier C: --account flips to GET /v1/account/metrics
		// (account-wide aggregate).
		return cmdMetrics(args[1:])
	case "route-resources":
		// Which routes an app's memory and CPU peaks come from
		// (ADR-20261121170000).
		return cmdRouteResources(args[1:])
	case "analytics":
		// Customer-facing historical request analytics with bounded
		// route/country/referrer/client/status groupings.
		return cmdAnalytics(args[1:])
	case "throttle-suggestions":
		// Phase 4 D2: CLI twin for GET /v1/apps/{slug}/throttle-suggestions.
		// Mirrors the read-only recommender + dry-run preview.
		// --dry-run + --candidate-rps + --candidate-burst is the
		// guard-rail for the customer's own probe value (not
		// auto-apply). See ADR-104 amendment 5.
		return cmdThrottleSuggestions(args[1:])
	case "slo":
		// Move 2 PR-A: CLI twin for GET /v1/apps/{slug}/slo
		// (issue #696 / ADR-082). Closed-set windowed SLO
		// panel (1h | 24h | 7d) — distinct from `metrics` which
		// is the 5m dashboard panel.
		return cmdSLO(args[1:])
	case "queue":
		// Tier C extension: tail + send|receive|state|peek|
		// dead-letter|ack. Dispatcher lives in commands5.go.
		return cmdQueueDispatch(args[1:])
	case "dlq":
		// Issue #1278: unified app-scoped dead-letter operator surface.
		return cmdDLQ(args[1:])
	case "mfa":
		// IAM-2 / issue #186: MFA enrollment + step-up + recovery.
		// Routes through authedClient(); the dispatcher itself lives
		// in commands_mfa.go.
		return cmdMfa(args[1:])
	case "orgs":
		// IAM-6 / ADR-061 / issue #190: org CRUD + members +
		// invitations + ownership transfer. Sub-dispatchers live in
		// commands_orgs.go (`orgs members ...`, `orgs invitations ...`).
		return cmdOrgs(args[1:])
	case "invitations":
		// Standalone invitation entry points (no slug context).
		// `invitations peek <token>` is unauth-friendly (the server
		// validates the token itself); `invitations accept <token>`
		// requires an authenticated session + 5-min step-up.
		return cmdInvitations(args[1:])
	case "overage-cap":
		// Tier B audit gap: per-account overage cap ($0.05/GB-h
		// above the plan's included GB-h). schedd refuses new wakes
		// once the cap is hit.
		return cmdOverageCap(args[1:])
	case "mail":
		// Issue #246 acceptance item 6: operator dry-run for the
		// outbound mail pipeline. `gregale mail dry-run` renders
		// every production template against a fixture account
		// + day and prints the wire payload as JSON so an
		// operator can eyeball subject/body/headers before
		// flipping the box to FAAS_MAIL_TRANSPORT=resend.
		return cmdMail(args[1:])
	default:
		return unknownCommand(args[0])
	}
}

// unavailableCommand answers a command whose capability the account lacks.
// name is what the user typed. A generally
// available or beta capability is in the public docs, so "unknown command"
// only sent a new user looking for a typo; it is named instead. Preview and
// internal capabilities stay unknown commands.
func unavailableCommand(name, capabilityID string) int {
	capability, ok := publicCapability(capabilityID)
	if !ok {
		return unknownCommand(name)
	}
	message := fmt.Sprintf("gregale %s is part of %s, which is not available on this account", name, capability.Name)
	if len(capability.Plans) > 0 {
		message += fmt.Sprintf(" (%s; plans: %s)", capability.Maturity, strings.Join(capability.Plans, ", "))
	}
	message += ". See what your account has: gregale feature list"
	return printErr("Command not available", commandDiagnosticError(message, cliUnknownCommand, strings.Fields(name)))
}

// unavailableHelp answers a help request for a hidden tree topic, as running
// args would be answered.
func unavailableHelp(name string, args []string) int {
	if old, ok := cliTreeOldPath(name); ok { // `gregale help` leaves the typed path as it is
		args = strings.Fields(old)
	} else if args[0] == "help" {
		args = args[1:]
	}
	if _, capability, hidden := hiddenCommandCapability(args, true); hidden {
		return unavailableCommand(name, capability)
	}
	return unknownCommand(name)
}

func unknownCommand(name string) int {
	if suggestion, ok := rootCommandSuggestion(name); ok {
		return printErr("Unknown command", commandDiagnosticError(fmt.Sprintf("gregale: unknown command %q; did you mean 'gregale %s'?", name, suggestion), cliUnknownCommand, strings.Fields(name)))
	}
	return printErr("Unknown command", commandDiagnosticError(fmt.Sprintf("gregale: unknown command %q; run 'gregale help' for usage", name), cliUnknownCommand, strings.Fields(name)))
}

// printManifestHelp resolves verb paths without invoking a command parser or
// making a network request. For --help, unrelated flags and positionals are
// ignored so `deploy --plan --help` still shows deploy help.
func printManifestHelp(w io.Writer, command cliCommand, args []string) bool {
	var selected []cliSub
	positionalCount := 0
	showAll, afterHelp := false, false
	nestedPositionalCounts := map[int]int{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--help" || arg == "-h" {
			afterHelp = true
			continue
		}
		if arg == "--" {
			break
		}
		if arg == "--all" {
			showAll = true
			continue
		}
		if strings.HasPrefix(arg, "-") {
			if !strings.Contains(arg, "=") {
				flag := manifestFlag(command, selected, strings.TrimLeft(arg, "-"))
				if flag != nil && !flag.Bool && (flag.Value != "" || flag.Req || len(flag.ClosedSet) > 0) && i+1 < len(args) {
					i++
				}
			}
			continue
		}
		if afterHelp {
			continue
		}
		var choices []cliSub
		if len(selected) == 0 {
			choices = command.Subcommands
		} else {
			choices = selected[len(selected)-1].Subcommands
		}
		// Slug-first command families reserve their first positional before
		// considering verbs. A slug such as "network" is valid data, even
		// when it happens to match one of the command's verbs.
		if command.SubcommandsAfterPositionals && len(selected) == 0 && positionalCount < len(command.Positionals) {
			positionalCount++
			continue
		}
		if len(selected) > 0 {
			depth := len(selected) - 1
			parent := selected[depth]
			if parent.SubcommandsAfterPositionals && nestedPositionalCounts[depth] < len(parent.Positionals) {
				nestedPositionalCounts[depth]++
				continue
			}
		}
		if sub, ok := findCliSubcommand(choices, arg); ok {
			selected = append(selected, sub)
			nestedPositionalCounts[len(selected)-1] = 0
		} else if len(choices) > 0 {
			return false
		}
	}
	switch len(selected) {
	case 0:
		printLocalCommandHelpDetail(w, command, showAll)
	case 1:
		helpPath := command.Name + " " + selected[0].Name
		if helpPath == "rollouts recover" {
			PrintUsage(w, rolloutsRecoverUsage, command.DocSlug)
			return true
		}
		if helpPath == "rollouts status" {
			PrintUsage(w, rolloutsStatusUsage, command.DocSlug)
			return true
		}
		if helpPath == "deploys retry" {
			PrintUsage(w, deploysRetryUsage, command.DocSlug)
			return true
		}
		printLocalSubcommandHelp(w, command, selected[0])
	case 2:
		printLocalLeafHelp(w, command, selected[0], selected[1])
	default:
		names := make([]string, len(selected))
		for i, sub := range selected {
			names[i] = sub.Name
		}
		printLocalPathHelp(w, command, selected[len(selected)-1], names)
	}
	return true
}

// printManifestHelpAs prints manifest help in the tree path the user typed
// when run() rewrote it to today's command (ADR-20261026145832 step 5).
func printManifestHelpAs(typed, args []string, command cliCommand, rest []string) bool {
	from, to, renamed := cliTreeHelpRename(typed, args)
	if !renamed {
		return printManifestHelp(osStdout, command, rest)
	}
	var help bytes.Buffer
	if !printManifestHelp(&help, command, rest) {
		return false
	}
	_, _ = io.WriteString(osStdout, renameHelpPath(help.String(), from, to))
	return true
}

func manifestFlag(command cliCommand, selected []cliSub, name string) *cliFlag {
	flags := command.Flags
	if len(selected) > 0 {
		flags = selected[len(selected)-1].Flags
	}
	for i := range flags {
		if flags[i].Name == name {
			return &flags[i]
		}
	}
	return nil
}

func printLocalCommandHelp(w io.Writer, command cliCommand) {
	printLocalCommandHelpDetail(w, command, false)
}

func printLocalCommandHelpDetail(w io.Writer, command cliCommand, showAll bool) {
	// Release-management commands use verb-first syntax with the slug on
	// the leaf. The generic manifest renderer cannot express that shape
	// (it would print `rollouts <slug> <command>`), so keep these two
	// public help paths aligned with their actual dispatchers.
	switch command.Name {
	case "rollback":
		_, _ = fmt.Fprintf(w, "%s\n\nUsage:\n  %s\n", command.Short, strings.TrimPrefix(rollbackUsage, "usage: "))
		_, _ = fmt.Fprintf(w, "  %s\n", strings.TrimPrefix(rollbackCheckUsage, "usage: "))
		_, _ = fmt.Fprintln(w, "  gregale release rollback target list [<slug>|--app <slug>] [--json]")
		_, _ = fmt.Fprintln(w, "  gregale rollback protect [<slug>|--app <slug>] --to <deployment_id|vN> [--ttl 168h] [--json]")
		_, _ = fmt.Fprintf(w, "  %s\n", strings.TrimPrefix(rollbackStatusUsage, "usage: "))
		_, _ = fmt.Fprintln(w, "  gregale rollback cancel <slug> --operation UUID [--json]")
		_, _ = fmt.Fprintln(w, "  gregale rollback undo <slug> --operation UUID [--dry-run] [--cutover-within DURATION] [--verify [--verify-before-cutover]] [--wait] [--json]")
		_, _ = fmt.Fprintln(w, "  gregale rollback diagnose <slug> (<switch-id> | --operation UUID) [--json]")
		_, _ = fmt.Fprintln(w, "  gregale rollback verify <slug> (<switch-id> | --operation UUID) [--timeout 12m] [--poll-interval 2s] [--json]")
		_, _ = fmt.Fprintf(w, "  %s\n", strings.TrimPrefix(rollbackSwitchUsage, "usage: "))
		if len(command.Examples) > 0 {
			_, _ = fmt.Fprintln(w, "\nExamples:")
			printCLIExamples(w, command.Examples)
		}
		_, _ = fmt.Fprintf(w, "\nDocs: %s\n", docsURLForTopic(command.DocSlug))
		return
	case "rollouts":
		PrintUsage(w, rolloutsUsage, command.DocSlug)
		return
	}
	compact := command.CompactHelp && !showAll
	usage := "gregale " + command.Name
	if len(command.Subcommands) > 0 && !command.SubcommandsAfterPositionals && command.Name != "logs" {
		choice := " <" + command.subcommandChoice() + ">"
		if len(command.Flags) > 0 {
			// A command with flags of its own also runs without a child:
			// `release list [alias] [flags]` (Hunt 33 H33-4).
			choice = " [" + command.subcommandChoice() + "]"
		}
		// Compact help stays within 80 columns; its Commands section lists
		// the choices when they no longer fit on the usage line. Full help
		// lists them too, so it takes the bad-invocation synopsis limit:
		// `events --help` put ~120 verbs on one line (Hunt 14 H14-48).
		limit := usageSynopsisLimit
		if command.CompactHelp {
			limit = 80
		}
		if len("  "+usage+choice+" [flags]") > limit {
			choice = " [command]"
		}
		usage += choice
	}
	for _, positional := range command.Positionals {
		usage += " " + positional
	}
	if len(command.Subcommands) > 0 && command.SubcommandsAfterPositionals {
		if command.CompactHelp {
			usage += " [command]"
		} else {
			usage += " <" + command.subcommandChoice() + ">"
		}
	}
	if len(command.Flags) > 0 {
		usage += " [flags]"
	}
	_, _ = fmt.Fprintf(w, "%s\n\nUsage:\n  %s\n", command.Short, usage)
	printLocalHelpSubcommands(w, command.Subcommands, compact)
	printLocalHelpFlags(w, command.Flags, compact)
	if len(command.Examples) > 0 {
		_, _ = fmt.Fprintln(w, "\nExamples:")
		printCLIExamples(w, command.Examples)
	}
	printHelpNotes(w, command.HelpNotes)
	printHelpSeeAlso(w, command.Name)
	if command.CompactHelp {
		_, _ = fmt.Fprintln(w)
		if !showAll {
			_, _ = fmt.Fprintf(w, "All options: gregale %s --help --all\n", command.Name)
		}
		if len(command.Subcommands) > 0 {
			_, _ = fmt.Fprintf(w, "Command help: %s <command> --help\n", localHelpCommandPath(command))
		}
	} else {
		_, _ = fmt.Fprintln(w)
	}
	_, _ = fmt.Fprintf(w, "Docs: %s\n", docsURLForTopic(command.DocSlug))
}

// printLocalHelpSubcommands lists a command's verbs. Compact help shows only
// Common verbs and omits the section when none are marked.
func printLocalHelpSubcommands(w io.Writer, subcommands []cliSub, compact bool) {
	heading := "Commands:"
	if compact {
		heading = "Common commands:"
	}
	printed := false
	for _, sub := range subcommands {
		if compact && !sub.Common {
			continue
		}
		if !printed {
			_, _ = fmt.Fprintln(w, "\n"+heading)
			printed = true
		}
		printHelpEntry(w, sub.Name, sub.Short)
	}
}

// printHelpSeeAlso points at commands whose names are easy to confuse with
// this one (cliRelatedCommands); `help --all` lists their summaries together.
func printHelpSeeAlso(w io.Writer, name string) {
	related := cliSeeAlso(name, customerAudience(discoverableCliCommands()))
	if len(related) == 0 {
		return
	}
	names := make([]string, 0, len(related))
	for _, command := range related {
		names = append(names, "gregale "+command.Name)
	}
	_, _ = fmt.Fprintln(w)
	printHelpText(w, "", "See also: "+strings.Join(names, ", "))
}

func printLocalSubcommandHelp(w io.Writer, command cliCommand, sub cliSub) {
	printLocalPathHelp(w, command, sub, []string{sub.Name})
}

func printLocalPathHelp(w io.Writer, command cliCommand, sub cliSub, names []string) {
	usage := localHelpSubcommandPath(command, names)
	if len(sub.Subcommands) > 0 {
		usage += " " + sub.subcommandSynopsis()
	}
	if sub.SubcommandsAfterPositionals {
		usage = localHelpArguments(usage, nil, sub.Flags, false)
	} else {
		usage = localHelpArguments(usage, sub.Positionals, sub.Flags, sub.FlagsAfterPositionals)
	}
	_, _ = fmt.Fprintf(w, "%s\n\nUsage:\n  %s\n", sub.Short, usage)
	if len(sub.Subcommands) > 0 {
		_, _ = fmt.Fprintln(w, "\nCommands:")
		for _, child := range sub.Subcommands {
			_, _ = fmt.Fprintf(w, "  %-18s %s\n", child.Name, child.Short)
		}
	}
	printLocalHelpFlags(w, sub.Flags, false)
	if len(sub.Examples) > 0 {
		_, _ = fmt.Fprintln(w, "\nExamples:")
		printCLIExamples(w, sub.Examples)
	}
	printHelpNotes(w, sub.Notes)
	if takesAppArgument(sub.Flags, sub.Positionals, sub.Subcommands, "app") {
		_, _ = fmt.Fprintf(w, "\nThe app can also be the first argument: %s my-api\n", localHelpSubcommandPath(command, names))
	}
	_, _ = fmt.Fprintf(w, "\nDocs: %s\n", docsURLForTopic(command.DocSlug))
}

func printLocalLeafHelp(w io.Writer, command cliCommand, parent, leaf cliSub) {
	printLocalPathHelp(w, command, leaf, []string{parent.Name, leaf.Name})
}

func localHelpCommandPath(command cliCommand) string {
	path := "gregale " + command.Name
	if command.SubcommandsAfterPositionals {
		for _, positional := range command.Positionals {
			path += " " + positional
		}
	}
	return path
}

func localHelpSubcommandPath(command cliCommand, names []string) string {
	path := localHelpCommandPath(command)
	choices := command.Subcommands
	for _, name := range names {
		sub, ok := findCliSubcommand(choices, name)
		path += " " + name
		if !ok {
			choices = nil
			continue
		}
		if sub.SubcommandsAfterPositionals {
			for _, positional := range sub.Positionals {
				path += " " + positional
			}
		}
		choices = sub.Subcommands
	}
	return path
}

func localHelpArguments(path string, positionals []string, flags []cliFlag, flagsAfterPositionals bool) string {
	hasOptional := false
	appendRequiredFlags := func() {
		for _, flag := range flags {
			if flag.Req {
				path += " " + mdFlagSyntax(flag)
			} else {
				hasOptional = true
			}
		}
	}
	if !flagsAfterPositionals {
		appendRequiredFlags()
	}
	var commandArgs []string
	if end := slices.Index(positionals, "--"); end >= 0 {
		positionals, commandArgs = positionals[:end], positionals[end:]
	}
	for _, positional := range positionals {
		path += " " + positional
	}
	if flagsAfterPositionals {
		appendRequiredFlags()
	}
	if hasOptional {
		path += " [flags]"
	}
	if len(commandArgs) > 0 {
		path += " " + strings.Join(commandArgs, " ")
	}
	return path
}

func printLocalHelpFlag(w io.Writer, flag cliFlag) {
	description := flag.Short
	if flag.Req {
		description += " (required)"
	}
	// Many descriptions already end in "(repeatable)"; saying it twice read
	// "OIDC audience (repeatable) (repeatable)".
	if flag.Repeatable && !strings.Contains(description, "(repeatable") {
		description += " (repeatable)"
	}
	label := mdFlagLabel(flag)
	printHelpEntry(w, label, description)
	if len(flag.ClosedSet) > 0 && !strings.Contains(label, strings.Join(flag.ClosedSet, "|")) {
		printHelpText(w, "      ", "Values: "+strings.Join(flag.ClosedSet, ", "))
	}
}

func printCLIExamples(w io.Writer, examples []string) {
	for _, example := range examples {
		_, _ = fmt.Fprintf(w, "  %s\n", example)
	}
}

// findCliSubcommand resolves a verb by name, then by alias, so help for an
// accepted spelling such as `orgs list` finds the `ls` entry.
func findCliSubcommand(subcommands []cliSub, name string) (cliSub, bool) {
	for _, sub := range subcommands {
		if sub.Name == name {
			return sub, true
		}
	}
	for _, sub := range subcommands {
		if slices.Contains(sub.Aliases, name) {
			return sub, true
		}
	}
	return cliSub{}, false
}

// bareGroupListsCommands names the groups whose bare invocation prints their
// command list (on stderr, exit 1) instead of one subcommand's usage.
var bareGroupListsCommands = map[string]bool{"bucket": true, "mcp": true}
