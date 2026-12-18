package state

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
)

type PRPreviewFixTrack struct {
	AppID, FailedDeploymentID, FixCommitSHA, FixDeploymentID string
	PRNumber, FailedRevision                                 int
	PublicationStatus                                        string
}

// PRPreviewFixPublicationRecorded means the check outbox owns publication.
// The exact deployment's receipt tracks the provider result from that point.
const PRPreviewFixPublicationRecorded = "recorded"

type PRPreviewFixTrackingStore interface {
	TrackPRPreviewFix(context.Context, PRPreviewFixTrack) (PRPreviewFixTrack, error)
	PRPreviewFixTrack(context.Context, string, string, string) (PRPreviewFixTrack, error)
}

func scanPRPreviewFixTrack(row pgx.Row) (PRPreviewFixTrack, error) {
	var track PRPreviewFixTrack
	err := row.Scan(&track.AppID, &track.FailedDeploymentID, &track.FixCommitSHA,
		&track.FixDeploymentID, &track.PRNumber, &track.FailedRevision, &track.PublicationStatus)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return track, err
}

const previewFixTrackColumns = `app_id::text, failed_deployment_id::text, fix_commit_sha,
	coalesce(fix_deployment_id::text, ''), pr_number, failed_revision, publication_status`

func (s *PgStore) PRPreviewFixTrack(ctx context.Context, appID, failedID, commit string) (PRPreviewFixTrack, error) {
	return scanPRPreviewFixTrack(s.pool.QueryRow(ctx, `select `+previewFixTrackColumns+`
		from pr_preview_fix_tracks where app_id = $1 and failed_deployment_id = $2 and fix_commit_sha = $3`,
		appID, failedID, commit))
}

func (s *PgStore) TrackPRPreviewFix(ctx context.Context, track PRPreviewFixTrack) (PRPreviewFixTrack, error) {
	// Take the same app mutation lock as deployment creation before choosing
	// the first matching release, so a concurrent create can also pin it.
	tx, err := s.beginAppTrafficMutation(ctx, track.AppID)
	if err != nil {
		return PRPreviewFixTrack{}, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	publish := track.PublicationStatus == api.PreviewFixPublicationWaiting
	saved, err := scanPRPreviewFixTrack(tx.QueryRow(ctx, `
		insert into pr_preview_fix_tracks (app_id, failed_deployment_id, failed_revision, pr_number, fix_commit_sha, fix_deployment_id,
		                                   publication_status, publication_next_attempt_at)
		select before.app_id, before.id, before.revision, before.pr_number, $3, (
			select dep.id from deployments dep
			where dep.app_id = before.app_id and dep.pr_number = before.pr_number and dep.revision > before.revision
			  and dep.kind = 'preview' and dep.scope = 'default' and dep.commit_sha = $3
			order by dep.revision limit 1
		), case when $4::boolean then $5::text else '' end,
		   case when $4::boolean then now() end
		from deployments before
		where before.app_id = $1 and before.id = $2 and before.kind = 'preview' and before.scope = 'default'
		  and before.status = 'failed' and before.deleted_at is null and before.pr_number > 0 and before.commit_sha <> $3
		on conflict (app_id, failed_deployment_id, fix_commit_sha)
		do update set
		  publication_status = coalesce(nullif(pr_preview_fix_tracks.publication_status, ''), excluded.publication_status),
		  publication_next_attempt_at = case when pr_preview_fix_tracks.publication_status = ''
		                               then excluded.publication_next_attempt_at else pr_preview_fix_tracks.publication_next_attempt_at end
		returning `+previewFixTrackColumns, track.AppID, track.FailedDeploymentID, track.FixCommitSHA, publish, api.PreviewFixPublicationWaiting))
	if err != nil {
		return PRPreviewFixTrack{}, err
	}
	return saved, tx.Commit(ctx)
}

func pinPRPreviewFixTracks(ctx context.Context, tx pgx.Tx, dep Deployment) error {
	if !previewFixTrackDeployment(dep) {
		return nil
	}
	_, err := tx.Exec(ctx, `update pr_preview_fix_tracks set fix_deployment_id = $1
		where app_id = $2 and pr_number = $3 and fix_commit_sha = $4
		  and failed_revision < $5 and fix_deployment_id is null`, dep.ID, dep.AppID, dep.PRNumber, dep.CommitSHA, dep.Revision)
	return err
}

func previewFixTrackDeployment(dep Deployment) bool {
	return dep.Kind == DeploymentKindPreview && normalizedDeploymentScope(dep.Scope) == api.DefaultEnvScope &&
		dep.PRNumber > 0 && api.ValidSourceConfigurationCommit(dep.CommitSHA)
}

type previewFixTrackKey struct{ appID, failedID, commit string }

func (m *MemStore) PRPreviewFixTrack(_ context.Context, appID, failedID, commit string) (PRPreviewFixTrack, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	track, ok := m.previewFixTracks[previewFixTrackKey{appID, failedID, commit}]
	if !ok {
		return track, ErrNotFound
	}
	return track, nil
}

func (m *MemStore) TrackPRPreviewFix(_ context.Context, track PRPreviewFixTrack) (PRPreviewFixTrack, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := previewFixTrackKey{track.AppID, track.FailedDeploymentID, track.FixCommitSHA}
	if saved, ok := m.previewFixTracks[key]; ok {
		if saved.PublicationStatus == "" && track.PublicationStatus == api.PreviewFixPublicationWaiting {
			saved.PublicationStatus = track.PublicationStatus
			m.previewFixTracks[key] = saved
		}
		return saved, nil
	}
	before := m.deployments[track.FailedDeploymentID]
	if before.AppID != track.AppID || before.Status != DeployFailed || before.DeletedAt != nil ||
		!previewFixTrackDeployment(before) || before.CommitSHA == track.FixCommitSHA {
		return PRPreviewFixTrack{}, ErrNotFound
	}
	track.PRNumber, track.FailedRevision = before.PRNumber, before.Revision
	track.FixDeploymentID = ""
	for _, dep := range m.deployments {
		if track.matches(dep) && (track.FixDeploymentID == "" || dep.Revision < m.deployments[track.FixDeploymentID].Revision) {
			track.FixDeploymentID = dep.ID
		}
	}
	if m.previewFixTracks == nil {
		m.previewFixTracks = make(map[previewFixTrackKey]PRPreviewFixTrack)
	}
	m.previewFixTracks[key] = track
	return track, nil
}

func (m *MemStore) pinPRPreviewFixTracksLocked(dep Deployment) {
	if !previewFixTrackDeployment(dep) {
		return
	}
	for key, track := range m.previewFixTracks {
		if track.FixDeploymentID == "" && track.matches(dep) {
			track.FixDeploymentID = dep.ID
			m.previewFixTracks[key] = track
		}
	}
}

func (t PRPreviewFixTrack) matches(dep Deployment) bool {
	return dep.AppID == t.AppID && dep.PRNumber == t.PRNumber && dep.CommitSHA == t.FixCommitSHA &&
		dep.Revision > t.FailedRevision && previewFixTrackDeployment(dep)
}
