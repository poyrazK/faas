package state

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

type PreviewReviewLink struct {
	AppID        string
	DeploymentID string
	Path         string
	TokenDigest  string
	ExpiresAt    time.Time
	RevokedAt    *time.Time
}

func (l PreviewReviewLink) Active(at time.Time) bool {
	return l.RevokedAt == nil && at.Before(l.ExpiresAt)
}

type PreviewReviewLinkStore interface {
	PutPreviewReviewLink(context.Context, PreviewReviewLink) error
	PreviewReviewLinkByDeployment(context.Context, string, string) (PreviewReviewLink, error)
	ActivePreviewReviewLink(context.Context, string, time.Time) (PreviewReviewLink, error)
	RevokePreviewReviewLink(context.Context, string, string, time.Time) error
}

func (s *PgStore) PutPreviewReviewLink(ctx context.Context, link PreviewReviewLink) error {
	tag, err := s.pool.Exec(ctx, `
		insert into pr_preview_review_links (deployment_id, app_id, path, token_digest, expires_at)
		select d.id, a.id, $3, $4, $5 from deployments d join apps a on a.id = d.app_id
		where d.id = $1::uuid and a.id = $2::uuid and d.kind = 'preview' and d.status = 'live'
		  and d.deleted_at is null and a.deleted_at is null and a.preview_pr_state = 'open'
		on conflict (deployment_id) do update
		set path = excluded.path, token_digest = excluded.token_digest, expires_at = excluded.expires_at, revoked_at = null`,
		link.DeploymentID, link.AppID, link.Path, link.TokenDigest, link.ExpiresAt)
	if err == nil && tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return err
}

func (s *PgStore) PreviewReviewLinkByDeployment(ctx context.Context, appID, deploymentID string) (PreviewReviewLink, error) {
	return scanPreviewReviewLink(s.pool.QueryRow(ctx, `
		select app_id::text, deployment_id::text, path, token_digest, expires_at, revoked_at
		from pr_preview_review_links where app_id = $1::uuid and deployment_id = $2::uuid`, appID, deploymentID))
}

func (s *PgStore) ActivePreviewReviewLink(ctx context.Context, digest string, at time.Time) (PreviewReviewLink, error) {
	return scanPreviewReviewLink(s.pool.QueryRow(ctx, `
		select app_id::text, deployment_id::text, path, token_digest, expires_at, revoked_at
		from pr_preview_review_links where token_digest = $1 and expires_at > $2 and revoked_at is null`, digest, at))
}

func scanPreviewReviewLink(row pgx.Row) (PreviewReviewLink, error) {
	var link PreviewReviewLink
	err := row.Scan(&link.AppID, &link.DeploymentID, &link.Path, &link.TokenDigest, &link.ExpiresAt, &link.RevokedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return link, err
}

func (s *PgStore) RevokePreviewReviewLink(ctx context.Context, appID, deploymentID string, at time.Time) error {
	_, err := s.pool.Exec(ctx, `
		update pr_preview_review_links set revoked_at = coalesce(revoked_at, $3)
		where app_id = $1::uuid and deployment_id = $2::uuid`, appID, deploymentID, at)
	return err
}

func (m *MemStore) PutPreviewReviewLink(_ context.Context, link PreviewReviewLink) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	dep, exists := m.deployments[link.DeploymentID]
	app := m.apps[link.AppID]
	if !exists || dep.AppID != link.AppID || dep.Kind != DeploymentKindPreview ||
		dep.Status != DeployLive || dep.DeletedAt != nil || app.Status == AppDeleted || app.PreviewPrState != PreviewPrStateOpen {
		return ErrNotFound
	}
	if m.previewReviewLinks == nil {
		m.previewReviewLinks = make(map[string]PreviewReviewLink)
	}
	link.RevokedAt = nil
	m.previewReviewLinks[link.DeploymentID] = link
	return nil
}

func (m *MemStore) PreviewReviewLinkByDeployment(_ context.Context, appID, deploymentID string) (PreviewReviewLink, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	link, ok := m.previewReviewLinks[deploymentID]
	if !ok || link.AppID != appID {
		return PreviewReviewLink{}, ErrNotFound
	}
	link.RevokedAt = cloneTimePtr(link.RevokedAt)
	return link, nil
}

func (m *MemStore) ActivePreviewReviewLink(_ context.Context, digest string, at time.Time) (PreviewReviewLink, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, link := range m.previewReviewLinks {
		if link.TokenDigest == digest && link.Active(at) {
			return link, nil
		}
	}
	return PreviewReviewLink{}, ErrNotFound
}

func (m *MemStore) RevokePreviewReviewLink(_ context.Context, appID, deploymentID string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if link, ok := m.previewReviewLinks[deploymentID]; ok && link.AppID == appID && link.RevokedAt == nil {
		link.RevokedAt = &at
		m.previewReviewLinks[deploymentID] = link
	}
	return nil
}
