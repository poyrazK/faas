// adr: 20261121170000
package apidserver_test

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apid/routesplit"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261121170000 amendment 9, seen on production 2026-12-22: an undo set
// the app back to 1024 MB and sent the route to an instance still running at
// 128 MB. It now asks schedd to replace that instance and moves the route
// only once it is gone.
func TestRouteSplitUndoReplacesInstancesFirst(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	ctx := context.Background()
	store := *e.Store()
	dep := apidserver.MustSeedDeployment(t, e, "undo-shop")
	if err := store.MarkDeploymentLive(ctx, dep.ID); err != nil {
		t.Fatal(err)
	}
	small, concurrency := 128, 1
	source, err := store.UpdateApp(ctx, dep.AppID, state.UpdateAppParams{RAMMB: &small, MaxConcurrency: &concurrency})
	if err != nil {
		t.Fatal(err)
	}
	acct, err := store.AccountByID(ctx, source.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	ins, err := store.CreateInstance(ctx, source.ID, dep.ID, string(state.StateRunning), small, state.DefaultLocalNodeName, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	svc := apidserver.RouteSplitServiceForTest(t, *e.S())
	split, err := svc.Store.CreateRouteSplit(ctx, state.RouteSplit{
		AccountID: source.AccountID, SourceAppID: source.ID, TargetSlug: "undo-shop-report", Kind: "memory",
		Route: "GET /report", Method: "GET", PathGlob: "/report", RouteRAMMB: 896, MainRAMMB: small, PreviousRAMMB: 1024,
	})
	if err != nil {
		t.Fatal(err)
	}
	split.Phase, split.MainResized = state.RouteSplitDone, true
	if split, err = svc.Store.AdvanceRouteSplit(ctx, split, state.RouteSplitCreating); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateEdgeRule(ctx, state.CreateEdgeRuleParams{
		AccountID: source.AccountID, AppID: source.ID, Name: routesplit.RuleName(split.ID), MatchHost: "undo-shop.example.com",
		MatchPath: "/report", Priority: 100, Enabled: true, Kind: state.EdgeRuleKindRoute,
		Action: state.EdgeRuleAction{Kind: state.EdgeRuleKindRoute, Route: &state.EdgeRuleRouteAction{TargetAppSlug: "undo-shop-report"}},
	}); err != nil {
		t.Fatal(err)
	}
	notifier := &apidserver.RuntimeConfigRestartNotifier{}
	*(*e.S()).Notif() = notifier
	rules := func() int {
		t.Helper()
		got, err := store.ListEdgeRulesForApp(ctx, source.ID)
		if err != nil {
			t.Fatal(err)
		}
		return len(got)
	}

	undoing, prob := svc.Undo(ctx, acct, source, split)
	if prob != nil || !undoing.Undoing() || rules() != 1 {
		t.Fatalf("undo = %+v, %+v with %d rules", undoing, prob, rules())
	}
	if app, err := store.AppByID(ctx, source.ID); err != nil || app.RAMMB != 1024 {
		t.Fatalf("app = %d MB, %v", app.RAMMB, err)
	}
	var payload struct {
		AppID string `json:"app_id"`
	}
	if err := json.Unmarshal([]byte(*notifier.Payload()), &payload); err != nil || *notifier.Channel() != db.NotifyRuntimeConfigRestart || payload.AppID != source.ID {
		t.Fatalf("notified %s %s, %v", *notifier.Channel(), *notifier.Payload(), err)
	}

	// schedd replaces the instance and returns the app to active.
	if err := store.UpdateInstanceState(ctx, ins.ID, string(state.StateStopped)); err != nil {
		t.Fatal(err)
	}
	active := state.AppActive
	if _, err := store.UpdateApp(ctx, source.ID, state.UpdateAppParams{Status: &active}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.CreateInstance(ctx, source.ID, dep.ID, string(state.StateRunning), 1024, state.DefaultLocalNodeName, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	svc.Step(ctx)
	got, err := svc.Store.RouteSplit(ctx, source.AccountID, split.ID)
	if err != nil || got.Phase != state.RouteSplitUndone || rules() != 0 {
		t.Fatalf("split = %+v, %v with %d rules", got, err, rules())
	}
}
