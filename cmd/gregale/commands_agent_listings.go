package main

// `gregale agent listing|allowance|approval` (dispatched as `agents
// listings|allowances|approvals`; ADR-20261218143724 slice 3a): list an agent
// for other accounts, allow an organization's agents to call a listed agent,
// and decide offers held for a person.
import (
	"context"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentListingsUsage   = "usage: gregale agent listing create <app> [--skill ID]... [--public | --account ID...] [--max-concurrent N] [--manual-accept] [--oauth-issuer URL [--oauth-audience AUD]] [--mission-budget USD] | list | revoke <id> | pending | accept <id> | reject <id>"
	agentAllowancesUsage = "usage: gregale agent allowance create <listed-app> --org SLUG [--approval first|always|never] [--monthly-limit USD] | list --org SLUG | update <id> --org SLUG [--approval first|always|never] [--monthly-limit USD] | revoke <id> --org SLUG"
	agentApprovalsUsage  = "usage: gregale agent approval list --org SLUG | approve <id> --org SLUG | deny <id> --org SLUG"
)

func cmdAgentListings(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, agentListingsUsage, "agents")
		return 1
	}
	verb := args[0]
	fs := newFlagSet("agent listing "+verb, flag.ContinueOnError)
	var skills, accounts repeatedFlag
	fs.Var(&skills, "skill", "card skill others may use (repeatable)")
	fs.Var(&accounts, "account", "account ID that may call the agent (repeatable)")
	public := fs.Bool("public", false, "let every account find and call the agent")
	maxConcurrent := fs.Int("max-concurrent", 0, "open handoffs from other accounts at once")
	manual := fs.Bool("manual-accept", false, "hold each offer until a person accepts it")
	oauthIssuer := fs.String("oauth-issuer", "", "OAuth issuer whose tokens may call the agent over A2A")
	oauthAudience := fs.String("oauth-audience", "", "audience those tokens must carry (default: the agent's A2A URL)")
	missionBudget := fs.String("mission-budget", "", "budget in USD of each A2A caller conversation's mission (default 10)")
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	known := slices.Contains([]string{"create", "list", "revoke", "pending", "accept", "reject"}, verb)
	noArgs := verb == "list" || verb == "pending"
	if !known || (noArgs && fs.NArg() != 0) || (!noArgs && fs.NArg() != 1) || (verb != "create" && fs.NFlag() > 0) {
		PrintUsage(os.Stderr, agentListingsUsage, "agents")
		return 1
	}
	var budgetCents int64
	if flagWasSet(fs, "mission-budget") {
		cents, err := parseUSDCents(*missionBudget)
		if err != nil || cents < 1 || cents > api.AgentMissionMaxBudgetCents {
			_, _ = fmt.Fprintf(os.Stderr, "--mission-budget takes a dollar amount from 0.01 to %s, such as 25 or 12.50\n", dollars(api.AgentMissionMaxBudgetCents))
			return 1
		}
		budgetCents = cents
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	switch verb {
	case "create":
		l, err := client.CreateAgentListing(ctx, api.CreateAgentListingRequest{MissionBudgetCents: budgetCents,
			App: fs.Arg(0), Skills: skills, Public: *public, Accounts: accounts,
			MaxConcurrent: *maxConcurrent, ManualAccept: *manual,
			OAuthIssuer: *oauthIssuer, OAuthAudience: *oauthAudience,
		})
		if err != nil {
			return printErr("Could not list the agent", err)
		}
		return printAgentListings(verb, []api.AgentListing{l})
	case "list":
		out, err := client.ListAgentListings(ctx)
		if err != nil {
			return printErr("Could not list the account's agent listings", err)
		}
		return printAgentListings(verb, out.Items)
	case "revoke":
		l, err := client.RevokeAgentListing(ctx, fs.Arg(0))
		if err != nil {
			return printErr("Could not revoke the listing", err)
		}
		return printAgentListings(verb, []api.AgentListing{l})
	case "pending":
		out, err := client.ListAgentListingOffers(ctx)
		if err != nil {
			return printErr("Could not list offers waiting for you", err)
		}
		return printAgentHeldHandoffs(out.Items, "No offers waiting for you.")
	}
	decision := verb
	if verb == "reject" {
		decision = "decline"
	}
	h, err := client.DecideAgentListingOffer(ctx, fs.Arg(0), decision)
	if err != nil {
		return printErr("Could not "+verb+" the offer", err)
	}
	return printAgentHeldHandoffs([]api.AgentHeldHandoff{h}, "")
}

// printAgentOrgRequired names the one missing flag: the shared usage line
// opens with create's, which said nothing about list (prod hunt r162).
func printAgentOrgRequired(noun, verb string) int {
	printCommandValidation(os.Stderr, "gregale agent %s %s needs --org SLUG; `gregale org list` shows your organizations\n", noun, verb)
	return 1
}

func cmdAgentAllowances(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, agentAllowancesUsage, "agents")
		return 1
	}
	verb := args[0]
	fs := newFlagSet("agent allowance "+verb, flag.ContinueOnError)
	org := fs.String("org", "", "organization slug")
	approval := fs.String("approval", "", "when a person approves offers: first (default), always or never")
	limit := fs.String("monthly-limit", "", "USD per UTC month the organization's agents may spend on the agent's paid skills (default 0: free skills only)")
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	known := slices.Contains([]string{"create", "list", "update", "revoke"}, verb)
	if known && *org == "" {
		return printAgentOrgRequired("allowance", verb)
	}
	changes := verb == "create" || verb == "update"
	if !known || (verb == "list" && fs.NArg() != 0) || (verb != "list" && fs.NArg() != 1) || *org == "" || (!changes && (flagWasSet(fs, "approval") || flagWasSet(fs, "monthly-limit"))) ||
		(verb == "update" && !flagWasSet(fs, "approval") && !flagWasSet(fs, "monthly-limit")) {
		PrintUsage(os.Stderr, agentAllowancesUsage, "agents")
		return 1
	}
	var limitCents *int64
	if flagWasSet(fs, "monthly-limit") {
		cents, err := parseUSDCents(*limit)
		if err != nil || cents > api.AgentAllowanceMaxMonthlyCents {
			_, _ = fmt.Fprintf(os.Stderr, "--monthly-limit takes a dollar amount from 0 to %s, such as 25 or 12.50\n", dollars(api.AgentAllowanceMaxMonthlyCents))
			return 1
		}
		limitCents = &cents
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	var items []api.AgentAllowance
	switch verb {
	case "create":
		req := api.CreateAgentAllowanceRequest{Agent: fs.Arg(0), Approval: *approval}
		if limitCents != nil {
			req.MonthlyLimitCents = *limitCents
		}
		a, err := client.CreateAgentAllowance(ctx, *org, req)
		if err != nil {
			return printErr("Could not allow the agent", err)
		}
		items = []api.AgentAllowance{a}
	case "update":
		req := api.UpdateAgentAllowanceRequest{MonthlyLimitCents: limitCents}
		if flagWasSet(fs, "approval") {
			req.Approval = approval
		}
		a, err := client.UpdateAgentAllowance(ctx, *org, fs.Arg(0), req)
		if err != nil {
			return printErr("Could not update the allowance", err)
		}
		items = []api.AgentAllowance{a}
	case "list":
		out, err := client.ListAgentAllowances(ctx, *org)
		if err != nil {
			return printErr("Could not list the organization's allowances", err)
		}
		items = out.Items
	default:
		a, err := client.RevokeAgentAllowance(ctx, *org, fs.Arg(0))
		if err != nil {
			return printErr("Could not revoke the allowance", err)
		}
		items = []api.AgentAllowance{a}
	}
	if jsonOutput {
		if verb == "list" {
			return jsonOut(writeJSON(api.AgentAllowanceList{Items: items}))
		}
		return jsonOut(writeJSON(items[0]))
	}
	if len(items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No allowances.")
		return 0
	}
	tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tAGENT\tAPPROVAL\tPAID SKILLS THIS MONTH\tSTATE")
	for _, a := range items {
		paid := "free skills only"
		if a.MonthlyLimitCents > 0 {
			paid = dollars(a.SpentCents) + " of " + dollars(a.MonthlyLimitCents)
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", a.ID, a.App, a.Approval, paid, revokedState(a.RevokedAt.IsZero()))
	}
	return jsonOut(tw.Flush())
}

func cmdAgentApprovals(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, agentApprovalsUsage, "agents")
		return 1
	}
	verb := args[0]
	fs := newFlagSet("agent approval "+verb, flag.ContinueOnError)
	org := fs.String("org", "", "organization slug")
	if err := parseInterspersed(fs, args[1:]); err != nil {
		return 1
	}
	wantArgs := map[string]int{"list": 0, "approve": 1, "deny": 1}
	n, ok := wantArgs[verb]
	if !ok || fs.NArg() != n || *org == "" {
		PrintUsage(os.Stderr, agentApprovalsUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	if verb == "list" {
		out, err := client.ListAgentHandoffApprovals(ctx, *org)
		if err != nil {
			return printErr("Could not list offers waiting for approval", err)
		}
		return printAgentHeldHandoffs(out.Items, "No offers waiting for approval.")
	}
	h, err := client.DecideAgentHandoffApproval(ctx, *org, fs.Arg(0), verb)
	if err != nil {
		return printErr("Could not "+verb+" the offer", err)
	}
	return printAgentHeldHandoffs([]api.AgentHeldHandoff{h}, "")
}

func revokedState(live bool) string {
	if live {
		return "live"
	}
	return "revoked"
}

func printAgentListings(verb string, items []api.AgentListing) int {
	if jsonOutput {
		if verb != "list" {
			return jsonOut(writeJSON(items[0]))
		}
		return jsonOut(writeJSON(api.AgentListingList{Items: items}))
	}
	if len(items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No agent listings.")
		return 0
	}
	tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tAPP\tWHO\tSKILLS\tMAX\tSTATE")
	for _, l := range items {
		who := fmt.Sprintf("%d accounts", len(l.Accounts))
		if l.Public {
			who = "everyone"
		}
		if l.OAuthIssuer != "" {
			who += " + " + l.OAuthIssuer
		}
		skills := "all"
		if len(l.Skills) > 0 {
			skills = strings.Join(l.Skills, ",")
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%d\t%s\n", l.ID, l.App, who, skills, l.MaxConcurrent, revokedState(l.RevokedAt.IsZero()))
	}
	return jsonOut(tw.Flush())
}

// printAgentHeldHandoffs prints offers held for a person. Task text is
// untrusted agent output, possibly from another account: it is cut to one
// line and cannot move the cursor.
func printAgentHeldHandoffs(items []api.AgentHeldHandoff, empty string) int {
	if jsonOutput {
		if empty == "" && len(items) == 1 {
			return jsonOut(writeJSON(items[0]))
		}
		return jsonOut(writeJSON(api.AgentHeldHandoffList{Items: items}))
	}
	if len(items) == 0 {
		_, _ = fmt.Fprintln(osStdout, empty)
		return 0
	}
	tw := tabwriter.NewWriter(osStdout, 0, 4, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tFROM\tAGENT\tSKILL\tWAITING ON\tTASK")
	for _, h := range items {
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", terminalSafe(h.ID), terminalSafe(terminalSafeLine(h.From, 128)),
			terminalSafe(terminalSafeLine(h.Agent, 128)), terminalSafe(terminalSafeLine(h.Skill, 128)),
			terminalSafe(strings.Join(h.Holds, ",")), terminalSafe(terminalSafeLine(h.Task, agentRunArgumentsWidth)))
	}
	return jsonOut(tw.Flush())
}
