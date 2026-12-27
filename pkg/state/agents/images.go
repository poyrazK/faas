// adr: 20261223120000
package agents

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ImageState is how far an agent's image is.
type ImageState string

const (
	// ImageMissing: never built, or no longer stored.
	ImageMissing  ImageState = "missing"
	ImageBuilding ImageState = "building"
	ImageReady    ImageState = "ready"
	ImageFailed   ImageState = "failed"
)

// Image is an image built from an agent's folder (ADR-20261223120000 §6).
type Image struct {
	// AppID is the platform-managed app that builds it; "" when it was never
	// built.
	AppID string
	State ImageState
	Error string
}

// DeploymentImage is the image one agent of a deployment runs on.
type DeploymentImage struct {
	Agent string
	State ImageState
	Error string
}

// ImageRemover deletes the app that built an image.
type ImageRemover func(ctx context.Context, accountID, appID string) error

func imageState(status string, ready bool) ImageState {
	switch status {
	case "pending", "building", "imaging", "snapshot_prepare", "snapshotting":
		return ImageBuilding
	case "failed":
		return ImageFailed
	}
	if ready {
		return ImageReady
	}
	return ImageMissing
}

// Image returns the account's image of a build context and marks it used.
func (s *Store) Image(ctx context.Context, accountID, digest string) (Image, error) {
	row, err := s.q.UseAgentImage(ctx, s.pool, sqlc.UseAgentImageParams{AccountID: accountID, Digest: digest})
	if errors.Is(err, pgx.ErrNoRows) {
		return Image{State: ImageMissing}, nil
	}
	if err != nil {
		return Image{}, fmt.Errorf("read agent image: %w", err)
	}
	return Image{AppID: row.AppID, State: imageState(row.BuildStatus, row.Ready), Error: row.BuildError}, nil
}

// AddImage records the app that will build an image. It reports false when
// another request recorded one first.
func (s *Store) AddImage(ctx context.Context, accountID, digest, appID string) (bool, error) {
	n, err := s.q.InsertAgentImage(ctx, s.pool, sqlc.InsertAgentImageParams{AccountID: accountID, Digest: digest, AppID: appID})
	if err != nil {
		return false, fmt.Errorf("record agent image: %w", err)
	}
	return n == 1, nil
}

// SetImageBuild records an image's newest build.
func (s *Store) SetImageBuild(ctx context.Context, accountID, digest, deploymentID string) error {
	n, err := s.q.SetAgentImageBuild(ctx, s.pool, sqlc.SetAgentImageBuildParams{AccountID: accountID, Digest: digest, DeploymentID: deploymentID})
	if err != nil {
		return fmt.Errorf("record agent image build: %w", err)
	}
	if n != 1 {
		return ErrNotFound
	}
	return nil
}

// DeploymentImages lists the images the agents of a deployment run on.
func (s *Store) DeploymentImages(ctx context.Context, deploymentID string) ([]DeploymentImage, error) {
	rows, err := s.q.DeploymentAgentImages(ctx, s.pool, deploymentID)
	if err != nil {
		return nil, fmt.Errorf("list agent images: %w", err)
	}
	out := make([]DeploymentImage, 0, len(rows))
	for _, r := range rows {
		out = append(out, DeploymentImage{Agent: r.AgentName, State: imageState(r.BuildStatus, r.Ready), Error: r.BuildError})
	}
	return out, nil
}

// SweepImages removes up to limit images that nothing has used since cutoff
// and no deployment can still run. The row stays locked while its app is
// deleted, so a deploy that wants the image waits and builds it again.
func (s *Store) SweepImages(ctx context.Context, cutoff time.Time, limit int, remove ImageRemover) (int, error) {
	for n := range limit {
		found, err := s.sweepImage(ctx, "", cutoff, remove)
		if err != nil || !found {
			return n, err
		}
	}
	return limit, nil
}

// EvictImage makes room for another image of a full account: it removes the
// one unused the longest that nothing needs and that was not used since
// cutoff. It reports false when there is none.
func (s *Store) EvictImage(ctx context.Context, accountID string, cutoff time.Time, remove ImageRemover) (bool, error) {
	return s.sweepImage(ctx, accountID, cutoff, remove)
}

func (s *Store) sweepImage(ctx context.Context, accountID string, cutoff time.Time, remove ImageRemover) (bool, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("begin image sweep: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	row, err := s.q.IdleAgentImage(ctx, tx, sqlc.IdleAgentImageParams{AccountID: optText(accountID), UnusedSince: pgtype.Timestamptz{Time: cutoff, Valid: true},
		RollbackGenerations: int32(api.SnapshotRollbackRetentionDeployments)})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("find idle agent image: %w", err)
	}
	if err := remove(ctx, row.AccountID, row.AppID); err != nil {
		return false, fmt.Errorf("remove agent image: %w", err)
	}
	if err := s.q.DeleteAgentImage(ctx, tx, sqlc.DeleteAgentImageParams{AccountID: row.AccountID, Digest: row.Digest}); err != nil {
		return false, fmt.Errorf("delete agent image: %w", err)
	}
	return true, tx.Commit(ctx)
}
