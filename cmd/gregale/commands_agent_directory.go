package main

// `gregale agent directory` (dispatched as `agents directory`;
// ADR-20261218143724 slice 2): find the account's hosted agents by the cards
// their live releases declare.
import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"slices"
	"text/tabwriter"

	"github.com/onebox-faas/faas/pkg/api"
)

const agentDirectoryUsage = "usage: gregale agent directory list [--query TEXT] [--after APP] | get <app> [--a2a] [--json]"

func cmdAgentDirectory(args []string) int {
	if len(args) == 0 || !slices.Contains([]string{"list", "get"}, args[0]) {
		PrintUsage(os.Stderr, agentDirectoryUsage, "agents")
		return 1
	}
	fs := newFlagSet("agent directory "+args[0], flag.ContinueOnError)
	query := fs.String("query", "", "only cards containing this text")
	after := fs.String("after", "", "continue after this app slug")
	a2a := fs.Bool("a2a", false, "print the A2A agent card")
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	list := args[0] == "list"
	if (list && fs.NArg() != 0) || (!list && fs.NArg() != 1) ||
		(list && flagWasSet(fs, "a2a")) || (!list && (flagWasSet(fs, "query") || flagWasSet(fs, "after"))) {
		PrintUsage(os.Stderr, agentDirectoryUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	if list {
		out, err := client.ListAgentDirectory(ctx, *query, *after)
		if err != nil {
			return printErr("Could not list the agent directory", err)
		}
		return printAgentDirectory(out)
	}
	e, err := client.GetAgentCard(ctx, fs.Arg(0))
	if err != nil {
		return printErr("Could not read the agent's card", err)
	}
	if *a2a {
		var v any
		if json.Unmarshal(e.A2ACard, &v) != nil {
			return printErr("Could not read the agent's card", fmt.Errorf("the A2A card is not valid JSON"))
		}
		return jsonOut(writeJSON(v))
	}
	if jsonOutput {
		return jsonOut(writeJSON(e))
	}
	printAgentCard(e)
	return 0
}

func printAgentDirectory(out api.AgentDirectoryList) int {
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if len(out.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No agents with a live card.")
		return 0
	}
	tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "APP\tNAME\tSKILLS")
	for _, e := range out.Items {
		ids := make([]string, 0, len(e.Card.Skills))
		for _, s := range e.Card.Skills {
			ids = append(ids, s.ID)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\n", terminalSafe(e.App), terminalSafe(terminalSafeLine(e.Card.Name, api.AgentCardNameMaxBytes)),
			terminalSafe(terminalSafeLine(fmt.Sprint(ids), 120)))
	}
	_ = tw.Flush()
	if out.NextAfter != "" {
		_, _ = fmt.Fprintf(osStdout, "More: gregale agent directory list --after %s\n", out.NextAfter)
	}
	return 0
}

func printAgentCard(e api.AgentDirectoryEntry) {
	c := e.Card
	_, _ = fmt.Fprintf(osStdout, "%s  %s\n  %s\n  Live deployment %s\n", terminalSafe(e.App), terminalSafe(terminalSafeLine(c.Name, api.AgentCardNameMaxBytes)),
		terminalSafe(terminalSafeLine(c.Description, api.AgentCardDescriptionMaxBytes)), e.DeploymentID)
	for _, s := range c.Skills {
		var extra []string
		if len(s.InputSchema) > 0 {
			extra = append(extra, "input schema")
		}
		if s.Output != nil {
			extra = append(extra, "output contract")
		}
		_, _ = fmt.Fprintf(osStdout, "  - %s: %s", s.ID, terminalSafe(terminalSafeLine(s.Description, 200)))
		if len(extra) > 0 {
			_, _ = fmt.Fprintf(osStdout, " (%s)", fmt.Sprint(extra))
		}
		_, _ = fmt.Fprintln(osStdout)
	}
}
