package apidserver

import (
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/debugcompare"
	"github.com/onebox-faas/faas/pkg/state"
)

const releasePerformanceSnapshotPageSize = 20

func (s *server) releasePerformanceSnapshotTarget(w http.ResponseWriter, r *http.Request, acct state.Account) (state.App, state.ReleasePerformanceSnapshotStore, bool) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return app, nil, false
	}
	store, ok := s.store.(state.ReleasePerformanceSnapshotStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("access performance snapshots"))
	}
	return app, store, ok
}

func (s *server) saveReleasePerformanceSnapshot(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, store, ok := s.releasePerformanceSnapshotTarget(w, r, acct)
	if !ok {
		return
	}
	var req api.SaveReleasePerformanceSnapshotRequest
	if err := decodeJSONSized(r, &req, debugcompare.SnapshotMaxRequestBytes); err != nil {
		api.WriteProblem(w, api.ErrValidation("invalid performance snapshot request"))
		return
	}
	if s.sessions == nil {
		api.WriteProblem(w, api.ErrCapacity("verify performance snapshot"))
		return
	}
	summary, evidence, err := debugcompare.PrepareSnapshot(s.sessions.BindingKey(), app.ID, req, time.Now().UTC())
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	row, created, err := store.SaveReleasePerformanceSnapshot(r.Context(), app.ID, summary, evidence)
	if err != nil {
		s.performanceSnapshotError(w, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, performanceSnapshotResponse(row, acct.Plan))
}

func (s *server) getReleasePerformanceSnapshot(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, store, ok := s.releasePerformanceSnapshotTarget(w, r, acct)
	if !ok {
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil || id == uuid.Nil {
		s.notFound(w, "performance snapshot")
		return
	}
	row, err := store.ReadReleasePerformanceSnapshot(r.Context(), app.ID, id.String())
	if err != nil {
		s.performanceSnapshotError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, performanceSnapshotResponse(row, acct.Plan))
}

func (s *server) listReleasePerformanceSnapshots(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, store, ok := s.releasePerformanceSnapshotTarget(w, r, acct)
	if !ok {
		return
	}
	target, err := uuid.Parse(r.URL.Query().Get("deployment_id"))
	if err != nil || target == uuid.Nil {
		api.WriteProblem(w, api.ErrValidation("deployment_id must select a release"))
		return
	}
	if r.URL.Query().Get("view") == "rollout_stages" {
		s.listReleasePerformanceRolloutStages(w, r, app, target.String())
		return
	}
	if r.URL.Query().Get("view") != "" || r.URL.Query().Get("after") != "" {
		api.WriteProblem(w, api.ErrValidation("view must be rollout_stages when using the after cursor"))
		return
	}
	before := r.URL.Query().Get("before")
	if before != "" {
		id, err := uuid.Parse(before)
		if err != nil || id == uuid.Nil {
			api.WriteProblem(w, api.ErrValidation("before must be a snapshot ID"))
			return
		}
		before = id.String()
	}
	rows, err := store.ListReleasePerformanceSnapshots(r.Context(), app.ID, target.String(), before, releasePerformanceSnapshotPageSize+1)
	if errors.Is(err, state.ErrInvalidArgument) {
		api.WriteProblem(w, api.ErrValidation("before must identify a snapshot in the selected release's history"))
		return
	}
	if err != nil {
		s.performanceSnapshotError(w, err)
		return
	}
	out := api.ReleasePerformanceSnapshotList{Snapshots: rows}
	if before == "" {
		out.AutomaticCapture, err = s.releasePerformanceCaptureStatus(r.Context(), app, target.String())
		if err != nil {
			s.performanceSnapshotError(w, err)
			return
		}
	}
	if len(rows) > releasePerformanceSnapshotPageSize {
		out.Snapshots = rows[:releasePerformanceSnapshotPageSize]
		out.NextBefore = out.Snapshots[len(out.Snapshots)-1].ID
	}
	writeJSON(w, http.StatusOK, out)
}

func performanceSnapshotResponse(row api.ReleasePerformanceSnapshot, plan api.Plan) api.ReleasePerformanceSnapshot {
	limits := api.MustLimitsFor(plan)
	if !limits.DebugTelemetryEnabled || limits.DebugTelemetryRetentionDays == 0 {
		return row
	}
	baseline, target, ok := debugcompare.SnapshotWindows(row.Comparison)
	if !ok {
		return row
	}
	retention := time.Duration(limits.DebugTelemetryRetentionDays) * 24 * time.Hour
	before, _ := time.Parse(time.RFC3339Nano, baseline.Start)
	after, _ := time.Parse(time.RFC3339Nano, target.Start)
	beforeExpiry, afterExpiry := before.Add(retention), after.Add(retention)
	row.BaselineEvidenceExpiresAt, row.TargetEvidenceExpiresAt = &beforeExpiry, &afterExpiry
	return row
}

func (s *server) performanceSnapshotError(w http.ResponseWriter, err error) {
	if errors.Is(err, state.ErrNotFound) {
		s.notFound(w, "performance snapshot")
		return
	}
	api.WriteProblem(w, api.ErrCapacity("access performance snapshot"))
}
