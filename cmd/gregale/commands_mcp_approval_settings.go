package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// Approvals are opt-in (ADR-20261104140058 amendment 2026-12-06): by default
// an agent asks a person only before billing changes. These commands widen
// or narrow that for the account's agents or for one agent.

const (
	mcpApprovalDefaultsUsage   = "usage: gregale mcp server approval default get | set LIST | set --reset [--json]"
	mcpConnectionApprovalUsage = "usage: gregale mcp connection approval get <id> | set <id> LIST | set <id> --reset [--json]"
)

// cmdMCPApprovalDefaults shows or changes what the account's agents that
// chose nothing themselves ask a person to approve.
func cmdMCPApprovalDefaults(args []string) int {
	fs := newFlagSet("mcp approval-defaults", flag.ContinueOnError)
	set := fs.String("set", "", "kinds of action to approve: "+approvalCategoryChoices())
	reset := fs.Bool("reset", false, "return to the platform default (billing only)")
	flags, positional := splitArgsForFlags(args, "reset")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if len(positional) > 1 {
		return printErr("Agent approvals", errors.New(mcpApprovalDefaultsUsage))
	}
	categories, change, err := approvalSettingsChange(fs, *set, *reset, positional)
	if err != nil {
		return printErr("Agent approvals", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	var out api.AgentApprovalSettingsResponse
	switch {
	case *reset:
		out, err = client.ResetAccountAgentApprovals(ctx)
	case change:
		out, err = client.SetAccountAgentApprovals(ctx, categories)
	default:
		out, err = client.AccountAgentApprovals(ctx)
	}
	if err != nil {
		return printErr("Could not update the agent approvals", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	printAgentApprovalSettings(out)
	return 0
}

// cmdMCPConnectionApprovals shows or changes what one agent asks a person to
// approve.
func cmdMCPConnectionApprovals(args []string) int {
	fs := newFlagSet("mcp-connections-approvals", flag.ContinueOnError)
	set := fs.String("set", "", "kinds of action to approve: "+approvalCategoryChoices())
	reset := fs.Bool("reset", false, "follow the account's default again")
	flags, positional := splitArgsForFlags(args, "reset")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if len(positional) < 1 || len(positional) > 2 {
		return printErr("Agent approvals", errors.New("name one connection id; "+mcpConnectionApprovalUsage))
	}
	categories, change, err := approvalSettingsChange(fs, *set, *reset, positional[1:])
	if err != nil {
		return printErr("Agent approvals", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, id := context.Background(), positional[0]
	var out api.AgentApprovalSettingsResponse
	switch {
	case *reset:
		out, err = client.ResetAgentConnectionApprovals(ctx, id)
	case change:
		out, err = client.SetAgentConnectionApprovals(ctx, id, categories)
	default:
		out, err = client.AgentConnectionApprovals(ctx, id)
	}
	if err != nil {
		return printErr("Could not update the agent's approvals", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	printAgentApprovalSettings(out)
	return 0
}

// approvalSettingsChange reads the categories (a positional LIST or --set)
// or --reset; change is false when none was given.
func approvalSettingsChange(fs *flag.FlagSet, set string, reset bool, list []string) ([]string, bool, error) {
	setGiven := flagWasSet(fs, "set")
	if len(list) == 1 {
		if setGiven {
			return nil, false, errors.New("give the categories once")
		}
		set, setGiven = list[0], true
	}
	switch {
	case setGiven && reset:
		return nil, false, errors.New("give categories or --reset, not both")
	case reset:
		return nil, true, nil
	case !setGiven:
		return nil, false, nil
	}
	categories, err := api.NormalizeAgentApprovalCategories(splitList(set))
	if err != nil || len(splitList(set)) == 0 {
		if err == nil {
			err = errors.New("name categories, all or none")
		}
		return nil, false, err
	}
	return categories, true, nil
}

func approvalCategoryChoices() string {
	return strings.Join(api.AgentApprovalCategories, ", ") + ", all or none"
}

func printAgentApprovalSettings(out api.AgentApprovalSettingsResponse) {
	who, asks := "Your agents ask", "nothing: they act without asking"
	if out.ConnectionID != "" {
		who, asks = "This agent asks", "nothing: it acts without asking"
	}
	if len(out.ApprovalCategories) > 0 {
		asks = strings.Join(out.ApprovalCategories, ", ")
	}
	source := map[string]string{
		api.AgentApprovalSourceConnection: "its own setting",
		api.AgentApprovalSourceAccount:    "your account's default",
		api.AgentApprovalSourceDefault:    "the platform default",
	}[out.Source]
	_, _ = fmt.Fprintf(osStdout, "%s a person to approve: %s (%s)\n", who, asks, source)
	if len(out.Floor) > 0 {
		_, _ = fmt.Fprintf(osStdout, "The organization always requires approval for: %s\n", strings.Join(out.Floor, ", "))
	}
	_, _ = fmt.Fprintln(osStdout, "An agent past its monthly budget still asks before adding capacity.")
}
