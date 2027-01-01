package main

// `gregale agent run steps` and `agent run rewind` (ADR-20261224211500): the
// model calls of a finished run it can be taken back to, and a new run from
// one of them. Hosted agents are the internal agents capability.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/agentrewind"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentRunStepsUsage  = "usage: gregale agent run steps <run-id> [--json]"
	agentRunRewindUsage = "usage: gregale agent run rewind <run-id> --step N --prompt TEXT [--wait] [--yes] [--json]"
	// agentRunRewindToolsShown caps the tool calls listed before a rewind.
	agentRunRewindToolsShown = 20
)

type agentRunStepsReport struct {
	Run       string             `json:"run"`
	Steps     []agentrewind.Step `json:"steps"`
	Stopped   string             `json:"stopped,omitempty"`
	ExpiresAt *time.Time         `json:"expires_at,omitempty"`
	// Suggested is the step to go back to, for a run that went wrong.
	Suggested *agentrewind.Suggestion `json:"suggested,omitempty"`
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
	history, err := agentrewind.Read(context.Background(), client, fs.Arg(0))
	if err != nil {
		return printErr("Could not read the run's steps", err)
	}
	report := agentRunStepsReport{Run: history.Run.ID, Steps: history.Steps(), Suggested: history.Suggest()}
	if c := history.Run.Checkpoints; c != nil {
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
			if s.Refused != "" {
				model = strings.TrimSpace(model + " (refused: " + s.Refused + ")")
			}
			_, _ = fmt.Fprintf(tw, "%d\t%s\t%s\t%s\n", s.Step, at, terminalSafe(terminalSafeLine(model, 40)), terminalSafe(terminalSafeLine(tools, 80)))
		}
		_ = tw.Flush()
	}
	if report.Stopped != "" {
		_, _ = fmt.Fprintf(osStdout, "The run took no further checkpoints: %s.\n", terminalSafe(report.Stopped))
	}
	step := "N"
	if g := report.Suggested; g != nil {
		step = fmt.Sprint(g.Step)
		_, _ = fmt.Fprintf(osStdout, "Suggested: step %d. %s\n", g.Step, terminalSafe(terminalSafeLine(g.Detail, 400)))
	}
	if report.ExpiresAt != nil {
		_, _ = fmt.Fprintf(osStdout, "Kept until %s. Go back with: gregale agent run rewind %s --step %s --prompt TEXT\n",
			report.ExpiresAt.UTC().Format(time.RFC3339), terminalSafe(report.Run), step)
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
	history, err := agentrewind.Read(ctx, client, fs.Arg(0))
	if err != nil {
		return printErr("Could not read the run", err)
	}
	if !*yes {
		if code := confirmAgentRunRewind(history, *step); code != 0 {
			return code
		}
	}
	run, err := client.CreateAgentRun(ctx, history.Run.Agent, api.CreateAgentRunRequest{Prompt: prompt, ContinueFrom: history.Run.ID, FromStep: step})
	if err != nil {
		return printErr("Could not go back to that step", rewindHint(err, history.Run.ID))
	}
	if !*wait {
		if jsonOutput {
			return jsonOut(writeJSON(run))
		}
		PrintOK(osStdout, "Run %s started from step %d of %s", terminalSafe(run.ID), *step, terminalSafe(history.Run.ID))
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
func confirmAgentRunRewind(history agentrewind.History, step int) int {
	calls, known := history.ToolsAfter(step)
	if known && len(calls) == 0 {
		return 0
	}
	if !jsonOutput {
		if len(calls) > 0 {
			PrintWarn(osStderr, "Going back to step %d does not undo %d tool call%s made after it:", step, len(calls), pluralOne(len(calls)))
			for _, e := range calls[:min(len(calls), agentRunRewindToolsShown)] {
				printAgentRunEvent(osStderr, history.Run.ID, e)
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
