package main

// adr: 1190 — application Auth is rolled out per account. Until the
// application_auth flag releases it to an account, the CLI keeps its
// command, its flags on other commands (data-api create --auth, pipeline
// create --api/--auth, realtime create --auth, edge-rules --jwt-auth) and its
// template out of every customer surface: help, completions, man pages, the
// generated reference, command suggestions, dispatch and flag parsing. An
// account in the rollout sees them once apid's capability registry says so
// (application-auth not hidden), so the hosted MCP tools and beta users need
// no variable; setting FAAS_APPLICATION_AUTH_ENABLED in the shell, the
// variable that also turns Auth on in apid, shows them everywhere, including
// the reference.

import (
	"context"
	"errors"
	"flag"
	"os"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/cmd/gregale/templates"
)

// applicationAuthCapability is the capability that stands for application
// Auth; apid hides it outside the application_auth rollout.
const applicationAuthCapability = "application-auth"

// applicationAuthCLI is the static gate: the operator variable in the shell.
// The manifest the public reference and offline error paths read follows it
// alone, so they never depend on who is logged in or wait on the API.
func applicationAuthCLI() bool {
	switch strings.ToLower(strings.TrimSpace(os.Getenv("FAAS_APPLICATION_AUTH_ENABLED"))) {
	case "1", "true", "yes", "on":
		return true
	}
	return false
}

// applicationAuthInView reports whether a capability view shows application
// Auth: the static gate, or an account view apid confirmed that does not
// hide it. Logged out, with no confirmed view, or with
// FAAS_CAPABILITY_FLAGS_RELEASE_ALL (which releases capability flags, not
// this account rollout), it stays hidden.
func applicationAuthInView(view capabilityView) bool {
	return applicationAuthCLI() || !view.tier && !view.all && !view.hides(applicationAuthCapability)
}

// applicationAuthForAccount decides running Auth's command, flags and
// template for the logged-in account. The variable skips the API read; an
// unconfirmed view (the capability read failed) runs them and lets apid
// answer, rather than calling a released account's command unknown.
func applicationAuthForAccount() bool {
	return applicationAuthForAccountContext(context.Background())
}

// applicationAuthForAccountContext is applicationAuthForAccount for a caller
// holding a context, which bounds the account view read.
func applicationAuthForAccountContext(ctx context.Context) bool {
	if applicationAuthCLI() {
		return true
	}
	view := discoveryCapabilityViewContext(ctx)
	return view.unconfirmed || applicationAuthInView(view)
}

// applicationAuthOffline is applicationAuthInView for usage and error text:
// the run's view or the cached one, never a new API read.
func applicationAuthOffline() bool { return applicationAuthInView(offlineCapabilityView()) }

// visibleCliCommands is the manifest every discovery surface reads: without
// unreleased Auth commands and flags, API monetization's verbs and flags
// (monetization.go), the realtime preview's (realtime_preview.go), full
// environment clones (fullclone.go) or environment branches (envbranch.go),
// unless they are turned on.
func visibleCliCommands() []cliCommand {
	return visibleCliCommandsWith(applicationAuthCLI(), realtimePreviewCLI(), monetizationCLI(), mcpGatewayPreviewCLI())
}

// visibleCliCommandsWith is visibleCliCommands with the visibility of
// application Auth, the realtime preview, API monetization and the MCP
// gateway commands decided by the caller: discovery for a logged-in account
// shows them when the account's capability view does (realtime_preview.go,
// monetization.go, mcp_gateway_preview_cli.go).
func visibleCliCommandsWith(auth, realtimePreview, monetization, mcpGateway bool) []cliCommand {
	fullClone := fullEnvironmentCloneCLI()
	branches := environmentBranchCLI()
	search := searchCLI()
	gpu := gpuCLIEnabled()
	if gpu && !search && auth && monetization && realtimePreview && fullClone && branches && mcpGateway {
		return cliCommands
	}
	visible := make([]cliCommand, 0, len(cliCommands))
	for _, command := range cliCommands {
		if command.Name == "gpu" && !gpu {
			continue
		}
		if !auth {
			if command.Unreleased {
				continue
			}
			command.Flags = releasedFlags(command.Flags)
			command.Subcommands = releasedSubcommands(command.Subcommands)
		}
		if !monetization {
			command = withoutMonetization(command)
		}
		if !realtimePreview {
			command = withoutRealtimePreview(command)
		}
		if !fullClone {
			command = withoutFullEnvironmentClone(command)
		}
		if !branches {
			command = withoutEnvironmentBranches(command)
		}
		if !mcpGateway {
			command = withoutMCPGatewayPreview(command)
		}
		if search && command.Name == "add" {
			command.Subcommands = append(slices.Clone(command.Subcommands), searchSubcommand())
		}
		visible = append(visible, command)
	}
	return visible
}

func releasedSubcommands(subs []cliSub) []cliSub {
	if subs == nil {
		return nil
	}
	released := make([]cliSub, len(subs))
	for i, sub := range subs {
		sub.Flags = releasedFlags(sub.Flags)
		sub.Subcommands = releasedSubcommands(sub.Subcommands)
		released[i] = sub
	}
	return released
}

func releasedFlags(flags []cliFlag) []cliFlag {
	if flags == nil {
		return nil
	}
	released := make([]cliFlag, 0, len(flags))
	for _, f := range flags {
		if !f.Unreleased {
			released = append(released, f)
		}
	}
	return released
}

// unreleasedStringFlag registers an application Auth flag only while Auth
// is turned on; otherwise the flag does not exist.
func unreleasedStringFlag(fs *flag.FlagSet, name, usage string) *string {
	return unreleasedStringFlagContext(context.Background(), fs, name, usage)
}

// unreleasedStringFlagContext is unreleasedStringFlag for a caller holding a
// context. Registering never waits on the API: the variable or the cached
// view registers the flag outright; otherwise the account is asked only when
// the flag is actually passed, so a command run without it does not wait on
// a capability read for a feature it does not use.
func unreleasedStringFlagContext(ctx context.Context, fs *flag.FlagSet, name, usage string) *string {
	if applicationAuthOffline() {
		return fs.String(name, "", usage)
	}
	value := &unreleasedFlagValue{value: new(string), allowed: func() bool { return applicationAuthForAccountContext(ctx) }}
	fs.Var(value, name, usage)
	return value.value
}

// errUnreleasedFlag is a lazily checked Auth flag the account cannot use;
// normalizeFlagDiagnostic reports it as the unknown flag it is for them.
var errUnreleasedFlag = errors.New("unreleased flag")

// unreleasedFlagValue is an Auth flag registered before the account's view
// is known: setting it asks whether the account may use it. Flag
// suggestions pass it over, so an account without Auth is not offered it.
type unreleasedFlagValue struct {
	value   *string
	allowed func() bool
}

func (v *unreleasedFlagValue) String() string {
	if v == nil || v.value == nil {
		return ""
	}
	return *v.value
}

func (v *unreleasedFlagValue) Set(given string) error {
	if !v.allowed() {
		return errUnreleasedFlag
	}
	*v.value = given
	return nil
}

// templateAvailable reports whether a template name may be materialized by
// init and deploy: the Auth template only while Auth is turned on.
func templateAvailable(name string) bool {
	return templateAvailableContext(context.Background(), name)
}

// templateAvailableContext is templateAvailable for a caller holding a
// context.
func templateAvailableContext(ctx context.Context, name string) bool {
	return templates.Exists(name) && (name != "auth" || applicationAuthForAccountContext(ctx))
}

// dataAPICreateUsage names --auth only while application Auth is on.
func dataAPICreateUsage() string {
	if applicationAuthOffline() {
		return "usage: gregale data-api create NAME --database DATABASE [--project PROJECT] [--auth AUTH_APP | --issuer HTTPS_URL --jwks-url HTTPS_URL --audience AUDIENCE] [--scope SCOPE] [--origins ORIGINS] [--public-read SCHEMA.RELATION[,...]] [--public-rpc SCHEMA.FUNCTION[,...]] [--aggregates] [--migrations DIR [--release-command COMMAND] | --separate-migrations]"
	}
	return "usage: gregale data-api create NAME --database DATABASE --issuer HTTPS_URL --jwks-url HTTPS_URL --audience AUDIENCE [--project PROJECT] [--env SCOPE] [--origins ORIGINS] [--public-read SCHEMA.RELATION[,...]] [--public-rpc SCHEMA.FUNCTION[,...]] [--aggregates] [--migrations DIR [--release-command COMMAND] | --separate-migrations]"
}
