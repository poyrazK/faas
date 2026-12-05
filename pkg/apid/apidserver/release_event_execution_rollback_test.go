//go:build !no_pg

package apidserver_test

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestReleaseEventExecutionAutomaticRollbackPostgres(t *testing.T) {
	for _, scenario := range []string{"verified", "undeclared predecessor", "newer release", "evidence lost during readiness", "both watches"} {
		t.Run(scenario, func(t *testing.T) {
			e := apidserver.SetupPGHandler(t, api.PlanPro)
			server := *e.S()
			server.WithRollbackArtifactVerifier(apidserver.StubRollbackArtifactVerifier{})
			store := (*e.Store()).(*state.PgStore)
			pool, ctx, account := *e.Pool(), t.Context(), *e.Acct()
			app, err := store.CreateApp(ctx, state.App{ID: uuid.NewString(), AccountID: account.ID, Slug: "invoice-terminal-rollback", Type: state.AppTypeApp, RAMMB: 512, MaxConcurrency: 5})
			if err != nil {
				t.Fatal(err)
			}
			create := func(traffic, threshold int, watched, declared bool) state.Deployment {
				t.Helper()
				intent := &state.DeploymentEventSubscriptionConfig{

					Subscriptions: []api.EventSubscriptionSpec{{Source: "billing.*", Type: "invoice.paid",
						Filter: fmt.Appendf(nil, `{"data":{"amount":{"$gt":%d}}}`, threshold)}},
				}
				if watched {
					budget := 0
					intent.EventExecutionWatch = &api.ReleaseEventExecutionWatchPolicy{
						MinEvents: 2, MaxFailedEvents: 10, OnBreach: api.ReleaseEventLossOnBreachRollback, MaxTerminalFailedEvents: &budget,
					}
					if scenario == "both watches" || scenario == "undeclared predecessor" {
						intent.EventLossWatch = &api.ReleaseEventLossWatchPolicy{MinEvents: 2, OnBreach: api.ReleaseEventLossOnBreachRollback}
					}
				}
				if !declared {
					intent = nil
				}
				d, err := store.CreateDeployment(state.ContextWithDeploymentEventSubscriptionConfig(ctx, intent), state.Deployment{
					AppID: app.ID, Kind: state.DeploymentKindImage, Status: state.DeployPending,
					ImageDigest: "sha256:" + uuid.NewString(), TrafficPercent: traffic, TrafficPercentExplicit: true,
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
			stable := create(100, 100, false, true)
			if scenario == "undeclared predecessor" {
				previous := stable
				stable = create(0, 100, false, false)
				if _, err := store.UpdateDeploymentTraffic(ctx, stable.ID, 100, previous.ID); err != nil {
					t.Fatal(err)
				}
			}
			threshold := 100
			if scenario == "both watches" {
				threshold = 200
			}
			candidate := create(0, threshold, true, true)
			if _, err := store.UpdateDeploymentTraffic(ctx, candidate.ID, 100, stable.ID); err != nil {
				t.Fatal(err)
			}

			// Exercise the cold readiness handoff after the predecessor stops serving.
			if err := store.MarkDeploymentSuperseded(ctx, stable.ID); err != nil {
				t.Fatal(err)
			}
			subs, err := store.ListEventSubscriptionsForApp(ctx, app.ID)
			if err != nil {
				t.Fatal(err)
			}
			var subscription string
			for _, sub := range subs {
				if sub.Enabled {
					subscription = sub.ID
				}
			}
			if subscription == "" {
				t.Fatal("no active subscription")
			}
			publish := func(id string, amount int) {
				t.Helper()
				rec := e.Do(t, http.MethodPost, "/v1/events:publish", api.PublishEventRequest{
					ID: id, Source: "billing.us", Type: "invoice.paid", Data: fmt.Appendf(nil, `{"amount":%d}`, amount),
				}, nil)
				if rec.Code != http.StatusAccepted {
					t.Fatalf("publish %s = %d %s", id, rec.Code, rec.Body)
				}
			}
			claim := func(id string) state.Invocation {
				t.Helper()
				inv, err := store.ClaimInvocation(ctx, state.PublishedEventInvocationID(account.ID, "billing.us", id, subscription), "terminal-rollback-fixture", 60)
				if err != nil {
					t.Fatal(err)
				}
				if err := store.RecordReleaseEventExecutionAnswer(ctx, inv, candidate.ID); err != nil {
					t.Fatal(err)
				}
				return inv
			}
			complete := func(inv state.Invocation) {
				t.Helper()
				if err := store.CompleteInvocationClaim(ctx, inv.ID, state.InvocationClaim{Attempt: inv.Attempts}, nil); err != nil {
					t.Fatal(err)
				}
			}
			windows, err := store.DueReleaseEventExecutionWatches(ctx, 10)
			if err != nil || len(windows) != 1 {
				t.Fatalf("due execution watches = %v, %v", windows, err)
			}
			sample := func() *api.ReleaseEventExecutionWatch {
				t.Helper()
				report, err := store.SampleReleaseEventExecutionWatch(ctx, windows[0])
				if err != nil || report == nil {
					t.Fatalf("sample = %+v, %v", report, err)
				}
				return report
			}
			path := "/v1/deployments/" + candidate.ID
			read := func() api.ResourceStatus {
				t.Helper()
				var status api.ResourceStatus
				rec := e.Do(t, http.MethodGet, path+"/status", nil, nil)
				if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &status) != nil || status.EventExecutionWatch == nil {
					t.Fatalf("release status = %d %s", rec.Code, rec.Body)
				}
				return status
			}
			assertTraffic := func(id string, expected int) {
				t.Helper()
				d, err := store.DeploymentByID(ctx, id)
				if err != nil || d.TrafficPercent != expected {
					t.Fatalf("traffic for %s = %d%%, want %d%%, %v", id, d.TrafficPercent, expected, err)
				}
			}
			publish("invoice-retry", 250)
			publish("invoice-good", 300)
			settleReleaseRecoveryReceipts(t, store)
			retry := claim("invoice-retry")
			if err := store.FailInvocation(ctx, retry.ID, "try again", time.Millisecond, 3, state.WithInvocationClaim(retry)); err != nil {
				t.Fatal(err)
			}
			complete(claim("invoice-good"))
			if r := sample(); r.Retried != 1 || r.FailedEvents != 1 || r.ConfirmedTerminalEvents != 1 || r.TerminalFailedEvents != 0 {
				t.Fatalf("transient failure evidence = %+v", r)
			}
			complete(claim("invoice-retry"))
			if r := sample(); r.ConfirmedTerminalEvents != 2 || r.TerminalFailedEvents != 0 {
				t.Fatalf("completed retry evidence = %+v", r)
			}
			server.SweepReleaseEventWatchRollbacks(ctx)
			if r := read().EventExecutionWatch; r.Rollback != nil {
				t.Fatalf("successful retry scheduled rollback: %+v", r.Rollback)
			}
			assertTraffic(candidate.ID, 100)

			publish("invoice-terminal", 250)
			if scenario == "both watches" {
				publish("invoice-unrouted", 150)
			}
			settleReleaseRecoveryReceipts(t, store)
			terminal := claim("invoice-terminal")
			if err := store.FailInvocation(ctx, terminal.ID, "handler rejected invoice", 0, 1, state.WithInvocationClaim(terminal)); err != nil {
				t.Fatal(err)
			}
			if r := sample(); r.ConfirmedTerminalEvents != 3 || r.TerminalFailedEvents != 1 ||
				r.AlertedAt == nil || r.Reason != "terminal_failure_budget_exceeded" {
				t.Fatalf("terminal breach = %+v", r)
			}
			if r := read().EventExecutionWatch.Rollback; r == nil || r.Status != api.ReleaseEventLossRollbackPending || r.TargetID != stable.ID {
				t.Fatalf("pending rollback = %+v", r)
			}
			if scenario == "newer release" {
				newer := create(0, 100, false, true)
				if _, err := store.UpdateDeploymentTraffic(ctx, newer.ID, 100, candidate.ID); err != nil {
					t.Fatal(err)
				}
				server.SweepReleaseEventWatchRollbacks(ctx)
				if r := read().EventExecutionWatch.Rollback; r == nil || r.Status != api.ReleaseEventLossRollbackBlocked || r.Code != state.CodeReleaseEventLossTargetChanged {
					t.Fatalf("stale rollback = %+v", r)
				}
				assertTraffic(newer.ID, 100)
				assertTraffic(stable.ID, 0)
				return
			}
			if scenario == "undeclared predecessor" {
				routing, err := store.DueReleaseEventLossWatches(ctx, 10)
				if err != nil || len(routing) != 1 {
					t.Fatalf("routing watches = %v, %v", routing, err)
				}
				r, err := store.SampleReleaseEventLossWatch(ctx, routing[0])
				if err != nil || r == nil || r.PredecessorID != stable.ID || r.Reason != "incomplete_evidence" ||
					r.Status != api.ReleaseEventLossWatchInconclusive || r.AlertedAt != nil {
					t.Fatalf("routing watch without stored predecessor rules = %+v, %v", r, err)
				}
			}
			if scenario == "both watches" {
				routing, err := store.DueReleaseEventLossWatches(ctx, 10)
				if err != nil || len(routing) != 1 {
					t.Fatalf("routing watches = %v, %v", routing, err)
				}
				if r, err := store.SampleReleaseEventLossWatch(ctx, routing[0]); err != nil || r == nil || r.LostEventCount != 1 {
					t.Fatalf("simultaneous routing breach = %+v, %v", r, err)
				}
			}
			var workers sync.WaitGroup
			for range 2 {
				workers.Go(func() { server.SweepReleaseEventWatchRollbacks(ctx) })
			}
			workers.Wait()
			requested := read()
			action := requested.EventExecutionWatch.Rollback
			if action == nil || action.Status != api.ReleaseEventLossRollbackRequested || action.OperationID != windows[0] ||
				action.Trigger != api.ReleaseEventExecutionRollbackTrigger {
				t.Fatalf("requested rollback = %+v", action)
			}
			if scenario == "both watches" && (requested.EventLossWatch == nil || requested.EventLossWatch.Rollback == nil ||
				requested.EventLossWatch.Rollback.OperationID != action.OperationID) {
				t.Fatalf("routing watch did not reuse checked rollback: %+v", requested.EventLossWatch)
			}
			var handoffs int
			if err := pool.QueryRow(ctx, `SELECT count(*) FROM notification_outbox
WHERE channel=$1 AND payload::jsonb->>'deployment_id'=$2`, db.NotifySnapshotPrime, stable.ID).Scan(&handoffs); err != nil || handoffs != 1 {
				t.Fatalf("readiness handoffs = %d, %v", handoffs, err)
			}
			if err := store.MarkDeploymentLive(ctx, stable.ID); err != nil {
				t.Fatal(err)
			}
			if scenario == "evidence lost during readiness" {
				if _, err := pool.Exec(ctx, "DELETE FROM invocation_attempt_history WHERE invocation_id = $1::uuid", terminal.ID); err != nil {
					t.Fatal(err)
				}
			}
			if err := server.CheckedRollbackSweep(ctx); err != nil {
				t.Fatal(err)
			}
			action = read().EventExecutionWatch.Rollback
			if scenario == "evidence lost during readiness" {
				if action == nil || action.Status != api.ReleaseEventLossRollbackBlocked || action.Code != state.CodeReleaseEventExecutionEvidenceIncomplete {
					t.Fatalf("rollback after missing evidence = %+v", action)
				}
				assertTraffic(candidate.ID, 100)
				assertTraffic(stable.ID, 0)
				return
			}
			if action == nil || action.Status != api.ReleaseEventLossRollbackVerified {
				t.Fatalf("verified rollback = %+v", action)
			}
			assertTraffic(stable.ID, 100)
			var timeline api.ReleaseTimeline
			rec := e.Do(t, http.MethodGet, path+"/timeline", nil, nil)
			if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &timeline) != nil || timeline.Phase != api.ReleasePhaseRolledBack {
				t.Fatalf("rollback timeline = %d %s", rec.Code, rec.Body)
			}
			var requests, verified int
			for _, event := range timeline.Events {
				switch event.Kind {
				case api.ReleaseEventRollbackRequested:
					requests++
				case api.ReleaseEventRolledBack:
					verified++
				}
			}
			if requests != 1 || verified != 1 {
				t.Fatalf("duplicate checked rollback timeline = %+v", timeline.Events)
			}
		})
	}
}
