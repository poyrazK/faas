package apidserver

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/responsecheck"
	"github.com/onebox-faas/faas/pkg/apid/schedule"
	"github.com/onebox-faas/faas/pkg/deploymentcheck"
	"github.com/onebox-faas/faas/pkg/releasemetrics"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

type scheduledCacheCandidates interface {
	ListScheduledCacheCandidateStarts(context.Context, time.Time, int) ([]state.ScheduledRelease, error)
	ClaimScheduledCacheCandidateStart(context.Context, string, string, time.Time) (bool, error)
	RecordScheduledCacheCandidateStart(context.Context, string, string, string, string) (bool, error)
	ExpireScheduledCacheCandidateStart(context.Context, string, string) (bool, error)
}

// Start candidates ahead of the normal due scan. A cold start must not delay
// another app's scheduled cutover.
func (s *server) runScheduledCacheCandidateWorker(ctx context.Context, store state.ScheduledReleaseStore, candidates scheduledCacheCandidates) {
	ticker := time.NewTicker(api.ScheduledReleaseCheckInterval)
	defer ticker.Stop()
	for {
		bounded, cancel := context.WithTimeout(ctx, 35*time.Second)
		if s.platformReleasePauseProblem() == nil {
			s.startUpcomingCacheCandidates(bounded, store, candidates)
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func (s *server) startUpcomingCacheCandidates(ctx context.Context, store state.ScheduledReleaseStore, candidates scheduledCacheCandidates) {
	upcoming, err := candidates.ListScheduledCacheCandidateStarts(ctx, time.Now().UTC(), api.ScheduledReleaseBatch)
	if err != nil {
		if ctx.Err() == nil {
			s.log.Warn("scheduled cache: list upcoming candidate starts", "err", err)
		}
		return
	}
	for _, sr := range upcoming {
		now := time.Now().UTC()
		if deadline, bounded := ctx.Deadline(); bounded && deadline.Sub(now) < api.CachePreflightStartTimeout+2*time.Second {
			return
		}
		if err := s.runScheduledReleaseAttempt(ctx, store, sr, now, nil, scheduledCacheCandidate); err != nil && ctx.Err() == nil {
			s.log.Warn("scheduled cache: prepare candidate", "schedule", sr.ID, "err", err)
		}
	}
}

func (s *server) startScheduledCacheCandidate(ctx context.Context, store state.ScheduledReleaseStore, sr state.ScheduledRelease, app state.App, now time.Time) error {
	candidates, ok := optional.As[scheduledCacheCandidates](store)
	if !ok {
		return state.ErrInvalidArgument
	}
	if sr.CacheCandidateStart == api.ScheduledCacheCandidateStarting {
		expired, err := candidates.ExpireScheduledCacheCandidateStart(ctx, sr.ID, "Gregale could not confirm the scheduled candidate was ready in time.")
		if expired {
			s.releaseMetrics.Decision(releasemetrics.GuardScheduledCacheCandidate, api.ScheduledCacheCandidateFailed)
		}
		return err
	}
	claim := uuid.NewString()
	claimed, err := candidates.ClaimScheduledCacheCandidateStart(ctx, sr.ID, claim, now)
	if err != nil || !claimed {
		return err
	}
	startCtx, cancel := context.WithTimeout(ctx, api.CachePreflightStartTimeout)
	target, p := s.cachePreparationTarget(startCtx, app, sr.DeploymentID, sr.CachePreparation.PlanVersion)
	result, detail := api.ScheduledCacheCandidateFailed, ""
	if p != nil {
		detail = p.Detail
	} else {
		target.ScheduleID, target.AttemptID = sr.ID, claim
		result, err = responsecheck.StartCachePreflightCandidateWithOutcome(startCtx, s.gatewayControlURL(startCtx), app.Slug, sr.DeploymentID, target)
		if err != nil {
			result, detail = api.ScheduledCacheCandidateFailed, scheduledCacheCandidateStartFailure(err)
		}
	}
	cancel()
	// Finish the bounded attempt even if the worker's sweep reached its
	// deadline. The claim still has to match a pending schedule.
	recordCtx, cancelRecord := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
	defer cancelRecord()
	recorded, err := candidates.RecordScheduledCacheCandidateStart(recordCtx, sr.ID, claim, result, schedule.ClipDetail(detail))
	if recorded {
		s.releaseMetrics.Decision(releasemetrics.GuardScheduledCacheCandidate, result)
	}
	return err
}

func scheduledCacheCandidateStartFailure(err error) string {
	switch {
	case errors.Is(err, deploymentcheck.ErrCachePreflightPlanChanged):
		return "The saved cache plan changed before the scheduled candidate could start."
	case errors.Is(err, state.ErrConflict):
		return "The release was no longer eligible for a scheduled candidate start."
	}
	var problem *api.Problem
	if errors.As(err, &problem) {
		switch problem.Code {
		case api.CodeCacheCandidateStartCapacity:
			return "No capacity was available for the scheduled candidate."
		case api.CodeCacheCandidateStartTimeout:
			return "Gregale could not confirm the scheduled candidate was ready in time."
		}
	}
	return "Gregale could not start the scheduled candidate. Review the deployment logs before scheduling again."
}
