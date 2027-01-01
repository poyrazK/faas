package main

// `gregale agent memory list|accept|update|delete|clear` (dispatched as
// `agents memories`; ADR-20261224201500 §8): what a hosted agent remembers
// between runs.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentMemoriesUsage     = "usage: gregale agent memory <list|accept|update|delete|clear> <agent> [args]"
	agentMemoryListUsage   = "usage: gregale agent memory list <agent> [--tenant ID|none] [--state active|pending] [--after CURSOR] [--limit N] [--json]"
	agentMemoryAcceptUsage = "usage: gregale agent memory accept <agent> <fact> [--json]"
	agentMemoryUpdateUsage = "usage: gregale agent memory update <agent> <fact> --text TEXT [--json]"
	agentMemoryDeleteUsage = "usage: gregale agent memory delete <agent> <fact> [--json]"
	agentMemoryClearUsage  = "usage: gregale agent memory clear <agent> --tenant ID|none [--yes] [--json]"
)

func cmdAgentMemories(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, agentMemoriesUsage, "agents")
		return 1
	}
	switch args[0] {
	case subList:
		return cmdAgentMemoryList(args[1:])
	case "accept":
		return cmdAgentMemoryChange(args[0], agentMemoryAcceptUsage, args[1:])
	case "update":
		return cmdAgentMemoryChange(args[0], agentMemoryUpdateUsage, args[1:])
	case "delete":
		return cmdAgentMemoryDelete(args[1:])
	case "clear":
		return cmdAgentMemoryClear(args[1:])
	}
	return printUnknownSubcommand(os.Stderr, "agents memories", nestedCliCommand("agents", "memories"), args[0])
}

func cmdAgentMemoryList(args []string) int {
	fs := newFlagSet("agents memories list", flag.ContinueOnError)
	var q api.AgentMemoryQuery
	fs.StringVar(&q.Tenant, "tenant", "", "only this platform tenant's facts, or none for your own runs")
	fs.StringVar(&q.State, "state", "", "active or pending")
	fs.StringVar(&q.After, "after", "", "continue after a page")
	fs.IntVar(&q.Limit, "limit", 0, "facts per page")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || fs.Arg(0) == "" {
		PrintUsage(os.Stderr, agentMemoryListUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListAgentMemories(context.Background(), fs.Arg(0), q)
	if err != nil {
		return printErr("Could not list what the agent remembers", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	printAgentMemories(fs.Arg(0), out)
	return 0
}

func printAgentMemories(agent string, out api.AgentRunMemoryList) {
	if len(out.Items) == 0 {
		_, _ = fmt.Fprintf(osStdout, "%s remembers nothing here.\n", terminalSafe(agent))
		return
	}
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tSTATE\tTENANT\tCONFIRMED\tRUN\tFACT")
	pending := false
	for _, m := range out.Items {
		tenant := m.TenantID
		if tenant == "" {
			tenant = "-"
		}
		pending = pending || m.State == api.AgentMemoryPending
		// A fact is what a model wrote: one line, no escapes.
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", terminalSafe(m.ID), terminalSafe(m.State), terminalSafe(tenant),
			m.ConfirmedAt.UTC().Format(time.RFC3339), terminalSafe(m.RunID), terminalSafe(terminalSafeLine(m.Text, api.AgentMemoryFactMaxBytes)))
	}
	_ = tw.Flush()
	if pending {
		_, _ = fmt.Fprintf(osStdout, "\nPending facts came from runs that read outside content. No run sees one until you accept it: gregale agent memory accept %s <fact>\n", terminalSafe(agent))
	}
	if out.NextAfter != "" {
		_, _ = fmt.Fprintf(osStdout, "\nMore: gregale agent memory list %s --after %s\n", terminalSafe(agent), terminalSafe(out.NextAfter))
	}
}

func cmdAgentMemoryChange(verb, usage string, args []string) int {
	fs := newFlagSet("agents memories "+verb, flag.ContinueOnError)
	req := api.ChangeAgentRunMemoryRequest{}
	if verb == "accept" {
		req.State = api.AgentMemoryActive
	} else {
		fs.StringVar(&req.Text, "text", "", "the fact's new text")
	}
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 2 || fs.Arg(0) == "" || fs.Arg(1) == "" || req == (api.ChangeAgentRunMemoryRequest{}) {
		PrintUsage(os.Stderr, usage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	m, err := client.ChangeAgentMemory(context.Background(), fs.Arg(0), fs.Arg(1), req)
	if err != nil {
		return printErr("Could not "+verb+" the fact", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(m))
	}
	PrintOK(osStdout, "Fact %s is %s: %s", terminalSafe(m.ID), terminalSafe(m.State), terminalSafe(terminalSafeLine(m.Text, api.AgentMemoryFactMaxBytes)))
	return 0
}

func cmdAgentMemoryDelete(args []string) int {
	fs := newFlagSet("agents memories delete", flag.ContinueOnError)
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 2 || fs.Arg(0) == "" || fs.Arg(1) == "" {
		PrintUsage(os.Stderr, agentMemoryDeleteUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	if err := client.DeleteAgentMemory(context.Background(), fs.Arg(0), fs.Arg(1)); err != nil {
		return printErr("Could not delete the fact", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"id": fs.Arg(1), "deleted": true}))
	}
	PrintOK(osStdout, "%s forgot fact %s", terminalSafe(fs.Arg(0)), terminalSafe(fs.Arg(1)))
	return 0
}

func cmdAgentMemoryClear(args []string) int {
	fs := newFlagSet("agents memories clear", flag.ContinueOnError)
	tenant := fs.String("tenant", "", "platform tenant to forget, or none for your own runs")
	yes := fs.Bool("yes", false, "do not ask")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || fs.Arg(0) == "" || *tenant == "" {
		PrintUsage(os.Stderr, agentMemoryClearUsage, "agents")
		return 1
	}
	agent := fs.Arg(0)
	if !*yes {
		who := "tenant " + *tenant
		if *tenant == api.AgentMemoryOwnRuns {
			who = "your own runs"
		}
		if code := confirmYesNo(fmt.Sprintf("Delete every fact %s remembers for %s?", terminalSafe(agent), terminalSafe(who)), "--yes", "agent memory clear"); code != 0 {
			return code
		}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.DeleteAgentMemories(context.Background(), agent, *tenant)
	if err != nil {
		return printErr("Could not delete the facts", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	PrintOK(osStdout, "%s forgot %d facts", terminalSafe(agent), out.Deleted)
	return 0
}
