package state

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routehealth"
	"github.com/onebox-faas/faas/pkg/routemonitor"
)

var ErrRollbackMonitorChanged = errors.New("state: rollback requires unchanged production route budgets")
var errRollbackGatewayEvidencePending = errors.New("state: rollback requires evidence from the current gateway acknowledgements")

func appRollbackTrafficPolicy(c api.RouteMonitorConfig, latency bool) ProjectRollbackLiveTrafficPolicy {
	if !latency {
		return RollbackTrafficPolicy(c)
	}
	return ProjectRollbackLiveTrafficPolicy{Revision: c.Revision, Routes: routemonitor.CloneRoutes(c.Routes)}
}

// The configuration revision is immutable, so no route list or raw telemetry
// needs to be copied into the public operation receipt.
func checkRollbackMonitor(r *api.RollbackOperation, c api.RouteMonitorConfig, observation *RollbackTrafficObservation) error {
	g := r.LiveTraffic
	if c.AppID != r.AppID || !c.Enabled || c.Revision <= 0 ||
		g.MonitorRevision != 0 && g.MonitorRevision != c.Revision {
		return ErrRollbackMonitorChanged
	}
	var hasLatency, hasErrors bool
	for _, route := range c.Routes {
		hasLatency = hasLatency || route.MaxP95MS > 0
		hasErrors = hasErrors || route.Max5xxRateBPS != nil
	}
	if g.VerifyLatency && !hasLatency || (!g.VerifyLatency || r.UndoOnLiveTrafficFailure || r.Progressive) && !hasErrors {
		return ErrRollbackMonitorChanged
	}
	// A partial report could omit a slow route. Check every selector and
	// budget against the locked revision before accepting the observation.
	if observation != nil && observation.Report.ObservationAnchor != nil {
		routes := make([]api.RouteMonitorRoute, len(observation.Report.Routes))
		for i, f := range observation.Report.Routes {
			routes[i] = f.Route
		}
		if !routemonitor.RoutesEqual(routes, appRollbackTrafficPolicy(c, g.VerifyLatency).Routes) {
			return ErrRollbackMonitorChanged
		}
	}
	g.MonitorRevision = c.Revision
	return nil
}

func checkRollbackMonitorTx(ctx context.Context, tx pgx.Tx, r *api.RollbackOperation, observation *RollbackTrafficObservation) error {
	var account string
	if err := tx.QueryRow(ctx, "select account_id::text from apps where id=$1", r.AppID).Scan(&account); err != nil {
		return err
	}
	c, err := pgRouteMonitorConfig(ctx, tx, account, r.AppID)
	if err != nil {
		return err
	}
	return checkRollbackMonitor(r, c, observation)
}

type RollbackTrafficObservation struct {
	Generation int64
	Report     api.RouteMonitorReport
}

type RollbackTrafficReader interface {
	ObserveRollbackTraffic(context.Context, api.RollbackOperation) (RollbackTrafficObservation, error)
}

// Read the exact route, monitor and counts in a single snapshot. A recheck
// discards all windows predating that attempt, even for the same deployment.
func (s *PgStore) ObserveRollbackTraffic(ctx context.Context, r api.RollbackOperation) (RollbackTrafficObservation, error) {
	var o RollbackTrafficObservation
	if r.LiveTraffic == nil || r.Verification == nil || r.Verification.Current == nil {
		return o, ErrInvalidArgument
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return o, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	var account string
	var applied *time.Time
	err = tx.QueryRow(ctx, `select a.account_id::text,r.generation,`+projectRollbackFinalAppliedAt+`
 from project_rollback_http_recovery r join apps a on a.id=r.app_id
 where r.operation_id is null and r.rollback_id=$1 and r.app_id=$2 and r.target_id=$3
 and r.generation is not null and `+projectRollbackRouteCurrent, r.ID, r.AppID, r.TargetDeploymentID).Scan(&account, &o.Generation, &applied)
	if err != nil {
		return o, mapErr(err)
	}
	if applied == nil {
		return o, nil
	}
	c, err := pgRouteMonitorConfig(ctx, tx, account, r.AppID)
	if err != nil {
		return o, err
	}
	if !c.Enabled || c.Revision != r.LiveTraffic.MonitorRevision {
		return o, ErrRollbackMonitorChanged
	}
	anchor := rollbackTrafficAnchor(r.Verification.Current.StartedAt, *applied)
	o.Report, err = rollbackTrafficReportTx(ctx, tx, account, r.AppID, r.TargetDeploymentID, anchor, appRollbackTrafficPolicy(c, r.LiveTraffic.VerifyLatency))
	return o, err
}

// The read can race with another serving period or a change to the monitor.
// Check both again under the app and deployment locks when writing evidence,
// admitting an automatic undo and starting its cutover.
func checkRollbackTrafficRouteTx(ctx context.Context, tx pgx.Tx, r api.RollbackOperation, generation int64, observation *RollbackTrafficObservation) error {
	if err := checkRollbackMonitorTx(ctx, tx, &r, observation); err != nil {
		return err
	}
	if r.Progressive && r.Routing != nil {
		if generation == 0 {
			generation = r.Routing.Generation
		}
		applied, err := lockRollbackFinalGatewayConfirmation(ctx, tx, r, generation)
		if err != nil {
			return err
		}
		if applied == nil {
			return errRollbackGatewayEvidencePending
		}
		anchor := rollbackTrafficAnchor(r.Verification.Current.StartedAt, *applied)
		if observation != nil && observation.Report.ObservationAnchor != nil && !observation.Report.ObservationAnchor.Equal(anchor) {
			return errRollbackGatewayEvidencePending
		}
		if observation == nil && r.AutoUndoStatus == "started" &&
			(r.LiveTraffic.ObserveAfter == nil || !r.LiveTraffic.ObserveAfter.Equal(anchor)) {
			return errRollbackGatewayEvidencePending
		}
		return nil
	}
	if generation == 0 {
		return nil
	}
	var current bool
	err := tx.QueryRow(ctx, `select exists(select 1 from project_rollback_http_recovery r
 where r.operation_id is null and r.rollback_id=$1 and r.app_id=$2 and r.target_id=$3
 and r.generation=$4 and `+projectRollbackRouteCurrent+`)`, r.ID, r.AppID, r.TargetDeploymentID, generation).Scan(&current)
	if err != nil {
		return err
	}
	if !current {
		return ErrCheckedRollbackChanged
	}
	return nil
}

// Serialize against roster changes and acknowledgements, and pin the
// expected boot rows while the caller records evidence or admits an undo.
func lockRollbackFinalGatewayConfirmation(ctx context.Context, tx pgx.Tx, op api.RollbackOperation, generation int64) (*time.Time, error) {
	if err := lockProgressiveGatewayRoster(ctx, tx); err != nil {
		return nil, err
	}
	var locked int64
	err := tx.QueryRow(ctx, `select generation from project_rollback_http_recovery
		where rollback_id=$1 and generation=$2 and operation_id is null and target_percent is null for update`, op.ID, generation).Scan(&locked)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrCheckedRollbackChanged
	}
	if err != nil {
		return nil, err
	}
	if _, err := tx.Exec(ctx, `select o.node_name from project_rollback_http_recovery r
		join gateway_traffic_runtime_observations o on o.node_name=any(`+projectRollbackPendingGateways+`)
		where r.rollback_id=$1 order by o.node_name for share of o`, op.ID); err != nil {
		return nil, err
	}
	var applied *time.Time
	err = tx.QueryRow(ctx, `select `+projectRollbackFinalAppliedAt+` from project_rollback_http_recovery r
		where r.rollback_id=$1 and r.app_id=$2 and r.target_id=$3 and `+projectRollbackRouteCurrent,
		op.ID, op.AppID, op.TargetDeploymentID).Scan(&applied)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrCheckedRollbackChanged
	}
	return applied, err
}

// Evaluate only complete, unpooled windows. Recompute statuses from counts
// rather than trusting a verdict or a previous incident on the same route.
func rollbackTrafficResult(r api.RollbackOperation, o RollbackTrafficObservation, now time.Time) api.RollbackLiveTraffic {
	pinned := r.LiveTraffic
	g := api.RollbackLiveTraffic{Status: "checking", MonitorRevision: pinned.MonitorRevision, Deadline: pinned.Deadline, RouteGeneration: pinned.RouteGeneration, VerifyLatency: pinned.VerifyLatency}
	g.CheckedAt = &now
	g.Reason = "evidence_unavailable"
	if o.Generation == 0 {
		return g
	}
	if g.RouteGeneration != 0 && g.RouteGeneration != o.Generation {
		g.Status, g.Reason = "failed", "release_changed"
		return g
	}
	g.RouteGeneration = o.Generation
	return rollbackWindowResult(r, g, o.Report, r.Verification.Current.StartedAt, now)
}

// A partial split uses its own start time. Only the final route has a
// gateway generation and an acknowledgement barrier.
func rollbackWindowResult(r api.RollbackOperation, g api.RollbackLiveTraffic, report api.RouteMonitorReport, start, now time.Time) api.RollbackLiveTraffic {
	return rollbackWindowResultFor(r, g, report, start, now, api.RouteHealthWindow)
}

func rollbackWindowResultFor(r api.RollbackOperation, g api.RollbackLiveTraffic, report api.RouteMonitorReport, start, now time.Time, window time.Duration) api.RollbackLiveTraffic {
	if report.ObservationAnchor == nil {
		g.Reason = "awaiting_gateways"
		return g
	}
	if report.AppID != r.AppID || report.DeploymentID != r.TargetDeploymentID || report.Revision != g.MonitorRevision ||
		!report.Enabled || len(report.Routes) == 0 || report.ObservationAnchor.Before(start) ||
		report.CheckedAt.After(now) || now.Sub(report.CheckedAt) > 45*time.Second {
		return g
	}
	g.ObserveAfter, g.CheckedAt = report.ObservationAnchor, &report.CheckedAt
	if report.Status == "unknown" && report.Reason != "evidence_incomplete_or_unsettled" {
		g.Reason = report.Reason
		return g
	}
	windows := routehealth.WindowsOfLength(report.CheckedAt, window)
	g.Reason = "awaiting_traffic"
	if windows[0].Start.Before(*g.ObserveAfter) {
		return g
	}
	hasLatency := false
	for _, f := range report.Routes {
		if len(f.Windows) != len(windows) || len(f.PooledWindows) > 0 || f.Route.Max5xxRateBPS == nil && f.Route.MaxP95MS == 0 ||
			f.Route.MaxP95MS < 0 || f.Route.MaxP95MS > api.RouteHealthMaxP95BudgetMS {
			return g
		}
		hasLatency = hasLatency || f.Route.MaxP95MS > 0
		for i, w := range f.Windows {
			if !w.Start.Equal(windows[i].Start) || !w.End.Equal(windows[i].End) || w.Observed.ServerErrors < 0 || w.Observed.ServerErrors > w.Observed.Requests {
				return g
			}
			if f.Route.MaxP95MS > 0 {
				p95, n := w.Observed.P95LatencyMS, routehealth.LatencySamples(w.Observed)
				if n < 0 || n > w.Observed.Requests || p95 != nil && (*p95 < 0 || math.IsNaN(*p95) || math.IsInf(*p95, 0)) {
					g.Reason = "latency_evidence_unavailable"
					return g
				}
			}
		}
	}
	if hasLatency != g.VerifyLatency {
		g.Reason = "evidence_unavailable"
		return g
	}
	routemonitor.Evaluate(&report, "")
	g.WindowStart, g.WindowEnd = &windows[0].Start, &windows[len(windows)-1].End
	// A sustained 5xx breach takes precedence regardless of route order.
	for _, f := range report.Routes {
		if f.ErrorStatus == "violated" {
			g.Status, g.Reason = "failed", "5xx_budget_exceeded"
			g.Method, g.Path, g.Max5xxRateBPS = f.Route.Method, f.Route.Path, f.Route.Max5xxRateBPS
			for _, w := range f.Windows {
				g.Requests = append(g.Requests, w.Observed.Requests)
				g.ServerErrors = append(g.ServerErrors, w.Observed.ServerErrors)
			}
			return g
		}
	}
	// Bound the receipt to one route. Keep a sustained breach or, on
	// success, the route with the highest p95 relative to its budget.
	var closest *api.RouteMonitorFinding
	peak := -1.0
	for i := range report.Routes {
		f := &report.Routes[i]
		if f.LatencyStatus == "violated" {
			g.Status, g.Reason = "failed", "latency_budget_exceeded"
			recordRollbackLatency(&g, f)
			return g
		}
		for _, w := range f.Windows {
			if w.ErrorReason == "insufficient_requests" {
				g.Reason = "insufficient_traffic"
			}
			if w.LatencyReason == "insufficient_latency_requests" || w.LatencyReason == "latency_evidence_unavailable" {
				g.Reason = w.LatencyReason
			}
			if f.LatencyStatus == "healthy" {
				if ratio := *w.Observed.P95LatencyMS / float64(f.Route.MaxP95MS); ratio > peak {
					closest, peak = f, ratio
				}
			}
		}
	}
	if report.Status == "healthy" {
		g.Status, g.Reason = "passed", report.Reason
		if closest != nil {
			recordRollbackLatency(&g, closest)
		}
	}
	return g
}

func recordRollbackLatency(g *api.RollbackLiveTraffic, f *api.RouteMonitorFinding) {
	g.Method, g.Path, g.MaxP95MS = f.Route.Method, f.Route.Path, f.Route.MaxP95MS
	for _, w := range f.Windows {
		g.LatencyRequests = append(g.LatencyRequests, routehealth.LatencySamples(w.Observed))
		g.P95LatencyMS = append(g.P95LatencyMS, *w.Observed.P95LatencyMS)
	}
}

func trafficUndoRequired(source api.RollbackOperation, req appRollbackUndo, admission bool) bool {
	return (admission && req.lease != nil || !admission && source.AutoUndoStatus == "started") &&
		source.LiveTraffic != nil && (source.LiveTraffic.Reason == "5xx_budget_exceeded" || rollbackLatencyUndoTriggered(source))
}

// ConfirmRollbackTrafficFailure requires a fresh read of the same route and
// budget. A different breach, a recovery, or sparse traffic cannot authorize undo.
func ConfirmRollbackTrafficFailure(source api.RollbackOperation, o RollbackTrafficObservation, now time.Time) bool {
	if !rollbackAutoUndoEvidence(source) {
		return false
	}
	if rollbackLatencyUndoTriggered(source) {
		code, _ := assessRollbackLatencyConfirmation(source, o, nil, now)
		return code == ""
	}
	if source.Verification.Current.Code != "live_traffic_violated" {
		return false
	}
	saved := source.LiveTraffic
	next := rollbackTrafficResult(source, o, now)
	return next.Status == "failed" && next.Reason == "5xx_budget_exceeded" && next.RouteGeneration == saved.RouteGeneration &&
		next.Method == saved.Method && next.Path == saved.Path && next.Max5xxRateBPS != nil && *next.Max5xxRateBPS == *saved.Max5xxRateBPS &&
		next.ObserveAfter.Equal(*saved.ObserveAfter) && next.CheckedAt.After(*saved.CheckedAt) && !next.WindowEnd.Before(*saved.WindowEnd)
}

func (w rollbackHealthWrite) applyTraffic(r *api.RollbackOperation, live bool, now time.Time) (*time.Time, error) {
	g := r.LiveTraffic
	run := r.Verification.Current
	if g == nil || g.Status != "checking" || g.Deadline == nil || run.Status != "passed" || w.claim.Operation.LiveTraffic == nil ||
		w.claim.Operation.LiveTraffic.MonitorRevision != g.MonitorRevision || w.claim.Operation.LiveTraffic.VerifyLatency != g.VerifyLatency {
		return nil, ErrConflict
	}
	r.UpdatedAt = now
	code := "live_traffic_unavailable"
	switch {
	case !live || w.trafficChanged:
		g.Status, g.Reason = "failed", "release_changed"
	case w.monitorChanged:
		g.Status, g.Reason = "failed", "monitor_changed"
	case !now.Before(*g.Deadline):
		g.Status = "failed"
		code = "live_traffic_timeout"
	default:
		if w.gatewaysChanged {
			*g = api.RollbackLiveTraffic{
				Status: "checking", Reason: "awaiting_gateways", MonitorRevision: g.MonitorRevision,
				VerifyLatency: g.VerifyLatency, RouteGeneration: g.RouteGeneration, Deadline: g.Deadline, CheckedAt: &now,
			}
		} else if anchor := w.traffic.Report.ObservationAnchor; r.Progressive && r.Routing != nil &&
			anchor != nil && run.StableSince != nil && run.StableSince.Before(*anchor) {
			// The locked traffic anchor covers a new gateway acknowledgement.
			// Both gates need fresh evidence within the original traffic deadline.
			started := rollbackTrafficAnchor(now, *anchor)
			r.Verification.Current = &api.DatabaseSwitchVerificationRun{ID: run.ID, Status: "checking", StartedAt: started}
			*g = api.RollbackLiveTraffic{Status: "pending", MonitorRevision: g.MonitorRevision,
				VerifyLatency: g.VerifyLatency, RouteGeneration: g.RouteGeneration, Deadline: g.Deadline}
			return &now, nil
		} else {
			*g = rollbackTrafficResult(*r, *w.traffic, now)
		}
		switch g.Status {
		case "checking":
			next := now.Add(15 * time.Second)
			if next.After(*g.Deadline) {
				next = *g.Deadline
			}
			return &next, nil
		case "passed":
			if !r.VerifiedProduction() {
				return nil, ErrInvalidArgument
			}
			return nil, nil
		case "failed":
			if g.Reason == "5xx_budget_exceeded" && g.HasSettledWindows() {
				code = "live_traffic_violated"
			} else if g.Reason == "latency_budget_exceeded" && g.HasSettledWindows() {
				code = rollbackLatencyFailureCode
			}
		}
	}
	run.Status, run.Code, run.FinishedAt = "failed", code, &now
	if (r.UndoOnLiveTrafficFailure || r.UndoOnLatencyFailure) && run.ID == r.ID && len(r.Verification.History) == 0 {
		return scheduleRollbackAutoUndo(r, now), nil
	}
	return nil, nil
}

func (s *PgStore) FinishRollbackTraffic(ctx context.Context, c RollbackHealthClaim, o RollbackTrafficObservation) (api.RollbackOperation, error) {
	return s.writeRollbackHealth(ctx, c.AccountID, c.Operation.AppID, c.Operation.ID, rollbackHealthWrite{claim: &c, traffic: &o})
}
func (m *MemStore) FinishRollbackTraffic(ctx context.Context, c RollbackHealthClaim, o RollbackTrafficObservation) (api.RollbackOperation, error) {
	return m.writeRollbackHealth(ctx, c.AccountID, c.Operation.AppID, c.Operation.ID, rollbackHealthWrite{claim: &c, traffic: &o})
}
