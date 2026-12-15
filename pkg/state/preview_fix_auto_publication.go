package state

import (
	"context"
	"errors"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
)

// ReconcileApprovedPRPreviewFixPublications hands approved, verified pairs
// to the same outbox as dashboard publication. A lease on each track lets
// another worker resume if this process stops before the handoff.
func (s *PgStore) ReconcileApprovedPRPreviewFixPublications(ctx context.Context, limit int) error {
	rows, err := s.pool.Query(ctx, `
		with due as (
		  select t.app_id, t.failed_deployment_id, t.fix_commit_sha
		    from pr_preview_fix_tracks t
		    join deployments d on d.id = t.fix_deployment_id
		   where t.publication_next_attempt_at <= now()
		     and d.status in ('live', 'failed', 'cancelled', 'superseded')
		   order by t.publication_next_attempt_at, t.app_id, t.failed_deployment_id, t.fix_commit_sha
		   limit $1 for update of t skip locked
		)
		update pr_preview_fix_tracks t set publication_next_attempt_at = now() + interval '30 seconds'
		  from due where (t.app_id, t.failed_deployment_id, t.fix_commit_sha) = (due.app_id, due.failed_deployment_id, due.fix_commit_sha)
		returning t.app_id::text, t.failed_deployment_id::text, t.fix_commit_sha,
		          t.fix_deployment_id::text, t.pr_number, t.failed_revision, t.publication_status`, limit)
	if err != nil {
		return fmt.Errorf("state: claim approved preview fix publications: %w", err)
	}
	defer rows.Close()
	var tracks []PRPreviewFixTrack
	for rows.Next() {
		track, err := scanPRPreviewFixTrack(rows)
		if err != nil {
			return err
		}
		tracks = append(tracks, track)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var failures error
	for _, track := range tracks {
		if err := s.reconcileApprovedPRPreviewFixPublication(ctx, track); err != nil {
			failures = errors.Join(failures, err)
		}
	}
	return failures
}

func (s *PgStore) reconcileApprovedPRPreviewFixPublication(ctx context.Context, track PRPreviewFixTrack) error {
	env, err := s.PRPreviewEnvironmentByMember(ctx, track.AppID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return err
	}
	member := env.Member(track.AppID)
	if env.Set.Closed || member == nil || env.Set.PRNumber != track.PRNumber ||
		env.Set.CommitSHA != track.FixCommitSHA || member.DeploymentID != track.FixDeploymentID {
		return s.finishApprovedPRPreviewFixPublication(ctx, track, apihostingreceipt.PreviewFixPublicationSuperseded)
	}
	before, err := s.DeploymentByID(ctx, track.FailedDeploymentID)
	if err != nil {
		return err
	}
	after, err := s.DeploymentByID(ctx, track.FixDeploymentID)
	if err != nil {
		return err
	}
	if before.DeletedAt != nil || after.DeletedAt != nil || after.Status == DeploySuperseded ||
		member.PreviewState != PreviewPrStateOpen {
		return s.finishApprovedPRPreviewFixPublication(ctx, track, apihostingreceipt.PreviewFixPublicationSuperseded)
	}
	comparison, err := ComparePRPreviewWorkloadFix("", env.Set, before, after)
	if err != nil || after.Status != DeployLive || env.Set.BranchFallback != "" {
		// Terminal deployments already contain their build and readiness evidence.
		return s.finishApprovedPRPreviewFixPublication(ctx, track, api.PreviewFixPublicationUnavailable)
	}
	if existing := after.PublishedPreviewFixBaseline(); existing != "" && existing != before.ID {
		return s.finishApprovedPRPreviewFixPublication(ctx, track, api.PreviewFixPublicationUnavailable)
	}
	if comparison.Publication != nil && comparison.Publication.Status == apihostingreceipt.PreviewFixPublicationSuperseded {
		return s.finishApprovedPRPreviewFixPublication(ctx, track, apihostingreceipt.PreviewFixPublicationSuperseded)
	}
	app, err := s.AppByID(ctx, track.AppID)
	if err != nil {
		return err
	}
	err = s.recordPRPreviewFixPublication(ctx, app.AccountID, env.Set, comparison.Recheck, true)
	if errors.Is(err, ErrConflict) {
		// The existing check may still be starting, or the PR moved after the
		// read. The lease permits a later pass to evaluate the current state.
		return nil
	}
	return err
}

func (s *PgStore) finishApprovedPRPreviewFixPublication(ctx context.Context, track PRPreviewFixTrack, status string) error {
	_, err := s.pool.Exec(ctx, `
		update pr_preview_fix_tracks set publication_status = $5, publication_next_attempt_at = null
		 where app_id = $1 and failed_deployment_id = $2 and fix_commit_sha = $3 and fix_deployment_id = $4
		   and publication_status = 'waiting_for_verification'`,
		track.AppID, track.FailedDeploymentID, track.FixCommitSHA, track.FixDeploymentID, status)
	return err
}
