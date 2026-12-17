package apidserver

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) rollbackCandidates(ctx context.Context, app state.App, before int, pinned *string) (api.AppRollbackTargets, *api.Problem) {
	var empty api.AppRollbackTargets
	store, ok := s.store.(state.AppRollbackTargetStore)
	if !ok {
		return empty, api.ErrCapacity("rollback protection unavailable")
	}
	current, err := s.soleProductionDeployment(ctx, app.ID)
	if err != nil {
		return empty, api.ErrCapacity("could not read production traffic")
	}
	if current == "" {
		return empty, rollbackPreflightProblem(state.ErrCheckedRollbackChanged)
	}
	list, err := store.AppRollbackTargetsPage(ctx, app.AccountID, app.ID, current, before, pinned)
	if err != nil {
		return empty, api.ErrCapacity("could not read rollback targets")
	}
	return list, nil
}

func (s *server) appRollbackTargets(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	before, pinned, problem := appRollbackTargetCursor(r)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	list, problem := s.rollbackCandidates(r.Context(), app, before, pinned)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	for i := range list.Targets {
		t := &list.Targets[i]
		req := api.RollbackRequest{TargetDeploymentID: &t.DeploymentID, ExpectedCurrentDeploymentID: &list.CurrentDeploymentID}
		_, problem := s.inspectAppRollbackTarget(r, app, req, t)
		t.Ready = problem == nil
		if problem != nil {
			t.BlockerCode, t.Blocker = problem.Code, problem.Detail
			if t.Blocker == "" {
				t.Blocker = problem.Title
			}
		}
	}
	if current, err := s.soleProductionDeployment(r.Context(), app.ID); err != nil || current != list.CurrentDeploymentID {
		api.WriteProblem(w, rollbackPreflightProblem(state.ErrCheckedRollbackChanged))
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func appRollbackTargetCursor(r *http.Request) (int, *string, *api.Problem) {
	query := r.URL.Query()
	before, cursor := query.Get("before_revision"), query.Get("cursor")
	var cursorPin *string
	if cursor != "" {
		if before != "" {
			return 0, nil, api.ErrValidation("provide cursor or before_revision")
		}
		var pinned string
		var found bool
		before, pinned, found = strings.Cut(cursor, ":")
		if !found || before == "" || len(cursor) > 48 {
			return 0, nil, api.ErrValidation("provide the next_cursor from the previous page")
		}
		if pinned != "" {
			id, err := uuid.Parse(pinned)
			if err != nil || id == uuid.Nil {
				return 0, nil, api.ErrValidation("provide the next_cursor from the previous page")
			}
			pinned = id.String()
		}
		cursorPin = &pinned
	}
	if before == "" {
		return 0, nil, nil
	}
	revision, err := strconv.ParseInt(before, 10, 32)
	if err != nil || revision <= 0 {
		return 0, nil, api.ErrValidation("provide a valid cursor or a positive before_revision")
	}
	return int(revision), cursorPin, nil
}

func (s *server) inspectAppRollbackTarget(r *http.Request, app state.App, req api.RollbackRequest, t *api.AppRollbackTarget) ([]state.ProjectRollbackProtectionArtifact, *api.Problem) {
	artifacts, err := s.store.(state.AppRollbackTargetStore).AppRollbackArtifacts(r.Context(), app.AccountID, app.ID, t.DeploymentID)
	if err != nil {
		return nil, appRollbackArtifactProblem(err)
	}
	t.LayerBytes, err = state.AppRollbackLayerBytes(artifacts)
	if err != nil {
		return nil, appRollbackArtifactProblem(err)
	}
	selection, problem := s.inspectCheckedRollback(r.Context(), app, req)
	if problem != nil {
		return nil, problem
	}
	// inspectCheckedRollback already verifies the root. Sidecar layers and
	// their signatures must also be present for a cold boot.
	if problem := s.verifyAppRollbackLayers(r.Context(), artifacts, selection.target.RootfsKey); problem != nil {
		return nil, problem
	}
	t.Warnings, problem = s.checkRollbackPreflight(r, app, selection)
	return artifacts, problem
}

func (s *server) verifyAppRollbackLayers(ctx context.Context, artifacts []state.ProjectRollbackProtectionArtifact, verifiedRoot string) *api.Problem {
	seen := map[string]bool{verifiedRoot: true}
	for _, a := range artifacts {
		if !seen[a.Key] {
			if p := s.verifyRollbackArtifact(ctx, a.DeploymentID, a.Key); p != nil {
				return p
			}
			seen[a.Key] = true
		}
	}
	return nil
}

func appRollbackArtifactProblem(err error) *api.Problem {
	switch {
	case errors.Is(err, state.ErrNotFound):
		return api.ErrRollbackTargetIneligible("Choose a production revision that has served traffic and is still available.")
	case errors.Is(err, state.ErrLayerArtifactRetired), errors.Is(err, state.ErrInvalidArgument):
		return api.ErrRollbackTargetUnavailable("The deployment has missing or retired cold-boot layers.")
	case errors.Is(err, state.ErrConflict):
		return api.NewProblem(http.StatusConflict, "rollback_artifacts_changed", "Deployment changed", "Check the revision and its layers again.")
	default:
		return api.ErrCapacity("could not check rollback artifacts")
	}
}

func (s *server) protectAppRollback(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	var req api.AppRollbackProtectionRequest
	if err := decodeJSON(r, &req); err != nil || req.TargetDeploymentID == "" || req.TTLSeconds < 1 || req.TTLSeconds > api.AppRollbackProtectionMaxSeconds {
		api.WriteProblem(w, api.ErrValidation("provide target_deployment_id and ttl_seconds from 1 through 604800"))
		return
	}
	ctx := r.Context()
	dep, problem := s.resolveDeploymentRef(ctx, app.ID, req.TargetDeploymentID)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	store, ok := s.store.(state.AppRollbackTargetStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("rollback protection unavailable"))
		return
	}
	artifacts, err := store.AppRollbackArtifacts(ctx, app.AccountID, app.ID, dep)
	if err != nil {
		api.WriteProblem(w, appRollbackArtifactProblem(err))
		return
	}
	if problem := s.verifyAppRollbackLayers(ctx, artifacts, ""); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	hold, err := store.ProtectAppRollback(ctx, app.AccountID, app.ID, dep, req.TTLSeconds, artifacts)
	if err != nil {
		api.WriteProblem(w, appRollbackArtifactProblem(err))
		return
	}
	if s.audit != nil {
		s.audit.Emit(ctx, "app.rollback.protected", &acct.ID, map[string]any{"app_id": app.ID, "deployment_id": dep, "manual_until": hold.ManualUntil, "layer_bytes": hold.LayerBytes})
	}
	writeJSON(w, http.StatusOK, hold)
}

func (s *server) pinLastHealthy(r *http.Request, app state.App, req *api.RollbackRequest) (*http.Request, *api.Problem) {
	if req.TargetDeploymentID == nil || req.ExpectedCurrentDeploymentID == nil || req.AcknowledgeReleases || req.RestoreDatabases || req.PromotionAttemptID != "" || req.ComparisonID != "" || req.RestoreLastPassing || req.AlertRuleID != nil {
		return r, api.ErrValidation("last_healthy requires an exact deployment pair without release acknowledgement, database restore or other selectors")
	}
	list, problem := s.rollbackCandidates(r.Context(), app, 0, nil)
	if problem != nil {
		return r, problem
	}
	if !sameReleaseEvidenceID(list.LastHealthyDeploymentID, *req.TargetDeploymentID) || !sameReleaseEvidenceID(list.CurrentDeploymentID, *req.ExpectedCurrentDeploymentID) {
		return r, api.NewProblem(http.StatusConflict, "rollback_health_changed", "Rollback target changed", "Refresh rollback targets. The exact current and last healthy revisions must still match.")
	}
	t := api.AppRollbackTarget{AppRollbackProtection: api.AppRollbackProtection{DeploymentID: list.LastHealthyDeploymentID}}
	// Stores may return compact UUIDs. Keep their representation for all
	// subsequent reads after matching the caller's exact pair.
	req.TargetDeploymentID, req.ExpectedCurrentDeploymentID = &list.LastHealthyDeploymentID, &list.CurrentDeploymentID
	verified, problem := s.inspectAppRollbackTarget(r, app, *req, &t)
	if problem != nil {
		return r, problem
	}
	return r.WithContext(state.WithLastHealthyRollback(r.Context(), verified)), nil
}

func (s *server) recordAppRollbackHealth(ctx context.Context, account, app, dep, source string, healthy bool, at time.Time) {
	store, ok := s.store.(state.AppRollbackTargetStore)
	if !ok {
		return
	}
	if err := store.RecordAppRollbackHealth(ctx, account, app, dep, source, healthy, at); err != nil {
		s.log.Warn("record rollback health", "app_id", app, "deployment_id", dep, "source", source, "err", err)
	}
}

func (s *server) recordRollbackServingProof(ctx context.Context, app state.App, v api.PromotionServingVerification) {
	if !v.MatchesExpectedDeployment(v.ObservedDeploymentID) {
		return
	}
	healthy := v.Status == api.PromotionServingVerified && v.VerifiesExpectedDeployment()
	if healthy || v.Status == api.PromotionServingFailed {
		s.recordAppRollbackHealth(ctx, app.AccountID, app.ID, v.ExpectedDeploymentID, "promotion", healthy, v.CheckedAt)
	}
}

func (s *server) recordRollbackSwitchProof(ctx context.Context, sw state.DatabaseSwitch) {
	if sw.Verification == nil || sw.Verification.Current == nil {
		return
	}
	run := sw.Verification.Current
	if at := rollbackProbeEvidenceTime(run, sw.TargetDeploymentID); !at.IsZero() {
		s.recordAppRollbackHealth(ctx, sw.AccountID, sw.AppID, sw.TargetDeploymentID, "database_switch", run.Status == "passed", at)
	}
}

// A successful round depends on every path. Use its oldest observation so
// a delayed success cannot displace a newer failure on an earlier path.
func rollbackProbeEvidenceTime(run *api.DatabaseSwitchVerificationRun, target string) time.Time {
	if run.FinishedAt == nil {
		return time.Time{}
	}
	var observed time.Time
	for _, p := range run.Probes {
		attributed := sameReleaseEvidenceID(p.ObservedDeploymentID, target) && !p.CheckedAt.IsZero() &&
			!p.CheckedAt.Before(run.StartedAt) && !p.CheckedAt.After(*run.FinishedAt)
		ok := p.HTTPStatus >= 200 && p.HTTPStatus < 300
		switch {
		case run.Status == "passed":
			if !attributed || !ok || p.Status != api.PromotionServingVerified {
				return time.Time{}
			}
			if observed.IsZero() || p.CheckedAt.Before(observed) {
				observed = p.CheckedAt
			}
		case run.Status == "failed" && run.Code == "health_http_error":
			if attributed && !ok && p.HTTPStatus >= 100 && p.HTTPStatus <= 599 &&
				p.Status == api.PromotionServingFailed && p.CheckedAt.After(observed) {
				observed = p.CheckedAt
			}
		}
	}
	return observed
}
