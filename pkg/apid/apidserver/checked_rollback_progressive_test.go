package apidserver

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/statetest"
)

// Exercise the real worker with the deployment weights supplied by the
// fixture. The PostgreSQL tests cover durable routing and telemetry reads.
type stagedRollbackStore struct {
	*appRollbackTrafficStore
	target, current string
	got             []api.DatabaseSwitchProbe
	pending         []api.RollbackOperation
	restored        api.RollbackOperation
	restore         func(context.Context, api.RollbackOperation) error
}

func (s *stagedRollbackStore) ListPendingCheckedRollbacks(context.Context) ([]api.RollbackOperation, error) {
	return s.pending, nil
}

func (s *stagedRollbackStore) UpdateCheckedRollback(ctx context.Context, op api.RollbackOperation, status, code string, blockers []api.BindingCheckFinding) error {
	op.Status, op.Code, op.Blockers = status, code, blockers
	if s.restore != nil {
		return s.restore(ctx, op)
	}
	s.restored = op
	return nil
}

func (s *stagedRollbackStore) DeploymentByID(ctx context.Context, id string) (state.Deployment, error) {
	d, err := s.MemStore.DeploymentByID(ctx, id)
	if id == s.target {
		d.Status, d.TrafficPercent = state.DeployLive, 10
	} else if id == s.current {
		d.TrafficPercent = 90
	}
	return d, err
}

func (s *stagedRollbackStore) CommitRollbackStage(_ context.Context, op api.RollbackOperation, probes []api.DatabaseSwitchProbe) (api.RollbackOperation, error) {
	s.got = probes
	return op, nil
}

func TestCheckedRollbackProgressiveWorker(t *testing.T) {
	e, app, deploy := codeRollbackHealthFixture(t, []string{"/ready"})
	target, current := deploy(), deploy()
	store := &stagedRollbackStore{appRollbackTrafficStore: &appRollbackTrafficStore{MemStore: e.store}, target: target.ID, current: current.ID}
	e.s.store = statetest.NewMem(store)
	status := 204
	e.s.WithRouteProbes(preparedRollbackSender{check: func(slug, id, token, method, path string) (int, bool, error) {
		if slug != app.Slug || id != target.ID || token == "" || method != "GET" || path != "/ready" {
			t.Fatal("wrong target probe")
		}
		return status, true, nil
	}})
	req := api.RollbackRequest{TargetDeploymentID: &target.ID, ExpectedCurrentDeploymentID: &current.ID, GuardRegressions: true}
	if p := e.s.requireRollbackHealth(app, &req); p == nil || p.Status != 400 {
		t.Fatalf("accepted a guard without progressive routing: %v", p)
	}
	req.Progressive = true
	unguarded := req
	unguarded.GuardRegressions, unguarded.TrafficWindowSeconds = false, api.RollbackExtendedTrafficWindowSeconds
	if p := e.s.requireRollbackHealth(app, &unguarded); p == nil || p.Status != 400 {
		t.Fatalf("accepted extended traffic windows without the guard: %v", p)
	}
	unguarded.TrafficWindowSeconds, unguarded.UndoOnLatencyFailure = 0, true
	if p := e.s.requireRollbackHealth(app, &unguarded); p == nil || p.Status != 400 {
		t.Fatalf("accepted latency undo without the guard: %v", p)
	}
	req.TrafficWindowSeconds = api.RollbackExtendedTrafficWindowSeconds
	if p := e.s.requireRollbackHealth(app, &req); p != nil || !req.Verify || !req.VerifyBeforeCutover || !req.VerifyLiveTraffic ||
		!req.VerifyLatency || !req.GuardRegressions || req.UndoOnLiveTrafficFailure || req.UndoOnHealthFailure || req.UndoOnLatencyFailure {
		t.Fatalf("intent %+v %v", req, p)
	}
	req.UndoOnLatencyFailure = true
	if p := e.s.requireRollbackHealth(app, &req); p != nil {
		t.Fatalf("rejected guarded latency undo: %v", p)
	}
	service := app
	service.Manifest.ExecutionMode = api.ExecutionModeService
	if p := e.s.requireRollbackHealth(service, &req); p == nil || p.Status != 400 {
		t.Fatalf("service mode %v", p)
	}
	start := time.Now().UTC().Add(-time.Minute)
	deadline := start.Add(5 * time.Minute)
	op := api.RollbackOperation{ID: "staged", Progressive: true, Status: "ready", AppID: app.ID, TargetDeploymentID: target.ID, CurrentDeploymentID: current.ID,
		CreatedAt: start, Scope: api.DefaultEnvScope, VerificationPaths: []string{"/ready"}, Verification: &api.DatabaseSwitchVerification{Policy: *req.HealthPolicy},
		PreCutoverHealth: &api.RollbackPreCutoverHealth{Status: "passed", StartedAt: &start, CheckedAt: &start, Probes: []api.DatabaseSwitchProbe{{Path: "/ready", Status: api.PromotionServingVerified, ObservedDeploymentID: target.ID, HTTPStatus: 204, CheckedAt: start}}},
		LiveTraffic:      &api.RollbackLiveTraffic{Status: "pending", VerifyLatency: true, MonitorRevision: 1},
		Stages:           []api.RollbackStage{{TrafficPercent: 10, StartedAt: start, Traffic: api.RollbackLiveTraffic{Deadline: &deadline}}}}
	if st, code, _, err := e.s.checkedRollbackCheck(t.Context(), op); err != nil || st != "" || code != "" || store.got != nil {
		t.Fatalf("probed before gateway acknowledgement: %s %s %v %+v", st, code, err, store.got)
	}
	op.Stages[0].Routing = &api.RollbackRouting{Generation: 1, Status: "applied", ExpectedGateways: 2, AcknowledgedGateways: 2, AppliedAt: &start}
	if st, code, _, err := e.s.checkedRollbackCheck(t.Context(), op); err != nil || st != "" || !op.ValidStageProbes(store.got, time.Now()) {
		t.Fatalf("stage %s %s %v %+v", st, code, err, store.got)
	}
	store.got = nil
	status = 503
	if st, code, _, err := e.s.checkedRollbackCheck(t.Context(), op); err != nil || st != "failed" || code != "rollback_stage_health_failed" || store.got != nil {
		t.Fatalf("failed probe %s %s %v", st, code, err)
	}
	store.pending = []api.RollbackOperation{op}
	if err := e.s.checkedRollbackSweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	stopped := store.restored
	if stopped.Status != "blocked" || stopped.Code != "rollback_stage_health_failed" {
		t.Fatalf("failed probe did not durably stop the split: %+v", stopped)
	}
	stopped.CutoverDeadline = new(time.Now().Add(-time.Minute))
	store.pending = []api.RollbackOperation{stopped}
	store.restore = func(_ context.Context, restore api.RollbackOperation) error {
		if restore.Status != "failed" || restore.Code != stopped.Code {
			t.Errorf("restoration changed the recorded failure: %+v", restore)
		}
		return context.DeadlineExceeded
	}
	if err := e.s.checkedRollbackSweep(t.Context()); err != nil {
		t.Fatal(err)
	}
	if store.restored.Status != "blocked" || store.got != nil {
		t.Fatalf("the restore timeout reopened the split: %+v", store.restored)
	}
	store.restore = nil

	op.Stages[0].Traffic.Deadline = new(time.Now().Add(-time.Second))
	op.Stages[0].Traffic.Status = "passed"
	op.Stages[0].RegressionGuard = &api.RollbackRegressionGuard{Status: "checking", Reason: "insufficient_requests"}
	if st, code, _, err := e.s.checkedRollbackCheck(t.Context(), op); err != nil || st != "failed" || code != "rollback_stage_regression_timeout" {
		t.Fatalf("comparison timeout: %s %s %v", st, code, err)
	}

	work, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	workers := newCheckedRollbackWorkers()
	defer workers.wait()
	defer cancel()
	for i := range promotionCheckBatch {
		workers.probes.start(work, api.RollbackOperation{ID: strconv.Itoa(i)}, func(_ context.Context, ctx context.Context, _ api.RollbackOperation) {
			<-ctx.Done()
		})
	}
	for _, tc := range []struct {
		status   string
		deadline time.Time
		code     string
	}{
		{"ready", time.Now().Add(-time.Second), "rollback_stage_regression_timeout"},
		{"blocked", time.Now().Add(time.Minute), "rollback_stage_health_failed"},
	} {
		op.Status, op.Code, op.Stages[0].Traffic.Deadline = tc.status, tc.code, &tc.deadline
		store.pending, store.restored = []api.RollbackOperation{op}, api.RollbackOperation{}
		if err := e.s.sweepCheckedRollbacks(work, work, workers); err != nil || work.Err() != nil {
			t.Fatalf("restoration waited on a probe slot: %v (%v)", err, work.Err())
		}
		workers.restorations.workers.Wait()
		if tc.status == "ready" {
			if store.restored.Status != "blocked" || store.restored.Code != tc.code {
				t.Fatalf("expired split was not stopped: %+v", store.restored)
			}
			store.pending = []api.RollbackOperation{store.restored}
			if err := e.s.sweepCheckedRollbacks(work, work, workers); err != nil {
				t.Fatal(err)
			}
			workers.restorations.workers.Wait()
		}
		if store.restored.ID != op.ID || store.restored.Status != "failed" || store.restored.Code != tc.code {
			t.Fatalf("%s split did not reach restoration: %+v", tc.status, store.restored)
		}
	}
}

func TestCheckedRollbackRestorationsMakeIndependentProgress(t *testing.T) {
	e, app, deploy := codeRollbackHealthFixture(t, []string{"/ready"})
	current := deploy()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	workers := newCheckedRollbackWorkers()
	defer workers.wait()
	defer cancel()

	peer, err := e.store.CreateApp(ctx, state.App{AccountID: e.acct.ID, Slug: "restore-peer", Type: state.AppTypeApp,
		Visibility: api.AppVisibilityPublic, RAMMB: 128, MaxConcurrency: 4})
	if err != nil {
		t.Fatal(err)
	}
	peerCurrent, err := e.store.CreateDeployment(ctx, state.Deployment{AppID: peer.ID, Kind: state.DeploymentKindImage,
		Scope: api.DefaultEnvScope, Status: state.DeployPending, ImageDigest: appTaskTestDigest, TrafficPercent: 100})
	if err != nil {
		t.Fatal(err)
	}
	pending := func(id, appID, predecessor string) api.RollbackOperation {
		return api.RollbackOperation{ID: id, AppID: appID, CurrentDeploymentID: predecessor,
			Status: "blocked", Code: "rollback_stage_health_failed", Progressive: true,
			Stages: []api.RollbackStage{{TrafficPercent: 10}}}
	}
	slow := pending("slow", app.ID, current.ID)
	fast := pending("fast", peer.ID, peerCurrent.ID)
	slowStarted := make(chan struct{})
	fastDone := make(chan api.RollbackOperation, 1)
	store := &stagedRollbackStore{
		appRollbackTrafficStore: &appRollbackTrafficStore{MemStore: e.store},
		pending:                 []api.RollbackOperation{slow, fast},
		restore: func(work context.Context, op api.RollbackOperation) error {
			if op.ID == slow.ID {
				close(slowStarted)
				<-work.Done()
				return work.Err()
			}
			fastDone <- op
			return nil
		},
	}
	e.s.store = statetest.NewMem(store)
	if err := e.s.sweepCheckedRollbacks(ctx, ctx, workers); err != nil {
		t.Fatal(err)
	}
	select {
	case <-slowStarted:
	case <-ctx.Done():
		t.Fatal("slow restoration did not start")
	}
	select {
	case restored := <-fastDone:
		if restored.ID != fast.ID || restored.Status != "failed" {
			t.Fatalf("unexpected restoration: %+v", restored)
		}
	case <-ctx.Done():
		t.Fatal("slow restoration blocked the other app")
	}
}

type pagedStagedRollbackStore struct {
	*stagedRollbackStore
	rows []state.PendingCheckedRollback
}

func (s *pagedStagedRollbackStore) ListPendingCheckedRollbackPage(_ context.Context, after state.PendingCheckedRollbackCursor, through time.Time, queue state.PendingCheckedRollbackQueue) ([]state.PendingCheckedRollback, error) {
	var batch []state.PendingCheckedRollback
	for _, row := range s.rows {
		if checkedRollbackQueue(row.Operation) != queue || !row.Cursor.UpdatedAt.After(after.UpdatedAt) || row.Cursor.UpdatedAt.After(through) {
			continue
		}
		batch = append(batch, row)
		if len(batch) == api.ServiceBindingCheckBatchSize {
			break
		}
	}
	return batch, nil
}

func TestCheckedRollbackRestoreReachesLaterPendingPage(t *testing.T) {
	e, app, deploy := codeRollbackHealthFixture(t, []string{"/ready"})
	current := deploy()
	ctx := t.Context()
	workers := newCheckedRollbackWorkers()
	store := &pagedStagedRollbackStore{stagedRollbackStore: &stagedRollbackStore{
		appRollbackTrafficStore: &appRollbackTrafficStore{MemStore: e.store},
	}}
	e.s.store = statetest.NewMem(store)
	first := time.Now().Add(-time.Minute)
	for i := 0; i <= api.ServiceBindingCheckBatchSize; i++ {
		id := strconv.Itoa(i)
		op := api.RollbackOperation{ID: id, AppID: app.ID, CurrentDeploymentID: current.ID,
			Status: "blocked", Code: "rollback_stage_health_failed", Progressive: true,
			Stages: []api.RollbackStage{{TrafficPercent: 10}}}
		store.rows = append(store.rows, state.PendingCheckedRollback{Operation: op,
			Cursor: state.PendingCheckedRollbackCursor{ID: id, UpdatedAt: first.Add(time.Duration(i) * time.Millisecond)}})
	}
	latest := store.rows[len(store.rows)-1].Operation.ID
	reached := make(chan struct{}, 1)
	for range api.ServiceBindingCheckBatchSize + 1 {
		release := make(chan struct{})
		store.restore = func(_ context.Context, op api.RollbackOperation) error {
			if op.ID == latest {
				reached <- struct{}{}
				return nil
			}
			// Mimic a restoration that occupies a slot, then times out
			// without changing its receipt's position in the database.
			<-release
			return context.DeadlineExceeded
		}
		err := e.s.sweepCheckedRollbacks(ctx, ctx, workers)
		close(release)
		workers.wait()
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-reached:
			return
		default:
		}
	}
	t.Fatal("an entire page of stalled restorations hid the newer split")
}

func TestCheckedRollbackProbesBypassRestorationBacklog(t *testing.T) {
	e, app, deploy := codeRollbackHealthFixture(t, []string{"/ready"})
	target, current := deploy(), deploy()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	workers := newCheckedRollbackWorkers()
	defer workers.wait()
	defer cancel()

	store := &pagedStagedRollbackStore{stagedRollbackStore: &stagedRollbackStore{
		appRollbackTrafficStore: &appRollbackTrafficStore{MemStore: e.store},
		target:                  target.ID,
		current:                 current.ID,
		restore: func(work context.Context, _ api.RollbackOperation) error {
			<-work.Done()
			return work.Err()
		},
	}}
	e.s.store = statetest.NewMem(store)
	probed := make(chan struct{}, 1)
	e.s.WithRouteProbes(preparedRollbackSender{check: func(_, _, _, method, path string) (int, bool, error) {
		if method != "GET" || path != "/ready" {
			t.Errorf("unexpected probe %s %s", method, path)
		}
		probed <- struct{}{}
		return 204, true, nil
	}})

	start := time.Now().UTC().Add(-time.Minute)
	for i := range 3 * api.ServiceBindingCheckBatchSize {
		id := strconv.Itoa(i)
		op := api.RollbackOperation{ID: id, AppID: app.ID, CurrentDeploymentID: current.ID,
			Status: "blocked", Code: state.CodeRollbackStageHealthFailed, Progressive: true,
			Stages: []api.RollbackStage{{TrafficPercent: 10}}}
		store.rows = append(store.rows, state.PendingCheckedRollback{Operation: op,
			Cursor: state.PendingCheckedRollbackCursor{ID: id, UpdatedAt: start.Add(time.Duration(i) * time.Millisecond)}})
	}
	ready := api.RollbackOperation{ID: "ready", Progressive: true, Status: "ready", AppID: app.ID,
		TargetDeploymentID: target.ID, CurrentDeploymentID: current.ID, CreatedAt: start, Scope: api.DefaultEnvScope,
		VerificationPaths: []string{"/ready"}, Verification: &api.DatabaseSwitchVerification{Policy: api.DefaultDatabaseSwitchHealthPolicy()},
		PreCutoverHealth: &api.RollbackPreCutoverHealth{Status: "passed", StartedAt: &start, CheckedAt: &start,
			Probes: []api.DatabaseSwitchProbe{{Path: "/ready", Status: api.PromotionServingVerified, ObservedDeploymentID: target.ID, HTTPStatus: 204, CheckedAt: start}}},
		Stages: []api.RollbackStage{{TrafficPercent: 10, StartedAt: start,
			Traffic: api.RollbackLiveTraffic{Deadline: new(start.Add(5 * time.Minute))},
			Routing: &api.RollbackRouting{Generation: 1, Status: "applied", ExpectedGateways: 1, AcknowledgedGateways: 1, AppliedAt: &start}}},
	}
	store.rows = append(store.rows, state.PendingCheckedRollback{Operation: ready,
		Cursor: state.PendingCheckedRollbackCursor{ID: ready.ID, UpdatedAt: start.Add(time.Second)}})

	if err := e.s.sweepCheckedRollbacks(ctx, ctx, workers); err != nil {
		t.Fatal(err)
	}
	select {
	case <-probed:
	case <-ctx.Done():
		t.Fatal("restoration backlog hid a probe with a free slot")
	}
}

type expiringPagedRollbackStore struct {
	*pagedStagedRollbackStore
	stopExpired func()
}

func (s *expiringPagedRollbackStore) StopExpiredCheckedRollbackStages(context.Context) error {
	s.stopExpired()
	return nil
}

func TestCheckedRollbackExpiryBypassesProbeBacklog(t *testing.T) {
	e, app, deploy := codeRollbackHealthFixture(t, []string{"/ready"})
	target, current := deploy(), deploy()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	workers := newCheckedRollbackWorkers()
	defer workers.wait()
	defer cancel()
	for i := range promotionCheckBatch {
		workers.probes.start(ctx, api.RollbackOperation{ID: "busy-" + strconv.Itoa(i)}, func(_ context.Context, work context.Context, _ api.RollbackOperation) {
			<-work.Done()
		})
	}

	restored := make(chan api.RollbackOperation, 1)
	store := &expiringPagedRollbackStore{pagedStagedRollbackStore: &pagedStagedRollbackStore{
		stagedRollbackStore: &stagedRollbackStore{
			appRollbackTrafficStore: &appRollbackTrafficStore{MemStore: e.store},
			target:                  target.ID,
			current:                 current.ID,
			restore: func(_ context.Context, op api.RollbackOperation) error {
				restored <- op
				return nil
			},
		},
	}}
	e.s.store = statetest.NewMem(store)
	older := time.Now().Add(-time.Minute)
	for i := range 3 * api.ServiceBindingCheckBatchSize {
		id := strconv.Itoa(i)
		store.rows = append(store.rows, state.PendingCheckedRollback{
			Operation: api.RollbackOperation{ID: id, Status: "ready", PreCutoverHealth: &api.RollbackPreCutoverHealth{Status: "pending"}},
			Cursor:    state.PendingCheckedRollbackCursor{ID: id, UpdatedAt: older.Add(time.Duration(i) * time.Millisecond)},
		})
	}
	expired := api.RollbackOperation{ID: "expired", Status: "ready", Progressive: true, AppID: app.ID,
		TargetDeploymentID: target.ID, CurrentDeploymentID: current.ID,
		Stages: []api.RollbackStage{{TrafficPercent: 50, Traffic: api.RollbackLiveTraffic{Deadline: &older}}}}
	store.rows = append(store.rows, state.PendingCheckedRollback{Operation: expired,
		Cursor: state.PendingCheckedRollbackCursor{ID: expired.ID, UpdatedAt: older.Add(time.Second)}})
	store.stopExpired = func() {
		// The PostgreSQL integration test covers how the scan selects and
		// durably stops this row without touching the earlier probe rows.
		stop := &store.rows[len(store.rows)-1].Operation
		stop.Status, stop.Code = "blocked", stop.ActiveRollbackStage().TimeoutCode()
	}

	if err := e.s.sweepCheckedRollbacks(ctx, ctx, workers); err != nil {
		t.Fatal(err)
	}
	select {
	case op := <-restored:
		if op.ID != expired.ID || op.Status != "failed" || op.Code != expired.ActiveRollbackStage().TimeoutCode() {
			t.Fatalf("unexpected restoration: %+v", op)
		}
	case <-ctx.Done():
		t.Fatal("saturated probes hid the expired split")
	}
}

func TestCheckedRollbackDeadlineRestorationBypassesOlderRetries(t *testing.T) {
	e, app, deploy := codeRollbackHealthFixture(t, []string{"/ready"})
	current := deploy()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	workers := newCheckedRollbackWorkers()
	defer workers.wait()
	defer cancel()

	restored := make(chan api.RollbackOperation, 1)
	release := make(chan struct{})
	store := &expiringPagedRollbackStore{pagedStagedRollbackStore: &pagedStagedRollbackStore{
		stagedRollbackStore: &stagedRollbackStore{
			appRollbackTrafficStore: &appRollbackTrafficStore{MemStore: e.store},
			restore: func(work context.Context, op api.RollbackOperation) error {
				if op.ID == "expired" {
					restored <- op
					return nil
				}
				select {
				case <-release:
				case <-work.Done():
				}
				return context.DeadlineExceeded
			},
		},
	}}
	e.s.store = statetest.NewMem(store)
	start := time.Now().Add(-time.Minute)
	for i := range 3 * api.ServiceBindingCheckBatchSize {
		id := strconv.Itoa(i)
		op := api.RollbackOperation{ID: id, AppID: app.ID, CurrentDeploymentID: current.ID,
			Status: "blocked", Code: state.CodeRollbackStageHealthFailed, Progressive: true,
			Stages: []api.RollbackStage{{TrafficPercent: 10}}}
		store.rows = append(store.rows, state.PendingCheckedRollback{Operation: op,
			Cursor: state.PendingCheckedRollbackCursor{ID: id, UpdatedAt: start.Add(time.Duration(i) * time.Millisecond)}})
	}
	store.stopExpired = func() {}
	err := e.s.sweepCheckedRollbacks(ctx, ctx, workers)
	close(release)
	workers.wait()
	if err != nil {
		t.Fatal(err)
	}
	if workers.recovery.through.IsZero() {
		t.Fatal("fixture did not leave work waiting in the older restoration scan")
	}

	release = make(chan struct{})
	defer close(release)
	store.stopExpired = func() {
		op := api.RollbackOperation{ID: "expired", AppID: app.ID, CurrentDeploymentID: current.ID,
			Status: "blocked", Code: api.CodeRollbackCutoverExpired, Progressive: true,
			Stages: []api.RollbackStage{{TrafficPercent: 50}}}
		store.rows = append(store.rows, state.PendingCheckedRollback{Operation: op,
			Cursor: state.PendingCheckedRollbackCursor{ID: op.ID, UpdatedAt: time.Now()}})
	}
	if err := e.s.sweepCheckedRollbacks(ctx, ctx, workers); err != nil {
		t.Fatal(err)
	}
	select {
	case op := <-restored:
		if op.Status != "failed" || op.Code != api.CodeRollbackCutoverExpired {
			t.Fatalf("unexpected deadline restoration: %+v", op)
		}
	case <-ctx.Done():
		t.Fatal("older restoration retries took every available slot")
	}
}

type leasedStagedRollbackStore struct {
	*pagedStagedRollbackStore
	claim    func(int) ([]state.CheckedRollbackRestorationClaim, error)
	claimOne func(string) (state.CheckedRollbackRestorationClaim, error)
	finish   func(state.CheckedRollbackRestorationClaim)
}

func (s *leasedStagedRollbackStore) ClaimCheckedRollbackRestoration(_ context.Context, id string) (state.CheckedRollbackRestorationClaim, error) {
	return s.claimOne(id)
}

func (s *leasedStagedRollbackStore) ClaimCheckedRollbackRestorations(_ context.Context, limit int) ([]state.CheckedRollbackRestorationClaim, error) {
	return s.claim(limit)
}

func (s *leasedStagedRollbackStore) FinishCheckedRollbackRestoration(_ context.Context, claim state.CheckedRollbackRestorationClaim) error {
	s.finish(claim)
	return nil
}

func (s *leasedStagedRollbackStore) ListPendingCheckedRollbackPage(ctx context.Context, after state.PendingCheckedRollbackCursor, through time.Time, queue state.PendingCheckedRollbackQueue) ([]state.PendingCheckedRollback, error) {
	if queue != state.PendingRollbackProgress {
		return nil, state.ErrCheckedRollbackChanged
	}
	return s.pagedStagedRollbackStore.ListPendingCheckedRollbackPage(ctx, after, through, queue)
}

func TestCheckedRollbackClaimsOnlyAvailableRestorationSlots(t *testing.T) {
	e, app, deploy := codeRollbackHealthFixture(t, []string{"/ready"})
	current := deploy()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	workers := newCheckedRollbackWorkers()
	defer workers.wait()
	defer cancel()
	for i := range promotionCheckBatch - 1 {
		workers.restorations.start(ctx, api.RollbackOperation{ID: "busy-" + strconv.Itoa(i)}, func(_ context.Context, work context.Context, _ api.RollbackOperation) {
			<-work.Done()
		})
	}

	op := api.RollbackOperation{ID: "claimed", AppID: app.ID, CurrentDeploymentID: current.ID,
		Status: "blocked", Code: state.CodeRollbackStageHealthFailed, Progressive: true,
		Stages: []api.RollbackStage{{TrafficPercent: 50}}}
	finish := make(chan state.CheckedRollbackRestorationClaim, 1)
	store := &leasedStagedRollbackStore{
		pagedStagedRollbackStore: &pagedStagedRollbackStore{stagedRollbackStore: &stagedRollbackStore{
			appRollbackTrafficStore: &appRollbackTrafficStore{MemStore: e.store},
			restore: func(_ context.Context, got api.RollbackOperation) error {
				if got.ID != op.ID || got.Status != "failed" {
					t.Errorf("unexpected claimed write: %+v", got)
				}
				return context.DeadlineExceeded
			},
		}},
		claim: func(limit int) ([]state.CheckedRollbackRestorationClaim, error) {
			if limit != 1 {
				t.Errorf("claimed work for %d slots, want 1", limit)
				return nil, state.ErrCheckedRollbackChanged
			}
			return []state.CheckedRollbackRestorationClaim{{Operation: op, LeaseUntil: time.Now().Add(time.Minute)}}, nil
		},
		finish: func(got state.CheckedRollbackRestorationClaim) {
			finish <- got
		},
	}
	e.s.store = statetest.NewMem(store)
	if err := e.s.sweepCheckedRollbacks(ctx, ctx, workers); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-finish:
		if got.Operation.ID != op.ID || got.LeaseUntil.IsZero() {
			t.Fatalf("failed attempt lost its claim before requeue: %+v", got)
		}
	case <-ctx.Done():
		t.Fatal("failed restoration did not record its retry")
	}
}
