package state_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/routehealth"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func TestPendingCheckedRollbackPageUsesQueueOrderAndScanBoundary(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	_, app, target, current := checkedRollbackFixture(t, s, false)
	stamp := time.Now().UTC().Truncate(time.Microsecond)
	// Use one queue timestamp to exercise the UUID tie-break. The last
	// operation arrived after the scan started and belongs to the next scan.
	if _, err := pool.Exec(ctx, `
		WITH pending AS (
		  SELECT gen_random_uuid() AS id, 'work-' || n || '-' || replace(queue, '_', '-') AS scope, n, queue
		  FROM generate_series(0, $4::int + 1) n
		  CROSS JOIN (VALUES ('progress'), ('restoration'), ('deadline_restoration')) lanes(queue)
		)
		INSERT INTO deployment_rollback_operations
		  (id, app_id, scope, target_deployment_id, current_deployment_id, status, receipt, updated_at)
		SELECT id, $1::uuid, scope, $2::uuid, $3::uuid, 'blocked',
		  jsonb_build_object('id', id, 'app_id', $1::uuid, 'scope', scope, 'target_deployment_id', $2::uuid,
		    'current_deployment_id', $3::uuid, 'status', 'blocked', 'progressive', queue <> 'progress', 'stages',
		    CASE WHEN queue = 'progress' THEN '[]'::jsonb ELSE '[{"traffic_percent":10}]'::jsonb END,
		    'code', CASE WHEN queue = 'deadline_restoration' THEN (ARRAY['rollback_cutover_expired',
		      'rollback_stage_gateway_timeout', 'rollback_stage_regression_timeout', 'rollback_stage_timeout'])[1 + n % 4] ELSE '' END),
		  CASE WHEN queue = 'deadline_restoration' THEN $5::timestamptz - interval '2 seconds'
		    WHEN queue = 'restoration' THEN $5::timestamptz - interval '1 second'
		    WHEN n <= $4 THEN $5::timestamptz ELSE $5::timestamptz + interval '1 second' END
		FROM pending`, app.ID, target.ID, current.ID, api.ServiceBindingCheckBatchSize, stamp); err != nil {
		t.Fatal(err)
	}
	page, err := s.ListPendingCheckedRollbackPage(ctx, state.PendingCheckedRollbackCursor{}, stamp, state.PendingRollbackProgress)
	if err != nil || len(page) != api.ServiceBindingCheckBatchSize {
		t.Fatalf("first page returned %d rows: %v", len(page), err)
	}
	last := page[len(page)-1].Cursor
	if !last.UpdatedAt.Equal(stamp) || last.ID == "" {
		t.Fatalf("cursor did not use the database queue key: %+v", last)
	}
	tail, err := s.ListPendingCheckedRollbackPage(ctx, last, stamp, state.PendingRollbackProgress)
	if err != nil || len(tail) != 1 || tail[0].Cursor.ID <= last.ID {
		t.Fatalf("second page did not continue through the tied timestamp: %+v %v", tail, err)
	}
	next, err := s.ListPendingCheckedRollbackPage(ctx, tail[0].Cursor, stamp.Add(time.Second), state.PendingRollbackProgress)
	if err != nil || len(next) != 1 || !next[0].Cursor.UpdatedAt.After(stamp) {
		t.Fatalf("the following scan cannot see the new row: %+v %v", next, err)
	}
	restores, err := s.ListPendingCheckedRollbackPage(ctx, state.PendingCheckedRollbackCursor{}, stamp, state.PendingRollbackRestoration)
	if err != nil || len(restores) != api.ServiceBindingCheckBatchSize {
		t.Fatalf("restore page returned %d rows: %v", len(restores), err)
	}
	for _, row := range restores {
		if row.Operation.ActiveRollbackStage() == nil || state.RollbackDeadlineStop(row.Operation.Code) || !row.Cursor.UpdatedAt.Before(stamp) {
			t.Fatalf("restoration scan selected a row from another queue: %+v", row)
		}
	}
	deadlines, err := s.ListPendingCheckedRollbackPage(ctx, state.PendingCheckedRollbackCursor{}, stamp, state.PendingRollbackDeadlineRestoration)
	if err != nil || len(deadlines) != api.ServiceBindingCheckBatchSize {
		t.Fatalf("deadline restoration page returned %d rows: %v", len(deadlines), err)
	}
	codes := make(map[string]bool)
	for _, row := range deadlines {
		if row.Operation.ActiveRollbackStage() == nil || !state.RollbackDeadlineStop(row.Operation.Code) {
			t.Fatalf("deadline restoration scan selected a row from another queue: %+v", row)
		}
		codes[row.Operation.Code] = true
	}
	if len(codes) != 4 {
		t.Fatalf("wrong deadline restoration codes: %v", codes)
	}
}

func TestClaimCheckedRollbackRestorations(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	other := state.NewPgStore(pool)
	_, app, target, current := checkedRollbackFixture(t, s, false)
	now := time.Now().UTC()
	seed := func(status, code string, stamp time.Time, stages []api.RollbackStage) string {
		t.Helper()
		op := api.RollbackOperation{ID: uuid.NewString(), AppID: app.ID, Scope: uuid.NewString(),
			TargetDeploymentID: target.ID, CurrentDeploymentID: current.ID, Status: status,
			Code: code, Progressive: true, Stages: stages, UpdatedAt: stamp, CreatedAt: stamp}
		if _, err := pool.Exec(ctx, `INSERT INTO deployment_rollback_operations
			(id, app_id, scope, target_deployment_id, current_deployment_id, status, receipt, updated_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, op.ID, app.ID, op.Scope, target.ID, current.ID, op.Status, op, stamp); err != nil {
			t.Fatal(err)
		}
		return op.ID
	}
	stages := []api.RollbackStage{{TrafficPercent: 50}}
	ordinary := seed("blocked", state.CodeRollbackStageHealthFailed, now.Add(-time.Minute), stages)
	stopped := seed("blocked", api.CodeRollbackCancelled, now, stages)
	if _, err := s.ClaimCheckedRollbackRestoration(ctx, "invalid"); !errors.Is(err, state.ErrInvalidArgument) {
		t.Fatalf("an invalid operation ID must not claim an unrelated split: %v", err)
	}
	// The HTTP path requests an exact operation and shares the worker queue.
	inline, err := s.ClaimCheckedRollbackRestoration(ctx, stopped)
	if err != nil || inline.Operation.ID != stopped {
		t.Fatalf("could not claim cancelled split without consuming the other one: %+v %v", inline, err)
	}
	if _, err = other.ClaimCheckedRollbackRestoration(ctx, stopped); !errors.Is(err, state.ErrCheckedRollbackChanged) {
		t.Fatalf("a second inline attempt claimed a worker's split: %v", err)
	}
	if err = s.FinishCheckedRollbackRestoration(ctx, inline); err != nil {
		t.Fatal(err)
	}
	if _, err = other.ClaimCheckedRollbackRestoration(ctx, stopped); !errors.Is(err, state.ErrCheckedRollbackChanged) {
		t.Fatalf("an inline retry skipped the cooldown: %v", err)
	}
	seed("blocked", api.CodeRollbackCutoverExpired, now, nil)
	complete := seed("complete", "", now, stages)
	if _, err := pool.Exec(ctx, `UPDATE deployment_rollback_operations SET rollback_health_after=$2 WHERE id=$1`, complete, now.Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	const batch = 4
	for i := range batch {
		seed("blocked", api.CodeRollbackCutoverExpired, now.Add(time.Duration(i)*time.Millisecond), stages)
	}
	claims, err := s.ClaimCheckedRollbackRestorations(ctx, batch)
	if err != nil || len(claims) != batch {
		t.Fatalf("first replica claimed %d due stops: %v", len(claims), err)
	}
	for _, c := range claims {
		if c.Operation.Code != api.CodeRollbackCutoverExpired || c.Operation.ActiveRollbackStage() == nil || !c.LeaseUntil.After(now) {
			t.Fatalf("unexpected priority claim: %+v", c)
		}
	}
	next, err := other.ClaimCheckedRollbackRestorations(ctx, batch)
	if err != nil || len(next) != 1 || next[0].Operation.ID != ordinary {
		t.Fatalf("second replica should claim only the available ordinary stop: %+v %v", next, err)
	}
	retry := claims[0]
	if _, err = other.ClaimCheckedRollbackRestoration(ctx, retry.Operation.ID); !errors.Is(err, state.ErrCheckedRollbackChanged) {
		t.Fatalf("an inline attempt bypassed the sweep's lease: %v", err)
	}
	if err := s.FinishCheckedRollbackRestoration(ctx, retry); err != nil {
		t.Fatal(err)
	}
	var due time.Time
	if err := pool.QueryRow(ctx, `SELECT rollback_health_after FROM deployment_rollback_operations WHERE id=$1`, retry.Operation.ID).Scan(&due); err != nil {
		t.Fatal(err)
	}
	if !due.After(now) || due.Equal(retry.LeaseUntil) {
		t.Fatalf("failed restoration was not moved to its retry window: due=%v lease=%v", due, retry.LeaseUntil)
	}
	if got, err := other.ClaimCheckedRollbackRestorations(ctx, batch); err != nil || len(got) != 0 {
		t.Fatalf("claimed a leased or cooling-down stop: %+v %v", got, err)
	}

	// A due retry no longer gets the first-attempt deadline priority.
	if _, err := pool.Exec(ctx, `UPDATE deployment_rollback_operations SET rollback_health_after=clock_timestamp()-interval '1 second' WHERE id=$1`, retry.Operation.ID); err != nil {
		t.Fatal(err)
	}
	waiting := seed("blocked", state.CodeRollbackStageHealthFailed, now.Add(-10*time.Second), stages)
	next, err = other.ClaimCheckedRollbackRestorations(ctx, 1)
	if err != nil || len(next) != 1 || next[0].Operation.ID != waiting {
		t.Fatalf("an eligible deadline retry overtook an older withdrawal: %+v %v", next, err)
	}
	next, err = s.ClaimCheckedRollbackRestorations(ctx, 1)
	if err != nil || len(next) != 1 || next[0].Operation.ID != retry.Operation.ID || next[0].LeaseUntil.Equal(retry.LeaseUntil) {
		t.Fatalf("due retry was not reclaimed with a new lease: %+v %v", next, err)
	}
	if err := s.FinishCheckedRollbackRestoration(ctx, retry); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT rollback_health_after FROM deployment_rollback_operations WHERE id=$1`, retry.Operation.ID).Scan(&due); err != nil || !due.Equal(next[0].LeaseUntil) {
		t.Fatalf("stale worker changed its replacement's lease: %v %v", due, err)
	}
}

func TestStopExpiredCheckedRollbackStages(t *testing.T) {
	s, pool, ctx := pgStoreWithPool(t)
	acct, app, target, current := checkedRollbackFixture(t, s, false)
	now := time.Now().UTC()
	seed := func(op api.RollbackOperation, updatedAt time.Time) string {
		t.Helper()
		op.ID, op.AppID, op.Scope = uuid.NewString(), app.ID, uuid.NewString()
		op.TargetDeploymentID, op.CurrentDeploymentID = target.ID, current.ID
		op.CreatedAt, op.UpdatedAt = updatedAt, updatedAt
		_, err := pool.Exec(ctx, `INSERT INTO deployment_rollback_operations
			(id, app_id, scope, target_deployment_id, current_deployment_id, status, receipt, updated_at)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`, op.ID, app.ID, op.Scope, target.ID, current.ID, op.Status, op, updatedAt)
		if err != nil {
			t.Fatal(err)
		}
		return op.ID
	}
	stage := func(deadline *time.Time) api.RollbackOperation {
		return api.RollbackOperation{Status: "ready", Progressive: true,
			Stages: []api.RollbackStage{{TrafficPercent: 50, Traffic: api.RollbackLiveTraffic{Deadline: deadline}}}}
	}
	expect := func(id, status, code string) api.RollbackOperation {
		t.Helper()
		op, err := s.GetCheckedRollback(ctx, acct.ID, app.ID, id)
		if err != nil || op.Status != status || op.Code != code || op.Restoration != nil {
			t.Fatalf("rollback %s: got %s/%s, want %s/%s, restoration=%v, err=%v", id, op.Status, op.Code, status, code, op.Restoration, err)
		}
		return op
	}

	olderUpdate := now.Add(-2 * time.Hour)
	for range 3 * api.ServiceBindingCheckBatchSize {
		seed(api.RollbackOperation{Status: "ready", PreCutoverHealth: &api.RollbackPreCutoverHealth{Status: "pending"}}, olderUpdate)
	}
	locked := seed(stage(new(now.Add(-time.Hour))), now)
	later := seed(stage(new(now.Add(-time.Minute))), olderUpdate)
	future := seed(stage(new(now.Add(time.Hour))), olderUpdate)
	noSplit := seed(api.RollbackOperation{Status: "ready", Progressive: true, CutoverDeadline: new(now.Add(-time.Hour))}, olderUpdate)
	expiredCutover := stage(new(now.Add(time.Hour)))
	expiredCutover.CutoverDeadline = new(now.Add(-time.Hour))
	cutover := seed(expiredCutover, now)
	stopped := expiredCutover
	stopped.Status, stopped.Code = "blocked", state.CodeRollbackStageHealthFailed
	blocked := seed(stopped, olderUpdate)
	due := []string{seed(stage(nil), now)}
	for range api.ServiceBindingCheckBatchSize - 2 {
		due = append(due, seed(stage(new(now.Add(-10*time.Minute))), now))
	}

	hold, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hold.Rollback(context.WithoutCancel(ctx)) }()
	if _, err = hold.Exec(ctx, "SELECT id FROM deployment_rollback_operations WHERE id=$1 FOR UPDATE", locked); err != nil {
		t.Fatal(err)
	}
	if _, err = hold.Exec(ctx, "SELECT id FROM apps WHERE id=$1 FOR UPDATE", app.ID); err != nil {
		t.Fatal(err)
	}
	bounded, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := s.StopExpiredCheckedRollbackStages(bounded); err != nil {
		t.Fatal(err)
	}
	for _, id := range due {
		expect(id, "blocked", "rollback_stage_gateway_timeout")
	}
	stoppedAt := expect(cutover, "blocked", api.CodeRollbackCutoverExpired).StoppedAt
	if stoppedAt == nil || stoppedAt.Before(now) || stoppedAt.After(time.Now()) {
		t.Fatalf("cutover expiry omitted its stop timestamp: %v", stoppedAt)
	}
	expect(blocked, "blocked", state.CodeRollbackStageHealthFailed)
	for _, id := range []string{locked, later, future, noSplit} {
		expect(id, "ready", "")
	}

	if err = hold.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	if err := s.StopExpiredCheckedRollbackStages(ctx); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{locked, later} {
		expect(id, "blocked", "rollback_stage_gateway_timeout")
	}
	if again := expect(cutover, "blocked", api.CodeRollbackCutoverExpired).StoppedAt; again == nil || !again.Equal(*stoppedAt) {
		t.Fatalf("expiry scan moved the recorded stop time: %v", again)
	}
}

func TestCheckedRollbackProgressive(t *testing.T) {
	s, pool, _ := pgStoreWithPool(t)
	ctx := t.Context()
	epochs := make(map[string]state.GatewayTrafficEpoch)
	reportGateway := func(t *testing.T, epoch state.GatewayTrafficEpoch) {
		t.Helper()
		if err := s.ReportGatewayTrafficRuntime(t.Context(), epoch, state.GatewayTrafficFeatures{
			RateCounterMode: "unwired", RetryCounterMode: "unwired", ProgressiveRollback: true,
		}); err != nil {
			t.Fatal(err)
		}
	}
	for _, node := range []string{"rollback-ack-a", "rollback-ack-b"} {
		if _, err := pool.Exec(ctx, `INSERT INTO compute_nodes(name,target_url,vpcpus,mem_mb,max_concurrency,admission_ceiling_mb,role,lifecycle,gateway_target_url)
			VALUES($1,'unix:///run/test.sock',2,1024,10,512,'compute-only','active','tcp://127.0.0.1:8080')`, node); err != nil {
			t.Fatal(err)
		}
		epoch, err := s.RegisterGatewayTrafficEpoch(ctx, node, uuid.NewString(), 0)
		if err != nil {
			t.Fatal(err)
		}
		epochs[node] = epoch
	}
	for _, scenario := range []string{"pass", "latency", "5xx", "cancel", "timeout", "gateway_timeout", "health", "health_pending", "monitor", "drift", "blocked", "expire", "defer", "cancel50", "late_stage_failure", "late_recovery_deadline", "expiry_scan", "expiry_cutover_scan", "expiry_cutover_latch", "expiry_cutover_legacy", "restoration_lease", "cancel_pending", "publish50_after_deadline", "publish100_after_deadline", "mixed_scope", "scope_changed_before_split",
		"guard_pass", "guard_latency", "guard_5xx", "guard_sparse", "guard_spike", "guard_latency_undo", "guard_latency_undo_slow",
		"guard_latency_undo_recovered", "guard_latency_undo_monitor", "guard_latency_undo_expired", "guard_latency_undo_gateway_restart", "guard_latency_undo_reack_during_probes",
		"guard_long_pass", "guard_long_latency", "guard_long_short_breach", "guard_long_spike"} {
		t.Run(scenario, func(t *testing.T) {
			ctx := t.Context()
			a, app, target, current := checkedRollbackFixture(t, s, false)
			exec := func(query string, args ...any) {
				t.Helper()
				if _, err := pool.Exec(ctx, query, args...); err != nil {
					t.Fatal(err)
				}
			}
			policy := api.DefaultDatabaseSwitchHealthPolicy()
			latencyUndo := strings.HasPrefix(scenario, "guard_latency_undo")
			if latencyUndo {
				policy.TimeoutSeconds = 600
			}
			admit := state.WithProgressiveRollback(state.WithRollbackHealth(ctx, policy, []string{"/"}))
			if scenario == "late_recovery_deadline" {
				admit = state.WithRollbackCutoverWithin(admit, 120)
			}
			rev, budget := int64(0), int64(500)
			guarded := strings.HasPrefix(scenario, "guard_")
			long := strings.HasPrefix(scenario, "guard_long_")
			latePublish := strings.HasPrefix(scenario, "publish")
			if guarded {
				admit = state.WithRollbackRegressionGuard(admit)
				budget = 1000
			}
			if long {
				admit = state.WithRollbackTrafficWindow(admit, api.RollbackExtendedTrafficWindowSeconds)
			}
			if latencyUndo {
				admit = state.WithRollbackLatencyUndo(admit)
			}
			cfg := api.SetRouteMonitorRequest{Enabled: true, ExpectedRevision: &rev, Routes: []api.RouteMonitorRoute{{Method: "POST", Path: "/checkout", MaxP95MS: 500}}}
			set := func() {
				t.Helper()
				c, err := s.SetRouteMonitor(ctx, a.ID, app.ID, cfg)
				if err != nil {
					t.Fatal(err)
				}
				rev = c.Revision
			}
			set()
			create := func() (api.RollbackOperation, error) {
				return s.CreateCheckedRollback(admit, a.ID, app.ID, target.ID, current.ID, "progressive")
			}
			if _, err := create(); !errors.Is(err, state.ErrRollbackMonitorChanged) {
				t.Fatalf("missing 5xx budget: %v", err)
			}
			cfg.Routes[0].Max5xxRateBPS = &budget
			set()
			if scenario == "mixed_scope" {
				exec("UPDATE deployments SET scope='production' WHERE id=$1", current.ID)
				before, err := s.DeploymentByID(ctx, target.ID)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := create(); !errors.Is(err, state.ErrProgressiveRollbackScopeMismatch) {
					t.Fatalf("mixed-scope progressive rollback was admitted: %v", err)
				}
				if _, err := s.CheckedRollbackForTarget(ctx, target.ID); !errors.Is(err, state.ErrNotFound) {
					t.Fatalf("rejected rollback left a pending operation: %v", err)
				}
				d, err := s.DeploymentByID(ctx, target.ID)
				if err != nil || d.Status != before.Status || d.TrafficPercent != before.TrafficPercent {
					t.Fatalf("rejected rollback prepared its target: %+v %v", d, err)
				}
				// Ordinary checked rollback can still replace the serving scope in one cutover.
				if _, err := s.CreateCheckedRollback(ctx, a.ID, app.ID, target.ID, current.ID, "ordinary"); err != nil {
					t.Fatalf("mixed-scope ordinary rollback: %v", err)
				}
				return
			}
			op, err := create()
			if err != nil || !op.CheckedRequest().Progressive || !op.CheckedRequest().VerifyLatency || !op.CheckedRequest().VerifyBeforeCutover ||
				op.CheckedRequest().GuardRegressions != guarded || op.CheckedRequest().UndoOnLatencyFailure != latencyUndo {
				t.Fatalf("admit %+v %v", op, err)
			}
			// Claims are fleet-wide. Keep verification work queued by this
			// case out of the gateway-barrier assertions in later cases.
			t.Cleanup(func() {
				cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				defer cancel()
				if _, err := pool.Exec(cleanup, `UPDATE deployment_rollback_operations
					SET rollback_health_after=NULL WHERE id=$1 AND rollback_health_after IS NOT NULL`, op.ID); err != nil {
					t.Error(err)
				}
			})
			if latencyUndo {
				_, err := pool.Exec(ctx, "UPDATE deployment_rollback_operations SET receipt=receipt-'undo_on_latency_failure' WHERE id=$1", op.ID)
				var check *pgconn.PgError
				if !errors.As(err, &check) || check.ConstraintName != "preserve_rollback_latency_undo" {
					t.Fatalf("old writer could drop latency recovery consent: %v", err)
				}
			}
			if long && op.CheckedRequest().TrafficWindowSeconds != api.RollbackExtendedTrafficWindowSeconds {
				t.Fatal("the traffic window was not pinned to the request")
			}
			if scenario == "guard_long_pass" {
				_, err := pool.Exec(ctx, "UPDATE deployment_rollback_operations SET receipt=receipt-'traffic_window_seconds' WHERE id=$1", op.ID)
				var check *pgconn.PgError
				if !errors.As(err, &check) || check.ConstraintName != "preserve_rollback_traffic_window" {
					t.Fatalf("old writer could remove the window: %v", err)
				}
			}
			if scenario == "pass" {
				// The previous worker replaces the public receipt on cutover.
				// A basic progressive rollback must reject the write even without a regression guard.
				_, err := pool.Exec(ctx, "UPDATE deployment_rollback_operations SET status='complete', receipt=jsonb_build_object('id',id,'status','complete') WHERE id=$1", op.ID)
				var check *pgconn.PgError
				if !errors.As(err, &check) || check.ConstraintName != "preserve_progressive_rollback" {
					t.Fatalf("old writer could complete the rollback without its stages: %v", err)
				}
			}
			if scenario == "guard_pass" {
				_, err := pool.Exec(ctx, "UPDATE deployment_rollback_operations SET receipt=receipt-'guard_regressions' WHERE id=$1", op.ID)
				var check *pgconn.PgError
				if !errors.As(err, &check) || check.ConstraintName != "preserve_rollback_regression_guard" {
					t.Fatalf("old writer could remove the guard: %v", err)
				}
			}
			read := func() api.RollbackOperation {
				t.Helper()
				r, err := s.GetCheckedRollback(ctx, a.ID, app.ID, op.ID)
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			weights := func(percent int) {
				t.Helper()
				for id, want := range map[string]int{target.ID: percent, current.ID: 100 - percent} {
					d, err := s.DeploymentByID(ctx, id)
					if err != nil || d.TrafficPercent != want || want > 0 && d.Status != state.DeployLive {
						t.Fatalf("weight %s = %d (%s), want %d: %v", id, d.TrafficPercent, d.Status, want, err)
					}
				}
			}
			probes := func() []api.DatabaseSwitchProbe {
				return []api.DatabaseSwitchProbe{{Path: "/", HTTPStatus: 204, Status: api.PromotionServingVerified, ObservedDeploymentID: target.ID, CheckedAt: time.Now().UTC()}}
			}
			if err = s.MarkDeploymentLive(ctx, target.ID); err != nil {
				t.Fatal(err)
			}
			claimed, err := state.StartRollbackPreCutover(ctx, s, a.ID, read())
			if err != nil {
				t.Fatal(err)
			}
			if err = state.FinishRollbackPreCutover(ctx, s, claimed, probes(), ""); err != nil {
				t.Fatal(err)
			}
			for _, epoch := range epochs {
				reportGateway(t, epoch)
			}
			ready := read()
			if scenario == "scope_changed_before_split" {
				exec("UPDATE deployments SET scope='production' WHERE id=$1", current.ID)
				if _, err := s.CommitCheckedRollback(ctx, ready); !errors.Is(err, state.ErrProgressiveRollbackScopeMismatch) {
					t.Fatalf("prepared rollback published a mixed-scope split: %v", err)
				}
				weights(0)
				if got := read(); got.ActiveRollbackStage() != nil {
					t.Fatalf("prepared rollback recorded a mixed-scope split: %+v", got)
				}
				return
			}
			if scenario == "pass" {
				// An old binary can refresh reported_at, but it cannot report
				// support for the new boot after replacing a capable gateway.
				const node = "rollback-ack-b"
				epoch, err := s.RegisterGatewayTrafficEpoch(ctx, node, uuid.NewString(), epochs[node].Generation)
				if err != nil {
					t.Fatal(err)
				}
				epochs[node] = epoch
				exec("UPDATE gateway_traffic_runtime_observations SET reported_at=clock_timestamp() WHERE node_name=$1", node)
				if got, err := s.CommitCheckedRollback(ctx, ready); !errors.Is(err, state.ErrProgressiveRollbackGatewaysUnavailable) || got.ActiveRollbackStage() != nil {
					t.Fatalf("old gateway authorized a split: %+v %v", got, err)
				}
				weights(0)
				reportGateway(t, epoch)
			}
			ten, err := s.CommitCheckedRollback(ctx, ready)
			if err != nil || ten.ActiveRollbackStage() == nil || ten.AuditID != "" || ten.Verification.Current != nil {
				t.Fatalf("10 percent: %+v %v", ten, err)
			}
			weights(10)
			if long {
				stage := ten.Stages[0]
				if stage.Traffic.Deadline == nil || stage.Traffic.Deadline.Sub(stage.StartedAt) != api.RollbackExtendedTrafficStageTimeout {
					t.Fatalf("stage deadline leaves no time for extended windows: %+v", stage.Traffic.Deadline)
				}
			}
			payload := func(route *api.RollbackRouting, percent int) db.DeploymentRouteChangedPayload {
				t.Helper()
				if route == nil || route.Generation <= 0 {
					t.Fatal("missing routing generation")
				}
				return db.DeploymentRouteChangedPayload{AppID: app.ID, DeploymentID: target.ID,
					PredecessorID: current.ID, TargetPercent: &percent, Generation: route.Generation}
			}
			ack := func(route db.DeploymentRouteChangedPayload, node string) error {
				_, _, err := s.AcknowledgeProjectRollbackRouteForBoot(ctx, route, epochs[node])
				return err
			}
			confirm := func(route db.DeploymentRouteChangedPayload) {
				t.Helper()
				for _, node := range []string{"rollback-ack-a", "rollback-ack-b"} {
					if err := ack(route, node); err != nil {
						t.Fatal(err)
					}
				}
			}
			firstRoute := payload(ten.Stages[0].Routing, 10)
			if guarded && (ten.Stages[0].RegressionGuard == nil || ten.Stages[0].RegressionGuard.Reason != "awaiting_gateways") {
				t.Fatal("regression guard did not wait for gateway acknowledgement")
			}
			if scenario == "pass" {
				listener, err := pool.Acquire(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer listener.Release()
				if _, err := listener.Exec(ctx, "LISTEN "+db.NotifyProjectRollbackRouteChanged); err != nil {
					t.Fatal(err)
				}
				exec("UPDATE project_rollback_http_recovery SET next_notify_at=clock_timestamp() WHERE rollback_id=$1", op.ID)
				if err := s.ReplayProjectRollbackRoutes(ctx); err != nil {
					t.Fatal(err)
				}
				wait, cancel := context.WithTimeout(ctx, 2*time.Second)
				defer cancel()
				for {
					n, err := listener.Conn().WaitForNotification(wait)
					if err != nil {
						t.Fatal(err)
					}
					replayed, err := db.ParseDeploymentRouteChangedPayload(n.Payload)
					if err != nil {
						t.Fatal(err)
					}
					if replayed.AppID == app.ID {
						if replayed.Generation != firstRoute.Generation || replayed.TargetPercent == nil || *replayed.TargetPercent != 10 || replayed.PredecessorID != current.ID {
							t.Fatalf("replayed the wrong split %+v", replayed)
						}
						break
					}
				}
			}
			if _, err = s.CommitCheckedRollback(ctx, ready); !errors.Is(err, state.ErrCheckedRollbackChanged) {
				t.Fatalf("stale worker: %v", err)
			}
			if _, err = s.CommitCheckedRollback(ctx, read()); !errors.Is(err, state.ErrCheckedRollbackChanged) {
				t.Fatalf("missing stage probe: %v", err)
			}
			check := func() api.RollbackOperation {
				t.Helper()
				r, err := s.CommitRollbackStage(ctx, read(), probes())
				if err != nil {
					t.Fatal(err)
				}
				return r
			}
			if r := check(); r.ActiveRollbackStage() == nil || r.Stages[0].Traffic.Status != "checking" {
				t.Fatalf("missing telemetry %+v", r)
			}
			if _, err = s.CommitRollbackStage(ctx, ten, probes()); !errors.Is(err, state.ErrCheckedRollbackChanged) {
				t.Fatalf("stale stage %v", err)
			}
			if stage := read().ActiveRollbackStage(); stage.Successes != 0 || stage.Routing.Confirmed() {
				t.Fatalf("counted probes before acknowledgement: %+v", stage)
			}
			if err := ack(payload(ten.Stages[0].Routing, 50), "rollback-ack-a"); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("accepted a mismatched split: %v", err)
			}
			if err := ack(firstRoute, "rollback-ack-a"); err != nil {
				t.Fatal(err)
			}
			if stage := read().ActiveRollbackStage(); stage.Routing.Confirmed() || stage.Routing.AcknowledgedGateways != 1 {
				t.Fatalf("acknowledged with an incomplete roster: %+v", stage.Routing)
			}
			if scenario != "gateway_timeout" {
				confirm(firstRoute)
			}
			if scenario == "pass" {
				const replaced = "rollback-ack-b"
				previous := epochs[replaced]
				epoch, err := s.RegisterGatewayTrafficEpoch(ctx, replaced, uuid.NewString(), previous.Generation)
				if err != nil {
					t.Fatal(err)
				}
				epochs[replaced] = epoch
				reportGateway(t, epoch)
				if stage := read().ActiveRollbackStage(); stage.Routing.Confirmed() || stage.Routing.AcknowledgedGateways != 1 {
					t.Fatalf("replacement inherited its predecessor's acknowledgement: %+v", stage.Routing)
				}
				if _, _, err := s.AcknowledgeProjectRollbackRouteForBoot(ctx, firstRoute, previous); !errors.Is(err, state.ErrNotFound) {
					t.Fatalf("previous boot could acknowledge the split: %v", err)
				}
				if err := ack(firstRoute, replaced); err != nil {
					t.Fatal(err)
				}
				if stage := read().ActiveRollbackStage(); !stage.Routing.Confirmed() || stage.Routing.AcknowledgedGateways != 2 {
					t.Fatalf("replacement acknowledgement did not confirm the split: %+v", stage.Routing)
				}
				exec(`INSERT INTO compute_nodes(name,target_url,vpcpus,mem_mb,max_concurrency,admission_ceiling_mb,role,lifecycle,gateway_target_url)
					VALUES('rollback-ack-new','unix:///run/test.sock',2,1024,10,512,'compute-only','active','tcp://127.0.0.1:8080')`)
				if stage := read().ActiveRollbackStage(); stage.Routing.Confirmed() || stage.Routing.ExpectedGateways != 3 {
					t.Fatalf("gateway joined without acknowledgement %+v", stage.Routing)
				}
				joined, err := s.RegisterGatewayTrafficEpoch(ctx, "rollback-ack-new", uuid.NewString(), 0)
				if err != nil {
					t.Fatal(err)
				}
				epochs[joined.NodeName] = joined
				reportGateway(t, joined)
				if err := ack(firstRoute, joined.NodeName); err != nil {
					t.Fatal(err)
				}
				if stage := read().ActiveRollbackStage(); !stage.Routing.Confirmed() || stage.Routing.AcknowledgedGateways != 3 {
					t.Fatalf("new gateway did not join the barrier %+v", stage.Routing)
				}
				exec("UPDATE compute_nodes SET lifecycle='retired' WHERE name='rollback-ack-new'")
				delete(epochs, joined.NodeName)
			}
			weights(10)
			stop := func(code string) {
				t.Helper()
				r := read()
				if r.Status != "failed" || r.Code != code || r.AuditID != "" || r.Stages[len(r.Stages)-1].RestoredAt != nil ||
					r.Restoration == nil || r.Restoration.Status != "awaiting_gateways" {
					t.Fatalf("expected restoration for %s: %+v", code, r)
				}
				weights(0)
				if err := ack(firstRoute, "rollback-ack-b"); !errors.Is(err, state.ErrNotFound) {
					t.Fatalf("old split acknowledged after restoration: %v", err)
				}
				confirm(payload(r.Restoration, 0))
				if restored := read(); !restored.Restoration.Confirmed() || restored.Stages[len(restored.Stages)-1].RestoredAt == nil {
					t.Fatalf("unconfirmed restoration %+v", restored)
				}
			}
			switch scenario {
			case "restoration_lease":
				if err := state.DeferRollbackStageRestore(ctx, s, read(), state.CodeRollbackStageHealthFailed, nil); err != nil {
					t.Fatal(err)
				}
				claim := func() state.CheckedRollbackRestorationClaim {
					t.Helper()
					claims, err := s.ClaimCheckedRollbackRestorations(ctx, api.ServiceBindingCheckBatchSize)
					if err != nil {
						t.Fatal(err)
					}
					for _, c := range claims {
						if c.Operation.ID == op.ID {
							return c
						}
					}
					t.Fatal("stopped split was not claimed")
					return state.CheckedRollbackRestorationClaim{}
				}
				first := claim()
				exec("UPDATE deployment_rollback_operations SET rollback_health_after=clock_timestamp()-interval '1 second' WHERE id=$1", op.ID)
				second := claim()
				if err := s.UpdateCheckedRollback(state.WithCheckedRollbackRestorationClaim(ctx, first), first.Operation, "failed", first.Operation.Code, nil); !errors.Is(err, state.ErrCheckedRollbackChanged) {
					t.Fatalf("expired claimant could restore after a replacement was assigned: %v", err)
				}
				weights(10)
				if err := s.UpdateCheckedRollback(state.WithCheckedRollbackRestorationClaim(ctx, second), second.Operation, "failed", second.Operation.Code, nil); err != nil {
					t.Fatal(err)
				}
				if err := s.FinishCheckedRollbackRestoration(ctx, second); err != nil {
					t.Fatal(err)
				}
				stop(state.CodeRollbackStageHealthFailed)
				var due *time.Time
				if err := pool.QueryRow(ctx, "SELECT rollback_health_after FROM deployment_rollback_operations WHERE id=$1", op.ID).Scan(&due); err != nil || due != nil {
					t.Fatalf("completed restoration kept a lease or retry: %v %v", due, err)
				}
				return
			case "expiry_scan":
				exec("UPDATE deployment_rollback_operations SET receipt=jsonb_set(receipt, '{stages,0,traffic,deadline}', to_jsonb($2::timestamptz)) WHERE id=$1", op.ID, time.Now().Add(-time.Second))
				if err := s.StopExpiredCheckedRollbackStages(ctx); err != nil {
					t.Fatal(err)
				}
				held := read()
				if held.Status != "blocked" || held.Code != "rollback_stage_timeout" || held.Restoration != nil {
					t.Fatalf("expected a durable stage timeout after gateway acknowledgement: %+v", held)
				}
				weights(10)
				if err := s.UpdateCheckedRollback(ctx, held, "failed", held.Code, held.Blockers); err != nil {
					t.Fatal(err)
				}
				stop("rollback_stage_timeout")
				return
			case "expiry_cutover_scan", "expiry_cutover_latch", "expiry_cutover_legacy":
				expiredAt := time.Now().UTC()
				exec("UPDATE deployment_rollback_operations SET receipt=jsonb_set(receipt, '{cutover_deadline}', to_jsonb($2::timestamptz)) WHERE id=$1", op.ID, expiredAt.Add(-time.Second))
				if scenario == "expiry_cutover_latch" {
					if err := state.DeferRollbackStageRestore(ctx, s, read(), api.CodeRollbackCutoverExpired, nil); err != nil {
						t.Fatal(err)
					}
				} else if err := s.StopExpiredCheckedRollbackStages(ctx); err != nil {
					t.Fatal(err)
				}
				held := read()
				if held.Status != "blocked" || held.Code != api.CodeRollbackCutoverExpired ||
					held.StoppedAt == nil || held.StoppedAt.Before(expiredAt) || held.Restoration != nil {
					t.Fatalf("expiry did not record its stop before restoration: %+v", held)
				}
				stoppedAt := *held.StoppedAt
				if scenario == "expiry_cutover_legacy" {
					exec("UPDATE deployment_rollback_operations SET receipt=receipt-'stopped_at' WHERE id=$1", op.ID)
					held = read()
					stoppedAt = held.UpdatedAt
				}
				weights(10)
				if err := s.UpdateCheckedRollback(ctx, held, "failed", held.Code, held.Blockers); err != nil {
					t.Fatal(err)
				}
				stop(api.CodeRollbackCutoverExpired)
				if final := read(); final.StoppedAt == nil || !final.StoppedAt.Equal(stoppedAt) {
					t.Fatalf("restoration lost the recorded stop time: got %v, want %v", final.StoppedAt, stoppedAt)
				}
				return
			case "late_recovery_deadline":
				before := read()
				if before.CutoverDeadline == nil || before.CutoverExpired(time.Now()) {
					t.Fatalf("expected a future cutover deadline: %v", before.CutoverDeadline)
				}
				blockers := []api.BindingCheckFinding{{Code: state.CodeRollbackStageHealthFailed, DeploymentID: target.ID}}
				if err := state.DeferRollbackStageRestore(ctx, s, before, state.CodeRollbackStageHealthFailed, blockers); err != nil {
					t.Fatal(err)
				}
				held := read()
				if held.Status != "blocked" || held.Code != state.CodeRollbackStageHealthFailed || len(held.Blockers) != 1 {
					t.Fatalf("missing initial stop: %+v", held)
				}
				weights(10)
				exec("UPDATE deployment_rollback_operations SET receipt=jsonb_set(receipt, '{cutover_deadline}', to_jsonb($2::timestamptz)) WHERE id=$1", op.ID, time.Now().Add(-time.Second))
				if err := s.StopExpiredCheckedRollbackStages(ctx); err != nil {
					t.Fatal(err)
				}
				held = read()
				// An older worker may still request an expiry transition.
				if err := s.UpdateCheckedRollback(ctx, held, "failed", api.CodeRollbackCutoverExpired, nil); err != nil {
					t.Fatal(err)
				}
				stop(state.CodeRollbackStageHealthFailed)
				if got := read(); !slices.Equal(got.Blockers, blockers) {
					t.Fatalf("restoration discarded the original blockers: %+v", got.Blockers)
				}
				return
			case "late_stage_failure":
				failedProbe := read()
				fresh := check()
				if stage := fresh.ActiveRollbackStage(); fresh.Status != "ready" || stage == nil ||
					stage.TrafficPercent != 10 || stage.Successes != 1 || !fresh.UpdatedAt.After(failedProbe.UpdatedAt) {
					t.Fatalf("healthy round did not update the active 10%% stage: %+v", fresh)
				}
				wrongGeneration := read()
				wrongGeneration.ActiveRollbackStage().Routing.Generation++
				if err := state.DeferRollbackStageRestore(ctx, s, wrongGeneration, state.CodeRollbackStageHealthFailed, nil); !errors.Is(err, state.ErrCheckedRollbackChanged) {
					t.Fatalf("accepted a failure from another routing generation: %v", err)
				}
				if err := state.DeferRollbackStageRestore(ctx, s, failedProbe, state.CodeRollbackStageHealthFailed, nil); err != nil {
					t.Fatal(err)
				}
				held := read()
				if held.Status != "blocked" || held.Code != state.CodeRollbackStageHealthFailed || held.Restoration != nil {
					t.Fatalf("failed probe did not stop the same split: %+v", held)
				}
				weights(10)
				for _, snapshot := range []api.RollbackOperation{fresh, held} {
					if _, err := s.CommitRollbackStage(ctx, snapshot, probes()); !errors.Is(err, state.ErrCheckedRollbackChanged) {
						t.Fatalf("stopped split could advance: %v", err)
					}
				}
				if err := s.UpdateCheckedRollback(ctx, held, "failed", held.Code, nil); err != nil {
					t.Fatal(err)
				}
				stop(state.CodeRollbackStageHealthFailed)
				return
			case "cancel_pending":
				before := read()
				held, changed, err := state.RequestCheckedRollbackCancellation(ctx, s, a.ID, app.ID, op.ID, a.ID)
				if err != nil || !changed || !state.RollbackCancellationPending(held) || held.CancelledBy != a.ID {
					t.Fatalf("missing cancellation intent: %+v %v", held, err)
				}
				weights(10)
				for _, snapshot := range []api.RollbackOperation{before, held} {
					if _, err := s.CommitRollbackStage(ctx, snapshot, probes()); !errors.Is(err, state.ErrCheckedRollbackChanged) {
						t.Fatalf("cancelled split could advance: %v", err)
					}
				}
				func() {
					exec(`CREATE FUNCTION test_block_rollback_restore() RETURNS trigger LANGUAGE plpgsql AS $$
					BEGIN RAISE EXCEPTION 'test blocked restoration'; END;
					$$;
					CREATE TRIGGER test_block_rollback_restore BEFORE UPDATE OF traffic_percent ON deployments
					FOR EACH ROW WHEN (OLD.traffic_percent < 100 AND NEW.traffic_percent = 100)
					EXECUTE FUNCTION test_block_rollback_restore()`)
					defer exec("DROP TRIGGER test_block_rollback_restore ON deployments; DROP FUNCTION test_block_rollback_restore()")
					if err := s.UpdateCheckedRollback(ctx, held, "failed", held.Code, nil); err == nil {
						t.Fatal("restoration unexpectedly succeeded")
					}
				}()

				// A later expiry or retry cannot replace the recorded actor or stop time.
				held.CutoverDeadline = new(time.Now().Add(-time.Second))
				exec("UPDATE deployment_rollback_operations SET receipt=$2 WHERE id=$1", op.ID, held)
				again, changed, err := state.RequestCheckedRollbackCancellation(ctx, s, a.ID, app.ID, op.ID, uuid.NewString())
				if err != nil || changed || !state.RollbackCancellationPending(again) || again.CancelledBy != a.ID ||
					!again.StoppedAt.Equal(*held.StoppedAt) {
					t.Fatalf("lost the original cancellation: %+v %v", again, err)
				}
				if err := state.DeferRollbackStageRestore(ctx, s, again, again.Code, nil); err != nil {
					t.Fatal(err)
				}
				retry := read()
				if !state.RollbackCancellationPending(retry) || !retry.StoppedAt.Equal(*held.StoppedAt) {
					t.Fatalf("restoration retry lost cancellation intent: %+v", retry)
				}
				if err := s.UpdateCheckedRollback(ctx, retry, "failed", retry.Code, nil); err != nil {
					t.Fatal(err)
				}
				stop(api.CodeRollbackCancelled)
				if restored := read(); restored.CancelledBy != a.ID || restored.StoppedAt == nil || !restored.StoppedAt.Equal(*held.StoppedAt) {
					t.Fatalf("restoration changed cancellation metadata: %+v", restored)
				}
				return
			case "defer":
				before := read()
				// The receipt must stop even if another transaction still
				// holds the app row needed for traffic restoration.
				lock, err := pool.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = lock.Rollback(context.WithoutCancel(ctx)) }()
				if _, err = lock.Exec(ctx, "SELECT id FROM apps WHERE id=$1 FOR UPDATE", app.ID); err != nil {
					t.Fatal(err)
				}
				latch, cancel := context.WithTimeout(ctx, time.Second)
				err = state.DeferRollbackStageRestore(latch, s, before, "rollback_stage_health_failed", nil)
				cancel()
				if err != nil {
					t.Fatal(err)
				}
				if err = lock.Rollback(ctx); err != nil {
					t.Fatal(err)
				}
				held := read()
				if held.Status != "blocked" || held.Stages[0].RestoredAt != nil {
					t.Fatalf("unconfirmed withdrawal %+v", held)
				}
				weights(10)
				for _, snapshot := range []api.RollbackOperation{before, held} {
					if _, err := s.CommitRollbackStage(ctx, snapshot, probes()); !errors.Is(err, state.ErrCheckedRollbackChanged) {
						t.Fatalf("failed stage reopened %v", err)
					}
				}
				if err = s.UpdateCheckedRollback(ctx, held, "failed", held.Code, nil); err != nil {
					t.Fatal(err)
				}
				stop("rollback_stage_health_failed")
				return
			case "cancel":
				if _, changed, err := state.CancelCheckedRollback(ctx, s, a.ID, app.ID, op.ID, a.ID); err != nil || !changed {
					t.Fatalf("cancel: %v", err)
				}
				stop(api.CodeRollbackCancelled)
				return
			case "health", "health_pending":
				bad := probes()
				bad[0].ObservedDeploymentID = current.ID
				commitCtx := ctx
				if scenario == "health_pending" {
					commitCtx = state.WithDeferredRollbackStageRestore(ctx)
				}
				before := read()
				if _, err = s.CommitRollbackStage(commitCtx, before, bad); err != nil {
					t.Fatal(err)
				}
				if scenario == "health_pending" {
					held := read()
					if held.Status != "blocked" || held.Code != "rollback_stage_health_failed" || held.Restoration != nil {
						t.Fatalf("failed round did not leave a pending withdrawal: %+v", held)
					}
					weights(10)
					if _, err = s.CommitRollbackStage(ctx, before, probes()); !errors.Is(err, state.ErrCheckedRollbackChanged) {
						t.Fatalf("failed round could advance: %v", err)
					}
					if err = s.UpdateCheckedRollback(ctx, held, "failed", held.Code, held.Blockers); err != nil {
						t.Fatal(err)
					}
				}
				stop("rollback_stage_health_failed")
				return
			case "timeout", "gateway_timeout", "expire":
				if scenario == "timeout" {
					check() // Persist the acknowledged routing state before timing out the samples.
				}
				r := read()
				past := time.Now().Add(-time.Minute)
				if scenario == "expire" {
					r.CutoverDeadline = &past
				} else {
					r.Stages[0].Traffic.Deadline = &past
				}
				exec("UPDATE deployment_rollback_operations SET receipt=$2 WHERE id=$1", op.ID, r)
				if scenario == "expire" {
					if err = s.UpdateCheckedRollback(ctx, read(), "failed", api.CodeRollbackCutoverExpired, nil); err != nil {
						t.Fatal(err)
					}
					stop(api.CodeRollbackCutoverExpired)
				} else if scenario == "gateway_timeout" {
					check()
					stop("rollback_stage_gateway_timeout")
				} else {
					check()
					stop("rollback_stage_timeout")
				}
				return
			case "drift":
				exec("UPDATE deployments SET canary_step_started_at=clock_timestamp() WHERE id=$1", target.ID)
				if _, err = s.CommitRollbackStage(ctx, read(), probes()); !errors.Is(err, state.ErrCheckedRollbackChanged) {
					t.Fatalf("lost ownership: %v", err)
				}
				if err = s.UpdateCheckedRollback(ctx, read(), "failed", "rollback_deployment_changed", nil); err != nil {
					t.Fatal(err)
				}
				if r := read(); r.Status != "failed" || r.Stages[0].RestoredAt != nil {
					t.Fatalf("false restoration %+v", r)
				}
				weights(10)
				return
			case "blocked", "monitor":
				code := "account_deploy_blocked"
				if scenario == "monitor" {
					cfg.Routes[0].MaxP95MS++
					set()
					// A monitor revision change must invalidate even a waiting stage.
					code = "rollback_monitor_changed"
					if _, err = s.CommitRollbackStage(ctx, read(), probes()); !errors.Is(err, state.ErrRollbackMonitorChanged) {
						t.Fatalf("changed budget: %v", err)
					}
				}
				if err = s.UpdateCheckedRollback(ctx, read(), "blocked", code, nil); err != nil {
					t.Fatal(err)
				}
				stop(code)
				return
			}
			windows := routehealth.Windows(time.Now())
			anchor := windows[0].Start.Add(-time.Second)
			// Simulate the elapsed probe rounds without sleeping through two
			// successive pairs of complete telemetry windows.
			ageStage := func() {
				r := read()
				r.CreatedAt = anchor.Add(-15 * time.Minute)
				h := r.PreCutoverHealth
				pre := r.CreatedAt.Add(time.Second)
				h.StartedAt, h.CheckedAt, h.Probes[0].CheckedAt = &pre, &pre, pre
				if len(r.Stages) == 2 {
					first := &r.Stages[0]
					length := first.TrafficWindowDuration()
					finish := anchor.Add(-time.Minute)
					end := finish.Add(-30 * time.Second)
					start := end.Add(-api.RouteHealthWindows * length)
					first.StartedAt = start.Add(-time.Minute)
					first.HealthySince, first.LastHealthyAt = &first.StartedAt, &finish
					first.Routing.AppliedAt = &first.StartedAt
					if first.RegressionGuard != nil {
						first.RegressionGuard.ObserveAfter = &first.StartedAt
						if first.RegressionGuard.WindowStart != nil {
							first.RegressionGuard.WindowStart, first.RegressionGuard.WindowEnd = &start, &end
						}
					}
					first.Traffic.ObserveAfter, first.Traffic.CheckedAt = &first.StartedAt, &finish
					first.Traffic.WindowStart, first.Traffic.WindowEnd = &start, &end
					if first.Comparison != nil {
						// Move the saved diagnostic together with the synthetic stage.
						first.Comparison.ObserveAfter = first.StartedAt
						for i := range first.Comparison.Routes {
							for j := range first.Comparison.Routes[i].Windows {
								window := &first.Comparison.Routes[i].Windows[j]
								window.Start = start.Add(time.Duration(j) * length)
								window.End = window.Start.Add(length)
							}
						}
						exec(`UPDATE deployment_rollback_operations
							SET progressive_route_comparisons=jsonb_set(progressive_route_comparisons,'{10}',$2::jsonb)
							WHERE id=$1`, op.ID, first.Comparison)
						first.Comparison = nil
					}
				}
				stage := r.ActiveRollbackStage()
				last := time.Now().UTC().Add(-10 * time.Second)
				stage.StartedAt, stage.HealthySince, stage.LastHealthyAt, stage.Successes = anchor, &anchor, &last, 5
				exec("UPDATE deployments SET promoted_at=$2,rollout_completed_at=$2 WHERE id=$1", current.ID, r.CreatedAt)
				exec("UPDATE deployments SET canary_step_started_at=$2 WHERE id=$1", target.ID, anchor)
				exec("UPDATE project_rollback_http_recovery SET routing_committed_at=$2,gateways_applied_at=$2 WHERE rollback_id=$1", op.ID, anchor)
				exec("UPDATE deployment_rollback_operations SET receipt=$2 WHERE id=$1", op.ID, r)
			}
			id := func(s string) pgtype.UUID { return pgtype.UUID{Bytes: uuid.MustParse(s), Valid: true} }
			status, ms := int32(200), int32(50)
			telemetry := func(deployment string, at time.Time, status, count, latency int32, pinned bool) {
				t.Helper()
				if err := sqlc.New().InsertRequestTelemetry(ctx, pool, sqlc.InsertRequestTelemetryParams{AccountID: id(a.ID), AppID: id(app.ID), DeploymentID: id(deployment), Method: "POST", Route: "POST /checkout", Status: status, Count: count, LatencyMs: latency, DeploymentPinned: pinned, ReceivedAt: state.NewPgtypeTime(at), UaFamily: "__unknown__", ReferrerHost: "__none__", Country: "__unknown__", FlagEvidenceJson: "[]"}); err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "pass" {
				ms = 450 // Above the predecessor, below the configured 500 ms budget.
				telemetry(current.ID, anchor.Add(-time.Second), 503, 500, 900, false)
			}
			if scenario == "latency" {
				ms = 850
			}
			if scenario == "5xx" {
				status = 503
			}
			predecessorMS := int32(180)
			if scenario == "guard_latency_undo_slow" {
				predecessorMS = 750
			}
			sampleWindows := windows
			if scenario == "pass" || latePublish {
				// The next minute can settle while the test is moving between stages.
				start := windows[len(windows)-1].End
				sampleWindows = append(windows, api.RouteHealthWindowEvidence{Start: start, End: start.Add(api.RouteHealthWindow)})
			}
			for i, w := range sampleWindows {
				at := w.Start.Add(time.Second)
				switch {
				case scenario == "guard_long_short_breach" || scenario == "guard_long_spike" && i == 0:
					telemetry(target.ID, at, 200, 120, 850, false)
				case scenario == "guard_long_latency":
					telemetry(target.ID, at, 200, 40, 450, false)
				case long:
					telemetry(target.ID, at, 200, 40, ms, false)
				case scenario == "guard_5xx":
					telemetry(target.ID, at, 200, 114, ms, false)
					telemetry(target.ID, at, 503, 6, ms, false)
				case scenario == "guard_latency" || scenario == "guard_spike" && i == 0:
					telemetry(target.ID, at, 200, 120, 450, false)
				default:
					telemetry(target.ID, at, status, 120, ms, false)
				}
				if scenario == "pass" {
					telemetry(current.ID, at, 200, 195, 180, false)
					telemetry(current.ID, at, 503, 5, 180, false)
					telemetry(current.ID, at, 503, 200, 900, true)
				} else if guarded && scenario != "guard_sparse" {
					telemetry(current.ID, at, 200, 200, predecessorMS, false)
				}
			}
			if latencyUndo {
				// The next minute can settle between the 10% and 50% reads.
				at := windows[len(windows)-1].End.Add(time.Second)
				telemetry(target.ID, at, 200, 120, ms, false)
				telemetry(current.ID, at, 200, 200, predecessorMS, false)
			}
			if long {
				longWindows := routehealth.WindowsOfLength(time.Now(), time.Duration(api.RollbackExtendedTrafficWindowSeconds)*time.Second)
				sampleLatency := ms
				if scenario == "guard_long_latency" {
					sampleLatency = 450
				}
				for at := longWindows[0].Start; at.Before(windows[0].Start); at = at.Add(time.Minute) {
					telemetry(target.ID, at.Add(time.Second), 200, 40, sampleLatency, false)
					telemetry(current.ID, at.Add(time.Second), 200, 200, 180, false)
				}
				if scenario == "guard_long_pass" {
					ageStage()
					waiting := check().ActiveRollbackStage()
					if waiting == nil || waiting.RegressionGuard.Reason != "awaiting_longer_windows" {
						t.Fatalf("used evidence from before the gateway acknowledgement: %+v", waiting)
					}
					weights(10)
				}
				anchor = longWindows[0].Start.Add(-time.Second)
			}
			rejectLatePublication := func(from, to int) {
				t.Helper()
				// The production deployment_rollout_stage_traffic constraint
				// trigger takes this lock when deferred work runs at commit.
				hold, err := pool.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				defer func() { _ = hold.Rollback(context.WithoutCancel(ctx)) }()
				lock := "gregale.rollout-stage:" + app.ID + ":production"
				if _, err := hold.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1,0))", lock); err != nil {
					t.Fatal(err)
				}
				deadline := time.Now().Add(3 * time.Second)
				snapshot := read()
				snapshot.ActiveRollbackStage().Traffic.Deadline = &deadline
				exec("UPDATE deployment_rollback_operations SET receipt=$2 WHERE id=$1", op.ID, snapshot)
				snapshot = read()
				round := probes()

				released := make(chan error, 1)
				go func() {
					time.Sleep(time.Until(deadline.Add(100 * time.Millisecond)))
					released <- hold.Rollback(context.WithoutCancel(ctx))
				}()
				_, err = s.CommitRollbackStage(ctx, snapshot, round)
				if releaseErr := <-released; releaseErr != nil {
					t.Fatal(releaseErr)
				}
				if !errors.Is(err, state.ErrRollbackStageCutoverExpired) {
					t.Fatalf("publication from %d%% to %d%% after the stage deadline: %v", from, to, err)
				}
				weights(from)
				got := read()
				if stage := got.ActiveRollbackStage(); stage == nil || stage.TrafficPercent != from || got.AuditID != "" {
					t.Fatalf("late stage published its receipt: %+v", got)
				}
				if err := s.UpdateCheckedRollback(ctx, got, "failed", got.ActiveRollbackStage().TimeoutCode(), nil); err != nil {
					t.Fatal(err)
				}
				stop("rollback_stage_timeout")
			}
			ageStage()
			if scenario == "publish50_after_deadline" {
				rejectLatePublication(10, 50)
				return
			}
			r := check()
			if scenario == "latency" || scenario == "5xx" {
				stop("rollback_stage_" + scenario + "_budget_exceeded")
				return
			}
			switch scenario {
			case "guard_long_short_breach":
				stop("rollback_stage_latency_budget_exceeded")
				if got := read().Stages[0].TrafficWindowDuration(); got != time.Minute {
					t.Fatalf("short breach used %s windows", got)
				}
				return
			case "guard_long_latency":
				stop("rollback_stage_latency_regression")
				failed := read().Stages[0]
				if failed.Traffic.Status != "passed" || failed.TrafficWindowDuration() != 3*time.Minute ||
					failed.RegressionGuard == nil || failed.RegressionGuard.Status != "failed" || failed.RegressionGuard.WindowStart == nil {
					t.Fatalf("expected extended relative breach: %+v", failed)
				}
				return
			case "guard_long_spike":
				if stage := r.ActiveRollbackStage(); stage == nil || stage.TrafficWindowDuration() != time.Minute || stage.PassedRegressionGuard() {
					t.Fatalf("long windows covered up an adverse minute: %+v", r)
				}
				weights(10)
				return
			case "guard_latency", "guard_5xx":
				code, metric := "rollback_stage_latency_regression", "p95"
				if scenario == "guard_5xx" {
					code, metric = "rollback_stage_5xx_regression", "5xx"
				}
				stop(code)
				failed := read().Stages[0]
				if guard := failed.RegressionGuard; failed.Traffic.Status != "passed" || guard == nil || guard.Status != "failed" ||
					guard.Metric != metric || guard.Method != "POST" || guard.Path != "/checkout" || !guard.MatchesRouting(failed.Routing) {
					t.Fatalf("missing relative failure despite passing absolute budgets: %+v", guard)
				}
				return
			case "guard_sparse", "guard_spike":
				stage := r.ActiveRollbackStage()
				reason := "insufficient_requests"
				if scenario == "guard_spike" {
					reason = "comparisons_incomplete_or_unsettled"
				}
				if stage == nil || stage.Traffic.Status != "passed" || stage.RegressionGuard == nil ||
					stage.RegressionGuard.Status != "checking" || stage.RegressionGuard.Reason != reason {
					t.Fatalf("expected the stage to wait for comparisons: %+v", r)
				}
				weights(10)
				stage.Traffic.Deadline = new(time.Now().Add(-time.Second))
				exec("UPDATE deployment_rollback_operations SET receipt=$2 WHERE id=$1", op.ID, r)
				check()
				stop("rollback_stage_regression_timeout")
				return
			}
			if len(r.Stages) != 2 || !r.PassedRollbackStage(r.Stages[0]) || r.AuditID != "" {
				t.Fatalf("50 percent %+v", r)
			}
			weights(50)
			diagnostics := read()
			comparison := diagnostics.Stages[0].Comparison
			if comparison == nil || comparison.RouteGeneration != firstRoute.Generation || !comparison.ObserveAfter.Equal(anchor) ||
				len(comparison.Routes) != 1 || len(comparison.Routes[0].Windows) != api.RouteHealthWindows ||
				diagnostics.Stages[1].Comparison != nil {
				t.Fatalf("invalid 10%% comparison %+v", comparison)
			}
			if scenario == "pass" {
				if err := state.DeferRollbackStageRestore(ctx, s, ten, state.CodeRollbackStageHealthFailed, nil); !errors.Is(err, state.ErrCheckedRollbackChanged) {
					t.Fatalf("10%% probe failure stopped the 50%% stage: %v", err)
				}
				offset := comparison.Routes[0].Windows[0].Start.Sub(windows[0].Start)
				if offset != 0 && offset != api.RouteHealthWindow {
					t.Fatalf("comparison outside the seeded telemetry windows: %+v", comparison)
				}
				for i, window := range comparison.Routes[0].Windows {
					target, prior := window.Target, window.Predecessor
					if comparison.Status != "observed" || !window.Start.Equal(windows[i].Start.Add(offset)) || !window.End.Equal(windows[i].End.Add(offset)) ||
						target.Requests != 120 || target.P95LatencyMS == nil || *target.P95LatencyMS != 450 ||
						prior.Requests != 200 || prior.ServerErrors != 5 || prior.HTTP5xxRatePct == nil || *prior.HTTP5xxRatePct != 2.5 ||
						prior.P95LatencyMS == nil || *prior.P95LatencyMS != 180 {
						t.Fatalf("incorrect deployment pair or windows %+v", window)
					}
				}
			} else if !guarded && (comparison.Status != "insufficient_evidence" || comparison.Routes[0].Windows[0].Predecessor.HTTP5xxRatePct != nil) {
				t.Fatalf("sparse predecessor reported a rate %+v", comparison)
			}
			if long && (comparison.Routes[0].Windows[0].Target.LatencyRequests != 120 || r.Stages[0].TrafficWindowDuration() != 3*time.Minute) {
				t.Fatalf("missing extended observed counts: %+v", comparison)
			}
			secondRoute := payload(r.Stages[1].Routing, 50)
			if secondRoute.Generation <= firstRoute.Generation {
				t.Fatal("generation did not advance")
			}
			if err := ack(firstRoute, "rollback-ack-a"); !errors.Is(err, state.ErrNotFound) {
				t.Fatalf("accepted a stale acknowledgement: %v", err)
			}
			if scenario == "cancel50" {
				if _, changed, err := state.CancelCheckedRollback(ctx, s, a.ID, app.ID, op.ID, a.ID); err != nil || !changed {
					t.Fatalf("cancel at 50 percent: %v", err)
				}
				stop(api.CodeRollbackCancelled)
				return
			}
			if r = check(); r.Stages[1].Traffic.Status != "checking" {
				t.Fatalf("reused 10 percent evidence %+v", r)
			}
			confirm(secondRoute)
			if r = check(); r.Stages[1].Traffic.Status != "checking" || r.Stages[1].Traffic.WindowStart != nil {
				t.Fatalf("accepted traffic before the last acknowledgement: %+v", r)
			}
			if staged := read(); staged.Stages[1].Comparison != nil {
				t.Fatalf("reported comparison before the stage's windows settled: %+v", staged.Stages[1].Comparison)
			}
			weights(50)
			ageStage()
			if scenario == "publish100_after_deadline" {
				rejectLatePublication(50, 100)
				return
			}
			r = check()
			if r.Status != "complete" || !r.PassedRollbackStages() || r.AuditID == "" || r.Verification.Current == nil || r.LiveTraffic.Status != "pending" || r.VerifiedProduction() {
				t.Fatalf("100 percent %+v", r)
			}
			weights(100)
			completed := read()
			for i, generation := range []int64{firstRoute.Generation, secondRoute.Generation} {
				if comparison := completed.Stages[i].Comparison; comparison == nil || comparison.RouteGeneration != generation {
					t.Fatalf("missing comparison on completed stage %d: %+v", i, comparison)
				}
				if guarded && !completed.Stages[i].PassedRegressionGuard() {
					t.Fatalf("missing regression proof on completed stage %d", i)
				}
			}
			final := completed.Routing
			if final == nil || final.Generation <= secondRoute.Generation || final.Confirmed() {
				t.Fatalf("final cutover missing a fresh gateway barrier: %+v", final)
			}
			if claims, err := s.ClaimRollbackHealth(ctx, 1); err != nil || len(claims) != 0 {
				t.Fatalf("final probes started before gateways acknowledged: %+v %v", claims, err)
			}
			full := db.DeploymentRouteChangedPayload{AppID: app.ID, DeploymentID: target.ID, Generation: final.Generation}
			confirm(full)
			if scenario == "pass" {
				const node = "rollback-ack-b"
				previous := epochs[node]
				restarted, err := s.RegisterGatewayTrafficEpoch(ctx, node, uuid.NewString(), previous.Generation)
				if err != nil {
					t.Fatal(err)
				}
				epochs[node] = restarted
				reportGateway(t, restarted)
				if got := read().Routing; got.Confirmed() || got.AcknowledgedGateways != 1 {
					t.Fatalf("replacement inherited the final acknowledgement: %+v", got)
				}
				if claims, err := s.ClaimRollbackHealth(ctx, 1); err != nil || len(claims) != 0 {
					t.Fatalf("final probes started after a gateway restart without a new acknowledgement: %+v %v", claims, err)
				}
				if _, err := s.AcknowledgeProjectRollbackHTTPRoute(ctx, full, node); !errors.Is(err, state.ErrNotFound) {
					t.Fatalf("accepted a node-only acknowledgement at 100 percent: %v", err)
				}
				if _, _, err := s.AcknowledgeProjectRollbackRouteForBoot(ctx, full, previous); !errors.Is(err, state.ErrNotFound) {
					t.Fatalf("accepted an acknowledgement from the previous boot: %v", err)
				}
				if err := ack(full, node); err != nil {
					t.Fatal(err)
				}
			}
			if final = read().Routing; !final.Confirmed() {
				t.Fatalf("final cutover not acknowledged: %+v", final)
			}
			if latencyUndo {
				reack := func() {
					t.Helper()
					const node = "rollback-ack-a"
					epoch, err := s.RegisterGatewayTrafficEpoch(ctx, node, uuid.NewString(), epochs[node].Generation)
					if err != nil {
						t.Fatal(err)
					}
					epochs[node] = epoch
					reportGateway(t, epoch)
					if err := ack(full, node); err != nil {
						t.Fatal(err)
					}
				}
				testProgressiveLatencyUndo(t, s, pool, read(), a.ID, scenario, exec, telemetry, reack)
				return
			}
			claims, err := s.ClaimRollbackHealth(ctx, 1)
			if err != nil || len(claims) != 1 || claims[0].GatewayTimeout ||
				!claims[0].Operation.Verification.Current.StartedAt.Equal(*final.AppliedAt) {
				t.Fatalf("final probes were not anchored to gateway confirmation: %+v %v", claims, err)
			}
			if scenario == "pass" {
				const changed = "rollback-ack-a"
				epoch, err := s.RegisterGatewayTrafficEpoch(ctx, changed, uuid.NewString(), epochs[changed].Generation)
				if err != nil {
					t.Fatal(err)
				}
				epochs[changed] = epoch
				reportGateway(t, epoch)
				claim := claims[0]
				run := *claim.Operation.Verification.Current
				now := time.Now().UTC()
				run.Successes, run.Rounds, run.StableSince, run.Probes = 1, 1, &now, probes()
				got, err := s.FinishRollbackHealth(ctx, claim, run)
				if err != nil || got.Verification.Current.Code != "awaiting_gateways" || got.Verification.Current.Successes != 0 {
					t.Fatalf("accepted a probe across a gateway restart: %+v %v", got, err)
				}
				if err := ack(full, changed); err != nil {
					t.Fatal(err)
				}
			}
			r.Stages[0].TrafficPercent = 50
			if r.PassedRollbackStages() {
				t.Fatal("misordered stages")
			}
		})
	}
}

func testProgressiveLatencyUndo(t *testing.T, s *state.PgStore, pool *pgxpool.Pool, source api.RollbackOperation, account, scenario string,
	exec func(string, ...any), telemetry func(string, time.Time, int32, int32, int32, bool), reack func()) {
	t.Helper()
	ctx := t.Context()
	claim := func() state.RollbackHealthClaim {
		t.Helper()
		got, err := s.ClaimRollbackHealth(ctx, 1)
		if err != nil || len(got) != 1 || got[0].Operation.ID != source.ID {
			t.Fatalf("claim: %+v %v", got, err)
		}
		return got[0]
	}
	// Age both completed splits and the final gateway barrier together.
	earlier := func(at time.Time) time.Time { return at.Add(-6 * time.Minute) }
	earlierPtr := func(at *time.Time) *time.Time { return new(earlier(*at)) }
	source.CreatedAt = earlier(source.CreatedAt)
	h := source.PreCutoverHealth
	h.StartedAt, h.CheckedAt, h.Probes[0].CheckedAt = earlierPtr(h.StartedAt), earlierPtr(h.CheckedAt), earlier(h.Probes[0].CheckedAt)
	for i := range source.Stages {
		stage := &source.Stages[i]
		stage.StartedAt, stage.HealthySince, stage.LastHealthyAt = earlier(stage.StartedAt), earlierPtr(stage.HealthySince), earlierPtr(stage.LastHealthyAt)
		stage.Routing.AppliedAt, stage.RegressionGuard.ObserveAfter = earlierPtr(stage.Routing.AppliedAt), earlierPtr(stage.RegressionGuard.ObserveAfter)
		g, guard := &stage.Traffic, stage.RegressionGuard
		g.CheckedAt, g.ObserveAfter, g.WindowStart, g.WindowEnd = earlierPtr(g.CheckedAt), earlierPtr(g.ObserveAfter), earlierPtr(g.WindowStart), earlierPtr(g.WindowEnd)
		if guard.WindowStart != nil {
			guard.WindowStart, guard.WindowEnd = earlierPtr(guard.WindowStart), earlierPtr(guard.WindowEnd)
		}
		c := stage.Comparison
		c.ObserveAfter = earlier(c.ObserveAfter)
		for j := range c.Routes[0].Windows {
			w := &c.Routes[0].Windows[j]
			w.Start, w.End = earlier(w.Start), earlier(w.End)
		}
		exec(`update deployment_rollback_operations set
			progressive_route_comparisons=jsonb_set(progressive_route_comparisons,array[$2::text],$3::jsonb)
			where id=$1`, source.ID, fmt.Sprint(stage.TrafficPercent), c)
		stage.Comparison = nil
	}
	windows := routehealth.Windows(time.Now())
	applied := windows[0].Start.Add(-time.Minute - time.Second)
	source.CompletedAt, source.Verification.Current.StartedAt, source.Routing = &applied, applied, nil
	exec("update deployments set promoted_at=$2,rollout_completed_at=$2 where id=$1", source.TargetDeploymentID, applied)
	exec("update project_rollback_http_recovery set routing_committed_at=$2,gateways_applied_at=$2 where rollback_id=$1", source.ID, applied)
	exec("update deployment_rollback_operations set receipt=$2 where id=$1", source.ID, source)
	probeClaim := claim()
	if scenario == "guard_latency_undo_reack_during_probes" {
		// Advance the valid acknowledgement while the first GET lease is open.
		// Use a settled timestamp so the next lease can supply fresh telemetry.
		newAck := applied.Add(time.Second)
		exec("update project_rollback_http_recovery set gateways_applied_at=$2 where rollback_id=$1", source.ID, newAck)
		paused, err := s.FinishRollbackHealth(ctx, probeClaim, *probeClaim.Operation.Verification.Current)
		if err != nil || paused.Verification.Current.Code != "awaiting_gateways" {
			t.Fatalf("accepted probes across a changed acknowledgement: %+v %v", paused, err)
		}
		exec("update deployment_rollback_operations set rollback_health_after=clock_timestamp() where id=$1", source.ID)
		probeClaim = claim()
		if probeClaim.GatewayAppliedAt == nil || !probeClaim.GatewayAppliedAt.Equal(newAck) ||
			!probeClaim.Operation.Routing.AppliedAt.Equal(applied) {
			t.Fatalf("expected a new gateway anchor and the original routing receipt: %+v", probeClaim)
		}
	}
	run := *probeClaim.Operation.Verification.Current
	now := time.Now().UTC()
	stable := *probeClaim.GatewayAppliedAt
	run.Status, run.Rounds, run.Successes, run.StableSince, run.FinishedAt = "passed", 3, 3, &stable, &now
	run.Probes = []api.DatabaseSwitchProbe{{Path: "/", HTTPStatus: 204, Status: api.PromotionServingVerified, CheckedAt: now, ObservedDeploymentID: source.TargetDeploymentID}}
	if _, err := s.FinishRollbackHealth(ctx, probeClaim, run); err != nil {
		t.Fatal(err)
	}
	for _, w := range windows {
		telemetry(source.TargetDeploymentID, w.Start.Add(2*time.Second), 200, 350, 900, false)
	}
	telemetry(source.TargetDeploymentID, windows[len(windows)-1].End.Add(2*time.Second), 200, 350, 900, false)
	trafficClaim := claim()
	o, err := s.ObserveRollbackTraffic(ctx, trafficClaim.Operation)
	if err != nil {
		t.Fatal(err)
	}
	if scenario == "guard_latency_undo_gateway_restart" {
		reack()
		paused, err := s.FinishRollbackTraffic(ctx, trafficClaim, o)
		if err != nil || paused.LiveTraffic.Reason != "awaiting_gateways" {
			t.Fatalf("accepted traffic read before the new acknowledgement: %+v %v", paused, err)
		}
		exec("update deployment_rollback_operations set rollback_health_after=clock_timestamp() where id=$1", source.ID)
		trafficClaim = claim()
		fresh, err := s.ObserveRollbackTraffic(ctx, trafficClaim.Operation)
		if err != nil || fresh.Report.ObservationAnchor == nil || !fresh.Report.ObservationAnchor.After(now) {
			t.Fatalf("new traffic anchor: %+v %v", fresh, err)
		}
		reopened, err := s.FinishRollbackTraffic(ctx, trafficClaim, fresh)
		reset := reopened.Verification
		if err != nil || reset == nil || reset.Current == nil || reset.Current.Status != "checking" || reset.Current.ID != run.ID ||
			!reset.Current.StartedAt.Equal(*fresh.Report.ObservationAnchor) || reset.Current.Successes != 0 || len(reset.Current.Probes) != 0 ||
			reopened.LiveTraffic.Status != "pending" || !reopened.LiveTraffic.Deadline.Equal(*paused.LiveTraffic.Deadline) {
			t.Fatalf("kept pre-restart health verification: %+v %v", reopened, err)
		}
		probeClaim := claim()
		retry := *probeClaim.Operation.Verification.Current
		retry.Status, retry.Code, retry.FinishedAt = "failed", "health_http_error", new(time.Now().UTC())
		failed, err := s.FinishRollbackHealth(ctx, probeClaim, retry)
		if err != nil || failed.VerifiedProduction() || failed.LiveTraffic.Reason != "probe_verification_failed" {
			t.Fatalf("ignored failing post-restart health checks: %+v %v", failed, err)
		}
		return
	}
	if scenario == "guard_latency_undo" {
		var previousAcks []byte
		if err := pool.QueryRow(ctx, "select gateway_boot_acks from project_rollback_http_recovery where rollback_id=$1", source.ID).Scan(&previousAcks); err != nil {
			t.Fatal(err)
		}
		exec("update project_rollback_http_recovery set gateway_boot_acks='{}' where rollback_id=$1", source.ID)
		if got, err := s.ObserveRollbackTraffic(ctx, trafficClaim.Operation); err != nil || got.Report.ObservationAnchor != nil {
			t.Fatalf("read traffic before the gateways acknowledged again: %+v %v", got, err)
		}
		got, err := s.FinishRollbackTraffic(ctx, trafficClaim, o)
		if err != nil || got.LiveTraffic.Reason != "awaiting_gateways" || got.AutoUndoStatus != "" {
			t.Fatalf("committed pre-restart traffic evidence: %+v %v", got, err)
		}
		exec("update project_rollback_http_recovery set gateway_boot_acks=$2 where rollback_id=$1", source.ID, previousAcks)
		exec("update deployment_rollback_operations set rollback_health_after=clock_timestamp() where id=$1", source.ID)
		trafficClaim = claim()
	}
	got, err := s.FinishRollbackTraffic(ctx, trafficClaim, o)
	if err != nil || got.Verification.Current.Code != "live_latency_violated" || !got.PassedRollbackStages() {
		t.Fatalf("latency measurement: %+v %v", got, err)
	}
	if scenario == "guard_latency_undo_slow" {
		if got.AutoUndoStatus != "skipped" || got.AutoUndoCode != "auto_undo_latency_predecessor_slow" {
			t.Fatalf("unsafe recovery decision: %s %s", got.AutoUndoStatus, got.AutoUndoCode)
		}
		return
	}
	if got.AutoUndoStatus != "pending" || got.AutoUndoCode != "awaiting_new_latency_window" {
		t.Fatalf("missing recovery decision: %s %s", got.AutoUndoStatus, got.AutoUndoCode)
	}
	g := got.LiveTraffic
	if scenario == "guard_latency_undo_reack_during_probes" &&
		(!g.ObserveAfter.Equal(*probeClaim.GatewayAppliedAt) || !g.ObserveAfter.After(*got.Routing.AppliedAt)) {
		t.Fatalf("latency undo did not use the newer acknowledgement: %+v", g)
	}
	var due time.Time
	deadline := state.RollbackAutoUndoDeadline(got)
	if err := pool.QueryRow(ctx, "select rollback_health_after from deployment_rollback_operations where id=$1", got.ID).Scan(&due); err != nil ||
		due.Before(g.WindowEnd.Add(api.RouteHealthWindow+api.RouteHealthIngestionLag)) || got.AutoUndoNextCheckAt == nil ||
		!got.AutoUndoNextCheckAt.Equal(due) || got.AutoUndoDeadline == nil || !got.AutoUndoDeadline.Equal(deadline) {
		t.Fatalf("confirmation scheduled before another window settles: %v %v", due, err)
	}
	_, err = pool.Exec(ctx, `update deployment_rollback_operations set receipt = receipt ||
		'{"auto_undo_status":"blocked","auto_undo_code":"auto_undo_latency_not_confirmed"}'::jsonb where id=$1`, got.ID)
	var check *pgconn.PgError
	if !errors.As(err, &check) || check.ConstraintName != "preserve_rollback_latency_confirmation" {
		t.Fatalf("legacy worker could close an inconclusive decision: %v", err)
	}
	repeated := o
	repeated.Report.CheckedAt = o.Report.CheckedAt.Add(time.Nanosecond)
	if state.ConfirmRollbackTrafficFailure(got, repeated, time.Now()) {
		t.Fatalf("confirmed latency with the same windows: %+v", repeated)
	}
	// Make the saved measurement one window older to exercise confirmation.
	g.WindowStart, g.WindowEnd, g.CheckedAt = new(g.WindowStart.Add(-time.Minute)), new(g.WindowEnd.Add(-time.Minute)), new(g.CheckedAt.Add(-time.Minute))
	if scenario == "guard_latency_undo_expired" {
		got.UndoUntil = new(time.Now().Add(-time.Second))
	}
	exec("update deployment_rollback_operations set receipt=$2,rollback_health_after=clock_timestamp() where id=$1", got.ID, got)
	undoClaim := claim()
	read := func() api.RollbackOperation {
		t.Helper()
		r, err := s.GetCheckedRollback(ctx, account, source.AppID, source.ID)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	var wantCode, wantStatus string
	switch scenario {
	case "guard_latency_undo_monitor":
		repeated.Report.Revision++
		wantCode, wantStatus = "rollback_monitor_changed", "blocked"
	case "guard_latency_undo_recovered":
		windows := repeated.Report.Routes[0].Windows
		for i := range windows {
			windows[i].Observed.P95LatencyMS = new(500.0)
		}
		wantCode, wantStatus = "auto_undo_latency_recovered", "skipped"
	case "guard_latency_undo_expired":
		wantCode, wantStatus = "auto_undo_expired", "blocked"
	}
	if wantCode != "" {
		_, confirmed, err := s.FinishRollbackLatencyConfirmation(ctx, undoClaim, repeated, nil)
		result := read()
		if err != nil || confirmed || result.AutoUndoStatus != wantStatus || result.AutoUndoCode != wantCode ||
			result.AutoUndoNextCheckAt != nil || result.UndoOperationID != "" {
			t.Fatalf("terminal confirmation: %t %s %s %v", confirmed, result.AutoUndoStatus, result.AutoUndoCode, err)
		}
		return
	}

	retry := func(c state.RollbackHealthClaim, observation state.RollbackTrafficObservation, readErr error, want string, earliest time.Time) state.RollbackHealthClaim {
		t.Helper()
		_, confirmed, err := s.FinishRollbackLatencyConfirmation(ctx, c, observation, readErr)
		pending := read()
		if err != nil || confirmed || pending.AutoUndoStatus != "pending" || pending.AutoUndoCode != want || pending.UndoOperationID != "" ||
			pending.AutoUndoDeadline == nil || !pending.AutoUndoDeadline.Equal(deadline) || pending.AutoUndoNextCheckAt == nil ||
			pending.AutoUndoNextCheckAt.Before(earliest) || pending.AutoUndoNextCheckAt.After(deadline) || !pending.LiveTraffic.WindowEnd.Equal(*g.WindowEnd) {
			t.Fatalf("retry: confirmed=%t status=%s reason=%s next=%v deadline=%v: %v",
				confirmed, pending.AutoUndoStatus, pending.AutoUndoCode, pending.AutoUndoNextCheckAt, pending.AutoUndoDeadline, err)
		}
		if _, _, err := s.FinishRollbackLatencyConfirmation(ctx, c, observation, readErr); !errors.Is(err, state.ErrConflict) {
			t.Fatalf("retry left the previous lease usable: %v", err)
		}
		exec("update deployment_rollback_operations set rollback_health_after=clock_timestamp() where id=$1", got.ID)
		return claim()
	}
	undoClaim = retry(undoClaim, state.RollbackTrafficObservation{}, errors.New("telemetry read unavailable"), "auto_undo_latency_read_failed", time.Now().Add(14*time.Second))
	sparse := repeated
	sparse.Report.Routes = slices.Clone(repeated.Report.Routes)
	finding := &sparse.Report.Routes[0]
	finding.Windows = slices.Clone(finding.Windows)
	last := &finding.Windows[len(finding.Windows)-1]
	last.Observed.LatencyRequests, last.Observed.P95LatencyMS = new(int64(50)), nil
	undoClaim = retry(undoClaim, sparse, nil, "insufficient_latency_requests", last.End.Add(api.RouteHealthWindow+api.RouteHealthIngestionLag))
	if !state.ConfirmRollbackTrafficFailure(undoClaim.Operation, repeated, time.Now()) {
		t.Fatalf("the newer settled breach did not confirm: %+v", undoClaim.Operation.LiveTraffic)
	}
	if _, confirmed, err := s.FinishRollbackLatencyConfirmation(ctx, undoClaim, repeated, nil); err != nil || !confirmed {
		t.Fatalf("sparse evidence followed by a settled breach: %v %v", confirmed, err)
	}
	inventory, err := s.AppRollbackArtifacts(ctx, account, source.AppID, source.CurrentDeploymentID)
	if err != nil {
		t.Fatal(err)
	}
	admit := state.WithAutomaticRollbackUndo(ctx, undoClaim, inventory)
	admit = state.WithVerifiedRollback(admit, got.Verification.Policy, got.VerificationPaths, true)
	admit = state.WithRollbackTrafficChecks(admit, true, false)
	admit = state.WithRollbackTrafficConfirmation(admit, repeated)
	child, err := s.CreateCheckedRollback(admit, account, source.AppID, source.CurrentDeploymentID, source.TargetDeploymentID, "p95 undo")
	if err != nil || child.UndoOf != source.ID || child.UndoOnLatencyFailure || child.LiveTraffic == nil || !child.LiveTraffic.VerifyLatency {
		t.Fatalf("protected undo: %+v %v", child, err)
	}
	if _, err = s.CreateCheckedRollback(admit, account, source.AppID, source.CurrentDeploymentID, source.TargetDeploymentID, "p95 undo again"); err == nil {
		t.Fatal("reused the automatic undo lease")
	}
	linked, err := s.GetCheckedRollback(ctx, account, source.AppID, source.ID)
	if err != nil || linked.AutoUndoStatus != "started" || linked.UndoOperationID != child.ID || linked.AutoUndoNextCheckAt != nil {
		t.Fatalf("missing undo link: %s %s %v", linked.AutoUndoStatus, linked.UndoOperationID, err)
	}
}
