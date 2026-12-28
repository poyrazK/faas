package main

// `gregale agent run steps` and `agent run rewind` (ADR-20261224211500): the
// model calls of a finished run it can be taken back to, and a new run from
// one of them. Hosted agents are the internal agents capability.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentRunStepsUsage  = "usage: gregale agent run steps <run-id> [--json]"
	agentRunRewindUsage = "usage: gregale agent run rewind <run-id> --step N --prompt TEXT [--wait] [--yes] [--json]"
	// agentRunRewindToolsShown caps the tool calls listed before a rewind.
	agentRunRewindToolsShown = 20
)

// agentRunStep is one step a run can be taken back to.
type agentRunStep struct {
	Step int `json:"step"`
	// At is when the step's model call ended, and Tools what the run called
	// after it and before its next model call.
	At    *time.Time `json:"at,omitempty"`
	Model string     `json:"model,omitempty"`
	Tools []string   `json:"tools"`
}

type agentRunStepsReport struct {
	Run       string         `json:"run"`
	Steps     []agentRunStep `json:"steps"`
	Stopped   string         `json:"stopped,omitempty"`
	ExpiresAt *time.Time     `json:"expires_at,omitempty"`
}

// agentRunHistory is a run with its whole timeline.
type agentRunHistory struct {
	run     api.AgentRun
	events  []api.AgentRunEvent
	dropped bool
}

func readAgentRunHistory(ctx context.Context, client *Client, id string) (agentRunHistory, error) {
	run, err := client.GetAgentRun(ctx, id)
	if err != nil {
		return agentRunHistory{}, err
	}
	out := agentRunHistory{run: run}
	for after := int64(0); ; {
		page, err := client.ListAgentRunEvents(ctx, id, after)
		if err != nil {
			return out, err
		}
		out.events, out.dropped = append(out.events, page.Items...), page.Dropped > 0
		if len(page.Items) == 0 || page.NextAfter <= after {
			out.events = lastAgentRunAttempt(out.events)
			return out, nil
		}
		after = page.NextAfter
	}
}

// lastAgentRunAttempt leaves out what a lost attempt did: the run started
// again, and its steps are those of its last attempt (ADR-20261224110000).
func lastAgentRunAttempt(events []api.AgentRunEvent) []api.AgentRunEvent {
	for i, e := range slices.Backward(events) {
		var d agentRunEventData
		if e.Type == api.AgentRunEventState && json.Unmarshal(e.Data, &d) == nil && d.Attempt > 1 {
			return events[i+1:]
		}
	}
	return events
}

// steps joins the run's checkpoints with what its timeline says of them.
func (h agentRunHistory) steps() []agentRunStep {
	if h.run.Checkpoints == nil {
		return []agentRunStep{}
	}
	out := make([]agentRunStep, 0, len(h.run.Checkpoints.Steps))
	for _, step := range h.run.Checkpoints.Steps {
		out = append(out, agentRunStep{Step: step, Tools: []string{}})
	}
	calls := h.modelCalls()
	for i := range out {
		for _, c := range calls {
			if c.step == out[i].Step {
				out[i].At, out[i].Model = &c.ended, c.model
			}
		}
	}
	for n, e := range h.events {
		var d agentRunEventData
		if e.Type != api.AgentRunEventToolFinished || json.Unmarshal(e.Data, &d) != nil {
			continue
		}
		// The tool belongs to the last step whose model call it came after.
		for i := range slices.Backward(out) {
			if slices.ContainsFunc(calls, func(c agentRunModelCall) bool { return c.step == out[i].Step && c.before(n, e) }) {
				out[i].Tools = append(out[i].Tools, d.Tool)
				break
			}
		}
	}
	return out
}

// agentRunModelCall is a numbered model call of the timeline, which notes it
// when it ends and says how long before that its checkpoint began. timed is
// false when it does not.
type agentRunModelCall struct {
	step, index  int
	model        string
	began, ended time.Time
	timed        bool
}

// before reports whether e, the timeline's nth event, came after the call's
// checkpoint began. A subagent's tools may finish while the call is open.
func (c agentRunModelCall) before(n int, e api.AgentRunEvent) bool {
	return n > c.index || !e.At.Before(c.began)
}

func (h agentRunHistory) modelCalls() []agentRunModelCall {
	var out []agentRunModelCall
	for i, e := range h.events {
		var d agentRunEventData
		if e.Type == api.AgentRunEventModelCall && json.Unmarshal(e.Data, &d) == nil && d.Step > 0 {
			out = append(out, agentRunModelCall{step: d.Step, index: i, model: d.Model, ended: e.At,
				began: e.At.Add(-time.Duration(d.StepMS) * time.Millisecond), timed: d.StepMS > 0})
		}
	}
	return out
}

// toolsAfter are the tool calls that finished after step's checkpoint began.
// known is false when some may be missing: the timeline does not have the
// step's call and time, or left events out.
func (h agentRunHistory) toolsAfter(step int) (calls []api.AgentRunEvent, known bool) {
	from := agentRunModelCall{index: -1, timed: true} // step 0 is the run's start
	if step > 0 {
		later := slices.DeleteFunc(h.modelCalls(), func(c agentRunModelCall) bool { return c.step < step })
		if len(later) == 0 {
			return nil, false
		}
		from = slices.MinFunc(later, func(a, b agentRunModelCall) int { return a.step - b.step })
	}
	for n, e := range h.events {
		if e.Type == api.AgentRunEventToolFinished && from.before(n, e) {
			calls = append(calls, e)
		}
	}
	return calls, !h.dropped && from.timed && (step == 0 || from.step == step)
}

func cmdAgentRunSteps(args []string) int {
	fs := newFlagSet("agents runs steps", flag.ContinueOnError)
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || fs.Arg(0) == "" {
		PrintUsage(os.Stderr, agentRunStepsUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	history, err := readAgentRunHistory(context.Background(), client, fs.Arg(0))
	if err != nil {
		return printErr("Could not read the run's steps", err)
	}
	report := agentRunStepsReport{Run: history.run.ID, Steps: history.steps()}
	if c := history.run.Checkpoints; c != nil {
		report.Stopped, report.ExpiresAt = c.Stopped, c.ExpiresAt
	}
	if jsonOutput {
		return jsonOut(writeJSON(report))
	}
	printAgentRunSteps(report)
	return 0
}

func printAgentRunSteps(report agentRunStepsReport) {
	if len(report.Steps) == 0 {
		_, _ = fmt.Fprintf(osStdout, "Run %s has no steps to go back to. Its agent version must set checkpoints, and steps are kept for %d days at most.\n",
			terminalSafe(report.Run), api.AgentRunWorkspaceRetentionDays)
	} else {
		tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "STEP\tAT\tMODEL\tTOOLS CALLED AFTER IT")
		for _, s := range report.Steps {
			at, model, tools := "-", "-", "-"
			if s.At != nil {
				at, model = s.At.UTC().Format(time.RFC3339), s.Model
			}
			if s.Step == 0 {
				model = "(the run's start)"
			}
			if len(s.Tools) > 0 {
				tools = strings.Join(s.Tools, ", ")
			}
			_, _ = fmt.Fprintf(tw, "%d\t%s\t%s\t%s\n", s.Step, at, terminalSafe(terminalSafeLine(model, 40)), terminalSafe(terminalSafeLine(tools, 80)))
		}
		_ = tw.Flush()
	}
	if report.Stopped != "" {
		_, _ = fmt.Fprintf(osStdout, "The run took no further checkpoints: %s.\n", terminalSafe(report.Stopped))
	}
	if report.ExpiresAt != nil {
		_, _ = fmt.Fprintf(osStdout, "Kept until %s. Go back with: gregale agent run rewind %s --step N --prompt TEXT\n",
			report.ExpiresAt.UTC().Format(time.RFC3339), terminalSafe(report.Run))
	}
}

func cmdAgentRunRewind(args []string) int {
	fs := newFlagSet("agents runs rewind", flag.ContinueOnError)
	step := fs.Int("step", -1, "step to go back to; see `gregale agent run steps`")
	prompt := fs.String("prompt", "", "what the agent should do from there")
	wait := fs.Bool("wait", false, "follow the new run and print its result")
	yes := fs.Bool("yes", false, "start without asking about tool calls that are not undone")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || fs.Arg(0) == "" || *step < 0 || strings.TrimSpace(*prompt) == "" {
		PrintUsage(os.Stderr, agentRunRewindUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	history, err := readAgentRunHistory(ctx, client, fs.Arg(0))
	if err != nil {
		return printErr("Could not read the run", err)
	}
	if !*yes {
		if code := confirmAgentRunRewind(history, *step); code != 0 {
			return code
		}
	}
	run, err := client.CreateAgentRun(ctx, history.run.Agent, api.CreateAgentRunRequest{Prompt: prompt, ContinueFrom: history.run.ID, FromStep: step})
	if err != nil {
		return printErr("Could not go back to that step", rewindHint(err, history.run.ID))
	}
	if !*wait {
		if jsonOutput {
			return jsonOut(writeJSON(run))
		}
		PrintOK(osStdout, "Run %s started from step %d of %s", terminalSafe(run.ID), *step, terminalSafe(history.run.ID))
		return 0
	}
	if err := followAgentRun(ctx, client, run.ID); err != nil {
		if ctx.Err() != nil {
			return cancelAgentDevRun(ctx, client, run.ID)
		}
		return printErr("Could not follow run "+run.ID, err)
	}
	return printAgentDevResult(client, run.ID)
}

// confirmAgentRunRewind shows the tool calls that going back to step does
// not undo, and asks. It returns 0 to go on: there are none, or the answer
// was yes.
func confirmAgentRunRewind(history agentRunHistory, step int) int {
	calls, known := history.toolsAfter(step)
	if known && len(calls) == 0 {
		return 0
	}
	if !jsonOutput {
		if len(calls) > 0 {
			PrintWarn(osStderr, "Going back to step %d does not undo %d tool call%s made after it:", step, len(calls), pluralOne(len(calls)))
			for _, e := range calls[:min(len(calls), agentRunRewindToolsShown)] {
				printAgentRunEvent(osStderr, history.run.ID, e)
			}
			if more := len(calls) - agentRunRewindToolsShown; more > 0 {
				_, _ = fmt.Fprintf(osStderr, "… and %d more\n", more)
			}
		}
		if !known {
			PrintWarn(osStderr, "The run's timeline is incomplete, so tool calls made after step %d may be missing here. They are not undone.", step)
		}
	}
	return confirmYesNo("Start a new run from there?", "--yes", "going back to a step")
}

// rewindHint points at the steps the run does have.
func rewindHint(err error, runID string) error {
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.Problem.Code != api.CodeAgentRunCheckpointUnavailable {
		return err
	}
	hinted := *apiErr
	hinted.Problem.Hint = "See the steps it has with `gregale agent run steps " + runID + "`."
	return &hinted
}
