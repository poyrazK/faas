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

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

const routeReviewSnapshotPageSize = 10

type routeReviewSnapshotStore interface {
	GetRouteReleaseReviewSnapshot(context.Context, string, string, string) (api.RouteReleaseReviewSnapshot, error)
	SaveRouteReleaseReviewSnapshot(context.Context, string, string, api.RouteReleaseReviewEvidence, bool, state.RouteReleaseMeasurements) (api.RouteReleaseReviewSnapshot, error)
	ListRouteReleaseReviewSnapshots(context.Context, string, string, string, string, string, string, int32) ([]api.RouteReleaseReviewSnapshot, error)
}

func routeReviewEvidenceDigest(evidence api.RouteReleaseReviewEvidence) (string, error) {
	data, err := json.Marshal(evidence)
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(data)
	return hex.EncodeToString(digest[:]), nil
}

func staleRouteReview() *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeConflict, "Route review evidence changed", "Refresh the release route review before saving")
}

func (s *server) saveAppRouteReleaseReview(w http.ResponseWriter, r *http.Request, acct state.Account) {
	limits := api.MustLimitsFor(acct.Plan)
	if !limits.DebugTelemetryEnabled {
		api.WriteProblem(w, api.ErrPlanFeatureGated("analytics", acct.Plan))
		return
	}
	selector, baseline, problem := routeReleaseReviewQuery(r.URL.RawQuery, r.PathValue("id"))
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	var request api.SaveRouteReleaseReviewRequest
	if baseline == "" || decodeJSONSized(r, &request, 1024) != nil || !validRouteVerdictDigest(request.EvidenceSHA256) {
		api.WriteProblem(w, api.ErrValidation("saving a review requires its baseline release and evidence_sha256"))
		return
	}
	window, problem := routeVerdictSaveWindow(r.URL.Query(), time.Now().UTC())
	if problem != nil {
		if problem.Status == http.StatusConflict {
			problem = staleRouteReview()
		}
		api.WriteProblem(w, problem)
		return
	}
	target, ok := s.loadRouteReleaseReviewTarget(w, r, acct, selector, false)
	if !ok {
		return
	}
	retention := time.Duration(limits.DebugTelemetryRetentionDays) * 24 * time.Hour
	snapshot, problem := s.saveRouteReviewSnapshot(r.Context(), acct, target, window, retention, baseline, request)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, snapshot)
}

func (s *server) saveRouteReviewSnapshot(ctx context.Context, acct state.Account, target routeReleaseReviewTarget, window requestAnalyticsWindow, retention time.Duration, baseline string, request api.SaveRouteReleaseReviewRequest) (api.RouteReleaseReviewSnapshot, *api.Problem) {
	var empty api.RouteReleaseReviewSnapshot
	from, until := wholeRouteMinutes(window.From, window.Until)
	if !window.From.Equal(from) || !window.Until.Equal(until) {
		return empty, api.ErrValidation("saving a route review requires the whole UTC minute bounds returned by the review")
	}
	store, ok := optional.As[routeReviewSnapshotStore](s.store)
	if !ok {
		return empty, api.ErrCapacity("saved route reviews unavailable")
	}
	digest := request.EvidenceSHA256
	existing, lookupErr := store.GetRouteReleaseReviewSnapshot(ctx, acct.ID, target.app.ID, digest)
	if lookupErr == nil {
		evidence := existing.Evidence
		if evidence.Scope != target.scope || evidence.EnvironmentID != target.env.ID ||
			evidence.BaselineDeployment != baseline || evidence.CandidateDeployment != target.candidate.ID ||
			!evidence.From.Equal(window.From) || !evidence.Until.Equal(window.Until) {
			return empty, staleRouteReview()
		}
		if !request.RequireCurrent {
			return existing, s.scopedTelemetryIdentity(ctx, acct, target.app, target.env)
		}
	} else if !errors.Is(lookupErr, state.ErrNotFound) {
		return empty, api.ErrCapacity("could not read saved route review")
	}
	if retention > 0 && window.From.Before(window.AsOf.Add(-retention)) {
		return empty, staleRouteReview()
	}
	var measurements state.RouteReleaseMeasurements
	current, problem := s.readAppRouteReleaseReview(ctx, acct, target, baseline, window, &measurements)
	if problem != nil {
		if problem.Status == http.StatusNotFound {
			return empty, staleRouteReview()
		}
		return empty, problem
	}
	evidence := current.Evidence()
	actual, err := routeReviewEvidenceDigest(evidence)
	if err != nil || len(evidence.Routes) == 0 || actual != digest {
		return empty, staleRouteReview()
	}
	if problem := s.scopedTelemetryIdentity(ctx, acct, target.app, target.env); problem != nil {
		return empty, problem
	}
	saved, err := store.SaveRouteReleaseReviewSnapshot(ctx, acct.ID, digest, evidence, request.RequireCurrent, measurements)
	if staleRouteSnapshotSave(err) {
		return empty, staleRouteReview()
	}
	if err != nil {
		return empty, api.ErrCapacity("could not save route review")
	}
	return saved, nil
}

func staleRouteSnapshotSave(err error) bool {
	return errors.Is(err, state.ErrNotFound) || errors.Is(err, state.ErrRouteHealthRevision) ||
		errors.Is(err, state.ErrRouteReleaseCoverageChanged) || errors.Is(err, state.ErrRouteReleaseMeasurementsChanged)
}

func (s *server) listAppRouteReleaseReviews(w http.ResponseWriter, r *http.Request, acct state.Account) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil || !canonicalReviewDeploymentID(r.PathValue("id")) {
		api.WriteProblem(w, api.ErrValidation("select a canonical candidate deployment UUID and valid query"))
		return
	}
	before := query.Get("before")
	if query.Has("before") && (len(query["before"]) != 1 || !validRouteVerdictDigest(before)) {
		api.WriteProblem(w, api.ErrValidation("before must be the previous page cursor"))
		return
	}
	digest := query.Get("evidence_sha256")
	if query.Has("evidence_sha256") && (len(query["evidence_sha256"]) != 1 || !validRouteVerdictDigest(digest) || query.Has("before")) {
		api.WriteProblem(w, api.ErrValidation("evidence_sha256 must be a lowercase SHA256 digest and cannot be combined with before"))
		return
	}
	query.Del("before")
	query.Del("evidence_sha256")
	environmentID := query.Get("environment_id")
	archived := query.Has("environment_id")
	var target routeReleaseReviewTarget
	if archived {
		if len(query) != 1 || len(query["environment_id"]) != 1 || !canonicalReviewDeploymentID(environmentID) || digest == "" {
			api.WriteProblem(w, api.ErrValidation("environment_id must be a canonical UUID used with evidence_sha256 and no other scope selector"))
			return
		}
		app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
		if !ok {
			return
		}
		candidate, ok := s.loadRouteReleaseReviewCandidate(w, r, app.ID, true)
		if !ok {
			return
		}
		target = routeReleaseReviewTarget{app: app, candidate: candidate}
	} else {
		var ok bool
		target, ok = s.loadRouteReleaseReviewTarget(w, r, acct, query, true)
		if !ok {
			return
		}
		environmentID = target.env.ID
	}
	store, ok := optional.As[routeReviewSnapshotStore](s.store)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("saved route reviews unavailable"))
		return
	}
	page := api.RouteReleaseReviewSnapshotPage{Items: []api.RouteReleaseReviewSnapshot{}}
	if digest != "" {
		snapshot, err := store.GetRouteReleaseReviewSnapshot(r.Context(), acct.ID, target.app.ID, digest)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, api.ErrCapacity("could not read saved route review"))
			return
		}
		if evidence := snapshot.Evidence; err == nil && evidence.AppID == target.app.ID &&
			evidence.CandidateDeployment == target.candidate.ID && evidence.EnvironmentID == environmentID &&
			(archived || evidence.Scope == target.scope) {
			page.Items = append(page.Items, snapshot)
		}
	} else {
		rows, err := store.ListRouteReleaseReviewSnapshots(r.Context(), acct.ID, target.app.ID, target.candidate.ID, target.scope, target.env.ID, before, routeReviewSnapshotPageSize+1)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not read saved route reviews"))
			return
		}
		if len(rows) > routeReviewSnapshotPageSize {
			rows = rows[:routeReviewSnapshotPageSize]
			page.NextBefore = rows[len(rows)-1].EvidenceSHA256
		}
		page.Items = rows
	}
	if !archived {
		if problem := s.scopedTelemetryIdentity(r.Context(), acct, target.app, target.env); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, page)
}
