package outbound

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261223220000 — a schedule judges each captured call once, skips
// when there is nothing to judge or no room, and pauses rather than spend on
// a target or judge it was not set for.
func TestPostgresAIEvaluationSchedule(t *testing.T) {
	f := newAIPreviewFixture(t, okChatCompletion, state.OutboundAIPolicy{RequestLogEnabled: true, RequestLogContent: true})
	ctx := context.Background()
	backend, err := NewPostgresBackend(f.pool)
	if err != nil {
		t.Fatal(err)
	}
	candidate, judge := f.secondAIIntegration(api.OutboundAIProviderOpenAI), f.secondAIIntegration(api.OutboundAIProviderOpenAI)
	targets := []state.OutboundAIRouteTarget{{IntegrationID: f.offer.ID}, {IntegrationID: candidate.ID, Model: "gpt-new"}}
	route, err := f.store.CreateOutboundAIRoute(ctx, state.OutboundAIRoute{ID: uuid.NewString(), AccountID: f.account.ID, Name: "chat", Targets: targets})
	if err != nil {
		t.Fatal(err)
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := f.pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	capture := func(text string) {
		t.Helper()
		if err := backend.RecordAIUsage(ctx, AIUsageRecord{IntegrationID: f.offer.ID, Caller: f.app.ID, Outcome: AIUsageOutcomeKnown,
			Usage: AIUsage{Model: "gpt-4o", Known: true, InputTokens: 10, OutputTokens: 2}, CostMillicents: 4,
			Log: &AIRequestLog{Status: http.StatusOK, DurationMS: 40, Attempts: 1, Content: &AIRequestContent{RequestPath: "/v1/chat/completions",
				Request:  []byte(`{"model":"gpt-4o","messages":[{"role":"user","content":"` + text + `"}]}`),
				Response: []byte(`{"choices":[{"message":{"content":"answer"}}]}`), ResponseContentType: "application/json"}}}); err != nil {
			t.Fatal(err)
		}
	}
	want := state.OutboundAIEvaluationSchedule{AccountID: f.account.ID, RouteID: route.ID, Position: 2, JudgeIntegrationID: judge.ID,
		JudgeModel: "judge", SampleSize: api.OutboundAIEvaluationSampleMax, MaxLossRate: 20, EveryHours: 24}
	for name, change := range map[string]func(*state.OutboundAIEvaluationSchedule){
		"position": func(s *state.OutboundAIEvaluationSchedule) { s.Position = 3 },
		"judge":    func(s *state.OutboundAIEvaluationSchedule) { s.JudgeIntegrationID = uuid.NewString() },
	} {
		bad := want
		change(&bad)
		if _, err := f.store.PutOutboundAIEvaluationSchedule(ctx, bad); !errors.Is(err, state.ErrInvalidArgument) {
			t.Errorf("a wrong %s = %v", name, err)
		}
	}
	foreign := want
	foreign.AccountID = uuid.NewString()
	if _, err := f.store.PutOutboundAIEvaluationSchedule(ctx, foreign); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("another account's route = %v", err)
	}
	put := func() state.OutboundAIEvaluationSchedule {
		t.Helper()
		saved, err := f.store.PutOutboundAIEvaluationSchedule(ctx, want)
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}
	read := func() state.OutboundAIEvaluationSchedule {
		t.Helper()
		list, err := f.store.ListOutboundAIEvaluationSchedules(ctx, f.account.ID, route.ID)
		if err != nil || len(list) != 1 {
			t.Fatalf("list = %+v, %v", list, err)
		}
		return list[0]
	}
	due := func() { t.Helper(); exec(`UPDATE outbound_ai_evaluation_schedules SET next_run_at = now()`) }
	run := func(paused, skipped string) AIEvaluationScheduleRun {
		t.Helper()
		got, ok, err := backend.RunDueAIEvaluationSchedule(ctx)
		if err != nil || !ok || got.PausedReason != paused || got.SkipReason != skipped || (got.EvaluationID != "") != (paused == "" && skipped == "") {
			t.Fatalf("run = %+v, %v, %v; want paused %q skipped %q", got, ok, err, paused, skipped)
		}
		if _, again, err := backend.RunDueAIEvaluationSchedule(ctx); again || err != nil {
			t.Fatalf("the same run was due twice: %v, %v", again, err)
		}
		return got
	}
	claim := func(id string, samples int) AIEvaluationJob {
		t.Helper()
		job, ok, err := backend.ClaimAIEvaluation(ctx)
		if err != nil || !ok || job.ID != id || len(job.Samples) != samples {
			t.Fatalf("claim = %s with %d samples, %v, %v; want %s with %d", job.ID, len(job.Samples), ok, err, id, samples)
		}
		return job
	}
	finish := func(job AIEvaluationJob) {
		t.Helper()
		items := make([]AIEvaluationItem, len(job.Samples))
		for i, sample := range job.Samples {
			items[i] = AIEvaluationItem{LogID: sample.LogID, Verdict: api.OutboundAIEvaluationItemTie, CandidateStatus: 200}
		}
		if _, err := backend.FinishAIEvaluation(ctx, job, items, ""); err != nil {
			t.Fatal(err)
		}
	}

	put()
	run("", api.OutboundAIEvaluationSkipNoNewCalls)
	if got := read(); got.SkipReason != api.OutboundAIEvaluationSkipNoNewCalls || got.LastRunAt != nil || time.Until(got.NextRunAt) < 23*time.Hour {
		t.Fatalf("after a skip = %+v", got)
	}
	// More calls than the old bound of 50 are judged and stored.
	for range 60 {
		capture("first")
	}
	due()
	first := run("", "")
	capture("after the run started")
	job := claim(first.EvaluationID, 60)
	due()
	run("", api.OutboundAIEvaluationSkipRunning)
	finish(job)
	if stored, err := f.store.GetOutboundAIEvaluation(ctx, f.account.ID, first.EvaluationID); err != nil || stored.Samples != 60 || len(stored.Items) != 60 ||
		stored.State != api.OutboundAIEvaluationDone || stored.Canary != nil {
		t.Fatalf("stored = %+v, %v", stored, err)
	}
	due()
	second := run("", "")
	if got := read(); got.LastEvaluationID != second.EvaluationID || got.LastRunAt == nil || got.SkipReason != "" {
		t.Fatalf("after a run = %+v", got)
	}
	// Somebody's own evaluation goes first, and may judge every call.
	asked, err := f.store.CreateOutboundAIEvaluation(ctx, state.OutboundAIEvaluation{AccountID: f.account.ID, RouteID: route.ID,
		Position: 2, JudgeIntegrationID: judge.ID, JudgeModel: "judge", SampleSize: 200, MaxLossRate: 20})
	if err != nil {
		t.Fatal(err)
	}
	finish(claim(asked.ID, 61))
	finish(claim(second.EvaluationID, 1))
	due()
	run("", api.OutboundAIEvaluationSkipNoNewCalls)

	// Setting the same schedule again does not run it again; a sooner
	// interval brings the next run forward.
	before := read().NextRunAt
	if got := put(); !got.NextRunAt.Equal(before) || got.SkipReason != "" {
		t.Fatalf("the same schedule moved its run from %s to %s", before, got.NextRunAt)
	}
	want.EveryHours = 6
	if got := put(); time.Until(got.NextRunAt) > 6*time.Hour || time.Until(got.NextRunAt) < 5*time.Hour {
		t.Fatalf("a shorter interval = %s", got.NextRunAt)
	}

	capture("third")
	exec(`UPDATE accounts SET status = 'suspended' WHERE id = $1`, f.account.ID)
	due()
	run("", api.OutboundAIEvaluationSkipUnavailable)
	exec(`UPDATE accounts SET status = 'active' WHERE id = $1`, f.account.ID)
	exec(`INSERT INTO outbound_ai_evaluations (id, account_id, route_id, position, judge_integration_id, judge_model, sample_size, max_loss_rate, state, error_code)
		SELECT gen_random_uuid(), $1, $2, 2, $3, 'judge', 1, 0, 'failed', 'x' FROM generate_series(1, $4::int)`,
		f.account.ID, route.ID, judge.ID, api.OutboundAIEvaluationsPerDay)
	due()
	run("", api.OutboundAIEvaluationSkipDailyLimit)
	exec(`DELETE FROM outbound_ai_evaluations WHERE error_code = 'x'`)

	// A failed run's calls are judged by the next one.
	due()
	failed := run("", "")
	if _, err := backend.FinishAIEvaluation(ctx, claim(failed.EvaluationID, 1), nil, "outbound_ai_evaluation_judge_failed"); err != nil {
		t.Fatal(err)
	}
	due()
	finish(claim(run("", "").EvaluationID, 1))
	due()
	run("", api.OutboundAIEvaluationSkipNoNewCalls)

	// Another model at the position, or a disabled judge, pauses it.
	exec(`UPDATE outbound_integrations SET enabled = false WHERE id = $1`, judge.ID)
	due()
	run(api.OutboundAIEvaluationPausedJudgeUnavailable, "")
	due()
	if _, ok, err := backend.RunDueAIEvaluationSchedule(ctx); ok || err != nil {
		t.Fatalf("a paused schedule ran: %v, %v", ok, err)
	}
	exec(`UPDATE outbound_integrations SET enabled = true WHERE id = $1`, judge.ID)
	put()
	capture("fourth")
	due()
	queued := run("", "")
	targets[1].Model = "gpt-other"
	if err := f.store.SetOutboundAIRouteTargets(ctx, f.account.ID, route.ID, targets, state.OutboundAIRouteRouting{}); err != nil {
		t.Fatal(err)
	}
	// A run queued for the old model does not spend on the new one.
	if job, ok, err := backend.ClaimAIEvaluation(ctx); ok || err != nil {
		t.Fatalf("claimed %s for a changed target: %v", job.ID, err)
	}
	if stored, err := f.store.GetOutboundAIEvaluation(ctx, f.account.ID, queued.EvaluationID); err != nil ||
		stored.State != api.OutboundAIEvaluationFailed || stored.ErrorCode != "outbound_ai_evaluation_target_changed" {
		t.Fatalf("queued for a changed target = %+v, %v", stored, err)
	}
	due()
	run(api.OutboundAIEvaluationPausedTargetChanged, "")
	if got := put(); got.PausedReason != "" || got.Candidate.Model != "gpt-other" || got.LastRunAt != nil || time.Until(got.NextRunAt) > time.Minute {
		t.Fatalf("set again = %+v", got)
	}
	if err := f.store.DeleteOutboundAIEvaluationSchedule(ctx, uuid.NewString(), route.ID, 2); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("another account's delete = %v", err)
	}
	if err := f.store.DeleteOutboundAIEvaluationSchedule(ctx, f.account.ID, route.ID, 2); err != nil {
		t.Fatal(err)
	}
	if err := f.store.DeleteOutboundAIEvaluationSchedule(ctx, f.account.ID, route.ID, 2); !errors.Is(err, state.ErrNotFound) {
		t.Fatalf("a second delete = %v", err)
	}
	if _, ok, err := backend.RunDueAIEvaluationSchedule(ctx); ok || err != nil {
		t.Fatalf("a deleted schedule ran: %v, %v", ok, err)
	}
}
