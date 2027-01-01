package main

// `gregale agent run` (dispatched as `agents runs`; ADR-20261027090016
// amendment 2): read runs (commands_agent_runs.go), list the calls a hosted agent run is waiting on, and approve
// or deny them. Hosted agents are the internal agents capability, so the
// command stays out of customer discovery until the capability is released
// to the account.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentsUsage            = "usage: gregale agent <run start|run list|run get|run compare|run choose|run trace|run approval list|run approve|run deny|run steps|run rewind|input list|input respond|oauth client list|oauth client create|oauth client delete|conversation …|connection list|connection get|connection start|connection revoke|mission list|mission get|mission events|mission cancel|mission budget|directory list|directory get|listing …|offer …|allowance …|remote …|approval …|mcp generate|validate|dev|test|tests|replay|capture|stats|score …|telemetry …|trace …|scoring get|rollout get|rollout promote|rollout rollback|team list|team run|pull|adopt|failure list|failure explain|failure explanation list|failure fix create|failure fix list|failure fix apply|memory …|rule check> [args]"
	agentRunApprovalsUsage = "usage: gregale agent run approval list <run-id> [--json]"
	// agentRunArgumentsWidth caps the untrusted arguments summary in the
	// approvals table so one row stays on one terminal line.
	agentRunArgumentsWidth = 60
)

func cmdAgents(args []string) int {
	parent, _ := lookupCliCommand("agents")
	if len(args) == 0 {
		PrintUsage(os.Stderr, agentsUsage, "agents")
		return 1
	}
	if args[0] == "runs" {
		return cmdAgentsRuns(args[1:])
	}
	if args[0] == "inputs" {
		return cmdAgentInputs(args[1:])
	}
	if args[0] == "missions" {
		return cmdAgentMissions(args[1:])
	}
	if args[0] == "conversations" {
		return cmdAgentConversations(args[1:])
	}
	if args[0] == "directory" {
		return cmdAgentDirectory(args[1:])
	}
	switch args[0] {
	case "listings":
		return cmdAgentListings(args[1:])
	case "offers":
		return cmdAgentOffers(args[1:])
	case "allowances":
		return cmdAgentAllowances(args[1:])
	case "remotes":
		return cmdAgentRemotes(args[1:])
	case "approvals":
		return cmdAgentApprovals(args[1:])
	case "oauth-clients":
		return cmdAgentOAuthClients(args[1:])
	case "connections":
		return cmdAgentConnections(args[1:])
	case "mcp-generate":
		return cmdAgentMCPGenerate(args[1:])
	case "validate":
		return cmdAgentValidate(args[1:])
	case "dev":
		return cmdAgentDev(args[1:])
	case "test":
		return cmdAgentTest(args[1:])
	case "tests":
		return cmdAgentTests(args[1:])
	case "test-suggestions":
		return cmdAgentTestSuggestions(args[1:])
	case "replay":
		return cmdAgentReplay(args[1:])
	case "capture":
		return cmdAgentCapture(args[1:])
	case "score":
		return cmdAgentScore(args[1:])
	case "trace":
		return cmdAgentTrace(args[1:])
	case "telemetry":
		return cmdAgentTelemetry(args[1:])
	case "stats":
		return cmdAgentStats(args[1:])
	case "export":
		return cmdAgentExport(args[1:])
	case "scoring":
		return cmdAgentScoring(args[1:])
	case "rollout":
		return cmdAgentRollout(args[1:])
	case "pull":
		return cmdAgentPull(args[1:])
	case "team":
		return cmdAgentTeam(args[1:])
	case "adopt":
		return cmdAgentAdopt(args[1:])
	case "memories":
		return cmdAgentMemories(args[1:])
	case "rules-check":
		return cmdAgentRuleCheck(args[1:])
	case "failures":
		return cmdAgentFailures(args[1:])
	case "failures-explain":
		return cmdAgentFailureExplain(args[1:])
	case "failures-explanations":
		return cmdAgentFailureExplanations(args[1:])
	case "failures-fix":
		return cmdAgentPromptFix(args[1:])
	case "failures-fixes":
		return cmdAgentPromptFixes(args[1:])
	case "failures-fix-apply":
		return cmdAgentPromptFixApply(args[1:])
	}
	return printUnknownSubcommand(os.Stderr, "agents", parent, args[0])
}

func cmdAgentsRuns(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, agentsUsage, "agents")
		return 1
	}
	switch args[0] {
	case "start":
		return cmdAgentRunStart(args[1:])
	case subList:
		return cmdAgentRunList(args[1:])
	case subGet:
		return cmdAgentRunGet(args[1:])
	case "compare":
		return cmdAgentRunCompare(args[1:])
	case "choose":
		return cmdAgentRunChoose(args[1:])
	case "trace":
		return cmdAgentRunTrace(args[1:])
	case "approvals":
		return cmdAgentRunApprovals(args[1:])
	case api.AgentRunApprovalDecisionApprove, api.AgentRunApprovalDecisionDeny:
		return cmdAgentRunDecide(args[0], args[1:])
	case "steps":
		return cmdAgentRunSteps(args[1:])
	case "rewind":
		return cmdAgentRunRewind(args[1:])
	}
	return printUnknownSubcommand(os.Stderr, "agents runs", nestedCliCommand("agents", "runs"), args[0])
}

func cmdAgentRunApprovals(args []string) int {
	fs := newFlagSet("agents runs approvals", flag.ContinueOnError)
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || fs.Arg(0) == "" {
		PrintUsage(os.Stderr, agentRunApprovalsUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListAgentRunApprovals(context.Background(), fs.Arg(0))
	if err != nil {
		return printErr("Could not list the run's approvals", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if len(out.Items) == 0 {
		_, _ = fmt.Fprintf(osStdout, "Run %s has no approvals.\n", terminalSafe(fs.Arg(0)))
		return 0
	}
	printAgentRunApprovals(out.Items)
	return 0
}

func printAgentRunApprovals(items []api.AgentRunApproval) {
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tTOOL\tREASON\tSTATE\tEXPIRES\tARGUMENTS")
	for _, a := range items {
		// The summary and tool name are agent text: one line, no escapes.
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", terminalSafe(a.ID), terminalSafe(terminalSafeLine(a.Tool, 40)), terminalSafe(a.Reason),
			terminalSafe(a.State), a.ExpiresAt.UTC().Format(time.RFC3339),
			terminalSafe(terminalSafeLine(a.ArgumentsSummary, agentRunArgumentsWidth)))
	}
	_ = tw.Flush()
	// Whoever approves has to see what the table's column cut or cleaned.
	for _, a := range items {
		if a.State != api.AgentRunApprovalPending {
			continue
		}
		if terminalSafeLine(a.ArgumentsSummary, agentRunArgumentsWidth) != a.ArgumentsSummary {
			_, _ = fmt.Fprintf(osStdout, "\nArguments of %s:\n  %s\n", terminalSafe(a.ID), terminalSafe(a.ArgumentsSummary))
		}
		if a.Detail != "" {
			_, _ = fmt.Fprintf(osStdout, "\nWhy %s waits: %s\n", terminalSafe(a.ID), terminalSafe(a.Detail))
		}
		if a.ArgumentsIncomplete {
			_, _ = fmt.Fprintf(osStdout, "\nWarning: %s sends more than its arguments show: they are too long or hold bytes that cannot be shown. Deny it unless you know what the rest is.\n", terminalSafe(a.ID))
		}
	}
}

// cmdAgentRunDecide approves or denies one pending approval of a run.
func cmdAgentRunDecide(decision string, args []string) int {
	usage := "usage: gregale agent run " + decision + " <run-id> <approval-id> [--note TEXT] [--json]"
	fs := newFlagSet("agents runs "+decision, flag.ContinueOnError)
	note := fs.String("note", "", "note recorded with the decision")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 2 || fs.Arg(0) == "" || fs.Arg(1) == "" {
		PrintUsage(os.Stderr, usage, "agents")
		return 1
	}
	runID, approvalID := fs.Arg(0), fs.Arg(1)
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	approval, err := client.DecideAgentRunApproval(context.Background(), runID, approvalID,
		api.DecideAgentRunApprovalRequest{Decision: decision, Note: *note})
	if err != nil {
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Problem.Code == api.CodeAgentRunApprovalClosed {
			closed := *apiErr
			closed.Problem.Hint = "Only a pending approval takes a decision; see the run's approvals with `gregale agent run approval list " + runID + "`."
			err = &closed
		}
		return printErr("Could not "+decision+" the approval", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(approval))
	}
	PrintOK(osStdout, "Approval %s for %s is %s", terminalSafe(approval.ID), terminalSafe(terminalSafeLine(approval.Tool, 40)), terminalSafe(approval.State))
	return 0
}
