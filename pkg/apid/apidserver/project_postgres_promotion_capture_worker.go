package apidserver

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/cursor"
	"github.com/onebox-faas/faas/pkg/dbqueryinsights"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/postgresdiagnosis"
	"github.com/onebox-faas/faas/pkg/state"
)

const postgresPromotionCapturePollInterval = 15 * time.Second

func (s *server) runPostgresPromotionCaptureWorker(ctx context.Context) {
	store, ok := s.store.(state.ProjectPostgresPromotionCaptureStore)
	releases, readable := s.store.(state.ProjectReleaseSetReader)
	if !ok || !readable || s.managedPostgres == nil {
		return
	}
	// A slow comparison must not hold up alerts for completed captures.
	var relay sync.WaitGroup
	relay.Go(func() { s.runPostgresPromotionQueryAlertRelay(ctx, store) })
	defer relay.Wait()
	tick := time.NewTicker(postgresPromotionCapturePollInterval)
	defer tick.Stop()
	var pruneAt time.Time
	for ctx.Err() == nil {
		if now := time.Now(); !now.Before(pruneAt) {
			pruneAt = now.Add(time.Hour)
			pruneCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			if err := store.PrunePostgresPromotionCaptures(pruneCtx); err != nil && ctx.Err() == nil {
				s.log.WarnContext(ctx, "could not expire saved PostgreSQL promotion comparisons")
			}
			cancel()
		}
		for i := 0; i < 8 && ctx.Err() == nil; i++ {
			lease := uuid.NewString()
			claimCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			job, err := store.ClaimPostgresPromotionCapture(claimCtx, lease)
			cancel()
			if err != nil {
				if ctx.Err() == nil {
					s.log.WarnContext(ctx, "could not claim PostgreSQL promotion comparison")
				}
				break
			}
			if job == nil {
				break
			}
			jobCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
			result := s.collectPostgresPromotionCapture(jobCtx, store, releases, *job)
			cancel()
			if result != nil {
				finishCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				if err := store.FinishPostgresPromotionCapture(finishCtx, job.PromotionID, lease, *result); err != nil && ctx.Err() == nil {
					s.log.WarnContext(ctx, "could not save PostgreSQL promotion comparison", "promotion_id", job.PromotionID)
				}
				cancel()
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *server) runPostgresPromotionQueryAlertRelay(ctx context.Context, store state.ProjectPostgresPromotionCaptureStore) {
	tick := time.NewTicker(postgresPromotionCapturePollInterval)
	defer tick.Stop()
	for ctx.Err() == nil {
		for range 8 {
			if ctx.Err() != nil {
				return
			}
			relayCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			err := store.RelayPostgresPromotionQueryAlert(relayCtx, time.Now().UTC())
			cancel()
			if err != nil {
				if !errors.Is(err, state.ErrNotFound) && ctx.Err() == nil {
					s.log.WarnContext(ctx, "could not queue PostgreSQL promotion regression webhook")
				}
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *server) collectPostgresPromotionCapture(ctx context.Context, store state.ProjectPostgresPromotionCaptureStore, releases state.ProjectReleaseSetReader, job state.ProjectPostgresPromotionCaptureJob) *api.PostgresPromotionQueryImpact {
	insufficient := api.PostgresPromotionQueryImpact{Scope: "database_wide", Status: "insufficient_evidence",
		PromotionID: job.PromotionID, PreviousReleaseID: job.PreviousReleaseID, TargetReleaseID: job.TargetReleaseID}
	now := time.Now().UTC()
	if now.After(job.ReadyAt.Add(dbqueryinsights.Retention)) {
		insufficient.Code = "history_expired"
		insufficient.NextAction = "Review the retained comparison for a more recent promotion."
		return &insufficient
	}
	current, err := store.PostgresPromotionCaptureBindingCurrent(ctx, job)
	if err != nil {
		return nil
	}
	if !current {
		insufficient.Code = "capture_binding_changed"
		insufficient.NextAction = "Review the binding configured for PostgreSQL promotion capture."
		return &insufficient
	}
	promotion, workloads, err := s.store.ProjectEnvironmentPromotionByID(ctx, job.AccountID, job.Project, job.Environment, job.PromotionID)
	if err != nil {
		return nil
	}
	if promotion.ProjectID != job.ProjectID || promotion.PreviousTargetReleaseSetID != job.PreviousReleaseID || promotion.TargetReleaseSetID != job.TargetReleaseID {
		insufficient.Code = "capture_promotion_changed"
		return &insufficient
	}
	reader := postgresPromotionCaptureReader{releases: releases, service: s.managedPostgres, job: job}
	target := postgresdiagnosis.IncidentTarget{AppID: job.AppID, ProjectID: job.ProjectID, Scope: job.Environment,
		EnvironmentID: job.EnvironmentID, DatabaseID: job.DatabaseID}
	result := postgresdiagnosis.ComparePromotionQueryImpact(ctx, reader, target, projectEnvironmentPromotionStatusResponse(promotion, workloads), now)
	if retryPostgresPromotionCapture(result, now) {
		return nil
	}
	if result.Comparison != nil {
		current, err := store.PostgresPromotionCaptureBindingCurrent(ctx, job)
		if err != nil {
			return nil
		}
		if !current {
			insufficient.Code = "capture_binding_changed"
			insufficient.NextAction = "Review the binding configured for PostgreSQL promotion capture."
			return &insufficient
		}
	}
	result.PreviousReleaseID, result.TargetReleaseID = job.PreviousReleaseID, job.TargetReleaseID
	return (*api.PostgresPromotionQueryImpact)(result)
}

func retryPostgresPromotionCapture(result *postgresdiagnosis.PromotionQueryImpact, now time.Time) bool {
	switch result.Code {
	case "waiting_for_samples", "release_history_unavailable", "query_window_unavailable":
		return true
	case "low_coverage", "no_observations":
		// A sample taken before the window closed may still be in flight.
		return result.After != nil && now.Before(result.After.End.Add(dbqueryinsights.Interval))
	default:
		return false
	}
}

// The worker reads the same retained windows as the CLI from the control
// plane, under the captured organization and database identity.
type postgresPromotionCaptureReader struct {
	releases state.ProjectReleaseSetReader
	service  *managedpostgres.Service
	job      state.ProjectPostgresPromotionCaptureJob
}

func (r postgresPromotionCaptureReader) GetProjectReleaseSet(ctx context.Context, _, _ string, id string) (api.ProjectReleaseSetResponse, error) {
	row, err := r.releases.ProjectReleaseSetByID(ctx, r.job.AccountID, r.job.ProjectID, r.job.Environment, id)
	return projectReleaseSetResponse(row), err
}

func (r postgresPromotionCaptureReader) GetActiveProjectReleaseSet(ctx context.Context, _, _ string) (api.ProjectReleaseSetResponse, error) {
	row, err := r.releases.ActiveProjectReleaseSet(ctx, r.job.AccountID, r.job.ProjectID, r.job.Environment)
	return projectReleaseSetResponse(row), err
}

func (r postgresPromotionCaptureReader) ListProjectReleaseSets(ctx context.Context, _, _ string, before string, limit int) (api.ProjectReleaseSetListResponse, error) {
	var out api.ProjectReleaseSetListResponse
	var key cursor.Key
	if before != "" {
		var err error
		key, err = cursor.Decode(before)
		if err != nil {
			return out, err
		}
	}
	rows, err := r.releases.ListProjectReleaseSetsBefore(ctx, r.job.AccountID, r.job.ProjectID, r.job.Environment, key.CreatedAt, key.ID, limit+1)
	if err != nil {
		return out, err
	}
	if len(rows) > limit {
		last := rows[limit-1]
		out.NextBefore = cursor.Encode(cursor.Key{CreatedAt: last.CreatedAt, ID: last.ID})
		rows = rows[:limit]
	}
	for _, row := range rows {
		out.Items = append(out.Items, projectReleaseSetResponse(row))
	}
	return out, nil
}

func (r postgresPromotionCaptureReader) GetManagedPostgresQueryInsightsBetween(ctx context.Context, _, _ string, from, to time.Time) (api.ManagedPostgresQueryInsights, error) {
	ctx = managedpostgres.WithOwnership(ctx, r.job.OrganizationID, r.job.DatabaseAccountID)
	return r.service.QueryInsightsBetween(ctx, r.job.DatabaseAccountID, r.job.DatabaseID, from, to)
}
