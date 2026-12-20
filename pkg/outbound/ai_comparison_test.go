package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261217151500 covers the dark launch and scored sample threshold.
func TestComparisonDarkAndCoverage(t *testing.T) {
	if platformflags.NewSet(nil).Snapshot().GloballyEnabled(platformflags.AIGatewayModelComparisons) {
		t.Fatal("comparison gate is on by default")
	}
	var items []AIEvaluationItem
	for i := range 20 {
		v := api.OutboundAIEvaluationItemWin
		if i < 8 {
			v = api.OutboundAIEvaluationItemJudgeError
		} else if i < 12 {
			v = api.OutboundAIEvaluationItemLoss
		}
		items = append(items, AIEvaluationItem{Verdict: v})
	}
	b := &PostgresBackend{ComparisonEnabled: func(id string, _ api.Plan) bool { return id == "pilot" }}
	v, code := b.evaluationDecision(t.Context(), "ordinary", items, 20, "")
	if !v.Pass || code != "" {
		t.Fatalf("legacy changed %+v %s", v, code)
	}
	v, code = b.evaluationDecision(t.Context(), "pilot", items, 20, "")
	if v.Pass || code != "outbound_ai_evaluation_inconclusive" {
		t.Fatalf("insufficient coverage %+v %s", v, code)
	}
	for i := range 4 {
		items[i].Verdict = api.OutboundAIEvaluationItemTie
	}
	items[8].Verdict = api.OutboundAIEvaluationItemCandidateError
	v, code = b.evaluationDecision(t.Context(), "pilot", items, 20, "")
	if v.Pass || code != "" || v.CandidateErrors != 1 {
		t.Fatalf("4/16 did not fail %+v %s", v, code)
	}
	v, code = b.evaluationDecision(t.Context(), "pilot", items, 25, "")
	if !v.Pass || code != "" {
		t.Fatal("25% loss should pass at the boundary")
	}
}
func TestComparisonTextOnly(t *testing.T) {
	for path, body := range map[string]string{
		"/v1/messages":                           `{"system":"math","messages":[{"role":"user","content":[{"type":"text","text":"one"}]}]}`,
		"/v1/chat/completions":                   `{"messages":[{"role":"user","content":"one"}]}`,
		"/v1/responses":                          `{"input":"one"}`,
		"/v1beta/models/example:generateContent": `{"contents":[{"parts":[{"text":"one"}]}]}`,
	} {
		turns, reason := ComparisonMessages(path, []byte(body))
		if reason != "" || len(turns) == 0 || turns[len(turns)-1].Content != "one" {
			t.Errorf("%s: %+v %q", path, turns, reason)
		}
	}
	for _, body := range []string{`{"messages":[{"role":"user","content":"hello"}],"tools":[{}]}`, `{"messages":[{"role":"user","content":[{"type":"image"}]}]}`, `{"messages":[{"role":"tool","content":"ok"}]}`} {
		if _, reason := ComparisonMessages("/v1/messages", []byte(body)); reason == "" {
			t.Fatalf("accepted %s", body)
		}
	}
	// Development credentials share the text rules but not the comparison
	// text cap: their own body limit (32 KiB) bounds them.
	long := `{"messages":[{"role":"user","content":"` + strings.Repeat("a", 12<<10) + `"}]}`
	if _, reason := ComparisonMessages("/v1/chat/completions", []byte(long)); reason != "too_large" {
		t.Fatalf("comparison text cap: %q", reason)
	}
	if turns, reason := textMessages("/v1/chat/completions", []byte(long), 0); reason != "" || len(turns) != 1 {
		t.Fatalf("development text rejected: %q", reason)
	}
	r := api.AIComparisonRequest{Expected: map[string]json.RawMessage{"total": []byte("42")}}
	if !*comparisonValid(`{"total":42}`, r) || *comparisonValid(`{"total":41}`, r) || *comparisonValid("hello", r) {
		t.Fatal("invalid assertion result")
	}
}
func TestComparisonCanary(t *testing.T) {
	cost, flags := 20, 2
	j := AIRouteCanaryJudgement{MinCalls: 50, MaxCostIncreasePercent: &cost, MaxFlaggedRateIncrease: &flags,
		Baseline: AIRouteTargetCounts{Calls: 49, CostMillicents: 1000}, Canary: AIRouteTargetCounts{Calls: 50, CostMillicents: 1300}}
	if j.rollbackReason() != "" {
		t.Fatal("need both sides")
	}
	j.Baseline.Calls = 50
	if j.rollbackReason() != "cost_per_call" {
		t.Fatal("cost")
	}
	j.Canary.CostMillicents = 1200
	if j.rollbackReason() != "" {
		t.Fatal("boundary")
	}
	j.Canary.FlaggedCalls = 2
	if j.rollbackReason() != "flagged_rate" {
		t.Fatal("quality")
	}
	j.Canary.FlaggedCalls = 1
	j.Canary.CostMillicents = 50
	j.Baseline.CostMillicents = 0
	if j.rollbackReason() != "" {
		t.Fatal("absolute floor")
	}
}

// The cost and flagged-rate margins wait for the baseline's minimum; the
// error-rate and latency checks must not.
func TestComparisonCanaryBaselineMinimumKeepsErrorRollback(t *testing.T) {
	cost := 20
	j := AIRouteCanaryJudgement{MinCalls: 50, MaxErrorRateIncrease: 10, MaxCostIncreasePercent: &cost,
		Baseline: AIRouteTargetCounts{Calls: 40}, Canary: AIRouteTargetCounts{Calls: 50, Errors: 50}}
	if got := j.rollbackReason(); got != api.OutboundAIRouteCanaryReasonErrorRate {
		t.Fatalf("a failing canary with a thin baseline got %q, want error_rate", got)
	}
}

// Cost per call is compared exactly in integers, including totals whose
// products overflow int64.
func TestCostPerCallIncreasedExact(t *testing.T) {
	for _, tc := range []struct {
		name           string
		baseline, next AIRouteTargetCounts
		pct            int64
		want           bool
	}{
		{"half a millicent is under the floor", AIRouteTargetCounts{Calls: 2, CostMillicents: 40}, AIRouteTargetCounts{Calls: 2, CostMillicents: 41}, 1, false},
		{"exactly the margin is not over it", AIRouteTargetCounts{Calls: 3, CostMillicents: 300}, AIRouteTargetCounts{Calls: 3, CostMillicents: 360}, 20, false},
		{"one millicent over the margin", AIRouteTargetCounts{Calls: 3, CostMillicents: 300}, AIRouteTargetCounts{Calls: 3, CostMillicents: 363}, 20, true},
		{"huge totals", AIRouteTargetCounts{Calls: 1 << 40, CostMillicents: 1 << 61}, AIRouteTargetCounts{Calls: 1 << 40, CostMillicents: 1<<62 - 1}, 50, true},
	} {
		if got := costPerCallIncreased(tc.baseline, tc.next, tc.pct); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
func comparisonProvider(calls *atomic.Int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		text := "result"
		if req.Model == "gpt-judge" {
			text = `{"winner":"tie"}`
		}
		b, _ := json.Marshal(text)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"model":%q,"choices":[{"message":{"role":"assistant","content":%s}}],"usage":{"prompt_tokens":4,"completion_tokens":2}}`, req.Model, b)
	}
}
func sampleComparison(first, second string) api.AIComparisonJob {
	target := func(id, model string) api.AIComparisonTarget {
		return api.AIComparisonTarget{IntegrationID: id, Provider: "openai", Model: model}
	}
	return api.AIComparisonJob{Request: api.AIComparisonRequest{Budget: 100000, MaxLossRate: 20}, Plan: api.AIComparison{Target: 2, Baseline: target(first, "gpt-first"), Candidate: target(second, "gpt-next"), Judge: target(first, "gpt-judge")}, Cases: []api.AIComparisonCase{{ID: "fixture", Messages: []api.AIComparisonMessage{{Role: "user", Content: "question"}}}}}
}
func comparisonFlags() *platformflags.Set {
	on := platformflags.Definition{Enabled: true, Default: true}
	return platformflags.NewSet(map[string]platformflags.Definition{platformflags.AIGateway: on, platformflags.AIGatewayModelComparisons: on})
}
func TestComparisonBudgetAndProviders(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewTLSServer(comparisonProvider(&calls))
	defer provider.Close()
	h, _ := phase9Handler(t, provider.Client(), phase9Integration(t, "first", provider.URL, "openai", "account"), phase9Integration(t, "next", provider.URL, "openai", "account"))
	job := sampleComparison("first", "next")
	run := func() api.AIComparison {
		out := job.Plan
		h.compareCases(t.Context(), "account", job, &out)
		return out
	}
	if got := run(); calls.Load() != 0 || got.Reason != "target_unavailable" {
		t.Fatalf("disabled %+v", got)
	}
	h.AIGatewayFlags = comparisonFlags()
	job.Request.Budget = 1
	if got := run(); calls.Load() != 0 || got.Reason != "test_budget" {
		t.Fatalf("budget %+v calls %d", got, calls.Load())
	}
	job.Request.Budget = 100000
	if got := run(); calls.Load() != 3 || got.Verdict != "pass" || got.Spent == 0 || len(got.Pairs) != 1 {
		t.Fatalf("paid run %+v calls %d", got, calls.Load())
	}
	job.Cases[0].Recorded = &api.AIComparisonAnswer{Text: "recorded"}
	job.Request.RequireJSON = true
	if got := run(); calls.Load() != 4 || got.Verdict != "fail" {
		t.Fatalf("recorded %+v calls %d", got, calls.Load())
	}
}
func TestPostgresComparison(t *testing.T) {
	var calls atomic.Int32
	f := newAIPreviewFixture(t, comparisonProvider(&calls), state.OutboundAIPolicy{RequestLogEnabled: true, RequestLogContent: true})
	second := f.secondAIIntegration(api.OutboundAIProviderOpenAI)
	ctx := context.Background()
	b, err := NewPostgresBackend(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	route, err := f.store.CreateOutboundAIRoute(ctx, state.OutboundAIRoute{ID: uuid.NewString(), AccountID: f.account.ID, Name: "compare",
		Targets: []state.OutboundAIRouteTarget{{IntegrationID: f.offer.ID, Model: "gpt-first"}, {IntegrationID: second.ID, Model: "gpt-next"}}})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{f.offer.ID, second.ID} {
		if err := f.store.SetOutboundAIPrices(ctx, f.account.ID, id, []api.OutboundAIPriceEntry{{ModelPrefix: "gpt", InputMillicentsPerMTok: 1_000_000, OutputMillicentsPerMTok: 2_000_000}}); err != nil {
			t.Fatal(err)
		}
	}
	h := f.handler(nil, b)
	h.AIGatewayFlags = comparisonFlags()
	// Settlement and canary judgement read the plan with their own rows.
	var seenPlan atomic.Value
	b.ComparisonEnabled = func(id string, plan api.Plan) bool {
		if id == f.account.ID {
			seenPlan.Store(plan)
		}
		return id == f.account.ID
	}
	job := sampleComparison(f.offer.ID, second.ID)
	job.Plan.Quote = "approved"
	run, err := f.store.QueueComparison(ctx, f.account.ID, route.ID, job)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := f.store.QueueComparison(ctx, f.account.ID, route.ID, job)
	if err != nil || retry != run {
		t.Fatalf("double approval created another run %s %v", retry, err)
	}
	if err = b.processComparison(ctx, h); err != nil {
		t.Fatal(err)
	}
	result, _, err := f.store.GetComparison(ctx, f.account.ID, route.ID, run)
	if err != nil || result.Verdict != "pass" || calls.Load() != 3 {
		t.Fatalf("%v %+v calls %d", err, result, calls.Load())
	}
	if _, _, err := f.store.GetComparison(ctx, uuid.NewString(), route.ID, run); err == nil {
		t.Fatal("other account read result")
	}
	trial := state.OutboundAIRouteCanary{ComparisonID: run, Position: 2, Percent: 5, MinCalls: 10, WindowMinutes: 30}
	if _, err := f.store.SetOutboundAIRouteCanary(ctx, f.account.ID, route.ID, trial); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.SetOutboundAIRouteCanary(ctx, f.account.ID, route.ID, trial); !errors.Is(err, state.ErrComparisonChanged) {
		t.Fatalf("replaced existing canary: %v", err)
	}
	if err := f.store.DeleteOutboundAIRouteCanary(ctx, f.account.ID, route.ID); err != nil {
		t.Fatal(err)
	}
	// An app sharing the integration can only select captures of the exact workload.
	content := &AIRequestContent{RequestPath: "/v1/chat/completions", Request: []byte(`{"messages":[{"role":"user","content":"hi"}]}`),
		Response: []byte(`{"choices":[{"message":{"content":"ok"}}]}`), ResponseContentType: "application/json"}
	for _, tag := range []string{"extract", "summarize"} {
		if err := b.RecordAIUsage(ctx, AIUsageRecord{IntegrationID: f.offer.ID, Caller: f.app.ID, Tags: []string{"feature=" + tag}, Outcome: AIUsageOutcomeKnown,
			Usage: AIUsage{Model: "gpt-first", Known: true, InputTokens: 10, OutputTokens: 2}, Log: &AIRequestLog{RouteID: route.ID, Status: 200, DurationMS: 40, Attempts: 1, Content: content}}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		route, model, app, feature string
		want                       int
	}{
		{route.ID, "gpt-first", f.app.ID, "extract", 1}, {route.ID, "gpt-first", f.app.ID, "", 2},
		{uuid.NewString(), "gpt-first", f.app.ID, "", 0}, {route.ID, "gpt-next", f.app.ID, "", 0},
		{route.ID, "gpt-first", uuid.NewString(), "", 0}, {route.ID, "gpt-first", f.app.ID, "other", 0},
	} {
		captures, err := f.store.ComparisonCaptures(ctx, f.account.ID, tc.route, f.offer.ID, tc.model, tc.app, tc.feature)
		if err != nil || len(captures) != tc.want || (tc.want > 0 && len(captures[0].Request) == 0) {
			t.Fatalf("selection %+v got %d, %v", tc, len(captures), err)
		}
	}
	// A queue can delay a run: a result stays valid for its own window
	// after it finishes, however long ago it was approved.
	if _, err := f.pool.Exec(ctx, `UPDATE outbound_ai_comparisons SET created_at=now()-interval '45 minutes' WHERE id=$1`, run); err != nil {
		t.Fatal(err)
	}
	if _, err := b.PruneAIUsage(ctx); err != nil {
		t.Fatal(err)
	}
	if result, _, err := f.store.GetComparison(ctx, f.account.ID, route.ID, run); err != nil || result.Verdict != "pass" {
		t.Fatalf("late-finished result expired early: %+v %v", result, err)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE outbound_ai_comparisons SET updated_at=now()-interval '31 minutes' WHERE id=$1`, run); err != nil {
		t.Fatal(err)
	}
	if _, err := b.PruneAIUsage(ctx); err != nil {
		t.Fatal(err)
	}
	var scrubbed bool
	if err := f.pool.QueryRow(ctx, `SELECT request IS NULL AND result IS NULL FROM outbound_ai_comparisons WHERE id=$1`, run).Scan(&scrubbed); err != nil || !scrubbed {
		t.Fatalf("daily limit record or expiry %t %v", scrubbed, err)
	}
	if _, _, err := f.store.GetComparison(ctx, f.account.ID, route.ID, run); err == nil {
		t.Fatal("expired result visible")
	}
	if _, err := f.store.SetOutboundAIRouteCanary(ctx, f.account.ID, route.ID, trial); !errors.Is(err, state.ErrComparisonChanged) {
		t.Fatalf("expired run started canary: %v", err)
	}
	threshold := 10
	_, err = f.store.SetOutboundAIRouteCanary(ctx, f.account.ID, route.ID, state.OutboundAIRouteCanary{Position: 2, Percent: 5, MinCalls: 10, WindowMinutes: 30, MaxFlaggedRateIncrease: &threshold})
	if err != nil {
		t.Fatal(err)
	}
	for range 10 {
		for pos := 1; pos <= 2; pos++ {
			record := routeAttemptSettlement(f, route.ID, pos, false)
			if pos == 2 {
				record.QualityFlags = []string{AIQualityTruncated}
			}
			if _, err := b.RecordAIUsageAlerts(ctx, record); err != nil {
				t.Fatal(err)
			}
		}
	}
	if plan, _ := seenPlan.Load().(api.Plan); plan != f.account.Plan {
		t.Fatalf("flag decided for plan %q, account is %q", plan, f.account.Plan)
	}
	eval := AIRouteCanaryEvaluator{Store: b}
	if n, err := eval.EvaluateOnce(ctx); err != nil || n != 1 {
		t.Fatalf("rollback %d %v", n, err)
	}
	status, err := f.store.OutboundAIRouteCanaryStatus(ctx, f.account.ID, route.ID)
	if err != nil || status.Canary.Reason != "flagged_rate" || status.CanaryStats.FlaggedCalls != 10 {
		t.Fatalf("status %+v %v", status, err)
	}
}
