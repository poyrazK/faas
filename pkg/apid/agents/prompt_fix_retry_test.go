package agents_test

// adr: 20261227160000 amendment 1 — a prompt that the tests speak against gets
// one second try, which has seen those tests, under the same spending cap.

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (f *promptFixStore) FailureSamples(_ context.Context, _ string, ids []string) ([]agentstore.FailureSample, error) {
	out := make([]agentstore.FailureSample, 0, len(ids))
	for _, id := range ids {
		out = append(out, agentstore.FailureSample{RunID: id, Events: []agentstore.FailureSampleEvent{{Seq: 9, Type: "tool_finished", Output: f.output}}})
	}
	return out, nil
}

func (f *promptFixStore) RetryPromptFix(_ context.Context, _, prompt string, untrusted bool) error {
	f.fix.FirstPrompt, f.fix.Prompt, f.fix.Untrusted = f.fix.Prompt, prompt, f.fix.Untrusted || untrusted
	for _, r := range append([]agentstore.PromptFixReplay(nil), f.fix.Replays...) {
		f.fix.Replays = append(f.fix.Replays, agentstore.PromptFixReplay{Position: len(f.fix.Replays) + 1, Attempt: 2, PastRunID: r.PastRunID, PastState: r.PastState})
	}
	return nil
}

func (f *promptFixStore) AdmitRun(ctx context.Context, a agentstore.Admission) (agentstore.Run, bool, error) {
	if f.admitErr != nil {
		return agentstore.Run{}, false, f.admitErr
	}
	run, existing, err := f.failureStore.AdmitRun(ctx, a)
	if err == nil && !existing {
		f.fix.RetryRunID, f.fix.RetrySpendMillicents = "retry", f.retrySpend
	}
	return run, existing, err
}

// newRetryStore is a fix whose first prompt drops a field, so a successful run
// fails with it, and a second answer that suggests second.
func newRetryStore(second string) *promptFixStore {
	store := newFixStore()
	store.ends[2] = ended(agentstore.StateFailed, "outcome_check_failed")
	good := ended(agentstore.StateSucceeded, "")
	store.ends[5], store.ends[6], store.ends[7], store.ends[8] = good, good, good, good
	now := time.Now()
	store.fix.AgentID, store.fix.ExplanationRunID = "agent-1", "explained"
	store.usedIntegrations = map[string]string{api.AgentModelOpenAI: openaiIntegration}
	store.integrations = []agentstore.ModelIntegration{{ID: "other-integration", Provider: api.AgentModelAnthropic}, {ID: openaiIntegration, Provider: api.AgentModelOpenAI}}
	store.results["explained"] = string(fixAnswer("New {{x}}"))
	store.answer = agentstore.FailureExplanation{RunID: "retry", State: agentstore.StateSucceeded, Result: fixAnswer(second), PromptTemplate: "Old {{x}}\n", FinishedAt: &now}
	return store
}

func TestPromptFixSecondTry(t *testing.T) {
	store, prompts := newRetryStore("Better {{x}}, keep currency"), &fakePrompts{}
	store.retrySpend = 7000
	runFix(fixHandler(store, prompts), store, 40)
	if store.fix.State != api.AgentPromptFixReady || verdicts(store.fix) != "fixed,worse,still_fails,changed,fixed,same,fixed,changed" {
		t.Fatalf("%s %q %s", store.fix.State, store.fix.Detail, verdicts(store.fix))
	}
	if len(store.admissions) != 1 {
		t.Fatalf("%d explanations", len(store.admissions))
	}
	a := store.admissions[0]
	// Four replays spent 1,000 each: half of what is left is more than one explanation may spend.
	if a.Failure == nil || a.Failure.PromptFixID != "f1" || a.Failure.Version != 2 || !a.Failure.Untrusted || a.AIBudgetMillicents != api.AgentInsightAIBudgetMillicents || !a.InputUntrusted {
		t.Fatalf("admission %+v %+v", a, a.Failure)
	}
	spec := store.versions[len(store.versions)-1]
	if spec.Integrations[api.AgentModelOpenAI] != openaiIntegration || spec.CapabilityPolicy != nil || strings.Contains(spec.PromptTemplate, "New {{x}}") {
		t.Fatalf("explainer %+v", spec)
	}
	var in struct {
		Template string `json:"prompt_template"`
		Tried    string `json:"tried_prompt"`
		First    struct{ Cause string }
		Tests    []struct {
			Verdict    string
			PastResult string `json:"past_result"`
			NewResult  string `json:"new_result"`
		}
		Samples []struct {
			ID string `json:"run_id"`
		}
	}
	if err := json.Unmarshal(a.Inputs, &in); err != nil {
		t.Fatal(err)
	}
	if in.Template != "Old {{x}}\n" || in.Tried != "New {{x}}\n" || len(in.Tests) != 4 || in.Tests[0].PastResult != "" || in.Tests[1].Verdict != "worse" || in.Tests[1].PastResult != `{"a":1}` ||
		in.Tests[3].NewResult != `{"a":2}` || len(in.Samples) != 2 || in.Samples[0].ID != "replay-s1" {
		t.Fatalf("input %s", a.Inputs)
	}
	c := prompts.change
	if c.Base != "Old {{x}}\n" || c.Prompt != "Better {{x}}, keep currency\n" {
		t.Fatalf("change %+v", c)
	}
	for _, want := range []string{"This is the second prompt", "| 2 failed | 2 succeeded, 0 still fail |", "| 2 succeeded | 1 with the same result, 1 with another result, 0 now fail |", "all tests was $0.15"} {
		if !strings.Contains(c.Body, want) {
			t.Errorf("the body lacks %q:\n%s", want, c.Body)
		}
	}
}

func TestPromptFixSecondTryEnds(t *testing.T) {
	bad := ended(agentstore.StateFailed, "")
	for _, tc := range []struct {
		name, second string
		change       func(*promptFixStore)
		detail       string
		admitted     int
		attempt      int
	}{
		{"fails as well", "Better {{x}}", func(f *promptFixStore) { f.ends[5], f.ends[7] = bad, bad }, "the first did not help either", 1, 2},
		{"suggests nothing", "", nil, "suggested no other prompt", 1, 1},
		{"suggests the same", "New {{x}}", nil, "the same one again", 1, 1},
		{"drops a value", "Better", nil, "same {{...}} values", 1, 1},
		{"its run fails", "x", func(f *promptFixStore) { f.answer.State = agentstore.StateFailed }, "did not succeed", 1, 1},
		{"its run is gone", "x", func(f *promptFixStore) { f.answer.RunID = "another" }, "removed", 1, 1},
		{"too little left", "Better {{x}}", func(f *promptFixStore) { f.spend = 48_000 }, "too little of the budget", 0, 1},
		{"the integration is gone", "Better {{x}}", func(f *promptFixStore) { f.integrations = f.integrations[:1] }, "integration that explained the failure is gone", 0, 1},
		{"the day's explanations are used up", "Better {{x}}", func(f *promptFixStore) {
			f.admitErr = &agentstore.LimitError{Limit: "AgentInsightExplanationsPerDay", Max: 25, Observed: 25}
		}, "no second try", 0, 1},
		{"its tests get no budget", "Better {{x}}", func(f *promptFixStore) { f.retrySpend = 196_000 }, "of the second try", 1, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newRetryStore(tc.second)
			if tc.change != nil {
				tc.change(store)
			}
			runFix(fixHandler(store, nil), store, 40)
			if store.fix.State != api.AgentPromptFixRejected || !strings.Contains(store.fix.Detail, tc.detail) || len(store.admissions) != tc.admitted || store.fix.Attempt() != tc.attempt {
				t.Fatalf("%s %q after %d explanations, try %d", store.fix.State, store.fix.Detail, len(store.admissions), store.fix.Attempt())
			}
		})
	}
}

// A full queue and another explanation of the failure pass, so the fix waits.
func TestPromptFixSecondTryWaits(t *testing.T) {
	store := newRetryStore("Better {{x}}")
	store.admitErr = &agentstore.LimitError{Limit: "AgentRunsQueuedMax", Max: 1, Observed: 1}
	h := fixHandler(store, &fakePrompts{})
	runFix(h, store, 15)
	if store.fix.FinishedAt != nil || store.fix.RetryRunID != "" {
		t.Fatalf("a full queue ended it: %q", store.fix.Detail)
	}
	store.admitErr, store.existing = nil, true
	runFix(h, store, 3)
	if store.fix.FinishedAt != nil || store.fix.RetryRunID != "" {
		t.Fatalf("another explanation became the second try: %q", store.fix.Detail)
	}
	store.existing = false
	finished := store.answer.FinishedAt
	store.answer.FinishedAt = nil
	runFix(h, store, 3)
	if store.fix.RetryRunID == "" || store.fix.Attempt() != 1 || store.cancelled != 0 {
		t.Fatalf("%+v", store.fix)
	}
	store.fix.CreatedAt = time.Now().Add(-(api.AgentPromptFixMaxSec + 60) * time.Second)
	runFix(h, store, 1)
	if store.cancelled != 1 || store.fix.FinishedAt != nil {
		t.Fatalf("cancelled %d", store.cancelled)
	}
	store.fix.CreatedAt, store.answer.FinishedAt = time.Now(), finished
	runFix(h, store, 30)
	if store.fix.State != api.AgentPromptFixReady {
		t.Fatalf("%s %q", store.fix.State, store.fix.Detail)
	}
}

// What does not fit is left out, samples first.
func TestPromptFixSecondTryFitsItsInputs(t *testing.T) {
	store := newRetryStore("Better {{x}}")
	store.output = strings.Repeat("\x01", 30<<10) // six bytes each in JSON
	runFix(fixHandler(store, &fakePrompts{}), store, 40)
	if len(store.admissions) != 1 {
		t.Fatalf("%s %q", store.fix.State, store.fix.Detail)
	}
	if in := string(store.admissions[0].Inputs); len(in) > api.AgentRunInputsMaxBytes || strings.Count(in, `"tool_finished"`) != 1 || !strings.Contains(in, "past_result") {
		t.Fatalf("%d bytes", len(in))
	}
}
