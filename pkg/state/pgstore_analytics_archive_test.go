//go:build !no_pg

package state_test

import (
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR 20261208165344 §2–§3: days before the hot window of a cold-tier plan
// are candidates until their raw rows are gone; recording one summarizes it
// per event; archived days expire with their plan's retention.
func TestPg_AnalyticsArchiveBookkeeping(t *testing.T) {
	f := newFlagExperimentPgFixture(t, "archive-pg")
	s, ctx := f.s, f.ctx
	a, b := f.tenant("a"), f.tenant("b")
	now := time.Now().UTC().Truncate(time.Second)
	old := state.AnalyticsDay(now.AddDate(0, 0, -(api.AnalyticsHotDays + 10))).Add(6 * time.Hour)
	scope := state.FeatureFlagScope{AccountID: f.acct, ProjectID: f.project, EnvironmentID: f.env}
	res, err := s.IngestFlagEvents(ctx, state.FlagEventIngest{Scope: scope, Quota: 1000, MaxNames: 10, Now: now, Analytics: true, MaxPropertyKeys: 5,
		Events: []state.FlagConversionEvent{
			{CustomerID: a, Name: "signup", At: old, Subject: "user-1", Value: 5},
			{CustomerID: a, Name: "signup", At: old.Add(time.Hour), Value: 7},
			{CustomerID: b, Name: "checkout", At: old.Add(2 * time.Hour)},
			{CustomerID: b, Name: "signup", At: now.Add(-time.Hour)},
		}})
	if err != nil || res.Accepted != 4 {
		t.Fatalf("ingest = %+v, %v", res, err)
	}
	acct, err := s.AccountByID(ctx, f.acct)
	if err != nil {
		t.Fatal(err)
	}
	plan := string(acct.Plan)
	hot := api.AnalyticsHotStart(now)
	day := state.AnalyticsDay(old)

	if oldest, ok, err := s.OldestAnalyticsEventBefore(ctx, hot); err != nil || !ok || !oldest.Equal(old) {
		t.Fatalf("oldest = %v, %v, %v; want %v", oldest, ok, err, old)
	}
	grace := now.Add(-api.AnalyticsArchiveDeleteGrace)
	next := day.AddDate(0, 0, 1)
	if got, err := s.AnalyticsArchiveCandidates(ctx, day, next, grace, []string{"other"}, 10); err != nil || len(got) != 0 {
		t.Fatalf("candidates of another plan = %+v, %v; want none", got, err)
	}
	if got, err := s.AnalyticsArchiveCandidates(ctx, next, hot, grace, []string{plan}, 10); err != nil || len(got) != 0 {
		t.Fatalf("candidates outside the window = %+v, %v; want none", got, err)
	}
	got, err := s.AnalyticsArchiveCandidates(ctx, day, next, grace, []string{plan}, 10)
	if err != nil || len(got) != 1 || got[0].EnvironmentID != f.env || got[0].AccountID != f.acct || !got[0].Day.Equal(day) {
		t.Fatalf("candidates = %+v, %v; want the old day only", got, err)
	}
	if _, ok, err := s.AnalyticsArchiveDay(ctx, f.env, day); err != nil || ok {
		t.Fatalf("archive day before record = %v, %v", ok, err)
	}
	key := "faas-analytics/" + f.acct + "/" + f.env + "/x.ndjson.gz.age"
	rec := state.AnalyticsArchivedDay{AccountID: f.acct, EnvironmentID: f.env, Day: day, ObjectKey: key}
	first, second := uuid.NewString(), uuid.NewString()
	if ok, err := s.ClaimAnalyticsArchiveDay(ctx, rec, first, now, now.Add(-time.Hour)); err != nil || !ok {
		t.Fatalf("claim = %v, %v", ok, err)
	}
	if ok, err := s.ClaimAnalyticsArchiveDay(ctx, rec, second, now, now.Add(-time.Hour)); err != nil || ok {
		t.Fatalf("claim over a live claim = %v, %v; want refused", ok, err)
	}
	if d, ok, err := s.AnalyticsArchiveDay(ctx, f.env, day); err != nil || !ok || d.Done {
		t.Fatalf("claimed day = %+v, %v, %v; want not done", d, ok, err)
	}
	if days, err := s.AnalyticsArchiveDays(ctx, f.env, day, next, now.Add(time.Hour)); err != nil || len(days) != 0 {
		t.Fatalf("archive days while claimed = %+v, %v; want none", days, err)
	}
	// A stale claim is taken over; its first holder can no longer complete.
	if ok, err := s.ClaimAnalyticsArchiveDay(ctx, rec, second, now, now.Add(time.Hour)); err != nil || !ok {
		t.Fatalf("stale takeover = %v, %v", ok, err)
	}
	done := state.AnalyticsArchiveCompletion{EnvironmentID: f.env, Day: day, ClaimID: first, Parts: 1, Events: 3, Bytes: 99, At: now}
	if ok, err := s.CompleteAnalyticsArchiveDay(ctx, done); err != nil || ok {
		t.Fatalf("complete by the old claim = %v, %v; want refused", ok, err)
	}
	done.ClaimID = second
	if ok, err := s.CompleteAnalyticsArchiveDay(ctx, done); err != nil || !ok {
		t.Fatalf("complete = %v, %v", ok, err)
	}
	if ok, err := s.ClaimAnalyticsArchiveDay(ctx, rec, uuid.NewString(), now, now.Add(time.Hour)); err != nil || ok {
		t.Fatalf("claim of a done day = %v, %v; want refused", ok, err)
	}
	if d, ok, err := s.AnalyticsArchiveDay(ctx, f.env, day); err != nil || !ok || !d.Done || d.ObjectKey != key || d.Events != 3 || d.Parts != 1 || !d.ArchivedAt.Equal(now) {
		t.Fatalf("archive day = %+v, %v, %v", d, ok, err)
	}
	series, err := s.AnalyticsDailySeries(ctx, f.env, "signup", day, next)
	if err != nil || len(series) != 1 || series[0].Events != 2 || series[0].Customers != 1 || series[0].Subjects != 1 || series[0].Values != 12 ||
		series[0].SubjectEvents != 1 || series[0].SubjectValues != 5 {
		t.Fatalf("daily signup = %+v, %v", series, err)
	}
	// A done day only comes back for its raw rows once the grace has passed;
	// a download that started before the archive still reads them.
	if got, err := s.AnalyticsArchiveCandidates(ctx, day, next, grace, []string{plan}, 10); err != nil || len(got) != 0 {
		t.Fatalf("candidates within the grace = %+v, %v; want none", got, err)
	}
	if got, err := s.AnalyticsArchiveCandidates(ctx, day, next, now.Add(time.Second), []string{plan}, 10); err != nil || len(got) != 1 {
		t.Fatalf("candidates past the grace = %+v, %v; want the day", got, err)
	}
	if days, err := s.AnalyticsArchiveDays(ctx, f.env, day, next, now); err != nil || len(days) != 0 {
		t.Fatalf("archive days for a download started before the archive = %+v, %v; want none", days, err)
	}

	// Deleting in batches leaves the hot event alone.
	var deleted int64
	for range 5 {
		n, err := s.DeleteAnalyticsEventsOfDay(ctx, f.env, day, 2)
		if err != nil {
			t.Fatal(err)
		}
		deleted += n
	}
	if deleted != 3 {
		t.Fatalf("deleted = %d; want the old day's 3", deleted)
	}
	if got, err := s.AnalyticsArchiveCandidates(ctx, day, hot, now.Add(time.Second), []string{plan}, 10); err != nil || len(got) != 0 {
		t.Fatalf("candidates after delete = %+v, %v", got, err)
	}
	if days, err := s.AnalyticsArchiveDays(ctx, f.env, day.AddDate(0, 0, -1), next, now.Add(time.Second)); err != nil || len(days) != 1 {
		t.Fatalf("archive days = %+v, %v", days, err)
	}

	retention := map[string]int{plan: 365}
	if exp, err := s.ExpiredAnalyticsArchiveDays(ctx, now, retention, []string{plan}, 10); err != nil || len(exp) != 0 {
		t.Fatalf("expired within retention = %+v, %v", exp, err)
	}
	if exp, err := s.ExpiredAnalyticsArchiveDays(ctx, now, map[string]int{plan: 30}, []string{plan}, 10); err != nil || len(exp) != 1 {
		t.Fatalf("expired past retention = %+v, %v", exp, err)
	}
	if exp, err := s.ExpiredAnalyticsArchiveDays(ctx, now, retention, nil, 10); err != nil || len(exp) != 1 {
		t.Fatalf("expired off a cold plan = %+v, %v", exp, err)
	}
	if err := s.ForgetAnalyticsArchiveDay(ctx, f.env, day); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.AnalyticsArchiveDay(ctx, f.env, day); err != nil || ok {
		t.Fatalf("archive day after forget = %v, %v", ok, err)
	}
	if series, err := s.AnalyticsDailySeries(ctx, f.env, "signup", day, next); err != nil || len(series) != 0 {
		t.Fatalf("daily after forget = %+v, %v", series, err)
	}
}
