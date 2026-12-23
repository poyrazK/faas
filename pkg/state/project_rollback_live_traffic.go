package state

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routehealth"
	"github.com/onebox-faas/faas/pkg/routemonitor"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// ProjectRollbackLiveTrafficPolicy pins the error budgets used by a rollback.
type ProjectRollbackLiveTrafficPolicy struct {
	Revision int64                   `json:"revision"`
	Routes   []api.RouteMonitorRoute `json:"routes"`
}

// RollbackTrafficPolicy excludes latency-only budgets and pooled pre-cutover samples.
func RollbackTrafficPolicy(monitor api.RouteMonitorConfig) ProjectRollbackLiveTrafficPolicy {
	policy := ProjectRollbackLiveTrafficPolicy{Revision: monitor.Revision}
	if monitor.Enabled {
		for _, route := range routemonitor.CloneRoutes(monitor.Routes) {
			if route.Max5xxRateBPS != nil {
				route.MaxP95MS = 0
				policy.Routes = append(policy.Routes, route)
			}
		}
	}
	return policy
}

type ProjectRollbackLiveTrafficStore interface {
	GetRouteMonitor(context.Context, string, string) (api.RouteMonitorConfig, error)
	ProjectRollbackLiveTrafficReport(context.Context, string, api.ProjectRollbackStep, ProjectRollbackLiveTrafficPolicy) (api.RouteMonitorReport, error)
}

func (s *PgStore) ProjectRollbackLiveTrafficReport(ctx context.Context, operation string, step api.ProjectRollbackStep, policy ProjectRollbackLiveTrafficPolicy) (api.RouteMonitorReport, error) {
	var report api.RouteMonitorReport
	if step.LiveTraffic == nil || step.LiveTraffic.RouteGeneration == nil || len(policy.Routes) == 0 {
		return report, ErrInvalidArgument
	}
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return report, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var account string
	var anchor time.Time
	err = tx.QueryRow(ctx, `
		SELECT a.account_id::text, r.gateways_applied_at FROM project_rollback_http_recovery r
		JOIN apps a ON a.id = r.app_id
		WHERE r.operation_id = $1 AND r.rollback_id = $2 AND r.app_id = $3 AND r.target_id = $4
		  AND r.generation = $5 AND r.gateways_applied_at IS NOT NULL AND `+projectRollbackRouteCurrent,
		operation, step.AttemptID, step.AppID, step.TargetID, *step.LiveTraffic.RouteGeneration).Scan(&account, &anchor)
	if err != nil {
		return report, mapErr(err)
	}
	if step.LiveTraffic.ObserveAfter != nil && step.LiveTraffic.ObserveAfter.After(anchor) {
		anchor = *step.LiveTraffic.ObserveAfter
	}
	report, err = rollbackTrafficReportTx(ctx, tx, account, step.AppID, step.TargetID, anchor, policy)
	if err != nil {
		return report, err
	}
	return report, tx.Commit(ctx)
}

func rollbackTrafficReportTx(ctx context.Context, tx pgx.Tx, account, app, target string, anchor time.Time, policy ProjectRollbackLiveTrafficPolicy) (api.RouteMonitorReport, error) {
	report, _, err := rollbackTrafficReportsTx(ctx, tx, account, app, target, "", anchor, policy)
	return report, err
}

func rollbackTrafficReportsTx(ctx context.Context, tx pgx.Tx, account, app, target, predecessor string, anchor time.Time, policy ProjectRollbackLiveTrafficPolicy) (api.RouteMonitorReport, []api.RouteHealthFinding, error) {
	var report api.RouteMonitorReport
	var comparisons []api.RouteHealthFinding
	owner, err := pgRouteMonitorOwner(ctx, tx, account, app, false)
	if err != nil {
		return report, nil, err
	}
	now, err := sqlc.New().RouteHealthClock(ctx, tx)
	if err != nil {
		return report, nil, err
	}
	report = routemonitor.NewReport(api.RouteMonitorConfig{
		AppID: app, Enabled: true, Revision: policy.Revision, Routes: policy.Routes,
	}, now.Time)
	report.DeploymentID, report.ObservationAnchor = target, &anchor
	unavailable := ""
	switch {
	case !owner.Account.Plan.DebugTelemetryEnabled():
		unavailable = "telemetry_not_entitled"
	case !owner.Account.MayDeploy():
		unavailable = "account_ineligible"
	case !routehealth.Windows(now.Time)[0].Start.Before(anchor):
		lost, err := pgRouteTelemetryLost(ctx, tx, now.Time)
		if err != nil {
			return report, nil, err
		}
		if lost {
			unavailable = routeMonitorTelemetryUnavailable
		} else {
			comparisons, err = pgReadRouteMonitorTraffic(ctx, tx, account, &report, predecessor)
			if err != nil {
				return report, nil, err
			}
		}
	}
	routemonitor.Evaluate(&report, unavailable)
	return report, comparisons, nil
}
