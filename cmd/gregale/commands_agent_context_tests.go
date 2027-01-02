// adr: 20261218233807
package main

// `gregale agent package tests` (ADR-20261218233807 amendment 18): the tasks
// saved for a package, written from runs that failed, and run on every later
// change.

import (
	"context"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentContextTestsUsage    = "usage: gregale agent package tests <set|show|failures|add|drop|run|rm> <name> [args]"
	agentContextTestsSetUsage = "usage: gregale agent package tests set <name> [--agent AGENT | --file suite.yaml] [--trials N] [--auto[=false]] [--max-cost USD]"
	agentContextTestsAddUsage = "usage: gregale agent package tests add <name> --task TASK --prompt TEXT [--check COMMAND] [--run KEY]"
	agentContextTestsRunUsage = "usage: gregale agent package tests run <name> (--version N | --proposal ID) [--no-wait]"
)

func cmdAgentContextTests(args []string) int {
	if len(args) < 2 {
		PrintUsage(os.Stderr, agentContextTestsUsage, "agent-contexts")
		return 1
	}
	action, rest := args[0], args[1:]
	switch action {
	case "set":
		return cmdAgentContextTestsSet(rest)
	case "add":
		return cmdAgentContextTestsAdd(rest)
	case "run":
		return cmdAgentContextTestsRun(rest)
	}
	want := 1
	if action == "drop" {
		want = 2
	}
	if len(rest) != want {
		PrintUsage(os.Stderr, agentContextTestsUsage, "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, name := context.Background(), rest[0]
	switch action {
	case "show":
		out, err := client.GetAgentContextTests(ctx, name)
		if err != nil {
			return printErr("Could not read the tests", err)
		}
		return printAgentContextTests(out)
	case "failures":
		out, err := client.ListAgentContextFailedRuns(ctx, name)
		if err != nil {
			return printErr("Could not list the failed runs", err)
		}
		return printAgentContextFailedRuns(name, out)
	case "drop":
		out, err := client.RemoveAgentContextTestTask(ctx, name, rest[1])
		if err != nil {
			return printErr("Could not remove the task", err)
		}
		return printAgentContextTests(out)
	case subRm:
		if err := client.DeleteAgentContextTests(ctx, name); err != nil {
			return printErr("Could not remove the tests", err)
		}
		if jsonOutput {
			return jsonOut(writeJSON(map[string]any{"package": name, "deleted": true}))
		}
		PrintOK(osStdout, "The tests of %s are removed", name)
		return 0
	}
	printCommandValidation(os.Stderr, "unknown agent context tests subcommand %q\n", action)
	PrintUsage(os.Stderr, agentContextTestsUsage, "agent-contexts")
	return 1
}

// cmdAgentContextTestsSet changes what its flags name and keeps the rest of
// the saved tests.
func cmdAgentContextTestsSet(args []string) int {
	flags, positional := splitArgsForFlags(args, "auto")
	fs := newFlagSet("agent package tests set", flag.ContinueOnError)
	agent := fs.String("agent", "", "a hosted agent whose own test cases are the tests")
	file := fs.String("file", "", "a suite file: checkpoint, run and tasks, or agent")
	fs.StringVar(file, "f", "", "a suite file")
	trials := fs.Int("trials", 0, "how often each test runs per version (default 3)")
	auto := fs.Bool("auto", false, "run the tests on every suggested fix, proposal and pull request")
	maxCost := fs.String("max-cost", "", "model cost in USD one automatic run may use (default 2)")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || len(set) == 0 || *agent != "" && *file != "" {
		PrintUsage(os.Stderr, agentContextTestsSetUsage, "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	name := positional[0]
	now, err := client.GetAgentContextTests(context.Background(), name)
	if err != nil {
		return printErr("Could not read the tests", err)
	}
	req := api.PutAgentContextTestsRequest{Automatic: now.Automatic, MaxCostMillicents: now.MaxCostMillicents}
	switch {
	case *file != "":
		if req.Suite, err = readAgentContextSuiteFile(*file); err != nil {
			return printErr("Could not read the suite file", err)
		}
	case *agent != "":
		req.Suite.Agent = *agent
	case now.Suite != nil:
		req.Suite = *now.Suite
	default:
		return printErr("No tests to change", fmt.Errorf("say what to run: --agent for a hosted agent's test cases, or --file for tasks of your own agent"))
	}
	if set["trials"] {
		req.Suite.Trials = trials
	}
	if set["auto"] {
		req.Automatic = *auto
	}
	if *maxCost != "" {
		if req.MaxCostMillicents, err = parseUSDMillicents(*maxCost); err != nil {
			return printErr("Invalid --max-cost", err)
		}
		if req.MaxCostMillicents < api.AgentContextCheckMaxCostMinMillicents {
			return printErr("Invalid --max-cost", fmt.Errorf("the least is $0.01"))
		}
	}
	if p := req.Problem(); p != "" {
		return printErr("Invalid tests", fmt.Errorf("%s", p))
	}
	out, err := client.PutAgentContextTests(context.Background(), name, req)
	if err != nil {
		return printErr("Could not save the tests", err)
	}
	return printAgentContextTests(out)
}

func cmdAgentContextTestsAdd(args []string) int {
	flags, positional := splitArgsForFlags(args)
	fs := newFlagSet("agent package tests add", flag.ContinueOnError)
	task := api.AgentContextSuiteTask{}
	fs.StringVar(&task.Name, "task", "", "the task's name")
	fs.StringVar(&task.Prompt, "prompt", "", "what the agent is asked to do")
	fs.StringVar(&task.FromRun, "run", "", "the failed run the task comes from")
	check := fs.String("check", "", "a shell command that succeeds when the task was done right")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || task.Name == "" || strings.TrimSpace(task.Prompt) == "" {
		PrintUsage(os.Stderr, agentContextTestsAddUsage, "agent-contexts")
		return 1
	}
	if *check != "" {
		task.Check = []string{"sh", "-c", *check}
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.AddAgentContextTestTask(context.Background(), positional[0], task)
	if err != nil {
		return printErr("Could not add the task", err)
	}
	return printAgentContextTests(out)
}

func cmdAgentContextTestsRun(args []string) int {
	flags, positional := splitArgsForFlags(args, "no-wait")
	fs := newFlagSet("agent package tests run", flag.ContinueOnError)
	version := fs.Int("version", 0, "the candidate version")
	proposal := fs.String("proposal", "", "a ready proposal whose draft version is the candidate")
	noWait := fs.Bool("no-wait", false, "print the suite without waiting for it")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) != 1 || (*version > 0) == (*proposal != "") {
		PrintUsage(os.Stderr, agentContextTestsRunUsage, "agent-contexts")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	name := positional[0]
	tests, err := client.GetAgentContextTests(context.Background(), name)
	if err != nil {
		return printErr("Could not read the tests", err)
	}
	if tests.Suite == nil {
		return printErr("No tests", fmt.Errorf("%s has none; save them with %s", name, agentContextTestsSetUsage[len("usage: "):]))
	}
	req := *tests.Suite
	req.Version, req.Proposal = *version, *proposal
	return runAgentContextSuite(client, name, req, *noWait)
}

func printAgentContextTests(out api.AgentContextTests) int {
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if out.Suite == nil {
		_, _ = fmt.Fprintf(osStdout, "%s has no saved tests; save them with %s\n", out.Package, agentContextTestsSetUsage[len("usage: "):])
		return 0
	}
	suite := out.Suite.Normalized()
	what := fmt.Sprintf("%d tasks", len(suite.Tasks))
	switch {
	case suite.Agent != "" && len(suite.Tasks) == 0:
		what = "the test cases of agent " + suite.Agent
	case suite.Agent != "":
		what += " with agent " + suite.Agent
	default:
		what += " from checkpoint " + suite.Checkpoint
	}
	_, _ = fmt.Fprintf(osStdout, "Tests of %s: %s, %d times with each version\n", out.Package, what, *suite.Trials)
	if out.Automatic {
		_, _ = fmt.Fprintf(osStdout, "They run on every suggested fix, proposal and pull request, for up to %s of model cost each\n", formatMillicentsUSD(out.MaxCostMillicents))
	} else {
		_, _ = fmt.Fprintf(osStdout, "They run when you ask; to run them on every change: gregale agent package tests set %s --auto\n", out.Package)
	}
	for _, t := range suite.Tasks {
		line := fmt.Sprintf("  %-20s %s", t.Name, firstLineOf(t.Prompt))
		if t.FromRun != "" {
			line += "  (from " + t.FromRun + ")"
		}
		_, _ = fmt.Fprintln(osStdout, line)
	}
	return 0
}

func printAgentContextFailedRuns(name string, out api.AgentContextFailedRunList) int {
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if len(out.Failures) == 0 {
		_, _ = fmt.Fprintf(osStdout, "No failed run used %s\n", name)
		return 0
	}
	for _, f := range out.Failures {
		reason := firstLineOf(f.Reason)
		if reason == "" {
			reason = "no note says why"
		}
		_, _ = fmt.Fprintf(osStdout, "%s  v%d  %s  %s\n", f.Run, f.Version, f.At.Format("2006-01-02 15:04"), reason)
		switch {
		case f.TestedBy != "":
			_, _ = fmt.Fprintf(osStdout, "  tested by %s\n", f.TestedBy)
		case f.Agent != "":
			_, _ = fmt.Fprintf(osStdout, "  gregale agent capture %s --run %s --case NAME --expect POINTER=VALUE\n", f.Agent, strings.TrimPrefix(f.Run, "agent-run:"))
		default:
			_, _ = fmt.Fprintf(osStdout, "  gregale agent package tests add %s --run %s --task NAME --prompt '...' --check '...'\n", name, f.Run)
		}
	}
	return 0
}

// agentContextProposalTests says in one line how a proposal's tests went;
// empty when there is nothing to say.
func agentContextProposalTests(p api.AgentContextProposal) string {
	s := p.Tests
	switch {
	case s == nil && p.TestsPending:
		return "waiting to start"
	case s == nil && p.TestsError == "agent_context_suites_limit":
		return fmt.Sprintf("not run, automatic tests start at most %d times a day", api.AgentContextAutomaticSuitesPerDay)
	case s == nil && p.TestsError == "agent_context_suite_no_cases":
		return "not run, the agent has no required test case"
	case s == nil && p.TestsError != "":
		return "not run, " + p.TestsError
	case s == nil:
		return ""
	case p.TestsPending:
		return "running, see gregale agent package suite show " + p.Package + " " + s.ID
	case s.ErrorCode == "agent_context_suite_spending_limit":
		return "stopped at the cost limit, no verdict"
	case s.Pass == nil || s.Live == nil || s.Candidate == nil:
		return s.State + ", no verdict"
	}
	verdict := "FAIL"
	if *s.Pass {
		verdict = "pass"
	}
	return fmt.Sprintf("%s, %d%% passed and %d%% on the live version", verdict, s.Candidate.SuccessRate, s.Live.SuccessRate)
}
