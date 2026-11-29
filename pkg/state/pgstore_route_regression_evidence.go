package state

import (
	"context"
	"encoding/json"
	"math"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const routeRegressionEvidenceMaxUpdates = 12

func (s *PgStore) GetRouteRegressionEvidence(ctx context.Context, account, app, id string) (api.RouteRegressionEvidence, error) {
	return routeAnalyticsRead(ctx, s, func(db sqlc.DBTX) (api.RouteRegressionEvidence, error) {
		var out api.RouteRegressionEvidence
		body, err := sqlc.New().ReadRouteRegressionEvidence(ctx, db, sqlc.ReadRouteRegressionEvidenceParams{
			ID: mustPgUUID(id), AppID: mustPgUUID(app), AccountID: mustPgUUID(account),
		})
		if err != nil {
			return out, mapErr(err)
		}
		err = json.Unmarshal(body, &out)
		return out, err
	})
}

type routeRegressionEvidenceWindow struct {
	Key          int32     `json:"key"`
	DeploymentID string    `json:"deployment_id"`
	From         time.Time `json:"from"`
	Until        time.Time `json:"until"`
	Route        string    `json:"route"`
	Method       string    `json:"method"`
	Budget       int64     `json:"budget_ms"`
}

type routeRegressionEvidenceCapture struct {
	window api.RouteMonitorRegressionWindow
	paths  *[]api.RouteRegressionPathSample
}

func archiveRouteRegressions(ctx context.Context, db sqlc.DBTX, account, app, groupBy string, prior, next api.RouteMonitorRegressionShadow) error {
	superseded := prior.Revision != next.Revision || prior.DeploymentID != next.DeploymentID
	candidates := make(map[string]api.RouteMonitorRegressionIncident)
	for _, incident := range next.Incidents {
		if incident.Current.Until.Equal(next.WindowUntil) {
			candidates[incident.ID] = incident
		}
	}
	if superseded {
		for _, incident := range prior.Incidents {
			if incident.Status == "open" {
				candidates[incident.ID] = incident
			}
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	ids := make([]pgtype.UUID, 0, len(candidates))
	for id := range candidates {
		ids = append(ids, mustPgUUID(id))
	}
	q := sqlc.New()
	appID, accountID := mustPgUUID(app), mustPgUUID(account)
	rows, err := q.ReadRouteRegressionEvidenceBatch(ctx, db, sqlc.ReadRouteRegressionEvidenceBatchParams{
		Ids: ids, AppID: appID, AccountID: accountID,
	})
	if err != nil {
		return err
	}
	saved := make(map[string]*api.RouteRegressionEvidence, len(rows))
	for _, row := range rows {
		var evidence api.RouteRegressionEvidence
		if err := json.Unmarshal(row.Body, &evidence); err != nil {
			return err
		}
		saved[row.ID.String()] = &evidence
	}

	var windows []routeRegressionEvidenceWindow
	var captures []routeRegressionEvidenceCapture
	var opening []*api.RouteRegressionEvidence
	addWindow := func(incident api.RouteMonitorRegressionIncident, deployment string, window api.RouteMonitorRegressionWindow, paths *[]api.RouteRegressionPathSample) {
		windows = append(windows, routeRegressionEvidenceWindow{
			Key: int32(len(windows)), DeploymentID: deployment, From: window.From, Until: window.Until,
			Route: incident.Method + " " + incident.Path, Method: incident.Method, Budget: incident.BudgetMS,
		})
		captures = append(captures, routeRegressionEvidenceCapture{window: window, paths: paths})
	}
	writes := make(map[string]*api.RouteRegressionEvidence, len(candidates))
	if superseded {
		for _, incident := range prior.Incidents {
			evidence := saved[incident.ID]
			if incident.Status == "open" && evidence != nil && evidence.SupersededAt == nil {
				evidence.SupersededAt = &next.EvaluatedAt
				if next.DeploymentID != prior.DeploymentID {
					evidence.SupersededByDeployment = next.DeploymentID
				}
				writes[incident.ID] = evidence
			}
		}
	}
	for _, incident := range next.Incidents {
		if !incident.Current.Until.Equal(next.WindowUntil) {
			continue
		}
		snapshot := api.RouteRegressionSnapshot{SavedAt: next.EvaluatedAt, Incident: incident}
		evidence := saved[incident.ID]
		if evidence == nil {
			evidence = &api.RouteRegressionEvidence{
				DeploymentID: next.DeploymentID, First: snapshot, Updates: []api.RouteRegressionSnapshot{},
			}
			baseline := incident.BaselineDeploymentID
			if baseline == "" {
				baseline = next.DeploymentID
			}
			opening = append(opening, evidence)
			addWindow(incident, baseline, incident.Baseline, &evidence.First.BaselinePaths)
			addWindow(incident, next.DeploymentID, incident.Current, &evidence.First.CurrentPaths)
		} else {
			if !materialRouteRegressionUpdate(evidence, incident) {
				continue
			}
			evidence.Updates = append(evidence.Updates, snapshot)
			if n := len(evidence.Updates); n > routeRegressionEvidenceMaxUpdates {
				evidence.Updates = evidence.Updates[n-routeRegressionEvidenceMaxUpdates:]
			}
			addWindow(incident, next.DeploymentID, incident.Current, &evidence.Updates[len(evidence.Updates)-1].CurrentPaths)
		}
		writes[incident.ID] = evidence
	}

	if err := captureRouteRegressionPaths(ctx, db, accountID, appID, windows, captures); err != nil {
		return err
	}
	if err := captureOpeningRegressionCustomers(ctx, db, accountID, appID, groupBy, opening); err != nil {
		return err
	}
	for id, evidence := range writes {
		body, err := json.Marshal(evidence)
		if err != nil {
			return err
		}
		if err := q.WriteRouteRegressionEvidence(ctx, db, sqlc.WriteRouteRegressionEvidenceParams{
			ID: mustPgUUID(id), AppID: appID, AccountID: accountID, SavedAt: NewPgtypeTime(next.EvaluatedAt), Body: body,
		}); err != nil {
			return err
		}
	}
	if len(writes) == 0 {
		return nil
	}
	return q.PruneRouteRegressionEvidence(ctx, db, appID)
}

func captureRouteRegressionPaths(ctx context.Context, db sqlc.DBTX, accountID, appID pgtype.UUID, windows []routeRegressionEvidenceWindow, captures []routeRegressionEvidenceCapture) error {
	if len(windows) == 0 {
		return nil
	}
	body, err := json.Marshal(windows)
	if err != nil {
		return err
	}
	rows, err := sqlc.New().RouteRegressionEvidencePaths(ctx, db, sqlc.RouteRegressionEvidencePathsParams{
		Windows: body, AppID: appID, AccountID: accountID,
	})
	if err != nil {
		return err
	}
	paths := make([][]api.RouteRegressionPathSample, len(captures))
	for _, row := range rows {
		paths[row.WindowKey] = append(paths[row.WindowKey], api.RouteRegressionPathSample{
			Path: row.ExecutionPath, Requests: row.Requests, OverBudget: row.OverBudget,
		})
	}
	for i, capture := range captures {
		if routeRegressionPathsReconcile(capture.window, paths[i]) {
			*capture.paths = paths[i]
		}
	}
	return nil
}

func materialRouteRegressionUpdate(evidence *api.RouteRegressionEvidence, incident api.RouteMonitorRegressionIncident) bool {
	latest := evidence.First.Incident
	if n := len(evidence.Updates); n > 0 {
		latest = evidence.Updates[n-1].Incident
	}
	return evidence.SupersededAt == nil && incident.Current.Until.After(latest.Current.Until) &&
		(incident.Status != latest.Status || math.Abs(incident.ExcessMin-latest.ExcessMin) >= 10 ||
			math.Abs(incident.ExcessMax-latest.ExcessMax) >= 10)
}

func routeRegressionPathsReconcile(window api.RouteMonitorRegressionWindow, paths []api.RouteRegressionPathSample) bool {
	var requests, breaches int64
	for _, path := range paths {
		requests += path.Requests
		breaches += path.OverBudget
	}
	return len(paths) > 0 && requests == window.Requests && breaches == window.BreachMax
}
