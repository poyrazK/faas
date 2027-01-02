package outbound

// adr: 20261231150000 — a call whose usage the provider did not report is
// counted with the reason its tokens and cost were estimated, and a call the
// provider does not charge for is free, not unknown.

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestUsageEstimateReasons(t *testing.T) {
	for _, tc := range []struct {
		name, path, answer string
		status             int
		free, errors       int64
		unknown            int64
		reason             string
	}{
		{name: "counting tokens is free", path: "/v1/messages/count_tokens", answer: `{"input_tokens":12}`, status: 200, free: 1},
		{name: "a refused count is an error", path: "/v1/messages/count_tokens", answer: `{"type":"error"}`, status: 400, errors: 1},
		{name: "an answer without usage", path: "/v1/messages", answer: `{"type":"message","model":"claude-haiku-5-5","content":[]}`, status: 200,
			unknown: 1, reason: api.OutboundAIEstimateReservedMaximum},
		{name: "an answer with usage", path: "/v1/messages", status: 200,
			answer: `{"type":"message","model":"claude-haiku-5-5","content":[],"usage":{"input_tokens":5,"output_tokens":2}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.answer)
			}))
			defer upstream.Close()
			handler, backend := aiPolicyHandler(t, upstream, api.OutboundAIProviderAnthropic, nil)
			if got := postAI(handler, tc.path, `{"model":"claude-haiku-5-5","max_tokens":100,"messages":[{"role":"user","content":"hi"}]}`); got.Code != tc.status {
				t.Fatalf("call = %d %s", got.Code, got.Body.String())
			}
			totals, _ := backend.AIUsageRollup("integration-1", "app-1", "claude-haiku-5-5")
			if totals.Requests != 1 || totals.FreeRequests != tc.free || totals.ErrorRequests != tc.errors || totals.UsageUnknownRequests != tc.unknown {
				t.Fatalf("rollup = %+v", totals)
			}
			if tc.free == 1 && (totals.CostMillicents != 0 || totals.InputTokens != 0) {
				t.Fatalf("a free call cost %+v", totals)
			}
			estimates := backend.AIUsageEstimates("integration-1", "app-1", "claude-haiku-5-5")
			if tc.reason == "" {
				if len(estimates) != 0 {
					t.Fatalf("estimates = %+v, want none", estimates)
				}
				return
			}
			if got := estimates[tc.reason]; len(estimates) != 1 || got.Requests != 1 || got.CostMillicents != totals.CostMillicents || got.CostMillicents == 0 {
				t.Fatalf("estimates = %+v, want %s at %d", estimates, tc.reason, totals.CostMillicents)
			}
		})
	}
}

// Counting tokens between two identical tool requests does not hide that the
// agent repeats itself.
func TestFreeCallKeepsARepeatedToolStreak(t *testing.T) {
	var trace memoryTrace
	tool := AIUsageRecord{Outcome: AIUsageOutcomeKnown, Usage: AIUsage{Model: "m"}, ToolCalls: []string{"run"}, ToolSignature: []byte("same")}
	trace.add(tool)
	trace.add(AIUsageRecord{Outcome: AIUsageOutcomeKnown, Free: true, Usage: AIUsage{Model: "m"}})
	trace.add(tool)
	if trace.trace.RepeatedToolCalls != 2 || trace.trace.UsageUnknownCalls != 0 {
		t.Fatalf("trace = %+v, want two repeats and nothing unknown", trace.trace)
	}
}

func TestUsageRecordRejectsAnInvalidEstimate(t *testing.T) {
	base := AIUsageRecord{IntegrationID: "integration-1", Caller: "runs", Usage: AIUsage{Model: "m"}}
	for _, tc := range []struct {
		name     string
		outcome  AIUsageOutcome
		estimate string
		free, ok bool
	}{
		{"estimated unknown call", AIUsageOutcomeUnknown, api.OutboundAIEstimateRunTime, false, true},
		{"estimated known call", AIUsageOutcomeKnown, api.OutboundAIEstimateRunTime, false, false},
		{"a reason nobody defined", AIUsageOutcomeUnknown, "guess", false, false},
		{"free known call", AIUsageOutcomeKnown, "", true, true},
		{"free unknown call", AIUsageOutcomeUnknown, "", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record := base
			record.Outcome, record.Estimate, record.Free = tc.outcome, tc.estimate, tc.free
			if err := validateAIUsageRecord(record); (err == nil) != tc.ok {
				t.Fatalf("validate = %v, want valid %v", err, tc.ok)
			}
		})
	}
}

func TestPostgresUsageEstimates(t *testing.T) {
	f := newAIPreviewFixture(t, okChatCompletion, state.OutboundAIPolicy{})
	ctx := context.Background()
	backend, err := NewPostgresBackend(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	record := func(outcome AIUsageOutcome, estimate string, cost, fraction int64, free bool) {
		t.Helper()
		if _, err := backend.RecordAIUsageAlerts(ctx, AIUsageRecord{IntegrationID: f.offer.ID, Caller: f.app.ID, Outcome: outcome, Estimate: estimate,
			Free: free, CostMillicents: cost, CostFraction: fraction, Usage: AIUsage{Model: "gpt-4o", OutputTokens: cost}}); err != nil {
			t.Fatal(err)
		}
	}
	record(AIUsageOutcomeKnown, "", 100, 0, false)
	record(AIUsageOutcomeKnown, "", 0, 0, true)
	record(AIUsageOutcomeUnknown, api.OutboundAIEstimateReservedMaximum, 40, 0, false)
	// The remainders of these two fill a millicent, which the second one pays.
	record(AIUsageOutcomeUnknown, api.OutboundAIEstimateReceivedText, 4, aiCostFractionScale/2, false)
	record(AIUsageOutcomeUnknown, api.OutboundAIEstimateReceivedText, 4, aiCostFractionScale/2, false)
	record(AIUsageOutcomeUnknown, "", 0, 0, false)

	usage, err := f.store.GetOutboundAIUsage(ctx, f.account.ID, f.offer.ID, "")
	if err != nil || len(usage.Items) != 1 {
		t.Fatalf("usage = %+v, %v", usage, err)
	}
	item := usage.Items[0]
	want := []api.OutboundAIUsageEstimate{{Reason: api.OutboundAIEstimateReceivedText, Requests: 2, CostMillicents: 9},
		{Reason: api.OutboundAIEstimateReservedMaximum, Requests: 1, CostMillicents: 40}}
	if item.Requests != 6 || item.FreeRequests != 1 || item.UsageUnknownRequests != 4 || item.CostMillicents != 149 || !slices.Equal(item.Estimates, want) {
		t.Fatalf("item = %+v, want estimates %+v", item, want)
	}

	// A model past the day's limit is counted under "other", estimates too.
	if _, err := f.pool.Exec(ctx, `INSERT INTO outbound_ai_usage_daily (integration_id, usage_date, caller, model, requests)
		SELECT $1, (now() AT TIME ZONE 'UTC')::date, 'runs', 'model-' || n, 1 FROM generate_series(1, $2::int) n`, f.offer.ID, api.OutboundAIUsageModelsPerDay); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.RecordAIUsageAlerts(ctx, AIUsageRecord{IntegrationID: f.offer.ID, Caller: f.app.ID, Outcome: AIUsageOutcomeUnknown,
		Estimate: api.OutboundAIEstimateNoAnswer, CostMillicents: 7, Usage: AIUsage{Model: "one-more"}}); err != nil {
		t.Fatal(err)
	}
	usage, err = f.store.GetOutboundAIUsage(ctx, f.account.ID, f.offer.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(usage.Items, func(item state.OutboundAIUsageItem) bool { return item.Model == aiUsageOverflowModel })
	if i < 0 || !slices.Equal(usage.Items[i].Estimates, []api.OutboundAIUsageEstimate{{Reason: api.OutboundAIEstimateNoAnswer, Requests: 1, CostMillicents: 7}}) {
		t.Fatalf("overflow row %d in %+v", i, usage.Items)
	}

	if _, err := f.pool.Exec(ctx, `UPDATE outbound_ai_usage_estimates_daily SET usage_date = usage_date - $2::int WHERE integration_id = $1`,
		f.offer.ID, api.OutboundAIUsageRetentionDays+1); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.PruneAIUsage(ctx); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM outbound_ai_usage_estimates_daily WHERE integration_id = $1`, f.offer.ID).Scan(&left); err != nil || left != 0 {
		t.Fatalf("%d old estimates left, %v", left, err)
	}
}

func TestPostgresLoggedCallKeepsItsEstimate(t *testing.T) {
	f := newAIPreviewFixture(t, okChatCompletion, state.OutboundAIPolicy{})
	ctx := context.Background()
	backend, err := NewPostgresBackend(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	for _, record := range []AIUsageRecord{
		{Outcome: AIUsageOutcomeUnknown, Estimate: api.OutboundAIEstimateRunTime, CostMillicents: 4, Usage: AIUsage{Model: "cut", OutputTokens: 500}},
		{Outcome: AIUsageOutcomeKnown, CostMillicents: 2, Usage: AIUsage{Model: "whole", OutputTokens: 5}},
	} {
		record.IntegrationID, record.Caller = f.offer.ID, f.app.ID
		record.Log = &AIRequestLog{Status: 200, DurationMS: 10, Attempts: 1}
		if _, err := backend.RecordAIUsageAlerts(ctx, record); err != nil {
			t.Fatal(err)
		}
	}
	log, err := f.store.ListOutboundAIRequestLog(ctx, f.account.ID, f.offer.ID, nil, 10)
	if err != nil || len(log) != 2 {
		t.Fatalf("log = %+v, %v", log, err)
	}
	for _, entry := range log {
		want := map[string]string{"cut": api.OutboundAIEstimateRunTime}[entry.Model]
		if entry.UsageEstimate != want {
			t.Fatalf("call to %s is estimated by %q, want %q", entry.Model, entry.UsageEstimate, want)
		}
	}
	if _, err := f.pool.Exec(ctx, `UPDATE outbound_ai_request_log SET usage_estimate = 'guess' WHERE model = 'cut'`); err == nil {
		t.Fatal("a reason nobody defined was stored")
	}
}
