package main

// adr: 20261023115741 — the CLI hides the commands of a capability whose
// platform flag is off for the account. The product catalog says which
// command paths each capability owns (`cli`); GET /v1/capabilities says
// which capabilities are hidden for the account, and the completion cache
// keeps that answer for an hour.
//
// Help, completion, man pages and suggestions follow the account's view, or
// the catalog's tier defaults (GA and beta shown) when no account view is
// known. Running a command is refused only when the server said its
// capability is hidden, after asking again, so an offline or logged-out CLI
// never blocks a command it cannot judge. The apid gate still refuses the
// API calls of a hidden capability; hiding is discovery, not enforcement.

import (
	"context"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/capflags"
	"github.com/onebox-faas/faas/pkg/productcap"
)

const (
	// capabilityViewTTL is how long a cached account view is used before
	// discovery reads it again.
	capabilityViewTTL = time.Hour
	// capabilityViewTimeout bounds the read, so help never waits long on a
	// slow or unreachable API.
	capabilityViewTimeout = 2 * time.Second
)

// cliCapabilityIndex maps command paths to the capability that owns them.
type cliCapabilityIndex struct {
	owner map[string]string
	// tierHidden are the capabilities hidden by tier default: preview or
	// internal, themselves or through an ancestor.
	tierHidden map[string]bool
}

var cliCapabilities = sync.OnceValue(func() cliCapabilityIndex {
	index := cliCapabilityIndex{owner: map[string]string{}, tierHidden: map[string]bool{}}
	catalog, err := productcap.Load()
	if err != nil {
		return index
	}
	byID := make(map[string]productcap.Capability, len(catalog.Capabilities))
	for _, capability := range catalog.Capabilities {
		byID[capability.ID] = capability
		for _, path := range capability.CLI {
			index.owner[path] = capability.ID
		}
	}
	for _, capability := range catalog.Capabilities {
		for id, depth := capability.ID, 0; id != "" && depth < 8; id, depth = byID[id].Parent, depth+1 {
			if maturity := byID[id].Maturity; maturity == productcap.MaturityPreview || maturity == productcap.MaturityInternal {
				index.tierHidden[capability.ID] = true
			}
		}
	}
	return index
})

// cliPathCapability returns the capability owning the longest prefix of a
// command path ("bucket lifecycle rules" → "bucket lifecycle" → "bucket").
func cliPathCapability(path string) string {
	index := cliCapabilities()
	for path != "" {
		if capability, ok := index.owner[path]; ok {
			return capability
		}
		cut := strings.LastIndexByte(path, ' ')
		if cut < 0 {
			return ""
		}
		path = path[:cut]
	}
	return ""
}

// publicCapability returns a released catalog capability: generally available
// or beta, with its ancestors. Previews and internal capabilities are not
// announced to an account that lacks them.
func publicCapability(id string) (productcap.Capability, bool) {
	catalog, err := productcap.Load()
	if err != nil || id == "" {
		return productcap.Capability{}, false
	}
	byID := make(map[string]productcap.Capability, len(catalog.Capabilities))
	for _, capability := range catalog.Capabilities {
		byID[capability.ID] = capability
	}
	for at, depth := id, 0; at != "" && depth < 8; at, depth = byID[at].Parent, depth+1 {
		if m := byID[at].Maturity; m != productcap.MaturityGA && m != productcap.MaturityBeta {
			return productcap.Capability{}, false
		}
	}
	capability, ok := byID[id]
	return capability, ok
}

// capabilityView decides which capabilities are hidden. A view with all set
// hides nothing; otherwise hidden decides, falling back to tier defaults
// when tier is set.
type capabilityView struct {
	all  bool
	tier bool
	// unconfirmed marks tier defaults used for a logged-in CLI whose account
	// view could not be read (API out of reach, no cache). Such an account
	// may well have the capabilities the tier hides.
	unconfirmed bool
	hidden      map[string]bool
}

func (v capabilityView) hides(capability string) bool {
	switch {
	case capability == "" || v.all:
		return false
	case v.tier:
		return cliCapabilities().tierHidden[capability]
	}
	return v.hidden[capability]
}

func (v capabilityView) hidesPath(path string) bool { return v.hides(cliPathCapability(path)) }

func accountCapabilityView(hidden []string) capabilityView {
	set := make(map[string]bool, len(hidden))
	for _, id := range hidden {
		set[id] = true
	}
	return capabilityView{hidden: set}
}

// capabilityViewMemo holds the discovery view for one run.
var capabilityViewMemo struct {
	sync.Mutex
	set  bool
	view capabilityView
}

// resetCapabilityView forgets the discovery view; run calls it first.
func resetCapabilityView() {
	capabilityViewMemo.Lock()
	capabilityViewMemo.set = false
	capabilityViewMemo.Unlock()
}

func capabilityReleaseAll() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(capflags.ReleaseAllEnv))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// discoveryCapabilityView is the view help, completion, man pages and
// suggestions use: the account's, read again once it is an hour old, or the
// tier defaults when logged out or never read.
func discoveryCapabilityView() capabilityView {
	return discoveryCapabilityViewContext(context.Background())
}

// discoveryCapabilityViewContext is discoveryCapabilityView for a caller
// holding a context, which bounds the account view read.
func discoveryCapabilityViewContext(ctx context.Context) capabilityView {
	capabilityViewMemo.Lock()
	defer capabilityViewMemo.Unlock()
	if capabilityViewMemo.set {
		return capabilityViewMemo.view
	}
	capabilityViewMemo.view, capabilityViewMemo.set = computeDiscoveryView(ctx), true
	return capabilityViewMemo.view
}

// offlineCapabilityView is the run's discovery view when it is known, else
// the cached account view, else the tier defaults. It never asks the API, so
// an error path that lists verbs does not wait on it (Hunt 14 H14-89).
func offlineCapabilityView() capabilityView {
	capabilityViewMemo.Lock()
	defer capabilityViewMemo.Unlock()
	if capabilityViewMemo.set {
		return capabilityViewMemo.view
	}
	if capabilityReleaseAll() {
		return capabilityView{all: true}
	}
	token := loadTokenWithDiagnostics(io.Discard)
	if token == "" {
		return capabilityView{tier: true}
	}
	if hidden, _, ok := cachedHiddenCapabilities(token); ok {
		return accountCapabilityView(hidden)
	}
	return capabilityView{tier: true}
}

func computeDiscoveryView(ctx context.Context) capabilityView {
	if capabilityReleaseAll() {
		return capabilityView{all: true}
	}
	token := loadTokenWithDiagnostics(io.Discard)
	if token == "" {
		return capabilityView{tier: true}
	}
	hidden, savedAt, ok := cachedHiddenCapabilities(token)
	if ok && time.Since(savedAt) < capabilityViewTTL {
		return accountCapabilityView(hidden)
	}
	if fresh, read := readHiddenCapabilitiesContext(ctx, token); read {
		return accountCapabilityView(fresh)
	}
	if ok {
		return accountCapabilityView(hidden) // stale beats tier defaults
	}
	return capabilityView{tier: true, unconfirmed: true}
}

func cachedHiddenCapabilities(token string) ([]string, time.Time, bool) {
	return NewClient(apiBase(), token).CompletionCache().HiddenCapabilities()
}

// readHiddenCapabilitiesContext is an account capability read bounded by a
// caller's context as well as capabilityViewTimeout. The client caches the answer.
func readHiddenCapabilitiesContext(parent context.Context, token string) ([]string, bool) {
	ctx, cancel := context.WithTimeout(parent, capabilityViewTimeout)
	defer cancel()
	response, err := NewClient(apiBase(), token).GetCapabilities(ctx)
	if err != nil {
		return nil, false
	}
	return response.HiddenCapabilities, true
}

// commandCapabilityPath is the manifest path of an invocation: the command
// and up to two verbs ("bucket lifecycle", "app tcp list" for
// `app SLUG tcp list`).
func commandCapabilityPath(args []string) string {
	if len(args) == 0 {
		return ""
	}
	command, ok := lookupCliCommand(args[0])
	if !ok {
		return args[0]
	}
	path, rest := command.Name, args[1:]
	if command.SubcommandsAfterPositionals && command.hasSlugFirst() && len(rest) > 0 {
		rest = rest[1:]
	}
	subs := command.Subcommands
	for depth := 0; depth < 2 && len(rest) > 0 && !strings.HasPrefix(rest[0], "-"); depth++ {
		sub, ok := findCliSubcommand(subs, rest[0])
		if !ok {
			break
		}
		path += " " + sub.Name
		subs, rest = sub.Subcommands, rest[1:]
		if sub.SubcommandsAfterPositionals && len(rest) > 0 {
			rest = rest[1:]
		}
	}
	return path
}

// localCommands never call the platform. A hidden capability leaves them out
// of help like its other commands but does not refuse to run them.
var localCommands = map[string]bool{
	"data-api integrate":           true,
	"data-api dev":                 true,
	"debug handoff":                true,
	"debug incidents":              true,
	"debug incidents compare":      true,
	"debug incidents export":       true,
	"debug incidents import":       true,
	"debug incidents merge":        true,
	"run tasks validate":           true,
	"run tasks generate":           true,
	"events test":                  true,
	"postgres migration preflight": true,
}

// hiddenCommand reports an invocation whose command is hidden, with its
// path. A help request follows the discovery view. Running a command is
// refused only when the cached account view hides it and a fresh read
// agrees, so a capability released a minute ago runs at once.
func hiddenCommand(args []string, helpRequest bool) (string, bool) {
	path, _, hidden := hiddenCommandCapability(args, helpRequest)
	return path, hidden
}

// hiddenCommandCapability is hiddenCommand with the capability that decided.
func hiddenCommandCapability(args []string, helpRequest bool) (path, capability string, hidden bool) {
	path = commandCapabilityPath(args)
	if !helpRequest && localCommands[path] {
		return path, "", false
	}
	if !helpRequest && path == "debug investigate" {
		// The selected lead determines which capability, if any, is needed.
		return path, "", false
	}
	capability = cliPathCapability(path)
	if path == "debug bundle" && !helpRequest && len(args) >= 2 {
		// Exact request export retains its debugger gate. Scoped capture and
		// the shared help entry use app health.
		_, positional := normalizeDebugFlagArgs(args[2:], debugBundleValueFlags)
		if len(positional) == 2 {
			capability = "production-debugger"
		}
	}
	return path, capability, capabilityHiddenForRun(capability, helpRequest)
}

// capabilityHiddenForRun reports whether capability is hidden for the
// account: by the discovery view for help, and for a run only when the
// cached view hides it and a fresh read agrees.
func capabilityHiddenForRun(capability string, helpRequest bool) bool {
	return capabilityHiddenForRunContext(context.Background(), capability, helpRequest)
}

func capabilityHiddenForRunContext(ctx context.Context, capability string, helpRequest bool) bool {
	if capability == "" || capabilityReleaseAll() {
		return false
	}
	if helpRequest {
		// A logged-in CLI that could not read its account's view (API out
		// of reach, no cache) falls back to the tier defaults, a guess.
		// Refusing help on that guess answered "unknown command" for
		// `gregale app exec <app> --help` from an account that could run
		// it, while `gregale guide` recommended the command (retail-store
		// GREG-06). Help for a command the user names is then shown;
		// listings still use the tier defaults, and logged out the tier
		// defaults decide as before (ADR-20261023115741).
		view := discoveryCapabilityViewContext(ctx)
		return !view.unconfirmed && view.hides(capability)
	}
	token := loadTokenWithDiagnostics(io.Discard)
	if token == "" {
		return false
	}
	cached, _, ok := cachedHiddenCapabilities(token)
	if !ok || !slices.Contains(cached, capability) {
		return false
	}
	fresh, read := readHiddenCapabilitiesContext(ctx, token)
	if !read {
		return true
	}
	return slices.Contains(fresh, capability)
}

// hiddenFlagArg returns the first flag in args whose manifest capability is
// hidden for the account, for a refusal that reads like an unknown flag.
func hiddenFlagArg(flags []cliFlag, args []string) (string, bool) {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		name, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
		if !strings.HasPrefix(arg, "-") || name == "" {
			continue
		}
		for _, flag := range flags {
			if flag.Name == name && flag.Capability != "" && capabilityHiddenForRun(flag.Capability, false) {
				return "--" + name, true
			}
		}
	}
	return "", false
}

// discoverableFlags filters hidden flags and resolves which visible flags are required.
func (v capabilityView) discoverableFlags(flags []cliFlag) []cliFlag {
	if flags == nil {
		return nil
	}
	kept := make([]cliFlag, 0, len(flags))
	for _, flag := range flags {
		if flag.Capability == "" || !v.hides(flag.Capability) {
			flag.Req = flag.Req || v.hides(flag.RequiredWithoutCapability)
			kept = append(kept, flag)
		}
	}
	return kept
}

// withoutHiddenFlags drops the examples or notes that use a flag the view
// hides, so help does not show what it no longer lists.
func (v capabilityView) withoutHiddenFlags(lines []string, flags []cliFlag) []string {
	var hidden []*regexp.Regexp
	for _, flag := range flags {
		if flag.Capability != "" && v.hides(flag.Capability) {
			hidden = append(hidden, regexp.MustCompile(`--`+regexp.QuoteMeta(flag.Name)+`([^a-z0-9-]|$)`))
		}
	}
	if len(hidden) == 0 || lines == nil {
		return lines
	}
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if !slices.ContainsFunc(hidden, func(pattern *regexp.Regexp) bool { return pattern.MatchString(line) }) {
			kept = append(kept, line)
		}
	}
	return kept
}

// discoverableCliCommands is the manifest discovery surfaces read: the
// released commands without those, or the verbs, the capability view hides.
func discoverableCliCommands() []cliCommand {
	return discoverableCliCommandsContext(context.Background())
}

// discoverableCliCommandsContext is discoverableCliCommands for a caller
// with a request context, which bounds the capability read.
func discoverableCliCommandsContext(ctx context.Context) []cliCommand {
	view := discoveryCapabilityViewContext(ctx)
	return discoverableCliCommandsIn(view)
}

// offlineDiscoverableCliCommands is discoverableCliCommands for usage, help
// JSON and error text: the run's view or the cached one, never a new API
// read (Hunt 14 H14-89), so an account the view releases Auth, the realtime
// preview or monetization to finds their commands there too.
func offlineDiscoverableCliCommands() []cliCommand {
	return discoverableCliCommandsIn(offlineCapabilityView())
}

func discoverableCliCommandsIn(view capabilityView) []cliCommand {
	return view.discoverableCommands(visibleCliCommandsWith(applicationAuthInView(view), realtimePreviewInView(view), monetizationInView(view), mcpGatewayInView(view)))
}

// publicReferenceCommands is the manifest the public reference documents:
// the released commands whose capability is GA or beta. Preview and internal
// commands are left out because most accounts cannot run them (CLI audit
// 2026-11-04: 856 of 1,494 documented paths answered "unknown command").
func publicReferenceCommands() []cliCommand {
	return capabilityView{tier: true}.discoverableCommands(visibleCliCommands())
}

// discoverableCommands drops the commands, verbs and flags the view hides.
func (view capabilityView) discoverableCommands(commands []cliCommand) []cliCommand {
	if view.all {
		return commands
	}
	discoverable := make([]cliCommand, 0, len(commands))
	for _, command := range commands {
		if view.hidesPath(command.Name) {
			// A hidden command still shows the verbs another released
			// capability owns (flag-customers' `api tenant create` under
			// platform-tenants, ADR-20261210122852 amendment 2).
			if partial, ok := view.releasedPart(command); ok {
				discoverable = append(discoverable, partial)
			}
			continue
		}
		command.Examples = view.withoutHiddenFlags(command.Examples, command.Flags)
		command.HelpNotes = view.withoutHiddenFlags(command.HelpNotes, command.Flags)
		command.Flags = view.discoverableFlags(command.Flags)
		command.Subcommands = view.discoverableSubcommands(command.Name, command.Subcommands)
		discoverable = append(discoverable, command)
	}
	return discoverable
}

// splitCommands are the commands whose verbs another capability carves out
// to release on its own (flag-customers under api-consumers and
// platform-tenants, ADR-20261210122852 amendment 2). Only these show their
// released verbs while hidden: elsewhere a verb owned by a shared capability
// (`cron status` by resource-conditions) still needs its command released.
var splitCommands = map[string]bool{"consumers": true, "platform-tenants": true}

// releasedPart is a hidden split command cut down to the subcommands the
// view shows, with only the examples that run one of them; false when it
// shows none or the command is not split.
func (v capabilityView) releasedPart(command cliCommand) (cliCommand, bool) {
	if !splitCommands[command.Name] {
		return cliCommand{}, false
	}
	subs := v.discoverableSubcommands(command.Name, command.Subcommands)
	if len(subs) == 0 {
		return cliCommand{}, false
	}
	command.Subcommands = subs
	command.Examples = slices.DeleteFunc(slices.Clone(command.Examples), func(line string) bool {
		return v.hidesPath(exampleCommandPath(line))
	})
	command.HelpNotes = nil
	command.Flags = v.discoverableFlags(command.Flags)
	return command, true
}

// exampleCommandPath is the command path a help example runs, resolved like
// a typed command: tree words (`api consumer key create`) rewrite to today's
// command first.
func exampleCommandPath(line string) string {
	words := strings.Fields(line)
	if len(words) > 0 && words[0] == "gregale" {
		words = words[1:]
	}
	if rewritten, err := rewriteTreePath(words); err == nil {
		words = rewritten
	}
	return commandCapabilityPath(words)
}

func (v capabilityView) discoverableSubcommands(parent string, subs []cliSub) []cliSub {
	if subs == nil {
		return nil
	}
	kept := make([]cliSub, 0, len(subs))
	for _, sub := range subs {
		path := parent + " " + sub.Name
		if v.hidesPath(path) {
			continue
		}
		sub.Examples = v.withoutHiddenFlags(sub.Examples, sub.Flags)
		sub.Notes = v.withoutHiddenFlags(sub.Notes, sub.Flags)
		sub.Flags = v.discoverableFlags(sub.Flags)
		sub.Subcommands = v.discoverableSubcommands(path, sub.Subcommands)
		kept = append(kept, sub)
	}
	return kept
}

// lookupDiscoverableCommand is lookupCliCommand over the discoverable
// manifest, for help and man pages.
// lookupNamedHelpCommand is lookupDiscoverableCommand for help on a path the
// user typed. When a logged-in CLI could not read its account view, the
// hidden set is an unconfirmed tier-default guess, so the verbs it would
// prune stay reachable by name (retail-store GREG-06).
func lookupNamedHelpCommand(name string) (cliCommand, bool) {
	if !discoveryCapabilityView().unconfirmed {
		return lookupDiscoverableCommand(name)
	}
	for _, command := range visibleCliCommands() {
		if command.Name == name {
			return command, true
		}
	}
	return cliCommand{}, false
}

func lookupDiscoverableCommand(name string) (cliCommand, bool) {
	for _, command := range discoverableCliCommands() {
		if command.Name == name {
			return command, true
		}
	}
	return cliCommand{}, false
}
