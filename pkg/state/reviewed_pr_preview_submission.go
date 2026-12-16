package state

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
)

var ErrReviewedPRPreviewChanged = errors.New("reviewed pull request preview changed")

type reviewedPRPreviewKey struct{}

type reviewedPRPreview struct {
	appID                 string
	observedState         string
	observedExpiry        *time.Time
	observedCloseRevision int64
	renewFor              time.Duration
	limits                api.Limits
}

// ContextWithReviewedPRPreview checks the lease when the submission is accepted.
// Only a review that approved reopening can renew the lease observed by the
// handler before it checked the PR state on GitHub.
func ContextWithReviewedPRPreview(ctx context.Context, observed App, renewFor time.Duration, limits api.Limits) context.Context {
	return context.WithValue(ctx, reviewedPRPreviewKey{}, reviewedPRPreview{
		appID: observed.ID, observedState: observed.PreviewPrState,
		observedExpiry: cloneTimePtr(observed.PreviewExpiresAt), observedCloseRevision: observed.PreviewCloseRevision,
		renewFor: renewFor, limits: limits,
	})
}

func (p reviewedPRPreview) needsRenewal(d Deployment, app App, now time.Time) (bool, error) {
	if app.ID != p.appID || app.PreviewCloseRevision != p.observedCloseRevision ||
		d.submissionAttemptID == "" || d.Kind != DeploymentKindPreview || d.PRNumber == 0 || d.PRNumber != app.PreviewPrNumber ||
		app.PreviewOfSlug == "" || app.Status != AppActive || app.Visibility != api.AppVisibilityInternal {
		return false, ErrReviewedPRPreviewChanged
	}
	switch app.PreviewPrState {
	case PreviewPrStateOpen:
		if app.PreviewExpiresAt != nil && app.PreviewExpiresAt.After(now) {
			return false, nil
		}
	case PreviewPrStateClosed, PreviewPrStateStale:
	default:
		return false, ErrReviewedPRPreviewChanged
	}
	if p.renewFor <= 0 || !p.matchesLease(app) {
		return false, ErrReviewedPRPreviewChanged
	}
	return true, nil
}

func (p reviewedPRPreview) matchesLease(app App) bool {
	if p.observedState != app.PreviewPrState {
		return false
	}
	if p.observedExpiry == nil || app.PreviewExpiresAt == nil {
		return p.observedExpiry == app.PreviewExpiresAt
	}
	return p.observedExpiry.Equal(*app.PreviewExpiresAt)
}

// The deployment transaction already holds the account and app locks. Rollback
// also discards the lease change and the gateway notification.
func acceptReviewedPRPreviewTx(ctx context.Context, tx pgx.Tx, d Deployment, preview reviewedPRPreview) error {
	app, err := appByIDDB(ctx, tx, d.AppID)
	if err != nil {
		return err
	}
	now := time.Now().UTC()
	renew, err := preview.needsRenewal(d, app, now)
	if err != nil || !renew {
		return err
	}
	if _, err := reopenPRPreviewTx(ctx, tx, app, now.Add(preview.renewFor), preview.limits); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `select pg_notify($1, json_build_object(
		'kind', 'updated', 'slug', $2::text, 'app_id', $3::text, 'lifecycle_changed', false)::text)`,
		db.NotifyAppChanged, app.Slug, app.ID); err != nil {
		return fmt.Errorf("state: notify reviewed PR preview renewal: %w", err)
	}
	return nil
}
