// adr: 20261223120000
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/onebox-faas/faas/pkg/agenttests"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentReplayUsage = "usage: gregale agent replay <name> [--last N | --run RUN_ID ...] [--allow-tool TOOL ...] [--path DIR] [--app SLUG] [--json]"
	// agentReplayDefault and agentReplayMax bound how many paid runs one
	// command starts.
	agentReplayDefault = 3
	agentReplayMax     = 20
	// agentReplayShown caps the changes printed for one run.
	agentReplayShown = 10
)

type agentReplayReport struct {
	Agent   string        `json:"agent"`
	Replays []agentReplay `json:"replays"`
	// The model spend of the past runs and of their replays.
	BeforeMillicents int64 `json:"before_millicents"`
	AfterMillicents  int64 `json:"after_millicents"`
}

type agentReplay struct {
	Before  agentReplaySide     `json:"before"`
	After   agentReplaySide     `json:"after"`
	Changes []agenttests.Change `json:"changes"`
	// Worse is a run that had succeeded and whose replay did not.
	Worse bool   `json:"worse"`
	Error string `json:"error,omitempty"`
}

type agentReplaySide struct {
	RunID      string `json:"run_id,omitempty"`
	Version    int    `json:"version,omitempty"`
	State      string `json:"state,omitempty"`
	Outcome    string `json:"outcome,omitempty"`
	Seconds    int    `json:"seconds,omitempty"`
	Millicents int64  `json:"model_spend_millicents"`
}

// cmdAgentReplay runs past runs of an agent again with the version of the
// local gregale.yaml, and shows what changed (ADR-20261223120000 §10).
func cmdAgentReplay(args []string) int {
	fs := newFlagSet("agents replay", flag.ContinueOnError)
	dir := fs.String("path", ".", "directory with gregale.yaml")
	app := fs.String("app", "", "app the agent belongs to")
	last := fs.Int("last", agentReplayDefault, "how many of the latest finished runs to replay")
	var runs, tools repeatedFlag
	fs.Var(&runs, "run", "replay this run (repeatable)")
	fs.Var(&tools, "allow-tool", "let the replays use this acting tool (repeatable)")
	if err := parseInterspersed(fs, args); err != nil || fs.NArg() != 1 || fs.Arg(0) == "" || *last < 1 || *last > agentReplayMax || len(runs) > agentReplayMax {
		PrintUsage(os.Stderr, agentReplayUsage, "agents")
		return 1
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	req, err := agentDevRequest(ctx, agentDevOptions{name: fs.Arg(0), dir: *dir, app: *app, noFiles: true})
	if err != nil {
		return printErr("Could not read the agent", err)
	}
	req.Test = &api.AgentDevTest{AllowTools: tools}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	past, err := runsToReplay(ctx, client, fs.Arg(0), runs, *last)
	if err != nil {
		return printErr("Could not read the past runs", err)
	}
	runner, err := newAgentDevRunner(client, *dir, fs.Arg(0))
	if err != nil {
		return printErr("Could not read the agent's build folder", err)
	}
	defer runner.close()
	if !jsonOutput {
		PrintProgress(osStdout, "Replaying %d run(s) of %s; each one is a run you pay for, and Ctrl-C cancels them", len(past), terminalSafe(fs.Arg(0)))
	}
	replays, cancelled := replayAgentRuns(ctx, runner, req, past)
	if cancelled {
		PrintWarn(osStderr, "Stopped; the replays were cancelled")
		return 130
	}
	return printAgentReplays(fs.Arg(0), replays)
}

// runsToReplay reads the named runs, or the agent's latest finished ones. A
// run that continued another cannot be replayed, nor can one that a person
// cancelled say anything.
func runsToReplay(ctx context.Context, client *Client, agent string, ids []string, last int) ([]api.AgentRun, error) {
	var out []api.AgentRun
	for _, id := range ids {
		run, err := client.GetAgentRun(ctx, id)
		if err != nil {
			return nil, err
		}
		if run.Agent != agent {
			return nil, fmt.Errorf("run %s is of agent %q", id, run.Agent)
		}
		if run.FinishedAt == nil {
			return nil, fmt.Errorf("run %s has not finished", id)
		}
		out = append(out, run)
	}
	if len(ids) > 0 {
		return out, nil
	}
	for before := ""; ; {
		page, err := client.ListAgentRuns(ctx, agent, before)
		if err != nil {
			return nil, err
		}
		for _, listed := range page.Items {
			// A cancelled run may have ended before it did anything.
			if listed.FinishedAt == nil || listed.State == agentRunCancelled || listed.ContinuedFrom != "" {
				continue
			}
			// Only reading one run gives its usage.
			run, err := client.GetAgentRun(ctx, listed.ID)
			if err != nil {
				return nil, err
			}
			if out = append(out, run); len(out) == last {
				return out, nil
			}
		}
		if before = page.NextBefore; before == "" {
			break
		}
	}
	if len(out) == 0 {
		return nil, errors.New("the agent has no finished runs to replay")
	}
	return out, nil
}

// replayAgentRuns starts every replay, so that Gregale runs as many at once
// as the plan allows, and then waits for them.
func replayAgentRuns(ctx context.Context, runner *agentDevRunner, req api.CreateAgentDevRunRequest, past []api.AgentRun) ([]agentReplay, bool) {
	out := make([]agentReplay, len(past))
	for i, run := range past {
		out[i] = agentReplay{Before: replaySide(run), Changes: []agenttests.Change{}}
		req.ReplayOf = run.ID
		started, err := runner.start(ctx, req)
		if err != nil {
			out[i].Error = err.Error()
			continue
		}
		out[i].After.RunID = started.ID
	}
	for i := range out {
		if out[i].Error == "" && ctx.Err() == nil {
			waitAgentReplay(ctx, runner.client, &out[i])
		}
	}
	if ctx.Err() == nil {
		return out, false
	}
	for _, r := range out {
		if r.After.RunID != "" && r.After.State == "" {
			cancelAgentDevRun(ctx, runner.client, r.After.RunID)
		}
	}
	return out, true
}

func waitAgentReplay(ctx context.Context, client *Client, r *agentReplay) {
	run, err := waitAgentRun(ctx, client, r.After.RunID)
	if err != nil {
		r.Error = err.Error()
		return
	}
	r.After = replaySide(run)
	r.Worse = r.Before.State == agentRunSucceeded && r.After.State != agentRunSucceeded
	before, err := client.GetAgentRunOutputs(ctx, r.Before.RunID)
	if err != nil {
		r.Error = fmt.Sprintf("read the past run's result: %v", err)
		return
	}
	after, err := client.GetAgentRunOutputs(ctx, r.After.RunID)
	if err != nil {
		r.Error = fmt.Sprintf("read the replay's result: %v", err)
		return
	}
	if changes := agenttests.Compare(before.Result, after.Result); changes != nil {
		r.Changes = changes
	}
}

func replaySide(run api.AgentRun) agentReplaySide {
	side := agentReplaySide{RunID: run.ID, Version: run.AgentVersion, State: run.State}
	if run.Outcome != nil {
		side.Outcome = run.Outcome.Code
	}
	if run.StartedAt != nil && run.FinishedAt != nil {
		side.Seconds = int(run.FinishedAt.Sub(*run.StartedAt).Seconds())
	}
	if run.Usage != nil {
		side.Millicents = run.Usage.ModelSpendMillicents
	}
	return side
}

func printAgentReplays(agent string, replays []agentReplay) int {
	report := agentReplayReport{Agent: agent, Replays: replays}
	code, changed := 0, 0
	for _, r := range replays {
		report.BeforeMillicents += r.Before.Millicents
		report.AfterMillicents += r.After.Millicents
		if r.Worse || r.Error != "" {
			code = 1
		}
		if len(r.Changes) > 0 {
			changed++
		}
	}
	if jsonOutput {
		if err := writeJSON(report); err != nil {
			return jsonOut(err)
		}
		return code
	}
	for _, r := range replays {
		printAgentReplay(r)
	}
	_, _ = fmt.Fprintf(osStdout, "\n%d of %d results changed; model spend %s before, %s now\n", changed, len(replays),
		financialMoney(report.BeforeMillicents), financialMoney(report.AfterMillicents))
	return code
}

func printAgentReplay(r agentReplay) {
	_, _ = fmt.Fprintf(osStdout, "\nrun %s (version %d)\n", terminalSafe(r.Before.RunID), r.Before.Version)
	if r.After.RunID != "" {
		_, _ = fmt.Fprintf(osStdout, "  replay   %s\n", terminalSafe(r.After.RunID))
	}
	if r.After.State != "" {
		_, _ = fmt.Fprintf(osStdout, "  state    %s -> %s\n", replayState(r.Before), replayState(r.After))
		_, _ = fmt.Fprintf(osStdout, "  time     %ds -> %ds\n", r.Before.Seconds, r.After.Seconds)
		_, _ = fmt.Fprintf(osStdout, "  spend    %s -> %s\n", financialMoney(r.Before.Millicents), financialMoney(r.After.Millicents))
	}
	if r.Error != "" {
		_, _ = fmt.Fprintf(osStdout, "  error    %s\n", terminalSafe(terminalSafeLine(r.Error, 300)))
		return
	}
	if len(r.Changes) == 0 {
		_, _ = fmt.Fprintln(osStdout, "  result   same")
		return
	}
	for i, c := range r.Changes {
		if i == agentReplayShown {
			_, _ = fmt.Fprintf(osStdout, "  result   and %d more changes; --json lists them\n", len(r.Changes)-i)
			break
		}
		pointer := c.Pointer
		if pointer == "" {
			pointer = "(all)"
		}
		_, _ = fmt.Fprintf(osStdout, "  result   %s: %s -> %s\n", terminalSafe(terminalSafeLine(pointer, 80)), replayValue(c.Before), replayValue(c.After))
	}
}

func replayState(s agentReplaySide) string {
	if s.Outcome == "" || s.State == agentRunSucceeded {
		return terminalSafe(s.State)
	}
	return terminalSafe(s.State + " (" + s.Outcome + ")")
}

func replayValue(raw []byte) string {
	if raw == nil {
		return "(none)"
	}
	return terminalSafe(terminalSafeLine(string(raw), 100))
}
