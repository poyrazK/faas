package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

func (s *server) getCustomerIncident(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	key, regression := api.RegressionIncidentKey(id)
	if !regression {
		s.incidents.Get(w, r, acct)
		return
	}
	ctx := r.Context()
	row, problem := s.loadRegressionIncident(ctx, key)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	app, err := s.store.AppByID(ctx, uuidFromPg(row.AppID))
	if err != nil || app.Status == state.AppDeleted {
		api.WriteProblem(w, api.ErrIncidentNotFound())
		return
	}
	limits, problem := s.regressionIncidentLimits(r, acct, app)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	evidence, problem := regressionIncidentEvidence(row)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	detail := api.IncidentDetail{Incident: api.Incident{
		ID: id, Source: api.IncidentSourceRegression, Status: api.IncidentStatusOpen,
		App: app.Slug, DeploymentID: evidence.DeploymentID, OpenedAt: row.DetectedAt.Time,
		Title: "Production HTTP 5xx regression", Metric: "error_rate_pct",
	}, Regression: evidence, Notes: []api.IncidentNote{}, UnavailableSources: []string{}}
	if row.ResolvedAt.Valid {
		detail.Incident.Status, detail.Incident.ResolvedAt = api.IncidentStatusResolved, &row.ResolvedAt.Time
	}
	if sample := evidence.Sample; sample != nil {
		now := time.Now().UTC()
		retention := time.Duration(limits.DebugTelemetryRetentionDays) * 24 * time.Hour
		request, err := s.store.GetRequestTelemetryByAppAndIdentifier(ctx, sqlc.GetRequestTelemetryByAppAndIdentifierParams{
			AppID: row.AppID, Identifier: sample.TelemetryID,
			ReceivedFrom: state.NewPgtypeTime(now.Add(-retention)), ReceivedUntil: state.NewPgtypeTime(now.Add(debugRequestJournalSkew)),
		})
		sample.Retained = err == nil && sample.Matches(evidence.DeploymentID, evidence.Route, debugTelemetryGetRowToItem(request))
	}
	if evidence.Sample == nil || !evidence.Sample.Retained {
		detail.UnavailableSources = append(detail.UnavailableSources, "request")
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, detail)
}

func (s *server) loadRegressionIncident(ctx context.Context, key string) (sqlc.DebugRegressionIncident, *api.Problem) {
	reader, ok := s.store.(state.DebugRegressionIncidentReader)
	if !ok {
		return sqlc.DebugRegressionIncident{}, api.ErrIncidentNotFound()
	}
	row, err := reader.ReadDebugRegressionIncident(ctx, stringToPgUUID(key))
	if errors.Is(err, state.ErrNotFound) {
		return row, api.ErrIncidentNotFound()
	}
	if err != nil {
		return row, api.ErrCapacity("could not read the regression incident")
	}
	return row, nil
}

func (s *server) regressionIncidentLimits(r *http.Request, acct state.Account, app state.App) (api.Limits, *api.Problem) {
	owner, problem := appaccess.AuthorizeRoute(r, s.store, loadOrgAuditFrom(s.audit), actorAccount(r, acct), app,
		"GET /v1/apps/{slug}/debug/requests/{req_id}/evidence")
	if problem != nil {
		return api.Limits{}, api.ErrIncidentNotFound()
	}
	limits := api.MustLimitsFor(owner.Plan)
	if !limits.DebugTelemetryEnabled {
		return limits, api.ErrPlanFeatureGated("debugger", owner.Plan)
	}
	return limits, nil
}

func regressionIncidentEvidence(row sqlc.DebugRegressionIncident) (*api.RegressionIncident, *api.Problem) {
	var evidence api.RegressionIncident
	if err := json.Unmarshal(row.Evidence, &evidence); err != nil {
		return nil, api.ErrCapacity("could not decode the regression incident")
	}
	evidence.AppID, evidence.DeploymentID, evidence.Route = uuidFromPg(row.AppID), uuidFromPg(row.DeploymentID), row.Route
	return &evidence, nil
}
