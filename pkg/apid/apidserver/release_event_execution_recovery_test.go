//go:build !no_pg

package apidserver_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestReleaseEventExecutionRecoveryPostgres(t *testing.T) {
	t.Run("deployment traffic", func(t *testing.T) { testReleaseEventExecutionRecoveryPostgres(t, false) })
	t.Run("production graph", func(t *testing.T) { testReleaseEventExecutionRecoveryPostgres(t, true) })
}

func testReleaseEventExecutionRecoveryPostgres(t *testing.T, graphCutover bool) {
	e := apidserver.SetupPGHandler(t, api.PlanPro)
	server := *e.S()
	server.WithRollbackArtifactVerifier(apidserver.StubRollbackArtifactVerifier{})
	store := (*e.Store()).(*state.PgStore)
	ctx, account := t.Context(), *e.Acct()
	appConfig := state.App{AccountID: account.ID, ID: uuid.NewString(), Slug: "invoice-handler-recovery", Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 5}
	var scope string
	if graphCutover {
		project, err := store.CreateProject(ctx, state.Project{AccountID: account.ID, Slug: "invoice-handler-recovery"})
		if err != nil {
			t.Fatal(err)
		}
		appConfig.ProjectID = project.ID
		appConfig.Manifest.RevisionPinTTLSeconds = 1800
		scope = "production"
	}
	app, err := store.CreateApp(ctx, appConfig)
	if err != nil {
		t.Fatal(err)
	}
	create := func(traffic int, watchAction, eventType string) string {
		t.Helper()
		intent := &state.DeploymentEventSubscriptionConfig{Subscriptions: []api.EventSubscriptionSpec{{Source: "billing.*", Type: eventType, Filter: json.RawMessage(`{"data":{"amount":{"$gt":100}}}`)}}}
		if watchAction != "" {
			intent.EventExecutionWatch = &api.ReleaseEventExecutionWatchPolicy{MinEvents: 2, MaxFailedEvents: 10, OnBreach: watchAction}
		}
		if watchAction == api.ReleaseEventLossOnBreachRollback {
			zero := 0
			intent.EventExecutionWatch.MaxTerminalFailedEvents = &zero
		}
		d, err := store.CreateDeployment(state.ContextWithDeploymentEventSubscriptionConfig(ctx, intent), state.Deployment{
			AppID: app.ID, Scope: scope, Kind: state.DeploymentKindImage, Status: state.DeployPending, ImageDigest: "sha256:" + uuid.NewString(),
			TrafficPercent: traffic, TrafficPercentExplicit: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.SetDeploymentRootfs(ctx, d.ID, "/tmp/test.ext4", "invoice/"+d.ID+".ext4", 4096); err != nil {
			t.Fatal(err)
		}
		if err := store.MarkDeploymentLive(ctx, d.ID); err != nil {
			t.Fatal(err)
		}
		return d.ID
	}
	stable := create(100, "", "invoice.paid")
	failed := create(0, api.ReleaseEventLossOnBreachRollback, "invoice.paid")
	if _, err := store.UpdateDeploymentTraffic(ctx, failed, 100, stable); err != nil {
		t.Fatal(err)
	}
	subs, err := store.ListEventSubscriptionsForApp(ctx, app.ID)
	if err != nil || len(subs) != 1 {
		t.Fatalf("active subscriptions = %v, %v", subs, err)
	}
	claim := func(id string) state.Invocation {
		t.Helper()
		inv, err := store.ClaimInvocation(ctx, id, "invoice-test", 60)
		if err != nil {
			t.Fatal(err)
		}
		return inv
	}
	complete := func(inv state.Invocation) {
		t.Helper()
		if err := store.CompleteInvocationClaim(ctx, inv.ID, state.InvocationClaim{Attempt: inv.Attempts, ReplayGeneration: inv.ReplayGeneration}, nil); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{"succeeded-on-retry", "confirmed", "already-admitted", "awaiting-admission", "unconfirmed"} {
		res := e.Do(t, http.MethodPost, "/v1/events:publish", api.PublishEventRequest{ID: id, Source: "billing.us", Type: "invoice.paid", Data: json.RawMessage(`{"amount":200}`)}, nil)
		if res.Code != http.StatusAccepted {
			t.Fatalf("publish %s = %d %s", id, res.Code, res.Body)
		}
	}
	settleReleaseRecoveryReceipts(t, store)
	for _, id := range []string{"succeeded-on-retry", "confirmed", "already-admitted", "awaiting-admission", "unconfirmed"} {
		inv := claim(state.PublishedEventInvocationID(account.ID, "billing.us", id, subs[0].ID))
		if id != "unconfirmed" {
			if err := store.RecordReleaseEventExecutionAnswer(ctx, inv, failed); err != nil {
				t.Fatal(err)
			}
		}
		if id == "succeeded-on-retry" {
			if err := store.FailInvocation(ctx, inv.ID, "retry", time.Nanosecond, 3, state.WithInvocationClaim(inv)); err != nil {
				t.Fatal(err)
			}
			complete(claim(inv.ID))
			continue
		}
		if err := store.FailInvocation(ctx, inv.ID, "terminal failure", 0, 1, state.WithInvocationClaim(inv)); err != nil {
			t.Fatal(err)
		}
	}
	path := "/v1/deployments/" + failed + "/event-recovery/executions"
	if res := e.Do(t, http.MethodGet, path, nil, nil); res.Code != http.StatusConflict {
		t.Fatalf("preview before rollback = %d %s", res.Code, res.Body)
	}
	windows, err := store.DueReleaseEventExecutionWatches(ctx, 10)
	if err != nil || len(windows) != 1 {
		t.Fatalf("execution watch = %v, %v", windows, err)
	}
	if _, err := store.SampleReleaseEventExecutionWatch(ctx, windows[0]); err != nil {
		t.Fatal(err)
	}
	server.SweepReleaseEventWatchRollbacks(ctx)
	if err := store.MarkDeploymentLive(ctx, stable); err != nil {
		t.Fatal(err)
	}
	if err := server.CheckedRollbackSweep(ctx); err != nil {
		t.Fatal(err)
	}
	selections := map[string]string{}
	skips := map[string]int{}
	for after := ""; ; {
		res := e.Do(t, http.MethodGet, path+"?limit=1&after="+after, nil, nil)
		var preview api.ReleaseEventExecutionRecoveryPreview
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &preview) != nil || preview.RestoredDeploymentID != stable {
			t.Fatalf("preview = %d %s", res.Code, res.Body)
		}
		for reason, count := range preview.Skipped {
			skips[reason] += count
		}
		for _, item := range preview.Executions {
			selections[item.EventID] = preview.Selection
		}
		after = preview.NextCursor
		if after == "" {
			break
		}
	}
	if len(selections) != 3 || skips["succeeded"] != 1 || skips["unconfirmed"] != 1 {
		t.Fatalf("eligible = %v, skips = %v", selections, skips)
	}
	approve := func(id string) api.EventRecoveryJob {
		t.Helper()
		res := e.Do(t, http.MethodPost, path, api.ReleaseEventRecoveryRequest{Selection: selections[id]}, nil)
		var job api.EventRecoveryJob
		if res.Code != http.StatusAccepted || json.Unmarshal(res.Body.Bytes(), &job) != nil || job.SelectedCount != 1 {
			t.Fatalf("approval = %d %s", res.Code, res.Body)
		}
		return job
	}
	advance := func() {
		t.Helper()
		if did, err := store.ProcessNextEventRecovery(ctx, time.Now().Add(time.Second)); err != nil || !did {
			t.Fatalf("process approved recovery = %t, %v", did, err)
		}
	}
	item := func(id string) api.EventRecoveryItem {
		t.Helper()
		var page api.EventRecoveryItems
		res := e.Do(t, http.MethodGet, path+"/"+id+"/items", nil, nil)
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &page) != nil || len(page.Items) != 1 {
			t.Fatalf("recovery items = %d %s", res.Code, res.Body)
		}
		return page.Items[0]
	}
	success := approve("confirmed")
	if repeated := approve("confirmed"); repeated.ID != success.ID {
		t.Fatalf("approval created a second job = %+v", repeated)
	}
	advance()
	replay := claim(item(success.ID).ReplayInvocationID)
	if _, version, _, err := state.ResolveInvocationDispatch(ctx, store, replay, nil); err != nil || version.DeploymentID != stable {
		t.Fatalf("recovery target = %+v, %v", version, err)
	}
	complete(replay)
	if i := item(success.ID); i.Execution == nil || i.Execution.State != "succeeded" {
		t.Fatalf("successful recovery result = %+v", i)
	}
	admitted := approve("already-admitted")
	advance()
	queued := item(admitted.ID)
	if queued.ReplayInvocationID == "" {
		t.Fatalf("admitted replay = %+v", queued)
	}
	waiting := approve("awaiting-admission")
	if graphCutover {
		newer := create(0, api.ReleaseEventLossOnBreachAlert, "invoice.created")
		if _, err := store.PublishProjectReleaseSet(ctx, account.ID, app.ProjectID, scope, 1800,
			[]state.ProjectReleaseMember{{AppID: app.ID, DeploymentID: newer}}); err != nil {
			t.Fatal(err)
		}
		current, err := store.ListEventSubscriptionsForApp(ctx, app.ID)
		if err != nil {
			t.Fatal(err)
		}
		var enabledTypes []string
		for _, sub := range current {
			if sub.Enabled {
				enabledTypes = append(enabledTypes, sub.Type)
			}
		}
		if len(enabledTypes) != 1 || enabledTypes[0] != "invoice.created" {
			t.Fatalf("subscriptions after publishing production graph = %v", enabledTypes)
		}
		watch, err := store.ReadReleaseEventExecutionWatch(ctx, newer)
		if err != nil || watch == nil || watch.Rollback != nil {
			t.Fatalf("execution watch after publishing production graph = %+v, %v", watch, err)
		}
		var predecessor string
		if err := (*e.Pool()).QueryRow(ctx, `SELECT previous_deployment_id::text FROM release_event_windows
			WHERE app_id = $1 AND deployment_id = $2 AND closed_at IS NULL`, app.ID, newer).Scan(&predecessor); err != nil || predecessor != stable {
			t.Fatalf("production graph watch predecessor = %q, %v", predecessor, err)
		}
	} else {
		newer := create(0, "", "invoice.paid")
		if _, err := store.UpdateDeploymentTraffic(ctx, newer, 100, stable); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, _, err := state.ResolveInvocationDispatch(ctx, store, claim(queued.ReplayInvocationID), nil); !errors.Is(err, state.ErrConflict) {
		t.Fatalf("stale dispatch = %v", err)
	}
	advance()
	if i := item(waiting.ID); i.State != "skipped" || i.Reason != "target_unavailable" || i.ReplayInvocationID != "" {
		t.Fatalf("recovery after traffic changed = %+v", i)
	}
	if res := e.Do(t, http.MethodGet, "/v1/deployments/"+failed+"/timeline", nil, nil); res.Code != http.StatusOK {
		t.Fatalf("timeline = %d %s", res.Code, res.Body)
	} else {
		var timeline api.ReleaseTimeline
		if err := json.Unmarshal(res.Body.Bytes(), &timeline); err != nil || timeline.EventRecovery == nil || len(timeline.EventRecovery.ExecutionJobs) != 3 {
			t.Fatalf("timeline recovery = %s, %v", res.Body, err)
		}
	}
}
