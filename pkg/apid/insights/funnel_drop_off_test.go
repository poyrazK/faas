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

func TestFunnelDropOffRanksEventsForClosedConversionWindows(t *testing.T) {
	f := newFixture(t)
	a, b, none := f.customer(t, "a"), f.customer(t, "b"), f.customer(t, "inactive")
	late, pending, converted := f.customer(t, "late"), f.customer(t, "pending"), f.customer(t, "converted")
	h := time.Hour
	f.track(t,
		f.ev(a, "start", 15*h, nil), f.ev(a, "browse", 15*h-h/2, nil), f.ev(a, "checkout", 14*h, nil),
		f.ev(a, "help", 13*h, nil), f.ev(a, "search", 12*h, nil),
		f.ev(b, "start", 10*h, nil), f.ev(b, "checkout", 9*h, nil),
		f.ev(b, "help", 8*h, nil), f.ev(b, "search", 8*h, nil),
		f.ev(none, "start", 20*h, nil), f.ev(none, "checkout", 19*h, nil), f.ev(none, "browse", h, nil),
		f.ev(late, "start", 10*h, nil), f.ev(late, "checkout", 8*h, nil), f.ev(late, "paid", 5*h, nil),
		f.ev(pending, "start", 4*h, nil), f.ev(pending, "checkout", 3*h, nil), f.ev(pending, "paid", h, nil),
		f.ev(converted, "start", 12*h, nil), f.ev(converted, "checkout", 11*h, nil), f.ev(converted, "paid", 9*h, nil),
	)
	other := f
	other.scope.EnvironmentID = "22222222-2222-2222-2222-222222222222"
	other.track(t, f.ev(none, "browse", 18*h, nil))
	rng := f.week()
	rng.Until = f.now.Add(-2 * h)
	req := insights.FunnelDropOffRequest{
		Funnel: api.InsightFunnelRequest{
			Steps:  []api.InsightStepRequest{{Event: "start"}, {Event: "checkout"}, {Event: "paid"}},
			Window: "3h",
		},
		Step: 2,
	}
	out, err := insights.FunnelDropOff(f.ctx, f.store, f.scope.EnvironmentID, req, rng)
	want := []insights.FunnelDropOffPath{{Event: "help", Accounts: 2}, {Event: "", Accounts: 1}, {Event: "paid", Accounts: 1}}
	if err != nil || out.Total != 4 || out.OpenWindows != 1 || !slices.Equal(out.Paths, want) || out.AccountPage != nil {
		t.Fatalf("drop-off = %+v, %v; want ranked paths %+v and one open window", out, err, want)
	}
	noEvent := ""
	req.AccountsFor = &noEvent
	out, err = insights.FunnelDropOff(f.ctx, f.store, f.scope.EnvironmentID, req, rng)
	if err != nil || out.AccountPage == nil || len(out.AccountPage.Accounts) != 1 ||
		out.AccountPage.Accounts[0].CustomerID != none || out.AccountPage.Accounts[0].NextEvent != nil {
		t.Fatalf("no further events page = %+v, %v", out.AccountPage, err)
	}
	help := "help"
	req.AccountsFor = &help
	out, err = insights.FunnelDropOff(f.ctx, f.store, f.scope.EnvironmentID, req, rng)
	if err != nil || out.AccountPage == nil || out.AccountPage.Total != 2 || len(out.AccountPage.Accounts) != 2 {
		t.Fatalf("help page = %+v, %v", out.AccountPage, err)
	}
	for _, account := range out.AccountPage.Accounts {
		if (account.CustomerID != a && account.CustomerID != b) || len(account.Events) != 2 ||
			account.NextEvent == nil || account.NextEvent.Event != "help" || !account.NextEvent.At.After(account.Events[1].At) {
			t.Fatalf("unexpected drop-off account: %+v", account)
		}
	}
}

func TestFunnelDropOffPagesAccountsWithinTheRankedPath(t *testing.T) {
	f := newFixture(t)
	var want []string
	var events []state.FlagConversionEvent
	for i := range 27 {
		id := f.customer(t, fmt.Sprintf("drop-%d", i))
		want = append(want, id)
		events = append(events, f.ev(id, "start", 4*time.Hour, nil), f.ev(id, "help", 3*time.Hour, nil))
	}
	f.track(t, events...)
	slices.Sort(want)
	help := "help"
	req := insights.FunnelDropOffRequest{
		Funnel: api.InsightFunnelRequest{Steps: []api.InsightStepRequest{{Event: "start"}, {Event: "finish"}}, Window: "1h"},
		Step:   1, AccountsFor: &help,
	}
	var got []string
	for range 2 {
		out, err := insights.FunnelDropOff(f.ctx, f.store, f.scope.EnvironmentID, req, f.week())
		if err != nil || out.AccountPage == nil || out.AccountPage.Total != len(want) || len(out.AccountPage.Accounts) > 25 {
			t.Fatalf("account page = %+v, %v", out.AccountPage, err)
		}
		for _, row := range out.AccountPage.Accounts {
			got = append(got, row.CustomerID)
		}
		req.After = out.AccountPage.NextCursor
	}
	if req.After != "" || !slices.Equal(got, want) {
		t.Fatalf("paged accounts = %v; want %v", got, want)
	}
	req.Step = 2
	if _, err := insights.FunnelDropOff(f.ctx, f.store, f.scope.EnvironmentID, req, f.week()); !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("final step = %v; want validation error", err)
	}
}

func TestSavedDropOffCohortUsesFixedMembersForRetention(t *testing.T) {
	f := newFixture(t)
	var members []string
	var events []state.FlagConversionEvent
	h := time.Hour
	for i := range 27 {
		id := f.customer(t, fmt.Sprintf("captured-%d", i))
		members = append(members, id)
		events = append(events, f.ev(id, "checkout", 70*h, nil), f.ev(id, "help", 69*h, nil))
	}
	f.track(t, events...)
	reportRange := f.week()
	reportRange.Until = f.now.Add(-55 * h)
	help := "help"
	source := api.InsightDropOffCohortSource{
		Funnel: api.InsightFunnelRequest{Steps: []api.InsightStepRequest{{Event: "checkout"}, {Event: "paid"}}, Window: "2h"},
		Step:   1, Event: &help,
	}
	got, err := insights.FunnelDropOffCohortMembers(f.ctx, f.store, f.scope.EnvironmentID, source, reportRange, 30)
	slices.Sort(members)
	if err != nil || !slices.Equal(got, members) {
		t.Fatalf("captured %v, %v; want the entire path %v", got, err, members)
	}
	if _, err := insights.FunnelDropOffCohortMembers(f.ctx, f.store, f.scope.EnvironmentID, source, reportRange, 25); !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("capped capture = %v; want validation error", err)
	}
	cohort, err := f.store.CreateSavedAccountCohort(f.ctx, f.scope.AccountID, state.SavedAccountCohort{
		EnvironmentID: f.scope.EnvironmentID, Name: "Checkout help", Source: []byte(`{}`), CapturedAt: f.now,
	}, got, api.AnalyticsCohortsMaxPerEnvironment)
	if err != nil || cohort.Accounts != 27 {
		t.Fatalf("saved cohort = %+v, %v", cohort, err)
	}

	newAccount := f.customer(t, "late-arrival")
	f.track(t, f.ev(newAccount, "checkout", 70*h, nil), f.ev(newAccount, "help", 69*h, nil),
		f.ev(newAccount, "returned", 45*h, nil), f.ev(members[0], "paid", 69*h, nil), f.ev(members[0], "returned", 45*h, nil))
	recomputed, err := insights.FunnelDropOffCohortMembers(f.ctx, f.store, f.scope.EnvironmentID, source, reportRange, 30)
	if err != nil || !slices.Contains(recomputed, newAccount) || slices.Contains(recomputed, members[0]) {
		t.Fatalf("recomputed path = %v, %v; want changed path membership", recomputed, err)
	}
	req := api.InsightRetentionRequest{
		CohortID: cohort.ID,
		Start:    api.InsightStepRequest{Event: "checkout"},
		Return:   api.InsightStepRequest{Event: "returned"},
	}
	q := insights.RetentionQuery{EnvironmentID: f.scope.EnvironmentID, Request: req, Range: f.week(), Now: f.now}
	report, err := insights.Retention(f.ctx, f.store, q)
	if err != nil || report.Overall.Units != 27 || len(report.Overall.Returned) == 0 || report.Overall.Returned[0] != 1 {
		t.Fatalf("filtered retention = %+v, %v", report.Overall, err)
	}
	page, err := insights.RetentionAccountsForQuery(f.ctx, f.store, insights.RetentionAccountsRequest{
		Retention: req, Period: 1, Outcome: "returned",
	}, q)
	if err != nil || len(page.Accounts) != 1 || page.Accounts[0].CustomerID != members[0] {
		t.Fatalf("filtered accounts = %+v, %v; want the original member who returned", page, err)
	}
	q.EnvironmentID = "22222222-2222-2222-2222-222222222222"
	if _, err := insights.Retention(f.ctx, f.store, q); !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("cross-environment cohort = %v; want validation error", err)
	}
	q.EnvironmentID, q.Request.Unit = f.scope.EnvironmentID, "subject"
	if _, err := insights.Retention(f.ctx, f.store, q); !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("user retention cohort = %v; want validation error", err)
	}
}
