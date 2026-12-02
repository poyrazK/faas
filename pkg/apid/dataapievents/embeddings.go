package dataapievents

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/dataapiworkload"
	"github.com/onebox-faas/faas/pkg/state/dataapiusage"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
)

// EmbeddingReportStore keeps the embedding progress each runtime last
// reported; *dataapiusage.Store implements it.
type EmbeddingReportStore interface {
	RecordEmbeddings(ctx context.Context, accountID, appID string, report api.DataAPIEmbeddingReport, now time.Time) error
}

// EmbeddingStatusHandler accepts a runtime's embedding progress report
// (ADR-20261129170000) under its usage workload identity: a
// gregale:data-api:usage token from a live instance of an active app,
// reporting for that app only.
type EmbeddingStatusHandler struct {
	Verifier *workloadidentity.Verifier
	Store    Store
	Reports  EmbeddingReportStore
	Now      func() time.Time
}

func (h EmbeddingStatusHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	now := time.Now()
	if h.Now != nil {
		now = h.Now()
	}
	_, app, err := dataapiworkload.Live(r, h.Verifier, workloadidentity.DataAPIUsageAudience, h.Store, now)
	if err != nil {
		dataapiworkload.Refuse(w, err, "a gregale:data-api:usage workload token from a live instance of an active app is required")
		return
	}
	if h.Reports == nil {
		api.WriteProblem(w, api.ErrCapacity("embedding reports are unavailable"))
		return
	}
	var report api.DataAPIEmbeddingReport
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, api.DataAPIEmbeddingReportMaxBytes))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&report) != nil || !errors.Is(decoder.Decode(new(any)), io.EOF) {
		api.WriteProblem(w, api.ErrValidation("the body must be one version 1 embedding report"))
		return
	}
	if err := report.Validate(now); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	if err := h.Reports.RecordEmbeddings(r.Context(), app.AccountID, app.ID, report, now); err != nil {
		if errors.Is(err, dataapiusage.ErrNotFound) {
			api.WriteProblem(w, api.NewProblem(http.StatusUnauthorized, api.CodeUnauthorized, "Workload identity required", "the token's app is gone"))
			return
		}
		slog.Error("data api embedding report", "app_id", app.ID, "err", err)
		api.WriteProblem(w, api.ErrCapacity("embedding reports are unavailable"))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
