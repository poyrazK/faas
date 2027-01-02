package agentrewind

// adr: 20261224211500 — the suggested step is where the run went wrong, as far
// as the timeline shows, and a comparison says what a second run did better.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
)

var start = time.Date(2027, 1, 1, 9, 0, 0, 0, time.UTC)

// timeline builds events one minute apart from "type{json}" lines.
func timeline(lines ...string) []api.AgentRunEvent {
	out := make([]api.AgentRunEvent, 0, len(lines))
	for i, line := range lines {
		kind, data, _ := strings.Cut(line, "{")
		out = append(out, api.AgentRunEvent{Seq: int64(i + 1), Type: kind, At: start.Add(time.Duration(i) * time.Minute), Data: json.RawMessage("{" + data)})
	}
	return out
}

func TestSuggest(t *testing.T) {
	loop := []string{`model_call{"step":1,"tool_calls":[{"id":"a","name":"Read"}]}`}
	for _, id := range []string{"2", "3", "4", "5", "6"} {
		loop = append(loop, `model_call{"step":`+id+`,"tool_results":[{"id":"a"}],"tool_calls":[{"id":"b`+id+`","name":"Bash"}]}`)
	}
	with := func(events []string, more ...string) []string {
		return append(events[:len(events):len(events)], more...)
	}
	marked := with(loop, `loop_detected{"tool":"Bash","calls":1,"repeats":5}`, `model_call{"step":7,"loop":{"repeats":5,"calls":1},"tool_calls":[{"id":"b7","name":"Bash"}]}`)
	sub := []string{`model_call{"step":1,"thread":"main","tool_calls":[{"id":"t","name":"Task"}]}`}
	for _, id := range []string{"2", "4", "6", "8", "10"} {
		sub = append(sub, `model_call{"step":`+id+`,"thread":"sub","tool_calls":[{"name":"Grep"}]}`, `model_call{"step":`+id+`1,"thread":"other","tool_calls":[{"name":"Read"}]}`)
	}
	sub = append(sub, `model_call{"step":12,"thread":"sub","loop":{"repeats":5,"calls":1}}`)
	for _, tc := range []struct {
		name, state, checks string
		steps               []int
		events              []string
		want                *Suggestion // Detail is not compared
		detail              string
	}{
		{name: "succeeded", state: "succeeded", steps: []int{0, 1}},
		{name: "no steps", state: "failed"},
		{name: "a harness tool kept failing", state: "failed", steps: []int{0, 1, 2, 3, 4}, events: []string{
			`model_call{"step":1,"tool_calls":[{"id":"a","name":"Bash"}]}`,
			`model_call{"step":2,"tool_results":[{"id":"a"}],"tool_calls":[{"id":"b","name":"Bash"},{"id":"r","name":"Read"}]}`,
			`model_call{"step":3,"tool_results":[{"id":"b","error":true},{"id":"r"}],"tool_calls":[{"id":"c","name":"Bash"}]}`,
			`model_call{"step":4,"tool_results":[{"id":"c","error":true}]}`},
			want: &Suggestion{Step: 2, Reason: ReasonToolFailed, Tool: "Bash"}, detail: "Bash failed after this step"},
		{name: "a failure it got past", state: "failed", steps: []int{0, 1, 2}, events: []string{
			`model_call{"step":1}`, `tool_finished{"tool":"web_fetch","status":"failed"}`, `model_call{"step":2}`, `tool_finished{"tool":"web_fetch","status":"ok"}`},
			want: &Suggestion{Step: 2, Reason: ReasonLastStep}},
		{name: "a refused tool", state: "timed_out", steps: []int{0, 1, 2}, events: []string{
			`model_call{"step":1}`, `tool_refused{"tool":"github.merge","reason":"denied"}`, `model_call{"step":2}`},
			want: &Suggestion{Step: 1, Reason: ReasonToolFailed, Tool: "github.merge"}},
		{name: "the step was not kept", state: "failed", steps: []int{0, 1, 3}, events: []string{
			`model_call{"step":1}`, `model_call{"step":2}`, `tool_finished{"tool":"x","status":"error"}`, `model_call{"step":3}`},
			want: &Suggestion{Step: 1, Reason: ReasonToolFailed, Tool: "x"}, detail: "step 2, and step 1 is the last one kept"},
		{name: "a loop", state: "timed_out", steps: []int{0, 1, 2, 3, 4, 5, 6, 7}, events: marked, want: &Suggestion{Step: 2, Reason: ReasonLoop, Tool: "Bash"}, detail: "5 times in a row"},
		{name: "a loop it left", state: "failed", steps: []int{0, 1, 6, 8}, events: with(marked, `model_call{"step":8,"tool_calls":[{"id":"z","name":"Bash"}]}`),
			want: &Suggestion{Step: 8, Reason: ReasonLastStep}},
		{name: "a loop it came back to", state: "failed", steps: []int{0, 1, 8, 9}, events: with(marked, `model_call{"step":8,"tool_calls":[{"id":"z","name":"Bash"}]}`,
			`model_call{"step":9,"tool_calls":[{"name":"Bash"},{"name":"Bash"},{"name":"Bash"},{"name":"Bash"},{"name":"Bash"}]}`, `model_call{"step":10,"loop":{"repeats":5,"calls":1}}`),
			want: &Suggestion{Step: 9, Reason: ReasonLoop, Tool: "Bash"}},
		{name: "a subagent's loop", state: "timed_out", steps: []int{0, 1}, events: sub, want: &Suggestion{Step: 1, Reason: ReasonLoop, Tool: "Grep"}, detail: "That was step 2"},
		{name: "a subagent's loop the main agent left", state: "failed", steps: []int{0, 1, 13}, events: with(sub, `model_call{"step":13,"thread":"main"}`),
			want: &Suggestion{Step: 13, Reason: ReasonLastStep}},
		{name: "calls that ended in another order", state: "failed", steps: []int{0, 1, 2, 3}, events: []string{`model_call{"step":1}`, `model_call{"step":3,"thread":"b"}`,
			`model_call{"step":2,"tool_calls":[{"id":"a","name":"Bash"}]}`, `model_call{"step":4,"tool_results":[{"id":"a","error":true}]}`},
			want: &Suggestion{Step: 2, Reason: ReasonToolFailed, Tool: "Bash"}},
		{name: "steps were no longer kept", state: "failed", steps: []int{0, 1, 2}, events: []string{`model_call{"step":2}`, `model_call{"step":9}`},
			want: &Suggestion{Step: 2, Reason: ReasonLastStep}, detail: "That was step 9, and step 2 is the last one kept"},
		{name: "stopped for a loop", state: "failed", steps: []int{0, 1, 2, 3}, events: with(loop,
			`loop_detected{"tool":"Bash","calls":1,"repeats":5,"stopped":true}`, `model_call_refused{"reason":"agent_run_loop","step":7}`),
			want: &Suggestion{Step: 2, Reason: ReasonLoop, Tool: "Bash", Refusal: "agent_run_loop"}},
		{name: "a daily limit", state: "failed", steps: []int{0, 1, 2}, events: []string{`model_call{"step":1}`, `tool_finished{"tool":"x","status":"error"}`,
			`model_call_refused{"reason":"daily_cost_limit","step":2}`},
			want: &Suggestion{Step: 2, Reason: ReasonCallRefused, Refusal: "daily_cost_limit"}, detail: "Raise that limit"},
		{name: "a call that no limit refused", state: "failed", steps: []int{0, 1}, events: []string{`model_call_refused{"reason":"circuit_breaker_open","step":1}`},
			want: &Suggestion{Step: 1, Reason: ReasonCallRefused, Refusal: "circuit_breaker_open"}, detail: "unless that changes"},
		{name: "a limit it waited out", state: "failed", steps: []int{0, 1, 2}, events: []string{`model_call_refused{"reason":"daily_cost_limit","step":1}`, `model_call{"step":2}`},
			want: &Suggestion{Step: 2, Reason: ReasonLastStep}},
		{name: "failed its checks", state: "succeeded", checks: "failed", steps: []int{0, 1}, events: []string{`model_call{"step":1}`}, want: &Suggestion{Step: 1, Reason: ReasonLastStep}},
		{name: "the timeline is gone", state: "failed", steps: []int{0, 1}},
		{name: "a broken event", state: "failed", steps: []int{0}, events: []string{`model_call{"step":`}, want: &Suggestion{Step: 0, Reason: ReasonLastStep}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := History{Run: api.AgentRun{State: tc.state, OutcomeCheckStatus: tc.checks, FinishedAt: &start}, Events: timeline(tc.events...)}
			if tc.steps != nil {
				h.Run.Checkpoints = &api.AgentRunCheckpoints{Steps: tc.steps}
			}
			got := h.Suggest()
			if got != nil {
				if !strings.Contains(got.Detail, tc.detail) || got.Detail == "" {
					t.Errorf("detail %q lacks %q", got.Detail, tc.detail)
				}
				got.Detail = ""
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

// A full timeline lacks the run's end, where it went wrong.
func TestSuggestNeedsTheWholeTimeline(t *testing.T) {
	h := History{Run: api.AgentRun{State: "failed", FinishedAt: &start, Checkpoints: &api.AgentRunCheckpoints{Steps: []int{1}}}, Events: timeline(`model_call{"step":1}`), Dropped: true}
	if got := h.Suggest(); got != nil {
		t.Errorf("suggested %+v", got)
	}
}

func TestRest(t *testing.T) {
	end := start.Add(10 * time.Minute)
	run := api.AgentRun{StartedAt: &start, FinishedAt: &end, Usage: &api.AgentRunUsage{ModelSpendMillicents: 70, ModelCalls: 4}}
	timed := []string{`model_call{"step":1,"step_ms":1,"cost_millicents":1}`, `model_call{"step":4,"step_ms":1,"cost_millicents":2}`,
		`model_call{"step":3,"step_ms":1,"cost_millicents":4}`, `model_call{"step":2,"step_ms":1,"cost_millicents":8}`, `model_call{"cost_millicents":16}`}
	for _, tc := range []struct {
		name   string
		step   int
		events []string
		want   *Rest // Took is not compared
	}{
		{"calls that ended in another order", 3, timed, &Rest{ModelSpendMillicents: 22, ModelCalls: 3}},
		{"the whole run without a timeline", 0, nil, &Rest{ModelSpendMillicents: 70, ModelCalls: 4}},
		{"a step without its time", 1, []string{`model_call{"step":1,"cost_millicents":1}`}, nil},
		{"no timeline", 1, nil, nil},
	} {
		got := History{Run: run, Events: timeline(tc.events...)}.rest(tc.step)
		if got != nil {
			got.Took = ""
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// serve answers GETs by path. A run's timeline is one page.
func serve(t *testing.T, replies map[string]any) *api.Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		reply, ok := replies[strings.TrimPrefix(r.URL.Path, "/v1/agent-runs/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		if events, ok := reply.([]api.AgentRunEvent); ok {
			if r.URL.Query().Get("after") != "0" {
				events = nil
			}
			reply = api.AgentRunEventList{Items: events, NextAfter: int64(len(events)), Finished: true}
		}
		_ = json.NewEncoder(w).Encode(reply)
	}))
	t.Cleanup(srv.Close)
	return api.NewClient(srv.URL, "fp_test_x")
}

func compareReplies() map[string]any {
	end, later, step := start.Add(10*time.Minute), start.Add(time.Hour), 2
	changes := func(files ...agentrunproto.RepositoryChange) agentrunproto.RepositoryChanges {
		return agentrunproto.RepositoryChanges{Files: files}
	}
	return map[string]any{
		"run-1": api.AgentRun{ID: "run-1", State: "failed", Outcome: &api.AgentRunOutcome{Code: "harness_failed"}, StartedAt: &start, FinishedAt: &end, Usage: &api.AgentRunUsage{ModelSpendMillicents: 60, ModelCalls: 3}},
		"run-2": api.AgentRun{ID: "run-2", State: "succeeded", ContinuedFrom: "run-1", ContinuedFromStep: &step, StartedAt: &later, FinishedAt: &later, Usage: &api.AgentRunUsage{ModelSpendMillicents: 5, ModelCalls: 1}},
		"plain": api.AgentRun{ID: "plain", State: "succeeded", FinishedAt: &end}, "live": api.AgentRun{ID: "live", State: "running"},
		"run-1/events": timeline(`model_call{"step":1,"step_ms":1,"cost_millicents":10}`, `model_call{"step":2,"step_ms":60000,"cost_millicents":20}`, `model_call{"step":3,"step_ms":1,"cost_millicents":30}`),
		"run-1/outputs": api.AgentRunOutputs{Result: json.RawMessage(`{"ok":false,"n":1}`), Files: []api.AgentOutputFile{{Name: "a.md", SHA256: "1"}, {Name: "b.md", SHA256: "1"}, {Name: "c.md", SHA256: "1"},
			{Name: api.AgentRepositoryChangesFile}}},
		"run-2/outputs": api.AgentRunOutputs{Result: json.RawMessage(`{"ok":true,"n":1}`), Files: []api.AgentOutputFile{{Name: "b.md", SHA256: "2"}, {Name: "c.md", SHA256: "1"}, {Name: "d.md", SHA256: "1"},
			{Name: api.AgentRepositoryChangesFile}}},
		"plain/outputs": api.AgentRunOutputs{},
		"run-1/outputs/files/" + api.AgentRepositoryChangesFile: changes(agentrunproto.RepositoryChange{Path: "main.go", Content: []byte("x")}, agentrunproto.RepositoryChange{Path: "empty"},
			agentrunproto.RepositoryChange{Path: "run.sh", Mode: "100644"}),
		"run-2/outputs/files/" + api.AgentRepositoryChangesFile: changes(agentrunproto.RepositoryChange{Path: "main.go", Content: []byte("x")}, agentrunproto.RepositoryChange{Path: "empty", Deleted: true},
			agentrunproto.RepositoryChange{Path: "run.sh", Mode: "100755"}),
	}
}

func TestCompare(t *testing.T) {
	replies := compareReplies()
	client := serve(t, replies)
	got, err := Compare(t.Context(), client, "", "run-2")
	if err != nil {
		t.Fatal(err)
	}
	if got.Before.RunID != "run-1" || got.Before.Took != "10m0s" || got.Before.OutcomeCode != "harness_failed" || got.After.State != "succeeded" || !got.Continued || *got.FromStep != 2 {
		t.Errorf("sides %+v", got)
	}
	// Step 2's call ended at minute 1 and its checkpoint began at minute 0.
	if want := (Rest{Took: "10m0s", ModelSpendMillicents: 50, ModelCalls: 2}); got.BeforeFromStep == nil || *got.BeforeFromStep != want {
		t.Errorf("from the step %+v, want %+v", got.BeforeFromStep, want)
	}
	if len(got.Result) != 1 || got.Result[0].Pointer != "/ok" {
		t.Errorf("result %+v", got.Result)
	}
	if want := []File{{"a.md", FileOnlyBefore}, {"b.md", FileChanged}, {"c.md", FileSame}, {"d.md", FileOnlyAfter}}; !reflect.DeepEqual(got.Files, want) {
		t.Errorf("files %+v", got.Files)
	}
	if want := []File{{"empty", FileChanged}, {"main.go", FileSame}, {"run.sh", FileChanged}}; !reflect.DeepEqual(got.Paths, want) {
		t.Errorf("paths %+v", got.Paths)
	}

	if got, err = Compare(t.Context(), client, "plain", "run-1"); err != nil || got.Continued || got.FromStep != nil || got.Before.RunID != "plain" {
		t.Errorf("two runs: %+v %v", got, err)
	}
	for after, want := range map[string]string{"plain": "nothing to compare", "live": "nothing to compare"} {
		if _, err := Compare(t.Context(), client, "", after); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", after, err)
		}
	}
	if _, err := Compare(t.Context(), client, "live", "run-1"); err == nil || !strings.Contains(err.Error(), "live has not ended") {
		t.Errorf("a live run: %v", err)
	}

	// An incomplete timeline says nothing rather than too little.
	replies["run-1/events"] = timeline(`model_call{"step":3,"step_ms":1,"cost_millicents":30}`)
	if got, err = Compare(t.Context(), client, "", "run-2"); err != nil || got.BeforeFromStep != nil {
		t.Errorf("without the step's call: %+v %v", got.BeforeFromStep, err)
	}
	replies["run-2/outputs/files/"+api.AgentRepositoryChangesFile] = agentrunproto.RepositoryChanges{Error: "too many files"}
	if got, err = Compare(t.Context(), client, "", "run-2"); err != nil || got.PathsError != "too many files" || got.Paths != nil || len(got.Files) != 4 {
		t.Errorf("unreadable changes: %+v %v", got, err)
	}
}
