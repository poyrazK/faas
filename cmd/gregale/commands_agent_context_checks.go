package main

// `gregale agent package git checks` (ADR-20261218233807 amendment 11): a
// suite that runs on every pull request that changes the package.

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentContextChecksUsage    = "usage: gregale agent package checks <set|show|off> <name> [args]"
	agentContextChecksSetUsage = "usage: gregale agent package checks set <name> --file suite.yaml [--max-cost USD]"
)

func cmdAgentContextGitChecks(args []string) int {
	if len(args) >= 1 && args[0] == "set" {
		return cmdAgentContextGitChecksSet(args[1:])
	}
	show := len(args) >= 2 && len(args) <= 3 && args[0] == "show"
	if !show && (len(args) != 2 || args[0] != "off") {
		PrintUsage(os.Stderr, agentContextChecksUsage, "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	name := args[1]
	switch {
	case !show:
		if err := client.DeleteAgentContextChecks(context.Background(), name); err != nil {
			return printErr("Could not turn the checks off", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(map[string]any{"package": name, "enabled": false}))
		}
		PrintOK(osStdout, "Pull requests no longer get a check for %s", name)
		return 0
	case len(args) == 3:
		c, err := client.GetAgentContextCheck(context.Background(), name, args[2])
		if err != nil {
			return printErr("Could not read the check", err)
		}
		return printAgentContextCheck(c)
	}
	out, err := client.GetAgentContextChecks(context.Background(), name)
	if err != nil {
		return printErr("Could not read the checks", err)
	}
	return printAgentContextChecks(out)
}

func cmdAgentContextGitChecksSet(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("agent package git checks set", flag.ContinueOnError)
	file := fs.String("file", "", "the suite file: checkpoint and run, or agent, and tasks")
	fs.StringVar(file, "f", "", "the suite file")
	maxCost := fs.String("max-cost", "", "model cost in USD that all checks of one pull request may use (default 2)")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || *file == "" {
		PrintUsage(os.Stderr, agentContextChecksSetUsage, "agent-contexts")
		return 1
	}
	suite, err := readAgentContextSuiteFile(*file)
	if err != nil {
		return printErr("Could not read the suite file", err)
	}
	req := api.PutAgentContextChecksRequest{Suite: suite}
	if *maxCost != "" {
		if req.MaxCostMillicents, err = parseUSDMillicents(*maxCost); err != nil {
			return printErr("Invalid --max-cost", err)
		}
		if req.MaxCostMillicents < api.AgentContextCheckMaxCostMinMillicents {
			return printErr("Invalid --max-cost", fmt.Errorf("the least is $0.01"))
		}
	}
	if p := req.Problem(); p != "" {
		return printErr("Invalid checks", fmt.Errorf("%s", p))
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.PutAgentContextChecks(context.Background(), positional[0], req)
	if err != nil {
		return printErr("Could not set the checks", err)
	}
	return printAgentContextChecks(out)
}

func printAgentContextChecks(out api.AgentContextChecks) int {
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if !out.Enabled || out.Suite == nil {
		_, _ = fmt.Fprintf(osStdout, "Pull requests get no check for %s; turn them on with %s\n", out.Package, agentContextChecksSetUsage[len("usage: "):])
	} else {
		suite := out.Suite.Normalized()
		what := fmt.Sprintf("%d tasks", len(suite.Tasks))
		if len(suite.Tasks) == 0 {
			what = "the test cases of agent " + suite.Agent
		}
		_, _ = fmt.Fprintf(osStdout, "Pull requests that change %s get a check: %s x %d trials, before and after\n", out.Package, what, *suite.Trials)
		if out.FromTests {
			_, _ = fmt.Fprintf(osStdout, "These are the package's saved tests, which run by themselves: gregale agent package tests show %s\n", out.Package)
		}
		_, _ = fmt.Fprintf(osStdout, "The success rate may drop %d points; one pull request may use $%d.%02d of model cost\n",
			*suite.MaxSuccessRateDrop, out.MaxCostMillicents/100_000, out.MaxCostMillicents%100_000/1000)
	}
	for _, c := range out.Checks {
		_, _ = fmt.Fprintf(osStdout, "%s  %-9s  #%d@%.7s  %s\n", c.ID, checkOutcome(c), c.PullRequest, c.Commit, c.Title)
	}
	return 0
}

func checkOutcome(c api.AgentContextCheck) string {
	if c.Conclusion != "" {
		return c.Conclusion
	}
	return c.State
}

func printAgentContextCheck(c api.AgentContextCheck) int {
	if jsonOutput {
		return jsonOut(writeJSON(c))
	}
	_, _ = fmt.Fprintf(osStdout, "Check %s  %s  %s#%d@%.7s  %s\n", c.ID, checkOutcome(c), c.Repository, c.PullRequest, c.Commit, c.Title)
	if c.Result == nil {
		_, _ = fmt.Fprintf(osStdout, "\n%s\n", c.Summary)
		return 0
	}
	for _, row := range []struct {
		label string
		arm   *api.AgentContextSuiteArm
	}{{"before", c.Result.Live}, {"after", c.Result.Candidate}} {
		if a := row.arm; a != nil {
			_, _ = fmt.Fprintf(osStdout, "  %-7s %3d%%  passed %d  failed %d  errors %d  input tokens %d  cost %d millicents\n",
				row.label, a.SuccessRate, a.Passed, a.Failed, a.Errors, a.InputTokens, a.CostMillicents)
		}
	}
	for _, t := range c.Result.TrialList {
		label := "before"
		if t.Arm == api.AgentContextSuiteArmCandidate {
			label = "after"
		}
		line := fmt.Sprintf("  %3d  %-7s %-9s %s", t.N, label, t.State, t.Task)
		if t.Error != "" {
			line += "  " + t.Error
		}
		_, _ = fmt.Fprintln(osStdout, line)
	}
	return 0
}
