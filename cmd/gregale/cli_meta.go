// commands/cli_meta.go — Tier A8 / ADR-083.
//
// Hand-curated manifest of every top-level gregale command, used as the
// single source of truth for `gregale completion {bash|zsh|fish|powershell}`
// and `gregale man [command]`. Mirrors the dispatch switch in main.go
// (cmd/gregale/main.go::run); the manifest-drift test (see
// commands_completion_test.go::TestCompletion_ManifestDrift) walks
// main.go and asserts every `case "<name>":` arm has a matching
// cliCommand entry, and vice versa.
//
// New commands add a 4-line entry here at the same time as the
// `case "<name>":` in main.go. The code-review gate is the same one
// that fires when a new command ships without a usage block — both
// additions are required, in the same PR.
//
// Adding a closed-set enum? Add it to cliFlag.ClosedSet (a runtime
// companion string slice) and the per-shell completion backend
// picks it up automatically. Adding a new positional? Add the
// placeholder to cliCommand.Positionals and the man-page renderer
// interpolates it into the SYNOPSIS section.
//
// Field naming tracks the conventional "what the user typed"
// shape — Short is the one-line summary that surfaces in
// `gregale help` and `gregale completion <shell>`; DocSlug is
// consolidated CLI docs page; Subcommands lists the
// verbs the dispatcher recognises (the dispatcher in each
// commands_*.go file is the source of truth for verb spellings —
// the manifest mirrors them).

package main

import (
	"context"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/appmetrics"
)

// cliAudience controls how a command is presented in the customer binary.
// The complete manifest remains authoritative for dispatch, man pages, and
// compatibility checks; audience only affects the default discovery surface.
// Internal hosting additionally requires opt-in on all discovery surfaces.
type cliAudience uint8

const (
	cliAudienceCustomer cliAudience = iota
	cliAudienceOperator
	cliAudienceCompatibility
)

const resourceProfileHelpNote = "RAM/CPU: use --size SIZE (--profile SIZE after the command is deprecated). Connection: use --profile NAME before the command."

// cliCommand is one top-level gregale command.
type cliCommand struct {
	// Name is the literal the user types: "apps", "delayed-task", etc.
	Name string
	// DocSlug is the stable manifest topic passed to PrintUsage. The
	// public web app resolves command topics on its consolidated CLI page.
	DocSlug string
	// Short is the one-line summary shown in `gregale help` and the
	// per-shell completion script's description list. Should fit on
	// one terminal line (~80 chars).
	Short string
	// Examples are runnable command lines shown by local help, man pages,
	// and the generated Markdown reference for common customer tasks.
	Examples []string
	// CompactHelp shows only Common flags and subcommands by default.
	// --help --all, completion, and references retain the complete manifest.
	CompactHelp bool
	// HelpNotes explain defaults and argument placement across help and references.
	HelpNotes []string
	// Subcommands enumerates the verb set the dispatcher recognises.
	// Empty for commands with no verb set (e.g. `whoami`, `version`).
	Subcommands []cliSub
	// SubcommandsAfterPositionals marks command families whose syntax puts
	// the leading positional before the verb (for example, `app <slug>
	// scale`). Most commands use the conventional verb-first shape, such
	// as `cache purge <slug>`, so the zero value remains false.
	SubcommandsAfterPositionals bool
	// Flags enumerates the top-level flags accepted on this command's
	// own flag set (i.e. before any subcommand dispatch). Empty if
	// the command dispatches immediately on args[0] (most multi-verb
	// commands). The `--app <slug>` etc. that follow a subcommand
	// belong on the cliSub, not here.
	Flags []cliFlag
	// Positionals documents the required positional args in order.
	// Used by the man-page renderer to fill the SYNOPSIS section.
	// Example: ["<slug>", "<wake-id>"] for `gregale wake-timeline`.
	// App and slug positional markers drive cache-backed completion in the
	// generated shell backends.
	Positionals []string
	// CompletionPositions declares cache-backed positional values for nested
	// command paths whose arguments do not follow the top-level slug convention.
	CompletionPositions []cliCompletionPosition
	// ClosedSet enumerates the allowed values for the FIRST positional
	// when the command takes exactly one. Today only `plan` uses this
	// (free|hobby|pro|scale). Mirrors api.Plans so the manifest is the
	// source of truth for completion of the plan literal.
	ClosedSet []string
	// Audience controls whether the command is shown in the default customer
	// help/completion surface. Non-customer entries remain callable so existing
	// scripts do not break, and remain in the manifest for man pages and drift
	// tests.
	Audience cliAudience
	// Unreleased keeps a dark-launched command out of every customer
	// surface, and out of dispatch, unless it is turned on (unreleased.go).
	Unreleased bool
}

// customerCliCommands returns the commands intended for normal application
// developers, without those whose capability is hidden for the account
// (capability_visibility.go) and without earlier names the command tree
// replaced (ADR-20261026145832). Keep the full cliCommands manifest intact:
// hidden operator and legacy entries still need completion/man/dispatch
// coverage, and earlier names still run.
func customerCliCommands() []cliCommand {
	return customerCliCommandsContext(context.Background())
}

// customerCliCommandsContext is customerCliCommands for a caller with a
// request context, which bounds the capability read.
func customerCliCommandsContext(ctx context.Context) []cliCommand {
	var commands []cliCommand
	for _, command := range customerAudience(discoverableCliCommandsContext(ctx)) {
		if !cliTreeEarlierName(command.Name) {
			commands = append(commands, command)
		}
	}
	return commands
}

func customerAudience(manifest []cliCommand) []cliCommand {
	commands := make([]cliCommand, 0, len(manifest))
	for _, command := range manifest {
		if command.Audience == cliAudienceCustomer {
			commands = append(commands, command)
		}
	}
	return commands
}

func advancedCliCommands() []cliCommand {
	commands := make([]cliCommand, 0, len(cliCommands))
	for _, command := range discoverableCliCommands() {
		if command.Audience != cliAudienceCustomer && cliCommandAvailable(command.Name) {
			commands = append(commands, command)
		}
	}
	return commands
}

// Internal hosting requires opt-in for discovery as well as execution.
// Keep the full manifest available for contract checks and operator builds.
func cliCommandAvailable(name string) bool {
	return name != "sites" || hostingCLIEnabled()
}

// hasSlugFirst reports whether the first positional is an app or slug
// placeholder. It is used to place subcommands that follow a positional.
func (c cliCommand) hasSlugFirst() bool {
	if len(c.Positionals) == 0 {
		return false
	}
	return isAppSlugPositional(c.Positionals[0])
}

func (c cliCommand) subcommandChoice() string {
	names := make([]string, 0, len(c.Subcommands))
	for _, sub := range c.Subcommands {
		names = append(names, sub.Name)
	}
	return strings.Join(names, "|")
}

// completionSubcommandWord gives the argument position of the first
// subcommand, accounting for command families that put a positional first
// (`app <slug> scale`).
func (c cliCommand) completionSubcommandWord() int {
	if c.SubcommandsAfterPositionals && c.hasSlugFirst() {
		return 3
	}
	return 2
}

// cliSub is one verb under a cliCommand (e.g. alerts.list, alerts.add).
type cliSub struct {
	Name  string
	Short string
	// Notes carry detail a one-line Short cannot hold. Help, the man page
	// and the Markdown reference print them after the examples.
	Notes []string
	// Common keeps this verb visible in a parent's compact help.
	Common bool
	// Aliases are accepted spellings for this subcommand. They are used
	// when expanding manifest completion paths.
	Aliases []string
	// Examples are runnable command lines shown with this subcommand's help
	// and in the generated man and Markdown references.
	Examples []string
	// Positionals are documented in the leaf synopsis for verbs whose
	// argument contract is narrower than the parent command's.
	Positionals []string
	// Flags enumerates the per-subcommand flag set. Req marks the
	// required flags; ClosedSet marks the closed-enum values
	// (plan names, metric enums, etc.) — completion backends
	// expand these inline.
	Flags []cliFlag
	// Subcommands contains one additional command level for verbs such
	// as `deployments alias list`. Most command families remain flat.
	Subcommands []cliSub
	// SubcommandsAfterPositionals marks nested command families whose
	// syntax takes positional arguments between the parent verb and its
	// child verb, such as `apps tcp <slug> add`.
	SubcommandsAfterPositionals bool
	// FlagsAfterPositionals marks leaf commands that take a positional
	// argument before parsing their flags, such as `tcp <slug> tls NAME --tls-mode`.
	FlagsAfterPositionals bool
	// output registers an optional JSON output contract; human renderers ignore it.
	output cliOutputKind
}

// withNotes attaches help notes to a subcommand built by a helper.
func withNotes(sub cliSub, notes ...string) cliSub {
	sub.Notes = append(sub.Notes, notes...)
	return sub
}

type cliCompletionRole uint8

const (
	cliCompletionProjectSlug cliCompletionRole = iota + 1
	cliCompletionEnvironmentSlug
	cliCompletionBuildID
	cliCompletionDeploymentID
)

// cliCompletionPosition describes a dynamic positional completion under a
// cliCommand. Position is the one-based argument number after Path. Environment
// positions name the earlier project argument used to scope suggestions.
// Choices are static values to mix into the same position.
type cliCompletionPosition struct {
	Path            []string
	Position        int
	Role            cliCompletionRole
	ProjectPosition int
	Choices         []string
	Description     string
}

func (p cliCompletionPosition) completionDescription() string {
	if p.Description != "" {
		return p.Description
	}
	switch p.Role {
	case cliCompletionEnvironmentSlug:
		return "project environment"
	case cliCompletionBuildID:
		return "build ID"
	case cliCompletionDeploymentID:
		return "deployment ID"
	default:
		return "project slug"
	}
}

func (c cliCommand) expandedCompletionPositions() []cliCompletionPosition {
	var expanded []cliCompletionPosition
	for _, position := range c.CompletionPositions {
		for _, path := range c.completionPathVariants(position.Path) {
			copy := position
			copy.Path = path
			expanded = append(expanded, copy)
		}
	}
	return expanded
}

func (c cliCommand) completionPathVariants(path []string) [][]string {
	variants := [][]string{{}}
	children := c.Subcommands
	for _, token := range path {
		spellings := []string{token}
		var next []cliSub
		for _, sub := range children {
			if sub.Name == token {
				spellings = append(spellings, sub.Aliases...)
				next = sub.Subcommands
				break
			}
		}
		grown := make([][]string, 0, len(variants)*len(spellings))
		for _, variant := range variants {
			for _, spelling := range spellings {
				candidate := append(append([]string(nil), variant...), spelling)
				grown = append(grown, candidate)
			}
		}
		variants = grown
		children = next
	}
	return variants
}

func (s cliSub) subcommandChoice() string {
	names := make([]string, 0, len(s.Subcommands))
	for _, sub := range s.Subcommands {
		names = append(names, sub.Name)
	}
	return strings.Join(names, "|")
}

// subcommandSynopsis renders the child-verb slot of a usage line. A verb
// that also runs on its own (`postgres resize --class ... <database>` beside
// `postgres resize status`) shows the child as optional; `<status>` read as a
// required argument of the resize itself (ChronoLake finding 22). Flags alone
// mark such a verb too: `release list [alias] [flags]` lists without the
// child (Hunt 33 H33-4).
func (s cliSub) subcommandSynopsis() string {
	if len(s.Flags) > 0 {
		return "[" + s.subcommandChoice() + "]"
	}
	return "<" + s.subcommandChoice() + ">"
}

func (s cliSub) completionSpellings() []string {
	spellings := []string{s.Name}
	for _, alias := range s.Aliases {
		if alias == "" || containsCompletionString(spellings, alias) {
			continue
		}
		spellings = append(spellings, alias)
	}
	return spellings
}

// cliFlag is one CLI flag.
type cliFlag struct {
	// Name is the kebab-case form (matches flag.NewFlagSet's arg):
	// "app", "min", "require-signed", "scheduled-at".
	Name string
	// ShortName is an optional single-character spelling, without its
	// leading dash. When it matches Name, the flag is short-only (for
	// example, Name "o" and ShortName "o" renders as -o). When it
	// differs, both -<ShortName> and --<Name> are available.
	ShortName string
	// Short is the human description (mirrors flag.NewFlagSet's
	// third arg in each leaf).
	Short string
	// Unreleased keeps a dark-launched flag out of every customer surface
	// unless it is turned on (unreleased.go).
	Unreleased bool
	// Capability names the product capability a flag reaches when it is not
	// the command's own (`crons add --at` reaches delayed tasks). Discovery
	// drops the flag, and the command refuses it, while the capability is
	// hidden for the account (ADR-20261026145832).
	Capability string
	// Common keeps this option visible in compact command help. Group labels
	// organize expanded help without changing parser or completion behavior.
	Common bool
	Group  string
	// Req marks required flags. Completion backends do NOT offer
	// required flags as a TAB choice (the user is forced to provide
	// them); the marker exists for the man-page SYNOPSIS section
	// to render the required marker `(<name>|<placeholder>)`.
	Req bool
	// RequiredWithoutCapability marks a flag as required while the capability
	// providing an alternative form is hidden.
	RequiredWithoutCapability string
	// Bool marks a switch that takes no value, including when it is
	// required. Use it for explicit confirmation flags such as --yes.
	Bool bool
	// Value is the placeholder for a value-taking flag (for example,
	// "slug" or "PATH"). Empty means the flag is boolean unless Req or
	// ClosedSet says otherwise.
	Value string
	// Repeatable marks flags that may be supplied multiple times; synopsis
	// renderers append an ellipsis to make that contract visible.
	Repeatable bool
	// ClosedSet enumerates the allowed literal values, when the
	// flag is a closed enum (plan, metric, comparison, window-spec,
	// etc.). When non-empty, completion offers these as the flag's
	// value; the leaf's validator accepts ONLY these strings, so
	// mirroring the server-side gate here is a hard contract.
	ClosedSet []string
}

// cliFlagSpellings returns the accepted spellings used in generated help and
// completion. A short-only flag is rendered once with its conventional single
// dash; a long flag with a short alias exposes both forms.
func cliFlagSpellings(f cliFlag) []string {
	if f.ShortName == "" {
		return []string{"--" + f.Name}
	}
	short := "-" + f.ShortName
	if f.Name == f.ShortName {
		return []string{short}
	}
	return []string{"--" + f.Name, short}
}

func cliFlagPrimarySpelling(f cliFlag) string {
	if f.ShortName != "" && f.Name == f.ShortName {
		return "-" + f.ShortName
	}
	return "--" + f.Name
}

func appScaleCLIFlags() []cliFlag {
	return []cliFlag{
		{Name: "environment", Short: "edit desired workload settings in a project environment", Value: "SLUG"},
		{Name: "size", Short: "RAM/CPU resource size", Value: "SIZE", ClosedSet: []string{"micro", "small", "medium", "large", "xlarge"}},
		{Name: "profile", Short: "deprecated: use --size", Value: "SIZE"},
		{Name: "ram", Short: "RAM in MB", Value: "MB"},
		{Name: "suggest", Short: "suggest moving a heavy route to its own app, from route resource peaks", Bool: true, Capability: "route-resource-peaks"},
		{Name: "apply-split", Short: "with --suggest: create the route's app, route the path to it and size the app down", Bool: true, Capability: "route-resource-peaks"},
		{Name: "split-status", Short: "show the app's route splits", Bool: true, Capability: "route-resource-peaks"},
		{Name: "undo-split", Short: "reverse a finished route split", Value: "ID", Capability: "route-resource-peaks"},
		{Name: "cpu-millicores", Short: "cap CPU at 250 or 500 millicores; 1000 (the default) leaves it uncapped", Value: "250|500|1000", ClosedSet: []string{"250", "500", "1000"}},
		{Name: "max-concurrency", Short: "maximum instances (replicas) the app scales to", Value: "N"},
		{Name: "concurrency-overflow", Short: "saturated concurrency behavior", Value: "POLICY", ClosedSet: []string{"queue", "drop"}},
		{Name: "max-queue-depth", Short: "maximum queued requests at warm saturation", Value: "N"},
		{Name: "max-queue-wait", Short: "maximum warm-saturation wait", Value: "DURATION"},
		{Name: "max-queue-wait-ms", Short: "maximum queued concurrency wait", Value: "MS"},
		{Name: "wake-max-queue-depth", Short: "per-app cold-wake waiter cap", Value: "N"},
		{Name: "wake-max-queue-wait-seconds", Short: "per-app cold-wake wait budget", Value: "SECONDS"},
		{Name: "idle", Short: "idle timeout", Value: "SECONDS"},
		{Name: "request-timeout", Short: "per-app request timeout", Value: "SECONDS"},
		{Name: "min", Short: "minimum warm instances", Value: "N"},
		{Name: "autoscale-target-rps", Short: "per-instance RPS scale-up target", Value: "N"},
		{Name: "autoscale-target-cpu-pct", Short: "per-instance CPU scale-up target", Value: "1..100"},
		{Name: "warm-snapshot", Short: "enable warm-snapshot tier", Bool: true},
		{Name: "no-warm-snapshot", Short: "disable warm-snapshot tier", Bool: true},
		{Name: "warm-snapshot-min-requests", Short: "warm-snapshot minimum request gate", Value: "N"},
		{Name: "warm-snapshot-min-ms", Short: "warm-snapshot ready-time gate", Value: "MS"},
		{Name: "warm-pool-size", Short: "paused warm-pool size", Value: "N"},
		{Name: "require-authn", Short: "require a bearer token on each request", Bool: true},
		{Name: "no-require-authn", Short: "remove the bearer-token requirement", Bool: true},
		{Name: "head-wakes", Short: "wake a parked app for HEAD requests", Bool: true, ClosedSet: []string{"true", "false"}},
		{Name: "crawler-policy", Short: "monitor/crawler wake policy", Value: "POLICY", ClosedSet: []string{"wake", "cached", "block"}},
		{Name: "health-path", Short: "monitor-facing health path", Value: "PATH"},
		{Name: "health-path-wakes", Short: "allow health probes to wake the app", Bool: true},
		{Name: "no-health-path-wakes", Short: "answer health probes without waking", Bool: true},
		{Name: "app-protocol", Short: "wire-protocol selector", Value: "PROTOCOL", ClosedSet: []string{"http1", "http2", "grpc"}},
	}
}

func projectsCLICompletionPositions() []cliCompletionPosition {
	var positions []cliCompletionPosition
	add := func(path string, position int, role cliCompletionRole, projectPosition int, choices ...string) {
		completionPosition := cliCompletionPosition{
			Path:            strings.Fields(path),
			Position:        position,
			Role:            role,
			ProjectPosition: projectPosition,
			Choices:         choices,
		}
		if len(choices) > 0 {
			completionPosition.Description = "config option or project"
		}
		positions = append(positions, completionPosition)
	}
	project := func(path string) { add(path, 1, cliCompletionProjectSlug, 0) }
	environment := func(path string) { add(path, 2, cliCompletionEnvironmentSlug, 1) }

	for _, path := range []string{"info", "update", "rm"} {
		project(path)
	}

	for _, path := range []string{
		"environments list", "environments create", "environments preflight",
		"environments diff", "environments preview", "environments promote",
		"environments status", "environments rollback", "environments abort", "environments recover",
	} {
		project(path)
	}
	for _, path := range []string{
		"environments protect", "environments unprotect", "environments inspect",
		"environments release-sets", "environments releases", "environments qualify",
		"environments history",
		"environments config set", "environments config apply",
		"environments queues get", "environments queues set",
		"environments routes set", "environments policies set",
		"environments gitops status", "environments gitops explain", "environments gitops bind",
		"environments gitops rebind", "environments gitops unbind",
		"environments gitops review", "environments gitops approve",
		"environments gitops plan",
		"environments gitops promotion-plan",
		"environments gitops promotion-pr",
		"environments gitops rollback-plan",
		"environments gitops rollback-pr",
		"environments gitops wait",
		"environments gitops releases",
		"environments gitops adoption-preview", "environments gitops adopt",
		"environments gitops controls", "environments gitops override",
		"environments gitops remove-override",
	} {
		project(path)
		environment(path)
	}
	add("environments config", 1, cliCompletionProjectSlug, 0, "set", "apply")
	environment("environments config")
	return positions
}

// templateNames13 is the customer template catalog. The historical name is
// retained because tests and completion metadata refer to this package-local
// symbol; it contains every listed embedded template. Mirrors
// cmd/gregale/templates/embed.go::ListedNames verbatim; the ClosedSet literals
// in deploy/init reference this const so goconst stops flagging the
// duplicated 13-name lists. Kept in sync with the embed FS by the
// TestClosedSetTemplatesMatchEmbedFS pin test in commands_meta_test.go.
var (
	// orgSlugFlag is the --org flag every org-scoped verb requires.
	orgSlugFlag = cliFlag{Name: "org", Short: "organization slug", Value: "SLUG", Req: true}
	// previewsOrgFlag acts for an organization instead of the account.
	previewsOrgFlag = cliFlag{Name: "org", Short: "act for this organization (owner or admin to join or leave)", Value: "SLUG"}
	// orgMemberRoles are the roles a member can be invited to or given.
	orgMemberRoles = []string{"admin", "developer", "viewer", "billing"}
	// issueAppFlags is the --app flag every issues verb requires.
	issueAppFlags = []cliFlag{{Name: "app", Short: "application slug", Value: "SLUG", Req: true}}
	// platformTenantIDFlag is the --id flag platform-tenants verbs address a customer by.
	platformTenantIDFlag = cliFlag{Name: "id", Short: "platform tenant UUID", Value: "UUID", Req: true}
	// platformTenantStatementIDFlag addresses one cross-app statement revision.
	platformTenantStatementIDFlag = cliFlag{Name: "statement-id", Short: "statement revision UUID", Value: "UUID", Req: true}
	// usageMonthFlag and usageDayFlag select the period billing usage views read.
	usageMonthFlag = cliFlag{Name: "month", Short: "month (YYYY-MM); default: current month", Value: "YYYY-MM"}
	usageDayFlag   = cliFlag{Name: "day", Short: "day (YYYY-MM-DD); default: today UTC", Value: "YYYY-MM-DD"}
)

var templateNames13 = []string{
	"hello-node",
	"hello-python",
	"hello-go",
	"hello-node-private",
	"cron-example",
	"function-node",
	"function-python",
	"function-go",
	"function-node24",
	"function-python313",
	"function-rust",
	"event-worker",
	"queue-worker",
	"s3-uploader",
	"object-storage-node",
	"object-storage-python",
	"slack-bot",
	"rest-api-postgres",
	"rest-api-postgres-python",
	"cron-worker",
	"webhook-receiver",
	"ai-chat",
	"secret-reload-node",
	"customer-platform",
	"mcp-node",
	"mcp-node-tasks",
	"mcp-go",
	"mcp-go-tasks",
	"mcp-python",
	"mcp-python-tasks",
	"data-api",
	"data-api-starter",
	"data-api-teams",
	"data-api-support-console",
}

// cliCommands is the manifest. One entry per top-level command in
// main.go's run() switch. Order matches the dispatch table roughly. Audience
// metadata drives the default customer help/completion projection without
// removing compatibility entries from this manifest.
//
// When you add a command to main.go, add it here too. The drift test
// catches the omission; the manifest-drift guard is the load-bearing
// sync mechanism per ADR-083 §Decision 4.
var cliCommands = []cliCommand{
	{
		Name: "sites", DocSlug: "sites", Audience: cliAudienceOperator,
		Short: "Internal static hosting (requires the frontend hosting flag)",
		Subcommands: []cliSub{
			{Name: "create", Short: "Create an internal site", Flags: []cliFlag{{Name: "name", Value: "NAME"}, {Name: "project", Value: "PROJECT"}, {Name: "environment", Value: "ENV"}}},
			{Name: "list", Short: "List owned internal sites"},
			{Name: "status", Short: "Inspect intent, publication, and pending retries", Flags: []cliFlag{{Name: "site", Value: "ID"}}},
			{Name: "serve", Short: "Preview a validated build on loopback (independent internal opt-in)", Flags: []cliFlag{{Name: "path", Value: "DIR"}, {Name: "port", Value: "PORT"}, {Name: "spa", Bool: true}}},
			{Name: "plan", Short: "Compare a local build with prospective quotas without uploading", Notes: []string{"Internal opt-in."}, Flags: []cliFlag{{Name: "site", Req: true, Value: "UUID"}, {Name: "path", Value: "DIR"}, {Name: "spa", Bool: true}}},
			{Name: "deploy", Short: "Publish a prebuilt static directory", Flags: []cliFlag{{Name: "site", Value: "ID"}, {Name: "path", Value: "DIR"}, {Name: "spa", Bool: true}, {Name: "source-repository", Value: "LABEL"}, {Name: "source-commit", Value: "SHA"}, {Name: "source-branch", Value: "BRANCH"}, {Name: "description", Value: "TEXT"}, {Name: "no-promote", Bool: true}, {Name: "plan", Value: "FILE", Short: "reviewed saved plan; requires --no-promote and independent opt-in"}, {Name: "resume-release", Value: "UUID", Short: "recover an exact retained release; requires --plan and independent opt-in"}, {Name: "wait", Bool: true}, {Name: "wait-timeout", Value: "DURATION"}}},
			{Name: "tokens", Short: "Create, list or revoke one-site CI credentials (internal opt-in)", Flags: []cliFlag{{Name: "site", Value: "ID"}, {Name: "credential", Value: "ID"}, {Name: "label", Value: "LABEL"}, {Name: "out", Value: "PRIVATE_FILE"}, {Name: "ttl", Value: "DURATION"}, {Name: "operations", Value: "stage,preview"}}},
			{Name: "cleanup", Short: "Preview the releases and reservations a cleanup would retire", Notes: []string{"Shows eligible and protected releases and catalog reservations; retires nothing."}, Flags: []cliFlag{{Name: "site", Value: "ID"}, {Name: "pending-age", Value: "DURATION"}, {Name: "staged-age", Value: "DURATION"}}},
			{Name: "retention", Short: "Show or set the default-off per-site cleanup policy", Flags: []cliFlag{{Name: "site", Value: "ID"}, {Name: "pending-age", Value: "DURATION"}, {Name: "staged-age", Value: "DURATION"}, {Name: "enabled", Bool: true}, {Name: "expected-revision", Value: "N"}}},
			{Name: "runs", Short: "List recorded CI runs and stored release/preview evidence", Flags: []cliFlag{{Name: "site", Req: true, Value: "UUID"}, {Name: "before", Value: "CURSOR"}}},
			{Name: "ci-setup", Short: "Export a reviewable GitHub workflow from an existing site trust", Flags: []cliFlag{{Name: "config", Req: true, Value: "FILE"}, {Name: "out", Req: true, Value: "FILE"}}},
			{Name: "cancel", Short: "Permanently cancel one CI run", Flags: []cliFlag{{Name: "site", Value: "UUID", Short: "owned site UUID", Req: true}, {Name: "run-id", Value: "UUID", Short: "exact CI run UUID", Req: true}}},
			{Name: "capacity", Short: "Show a site's preview capacity", Flags: []cliFlag{{Name: "site", Value: "UUID", Short: "owned site UUID", Req: true}}},
			{Name: "ci-preflight", Short: "Compare a saved workflow with the local preparation Action", Notes: []string{"Nothing is uploaded."}, Flags: []cliFlag{{Name: "config", Req: true, Value: "FILE"}, {Name: "repo-root", Req: true, Value: "DIR"}}},
			{Name: "diagnose", Short: "Explain stored deployment evidence without mutations or health probes", Flags: []cliFlag{{Name: "site", Req: true, Value: "UUID"}, {Name: "run-id", Value: "UUID"}, {Name: "path", Value: "DIR"}, {Name: "spa", Bool: true}, {Name: "oidc-trust", Value: "UUID"}}},
			{Name: "ci", Short: "Resume a stable prebuilt-to-preview CI intent without promoting", Flags: []cliFlag{{Name: "oidc-trust", Value: "UUID", Short: "explicit GitHub site trust; requires independent OIDC opt-in"}, {Name: "site", Value: "ID"}, {Name: "run-id", Value: "UUID"}, {Name: "path", Value: "DIR"}, {Name: "spa", Bool: true}, {Name: "preview-ttl", Value: "DURATION"}, {Name: "wait-timeout", Value: "DURATION"}, {Name: "source-repository", Value: "LABEL"}, {Name: "source-commit", Value: "SHA"}, {Name: "source-branch", Value: "BRANCH"}, {Name: "description", Value: "TEXT"}}},
			{Name: "history", Short: "Inspect retained accepted-promotion history (internal opt-in)", Flags: []cliFlag{{Name: "site", Value: "ID"}, {Name: "before-revision", Value: "N"}}},
			{Name: "previews", Short: "Create, list, or revoke a private immutable release preview", Flags: []cliFlag{{Name: "site", Value: "ID"}, {Name: "release", Value: "ID"}, {Name: "preview", Value: "ID"}, {Name: "ttl", Value: "DURATION"}, {Name: "expected-generation", Value: "N"}}},
			{Name: "diff", Short: "Compare a verified release with the active site revision", Flags: []cliFlag{{Name: "site", Value: "ID"}, {Name: "release", Value: "ID"}}},
			{Name: "promote", Short: "Publish using the reviewed site revision", Flags: []cliFlag{{Name: "site", Value: "ID"}, {Name: "release", Value: "ID"}, {Name: "expected-revision", Value: "N"}, {Name: "wait", Bool: true}, {Name: "wait-timeout", Value: "DURATION"}}},
			{Name: "releases", Short: "List releases", Flags: []cliFlag{{Name: "site", Value: "ID"}}},
			{Name: "rollback", Short: "Promote a retained ready release", Flags: []cliFlag{{Name: "site", Value: "ID"}, {Name: "release", Value: "ID"}}},
			{Name: "suspend", Short: "Suspend traffic for a durable site", Flags: []cliFlag{{Name: "site", Value: "ID"}}},
			{Name: "resume", Short: "Resume traffic for a durable site", Flags: []cliFlag{{Name: "site", Value: "ID"}}},
			{Name: "retire", Short: "Retire an inactive release", Flags: []cliFlag{{Name: "site", Value: "ID"}, {Name: "release", Value: "ID"}}},
			{Name: "delete", Short: "Disable a site and retire its artifacts", Flags: []cliFlag{{Name: "site", Value: "ID"}}},
		},
	},
	mcpCLICommand(),
	{
		Name: "menu", DocSlug: "cli", Short: "Choose a common task and open its guided command",
		Examples: []string{"gregale menu"},
	},
	{
		Name: "start", DocSlug: "deploy", Short: "Get your first app live with a few guided prompts",
		Positionals: []string{"[path]"},
		Examples:    []string{"gregale start", "gregale start ./my-api"},
	},
	{
		Name:    "account",
		DocSlug: "account",
		Short:   "Export or delete your account and view its status, health, DPA and SLO",
		Subcommands: []cliSub{
			{Name: "export", Short: "Export account data (GDPR)", Flags: []cliFlag{
				{Name: "o", ShortName: "o", Short: "output file", Value: "PATH"},
				{Name: "no-secrets", Short: "exclude the sealed-secret ciphertext slice", Bool: true},
				{Name: "force", Short: "replace the output file if it exists", Bool: true},
			}},
			{Name: "delete", Short: "Schedule account deletion", Flags: []cliFlag{
				{Name: "q", ShortName: "q", Short: "skip the confirmation prompt", Bool: true},
				{Name: "quiet", Short: "confirm account deletion without prompting", Bool: true},
				{Name: "yes", Short: "confirm account deletion without prompting", Bool: true},
			}},
			{Name: "restore", Short: "Cancel a pending deletion"},
			{Name: "status", Short: "Show account status"},
			{Name: "health", Short: "Show what may stop your account from working", Notes: []string{
				"Lists restrictions, problems that keep recurring, failed deployments, custom-domain problems and refused API requests, like the dashboard's account health page.",
			}, Examples: []string{"gregale account health get", "gregale account health get --json"}},
			{Name: "dpa", Short: "Print the Data Processing Agreement template", Notes: []string{"Placeholders are filled when the agreement is signed."}, Flags: []cliFlag{
				{Name: "o", ShortName: "o", Short: "write the DPA template to a file", Value: "PATH"},
			}},
			{Name: "slo", Short: "Account-wide SLO panel"},
			{Name: "update", Short: "Set your display name", Flags: []cliFlag{
				{Name: "name", Short: "display name shown to org members (at most 80 characters)", Value: "NAME"},
				{Name: "clear-name", Short: "remove the display name", Bool: true},
			}},
			{Name: "sessions", Short: "List or sign out browser sessions", Subcommands: []cliSub{
				{Name: "list", Short: "List signed-in browsers"},
				{Name: "revoke", Short: "Sign out one browser session, or all of them", Notes: []string{"API keys keep working."}, Positionals: []string{"[SESSION_ID]"}, Flags: []cliFlag{
					{Name: "all", Short: "sign out every browser", Bool: true},
					{Name: "yes", Short: "with --all, sign out without prompting", Bool: true},
				}},
			}},
			{Name: "email", Short: "Verify or change your sign-in email", Subcommands: []cliSub{
				{Name: "verify", Short: "Send a new email verification link"},
				{Name: "update", Short: "Open the sign-in email change form in the browser", Notes: []string{"A confirmation link goes to the new address."}},
			}},
			{Name: "password", Short: "Change your password", Subcommands: []cliSub{
				{Name: "update", Short: "Open the password change form in the browser"},
			}},
			{Name: "provider", Short: "Show how you can sign in", Subcommands: []cliSub{
				{Name: "list", Short: "List your password, two-factor and linked Google/GitHub sign-ins"},
			}},
			{Name: "activity", Short: "Show sign-ins and security changes", Subcommands: []cliSub{
				{Name: "list", Short: "List sign-ins, credential and security changes of the last 90 days", Notes: []string{"Shows the newest 100 events."}},
			}},
			{Name: "billing-connection", Short: "Connect, show or disconnect a billing key for invoice exports", Notes: []string{"Supports Stripe, Paddle and Lago."}, Subcommands: []cliSub{
				{Name: "connect", Short: "Connect a billing provider key", Notes: []string{"Reads the key from stdin, so it never appears in shell history or the process list."}, Positionals: []string{"{stripe|paddle|lago}"}, Flags: []cliFlag{
					{Name: "api-url", Short: "Lago API URL for the EU region or a self-hosted Lago (default https://api.getlago.com)", Value: "URL"},
					{Name: "collection", Short: "what the provider does with exported invoices: none leaves drafts, send emails them (Stripe, Paddle), charge charges the saved payment method (Stripe, Lago) (default none)", Value: "MODE", ClosedSet: []string{"none", "send", "charge"}},
					{Name: "days-until-due", Short: "days until a sent invoice is due (--collection send; default 30)", Value: "N"},
					{Name: "automatic-tax", Short: "have Stripe Tax calculate tax on exported invoices; needs Stripe Tax and customer addresses (Stripe only)"},
				}, Examples: []string{"gregale account billing-connection connect paddle < paddle-key.txt", "gregale account billing-connection connect lago --api-url https://api.eu.getlago.com < lago-key.txt", "gregale account billing-connection connect stripe --collection charge < stripe-key.txt"}},
				{Name: "status", Short: "Show a billing provider connection", Positionals: []string{"{stripe|paddle|lago}"}},
				{Name: "disconnect", Short: "Disconnect a billing provider key", Positionals: []string{"{stripe|paddle|lago}"}},
			}},
			{Name: "billing-run", Short: "Bill an ended month for every API customer", Notes: []string{"Drafts, checks and finalizes each statement, and optionally exports it."}, Subcommands: []cliSub{
				{Name: "start", Short: "Start a run for one ended UTC month", Flags: []cliFlag{
					{Name: "month", Short: "UTC calendar month to bill (default: last month)", Value: "YYYY-MM"},
					{Name: "sources", Short: "comma-separated app_consumers,platform_tenants,product_customers (default: app_consumers,platform_tenants)", Value: "LIST"},
					{Name: "no-finalize", Short: "only draft statements", Bool: true},
					{Name: "export", Short: "none, stripe, paddle or lago (default none)", Value: "TARGET"},
					{Name: "no-hold-on-gaps", Short: "finalize consumers even when request telemetry shows unbilled requests", Bool: true},
					{Name: "wait", Short: "wait until the run completes and list its customers", Bool: true},
				}, Examples: []string{"gregale account billing-run start --month 2026-09 --export stripe --wait"}},
				{Name: "list", Short: "List billing runs, newest first", Flags: []cliFlag{{Name: "limit", Short: "runs to list (1-100)", Value: "N"}}},
				{Name: "show", Short: "Show a run and what it did for each customer", Positionals: []string{"RUN_ID"}, Flags: []cliFlag{
					{Name: "outcome", Short: "only customers with this outcome, e.g. held or failed", Value: "OUTCOME"},
				}},
				{Name: "schedule", Short: "Show the monthly billing run schedule"},
				{Name: "schedule-set", Short: "Start a run automatically after each month ends", Flags: []cliFlag{
					{Name: "sources", Short: "comma-separated app_consumers,platform_tenants,product_customers for scheduled runs (default: app_consumers,platform_tenants)", Value: "LIST"},
					{Name: "no-finalize", Short: "scheduled runs only draft statements", Bool: true},
					{Name: "export", Short: "none, stripe, paddle or lago for scheduled runs (default none)", Value: "TARGET"},
					{Name: "no-hold-on-gaps", Short: "scheduled runs finalize consumers with completeness gaps", Bool: true},
					{Name: "delay-hours", Short: "hours after month end before the run starts (1-240, default 24)", Value: "N"},
				}, Examples: []string{"gregale account billing-run schedule set --export stripe --delay-hours 6"}},
				{Name: "schedule-delete", Short: "Stop scheduled runs; a started run continues"},
			}},
			{Name: "invoices", Short: "List exported invoices and whether they were paid", Notes: []string{"Invoices come from usage statements."}, Flags: []cliFlag{
				{Name: "status", Short: "unpaid, overdue, or one payment status: draft, open, paid, void, uncollectible, deleted", Value: "STATUS"},
			}, Examples: []string{"gregale account invoices --status overdue"}},
		},
	},
	{
		Name:    "add",
		DocSlug: "add",
		Short:   "Provision and bind managed resources to an app",
		Subcommands: []cliSub{
			{Name: "function", Short: "Scaffold a function that declares its own trigger and settings", Positionals: []string{"<name>"}, Notes: []string{
				"Writes functions/<name>/ with a handler whose config `gregale deploy` reads without running it, and a test beside it. Nothing is created remotely.",
			}, Examples: []string{
				"gregale add function digest --trigger cron --schedule \"0 8 * * *\"",
				"gregale add function thumbs --trigger bucket --bucket uploads --lang python",
				"gregale add function payments --trigger webhook --provider stripe",
			}, Flags: []cliFlag{
				{Name: "trigger", Short: "what calls the function (default http)", Value: "KIND", ClosedSet: []string{"http", "cron", "queue", "bucket", "webhook"}},
				{Name: "lang", Short: "handler language (default: inferred from the project, else node)", Value: "LANG", ClosedSet: []string{"node", "python"}},
				{Name: "schedule", Short: "cron schedule for --trigger cron", Value: "CRON"},
				{Name: "queue", Short: "queue for --trigger queue (default: the function name)", Value: "NAME"},
				{Name: "bucket", Short: "bucket for --trigger bucket", Value: "NAME"},
				{Name: "provider", Short: "webhook provider for --trigger webhook", Value: "PROVIDER", ClosedSet: []string{"stripe", "generic", "standard_webhooks", "github", "shopify"}},
				{Name: "path", Short: "project directory", Value: "DIR"},
				{Name: "dry-run", Short: "show the files without writing them"},
			}},
			{Name: "postgres", Short: "Provision or attach PostgreSQL and inject DATABASE_URL", Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to the linked app)", Value: "APP"},
				{Name: "env", Short: "environment scope (defaults to linked project environment)", Value: "SCOPE"},
				{Name: "scope", Short: "environment scope (alias for --env)", Value: "SCOPE"},
				{Name: "database", Short: "existing database ID or name", Value: "REF"},
				{Name: "region", Short: "region for a new database (default: the platform default)", Value: "REGION"},
				{Name: "postgres-major", Short: "PostgreSQL major version", Value: "N"},
				{Name: "class", Short: "service class", Value: "CLASS", ClosedSet: []string{"development", "burstable", "production"}},
				{Name: "availability", Short: "availability mode", Value: "MODE", ClosedSet: []string{"single_zone", "high_availability"}},
				{Name: "scale-to-zero", Short: "suspend compute when idle"},
				{Name: "environment-key", Short: "connection environment variable", Value: "KEY"},
				{Name: "access", Short: "credential access", Value: "MODE", ClosedSet: []string{"read_write", "read_only", "migration", "data_api", "session"}},
				{Name: "with-migrations", Short: "also bind MIGRATION_DATABASE_URL for the app's release task"},
				{Name: "dry-run", Short: "preview database and binding changes without applying them"},
				{Name: "wait-timeout", Short: "readiness timeout", Value: "DURATION"},
			}, Examples: []string{"gregale add postgres --app checkout --scope staging --region eu-central-1 --with-migrations --dry-run --json", "gregale add postgres --database orders --app checkout --scope staging --with-migrations"}},
			{Name: "bucket", Short: "Provision or attach object storage and inject sealed S3 settings", Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to the linked app)", Value: "APP"},
				{Name: "env", Short: "environment scope (defaults to linked project environment)", Value: "SCOPE"},
				{Name: "scope", Short: "environment scope (alias for --env)", Value: "SCOPE"},
				{Name: "region", Short: "object-storage region", Value: "REGION"},
				{Name: "object-lock", Short: "create the bucket with Object Lock (permanent; keeps every version)"},
				{Name: "public", Short: "serve objects publicly from the app host"},
				{Name: "serve-at", Short: "public mount path", Value: "PATH"},
				{Name: "permission", Short: "compute binding permission", Value: "MODE", ClosedSet: []string{"read", "write", "read_write"}},
				{Name: "label", Short: "bucket-scoped compute credential label", Value: "LABEL"},
				{Name: "prefix", Short: "injected storage secret prefix", Value: "PREFIX"},
				{Name: "key-prefix", Short: "limit the binding to object keys under this prefix", Value: "KEYS/"},
				{Name: "wait-timeout", Short: "readiness timeout", Value: "DURATION"},
			}},
			{Name: "redis", Short: "Declare a Redis-compatible cache in gregale.yaml and bind it to the app", Positionals: []string{"[name]"}, Notes: []string{
				"Adds a caches: entry to gregale.yaml (created when missing). Every production deploy creates the cache when it is missing and binds it before the upload, so a new app starts with REDIS_URL; removing the entry unbinds it at the next deploy.",
				"When the app already exists, the cache is created and bound now too. The name defaults to <app>-redis.",
			}, Examples: []string{
				"gregale add redis",
				"gregale add redis sessions --memory 256 --environment-key CACHE_URL",
				"gregale add redis sessions --app worker --no-save",
			}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to the linked app)", Value: "APP"},
				{Name: "environment-key", Short: "variable that gets the cache's URL (default REDIS_URL)", Value: "KEY"},
				{Name: "memory", Short: "data size in MB for a new cache, a multiple of 32 (default 128)", Value: "MB"},
				{Name: "eviction-policy", Short: "maxmemory policy for a new cache (default allkeys-lru)", Value: "POLICY"},
				{Name: "idle-timeout", Short: "seconds without traffic before a new cache parks (default 900)", Value: "SECONDS"},
				{Name: "no-save", Short: "create and bind only; leave gregale.yaml as it is"},
				{Name: "dry-run", Short: "show what would change without changing anything"},
			}},
			{Name: "datadog", Short: "Send the app's logs and deployment events to Datadog", Examples: []string{
				"DD_API_KEY=... gregale add datadog --app my-api --site eu1",
				"gregale add datadog --app my-api --dry-run",
				"gregale add datadog --app my-api --remove",
			}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to the linked app)", Value: "APP"},
				{Name: "site", Short: "Datadog site (default us1)", Value: "SITE", ClosedSet: []string{"ap1", "eu1", "us1", "us3", "us5"}},
				{Name: "api-key-env", Short: "environment variable holding the API key (default DD_API_KEY)", Value: "NAME"},
				{Name: "api-key-stdin", Short: "read the API key from stdin"},
				{Name: "dry-run", Short: "show the plan without changing anything"},
				{Name: "remove", Short: "remove the app's Datadog log drain and webhook"},
			}},
			{Name: "ai", Short: "Set up the AI gateway for an app in one step", Notes: []string{
				"Creates an AI integration for the provider, or reuses one of the same name or --integration, stores the key from an environment variable, stdin or a file, and binds it to the app.",
				"Sets GREGALE_AI_BASE_URL and, for OpenAI and Anthropic, the SDK's base URL and a placeholder key, so the app needs no code change. The app sees them on its next deploy or restart.",
			}, Examples: []string{
				"OPENAI_API_KEY=sk-... gregale add ai --app my-api --provider openai",
				"gregale add ai --app my-api --provider vertex --region us-central1 --key-file key.json",
				"gregale add ai --app my-api --provider azure_openai --origin https://my-resource.openai.azure.com --key-stdin",
			}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to the linked app)", Value: "APP"},
				{Name: "provider", Short: "AI provider", Req: true, Value: "PROVIDER", ClosedSet: []string{"openai", "anthropic", "gemini", "azure_openai", "bedrock", "vertex"}},
				{Name: "integration", Short: "existing AI integration to bind instead of creating one", Value: "ID"},
				{Name: "name", Short: "integration name (default the provider)", Value: "NAME"},
				{Name: "origin", Short: "provider origin, for Azure OpenAI or an OpenAI-compatible API", Value: "URL"},
				{Name: "region", Short: "provider region, for Bedrock and Vertex", Value: "REGION"},
				{Name: "key-env", Short: "environment variable holding the provider key (default the provider's usual one)", Value: "NAME"},
				{Name: "key-stdin", Short: "read the provider key from stdin"},
				{Name: "key-file", Short: "file holding the provider key, such as a Vertex service-account key", Value: "PATH"},
				{Name: "no-env", Short: "do not set the app's SDK settings"},
				{Name: "scope", Short: "environment scope for the app's SDK settings", Value: "SCOPE"},
			}},
		},
	},
	{
		Name: "bucket", DocSlug: "object-storage", Short: "Manage object storage buckets, objects, signed URLs and uploads",
		Subcommands: []cliSub{
			{Name: "list", Short: "List an app's object-storage buckets and their IDs", Positionals: []string{"[<app>]"}},
			{Name: "objects", Short: "Browse a bucket's current objects", Subcommands: []cliSub{
				{Name: "list", Short: "List a page of objects", Positionals: []string{"<app>", "<bucket-id>"}, Flags: []cliFlag{
					{Name: "prefix", Value: "PREFIX", Short: "key prefix"},
					{Name: "limit", Value: "N", Short: "page size (1 to 1000, default 100)"},
					{Name: "cursor", Value: "CURSOR", Short: "continuation cursor from the previous page"},
				}},
			}},
			{Name: "sync", Short: "Compare a local directory with a bucket", Subcommands: []cliSub{
				{Name: "plan", Short: "Preview changes for a directory transfer", Positionals: []string{"<app>", "<bucket-id>", "<directory>"}, FlagsAfterPositionals: true, Flags: []cliFlag{
					{Name: "direction", Value: "DIRECTION", Short: "sync direction (default push)", ClosedSet: []string{"push", "pull"}},
					{Name: "prefix", Value: "PREFIX", Short: "object key prefix"},
					{Name: "as-of", Value: "TIME", Short: "restore retained versions at an RFC 3339 cutoff"},
					{Name: "verify", Bool: true, Short: "compare equal-size files using remote SHA-256 metadata"},
					{Name: "out", Value: "PATH", Short: "save a new plan for apply"},
				}},
				{Name: "diff", Short: "Compare two saved pull plans offline", Positionals: []string{"<before.json>", "<after.json>"}},
				{Name: "preflight", Short: "Check whether a saved pull plan is ready", Positionals: []string{"<plan.json>"}, FlagsAfterPositionals: true, Flags: []cliFlag{
					{Name: "resume", Bool: true, Short: "verify completed files before checking pending downloads"},
					{Name: "publish-only", Bool: true, Short: "preview offline publication of verified staged downloads"},
					{Name: "check-destination", Bool: true, Short: "check pending restore paths for local conflicts"},
					{Name: "check-space", Bool: true, Short: "check destination paths and estimate available filesystem space"},
					{Name: "min-free-bytes", Value: "SIZE", Short: "check that this much filesystem space remains after restores"},
				}},
				{Name: "apply", Short: "Apply reviewed transfers from a saved plan", Positionals: []string{"<plan.json>"}, FlagsAfterPositionals: true, Flags: []cliFlag{
					{Name: "confirm", Bool: true, Req: true, Short: "apply the reviewed sync plan"},
					{Name: "plan-sha256", Value: "SHA256", Short: "require the reviewed plan's SHA-256 digest"},
					{Name: "resume", Bool: true, Short: "continue the saved sync run"},
					{Name: "publish-only", Bool: true, Short: "publish verified staged downloads offline"},
					{Name: "repair-missing", Bool: true, Short: "restore missing downloads using a checkpoint or receipt"},
					{Name: "receipt", Value: "PATH", Short: "use an exported restore receipt"},
					{Name: "directory", Value: "PATH", Short: "inspect a copied restore directory with --receipt"},
					{Name: "stage-changed", Value: "PATH", Short: "stage verified replacements for changed files in a separate directory"},
					{Name: "parallel", Value: "N", Short: "transfer up to N files at once (1 to 16, default 1)"},
					{Name: "max-staging-bytes", Value: "SIZE", Short: "limit temporary transfer data, for example 8GiB"},
					{Name: "min-free-bytes", Value: "SIZE", Short: "keep this much free space during restores"},
					{Name: "stream-multipart", Bool: true, Short: "stage one verified part at a time for multipart uploads"},
					{Name: "progress", Value: "MODE", Short: "live sync progress on stderr (off, plain or ndjson)", ClosedSet: []string{"off", "plain", "ndjson"}},
				}},
				{Name: "verify", Short: "Check restored files against local checkpoints or a receipt", Positionals: []string{"<plan.json>"}, FlagsAfterPositionals: true, Flags: []cliFlag{
					{Name: "export-receipt", Value: "PATH", Short: "save a new receipt after verifying the restore"},
					{Name: "receipt", Value: "PATH", Short: "verify against an exported restore receipt"},
					{Name: "directory", Value: "PATH", Short: "verify a copied restore directory with --receipt"},
				}},
				{Name: "review-candidates", Short: "Review staged recovery candidates offline", Positionals: []string{"<plan.json>"}, FlagsAfterPositionals: true, Flags: []cliFlag{
					{Name: "receipt", Value: "PATH", Req: true, Short: "check candidates against an exported restore receipt"},
					{Name: "directory", Value: "PATH", Short: "inspect a copied restore directory"},
					{Name: "candidates", Value: "PATH", Req: true, Short: "directory containing staged recovery candidates"},
					{Name: "out", Value: "PATH", Short: "save a new recovery review"},
				}},
				{Name: "apply-review", Short: "Apply reviewed recovery candidates and preserve displaced files", Positionals: []string{"<plan.json>"}, FlagsAfterPositionals: true, Flags: []cliFlag{
					{Name: "confirm", Bool: true, Req: true, Short: "apply the reviewed recovery candidates"},
					{Name: "receipt", Value: "PATH", Req: true, Short: "verify replacements against an exported restore receipt"},
					{Name: "review", Value: "PATH", Req: true, Short: "apply a saved recovery review"},
					{Name: "backup-directory", Value: "PATH", Req: true, Short: "keep displaced files in a separate backup directory"},
					{Name: "resume", Bool: true, Short: "continue the saved recovery apply run"},
				}},
				{Name: "rollback-review", Short: "Roll back completed recovery replacements and preserve displaced files", Positionals: []string{"<plan.json>"}, FlagsAfterPositionals: true, Flags: []cliFlag{
					{Name: "confirm", Bool: true, Req: true, Short: "roll back completed reviewed replacements"},
					{Name: "receipt", Value: "PATH", Req: true, Short: "check installed files against the original restore receipt"},
					{Name: "review", Value: "PATH", Req: true, Short: "use the saved recovery review from apply-review"},
					{Name: "backup-directory", Value: "PATH", Req: true, Short: "read the original files saved by apply-review"},
					{Name: "preserve-directory", Value: "PATH", Req: true, Short: "keep displaced replacements in a separate directory"},
					{Name: "resume", Bool: true, Short: "continue the saved recovery rollback run"},
				}},
				{Name: "recovery-status", Short: "Inspect recovery journals and verify files offline", Positionals: []string{"<plan.json>"}, FlagsAfterPositionals: true, Flags: []cliFlag{
					{Name: "receipt", Value: "PATH", Req: true, Short: "check files against the original restore receipt"},
					{Name: "review", Value: "PATH", Req: true, Short: "inspect the saved recovery review"},
					{Name: "backup-directory", Value: "PATH", Req: true, Short: "inspect the backup directory used by apply-review"},
					{Name: "preserve-directory", Value: "PATH", Short: "also inspect the rollback-review run for this directory"},
				}},
				{Name: "recovery-cleanup", Short: "Preview or remove redundant completed recovery staging links", Positionals: []string{"<plan.json>"}, FlagsAfterPositionals: true, Flags: []cliFlag{
					{Name: "receipt", Value: "PATH", Req: true, Short: "check files against the original restore receipt"},
					{Name: "review", Value: "PATH", Req: true, Short: "inspect the saved recovery review"},
					{Name: "backup-directory", Value: "PATH", Req: true, Short: "check the backup directory used by apply-review"},
					{Name: "preserve-directory", Value: "PATH", Short: "also check the rollback-review run for this directory"},
					{Name: "confirm", Bool: true, Short: "remove verified redundant staging links"},
				}},
			}},
			{Name: "delete", Short: "Delete an empty bucket (including retained versions)", Positionals: []string{"<app>", "<bucket-id>"}, Flags: []cliFlag{{Name: "yes", Short: "skip the typed confirmation (alias: --quiet)"}}},
			{Name: "uploads", Short: "Inspect owned multipart upload sessions and parts", Subcommands: []cliSub{
				{Name: "list", Short: "List multipart sessions", Positionals: []string{"<app>", "<bucket-id>"}, Flags: []cliFlag{{Name: "limit", Value: "N", Short: "page size (1..1000)"}, {Name: "cursor", Value: "ID", Short: "next page cursor"}}},
				{Name: "status", Short: "Inspect a multipart session returned by an upload", Positionals: []string{"<app>", "<bucket-id>", "<upload-id>"}},
				{Name: "parts", Short: "List uploaded multipart parts", Positionals: []string{"<app>", "<bucket-id>", "<upload-id>"}, Flags: []cliFlag{{Name: "limit", Value: "N", Short: "page size (1..1000)"}, {Name: "part-number-marker", Value: "N", Short: "last part from the previous page"}}},
				{Name: "abort", Short: "Abort an unfinished multipart session, freeing the bucket it holds", Positionals: []string{"<app>", "<bucket-id>", "<upload-id>"}},
			}},
			{Name: "upload", Short: "Upload a file with resumable multipart transfers", Positionals: []string{"<app>", "<bucket-id>", "<key>", "<file>"}, Flags: []cliFlag{{Name: "content-type", Value: "TYPE", Short: "object MIME type"}, {Name: "if-match", Value: "ETAG", Short: "replace a matching object on supported buckets"}, {Name: "if-none-match", Value: "*", Short: "create only if absent on supported buckets"}, {Name: "checksum", Value: "sha256", Short: "verify multipart uploads using SHA-256 on supported buckets"}, {Name: "parallel", Value: "N", Short: "upload multipart parts concurrently (1 to 16, default 1)"}, {Name: "resume", Value: "UPLOAD-ID", Short: "resume a multipart upload from its local checkpoint"}, {Name: "timeout", Value: "DURATION", Short: "transfer deadline (default 30m)"}}},
			{Name: "sign", Short: "Mint a short-lived signed URL to download or upload one object", Positionals: []string{"<app>", "<bucket-id>", "<key>"}, Flags: []cliFlag{
				{Name: "method", Value: "METHOD", Short: "GET to download (default), PUT to upload", ClosedSet: []string{"GET", "PUT"}},
				{Name: "expires", Value: "DURATION", Short: "URL lifetime, at most 15m (default 5m)"},
				{Name: "size-bytes", Value: "N", Short: "exact upload size; required with --method PUT"},
				{Name: "content-type", Value: "TYPE", Short: "upload content type"},
			}, Notes: []string{"Send the URL with exactly the printed headers and no Gregale credentials; it needs no S3 SDK.", "A PUT URL writes once, and each URL reserves storage when issued, so do not retry signing automatically."},
				Examples: []string{"gregale bucket sign my-api 4f2c… v1/stream/segment.gz --expires 15m", "gregale bucket sign my-api 4f2c… avatars/42.png --method PUT --size-bytes 18231 --content-type image/png"}},
			{Name: "download", Short: "Download an object to a file after a complete transfer", Positionals: []string{"<app>", "<bucket-id>", "<key>", "<file>"}, Flags: []cliFlag{{Name: "version-id", Value: "VERSION", Short: "download this owned immutable version"}, {Name: "parallel", Value: "N", Short: "verify and download up to N multipart parts concurrently (1-16)"}, {Name: "resume", Short: "save and resume a parallel download after interruption"}, {Name: "force", Short: "replace destination after a complete transfer"}, {Name: "timeout", Value: "DURATION", Short: "transfer deadline (default 30m)"}}},
			{Name: "versions", Short: "Browse retained object versions and delete markers", Subcommands: []cliSub{
				{Name: "list", Short: "List a page of owned public versions", Positionals: []string{"<app>", "<bucket-id>"}, Flags: []cliFlag{
					{Name: "prefix", Value: "PREFIX", Short: "key prefix"}, {Name: "delimiter", Value: "DELIMITER", Short: "group matching keys"}, {Name: "limit", Value: "N", Short: "maximum items and prefixes (1-1000)"}, {Name: "key-marker", Value: "KEY", Short: "continuation key from the previous page"}, {Name: "version-id-marker", Value: "VERSION", Short: "public continuation version from the previous page"},
				}},
			}},
			{Name: "copy-sources", Short: "Manage copy-only owned source grants", Subcommands: []cliSub{
				{Name: "list", Short: "List source grants for a destination credential", Positionals: []string{"<app>", "<bucket-id>", "<credential-id>"}},
				{Name: "grant", Short: "Allow copying an owned source bucket or prefix", Positionals: []string{"<app>", "<bucket-id>", "<credential-id>", "<source-bucket-id>", "[prefix]"}},
				{Name: "revoke", Short: "Prevent new copy dispatch from a source", Positionals: []string{"<app>", "<bucket-id>", "<credential-id>", "<source-bucket-id>"}},
			}}, {Name: "encryption-keys", Short: "List owned encryption capabilities and key references", Positionals: []string{"<app>", "<bucket-id>"}},
			{Name: "encryption", Short: "Inspect or configure verified bucket encryption defaults", Subcommands: []cliSub{
				{Name: "status", Aliases: []string{"get"}, Short: "Show durable encryption progress", Positionals: []string{"<app>", "<bucket-id>"}},
				{Name: "clear", Short: "Remove the default for new writes", Positionals: []string{"<app>", "<bucket-id>"}},
				{Name: "AES256", Short: "Set provider AES256 encryption", Positionals: []string{"<app>", "<bucket-id>"}},
				{Name: "aws:kms", Short: "Set owned KMS encryption", Positionals: []string{"<app>", "<bucket-id>", "<owned-key-ref>", "[bucket-key-enabled]"}},
				{Name: "aws:kms:dsse", Short: "Set owned dual-layer KMS encryption", Positionals: []string{"<app>", "<bucket-id>", "<owned-key-ref>"}},
			}}, {Name: "object-lock", Short: "Inspect permanent Object Lock and configure retention defaults", Subcommands: []cliSub{
				{Name: "status", Aliases: []string{"get"}, Short: "Show durable Object Lock progress", Positionals: []string{"<app>", "<bucket-id>"}},
				{Name: "capabilities", Short: "Show enrolled bucket lock capabilities", Positionals: []string{"<app>", "<bucket-id>"}},
				{Name: "enable", Short: "Permanently enable Object Lock without defaults", Positionals: []string{"<app>", "<bucket-id>"}},
				{Name: "clear-default", Short: "Clear future defaults while keeping Object Lock enabled", Positionals: []string{"<app>", "<bucket-id>"}},
				{Name: "GOVERNANCE", Short: "Set governance defaults", Positionals: []string{"<app>", "<bucket-id>"}, Flags: objectLockCLIFlags()},
				{Name: "COMPLIANCE", Short: "Set compliance defaults", Positionals: []string{"<app>", "<bucket-id>"}, Flags: objectLockCLIFlags()},
			}}, {Name: "protection", Short: "Manage exact version retention and legal holds", Subcommands: []cliSub{
				{Name: "status", Short: "Inspect a durable protection operation", Positionals: []string{"<app>", "<bucket-id>", "<operation-id>"}},
				{Name: "retention", Short: "Read, set or clear fixed retention", Positionals: []string{"<app>", "<bucket-id>", "<key>", "<version-id>", "[clear operation-id | GOVERNANCE|COMPLIANCE retain-until operation-id]"}},
				{Name: "legal-hold", Short: "Read or change an independent legal hold", Positionals: []string{"<app>", "<bucket-id>", "<key>", "<version-id>", "[ON|OFF operation-id]"}},
				{Name: "event-hold", Short: "Set or release event retention for an exact version", Positionals: []string{"<app>", "<bucket-id>", "<key>", "<version-id>", "<GOVERNANCE|COMPLIANCE>", "<ON|OFF>", "[days|years duration]", "[--retain-until timestamp]", "<operation-id>"}},
			}}, {Name: "reconcile", Short: "Start, inspect or cancel a fenced capacity inventory", Subcommands: []cliSub{
				{Name: "start", Short: "Pause writes and request capacity reconciliation", Positionals: []string{"<app>", "<bucket-id>"}},
				{Name: "status", Short: "Show reconciliation progress and reclaimed capacity", Positionals: []string{"<app>", "<bucket-id>", "<job-id>"}},
				{Name: "cancel", Short: "Cancel reconciliation and resume writes", Positionals: []string{"<app>", "<bucket-id>", "<job-id>"}},
			}}, {Name: "writes", Short: "Inspect tracked writes and await recovery", Subcommands: []cliSub{
				{Name: "list", Short: "List pending writes or recent completed and failed receipts", Positionals: []string{"<app>", "<bucket-id>"}, Flags: []cliFlag{
					{Name: "status", Short: "pending (default), completed, failed or all", Value: "STATUS"},
					{Name: "limit", Short: "page size (default 50, maximum 100)", Value: "N"},
					{Name: "cursor", Short: "next page cursor", Value: "TOKEN"},
				}},
				{Name: "status", Short: "Read a tracked write receipt", Positionals: []string{"<app>", "<bucket-id>", "<receipt-id>"}},
				{Name: "wait", Short: "Poll until completed or failed; pending timeout retains the receipt", Positionals: []string{"<app>", "<bucket-id>", "<receipt-id>"}, Flags: []cliFlag{
					{Name: "timeout", Short: "maximum wait (default 5m)", Value: "DURATION"},
					{Name: "poll-interval", Short: "time between reads (default 5s, minimum 1s)", Value: "DURATION"},
				}},
			}}, {Name: "tags", Short: "Read, replace or clear tags on current or selected data", Subcommands: []cliSub{
				{Name: "get", Short: "Read object tags", Positionals: []string{"<app>", "<bucket-id>", "<key>", "[version-id|null]"}},
				{Name: "set", Short: "Replace the complete tag set", Positionals: []string{"<app>", "<bucket-id>", "<key>", "<URL-encoded-tags>", "[version-id|null]"}},
				{Name: "clear", Short: "Remove all object tags", Positionals: []string{"<app>", "<bucket-id>", "<key>", "[version-id|null]"}},
			}}, {Name: "purge", Short: "Delete every object in a bucket or under a prefix", Positionals: []string{"<app>", "<bucket>"}, Notes: []string{"Without --yes it counts the objects and deletes nothing."}, Examples: []string{"gregale bucket purge my-api uploads --yes", "gregale bucket purge my-api uploads --prefix tmp/ --yes"}, Flags: []cliFlag{{Name: "prefix", Short: "only delete objects whose key starts with PREFIX", Value: "PREFIX"}, {Name: "yes", Bool: true, Short: "delete; without it the command counts what would go"}}}, {Name: "deletions", Short: "Create or inspect durable object deletions", Subcommands: []cliSub{
				{Name: "start", Short: "Delete current data or an owned version; retry with the same UUID", Positionals: []string{"<app>", "<bucket-id>", "<key>", "<request-uuid>", "[version-id|null]"}},
				{Name: "status", Short: "Show a persisted deletion receipt", Positionals: []string{"<app>", "<bucket-id>", "<request-id>"}},
			}}, {Name: "version-delete", Short: "Permanently delete an owned immutable version or marker", Positionals: []string{"<app>", "<bucket-id>", "<key>", "<version-id>"}},
			{Name: "notifications", Short: "Manage bucket event notifications", Subcommands: []cliSub{
				{Name: "get", Short: "Read notification rules", Positionals: []string{"<app>", "<bucket-id>"}},
				{Name: "set", Short: "Replace rules from a JSON file or stdin", Positionals: []string{"<app>", "<bucket-id>", "<JSON-file|->"}},
				{Name: "clear", Short: "Remove notification rules", Positionals: []string{"<app>", "<bucket-id>"}},
			}}, {Name: "lifecycle", Short: "Manage lifecycle rules and discovery progress", Subcommands: []cliSub{
				{Name: "get", Short: "Read the complete lifecycle policy", Positionals: []string{"<app>", "<bucket-id>"}},
				{Name: "set", Short: "Replace rules from a JSON file or stdin", Positionals: []string{"<app>", "<bucket-id>", "<JSON-file|->"}},
				{Name: "clear", Short: "Remove rules; admitted cleanup continues", Positionals: []string{"<app>", "<bucket-id>"}},
				{Name: "scan", Short: "Start or resume due discovery", Positionals: []string{"<app>", "<bucket-id>"}},
				{Name: "status", Short: "Read discovery progress", Positionals: []string{"<app>", "<bucket-id>", "<scan-id>"}},
			}},
			{Name: "cors", Short: "Let browsers on your sites use the bucket's signed URLs", Subcommands: []cliSub{
				{Name: "get", Short: "Read the bucket's CORS rules", Positionals: []string{"<app>", "<bucket-id>"}},
				{Name: "set", Short: "Replace rules from a JSON file or stdin", Positionals: []string{"<app>", "<bucket-id>", "<JSON-file|->"}},
				{Name: "clear", Short: "Remove the rules; console origins stay allowed", Positionals: []string{"<app>", "<bucket-id>"}},
			}},
			{Name: "versioning", Short: "Inspect or configure bucket versioning", Subcommands: []cliSub{
				{Name: "status", Short: "Show durable versioning progress", Positionals: []string{"<app>", "<bucket-id>"}},
				{Name: "enable", Short: "Enable retained versions", Positionals: []string{"<app>", "<bucket-id>"}},
				{Name: "suspend", Short: "Suspend versioning while retaining older versions", Positionals: []string{"<app>", "<bucket-id>"}},
			}}},
	},
	{
		Name:        "bindings",
		DocSlug:     "bindings",
		Short:       "Inspect an app's resource bindings and credential rotation",
		Positionals: []string{"<app>"},
		Flags: []cliFlag{
			{Name: "deployment", Value: "ID|vN", Short: "inspect exact deployment service bindings, including frozen environment routes"},
			{Name: "require-complete", Short: "fail if binding metadata, verification, runtime freshness or refresh progress is incomplete"},
			{Name: "scope", Value: "SCOPE", Short: "filter resource bindings by environment scope; app-wide bindings remain included"},
		},
		Subcommands: []cliSub{
			{Name: "release-policy", Short: "Require fresh binding evidence for traffic increases in a scope", Subcommands: []cliSub{
				{Name: "get", Short: "Read the stored release policy", Positionals: []string{"<app>"}, Flags: []cliFlag{{Name: "scope", Value: "SCOPE", Short: "deployment scope (default default)"}}},
				{Name: "set", Short: "Replace the release policy using its current revision", Positionals: []string{"<app>"}, Flags: []cliFlag{
					{Name: "scope", Value: "SCOPE", Short: "deployment scope (default default)"},
					{Name: "mode", Value: "off|enforce", Short: "disable or enable enforcement"},
					{Name: "require-verification", Short: "alias for --mode enforce"},
					{Name: "max-age", Value: "DURATION", Short: "maximum verification age (default 10m; 1s to 24h)"},
					{Name: "require-application-ack", Short: "require current application acknowledgements"},
					{Name: "object-storage-require", Value: "PREFIX=read|write|read_write", Short: "require storage operations (repeatable; replaces all storage requirements)"},
					{Name: "object-storage-probe", Value: "PREFIX=FILE", Short: "require the exact restored object from a checked probe file (repeatable)"},
					{Name: "environment-object-storage-probe", Value: "PREFIX=FILE", Short: "approve a checked restore probe for managed environment qualification (repeatable)"},
					{Name: "clear-object-storage-requirements", Short: "explicitly remove all storage operation requirements"},
					{Name: "queue-require", Value: "NAME=consumer_readiness", Short: "require push queue readiness (repeatable; connectivity remains partial)"},
					{Name: "clear-queue-requirements", Short: "explicitly remove all queue readiness requirements"},
					{Name: "expected-revision", Value: "N", Req: true, Short: "current policy revision; use 0 initially"},
					{Name: "reason", Value: "TEXT", Short: "update reason; required when disabling enforcement"},
				}, Examples: []string{"gregale app binding release-policy set public-api --scope production --require-verification --max-age 10m --expected-revision 0"}},
			}},
			{Name: "service", Short: "Configure standalone service bindings", Subcommands: []cliSub{
				{Name: "explain", Short: "Explain service authorization, optionally for one deployment", Notes: []string{"Exits 0 when allowed, 1 when denied, and 2 when indeterminate or on error."}, Positionals: []string{"<caller>", "<target>"}, Flags: []cliFlag{{Name: "deployment", Value: "ID", Short: "exact caller deployment UUID; use server routing and effective policy"}, {Name: "scope", Value: "ENV", Short: "assert deployment environment; requires --deployment"}, {Name: "method", Value: "METHOD", Short: "HTTP method (default GET)"}, {Name: "path", Value: "PATH", Short: "origin-form request path (default /)"}}},
				{Name: "export", Short: "Export live service settings as a reusable policy", Positionals: []string{"<app>"}, Flags: []cliFlag{{Name: "out", Value: "PATH", Short: "write to a new private file (default stdout)"}}},
				{Name: "check", Short: "Compare live settings with a policy; exits 0 match, 1 drift, 2 error", Positionals: []string{"<app>"}, Flags: []cliFlag{{Name: "file", Value: "PATH", Req: true, Short: "JSON service binding settings policy"}}},
				{Name: "configure", Short: "Patch service targets, permissions, reliability and URL transport", Positionals: []string{"<app>"}, Flags: []cliFlag{{Name: "plan-out", Value: "PATH", Short: "save a reviewed plan without changes; destination must be new"}, {Name: "file", Value: "PATH", Req: true, Short: "JSON service binding settings patch"}, {Name: "dry-run", Bool: true, Short: "show current and proposed binding settings without changes"}}, Examples: []string{"gregale app binding service configure public-api --file policy.json --dry-run"}},
				{Name: "apply", Short: "Apply a saved service binding plan if reviewed settings are unchanged", Positionals: []string{"<app>"}, Flags: []cliFlag{{Name: "plan", Value: "PATH", Req: true, Short: "saved service binding plan"}}},
			}},
			{Name: "probe-policy", Short: "Configure or remove an outbound integration probe", Positionals: []string{"<integration-id>"}, Flags: []cliFlag{{Name: "path", Value: "PATH", Short: "provider path declared safe to probe"}, {Name: "method", Value: "METHOD", Short: "GET or HEAD (default GET)"}, {Name: "expect-status", Value: "STATUS", Short: "expected successful response status (default 200)"}, {Name: "delete", Short: "remove probe configuration"}}, Examples: []string{"gregale app binding probe-policy set INTEGRATION_ID --path /health --method GET --expect-status 200"}},
			{
				Name:        "check",
				Short:       "Evaluate recorded binding evidence and runtime freshness for CI",
				Positionals: []string{"[<app>]"},
				Flags: []cliFlag{
					{Name: "interactive", Bool: true, Short: "choose a live deployment and readiness options"},
					{Name: "app", Value: "SLUG", Short: "app slug (linked app or picker in interactive mode)"},
					{Name: "scope", Value: "SCOPE", Short: "require the selected deployment to use this scope (default its current scope)"},
					{Name: "max-verification-age", Value: "DURATION", Short: "maximum age of passed probe evidence (default 10m)"},
					{Name: "deployment", Value: "ID|vN", Short: "exact live deployment whose evidence must pass, including zero-traffic candidates"},
					{Name: "allow-unsupported", Short: "waive connectivity coverage for active queue and outbound bindings"},
					{Name: "require-application-ack", Short: "require current PostgreSQL/object-storage application acknowledgements"},
					{Name: "release-policy", Short: "apply stored scope requirements and confirm the policy after every inventory evaluation (read-only)"},
					{Name: "object-storage-require", Value: "PREFIX=read|write|read_write", Short: "require recorded storage operation evidence (repeatable; no writes)"},
					{Name: "queue-require", Value: "NAME=consumer_readiness", Short: "require recorded push queue readiness (repeatable; connectivity remains partial)"},
					{Name: "require-bindings", Short: "fail when no active binding is in scope (default: warn and pass)"},
					{Name: "ignore-manifest", Short: "do not require the databases ./gregale.yaml declares for the app"},
					{Name: "wait", Short: "poll read-only inventory while probes, refreshes or application acknowledgements are pending"},
					{Name: "timeout", Value: "DURATION", Short: "maximum waiting or policy-aware preflight time (default 5m)"},
					{Name: "poll-interval", Value: "DURATION", Short: "inventory polling interval with --wait (default 1s)"},
				}, Examples: []string{"gregale app binding check --app my-api --interactive", "gregale app binding check my-api --max-verification-age 10m --json", "gregale app binding check my-api --scope production", "gregale app binding check my-api --release v12 --release-policy --wait --json", "gregale app binding check my-api --release v12 --max-verification-age 10m --json"},
			},
			{
				Name:  "object-storage",
				Short: "Manage app-to-bucket compute bindings",
				Subcommands: []cliSub{
					{Name: "list", Short: "List safe binding metadata", Positionals: []string{"<app>", "<bucket>"}, Examples: []string{"gregale app binding object-storage list my-api assets"}},
					{Name: "rotate", Short: "Rotate a binding credential and optionally wait for retirement", Positionals: []string{"<app>", "<bucket>", "<binding-id>"}, Flags: []cliFlag{
						{Name: "wait", Short: "wait for the previous credential to retire"},
						{Name: "wait-timeout", Short: "maximum time to wait for rotation (default 5m)", Value: "DURATION"},
						{Name: "poll-interval", Short: "status polling interval while waiting (default 1s)", Value: "DURATION"},
					}, Examples: []string{"gregale app binding object-storage rotate my-api assets BINDING_ID --wait"}},
					{Name: "revoke", Short: "Revoke a binding credential", Positionals: []string{"<app>", "<bucket>", "<binding-id>"}, Examples: []string{"gregale app binding object-storage revoke my-api assets BINDING_ID"}},
				},
			},
			{Name: "verification-runs", Short: "Inspect, resume or cancel a durable binding verification run", Subcommands: []cliSub{
				{Name: "list", Short: "List retained receipt summaries without requalifying evidence", Positionals: []string{"<app>"}, Flags: []cliFlag{{Name: "limit", Value: "N", Short: "page size (default 20; range 1–100)"}, {Name: "cursor", Value: "CURSOR", Short: "next page cursor; reuse filters"}, {Name: "deployment", Value: "UUID", Short: "exact deployment filter"}, {Name: "status", Value: "STATUS", Short: "stored state or observed expiry"}, {Name: "scope", Value: "SCOPE", Short: "deployment scope"}, {Name: "include-members", Short: "include graph members with root linkage"}}},
				{Name: "diagnostics", Short: "Explain blockers, public changes and recovery actions", Positionals: []string{"<app>", "<run-id>"}},
				{Name: "status", Short: "Read the original plan and current resource progress", Positionals: []string{"<app>", "<run-id>"}},
				{Name: "resume", Short: "Continue the original review without renewing deadlines", Positionals: []string{"<app>", "<run-id>"}, Flags: []cliFlag{{Name: "progress", Value: "MODE", Short: "durable stderr progress: auto, plain, ndjson or off"}, {Name: "status-read-retries", Value: "N", Short: "transient durable status GET retries (default 3; range 0–8)"}, {Name: "concurrency", Value: "N", Short: "concurrent probe limit (default 2; range 1–8)"}, {Name: "poll-interval", Value: "DURATION", Short: "probe polling interval"}, {Name: "wait-timeout", Value: "DURATION", Short: "wait budget bounded by the original deadline"}}},
				{Name: "cancel", Short: "Block new admission and cancel unfinished owned work", Positionals: []string{"<app>", "<run-id>"}},
			}},

			{
				Name:        "verify",
				Short:       "Check a private route or test a PostgreSQL or storage binding",
				Positionals: []string{"<app>", "[<service>]"},
				Flags: []cliFlag{
					{Name: "all", Short: "verify services, PostgreSQL, storage, outbound and eligible queues (publication opt-in)"},
					{Name: "require-complete", Short: "with --all, fail unless every eligible binding is checked and passes"},
					{Name: "release-policy", Short: "reuse current evidence, verify required bindings and wait for policy-aware preflight"},
					{Name: "durable", Short: "persist a single-app release-policy verification receipt"},
					{Name: "run-id", Value: "UUID", Short: "caller-selected durable run identity for recovery"},
					{Name: "progress", Value: "MODE", Short: "durable stderr progress: auto, plain, ndjson or off"}, {Name: "status-read-retries", Value: "N", Short: "transient durable status GET retries (default 3; range 0–8)"}, {Name: "concurrency", Value: "N", Short: "release-policy probe limit (default 2; range 1–8)"},
					{Name: "dry-run", Short: "preview --all or --release-policy probes and required consent without creating tasks or messages"},
					{Name: "postgres", Short: "verify one managed PostgreSQL binding by environment key", Value: "ENVIRONMENT_KEY"},
					{Name: "outbound", Short: "verify a configured outbound integration by UUID", Value: "INTEGRATION_ID"},
					{Name: "object-storage", Short: "verify one object-storage binding by environment prefix (read access only)", Value: "PREFIX"},
					{Name: "probe-file", Value: "FILE", Short: "read the exact restored object from a checked probe file"},
					{Name: "object-key", Value: "KEY", Short: "read this exact restored object from the selected deployment"},
					{Name: "expected-sha256", Value: "BASE64", Short: "Base64 SHA-256 from the snapshot manifest"},
					{Name: "expected-bucket", Value: "BUCKET", Short: "expected restored bucket name"},
					{Name: "expected-endpoint", Value: "URL", Short: "expected HTTPS endpoint of the restored bucket"},
					{Name: "expected-region", Value: "REGION", Short: "expected signing region of the restored bucket (default us-east-1)"},
					{Name: "queue", Value: "BINDING", Short: "verify a safe push queue message on the exact deployment"},
					{Name: "queue-publish", Short: "consent to safe queue messages; --all also requires --deployment"},
					{Name: "object-storage-write", Short: "opt into storage upload and cleanup (plus download for read/write); --all requires --deployment"},
					{Name: "object-storage-probe", Value: "PREFIX=FILE", Short: "use a checked restore probe in a durable release-policy run (repeatable)"},
					{Name: "deployment", Value: "ID|vN", Short: "exact live deployment to verify, including zero-traffic candidates"},
					{Name: "poll-interval", Short: "status polling interval while the canary runs", Value: "D"},
					{Name: "wait-timeout", Short: "maximum time to wait for canaries; bounds the entire --release-policy workflow", Value: "D"},
				}, Examples: []string{"gregale app binding verify my-api billing", "gregale app binding verify my-api --all", "gregale app binding verify my-api --release v12 --all", "gregale app binding verify my-api --all --release v12 --dry-run --json", "gregale app binding verify my-api --postgres DATABASE_URL", "gregale app binding verify my-api --object-storage GREGALE_S3_ASSETS", "gregale app binding verify my-api --release v12 --release-policy --dry-run --json", "gregale app binding verify my-api --release v12 --release-policy --object-storage-write --json"},
			},
			{
				Name:        "smoke",
				Short:       "Invoke a path on one live deployment over the private binding",
				Positionals: []string{"<app>", "<service>"},
				Flags: []cliFlag{
					{Name: "target-deployment", Short: "exact live target deployment UUID to invoke (or use --deployment)", Value: "ID"},
					{Name: "deployment", Short: "alias for --target-deployment", Value: "ID"},
					{Name: "caller-deployment", Short: "exact live caller deployment, including zero-traffic candidates", Value: "ID|vN"},
					{Name: "path", Short: "absolute path on the target service", Req: true, Value: "PATH"},
					{Name: "expect-status", Short: "require this exact HTTP status; default accepts any 2xx response", Value: "CODE"},
					{Name: "poll-interval", Short: "status polling interval while the smoke task runs", Value: "D"},
					{Name: "wait-timeout", Short: "maximum time to wait for the smoke task", Value: "D"},
				}, Examples: []string{"gregale app binding call public-api billing --caller-deployment v12 --target-deployment TARGET_UUID --path /ready --expect-status 200"},
			},
		},
	},
	{
		Name:      "capabilities",
		DocSlug:   "capabilities",
		Short:     "Show feature maturity, plan availability and early access",
		HelpNotes: []string{"Signed in, the list ends with early-access features you can join or have joined; join one with `gregale feature join <key>`."},
		Examples:  []string{"gregale feature list", "gregale feature list --early-access", "gregale feature list --early-access --org acme"},
		Flags: []cliFlag{
			{Name: "early-access", Short: "list only early-access features you can join or have joined", Bool: true},
			{Name: "org", Short: "with --early-access, list the organization's early access", Value: "SLUG"},
		},
	},
	{
		Name:    "ai",
		DocSlug: "ai",
		Short:   "Configure the AI gateway: providers, cost caps, guardrails and usage",
		Examples: []string{
			"gregale ai policy <integration-id> --provider anthropic --daily-tokens 2000000 --daily-cost 25 --request-log on",
			"gregale ai guardrails <integration-id> --app my-api --rpm 60 --models 'gpt-4o-mini,o3*' --max-output-tokens 2048",
			"gregale ai prices set <integration-id> --price model=gpt-4o-mini,input=0.15,cached=0.075,output=0.60",
			"gregale ai usage <integration-id> --date 2026-10-11",
			"gregale ai policy <integration-id> --user-daily-tokens 200000 --user-daily-cost 2",
			"gregale ai users <integration-id> --limit 20",
			"gregale ai users export <integration-id> --since 2026-10-01 > ai-users.csv",
			"gregale ai catalog openai --model gpt-4o-mini",
			"gregale ai routes create --name chat --format openai --target <openai-id> --target <anthropic-id>:claude-sonnet-4",
			"gregale ai routes canary <route-id> --position 2 --percent 10 --max-latency-increase 50",
			"gregale ai routes set <route-id> --target <openai-id> --target <anthropic-id>:claude-sonnet-4-5 --strategy latency",
			"gregale ai content-policy <integration-id> --moderation block --moderation-kind classifier --moderation-integration <id> --moderation-model gpt-5-nano --moderation-categories prompt_injection,harassment",
			"printf '%s\\n' \"$SECOND_KEY\" | gregale ai keys add <integration-id> --label second --from-stdin",
			"gregale ai logs <integration-id> --limit 20",
			"gregale ai tags <integration-id> --key feature",
			"gregale ai tags export <integration-id> --since 2026-10-01 --until 2026-10-31 --key customer > ai-tags.csv",
			"gregale ai tag-limits <integration-id> --set feature=search:20",
			"gregale ai traces <integration-id> --limit 20",
			"gregale ai traces <integration-id> <trace-id>",
			"gregale ai policy <integration-id> --trace-max-calls 50 --trace-max-cost 2 --trace-max-repeated-tool-calls 3",
			"gregale ai policy <integration-id> --request-log-content on --online-eval-percent 5 --online-eval-judge <openai-id> --online-eval-model gpt-5-mini --quality-alerts on",
			"gregale ai policy <integration-id> --semantic-cache on --semantic-embedding-integration <openai-id> --semantic-embedding-model text-embedding-3-small",
			"gregale ai feedback <integration-id> <call-id> --bad --label wrong_answer",
			"gregale ai quality-alert list <integration-id>",
			"gregale ai logs show <integration-id> <request-id>",
			"gregale ai content-policy <integration-id> --email redact --secrets block --block-term 'Project Falcon'",
			"gregale ai content-policy <integration-id> --response-email redact --response-secrets block --response-terms block --response-moderation flag",
			"gregale ai replay <integration-id> <request-id> --target <anthropic-id>:claude-sonnet-4-5 --target <openai-id>:gpt-4o-mini",
			"gregale ai evaluate <route-id> --position 2 --judge <openai-id> --judge-model gpt-5 --canary-percent 10",
			"gregale ai tokens create --app my-api --name laptop --expires-in-hours 24",
		},
		Subcommands: []cliSub{
			{Name: "policy", Short: "Set the AI provider and token or cost limits", Notes: []string{"Flags you omit keep their values."}, Positionals: []string{"<integration-id>"}, Flags: []cliFlag{
				{Name: "provider", Short: "AI provider", Value: "PROVIDER", ClosedSet: []string{"openai", "anthropic", "gemini", "azure_openai", "bedrock", "vertex", "off"}},
				{Name: "daily-tokens", Short: "UTC-day input+output token limit, or none", Value: "N"},
				{Name: "daily-cost", Short: "UTC-day cost limit in USD, or none", Value: "USD"},
				{Name: "monthly-cost", Short: "calendar-month cost limit in USD, or none", Value: "USD"},
				{Name: "request-log", Short: "log per-call metadata for 7 days", Value: "on|off", ClosedSet: []string{"on", "off"}},
				{Name: "request-log-content", Short: "also keep the first 32 KiB of each logged call's bodies for 3 days", Value: "on|off", ClosedSet: []string{"on", "off"}},
				{Name: "user-daily-tokens", Short: "each end user's UTC-day token limit (X-Gregale-AI-User), or none", Value: "N"},
				{Name: "user-daily-cost", Short: "each end user's UTC-day cost limit in USD, or none", Value: "USD"},
				{Name: "log-export", Short: "send each app call's metadata to the app's log drains", Value: "on|off", ClosedSet: []string{"on", "off"}},
				{Name: "allow-unmetered", Short: "let through calls the gateway cannot meter (realtime client secrets, vector stores, fine-tuning), outside the caps", Value: "on|off", ClosedSet: []string{"on", "off"}},
				{Name: "prompt-cache", Short: "add prompt-cache breakpoints to Claude requests that carry none: after a repeated system prompt or tools, and after a continuing conversation", Value: "on|off", ClosedSet: []string{"on", "off"}},
				{Name: "trace-max-calls", Short: "calls each AI trace (X-Gregale-AI-Trace or traceparent) may make, or none", Value: "N"},
				{Name: "trace-max-cost", Short: "cost each AI trace may reach in USD, or none", Value: "USD"},
				{Name: "trace-max-repeated-tool-calls", Short: "consecutive calls of a trace that may request the same tools with the same arguments, or none", Value: "N"},
				{Name: "online-eval-percent", Short: "share of answered app calls a judge model scores from 1 to 5 (needs --request-log-content on), or none", Value: "N"},
				{Name: "online-eval-judge", Short: "the AI integration that runs the judge model", Value: "ID"},
				{Name: "online-eval-model", Short: "the judge model", Value: "MODEL"},
				{Name: "online-eval-rubric", Short: "what a good answer does for this app, up to 1,000 bytes, or none", Value: "TEXT"},
				{Name: "quality-alerts", Short: "alert bound apps when a model's quality drifts from its previous 7 days", Value: "on|off", ClosedSet: []string{"on", "off"}},
				{Name: "semantic-cache", Short: "answer calls whose last user turn means the same as a cached call's (Pro and Scale; needs the response cache)", Value: "on|off", ClosedSet: []string{"on", "off"}},
				{Name: "semantic-threshold", Short: "cosine similarity a semantic hit needs, 0.85 to 0.99 (default 0.95)", Value: "N"},
				{Name: "semantic-embedding-integration", Short: "the OpenAI or Gemini integration that embeds calls on its own key", Value: "ID"},
				{Name: "semantic-embedding-model", Short: "the embedding model, for example text-embedding-3-small", Value: "MODEL"},
				{Name: "semantic-share-users", Short: "let different end users (X-Gregale-AI-User) share answers", Value: "on|off", ClosedSet: []string{"on", "off"}},
			}},
			{Name: "content-policy", Short: "Show or set content guardrails for requests and responses", Notes: []string{"Redacts or blocks e-mail, cards, IBANs and secrets, and blocks terms. Flags you omit keep their values."}, Positionals: []string{"<integration-id>"}, Flags: []cliFlag{
				{Name: "email", Short: "e-mail addresses", Value: "ACTION", ClosedSet: []string{"off", "redact", "block"}},
				{Name: "payment-card", Short: "payment card numbers", Value: "ACTION", ClosedSet: []string{"off", "redact", "block"}},
				{Name: "iban", Short: "IBANs", Value: "ACTION", ClosedSet: []string{"off", "redact", "block"}},
				{Name: "secrets", Short: "API keys, tokens and private keys", Value: "ACTION", ClosedSet: []string{"off", "redact", "block"}},
				{Name: "block-term", Short: "block requests containing this term, ignoring case (repeat)", Value: "TERM"},
				{Name: "clear-terms", Short: "remove every blocked term first", Bool: true},
				{Name: "moderation", Short: "check requests with a model: off, flag or block", Value: "ACTION", ClosedSet: []string{"off", "flag", "block"}},
				{Name: "moderation-kind", Short: "openai_moderation or classifier", Value: "KIND", ClosedSet: []string{"openai_moderation", "classifier"}},
				{Name: "moderation-integration", Short: "the AI integration that runs the check", Value: "ID"},
				{Name: "moderation-model", Short: "the check's model (required for classifier)", Value: "MODEL"},
				{Name: "moderation-categories", Short: "comma-separated categories to check", Value: "LIST"},
				{Name: "moderation-on-error", Short: "when the check fails", Value: "allow|block", ClosedSet: []string{"allow", "block"}},
				{Name: "response-email", Short: "e-mail addresses in responses", Value: "ACTION", ClosedSet: []string{"off", "redact", "block"}},
				{Name: "response-payment-card", Short: "payment card numbers in responses", Value: "ACTION", ClosedSet: []string{"off", "redact", "block"}},
				{Name: "response-iban", Short: "IBANs in responses", Value: "ACTION", ClosedSet: []string{"off", "redact", "block"}},
				{Name: "response-secrets", Short: "API keys, tokens and private keys in responses", Value: "ACTION", ClosedSet: []string{"off", "redact", "block"}},
				{Name: "response-terms", Short: "block responses containing a blocked term", Value: "off|block", ClosedSet: []string{"off", "block"}},
				{Name: "response-moderation", Short: "check responses with the moderation check", Value: "ACTION", ClosedSet: []string{"off", "flag", "block"}},
			}},
			{Name: "tags", Short: "Show one UTC day's AI usage by tag, or export a day range", Notes: []string{"Tags come from the X-Gregale-AI-Tags header, each with its limit. Export with: tags export <integration-id>."}, Positionals: []string{"[export]", "<integration-id>"}, Flags: []cliFlag{
				{Name: "date", Short: "UTC day within the last 31 days (default today)", Value: "YYYY-MM-DD"},
				{Name: "key", Short: "show or export only this tag key's tags", Value: "KEY"},
				{Name: "limit", Short: "tags to show, 1 to 1000", Value: "N"},
				{Name: "from", Short: "export: first UTC day within the last 31 days (default today)", Value: "YYYY-MM-DD"},
				{Name: "to", Short: "export: last UTC day (default today)", Value: "YYYY-MM-DD"},
				{Name: "format", Short: "export: csv (default) or ndjson", Value: "FORMAT", ClosedSet: []string{"csv", "ndjson"}},
			}},
			{Name: "traces", Short: "List an integration's AI traces, newest first, or show one trace", Notes: []string{"Pass a trace ID after the integration ID to show that trace's calls."}, Positionals: []string{"<integration-id>", "[trace-id]"}, Flags: []cliFlag{
				{Name: "app", Short: "only traces whose first call came from this app (UUID)", Value: "ID"},
				{Name: "user", Short: "only traces whose first call named this end user", Value: "ID"},
				{Name: "limit", Short: "traces to show, 1 to 200", Value: "N"},
			}},
			{Name: "feedback", Short: "Rate a logged AI call by its X-Gregale-AI-Call ID", Positionals: []string{"<integration-id>", "<call-id>"}, Flags: []cliFlag{
				{Name: "good", Short: "rate the call good", Bool: true},
				{Name: "bad", Short: "rate the call bad", Bool: true},
				{Name: "label", Short: "a short label such as wrong_answer", Value: "LABEL"},
			}},
			{Name: "quality-alerts", Short: "List an integration's AI quality drift alerts, newest first", Positionals: []string{"<integration-id>"}, Flags: []cliFlag{
				{Name: "limit", Short: "alerts to show, 1 to 100", Value: "N"},
			}},
			{Name: "deployments", Short: "List an app's AI gateway calls, errors and cost per deployment", Notes: []string{"Covers the last 14 days, including flagged answers and cost per call."}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project app)", Value: "slug"},
			}},
			{Name: "tag-limits", Short: "Show or change per-tag daily cost limits (unchanged limits are kept)", Positionals: []string{"<integration-id>"}, Flags: []cliFlag{
				{Name: "set", Short: "cap a tag's UTC-day cost: key=value:USD (repeat)", Value: "SPEC"},
				{Name: "remove", Short: "remove a tag's limit (repeat)", Value: "TAG"},
				{Name: "clear", Short: "remove every limit before applying --set", Bool: true},
			}},
			{Name: "app-limit", Short: "Set or clear one app's own daily AI token limit", Positionals: []string{"<integration-id>"}, Flags: []cliFlag{
				{Name: "app", Short: "bound app slug", Req: true, Value: "slug"},
				{Name: "daily-tokens", Short: "token limit, or none", Req: true, Value: "N"},
			}},
			{Name: "request-policy", Short: "Show or set an AI integration's rate, concurrency and timeout", Notes: []string{"Flags you omit keep their values. The timeout bounds the wait for a response's headers; a streamed answer may take longer."}, Positionals: []string{"<integration-id>"}, Flags: []cliFlag{
				{Name: "rate", Short: "calls per second", Value: "N"},
				{Name: "burst", Short: "calls above the rate allowed at once", Value: "N"},
				{Name: "max-in-flight", Short: "calls in flight at once", Value: "N"},
				{Name: "timeout", Short: "seconds to wait for a response's headers", Value: "SECONDS"},
			}},
			{Name: "guardrails", Short: "Set an app's per-minute limits, model allow-list and output cap", Notes: []string{"Flags you omit keep their values."}, Positionals: []string{"<integration-id>"}, Flags: []cliFlag{
				{Name: "app", Short: "bound app slug", Req: true, Value: "slug"},
				{Name: "rpm", Short: "admitted calls per UTC minute, or none", Value: "N"},
				{Name: "tpm", Short: "tokens per UTC minute, or none", Value: "N"},
				{Name: "models", Short: "comma-separated models or prefixes ending in *, or none", Value: "LIST"},
				{Name: "max-output-tokens", Short: "per-request output-token ceiling, or none", Value: "N"},
			}},
			{Name: "prices", Short: "Show the price list, or replace it with prices set", Notes: []string{"Replace with: prices set <integration-id> --price ..."}, Positionals: []string{"[set]", "<integration-id>"}, Flags: []cliFlag{
				{Name: "price", Short: "model=PREFIX,input=USD,output=USD[,cached=USD][,cache-write=USD][,input-image=USD][,output-image=USD] per million tokens, [,image=USD] per image, [,audio-minute=USD] per minute, [,characters=USD] per million characters, [,video-second=USD] per second of video, with model=<model>@<resolution> for one resolution, [,web-search=USD] [,file-search=USD] per use, [,code-session-gb=USD] per GB container session, [,input-audio=USD][,cached-audio=USD][,output-audio=USD] per million audio tokens, [,cache-write-1h=USD] per million one-hour cache-write tokens, [,long-context=TOKENS:IN%:OUT%] to scale prices above a prompt size, such as 200000:200:150 (repeat; none clears)", Value: "SPEC"},
			}},
			{Name: "catalog", Short: "Show built-in prices for models missing from a price list", Positionals: []string{"<provider>"}, Flags: []cliFlag{
				{Name: "model", Short: "show only the entry that prices this model", Value: "NAME"},
			}},
			{Name: "usage", Short: "Show one UTC day of token usage and cost by caller and model", Positionals: []string{"<integration-id>"}, Flags: []cliFlag{
				{Name: "date", Short: "UTC day within the last 90 days", Value: "YYYY-MM-DD"},
			}},
			{Name: "users", Short: "Show one UTC day of usage by end user, or export a day range", Notes: []string{"End users come from the X-Gregale-AI-User header, most expensive first."}, Positionals: []string{"[export]", "<integration-id>"}, Flags: []cliFlag{
				{Name: "date", Short: "UTC day within the last 31 days", Value: "YYYY-MM-DD"},
				{Name: "user", Short: "show only this end user", Value: "ID"},
				{Name: "limit", Short: "end users to show, 1 to 1000", Value: "N"},
				{Name: "from", Short: "export: first UTC day within the last 31 days (default today)", Value: "YYYY-MM-DD"},
				{Name: "to", Short: "export: last UTC day (default today)", Value: "YYYY-MM-DD"},
				{Name: "format", Short: "export format", Value: "csv|ndjson", ClosedSet: []string{"csv", "ndjson"}},
			}},
			{Name: "routes", Short: "Manage AI routes, run a model canary, or show target stats", Notes: []string{"List, create, update (set) or delete (rm) routes."}, Positionals: []string{"<list|create|set|rm|canary|stats>", "[<route-id>]", "[status|promote|stop]"}, Flags: []cliFlag{
				{Name: "name", Short: "route name for create", Value: "NAME"},
				{Name: "format", Short: "route format for create: native or openai (translates OpenAI chat completions)", Value: "FORMAT", ClosedSet: []string{"native", "openai"}},
				{Name: "target", Short: "<integration-id>[:<model>] in fallback order (repeat)", Value: "TARGET"},
				{Name: "strategy", Short: "first-target choice for create or set: ordered, weighted, latency or cost", Value: "STRATEGY", ClosedSet: []string{"ordered", "weighted", "latency", "cost"}},
				{Name: "weights", Short: "a weighted route's target weights, 0 to 100, in target order", Value: "70,30"},
				{Name: "max-ttfb-ms", Short: "a cost route's latency target in milliseconds", Value: "N"},
				{Name: "position", Short: "canary: the route target (2 to 5) tried first", Value: "N"},
				{Name: "percent", Short: "canary: share of calls sent to it first, 1 to 50", Value: "N"},
				{Name: "max-error-increase", Short: "canary: roll back past this many error-rate points worse (default 5)", Value: "N"},
				{Name: "max-latency-increase", Short: "canary: roll back past this many percent slower time to first byte", Value: "N"},
				{Name: "min-calls", Short: "canary: calls needed before judging (default 50)", Value: "N"},
				{Name: "window", Short: "canary: minutes of calls to judge (default 30)", Value: "N"},
			}},
			{Name: "keys", Short: "List, add or remove (rm) extra provider keys", Notes: []string{
				"add needs --label and --from-stdin, and reads the whole Authorization value from stdin, such as Bearer sk-...; rm takes the key ID that list prints."},
				Positionals: []string{"<list|add|rm>", "<integration-id>", "[<key-id>]"}, Flags: []cliFlag{
					{Name: "label", Short: "key label for add (required)", Value: "LABEL"},
					{Name: "from-stdin", Short: "read the key value from stdin for add (required)", Bool: true},
				},
				Examples: []string{
					"echo \"Bearer $OPENAI_KEY_2\" | gregale ai keys add <integration-id> --label second --from-stdin",
					"gregale ai keys rm <integration-id> <key-id>",
				}},
			{Name: "integrations", Short: "List AI integrations, or remove one (rm)", Positionals: []string{"<list|rm>", "[<integration-id>]"}, Flags: []cliFlag{
				{Name: "yes", Short: "rm: remove without asking", Bool: true},
			}, Examples: []string{"gregale ai integrations list", "gregale ai integrations rm <integration-id> --yes"}},
			{Name: "alerts", Short: "List budget alerts recorded at 80% and 100%", Positionals: []string{"<integration-id>"}, Flags: []cliFlag{
				{Name: "limit", Short: "alerts to show, 1 to 100", Value: "N"},
			}},
			{Name: "replay", Short: "Resend a captured call to other models and compare the results", Notes: []string{"Compares status, tokens, cost, latency and output across integrations or models, or shows a replay."}, Positionals: []string{"[show]", "<integration-id|replay-id>", "[<request-id>]"}, Flags: []cliFlag{
				{Name: "target", Short: "<integration-id>[:<model>] to replay on (repeat, at most 5)", Value: "TARGET"},
				{Name: "no-wait", Short: "print the replay without waiting for results", Bool: true},
				{Name: "timeout", Short: "how long to wait for results (default 3m)", Value: "duration"},
			}},
			{Name: "evaluate", Short: "Judge a route target against its first target on captured calls", Notes: []string{"Optionally starts a canary when the target passes; also lists and shows evaluations."}, Positionals: []string{"[list|show]", "<route-id|evaluation-id>"}, Flags: []cliFlag{
				{Name: "position", Short: "the route target (2 to 5) to evaluate", Value: "N"},
				{Name: "judge", Short: "the AI integration whose model judges the answers", Value: "INTEGRATION"},
				{Name: "judge-model", Short: "the judge model", Value: "MODEL"},
				{Name: "sample", Short: "captured calls to replay, 1 to 50 (default 20)", Value: "N"},
				{Name: "max-loss-rate", Short: "pass when losses and errors are at most this percent of the sample (default 20)", Value: "N"},
				{Name: "canary-percent", Short: "start a canary with this share of calls when the evaluation passes", Value: "N"},
				{Name: "no-wait", Short: "print the evaluation without waiting for its verdict", Bool: true},
				{Name: "timeout", Short: "how long to wait for the verdict (default 30m)", Value: "duration"},
			}},
			{Name: "prompts", Short: "Manage versioned prompts that apps call by name", Notes: []string{"Push a prompt file, diff and render versions, make one live, roll back, canary or evaluate a version."}, Positionals: []string{"<list|get|push|diff|render|promote|rollback|canary|stats|evaluate|rm>", "[<name>|<file>]", "[<version>]"}, Flags: []cliFlag{
				{Name: "version", Short: "get or render: this version instead of the live one", Value: "N"},
				{Name: "live", Short: "push: make the pushed version live", Bool: true},
				{Name: "name", Short: "push: prompt name (default: the file's name field)", Value: "NAME"},
				{Name: "var", Short: "render: a variable as key=value (repeat)", Value: "KEY=VALUE"},
				{Name: "percent", Short: "canary: share of unpinned calls the version serves, 1 to 50", Value: "N"},
				{Name: "max-error-increase", Short: "canary: roll back past this many error-rate points worse (default 5)", Value: "N"},
				{Name: "max-latency-increase", Short: "canary: roll back past this many percent slower time to first byte", Value: "N"},
				{Name: "min-calls", Short: "canary: calls needed before judging (default 50)", Value: "N"},
				{Name: "window", Short: "canary: minutes of calls to judge (default 30)", Value: "N"},
				{Name: "cases", Short: "evaluate: a JSON array, or JSON lines, of variable sets", Value: "FILE"},
				{Name: "judge", Short: "evaluate: the AI integration whose model judges the answers", Value: "INTEGRATION"},
				{Name: "judge-model", Short: "evaluate: the judge model", Value: "MODEL"},
				{Name: "max-loss-rate", Short: "evaluate: pass when losses and errors are at most this percent (default 20)", Value: "N"},
				{Name: "canary-percent", Short: "evaluate: start a canary with this share of calls when it passes", Value: "N"},
				{Name: "no-wait", Short: "evaluate: print the evaluation without waiting for its verdict", Bool: true},
				{Name: "timeout", Short: "evaluate: how long to wait for the verdict (default 30m)", Value: "duration"},
			}},
			{Name: "tokens", Short: "Manage tokens that let dev, CI or notebooks call the AI gateway", Notes: []string{"List, create or revoke tokens; a token acts as the app."}, Positionals: []string{"<list|create|revoke>", "[<token-id>]"}, Flags: []cliFlag{
				{Name: "app", Short: "the app the token acts as", Value: "SLUG"},
				{Name: "name", Short: "token name for create", Value: "NAME"},
				{Name: "expires-in-hours", Short: "token lifetime for create, 1 to 2160 (default 168)", Value: "N"},
				{Name: "integration", Short: "limit the token to this AI integration (repeat)", Value: "INTEGRATION"},
			}},
			{Name: "logs", Short: "Page the opt-in AI request log, or show one call's bodies", Notes: []string{"Newest first."}, Positionals: []string{"[show]", "<integration-id>", "[<request-id>]"}, Flags: []cliFlag{
				{Name: "limit", Short: "calls to show, 1 to 200", Value: "N"},
				{Name: "before", Short: "show calls before this RFC 3339 time", Value: "TIME"},
			}},
		},
	},
	{
		Name:    "channels",
		DocSlug: "channels",
		Short:   "Manage where alerts are sent: Slack, PagerDuty or email",
		Subcommands: []cliSub{
			{Name: "list", Short: "List channels with their last delivery"},
			{Name: "add", Short: "Add a channel; Slack URLs and PagerDuty keys are read from stdin", Flags: []cliFlag{
				{Name: "name", Short: "channel name, unique per account", Req: true, Value: "NAME"},
				{Name: "kind", Short: "destination type", Req: true, Value: "KIND", ClosedSet: []string{"slack", "pagerduty", "email"}},
				{Name: "secret-stdin", Short: "read the Slack webhook URL or PagerDuty routing key from stdin"},
				{Name: "pagerduty-region", Short: "PagerDuty service region", Value: "REGION", ClosedSet: []string{"us", "eu"}},
				{Name: "email", Short: "your account email (kind email)", Value: "EMAIL"},
			}},
			{Name: "update", Short: "Rename a channel or replace its destination; read from stdin", Positionals: []string{"<channel-id>"}, Flags: []cliFlag{
				{Name: "name", Short: "new channel name, unique per account", Value: "NAME"},
				{Name: "secret-stdin", Short: "read the new Slack webhook URL or PagerDuty routing key from stdin"},
				{Name: "pagerduty-region", Short: "PagerDuty service region of the new key", Value: "REGION", ClosedSet: []string{"us", "eu"}},
			}},
			{Name: "test", Short: "Send a marked test notification", Positionals: []string{"<channel-id>"}},
			{Name: "rm", Short: "Delete a channel", Positionals: []string{"<channel-id>"}, Flags: []cliFlag{
				{Name: "yes", Short: "delete without prompting on a terminal", Bool: true},
			}},
		},
	},
	{
		Name:    "dashboards",
		DocSlug: "dashboards",
		Short:   "Save dashboards that combine metrics, log counts and SLOs across apps",
		Subcommands: []cliSub{
			{Name: "list", Short: "List the account's dashboards", Examples: []string{"gregale dashboard list"}},
			{Name: "show", Short: "Show every widget's current value", Positionals: []string{"<dashboard-id>"}, Examples: []string{"gregale dashboard show DASHBOARD_ID"}},
			{Name: "get", Short: "Show a dashboard's widgets", Positionals: []string{"<dashboard-id>"}},
			{Name: "create", Short: "Create a dashboard from a widgets JSON file", Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "file", Short: "JSON file with the widgets array (- for stdin)", Req: true, Value: "PATH"},
			}, Examples: []string{"gregale dashboard create checkout --file checkout.json"}},
			{Name: "replace", Short: "Replace a dashboard's name and widgets", Positionals: []string{"<dashboard-id>"}, Flags: []cliFlag{
				{Name: "name", Short: "dashboard name", Req: true, Value: "NAME"},
				{Name: "file", Short: "JSON file with the widgets array (- for stdin)", Req: true, Value: "PATH"},
			}},
			{Name: "rm", Short: "Delete a dashboard", Positionals: []string{"<dashboard-id>"}},
		},
	},
	{
		Name:    "incidents",
		DocSlug: "incidents",
		Short:   "List open and recent incidents: alerts, route monitors, status page",
		Subcommands: []cliSub{
			{Name: "list", Short: "List open incidents and those resolved in the window", Flags: []cliFlag{
				{Name: "app", Short: "keep one app's incidents", Value: "SLUG"},
				{Name: "open", Short: "open incidents only"},
				{Name: "since", Short: "resolved incidents from this long ago (default 7d, at most 30d)", Value: "DURATION"},
			}, Examples: []string{"gregale alert incident list", "gregale alert incident list --app shop --open"}},
			{Name: "show", Short: "Show an incident with its evidence and notes", Notes: []string{
				"Evidence is what the platform has for the incident: an alert's notifications and the log context its newest one carried, a platform incident's status updates, and an app incident's changes from an hour before it opened.",
			}, Positionals: []string{"<incident-id>"}, Examples: []string{"gregale alert incident get INCIDENT_ID"}},
			{Name: "ack", Short: "Acknowledge an open incident so the account sees someone is on it", Positionals: []string{"<incident-id>"}, Examples: []string{"gregale alert incident ack INCIDENT_ID"}},
			{Name: "note", Short: "Add a note to an incident; notes cannot be edited", Positionals: []string{"<incident-id>", "<text>"}, Examples: []string{`gregale alert incident note INCIDENT_ID "rolled back to v41"`}},
		},
	},
	{
		Name:    "slos",
		DocSlug: "slos",
		Short:   "Define SLOs and track their error budgets",
		Subcommands: []cliSub{
			{Name: "list", Short: "List the app's SLOs, with the measured panel for a window", Examples: []string{"gregale alert slo list --app my-api", "gregale alert slo list --app my-api --window 24h"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to the linked app)", Value: "slug"},
				{Name: "window", Short: "also show the measured SLO panel for this window", Value: "WINDOW", ClosedSet: []string{"1h", "24h", "7d"}},
			}},
			{Name: "create", Short: "Define an availability or latency SLO", Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to the linked app)", Value: "slug"},
				{Name: "name", Short: "SLO name, unique per app", Req: true, Value: "NAME"},
				{Name: "objective", Short: "objective percentage, 90 to 99.99", Req: true, Value: "PCT"},
				{Name: "sli", Short: "service level indicator", Value: "SLI", ClosedSet: []string{"availability", "latency"}},
				{Name: "latency-threshold-ms", Short: "latency threshold (5|10|25|50|100|250|500|1000|2000|5000|10000)", Value: "MS"},
				{Name: "window-days", Short: "rolling window", Value: "DAYS", ClosedSet: []string{"7", "30"}},
			}},
			{Name: "status", Short: "Show an SLO's attainment, budget remaining and burn rate", Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to the linked app)", Value: "slug"},
			}, Positionals: []string{"<slo-id>"}},
			{Name: "rm", Short: "Delete one SLO", Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to the linked app)", Value: "slug"},
				{Name: "yes", Short: "accepted for consistency; rm does not prompt", Bool: true},
			}, Positionals: []string{"<slo-id>"}},
		},
	},
	{
		Name:    "synthetics",
		DocSlug: "synthetics",
		Short:   "Schedule HTTP checks against an app",
		Subcommands: []cliSub{
			{Name: "list", Short: "List the app's synthetic checks", Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to the linked app)", Value: "slug"},
			}},
			{Name: "create", Short: "Schedule a GET or HEAD check on a path", Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to the linked app)", Value: "slug"},
				{Name: "name", Short: "check name, unique per app", Req: true, Value: "NAME"},
				{Name: "path", Short: "path on the app (default /)", Value: "PATH"},
				{Name: "method", Short: "HTTP method", Value: "METHOD", ClosedSet: []string{"GET", "HEAD"}},
				{Name: "expect-status", Short: "exact expected status (default any 2xx)", Value: "N"},
				{Name: "timeout-ms", Short: "timeout including any wake, 1000-30000", Value: "MS"},
				{Name: "every-minutes", Short: "interval", Value: "MIN", ClosedSet: []string{"5", "15", "60"}},
			}},
			{Name: "status", Short: "Show a check's uptime, latency and recent runs", Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to the linked app)", Value: "slug"},
			}, Positionals: []string{"<check-id>"}},
			{Name: "pause", Short: "Stop running a check", Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to the linked app)", Value: "slug"},
			}, Positionals: []string{"<check-id>"}},
			{Name: "resume", Short: "Resume a paused check", Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to the linked app)", Value: "slug"},
			}, Positionals: []string{"<check-id>"}},
			{Name: "rm", Short: "Delete a check and its history", Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to the linked app)", Value: "slug"},
				{Name: "yes", Short: "accepted for consistency; rm does not prompt", Bool: true},
			}, Positionals: []string{"<check-id>"}},
		},
	},
	{
		Name:    "alerts",
		DocSlug: "alerts",
		Short:   "Manage an app's alert rules",
		Subcommands: []cliSub{
			{Name: "actions", Short: "Read or wait for automatic rollback status and evidence", Notes: []string{"Includes deployment evidence and service handoffs."}, Examples: []string{"gregale alert actions --app my-api --interactive"}, Flags: []cliFlag{
				{Name: "interactive", Short: "choose an action, inspect details, and optionally follow it", Bool: true},
				{Name: "app", Short: "app slug (linked app or picker in interactive mode)", Value: "slug"},
				{Name: "fire", Short: "one production alert delivery UUID", Value: "UUID"},
				{Name: "wait", Short: "wait for the selected fire to complete"},
				{Name: "timeout", Short: "wait deadline (default 10m)", Value: "duration"},
				{Name: "poll-interval", Short: "poll interval (default 2s)", Value: "duration"},
			}},
			{Name: "list", Short: "List alert rules", Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to the linked app)", Value: "slug"},
				{Name: "environment", Short: "project environment whose rules to list; omitted is production", Value: "ENV"},
			}},
			{Name: "add", Short: "Add an alert rule", Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to the linked app)", Value: "slug"},
				{Name: "environment", Short: "project environment the rule watches; a stage watches its own requests, errors, latency, cold starts or failed invocations; omitted is production", Value: "ENV"},
				{Name: "name", Short: "rule name (3..120 chars)", Req: true, Value: "NAME"},
				{Name: "metric", Short: "metric (mcp_tasks_metrics_stale includes the min=0 observer heartbeat)", Value: "METRIC", ClosedSet: api.AllowedAlertRuleMetrics},
				{Name: "comparison", Short: "gt|gte|lt|lte|above_baseline|below_baseline", Value: "OP"},
				{Name: "threshold", Short: "threshold value", Value: "N"},
				{Name: "window-spec", Short: "5m|15m|1h|6h|24h|7d|15d", Value: "WINDOW"},
				{Name: "event-subscription-id", Short: "Subscription UUID for event consumer metrics", Value: "UUID"},
				{Name: "edge-rule-id", Short: "edge rule for edge_rule_hits / edge_rule_log_hits (empty = all rules)", Value: "ID"},
				{Name: "mcp-readiness-scope", Short: "readiness environment; omitted means all environments (immutable)", Value: "SCOPE"},
				{Name: "failure-source", Short: "any|cron|queue|delayed_task|async_invoke|inbound_webhook", Value: "SOURCE"},
				{Name: "job", Short: "with --metric job_failures: count only this job's runs", Value: "NAME"},
				{Name: "cron", Short: "with --metric cron_missed_runs or --failure-source cron: watch only this cron (see gregale cron list)", Value: "CRON_ID"},
				{Name: "channel", Short: "notification channel id (repeatable); with one, the webhook is optional", Value: "CHANNEL_ID", Repeatable: true},
				{Name: "custom-metric", Short: "Pushed custom metric to watch; required with --metric custom_metric", Value: "NAME"},
				{Name: "metric-label", Short: "with --custom-metric: watch the series with this label (repeatable)", Value: "KEY=VALUE", Repeatable: true},
				{Name: "log-query", Short: "Log search filters to count, e.g. level=error&q=timeout; with --metric log_search_matches", Value: "FILTERS"},
				{Name: "saved-search", Short: "Copy a saved log search's filters; with --metric log_search_matches", Value: "NAME"},
				{Name: "slo", Short: "SLO id for slo_budget_burn or slo_budget_remaining_pct", Value: "SLO_ID"},
				{Name: "synthetic-check", Short: "synthetic check id for synthetic_check_* metrics", Value: "CHECK_ID"},
				{Name: "webhook-url", Short: "http(s) webhook URL (https recommended: deliveries are signed, not encrypted); required unless --channel", Value: "URL"},
				{Name: flagNameAction, Short: "alert action", Value: "ACTION", ClosedSet: api.AllowedAlertRuleActions},
				{Name: "post-deploy-rollback-window", Short: "completed-release rollback window (0 off; up to 1h)", Value: "duration"},
				{Name: "webhook-secret-stdin", Short: "read the webhook signing secret from stdin (this or --webhook-secret is required)"},
				{Name: "webhook-secret", Short: "webhook signing secret (prefer --webhook-secret-stdin)", Value: "VALUE"},
				{Name: "notify-resolved", Short: "also send the webhook a signed alert.resolved event when the rule recovers", Bool: true},
			}, Examples: []string{`printf '%s\n' "$WEBHOOK_SECRET" | gregale alert create --app my-api --name p95-latency --metric latency_p95_ms --comparison gt --threshold 800 --window-spec 15m --webhook-url https://hooks.example.com/gregale --webhook-secret-stdin`, `printf '%s\n' "$WEBHOOK_SECRET" | gregale alert create --app mcp-worker --name mcp-oldest-task-age --metric mcp_tasks_oldest_age_seconds --comparison gt --threshold 300 --window-spec 5m --webhook-url https://hooks.example.com/gregale --webhook-secret-stdin`, `printf '%s\n' "$WEBHOOK_SECRET" | gregale alert create --app mcp-worker --name mcp-task-metrics-stale --metric mcp_tasks_metrics_stale --comparison gt --threshold 0 --window-spec 5m --webhook-url https://hooks.example.com/gregale --webhook-secret-stdin`}},
			{Name: "info", Short: "Show one alert rule and its last delivery", Positionals: []string{"<alert-id>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to the linked app)", Value: "slug"},
			}},
			{Name: "deliveries", Short: "List a rule's webhook deliveries, newest first", Positionals: []string{"[<alert-id>]"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (linked app or picker in interactive mode)", Value: "slug"},
				{Name: "interactive", Short: "choose a rule and delivery options", Bool: true},
				{Name: "limit", Short: "max deliveries (1..100, default 20)", Value: "N"},
				{Name: "include-test", Short: "include test deliveries", Bool: true},
			}, Examples: []string{"gregale alert deliveries --app my-api --interactive"}},
			{Name: "update", Short: "Update one alert rule", Positionals: []string{"[<alert-id>]"}, Flags: []cliFlag{
				{Name: "interactive", Short: "choose a rule, edit current settings, and confirm changes", Bool: true},
				{Name: "app", Short: "app slug (linked app or picker in interactive mode)", Value: "slug"},
				{Name: "name", Short: "rule name (3..120 chars)", Value: "NAME"},
				{Name: flagNameEnabled, Short: "turn the rule on or off (--enabled=false pauses it)", Bool: true},
				{Name: "metric", Short: "metric", Value: "METRIC", ClosedSet: api.AllowedAlertRuleMetrics},
				{Name: "comparison", Short: "gt|gte|lt|lte|above_baseline|below_baseline", Value: "OP"},
				{Name: "threshold", Short: "threshold value", Value: "N"},
				{Name: "window-spec", Short: "5m|15m|1h|6h|24h|7d|15d", Value: "WINDOW"},
				{Name: flagNameCooldownMinutes, Short: "minutes between repeat notifications of one breach", Value: "N"},
				{Name: "webhook-url", Short: "http(s) webhook URL", Value: "URL"},
				{Name: flagNameAction, Short: "alert action", Value: "ACTION", ClosedSet: api.AllowedAlertRuleActions},
				{Name: "post-deploy-rollback-window", Short: "completed-release rollback window (0 off; up to 1h)", Value: "duration"},
				{Name: "webhook-secret-stdin", Short: "read the replacement webhook secret from stdin"},
				{Name: "notify-resolved", Short: "send the webhook alert.resolved events (=false turns them off)", Bool: true},
				{Name: "job", Short: "job_failures rule: count only this job's runs (--job= clears)", Value: "NAME"},
				{Name: "cron", Short: "cron_missed_runs or cron failure rule: watch only this cron (--cron= clears)", Value: "CRON_ID"},
			}, Examples: []string{"gregale alert update --app my-api --interactive"}},
			{Name: "rm", Short: "Delete one alert rule", Positionals: []string{"<alert-id>"}, Flags: []cliFlag{{Name: "app", Short: "app slug (defaults to the linked app)", Value: "slug"}, {Name: "yes", Short: "accepted for consistency; rm does not prompt", Bool: true}}},
			{Name: "rotate-secret", Short: "Rotate the alert's webhook secret", Positionals: []string{"<alert-id>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to the linked app)", Value: "slug"},
				{Name: "from-stdin", Short: "read the replacement secret from stdin"},
			}},
			// Issue #1233 / ADR-123 — alert preset catalog +
			// instantiate-from-preset. Two leaves under preset:
			// list (no flags), enable <name> --app <slug>
			// --webhook-url <url> --webhook-secret <s>.
			alertPresetCLISubcommand(),
		},
		Flags: []cliFlag{{Name: "app", Short: "app slug", Value: "slug"}},
	},
	{
		Name:    "audit-events",
		DocSlug: "audit-events",
		Short:   "Search your account's audit log",
		Subcommands: []cliSub{
			{Name: "list", Short: "List audit events", Flags: []cliFlag{
				{Name: "kind-prefix", Short: "filter by kind prefix", Value: "PREFIX"},
				{Name: "app", Short: "filter by app slug", Value: "SLUG"},
				{Name: "app-id", Short: "filter by app UUID", Value: "UUID"},
				{Name: "since", Short: "lower bound: a duration such as 1h, or RFC3339", Value: "DURATION|RFC3339"},
				{Name: "limit", Short: "maximum rows (1..100; default 50)", Value: "N"},
				{Name: "include-anonymous", Short: "include rows without a subject"},
				{Name: "verbose", Short: "expand stateless advisory rows"},
			}},
			{Name: "get", Short: "Show one audit event", Positionals: []string{"<id>"}},
		},
		Positionals: []string{"[<id>]"},
	},
	{
		Name: "data-repair", DocSlug: "data-repair", Short: "Review and repair recorded PostgreSQL field updates (internal)", Audience: cliAudienceOperator,
		Subcommands: []cliSub{
			{Name: "schema", Short: "Print explicit owner-installation SQL", Flags: []cliFlag{{Name: "upgrade", Short: "print the transactional upgrade for an existing installation"}}},
			{Name: "doctor", Short: "Inspect read-only repair configuration; exit 0 only when ready", Flags: []cliFlag{
				{Name: "profile", Value: "NAME", Short: "executor (default) or local application capture readiness"},
				{Name: "database-env", Value: "NAME", Short: "capture: explicit writer connection environment variable"},
				{Name: "scope-file", Value: "PATH", Short: "capture: trusted application scope JSON"},
				{Name: "release", Value: "VERSION", Short: "capture: configured application release"},
				{Name: "receipt-protocol", Value: "NAME", Short: "capture: managed (default) or customer receipt inbox"},
				{Name: "table", Value: "NAME", Req: true, Short: "exact qualified enrolled table name"},
				{Name: "app", Value: "SLUG", Short: "hosted application; uses normal login"},
				{Name: "environment", Value: "NAME", Short: "configured hosted environment"},
				{Name: "customer", Value: "UUID", Short: "configured hosted customer; empty selects account scope"},
				{Name: "url", Value: "URL", Short: "executor URL"},
				{Name: "token-env", Value: "NAME", Short: "executor token environment variable"},
			}},
			{Name: "sources", Short: "Find recorded operations by release, table and capture time", Flags: []cliFlag{
				{Name: "app", Value: "SLUG", Short: "hosted application; uses normal login"},
				{Name: "environment", Value: "NAME", Short: "configured hosted environment"},
				{Name: "customer", Value: "UUID", Short: "configured hosted customer; empty selects account scope"},
				{Name: "scopes", Short: "list configured hosted source scopes"},
				{Name: "release", Value: "VERSION", Short: "exact captured release"},
				{Name: "table", Value: "NAME", Short: "exact enrolled qualified table"},
				{Name: "since", Value: "RFC3339", Short: "inclusive capture time"},
				{Name: "before", Value: "RFC3339", Short: "exclusive capture time"},
				{Name: "limit", Value: "N", Short: "maximum sources per page (1..100; default 25)"},
				{Name: "cursor", Value: "CURSOR", Short: "next_cursor; keep filters and limit unchanged"},
				{Name: "url", Value: "URL", Short: "executor URL"},
				{Name: "token-env", Value: "NAME", Short: "executor token environment variable"},
			}},
			{Name: "history", Positionals: []string{"<source-operation-id>"}, Short: "Find retained repair plans, replacement links, closures and receipts", Flags: []cliFlag{
				{Name: "app", Value: "SLUG", Short: "hosted application; uses normal login"},
				{Name: "environment", Value: "NAME", Short: "configured hosted environment"},
				{Name: "customer", Value: "UUID", Short: "configured hosted customer; empty selects account scope"},
				{Name: "limit", Value: "N", Short: "maximum plans per page (1..100; default 25)"},
				{Name: "cursor", Value: "CURSOR", Short: "next_cursor; keep source, scope and limit unchanged"},
				{Name: "url", Value: "URL", Short: "executor URL"},
				{Name: "token-env", Value: "NAME", Short: "executor token environment variable"},
			}},
			{Name: "retention", Short: "Review and compact old repair payloads while preserving receipts", Subcommands: []cliSub{
				{Name: "schema", Short: "Print the explicit owner-installed retention upgrade"},
				{Name: "plan", Short: "Save a bounded inventory of eligible payloads", Flags: []cliFlag{
					{Name: "database-env", Value: "NAME", Short: "local maintenance connection environment variable"},
					{Name: "scope-file", Value: "PATH", Req: true, Short: "fixed application scope"},
					{Name: "before", Value: "RFC3339", Short: "cutoff at least seven days old"},
					{Name: "limit", Value: "N", Short: "maximum entries (default 32)"},
				}},
				{Name: "get", Positionals: []string{"<retention-plan-id>"}, Short: "Read the saved inventory and purge receipt", Flags: []cliFlag{
					{Name: "database-env", Value: "NAME", Short: "local maintenance connection environment variable"},
					{Name: "scope-file", Value: "PATH", Req: true, Short: "fixed application scope"},
				}},
				{Name: "purge", Positionals: []string{"<retention-plan-id>"}, Short: "Compact the exact reviewed payload inventory", Flags: []cliFlag{
					{Name: "database-env", Value: "NAME", Short: "local maintenance connection environment variable"},
					{Name: "scope-file", Value: "PATH", Req: true, Short: "fixed application scope"},
					{Name: "digest", Value: "SHA256", Req: true, Short: "exact reviewed retention plan digest"},
					{Name: "actor", Value: "NAME", Req: true, Short: "recorded purge operator"},
					{Name: "yes", Req: true, Bool: true, Short: "confirm the reviewed payload purge"},
				}},
			}},
			{Name: "enroll", Short: "Enroll a declared update-only table", Flags: []cliFlag{{Name: "database-env", Value: "NAME", Short: "database URL environment variable"}, {Name: "table", Value: "TABLE", Req: true, Short: "qualified table"}, {Name: "fields", Value: "COLUMNS", Req: true, Short: "comma-separated repairable columns"}}},
			{Name: "serve", Short: "Start an authenticated operator executor and review UI", Flags: []cliFlag{{Name: "database-env", Value: "NAME", Short: "database URL environment variable"}, {Name: "scope-file", Value: "PATH", Req: true, Short: "fixed authenticated executor scope"}, {Name: "actor", Value: "NAME", Req: true, Short: "recorded operator identity"}, {Name: "token-env", Value: "NAME", Short: "executor token environment variable"}, {Name: "listen", Value: "ADDRESS", Short: "default 127.0.0.1:8796"}, {Name: "pg-dump", Value: "PATH", Short: "pg_dump executable"}, {Name: "checks-file", Value: "PATH", Short: "reviewed SQL SELECT returning one boolean"}, {Name: "checks-policy-file", Value: "PATH", Short: "version 1 JSON policy containing named SQL checks"}, {Name: "managed-coordinator", Short: "trust the managed API approval actor"}, {Name: "sandbox-image", Value: "IMAGE", Short: "pre-pulled digest-pinned PostgreSQL image"}}},
			{Name: "plan", Positionals: []string{"<operation-id>"}, Short: "Prepare an immutable candidate/conflict plan", Flags: []cliFlag{{Name: "repair-operation", Value: "UUID", Short: "saved identity required for hosted preparation"}, {Name: "app", Value: "SLUG", Short: "use the hosted API and normal login"}, {Name: "url", Value: "URL", Short: "executor URL"}, {Name: "token-env", Value: "NAME", Short: "executor token environment variable"}}},
			{Name: "get", Positionals: []string{"<plan-id>"}, Short: "Inspect a plan and its durable apply receipt", Flags: []cliFlag{{Name: "source", Value: "UUID", Short: "original source for read-only hosted recovery after execution history expires"}, {Name: "environment", Value: "NAME", Short: "configured environment with --source"}, {Name: "customer", Value: "UUID", Short: "configured customer with --source; empty selects account scope"}, {Name: "app", Value: "SLUG", Short: "use the hosted API and normal login"}, {Name: "url", Value: "URL", Short: "executor URL"}, {Name: "token-env", Value: "NAME", Short: "executor token environment variable"}}},
			{Name: "validate", Positionals: []string{"<plan-id>"}, Short: "Read current drift without changing a saved plan or approval", Flags: []cliFlag{{Name: "app", Value: "SLUG", Short: "use the hosted API and normal login"}, {Name: "url", Value: "URL", Short: "executor URL"}, {Name: "token-env", Value: "NAME", Short: "executor token environment variable"}, {Name: "digest", Value: "SHA256", Req: true, Short: "exact plan digest"}}},
			{Name: "verify", Positionals: []string{"<plan-id>"}, Short: "Observe committed repair rows without changing receipt history", Flags: []cliFlag{{Name: "source", Value: "UUID", Short: "original source for read-only hosted recovery after execution history expires"}, {Name: "environment", Value: "NAME", Short: "configured environment with --source"}, {Name: "customer", Value: "UUID", Short: "configured customer with --source; empty selects account scope"}, {Name: "app", Value: "SLUG", Short: "use the hosted API and normal login"}, {Name: "url", Value: "URL", Short: "executor URL"}, {Name: "token-env", Value: "NAME", Short: "executor token environment variable"}, {Name: "digest", Value: "SHA256", Req: true, Short: "exact plan digest"}}},
			{Name: "replace", Positionals: []string{"<plan-id>"}, Short: "Prepare a linked replacement and disable further use of the old plan", Flags: []cliFlag{{Name: "app", Value: "SLUG", Short: "use the hosted API and normal login"}, {Name: "url", Value: "URL", Short: "executor URL"}, {Name: "token-env", Value: "NAME", Short: "executor token environment variable"}, {Name: "digest", Value: "SHA256", Req: true, Short: "exact parent plan digest"}, {Name: "repair-operation", Value: "UUID", Req: true, Short: "saved new replacement identity; reuse on response loss"}, {Name: "yes", Req: true, Bool: true, Short: "confirm replacement of this exact plan"}}},
			{Name: "resolve", Positionals: []string{"<plan-id>"}, Short: "Resolve apply outcome and permanently close an uncommitted plan", Flags: []cliFlag{{Name: "app", Value: "SLUG", Short: "use the hosted API and normal login"}, {Name: "url", Value: "URL", Short: "executor URL"}, {Name: "token-env", Value: "NAME", Short: "executor token environment variable"}, {Name: "digest", Value: "SHA256", Req: true, Short: "exact plan digest"}, {Name: "repair-operation", Value: "UUID", Short: "original apply identity; required for standalone resolution"}, {Name: "yes", Req: true, Bool: true, Short: "confirm permanent closure if not committed"}}},
			{Name: "rehearse", Positionals: []string{"<plan-id>"}, Short: "Rehearse exact candidates in an isolated database", Flags: []cliFlag{{Name: "app", Value: "SLUG", Short: "use the hosted API and normal login"}, {Name: "url", Value: "URL", Short: "executor URL"}, {Name: "token-env", Value: "NAME", Short: "executor token environment variable"}, {Name: "digest", Value: "SHA256", Req: true, Short: "exact plan digest"}}},
			{Name: "approve", Positionals: []string{"<plan-id>"}, Short: "Record approval for the exact rehearsed plan", Flags: []cliFlag{{Name: "app", Value: "SLUG", Short: "use the hosted API and normal login"}, {Name: "url", Value: "URL", Short: "executor URL"}, {Name: "token-env", Value: "NAME", Short: "executor token environment variable"}, {Name: "digest", Value: "SHA256", Req: true, Short: "exact plan digest"}, {Name: "yes", Req: true, Bool: true, Short: "confirm reviewed approval"}}},
			{Name: "apply", Positionals: []string{"<plan-id>"}, Short: "Atomically apply an approved plan with fresh row guards", Flags: []cliFlag{{Name: "app", Value: "SLUG", Short: "use the hosted API and normal login"}, {Name: "url", Value: "URL", Short: "executor URL"}, {Name: "token-env", Value: "NAME", Short: "executor token environment variable"}, {Name: "digest", Value: "SHA256", Req: true, Short: "exact plan digest"}, {Name: "repair-operation", Value: "UUID", Short: "stable ID required by standalone executor apply"}, {Name: "yes", Req: true, Bool: true, Short: "confirm correction submission"}}},
			{Name: "cancel-rehearsal", Positionals: []string{"<repair-id>"}, Short: "Cancel a scheduled rehearsal and await sandbox cleanup", Flags: []cliFlag{{Name: "app", Value: "SLUG", Req: true, Short: "hosted application"}, {Name: "digest", Value: "SHA256", Req: true, Short: "exact plan digest"}}},
			{Name: "reconcile", Positionals: []string{"<repair-id>"}, Short: "Read the application receipt and reconcile the hosted Operation", Flags: []cliFlag{{Name: "app", Value: "SLUG", Req: true, Short: "hosted application"}, {Name: "digest", Value: "SHA256", Req: true, Short: "exact plan digest"}}},
			{Name: "reject", Positionals: []string{"<repair-id>"}, Short: "Reject a hosted repair approval", Flags: []cliFlag{{Name: "app", Value: "SLUG", Req: true, Short: "hosted application"}, {Name: "digest", Value: "SHA256", Req: true, Short: "exact plan digest"}, {Name: "yes", Req: true, Bool: true, Short: "confirm rejection"}}},
		},
	},
	{
		// Not qualified for customer use (docs/gregale-commit.md).
		Name: "commit", DocSlug: "commit", Short: "Manage transactional PostgreSQL outbox sources (internal)", Audience: cliAudienceOperator,
		Subcommands: []cliSub{
			{Name: "add", Short: "Register a fixed app destination", Flags: []cliFlag{{Name: "name", Short: "account source name", Req: true, Value: "NAME"}, {Name: "destination", Short: "immutable destination (default operation)", Value: "DESTINATION", ClosedSet: []string{"operation", "event"}}, {Name: "operation-policy", Short: "required for operation destinations; forbidden for event destinations", Value: "NAME"}, {Name: "contract-version", Short: "immutable source contract version (default 1)", Value: "VERSION", ClosedSet: []string{"1", "2", "3"}}, {Name: "allow-tenant-selection", Short: "grant version 2 account-owner customer selection"}}},
			{Name: "connection", Short: "Seal database credentials from a file", Flags: []cliFlag{{Name: "file", Short: "connection URL file", Req: true, Value: "PATH"}}},
			{Name: "pause", Short: "Pause new acceptance"},
			{Name: "resume", Short: "Resume new acceptance"},
			{Name: "info", Short: "Inspect source health and pending/blocked work"},
			{Name: "doctor", Short: "Read-only source diagnostics and optional local database checks", Flags: []cliFlag{{Name: "file", Short: "local TLS PostgreSQL credential file; never uploaded", Value: "PATH"}}},
			{Name: "recovery-alerts", Short: "Manage saved historical alerts without polling", Flags: []cliFlag{{Name: "checkpoint", Value: "PATH", Short: "saved recovery watch checkpoint"}, {Name: "replay", Short: "emit pending historical alerts as JSON lines"}, {Name: "ack-alerts", Value: "PATH", Short: "atomically acknowledge exact incident_id/sequence entries"}}},
			{Name: "recovery-status", Short: "Read current delivery evidence for saved recovery attempts", Positionals: []string{"<source>"}, Flags: []cliFlag{{Name: "plan", Value: "PATH", Short: "reviewed recovery plan JSON"}, {Name: "result", Value: "PATH", Short: "saved apply result JSON"}, {Name: "resume", Value: "PATH", Short: "continue saved status unread items and failed reads"}, {Name: "refresh", Value: "PATH", Short: "reread saved status selection and track changes"}, {Name: "watch", Short: "monitor acknowledged recovery executions"}, {Name: "watch-diagnostics", Short: "watch until complete, fresh diagnostic coverage; enables watch and diagnostics"}, {Name: "checkpoint", Value: "PATH", Short: "atomically save watch progress for restart"}, {Name: "read-retries", Value: "N", Short: "total transient watch read retries (0..20; default 0)"}, {Name: "diagnostics", Short: "include bounded live delivery blocker diagnostics"}, {Name: "ack-alerts", Value: "PATH", Short: "exact alert acknowledgements JSON (requires checkpoint and resume or refresh)"}, {Name: "alerts-json", Short: "watch blocker lifecycle JSON lines on stderr (requires stall-threshold)"}, {Name: "stall-threshold", Value: "DURATION", Short: "persistent blocker alerts (100ms-24h; requires watch, diagnostics and max-diagnostic-age)"}, {Name: "max-diagnostic-age", Value: "DURATION", Short: "diagnostic sample age limit (100ms-24h; requires diagnostics)"}, {Name: "max-observation-age", Value: "DURATION", Short: "watch evidence age limit (100ms-24h; default disabled)"}, {Name: "interval", Value: "DURATION", Short: "watch interval (100ms-1m; default 1s)"}, {Name: "limit", Value: "N", Short: "subscriber observations (1..50; default 50)"}, {Name: "recipient-pages", Value: "N", Short: "receipt pages per item (1..20; default 1)"}, {Name: "timeout", Value: "DURATION", Short: "overall timeout (default 2m)"}}},
			{Name: "recovery-apply", Short: "Apply freshly revalidated reviewed recovery actions", Positionals: []string{"<source>"}, Flags: []cliFlag{{Name: "plan", Value: "PATH", Short: "reviewed recovery plan JSON"}, {Name: "yes", Short: "confirm recovery submissions"}, {Name: "limit", Value: "N", Short: "eligible items examined (1..50; default 50)"}, {Name: "recipient-pages", Value: "N", Short: "receipt pages per item (1..20; default 1)"}, {Name: "timeout", Value: "DURATION", Short: "overall timeout (default 2m)"}}},
			{Name: "recovery-plan", Short: "Plan selective recovery from fresh receipt evidence", Positionals: []string{"<source>"}, Flags: []cliFlag{{Name: "report", Value: "PATH", Short: "saved delivery report; fixes selection and filter"}, {Name: "recipient-pages", Value: "N", Short: "recipient pages per publication (1..20; default 1)"}, {Name: "timeout", Value: "DURATION", Short: "overall read timeout (default 2m)"}}},
			{Name: "delivery-report", Short: "Sample recent publication subscriber outcomes", Positionals: []string{"<source>"}, Flags: []cliFlag{{Name: "refresh", Value: "PATH", Short: "reread saved selection with fresh observations"}, {Name: "resume", Value: "PATH", Short: "resume saved report; fixes selection and filter"}, {Name: "recipient-pages", Value: "N", Short: "recipient pages per publication (1..20; default 1)"}, {Name: "limit", Value: "N", Short: "publications per page (1..200; default 50)"}, {Name: "before", Value: "CURSOR", Short: "history next_before cursor"}, {Name: "subscription-id", Value: "UUID", Short: "filter original subscriber"}, {Name: "timeout", Value: "DURATION", Short: "overall read timeout (default 2m)"}}},
			{Name: "history", Short: "List retained publication acceptance receipts", Positionals: []string{"<source>"}, Flags: []cliFlag{{Name: "before", Short: "next_before continuation cursor", Value: "CURSOR"}, {Name: "limit", Short: "receipts per page (1..200; default 50)", Value: "N"}}},
			{Name: "inspect", Short: "Inspect event acceptance, retained execution and blocked observations"},
			{Name: "wait", Short: "Wait without cancelling durable work on timeout", Flags: []cliFlag{{Name: "subscription-id", Short: "original application subscriber; requires --until completed", Value: "UUID"}, {Name: "until", Short: "accepted or completed", Value: "STATE"}, {Name: "timeout", Short: "maximum wait (default 2m)", Value: "D"}, {Name: "interval", Short: "poll interval (default 1s)", Value: "D"}}},
			{Name: "blocked", Short: "Inspect the bounded blocked-event snapshot"},
			{Name: "replay", Short: "Request durable replay after correcting an unaccepted event"},
			{Name: "receipt", Short: "Recover a source event acceptance receipt"},
			{Name: "operation", Short: "Inspect durable execution status"},
		},
	},
	{
		// ADR-20261112140000; dark behind the postgres_changes platform flag.
		// Callable but out of customer discovery until launch, like other
		// previews.
		Name: "postgres-changes", DocSlug: "postgres-changes", Short: "Capture Postgres row changes into an app queue (preview)", Audience: cliAudienceOperator,
		Subcommands: []cliSub{
			{Name: "apply", Short: "Apply gregale.yaml's postgres_changes block", Flags: []cliFlag{{Name: "app", Value: "SLUG", Short: "app slug (defaults to the linked app)"}, {Name: "path", Value: "DIR", Short: "directory holding gregale.yaml (default .)"}, {Name: "connection-url-env", Value: "VAR", Short: "local variable holding the owner URL of a database you run"}}},
			{Name: "status", Short: "Show capture, relay health and backlog", Flags: []cliFlag{{Name: "app", Value: "SLUG", Short: "app slug (defaults to the linked app)"}}},
			{Name: "install", Short: "Install capture on a database you run; uploads only the relay login", Flags: []cliFlag{{Name: "app", Value: "SLUG", Short: "app slug (defaults to the linked app)"}, {Name: "connection-url-env", Value: "VAR", Short: "local variable holding the owner URL (default: the manifest's connection_url_env)"}}},
			{Name: "uninstall", Short: "Stop capture and remove triggers and the relay login", Flags: []cliFlag{{Name: "app", Value: "SLUG", Short: "app slug (defaults to the linked app)"}, {Name: "connection-url-env", Value: "VAR", Short: "local variable holding the owner URL (default: the manifest's connection_url_env)"}}},
		},
		Examples: []string{"gregale postgres-changes apply", "ORDERS_DATABASE_URL=postgres://... gregale postgres-changes install --connection-url-env ORDERS_DATABASE_URL", "gregale postgres-changes status --app orders-worker"},
	},
	{
		Name:    "events",
		DocSlug: "events",
		Short:   "Publish events, test routing, inspect deliveries and backfill",
		Subcommands: []cliSub{
			{Name: "test", Short: "Test local event subscriptions against JSON fixtures offline", Flags: []cliFlag{
				{Name: "fixtures", Short: "JSON file of named events and their expected routing outcomes", Req: true, Value: "PATH"},
				{Name: "manifest", Short: "manifest path (defaults to gregale.yaml, gregale.yml or gregale.toml in the current directory)", Value: "PATH"},
			}, Examples: []string{"gregale event test --fixtures fixtures/events.json"}},
			{Name: "preview", Short: "Preview account-wide event routing without publishing", Flags: []cliFlag{
				{Name: "id", Short: "event id to use when filters inspect the CloudEvents id", Value: "ID"},
				{Name: "source", Short: "event source (or first positional argument)", Value: "SOURCE"},
				{Name: "type", Short: "event type (or second positional argument)", Value: "TYPE"},
				{Name: "data", Short: "JSON event data (inline | @file | -)", Req: true, Value: "J|@file|-"},
				{Name: "time", Short: "event time (RFC3339; defaults to server time)", Value: "RFC3339"},
			}},
			{Name: "replay-preview", Short: "Preview retained events for one subscription without delivering", Positionals: []string{"<app>"}, Flags: []cliFlag{
				{Name: "subscription-id", Short: "target ordinary application subscription UUID", Req: true, Value: "UUID"},
				{Name: "from", Short: "inclusive acceptance timestamp", Req: true, Value: "RFC3339"},
				{Name: "until", Short: "exclusive acceptance timestamp", Req: true, Value: "RFC3339"},
				{Name: "after", Short: "opaque continuation cursor; keep target and range unchanged", Value: "CURSOR"},
				{Name: "limit", Short: "envelopes examined per page (1..100; default 50)", Value: "N"},
			}},
			{Name: "workflow-replay-preview", Short: "Preview workflow event recipients without starting runs", Notes: []string{"Shows captured recipients and admission status."}, Positionals: []string{"<app>"}, Flags: []cliFlag{
				{Name: "workflow-name", Short: "workflow name from captured event recipient snapshots", Req: true, Value: "NAME"},
				{Name: "from", Short: "inclusive acceptance timestamp", Req: true, Value: "RFC3339"},
				{Name: "until", Short: "exclusive acceptance timestamp", Req: true, Value: "RFC3339"},
				{Name: "after", Short: "opaque continuation cursor; keep app, workflow and range unchanged", Value: "CURSOR"},
				{Name: "limit", Short: "envelopes examined per page (1..100; default 50)", Value: "N"},
			}},
			{Name: "backfill", Short: "Create a durable bounded delivery job for matching retained events", Positionals: []string{"<app>"}, Flags: []cliFlag{{Name: "allow-expired", Bool: true, Short: "explicitly bypass captured delivery age"},
				{Name: "subscription-id", Short: "target ordinary application subscription UUID", Req: true, Value: "UUID"},
				{Name: "from", Short: "inclusive platform acceptance timestamp", Req: true, Value: "RFC3339"},
				{Name: "until", Short: "exclusive platform acceptance timestamp", Req: true, Value: "RFC3339"},
				{Name: "yes", Short: "confirm that matching historical events may invoke this consumer", Req: true, Bool: true},
			}},
			{Name: "workflow-backfill", Short: "Start event-triggered workflow runs for past events", Positionals: []string{"<app>"}, Flags: []cliFlag{
				{Name: "workflow-name", Value: "NAME", Short: "target event-triggered workflow", Req: true},
				{Name: "from", Value: "RFC3339", Short: "inclusive acceptance time", Req: true},
				{Name: "until", Value: "RFC3339", Short: "exclusive acceptance time", Req: true},
				{Name: "yes", Bool: true, Short: "confirm that matching past events may start runs", Req: true},
			}},
			{Name: "backfill-status", Short: "Read durable event backfill progress", Positionals: []string{"<job-id>"}},
			{Name: "backfill-items", Short: "Inspect paginated per-envelope outcomes for a backfill job", Positionals: []string{"<job-id>"}, Flags: []cliFlag{
				{Name: "state", Short: "filter by a routing outcome state", Value: "STATE"},
				{Name: "limit", Short: "items per page (1..100; default 50)", Value: "N"},
				{Name: "after", Short: "opaque continuation cursor; keep job and state unchanged", Value: "CURSOR"},
			}},
			{Name: "backfill-retry", Short: "Retry a bounded batch of failed backfill deliveries", Positionals: []string{"<job-id>"}, Flags: []cliFlag{
				{Name: "limit", Short: "failed routing recipients to requeue (1..100; default 100)", Value: "N"},
				{Name: "yes", Short: "confirm requeueing failed event deliveries", Req: true, Bool: true},
			}},
			{Name: "backfill-cancel", Short: "Cancel a running backfill; admitted deliveries finish", Positionals: []string{"<job-id>"}, Flags: []cliFlag{
				{Name: "yes", Short: "confirm dropping the job's undelivered events", Req: true, Bool: true},
			}},
			{Name: "retention", Short: "Inspect receipt expiry, backfill holds and account storage", Flags: []cliFlag{
				{Name: "source", Short: "exact event source", Value: "SOURCE"},
				{Name: "app", Short: "receipt application filter; storage remains account-wide", Value: "APP"},
				{Name: "window", Short: "expiry lookahead (1s..720h; default 24h)", Value: "DURATION"},
				{Name: "limit", Short: "maximum sampled receipts (1..100)", Value: "N"}}},
			{Name: "publish-app-verify", Short: "Compare a publish file with retained content without publishing", Positionals: []string{"<app>"}, Flags: []cliFlag{{Name: "expected-accepted-at", Value: "RFC3339", Short: "Pin the exact accepted_at from the saved receipt"}, {Name: "file", Value: "PATH", Short: "Original publish JSON with key, type and data"}}, Examples: []string{"gregale event publication verify my-app --file event.json --json"}},
			{Name: "publish-app-status", Short: "Reconcile retained publication and consumer evidence", Notes: []string{"Does not submit an event."}, Positionals: []string{"<app>"}, Flags: []cliFlag{{Name: "expected-accepted-at", Value: "RFC3339", Short: "Pin the exact accepted_at from the saved receipt"}, {Name: "key", Value: "KEY", Short: "Original exact application producer key"}, {Name: "after", Value: "CURSOR", Short: "Continue the recipient evidence page"}, {Name: "limit", Value: "N", Short: "Recipients per page (1..200; default 100)"}}, Examples: []string{"gregale event publication get my-app --key order-123-created --json"}},
			{Name: "publish-app", Short: "Publish an event using a durable application-scoped producer key", Positionals: []string{"<app>"}, Flags: []cliFlag{{Name: "file", Value: "PATH", Short: "JSON event with a stable key, type and data"}}, Examples: []string{"gregale event publish-app my-app --file event.json --json"}},
			{Name: "publish-batch", Short: "Publish a bounded JSONL batch with per-event results", Flags: []cliFlag{{Name: "file", Short: "JSONL file or - for stdin; stable ids required", Value: "FILE", Req: true}}},
			{Name: "publish", Short: "Publish one event", Notes: []string{"SOURCE and TYPE can be positional; the ID is generated by default."}, Flags: []cliFlag{
				{Name: "id", Short: "stable event id (generated when omitted)", Value: "ID"},
				{Name: "source", Short: "event source (or first positional argument)", Value: "SOURCE"},
				{Name: "type", Short: "event type (or second positional argument)", Value: "TYPE"},
				{Name: "data", Short: "JSON event data (inline | @file | -)", Req: true, Value: "J|@file|-"},
				{Name: "time", Short: "event time (RFC3339; defaults to server time)", Value: "RFC3339"},
			}},

			{Name: "subscription-pause", Short: "Pause new routing admissions for one event consumer", Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "yes", Short: "confirm pausing subscription delivery", Req: true, Bool: true}}},
			{Name: "subscription-resume", Short: "Resume one consumer with paced backlog draining", Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "rate", Short: "admissions per second (0..100; default 10; 0 removes pacing)", Value: "N"}, {Name: "yes", Short: "confirm resuming subscription delivery", Req: true, Bool: true}}},
			{Name: "schema-rollout-preview", Short: "Preview schema version coverage and validate payload samples", Positionals: []string{"<source>", "<type>"}, Flags: []cliFlag{{Name: "version", Value: "VERSION", Short: "proposed or registered version", Req: true}, {Name: "schema", Value: "JSON|@FILE|-", Short: "proposed schema; omitted uses registry"}, {Name: "samples", Value: "JSON|@FILE|-", Short: "array of event data samples"}, {Name: "from", Value: "RFC3339", Short: "retained acceptance start"}, {Name: "until", Value: "RFC3339", Short: "exclusive retained acceptance end"}, {Name: "retained-limit", Value: "N", Short: "1..100 matching payloads; default 100"}}},
			{Name: "subscription-versions-status", Short: "Inspect schema version selection", Positionals: []string{"<app>", "<subscription-id>"}},
			{Name: "subscription-versions-set", Short: "Select schema versions for future events", Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "versions", Value: "v1,v2", Short: "up to 16 unique version identifiers"}, {Name: "yes", Short: "confirm selection"}}},
			{Name: "subscription-versions-reset", Short: "Accept all schema versions for future events", Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "yes", Short: "confirm reset"}}},
			{Name: "subscription-retry-status", Short: "Inspect retry policy for future event routing", Positionals: []string{"<app>", "<subscription-id>"}},
			{Name: "subscription-retry-reset", Short: "Restore legacy retry defaults for future events", Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "yes", Short: "confirm retry policy reset"}}},
			{Name: "subscription-circuit-status", Short: "Show consumer circuit breaker state", Positionals: []string{"<app>", "<subscription-id>"}},
			{Name: "subscription-circuit-set", Short: "Enable automatic consumer routing circuit breaker", Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "failure-threshold-pct", Value: "N", Short: "failure percentage (default 50)"}, {Name: "min-samples", Value: "N", Short: "minimum outcomes (default 20)"}, {Name: "window-seconds", Value: "N", Short: "observation window (default 300)"}, {Name: "cooldown-seconds", Value: "N", Short: "cooldown (default 60)"}, {Name: "probe-successes", Value: "N", Short: "required successes (default 3)"}, {Name: "recovery-max-rate", Value: "N", Short: "maximum routes per second (default 10)"}, {Name: "recovery-seconds", Value: "N", Short: "recovery duration (default 60)"}, {Name: "yes", Short: "confirm change", Bool: true, Req: true}}},
			{Name: "subscription-circuit-disable", Short: "Disable automatic consumer routing circuit breaker", Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "yes", Short: "confirm change", Bool: true, Req: true}}},
			{Name: "subscription-circuit-reset", Short: "Close enabled circuit breaker and reset observation window", Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "yes", Short: "confirm change", Bool: true, Req: true}}},
			{Name: "subscription-retry-set", Short: "Configure bounded routing retries for future events", Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "max-delivery-age", Value: "DURATION", Short: "wall-clock age from acceptance (up to 720h; 0 disables expiry)"}, {Name: "max-attempts", Value: "N", Short: "1..100"}, {Name: "initial-backoff", Value: "DURATION", Short: "initial delay"}, {Name: "max-backoff", Value: "DURATION", Short: "maximum delay (up to 1h)"}, {Name: "max-retry-duration", Value: "DURATION", Short: "attempt-time plus scheduled-delay budget (up to 7d; 0 disables)"}, {Name: "jitter", Short: "spread retries (default true)"}, {Name: "yes", Short: "confirm retry policy change"}}},
			{Name: "subscription-lineage-case-backfill-pause", Short: "Pause a retained lineage diagnostic scan", Positionals: []string{"<app>", "<subscription-id>", "<request-id>"}, Flags: []cliFlag{{Name: "expected-created-at", Value: "TIMESTAMP", Short: "original RFC3339 creation timestamp from the reviewed scan"}}},
			{Name: "subscription-lineage-case-backfill-resume", Short: "Resume a retained lineage diagnostic scan", Positionals: []string{"<app>", "<subscription-id>", "<request-id>"}, Flags: []cliFlag{{Name: "expected-created-at", Value: "TIMESTAMP", Short: "original RFC3339 creation timestamp from the reviewed scan"}}},
			{Name: "subscription-lineage-case-backfill-cancel", Short: "Cancel a retained lineage diagnostic scan", Positionals: []string{"<app>", "<subscription-id>", "<request-id>"}, Flags: []cliFlag{{Name: "expected-created-at", Value: "TIMESTAMP", Short: "original RFC3339 creation timestamp from the reviewed scan"}}},
			{Name: "subscription-lineage-case-backfill", Short: "Inspect latest lineage diagnostic scan", Positionals: []string{"<app>", "<subscription-id>"}},
			{Name: "subscription-lineage-case-backfill-request", Short: "Backfill missing lineage diagnostics from retained evidence", Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "request-id", Value: "UUID", Short: "stable scan identity"}, {Name: "expected-previous-request-id", Value: "UUID", Short: "reviewed completed, cancelled or expired scan identity"}}},
			{Name: "subscription-lineage-retry-preview", Short: "Preview retained unresolved lineage cases", Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "limit", Value: "N", Short: "page size (default 50, maximum 200)"}, {Name: "after", Value: "ID", Short: "exclusive outbox cursor"}, {Name: "reason", Value: "CODE", Short: "exact case reason filter"}}},
			{Name: "subscription-lineage-retry-export", Short: "Save a guarded preview as a reviewable retry request", Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "file", Value: "PATH", Short: "new scoped retry file (never overwrite)"}, {Name: "raw", Short: "legacy unscoped API body"}, {Name: "limit", Value: "N", Short: "selected cases (default 50, maximum 200)"}, {Name: "after", Value: "ID", Short: "exclusive outbox cursor"}, {Name: "reason", Value: "CODE", Short: "exact case reason filter"}}},
			{Name: "subscription-lineage-retry-control-plan-export", Short: "Save fixed guarded controls from one attention page", Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "file", Value: "PATH", Short: "new private plan file (never overwrite)"}, {Name: "action", Value: "ACTION", Short: "pause, resume or cancel"}, {Name: "attention", Value: "WARNING", Short: "any, stalled or retention_risk (default any)"}, {Name: "status", Value: "STATE", Short: "pending or paused"}, {Name: "limit", Value: "N", Short: "fixed jobs (default 50, maximum 200)"}, {Name: "after", Value: "CURSOR", Short: "attention-list cursor"}, {Name: "timeout", Value: "DURATION", Short: "total duration (default 2m)"}}},
			{Name: "subscription-lineage-retry-control-plan-apply", Short: "Apply a reviewed fixed control plan with independent results", Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "report", Value: "PATH", Short: "new private durable execution report"}, {Name: "resume-report", Value: "PATH", Short: "inspect prior report before retry; requires new --report"}, {Name: "file", Value: "PATH", Short: "reviewed plan; unchanged on apply"}, {Name: "timeout", Value: "DURATION", Short: "total duration (default 2m)"}}},
			{Name: "subscription-lineage-retry-control-plan-preflight", Short: "Check reviewed commands with read-only job and receipt inspection", Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "file", Value: "PATH", Short: "reviewed plan; unchanged on preflight"}, {Name: "timeout", Value: "DURATION", Short: "total duration (default 2m)"}}},
			{Name: "subscription-lineage-retry-control-plan-reconcile", Short: "Reconcile execution evidence with read-only receipt inspection", Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "file", Value: "PATH", Short: "unchanged reviewed plan"}, {Name: "source-report", Value: "PATH", Short: "previous matching execution report"}, {Name: "report", Value: "PATH", Short: "new private reconciled report; never overwrite"}, {Name: "timeout", Value: "DURATION", Short: "total duration (default 2m)"}}},
			{Name: "subscription-lineage-retry-jobs", Short: "List retained bulk lineage retry job summaries", Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "attention", Value: "WARNING", Short: "any, stalled or retention_risk (active jobs only)"}, {Name: "status", Value: "STATE", Short: "pending, paused, completed or cancelled (default all)"}, {Name: "limit", Value: "N", Short: "page size (default 50, maximum 200)"}, {Name: "after", Value: "CURSOR", Short: "continuation cursor from the previous page"}}},
			{Name: "subscription-lineage-retry-preflight", Short: "Check a saved retry request without changing it", Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "file", Value: "PATH", Short: "scoped retry file or legacy request body"}, {Name: "timeout", Value: "DURATION", Short: "maximum preflight duration (default 2m)"}}},
			{Name: "subscription-lineage-retry-job-create", Short: "Submit a reviewed fixed lineage retry selection", Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "file", Value: "PATH", Short: "scoped retry file or legacy request body (maximum 200)"}}},
			{Name: "subscription-lineage-retry-job-controls-inspect", Short: "Inspect or compare saved control history offline", Flags: []cliFlag{{Name: "file", Value: "PATH", Short: "saved control-history artifact (local read only)"}, {Name: "compare", Value: "BASELINE_PATH", Short: "earlier artifact with the same job scope and filters"}}},
			{Name: "subscription-lineage-retry-job-controls-export", Short: "Export a guarded private control-history snapshot", Positionals: []string{"<app>", "<subscription-id>", "<request-id>"}, Flags: []cliFlag{{Name: "file", Value: "PATH", Short: "new private JSON artifact (never overwrite)"}, {Name: "expected-created-at", Value: "TIMESTAMP", Short: "required original job creation timestamp"}, {Name: "action", Value: "ACTION", Short: "exact action: pause, resume or cancel"}, {Name: "actor-id", Value: "UUID_OR_STORE", Short: "exact original actor identity"}, {Name: "credential-type", Value: "TYPE", Short: "exact original credential type"}, {Name: "timeout", Value: "DURATION", Short: "maximum export duration (default 2m)"}}},
			{Name: "subscription-lineage-retry-job-controls", Short: "List retained immutable bulk retry command receipts", Positionals: []string{"<app>", "<subscription-id>", "<request-id>"}, Flags: []cliFlag{{Name: "action", Value: "ACTION", Short: "exact action: pause, resume or cancel"}, {Name: "actor-id", Value: "UUID_OR_STORE", Short: "exact original actor identity"}, {Name: "credential-type", Value: "TYPE", Short: "exact original credential type"}, {Name: "expected-created-at", Value: "TIMESTAMP", Short: "required original job creation timestamp"}, {Name: "limit", Value: "N", Short: "page size (default 50, maximum 200)"}, {Name: "after", Value: "SEQUENCE", Short: "exclusive recorded command sequence"}}},
			{Name: "subscription-lineage-retry-job-pause", Short: "Pause unprocessed bulk lineage retries", Positionals: []string{"<app>", "<subscription-id>", "<request-id>"}, Flags: []cliFlag{{Name: "expected-created-at", Value: "TIMESTAMP", Short: "original RFC3339 creation timestamp from the reviewed job"}, {Name: "command-id", Value: "UUID", Short: "optional immutable receipt identity; reuse after timeouts"}}},
			{Name: "subscription-lineage-retry-job-resume", Short: "Resume a paused bulk lineage retry job", Positionals: []string{"<app>", "<subscription-id>", "<request-id>"}, Flags: []cliFlag{{Name: "expected-created-at", Value: "TIMESTAMP", Short: "original RFC3339 creation timestamp from the reviewed job"}, {Name: "command-id", Value: "UUID", Short: "optional immutable receipt identity; reuse after timeouts"}}},
			{Name: "subscription-lineage-retry-job-cancel", Short: "Cancel unprocessed lineage retries", Positionals: []string{"<app>", "<subscription-id>", "<request-id>"}, Flags: []cliFlag{{Name: "command-id", Value: "UUID", Short: "optional reusable UUID for an immutable control receipt"}, {Name: "expected-created-at", Value: "TIMESTAMP", Short: "original RFC3339 creation timestamp from the reviewed job"}}},
			{Name: "subscription-lineage-retry-job-export", Short: "Export current guards for remaining cases from a finished job", Positionals: []string{"<app>", "<subscription-id>", "<source-request-id>"}, Flags: []cliFlag{{Name: "file", Value: "PATH", Short: "new scoped retry file (never overwrite)"}, {Name: "raw", Short: "legacy unscoped API body without provenance"}, {Name: "expected-created-at", Value: "TIMESTAMP", Short: "required reviewed source creation timestamp"}, {Name: "outcomes", Value: "STATES", Short: "original outcomes (default unresolved,conflict,changed,unavailable; cancelled also allowed)"}, {Name: "timeout", Value: "DURATION", Short: "maximum export duration (default 2m)"}}},
			{Name: "subscription-lineage-retry-job-watch", Short: "Watch a retained bulk retry job and summarize outcomes", Positionals: []string{"<app>", "<subscription-id>", "<request-id>"}, Flags: []cliFlag{{Name: "timeout", Value: "DURATION", Short: "maximum watch duration (default 10m)"}, {Name: "poll-interval", Value: "DURATION", Short: "delay between reads (default 2s, between 1s and 1h)"}, {Name: "expected-created-at", Value: "TIMESTAMP", Short: "optional reviewed original RFC3339 creation timestamp"}}},
			{Name: "subscription-lineage-retry-job", Short: "Inspect durable lineage retry progress", Positionals: []string{"<app>", "<subscription-id>", "<request-id>"}},
			{Name: "subscription-lineage-cases", Short: "List retained lineage repair cases", Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "limit", Value: "N", Short: "page size (default 50, maximum 200)"}, {Name: "after", Value: "ID", Short: "exclusive outbox cursor"}}},
			{Name: "subscription-lineage-retry", Short: "Retry one reviewed lineage case", Positionals: []string{"<app>", "<subscription-id>", "<outbox-id>"}, Flags: []cliFlag{{Name: "request-id", Value: "UUID", Short: "stable request identity"}, {Name: "expected-revision", Value: "N", Short: "reviewed case revision"}, {Name: "expected-diagnostic-id", Value: "UUID", Short: "incarnation guard for a backfilled case"}}},
			{Name: "subscription-execution-reconciliation", Short: "Inspect durable execution coverage reconciliation", Positionals: []string{"<app>", "<subscription-id>"}},
			{Name: "subscription-reconcile-execution", Short: "Request a forward-only execution coverage boundary", Positionals: []string{"<app>", "<subscription-id>"}},
			{Name: "subscription-execution-health", Short: "Inspect executions, handler outcomes, and active retry-job health", Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "window", Value: "5m|15m|1h|6h|24h", Short: "attempt and completion window (default 5m)"}}},
			{Name: "delivery-health-alerts", Short: "Inspect, replay, or acknowledge a local delivery health alert queue", Flags: []cliFlag{{Name: "checkpoint", Value: "PATH", Short: "delivery health checkpoint"}, {Name: "replay", Short: "replay pending JSON lines"}, {Name: "ack-alerts", Value: "PATH", Short: "exact acknowledgements JSON"}}},
			{Name: "delivery-retry", Short: "Retry a deferred delivery using its current secret token", Positionals: []string{"<app>", "<invocation-id>"}, Flags: []cliFlag{{Name: "request-file", Value: "PATH", Short: "protected JSON file containing token and non-sensitive reason"}}},
			{Name: "delivery-dead-letter", Short: "Dead-letter a deferred delivery using its current secret token", Positionals: []string{"<app>", "<invocation-id>"}, Flags: []cliFlag{{Name: "request-file", Value: "PATH", Short: "protected JSON file containing token and non-sensitive reason"}}},
			{Name: "deadline-alert-investigate", Short: "Inspect deadline identities and blockers for a saved Go alert", Positionals: []string{"<app>"}, Flags: []cliFlag{{Name: "alert-file", Value: "PATH", Short: "single Go/CLI lifecycle alert JSON object (maximum 64 KiB)"}, {Name: "limit", Value: "N", Short: "current recipients per page (default 50; 1..100, or 1..50 with explain)"}, {Name: "cursor", Value: "CURSOR", Short: "opaque next_cursor for the same app, alert selection and limit"}, {Name: "explain", Short: "read acceptance-guarded blocker explanations for this page"}}},
			{Name: "subscription-delivery-health", Short: "Inspect routing, executions, retry jobs, and pending blockers", Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "deadline-expired-ratio-threshold", Value: "PERCENT", Short: "expired percentage warning, 0.01..100 (two decimal places); zero disables"}, {Name: "deadline-expired-ratio-recovery", Value: "PERCENT", Short: "inclusive percentage below warning; default warning minus 0.01 percentage points"}, {Name: "deadline-expired-ratio-min-recipients", Value: "N", Short: "required minimum pending recipients with deadlines, 1..9007199254740991"}, {Name: "deadline-window", Value: "DURATION", Short: "upcoming horizon, whole milliseconds 100ms-24h; required for deadline alerts"}, {Name: "deadline-upcoming-threshold", Value: "N", Short: "upcoming deadline count warning; zero disables"}, {Name: "deadline-expired-threshold", Value: "N", Short: "all expired deadline count warning; zero disables"}, {Name: "deadline-upcoming-recovery", Value: "N", Short: "inclusive recovery count below upcoming warning; default warning minus one"}, {Name: "deadline-expired-recovery", Value: "N", Short: "inclusive recovery count below expired warning; default warning minus one"}, {Name: "deadline-upcoming-reason", Value: "REASON=N", Short: "repeatable upcoming reason count warning"}, {Name: "deadline-expired-reason", Value: "REASON=N", Short: "repeatable expired reason count warning"}, {Name: "deadline-upcoming-reason-recovery", Value: "REASON=N", Short: "repeatable inclusive recovery count for enabled upcoming reason"}, {Name: "deadline-expired-reason-recovery", Value: "REASON=N", Short: "repeatable inclusive recovery count for enabled expired reason"}, {Name: "deadline-sustain", Value: "DURATION", Short: "deadline warning confirmation, 100ms-24h; default 1m"}, {Name: "deadline-recovery-sustain", Value: "DURATION", Short: "deadline recovery confirmation, 100ms-24h; default 1m"}, {Name: "renewal-rejection-threshold", Value: "FRACTION", Short: "recorded renewal rejection fraction threshold (0..1)"}, {Name: "lease-expiry-rate-threshold", Value: "RATE", Short: "recorded lease expiry transitions per second"}, {Name: "renewal-min-samples", Value: "N", Short: "minimum recorded renewal attempts (default 10)"}, {Name: "processing-window-sustain", Value: "DURATION", Short: "breach and recovery confirmation duration (at least 1m)"}, {Name: "processing-metrics-recording-since", Value: "RFC3339", Short: "manual recording coverage override; default uses verified server inventory"}, {Name: "processing-oldest-threshold", Value: "DURATION", Short: "oldest active processing attempt age; confirms for 30s"}, {Name: "processing-lease-risk-threshold", Value: "DURATION", Short: "sustained nonzero leases in their final third (capped at 30s)"}, {Name: "processing-expired-threshold", Value: "DURATION", Short: "sustained expired processing leases"}, {Name: "lineage-stalled-threshold", Value: "N", Short: "stalled pending retry-job count threshold"}, {Name: "lineage-retention-risk-threshold", Value: "N", Short: "active retry-job retention-risk count threshold"}, {Name: "lineage-paused-threshold", Value: "DURATION", Short: "sustained nonzero paused retry-job backlog"}, {Name: "receipt-budget-full-threshold", Value: "DURATION", Short: "sustained full capacity-command receipt budget"}, {Name: "receipt-budget-remaining-threshold", Value: "N", Short: "warn below N remaining receipt slots (1..128; zero disables)"}, {Name: "receipt-budget-low-sustain", Value: "DURATION", Short: "confirm low remaining slots (default 30s when enabled)"}, {Name: "receipt-budget-recovery-threshold", Value: "N", Short: "opt-in recovery at N remaining slots; N must be at least the warning threshold"}, {Name: "receipt-budget-recovery-sustain", Value: "DURATION", Short: "fresh recovery confirmation (default 30s when recovery enabled)"}, {Name: "window", Short: "5m|15m|1h|6h|24h", Value: "WINDOW"}, {Name: "watch", Short: "watch configured local health thresholds"}, {Name: "alerts-json", Short: "lifecycle alert JSON lines on stderr"}, {Name: "confirmation-progress", Short: "live delivery-health confirmation details on text stdout; omit with --json"}, {Name: "interval", Value: "DURATION", Short: "poll interval (100ms-1m)"}, {Name: "timeout", Value: "DURATION", Short: "watch deadline (up to 24h)"}, {Name: "max-age", Value: "DURATION", Short: "maximum sample age"}, {Name: "oldest-pending-threshold", Value: "DURATION", Short: "pending acceptance age threshold"}, {Name: "retrying-threshold", Value: "N", Short: "retained retrying execution threshold"}, {Name: "dead-letters-threshold", Value: "N", Short: "retained dead-letter execution threshold"}, {Name: "pause-threshold", Value: "DURATION", Short: "subscription pause duration threshold"}, {Name: "circuit-threshold", Value: "DURATION", Short: "locally sampled circuit restriction duration"}, {Name: "capacity-threshold", Value: "DURATION", Short: "locally sampled capacity wait duration"}, {Name: "waiting-reason-count", Value: "REASON=N", Short: "repeatable pending reason count threshold"}, {Name: "waiting-reason-duration", Value: "REASON=DURATION", Short: "repeatable sustained nonzero reason threshold"}, {Name: "checkpoint", Value: "PATH", Short: "persist delivery health watch state"}, {Name: "resume", Short: "resume checkpoint with fresh evidence"}, {Name: "ack-inbox", Value: "PATH", Short: "live acknowledgement JSON batch; requires checkpoint"}, {Name: "slo-routing-latency", Value: "DURATION", Short: "recorded routing p95 target"}, {Name: "slo-completion-latency", Value: "DURATION", Short: "successful completion p95 target"}, {Name: "slo-retry-rate", Value: "N", Short: "routing retries/second target"}, {Name: "slo-dead-letter-rate", Value: "N", Short: "dead letters/second target"}, {Name: "slo-routing-failure-budget", Value: "PERCENT", Short: "terminal routing failure budget"}, {Name: "slo-min-samples", Value: "N", Short: "minimum window samples"}, {Name: "slo-sustain", Value: "DURATION", Short: "sustained fresh breach duration"}}},
			{Name: "subscription-health", Short: "Inspect consumer backlog, routing rates, latency, and pause duration", Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "window", Short: "5m|15m|1h|6h|24h", Value: "WINDOW"}}},
			{Name: "subscription-status", Short: "Inspect delivery pause, pacing, and oldest waiting event", Positionals: []string{"<app>", "<subscription-id>"}},
			{Name: "subscription-capacity", Short: "Set a lower live-delivery limit for one subscription", Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "command-id", Value: "UUID", Short: "retain original outcome; reuse unchanged on uncertain response"}, {Name: "expected-max-pending", Value: "N", Short: "reviewed saved setting; use with expected-plan-max-pending"}, {Name: "expected-plan-max-pending", Value: "N", Short: "reviewed plan ceiling; use with expected-max-pending"}, {Name: "max-pending", Value: "N", Short: "pending plus dispatching ceiling; 0 restores plan default"}, {Name: "yes", Short: "confirm changing subscription capacity"}}},
			{Name: "subscription-capacity-commands", Short: "List a page of retained original capacity-command receipts", Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "outcome", Value: "FILTER", Short: "any (default), applied or unchanged"}, {Name: "limit", Value: "N", Short: "receipts per page (default 25; maximum 100)"}, {Name: "after", Value: "CURSOR", Short: "next_after for the same app, subscription and outcome filter"}, {Name: "timeout", Value: "DURATION", Short: "total read deadline (default 5s; maximum 1m)"}}},
			{Name: "subscription-capacity-command", Short: "Read retained capacity-command evidence without changing anything", Positionals: []string{"<app>", "<subscription-id>", "<command-id>"}, Flags: []cliFlag{{Name: "timeout", Value: "DURATION", Short: "total read deadline (default 5s; maximum 1m)"}}},
			{Name: "subscription-capacity-preview", Short: "Preview delivery capacity and command receipt budget", Notes: []string{"Does not change controls."}, Positionals: []string{"<app>", "<subscription-id>"}, Flags: []cliFlag{{Name: "max-pending", Value: "N", Short: "proposed live ceiling; 0 restores plan default"}, {Name: "timeout", Value: "DURATION", Short: "total read deadline (default 5s)"}, {Name: "max-age", Value: "DURATION", Short: "maximum pressure snapshot age (default 30s)"}}},
			{Name: "recovery-preview", Short: "Preview a bounded selection of failed event consumers", Positionals: []string{"<app>"}, Flags: []cliFlag{
				{Name: "mode", Short: "routing (default) or execution recovery; parent-job defaults to execution", Value: "MODE"},
				{Name: "parent-job", Short: "select saved failures from one terminal execution recovery", Value: "UUID"},
				{Name: "request-id", Short: "stable request UUID; required for child recovery creation", Value: "UUID"},
				{Name: "outcome", Short: "execution outcome: failed or dead_letter", Value: "OUTCOME"},
				{Name: "subscription-id", Short: "filter by captured consumer identifier", Value: "ID"},
				{Name: "event-source", Short: "filter by exact event source", Value: "SOURCE"},
				{Name: "event-type", Short: "filter by exact event type", Value: "TYPE"},
				{Name: "failure-code", Short: "filter by failure classification", Value: "CODE"},
				{Name: "min-age", Short: "minimum failure age in whole seconds", Value: "DURATION"},
				{Name: "include-non-retryable", Short: "include failures classified as non-retryable", Bool: true},
				{Name: "protect-receipts", Short: "hold pending receipts until admission or job expiry; preview creates no holds", Bool: true},
				{Name: "rate", Short: "maximum retries per second (1..100; default 10)", Value: "N"},
			}},
			{Name: "recovery-create", Short: "Create a durable bulk recovery job", Positionals: []string{"<app>"}, Flags: []cliFlag{
				{Name: "mode", Short: "routing (default) or execution recovery; parent-job defaults to execution", Value: "MODE"},
				{Name: "parent-job", Short: "select saved failures from one terminal execution recovery", Value: "UUID"},
				{Name: "request-id", Short: "stable request UUID; required for child recovery creation", Value: "UUID"},
				{Name: "outcome", Short: "execution outcome: failed or dead_letter", Value: "OUTCOME"},
				{Name: "subscription-id", Short: "filter by captured consumer identifier", Value: "ID"},
				{Name: "event-source", Short: "filter by exact event source", Value: "SOURCE"},
				{Name: "event-type", Short: "filter by exact event type", Value: "TYPE"},
				{Name: "failure-code", Short: "filter by failure classification", Value: "CODE"},
				{Name: "min-age", Short: "minimum failure age in whole seconds", Value: "DURATION"},
				{Name: "include-non-retryable", Short: "include failures classified as non-retryable", Bool: true},
				{Name: "protect-receipts", Short: "hold pending receipts until admission or job expiry; preview creates no holds", Bool: true},
				{Name: "rate", Short: "maximum retries per second (1..100; default 10)", Value: "N"},
				{Name: "reason", Short: "optional operator reason (at most 512 bytes)", Value: "TEXT"}, {Name: "yes", Short: "confirm creating a recovery job", Bool: true, Req: true}}},
			{Name: "recovery-preflight", Short: "Assess frozen recovery eligibility and optimistic timing", Positionals: []string{"<job-id>"}},
			{Name: "recovery-notifications", Short: "Inspect recovery notification capture and receiver acknowledgements", Positionals: []string{"<job-id>"}},
			{Name: "notification-retry-reconcile", Short: "Read saved plan decisions and original-generation delivery outcomes", Flags: []cliFlag{{Name: "file", Value: "PATH", Short: "Prepared retry plan JSON"}, {Name: "wait", Bool: true, Short: "Wait while all unresolved outcomes are pending"}, {Name: "timeout", Value: "DURATION", Short: "Overall wait deadline (default 5m); requires --wait"}}, Examples: []string{"gregale event notification-retry reconcile --file plan.json --wait --timeout 5m"}},
			{Name: "notification-retry-plan", Short: "Preview notification retries across app jobs and save a plan", Notes: []string{"Covers up to ten app jobs."}, Flags: []cliFlag{{Name: "file", Value: "PATH", Short: "Selection JSON with app_id and stable per-job requests"}, {Name: "output", Value: "NEW_PATH", Short: "Create a new private plan file; never overwrite"}}},
			{Name: "notification-retry-apply", Short: "Apply a prepared plan and emit a JSON decision receipt", Flags: []cliFlag{{Name: "file", Value: "PATH", Short: "Prepared plan; preserve request IDs when resuming"}}},
			{Name: "notification-retry-backlog", Short: "Inspect notification retry requests across retained app recovery jobs", Positionals: []string{"<app>"}, Flags: []cliFlag{{Name: "status", Value: "STATUS,...", Short: "Request statuses (default failed,pending,inconclusive)"}, {Name: "page-size", Value: "N", Short: "Jobs inspected per page (1..10; default 5)"}, {Name: "cursor", Value: "CURSOR", Short: "Continue to the next job page"}}, Examples: []string{"gregale event notification-retry list my-app --status failed,pending,inconclusive --json"}},
			{Name: "recovery-notification-retry-history", Short: "Inspect saved retry decisions and current delivery status", Positionals: []string{"<job-id>"}, Flags: []cliFlag{{Name: "status", Value: "STATUS,...", Short: "Filter list by succeeded, failed, pending, or inconclusive; incompatible with --request-id"}, {Name: "request-id", Value: "UUID", Short: "Show one saved retry request in detail"}, {Name: "wait", Bool: true, Short: "Wait for the requested retry generations; requires --request-id"}, {Name: "timeout", Value: "DURATION", Short: "Maximum wait duration (default 5m); requires --wait"}}, Examples: []string{"gregale event recovery-notification history JOB_ID --status failed,inconclusive --json", "gregale event recovery-notification history JOB_ID --request-id REQUEST_ID --wait --timeout 5m --json"}},
			{Name: "recovery-notification-retry-preview", Short: "Preview eligible recovery notification receivers", Positionals: []string{"<job-id>"}},
			{Name: "recovery-notification-retry", Short: "Retry an explicit recovery notification receiver selection", Positionals: []string{"<job-id>"}, Flags: []cliFlag{{Name: "request-file", Req: true, Value: "PATH", Short: "JSON request with stable request_id and explicit targets"}}},
			{Name: "recovery-health", Short: "Inspect active recovery progress and expiry risk", Positionals: []string{"<app>"}},
			{Name: "recovery-history", Short: "Inspect recovery control audit history", Positionals: []string{"<job-id>"}, Flags: []cliFlag{{Name: "after", Short: "last entry ID from the previous page", Value: "ID"}, {Name: "limit", Short: "entries per page (1..100; default 100)", Value: "N"}}},
			{Name: "recovery-list", Short: "Discover retained recovery jobs", Positionals: []string{"<app>"}, Flags: []cliFlag{{Name: "state", Short: "filter by recovery state", Value: "STATE"}, {Name: "mode", Short: "routing, execution or workflow", Value: "MODE"}, {Name: "subscription-id", Short: "selected or captured subscription", Value: "ID"}, {Name: "created-after", Short: "exclusive creation lower bound (RFC3339)", Value: "TIME"}, {Name: "created-before", Short: "exclusive creation upper bound (RFC3339)", Value: "TIME"}, {Name: "cursor", Short: "next cursor from the previous page", Value: "CURSOR"}, {Name: "limit", Short: "jobs per page (1..50; default 50)", Value: "N"}}},
			{Name: "recovery-status", Short: "Inspect recovery admission progress and execution outcomes", Positionals: []string{"<job-id>"}},
			{Name: "recovery-items", Short: "Inspect recovery items, replay identities, and execution outcomes", Positionals: []string{"<job-id>"}, Flags: []cliFlag{{Name: "after", Short: "last item position from the previous page", Value: "POSITION"}, {Name: "limit", Short: "items per page (1..100; default 100)", Value: "N"}}},
			{Name: "recovery-pause", Short: "Pause further recovery admissions", Positionals: []string{"<job-id>"}, Flags: []cliFlag{{Name: "reason", Short: "optional operator reason (at most 512 bytes)", Value: "TEXT"}, {Name: "yes", Short: "confirm pause", Bool: true, Req: true}}},
			{Name: "recovery-resume", Short: "Resume the same frozen recovery selection", Positionals: []string{"<job-id>"}, Flags: []cliFlag{{Name: "reason", Short: "optional operator reason (at most 512 bytes)", Value: "TEXT"}, {Name: "yes", Short: "confirm resume", Bool: true, Req: true}}},
			{Name: "recovery-rate", Short: "Change recovery admission rate without resetting its budget", Positionals: []string{"<job-id>"}, Flags: []cliFlag{{Name: "rate", Short: "items per second (1..100)", Value: "N", Req: true}, {Name: "reason", Short: "optional operator reason (at most 512 bytes)", Value: "TEXT"}, {Name: "yes", Short: "confirm rate change", Bool: true, Req: true}}},
			{Name: "recovery-cancel", Short: "Cancel remaining bulk recovery retries", Positionals: []string{"<job-id>"}, Flags: []cliFlag{{Name: "reason", Short: "optional operator reason (at most 512 bytes)", Value: "TEXT"}, {Name: "yes", Short: "confirm cancelling remaining retries", Bool: true, Req: true}}},
			{Name: "backlog", Short: "Discover waiting event consumers and recipient counts", Flags: []cliFlag{
				{Name: "app", Short: "filter by owned app slug", Value: "APP"},
				{Name: "subscription-id", Short: "filter by captured or backfilled recipient identifier", Value: "ID"},
				{Name: "consumer-kind", Short: "application or workflow", Value: "KIND"},
				{Name: "origin", Short: "acceptance or backfill", Value: "ORIGIN"},
				{Name: "state", Short: "pending or processing", Value: "STATE"},
				{Name: "waiting-reason", Short: "filter by waiting reason, e.g. ordering_blocked", Value: "REASON"},
				{Name: "capacity-scope", Short: "consumer, app or account", Value: "SCOPE"},
				{Name: "min-age", Short: "minimum acceptance age in whole seconds (e.g. 10m)", Value: "DURATION"},
				{Name: "after", Short: "opaque recipient continuation cursor", Value: "CURSOR"},
				{Name: "consumers-after", Short: "opaque consumer continuation cursor", Value: "CURSOR"},
				{Name: "limit", Short: "recipients per page (1..200, default 100)", Value: "N"},
				{Name: "consumer-limit", Short: "consumers per page (1..200, default 100)", Value: "N"},
			}},
			{Name: "inspect", Short: "Inspect event routing, execution and replay recovery", Flags: []cliFlag{
				{Name: "source", Short: "published event source", Req: true, Value: "SOURCE"},
				{Name: "id", Short: "published event id", Req: true, Value: "ID"},
				{Name: "subscription", Short: "list retained handler replays for one captured recipient", Value: "SUB"},
				{Name: "after", Short: "opaque next_after cursor for recipients or replays", Value: "CURSOR"},
				{Name: "limit", Short: "max recipients or replays (1..200, default 100)", Value: "N"},
			}},
			{Name: "recover", Short: "Recover one event consumer using its current receipt action", Flags: []cliFlag{
				{Name: "source", Short: "published event source", Req: true, Value: "SOURCE"},
				{Name: "id", Short: "published event id", Req: true, Value: "ID"},
				{Name: "subscription", Short: "captured recipient identifier", Req: true, Value: "SUB"},
				{Name: "dry-run", Short: "show recovery availability and action without replaying", Bool: true},
			}},
			{Name: "attempts", Short: "Inspect retained handler attempts, including retries and replay", Flags: []cliFlag{
				{Name: "source", Short: "published event source", Req: true, Value: "SOURCE"},
				{Name: "id", Short: "published event id", Req: true, Value: "ID"},
				{Name: "subscription", Short: "captured recipient identifier", Req: true, Value: "SUB"},
				{Name: "after", Short: "opaque next_after attempt cursor", Value: "CURSOR"},
				{Name: "limit", Short: "max attempts (1..200, default 100)", Value: "N"},
			}},
			{Name: "subscriptions", Short: "List manifest subscriptions and keyed ordering status", Positionals: []string{"<app>"}},
			{Name: "deliveries", Short: "Inspect event deliveries, replays, and pre-invocation fanout failures", Positionals: []string{"<app>"}, Flags: []cliFlag{
				{Name: "event-source", Short: "narrow event filter to one published source; requires --event-id", Value: "SOURCE"},
				{Name: "event-id", Short: "filter by published event id", Value: "ID"},
				{Name: "state", Short: "filter by delivery state; failed includes recipient fanout failures", Value: "STATE"},
				{Name: "before", Short: "pagination cursor", Value: "CURSOR"},
				{Name: "fanout-before", Short: "pre-invocation failure pagination cursor", Value: "CURSOR"},
				{Name: "limit", Short: "page size per stream (1..200, default 20)", Value: "N"},
				{Name: "all", Short: "walk both streams with independent cursors"},
			}},
			{Name: "fanout-history", Short: "Inspect immutable routing outcomes and replay history for one event", Positionals: []string{"<app>"}, Flags: []cliFlag{
				{Name: "event-source", Short: "published event source", Req: true, Value: "SOURCE"},
				{Name: "event-id", Short: "published event id", Req: true, Value: "ID"},
				{Name: "subscription-id", Short: "narrow history to one recipient", Value: "ID"},
				{Name: "before", Short: "alias for --cursor", Value: "CURSOR"},
				{Name: "cursor", Short: "opaque continuation cursor", Value: "CURSOR"},
				{Name: "all", Short: "walk every page using --limit and --cursor"},
				{Name: "limit", Short: "max history rows (1..200)", Value: "N"},
			}},
			{Name: "replay", Short: "Retry one terminal pre-invocation recipient failure", Notes: []string{"Uses the event identity and subscription ID from events deliveries."}, Positionals: []string{"<app>"}, Flags: []cliFlag{{Name: "expected-accepted-at", Value: "RFC3339", Short: "guard original acceptance in replay transaction"}, {Name: "expected-generation", Value: "N", Short: "guard routing generation; requires expected-accepted-at"}, {Name: "allow-expired", Bool: true, Short: "explicitly bypass captured delivery age"},
				{Name: "event-id", Short: "published event id", Req: true, Value: "ID"},
				{Name: "event-source", Short: "published event source", Req: true, Value: "SOURCE"},
				{Name: "subscription-id", Short: "failed subscription id", Req: true, Value: "ID"},
			}},
			{Name: "replay-retryable", Short: "Retry a bounded batch of retryable terminal failures", Notes: []string{"Pass --event-source and --event-id together to filter."}, Positionals: []string{"<app>"}, Flags: []cliFlag{
				{Name: "event-source", Short: "limit replay to one published event source", Value: "SOURCE"},
				{Name: "event-id", Short: "limit replay to one published event", Value: "ID"},
				{Name: "limit", Short: "max recipients to requeue (1..100)", Value: "N"},
				{Name: "yes", Short: "confirm requeueing retryable event recipients", Req: true, Bool: true},
			}},
		},
	},
	{
		Name:        "send",
		DocSlug:     "send",
		Short:       "Reliably send work to another Gregale application",
		Positionals: []string{"<target-app>"},
		Flags: []cliFlag{
			{Name: "type", Short: "event type", Req: true, Value: "TYPE"},
			{Name: "data", Short: "JSON event data (inline | @file | -)", Req: true, Value: "J|@file|-"},
			{Name: "id", Short: "stable event id", Value: "ID"},
			{Name: "source", Short: "event source", Value: "SOURCE"},
			{Name: "time", Short: "event time", Value: "RFC3339"},
			{Name: "queue-name", Short: "target logical queue name", Value: "QUEUE"},
			{Name: "environment", Short: "registered project environment with an enabled queue binding", Value: "ENV"},
			{Name: "work-policy", Short: "named work policy for an unnamed queue", Value: "NAME"},
			{Name: "work-key", Short: "JSON scalar identifying related work", Value: "JSON"},
			{Name: "work-fairness-key", Short: "JSON scalar shared by related work keys", Value: "JSON"},
			{Name: "idempotency-key", Short: "stable key for retrying an uncertain send", Value: "KEY"},
		},
	},
	{
		Name:        "deliver",
		DocSlug:     "deliver",
		Short:       "Reliably deliver an event to a registered webhook",
		Positionals: []string{"<source-app>", "<webhook-id|url>"},
		Flags: []cliFlag{
			{Name: "type", Short: "event type", Req: true, Value: "TYPE"},
			{Name: "data", Short: "JSON event data (inline | @file | -)", Req: true, Value: "J|@file|-"},
			{Name: "idempotency-key", Short: "stable key for retrying an uncertain delivery", Value: "KEY"},
		},
	},
	{
		Name:     dispatchApps,
		DocSlug:  "apps",
		Short:    "List your apps",
		Examples: []string{"gregale app list", "gregale app list --json", "gregale app list -l team=billing", "gregale app delete my-api --dry-run", "gregale app delete my-api --yes"},
		Subcommands: []cliSub{
			{Name: "ls", Short: "Alias for the default list action"},
			{Name: "rm", Aliases: []string{"delete"}, Short: "Delete an app; restore it within the deletion grace window", Notes: []string{"Also accepted as delete."}, Positionals: []string{"<slug>"}, Flags: []cliFlag{
				{Name: "dry-run", Short: "preview deletion without changing resources", Bool: true},
				{Name: "yes", Short: "confirm deletion without prompting; required in non-interactive and JSON mode", Bool: true},
				{Name: "quiet", Short: "confirm deletion without prompting (alias of --yes)", Bool: true},
				{Name: "q", ShortName: "q", Short: "confirm deletion without prompting (alias of --yes)", Bool: true},
				{Name: "delete-bindings", Short: "revoke the app's managed PostgreSQL bindings first (deleting the app otherwise refuses while any is live)", Bool: true},
			}},
			{Name: "restore", Short: "Restore an app during its deletion grace window", Positionals: []string{"<slug>"}},
			{Name: "move", Short: "Move an app that is not in a project into another organization, in your signed-in browser", Positionals: []string{"<slug>"}, Notes: []string{"The browser page lists what moves with it and asks you to confirm. You must be an owner or admin of both organizations.", "To undo, move it back."}, Examples: []string{"gregale app move api --to-org acme"}, Flags: []cliFlag{
				{Name: "to-org", Short: "organization to move into", Value: "ORG", Req: true},
				{Name: "from-org", Short: "organization it is in now (default: the app's own)", Value: "ORG"},
			}},
			{Name: "purge", Short: "Permanently remove a deleted app now and free its name", Positionals: []string{"<slug>"}, Notes: []string{"A deleted app keeps its name for seven days so it can be restored; purge ends that window at once, so a redeploy (for example the same Compose file under a new project) can reuse the name.", "Purging cannot be undone. Delete the app's object storage buckets first."}, Examples: []string{"gregale app delete api --yes && gregale app purge api --yes"}, Flags: []cliFlag{
				{Name: "yes", Short: "purge without prompting; required in non-interactive and JSON mode", Bool: true},
			}},
			{Name: "routes", Short: "List admitted per-route labels for one app", Positionals: []string{"<slug>"}, Flags: []cliFlag{
				{Name: "environment", Value: "ENV", Short: "list observed routes in a registered project environment"},
				{Name: "scope", Value: "default", ClosedSet: []string{"default"}, Short: "list observed routes in the default lane"},
			}},
			appTCPListenerCLISubcommand(true),
			appUDPListenerCLISubcommand(true),
			{Name: "streaming-cap", Short: "Show app streaming classification", Positionals: []string{"<slug>"}},
		},
		Flags: []cliFlag{{Name: "selector", ShortName: "l", Short: "only apps whose labels match (preview)", Value: "SELECTOR"}, {Name: "dry-run", Short: "preview app deletion without changing resources", Bool: true}, {Name: "quiet", ShortName: "q", Short: "delete one app without prompting"}, {Name: "yes", Short: "confirm app deletion without prompting", Bool: true}},
	},
	{
		Name:        appSlugFallback,
		DocSlug:     "apps",
		Short:       "Inspect an app, change settings, or manage its runtime",
		CompactHelp: true,
		HelpNotes: []string{
			"Without update flags, shows the app. Omitted settings stay unchanged.",
			resourceProfileHelpNote,
		},
		Examples: []string{
			"gregale app get my-api",
			"gregale app scale my-api --interactive",
			"gregale app my-api --env staging --ram 512",
		},
		SubcommandsAfterPositionals: true,
		Subcommands: []cliSub{
			{Name: subStatus, Short: "Show the app's Ready, Progressing and Degraded conditions (preview)", Notes: []string{"Conditions are derived from the health assessment; `app health` shows the evidence."}, Examples: []string{"gregale app status my-api", "gregale app status my-api --json"}, Flags: []cliFlag{
				{Name: "environment", Short: "read this project environment's conditions instead of the default scope", Value: "SLUG"},
			}},
			{Name: subWait, Short: "Wait until a condition holds (preview)", Notes: []string{"Exits 0 when the condition holds, 1 when it is terminal and does not, 3 on timeout.", "With -l, waits on every matching app within one timeout and exits 4 when none matches."}, Examples: []string{"gregale app wait my-api", "gregale app wait my-api --for Progressing=False --timeout 10m"}, Flags: []cliFlag{
				{Name: "for", Short: "TYPE or TYPE=True|False|Unknown (default Ready)", Value: "CONDITION"},
				{Name: "selector", ShortName: "l", Short: "wait on every app whose labels match, instead of one app (preview)", Value: "SELECTOR"},
				{Name: "environment", Short: "wait on this project environment's conditions instead of the default scope", Value: "SLUG"},
				{Name: "timeout", Short: "maximum wait (default 2m)", Value: "DURATION"},
				{Name: "poll-interval", Short: "poll interval (default 2s; 1s to 1h)", Value: "DURATION"},
			}},
			{Name: subLabel, Short: "List, set or unset an app's labels (preview)", Notes: []string{"Labels are key/value pairs with Kubernetes syntax; select apps with -l on app list, app wait and domain list.", "Labels are not secret."}, Examples: []string{"gregale app label set my-api team=billing tier=web", "gregale app label unset my-api tier", "gregale app label list my-api"}, Subcommands: []cliSub{
				{Name: "list", Short: "Show an app's labels", Positionals: []string{"<app>"}},
				{Name: "set", Short: "Set labels; an empty value is KEY=", Positionals: []string{"<app>", "KEY=VALUE..."}},
				{Name: "unset", Short: "Remove labels", Positionals: []string{"<app>", "KEY..."}},
			}},
			{Name: subProtection, Short: "Show or change the app's production protection (preview)", Positionals: []string{"<app>"},
				Notes: []string{
					"New public apps get availability and latency SLOs, an hourly health check, email alerts and a rollback gate as ordinary objects you can edit or delete.",
					"The health check's requests and the wakes it alone causes are not billed.",
					"off deletes the protection objects you have not changed; on creates the missing ones after the next live production deploy.",
				},
				Examples: []string{"gregale app protection my-api", "gregale app protection off my-api", "gregale app protection on my-api"},
				Subcommands: []cliSub{
					{Name: "on", Short: "Turn protection on, also for an app created before it existed", Positionals: []string{"<app>"}},
					{Name: "off", Short: "Turn protection off and delete its unchanged objects", Positionals: []string{"<app>"}},
				}},
			{Name: subHealth, Common: true, Short: "Check serving health and readiness", Examples: []string{"gregale app health my-api --wait --timeout 2m"}, Flags: []cliFlag{
				{Name: "project", Short: "check every app of this project instead of one", Value: "PROJECT"},
				{Name: "check", Short: "single read; exit 0 only for a fresh healthy default-scope assessment; excludes wait and history options", Bool: true},
				{Name: "wait", Short: "wait for a fresh healthy default-scope assessment", Bool: true},
				{Name: "timeout", Short: "maximum wait (default 2m; requires --wait)", Value: "DURATION"},
				{Name: "poll-interval", Short: "poll interval (default 2s; 1s to 1h; requires --wait)", Value: "DURATION"},
				{Name: "history", Short: "show recorded health changes; excludes --wait", Bool: true},
				{Name: "limit", Short: "history page size", Value: "N"},
				{Name: "before", Short: "history cursor", Value: "CURSOR"},
				{Name: "environment", Short: "assess this project environment instead of the default scope; excludes history options", Value: "SLUG"},
				{Name: "explain", Short: "explain health from runtime, release, data and scaling (what inspect shows); stands alone", Bool: true},
				{Name: "errors", Short: "explain the latest failed deployment (what inspect --errors shows); stands alone", Bool: true},
			}},
			{Name: subChanges, Short: "List recorded changes and health transitions, newest first", Examples: []string{
				"gregale app changes my-api",
				"gregale app changes my-api --since 2h",
				"gregale app changes my-api --since 2026-10-08T12:00:00Z --json",
			}, Flags: []cliFlag{
				{Name: "since", Short: "window start, RFC3339 or a duration back from now such as 2h (default: 24h before until)", Value: "RFC3339"},
				{Name: "until", Short: "window end, RFC3339 or a duration back from now (default: now)", Value: "RFC3339"},
			}},
			{Name: "scale", Common: true, Short: "Preview or change resources and settings", Examples: []string{
				"gregale app scale my-api --interactive",
				"gregale app scale my-api --plan --ram 512 --out scale-change.json",
				"gregale app scale my-api --apply scale-change.json --confirm",
			}, Flags: append([]cliFlag{
				{Name: "interactive", Short: "choose settings with a preview and confirmation; accepts only --environment", Bool: true},
				{Name: "plan", Short: "show changes and supported plan effects without applying them"},
				{Name: "out", Short: "write a reusable plan JSON to a new file (requires --plan)", Value: "PATH"},
				{Name: "postgres-pool-max", Short: "total PostgreSQL connections per replica per bound database, 1–1000 (requires --plan and --max-concurrency)", Value: "N"},
				{Name: "apply", Short: "apply a saved scale plan JSON file", Value: "PATH"},
				{Name: "confirm", Short: "confirm applying the saved plan (requires --apply)"},
			}, appScaleCLIFlags()...)},
			{Name: "scaling", Short: "Read, guard or recover scaling configuration; prints JSON", Flags: []cliFlag{
				{Name: "environment", Short: "named project environment", Value: "ENV"},
				{Name: "receipt", Short: "recover a request receipt without writing", Value: "UUID"},
				{Name: "request-id", Short: "stable UUID reused with the original write body", Value: "UUID"},
				{Name: "expected-revision", Short: "reviewed scaling revision", Value: "REVISION"},
				{Name: "expected-app-id", Short: "immutable app UUID required for writes", Value: "UUID"},
				{Name: "expected-environment-id", Short: "immutable environment UUID required for named writes", Value: "UUID"},
				{Name: "ram", Short: "RAM in MB", Value: "MB"},
				{Name: "cpu-millicores", Short: "CPU cap: 250 or 500 millicores, or 1000 for none", Value: "MILLICORES"},
				{Name: "max-concurrency", Short: "most instances the app runs at once", Value: "COUNT"},
				{Name: "min", Short: "minimum warm instance count, including zero", Value: "COUNT"},
			}, Examples: []string{"gregale app scaling my-api", "gregale app scaling my-api --expected-app-id 612e5aba-cd70-49e7-b29a-e5f73c29dcf2 --expected-revision 3 --request-id 4ed5f921-9eae-4bd0-a7ab-f851d38f745b --ram 512", "gregale app scaling my-api --receipt 4ed5f921-9eae-4bd0-a7ab-f851d38f745b"}},
			{Name: "costs", Short: "Show this app's attributed usage costs and source coverage", Flags: []cliFlag{
				{Name: "month", Short: "UTC usage month (defaults to current)", Value: "YYYY-MM"},
				{Name: "json", Short: "Print the machine-readable app cost report"},
			}, Examples: []string{"gregale app costs my-api", "gregale app costs my-api --month 2026-10 --json"}},
			{Name: "rename", Short: "Rename an app; the old hostname stops routing", Positionals: []string{"<new-slug>"}, Examples: []string{"gregale app rename my-api my-api-v2"}},
			{Name: "restart", Common: true, Short: "Restart from a snapshot or fresh configuration", Flags: []cliFlag{
				{Name: "project", Short: "restart every app of this project instead of one", Value: "PROJECT"},
				{Name: "fresh", Short: "cold-boot replacements with current runtime configuration"},
				{Name: "wait", Short: "wait for processing; requires --fresh"},
				{Name: "timeout", Short: "client deadline (default 10m)", Value: "DURATION"},
				{Name: "poll-interval", Short: "status polling interval (default 2s)", Value: "DURATION"},
				{Name: "json", Short: "print the accepted ID or last observed restart receipt"},
			}, Subcommands: []cliSub{{Name: "status", Short: "Follow an accepted fresh restart without submitting another request", Flags: []cliFlag{
				{Name: "wake-id", Short: "accepted fresh restart UUID", Value: "UUID", Req: true},
				{Name: "wait", Short: "wait for processing completion, separately from application health"},
				{Name: "timeout", Short: "client deadline (default 10m)", Value: "DURATION"},
				{Name: "poll-interval", Short: "status polling interval (default 2s)", Value: "DURATION"},
				{Name: "json", Short: "print the last observed restart receipt"},
			}}}},
			{Name: subExec, Common: true, Short: "Run a command in a fresh VM of the live deployment", Flags: []cliFlag{
				{Name: "count", Short: "run the command as N tasks; {index} and {count} in it become each task's shard", Value: "N"},
				{Name: "environment", Short: "run on the deployment serving this project environment (default production; --env also works)", Value: "NAME"},
				{Name: "interactive", Short: "attach stdin and stream output live (-i; default command /bin/sh)"},
				{Name: "tty", Short: "allocate a remote terminal (-t; use -it)"},
				{Name: "debug", Short: "add busybox tools for images without a shell (distroless, scratch); implies -it, default command sh"},
				{Name: "no-tty", Short: "with --debug, no remote terminal"},
				{Name: "shell", Short: "interpret one command string through the app shell"},
				{Name: "detach", Short: "return after the task is queued"},
				{Name: "timeout-seconds", Short: "server-side command timeout", Value: "N"},
				{Name: "max-output-bytes", Short: "combined stdout/stderr tail cap", Value: "N"},
				{Name: "operation-policy", Short: "route through a managed exclusive-operation policy", Value: "NAME"},
				{Name: "operation-key", Short: "JSON scalar business coordination key", Value: "JSON"},
				{Name: "equivalence-key", Short: "equivalent request identity for join_existing policies", Value: "KEY"},
				{Name: "idempotency-key", Short: "stable retry identity for this submission", Value: "KEY"},
				{Name: "poll-interval", Short: "status polling interval while attached", Value: "D"},
				{Name: "wait-timeout", Short: "maximum attached wait", Value: "D"},
			}},
			{Name: "cp", Short: "Copy a path out of a fresh VM of the live deployment", Positionals: []string{"<remote-path>", "<local-path|->"}, Flags: []cliFlag{
				{Name: "wait-timeout", Short: "maximum time to wait for the task VM to start", Value: "D"},
			}},
			{Name: "port-forward", Short: "Forward a local port to a host and port inside the app's network", Positionals: []string{"[LOCAL_PORT:]HOST:PORT"}, Flags: []cliFlag{
				{Name: "address", Short: "local address to listen on (default 127.0.0.1)", Value: "A"},
				{Name: "wait-timeout", Short: "maximum time to wait for the task VM to start", Value: "D"},
			}},
			{Name: "tasks", Short: "List, show, cancel or retry one-off tasks (app exec, release commands)", Flags: []cliFlag{
				{Name: "limit", Short: "tasks per page (1..200, default 20)", Value: "N"},
				{Name: "offset", Short: "tasks to skip", Value: "N"},
			}, Subcommands: []cliSub{
				{Name: "list", Short: "List the app's tasks, newest first", Flags: []cliFlag{
					{Name: "limit", Short: "tasks per page (1..200, default 20)", Value: "N"},
					{Name: "offset", Short: "tasks to skip", Value: "N"},
				}},
				{Name: "show", Short: "Show one task's status, exit code and output tail", Positionals: []string{"<task-id>"}, Flags: []cliFlag{
					{Name: "follow", Bool: true, Short: "wait for the task to finish, then print its result"},
					{Name: "poll-interval", Short: "status polling interval with --follow", Value: "D"},
					{Name: "wait-timeout", Short: "how long --follow waits", Value: "D"},
				}},
				{Name: "cancel", Short: "Cancel a queued or running task", Positionals: []string{"<task-id>"}},
				{Name: "retry", Short: "Run a finished task's command again on the live deployment", Positionals: []string{"<task-id>"}},
			}},
			{Name: "security", Short: "Show posture or configure deploy enforcement", Flags: []cliFlag{
				{Name: "posture", Short: "show the read-only security posture"},
				{Name: "require-signed", Short: "require signed images on deploy", Value: "true|false", ClosedSet: []string{"true", "false"}},
				{Name: "security-policy", Short: "deploy posture policy", Value: "off|warn|enforce", ClosedSet: []string{"off", "warn", "enforce"}},
			}},
			appEgressCLISubcommand(subEgressAllowlist, "Inspect or update the outbound CIDR allowlist", "<cidr>"),
			appEgressCLISubcommand(subEgressPorts, "Inspect or update the extra outbound TCP ports (Pro/Scale)", "<port>"),
			appNetworkCLISubcommand(),
			{Name: subStaticEgressIP, Short: "Inspect or pin a static outbound address (Pro/Scale)", Subcommands: []cliSub{
				{Name: "show", Short: "Show the pinned address and plan eligibility"},
				{Name: "set", Short: "Pin a static outbound address", Positionals: []string{"<ip>"}},
				{Name: "clear", Short: "Clear the pinned outbound address"},
			}},
			{Name: "traffic-status", Short: "Show policy convergence and fresh gateway traffic wiring"},
			{Name: "routes", Short: "List admitted per-route labels for one app", Flags: []cliFlag{
				{Name: "environment", Value: "ENV", Short: "list observed routes in a registered project environment"},
				{Name: "scope", Value: "default", ClosedSet: []string{"default"}, Short: "list observed routes in the default lane"},
			}},
			appTCPListenerCLISubcommand(false),
			appUDPListenerCLISubcommand(false),
		},
		Positionals: []string{"<slug>"},
		Flags: []cliFlag{
			{Name: "concurrency", Group: "Scope and inspection", Short: "print only the per-VM concurrency bound for the app's plan", Bool: true},
			{Name: "environment", Group: "Scope and inspection", Common: true, Short: "read or edit this project environment", Value: "SLUG"},
			{Name: "visibility", Group: "Access and security", Short: "set public edge exposure", Value: "public|internal", ClosedSet: []string{"public", "internal"}},
			{Name: "size", Group: "Resources and scaling", Short: "set RAM/CPU resource size", Value: "SIZE", ClosedSet: []string{"micro", "small", "medium", "large", "xlarge"}},
			{Name: "profile", Group: "Resources and scaling", Short: "deprecated: use --size", Value: "SIZE"},
			{Name: "ram", Group: "Resources and scaling", Short: "set RAM in MB", Value: "MB"},
			{Name: "cpu-millicores", Group: "Resources and scaling", Short: "cap CPU at 250 or 500 millicores; 1000 (the default) leaves it uncapped", Value: "250|500|1000", ClosedSet: []string{"250", "500", "1000"}},
			{Name: "max-concurrency", Group: "Resources and scaling", Short: "set the maximum instances (replicas) the app scales to", Value: "N"},
			{Name: "concurrency-overflow", Group: "Queues and timeouts", Short: "set saturated concurrency behavior", ClosedSet: []string{"queue", "drop"}},
			{Name: "max-queue-depth", Group: "Queues and timeouts", Short: "set maximum queued requests (0 uses plan default)", Value: "N"},
			{Name: "max-queue-wait", Group: "Queues and timeouts", Short: "set queue wait, e.g. 750ms (0 uses plan default); excludes --max-queue-wait-ms", Value: "DURATION"},
			{Name: "max-queue-wait-ms", Group: "Queues and timeouts", Short: "set queue wait in milliseconds (0 uses plan default); excludes --max-queue-wait", Value: "N"},
			{Name: "wake-max-queue-depth", Group: "Queues and timeouts", Short: "set per-app cold-wake waiter cap", Value: "N"},
			{Name: "wake-max-queue-wait-seconds", Group: "Queues and timeouts", Short: "set per-app cold-wake wait budget", Value: "N"},
			{Name: "idle", Group: "Queues and timeouts", Short: "set idle timeout in seconds", Value: "SEC"},
			{Name: "request-timeout", Group: "Queues and timeouts", Short: "set per-app request timeout in seconds", Value: "SEC"},
			{Name: "function-concurrency", Group: "Resources and scaling", Short: "set requests one Node/Python function worker serves at once", Value: "N"},
			{Name: "revision-pin-ttl", Group: "Queues and timeouts", Short: "revision pin lifetime; 0 disables, maximum 168h", Value: "DURATION"},
			{Name: "require-signed", Group: "Access and security", Short: "require signed images on deploy", Value: "true|false", ClosedSet: []string{"true", "false"}},
			{Name: "security-policy", Group: "Access and security", Short: "deploy posture policy", ClosedSet: []string{"off", "warn", "enforce"}},
			{Name: "basic-user", Group: "Access and security", Short: "basic-auth username (required with --public-auth=basic)", Value: "USER"},
			{Name: "basic-pass", Group: "Access and security", Short: "basic-auth password (required with --public-auth=basic)", Value: "PASS"},
			{Name: "min", Group: "Resources and scaling", Short: "set minimum warm instances (Pro/Scale; 0 scales to zero)", Value: "N"},
			{Name: "autoscale-target-rps", Group: "Resources and scaling", Short: "set per-instance RPS scale-up target; 0 disables", Value: "N"},
			{Name: "autoscale-target-cpu-pct", Group: "Resources and scaling", Short: "set per-instance CPU scale-up target; 0 disables", Value: "1..100"},
			{Name: "warm-snapshot", Group: "Wake behavior", Short: "enable the warm-snapshot tier"},
			{Name: "no-warm-snapshot", Group: "Wake behavior", Short: "disable the warm-snapshot tier"},
			{Name: "warm-snapshot-min-requests", Group: "Wake behavior", Short: "set the warm-snapshot request threshold", Value: "N"},
			{Name: "warm-snapshot-min-ms", Group: "Wake behavior", Short: "set the warm-snapshot ready-time threshold", Value: "MS"},
			{Name: "warm-pool-size", Group: "Wake behavior", Short: "set the paused warm-pool size", Value: "N"},
			{Name: "eviction-priority", Group: "Resources and scaling", Short: "set the app eviction tier", Value: "best_effort|reserved", ClosedSet: []string{"best_effort", "reserved"}},
			{Name: "require-authn", Group: "Access and security", Short: "require a Gregale bearer token on every request (Pro/Scale only)"},
			{Name: "no-require-authn", Group: "Access and security", Short: "disable the per-deployment token requirement"},
			{Name: "platform-tenant-required", Group: "Access and security", Short: "require verified customer identity on app traffic (Hobby and above)"},
			{Name: "no-platform-tenant-required", Group: "Access and security", Short: "allow app traffic without verified customer identity"},
			{Name: "maintenance", Group: "Request handling", Common: true, Short: "answer every request 503; deliveries wait"},
			{Name: "no-maintenance", Group: "Request handling", Common: true, Short: "resume normal request handling"},
			{Name: "streaming-enabled", Group: "Request handling", Short: "enable streamed responses (plan eligibility is checked by the API)"},
			{Name: "no-streaming-enabled", Group: "Request handling", Short: "use buffered responses"},
			{Name: "websocket-enabled", Group: "Request handling", Short: "allow WebSocket upgrade forwarding (plan eligibility is checked by the API)"},
			{Name: "no-websocket", Group: "Request handling", Short: "disable WebSocket upgrade forwarding"},
			{Name: "route-metrics", Group: "Request handling", Short: "enable per-route gateway metrics (plan eligibility is checked by the API)"},
			{Name: "no-route-metrics", Group: "Request handling", Short: "disable per-route gateway metrics"},
			{Name: "consumer-auth-mode", Group: "Access and security", Short: "end-customer API-key policy: optional|required", Value: "optional|required", ClosedSet: []string{api.ConsumerAuthModeOptional, api.ConsumerAuthModeRequired}},
			{Name: "only-declared-routes", Group: "Request handling", Short: "reject undeclared paths before waking the app (OpenAPI or explicit route list); the edge-answered health path stays reachable"},
			{Name: "no-only-declared-routes", Group: "Request handling", Short: "disable the declared-route pre-wake gate"},
			{Name: "head-wakes", Group: "Wake behavior", Short: "wake a parked app for HEAD /", Bool: true, ClosedSet: []string{"true", "false"}},
			{Name: "ports", Group: "Request handling", Short: "declare TCP/UDP listeners (unnamed ones are named tcp-PORT / udp-PORT); none clears", Value: "[NAME=]tcp|udp:PORT[:internal],..."},
			{Name: "crawler-policy", Group: "Wake behavior", Short: "monitor/crawler wake policy", Value: "wake|cached|block", ClosedSet: []string{"wake", "cached", "block"}},
			{Name: "pre-auth", Group: "Access and security", Short: "per-source pre-auth limit mode; enforce first prints the 24h readiness check", Value: "off|observe|enforce", ClosedSet: []string{"off", "observe", "enforce"}},
			{Name: "pre-auth-rps", Group: "Access and security", Short: "pre-auth requests per second per source", Value: "N"},
			{Name: "pre-auth-burst", Group: "Access and security", Short: "pre-auth burst per source", Value: "N"},
			{Name: "release-policy", Group: "Releases", Short: "default rollout for production releases", Value: "safe|fast|immediate", ClosedSet: []string{"safe", "fast", "immediate"}},
			{Name: "release-probe-paths", Group: "Releases", Short: "GET paths (at most 3) the default rollout probe checks instead of /; empty restores /", Value: "PATH,PATH"},
			{Name: "health-path", Group: "Wake behavior", Short: "set the monitor-facing health path", Value: "PATH"},
			{Name: "health-path-wakes", Group: "Wake behavior", Short: "allow health probes to wake the app"},
			{Name: "no-health-path-wakes", Group: "Wake behavior", Short: "answer health probes without waking the app"},
			{Name: "request-rate-limit-rps", Group: "Request handling", Short: "app-wide request rate limit per second; 0 restores the plan default", Value: "N"},
			{Name: "request-rate-limit-burst", Group: "Request handling", Short: "app-wide request burst; 0 restores the plan default", Value: "N"},
			{Name: "cors-default", Group: "Request handling", Short: "answer CORS for --cors-default-origins when no CORS edge rule matches", Bool: true},
			{Name: "no-cors-default", Group: "Request handling", Short: "turn the default CORS answer off", Bool: true},
			{Name: "cors-default-origins", Group: "Request handling", Short: "comma-separated origins for the default CORS answer; empty clears", Value: "ORIGINS"},
			{Name: "session-affinity", Group: "Request handling", Short: "route a client to the same running instance (best effort)", Bool: true},
			{Name: "no-session-affinity", Group: "Request handling", Short: "turn session affinity off", Bool: true},
			{Name: "version-affinity-cookie", Group: "Request handling", Short: "cookie that pins a client to a release; empty turns it off", Value: "NAME"},
			{Name: "version-affinity-managed-cookie", Group: "Request handling", Short: "let Gregale set the version-affinity cookie", Bool: true},
			{Name: "no-version-affinity-managed-cookie", Group: "Request handling", Short: "stop Gregale setting the version-affinity cookie", Bool: true},
			{Name: "robots-txt-file", Group: "Wake behavior", Short: "serve this file as /robots.txt at the edge", Value: "PATH"},
			{Name: "default-robots-txt", Group: "Wake behavior", Short: "restore the platform's allow-all /robots.txt", Bool: true},
			{Name: "favicon-file", Group: "Wake behavior", Short: "serve this icon as /favicon.ico at the edge", Value: "PATH"},
			{Name: "no-favicon", Group: "Wake behavior", Short: "remove the app's edge favicon", Bool: true},
			{Name: "app-protocol", Group: "Request handling", Short: "set the wire-protocol selector", Value: "http1|http2|grpc", ClosedSet: []string{"http1", "http2", "grpc"}},
			{Name: "public-auth", Group: "Access and security", Short: "set public URL authentication; internal_only admits Gregale internal services, ip_allowlist is Pro+", Value: "open|bearer|basic|ip_allowlist|internal_only", ClosedSet: []string{"open", "bearer", "basic", "ip_allowlist", "internal_only"}},
			{Name: "ip-allowlist", Group: "Access and security", Short: "allow a CIDR through the public URL; repeat for multiple ranges; requires --public-auth ip_allowlist", Value: "CIDR", Repeatable: true},
			{Name: "overflow-node", Group: "Request handling", Short: "set or clear the preferred overflow compute node", Value: "NAME"},
		},
	},
	// operator-side "backup" verb moved to gregalectl in PR-6.5
	// (sealed-cred rotation is an operator concern; see plan §Scope).
	{
		Name:    "billing",
		DocSlug: "billing",
		Short:   "Manage your subscription, payment method, budgets and cost reports",
		// Mirrors every case in cmdBilling (commands_billing.go); the
		// manifest had listed `portal` alone for eight real verbs.
		Subcommands: []cliSub{
			{Name: "portal", Short: "Open the active billing provider's portal", Flags: []cliFlag{
				{Name: "print", Short: "print the portal URL without opening a browser", Bool: true},
				{Name: "no-open", Short: "alias of --print", Bool: true},
			}},
			{Name: "retry", Short: "Retry failed payment when supported; Polar uses the portal"},
			{Name: "cancel", Short: "Cancel the subscription at period end", Flags: []cliFlag{
				{Name: "yes", Short: "confirm the cancellation without prompting; required with --json or without a terminal", Bool: true},
			}},
			{Name: "payment-method", Short: "Show the card on file", Flags: []cliFlag{
				{Name: "print", Short: "print the card summary and portal URL without opening a browser", Bool: true},
				{Name: "no-open", Short: "alias of --print", Bool: true},
			}},
			{Name: "status", Short: "Show subscription status"},
			{Name: "egress-overage", Short: "Show or set billing for egress above the monthly allowance", Positionals: []string{"[on|off]"}, Flags: []cliFlag{{Name: "org", Short: "Use the election of an organization that owns its resources", Value: "SLUG"}}, Examples: []string{"gregale billing egress-overage", "gregale billing egress-overage on", "gregale billing egress-overage off --org acme"}},
			{Name: "costs", Short: "Explain retained usage costs and source coverage", Flags: []cliFlag{{Name: "month", Short: "UTC usage month (defaults to current)", Value: "YYYY-MM"}, {Name: "org", Short: "Read the costs of an organization that owns its resources", Value: "SLUG"}, {Name: "by", Short: "Group the costs by project, the member who created each app, or the member who deployed it", Value: "project|creator|deployer"}, {Name: "json", Short: "Print the machine-readable cost report"}}, Examples: []string{"gregale billing costs --month 2026-10 --json", "gregale billing costs --org acme", "gregale billing costs --org acme --by project"}},
			{Name: "forecast", Short: "Show usage cost forecasts and their availability", Flags: []cliFlag{{Name: "month", Short: "UTC usage month (defaults to current)", Value: "YYYY-MM"}, {Name: "json", Short: "Print the machine-readable forecast"}}, Examples: []string{"gregale billing forecast --json"}},
			{Name: "budget-preview", Short: "Preview a budget's cost and workload consequences without writes", Flags: []cliFlag{{Name: "file", Short: "Budget spec JSON file", Value: "PATH"}, {Name: "org", Short: "Preview an organization budget", Value: "SLUG"}, {Name: "json", Short: "Print the machine-readable preview"}}, Examples: []string{"gregale billing budget-preview --file budget.json --json"}},
			{Name: "budgets", Short: "Manage monitored alerts, preview stopping and budget drafts", Subcommands: []cliSub{
				{Name: "list", Short: "List account budget policies and monitoring status", Flags: []cliFlag{{Name: "org", Short: "Use the budgets of an organization that owns its resources", Value: "SLUG"}, {Name: "json", Short: "Print JSON"}}, Examples: []string{"gregale billing budgets list --org acme"}},
				{Name: "get", Short: "Read a budget, including a deletion tombstone", Positionals: []string{"ID"}, Flags: []cliFlag{{Name: "org", Short: "Use the budgets of an organization that owns its resources", Value: "SLUG"}, {Name: "json", Short: "Print JSON"}}},
				{Name: "create", Short: "Save a draft or activate monitored alerts or preview stopping", Flags: []cliFlag{{Name: "file", Short: "Budget spec JSON file (required)", Value: "PATH"}, {Name: "org", Short: "Use the budgets of an organization that owns its resources", Value: "SLUG"}, {Name: "key", Short: "Stable operation key for retries", Value: "KEY"}, {Name: "json", Short: "Print JSON"}}, Examples: []string{"gregale billing budgets create --file budget.json --key previews-october --json"}},
				{Name: "update", Short: "Replace a budget policy at its expected revision", Positionals: []string{"ID"}, Flags: []cliFlag{{Name: "file", Short: "Budget spec JSON file (required)", Value: "PATH"}, {Name: "expected-revision", Short: "Current revision (required)", Value: "N"}, {Name: "org", Short: "Use the budgets of an organization that owns its resources", Value: "SLUG"}, {Name: "key", Short: "Stable operation key for retries", Value: "KEY"}, {Name: "json", Short: "Print JSON"}}},
				{Name: "delete", Short: "Tombstone a policy and retain its audit", Positionals: []string{"ID"}, Flags: []cliFlag{{Name: "expected-revision", Short: "Current revision (required)", Value: "N"}, {Name: "org", Short: "Use the budgets of an organization that owns its resources", Value: "SLUG"}, {Name: "key", Short: "Stable operation key for retries", Value: "KEY"}, {Name: "json", Short: "Print JSON"}}},
				{Name: "history", Short: "Page through immutable policy revisions", Positionals: []string{"ID"}, Flags: []cliFlag{{Name: "after-revision", Short: "Continue after this revision", Value: "N"}, {Name: "limit", Short: "Page size (1..100)", Value: "N"}, {Name: "org", Short: "Use the budgets of an organization that owns its resources", Value: "SLUG"}, {Name: "json", Short: "Print JSON"}}},
				{Name: "channels", Short: "Show or replace the notification channels a budget's alerts also go to", Positionals: []string{"ID"}, Flags: []cliFlag{{Name: "set", Short: "Replace with these comma-separated channel IDs", Value: "ID,ID"}, {Name: "clear", Short: "Remove every channel; alerts go to the account email only", Bool: true}, {Name: "json", Short: "Print JSON"}}, Examples: []string{"gregale billing budgets channels BUDGET_ID", "gregale billing budgets channels --set CHANNEL_ID,CHANNEL_ID BUDGET_ID"}},
			}},
			{Name: "refresh-invoice", Short: "Refresh provider facts for an existing invoice", Positionals: []string{"ID"}, Examples: []string{"gregale billing refresh-invoice INVOICE_ID"}},
			{Name: "backfill-invoices", Short: "Import one page of missing provider invoices", Examples: []string{"gregale billing backfill-invoices", "gregale billing backfill-invoices --cursor TOKEN"}},
			{Name: "export", Short: "Export a partial FOCUS 1.4 invoice projection", Flags: []cliFlag{
				{Name: "month", Short: "invoice period-end month (required)", Value: "YYYY-MM"},
				{Name: "format", Short: "export encoding (default zip with CSV and metadata)", Value: "FORMAT", ClosedSet: []string{"zip", "csv", "metadata"}},
				{Name: "out", Short: "new output file (required for zip); - writes stdout", Value: "PATH"},
			}},
		},
		Examples: []string{"gregale billing export --month 2026-09 --out invoices.zip", "gregale billing export --month 2026-09 --format csv --out invoices.csv"},
	},
	{
		Name:    "approvals",
		DocSlug: "approvals",
		Short:   "Make production releases wait in their canary for approval",
		Examples: []string{
			"gregale release approval require --app my-api --approvals 2 --notify releases",
			"gregale release approval require --app my-api --approvals 1 --approvers developer --timeout 4h --notify releases",
			"gregale release approval pending --app my-api",
			"gregale release approval status v42 --app my-api",
			"gregale release reject v42 --app my-api --reason \"checkout latency is up\"",
		},
		Subcommands: []cliSub{
			{Name: "require", Short: "Require approvals for an app's production releases", Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project app)", Value: "slug"},
				{Name: "approvals", Short: "approvals each production release needs (1-5)", Value: "N", Req: true},
				{Name: "after-stage", Short: "canary stage the release waits in (default 1)", Value: "N"},
				{Name: "timeout", Short: "abort a release that waits longer (default 24h)", Value: "DURATION"},
				{Name: "approvers", Short: "who may approve (default admin: owners and admins)", Value: "ROLE", ClosedSet: []string{"admin", "developer"}},
				{Name: "allow-self-approval", Short: "count the deployer's own approval", Bool: true},
				{Name: "notify", Short: "Slack or email channels told when a release waits, is decided or times out", Value: "CHANNEL,...", Req: true},
			}},
			{Name: "policy", Short: "Show an app's approval policy", Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project app)", Value: "slug"},
			}},
			{Name: "off", Short: "Stop requiring approvals for an app", Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project app)", Value: "slug"},
			}},
			{Name: "pending", Short: "List an app's releases waiting for approval", Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project app)", Value: "slug"},
			}},
			{Name: "status", Short: "Show a release's approvals", Positionals: []string{"<deployment>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug, to resolve a vN revision", Value: "slug"},
			}},
			{Name: "approve", Short: "Approve a release (in the dashboard; prints its approval page)", Positionals: []string{"<deployment>"},
				Notes: []string{"A person signed in to the dashboard approves a release; the CLI's login token, an API key or CI cannot. The command fails with the release's approval page to open. `gregale release reject` works from the CLI."},
				Flags: []cliFlag{
					{Name: "app", Short: "app slug, to resolve a vN revision", Value: "slug"},
					{Name: "comment", Short: "note recorded with the approval", Value: "TEXT"},
				}},
			{Name: "reject", Short: "Reject a release and abort its rollout", Positionals: []string{"<deployment>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug, to resolve a vN revision", Value: "slug"},
				{Name: "reason", Short: "why the release is rejected", Value: "TEXT", Req: true},
			}},
		},
	},
	{
		Name:    "scheduled-releases",
		DocSlug: "scheduled-releases",
		Short:   "Build production releases now and start them at a set time",
		Examples: []string{
			"gregale deploy --at 02:00 --release-notify releases",
			"gregale release schedule list",
			"gregale release schedule set v42 --app my-api --at \"2026-10-22 09:00\" --rollout safe",
			"gregale release schedule set v42 --app my-api --at now",
			"gregale release schedule cancel v42 --app my-api",
		},
		Subcommands: []cliSub{
			{Name: "list", Short: "List scheduled releases, pending ones first", Flags: []cliFlag{
				{Name: "app", Short: "only this app's schedules", Value: "slug"},
			}},
			{Name: "show", Short: "Show a release's schedule", Positionals: []string{"<deployment>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug, to resolve a vN revision", Value: "slug"},
			}},
			{Name: "set", Short: "Schedule, or move, the start of a release waiting without traffic", Positionals: []string{"<deployment>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug, to resolve a vN revision", Value: "slug"},
				{Name: "at", Short: "when the rollout starts: now, +2h, 02:00, \"2026-10-22 02:00\" (local) or RFC 3339", Value: "WHEN", Req: true},
				{Name: "rollout", Short: "how the release reaches traffic (default: the app release policy)", Value: "MODE", ClosedSet: []string{"safe", "fast", "immediate"}},
				{Name: "notify", Short: "Slack or email channels told when the release starts or cannot start", Value: "CHANNEL,..."},
				{Name: "override-freeze", Short: "release into deploy freezes active at that time; the reason is audited", Value: "REASON"},
			}},
			{Name: "cancel", Short: "Cancel a pending schedule; the release stays built without traffic", Positionals: []string{"<deployment>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug, to resolve a vN revision", Value: "slug"},
			}},
		},
	},
	{
		Name:    "verify",
		DocSlug: "verification-contracts",
		Short:   "Check new deployments against gregale.verify.yaml before traffic",
		Examples: []string{
			"gregale release check validate",
			"gregale release check set --app my-api",
			"gregale release check get --app my-api --json",
		},
		Subcommands: []cliSub{
			{Name: "validate", Short: "Validate gregale.verify.yaml locally", Flags: []cliFlag{
				{Name: "file", Short: "contract file (default gregale.verify.yaml)", Value: "PATH"},
			}},
			{Name: "set", Short: "Store the contract on an app; new deployments must pass it", Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project app)", Value: "slug"},
				{Name: "file", Short: "contract file (default gregale.verify.yaml)", Value: "PATH"},
				{Name: "expected-revision", Short: "refuse unless the stored revision matches (0: none stored)", Value: "N"},
			}},
			{Name: "get", Short: "Show an app's stored contract", Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project app)", Value: "slug"},
			}},
			{Name: "delete", Short: "Remove an app's contract", Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project app)", Value: "slug"},
			}},
		},
	},
	{
		Name:    "freeze",
		DocSlug: "freeze",
		Short:   "Pause production releases for a window, weekly, or after rollbacks",
		Examples: []string{
			"gregale release freeze create --app my-api --for 2h --reason \"incident 4711\"",
			"gregale release freeze create --all-apps --weekly fri --at 16:00 --for 64h --tz Europe/Istanbul --reason \"no weekend releases\"",
			"gregale release freeze create --app my-api --after-rollback 1h --reason \"settle after automatic rollbacks\"",
			"gregale release freeze create --org acme --for 72h --reason \"holiday freeze\"",
			"gregale release freeze status --app my-api",
		},
		Subcommands: []cliSub{
			{Name: "create", Short: "Create a freeze", Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project app)", Value: "slug"},
				{Name: "all-apps", Short: "freeze every personal app of your account", Bool: true},
				{Name: "org", Short: "freeze every app of this company organization", Value: "org"},
				{Name: "reason", Short: "why releases are frozen (required, at most 200 characters)", Value: "TEXT", Req: true},
				{Name: "for", Short: "window length from --from (default now), or weekly length", Value: "DURATION"},
				{Name: "from", Short: "window start (RFC 3339)", Value: "TIME"},
				{Name: "until", Short: "window end (RFC 3339); omit --for and --until to freeze until lifted", Value: "TIME"},
				{Name: "weekly", Short: "weekly days, comma-separated", Value: "DAYS"},
				{Name: "at", Short: "weekly start time", Value: "HH:MM"},
				{Name: "tz", Short: "weekly time zone (IANA; default UTC)", Value: "ZONE"},
				{Name: "after-rollback", Short: "freeze an app for this long after Gregale rolls it back automatically", Value: "DURATION"},
			}},
			{Name: "list", Short: "List freezes that have not ended", Aliases: []string{"ls"}, Flags: []cliFlag{
				{Name: "app", Short: "only freezes covering this app", Value: "slug"},
				{Name: "org", Short: "a company organization's freezes", Value: "org"},
			}},
			{Name: "lift", Short: "Lift a freeze", Positionals: []string{"<id>"}, Flags: []cliFlag{
				{Name: "app", Short: "lift a freeze on this app", Value: "slug"},
				{Name: "org", Short: "lift a company organization's freeze", Value: "org"},
			}},
			{Name: "status", Short: "Show whether production releases of an app are frozen now", Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project app)", Value: "slug"},
			}},
		},
	},
	{
		Name:    "release-gates",
		DocSlug: "release-gates",
		Short:   "Stop rollouts on SLO, error, metric, check or AI regressions",
		Examples: []string{
			"gregale release gate create --app my-api --name checkout-slo --slo checkout --max-burn-rate 10",
			"gregale release gate create --app my-api --name no-new-errors --new-errors --min-events 3",
			"gregale release gate create --app my-api --name orders --metric orders_per_minute --below 5",
			"gregale release gate create --app my-api --name orders-drop --metric orders_per_minute --max-drop 30",
			"gregale release gate create --app my-api --name checkout-probe --check checkout",
			"gregale release gate create --app my-api --name ai-cost --ai cost_per_call --max-increase 30",
			"gregale release gate list --app my-api",
		},
		Subcommands: []cliSub{
			{Name: "list", Short: "List an app's release gates", Aliases: []string{"ls"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project app)", Value: "slug"},
			}},
			{Name: "add", Short: "Add a release gate", Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project app)", Value: "slug"},
				{Name: "name", Short: "gate name", Value: "NAME", Req: true},
				{Name: "slo", Short: "fail when this SLO burns too fast", Value: "NAME"},
				{Name: "max-burn-rate", Short: "SLO burn rate that fails the gate (default 10)", Value: "N"},
				{Name: "new-errors", Short: "fail when the release introduces new error groups", Bool: true},
				{Name: "max-new-groups", Short: "new error groups allowed (default 0)", Value: "N"},
				{Name: "min-events", Short: "events before a new error group counts (default 3)", Value: "N"},
				{Name: "metric", Short: "fail when this custom metric crosses a bound or moves too far", Value: "NAME"},
				{Name: "metric-label", Short: "with --metric: judge the series with this label (repeatable)", Value: "KEY=VALUE", Repeatable: true},
				{Name: "below", Short: "fail when the metric averages below this", Value: "VALUE"},
				{Name: "above", Short: "fail when the metric averages above this", Value: "VALUE"},
				{Name: "max-rise", Short: "fail when the metric rises more than this percent from before the rollout", Value: "PCT"},
				{Name: "max-drop", Short: "fail when the metric drops more than this percent from before the rollout", Value: "PCT"},
				{Name: "check", Short: "probe the canary and its stable revision with this synthetic check", Value: "NAME"},
				{Name: "max-failure-percent", Short: "failed probes allowed, in percent (default 10)", Value: "PCT"},
				{Name: "ai", Short: "fail when this AI gateway metric gets worse than the previous release's: error_rate, flagged_rate, cost_per_call or ttfb_ms", Value: "METRIC"},
				{Name: "max-increase", Short: "percent over the previous release that fails an --ai gate (default 50)", Value: "PCT"},
				{Name: "min-samples", Short: "requests, probes, metric values or AI calls before the gate is judged (default 20; 6 probes for --check)", Value: "N"},
			}},
			{Name: "rm", Short: "Remove a release gate", Aliases: []string{"delete"}, Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project app)", Value: "slug"},
				{Name: "yes", Short: "accepted for consistency; rm does not prompt", Bool: true},
			}},
		},
	},
	{
		Name:    "canary",
		DocSlug: "canary",
		Short:   "Advance canary stages, check their gates, or simulate a preset",
		Subcommands: []cliSub{
			{Name: "gate", Short: "Read the current profiling gate and route evidence", Positionals: []string{"<deployment-id>"}},
			{Name: "advance", Short: "Advance one observed stage with an optional audited profiling override", Positionals: []string{"<deployment-id>"}, Flags: []cliFlag{
				{Name: "expected-step", Short: "current canary_step, counted from 0 (timeline step 3 of 4 is 2)", Value: "N"},
				{Name: "profile-policy-revision", Short: "current policy revision for an explicit override", Value: "REV"},
				{Name: "profile-override-reason", Short: "audited reason for overriding only the profiling gate", Value: "TEXT"},
			}},
			{Name: "simulate", Short: "Estimate per-stage canary success from the last hour", Positionals: []string{"<slug>"}, Flags: []cliFlag{
				{Name: "canary-preset", Short: "canary ladder preset", Value: "PRESET", ClosedSet: []string{"slow", "balanced", "aggressive", "1-10-50-100", "adaptive"}},
			}},
		},
		// No group positional: gate and advance take a deployment id and
		// simulate takes the slug, so a group-level <slug> misled (H10-22).
	},
	{
		Name:                dispatchBuild,
		DocSlug:             "build",
		Short:               "Inspect builds, their provenance and SBOMs",
		CompletionPositions: buildCLICompletionPositions(),
		Subcommands: []cliSub{
			{Name: statusLiteral, Short: "Show the current status of one build", Positionals: []string{"<id>"}},
			{Name: "list", output: cliOutputBuildList, Short: "List builds and discover build IDs", Flags: []cliFlag{
				{Name: "app", Short: "filter to one app", Value: "SLUG"},
				{Name: "status", Short: "filter by lifecycle status", Value: "STATUS", ClosedSet: []string{"queued", "running", "succeeded", "failed", "cancelled"}},
				{Name: "limit", Short: "page size (1..200)", Value: "N"},
				{Name: "before", Short: "alias for --cursor", Value: "CURSOR"},
				{Name: "cursor", Short: "opaque cursor from a prior page", Value: "CURSOR"},
				{Name: "all", Short: "walk every page using --limit and --cursor"},
				{Name: "stream", Short: "emit JSON Lines as pages arrive; stdout requires --json --all", Bool: true},
				{Name: "output", Short: "publish a new JSON Lines file after all pages complete; requires --all", Value: "PATH"},
				{Name: "progress", Short: "export progress on stderr; requires --all --output", Value: "MODE", ClosedSet: []string{"off", "plain", "ndjson"}},
				{Name: "timeout", Short: "overall list read budget including page requests and retries (positive duration)", Value: "DURATION"},
			}},
			{Name: "provenance", Short: "Show the build provenance attestation", Positionals: []string{"<id>"}},
			{Name: "sbom", Short: "Show the build SBOM", Positionals: []string{"<id>"}},
		},
	},
	{
		Name:    "connect",
		DocSlug: "connect",
		Short:   "Connect your GitHub account or start the repository wizard",
		Subcommands: []cliSub{
			{Name: "github", Short: "Connect a GitHub account for repo deploys", Examples: []string{"gregale github connect"}},
			// Issue #961 / Mega-B PR-1: `connect repo <owner>/<name>`
			// opens the dashboard's /dashboard/apps/new?repo=... wizard
			// (PR-3 wires the server side). The CLI stays out of the
			// OAuth dance — the cookie-session dashboard is the
			// install-token trust root.
			{Name: "repo", Short: "Open the dashboard wizard to bind a repository to an app", Examples: []string{"gregale connect repo acme/my-api"}, Positionals: []string{"<owner>/<name>"}},
		},
	},
	{
		Name:    "github",
		DocSlug: "github",
		Short:   "Bind an app to a GitHub repository and check its connection",
		Subcommands: []cliSub{
			{Name: "status", Short: "Show an app's GitHub connection health", Examples: []string{"gregale github status my-api"}, Positionals: []string{"<slug>"}},
			{Name: "sync", Short: "Reconcile repository access with GitHub", Examples: []string{"gregale github sync my-api"}, Positionals: []string{"<slug>"}},
			{Name: "repos", Short: "List repositories the connected GitHub installation can see", Examples: []string{"gregale github repos my-api", "gregale github repos my-api --installation-id 12345"}, Positionals: []string{"<slug>"}, Flags: []cliFlag{
				{Name: "installation-id", Short: "GitHub App installation id (defaults to the app's, or the account's only one)", Value: "ID"},
			}},
			{Name: "bind", Short: "Bind an app to a visible GitHub repository", Examples: []string{"gregale github link my-api --repo acme/my-api --branch main"}, Positionals: []string{"<slug>"}, Flags: []cliFlag{
				{Name: "installation-id", Short: "GitHub App installation id (the app's, or the account's only one, when omitted)", Value: "ID"},
				{Name: "repo", Short: "GitHub repository OWNER/NAME", Value: "OWNER/NAME", Req: true},
				{Name: "branch", Short: "production branch (defaults to the repository's default branch)", Value: "BRANCH"},
				{Name: "deploy-branches", Short: "branch=scope mappings", Value: "MAPPINGS"},
			}},
			{Name: "setup", Short: "Bind GitHub, configure previews, and write an Actions workflow", Examples: []string{"gregale github setup my-api --repo acme/my-api --dry-run", "gregale github setup my-api --repo acme/my-api --preview --preview-ttl-hours 72", "gregale github setup my-api --repo acme/my-api --wait-for CI"}, Positionals: []string{"<slug>"}, Flags: []cliFlag{
				{Name: "repo", Short: "GitHub repository OWNER/NAME (required for a dry run)", Value: "OWNER/NAME"},
				{Name: "production-branch", Short: "production branch (default: current binding or the repository's default branch)", Value: "BRANCH"},
				{Name: "installation-id", Short: "GitHub App installation id (the app's, or the account's only one, when omitted)", Value: "ID"},
				{Name: "deploy-branches", Short: "comma-separated branch=environment mappings (default or registered environment)", Value: "MAPPINGS"},
				{Name: "pinned-sha", Short: "pin the generated deploy Action to this full 40-character commit SHA (default: immutable SHA embedded in the CLI release)", Value: "SHA"},
				{Name: "pin-action", Short: "resolve the current v0 deploy Action tag to its commit SHA"},
				{Name: "enable-action-updates", Short: "add a weekly GitHub Actions Dependabot updater"},
				{Name: "workflow", Short: "workflow path relative to repository root", Value: "PATH"},
				{Name: "preview", Short: "enable pull-request previews"},
				{Name: "no-preview", Short: "disable pull-request previews"},
				{Name: "preview-ttl-hours", Short: "preview lease in hours (1-720)", Value: "HOURS"},
				{Name: "preview-bots", Short: "preview pull requests opened by bots such as Dependabot"},
				{Name: "no-preview-bots", Short: "skip previews for pull requests opened by bots (the default)"},
				{Name: "preview-drafts", Short: "preview draft pull requests (the default)"},
				{Name: "no-preview-drafts", Short: "preview a draft pull request only once it is ready for review"},
				{Name: "preview-service-policy", Short: "preview-to-production service calls: deny|allow_marked", Value: "POLICY", ClosedSet: []string{"deny", "allow_marked"}},
				{Name: "root-dir", Short: "repository-relative source root for the root workload", Value: "DIR"},
				{Name: "ignore", Short: "comma-separated ignored change paths", Value: "PATHS"},
				{Name: "rollout", Short: "production rollout mode: standard|safe", Value: "MODE", ClosedSet: []string{"standard", "safe"}},
				{Name: "wait-for", Short: "deploy a branch push only after this GitHub Actions workflow (its name: field) succeeds for the commit", Value: "WORKFLOW"},
				{Name: "dry-run", Short: "show generated files without writing or changing remote state"},
				{Name: "force", Short: "overwrite an existing workflow file"},
			}},
			{Name: "disconnect", Short: "Remove the app's GitHub repository binding", Positionals: []string{"<slug>"}, Flags: []cliFlag{
				{Name: "yes", Short: "confirm removing the repository binding"},
			}},
		},
		Positionals: []string{"<slug>"},
	},
	{
		Name:    "cors",
		DocSlug: "cors",
		Short:   "Configure CORS for an app",
		Subcommands: []cliSub{
			{Name: "allow", Short: "Attach a CORS rule to an app", Positionals: []string{"<slug>", "<origin>", "[<origin>...]"}, Flags: []cliFlag{
				{Name: "method", Short: "allowed method (repeat)", Value: "VERB"},
				{Name: "credentials", Short: "enable Access-Control-Allow-Credentials"},
				{Name: "max-age", Short: "Access-Control-Max-Age in seconds (default 600)", Value: "N"},
				{Name: "host", Short: "match host (default: the app's first verified custom domain)", Value: "HOST"},
			}, Examples: []string{"gregale edge cors allow my-api https://app.example.com --method GET --method POST"}},
			{Name: "list", Aliases: []string{"ls"}, Short: "List an app's CORS rules", Notes: []string{"The app defaults to the linked one."}, Positionals: []string{"[<slug>]"}},
			{Name: "delete", Aliases: []string{"rm"}, Short: "Delete a CORS rule by id", Positionals: []string{"[<slug>]", "<rule-id>"}},
			{Name: "get", Aliases: []string{"show"}, Short: "Show per-app default CORS + active rules (defaults to linked context)", Positionals: []string{"[<slug>]"}},
		},
	},
	{
		Name:    "crons",
		DocSlug: "crons",
		Short:   "Manage scheduled HTTP requests and deployment commands",
		Subcommands: []cliSub{
			{Name: "next", Short: "Show upcoming expression times across app tasks", Notes: []string{"Includes state and policy caveats."}, Examples: []string{"gregale cron next --app my-api", "gregale cron next --app my-api --json"}, Flags: []cliFlag{{Name: "app", Short: "app slug (linked app or picker by default)", Value: "SLUG"}}},
			{Name: "list", Short: "List cron rules", Flags: []cliFlag{{Name: "app", Short: "app slug (defaults to the linked app; optional with -l)", Value: "slug"}, {Name: "selector", ShortName: "l", Short: "only crons whose labels match (preview)", Value: "SELECTOR"}, {Name: "one-off", Short: "list one-off requests (--at or --in) instead of cron rules", Bool: true, Capability: "delayed-execution"}}},
			{Name: "add", Short: "Schedule a POST to an app path, or a deployment command", Examples: []string{"gregale cron create --app my-api --interactive", "gregale cron create --app my-api --at 2030-01-01T09:00:00Z --path /report", "gregale cron create --app my-api --in 30m --path /reminders"}, Notes: []string{"With --at or --in, add schedules one request instead of a recurring cron and takes the flags of `gregale delayed-task add` (--payload, --method, --header, retries); --schedule and the command flags belong to recurring crons."}, Flags: []cliFlag{
				{Name: "at", Short: "send one request at this RFC3339 time instead of on a schedule", Value: "RFC3339", Capability: "delayed-execution"},
				{Name: "in", Short: "send one request after this delay (such as 30m) instead of on a schedule", Value: "DURATION", Capability: "delayed-execution"},
				{Name: "lock", Short: "run one at a time per --lock-key under this managed operation policy", Value: "POLICY", Capability: "operations"},
				{Name: "lock-key", Short: "JSON value that must run one at a time (requires --lock)", Value: "JSON", Capability: "operations"},
				{Name: "interactive", Short: "choose an HTTP path, schedule, and timezone, preview run times, and confirm creation", Bool: true},
				{Name: "app", Short: "app slug (defaults to linked context; interactive mode can also pick one)", Value: "slug"},
				{Name: "schedule", Short: "five-field cron expression (required unless interactive)", Value: "EXPR"},
				{Name: "path", Short: "path the cron sends a POST to (mutually exclusive with --command)", Value: "PATH"},
				{Name: "command", Short: "executable for a deployment command cron (preview: needs app tasks)", Value: "EXEC"},
				{Name: "arg", Short: "append one command argument (repeatable)", Value: "ARG"},
				{Name: "shell", Short: "run --command as one shell string"},
				{Name: "timeout-seconds", Short: "command timeout (default 600 seconds)", Value: "N"},
				{Name: "max-output-bytes", Short: "captured output limit (default 1048576 bytes)", Value: "N"},
				{Name: "timezone", Short: "IANA timezone (default UTC)", Value: "TZ"},
				{Name: "skip-if-running", Short: "skip fires while the previous run is active"},
				{Name: "retry-max", Value: "N", Short: "additional command attempts after failure or timeout"},
				{Name: "retry-backoff-seconds", Value: "N", Short: "base retry delay; doubles per attempt"},
				{Name: "schedule-policy", Short: "versioned schedule policy JSON", Value: "JSON"},
				{Name: "failure-rules", Short: "versioned failure and outcome-code rules JSON", Value: "JSON"},
			}},
			{Name: subStatus, Short: "Show the cron's Ready and LastRunSucceeded conditions (preview)", Positionals: []string{"<id>"}, Examples: []string{"gregale cron status CRON_ID"}},
			{Name: subWait, Short: "Wait until a condition holds (preview)", Positionals: []string{"<id>"}, Notes: []string{"Exits 0 when the condition holds, 1 when it is terminal and does not, 3 on timeout, 4 when not found."}, Examples: []string{"gregale cron wait CRON_ID"}, Flags: []cliFlag{
				{Name: "for", Short: "Ready or LastRunSucceeded; TYPE or TYPE=True|False|Unknown (default Ready)", Value: "CONDITION"},
				{Name: "timeout", Short: "maximum wait (default 2m)", Value: "DURATION"},
				{Name: "poll-interval", Short: "poll interval (default 2s; 1s to 1h)", Value: "DURATION"},
			}},
			{Name: subLabel, Short: "List, set or unset a cron's labels (preview)", Notes: []string{"Labels are key/value pairs with Kubernetes syntax; select crons with -l on cron list.", "Labels are not secret."}, Examples: []string{"gregale cron label set CRON_ID team=billing", "gregale cron label list CRON_ID"}, Subcommands: []cliSub{
				{Name: "list", Short: "Show a cron's labels", Positionals: []string{"<id>"}},
				{Name: "set", Short: "Set labels; an empty value is KEY=", Positionals: []string{"<id>", "KEY=VALUE..."}},
				{Name: "unset", Short: "Remove labels", Positionals: []string{"<id>", "KEY..."}},
			}},
			{Name: "info", Short: "Show one cron rule", Positionals: []string{"<id>"}, Flags: []cliFlag{
				{Name: "one-off", Short: "show a one-off request (--at or --in) instead of a cron rule", Bool: true, Capability: "delayed-execution"},
				{Name: "app", Short: "with --one-off, require the request to belong to this app", Value: "SLUG"},
			}},
			{Name: "update", Short: "Update one cron rule", Positionals: []string{"[<id>]"}, Examples: []string{"gregale cron update --app my-api --interactive"}, Flags: []cliFlag{
				{Name: "interactive", Short: "choose an HTTP task, edit current values, preview times, and confirm changes", Bool: true},
				{Name: "app", Short: "app slug for interactive task selection (linked app or picker by default)", Value: "SLUG"},
				{Name: "schedule", Short: "new five-field cron expression", Value: "EXPR"},
				{Name: "path", Short: "path the cron sends a POST to", Value: "PATH"},
				{Name: "timezone", Short: "IANA timezone", Value: "TZ"},
				{Name: "enable", Short: "enable the cron"},
				{Name: "disable", Short: "disable the cron"},
				{Name: "skip-if-running", Short: "skip fires while a previous run is active"},
				{Name: "allow-overlap", Short: "allow scheduled fires to overlap"},
				{Name: "retry-max", Value: "N", Short: "additional command attempts after failure or timeout"},
				{Name: "retry-backoff-seconds", Short: "base retry delay; doubles per attempt", Value: "N"},
				{Name: "schedule-policy", Short: "replace versioned schedule policy JSON", Value: "JSON"},
				{Name: "failure-rules", Short: "replace versioned failure and outcome-code rules JSON", Value: "JSON"},
				{Name: "clear-schedule-policy", Short: "remove the schedule policy", Bool: true},
				{Name: "clear-failure-rules", Short: "remove the failure rules", Bool: true},
			}},
			{Name: "rm", Short: "Delete one cron rule", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "yes", Short: "accepted for scripts; cron delete does not prompt", Bool: true}}},
			{Name: "run", Short: "Fire one cron immediately or choose and follow a manual request", Positionals: []string{"[<cron-id>]"}, Examples: []string{"gregale cron run --app my-api --interactive", "gregale cron run <cron-id>", "gregale cron run <cron-id> --wait"}, Flags: []cliFlag{
				{Name: "interactive", Short: "choose a task, review and confirm one manual run, then follow its request", Bool: true},
				{Name: "wait", Short: "follow the run; exit 0 only if it succeeds (1 failed or cancelled, 3 timeout)", Bool: true},
				{Name: "app", Short: "app slug for interactive selection (linked app or picker by default)", Value: "SLUG"},
				{Name: "timeout", Short: "maximum follow duration with --wait or --interactive (default 2m)", Value: "DURATION"},
			}},
			{Name: "fire-now", Short: "Read or follow an existing manual fire request", Positionals: []string{"<request-id>"}, Examples: []string{"gregale cron run get REQUEST_ID --wait --timeout 5m"}, Flags: []cliFlag{
				{Name: "wait", Short: "follow the existing request until terminal status", Bool: true},
				{Name: "timeout", Short: "maximum wait duration (default 2m; requires --wait)", Value: "DURATION"},
			}},
			{Name: "runs", Short: "Show execution history", Positionals: []string{"[<id>]"}, Examples: []string{"gregale cron runs --app my-api --interactive", "gregale cron runs <id>"}, Flags: []cliFlag{
				{Name: "interactive", Short: "choose a task, browse runs, and inspect command output", Bool: true},
				{Name: "app", Short: "app slug for interactive selection (linked app or picker by default)", Value: "SLUG"},
				{Name: "before", Short: "pagination cursor for older runs", Value: "CURSOR"},
				{Name: "limit", Short: "max runs to show (1..100)", Value: "N"},
				{Name: "run", Short: "show details and captured output for one command run", Value: "TASK-ID"},
			}},
			{Name: "occurrences", Short: "Inspect scheduled occurrence decisions", Positionals: []string{"<id>"}, Flags: []cliFlag{
				{Name: "before", Short: "alias for --cursor", Value: "ID"},
				{Name: "cursor", Short: "opaque continuation cursor", Value: "ID"},
				{Name: "all", Short: "walk every page using --limit and --cursor"},
				{Name: "limit", Short: "max occurrence decisions (1..200)", Value: "N"},
			}},
			{Name: "cancel", Short: "Cancel a command-cron run, or a one-off request", Positionals: []string{"<cron-id> <run-id> | <request-id>"}, Notes: []string{"With one id, cancels a one-off request made with --at or --in; --app then requires it to belong to that app."}, Flags: []cliFlag{
				{Name: "app", Short: "with a one-off request, require it to belong to this app", Value: "SLUG"},
			}},
		},
	},
	{
		Name:    "triggers",
		DocSlug: "triggers",
		Short:   "Manage event triggers from message brokers and queues",
		Subcommands: []cliSub{
			{Name: "list", Short: "List triggers", Flags: []cliFlag{
				{Name: "app", Short: "filter to an app slug", Value: "slug"},
				{Name: "kind", Short: "filter by trigger kind", ClosedSet: triggerBrokerKindNames},
			}},
			{Name: "get", Short: "Show one trigger", Positionals: []string{"<id>"}},
			{Name: "create", Short: "Create a broker trigger", Flags: []cliFlag{
				{Name: "lock", Short: "run one at a time per --lock-key under this managed operation policy", Value: "POLICY", Capability: "operations"},
				{Name: "lock-key", Short: "JSON value that must run one at a time (requires --lock)", Value: "JSON", Capability: "operations"},
				{Name: "app", Short: "app slug", Req: true, Value: "slug"},
				{Name: "kind", Short: "trigger kind", Req: true, Value: "kind", ClosedSet: triggerCreateKindNames},
				{Name: "slug", Short: "trigger slug", Value: "slug"},
				{Name: "config", Short: "JSON config (inline | @file | -)", Value: "JSON"},
				{Name: "enabled", Short: "enable the trigger"},
				{Name: "disabled", Short: "disable the trigger"},
				{Name: "batch-size", Short: "maximum records per dispatch batch", Value: "N"},
				{Name: "batch-window-ms", Short: "accepted but not applied: a batch is what one poll returns", Value: "N"},
				{Name: "max-attempts", Short: "maximum delivery attempts", Value: "N"},
				{Name: "payload-max-bytes", Short: "maximum broker payload size", Value: "N"},
				{Name: "broker-poison-strategy", Short: "kafka poison strategy", Value: "commit|seek-to-offset", ClosedSet: []string{api.BrokerPoisonStrategyCommit, api.BrokerPoisonStrategySeekToOffset}},
				{Name: "delivery", Short: "one invocation per record or per dispatch batch", Value: "record|batch", ClosedSet: []string{api.TriggerDeliveryRecord, api.TriggerDeliveryBatch}},
			}},
			{Name: "update", Short: "Update one trigger", Positionals: []string{"<id>"}, Flags: []cliFlag{
				{Name: "enabled", Short: "enable the trigger"},
				{Name: "disabled", Short: "disable the trigger"},
				{Name: "config", Short: "replace JSON config (inline | @file | -)", Value: "JSON"},
				{Name: "batch-size", Short: "maximum records per dispatch batch", Value: "N"},
				{Name: "batch-window-ms", Short: "accepted but not applied: a batch is what one poll returns", Value: "N"},
				{Name: "max-attempts", Short: "maximum delivery attempts", Value: "N"},
				{Name: "payload-max-bytes", Short: "maximum broker payload size", Value: "N"},
				{Name: "broker-poison-strategy", Short: "kafka poison strategy", Value: "commit|seek-to-offset", ClosedSet: []string{api.BrokerPoisonStrategyCommit, api.BrokerPoisonStrategySeekToOffset}},
				{Name: "delivery", Short: "one invocation per record or per dispatch batch", Value: "record|batch", ClosedSet: []string{api.TriggerDeliveryRecord, api.TriggerDeliveryBatch}},
			}},
			{Name: "delete", Short: "Delete one trigger", Positionals: []string{"<id>"}, Flags: []cliFlag{
				{Name: "quiet", Short: "skip the typed confirmation (for scripts)"},
				{Name: "yes", Short: "confirm trigger deletion without prompting", Bool: true},
			}},
			{Name: "pause", Short: "Disable one trigger", Positionals: []string{"<id>"}},
			{Name: "resume", Short: "Enable one trigger", Positionals: []string{"<id>"}},
			{Name: "records", Short: "List recent trigger records", Positionals: []string{"<id>"}, Flags: []cliFlag{
				{Name: "state", Short: "filter by record state", Value: "STATE", ClosedSet: triggerRecordStateNames},
			}},
			{Name: "retry", Short: "Re-drive one trigger record", Positionals: []string{"<trigger-id>", "<record-id>"}},
			{Name: "drop", Short: "Drop one trigger record", Positionals: []string{"<trigger-id>", "<record-id>"}},
			{Name: "dlq", Short: "List dead-letter records", Positionals: []string{"<id>"}, Flags: []cliFlag{
				{Name: "reason", Short: "filter by dead-letter reason", Value: "REASON"},
			}},
			{Name: "metrics", Short: "Show per-state trigger metrics", Positionals: []string{"<id>"}},
		},
	},
	{
		Name:    "workers",
		DocSlug: "workers",
		Short:   "Inspect and manage background worker pools",
		Subcommands: []cliSub{
			{Name: "list", Short: "List background worker pools, or one pool by app", Positionals: []string{"[<app>]"}, Flags: []cliFlag{
				{Name: "app", Short: "list only this app's worker pool", Value: "slug"},
			}},
			{Name: "status", Short: "Show real-time status and autoscaling for a worker pool", Positionals: []string{"[<app>]"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (optional; defaults to linked context)", Value: "slug"},
			}},
			{Name: "logs", Short: "Tail logs for a background worker pool", Positionals: []string{"[<app>]"}, Flags: []cliFlag{
				{Name: "follow", Short: "follow new log lines"},
				{Name: "grep", Short: "filter log lines by substring", Value: "SUBSTR"},
				{Name: "since", Short: "filter log lines after timestamp", Value: "RFC3339"},
				{Name: "level", Short: "filter log lines by level (info|warn|error)", Value: "LEVEL"},
			}},
			{Name: "scale", Short: "Adjust scaling bounds and graceful drain for a worker pool", Positionals: []string{"<app>"}, Flags: []cliFlag{
				{Name: "min", Short: "min worker replicas (0 = scale-to-zero)", Value: "N"},
				{Name: "max", Short: "max worker replicas", Value: "N"},
				{Name: "target", Short: "target backlog per worker", Value: "N"},
				{Name: "metric", Short: "autoscaling metric (queue_lag | queue_depth | custom)", Value: "METRIC"},
				{Name: "name", Short: "custom metric name (required with --metric custom)", Value: "CUSTOM_METRIC"},
				{Name: "drain-timeout", Short: "shutdown grace duration (e.g. 90s, 2m)", Value: "DURATION"},
				{Name: "stop-signal", Short: "stop signal (e.g. SIGTERM, SIGINT, SIGQUIT)", Value: "SIG"},
			}},
		},
		Positionals: []string{"[<slug>]"},
	},
	{
		Name:     "jobs",
		DocSlug:  "jobs",
		Short:    "Manage jobs that run to completion",
		Examples: []string{"gregale jobs", "gregale job overview nightly-report", "gregale jobs --help"},
		Subcommands: []cliSub{
			{Name: "resume", Short: "Recover a saved Job run: observe, read failures or collect results", Flags: resumeRecordedRunCLIFlags("job"), Examples: []string{"gregale job resume --list", "gregale job resume --job nightly-report --overview", "gregale job resume --job nightly-report --logs", "gregale job resume --job nightly-report --results", "gregale job resume --run RUN_ID"}},
			{Name: "list", Short: "List jobs in this account", Flags: []cliFlag{
				{Name: "limit", Short: "page size (1..200, default 50)", Value: "N"},
				{Name: "offset", Short: "starting offset (>= 0)", Value: "N"},
				{Name: "all", Short: "walk every page using --limit and --offset"},
				{Name: "selector", ShortName: "l", Short: "only jobs whose labels match (preview)", Value: "SELECTOR"},
			}},
			{Name: subLabel, Short: "List, set or unset a job's labels (preview)", Notes: []string{"Labels are key/value pairs with Kubernetes syntax; select jobs with -l on job list.", "Labels are not secret."}, Examples: []string{"gregale job label set nightly-report team=billing", "gregale job label list nightly-report"}, Subcommands: []cliSub{
				{Name: "list", Short: "Show a job's labels", Positionals: []string{"<job>"}},
				{Name: "set", Short: "Set labels; an empty value is KEY=", Positionals: []string{"<job>", "KEY=VALUE..."}},
				{Name: "unset", Short: "Remove labels", Positionals: []string{"<job>", "KEY..."}},
			}},
			{Name: "next", Short: "Show upcoming recurring Job expression times and readiness", Examples: []string{"gregale job next", "gregale job next --json"}},
			{Name: "add", Short: "Create a new job", Positionals: []string{"[<name>]"}, Examples: []string{"gregale job create --interactive"}, Flags: []cliFlag{
				{Name: "interactive", Bool: true, Short: "choose a name, image, command, resources, and optional recurring schedule"},
				{Name: "image", Value: "REF", Short: "OCI image (required unless interactive)"},
				{Name: "command", Value: "ARGV", Short: "comma-separated entrypoint (e.g. /bin/sh,-c,echo hi); escape a comma inside an argument with a backslash, pass a JSON array, or give the command after --"},
				{Name: "ram", Value: "MB", Short: "billable memory in MB (0 = plan default)"},
				{Name: "timeout", Value: "SECONDS", Short: "per-task wall-clock deadline (0 = plan default)"},
				{Name: "parallelism", Value: "N", Short: "max concurrent tasks across a run (0 = plan default)"},
				{Name: "retries", Value: "N", Short: "per-task max retries (0 = plan default)"},
				{Name: "schedule", Value: "EXPR", Short: "recurring five-field cron schedule"},
				{Name: "timezone", Value: "TZ", Short: "IANA timezone for the recurring schedule"},
				{Name: "schedule-policy", Value: "JSON", Short: "versioned recurring schedule policy JSON"},
				{Name: "failure-rules", Value: "JSON", Short: "versioned exit-code and outcome retry rules JSON"},
			}},
			{Name: "info", Short: "Inspect Job readiness (saved Job by default)", Positionals: []string{"[<name>]"}, Flags: []cliFlag{
				{Name: "check", Bool: true, Short: "exit 0 only for an active Job with a ready image; excludes --wait-ready"},
				{Name: "wait-ready", Bool: true, Short: "wait for selected image preparation"},
				{Name: "timeout", Value: "DURATION", Short: "maximum image wait (default 5m)"},
				{Name: "poll-interval", Value: "DURATION", Short: "polling interval (default 2s)"},
			}, Examples: []string{"gregale job get", "gregale job get --check", "gregale job get --wait-ready", "gregale job get my-job --wait-ready --timeout 5m"}},
			{Name: "update", Short: "Update one job", Positionals: []string{"[<name>]"}, Examples: []string{"gregale job update --interactive"}, Flags: []cliFlag{
				{Name: "interactive", Bool: true, Short: "choose a Job, edit resources and schedule, and confirm changes"},
				{Name: "image", Value: "REF", Short: "new OCI image"},
				{Name: "command", Value: "ARGV", Short: "new comma-separated entrypoint (e.g. /bin/sh,-c,echo hi); escape a comma inside an argument with a backslash, pass a JSON array, or give the command after --"},
				{Name: "ram", Value: "MB", Short: "new RAM (MB)"},
				{Name: "timeout", Value: "SECONDS", Short: "new per-task timeout"},
				{Name: "parallelism", Value: "N", Short: "new max parallel tasks"},
				{Name: "retries", Value: "N", Short: "new per-task max retries"},
				{Name: "pause", Short: "halt future dispatches (status=paused)"},
				{Name: "resume", Short: "resume dispatches (status=active)"},
				{Name: "schedule", Value: "EXPR", Short: "replace recurring cron schedule"},
				{Name: "timezone", Value: "TZ", Short: "replace schedule IANA timezone"},
				{Name: "unschedule", Short: "remove recurring schedule"},
				{Name: "schedule-policy", Value: "JSON", Short: "replace versioned recurring schedule policy JSON"},
				{Name: "failure-rules", Value: "JSON", Short: "replace versioned exit-code and outcome retry rules JSON"},
			}},
			{Name: "rm", Short: "Soft-delete one job", Positionals: []string{"[<name>]"}, Flags: []cliFlag{{Name: "interactive", Bool: true, Short: "choose a Job, review configuration, and confirm removal"}}, Examples: []string{"gregale job delete --interactive"}},
			{Name: "run", Short: "Dispatch a new run (fan-out N tasks)", Positionals: []string{"[<job-name>]"}, Examples: []string{"gregale job run --interactive", "gregale job run <job-name>", "gregale job run nightly-report --tasks 10 --wait --wait-timeout 10m", "gregale job run nightly-report --tasks 10 --out-dir ./results", "gregale job run nightly-report --tasks 10 --results", "gregale job run --dry-run", "gregale job run --saved-job --dry-run", "gregale job run --wait-ready --results", "gregale job run export --lock exports --lock-key '\"customer-42\"'"}, Notes: []string{"With --lock, the run is submitted through the lock (what `gregale operations start-job` does) and takes only --tasks, --run-file and --idempotency-key."}, Flags: []cliFlag{
				{Name: "lock", Short: "run one at a time per --lock-key under this managed operation policy", Value: "POLICY", Capability: "operations"},
				{Name: "lock-key", Short: "JSON value that must run one at a time (requires --lock)", Value: "JSON", Capability: "operations"},
				{Name: "saved-job", Bool: true, Short: "use local jobs defaults for the Job name and omitted settings; excludes a positional Job name"},
				{Name: "wait-ready", Bool: true, Short: "wait for selected image preparation before submitting"},
				{Name: "image-wait-timeout", Value: "DURATION", Short: "image preparation deadline (default 5m; requires --wait-ready)"},
				{Name: "image-poll-interval", Value: "DURATION", Short: "image polling interval (default 2s; requires --wait-ready)"},
				{Name: "interactive", Bool: true, Short: "choose a Job, review settings, and confirm one run"},
				{Name: "wait", Bool: true, Short: "wait for the accepted run to succeed (explicit Job only)"},
				{Name: "results", Bool: true, Short: "wait and collect outputs (default ./results/JOB/RUN_ID)"},
				{Name: "out-dir", Value: "DIR", Short: "collect whole-run managed artifacts after success; implies --wait"},
				{Name: "all-artifacts", Bool: true, Short: "ignore saved artifact filters for this invocation"},
				{Name: "include", Value: "GLOB", Short: "repeatable artifact-name glob for collection; requires --out-dir or --results; quote patterns"}, {Name: "exclude", Value: "GLOB", Short: "repeatable artifact-name glob to omit; requires --out-dir or --results; exclusions take precedence"},
				{Name: "wait-timeout", Value: "DURATION", Short: "wait deadline after acceptance (default 10m; requires --wait, --out-dir, or --results)"},
				{Name: "poll-interval", Value: "DURATION", Short: "wait read interval (default 2s; 1s to 1h; requires --wait, --out-dir, or --results)"},
				{Name: "dry-run", Bool: true, Short: "preview effective run settings locally without submitting"},
				{Name: "tasks", Value: "N", Short: "number of tasks to fan out (or use --input)"},
				{Name: "retries", Value: "N", Short: "override retry max for this run"},
				{Name: "timeout", Value: "SECONDS", Short: "override task timeout for this run"},
				{Name: "input", Value: "ID=REF", Short: "repeatable input binding"},
				{Name: "input-manifest-uri", Value: "URI", Short: "account-readable input manifest object"},
				{Name: "input-manifest-sha256", Value: "DIGEST", Short: "SHA-256 of exact manifest bytes"},
				{Name: "parallelism", Value: "N", Short: "maximum concurrent tasks"},
				{Name: "flexible", Short: "use spare capacity within a start window"},
				{Name: "eligible-at", Value: "RFC3339", Short: "earliest task start"},
				{Name: "latest-start-at", Value: "RFC3339", Short: "latest task start"},
				{Name: "fail-fast", Short: "cancel unstarted tasks after permanent failure"},
				{Name: "failure-rules", Value: "JSON", Short: "override versioned exit-code and outcome retry rules for this run"},
			}},
			{Name: "runs", Short: "List runs (saved Job by default)", Positionals: []string{"[<name>]"}, Examples: []string{"gregale job runs", "gregale job runs --failed-only --all"}, Flags: []cliFlag{
				{Name: "failed-only", Bool: true, Short: "show failed and dead-letter runs in fetched history; use --all for subsequent pages"},
				{Name: "status", Short: "filter fetched history by aggregate status; use --all to scan subsequent pages", Value: "STATUS", ClosedSet: []string{"queued", "running", "succeeded", "failed", "cancelled", "dead_letter"}},
				{Name: "limit", Short: "page size (1..200, default 50)", Value: "N"},
				{Name: "offset", Short: "starting offset (>= 0)", Value: "N"},
				{Name: "all", Short: "walk every page using --limit and --offset"},
			}},
			{Name: "overview", Short: "Summarize Job readiness, latest run and next commands", Notes: []string{"Uses the saved Job by default."}, Positionals: []string{"[<name>]"}, Flags: []cliFlag{{Name: "check", Bool: true, Short: "exit 0 only for an active Job, ready image, and succeeded latest run"}}, Examples: []string{"gregale job overview", "gregale job overview --check", "gregale job overview nightly-report --json"}},
			{Name: "status", Short: "Read one exact or latest Job run summary", Notes: []string{"Uses the saved Job and its latest run by default."}, Positionals: []string{"[<name>]", "[<run-id|latest>]"}, Flags: []cliFlag{{Name: "check", Bool: true, Short: "exit 0 only when the recorded run status is succeeded"}, {Name: "conditions", Bool: true, Short: "print the run's Succeeded and Progressing conditions instead (preview)"}}, Examples: []string{"gregale job status", "gregale job status nightly-report", "gregale job status nightly-report RUN_ID --check", "gregale job status nightly-report latest", "gregale --json jobs status nightly-report RUN_ID"}},
			{Name: "occurrences", Short: "Inspect recurring schedule decisions", Positionals: []string{"[<name>]"}, Examples: []string{"gregale job occurrences --interactive"}, Flags: []cliFlag{
				{Name: "interactive", Bool: true, Short: "choose a Job and browse scheduled occurrence decisions"},
				{Name: "before", Short: "alias for --cursor", Value: "ID"},
				{Name: "cursor", Short: "opaque continuation cursor", Value: "ID"},
				{Name: "all", Short: "walk every page using --limit and --cursor"},
				{Name: "limit", Short: "max occurrence decisions (1..200)", Value: "N"},
			}},
			{Name: "wait", Short: "Follow a Job run (saved Job and latest by default)", Positionals: []string{"[<name>]", "[<run-id|latest>]"}, Flags: []cliFlag{
				{Name: "for", Value: "CONDITION", Short: "wait for a run condition instead (Succeeded, Progressing; TYPE=True|False|Unknown); exits 0 holds, 1 terminal, 3 timeout, 4 not found (preview)"},
				{Name: "interactive", Bool: true, Short: "choose a Job and run"},
				{Name: "out-dir", Value: "DIR", Short: "collect artifacts after success, verifying matching existing files; non-interactive target only"},
				{Name: "include", Value: "GLOB", Short: "repeatable artifact-name glob for collection; requires --out-dir; quote patterns"}, {Name: "exclude", Value: "GLOB", Short: "repeatable artifact-name glob to omit; requires --out-dir; exclusions take precedence"},
				{Name: "timeout", Value: "DURATION", Short: "maximum wait duration (default 10m)"},
				{Name: "poll-interval", Value: "DURATION", Short: "polling interval (default 2s)"},
			}, Examples: []string{"gregale job wait", "gregale job wait nightly-report", "gregale job wait nightly-report latest --timeout 10m", "gregale job wait --interactive", "gregale job wait my-job RUN_ID --timeout 10m --json"}},
			{Name: "cancel", Short: "Cancel a run", Positionals: []string{"[<name>]", "[<run-id>]"}, Flags: []cliFlag{{Name: "dry-run", Bool: true, Short: "inspect target status, task counts, and cancellation effects without cancelling"}, {Name: "interactive", Bool: true, Short: "choose an unfinished run, review progress, and confirm cancellation"}, {Name: "yes", Bool: true, Short: "accepted for consistency; cancel does not prompt"}}, Examples: []string{"gregale job cancel nightly-report RUN_ID --dry-run", "gregale job cancel --interactive"}},
			{Name: "defaults", Short: "Show or manage non-secret project-local Job defaults", Examples: []string{"gregale job defaults", "gregale job defaults show", "gregale job defaults --help"}, Subcommands: []cliSub{
				{Name: "set", Short: "Replace saved Job defaults", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "dry-run", Bool: true, Short: "preview current/proposed settings without saving or submitting"}, {Name: "tasks", Value: "N", Short: "default positive task count"}, {Name: "results", Bool: true, Short: "collect results by default"}, {Name: "wait-ready", Bool: true, Short: "wait for image preparation before submitting by default"}, {Name: "include", Value: "GLOB", Short: "repeatable saved artifact-name glob; quote patterns"}, {Name: "exclude", Value: "GLOB", Short: "repeatable saved artifact-name glob to omit"}}},
				{Name: "update", Short: "Change saved Job defaults while preserving omitted settings", Positionals: []string{"[<name>]"}, Examples: []string{"gregale job defaults update --tasks 3 --dry-run", "gregale job defaults update --clear-tasks --dry-run", "gregale job defaults update --results=false", "gregale job defaults update --all-artifacts"}, Flags: []cliFlag{
					{Name: "dry-run", Bool: true, Short: "preview changes while preserving omitted settings; no writes or submissions"},
					{Name: "tasks", Value: "N", Short: "replace default positive task count"},
					{Name: "clear-tasks", Bool: true, Short: "unset saved task count while preserving other settings; excludes --tasks"},
					{Name: "results", Bool: true, Short: "replace results preference; use --results=false to disable"},
					{Name: "wait-ready", Bool: true, Short: "replace image-wait preference; use --wait-ready=false to disable"},
					{Name: "include", Value: "GLOB", Short: "repeatable glob; explicit filters replace both saved lists"},
					{Name: "exclude", Value: "GLOB", Short: "repeatable glob to omit; explicit filters replace both saved lists"},
					{Name: "all-artifacts", Bool: true, Short: "clear saved artifact filters"},
					{Name: "add-include", Value: "GLOB", Repeatable: true, Short: "append include glob; preserve other filters and skip duplicates"},
					{Name: "remove-include", Value: "GLOB", Repeatable: true, Short: "remove exact saved include glob; unknown patterns fail"},
					{Name: "add-exclude", Value: "GLOB", Repeatable: true, Short: "append exclude glob; preserve other filters and skip duplicates"},
					{Name: "remove-exclude", Value: "GLOB", Repeatable: true, Short: "remove exact saved exclude glob; unknown patterns fail"},
				}},
				{Name: "show", Short: "Show saved Job settings, their path, and local recovery readiness"},
				{Name: "clear", Short: "Remove saved Job defaults", Flags: []cliFlag{{Name: "dry-run", Bool: true, Short: "show settings and inheritance effects without removing the file"}}, Examples: []string{"gregale job defaults clear --dry-run"}},
			}},
			{Name: "results", Short: "Wait for success and collect outputs", Notes: []string{"Output files that already exist are verified, not replaced."}, Positionals: []string{"[<name>]", "[<run-id|latest>]"}, Examples: []string{"gregale job results nightly-report", "gregale job results nightly-report latest --out-dir ./results", "gregale job results nightly-report latest --out-dir ./results --dry-run"}, Flags: []cliFlag{
				{Name: "out-dir", Value: "DIR", Short: "local destination (default ./results/JOB/RUN_ID)"},
				{Name: "all-artifacts", Bool: true, Short: "ignore saved artifact filters for this invocation"},
				{Name: "dry-run", Bool: true, Short: "preview current artifacts without waiting or writing files"},
				{Name: "timeout", Value: "DURATION", Short: "maximum wait duration (default 10m)"},
				{Name: "poll-interval", Value: "DURATION", Short: "polling interval (default 2s)"},
				{Name: "include", Value: "GLOB", Short: "repeatable artifact-name glob; quote patterns"},
				{Name: "exclude", Value: "GLOB", Short: "repeatable artifact-name glob to omit; exclusions take precedence"},
			}},
			{Name: "tasks", Short: "List tasks (saved Job and latest run by default)", Positionals: []string{"[<name>]", "[<run-id|latest>]"}, Flags: []cliFlag{{Name: "all", Bool: true, Short: "read all task pages from the starting offset"}, {Name: "limit", Value: "N", Short: "task page size (1..200)"}, {Name: "offset", Value: "N", Short: "starting task offset (non-negative)"}, {Name: "unsuccessful-only", Bool: true, Short: "scan all task pages for failed, timeout, oom, and cancelled tasks"}, {Name: "failed-only", Bool: true, Short: "scan all task pages and show failed, timeout, and oom tasks"}, {Name: "artifacts-only", Bool: true, Short: "scan task pages for valid manifests containing artifacts"}, {Name: "include", Value: "GLOB", Short: "repeatable artifact-name glob; requires --artifacts-only; quote patterns"}, {Name: "exclude", Value: "GLOB", Short: "repeatable artifact-name glob to omit; requires --artifacts-only; exclusions take precedence"}, {Name: "interactive", Bool: true, Short: "choose a run, browse task pages, and filter unsuccessful tasks"}}, Examples: []string{"gregale job tasks --unsuccessful-only", "gregale job tasks", "gregale job tasks --failed-only", "gregale job tasks --artifacts-only", "gregale job tasks nightly-report latest --all", "gregale job tasks nightly-report latest --failed-only", "gregale job tasks nightly-report latest", "gregale job tasks --interactive"}},
			{Name: "attempts", Short: "List retained attempts for one task in an exact or latest run", Positionals: []string{"[<name>]", "[<run-id|latest>]", "[<task-index>]"}, Flags: []cliFlag{{Name: "task", Value: "N", Short: "task index; omitted Job uses local defaults, omitted run uses latest"}, {Name: "unsuccessful-only", Bool: true, Short: "filter fetched history to failed, timeout, oom, and cancelled attempts"}, {Name: "failed-only", Bool: true, Short: "filter fetched history to failed, timeout, and oom attempts"}, {Name: "all", Bool: true, Short: "read all retained attempt pages from the starting offset"}, {Name: "limit", Value: "N", Short: "history page size (1..200; server default 50)"}, {Name: "offset", Value: "N", Short: "starting history offset (non-negative)"}, {Name: "interactive", Bool: true, Short: "choose a task and inspect retained attempts and output"}}, Examples: []string{"gregale job attempts --task 2 --unsuccessful-only --all", "gregale job attempts --task 2 --failed-only --all", "gregale job attempts nightly-report latest 0 --all --failed-only", "gregale job attempts nightly-report latest 0 --all", "gregale job attempts nightly-report latest 0", "gregale job attempts --interactive"}},
			{Name: "retry", Short: "Retry one failed task", Notes: []string{"With --task, uses the saved Job and its newest run."}, Positionals: []string{"[<name>]", "[<run-id>]", "[<task-index>]"}, Flags: []cliFlag{{Name: "dry-run", Bool: true, Short: "read task state and preview retry without starting another attempt"}, {Name: "results", Bool: true, Short: "wait for success and collect outputs into ./results/JOB/RUN_ID, verifying existing files"}, {Name: "include", Value: "GLOB", Short: "artifact-name glob; requires --results"}, {Name: "exclude", Value: "GLOB", Short: "artifact-name glob to omit; requires --results"}, {Name: "all-artifacts", Bool: true, Short: "ignore saved artifact filters; requires --results"}, {Name: "task", Value: "N", Short: "task index; omitted Job uses local defaults, omitted run uses latest"}, {Name: "wait", Bool: true, Short: "wait for the whole run after one task retry"}, {Name: "wait-timeout", Value: "DURATION", Short: "wait deadline after retry acceptance (default 10m; requires --wait or --results)"}, {Name: "poll-interval", Value: "DURATION", Short: "wait read interval (default 2s; 1s to 1h; requires --wait or --results)"}, {Name: "interactive", Bool: true, Short: "choose a failed task, review eligibility, and confirm one retry"}}, Examples: []string{"gregale job retry --task 2 --dry-run", "gregale job retry --task 2 --results", "gregale job retry --task 2", "gregale job retry nightly-report latest --task 2 --wait", "gregale job retry nightly-report RUN_ID 0 --wait", "gregale job retry --interactive"}},
			{Name: "replay-failed", Short: "Replay unsuccessful tasks of a Job run", Notes: []string{"An omitted Job uses local defaults; an omitted run uses the latest."}, Positionals: []string{"[<name>]", "[<run-id|latest>]"}, Flags: []cliFlag{{Name: "dry-run", Bool: true, Short: "read source tasks and preview replay without starting a new run"}, {Name: "results", Bool: true, Short: "wait for recovery success and collect outputs into ./results/JOB/NEW_RUN_ID, verifying existing files"}, {Name: "include", Value: "GLOB", Short: "artifact-name glob; requires --results"}, {Name: "exclude", Value: "GLOB", Short: "artifact-name glob to omit; requires --results"}, {Name: "all-artifacts", Bool: true, Short: "ignore saved artifact filters; requires --results"}, {Name: "wait", Bool: true, Short: "wait for the new recovery run"}, {Name: "wait-timeout", Value: "DURATION", Short: "wait deadline after replay acceptance (default 10m; requires --wait or --results)"}, {Name: "poll-interval", Value: "DURATION", Short: "wait read interval (default 2s; 1s to 1h; requires --wait or --results)"}, {Name: "interactive", Bool: true, Short: "choose a source run, review unsuccessful tasks, and confirm replay"}}, Examples: []string{"gregale job replay nightly-report latest --dry-run", "gregale job replay --results", "gregale job replay", "gregale job replay nightly-report latest --wait", "gregale job replay nightly-report RUN_ID --wait", "gregale job replay --interactive"}},
			{Name: "artifact-url", Short: "Verify a managed result and get a signed URL", Positionals: []string{"[<name>]", "[<run-id|latest>]", "[<task-index>]", "[<artifact-name>]"}, Flags: []cliFlag{{Name: "interactive", Bool: true, Short: "choose a task and managed output artifact"}}, Examples: []string{"gregale job artifact get nightly-report latest 0 report.csv", "gregale job artifact get --interactive", "gregale job artifact get <name> <run-id> <task-index> <artifact-name>"}},
			{Name: "artifact-download", Short: "Download and verify current managed artifacts", Positionals: []string{"[<name>]", "[<run-id|latest>]", "[<task-index>]", "[<artifact-name>]"}, Flags: []cliFlag{{Name: "task", Value: "N", Short: "single-artifact task index; omitted Job uses local defaults, omitted run uses latest"}, {Name: "out", Value: "PATH", Short: "new destination file; required for a single artifact"}, {Name: "all", Bool: true, Short: "download all current managed artifacts"}, {Name: "all-tasks", Bool: true, Short: "download current managed artifacts across all task pages into task directories"}, {Name: "include", Value: "GLOB", Short: "repeatable artifact-name glob for bulk modes; quote patterns"}, {Name: "exclude", Value: "GLOB", Short: "repeatable artifact-name glob to omit in bulk modes; exclusions take precedence"}, {Name: "dry-run", Bool: true, Short: "preview bulk destinations, bytes, and conflicts; requires --all or --all-tasks"}, {Name: "resume", Bool: true, Short: "verify and skip matching files; requires bulk mode and an explicit run UUID"}, {Name: "out-dir", Value: "DIR", Short: "destination directory, created when missing; required in bulk mode"}}, Examples: []string{"gregale job artifact download --task 2 report.csv --out report.csv", "gregale job artifact download nightly-report latest 0 report.csv --out report.csv"}},
			{Name: "artifacts", Short: "List recorded task artifacts and managed download commands", Flags: []cliFlag{{Name: "task", Value: "N", Short: "task index; omitted Job uses local defaults, omitted run uses latest"}, {Name: "attempt", Short: "retained attempt number (metadata only)", Value: "N"}, {Name: "include", Value: "GLOB", Short: "repeatable artifact-name glob; quote patterns"}, {Name: "exclude", Value: "GLOB", Short: "repeatable artifact-name glob to omit; exclusions take precedence"}}, Positionals: []string{"[<name>]", "[<run-id|latest>]", "[<task-index>]"}, Examples: []string{"gregale job artifacts --task 2", "gregale job artifacts --task 2 --attempt 1", "gregale job artifacts nightly-report latest 0"}},
			{Name: "logs", Short: "Read unsuccessful-task logs by default, or select one task", Positionals: []string{"[<name>]", "[<run-id|latest>]", "[<task-index>]"}, Examples: []string{"gregale job logs", "gregale job logs nightly-report latest 0 --follow", "gregale job logs nightly-report", "gregale job logs --failed-only", "gregale job logs --task 0", "gregale job logs nightly-report --task 0", "gregale job logs nightly-report latest 0", "gregale job logs --interactive"}, Flags: []cliFlag{
				{Name: "follow", Bool: true, Short: "stream the task's output live until it finishes (-f)"},
				{Name: "failed-only", Bool: true, Short: "scan task pages and read current logs for failed, timeout, and oom tasks"},
				{Name: "unsuccessful-only", Bool: true, Short: "scan task pages and read current logs for failed, timeout, oom, and cancelled tasks"},
				{Name: "task", Value: "N", Short: "task index shortcut; omitted Job uses saved defaults, omitted run uses latest"},
				{Name: "attempt", Value: "N", Short: "read retained output for a positive attempt number (explicit task only)"},
				{Name: "interactive", Bool: true, Short: "choose a Job, run, and task to inspect"},
				{Name: "max-bytes", Short: "maximum log payload size (1..1048576)", Value: "N"},
			}},
			{Name: "registry", Short: "Manage private registry credentials for one job", Subcommands: []cliSub{
				{Name: "list", Short: "List registry credentials for the job", Positionals: []string{"<job>"}},
				{Name: "set", Short: "Store a registry credential for the job", Positionals: []string{"[<job>]"}, Examples: []string{"gregale job registry set --interactive"}, Flags: []cliFlag{
					{Name: "interactive", Bool: true, Short: "choose a Job, enter a hidden token, and review add or replace"},
					{Name: "registry", Short: "registry host", Value: "HOST", Req: true},
					{Name: "user", Short: "registry user", Value: "USER", Req: true},
					{Name: "password-stdin", Short: "read the password from stdin"},
					{Name: "password", Short: "registry password (prefer --password-stdin)", Value: "PASSWORD"},
				}},
				{Name: "rm", Short: "Remove a registry credential from the job", Positionals: []string{"[<job>]"}, Examples: []string{"gregale job registry rm --interactive"}, Flags: []cliFlag{{Name: "interactive", Bool: true, Short: "choose a credential, review metadata, and confirm removal"},
					{Name: "registry", Short: "registry host (required unless interactive)", Value: "HOST"},
				}},
			}},
		},
	},
	{
		Name:    "stored-workflows",
		DocSlug: "stored-workflows",
		Short:   "Build, monitor and control stored workflows",
		Examples: []string{
			"gregale workflow stored init --list",
			"gregale workflow stored check --app billing --scenarios scenarios.yaml",
			"gregale workflow stored diff --app billing --name approval-flow",
			"gregale workflow stored init --template scheduled-report --path reports",
			"gregale workflow stored runs --app billing --name approval-flow --status failed",
			"gregale workflow stored diagnose --app billing --name approval-flow --run RUN_ID",
			"gregale workflow stored recovery-preview --app billing --name approval-flow --since 2026-10-01T00:00:00Z --until 2026-10-02T00:00:00Z",
			"gregale workflow stored recover --app billing --name approval-flow --run RUN_ID:COUNT --idempotency-key recovery-batch-1",
			"gregale workflow stored list --app billing",
			"gregale workflow stored get --app billing --name paid-invoice",
			"gregale workflow stored health --app billing --name paid-invoice",
			"gregale workflow stored pause --app billing --name paid-invoice --expected-version VERSION",
			"gregale workflow stored resume --app billing --name paid-invoice --expected-version VERSION",
			"gregale workflow stored revisions list --app billing --name paid-invoice",
			"gregale workflow stored revisions show --app billing --name paid-invoice --revision 42",
			"gregale workflow stored validate --app billing --file stored_workflow.yaml",
			"gregale workflow stored simulate --app billing --file stored_workflow.yaml --input-file sample.json",
			"gregale workflow stored apply --app billing --file stored_workflow.yaml --expected-version 0",
			"gregale workflow stored publish --app billing --name paid-invoice --expected-version VERSION",
			"gregale workflow stored restore --app billing --name paid-invoice --revision 42 --expected-version VERSION",
			"gregale workflow stored delete --app billing --name paid-invoice --expected-version VERSION --yes",
		},
		HelpNotes: []string{
			"VERSION is the \"version\" returned by the previous write (or shown by get/list). Versions come from one counter shared by every stored workflow in the app, so a new draft saved with --expected-version 0 usually returns a version greater than 1.",
			"Revision numbers in `revisions list` (\"revision\", also \"version\") are what --revision takes. Resume restores the published trigger.enabled; it does not enable a definition with trigger.enabled: false.",
		},
		Subcommands: []cliSub{
			{Name: "live", Short: "Start, observe and check saved cases against real execution", Subcommands: storedWorkflowLiveCLISubs()},
			{Name: "diff", Short: "Compare draft and published definition fields without exposing values", Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "SLUG"}, {Name: "name", Short: "stored workflow name", Req: true, Value: "NAME"}}},
			{Name: "check", Short: "Check simulation scenarios and expected step outcomes", Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "SLUG"}, {Name: "scenarios", Short: "scenario suite YAML or JSON file", Req: true, Value: "PATH"}, {Name: "require-coverage", Short: "fail on unexcluded coverage hints"}, {Name: "suggest", Short: "write coverage scenario starters to a new file"}, {Name: "suggest-out", Short: "new suggestion file (requires --suggest; defaults beside the suite)", Value: "PATH"}}},
			{Name: "init", Short: "Create a local stored workflow starter with simulation samples", Flags: []cliFlag{{Name: "template", Short: "stored workflow starter name", Value: "NAME"}, {Name: "path", Short: "new directory (defaults to starter name)", Value: "DIR"}, {Name: "list", Short: "list starters without creating files"}}},
			{Name: "list", Short: "List stored workflow versions and ownership for an app", Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "SLUG"}, {Name: "environment", Short: "project environment that holds the workflow (default production)", Value: "ENV"}}},
			{Name: "get", Short: "Inspect stored workflow state or export a definition", Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "SLUG"}, {Name: "environment", Short: "project environment that holds the workflow (default production)", Value: "ENV"}, {Name: "name", Short: "stored workflow name", Req: true, Value: "NAME"}, {Name: "definition-out", Short: "export the selected definition as JSON to a new file", Value: "PATH"}, {Name: "published", Short: "export the published definition instead of the draft"}}},
			{Name: "runs", Short: "List run history for one stored workflow", Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "SLUG"}, {Name: "name", Short: "stored workflow name", Req: true, Value: "NAME"}, {Name: "status", Short: "pending, running, awaiting_event, succeeded, failed or dead", Value: "STATUS"}, {Name: "limit", Short: "page size (1..100, default 50)", Value: "N"}, {Name: "offset", Short: "page offset", Value: "N"}, {Name: "created-after", Short: "inclusive RFC3339 creation-time start", Value: "RFC3339"}, {Name: "created-before", Short: "inclusive RFC3339 creation-time end", Value: "RFC3339"}}},
			{Name: "diagnose", Short: "Diagnose a run belonging to the selected stored workflow", Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "SLUG"}, {Name: "name", Short: "stored workflow name", Req: true, Value: "NAME"}, {Name: "run", Short: "workflow run UUID", Req: true, Value: "UUID"}}},
			{Name: "history", Short: "Inspect retained recovery automation history", Flags: []cliFlag{{Name: "app", Req: true, Value: "SLUG", Short: "app slug"}, {Name: "workflow", Value: "NAME", Short: "native workflow filter"}, {Name: "run", Value: "UUID", Short: "native run filter"}, {Name: "policy-version", Value: "N", Short: "policy version filter"}, {Name: "created-after", Value: "RFC3339", Short: "inclusive start"}, {Name: "created-before", Value: "RFC3339", Short: "inclusive end"}, {Name: "after", Value: "CURSOR", Short: "next page cursor"}, {Name: "limit", Value: "N", Short: "page size (default 25, max 100)"}}},
			{Name: "health", Short: "Inspect app recovery health or named stored workflow run reliability", Flags: []cliFlag{{Name: "stall-after-seconds", Value: "SECONDS", Short: "app recovery evaluation threshold (default 300)"}, {Name: "app", Short: "app slug", Req: true, Value: "SLUG"}, {Name: "name", Short: "stored workflow name", Value: "NAME"}, {Name: "created-after", Short: "inclusive RFC3339 window start (max 30 days)", Value: "RFC3339"}, {Name: "created-before", Short: "inclusive RFC3339 window end", Value: "RFC3339"}}},
			{Name: "report", Short: "Summarize workflow recovery outcomes over a time window", Flags: []cliFlag{
				{Name: "app", Req: true, Value: "SLUG", Short: "app slug"},
				{Name: "workflow", Value: "NAME", Short: "workflow name filter"},
				{Name: "policy-version", Value: "N", Short: "policy version filter"},
				{Name: "since", Value: "DURATION", Short: "lookback, at most 30 days (default 7d)"},
				{Name: "created-after", Value: "RFC3339", Short: "inclusive start; excludes --since"},
				{Name: "created-before", Value: "RFC3339", Short: "inclusive end"},
			}},
			{Name: "recover", Short: "Resume selected failed runs with per-run generation checks", Notes: []string{"Reports each run's outcome."}, Flags: []cliFlag{{Name: "plan-out", Short: "save reviewed selection to a new plan file without resuming", Value: "PATH"}, {Name: "app", Short: "app slug", Req: true, Value: "SLUG"}, {Name: "name", Short: "stored workflow name", Req: true, Value: "NAME"}, {Name: "run", Short: "run UUID and original expected resume count; repeatable, at most 25", Req: true, Value: "UUID:COUNT"}, {Name: "idempotency-key", Short: "stable batch key; reuse for interrupted retries", Req: true, Value: "KEY"}}},
			{Name: "event-recovery-plan", Short: "Save selected retained stored workflow routing actions for review", Flags: []cliFlag{{Name: "app", Req: true, Value: "SLUG", Short: "app slug"}, {Name: "name", Req: true, Value: "NAME", Short: "stored workflow name"}, {Name: "source", Req: true, Value: "SOURCE", Short: "event source"}, {Name: "event", Req: true, Value: "ID", Short: "selected event ID; repeatable, at most 25"}, {Name: "idempotency-key", Req: true, Value: "KEY", Short: "stable batch key"}, {Name: "out", Req: true, Value: "PATH", Short: "new event plan file"}}},
			{Name: "recovery-health", Short: "Inspect recovery execution attention and explicit action hints", Flags: []cliFlag{{Name: "app", Req: true, Value: "SLUG", Short: "app slug"}}},

			{Name: "recovery-policy", Short: "Inspect, preview or update recovery policy", Flags: []cliFlag{{Name: "app", Req: true, Value: "SLUG", Short: "app slug"}, {Name: "file", Value: "PATH", Short: "policy JSON with expected_version"}, {Name: "preview", Short: "preview --file without changing policy"}, {Name: "queue", Short: "inspect automatic retry queue"}, {Name: "control", Value: "pause|resume", Short: "control automatic execution"}, {Name: "reason", Value: "TEXT", Short: "operator control reason"}}},
			{Name: "recovery-policy-evaluate", Short: "Compare a proposed recovery policy with recent history", Flags: []cliFlag{
				{Name: "app", Req: true, Value: "SLUG", Short: "app slug"},
				{Name: "file", Req: true, Value: "PATH", Short: "proposed policy JSON with expected_version"},
				{Name: "workflow", Value: "NAME", Short: "only sample this workflow"},
				{Name: "since", Value: "DURATION", Short: "lookback, at most 30 days (default 7d)"},
				{Name: "created-after", Value: "RFC3339", Short: "inclusive start; excludes --since"},
				{Name: "created-before", Value: "RFC3339", Short: "inclusive end"},
			}},
			{Name: "recovery-suppress", Short: "Stop one queued automatic retry", Flags: []cliFlag{
				{Name: "app", Req: true, Value: "SLUG", Short: "app slug"},
				{Name: "review", Req: true, Value: "UUID", Short: "review ID"},
				{Name: "action", Req: true, Value: "UUID", Short: "queued action ID"},
				{Name: "policy-version", Req: true, Value: "N", Short: "observed policy version"},
				{Name: "reason", Req: true, Value: "TEXT", Short: "why the retry is stopped"},
			}},
			{Name: "recovery-policy-reviews", Short: "Inspect policy decisions and export prepared plans", Flags: []cliFlag{{Name: "app", Req: true, Value: "SLUG", Short: "app slug"}, {Name: "review", Value: "UUID", Short: "retained review"}, {Name: "plan-out", Value: "PATH", Short: "export selected prepared plan"}, {Name: "after", Value: "UUID", Short: "review pagination cursor"}, {Name: "limit", Value: "N", Short: "page limit"}}},
			{Name: "recovery-response-plan", Short: "Save reviewed cancellation and retry actions", Flags: []cliFlag{{Name: "app", Req: true, Value: "SLUG", Short: "app slug"}, {Name: "job", Req: true, Value: "UUID", Short: "native recovery job"}, {Name: "key", Req: true, Value: "KEY", Short: "stable response key"}, {Name: "reason", Req: true, Value: "TEXT", Short: "operator reason"}, {Name: "plan-out", Req: true, Value: "PATH", Short: "new saved plan"}, {Name: "cancel-position", Value: "N", Short: "item to cancel (repeatable)"}, {Name: "retry-position", Value: "N", Short: "saved failed item to retry (repeatable)"}, {Name: "rate", Value: "N", Short: "retry admission rate"}}},
			{Name: "recovery-response-preview", Short: "Recheck saved actions without applying", Flags: []cliFlag{{Name: "plan", Req: true, Value: "PATH", Short: "saved response plan"}}},
			{Name: "recovery-response-apply", Short: "Apply saved actions with durable receipts", Flags: []cliFlag{{Name: "plan", Req: true, Value: "PATH", Short: "saved response plan"}, {Name: "yes", Req: true, Bool: true, Short: "confirm reviewed actions"}}},
			{Name: "recovery-response-status", Short: "Reconcile retained action receipts and execution outcomes", Flags: []cliFlag{{Name: "plan", Req: true, Value: "PATH", Short: "saved response plan"}}},
			{Name: "recovery-cancel-preview", Short: "Review or cancel one admitted recovery generation", Flags: []cliFlag{{Name: "app", Req: true, Value: "SLUG", Short: "app slug"}, {Name: "job", Req: true, Value: "UUID", Short: "native recovery job"}, {Name: "position", Req: true, Value: "N", Short: "frozen item position"}, {Name: "resume-count", Req: true, Value: "N", Short: "reviewed admitted generation"}, {Name: "reason", Req: true, Value: "TEXT", Short: "operator reason"}}},
			{Name: "recovery-cancel", Short: "Review or cancel one admitted recovery generation", Flags: []cliFlag{{Name: "app", Req: true, Value: "SLUG", Short: "app slug"}, {Name: "job", Req: true, Value: "UUID", Short: "native recovery job"}, {Name: "position", Req: true, Value: "N", Short: "frozen item position"}, {Name: "resume-count", Req: true, Value: "N", Short: "reviewed admitted generation"}, {Name: "reason", Req: true, Value: "TEXT", Short: "operator reason"}, {Name: "yes", Req: true, Bool: true, Short: "confirm exact generation cancellation"}}},
			{Name: "failures", Short: "List captured initial workflow failures", Flags: []cliFlag{{Name: "app", Req: true, Value: "SLUG", Short: "app slug"}, {Name: "name", Value: "NAME", Short: "workflow filter"}, {Name: "after", Value: "CURSOR", Short: "next page cursor"}, {Name: "limit", Value: "N", Short: "page size (at most 100)"}}},
			{Name: "recovery-retry-evidence", Short: "Diagnose or repair verified automatic retry evidence", Flags: []cliFlag{{Name: "app", Req: true, Value: "SLUG", Short: "app slug"}, {Name: "review", Req: true, Value: "UUID", Short: "automatic retry review"}, {Name: "action", Req: true, Value: "UUID", Short: "automatic retry action"}, {Name: "parent", Bool: true, Short: "inspect or repair pending retry parent evidence"}, {Name: "repair", Bool: true, Short: "save a verified terminal outcome"}, {Name: "request-id", Value: "UUID", Short: "stable repair request identifier"}, {Name: "reason", Value: "TEXT", Short: "operator repair reason"}}},
			{Name: "failure-recovery-evidence", Short: "Diagnose or repair verified initial recovery evidence", Flags: []cliFlag{{Name: "app", Req: true, Value: "SLUG", Short: "app slug"}, {Name: "review", Req: true, Value: "UUID", Short: "initial recovery review"}, {Name: "repair", Bool: true, Short: "save a verified terminal outcome"}, {Name: "request-id", Value: "UUID", Short: "stable repair request identifier"}, {Name: "reason", Value: "TEXT", Short: "operator repair reason"}}},
			{Name: "failure-recovery-reviews", Short: "List retained durable first recovery reviews", Flags: []cliFlag{{Name: "app", Req: true, Value: "SLUG", Short: "app slug"}, {Name: "after", Value: "UUID", Short: "next page cursor"}, {Name: "limit", Value: "N", Short: "page size"}}},
			{Name: "failure-recovery-review", Short: "Prepare, inspect, submit or cancel a durable first recovery review", Flags: []cliFlag{{Name: "app", Req: true, Value: "SLUG", Short: "app slug"}, {Name: "failure", Value: "UUID", Short: "captured initial failure"}, {Name: "expected-policy-version", Value: "N", Short: "saved policy version"}, {Name: "review", Value: "UUID", Short: "durable review"}, {Name: "decision", Value: "DECISION", Short: "submit or cancel"}, {Name: "reason", Value: "TEXT", Short: "operator reason"}}},
			{Name: "failure-recovery-plan", Short: "Preview an initial failure and save a reviewed first recovery plan", Flags: []cliFlag{{Name: "app", Req: true, Value: "SLUG", Short: "app slug"}, {Name: "failure", Req: true, Value: "UUID", Short: "captured initial failure"}, {Name: "policy", Value: "PATH", Short: "candidate policy dry run"}, {Name: "plan-out", Value: "PATH", Short: "new reviewed recovery plan"}, {Name: "key", Value: "KEY", Short: "stable recovery key"}}},
			{Name: "recovery-retry-plan", Short: "Review recovery failures and save an explicit retry plan", Flags: []cliFlag{{Name: "app", Req: true, Value: "SLUG", Short: "app slug"}, {Name: "job", Req: true, Value: "UUID", Short: "parent recovery job"}, {Name: "position", Value: "N", Short: "reviewed parent item position (repeatable)"}, {Name: "plan-out", Value: "PATH", Short: "new reviewed retry plan file"}, {Name: "key", Value: "KEY", Short: "stable idempotency key for the retry plan"}}},
			{Name: "recovery-start", Short: "Submit a reviewed stored workflow run plan as a durable server job", Flags: []cliFlag{{Name: "plan", Req: true, Value: "PATH", Short: "reviewed run plan"}, {Name: "rate", Value: "N", Short: "maximum recoveries per second (1..100)"}, {Name: "execution-deadline", Value: "DURATION", Short: "advisory execution deadline (zero disables)"}, {Name: "execution-stall", Value: "DURATION", Short: "no-progress warning threshold (default 15m)"}, {Name: "reason", Value: "TEXT", Short: "optional operator reason"}}},
			{Name: "event-recovery-start", Short: "Submit a reviewed stored workflow event plan as a durable server job", Flags: []cliFlag{{Name: "plan", Req: true, Value: "PATH", Short: "reviewed event plan"}, {Name: "rate", Value: "N", Short: "maximum recoveries per second (1..100)"}, {Name: "reason", Value: "TEXT", Short: "optional operator reason"}}},
			{Name: "event-recover", Short: "Execute a reviewed event plan with fresh receipt checks and a journal", Flags: []cliFlag{{Name: "plan", Req: true, Value: "PATH", Short: "reviewed event plan"}, {Name: "journal", Req: true, Value: "PATH", Short: "new execution journal"}}},
			{Name: "recovery-plan", Short: "Execute a saved recovery plan with a durable per-attempt journal", Flags: []cliFlag{{Name: "plan", Short: "reviewed recovery plan file", Req: true, Value: "PATH"}, {Name: "journal", Short: "new journal file for this execution", Req: true, Value: "PATH"}}},
			{Name: "recovery-preview", Short: "Inspect failed-run recovery and schedule catch-up without writes", Notes: []string{"Includes retained events."}, Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "SLUG"}, {Name: "name", Short: "stored workflow name", Req: true, Value: "NAME"}, {Name: "from", Short: "RFC3339 event acceptance and schedule preview start", Req: true, Value: "TIME"}, {Name: "until", Short: "RFC3339 end/evaluation time (default now)", Value: "TIME"}, {Name: "limit", Short: "runs per status and event scan page (1..25, default 10)", Value: "N"}, {Name: "run-offset", Short: "offset in each failed/dead run page", Value: "N"}, {Name: "event-after", Short: "retained event preview cursor", Value: "CURSOR"}}},
			{Name: "failure-policy", Short: "Inspect failure pauses and history, or configure monitoring", Notes: []string{"Also previews a resume."}, Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "SLUG"}, {Name: "name", Short: "stored workflow name", Req: true, Value: "NAME"}, {Name: "enabled", Short: "enable or disable monitoring; required when configuring", Value: "BOOL"}, {Name: "expected-version", Short: "current failure policy version; required when configuring", Value: "N"}, {Name: "failure-threshold", Short: "terminal failures needed to pause (1..10000, default 3)", Value: "N"}, {Name: "min-completed-runs", Short: "minimum completed outcomes (1..10000, default 5)", Value: "N"}, {Name: "window-seconds", Short: "observation window (60..86400, default 300)", Value: "N"}}},
			{Name: "failure-resume", Short: "Preview retained work and explicitly clear a failure pause", Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "SLUG"}, {Name: "name", Short: "stored workflow name", Req: true, Value: "NAME"}, {Name: "expected-generation", Short: "current failure pause generation", Req: true, Value: "N"}}},
			{Name: "pause", Short: "Stop future scheduled and event-triggered admissions", Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "SLUG"}, {Name: "environment", Short: "project environment that holds the workflow (default production)", Value: "ENV"}, {Name: "name", Short: "stored workflow name", Req: true, Value: "NAME"}, {Name: "expected-version", Short: "current stored workflow version", Req: true, Value: "N"}}},
			{Name: "resume", Short: "Resume automatic scheduled and event-triggered admissions", Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "SLUG"}, {Name: "environment", Short: "project environment that holds the workflow (default production)", Value: "ENV"}, {Name: "name", Short: "stored workflow name", Req: true, Value: "NAME"}, {Name: "expected-version", Short: "current stored workflow version", Req: true, Value: "N"}}},
			{Name: "revisions", Short: "Inspect immutable published snapshots", Subcommands: []cliSub{
				{Name: "list", Short: "List published revisions for a stored workflow", Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "SLUG"}, {Name: "environment", Short: "project environment that holds the workflow (default production)", Value: "ENV"}, {Name: "name", Short: "stored workflow name", Req: true, Value: "NAME"}, {Name: "limit", Short: "page size (1..100, default 50)", Value: "N"}, {Name: "offset", Short: "number of revisions to skip", Value: "N"}}},
				{Name: "show", Short: "Inspect a revision or export its definition", Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "SLUG"}, {Name: "environment", Short: "project environment that holds the workflow (default production)", Value: "ENV"}, {Name: "name", Short: "stored workflow name", Req: true, Value: "NAME"}, {Name: "revision", Short: "published revision number", Req: true, Value: "N"}, {Name: "definition-out", Short: "export the definition as JSON to a new file", Value: "PATH"}}},
			}},
			{Name: "restore", Short: "Restore a published revision as a draft", Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "SLUG"}, {Name: "name", Short: "stored workflow name", Req: true, Value: "NAME"}, {Name: "revision", Short: "published revision number to restore", Req: true, Value: "N"}, {Name: "expected-version", Short: "current version; use 0 if deleted", Req: true, Value: "N"}}},
			{Name: "delete", Short: "Delete a stored workflow using its current version", Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "SLUG"}, {Name: "environment", Short: "project environment that holds the workflow (default production)", Value: "ENV"}, {Name: "name", Short: "stored workflow name", Req: true, Value: "NAME"}, {Name: "expected-version", Short: "current stored workflow version", Req: true, Value: "N"}, {Name: "yes", Short: "required explicit confirmation of stored workflow deletion", Req: true, Bool: true}, {Name: "restore-manifest", Short: "allow the current YAML definition to own this stored workflow again"}}},
			{Name: "validate", Short: "Validate a stored workflow definition without saving it", Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "SLUG"}, {Name: "file", Short: "YAML or JSON definition file", Req: true, Value: "PATH"}}},
			{Name: "simulate", Short: "Trace a stored workflow with sample input and mocked outputs", Notes: []string{"Does not run steps."}, Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "SLUG"}, {Name: "file", Short: "YAML or JSON definition file", Req: true, Value: "PATH"}, {Name: "input-file-id", Short: "retained data file below context.input_dir (repeatable)", Value: "PATH=FILE_UUID"},
				{Name: "input-file", Short: "sample workflow input JSON file", Value: "PATH"}, {Name: "mock-outputs-file", Short: "JSON object of action outputs keyed by step name", Value: "PATH"}, {Name: "mock-item-outputs-file", Short: "JSON object of for_each output arrays keyed by step name", Value: "PATH"}, {Name: "mock-attempts-file", Short: "JSON object of ordered attempt outcomes keyed by step name", Value: "PATH"}, {Name: "mock-item-attempts-file", Short: "JSON object mapping loops and zero-based item indexes to attempt outcomes", Value: "PATH"}, {Name: "require-complete", Short: "fail if mocks leave steps unresolved"}}},
			{Name: "apply", Short: "Save a stored workflow definition as a draft", Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "SLUG"}, {Name: "environment", Short: "project environment that holds the workflow (default production)", Value: "ENV"}, {Name: "file", Short: "YAML or JSON definition file", Req: true, Value: "PATH"}, {Name: "expected-version", Short: "current version; use 0 for a new draft", Req: true, Value: "N"}}},
			{Name: "publish-policy", Short: "Inspect or set required server publishing checks", Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "SLUG"}, {Name: "mode", Short: "set publishing requirement (admin scope)", Value: "MODE", ClosedSet: []string{"optional", "scenarios", "coverage"}}, {Name: "expected-version", Short: "current policy version (required when setting mode)", Value: "N"}}},
			{Name: "publish", Short: "Publish the current stored workflow draft", Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "SLUG"}, {Name: "environment", Short: "project environment that holds the workflow (default production)", Value: "ENV"}, {Name: "name", Short: "stored workflow name", Req: true, Value: "NAME"}, {Name: "expected-version", Short: "current version of the draft", Req: true, Value: "N"}, {Name: "take-over-manifest", Short: "explicitly take over YAML ownership"}, {Name: "scenarios", Short: "check scenarios against the saved draft before publishing", Value: "PATH"}, {Name: "require-coverage", Short: "require coverage before publishing (requires --scenarios)"}}},
		},
	},
	{
		Name:    "workflows",
		DocSlug: "workflows",
		Short:   "Manage durable execution workflows",
		Subcommands: []cliSub{
			{Name: "defaults", Short: "Show or manage project-local workflow recovery selectors", Examples: []string{"gregale workflow defaults", "gregale workflow defaults --help"}, Subcommands: []cliSub{
				{Name: "set", Short: "Save a preferred workflow name and recorded app locally", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "app", Value: "SLUG", Req: true, Short: "recorded app slug for recovery; target existence is not checked"}, {Name: "dry-run", Bool: true, Short: "preview destination, before/after selectors, and proposed recovery readiness without saving"}}, Examples: []string{"gregale workflow defaults set order-processing --app payments-api", "gregale workflow defaults set order-processing --app payments-api --dry-run"}},
				{Name: "show", Short: "Show saved workflow and app selectors and recovery readiness", Notes: []string{"Includes the preference file path."}},
				{Name: "update", Short: "Change saved workflow selectors while preserving omitted settings", Positionals: []string{"[<name>]"}, Flags: []cliFlag{{Name: "app", Value: "SLUG", Short: "replace the saved recorded app selector"}, {Name: "dry-run", Bool: true, Short: "preview updated selectors and local recovery readiness without saving"}}, Examples: []string{"gregale workflow defaults update --app billing-api --dry-run", "gregale workflow defaults update nightly-report --dry-run"}},
				{Name: "clear", Short: "Clear workflow recovery preferences without deleting run records", Flags: []cliFlag{{Name: "dry-run", Bool: true, Short: "preview saved selectors and removal effects without deleting files"}}, Examples: []string{"gregale workflow defaults clear --dry-run"}},
			}},
			{Name: "resume-wait", Short: "Recover a saved Workflow run: observe or read diagnostics", Flags: resumeRecordedRunCLIFlags("workflow"), Examples: []string{"gregale workflow recover --saved-workflow --latest --dry-run", "gregale workflow recover --list", "gregale workflow recover --workflow order-processing --overview", "gregale workflow recover --workflow order-processing --diagnose", "gregale workflow recover --run RUN_ID"}},
			{Name: "list", Short: "List workflow runs for an app", Examples: []string{"gregale workflow list --workflow-name nightly-report --all", "gregale workflow list --app billing --workflow-name paid-invoice --status failed", "gregale workflow list --app billing --created-after 2026-10-01T00:00:00Z --created-before 2026-10-05T23:59:59Z"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project app)", Value: "SLUG"},
				{Name: "limit", Short: "page size (1..100)", Value: "N"},
				{Name: "offset", Short: "starting page offset", Value: "N"},
				{Name: "all", Short: "walk all matching pages from the selected offset", Bool: true},
				{Name: "status", Short: "filter by workflow run status", Value: "STATUS"},
				{Name: "workflow-name", Short: "filter by exact workflow name", Value: "NAME"},
				{Name: "created-after", Short: "inclusive RFC3339 creation-time start", Value: "RFC3339"},
				{Name: "created-before", Short: "inclusive RFC3339 creation-time end", Value: "RFC3339"},
			}},
			{Name: "schedules", Short: "Inspect recurring workflow schedules and preview their next fires", Flags: []cliFlag{{Name: "app", Short: "application slug", Req: true, Value: "SLUG"}}, Subcommands: []cliSub{
				{Name: "preview", Short: "Simulate upcoming fires and the next catch-up decision", Examples: []string{"gregale workflow schedule simulate --app billing --workflow nightly", "gregale workflow schedule simulate --app billing --workflow nightly --at 2027-03-28T00:00:00Z --count 8"}, Flags: []cliFlag{
					{Name: "app", Short: "app slug", Req: true, Value: "SLUG"},
					{Name: "workflow", Short: "schedule workflow name", Req: true, Value: "NAME"},
					{Name: "at", Short: "hypothetical evaluator time", Value: "RFC3339"},
					{Name: "since", Short: "simulated previous evaluation time", Value: "RFC3339"},
					{Name: "count", Short: "upcoming fires to return (1..20, default 5)", Value: "N"},
				}},
			}},
			{Name: "schedule-history", Short: "Inspect recurring workflow admission history", Flags: []cliFlag{
				{Name: "app", Short: "application slug", Req: true, Value: "SLUG"},
				{Name: "platform-tenant-id", Short: "filter by tenant UUID", Value: "UUID"},
				{Name: "cursor", Short: "next cursor from the previous page", Value: "UUID"},
				{Name: "limit", Short: "maximum occurrences (1-200)", Value: "N"},
			}, Subcommands: []cliSub{
				{Name: "replay-preview", Short: "Check skipped occurrences against definitions, overlap and quota", Examples: []string{"gregale workflow schedule history replay-preview --app billing --occurrence-id <uuid>"}, Flags: []cliFlag{
					{Name: "app", Short: "app slug", Req: true, Value: "SLUG"},
					{Name: "occurrence-id", Short: "skipped occurrence UUID (repeat up to 20 times)", Req: true, Value: "UUID"},
				}},
				{Name: "replay", Short: "Replay eligible skipped occurrences with the current workflow", Notes: []string{"Normal quota applies."}, Examples: []string{"gregale workflow schedule replay --app billing --occurrence-id <uuid>"}, Flags: []cliFlag{
					{Name: "app", Short: "app slug", Req: true, Value: "SLUG"},
					{Name: "occurrence-id", Short: "skipped occurrence UUID (repeat up to 20 times)", Req: true, Value: "UUID"},
				}},
			}},
			{Name: "run", Short: "Trigger a new workflow run", Positionals: []string{"<workflow-name>"}, Examples: []string{"gregale workflow run nightly-report --input-file input.json --wait", "gregale workflow run nightly-report --input-file input.json", "gregale workflow run nightly-report --input-file -"}, Flags: []cliFlag{{Name: "wait", Short: "follow the accepted run to success without resubmitting", Bool: true}, {Name: "timeout", Short: "wait deadline after acceptance (default 5m; requires --wait)", Value: "DURATION"}, {Name: "poll-interval", Short: "wait read interval (default 2s; 1s to 1h; requires --wait)", Value: "DURATION"}, {Name: "app", Short: "app slug (defaults to linked project app)", Value: "slug"}, {Name: "input", Short: "JSON input payload (default {}; excludes --input-file)", Value: "JSON"}, {Name: "input-file", Short: "read one JSON value from a file, or - for stdin; maximum 1 MiB; excludes --input", Value: "PATH|-"}, {Name: "idempotency-key", Short: "stable key for retrying an uncertain run start", Value: "KEY"}, {Name: "environment", Short: "project environment whose live deployment runs it (default production)", Value: "ENV"}}},
			{Name: "wait", Short: "Wait for an exact or latest workflow run to succeed", Notes: []string{"Exits nonzero on failure or timeout."}, Positionals: []string{"<run_id|latest>"}, Examples: []string{"gregale workflow wait RUN_ID --timeout 5m", "gregale workflow wait latest --workflow-name billing --timeout 5m"}, Flags: []cliFlag{
				{Name: "app", Value: "SLUG", Short: "app for latest (defaults to linked project app)"},
				{Name: "workflow-name", Value: "NAME", Short: "exact workflow name for latest (inferred when the app's recent runs share one)"},
				{Name: "timeout", Short: "maximum wait (default 5m; positive)", Value: "DURATION"},
				{Name: "poll-interval", Short: "read interval (default 2s; 1s to 1h)", Value: "DURATION"},
			}},
			{Name: "status", Short: "Show details of a workflow run", Positionals: []string{"[<run_id|latest>]"}, Examples: []string{"gregale workflow status RUN_ID --check", "gregale workflow status latest --workflow-name nightly-report", "gregale workflow status --interactive", "gregale workflow status --app billing --interactive", "gregale workflow status <run_id>"}, Flags: []cliFlag{{Name: "check", Bool: true, Short: "exit 0 only for a succeeded, non-cancelled run (explicit read only)"}, {Name: "interactive", Bool: true, Short: "choose a run for inspection"}, {Name: "app", Value: "slug", Short: "app for latest or interactive selection (defaults to linked project app)"}, {Name: "workflow-name", Short: "exact workflow name for latest (inferred when the app's recent runs share one)", Value: "NAME"}}},
			{Name: "diagnose", Short: "Inspect queue reasons and preview recovery without changing the run", Positionals: []string{"<run_id|latest>"}, Examples: []string{"gregale workflow diagnose latest --workflow-name nightly-report", "gregale workflow diagnose <run_id>", "gregale --json workflows diagnose <run_id>"}, Flags: []cliFlag{{Name: "app", Short: "app slug for latest (defaults to linked project app)", Value: "SLUG"}, {Name: "workflow-name", Short: "exact workflow name for latest (inferred when the app's recent runs share one)", Value: "NAME"}}},
			{Name: "steps", Short: "List steps for an exact or latest workflow run", Positionals: []string{"<run_id|latest>"}, Examples: []string{"gregale workflow steps latest --workflow-name billing --failed-only", "gregale workflow steps latest --workflow-name nightly-report"}, Flags: []cliFlag{{Name: "failed-only", Bool: true, Short: "show only failed steps with inspection commands"}, {Name: "app", Short: "app slug for latest (defaults to linked project app)", Value: "SLUG"}, {Name: "workflow-name", Short: "exact workflow name for latest (inferred when the app's recent runs share one)", Value: "NAME"}}},
			{Name: "attempts", Short: "List a step's retry attempts and managed effect delivery", Positionals: []string{"<run_id|latest>", "<step_name>"}, Examples: []string{"gregale workflow attempts latest charge-card --workflow-name billing --failed-only", "gregale workflow attempts latest charge-card --workflow-name billing"}, Flags: []cliFlag{{Name: "failed-only", Bool: true, Short: "show only failed attempts"}, {Name: "app", Value: "SLUG", Short: "app for latest (defaults to linked project app)"}, {Name: "workflow-name", Value: "NAME", Short: "exact workflow name for latest (inferred when the app's recent runs share one)"}}},
			{Name: "retry", Short: "Retry one safely resumable failed HTTP step", Positionals: []string{"[<run_id>]", "[<step_name>]"}, Examples: []string{"gregale workflow retry --app billing --interactive", "gregale workflow retry <run_id> <step_name>", "gregale workflow retry RUN_ID STEP_NAME --wait"}, Flags: append(workflowInteractiveFlags(), cliFlag{Name: "wait", Short: "follow the retried run to success (explicit run and step only)", Bool: true}, cliFlag{Name: "timeout", Short: "wait deadline after retry acceptance (default 5m; requires --wait)", Value: "DURATION"}, cliFlag{Name: "poll-interval", Short: "wait read interval (default 2s; 1s to 1h; requires --wait)", Value: "DURATION"})},
			{Name: "resume", Short: "Resume eligible failed actions in a workflow run", Positionals: []string{"<run_id>"}, Examples: []string{"gregale workflow resume RUN_ID --expected-resume-count 1 --wait"}, Flags: []cliFlag{{Name: "wait", Short: "follow the resumed run to success without another resume request", Bool: true}, {Name: "timeout", Short: "wait deadline after resume acceptance (default 5m; requires --wait)", Value: "DURATION"}, {Name: "poll-interval", Short: "wait read interval (default 2s; 1s to 1h; requires --wait)", Value: "DURATION"}, {Name: "expected-resume-count", Short: "current resume_count shown by workflows status", Req: true, Value: "N"}, {Name: "idempotency-key", Short: "stable key for retrying the same resume request", Value: "KEY"}}},
			{Name: "resumes", Short: "List continuation history for an exact or latest workflow run", Positionals: []string{"<run_id|latest>"}, Examples: []string{"gregale workflow resumes latest --workflow-name billing"}, Flags: []cliFlag{{Name: "app", Value: "SLUG", Short: "app for latest (defaults to linked project app)"}, {Name: "workflow-name", Value: "NAME", Short: "exact workflow name for latest (inferred when the app's recent runs share one)"}}},
			{Name: "cancel", Short: "Cancel an active workflow run", Positionals: []string{"[<run_id>]"}, Examples: []string{"gregale workflow cancel --app billing --interactive", "gregale workflow cancel <run_id>"}, Flags: workflowInteractiveFlags()},
			{Name: "cancel-queued-preview", Short: "Preview selected runs that are still pending and have never started", Examples: []string{"gregale workflow cancel-queued-preview --app billing --run-id <uuid> --run-id <uuid>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Req: true, Value: "SLUG"},
				{Name: "workflow-name", Short: "require an exact workflow name", Value: "NAME"},
				{Name: "run-id", Short: "selected run UUID (repeat up to 20 times)", Req: true, Value: "UUID"},
			}},
			{Name: "cancel-queued", Short: "Cancel selected runs that remain pending and have never started", Examples: []string{"gregale workflow cancel-queued --app billing --run-id <uuid> --yes"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Req: true, Value: "SLUG"},
				{Name: "workflow-name", Short: "require an exact workflow name", Value: "NAME"},
				{Name: "run-id", Short: "selected run UUID (repeat up to 20 times)", Req: true, Value: "UUID"},
				{Name: "yes", Short: "confirm cancellation of eligible selected runs", Req: true, Bool: true},
			}},
			{Name: "events", Short: "Send external event to a workflow run", Positionals: []string{"<run_id>", "<event_name>"}, Examples: []string{"gregale workflow events RUN_ID approved --payload-file approval.json", "gregale workflow events RUN_ID approved --payload-file -"}, Flags: []cliFlag{{Name: "payload", Short: "JSON event payload (default {}; excludes --payload-file)", Value: "JSON"}, {Name: "payload-file", Short: "read one JSON value from a file, or - for stdin; request maximum 1 MiB; excludes --payload", Value: "PATH|-"}}},
		},
	},
	{
		Name:    "dashboard",
		DocSlug: "dashboard",
		Short:   "Open the account dashboard in your browser",
		Flags:   []cliFlag{{Name: "stateless", Short: "open the stateless-advisory landing page instead of the account page", Bool: true}},
	},
	{
		// Error-explanations cluster (spec §6.4 amendment 1):
		// customer preflight that scans the cwd for the 8 source-side
		// failure modes the cluster's runtime detectors catch
		// post-deploy. Auth not required (local source only).
		Name:      dispatchDoctor,
		DocSlug:   "doctor",
		Short:     "Check local source or an image for problems before deploying",
		HelpNotes: []string{"Checks local source or image metadata only; runtime checks are skipped, except that --boot runs the image (--image) or the Compose project in the directory with your local Docker."},
		Examples:  []string{"gregale doctor", "gregale doctor --strict", "gregale doctor --path packages/api", "gregale doctor --image ghcr.io/acme/api:1.2 --boot", "gregale doctor --boot"},
		Flags: []cliFlag{
			{Name: "path", Value: "DIR", Short: "source directory (default: current directory; a positional DIR also works)"},
			{Name: "image", Value: "REF", Short: "inspect the Linux/amd64 image without downloading layers"},
			{Name: "registry-user", Value: "USER", Short: "registry username; requires --registry-password-stdin"},
			{Name: "registry-password-stdin", Short: "read registry password/token from stdin; requires --image and --registry-user"},
			{Name: "docker-config", Value: "PATH", Short: "with --image, use the credentials `docker login` stored for the image's registry, from this config.json or its directory, including credential helpers"},
			{Name: "boot", Short: "with --image, also run the image with local Docker (linux/amd64, PORT set) and check it starts, answers GET / on 0.0.0.0:$PORT (gRPC health with --healthcheck-grpc; no listener for a worker or job) and stays up; in a Compose directory, boot every service that way with its datastores as throwaway containers; everything is removed"},
			{Name: "env-file", Value: "FILE", Short: "with --boot, pass KEY=VALUE lines from this file to the container, or to every Compose service over its Compose values (docker env-file format)"},
			{Name: "ram", Value: "MB", Short: "with --boot, the container's memory limit (default: --app's RAM, else your plan's default for a new app; no swap)"},
			{Name: "healthcheck-path", Value: "PATH", Short: "with --boot, probe this readiness path instead of / and require 2xx, as Gregale does"},
			{Name: "healthcheck-grpc", Short: "with --boot, probe standard gRPC health (grpc.health.v1) on $PORT over plaintext and require SERVING, as Gregale does"},
			{Name: "healthcheck-grpc-service", Value: "NAME", Short: "with --healthcheck-grpc, the service name to check (default: the whole server)"},
			{Name: "execution-mode", Value: "MODE", Short: "with --boot, the app's lifecycle mode (request|service|worker|job): a worker must keep running and a job exit 0, with no HTTP check"},
			{Name: "strict", Short: "exit 1 on warn (default: exit 0 on warn)"},
			{Name: "json", Short: "machine output (default: human prose)"},
		},
	},
	{
		Name:    "delayed-task",
		DocSlug: "delayed-task",
		Short:   "Schedule and inspect deferred invocations",
		Subcommands: []cliSub{
			{Name: "add", Short: "Schedule a deferred invocation", Positionals: []string{"<duration>"}, Flags: []cliFlag{
				{Name: "app", Value: "SLUG", Short: "app slug", Req: true},
				{Name: "scheduled-at", Value: "RFC3339", Short: "absolute dispatch time; exclusive with --delay"},
				{Name: "delay", Value: "DURATION", Short: "relative delay such as 30m; exclusive with --scheduled-at"},
				{Name: "payload", Value: "JSON|@FILE|-", Short: "JSON request payload"},
				{Name: "method", Value: "METHOD", Short: "HTTP method (default POST)"},
				{Name: "path", Value: "PATH", Short: "app path (default /)"},
				{Name: "work-policy", Value: "NAME", Short: "named app work policy"},
				{Name: "work-key", Value: "JSON", Short: "JSON scalar identifying related work"},
				{Name: "work-fairness-key", Value: "JSON", Short: "JSON scalar shared by related work keys"},
				{Name: "header", Value: "NAME:VALUE", Short: "request header (repeatable)"},
				{Name: "max-attempts", Value: "N", Short: "maximum delivery attempts"},
				{Name: "retry-base-seconds", Value: "N", Short: "base retry delay in seconds"},
				{Name: "retry-max-seconds", Value: "N", Short: "maximum retry delay in seconds"},
				{Name: "retry-jitter-seconds", Value: "N", Short: "retry jitter fraction (0..1)"},
				{Name: "retention", Value: "DURATION", Short: "terminal result retention"},
				{Name: "on-success-webhook", Value: "ID", Short: "success webhook subscription"},
				{Name: "on-failure-webhook", Value: "ID", Short: "failure webhook subscription"},
				{Name: "idempotency-key", Value: "KEY", Short: "stable create retry key"},
			}},
			{Name: "list", Short: "List delayed tasks for an app", Flags: []cliFlag{
				{Name: "app", Value: "SLUG", Short: "app slug", Req: true},
				{Name: "limit", Value: "N", Short: "page size (1-200)"},
				{Name: "before", Value: "ID", Short: "alias for --cursor"},
				{Name: "cursor", Value: "CURSOR", Short: "opaque continuation cursor"},
				{Name: "all", Short: "walk every page"},
			}},
			{Name: "get", Short: "Show one delayed task", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "app", Short: "require the task to belong to this app", Value: "SLUG"}}},
			{Name: "info", Short: "Alias for get", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "app", Short: "require the task to belong to this app", Value: "SLUG"}}},
			{Name: "cancel", Short: "Cancel a delayed task", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "app", Short: "require the task to belong to this app", Value: "SLUG"}}},
		},
	},
	{
		Name:    dispatchDeployments,
		DocSlug: "deployments",
		Short:   "List an app's deployments and manage named revision URLs",
		Examples: []string{
			"gregale release list my-api --limit 10",
			"gregale release list --app my-api --wide",
		},
		Subcommands: []cliSub{{
			Name:  "alias",
			Short: "Manage stable named URLs for immutable deployments",
			Subcommands: []cliSub{
				{Name: "list", Short: "List deployment aliases for an app", Flags: []cliFlag{
					{Name: "app", Short: "app slug; defaults to the linked project", Value: "SLUG"},
				}},
				{Name: "set", Short: "Point an alias at an exact deployment revision", Flags: []cliFlag{
					{Name: "app", Short: "app slug; defaults to the linked project", Value: "SLUG"},
					{Name: "name", Short: "lowercase DNS-label alias name", Req: true, Value: "NAME"},
					{Name: "deployment", Short: "deployment ID or app revision (vN)", Req: true, Value: "ID|vN"},
				}},
				{Name: "delete", Short: "Remove an alias without deleting its deployment", Flags: []cliFlag{
					{Name: "app", Short: "app slug; defaults to the linked project", Value: "SLUG"},
					{Name: "name", Short: "lowercase DNS-label alias name", Req: true, Value: "NAME"},
				}},
			},
		}},
		Flags: []cliFlag{
			{Name: "app", Short: "app slug (app-scoped deployment history)", Value: "slug"},
			{Name: "failed-only", Bool: true, Short: "show only failed deployments in fetched history"},
			{Name: "limit", Short: "page size (1-200)", Value: "N"},
			{Name: "before", Short: "alias for --cursor", Value: "CURSOR"},
			{Name: "cursor", Short: "opaque cursor from a prior page", Value: "CURSOR"},
			{Name: "all", Short: "walk every page"},
			{Name: "wide", Short: "include the revision (vN) and annotation columns (by / pr / tag / reason)"},
		},
	},
	{
		Name:    dispatchDeployment,
		DocSlug: "deployment",
		Short:   "Inspect one release, wait for its rollout, or advance a canary",
		CompletionPositions: []cliCompletionPosition{
			{Position: 1, Role: cliCompletionDeploymentID},
			{Path: []string{"advance"}, Position: 1, Role: cliCompletionDeploymentID},
			{Path: []string{"summary"}, Position: 1, Role: cliCompletionDeploymentID},
			{Path: []string{"timeline"}, Position: 1, Role: cliCompletionDeploymentID},
			{Path: []string{"event-check", "start"}, Position: 1, Role: cliCompletionDeploymentID},
			{Path: []string{"event-check", "status"}, Position: 1, Role: cliCompletionDeploymentID},
			{Path: []string{"event-recovery", "preview"}, Position: 1, Role: cliCompletionDeploymentID},
			{Path: []string{"event-recovery", "apply"}, Position: 1, Role: cliCompletionDeploymentID},
			{Path: []string{"event-recovery", "items"}, Position: 1, Role: cliCompletionDeploymentID},
			{Path: []string{"wait"}, Position: 1, Role: cliCompletionDeploymentID},
			{Path: []string{"set-min-instances"}, Position: 1, Role: cliCompletionDeploymentID},
		},
		Examples: []string{
			"gregale deployment v42 --app my-api",
			"gregale deployment v42 --app my-api --json",
			"gregale release summary v42 --app my-api",
			"gregale release wait v42 --app my-api",
			"gregale deployment latest --app my-api",
		},
		Subcommands: []cliSub{
			{Name: "verify", Short: "Verify an application response from an exact live deployment", Positionals: []string{"<deployment-uuid>"}, Notes: []string{"Available on every plan with deployment-write access. Sends an owner-authorized GET; public access is not verified."}, Examples: []string{"gregale release verify DEPLOYMENT_UUID --app my-api --path /", "gregale --non-interactive --json release verify DEPLOYMENT_UUID --app my-api"}, Flags: []cliFlag{{Name: "app", Value: "SLUG", Short: "app slug (defaults to the linked app)"}, {Name: "path", Value: "PATH", Short: "app-relative GET path (default /)"}, {Name: "expect-json", Value: "JSON", Short: "require the response body to match this JSON value"}, {Name: "project-id", Value: "UUID", Short: "project identity for a named environment (looked up when omitted)"}, {Name: "environment-id", Value: "UUID", Short: "environment identity for a named environment (looked up when omitted)"}}},
			{Name: "retry-hold", Positionals: []string{"<ID|vN>"}, Short: "Schedule an MCP promotion hold retry with all activation checks", Examples: []string{"gregale deployment retry-hold v42 --app my-api"}, Flags: []cliFlag{{Name: "app", Value: "SLUG", Short: "app slug, to resolve a vN revision"}}},
			{Name: "runtime", Positionals: []string{"<ID|vN>"}, Short: "Inspect runtime identity or preview a published runtime change", Examples: []string{"gregale release runtime v42 --app my-function", "gregale release runtime v42 --app my-function --target RELEASE_ID --json"}, Flags: []cliFlag{{Name: "app", Value: "SLUG", Short: "app slug for a vN revision"}, {Name: "target", Value: "RELEASE_ID", Short: "published runtime release to preview without applying"}}},
			{Name: "advance", Positionals: []string{"<ID|vN>"}, Short: "Advance a canary by one stage with route enforcement", Examples: []string{"gregale deployment advance DEPLOYMENT_UUID --expected-step 1", "gregale deployment advance v42 --app my-api --expected-step 1"}, Flags: []cliFlag{{Name: "expected-step", Value: "N", Short: "observed current canary step (see deployment summary)", Req: true}, {Name: "app", Value: "SLUG", Short: "app slug, to resolve a vN revision"}}},
			{Name: "diff", Short: "Show what changed since the previous release", Notes: []string{"Covers code, config keys, packages, runtime settings and the release command.", "With --rollback-impact, the positional release is expected to serve all traffic and the comparison baseline is the rollback target. The check is read-only."}, Examples: []string{"gregale release diff v42 --app my-api", "gregale release diff v42 --against v38 --app my-api --rollback-impact --json", "gregale release diff v42 --against v41 --app my-api --around-cutover --json"}, Positionals: []string{"<id|vN>"}, Flags: []cliFlag{
				{Name: "against", Value: "ID|vN", Short: "release to compare with (default: the release that served before it)"},
				{Name: "activation", Value: "ID|list", Short: "select a committed project activation by ID or list recorded activations"},
				{Name: "after", Value: "CURSOR", Short: "next-page cursor for --activation list"},
				{Name: "limit", Value: "N", Short: "page size for --activation list"},
				{Name: "app", Value: "SLUG", Short: "app slug, to resolve vN revisions"},
				{Name: "rollback-impact", Bool: true, Short: "preview rollback from the serving release to the comparison baseline"},
				{Name: "restore-impact", Bool: true, Short: "preview the managed database restore for the rollback pair"},
				{Name: "performance-impact", Bool: true, Short: "compare per-route p95 latency, request counts, and 5xx rates for the release pair"},
				{Name: "trace-breakdown", Value: "ROUTE", Short: "compare slow-request trace patterns for one exact route label"},
				{Name: "around-cutover", Bool: true, Short: "compare performance before and after the recorded handoff"},
				{Name: "rollout-stage", Value: "STEP|UUID|latest|list", Short: "list or compare recorded canary stages for the release pair"},
				{Name: "since", Value: "DURATION", Short: "window duration (default 1h, or 30m around cutover)"},
				{Name: "until", Value: "RFC3339", Short: "performance window end (defaults to now)"},
				{Name: "baseline-until", Value: "RFC3339", Short: "manual baseline window end with --around-cutover"},
				{Name: "target-until", Value: "RFC3339", Short: "manual target window end with --around-cutover"},
			}},
			{Name: "resolve", Short: "Record a database check after a release command was lost", Notes: []string{"Use it when a release command ended without an exit code: the next release command of the scope waits for this check."}, Examples: []string{"gregale release resolve v41 --app my-api --note \"migration 42 applied; schema matches\""}, Positionals: []string{"<id|vN>"}, Flags: []cliFlag{
				{Name: "note", Value: "TEXT", Short: "what you checked in the database", Req: true},
				{Name: "app", Value: "SLUG", Short: "app slug, to resolve vN revisions"},
			}},
			{Name: "timeline", Short: "Show a release's rollout, gates, approvals and history", Examples: []string{"gregale release timeline v42 --app my-api", "gregale release timeline v42 --app my-api --json"}, Positionals: []string{"<id|vN>"}, Flags: []cliFlag{
				{Name: "app", Value: "SLUG", Short: "app slug, to resolve vN revisions"},
				{Name: "routing-incident", Value: "ID", Short: "inspect delivery impact from this routing incident"},
				{Name: "preview-recovery", Bool: true, Short: "review confirmed misses from the restored routing incident"},
				{Name: "recovery-status", Bool: true, Short: "show approved items for the routing incident"},
				{Name: "retryable-only", Bool: true, Short: "show only routing failures with a retry path"},
				{Name: "after", Value: "CURSOR", Short: "continue the routing recovery preview or status with its next cursor"},
				{Name: "approve-recovery", Value: "SELECTION", Short: "approve the exact receipts in a routing recovery selection"},
				{Name: "recheck-receipt", Value: "EVENT_ID", Short: "recheck one receipt from the routing incident"},
				{Name: "watch-receipt", Value: "EVENT_ID", Short: "watch one unresolved receipt from the routing incident"},
				{Name: "source", Value: "SOURCE", Short: "source of the receipt to recheck or watch"},
				{Name: "expected-accepted-at", Value: "TIME", Short: "receipt acceptance timestamp, required when starting a watch"},
			}},
			{Name: "event-check", Short: "Verify declared event handler fixtures before promotion", Subcommands: []cliSub{
				{Name: "start", Short: "Start a contained event handler check", Positionals: []string{"<id|vN>"}, Flags: []cliFlag{{Name: "app", Value: "SLUG", Short: "app slug for a vN revision"}}},
				{Name: "status", Short: "Show fixture results for a release event handler check", Positionals: []string{"<id|vN>"}, Flags: []cliFlag{{Name: "app", Value: "SLUG", Short: "app slug for a vN revision"}}},
			}},
			{Name: "event-recovery", Short: "Recover missed deliveries or failed handlers after a rollback", Subcommands: []cliSub{
				{Name: "preview", Short: "Preview recoverable receipts for a rolled-back release", Positionals: []string{"<id|vN>"}, Flags: []cliFlag{
					{Name: "app", Value: "SLUG", Short: "app slug, to resolve a vN revision"},
					{Name: "subscription-id", Value: "UUID", Short: "restored subscription to check"},
					{Name: "executions", Bool: true, Short: "preview confirmed terminal handler failures"},
					{Name: "limit", Value: "N", Short: "receipts to examine per page (default 50, maximum 100)"},
					{Name: "after", Value: "CURSOR", Short: "continuation cursor from the preview"},
				}},
				{Name: "apply", Short: "Approve recovery for the deliveries in a preview selection", Positionals: []string{"<id|vN>"}, Flags: []cliFlag{
					{Name: "app", Value: "SLUG", Short: "app slug, to resolve a vN revision"},
					{Name: "selection", Value: "TOKEN", Short: "selection from the preview", Req: true},
					{Name: "yes", Bool: true, Short: "approve the selected recovery", Req: true},
					{Name: "executions", Bool: true, Short: "replay the selected confirmed terminal handler failures"},
					{Name: "idempotency-key", Value: "KEY", Short: "key for a separate approval of the same selection"},
				}},
				{Name: "items", Short: "Show individual outcomes for a release handler recovery job", Positionals: []string{"<id|vN>"}, Flags: []cliFlag{
					{Name: "app", Value: "SLUG", Short: "app slug, to resolve a vN revision"},
					{Name: "job", Value: "ID", Short: "handler recovery job ID", Req: true},
					{Name: "after", Value: "POSITION", Short: "return items after this position"},
					{Name: "limit", Value: "N", Short: "items per page (maximum 100)"},
				}},
			}},
			{Name: "summary", Short: "Show the release diff and rollback target", Examples: []string{"gregale release summary --app my-api --interactive", "gregale release summary v42 --app my-api", "gregale release summary v42 --app my-api --json"}, Positionals: []string{"[<id|vN>]"}, Flags: []cliFlag{
				{Name: "interactive", Short: "choose a release from app history and show its summary", Bool: true},
				{Name: "app", Short: "app slug (defaults to linked context or interactive picker)", Value: "SLUG"},
			}},
			{Name: subStatus, Short: "Show a release's Ready, Progressing and RolledOut conditions (preview)", Examples: []string{"gregale release status v42 --app my-api", "gregale release status latest --json"}, Positionals: []string{"<id|vN|latest>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug for vN or latest outside a linked project", Value: "SLUG"},
			}},
			{Name: "wait", Short: "Wait until a deployment is live (or safe rollout completes)", Examples: []string{"gregale release wait <id|vN> --app my-api", "gregale release wait 00000000000000000000000000000001", "gregale release wait 00000000000000000000000000000001 --rollout --progress"}, Positionals: []string{"<id|vN|latest>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug for vN or latest outside a linked project", Value: "SLUG"},
				{Name: "for", Short: "wait for a condition instead (Ready, Progressing, RolledOut; TYPE=True|False|Unknown); exits 0 holds, 1 terminal, 3 timeout, 4 not found (preview)", Value: "CONDITION"},
				{Name: "rollout", Short: "wait for safe rollout to reach 100% traffic"},
				{Name: "progress", Short: "print rollout transitions while waiting (human output only)"},
				{Name: "timeout", Short: "maximum wait (seconds, or a duration such as 10m)", Value: "SECONDS|DURATION"},
			}},
			{Name: "set-min-instances", Short: "Set the per-deployment cold-wake floor", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "min", Short: "minimum warm instances for this deployment", Req: true, Value: "N"}}},
		},
		Positionals: []string{"<id|vN|latest>"},
		Flags: []cliFlag{
			{Name: "app", Short: "app slug for vN or latest outside a linked project", Value: "SLUG"},
			{Name: "show-scan", Short: "include the per-deploy grype scan payload"},
			{Name: "show-secret-scan", Short: "include the per-deploy image-layer secret-scan payload"},
			{Name: "min", Short: "min_instances floor (>= 0)", Value: "N"},
		},
	},
	{
		Name:    dispatchDeploys,
		DocSlug: "deploys",
		Short:   "Follow one deployment's stages and logs, or cancel or retry it",
		CompletionPositions: []cliCompletionPosition{
			{Position: 1, Role: cliCompletionDeploymentID},
			{Path: []string{"show"}, Position: 1, Role: cliCompletionDeploymentID},
			{Path: []string{"status"}, Position: 1, Role: cliCompletionDeploymentID},
			{Path: []string{"cancel"}, Position: 1, Role: cliCompletionDeploymentID},
			{Path: []string{"reorder"}, Position: 1, Role: cliCompletionDeploymentID},
			{Path: []string{"clear"}, Position: 1, Role: cliCompletionDeploymentID},
			{Path: []string{"retry"}, Position: 1, Role: cliCompletionDeploymentID},
		},
		Examples: []string{
			"gregale release get 00000000000000000000000000000001",
			"gregale release stages v42 --app my-api --status",
		},
		Subcommands: []cliSub{
			// ADR-117 companion read surface and ADR-124 deployment
			// operations. Keep this list in lock-step with cmdDeploys.
			{Name: "show", Short: "Print the closed 6-stage post-stream summary", Examples: []string{"gregale release stages 00000000000000000000000000000001", "gregale release stages v42 --app my-api --status"}, Positionals: []string{"<id|vN>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug; only needed to resolve a vN revision outside a linked project", Value: "SLUG"},
				{Name: "status", Short: "include terminal status and timing"},
				{Name: "url", Short: "print only the deployment preview URL"},
			}},
			{Name: statusLiteral, Short: "Print stages, terminal status, and failure guidance", Examples: []string{"gregale release get 00000000000000000000000000000001", "gregale release get v42 --app my-api --json"}, Positionals: []string{"<id|vN>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug; only needed to resolve a vN revision outside a linked project", Value: "SLUG"},
			}},
			{Name: "logs", Short: "Print one deployment's build and deploy log", Examples: []string{"gregale release logs v42 --app my-api"}, Positionals: []string{"<id|vN>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug; only needed to resolve a vN revision outside a linked project", Value: "SLUG"},
				{Name: "limit", Short: "most recent log lines to print (1-5000)", Value: "N"},
			}},
			{Name: "cancel", Short: "Cancel one pending deployment", Positionals: []string{"<id>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to the linked project, or the deployment's own app)", Value: "slug"},
				{Name: "reason", Short: "cancel reason (default user)", Value: "REASON", ClosedSet: []string{"user", "auto_quota", "auto_health", "system"}},
			}},
			{Name: "reorder", Short: "Change one pending deployment's queue priority", Positionals: []string{"<id>"}},
			{Name: "clear", Short: "Hide one deployment from the list", Positionals: []string{"<id|vN>"}, Flags: []cliFlag{{Name: "app", Short: "app slug for revision resolution", Value: "SLUG"}, {Name: "dry-run", Short: "preview cleanup without changing resources", Bool: true}, {Name: "yes", Short: "confirm cleanup without prompting (alias: --force)", Bool: true}}},
			{Name: "clear-obsolete", Short: "Hide obsolete deployments older than a cutoff", Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "slug"}, {Name: "older-than", Short: "cutoff age (default 168h)", Value: "D"}, {Name: "dry-run", Short: "preview age/status candidates without changing resources"}, {Name: "yes", Short: "confirm cleanup without prompting (alias: --force)", Bool: true}}},
			// ADR-117 §Production-ready follow-on, C2 — per-stage
			// retry. The verb is `retry` (NOT a `--retry` flag on
			// show/status) because the action mutates state — a
			// subcommand is the CLI convention for write-side
			// verbs. The --from flag accepts a closed-6 stage name
			// (default = the failing stage on the row, fetched
			// via the existing GET /v1/deployments/{id}/stages
			// read surface).
			{Name: "retry", Short: "Retry a failed deployment from a specific stage", Notes: []string{
				"Choose the stage with --from.",
				"A retry is a new deployment. Stage outputs are not kept between deployments, so a source build restarts from the original source; the build cache makes unchanged layers fast.",
			}, Positionals: []string{"<id>"}, Flags: []cliFlag{
				{Name: "from", Short: "retry from this stage (defaults to the failing stage)", Value: "STAGE", ClosedSet: stageNamesForCLIValues()},
			}},
		},
		Positionals: []string{"<id|vN>"},
		Flags: []cliFlag{
			{Name: "app", Short: "app slug; only needed to resolve a vN revision outside a linked project", Value: "SLUG"},
		},
	},
	{
		Name:        "deploy",
		DocSlug:     "deploy",
		Short:       "Deploy an app, function, or project",
		CompactHelp: true,
		HelpNotes: []string{
			"Source defaults to committed HEAD when origin exists; otherwise local files. Use --source=worktree to include local changes.",
			resourceProfileHelpNote,
			// One line each: compact help stays within 30 lines, so the
			// project and rollout flags are named here, not listed.
			"Projects: --project, --only SLUGS; Compose keys/RAM: gregale guide compose-keys",
			"Traffic: --rollout MODE. Retry failed: gregale release attempt retry SESSION_ID",
		},
		Subcommands: []cliSub{deploymentCheckCommand(), {Name: "resolve-contract", Short: "Record checks and a verified roll-forward after failed cleanup", Positionals: []string{"ATTEMPT_ID"}, Flags: []cliFlag{{Name: "replacement-attempt", Short: "verified corrected deployment attempt", Value: "ID"}, {Name: "task-id", Short: "inspected original cleanup task", Value: "ID"}, {Name: "generation", Short: "inspected cleanup generation", Value: "N"}, {Name: "request-id", Short: "reuse after a lost recovery response", Value: "ID"}, {Name: "evidence-hash", Short: "SHA256 of private SQL/execution evidence", Value: "SHA256"}, {Name: "database-state-checked", Short: "attest database inspection/repair", Bool: true}, {Name: "execution-quiescent", Short: "attest original cleanup execution has stopped", Bool: true}}}, {Name: "contract", Short: "Run planned schema cleanup after retained versions and work drain", Positionals: []string{"ATTEMPT_ID"}, Flags: []cliFlag{{Name: "request-id", Short: "reuse this contract identity after an ambiguous response", Value: "ID"}, {Name: "generation", Short: "require this inspected checkpoint generation", Value: "N"}}}, {Name: "status", Short: "Inspect an atomic project attempt and available recovery actions", Positionals: []string{"ATTEMPT_ID"}}, {Name: "abort", Short: "Stop a progressive rollout and request guarded baseline restoration", Positionals: []string{"ATTEMPT_ID"}, Flags: []cliFlag{{Name: "request-id", Short: "reuse this control identity after an ambiguous response", Value: "ID"}, {Name: "generation", Short: "require this inspected checkpoint generation", Value: "N"}}}, {Name: "recover", Short: "Retry baseline health verification for a blocked progressive deploy", Positionals: []string{"ATTEMPT_ID"}, Flags: []cliFlag{{Name: "request-id", Short: "reuse this control identity after an ambiguous response", Value: "ID"}, {Name: "generation", Short: "require this inspected checkpoint generation", Value: "N"}}}, {Name: "retry", Short: "Rebuild confirmed failed workloads from a saved project deploy", Positionals: []string{"SESSION_ID"}, Examples: []string{"gregale release attempt retry SESSION_ID --path . --source=worktree --yes", "gregale release attempt retry SESSION_ID --tarball source.tar.gz --yes"}, Flags: []cliFlag{
			{Name: "tarball", Short: "source archive to rebuild", Value: "PATH"},
			{Name: "path", Short: "source directory to rebuild (default: current directory)", Value: "DIR"},
			{Name: "source", Short: "local source policy (default: auto)", Value: "auto|head|worktree", ClosedSet: []string{"auto", "head", "worktree"}},
			{Name: "worktree", Short: "include working tree changes (alias for --source=worktree)", Bool: true},
			{Name: "yes", Short: "confirm the retry plan", Bool: true},
			{Name: "no-wait", Short: "return after acceptance", Bool: true},
			{Name: "timeout", Short: "maximum wait seconds (default 1200)", Value: "SECONDS"},
		}}, {Name: "resume", Short: "Reconnect to a saved app or project deploy and finish pending checks", Positionals: []string{"[SESSION_ID]"}, Examples: []string{"gregale release resume --app my-api", "gregale release resume SESSION_ID --json"}, Flags: []cliFlag{
			{Name: "app", Short: "select the most recent saved deploy for this app", Value: "SLUG"},
			{Name: "timeout", Short: "maximum wait seconds (default 1200)", Value: "SECONDS"},
		}}},
		Examples: []string{"gregale deploy --preview", "gregale deploy --source=head --name my-api", "gregale deploy --path packages/api --source=worktree"},
		Flags: []cliFlag{
			{Name: "atomic", Group: "Projects", Short: "publish an existing HTTP project only after all zero-traffic candidates are ready; requires --project", Bool: true},
			{Name: "add-services", Group: "Projects", Short: "reserve new HTTP services and publish them with the atomic project release", Bool: true},
			{Name: "verify", Group: "Projects", Short: "verify critical probe routes after atomic cutover and automatically restore the previous project on regression; requires --atomic", Bool: true},
			{Name: "workers", Group: "Projects", Short: "include one push-queue worker in a verified atomic project release", Bool: true},
			{Name: "stabilize", Group: "Projects", Short: "monitor health for ten minutes after progressive rollout succeeds", Bool: true},
			{Name: "progressive", Group: "Projects", Short: "route project traffic at 5%, 25%, then 100%; requires paired configuration and verification", Bool: true},
			{Name: "worker-health", Group: "Projects", Short: "require real worker job health; requires --workers", Bool: true},
			{Name: "migrate", Group: "Projects", Short: "run one backward-compatible migration before verified atomic cutover", Bool: true},
			{Name: "release-secrets-file", Group: "Projects", Short: "rotate complete production secret snapshots with atomic verified HTTP source", Value: "PATH"},
			{Name: "release-secrets-request-id", Group: "Projects", Short: "replay the printed encrypted staging request", Value: "ID"},
			{Name: "config-file", Group: "Projects", Short: "activate non-secret workload variables with an atomic verified release", Value: "PATH"},
			{Name: "image", Group: "Source and build", Short: "deploy a digest-pinned container image", Value: "REF"},
			{Name: "docker-config", Group: "Source and build", Short: "with --image, save the credential `docker login` stored for the image's registry (config.json or its directory, credential helpers included) to the app before deploying; in a Compose project, save the credentials for its image: services' registries to the project", Value: "PATH"},
			{Name: "local-image", Group: "Source and build", Short: "deploy a linux/amd64 image from this machine's Docker without a registry (uploads `docker save` output)", Value: "NAME"},
			{Name: "boot", Group: "Source and build", Short: "with --local-image, first run the image with local Docker (as `doctor --boot` does) and stop before saving or uploading it if it crashes, listens on the wrong address, runs out of memory or fails --healthcheck-path, --healthcheck-grpc or its HEALTHCHECK; with --local-images, boot the whole Compose project that way first"},
			{Name: "boot-env-file", Group: "Source and build", Short: "with --boot, KEY=VALUE lines for the local boot only (docker env-file format); nothing in it is uploaded", Value: "FILE"},
			{Name: "image-archive", Group: "Source and build", Short: "deploy a linux/amd64 image from a `docker save` archive without a registry", Value: "PATH"},
			{Name: "local-images", Group: "Source and build", Short: "deploy a Compose project from local Docker: build its build: services with `docker compose build` and upload them, with image: tags that exist only on this machine, instead of building in Gregale or pulling from a registry"},
			{Name: "tarball", Group: "Source and build", Short: "deploy from a source tarball", Value: "PATH"},
			{Name: "path", Group: "Source and build", Common: true, Short: "source directory (default: current directory)", Value: "DIR"},
			{Name: "source", Group: "Source and build", Common: true, Short: "local source policy (default: auto)", Value: "auto|head|worktree", ClosedSet: []string{"auto", "head", "worktree"}},
			{Name: "worktree", Group: "Source and build", Short: "deploy the selected source directory from the working tree, including local changes"},
			{Name: "anonymous", Group: "Source and build", Short: "deploy without an account when not logged in; prints a link a person opens to claim the app", Bool: true},
			{Name: "repo", Group: "GitHub", Short: "deploy a GitHub repository (requires --ref)", Value: "OWNER/NAME"},
			{Name: "repository", Group: "GitHub", Short: "bind a project to GitHub (requires --install-id)", Value: "OWNER/NAME"},
			{Name: "install-id", Group: "GitHub", Short: "GitHub installation ID (requires --repository)", Value: "N"},
			{Name: "production-branch", Group: "GitHub", Short: "production branch for a project binding (default: main)", Value: "BRANCH"},
			// Issue #739 / ADR-092: --ref pairs with --repo to
			// drive the headless source-ref deploy (CI-friendly,
			// no install-token env). Required when --repo is set.
			{Name: "ref", Group: "GitHub", Short: "branch, tag, or 40-character SHA (required with --repo)", Value: "REF"},
			{Name: "source-branch", Group: "GitHub", Short: "reject promotion if the branch for a pinned --ref moves", Value: "BRANCH"},
			// Issue #270: --github emits a copy-paste Actions workflow
			// snippet; --pin-action can resolve the public Action tag.
			// The snippet uses --name / cwd as the app slug.
			{Name: "github", Group: "GitHub", Short: "emit a GitHub Actions workflow snippet for the Gregale deploy action"},
			{Name: "pinned-sha", Group: "GitHub", Short: "with --github only, pin the generated Action to this full 40-character commit SHA", Value: "SHA"},
			{Name: "pin-action", Group: "GitHub", Short: "with --github only, resolve the current v0 Action tag to its commit SHA"},
			{Name: "template", Group: "Source and build", Short: "scaffold from a built-in template", Value: "NAME", ClosedSet: templateNames13},
			{Name: "dockerfile", Group: "Source and build", Short: "build with the supplied Dockerfile inside --tarball"},
			{Name: "issue-source-maps", Group: "Source and build", Short: "publish a portable manifest from the selected source; requires zero production traffic", Value: "PATH"},
			{Name: "issue-source-map-directory", Group: "Source and build", Short: "deployed bundle directory corresponding to the manifest directory", Value: "PATH"},
			{Name: "runtime", Group: "Source and build", Short: "function runtime", Value: "RUNTIME", ClosedSet: []string{"node22", "python312", "go124", "go124-alpine", "node24", "python313", "binary"}},
			{Name: "handler", Group: "Source and build", Short: "function handler", Value: "HANDLER"},
			{Name: "name", Group: "App and resources", Common: true, Short: "app slug (default: source directory name)", Value: "SLUG"},
			{Name: "size", Group: "App and resources", Short: "RAM/CPU size for one app; excludes --repo and project deploys", Value: "SIZE", ClosedSet: []string{"micro", "small", "medium", "large", "xlarge"}},
			{Name: "profile", Group: "App and resources", Short: "deprecated: use --size", Value: "SIZE"},
			{Name: "vcpu", Group: "App and resources", Short: "assert the guest vCPU count, one per GB of RAM (omit to use the size's)", Value: "N"},
			{Name: "execution-mode", Group: "App and resources", Short: "app lifecycle mode", Value: "MODE", ClosedSet: []string{"request", "service", "worker", "job"}},
			{Name: "restart-policy", Group: "App and resources", Short: "app restart policy", Value: "POLICY", ClosedSet: []string{"no", "on-failure", "always", "unless-stopped"}},
			{Name: "startup-deadline-s", Group: "App and resources", Short: "maximum startup seconds (0 uses plan default)", Value: "SECONDS"},
			{Name: "max-retries", Group: "App and resources", Short: "maximum restart attempts (0 uses plan default)", Value: "N"},
			{Name: "function", Group: "Source and build", Short: "deploy as a function; skip shape auto-detection"},
			{Name: "app", Group: "Source and build", Short: "deploy as an app; skip shape auto-detection"},
			{Name: "only", Group: "Projects", Short: "workloads to apply; retain unselected project workloads (comma-separated)", Value: "SLUGS"},
			{Name: "project", Group: "Projects", Short: "deploy all detected workloads as one project (slug defaults from --name or source)"},
			{Name: "environment", Group: "Projects", Short: "deploy to a registered project environment (defaults to linked context)", Value: "SLUG"},
			// Issue #977 / ADR-116: deployment annotations surface.
			// --reason is free text (≤280 chars); --tag is closed-set
			// (see DeploymentAnnotationTags in cmd_deploy_annotations.go);
			// --deployed-by auto-resolves to `git config user.name`
			// when unset and cwd is in a git repo; --pr-number
			// threads the GitHub PR number through the JSON
			// CreateDeploymentRequest path (the source-ref path
			// threads it via the githubd bridge). The manifest is
			// the source of truth for --tag's vocabulary (goconst
			// package-wide; reusing the slice keeps completion + docs
			// in lockstep).
			//
			// Review fix CRIT-3 (issue #977 / ADR-116): --pr-number
			// was added in the cli-flag threading commit but not
			// registered here, so generated help/docs and the
			// cli_meta-driven validation surfaces missed it. The
			// Action path defaults to ${{ github.event.pull_request.number }}
			// but operators running the CLI directly with a known
			// PR number need an discoverable way to stamp it.
			{Name: "reason", Group: "Annotations", Short: "free-text deploy reason (≤280 chars)", Value: "text"},
			{Name: "tag", Group: "Annotations", Short: "deployment annotation tag", Value: "TAG", ClosedSet: DeploymentAnnotationTags},
			{Name: "deployed-by", Group: "Annotations", Short: "operator label (auto-resolved from git config user.name)", Value: "NAME"},
			{Name: "pr-number", Group: "Annotations", Short: "GitHub PR number (positive int; 0 = absent). CI paths stamp via the GitHub Action.", Value: "N"},
			// ADR-124 follow-up #1: --exclude + --show-affected
			// were added to cmdDeployTarball in PR-#1065 but the
			// cli_meta manifest (this file's source of truth for
			// `gregale man <cmd>` + `gregale completion <shell>`)
			// missed them; operators running `gregale deploy --help`
			// had no discoverable way to learn the affected-workloads
			// preview flags. The Short text mirrors the wire-
			// contract headline (slug, mutex with --only) without
			// re-litigating the ADR-124 partition semantic — that's
			// public docs site territory.
			{Name: "exclude", Group: "Projects", Short: "omit workloads (comma-separated slugs; cannot combine with --only)", Value: "SLUGS"},
			{Name: "show-affected", Group: "Projects", Short: "show workloads that deploy, stay unchanged, or are removed"},
			// ADR-124 follow-up #3 (PR-B commit 5): write-side
			// complement to --exclude. Records excluded slugs into
			// deployment_scope_exclusions on a successful apply so
			// subsequent deploys honor the persisted set automatically.
			{Name: "persist-exclude", Group: "Projects", Short: "save --exclude slugs for future project deploys"},
			{Name: "project-slug", Group: "Projects", Short: "kebab slug for the project (one-key provision)", Value: "SLUG"},
			{Name: "prefix", Group: "Projects", Short: "name new project apps <prefix><service> (overrides x-gregale-slug-prefix)", Value: "PREFIX"},
			{Name: "rollout", Group: "Rollout and health", Short: "how this release reaches traffic: safe (adaptive canary with rollback; waits for 100%), fast (5% -> 50% -> 100%) or immediate; default: the app release policy", Value: "MODE", ClosedSet: []string{"safe", "fast", "immediate"}},
			{Name: "override-freeze", Group: "Rollout and health", Short: "release to production during a deploy freeze; the reason is audited", Value: "REASON"},
			{Name: "at", Group: "Rollout and health", Short: "build now and start the production rollout at this time: +2h, 02:00, \"2026-10-22 02:00\" (local) or RFC 3339; freezes are checked then", Value: "WHEN"},
			{Name: "release-notify", Group: "Rollout and health", Short: "Slack or email channels told when a scheduled release starts or cannot start (with --at)", Value: "CHANNEL,..."},
			{Name: "canary-preset", Group: "Rollout and health", Short: "deprecated: use --rollout. Canary ladder preset", Value: "PRESET", ClosedSet: []string{"none", "slow", "balanced", "aggressive", "1-10-50-100", "adaptive", "custom"}},
			{Name: "canary-stages", Group: "Rollout and health", Short: "deprecated: use --rollout; custom percent@duration canary stages (requires --canary-preset custom)", Value: "STAGES"},
			{Name: "safe", Group: "Rollout and health", Short: "deprecated: use --rollout safe"},
			{Name: "require-authn", Group: "Access and secrets", Short: "require bearer auth on every request"},
			{Name: "no-require-authn", Group: "Access and secrets", Short: "drop the token requirement"},
			{Name: "platform-tenant-required", Group: "Access and secrets", Short: "require verified customer identity on selected apps (Hobby and above)"},
			{Name: "no-platform-tenant-required", Group: "Access and secrets", Short: "allow selected apps to receive traffic without customer identity"},
			{Name: "app-protocol", Group: "Rollout and health", Short: "wire protocol selector", Value: "PROTOCOL", ClosedSet: []string{"http1", "http2", "grpc"}},
			{Name: "traffic-percent", Group: "Rollout and health", Short: "deployment traffic split weight (0-100)", Value: "PERCENT"},
			{Name: "no-traffic", Group: "Rollout and health", Short: "stage with 0% production traffic and print the preview URL"},
			{Name: "rollback-on-5xx", Group: "Rollout and health", Short: "roll back after repeated first-wake 5xx responses"},
			{Name: "queue-canary-binding", Group: "Rollout and health", Short: "declare safe queue canary support for this deployment", Value: "NAME", Repeatable: true},
			{Name: "healthcheck-path", Group: "Rollout and health", Short: "startup HTTP readiness path", Value: "PATH"},
			{Name: "readiness-path", Group: "Rollout and health", Short: "steady-state readiness HTTP path; failing instances leave routing", Value: "PATH"},
			{Name: "healthcheck-grpc", Group: "Rollout and health", Short: "use standard gRPC health for startup readiness"},
			{Name: "healthcheck-grpc-service", Group: "Rollout and health", Short: "service name (requires --healthcheck-grpc; default: overall server)", Value: "SERVICE"},
			{Name: "disable-startup-cpu-boost", Group: "Rollout and health", Short: "disable temporary CPU boost during VM startup"},
			{Name: "mcp-task-migration-override", Group: "Rollout and health", Short: "allow this deployment to replace incompatible MCP task workers once"},
			{Name: "no-triggers", Group: "Projects", Short: "skip gregale.yaml trigger and async-route changes"},
			{Name: "wait", Group: "Confirmation and waiting", Short: "wait for readiness; projects also wait for rollout and configuration (default)"},
			{Name: "no-wait", Group: "Confirmation and waiting", Short: "return after deployment is queued"},
			{Name: "create-only", Group: "Confirmation and waiting", Short: "create or reserve the app without uploading a deployment"},
			{Name: "timeout", Group: "Confirmation and waiting", Short: "readiness wait limit; seconds or duration, e.g. 10m (default: 1200s; maximum: 24h)", Value: "DURATION"},
			{Name: "idempotency-key", Group: "Confirmation and waiting", Short: "stable logical retry key for this deployment", Value: "KEY"},
			{Name: "resume-upload-id", Group: "Confirmation and waiting", Short: "require this existing resumable upload on retry", Value: "ID"},
			{Name: "secrets-file", Group: "Access and secrets", Short: "seal KEY=VALUE pairs before the first deployment", Value: "PATH"},
			{Name: "secret-scan", Group: "Access and secrets", Short: "scan .env files before packing (default: on)", Value: "on|off", ClosedSet: []string{"on", "off"}},
			{Name: "diff", Group: "Preview and checks", Short: "alias of --dry-run"},
			{Name: "preview", Group: "Preview and checks", Common: true, Short: "print the local deploy plan (framework, port, resources); deploys nothing, no login, not a preview environment"},
			{Name: "plan", Group: "Preview and checks", Short: "alias of --preview"},
			{Name: "dry-run", Group: "Preview and checks", Common: true, Short: "check against remote state without deploying"},
			{Name: "event-fixtures", Group: "Preview and checks", Short: "compare active and proposed event routing for a single-app source dry run", Value: "PATH"},
			{Name: "event-history-from", Group: "Preview and checks", Short: "inclusive acceptance timestamp for retained-event routing impact", Value: "RFC3339"},
			{Name: "event-history-until", Group: "Preview and checks", Short: "exclusive acceptance timestamp for retained-event routing impact", Value: "RFC3339"},
			{Name: "event-history-limit", Group: "Preview and checks", Short: "bound the retained-event scan (default 50, maximum 100)", Value: "N"},
			{Name: "max-event-loss", Group: "Preview and checks", Short: "require a nonempty, untruncated history scan with at most N lost events, including with --lenient", Value: "N"},
			{Name: "postgres-capacity", Group: "Preview and checks", Bool: true, Short: "check PostgreSQL rollout overlap in an authenticated single-app dry run"},
			{Name: "postgres-pool-max", Group: "Preview and checks", Value: "N", Short: "pool size per replica per database (1–1000); enables --postgres-capacity"},
			{Name: "explain-files", Group: "Preview and checks", Bool: true, Short: "with --dry-run, inspect local payload files and exclusion rules without login or remote calls"},
			{Name: "yes", Group: "Confirmation and waiting", Common: true, Short: "skip the apply confirmation prompt"},
			{Name: "strict", Group: "Preview and checks", Short: "fail on schema/quota/env breaks (default with --dry-run, --diff, or --server-diff)"},
			{Name: "lenient", Group: "Preview and checks", Short: "allow diff breaks; requires --dry-run, --diff, or --server-diff; excludes --strict"},
			{Name: "server-diff", Group: "Preview and checks", Short: "preview changes using the server diff engine"},
			{Name: "doctor-strict", Group: "Preview and checks", Short: "run doctor before deploy and abort on errors"},
			{Name: "no-doctor", Group: "Preview and checks", Short: "skip the automatic local doctor preflight"},
		},
	},
	{
		Name:      "deploy-tokens",
		DocSlug:   "deploys",
		Short:     "Manage per-app deploy tokens for CI",
		HelpNotes: []string{"When MFA is enabled, browser token creation or rotation needs verification from the last 5 minutes. CLI bearer credentials retain their configured scopes."},
		Subcommands: []cliSub{
			{Name: subList, Short: "List an app's deploy tokens", Flags: []cliFlag{{Name: "app", Short: "app the tokens deploy", Value: "SLUG", Req: true}}},
			{Name: subAdd, Short: "Mint a deploy token (shown once)", Examples: []string{"gregale app deploy-token create --app my-api --label github-actions"}, Flags: []cliFlag{
				{Name: "agent", Short: "mint an app-bound headless MCP credential", Bool: true},
				{Name: "scopes", Short: "comma-separated app-agent scopes (requires --agent)", Value: "SCOPES"},
				{Name: "app", Short: "app the token deploys", Value: "SLUG", Req: true},
				{Name: "label", Short: "label shown in the list, for example the CI system", Value: "LABEL"},
				{Name: "expires-at", Short: "expiry as an RFC3339 time (default 90 days)", Value: "RFC3339"},
			}},
			{Name: subRotate, Short: "Replace a deploy token; the old one stops working", Positionals: []string{"<token-id>"}, Flags: []cliFlag{
				{Name: "app", Short: "app the token deploys", Value: "SLUG", Req: true},
				{Name: "label", Short: "label for the replacement (default: the old label)", Value: "LABEL"},
				{Name: "expires-at", Short: "expiry as an RFC3339 time (default 90 days)", Value: "RFC3339"},
			}},
			{Name: subRm, Short: "Revoke a deploy token", Positionals: []string{"<token-id>"}, Flags: []cliFlag{{Name: "app", Short: "app the token deploys", Value: "SLUG", Req: true}}},
		},
	},
	{
		Name:    "domains",
		DocSlug: "domains",
		Short:   "Manage custom domains",
		Subcommands: []cliSub{
			{Name: "plan", Short: "Review declared domain bindings without changing them", Flags: []cliFlag{
				{Name: "file", Short: "domain manifest YAML or JSON", Value: "PATH", Req: true},
				{Name: "out", Short: "save a new reviewed JSON plan", Value: "PATH"},
			}},
			{Name: "apply", Short: "Atomically apply a reviewed domain plan", Flags: []cliFlag{
				{Name: "plan", Short: "reviewed plan JSON", Value: "PATH", Req: true},
				{Name: "confirm", Short: "confirm every reviewed binding change"},
				{Name: "rollback-out", Short: "save previous bindings as a new manifest", Value: "PATH"},
			}},
			{Name: "move", Short: "Move a verified domain to a serving app or environment", Positionals: []string{"<domain>"}, Notes: []string{"Keeps TXT proof, certificate state and wildcard issuance budgets. Use --dry-run to review or --confirm to commit."}, Flags: []cliFlag{
				{Name: "app", Short: "destination app slug", Value: "SLUG", Req: true},
				{Name: "environment", Short: "destination environment; omitted selects default routing", Value: "ENV"},
				{Name: "dry-run", Short: "review without applying"},
				{Name: "confirm", Short: "confirm the move"},
				{Name: "rollback-out", Short: "save previous binding as a new manifest", Value: "PATH"},
			}},
			{Name: "setup", Short: "Guide DNS setup and wait for verification and TLS", Notes: []string{"Offers a default-domain change at the end."}, Positionals: []string{"<domain>"}, Examples: []string{"gregale domain setup api.example.com --app my-api"}, Flags: []cliFlag{
				{Name: "app", Short: "app to attach to", Value: "SLUG", Req: true},
				{Name: "environment", Short: "project environment to route to", Value: "SLUG"},
				{Name: "timeout", Short: "verification wait deadline (default 10m, maximum 1h)", Value: "DURATION"},
				{Name: "poll-interval", Short: "verification interval (5s..1m, default 10s)", Value: "DURATION"},
			}},
			{Name: subList, Short: "List custom domain bindings", Flags: []cliFlag{{Name: "app", Short: "only this app's domains", Value: "SLUG"}, {Name: "selector", ShortName: "l", Short: "only domains of apps whose labels match (preview)", Value: "SELECTOR"}}},
			{Name: subAdd, Short: "Bind a custom domain to an app or project environment", Positionals: []string{"[<domain>]"}, Flags: []cliFlag{
				{Name: "domain", Short: "domain to attach (or the first argument)", Value: "DOMAIN"},
				{Name: "app", Short: "app slug to attach to", Req: true, Value: "SLUG"},
				{Name: "environment", Short: "project environment to route this domain to", Value: "SLUG"},
			}},
			{Name: subRm, Aliases: []string{"remove"}, Short: "Remove a custom domain binding", Positionals: []string{"<domain>"}, Flags: []cliFlag{
				{Name: "yes", Bool: true, Short: "confirm removal without prompting"},
				{Name: "app", Short: "refuse unless the domain is bound to this app", Value: "SLUG"},
			}},
			{Name: subDomainsSetDefault, Short: "Set a verified domain as the app default", Positionals: []string{"<domain>"}},
			{Name: subDomainsVerify, Short: "Check DNS and certificate verification status", Notes: []string{"Exits nonzero while pending.", "Checks ownership and routing immediately; --wait waits for HTTPS readiness."}, Positionals: []string{"<domain>"}, Flags: []cliFlag{
				{Name: "wait", Short: "wait for verified ownership, correct routing, and HTTPS"},
				{Name: "timeout", Short: "maximum wait (default 10m, maximum 1h)", Value: "DURATION"},
				{Name: "poll-interval", Short: "check interval (5s..1m, default 5s)", Value: "DURATION"},
			}},
			{Name: subDomainsShow, Short: "Show a domain's cert details", Positionals: []string{"<domain>"}},
			{Name: subDomainsStatus, Short: "Show TLS status for all domains, or one domain's conditions", Notes: []string{"With a domain, prints its Ready, Verified and CertificateReady conditions (preview)."}, Positionals: []string{"[<domain>]"}, Examples: []string{"gregale domain status", "gregale domain status shop.example.com"}},
			{Name: subWait, Short: "Wait until a condition holds (preview)", Positionals: []string{"<domain>"}, Notes: []string{"Exits 0 when the condition holds, 1 when it is terminal and does not, 3 on timeout, 4 when not found."}, Examples: []string{"gregale domain wait shop.example.com"}, Flags: []cliFlag{
				{Name: "for", Short: "Ready, Verified or CertificateReady; TYPE or TYPE=True|False|Unknown (default Ready)", Value: "CONDITION"},
				{Name: "timeout", Short: "maximum wait (default 2m)", Value: "DURATION"},
				{Name: "poll-interval", Short: "poll interval (default 2s; 1s to 1h)", Value: "DURATION"},
			}},
			{Name: subDomainsDoctor, Short: "Run a 5-check domain readiness report", Notes: []string{"Exits nonzero when unhealthy, including in JSON mode."}, Positionals: []string{"<domain>"}},
			{Name: subDomainsHost, Short: "Choose which names below a wildcard domain get certificates", Notes: []string{"With an allowlist, the edge refuses certificates for every other name, so random names cannot use up the wildcard's issuance budget. Routing is unchanged."}, Subcommands: []cliSub{
				{Name: "set", Short: "Allow only these names (replaces the list)", Positionals: []string{"<*.domain>", "<name>..."}, Examples: []string{"gregale domain host set '*.example.com' app api eu.shop"}},
				{Name: subGet, Short: "Show the allowlist", Positionals: []string{"<*.domain>"}},
				{Name: "clear", Short: "Remove the allowlist so every name may get a certificate", Positionals: []string{"<*.domain>"}},
			}},
		},
	},
	{
		Name:     "dev",
		DocSlug:  "dev",
		Short:    "Run locally or sync changes to a developer environment",
		Examples: []string{"gregale dev --once", "gregale dev --path ./api --once", "gregale dev --all", "gregale dev --local"},
		HelpNotes: []string{
			"--local runs HTTP apps on this machine at http://localhost:<port>, using their development or start command and restarting on source edits. --watch-command overrides the app command. Functions use the production adapters and runner at http://<function>.localhost:<port>. Nothing is uploaded.",
			"In a Compose project with a Dockerfile or image service, --local runs every service with local Docker as Gregale wires it: containers on one network, source services as local processes, datastores from the developer session (Postgres) or as local containers whose data is kept (--offline runs them all locally, --reset wipes their data). Saving a build service's source rebuilds and restarts that container.",
			"Remote development automatically selects hot reload for supported Node.js and Python apps. Explicit flags override dev.watch, and dev.watch overrides detection. Use --watch=false for production-shaped builds. Automatic selection falls back when the environment cannot support watch mode; explicit watch requests report the error.",
		},
		Flags: []cliFlag{
			{Name: "path", Short: "source directory", Value: "DIR"},
			{Name: "local", Short: "run HTTP apps or functions on this machine"},
			{Name: "port", Short: "local port for --local (default 8787)", Value: "N"},
			{Name: "no-reload", Short: "with --local, do not restart on source or env-file edits"},
			{Name: "watch", Short: "remote hot reload (automatic for supported apps; false uses production builds)", Bool: true},
			{Name: "watch-command", Short: "development server command (with --local: HTTP app command)", Value: "CMD"},
			{Name: "no-remote", Short: "with --local, do not connect to the developer session's database and buckets"},
			{Name: "offline", Short: "with --local, run Postgres and buckets in Docker instead (with --postgres, --bucket; in a Compose project, its datastores)"},
			{Name: "reset", Short: "with --local --offline (or --local in a Compose project), wipe the local datastore data first"},
			{Name: "all", Short: "run one developer loop per deployable workspace app"},
			{Name: "name", Short: "developer-session project name", Value: "PROJECT"},
			{Name: "env-file", Short: "KEY=VALUE file (default: dev.env_file; local process settings or remote developer secrets)", Value: "PATH"},
			{Name: "service-override-file", Short: "sync validated service URLs as developer secrets", Value: "PATH"},
			{Name: "once", Short: "deploy once and exit"},
			{Name: "stop", Short: "tear down the developer environment (asks before deleting its database and buckets)"},
			{Name: "app", Short: "with --stop, the dev-* app to stop, as shown by gregale dev list", Value: "SLUG"},
			{Name: "yes", Short: "with --stop, do not ask before deleting the database and buckets"},
			{Name: "proxy-port", Short: "local browser address for an authenticated environment (default 8788)", Value: "N"},
			{Name: "no-proxy", Short: "do not serve the authenticated environment on localhost"},
			{Name: "no-logs", Short: "do not attach the live runtime log stream"},
			{Name: "open", Short: "open the developer environment URL after the first live sync"},
			{Name: "bucket", Short: "provision a private workspace bucket; repeatable", Value: "NAME"},
			{Name: "postgres", Short: "provision an isolated PostgreSQL database and inject DATABASE_URL"},
			{Name: "postgres-region", Short: "choose managed database placement", Value: "REGION"},
			{Name: "postgres-seed", Short: "shell command run once in the developer app after its database is ready", Value: "CMD"},
			{Name: "reseed", Short: "run the seed again even if this database was already seeded"},
			{Name: "debug", Short: "start the Node.js inspector and expose it on a local port"},
			{Name: "debug-port", Short: "local port for --debug (default 9229)", Value: "PORT"},
			{Name: "ttl", Short: "environment lease after the latest sync (default 24h; plan maximum applies)", Value: "DURATION"},
		},
		Subcommands: []cliSub{
			{Name: "status", Short: "show developer-environment quota usage"},
			{Name: "list", Short: "list the account's developer environments, wherever they were started"},
			{Name: "bridge", Short: "run an HTTP service locally in a remote development environment", Flags: []cliFlag{
				{Name: "environment", Short: "named development environment", Value: "ENV"},
				{Name: "local-port", Short: "local HTTP service port", Value: "PORT"},
				{Name: "dependencies", Short: "comma-separated remote dependency apps", Value: "APPS"},
				{Name: "entrypoint", Short: "remote frontend for the session URL", Value: "APP"},
				{Name: "inspect", Short: "inspect recent requests in a local browser"},
				{Name: "replay-webhook", Short: "copy one provider-verified webhook receipt locally", Value: "INVOCATION"},
				{Name: "ready-path", Short: "check a local HTTP readiness path before attaching", Value: "PATH"},
				{Name: "bind-env", Short: "map ENV_KEY=dependency to its local proxy URL; repeatable", Value: "BINDING"},
			}, Subcommands: []cliSub{
				{Name: "list", Short: "list active account development bridges"},
				{Name: "status", Short: "inspect a session and recent request activity", Positionals: []string{"SESSION"}},
				{Name: "revoke", Short: "revoke a session and disconnect its laptop", Positionals: []string{"SESSION"}},
				{Name: "doctor", Short: "check admission, relay and local listener using a temporary session", Positionals: []string{"APP"}, Flags: []cliFlag{
					{Name: "environment", Short: "named development environment", Value: "ENV"},
					{Name: "local-port", Short: "local HTTP service port", Value: "PORT"},
					{Name: "entrypoint", Short: "remote frontend", Value: "APP"},
				}},
			}},
			{Name: "history", Short: "show edit-to-live timings and SLO guidance", Flags: []cliFlag{
				{Name: "path", Short: "source directory", Value: "DIR"},
				{Name: "name", Short: "developer-session project name", Value: "PROJECT"},
				{Name: "limit", Short: "number of recent syncs to show", Value: "N"},
			}},
			{Name: "info", Short: "Show the developer environment's URL, app, lease and database", Notes: []string{"Does not renew the lease."}, Flags: []cliFlag{
				{Name: "path", Short: "source directory", Value: "DIR"},
				{Name: "name", Short: "developer-session project name", Value: "PROJECT"},
			}},
			{Name: "trigger", Short: "Invoke the developer app, fire a cron route or schedule a task", Examples: []string{
				"gregale dev trigger invoke --method POST --path /orders --payload @order.json",
				"gregale dev trigger cron /jobs/nightly",
				"gregale dev trigger delayed-task --delay 5m --path /reminders",
				"gregale dev trigger invoke --source ./api --name shop --method GET --path /healthz",
				"gregale dev trigger --local cron digest",
				"gregale dev trigger --local invoke users /users/7 --data '{\"id\":7}'",
			}, Notes: []string{"--source and --name select the developer environment and work before or after the verb. After the verb, --path is the request URL path; before the verb it is the older spelling of --source."}, Flags: []cliFlag{
				{Name: "local", Short: "call a function served by gregale dev --local, as a cron or async call reaches it"},
				{Name: "source", Short: "source directory (before or after the verb)", Value: "DIR"},
				{Name: "name", Short: "developer-session project name (before or after the verb)", Value: "PROJECT"},
				{Name: "path", Short: "source directory, only before the verb (use --source)", Value: "DIR"},
			}, Subcommands: []cliSub{
				{Name: "invoke", Short: "Invoke the developer app", Flags: []cliFlag{
					{Name: "path", Short: "request URL path (defaults to the handler's)", Value: "URL_PATH"},
					{Name: "method", Short: "HTTP method override", Value: "METHOD"},
					{Name: "payload", Short: "JSON payload, @file, or - for stdin", Value: "JSON"},
					{Name: "async", Short: "fire and forget; prints the status URL"},
				}},
				{Name: "cron", Short: "POST to a cron route declared for this app in gregale.yaml", Positionals: []string{"[ROUTE]"}},
				{Name: "delayed-task", Short: "Schedule a delayed task on the developer app", Flags: []cliFlag{
					{Name: "path", Short: "request URL path invoked when due (default /)", Value: "URL_PATH"},
					{Name: "delay", Short: "relative delay such as 30m", Value: "DURATION"},
					{Name: "scheduled-at", Short: "RFC3339 dispatch time", Value: "RFC3339"},
					{Name: "method", Short: "HTTP method (default POST)", Value: "METHOD"},
					{Name: "payload", Short: "JSON payload, @file, or - for stdin", Value: "JSON"},
				}},
			}},
			{Name: "setup", Short: "preflight a project and prepare the first developer environment", Notes: []string{
				"Setup checks required configuration offline against selected files and planned bindings. Unselected .env declarations do not prove delivery. --start verifies unresolved key names in the developer session before upload; values are never displayed.",
			}, Flags: []cliFlag{
				{Name: "path", Short: "source directory", Value: "DIR"},
				{Name: "name", Short: "developer-session project name", Value: "PROJECT"},
				{Name: "env-file", Short: "validate and sync developer secrets", Value: "PATH"},
				{Name: "service-override-file", Short: "validate and sync service URLs", Value: "PATH"},
				{Name: "start", Short: "start after preflight"},
				{Name: "save", Short: "save portable developer defaults in gregale.yaml"},
				{Name: "dry-run", Short: "preview saved defaults; requires --save"},
				{Name: "once", Short: "sync once and exit"},
				{Name: "no-logs", Short: "do not attach runtime logs"},
				{Name: "open", Short: "open the verified URL"},
				{Name: "bucket", Short: "provision a private workspace bucket; repeatable", Value: "NAME"},
				{Name: "postgres", Short: "provision an isolated PostgreSQL database"},
				{Name: "postgres-region", Short: "choose managed database placement", Value: "REGION"},
				{Name: "ttl", Short: "environment lease after the latest sync", Value: "DURATION"},
			}},
		},
	},
	{
		Name:        "diff",
		DocSlug:     "diff",
		Short:       "Compare two named environments in the linked project",
		Positionals: []string{"<from-environment>", "<to-environment>"},
		Flags: []cliFlag{
			{Name: "project", Short: "project slug (defaults to linked project)", Value: "SLUG"},
		},
	},
	{
		Name:     "test",
		DocSlug:  "test",
		Short:    "Run scenario suites, lifecycle checks and local load tests",
		Examples: []string{"gregale test init --from openapi.yaml --project my-api", "gregale test import --from collection.json --project my-api", "gregale test --validate", "gregale test --suite smoke --engine local --fail-fast --junit test-results.xml", "gregale test --suite smoke --engine local --report test-results.json --junit test-results.xml --html test-results.html", "gregale test compare baseline.json current.json --budget test-budget.yaml --html comparison.html", "gregale test --suite regression --validate", "gregale test --scenario customer-export --preflight", "gregale test --scenario customer-export --profile restored --repeat 3 --max-workload-minutes 135 --report test-results.json --junit test-results.xml", "gregale test --scenario api-smoke --engine local", "gregale test --scenario api-smoke --engine local --load --baseline baseline.json --report current.json --junit current.xml", "gregale test --scenario customer-export --engine local --base-url http://localhost:3000 --data cases.json", "gregale test --scenario api-smoke --engine local --base-url http://localhost:3000 --load --vus 5 --duration 30s --pacing 100ms --progress", "gregale test --scenario api-smoke --engine local --load --rate 20 --duration 30s --vus 10 --progress", "gregale test --scenario customer-export --engine simulated"},
		Subcommands: []cliSub{{Name: "rehearse", Short: "Compare two pinned Git revisions with one trusted behavior scenario", Examples: []string{"gregale test rehearse --base main --candidate HEAD --scenario customer-export --engine simulated --report rehearsal.json --html rehearsal.html", "gregale test rehearse --base main --candidate HEAD --scenario customer-export --profile restored --max-workload-minutes 90 --report rehearsal.json"}, Flags: []cliFlag{
			{Name: "repo", Short: "local Git checkout containing both revisions and trusted inputs", Value: "DIR"},
			{Name: "base", Short: "baseline revision resolved once to a commit", Value: "REF", Req: true},
			{Name: "candidate", Short: "candidate revision resolved once to a commit", Value: "REF", Req: true},
			{Name: "manifest", Short: "trusted manifest from the invoking checkout", Value: "PATH"},
			{Name: "scenario", Short: "scenario with declared behavior observations", Value: "NAME", Req: true},
			{Name: "engine", Short: "execution engine (default real-vm)", Value: "ENGINE", ClosedSet: []string{"real-vm", "local", "simulated"}},
			{Name: "profile", Short: "real-vm lifecycle profile (default warm)", Value: "PROFILE", ClosedSet: []string{"warm", "cold", "restored", "all"}},
			{Name: "repeat", Short: "fresh runs per revision and profile (1..20; default 1)", Value: "N"},
			{Name: "max-workload-minutes", Short: "required total real-vm workload-minute limit across both revisions", Value: "N"},
			{Name: "efficiency", Short: "measure steady and burst HTTP efficiency on both pinned revisions"},
			{Name: "efficiency-idle-gap", Short: "idle time between the two bursts (default 75s)", Value: "DURATION"},
			{Name: "efficiency-compute-budget", Short: "advisory compute increase budget with same-build calibration (requires at least 3 repeats)", Value: "PERCENT"},
			{Name: "validate", Short: "validate both snapshots without execution or platform access"},
			{Name: "report", Short: "required combined JSON receipt for execution; new file", Value: "PATH"},
			{Name: "html", Short: "standalone comparison HTML; new file", Value: "PATH"},
			{Name: "markdown", Short: "comparison Markdown; new file", Value: "PATH"},
		}}, {Name: "init", Short: "Create public GET smoke checks from a local OpenAPI document", Examples: []string{"gregale test init --from openapi.yaml --project my-api --source ."}, Flags: []cliFlag{
			{Name: "from", Short: "local OpenAPI 3.0 or 3.1 document", Value: "PATH", Req: true},
			{Name: "project", Short: "Gregale project slug", Value: "SLUG", Req: true},
			{Name: "source", Short: "application source directory, relative to the manifest (default: the workload holding --from; at a Compose root, the one service publishing ports; else .)", Value: "DIR"},
			{Name: "scenario", Short: "scenario name", Value: "NAME"},
			{Name: "output", Short: "new manifest path", Value: "PATH"},
		}}, {Name: "recovery-trend", Short: "Render recovery performance trends from campaign reports", Notes: []string{"Works offline on ordered reports."}, Flags: []cliFlag{
			{Name: "manifest", Short: "campaign scenario manifest", Value: "PATH"},
			{Name: "scenario", Short: "campaign scenario name", Value: "NAME", Req: true},
			{Name: "config", Short: "ordered reports and recovery tolerances YAML", Value: "PATH", Req: true},
			{Name: "html", Short: "standalone HTML recovery trend output", Value: "PATH", Req: true},
		}}, {Name: "coverage-trend", Short: "Render offline campaign coverage trends from ordered reports", Flags: []cliFlag{
			{Name: "manifest", Short: "campaign scenario manifest", Value: "PATH"},
			{Name: "scenario", Short: "campaign scenario name", Value: "NAME", Req: true},
			{Name: "config", Short: "ordered report inputs and tolerances YAML", Value: "PATH", Req: true},
			{Name: "html", Short: "standalone HTML trend output", Value: "PATH", Req: true},
		}}, {Name: "replay", Short: "Replay a failure, configuration or sweep run from a saved report", Notes: []string{"Covers real-VM failures and passing recovery or duration configurations."}, Examples: []string{"gregale test replay --from failed.json --run-id RUN_ID --manifest gregale-test.yaml --validate", "gregale test replay --from failed.json --run-id RUN_ID --manifest gregale-test.yaml --report replay.json"}, Flags: []cliFlag{
			{Name: "from", Short: "saved JSON report containing the failed run", Value: "PATH", Req: true},
			{Name: "run-id", Short: "replayable isolated run ID", Value: "ID", Req: true},
			{Name: "manifest", Short: "original scenario manifest", Value: "PATH"},
			{Name: "validate", Short: "validate replay without provisioning"},
			{Name: "report", Short: "write replay JSON report", Value: "PATH"},
			{Name: "junit", Short: "write replay JUnit report", Value: "PATH"},
			{Name: "html", Short: "write replay HTML report", Value: "PATH"},
		}}, {Name: "minimize", Short: "Minimize faults, outages, stability checks or recovery deadlines", Examples: []string{"gregale test minimize --from failed.json --run-id RUN_ID --assertion load/recovery --mode duration --duration-resolution 100ms --max-runs 20 --max-workload-minutes 180 --report duration.json", "gregale test minimize --from failed.json --run-id RUN_ID --assertion load/recovery --max-runs 10 --max-workload-minutes 180 --validate", "gregale test minimize --from failed.json --run-id RUN_ID --assertion load/recovery/checkout --max-runs 10 --max-workload-minutes 180 --report minimized.json --html minimized.html", "gregale test minimize --from failed.json --run-id RUN_ID --assertion load/recovery --mode stability --stability-resolution 100ms --max-runs 20 --max-workload-minutes 180 --report stability.json", "gregale test minimize --from failed.json --run-id RUN_ID --assertion load/recovery --mode recovery --max-recovery-within 10s --recovery-resolution 100ms --max-runs 20 --max-workload-minutes 180 --report deadline.json"}, Flags: []cliFlag{
			{Name: "from", Short: "saved JSON report containing the original failure", Value: "PATH", Req: true},
			{Name: "run-id", Short: "original replayable isolated run ID", Value: "ID", Req: true},
			{Name: "assertion", Short: "recovery assertion: STEP/PHASE or STEP/PHASE/REQUEST", Value: "TARGET", Req: true},
			{Name: "mode", Short: "minimize rules (default), latency, bandwidth, percent, recovery, stability, or duration", Value: "MODE", ClosedSet: []string{"rules", "latency", "bandwidth", "percent", "recovery", "stability", "duration"}},
			{Name: "rule-index", Short: "required original zero-based rule index in severity modes", Value: "N"},
			{Name: "resolution", Short: "latency search resolution (default 25ms; whole milliseconds)", Value: "DURATION"},
			{Name: "max-rate-kib-per-second", Short: "required bandwidth search ceiling (1..1000000 KiB/s)", Value: "N"},
			{Name: "rate-resolution-kib-per-second", Short: "bandwidth search resolution (default 1 KiB/s)", Value: "N"},
			{Name: "percent-resolution", Short: "percentage search resolution (default 1; 1..100 percentage points)", Value: "N"},
			{Name: "max-recovery-within", Short: "required recovery deadline ceiling fitting the existing phase", Value: "DURATION"},
			{Name: "duration-resolution", Short: "fault duration search resolution (default 100ms; whole milliseconds)", Value: "DURATION"},
			{Name: "stability-resolution", Short: "stability observation search resolution (default 25ms; whole milliseconds)", Value: "DURATION"},
			{Name: "recovery-resolution", Short: "recovery deadline search resolution (default 25ms; whole milliseconds)", Value: "DURATION"},
			{Name: "manifest", Short: "original scenario manifest", Value: "PATH"},
			{Name: "max-runs", Short: "maximum fresh runs including confirmations (2..20; default 10)", Value: "N"},
			{Name: "max-workload-minutes", Short: "required maximum estimated VM workload-minutes", Value: "N", Req: true},
			{Name: "validate", Short: "validate selection and budgets without provisioning"},
			{Name: "report", Short: "required JSON output for execution", Value: "PATH"},
			{Name: "junit", Short: "write minimization JUnit report", Value: "PATH"},
			{Name: "html", Short: "write minimization HTML report", Value: "PATH"},
		}}, {Name: "compare", Short: "Compare saved JSON run reports, enforce budgets, and write summaries", Positionals: []string{"<before.json>", "<after.json>"}, Examples: []string{"gregale test compare baseline.json current.json", "gregale test compare baseline.json current.json --budget test-budget.yaml --markdown comparison.md", "gregale test compare baseline.json current.json --budget test-budget.yaml --github-summary"}, Flags: []cliFlag{
			{Name: "budget", Short: "apply comparison budgets from a YAML file; fail if a check fails or is inconclusive", Value: "PATH"},
			{Name: "html", Short: "write a standalone HTML comparison report", Value: "PATH"},
			{Name: "markdown", Short: "write a Markdown comparison summary", Value: "PATH"},
			{Name: "github-summary", Short: "append a Markdown summary to GITHUB_STEP_SUMMARY"},
		}}, {Name: "ci", Short: "Set up GitHub Actions for scenario tests", Subcommands: []cliSub{{Name: "init", Short: "Generate GitHub Actions for scenario tests", Notes: []string{"Supports local, simulated and real-VM tests."}, Examples: []string{"gregale test ci init --manifest gregale-test.yaml --suite smoke", "gregale test ci init --manifest gregale-test.yaml --suite smoke --baseline-max-age-days 14", "gregale test ci init --manifest tests/scenario-acceptance/gregale-test.yaml --suite real-vm --engine real-vm --profiles warm,cold,restored --max-workload-minutes 135"}, Flags: []cliFlag{
			{Name: "manifest", Short: "scenario manifest path", Value: "PATH"},
			{Name: "suite", Short: "suite from the manifest (inferred when exactly one exists)", Value: "NAME"},
			{Name: "engine", Short: "override suite engine for CI", Value: "ENGINE", ClosedSet: []string{"local", "simulated", "real-vm"}},
			{Name: "load", Short: "include local HTTP load execution"},
			{Name: "repeat", Short: "runs per scenario (default 1; default 3 with --load)", Value: "N"},
			{Name: "profiles", Short: "real-VM lifecycle profiles (all or comma-separated)", Value: "LIST"},
			{Name: "max-workload-minutes", Short: "required real-VM workload-minute limit per profile job", Value: "N"},
			{Name: "environment", Short: "GitHub environment containing real-VM credentials", Value: "NAME"},
			{Name: "branch", Short: "baseline branch for local and simulated workflows", Value: "NAME"},
			{Name: "baseline-max-age-days", Short: "maximum baseline artifact age (default 30; 0 disables age check)", Value: "N"},
			{Name: "workflow", Short: "new GitHub Actions workflow path", Value: "PATH"},
			{Name: "budget", Short: "comparison budget path for local and simulated workflows", Value: "PATH"},
		}}}}, {Name: "import", Short: "Create draft requests from a Postman Collection v2.1 export", Examples: []string{"gregale test import --from collection.json --project my-api", "gregale test import --from collection.json --project my-api --requests-only --status 202"}, Flags: []cliFlag{
			{Name: "from", Short: "local Postman Collection v2.1 JSON export", Value: "PATH", Req: true},
			{Name: "project", Short: "Gregale project slug", Value: "SLUG", Req: true},
			{Name: "source", Short: "command working directory", Value: "DIR"},
			{Name: "scenario", Short: "scenario name (default api-collection)", Value: "NAME"},
			{Name: "output", Short: "new manifest path", Value: "PATH"},
			{Name: "requests-only", Short: "explicitly omit Postman scripts; add their assertions and setup as native steps"},
			{Name: "skip-unsupported", Short: "leave out requests that cannot be converted and list them"},
			{Name: "status", Short: "fallback expected status without a unique saved response (default 200)", Value: "CODE"},
		}}},
		Flags: []cliFlag{
			{Name: "scenario", Short: "scenario declared in gregale-test.yaml", Value: "NAME"},
			{Name: "suite", Short: "named suite; run members sequentially in declaration order", Value: "NAME"},
			{Name: "fail-fast", Short: "stop after the first failed run and cleanup; report remaining runs as skipped"},
			{Name: "validate", Short: "validate local scenario sources without a platform login"},
			{Name: "preflight", Short: "check account entitlements and developer app capacity"},
			{Name: "engine", Short: "execution engine (default real-vm)", Value: "ENGINE", ClosedSet: []string{"real-vm", "local", "simulated"}},
			{Name: "base-url", Short: "loopback origin or https://<app>.gregale.dev (optional with local.command)", Value: "URL"},
			{Name: "data", Short: "JSON or CSV case data, one run per row (real-vm rows share one deploy per profile)", Value: "PATH"},
			{Name: "load", Short: "repeat native HTTP journeys concurrently with the local engine"},
			{Name: "vus", Short: "concurrent users or arrival-rate concurrency cap (1..50, default 1)", Value: "N"},
			{Name: "rate", Short: "target journeys per second with --load and duration (1..1000)", Value: "N"},
			{Name: "iterations", Short: "total journeys for --load (1..10000, default 100)", Value: "N"},
			{Name: "duration", Short: "schedule journeys for this duration with --load (1s..5m)", Value: "DURATION"},
			{Name: "pacing", Short: "pause between each user's load journeys (0s..1m)", Value: "DURATION"},
			{Name: "progress", Short: "print live load progress to stderr"},
			{Name: "baseline", Short: "compare local load with a saved successful JSON report; apply regression budgets", Value: "PATH"},
			{Name: "sweep-baseline", Short: "compare resilience sweeps with a saved JSON report", Value: "PATH"},
			{Name: "recovery-baseline", Short: "compare resilience recovery with a saved successful JSON report", Value: "PATH"},
			{Name: "profile", Short: "required lifecycle (default all)", Value: "PROFILE", ClosedSet: []string{"warm", "cold", "restored", "all"}},
			{Name: "repeat", Short: "runs per lifecycle profile or local case (1..20)", Value: "N"},
			{Name: "max-workload-minutes", Short: "abort if the estimated VM workload-minute ceiling exceeds N", Value: "N"},
			{Name: "manifest", Short: "scenario manifest path", Value: "PATH"},
			{Name: "report", Short: "write a JSON report", Value: "PATH"},
			{Name: "junit", Short: "write a JUnit XML report", Value: "PATH"},
			{Name: "html", Short: "write a standalone HTML report", Value: "PATH"},
			{Name: "verbose", Short: "stream each test workload's full deploy output"},
		},
	},
	{
		Name:    "chaos",
		DocSlug: "chaos",
		Short:   "Inject faults into isolated scenario tests",
		Subcommands: []cliSub{{Name: "inject", Short: "Run one scenario profile with a scoped service fault", Examples: []string{
			"gregale test chaos --scenario cache-resilience --target cache --tcp-port 6379 --bandwidth 64 --direction downstream",
			"gregale test chaos --scenario customer-export --target inventory --error 503 --percent 10 --duration 5m",
			"gregale test chaos --scenario customer-export --target payment --latency 1500ms --percent 20 --from worker --profile restored",
			"gregale test chaos --scenario customer-export --target inventory --dns-nxdomain --percent 100",
			"gregale test chaos --scenario cache-resilience --target cache --tcp-port 6379 --connect-timeout --duration 8s",
			"gregale test chaos --scenario cache-resilience --target cache --tcp-port 6379 --connect-refused",
		}, Flags: []cliFlag{
			{Name: "scenario", Short: "scenario declared in gregale-test.yaml", Req: true, Value: "NAME"},
			{Name: "manifest", Short: "scenario manifest path", Value: "PATH"},
			{Name: "target", Short: "scenario service workload to affect", Req: true, Value: "SERVICE"},
			{Name: "from", Short: "only affect calls from this workload", Value: "SERVICE"},
			{Name: "latency", Short: "add this delay to selected requests, such as 1500ms", Value: "DURATION"},
			{Name: "error", Short: "return this synthetic HTTP 5xx status", Value: "CODE"},
			{Name: "tcp-port", Short: "target TCP port; selects TCP latency", Value: "PORT"},
			{Name: "direction", Short: "TCP traffic direction", Value: "DIRECTION", ClosedSet: []string{"upstream", "downstream", "both"}},
			{Name: "bandwidth", Short: "TCP throughput cap in KiB/s", Value: "N"},
			{Name: "timeout", Short: "stall TCP traffic until the lease expires"},
			{Name: "reset", Short: "reset selected TCP connections"},
			{Name: "reset-after", Short: "delay before a TCP reset", Value: "DURATION"},
			{Name: "connect-timeout", Short: "hold new service connections until timeout or fault clear"},
			{Name: "connect-refused", Short: "reset new service connections before reaching the target"},
			{Name: "dns-latency", Short: "delay private service-name DNS responses", Value: "DURATION"},
			{Name: "dns-timeout", Short: "drop private service-name DNS queries"},
			{Name: "dns-servfail", Short: "return SERVFAIL for private service-name DNS queries"},
			{Name: "dns-nxdomain", Short: "return NXDOMAIN for private service-name DNS queries"},
			{Name: "percent", Short: "fraction of matching requests, DNS queries, or TCP connections affected (1..100)", Value: "N"},
			{Name: "duration", Short: "maximum fault lease duration (1s..5m)", Value: "DURATION"},
			{Name: "profile", Short: "real-VM lifecycle profile", Value: "PROFILE", ClosedSet: []string{"warm", "cold", "restored"}},
			{Name: "seed", Short: "deterministic fault-selection seed", Value: "N"},
			{Name: "validate", Short: "check the manifest and chaos plan without deploying"},
		}}},
	},
	{
		Name:    "preview",
		DocSlug: "preview",
		Short:   "Manage preview environments for pull requests",
		Subcommands: []cliSub{
			{Name: "create", Short: "Create and deploy a pull-request preview from a GitHub ref", Examples: []string{"gregale preview create --app my-api --repo acme/my-api --ref feature/cache --pr-number 42 --open", "gregale preview create --app my-api --repo acme/my-api --ref feature/cache --pr-number 42 --no-wait"}, Flags: []cliFlag{
				{Name: "app", Short: "parent app slug (defaults to the linked app)", Value: "slug"},
				{Name: "repo", Short: "GitHub repository OWNER/NAME", Req: true, Value: "OWNER/NAME"},
				{Name: "ref", Short: "branch, tag, or commit SHA", Req: true, Value: "REF"},
				{Name: "pr-number", Short: "pull-request number", Req: true, Value: "N"},
				{Name: "ttl-hours", Short: "preview lease in hours (default 168)", Value: "HOURS"},
				{Name: "wait", Short: "wait for the deployment to become live (default)"},
				{Name: "no-wait", Short: "return after the deployment is queued"},
				{Name: "timeout", Short: "deployment wait timeout in seconds", Value: "SECONDS"},
				{Name: "idempotency-key", Short: "stable retry key", Value: "KEY"},
				{Name: "open", Short: "open the preview URL after a successful create"},
			}},
			{Name: "list", Short: "List pull-request and developer previews (defaults to the linked app)", Examples: []string{"gregale preview list --app my-api", "gregale preview list"}, Flags: []cliFlag{
				{Name: "app", Short: "parent app slug", Value: "slug"},
			}},
			{Name: "show", Short: "Inspect a preview and its latest deployment", Examples: []string{"gregale preview get pr-42-my-api"}, Positionals: []string{"<preview-slug>"}},
			{Name: "report", Short: "Review route changes, gateway rule drift and test evidence", Notes: []string{"Includes available test and traffic evidence."}, Positionals: []string{"<preview-slug>"}, Examples: []string{"gregale preview report pr-42-my-api", "gregale preview report pr-42-my-api --format markdown --fail-on-breaking", "gregale preview report pr-42-my-api --test-report results.json --json", "gregale preview report pr-42-my-api --source-impact impact.json --test-report results.json --format markdown", "gregale preview report pr-42-my-api --fail-on-request-breaking --format markdown", "gregale preview report pr-42-my-api --fail-on-policy-drift --format markdown"}, Flags: []cliFlag{
				{Name: "format", Short: "report format: text or markdown (or use --json)", Value: "FORMAT"},
				{Name: "since", Short: "traffic lookback duration (default 24h)", Value: "DURATION"},
				{Name: "customer-details", Short: "include observed consumer and tenant IDs in the report"},
				{Name: "baseline-deployment", Short: "explicit parent deployment ID", Value: "ID"},
				{Name: "test-report", Short: "JSON receipts from gregale test", Value: "PATH"},
				{Name: "source-impact", Short: "route impact report from gregale api route impact", Value: "PATH"},
				{Name: "requirements", Short: "versioned route requirements YAML or JSON file", Value: "PATH"},
				{Name: "fail-on-breaking", Short: "exit 1 for known response-contract breaks"},
				{Name: "fail-on-request-breaking", Short: "exit 1 for known request-contract restrictions"},
				{Name: "fail-on-security-regression", Short: "exit 1 for known reductions in declared authentication requirements"},
				{Name: "fail-on-policy-drift", Short: "exit 1 for changed or incomplete route rule policy comparison"},
				{Name: "fail-on-incomplete", Short: "exit 1 when evidence is missing or needs review"},
				{Name: "fail-on-requirements", Short: "exit 1 for violated or unknown route requirements"},
				{Name: "route-removal-mode", Short: "CLI removal gate: report (default) or enforce", Value: "MODE", ClosedSet: []string{"report", "enforce"}},
				{Name: "route-readiness", Short: "migration readiness JSON for the serving production deployment", Value: "PATH"},
				{Name: "route-mapping", Short: "reviewed successor mapping JSON", Value: "PATH"},
				{Name: "route-owner-approval", Short: "owner attestation bound to this exact change and evidence", Value: "PATH"},
				{Name: "route-evidence-max-age", Short: "maximum route evidence age (default and maximum 72h)", Value: "DURATION"},
			}},
			{Name: "review", Short: "Review route risk across multiple app previews in one release", Positionals: []string{"<preview-slug>..."}, Examples: []string{"gregale preview review pr-42-api pr-42-worker --format markdown", "gregale preview review pr-42-api pr-42-worker --source-impact pr-42-api=api-impact.json --source-impact pr-42-worker=worker-impact.json --json", "gregale preview review pr-42-api pr-42-worker --test-report pr-42-api=api-tests.json --fail-on-breaking --fail-on-incomplete"}, Flags: []cliFlag{
				{Name: "format", Short: "report format: text or markdown (or use --json)", Value: "FORMAT"},
				{Name: "since", Short: "traffic lookback duration (default 24h)", Value: "DURATION"},
				{Name: "customer-details", Short: "include observed consumer and tenant IDs in each app report"},
				{Name: "baseline-deployment", Short: "explicit parent deployment as PREVIEW=ID; repeat per preview", Value: "PREVIEW=ID"},
				{Name: "test-report", Short: "test receipts as PREVIEW=PATH; repeat per preview", Value: "PREVIEW=PATH"},
				{Name: "source-impact", Short: "route impact report as PREVIEW=PATH; repeat per preview", Value: "PREVIEW=PATH"},
				{Name: "requirements", Short: "route requirements as PREVIEW=PATH; repeat per preview", Value: "PREVIEW=PATH"},
				{Name: "fail-on-breaking", Short: "exit 1 if any app has known response-contract breaks"},
				{Name: "fail-on-request-breaking", Short: "exit 1 if any app has known request restrictions"},
				{Name: "fail-on-security-regression", Short: "exit 1 if any app reduces declared authentication requirements"},
				{Name: "fail-on-policy-drift", Short: "exit 1 if any app has changed or incomplete route policy comparison"},
				{Name: "fail-on-incomplete", Short: "exit 1 if any app report is unavailable or needs review"},
				{Name: "fail-on-requirements", Short: "exit 1 unless every app has satisfied route requirements"},
			}},
			{Name: "customers", Short: "Build customer impact rosters and track route migrations", Examples: []string{"gregale preview customers --report route-report.json --by consumer --format markdown", "gregale preview customers --report release-review.json --by tenant --format csv", "gregale preview customers track --roster customer-roster.json --mapping route-successors.json --release checkout=00000000-0000-4000-8000-000000000001"}, Flags: []cliFlag{
				{Name: "report", Short: "preview report or multi-app release review JSON with --customer-details", Value: "PATH", Req: true},
				{Name: "by", Short: "group by consumer (app scoped) or tenant (account scoped; default consumer)", Value: "consumer|tenant", ClosedSet: []string{"consumer", "tenant"}},
				{Name: "format", Short: "text, Markdown, or CSV output (default text; --json emits machine-readable JSON)", Value: "FORMAT", ClosedSet: []string{"text", "markdown", "csv"}},
				{Name: "out", Short: "write a machine-readable roster to a new JSON file", Value: "PATH"},
			}, Subcommands: []cliSub{{Name: "track", Short: "Compare a saved cohort with current route-customer telemetry", Examples: []string{"gregale preview customers track --roster customer-roster.json --mapping route-successors.json --release checkout=00000000-0000-4000-8000-000000000001 --since 14d --format markdown"}, Flags: []cliFlag{
				{Name: "roster", Short: "version 1 customer roster JSON produced by preview customers", Value: "PATH", Req: true},
				{Name: "mapping", Short: "version 1 explicit old-to-successor route mapping JSON", Value: "PATH", Req: true},
				{Name: "deployment", Short: "immutable current deployment as APP=ID; repeat for each app", Value: "APP=ID", Req: true, Repeatable: true},
				{Name: "since", Short: "post-release observation window (duration or RFC3339 timestamp; default 14d)", Value: "DURATION"},
				{Name: "format", Short: "text, Markdown, or CSV output (default text; --json emits machine-readable JSON)", Value: "FORMAT", ClosedSet: []string{"text", "markdown", "csv"}},
				{Name: "out", Short: "write the full machine-readable tracker to a new JSON file", Value: "PATH"},
			}}, {Name: "progress", Short: "Measure old-route traffic and customer migration progress", Notes: []string{"Across saved tracker windows."}, Examples: []string{"gregale preview customers progress --snapshot migration-week-1.json --snapshot migration-week-2.json --grace-period 30d --format markdown"}, Flags: []cliFlag{
				{Name: "snapshot", Short: "saved route customer tracker JSON; repeat for each observation window", Value: "PATH", Req: true, Repeatable: true},
				{Name: "grace-period", Short: "minimum continuous zero-traffic period before owner review (default 30d)", Value: "DURATION"},
				{Name: "min-windows", Short: "minimum distinct complete observation windows (default 2)", Value: "COUNT"},
				{Name: "max-staleness", Short: "maximum age of the latest telemetry watermark (default 72h)", Value: "DURATION"},
				{Name: "format", Short: "text or Markdown output (default text; --json emits machine-readable JSON)", Value: "FORMAT", ClosedSet: []string{"text", "markdown"}},
				{Name: "out", Short: "write the full machine-readable progress report to a new JSON file", Value: "PATH"},
				{Name: "fail-on-incomplete", Short: "exit 1 when evidence is incomplete"},
				{Name: "fail-on-not-ready", Short: "exit 1 unless every route is ready for owner review"},
			}}, {Name: "migration", Short: "Join contract compatibility with customer cutover evidence", Subcommands: []cliSub{{Name: "review", Short: "Review contract compatibility and per-customer migration", Examples: []string{"gregale preview customers migration review --contract-review migration-review.json --snapshot migration-week-1.json --snapshot migration-week-2.json --grace-period 30d --format markdown", "gregale preview customers migration review --contract-review migration-review.json --snapshot migration-week-1.json --snapshot migration-week-2.json --format csv"}, Flags: []cliFlag{
				{Name: "contract-review", Short: "version 1 JSON from gregale api route migration review", Value: "PATH", Req: true},
				{Name: "snapshot", Short: "saved route customer tracker JSON; repeat for each observation window", Value: "PATH", Req: true, Repeatable: true},
				{Name: "grace-period", Short: "minimum continuous zero-traffic period before owner review (default 30d)", Value: "DURATION"},
				{Name: "min-windows", Short: "minimum distinct complete observation windows (default 2)", Value: "COUNT"},
				{Name: "max-staleness", Short: "maximum age of the latest telemetry watermark (default 72h)", Value: "DURATION"},
				{Name: "format", Short: "text, Markdown, or prioritized CSV action queue (default text; --json emits machine-readable JSON)", Value: "FORMAT", ClosedSet: []string{"text", "markdown", "csv"}},
				{Name: "out", Short: "write the full machine-readable cutover review to a new JSON file", Value: "PATH"},
				{Name: "fail-on-breaking", Short: "exit 1 when any mapped successor has a declared breaking change"},
				{Name: "fail-on-incomplete", Short: "exit 1 when contract or telemetry evidence is incomplete"},
				{Name: "fail-on-not-ready", Short: "exit 1 unless every route is ready for owner review"},
			}}, {Name: "diff", Short: "Compare customer migration evidence between two cutover reviews", Examples: []string{"gregale preview customers migration diff --before migration-last-week.json --after migration-today.json --fail-on-regression --format markdown"}, Flags: []cliFlag{
				{Name: "before", Short: "previous version 1 customer migration cutover review JSON", Value: "PATH", Req: true},
				{Name: "after", Short: "current version 1 customer migration cutover review JSON", Value: "PATH", Req: true},
				{Name: "format", Short: "text, Markdown, or CSV output (default text; --json emits machine-readable JSON)", Value: "FORMAT", ClosedSet: []string{"text", "markdown", "csv"}},
				{Name: "out", Short: "write the machine-readable migration diff to a new JSON file", Value: "PATH"},
				{Name: "fail-on-regression", Short: "exit 1 when confirmed customer migration regressions are found"},
			}}}}}},
			{Name: "wait", Short: "Wait for a preview deployment to become ready", Examples: []string{"gregale preview wait pr-42-my-api --progress --open"}, Positionals: []string{"<preview-slug>"}, Flags: []cliFlag{
				{Name: "commit", Short: "wait until the preview serves this commit (a full or abbreviated SHA), such as the pull request's head", Value: "SHA"},
				{Name: "progress", Short: "print deployment transitions while waiting"},
				{Name: "open", Short: "open the preview URL after it becomes ready"},
				{Name: "timeout", Short: "maximum wait (seconds, or a duration such as 10m)", Value: "SECONDS|DURATION"},
			}},
			{Name: "destroy", Short: "Tear down a preview app", Examples: []string{"gregale preview delete pr-42-my-api"}, Positionals: []string{"<preview-slug>"}},
		},
	},
	{
		Name:    "previews",
		DocSlug: "previews",
		Short:   "Join or leave early platform features",
		HelpNotes: []string{
			"Joining releases an early platform feature to your account; a preview never adds a plan entitlement.",
			"With --org, an owner or admin joins for the whole organization: members get it while acting for the company.",
		},
		Subcommands: []cliSub{
			{Name: "list", Aliases: []string{"ls"}, Short: "List previews you can join or already joined", Common: true, Flags: []cliFlag{previewsOrgFlag}},
			{Name: "join", Short: "Join a preview", Common: true, Positionals: []string{"<key>"}, Flags: []cliFlag{previewsOrgFlag},
				Examples: []string{"gregale feature join change_timeline", "gregale feature join change_timeline --org acme"}},
			{Name: "leave", Short: "Leave a preview", Positionals: []string{"<key>"}, Flags: []cliFlag{previewsOrgFlag}},
		},
	},
	{
		Name:    "tenant-surfaces",
		DocSlug: "tenant-surfaces",
		Short:   "Manage tenant surfaces (multi-hostname SAN bundle per app)",
		// The API remains behind FAAS_TENANT_SURFACES_ENABLED in production.
		// Keep the compatibility entry callable for prepared clusters, but do
		// not advertise it as a generally available customer feature.
		Audience: cliAudienceCompatibility,
		Subcommands: []cliSub{
			{Name: subList, Short: "List tenant surfaces on an app", Flags: []cliFlag{
				{Name: "app", Short: "app slug", Req: true, Value: "slug"},
			}},
			{Name: subAdd, Short: "Add a tenant surface (with seed hostnames)", Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "slug"}, {Name: "name", Short: "surface name", Req: true, Value: "name"}, {Name: "hostname", Short: "seed hostname (repeat)", Value: "h", Repeatable: true}}},
			{Name: subRm, Short: "Remove a tenant surface (cascades hostnames)", Positionals: []string{"<surface-id>"}, Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "slug"}}},
			{Name: "hostname", Short: "Manage hostnames on a surface", Subcommands: []cliSub{
				{Name: "add", Short: "Attach a hostname to a surface", Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "SLUG"}, {Name: "surface", Short: "surface ID", Req: true, Value: "ID"}, {Name: "hostname", Short: "hostname to attach", Req: true, Value: "HOST"}}},
				{Name: "rm", Short: "Remove a hostname from a surface", Positionals: []string{"<hostname>"}, Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "SLUG"}, {Name: "surface", Short: "surface ID", Req: true, Value: "ID"}}},
			}},
		},
		Flags: []cliFlag{
			{Name: "app", Short: "app slug", Value: "slug"},
		},
	},
	{
		Name: "flags", DocSlug: "flags", Short: "Roll out feature flags to selected customers",
		Examples: []string{
			"gregale flag create new-export --project exports",
			"gregale flag rollout set new-export 10 --project exports",
			"gregale flag rule create new-export --id pilot --group pilot-customers --project exports",
			"gregale flag rule create new-export --id eu-pro --attr country=DE,FR --attr plan=pro --project exports",
			"gregale flag kill set new-export --project exports",
			"gregale flag stale list --project exports",
		},
		Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}},
		Subcommands: []cliSub{
			{Name: "list", Short: "List flags with their state, default and rule count", Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}}},
			{Name: "create", Short: "Create an enabled boolean or variant flag", Positionals: []string{"<key>"}, Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}, {Name: "variants", Short: "comma-separated variant keys; weights split evenly", Value: "a,b"}, {Name: "default", Short: "default value (default false, or the first variant)", Value: "value"}, {Name: "description", Short: "flag description", Value: "TEXT"}, {Name: "owner", Short: "who decides about the flag: a team or an email", Value: "TEXT"}, {Name: "expires", Short: "expiry date, or never to clear", Value: "YYYY-MM-DD"}}},
			{Name: "set", Short: "Change a flag's default, description, owner or expiry", Positionals: []string{"<key>"}, Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}, {Name: "default", Short: "default value", Value: "value"}, {Name: "description", Short: "flag description", Value: "TEXT"}, {Name: "owner", Short: "who decides about the flag: a team or an email", Value: "TEXT"}, {Name: "expires", Short: "expiry date, or never to clear", Value: "YYYY-MM-DD"}}},
			{Name: "on", Short: "Enable a flag", Positionals: []string{"<key>"}, Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}}},
			{Name: "off", Short: "Disable a flag (a boolean flag's default becomes false)", Positionals: []string{"<key>"}, Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}}},
			{Name: "experiments", Short: "Compare a weighted rule's variants on a conversion, funnel or mean", Subcommands: []cliSub{
				{Name: "list", Short: "List the environment's experiments", Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}}},
				{Name: "create", Short: "Create an experiment on a variant flag's weighted rule", Positionals: []string{"<key>"}, Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}, {Name: "flag", Short: "the variant flag", Value: "KEY", Req: true}, {Name: "rule", Short: "the flag's weighted rule ID", Value: "ID", Req: true}, {Name: "control", Short: "the baseline variant", Value: "VARIANT", Req: true}, {Name: "metric", Short: "the metric event name (conversion, mean)", Value: "EVENT"}, {Name: "metric-kind", Short: "conversion (default), mean (mean event value per customer), funnel, retention, ratio or percentile", Value: "KIND"}, {Name: "unit", Short: "customer (default) or subject: end users of a rule with rollout_unit subject", Value: "UNIT"}, {Name: "layer", Short: "exclusive layer the experiment joins", Value: "KEY"}, {Name: "traffic", Short: "percent of the layer the experiment holds", Value: "PERCENT"}, {Name: "allocation", Short: "fixed (default) or bandit: Thompson sampling shifts traffic to the leading arm", Value: "MODE"}, {Name: "denominator-event", Short: "a ratio metric's denominator event", Value: "EVENT"}, {Name: "percentile", Short: "a percentile metric's percentile, 50 to 99", Value: "N"}, {Name: "step", Short: "funnel step event (repeatable, 2 to 6)", Value: "EVENT", Repeatable: true}, {Name: "window", Short: "funnel window after first exposure, 1h to 720h", Value: "DURATION"}, {Name: "return-event", Short: "retention return event", Value: "EVENT"}, {Name: "period", Short: "retention period: day or week", Value: "PERIOD"}, {Name: "period-number", Short: "retention period N after exposure, 1 to 12", Value: "N"}, {Name: "no-cuped", Short: "turn CUPED variance reduction off"}, {Name: "mixing-lift", Short: "sequential test mixing lift: absolute (default 0.02), standardized for mean (default 0.1)", Value: "N"}, {Name: "max-error-increase", Short: "server error rate guardrail tolerance (default 0.005)", Value: "N"}, {Name: "max-slow-increase", Short: "p95 latency guardrail tolerance: share of requests slower than control's p95 (default 0.02)", Value: "N"}, {Name: "no-guardrails", Short: "turn both guardrails off"}, {Name: "start", Short: "start at once"}, {Name: "notify", Short: "notification channel ID for decisions and problems (repeatable; default: the environment's)", Value: "id"}}},
				{Name: "get", Short: "Show one experiment", Positionals: []string{"<key>"}, Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}}},
				{Name: "start", Short: "Start a draft experiment", Positionals: []string{"<key>"}, Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}}},
				{Name: "stop", Short: "Stop a running experiment and freeze its results", Positionals: []string{"<key>"}, Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}}},
				{Name: "ship", Short: "Serve one variant to every customer and stop the experiment", Positionals: []string{"<key>", "<variant>"}, Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}}},
				{Name: "delete", Short: "Delete an experiment that is not running", Positionals: []string{"<key>"}, Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}}},
				{Name: "results", Short: "Show variant lift, significance, guardrails and a recommendation", Positionals: []string{"<key>"}, Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}, {Name: "segment", Short: "split the results by a cohort's members", Value: "COHORT"}}},
				{Name: "layers", Short: "Keep experiments on disjoint customers with exclusive layers", Subcommands: []cliSub{
					{Name: "list", Short: "List layers and the slices experiments hold", Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}}},
					{Name: "create", Short: "Create an experiment layer", Positionals: []string{"<key>"}, Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}}},
					{Name: "delete", Short: "Delete a layer no running experiment uses", Positionals: []string{"<key>"}, Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}}},
				}},
				{Name: "holdout", Short: "Hold a share of customers out of every experiment", Subcommands: []cliSub{
					{Name: "get", Short: "Show the environment holdout", Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}}},
					{Name: "set", Short: "Set the holdout percent, 0 to 20 (no experiment may run)", Positionals: []string{"<percent>"}, Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}}},
					{Name: "report", Short: "Compare held-out customers with everyone else on an event", Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}, {Name: "event", Short: "the event whose senders count as converted", Value: "EVENT", Req: true}, {Name: "from", Short: "start (RFC 3339; default 30 days ago)", Value: "TIME"}, {Name: "until", Short: "end (RFC 3339; default now)", Value: "TIME"}}},
				}},
			}},
			{Name: "notifications", Short: "Send experiment decisions and stale-flag digests to channels", Subcommands: []cliSub{
				{Name: "get", Short: "Show the environment's flag notification channels", Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}}},
				{Name: "set", Short: "Send the environment's flag notifications to these channels", Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}, {Name: "channel", Short: "notification channel ID (repeatable; gregale alert channel list)", Value: "id", Req: true}}},
				{Name: "clear", Short: "Turn the environment's flag notifications off", Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}}},
			}},
			{Name: "stale", Short: "List flags that are expired, stale, unused or without an owner", Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}, {Name: "all", Short: "list every flag"}}},
			{Name: "kill", Short: "Serve the code fallback for a flag from the next request", Positionals: []string{"<key>"}, Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}}},
			{Name: "unkill", Short: "Revive a killed flag", Positionals: []string{"<key>"}, Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}}},
			{Name: "edge-set", Short: "Serve a variant flag's variant at the edge by rewriting a path", Positionals: []string{"<key>"}, Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}, {Name: "path", Short: "routed path: /page, or /prefix/* for a subtree", Value: "path", Req: true}, {Name: "variant", Short: "the variant this rewrite serves", Value: "variant", Req: true}, {Name: "rewrite", Short: "the path the variant serves instead", Value: "path", Req: true}}},
			{Name: "edge-rm", Short: "Stop routing a flag at the edge (one path, or every path)", Positionals: []string{"<key>"}, Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}, {Name: "path", Short: "the routed path to remove", Value: "path"}}},
			{Name: "edge-list", Short: "List the paths flags route at the edge", Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}}},
			{Name: "percent", Short: "Roll a flag out to a percentage of customers (0 removes it)", Positionals: []string{"<key>", "<percent>"}, Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}}},
			{Name: "rule-add", Short: "Add a targeting rule before the percentage rollout", Positionals: []string{"<key>"}, Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}, {Name: "id", Short: "rule ID", Value: "ID", Req: true}, {Name: "customer", Short: "platform customer UUID (repeatable)", Value: "UUID"}, {Name: "group", Short: "customer group", Value: "NAME"}, {Name: "attr", Short: "attribute condition: NAME=V1,V2 (in), NAME!=V1,V2 (not in), NAME$=SUFFIX (ends with); NAME is country, ua_family, cohort or an app attribute (repeatable)", Value: "COND"}, {Name: "percent", Short: "percentage of matching customers", Value: "number"}, {Name: "value", Short: "value served (default true, or weighted variants)", Value: "value"}}},
			{Name: "rule-rm", Short: "Remove a targeting rule", Positionals: []string{"<key>"}, Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}, {Name: "id", Short: "rule ID", Value: "ID", Req: true}}},
			{Name: "rm", Short: "Remove a flag", Positionals: []string{"<key>"}, Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}, {Name: "yes", Bool: true, Short: "accepted for consistency; rm does not prompt"}}},
			{Name: "get", Short: "Read current flag configuration", Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}}},
			{Name: "apply", Short: "Publish a versioned configuration", Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}, {Name: "file", Short: "JSON update bundle", Value: "path", Req: true}}},
			{Name: "history", Short: "List immutable configuration versions", Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}, {Name: "before-version", Short: "page before this version", Value: "number"}}},
			{Name: "inspect", Short: "Explain a customer's decision", Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}, {Name: "key", Short: "flag key", Value: "key", Req: true}, {Name: "customer-id", Short: "customer UUID", Value: "UUID"}, {Name: "subject-id", Short: "authenticated application subject (requires --customer-id)", Value: "ID"}, {Name: "fallback-variant", Short: "named-variant fallback", Value: "NAME"}, {Name: "attr", Short: "simulated request attribute NAME=VALUE (repeatable)", Value: "NAME=VALUE"}, {Name: "version", Short: "historical configuration version", Value: "number"}}},
			{Name: "rollback", Short: "Publish an earlier configuration", Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}, {Name: "version", Short: "version to restore", Value: "number", Req: true}, {Name: "expected-version", Short: "current version", Value: "number", Req: true}}},
			{Name: "requests", Short: "Inspect request evidence by flag value", Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}, {Name: "key", Short: "flag key", Value: "key", Req: true}, {Name: "customer-id", Short: "customer UUID", Value: "UUID"}, {Name: "value", Short: "true or false", Value: "bool"}, {Name: "variant", Short: "filter by named variant", Value: "NAME"}, {Name: "used", Short: "true or false exposure", Value: "bool"}, {Name: "since", Short: "lookback (default 24h)", Value: "duration"}, {Name: "cursor", Short: "next-page cursor", Value: "cursor"}}},
			{Name: "outcomes", Short: "Inspect flag decision outcomes", Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}, {Name: "key", Short: "flag key", Value: "key", Req: true}, {Name: "customer-id", Short: "customer UUID", Value: "UUID"}, {Name: "rule-id", Short: "filter to a targeting rule", Value: "ID"}, {Name: "config-version", Short: "filter to one configuration version", Value: "number"}, {Name: "since", Short: "lookback (default 24h)", Value: "duration"}}},
			{Name: "promote", Short: "Promote a targeting rule rollout", Flags: []cliFlag{{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"}, {Name: "key", Short: "flag key", Value: "key", Req: true}, {Name: "rule-id", Short: "targeting rule ID", Value: "ID", Req: true}, {Name: "expected-version", Short: "current configuration version", Value: "number", Req: true}}},
		},
	},
	{
		Name:    "consumers",
		DocSlug: "consumers",
		Short:   "Issue keys to your API's consumers and meter their requests",
		Examples: []string{
			"gregale api consumer create my-api --external-ref customer-42 --name \"Customer 42\"",
			"gregale api consumer key create my-api CONSUMER_ID --name production --scopes read,write",
			"gregale api consumer rate-card create my-api --currency EUR --price-millicents 25 --included-units 10000",
			"gregale api consumer rate-card create my-api --currency EUR --tier 10000:0 --tier 1000000:25 --tier inf:10",
			"gregale api consumer rate-card create my-api --currency EUR --price-millicents 25 --weight \"POST /generate=20\"",
			"gregale api consumer completeness my-api CONSUMER_ID --month 2026-09",
			"gregale api consumer statement draft my-api CONSUMER_ID --month 2026-09",
			"gregale api consumer statement handoff my-api CONSUMER_ID STATEMENT_ID --invoice-id INV-1001",
			"gregale api consumer plan create my-api --name free --max-requests-per-minute 60 --max-units-per-month 1000 --alert-at 80,100",
			"gregale api consumer plan set my-api CONSUMER_ID --plan free",
		},
		Subcommands: []cliSub{
			{Name: "list", Short: "List an app's API consumers", Positionals: []string{"<slug>"}, Flags: []cliFlag{
				{Name: "environment", Short: "project environment whose consumers to list; omitted is production", Value: "ENV"},
			}},
			{Name: "create", Short: "Register an API consumer", Positionals: []string{"<slug>"}, Flags: []cliFlag{
				{Name: "external-ref", Short: "stable consumer reference", Value: "REF", Req: true},
				{Name: "name", Short: "consumer display name", Value: "TEXT", Req: true},
				{Name: "trial-days", Short: "free trial from the next minute: usage is priced at zero for this many days", Value: "N"},
				{Name: "environment", Short: "project environment whose consumers to create it in; trials are production's; omitted is production", Value: "ENV"},
			}},
			{Name: "info", Short: "Show one API consumer", Positionals: []string{"<slug>", "<consumer-id>"}},
			{Name: "revoke", Short: "Revoke an API consumer; its keys stop authenticating", Positionals: []string{"<slug>", "<consumer-id>"}, Flags: []cliFlag{{Name: "yes", Bool: true, Short: "accepted for scripts; revoke does not prompt"}}},
			{Name: "keys", Short: "List a consumer's API keys", Positionals: []string{"<slug>", "<consumer-id>"}},
			{Name: "key-create", Short: "Issue a consumer API key (secret shown once)", Positionals: []string{"<slug>", "<consumer-id>"}, Flags: []cliFlag{
				{Name: "name", Short: "key display name", Value: "TEXT", Req: true},
				{Name: "scopes", Short: "comma-separated scopes: read, write, admin, billing (default write); billing lets the customer read its own usage and invoices", Value: "LIST"},
				{Name: "expires", Short: "key expiry", Value: "RFC3339"},
			}},
			{Name: "key-revoke", Short: "Revoke one consumer API key", Positionals: []string{"<slug>", "<consumer-id>", "<key-id>"}, Flags: []cliFlag{{Name: "yes", Bool: true, Short: "accepted for scripts; revoke does not prompt"}}},
			{Name: "usage", Short: "Show a consumer's metered requests", Positionals: []string{"<slug>", "<consumer-id>"}, Flags: []cliFlag{
				{Name: "since", Short: "window start", Value: "RFC3339"},
				{Name: "until", Short: "window end", Value: "RFC3339"},
				{Name: "breakdown", Short: "show usage by route and meter"},
			}},
			{Name: "quote", Short: "Estimate a consumer's charges with current rate cards", Positionals: []string{"<slug>", "<consumer-id>"}, Flags: []cliFlag{
				{Name: "since", Short: "window start", Value: "RFC3339"},
				{Name: "until", Short: "window end", Value: "RFC3339"},
				{Name: "breakdown", Short: "show usage by route and meter"},
			}},
			{Name: "completeness", Short: "Check billed usage against request telemetry before invoicing", Positionals: []string{"<slug>", "<consumer-id>"}, Flags: []cliFlag{
				{Name: "month", Short: "calendar month", Value: "YYYY-MM"},
				{Name: "period-start", Short: "period start (UTC minute)", Value: "RFC3339"},
				{Name: "period-end", Short: "exclusive period end (UTC minute)", Value: "RFC3339"},
			}},
			{Name: "rate-cards", Short: "List an app's per-request price versions", Positionals: []string{"<slug>"}},
			{Name: "rate-card-create", Short: "Add an immutable per-request price version", Positionals: []string{"<slug>"}, Flags: []cliFlag{
				{Name: "currency", Short: "ISO-4217 currency", Value: "CODE", Req: true},
				{Name: "price-millicents", Short: "price per request; 100000 = 1.00; required unless --tier", Value: "N"},
				{Name: "included-units", Short: "free requests per consumer per UTC calendar month", Value: "N"},
				{Name: "tier", Short: "graduated step; repeat in order, last UP_TO is inf (replaces price and included units)", Value: "UP_TO:PRICE", Repeatable: true},
				{Name: "weight", Short: "count each request on a route as N units; unlisted routes count 1", Value: "METHOD /template=N", Repeatable: true},
				{Name: "tool-weight", Short: "count each call of an MCP tool as N units", Value: "TOOL=N", Repeatable: true},
				{Name: "model-price", Short: "override the unit price for a model on a flat app meter", Value: "MODEL=MILLICENTS", Repeatable: true},
				{Name: "plan", Short: "add the price to a consumer plan instead of the app default", Value: "NAME"},
				{Name: "effective-from", Short: "UTC minute the price starts (default next minute)", Value: "RFC3339"},
				{Name: "unit", Short: "what the price is per: request, compute_second or response_megabyte (rounded per consumer minute), or app:<meter> for units the app reports in Gregale-Usage; cards of different units price side by side", Value: "UNIT"},
				{Name: "tier-mode", Short: "how tiers price a month: graduated (each unit at its step) or volume (every unit at the step the month reaches)", Value: "MODE", ClosedSet: []string{"graduated", "volume"}},
				{Name: "base-fee-millicents", Short: "fixed charge per consumer per UTC month, billed by the month's statement", Value: "N"},
				{Name: "minimum-millicents", Short: "minimum usage charge per consumer per UTC month; the statement tops up the difference", Value: "N"},
				{Name: "prorate-monthly-fees", Short: "scale the fee and minimum in a consumer's first month to the share of it left after the consumer was created"},
			}, Examples: []string{"gregale api consumer rate-card create my-api --currency EUR --price-millicents 50 --unit compute_second", "gregale api consumer rate-card create my-api --currency EUR --tier 1000:100 --tier inf:60 --tier-mode volume", "gregale api consumer rate-card create my-api --currency EUR --price-millicents 50 --included-units 100000 --base-fee-millicents 4900000", "gregale api consumer rate-card create my-api --currency EUR --price-millicents 1 --unit app:output_tokens"}},
			{Name: "statements", Short: "List a consumer's usage statements and revisions", Positionals: []string{"<slug>", "<consumer-id>"}},
			{Name: "statement-draft", Short: "Snapshot a period, or draft an adjustment for late usage", Positionals: []string{"<slug>", "<consumer-id>"}, Flags: []cliFlag{
				{Name: "month", Short: "calendar month", Value: "YYYY-MM"},
				{Name: "period-start", Short: "period start (UTC minute)", Value: "RFC3339"},
				{Name: "period-end", Short: "exclusive period end (UTC minute)", Value: "RFC3339"},
				{Name: "waiver-file", Short: "JSON approval for exact unpriced model units on a held draft", Value: "FILE"},
			}},
			{Name: "statement-show", Short: "Show one statement revision", Positionals: []string{"<slug>", "<consumer-id>", "<statement-id>"}},
			{Name: "statement-finalize", Short: "Freeze a fully priced draft revision", Positionals: []string{"<slug>", "<consumer-id>", "<statement-id>"}},
			{Name: "statement-handoff", Short: "Record your invoice reference for a finalized revision", Positionals: []string{"<slug>", "<consumer-id>", "<statement-id>"}, Flags: []cliFlag{
				{Name: "invoice-id", Short: "your billing system's invoice reference", Value: "ID", Req: true},
			}},
			{Name: "statement-export", Short: "Invoice a finalized revision in Stripe, Paddle or Lago", Notes: []string{"Records the invoice as the revision's handoff."}, Positionals: []string{"<slug>", "<consumer-id>", "<statement-id>"}, Flags: []cliFlag{
				{Name: "customer", Short: "provider customer: Stripe cus_…, Paddle ctm_… or Lago external ID (default: the consumer's external_ref when it is one)", Value: "ID"},
				{Name: "provider", Short: "billing provider (default stripe)", Value: "PROVIDER", ClosedSet: []string{"stripe", "paddle", "lago"}},
			}},
			{Name: "plans", Short: "List an app's consumer plans", Positionals: []string{"<slug>"}},
			{Name: "plan-create", Short: "Create a consumer plan with request limits", Positionals: []string{"<slug>"}, Flags: []cliFlag{
				{Name: "name", Short: "plan name (lowercase letters, digits, hyphens)", Value: "NAME", Req: true},
				{Name: "max-requests-per-minute", Short: "requests per consumer per minute; 0 is unlimited", Value: "N"},
				{Name: "max-units-per-month", Short: "weighted units per consumer per UTC month; 0 is unlimited", Value: "N"},
				{Name: "alert-at", Short: "percentages of the monthly limit that fire consumer.usage_threshold webhooks; none clears", Value: "80,100"},
				{Name: "route-limit", Short: "per-consumer cap on one route; =none removes it", Value: "\"METHOD /template=100/minute,5000/month\"", Repeatable: true},
				{Name: "tool-limit", Short: "per-consumer cap on one MCP tool; =none removes it", Value: "TOOL=1000/month", Repeatable: true},
			}},
			{Name: "plan-update", Short: "Change a plan's limits (applied within 15 seconds)", Positionals: []string{"<slug>"}, Flags: []cliFlag{
				{Name: "plan", Short: "plan name", Value: "NAME", Req: true},
				{Name: "max-requests-per-minute", Short: "requests per consumer per minute; 0 is unlimited", Value: "N"},
				{Name: "max-units-per-month", Short: "weighted units per consumer per UTC month; 0 is unlimited", Value: "N"},
				{Name: "alert-at", Short: "percentages of the monthly limit that fire consumer.usage_threshold webhooks; none clears", Value: "80,100"},
				{Name: "route-limit", Short: "per-consumer cap on one route; =none removes it", Value: "\"METHOD /template=100/minute,5000/month\"", Repeatable: true},
				{Name: "tool-limit", Short: "per-consumer cap on one MCP tool; =none removes it", Value: "TOOL=1000/month", Repeatable: true},
			}},
			{Name: "set-plan", Short: "Move a consumer onto a plan from a minute", Positionals: []string{"<slug>", "<consumer-id>"}, Flags: []cliFlag{
				{Name: "plan", Short: "plan name; use default for the app default plan", Value: "NAME", Req: true},
				{Name: "effective-from", Short: "UTC minute the plan takes effect (default next minute)", Value: "RFC3339"},
			}},
			{Name: "plan-history", Short: "List a consumer's plan assignments", Positionals: []string{"<slug>", "<consumer-id>"}},
			{Name: "usage-alerts", Short: "List the plan usage alerts a consumer crossed", Positionals: []string{"<slug>", "<consumer-id>"}},
			{Name: "credits", Short: "List a consumer's prepaid credit grants and usable balance", Positionals: []string{"<slug>", "<consumer-id>"}},
			{Name: "credit-grant", Short: "Grant prepaid credit that finalized statements draw down", Positionals: []string{"<slug>", "<consumer-id>"}, Flags: []cliFlag{
				{Name: "currency", Short: "ISO-4217 currency of the credit, e.g. EUR", Value: "CODE", Req: true},
				{Name: "amount-millicents", Short: "credit in millicents; 100000 = 1.00", Value: "N", Req: true},
				{Name: "expires", Short: "when unused credit expires, RFC3339", Value: "TIME"},
				{Name: "note", Short: "note shown with the credit", Value: "TEXT"},
			}, Examples: []string{"gregale api consumer credit grant my-api CONSUMER_ID --currency EUR --amount-millicents 5000000 --note \"Starter pack\""}},
			{Name: "credit-void", Short: "Void what is left of a credit grant", Positionals: []string{"<slug>", "<consumer-id>", "<credit-id>"}},
			{Name: "spend-cap", Short: "Show a consumer's monthly spend cap and whether it is reached", Positionals: []string{"<slug>", "<consumer-id>"}},
			{Name: "spend-cap-set", Short: "Refuse a consumer's requests once their monthly amount passes a cap", Notes: []string{"The amount is what is due after credit."}, Positionals: []string{"<slug>", "<consumer-id>"}, Flags: []cliFlag{
				{Name: "currency", Short: "ISO-4217 currency of the cap, e.g. EUR", Value: "CODE", Req: true},
				{Name: "monthly-cap-millicents", Short: "cap in millicents; 0 allows prepaid usage only", Value: "N", Req: true},
			}, Examples: []string{"gregale api consumer spend-cap set my-api CONSUMER_ID --currency EUR --monthly-cap-millicents 0"}},
			{Name: "spend-cap-delete", Short: "Remove a consumer's spend cap", Positionals: []string{"<slug>", "<consumer-id>"}},
			{Name: "trial", Short: "Show a consumer's free trial", Positionals: []string{"<slug>", "<consumer-id>"}},
			{Name: "trial-set", Short: "Start a consumer's free trial, or move the end of a running one", Notes: []string{"A trial starts at the next minute; each consumer gets one."}, Positionals: []string{"<slug>", "<consumer-id>"}, Flags: []cliFlag{
				{Name: "days", Short: "trial length from its start", Value: "N"},
				{Name: "ends-at", Short: "trial end (UTC minute, not in the past)", Value: "RFC3339"},
			}, Examples: []string{"gregale api consumer trial set my-api CONSUMER_ID --days 14"}},
			{Name: "trial-end", Short: "End a consumer's running trial at the next minute", Positionals: []string{"<slug>", "<consumer-id>"}},
			{Name: "billing-policy", Short: "Show the app's overdue-invoice rule", Positionals: []string{"<slug>"}},
			{Name: "billing-policy-set", Short: "Refuse consumers with invoices overdue by some days", Notes: []string{"Counts days after the exported invoice's due date."}, Positionals: []string{"<slug>"}, Flags: []cliFlag{
				{Name: "block-overdue-after-days", Short: "days past the due date before the gateway answers 402 (0 blocks at once)", Value: "N", Req: true},
			}, Examples: []string{"gregale api consumer billing-policy set my-api --block-overdue-after-days 14"}},
			{Name: "billing-policy-delete", Short: "Stop blocking consumers for overdue invoices", Notes: []string{"Holds lift within minutes."}, Positionals: []string{"<slug>"}},
			{Name: "overdue-holds", Short: "List consumers the gateway refuses because of an overdue invoice", Positionals: []string{"<slug>"}},
			{Name: "signup", Short: "Show the app's self-service sign-up settings and page URL", Positionals: []string{"<slug>"}},
			{Name: "signup-set", Short: "Let customers sign up themselves and get a key", Notes: []string{"Customers save a card with Stripe while they sign up."}, Positionals: []string{"<slug>"}, Flags: []cliFlag{
				{Name: "display-name", Short: "name the sign-up page shows", Value: "TEXT", Req: true},
				{Name: "plans", Short: "comma-separated plan names customers choose from (default: the app default plan)", Value: "NAMES"},
				{Name: "key-scopes", Short: "scopes of the key a customer gets (default write,billing)", Value: "SCOPES"},
				{Name: "terms-url", Short: "https URL customers accept before signing up", Value: "URL"},
				{Name: "return-url", Short: "https URL the page links to after showing the key", Value: "URL"},
				{Name: "trial-days", Short: "free trial for each new customer", Value: "N"},
				{Name: "daily-limit", Short: "sign-ups per UTC day (default 100, at most 1000)", Value: "N"},
				{Name: "disabled", Short: "keep the settings but stop taking sign-ups"},
				{Name: "customer-plan-changes", Short: "let customers switch between the offered plans with their own key"},
				{Name: "customer-closing", Short: "let customers close their account with their own key"},
				{Name: "free-plan", Short: "offered plan that charges nothing; joining it needs no card", Value: "NAME"},
				{Name: "oauth-consumers", Short: "people signed in through the app's MCP oauth-proxy issuer become consumers on --free-plan"},
				{Name: "account-tools", Short: "add account_usage and account_plans tools to the MCP server for --oauth-consumers callers"},
			}, Examples: []string{"gregale api consumer signup set my-api --display-name \"Weather API\" --plans pro --trial-days 14",
				"gregale api consumer signup set my-mcp --display-name \"Search tools\" --plans free,pro --free-plan free --oauth-consumers --customer-plan-changes"}},
			{Name: "signup-delete", Short: "Turn sign-up off; pending sign-ups can no longer complete", Positionals: []string{"<slug>"}},
			{Name: "signups", Short: "List the app's latest sign-ups", Positionals: []string{"<slug>"}},
			{Name: "identities", Short: "List MCP OAuth sign-ins and the consumers they bill to", Positionals: []string{"<slug>"}},
			{Name: "identity-delete", Short: "Unlink an MCP OAuth sign-in so it can link to another key",
				Positionals: []string{"<slug>", "<identity-id>"}},
		},
	},
	{
		Name:    "platform-tenants",
		DocSlug: "platform-tenants",
		Short:   "Manage one customer across app consumers and tenant hostnames",
		Subcommands: []cliSub{
			{Name: "list", Short: "List platform customers", Flags: []cliFlag{
				{Name: "limit", Short: "page size (1..100)", Value: "N"},
				{Name: "offset", Short: "page offset", Value: "N"},
			}},
			{Name: "add", Short: "Register a customer by external reference", Flags: []cliFlag{
				{Name: "external-ref", Short: "stable customer reference", Value: "REF", Req: true},
				{Name: "name", Short: "customer display name", Value: "TEXT", Req: true},
			}},
			{Name: "apply", Short: "Preview or apply an onboarding bundle", Flags: []cliFlag{
				{Name: "file", Short: "JSON onboarding bundle", Value: "path"},
				{Name: "dry-run", Short: "Preview without changes"},
			}},
			{Name: "credentials-list", Short: "List metadata for a customer's cross-app keys", Flags: []cliFlag{
				{Name: "id", Short: "platform tenant UUID", Value: "UUID", Req: true},
				{Name: "limit", Short: "page size (1..100)", Value: "number"},
				{Name: "offset", Short: "page offset", Value: "number"},
			}},
			{Name: "credentials-apply", Short: "Preview or apply hash-only key issuance and rotation", Flags: []cliFlag{
				{Name: "id", Short: "platform tenant UUID", Value: "UUID", Req: true},
				{Name: "file", Short: "hash-only credential bundle", Value: "path", Req: true},
				{Name: "dry-run", Short: "preview without changes"},
			}},
			{Name: "info", Short: "Show linked consumers and surfaces", Flags: []cliFlag{platformTenantIDFlag}},
			{Name: "activation", Short: "Show or wait for customer hostname activation", Flags: []cliFlag{
				{Name: "id", Short: "platform tenant UUID", Value: "UUID", Req: true},
				{Name: "wait", Short: "poll until all surfaces are ready"},
				{Name: "timeout", Short: "maximum wait (default 10m)", Value: "duration"},
			}},
			{Name: "link-consumer", Short: "Attach an existing app consumer", Flags: []cliFlag{
				platformTenantIDFlag,
				{Name: "consumer-id", Short: "existing app consumer UUID", Value: "UUID", Req: true},
			}},
			{Name: "link-surface", Short: "Attach an existing tenant surface", Flags: []cliFlag{
				platformTenantIDFlag,
				{Name: "surface-id", Short: "existing tenant surface UUID", Value: "UUID", Req: true},
			}},
			{Name: "usage", Short: "Show cross-app raw usage", Flags: []cliFlag{
				platformTenantIDFlag,
				{Name: "since", Short: "usage window start (RFC3339)", Value: "RFC3339"},
				{Name: "until", Short: "usage window end (RFC3339)", Value: "RFC3339"},
			}},
			{Name: "activity", Short: "Show recent request activity across linked apps", Flags: []cliFlag{
				platformTenantIDFlag,
				{Name: "since", Short: "lookback (e.g. 24h)", Value: "DURATION"},
				{Name: "app-id", Short: "filter to one linked app UUID", Value: "UUID"},
				{Name: "status", Short: "filter to one HTTP status (100..599)", Value: "N"},
				{Name: "cursor", Short: "opaque next-page cursor", Value: "CURSOR"},
				{Name: "limit", Short: "page size (1..200)", Value: "N"},
			}},
			{Name: "suspend", Short: "Stop linked credentials and hostnames", Flags: []cliFlag{platformTenantIDFlag}},
			{Name: "resume", Short: "Restore linked credentials and hostnames", Flags: []cliFlag{platformTenantIDFlag}},
			{Name: "rate-cards", Short: "List a customer's cross-app price versions", Flags: []cliFlag{platformTenantIDFlag}},
			{Name: "rate-card-create", Short: "Add a customer-wide per-request price version", Flags: []cliFlag{
				platformTenantIDFlag,
				{Name: "currency", Short: "ISO-4217 currency", Value: "CODE", Req: true},
				{Name: "price-millicents", Short: "price per request; 100000 = 1.00", Value: "N", Req: true},
				{Name: "included-units", Short: "free requests per tenant per UTC calendar month across all apps", Value: "N"},
				{Name: "tier", Short: "graduated step counted per tenant per UTC month; repeat in order, last UP_TO is inf (replaces price and included units)", Value: "UP_TO:PRICE", Repeatable: true},
				{Name: "weight", Short: "units per request on a route, including surface and JWT-rule requests; repeat per route, unlisted routes count 1 (statements then cover calendar months)", Value: "\"METHOD /template=N\"", Repeatable: true},
				{Name: "effective-from", Short: "UTC minute the price starts (default next minute)", Value: "RFC3339"},
				{Name: "unit", Short: "what the price is per: request, compute_second or response_megabyte (rounded per subject minute), or app:<meter> for units the app reports in Gregale-Usage; cards of different units price side by side", Value: "UNIT"},
				{Name: "base-fee-millicents", Short: "fixed charge per tenant per UTC month, billed by the month's statement", Value: "N"},
				{Name: "minimum-millicents", Short: "minimum usage charge per tenant per UTC month; the statement tops up the difference", Value: "N"},
				{Name: "prorate-monthly-fees", Short: "scale the fee and minimum in a tenant's first month to the share of it left after the tenant was created"},
				{Name: "tier-mode", Short: "how tiers price a month: graduated (each unit at its step) or volume (every unit at the step the month reaches)", Value: "MODE", ClosedSet: []string{"graduated", "volume"}},
			}},
			{Name: "statements", Short: "List a period's cross-app statement revisions", Flags: []cliFlag{
				platformTenantIDFlag,
				{Name: "month", Short: "calendar month", Value: "YYYY-MM"},
				{Name: "period-start", Short: "period start (UTC minute)", Value: "RFC3339"},
				{Name: "period-end", Short: "exclusive period end (UTC minute)", Value: "RFC3339"},
			}},
			{Name: "statement-draft", Short: "Snapshot a period, or draft an adjustment for late usage", Flags: []cliFlag{
				platformTenantIDFlag,
				{Name: "month", Short: "calendar month", Value: "YYYY-MM"},
				{Name: "period-start", Short: "period start (UTC minute)", Value: "RFC3339"},
				{Name: "period-end", Short: "exclusive period end (UTC minute)", Value: "RFC3339"},
			}},
			{Name: "statement-show", Short: "Show one statement revision", Flags: []cliFlag{platformTenantIDFlag, platformTenantStatementIDFlag}},
			{Name: "statement-finalize", Short: "Freeze a fully priced draft revision", Flags: []cliFlag{platformTenantIDFlag, platformTenantStatementIDFlag}},
			{Name: "statement-handoff", Short: "Record your invoice reference for a finalized revision", Flags: []cliFlag{
				platformTenantIDFlag, platformTenantStatementIDFlag,
				{Name: "invoice-id", Short: "your billing system's invoice reference", Value: "ID", Req: true},
			}},
			{Name: "statement-export", Short: "Invoice a finalized revision in Stripe, Paddle or Lago", Notes: []string{"Records the invoice as the revision's handoff."}, Flags: []cliFlag{
				platformTenantIDFlag, platformTenantStatementIDFlag,
				{Name: "customer", Short: "provider customer: Stripe cus_…, Paddle ctm_… or Lago external ID (default: the tenant's external_ref when it is one)", Value: "ID"},
				{Name: "provider", Short: "billing provider (default stripe)", Value: "PROVIDER", ClosedSet: []string{"stripe", "paddle", "lago"}},
			}},
			{Name: "plans", Short: "List tenant plans: reusable price and request-budget bundles"},
			{Name: "plan-create", Short: "Create a tenant plan", Flags: []cliFlag{
				{Name: "name", Short: "plan name (lowercase letters, digits, hyphens)", Value: "NAME", Req: true},
				{Name: "currency", Short: "ISO-4217 currency (default EUR)", Value: "CODE"},
				{Name: "price-millicents", Short: "price per request unit; 100000 = 1.00", Value: "N"},
				{Name: "included-units", Short: "free units per tenant per UTC calendar month", Value: "N"},
				{Name: "tier", Short: "graduated step; repeat in order, last UP_TO is inf", Value: "UP_TO:PRICE", Repeatable: true},
				{Name: "weight", Short: "units per request on a route; repeat per route", Value: "\"METHOD /template=N\"", Repeatable: true},
				{Name: "max-requests-per-minute", Short: "request budget per minute the plan sets (with --max-requests-per-day)", Value: "N"},
				{Name: "max-requests-per-day", Short: "request budget per day the plan sets (with --max-requests-per-minute)", Value: "N"},
				{Name: "unit", Short: "what the price is per: request, compute_second or response_megabyte (rounded per subject minute), or app:<meter> for units the app reports in Gregale-Usage; cards of different units price side by side", Value: "UNIT"},
				{Name: "base-fee-millicents", Short: "fixed charge per tenant per UTC month, billed by the month's statement", Value: "N"},
				{Name: "minimum-millicents", Short: "minimum usage charge per tenant per UTC month; the statement tops up the difference", Value: "N"},
				{Name: "prorate-monthly-fees", Short: "scale the fee and minimum in a tenant's first month to the share of it left after the tenant was created"},
				{Name: "tier-mode", Short: "how tiers price a month: graduated (each unit at its step) or volume (every unit at the step the month reaches)", Value: "MODE", ClosedSet: []string{"graduated", "volume"}},
			}, Examples: []string{"gregale api tenant plan create --name growth --currency EUR --price-millicents 20 --weight \"POST /generate=5\" --max-requests-per-minute 600 --max-requests-per-day 100000"}},
			{Name: "plan-update", Short: "Change a tenant plan; omitted flags keep their value", Notes: []string{"Tenants get the change when the plan is assigned again."}, Flags: []cliFlag{
				{Name: "plan", Short: "plan to change", Value: "NAME", Req: true},
				{Name: "name", Short: "new plan name", Value: "NAME"},
				{Name: "currency", Short: "ISO-4217 currency", Value: "CODE"},
				{Name: "price-millicents", Short: "price per request unit; 100000 = 1.00", Value: "N"},
				{Name: "included-units", Short: "free units per tenant per UTC calendar month", Value: "N"},
				{Name: "tier", Short: "graduated step; repeat in order, last UP_TO is inf", Value: "UP_TO:PRICE", Repeatable: true},
				{Name: "weight", Short: "units per request on a route; repeat per route", Value: "\"METHOD /template=N\"", Repeatable: true},
				{Name: "max-requests-per-minute", Short: "request budget per minute (with --max-requests-per-day)", Value: "N"},
				{Name: "max-requests-per-day", Short: "request budget per day (with --max-requests-per-minute)", Value: "N"},
				{Name: "unit", Short: "what the price is per: request, compute_second or response_megabyte (rounded per subject minute), or app:<meter> for units the app reports in Gregale-Usage; cards of different units price side by side", Value: "UNIT"},
				{Name: "base-fee-millicents", Short: "fixed charge per tenant per UTC month, billed by the month's statement", Value: "N"},
				{Name: "minimum-millicents", Short: "minimum usage charge per tenant per UTC month; the statement tops up the difference", Value: "N"},
				{Name: "prorate-monthly-fees", Short: "scale the fee and minimum in a tenant's first month to the share of it left after the tenant was created"},
				{Name: "tier-mode", Short: "how tiers price a month: graduated (each unit at its step) or volume (every unit at the step the month reaches)", Value: "MODE", ClosedSet: []string{"graduated", "volume"}},
			}},
			{Name: "set-plan", Short: "Move a tenant onto a plan", Notes: []string{"Its rate card applies from the next minute, with free cards for its other priced units and its request budget at once."}, Flags: []cliFlag{
				platformTenantIDFlag,
				{Name: "plan", Short: "tenant plan name", Value: "NAME", Req: true},
			}},
			{Name: "plan-history", Short: "List a tenant's plan assignments, newest first", Flags: []cliFlag{platformTenantIDFlag}},
			{Name: "trial", Short: "Show a tenant's free trial", Flags: []cliFlag{platformTenantIDFlag}},
			{Name: "trial-set", Short: "Start a tenant's free trial, or move the end of a running one", Notes: []string{"A trial starts at the next minute; each tenant gets one."}, Flags: []cliFlag{
				platformTenantIDFlag,
				{Name: "days", Short: "trial length from its start", Value: "N"},
				{Name: "ends-at", Short: "trial end (UTC minute, not in the past)", Value: "RFC3339"},
			}, Examples: []string{"gregale api tenant trial set --id TENANT_ID --days 30"}},
			{Name: "trial-end", Short: "End a tenant's running trial at the next minute", Flags: []cliFlag{platformTenantIDFlag}},
			{Name: "billing-policy", Short: "Show the account's overdue-invoice rule for tenants"},
			{Name: "billing-policy-set", Short: "Refuse tenants with invoices overdue by some days", Notes: []string{"Counts days after the exported invoice's due date."}, Flags: []cliFlag{
				{Name: "block-overdue-after-days", Short: "days past the due date before the gateway answers 402 (0 blocks at once)", Value: "N", Req: true},
			}, Examples: []string{"gregale api tenant billing-policy set --block-overdue-after-days 14"}},
			{Name: "billing-policy-delete", Short: "Stop blocking tenants for overdue invoices; holds lift within minutes"},
			{Name: "overdue-holds", Short: "List tenants the gateway refuses because of an overdue invoice"},
			{Name: "credits", Short: "List a tenant's prepaid credit grants and usable balance", Flags: []cliFlag{platformTenantIDFlag}},
			{Name: "credit-grant", Short: "Grant a tenant prepaid credit that its finalized statements draw down", Flags: []cliFlag{
				platformTenantIDFlag,
				{Name: "currency", Short: "ISO-4217 currency of the credit, e.g. EUR", Value: "CODE", Req: true},
				{Name: "amount-millicents", Short: "credit in millicents; 100000 = 1.00", Value: "N", Req: true},
				{Name: "expires", Short: "when unused credit expires, RFC3339", Value: "TIME"},
				{Name: "note", Short: "note shown with the credit", Value: "TEXT"},
			}, Examples: []string{"gregale api tenant credit grant --id TENANT_ID --currency USD --amount-millicents 5000000"}},
			{Name: "credit-void", Short: "Void what is left of a tenant credit grant", Flags: []cliFlag{
				platformTenantIDFlag,
				{Name: "credit-id", Short: "credit grant UUID", Value: "UUID", Req: true},
			}},
			{Name: "spend-cap", Short: "Show a tenant's monthly spend cap and whether it is reached", Flags: []cliFlag{platformTenantIDFlag}},
			{Name: "spend-cap-set", Short: "Refuse a tenant's requests once their monthly usage passes a cap", Notes: []string{"Usage is counted after credit."}, Flags: []cliFlag{
				platformTenantIDFlag,
				{Name: "currency", Short: "ISO-4217 currency of the cap, e.g. EUR", Value: "CODE", Req: true},
				{Name: "monthly-cap-millicents", Short: "cap in millicents; 0 allows prepaid usage only", Value: "N", Req: true},
			}, Examples: []string{"gregale api tenant spend-cap set --id TENANT_ID --currency USD --monthly-cap-millicents 20000000"}},
			{Name: "spend-cap-delete", Short: "Remove a tenant's spend cap", Flags: []cliFlag{platformTenantIDFlag}},
		},
	},
	{
		Name:    "edge-rule-lists",
		DocSlug: "edge-rules",
		Short:   "Manage reusable IP, country, host and text lists for edge rules",
		Subcommands: []cliSub{
			{Name: subList, Short: "List the account's edge-rule lists"},
			{Name: subGet, Short: "Show one list with its items", Positionals: []string{"<name>"}},
			{Name: subCreate, Short: "Create a list", Positionals: []string{"<name>"}, Examples: []string{
				"gregale edge rule-list create office-ips --kind ip --item 203.0.113.0/24 --item 2001:db8::1",
				"gregale edge rule-list create blocked --kind country --items-file countries.txt",
				`gregale edge rule create --app my-api --kind throttle --match-host api.example.com --throttle-requests-per-second 5 --throttle-burst 10 --match '{"not":{"field":"client_ip","op":"in_list","list":"office-ips"}}'`,
			}, Flags: []cliFlag{
				{Name: "kind", Short: "list kind", Value: "KIND", Req: true, ClosedSet: []string{"ip", "country", "host", "string", "asn"}},
				{Name: "item", Short: "list item (repeat)", Value: "VALUE"},
				{Name: "items-file", Short: "file with one item per line (# comments allowed), or - for stdin", Value: "path|-"},
				{Name: "description", Short: "free-text description", Value: "TEXT"},
			}},
			{Name: subUpdate, Short: "Edit a list; referencing rules pick up the change within seconds", Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "add", Short: "item to add (repeat)", Value: "VALUE"},
				{Name: "remove", Short: "item to remove (repeat)", Value: "VALUE"},
				{Name: "replace-file", Short: "replace every item from a file, or - for stdin", Value: "path|-"},
				{Name: "description", Short: "new description", Value: "TEXT"},
			}},
			{Name: subRm, Short: "Delete a list no rule references", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "yes", Short: "accepted for consistency with edge rule delete; does not prompt", Bool: true}}},
		},
	},
	{
		Name:    "edge-rules",
		DocSlug: "edge-rules",
		Short:   "Route, rewrite, protect or rate-limit an app's requests at the edge",
		Subcommands: []cliSub{
			{Name: subList, Short: "List edge rules", Flags: []cliFlag{
				{Name: "app", Short: "filter to a single app slug", Value: "slug"},
				{Name: "kind", Short: "filter to a single kind", ClosedSet: edgeRuleKindVocab},
			}},
			{Name: "summary", Short: "Show what the edge rejected for an app", Notes: []string{"Includes pre-auth blocks, validation failures and gate rejections by status."}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Value: "slug", Req: true},
				{Name: "range", Short: "time window (default 1h)", Value: "WINDOW", ClosedSet: appmetrics.Ranges()},
			}},
			{Name: "attack-mode", Short: "Switch attack mode on, off, or show it", Notes: []string{
				"Attack mode challenges every visitor to the app for a while (15m to 24h); clients that are not browsers need a verified API key or JWT.",
			}, Positionals: []string{"[on|off|status]"}, Examples: []string{
				"gregale edge rule attack-mode set on --app my-api --for 1h",
				"gregale edge rule attack-mode set --app my-api",
				"gregale edge rule attack-mode set off --app my-api",
			}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project context)", Value: "slug"},
				{Name: "for", Short: "with on: how long attack mode stays on (default 1h, 15m to 24h)", Value: "DURATION"},
			}},
			{Name: "trace", Short: "Simulate composed edge-rule outcomes and request policies", Notes: []string{"Covers budget, throttle, retry, circuit-breaker and async-route policy. --config loads reusable JSON scenarios; see the edge-rule-trace docs."}, Flags: []cliFlag{
				{Name: "config", Short: "load a versioned JSON scenario (headers array; body or body_base64); - reads stdin and is exclusive with request flags", Value: "file|-"},
				{Name: "app", Short: "app slug (required unless --config is used)", Value: "slug"},
				{Name: "url", Short: "absolute HTTP(S) request URL (required unless --config or --path is used)", Value: "URL"},
				{Name: "path", Short: "request path (and query) on the app's own URL, instead of --url", Value: "/path"},
				{Name: "method", Short: "request method (default GET)", Value: "method"},
				{Name: "client-ip", Short: "simulated client IP for kind=ip rules", Value: "IP"},
				{Name: "country", Short: "simulated ISO alpha-2 country for kind=geo rules", Value: "CC"},
				{Name: "asn", Short: "simulated client autonomous system for asn conditions (e.g. AS13335)", Value: "AS"},
				{Name: "verified-bot", Short: "simulate a client IP that passes crawler verification (verified_bot = the crawler the User-Agent claims)", Bool: true},
				{Name: "verified-ai-crawler", Short: "simulate a client IP inside the published ranges of the AI crawler the User-Agent claims (verified_ai_crawler)", Bool: true},
				{Name: "header", Short: "simulated request header; repeat for multiple values", Value: "Name:Value"},
				{Name: "body-file", Short: "request body file or - for stdin (max 1 MiB; contents are withheld)", Value: "path|-"},
				{Name: "proposal", Short: "compare against a proposed change: JSON {add,update,remove} file or - for stdin", Value: "file|-"},
				{Name: "add-rule", Short: "compare against adding this rule (create-request JSON or @file; repeat)", Value: "JSON|@FILE"},
				{Name: "remove-rule", Short: "compare against removing this rule id (repeat)", Value: "ID"},
			}, Examples: []string{
				`gregale edge rule trace --app my-api --url https://api.example.com/admin --add-rule '{"kind":"maintenance","match_host":"api.example.com","match_path":"/admin/*","action":{"maintenance":{"message":"migrating"}}}'`,
			}},
			{Name: subCreate, Short: "Add an edge rule", Examples: []string{
				"gregale edge rule create --app my-api --kind throttle --match-host my-api.gregale.app --match-path /search --throttle-requests-per-second 5 --throttle-burst 10",
				"gregale edge rule create --app my-api --kind throttle --match-host my-api.gregale.app --match-path /login --throttle-requests-per-second 0.1 --throttle-burst 5 --throttle-key-by composite --throttle-key-field ip --throttle-key-field header:x-username --throttle-count-status 401",
				"gregale edge rule create --app my-api --kind redirect --match-host my-api.gregale.app --match-path /old --redirect-status 308 --redirect-to https://my-api.gregale.app/new",
				"gregale edge rule create --app my-api --kind cache --match-host my-api.gregale.app --match-path /catalog --cache-max-age-seconds 60",
				`gregale edge rule create --app my-site --kind challenge --match-host @app --match-path '/*' --match '{"field":"verified_bot","op":"missing"}'`,
				"gregale edge rule create --app my-api --kind budget --match-host my-api.gregale.app --match-path /reports --budget-ms 20000",
				"gregale edge rule create --app my-api --kind validate --match-host api.example.com --validate-schema @schema.json --validate-content-type application/json --validate-mode block",
				"cat schema.json | gregale edge rule create --app my-api --kind validate --match-host api.example.com --validate-schema -",
				`gregale edge rule create --app my-api --kind validate --match-host api.example.com --match-path '/users/?*' --match-method GET --validate-path-template '/users/{id}' --validate-path-schema '{"type":"object","properties":{"id":{"type":"integer"}},"required":["id"]}' --validate-query-schema @query.json`,
			}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Value: "slug", Req: true},
				{Name: "kind", Short: "rule kind", Value: "KIND", Req: true, ClosedSet: edgeRuleKindVocab},
				{Name: "match-host", Short: "host to match; @app covers every host the app serves", Value: "HOST", Req: true},
				{Name: "match-path", Short: "path glob to match (default / covers only the root, except /** for waf and challenge; /** covers every path)", Value: "PATH"},
				{Name: "match-method", Short: "HTTP method to match (repeat for multiple)", Value: "METHOD"},
				{Name: "match-header", Short: "exact request header selector (repeat)", Value: "Name=Value"},
				{Name: "priority", Short: "match priority; lower wins (default 100)", Value: "N"},
				{Name: "enabled", Short: "whether the rule is enabled (default true)", Bool: true, ClosedSet: []string{"true", "false"}},
				{Name: "throttle-requests-per-second", Short: "kind=throttle: refill rate in requests per second", Value: "RPS"},
				{Name: "throttle-burst", Short: "kind=throttle: token-bucket burst", Value: "N"},
				{Name: "throttle-key-by", Short: "kind=throttle: bucket key (none|api_key|consumer_id|jwt_subject|jwt_claim|country|ip|composite)", Value: "KEY"},
				{Name: "redirect-status", Short: "kind=redirect: 301|302|307|308", Value: "CODE"},
				{Name: "redirect-to", Short: "kind=redirect: Location URL", Value: "URL"},
				{Name: "template", Short: "kind=redirect|headers: expand ${name} request values (host, path, query, client_ip, country, asn, header:<name>, …)", Bool: true},
				{Name: "rewrite-from", Short: "kind=rewrite: from path", Value: "PATH"},
				{Name: "rewrite-to", Short: "kind=rewrite: to path", Value: "PATH"},
				{Name: "route-target-slug", Short: "kind=route: target app slug", Value: "slug"},
				{Name: "cache-max-age-seconds", Short: "kind=cache: fresh window (default 60; max 3600)", Value: "N"},
				{Name: "cache-stale-while-revalidate-seconds", Short: "kind=cache: serve stale during a background refresh (max 300)", Value: "N"},
				{Name: "budget-ms", Short: "kind=budget: execution budget in ms (at most the plan ceiling: 30 s Free, 60 s Hobby, 5 min Pro, 15 min Scale)", Value: "MS"},
				{Name: "retry-max-attempts", Short: "kind=retry: total attempts including the original (default 2; max 3)", Value: "N"},
				{Name: "circuit-failure-threshold", Short: "kind=circuit_breaker: failure ratio that opens the app's instance-health breaker (default 0.5); the highest-priority rule tunes every instance, selectors do not partition it", Value: "RATIO"},
				{Name: "circuit-open-seconds", Short: "kind=circuit_breaker: first open interval (default 5)", Value: "N"},
				{Name: "respond-status", Short: "kind=respond (preview apps only): response status (default 200)", Value: "CODE"},
				{Name: "respond-body", Short: "kind=respond: JSON response body (max 64 KiB)", Value: "JSON"},
				{Name: "ip-allow", Short: "kind=ip: allow CIDR (repeat)", Value: "CIDR"},
				{Name: "ip-deny", Short: "kind=ip: deny CIDR (repeat)", Value: "CIDR"},
				{Name: "geo-allow", Short: "kind=geo: allow ISO country code (repeat)", Value: "CC"},
				{Name: "geo-deny", Short: "kind=geo: deny ISO country code (repeat)", Value: "CC"},
				{Name: "jwt-issuer", Short: "kind=jwt: token issuer", Value: "ISSUER"},
				{Name: "jwt-jwks-url", Short: "kind=jwt: JWKS URL (https)", Value: "URL"},
				{Name: "jwt-auth", Short: "kind=jwt: Auth app whose tokens to require (sets issuer, JWKS URL, audience, ES256 and exp)", Value: "AUTH_APP", Unreleased: true},
				{Name: "on-success-webhook", Short: "success webhook subscription; repeat when updating async policy", Value: "ID"},
				{Name: "on-failure-webhook", Short: "failure webhook subscription; repeat when updating async policy", Value: "ID"},
				{Name: "async-max-attempts", Short: "total attempts (0 = plan default; capped by plan)", Value: "N"},
				{Name: "async-retry-base-seconds", Short: "exponential retry base delay", Value: "N"},
				{Name: "async-retry-max-seconds", Short: "maximum exponential retry delay", Value: "N"},
				{Name: "async-retry-jitter-seconds", Short: "retry jitter fraction (0..1)", Value: "N"},
				{Name: "async-max-age-seconds", Short: "invocation lifetime from acceptance (0 = plan default; capped by plan)", Value: "N"},
				{Name: "waf-mode", Short: "kind=waf: observe (default), warn, or block; warn and block check headers and URL in-path at paranoia level 1", Value: "MODE", ClosedSet: []string{"observe", "warn", "block"}},
				{Name: "waf-paranoia-level", Short: "kind=waf: OWASP CRS paranoia level 1 or 2 (default 1)", Value: "N"},
				{Name: "waf-anomaly-threshold", Short: "kind=waf: anomaly score that counts as a detection, 1..100 (default 5)", Value: "N"},
				{Name: "waf-exclude-rules", Short: "kind=waf: comma-separated CRS rule IDs left out of scoring", Value: "IDS"},
				{Name: "waf-inspect-body-bytes", Short: "kind=waf: request body bytes to inspect, 1..65536 (default 8192)", Value: "BYTES"},
				{Name: "waf-graphql-paths", Short: "kind=waf: comma-separated GraphQL endpoint paths besides /graphql and /api/graphql", Value: "PATHS"},
				{Name: "challenge-difficulty", Short: "kind=challenge: proof-of-work difficulty in leading zero bits, 10..22 (default 16)", Value: "BITS"},
				{Name: "challenge-pass-ttl", Short: "kind=challenge: seconds a solved challenge lets the browser through, 300..86400 (default 3600)", Value: "SECONDS"},
				{Name: "challenge-max-difficulty", Short: "kind=challenge: raise the difficulty up to this many bits, at most 22, while the rule serves far more challenge pages than usual (default: fixed)", Value: "BITS"},
				{Name: "validate-schema", Short: "JSON Schema (inline JSON, @file, or - for stdin; max 64 KiB)", Value: "JSON|@FILE|-"},
				{Name: "validate-mode", Short: "invalid-request behavior (default block)", Value: "MODE", ClosedSet: []string{api.ValidateModeBlock, api.ValidateModeObserve, api.ValidateModeWarn}},
				{Name: "validate-content-type", Short: "accepted application media type (repeat; e.g. application/json)", Value: "TYPE"},
				{Name: "validate-max-body-bytes", Short: "optional body cap in bytes (0 = 25 MiB or the plan cap, whichever is lower)", Value: "N"},
				{Name: "validate-apply-while-streaming", Short: "also validate streaming requests"},
				{Name: "validate-reject-unknown-fields", Short: "reject fields not declared by the schema"},
				{Name: "validate-path-template", Short: "OpenAPI path template for the path schema (match-path must use ?* for each placeholder)", Value: "TEMPLATE"},
				{Name: "validate-path-schema", Short: "object JSON Schema for path parameters (inline JSON, @file, or -)", Value: "JSON|@FILE|-"},
				{Name: "validate-query-schema", Short: "object JSON Schema for query parameters (inline JSON, @file, or -)", Value: "JSON|@FILE|-"},
				{Name: "validate-headers-schema", Short: "object JSON Schema for request headers, lowercase names (inline JSON, @file, or -)", Value: "JSON|@FILE|-"},
				{Name: "cors-allow-credentials", Short: "kind=cors: allow credentials"},
				{Name: "cors-max-age-seconds", Short: "kind=cors: preflight max age", Value: "SECONDS"},
				{Name: "jwt-platform-tenant-external-ref-claim", Short: "kind=jwt: claim containing the platform tenant external reference", Value: "CLAIM"},
				{Name: "limit-max-body-bytes", Short: "kind=limit: buffered body cap (required; 1..25 MiB)", Value: "BYTES"},
				{Name: "limit-max-body-bytes-streaming", Short: "kind=limit: streaming body cap (0 inherits buffered cap)", Value: "BYTES"},
				{Name: "throttle-jwt-claim", Short: "kind=throttle: JWT claim when key-by is jwt_claim", Value: "CLAIM"},
				{Name: "throttle-max-keys-per-rule", Short: "kind=throttle: maximum distinct consumer buckets", Value: "N"},
				{Name: "throttle-missing-key-policy", Short: "kind=throttle: behavior when identity is missing", Value: "POLICY", ClosedSet: []string{"shared", "reject"}},
				{Name: "throttle-key-field", Short: "kind=throttle: composite key field (ip|country|api_key|consumer_id|jwt_subject|jwt_claim|method|path|header:<name>; repeat)", Value: "FIELD"},
				{Name: "throttle-count-status", Short: "kind=throttle: charge the bucket only for responses with this status (repeat)", Value: "CODE"},
				{Name: "cache-stale-if-error-seconds", Short: "kind=cache: serve stale on origin failure (default 300; 0 disables; max 300)", Value: "SECONDS"},
				{Name: "cache-refresh-only-when-awake", Short: "kind=cache: refresh only on a running instance. Requires stale-while-revalidate and stale-if-error 0", Bool: true},
				{Name: "total-deadline-ms", Short: "kind=budget: total deadline from public ingress, including upload, wake and queue", Value: "MS"},
				{Name: "budget-allow-override-header", Short: "kind=budget: header allowed to override the budget", Value: "HEADER"},
				{Name: "retry-allow-non-idempotent", Short: "kind=retry: allow POST/PATCH replay when Idempotency-Key is honored"},
				{Name: "retry-min-remaining-ms", Short: "kind=retry: remaining request budget required before replay", Value: "MS"},
				{Name: "retry-backoff-ms", Short: "kind=retry: delay before replay", Value: "MS"},
				{Name: "retry-budget-percent", Short: "kind=retry: retry budget as percent of originals", Value: "PERCENT"},
				{Name: "retry-budget-min-retries", Short: "kind=retry: minimum retries allowed per window", Value: "N"},
				{Name: "circuit-min-requests", Short: "kind=circuit_breaker: observations before consulting the failure ratio", Value: "N"},
				{Name: "circuit-window-seconds", Short: "kind=circuit_breaker: rolling failure window", Value: "SECONDS"},
				{Name: "circuit-max-open-seconds", Short: "kind=circuit_breaker: maximum open interval", Value: "SECONDS"},
				{Name: "maintenance-retry-after-seconds", Short: "kind=maintenance: Retry-After hint", Value: "SECONDS"},
				{Name: "maintenance-message", Short: "kind=maintenance: operator message", Value: "TEXT"},
				{Name: "match", Short: "match condition ANDed with the selectors (JSON, @file, or -)", Value: "JSON|@FILE|-"},
				{Name: "mode", Short: "enforce (default) or log: a log-mode rule only counts matches", Value: "MODE", ClosedSet: []string{"enforce", "log"}},
				{Name: "penalty-for", Short: "kind=ip|geo|throttle|waf (block): block a client this rule keeps refusing from the whole app for this long (1m to 24h)", Value: "DURATION"},
				{Name: "penalty-after", Short: "with --penalty-for: refusals that box the client (default 1)", Value: "N"},
				{Name: "penalty-within", Short: "with --penalty-for: window the refusals count in (default 1m)", Value: "DURATION"},
				{Name: "cache-methods", Short: "kind=cache: cacheable method (repeatable)", Value: "METHOD", Repeatable: true},
				{Name: "cache-vary-on", Short: "kind=cache: header to vary on (repeatable)", Value: "HEADER", Repeatable: true},
				{Name: "cors-allow-header", Short: "kind=cors: allowed header (repeatable)", Value: "HEADER", Repeatable: true},
				{Name: "cors-allow-method", Short: "kind=cors: allowed method (repeatable)", Value: "METHOD", Repeatable: true},
				{Name: "cors-allow-origin", Short: "kind=cors: allowed origin (repeatable)", Value: "ORIGIN", Repeatable: true},
				{Name: "cors-expose-header", Short: "kind=cors: exposed header (repeatable)", Value: "HEADER", Repeatable: true},
				{Name: "description", Short: "operator-facing description (<=1000 chars)", Value: "TEXT"},
				{Name: "expires-at", Short: "stop applying the rule at this RFC 3339 time", Value: "RFC3339"},
				{Name: "expires-in", Short: "stop applying the rule after this duration (e.g. 2h)", Value: "DURATION"},
				{Name: "headers-request-add", Short: "kind=headers: request header to add (repeatable)", Value: "NAME:VALUE", Repeatable: true},
				{Name: "headers-request-remove", Short: "kind=headers: request header to remove (repeatable)", Value: "NAME", Repeatable: true},
				{Name: "headers-request-set", Short: "kind=headers: request header to set (repeatable)", Value: "NAME:VALUE", Repeatable: true},
				{Name: "headers-response-add", Short: "kind=headers: response header to add (repeatable)", Value: "NAME:VALUE", Repeatable: true},
				{Name: "headers-response-remove", Short: "kind=headers: response header to remove (repeatable)", Value: "NAME", Repeatable: true},
				{Name: "headers-response-set", Short: "kind=headers: response header to set (repeatable)", Value: "NAME:VALUE", Repeatable: true},
				{Name: "jwt-algorithm", Short: "kind=jwt: allowed signing algorithm (repeatable)", Value: "ALG", Repeatable: true},
				{Name: "jwt-audience", Short: "kind=jwt: required audience (repeatable)", Value: "AUDIENCE", Repeatable: true},
				{Name: "jwt-require-exp", Short: "kind=jwt: reject tokens without an exp claim (default true; =false accepts them)"},
				{Name: "jwt-required-claim", Short: "kind=jwt: required claim (repeatable)", Value: "NAME=VALUE", Repeatable: true},
				{Name: "name", Short: "operator-facing rule name (<=100 chars)", Value: "NAME"},
				{Name: "redirect-header", Short: "kind=redirect: extra response header (repeatable)", Value: "NAME:VALUE", Repeatable: true},
			}},
			{Name: subGet, Short: "Show one edge rule", Positionals: []string{"<id>"}},
			{Name: subUpdate, Short: "Update one edge rule", Positionals: []string{"<id>"}, Examples: []string{
				"gregale edge rule update RULE_ID --kind validate --validate-schema @schema.json --validate-mode block",
				"gregale edge rule update RULE_ID --kind validate --validate-mode observe",
			}, Flags: []cliFlag{
				{Name: "app", Short: "app the rule belongs to (optional; checked before updating)", Value: "SLUG"},
				{Name: "match-host", Short: "new host to match; @app covers every host the app serves", Value: "HOST"},
				{Name: "match-path", Short: "new path to match", Value: "PATH"},
				{Name: "match-method", Short: "replacement HTTP method (repeatable)", Value: "METHOD", Repeatable: true},
				{Name: "match-header", Short: "replacement exact request header selector (repeatable)", Value: "NAME=VALUE", Repeatable: true},
				{Name: "clear-match-headers", Short: "remove all request header selectors"},
				{Name: "priority", Short: "new match priority", Value: "N"},
				{Name: "enable", Short: "enable the rule"},
				{Name: "disable", Short: "disable the rule"},
				{Name: "kind", Short: "new action kind (required when changing action flags)", Value: "KIND", ClosedSet: edgeRuleKindVocab},
				{Name: "route-target-slug", Short: "kind=route: target app slug", Value: "SLUG"},
				{Name: "rewrite-from", Short: "kind=rewrite: source path", Value: "PATH"},
				{Name: "rewrite-to", Short: "kind=rewrite: destination path", Value: "PATH"},
				{Name: "redirect-status", Short: "kind=redirect: response status", Value: "CODE"},
				{Name: "redirect-to", Short: "kind=redirect: Location URL", Value: "URL"},
				{Name: "template", Short: "kind=redirect|headers: expand ${name} request values (host, path, query, client_ip, country, asn, header:<name>, …)", Bool: true},
				{Name: "redirect-header", Short: "kind=redirect: extra response header (repeatable)", Value: "NAME:VALUE", Repeatable: true},
				{Name: "headers-request-add", Short: "kind=headers: request header to add (repeatable)", Value: "NAME:VALUE", Repeatable: true},
				{Name: "headers-request-set", Short: "kind=headers: request header to set (repeatable)", Value: "NAME:VALUE", Repeatable: true},
				{Name: "headers-request-remove", Short: "kind=headers: request header to remove (repeatable)", Value: "NAME", Repeatable: true},
				{Name: "headers-response-add", Short: "kind=headers: response header to add (repeatable)", Value: "NAME:VALUE", Repeatable: true},
				{Name: "headers-response-set", Short: "kind=headers: response header to set (repeatable)", Value: "NAME:VALUE", Repeatable: true},
				{Name: "headers-response-remove", Short: "kind=headers: response header to remove (repeatable)", Value: "NAME", Repeatable: true},
				{Name: "cors-allow-origin", Short: "kind=cors: allowed origin (repeatable)", Value: "ORIGIN", Repeatable: true},
				{Name: "cors-allow-method", Short: "kind=cors: allowed method (repeatable)", Value: "METHOD", Repeatable: true},
				{Name: "cors-allow-header", Short: "kind=cors: allowed header (repeatable)", Value: "HEADER", Repeatable: true},
				{Name: "cors-expose-header", Short: "kind=cors: exposed header (repeatable)", Value: "HEADER", Repeatable: true},
				{Name: "cors-allow-credentials", Short: "kind=cors: allow credentials"},
				{Name: "cors-max-age-seconds", Short: "kind=cors: preflight max age", Value: "SECONDS"},
				{Name: "jwt-issuer", Short: "kind=jwt: token issuer", Value: "ISSUER"},
				{Name: "jwt-jwks-url", Short: "kind=jwt: JWKS URL", Value: "URL"},
				{Name: "jwt-audience", Short: "kind=jwt: required audience (repeatable)", Value: "AUDIENCE", Repeatable: true},
				{Name: "jwt-algorithm", Short: "kind=jwt: allowed signing algorithm (repeatable)", Value: "ALG", Repeatable: true},
				{Name: "jwt-required-claim", Short: "kind=jwt: required claim (repeatable)", Value: "NAME=VALUE", Repeatable: true},
				{Name: "jwt-platform-tenant-external-ref-claim", Short: "kind=jwt: claim containing the platform tenant external reference", Value: "CLAIM"},
				{Name: "ip-allow", Short: "kind=ip: allowed CIDR (repeatable)", Value: "CIDR", Repeatable: true},
				{Name: "ip-deny", Short: "kind=ip: denied CIDR (repeatable)", Value: "CIDR", Repeatable: true},
				{Name: "geo-allow", Short: "kind=geo: allowed country code (repeatable)", Value: "CC", Repeatable: true},
				{Name: "geo-deny", Short: "kind=geo: denied country code (repeatable)", Value: "CC", Repeatable: true},
				{Name: "limit-max-body-bytes", Short: "kind=limit: buffered body cap", Value: "BYTES"},
				{Name: "limit-max-body-bytes-streaming", Short: "kind=limit: streaming body cap (0 inherits buffered cap)", Value: "BYTES"},
				{Name: "throttle-requests-per-second", Short: "kind=throttle: refill rate", Value: "RPS"},
				{Name: "throttle-burst", Short: "kind=throttle: token-bucket burst", Value: "N"},
				{Name: "throttle-key-by", Short: "kind=throttle: bucket key", Value: "KEY", ClosedSet: []string{"none", "api_key", "consumer_id", "jwt_subject", "jwt_claim", "country", "ip", "composite"}},
				{Name: "throttle-jwt-claim", Short: "kind=throttle: JWT claim when key-by is jwt_claim", Value: "CLAIM"},
				{Name: "throttle-max-keys-per-rule", Short: "kind=throttle: maximum distinct consumer buckets", Value: "N"},
				{Name: "throttle-missing-key-policy", Short: "kind=throttle: behavior when identity is missing", Value: "POLICY", ClosedSet: []string{"shared", "reject"}},
				{Name: "throttle-key-field", Short: "kind=throttle: composite key field (ip|country|api_key|consumer_id|jwt_subject|jwt_claim|method|path|header:<name>; repeat)", Value: "FIELD"},
				{Name: "throttle-count-status", Short: "kind=throttle: charge the bucket only for responses with this status (repeat)", Value: "CODE"},
				{Name: "cache-max-age-seconds", Short: "kind=cache: fresh window", Value: "SECONDS"},
				{Name: "cache-stale-while-revalidate-seconds", Short: "kind=cache: stale-while-revalidate window", Value: "SECONDS"},
				{Name: "cache-stale-if-error-seconds", Short: "kind=cache: serve stale on origin failure (default 300; 0 disables)", Value: "SECONDS"},
				{Name: "cache-refresh-only-when-awake", Short: "kind=cache: refresh only on a running instance. Requires stale-while-revalidate and stale-if-error 0", Bool: true},
				{Name: "cache-vary-on", Short: "kind=cache: header to vary on (repeatable)", Value: "HEADER", Repeatable: true},
				{Name: "cache-methods", Short: "kind=cache: cacheable method (repeatable)", Value: "METHOD", Repeatable: true},
				{Name: "budget-ms", Short: "kind=budget: per-request wall-clock budget", Value: "MS"},
				{Name: "total-deadline-ms", Short: "kind=budget: total deadline from public ingress, including upload, wake and queue", Value: "MS"},
				{Name: "budget-allow-override-header", Short: "kind=budget: header allowed to override the budget", Value: "HEADER"},
				{Name: "retry-max-attempts", Short: "kind=retry: total attempts including the original", Value: "N"},
				{Name: "retry-allow-non-idempotent", Short: "kind=retry: allow POST/PATCH replay when Idempotency-Key is honored"},
				{Name: "retry-min-remaining-ms", Short: "kind=retry: remaining budget required before replay", Value: "MS"},
				{Name: "retry-backoff-ms", Short: "kind=retry: delay before replay", Value: "MS"},
				{Name: "retry-budget-percent", Short: "kind=retry: retry budget as percent of originals", Value: "PERCENT"},
				{Name: "retry-budget-min-retries", Short: "kind=retry: minimum retries allowed per window", Value: "N"},
				{Name: "circuit-failure-threshold", Short: "kind=circuit_breaker: failure ratio that opens the breaker", Value: "RATIO"},
				{Name: "circuit-min-requests", Short: "kind=circuit_breaker: observations before consulting the ratio", Value: "N"},
				{Name: "circuit-window-seconds", Short: "kind=circuit_breaker: rolling failure window", Value: "SECONDS"},
				{Name: "circuit-open-seconds", Short: "kind=circuit_breaker: first open interval", Value: "SECONDS"},
				{Name: "circuit-max-open-seconds", Short: "kind=circuit_breaker: maximum open interval", Value: "SECONDS"},
				{Name: "maintenance-retry-after-seconds", Short: "kind=maintenance: Retry-After hint", Value: "SECONDS"},
				{Name: "maintenance-message", Short: "kind=maintenance: operator message", Value: "TEXT"},
				{Name: "respond-status", Short: "kind=respond (preview apps only): response status", Value: "CODE"},
				{Name: "respond-body", Short: "kind=respond: JSON response body", Value: "JSON"},
				{Name: "on-success-webhook", Short: "success webhook subscription", Value: "ID"},
				{Name: "on-failure-webhook", Short: "failure webhook subscription", Value: "ID"},
				{Name: "async-max-attempts", Short: "total attempts (0 = plan default; capped by plan)", Value: "N"},
				{Name: "async-retry-base-seconds", Short: "exponential retry base delay", Value: "N"},
				{Name: "async-retry-max-seconds", Short: "maximum exponential retry delay", Value: "N"},
				{Name: "async-retry-jitter-seconds", Short: "retry jitter fraction (0..1)", Value: "N"},
				{Name: "async-max-age-seconds", Short: "invocation lifetime from acceptance (0 = plan default; capped by plan)", Value: "N"},
				{Name: "waf-mode", Short: "kind=waf: observe (default), warn, or block; warn and block check headers and URL in-path at paranoia level 1", Value: "MODE", ClosedSet: []string{"observe", "warn", "block"}},
				{Name: "waf-paranoia-level", Short: "kind=waf: OWASP CRS paranoia level 1 or 2 (default 1)", Value: "N"},
				{Name: "waf-anomaly-threshold", Short: "kind=waf: anomaly score that counts as a detection, 1..100 (default 5)", Value: "N"},
				{Name: "waf-exclude-rules", Short: "kind=waf: comma-separated CRS rule IDs left out of scoring", Value: "IDS"},
				{Name: "waf-inspect-body-bytes", Short: "kind=waf: request body bytes to inspect, 1..65536 (default 8192)", Value: "BYTES"},
				{Name: "waf-graphql-paths", Short: "kind=waf: comma-separated GraphQL endpoint paths besides /graphql and /api/graphql", Value: "PATHS"},
				{Name: "challenge-difficulty", Short: "kind=challenge: proof-of-work difficulty in leading zero bits, 10..22 (default 16)", Value: "BITS"},
				{Name: "challenge-pass-ttl", Short: "kind=challenge: seconds a solved challenge lets the browser through, 300..86400 (default 3600)", Value: "SECONDS"},
				{Name: "challenge-max-difficulty", Short: "kind=challenge: raise the difficulty up to this many bits, at most 22, while the rule serves far more challenge pages than usual (default: fixed)", Value: "BITS"},
				{Name: "validate-schema", Short: "replacement body schema; an action update replaces the body schema and parameter schemas together (inline JSON, @file, or -; max 64 KiB)", Value: "JSON|@FILE|-"},
				{Name: "validate-mode", Short: "invalid-request behavior", Value: "MODE", ClosedSet: []string{api.ValidateModeBlock, api.ValidateModeObserve, api.ValidateModeWarn}},
				{Name: "validate-content-type", Short: "accepted application media type (repeat; e.g. application/json)", Value: "TYPE"},
				{Name: "validate-max-body-bytes", Short: "body cap in bytes (0 = 25 MiB or the plan cap, whichever is lower)", Value: "N"},
				{Name: "validate-apply-while-streaming", Short: "also validate streaming requests"},
				{Name: "validate-reject-unknown-fields", Short: "reject fields not declared by the schema"},
				{Name: "validate-path-template", Short: "OpenAPI path template for the path schema (match-path must use ?* for each placeholder)", Value: "TEMPLATE"},
				{Name: "validate-path-schema", Short: "object JSON Schema for path parameters (inline JSON, @file, or -)", Value: "JSON|@FILE|-"},
				{Name: "validate-query-schema", Short: "object JSON Schema for query parameters (inline JSON, @file, or -)", Value: "JSON|@FILE|-"},
				{Name: "validate-headers-schema", Short: "object JSON Schema for request headers, lowercase names (inline JSON, @file, or -)", Value: "JSON|@FILE|-"},
				{Name: "match", Short: "replace the match condition (JSON, @file, or -)", Value: "JSON|@FILE|-"},
				{Name: "clear-match", Short: "remove the match condition"},
				{Name: "mode", Short: "enforce or log (log-mode rules only count matches)", Value: "MODE", ClosedSet: []string{"enforce", "log"}},
				{Name: "penalty-for", Short: "kind=ip|geo|throttle|waf (block): block a client this rule keeps refusing from the whole app for this long (1m to 24h)", Value: "DURATION"},
				{Name: "penalty-after", Short: "with --penalty-for: refusals that box the client (default 1)", Value: "N"},
				{Name: "penalty-within", Short: "with --penalty-for: window the refusals count in (default 1m)", Value: "DURATION"},
				{Name: "clear-penalty", Short: "remove the rule's penalty box, releasing the clients it holds"},
				{Name: "clear-expiry", Short: "remove the rule's expiry"},
				{Name: "description", Short: "operator-facing description (<=1000 chars)", Value: "TEXT"},
				{Name: "expires-at", Short: "stop applying the rule at this RFC 3339 time", Value: "RFC3339"},
				{Name: "expires-in", Short: "stop applying the rule after this duration (e.g. 2h)", Value: "DURATION"},
				{Name: "jwt-require-exp", Short: "kind=jwt: reject tokens without an exp claim (default true; =false accepts them)"},
				{Name: "name", Short: "operator-facing rule name (<=100 chars)", Value: "NAME"},
			}},
			{Name: subRm, Short: "Delete one edge rule", Positionals: []string{"<id>"}, Flags: []cliFlag{
				{Name: "yes", Short: "skip the typed confirmation (alias: --quiet)", Bool: true},
				{Name: "app", Short: "require the rule to belong to this app", Value: "slug"},
			}},
			{Name: "history", Short: "List recorded versions of an app's edge rules", Notes: []string{"--version N shows that version's rules."}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Req: true, Value: "slug"},
				{Name: "version", Short: "show the rules recorded in this version", Value: "N"},
			}},
			{Name: "recipes", Short: "List protection recipes: ready-made rules that start in log mode"},
			{Name: "recipe", Short: "Add a protection recipe's rule to an app in log mode", Notes: []string{"Use --enforce to enforce it immediately."}, Positionals: []string{"<recipe>"}, Examples: []string{
				"gregale edge rule recipe apply block-unverified-bots --app my-api",
				"gregale edge rule recipe apply allow-ips-only --app my-api --set cidrs=203.0.113.7,198.51.100.0/24",
			}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project context)", Value: "slug"},
				{Name: "host", Short: "restrict the rule to one hostname (default: every host the app serves)", Value: "HOST"},
				{Name: "set", Short: "recipe parameter name=value (repeat)", Value: "NAME=VALUE"},
				{Name: "enforce", Short: "enforce immediately instead of starting in log mode", Bool: true},
				{Name: "alert-webhook-url", Short: "also alert this webhook when the rule spikes", Value: "URL"},
				{Name: "alert-webhook-secret-stdin", Short: "read the spike alert's webhook signing secret from stdin", Bool: true},
				{Name: "alert-webhook-secret", Short: "spike alert webhook signing secret (prefer --alert-webhook-secret-stdin)", Value: "VALUE"},
				{Name: "alert-threshold", Short: "spike alert threshold in matches per hour (default 100)", Value: "N"},
			}},
			{Name: "suggest", Short: "Suggest protection recipes or per-route rate limits from traffic", Notes: []string{"Prints the command to add each.", "With --rate-limits, suggests per-route rate limits and can preview a candidate limit against observed traffic."}, Examples: []string{
				"gregale edge rule suggest --app my-api",
				"gregale edge rule suggest --app my-api --rate-limits --range 24h",
				"gregale edge rule suggest --app my-api --rate-limits --dry-run --candidate-rps 50",
			}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project context)", Value: "slug"},
				{Name: "rate-limits", Short: "suggest per-route rate limits instead of protection recipes", Bool: true},
				{Name: "range", Short: "rate limits: observation window (" + strings.Join(appmetrics.Ranges(), "|") + ")", Value: "WINDOW", ClosedSet: appmetrics.Ranges()},
				{Name: "dry-run", Short: "rate limits: preview --candidate-rps against observed traffic", Bool: true},
				{Name: "candidate-rps", Short: "rate limits: candidate rps for the dry-run preview", Value: "N"},
				{Name: "candidate-burst", Short: "rate limits: candidate burst for the dry-run preview", Value: "N"},
			}},
			{Name: "stats", Short: "Show match counts per rule", Notes: []string{"Enforced rules count matches; log-mode rules count logged requests."}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Req: true, Value: "slug"},
				{Name: "window", Short: "window", Value: "WINDOW", ClosedSet: []string{"1h", "24h", "7d"}},
			}},
			{Name: "review", Short: "Show which log-mode rules are ready to enforce", Notes: []string{"Also lists rules still collecting or quiet for 7 days, with the command for each."}, Examples: []string{
				"gregale edge rule review --app my-api",
			}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project context)", Value: "slug"},
			}},
			{Name: "events", Short: "Show sampled requests that rules matched, newest first", Notes: []string{"Includes kind=waf detections; up to 10 of each per rule per minute, kept 7 days."}, Examples: []string{
				"gregale edge rule events --app my-api --outcome logged --since 7d",
				"gregale edge rule events --app my-api --outcome blocked",
				"gregale edge rule events --app my-site --request-id REQUEST_ID",
			}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Req: true, Value: "slug"},
				{Name: "rule", Short: "only this rule id", Value: "ID"},
				{Name: "request-id", Short: "only this request, e.g. the reference a visitor without JavaScript saw on the challenge page", Value: "ID"},
				{Name: "outcome", Short: "outcome filter; detected, warned and blocked are kind=waf detections; challenged, rejected, solved and failed are kind=challenge outcomes; boxed is a client put in a penalty box", Value: "OUTCOME", ClosedSet: []string{"matched", "logged", "detected", "warned", "blocked", "challenged", "rejected", "solved", "failed", "boxed"}},
				{Name: "since", Short: "how far back, e.g. 1h, 24h, 7d (clamped to the plan window)", Value: "DURATION"},
				{Name: "limit", Short: "events per page (1..200)", Value: "N"},
				{Name: "cursor", Short: "continue from a previous page's next cursor", Value: "CURSOR"},
			}},
			{Name: "waf-review", Short: "Group WAF detections by rule and path to find false positives", Notes: []string{
				"Each group is assessed: likely_false_positive (a documented false positive sent as real users send it: 3+ clients on 3+ networks over 2h+, none sending most, most tripping no other signature), likely_attack (clients flagged on many paths), excluded or review (read the examples; a path flagged from many clients looks like a false positive but also like a few addresses probing it).",
				"Detections are sampled, so counts are lower bounds.",
			}, Examples: []string{
				"gregale edge rule waf review --app my-api",
				"gregale edge rule waf review --app my-api --rule RULE_ID --since 24h",
			}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project context)", Value: "slug"},
				{Name: "rule", Short: "only this kind=waf rule id, or a Gregale emergency rule (GM-NNNN)", Value: "ID"},
				{Name: "since", Short: "how far back, e.g. 24h or 7d (default 7d, clamped to the plan window)", Value: "DURATION"},
			}},
			{Name: "waf-exclude", Short: "Add or remove CRS rule IDs on a kind=waf rule's exclusions", Notes: []string{"Keeps the rest of the rule's WAF action and its penalty."}, Positionals: []string{"<rule-id>"}, Examples: []string{
				"gregale edge rule waf update RULE_ID --add 942190",
				"gregale edge rule waf update RULE_ID --remove 942100",
			}, Flags: []cliFlag{
				{Name: "add", Short: "CRS rule IDs to exclude, comma-separated", Value: "IDS"},
				{Name: "remove", Short: "CRS rule IDs to stop excluding, comma-separated", Value: "IDS"},
			}},
			{Name: "waf-emergency", Short: "List the Gregale WAF emergency rules that check the app's requests", Notes: []string{
				"Gregale emergency rules are virtual patches for newly published exploits, checked for every app on every plan before its own rules. observe records matches; block answers 403.",
				"Their matches appear in edge rule events as \"Gregale emergency rule GM-NNNN\".",
				"OBSERVED and BLOCKED count each rule's matches on the app's requests over --window; `gregale edge rule waf review --rule GM-NNNN` shows example requests.",
			}, Examples: []string{
				"gregale edge rule emergency list --app my-api",
				"gregale edge rule emergency list --app my-api --window 7d",
			}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project context)", Value: "slug"},
				{Name: "window", Short: "count matches over 1h, 24h or 7d (default 24h)", Value: "WINDOW"},
			}},
			{Name: "waf-emergency-exclude", Short: "Stop one Gregale WAF emergency rule checking the app's requests", Positionals: []string{"<GM-NNNN>"}, Examples: []string{
				"gregale edge rule emergency disable GM-0001 --app my-api",
			}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project context)", Value: "slug"},
			}},
			{Name: "waf-emergency-include", Short: "Let an excluded Gregale WAF emergency rule check the app's requests again", Positionals: []string{"<GM-NNNN>"}, Examples: []string{
				"gregale edge rule emergency enable GM-0001 --app my-api",
			}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project context)", Value: "slug"},
			}},
			{Name: "rollback", Short: "Restore an app's edge rules to a recorded version", Notes: []string{"The restore is recorded as a new version."}, Examples: []string{
				"gregale edge rule rollback --app my-api --to 12",
			}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Req: true, Value: "slug"},
				{Name: "to", Short: "version to restore", Req: true, Value: "N"},
				{Name: "yes", Short: "skip the typed confirmation (alias: --quiet)", Bool: true},
			}},
		},
		Flags: []cliFlag{
			// get, update, recipes and waf-exclude take a rule ID or nothing,
			// so --app is not required for every subcommand (Hunt 14 H14-24).
			{Name: "app", Short: "app slug (for subcommands that take one)", Value: "slug"},
			{Name: "kind", Short: "rule kind", ClosedSet: edgeRuleKindVocab},
		},
	},
	{
		// Issue #976 / ADR-122 / SAFE-RELEASES-D: pre-publish
		// schema-drift gate. Pure local: reads two openapi.yaml
		// files, runs pkg/openapidiff.Compare, prints one row per
		// SchemaBreak, exits 2 iff any BREAKING row is present.
		// CI consumes the exit code.
		Name:    "openapi",
		DocSlug: "openapi",
		Short:   "Manage an app's OpenAPI docs and check for breaking changes",
		Subcommands: []cliSub{
			{Name: "diff", Short: "Diff two openapi.yaml files; exit 2 on any BREAKING row", Positionals: []string{"<baseline.yaml>", "<proposed.yaml>"}},
			{Name: "get", Short: "Fetch an app's OpenAPI document", Notes: []string{"The source is manual_import or auto; the app defaults to the linked one."}, Positionals: []string{"[<slug>]"}, Flags: []cliFlag{
				{Name: "source", Short: "document source", Value: "manual_import|auto", ClosedSet: []string{"manual_import", "auto"}},
			}},
			{Name: "import", Short: "Import an app OpenAPI document from a JSON file or stdin", Positionals: []string{"<slug>", "<file|->"}},
			{Name: "dry-run", Short: "Preview uncovered routes without importing the document", Notes: []string{"The app defaults to the linked one."}, Positionals: []string{"[<slug>]", "<file|->"}},
			{Name: "preview", Short: "Preview routes, edge policies and the OpenAPI contract diff", Notes: []string{"Read-only; the app defaults to the linked one."}, Positionals: []string{"[<slug>]"}, Flags: []cliFlag{
				{Name: "scope", Short: "deployment scope to compare (defaults to linked environment, otherwise prod)", Value: "scope"},
				{Name: "fail-on-unavailable", Short: "fail when the contract-diff backend is unavailable"},
			}},
			{Name: "apply", Short: "Plan or apply generated validation edge rules", Positionals: []string{"<slug>"}, Flags: []cliFlag{
				{Name: "confirm", Short: "apply the reviewed plan"},
				{Name: "preview-sha256", Short: "approval hash from the plan", Value: "SHA256"},
				{Name: "match-host", Short: "hostname for generated rules", Value: "HOST"},
			}},
			{Name: "rm", Short: "Remove the imported app OpenAPI document", Positionals: []string{"<slug>"}},
		},
	},
	{
		Name: "routes", DocSlug: "cli", Short: "Analyze route changes, migrations, lifecycle and production policies",
		Positionals: []string{"[<slug>]"},
		Subcommands: []cliSub{{Name: "status", Positionals: []string{"<slug>"}, Short: "Show each route's contract, traffic, health, budget and gaps", Notes: []string{"Also shows canary health and rollback mode."}, Examples: []string{"gregale api route status my-api", "gregale api route status my-api --since 24h --json"}, Flags: []cliFlag{
			{Name: "deployment", Value: "ID", Short: "serving deployment UUID or vN (default: the app's serving deployment)"},
			{Name: "since", Value: "DURATION", Short: "observed usage window (default 168h; also accepts 7d or RFC3339)"},
		}}, {Name: "compare", Positionals: []string{"<slug>"}, Short: "Compare route windows or compare two releases in one environment", Notes: []string{"In release comparisons, --fail-on-incomplete requires evidence for every evaluated budget signal. Combine it with --fail-on-regression to check for confirmed regressions as well."}, Examples: []string{"gregale api route compare my-api --route 'GET /orders' --env staging --since 1h"}, Flags: []cliFlag{
			{Name: "route", Value: "METHOD /PATH", Short: "exact route label when reviewing a single route"},
			{Name: "environment", Value: "ENV", Short: "registered environment slug"},
			{Name: "scope", Value: "SCOPE", Short: "explicit default lane", ClosedSet: []string{"default"}},
			{Name: "since", Value: "DURATION", Short: "lookback duration or RFC3339 start (default 24h)"},
			{Name: "until", Value: "RFC3339", Short: "end of the current window"},
			{Name: "baseline", Value: "UUID", Short: "baseline deployment; optional with --budgeted"},
			{Name: "candidate", Value: "UUID", Short: "candidate deployment, paired with --baseline"},
			{Name: "fail-on-regression", Short: "exit 1 when the advisory release verdict is Regressed"},
			{Name: "fail-on-incomplete", Short: "exit 1 when the release review lacks comparison evidence"},
			{Name: "save-verdict", Short: "save the exact verdict and emit the saved artifact with --json"},
			{Name: "save-review", Short: "save the budgeted route review and emit the saved artifact with --json"},
			{Name: "evidence-sha256", Value: "SHA256", Short: "pin --save-review to a digest from an exact window and release pair"},
			{Name: "require-current", Short: "revalidate saved evidence against current budgets and telemetry"},
			{Name: "budgeted", Short: "review all routes with a budget for --candidate"},
		}}, {Name: "reviews", Short: "Prepare or read route evidence for a candidate release", Subcommands: []cliSub{
			{Name: "prepare", Positionals: []string{"<slug>"}, Short: "Find the baseline and closed window for a canary review", Flags: []cliFlag{
				{Name: "candidate", Value: "UUID", Short: "candidate deployment", Req: true},
				{Name: "environment", Value: "ENV", Short: "registered environment slug"},
				{Name: "scope", Value: "SCOPE", Short: "explicit default lane", ClosedSet: []string{"default"}},
			}},
			{Name: "list", Positionals: []string{"<slug>"}, Short: "List saved route reviews for a release", Flags: []cliFlag{
				{Name: "candidate", Value: "UUID", Short: "candidate deployment", Req: true},
				{Name: "environment", Value: "ENV", Short: "registered environment slug"},
				{Name: "scope", Value: "SCOPE", Short: "explicit default lane", ClosedSet: []string{"default"}},
				{Name: "before", Value: "CURSOR", Short: "cursor from the previous page"},
			}},
			{Name: "show", Positionals: []string{"<slug>"}, Short: "Read the exact saved route review by evidence digest", Flags: []cliFlag{
				{Name: "candidate", Value: "UUID", Short: "candidate deployment", Req: true},
				{Name: "environment", Value: "ENV", Short: "registered environment slug"},
				{Name: "environment-id", Value: "UUID", Short: "original environment ID for archived evidence"},
				{Name: "scope", Value: "SCOPE", Short: "explicit default lane", ClosedSet: []string{"default"}},
				{Name: "digest", Value: "SHA256", Short: "exact saved evidence digest", Req: true},
			}},
		}}, {Name: "advise", Positionals: []string{"<slug>"}, Short: "Suggest cache, async and throttle rules from observed traffic", Notes: []string{"Includes what-if estimates."}, Examples: []string{"gregale api route advise my-api", "gregale api route advise my-api --cache-max-age 300", "gregale api route advise my-api --apply 3f9a1c2b7d4e"}, Flags: []cliFlag{
			{Name: "since", Value: "DURATION", Short: "traffic window to analyze (default 7d; clamped to telemetry retention)"},
			{Name: "until", Value: "RFC3339", Short: "end of the window (default now)"},
			{Name: "cache-max-age", Value: "SECONDS", Short: "what-if cache lifetime for cache suggestions (default 60)"},
			{Name: "apply", Value: "ID", Short: "create the edge rules of this suggestion (disabled for review)"},
			{Name: "enable", Short: "with --apply, create the rules enabled"},
		}}, {Name: "awake", Positionals: []string{"<slug>"}, Short: "Show which routes keep a scale-to-zero app awake and their cost", Notes: []string{"Explains how to let the app park."}, Examples: []string{"gregale api route activity my-api", "gregale api route activity my-api --since 24h --json"}, Flags: []cliFlag{
			{Name: "since", Value: "DURATION", Short: "window to analyze (default 7d; clamped to telemetry retention)"},
			{Name: "until", Value: "RFC3339", Short: "end of the window (default now)"},
		}}, {Name: "insights", Positionals: []string{"<slug>"}, Short: "List routes that keep the app awake or are safe to cache", Notes: []string{"Each finding has a fix; findings are evaluated every six hours."}, Examples: []string{"gregale api route insights my-api", "gregale api route insights my-api --json", "gregale api route insights my-api --fix 6c1e0b9a-3f7d-4a51-9c2e-8d4b5f0a1e27"}, Flags: []cliFlag{{Name: "fix", Value: "INSIGHT_ID", Short: "apply the fix the insight lists now"}}}, {Name: "priority", Positionals: []string{"<slug>"}, Short: "Show or set which routes are served first when instances are busy", Notes: []string{"Priority routes are also turned away last."}, Examples: []string{"gregale api route priority my-api", "gregale api route priority my-api --critical \"POST /checkout\" --bulk \"/exports/*\"", "gregale api route priority my-api --reset"}, Flags: []cliFlag{
			{Name: "critical", Value: "[METHOD] PATH", Short: "route served first when the app is saturated (repeatable)"},
			{Name: "bulk", Value: "[METHOD] PATH", Short: "route served last and turned away first (repeatable)"},
			{Name: "clear", Short: "save no priorities, not even the route-health default"},
			{Name: "reset", Short: "delete saved priorities and use the route-health default"},
		}}, {Name: "requirements", Short: "Save or read versioned route requirements for an app", Subcommands: []cliSub{
			{Name: "set", Positionals: []string{"<slug>"}, Short: "Save version 2 route intent after comparing the current revision", Examples: []string{"gregale api route requirements set my-api --requirements gregale-routes.yaml --expected-revision 0"}, Flags: []cliFlag{
				{Name: "requirements", Short: "version 2 requirements YAML or JSON file", Value: "PATH", Req: true},
				{Name: "expected-revision", Short: "current saved revision; use 0 for the first save", Value: "N", Req: true},
			}},
			{Name: "get", Positionals: []string{"<slug>"}, Short: "Read current route intent and optionally export requirements", Flags: []cliFlag{
				{Name: "out", Short: "export normalized requirements JSON to a new file", Value: "PATH"},
			}},
		}}, {Name: "monitor", Short: "Monitor absolute route budgets after production promotion", Subcommands: []cliSub{
			{Name: "get", Positionals: []string{"<slug>"}, Short: "Read production route budgets and revision"},
			{Name: "preview", Positionals: []string{"<slug>"}, Short: "Evaluate proposed budgets against recent production traffic", Notes: []string{"Nothing is saved."}, Examples: []string{"gregale api route monitor preview my-api --routes production-routes.json --customer-group-by tenant"}, Flags: []cliFlag{
				{Name: "routes", Value: "PATH", Short: "JSON array of proposed exact route budgets", Req: true},
				{Name: "customer-group-by", Value: "DIMENSION", Short: "optionally evaluate budgets per tenant or consumer", ClosedSet: []string{"tenant", "consumer"}},
				{Name: "customer-details", Short: "include observed tenant or consumer IDs (when enabled)"},
				{Name: "fail-on-unhealthy", Short: "exit nonzero unless all proposed budgets are healthy"},
			}},
			{Name: "set", Positionals: []string{"<slug>"}, Short: "Save advisory production route budgets", Flags: []cliFlag{
				{Name: "mode", Value: "MODE", Short: "enabled or disabled", Req: true, ClosedSet: []string{"enabled", "disabled"}},
				{Name: "routes", Value: "PATH", Short: "JSON array of exact method/path labels with max_5xx_rate_bps and/or max_p95_ms", Req: true},
				{Name: "expected-revision", Value: "N", Short: "current monitor revision; 0 initially", Req: true},
				{Name: "on-violation", Value: "ACTION", Short: "report (default) or rollback to the last healthy deployment when an error budget is violated within 30 minutes of release", ClosedSet: []string{"report", "rollback"}},
			}},
			{Name: "report", Positionals: []string{"<slug>"}, Short: "Read observed health for the fully serving production deployment", Flags: []cliFlag{{Name: "fail-on-unhealthy", Short: "exit nonzero unless every selected budget is healthy"}}},
			{Name: "incidents", Positionals: []string{"<slug>"}, Short: "List retained production route incidents", Flags: []cliFlag{
				{Name: "limit", Value: "N", Short: "page size (default 5; maximum 10)"},
				{Name: "before", Value: "ID", Short: "page before a retained incident UUID"},
			}},
			{Name: "explain", Positionals: []string{"<slug>"}, Short: "Inspect a saved incident, optionally with affected customers", Notes: []string{"Can also correlate changed route owners."}, Examples: []string{"gregale api route monitor explain api --incident INCIDENT_UUID --source-impact auto"}, Flags: []cliFlag{
				{Name: "incident", Value: "ID", Short: "saved incident UUID", Req: true},
				{Name: "out", Value: "PATH", Short: "save incident evidence JSON to a new file"},
				{Name: "source-impact", Value: "PATH|auto", Short: "correlate source, aggregate customer impact, and candidate-commit CODEOWNERS from the matching local repository"},
			}},
			{Name: "regression", Positionals: []string{"<slug>"}, Short: "Read a saved route regression, its updates and dashboard link", Flags: []cliFlag{
				{Name: "incident", Value: "ID", Short: "saved regression UUID", Req: true},
			}},
		}}, {Name: "lifecycle", Short: "Review deployed routes for carefully evidenced retirement candidates", Subcommands: []cliSub{
			{Name: "declarations", Positionals: []string{"<slug>"}, Short: "Review lifecycle declarations between captured deployments", Flags: []cliFlag{
				{Name: "from-deployment", Value: "UUID", Short: "serving baseline deployment", Req: true}, {Name: "to-deployment", Value: "UUID", Short: "candidate deployment", Req: true}, {Name: "out", Value: "PATH", Short: "save JSON to a new file"}, {Name: "fail-on-findings", Short: "fail on lifecycle regressions or incomplete declarations"},
			}},
			{Name: "prepare-approval", Positionals: []string{"<slug>"}, Short: "Prepare a pinned successor approval request for review", Flags: []cliFlag{
				{Name: "from-deployment", Value: "UUID", Short: "serving baseline deployment", Req: true}, {Name: "to-deployment", Value: "UUID", Short: "candidate deployment", Req: true}, {Name: "mappings", Value: "PATH", Short: "explicit successor mappings and optional destination pins", Req: true}, {Name: "out", Value: "PATH", Short: "save request to a new file", Req: true},
			}},
			{Name: "approve", Positionals: []string{"<slug>"}, Short: "Submit a reviewed lifecycle successor approval", Flags: []cliFlag{{Name: "request", Value: "PATH", Short: "pinned request JSON", Req: true}}},
			{Name: "receipt", Positionals: []string{"<slug>"}, Short: "Read a persisted lifecycle approval receipt", Flags: []cliFlag{{Name: "id", Value: "UUID", Short: "approval receipt ID", Req: true}}},
			{Name: "history", Positionals: []string{"<slug>"}, Short: "Inspect applied and blocked production lifecycle reviews", Examples: []string{"gregale api route lifecycle history api --json"}, Flags: []cliFlag{{Name: "limit", Value: "N", Short: "reviews per page (default 10; maximum 20)"}, {Name: "before", Value: "ID", Short: "retained review ID from next_cursor"}}},

			{Name: "review", Positionals: []string{"<slug>"}, Short: "Compare captured routes, observed usage, source and requirements", Examples: []string{"gregale api route lifecycle review api --deployment DEPLOYMENT_UUID --since 14d --source-impact impact.json --out lifecycle-review.json"}, Flags: []cliFlag{
				{Name: "deployment", Value: "ID", Short: "immutable deployed contract UUID", Req: true},
				{Name: "since", Value: "WINDOW", Short: "route-usage window (default 14d; plan retention may clamp it)"},
				{Name: "source-impact", Value: "PATH", Short: "complete source impact report whose candidate revision matches the deployment commit"},
				{Name: "out", Value: "PATH", Short: "save full JSON review to a new file"},
				{Name: "fail-on-incomplete", Short: "exit nonzero when any route remains inconclusive"},
			}},
		}}, {Name: "sunsets", Positionals: []string{"<slug>"}, Short: "Review upcoming sunsets and remaining callers", Flags: []cliFlag{
			{Name: "source", Value: "SOURCE", Short: "metadata source (default deployment)", ClosedSet: []string{"deployment", "manual_import"}},
			{Name: "deployment", Value: "UUID", Short: "baseline deployment ID", Req: true}, {Name: "since", Value: "WINDOW", Short: "retained telemetry window (default 14d)"}, {Name: "within", Value: "DURATION", Short: "upcoming sunset horizon (default 720h)"}, {Name: "mapping", Value: "PATH", Short: "explicit successor mapping JSON"}, {Name: "out", Value: "PATH", Short: "save report JSON to a new file"}, {Name: "fail-on-overdue", Short: "fail on elapsed sunset dates"}, {Name: "fail-on-incomplete", Short: "fail on missing metadata or incomplete evidence"},
		}, Subcommands: []cliSub{{Name: "diff", Short: "Compare retained sunset evidence and caller regressions", Flags: []cliFlag{
			{Name: "before", Value: "PATH", Short: "previous saved report", Req: true}, {Name: "after", Value: "PATH", Short: "new saved report", Req: true}, {Name: "out", Value: "PATH", Short: "save diff JSON to a new file"}, {Name: "max-staleness", Value: "DURATION", Short: "maximum report age (default 24h)"}, {Name: "fail-on-regression", Short: "fail on observed regressions"}, {Name: "fail-on-incomplete", Short: "fail on stale, changed or incomplete evidence"},
		}}}}, {Name: "migration", Short: "Suggest successors, review contracts and assess cutover readiness", Subcommands: []cliSub{
			{Name: "policy", Short: "Read or set the app server policy for production route removal", Flags: []cliFlag{
				{Name: "app", Value: "APP", Req: true, Short: "production app slug"},
				{Name: "mode", Value: "MODE", ClosedSet: []string{"report", "enforce"}, Short: "omit to read; set report or enforce to write"},
				{Name: "expected-revision", Value: "N", Short: "current revision for a write; 0 creates the policy"},
				{Name: "grace-period", Value: "DURATION", Short: "server-observed quiet period (default 720h, minimum 1h)"},
				{Name: "max-approval-age", Value: "DURATION", Short: "approval TTL (default 1h, maximum 72h)"},
			}},
			{Name: "server-check", Short: "Read authoritative removal blockers for an exact candidate", Flags: []cliFlag{
				{Name: "app", Value: "APP", Req: true, Short: "production app slug"},
				{Name: "candidate-deployment", Value: "ID", Req: true, Short: "candidate deployment UUID"},
				{Name: "fail-on-blocked", Short: "exit 1 if the server check is blocked"},
			}},
			{Name: "authorize", Short: "Store an authenticated admin approval after local and server checks", Flags: []cliFlag{
				{Name: "app", Value: "APP", Req: true, Short: "production app slug"},
				{Name: "baseline-deployment", Value: "ID", Req: true, Short: "serving baseline UUID"},
				{Name: "candidate-deployment", Value: "ID", Req: true, Short: "candidate deployment UUID"},
				{Name: "expected-revision", Value: "N", Req: true, Short: "current server policy revision"},
				{Name: "readiness", Value: "PATH", Req: true, Short: "reviewed migration readiness JSON"},
				{Name: "mapping", Value: "PATH", Req: true, Short: "reviewed same-app successor mapping"},
				{Name: "acknowledge-observed-only", Req: true, Bool: true, Short: "acknowledge the limits of observed telemetry"},
				{Name: "out", Value: "PATH", Short: "save server approval receipt to a new file"},
			}},

			{Name: "gate", Short: "Explain removed-route blockers; optionally fail a local CI check", Examples: []string{"gregale api route migration check --app api --baseline-deployment BASELINE_UUID --candidate-deployment CANDIDATE_UUID --readiness readiness.json --mapping route-successors.json --owner-approval approval.json --mode enforce"}, Flags: []cliFlag{
				{Name: "app", Short: "production app slug", Value: "APP", Req: true},
				{Name: "baseline-deployment", Short: "serving deployment UUID", Value: "ID", Req: true},
				{Name: "candidate-deployment", Short: "candidate deployment UUID", Value: "ID", Req: true},
				{Name: "candidate-app", Short: "candidate app slug (defaults to --app; may be a preview)", Value: "APP"},
				{Name: "readiness", Short: "migration readiness JSON for the serving deployment", Value: "PATH"},
				{Name: "mapping", Short: "reviewed successor mapping JSON", Value: "PATH"},
				{Name: "owner-approval", Short: "owner attestation JSON for this exact change", Value: "PATH"},
				{Name: "mode", Short: "report (default) or enforce (exit 1 for blockers)", Value: "MODE", ClosedSet: []string{"report", "enforce"}},
				{Name: "max-evidence-age", Short: "maximum evidence age (default and maximum 72h)", Value: "DURATION"},
				{Name: "out", Short: "save gate JSON to a new file", Value: "PATH"},
			}},
			{Name: "approve", Short: "Record a local owner attestation after all cutover checks pass", Examples: []string{"gregale api route migration approve --app api --baseline-deployment BASELINE_UUID --candidate-deployment CANDIDATE_UUID --readiness readiness.json --mapping route-successors.json --approved-by owner@example.com --out approval.json"}, Flags: []cliFlag{
				{Name: "app", Short: "production app slug", Value: "APP", Req: true},
				{Name: "baseline-deployment", Short: "serving deployment UUID", Value: "ID", Req: true},
				{Name: "candidate-deployment", Short: "candidate deployment UUID", Value: "ID", Req: true},
				{Name: "candidate-app", Short: "candidate app slug (defaults to --app; may be a preview)", Value: "APP"},
				{Name: "readiness", Short: "migration readiness JSON for the serving deployment", Value: "PATH", Req: true},
				{Name: "mapping", Short: "mapping reviewed with the route owner", Value: "PATH", Req: true},
				{Name: "approved-by", Short: "owner identity asserted in the local attestation", Value: "OWNER", Req: true},
				{Name: "mode", Short: "report or enforce; approvals always reject blockers", Value: "MODE", ClosedSet: []string{"report", "enforce"}},
				{Name: "max-evidence-age", Short: "maximum evidence age (default and maximum 72h)", Value: "DURATION"},
				{Name: "out", Short: "save the owner attestation to a new file", Value: "PATH", Req: true},
			}},
			{Name: "readiness", Short: "Refresh mapped contracts and build an owner approval checkpoint", Notes: []string{"Joins customer windows into the checkpoint."}, Examples: []string{"gregale api route migration readiness --mapping route-successors.json --from-deployment checkout=OLD_DEPLOYMENT --to-deployment checkout=NEW_DEPLOYMENT --snapshot migration-week-1.json --snapshot migration-week-2.json --format markdown --out readiness.json"}, Flags: []cliFlag{
				{Name: "mapping", Short: "version 1 explicit mapping reviewed with the route owner", Value: "PATH", Req: true},
				{Name: "from-deployment", Short: "baseline deployment as APP=ID; repeat for each app", Value: "APP=ID", Req: true, Repeatable: true},
				{Name: "to-deployment", Short: "successor deployment as APP=ID; repeat for each app", Value: "APP=ID", Repeatable: true},
				{Name: "snapshot", Short: "saved customer tracker JSON; at least two observation windows", Value: "PATH", Req: true, Repeatable: true},
				{Name: "grace-period", Short: "minimum continuous zero-traffic period before owner approval (default 30d)", Value: "DURATION"},
				{Name: "min-windows", Short: "minimum distinct complete observation windows (default 2)", Value: "COUNT"},
				{Name: "max-staleness", Short: "maximum age of the latest telemetry watermark (default 72h)", Value: "DURATION"},
				{Name: "format", Short: "text, Markdown, or prioritized CSV action queue (default text; --json emits JSON)", Value: "FORMAT", ClosedSet: []string{"text", "markdown", "csv"}},
				{Name: "out", Short: "save the full readiness report to a new JSON file", Value: "PATH"},
				{Name: "fail-on-breaking", Short: "exit 1 when any successor has a declared breaking change"},
				{Name: "fail-on-incomplete", Short: "exit 1 when contract or telemetry evidence is incomplete"},
				{Name: "fail-on-not-ready", Short: "exit 1 unless every route is ready for owner approval"},
			}},
			{Name: "suggest", Short: "Rank successor routes and write a draft mapping for owner review", Examples: []string{"gregale api route migration suggest --from-deployment checkout=OLD_DEPLOYMENT --to-deployment checkout=NEW_DEPLOYMENT --out route-successors.json --report-out suggestions.json"}, Flags: []cliFlag{
				{Name: "from-deployment", Short: "baseline deployment as APP=ID; repeat for each app", Value: "APP=ID", Req: true, Repeatable: true},
				{Name: "to-deployment", Short: "successor deployment as APP=ID; repeat for each app", Value: "APP=ID", Req: true, Repeatable: true},
				{Name: "sources", Short: "optional version 1 mapping selecting sources with empty successors", Value: "PATH"},
				{Name: "since", Short: "observed usage window (default 14d)", Value: "WINDOW"},
				{Name: "limit", Short: "candidate rows per source (1–10, default 3)", Value: "N"},
				{Name: "without-traffic", Short: "read captured contracts without usage"},
				{Name: "customer-details", Short: "include observed source consumer and tenant UUIDs in the report"},
				{Name: "out", Short: "save a draft version 1 mapping to a new file for owner review", Value: "PATH"},
				{Name: "report-out", Short: "save explanations and captured evidence to a new JSON file", Value: "PATH"},
			}},
			{Name: "review", Short: "Compare method, path, request, response and security contracts", Examples: []string{"gregale api route migration review --mapping route-successors.json --from-deployment checkout=OLD_DEPLOYMENT --to-deployment checkout=NEW_DEPLOYMENT --format markdown --out migration-review.json"}, Flags: []cliFlag{
				{Name: "mapping", Short: "version 1 explicit old-to-successor route mapping JSON", Value: "PATH", Req: true},
				{Name: "from-deployment", Short: "immutable baseline deployment as APP=ID; repeat for each app", Value: "APP=ID", Req: true, Repeatable: true},
				{Name: "to-deployment", Short: "immutable successor deployment as APP=ID; repeat for each app", Value: "APP=ID", Req: true, Repeatable: true},
				{Name: "format", Short: "text or Markdown output (default text; --json emits machine-readable JSON)", Value: "FORMAT", ClosedSet: []string{"text", "markdown"}},
				{Name: "out", Short: "save the full JSON review to a new file", Value: "PATH"},
				{Name: "fail-on-breaking", Short: "exit nonzero when any successor has a declared breaking change"},
				{Name: "fail-on-incomplete", Short: "exit nonzero when any route lacks complete contract evidence"},
			}},
		}}, {Name: "health", Short: "Compare critical route errors to gate canary progression", Notes: []string{"Can compare p95 latency too."}, Subcommands: []cliSub{
			{Name: "get", Positionals: []string{"<slug>"}, Short: "Read selected routes, mode and revision"},
			{Name: "profile-history", Positionals: []string{"<slug>"}, Short: "Read retained CPU profile assessments for canary stages", Flags: []cliFlag{
				{Name: "deployment", Value: "ID", Short: "canary deployment UUID", Req: true},
				{Name: "limit", Value: "N", Short: "history page size (default 5; maximum 10)"},
				{Name: "before", Value: "CURSOR", Short: "opaque cursor from the prior page"},
			}},
			{Name: "set", Positionals: []string{"<slug>"}, Short: "Save exact normalized telemetry route selectors", Flags: []cliFlag{
				{Name: "routes", Value: "PATH", Short: "JSON array of method/path selectors with optional latency checks and advisory watch_statuses", Req: true},
				{Name: "mode", Value: "MODE", Short: "report (enforcement unavailable in preview)", Req: true, ClosedSet: []string{"report", "enforce"}},
				{Name: "on-regression", Value: "ACTION", Short: "hold (default) or automatically abort on confirmed route 5xx regression", ClosedSet: []string{"hold", "abort"}},
				{Name: "expected-revision", Value: "N", Short: "current revision; 0 initially", Req: true},
			}},
			{Name: "suggest", Positionals: []string{"<slug>"}, Short: "Rank routes by customer reach and traffic for canary selectors", Notes: []string{"Emits reviewable canary selectors."}, Flags: []cliFlag{
				{Name: "deployment", Value: "ID", Short: "immutable baseline deployment UUID; must match --preview-report when supplied", Req: true},
				{Name: "since", Value: "WINDOW", Short: "observed usage window (default 168h; accepts 7d or RFC3339)"},
				{Name: "customer-group-by", Value: "DIMENSION", Short: "rank by distinct tenant (default) or consumer count", ClosedSet: []string{"tenant", "consumer"}},
				{Name: "limit", Value: "N", Short: "number of route selectors (default 10; maximum 20)"},
				{Name: "preview-report", Value: "PATH", Short: "restrict suggestions to source-affected routes in a bound preview report for this app and deployment"},
				{Name: "out", Value: "PATH", Short: "save a JSON selector array ready for routes health set"},
			}},
			{Name: "review", Positionals: []string{"<slug>"}, Short: "Join source-affected routes to canary coverage and health evidence", Flags: []cliFlag{
				{Name: "deployment", Value: "ID", Short: "candidate deployment UUID currently receiving canary traffic", Req: true},
				{Name: "preview-report", Value: "PATH", Short: "bound preview report containing source-affected routes", Req: true},
				{Name: "fail-on-incomplete", Short: "exit nonzero unless source impact is complete and all affected route health is ready"},
			}},
			{Name: "review-release", Short: "Gate an aggregate preview review on canary route health", Notes: []string{"Checks every app's source-affected routes."}, Examples: []string{"gregale api route health review-release --release-report release-review.json --fail-on-incomplete --json"}, Flags: []cliFlag{
				{Name: "release-report", Value: "PATH", Short: "aggregate JSON report from gregale preview review", Req: true},
				{Name: "fail-on-incomplete", Short: "exit nonzero unless every app has complete, healthy affected-route coverage"},
			}},
			{Name: "report", Positionals: []string{"<slug>"}, Short: "Read candidate/stable counts, selected p95 checks and route verdicts", Flags: []cliFlag{
				{Name: "deployment", Value: "ID", Short: "candidate deployment UUID", Req: true},
				{Name: "fail-on-unhealthy", Short: "exit nonzero unless every selected route is healthy"},
				{Name: "customers", Short: "include advisory customer health comparisons"},
				{Name: "customer-group-by", Value: "DIMENSION", Short: "tenant (default) or consumer; requires --customers", ClosedSet: []string{"tenant", "consumer"}},
				{Name: "customer-details", Short: "include customer IDs; requires --customers"},
			}},
			{Name: "investigate", Positionals: []string{"<slug>"}, Short: "Investigate route errors or latency with bounded retained evidence", Flags: []cliFlag{
				{Name: "deployment", Value: "ID", Short: "candidate deployment UUID", Req: true},
				{Name: "route", Value: "LABEL", Short: "exact configured METHOD /path telemetry label", Req: true},
				{Name: "source-impact", Value: "PATH", Short: "correlate a local route impact report with both deployment revisions"},
				{Name: "signal", Value: "SIGNAL", Short: "errors (default) or latency; requires a configured latency check", ClosedSet: []string{"errors", "latency"}},
				{Name: "status", Value: "CODE", Short: "watched 4xx code; 0 (default) selects all 5xx"},
				{Name: "customer-id", Value: "ID", Short: "recorded customer UUID; explicitly includes this ID"},
				{Name: "customer-group-by", Value: "DIMENSION", Short: "tenant (default) or consumer; requires --customer-id", ClosedSet: []string{"tenant", "consumer"}},
				{Name: "out", Value: "PATH", Short: "save the investigation JSON to a new file"},
			}},
			{Name: "correlate", Positionals: []string{"<slug>"}, Short: "Find dependency slowdowns shared by multiple configured latency routes", Examples: []string{"gregale api route health correlate api --release CANDIDATE_UUID --json"}, Flags: []cliFlag{
				{Name: "deployment", Value: "ID", Short: "candidate deployment UUID", Req: true},
				{Name: "limit", Value: "N", Short: "shared dependency groups to show (default 10; maximum 20)"},
				{Name: "out", Value: "PATH", Short: "save correlation JSON to a new file"},
			}},
			{Name: "explain", Positionals: []string{"<slug>"}, Short: "Explain saved canary health decisions and their evidence timeline", Flags: []cliFlag{
				{Name: "deployment", Value: "ID", Short: "candidate deployment UUID", Req: true},
				{Name: "decision", Value: "ID", Short: "read one saved decision UUID"},
				{Name: "limit", Value: "N", Short: "timeline page size (default 5; maximum 10)"},
				{Name: "before", Value: "ID", Short: "page before a retained decision UUID"},
			}},
		}}, {Name: "gate", Short: "Read or change the canary route enforcement mode", Subcommands: []cliSub{
			{Name: "get", Positionals: []string{"<slug>"}, Short: "Read the current gate mode and revision", Examples: []string{"gregale api route gate get my-api --json"}},
			{Name: "set", Positionals: []string{"<slug>"}, Short: "Change report or enforce mode using the current gate revision", Examples: []string{"gregale api route gate set my-api --mode enforce --expected-revision 0"}, Flags: []cliFlag{
				{Name: "mode", Value: "MODE", Short: "report (enforcement unavailable in preview)", Req: true, ClosedSet: []string{"report", "enforce"}},
				{Name: "expected-revision", Value: "N", Short: "current gate revision; 0 initially", Req: true},
			}},
		}}, {Name: "results", Positionals: []string{"<slug>"}, Short: "Read the latest automatic check with current freshness", Examples: []string{"gregale api route results my-api --release DEPLOYMENT_ID --wait --fail-on-requirements --json", "gregale api route results my-api --release DEPLOYMENT_ID --refresh --wait"}, Flags: []cliFlag{
			{Name: "changes", Short: "show finding changes against prior known evidence"},
			{Name: "deployment", Short: "app-owned deployment UUID", Value: "ID", Req: true},
			{Name: "expected-revision", Short: "require this current saved intent revision", Value: "N"},
			{Name: "refresh", Short: "queue a new check of current configuration"},
			{Name: "wait", Short: "wait for pending work to complete"},
			{Name: "timeout", Short: "maximum wait duration (default 2m; at most 10m)", Value: "DURATION"},
			{Name: "out", Short: "export the result to a new JSON file", Value: "PATH"},
			{Name: "fail-on-requirements", Short: "require completed, current and satisfied evidence"},
		}}, {Name: "check", Positionals: []string{"<slug>"}, Short: "Check saved requirements against a deployment and app policy", Examples: []string{"gregale api route check my-api --release DEPLOYMENT_ID --expected-revision 1 --fail-on-requirements --json"}, Flags: []cliFlag{
			{Name: "deployment", Short: "app-owned captured deployment UUID", Value: "ID", Req: true},
			{Name: "expected-revision", Short: "fail if the saved revision differs", Value: "N"},
			{Name: "format", Short: "human or markdown", Value: "FORMAT"},
			{Name: "out", Short: "save the JSON check to a new file", Value: "PATH"},
			{Name: "fail-on-requirements", Short: "exit 1 for violations or incomplete inventory evidence"},
		}}, {Name: "plan", Positionals: []string{"<slug>"}, Short: "Plan throttle and budget patches with route coverage", Notes: []string{"Uses concrete or captured-family coverage."}, Examples: []string{
			"gregale api route plan my-api --requirements gregale-routes.yaml --out route-plan.json",
			"gregale api route plan my-api --saved --release DEPLOYMENT_ID --expected-revision 1 --out repair.json",
			"gregale api route plan pr-42-api --requirements gregale-routes.yaml --throttle-burst 20 --fail-on-unresolved --json",
		}, Flags: []cliFlag{
			{Name: "requirements", Short: "versioned route requirements YAML or JSON; mutually exclusive with --saved", Value: "PATH"},
			{Name: "saved", Short: "use the app's saved requirements and bind their revision"},
			{Name: "expected-revision", Short: "require this saved requirements revision; requires --saved", Value: "N"},
			{Name: "out", Short: "save JSON plan to a new owner-readable file", Value: "PATH"},
			{Name: "throttle-burst", Short: "burst for new throttles without an existing policy", Value: "N"},
			{Name: "deployment", Short: "captured deployment UUID required for version 2 groups", Value: "ID"},
			{Name: "consolidate-budgets", Short: "combine compatible budgets within declared group prefixes, including uncaptured paths"},
			{Name: "fail-on-unresolved", Short: "exit 1 when requirements remain unresolved after proposed changes"},
		}}, {Name: "apply", Positionals: []string{"<slug>"}, Short: "Apply a reviewed server plan atomically and recover its receipt", Examples: []string{
			"gregale api route apply my-api --plan route-plan.json --confirm",
		}, Flags: []cliFlag{
			{Name: "plan", Short: "reviewed version 2 or 3 server plan JSON file", Value: "PATH", Req: true},
			{Name: "confirm", Short: "confirm application of every reviewed change", Req: true, Bool: true},
			{Name: "idempotency-key", Short: "stable retry key, defaults to plan SHA-256", Value: "KEY"},
		}}, {Name: "impact", Positionals: []string{"[<slug>]"}, Short: "Explain route impact between Git revisions", Notes: []string{"Supports FastAPI, Go HTTP, Express and Hono."}, Examples: []string{
			"gregale api route impact my-api --base origin/main --path . --entrypoint main:app",
			"gregale api route impact --base HEAD~1 --head HEAD --format markdown",
			"gregale api route impact --base origin/main --framework go-nethttp --path services/api --json",
			"gregale api route impact --base origin/main --framework node-http --path services/node-api --json",
			"gregale api route impact --base origin/main --fail-on-impact --fail-on-incomplete --json",
		}, Flags: []cliFlag{
			{Name: "base", Short: "baseline Git revision", Value: "REF", Req: true},
			{Name: "head", Short: "candidate Git revision (defaults to working tree)", Value: "REF"},
			{Name: "path", Short: "application source directory inside the repository", Value: "DIR"},
			{Name: "framework", Short: "source framework: auto, fastapi, go-nethttp, or node-http", Value: "FRAMEWORK", ClosedSet: []string{"auto", "fastapi", "go-nethttp", "node-http"}},
			{Name: "entrypoint", Short: "FastAPI module:variable (inferred when exactly one exists)", Value: "MODULE:VARIABLE"},
			{Name: "format", Short: "report format", Value: "text|markdown", ClosedSet: []string{"text", "markdown"}},
			{Name: "out", Short: "save JSON report to a new owner-readable file", Value: "PATH"},
			{Name: "fail-on-impact", Short: "exit 1 when routes were added, removed, or may be affected"},
			{Name: "fail-on-incomplete", Short: "exit 1 when static analysis is incomplete"},
		}}, {Name: "contract", Short: "Check source routes against a local OpenAPI contract", Notes: []string{"Routes are discovered statically."}, Subcommands: []cliSub{{
			Name: "check", Positionals: []string{"[<slug>]"}, Short: "Find source-only and contract-only routes", Notes: []string{"Path parameters are matched conservatively."},
			Examples: []string{
				"gregale api route contract check my-api --openapi openapi.yaml --base origin/main --fail-on-drift --json",
				"gregale api route contract check --openapi openapi.yaml --base HEAD --path services/api --framework go-nethttp --format markdown",
			}, Flags: []cliFlag{
				{Name: "openapi", Short: "local OpenAPI 3.0 or 3.1 document", Value: "FILE", Req: true},
				{Name: "base", Short: "baseline Git revision", Value: "REF", Req: true},
				{Name: "head", Short: "candidate Git revision (defaults to working tree)", Value: "REF"},
				{Name: "path", Short: "application source directory inside the repository", Value: "DIR"},
				{Name: "framework", Short: "source framework: auto, fastapi, go-nethttp, or node-http", Value: "FRAMEWORK", ClosedSet: []string{"auto", "fastapi", "go-nethttp", "node-http"}},
				{Name: "entrypoint", Short: "FastAPI module:variable (inferred when exactly one exists)", Value: "MODULE:VARIABLE"},
				{Name: "format", Short: "report format", Value: "text|markdown", ClosedSet: []string{"text", "markdown"}},
				{Name: "out", Short: "save JSON report to a new owner-readable file", Value: "PATH"},
				{Name: "fail-on-drift", Short: "exit 1 for confirmed source-only or contract-only routes"},
				{Name: "fail-on-incomplete", Short: "exit 1 when route or OpenAPI analysis is inconclusive"},
			},
		}}}},
	},
	{
		Name:    "env",
		DocSlug: "env",
		Short:   "Clone environments, sync .env files and roll back config changes",
		Flags:   []cliFlag{{Name: "app", Short: "app slug (defaults to linked context)", Value: "slug"}},
		Subcommands: []cliSub{
			{Name: "create", Short: "Clone a project environment; managed data is isolated by default", Positionals: []string{"<stage>"}, Examples: []string{"gregale env create staging --from production --full --wait"}, Flags: []cliFlag{
				{Name: "from", Short: "source environment", Value: "ENV", Req: true},
				{Name: "project", Short: "project slug (defaults to linked project)", Value: "SLUG"},
				{Name: "protected", Short: "protect the new environment"},
				{Name: "share-resources", Short: "use source managed data with fresh target credentials instead of isolating it"},
				{Name: "full", Short: "require complete configuration, workloads, policies and isolated data coverage; never fall back to a partial clone"},
				{Name: "wait", Short: "wait for a full clone operation to finish (requires --full)"},
				{Name: "timeout", Value: "SECONDS", Short: "maximum local wait time; the durable server operation continues after timeout"},
			}},
			{Name: "clone-status", Short: "Read clone progress before or after the target exists", Notes: []string{"A timeout exits 3 with a resume command; failed or compensated operations exit 1."}, Positionals: []string{"<operation-id>"}, Examples: []string{"gregale env clone-status <operation-id> --project shop --wait"}, Flags: []cliFlag{
				{Name: "project", Value: "SLUG", Short: "project slug (defaults to linked project)"},
				{Name: "wait", Short: "wait for the same durable clone operation to finish"},
				{Name: "timeout", Value: "SECONDS", Short: "maximum local wait time"},
			}},
			{Name: "resume-automation", Short: "Enable the automation a full clone copied paused into a stage", Notes: []string{"Enables the crons, event subscriptions and bucket notifications the clone copied paused.", "Only ones the source ran are enabled; ones the source had disabled, or changed since, stay as they are.", "Refused, changing nothing, when the enabled event subscriptions would pass the plan's cap."}, Positionals: []string{"<stage>"}, Examples: []string{"gregale env resume-automation staging --project shop"}, Flags: []cliFlag{
				{Name: "project", Value: "SLUG", Short: "project slug (defaults to linked project)"},
			}},
			{Name: "pull", Short: "Pull sealed-secret keys to a .env skeleton (values blank)", Examples: []string{"gregale env pull --app my-api", "gregale env pull --app my-api --env staging", "gregale env pull --app my-api --dry-run --json"}, Flags: []cliFlag{
				{Name: "dry-run", Short: "preview missing key skeletons and preserved local keys without writing files", Bool: true},
				{Name: "app", Short: "app slug (defaults to linked context)", Value: "slug"},
				{Name: "scope", Short: "env scope (defaults to linked project environment)", Value: "SCOPE"},
				{Name: "o", ShortName: "o", Short: "output file (default .env)", Value: "PATH"},
			}},
			{Name: "push", Short: "Push KEY=VALUE pairs as sealed secrets or plain variables", Notes: []string{"Use --restart to apply them now.", "With --plain the pairs stay readable; a value that looks like a credential stops the push."}, Examples: []string{"gregale env push --app my-api --dry-run", "printf 'LOG_LEVEL=info\\n' | gregale env push --app my-api --from-stdin --plain", "gregale env push --app my-api --restart"}, Flags: []cliFlag{
				{Name: "wait-for-ack", Short: "wait for application acknowledgements for uploaded keys", Bool: true},
				{Name: "timeout", Short: "restart and acknowledgement wait limit after uploading (default 2m; requires --wait-for-ack)", Value: "DURATION"},
				{Name: "dry-run", Short: "preview key changes, scan findings, and quota without uploading or restarting", Bool: true},
				{Name: "app", Short: "app slug (defaults to linked context)", Value: "slug"},
				{Name: "scope", Short: "env scope (defaults to linked project environment)", Value: "SCOPE"},
				{Name: "f", ShortName: "f", Short: "input file (default .env)", Value: "PATH"},
				{Name: "from-stdin", Short: "read KEY=VALUE pairs from stdin"},
				{Name: "restart", Short: "restart app after applying changes (otherwise changes apply on next cold wake)"},
				{Name: "secret-scan", Short: "note pairs that look like credentials (all values are sealed)", Value: "MODE", ClosedSet: []string{"on", "off", "strict", "source-tree"}},
				{Name: "no-guard", Short: "do not open a config guard for these changes", Bool: true},
				{Name: "plain", Short: "store the pairs as readable, non-secret variables; refuses values that look like credentials", Bool: true},
			}},
			{Name: "import", Short: "Import secrets from Doppler, 1Password, AWS Secrets Manager or Vault, sealed", Positionals: []string{"<source>"}, Notes: []string{"Runs the provider's own CLI with your login; Gregale never stores provider credentials.", "Existing keys are skipped unless --overwrite; --dry-run shows the plan without writing."}, Examples: []string{"gregale env import doppler:shop/prd --app my-api --dry-run", "gregale env import op://Production/stripe --secret-group stripe-live", "gregale env import aws-sm:prod/my-api --app my-api --env production --restart", "gregale env import vault:secret/shop --project-env shop/staging"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked context)", Value: "slug"},
				{Name: "scope", Short: "env scope (defaults to linked project environment)", Value: "SCOPE"},
				{Name: "project-env", Short: "import into a project environment", Value: "PROJECT/ENV"},
				{Name: "secret-group", Short: "import into an existing secret group", Value: "NAME"},
				{Name: "org", Short: "organization that owns the secret group", Value: "ORG"},
				{Name: "overwrite", Short: "replace keys that already exist (old value stays in history)", Bool: true},
				{Name: "only", Short: "import just these comma-separated keys (after --prefix)", Value: "KEYS"},
				{Name: "prefix", Short: "prepend this to every imported key", Value: "PREFIX"},
				{Name: "skip-invalid", Short: "skip source keys that are not valid Gregale keys", Bool: true},
				{Name: "key", Short: "store a whole AWS secret string under this key", Value: "NAME"},
				{Name: "restart", Short: "restart the app, or the group's linked apps, after importing", Bool: true},
				{Name: "dry-run", Short: "show what would be created, skipped or overwritten", Bool: true},
			}},
			{Name: "diff", Short: "Render the env-diff matrix (presence / value-equality across scopes)", Examples: []string{"gregale env diff --app my-api", "gregale env diff --app my-api --json"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked context)", Value: "slug"},
			}},
			{Name: "history", Short: "List env and secret revisions and the config guard's verdicts", Examples: []string{"gregale env history --app my-api", "gregale env history --app my-api --env staging --json"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked context)", Value: "slug"},
				{Name: "scope", Short: "env scope (defaults to linked project environment)", Value: "SCOPE"},
				{Name: "limit", Short: "revisions to show (1-100, default 20)", Value: "N"},
			}},
			{Name: "rollback", Short: "Restore a scope's variables to a config revision", Notes: []string{"Applied as one guarded change. Secrets come back from sealed history (kept 30 days, 10 values per key); one no longer kept is listed, not restored."}, Positionals: []string{"<revision>"}, Examples: []string{"gregale env rollback 12 --app my-api", "gregale env rollback 12 --app my-api --yes"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked context)", Value: "slug"},
				{Name: "scope", Short: "env scope (defaults to linked project environment)", Value: "SCOPE"},
				{Name: "yes", Short: "skip the typed confirmation", Bool: true},
				{Name: "no-guard", Short: "do not open a config guard for the rollback", Bool: true},
			}},
			{Name: "exec", Short: "Run a local command with a non-production environment", Positionals: []string{"<command>", "[arg...]"}, Notes: []string{
				"Sealed values are opened and merged over your shell's environment for the command only; nothing is written to disk.",
				"Production and protected environments are refused. Needs an owner or admin and a current authenticator code, asked for in a terminal.",
				"Each open is recorded in the account's security log; 30 opens per person per hour.",
			}, Examples: []string{"gregale env exec --env development -- npm run dev", "gregale env exec --app api --env staging -- python manage.py shell"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked context)", Value: "slug"},
				{Name: "env", Short: "environment (defaults to linked project environment)", Value: "NAME"},
				{Name: "scope", Short: "alias for --env", Value: "NAME"},
				{Name: "mfa-code", Short: "current authenticator code (asked for in a terminal)", Value: "CODE"},
			}},
		},
	},
	{
		Name:      "init",
		DocSlug:   "init",
		Short:     "Scaffold a project from a built-in template",
		Examples:  []string{"gregale init --list", "gregale init --template hello-node --path ./my-api", "gregale init --agents --name my-api"},
		HelpNotes: []string{"--agents sets up an existing project for coding agents: it adds a Gregale section to AGENTS.md, makes an existing CLAUDE.md import AGENTS.md, and points Gemini CLI at AGENTS.md in a project with a .gemini folder. Codex, Cursor and Antigravity read AGENTS.md on their own. A second run replaces the section in place."},
		Flags: []cliFlag{
			{Name: "template", Short: "template name (required unless --agents)", Value: "NAME", ClosedSet: templateNames13},
			{Name: "path", Short: "target directory (required unless --agents, which defaults to .)", Value: "DIR"},
			{Name: "deploy", Short: "deploy after scaffolding"},
			{Name: "name", Short: "app slug used with --deploy, or the app --agents deploys (default: the linked app, else the directory name)", Value: "SLUG"},
			{Name: "agents", Short: "set up an existing project for coding agents instead of scaffolding one", Bool: true},
			{Name: "dry-run", Short: "with --agents, show the changes without writing them", Bool: true},
			{Name: "secrets-file", Short: "seal KEY=VALUE pairs before the first deployment (requires --deploy)", Value: "PATH"},
			{Name: "list", Short: "list available templates"},
			{Name: "no-mcp", Short: "do not write .mcp.json, which offers Gregale's MCP server to agents opened in the project"},
		},
	},
	{
		Name:        dispatchInspect,
		DocSlug:     "inspect",
		Short:       "Explain an app's health from runtime, release, data and scaling",
		Examples:    []string{"gregale inspect my-api", "gregale inspect my-api --watch", "gregale inspect my-api --follow --interval 5s --timeout 10m --json", "gregale inspect my-api --upstreams"},
		Positionals: []string{"[<slug>]"},
		// Leaf-selectors are flags on this verb, not positional
		// sub-verbs (issue #952 UX: `gregale inspect <slug>
		// --upstreams`). The bare form renders the application-
		// intelligence summary. Future leaves (--env, --crons,
		// --instances) add another `cliFlag` entry below. The
		// completion backend and man-page renderer read this
		// Flags block to surface the right verb shape.
		Flags: []cliFlag{
			{Name: "upstreams", Short: "List data upstreams captured for this app"},
			{Name: "scope", Short: "filter by scope (defaults to linked project environment; used with --upstreams)", Value: "scope"},
			{Name: "errors", Short: "show the latest failed deployment's persisted error explanation"},
			{Name: "watch", Short: "watch summary changes using read-only requests; incompatible with --upstreams and --errors"},
			{Name: "interval", Short: "time between watch reads (default 5s; 1s..1h); requires --watch", Value: "DURATION"},
			{Name: "timeout", Short: "watch duration (default 0: until Ctrl-C); requires --watch", Value: "DURATION"},
			{Name: "json", Short: "print summary JSON, or JSON Lines events with --watch"},
		},
	},
	{
		Name:     "invoke",
		DocSlug:  "invoke",
		Examples: []string{"gregale invocation run api --wait --timeout 2m --payload @request.json"},
		Short:    "Call an app or function once to smoke-test it",
		Flags: []cliFlag{
			{Name: "async", Short: "enqueue once and return status_url unless --wait"},
			{Name: "wait", Short: "wait for the invocation result; implies --async"},
			{Name: "timeout", Short: "local wait duration (default 0: until Ctrl-C); requires --wait", Value: "DURATION"},
			{Name: "interval", Short: "time between status checks (default 1s); requires --wait", Value: "DURATION"},
			{Name: "idempotency-key", Short: "stable key for retrying the same submission within server retention; requires --async or --wait", Value: "KEY"},
			{Name: "payload", Short: "JSON payload (inline | @file | -)", Value: "J|@file|-"},
			{Name: "method", Short: "HTTP method (default POST, or the function handler's)", Value: "METHOD"},
			{Name: "path", Short: "URL path (default /, or the function handler's)", Value: "PATH"},
			{Name: "on-success-webhook", Short: "app webhook id for completed invocation callbacks", Value: "ID"},
			{Name: "on-failure-webhook", Short: "app webhook id for failed or dead-lettered callbacks", Value: "ID"},
			{Name: "work-policy", Short: "named app work policy for async invocation", Value: "NAME"},
			{Name: "work-key", Short: "JSON scalar application key for async invocation", Value: "JSON"},
			{Name: "work-fairness-key", Short: "JSON scalar fairness group for async invocation", Value: "JSON"},
		},
		Positionals: []string{"[<slug>]"},
		HelpNotes:   []string{"Reuse an idempotency key only with the same async request within the server's 24-hour replay window. Use a new key for new work."},
	},
	{
		Name:    "run",
		DocSlug: "run",
		Short:   "Run code, or one command from an image, in a disposable sandbox",
		// Prod hunt r107: code runs come first; image runs are off on some
		// installations.
		Examples: []string{
			"gregale run --runtime python313 --source 'print(42)'",
			"gregale run --runtime node22 --file ./script.js",
			"gregale run --image alpine echo hello",
			"gregale run --image python:3.12-slim -e MODE=batch python -c 'print(42)'",
			"gregale run -it --image alpine sh",
			"gregale run -u nobody -w /data --env-file .env alpine env",
			"printf '%s' \"$TOKEN\" | gregale run --registry-username ci --registry-password-stdin ghcr.io/acme/tool:1.4 --version",
			"gregale run --docker-config ~/.docker ghcr.io/acme/tool:1.4 --version",
		},
		Flags: []cliFlag{
			{Name: "customer-ref", Short: "customer attribution; bindings determine narrow caller identity", Value: "REF"},
			{Name: "image", Short: "run one command from this OCI image in a fresh microVM; arguments after the flags replace the image CMD; the image can also be the first positional argument", Value: "REF"},
			{Name: "interactive", Short: "with --image, attach stdin and relay the session until the command exits (-i)"},
			{Name: "tty", Short: "with --image --interactive, give the command a terminal (-t; -it for both)"},
			{Name: "entrypoint", Short: "with --image, override the image ENTRYPOINT; with --dir, the bundle file to execute", Value: "CMD|FILE"},
			{Name: "env", Short: "with --image, KEY=VALUE environment variable, or KEY to pass the local value (repeatable; -e)", Value: "KEY[=VALUE]"},
			{Name: "env-file", Short: "with --image, read KEY=VALUE lines from a file, docker env-file format (repeatable)", Value: "FILE"},
			{Name: "user", Short: "with --image, run as name|uid[:group|gid] instead of the image USER (-u)", Value: "USER"},
			{Name: "workdir", Short: "with --image, absolute working directory instead of the image WORKDIR (-w)", Value: "DIR"},
			{Name: "registry-username", Short: "with --image, username for a private registry; the password comes from --registry-password-stdin, $GREGALE_REGISTRY_PASSWORD or a prompt", Value: "USER"},
			{Name: "registry-password-stdin", Short: "with --registry-username, read the registry password or token from stdin"},
			{Name: "docker-config", Short: "with --image, use the credentials `docker login` stored for the image's registry, from this config.json or its directory, including credential helpers", Value: "PATH"},
			{Name: "ram", Short: "with --image, memory in MB (default: Job default)", Value: "MB"},
			{Name: "timeout", Short: "with --image, task deadline (default: the plan's Job ceiling)", Value: "D"},
			{Name: "pull", Short: "with --image, re-pull a cached tag (always) or reuse it (missing)", Value: "P", ClosedSet: []string{"missing", "always"}},
			{Name: "detach", Short: "with --image, queue the run and print its id without waiting (-d); otherwise output streams live"},
			{Name: "workflow-id", Short: "caller-generated workflow grouping id", Value: "ID"},
			{Name: "step-label", Short: "short label for this step within --workflow-id", Value: "LABEL"},
			{Name: "idempotency-key", Short: "with source Runs, stable key for retrying the same submission", Value: "KEY"},
			{Name: "execution-class", Short: "standard or extended (up to five minutes)", Value: "CLASS", ClosedSet: []string{"standard", "extended"}},
			{Name: "environment", Short: "immutable ready dependency environment ID", Value: "UUID"},
			{Name: "profile", Short: "preinstalled dependencies (data requires python313)", Value: "P", ClosedSet: []string{"standard", "python-data-v1"}},
			{Name: "runtime", Short: "runtime (node22|node24|python312|python313)", Value: "R", ClosedSet: []string{"node22", "node24", "python312", "python313"}},
			{Name: "source", Short: "inline source code", Value: "CODE"},
			{Name: "file", Short: "source file (regular file only)", Value: "PATH"},
			{Name: "input", Short: "JSON input (inline | @file | -)", Value: "J|@file|-"},
			{Name: "timeout-ms", Short: "execution timeout", Value: "N"},
			{Name: "memory-mb", Short: "memory limit", Value: "N"},
			{Name: "cpu-millicores", Short: "CPU limit", Value: "N"},
			{Name: "ephemeral-disk-mb", Short: "ephemeral scratch size", Value: "N"},
			{Name: "max-output-bytes", Short: "combined output cap", Value: "N"},
			{Name: "input-file", Short: "data file below context.input_dir (repeatable)", Value: "PATH=LOCAL_FILE"},
			{Name: "artifact-storage", Short: "inline or stored output files", Value: "MODE"},
			{Name: "max-artifact-bytes", Short: "stored output byte budget", Value: "BYTES"},
			{Name: "input-schema", Short: "input JSON Schema file", Value: "PATH"},
			{Name: "result-schema", Short: "result JSON Schema file", Value: "PATH"},
			{Name: "output-file", Short: "output file below context.output_dir to export (repeatable)", Value: "PATH"},
			{Name: "output-dir", Short: "save artifacts locally; implies --wait", Value: "DIR"},
			{Name: "wait", Short: "wait for terminal result"},
			{Name: "watch", Short: "stream live output while waiting"},
			{Name: "poll-interval", Short: "status polling interval with --wait", Value: "D"},
			{Name: "wait-timeout", Short: "maximum client wait duration", Value: "D"},
		},
		Subcommands: []cliSub{runDeliveriesCLISubcommand(), runControlsCLISubcommand(), runHistoryCLISubcommand(), runTasksCLISubcommand(), {Name: "environments", Short: "Build and manage immutable dependency environments", Subcommands: []cliSub{
			{Name: "build", Short: "Build pinned dependencies in an isolated builder VM", Flags: []cliFlag{{Name: "runtime", Value: "RUNTIME"}, {Name: "requirements", Value: "PATH"}, {Name: "package-json", Value: "PATH"}, {Name: "package-lock", Value: "PATH"}, {Name: "system-package", Value: "NAME=VERSION-rN", Short: "exact Wolfi package pin; repeatable"}, {Name: "wait", Bool: true}, {Name: "wait-timeout", Value: "DURATION"}}},
			{Name: "list", Short: "List retained environments"},
			{Name: "get", Short: "Read an environment receipt", Positionals: []string{"<id>"}},
			{Name: "logs", Short: "Read or follow retained build diagnostics", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "after", Value: "SEQUENCE"}, {Name: "follow", Bool: true}, {Name: "wait-timeout", Value: "DURATION"}}},
			{Name: "delete", Short: "Retire an environment after its active Runs finish", Positionals: []string{"<id>"}},
		}}},
	},
	{
		Name:    "runs",
		DocSlug: "runs",
		Short:   "List, inspect or cancel sandbox runs",
		Subcommands: []cliSub{
			{Name: "list", Short: "List runs", Flags: []cliFlag{
				{Name: "limit", Short: "maximum number of runs (1..200)", Value: "N"},
				{Name: "offset", Short: "number of matching runs to skip", Value: "N"},
				{Name: "status", Short: "filter by lifecycle status", Value: "STATUS", ClosedSet: []string{"queued", "restoring", "running", "succeeded", "failed", "timed_out", "out_of_memory", "cancelled"}},
				{Name: "workflow-id", Short: "filter by caller-generated workflow id", Value: "ID"},
			}},
			{Name: "capabilities", Short: "Show which runtimes isolated runs can use on your plan"},
			{Name: "workflow", Short: "Show workflow status or manage an agent-owned Runs plan", Positionals: []string{"<workflow-id>"}, Subcommands: []cliSub{
				{Name: "watch", Short: "Watch durable pipeline progress without cancelling work", Positionals: []string{"<pipeline-id>"}, Flags: []cliFlag{{Name: "after", Short: "resume after this durable event sequence (default 0)", Value: "CURSOR"}}},
				{Name: "rerun", Short: "Create an explicit rerun of failed branches", Positionals: []string{"<pipeline-id>", "<new-workflow-id>", "<original-manifest.json>"}, Flags: []cliFlag{{Name: "repeat-steps", Short: "acknowledge every previously started affected step", Value: "LABELS"}}},
				{Name: "run", Short: "Run, resume, or preview a disposable Runs plan", Flags: []cliFlag{
					{Name: "manifest", Short: "JSON workflow plan file", Req: true, Value: "PLAN.json"},
					{Name: "managed", Short: "continue a bounded Run DAG on the control plane after this client exits"},
					{Name: "dry-run", Short: "validate and preview without creating Runs"},
					{Name: "poll-interval", Short: "status polling interval", Value: "D"},
					{Name: "wait-timeout", Short: "maximum client wait duration", Value: "D"},
				}, Examples: []string{"gregale sandbox workflow run --manifest incident.json --json"}},
			}},
			{Name: "artifacts", Short: "Save output artifacts from a successful run", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "output-dir", Short: "local destination (required)", Value: "DIR"}}},
			{Name: "get", Short: "Show one run", Positionals: []string{"<id>"}},
			{Name: "status", Short: "Show one run (alias for get)", Positionals: []string{"<id>"}},
			{Name: "cancel", Short: "Cancel one run", Positionals: []string{"<id>"}},
		},
		Positionals: []string{"<id>"},
	},
	{
		Name:    "sandbox-templates",
		DocSlug: "sandbox-templates",
		Short:   "Build sandbox templates from an E2B-style Dockerfile directory",
		Subcommands: []cliSub{
			{Name: "build", Short: "Build a template from e2b.toml and e2b.Dockerfile", Positionals: []string{"[<dir>]"}, Examples: []string{"gregale sandbox template publish ./my-template"}, Flags: []cliFlag{
				{Name: "name", Short: "template name (default: e2b.toml template_name, else the directory name)", Value: "NAME"},
				{Name: "dockerfile", Short: "Dockerfile inside the directory (default: e2b.toml dockerfile, else e2b.Dockerfile, else Dockerfile)", Value: "FILE"},
				{Name: "start-cmd", Short: "command a session runs in the background at boot (default: e2b.toml start_cmd)", Value: "CMD"},
				{Name: "ready-cmd", Short: "command polled until it exits 0 before a session is ready (default: e2b.toml ready_cmd)", Value: "CMD"},
				{Name: "ready-timeout", Short: "seconds the ready command may take (default 60)", Value: "S"},
				{Name: "no-wait", Short: "queue the build and return", Bool: true},
				{Name: "wait-timeout", Short: "maximum time to wait for the build", Value: "D"},
			}},
			{Name: subList, Short: "List sandbox templates"},
			{Name: subGet, Short: "Show one template and its newest build", Positionals: []string{"<name>"}},
			{Name: subRm, Short: "Delete a template; running sessions keep their copy", Positionals: []string{"<name>"}},
		},
	},
	{
		// ADR-20261122132055 step 10.
		Name:    "sandbox-sessions",
		DocSlug: "sandbox-sessions",
		Short:   "Create, list, pause, resume, fork and close sandbox sessions",
		Subcommands: []cliSub{
			{Name: subCreate, Short: "Queue sessions alike; --count above 1 is one batch, admitted whole or not at all", Flags: []cliFlag{
				{Name: "count", Short: "sessions to start, within the plan's SandboxBatchCreateMax", Value: "N"},
				{Name: "preset", Short: "the harness preset (default codex)", Value: "P"},
				{Name: "template", Short: "start from this sandbox template's newest build", Value: "T"},
				{Name: "kind", Short: "ephemeral (default) or persistent", Value: "KIND", ClosedSet: []string{"ephemeral", "persistent"}},
				{Name: "ram-mb", Short: "VM memory in MB, within the plan", Value: "N"},
				{Name: "label", Short: "label K=V (repeatable)", Value: "K=V"},
				{Name: "network", Short: "egress: none, registries (default) or web", Value: "MODE", ClosedSet: []string{"none", "registries", "web"}},
				{Name: "egress-proxy", Short: "a web session leaves through this egress proxy (see sandbox browser proxies)", Value: "NAME"},
				{Name: "browser", Short: "boot the sandbox browser in the session", Bool: true},
				{Name: "record", Short: "record the browser session", Bool: true},
				{Name: "max-actions", Short: "the most browser actions the session runs (default: the plan's)", Value: "N"},
				{Name: "lifetime", Short: "end the session after this long (default: the plan's longest)", Value: "DURATION"},
				{Name: "profile", Short: "start the browser with this saved browser profile", Value: "NAME"},
				{Name: "profile-org", Short: "the organization that owns --profile", Value: "ORG"},
				{Name: "profile-mode", Short: "read_write (default) or read_only", Value: "MODE", ClosedSet: []string{"read_write", "read_only"}},
				{Name: "locale", Short: "the browser's or desktop's language, such as de-DE", Value: "TAG"},
				{Name: "timezone", Short: "the browser's or desktop's IANA timezone, such as Europe/Berlin", Value: "ZONE"},
				{Name: "geolocation", Short: "the browser's location: LAT,LONG[,ACCURACY_METRES]", Value: "LAT,LONG"},
				{Name: "device", Short: "the browser renders as this device (see sandbox browser devices list)", Value: "NAME"},
				{Name: "viewport", Short: "the browser's viewport, in place of --device", Value: "WxH[@SCALE]"},
				{Name: "mobile", Short: "with --viewport: a mobile layout with touch", Bool: true},
				{Name: "user-agent", Short: "the browser's user agent, over the device's; {chrome} is its version", Value: "UA"},
				{Name: "cli-app", Short: "grant the guest CLI read-only access to this personal app"},
				{Name: "capture-bodies", Short: "the browser also keeps response and request bodies in its network capture", Bool: true},
				{Name: "dialogs", Short: "how the browser answers pages' JavaScript dialogs (default: OK alerts, cancel questions)", Value: "POLICY",
					ClosedSet: []string{"accept", "dismiss", "leave"}},
			}, Examples: []string{"gregale sandbox session create --count 20 --label eval=run-7",
				"gregale sandbox session create --network web --browser --locale de-DE --timezone Europe/Berlin --geolocation 52.52,13.405",
				"gregale sandbox session create --network web --browser --device iphone-15",
				"gregale sandbox session create --network web --browser --viewport 768x1024@2 --mobile",
				"gregale sandbox session create --network web --egress-proxy office",
				"gregale sandbox session create --network web --browser --profile crm --profile-org acme --max-actions 50 --lifetime 30m"}},
			{Name: subList, Short: "List sandbox sessions, newest first", Flags: []cliFlag{
				{Name: "paused", Short: "only paused persistent sessions", Bool: true},
				{Name: "state", Short: "only sessions in this state", Value: "STATE"},
				{Name: "limit", Short: "sessions per page (default 50)", Value: "N"},
			}, Examples: []string{"gregale sandbox session list --paused"}},
			{Name: subGet, Short: "Show one session", Positionals: []string{"<id>"}},
			{Name: "pause", Short: "Pause a persistent session, keeping its memory and /workspace", Positionals: []string{"<id>"}, Flags: []cliFlag{
				{Name: "no-wait", Short: "ask and return without waiting", Bool: true},
				{Name: "wait-timeout", Short: "maximum time to wait", Value: "D"},
			}},
			{Name: "resume", Short: "Resume a paused session", Positionals: []string{"<id>"}, Flags: []cliFlag{
				{Name: "no-wait", Short: "ask and return without waiting", Bool: true},
				{Name: "wait-timeout", Short: "maximum time to wait", Value: "D"},
			}},
			{Name: "fork", Short: "Start sessions from a session's memory and /workspace", Positionals: []string{"<id>"}, Flags: []cliFlag{
				{Name: "count", Short: "sessions to start, within the plan's SandboxForkMax", Value: "N"},
				{Name: "kind", Short: "the forks' kind: ephemeral (default) or persistent", Value: "KIND", ClosedSet: []string{"ephemeral", "persistent"}},
			}, Examples: []string{"gregale sandbox session fork 0b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10 --count 3"}},
			{Name: "port-forward", Short: "Forward a local port to a TCP port inside a session", Positionals: []string{"<id>", "<port>"},
				Notes: []string{"Each local connection opens a TCP tunnel authorized by the session token; a paused persistent session resumes on the first one."},
				Flags: []cliFlag{
					{Name: "local-port", Short: "local port to listen on (default: the session port, or any free one)", Value: "N"},
					{Name: "address", Short: "local address to listen on (default 127.0.0.1)", Value: "ADDR"},
				}, Examples: []string{"gregale sandbox session port-forward 0b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10 5432"}},
			{Name: subRm, Short: "Close a session; its memory and workspace go with it", Positionals: []string{"<id>"}},
		},
	},
	{
		// ADR-20261128180713: live view and saved browser profiles.
		Name:    "sandbox-browser",
		DocSlug: "sandbox-browser",
		Short:   "Watch or take over a sandbox browser; manage profiles and recordings",
		Subcommands: []cliSub{
			{Name: "live", Short: "Print a live view link for a person to open", Positionals: []string{"<sandbox-id>"},
				Notes:    []string{"The link carries a short-lived token; give it to the person who should watch, not to a model."},
				Flags:    []cliFlag{{Name: "control", Short: "let the person take over; agent actions are refused while they hold it", Bool: true}},
				Examples: []string{"gregale sandbox browser watch 0b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10 --control"}},
			{Name: "profiles", Short: "List, create or delete saved browser profiles, yours or an organization's", Subcommands: []cliSub{
				{Name: subList, Short: "List saved browser profiles and the session holding each",
					Flags: []cliFlag{{Name: "org", Short: "an organization's profiles", Value: "ORG"}}},
				{Name: subCreate, Short: "Create an organization's empty profile (owners and admins)", Positionals: []string{"<name>"},
					Flags:    []cliFlag{{Name: "org", Short: "the organization (required)", Value: "ORG"}},
					Examples: []string{"gregale sandbox browser profiles create crm --org acme"}},
				{Name: subRm, Short: "Delete a profile; refused while a live session holds it", Positionals: []string{"<name>"},
					Flags: []cliFlag{{Name: "org", Short: "an organization's profile", Value: "ORG"}}},
			}},
			// ADR-20261201081510: browser session recordings.
			{Name: "recordings", Short: "List, show, download or delete browser session recordings", Subcommands: []cliSub{
				{Name: subList, Short: "List recordings, newest first",
					Flags: []cliFlag{{Name: "before", Short: "list recordings started before a page's next", Value: "NEXT"}}},
				{Name: subGet, Short: "Show a session's recording and its replay link", Positionals: []string{"<sandbox-id>"}},
				{Name: "download", Short: "Save a recording and a replay page that plays it offline", Positionals: []string{"<sandbox-id>"},
					Flags:    []cliFlag{{Name: "out", Short: "the folder to write (default: recording-<sandbox-id>)", Value: "DIR"}},
					Examples: []string{"gregale sandbox browser recordings download 0b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10 --out ./run-42"}},
				{Name: subRm, Short: "Delete a recording", Positionals: []string{"<sandbox-id>"}},
			}},
			// ADR-20261202083459 §1: customer egress proxies.
			{Name: "proxies", Short: "Add, list or delete egress proxies web sessions leave through", Subcommands: []cliSub{
				{Name: subList, Short: "List egress proxies, without their URLs"},
				{Name: "add", Short: "Add an egress proxy; its URL is read from stdin", Positionals: []string{"<name>"},
					Notes: []string{"Paid plans only. The URL may carry credentials, so it is never an argument; it is sealed at rest and never shown again.",
						"Gregale's blocked ranges and mail ports still apply before traffic reaches the proxy."},
					Flags: []cliFlag{{Name: "accept-aup", Short: "accept the AUP's egress proxy addendum (required)", Bool: true},
						{Name: "country", Short: "the ISO country the proxy exits in: sessions default to its language and timezone", Value: "CC"}},
					Examples: []string{"gregale sandbox browser proxies add office --accept-aup < proxy-url.txt",
						"gregale sandbox browser proxies add berlin --accept-aup --country DE < proxy-url.txt"}},
				{Name: subRm, Short: "Delete an egress proxy; refused while a session that has not ended uses it", Positionals: []string{"<name>"}},
			}},
			// ADR-20261206083500 §5: the browser's network and console capture.
			{Name: "requests", Short: "List a browser session's recent requests: status, timing and redacted headers", Positionals: []string{"<sandbox-id>"},
				Flags: []cliFlag{
					{Name: "limit", Short: "most requests a read lists, 1-500 (default 100)", Value: "N"},
					{Name: "after", Short: "continue from a previous read's next_after", Value: "CURSOR"},
					{Name: "url-contains", Short: "only requests whose URL contains this", Value: "TEXT"},
					{Name: "errors", Short: "only failed requests and statuses of 400 or more", Bool: true},
					{Name: "follow", Short: "keep reading, printing each request once it ends, until interrupted", Bool: true},
				}, Examples: []string{"gregale sandbox browser requests 0b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10 --errors"}},
			{Name: "logs", Short: "List a browser session's console messages and uncaught errors", Positionals: []string{"<sandbox-id>"},
				Flags: []cliFlag{
					{Name: "limit", Short: "most entries a read lists, 1-500 (default 100)", Value: "N"},
					{Name: "after", Short: "continue from a previous read's next_after", Value: "CURSOR"},
					{Name: "level", Short: "least level: all (default), warning or error", Value: "LEVEL", ClosedSet: []string{"all", "warning", "error"}},
					{Name: "follow", Short: "keep reading new entries until interrupted", Bool: true},
				}, Examples: []string{"gregale sandbox browser logs 0b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10 --level error --follow"}},
			{Name: "read", Short: "Print one captured request's response body", Positionals: []string{"<sandbox-id>"},
				Notes: []string{"Bodies are kept only by sessions created with --capture-bodies."},
				Flags: []cliFlag{
					{Name: "entry", Short: "the request's seq, from requests (required)", Value: "SEQ"},
					{Name: "output", Short: "write the body to this file instead of stdout", Value: "FILE"},
				}, Examples: []string{"gregale sandbox browser read 0b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10 --entry 42"}},
			{Name: "export", Short: "Write a browser session's captured requests as a HAR file in its workspace", Positionals: []string{"<sandbox-id>"},
				Flags:    []cliFlag{{Name: "path", Short: "where to write it, under /workspace, ending .har", Value: "PATH"}},
				Examples: []string{"gregale sandbox browser export 0b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10 --path /workspace/checkout.har"}},
			// ADR-20261206152828 §3: answer a JavaScript dialog left open.
			{Name: "respond", Short: "Answer the JavaScript dialog open on a browser session's active tab", Positionals: []string{"<sandbox-id>", "<accept|dismiss>"},
				Notes:    []string{"A session answers dialogs itself unless it was created with --dialogs leave or a person holds control in its live view."},
				Flags:    []cliFlag{{Name: "text", Short: "with accept: the answer to a prompt", Value: "TEXT"}},
				Examples: []string{"gregale sandbox browser respond 0b0e6a1c-2f6a-4c8e-9d43-6f3f1d2a9b10 accept --text 'Ada Lovelace'"}},
			// ADR-20261205144118 §2: device presets for --device.
			{Name: "devices", Short: "The device presets a browser session can render as", Subcommands: []cliSub{
				{Name: subList, Short: "List the device presets: size, scale and whether each is mobile",
					Examples: []string{"gregale sandbox browser devices list"}},
			}},
			// ADR-20261202083459 §3: CAPTCHA alerts also go to channels.
			{Name: "captcha-channels", Short: "Choose the notification channels that get CAPTCHA alerts, beside the email", Subcommands: []cliSub{
				{Name: subList, Short: "List the channels that get CAPTCHA alerts"},
				{Name: "set", Short: "Replace them with these channels, by name", Positionals: []string{"<channel>..."},
					Examples: []string{"gregale sandbox browser captcha set ops-slack"}},
				{Name: "clear", Short: "Send CAPTCHA alerts by email only"},
			}},
		},
	},
	{
		// ADR-20261124075005 amendment 10: saved desktop profiles.
		Name:    "sandbox-desktop",
		DocSlug: "sandbox-desktop",
		Short:   "Manage sandbox desktop profiles",
		Subcommands: []cliSub{
			{Name: "profiles", Short: "List or delete saved desktop profiles (a desktop's home between sessions)", Subcommands: []cliSub{
				{Name: subList, Short: "List saved desktop profiles and the session holding each"},
				{Name: subRm, Short: "Delete a profile; refused while a live session holds it", Positionals: []string{"<name>"}},
			}},
		},
	},
	{
		// ADR-20261027090016 amendment 2. The internal agents capability
		// (pkg/productcap/catalog.json) keeps it out of customer discovery.
		Name:    "agents",
		DocSlug: "agents",
		Short:   "Approve or deny the tool calls a hosted agent run waits on",
		Subcommands: []cliSub{
			{Name: "runs", Short: "Decide a run's tool calls that need approval", Subcommands: []cliSub{
				{Name: "approvals", Short: "List a run's approvals, oldest first", Positionals: []string{"<run-id>"},
					Notes:    []string{"ARGUMENTS is the agent's own summary of the call, shortened to one line; --json prints it whole with the SHA-256 of the exact arguments."},
					Flags:    []cliFlag{{Name: "json", Short: "Print JSON", Bool: true}},
					Examples: []string{"gregale agent run approval list run_0123"}},
				{Name: "approve", Short: "Let a pending call go ahead", Positionals: []string{"<run-id>", "<approval-id>"},
					Notes: []string{"A decision is taken once, while the approval is pending; a decided or expired approval is refused."},
					Flags: []cliFlag{
						{Name: "note", Short: "note recorded with the decision", Value: "TEXT"},
						{Name: "json", Short: "Print JSON", Bool: true},
					},
					Examples: []string{"gregale agent run approve run_0123 apr_0456 --note \"looks right\""}},
				{Name: "deny", Short: "Refuse a pending call; the tool fails", Positionals: []string{"<run-id>", "<approval-id>"},
					Flags: []cliFlag{
						{Name: "note", Short: "note recorded with the decision", Value: "TEXT"},
						{Name: "json", Short: "Print JSON", Bool: true},
					},
					Examples: []string{"gregale agent run deny run_0123 apr_0456 --note \"wrong repository\""}},
			}},
		},
	},
	{
		Name:    "invocations",
		DocSlug: "invocations",
		Short:   "List, inspect and wait on invocations across your account",
		Subcommands: []cliSub{
			{Name: "list", output: cliOutputInvocationList, Short: "List invocations", Flags: []cliFlag{
				{Name: "limit", Short: "page size (1-100, default 50)", Value: "N"},
				{Name: "cursor", Short: "opaque cursor from a prior page", Value: "CURSOR"},
				{Name: "before", Short: "alias for --cursor", Value: "CURSOR"},
				{Name: "all", Short: "walk every page using --limit and --cursor"},
				{Name: "stream", Short: "emit JSON Lines as pages arrive; stdout requires --json --all", Bool: true},
				{Name: "output", Short: "publish a new JSON Lines file after all pages complete; requires --all", Value: "PATH"},
				{Name: "progress", Short: "export progress on stderr; requires --all --output", Value: "MODE", ClosedSet: []string{"off", "plain", "ndjson"}},
				{Name: "timeout", Short: "overall list read budget including page requests and retries (positive duration)", Value: "DURATION"},
			}},
			{Name: "get", Short: "Show or recover one invocation", Positionals: []string{"<id>"}, Flags: []cliFlag{
				{Name: "replay", Short: "re-issue failed unkeyed work"},
				{Name: "replay-keyed", Short: "recover failed keyed work in its captured policy lane"},
			}},
			{Name: "wait", Short: "Wait for one invocation to finish (exit 124 on timeout, 130 on Ctrl-C)", Positionals: []string{"<id>"}, Flags: []cliFlag{
				{Name: "timeout", Value: "D", Short: "stop waiting without canceling the invocation (0 waits indefinitely)"},
				{Name: "interval", Value: "D", Short: "time between status checks (default 1s)"},
			}},
		},
	},
	{Name: "issues", DocSlug: "issues", Short: "Group failures into issues and track ownership and resolution", Examples: []string{"gregale debug issue list --app my-api", "gregale debug issue list --app my-api --assignee me", "gregale debug issue list --app my-api --assignee unassigned", "gregale debug issue list --app my-api --sort impact", "gregale debug issue impact-alert --app my-api --min-customers 5", "gregale debug issue ownership-rules --app my-api", "gregale debug issue ownership-rules --app my-api --rules-file issue-routing.json", "gregale debug issue get ISSUE_ID --app my-api", "gregale debug issue resolve ISSUE_ID --app my-api --release DEPLOYMENT_ID"}, Subcommands: []cliSub{
		{Name: "list", Short: "List grouped issues", Flags: append(append([]cliFlag{}, issueAppFlags...), cliFlag{Name: "all", Bool: true, Short: "follow every page"}, cliFlag{Name: "limit", Value: "N", Short: "stop after N issues, following pages as needed"})}, {Name: "get", Short: "Read evidence and release history", Positionals: []string{"[<issue-id>]"}, Examples: []string{"gregale debug issue get --app my-api --interactive", "gregale debug issue get --app <SLUG> <issue-id>"}, Flags: append(append([]cliFlag{}, issueAppFlags...), cliFlag{Name: "interactive", Bool: true, Short: "browse issues by state and order, then inspect one"}, cliFlag{Name: "since", Value: "TIME|DURATION", Short: "evidence window start, such as 7d (default: last 24h)"})}, {Name: "assign", Short: "Assign an issue to an account or team", Positionals: []string{"[<issue-id>]"}, Examples: []string{"gregale debug issue assign --app my-api --interactive"}, Flags: append(append([]cliFlag{}, issueAppFlags...), cliFlag{Name: "interactive", Bool: true, Short: "choose an open issue, assign to yourself or unassign, and confirm ownership"}, cliFlag{Name: "team", Value: "UUID", Short: "team assignment or shared inbox"}, cliFlag{Name: "assignee", Short: "owner account UUID (empty unassigns)", Value: "UUID"})}, {Name: "resolve", Short: "Resolve in a deployment", Positionals: []string{"[<issue-id>]"}, Examples: []string{"gregale debug issue resolve --app my-api --interactive"}, Flags: append(append([]cliFlag{}, issueAppFlags...), cliFlag{Name: "interactive", Bool: true, Short: "choose an open issue and fixing release, then confirm resolution"}, cliFlag{Name: "deployment", Short: "fixing deployment UUID or vN revision (required unless interactive)", Value: "UUID|vN"})}, {Name: "reopen", Short: "Reopen an issue", Positionals: []string{"[<issue-id>]"}, Examples: []string{"gregale debug issue reopen --app my-api --interactive"}, Flags: append(append([]cliFlag{}, issueAppFlags...), cliFlag{Name: "interactive", Bool: true, Short: "choose a resolved or ignored issue, review its state, and confirm reopening"})}, {Name: "ignore", Short: "Ignore until a timestamp", Positionals: []string{"[<issue-id>]"}, Examples: []string{"gregale debug issue ignore --app my-api --interactive"}, Flags: append(append([]cliFlag{}, issueAppFlags...), cliFlag{Name: "interactive", Bool: true, Short: "choose an open issue and duration, then confirm expiry"}, cliFlag{Name: "until", Short: "ignore until RFC3339 (required unless interactive)", Value: "RFC3339"})},
		{Name: "merge", Short: "Merge an issue into another issue group", Positionals: []string{"<issue-id>"}, Flags: append(append([]cliFlag{}, issueAppFlags...), cliFlag{Name: "target", Short: "destination issue UUID", Value: "UUID", Req: true})},
		{Name: "split", Short: "Split an original group back out of an issue", Positionals: []string{"<issue-id>"}, Flags: append(append([]cliFlag{}, issueAppFlags...), cliFlag{Name: "member", Short: "original group UUID to split out", Value: "UUID", Req: true})}, {Name: "impact-alert", Short: "Read or configure customer-impact alert threshold", Flags: issueAppFlags}, {Name: "compound-alerts", Short: "Manage and preview shared-window event and customer conditions", Subcommands: issueModeSubs(issueCompoundAlertFlags, "get", "Read the compound rules", "save", "Save a compound rule", "remove", "Remove a compound rule", "preview", "Preview a rule against retained events"), Flags: issueCompoundAlertFlags}, {Name: "tickets", Short: "Create tracker tickets or preview and apply lifecycle sync", Positionals: []string{"<create|sync|auto-sync|linear-connection>"}, Flags: []cliFlag{{Name: "app", Value: "SLUG", Req: true}, {Name: "issue", Value: "UUID", Req: true}, {Name: "provider", Value: "PROVIDER"}, {Name: "target", Value: "TARGET"}, {Name: "title", Value: "TEXT"}, {Name: "request-id", Value: "UUID"}, {Name: "description", Value: "TEXT"}, {Name: "token-env", Value: "NAME"}, {Name: "journal-dir", Value: "PATH"}, {Name: "recover-url", Value: "URL"}, {Name: "recover", Bool: true}, {Name: "link", Value: "UUID"}, {Name: "direction", Value: "push|pull|outbound|inbound|both"}, {Name: "apply", Bool: true}, {Name: "deployment", Value: "UUID"}, {Name: "linear-state", Value: "UUID"}, {Name: "webhook-secret-env", Value: "NAME"}, {Name: "linear-open-state", Value: "UUID"}, {Name: "linear-resolved-state", Value: "UUID"}, {Name: "native", Bool: true}, {Name: "enable", Bool: true}, {Name: "disable", Bool: true}, {Name: "connect", Bool: true}, {Name: "disconnect", Bool: true}, {Name: "team", Value: "UUID"}}}, {Name: "links", Short: "Manage GitHub and Linear tracker references", Positionals: []string{"<list|save|delete>"}, Flags: []cliFlag{{Name: "app", Value: "SLUG", Req: true}, {Name: "issue", Value: "UUID", Req: true}, {Name: "url", Value: "URL"}, {Name: "title", Value: "TEXT"}, {Name: "link", Value: "UUID"}, {Name: "cursor", Value: "CURSOR"}}}, {Name: "teams", Short: "Manage team members and shared inboxes", Positionals: []string{"<list|get|save|delete|inbox>"}, Flags: []cliFlag{{Name: "app", Value: "SLUG", Req: true}, {Name: "key", Value: "KEY"}, {Name: "name", Value: "NAME"}, {Name: "members", Value: "UUID,UUID"}, {Name: "cursor", Value: "CURSOR"}}}, {Name: "codeowners", Short: "Preview or replace ownership rules from a bounded CODEOWNERS subset", Positionals: []string{"<preview|apply>"}, Flags: []cliFlag{{Name: "file", Value: "PATH", Req: true}, {Name: "bindings-file", Value: "PATH", Req: true}, {Name: "source-root", Value: "PATH", Req: true}, {Name: "app", Value: "SLUG"}, {Name: "replace", Bool: true, Short: "explicitly replace the existing policy"}}}, {Name: "views", Short: "Manage and apply shared saved issue inbox filters", Positionals: []string{"<list|get|save|delete|apply>"}, Flags: []cliFlag{{Name: "app", Value: "SLUG", Req: true}, {Name: "key", Value: "KEY"}, {Name: "name", Value: "NAME"}, {Name: "state", Value: "STATE"}, {Name: "environment", Value: "NAME"}, {Name: "team", Value: "UUID", Short: "team assignment or shared inbox"}, {Name: "assignee", Value: "OWNER"}, {Name: "sort", Value: "ORDER"}, {Name: "min-customers", Value: "N"}, {Name: "tag", Value: "KEY=VALUE"}, {Name: "cursor", Value: "CURSOR"}}}, {Name: "compare-releases", Short: "Compare observed request health and Issues across deployments", Flags: []cliFlag{{Name: "app", Value: "SLUG", Req: true}, {Name: "baseline", Value: "UUID", Req: true}, {Name: "candidate", Value: "UUID", Req: true}, {Name: "environment", Value: "NAME"}}}, {Name: "bulk", Short: "Atomically triage up to 50 selected issue groups", Flags: []cliFlag{{Name: "app", Value: "SLUG", Req: true}, {Name: "issues", Value: "UUID,UUID", Req: true}, {Name: "action", Value: "ACTION", Req: true}, {Name: "team", Value: "UUID", Short: "team assignment or shared inbox"}, {Name: "assignee", Value: "UUID"}, {Name: "deployment", Value: "UUID"}, {Name: "until", Value: "RFC3339"}}}, {Name: "source-maps", Short: "Publish, inspect or retire deployment mapping artifacts", Subcommands: issueModeSubs(issueSourceMapFlags, "publish", "Publish a deployment's mapping artifact", "status", "Show a deployment's mapping artifact", "retire", "Retire a deployment's mapping artifact"), Flags: issueSourceMapFlags},
		{Name: "lifecycle-alerts", Short: "Read, save or preview new-issue/regression alert filters", Subcommands: issueModeSubs(issueLifecycleAlertFlags, "get", "Read the alert filters", "save", "Save the alert filters", "preview", "Preview the alerts a draft would send"), Flags: issueLifecycleAlertFlags},
		{Name: "ownership-rules", Short: "Read or replace automatic assignment rules", Flags: append(append([]cliFlag{}, issueAppFlags...), cliFlag{Name: "rules-file", Short: "JSON policy file to replace rules; use - for stdin", Value: "PATH"})}, {Name: "tokens", Short: "List ingest credentials", Flags: issueAppFlags}, {Name: "delete", Short: "Delete an issue and its retained events", Positionals: []string{"<issue-id>"}, Flags: append(append([]cliFlag{}, issueAppFlags...), cliFlag{Name: "yes", Bool: true, Short: "confirm the delete", Req: true})}, {Name: "frequency-alerts", Short: "Read or replace event-rate alert rules", Flags: append(append([]cliFlag{}, issueAppFlags...), cliFlag{Name: "rules-file", Short: "JSON {\"rules\": [...]} to replace the rules; use - for stdin", Value: "PATH"})}, {Name: "create-token", Short: "Create a deployment-bound ingest credential (reporters outside Gregale; code on Gregale needs none)", Flags: append(append([]cliFlag{}, issueAppFlags...), cliFlag{Name: "deployment", Short: "deployment UUID or vN the credential is bound to", Req: true, Value: "UUID|vN"}, cliFlag{Name: "name", Short: "token name (default issues)", Value: "NAME"}, cliFlag{Name: "expires-in", Short: "token lifetime, at most 90 days (default 24h)", Value: "D"}, cliFlag{Name: "environment", Short: "project release environment (alias --env; default application)", Value: "ENV"})}, {Name: "revoke-token", Short: "Revoke an ingest credential", Positionals: []string{"<token-id>"}, Flags: issueAppFlags},
	}, Flags: []cliFlag{{Name: "app", Value: "SLUG", Short: "application slug"}, {Name: "deployment", Value: "UUID", Short: "fixed or token-bound deployment"}, {Name: "state", Value: "STATE", Short: "filter issue state"}, {Name: "environment", Value: "ENV", Short: "environment filter"}, {Name: "cursor", Value: "CURSOR", Short: "issue-list or occurrence cursor"}, {Name: "release-cursor", Value: "CURSOR", Short: "release history cursor"}, {Name: "activity-cursor", Value: "CURSOR", Short: "activity history cursor"}, {Name: "team", Value: "UUID", Short: "team assignment or shared inbox"}, {Name: "assignee", Value: "OWNER", Short: "list filter me, unassigned, or account UUID; assignment owner UUID"}, {Name: "sort", Value: "ORDER", Short: "list order: recent or impact by verified customers in 24h"}, {Name: "tag", Value: "KEY=VALUE", Short: "allowed operational tag filter over retained occurrences in 24h"}, {Name: "min-customers", Value: "N", Short: "issue list threshold, or impact-alert policy threshold (0 disables)"}, {Name: "since", Value: "RFC3339", Short: "impact window start"}, {Name: "until", Value: "RFC3339", Short: "ignore until"}, {Name: "name", Value: "NAME", Short: "credential name"}, {Name: "expires-in", Value: "D", Short: "credential lifetime"}, {Name: "rules-file", Value: "PATH", Short: "ownership-rules JSON policy file to replace rules; use - for stdin"}}},

	{Name: "entities", DocSlug: "entities", Short: "Observe durable entity state and recovery metadata", Examples: []string{"gregale entities inspect --app my-app --namespace counters --key customer:123", "gregale entities watch --app my-app --namespace sessions --key run:1 --timeout 5m --json"}, Subcommands: entityVisibilityCLIManifest(), Audience: cliAudienceOperator},

	{Name: "product", DocSlug: "product-control", Short: "Manage internal product features, plans and outcome usage", Audience: cliAudienceOperator, Subcommands: productCLIManifest()},
	{
		Name: "customer-operations", DocSlug: "customer-operations", Short: "Inspect customer work, verify downloads and reconcile outcomes",
		Examples:    []string{"gregale operation list --app exports --env production", "gregale operation watch <id> --app exports --timeout 5m --json"},
		Subcommands: customerOperationCLIManifest(),
	},
	{
		Name:    "operations",
		DocSlug: "operations",
		Short:   "Coordinate named work so one worker owns it at a time",
		Subcommands: []cliSub{
			{Name: "policy", Short: "List or configure account operation policies", Subcommands: []cliSub{
				{Name: "list", Short: "List operation policies"},
				{Name: "upsert", Short: "Create or revise a policy from JSON", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "file", Value: "POLICY.json", Short: "policy JSON file", Req: true}}},
				{Name: "retire", Short: "Retire an idle policy and preserve ownership history", Positionals: []string{"<name>"}},
			}},
			{Name: "bind-trigger", Short: "Route an account trigger or Job schedule through a policy", Notes: []string{"Accepts an account-owned cron, inbound webhook, broker trigger or Job schedule."}, Positionals: []string{"<cron|inbound_webhook|broker|job_schedule>", "<trigger-id>"}, Flags: []cliFlag{
				{Name: "policy", Value: "NAME", Short: "managed operation policy", Req: true},
				{Name: "key", Value: "JSON", Short: "JSON scalar business coordination key", Req: true},
				{Name: "tenant", Value: "ID", Short: "account-authorized platform customer tenant"},
				{Name: "equivalence-key", Value: "KEY", Short: "equivalent request identity for join_existing"},
			}},
			{Name: "unbind-trigger", Short: "Remove a trigger's managed operation policy binding", Positionals: []string{"<cron|inbound_webhook|broker|job_schedule>", "<trigger-id>"}},
			{Name: "reconcile", Short: "Apply policies and trigger bindings declared in the project manifest", Flags: []cliFlag{{Name: "dir", Value: "PROJECT_DIR", Short: "project directory containing gregale.yaml or gregale.toml"}}},
			{Name: "start", Short: "Submit work through a named coordination key", Positionals: []string{"<app-slug>"}, Flags: []cliFlag{
				{Name: "policy", Value: "NAME", Short: "managed operation policy", Req: true},
				{Name: "key", Value: "JSON", Short: "JSON scalar concurrency key", Req: true},
				{Name: "tenant", Value: "ID", Short: "authorized platform customer tenant"},
				{Name: "self", Short: "derive tenant identity from a platform-customer credential"},
				{Name: "equivalence-key", Value: "KEY", Short: "equivalent request identity for join_existing"},
				{Name: "idempotency-key", Value: "KEY", Short: "stable retry identity for this submission"},
				{Name: "payload", Value: "JSON", Short: "request body delivered to the app"},
				{Name: "method", Value: "METHOD", Short: "HTTP method delivered to the app"},
				{Name: "path", Value: "PATH", Short: "app route delivered to the app"},
			}, Examples: []string{"gregale operations start --policy crm-sync --key '\"customer:acme:crm-sync\"' --tenant TENANT_ID my-api"}},
			{Name: "start-job", Short: "Submit a Job run through a named coordination key", Positionals: []string{"<job-name>"}, Flags: []cliFlag{
				{Name: "policy", Value: "NAME", Short: "managed operation policy", Req: true},
				{Name: "key", Value: "JSON", Short: "JSON scalar business coordination key", Req: true},
				{Name: "equivalence-key", Value: "KEY", Short: "equivalent request identity for join_existing"},
				{Name: "idempotency-key", Value: "KEY", Short: "stable retry identity for this submission"},
				{Name: "tasks", Value: "N", Short: "number of Job tasks (default 1; omit with --run-file)"},
				{Name: "run-file", Value: "FILE", Short: "JSON CreateJobRunRequest"},
			}, Examples: []string{"gregale operations start-job --policy imports --key '\"customer:acme:import\"' nightly-import"}},
			{Name: "get", Short: "Inspect operation state, committed result, and effect delivery status", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "self", Short: "use the authenticated platform-customer scope"}}},
			{Name: "wait", Short: "Wait for a terminal operation state", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "self", Short: "use the authenticated platform-customer scope"}, {Name: "timeout", Value: "DURATION", Short: "stop waiting after this duration"}, {Name: "interval", Value: "DURATION", Short: "time between status checks"}}},
			{Name: "cancel", Short: "Request cancellation of pending or active work", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "self", Short: "use the authenticated platform-customer scope"}}},
		},
	},
	{
		Name:    "debug",
		DocSlug: "debug",
		Short:   "Inspect production requests and regressions",
		Subcommands: []cliSub{
			{Name: "status", Common: true, Short: "Read app health or show the next step for a saved incident", Positionals: []string{"[<slug>]"},
				Flags: []cliFlag{
					{Name: "app", Short: appSlugFlagUsage, Value: "SLUG"},
					{Name: "environment", Short: "registered environment", Value: "ENV"},
					{Name: "since", Short: "include historical debugger evidence in the default scope", Value: "DURATION"},
					{Name: "routes", Bool: true, Short: "show recurring 5xx by serving route"},
					{Name: "incident-dir", Short: "show the saved incident and its next action offline", Value: "DIR"},
					{Name: "latest", Bool: true, Short: "show the newest saved incident for the app and environment offline"},
					{Name: "root", Value: "DIR", Short: "directory to search with --latest (defaults to the current directory)"},
				},
				Examples: []string{"gregale debug status", "gregale debug status checkout-api --env staging --routes", "gregale debug status --latest", "gregale debug status --incident-dir checkout-incident"},
				Notes:    []string{"Use --latest with --app, --environment, or --root to select a saved incident. Use --incident-dir on its own to open a specific saved incident."}},
			{Name: "start", Common: true, Short: "Capture and save a debugging incident automatically",
				Positionals: []string{"[<slug>]"},
				Flags: []cliFlag{
					{Name: "app", Value: "SLUG", Short: appSlugFlagUsage},
					{Name: "environment", Value: "ENV", Short: "registered environment for automatic capture"},
					{Name: "wait", Value: "DURATION", Short: "maximum time to wait for automatic capture evidence"},
				},
				Examples: []string{"gregale debug start", "gregale debug start --app checkout --env staging"},
				Notes:    []string{"Creates a private incident directory in the current directory and shows the saved finding and next action."}},
			{Name: "incidents", Short: "List saved incident directories offline",
				Flags: []cliFlag{
					{Name: "root", Value: "DIR", Short: "directory to search (defaults to the current directory)"},
					{Name: "app", Value: "SLUG", Short: "filter by saved app slug"},
					{Name: "environment", Value: "ENV", Short: "filter by saved environment"},
					{Name: "actionable", Bool: true, Short: "show unresolved incidents that can be acted on now"},
					{Name: "follow-ups", Bool: true, Short: debugIncidentFollowUpsHelp},
					{Name: "completed", Bool: true, Short: debugIncidentCompletedFollowUpsHelp},
					{Name: "activity", Bool: true, Short: debugIncidentFollowUpActivityHelp},
					{Name: "since", Value: "TIME", Short: debugIncidentFollowUpSinceHelp},
					{Name: "until", Value: "RFC3339", Short: debugIncidentFollowUpUntilHelp},
					{Name: "summary", Bool: true, Short: debugIncidentFollowUpSummaryHelp},
					{Name: "export", Value: "DIR", Short: debugIncidentFollowUpExportHelp},
				},
				Examples: []string{
					"gregale debug incidents --app checkout --env staging",
					"gregale --json debug incidents --actionable --root ./incidents",
					"gregale debug incidents --follow-ups --root ./incidents --env staging",
					"gregale debug incidents --follow-ups --completed --env staging",
					"gregale debug incidents --follow-ups --activity --since 24h --env staging",
					"gregale debug incidents --follow-ups --activity --summary --since 24h --env staging",
					"gregale debug incidents --follow-ups --activity --summary --since \"$SHIFT_START\" --until \"$SHIFT_END\"",
					"gregale debug incidents --follow-ups --activity --summary --since \"$SHIFT_START\" --until \"$SHIFT_END\" --export ./shift-handoff",
				},
				Notes: []string{"Searches the selected directory and its immediate subdirectories. Lists the newest saved status first. An actionable list shows the earliest retry time when incidents are waiting. Choose --actionable or --follow-ups to change the view. Add --completed to --follow-ups to see completed steps or --activity to see their activity across saved incidents. Add --summary to --activity for one row per changed follow-up. Use --until to fix the exclusive end of an activity window."},
				Subcommands: []cliSub{
					{Name: "compare", Short: "Compare local incidents with an archive or shift handoff offline",
						Flags: []cliFlag{
							{Name: "archive", Value: "PATH", Short: "saved incident archive to compare"},
							{Name: "package", Value: "DIR", Short: debugIncidentComparePackageHelp},
							{Name: "incident-dir", Value: "DIR", Short: "existing private incident directory to compare"},
							{Name: "root", Value: "DIR", Short: "directory to search for an archive match (defaults to the current directory)"},
						},
						Examples: []string{"gregale debug incidents compare --archive checkout-updated.incident.json", "gregale debug incidents compare --archive checkout-updated.incident.json --incident-dir checkout-incident", "gregale debug incidents compare --package ./shift-handoff --root ./incidents"},
						Notes:    []string{"Choose --archive PATH or --package DIR. Matches the original capture in the current directory and its immediate subdirectories. Use --root to search elsewhere. Use --incident-dir with --archive to choose a directory explicitly. Package comparison shows a status, merge preview, and suggested next action for each archive where available."}},
					{Name: "export", Short: "Package a saved incident and its verification history into one file",
						Flags: []cliFlag{
							{Name: "incident-dir", Value: "DIR", Short: "private directory containing the saved incident"},
							{Name: "latest", Bool: true, Short: "select the newest saved incident for the app and environment"},
							{Name: "root", Value: "DIR", Short: "directory to search with --latest (defaults to the current directory)"},
							{Name: "app", Value: "SLUG", Short: "app slug for --latest (defaults to linked context)"},
							{Name: "environment", Value: "ENV", Short: "environment for --latest"},
							{Name: "output", Value: "PATH", Req: true, Short: "write the incident archive to a new JSON file"},
						},
						Examples: []string{"gregale debug incidents export --latest --output checkout.incident.json"},
						Notes:    []string{"Runs offline. Choose --latest or --incident-dir. Includes the original bytes and fingerprints of saved incident artifacts."}},
					{Name: "import", Short: "Restore an incident archive into a new private directory",
						Positionals: []string{"<archive>"}, FlagsAfterPositionals: true,
						Flags:    []cliFlag{{Name: "incident-dir", Value: "DIR", Req: true, Short: "restore the incident to a new private directory"}},
						Examples: []string{"gregale debug incidents import checkout.incident.json --incident-dir checkout-incident"},
						Notes:    []string{"Runs offline. Verifies artifact fingerprints and report associations before restoring the incident. Shows the saved incident status and next action after import."}},
					{Name: "merge", Short: "Merge a completed baseline and verification reports into a saved incident",
						Positionals: []string{"<archive>"}, FlagsAfterPositionals: true,
						Flags: []cliFlag{
							{Name: "incident-dir", Value: "DIR", Req: true, Short: "existing private incident directory to update"},
							{Name: "dry-run", Bool: true, Short: "preview the merge without writing saved artifacts"},
							{Name: "expect-plan", Value: "SHA256", Short: debugIncidentMergeExpectPlanHelp},
						},
						Examples: []string{
							"gregale debug incidents merge checkout-updated.incident.json --incident-dir checkout-incident",
							"gregale --json debug incidents merge checkout-updated.incident.json --incident-dir checkout-incident --dry-run",
							"gregale debug incidents merge checkout-updated.incident.json --incident-dir checkout-incident --expect-plan \"$PLAN_SHA256\"",
						},
						Notes: []string{"Runs offline. A pending incident can adopt a completed baseline when the original capture fingerprints match. New reports must match an exact capture fingerprint. A completed merge shows the saved incident status and next action. Conflicts and stale plans return exit 1. If --expect-plan is stale, the command returns the current preview without writing any artifacts."}},
					{Name: "note", Short: "Record an investigation note in a saved incident",
						Flags: []cliFlag{
							{Name: "incident-dir", Value: "DIR", Req: true, Short: "private directory containing the saved incident"},
							{Name: "kind", Value: "KIND", Short: debugIncidentNoteKindHelp},
							{Name: "text", Value: "TEXT", Short: "note text"},
							{Name: "verification-sha256", Value: "SHA256", Short: debugIncidentNoteVerificationHelp},
							{Name: "source", Value: "JSON", Short: debugIncidentNoteSourceHelp},
							{Name: "for-follow-up", Value: "NOTE_ID", Short: debugIncidentNoteForFollowUpHelp},
							{Name: "completes", Value: "NOTE_ID", Short: debugIncidentNoteCompletesHelp},
							{Name: "from-result", Value: "RESULT_NOTE_ID", Short: debugIncidentNoteFromResultHelp},
							{Name: "reopens", Value: "COMPLETION_NOTE_ID", Short: debugIncidentNoteReopensHelp},
						},
						Examples: []string{
							"gregale debug incident note create --incident-dir checkout-incident --kind next_step --text 'Check timeout errors on /checkout'",
							"gregale debug incident note create --incident-dir checkout-incident --kind test_result --text 'Too few requests to confirm the timeout hypothesis' --for-follow-up \"$NOTE_ID\"",
							"gregale debug incident note create --incident-dir checkout-incident --kind test_result --text 'Timeout errors returned to baseline' --completes \"$NOTE_ID\"",
							"gregale debug incident note create --incident-dir checkout-incident --completes \"$NOTE_ID\" --from-result \"$RESULT_NOTE_ID\"",
							"gregale debug incident note create --incident-dir checkout-incident --reopens \"$COMPLETION_NOTE_ID\" --text='Timeouts returned after the rollout'",
						},
						Notes: []string{"Supply --kind and --text to write a note, or use --completes and --from-result to reuse saved progress. Use --reopens with --text to reopen the latest completion. Runs offline. Incident handoffs and exports include the notes and their saved evidence links."}},
				}},
			{Name: "rollout", Short: "Explain why a release was rolled back or held, with request evidence", Positionals: []string{"<slug>"}, Flags: []cliFlag{{Name: "deployment-id", Short: "deployment to explain (default: the newest canary rollout)", Value: "UUID"}}, Examples: []string{"gregale debug explain checkout-api"}},
			debugRequestsCLISubcommand(),
			{Name: "profiles", Short: "Sampled CPU or heap functions and deployment comparison", Positionals: []string{"<slug>"}, Flags: []cliFlag{{Name: "type", Value: "KIND", Short: "cpu (default) or heap"}, {Name: "deployment-id", Value: "UUID", Short: "candidate deployment"}, {Name: "runtime", Value: "NAME", Short: "runtime name"}, {Name: "start", Value: "RFC3339", Short: "capture start"}, {Name: "end", Value: "RFC3339", Short: "capture end"}, {Name: "baseline-id", Value: "UUID", Short: "baseline deployment"}, {Name: "baseline-start", Value: "RFC3339", Short: "baseline capture start"}, {Name: "baseline-end", Value: "RFC3339", Short: "baseline capture end"}}},
			{Name: "capture", Short: "Capture CPU, heap, stack or lock profiles from a running instance", Positionals: []string{"<slug>"}, Flags: []cliFlag{{Name: "type", Value: "KINDS", Short: "cpu, heap, stacks, block, mutex, comma-separated (default cpu)"}, {Name: "duration", Value: "DURATION", Short: "capture window, 1s..60s (default 10s)"}, {Name: "instance", Value: "UUID", Short: "running instance; default the earliest"}, {Name: "output", Value: "DIR", Short: "write merged .pb.gz pprof files"}, {Name: "top", Value: "N", Short: "functions to print per kind"}, {Name: "no-wait", Short: "queue the capture and print its id"}}},
			{Name: "captures", Short: "List, show or delete on-demand profile captures", Positionals: []string{"<slug>", "[<capture-id>]"}, Flags: []cliFlag{{Name: "output", Value: "DIR", Short: "write merged .pb.gz pprof files"}, {Name: "top", Value: "N", Short: "functions to print per kind"}, {Name: "delete", Short: "delete the named capture and free its storage"}}},
			{Name: "capture-diff", Short: "Compare a profile capture with an earlier one to see what grew", Positionals: []string{"<slug>", "<capture-id>"}, Flags: []cliFlag{{Name: "base", Value: "ID", Short: "baseline capture id of the same app"}, {Name: "type", Value: "KIND", Short: "cpu, heap, stacks, block or mutex (default: shared kind, heap first)"}, {Name: "top", Value: "N", Short: "functions to print"}}},
			{Name: "dependencies", Short: "Show observed dependency latency and regressions", Positionals: []string{"<slug>"}, Flags: []cliFlag{{Name: "since", Short: "lookback window", Value: "DURATION"}}},
			{Name: "coverage", Short: "Show observed debugger signal coverage", Notes: []string{"Usage: coverage <slug> [--since D]."}, Positionals: []string{"<slug>"}, Flags: []cliFlag{{Name: "since", Short: "lookback window", Value: "DURATION"}}},
			{Name: "running", Short: "Explain why an app is still running", Notes: []string{"Includes request evidence when available. Usage: running <slug> [--since D] [--limit N]."}, Positionals: []string{"<slug>"}, Flags: []cliFlag{{Name: "since", Short: "lookback window", Value: "DURATION"}, {Name: "limit", Short: "maximum recent observations (1..100; default 20)", Value: "N"}}},
			{Name: "regressions", Short: "List, watch, triage, or roll back regressions", Positionals: []string{"[<slug>]"}, Flags: []cliFlag{{Name: "since", Short: "lookback window", Value: "DURATION"}, {Name: "all", Short: "include every app in the account"}}, Subcommands: []cliSub{
				{Name: "watch", Short: "Watch regression changes (live stream by default)", Positionals: []string{"[<slug>]"}, Flags: []cliFlag{{Name: "since", Short: "lookback window", Value: "DURATION"}, {Name: "interval", Short: "poll interval (250ms..1h)", Value: "DURATION"}, {Name: "all", Short: "watch every app in the account"}, {Name: "poll", Short: "poll instead of using the live event stream"}, {Name: "once", Short: "poll once and exit"}}},
				{Name: "ack", Short: "Acknowledge a regression", Positionals: []string{"<slug>"}, Flags: []cliFlag{{Name: "deployment-id", Short: "regression deployment UUID", Value: "UUID", Req: true}, {Name: "route", Short: "regression route", Value: "PATH", Req: true}}},
				{Name: "acknowledge", Short: "Acknowledge a regression", Positionals: []string{"<slug>"}, Flags: []cliFlag{{Name: "deployment-id", Short: "regression deployment UUID", Value: "UUID", Req: true}, {Name: "route", Short: "regression route", Value: "PATH", Req: true}}},
				{Name: "dismiss", Short: "Dismiss a regression", Positionals: []string{"<slug>"}, Flags: []cliFlag{{Name: "deployment-id", Short: "regression deployment UUID", Value: "UUID", Req: true}, {Name: "route", Short: "regression route", Value: "PATH", Req: true}, {Name: "dismissed-until", Short: "dismissal expiry (RFC3339; default 24h)", Value: "RFC3339"}}},
				{Name: "resolve", Short: "Resolve a regression", Positionals: []string{"<slug>"}, Flags: []cliFlag{{Name: "deployment-id", Short: "regression deployment UUID", Value: "UUID", Req: true}, {Name: "route", Short: "regression route", Value: "PATH", Req: true}}},
				{Name: "reopen", Short: "Reopen a regression", Positionals: []string{"<slug>"}, Flags: []cliFlag{{Name: "deployment-id", Short: "regression deployment UUID", Value: "UUID", Req: true}, {Name: "route", Short: "regression route", Value: "PATH", Req: true}}},
				{Name: "rollback", Short: "Roll back an app from the regressions view", Positionals: []string{"<slug>"}, Flags: []cliFlag{{Name: "to", Short: "target superseded deployment ID", Value: "ID"}, {Name: "yes", Short: "confirm the rollback", Req: true, Bool: true}}},
			}},
			{Name: "compare", Short: "Per-route deployment-vs-deployment compare", Positionals: []string{"<slug>"}, Flags: []cliFlag{{Name: "source", Short: "source deployment ID", Value: "ID", Req: true}, {Name: "mirror", Short: "comparison deployment ID", Value: "ID", Req: true}, {Name: "route", Short: "route filter: /path matches every method", Value: "PATH"}, {Name: "since", Short: "lookback window", Value: "DURATION"}, {Name: "until", Short: "end of comparison window (RFC3339)", Value: "RFC3339"}}},
			{Name: "bundle", Short: "Export or review an incident bundle", Positionals: []string{"[<slug>]", "[<request-id-or-row-id>]"}, Flags: []cliFlag{{Name: "app", Short: appSlugFlagUsage, Value: "SLUG"}, {Name: "environment", Short: "registered environment for scoped capture", Value: "ENV"}, {Name: "since", Short: "exact-request mode regression and comparison lookback", Value: "DURATION"}, {Name: "route", Short: "exact method and path for scoped capture, or a route filter for deployment comparison", Value: "ROUTE"}, {Name: "top-route", Short: "find and capture the top confirmed route for the selected signal", Bool: true}, {Name: "signal", Short: "errors or latency for --route or --top-route, or auto for --top-route", Value: "SIGNAL"}, {Name: "startup-group", Short: "startup group for route latency (warm or cold-start)", Value: "GROUP"}, {Name: "window-end", Short: "original closed route finding window end (requires --route and --serving-releases)", Value: "RFC3339"}, {Name: "serving-releases", Short: "original route finding serving release IDs, comma-separated", Value: "IDS"}, {Name: "finding-environment-id", Short: "original named environment ID from route discovery", Value: "ID"}, {Name: "source", Short: "source deployment ID (requires --mirror)", Value: "ID"}, {Name: "mirror", Short: "comparison deployment ID (requires --source)", Value: "ID"}, {Name: "output", Short: "write bundle to PATH (default stdout; use - for stdout)", Value: "PATH"}, {Name: "report", Short: "review a saved incident bundle offline", Value: "PATH"}, {Name: "incident-dir", Short: "create the incident bundle in a private directory", Value: "DIR"}, {Name: "wait", Short: "maximum time to wait for automatic capture evidence", Value: "DURATION"}, {Name: "resume-capture", Short: "resume a pending automatic capture in --incident-dir", Bool: true}}, Examples: []string{"gregale debug bundle --output incident.json", "gregale debug bundle checkout-api --env staging --top-route --output incident.json", "gregale debug bundle checkout-api --env staging --top-route --signal latency --output slowdown.json", "gregale debug bundle checkout-api --env staging --route 'POST /checkout'", "gregale debug bundle checkout-api --env staging --route 'POST /checkout' --signal latency --output slowdown.json", "gregale debug bundle checkout-api --env staging --route 'POST /checkout' --signal latency --startup-group cold-start --output slowdown.json", "gregale debug bundle checkout-api --env staging --top-route --signal latency --startup-group cold-start --output slowdown.json", "gregale debug bundle --report incident.json", "gregale debug bundle checkout --env staging --top-route --incident-dir checkout-incident", "gregale debug bundle checkout --env staging --top-route --signal auto --incident-dir checkout-incident", "gregale debug bundle checkout --env staging --top-route --signal auto --wait 5m --incident-dir checkout-incident", "gregale debug bundle --incident-dir checkout-incident --resume-capture --wait 5m"}},
			{Name: "verify", Short: "Verify 5xx or latency recovery against a captured incident",
				Flags: []cliFlag{
					{Name: "from", Value: "PATH", Short: "scoped incident bundle JSON file"},
					{Name: "after", Value: "RFC3339", Short: "recorded change completion time"},
					{Name: "deployment", Value: "ID", Short: debugVerifyDeploymentHelp},
					{Name: "rollback-operation", Value: "UUID", Short: "exact rollback operation UUID (exclusive with --after)"},
					{Name: "startup-group", Value: "GROUP", Short: "latency verification target (warm or cold-start)"},
					{Name: "wait", Value: "DURATION", Short: "maximum time to wait for rollout or rollback completion and post-change evidence"},
					{Name: "output", Value: "PATH", Short: "save the final result to a new private JSON file"},
					{Name: "report", Value: "PATH", Short: "review a saved verification report offline"},
					{Name: "against", Value: "PATH", Short: "compare with another saved verification report (requires --report)"},
					{Name: "archive", Value: "PATH", Short: "review or compare saved checks in an exported incident archive"},
					{Name: "verification-sha256", Value: "SHA256", Short: "SHA-256 of the saved check to review"},
					{Name: "against-sha256", Value: "SHA256", Short: "SHA-256 of the previous saved check to compare"},
					{Name: "resume", Value: "PATH", Short: "resume an inconclusive report with the original --from bundle"},
					{Name: "save-next", Bool: true, Short: debugVerifySaveNextHelp},
					{Name: "incident-dir", Value: "DIR", Short: "verify the saved bundle and append a report in this directory"},
					{Name: "resume-latest", Bool: true, Short: "resume the latest inconclusive report in --incident-dir"},
					{Name: "save-on-failure", Bool: true, Short: "collect and save evidence after a failed replacement check in --incident-dir"},
					{Name: "for-follow-up", Value: "NOTE_ID", Short: debugVerifyFollowUpHelp},
				},
				Examples: []string{
					"gregale debug verify --from incident.json",
					"gregale debug verify --from incident.json --wait 10m",
					"gregale debug verify --from incident.json --rollback-operation OPERATION_ID --wait 10m",
					"gregale debug verify --from slowdown.json --wait 10m",
					"gregale debug verify --from slowdown.json --startup-group cold-start --wait 10m",
					"gregale debug verify --from incident.json --wait 10m --output recovery.json",
					"gregale debug verify --report recovery.json",
					"gregale debug verify --report retry.json --against first-check.json",
					"gregale debug verify --incident-dir checkout-incident --verification-sha256 \"$CHECK_SHA\"",
					"gregale debug verify --archive checkout.incident.json --verification-sha256 \"$CHECK_SHA\" --against-sha256 \"$PREVIOUS_SHA\"",
					"gregale debug verify --from incident.json --resume first-check.json --wait 10m --output retry.json",
					"gregale debug verify --incident-dir checkout-incident --wait 10m",
					"gregale debug verify --incident-dir checkout-incident --resume-latest --wait 10m",
					"gregale debug verify --incident-dir checkout-incident --resume-latest --save-on-failure",
					"gregale debug verify --incident-dir checkout-incident --for-follow-up \"$NOTE_ID\" --wait 10m",
				},
				Notes: []string{"Use --from or --incident-dir to verify live. Use --verification-sha256 with --archive or --incident-dir to review a saved check offline. Add --against-sha256 to compare it with another saved check. Offline review and comparison return the selected check's verdict exit code."}},
			{Name: "continue", Short: "Advance a saved incident by one step",
				Flags: []cliFlag{
					{Name: "incident-dir", Value: "DIR", Short: "private directory containing the saved incident"},
					{Name: "latest", Bool: true, Short: "select the newest saved incident for the app and environment"},
					{Name: "actionable", Bool: true, Short: "select the newest unresolved incident whose next step is available now (requires --latest)"},
					{Name: "root", Value: "DIR", Short: "directory to search with --latest (defaults to the current directory)"},
					{Name: "app", Value: "SLUG", Short: "app slug for --latest (defaults to linked context)"},
					{Name: "environment", Value: "ENV", Short: "environment for --latest"},
					{Name: "after", Value: "RFC3339", Short: "recorded change completion time"},
					{Name: "rollback-operation", Value: "UUID", Short: "exact rollback operation UUID (exclusive with --after)"},
					{Name: "follow-replacement", Value: "DEPLOYMENT_ID", Short: "verify an exact deployment from the saved replacement candidates"},
					{Name: "wait", Value: "DURATION", Short: "maximum time to wait for the next capture or verification"},
					{Name: "save-on-failure", Bool: true, Short: "collect and save evidence after a failed replacement check"},
					{Name: "for-follow-up", Value: "NOTE_ID", Short: debugVerifyFollowUpHelp},
					{Name: "dry-run", Bool: true, Short: "preview the selected incident and next step offline"},
					{Name: "expect-plan", Value: "SHA256", Short: "continue only if the fingerprint from a dry-run preview still matches"},
				},
				Examples: []string{
					"gregale debug incident advance --incident-dir checkout-incident --wait 10m",
					"gregale debug incident advance --latest --wait 5m",
					"gregale debug incident advance --latest --actionable",
					"gregale debug incident advance --latest --actionable --dry-run",
					"gregale debug incident advance --latest --app checkout --env staging --root ./incidents",
					"gregale debug incident advance --incident-dir checkout-incident --after \"$CHANGE_TIME\" --wait 10m",
					"gregale debug incident advance --incident-dir checkout-incident --follow-replacement \"$DEPLOYMENT_ID\" --wait 10m",
					"gregale debug incident advance --incident-dir checkout-incident --follow-replacement \"$DEPLOYMENT_ID\" --wait 10m --save-on-failure",
				},
				Notes: []string{"Choose --incident-dir DIR or --latest. With --actionable, selection uses saved next steps that are available now. Use --dry-run to preview the action and get a guarded command for the selected directory. Use --json for the selected incident directory, action taken, resulting state, and next action."}},
			{Name: "investigate", Short: "Open the evidence behind a saved investigation lead",
				Flags: []cliFlag{
					{Name: "incident-dir", Value: "DIR", Short: "private directory containing the saved incident"},
					{Name: "verification-sha256", Value: "SHA256", Short: debugInvestigateVerificationSHAHelp},
					{Name: "against-sha256", Value: "SHA256", Short: debugInvestigateAgainstSHAHelp},
					{Name: "latest", Bool: true, Short: "select the newest saved incident for the app and environment"},
					{Name: "root", Value: "DIR", Short: "directory to search with --latest (defaults to the current directory)"},
					{Name: "app", Value: "SLUG", Short: "app slug for --latest (defaults to linked context)"},
					{Name: "environment", Value: "ENV", Short: "environment for --latest"},
					{Name: "offline", Bool: true, Short: "show saved evidence without making API calls"},
					{Name: "save", Bool: true, Short: debugInvestigateSaveHelp},
					{Name: "retry-missing", Bool: true, Short: "retry and save only missing evidence with a retryable read"},
				},
				Examples: []string{
					"gregale debug investigate --latest",
					"gregale --json debug investigate --incident-dir checkout-incident",
					"gregale debug investigate --latest --offline",
					"gregale debug investigate --incident-dir checkout-incident --save",
					"gregale debug investigate --incident-dir checkout-incident --retry-missing",
					"gregale debug investigate --incident-dir checkout-incident --verification-sha256 \"$CHECK_SHA\" --save",
					"gregale debug investigate --incident-dir checkout-incident --verification-sha256 \"$RECOVERED_SHA\" --against-sha256 \"$FAILED_SHA\" --save",
				},
				Notes: []string{"Choose --incident-dir DIR or --latest. Use --json for the selected incident, saved lead, and evidence result."}},
			{Name: "handoff", Short: "Review a saved incident or portable shift handoff",
				Flags: []cliFlag{
					{Name: "from", Value: "PATH", Short: "saved incident bundle JSON file"},
					{Name: "archive", Value: "PATH", Short: "review an exported incident archive directly"},
					{Name: "package", Value: "DIR", Short: debugHandoffPackageHelp},
					{Name: "follow-up", Value: "NOTE_ID", Short: debugHandoffFollowUpHelp},
					{Name: "until", Value: "RFC3339", Short: debugHandoffUntilHelp},
					{Name: "verification", Value: "PATH", Repeatable: true, Short: "saved verification report JSON file"},
					{Name: "incident-dir", Value: "DIR", Short: "private directory containing the saved incident"},
					{Name: "latest", Bool: true, Short: "select the newest saved incident for the app and environment"},
					{Name: "root", Value: "DIR", Short: "directory to search with --latest (defaults to the current directory)"},
					{Name: "app", Value: "SLUG", Short: "app slug for --latest (defaults to linked context)"},
					{Name: "environment", Value: "ENV", Short: "environment for --latest"},
				},
				Examples: []string{
					"gregale debug handoff --from incident.json --verification first-check.json --verification retry.json",
					"gregale --json debug handoff --from incident.json --verification retry.json",
					"gregale debug handoff --incident-dir checkout-incident",
					"gregale debug handoff --latest",
					"gregale debug handoff --archive checkout.incident.json",
					"gregale debug handoff --package ./shift-handoff",
					"gregale debug handoff --incident-dir checkout-incident --follow-up \"$NOTE_ID\"",
					"gregale debug handoff --archive checkout.incident.json --follow-up \"$NOTE_ID\" --until \"$SHIFT_END\"",
				},
				Notes: []string{"Runs offline. Use --package DIR on its own to check the archives in a portable shift handoff and open its summary. Archive issues return exit 1 while preserving valid rows. Use --follow-up with a saved incident directory or archive to review the exact step and its results. Add --until for a read-only historical follow-up review. The default output is Markdown. Use --json for the structured handoff or follow-up review."}},
			{Name: "evidence", Short: "Open verified fields from saved incident evidence",
				Flags: []cliFlag{
					{Name: "incident-dir", Value: "DIR", Short: "private directory containing the saved incident"},
					{Name: "archive", Value: "PATH", Short: "exported incident archive"},
					{Name: "source", Value: "JSON", Short: "source object from the evidence summary"},
					{Name: "summary", Bool: true, Short: "open all sources from the latest saved failed replacement"},
					{Name: "verification-sha256", Value: "SHA256", Short: "open the failed verification with this exact SHA-256 (requires --summary)"},
				},
				Examples: []string{
					"gregale debug evidence --incident-dir checkout-incident --source \"$SOURCE\"",
					"gregale debug evidence --archive checkout.incident.json --source \"$SOURCE\"",
					"gregale debug evidence --incident-dir checkout-incident --summary",
					"gregale debug evidence --archive checkout.incident.json --summary --verification-sha256 \"$CHECK_SHA\"",
				},
				Notes: []string{"Choose --incident-dir DIR or --archive PATH. Use --source to open one field or --summary to open the latest failed replacement's evidence. Summary output reports a value or error for each source and exits 1 when any item fails."}},
		},
		Positionals: []string{"[flags]", "<slug>", "[<request-id>]"},
	},
	{
		Name:    "trace",
		DocSlug: "trace",
		Short:   "Look up a distributed trace by its trace ID or a request ID",
		HelpNotes: []string{
			"A trace ID is 32 hex characters and spans the account: edge and app requests, wake method and restore fallback, queue, delayed and cron invocations to dead letter, access logs and spans.",
			"An x-faas-request-id works too: request ids have the same 32-hex shape, so when no trace has the id it is resolved as a request of the app (--app, else the linked app) to the request's trace. A request with no trace shows its own evidence.",
		},
		Examples: []string{
			"gregale debug trace 4bf92f3577b34da6a3ce929d0e0e4736",
			"gregale debug trace 019a3c5e7d1b7f2a9c4e6b8d0f1a2c3e --app my-api --json",
		},
		Flags: []cliFlag{
			{Name: "app", Short: "app the request ID belongs to (default: the linked app)", Value: "SLUG"},
			{Name: "watch", Short: "poll until linked invocations reach a terminal state"},
			{Name: "interval", Short: "poll interval (default 1s)", Value: "DURATION"},
			{Name: "timeout", Short: "maximum watch duration (default 5m)", Value: "DURATION"},
		},
		Positionals: []string{"<trace-id-or-request-id>"},
	},
	{
		Name:    "invitations",
		DocSlug: "invitations",
		Short:   "View or accept an organization invitation",
		Subcommands: []cliSub{
			{Name: "peek", Short: "Look up an invitation by token", Positionals: []string{"<token>"}},
			{Name: "accept", Short: "Accept an invitation", Positionals: []string{"<token>"}},
		},
		Positionals: []string{"<token>"},
	},
	{
		Name:    "invoices",
		DocSlug: "invoices",
		Short:   "List issued invoices",
	},
	{
		Name:    "keys",
		DocSlug: "keys",
		Short:   "Manage your account's API keys",
		Subcommands: []cliSub{
			{Name: "list", Short: "List API keys"},
			{Name: "add", Short: "Mint a new API key", Positionals: []string{"<label>"}, Flags: []cliFlag{
				{Name: "agent", Short: "a key for a coding agent: adds the agent scope so risky requests ask a person and always-on cost is held to an agent budget (default scopes agent,apps:read,deploy:write)"},
				{Name: "scopes", Short: "comma-separated API key scopes; omit for full admin access", Value: "SCOPE,..."},
				{Name: "projects", Short: "limit an agent key to these projects (comma-separated slugs)", Value: "SLUG,..."},
				{Name: "approvals", Short: "kinds of action an agent key must have a person approve: delete, production, credentials, billing, undo, all or none (default: the account's, billing only unless changed)", Value: "LIST"},
			}, Examples: []string{"gregale key create coding-agent --agent", "gregale key create agent-runner --scopes runs:write", "gregale key create ci-agent --scopes agent,deploy:write --projects api,web", "gregale key create sandbox-agent --scopes agent,deploy:write --approvals none"}},
			{Name: "rm", Short: "Revoke an API key", Positionals: []string{"<id>"}},
			{Name: subRotate, Short: "Rotate an API key", Positionals: []string{"<key-id>"}, Flags: []cliFlag{
				{Name: "revoke-old", Short: "revoke the old key now instead of after the grace window (use when the key leaked)", Bool: true},
				{Name: "grace-days", Short: "days the old key keeps working, for this rotation only (0 to 30)", Value: "N"},
			}, Examples: []string{"gregale key rotate 7f8c2a1e-6d3b-4c55-9a7e-0b1d2c3e4f5a", "gregale key rotate 7f8c2a1e-6d3b-4c55-9a7e-0b1d2c3e4f5a --revoke-old"}},
			{Name: "grace-window", Short: "Read or update the rotation grace window", Flags: []cliFlag{
				{Name: "reset", Short: "clear the account override and use the plan default", Bool: true},
				{Name: "days", Short: "new grace window in days (0 to 30)", Value: "N"},
			}},
		},
	},
	{
		Name:     "login",
		DocSlug:  "auth",
		Short:    "Authenticate this machine",
		Examples: []string{"gregale login", "gregale login --device", "printf '%s' \"$GREGALE_TOKEN\" | gregale login --token-stdin"},
		Flags: []cliFlag{
			{Name: "device", Short: "sign in with a code typed in a browser on another computer (SSH, headless)"},
			{Name: "token", Short: "use a pre-minted token (CI)", Value: "TOKEN"},
			{Name: "token-stdin", Short: "read a pre-minted token from stdin (CI)"},
			{Name: "insecure-storage", Short: "save the key to a plaintext file instead of the OS keychain (WSL, containers, SSH)", Bool: true},
		},
	},
	{
		Name:        "link",
		DocSlug:     "link",
		Short:       "Link this checkout to a Gregale project",
		Positionals: []string{"[<project-slug>]"},
		Examples:    []string{"gregale link --interactive", "gregale link my-project --interactive", "gregale link my-project --app my-api --env staging", "gregale link --app my-api"},
		Flags: []cliFlag{
			{Name: "interactive", Short: "choose project, app, and environment, review defaults, and confirm saving", Bool: true},
			{Name: "app", Short: "workload/app slug for app-scoped commands; alone, links the app (and its project, if any)", Value: "slug"},
			{Name: "environment", Short: "default project environment scope", Value: "environment"},
			{Name: "env", Short: "alias for --environment", Value: "environment"},
			{Name: "no-gitignore", Short: "do not add .gregale/ to .gitignore"},
		},
	},
	{
		Name:    "logout",
		DocSlug: "auth",
		Short:   "Revoke the managed CLI session and remove the stored token",
	},
	{
		Name:    "unlink",
		DocSlug: "link",
		Short:   "Remove the linked project from this checkout",
	},
	{Name: "profile", DocSlug: "config", Short: "Manage named connections to Gregale and their credentials", Examples: []string{"gregale config profile", "gregale config profile list", "gregale config profile --help"}, Subcommands: []cliSub{
		{Name: "add", Short: "Add a connection without changing the active profile", Positionals: []string{"<name>", "<api-url>"}},
		{Name: "list", Short: "List connections and the active profile"},
		{Name: "check", Short: "Verify the selected API connection and account identity", Examples: []string{"gregale config profile check", "gregale --profile staging profile check --timeout 5s --json"}, Flags: []cliFlag{{Name: "timeout", Short: "maximum request duration (default 10s)", Value: "DURATION"}}},
		{Name: "use", Short: "Select the default connection or choose and check one interactively", Positionals: []string{"[<name>]"}, Examples: []string{"gregale config profile use staging", "gregale config profile use --interactive"}, Flags: []cliFlag{{Name: "interactive", Short: "choose a saved connection, check its identity, and confirm switching", Bool: true}, {Name: "timeout", Short: "interactive connection check deadline (default 10s)", Value: "DURATION"}}},
		{Name: "remove", Short: "Remove an inactive connection and its credentials", Positionals: []string{"<name>"}},
	}},

	{
		Name:     "context",
		DocSlug:  "link",
		Short:    "Show linked targets, configuration sources, and missing defaults",
		Examples: []string{"gregale config context get", "gregale config context get --check --json", "gregale config context get --local-config"},
		Flags: []cliFlag{
			{Name: "local-config", Short: "offline project-root summary of preferences, required names, presets, and recovery records; invalid files fail", Bool: true},
			{Name: "problems-only", Short: "show only invalid local files, broken references, and recovery issues; requires --local-config", Bool: true},
			{Name: "check", Short: "fail when a linked project or default app is missing; does not verify remote resources", Bool: true},
			{Name: "verify", Short: "read authenticated account and verify configured linked project/app/environment", Bool: true},
			{Name: "timeout", Value: "DURATION", Short: "overall verification deadline (default 10s; requires --verify)"},
		},
		Subcommands: []cliSub{
			{Name: "save", Short: "Save current linked targets as a named local preset", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "replace", Bool: true, Short: "explicitly replace an existing preset"}}},
			{Name: "use", Short: "Validate and apply a preset for the currently linked project", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "dry-run", Bool: true, Short: "validate and preview without saving linked defaults"}}},
			{Name: "presets", Short: "List or manage local target presets", Examples: []string{"gregale config preset", "gregale config preset list", "gregale config preset --help"}, Subcommands: []cliSub{
				{Name: "copy", Short: "Copy a local preset without changing the active context", Positionals: []string{"<source-name>", "<new-name>"}, Examples: []string{"gregale config preset copy staging staging-eu"}},
				{Name: "rename", Short: "Rename a local preset while preserving its targets and active context", Positionals: []string{"<old-name>", "<new-name>"}, Examples: []string{"gregale config preset rename staging staging-eu"}},
				{Name: "update", Short: "Change selected preset targets without changing active context", Positionals: []string{"<name>"}, Flags: []cliFlag{
					{Name: "app", Value: "SLUG", Short: "validate and replace only the preset app"},
					{Name: "environment", Value: "SLUG", Short: "validate and replace only the preset environment"},
					{Name: "clear-app", Bool: true, Short: "remove only the preset app"},
					{Name: "clear-environment", Bool: true, Short: "remove only the preset environment"},
					{Name: "dry-run", Bool: true, Short: "validate and preview without saving the preset"},
				}},
				{Name: "list", Short: "List preset targets and their source file"},
				{Name: "show", Short: "Show one saved target preset", Positionals: []string{"<name>"}},
				{Name: "delete", Short: "Remove a local preset without changing linked targets", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "dry-run", Bool: true, Short: "preview targets and source path without deleting"}}, Examples: []string{"gregale config preset delete staging --dry-run"}},
			}},
			{Name: "set", Short: "Update selected linked defaults while preserving omitted settings", Examples: []string{"gregale config context set --env staging", "gregale config context set --app payments-api", "gregale config context set --clear-environment"}, Flags: []cliFlag{
				{Name: "dry-run", Bool: true, Short: "validate and display proposed defaults without saving"},
				{Name: "app", Value: "SLUG", Short: "validate and replace the default app in the linked project"},
				{Name: "environment", Value: "SLUG", Short: "validate and replace the default project environment"},
				{Name: "clear-app", Bool: true, Short: "remove only the default app locally"},
				{Name: "clear-environment", Bool: true, Short: "remove only the default environment locally"},
			}}},
	},
	{
		Name:    "signup",
		DocSlug: "auth",
		Short:   "Create a new account",
		Flags: []cliFlag{
			{Name: "email-only", Short: "send a one-time signup link to this email (no password prompt)", Value: "EMAIL"},
			{Name: "password-stdin", Short: "read password from stdin (CI; mutually exclusive with --email-only)"},
		},
	},
	{
		Name:        "logs",
		DocSlug:     "logs",
		Short:       "Search an app's runtime logs and HTTP requests, or follow them",
		CompactHelp: true,
		Examples:    []string{"gregale logs my-api --interactive", "gregale logs my-api --follow", "gregale logs my-api --follow --source http", "gregale logs --project shop --follow", "gregale logs my-api --since 1h --level error", "gregale logs views save runtime-errors --since 1h --level error", "gregale logs my-api --view runtime-errors"},
		Positionals: []string{"[<slug>]"},
		Flags: []cliFlag{
			{Name: "dry-run", Bool: true, Short: "preview effective target, source, and filters offline; no authentication or remote reads"},
			{Name: "view", Short: "reuse a local log view with compatible one-off filter overrides; saved view stays unchanged", Value: "NAME"},
			{Name: "saved-view", Bool: true, Short: "use the project-local preferred view and compatible overrides; excludes --view and other selectors"},
			{Name: "clear-status", Bool: true, Short: "remove the saved status filter for one ordinary HTTP view query; excludes --status"},
			{Name: "clear-grep", Bool: true, Short: "remove the saved text filter for one runtime view query; excludes --grep"},
			{Name: "clear-level", Bool: true, Short: "remove the saved level filter for one runtime view query; excludes --level"},
			{Name: "clear-route", Bool: true, Short: "remove the saved route filter for one HTTP view query; excludes --route"},
			{Name: "latest-failure", Short: "select latest failed deployment and read up to 500 retained build/deploy entries; accepts only an app target", Bool: true},
			{Name: "latest-request-error", Short: "select newest retained HTTP 5xx row; default 15m window; accepts app, since, route", Bool: true},
			{Name: "interactive", Common: true, Short: "choose source, time window, and filters and show the equivalent command", Bool: true},
			{Name: "follow", Common: true, Short: "stream new runtime lines, or new HTTP requests with --source http, until interrupted"},
			{Name: "deployment", Short: "deployment id or vN revision (default: latest)", Value: "ID"},
			{Name: "release", Short: "release id or revision (alias for --deployment)", Value: "ID|vN"},
			{Name: "source", Common: true, Short: "log source", Value: "SOURCE", ClosedSet: []string{"runtime", "http"}},
			{Name: "grep", Common: true, Short: "only show lines containing this substring", Value: "SUBSTR"},
			{Name: "since", Common: true, Short: "lookback duration or RFC3339 timestamp", Value: "15m|3d|RFC3339"},
			{Name: "level", Common: true, Short: "only show lines at this level", Value: "LEVEL", ClosedSet: []string{"info", "warn", "error"}},
			{Name: "status", Common: true, Short: "only show HTTP requests with this status", Value: "100..599"},
			{Name: "route", Common: true, Short: "only show HTTP requests for this route label", Value: "METHOD /path"},
			{Name: "request", Short: "show one HTTP request by public request id or row id", Value: "ID"},
			{Name: "trace", Short: "show HTTP access logs correlated with a W3C trace id", Value: "TRACE_ID"},
			{Name: "project", Short: "read every service of a project together, each line prefixed with its service", Value: "SLUG"},
			{Name: "service", Short: "with --project, only these services", Value: "NAME,..."},
			{Name: "limit", Short: "HTTP request page size (1..200)", Value: "N"},
			{Name: "all", Short: "read every retained HTTP request page"},
			{Name: "explain", Short: "summarize failures and error patterns; --json requires an unfiltered --deployment snapshot", Bool: true},
			{Name: "archive", Short: "read durable logs for one instance and UTC day"},
			{Name: "instance", Short: "instance id for --archive (1..128 ASCII letters, numbers, dots, underscores, or hyphens)", Value: "ID"},
			{Name: "date", Short: "UTC day for --archive: today, yesterday, or YYYY-MM-DD", Value: "DAY"},
		},
		Subcommands: []cliSub{
			{Name: "search", Short: "Search the app's log events by text, level, route and more", Notes: []string{
				"Filters combine: text, level, route, HTTP status, release, request ID and trace ID.",
			}, Positionals: []string{"[<slug>]"}, Examples: []string{
				"gregale logs search my-api --level error --since 6h",
				"gregale logs search my-api --q timeout --status 5xx --since 2h --json",
			}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (same as the <slug> positional; defaults to linked context)", Value: "SLUG"},
				{Name: "q", Short: "case-insensitive text the message contains (2..256 characters; windows up to 24h)", Value: "TEXT"},
				{Name: "since", Short: "window start: lookback or RFC3339 (default 1h)", Value: "15m|6h|3d|RFC3339"},
				{Name: "until", Short: "window end (default now)", Value: "RFC3339"},
				{Name: "source", Short: "ledger source", Value: "SOURCE", ClosedSet: []string{"runtime", "build", "deploy", "http", "network", "dns"}},
				{Name: "level", Short: "comma list of levels (trace, debug, info, warn, error, fatal)", Value: "LEVELS"},
				{Name: "route", Short: "exact route template, e.g. /checkout/{id}", Value: "ROUTE"},
				{Name: "status", Short: "HTTP status or class", Value: "502|5xx"},
				{Name: "deployment", Short: "deployment id", Value: "ID"},
				{Name: "request", Short: "request id or trace id", Value: "ID"},
				{Name: "trace", Short: "W3C trace id", Value: "TRACE_ID"},
				{Name: "limit", Short: "events per page (1..200)", Value: "N"},
				{Name: "saved", Short: "apply a saved search's filters; other flags override them", Value: "NAME"},
				{Name: "cursor", Short: "next_cursor from the previous page", Value: "CURSOR"},
			}},
			{Name: "facets", Short: "Count matching log events by source, level, status class and route", Positionals: []string{"[<slug>]"}, Examples: []string{
				"gregale logs facets my-api --since 24h",
				"gregale logs facets my-api --source http --status 5xx --since 7d",
			}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (same as the <slug> positional; defaults to linked context)", Value: "SLUG"},
				{Name: "q", Short: "case-insensitive text the message contains (2..256 characters; windows up to 24h)", Value: "TEXT"},
				{Name: "since", Short: "window start: lookback or RFC3339 (default 1h)", Value: "15m|6h|3d|RFC3339"},
				{Name: "until", Short: "window end (default now)", Value: "RFC3339"},
				{Name: "source", Short: "ledger source", Value: "SOURCE", ClosedSet: []string{"runtime", "build", "deploy", "http", "network", "dns"}},
				{Name: "level", Short: "comma list of levels (trace, debug, info, warn, error, fatal)", Value: "LEVELS"},
				{Name: "route", Short: "exact route template, e.g. /checkout/{id}", Value: "ROUTE"},
				{Name: "status", Short: "HTTP status or class", Value: "502|5xx"},
				{Name: "deployment", Short: "deployment id", Value: "ID"},
				{Name: "request", Short: "request id or trace id", Value: "ID"},
				{Name: "trace", Short: "W3C trace id", Value: "TRACE_ID"},
				{Name: "saved", Short: "apply a saved search's filters; other flags override them", Value: "NAME"},
			}},
			{Name: "saved", Short: "List, save or delete the app's server-side saved log searches", Positionals: []string{"[<slug>]"}, Examples: []string{
				"gregale logs saved my-api",
				"gregale logs saved save checkout-5xx my-api --route /checkout --status 5xx",
				"gregale logs saved delete checkout-5xx my-api",
			}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (same as the <slug> positional; defaults to linked context)", Value: "SLUG"},
			}, Subcommands: []cliSub{
				{Name: "list", Short: "List the app's saved searches and their filters", Positionals: []string{"[<slug>]"}, Examples: []string{"gregale logs saved list my-api"}},
				{Name: "save", Short: "Create a saved search or replace its filters (windows are not stored)", Positionals: []string{"<name>", "[<slug>]"}, Examples: []string{"gregale logs saved save db-errors my-api --source runtime --level error --q database"}, Flags: []cliFlag{
					{Name: "q", Short: "case-insensitive text the message contains (2..256 characters)", Value: "TEXT"},
					{Name: "source", Short: "ledger source", Value: "SOURCE", ClosedSet: []string{"runtime", "build", "deploy", "http", "network", "dns"}},
					{Name: "level", Short: "comma list of levels (trace, debug, info, warn, error, fatal)", Value: "LEVELS"},
					{Name: "route", Short: "exact route template, e.g. /checkout/{id}", Value: "ROUTE"},
					{Name: "status", Short: "HTTP status or class", Value: "502|5xx"},
					{Name: "deployment", Short: "deployment id", Value: "ID"},
					{Name: "request", Short: "request id or trace id", Value: "ID"},
					{Name: "trace", Short: "W3C trace id", Value: "TRACE_ID"},
				}},
				{Name: "delete", Short: "Delete a saved search", Positionals: []string{"<name>", "[<slug>]"}, Examples: []string{"gregale logs saved delete db-errors my-api"}},
			}},
			{Name: "defaults", Short: "Show or manage the project-local preferred log view", Examples: []string{"gregale logs defaults", "gregale logs defaults --help"}, Subcommands: []cliSub{
				{Name: "set", Short: "Save one existing log view name locally", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "dry-run", Bool: true, Short: "preview the preference path and selected filters without saving"}}, Examples: []string{"gregale logs defaults set errors --dry-run"}},
				{Name: "show", Short: "Show the preferred view, filters, reference health and preview", Flags: []cliFlag{{Name: "app", Value: "SLUG", Short: "target the preview command at an explicit, unverified app"}}, Examples: []string{"gregale logs defaults show --app payments-api"}},
				{Name: "clear", Short: "Clear the local preference without changing saved views", Flags: []cliFlag{{Name: "dry-run", Bool: true, Short: "preview the preference removal without deleting files"}}, Examples: []string{"gregale logs defaults clear --dry-run"}},
			}},
			{Name: "view", Short: "Save, list and reuse log filters, locally or shared with the team", Notes: []string{
				"Local views are what `logs views` manages; --shared stores a view on the server as `logs saved` does, so teammates and agents see it. Each verb takes the flags of the command it runs.",
			}, Examples: []string{"gregale logs view save errors --since 1h --level error", "gregale logs view save errors --shared --level error --app my-api", "gregale logs view list --shared --app my-api", "gregale logs view use errors --default", "gregale logs my-api --view errors"}, Subcommands: []cliSub{
				{Name: "list", Short: "List local or shared views", Flags: []cliFlag{{Name: "shared", Short: "list the app's server-side views", Bool: true, Capability: "log-search"}}},
				{Name: "show", Short: "Show one local view and its commands", Positionals: []string{"<name>"}},
				{Name: "save", Short: "Save filters as a local or shared view", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "shared", Short: "save on the server for the app", Bool: true, Capability: "log-search"}}},
				{Name: "delete", Short: "Delete a local or shared view", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "shared", Short: "delete the app's server-side view", Bool: true, Capability: "log-search"}}},
				{Name: "rename", Short: "Rename a local view", Positionals: []string{"<old-name>", "<new-name>"}},
				{Name: "copy", Short: "Copy a local view under a new name", Positionals: []string{"<source-name>", "<new-name>"}},
				{Name: "update", Short: "Change a local view's filters", Positionals: []string{"<name>"}},
				{Name: "use", Short: "Make a local view the project's default", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "default", Short: "save it as the project-local preferred view", Bool: true, Req: true}}},
			}},
			{Name: "views", Short: "List or manage reusable local log filters", Flags: []cliFlag{{Name: "name", Value: "TEXT", Short: "list view names containing literal, case-sensitive text"}, {Name: "source", Value: "SOURCE", ClosedSet: []string{"runtime", "http"}, Short: "list only saved views of this log source"}, {Name: "details", Bool: true, Short: "include saved filters and query/preview commands in JSON entries"}, {Name: "app", Value: "SLUG", Short: "target generated commands at an explicit, unverified app"}}, Examples: []string{"gregale logs views", "gregale logs views --source http", "gregale logs views --name errors", "gregale --json logs views --details", "gregale logs views list", "gregale logs views --help"}, Subcommands: []cliSub{
				{Name: "copy", Short: "Copy saved filters as a starting point; the source is kept", Flags: []cliFlag{{Name: "dry-run", Bool: true, Short: "preview filters and destination without writing"}}, Positionals: []string{"<source-name>", "<new-name>"}, Examples: []string{"gregale logs views copy errors checkout-errors"}},
				{Name: "list", Short: "List saved log views and copyable query previews", Flags: []cliFlag{{Name: "name", Value: "TEXT", Short: "list view names containing literal, case-sensitive text"}, {Name: "source", Value: "SOURCE", ClosedSet: []string{"runtime", "http"}, Short: "list only saved views of this log source; HTTP includes latest-error views"}, {Name: "details", Bool: true, Short: "include saved filters and query/preview commands in JSON entries"}, {Name: "app", Value: "SLUG", Short: "target generated commands at an explicit, unverified app"}}, Examples: []string{"gregale logs views list", "gregale --json logs views list --details"}},
				{Name: "show", Short: "Show saved filters and copyable query previews", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "app", Value: "SLUG", Short: "target generated commands at an explicit, unverified app"}, {Name: "details", Bool: true, Short: "include saved filters and query/preview commands in JSON output"}}, Examples: []string{"gregale logs views show errors --app my-api", "gregale --json logs views show errors --app my-api --details"}},
				{Name: "rename", Short: "Rename a saved view without changing filters", Notes: []string{"Never overwrites another view."}, Flags: []cliFlag{{Name: "dry-run", Bool: true, Short: "preview filters, destination, and preferred-view impact without writing"}}, Positionals: []string{"<old-name>", "<new-name>"}},
				{Name: "update", Short: "Change selected filters; omitted settings are kept", Notes: []string{"The view type is preserved."}, Positionals: []string{"<name>"}, Flags: []cliFlag{
					{Name: "dry-run", Bool: true, Short: "validate proposed filters and show their run command without saving"},
					{Name: "since", Value: "DURATION", Short: "replace relative window"},
					{Name: "route", Value: "PATH", Short: "replace HTTP route"},
					{Name: "grep", Value: "TEXT", Short: "replace runtime text filter"},
					{Name: "level", Value: "LEVEL", Short: "replace runtime level"},
					{Name: "status", Value: "N", Short: "replace HTTP status; 0 clears it"},
					{Name: "limit", Value: "N", Short: "replace normal HTTP page size"},
					{Name: "follow", Bool: true, Short: "replace runtime follow mode; false disables it"},
					{Name: "clear-route", Bool: true, Short: "remove route filter"},
					{Name: "clear-grep", Bool: true, Short: "remove text filter"},
					{Name: "clear-level", Bool: true, Short: "remove level filter"},
				}},
				{Name: "delete", Short: "Delete a local log view", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "dry-run", Bool: true, Short: "preview source, filters, and storage path without deleting"}}, Examples: []string{"gregale logs views delete checkout-errors --dry-run"}},
				{Name: "save", Short: "Save filters as a named view", Positionals: []string{"<name>"}, Flags: []cliFlag{
					{Name: "dry-run", Short: "preview proposed filters, replacement, and commands without saving", Bool: true},
					{Name: "latest-request-error", Short: "save newest HTTP 5xx selection with a relative window and optional route", Bool: true},
					{Name: "source", Short: "runtime (default) or http", Value: "SOURCE", ClosedSet: []string{"runtime", "http"}},
					{Name: "since", Short: "relative window (default 15m)", Value: "DURATION"},
					{Name: "level", Short: "runtime log level", Value: "LEVEL"},
					{Name: "grep", Short: "runtime text filter", Value: "TEXT"},
					{Name: "follow", Short: "follow runtime output", Bool: true},
					{Name: "status", Short: "exact HTTP status", Value: "100..599"},
					{Name: "route", Short: "HTTP route filter", Value: "PATH"},
					{Name: "limit", Short: "HTTP page size (default 100)", Value: "1..200"},
					{Name: "replace", Short: "replace an existing view", Bool: true},
				}},
			}},
		},
	},
	{
		Name:    "metrics",
		DocSlug: "metrics",
		Short:   "Show app or account metrics, or the service map",
		Flags: []cliFlag{
			{Name: "range", Short: "window (5m|15m|1h|6h|24h|7d|15d)", Value: "WINDOW", ClosedSet: []string{"5m", "15m", "1h", "6h", "24h", "7d", "15d"}},
			{Name: "account", Short: "account-wide roll-up"},
			{Name: "services", Short: "service map of app-to-app calls (default range 1h)", Capability: "service-map"},
			{Name: "custom", Short: "history of one pushed custom metric (ranges 1h|6h|24h|7d|15d)", Value: "NAME"},
		},
		Positionals: []string{"[<slug>]"},
	},
	{
		Name:    "analytics",
		DocSlug: "analytics",
		Short:   "Break down past requests by route, country, referrer or status",
		Flags: []cliFlag{
			{Name: "since", Short: "lookback window", Value: "WINDOW"},
			{Name: "until", Short: "exclusive RFC3339 end", Value: "TIMESTAMP"},
			{Name: "by", Short: "grouping dimension", Value: "DIMENSION", ClosedSet: []string{"route", "country", "referrer_host", "ua_family", "status", "consumer_id"}},
			{Name: "range", Short: "lookback window; same as --since (gregale metric --range)", Value: "WINDOW"},
		},
		Positionals: []string{"[<slug>]"},
	},
	{
		Name:    "route-resources",
		DocSlug: "analytics",
		Short:   "Show which routes an app's memory and CPU peaks come from",
		Flags: []cliFlag{
			{Name: "since", Short: "lookback window, at most 336h", Value: "WINDOW"},
			{Name: "range", Short: "lookback window; same as --since (gregale metric --range)", Value: "WINDOW"},
		},
		Positionals: []string{"[<slug>]"},
	},
	{
		Name:      "insights",
		DocSlug:   "flags",
		Short:     "Product analytics: event series, funnels, retention, flag splits",
		HelpNotes: []string{"Events come from the Flags SDK's track(). Breakdowns take flag:KEY or property:KEY; a unit's flag value is the one on its anchor event, else its earliest event that carries the flag."},
		Subcommands: []cliSub{
			{Name: "events", Short: "Count an event per day or hour", Positionals: []string{"<event>"}, Flags: append(insightsMetaCommon(),
				cliFlag{Name: "interval", Short: "day (default) or hour", Value: "INTERVAL"},
				cliFlag{Name: "where", Short: "property filter KEY:VALUE (repeatable)", Value: "KEY:VALUE", Repeatable: true})},
			{Name: "funnel", Short: "Count units that complete steps in order within a window", Positionals: []string{"<step>", "<step>", "[<step>...]"}, Flags: append(insightsMetaCommon(),
				cliFlag{Name: "window", Short: "conversion window, 1h to 720h (default 168h)", Value: "DURATION"})},
			{Name: "retention", Short: "Show how many units come back after their first start event", Positionals: []string{"<start-event>", "<return-event>"}, Flags: append(insightsMetaCommon(),
				cliFlag{Name: "period", Short: "day (default) or week", Value: "PERIOD"},
				cliFlag{Name: "periods", Short: "periods after the cohort, 1 to 12 (default 7)", Value: "N"})},
			{Name: "requests", Short: "Show requests, server errors and p95 latency per value of a flag", Flags: []cliFlag{
				{Name: "project", Short: "project slug", Value: "slug", Req: true}, {Name: "environment", Short: "named environment (default production)", Value: "slug"},
				{Name: "flag", Short: "the flag to split by", Value: "KEY", Req: true},
				{Name: "from", Short: "RFC 3339 time or duration ago such as 36h (default 1 day)", Value: "TIME"}, {Name: "until", Short: "RFC 3339 time or duration ago (default now)", Value: "TIME"}}},
			{Name: "cohorts", Short: "Save customer cohorts that flag rules can target", Notes: []string{"Rules target a cohort with --attr cohort=KEY. Members are recomputed hourly; Hobby 1,000 / Pro 10,000 / Scale 100,000 customers per cohort, 20 cohorts per environment."}, Subcommands: []cliSub{
				{Name: "list", Short: "List the environment's cohorts and their member counts", Flags: insightCohortMetaScope()},
				{Name: "create", Short: "Save a cohort from an event, a missing event or a funnel", Positionals: []string{"<key>"}, Examples: []string{"gregale insight cohort create power-buyers --kind did --event order_completed --min-count 3 --days 30 --project shop"}, Flags: append(insightCohortMetaScope(),
					cliFlag{Name: "kind", Short: "did, did_not or funnel", Value: "KIND", Req: true},
					cliFlag{Name: "event", Short: "the event (did, did_not)", Value: "EVENT"},
					cliFlag{Name: "days", Short: "look back this many days", Value: "N", Req: true},
					cliFlag{Name: "min-count", Short: "did: at least this many events (default 1)", Value: "N"},
					cliFlag{Name: "step", Short: "funnel step event (repeatable, 2 to 6)", Value: "EVENT", Repeatable: true},
					cliFlag{Name: "window", Short: "funnel completion window, 1h to 720h", Value: "DURATION"},
					cliFlag{Name: "where", Short: "event property filter KEY:VALUE (repeatable)", Value: "KEY:VALUE", Repeatable: true})},
				{Name: "get", Short: "Show a cohort's definition, members and last refresh", Positionals: []string{"<key>"}, Flags: insightCohortMetaScope()},
				{Name: "delete", Short: "Delete a cohort; rules that target it stop matching", Positionals: []string{"<key>"}, Flags: insightCohortMetaScope()},
				{Name: "refresh", Short: "Recompute a cohort's members now", Positionals: []string{"<key>"}, Flags: insightCohortMetaScope()},
			}},
			{Name: "saved", Short: "Save analytics queries to run, export, digest and alert on", Notes: []string{"Anyone who can read the project lists and runs saved insights. Digests go out at 08:00 UTC (weekly on Mondays); alerts are checked every 15 minutes. 50 saved insights per environment, 5 channels each."}, Subcommands: []cliSub{
				{Name: "list", Short: "List the environment's saved insights, last values and schedules", Flags: insightCohortMetaScope()},
				{Name: "save", Short: "Save an events, funnel or retention query", Positionals: []string{"<key>"}, Examples: []string{
					"gregale insight saved create checkout-conv --kind funnel --step signup --step order_completed --days 14 --project shop",
					"gregale insight saved create orders --kind events --event order_completed --digest weekly --alert lt:100 --channel CHANNEL_ID --project shop"}, Flags: append(insightCohortMetaScope(),
					cliFlag{Name: "kind", Short: "events, funnel or retention", Value: "KIND", Req: true},
					cliFlag{Name: "name", Short: "display name (default the key)", Value: "NAME"},
					cliFlag{Name: "days", Short: "cover the last N days (default 7, 28 for retention)", Value: "N"},
					cliFlag{Name: "event", Short: "events: the event", Value: "EVENT"},
					cliFlag{Name: "measure", Short: "events: events (default) or value", Value: "MEASURE"},
					cliFlag{Name: "interval", Short: "events: day (default) or hour", Value: "INTERVAL"},
					cliFlag{Name: "where", Short: "events: property filter KEY:VALUE (repeatable)", Value: "KEY:VALUE", Repeatable: true},
					cliFlag{Name: "step", Short: "funnel: step event (repeatable, 2 to 6)", Value: "EVENT", Repeatable: true},
					cliFlag{Name: "window", Short: "funnel: conversion window, 1h to 720h", Value: "DURATION"},
					cliFlag{Name: "start-event", Short: "retention: the start event", Value: "EVENT"},
					cliFlag{Name: "return-event", Short: "retention: the return event", Value: "EVENT"},
					cliFlag{Name: "period", Short: "retention: day (default) or week", Value: "PERIOD"},
					cliFlag{Name: "periods", Short: "retention: periods after the cohort, 1 to 12", Value: "N"},
					cliFlag{Name: "unit", Short: "customer (default) or subject", Value: "UNIT"},
					cliFlag{Name: "by", Short: "breakdown: flag:KEY or property:KEY", Value: "BREAKDOWN"},
					cliFlag{Name: "digest", Short: "send a daily or weekly digest", Value: "SCHEDULE"},
					cliFlag{Name: "alert", Short: "alert when the value crosses OP:THRESHOLD (gt, gte, lt, lte); funnel and retention values are fractions", Value: "OP:THRESHOLD"},
					cliFlag{Name: "channel", Short: "notification channel ID for digests and alerts (repeatable)", Value: "ID", Repeatable: true},
					cliFlag{Name: "replace", Short: "replace the saved insight with this key"})},
				{Name: "get", Short: "Show a saved insight, its schedule and last scheduled run", Positionals: []string{"<key>"}, Flags: insightCohortMetaScope()},
				{Name: "run", Short: "Run a saved insight now, or export it as CSV", Positionals: []string{"<key>"}, Flags: append(insightCohortMetaScope(),
					cliFlag{Name: "format", Short: "table (default), json or csv", Value: "FORMAT"})},
				{Name: "delete", Short: "Delete a saved insight; its digests and alert stop", Positionals: []string{"<key>"}, Flags: insightCohortMetaScope()},
			}},
		},
	},
	{
		Name:      "mfa",
		DocSlug:   "mfa",
		Short:     "Set up and manage multi-factor authentication",
		HelpNotes: []string{"MFA actions open a signed-in browser form. Enter codes and passwords there. No CLI API key is needed; --json returns the URL and requires_browser. Legacy code, password and QR-output arguments are accepted for compatibility but are not submitted or exported."},
		Subcommands: []cliSub{
			{Name: "enroll", Short: "Open authenticator setup in the browser", Flags: []cliFlag{{Name: "qr-out", Short: "legacy option; the browser displays the QR code", Value: "PATH"}}},
			{Name: "confirm", Short: "Open enrollment confirmation in the browser", Positionals: []string{"[<6-digit-code>]"}, Flags: []cliFlag{{Name: "code", Short: "legacy option; enter the code in the browser", Value: "CODE"}}},
			{Name: "verify", Short: "Open authenticator verification in the browser", Positionals: []string{"[<6-digit-code>]"}, Flags: []cliFlag{{Name: "code", Short: "legacy option; enter the code in the browser", Value: "CODE"}}},
			{Name: "recover", Short: "Open recovery in the browser", Positionals: []string{"[<recovery-code>]"}, Flags: []cliFlag{{Name: "code", Short: "legacy option; enter the code in the browser", Value: "CODE"}}},
			{Name: "disable", Short: "Open MFA removal in the browser", Flags: []cliFlag{{Name: "password", Short: "legacy option; enter the password in the browser", Value: "PASSWORD"}, {Name: "recovery-code", Short: "legacy option; enter the recovery code in the browser", Value: "CODE"}}},
			{Name: "rotate", Short: "Open new recovery codes in the browser", Notes: []string{"Your current recovery codes stop working."}},
		},
	},
	{
		Name:    "open",
		DocSlug: "open",
		Short:   "Open an app's URL in your browser",
		Subcommands: []cliSub{
			{Name: "docs", Short: "Open a CLI docs page", Notes: []string{"Usage: open docs [<slug>]."}},
		},
		Flags:       []cliFlag{{Name: "app", Short: appSlugFlagUsage, Value: "SLUG"}, {Name: "dashboard", Short: "open the dashboard page instead of the live URL", Bool: true}},
		Positionals: []string{"[<slug>]"},
	},
	{
		Name:    "orgs",
		DocSlug: "orgs",
		Short:   "Manage orgs, members, and workspace activity",
		Subcommands: []cliSub{
			{Name: "standards", Short: "Manage versioned application standards", Subcommands: []cliSub{
				{Name: "assignments", Short: "Inspect current versions and revisions, including inactive assignments", Subcommands: standardAssignmentCLIHelp(), Examples: []string{"gregale org standards assignments list --org acme --limit 100", "gregale org standards assignments show --org acme --id ASSIGNMENT_UUID"}},
				{Name: "reviews", Short: "Preview assignment changes and inspect saved reviews", Subcommands: standardReviewCLIHelp()},
				{Name: "operation", Short: "Inspect rollout progress or apply gated operator controls", Flags: standardInspectionCLIHelp("operation UUID"), Subcommands: standardOperationCLIHelp()},
				{Name: "exceptions", Short: "Inspect history or manage bounded exceptions", Flags: standardExceptionCLIHelp(), Subcommands: standardExceptionMutationCLIHelp()},
				{Name: "local-intent", Short: "Replace permitted local settings with revision checks; release gated", Flags: standardMutationCLIHelp(false)},
				{Name: "application", Short: "Inspect application adoption and installed standards", Flags: []cliFlag{
					{Name: "org", Short: "organization slug", Value: "SLUG", Req: true},
					{Name: "app", Short: "application UUID", Value: "UUID", Req: true},
				}},
				{Name: "destinations", Short: "Manage immutable logging destination references", Subcommands: standardResourceCLIHelp()},
				{Name: "publishers", Short: "Manage immutable trusted publisher references", Subcommands: standardResourceCLIHelp()},
				{Name: "list", Short: "List the organization's latest standard versions", Flags: []cliFlag{
					{Name: "org", Short: "organization slug", Value: "SLUG", Req: true},
					{Name: "after", Short: "last standard slug from the previous page", Value: "SLUG"},
					{Name: "limit", Short: "page size (1..100)", Value: "N"},
				}},
				{Name: "show", Short: "Inspect an immutable standard version", Flags: []cliFlag{
					{Name: "org", Short: "organization slug", Value: "SLUG", Req: true},
					{Name: "standard", Short: "standard slug", Value: "SLUG", Req: true},
					{Name: "version", Short: "version; omitted reads the latest", Value: "N"},
				}},
				{Name: "publish", Short: "Publish a candidate version; does not activate it", Examples: []string{"gregale org standards publish --org acme --standard production-baseline --file standard.json --expected-version 0"}, Flags: []cliFlag{
					{Name: "org", Short: "organization slug", Value: "SLUG", Req: true},
					{Name: "standard", Short: "standard slug", Value: "SLUG", Req: true},
					{Name: "file", Short: "standard definition JSON file", Value: "PATH", Req: true},
					{Name: "expected-version", Short: "current version; 0 creates a new standard", Value: "N", Req: true},
					{Name: "description", Short: "version description", Value: "TEXT"},
				}},
			}},
			{Name: "ls", Aliases: []string{"list"}, Short: "List orgs", Flags: []cliFlag{
				{Name: "all", Short: "include deleted organizations (their slugs are released 30 days after deletion)"},
			}},
			{Name: "create", Short: "Create an org", Positionals: []string{"[<slug>]"}, Flags: []cliFlag{
				{Name: "slug", Short: "org slug, or the first argument (lowercase alphanumeric + dashes)", Value: "SLUG"},
				{Name: "name", Short: "display name", Value: "TEXT", Req: true},
			}},
			{Name: "info", Short: "Show one org", Positionals: []string{"<slug>"}},
			{Name: "activity", Short: "Show the global infrastructure timeline", Flags: []cliFlag{
				{Name: "org", Short: "organization slug", Value: "SLUG", Req: true},
				{Name: "before", Short: "alias for --cursor", Value: "CURSOR"},
				{Name: "cursor", Value: "CURSOR", Short: "opaque continuation cursor"},
				{Name: "all", Short: "walk every page"},
				{Name: "kind-prefix", Short: "filter by activity kind prefix", Value: "PREFIX"},
				{Name: "actor-type", Short: "filter by actor category", Value: "TYPE", ClosedSet: []string{"user", "api_key", "github", "system", "operator"}},
				{Name: "app-id", Short: "filter by application UUID", Value: "UUID"},
				{Name: "limit", Short: "page size (1..100)", Value: "N"},
			}},
			{Name: "rm", Short: "Delete one org in your signed-in browser", Positionals: []string{"<slug>"}, Flags: []cliFlag{{Name: "yes", Short: "accepted for compatibility; the browser page confirms (aliases: -q, --quiet)", Bool: true}}},
			{Name: "members", Short: "Manage org members", Subcommands: []cliSub{
				{Name: "list", Short: "List org members", Positionals: []string{"[slug]"}, Flags: []cliFlag{{Name: "org", Short: "organization slug", Value: "SLUG"}}},
				{Name: "invite", Short: "Invite a member by email", Flags: []cliFlag{
					orgSlugFlag,
					{Name: "email", Short: "invitee email", Value: "ADDR", Req: true},
					{Name: "role", Short: "role (default developer; owner is rejected)", Value: "ROLE", ClosedSet: orgMemberRoles},
					{Name: "no-email", Short: "do not email the invitee; send them the printed token yourself", Bool: true},
				}},
				{Name: "change-role", Short: "Change a member's role", Flags: []cliFlag{
					orgSlugFlag,
					{Name: "user", Short: "member user ID", Value: "USER-ID", Req: true},
					{Name: "role", Short: "new role (owner is rejected)", Value: "ROLE", Req: true, ClosedSet: orgMemberRoles},
				}},
				{Name: "rm", Short: "Remove a member", Flags: []cliFlag{
					orgSlugFlag,
					{Name: "user", Short: "member user ID", Value: "USER-ID", Req: true},
				}},
			}},
			{Name: "keys", Short: "Manage org API keys", Subcommands: []cliSub{
				{Name: "list", Short: "List org API keys", Flags: []cliFlag{orgSlugFlag}},
				{Name: "add", Short: "Create an org API key; the plaintext is shown once", Positionals: []string{"<label>"}, Flags: []cliFlag{
					orgSlugFlag,
					{Name: "label", Short: "key label (same as the positional label; kept for scripts)", Value: "TEXT"},
					{Name: "scopes", Short: "comma-separated scopes (default admin)", Value: "SCOPES"},
					{Name: "role", Short: "cap on the organization role the key acts with (default: follows your role)", Value: "ROLE", ClosedSet: []string{"admin", "developer", "viewer", "billing"}},
					{Name: "projects", Short: "limit an agent key to these projects (comma-separated slugs)", Value: "SLUG,..."},
					{Name: "approvals", Short: "kinds of action an agent key must have a person approve: delete, production, credentials, billing, undo, all or none (default: the account's, billing only unless changed)", Value: "LIST"},
				}},
				{Name: "info", Short: "Show one org API key", Positionals: []string{"<key-id>"}, Flags: []cliFlag{orgSlugFlag}},
				{Name: "rm", Short: "Revoke an org API key", Positionals: []string{"<key-id>"}, Flags: []cliFlag{orgSlugFlag}},
				{Name: "rotate", Short: "Rotate an org API key; the new plaintext is shown once", Positionals: []string{"<key-id>"}, Flags: []cliFlag{
					orgSlugFlag,
					{Name: "label", Short: "new label (empty keeps the current one)", Value: "TEXT"},
				}},
			}},
			{Name: "support-access", Short: "See and revoke support access to the org's apps; reject requests", Notes: []string{"Support access lets Gregale support deploy the production branch, retry, cancel, roll back and restart the org's apps for a limited time. It never reaches secrets, configuration, members, keys or billing.", "Granting and approving need a signed-in browser: use the dashboard's Support access page."}, Subcommands: []cliSub{
				{Name: "list", Short: "List support grants and open requests", Flags: []cliFlag{orgSlugFlag, {Name: "json", Short: "Print JSON", Bool: true}}, Examples: []string{"gregale org support list --org acme"}},
				{Name: "revoke", Short: "End a support grant now", Positionals: []string{"GRANT_ID"}, Notes: []string{"Owners and admins only. An API key may revoke: taking access away is always safe."}, Flags: []cliFlag{orgSlugFlag}, Examples: []string{"gregale org support revoke --org acme 3f2a…"}},
				{Name: "reject", Short: "Reject a support access request", Positionals: []string{"REQUEST_ID"}, Notes: []string{"Owners and admins only."}, Flags: []cliFlag{orgSlugFlag}},
				{Name: "approve", Short: "Print the dashboard page that grants or approves support access", Flags: []cliFlag{orgSlugFlag}},
			}},
			{Name: "agent-policy", Short: "Show or set whether agents may act in the org", Notes: []string{"The policy also caps the capabilities agents may hold beyond inspection."}, Subcommands: []cliSub{
				{Name: "get", Short: "Show the org's agent policy", Flags: []cliFlag{orgSlugFlag}},
				{Name: "set", Short: "Allow or deny agents and cap their capabilities", Notes: []string{"Owners and admins only. Without --capabilities, an allowed policy keeps its current capabilities.", "Revokes, at once, the agent connections the new policy no longer allows."}, Examples: []string{"gregale org agent policy set --org acme --agents allow --capabilities deploy:write,secrets:request", "gregale org agent policy set --org acme --agents deny"}, Flags: []cliFlag{
					orgSlugFlag,
					{Name: "agents", Short: "allow or deny agents in the org", Value: "allow|deny", Req: true},
					{Name: "capabilities", Short: "comma-separated capabilities agents may get: deploy:write, secrets:request, storage:manage, postgres:manage; empty for read-only", Value: "LIST"},
					{Name: "approvals", Short: "kinds of action every agent must have a person approve: delete, production, credentials, billing, all or none", Value: "LIST"},
					{Name: "approval-channels", Short: "comma-separated names of your notification channels that also get the org's agents' approval requests; empty for none", Value: "NAMES"},
					{Name: "max-budget", Short: "ceiling on every agent's monthly budget for always-on capacity, in US dollars", Value: "USD"},
					{Name: "clear-max-budget", Short: "remove the ceiling on agents' budgets", Bool: true},
				}},
			}},
			{Name: "transfer-ownership", Short: "Transfer org ownership in your signed-in browser", Flags: []cliFlag{
				orgSlugFlag,
				{Name: "to", Short: "user ID of the new owner", Value: "USER-ID", Req: true},
			}},
			{Name: "owner-add", Short: "Make a member another owner in your signed-in browser", Flags: []cliFlag{
				orgSlugFlag,
				{Name: "member", Short: "user ID of the member", Value: "USER-ID", Req: true},
			}},
			{Name: "owner-remove", Short: "Make an owner an admin in your signed-in browser", Flags: []cliFlag{
				orgSlugFlag,
				{Name: "member", Short: "user ID of the owner", Value: "USER-ID", Req: true},
			}},
			{Name: "leave", Short: "Leave an org you are a member of", Notes: []string{"The last owner adds another owner or transfers ownership first. Personal orgs cannot be left."}, Positionals: []string{"ORG_SLUG"}, Flags: []cliFlag{
				{Name: "yes", Short: "leave without prompting", Bool: true},
			}},
			{Name: "convert", Short: "Move everything into your personal account and delete the org, in your signed-in browser", Notes: []string{"Only an org whose one member is you converts. Projects and apps move with their databases, domains, crons and secrets; the org's API keys are revoked and its subscription ends at the end of the period.", "Refused, naming each, while the org holds apps another account created or databases and buckets bound to no app, or while your personal plan does not fit what moves."}, Flags: []cliFlag{orgSlugFlag}},
			{Name: "seat-usage", Short: "Show seat usage", Flags: []cliFlag{orgSlugFlag}},
			{Name: "invitations", Short: "Manage org invitations", Subcommands: []cliSub{
				{Name: "list", Short: "List pending invitations", Flags: []cliFlag{
					orgSlugFlag,
					{Name: "limit", Short: "max rows (1..200)", Value: "N"},
				}},
				{Name: "list-all", Short: "List invitations in every state", Flags: []cliFlag{orgSlugFlag}},
				{Name: "revoke", Short: "Revoke a pending invitation", Flags: []cliFlag{
					orgSlugFlag,
					{Name: "invitation", Short: "invitation ID", Value: "ID", Req: true},
				}},
			}},
			{Name: "me", Short: "Show current org membership"},
			{Name: "update", Short: "Update org metadata", Flags: []cliFlag{
				orgSlugFlag,
				{Name: "name", Short: "new display name (1..120 chars)", Value: "TEXT"},
				{Name: "plan", Short: "new plan", Value: "PLAN", ClosedSet: []string{"free", "hobby", "pro", "scale"}},
			}},
		},
	},
	{
		Name:        "overage-cap",
		DocSlug:     "overage-cap",
		Short:       "Set the monthly spend cap for usage beyond your plan",
		HelpNotes:   []string{"A paid plan always keeps a cap, at most Hobby $75, Pro $200 or Scale $1,000; ask support for a higher one."},
		Flags:       []cliFlag{{Name: "clear", Short: "remove the cap (Free accounts only; a paid plan keeps one)"}},
		Positionals: []string{"<cents>"},
	},
	{
		Name:        "park",
		DocSlug:     "park-wake",
		Short:       "Stop all of an app's instances until its next request",
		HelpNotes:   []string{"A min-instances floor stays off, and unbilled, until the next request."},
		Positionals: []string{"<slug>"},
		Examples:    []string{"gregale app park my-api"},
	},
	{
		Name:      "plan",
		DocSlug:   "plan",
		Short:     "Change your subscription plan",
		HelpNotes: []string{"Plans: free, hobby, pro and scale. Paid upgrades open the billing provider's checkout."},
		Examples:  []string{"gregale billing plan pro"},
		Flags: []cliFlag{
			{Name: "yes", Short: "confirm a plan downgrade without prompting", Bool: true},
		},
		Positionals: []string{"<plan>"},
		ClosedSet:   []string{"free", "hobby", "pro", "scale"},
	},
	{
		Name: "auth", DocSlug: "application-auth", Short: "Add sign-up, sessions and users to your app (not your Gregale login)", Unreleased: true,
		Subcommands: []cliSub{
			{Name: "init", Short: "Set up Auth for the project in this directory", Positionals: []string{"[<name>]"}, Flags: []cliFlag{
				{Name: "database", Value: "DATABASE", Short: "existing managed database name or ID (default: reuse or create NAME-db)"},
				{Name: "framework", Value: "FRAMEWORK", Short: "project framework (default: detected)", ClosedSet: []string{"next", "react", "html", "node", "python"}},
				{Name: "dir", Value: "DIR", Short: "project directory (default .)"},
				{Name: "site-url", Value: "URL", Short: "application URL users return to after sign-in (default: the framework's local dev URL)"},
				{Name: "region", Value: "REGION", Short: "region for a new database"},
				{Name: "email-provider", Value: "PROVIDER", Short: "HTTPS email provider for a new Auth app (without one, sign-up confirmations and password resets fail)", ClosedSet: []string{"resend", "postmark"}},
				{Name: "email-from", Value: "SENDER", Short: "with --email-provider: sender address, or a display name with the address in angle brackets"},
				{Name: "email-api-key-stdin", Short: "with --email-provider: read the provider API key from stdin (prompted on a terminal)"},
				{Name: "typescript", Short: "write TypeScript files (default: when tsconfig.json exists)"},
				{Name: "src", Short: "put Next.js or Node files under src/ (default: when the project uses src/)"},
				{Name: "next-major", Value: "N", Short: "Next.js major version (default: from package.json); 16 and later get proxy instead of middleware"},
				{Name: "fastapi", Short: "add the FastAPI dependency to the Python verifier (default: when FastAPI is a dependency)"},
				{Name: "esm", Short: "the Node project is an ES module package (default: from package.json)"},
				{Name: "yes", Short: "create the database and Auth app without asking"},
				{Name: "dry-run", Short: "show what would be created and written, and change nothing"},
				{Name: "no-write", Short: "set up Auth but return the project files instead of writing them"},
				{Name: "local", Short: "wire the project to gregale auth dev on localhost instead of creating anything"},
				{Name: "port", Value: "N", Short: "with --local: the port gregale auth dev listens on (default 9999)"},
			}, Notes: []string{"NAME defaults to the directory's name with -auth. An existing Auth app of that name is reused; otherwise the database (NAME-db, or --database) and the app are created after you confirm, showing what the plan includes.", "Files are added, never overwritten: Next.js gets a sign-in page on the hosted pages, a session cookie for server components and middleware protecting /dashboard; React (Vite) a client and a RequireAuth component; plain HTML a script; Node and Python a token verifier."},
				Examples: []string{"gregale auth init", "gregale auth init shop-auth --database shop-db --yes", "gregale auth init --dry-run --json", "gregale auth init --local"}},
			{Name: "dev", Short: "Run a local Auth app on localhost, with no account needed", Flags: []cliFlag{
				{Name: "port", Value: "N", Short: "port on localhost (default 9999)"},
				{Name: "dir", Value: "DIR", Short: "project directory (default .)"},
				{Name: "site-url", Value: "URL", Short: "application URL sign-ins return to (default: the framework's local dev URL)"},
				{Name: "redirect-url", Value: "URL", Short: "another URL sign-ins may return to (repeatable)"},
				{Name: "state", Value: "FILE", Short: "state file (default DIR/.gregale/auth-dev/state.json, kept out of git)"},
				{Name: "reset", Short: "start with no users, sessions or organizations"},
				{Name: "test-code", Value: "CODE", Short: "code test addresses receive (default 424242)"},
				{Name: "org-claims", Value: "MODE", Short: "put the active organization in tokens (default on)", ClosedSet: []string{"on", "off"}},
				{Name: "authz", Value: "FILE", Short: "roles and policies file, as for auth create --authz"},
				{Name: "app-name", Value: "NAME", Short: "application name on the sign-in pages (default: the directory name)"},
			}, Notes: []string{"Serves the hosted sign-in pages, tokens, the two-step (authenticator) sign-in and organizations offline.", "Emails and texts are printed in the terminal, never sent. Addresses ending in .test and +1 555 555 0100-0199 numbers are test users: their code is the test code, and gregale auth test-session --local ADDRESS signs one in without a code.", "Providers, passkeys, SSO, the OAuth server, CAPTCHA and hooks are not emulated; their endpoints answer 501 not_in_emulator."},
				Examples: []string{"gregale auth dev", "gregale auth dev --port 9998 --reset", "gregale auth init --local && gregale auth dev"}},
			{Name: "test-session", Short: "Sign a test address in and print the session, for API tests", Positionals: []string{"[name]", "<address>"}, Flags: []cliFlag{
				{Name: "url", Value: "URL", Short: "the Auth app's URL, for a staging or preview scope"},
				{Name: "local", Short: "the local Auth app from gregale auth dev"},
				{Name: "port", Value: "N", Short: "with --local, its port (default 9999)"},
				{Name: "access-token", Short: "print only the access token"},
				{Name: "admin-key-stdin", Short: "read the admin key (users:write) from stdin (prompted on a terminal)"},
			}, Notes: []string{"No message is sent. Test addresses are .test email addresses and +1 555 555 0100-0199. A real Auth app needs test users on (auth config --test-users on --test-code CODE, outside production) and an admin key with users:write; the user is created if new. Each test session is a security event (test_user_signed_in)."},
				Examples: []string{"gregale auth test-session --local ci@shop.test --access-token", "gregale auth test-session shop-auth ci@shop.test --admin-key-stdin < key.txt", "gregale auth test-session --url https://shop-auth-staging.gregale.app ci@shop.test --admin-key-stdin"}},
			{Name: "create", Short: "Deploy a managed GoTrue Auth server bound to your database", Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "database", Value: "DATABASE", Req: true, Short: "ready managed database name or ID"},
				{Name: "site-url", Value: "URL", Req: true, Short: "application URL users return to after sign-in"},
				{Name: "redirect-urls", Value: "URLS", Short: "comma-separated additional allowed redirect URLs"},
				{Name: "scope", Value: "SCOPE", Short: "environment scope"},
				{Name: "autoconfirm", Short: "sign users in without email confirmation (development only)"},
				{Name: "disable-signup", Short: "allow only invited or administrator-created users"},
				{Name: "authz", Value: "FILE", Short: "JSON file declaring custom roles and policies (applied on deploy)"},
				{Name: "email-provider", Value: "PROVIDER", Short: "HTTPS email provider", ClosedSet: []string{"resend", "postmark"}},
				{Name: "email-from", Value: "SENDER", Short: "sender address, or a display name with the address in angle brackets"},
				{Name: "email-api-key-stdin", Short: "read the email provider API key from stdin (prompted on a terminal)"},
				{Name: "workflows", Short: "let authorized users start workflows (mints an events:publish key sealed in the app)"},
				{Name: "resume", Short: "resume configuration and deployment of an existing app"},
			}, Examples: []string{"gregale auth create shop-auth --database shop-db --site-url https://shop.example.com", "gregale auth create shop-auth --database shop-db --site-url https://shop.example.com --resume --authz authz.json"}},
			{Name: "status", Short: "Show the issuer, JWKS URL and readiness of an Auth app", Positionals: []string{"<name>"}},
			{Name: "config", Short: "Show the running Auth settings, or change them and restart the app", Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "scope", Value: "SCOPE", Short: "environment scope"},
				{Name: "site-url", Value: "URL", Short: "application URL users return to after sign-in"},
				{Name: "redirect-urls", Value: "URLS", Short: "comma-separated additional allowed redirect URLs; replaces the list (none clears it)"},
				{Name: "signup", Value: "on|off", Short: "whether anyone may sign up", ClosedSet: []string{"on", "off"}},
				{Name: "autoconfirm", Value: "on|off", Short: "sign users in without email confirmation (development only)", ClosedSet: []string{"on", "off"}},
				{Name: "password-min-length", Value: "N", Short: "minimum password length (8-72)"},
				{Name: "password-require", Value: "CLASSES", Short: "character classes every password needs: lower,upper,digit,symbol, or none"},
				{Name: "leaked-password-check", Value: "on|off", Short: "refuse passwords found in known breaches (Have I Been Pwned)", ClosedSet: []string{"on", "off"}},
				{Name: "mfa", Value: "on|off", Short: "let users enrol an authenticator app (TOTP); enrolled users keep verifying when off", ClosedSet: []string{"on", "off"}},
				{Name: "mfa-phone", Value: "on|off", Short: "let users enrol SMS codes as a second factor (needs an SMS provider)", ClosedSet: []string{"on", "off"}},
				{Name: "recovery-codes", Value: "on|off", Short: "let users create one-time recovery codes for their second factor", ClosedSet: []string{"on", "off"}},
				{Name: "email-provider", Value: "PROVIDER", Short: "HTTPS email provider, or none to remove it", ClosedSet: []string{"resend", "postmark", "none"}},
				{Name: "email-from", Value: "SENDER", Short: "sender address, or a display name with the address in angle brackets"},
				{Name: "email-api-key-stdin", Short: "read the email provider API key from stdin (prompted on a terminal)"},
				{Name: "authz", Value: "FILE", Short: "JSON file declaring custom roles and policies (applied on restart)"},
				{Name: "events", Value: "on|off", Short: "publish user lifecycle events (auth.user.*) to Gregale's event bus", ClosedSet: []string{"on", "off"}},
				{Name: "passkeys", Value: "on|off", Short: "let users sign in with a passkey", ClosedSet: []string{"on", "off"}},
				{Name: "passkey-rp-id", Value: "DOMAIN", Short: "parent domain shared by the Auth app and your site for passkeys (example.com), or none for the Auth app's host"},
				{Name: "brand-name", Value: "NAME", Short: "name shown on the hosted pages and in emails, or none for the site's host"},
				{Name: "brand-color", Value: "#RRGGBB", Short: "#rrggbb accent colour for the hosted pages, or none"},
				{Name: "brand-logo-url", Value: "URL", Short: "HTTPS URL of the logo on the hosted pages, or none"},
				{Name: "captcha", Value: "PROVIDER", Short: "CAPTCHA on sign-up and sign-in: turnstile, hcaptcha or off", ClosedSet: []string{"turnstile", "hcaptcha", "off"}},
				{Name: "captcha-site-key", Value: "KEY", Short: "the CAPTCHA provider's site key (public)"},
				{Name: "captcha-secret-stdin", Short: "read the CAPTCHA provider's secret key from stdin (prompted on a terminal)"},
				{Name: "activity-retention", Value: "DAYS", Short: "days to keep sign-in activity, or forever"},
				{Name: "sms", Value: "PROVIDER", Short: "phone sign-in by text message through your own SMS account, or off", ClosedSet: []string{"twilio", "twilio_verify", "messagebird", "textlocal", "vonage", "off"}},
				{Name: "sms-account", Value: "ID", Short: "Twilio account SID or Vonage API key"},
				{Name: "sms-sender", Value: "SENDER", Short: "Twilio messaging or Verify service SID (or phone number), MessageBird originator, Textlocal sender or Vonage from"},
				{Name: "sms-secret-stdin", Short: "read the Twilio auth token, MessageBird access key, Textlocal API key or Vonage API secret from stdin"},
				{Name: "sms-countries", Value: "CODES", Short: "country calling codes phone sign-in may text, comma-separated (1,44,49), or all"},
				{Name: "sso", Value: "on|off", Short: "organization single sign-on (SAML); manage identity providers with gregale auth sso", ClosedSet: []string{"on", "off"}},
				{Name: "org-sso", Value: "on|off", Short: "let organizations verify their email domains and connect their own identity provider (needs --sso on)", ClosedSet: []string{"on", "off"}},
				{Name: "oauth-server", Value: "on|off", Short: "the OAuth 2.1 authorization server, for third-party apps and MCP clients; manage clients with gregale auth oauth-clients", ClosedSet: []string{"on", "off"}},
				{Name: "oauth-registration", Value: "on|off", Short: "let OAuth clients register themselves (RFC 7591), as MCP clients do", ClosedSet: []string{"on", "off"}},
				{Name: "anonymous", Value: "on|off", Short: "let people start without an account (anonymous users); turn on CAPTCHA with it", ClosedSet: []string{"on", "off"}},
				{Name: "anonymous-retention", Value: "DAYS", Short: "days an anonymous user may stay idle before it is deleted, or forever"},
				{Name: "identity-linking", Value: "on|off", Short: "let signed-in users link and unlink sign-in methods", ClosedSet: []string{"on", "off"}},
				{Name: "self-deletion", Value: "on|off", Short: "let signed-in users delete their own accounts after a recent sign-in", ClosedSet: []string{"on", "off"}},
				{Name: "org-claims", Value: "on|off", Short: "put each session's active organization, role and permissions in its access tokens", ClosedSet: []string{"on", "off"}},
				{Name: "test-users", Value: "on|off", Short: "let test addresses (.test emails, +1 555 555 0100 to 0199) sign in with the test code; not in a production scope unless --test-app on", ClosedSet: []string{"on", "off"}},
				{Name: "test-code", Value: "CODE", Short: "the 6 to 10 digit code test addresses sign in with (needed with --test-users on)"},
				{Name: "test-app", Value: "on|off", Short: "mark the app as never serving real users, so test users may be on in its default scope", ClosedSet: []string{"on", "off"}},
				{Name: "signup-domains", Value: "DOMAINS|any", Short: "only addresses at these domains may sign up (acme.com,acme.io)"},
				{Name: "blocked-domains", Value: "DOMAINS|none", Short: "refuse sign-ups from these domains and their subdomains"},
				{Name: "block-disposable", Value: "on|off", Short: "refuse sign-ups with throwaway email addresses", ClosedSet: []string{"on", "off"}},
				{Name: "signup-access", Value: "open|invite|waitlist", Short: "who may sign up: anyone, invited or approved addresses, or those plus a waitlist", ClosedSet: []string{"open", "invite", "waitlist"}},
				{Name: "impersonation", Value: "on|off", Short: "let the admin key open time-limited sessions as users, for support", ClosedSet: []string{"on", "off"}},
				{Name: "web3", Value: "ethereum,solana|off", Short: "wallets people may sign in with (Sign-In With Ethereum / Solana)"},
				{Name: "session-max-age", Value: "DURATION|off", Short: "end sessions this long after sign-in, as 45m, 12h or 30d"},
				{Name: "session-idle", Value: "DURATION|off", Short: "end sessions not used for this long, as 45m, 12h or 30d"},
				{Name: "single-session", Value: "on|off", Short: "keep only each user's most recently used session", ClosedSet: []string{"on", "off"}},
				{Name: "org-domains", Value: "on|off", Short: "let organizations verify email domains and let people at them join (needs --autoconfirm off)", ClosedSet: []string{"on", "off"}},
				{Name: "service-accounts", Value: "on|off", Short: "let organizations make service accounts that get tokens with the client-credentials grant", ClosedSet: []string{"on", "off"}},
				{Name: "new-device-alerts", Value: "on|off", Short: "email people when their account signs in from a new network and device", ClosedSet: []string{"on", "off"}},
				{Name: "messages-per-recipient", Value: "N|default", Short: "sign-in codes, links and resets one address or number may be sent an hour"},
				{Name: "messages-per-network", Value: "N|off", Short: "sign-in messages one network may ask for an hour (off by default)"},
				{Name: "security-log-days", Value: "N|default", Short: "days to keep security events (30 by default)"},
				{Name: "scope", Value: "SCOPE", Short: "environment scope"},
			}, Examples: []string{"gregale auth config shop-auth", "gregale auth config shop-auth --events on", "gregale auth config shop-auth --password-min-length 12 --password-require lower,upper,digit --mfa on"}},
			{Name: "providers", Short: "Manage OAuth sign-in providers such as Google or GitHub", Subcommands: []cliSub{
				{Name: "list", Short: "List the enabled providers", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "scope", Value: "SCOPE", Short: "environment scope"}}},
				{Name: "enable", Short: "Enable a provider, replacing its credentials", Positionals: []string{"<name>", "<provider>"}, Flags: []cliFlag{
					{Name: "client-id", Value: "ID", Req: true, Short: "OAuth client ID from the provider"},
					{Name: "client-secret-stdin", Short: "read the OAuth client secret from stdin (prompted on a terminal)"},
					{Name: "url", Value: "URL", Short: "provider server URL (Keycloak, or a self-hosted GitLab, Azure tenant or WorkOS)"},
					{Name: "scope", Value: "SCOPE", Short: "environment scope"},
				}, Examples: []string{"gregale auth providers enable shop-auth google --client-id ID --client-secret-stdin"}},
				{Name: "disable", Short: "Disable a provider and remove its credentials", Positionals: []string{"<name>", "<provider>"}, Flags: []cliFlag{{Name: "scope", Value: "SCOPE", Short: "environment scope"}}},
			}},
			{Name: "keys", Short: "Rotate the ES256 keys that sign the Auth app's tokens", Subcommands: []cliSub{
				{Name: "list", Short: "List signing keys and their state", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "scope", Value: "SCOPE", Short: "environment scope"}}},
				{Name: "rotate", Short: "Add a key, wait until it is published, then make it sign", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "scope", Value: "SCOPE", Short: "environment scope"}}},
				{Name: "create", Short: "Add a standby key that verifies but does not sign yet", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "scope", Value: "SCOPE", Short: "environment scope"}}},
				{Name: "activate", Short: "Make a published key sign; the previous key keeps verifying", Positionals: []string{"<name>", "<id>"}, Flags: []cliFlag{{Name: "scope", Value: "SCOPE", Short: "environment scope"}}},
				{Name: "revoke", Short: "Remove a key that no longer signs; its tokens stop verifying", Positionals: []string{"<name>", "<id>"}, Flags: []cliFlag{{Name: "scope", Value: "SCOPE", Short: "environment scope"}}},
			}},
			{Name: "admin-key", Short: "Manage owner keys for user and organization administration and imports", Subcommands: []cliSub{
				{Name: "create", Short: "Create a key; it is shown once and only its hash is stored", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "scope", Value: "SCOPE", Short: "environment scope"},
					{Name: "scopes", Value: "SCOPES", Short: "what the key may do: all, or a comma-separated list of users:read, users:write, impersonate, sso, oauth-clients, service-accounts, emails"},
					{Name: "expires-in", Value: "DAYS", Short: "days until the key expires (default 365)"},
					{Name: "no-expiry", Short: "the key lasts until revoked"}}},
				{Name: "list", Short: "List admin keys with their scopes and expiry", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "scope", Value: "SCOPE", Short: "environment scope"}}},
				{Name: "revoke", Short: "Revoke an admin key", Positionals: []string{"<name>", "<id>"}, Flags: []cliFlag{{Name: "scope", Value: "SCOPE", Short: "environment scope"}}},
			}},
			{Name: "users", Short: "Find, sign out, ban and delete the application's users", Subcommands: []cliSub{
				{Name: "list", Short: "List users, newest first", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "search", Value: "TEXT", Short: "part of an email address or name"}, {Name: "page", Value: "N", Short: "page to show"}, {Name: "limit", Value: "N", Short: "entries per page (1-100)"}, {Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
				{Name: "get", Short: "Show a user with their organizations and active sessions", Positionals: []string{"<name>", "<user>"}, Flags: []cliFlag{{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
				{Name: "claims", Short: "Show, set or remove a user's custom claims", Notes: []string{"Tokens carry them as app_metadata."}, Positionals: []string{"<name>", "<user>"}, Flags: []cliFlag{
					{Name: "set", Value: "NAME=VALUE", Short: "set a claim (repeatable); JSON values such as 5, true or {\"a\":1} keep their type"},
					{Name: "unset", Value: "NAME", Short: "remove a claim (repeatable)"},
					{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"},
				}},
				{Name: "impersonate", Short: "Open a time-limited support session as the user", Notes: []string{"Requires --impersonation on."}, Positionals: []string{"<name>", "<user>"}, Flags: []cliFlag{
					{Name: "reason", Value: "TEXT", Req: true, Short: "why, such as a support ticket; recorded with the admin key that opened it"},
					{Name: "minutes", Value: "N", Short: "how long the session lasts, 5 to 60 (default 30)"},
					{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"},
				}},
				{Name: "sign-out", Short: "End every session of a user", Positionals: []string{"<name>", "<user>"}, Flags: []cliFlag{{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
				{Name: "release", Short: "Release every sign-in hold on a user", Notes: []string{"Clears holds from wrong passwords, wrong codes and spent message budgets.", "Recorded as a security event with the admin key."}, Positionals: []string{"<name>", "<user>"}, Flags: []cliFlag{{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
				{Name: "ban", Short: "Ban a user for a time and end their sessions", Positionals: []string{"<name>", "<user>"}, Flags: []cliFlag{
					{Name: "for", Value: "DURATION", Req: true, Short: "hours (24h), days (7d) or forever"},
					{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"},
				}},
				{Name: "unban", Short: "Lift a user's ban", Positionals: []string{"<name>", "<user>"}, Flags: []cliFlag{{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
				{Name: "delete", Short: "Delete a user with their sessions and sign-in methods", Positionals: []string{"<name>", "<user>"}, Flags: []cliFlag{
					{Name: "yes", Short: "delete without the typed confirmation (needed with --admin-key-stdin)"},
					{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"},
				}},
			}, Examples: []string{"gregale auth users list shop-auth --search example.com", "gregale auth users ban shop-auth ada@example.com --for 7d", "gregale auth users claims shop-auth ada@example.com --set plan=pro --set seats=5", "printf '%s' \"$ADMIN_KEY\" | gregale auth users delete shop-auth 0b5f2f0e-7a51-4d8f-8a3a-5c1b9d2e6f70 --yes --admin-key-stdin"}},
			{Name: "signups", Short: "Approve who may sign up while sign-up is by invitation or waitlist", Subcommands: []cliSub{
				{Name: "list", Short: "List waiting and approved addresses, newest first", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "status", Value: "pending|approved|all", Short: "which addresses to list"}, {Name: "search", Value: "TEXT", Short: "part of an address"}, {Name: "page", Value: "N", Short: "page to show"}, {Name: "limit", Value: "N", Short: "entries per page (1-100)"}, {Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
				{Name: "approve", Short: "Let addresses sign up, and email them that they may", Positionals: []string{"<name>", "<email>..."}, Flags: []cliFlag{{Name: "no-email", Short: "approve without emailing them"}, {Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
				{Name: "remove", Short: "Remove an address from the waitlist or the approved addresses", Positionals: []string{"<name>", "<email>"}, Flags: []cliFlag{{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
			}, Examples: []string{"gregale auth signups list shop-auth --status pending", "gregale auth signups approve shop-auth ada@example.com bob@example.com"}},
			{Name: "impersonations", Short: "List the sessions support staff opened as users, or end one", Subcommands: []cliSub{
				{Name: "list", Short: "List them newest first, with the key and reason", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "user", Value: "USER", Short: "only this user's (ID or email)"}, {Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
				{Name: "end", Short: "End one before its time", Positionals: []string{"<name>", "<id>"}, Flags: []cliFlag{{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
			}, Examples: []string{"gregale auth users impersonate shop-auth ada@example.com --reason 'Ticket 4821'", "gregale auth impersonations list shop-auth --user ada@example.com"}},
			{Name: "orgs", Short: "List the application's organizations, members and invitations", Subcommands: []cliSub{
				{Name: "list", Short: "List organizations, newest first", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "search", Value: "TEXT", Short: "part of a slug or name"}, {Name: "page", Value: "N", Short: "page to show"}, {Name: "limit", Value: "N", Short: "entries per page (1-100)"}, {Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
				{Name: "get", Short: "Show an organization's members, invitations and email domains", Notes: []string{"Shows whether each member has a second factor."}, Positionals: []string{"<name>", "<org>"}, Flags: []cliFlag{{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
				{Name: "audit", Short: "Show an organization's audit log", Notes: []string{"Covers membership, invitation, domain and SSO changes and members' sign-ins."}, Positionals: []string{"<name>", "<org>"}, Flags: []cliFlag{{Name: "cursor", Value: "NEXT", Short: "where the next page starts, from the previous page's More line"}, {Name: "limit", Value: "N", Short: "entries per page (1-100)"}, {Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
				{Name: "set", Short: "Require a second factor for an organization, or stop requiring it", Positionals: []string{"<name>", "<org>"}, Flags: []cliFlag{{Name: "require-mfa", Value: "on|off", Req: true, Short: "on: the organization's permissions hold only in sessions verified with a second factor"}, {Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
			}, Examples: []string{"gregale auth orgs get shop-auth acme", "gregale auth orgs set shop-auth acme --require-mfa on"}},
			{Name: "emails", Short: "Change the wording of the emails the Auth app sends", Subcommands: []cliSub{
				{Name: "list", Short: "List the email types and whether each uses your wording", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
				{Name: "show", Short: "Show an email's subject, body and placeholders", Positionals: []string{"<name>", "<type>"}, Flags: []cliFlag{{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
				{Name: "set", Short: "Change an email's subject, body or both", Positionals: []string{"<name>", "<type>"}, Flags: []cliFlag{{Name: "subject", Value: "TEXT", Short: "the subject line; placeholders such as {{app}} are filled in"}, {Name: "body", Value: "TEXT", Short: "the body text; separate paragraphs with a blank line"}, {Name: "body-file", Value: "FILE", Short: "read the body text from this file"}, {Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
				{Name: "reset", Short: "Return an email to the default wording", Positionals: []string{"<name>", "<type>"}, Flags: []cliFlag{{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
				{Name: "preview", Short: "Render an email with example values and send it to yourself", Notes: []string{"Can render a draft."}, Positionals: []string{"<name>", "<type>"}, Flags: []cliFlag{
					{Name: "subject", Value: "TEXT", Short: "the subject line; placeholders such as {{app}} are filled in"}, {Name: "body", Value: "TEXT", Short: "the body text; separate paragraphs with a blank line"}, {Name: "body-file", Value: "FILE", Short: "read the body text from this file"}, {Name: "send-to", Value: "EMAIL", Short: "also send the preview to this address through your email provider"}, {Name: "html", Value: "FILE", Short: "write the preview's HTML version to this file"}, {Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"},
				}},
			}, Examples: []string{"gregale auth emails set shop-auth signup --subject 'Welcome to {{app}}' --body-file signup.txt", "gregale auth emails preview shop-auth signup --send-to me@example.com"}},
			{Name: "import", Short: "Import users with their password hashes from a JSON file or an Auth0, Clerk or Cognito export", Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "file", Value: "FILE", Req: true, Short: "JSON array or JSON Lines file of users, or the --from provider's export"},
				{Name: "from", Value: "auth0|clerk|cognito", Short: "read a provider's export: auth0 (bulk export), clerk (dashboard CSV) or cognito (list-users JSON)"},
				{Name: "hashes", Value: "FILE", Short: "Auth0's password hash export, with --from auth0"},
				{Name: "map-out", Value: "FILE", Short: "write the old ID to new ID mapping CSV here (default FILE.gregale-ids.csv)"},
				{Name: "dry-run", Short: "validate the file without importing"},
				{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"},
			}, Examples: []string{"gregale auth import shop-auth --file users.jsonl --dry-run", "gregale auth import shop-auth --from clerk --file clerk-users.csv --dry-run", "printf '%s' \"$ADMIN_KEY\" | gregale auth import shop-auth --from auth0 --file users.ndjson --hashes hashes.ndjson --admin-key-stdin"}},
			{Name: "import-orgs", Short: "Import Auth0 or Clerk organizations with their members and roles", Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "from", Value: "auth0|clerk", Req: true, Short: "the export's provider"},
				{Name: "file", Value: "FILE", Req: true, Short: "organizations with their members (JSON array or JSON Lines)"},
				{Name: "owner-role", Value: "ROLE|none", Short: "the provider role whose members become owners (default admin for clerk)"},
				{Name: "map-out", Value: "FILE", Short: "write the old ID to new ID mapping CSV here (default FILE.gregale-ids.csv)"},
				{Name: "dry-run", Short: "convert and check the file without importing"},
				{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"},
			}, Examples: []string{"gregale auth import-orgs shop-auth --from clerk --file clerk-orgs.json --dry-run"}},
			{Name: "legacy", Short: "Check imported users' passwords with the provider they came from, until a cutoff", Subcommands: []cliSub{
				{Name: "show", Short: "Show the old provider passwords are checked with, and until when", Positionals: []string{"<name>"}},
				{Name: "set", Short: "Check imported users' passwords with Cognito or Auth0 until a date", Positionals: []string{"<name>"}, Flags: []cliFlag{
					{Name: "provider", Value: "cognito|auth0", Req: true, Short: "the provider users were imported from"},
					{Name: "client-id", Value: "ID", Req: true, Short: "the Cognito app client or Auth0 application ID"},
					{Name: "until", Value: "DATE", Req: true, Short: "stop asking the old provider at this date (YYYY-MM-DD) or RFC 3339 time"},
					{Name: "region", Value: "REGION", Short: "the Cognito user pool's AWS region"},
					{Name: "domain", Value: "DOMAIN", Short: "your Auth0 domain, such as example.us.auth0.com"},
					{Name: "connection", Value: "NAME", Short: "the Auth0 database connection (default Username-Password-Authentication)"},
					{Name: "client-secret-stdin", Short: "read the client secret from stdin (prompted on a terminal)"},
					{Name: "scope", Value: "SCOPE", Short: "environment scope"},
				}},
				{Name: "off", Short: "Stop checking passwords with the old provider", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "scope", Value: "SCOPE", Short: "environment scope"}}},
				{Name: "send-resets", Short: "Email a reset link to every imported user who still has no password, then stop checking with the old provider", Positionals: []string{"<name>"}, Flags: []cliFlag{
					{Name: "provider", Value: "auth0|clerk|cognito", Short: "only users imported from this provider"},
					{Name: "redirect-to", Value: "URL", Short: "where the reset link lands (one of the app's redirect URLs)"},
					{Name: "dry-run", Short: "count the users without emailing them"},
					{Name: "keep-legacy", Short: "keep checking passwords with the old provider afterwards"},
					{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"},
					{Name: "scope", Value: "SCOPE", Short: "environment scope of the legacy settings"},
				}},
			}, Examples: []string{"gregale auth legacy set shop-auth --provider cognito --region us-east-1 --client-id 1a2b3c --until 2027-03-01", "gregale auth legacy send-resets shop-auth --dry-run", "printf '%s' \"$AUTH0_SECRET\" | gregale auth legacy set shop-auth --provider auth0 --domain shop.us.auth0.com --client-id abc --client-secret-stdin --until 2027-03-01"}},
			{Name: "activity", Short: "List sign-ins, sign-ups and account changes, newest first", Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "user", Value: "ID", Short: "only this user's activity (user ID)"},
				{Name: "search", Value: "TEXT", Short: "an event such as login, or part of an email address"},
				{Name: "security", Short: "list security events: wrong passwords and codes, holds, passes, message limits, new-device alerts"},
				{Name: "kind", Value: "KIND", Short: "with --security, only this kind", ClosedSet: []string{"password_failed", "code_failed", "held", "captcha_pass", "trusted_pass", "message_limited", "new_device_alert", "released", "test_user_signed_in"}},
				{Name: "network", Value: "NET", Short: "with --security, only this network (203.0.113.0/24)"},
				{Name: "limit", Value: "N", Short: "entries to show (1-100)"},
				{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"},
			}, Examples: []string{"printf '%s' \"$ADMIN_KEY\" | gregale auth activity shop-auth --search login --admin-key-stdin", "printf '%s' \"$ADMIN_KEY\" | gregale auth activity shop-auth --security --kind held --admin-key-stdin"}},
			{Name: "sso", Short: "Register SAML identity providers for organization single sign-on", Subcommands: []cliSub{
				{Name: "list", Short: "List identity providers and the organizations their users join", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
				{Name: "add", Short: "Register an identity provider for email domains", Notes: []string{"Can join its users to an organization."}, Positionals: []string{"<name>"}, Flags: []cliFlag{
					{Name: "metadata-url", Value: "URL", Short: "the identity provider's HTTPS SAML metadata URL"},
					{Name: "metadata-file", Value: "FILE", Short: "a file holding the identity provider's SAML metadata XML"},
					{Name: "domains", Value: "DOMAINS", Req: true, Short: "comma-separated email domains whose users sign in through this provider"},
					{Name: "org", Value: "ORG", Short: "organization (ID or slug) its users join"},
					{Name: "role", Value: "ROLE", Short: "role its users join the organization with (not owner)"},
					{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"},
				}, Examples: []string{"printf '%s' \"$ADMIN_KEY\" | gregale auth sso add shop-auth --metadata-url https://acme.okta.com/app/abc/sso/saml/metadata --domains acme.com --org acme --admin-key-stdin"}},
				{Name: "update", Short: "Change a provider's metadata, domains or organization", Positionals: []string{"<name>", "<provider-id>"}, Flags: []cliFlag{
					{Name: "metadata-url", Value: "URL", Short: "the identity provider's HTTPS SAML metadata URL"},
					{Name: "metadata-file", Value: "FILE", Short: "a file holding the identity provider's SAML metadata XML"},
					{Name: "domains", Value: "DOMAINS", Short: "comma-separated email domains; replaces the list"},
					{Name: "org", Value: "ORG", Short: "organization (ID or slug) its users join, or none"},
					{Name: "role", Value: "ROLE", Short: "role its users join the organization with (not owner)"},
					{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"},
				}},
				{Name: "remove", Short: "Remove an identity provider; its users keep their memberships", Positionals: []string{"<name>", "<provider-id>"}, Flags: []cliFlag{{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
				{Name: "scim-token", Short: "Create or revoke an identity provider's SCIM token", Notes: []string{"The provider uses it to provision people."}, Positionals: []string{"<name>", "<provider-id>"}, Flags: []cliFlag{
					{Name: "revoke", Short: "revoke the token instead of creating one"},
					{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"},
				}},
			}},
			{Name: "oauth-clients", Short: "Register apps and MCP clients that use Auth as their OAuth server", Notes: []string{"The Auth app acts as an OAuth 2.1 server."}, Subcommands: []cliSub{
				{Name: "list", Short: "List OAuth clients, owner-registered and self-registered", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
				{Name: "add", Short: "Register a client; a confidential client's secret is shown once", Positionals: []string{"<name>"}, Flags: []cliFlag{
					{Name: "name", Value: "NAME", Short: "the client's name, shown on the consent page"},
					{Name: "redirect-uri", Value: "URI", Req: true, Short: "an exact redirect URI (HTTPS, loopback HTTP or an app scheme); repeat for more"},
					{Name: "type", Value: "TYPE", Short: "public (PKCE, no secret) or confidential (keeps a secret)", ClosedSet: []string{"public", "confidential"}},
					{Name: "client-uri", Value: "URL", Short: "the client's HTTPS home page"},
					{Name: "logo-uri", Value: "URL", Short: "the client's HTTPS logo URL"},
					{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"},
				}, Examples: []string{"printf '%s' \"$ADMIN_KEY\" | gregale auth oauth-clients add shop-auth --name shop-cli --redirect-uri http://127.0.0.1:8976/callback --admin-key-stdin"}},
				{Name: "update", Short: "Change a client's name, redirect URIs or links", Positionals: []string{"<name>", "<client-id>"}, Flags: []cliFlag{
					{Name: "name", Value: "NAME", Short: "the client's name, shown on the consent page"},
					{Name: "redirect-uri", Value: "URI", Short: "an exact redirect URI; repeat for more; replaces the list"},
					{Name: "client-uri", Value: "URL", Short: "the client's HTTPS home page"},
					{Name: "logo-uri", Value: "URL", Short: "the client's HTTPS logo URL"},
					{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"},
				}},
				{Name: "remove", Short: "Remove a client; it can no longer get tokens", Positionals: []string{"<name>", "<client-id>"}, Flags: []cliFlag{{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
				{Name: "rotate-secret", Short: "Replace a confidential client's secret; the new one is shown once", Positionals: []string{"<name>", "<client-id>"}, Flags: []cliFlag{{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
			}},
			{Name: "service-accounts", Short: "Manage organizations' service accounts", Notes: []string{"They get tokens with the client-credentials grant."}, Subcommands: []cliSub{
				{Name: "list", Short: "List service accounts with their live secrets' last characters", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "org", Value: "ORG", Short: "only this organization's (ID or slug)"}, {Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
				{Name: "add", Short: "Add a service account to an organization; its secret is shown once", Positionals: []string{"<name>"}, Flags: []cliFlag{
					{Name: "org", Value: "ORG", Req: true, Short: "the organization (ID or slug)"},
					{Name: "name", Value: "NAME", Req: true, Short: "the service account's name, shown in lists and the audit log"},
					{Name: "role", Value: "ROLE", Req: true, Short: "one of the organization's roles, as for a member"},
					{Name: "expires-in", Value: "DAYS", Short: "days until the secret expires; without it the secret lasts until revoked"},
					{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"},
				}},
				{Name: "update", Short: "Rename, re-role, disable or enable a service account", Positionals: []string{"<name>", "<id>"}, Flags: []cliFlag{
					{Name: "name", Value: "NAME", Short: "the new name"}, {Name: "role", Value: "ROLE", Short: "the new role"},
					{Name: "disable", Short: "stop the account; its tokens fail every check at once"}, {Name: "enable", Short: "start a disabled account again"}, {Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"},
				}},
				{Name: "remove", Short: "Remove a service account with its secrets", Positionals: []string{"<name>", "<id>"}, Flags: []cliFlag{{Name: "yes", Short: "remove without the typed confirmation"}, {Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
				{Name: "add-secret", Short: "Add a second secret, to switch without downtime; it is shown once", Positionals: []string{"<name>", "<id>"}, Flags: []cliFlag{{Name: "expires-in", Value: "DAYS", Short: "days until the secret expires"}, {Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
				{Name: "revoke-secret", Short: "Revoke a secret; tokens it got stop working at once", Positionals: []string{"<name>", "<id>", "<secret-id>"}, Flags: []cliFlag{{Name: "admin-key-stdin", Short: "read the admin key from stdin (prompted on a terminal)"}}},
			}, Examples: []string{"printf '%s' \"$ADMIN_KEY\" | gregale auth service-accounts add shop-auth --org acme --name 'CI deploys' --role deployer --admin-key-stdin", "gregale auth service-accounts list shop-auth --org acme"}},
		},
	},
	{
		Name: "pipeline", DocSlug: "data-pipelines", Short: "Sync PostgreSQL sources into read-only mirrors",
		Subcommands: []cliSub{
			{Name: "connection", Short: "Register and manage encrypted source connections", Subcommands: []cliSub{
				{Name: "guide", Short: "Read source-provider setup guidance offline", Positionals: []string{"neon"}},
				{Name: "add", Short: "Register a PostgreSQL source", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "url-file", Value: "FILE", Req: true, Short: "private file containing a verified-TLS source URL"}}},
				{Name: "list", Short: "List sources without credentials"},
				{Name: "check", Short: "Check source compatibility and discover public tables", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "search", Value: "TEXT", Short: "discover table names containing this text; mutually exclusive with --tables"}, {Name: "tables", Value: "TABLES", Short: "check exact comma-separated table names beyond the default discovery page"}, {Name: "database", Value: "ID", Short: "also check an existing empty managed mirror"}, {Name: "wait", Short: "wait for a fresh result (default true; use --wait=false to queue only)"}, {Name: "timeout", Value: "DURATION", Short: "maximum wait (default 2m; maximum 1h)"}}},
				{Name: "tables", Short: "Read the latest checked source schema and compatibility issues", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "search", Value: "TEXT", Short: "discover table names containing this text; mutually exclusive with --tables"}, {Name: "tables", Value: "TABLES", Short: "check exact comma-separated table names beyond the default discovery page"}, {Name: "wait", Short: "wait for a fresh result (default true)"}, {Name: "timeout", Value: "DURATION", Short: "maximum wait (default 2m; maximum 1h)"}}},
				{Name: "rotate", Short: "Rotate a source credential without changing its database identity", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "url-file", Value: "FILE", Req: true, Short: "private file containing the new source URL"}}},
				{Name: "delete", Short: "Delete an unused source credential", Positionals: []string{"<id>"}},
			}},
			{Name: "create", Short: "Create a managed mirror and begin initial copying", Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "durable", Short: "save setup as a resumable server job; requires --connection"}, {Name: "plan", Short: "preview resources and billing without allocation"}, {Name: "freshness-target", Value: "DURATION", Short: "checkpoint confirmation target; 0 or 15s to 24h"},
				{Name: "operations-file", Value: "FILE", Short: "scheduled work JSON; requires --connection and an existing --database; excludes --durable and --plan"},
				{Name: "connection", Value: "ID", Short: "registered source connection (or use --url-file)"}, {Name: "url-file", Value: "FILE", Short: "register a source from a private URL file"}, {Name: "database", Value: "DATABASE", Short: "existing empty managed database; otherwise create NAME-mirror"}, {Name: "region", Value: "REGION", Short: "placement of an automatically created mirror"}, {Name: "tables", Value: "TABLES", Req: true, Short: "comma-separated public table names"}, {Name: "read-subjects", Value: "SUBJECTS", Short: "identities with whole-table access; omit for tenant access"}, {Name: "serving-file", Value: "FILE", Short: "version 1 column selection and tenant membership JSON contract"}, {Name: "wait", Short: "wait for initial copying and catch-up"}, {Name: "timeout", Value: "DURATION", Short: "maximum wait (default 10m; maximum 1h)"}, {Name: "api", Value: "NAME", Short: "deploy a read-only Data API after initial sync", Unreleased: true}, {Name: "auth", Value: "AUTH_APP", Short: "Auth app used by --api", Unreleased: true},
			}},
			{Name: "setup", Short: "Plan and resume server-owned provisioning", Subcommands: []cliSub{
				{Name: "plan", Short: "Preview resources and billing without creating a mirror or app", Positionals: []string{"<name>"}, Flags: pipelineSetupCLIFlags()},
				{Name: "create", Short: "Save immutable setup and recovery IDs", Positionals: []string{"<name>"}, Flags: pipelineSetupCLIFlags()},
				{Name: "list", Short: "List saved setup", Flags: []cliFlag{{Name: "timeout", Value: "DURATION", Short: "maximum wait up to 1h"}, {Name: "revision", Value: "REVISION", Short: "expected revision; defaults to current"}, {Name: "yes", Short: "confirm cancellation; resources are retained"}}},
				{Name: "status", Short: "Status saved setup", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "timeout", Value: "DURATION", Short: "maximum wait up to 1h"}, {Name: "revision", Value: "REVISION", Short: "expected revision; defaults to current"}, {Name: "yes", Short: "confirm cancellation; resources are retained"}}},
				{Name: "wait", Short: "Wait saved setup", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "timeout", Value: "DURATION", Short: "maximum wait up to 1h"}, {Name: "revision", Value: "REVISION", Short: "expected revision; defaults to current"}, {Name: "yes", Short: "confirm cancellation; resources are retained"}}},
				{Name: "retry", Short: "Retry saved setup", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "timeout", Value: "DURATION", Short: "maximum wait up to 1h"}, {Name: "revision", Value: "REVISION", Short: "expected revision; defaults to current"}, {Name: "yes", Short: "confirm cancellation; resources are retained"}}},
				{Name: "cancel", Short: "Cancel saved setup", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "timeout", Value: "DURATION", Short: "maximum wait up to 1h"}, {Name: "revision", Value: "REVISION", Short: "expected revision; defaults to current"}, {Name: "yes", Short: "confirm cancellation; resources are retained"}}},
			}},
			{Name: "operations", Short: "Configure scheduled work or request a bounded run", Positionals: []string{"<id>"}, Notes: []string{"Choose exactly one of --file, --run-snapshot or --run-quality. A file replaces the complete operations configuration; manual runs respect the work window."}, Flags: []cliFlag{
				{Name: "file", Value: "FILE", Short: "complete operations configuration JSON"},
				{Name: "revision", Value: "REVISION", Req: true, Short: "expected pipeline revision"},
				{Name: "run-snapshot", Short: "request a snapshot during the next allowed work window"},
				{Name: "run-quality", Short: "request quality checks during the next allowed work window"},
			}},
			{Name: "evolve", Short: "Review and approve projection, Auth and relationship changes", Positionals: []string{"<id>"}, Notes: []string{"Choose exactly one of --file, --approve, --discard, --retry or --approve-schema. Preview files contain only the proposed changes; --revision supplies the expected revision."}, Flags: []cliFlag{
				{Name: "file", Value: "FILE", Short: "JSON preview request for projection, Auth organizations or relationships"},
				{Name: "approve", Value: "CHANGE_ID", Short: "approve the exact saved change"},
				{Name: "discard", Value: "CHANGE_ID", Short: "discard the saved preview"},
				{Name: "retry", Value: "CHANGE_ID", Short: "retry the failed API refresh for an approved change"},
				{Name: "approve-schema", Value: "CHANGE_ID", Short: "approve the worker's exact source schema review"},
				{Name: "retry-schema", Short: "retry an approved schema workflow; requires --approve-schema"},
				{Name: "revision", Value: "REVISION", Req: true, Short: "expected pipeline revision"},
			}},
			{Name: "freshness", Short: "Inspect or configure checkpoint confirmation", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "target", Value: "DURATION", Short: "0 disables; otherwise 15s to 24h; omit to inspect"}, {Name: "revision", Value: "REVISION", Short: "expected revision; defaults to current"}}},
			{Name: "indexes", Short: "Preview and approve bounded mirror indexes", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "table", Value: "TABLE", Short: "preview a selected table"}, {Name: "filters", Value: "COLUMNS", Short: "equality filter column names without values"}, {Name: "order-by", Value: "COLUMNS", Short: "ordered columns; prefix descending columns with -"}, {Name: "max-index-bytes", Value: "BYTES", Short: "index budget, maximum 32 MiB"}, {Name: "approve", Value: "ADVICE_ID", Short: "approve the exact frozen preview"}, {Name: "discard", Short: "discard unapproved advice"}, {Name: "revision", Value: "REVISION", Short: "expected revision; defaults to current"}, {Name: "wait", Short: "wait for advice or build acknowledgement"}, {Name: "timeout", Value: "DURATION", Short: "maximum wait up to 1h"}}},
			{Name: "access", Short: "Preview and approve tenant membership changes", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "members-file", Value: "FILE", Short: "preview the complete subject/tenant JSON array; [] revokes all access"}, {Name: "approve", Value: "CHANGE_ID", Short: "approve the exact saved preview"}, {Name: "discard", Short: "discard an unapproved preview"}, {Name: "revision", Value: "REVISION", Short: "expected revision; defaults to current"}, {Name: "wait", Short: "wait for approval acknowledgement"}, {Name: "timeout", Value: "DURATION", Short: "maximum wait (default 5m; maximum 1h)"}}},
			{Name: "list", Short: "List pipeline intent and observations"},
			{Name: "status", Short: "Read pipeline intent and observed progress", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "wait", Short: "wait for the requested observation"}, {Name: "timeout", Value: "DURATION", Short: "maximum wait (default 10m; maximum 1h)"}}},
			{Name: "wait", Short: "Wait for the pipeline to become live", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "wait", Short: "wait for the requested observation"}, {Name: "timeout", Value: "DURATION", Short: "maximum wait (default 10m; maximum 1h)"}}},
			{Name: "pause", Short: "Request a pause", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "wait", Short: "wait for the requested observation"}, {Name: "timeout", Value: "DURATION", Short: "maximum wait (default 10m; maximum 1h)"}}},
			{Name: "resume", Short: "Resume replication", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "wait", Short: "wait for the requested observation"}, {Name: "timeout", Value: "DURATION", Short: "maximum wait (default 10m; maximum 1h)"}}},
			{Name: "resync", Short: "Replace the owned mirror with a fresh copy", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "yes", Short: "confirm replacing imported tables and interrupting reads"}, {Name: "wait", Short: "wait for the requested observation"}, {Name: "timeout", Value: "DURATION", Short: "maximum wait (default 10m; maximum 1h)"}}},
			{Name: "verify", Short: "Request a bounded consistency check", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "wait", Short: "wait for the requested observation"}, {Name: "timeout", Value: "DURATION", Short: "maximum wait (default 10m; maximum 1h)"}}},
			{Name: "delete", Short: "Clean up replication while retaining mirror data", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "wait", Short: "wait for the requested observation"}, {Name: "timeout", Value: "DURATION", Short: "maximum wait (default 10m; maximum 1h)"}}},
		},
	},
	{
		Name: "data-api", DocSlug: "data-api", Short: "Generate an API from a PostgreSQL schema and export its types",
		Subcommands: []cliSub{
			{Name: "integrate", Short: "Add typed Data API access to a TypeScript app", Notes: []string{"Default mode sets up local development and two-user authorization checks. Hosted mode uses a verified connection and a customer-supplied read assertion."}, Flags: []cliFlag{
				{Name: "hosted", Value: "NAME", Short: "use a verified hosted connection instead of local development"},
				{Name: "receipt", Value: "FILE", Short: "hosted connection receipt"},
				{Name: "relation", Value: "NAME", Short: "hosted public relation to read"},
				{Name: "order-by", Value: "COLUMN", Short: "optional hosted relation ordering column"},
				{Name: "assertion", Value: "FILE", Short: "JSON array of expected hosted rows"},
				{Name: "token-env", Value: "ENV", Short: "application JWT environment variable for hosted verification"},
				{Name: "directory", Value: "DIR", Short: "existing project directory (default .)"},
				{Name: "client-directory", Value: "DIR", Short: "npm client directory relative to the project (default .)"},
				{Name: "bundle", Value: "MANIFEST", Short: "approved local data-api-bundle.json, instead of npm (offline or regulated installs)"},
				{Name: "sdk-version", Value: "VERSION", Short: "exact public @gregale/data version (default: the version this CLI was built with)"},
				{Name: "numeric-mode", Value: "MODE", Short: "number or exact locally; hosted mode uses the connection mode"},
				{Name: "resume", Short: "continue an existing integration without rewriting setup"},
				{Name: "dry-run", Short: "preview files and installation without writing or starting services"},
			}, Examples: []string{"gregale data-api integrate --dry-run", "gregale data-api integrate", "gregale data-api integrate --bundle /path/to/data-api-bundle.json"}},
			{Name: "onboard", Short: "Create and verify a local typed application with two-user isolation", Flags: []cliFlag{
				{Name: "template", Value: "NAME", Short: "data-api-starter or data-api-teams", ClosedSet: []string{"data-api-starter", "data-api-teams"}},
				{Name: "path", Value: "DIR", Short: "new starter project directory", Req: true},
				{Name: "bundle", Value: "MANIFEST", Short: "approved local data-api-bundle.json, instead of npm (offline or regulated installs)"},
				{Name: "sdk-version", Value: "VERSION", Short: "exact public @gregale/data version (default: the version this CLI was built with)"},
				{Name: "start", Short: "start the verified API and browser example"},
			}, Examples: []string{"gregale data-api onboard --path notes", "gregale data-api onboard --path notes --bundle /path/to/data-api-bundle.json"}},
			{Name: "dev", Short: "Run a disposable local Data API with test identities", Flags: []cliFlag{
				{Name: "config", Value: "FILE", Short: "project-relative development config (default: data-api.dev.json)"},
				{Name: "directory", Value: "DIR", Short: "project directory (default .)"},
				{Name: "output", Value: "FILE", Short: "types output relative to the project"},
				{Name: "port", Value: "PORT", Short: "loopback gateway port (default 8080; 0 selects a free port)"},
				{Name: "check", Short: "run configured client checks"},
				{Name: "check-types", Short: "compare committed types without rewriting them (requires --once)"},
				{Name: "browser", Short: "serve the starter browser with local test identities"},
				{Name: "behavior-baseline", Value: "FILE", Short: "owner-only policy and RPC behavior baseline (requires --once)"},
				{Name: "behavior-output", Value: "FILE", Short: "save behavior digests after authorization checks (requires --once)"},
				{Name: "behavior-replays", Value: "FILE", Short: "required authorization scenarios for changed behavior objects"},
				{Name: "validators", Short: "generate runtime table and RPC argument validators alongside types"},
				{Name: "numeric-mode", Value: "MODE", Short: "TypeScript numbers: number, lossless decimal strings, or exact tagged numbers", ClosedSet: []string{"number", "lossless", "exact"}},
				{Name: "once", Short: "verify and exit, removing disposable containers"},
				{Name: "watch", Short: "watch migrations and refresh API/types (default true; use --watch=false to disable)"},
				{Name: "baseline", Value: "FILE", Short: "read-only saved contract (default: last successful local contract)"},
				{Name: "check-breaking", Short: "reject breaking changes; requires an existing baseline"},
				{Name: "approval", Value: "FILE", Short: "reviewed compatibility approvals; requires --baseline and --check-breaking"},
				{Name: "accepted-contracts", Value: "FILE", Short: "project-relative reviewed runtime contract policy"},
				{Name: "replay", Value: "FILE", Short: "replay saved requests relative to the project (requires --once)"},
				{Name: "scenario", Value: "NAME", Short: "select one named scenario (requires --replay)"},
			}, Examples: []string{"gregale data-api serve --check", "gregale data-api serve --port 0 --check --once"}},
			{Name: "create", Short: "Deploy a managed PostgREST Data API", Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "database", Value: "DATABASE", Req: true, Short: "ready managed database name or ID"},
				{Name: "schema", Value: "SCHEMA", Short: "exposed schema (api, or public with --read-only)"},
				{Name: "read-only", Short: "use a SELECT-only public-schema binding and reject mutations"},
				{Name: "scope", Value: "SCOPE", Short: "environment scope"},
				{Name: "auth", Value: "AUTH_APP", Short: "Auth app whose tokens to verify (default: the database's or account's only Auth app)", Unreleased: true},
				{Name: "issuer", Value: "HTTPS_URL", Short: "application JWT issuer"},
				{Name: "jwks-url", Value: "HTTPS_URL", Short: "application JWKS URL"},
				{Name: "audience", Value: "AUDIENCE", Short: "application JWT audience"},
				{Name: "origins", Value: "ORIGINS", Short: "comma-separated browser origins"},
				{Name: "resume", Short: "resume configuration and deployment of an existing app"},
				{Name: "public-read", Value: "SCHEMA.RELATION[,...]", Short: "relations readable without a token (RLS tables or security-invoker views)"},
				{Name: "public-rpc", Value: "SCHEMA.FUNCTION[,...]", Short: "approved STABLE or IMMUTABLE functions callable without a token by GET"},
				{Name: "aggregates", Short: "enable aggregate queries; requires installed SQL deadline functions"},
				{Name: "migrations", Value: "DIR", Short: "migration directory run as the app's release task (default ./migrations when present)"},
				{Name: "separate-migrations", Bool: true, Short: "apply migrations from a separate app (needed for coordinated refresh)"},
				{Name: "release-command", Value: "COMMAND", Short: "release command (default node migrations/release.mjs)"},
			}, Notes: []string{"One app serves the API and runs migrations as its release task; --separate-migrations and --read-only keep the schema owned elsewhere."}, Examples: []string{"gregale data-api create shop-data --database shop-db --issuer https://id.example.com/ --jwks-url https://id.example.com/jwks.json --audience shop"}},
			{Name: "policy", Short: "Write starter row-level security policies as a migration", Subcommands: []cliSub{
				{Name: "add", Short: "Write the next numbered migration enabling RLS on a table", Positionals: []string{"<schema.table>"}, Notes: []string{"Writes migrations/sql/NNNN_rls_<table>.sql; nothing is applied until you deploy.", "--owner-column and --tenant-column combine; --public-read is a separate read-only policy.", "Tokens carry org_id and org_role once the Auth app turns on org claims."}, Flags: []cliFlag{
					{Name: "owner-column", Value: "COLUMN", Short: "column holding the owning user's JWT sub"},
					{Name: "tenant-column", Value: "COLUMN", Short: "column holding the tenant"},
					{Name: "tenant-claim", Value: "CLAIM", Short: "JWT claim compared with --tenant-column (default org_id, a Gregale Auth app's organization)"},
					{Name: "write-roles", Value: "ROLES", Short: "org_role values that may insert, update and delete (e.g. owner,admin); other members only read"},
					{Name: "public-read", Short: "allow reading every row (pair with data-api configure --public-read)"},
					{Name: "migrations", Value: "DIR", Short: "migration directory (default migrations)"},
					{Name: "print", Short: "print the migration instead of writing it"},
				}, Examples: []string{"gregale data-api policy add api.notes --owner-column subject", "gregale data-api policy add api.orders --tenant-column org_id --write-roles owner,admin", "gregale data-api policy add api.countries --public-read --print"}},
			}},
			{Name: "search", Short: "Add vector similarity search to a table as a migration", Subcommands: []cliSub{
				{Name: "add", Short: "Write a migration adding a pgvector column, index and match RPC", Positionals: []string{"<schema.table>"}, Notes: []string{"Writes migrations/sql/NNNN_search_<table>.sql with an HNSW index and match_<table>(query_embedding, match_count).", "The RPC runs as the caller, so row-level security filters matches. Enable pgvector first: gregale postgres extensions enable DATABASE vector on native PostgreSQL, otherwise CREATE EXTENSION IF NOT EXISTS vector in an earlier migration.", "With --embed-with the Data API embeds --source columns through the app's AI integration (gregale add ai --app NAME), existing rows in the background, and the RPC also takes query text."}, Flags: []cliFlag{
					{Name: "dimensions", Value: "N", Short: "embedding length of your model, at most 2000 (known for text-embedding-3-small)"},
					{Name: "embed-with", Value: "MODEL", Short: "embedding model the Data API calls through the AI gateway"},
					{Name: "text", Value: "COLUMNS", Short: "full-text search over these columns, most important first (search_<table>)"},
					{Name: "language", Value: "CONFIG", Short: "text search configuration for --text (default english; simple, german, ...)"},
					{Name: "text-column", Value: "NAME", Short: "generated tsvector column for --text (default search_text)"},
					{Name: "hybrid", Bool: true, Short: "with --text and --embed-with, also write hybrid_search_<table> merging keyword and vector rankings"},
					{Name: "drain-every", Value: "DURATION", Short: "also wake the parked Data API (--app) this often to embed queued rows"},
					{Name: "app", Value: "NAME", Short: "the Data API app, for --drain-every"},
					{Name: "source", Value: "COLUMNS", Short: "comma-separated text columns to embed (with --embed-with)"},
					{Name: "embedding", Value: "COLUMN", Short: "vector column, added when missing (default embedding)"},
					{Name: "distance", Value: "cosine|l2|inner", Short: "distance the index and RPC use (default cosine)", ClosedSet: []string{"cosine", "l2", "inner"}},
					{Name: "function", Value: "NAME", Short: "RPC name (default match_<table>)"},
					{Name: "migrations", Value: "DIR", Short: "migration directory (default migrations)"},
					{Name: "print", Short: "print the migration instead of writing it"},
				}, Examples: []string{"gregale data-api search add api.docs --text title,body", "gregale data-api search add api.docs --embed-with text-embedding-3-small --source title,body --text title,body --hybrid", "gregale data-api search add api.docs --embed-with text-embedding-3-small --source title,body", "gregale data-api search add api.docs --dimensions 1536", "gregale data-api search add api.products --dimensions 768 --embedding image_vector --distance l2 --print"}},
				{Name: "drain", Short: "Wake a parked Data API on a schedule to embed queued rows", Positionals: []string{"<name>"}, Notes: []string{"Shares the change hooks drain cron: one platform cron per app. Each wake is billed run time and counts against the plan's cron limit (none on Free)."}, Flags: []cliFlag{
					{Name: "every", Value: "DURATION", Short: "1m-30m dividing an hour, 1h-12h dividing a day, 24h, or off"},
				}, Examples: []string{"gregale data-api search drain shop-data --every 10m", "gregale data-api search drain shop-data --every off"}},
				{Name: "test", Short: "Show keyword, vector and hybrid results for a query side by side", Positionals: []string{"<name>", "<schema.table>", "<query>"},
					Notes: []string{"Calls search_<table>, match_<table> and hybrid_search_<table> through the MCP data tools, as their subject, so turn them on first (data-api configure NAME --mcp on --mcp-read-only).",
						"Vector and hybrid queries are embedded like any search, so they count as AI usage."}, Flags: []cliFlag{
						{Name: "limit", Value: "N", Short: "results per ranking, 1 to 20 (default 5)"},
						{Name: "show", Value: "COL[,...]", Short: "columns to print per result (default id and the first text column)"},
					}, Examples: []string{"gregale data-api search test shop-data api.docs \"refund policy\"", "gregale data-api search test shop-data api.docs \"how long do refunds take\" --show id,title --limit 10"}},
				{Name: "costs", Short: "Show embedding calls, tokens and cost per table", Positionals: []string{"<name>"},
					Notes: []string{"Reads the app's AI integrations' usage by the data_api_table tag the runtime adds to every embedding call, indexing and search queries alike."}, Flags: []cliFlag{
						{Name: "days", Value: "N", Short: "UTC days to sum, ending today, 1 to 31 (default 7)"},
					}, Examples: []string{"gregale data-api search costs shop-data", "gregale data-api search costs shop-data --days 30"}},
				{Name: "status", Short: "Show embedding progress the Data API last reported, without waking it", Positionals: []string{"<name>"}, Notes: []string{"Per embedded table: rows waiting, rows failed and the last failure code. Reported with usage reporting, at most once a minute."}, Examples: []string{"gregale data-api search status shop-data"}},
			}},
			{Name: "insights", Short: "Rank query shapes by database time and advise missing indexes", Positionals: []string{"<name>"}, Notes: []string{
				"Reads the request log's query shapes (columns and operators, never values; on for new Data APIs, `configure --query-shapes on` for older ones) and the live indexes through the API's MCP data tools.",
				"--write-migration writes CREATE INDEX IF NOT EXISTS to migrations/sql; building it blocks writes to the table (not reads) until it finishes.",
				"--alert-over logs requests at or over the threshold and alerts when --alert-count of them land in --alert-window.",
			}, Flags: []cliFlag{
				{Name: "since", Value: "DURATION|RFC3339", Short: "lookback (default 24h)"},
				{Name: "sort", Value: "time|p95|requests", Short: "rank by total database time (default), p95 or requests", ClosedSet: []string{"time", "p95", "requests"}},
				{Name: "limit", Value: "N", Short: "shapes to show, 1 to 100 (default 10)"},
				{Name: "min-ms", Value: "MS", Short: "p95 below which a shape gets no index advice (default 20)"},
				{Name: "compare-deploy", Short: "compare each shape with the deployment before the live one"},
				{Name: "write-migration", Value: "SHAPE", Short: "write the advised index for the shape with this id prefix"},
				{Name: "migrations", Value: "DIR", Short: "migration directory whose sql/ receives the file (default migrations)"},
				{Name: "alert-over", Value: "DURATION", Short: "alert on requests at least this slow, such as 500ms"},
				{Name: "alert-channel", Value: "ID[,...]", Short: "notification channels the alert notifies (id or name)"},
				{Name: "alert-count", Value: "N", Short: "slow requests in the window that fire the alert (default 5)"},
				{Name: "alert-window", Value: "WINDOW", Short: "5m, 15m, 1h, 6h or 24h (default 15m)", ClosedSet: []string{"5m", "15m", "1h", "6h", "24h"}},
				{Name: "alert-off", Short: "remove the slow-query alert"},
				{Name: "no-restart", Short: "store the slow-query setting without a fresh restart"},
			}, Examples: []string{"gregale data-api insights shop-data", "gregale data-api insights shop-data --compare-deploy", "gregale data-api insights shop-data --write-migration 3f2a9c1b04de", "gregale data-api insights shop-data --alert-over 500ms --alert-channel ops"}},
			{Name: "history", Short: "Row history: who changed which columns of a row, and when", Subcommands: []cliSub{
				{Name: "add", Short: "Write a migration recording every change to a table", Positionals: []string{"<schema.table>"}, Notes: []string{
					"Writes migrations/sql/NNNN_history_<table>.sql: a trigger records inserts, updates (changed columns only) and deletes with who made them (user sub, server key, job, or SQL session) and the request id.",
					"Read a row's history with <schema>.history_<table>(row_key => '{\"id\": 1}'): callers see the history of rows they can read now; a deleted row's history only server keys and jobs see.",
					"Vectors and tsvectors are never recorded. The table needs a primary key."}, Flags: []cliFlag{
					{Name: "exclude", Value: "COLUMNS", Short: "comma-separated columns never recorded, such as password_hash"},
					{Name: "keep", Value: "DURATION", Short: "delete entries older than this, 1d to 3650d (default: keep forever)"},
					{Name: "migrations", Value: "DIR", Short: "migration directory whose sql/ receives the file (default ./migrations)"},
					{Name: "print", Short: "print the migration instead of writing it"},
				}, Examples: []string{"gregale data-api history add api.orders", "gregale data-api history add api.users --exclude password_hash --keep 365d"}},
				{Name: "show", Short: "Print a row's history as a timeline of changes", Positionals: []string{"<name>", "<schema.table>", "<col=value>..."}, Notes: []string{
					"Reads through the MCP data tools as their subject, so turn them on first (data-api configure NAME --mcp on --mcp-read-only)."}, Flags: []cliFlag{
					{Name: "limit", Value: "N", Short: "entries to show, newest first, 1 to 200 (default 20)"},
				}, Examples: []string{"gregale data-api history show shop-data api.orders id=42"}},
				{Name: "restore", Short: "Undo a change, a request or a job run from row history", Positionals: []string{"<name>", "[entry]"}, Notes: []string{
					"ENTRY is a #number from history show: an update gets its old values back, a delete re-inserts the row, an insert deletes it. --as-of puts the whole row back as it was right after the entry.",
					"--request ID or --job JOB undoes every change of one request, or of the job's latest run, newest first, in one transaction.",
					"Without --yes it is a dry run that shows the change. A later change to the same columns refuses the restore unless --force.",
					"Runs through the MCP data tools as their subject with writes on (data-api configure NAME --mcp on): row-level security decides what it may write. Excluded columns stay empty on a re-inserted row."}, Flags: []cliFlag{
					{Name: "request", Value: "ID", Short: "undo every change this request id made"},
					{Name: "job", Value: "JOB", Short: "undo every change of this scheduled job's latest run"},
					{Name: "as-of", Short: "put the whole row back as it was right after the entry"},
					{Name: "force", Short: "restore even when a later change touched the same columns"},
					{Name: "schema", Value: "SCHEMA", Short: "schema holding history_restore (default api)"},
					{Name: "yes", Short: "apply the restore; without it, only show what it would change"},
				}, Examples: []string{"gregale data-api history restore shop-data 42", "gregale data-api history restore shop-data 42 --as-of --yes", "gregale data-api history restore shop-data --job cleanup --yes"}},
			}},
			{Name: "cron", Short: "Scheduled jobs: call an exposed function on a schedule", Subcommands: []cliSub{
				{Name: "add", Short: "Schedule a job, or change one", Positionals: []string{"<name>", "<job>"}, Notes: []string{
					"A job calls one function the API exposes, with fixed arguments, as the cron identity: claims gregale_access=cron and gregale_cron_job=<job>, plus sub with --as. RLS applies; it never runs as the owner.",
					"Each job is one cron on the Data API app and counts toward the plan's cron limit. Runs get the cron's history, retries and alerts.",
					"Stores the definition as a sealed app secret and restarts the API so it reads it (a parked API reads it on its next wake)."}, Flags: []cliFlag{
					{Name: "call", Value: "SCHEMA.FUNCTION", Short: "the exposed function to call", Req: true},
					{Name: "schedule", Value: "CRON", Short: "5-field cron schedule, e.g. \"0 3 * * *\"", Req: true},
					{Name: "args", Value: "JSON", Short: "JSON object of arguments, at most 4 KiB"},
					{Name: "as", Value: "SUBJECT", Short: "JWT subject the job acts as under RLS (default: none)"},
					{Name: "timezone", Value: "TZ", Short: "IANA timezone for the schedule (default UTC)"},
					{Name: "alert", Value: "CHANNEL[,...]|off", Short: "notification channels (id or name) to alert when runs fail; off removes the alert"},
					{Name: "alert-after", Value: "N", Short: "failed runs within 24h that fire the alert (default 1)"},
				}, Examples: []string{"gregale data-api cron add shop-data cleanup --call api.delete_expired_sessions --schedule \"0 3 * * *\"",
					"gregale data-api cron add shop-data digest --call api.send_digest --schedule \"0 8 * * 1\" --timezone Europe/Istanbul --args '{\"days\":7}' --alert ops-email"}},
				{Name: "list", Short: "List scheduled jobs with their schedule, function and last run", Positionals: []string{"<name>"}, Examples: []string{"gregale data-api cron list shop-data"}},
				{Name: "run", Short: "Run a job now and wait for its outcome", Positionals: []string{"<name>", "<job>"}, Flags: []cliFlag{
					{Name: "wait", Value: "DURATION", Short: "how long to wait for the run, up to 10m (default 1m; 0 returns once queued)"},
				}, Examples: []string{"gregale data-api cron run shop-data cleanup"}},
				{Name: "runs", Short: "Show a job's recent runs: outcome, duration and error", Positionals: []string{"<name>", "<job>"}, Flags: []cliFlag{
					{Name: "limit", Value: "N", Short: "runs to show, 1 to 100 (default 20)"},
				}, Examples: []string{"gregale data-api cron runs shop-data cleanup"}},
				{Name: "remove", Short: "Remove a job: its cron, alert and definition", Positionals: []string{"<name>", "<job>"}, Examples: []string{"gregale data-api cron remove shop-data cleanup"}},
			}},
			{Name: "agents", Short: "Per-agent scopes for MCP data tools: tables, functions, subject, read-only", Subcommands: []cliSub{
				{Name: "add", Short: "Give an agent connection its own scope, or change it", Positionals: []string{"<name>", "<agent>"}, Notes: []string{
					"--connection is the id `gregale mcp connection list` shows; it covers agent keys and hosted OAuth connections alike.",
					"With neither list the agent reaches every table and function; once either is given both are allowlists, so --tables alone allows no function calls.",
					"Requests carry the gregale_agent claim for row-level security once the API runs a runtime deployed after this release."}, Flags: []cliFlag{
					{Name: "connection", Value: "ID", Short: "the agent's connection id", Req: true},
					{Name: "tables", Value: "TABLE[,...]", Short: "tables and views the agent may use (bare: the default schema; schema.name otherwise)"},
					{Name: "functions", Value: "FUNCTION[,...]", Short: "functions the agent may call (bare: the default schema; schema.name otherwise)"},
					{Name: "subject", Value: "SUBJECT", Short: "JWT subject the agent acts as under RLS (default: the API's --mcp-subject)"},
					{Name: "read-only", Bool: true, Short: "the agent may only read"},
				}, Examples: []string{"gregale data-api agents add shop-data support-bot --connection 55555555-5555-5555-5555-555555555555 --tables orders,customers --functions refund_order --subject svc_support --read-only"}},
				{Name: "list", Short: "List agent scopes and whether unlisted agents may connect", Positionals: []string{"<name>"}, Examples: []string{"gregale data-api agents list shop-data"}},
				{Name: "remove", Short: "Remove an agent's scope", Positionals: []string{"<name>", "<agent>"}, Examples: []string{"gregale data-api agents remove shop-data support-bot"}},
				{Name: "mode", Short: "Let unlisted agents in (all) or refuse them (only-listed)", Positionals: []string{"<name>", "<all|only-listed>"}, Notes: []string{"Your own keys and sessions are never agents and keep working."}, Examples: []string{"gregale data-api agents mode set shop-data only-listed"}},
				{Name: "activity", Short: "Recent agent writes, deletes, file links and refusals", Positionals: []string{"<name>"}, Notes: []string{"Reads are not recorded."}, Flags: []cliFlag{
					{Name: "agent", Value: "AGENT", Short: "only this agent's activity"},
					{Name: "limit", Value: "N", Short: "events to show, 1 to 100 (default 20)"},
				}, Examples: []string{"gregale data-api agents activity shop-data --agent support-bot"}},
			}},
			{Name: "deploy", Short: "Deploy the current Data API runtime and run migrations on release", Notes: []string{"Deploys the runtime the control plane serves.", "A single-app API deployed from a directory holding migrations/ runs them without --migrations; --runtime-only upgrades the runtime alone."}, Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "migrations", Value: "DIR", Short: "migration directory run with MIGRATION_DATABASE_URL (default ./migrations on a single-app API)"},
				{Name: "runtime-only", Bool: true, Short: "deploy only the runtime, even when ./migrations exists"},
				{Name: "release-command", Value: "COMMAND", Short: "release command (default node migrations/release.mjs)"},
				{Name: "scope", Value: "SCOPE", Short: "environment scope"},
				{Name: "timeout", Value: "DURATION", Short: "deployment and release wait (default 15m)"},
			}, Examples: []string{"gregale data-api deploy shop-data --migrations migrations", "gregale data-api deploy shop-data"}},
			{Name: "delete", Short: "Revoke a Data API's database bindings and delete the app", Notes: []string{"Deleting the app alone is refused while its bindings are live.", "An API with storage buckets is refused before anything is revoked: delete its buckets first."}, Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "yes", Bool: true, Short: "confirm deletion without prompting"},
				{Name: "timeout", Value: "DURATION", Short: "maximum time for the API calls (default 2m)"},
			}, Examples: []string{"gregale data-api delete shop-data --yes"}},
			{Name: "configure", Short: "Change access, aggregates, usage reporting or caps", Notes: []string{"Restarts the runtime fresh."}, Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "public-read", Value: "SCHEMA.RELATION[,...]", Short: "relations readable without a token"},
				{Name: "no-public-read", Short: "disable anonymous reads"},
				{Name: "public-rpc", Value: "SCHEMA.FUNCTION[,...]", Short: "approved STABLE or IMMUTABLE functions callable without a token by GET"},
				{Name: "no-public-rpc", Short: "disable anonymous RPC calls"},
				{Name: "allow-without-rls", Value: "SCHEMA.RELATION[,...]", Short: "relations signed-in users may reach without row-level security"},
				{Name: "no-allow-without-rls", Short: "require row-level security on every relation again"},
				{Name: "public-read-cache", Value: "DURATION|off", Short: "cache canonical public reads and RPC calls at the edge (max 1h)"},
				{Name: "usage-reporting", Value: "on|off", Short: "report usage to the platform (on for new Data APIs)", ClosedSet: []string{"on", "off"}},
				{Name: "shared-budget", Value: "POLICY", Short: "shared requests=N,window=DURATION[,claim=JWT_CLAIM], or off"},
				{Name: "monthly-caps", Value: "requests=N[,anonymous=N]|off", Short: "monthly owner caps; reached caps answer 429 until the next UTC month"},
				{Name: "aggregates", Value: "on|off", Short: "aggregate queries; on also enables the SQL deadline", ClosedSet: []string{"on", "off"}},
				{Name: "query-shapes", Value: "on|off", Short: "log query shapes for data-api insights (on for new Data APIs)", ClosedSet: []string{"on", "off"}},
				{Name: "pool", Value: "N|default", Short: "engine connections per instance, 1 to 8 (default 2)"},
				{Name: "server-key-concurrency", Value: "N|default", Short: "admission slots server keys may hold together (default: all but one)"},
				{Name: "server-key-rate-limit", Value: "N[,burst=M]|off", Short: "requests per second per server key; refusals answer 429"},
				{Name: "mcp", Value: "on|off", Short: "let MCP agents read the data; each write needs approval", ClosedSet: []string{"on", "off"}},
				{Name: "mcp-subject", Value: "SUBJECT", Short: "JWT subject MCP agents act as under row-level security"},
				{Name: "mcp-read-only", Short: "MCP agents may only read"},
				{Name: "scope", Value: "SCOPE", Short: "environment scope"},
				{Name: "no-restart", Short: "store settings without a fresh restart"},
			}},
			{Name: "usage", Short: "Show reported requests, rows and bytes with month-to-date totals", Notes: []string{"Per hour or per day."}, Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "since", Value: "DURATION", Short: "lookback such as 24h, 7d or 30d (default 7d, max 90d)"},
				{Name: "granularity", Value: "hour|day", Short: "bucket size (hour covers at most 48h)", ClosedSet: []string{"hour", "day"}},
			}, Examples: []string{"gregale data-api usage shop-data --since 30d"}},
			{Name: "storage", Short: "File storage governed by RLS on storage_objects", Subcommands: []cliSub{
				{Name: "sql", Short: "Print the storage_objects migration", Notes: []string{"Includes the table, RLS, guard trigger and example policies.", "--upgrade prints the object_key column for a table created before it."}, Flags: []cliFlag{
					{Name: "schema", Value: "SCHEMA", Short: "the Data API's first exposed schema (default api)"},
					{Name: "upgrade", Short: "print the upgrade for a storage_objects table without object_key"},
					{Name: "sessions", Short: "include durable uploads, receipts and conditional replacement"},
					{Name: "maintenance", Short: "include owner-only cleanup leases and reference guards"},
				}, Examples: []string{"gregale data-api storage export > migrations/0005_storage.sql", "gregale data-api storage export --upgrade > migrations/0009_storage_object_keys.sql"}},
				{Name: "enable", Short: "Bind a bucket read-write and turn storage on", Positionals: []string{"<name>"}, Flags: []cliFlag{
					{Name: "bucket", Value: "BUCKET", Req: true, Short: "bucket to store files in (created and bound when needed)"},
					{Name: "scope", Value: "SCOPE", Short: "environment scope"},
					{Name: "region", Value: "REGION", Short: "object-storage region for a new bucket"},
					{Name: "max-object-bytes", Value: "N", Short: "largest upload in bytes (default 25 MiB, at most 100 MiB)"},
					{Name: "no-restart", Short: "store settings without a fresh restart"},
				}, Examples: []string{"gregale data-api storage enable shop-data --bucket uploads"}},
				{Name: "status", Short: "Show whether storage is on and its bound buckets", Positionals: []string{"<name>"}, Flags: []cliFlag{
					{Name: "scope", Value: "SCOPE", Short: "environment scope"},
				}},
				{Name: "link", Short: "Make a signed link to a stored file, up to 7 days", Positionals: []string{"<name>", "<bucket/file>"},
					Notes: []string{"Anyone with the link can download the file until it expires; replacing or removing the file ends it early.",
						"Signs through the API's MCP data tools, so storage_objects' policies decide as their subject (configure --mcp on)."}, Flags: []cliFlag{
						{Name: "expires", Value: "DURATION", Short: "how long the link works, 1s to 7d (default 1h)"},
						{Name: "download", Short: "save the file instead of showing it"},
						{Name: "download-as", Value: "NAME", Short: "save the file under this name"},
					}, Examples: []string{"gregale data-api storage link shop-data uploads/alice/invoice.pdf --expires 7d --download"}},
				{Name: "disable", Short: "Turn storage off; buckets stay bound and keep their files", Positionals: []string{"<name>"}, Flags: []cliFlag{
					{Name: "scope", Value: "SCOPE", Short: "environment scope"},
					{Name: "no-restart", Short: "store settings without a fresh restart"},
				}},
			}},
			{Name: "hooks", Short: "Change hooks: publish committed row changes as events", Subcommands: []cliSub{
				{Name: "sql", Short: "Print the change hooks migration", Notes: []string{"Creates the change event table, its trigger and the enable and disable helpers.",
					"Changes stop recording while 100,000 wait to publish. --upgrade prints only that bound for hooks installed before it."}, Flags: []cliFlag{
					{Name: "schema", Value: "SCHEMA", Short: "the Data API's first exposed schema (default api)"},
					{Name: "upgrade", Short: "print the backlog bound and observation upgrade for an existing installation"},
				}, Examples: []string{"gregale data-api hooks export > migrations/0006_change_hooks.sql", "gregale data-api hooks export --upgrade > migrations/0009_change_hooks_bound.sql"}},
				{Name: "enable", Short: "Publish recorded changes as events from the Data API app's source", Positionals: []string{"<name>"},
					Notes: []string{"--drain-every adds a platform cron that wakes a parked API so changes other writers recorded publish; it counts against the plan's cron limits and each run is app time.",
						"Only production publishes, and only on a platform that accepts runtime reports; otherwise enable changes nothing."}, Flags: []cliFlag{
						{Name: "drain-every", Value: "DURATION|off", Short: "wake a parked API this often to publish waiting changes (1m-30m dividing an hour, 1h-12h dividing a day, or 24h)"},
						{Name: "scope", Value: "SCOPE", Short: "environment scope"},
						{Name: "no-restart", Short: "store settings without a fresh restart"},
					}, Examples: []string{"gregale data-api hooks enable shop-data", "gregale data-api hooks enable shop-data --drain-every 5m"}},
				{Name: "status", Short: "Show change hooks, their drain schedule and delivery", Positionals: []string{"<name>"}, Flags: []cliFlag{
					{Name: "scope", Value: "SCOPE", Short: "environment scope"},
				}},
				{Name: "disable", Short: "Stop publishing and remove the drain schedule", Positionals: []string{"<name>"}, Flags: []cliFlag{
					{Name: "scope", Value: "SCOPE", Short: "environment scope"},
					{Name: "no-restart", Short: "store settings without a fresh restart"},
				}},
				{Name: "subscribe", Short: "Deliver a table's row changes to a webhook, without code", Positionals: []string{"<name>", "<schema.table>", "[insert|update|delete...]"},
					Notes: []string{"An existing webhook of the app for the URL gains the rule (a rule for the same table is replaced); otherwise a webhook for row changes only is created and its signing secret shown once.",
						"Deliveries are data_api.change events signed, retried and logged like every app webhook. The table must be hooked and change hooks enabled."}, Flags: []cliFlag{
						{Name: "webhook", Value: "URL", Short: "the URL to deliver changes to (required)"},
						{Name: "changed", Value: "COL[,...]", Short: "deliver updates only when one of these columns changed"},
						{Name: "where", Value: "COL=VALUE", Short: "deliver only rows holding this value (repeatable; the old row for deletes)"},
						{Name: "secret", Value: "SECRET", Short: "signing secret for a new webhook (generated when empty)"},
					}, Examples: []string{"gregale data-api hooks subscribe shop-data api.orders update --changed status --where status=paid --webhook https://example.com/orders", "gregale data-api hooks subscribe shop-data api.users insert --webhook https://hooks.zapier.com/hooks/catch/1/abc/"}},
				{Name: "unsubscribe", Short: "Stop delivering a table's row changes to webhooks", Positionals: []string{"<name>", "<schema.table>"},
					Notes: []string{"A webhook left without rules stops receiving row changes; one that received nothing else is deleted."}, Flags: []cliFlag{
						{Name: "webhook", Value: "URL", Short: "only this webhook (default: every webhook with a rule for the table)"},
					}, Examples: []string{"gregale data-api hooks unsubscribe shop-data api.orders"}},
				{Name: "actions", Short: "List the webhooks that receive row changes and their rules", Positionals: []string{"<name>"}},
				{Name: "test", Short: "Send a sample change to a webhook to check the receiver", Positionals: []string{"<name>"},
					Notes: []string{"The delivery is signed and retried like a real one and carries \"test\": true; it matches one of the webhook's rules."}, Flags: []cliFlag{
						{Name: "webhook", Value: "URL", Short: "the webhook's URL (required)"},
						{Name: "table", Value: "SCHEMA.TABLE", Short: "the rule to sample (default the first)"},
						{Name: "op", Value: "insert|update|delete", Short: "the operation to sample (default the rule's first)"},
					}, Examples: []string{"gregale data-api hooks test shop-data --webhook https://example.com/orders"}},
			}},
			{Name: "live", Short: "Live reads: results that stay current over a realtime connection", Subcommands: []cliSub{
				{Name: "enable", Short: "Enable live queries, usage reporting and a live-only endpoint", Notes: []string{"Creates a live-only realtime endpoint."}, Positionals: []string{"<name>"}, Flags: []cliFlag{
					{Name: "scope", Value: "SCOPE", Short: "environment scope of the Data API's database binding"},
					{Name: "no-restart", Short: "store settings without a fresh restart"},
				}, Examples: []string{"gregale data-api live enable shop-data"}},
				{Name: "status", Short: "Show what live reads need and the WebSocket URL", Positionals: []string{"<name>"}, Flags: []cliFlag{
					{Name: "scope", Value: "SCOPE", Short: "environment scope of the Data API's database binding"},
				}},
			}},
			{Name: "server-key", Short: "Manage server keys for trusted backends (RLS still applies)", Subcommands: []cliSub{
				{Name: "create", Short: "Generate a key, store its hash in a free slot and show the key once", Positionals: []string{"<name>"}, Flags: []cliFlag{
					{Name: "read-only", Short: "allow only GET and HEAD; RPCs need --rpcs"},
					{Name: "relations", Value: "SCHEMA.RELATION[,...]", Short: "relations the key may use, including embeddings"},
					{Name: "rpcs", Value: "SCHEMA.FUNCTION[,...]", Short: "approved RPCs the key may call"},
					{Name: "no-subjects", Short: "refuse X-Gregale-Subject"},
					{Name: "replace-oldest", Short: "replace the older slot when both are in use"},
					{Name: "scope", Value: "SCOPE", Short: "environment scope"},
					{Name: "no-restart", Short: "store the hash without a fresh restart"},
				}},
				{Name: "list", Short: "Show which key slots are in use", Positionals: []string{"<name>"}, Flags: []cliFlag{{Name: "scope", Value: "SCOPE", Short: "environment scope"}}},
				{Name: "revoke", Short: "Remove a key slot", Positionals: []string{"<name>"}, Flags: []cliFlag{
					{Name: "slot", Value: "a|b|all", Req: true, Short: "slot to revoke", ClosedSet: []string{"a", "b", "all"}},
					{Name: "scope", Value: "SCOPE", Short: "environment scope"},
					{Name: "no-restart", Short: "remove the hash without a fresh restart"},
				}},
			}},
			{Name: "types", Short: "Generate TypeScript types or Python/Go clients from the contract", Positionals: []string{"[<name>]"}, Flags: []cliFlag{
				{Name: "output", Value: "FILE", Short: "generated TypeScript, Python, Go or snapshot output"},
				{Name: "check", Short: "fail if the output file is stale"},
				{Name: "snapshot", Short: "export a JSON baseline for data-api diff"},
				{Name: "validators", Short: "include typed runtime table and RPC argument validators"},
				{Name: "language", Value: "LANGUAGE", Short: "client language (default typescript)", ClosedSet: []string{"typescript", "python", "go"}},
				{Name: "numeric-mode", Value: "MODE", Short: "TypeScript JSON numbers: number, lossless decimal strings, or exact tagged numbers", ClosedSet: []string{"number", "lossless", "exact"}},
				{Name: "package", Value: "NAME", Short: "Go package name (default gregaledata)"},
				{Name: "snapshot-file", Value: "FILE", Short: "render Python or Go from a saved snapshot without contacting the API"},
				{Name: "timeout", Value: "DURATION", Short: "task wait deadline (default 2m)"},
			}, Examples: []string{"gregale data-api types shop-data --language python --output shop_data.py", "gregale data-api types --snapshot-file contract.json --language go --package shopdata --output shopdata/client.go"}},
			{Name: "health", Short: "Check current Data API health and recent request failures", Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "since", Value: "DURATION|RFC3339", Short: "retained request log window (default 15m)"},
				{Name: "timeout", Value: "DURATION", Short: "entire report deadline (default 30s, maximum 1h)"},
			}, Examples: []string{"gregale data-api health notes-data", "gregale --json data-api health notes-data --since 15m"}},
			{Name: "diagnostics", Short: "Summarize retained request logs and look up request IDs", Positionals: []string{"[<name>]"}, Flags: []cliFlag{
				{Name: "file", Value: "FILE", Short: "saved runtime NDJSON or JSON log envelopes; omit the app name"},
				{Name: "since", Value: "DURATION|RFC3339", Short: "request time lower bound (for example 15m)"},
				{Name: "deployment", Value: "ID", Short: "restrict hosted logs to a deployment"},
				{Name: "request-id", Value: "UUID", Short: "look up one gateway-generated request ID"},
				{Name: "sort", Value: "requests|p95|errors", Short: "query shape ranking (default requests; p95 uses gateway latency)"},
				{Name: "timeout", Value: "DURATION", Short: "read deadline (default 2m, maximum 1h)"},
			}, Examples: []string{"gregale --json data-api diagnostics notes-data --since 15m", "gregale data-api diagnostics --file request-logs.ndjson"}},
			{Name: "status", Short: "Inspect serving contracts and durable refresh state", Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "baseline", Value: "FILE", Short: "optional JSON snapshot to compare with the serving contract"},
				{Name: "access-token-env", Value: "ENV", Short: "application JWT environment variable"},
				{Name: "refresh-token-env", Value: "ENV", Short: "optional private refresh token environment variable"},
			}, Examples: []string{"gregale --json data-api status notes-data"}},
			{Name: "sync", Short: "Run migrations, refresh the API, export types and check the client", Notes: []string{"Run an existing workflow with gregale data-api sync --config <FILE> <name>. Use --init to generate its configuration first."}, Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "init", Short: "generate a coordinated workflow without executing it"},
				{Name: "role", Value: "LOGIN", Short: "serving binding login for --init"},
				{Name: "runtime-directory", Value: "DIR", Short: "owner tooling directory for --init"},
				{Name: "check", Short: "check coordinated setup without pausing, migrating or restarting"},
				{Name: "resume-only", Short: "reverify an owned paused refresh without rerunning migrations"},
				{Name: "config", Value: "FILE", Short: "JSON workflow with output, migrate and check argument arrays"},
				{Name: "timeout", Value: "DURATION", Short: "entire workflow deadline (default 20m, maximum 1h)"},
			}, Examples: []string{"gregale data-api sync notes-data --config data-api.json"}},
			{Name: "advanced", Short: "Qualification, recovery, rehearsal and packaging tools", Notes: []string{"The earlier names (gregale data-api connect, ...) keep working."}, Subcommands: []cliSub{
				{Name: "connect", Short: "Inspect and connect an existing managed database", Positionals: []string{"<name>"}, Notes: []string{"Preview public-schema metadata using a provider-managed read-only identity. --apply creates a read-only API, exports types and runs two-subject assertions."}, Flags: []cliFlag{
					{Name: "database", Value: "DATABASE", Short: "existing managed PostgreSQL database"},
					{Name: "inspect-app", Value: "APP", Short: "use an existing binding and local psql instead"},
					{Name: "inspect-env", Value: "KEY", Short: "select a binding environment key"},
					{Name: "apply", Short: "create and verify the read-only API after inspection"},
					{Name: "resume", Short: "resume verification of a recorded deployment"},
					{Name: "verify", Short: "rerun recorded read-only authorization checks"},
					{Name: "requalify-plan", Value: "FILE", Short: "write a reviewed candidate connection plan"},
					{Name: "requalify-apply", Value: "FILE", Short: "apply a reviewed candidate connection plan"},
					{Name: "plan-sha256", Value: "SHA256", Short: "digest of the reviewed requalification plan"},
					{Name: "new-receipt", Value: "FILE", Short: "new receipt path for requalification"},
					{Name: "status", Short: "inspect recorded connection progress and resources"},
					{Name: "receipt", Value: "FILE", Short: "connection receipt path"},
					{Name: "issuer", Value: "HTTPS_URL", Short: "application JWT issuer"},
					{Name: "jwks-url", Value: "HTTPS_URL", Short: "application JWKS URL"},
					{Name: "audience", Value: "AUDIENCE", Short: "application JWT audience"},
					{Name: "origins", Value: "ORIGINS", Short: "comma-separated browser origins"},
					{Name: "output", Value: "FILE", Short: "new TypeScript types file"},
					{Name: "numeric-mode", Value: "MODE", Short: "number, lossless, or exact numeric decoding"},
					{Name: "collection", Value: "FILE", Short: "read-only two-subject request collection"},
					{Name: "prepare-checks", Value: "FILE", Short: "generate a new collection from a reviewed visibility matrix"},
					{Name: "identities", Value: "FILE", Short: "identity-to-JWT-environment mapping"},
				}, Examples: []string{"gregale data-api advanced connect notes-data --database notes-db", "gregale --json data-api advanced connect notes-data --verify --collection connect.requests.json --identities connect.identities.json"}},
				{Name: "write-readiness", Short: "Inspect table metadata before reviewing writes", Notes: []string{"Default mode uses a provider-managed preview identity. Selected binding mode starts a read-only app task and checks its database target and trusted TLS peer; row authorization is not tested, so it returns review_required and a nonzero exit."}, Flags: []cliFlag{
					{Name: "database", Value: "DATABASE", Req: true, Short: "existing managed PostgreSQL database"},
					{Name: "app", Value: "NAME", Short: "Data API app with the selected writable binding"},
					{Name: "binding", Value: "ID", Short: "exact existing data_api binding ID"},
					{Name: "schema", Value: "SCHEMA", Short: "api for selected binding inspection"},
					{Name: "table", Value: "TABLE", Req: true, Short: "table name"},
					{Name: "operations", Value: "OPS", Req: true, Short: "comma-separated insert,update,delete"},
				}},
				{Name: "write-check", Short: "Check reviewed write scenarios in a disposable local database", Notes: []string{"Uses local migrations, synthetic fixture and configured test identities; it does not test or enable writes on the hosted database."}, Flags: []cliFlag{
					{Name: "directory", Value: "DIR", Short: "local Data API project directory"},
					{Name: "config", Value: "FILE", Short: "local development configuration"},
					{Name: "schema", Value: "SCHEMA", Req: true, Short: "local schema"},
					{Name: "table", Value: "TABLE", Req: true, Short: "local table"},
					{Name: "operations", Value: "OPS", Req: true, Short: "comma-separated insert,update,delete"},
					{Name: "access-checks", Value: "FILE", Req: true, Short: "reviewed version 4 mutation manifest"},
					{Name: "fixture", Value: "FILE", Req: true, Short: "synthetic SQL fixture"},
				}},
				{Name: "rotation", Short: "Inspect credential rotation prerequisites and rollout evidence", Subcommands: []cliSub{
					{Name: "preflight", Short: "Check owner catalog prerequisites and current binding rollout", Positionals: []string{"<name>"}, Flags: []cliFlag{
						{Name: "binding", Value: "UUID", Req: true, Short: "managed Data API binding UUID"},
						{Name: "owner-check", Value: "FILE", Req: true, Short: "trusted local read-only owner preflight command configuration"},
						{Name: "timeout", Value: "DURATION", Short: "check deadline (default 2m, maximum 1h)"},
					}},
					{Name: "status", Short: "Inspect binding refresh and credential retirement metadata", Positionals: []string{"<name>"}, Flags: []cliFlag{
						{Name: "binding", Value: "UUID", Req: true, Short: "managed Data API binding UUID"},
						{Name: "timeout", Value: "DURATION", Short: "check deadline (default 2m, maximum 1h)"},
					}},
				}},
				{Name: "transaction", Short: "Build a typed atomic business-operation starter", Subcommands: []cliSub{{Name: "init", Short: "Generate an editable tenant-scoped order/inventory RPC package", Flags: []cliFlag{{Name: "name", Value: "NAME", Req: true, Short: "new function/table prefix"}, {Name: "output", Value: "DIR", Req: true, Short: "new transaction package directory"}, {Name: "contract", Value: "VERSION", Short: "receipt contract (default v1)", ClosedSet: []string{"v1", "v2"}}}}}},
				{Name: "verify", Short: "Verify data integrity assertions and project authorization", Notes: []string{"Runs locally."}, Subcommands: []cliSub{{Name: "release", Short: "Run local Data API release checks and consolidate reports", Flags: []cliFlag{{Name: "config", Value: "FILE", Req: true, Short: "version 1 release-check configuration"}}}, {Name: "coverage", Short: "Check customer-declared verification coverage offline", Flags: []cliFlag{
					{Name: "schema", Value: "FILE", Req: true, Short: "current saved schema contract"},
					{Name: "policy", Value: "FILE", Req: true, Short: "explicit relation requirements and named check mappings"},
					{Name: "verification", Value: "FILE", Short: "data-api verify JSON report"},
					{Name: "plans", Value: "FILE", Short: "budget-checked data-api explain JSON report"},
					{Name: "baseline-schema", Value: "FILE", Short: "previous contract to identify newly added relations"},
					{Name: "check", Short: "fail if customer-required coverage is missing"},
				}}, {Name: "init", Short: "Generate editable verification templates offline", Flags: []cliFlag{
					{Name: "schema", Value: "FILE", Req: true, Short: "saved schema contract"},
					{Name: "config", Value: "FILE", Req: true, Short: "development config containing identity names"},
					{Name: "output", Value: "DIR", Req: true, Short: "new verification package directory"},
					{Name: "plans", Value: "FILE", Short: "successful explain JSON report for query budgets"},
				}}}, Flags: []cliFlag{
					{Name: "directory", Value: "DIR", Short: "Data API project directory (default .)"},
					{Name: "config", Value: "FILE", Short: "project-relative development config"},
					{Name: "checks", Value: "FILE", Short: "version 1 named SQL assertion manifest (or use --access-checks)"},
					{Name: "access-checks", Value: "FILE", Short: "request collection or version 3/4/5 guided RLS check manifest"},
					{Name: "fixture", Value: "FILE", Short: "SQL fixture for the current schema (default: configured seed)"},
				}, Examples: []string{"gregale --json data-api advanced verify --checks data-checks.json --fixture fixture.sql"}},
				{Name: "explain", Short: "Review saved read-query plans against a disposable local database", Flags: []cliFlag{
					{Name: "directory", Value: "DIR", Short: "Data API project directory (default .)"},
					{Name: "config", Value: "FILE", Short: "project-relative development config"},
					{Name: "collection", Value: "FILE", Req: true, Short: "saved API request collection"},
					{Name: "fixture", Value: "FILE", Short: "representative SQL fixture (default: configured seed)"},
					{Name: "scenario", Value: "NAME", Short: "one named collection scenario"},
					{Name: "baseline", Value: "FILE", Short: "previous explain JSON report for estimated plan comparison"},
					{Name: "check", Short: "fail when query budgets or coverage checks fail"},
					{Name: "budget", Value: "FILE", Short: "version 1 query budget JSON (requires --check and --baseline)"},
				}, Examples: []string{"gregale --json data-api advanced explain --collection data-api.requests.json --fixture fixtures/before-upgrade/fixture.sql"}},
				{Name: "fixture", Short: "Build representative migration rehearsal data", Subcommands: []cliSub{
					{Name: "build", Short: "Export allowlisted and explicitly masked related rows", Flags: []cliFlag{
						{Name: "config", Value: "FILE", Req: true, Short: "JSON column allowlists, masks and root filters"},
						{Name: "output", Value: "DIR", Req: true, Short: "new fixture package directory"},
						{Name: "database-url-env", Value: "ENV", Short: "environment variable holding the local or test PostgreSQL URL (default DATA_API_FIXTURE_DATABASE_URL)"},
						{Name: "api-role", Value: "ROLE", Short: "source API role used for contract introspection"},
					}, Examples: []string{"gregale --json data-api advanced fixture build --config fixture-policy.json --output fixtures/before-upgrade --api-role gregale_data_api"}},
				}},
				{Name: "migration", Short: "Rehearse local database migrations", Subcommands: []cliSub{
					{Name: "guide", Short: "Generate reviewable client migration guidance offline", Flags: []cliFlag{
						{Name: "baseline", Value: "FILE", Req: true, Short: "previous schema contract"},
						{Name: "current", Value: "FILE", Req: true, Short: "candidate schema contract"},
						{Name: "requests", Value: "FILE", Short: "saved API request collection"},
						{Name: "dependencies", Value: "FILE", Short: "customer-declared consumer dependencies"},
						{Name: "coverage-policy", Value: "FILE", Short: "explicit verification mappings to review"},
					}},
					{Name: "preview", Short: "Rebuild a disposable database and report migration checks", Notes: []string{"Reports API, types, client and replay checks."}, Flags: []cliFlag{
						{Name: "directory", Value: "DIR", Short: "Data API project directory (default .)"},
						{Name: "from-version", Value: "N", Short: "upgrade from an existing numbered migration version"},
						{Name: "fixture", Value: "FILE", Short: "SQL data fixture for the older schema (default: configured seed)"},
						{Name: "data-check", Value: "FILE", Short: "JSON manifest of post-migration SQL data assertions"},
						{Name: "baseline", Value: "FILE", Req: true, Short: "read-only schema contract baseline"},
						{Name: "config", Value: "FILE", Short: "project-relative development config"},
						{Name: "output", Value: "FILE", Short: "committed types path (default: project config or client/src/database.types.ts)"},
						{Name: "dependencies", Value: "FILE", Short: "customer-declared consumer dependency manifest"},
						{Name: "approval", Value: "FILE", Short: "fingerprint-bound breaking change approvals"},
						{Name: "replay", Value: "FILE", Short: "saved request collection"},
						{Name: "scenario", Value: "NAME", Short: "one named replay scenario (requires --replay)"},
					}, Examples: []string{"gregale --json data-api advanced migration preview --baseline schema.json --replay data-api.requests.json"}},
				}},
				{Name: "install", Short: "Install or restore a verified Data API SDK bundle", Flags: []cliFlag{
					{Name: "bundle", Value: "MANIFEST", Short: "approved local data-api-bundle.json"},
					{Name: "directory", Value: "DIR", Short: "project directory (default .)"},
					{Name: "client-directory", Value: "DIR", Short: "client directory relative to the project (default .)"},
					{Name: "workspace-root", Value: "DIR", Short: "npm workspace root relative to the project"},
					{Name: "base-url", Value: "HTTPS_URL", Short: "immutable artifact directory for future restoration"},
					{Name: "restore", Short: "restore the committed artifact pin"},
					{Name: "from", Value: "DIR", Short: "local artifact directory for restoration"},
				}, Examples: []string{"gregale data-api advanced install --bundle /path/to/data-api-bundle.json", "gregale data-api advanced install --restore"}},
				{Name: "check", Short: "Check compatibility and committed types without rewriting files", Positionals: []string{"[<name>]"}, Flags: []cliFlag{
					{Name: "baseline", Value: "FILE", Req: true, Short: "committed JSON contract baseline"},
					{Name: "types", Value: "FILE", Req: true, Short: "committed TypeScript types to compare"},
					{Name: "current", Value: "FILE", Short: "saved current contract for an offline check; omit the app name"},
					{Name: "approval", Value: "FILE", Short: "reviewed breaking changes bound to both fingerprints"},
					{Name: "timeout", Value: "DURATION", Short: "entire check deadline (default 2m, maximum 1h)"},
				}, Examples: []string{"gregale --json data-api advanced check notes-data --baseline schema.json --types client/src/database.types.ts", "gregale data-api advanced check --current candidate.json --baseline schema.json --types client/src/database.types.ts"}},
				{Name: "diff", Short: "Compare the current schema with a saved JSON baseline", Positionals: []string{"[<name>]"}, Flags: []cliFlag{
					{Name: "baseline", Value: "FILE", Req: true, Short: "JSON snapshot exported with types --snapshot"},
					{Name: "current", Value: "FILE", Short: "compare a saved current contract offline; omit the app name"},
					{Name: "check", Short: "fail on unapproved breaking contract changes"},
					{Name: "check-compatible", Short: "fail on unapproved breaking changes (alias of --check)"},
					{Name: "approval", Value: "FILE", Short: "reviewed changes bound to both contract fingerprints"},
					{Name: "accept-contract", Value: "FILE", Short: "write an owner runtime policy; requires zero breaking changes"},
					{Name: "dependencies", Value: "FILE", Short: "customer-declared saved-view and RPC dependencies for impact reporting"},
					{Name: "timeout", Value: "DURATION", Short: "task wait deadline (default 2m)"},
				}, Examples: []string{"gregale data-api advanced diff notes-data --baseline schema.json --check"}},
				{Name: "refresh", Short: "Request a fresh restart to reload the database schema", Positionals: []string{"<name>"}, Flags: []cliFlag{
					{Name: "wait", Short: "wait for fresh-restart completion and Data API readiness"},
					{Name: "timeout", Value: "DURATION", Short: "complete wait deadline (default 5m, maximum 1h; requires --wait)"},
				}, Examples: []string{"gregale data-api advanced refresh notes-data --wait --timeout 5m"}},
				{Name: "replay", Short: "Verify saved authorization scenarios against the hosted API", Positionals: []string{"<name>"}, Flags: []cliFlag{
					{Name: "collection", Value: "FILE", Req: true, Short: "saved request collection"},
					{Name: "identities", Value: "FILE", Req: true, Short: "JSON map of identities to JWT environment variables"},
					{Name: "scenario", Value: "NAME", Short: "select one named scenario"},
					{Name: "refresh-token-env", Value: "ENV", Short: "optional private refresh token environment variable"},
					{Name: "timeout", Value: "DURATION", Short: "replay deadline (default 5m, maximum 1h)"},
				}, Examples: []string{"gregale data-api advanced replay notes-data --collection data-api.requests.json --identities data-api.identities.json --scenario notes-rls"}},
			}},
		},
	},
	{
		Name:    "redis",
		DocSlug: "redis",
		Short:   "Create and bind Redis-compatible caches (Valkey)",
		Subcommands: []cliSub{
			{Name: "list", Short: "List Redis-compatible caches"},
			{Name: "create", Short: "Create a Redis-compatible cache", Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "memory", Short: "data size in MB, a multiple of 32 up to 512 (default 128)", Value: "MB"},
				{Name: "eviction-policy", Short: "what to evict when full (default allkeys-lru)", Value: "POLICY", ClosedSet: api.ManagedValkeyEvictionPolicies},
				{Name: "idle-timeout", Short: "seconds without traffic before the cache parks (default 900)", Value: "SECONDS"},
				{Name: "no-wait", Short: "return once the cache is created, without waiting until it is live"},
			}, Examples: []string{"gregale redis create sessions --memory 128"}},
			{Name: "get", Short: "Show one Redis-compatible cache", Positionals: []string{"<name>"}},
			{Name: "bind", Short: "Let an app call the cache and set its connection URL", Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "app", Short: "app that receives the URL (defaults to the linked app)", Value: "APP"},
				{Name: "env", Short: "environment variable (default REDIS_URL)", Value: "KEY"},
				{Name: "environment", Short: "project environment the binding serves (default production); only its deployments may connect", Value: "ENV"},
				{Name: "replace", Short: "replace a variable of that name the app already has"},
			}, Examples: []string{"gregale redis bind sessions --app web", "gregale redis bind sessions-staging --app web --environment staging"}},
			{Name: "unbind", Short: "Stop an app from calling the cache", Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "app", Short: "app that loses access (defaults to the linked app)", Value: "APP"},
			}, Notes: []string{"The app's connection variable stays set; unset it with `gregale env unset`."}, Examples: []string{"gregale redis unbind sessions --app web"}},
			{Name: "resize", Short: "Change a cache's size, eviction policy or idle timeout; data is kept", Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "memory", Short: "new data size in MB", Value: "MB"},
				{Name: "eviction-policy", Short: "new eviction policy", Value: "POLICY", ClosedSet: api.ManagedValkeyEvictionPolicies},
				{Name: "evict", Short: "allow shrinking below the data the cache holds"},
				{Name: "idle-timeout", Short: "new seconds without traffic before the cache parks; needs no new VM", Value: "SECONDS"},
			}, Examples: []string{"gregale redis resize sessions --memory 256", "gregale redis resize sessions --idle-timeout 3600"}},
			{Name: "cli", Short: "Send one Redis command to a cache through a bound app", Positionals: []string{"<name>", "<command>", "[arg...]"}, Flags: []cliFlag{
				{Name: "app", Short: "bound app the command runs through (defaults to the only bound app)", Value: "APP"},
				{Name: "wait-timeout", Short: "how long to wait for the reply (default 5m)", Value: "DURATION"},
			}, Notes: []string{
				"The command runs in a short task VM of the bound app and reaches the cache over its private address, so it obeys the same binding and command rules as the app.",
				"One command per call; commands that stream (SUBSCRIBE, MONITOR) are refused. Put `--` before a command whose first word starts with a dash.",
			}, Examples: []string{"gregale redis exec sessions PING", "gregale redis exec sessions --app web LRANGE queue 0 -1"}},
			{Name: "connect", Short: "Open an interactive Redis client on a cache through a bound app", Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "app", Short: "bound app that carries the session (default: the first bound for the environment)", Value: "APP"},
				{Name: "environment", Short: "environment whose binding to use (default production)", Value: "ENV"},
				{Name: "read-only", Short: "allow read commands only; keys without deploy:write always get this"},
				{Name: "port", Short: "local port (default: a free port)", Value: "N"},
				{Name: "address", Short: "local address to listen on (default 127.0.0.1)", Value: "A"},
				{Name: "proxy", Short: "keep the tunnel open for another client instead of starting one"},
				{Name: "wait-timeout", Short: "maximum time to wait for the session VM to start", Value: "D"},
			}, Notes: []string{
				"Runs valkey-cli or redis-cli against a local tunnel through a session VM of the bound app; without either it opens its own prompt. Arguments after -- go to the client, or are sent as one command by the prompt.",
				"No password is involved: the cache admits the bound app's session VM. A read-only session is enforced by the cache proxy, so no client can write through it.",
				"Needs interactive sessions; the session VM is billed as a task of the bound app.",
			}, Examples: []string{"gregale redis connect sessions", "gregale redis connect sessions --read-only --env staging", "gregale redis connect sessions --proxy --port 6380"}},
			{Name: "update", Short: "Move a cache to the current Valkey release; its data is kept", Positionals: []string{"<name>"}},
			{Name: "restart", Short: "Restart a Redis-compatible cache; its data is kept", Positionals: []string{"<name>"}},
			{Name: "delete", Short: "Delete a Redis-compatible cache and its data", Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "yes", Short: "skip the typed confirmation"},
			}},
		},
	},
	{
		Name:    "postgres",
		DocSlug: "postgres",
		Short:   "Create, attach and restore managed PostgreSQL databases",
		Subcommands: []cliSub{
			{Name: "list", Short: "List managed PostgreSQL databases", Flags: []cliFlag{{Name: "selector", ShortName: "l", Short: "only databases whose labels match (preview)", Value: "SELECTOR"}}},
			{Name: "capabilities", Short: "Show plan and region PostgreSQL feature support", Flags: []cliFlag{
				{Name: "region", Short: "region (defaults to configured region)", Value: "REGION"},
			}, Examples: []string{"gregale postgres capabilities --json"}},
			{Name: "usage", Short: "Show monthly managed PostgreSQL usage and guardrail state"},
			{Name: "overage", Short: "Show or change compute overage past the monthly allowance", Notes: []string{"With overage on, databases keep running up to twice the allowance."}, Positionals: []string{"[on|off]"}, Examples: []string{"gregale postgres overage get", "gregale postgres overage set on"}},
			{Name: "create", Short: "Create a managed PostgreSQL database", Positionals: []string{"<name>"}, Flags: []cliFlag{
				{Name: "region", Short: "region (default: the platform default)", Value: "REGION"},
				{Name: "postgres-major", Short: "PostgreSQL major version", Value: "N"},
				{Name: "class", Short: "service class", Value: "CLASS", ClosedSet: []string{"development", "burstable", "production"}},
				{Name: "availability", Short: "availability mode", Value: "MODE", ClosedSet: []string{"single_zone", "high_availability"}},
				{Name: "scale-to-zero", Short: "suspend compute when idle"},
				{Name: "storage-bytes", Short: "storage limit in bytes", Value: "N"},
				{Name: "restore-window-seconds", Short: "point-in-time restore window", Value: "N"},
			}, Examples: []string{"gregale postgres create orders --class development --scale-to-zero"}},
			{Name: "get", Short: "Show one managed PostgreSQL database", Positionals: []string{"<database>"}, Notes: []string{"Shows restore bounds, provider lineage verification, the latest drill attempt and the last successful check."}},
			{Name: subStatus, Short: "Show the database's conditions (preview)", Notes: []string{"Ready, Progressing and Degraded, from its state and cached health."}, Positionals: []string{"<database>"}, Examples: []string{"gregale postgres status orders"}},
			{Name: "diagnose", Short: "Inspect primary connections, lock blockers, and transactions", Positionals: []string{"<database>"}},
			{Name: "sessions", Short: "Inspect native PostgreSQL client sessions", Positionals: []string{"<database>"}},
			{Name: "cancel-query", Short: "Cancel a query using a live session target", Positionals: []string{"<database>", "<target_id>"}},
			{Name: "tables", Short: "Inspect table sizes, dead rows, vacuum and analyze activity", Positionals: []string{"<database>"}, Flags: []cliFlag{
				{Name: "sort", Short: "rank by size, dead-rows, or xid-age (default size)", Value: "ORDER"},
				{Name: "limit", Short: "return 1 to 50 tables (default 20)", Value: "N"},
			}},
			{Name: "autovacuum", Short: "Inspect or set the native PostgreSQL autovacuum profile", Positionals: []string{"<database>"}, Flags: []cliFlag{
				{Name: "profile", Short: "select the default or high-churn profile", Value: "PROFILE"},
			}},
			{Name: "extensions", Short: "Inspect and enable native PostgreSQL extensions", Subcommands: []cliSub{
				{Name: "list", Short: "List available and installed extension versions", Positionals: []string{"<database>"}, Flags: []cliFlag{
					{Name: "target-major", Short: "check extension compatibility with a later PostgreSQL major", Value: "N"},
				}},
				{Name: "enable", Short: "Enable a managed extension", Positionals: []string{"<database>", "<extension>"}},
			}},
			{Name: "errors", Short: "Show recent pooled PostgreSQL errors", Positionals: []string{"<database>"}, Flags: []cliFlag{
				{Name: "enable", Short: "enable collection for pooled connections", Bool: true},
				{Name: "disable", Short: "stop collecting new events", Bool: true},
				{Name: "since", Short: "lookback from 1s to 24h", Value: "DURATION"},
				{Name: "sqlstate", Short: "filter by PostgreSQL SQLSTATE", Value: "CODE"},
				{Name: "limit", Short: "maximum number of events", Value: "COUNT"},
			}, Examples: []string{"gregale postgres errors orders --enable", "gregale postgres errors orders --since 1h --sqlstate 40P01"}},
			{Name: "queries", Short: "Rank native PostgreSQL statements by execution time", Positionals: []string{"<database>"}, Flags: []cliFlag{
				{Name: "since", Short: "history window from 1 second to 24 hours", Value: "DURATION"},
				{Name: "enable", Short: "enable collection at the next eligible restart", Bool: true},
				{Name: "disable", Short: "stop collecting statement statistics", Bool: true},
			}},
			{Name: "doctor", Short: "Diagnose database health, app credential delivery and releases", Positionals: []string{"<database>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to the linked app)", Value: "SLUG"},
				{Name: "scope", Short: "exact binding and release scope (defaults to the linked environment or default)", Value: "SCOPE"},
				{Name: "env", Short: "runtime environment key to check (default DATABASE_URL)", Value: "KEY"},
			}, Notes: []string{"Shows the latest attempted and currently serving releases in the selected scope.", "Reports restore readiness, provider lineage verification, the latest drill attempt and the last successful check.", "Reads metadata and leaves sleeping databases asleep. Optional connection probes are suggested as separate commands.", "Exits 1 if a check fails, is pending, or cannot be completed. JSON includes stable check codes and next actions."},
				Examples: []string{"gregale postgres doctor orders --app checkout --scope staging --json"}},
			{Name: "incident", Short: "Triage a PostgreSQL incident from recorded evidence", Positionals: []string{"<database>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to the linked app)", Value: "SLUG"},
				{Name: "scope", Short: "exact app binding scope (defaults to the linked environment or default)", Value: "SCOPE"},
				{Name: "since", Short: "lookback such as 30m or 2h (default 30m)", Value: "DURATION"},
			}, Notes: []string{"Combines scoped serving release metadata, provider health, recorded wakes, connection budget and app-wide retained PostgreSQL spans.", "Reads evidence without waking the database. A successful read exits 0 and reports the assessment in status."},
				Examples: []string{"gregale postgres incident get orders --app checkout --since 30m --json"}},
			{Name: "capacity", Short: "Preview managed PostgreSQL connection demand", Subcommands: []cliSub{
				{Name: "plan", Short: "Compare a proposed rollout with the database connection budget", Positionals: []string{"<database>"}, Flags: []cliFlag{
					{Name: "app", Short: "app slug (defaults to the linked app)", Value: "SLUG"},
					{Name: "scope", Short: "exact app binding scope (defaults to the linked environment or default)", Value: "SCOPE"},
					{Name: "extra-instances", Short: "peak additional instances, including any extra rollout overlap", Value: "N", Req: true},
					{Name: "pool-max", Short: "maximum connections per additional instance", Value: "N", Req: true},
				}, Notes: []string{"Reads the connection budget without waking the database. A successful read exits 0 and reports within_budget, over_budget, or unknown in status."},
					Examples: []string{"gregale postgres capacity plan orders --app checkout --extra-instances 4 --pool-max 5 --json"}},
			}},
			{Name: "migration", Short: "Check, run and inspect PostgreSQL migration rehearsals", Subcommands: []cliSub{
				{Name: "init", Short: "Set up PostgreSQL rehearsal files using a ready migration binding", Flags: []cliFlag{
					{Name: "app", Short: "app with the default migration binding", Value: "SLUG", Req: true},
					{Name: "root", Short: "app source directory relative to the Git repository root (default .)", Value: "DIR"},
					{Name: "database", Short: "bound database name or ID", Value: "REF"},
					{Name: "seed-file", Short: "local SQL file with synthetic fixtures", Value: "FILE"},
					{Name: "smoke-file", Short: "local SQL file with an app-specific boolean assertion", Value: "FILE"},
					{Name: "dry-run", Short: "preview the setup (default)"},
					{Name: "apply", Short: "create the planned files in the checkout"},
				}, Notes: []string{"Requires postgres:read and access to the app. Apply creates missing files and reuses matching existing files. The JSON plan lists file actions and any missing inputs."},
					Examples: []string{"gregale postgres migration init --app checkout --root apps/checkout --dry-run --json"}},
				{Name: "preflight", Short: "Check committed PostgreSQL rehearsal inputs locally", Flags: []cliFlag{
					{Name: "base-ref", Short: "local Git ref for the deployed base commit", Value: "REF", Req: true},
					{Name: "head-ref", Short: "local Git ref for the candidate commit (default HEAD)", Value: "REF"},
					{Name: "app", Short: "app slug to include in the report", Value: "SLUG"},
					{Name: "root", Short: "app source directory relative to the Git repository root (default .)", Value: "DIR"},
				}, Notes: []string{"Reads the two local commits without executing SQL or contacting Gregale. Exits 0 for ready or skipped and 1 for blocked. JSON findings include a reason code, next action and file path when applicable."},
					Examples: []string{"gregale postgres migration check --app checkout --base-ref origin/main --head-ref HEAD --json"}},
				{Name: "run", Short: "Start a managed PostgreSQL migration rehearsal (preview)", Flags: []cliFlag{
					{Name: "app", Short: "app that owns the migration binding", Value: "SLUG", Req: true},
					{Name: "plan", Short: "SQL rehearsal plan with an explicit attempt ID", Value: "FILE", Req: true},
					{Name: "wait", Short: "wait for the verdict and exit 1 if the rehearsal fails"},
					{Name: "wait-timeout", Short: "maximum wait with --wait (default 76m)", Value: "DURATION"},
				}, Examples: []string{"gregale postgres migration run --app checkout --plan rehearsal.json --wait --json"}},
				{Name: subStatus, Short: "Read PostgreSQL migration rehearsal status", Positionals: []string{"[run-id]"}, Flags: []cliFlag{
					{Name: "app", Short: "app that owns the managed rehearsal", Value: "SLUG"},
					{Name: "pr", Short: "read the current managed rehearsal for a GitHub pull request", Value: "NUMBER"},
					{Name: "report", Short: "read a downloaded or locally generated report.json", Value: "FILE"},
					{Name: "repo", Short: "GitHub repository used to download the report (defaults to the current repository)", Value: "OWNER/REPO"},
					{Name: "base-sha", Short: "expected full base commit SHA (paired with --head-sha)", Value: "SHA"},
					{Name: "head-sha", Short: "expected full candidate commit SHA (paired with --base-sha)", Value: "SHA"},
					{Name: "require-pass", Short: "exit 1 unless retained evidence passes for the exact PR commit pair"},
					{Name: "wait", Short: "poll pending PR evidence with --require-pass"},
					{Name: "timeout", Short: "maximum wait with --wait (default 5m)", Value: "DURATION"},
				}, Notes: []string{"Use --app and --pr together without a run ID to read the current commit pair. Use --app with a run ID for managed evidence, RUN.ATTEMPT for GitHub artifacts, or --report for a local report.", "A successful read exits 0 by default. For CI, --require-pass needs --app, --pr, --base-sha and --head-sha. JSON includes readiness.passed, readiness.status and readiness.code.", "With --wait, poll only while readiness is pending. A timeout exits 3 and JSON includes wait.code=rehearsal_wait_timeout alongside the last observed status."},
					Examples: []string{"gregale postgres migration status --app checkout --pr 42 --json", "gregale postgres migration status --app checkout --pr 42 --base-sha \"$BASE_SHA\" --head-sha \"$HEAD_SHA\" --require-pass --wait --timeout 5m --json", "gregale postgres migration status 123456.1 --repo acme/orders --json"}},
			}},
			{Name: subWait, Short: "Wait until a condition holds (preview)", Positionals: []string{"<database>"}, Notes: []string{"Exits 0 when the condition holds, 1 when it is terminal and does not, 3 on timeout, 4 when not found."}, Examples: []string{"gregale postgres wait orders"}, Flags: []cliFlag{
				{Name: "for", Short: "Ready, Progressing or Degraded; TYPE or TYPE=True|False|Unknown (default Ready)", Value: "CONDITION"},
				{Name: "timeout", Short: "maximum wait (default 2m)", Value: "DURATION"},
				{Name: "poll-interval", Short: "poll interval (default 2s; 1s to 1h)", Value: "DURATION"},
			}},
			{Name: subLabel, Short: "List, set or unset a database's labels (preview)", Notes: []string{"Labels are key/value pairs with Kubernetes syntax; select databases with -l on postgres list.", "Labels are not secret."}, Examples: []string{"gregale postgres label set orders team=billing", "gregale postgres label list orders"}, Subcommands: []cliSub{
				{Name: "list", Short: "Show a database's labels", Positionals: []string{"<database>"}},
				{Name: "set", Short: "Set labels; an empty value is KEY=", Positionals: []string{"<database>", "KEY=VALUE..."}},
				{Name: "unset", Short: "Remove labels", Positionals: []string{"<database>", "KEY..."}},
			}},
			{Name: "delete", Short: "Delete a managed PostgreSQL database; it can be undone for 7 days", Positionals: []string{"<database>"}, Flags: []cliFlag{
				{Name: "purge", Short: "delete at once with its restore history; cannot be undone"},
				{Name: "yes", Short: "skip the typed confirmation (alias: --quiet)"},
			}, Notes: []string{"The database stops at once; `gregale postgres recover` brings it back until its restorable_until.", "A deleted database still counts toward the plan's database limit until it is purged."}, Examples: []string{"gregale postgres delete orders", "gregale postgres delete orders --purge"}},
			{Name: "recover", Short: "Bring back a deleted managed PostgreSQL database", Positionals: []string{"<database>"}, Notes: []string{"Works until the database's restorable_until, 7 days after the delete; a purged database is gone."}, Examples: []string{"gregale postgres recover orders"}},
			{Name: "previews", Short: "Give each PR preview environment its own database (preview)", Positionals: []string{"<database>", "empty|copy|off"},
				Flags: []cliFlag{{Name: "policy", Short: "JSON masking policy required for masked previews", Value: "FILE", Capability: "native-postgres-operations"}},
				Notes: []string{"empty: every PR preview of an app bound to the database gets its own empty database, bound with the same environment keys and access and removed with the preview. The PR's release command migrates it.",
					"copy: each PR preview environment gets a copy of the database as of its setup, kept across pushes. Code under review can read it; it needs the database's restore window.",
					"With --policy, masked mode gives each new PR a validated native PostgreSQL database. Updating the policy affects future previews only.",
					"off: previews get no database; existing preview databases go with their pull requests."},
				Examples: []string{"gregale postgres previews set orders empty", "gregale postgres previews set orders copy", "gregale postgres previews set orders masked --policy preview-policy.json"}},
			{Name: "roles", Short: "Manage custom roles your logins can SET ROLE to (preview)", Subcommands: []cliSub{
				{Name: "list", Short: "List a database's custom roles", Positionals: []string{"<database>"}},
				{Name: "create", Short: "Create or replace a NOLOGIN custom role", Positionals: []string{"<database>", "<role>"}, Flags: []cliFlag{
					{Name: "bypass-rls", Short: "the role bypasses row-level security (refused with Data API or Auth)"},
					{Name: "grant-to", Short: "access modes whose logins may SET ROLE to it (default migration,read_write)", Value: "MODES"},
					{Name: "member-of", Short: "custom roles of the database it is a member of", Value: "ROLES"},
					{Name: "default-for", Short: "access modes whose logins start every session as it: read_write, read_only (empty clears)", Value: "MODES"},
				}, Notes: []string{"Gregale creates the role; no login gets admin rights. Logins switch to it with SET ROLE, which is how tools such as Windmill use their roles.",
					"--default-for makes logins start as the role, for tools whose own connection must act as it (Windmill's windmill_admin). Poolers refuse a role set in the connection string. A login starts as at most one role.",
					"Names are lowercase letters, digits and underscores; names starting with gregale, pg_, neon and other provider prefixes are reserved. A database holds at most 16 custom roles; Hobby and above."},
					Examples: []string{"gregale postgres roles create windmill-db windmill_user", "gregale postgres roles create windmill-db windmill_admin --bypass-rls --member-of windmill_user --default-for read_write"}},
				{Name: "grant", Short: "Let more logins SET ROLE to a custom role", Positionals: []string{"<database>", "<role>"}, Flags: []cliFlag{
					{Name: "to", Short: "access modes: migration, read_write, read_only", Req: true, Value: "MODES"},
					{Name: "default", Short: "logins of these access modes also start every session as it (read_write, read_only)"},
				}, Examples: []string{"gregale postgres roles grant windmill-db windmill_user --to read_only", "gregale postgres roles grant windmill-db windmill_admin --to read_write --default"}},
				{Name: "revoke", Short: "Stop logins of access modes from using a custom role", Positionals: []string{"<database>", "<role>"}, Flags: []cliFlag{
					{Name: "from", Short: "access modes: migration, read_write, read_only", Req: true, Value: "MODES"},
				}},
				{Name: "delete", Short: "Drop a custom role; what it owns goes to the schema owner", Positionals: []string{"<database>", "<role>"}, Flags: []cliFlag{
					{Name: "yes", Short: "skip the typed confirmation"},
				}},
			}},
			{Name: "maintenance", Short: "Schedule native PostgreSQL base refreshes in a weekly UTC window", Positionals: []string{"<database>"}, Flags: []cliFlag{
				{Name: "day", Short: "UTC weekday", Value: "WEEKDAY", ClosedSet: []string{"sunday", "monday", "tuesday", "wednesday", "thursday", "friday", "saturday"}},
				{Name: "start", Short: "UTC time the window opens", Value: "HH:MM"},
				{Name: "duration", Short: "window length from 1m through 24h", Value: "DURATION"},
				{Name: "off", Short: "remove the weekly window"},
			}, Examples: []string{"gregale postgres maintenance orders --day sunday --start 02:00 --duration 1h"}},
			{Name: "auto-grow", Short: "Set a storage ceiling for automatic growth", Positionals: []string{"<database>"}, Flags: []cliFlag{
				{Name: "max-bytes", Short: "per-volume ceiling in bytes", Value: "BYTES"},
				{Name: "off", Short: "disable automatic storage growth"},
			}},
			{Name: "compute-policy", Short: "Durably switch between idle suspension and always-on compute", Positionals: []string{"<database>"}, Flags: []cliFlag{
				{Name: "scale-to-zero", Short: "true for idle suspension, false for always-on", Req: true, Value: "BOOL", ClosedSet: []string{"true", "false"}},
				{Name: "request-id", Short: "stable request UUID; reuse after uncertain responses", Req: true, Value: "UUID"},
			}},
			{Name: "compute-policy-status", Short: "Read compute policy change progress", Positionals: []string{"<database>", "<request_uuid>"}},
			{Name: "suspend-timeout", Short: "Set how long an idle scale-to-zero database stays up (1m-1h)", Positionals: []string{"<database>", "<duration|default>"},
				Examples: []string{"gregale postgres suspend-timeout set orders-db 2m", "gregale postgres suspend-timeout set orders-db default"}},
			{Name: "app-wake", Short: "Start a scale-to-zero database when an app bound to it wakes (on/off)", Positionals: []string{"<database>", "<on|off>"},
				Examples: []string{"gregale postgres app-wake set orders-db on", "gregale postgres app-wake set orders-db off"}},
			{Name: "activity", Short: "Show what kept a database awake: starts, causes and what to do", Positionals: []string{"<database>"},
				Notes:    []string{"Causes are best guesses from timing: wake-with-app, a cron, a request, an app connecting at start, a running app, or a client outside Gregale. Starts are kept 30 days."},
				Flags:    []cliFlag{{Name: "since", Short: "period: a duration such as 24h or 7d, or an RFC 3339 time (default 24h)", Value: "PERIOD"}},
				Examples: []string{"gregale postgres activity orders-db", "gregale postgres activity orders-db --since 7d"}},
			{Name: "resize", Short: "Durably resize compute; clients may disconnect", Positionals: []string{"<database>"}, Flags: []cliFlag{
				{Name: "class", Short: "target service class", Req: true, Value: "CLASS", ClosedSet: []string{"development", "burstable", "production"}},
				{Name: "request-id", Short: "stable request UUID; reuse after uncertain responses", Req: true, Value: "UUID"},
			}},
			{Name: "resize-status", Short: "Read compute resize progress", Positionals: []string{"<database>", "<request_uuid>"}},
			{Name: "backup-schedule", Short: "Schedule a daily portable backup to a private bucket", Positionals: []string{"<database>"}, Flags: []cliFlag{
				{Name: "daily-at", Short: "daily UTC time", Value: "HH:MM"},
				{Name: "bucket-app", Short: "app that owns the bucket", Value: "APP"},
				{Name: "bucket", Short: "private destination bucket name or ID", Value: "BUCKET"},
				{Name: "off", Short: "disable future runs", Bool: true},
			}, Examples: []string{"gregale postgres backup-schedule orders --daily-at 03:00 --bucket-app archive --bucket database-backups"}},
			{Name: "export", Short: "Download a portable backup of a native PostgreSQL database", Positionals: []string{"<database>"}, Flags: []cliFlag{
				{Name: "output", Short: "file to save the PostgreSQL dump", Req: true, Value: "FILE"},
				{Name: "request-id", Short: "stable request UUID to resume an export", Value: "UUID"},
			}, Examples: []string{"gregale postgres export orders --output orders.dump"}},
			{Name: "import", Short: "Restore a backup file or copy a snapshot into an empty native database", Positionals: []string{"<database>"}, Flags: []cliFlag{
				{Name: "check", Short: "check compatibility before copying", Bool: true},
				{Name: "from-file", Short: "restore a Gregale export with its companion manifest", Value: "FILE"},
				{Name: "source-env", Short: "source URL environment variable (default SOURCE_DATABASE_URL)", Value: "ENV"},
				{Name: "request-id", Short: "stable operation UUID to reuse on a retry", Value: "UUID"},
				{Name: "skip-extension", Short: "omit this source extension if compatible (repeatable)", Value: "NAME"},
			}, Examples: []string{"gregale postgres import orders --check", "gregale postgres import orders", "gregale postgres import orders-recovery --from-file orders.dump"}},
			{Name: "import-status", Short: "Read a native PostgreSQL import's progress", Positionals: []string{"<database>", "<operation_id>"}},
			{Name: "migrate", Short: "Manage a live PostgreSQL migration", Subcommands: []cliSub{
				{Name: "check", Short: "Inspect a source and empty native target", Positionals: []string{"<database>"}, Flags: []cliFlag{
					{Name: "source-env", Short: "source URL environment variable (default SOURCE_DATABASE_URL)", Value: "ENV"},
				}, Examples: []string{"gregale postgres migrate check orders"}},
				{Name: "start", Short: "Start or resume a fenced native subscriber", Positionals: []string{"<database>"}, Flags: []cliFlag{
					{Name: "request-id", Short: "stable operation UUID", Req: true, Value: "UUID"},
					{Name: "source-env", Short: "source URL environment variable (default SOURCE_DATABASE_URL)", Value: "ENV"},
				}},
				{Name: "prepare", Short: "Build supported indexes and report cutover blockers", Positionals: []string{"<database>"}, Flags: []cliFlag{
					{Name: "request-id", Short: "original migration operation UUID", Req: true, Value: "UUID"},
					{Name: "source-env", Short: "source URL environment variable (default SOURCE_DATABASE_URL)", Value: "ENV"},
				}},
				{Name: "verify", Short: "Verify durable replay after source writes pause", Positionals: []string{"<database>"}, Flags: []cliFlag{
					{Name: "request-id", Short: "original migration operation UUID", Req: true, Value: "UUID"},
					{Name: "verification-id", Short: "UUID for this continuous source write pause", Req: true, Value: "UUID"},
					{Name: "source-writes-paused", Short: "confirm source writers are paused and drained", Bool: true, Req: true},
					{Name: "source-env", Short: "source URL environment variable (default SOURCE_DATABASE_URL)", Value: "ENV"},
				}},
				{Name: "activate", Short: "Switch an app's bindings to its verified native database", Positionals: []string{"<target>"}, Flags: []cliFlag{
					{Name: "source", Short: "managed source database", Req: true, Value: "DATABASE"},
					{Name: "app", Short: "app whose managed PostgreSQL bindings move", Req: true, Value: "APP"},
					{Name: "env", Short: "environment whose managed bindings move", Value: "SCOPE"},
					{Name: "request-id", Short: "original migration operation UUID", Req: true, Value: "UUID"},
					{Name: "verification-id", Short: "verification UUID for the current write pause", Req: true, Value: "UUID"},
					{Name: "source-writes-paused", Short: "confirm source writers remain paused and drained", Bool: true, Req: true},
					{Name: "no-wait", Short: "return after recording the switch", Bool: true},
				}},
				{Name: "status", Short: "Report table copy, apply lag, and retained WAL", Positionals: []string{"<database>"}},
				{Name: "stop", Short: "Stop replication and leave the target fenced", Positionals: []string{"<database>"}, Flags: []cliFlag{
					{Name: "request-id", Short: "original migration operation UUID", Req: true, Value: "UUID"},
					{Name: "source-env", Short: "source URL environment variable (default SOURCE_DATABASE_URL)", Value: "ENV"},
				}},
			}},
			{Name: "recovery-region", Short: "Set the configured recovery region for a native PostgreSQL database", Positionals: []string{"<database>"}, Flags: []cliFlag{
				{Name: "region", Short: "configured recovery region", Value: "REGION"},
				{Name: "off", Short: "disable regional recovery", Bool: true},
			}, Examples: []string{"gregale postgres recovery-region orders --region eu-west-1"}},
			{Name: "upgrade-rehearsal", Short: "Test a PostgreSQL major upgrade on a disposable restore", Positionals: []string{"<database>"}, Flags: []cliFlag{
				{Name: "major", Short: "target PostgreSQL major version", Value: "N"},
				{Name: "request-id", Short: "UUID to reuse when retrying a start", Value: "UUID"},
				{Name: "rehearsal-id", Short: "read the status of this rehearsal", Value: "UUID"},
			}, Examples: []string{
				"gregale postgres upgrade-rehearsal orders --major 18",
				"gregale postgres upgrade-rehearsal orders --rehearsal-id REHEARSAL_UUID",
			}},
			{Name: "restore", Short: "Restore a database to a new database", Positionals: []string{"<database>"}, Flags: []cliFlag{
				{Name: "check", Short: "inspect archive coverage for the requested time", Bool: true, Capability: "native-postgres-operations"},
				{Name: "name", Short: "name for the restored database when creating a copy", Value: "NAME", RequiredWithoutCapability: "native-postgres-operations"},
				{Name: "point-in-time", Short: "RFC3339 restore timestamp", Value: "TIMESTAMP", RequiredWithoutCapability: "native-postgres-operations"},
				{Name: "region", Short: "restore in the database's configured recovery region", Value: "REGION", Capability: "native-postgres-operations"},
				{Name: "latest", Short: "with --region: use the latest verified point", Bool: true, Capability: "native-postgres-operations"},
				{Name: "switch", Short: "move this app to the copy, keeping its code", Value: "APP"},
				{Name: "env", Short: "with --switch: environment whose bindings move", Value: "SCOPE"},
				{Name: "yes", Short: "with --switch: switch without prompting", Bool: true},
				{Name: "no-wait", Short: "with --switch: return once the switch starts", Bool: true},
				{Name: "timeout", Short: "with --switch: wait deadline", Value: "DURATION"},
				{Name: "poll-interval", Short: "with --switch: poll interval", Value: "DURATION"},
			}, Notes: []string{
				"With --switch the app moves to the copy without changing its code: it stops serving while it is fenced and drained, then cold starts on the copy.",
				"Writes after the restore point stay only in the source database, which keeps every write.",
				"Follow or cancel the switch with `gregale release rollback status <app> <switch-id>`.",
			}, Examples: []string{
				"gregale postgres restore orders --name orders-before-import --point-in-time 2026-10-30T09:00:00Z",
				"gregale postgres restore orders --check --point-in-time 2026-10-30T09:00:00Z",
				"gregale postgres restore orders --region eu-west-1 --name orders-recovery --latest",
				"gregale postgres restore orders --name orders-0900 --point-in-time 2026-10-30T09:00:00Z --switch my-api",
			}},
			{Name: "restore-drill", Short: "Verify recovery with a disposable restore", Positionals: []string{"<database>"}, Flags: []cliFlag{
				{Name: "request-id", Short: "UUID to reuse when retrying a start", Value: "UUID"},
				{Name: "drill-id", Short: "read the status of this drill", Value: "UUID"},
			}},
			{Name: "restore-drill-run", Short: "Restore and check a temporary PostgreSQL copy", Positionals: []string{"<database>"}, Flags: []cliFlag{
				{Name: "point-in-time", Short: "RFC3339 restore timestamp", Req: true, Value: "TIMESTAMP"},
				{Name: "expect-table", Short: "check that this table can be read on the copy", Value: "SCHEMA.TABLE"},
				{Name: "run-id", Short: "stable run UUID to reuse after an uncertain response", Value: "UUID"},
				{Name: "wait", Short: "wait for the check and cleanup to finish", Bool: true},
				{Name: "timeout", Short: "with --wait, how long to wait (default 10m)", Value: "DURATION"},
				{Name: "poll-interval", Short: "with --wait, time between status reads (default 2s)", Value: "DURATION"},
			}, Notes: []string{"Uses a short-lived branch allowance and runs a read-only SQL check on the copy. The run continues if you stop waiting.", "Reuse the run ID with the same restore point and table check to retry safely."},
				Examples: []string{"gregale postgres drill run orders --point-in-time 2026-11-26T09:00:00Z --expect-table public.orders --wait --json"}},
			{Name: "restore-drill-status", Short: "Read PostgreSQL restore drill progress", Positionals: []string{"<database>", "<run_id>"}},
			{Name: "restore-drill-list", Short: "List restore drill attempts, newest recorded first", Positionals: []string{"<database>"}, Flags: []cliFlag{
				{Name: "limit", Short: "page size from 1 to 100 (default 20)", Value: "N"},
				{Name: "cursor", Short: "next_cursor from the previous page for this database", Value: "UUID"},
			}, Examples: []string{"gregale postgres drill list orders --json"}},
			{Name: "restore-drill-check", Short: "Check restore drill freshness for CI", Positionals: []string{"<database>"}, Flags: []cliFlag{
				{Name: "max-age", Short: "maximum age of the latest drill's successful SQL check, such as 7d", Req: true, Value: "DURATION"},
			}, Notes: []string{"Reads recorded evidence and leaves the database idle.", "Exits 0 when the latest attempt passed within the requested age limit and 1 when the gate is blocked."},
				Examples: []string{"gregale postgres drill check orders --max-age 7d --json"}},
			{Name: "restore-drill-plan", Short: "Preview restore drill eligibility and branch capacity", Positionals: []string{"<database>"}, Flags: []cliFlag{
				{Name: "point-in-time", Short: "restore point to validate (defaults to a suggested point)", Value: "RFC3339"},
				{Name: "expect-table", Short: "table the future drill should check", Value: "SCHEMA.TABLE"},
			}, Notes: []string{"Reads provider and catalog metadata and leaves the database idle.", "Read status and command_args to act on the plan."},
				Examples: []string{"gregale postgres drill plan orders --expect-table public.orders --json"}},
			{Name: "branch", Short: "Make, list and delete copy-on-write branches of a database", Notes: []string{
				"A branch is a restore: a new database that shares its source's storage until written to. `gregale postgres branch <database> <name>` is `branch create`.",
				"It counts toward the plan's database limit like any restore, and may take the one restore slot past it.",
				"With --ttl the branch's bindings are revoked and it is purged when the TTL ends; the source is never touched.",
			}, Examples: []string{
				"gregale postgres branch orders pr-42 --ttl 2h",
				"gregale postgres attach pr-42 my-api-pr-42 --env DATABASE_URL",
				"gregale postgres branch delete orders pr-42 --yes",
			}, Subcommands: []cliSub{
				{Name: "create", Short: "Branch a database from its latest point or a chosen time", Positionals: []string{"<database>", "<name>"}, Flags: []cliFlag{
					{Name: "from", Short: "live (default) or an RFC3339 time inside the source's restore range", Value: "live|TIMESTAMP"},
					{Name: "ttl", Short: "purge the branch this long after it is created, from 5m to 30d (e.g. 2h, 7d)", Value: "DURATION"},
				}},
				{Name: "masked", Short: "Copy selected data into a validated masked branch", Positionals: []string{"<database>", "<name>"}, Flags: []cliFlag{
					{Name: "policy", Short: "JSON file selecting tables, columns and masking actions", Req: true, Value: "FILE"},
					{Name: "ttl", Short: "expire the branch after this duration, from 5m to 7d (default 2h)", Value: "DURATION"},
				}},
				{Name: "list", Short: "List a database's branches", Positionals: []string{"<database>"}},
				{Name: "delete", Short: "Purge a branch; refuses databases that are not its branches", Positionals: []string{"<database>", "<name>"}, Flags: []cliFlag{
					{Name: "yes", Short: "skip the typed confirmation (alias: --quiet)"},
				}},
			}},
			{Name: "live", Short: "Enable live queries and manage the live secret (preview)", Subcommands: []cliSub{
				{Name: "status", Short: "Show whether live queries are enabled and the live secrets' key IDs", Positionals: []string{"<database>"}},
				{Name: "enable", Short: "Enable live queries and issue the live secret", Positionals: []string{"<database>"}, Flags: []cliFlag{
					{Name: "app", Short: "store the secret as an app secret on this app", Value: "APP"},
					{Name: "scope", Short: "environment scope for --app", Value: "SCOPE"},
					{Name: "env", Short: "secret name for --app (default GREGALE_LIVE_SECRET)", Value: "NAME"},
				}, Examples: []string{"gregale postgres live enable orders --app web"}},
				{Name: "rotate", Short: "Issue a new live secret; the previous one retires after the overlap", Positionals: []string{"<database>"}, Flags: []cliFlag{
					{Name: "app", Short: "store the secret as an app secret on this app", Value: "APP"},
					{Name: "scope", Short: "environment scope for --app", Value: "SCOPE"},
					{Name: "env", Short: "secret name for --app (default GREGALE_LIVE_SECRET)", Value: "NAME"},
					{Name: "overlap", Short: "how long the previous secret keeps working (default 24h, 0 revokes it at once)", Value: "DURATION"},
				}},
				{Name: "disable", Short: "Revoke every live secret and turn live queries off", Positionals: []string{"<database>"}},
			}},
			{Name: "cutover", Short: "Stage and verify a restore target without moving workloads", Subcommands: []cliSub{
				{Name: "prepare", Short: "Stage all source bindings for one app and scope", Positionals: []string{"<source>", "<target>", "<app>"}, Flags: []cliFlag{{Name: "scope", Short: "environment scope", Value: "SCOPE"}}},
				{Name: "get", Short: "Read cutover progress and SQL evidence", Positionals: []string{"<id>"}},
				{Name: "verify", Short: "Queue control-plane SQL verification", Positionals: []string{"<id>"}},
				{Name: "cancel", Short: "Revoke staged credentials and release pins", Positionals: []string{"<id>"}},
			}},
			{Name: "bindings", Short: "Manage app database bindings", Subcommands: []cliSub{
				{Name: "list", Short: "List a database's bindings", Positionals: []string{"<database>"}},
				{Name: "create", Short: "Bind a database to an app by app ID (attach takes slugs)", Positionals: []string{"<database_id>"}, Flags: []cliFlag{
					{Name: "app", Short: "app ID", Req: true, Value: "APP_ID"},
					{Name: "scope", Short: "environment scope", Req: true, Value: "SCOPE"},
					{Name: "environment-key", Short: "environment variable name", Req: true, Value: "KEY"},
					{Name: "access", Short: "credential access", Value: "MODE", ClosedSet: []string{"read_write", "read_only", "migration", "data_api", "session"}},
				}},
				{Name: "get", Short: "Show one binding", Positionals: []string{"<id>"}},
				{Name: "delete", Short: "Delete a binding", Positionals: []string{"<id>"}},
				{Name: "timeouts", Short: "Show or set native pooled binding timeout defaults", Positionals: []string{"<id>"}, Flags: []cliFlag{
					{Name: "statement", Short: "statement timeout (0 disables)", Value: "DURATION"},
					{Name: "lock", Short: "lock timeout (0 disables)", Value: "DURATION"},
					{Name: "idle-in-transaction", Short: "idle transaction timeout (0 disables)", Value: "DURATION"},
				}, Examples: []string{"gregale postgres bindings timeouts BINDING_ID --statement 5s --lock 1s --idle-in-transaction 30s"}},
				{Name: "rotate", Short: "Rotate a binding, optionally waiting for the old credential", Notes: []string{"Waits until the previous credential retires."}, Positionals: []string{"<id>"}, Flags: []cliFlag{
					{Name: "wait", Short: "wait for the previous credential to retire"},
					{Name: "wait-timeout", Short: "maximum time to wait for rotation (default 15m)", Value: "DURATION"},
					{Name: "poll-interval", Short: "status polling interval while waiting (default 1s)", Value: "DURATION"},
				}, Examples: []string{"gregale postgres bindings rotate BINDING_ID --wait"}},
			}},
			{Name: "attach", Short: "Attach a database to an app", Positionals: []string{"<database>", "<app>"}, Flags: []cliFlag{
				{Name: "scope", Short: "environment scope (defaults to linked project environment, otherwise default)", Value: "SCOPE"},
				{Name: "env", Short: "connection environment variable", Value: "KEY"},
				{Name: "access", Short: "credential access", Value: "MODE", ClosedSet: []string{"read_write", "read_only", "migration", "data_api", "session"}},
			}, Examples: []string{"gregale postgres attach orders my-api --env DATABASE_URL --access read_write"}},
			{Name: "connect", Short: "Open psql against a database through a bound app's tunnel", Notes: []string{"Reads the binding inside a task VM of the bound app and relays a local port to the database; credentials never print. Extra arguments after -- go to psql.", postgresSessionNote}, Positionals: []string{"<database>"}, Flags: []cliFlag{
				{Name: "app", Short: "bound app whose credentials to use (default: the best ready binding)", Value: "SLUG"},
				{Name: "env", Short: "binding environment key", Value: "KEY"},
				{Name: "access", Short: "binding access (default prefers read_write, then migration, then read_only)", Value: "MODE", ClosedSet: []string{"read_write", "migration", "read_only"}},
				{Name: "port", Short: "local port (default: a free port)", Value: "N"},
				{Name: "address", Short: "local address to listen on (default 127.0.0.1)", Value: "A"},
				{Name: "proxy", Short: "keep the tunnel open for another client instead of starting psql"},
				{Name: "wait-timeout", Short: "maximum time to wait for each task VM to start", Value: "D"},
			}, Examples: []string{"gregale postgres connect orders", "gregale postgres connect orders --access read_only -- -c 'select count(*) from segments'", "gregale postgres connect orders --proxy --port 5433"}},
			{Name: "query", Aliases: []string{"sql"}, Short: "Run one SQL query and print rows; read-only by default", Notes: []string{
				"Uses the same tunnel as `postgres connect` (credentials never print) and needs no local psql.",
				postgresSessionNote,
				"Read-only by default: one statement in a READ ONLY transaction that is always rolled back, on a read_only binding when there is one.",
				"--write runs the text as a script on a writable binding; it commits. To try a destructive change first, run it on a copy-on-write branch: `gregale postgres branch <database> <name> --ttl 2h`.",
				"--json prints typed rows: numbers, booleans and json stay typed; NULL is null; other values are PostgreSQL text.",
			}, Positionals: []string{"<database>", "[<query>]"}, Flags: []cliFlag{
				{Name: "file", Short: "read the query from PATH, or - for stdin", Value: "PATH"},
				{Name: "write", Short: "allow writes and several statements (commits)"},
				{Name: "read-only", Short: "refuse writes (the default)"},
				{Name: "max-rows", Short: "rows kept per result, 1..10000 (default 500)", Value: "N"},
				{Name: "timeout", Short: "statement timeout (default 30s)", Value: "D"},
				{Name: "app", Short: "bound app whose credentials to use (default: the best ready binding)", Value: "SLUG"},
				{Name: "env", Short: "binding environment key", Value: "KEY"},
				{Name: "access", Short: "binding access (default prefers read_only for reads, read_write for --write)", Value: "MODE", ClosedSet: []string{"read_only", "session", "read_write", "migration"}},
				{Name: "wait-timeout", Short: "maximum time to wait for each task VM to start", Value: "D"},
			}, Examples: []string{
				"gregale postgres sql orders \"select status, count(*) from orders group by 1\"",
				"gregale postgres sql orders --file audit.sql --json",
				"gregale postgres sql orders --write \"update orders set status = 'void' where id = 42\"",
			}},
		},
	},
	{
		Name:    "ps",
		DocSlug: "ps",
		Short:   "Show an app's live instances and their state",
		Flags: []cliFlag{
			{Name: "all", Short: "include the newest 100 retained history rows (parked rows expire after 30d by default)"},
		},
		Positionals: []string{"[<slug>]"},
	},
	{
		Name:    "queue",
		DocSlug: "queue",
		Short:   "Inspect queues and manage queue bindings",
		Subcommands: []cliSub{
			{Name: "tail", Short: "Tail the wake queue", Positionals: []string{"<slug>"}, Flags: []cliFlag{{Name: "app", Short: appSlugFlagUsage, Value: "SLUG"}}},
			{Name: "send", Short: "Enqueue a wake request", Positionals: []string{"<slug>"}, Flags: []cliFlag{
				{Name: "app", Short: appSlugFlagUsage, Value: "SLUG"},
				{Name: "payload", Short: "JSON payload (inline | @file | -)", Value: "J"},
				{Name: "queue-name", Short: "logical queue name", Value: "QUEUE"},
				{Name: "environment", Short: "registered project environment with an enabled queue binding", Value: "ENV"},
				{Name: "work-policy", Short: "named work policy for an unnamed queue", Value: "NAME"},
				{Name: "work-key", Short: "JSON scalar identifying related work", Value: "JSON"},
				{Name: "work-fairness-key", Short: "JSON scalar shared by related work keys", Value: "JSON"},
			}},
			{Name: "receive", Short: "Wait for the next processed message's result", Notes: []string{"Pending messages go to the app, not here."}, Positionals: []string{"<slug>"}, Flags: []cliFlag{{Name: "app", Short: appSlugFlagUsage, Value: "SLUG"}}},
			{Name: "state", Short: "Show queue state", Positionals: []string{"<slug>"}, Flags: []cliFlag{{Name: "app", Short: appSlugFlagUsage, Value: "SLUG"}}},
			{Name: statusLiteral, Short: "Show queue depth, scaling, bindings, and liveness", Positionals: []string{"<slug>"}, Flags: []cliFlag{{Name: "app", Short: appSlugFlagUsage, Value: "SLUG"}}},
			{Name: "peek", Short: "Peek at the next wake", Positionals: []string{"<slug>"}, Flags: []cliFlag{
				{Name: "app", Short: appSlugFlagUsage, Value: "SLUG"},
				{Name: "limit", Short: "page size (1..100, default 50)", Value: "N"},
				{Name: "cursor", Short: "opaque continuation cursor", Value: "CURSOR"},
				{Name: "before", Short: "alias for --cursor", Value: "CURSOR"},
				{Name: "all", Short: "walk every page using --limit and --cursor"},
			}},
			{Name: "dead-letter", Short: "Inspect the dead-letter queue", Positionals: []string{"<slug>"}, Flags: []cliFlag{
				{Name: "app", Short: appSlugFlagUsage, Value: "SLUG"},
				{Name: "limit", Short: "page size (1..100, default 50)", Value: "N"},
				{Name: "cursor", Short: "opaque continuation cursor", Value: "CURSOR"},
				{Name: "before", Short: "alias for --cursor", Value: "CURSOR"},
				{Name: "all", Short: "walk every page using --limit and --cursor"},
			}},
			{Name: "ack", Short: "Acknowledge a processed message's result", Notes: []string{"Refused for a message that is still pending."}, Positionals: []string{"<slug>", "<row-id>"}, Flags: []cliFlag{{Name: "app", Short: appSlugFlagUsage, Value: "SLUG"}}},
			{Name: "setup", Short: "Configure a simple push workload with queue-depth scaling", Positionals: []string{"<slug>"}, Flags: []cliFlag{
				{Name: "queue-name", Short: "logical queue name", Value: "QUEUE"},
				{Name: "target-depth", Short: "messages per worker before scaling out", Value: "N"},
				{Name: "max-concurrency", Short: "maximum concurrent deliveries across the worker pool (default: keep the current value; 10 for a new binding)", Value: "N"},
				{Name: "max-attempts", Short: "maximum delivery attempts (0 uses the plan default)", Value: "N"},
				{Name: "retry-base-seconds", Short: "base retry delay in seconds", Value: "N"},
				{Name: "retry-max-seconds", Short: "maximum retry delay in seconds", Value: "N"},
				{Name: "retry-jitter-seconds", Short: "retry jitter in seconds (0..1)", Value: "N"},
				{Name: "force", Short: "replace an existing default binding on another queue"},
			}},
			{Name: "bindings", Short: "Manage queue bindings", Subcommands: []cliSub{
				{Name: "list", Short: "List app queue bindings", Positionals: []string{"<slug>"}, Flags: []cliFlag{
					{Name: "include-retired", Short: "include retained binding UUIDs for reviewed recovery"},
				}},
				{Name: "create", Short: "Bind the app to a queue", Positionals: []string{"<slug>"}, Flags: []cliFlag{
					{Name: "name", Short: "binding name", Value: "NAME", Req: true},
					{Name: "queue-name", Short: "queue to bind", Value: "QUEUE", Req: true},
					{Name: "mode", Short: "delivery mode", Value: "MODE", ClosedSet: []string{"pull", "push"}},
					{Name: "workload-class", Short: "consumer workload class", Value: "CLASS", ClosedSet: []string{"worker", "job", "http"}},
					{Name: "max-concurrency", Short: "maximum concurrent deliveries", Value: "N"},
				}},
				{Name: "update", Short: "Update a queue binding", Positionals: []string{"<slug>", "<binding-id>"}, Flags: []cliFlag{
					{Name: "queue-name", Short: "queue to bind", Value: "QUEUE"},
					{Name: "mode", Short: "delivery mode", Value: "MODE", ClosedSet: []string{"pull", "push"}},
					{Name: "workload-class", Short: "consumer workload class", Value: "CLASS", ClosedSet: []string{"worker", "job", "http"}},
					{Name: "max-concurrency", Short: "maximum concurrent deliveries", Value: "N"},
					{Name: "enabled", Short: "turn delivery on or off", Value: "BOOL", ClosedSet: []string{"true", "false"}},
				}},
				{Name: "rm", Short: "Retire a queue binding", Positionals: []string{"<slug>", "<binding-id>"}},
			}},
		},
	},
	{
		Name:    "dlq",
		DocSlug: "dlq",
		Short:   "Inspect, replay or purge events that failed delivery",
		Subcommands: []cliSub{
			{Name: "list", Short: "List an app's dead letters from every source", Notes: []string{"--source and --trigger filter each page; when a filtered page is empty, later pages may still match."}, Examples: []string{"gregale dlq list my-api", "gregale dlq list my-api --source trigger", "gregale dlq list my-api --trigger <trigger-id>"}, Positionals: []string{"<app>"}, Flags: []cliFlag{
				{Name: "limit", Short: "max events (1..200)", Value: "N"},
				{Name: "before", Short: "pagination cursor", Value: "ID"},
				{Name: "source", Short: "only this source", Value: "SOURCE", ClosedSet: []string{"invocation", "trigger", "webhook"}},
				{Name: "trigger", Short: "only dead letters from this trigger", Value: "ID"},
				{Name: "unreplayed", Short: "hide events already replayed (by dlq replay or webhook retry)", Bool: true},
			}},
			{Name: "inspect", Short: "Inspect one dead-letter event", Positionals: []string{"<app>", "<event-id>"}},
			{Name: "replay", Short: "Replay one event, or all of them", Notes: []string{"Use --all for every event."}, Positionals: []string{"<app>", "[<event-id>]"}, Flags: []cliFlag{
				{Name: "all", Short: "replay pending events"},
				{Name: "limit", Short: "maximum events (1..200)", Value: "N"},
			}},
			{Name: "purge", Short: "Purge one event, or all of them", Notes: []string{"Use --all for every event."}, Positionals: []string{"<app>", "[<event-id>]"}, Flags: []cliFlag{
				{Name: "all", Short: "purge all events (asks for typed confirmation)"},
				{Name: "yes", Short: "skip the --all confirmation (for scripts)", Bool: true},
				{Name: "limit", Short: "page size (1..200)", Value: "N"},
			}},
		},
		Positionals: []string{"<app>", "[<event-id>]"},
	},
	{
		Name:    "registry",
		DocSlug: "registry",
		Short:   "Manage private registry credentials and deploy published images",
		Subcommands: []cliSub{
			{Name: "published", Short: "Deploy an image after CI publishes its immutable digest", Flags: []cliFlag{
				{Name: "app", Short: "app slug", Req: true, Value: "slug"},
				{Name: "image", Short: "published digest-pinned image reference", Req: true, Value: "REF"},
				{Name: "scope", Short: "deployment scope", Value: "SLUG"},
				{Name: "environment", Short: "registered project environment", Value: "SLUG"},
				{Name: "wait", Short: "wait for the image deployment"},
				{Name: "timeout", Short: "deployment wait timeout", Value: "DURATION"},
			}},
			{Name: "list", Short: "List registry credentials", Flags: []cliFlag{
				{Name: "app", Short: "app slug (or --project)", Value: "slug"},
				{Name: "project", Short: "project slug: credentials every app of the project pulls with when it holds none for the host", Value: "slug"},
			}},
			{Name: "set", Short: "Set a registry credential on an app or a project", Notes: []string{
				"A project credential serves every app of the project, including the apps its next deploy creates, for the hosts an app holds no credential of its own for.",
			}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (or --project)", Value: "slug"},
				{Name: "project", Short: "project slug: credentials every app of the project pulls with when it holds none for the host", Value: "slug"},
				{Name: "registry", Short: "registry host", Req: true, Value: "host"},
				{Name: "user", Short: "registry username (required unless --docker-config)", Value: "user"},
				{Name: "password-stdin", Short: "read the registry password/token from stdin"},
				{Name: "docker-config", Short: "copy the credential `docker login` stored for --registry from this config.json or its directory, including credential helpers", Value: "PATH"},
			}},
			{Name: "rm", Short: "Remove a registry credential", Flags: []cliFlag{
				{Name: "app", Short: "app slug (or --project)", Value: "slug"},
				{Name: "project", Short: "project slug", Value: "slug"},
				{Name: "registry", Short: "registry host", Req: true, Value: "host"},
			}},
		},
	},
	{
		Name:    "realtime",
		DocSlug: "realtime",
		Short:   "Manage realtime endpoints, policies, connections, channels, and auth",
		Subcommands: []cliSub{
			{Name: "list", Short: "List managed realtime endpoints", Positionals: []string{"[<app>]"}},
			{Name: "usage", Short: "Show open connections against the fair-use limit and usage", Notes: []string{"Includes recent hourly usage."}, Flags: []cliFlag{
				{Name: "hours", Short: "UTC hours of usage to show (1-744, default 24)", Value: "N"},
			}},
			{Name: "get", Short: "Show one endpoint and safe auth-rotation status", Positionals: []string{"<app>", "<endpoint-id>"}},
			{Name: "create", Short: "Create a managed realtime endpoint", Positionals: []string{"<slug>"}, Flags: []cliFlag{
				{Name: "callback-url", Short: "application callback URL", Req: true, Value: "URL"},
				{Name: "callback-auth-token-stdin", Short: "read the callback bearer token from stdin (this or --callback-auth-token is required)"},
				{Name: "callback-auth-token", Short: "callback bearer token your app verifies (prefer --callback-auth-token-stdin)", Value: "TOKEN"},
				{Name: "connect-path", Short: "callback path for connect events", Value: "PATH"},
				{Name: "message-path", Short: "callback path for message events", Value: "PATH"},
				{Name: "disconnect-path", Short: "callback path for disconnect events", Value: "PATH"},
				{Name: "auth-mode", Short: "client auth mode", Value: "MODE", ClosedSet: []string{"none", "static_bearer", "oidc_jwt"}},
				{Name: "auth-token-stdin", Short: "read the client static bearer token from stdin"},
				{Name: "auth-token", Short: "client static bearer token (prefer --auth-token-stdin)", Value: "TOKEN"},
				{Name: "auth-issuer", Short: "OIDC issuer URL", Value: "URL"},
				{Name: "auth-jwks-url", Short: "OIDC JWKS URL", Value: "URL"},
				{Name: "auth", Short: "Auth app that verifies clients and authorizes channels; replaces the callback and auth flags", Value: "AUTH_APP", Unreleased: true},
				{Name: "auth-audience", Short: "OIDC audience (repeatable)", Value: "AUDIENCE", Repeatable: true},
				{Name: "auth-algorithm", Short: "OIDC signing algorithm, required for oidc_jwt (repeatable)", Value: "ALG", Repeatable: true},
				{Name: "auth-claim", Short: "required OIDC claim as KEY=VALUE (repeatable)", Value: "KEY=VALUE", Repeatable: true},
				{Name: "allowed-origin", Short: "exact browser origin (repeatable)", Value: "ORIGIN", Repeatable: true},
				{Name: "max-connections", Short: "per-endpoint connection cap (0 inherits the default)", Value: "N"},
				{Name: "max-message-bytes", Short: "decoded message size cap (0 inherits the default)", Value: "N"},
				{Name: "max-connection-age-seconds", Short: "connection age cap (0 inherits the default)", Value: "SECONDS"},
				{Name: "enabled", Short: "create enabled or disabled", Bool: true, ClosedSet: []string{"true", "false"}},
			}},
			{Name: "update", Short: "Update endpoint callback, auth, or connection policy", Positionals: []string{"<app>", "<endpoint-id>"}, Flags: []cliFlag{
				{Name: "callback-url", Short: "new application callback URL", Value: "URL"},
				{Name: "callback-auth-token-stdin", Short: "read replacement callback bearer token from stdin"},
				{Name: "callback-auth-token", Short: "replacement callback bearer token (prefer --callback-auth-token-stdin)", Value: "TOKEN"},
				{Name: "connect-path", Short: "new callback path for connect events", Value: "PATH"},
				{Name: "message-path", Short: "new callback path for message events", Value: "PATH"},
				{Name: "disconnect-path", Short: "new callback path for disconnect events", Value: "PATH"},
				{Name: "auth-token-stdin", Short: "read replacement client bearer token from stdin"},
				{Name: "auth-token", Short: "new client static bearer token (prefer --auth-token-stdin)", Value: "TOKEN"},
				{Name: "auth-mode", Short: "new client auth mode", Value: "MODE", ClosedSet: []string{"none", "static_bearer", "oidc_jwt"}},
				{Name: "auth-issuer", Short: "new OIDC issuer URL", Value: "URL"},
				{Name: "auth-jwks-url", Short: "new OIDC JWKS URL", Value: "URL"},
				{Name: "auth-audience", Short: "replace OIDC audiences (repeatable)", Value: "AUDIENCE", Repeatable: true},
				{Name: "auth-algorithm", Short: "replace OIDC signing algorithms (repeatable)", Value: "ALG", Repeatable: true},
				{Name: "auth-claim", Short: "set required OIDC claim as KEY=VALUE (repeatable)", Value: "KEY=VALUE", Repeatable: true},
				{Name: "clear-auth-claims", Short: "remove all required OIDC claims"},
				{Name: "allowed-origin", Short: "replace exact browser origins (repeatable)", Value: "ORIGIN", Repeatable: true},
				{Name: "clear-allowed-origins", Short: "remove the browser-origin allowlist"},
				{Name: "max-connections", Short: "new per-endpoint connection cap", Value: "N"},
				{Name: "max-message-bytes", Short: "new decoded message size cap", Value: "N"},
				{Name: "max-connection-age-seconds", Short: "new connection age cap", Value: "SECONDS"},
				{Name: "enable", Short: "enable the endpoint"},
				{Name: "disable", Short: "disable the endpoint"},
				{Name: "enabled", Short: "--enabled or --enabled=false, as on create", Bool: true, ClosedSet: []string{"true", "false"}},
			}},
			{Name: "delete", Short: "Delete a managed realtime endpoint", Positionals: []string{"<app>", "<endpoint-id>"}, Flags: []cliFlag{{Name: "yes", Short: "confirm the deletion", Req: true, Bool: true}}, FlagsAfterPositionals: true},
			{Name: "connections", Short: "List live connections for an endpoint", Positionals: []string{"<app>", "<endpoint-id>"}, Flags: []cliFlag{
				{Name: "channel", Short: "only connections subscribed to this channel", Value: "CHANNEL"},
				{Name: "principal", Short: "only connections for this authenticated principal", Value: "PRINCIPAL"},
				{Name: "limit", Short: "maximum connections to return (1-1000)", Value: "N"},
				{Name: "cursor", Short: "continue from a previous response's next_cursor", Value: "TOKEN"},
			}},
			{Name: "occupancy", Short: "Count subscribers and presence members on channels", Positionals: []string{"<app>", "<endpoint-id>", "<channel>..."}},
			{Name: "drain", Short: "Close a bounded, filtered set of live connections", Positionals: []string{"<app>", "<endpoint-id>"}, Flags: []cliFlag{
				{Name: "reason", Short: "required audit reason", Req: true, Value: "TEXT"},
				{Name: "channel", Short: "only connections subscribed to this channel", Value: "CHANNEL"},
				{Name: "principal", Short: "only connections for this principal", Value: "PRINCIPAL"},
				{Name: "connection-id", Short: "select a specific connection; repeat up to 100 times", Value: "ID"},
				{Name: "limit", Short: "maximum connections to select (1-1000)", Value: "N"},
				{Name: "dry-run", Short: "preview without closing connections"},
				{Name: "allow-partial", Short: "allow the reachable subset when nodes are unavailable"},
				{Name: "wait", Short: "wait for the drain to reach a terminal state"},
				{Name: "timeout", Short: "maximum time to wait with --wait", Value: "DURATION"},
			}},
			{Name: "drain-status", Short: "Show or wait for a durable realtime drain", Positionals: []string{"<app>", "<endpoint-id>", "<operation-id>"}, Flags: []cliFlag{
				{Name: "wait", Short: "wait for the drain to reach a terminal state"},
				{Name: "timeout", Short: "maximum time to wait with --wait", Value: "DURATION"},
			}},
			{Name: "send", Short: "Send a message to one live connection", Positionals: []string{"<app>", "<endpoint-id>", "<connection-id>"}, Flags: []cliFlag{{Name: "data", Short: "message text (or --data-stdin)", Value: "DATA"}, {Name: "data-stdin", Short: "read the message from stdin"}, {Name: "binary", Short: "send as a binary frame"}}},
			{Name: "send-principal", Short: "Send a message to every connection of one principal", Positionals: []string{"<app>", "<endpoint-id>"}, Flags: []cliFlag{
				{Name: "principal", Short: "verified OIDC principal to target", Value: "ID", Req: true},
				{Name: "data", Short: "UTF-8 message text (or --data-stdin)", Value: "DATA"},
				{Name: "data-stdin", Short: "read the message bytes from stdin", Bool: true},
				{Name: "binary", Short: "send as a binary frame", Bool: true},
				{Name: "delivery", Short: "live, or retained in the principal's durable inbox", Value: "MODE", ClosedSet: []string{"live", "retained"}},
				{Name: "message-id", Short: "stable message ID; required with --receipt or --delivery retained", Value: "ID"},
				{Name: "receipt", Short: "track client acknowledgements for one hour (live only)", Bool: true},
				{Name: "fallback-after-seconds", Short: "request push or webhook fallback after N unacknowledged seconds (retained only)", Value: "N"},
				{Name: "notification-category", Short: "push preference category (default notifications)", Value: "NAME"},
				{Name: "notification-group", Short: "stable conversation, job or project group key", Value: "KEY"},
				{Name: "notification-group-label", Short: "group name shown in summaries", Value: "LABEL"},
				{Name: "notification-priority", Short: "push priority", Value: "PRIORITY", ClosedSet: []string{"low", "normal", "urgent"}},
				{Name: "notification-ttl-seconds", Short: "push lifetime, at most 259200 seconds", Value: "N"},
				{Name: "notification-collapse-key", Short: "replace queued alerts that share this key", Value: "KEY"},
				{Name: "notification-not-before", Short: "earliest push delivery, RFC3339, at most 48 hours ahead", Value: "TIME"},
			}},
			{Name: "edit-message", Short: "Replace a retained message's payload", Positionals: []string{"<app>", "<endpoint-id>"}, Flags: []cliFlag{
				{Name: "channel", Short: "retained channel (or --principal)", Value: "CHANNEL"},
				{Name: "principal", Short: "principal inbox (or --channel)", Value: "ID"},
				{Name: "message-id", Short: "stable publisher message ID", Value: "ID", Req: true},
				{Name: "expected-version", Short: "current message version", Value: "N", Req: true},
				{Name: "data", Short: "replacement payload (or --data-stdin)", Value: "DATA"},
				{Name: "data-stdin", Short: "read the replacement bytes from stdin", Bool: true},
				{Name: "binary", Short: "the replacement is binary", Bool: true},
			}},
			{Name: "delete-message", Short: "Delete a retained message", Positionals: []string{"<app>", "<endpoint-id>"}, Flags: []cliFlag{
				{Name: "channel", Short: "retained channel (or --principal)", Value: "CHANNEL"},
				{Name: "principal", Short: "principal inbox (or --channel)", Value: "ID"},
				{Name: "message-id", Short: "stable publisher message ID", Value: "ID", Req: true},
				{Name: "expected-version", Short: "current message version", Value: "N", Req: true},
			}},
			{Name: "receipt", Short: "Show client acknowledgements for one sent message", Positionals: []string{"<app>", "<endpoint-id>", "<message-id>"}},
			{Name: "inbox", Short: "Read a principal's retained inbox", Positionals: []string{"<app>", "<endpoint-id>"}, Flags: []cliFlag{
				{Name: "principal", Short: "verified OIDC principal to inspect", Value: "ID", Req: true},
				{Name: "consumer", Short: "device checkpoint to inspect", Value: "DEVICE"},
				{Name: "after", Short: "read after this sequence (default: the device checkpoint or zero)", Value: "SEQUENCE"},
				{Name: "limit", Short: "messages to read, 1-100", Value: "N"},
			}},
			{Name: "read-progress", Short: "Show how far a principal has read", Positionals: []string{"<app>", "<endpoint-id>"}, Flags: []cliFlag{
				{Name: "principal", Short: "verified principal", Value: "ID", Req: true},
				{Name: "channel", Short: "channel; omit for the principal inbox", Value: "CHANNEL"},
			}},
			{Name: "mark-read", Short: "Mark messages read through a sequence", Positionals: []string{"<app>", "<endpoint-id>"}, Flags: []cliFlag{
				{Name: "principal", Short: "verified principal", Value: "ID", Req: true},
				{Name: "channel", Short: "channel; omit for the principal inbox", Value: "CHANNEL"},
				{Name: "sequence", Short: "mark seen through this sequence", Value: "N", Req: true},
			}},
			{Name: "push", Short: "Configure push providers, devices and preferences", Subcommands: []cliSub{
				{Name: "providers", Short: "List configured push providers", Positionals: []string{"<app>", "<endpoint-id>"}},
				{Name: "configure", Short: "Set one push provider's configuration from JSON", Positionals: []string{"<app>", "<endpoint-id>"}, Flags: []cliFlag{
					{Name: "provider", Short: "push provider", Value: "PROVIDER", Req: true, ClosedSet: []string{"fcm", "apns", "webpush"}},
					{Name: "file", Short: "request JSON file (default: stdin)", Value: "PATH"},
					{Name: "enabled", Short: "enable or disable the provider (default true)", Bool: true, ClosedSet: []string{"true", "false"}},
				}},
				{Name: "devices", Short: "List a principal's registered devices", Positionals: []string{"<app>", "<endpoint-id>"}, Flags: []cliFlag{{Name: "principal", Short: "verified principal", Value: "ID", Req: true}}},
				{Name: "register", Short: "Register a principal's device from JSON", Positionals: []string{"<app>", "<endpoint-id>"}, Flags: []cliFlag{{Name: "principal", Short: "verified principal", Value: "ID", Req: true}, {Name: "device", Short: "stable device name", Value: "NAME", Req: true}, {Name: "file", Short: "request JSON file (default: stdin)", Value: "PATH"}}},
				{Name: "unregister", Short: "Remove a principal's registered device", Positionals: []string{"<app>", "<endpoint-id>"}, Flags: []cliFlag{{Name: "principal", Short: "verified principal", Value: "ID", Req: true}, {Name: "device", Short: "stable device name", Value: "NAME", Req: true}}},
				{Name: "deliveries", Short: "List recent push deliveries for a principal", Positionals: []string{"<app>", "<endpoint-id>"}, Flags: []cliFlag{{Name: "principal", Short: "verified principal", Value: "ID", Req: true}}},
				{Name: "preferences", Short: "Show a principal's notification preferences", Positionals: []string{"<app>", "<endpoint-id>"}, Flags: []cliFlag{{Name: "principal", Short: "verified principal", Value: "ID", Req: true}}},
				{Name: "set-preferences", Short: "Replace a principal's notification preferences from JSON", Positionals: []string{"<app>", "<endpoint-id>"}, Flags: []cliFlag{{Name: "principal", Short: "verified principal", Value: "ID", Req: true}, {Name: "file", Short: "request JSON file (default: stdin)", Value: "PATH"}}},
			}},
			{Name: "close", Short: "Close one live connection", Positionals: []string{"<app>", "<endpoint-id>", "<connection-id>"}, Flags: []cliFlag{{Name: "reason", Short: "close reason", Value: "TEXT"}}},
			{Name: "subscribe", Short: "Subscribe one live connection to a channel", Positionals: []string{"<app>", "<endpoint-id>", "<connection-id>", "<channel>"}},
			{Name: "unsubscribe", Short: "Remove one live connection from a channel", Positionals: []string{"<app>", "<endpoint-id>", "<connection-id>", "<channel>"}},
			{Name: "publish", Short: "Publish a message to a channel", Positionals: []string{"<app>", "<endpoint-id>", "<channel>"}, Flags: []cliFlag{
				{Name: "data", Short: "message text (or --data-stdin)", Value: "DATA"},
				{Name: "data-stdin", Short: "read the message from stdin"},
				{Name: "binary", Short: "send as a binary frame"},
				{Name: "delivery", Short: "live by default or preview-only retained (up to 4 KiB)", Value: "MODE", ClosedSet: []string{"live", "retained"}},
				{Name: "idempotency-key", Short: "stable retry key; required for retained delivery", Value: "KEY"},
			}},
			{Name: "auth", Short: "Rotate, finalize, or inspect static bearer auth", Subcommands: []cliSub{
				{Name: "rotate", Short: "Stage a new bearer token; the old one stays valid for the grace period", Positionals: []string{"<app>", "<endpoint-id>"}, Flags: []cliFlag{
					{Name: "token-stdin", Short: "read the new token from stdin"},
					{Name: "token", Short: "new token (prefer --token-stdin)", Value: "TOKEN"},
					{Name: "grace-period", Short: "seconds the previous token stays valid", Value: "SECONDS"},
				}},
				{Name: "finalize", Short: "Retire the previous bearer token now", Positionals: []string{"<app>", "<endpoint-id>"}},
				{Name: "status", Short: "Show bearer token rotation state", Positionals: []string{"<app>", "<endpoint-id>"}},
			}},
		},
	},
	{
		Name:        "rollback",
		DocSlug:     "rollback",
		Short:       "Restore a previous deployment, or check an exact historical rollback",
		Examples:    []string{"gregale rollback my-api --interactive", "gregale rollback my-api", "gregale rollback my-api --to v41", "gregale rollback --app my-api --to v41", "gregale rollback my-api --to v41 --expected-current v42 --wait", "gregale rollback my-api --to v41 --restore-databases"},
		Positionals: []string{"<slug>"},
		Flags: []cliFlag{
			{Name: "app", Short: "app slug (same as the <slug> positional)", Value: "SLUG"},
			{Name: "interactive", Short: "choose and review a historical release, confirm, and follow rollback progress", Bool: true},
			{Name: "to", Short: "target deployment id or vN revision (e.g. v41)", Value: "deployment_id|vN"},
			{Name: "expected-current", Short: "exact completed serving deployment; requires --to", Value: "deployment_id|vN"},
			{Name: "reason", Short: "one-line reason of at most 256 bytes; requires --expected-current", Value: "TEXT"},
			{Name: "acknowledge-releases", Short: "roll back even though release commands ran after the target last served; rollback does not undo them", Bool: true},
			{Name: "restore-databases", Short: "also restore the managed database the crossed releases migrated, and move the app to that copy; the app pauses while it switches", Bool: true},
			{Name: "wait", Short: "wait until the rollback completes (default for a plain rollback; a checked rollback waits only with this flag)"},
			{Name: "no-wait", Short: "return once a plain rollback is requested instead of waiting for the previous release to serve"},
			{Name: "timeout", Short: "wait deadline (default 10m)", Value: "duration"},
			{Name: "poll-interval", Short: "poll interval (default 2s)", Value: "duration"},
			{Name: "json", Short: "machine-readable output"},
		},
		Subcommands: []cliSub{{Name: "status", Short: "Read an exact rollback operation", Notes: []string{"Waiting never submits another rollback.", "With a switch ID in place of --operation, it shows a rollback that restores the database (`gregale rollback status <slug> <switch-id>`)."}, Positionals: []string{"<slug>"}, Flags: []cliFlag{
			{Name: "operation", Short: "accepted rollback operation UUID", Value: "UUID"},
			{Name: "wait", Short: "wait for completion with a committed audit receipt"},
			{Name: "timeout", Short: "wait deadline (default 10m)", Value: "duration"},
			{Name: "poll-interval", Short: "poll interval (default 2s)", Value: "duration"},
			{Name: "json", Short: "print the operation receipt"},
		}},
			{Name: "switches", Short: "List rollbacks that restored or are restoring the database", Positionals: []string{"<slug>"}, Flags: []cliFlag{
				{Name: "migration", Short: "list native PostgreSQL migration switches", Bool: true, Capability: "native-postgres-operations"},
				{Name: "json", Short: "machine-readable output"},
			}},
			{Name: "switch", Short: "Show, follow or cancel a rollback that restores the database",
				Notes:       []string{"A switch can be cancelled until it starts switching the release and the bindings.", "With --operation UUID in place of a switch ID, it reads a rollback operation, as `gregale rollback status` does."},
				Positionals: []string{"<slug>", "<switch-id>"},
				Examples:    []string{"gregale release rollback status my-api 6f1c2b0e-7d2a-4f7e-9a51-3c8d2f0b9e41 --wait"},
				Flags: []cliFlag{
					{Name: "cancel", Short: "cancel the switch; the app keeps its current release and database", Bool: true},
					{Name: "wait", Short: "follow the switch until it ends", Bool: true},
					{Name: "timeout", Short: "wait deadline (default 60m)", Value: "duration"},
					{Name: "poll-interval", Short: "poll interval (default 2s)", Value: "duration"},
					{Name: "operation", Short: "read this rollback operation instead of a switch", Value: "UUID"},
					{Name: "migration", Short: "show or cancel a native PostgreSQL migration switch", Bool: true, Capability: "native-postgres-operations"},
					{Name: "json", Short: "machine-readable output"},
				}}},
	},
	{
		// SAFE-RELEASES-R (issue #976 / ADR-122): the
		// operator manual-recovery escape hatch — see
		// cmd/gregale/commands_rollouts.go. The CLI
		// subcommand `gregale rollouts recover <slug>` is
		// the canonical caller; the route is mounted at
		// POST /v1/apps/{slug}/rollouts/recover (apid).
		Name:     "rollouts",
		DocSlug:  "rollouts",
		Short:    "Recover a stuck rollout by hand (operator escape hatch)",
		Audience: cliAudienceOperator,
		Subcommands: []cliSub{
			{Name: "recover", Short: "Advance, promote or abort a stuck rollout manually", Notes: []string{"Operator escape hatch."}},
			{Name: "status", Short: "Inspect an exact rollout and optionally wait for handoff completion", Flags: []cliFlag{{Name: "deployment", Value: "ID|vN", Req: true, Short: "exact deployment"}, {Name: "wait", Short: "wait for completion"}, {Name: "timeout", Value: "duration", Short: "wait deadline (default 10m)"}, {Name: "poll-interval", Value: "duration", Short: "poll interval (default 2s)"}}},
		},
		Positionals: []string{"<slug>"},
		Flags: []cliFlag{
			{Name: "action", Short: "recover action", ClosedSet: []string{"advance", "promote", "abort"}, Req: true},
			{Name: "reason", Short: "operator-supplied reason (logged to deployment_audit)", Value: "text"},
			{Name: "expected-step", Short: "observed canary step; refuse if the canary moved (advance, promote)", Value: "N"},
			{Name: "deployment", Short: "exact deployment for abort", Value: "ID|vN"},
			{Name: "expected-predecessor", Short: "exact retained predecessor to restore (requires --deployment)", Value: "ID|vN"},
		},
	},
	{
		Name:    "projects",
		DocSlug: "projects",
		Short:   "Inspect and recover repository projects",
		Subcommands: []cliSub{
			{Name: "list", Short: "List projects in this account"},
			{Name: "info", Short: "Show a project and its workloads", Positionals: []string{"<slug>"}},
			{Name: "environments", Aliases: []string{"envs"}, Short: "Manage project environments, releases and promotions", Notes: []string{"Qualify binds probes to release, config and secret revisions."}, Subcommands: []cliSub{
				{Name: "list", Aliases: []string{"ls"}, Short: "List environments", Positionals: []string{"<project-slug>"}},
				{Name: "create", Short: "Create or clone an environment", Positionals: []string{"<project-slug>", "<environment-slug>"}, Flags: []cliFlag{
					{Name: "from", Short: "source environment to clone", Value: "ENV"},
					{Name: "protected", Short: "protect the environment from promotion", Bool: true},
					{Name: "share-resources", Short: "explicitly share managed database and object-storage data", Bool: true},
				}},
				{Name: "delete", Short: "Delete a non-production environment", Positionals: []string{"<project-slug>", "<environment-slug>"}, Flags: []cliFlag{{Name: "yes", Bool: true, Short: "delete, stopping and removing the environment's deployments; without it the command lists what would go"}}},
				{Name: "branch", Short: "Branch an environment; workloads start on first request", Notes: []string{
					"Deleted at its TTL or with `environment delete`.",
					"`--status`, `--extend` and `--reset` act on an existing branch named by the second slug.",
					"A branch lives at most 30 days after its creation, 7 with database copies; `--reset` starts a new lifetime and gives its workloads new URLs.",
				}, Positionals: []string{"<project-slug>", "<environment-slug>"}, Flags: []cliFlag{
					{Name: "from", Value: "ENV", Short: "parent environment (default production)"},
					{Name: "ttl", Value: "DURATION", Short: "time to live, 1h to 720h (default 168h)"},
					{Name: "list", Bool: true, Short: "list the parent's branches"},
					{Name: "egress", Value: "MODE", Short: "live (default), contained or simulated"},
					{Name: "private-networks", Value: "MODE", Short: "off (default) or join"},
					{Name: "status", Bool: true, Short: "show the branch's expiry, data, copies and workloads"},
					{Name: "extend", Value: "DURATION", Short: "move the branch's expiry to this long from now"},
					{Name: "reset", Bool: true, Short: "make the branch again from its parent"},
				}},
				{Name: "protect", Short: "Protect an environment"},
				{Name: "unprotect", Short: "Remove environment protection"},
				{Name: "change", Aliases: []string{"changes"}, Short: "List and decide changes held in a protected environment", Notes: []string{
					"A protected environment holds a developer's or API key's deploy, staged with no traffic, until an owner or admin approves it.",
				}, Subcommands: []cliSub{
					{Name: "list", Aliases: []string{"ls"}, Short: "List held changes, newest first", Positionals: []string{"<project-slug>", "<environment-slug>"}},
					{Name: "get", Aliases: []string{"show"}, Short: "Show a held change", Positionals: []string{"<project-slug>", "<environment-slug>", "<change-id>"}},
					{Name: "approve", Short: "Approve a held change and start its release", Positionals: []string{"<project-slug>", "<environment-slug>", "<change-id>"}, Flags: []cliFlag{
						{Name: "comment", Value: "TEXT", Short: "why you approve"},
						{Name: "no-start", Bool: true, Short: "approve without starting the held release"},
					}},
					{Name: "reject", Short: "Reject a held change", Positionals: []string{"<project-slug>", "<environment-slug>", "<change-id>"}, Flags: []cliFlag{
						{Name: "comment", Value: "TEXT", Req: true, Short: "why you reject"},
					}},
				}},
				{Name: "inspect", Short: "Inspect the active graph and environment deployments"},
				{Name: "release-sets", Short: "List release graphs and qualify changes with binding checks", Notes: []string{"Covers activation, rollback and deactivation."}, Subcommands: []cliSub{
					{Name: "diff", Short: "Compare project release activations across workloads", Positionals: []string{"<project>", "<environment>"}, Examples: []string{"gregale environment release-sets diff shop production --json", "gregale environment release-sets diff shop production --activation TARGET_UUID --against-activation BASELINE_UUID --impact --json", "gregale environment release-sets diff shop production --activation TARGET_UUID --against-activation BASELINE_UUID --impact-timeline --json"}, Flags: []cliFlag{{Name: "activation", Value: "UUID|list", Short: "activation to compare, or list the recorded switches"}, {Name: "against-activation", Value: "UUID", Short: "earlier activation to use as the baseline"}, {Name: "impact", Bool: true, Short: "review recorded workload impact"}, {Name: "impact-timeline", Bool: true, Short: "review each activation in the selected interval"}, {Name: "flag-before", Value: "VERSION", Short: "page older flag publications with --impact-timeline"}, {Name: "gateway-before", Value: "CURSOR", Short: "page older gateway edits with --impact-timeline"}, {Name: "config-before", Value: "VERSION", Short: "page older environment configuration publications with --impact-timeline"}, {Name: "sealed-before", Value: "CURSOR", Short: "page older sealed variable changes with --impact-timeline"}, {Name: "change-timeline", Short: "review all recorded changes in time order"}, {Name: "since-activation", Bool: true, Short: "review recorded changes since the active activation"}, {Name: "change-through", Value: "TIMESTAMP", Short: "reuse the cutoff of a changes-since-activation window"}, {Name: "change-kind", Value: "KIND", Short: "filter the change timeline by kind"}, {Name: "change-before", Value: "CURSOR", Short: "page older recorded changes"}, {Name: "org", Value: "SLUG", Short: "organization that owns the project"}, {Name: "before", Value: "CURSOR", Short: "cursor for older history or intervening activations"}, {Name: "limit", Value: "N", Short: "history page size"}}},
					{Name: "stage", Short: "Lease capacity for exact candidate services without switching", Notes: []string{"The capacity is billable; routes are not switched."}, Positionals: []string{"<project>", "<environment>"}, Flags: []cliFlag{{Name: "file", Value: "FILE", Req: true, Short: "prepared forward or rollback manifest JSON"}, {Name: "ttl-seconds", Value: "N", Short: "lease duration, 1–1800 seconds; repeating does not extend"}}},
					{Name: "stage-status", Short: "Observe staging readiness, blockers and expiry", Positionals: []string{"<project>", "<environment>"}, Flags: []cliFlag{{Name: "stage", Value: "UUID", Req: true, Short: "stage identity"}}},
					{Name: "cancel-stage", Short: "Cancel temporary candidate capacity", Positionals: []string{"<project>", "<environment>"}, Flags: []cliFlag{{Name: "stage", Value: "UUID", Req: true, Short: "stage identity"}}},
					{Name: "prepare-rollback", Short: "Select a retained graph and freeze current routing and policies", Positionals: []string{"<project>", "<environment>"}, Flags: []cliFlag{{Name: "file", Value: "FILE", Req: true, Short: "historical release ID and retention TTL JSON"}}},
					{Name: "rollback", Short: "Recover a qualified historical graph atomically", Notes: []string{"Records the recovery lineage."}, Positionals: []string{"<project>", "<environment>"}, Flags: []cliFlag{{Name: "file", Value: "FILE", Req: true, Short: "prepared recovery manifest JSON"}}},
					{Name: "prepare", Short: "Freeze the candidate graph, routing and policies as a manifest", Notes: []string{"Emits a JSON manifest of the enforced policies."}, Positionals: []string{"<project>", "<environment>"}, Flags: []cliFlag{{Name: "file", Value: "FILE", Req: true, Short: "release selection or prepared manifest JSON"}}},
					{Name: "verification-runs", Short: "Inspect, resume or cancel durable graph qualification", Subcommands: []cliSub{
						{Name: "list", Short: "List retained graph receipt roots", Positionals: []string{"<project>", "<environment>"}, Flags: []cliFlag{{Name: "limit", Value: "N", Short: "page size (default 20; range 1–100)"}, {Name: "cursor", Value: "CURSOR", Short: "next page cursor; reuse filters"}, {Name: "deployment", Value: "UUID", Short: "exact deployment filter"}, {Name: "status", Value: "STATUS", Short: "stored state or observed expiry"}}},
						{Name: "diagnostics", Short: "Explain blockers, public changes and recovery actions", Positionals: []string{"<project>", "<environment>", "<run-id>"}},
						{Name: "status", Short: "Inspect the frozen graph and member progress", Positionals: []string{"<project>", "<environment>", "<run-id>"}},
						{Name: "resume", Short: "Resume the original graph without duplicate work", Positionals: []string{"<project>", "<environment>", "<run-id>"}, Flags: []cliFlag{{Name: "progress", Value: "MODE", Short: "durable stderr progress: auto, plain, ndjson or off"}, {Name: "status-read-retries", Value: "N", Short: "transient durable status GET retries (default 3; range 0–8)"}, {Name: "concurrency", Value: "N", Short: "shared graph probe budget (1–8)"}, {Name: "poll-interval", Value: "DURATION", Short: "polling interval"}, {Name: "wait-timeout", Value: "DURATION", Short: "remaining wait budget"}}},
						{Name: "cancel", Short: "Fence graph admissions and cancel unfinished owned work", Positionals: []string{"<project>", "<environment>", "<run-id>"}},
					}},
					{Name: "verify", Short: "Qualify the prepared graph without changing routes", Positionals: []string{"<project>", "<environment>"}, Flags: []cliFlag{{Name: "durable", Short: "persist graph and member receipts for recovery"}, {Name: "run-id", Value: "UUID", Short: "caller-selected creation recovery identity"}, {Name: "progress", Value: "MODE", Short: "durable stderr progress: auto, plain, ndjson or off"}, {Name: "status-read-retries", Value: "N", Short: "transient durable status GET retries (default 3; range 0–8)"}, {Name: "concurrency", Value: "N", Short: "shared graph probe limit (default 2; range 1–8)"}, {Name: "file", Value: "FILE", Req: true, Short: "release selection or prepared manifest JSON"}, {Name: "dry-run", Short: "preview every member without tasks"}, {Name: "queue-publish", Short: "consent to planned safe queue messages"}, {Name: "object-storage-write", Short: "consent to planned disposable object canaries"}, {Name: "wait-timeout", Value: "DURATION", Short: "graph qualification time budget"}, {Name: "poll-interval", Value: "DURATION", Short: "probe polling interval"}}},
					{Name: "activate", Short: "Atomically activate after checking every member and service recipient", Positionals: []string{"<project>", "<environment>"}, Flags: []cliFlag{{Name: "file", Value: "FILE", Req: true, Short: "release selection or prepared manifest JSON"}}},
					{Name: "prepare-deactivation", Short: "Freeze the active graph and its fallbacks as a manifest", Notes: []string{"Includes every 100% fallback; emits a qualification manifest."}, Positionals: []string{"<project>", "<environment>"}},
					{Name: "deactivate", Short: "Atomically return to qualified fallback routes and record deactivation", Positionals: []string{"<project>", "<environment>"}, Flags: []cliFlag{{Name: "file", Value: "FILE", Req: true, Short: "prepared deactivation manifest JSON"}}},
				}, Flags: []cliFlag{{Name: "before", Value: "CURSOR", Short: "alias for --cursor"}, {Name: "cursor", Value: "CURSOR", Short: "opaque continuation cursor"}, {Name: "all", Short: "walk every page"}, {Name: "limit", Value: "N", Short: "page size"}}},
				{Name: "releases", Aliases: []string{"release"}, Short: "List live workload deployments"},
				{Name: "qualify", Short: "Run health and smoke probes against the active release set", Notes: []string{"Probes are GET requests to exact release-set deployments."}, Positionals: []string{"<project-slug>", "<environment-slug>"}, Flags: []cliFlag{
					{Name: "profile", Short: "YAML probe profile defining every release-set workload", Value: "FILE", Req: true},
				}},
				{Name: "preflight", Short: "Qualify the source release and check promotion readiness for CI", Positionals: []string{"<project-slug>"}, Flags: []cliFlag{
					{Name: "from", Short: "source environment to qualify and promote", Value: "ENV", Req: true},
					{Name: "to", Short: "target environment to check", Value: "ENV", Req: true},
					{Name: "profile", Short: "YAML probe profile defining every source workload", Value: "FILE", Req: true},
					{Name: "sync-config", Short: "include non-secret source config in the promotion preview"},
				}},
				{Name: "history", Short: "List environment promotions", Flags: []cliFlag{{Name: "before", Value: "CURSOR", Short: "alias for --cursor"}, {Name: "cursor", Value: "CURSOR", Short: "opaque continuation cursor"}, {Name: "all", Short: "walk every page"}, {Name: "limit", Value: "N", Short: "page size (1..100)"}, {Name: "from", Value: "ENV", Short: "source environment filter"}, {Name: "status", Value: "STATUS", Short: "running|succeeded|failed"}}},
				{Name: "config", Short: "Read or update environment configuration", Positionals: []string{"<project-slug>", "<environment-slug>"}, Subcommands: []cliSub{
					{Name: "set", Short: "Update environment configuration with optimistic hash checking", Positionals: []string{"<project-slug>", "<environment-slug>"}, Flags: []cliFlag{{Name: "file", Short: "JSON configuration file (choose --file or --stdin)", Value: "PATH"}, {Name: "stdin", Short: "read JSON configuration from stdin"}, {Name: "dry-run", Short: "preview the change without writing it"}, {Name: "if-hash", Short: "apply only if the current config hash matches", Value: "HASH"}, {Name: "yes", Short: "confirm the configuration update"}}},
					{Name: "apply", Short: "Alias for config set", Positionals: []string{"<project-slug>", "<environment-slug>"}, Flags: []cliFlag{{Name: "file", Short: "JSON configuration file (choose --file or --stdin)", Value: "PATH"}, {Name: "stdin", Short: "read JSON configuration from stdin"}, {Name: "dry-run", Short: "preview the change without writing it"}, {Name: "if-hash", Short: "apply only if the current config hash matches", Value: "HASH"}, {Name: "yes", Short: "confirm the configuration update"}}},
				}},
				{Name: "secrets", Short: "List or change secrets shared by an environment's services", Notes: []string{"Values are write-only."}, Positionals: []string{"<project-slug>", "<environment-slug>"}, Examples: []string{"gregale environment secrets shop production", "printf 'DATABASE_PASSWORD=%s\\n' \"$PW\" | gregale environment secrets set shop production --from-stdin"}, Subcommands: []cliSub{
					{Name: "set", Short: "Set secrets shared by every service of an environment", Notes: []string{"Services receive them at their next boot unless they set the key themselves."}, Positionals: []string{"<project-slug>", "<environment-slug>", "[KEY=VALUE...]"}, Flags: []cliFlag{{Name: "from-stdin", Short: "read KEY=VALUE pairs from stdin (one per line)"}, {Name: "file", Short: "read KEY=VALUE pairs from a private file", Value: "PATH"}}},
					{Name: "rotate", Short: "Replace the values of existing shared secrets", Positionals: []string{"<project-slug>", "<environment-slug>", "[KEY=VALUE...]"}, Flags: []cliFlag{{Name: "from-stdin", Short: "read KEY=VALUE pairs from stdin (one per line)"}, {Name: "file", Short: "read KEY=VALUE pairs from a private file", Value: "PATH"}}},
					{Name: "unset", Short: "Remove shared secrets", Positionals: []string{"<project-slug>", "<environment-slug>", "<KEY...>"}},
				}},
				{Name: "env", Short: "Set, list or remove an environment's variables", Notes: []string{"Variables are sealed unless --plain; plain ones go into the configuration document and must be upper case. A key is one kind: writing the other kind replaces it."}, Positionals: []string{"<project-slug>", "<environment-slug>"}, Examples: []string{"gregale environment env set shop staging API_TOKEN=s3cr3t", "gregale environment env set shop staging LOG_LEVEL=debug --plain", "gregale environment env push shop staging --file .env.staging", "gregale environment env list shop staging"}, Subcommands: []cliSub{
					{Name: "list", Short: "List sealed and plain variables", Positionals: []string{"<project-slug>", "<environment-slug>"}},
					{Name: "set", Short: "Set variables, sealed unless plain", Positionals: []string{"<project-slug>", "<environment-slug>", "[KEY=VALUE...]"}, Flags: []cliFlag{{Name: "plain", Short: "store readable values in the configuration document", Bool: true}, {Name: "from-stdin", Short: "read KEY=VALUE pairs from stdin (one per line)", Bool: true}, {Name: "file", Short: "read KEY=VALUE pairs from a dotenv file", Value: "PATH"}}},
					{Name: "push", Short: "Set variables from a dotenv file", Positionals: []string{"<project-slug>", "<environment-slug>"}, Flags: []cliFlag{{Name: "file", Short: "dotenv file", Value: "PATH", Req: true}, {Name: "plain", Short: "store readable values in the configuration document", Bool: true}}},
					{Name: "unset", Short: "Remove variables (sealed unless plain)", Positionals: []string{"<project-slug>", "<environment-slug>", "<KEY...>"}, Flags: []cliFlag{{Name: "plain", Short: "remove plain variables from the configuration document", Bool: true}}},
					{Name: "history", Short: "List configuration versions and the plain keys each changed", Positionals: []string{"<project-slug>", "<environment-slug>"}, Flags: []cliFlag{{Name: "limit", Short: "most versions to list, newest first (1-100, default 20)", Value: "N"}}, Examples: []string{"gregale environment env history shop staging --limit 5"}},
				}},
				{Name: "routes", Short: "Manage environment routes"},
				{Name: "policies", Short: "Manage environment policies"},
				{Name: "queues", Short: "Read or replace a stage workload's queue definitions", Notes: []string{"Consumer activation is unavailable. Set takes JSON with expected_revision and bindings; [] removes all definitions."}, Positionals: []string{"<get|set>", "<project>", "<stage>", "<workload>"}, Flags: []cliFlag{{Name: "file", Value: "PATH", Short: "set reads this JSON file (choose --file or --stdin)"}, {Name: "stdin", Short: "set reads JSON from stdin"}}, Examples: []string{"gregale environment queues get shop staging shop-worker", "gregale environment queues set shop staging shop-worker --file queues.json"}, Subcommands: []cliSub{
					{Name: "get", Short: "Read queue definitions and their workload revision as JSON", Positionals: []string{"<project>", "<stage>", "<workload>"}, Examples: []string{"gregale environment queues get shop staging shop-worker"}},
					{Name: "set", Short: "Replace queue definitions from JSON", Notes: []string{"The JSON contains expected_revision and bindings; [] removes all stage bindings."}, Positionals: []string{"<project>", "<stage>", "<workload>"}, Flags: []cliFlag{{Name: "file", Value: "PATH", Short: "JSON queue configuration file (choose --file or --stdin)"}, {Name: "stdin", Short: "read JSON queue configuration from stdin"}}, Examples: []string{"gregale environment queues set shop staging shop-worker --file queues.json"}},
				}},
				{Name: "gitops", Short: "Review Git definitions, adopt owned fields, and inspect reconciliation", Subcommands: []cliSub{
					{Name: "status", Positionals: []string{"<project>", "<environment>"}, Short: "Inspect the source and recent reconciliation attempts"},
					{Name: "explain", Positionals: []string{"<project>", "<environment>"}, Short: "Explain recorded workload progress and safe next actions", Flags: []cliFlag{{Name: "json", Short: "Output the read-only assessment as JSON", Bool: true}}, Examples: []string{"gregale environment gitops explain shop production"}},
					{Name: "wait", Positionals: []string{"<project>", "<environment>"}, Short: "Wait for recorded serving evidence for an exact merged Git commit", Flags: []cliFlag{{Name: "commit", Value: "SHA", Short: "Exact merged lowercase Git commit to wait for", Req: true}, {Name: "timeout", Value: "DURATION", Short: "Overall deadline (default 15m, maximum 24h)"}, {Name: "poll-interval", Value: "DURATION", Short: "Status read delay (default 2s, from 1s to 1m)"}, {Name: "json", Short: "Emit one final read-only rollout receipt as JSON", Bool: true}}, Examples: []string{"gregale environment gitops wait shop production --commit MERGED_SHA --timeout 15m --json"}},
					{Name: "bind", Positionals: []string{"<project>", "<environment>"}, Short: "Bind the verified project repository to a definition", Flags: []cliFlag{
						{Name: "manifest-path", Value: "PATH", Short: "Environment definition path in Git"},
						{Name: "provider", Value: "PROVIDER", Short: "github (default) or gitlab"},
						{Name: "repository", Value: "GROUP/PROJECT", Short: "GitLab.com repository path"},
						{Name: "approval-policy", Value: "POLICY", Short: "manual or protected_branch (GitHub only)"},
						{Name: "ref", Value: "REF", Short: "Git ref selecting revision candidates"},
						{Name: "mode", Value: "MODE", Short: "report (default; enforcement unavailable in preview)"},
						{Name: "prune", Short: "Allow removal of previously owned fields"},
					}},
					{Name: "rebind", Positionals: []string{"<project>", "<environment>"}, Short: "Release ownership and replace the source binding", Flags: []cliFlag{{Name: "expected-generation", Value: "N", Short: "Reviewed current source generation", Req: true}, {Name: "manifest-path", Value: "PATH", Short: "Replacement definition path", Req: true}, {Name: "ref", Value: "REF", Short: "Replacement Git ref"}, {Name: "approval-policy", Value: "POLICY", Short: "manual or protected_branch"}, {Name: "yes", Short: "Confirm ownership release while preserving values"}}},
					{Name: "unbind", Positionals: []string{"<project>", "<environment>"}, Short: "Disconnect the source and release its ownership", Flags: []cliFlag{{Name: "expected-generation", Value: "N", Short: "Reviewed current source generation", Req: true}, {Name: "yes", Short: "Confirm ownership release while preserving values"}}},
					{Name: "review", Positionals: []string{"<project>", "<environment>"}, Short: "Fetch an immutable commit and output a review receipt", Flags: []cliFlag{{Name: "commit", Value: "SHA", Short: "Exact lowercase GitHub commit SHA"}}},
					{Name: "plan", Positionals: []string{"<project>", "<environment>"}, Short: "Preview candidate field changes without approval or writes", Flags: []cliFlag{{Name: "commit", Value: "SHA", Short: "Exact immutable commit SHA", Req: true}, {Name: "format", Value: "FORMAT", Short: "json (default) or markdown"}, {Name: "fail-on-blocked", Short: "Exit 2 after printing ownership or unsupported-operation blockers"}}, Examples: []string{"gregale environment gitops plan shop staging --commit COMMIT_SHA --format markdown --fail-on-blocked"}},
					{Name: "promotion-plan", Positionals: []string{"<project>", "<environment>"}, Short: "Preview reviewed image promotion and export a target manifest proposal", Flags: []cliFlag{{Name: "from", Value: "ENV", Short: "Source environment with a proven serving release", Req: true}, {Name: "target-commit", Value: "SHA", Short: "Immutable commit containing the target manifest", Req: true}, {Name: "format", Value: "FORMAT", Short: "json (default), markdown, patch or manifest"}, {Name: "expected-plan-hash", Value: "HASH", Short: "Reviewed observation hash; required for patch or manifest export"}, {Name: "manifest", Value: "PATH", Short: "Local target YAML/JSON file; required only for manifest export"}, {Name: "fail-on-blocked", Short: "Exit 2 after printing a blocked plan", Bool: true}}, Examples: []string{"gregale environment gitops promotion-plan shop production --from staging --target-commit COMMIT_SHA"}},
					{Name: "promotion-pr", Positionals: []string{"<project>", "<environment>"}, Short: "Open a draft promotion PR or MR from a freshly checked reviewed plan", Flags: []cliFlag{{Name: "from", Value: "ENV", Short: "Source environment with a proven serving release", Req: true}, {Name: "target-commit", Value: "SHA", Short: "Reviewed current target branch commit", Req: true}, {Name: "expected-plan-hash", Value: "HASH", Short: "Reviewed promotion observation hash", Req: true}, {Name: "yes", Short: "Create the draft proposal; default is a read-only preview", Bool: true}, {Name: "json", Short: "Emit the proposal receipt as JSON", Bool: true}}, Examples: []string{"gregale environment gitops promotion create shop production --from staging --target-commit COMMIT_SHA --expected-plan-hash PLAN_HASH --yes"}},
					{Name: "releases", Positionals: []string{"<project>", "<environment>"}, Short: "List retained GitOps serving releases and current rollback eligibility", Flags: []cliFlag{{Name: "target-commit", Value: "SHA", Short: "Immutable commit containing the target manifest", Req: true}, {Name: "before", Value: "UUID", Short: "Next page cursor from the previous listing"}, {Name: "json", Short: "Emit the read-only recovery catalog as JSON", Bool: true}}, Examples: []string{"gregale environment gitops releases shop production --target-commit COMMIT_SHA"}},
					{Name: "rollback-plan", Positionals: []string{"<project>", "<environment>"}, Short: "Preview a code rollback and export it as a Git proposal", Notes: []string{"Rolls back to a retained serving release."}, Flags: []cliFlag{{Name: "to-release", Value: "UUID", Short: "Retained GitOps serving release in this environment", Req: true}, {Name: "target-commit", Value: "SHA", Short: "Immutable commit containing the target manifest", Req: true}, {Name: "format", Value: "FORMAT", Short: "json (default), markdown, patch or manifest"}, {Name: "expected-plan-hash", Value: "HASH", Short: "Reviewed observation hash; required for patch or manifest export"}, {Name: "manifest", Value: "PATH", Short: "Local target YAML/JSON file; required only for manifest export"}, {Name: "fail-on-blocked", Short: "Exit 2 after printing a blocked plan", Bool: true}}, Examples: []string{"gregale environment gitops rollback-plan shop production --to-release RELEASE_UUID --target-commit COMMIT_SHA"}},
					{Name: "rollback-pr", Positionals: []string{"<project>", "<environment>"}, Short: "Open a draft recovery PR or MR for a selected served release", Flags: []cliFlag{{Name: "to-release", Value: "UUID", Short: "Explicit retained serving release in this environment", Req: true}, {Name: "target-commit", Value: "SHA", Short: "Reviewed current target branch commit", Req: true}, {Name: "expected-plan-hash", Value: "HASH", Short: "Reviewed rollback observation hash", Req: true}, {Name: "yes", Short: "Create the draft recovery proposal; default is a read-only preview", Bool: true}, {Name: "json", Short: "Emit the recovery proposal receipt as JSON", Bool: true}}, Examples: []string{"gregale environment gitops recovery create shop production --to-release RELEASE_UUID --target-commit COMMIT_SHA --expected-plan-hash PLAN_HASH --yes"}},
					{Name: "approve", Positionals: []string{"<project>", "<environment>"}, Short: "Approve the digest and generation in a reviewed receipt", Flags: []cliFlag{{Name: "file", Value: "PATH", Short: "Saved revision review JSON"}, {Name: "yes", Short: "Confirm approval of the reviewed bytes"}}},
					{Name: "adoption-preview", Positionals: []string{"<project>", "<environment>"}, Short: "Inspect ownership transfer without changing values"},
					{Name: "adopt", Positionals: []string{"<project>", "<environment>"}, Short: "Transfer ownership from a reviewed adoption plan", Flags: []cliFlag{{Name: "file", Value: "PATH", Short: "Saved adoption plan JSON"}, {Name: "yes", Short: "Confirm the reviewed ownership transfer"}}},
					{Name: "controls", Positionals: []string{"<project>", "<environment>"}, Short: "Update fenced reporting, pruning, or suspension controls", Flags: []cliFlag{{Name: "generation", Value: "N", Short: "Current source generation"}, {Name: "mode", Value: "MODE", Short: "report (enforcement unavailable in preview)"}, {Name: "prune", Short: "Set pruning (accepts =false)"}, {Name: "suspended", Short: "Set suspension (accepts =false)"}}},
					{Name: "override", Positionals: []string{"<project>", "<environment>"}, Short: "Permit an expiring edit to an owned field", Flags: []cliFlag{{Name: "resource", Value: "RESOURCE", Short: "Logical resource"}, {Name: "path", Value: "PATH", Short: "Owned field path"}, {Name: "reason", Value: "REASON", Short: "Reason for the temporary edit"}, {Name: "expires", Value: "RFC3339", Short: "Expiry within twenty-four hours"}}},
					{Name: "remove-override", Positionals: []string{"<project>", "<environment>"}, Short: "Revoke a field override", Flags: []cliFlag{{Name: "resource", Value: "RESOURCE", Short: "Logical resource"}, {Name: "path", Value: "PATH", Short: "Owned field path"}}},
				}},
				{Name: "diff", Short: "Compare environments", Notes: []string{"Takes <project> --from F --to T, or <from> <to> [--project P] with the linked project as the default."}, Examples: []string{"gregale environment diff staging production", "gregale environment diff shop --from staging --to production"}},
				{Name: "preview", Aliases: []string{"promotion-preview"}, Short: "Plan a promotion", Flags: []cliFlag{
					{Name: "from", Short: "source environment", Value: "ENV", Req: true},
					{Name: "to", Short: "target environment", Value: "ENV", Req: true},
					{Name: "sync-config", Short: "include non-secret source config in the promotion preview"},
				}},
				{Name: "promote", Short: "Promote workloads or choose environments interactively", Positionals: []string{"<project-slug>"}, Examples: []string{"gregale environment promote my-project --interactive"}, Flags: []cliFlag{
					{Name: "interactive", Short: "choose source and destination, review changes, confirm, and follow progress", Bool: true},
					{Name: "from", Short: "source environment (required unless interactive)", Value: "ENV"},
					{Name: "to", Short: "target environment (required unless interactive)", Value: "ENV"},
					{Name: "sync-config", Short: "copy source non-secret environment configuration to the target"},
					{Name: "verify", Short: "require destination HTTP health (requires --sync-config)"},
					{Name: "migrate", Short: "run one backward-compatible destination release command"},
					{Name: "workers", Short: "promote production push workers together"},
					{Name: "release-secrets-file", Short: "complete production secret snapshots by workload (requires --sync-config --verify --yes)", Value: "PATH"},
					{Name: "release-secrets-request-id", Short: "replay the printed encrypted staging request", Value: "ID"},
					{Name: "override-freeze", Short: "promote into production during a deploy freeze; the reason is audited", Value: "REASON"},
					{Name: "yes", Short: "confirm the promotion"},
					{Name: "idempotency-key", Short: "stable key for retrying this promotion", Value: "KEY"},
					{Name: "wait", Short: "wait for the promotion to reach a terminal status"},
					{Name: "progress", Short: "print promotion transitions while waiting (human output only)"},
					{Name: "timeout", Short: "maximum wait for promotion completion (seconds, or a duration such as 10m)", Value: "SECONDS|DURATION"},
				}},
				{Name: "status", Short: "Inspect a promotion"},
				{Name: "rollback", Short: "Roll back a promotion"},
				{Name: "abort", Short: "Abort a running promotion", Notes: []string{"After cutover, qualify the baseline before restoration."}, Positionals: []string{"<project-slug>", "<promotion-id>"}, Flags: promotionControlCLIFlags()},
				{Name: "recover", Short: "Retry a blocked restoration without rebuilding or extending retention", Positionals: []string{"<project-slug>", "<promotion-id>"}, Flags: promotionControlCLIFlags()},
				{Name: "recover-migration", Short: "Resume or resolve a promotion stopped by its migration task", Positionals: []string{"<project-slug>", "<promotion-id>"}, Flags: []cliFlag{
					{Name: "to", Value: "ENV", Short: "destination environment", Req: true},
					{Name: "action", Value: "ACTION", Short: "resume, or resolve through a verified repair promotion", Req: true, ClosedSet: []string{"resume", "resolve"}},
					{Name: "task-id", Value: "TASK", Short: "original migration task ID", Req: true},
					{Name: "generation", Value: "N", Short: "inspected promotion health generation", Req: true},
					{Name: "database-state-checked", Bool: true, Short: "attest that the destination database was inspected", Req: true},
					{Name: "evidence-sha256", Value: "HASH", Short: "SHA-256 of private inspection evidence (not uploaded)", Req: true},
					{Name: "schema-compatible", Bool: true, Short: "attest that the expected expansion is present (resume only)"},
					{Name: "replacement-promotion", Value: "ID", Short: "verified repair promotion (resolve only)"},
					{Name: "request-id", Value: "ID", Short: "stable request ID (default: derived from the request)"},
					{Name: "wait", Bool: true, Short: "wait for recovery confirmation"},
					{Name: "timeout", Value: "SECONDS", Short: "maximum wait in seconds or a duration"},
				}},
			}},
			{Name: "update", Short: "Update repository or production branch", Positionals: []string{"<slug>"}, Flags: []cliFlag{
				{Name: "repo", Short: "GitHub repository owner/name; empty unbinds", Value: "OWNER/NAME"},
				{Name: "branch", Short: "production branch", Value: "BRANCH"},
			}},
			{Name: "rm", Aliases: []string{"delete"}, Short: "Preview or delete a project", Positionals: []string{"<slug>"}, Flags: []cliFlag{
				{Name: "dry-run", Short: "preview affected state"},
				{Name: "yes", Short: "confirm project deletion"},
				{Name: "detach-services", Short: "delete even though its services call each other by name", Bool: true},
			}},
			{Name: "destroy", Short: "Delete a project's apps and then the project, keeping data", Notes: []string{
				"Apps that still own buckets are kept, and so is the project, unless --include-data deletes their (empty) buckets first.",
				"--include-data also deletes managed PostgreSQL databases bound only to this project's apps; deletion protection still applies.",
				"A refusal keeps what depends on it; run it again to finish after fixing what it reports."}, Positionals: []string{"<slug>"}, Flags: []cliFlag{
				{Name: "dry-run", Short: "print the destroy plan", Bool: true},
				{Name: "yes", Short: "destroy the project", Bool: true},
				{Name: "include-data", Short: "also delete buckets and databases the project owns", Bool: true},
			}},
			{Name: "rollback", Short: "Roll back a recorded project deploy, callers first", Notes: []string{"By default, select the exact services and predecessors recorded for the latest serving project deploy.", "Use --targets to list recent deploy IDs. Pass --to-deploy with --dry-run or --yes to restore the recorded revisions for that deploy.", "Use --protect-deploy to retain the artifacts for a known-good deploy. --ttl defaults to 168h and accepts 1s to 168h. The --targets list shows expiry and retained layer bytes.", "Dry run reports preflight blockers for every targeted service. The server warms and checks every target before moving traffic. The receipt shows preparation progress and any blockers.", "The server continues after the CLI exits. Use --status with the operation ID to inspect progress from any authorized connection.", "Run --dry-run and pass its plan hash to --yes --plan-hash with the same options to apply the reviewed plan. If the plan changed, review a fresh preview.", "The CLI prints a request ID before submitting a rollback. To retry a start after a lost response, use --yes with the same --request-id and options.", "Use --history to find recent rollback and undo receipts. The running operation appears first, followed by the most recent receipts, up to 20 in total.", "Use --verify to check configured HTTP health probes after each cutover. A failed check pauses the operation. Fix the service and use --resume to recheck it before continuing.", "Use --verify-before-cutover with --verify to probe all configured prepared target revisions at zero traffic before the first cutover. A failed probe or missing verification by the preparation deadline holds traffic.", "Use --stabilize-for with --verify to require a 1s to 60s window of healthy probes after each cutover. The next cutover waits for the current service to pass.", "Use --verify-live-traffic with --verify to check configured production 5xx budgets on restored services. A budget breach or insufficient evidence by the deadline holds the next cutover.", "Use --undo-on-health-failure with --verify to undo switched services after a confirmed health probe 5xx. Use --status with the linked undo ID to follow it.", "Use --undo-on-live-traffic-failure with --verify-live-traffic to undo switched services when a sustained production 5xx breach is confirmed again before undo.", "Use --pause with a running operation ID to stop further cutovers. Gregale settles committed handoffs and releases unused preparations before reporting the pause.", "Use --preview-resume with a paused operation ID to see completed and pending cutovers, blockers, and which verification will run. Pass its hash to --resume --plan-hash to continue the same operation only if the reviewed plan still matches.", "Use --undo with a paused rollback ID to restore the original revisions for services that switched. Undo has its own operation ID. Use --status or --resume with that ID to follow it.", "Use --preview-undo with a paused rollback ID to see the restored revisions and crossed release runs in reverse cutover order. Pass its plan hash to --undo --plan-hash with the same release acknowledgement to apply the reviewed undo.", "Status and undo preview show the artifact hold for each revision that an undo can restore. The hold lasts while the rollback runs and for 24 hours after it pauses. An accepted undo takes over any active holds while it runs.", "The receipt shows when HTTP routing committed, when gateways applied it, and when a successful request reached the restored revision."}, Positionals: []string{"<slug>"}, Flags: []cliFlag{
				{Name: "dry-run", Short: "print the rollback plan", Bool: true},
				{Name: "yes", Short: "start the server rollback and wait", Bool: true},
				{Name: "history", Short: "list recent project rollbacks and undos", Bool: true},
				{Name: "targets", Short: "list recorded deploys eligible for rollback preview", Bool: true},
				{Name: "protect-deploy", Short: "retain a recorded deploy's rollback artifacts", Value: "UUID"},
				{Name: "ttl", Short: "rollback artifact protection duration (default 168h)", Value: "DURATION"},
				{Name: "status", Short: "inspect the server rollback receipt", Value: "OPERATION_ID"},
				{Name: "preview-resume", Short: "preview the remaining steps of a paused rollback or undo", Value: "OPERATION_ID"},
				{Name: "resume", Short: "retry a blocked rollback or follow a running one", Value: "OPERATION_ID"},
				{Name: "pause", Short: "pause a running project rollback or undo", Value: "OPERATION_ID"},
				{Name: "preview-undo", Short: "preview the exact undo of a paused rollback", Value: "OPERATION_ID"},
				{Name: "undo", Short: "restore the original revisions from a paused rollback", Value: "OPERATION_ID"},
				{Name: "all", Short: "select each serving service and its current predecessor", Bool: true},
				{Name: "to-deploy", Short: "restore the revisions recorded for a project deploy", Value: "UUID"},
				{Name: "verify", Short: "verify configured HTTP health probes between cutovers", Bool: true},
				{Name: "verify-before-cutover", Short: "probe prepared revisions before moving project traffic", Bool: true},
				{Name: "stabilize-for", Short: "require healthy post-cutover probes for this duration", Value: "DURATION"},
				{Name: "verify-live-traffic", Short: "verify configured production 5xx budgets after cutover", Bool: true},
				{Name: "undo-on-health-failure", Short: "undo switched services on a confirmed health probe 5xx", Bool: true},
				{Name: "undo-on-live-traffic-failure", Short: "undo switched services on a sustained production 5xx breach", Bool: true},
				{Name: "acknowledge-releases", Short: "accept rolling back across release commands", Bool: true},
				{Name: "plan-hash", Short: "apply the plan printed by --dry-run, --preview-resume, or --preview-undo", Value: "SHA256"},
				{Name: "request-id", Short: "reuse a rollback start request UUID", Value: "UUID"},
				{Name: "timeout", Short: "wait per service (default 10m)", Value: "DURATION"},
			}},
			{Name: "health", Short: "Check serving health of every app in a project", Positionals: []string{"<project>"}, Notes: []string{"Same as `app health --project <project>`; takes the same flags."}},
			{Name: "wake", Short: "Wake every app in a project before traffic arrives", Positionals: []string{"<project>"}, Notes: []string{"Same as `app wake --project <project>`; takes the same flags, such as --wait."}},
			{Name: "restart", Short: "Restart every app in a project", Positionals: []string{"<project>"}, Notes: []string{"Same as `app restart --project <project>`; takes the same flags."}},
			{Name: "move", Short: "Move a project and its apps into another organization, in your signed-in browser", Positionals: []string{"<project>"}, Notes: []string{"Its apps' crons, domains, alert rules, buckets, queues, managed PostgreSQL databases, secrets and environment variables move with it. The browser page lists them and asks you to confirm. You must be an owner or admin of both organizations.", "To undo, move it back."}, Examples: []string{"gregale project move shop --to-org acme"}, Flags: []cliFlag{
				{Name: "to-org", Short: "organization to move into", Value: "ORG", Req: true},
				{Name: "from-org", Short: "organization it is in now (default: your personal account)", Value: "ORG"},
			}},
			{Name: "export", Short: "Write the project's services as a plain Compose file", Positionals: []string{"<project>"}, Notes: []string{"Env values stay sealed: each variable is referenced by name, as ${NAME}.", "Gregale settings are written as x-gregale-* keys; other Compose tools ignore them, and gregale deploy reads them back. Every key: gregale guide compose-keys."}, Flags: []cliFlag{
				{Name: "format", Short: "output format (compose)", Value: "FORMAT"},
				{Name: "out", Short: "write to PATH instead of stdout", Value: "PATH"},
			}, Examples: []string{"gregale project export shop --out compose.yaml"}},
			{Name: "preview-secrets", Short: "Set or remove a pull request preview value on every service", Notes: []string{"Values are write-only; previews receive them at their next deploy."}, Subcommands: []cliSub{
				{Name: "set", Short: "Set KEY=VALUE pairs in every service's pr-preview scope", Positionals: []string{"<project>", "[KEY=VALUE...]"}, Flags: []cliFlag{{Name: "from-stdin", Short: "read KEY=VALUE pairs from stdin", Bool: true}}},
				{Name: "unset", Short: "Remove keys from every service's pr-preview scope", Positionals: []string{"<project>", "<KEY...>"}},
			}},
			{Name: "import", Short: "Import .gregale/project.yaml into the root gregale.yaml project block", Notes: []string{"Runs locally; nothing is uploaded.", "The existing gregale.yaml is kept as written; the block is appended and checked against the old file before anything changes."}, Positionals: []string{"[<dir>]"}, Flags: []cliFlag{
				{Name: "dry-run", Short: "print the new gregale.yaml without writing", Bool: true},
			}},
		},
		Positionals:         []string{"<project-slug>"},
		CompletionPositions: projectsCLICompletionPositions(),
	},
	{
		Name:    "scan",
		DocSlug: "scan",
		Short:   "Show how a source tree splits into deployable workloads",
		// A lone directory positional is --path, as `doctor <dir>` takes it.
		Positionals: []string{"[<dir>]"},
		Flags: []cliFlag{
			{Name: "tarball", Short: "scan a source tarball", Value: "PATH"},
			{Name: "path", Short: "scan a local directory", Value: "DIR"},
			{Name: "repo", Short: "scan a GitHub repo after gregale connect", Value: "OWNER/NAME"},
			{Name: "repository", Short: "GitHub owner/name to bind to the project (defaults to --repo)", Value: "OWNER/NAME"},
			{Name: "install-id", Short: "optional GitHub installation id; normally resolved from the connected account", Value: "N"},
			{Name: "production-branch", Short: "production branch for the project", Value: "BRANCH"},
			{Name: "project-slug", Short: "kebab slug; default = repo dir basename", Value: "SLUG"},
			{Name: "environment", Short: "registered project environment to scan", Value: "SLUG"},
			// ADR-124 follow-up #1: --exclude + --show-affected
			// ship on scan as well as deploy (the partition is the
			// preview surface, scan is the operator's first stop).
			// Same rationale as the deploy entries above: they were
			// added to cmdScan in PR-#1065 but missing from the
			// manifest that drives `gregale man scan` and the shell
			// completion tables.
			{Name: "exclude", Short: "omit workloads (comma-separated slugs; cannot combine with --only)", Value: "SLUGS"},
			{Name: "show-affected", Short: "show workloads that deploy or stay unchanged"},
			{Name: "explain", Short: "show detector provenance and skipped/merged decisions"},
			// ADR-124 follow-up #3 (PR-B commit 5): symmetric flag
			// set on scan (no-op on the scan path; the scan handler
			// ignores persist_exclude). Accepted so a single flag set
			// is reusable across the scan + apply pair.
			{Name: "persist-exclude", Short: "save --exclude slugs for future project deploys"},
		},
	},
	{
		Name: "secret-group", DocSlug: "secrets", Short: "Share sealed values across projects and apps",
		Subcommands: []cliSub{
			{Name: "list", Short: "List secret groups", Flags: secretGroupOrgFlags},
			{Name: "create", Short: "Create an empty secret group", Positionals: []string{"<name>"}, Flags: secretGroupOrgFlags, Examples: []string{"gregale secret-group create stripe-live"}},
			{Name: "get", Short: "Show a group's keys and links", Positionals: []string{"<name>"}, Flags: secretGroupOrgFlags},
			{Name: "delete", Short: "Delete a group and its values", Positionals: []string{"<name>"}, Flags: append([]cliFlag{
				{Name: "unlink", Bool: true, Short: "remove every link first"},
				{Name: "yes", Bool: true, Short: "confirm without prompting"},
			}, secretGroupOrgFlags...)},
			{Name: "set", Short: "Set keys of a group", Positionals: []string{"<name>", "[KEY=VALUE...]"}, Flags: append([]cliFlag{
				{Name: "from-stdin", Bool: true, Short: "read KEY=VALUE pairs from stdin"},
				{Name: "file", Value: "PATH", Short: "read KEY=VALUE pairs from a private file"},
				{Name: "restart", Bool: true, Short: "restart linked apps still running an older value"},
				{Name: "rotate-every", Value: "INTERVAL", Short: "also set a rotation policy for each key, such as 90d"},
			}, secretGroupOrgFlags...), Examples: []string{"printf 'STRIPE_KEY=%s\\n' \"$KEY\" | gregale secret-group set stripe-live --from-stdin"}},
			{Name: "rotate", Short: "Replace values of existing keys", Positionals: []string{"<name>", "[KEY=VALUE...]"}, Flags: append([]cliFlag{
				{Name: "from-stdin", Bool: true, Short: "read KEY=VALUE pairs from stdin"},
				{Name: "file", Value: "PATH", Short: "read KEY=VALUE pairs from a private file"},
				{Name: "restart", Bool: true, Short: "restart linked apps still running an older value"},
				{Name: "undo", Bool: true, Short: "restore each named key's previous value instead of setting a new one"},
				{Name: "rotate-every", Value: "INTERVAL", Short: "also set a rotation policy for each key, such as 90d (not with --undo)"},
			}, secretGroupOrgFlags...), Examples: []string{"printf 'STRIPE_KEY=%s\\n' \"$KEY\" | gregale secret-group rotate stripe-live --from-stdin --restart", "gregale secret-group rotate stripe-live --undo STRIPE_KEY --restart"}},
			{Name: "history", Short: "List a key's retained earlier values (metadata only)", Positionals: []string{"<name>", "<KEY>"}, Flags: secretGroupOrgFlags,
				Examples: []string{"gregale secret-group history stripe-live STRIPE_KEY"}},
			{Name: "unset", Short: "Remove keys from a group", Positionals: []string{"<name>", "<KEY>..."}, Flags: append([]cliFlag{
				{Name: "purge-history", Bool: true, Short: "also destroy retained earlier values, so rotate --undo cannot bring them back"},
			}, secretGroupOrgFlags...)},
			{Name: "link", Short: "Link a group to a project environment or an app scope", Positionals: []string{"<name>"}, Flags: append(append([]cliFlag{}, secretGroupTargetFlags...), secretGroupOrgFlags...),
				Examples: []string{"gregale secret-group link stripe-live --project shop --env production", "gregale secret-group link sentry --app api"}},
			{Name: "unlink", Short: "Remove one link of a group", Positionals: []string{"<name>"}, Flags: append(append([]cliFlag{}, secretGroupTargetFlags...), secretGroupOrgFlags...)},
		},
	},
	{
		Name:    "secrets",
		DocSlug: "secrets",
		Short:   "Set, rotate and audit encrypted secrets for apps and environments",
		Subcommands: []cliSub{
			{Name: "requirements", Short: "Manage local required secret names without reading or changing values", Subcommands: []cliSub{
				{Name: "check", Short: "Compare required names with a dotenv example offline", Notes: []string{"Exits 1 on differences or a missing declaration."}, Flags: []cliFlag{{Name: "from-env-file", Value: "PATH", Short: "dotenv example (default: .env.example at the requirements project root); compare names only"}}, Examples: []string{"gregale env requirement check", "gregale env requirement check --from-env-file config/example.env"}},
				{Name: "set", Short: "Replace the project declaration with validated, deduplicated names", Positionals: []string{"[<KEY>...]"}, Flags: []cliFlag{{Name: "dry-run", Bool: true, Short: "preview current/proposed names and differences without writing"}, {Name: "from-env-file", Value: "PATH", Short: "import key names from a local dotenv file; excludes positional names, never stores values"}}, Examples: []string{"gregale env requirement set DATABASE_URL API_KEY --dry-run", "gregale env requirement set --from-env-file .env.example --dry-run"}},
				{Name: "add", Short: "Append required names, skipping duplicates", Positionals: []string{"[<KEY>...]"}, Flags: []cliFlag{{Name: "dry-run", Bool: true, Short: "preview added names without writing"}, {Name: "from-env-file", Value: "PATH", Short: "merge key names from a local dotenv file; excludes positional names, never stores values"}}, Examples: []string{"gregale env requirement create REDIS_URL --dry-run", "gregale env requirement create --from-env-file .env.example --dry-run"}},
				{Name: "remove", Short: "Remove declared names; unknown names fail without changes", Positionals: []string{"<KEY>..."}, Flags: []cliFlag{{Name: "dry-run", Bool: true, Short: "preview removed names and explicit-empty outcome without writing"}}, Examples: []string{"gregale env requirement delete OLD_API_KEY --dry-run"}},
				{Name: "show", Short: "Show required names, declaration status, and source path"},
				{Name: "clear", Short: "Remove the local declaration of required names", Notes: []string{"Without one, completeness is unknown."}},
			}},
			{Name: "defaults", Short: "Show or manage local saved secret comparison scopes", Examples: []string{"gregale secrets defaults", "gregale secrets defaults --help"}, Subcommands: []cliSub{
				{Name: "set", Short: "Replace saved comparison scope names", Flags: []cliFlag{{Name: "environments", Value: "SCOPE,...", Short: "comma-separated scope names; 1–10 distinct names"}}},
				{Name: "show", Short: "Show saved scopes and their source file"},
				{Name: "clear", Short: "Remove only the local comparison defaults"},
			}},
			{Name: "check", Short: "Check required secrets and delivery evidence without values", Examples: []string{"gregale env check", "gregale env check --app my-api --required DATABASE_URL", "gregale env check --required-file .gregale/required-secrets.json"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked app)", Value: "slug"},
				{Name: "scope", Short: "single environment scope (defaults to linked environment)", Value: "SCOPE"},
				{Name: "required", Short: "required secret key name (repeatable)", Value: "KEY", Repeatable: true},
				{Name: "required-file", Short: "explicit JSON array of required keys; overrides project discovery", Value: "PATH"},
				{Name: "missing-template", Short: "create a new private dotenv file containing only missing required names with empty values", Value: "PATH"},
				{Name: "environments", Short: "compare required names across explicit scopes or saved local scopes; excludes scope/template flags", Value: "SCOPE,...|saved"},
			}},
			{Name: "refs", Short: "Manage destination-to-source names in a registered environment", Subcommands: []cliSub{
				{Name: "list", Short: "List reference names and shared environment-key quota", Examples: []string{"gregale env ref list --app my-api --env production"}, Flags: secretReferenceCLIFlags()},
				{Name: "set", Short: "Select an existing scoped secret; respects Git field ownership", Examples: []string{"gregale env ref set --app my-api --env production DATABASE_URL=secret:DATABASE_PRIMARY"}, Positionals: []string{"<KEY=secret:NAME>"}, Flags: secretReferenceCLIFlags()},
				{Name: "unset", Short: "Suppress a secret destination and keep the sealed source", Notes: []string{"Applies to a primary workload destination."}, Examples: []string{"gregale env ref unset --app my-api --env production DATABASE_URL"}, Positionals: []string{"<KEY>"}, Flags: secretReferenceCLIFlags()},
			}},
			{Name: "list", Short: "List sealed secrets", Notes: []string{"Delivery counts describe runtime-start delivery; runtime reload and application acknowledgement are separate evidence in each row, and delivery does not confirm that the application adopted a value."}, Examples: []string{"gregale env list --app my-api", "gregale env list --app my-api --env __all__", "gregale env list --app my-api --class ephemeral", "gregale env list --app my-api --older-than 90d"}, Flags: []cliFlag{
				{Name: "key", Short: "include an exact secret key name (repeatable)", Value: "KEY", Repeatable: true},
				{Name: "watch", Short: "follow metadata changes; JSON emits snapshot/change/unavailable events", Bool: true},
				{Name: "interval", Short: "watch poll interval (1s to 1h; default 5s)", Value: "DURATION"},
				{Name: "timeout", Short: "watch duration (zero until interrupted); expiry exits 124", Value: "DURATION"},
				{Name: "delivery-status", Short: "filter runtime-start delivery; unknown includes missing or inconsistent current-version evidence", Value: "STATUS", ClosedSet: secretDeliveryFilterValues},
				{Name: "app", Short: "app slug (defaults to linked project app)", Value: "slug"},
				{Name: "scope", Short: "env scope filter (defaults to linked project environment)", Value: "SCOPE|__all__"},
				{Name: "class", Short: "filter by snapshot-retention class", Value: "CLASS", ClosedSet: []string{api.SecretClassPersistent, api.SecretClassEphemeral}},
				{Name: "older-than", Short: "filter to secrets not updated within a duration (for example 90d or 2160h); unknown timestamps are excluded", Value: "DURATION"},
			}},
			{Name: "set", Short: "Set a sealed secret", Examples: []string{"gregale env set --file secrets.env --dry-run", "gregale env set --app my-api --interactive", "gregale env set --app my-api DATABASE_URL=\"$DATABASE_URL\"", "printf '%s\\n' \"DATABASE_URL=$DATABASE_URL\" | gregale env set --app my-api --from-stdin", "gregale env set --app my-api DATABASE_URL=\"$DATABASE_URL\" --restart", "gregale env set --app my-api SESSION_TOKEN=\"$SESSION_TOKEN\" --class ephemeral"}, Positionals: []string{"[<slug>]", "[<KEY=VALUE>...]"}, Flags: []cliFlag{
				{Name: "wait-for-ack", Short: "wait for application acknowledgements for all updated keys", Bool: true},
				{Name: "timeout", Short: "restart and acknowledgement wait limit after saving (default 2m; requires --wait-for-ack)", Value: "DURATION"},
				{Name: "dry-run", Short: "validate local input and preview keys and runtime options without API requests or changes", Bool: true},
				{Name: "app", Short: "app slug (defaults to linked project app)", Value: "slug"},
				{Name: "interactive", Short: "enter hidden values and confirm names, scope, and retention before saving", Bool: true},
				{Name: "from-stdin", Short: "read KEY=VALUE pairs from stdin"},
				{Name: "file", Short: "read a private KEY=VALUE file; excludes stdin, interactive input, and positional pairs", Value: "PATH"},
				{Name: "scope", Short: "env scope to write (defaults to linked project environment)", Value: "SCOPE"},
				{Name: "class", Short: "retention: persistent by default; ephemeral values make every wake a slower cold start; omission keeps an existing class", Value: "CLASS", ClosedSet: []string{api.SecretClassPersistent, api.SecretClassEphemeral}},
				{Name: "restart", Short: "restart the app and apply updated secrets now"},
				{Name: "no-guard", Short: "do not open a config guard for this change", Bool: true},
				{Name: "plain", Short: "store KEY=VALUE as a readable, non-secret variable (shown by env list); refuses values that look like credentials", Bool: true},
				{Name: "rotate-every", Short: "also set a rotation policy for each key, such as 90d", Value: "INTERVAL"},
			}},
			{Name: "unset", Short: "Remove named secrets or plain variables (alias: rm)", Examples: []string{"gregale env unset OLD_TOKEN UNUSED_KEY --dry-run", "gregale env unset --app my-api --plain LOG_LEVEL", "gregale env unset --app my-api --interactive", "gregale env unset --app my-api OLD_API_KEY", "gregale env unset --app my-api OLD_API_KEY --env staging", "gregale env unset --app my-api OLD_API_KEY --wait-for-ack", "gregale env unset --app my-api OLD_API_KEY --restart"}, Positionals: []string{"[<KEY>...]"}, Flags: []cliFlag{
				{Name: "dry-run", Short: "validate local input and preview keys and runtime options without API requests or changes", Bool: true},
				{Name: "interactive", Short: "choose a secret name, review scope and runtime options, and confirm removal", Bool: true},
				{Name: "app", Short: "app slug (defaults to linked project app)", Value: "slug"},
				{Name: "scope", Short: "env scope to delete from (defaults to linked project environment)", Value: "SCOPE"},
				{Name: "restart", Short: "restart the app so running instances drop the removed secret now"},
				{Name: "wait-for-ack", Short: "wait until every active authorized runtime confirms it removed the secret"},
				{Name: "timeout", Short: "maximum time to wait for runtime acknowledgements (requires --wait-for-ack)", Value: "DURATION"},
				{Name: "no-guard", Short: "do not open a config guard for this change", Bool: true},
				{Name: "purge-history", Short: "also delete the key's retained earlier values (kept 30 days for rollback), e.g. after a leak", Bool: true},
				{Name: "plain", Short: "remove plain (readable) variables instead of sealed secrets", Bool: true},
				{Name: "yes", Short: "accepted for scripts; removing named keys does not prompt", Bool: true},
			}},
			{Name: "list-all", Short: "List every secret across apps", Examples: []string{"gregale secrets list-all --class ephemeral", "gregale secrets list-all --older-than 90d"}, Flags: []cliFlag{
				{Name: "before", Short: "pagination cursor from a previous call's next_before", Value: "slug|key"},
				{Name: "limit", Short: "page size (1..100; server caps at 100)", Value: "N"},
				{Name: "class", Short: "filter this page by snapshot-retention class", Value: "CLASS", ClosedSet: []string{api.SecretClassPersistent, api.SecretClassEphemeral}},
				{Name: "older-than", Short: "filter this page to secrets not updated within a duration; unknown timestamps are excluded", Value: "DURATION"},
			}},
			{Name: "audit", Short: "Audit secret value age without exposing values", Notes: []string{
				"Without --older-than, reports every key with a rotation policy (see `gregale secrets rotation`): app secrets, secret-group values and project environment secrets.",
				"Age is when the value last changed in Gregale, not provider rotation time; platform-managed credentials are skipped.",
			}, Examples: []string{"gregale env audit", "gregale env audit --fail-on-stale --json", "gregale env audit --older-than 90d", "gregale env audit --older-than 90d --fail-on-stale --json"}, Flags: []cliFlag{
				{Name: "older-than", Short: "report app secrets whose value has not changed within this age instead (for example 90d or 2160h)", Value: "DURATION"},
				{Name: "fail-on-stale", Short: "exit non-zero when any key is overdue (or, with --older-than, older than the threshold)"},
				{Name: "org", Value: "ORG", Short: "without --older-than: audit an organization's keys"},
			}},
			{Name: subRotate, Short: "Rotate a secret and optionally wait for runtime application", Examples: []string{"printf '%s\\n' \"DATABASE_URL=$DATABASE_URL\" | gregale env rotate --app my-api --from-stdin --restart --wait-for-ack", "printf '%s\\n' \"DATABASE_URL=$DATABASE_URL\" | gregale env rotate --app my-api --from-stdin --env production --restart --wait-for-ack --timeout 5m", "gregale env rotate --undo STRIPE_SECRET_KEY --app my-api"}, Positionals: []string{"[<KEY=VALUE>|<KEY>]"}, Flags: []cliFlag{
				{Name: "dry-run", Short: "validate local input and preview keys and runtime options without API requests or changes", Bool: true},
				{Name: "app", Short: "app slug (defaults to linked project app)", Value: "slug"},
				{Name: "from-stdin", Short: "read one KEY=VALUE pair from stdin"},
				{Name: "scope", Short: "env scope to rotate (defaults to linked project environment)", Value: "SCOPE"},
				{Name: "restart", Short: "restart the app and apply the rotated secret now"},
				{Name: "wait-for-ack", Short: "wait until every active authorized runtime confirms it applied the secret; needs com.gregale.secret-reload-signal, even with --restart"},
				{Name: "timeout", Short: "maximum time to wait for application acknowledgements (requires --wait-for-ack)", Value: "DURATION"},
				{Name: "undo", Short: "restore KEY's previous value from its retained history (kept 30 days) instead of setting a new one", Bool: true},
			}},
			{Name: "rotation", Short: "Set how often secret values should be rotated", Notes: []string{
				"A policy only reports: overdue keys are flagged in listings, audits, deploy output and the weekly digest. Nothing is rotated or blocked.",
				"A key's own policy wins over the owner default (--default).",
			}, Subcommands: []cliSub{
				{Name: "set", Short: "Rotate a key (or, with --default, every key) every interval", Positionals: []string{"[KEY]"}, Flags: secretRotationSetFlags,
					Examples: []string{"gregale secrets rotation set STRIPE_KEY --app api --every 90d", "gregale secrets rotation set STRIPE_KEY --group stripe-live --every 30d", "gregale secrets rotation set DATABASE_PASSWORD --project shop --env production --every 12w", "gregale secrets rotation set --default --every 180d"}},
				{Name: "clear", Short: "Remove a key's policy, or the owner default", Positionals: []string{"[KEY]"}, Flags: secretRotationTargetFlags},
				{Name: "list", Short: "List rotation policies", Flags: secretGroupOrgFlags},
			}},
		},
	},
	// operator-side verbs (sign-keys, node-key) moved to gregalectl
	// in PR-6.5; see cmd/gregale/constants.go for the dispatch consts.
	{
		Name:    "slo",
		DocSlug: "slo",
		Short:   "Show an app's SLO panel for a time window",
		Flags: []cliFlag{
			{Name: "window", Short: "window (1h|24h|7d)", Value: "WINDOW", ClosedSet: []string{"1h", "24h", "7d"}},
		},
		Positionals: []string{"[<slug>]"},
	},
	{
		Name:      statusLiteral,
		DocSlug:   "status",
		Short:     "Show what this checkout targets, or Gregale's platform status",
		HelpNotes: []string{"In a linked checkout (or with --app), shows the project, app, environment, state and account. Elsewhere, and with --platform, shows Gregale's platform status."},
		Examples:  []string{"gregale status", "gregale status --app my-api", "gregale status --platform"},
		Flags: []cliFlag{
			{Name: "app", Short: "show this app instead of the linked one", Value: "SLUG"},
			{Name: "platform", Short: "show Gregale's platform status", Bool: true},
		},
	},
	{
		Name:      "tail",
		DocSlug:   "tail",
		Short:     "Watch async invocations finish across your account in real time",
		HelpNotes: []string{"This shows invocation results, not app output or HTTP requests; for those, run `gregale logs --follow`."},
		// The stream is always followed; there is no --follow flag on
		// cmdTail (commands5.go) and the manifest must not invent one.
		Positionals: []string{"[<slug>]"},
		Flags: []cliFlag{
			{Name: "app", Short: "filter to a single app slug (optional)", Value: "slug"},
			{Name: "include-stateless", Short: "also print stateless.advisory frames (default: hide)"},
		},
	},
	{
		Name:    dispatchTrustedPublishers,
		DocSlug: "trusted-publishers",
		Short:   "Manage public keys trusted to sign an app's images",
		Subcommands: []cliSub{
			{Name: "add", Short: "Add a trusted publisher", Positionals: []string{"<slug>", "<name>", "<pub.pem>"}},
			{Name: "remove", Short: "Remove a trusted publisher", Positionals: []string{"<slug>", "<name>"}},
			{Name: "list", Short: "List trusted publishers", Positionals: []string{"<slug>"}},
		},
	},
	{
		Name:    "usage",
		DocSlug: "usage",
		Short:   "Show this month's usage, or daily, storage and summary views",
		Subcommands: []cliSub{
			{Name: "daily", Short: "Per-day breakdown", Flags: []cliFlag{usageDayFlag}},
			{Name: "storage", Short: "Per-app storage bytes", Flags: []cliFlag{usageDayFlag}},
			{Name: "object-storage", Short: "Account object storage observations, safety policy and billing state"},
			{Name: "summary", Short: "Account roll-up", Flags: []cliFlag{usageMonthFlag}},
		},
		// --day belongs to daily and storage; usage itself reads only --month.
		Flags: []cliFlag{usageMonthFlag},
	},
	{
		Name:    "version",
		DocSlug: "version",
		Short:   "Print the CLI version",
	},
	{
		Name:    "functions",
		DocSlug: "functions",
		Short:   "Generate typed clients for calls between a project's functions",
		Subcommands: []cliSub{
			{Name: "types", Short: "Write each function's typed client from its project's schemas",
				Examples: []string{"gregale function types", "gregale function types --check"},
				Notes: []string{
					"Node functions get gregale-functions.d.ts and Python functions get gregale_functions.py in their root, typed for the functions they may call.",
					"gregale deploy refreshes files that already exist when a schema changed; --check fails without writing, for CI.",
				},
				Flags: []cliFlag{
					{Name: "path", Value: "DIR", Short: "functions project directory (default: the current one)"},
					{Name: "check", Bool: true, Short: "write nothing; exit 1 when a generated file is missing or out of date"},
				}},
		},
	},
	{
		Name:     "update",
		DocSlug:  "update",
		Short:    "Update the CLI to the newest release",
		Examples: []string{"gregale update", "gregale update --check", "gregale update --version v0.1.18"},
		HelpNotes: []string{
			"Stable installs follow the newest stable release; prerelease installs follow the newest release.",
			"The download is verified against the release's CLI-SHA256SUMS and must run before it replaces this binary.",
			"An npm install prints the npm command instead of replacing files npm owns.",
		},
		Flags: []cliFlag{
			{Name: "check", Bool: true, Short: "report whether a newer release exists without installing it"},
			{Name: "version", Value: "TAG", Short: "install this exact release tag, including an older one"},
		},
	},
	{
		Name:     "config",
		DocSlug:  "config",
		Short:    "Show or change non-secret local CLI settings",
		Examples: []string{"gregale config", "gregale config list", "gregale config --help"},
		Subcommands: []cliSub{
			{Name: "get", Short: "Show one effective setting", Positionals: []string{"<api-base|json>"}},
			{Name: "set", Short: "Persist one non-secret setting", Positionals: []string{"<api-base|json>", "<value>"}},
			{Name: "list", Short: "Show all effective settings"},
			{Name: "explain", Short: "Show where a CLI target or project setting comes from", Positionals: []string{"<key>"}, Notes: []string{
				"Keys: project, app, environment, service_policy, services.<name>.service_policy, services.<name>.visibility, services.<name>.depends_on, api-base, json.",
				"Lists every layer in precedence order (flag, .gregale/project.json, gregale.yaml `project:`, Compose x-gregale-*, .gregale/project.yaml) and marks the one that wins.",
				"Runs locally; nothing is uploaded.",
			}, Examples: []string{"gregale config explain app", "gregale config explain services.api.visibility"}},
		},
	},
	{
		Name:    "wake-timeline",
		DocSlug: "wake-timeline",
		Short:   "Show the step-by-step timeline of one app wake",
		Flags: []cliFlag{
			{Name: "app", Short: "app slug (alternative to the leading slug positional)", Value: "SLUG"},
			{Name: "since", Short: "RFC3339 timestamp", Value: "RFC3339"},
			{Name: "limit", Short: "page size (1..1000)", Value: "N"},
			{Name: "all", Short: "walk every page"},
			{Name: "verbose", Short: "show detailed restore phases in human output"},
		},
		Positionals: []string{"[<slug>]", "<wake-id>"},
	},
	{
		Name:    "throttle-suggestions",
		DocSlug: "throttle-suggestions",
		Short:   "Suggest per-route rate limits and preview their effect",
		Flags: []cliFlag{
			{Name: "range", Short: "observation window (" + strings.Join(appmetrics.Ranges(), "|") + ")", Value: "WINDOW", ClosedSet: appmetrics.Ranges()},
			{Name: "dry-run", Short: "enable the dry-run preview pass (requires --candidate-rps)"},
			{Name: "candidate-rps", Short: "candidate rate-limit rps for the dry-run preview", Value: "N"},
			{Name: "candidate-burst", Short: "candidate burst for the dry-run preview", Value: "N"},
		},
		Positionals: []string{"<slug>"},
	},
	{
		Name:     "mail",
		DocSlug:  "mail-dry-run",
		Short:    "Render every mail template against a fixture account as JSON",
		Audience: cliAudienceOperator,
		Subcommands: []cliSub{
			{Name: "dry-run", Short: "render every mail template against a fixture; print wire JSON"},
		},
		Flags: []cliFlag{
			{Name: "unsubscribe-url", Short: "List-Unsubscribe URL (RFC 8058); empty disables the header", Value: "URL"},
		},
	},
	{
		Name:        "wake",
		DocSlug:     "park-wake",
		Short:       "Wake a parked app before traffic arrives",
		Positionals: []string{"<slug>"},
		Flags: []cliFlag{
			{Name: "wait", Short: "wait for the requested wake to reach running"},
			{Name: "timeout", Short: "maximum time to wait for the requested wake (default 1m)", Value: "DURATION"},
			{Name: "poll-interval", Short: "interval between instance status checks (default 250ms)", Value: "DURATION"},
		},
		Examples: []string{"gregale app wake my-api", "gregale app wake --wait --timeout 2m my-api"},
	},
	{
		Name:        "wake-ahead",
		DocSlug:     "service-wake-ahead",
		Short:       "Wake the services an app calls while the app itself wakes",
		Positionals: []string{"<slug>", "[on|off]"},
		Examples:    []string{"gregale app wake-ahead my-api", "gregale app wake-ahead my-api on", "gregale app wake-ahead my-api off --json"},
	},
	{
		Name:    "traffic",
		DocSlug: "traffic",
		Short:   "Split traffic between an app's deployments",
		Subcommands: []cliSub{
			{
				Name:  "set",
				Short: "Set the traffic split for a deployment",
				// hunt #8: the slug is accepted only before the flags; listing it
				// as a positional rendered it after them, an order the parser
				// rejects.
				Examples: []string{
					"gregale release traffic set my-api --release v7 --percent 30",
					"gregale release traffic set --app my-api --release v7 --percent 30",
				},
				Flags: []cliFlag{
					{Name: "app", Short: "app slug; only needed to resolve a vN revision outside a linked project", Value: "SLUG"},
					{Name: "deployment", Short: "deployment id or vN revision to set the traffic split on", Req: true, Value: "ID"},
					{Name: "percent", Short: "traffic weight in [0, 100]; -1 = unset (server default 100)", Req: true, Value: "N"},
				},
			},
			{
				Name:  "promote",
				Short: "Promote a live deployment to 100% production traffic",
				Examples: []string{
					"gregale release traffic promote my-api --release v7",
					"gregale release traffic promote --app my-api --release v7 --if-serving v6",
					"gregale release traffic promote --app my-api --release v7 --at 09:00",
				},
				Flags: []cliFlag{
					{Name: "app", Short: "app slug; only needed to resolve a vN revision outside a linked project", Value: "SLUG"},
					{Name: "deployment", Short: "deployment id or vN revision to promote", Req: true, Value: "ID"},
					{Name: "at", Short: "start the release's rollout at this time instead of now: +2h, 09:00, \"2026-10-22 09:00\" (local) or RFC 3339", Value: "WHEN"},
					{Name: "release-notify", Short: "Slack or email channels told when the scheduled release starts or cannot start (with --at)", Value: "CHANNEL,..."},
					{Name: "if-serving", Short: "require this deployment id or vN revision to remain at 100% traffic", Value: "ID"},
					{Name: "max-event-loss", Short: "enforce an event loss budget at immediate production cutover", Value: "N"},
					{Name: "event-history-from", Short: "inclusive acceptance timestamp for the cutover check", Value: "RFC3339"},
					{Name: "event-history-until", Short: "exclusive acceptance timestamp for the cutover check", Value: "RFC3339"},
					{Name: "event-history-limit", Short: "bound the retained-event scan (default 50, maximum 100)", Value: "N"},
					{Name: "require-bindings", Short: "enforce a bindings check at the server's traffic write"},
					{Name: "max-verification-age", Short: "maximum probe age (default 10m); requires --require-bindings", Value: "DURATION"},
					{Name: "allow-unsupported", Short: "waive unsupported queue/outbound probes; requires --require-bindings"},
					{Name: "require-application-ack", Short: "require current application acknowledgements; requires --require-bindings"},
					{Name: "route-removal-mode", Short: "opt-in CLI gate: report or enforce; requires --app and --if-serving", Value: "MODE", ClosedSet: []string{"report", "enforce"}},
					{Name: "route-readiness", Short: "readiness JSON for the serving deployment", Value: "PATH"},
					{Name: "route-mapping", Short: "reviewed successor mapping JSON", Value: "PATH"},
					{Name: "route-owner-approval", Short: "owner attestation bound to this exact change", Value: "PATH"},
					{Name: "route-evidence-max-age", Short: "maximum evidence age (default and maximum 72h)", Value: "DURATION"},
				},
			},
			{
				Name:        "status",
				Short:       "Show live deployment traffic weights for an app",
				Positionals: []string{"<slug>"},
			},
			{
				Name:        "rollback",
				Short:       "Undo a traffic split: all traffic back to the earlier release",
				Positionals: []string{"<slug>"},
				Notes: []string{
					"It acts on one environment: --env, or the only one the app is live in.",
					"While a canary rollout runs there, this aborts it, as gregale rollouts recover --action abort does.",
					"Otherwise the release with the largest share of the split gets 100%; --to names another live release, and a tie needs it.",
					"It refuses if the traffic changes between reading and writing; run it again after checking release traffic status.",
					"When one release already serves everything, use gregale rollback to go back to an earlier one.",
				},
				Examples: []string{
					"gregale release traffic rollback my-api",
					"gregale release traffic rollback my-api --to v6",
				},
				Flags: []cliFlag{
					{Name: "app", Short: "app slug", Value: "SLUG"},
					{Name: "env", Short: "environment whose split to undo", Value: "SCOPE"},
					{Name: "to", Short: "release to give all traffic; default: the largest share", Value: "ID"},
					{Name: "reason", Short: "reason recorded when a canary rollout is aborted", Value: "TEXT"},
				},
			},
		},
	},
	{
		Name:    "log-drains",
		DocSlug: "log-drains",
		Short:   "Ship app runtime logs to an HTTP JSON or OTLP endpoint",
		Subcommands: []cliSub{
			{Name: "list", Short: "List an app's log drains", Positionals: []string{"[<slug>]"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Value: "SLUG"},
			}, Examples: []string{"gregale logs drain list --app my-app"}},
			{Name: "add", Short: "Add a log drain; the credential is read from an environment variable", Positionals: []string{"[<slug>]"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Value: "SLUG"},
				{Name: "url", Short: "destination URL", Value: "URL", Req: true},
				{Name: "kind", Short: "destination format (default http_json)", Value: "KIND", ClosedSet: []string{"http_json", "otlp"}},
				{Name: "auth-header-env", Short: "environment variable holding the Authorization value ('Bearer …') or one 'Name: value' header", Value: "ENV"},
				{Name: "disabled", Short: "create the drain disabled"},
			}, Examples: []string{"LOG_TOKEN='Bearer …' gregale logs drain create --app my-app --url https://logs.example.com/ingest --auth-header-env LOG_TOKEN"}},
			{Name: "get", Short: "Show one log drain (credential masked)", Positionals: []string{"[<slug>]"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Value: "SLUG"},
				{Name: "id", Short: "log drain id", Value: "ID", Req: true},
			}},
			{Name: "health", Short: "Show delivery health: queue, delivered, failed and last error", Positionals: []string{"[<slug>]"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Value: "SLUG"},
				{Name: "id", Short: "log drain id", Value: "ID", Req: true},
			}, Examples: []string{"gregale logs drain health --app my-app --id <drain-id>"}},
			{Name: "update", Short: "Change a drain's URL or credential, or pause and resume it", Positionals: []string{"[<slug>]"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Value: "SLUG"},
				{Name: "id", Short: "log drain id", Value: "ID", Req: true},
				{Name: "url", Short: "new destination URL", Value: "URL"},
				{Name: "auth-header-env", Short: "environment variable holding the new Authorization value ('Bearer …') or one 'Name: value' header", Value: "ENV"},
				{Name: "enable", Short: "resume delivery"},
				{Name: "disable", Short: "pause delivery"},
			}},
			{Name: "rm", Short: "Delete a log drain", Positionals: []string{"[<slug>]"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Value: "SLUG"},
				{Name: "id", Short: "log drain id", Value: "ID", Req: true},
				{Name: "yes", Bool: true, Short: "confirm deletion without prompting"},
			}},
		},
	},
	{
		Name:      "mirror",
		DocSlug:   "mirror",
		Short:     "Mirror live traffic to a deployment and replay sanitized requests",
		HelpNotes: []string{"Pro and Scale plans only. Rules default to 5% and mirror only safe methods; bodies over 64 KiB are skipped, and raw bodies are never retained."},
		Subcommands: []cliSub{
			{Name: "list", Short: "List mirror rules", Flags: []cliFlag{
				{Name: "app", Short: "app slug", Req: true, Value: "slug"},
			}},
			{Name: "create", Short: "Create a mirror rule", Flags: []cliFlag{
				{Name: "app", Short: "app slug", Req: true, Value: "slug"},
				{Name: "source", Short: "source deployment id or vN revision (live)", Req: true, Value: "ID"},
				{Name: "mirror", Short: "mirror deployment id or vN revision (live; same app)", Req: true, Value: "ID"},
				{Name: "percent", Short: "fan-out percent in [0, 100]; defaults to a 5% sample", Value: "N"},
				{Name: "include-body", Short: "compare response values using hashes; raw response bodies are never retained"},
				{Name: "allow-unsafe-methods", Short: "also mirror POST, PUT, PATCH, and DELETE; these can cause side effects"},
				{Name: "redact-header", Short: "extra header name to redact (repeatable)", Value: "NAME"},
			}},
			{Name: "info", Short: "Show one mirror rule", Flags: []cliFlag{
				{Name: "app", Short: "app slug", Req: true, Value: "slug"},
				{Name: "id", Short: "mirror rule id", Req: true, Value: "ID"},
			}},
			{Name: "update", Short: "Patch a mirror rule (patch semantics)", Flags: []cliFlag{
				{Name: "app", Short: "app slug", Req: true, Value: "slug"},
				{Name: "id", Short: "mirror rule id", Req: true, Value: "ID"},
				{Name: "percent", Short: "new percent in [0, 100]", Value: "N"},
				{Name: "enable", Short: "enable the rule (mutually exclusive with --disable)"},
				{Name: "disable", Short: "disable the rule (mutually exclusive with --enable)"},
				{Name: "include-body", Short: "enable body-hash comparison (mutually exclusive with --no-include-body)"},
				{Name: "no-include-body", Short: "disable body-hash comparison"},
				{Name: "allow-unsafe-methods", Short: "also mirror POST, PUT, PATCH, and DELETE"},
				{Name: "safe-methods-only", Short: "skip POST, PUT, PATCH, and DELETE"},
				{Name: "redact-header", Short: "extra header name to redact (repeatable)", Value: "NAME"},
				{Name: "clear-redact", Short: "clear the customer's redact_headers list (drop to always-stripped only)"},
			}},
			{Name: "rm", Short: "Delete a mirror rule", Flags: []cliFlag{
				{Name: "app", Short: "app slug", Req: true, Value: "slug"},
				{Name: "id", Short: "mirror rule id", Req: true, Value: "ID"},
			}},
			{Name: "summary", Short: "Aggregate mirror drift counts over a window", Flags: []cliFlag{
				{Name: "app", Short: "app slug", Req: true, Value: "slug"},
				{Name: "id", Short: "mirror rule id", Req: true, Value: "ID"},
				{Name: "window", Short: "summary window: 1h | 24h | 7d (default 1h)", Value: "WINDOW", ClosedSet: []string{"1h", "24h", "7d"}},
			}},
			{Name: "replay", Short: "Replay a sanitized historical request corpus", Flags: []cliFlag{
				{Name: "app", Short: "app slug", Req: true, Value: "slug"},
				{Name: "id", Short: "mirror rule id", Req: true, Value: "ID"},
				{Name: "file", Short: "corpus JSON file, or - for stdin", Req: true, Value: "PATH"},
				{Name: "allow-unsafe-methods", Short: "allow POST, PUT, PATCH, and DELETE"},
			}},
		},
	},
	{
		Name:    "cache",
		DocSlug: "cache",
		Short:   "Cache, refresh, verify, or purge an app's responses at the edge",
		Subcommands: []cliSub{
			{Name: "GET", Short: "Cache GET responses for a route", Positionals: []string{"<path>", "for", "<duration>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project context)", Value: "SLUG"},
				{Name: "host", Short: "hostname override", Value: "HOST"},
				{Name: "stale-while-revalidate", Short: "serve stale while refreshing", Value: "DURATION"},
				{Name: "stale-if-error", Short: "serve stale when the origin fails", Value: "DURATION"},
				{Name: "vary-on", Short: "header included in the cache key", Value: "HEADER", ClosedSet: []string{"Accept-Language", "Accept-Encoding"}},
				{Name: "priority", Short: "match priority (lower wins)", Value: "N"},
			}},
			{Name: "HEAD", Short: "Cache HEAD responses for a route", Positionals: []string{"<path>", "for", "<duration>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project context)", Value: "SLUG"},
				{Name: "host", Short: "hostname override", Value: "HOST"},
				{Name: "stale-while-revalidate", Short: "serve stale while refreshing", Value: "DURATION"},
				{Name: "stale-if-error", Short: "serve stale when the origin fails", Value: "DURATION"},
				{Name: "vary-on", Short: "header included in the cache key", Value: "HEADER", ClosedSet: []string{"Accept-Language", "Accept-Encoding"}},
				{Name: "priority", Short: "match priority (lower wins)", Value: "N"},
			}},
			{Name: "purge", Short: "Purge cached responses for one app", Positionals: []string{"[<slug>]"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project context)", Value: "SLUG"},
				{Name: "path", Short: "optional normalized request path glob", Value: "GLOB"},
				{Name: "tag", Short: "optional cache tag", Value: "TAG"},
			}},
			{Name: "refresh", Short: "Publish a group of cached responses and wait for gateway confirmation", Positionals: []string{"[<slug>]"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project context)", Value: "SLUG"},
				{Name: "path", Short: "exact public GET path (repeat)", Value: "PATH"},
				{Name: "rule", Short: "32-character cache rule ID (repeat when publishing)", Value: "ID"},
				{Name: "host", Short: "verified hostname (defaults to the app's Gregale hostname)", Value: "HOST"},
				{Name: "expect-release", Short: "expected X-Content-Version on every selected origin response", Value: "ID"},
				{Name: "retain-previous", Short: "keep an eligible previous verified snapshot for undo", Bool: true},
				{Name: "allow-wake", Short: "allow the refresh to wake a parked app", Bool: true},
				{Name: "wait", Short: "maximum time for gateway confirmation (default 2m, 0 to return immediately)", Value: "DURATION"},
				{Name: "idempotency-key", Short: "key to reuse when retrying the same submission", Value: "KEY"},
				{Name: "receipt", Short: "resume checking a receipt with one --rule", Value: "UUID"},
			}, Examples: []string{
				"gregale edge cache refresh shop --path /api/pricing --path /api/plans --expect-release pricing-42 --retain-previous --wait 2m",
				"gregale edge cache refresh shop --rule 11111111111111111111111111111111 --receipt 8acb4147-2e44-4dee-a5f6-f8d482b199df",
			}},
			{Name: "verify", Short: "Check the current cached version against a confirmed refresh receipt", Positionals: []string{"[<slug>]"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug (defaults to linked project context)", Value: "SLUG"},
				{Name: "rule", Short: "cache rule UUID from the receipt", Value: "ID", Req: true},
				{Name: "receipt", Short: "confirmed cache refresh receipt ID", Value: "UUID", Req: true},
				{Name: "min-fresh-for", Short: "minimum remaining freshness on every gateway", Value: "DURATION"},
				{Name: "wait", Short: "time to retry temporary gateway failures (0 for one check)", Value: "DURATION"},
			}, Examples: []string{
				"gregale edge cache verify shop --rule 11111111-1111-1111-1111-111111111111 --receipt 8acb4147-2e44-4dee-a5f6-f8d482b199df --json",
				"gregale edge cache verify shop --rule 11111111-1111-1111-1111-111111111111 --receipt 8acb4147-2e44-4dee-a5f6-f8d482b199df --min-fresh-for 30s --json",
				"gregale edge cache verify shop --rule 11111111-1111-1111-1111-111111111111 --receipt 8acb4147-2e44-4dee-a5f6-f8d482b199df --wait 45s --json",
			}, Notes: []string{
				"Checks every receipt route on the serving gateways using cache metadata, without waking the app.",
				"Use --min-fresh-for to also require a positive freshness window, rounded up to whole seconds.",
				"Use --wait to retry temporary gateway failures after reading the receipt. Each retry checks all routes again.",
				"Exits 0 on success, 10 for a version mismatch, 11 for an incomplete check, or 12 for a freshness failure.",
			}},
		},
	},
	{
		Name:    dispatchUploadCache,
		DocSlug: "cli",
		Short:   "Inspect or clear saved state for resumable source uploads",
		Subcommands: []cliSub{
			{Name: "list", Short: "List resumable, stale, and orphaned cache entries"},
			{Name: "cleanup", Short: "Remove stale and excess state safely", Flags: []cliFlag{
				{Name: "older-than", Short: "maximum recovery-state age", Value: "D"},
				{Name: "max-entries", Short: "maximum recovery records to retain", Value: "N"},
				{Name: "dry-run", Short: "show actions without deleting files"},
			}},
		},
	},
	{
		Name:    "webhooks",
		DocSlug: "webhooks",
		Short:   "Manage release webhooks for apps and your account",
		Subcommands: []cliSub{
			{Name: "list", Short: "List an app's webhooks", Notes: []string{"The app defaults to the linked one."}, Positionals: []string{"[<slug>]"}, Flags: []cliFlag{{Name: "app", Short: "app slug (alternative to the positional)", Value: "slug"}}},
			{Name: "add", Short: "Add a webhook", Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "slug"}, {Name: "target-url", Short: "http(s) target URL (https recommended: deliveries are signed, not encrypted)", Req: true, Value: "URL"}, {Name: "event", Short: "event to deliver (repeat)", Value: "EVENT"}, {Name: "retry-policy", Short: "default|aggressive|none", Value: "POLICY"}, {Name: "delivery-format", Short: "json|cloudevents", Value: "FORMAT"}}},
			{Name: "info", Short: "Show one webhook", Positionals: []string{"<webhook-id>"}, Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "slug"}}},
			{Name: "update", Short: "Update one webhook", Positionals: []string{"<id>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Req: true, Value: "slug"},
				{Name: "target-url", Short: "new http(s) target URL", Value: "URL"},
				{Name: "retry-policy", Short: "new retry policy", Value: "POLICY", ClosedSet: []string{"default", "aggressive", "none"}},
				{Name: "delivery-format", Short: "new delivery format", Value: "FORMAT", ClosedSet: []string{"json", "cloudevents"}},
				{Name: "enable", Short: "enable the webhook"},
				{Name: "disable", Short: "disable the webhook"},
			}},
			{Name: "rm", Short: "Delete one webhook", Positionals: []string{"<id>"}, Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "slug"}, {Name: "yes", Short: "accepted for consistency; rm does not prompt", Bool: true}}},
			{Name: "deliveries", Short: "Show the delivery ledger", Positionals: []string{"<id>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Req: true, Value: "SLUG"},
				{Name: "status", Short: "filter delivery status", Value: "STATUS", ClosedSet: []string{"pending", "in_flight", "succeeded", "failed", "dead"}},
				{Name: "limit", Short: "page size (1..100, default 50)", Value: "N"},
				{Name: "page-size", Short: "alias for --limit", Value: "N"},
				{Name: "cursor", Short: "opaque continuation cursor", Value: "CURSOR"},
				{Name: "page-token", Short: "alias for --cursor", Value: "CURSOR"},
				{Name: "all", Short: "walk every page using --limit and --cursor"},
			}},
			{Name: "retry", Short: "Retry a failed delivery", Positionals: []string{"<webhook-id>", "<delivery-id>"}, Flags: []cliFlag{{Name: "app", Short: "app slug", Req: true, Value: "slug"}}},
			{Name: "rotate-secret", Short: "Rotate the webhook signing secret", Positionals: []string{"<webhook-id>"}, Flags: []cliFlag{
				{Name: "app", Short: "app slug", Req: true, Value: "slug"},
				{Name: "secret", Short: "replacement HMAC-SHA256 secret", Value: "VALUE"},
				{Name: "from-stdin", Short: "read the replacement secret from stdin"},
			}},
			accountWebhookCLISubcommand(),
			{Name: "inbound", Short: "List, re-key or delete a function's inbound webhook endpoints",
				Notes: []string{"update reads the provider's new signing secret from stdin or a variable, never an argument.", "A redeploy replaces an existing endpoint's signing secret with its signing_secret_env value only when GREGALE_APPLY_WEBHOOK_SECRETS=1 is set; otherwise use update."},
				Subcommands: []cliSub{
					{Name: "list", Short: "List the app's inbound webhook endpoints", Flags: []cliFlag{{Name: "app", Short: "app slug (defaults to the linked one)", Value: "slug"}}},
					{Name: "update", Short: "Replace an endpoint's signing secret", Positionals: []string{"<endpoint-id-or-name>"}, Flags: []cliFlag{
						{Name: "app", Short: "app slug (defaults to the linked one)", Value: "slug"},
						{Name: "from-stdin", Short: "read the new signing secret from stdin", Bool: true},
						{Name: "secret-env", Short: "read the new signing secret from this variable", Value: "NAME"},
					}},
					{Name: "delete", Short: "Delete an endpoint; its URL then answers 404", Positionals: []string{"<endpoint-id-or-name>"}, Flags: []cliFlag{
						{Name: "app", Short: "app slug (defaults to the linked one)", Value: "slug"},
						{Name: "yes", Short: "accepted for consistency; delete does not prompt", Bool: true},
					}},
				}},
		},
	},
	{
		Name:    "whoami",
		DocSlug: "auth",
		Short:   "Show the authenticated account",
	},
	{
		Name:     "claim",
		DocSlug:  "claimable-deploys",
		Short:    "Print a fresh claim link for an app deployed without an account",
		Examples: []string{"gregale account claim create", "gregale --json account claim create"},
		HelpNotes: []string{
			"Works only with the key an anonymous deploy saved; earlier claim links stop working.",
			"The person who opens the link and confirms an email address owns the app on the Free plan; the anonymous key then stops working.",
		},
	},

	{
		Name: "export", DocSlug: "cli-config", Short: "Verify and compare saved JSON Lines exports offline",
		Subcommands: []cliSub{{Name: "verify", Short: "Check a file against its saved completion receipt", Positionals: []string{"<FILE>"},
			Flags:    []cliFlag{{Name: "receipt", Value: "RECEIPT", Req: true, Short: "saved JSON completion receipt"}},
			Examples: []string{"gregale export verify builds.jsonl --receipt builds.receipt.json", "gregale --json export verify invocations.jsonl --receipt invocations.receipt.json"},
			Notes:    []string{"Runs offline without login. Compares SHA-256, exact bytes and JSON Lines record count; the receipt path is ignored.", "Exit 0 means all three checks matched; exit 1 means mismatch or invalid input. A valid comparison prints verified true or false; invalid input reports an error without a result.", "A receipt is an integrity reference, not a signature or a point-in-time API snapshot."}},
			{Name: "diff", Short: "Compare saved JSON Lines records by a unique key", Positionals: []string{"<BEFORE>", "<AFTER>"},
				Flags:    []cliFlag{{Name: "key", Value: "FIELD", Short: "unique top-level string or number field (default id)"}, {Name: "explain", Bool: true, Short: "show changed field paths and kinds without field values"}, {Name: "ignore-path", Value: "POINTER", Repeatable: true, Short: "ignore an exact JSON Pointer object field (repeatable)"}, {Name: "fail-on-change", Bool: true, Short: "exit 1 when added, removed or changed records exist"}},
				Examples: []string{"gregale export diff before.jsonl after.jsonl", "gregale --json export diff before.jsonl after.jsonl --key id --fail-on-change", "gregale --json export diff before.jsonl after.jsonl --explain", "gregale --json export diff before.jsonl after.jsonl --ignore-path /updated_at --explain --fail-on-change"},
				Notes:    []string{"Runs offline. Reports sorted added, removed and changed IDs and counts without row bodies. Duplicate record keys or object fields fail before output.", "Row and object-field order are ignored; array order is preserved. Numbers compare as exact decimal values without floating-point conversion.", "Comparisons exit 0 unless --fail-on-change is enabled and changes exist, then exit 1 with a result. Invalid input reports an error without a result.", "--explain adds JSON Pointer field paths and added/removed/changed kinds for changed IDs, without field values. Arrays and added/removed objects are reported at their parent field; the default report is unchanged.", "--ignore-path excludes exact object fields from comparison and explanations, and lists sorted unique ignored_paths in the report. The selected key cannot be ignored; array elements cannot be selected. Added and removed records remain visible."}},
		},
	},

	// Tier A8 surface — the two new commands this PR lands.
	{
		Name:    "completion",
		DocSlug: "completion",
		Short:   "Generate shell completion scripts or install them interactively",
		Subcommands: []cliSub{
			{Name: "install", Short: "Choose a shell, review files, and confirm completion setup", Examples: []string{"gregale completion install --interactive"}, Flags: []cliFlag{{Name: "interactive", Short: "guide shell completion installation", Bool: true, Req: true}}},
			{Name: "bash", Short: "Print the bash completion script"},
			{Name: "zsh", Short: "Print the zsh completion script"},
			{Name: "fish", Short: "Print the fish completion script"},
			{Name: "powershell", Short: "Print the powershell completion snippet"},
		},
	},
	{
		Name:        "man",
		DocSlug:     "man",
		Short:       "Print the CLI manual page, or one command's page",
		Positionals: []string{"<command>"},
	},
	{
		// ADR-20261112223000 §4: short task pages for agents and people.
		// ADR-20261123180000: any other text searches commands and docs.
		Name:        "guide",
		DocSlug:     "guide",
		Short:       "Task pages, or search commands and docs for a task in your own words",
		Positionals: []string{"[<task>|<question>]"},
		Examples:    []string{"gregale guide", "gregale guide private-services", `gregale guide "open an outbound tcp port"`},
		HelpNotes:   []string{"A question lists the matching commands, then docs sections from the docs shipped with this CLI and the live site. Preview pages show only when your account has that preview feature. GREGALE_DOCS_OFFLINE=1 skips the live site."},
		Flags:       []cliFlag{{Name: "json", Short: "print the pages or the search results as JSON", Bool: true}},
	},
}

// issueModeSubs lists the mode words of an issue command that takes its mode
// as its first argument (`debug issue lifecycle-alerts get`) as verbs sharing
// the command's flags, so the tree can name each mode (ADR-20261026145832).
// pairs alternates a mode word and its summary.
func issueModeSubs(flags []cliFlag, pairs ...string) []cliSub {
	subs := make([]cliSub, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		subs = append(subs, cliSub{Name: pairs[i], Short: pairs[i+1], Flags: flags})
	}
	return subs
}

var issueLifecycleAlertFlags = []cliFlag{{Name: "app", Value: "SLUG", Req: true}, {Name: "environments", Value: "ENVS", Short: "comma-separated exact names; empty means all"}, {Name: "cooldown-seconds", Value: "N", Short: "shared cooldown; zero disables throttling"}, {Name: "expected-revision", Value: "N", Short: "required when saving"}, {Name: "issue", Value: "UUID", Short: "existing issue for draft preview"}, {Name: "event", Value: "EVENT", Short: "created or regressed for preview"}}
var issueCompoundAlertFlags = []cliFlag{{Name: "app", Value: "SLUG", Req: true}, {Name: "key", Value: "KEY", Short: "stable rule key"}, {Name: "environment", Value: "NAME", Short: "exact environment; empty matches all"}, {Name: "minimum-events", Value: "N", Short: "event threshold in the shared window"}, {Name: "minimum-customers", Value: "N", Short: "verified distinct customer threshold in the shared window"}, {Name: "window-seconds", Value: "N"}, {Name: "cooldown-seconds", Value: "N"}, {Name: "enabled", Bool: true, ClosedSet: []string{"true", "false"}, Short: "use --enabled=false to disable a saved rule"}, {Name: "expected-revision", Value: "N", Short: "required for save/remove"}, {Name: "issue", Value: "UUID", Short: "existing issue for an unsaved preview"}}
var issueSourceMapFlags = []cliFlag{{Name: "app", Value: "SLUG", Req: true}, {Name: "deployment", Value: "UUID", Req: true}, {Name: "directory", Value: "PATH", Short: "deployed directory corresponding to the build scan root"}, {Name: "manifest-file", Value: "PATH", Short: "portable source-map manifest file"}}

func pipelineSetupCLIFlags() []cliFlag {
	return []cliFlag{{Name: "connection", Value: "UUID", Req: true, Short: "registered source connection"}, {Name: "tables", Value: "TABLES", Req: true, Short: "selected public tables"}, {Name: "read-subjects", Value: "SUBJECTS", Short: "trusted whole-table readers"}, {Name: "serving-file", Value: "FILE", Short: "column and tenant access contract"}, {Name: "database", Value: "UUID", Short: "existing empty managed mirror"}, {Name: "region", Value: "REGION", Short: "placement for a new mirror"}, {Name: "freshness-target", Value: "DURATION", Short: "0 disables; otherwise 15s to 24h"}, {Name: "wait", Short: "wait for the saved setup"}, {Name: "timeout", Value: "DURATION", Short: "maximum wait up to 1h"}, {Name: "api", Value: "NAME", Short: "optional read-only API app", Unreleased: true}, {Name: "auth", Value: "AUTH_APP", Short: "Auth app used by --api", Unreleased: true}, {Name: "durable", Short: "save server-owned setup"}, {Name: "plan", Short: "preview resources only"}, {Name: "url-file", Value: "FILE", Short: "unsupported for durable setup; register the source first"}}
}

// postgresSessionNote says what query and connect need, and the paths that
// work without it: help presented them as the SQL path on an installation
// with interactive sessions off (prod hunt r95).
const postgresSessionNote = "Needs interactive sessions; where they are off, run schema changes in release.command with a --access migration binding, or one-off SQL with `gregale app exec <app> -- psql \"$DATABASE_URL\" -c '<sql>'`."
