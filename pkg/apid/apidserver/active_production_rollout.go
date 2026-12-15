package apidserver

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

var errActiveProductionRolloutChanged = errors.New("production rollout changed while it was read")

func (s *server) getActiveProductionRollout(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	out, err := s.activeProductionRollout(r.Context(), app)
	if errors.Is(err, errActiveProductionRolloutChanged) {
		api.WriteProblem(w, api.ErrCapacity("The production rollout changed while Gregale read it. Refresh its status."))
		return
	}
	if err != nil {
		writeCustomerInternalProblem(w, r, s.log, "read active production rollout", "Gregale could not read the active production rollout.", "Retry in a moment.", err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) activeProductionRollout(ctx context.Context, app state.App) (api.ActiveProductionRollout, error) {
	out := api.ActiveProductionRollout{App: app.Slug, AppID: app.ID, Scope: api.DefaultEnvScope, Status: api.ActiveProductionRolloutIdle}
	if !supportsComparisonRolloutHistory(app) {
		return out, nil
	}
	if store, ok := s.store.(state.ComparisonRolloutOutcomeStore); ok {
		outcome, err := store.LatestComparisonRolloutOutcome(ctx, app.ID)
		if err == nil {
			out.LastOutcome = &outcome
		} else if !errors.Is(err, state.ErrNotFound) {
			return out, err
		}
	}
	return s.readActiveProductionRollout(ctx, app, out)
}

func (s *server) readActiveProductionRollout(ctx context.Context, app state.App, out api.ActiveProductionRollout) (api.ActiveProductionRollout, error) {
	live, err := s.store.LiveDeployments(ctx, app.ID)
	if err != nil {
		return out, err
	}
	out.CurrentTraffic = releaseTrafficSnapshot(live, time.Now().UTC())
	var candidate state.Deployment
	var attemptID string
	for _, d := range live {
		if deploymentScope(d.Scope) != api.DefaultEnvScope || d.CanaryPreset != api.ReleaseAutomationBalanced || d.TrafficPercent <= 0 {
			continue
		}
		if d.RolloutState != "pending" && d.RolloutState != "rolling_out" && d.RolloutState != "complete" {
			continue
		}
		if d.RolloutState == "complete" && !sameReleaseEvidenceID(soleReleaseEvidenceTarget(out.CurrentTraffic), d.ID) {
			continue
		}
		var stage struct {
			AttemptID string `json:"comparison_canary_attempt"`
		}
		if json.Unmarshal(d.StageState, &stage) != nil || stage.AttemptID == "" {
			continue
		}
		if attemptID != "" {
			return out, errActiveProductionRolloutChanged
		}
		candidate, attemptID = d, stage.AttemptID
	}
	if attemptID == "" {
		return out, nil
	}
	timeline, err := s.releaseTimeline(ctx, app, candidate)
	if err != nil {
		return out, err
	}
	e := timeline.Evidence
	if e == nil || e.Promotion == nil || e.Promotion.AttemptID != attemptID || e.ComparisonRepair == nil || e.ComparisonRepair.Rollout == nil || e.CurrentTraffic == nil {
		return out, errActiveProductionRolloutChanged
	}
	comparison := e.ComparisonRepair
	if candidate.TrafficPercent < 100 && !comparisonCanaryTrafficMatches(e.CurrentTraffic, candidate, comparison.Rollout.PredecessorDeploymentID) ||
		candidate.TrafficPercent == 100 && !sameReleaseEvidenceID(soleReleaseEvidenceTarget(e.CurrentTraffic), candidate.ID) {
		return out, errActiveProductionRolloutChanged
	}
	out.CurrentTraffic = e.CurrentTraffic
	if last := out.LastOutcome; last != nil && comparison.Status == api.ReleaseGitHubCheckFailed {
		_, supported := s.store.(state.CheckedRollbackStore)
		last.RollbackAvailable = supported && last.Status == api.ReleaseGitHubCheckFailed &&
			last.PromotionAttemptID == attemptID && sameReleaseEvidenceID(last.DeploymentID, candidate.ID)
	}
	if comparison.Status == api.ReleaseGitHubCheckRollingOut || comparison.Status == api.ReleaseGitHubCheckVerifying {
		out.Status, out.DeploymentID, out.PromotionAttemptID = comparison.Status, candidate.ID, attemptID
		out.ReleasePath, out.Comparison = api.ReleaseDashboardPath(candidate.ID), comparison
	}
	return out, nil
}
