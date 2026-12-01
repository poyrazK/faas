package state

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/routemonitor"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// This runs under the shadow's monitor-row lock. It can record a cutover
// while the first full window is settling and before shadow scope changes.
func archiveRouteRegressionRollback(ctx context.Context, db sqlc.DBTX, account string, report api.RouteMonitorReport, settledUntil time.Time) error {
	q := sqlc.New()
	appID, accountID := mustPgUUID(report.AppID), mustPgUUID(account)
	cutover, err := q.ReadRouteRegressionRollbackCutover(ctx, db, sqlc.ReadRouteRegressionRollbackCutoverParams{
		TargetID: mustPgUUID(report.DeploymentID), AppID: appID, AccountID: accountID,
		CheckedAt: NewPgtypeTime(report.CheckedAt),
	})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	rows, err := q.ListRouteRegressionRollbackEvidence(ctx, db, sqlc.ListRouteRegressionRollbackEvidenceParams{
		AppID: appID, AccountID: accountID, FromDeploymentID: cutover.FromDeploymentID,
		TargetDeploymentID: report.DeploymentID, CutoverAt: cutover.CutoverAt,
	})
	if err != nil || len(rows) == 0 {
		return err
	}

	routes := make(map[[2]string]int64, len(report.Routes))
	for _, finding := range report.Routes {
		route := finding.Route
		routes[[2]string{route.Method, route.Path}] = route.MaxP95MS
	}
	writes := make(map[pgtype.UUID]*api.RouteRegressionEvidence, len(rows))
	measurable := make([]*api.RouteRegressionEvidence, 0, len(rows))
	selectors := make([]routeRegressionSelector, 0, len(rows))
	selected := make(map[[2]string]bool, len(rows))
	var from, until time.Time
	for _, row := range rows {
		var evidence api.RouteRegressionEvidence
		if err := json.Unmarshal(row.Body, &evidence); err != nil {
			return err
		}
		rollback := evidence.Rollback
		if rollback == nil {
			until := routemonitor.FirstSettledRegressionWindow(cutover.CutoverAt.Time)
			rollback = &api.RouteRegressionRollback{
				OperationID: cutover.OperationID, DeploymentID: report.DeploymentID, CutoverAt: cutover.CutoverAt.Time,
				From: until.Add(-routemonitor.RegressionWindow), Until: until, Status: "waiting",
			}
			evidence.Rollback = rollback
			writes[row.ID] = &evidence
		}
		route := evidence.First.Incident
		nextUntil, ready, _ := routemonitor.RegressionRollbackWindow(rollback, settledUntil)
		switch {
		case rollback.DeploymentID != report.DeploymentID ||
			cutover.OperationID != "" && !rollback.CutoverAt.Equal(cutover.CutoverAt.Time):
			stopRollbackCheck(&evidence, report.CheckedAt, nil, "serving_release_changed")
		case routes[[2]string{route.Method, route.Path}] != route.BudgetMS:
			stopRollbackCheck(&evidence, report.CheckedAt, nil, "route_budget_changed")
		case !ready:
			continue
		case cutover.OperationID == "":
			stopRollbackCheck(&evidence, report.CheckedAt, nil, "cutover_unavailable")
		default:
			// Matching the recorded cutover gives all these receipts the same
			// fixed start and longest settled prefix, including delayed checks.
			from, until = rollback.From, nextUntil
			key := [2]string{route.Method, route.Path}
			if !selected[key] {
				selected[key] = true
				selectors = append(selectors, routeRegressionSelector{
					Method: route.Method, Path: route.Path, BudgetMS: route.BudgetMS,
					AmbiguousUpper: api.RequestTelemetryLatencyBucketUpperBound(int(route.BudgetMS)),
				})
			}
			measurable = append(measurable, &evidence)
		}
		writes[row.ID] = &evidence
	}
	if err := measureRouteRegressionRollback(ctx, db, account, report, from, until, selectors, measurable); err != nil {
		return err
	}
	for id, evidence := range writes {
		body, err := json.Marshal(evidence)
		if err != nil {
			return err
		}
		if err := q.WriteRouteRegressionEvidence(ctx, db, sqlc.WriteRouteRegressionEvidenceParams{
			ID: id, AccountID: accountID, AppID: appID, SavedAt: NewPgtypeTime(report.CheckedAt), Body: body,
		}); err != nil {
			return err
		}
	}
	return nil
}

func measureRouteRegressionRollback(ctx context.Context, db sqlc.DBTX, account string, report api.RouteMonitorReport, from, until time.Time, selectors []routeRegressionSelector, evidence []*api.RouteRegressionEvidence) error {
	if len(evidence) == 0 {
		return nil
	}
	status, observations, err := routeMonitorRegressionObservations(ctx, db, account, report, selectors, from, from, until)
	if err != nil {
		return err
	}
	byRoute := make(map[[2]string]api.RouteMonitorRegressionWindow, len(observations))
	for _, observation := range observations {
		byRoute[[2]string{observation.Route.Method, observation.Route.Path}] = observation.Current
	}
	windows := make([]routeRegressionEvidenceWindow, 0, len(evidence))
	captures := make([]routeRegressionEvidenceCapture, 0, len(evidence))
	customerChecks := make([]rollbackCustomerCheck, 0, len(evidence))
	for _, saved := range evidence {
		before := saved.First.Incident
		window, ok := byRoute[[2]string{before.Method, before.Path}]
		if !ok {
			reason := status
			if reason == "available" {
				reason = "incomplete_telemetry"
			}
			stopRollbackCheck(saved, report.CheckedAt, &until, reason)
			continue
		}
		rollback := saved.Rollback
		_, _, final := routemonitor.RegressionRollbackWindow(rollback, until)
		if rollback.Status == "waiting" {
			routemonitor.ApplyRegressionRollbackWindow(rollback, before.Baseline, window, report.CheckedAt, final)
			windows = append(windows, routeRegressionEvidenceWindow{
				Key: int32(len(windows)), DeploymentID: report.DeploymentID, From: window.From, Until: window.Until,
				Route: before.Method + " " + before.Path, Method: before.Method, Budget: before.BudgetMS,
			})
			captures = append(captures, routeRegressionEvidenceCapture{window: window, paths: &rollback.Comparison.Paths})
		}
		customerChecks = append(customerChecks, rollbackCustomerCheck{saved, window, final})
	}
	accountID, appID := mustPgUUID(account), mustPgUUID(report.AppID)
	if err := captureRouteRegressionPaths(ctx, db, accountID, appID, windows, captures); err != nil {
		return err
	}
	if err := captureRollbackRegressionCustomers(ctx, db, accountID, appID, report.CustomerGroupBy, customerChecks); err != nil {
		return err
	}
	for _, check := range customerChecks {
		rollback := check.evidence.Rollback
		rollback.FollowUpPending = !check.final && (rollback.Status == "waiting" || routemonitor.RegressionCustomersPending(check.evidence.CustomerImpact))
		recordRollbackCheck(check.evidence, report.CheckedAt, &check.window.Until, &check.window.Requests, rollback.Reason)
	}
	return nil
}

func stopRollbackCheck(evidence *api.RouteRegressionEvidence, at time.Time, until *time.Time, reason string) {
	routemonitor.StopRegressionRollback(evidence.Rollback, at, reason)
	if routemonitor.RegressionCustomersPending(evidence.CustomerImpact) {
		routemonitor.VerifyRegressionCustomers(evidence.CustomerImpact, nil, nil, nil, "window_unavailable")
	}
	recordRollbackCheck(evidence, at, until, nil, reason)
}

func recordRollbackCheck(evidence *api.RouteRegressionEvidence, at time.Time, until *time.Time, requests *int64, reason string) {
	check := api.RouteRegressionRollbackCheck{
		Until: until, CheckedAt: at, Status: evidence.Rollback.Status, Reason: reason, Requests: requests,
	}
	if evidence.CustomerImpact != nil {
		check.CustomerRecovery = evidence.CustomerImpact.Recovery
	}
	evidence.Rollback.Checks = append(evidence.Rollback.Checks, check)
}
