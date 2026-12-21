package apidserver

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) previewPostgresPromotionQueryAlert(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.canReadPostgresPromotionCapture(r) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Account-wide PostgreSQL access required",
			"regression previews use database-wide saved comparisons"))
		return
	}
	opts, duration, problem := postgresPromotionAlertPreviewOptions(r)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	reader, ok := s.store.(state.PostgresPromotionQueryAlertPreviewReader)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("PostgreSQL promotion alert preview is unavailable"))
		return
	}
	ctx, env, ok := s.loadPostgresPromotionCaptureEnvironment(w, r, acct)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	now := time.Now().UTC()
	report, err := reader.PostgresPromotionQueryAlertPreview(ctx, env, managedpostgres.Organization(ctx), opts, now.Add(-duration), now)
	if errors.Is(err, state.ErrPostgresPromotionCaptureBindingRequired) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, "capture_binding_required", "No PostgreSQL capture binding selected",
			"Select a binding with postgres promotion-capture set before previewing thresholds."))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not preview PostgreSQL promotion alert thresholds"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, report)
}

func postgresPromotionAlertPreviewOptions(r *http.Request) (api.PostgresPromotionQueryAlertPreviewOptions, time.Duration, *api.Problem) {
	opts := api.PostgresPromotionQueryAlertPreviewOptions{Since: api.DefaultPostgresPromotionQueryAlertPreviewSince}
	values, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return opts, 0, api.ErrValidation("invalid preview query parameters")
	}
	if since, present := values["since"]; present {
		if len(since) != 1 || since[0] == "" {
			return opts, 0, api.ErrValidation("provide since as one positive duration up to 30 days")
		}
		opts.Since = since[0]
	}
	duration, err := postgresdiagnosis.IncidentLookback(opts.Since)
	if err != nil {
		return opts, 0, api.ErrValidation("since must be a positive duration up to 30 days, such as 24h or 7d")
	}
	percent, addedMS, problem := postgresPromotionThresholdOverrides(values)
	if problem != nil {
		return opts, 0, problem
	}
	opts.MinLatencyIncreasePercent, opts.MinAddedExecutionMSPerMinute = percent, addedMS
	return opts, duration, opts.Validate()
}
