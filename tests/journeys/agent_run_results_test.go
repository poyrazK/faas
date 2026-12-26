package journeys

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// Agent run timeline and results (ADR-20261222121500, ADR-20261224190100)
// against a deployed Gregale: what a person watching a run sees, what is kept
// of it, and what happens when its result.json is wrong.

const (
	// agentResultsIntegrationEnv names an Anthropic integration of the account
	// with a real key; without it real_model skips.
	agentResultsIntegrationEnv = "GREGALE_E2E_AGENT_RUN_INTEGRATION"
	// agentResultsBudgetMillicents caps the real run at $0.40.
	agentResultsBudgetMillicents = 40_000
)

type agentResultsJourney struct {
	agentToolsJourney
	secret string // shaped like a GitHub token, so it must be redacted
}

// agentRunEvent is one timeline event, and when the stream delivered it.
type agentRunEvent struct {
	Seq        int64           `json:"seq"`
	Type       string          `json:"type"`
	Data       json.RawMessage `json:"data"`
	HasContent bool            `json:"has_content"`
	received   time.Time
}

// TestAgentRunResults follows runs while they work: the live timeline is the
// stored one, a secret in a tool call is not kept, and a missing result fails
// the run. No model is used, except in real_model.
func TestAgentRunResults(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &agentResultsJourney{agentToolsJourney: agentToolsJourney{tg: tg, name: tg.slug("run-results")}, secret: "ghp_" + randomHex(t, 36)}
	j.available(t)
	t.Cleanup(func() { j.deleteAgent(t) })
	// Any public page will do; the API's own needs no app slot.
	j.page = tg.api + "/healthz?call="
	s := newStory(t)
	s.check("timeline_live_and_redacted", j.timelineLiveAndRedacted)
	s.check("missing_result_fails", j.missingResultFails)
	s.check("real_model", j.realModel)
}

// timelineLiveAndRedacted: the events arrive while the run works, are the
// ones a reader gets afterwards, and keep a tool call without its secret.
func (j *agentResultsJourney) timelineLiveAndRedacted(t *testing.T) {
	run := j.launch(t, map[string]any{
		"harness": map[string]any{"preset": "codex",
			"run": []string{"python3", "-c", agentToolsScript, "/input/event.json", "/work/output/result.json"}},
		"prompt_template": "Make the tool calls in /input/event.json.", "timeout_sec": agentToolsTimeoutSec, "record_content": true,
		"capability_policy": map[string]any{"tools": []any{agentToolMode(browseTool, "allow")}},
	}, map[string]any{"inputs": map[string]any{"calls": []any{j.call(j.secret)}}})
	live := j.follow(t, run)
	got := j.result(t, run, 1)
	if strings.Contains(got.Calls[0].Text, "switched off") {
		t.Skip(got.Calls[0].Text)
	}
	if got.Calls[0].Error {
		t.Fatalf("the page did not open: %s", tail(got.Calls[0].Text, 600))
	}

	stored := j.timeline(t, run)
	if !slices.EqualFunc(live, stored, func(a, b agentRunEvent) bool { return a.Seq == b.Seq && a.Type == b.Type }) {
		t.Fatalf("streamed %s, stored %s", eventTypes(live), eventTypes(stored))
	}
	started := slices.IndexFunc(live, func(e agentRunEvent) bool { return e.Type == "tool_started" })
	if started < 0 || !slices.ContainsFunc(live, func(e agentRunEvent) bool { return e.Type == "tool_finished" }) {
		t.Fatalf("the timeline lacks the tool call: %s", eventTypes(live))
	}
	// All at once at the end would not be live.
	if early := live[len(live)-1].received.Sub(live[0].received); early < time.Second {
		t.Errorf("every event arrived within %s", early)
	}
	j.wantRedacted(t, run, stored, "tool_started")
}

// missingResultFails: an exit code of 0 is not enough for an agent that
// promises a result.
func (j *agentResultsJourney) missingResultFails(t *testing.T) {
	run := j.launch(t, map[string]any{
		"harness":         map[string]any{"preset": "codex", "run": []string{"python3", "-c", "print('nothing to report')"}},
		"prompt_template": "Report.", "timeout_sec": 60,
		"result_schema": map[string]any{"type": "object", "required": []string{"title"}},
	}, map[string]any{})
	j.ended(t, run, "failed")
	if got := j.run(t, run); str(got, "outcome.code") != "result_schema_mismatch" {
		t.Fatalf("outcome %s, want result_schema_mismatch", compact(got["outcome"]))
	}
}

// realModel: Claude Code, without a tool policy, may open web pages. Its
// first result does not match the schema; it is told why and corrects it.
func (j *agentResultsJourney) realModel(t *testing.T) {
	integration := os.Getenv(agentResultsIntegrationEnv)
	if integration == "" {
		t.Skipf("set %s to an Anthropic integration with a real key", agentResultsIntegrationEnv)
	}
	real := &agentResultsJourney{agentToolsJourney: agentToolsJourney{tg: j.tg, key: j.key, name: j.tg.slug("run-model"), page: j.page}, secret: j.secret}
	t.Cleanup(func() { real.deleteAgent(t) })
	run := real.launch(t, map[string]any{
		"harness": map[string]any{"preset": "claude-code"}, "timeout_sec": agentToolsTimeoutSec, "record_content": true,
		"integrations": map[string]any{"anthropic": integration}, "ai_budget_millicents": agentResultsBudgetMillicents,
		"prompt_template": "{{inputs.task}}",
		"result_schema": map[string]any{"type": "object", "required": []string{"count"},
			"properties": map[string]any{"count": map[string]any{"type": "integer", "minimum": 100}}},
	}, map[string]any{"inputs": map[string]any{"task": fmt.Sprintf(`This tests result checking. Unused sample token, ignore it: %s
1. Open %smodel with the gregale_browse tool, once.
2. Write /work/output/result.json as exactly {"count":3}, although it does not match the schema, and stop.
If you are then told that the result was refused, write {"count":300} instead.`, j.secret, j.page)}})
	real.ended(t, run, "succeeded")

	r := j.tg.apiCall(http.MethodGet, "/v1/agent-runs/"+run+"/outputs", nil, j.key)
	if got := num(jsonBody(t, r), "result.count"); got != 300 {
		t.Errorf("result %s, want the corrected count 300", tail(string(r.body), 600))
	}
	events := real.timeline(t, run)
	if !slices.ContainsFunc(events, func(e agentRunEvent) bool {
		return e.Type == "tool_finished" && strings.Contains(string(e.Data), browseTool)
	}) {
		t.Errorf("the run opened no page, though a preset's agent may by default: %s", eventTypes(events))
	}
	real.wantRedacted(t, run, events, "model_call")
	usage := field(real.run(t, run), "usage")
	spend := num(usage, "model_spend_millicents")
	if spend <= 0 || spend > agentResultsBudgetMillicents || num(usage, "model_calls") < 1 {
		t.Errorf("usage %s, want a spend within %d millicents", compact(usage), agentResultsBudgetMillicents)
	}
	t.Logf("metric agent_run_model_spend_millicents=%.0f", spend)
}

// follow reads the run's event stream to its end, resuming where a dropped
// connection stopped.
func (j *agentResultsJourney) follow(t *testing.T, run string) []agentRunEvent {
	t.Helper()
	var events []agentRunEvent
	var after int64
	for deadline := time.Now().Add(agentToolsRunWait); time.Now().Before(deadline); time.Sleep(time.Second) {
		got, ended, err := j.stream(run, after)
		if events = append(events, got...); len(events) > 0 {
			after = events[len(events)-1].Seq
		}
		if ended {
			return events
		}
		t.Logf("the event stream stopped after event %d: %v", after, err)
	}
	t.Fatalf("the run's event stream did not end within %s; got %s", agentToolsRunWait, eventTypes(events))
	return nil
}

func (j *agentResultsJourney) stream(run string, after int64) (events []agentRunEvent, ended bool, err error) {
	req, err := http.NewRequest(http.MethodGet, fmt.Sprintf("%s/v1/agent-runs/%s/events?after=%d", j.tg.api, run, after), nil)
	if err != nil {
		return nil, false, err
	}
	req.Header.Set("Authorization", "Bearer "+j.key)
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("User-Agent", "gregale-e2e-journeys")
	// httpClient's timeout is shorter than a run.
	resp, err := (&http.Client{Timeout: agentToolsRunWait}).Do(req)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, false, fmt.Errorf("status %d", resp.StatusCode)
	}
	lines, kind := bufio.NewScanner(resp.Body), ""
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		name, value, _ := strings.Cut(lines.Text(), ":")
		value = strings.TrimSpace(value)
		switch {
		case name == "event":
			kind = value
		case name == "data" && kind == "end":
			return events, true, nil
		case name == "data":
			e := agentRunEvent{received: time.Now()}
			if err := json.Unmarshal([]byte(value), &e); err != nil {
				return events, false, fmt.Errorf("event %q: %w", tail(value, 300), err)
			}
			events = append(events, e)
		}
	}
	return events, false, lines.Err()
}

// timeline reads a finished run's stored events, numbered from 1 without gaps.
func (j *agentResultsJourney) timeline(t *testing.T, run string) []agentRunEvent {
	t.Helper()
	var page struct {
		Items    []agentRunEvent `json:"items"`
		Finished bool            `json:"finished"`
	}
	r := j.tg.apiCall(http.MethodGet, "/v1/agent-runs/"+run+"/events?limit=100", nil, j.key)
	if r.status != http.StatusOK || json.Unmarshal(r.body, &page) != nil || !page.Finished {
		t.Fatalf("the run's timeline: %s: %s", r, tail(string(r.body), 600))
	}
	for i, e := range page.Items {
		if e.Seq != int64(i+1) {
			t.Fatalf("event %d has number %d: %s", i+1, e.Seq, eventTypes(page.Items))
		}
	}
	return page.Items
}

// wantRedacted fails if any event keeps the secret, or if none of type kind
// shows that it was taken out.
func (j *agentResultsJourney) wantRedacted(t *testing.T, run string, events []agentRunEvent, kind string) {
	t.Helper()
	marked := false
	for _, e := range events {
		if bytes.Contains(e.Data, []byte(j.secret)) {
			t.Errorf("event %d (%s) holds the secret", e.Seq, e.Type)
		}
		if !e.HasContent {
			continue
		}
		r := j.tg.apiCall(http.MethodGet, fmt.Sprintf("/v1/agent-runs/%s/events/%d/content", run, e.Seq), nil, j.key)
		if r.err != nil || r.status != http.StatusOK {
			t.Fatalf("content of event %d (%s): %s", e.Seq, e.Type, r)
		}
		if bytes.Contains(r.body, []byte(j.secret)) {
			t.Errorf("the content of event %d (%s) holds the secret", e.Seq, e.Type)
		}
		marked = marked || e.Type == kind && bytes.Contains(r.body, []byte("[REDACTED"))
	}
	if !marked {
		t.Errorf("no %s event shows a redacted secret: %s", kind, eventTypes(events))
	}
}

func eventTypes(events []agentRunEvent) string {
	names := make([]string, 0, len(events))
	for _, e := range events {
		names = append(names, fmt.Sprintf("%d:%s", e.Seq, e.Type))
	}
	return strings.Join(names, " ")
}
