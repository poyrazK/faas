// adr: 20261224162000
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

const (
	agentRunStartUsage = "usage: gregale agent run start <agent> [--prompt TEXT] [--input JSON|@FILE] [--checkout OWNER/REPO@COMMIT] [--github OWNER/REPO#NUMBER] [--fanout N] [--variants PRESET,...] [--test COMMAND] [--pick cheapest|first|judge] [--judge-instructions TEXT] [--fanout-budget USD] [--no-wait] [--json]"
	agentRunGetUsage   = "usage: gregale agent run get <run-id> [--json]"
)

type agentRunStartOptions struct {
	agent, prompt, input, checkout, github     string
	variants, test, pick, instructions, budget string
	count                                      int
	noWait                                     bool
}

// cmdAgentRunStart starts a run of a deployed agent and follows it.
func cmdAgentRunStart(args []string) int {
	o, ok := parseAgentRunStart(args)
	if !ok {
		PrintUsage(os.Stderr, agentRunStartUsage, "agents")
		return 1
	}
	req, err := o.request()
	if err != nil {
		return printErr("Could not read the run's options", err)
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if req.Fanout != nil && req.Fanout.Count != 1 {
		agent, err := client.GetAgent(ctx, o.agent)
		if err != nil {
			return printErr("Could not read the agent's fan-out", err)
		}
		if agent.Version != nil {
			fillAgentFanout(req.Fanout, agent.Version.Fanout)
		}
	}
	run, err := client.CreateAgentRun(ctx, o.agent, req)
	if err != nil {
		return printErr("Could not start the run", err)
	}
	if o.noWait {
		if jsonOutput {
			return jsonOut(writeJSON(run))
		}
		PrintOK(osStdout, "Run %s started; see it with gregale agent run get %s", terminalSafe(run.ID), terminalSafe(run.ID))
		return 0
	}
	if !jsonOutput {
		PrintOK(osStdout, "Run %s started; Ctrl-C cancels it", terminalSafe(run.ID))
	}
	if err := followAgentRun(ctx, client, run.ID); err != nil {
		if ctx.Err() != nil {
			return cancelAgentDevRun(ctx, client, run.ID)
		}
		return printErr("Lost the run's timeline; the run goes on: "+run.ID, err)
	}
	return printAgentDevResult(client, run.ID)
}

func parseAgentRunStart(args []string) (agentRunStartOptions, bool) {
	var o agentRunStartOptions
	fs := newFlagSet("agents runs start", flag.ContinueOnError)
	fs.StringVar(&o.prompt, "prompt", "", "what to do, added to the agent's prompt")
	fs.StringVar(&o.input, "input", "", "JSON inputs, or @FILE")
	fs.StringVar(&o.checkout, "checkout", "", "GitHub commit the run works on, as OWNER/REPO@COMMIT")
	fs.StringVar(&o.github, "github", "", "issue or pull request for github_comment deliveries, as OWNER/REPO#NUMBER")
	fs.IntVar(&o.count, "fanout", 0, "try the task N times and keep the best result; 1 turns off the agent's own fan-out")
	fs.StringVar(&o.variants, "variants", "", "comma-separated harness presets the tries take turns on")
	fs.StringVar(&o.test, "test", "", "shell command that must pass on a try's files")
	fs.StringVar(&o.pick, "pick", "", "how to pick among tries that passed: cheapest, first or judge")
	fs.StringVar(&o.instructions, "judge-instructions", "", "what the judge should look for (with --pick judge)")
	fs.StringVar(&o.budget, "fanout-budget", "", "model spend cap in US dollars for all tries together")
	fs.BoolVar(&o.noWait, "no-wait", false, "return once the run is queued")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 || fs.Arg(0) == "" || o.count < 0 {
		return o, false
	}
	o.agent = fs.Arg(0)
	return o, true
}

func (o agentRunStartOptions) request() (api.CreateAgentRunRequest, error) {
	var req api.CreateAgentRunRequest
	var err error
	if o.prompt != "" {
		req.Prompt = &o.prompt
	}
	if req.Inputs, err = agentDevInputs(o.input); err != nil {
		return req, err
	}
	if req.Checkout, err = agentCheckoutFlag(o.checkout); err != nil {
		return req, err
	}
	if req.GitHub, err = agentGitHubFlag(o.github); err != nil {
		return req, err
	}
	req.Fanout, err = o.fanout()
	return req, err
}

// fanout is nil when no fan-out flag is set, which leaves the agent's own.
func (o agentRunStartOptions) fanout() (*api.AgentFanout, error) {
	if o.count == 0 && o.variants == "" {
		if o.test != "" || o.pick != "" || o.instructions != "" || o.budget != "" {
			return nil, errors.New("--test, --pick, --judge-instructions and --fanout-budget need --fanout or --variants")
		}
		return nil, nil
	}
	f := &api.AgentFanout{Count: o.count, Test: o.test, Pick: o.pick}
	if o.variants != "" {
		for _, name := range strings.Split(o.variants, ",") {
			f.Variants = append(f.Variants, strings.TrimSpace(name))
		}
	}
	if o.instructions != "" {
		f.Judge = &api.AgentFanoutJudge{Instructions: o.instructions}
	}
	var err error
	f.AIBudgetMillicents, err = gregalemanifest.AgentUSDMillicents("--fanout-budget", o.budget)
	return f, err
}

// fillAgentFanout completes the flags' fan-out from the agent's own, which a
// run's fan-out otherwise replaces as a whole: --fanout 3 must not drop the
// agent's checks, test and budget.
func fillAgentFanout(f, own *api.AgentFanout) {
	if own == nil {
		return
	}
	if len(f.Variants) == 0 {
		f.Variants = own.Variants[:min(f.Count, len(own.Variants))]
	}
	f.Checks = own.Checks
	f.Test = cmp.Or(f.Test, own.Test)
	f.Pick = cmp.Or(f.Pick, own.Pick)
	f.AIBudgetMillicents = cmp.Or(f.AIBudgetMillicents, own.AIBudgetMillicents)
	if own.Judge == nil || f.Pick != api.AgentFanoutPickJudge {
		return
	}
	judge := *own.Judge
	if f.Judge != nil {
		judge.Instructions = f.Judge.Instructions
	}
	f.Judge = &judge
}

// cmdAgentRunGet shows a run, and the candidates of one that fans out.
func cmdAgentRunGet(args []string) int {
	fs := newFlagSet("agents runs get", flag.ContinueOnError)
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || fs.Arg(0) == "" {
		PrintUsage(os.Stderr, agentRunGetUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	run, err := client.GetAgentRun(context.Background(), fs.Arg(0))
	if err != nil {
		return printErr("Could not read the run", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(run))
	}
	_, _ = fmt.Fprintf(osStdout, "Run %s of %s v%d: %s\n", terminalSafe(run.ID), terminalSafe(run.Agent), run.AgentVersion, terminalSafe(run.State))
	if run.Outcome != nil {
		_, _ = fmt.Fprintf(osStdout, "%s %s\n", terminalSafe(run.Outcome.Code), terminalSafe(run.Outcome.Message))
	}
	if m := run.FanoutMember; m != nil {
		_, _ = fmt.Fprintf(osStdout, "%s of run %s\n", terminalSafe(m.Role), terminalSafe(m.RunID))
	}
	if u := run.Usage; u != nil {
		_, _ = fmt.Fprintf(osStdout, "model spend %s, %d model call(s), %d tool call(s)\n", financialMoney(u.ModelSpendMillicents), u.ModelCalls, u.ToolCalls)
	}
	printAgentRunFanout(osStdout, run.Fanout)
	return 0
}

// printAgentRunFanout lists the candidates; reasons are text agents wrote.
func printAgentRunFanout(w io.Writer, f *api.AgentRunFanout) {
	if f == nil {
		return
	}
	for i, c := range f.Candidates {
		mark, preset := " ", ""
		if c.RunID == f.WinnerRunID {
			mark = "*"
		}
		if c.Preset != "" {
			preset = " " + terminalSafe(c.Preset)
		}
		_, _ = fmt.Fprintf(w, "%s %d%s %s: %s", mark, i+1, preset, terminalSafe(c.RunID), terminalSafe(c.State))
		if c.Verdict != "" {
			_, _ = fmt.Fprintf(w, ", %s", terminalSafe(c.Verdict))
		}
		_, _ = fmt.Fprintf(w, ", %s", financialMoney(c.ModelSpendMillicents))
		if c.Reason != "" {
			_, _ = fmt.Fprintf(w, " (%s)", terminalSafe(c.Reason))
		}
		_, _ = fmt.Fprintln(w)
	}
	if f.WinnerRunID != "" {
		_, _ = fmt.Fprintf(w, "* won by %s", terminalSafe(f.PickedBy))
		if f.Reason != "" {
			_, _ = fmt.Fprintf(w, ": %s", terminalSafe(f.Reason))
		}
		_, _ = fmt.Fprintln(w)
	}
}
