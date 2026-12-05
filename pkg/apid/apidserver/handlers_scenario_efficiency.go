package apidserver

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

type scenarioEfficiencyReader interface {
	ReadScenarioEfficiency(context.Context, string, string, string, string, time.Time, time.Time) (api.ScenarioEfficiencyEvidence, error)
}

func (s *server) getScenarioEfficiency(w http.ResponseWriter, r *http.Request, acct state.Account) {
	run, query := r.PathValue("run_id"), r.URL.Query()
	from, fromErr := time.Parse(time.RFC3339, query.Get("from"))
	until, untilErr := time.Parse(time.RFC3339, query.Get("until"))
	deployment, idErr := uuid.Parse(query.Get("deployment"))
	workload := query.Get("workload")
	if !validDevWorkspaceID(run) || run == "" || workload == "" || idErr != nil || deployment == uuid.Nil ||
		fromErr != nil || untilErr != nil || !from.Equal(from.Truncate(time.Minute)) || !until.Equal(until.Truncate(time.Minute)) ||
		!from.Before(until) || until.Sub(from) > 5*time.Minute || from.Before(time.Now().Add(-30*time.Minute)) {
		api.WriteProblem(w, api.ErrValidation("provide a test run, workload, deployment, and a recent minute-aligned window of at most five minutes"))
		return
	}
	if !api.MustLimitsFor(acct.Plan).DebugTelemetryEnabled {
		api.WriteProblem(w, api.ErrPlanFeatureGated("analytics", acct.Plan))
		return
	}
	reader, ok := s.store.(scenarioEfficiencyReader)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("scenario efficiency evidence"))
		return
	}
	evidence, err := reader.ReadScenarioEfficiency(r.Context(), acct.ID, run, workload, deployment.String(), from.UTC(), until.UTC())
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "test workload deployment")
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("scenario efficiency evidence"))
		return
	}
	writeJSON(w, http.StatusOK, evidence)
}
