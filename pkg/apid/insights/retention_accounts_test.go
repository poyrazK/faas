package insights_test

import (
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestCompareRetentionKeepsCohortScopeAndCutoffInDrillDown(t *testing.T) {
	f := newFixture(t)
	returned := f.customer(t, "opened-help")
	pending := f.customer(t, "pending-help")
	missed := f.customer(t, "no-followup")
	day := 24 * time.Hour
	today := f.now.Truncate(day)
	first := today.Add(-3*day + time.Hour)
	f.track(t,
		state.FlagConversionEvent{CustomerID: returned, Name: "checkout", At: first},
		state.FlagConversionEvent{CustomerID: returned, Name: "paid", At: first.Add(day)},
		state.FlagConversionEvent{CustomerID: missed, Name: "checkout", At: first},
		state.FlagConversionEvent{CustomerID: pending, Name: "checkout", At: today.Add(-day + time.Hour)},
		state.FlagConversionEvent{CustomerID: pending, Name: "paid", At: today.Add(time.Hour)},
	)
	save := func(name string, members ...string) string {
		t.Helper()
		cohort, err := f.store.CreateSavedAccountCohort(f.ctx, f.scope.AccountID, state.SavedAccountCohort{
			EnvironmentID: f.scope.EnvironmentID, Name: name, Source: []byte(`{}`), CapturedAt: f.now,
		}, members, api.AnalyticsCohortsMaxPerEnvironment)
		if err != nil {
			t.Fatal(err)
		}
		return cohort.ID
	}
	primaryID, baselineID := save("Opened help", returned, pending), save("No follow-up", missed)
	rng := f.week()
	req := api.InsightRetentionRequest{
		Start: api.InsightStepRequest{Event: "checkout"}, Return: api.InsightStepRequest{Event: "paid"},
		CohortID: primaryID, Period: "day", Periods: 2,
	}
	q := insights.RetentionQuery{EnvironmentID: f.scope.EnvironmentID, Request: req, Range: rng, Now: f.now}
	comparison, err := insights.CompareRetention(f.ctx, f.store, q, baselineID)
	if err != nil || !comparison.AsOf.Equal(f.now) || !comparison.From.Equal(rng.From) || !comparison.Until.Equal(rng.Until) ||
		comparison.Primary.Units != 2 || comparison.Baseline.Units != 1 ||
		!slices.Equal(comparison.Primary.Eligible, []int64{1, 1}) || !slices.Equal(comparison.Baseline.Eligible, []int64{1, 1}) ||
		!slices.Equal(comparison.Primary.Returned, []int64{1, 0}) || !slices.Equal(comparison.Baseline.Returned, []int64{0, 0}) {
		t.Fatalf("comparison = %+v, %v", comparison, err)
	}

	page, err := insights.RetentionAccounts(f.ctx, f.store, f.scope.EnvironmentID, insights.RetentionAccountsRequest{
		Retention: req, Period: 1, Outcome: "returned", AsOf: &comparison.AsOf,
	}, rng, f.now.Add(day))
	if err != nil || page.Eligible != 1 || page.Returned != 1 ||
		len(page.Accounts) != 1 || page.Accounts[0].CustomerID != returned {
		t.Fatalf("primary drill-down = %+v, %v", page, err)
	}
	req.CohortID = baselineID
	page, err = insights.RetentionAccounts(f.ctx, f.store, f.scope.EnvironmentID, insights.RetentionAccountsRequest{
		Retention: req, Period: 1, Outcome: "missed", AsOf: &comparison.AsOf,
	}, rng, f.now.Add(day))
	if err != nil || page.Eligible != 1 || page.Returned != 0 ||
		len(page.Accounts) != 1 || page.Accounts[0].CustomerID != missed {
		t.Fatalf("baseline drill-down = %+v, %v", page, err)
	}
	for _, id := range []string{"", primaryID} {
		if _, err := insights.CompareRetention(f.ctx, f.store, q, id); !errors.Is(err, insights.ErrInvalid) {
			t.Fatalf("comparison with baseline %q = %v, want validation error", id, err)
		}
	}
}

func TestRetentionAccountsReconcileCompletedCells(t *testing.T) {
	f := newFixture(t)
	a, b, c := f.customer(t, "returned"), f.customer(t, "missed"), f.customer(t, "pending")
	day := 24 * time.Hour
	today := f.now.Truncate(day)
	cohort := today.Add(-3 * day)
	pendingCohort := today.Add(-day)
	from, until := cohort.Add(day), cohort.Add(2*day)
	event := func(id, name string, at time.Time, plan, variant string) state.FlagConversionEvent {
		return state.FlagConversionEvent{CustomerID: id, Name: name, At: at,
			Properties: map[string]string{"plan": plan}, Flags: map[string]string{"rollout": variant}}
	}
	f.track(t,
		event(a, "signup", cohort.Add(time.Hour), "pro", "new"),
		event(b, "signup", cohort.Add(2*time.Hour), "pro", "old"),
		event(c, "signup", pendingCohort.Add(time.Hour), "pro", "new"),
		event(a, "visit", from.Add(-time.Nanosecond), "pro", ""),
		event(a, "visit", from, "pro", ""),
		event(a, "visit", from.Add(time.Hour), "pro", ""),
		event(b, "visit", from.Add(time.Hour), "free", ""),
		event(b, "visit", until, "pro", ""),
		event(c, "visit", today, "pro", ""),
	)
	another := f
	another.scope.EnvironmentID = "22222222-2222-2222-2222-222222222222"
	another.track(t, event(b, "visit", from, "pro", ""))

	retention := api.InsightRetentionRequest{
		Start:  api.InsightStepRequest{Event: "signup", Where: map[string]string{"plan": "pro"}},
		Return: api.InsightStepRequest{Event: "visit", Where: map[string]string{"plan": "pro"}},
		Period: "day", Periods: 2, By: "flag:rollout",
	}
	rng := f.week()
	report, err := insights.Retention(f.ctx, f.store, insights.RetentionQuery{
		EnvironmentID: f.scope.EnvironmentID, Request: retention, Range: rng, Now: f.now,
	})
	if err != nil || len(report.Cohorts) != 2 {
		t.Fatalf("retention = %+v, %v", report, err)
	}
	req := insights.RetentionAccountsRequest{Retention: retention, Period: 1, CohortStart: &cohort, Outcome: "returned"}
	read := func(t *testing.T) insights.RetentionAccountsPage {
		t.Helper()
		page, err := insights.RetentionAccounts(f.ctx, f.store, f.scope.EnvironmentID, req, rng, f.now)
		if err != nil {
			t.Fatal(err)
		}
		return page
	}

	page := read(t)
	if page.Eligible != int(report.Cohorts[0].Eligible[0]) || page.Returned != int(report.Cohorts[0].Returned[0]) || len(page.Accounts) != 1 {
		t.Fatalf("cohort page = %+v; aggregate = %+v", page, report.Cohorts[0])
	}
	row := page.Accounts[0]
	if row.CustomerID != a || row.ReturnAt == nil || !row.ReturnAt.Equal(from) ||
		!row.PeriodFrom.Equal(from) || !row.PeriodUntil.Equal(until) ||
		!row.FirstAt.Equal(cohort.Add(time.Hour)) {
		t.Fatalf("unexpected period boundaries or events: %+v", row)
	}

	req.Outcome = "missed"
	page = read(t)
	if page.Eligible != 2 || page.Returned != 1 || len(page.Accounts) != 1 ||
		page.Accounts[0].CustomerID != b || page.Accounts[0].ReturnAt != nil {
		t.Fatalf("missed accounts = %+v", page)
	}

	req.CohortStart = &pendingCohort
	page = read(t)
	if page.Eligible != 0 || page.Returned != 0 || len(page.Accounts) != 0 {
		t.Fatalf("pending cohort should be excluded: %+v", page)
	}

	req.CohortStart, req.Outcome = nil, "returned"
	page = read(t)
	if page.Eligible != int(report.Overall.Eligible[0]) || page.Returned != int(report.Overall.Returned[0]) {
		t.Fatalf("overall page = %+v; aggregate = %+v", page, report.Overall)
	}

	variant := "new"
	req.Breakdown = &variant
	page = read(t)
	if page.Eligible != 1 || page.Returned != 1 || len(page.Accounts) != 1 || page.Accounts[0].CustomerID != a {
		t.Fatalf("variant page = %+v", page)
	}

	for _, bad := range []insights.RetentionAccountsRequest{
		{Retention: retention, Period: 3, Outcome: "returned"},
		{Retention: retention, Period: 1, Outcome: "pending"},
		{Retention: retention, Period: 1, Outcome: "returned", CohortStart: &cohort, Breakdown: &variant},
		{Retention: retention, Period: 1, Outcome: "returned", After: "invalid"},
	} {
		if _, err := insights.RetentionAccounts(f.ctx, f.store, f.scope.EnvironmentID, bad, rng, f.now); !errors.Is(err, insights.ErrInvalid) {
			t.Fatalf("bad request %+v = %v; want validation error", bad, err)
		}
	}
	req.Retention.Unit = "subject"
	if _, err := insights.RetentionAccounts(f.ctx, f.store, f.scope.EnvironmentID, req, rng, f.now); !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("subject account drill-down = %v; want validation error", err)
	}
}

func TestRetentionAccountsCursorWithMissedOnly(t *testing.T) {
	f := newFixture(t)
	var ids []string
	var events []state.FlagConversionEvent
	for i := range 27 {
		id := f.customer(t, fmt.Sprintf("account-%d", i))
		ids = append(ids, id)
		events = append(events, f.ev(id, "signup", 90*time.Hour, nil))
	}
	f.track(t, events...)
	slices.Sort(ids)
	req := insights.RetentionAccountsRequest{
		Retention: api.InsightRetentionRequest{
			Start: api.InsightStepRequest{Event: "signup"}, Return: api.InsightStepRequest{Event: "visit"},
		},
		Period: 1, Outcome: "missed",
	}
	var got []string
	for range 2 {
		page, err := insights.RetentionAccounts(f.ctx, f.store, f.scope.EnvironmentID, req, f.week(), f.now)
		if err != nil || page.Eligible != len(ids) || page.Returned != 0 {
			t.Fatalf("page = %+v, %v", page, err)
		}
		for _, row := range page.Accounts {
			got = append(got, row.CustomerID)
		}
		req.After = page.NextCursor
	}
	if req.After != "" || !slices.Equal(got, ids) {
		t.Fatalf("accounts = %v; want %v", got, ids)
	}
}

func TestRolloutRetentionUsesEntryFlagAndCaptureCutoff(t *testing.T) {
	f := newFixture(t)
	returned := f.customer(t, "rollout-returned")
	missed := f.customer(t, "rollout-missed")
	unattributed := f.customer(t, "rollout-unattributed")
	pending := f.customer(t, "rollout-pending")
	after := f.customer(t, "rollout-after")
	entry := time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)
	enrollmentEnd := entry.AddDate(0, 0, 8)
	day := func(days int) time.Time { return entry.AddDate(0, 0, days) }
	track := func(id, name string, at time.Time, variant string) state.FlagConversionEvent {
		e := state.FlagConversionEvent{CustomerID: id, Name: name, At: at}
		if variant != "" {
			e.Flags = map[string]string{"rollout": variant}
		}
		return e
	}
	f.track(t,
		track(returned, "signup", day(0), "new"),
		track(returned, "visit", day(9), "old"),
		track(missed, "signup", day(1), "new"),
		track(missed, "visit", day(14), "new"),
		track(unattributed, "signup", day(2), ""),
		track(unattributed, "browse", day(3), "new"),
		track(pending, "signup", day(7), "new"),
		track(pending, "visit", day(14), "new"),
		track(after, "signup", enrollmentEnd, "new"),
	)

	query := insights.RetentionQuery{
		EnvironmentID: f.scope.EnvironmentID,
		Request: api.InsightRetentionRequest{
			Start: api.InsightStepRequest{Event: "signup"}, Return: api.InsightStepRequest{Event: "visit"},
			Period: "week", Periods: 1, By: "flag:rollout",
		},
		Range: insights.Range{From: entry, Until: enrollmentEnd}, Now: f.now, FlagAtEntry: true,
	}
	report, err := insights.Retention(f.ctx, f.store, query)
	if err != nil || report.Overall.Units != 4 || len(report.Breakdowns) != 2 || len(report.Cohorts) != 2 || len(report.Cohorts[1].Eligible) != 0 {
		t.Fatalf("retention review = %+v, %v", report, err)
	}
	variant := report.Breakdowns[0]
	if variant.Value != "new" || variant.Units != 3 || variant.Eligible[0] != 2 || variant.Returned[0] != 1 ||
		report.Breakdowns[1].Value != api.InsightsNone {
		t.Fatalf("unexpected breakdowns: %+v", report.Breakdowns)
	}

	for _, tc := range []struct{ outcome, id string }{{"returned", returned}, {"missed", missed}} {
		page, err := insights.RetentionAccountsForQuery(f.ctx, f.store, insights.RetentionAccountsRequest{
			Period: 1, Breakdown: &variant.Value, Outcome: tc.outcome,
		}, query)
		if err != nil || page.Eligible != 2 || page.Returned != 1 || len(page.Accounts) != 1 || page.Accounts[0].CustomerID != tc.id {
			t.Fatalf("outcome %s: %+v, %v", tc.outcome, page, err)
		}
	}
}
