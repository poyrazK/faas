package main

// `gregale agent run list|get|trace`: read hosted agent runs and their
// timelines (ADR-20261222121500).

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/onebox-faas/faas/pkg/agenttrace"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	agentRunListUsage  = "usage: gregale agent run list [--agent NAME] [--state STATE] [--tenant TENANT_ID] [--score-below N] [--score NAME] [--limit N] [--before RUN_ID] [--json]"
	agentRunGetUsage   = "usage: gregale agent run get <run-id> [--json]"
	agentRunTraceUsage = "usage: gregale agent run trace <run-id> [--follow] [--content] [--otlp] [--json]"
)

// agentRunTracePoll is how often --follow reads new events.
var agentRunTracePoll = 2 * time.Second

func cmdAgentRunList(args []string) int {
	fs := newFlagSet("agents runs list", flag.ContinueOnError)
	var q api.AgentRunQuery
	fs.StringVar(&q.Agent, "agent", "", "only this agent's runs")
	fs.StringVar(&q.State, "state", "", "only runs in this state")
	fs.StringVar(&q.Tenant, "tenant", "", "only runs for this platform tenant")
	fs.StringVar(&q.Before, "before", "", "continue a list after this run")
	fs.StringVar(&q.Score, "score", "", "the name of the score --score-below looks at")
	fs.Func("score-below", "only runs with a score under this", func(raw string) error {
		v, err := strconv.ParseFloat(raw, 64)
		if err != nil || !(v >= 0 && v <= 1) {
			return errors.New("give a number from 0 to 1")
		}
		q.ScoreBelow = &v
		return nil
	})
	fs.IntVar(&q.Limit, "limit", 0, "how many runs to list")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 0 || q.Score != "" && q.ScoreBelow == nil || q.Limit < 0 || q.Limit > api.AgentListPageMax {
		PrintUsage(os.Stderr, agentRunListUsage, "agents")
		return 1
	}
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	page, err := client.QueryAgentRuns(context.Background(), q)
	if err != nil {
		return printErr("Could not list agent runs", err)
	}
	if jsonOutput {
		return jsonOut(writeJSON(page))
	}
	if len(page.Items) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No agent runs.")
		return 0
	}
	tw := tabwriter.NewWriter(osStdout, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID\tAGENT\tVERSION\tSTATE\tOUTCOME\tTRIGGER\tQUEUED\tTOOK")
	for _, run := range page.Items {
		outcome := "-"
		if run.Outcome != nil && run.Outcome.Code != "" {
			outcome = run.Outcome.Code
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%s\t%s\t%s\t%s\n", terminalSafe(run.ID), terminalSafe(run.Agent), run.AgentVersion, terminalSafe(run.State),
			terminalSafe(outcome), terminalSafe(run.Trigger), run.QueuedAt.UTC().Format(time.RFC3339), agentRunTook(run))
	}
	_ = tw.Flush()
	if page.NextBefore != "" {
		_, _ = fmt.Fprintf(osStdout, "\nMore: add --before %s\n", terminalSafe(page.NextBefore))
	}
	return 0
}

// agentRunTook is a finished run's time from its start, without the queue.
func agentRunTook(run api.AgentRun) string {
	if run.StartedAt == nil || run.FinishedAt == nil {
		return "-"
	}
	return run.FinishedAt.Sub(*run.StartedAt).Round(100 * time.Millisecond).String()
}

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
	printAgentRun(osStdout, run)
	_, _ = fmt.Fprintf(osStdout, "\nSee its steps: gregale agent run trace %s\n", terminalSafe(run.ID))
	return 0
}

func printAgentRun(w io.Writer, run api.AgentRun) {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	row := func(name, value string) {
		_, _ = fmt.Fprintf(tw, "%s\t%s\n", name, terminalSafe(terminalSafeLine(value, 300)))
	}
	if run.Caller != nil {
		defer func() {
			_, _ = fmt.Fprintf(w, "Started by a request: gregale debug trace %s\n", terminalSafe(run.Caller.TraceID))
		}()
	}
	row("Run", run.ID)
	row("Agent", fmt.Sprintf("%s version %d", run.Agent, run.AgentVersion))
	state := run.State
	if s := run.Setup; s != nil && s.State == api.AgentRunSetupPreparing {
		state += ", preparing its setup"
	}
	row("State", state)
	if run.Outcome != nil {
		row("Outcome", strings.TrimSpace(run.Outcome.Code+" "+run.Outcome.Message))
	}
	row("Trigger", run.Trigger)
	row("Queued", run.QueuedAt.UTC().Format(time.RFC3339))
	row("Took", agentRunTook(run))
	if run.Attempt > 1 {
		row("Attempt", fmt.Sprint(run.Attempt))
	}
	if run.ContinuedFrom != "" {
		row("Continues", run.ContinuedFrom)
	}
	if m := run.FanoutMember; m != nil {
		row("Part of", fmt.Sprintf("run %s, as its %s", m.RunID, m.Role))
	}
	if u := run.Usage; u != nil {
		spend := financialMoney(u.ModelSpendMillicents)
		if u.ModelBudgetMillicents > 0 {
			spend += " of " + financialMoney(u.ModelBudgetMillicents)
		}
		row("Model spend", spend)
		row("Model calls", fmt.Sprint(u.ModelCalls))
		row("Tool calls", fmt.Sprintf("%d, %d refused", u.ToolCalls, u.RefusedToolCalls))
		if u.PeakMemoryMB != nil {
			row("Peak memory", fmt.Sprintf("%d MB", *u.PeakMemoryMB))
		}
	}
	if s := run.Setup; s != nil && len(s.FilesNotKept) > 0 {
		row("Setup", "did not keep its changes to "+strings.Join(s.FilesNotKept, ", "))
	}
	_ = tw.Flush()
	if s := run.Setup; s != nil && s.LogTail != "" {
		_, _ = fmt.Fprintln(w, "The end of its setup's output:")
		_ = printTerminalSafeLines(w, "  ", strings.TrimSpace(s.LogTail))
	}
	printAgentRunFanout(w, run.Fanout)
}

// agentRunTrace is `agent run trace --json`. Contents is keyed by the
// event's seq.
type agentRunTrace struct {
	Run            api.AgentRun                       `json:"run"`
	Events         []api.AgentRunEvent                `json:"events"`
	Contents       map[int64]api.AgentRunEventContent `json:"contents,omitempty"`
	Dropped        int64                              `json:"dropped"`
	ContentDropped int64                              `json:"content_dropped,omitempty"`
	// Requests are the requests the run's tools made to the account's own
	// apps, whose traces are kept for their own time.
	Requests []api.AccountTraceMatch `json:"requests,omitempty"`
	// Finished: the run has ended and Events holds its whole timeline.
	Finished bool `json:"finished"`
}

func cmdAgentRunTrace(args []string) int {
	fs := newFlagSet("agents runs trace", flag.ContinueOnError)
	follow := fs.Bool("follow", false, "keep printing until the run ends")
	content := fs.Bool("content", false, "also print what each step read and wrote")
	otlp := fs.Bool("otlp", false, "print the run as an OpenTelemetry trace")
	if err := parseInterspersed(fs, args); err != nil {
		return 1
	}
	if fs.NArg() != 1 || fs.Arg(0) == "" || (*otlp && *content) {
		PrintUsage(os.Stderr, agentRunTraceUsage, "agents")
		return 1
	}
	id := fs.Arg(0)
	client, err := authedClient()
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	trace := agentRunTrace{Events: []api.AgentRunEvent{}}
	if err := readAgentRunTrace(ctx, client, id, *follow, *content, *otlp || jsonOutput, &trace); err != nil {
		if ctx.Err() != nil {
			return 130
		}
		return printErr("Could not read the run's trace", err)
	}
	// Read last, so that the totals include every event above.
	if trace.Run, err = client.GetAgentRun(ctx, id); err != nil {
		return printErr("Could not read the run", err)
	}
	if *otlp {
		return printAgentRunOTLP(trace)
	}
	trace.Requests = agentRunRequests(ctx, client, id)
	if jsonOutput {
		return jsonOut(writeJSON(trace))
	}
	if len(trace.Events) == 0 {
		_, _ = fmt.Fprintln(osStdout, "No events. A run's timeline is deleted some days after it ends, depending on your plan.")
	}
	if trace.Dropped > 0 {
		PrintWarn(osStdout, "%d event(s) are missing: the timeline was full", trace.Dropped)
	}
	if *content && trace.ContentDropped > 0 {
		PrintWarn(osStdout, "%d event(s) have no content: a content limit was reached", trace.ContentDropped)
	}
	if *content && len(trace.Events) > 0 && len(trace.Contents) == 0 && trace.ContentDropped == 0 {
		_, _ = fmt.Fprintln(osStdout, "\nNo recorded content. Set record_content on the agent version to keep it for the next runs.")
	}
	printAgentRunRequests(osStdout, id, trace.Requests)
	_, _ = fmt.Fprintln(osStdout)
	printAgentRun(osStdout, trace.Run)
	if !trace.Finished {
		_, _ = fmt.Fprintf(osStdout, "\nThe run has not ended. Follow it: gregale agent run trace %s --follow\n", terminalSafe(id))
	}
	return 0
}

// agentRunRequests reads the requests of the run's trace. They are an extra to
// the timeline: without them, or without a plan that keeps them, there are none.
func agentRunRequests(ctx context.Context, client *Client, id string) []api.AccountTraceMatch {
	traceID := agenttrace.TraceID(id)
	if traceID == "" {
		return nil
	}
	found, err := client.GetAccountTrace(ctx, traceID)
	if err != nil {
		return nil
	}
	return found.Matches
}

func printAgentRunRequests(w io.Writer, id string, requests []api.AccountTraceMatch) {
	if len(requests) == 0 {
		return
	}
	_, _ = fmt.Fprintln(w, "\nRequests to your apps:")
	for _, m := range requests {
		line := fmt.Sprintf("%s  %s  HTTP %d  %d ms", m.App, requestLine(m.Request.Method, m.Request.Route), m.Request.Status, m.Request.LatencyMS)
		_, _ = fmt.Fprintf(w, "  %s\n", terminalSafe(terminalSafeLine(line, 200)))
	}
	_, _ = fmt.Fprintf(w, "Logs and spans: gregale debug trace %s\n", agenttrace.TraceID(id))
}

// printAgentRunOTLP prints the body of an OTLP/HTTP trace export. A run that
// goes on would be exported with steps missing, so it is refused.
func printAgentRunOTLP(trace agentRunTrace) int {
	if !trace.Finished {
		return printErr("Could not export the trace", errors.New("the run has not ended; add --follow to wait for it"))
	}
	spans := agenttrace.Build(trace.Run, trace.Events)
	if len(spans) == 0 {
		return printErr("Could not export the trace", errors.New("the run's ID is not a trace ID"))
	}
	raw, err := agenttrace.OTLP(trace.Run.Agent, spans)
	if err != nil {
		return printErr("Could not export the trace", err)
	}
	_, err = fmt.Fprintln(osStdout, string(raw))
	return jsonOut(err)
}

// readAgentRunTrace reads the timeline into trace, printing each event as it
// arrives unless quiet. With follow it goes on until the run ends.
func readAgentRunTrace(ctx context.Context, client *Client, id string, follow, content, quiet bool, trace *agentRunTrace) error {
	after, steps := int64(0), agentRunSteps{}
	for {
		page, err := client.ListAgentRunEvents(ctx, id, after)
		if err != nil {
			return err
		}
		for _, e := range page.Items {
			trace.Events = append(trace.Events, e)
			if !quiet {
				steps.print(osStdout, e)
				printAgentRunEvent(osStdout, id, e)
			}
			if content && e.HasContent {
				if err := readAgentRunEventContent(ctx, client, id, e.Seq, trace); err != nil {
					return err
				}
			}
		}
		trace.Dropped, trace.ContentDropped, trace.Finished = page.Dropped, page.ContentDropped, page.Finished
		if page.Finished {
			return nil
		}
		if page.NextAfter > after {
			after = page.NextAfter
			continue
		}
		if !follow {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(agentRunTracePoll):
		}
	}
}

// agentRunSteps finds the tools a harness ran inside its own machine: a model
// call names them, and a later one returns their results by the same IDs.
type agentRunSteps map[string]agentRunToolStart

type agentRunToolStart struct {
	name     string
	calledAt time.Time
}

// print shows the tools whose results a model call sends back. Each ran
// between the answer that called it and this call, so its time is an upper
// bound: tools of one answer can run one after another.
func (s agentRunSteps) print(w io.Writer, e api.AgentRunEvent) {
	var d agentRunEventData
	if e.Type != api.AgentRunEventModelCall || json.Unmarshal(e.Data, &d) != nil {
		return
	}
	sentAt := e.At.Add(-time.Duration(d.DurationMS) * time.Millisecond)
	for _, result := range d.ToolResults {
		step, found := s[result.ID]
		if !found {
			continue // called before the timeline's first page, or already shown
		}
		delete(s, result.ID)
		status := "ran"
		if result.Error {
			status = "failed"
		}
		line := fmt.Sprintf("harness tool %s %s (at most %d ms)", step.name, status, max(sentAt.Sub(step.calledAt).Milliseconds(), 0))
		_, _ = fmt.Fprintf(w, "%s  %s\n", sentAt.Local().Format("15:04:05"), terminalSafe(terminalSafeLine(line, 200)))
	}
	for _, call := range d.ToolCalls {
		if call.ID != "" {
			s[call.ID] = agentRunToolStart{name: call.Name, calledAt: e.At}
		}
	}
}

func readAgentRunEventContent(ctx context.Context, client *Client, id string, seq int64, trace *agentRunTrace) error {
	c, err := client.GetAgentRunEventContent(ctx, id, seq)
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Problem.Status == http.StatusNotFound {
		return nil // deleted since the page was read
	}
	if err != nil {
		return err
	}
	if trace.Contents == nil {
		trace.Contents = map[int64]api.AgentRunEventContent{}
	}
	trace.Contents[seq] = c
	if jsonOutput {
		return nil
	}
	printAgentRunContent(osStdout, "in ", c.Input, c.InputTruncated)
	printAgentRunContent(osStdout, "out", c.Output, c.OutputTruncated)
	return nil
}

func printAgentRunContent(w io.Writer, side string, text *string, truncated bool) {
	if text == nil {
		return
	}
	_ = printTerminalSafeLines(w, "          "+side+" | ", strings.TrimRight(*text, "\n"))
	if truncated {
		_, _ = fmt.Fprintf(w, "          %s | (shortened)\n", side)
	}
}
