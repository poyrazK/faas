package state

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routehealth"
	"github.com/onebox-faas/faas/pkg/routemonitor"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ProgressiveRollbackStore commits a fresh, target-attributed probe round
// against the locked split. A store without staged routing must reject intent.
type ProgressiveRollbackStore interface {
	CommitRollbackStage(context.Context, api.RollbackOperation, []api.DatabaseSwitchProbe) (api.RollbackOperation, error)
}

var ErrProgressiveRollbackScopeMismatch = errors.New("state: progressive rollback requires one routing scope")

const CodeRollbackStageHealthFailed = "rollback_stage_health_failed"

func sameActiveRollbackStage(current, observed api.RollbackOperation) bool {
	a, b := current.ActiveRollbackStage(), observed.ActiveRollbackStage()
	if a == nil || b == nil || a.TrafficPercent != b.TrafficPercent || !a.StartedAt.Equal(b.StartedAt) ||
		current.TargetDeploymentID != observed.TargetDeploymentID || current.CurrentDeploymentID != observed.CurrentDeploymentID {
		return false
	}
	if a.Routing == nil || b.Routing == nil {
		return a.Routing == b.Routing
	}
	return a.Routing.Generation == b.Routing.Generation
}

func checkProgressiveRollbackScope(ctx context.Context, tx pgx.Tx, r api.RollbackOperation, targetScope string) error {
	if !r.Progressive {
		return nil
	}
	var currentScope string
	if err := tx.QueryRow(ctx, `SELECT scope FROM deployments WHERE id=$1 AND app_id=$2`,
		r.CurrentDeploymentID, r.AppID).Scan(&currentScope); err != nil {
		return mapErr(err)
	}
	// The gateway uses named production weights exclusively while a named
	// release is serving. It cannot acknowledge a split across the two scopes.
	if normalizedDeploymentScope(currentScope) != normalizedDeploymentScope(targetScope) {
		return ErrProgressiveRollbackScopeMismatch
	}
	return nil
}

type deferStageRestoreKey struct{}

// WithDeferredRollbackStageRestore lets the worker commit a stop and leave
// withdrawal to its dedicated restoration workers.
func WithDeferredRollbackStageRestore(ctx context.Context) context.Context {
	return context.WithValue(ctx, deferStageRestoreKey{}, true)
}

// DeferRollbackStageRestore latches a failed stage if the predecessor's
// recovery checks cannot run. Only withdrawal may follow this transition.
func DeferRollbackStageRestore(ctx context.Context, store CheckedRollbackStore, op api.RollbackOperation, code string, blockers []api.BindingCheckFinding) error {
	if op.ActiveRollbackStage() == nil {
		return ErrInvalidArgument
	}
	return store.UpdateCheckedRollback(WithDeferredRollbackStageRestore(ctx), op, "blocked", code, blockers)
}

func (s *PgStore) CommitRollbackStage(ctx context.Context, snapshot api.RollbackOperation, probes []api.DatabaseSwitchProbe) (api.RollbackOperation, error) {
	if snapshot.ActiveRollbackStage() == nil {
		return snapshot, ErrInvalidArgument
	}
	return s.commitCheckedRollback(ctx, snapshot, probes)
}

// LockCheckedRollbackScope must precede this check. The stage timestamp
// distinguishes a previous split on the same deployment pair from this one.
// The ordinary canary scheduler ignores this target (zero canary steps).
func matchRollbackSplit(ctx context.Context, tx pgx.Tx, r api.RollbackOperation) error {
	stage := r.ActiveRollbackStage()
	if stage == nil || len(r.Stages) > 2 || len(r.Stages) == 1 && stage.TrafficPercent != 10 ||
		len(r.Stages) == 2 && stage.TrafficPercent != 50 || stage.RestoredAt != nil {
		return ErrCheckedRollbackChanged
	}
	var matches bool
	err := tx.QueryRow(ctx, `SELECT
		count(*) FILTER (WHERE id=$3 AND traffic_percent=$5 AND deleted_at IS NULL
			AND canary_total_steps=0 AND rollout_state='pending' AND canary_step_started_at=$6) = 1 AND
		count(*) FILTER (WHERE id=$4 AND traffic_percent=100-$5 AND deleted_at IS NULL
			AND canary_step>=canary_total_steps AND rollout_state NOT IN ('pending','rolling_out')) = 1 AND
		count(*) FILTER (WHERE id NOT IN ($3,$4) AND (traffic_percent>0 OR rollout_state IN ('pending','rolling_out'))) = 0 AND
		count(*) FILTER (WHERE id IN ($3,$4) AND greatest(promoted_at,rollout_completed_at)>$6) = 0
		FROM deployments WHERE app_id=$1 AND scope=ANY($2::text[]) AND status='live'`,
		r.AppID, servingLaneScopes(r.Scope), r.TargetDeploymentID, r.CurrentDeploymentID, stage.TrafficPercent, stage.StartedAt).Scan(&matches)
	if err != nil {
		return err
	}
	if !matches {
		return ErrCheckedRollbackChanged
	}
	return nil
}

func notifyRollbackWeights(ctx context.Context, tx pgx.Tx, r api.RollbackOperation) error {
	return sqlc.New().NotifyCheckedRollbackCutover(ctx, tx, sqlc.NotifyCheckedRollbackCutoverParams{
		AppID: r.AppID, TargetID: r.TargetDeploymentID, CurrentID: r.CurrentDeploymentID,
	})
}

// Check the deadline of the split being replaced after all publication writes.
func checkRollbackPublicationDeadline(r api.RollbackOperation, previous *api.RollbackStage) error {
	now := time.Now()
	if r.CutoverDeadline != nil && !now.Before(*r.CutoverDeadline) {
		return ErrRollbackCutoverExpired
	}
	if previous != nil && (previous.Traffic.Deadline == nil || !now.Before(*previous.Traffic.Deadline)) {
		return ErrRollbackStageCutoverExpired
	}
	return nil
}

// Run deferred deployment triggers and their lock waits while publication
// can still be withdrawn. Bound both this work and the final commit by the
// earliest applicable deadline.
func commitRollbackPublication(ctx context.Context, tx pgx.Tx, r api.RollbackOperation, previous *api.RollbackStage) error {
	if r.CutoverDeadline == nil && previous == nil {
		return tx.Commit(ctx)
	}
	if err := checkRollbackPublicationDeadline(r, previous); err != nil {
		return err
	}
	deadline := r.CutoverDeadline
	if previous != nil && (deadline == nil || previous.Traffic.Deadline.Before(*deadline)) {
		deadline = previous.Traffic.Deadline
	}
	publish, cancel := context.WithDeadline(ctx, *deadline)
	defer cancel()
	_, err := tx.Exec(publish, "SET CONSTRAINTS ALL IMMEDIATE")
	if deadlineErr := checkRollbackPublicationDeadline(r, previous); deadlineErr != nil {
		return deadlineErr
	}
	if err != nil {
		return err
	}
	return tx.Commit(publish)
}

// Adjust both weights, the stage marker and the receipt in one transaction.
// No deployment is retired, no undo is armed and no final audit is emitted here.
func startRollbackStage(ctx context.Context, tx pgx.Tx, r *api.RollbackOperation, percent int) error {
	previous := r.ActiveRollbackStage()
	var start time.Time
	if err := tx.QueryRow(ctx, `UPDATE deployments SET traffic_percent=$2,canary_step_started_at=clock_timestamp()
		WHERE id=$1 RETURNING canary_step_started_at`, r.TargetDeploymentID, percent).Scan(&start); err != nil {
		return mapErr(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE deployments SET traffic_percent=$2 WHERE id=$1`, r.CurrentDeploymentID, 100-percent); err != nil {
		return mapErr(err)
	}
	start = start.UTC()
	stageTimeout := api.RollbackTrafficStageTimeout
	if r.TrafficWindowSeconds != 0 {
		stageTimeout = api.RollbackExtendedTrafficStageTimeout
	}
	deadline := start.Add(max(stageTimeout, time.Duration(r.Verification.Policy.TimeoutSeconds)*time.Second))
	r.Stages = append(r.Stages, api.RollbackStage{TrafficPercent: percent, StartedAt: start,
		Traffic: api.RollbackLiveTraffic{Status: "checking", Deadline: &deadline, MonitorRevision: r.LiveTraffic.MonitorRevision, VerifyLatency: true}})
	stage := &r.Stages[len(r.Stages)-1]
	route, err := startProgressiveRollbackRouting(ctx, tx, *r, percent, start)
	if err != nil {
		return err
	}
	stage.Routing = route
	stage.Traffic.Reason = "awaiting_gateways"
	if r.GuardRegressions {
		stage.RegressionGuard = pendingRollbackRegressionGuard(route)
	}
	r.Status, r.Code, r.Blockers, r.UpdatedAt = "ready", "", nil, start
	if err := notifyRollbackWeights(ctx, tx, *r); err != nil {
		return err
	}
	if err := saveCheckedRollback(ctx, tx, *r); err != nil {
		return err
	}
	return commitRollbackPublication(ctx, tx, *r, previous)
}

// A partial failure is a withdrawal of this exact split. The predecessor
// still has to satisfy the ordinary recovery and binding release guards.
func (s *PgStore) restoreRollbackSplit(ctx context.Context, tx pgx.Tx, r *api.RollbackOperation) error {
	if err := matchRollbackSplit(ctx, tx, *r); err != nil {
		return err
	}
	if err := s.authorizeProductionLifecycle(ctx, tx, r.CurrentDeploymentID, true); err != nil {
		return err
	}
	if err := pgAuthorizeBindingRelease(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE deployments SET traffic_percent=CASE WHEN id=$1 THEN 0 ELSE 100 END
		WHERE id IN ($1,$2)`, r.TargetDeploymentID, r.CurrentDeploymentID); err != nil {
		return mapErr(err)
	}
	var restoredAt time.Time
	if err := tx.QueryRow(ctx, `UPDATE deployments SET canary_step_started_at=clock_timestamp()
		WHERE id=$1 RETURNING canary_step_started_at`, r.TargetDeploymentID).Scan(&restoredAt); err != nil {
		return mapErr(err)
	}
	route, err := startProgressiveRollbackRouting(ctx, tx, *r, 0, restoredAt)
	if err != nil {
		return err
	}
	r.Restoration = route
	stage := r.ActiveRollbackStage()
	if stage.Traffic.Status == "checking" {
		stage.Traffic.Status = "stopped"
	}
	return nil
}

// Publish the failure while the verified split is locked. A restoration error
// must leave this receipt blocked so the next round can only withdraw it.
func (s *PgStore) commitFailedRollbackStage(ctx context.Context, tx pgx.Tx, r api.RollbackOperation, account, code string) (api.RollbackOperation, error) {
	r = blockedRollback(r, "blocked", code, nil)
	if err := saveCheckedRollback(ctx, tx, r); err != nil {
		return r, err
	}
	if err := tx.Commit(ctx); err != nil || ctx.Value(deferStageRestoreKey{}) == true {
		return r, err
	}
	if err := s.UpdateCheckedRollback(ctx, r, "failed", r.Code, r.Blockers); err != nil {
		return r, err
	}
	return s.GetCheckedRollback(ctx, account, r.AppID, r.ID)
}

// The caller holds the app, operation and lane locks. On drift, close the
// operation without writing either deployment or claiming a restoration.
func (s *PgStore) failRollbackStage(ctx context.Context, tx pgx.Tx, r *api.RollbackOperation, code string, blockers []api.BindingCheckFinding) error {
	err := s.restoreRollbackSplit(ctx, tx, r)
	if err != nil {
		if !errors.Is(err, ErrCheckedRollbackChanged) || r.CancelledBy != "" && !RollbackCancellationPending(*r) {
			return err
		}
		r.StoppedAt = nil
		r.CancelledBy = ""
		code = "rollback_deployment_changed"
	} else {
		if err = sqlc.New().FailCheckedRollbackTarget(ctx, tx, mustPgUUID(r.TargetDeploymentID)); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `SELECT pg_notify('deployment_changed',jsonb_build_object(
			'app_id',app_id,'deployment_id',id,'status',status)::text)
			FROM deployments WHERE id IN ($1,$2)`, r.TargetDeploymentID, r.CurrentDeploymentID); err != nil {
			return err
		}
	}
	*r = blockedRollback(*r, "failed", code, blockers)
	if err = saveCheckedRollback(ctx, tx, *r); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Read settled windows anchored to this specific split.
// A missing sample is never a pass. A failed check cannot be retried into
// a promotion by replaying an older worker snapshot.
func checkRollbackStage(ctx context.Context, tx pgx.Tx, r *api.RollbackOperation, account string, probes []api.DatabaseSwitchProbe) (bool, string, error) {
	stage := r.ActiveRollbackStage()
	now := time.Now().UTC()
	if stage.Traffic.Deadline == nil || !now.Before(*stage.Traffic.Deadline) {
		return false, stage.TimeoutCode(), nil
	}
	c, err := pgRouteMonitorConfig(ctx, tx, account, r.AppID)
	if err != nil {
		return false, "", err
	}
	if err := checkRollbackMonitor(r, c, nil); err != nil {
		return false, "", err
	}
	if stage.Routing == nil {
		// Adopt an in-flight split from an older worker without carrying its
		// observations across the new acknowledgement barrier.
		stage.Routing, err = startProgressiveRollbackRouting(ctx, tx, *r, stage.TrafficPercent, stage.StartedAt)
		if err != nil {
			return false, "", err
		}
		stage.HealthySince, stage.LastHealthyAt, stage.Successes = nil, nil, 0
		stage.Traffic = api.RollbackLiveTraffic{Status: "checking", Reason: "awaiting_gateways",
			Deadline: stage.Traffic.Deadline, MonitorRevision: c.Revision, VerifyLatency: true}
		if r.GuardRegressions {
			stage.RegressionGuard = pendingRollbackRegressionGuard(stage.Routing)
		}
		return false, "", nil
	}
	if err := lockProgressiveRollbackRouting(ctx, tx, r.ID, stage.Routing.Generation); err != nil {
		return false, "", err
	}
	stage.Routing, err = readProgressiveRollbackRouting(ctx, tx, r.ID, stage.Routing.Generation)
	if err != nil {
		return false, "", err
	}
	if r.GuardRegressions && !stage.RegressionGuard.MatchesRouting(stage.Routing) {
		stage.RegressionGuard = pendingRollbackRegressionGuard(stage.Routing)
	}
	if !stage.Routing.Confirmed() {
		stage.HealthySince, stage.LastHealthyAt, stage.Successes = nil, nil, 0
		stage.Traffic = api.RollbackLiveTraffic{Status: "checking", Reason: "awaiting_gateways",
			Deadline: stage.Traffic.Deadline, MonitorRevision: c.Revision, VerifyLatency: true}
		return false, "", nil
	}
	anchor := *stage.Routing.AppliedAt
	if probes == nil || len(probes) > 0 && probes[0].CheckedAt.Before(anchor) {
		// Gateway membership may have changed while the worker was probing.
		return false, "", nil
	}
	if !r.ValidStageProbes(probes, now) {
		return false, CodeRollbackStageHealthFailed, nil
	}
	if stage.LastHealthyAt != nil && now.Sub(*stage.LastHealthyAt) < api.DatabaseSwitchCheckInterval {
		return false, "", nil
	}
	if stage.LastHealthyAt == nil || stage.HealthySince == nil || stage.HealthySince.Before(anchor) ||
		now.Sub(*stage.LastHealthyAt) > RollbackPreCutoverWindow {
		stage.HealthySince, stage.Successes = &now, 0
	}
	stage.Successes++
	stage.LastHealthyAt = &now
	report, comparisons, err := rollbackTrafficReportsTx(ctx, tx, account, r.AppID, r.TargetDeploymentID, r.CurrentDeploymentID, anchor, appRollbackTrafficPolicy(c, true))
	if err != nil {
		return false, "", err
	}
	checked := time.Now().UTC()
	g := api.RollbackLiveTraffic{Status: "checking", Reason: "evidence_unavailable", CheckedAt: &checked,
		MonitorRevision: c.Revision, VerifyLatency: true, Deadline: stage.Traffic.Deadline}
	g.RouteGeneration = stage.Routing.Generation
	comparison, failure := evaluateRollbackStageTraffic(*r, stage, g, report, comparisons, api.RouteHealthWindow, checked)
	if failure == "" && r.TrafficWindowSeconds != 0 && checked.Before(*g.Deadline) &&
		comparison != nil && stage.Traffic.WindowStart != nil &&
		(comparison.Reason == "" || comparison.Reason == "insufficient_samples") && rollbackStageSamplesSparse(report, comparisons) {
		window := time.Duration(r.TrafficWindowSeconds) * time.Second
		windows := routehealth.WindowsOfLength(report.CheckedAt, window)
		if windows[0].Start.Before(anchor) {
			stage.RegressionGuard = pendingRollbackRegressionGuard(stage.Routing)
			stage.RegressionGuard.Reason = "awaiting_longer_windows"
		} else {
			long, observations, err := readExtendedRollbackTraffic(ctx, tx, account, r.CurrentDeploymentID, report, windows)
			if err != nil {
				return false, "", err
			}
			checked = time.Now().UTC()
			comparison, failure = evaluateRollbackStageTraffic(*r, stage, g, long, observations, window, checked)
		}
	}
	if comparison != nil {
		if err := saveRollbackStageComparison(ctx, tx, r.ID, stage.TrafficPercent, comparison); err != nil {
			return false, "", err
		}
	}
	if failure != "" {
		return false, failure, nil
	}
	if !checked.Before(*g.Deadline) {
		return false, stage.TimeoutCode(), nil
	}
	return r.PassedRollbackStage(*stage), "", nil
}

func evaluateRollbackStageTraffic(r api.RollbackOperation, stage *api.RollbackStage, g api.RollbackLiveTraffic, report api.RouteMonitorReport, observations []api.RouteHealthFinding, window time.Duration, checked time.Time) (*api.RollbackStageComparison, string) {
	stage.Traffic = rollbackWindowResultFor(r, g, report, *stage.Routing.AppliedAt, checked, window)
	comparison := rollbackStageComparison(report, observations, *stage.Routing, window)
	var failure string
	if r.GuardRegressions {
		failure = assessRollbackRegression(stage, report, observations, comparison)
	}
	if stage.Traffic.Status == "failed" {
		failure = "rollback_stage_" + stage.Traffic.Reason
	}
	return comparison, failure
}

// Re-rank the requests in the longer windows. Whole-window telemetry coverage
// matters even when the most recent one-minute buckets have no gaps.
func readExtendedRollbackTraffic(ctx context.Context, tx pgx.Tx, account, predecessor string, report api.RouteMonitorReport, windows []api.RouteHealthWindowEvidence) (api.RouteMonitorReport, []api.RouteHealthFinding, error) {
	routes := make([]api.RouteMonitorFinding, len(report.Routes))
	for i, route := range report.Routes {
		routes[i] = api.RouteMonitorFinding{Route: route.Route}
		for _, w := range windows {
			routes[i].Windows = append(routes[i].Windows, api.RouteMonitorWindow{Start: w.Start, End: w.End})
		}
	}
	report.Routes = routes
	lost, err := pgRouteTelemetryLostBetween(ctx, tx, windows[0].Start, windows[len(windows)-1].End)
	if err != nil {
		return report, nil, err
	}
	if lost {
		routemonitor.Evaluate(&report, routeMonitorTelemetryUnavailable)
		return report, nil, nil
	}
	observations, err := pgReadRouteMonitorTrafficInWindows(ctx, tx, account, &report, predecessor, windows)
	if err == nil {
		routemonitor.Evaluate(&report, "")
	}
	return report, observations, err
}
