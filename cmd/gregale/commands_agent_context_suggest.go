package main

// `gregale agent package suggest` (ADR-20261218233807 amendment 15): a model
// reads why runs failed and what agents could not find out, and suggests
// fixes to the package. It shows the cost and asks first.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const agentContextSuggestUsage = "usage: gregale agent package suggest <name> (--integration ID --model MODEL [--max-fixes N] [--test-calls N] [--dry-run | --yes] [--no-wait] | --show ID)"

func cmdAgentContextSuggest(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("agent package suggest", flag.ContinueOnError)
	integration := fs.String("integration", "", "the ID of the AI integration to use")
	model := fs.String("model", "", "the model that suggests, drafts and compares")
	maxFixes := fs.Int("max-fixes", api.AgentContextSuggestFixesDefault, "most fixes to suggest")
	testCalls := fs.Int("test-calls", api.AgentContextSuggestTestDefault, "past calls to test each fix on; 0 tests none")
	dryRun := fs.Bool("dry-run", false, "only show what it reads and costs")
	yes := fs.Bool("yes", false, "do not ask before starting")
	noWait := fs.Bool("no-wait", false, "do not wait for the fixes")
	show := fs.String("show", "", "show an earlier request by ID")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || (*show == "") == (*integration == "" || *model == "") {
		PrintUsage(os.Stderr, agentContextSuggestUsage, "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, name := context.Background(), positional[0]
	if *show != "" {
		out, err := client.GetAgentContextSuggestion(ctx, name, *show)
		if err != nil {
			return printErr("Could not read the suggested fixes", err)
		}
		return printAgentContextSuggestion(out)
	}
	req := api.AgentContextSuggestionRequest{Integration: *integration, Model: *model, MaxFixes: maxFixes, TestCalls: testCalls, DryRun: true}
	if *dryRun || !*yes {
		out, err := client.SuggestAgentContextFixes(ctx, name, req)
		if err != nil {
			return printErr("Could not estimate the cost", err)
		}
		if *dryRun && jsonOutput {
			return jsonOut(writeJSON(out))
		}
		if !jsonOutput {
			printAgentContextSuggestionEstimate(out)
		}
		if *dryRun {
			return 0
		}
		if code := confirmYesNo("Start?", "--yes", "the request for fixes"); code != 0 {
			return code
		}
	}
	req.DryRun = false
	out, err := client.SuggestAgentContextFixes(ctx, name, req)
	if err != nil {
		return printErr("Could not ask for fixes", err)
	}
	if !*noWait {
		deadline := time.Now().Add(time.Duration(api.AgentContextEvaluationInterruptedMin) * time.Minute)
		for agentContextSuggestionOpen(out) {
			if time.Now().After(deadline) {
				return printErr("Still running", fmt.Errorf("check later with gregale agent package suggest %s --show %s", name, out.ID))
			}
			time.Sleep(3 * time.Second)
			if out, err = client.GetAgentContextSuggestion(ctx, name, out.ID); err != nil {
				return printErr("Could not read the suggested fixes", err)
			}
		}
	}
	return printAgentContextSuggestion(out)
}

// agentContextSuggestionOpen reports whether a fix is still to be found,
// drafted or tested.
func agentContextSuggestionOpen(s api.AgentContextSuggestion) bool {
	return s.State == api.AgentContextSuggestionRunning || slices.ContainsFunc(s.Fixes, func(f api.AgentContextSuggestedFix) bool {
		return f.TestPending || f.Proposal.Status == api.AgentContextProposalDrafting
	})
}

func printAgentContextSuggestionEstimate(s api.AgentContextSuggestion) {
	_, _ = fmt.Fprintf(osStdout, "%s reads the files of %s@%d, %d failed runs and %d unanswered questions, on your key.\n", s.Model, s.Package, s.BaseVersion, s.Failures, s.Questions)
	if s.Estimate == nil {
		return
	}
	if s.Estimate.UnexplainedFailures > 0 {
		_, _ = fmt.Fprintf(osStdout, "  %d more failed runs have no note that says why, so they do not help\n", s.Estimate.UnexplainedFailures)
	}
	test := fmt.Sprintf("tested on %d past calls each", s.TestCalls)
	if s.TestCalls == 0 {
		test = "not tested: no past call of this version was captured, or --test-calls is 0"
	}
	_, _ = fmt.Fprintf(osStdout, "  at most %d fixes, %s\n", s.MaxFixes, test)
	cost := "the model's price is not known"
	if s.Estimate.CostMillicentsMax != nil {
		cost = "about " + formatMillicentsUSD(*s.Estimate.CostMillicentsMax)
	}
	_, _ = fmt.Fprintf(osStdout, "  at most %d model calls, %d input and %d output tokens: %s\n", s.Estimate.ModelCallsMax, s.Estimate.InputTokensMax, s.Estimate.OutputTokensMax, cost)
}

func printAgentContextSuggestion(s api.AgentContextSuggestion) int {
	if jsonOutput {
		return jsonOut(writeJSON(s))
	}
	switch {
	case s.State == api.AgentContextSuggestionFailed:
		return printErr("No fixes", fmt.Errorf("the request failed: %s", s.ErrorCode))
	case s.State == api.AgentContextSuggestionRunning:
		_, _ = fmt.Fprintf(osStdout, "Looking for fixes; see them with: gregale agent package suggest %s --show %s\n", s.Package, s.ID)
		return 0
	case len(s.Fixes) == 0:
		_, _ = fmt.Fprintln(osStdout, "The model found no change to the package that would have helped.")
		return 0
	}
	for i, f := range s.Fixes {
		p := f.Proposal
		_, _ = fmt.Fprintf(osStdout, "%d. %s\n", i+1, strings.ReplaceAll(p.Correction, "\n", "\n   "))
		if f.Reason != "" {
			_, _ = fmt.Fprintf(osStdout, "   why: %s\n", f.Reason)
		}
		_, _ = fmt.Fprintf(osStdout, "   from %d runs", len(f.Runs))
		if len(f.Topics) > 0 {
			_, _ = fmt.Fprintf(osStdout, " and questions about %s", strings.Join(f.Topics, ", "))
		}
		_, _ = fmt.Fprintf(osStdout, "\n   test: %s\n", agentContextFixTest(f))
		if tests := agentContextProposalTests(p); tests != "" {
			_, _ = fmt.Fprintf(osStdout, "   saved tests: %s\n", tests)
		}
		switch {
		case p.Status == api.AgentContextProposalReady && p.Version != nil:
			_, _ = fmt.Fprintf(osStdout, "   compare: gregale agent package diff %s --from %d --to %d\n", s.Package, p.BaseVersion, *p.Version)
			_, _ = fmt.Fprintf(osStdout, "   accept:  gregale agent package proposals promote %s %s\n", s.Package, p.ID)
		case p.ErrorCode != "":
			_, _ = fmt.Fprintf(osStdout, "   %s: %s\n", p.Status, p.ErrorCode)
		default:
			_, _ = fmt.Fprintf(osStdout, "   %s\n", p.Status)
		}
	}
	if len(s.Fixes) > 1 {
		_, _ = fmt.Fprintf(osStdout, "\nAfter you accept one, draft the others again on the new version: gregale agent package proposals redraft %s <id>\n", s.Package)
	}
	return 0
}

func agentContextFixTest(f api.AgentContextSuggestedFix) string {
	switch {
	case f.Test != nil && f.Test.ErrorCode != "":
		return "failed, " + f.Test.ErrorCode
	case f.Test != nil && f.Test.Pass != nil:
		verdict := "worse than live"
		if *f.Test.Pass {
			verdict = "not worse than live"
		}
		return fmt.Sprintf("%s on past calls (better %d, same %d, worse %d)", verdict, f.Test.Wins, f.Test.Ties, f.Test.Losses)
	case f.TestError == "agent_context_test_not_injected":
		return "not possible, the changed file is not sent with calls"
	case f.TestError == "agent_context_proposal_stale":
		return "not started, the live version changed first"
	case f.TestError == "agent_context_evaluations_limit":
		return fmt.Sprintf("not started, automatic tests use at most %d of the %d evaluations a day; run gregale agent package evaluate yourself",
			api.AgentContextEvaluationsPerDay-api.AgentContextSuggestEvaluationsKept, api.AgentContextEvaluationsPerDay)
	case f.TestError != "":
		return "not started, " + f.TestError
	case f.TestPending || f.Test != nil:
		return "running"
	}
	return "none"
}
