//go:build !no_pg

package state_test

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state"
)

// ADR 20261117084505 §1–§3: raw events keep their subject hash, known
// properties and flag decisions, and answer every analytics primitive; the
// sweep removes events past their plan's retention.
func TestPg_AnalyticsEventsAndPrimitives(t *testing.T) {
	f := newFlagExperimentPgFixture(t, "insights-pg")
	s, ctx := f.s, f.ctx
	a, b := f.tenant("a"), f.tenant("b")
	now := time.Now().UTC().Truncate(time.Second)
	h := time.Hour
	scope := state.FeatureFlagScope{AccountID: f.acct, ProjectID: f.project, EnvironmentID: f.env}
	ev := func(c, name string, ago time.Duration, subject string, props, flags map[string]string) state.FlagConversionEvent {
		return state.FlagConversionEvent{CustomerID: c, Name: name, At: now.Add(-ago), Subject: subject, Properties: props, Flags: flags, Value: 10}
	}
	res, err := s.IngestFlagEvents(ctx, state.FlagEventIngest{Scope: scope, Quota: 1000, MaxNames: 10, Now: now, Analytics: true, MaxPropertyKeys: 1,
		Events: []state.FlagConversionEvent{
			ev(a, "signup", 5*h, "user-1", map[string]string{"source": "email", "zzz": "dropped"}, map[string]string{"checkout": "new"}),
			ev(a, "checkout", 4*h, "user-1", nil, nil),
			ev(b, "signup", 3*h, "", nil, nil),
			ev(b, "page_view", 6*h, "", nil, map[string]string{"checkout": "legacy"}),
		}})
	if err != nil || res.Accepted != 4 {
		t.Fatalf("ingest = %+v, %v", res, err)
	}
	match := state.AnalyticsMatch{EnvironmentID: f.env, Name: "signup", From: now.Add(-24 * h), Until: now}
	catalog, err := s.AnalyticsEventCatalog(ctx, f.env, now.Add(-5*h), now)
	if err != nil || len(catalog) != 2 || catalog[0].Name != "signup" ||
		!catalog[0].LastSeen.Equal(now.Add(-3*h)) || catalog[1].Name != "checkout" {
		t.Fatalf("catalog = %+v, %v; want only the most recent signup and checkout in range", catalog, err)
	}

	rows, err := s.AnalyticsEventSeries(ctx, state.AnalyticsSeriesQuery{AnalyticsMatch: match, Bucket: 24 * h, ByKind: "property", ByKey: "source", Unit: state.AnalyticsUnitCustomer})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]int64{}
	for _, r := range rows {
		got[r.Breakdown] += r.Events
	}
	if got["email"] != 1 || got["(none)"] != 1 {
		t.Fatalf("series by source = %+v", rows)
	}

	entries, err := s.AnalyticsEntries(ctx, match, state.AnalyticsUnitCustomer, 10)
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries = %+v, %v", entries, err)
	}
	for _, e := range entries {
		if _, ok := e.Properties["zzz"]; ok {
			t.Fatalf("entry %+v kept a property key past the environment bound", e)
		}
	}
	subjects, err := s.AnalyticsEntries(ctx, match, state.AnalyticsUnitSubject, 10)
	if err != nil || len(subjects) != 1 || string(subjects[0].Unit.SubjectHash) != string(state.AnalyticsSubjectHash(f.env, "user-1")) {
		t.Fatalf("subject entries = %+v, %v", subjects, err)
	}

	steps := []state.AnalyticsStep{}
	for _, e := range entries {
		steps = append(steps, state.AnalyticsStep{Unit: e.Unit, After: e.At, Deadline: e.At.Add(24 * h)})
	}
	next, err := s.AnalyticsNextSteps(ctx, state.AnalyticsMatch{EnvironmentID: f.env, Name: "checkout"}, state.AnalyticsUnitCustomer, steps)
	if err != nil || len(next) != 1 || !next[a].Equal(now.Add(-4*h)) {
		t.Fatalf("next steps = %v, %v; want only a", next, err)
	}
	subjectNext, err := s.AnalyticsNextSteps(ctx, state.AnalyticsMatch{EnvironmentID: f.env, Name: "checkout"}, state.AnalyticsUnitSubject,
		[]state.AnalyticsStep{{Unit: subjects[0].Unit, After: subjects[0].At, Deadline: now}})
	if err != nil || len(subjectNext) != 1 {
		t.Fatalf("subject next steps = %v, %v", subjectNext, err)
	}

	flagsByUnit, err := s.AnalyticsUnitFlags(ctx, f.env, state.AnalyticsUnitCustomer, "checkout",
		[]state.AnalyticsUnitRef{{CustomerID: a}, {CustomerID: b}}, now.Add(-24*h), now)
	if err != nil || flagsByUnit[a] != "new" || flagsByUnit[b] != "legacy" {
		t.Fatalf("unit flags = %v, %v", flagsByUnit, err)
	}

	cohort := now.Add(-5 * h).Truncate(h)
	returns, err := s.AnalyticsReturns(ctx, state.AnalyticsMatch{EnvironmentID: f.env, Name: "checkout"}, state.AnalyticsUnitCustomer,
		[]state.AnalyticsCohortUnit{{Unit: state.AnalyticsUnitRef{CustomerID: a}, FirstAt: now.Add(-5 * h), Cohort: cohort, Breakdown: "x"}}, 30*time.Minute, 6)
	if err != nil || len(returns) != 1 || returns[0].Units != 1 || returns[0].Breakdown != "x" || returns[0].Period < 1 {
		t.Fatalf("returns = %+v, %v", returns, err)
	}

	// Request telemetry by flag value: the fixture's exposures carry the
	// checkout flag's "weighted" rule decision.
	f.exposure(a, "new", now.Add(-time.Minute), 500, 120)
	f.exposure(b, "legacy", now.Add(-time.Minute), 200, 40)
	reqs, err := s.AnalyticsRequestsByFlag(ctx, state.AnalyticsRequestsQuery{AccountID: f.acct, ProjectID: f.project, EnvironmentSlug: "production",
		Flag: "checkout", From: now.Add(-h), Until: now.Add(h)})
	if err != nil || len(reqs) != 2 {
		t.Fatalf("requests by flag = %+v, %v", reqs, err)
	}
	for _, r := range reqs {
		if (r.Value == "new" && r.Errors != 1) || (r.Value == "legacy" && r.Errors != 0) {
			t.Fatalf("requests by flag = %+v", reqs)
		}
	}
	for _, version := range []int64{1, 2} {
		rows, err := s.AnalyticsRequestsByFlag(ctx, state.AnalyticsRequestsQuery{
			AccountID: f.acct, ProjectID: f.project, EnvironmentSlug: "production",
			Flag: "checkout", ConfigVersion: version, From: now.Add(-h), Until: now.Add(h),
		})
		if err != nil || version == 1 && len(rows) != 2 || version == 2 && len(rows) != 0 {
			t.Fatalf("requests for config version %d = %+v, %v", version, rows, err)
		}
	}

	// The fixture account is on a plan with retention; a zero retention for
	// it deletes everything, a long one nothing.
	acct, err := s.AccountByID(ctx, f.acct)
	if err != nil {
		t.Fatal(err)
	}
	if n, err := s.SweepAnalyticsEvents(ctx, now, map[string]int{string(acct.Plan): 30}, 2, 10); err != nil || n != 0 {
		t.Fatalf("sweep within retention = %d, %v; want 0", n, err)
	}
	if n, err := s.SweepAnalyticsEvents(ctx, now, map[string]int{string(acct.Plan): 0}, 2, 10); err != nil || n != 4 {
		t.Fatalf("sweep at zero retention = %d, %v; want 4 in batches of 2", n, err)
	}
}

// adr: 20261117084505 — the series query groups path values exactly as
// AnalyticsValueGroup does, and counts a unit once in its group.
func TestPg_AnalyticsSeriesGroupsPaths(t *testing.T) {
	f := newFlagExperimentPgFixture(t, "insights-path-groups-pg")
	a := f.tenant("a")
	now := time.Now().UTC().Truncate(time.Second)
	paths := []string{"/", "//", "", "/articles", "/articles/", "/articles/one", "/articles/two/", "/articles/2026/one", "docs/cli", "a//b", "/50%/x"}
	events := []state.FlagConversionEvent{{CustomerID: a, Name: "page_viewed", At: now.Add(-time.Hour)}}
	for _, path := range paths {
		events = append(events, state.FlagConversionEvent{CustomerID: a, Name: "page_viewed", At: now.Add(-time.Hour), Properties: map[string]string{"path": path}})
	}
	res, err := f.s.IngestFlagEvents(f.ctx, state.FlagEventIngest{Scope: state.FeatureFlagScope{AccountID: f.acct, ProjectID: f.project, EnvironmentID: f.env},
		Quota: 1000, MaxNames: 10, Now: now, Analytics: true, MaxPropertyKeys: 5, Events: events})
	if err != nil || res.Accepted != len(events) {
		t.Fatalf("ingest = %+v, %v", res, err)
	}
	for depth := range 4 {
		want := map[string]int64{"(none)": 1}
		for _, path := range paths {
			want[state.AnalyticsValueGroup(path, depth)]++
		}
		rows, err := f.s.AnalyticsEventSeries(f.ctx, state.AnalyticsSeriesQuery{Bucket: 24 * time.Hour, ByKind: "property", ByKey: "path", ByDepth: depth,
			Unit: state.AnalyticsUnitCustomer, AnalyticsMatch: state.AnalyticsMatch{EnvironmentID: f.env, Name: "page_viewed", From: now.Add(-24 * time.Hour), Until: now}})
		if err != nil || len(rows) != len(want) {
			t.Fatalf("depth %d = %+v, %v; want %v", depth, rows, err, want)
		}
		for _, row := range rows {
			if row.Events != want[row.Breakdown] || row.Units != 1 {
				t.Errorf("depth %d, %q = %d events, %d units; want %d events, 1 unit", depth, row.Breakdown, row.Events, row.Units, want[row.Breakdown])
			}
		}
	}
}
