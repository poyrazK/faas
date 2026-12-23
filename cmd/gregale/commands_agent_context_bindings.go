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
	agentContextBindUsage   = "usage: gregale agent context bind <name>@<version|live> (--app SLUG --integration ID|NAME | --agent NAME)"
	agentContextUnbindUsage = "usage: gregale agent context unbind (--app SLUG --integration ID|NAME | --agent NAME)"
)

// agentContextCaller is what a context binding is for: a hosted agent, or an
// app's calls through one AI integration.
type agentContextCaller struct {
	client            *api.Client
	agent             string
	slug, integration string
	positional        []string
}

func (t *agentContextCaller) String() string {
	if t.agent != "" {
		return "agent " + t.agent
	}
	return t.slug + " through " + t.integration
}

// agentContextBindingTarget parses --agent, or --app and --integration, and
// finds the app's AI binding by integration ID or name.
func agentContextBindingTarget(name string, args []string, positionals int, usage string) (*agentContextCaller, int) {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("agent context "+name, flag.ContinueOnError)
	agent := fs.String("agent", "", "the hosted agent's name, instead of --app and --integration")
	slug := fs.String("app", "", "the bound app's slug")
	integration := fs.String("integration", "", "the AI integration's ID or name")
	if err := fs.Parse(flags); err != nil {
		return nil, 1
	}
	forApp := *slug != "" && *integration != "" && *agent == ""
	forAgent := *agent != "" && *slug == "" && *integration == ""
	if rejectUnexpectedFlagArgs(fs) || len(positional) != positionals || forApp == forAgent {
		PrintUsage(os.Stderr, usage, "agent-contexts")
		return nil, 1
	}
	client, err := authedClient()
	if err != nil {
		return nil, printErr("Not logged in", err)
	}
	if forAgent {
		return &agentContextCaller{client: client, agent: *agent, positional: positional}, 0
	}
	bindings, err := client.ListOutboundAppBindings(context.Background(), *slug)
	if err != nil {
		return nil, printErr("Could not read the app's bindings", err)
	}
	for _, b := range bindings.Items {
		if b.Integration.ID == *integration || b.Integration.Name == *integration {
			return &agentContextCaller{client: client, slug: *slug, integration: b.Integration.ID, positional: positional}, 0
		}
	}
	printCommandValidation(os.Stderr, "%s is not bound to app %s; add AI to the app with gregale add ai first\n", *integration, *slug)
	return nil, 1
}

func cmdAgentContextBind(args []string) int {
	target, code := agentContextBindingTarget("bind", args, 1, agentContextBindUsage)
	if target == nil {
		return code
	}
	if _, _, err := agentcontext.ParseInjectRef(target.positional[0]); err != nil {
		printCommandValidation(os.Stderr, "%v\n", err)
		return 1
	}
	req := api.PutAgentContextBindingRequest{Context: target.positional[0], Inject: api.AgentContextInjectPinned}
	var b api.AgentContextBinding
	var err error
	if target.agent != "" {
		b, err = target.client.SetHostedAgentContextBinding(context.Background(), target.agent, req)
	} else {
		b, err = target.client.SetAgentContextBinding(context.Background(), target.slug, target.integration, req)
	}
	if err != nil {
		return printErr("Could not bind the context", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(b))
	}
	PrintOK(osStdout, "%s now gets %s (~%d pinned tokens) in its model calls", target, b.Context, b.PinnedTokens)
	return 0
}

func cmdAgentContextUnbind(args []string) int {
	target, code := agentContextBindingTarget("unbind", args, 0, agentContextUnbindUsage)
	if target == nil {
		return code
	}
	var err error
	if target.agent != "" {
		err = target.client.DeleteHostedAgentContextBinding(context.Background(), target.agent)
	} else {
		err = target.client.DeleteAgentContextBinding(context.Background(), target.slug, target.integration)
	}
	if err != nil {
		return printErr("Could not unbind the context", err)
	}
	PrintOK(osStdout, "%s no longer gets a context in its model calls", target)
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
		_, _ = fmt.Fprintf(osStdout, "%-24s %-24s %-28s %s\n", agentContextBindingOwner(b), orDash(b.IntegrationName), b.Context, b.Inject)
	}
	return 0
}

func agentContextBindingOwner(b api.AgentContextBinding) string {
	if b.Agent != "" {
		return "agent " + b.Agent
	}
	return b.App
}
