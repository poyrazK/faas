//go:build !no_pg

package apidserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestReleaseEventLossAutomaticRollbackPostgres(t *testing.T) {
	for _, scenario := range []string{"verified", "newer release", "crossed release", "crossing during readiness", "incomplete"} {
		t.Run(scenario, func(t *testing.T) {
			e := setupPGHandler(t, api.PlanPro)
			e.s.WithRollbackArtifactVerifier(stubRollbackArtifactVerifier{})
			ctx := t.Context()
			store := e.store.(*state.PgStore)
			app, err := store.CreateApp(ctx, state.App{ID: uuid.NewString(), AccountID: e.acct.ID, Slug: "invoice-auto-restore", Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 5})
			if err != nil {
				t.Fatal(err)
			}
			create := func(threshold, traffic int, policy *api.ReleaseEventLossWatchPolicy) state.Deployment {
				t.Helper()
				config := &state.DeploymentEventSubscriptionConfig{EventLossWatch: policy,
					Subscriptions: []api.EventSubscriptionSpec{{Source: "billing.*", Type: "invoice.paid",
						Filter: fmt.Appendf(nil, `{"data":{"amount":{"$gt":%d}}}`, threshold)}},
				}
				d, err := store.CreateDeployment(state.ContextWithDeploymentEventSubscriptionConfig(ctx, config), state.Deployment{
					AppID: app.ID, Kind: state.DeploymentKindImage, Status: state.DeployPending, ImageDigest: fmt.Sprintf("sha256:%d", threshold),
					TrafficPercent: traffic, TrafficPercentExplicit: true,
				})
				if err != nil {
					t.Fatal(err)
				}
				if err := store.SetDeploymentRootfs(ctx, d.ID, "/tmp/r.ext4", "apps/invoice/"+d.ID+".ext4", 4096); err != nil {
					t.Fatal(err)
				}
				if err := store.MarkDeploymentLive(ctx, d.ID); err != nil {
					t.Fatal(err)
				}
				return d
			}
			publish := func(id string, amount int) {
				t.Helper()
				rec := e.do(t, http.MethodPost, "/v1/events:publish", api.PublishEventRequest{
					ID: id, Source: "billing.us", Type: "invoice.paid", Data: fmt.Appendf(nil, `{"amount":%d}`, amount),
				}, nil)
				if rec.Code != http.StatusAccepted {
					t.Fatalf("publish %s = %d %s", id, rec.Code, rec.Body)
				}
			}
			stable := create(100, 100, nil)
			candidate := create(200, 0, &api.ReleaseEventLossWatchPolicy{MinEvents: 2, OnBreach: api.ReleaseEventLossOnBreachRollback})
			path := "/v1/deployments/" + candidate.ID
			if _, err := store.UpdateDeploymentTraffic(ctx, candidate.ID, 100, stable.ID); err != nil {
				t.Fatal(err)
			}

			// Exercise the cold readiness handoff after the predecessor stops serving.
			if err := store.MarkDeploymentSuperseded(ctx, stable.ID); err != nil {
				t.Fatal(err)
			}
			publish("invoice-150", 150)
			publish("invoice-250", 250)
			if scenario == "incomplete" {
				publish("invoice-unknown", 180)
				if _, err := e.pool.Exec(ctx, `UPDATE event_fanout_outbox SET recipient_snapshot=NULL
 WHERE account_id=$1::uuid AND event_id='invoice-unknown'`, e.acct.ID); err != nil {
					t.Fatal(err)
				}
			}
			read := func() *api.ReleaseEventLossWatch {
				t.Helper()
				var status api.ResourceStatus
				res := e.do(t, http.MethodGet, path+"/status", nil, nil)
				if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &status) != nil ||
					status.EventLossWatch == nil || status.EventLossWatch.Rollback == nil {
					t.Fatalf("release status = %d %s", res.Code, res.Body)
				}
				return status.EventLossWatch
			}
			assertBlocked := func(code string) {
				t.Helper()
				w := read()
				if w.Rollback.Status != api.ReleaseEventLossRollbackBlocked || w.Rollback.Code != code {
					t.Fatalf("blocked watch want %s = %+v", code, w.Rollback)
				}
				var timeline api.ReleaseTimeline
				res := e.do(t, http.MethodGet, path+"/timeline", nil, nil)
				if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &timeline) != nil ||
					!eventLossRollbackTimelineHas(timeline, api.ReleaseEventEventLossRollbackBlocked) {
					t.Fatalf("blocked rollback timeline = %d %s", res.Code, res.Body)
				}
				d, err := store.DeploymentByID(ctx, stable.ID)
				if err != nil || d.TrafficPercent != 0 {
					t.Fatalf("blocked rollback changed stable traffic: %d, %v", d.TrafficPercent, err)
				}
			}
			e.s.sweepReleaseEventLossWatches(ctx, store)
			if scenario == "incomplete" {
				e.s.sweepReleaseEventWatchRollbacks(ctx)
				assertBlocked(state.CodeReleaseEventLossIncomplete)
				return
			}
			queued := read()
			if queued.OnBreach != api.ReleaseEventLossOnBreachRollback || queued.Rollback.Status != api.ReleaseEventLossRollbackPending ||
				len(queued.Examples) != 1 || queued.Examples[0].EventID != "invoice-150" {
				t.Fatalf("queued watch = %+v, rollback = %+v", queued, queued.Rollback)
			}

			switch scenario {
			case "newer release":
				newer := create(220, 0, nil)
				if _, err := store.UpdateDeploymentTraffic(ctx, newer.ID, 100, candidate.ID); err != nil {
					t.Fatal(err)
				}
				e.s.sweepReleaseEventWatchRollbacks(ctx)
				assertBlocked(state.CodeReleaseEventLossTargetChanged)
				return
			case "crossed release":
				completeEventLossTestReleaseCommand(t, store, e.acct.ID, app.ID, candidate.ID)
				e.s.sweepReleaseEventWatchRollbacks(ctx)
				assertBlocked(api.CodeRollbackCrossesRelease)
				return
			}
			var workers sync.WaitGroup
			for range 2 {
				workers.Go(func() { e.s.sweepReleaseEventWatchRollbacks(ctx) })
			}
			workers.Wait()
			requested := read()
			r := requested.Rollback
			if r.Status != api.ReleaseEventLossRollbackRequested || r.TargetID != stable.ID || r.OperationID == "" ||
				r.RequestedAt == nil || requested.RecoveryURL != "" {
				t.Fatalf("requested watch = %+v, rollback = %+v", requested, r)
			}
			op, err := store.GetCheckedRollback(ctx, e.acct.ID, app.ID, r.OperationID)
			if err != nil || op.Trigger != api.ReleaseEventLossRollbackTrigger || op.CurrentDeploymentID != candidate.ID || op.Status != "preparing" {
				t.Fatalf("checked rollback = %+v, %v", op, err)
			}
			var handoffs int
			if err := e.pool.QueryRow(ctx, `SELECT count(*) FROM notification_outbox
 WHERE channel=$1 AND payload::jsonb->>'deployment_id'=$2`, db.NotifySnapshotPrime, stable.ID).Scan(&handoffs); err != nil || handoffs != 1 {
				t.Fatalf("durable readiness handoffs=%d, %v", handoffs, err)
			}
			if err := store.MarkDeploymentLive(ctx, stable.ID); err != nil {
				t.Fatal(err)
			}
			if scenario == "crossing during readiness" {
				completeEventLossTestReleaseCommand(t, store, e.acct.ID, app.ID, candidate.ID)
			}
			if err := e.s.checkedRollbackSweep(ctx); err != nil {
				t.Fatal(err)
			}
			if scenario == "crossing during readiness" {
				assertBlocked(api.CodeRollbackCrossesRelease)
				return
			}
			verified := read()
			if verified.Rollback.Status != api.ReleaseEventLossRollbackVerified || verified.Rollback.OperationID != r.OperationID ||
				verified.RecoveryURL != path+"/event-recovery" {
				t.Fatalf("verified watch = %+v, rollback = %+v", verified, verified.Rollback)
			}
			d, err := store.DeploymentByID(ctx, stable.ID)
			if err != nil || d.TrafficPercent != 100 {
				t.Fatalf("predecessor traffic=%d, %v", d.TrafficPercent, err)
			}
			var timeline api.ReleaseTimeline
			res := e.do(t, http.MethodGet, path+"/timeline", nil, nil)
			if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &timeline) != nil ||
				timeline.Phase != api.ReleasePhaseRolledBack || !eventLossRollbackTimelineHas(timeline, api.ReleaseEventRollbackRequested) ||
				!eventLossRollbackTimelineHas(timeline, api.ReleaseEventRolledBack) {
				t.Fatalf("rollback timeline = %d %s", res.Code, res.Body)
			}
		})
	}
}

func eventLossRollbackTimelineHas(timeline api.ReleaseTimeline, kind string) bool {
	for _, event := range timeline.Events {
		if event.Kind == kind {
			return true
		}
	}
	return false
}

func completeEventLossTestReleaseCommand(t *testing.T, store *state.PgStore, acct, app, deployment string) {
	t.Helper()
	ctx := t.Context()
	task, err := store.CreateAppTask(ctx, state.CreateAppTaskParams{
		AccountID: acct, AppID: app, DeploymentID: deployment,
		Kind: state.AppTaskKindRelease, Command: []string{"bin/migrate"}, CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	claim, err := store.ClaimNextAppTask(ctx, "schedd", time.Now().UTC(), time.Minute)
	if err != nil || claim.ID != task.ID || claim.LeaseToken == nil {
		t.Fatalf("release command claim = %+v, %v", claim, err)
	}
	if _, err := store.MarkAppTaskRunning(ctx, task.ID, *claim.LeaseToken, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}
	exit := 0
	if _, err := store.CompleteAppTask(ctx, state.CompleteAppTaskParams{
		ID: task.ID, LeaseToken: *claim.LeaseToken, Status: state.AppTaskSucceeded, ExitCode: &exit, FinishedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
}
