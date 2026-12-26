package main

// `gregale agent package semantic` (ADR-20261218233807 amendment 13): search
// a context package by meaning, with the account's own AI integration.

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/onebox-faas/faas/pkg/api"
)

const agentContextSemanticUsage = "usage: gregale agent package semantic <enable|status|disable> <name> [--integration ID --model MODEL]"

func cmdAgentContextSemantic(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("agent package semantic", flag.ContinueOnError)
	integration := fs.String("integration", "", "the ID of an OpenAI or Gemini integration")
	model := fs.String("model", "", "the embedding model")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 2 || (positional[0] == "enable") != (*integration != "" && *model != "") {
		PrintUsage(os.Stderr, agentContextSemanticUsage, "agent-contexts")
		return 1
	}
	action, name := positional[0], positional[1]
	if action != "enable" && action != "status" && action != "disable" {
		printCommandValidation(os.Stderr, "unknown agent package semantic subcommand %q\n", action)
		PrintUsage(os.Stderr, agentContextSemanticUsage, "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	if action == "disable" {
		if err := client.DeleteAgentContextSemanticSearch(ctx, name); err != nil {
			return printErr("Could not turn off search by meaning", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(map[string]any{"package": name, "disabled": true}))
		}
		PrintOK(osStdout, "Searches of %s use keywords only", name)
		return 0
	}
	var out api.AgentContextSemanticSearch
	if action == "enable" {
		out, err = client.SetAgentContextSemanticSearch(ctx, name, api.AgentContextSemanticSearchRequest{IntegrationID: *integration, Model: *model})
	} else {
		out, err = client.GetAgentContextSemanticSearch(ctx, name)
	}
	if err != nil {
		return printErr("Could not "+action+" search by meaning", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	_, _ = fmt.Fprintf(osStdout, "%s is searched by meaning with %s (integration %s)\n", out.Package, out.Model, out.IntegrationID)
	_, _ = fmt.Fprintf(osStdout, "  %d of %d files of the live version indexed\n", out.Indexed, out.Files)
	if out.Truncated {
		_, _ = fmt.Fprintln(osStdout, "  the version is larger than what is indexed; keywords still search all of it")
	}
	if out.Failed > 0 {
		_, _ = fmt.Fprintf(osStdout, "  %d files failed: %s; try again with enable\n", out.Failed, out.ErrorCode)
		return 1
	}
	return 0
}
