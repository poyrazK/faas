package state_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routehealth"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func TestCheckedRollbackLiveTraffic(t *testing.T) {
	for _, scenario := range []string{"healthy", "breach", "recovery_breach", "insufficient", "changed", "wrong_generation", "verify_only",
		"latency_only", "latency_breach", "latency_spike", "latency_sparse", "latency_partial"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			s, pool, _ := pgStoreWithPool(t)
			exec := func(q string, args ...any) {
				t.Helper()
				if _, err := pool.Exec(ctx, q, args...); err != nil {
					t.Fatal(err)
				}
			}
			a, app, target, current := checkedRollbackFixture(t, s, false)
			policy := api.DefaultDatabaseSwitchHealthPolicy()
			policy.TimeoutSeconds = 600
			paths := state.RollbackHealthPaths(app)
			verified := state.WithRollbackHealth(ctx, policy, paths)
			latency := strings.HasPrefix(scenario, "latency_") || scenario == "breach"
			admit := state.WithRollbackTrafficChecks(verified, latency, scenario != "verify_only" && scenario != "latency_only")
			if _, err := s.CreateCheckedRollback(admit, a.ID, app.ID, target.ID, current.ID, "test"); !errors.Is(err, state.ErrRollbackMonitorChanged) {
				t.Fatalf("missing monitor %v", err)
			}
			rev, budget := int64(0), int64(500)
			cfg := api.SetRouteMonitorRequest{Enabled: true, ExpectedRevision: &rev, Routes: []api.RouteMonitorRoute{{Method: "POST", Path: "/checkout", Max5xxRateBPS: &budget, MaxP95MS: 500}}}
			if scenario == "latency_only" {
				cfg.Routes[0].Max5xxRateBPS = nil
			}
			if scenario == "latency_partial" || scenario == "breach" {
				cfg.Routes = append(cfg.Routes, api.RouteMonitorRoute{Method: "POST", Path: "/search", MaxP95MS: 250})
			}
			c, err := s.SetRouteMonitor(ctx, a.ID, app.ID, cfg)
			if err != nil {
				t.Fatal(err)
			}
			op, err := s.CreateCheckedRollback(admit, a.ID, app.ID, target.ID, current.ID, "test")
			if err != nil || op.LiveTraffic == nil || op.LiveTraffic.MonitorRevision != c.Revision || !op.CheckedRequest().VerifyLiveTraffic || op.CheckedRequest().VerifyLatency != latency {
				t.Fatalf("admission %+v %v", op, err)
			}
			if err = s.MarkDeploymentLive(ctx, target.ID); err != nil {
				t.Fatal(err)
			}
			read := func(id string) api.RollbackOperation {
				t.Helper()
				r, err := s.GetCheckedRollback(ctx, a.ID, app.ID, id)
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			if _, err = s.CommitCheckedRollback(ctx, read(op.ID)); err != nil {
				t.Fatal(err)
			}
			claim := func(id string) state.RollbackHealthClaim {
				t.Helper()
				claims, err := s.ClaimRollbackHealth(ctx, 1)
				if err != nil || len(claims) != 1 || claims[0].Operation.ID != id {
					t.Fatalf("missing claim %+v %v", claims, err)
				}
				return claims[0]
			}
			// Simulate elapsed time for both cutovers, keeping the pre-cutover
			// proof and gateway barrier specific to each operation.
			passProbes := func(id string, at time.Time) state.RollbackHealthClaim {
				t.Helper()
				r := read(id)
				r.CompletedAt = &at
				r.Verification.Current.StartedAt = at
				if h := r.PreCutoverHealth; h != nil {
					r.CreatedAt = at.Add(-time.Second)
					h.StartedAt, h.CheckedAt, h.Probes[0].CheckedAt = &at, &at, at
				}
				exec(`update deployments set rollout_completed_at=$2,promoted_at=$2 where id=$1`, r.TargetDeploymentID, at)
				exec(`update project_rollback_http_recovery set routing_committed_at=$2 where rollback_id=$1 and operation_id is null`, id, at)
				exec(`update deployment_rollback_operations set receipt=$2 where id=$1`, id, r)
				first := claim(id)
				run := *first.Operation.Verification.Current
				finish := time.Now().UTC()
				run.Status, run.Rounds, run.Successes, run.StableSince, run.FinishedAt = "passed", 3, 3, &run.StartedAt, &finish
				run.Probes = []api.DatabaseSwitchProbe{{Path: paths[0], Status: api.PromotionServingVerified, HTTPStatus: 204, ObservedDeploymentID: r.TargetDeploymentID, CheckedAt: finish}}
				waiting, err := s.FinishRollbackHealth(ctx, first, run)
				if err != nil || waiting.VerifiedProduction() || waiting.LiveTraffic.Status != "checking" {
					t.Fatalf("early success %+v %v", waiting, err)
				}
				return claim(id)
			}
			windows := routehealth.Windows(time.Now())
			at := windows[0].Start.Add(-2 * time.Second)
			work := passProbes(op.ID, at)
			observe := func() state.RollbackTrafficObservation {
				t.Helper()
				got, err := s.ObserveRollbackTraffic(ctx, work.Operation)
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			if got := observe(); got.Generation == 0 || got.Report.ObservationAnchor != nil {
				t.Fatalf("missing gateway barrier %+v", got)
			}
			exec(`update project_rollback_http_recovery set gateways_applied_at=$2 where rollback_id=$1`, op.ID, windows[0].Start)
			id := func(s string) pgtype.UUID { return pgtype.UUID{Bytes: uuid.MustParse(s), Valid: true} }
			request := func(deployment, path string, at time.Time, status, count, ms int32, longLived bool) {
				t.Helper()
				if err := sqlc.New().InsertRequestTelemetry(ctx, pool, sqlc.InsertRequestTelemetryParams{AccountID: id(a.ID), AppID: id(app.ID), DeploymentID: id(deployment), Method: "POST", Route: "POST " + path, Status: status, Count: count, LatencyMs: ms, LongLived: longLived, ReceivedAt: state.NewPgtypeTime(at), UaFamily: "__unknown__", ReferrerHost: "__none__", Country: "__unknown__", FlagEvidenceJson: "[]"}); err != nil {
					t.Fatal(err)
				}
			}
			sample := func(deployment, path string, at time.Time, status, count int32) {
				t.Helper()
				request(deployment, path, at, status, count, 1, false)
			}
			sample(target.ID, "/checkout", at, 503, 100)
			for i, w := range windows {
				ts := w.Start.Add(time.Second)
				if scenario == "healthy" {
					sample(current.ID, "/checkout", ts, 503, 100)
				}
				sample(target.ID, "/other", ts, 503, 100)
				if scenario == "breach" || scenario == "latency_partial" {
					request(target.ID, "/search", ts, 200, 100, 400, false)
				}
				if strings.HasPrefix(scenario, "latency_") {
					// HTTP 200 alone cannot establish the latency verdict.
					ms := int32(500)
					if scenario == "latency_breach" || scenario == "latency_spike" && i == 0 {
						ms = 750 + int32(i)
					}
					n := int32(100)
					if scenario == "latency_sparse" {
						n = 99
						request(target.ID, "/checkout", ts, 200, 50, 900, true)
					}
					request(target.ID, "/checkout", ts, 200, n, ms, false)
					continue
				}
				if scenario != "insufficient" {
					sample(target.ID, "/checkout", ts, 200, 30)
				}
				if scenario != "healthy" {
					sample(target.ID, "/checkout", ts, 503, 10)
				}
			}
			o := observe()
			stale := work
			stale.LeaseUntil = stale.LeaseUntil.Add(time.Second)
			if _, err := s.FinishRollbackTraffic(ctx, stale, o); !errors.Is(err, state.ErrConflict) {
				t.Fatalf("stale lease %v", err)
			}
			if scenario == "latency_partial" {
				o.Report.Routes = o.Report.Routes[:1]
			}
			if scenario == "wrong_generation" {
				o.Generation++
			}
			if scenario == "changed" {
				rev = c.Revision
				budget++
				if _, err := s.SetRouteMonitor(ctx, a.ID, app.ID, cfg); err != nil {
					t.Fatal(err)
				}
			}
			got, err := s.FinishRollbackTraffic(ctx, work, o)
			if err != nil {
				t.Fatal(err)
			}
			g := read(op.ID).LiveTraffic
			switch scenario {
			case "latency_only":
				if !got.VerifiedProduction() || g.MaxP95MS != 500 || len(g.P95LatencyMS) != 2 || g.P95LatencyMS[0] != 500 || g.P95LatencyMS[1] != 500 {
					t.Fatalf("threshold equality %+v", g)
				}
			case "latency_breach":
				if got.VerifiedProduction() || got.Verification.Current.Code != "live_latency_violated" || got.AutoUndoStatus != "skipped" ||
					g.Reason != "latency_budget_exceeded" || g.Path != "/checkout" || g.MaxP95MS != 500 ||
					len(g.P95LatencyMS) != 2 || g.P95LatencyMS[0] != 750 || g.P95LatencyMS[1] != 751 || len(g.LatencyRequests) != 2 || g.LatencyRequests[0] != 100 ||
					state.ConfirmRollbackTrafficFailure(got, observe(), time.Now()) {
					t.Fatalf("latency-only failure %+v, undo %s", g, got.AutoUndoStatus)
				}
				retry, err := s.RecheckRollbackHealth(ctx, a.ID, app.ID, op.ID, op.ID)
				if err != nil || !retry.LiveTraffic.VerifyLatency || retry.LiveTraffic.Status != "pending" || len(retry.LiveTraffic.P95LatencyMS) != 0 {
					t.Fatalf("latency retry %+v %v", retry.LiveTraffic, err)
				}
			case "latency_spike", "latency_sparse":
				if got.VerifiedProduction() || g.Status != "checking" || got.AutoUndoStatus != "" || scenario == "latency_sparse" && g.Reason != "insufficient_latency_requests" {
					t.Fatalf("incomplete latency evidence %+v", g)
				}
			case "healthy":
				if !got.VerifiedProduction() || !g.HasSettledWindows() {
					t.Fatalf("not verified %+v", g)
				}
			case "insufficient":
				if g.Status != "checking" || g.Reason != "insufficient_traffic" || got.AutoUndoStatus != "" {
					t.Fatalf("unsafe sparse traffic %+v", g)
				}
				exec(`update deployment_rollback_operations set production_verify_after=now(),receipt=jsonb_set(receipt,'{live_traffic,deadline}',to_jsonb(now()-interval '1 second')) where id=$1`, op.ID)
				got, err = s.FinishRollbackTraffic(ctx, claim(op.ID), o)
				if err != nil || got.Verification.Current.Code != "live_traffic_timeout" || got.AutoUndoStatus != "skipped" {
					t.Fatalf("timeout %+v %v", got, err)
				}
				retry, err := s.RecheckRollbackHealth(ctx, a.ID, app.ID, op.ID, op.ID)
				if err != nil || retry.LiveTraffic.Status != "pending" || retry.LiveTraffic.CheckedAt != nil {
					t.Fatalf("retry %+v %v", retry, err)
				}
				fresh, err := s.ObserveRollbackTraffic(ctx, retry)
				if err != nil || fresh.Report.Status != "unknown" || fresh.Report.ObservationAnchor.Before(retry.Verification.Current.StartedAt) {
					t.Fatalf("old windows reused %+v %v", fresh, err)
				}
			case "changed", "wrong_generation", "latency_partial":
				if g.Status != "failed" || got.AutoUndoStatus != "skipped" || got.VerifiedProduction() {
					t.Fatalf("stale observation %+v", got)
				}
			default:
				if g.Status != "failed" || got.Verification.Current.Code != "live_traffic_violated" || len(g.Requests) != 2 || g.Requests[0] != 40 || g.ServerErrors[1] != 10 || g.Path != "/checkout" {
					t.Fatalf("5xx evidence %+v", g)
				}
				if scenario == "verify_only" {
					if got.AutoUndoStatus != "" {
						t.Fatal("unexpected automatic undo")
					}
					return
				}
				confirmation := observe()
				if got.AutoUndoStatus != "pending" || !state.ConfirmRollbackTrafficFailure(got, confirmation, time.Now()) {
					t.Fatalf("breach %+v", got)
				}
				if state.ConfirmRollbackTrafficFailure(got, o, time.Now()) || state.ConfirmRollbackTrafficFailure(got, confirmation, time.Now().Add(time.Minute)) {
					t.Fatal("accepted replayed or stale evidence")
				}
				undoClaim := claim(op.ID)
				inventory, err := s.AppRollbackArtifacts(ctx, a.ID, app.ID, current.ID)
				if err != nil {
					t.Fatal(err)
				}
				admission := state.WithAutomaticRollbackUndo(ctx, undoClaim, inventory)
				admission = state.WithVerifiedRollback(admission, policy, paths, true)
				if _, err = s.CreateCheckedRollback(state.WithRollbackTrafficConfirmation(admission, confirmation), a.ID, app.ID, current.ID, target.ID, "undo"); !errors.Is(err, state.ErrAppRollbackUndoChanged) {
					t.Fatalf("accepted probe-only undo %v", err)
				}
				if latency {
					downgrade := state.WithRollbackLiveTraffic(admission, false)
					if _, err = s.CreateCheckedRollback(state.WithRollbackTrafficConfirmation(downgrade, confirmation), a.ID, app.ID, current.ID, target.ID, "undo"); !errors.Is(err, state.ErrAppRollbackUndoChanged) {
						t.Fatalf("removed recovery latency check %v", err)
					}
				}
				admission = state.WithRollbackTrafficChecks(admission, latency, false)
				if _, err = s.CreateCheckedRollback(admission, a.ID, app.ID, current.ID, target.ID, "undo"); !errors.Is(err, state.ErrAppRollbackUndoChanged) {
					t.Fatalf("missing confirmation %v", err)
				}
				child, err := s.CreateCheckedRollback(state.WithRollbackTrafficConfirmation(admission, confirmation), a.ID, app.ID, current.ID, target.ID, "undo")
				if err != nil || child.UndoOf != op.ID || child.PreCutoverHealth == nil || child.LiveTraffic == nil || child.LiveTraffic.MonitorRevision != g.MonitorRevision || child.LiveTraffic.RouteGeneration != 0 || child.UndoOnHealthFailure || child.UndoOnLiveTrafficFailure || read(op.ID).UndoOperationID != child.ID {
					t.Fatalf("protected undo %+v %v", child, err)
				}
				for _, w := range windows {
					sample(target.ID, "/checkout", w.Start.Add(2*time.Second), 200, 300)
				}
				if state.ConfirmRollbackTrafficFailure(got, observe(), time.Now()) {
					t.Fatal("accepted recovered traffic")
				}
				if child.Status == "preparing" {
					if err := s.MarkDeploymentLive(ctx, current.ID); err != nil {
						t.Fatal(err)
					}
				}
				prepared, err := state.StartRollbackPreCutover(ctx, s, a.ID, read(child.ID))
				if err != nil {
					t.Fatal(err)
				}
				probes := []api.DatabaseSwitchProbe{{Path: paths[0], Status: api.PromotionServingVerified, HTTPStatus: 204, ObservedDeploymentID: current.ID, CheckedAt: time.Now().UTC()}}
				if err := state.FinishRollbackPreCutover(ctx, s, prepared, probes, ""); err != nil {
					t.Fatal(err)
				}
				if _, err := s.CommitCheckedRollback(ctx, read(child.ID)); err != nil {
					t.Fatal(err)
				}
				windows = routehealth.Windows(time.Now())
				work = passProbes(child.ID, windows[0].Start.Add(-time.Second))
				if fresh := observe(); fresh.Generation <= g.RouteGeneration || fresh.Report.ObservationAnchor != nil {
					t.Fatalf("reused original gateway acknowledgment %+v", fresh)
				}
				exec(`update project_rollback_http_recovery set gateways_applied_at=$2 where rollback_id=$1`, child.ID, windows[0].Start)
				sample(current.ID, "/checkout", windows[0].Start.Add(-time.Second), 503, 200)
				for _, w := range windows {
					sample(current.ID, "/checkout", w.Start.Add(time.Second), 200, 100)
					if latency {
						request(current.ID, "/search", w.Start.Add(time.Second), 200, 100, 240, false)
					}
					if scenario == "recovery_breach" {
						sample(current.ID, "/checkout", w.Start.Add(time.Second), 503, 10)
					}
				}
				if _, err = s.FinishRollbackTraffic(ctx, work, observe()); err != nil {
					t.Fatal(err)
				}
				recovery, original := read(child.ID), read(op.ID)
				if latency && (!recovery.LiveTraffic.VerifyLatency || recovery.LiveTraffic.Path != "/search" || recovery.LiveTraffic.MaxP95MS != 250) {
					t.Fatalf("missing recovery latency evidence %+v", recovery.LiveTraffic)
				}
				if recovery.VerifiedProduction() != (scenario == "breach") || recovery.AutoUndoStatus != "" || recovery.UndoOperationID != "" ||
					original.Verification.Current.Code != "live_traffic_violated" || original.UndoOperationID != child.ID ||
					recovery.LiveTraffic.RouteGeneration <= original.LiveTraffic.RouteGeneration {
					t.Fatalf("recovery %+v, original %+v", recovery, original)
				}
				if scenario == "recovery_breach" && recovery.Verification.Current.Code != "live_traffic_violated" {
					t.Fatalf("lost recovery failure %+v", recovery.LiveTraffic)
				}
				if claims, err := s.ClaimRollbackHealth(ctx, 1); err != nil || len(claims) != 0 {
					t.Fatalf("unexpected recursive undo %+v %v", claims, err)
				}
			}
		})
	}
}
