package apidserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

const routeVerdictSnapshotPageSize = 20

type routeVerdictSnapshotStore interface {
	GetRouteReleaseVerdictSnapshot(context.Context, string, string, string) (api.RouteReleaseVerdictSnapshot, error)
	SaveRouteReleaseVerdictSnapshot(context.Context, string, string, api.RouteReleaseVerdictEvidence, bool, state.RouteReleaseMeasurements) (api.RouteReleaseVerdictSnapshot, error)
	ListRouteReleaseVerdictSnapshots(context.Context, string, string, string, string, int32) ([]api.RouteReleaseVerdictSnapshot, error)
}

func routeVerdictEvidence(report api.RouteReleaseTraffic) (api.RouteReleaseVerdictEvidence, string, error) {
	if report.Comparison == nil || report.Comparison.Verdict == nil {
		return api.RouteReleaseVerdictEvidence{}, "", errors.New("comparison verdict missing")
	}
	comparison := *report.Comparison
	comparison.EvidenceSHA256 = ""
	evidence := api.RouteReleaseVerdictEvidence{
		Version: 1, AppID: report.AppID, Scope: report.Scope, EnvironmentID: report.EnvironmentID,
		Method: report.Method, Path: report.Path, From: report.From, Until: report.Until, Comparison: comparison,
	}
	data, err := json.Marshal(evidence)
	if err != nil {
		return evidence, "", err
	}
	digest := sha256.Sum256(data)
	return evidence, hex.EncodeToString(digest[:]), nil
}

func validRouteVerdictDigest(value string) bool {
	if len(value) != sha256.Size*2 {
		return false
	}
	decoded, err := hex.DecodeString(value)
	return err == nil && hex.EncodeToString(decoded) == value
}

func routeVerdictSaveWindow(query url.Values, now time.Time) (requestAnalyticsWindow, *api.Problem) {
	from, fromErr := time.Parse(time.RFC3339Nano, query.Get("since"))
	until, untilErr := time.Parse(time.RFC3339Nano, query.Get("until"))
	if fromErr != nil || untilErr != nil || !from.Before(until) {
		return requestAnalyticsWindow{}, api.ErrValidation("saving route evidence requires its exact RFC3339 start and end")
	}
	if until.After(now.Add(-api.RouteReleaseEvidenceSettleLag)) {
		return requestAnalyticsWindow{}, staleRouteVerdict()
	}
	return requestAnalyticsWindow{From: from.UTC(), Until: until.UTC(), AsOf: now}, nil
}

func staleRouteVerdict() *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeConflict, "Comparison evidence changed", "Refresh the release comparison before saving")
}

func (s *server) saveAppRouteReleaseVerdict(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limits := api.MustLimitsFor(acct.Plan)
	if !limits.DebugTelemetryEnabled {
		api.WriteProblem(w, api.ErrPlanFeatureGated("analytics", acct.Plan))
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	selection, baseline, candidate, problem := routeReleaseQuery(r.URL.RawQuery)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	var request api.SaveRouteReleaseVerdictRequest
	if baseline == "" || decodeJSONSized(r, &request, 1024) != nil || !validRouteVerdictDigest(request.EvidenceSHA256) {
		api.WriteProblem(w, api.ErrValidation("saving requires a release pair and its evidence_sha256"))
		return
	}
	app, env, scope, _, problem := s.telemetryEnvironmentFor(w, r, acct, app, selection.selector, true)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	window, problem := routeVerdictSaveWindow(r.URL.Query(), time.Now().UTC())
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	retention := time.Duration(limits.DebugTelemetryRetentionDays) * 24 * time.Hour
	snapshot, problem := s.saveRouteVerdictSnapshot(r.Context(), acct, app, env, scope, selection, window, retention, baseline, candidate, request)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, snapshot)
}

func (s *server) saveRouteVerdictSnapshot(ctx context.Context, acct state.Account, app state.App, env state.ProjectEnvironment, scope string, selection routeTrafficSelection, window requestAnalyticsWindow, retention time.Duration, baseline, candidate string, request api.SaveRouteReleaseVerdictRequest) (api.RouteReleaseVerdictSnapshot, *api.Problem) {
	var empty api.RouteReleaseVerdictSnapshot
	store, ok := s.store.(routeVerdictSnapshotStore)
	if !ok {
		return empty, api.ErrCapacity("saved route verdicts unavailable")
	}
	digest := request.EvidenceSHA256
	existing, lookupErr := store.GetRouteReleaseVerdictSnapshot(ctx, acct.ID, app.ID, digest)
	if lookupErr == nil {
		evidence := existing.Evidence
		if evidence.EnvironmentID != env.ID || evidence.Scope != scope || evidence.Method != selection.method ||
			evidence.Path != selection.path || evidence.Comparison.BaselineDeployment != baseline ||
			evidence.Comparison.CandidateDeployment != candidate || !evidence.From.Equal(window.From) ||
			!evidence.Until.Equal(window.Until) {
			return empty, staleRouteVerdict()
		}
		if !request.RequireCurrent {
			return existing, s.scopedTelemetryIdentity(ctx, acct, app, env)
		}
	} else if !errors.Is(lookupErr, state.ErrNotFound) {
		return empty, api.ErrCapacity("could not read saved route verdict")
	}
	from, until := wholeRouteMinutes(window.From, window.Until)
	if !window.From.Equal(from) || !window.Until.Equal(until) {
		return empty, staleRouteVerdict()
	}
	if retention > 0 && window.From.Before(window.AsOf.Add(-retention)) {
		return empty, staleRouteVerdict()
	}
	var measurements state.RouteReleaseMeasurements
	current, problem := s.readAppRouteReleases(ctx, acct.ID, app.ID, env.ID, scope, selection, window, baseline, candidate, &measurements)
	if problem != nil {
		return empty, problem
	}
	evidence, actual, err := routeVerdictEvidence(current)
	if err != nil || actual != digest {
		return empty, staleRouteVerdict()
	}
	if problem := s.scopedTelemetryIdentity(ctx, acct, app, env); problem != nil {
		return empty, problem
	}
	saved, err := store.SaveRouteReleaseVerdictSnapshot(ctx, acct.ID, digest, evidence, request.RequireCurrent, measurements)
	if staleRouteSnapshotSave(err) {
		return empty, staleRouteVerdict()
	}
	if err != nil {
		return empty, api.ErrCapacity("could not save route verdict")
	}
	return saved, nil
}

func (s *server) listAppRouteReleaseVerdicts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	id := r.PathValue("id")
	parsed, err := uuid.Parse(id)
	if err != nil || parsed == uuid.Nil || parsed.String() != id {
		api.WriteProblem(w, api.ErrValidation("deployment must be a canonical UUID"))
		return
	}
	before := r.URL.Query().Get("before")
	if before != "" && !validRouteVerdictDigest(before) {
		api.WriteProblem(w, api.ErrValidation("before must be the previous page cursor"))
		return
	}
	deployment, err := s.store.DeploymentByID(r.Context(), id)
	if errors.Is(err, state.ErrNotFound) || (err == nil && deployment.AppID != app.ID) {
		s.notFound(w, "release not found")
		return
	}
	store, ok := s.store.(routeVerdictSnapshotStore)
	if err != nil || !ok {
		api.WriteProblem(w, api.ErrCapacity("saved route verdicts unavailable"))
		return
	}
	rows, err := store.ListRouteReleaseVerdictSnapshots(r.Context(), acct.ID, app.ID, id, before, routeVerdictSnapshotPageSize+1)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not read saved route verdicts"))
		return
	}
	page := api.RouteReleaseVerdictSnapshotPage{Items: rows}
	if len(rows) > routeVerdictSnapshotPageSize {
		page.Items = rows[:routeVerdictSnapshotPageSize]
		page.NextBefore = page.Items[len(page.Items)-1].EvidenceSHA256
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, page)
}
