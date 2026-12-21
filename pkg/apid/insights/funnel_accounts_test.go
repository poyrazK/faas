package insights_test

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/insights"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestFunnelAccountsMatchAggregateFiltersAndTimelines(t *testing.T) {
	f := newFixture(t)
	a, b, c, other := f.customer(t, "a"), f.customer(t, "b"), f.customer(t, "c"), f.customer(t, "other")
	h := time.Hour
	start := func(customer string, age time.Duration, plan string) state.FlagConversionEvent {
		event := f.ev(customer, "signup", age, map[string]string{"checkout": "new"})
		event.Properties = map[string]string{"plan": plan}
		return event
	}
	f.track(t,
		start(a, 50*h, "pro"), f.ev(a, "checkout", 49*h, nil), f.ev(a, "paid", 48*h, nil),
		f.ev(b, "checkout", 60*h, nil), start(b, 40*h, "pro"), f.ev(b, "checkout", 15*h, nil),
		start(c, 10*h, "pro"), start(other, 10*h, "free"),
	)
	otherEnvironment := f
	otherEnvironment.scope.EnvironmentID = "22222222-2222-2222-2222-222222222222"
	otherEnvironment.track(t, f.ev(c, "checkout", 2*h, nil))

	funnel := api.InsightFunnelRequest{
		Steps: []api.InsightStepRequest{
			{Event: "signup", Where: map[string]string{"plan": "pro"}}, {Event: "checkout"}, {Event: "paid"},
		},
		Window: "24h",
		By:     "flag:checkout",
	}
	aggregate, err := insights.Funnel(f.ctx, f.store, insights.FunnelQuery{EnvironmentID: f.scope.EnvironmentID, Request: funnel, Range: f.week()})
	if err != nil {
		t.Fatal(err)
	}
	request := insights.FunnelAccountsRequest{Funnel: funnel, Step: 1, Outcome: "missing_next"}
	page, err := insights.FunnelAccounts(f.ctx, f.store, f.scope.EnvironmentID, request, f.week(), f.now)
	if err != nil || page.Total != int(aggregate.Steps[0].Units-aggregate.Steps[1].Units) || page.Total != 2 || len(page.Accounts) != 2 {
		t.Fatalf("drop-off page = %+v, %v; aggregate = %+v", page, err, aggregate.Steps)
	}
	for _, account := range page.Accounts {
		if account.CustomerID != b && account.CustomerID != c {
			t.Fatalf("unexpected account %+v", account)
		}
		if len(account.Events) != 1 || account.Events[0].Event != "signup" || account.Breakdown != "new" {
			t.Fatalf("unexpected matched events %+v", account)
		}
		if account.WindowEndsAt.After(page.AsOf) != (account.CustomerID == c) {
			t.Fatalf("wrong conversion window for account %+v", account)
		}
	}
	request.Step, request.Outcome = 2, "reached"
	page, err = insights.FunnelAccounts(f.ctx, f.store, f.scope.EnvironmentID, request, f.week(), f.now)
	if err != nil || page.Total != 1 || len(page.Accounts) != 1 {
		t.Fatalf("reached page = %+v, %v", page, err)
	}
	account := page.Accounts[0]
	if account.CustomerID != a || len(account.Events) != 3 || !account.Events[1].At.Equal(f.now.Add(-49*h)) ||
		account.Events[2].Step != 3 || account.Events[2].Event != "paid" {
		t.Fatalf("reached account = %+v; want the full matched timeline", account)
	}

	for _, bad := range []insights.FunnelAccountsRequest{
		{Funnel: funnel, Step: 0, Outcome: "reached"},
		{Funnel: funnel, Step: 3, Outcome: "missing_next"},
		{Funnel: funnel, Step: 1, Outcome: "unknown"},
		{Funnel: funnel, Step: 1, Outcome: "reached", After: "bogus"},
	} {
		if _, err := insights.FunnelAccounts(f.ctx, f.store, f.scope.EnvironmentID, bad, f.week(), f.now); !errors.Is(err, insights.ErrInvalid) {
			t.Errorf("invalid request %+v = %v", bad, err)
		}
	}
	request.Funnel.Unit = "subject"
	if _, err := insights.FunnelAccounts(f.ctx, f.store, f.scope.EnvironmentID, request, f.week(), f.now); !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("subject accounts = %v; want validation error", err)
	}
}

func TestFunnelAccountsCursorPreservesTotalAndOrder(t *testing.T) {
	f := newFixture(t)
	var want []string
	var events []state.FlagConversionEvent
	for i := range 27 {
		account := f.customer(t, fmt.Sprintf("account-%d", i))
		want = append(want, account)
		events = append(events, f.ev(account, "start", time.Hour, nil))
	}
	f.track(t, events...)
	slices.Sort(want)

	request := insights.FunnelAccountsRequest{
		Funnel: api.InsightFunnelRequest{Steps: []api.InsightStepRequest{{Event: "start"}, {Event: "finish"}}},
		Step:   1, Outcome: "reached",
	}
	var got []string
	for range 2 {
		page, err := insights.FunnelAccounts(f.ctx, f.store, f.scope.EnvironmentID, request, f.week(), f.now)
		if err != nil || page.Total != 27 || len(page.Accounts) > 25 {
			t.Fatalf("page = %+v, %v", page, err)
		}
		for _, account := range page.Accounts {
			got = append(got, account.CustomerID)
		}
		request.After = page.NextCursor
	}
	if request.After != "" || !slices.Equal(got, want) {
		t.Fatalf("paged accounts = %v; want %v", got, want)
	}
}

func TestFunnelStepTimingMatchesFilteredTransitionsAndSlowestPages(t *testing.T) {
	f := newFixture(t)
	type expected struct {
		id      string
		elapsed time.Duration
	}
	want := make([]expected, 0, 27)
	var events []state.FlagConversionEvent
	const startAge = 7 * time.Hour
	const fast = 500*time.Millisecond + 250*time.Microsecond
	const slow = 2*time.Hour + time.Microsecond
	finish := func(id string, age time.Duration, format string) state.FlagConversionEvent {
		event := f.ev(id, "finish", age, nil)
		event.Properties = map[string]string{"format": format}
		return event
	}
	for i := range 27 {
		id := f.customer(t, fmt.Sprintf("finisher-%d", i))
		elapsed := fast
		if i < 6 {
			elapsed = slow
		}
		want = append(want, expected{id, elapsed})
		events = append(events, f.ev(id, "start", startAge, nil),
			finish(id, startAge-100*time.Millisecond, "xlsx"), finish(id, startAge-elapsed, "csv"),
			finish(id, startAge-elapsed-time.Minute, "csv"))
	}
	late := f.customer(t, "late")
	events = append(events, f.ev(late, "start", startAge, nil), finish(late, startAge-4*time.Hour, "csv"))
	f.track(t, events...)
	slices.SortFunc(want, func(a, b expected) int {
		if duration := cmp.Compare(b.elapsed, a.elapsed); duration != 0 {
			return duration
		}
		return cmp.Compare(a.id, b.id)
	})
	query := api.InsightFunnelRequest{
		Window: "3h",
		Steps:  []api.InsightStepRequest{{Event: "start"}, {Event: "finish", Where: map[string]string{"format": "csv"}}, {Event: "repeat"}},
	}
	result, err := insights.Funnel(f.ctx, f.store, insights.FunnelQuery{EnvironmentID: f.scope.EnvironmentID, Request: query, Range: f.week()})
	if err != nil || len(result.Steps) != 3 {
		t.Fatalf("funnel = %+v, %v", result, err)
	}
	timing := result.Steps[1].Timing
	if result.Steps[0].Units != 28 || result.Steps[0].Timing != nil || result.Steps[2].Timing != nil || timing == nil ||
		timing.Samples != 27 || timing.Samples != result.Steps[1].Units || timing.P50MS != 500.25 || timing.P90MS != 7200000.001 {
		t.Fatalf("wrong timing from matched conversions: steps = %+v, timing = %+v", result.Steps, timing)
	}
	request := insights.FunnelAccountsRequest{Funnel: query, Step: 2, Outcome: "reached", Sort: "slowest"}
	var all []insights.FunnelAccount
	for range 2 {
		page, err := insights.FunnelAccounts(f.ctx, f.store, f.scope.EnvironmentID, request, f.week(), f.now)
		if err != nil || page.Total != int(timing.Samples) || len(page.Accounts) > 25 {
			t.Fatalf("slowest page = %+v, %v", page, err)
		}
		all = append(all, page.Accounts...)
		request.After = page.NextCursor
	}
	if request.After != "" || len(all) != len(want) {
		t.Fatalf("paged %d accounts, cursor = %q", len(all), request.After)
	}
	for i, account := range all {
		if account.CustomerID != want[i].id || account.ElapsedMS == nil || *account.ElapsedMS != float64(want[i].elapsed)/float64(time.Millisecond) ||
			len(account.Events) != 2 || account.Events[1].At.Sub(account.Events[0].At) != want[i].elapsed {
			t.Fatalf("slowest account %d = %+v; want %+v", i, account, want[i])
		}
	}
	for _, bad := range []insights.FunnelAccountsRequest{
		{Funnel: query, Step: 1, Outcome: "reached", Sort: "slowest"},
		{Funnel: query, Step: 2, Outcome: "missing_next", Sort: "slowest"},
		{Funnel: query, Step: 2, Outcome: "reached", Sort: "other"},
		{Funnel: query, Step: 2, Outcome: "reached", Sort: "slowest", After: want[0].id},
	} {
		if _, err := insights.FunnelAccounts(f.ctx, f.store, f.scope.EnvironmentID, bad, f.week(), f.now); !errors.Is(err, insights.ErrInvalid) {
			t.Errorf("invalid timing request %+v = %v", bad, err)
		}
	}
}
