package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
)

const mcpPlanMandateUsage = "usage: gregale mcp connection mandate get <id> | --self, or gregale mcp connection mandate set <id> --max-plan hobby|pro|scale [--days N] | --clear"

// cmdMCPConnectionPlanMandate shows, sets or clears the plan an agent may
// upgrade the account to without asking (ADR-20261225143614 §2).
func cmdMCPConnectionPlanMandate(args []string) int {
	fs := newFlagSet("mcp-connections-plan-mandate", flag.ContinueOnError)
	self := fs.Bool("self", false, "the calling agent's own mandate (with its agent key)")
	maxPlan := fs.String("max-plan", "", "highest plan the agent may upgrade to without asking: hobby, pro or scale")
	days := fs.Int("days", api.AgentPlanMandateDefaultDays, "days until the mandate ends")
	remove := fs.Bool("clear", false, "remove the mandate; every upgrade asks a person again")
	flags, positional := splitArgsForFlags(args, "self", "clear")
	if err := fs.Parse(flags); err != nil || rejectUnexpectedFlagArgs(fs) {
		return 1
	}
	id, err := mandateConnectionID(*self, positional, *maxPlan != "" || *remove)
	if err == nil && *maxPlan != "" && *remove {
		err = errors.New("use --max-plan or --clear, not both")
	}
	if err != nil {
		return printErr("Plan mandate", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	var out api.AgentPlanMandateResponse
	switch {
	case *remove:
		err = client.ClearAgentConnectionPlanMandate(ctx, id)
	case *maxPlan != "":
		out, err = client.SetAgentConnectionPlanMandate(ctx, id, api.AgentPlanMandateRequest{MaxPlan: api.Plan(*maxPlan), ExpiresInDays: days})
	default:
		out, err = client.AgentConnectionPlanMandate(ctx, id)
	}
	if err != nil {
		return printErr("Plan mandate", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	printPlanMandate(out)
	return 0
}

func mandateConnectionID(self bool, positional []string, change bool) (string, error) {
	switch {
	case self && change:
		return "", errors.New("an agent cannot change its own mandate; a person runs this with the connection id")
	case self && len(positional) == 0:
		return "self", nil
	case !self && len(positional) == 1:
		return positional[0], nil
	}
	return "", errors.New("name one connection id, or --self; " + mcpPlanMandateUsage)
}

func printPlanMandate(out api.AgentPlanMandateResponse) {
	if !out.Active {
		_, _ = fmt.Fprintln(osStdout, "No plan mandate: a person approves every plan upgrade this agent asks for.")
		return
	}
	_, _ = fmt.Fprintf(osStdout, "May upgrade to: %s, %s a month before tax\n", out.MaxPlan, api.FormatBillingCents(out.MaxMonthlyPriceCents))
	_, _ = fmt.Fprintf(osStdout, "Until:          %s\n", out.ExpiresAt)
	_, _ = fmt.Fprintln(osStdout, "The account gets an email each time the agent uses it. Lowering or cancelling the plan ends it.")
}

// agentKeyCredential reports whether the CLI signs in with an agent key,
// which upgrades the plan through its own route.
func agentKeyCredential(acct api.AccountResponse) bool {
	return slices.Contains(acct.KeyScopes, api.ScopeAgent)
}
