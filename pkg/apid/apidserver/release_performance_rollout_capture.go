package apidserver

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/debugcompare"
	"github.com/onebox-faas/faas/pkg/state"
)

func (s *server) captureRolloutStageBatch(ctx context.Context, store state.RolloutReleasePerformanceSnapshotStore, log *slog.Logger, cursor state.ReleasePerformanceRolloutStage, retention time.Duration) state.ReleasePerformanceRolloutStage {
	now := time.Now().UTC()
	// A stage may end anywhere within the minute after its final complete
	// bucket. The capture still checks that the recorded closure has occurred.
	readyBefore := now.Add(-api.RouteHealthIngestionLag).Truncate(time.Minute).Add(time.Minute)
	queryCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	stages, err := store.ListDueReleasePerformanceRolloutStages(queryCtx, now.Add(-retention), readyBefore, cursor, automaticReleaseCaptureBatch)
	cancel()
	if err != nil {
		if ctx.Err() == nil {
			log.Warn("list due release performance rollout stages", "err", err)
		}
		return cursor
	}
	for _, stage := range stages {
		if ctx.Err() != nil {
			return cursor
		}
		captureCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		err := s.captureRolloutStage(captureCtx, store, stage)
		cancel()
		if err != nil && ctx.Err() == nil {
			log.Warn("capture automatic rollout stage snapshot", "app", stage.AppID, "stage", stage.Stage.ID, "err", err)
		}
		cursor = stage
	}
	if len(stages) < automaticReleaseCaptureBatch {
		return state.ReleasePerformanceRolloutStage{}
	}
	return cursor
}

func (s *server) captureRolloutStage(ctx context.Context, store state.RolloutReleasePerformanceSnapshotStore, capture state.ReleasePerformanceRolloutStage) error {
	app, err := s.store.AppByID(ctx, capture.AppID)
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	days, err := s.releasePerformanceCaptureRetention(ctx, app)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	if status, _ := debugcompare.AutomaticRolloutCaptureTiming(capture.Stage, now, days); status != api.ReleasePerformanceCapturePending {
		return nil
	}
	summary, evidence, err := debugcompare.BuildAutomaticRolloutSnapshot(ctx, app.ID, capture.BaselineID, capture.TargetID,
		capture.Stage, now, days, func(ctx context.Context, id string, from, until time.Time, route string) (map[string]debugcompare.Stats, error) {
			return s.fetchRouteStats(ctx, app.ID, stringToPgUUID(id), from, until, route, true)
		}, s.automaticSnapshotCoverage(app.ID, now))
	if errors.Is(err, errAutomaticSnapshotCoveragePending) {
		return nil
	}
	if err != nil {
		return err
	}
	return store.SaveAutomaticRolloutStageSnapshot(ctx, capture, summary, evidence)
}

func (s *server) listReleasePerformanceRolloutStages(w http.ResponseWriter, r *http.Request, app state.App, targetID string) {
	query := r.URL.Query()
	if query.Get("before") != "" {
		api.WriteProblem(w, api.ErrValidation("rollout history uses the after cursor"))
		return
	}
	after := query.Get("after")
	if after != "" {
		id, err := uuid.Parse(after)
		if err != nil || id == uuid.Nil {
			api.WriteProblem(w, api.ErrValidation("after must be a rollout stage or promotion ID"))
			return
		}
		after = id.String()
	}
	store, ok := s.store.(state.RolloutReleasePerformanceSnapshotStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("access rollout stage snapshots"))
		return
	}
	ctx := r.Context()
	entries, err := store.ListReleasePerformanceRolloutHistory(ctx, app.ID, targetID, after, releasePerformanceSnapshotPageSize+1)
	if errors.Is(err, state.ErrInvalidArgument) {
		api.WriteProblem(w, api.ErrValidation("after must identify a rollout stage or promotion in the selected release's history"))
		return
	}
	if err != nil {
		s.performanceSnapshotError(w, err)
		return
	}
	stages := make([]api.ReleasePerformanceRolloutStageCapture, 0, len(entries))
	out := api.ReleasePerformanceSnapshotList{Snapshots: []api.ReleasePerformanceSnapshotSummary{}, RolloutStages: &stages}
	if len(entries) > releasePerformanceSnapshotPageSize {
		entries = entries[:releasePerformanceSnapshotPageSize]
		out.NextAfter = entries[len(entries)-1].ID
	}
	days := 0
	for _, entry := range entries {
		if (entry.Stage != nil && entry.Stage.SnapshotID == "" && entry.Stage.Stage.EndedAt != nil) ||
			(entry.Promotion != nil && entry.Promotion.SnapshotID == "") {
			days, err = s.releasePerformanceCaptureRetention(ctx, app)
			if err != nil {
				s.performanceSnapshotError(w, err)
				return
			}
			break
		}
	}
	now := time.Now().UTC()
	for _, entry := range entries {
		if capture := entry.Promotion; capture != nil {
			if capture.SnapshotID != "" {
				capture.Status = api.ReleasePerformanceCaptureSaved
			} else {
				status, ready := debugcompare.PromotionCaptureTiming(capture.Promotion, now, days)
				capture.Status, capture.ReadyAt = status, &ready
			}
			out.Promotions = append(out.Promotions, *capture)
			continue
		}
		capture := entry.Stage
		if capture.SnapshotID != "" {
			capture.Status = api.ReleasePerformanceCaptureSaved
		} else {
			capture.Status, capture.ReadyAt = debugcompare.AutomaticRolloutCaptureTiming(capture.Stage, now, days)
		}
		stages = append(stages, *capture)
	}
	writeJSON(w, http.StatusOK, out)
}
