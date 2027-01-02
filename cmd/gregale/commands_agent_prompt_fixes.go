package main

// `gregale agent failure fix create|list|apply` (ADR-20261227160000 §3):
// tests the prompt that an explanation suggested on past runs of the agent.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentPromptFixUsage      = "usage: gregale agent failure fix create <agent> <group> [--explanation ID] [--budget USD] [--wait] [--json]"
	agentPromptFixesUsage    = "usage: gregale agent failure fix list <agent> [--json]"
	agentPromptFixApplyUsage = "usage: gregale agent failure fix apply <agent> <fix> [--json]"
	agentPromptFixPoll       = 5 * time.Second
	agentPromptFixWait       = 2 * time.Hour
)

func cmdAgentPromptFix(args []string) int {
	fs := newFlagSet("agents failures-fix", flag.ContinueOnError)
	explanation := fs.String("explanation", "", "explanation whose prompt to test; default: the newest with one")
	budget := fs.String("budget", "", "most model spend of all replays and a second try together, in USD (default 2)")
	wait := fs.Bool("wait", false, "wait until the tests end")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 2 {
		PrintUsage(os.Stderr, agentPromptFixUsage, "agents")
		return 1
	}
	req := api.CreateAgentPromptFixRequest{ExplanationID: *explanation}
	if *budget != "" {
		amount, err := parseUSDMillicents(*budget)
		if err != nil {
			return printErr("Invalid --budget", err)
		}
		// The API reads a missing budget, not 0, as its default.
		if amount < 1 {
			return printErr("Invalid --budget", errors.New("the replays need a budget above $0; leave --budget out for $2"))
		}
		req.BudgetMillicents = amount
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, agent := context.Background(), fs.Arg(0)
	fix, err := client.CreateAgentPromptFix(ctx, agent, fs.Arg(1), req)
	if err != nil {
		return printErr("Could not test the suggested prompt", err)
	}
	if *wait {
		if fix, err = waitAgentPromptFix(ctx, client, agent, fix); err != nil {
			return printErr("Could not read the fix", err)
		}
	}
	if jsonOutput {
		return jsonOut(writeJSON(fix))
	}
	renderAgentPromptFix(osStdout, fix)
	if fix.FinishedAt == nil {
		_, _ = fmt.Fprintf(osStdout, "\nFollow it: gregale agent failure fix list %s\n", terminalSafe(agent))
	}
	if fix.State == api.AgentPromptFixFailed || fix.State == api.AgentPromptFixRejected {
		return 1
	}
	return 0
}

func waitAgentPromptFix(ctx context.Context, c *api.Client, agent string, fix api.AgentPromptFix) (api.AgentPromptFix, error) {
	ctx, cancel := context.WithTimeout(ctx, agentPromptFixWait)
	defer cancel()
	tick := time.NewTicker(agentPromptFixPoll)
	defer tick.Stop()
	_, _ = fmt.Fprintf(os.Stderr, "Replaying %d past runs with the suggested prompt (fix %s)...\n", len(fix.Replays), terminalSafe(fix.ID))
	for fix.FinishedAt == nil {
		select {
		case <-ctx.Done():
			return fix, errors.New("the tests are still running; read them later with agent failure fix list")
		case <-tick.C:
		}
		next, err := c.GetAgentPromptFix(ctx, agent, fix.ID)
		if err != nil {
			if retryableRolloutPoll(err) {
				continue
			}
			return fix, err
		}
		fix = next
	}
	return fix, nil
}

func cmdAgentPromptFixes(args []string) int {
	fs := newFlagSet("agents failures-fixes", flag.ContinueOnError)
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 {
		PrintUsage(os.Stderr, agentPromptFixesUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.ListAgentPromptFixes(context.Background(), fs.Arg(0))
	if err != nil {
		return printErr("Could not list the agent's prompt fixes", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if len(out.Items) == 0 {
		_, _ = fmt.Fprintf(osStdout, "No prompt fixes yet. Test one: gregale agent failure fix create %s <group>\n", terminalSafe(fs.Arg(0)))
	}
	for i, fix := range out.Items {
		if i > 0 {
			_, _ = fmt.Fprintln(osStdout)
		}
		renderAgentPromptFix(osStdout, fix)
	}
	return 0
}

func cmdAgentPromptFixApply(args []string) int {
	fs := newFlagSet("agents failures-fix-apply", flag.ContinueOnError)
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 2 {
		PrintUsage(os.Stderr, agentPromptFixApplyUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	fix, err := client.ApplyAgentPromptFix(context.Background(), fs.Arg(0), fs.Arg(1))
	if err != nil {
		return printErr("Could not apply the fix", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(fix))
	}
	PrintOK(osStdout, "Version %d of %s has the new prompt", fix.AppliedVersion, terminalSafe(fix.Agent))
	return 0
}

func renderAgentPromptFix(w io.Writer, f api.AgentPromptFix) {
	count := map[string]int{}
	for _, r := range f.Replays {
		if r.Attempt == f.Attempt {
			count[r.Verdict]++
		}
	}
	_, _ = fmt.Fprintf(w, "Fix %s (%s) of failure %s, changes version %d\n", terminalSafe(f.ID), terminalSafe(f.State), terminalSafe(f.GroupID), f.BaseVersion)
	if f.Attempt > 1 {
		_, _ = fmt.Fprintln(w, "  Try:              2, after the tests spoke against the first prompt")
	} else if f.RetryExplanationID != "" && f.FinishedAt == nil {
		_, _ = fmt.Fprintln(w, "  Try:              1 did not help; a model is reading why")
	}
	_, _ = fmt.Fprintf(w, "  Failed runs:      %d fixed, %d still fail\n", count[api.AgentPromptFixFixed], count[api.AgentPromptFixStillFails])
	_, _ = fmt.Fprintf(w, "  Successful runs:  %d same result, %d other result, %d now fail\n", count[api.AgentPromptFixSame],
		count[api.AgentPromptFixChanged], count[api.AgentPromptFixWorse])
	_, _ = fmt.Fprintf(w, "  Not tested:       %d\n", count[""]+count[api.AgentPromptFixNotJudged])
	_, _ = fmt.Fprintf(w, "  Model spend:      %s of %s\n", financialMoney(f.ModelSpendMillicents), financialMoney(f.BudgetMillicents))
	if f.Detail != "" {
		printExplanationText(w, "  ", f.Detail)
	}
	switch {
	case f.PullRequest != nil:
		_, _ = fmt.Fprintf(w, "  Pull request:     %s\n", terminalSafe(f.PullRequest.URL))
	case f.State == api.AgentPromptFixReady:
		_, _ = fmt.Fprintln(w, "\nNew prompt (not applied)")
		printExplanationText(w, "  ", f.Prompt)
		_, _ = fmt.Fprintf(w, "\nUse it: gregale agent failure fix apply %s %s\n", terminalSafe(f.Agent), terminalSafe(f.ID))
	}
	if f.UntrustedSamples {
		_, _ = fmt.Fprintln(w, "The runs it was made from read outside content, which can have shaped the prompt. Check it before you use it.")
	}
}
