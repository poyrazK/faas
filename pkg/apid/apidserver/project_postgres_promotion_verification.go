package apidserver

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) getPostgresPromotionVerification(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.canReadPostgresPromotionCapture(r) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Account-wide PostgreSQL access required",
			"promotion verification uses database-wide saved comparisons"))
		return
	}
	promotion, err := uuid.Parse(r.PathValue("promotion"))
	if err != nil || promotion == uuid.Nil {
		api.WriteProblem(w, api.ErrValidation("provide an exact promotion UUID"))
		return
	}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation("invalid verification query parameters"))
		return
	}
	explain := false
	if raw, present := values["explain"]; present {
		if len(raw) != 1 || (raw[0] != "true" && raw[0] != "false") {
			api.WriteProblem(w, api.ErrValidation("explain must be true or false"))
			return
		}
		explain = raw[0] == "true"
	}
	percent, addedMS, problem := postgresPromotionThresholdOverrides(values)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	thresholds, problem := api.DefaultPostgresPromotionQueryAlertThresholds().WithOverrides(percent, addedMS)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	reader, ok := s.store.(state.PostgresPromotionVerificationReader)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("PostgreSQL promotion verification is unavailable"))
		return
	}
	ctx, env, ok := s.loadPostgresPromotionCaptureEnvironment(w, r, acct)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	report, err := reader.PostgresPromotionVerification(ctx, env, managedpostgres.Organization(ctx), promotion.String(), thresholds, explain, time.Now().UTC())
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Environment promotion not found", "no promotion exists with that id in the destination environment"))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not verify PostgreSQL promotion evidence"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, report)
}

func postgresPromotionThresholdOverrides(values url.Values) (percent, addedMS *int, problem *api.Problem) {
	for _, field := range []struct {
		name string
		out  **int
	}{
		{"min_slowdown_percent", &percent},
		{"min_added_ms_per_minute", &addedMS},
	} {
		raw, present := values[field.name]
		if !present {
			continue
		}
		if len(raw) != 1 {
			return nil, nil, api.ErrValidation(field.name + " must be a single integer")
		}
		value, err := strconv.Atoi(raw[0])
		if err != nil {
			return nil, nil, api.ErrValidation(field.name + " must be a single integer")
		}
		*field.out = &value
	}
	return percent, addedMS, nil
}
