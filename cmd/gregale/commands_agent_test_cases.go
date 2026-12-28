package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/agenttests"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

const (
	agentTestUsage  = "usage: gregale agent test <name> [--case NAME] [--path DIR] [--app SLUG] [--json]"
	agentTestsUsage = "usage: gregale agent tests <deployment-id> [--json]"
)

type agentTestReport struct {
	Agent string            `json:"agent"`
	Cases []agentTestResult `json:"cases"`
	// ModelSpendMillicents is the model spend of every case's run.
	ModelSpendMillicents int64 `json:"model_spend_millicents"`
}

type agentTestResult struct {
	Name     string   `json:"name"`
	State    string   `json:"state"`
	Advisory bool     `json:"advisory,omitempty"`
	RunID    string   `json:"run_id,omitempty"`
	Failures []string `json:"failures,omitempty"`
}

// cmdAgentTest runs an agent's test cases on Gregale without deploying it
// (ADR-20261223120000 §5), with the tools and checks a release gives them.
func cmdAgentTest(args []string) int {
	fs := newFlagSet("agents test", flag.ContinueOnError)
	dir := fs.String("path", ".", "directory with gregale.yaml")
	app := fs.String("app", "", "app the agent belongs to")
	only := fs.String("case", "", "run only this case")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 || fs.Arg(0) == "" {
		PrintUsage(os.Stderr, agentTestUsage, "agents")
		return 1
	}
	o := agentDevOptions{name: fs.Arg(0), dir: *dir, app: *app, noFiles: true}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	req, err := agentDevRequest(ctx, o)
	if err != nil {
		return printErr("Could not read the agent", err)
	}
	cases, err := localAgentTests(ctx, *dir, o.name, *only)
	if err != nil {
		return printErr("Could not read the test cases", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	runner, err := newAgentDevRunner(client, *dir, o.name)
	if err != nil {
		return printErr("Could not read the agent's build folder", err)
	}
	defer runner.close()
	report := agentTestReport{Agent: o.name}
	blocked := false
	for _, c := range cases {
		result, spend := runAgentTestCase(ctx, runner, req, c)
		report.Cases = append(report.Cases, result)
		report.ModelSpendMillicents += spend
		if ctx.Err() != nil {
			PrintWarn(osStderr, "Stopped; the case's run was cancelled")
			return 130
		}
		blocked = blocked || result.State != api.AgentTestPassed && !c.Advisory
		if !jsonOutput {
			printAgentTestLine(api.DeploymentAgentTest{Agent: o.name, Name: c.Name, State: result.State, Advisory: c.Advisory,
				RunID: result.RunID, Detail: strings.Join(result.Failures, "; ")})
		}
	}
	if jsonOutput {
		if err := writeJSON(report); err != nil {
			return jsonOut(err)
		}
	} else {
		_, _ = fmt.Fprintf(osStdout, "model spend %s\n", financialMoney(report.ModelSpendMillicents))
	}
	if blocked {
		return 1
	}
	return 0
}

// localAgentTests reads the cases as a deploy would store them.
func localAgentTests(ctx context.Context, dir, name, only string) ([]api.AgentTest, error) {
	m, ok, err := gregalemanifest.Load(dir)
	if err != nil || !ok {
		return nil, errors.Join(errors.New("read the manifest"), err)
	}
	if err := m.ValidateForPlan(api.PlanScale); err != nil {
		return nil, err
	}
	if err := resolveLocalAgents(dir, m); err != nil {
		return nil, err
	}
	i := slices.IndexFunc(m.Agents, func(a gregalemanifest.AgentConfig) bool { return a.Name == name })
	if i < 0 {
		return nil, fmt.Errorf("gregale.yaml declares no agent named %q", name)
	}
	agent := m.Agents[i]
	if agent.Code != "" {
		if agent, _, err = localAgentCode(ctx, dir, agent, api.PlanScale); err != nil {
			return nil, err
		}
	}
	cases, err := agent.AgentTests()
	if err != nil {
		return nil, err
	}
	if only != "" {
		cases = slices.DeleteFunc(cases, func(c api.AgentTest) bool { return c.Name != only })
	}
	if len(cases) == 0 {
		return nil, fmt.Errorf("agent %q declares no such test case", name)
	}
	return cases, nil
}

func runAgentTestCase(ctx context.Context, runner *agentDevRunner, req api.CreateAgentDevRunRequest, c api.AgentTest) (agentTestResult, int64) {
	client := runner.client
	result := agentTestResult{Name: c.Name, Advisory: c.Advisory, State: api.AgentTestUnavailable}
	failed := func(err error) (agentTestResult, int64) {
		result.Failures = []string{err.Error()}
		return result, 0
	}
	req.Inputs, req.Checkout, req.GitHub, req.Test = c.Inputs, c.Checkout, c.GitHubTarget(), &api.AgentDevTest{AllowTools: c.AllowTools}
	run, err := runner.start(ctx, req)
	if err != nil {
		return failed(err)
	}
	result.RunID = run.ID
	if run, err = waitAgentRun(ctx, client, run.ID); err != nil {
		if ctx.Err() != nil {
			cancelAgentDevRun(ctx, client, result.RunID)
		}
		return failed(err)
	}
	var spend int64
	if run.Usage != nil {
		spend = run.Usage.ModelSpendMillicents
	}
	result.State = api.AgentTestFailed
	if run.State != agentRunSucceeded {
		message := "the run ended as " + run.State
		if run.Outcome != nil {
			message += " (" + run.Outcome.Code + ")"
		}
		result.Failures = []string{message}
		return result, spend
	}
	outputs, err := client.GetAgentRunOutputs(ctx, run.ID)
	if err != nil {
		return failed(err)
	}
	if result.Failures = agenttests.Evaluate(c.Expect, outputs.Result); len(result.Failures) == 0 {
		result.State = api.AgentTestPassed
	}
	return result, spend
}

func waitAgentRun(ctx context.Context, client *Client, id string) (api.AgentRun, error) {
	failures := 0
	for {
		run, err := client.GetAgentRun(ctx, id)
		switch {
		case err == nil && run.FinishedAt != nil:
			return run, nil
		case err == nil:
			failures = 0
		default:
			if failures++; failures > 5 {
				return run, err
			}
		}
		select {
		case <-ctx.Done():
			return run, ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
}

// cmdAgentTests shows the test cases of a deployment.
func cmdAgentTests(args []string) int {
	fs := newFlagSet("agents tests", flag.ContinueOnError)
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 {
		PrintUsage(os.Stderr, agentTestsUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	out, err := client.DeploymentAgentTests(context.Background(), fs.Arg(0))
	if err != nil {
		return printErr("Could not read the test cases", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(out))
	}
	if len(out.Tests) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No test cases ran for this deployment: it changes no agent that declares tests.")
		return 0
	}
	var spend int64
	for _, t := range out.Tests {
		printAgentTestLine(t)
		spend += t.ModelSpendMillicents
	}
	_, _ = fmt.Fprintf(osStdout, "model spend %s\n", financialMoney(spend))
	return 0
}

func printAgentTestLine(t api.DeploymentAgentTest) {
	line := fmt.Sprintf("%s\t%s/%s", t.State, t.Agent, t.Name)
	if t.Advisory {
		line += " (advisory)"
	}
	if t.RunID != "" {
		line += "\trun " + t.RunID
	}
	if t.Detail != "" {
		line += "\t" + terminalSafeLine(t.Detail, 300)
	}
	_, _ = fmt.Fprintln(osStdout, terminalSafe(line))
}
