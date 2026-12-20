package main

// `gregale agent context package evaluate|evaluations|canary` (ADR-20261218233807
// §7.1–7.2): replay a candidate version on real injected turns, and send a
// share of new runs to it with automatic rollback.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentContextEvaluateUsage    = "usage: gregale agent context package evaluate <name> (--version N | --proposal ID) --judge INTEGRATION_ID --judge-model MODEL [--sample-size N] [--max-loss-rate PCT] [--no-wait]"
	agentContextEvaluationsUsage = "usage: gregale agent context package evaluations <list|show> <name> [<id>]"
	agentContextCanaryUsage      = "usage: gregale agent context package canary <set|show|stop> <name> [--version N --percent PCT ...]"
)

func cmdAgentContextEvaluate(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("agent context evaluate", flag.ContinueOnError)
	version := fs.Int("version", 0, "the candidate version")
	proposal := fs.String("proposal", "", "a ready proposal whose draft version is the candidate")
	judge := fs.String("judge", "", "the AI integration ID of the judge")
	judgeModel := fs.String("judge-model", "", "the judge model")
	sample := fs.Int("sample-size", 0, fmt.Sprintf("turns to replay (default %d, at most %d)", api.AgentContextEvaluationSampleDefault, api.AgentContextEvaluationSampleMax))
	maxLoss := fs.Int("max-loss-rate", -1, fmt.Sprintf("losses and errors allowed, in percent (default %d)", api.OutboundAIEvaluationMaxLossRateDefault))
	noWait := fs.Bool("no-wait", false, "print the evaluation without waiting for it")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || (*version > 0) == (*proposal != "") || *judge == "" || *judgeModel == "" {
		PrintUsage(os.Stderr, agentContextEvaluateUsage, "agent-contexts")
		return 1
	}
	req := api.AgentContextEvaluationRequest{Version: *version, Proposal: *proposal, JudgeIntegration: *judge, JudgeModel: *judgeModel}
	if *sample > 0 {
		req.SampleSize = sample
	}
	if *maxLoss >= 0 {
		req.MaxLossRate = maxLoss
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	name := positional[0]
	e, err := client.EvaluateAgentContext(context.Background(), name, req)
	if err != nil {
		return printErr("Could not start the evaluation", err)
	}
	if !*noWait {
		deadline := time.Now().Add(time.Duration(api.AgentContextEvaluationInterruptedMin) * time.Minute)
		for e.State == api.AgentContextEvaluationPending || e.State == api.AgentContextEvaluationRunning {
			if time.Now().After(deadline) {
				return printErr("Evaluation still running", fmt.Errorf("check later with gregale agent context package evaluations show %s %s", name, e.ID))
			}
			time.Sleep(3 * time.Second)
			if e, err = client.GetAgentContextEvaluation(context.Background(), name, e.ID); err != nil {
				return printErr("Could not read the evaluation", err)
			}
		}
	}
	return printAgentContextEvaluation(e)
}

func printAgentContextEvaluation(e api.AgentContextEvaluation) int {
	if jsonOutput {
		return jsonOut(writeJSON(e))
	}
	_, _ = fmt.Fprintf(osStdout, "Evaluation %s  %s  %s@%d vs live %s@%d\n", e.ID, e.State, e.Package, e.CandidateVersion, e.Package, e.BaseVersion)
	switch e.State {
	case api.AgentContextEvaluationFailed:
		_, _ = fmt.Fprintf(osStdout, "  error: %s\n", e.ErrorCode)
		return 1
	case api.AgentContextEvaluationDone:
		verdict := "FAIL"
		if e.Pass != nil && *e.Pass {
			verdict = "PASS"
		}
		_, _ = fmt.Fprintf(osStdout, "  %s  wins %d  ties %d  losses %d  candidate errors %d  judge errors %d  skipped %d  (max loss %d%%)\n",
			verdict, e.Wins, e.Ties, e.Losses, e.CandidateErrors, e.JudgeErrors, e.Skipped, e.MaxLossRate)
		for _, it := range e.Items {
			_, _ = fmt.Fprintf(osStdout, "  %-16s %s turn %d  cost %d → %d millicents\n", it.Verdict, it.RunKey, it.Turn,
				it.BaseCostMillicents, it.CandidateCostMillicents)
		}
		if e.Pass != nil && *e.Pass {
			_, _ = fmt.Fprintf(osStdout, "  canary: gregale agent context package canary set %s --version %d --percent 10\n", e.Package, e.CandidateVersion)
		}
	}
	return 0
}

func cmdAgentContextEvaluations(args []string) int {
	if len(args) == 0 {
		PrintUsage(os.Stderr, agentContextEvaluationsUsage, "agent-contexts")
		return 1
	}
	action, rest := args[0], args[1:]
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	switch {
	case action == subList && len(rest) == 1:
		out, err := client.ListAgentContextEvaluations(context.Background(), rest[0])
		if err != nil {
			return printErr("Could not list evaluations", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(out))
		}
		if len(out.Evaluations) == 0 {
			printEmptyResult("evaluations", "", agentContextEvaluateUsage[len("usage: "):])
			return 0
		}
		for _, e := range out.Evaluations {
			verdict := "-"
			if e.Pass != nil {
				verdict = map[bool]string{true: "pass", false: "fail"}[*e.Pass]
			}
			_, _ = fmt.Fprintf(osStdout, "%s  %-8s %-5s v%d vs v%d  W%d T%d L%d E%d\n", e.ID, e.State, verdict, e.CandidateVersion,
				e.BaseVersion, e.Wins, e.Ties, e.Losses, e.CandidateErrors)
		}
		return 0
	case action == "show" && len(rest) == 2:
		e, err := client.GetAgentContextEvaluation(context.Background(), rest[0], rest[1])
		if err != nil {
			return printErr("Could not read the evaluation", err)
		}
		return printAgentContextEvaluation(e)
	}
	PrintUsage(os.Stderr, agentContextEvaluationsUsage, "agent-contexts")
	return 1
}

func cmdAgentContextCanary(args []string) int {
	if len(args) < 2 {
		PrintUsage(os.Stderr, agentContextCanaryUsage, "agent-contexts")
		return 1
	}
	action, name := args[0], args[1]
	if action != "set" && len(args) != 2 {
		PrintUsage(os.Stderr, agentContextCanaryUsage, "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx := context.Background()
	var c api.AgentContextCanary
	switch action {
	case "set":
		req, ok := parseCanaryFlags(args[2:])
		if !ok {
			return 1
		}
		c, err = client.PutAgentContextCanary(ctx, name, req)
	case "show":
		c, err = client.GetAgentContextCanary(ctx, name)
	case "stop":
		c, err = client.StopAgentContextCanary(ctx, name)
	default:
		printCommandValidation(os.Stderr, "unknown agent context canary subcommand %q\n", action)
		PrintUsage(os.Stderr, agentContextCanaryUsage, "agent-contexts")
		return 1
	}
	if err != nil {
		return printErr("Could not "+action+" the canary", err)
	}
	return printAgentContextCanary(c)
}

func parseCanaryFlags(args []string) (api.PutAgentContextCanaryRequest, bool) {
	fs := newFlagSet("agent context canary set", flag.ContinueOnError)
	version := fs.Int("version", 0, "the candidate version")
	percent := fs.Int("percent", 0, fmt.Sprintf("share of new runs, 1 to %d", api.AgentContextCanaryPercentMax))
	drop := fs.Int("max-success-rate-drop", -1, "success-rate drop that rolls back, in percentage points")
	tokens := fs.Int("max-tokens-increase", -1, "tokens-per-run increase that rolls back, in percent")
	cost := fs.Int("max-cost-increase", -1, "cost-per-run increase that rolls back, in percent")
	minRuns := fs.Int("min-runs", 0, "runs per arm before tokens and cost are judged")
	minOutcomes := fs.Int("min-runs-with-outcome", 0, "runs with an outcome per arm before success rate is judged")
	if err := fs.Parse(args); err != nil {
		return api.PutAgentContextCanaryRequest{}, false
	}
	if rejectUnexpectedFlagArgs(fs) || fs.NArg() != 0 || *version < 1 || *percent < 1 {
		PrintUsage(os.Stderr, agentContextCanaryUsage, "agent-contexts")
		return api.PutAgentContextCanaryRequest{}, false
	}
	req := api.PutAgentContextCanaryRequest{Version: *version, Percent: *percent}
	for _, opt := range []struct {
		v   *int
		set bool
		dst **int
	}{{drop, *drop >= 0, &req.MaxSuccessRateDrop}, {tokens, *tokens >= 0, &req.MaxTokensIncreasePercent},
		{cost, *cost >= 0, &req.MaxCostIncreasePercent}, {minRuns, *minRuns > 0, &req.MinRuns},
		{minOutcomes, *minOutcomes > 0, &req.MinRunsWithOutcome}} {
		if opt.set {
			*opt.dst = opt.v
		}
	}
	return req, true
}

func printAgentContextCanary(c api.AgentContextCanary) int {
	if jsonOutput {
		return jsonOut(writeJSON(c))
	}
	_, _ = fmt.Fprintf(osStdout, "Canary %s@%d  %s  %d%% of new runs  (live v%d)\n", c.Package, c.Version, c.State, c.Percent, c.BaseVersion)
	if c.Reason != "" {
		_, _ = fmt.Fprintf(osStdout, "  rolled back: %s\n", c.Reason)
	}
	for _, arm := range []struct {
		label string
		a     *api.AgentContextCanaryArm
	}{{"live", c.Live}, {"candidate", c.Candidate}} {
		if arm.a == nil {
			continue
		}
		rate, tokens, cost := "-", "-", "-"
		if arm.a.SuccessRate != nil {
			rate = fmt.Sprintf("%.1f%%", *arm.a.SuccessRate*100)
		}
		if arm.a.TokensPerRun != nil {
			tokens, cost = fmt.Sprint(*arm.a.TokensPerRun), fmt.Sprint(*arm.a.CostPerRunMillicents)
		}
		_, _ = fmt.Fprintf(osStdout, "  %-9s v%-4d runs %-6d outcomes %-6d success %-7s tokens/run %-8s cost/run %s millicents\n",
			arm.label, arm.a.Version, arm.a.Runs, arm.a.RunsWithOutcome, rate, tokens, cost)
	}
	if c.OutcomesMissing && c.State == api.AgentContextCanaryActive {
		_, _ = fmt.Fprintf(osStdout, "  success rate not judged yet: each arm needs %d runs with an outcome\n", c.MinRunsWithOutcome)
	}
	return 0
}
