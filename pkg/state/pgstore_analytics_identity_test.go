//go:build !no_pg

package state_test

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261220100138 §1–§2 on Postgres: link rules, resolution in every
// subject primitive and the event series, no resolution for exposure
// subjects, and link expiry with the plan's retention.
func TestPg_AnalyticsSubjectLinks(t *testing.T) {
	f := newFlagExperimentPgFixture(t, "identity-pg")
	s, ctx := f.s, f.ctx
	a := f.tenant("a")
	now := time.Now().UTC().Truncate(time.Second)
	h := time.Hour
	scope := state.FeatureFlagScope{AccountID: f.acct, ProjectID: f.project, EnvironmentID: f.env}
	hash := func(v string) []byte { return state.AnalyticsSubjectHash(f.env, v) }
	ev := func(name string, ago time.Duration, subject string, flags map[string]string) state.FlagConversionEvent {
		return state.FlagConversionEvent{CustomerID: a, Name: name, At: now.Add(-ago), Subject: subject, Flags: flags}
	}
	if _, err := s.IngestFlagEvents(ctx, state.FlagEventIngest{Scope: scope, Quota: 1000, MaxNames: 10, Now: now, Analytics: true, MaxPropertyKeys: 10,
		Events: []state.FlagConversionEvent{
			ev("landing", 6*h, "anon-1", map[string]string{"hero": "b"}),
			ev("signup", 5*h, "user-1", nil),
			ev("landing", 4*h, "anon-2", nil),
			ev("return", 1*h, "anon-1", nil),
		}}); err != nil {
		t.Fatal(err)
	}
	link := func(source string, max int, pairs ...[2]string) state.AnalyticsLinkResult {
		t.Helper()
		links := make([]state.AnalyticsSubjectLink, 0, len(pairs))
		for _, p := range pairs {
			links = append(links, state.AnalyticsSubjectLink{AnonymousHash: hash(p[0]), SubjectHash: hash(p[1]), Source: source, At: now})
		}
		res, err := s.LinkAnalyticsSubjects(ctx, f.env, links, max)
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	if got := link(state.AnalyticsSourceBrowser, 100, [2]string{"anon-1", "user-1"}, [2]string{"anon-1", "user-2"},
		[2]string{"user-1", "user-3"}, [2]string{"x", "anon-1"}); got != (state.AnalyticsLinkResult{Linked: 1, Conflict: 3}) {
		t.Fatalf("browser links = %+v", got)
	}
	if got := link(state.AnalyticsSourceServer, 1, [2]string{"anon-2", "user-1"}); got.Limit != 1 {
		t.Fatalf("bounded link = %+v; want limit", got)
	}

	match := state.AnalyticsMatch{EnvironmentID: f.env, Name: "landing", From: now.Add(-24 * h), Until: now}
	entries, err := s.AnalyticsEntries(ctx, match, state.AnalyticsUnitSubject, 10)
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries = %+v, %v; want user-1 (via anon-1) and anon-2", entries, err)
	}
	var user state.AnalyticsUnitRef
	for _, e := range entries {
		if string(e.Unit.SubjectHash) == string(hash("user-1")) {
			user = e.Unit
		}
	}
	if user.SubjectHash == nil {
		t.Fatalf("entries = %+v; want anon-1's landing under user-1", entries)
	}
	steps := []state.AnalyticsStep{{Unit: user, After: now.Add(-7 * h), Deadline: now}}
	signup := state.AnalyticsMatch{EnvironmentID: f.env, Name: "signup"}
	if next, err := s.AnalyticsNextSteps(ctx, signup, state.AnalyticsUnitSubject, steps); err != nil || len(next) != 1 {
		t.Fatalf("resolved next steps = %v, %v", next, err)
	}
	ret := state.AnalyticsMatch{EnvironmentID: f.env, Name: "return"}
	if next, err := s.AnalyticsNextSteps(ctx, ret, state.AnalyticsUnitSubject, steps); err != nil || len(next) != 1 {
		t.Fatalf("resolved next steps through anon-1 = %v, %v", next, err)
	}
	if next, err := s.AnalyticsNextSteps(ctx, ret, state.AnalyticsUnitExposureSubject, steps); err != nil || len(next) != 0 {
		t.Fatalf("exposure next steps = %v, %v; want none", next, err)
	}
	flags, err := s.AnalyticsUnitFlags(ctx, f.env, state.AnalyticsUnitSubject, "hero", []state.AnalyticsUnitRef{user}, now.Add(-24*h), now)
	if err != nil || flags[user.Key()] != "b" {
		t.Fatalf("unit flags = %v, %v; want anon-1's decision", flags, err)
	}
	returns, err := s.AnalyticsReturns(ctx, ret, state.AnalyticsUnitSubject,
		[]state.AnalyticsCohortUnit{{Unit: user, FirstAt: now.Add(-6 * h), Cohort: now.Add(-6 * h)}}, h, 12)
	if err != nil || len(returns) != 1 || returns[0].Units != 1 {
		t.Fatalf("returns = %+v, %v", returns, err)
	}
	rows, err := s.AnalyticsEventSeries(ctx, state.AnalyticsSeriesQuery{AnalyticsMatch: state.AnalyticsMatch{EnvironmentID: f.env, Name: "landing",
		From: now.Add(-24 * h), Until: now}, Bucket: 24 * h, Unit: state.AnalyticsUnitSubject})
	var units int64
	for _, r := range rows {
		units += r.Units
	}
	if err != nil || units != 2 {
		t.Fatalf("series = %+v, %v; want 2 units", rows, err)
	}

	if _, err := f.pool.Exec(ctx, `UPDATE analytics_subject_links SET linked_at = now() - interval '400 days' WHERE environment_id = $1`, f.env); err != nil {
		t.Fatal(err)
	}
	acct, err := s.AccountByID(ctx, f.acct)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SweepAnalyticsEvents(ctx, now, map[string]int{string(acct.Plan): 30}, 100, 10); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM analytics_subject_links WHERE environment_id = $1`, f.env).Scan(&left); err != nil || left != 0 {
		t.Fatalf("links after sweep = %d, %v; want expired", left, err)
	}
}
