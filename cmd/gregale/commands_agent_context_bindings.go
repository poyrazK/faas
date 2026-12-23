package main

// `gregale agent context bind|unbind|bindings` (ADR-20261218233807 §3): an
// app's AI binding injects a context's pinned files into every call the app
// makes through that integration.

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentContextBindUsage   = "usage: gregale agent context bind <name>@<version|live> --app SLUG --integration ID|NAME"
	agentContextUnbindUsage = "usage: gregale agent context unbind --app SLUG --integration ID|NAME"
)

// agentContextBindingTarget parses --app and --integration and finds the
// app's AI binding by integration ID or name.
func agentContextBindingTarget(name string, args []string, positionals int, usage string) (*api.Client, string, string, []string, int) {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("agent context "+name, flag.ContinueOnError)
	slug := fs.String("app", "", "the bound app's slug")
	integration := fs.String("integration", "", "the AI integration's ID or name")
	if err := fs.Parse(flags); err != nil {
		return nil, "", "", nil, 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != positionals || *slug == "" || *integration == "" {
		PrintUsage(os.Stderr, usage, "agent-contexts")
		return nil, "", "", nil, 1
	}
	client, err := authedClient()
	if err != nil {
		return nil, "", "", nil, printErr("Not logged in", err)
	}
	bindings, err := client.ListOutboundAppBindings(context.Background(), *slug)
	if err != nil {
		return nil, "", "", nil, printErr("Could not read the app's bindings", err)
	}
	for _, b := range bindings.Items {
		if b.Integration.ID == *integration || b.Integration.Name == *integration {
			return client, *slug, b.Integration.ID, positional, 0
		}
	}
	printCommandValidation(os.Stderr, "%s is not bound to app %s; add AI to the app with gregale add ai first\n", *integration, *slug)
	return nil, "", "", nil, 1
}

func cmdAgentContextBind(args []string) int {
	client, slug, integrationID, positional, code := agentContextBindingTarget("bind", args, 1, agentContextBindUsage)
	if client == nil {
		return code
	}
	if _, _, err := agentcontext.ParseInjectRef(positional[0]); err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	b, err := client.SetAgentContextBinding(context.Background(), slug, integrationID,
		api.PutAgentContextBindingRequest{Context: positional[0], Inject: api.AgentContextInjectPinned})
	if err != nil {
		return printErr("Could not bind the context", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(b))
	}
	PrintOK(osStdout, "%s now injects %s (~%d pinned tokens) into its calls through %s", slug, b.Context, b.PinnedTokens, integrationID)
	return 0
}

func cmdAgentContextUnbind(args []string) int {
	client, slug, integrationID, _, code := agentContextBindingTarget("unbind", args, 0, agentContextUnbindUsage)
	if client == nil {
		return code
	}
	if err := client.DeleteAgentContextBinding(context.Background(), slug, integrationID); err != nil {
		return printErr("Could not unbind the context", err)
	}
	PrintOK(osStdout, "%s no longer injects a context into its calls through %s", slug, integrationID)
	return 0
}

func cmdAgentContextBindings(args []string) int {
	if len(args) != 0 {
		PrintUsage(os.Stderr, "usage: gregale agent context binding list", "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListAgentContextBindings(context.Background())
	if err != nil {
		return printErr("Could not list context bindings", err)
	}
	if jsonOutput {
		return jsonOut(writeNDJSON(out.Bindings))
	}
	if len(out.Bindings) == 0 {
		printEmptyResult("context bindings", "", "gregale agent context bind frontend@live --app web --integration openai")
		return 0
	}
	for _, b := range out.Bindings {
		_, _ = fmt.Fprintf(osStdout, "%-24s %-24s %-28s %s\n", b.App, orDash(b.IntegrationName), b.Context, b.Inject)
	}
	return 0
}
