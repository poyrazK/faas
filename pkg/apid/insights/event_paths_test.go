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

func TestEventPathsObserveFirstAnchorAndOnlyCompleteWindows(t *testing.T) {
	f := newFixture(t)
	a, b, c, pending := f.customer(t, "a"), f.customer(t, "b"), f.customer(t, "c"), f.customer(t, "pending")
	m := time.Minute
	f.track(t,
		f.ev(a, "export_started", 120*m, nil),
		f.ev(a, "retry", 120*m, nil), // Event ID breaks ties at the anchor timestamp.
		f.ev(a, "export_completed", 100*m, nil),
		f.ev(a, "export_started", 110*m, nil),
		f.ev(a, "ignored_fourth", 99*m, nil),
		f.ev(b, "export_started", 110*m, nil),
		f.ev(b, "retry", 109*m, nil),
		f.ev(b, "at_deadline", 80*m, nil),
		f.ev(c, "export_started", 30*m, nil), // Completes at the cutoff.
		f.ev(c, "at_cutoff", 0, nil),
		f.ev(pending, "export_started", 25*m, nil),
		f.ev(pending, "export_completed", 20*m, nil),
	)
	req := api.InsightEventPathsRequest{Event: "export_started", From: f.now.Add(-3 * time.Hour), Until: f.now}
	window, err := insights.EventPathsRange(req, f.now, 30, false)
	if err != nil {
		t.Fatal(err)
	}
	result, err := insights.EventPaths(f.ctx, f.store, f.scope.EnvironmentID, req, window)
	if err != nil {
		t.Fatal(err)
	}
	root := result.Root
	if root.Accounts != 3 || root.StoppedAccounts != 1 || result.OpenWindows != 1 ||
		len(root.Children) != 1 || root.Children[0].Event != "retry" ||
		root.Children[0].Accounts != 2 || root.Children[0].StoppedAccounts != 1 {
		t.Fatalf("unexpected path tree: %+v", result)
	}
	first := root.Children[0]
	if len(first.Children) != 1 || first.Children[0].Event != "export_started" ||
		len(first.Children[0].Children) != 1 || first.Children[0].Children[0].Event != "export_completed" ||
		first.Children[0].Children[0].StoppedAccounts != 0 {
		t.Fatalf("unexpected order or depth: %+v", first)
	}
	page, err := insights.EventPathAccounts(f.ctx, f.store, f.scope.EnvironmentID,
		api.InsightEventPathAccountsRequest{Query: result.Query, Prefix: []string{"retry"}, Terminal: true}, window)
	if err != nil || page.Total != 1 || len(page.Accounts) != 1 || page.Accounts[0].CustomerID != b ||
		!slices.Equal(page.Accounts[0].Events, []string{"retry"}) {
		t.Fatalf("stopped accounts in retry branch = %+v, %v", page, err)
	}
	page, err = insights.EventPathAccounts(f.ctx, f.store, f.scope.EnvironmentID,
		api.InsightEventPathAccountsRequest{Query: result.Query, Prefix: []string{}, Terminal: true}, window)
	if err != nil || page.Total != 1 || len(page.Accounts) != 1 || page.Accounts[0].CustomerID != c {
		t.Fatalf("stopped accounts at root = %+v, %v", page, err)
	}
	_, err = insights.EventPathAccounts(f.ctx, f.store, f.scope.EnvironmentID, api.InsightEventPathAccountsRequest{
		Query: result.Query, Prefix: []string{"retry", "export_started", "export_completed"}, Terminal: true,
	}, window)
	if !errors.Is(err, insights.ErrInvalid) {
		t.Fatalf("terminal path at the displayed depth should be rejected: %v", err)
	}
}

func TestEventPathsRankAndPageExactBranchCounts(t *testing.T) {
	f := newFixture(t)
	events := []state.FlagConversionEvent{}
	for i := 0; i < 33; i++ {
		id := f.customer(t, fmt.Sprintf("customer-%02d", i))
		next := "popular"
		if i >= 26 {
			next = fmt.Sprintf("alternate_%02d", i)
		}
		events = append(events, f.ev(id, "start", 2*time.Hour, nil), f.ev(id, next, 115*time.Minute, nil))
	}
	f.track(t, events...)
	req := api.InsightEventPathsRequest{Event: "start", From: f.now.Add(-3 * time.Hour), Until: f.now}
	rng := insights.Range{From: req.From, Until: req.Until}
	result, err := insights.EventPaths(f.ctx, f.store, f.scope.EnvironmentID, req, rng)
	if err != nil {
		t.Fatal(err)
	}
	root := result.Root
	if root.Accounts != 33 || root.OtherAccounts != 3 || len(root.Children) != 5 ||
		root.Children[0].Event != "popular" || root.Children[0].Accounts != 26 ||
		root.Children[1].Event != "alternate_26" || root.Children[4].Event != "alternate_29" {
		t.Fatalf("unexpected ranking: %+v", root)
	}
	drill := api.InsightEventPathAccountsRequest{Query: result.Query, Prefix: []string{"popular"}}
	first, err := insights.EventPathAccounts(f.ctx, f.store, f.scope.EnvironmentID, drill, rng)
	if err != nil || first.Total != 26 || len(first.Accounts) != 25 || first.NextCursor != first.Accounts[24].CustomerID {
		t.Fatalf("first page = %+v, %v", first, err)
	}
	drill.After = first.NextCursor
	last, err := insights.EventPathAccounts(f.ctx, f.store, f.scope.EnvironmentID, drill, rng)
	if err != nil || last.Total != 26 || len(last.Accounts) != 1 || last.NextCursor != "" || last.Accounts[0].CustomerID <= first.NextCursor {
		t.Fatalf("last page = %+v, %v", last, err)
	}
}
