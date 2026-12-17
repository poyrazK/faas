package state

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// BuildInterruptionRecoveryStore commits the claim-fenced requeue and a
// durable notice receipt together, independently of deployment log writes.
type BuildInterruptionRecoveryStore interface {
	RequeueInterruptedBuild(ctx context.Context, claim Build, notice string) error
}

func (s *PgStore) RequeueInterruptedBuild(ctx context.Context, claim Build, notice string) error {
	if notice == "" {
		return ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Match cancellation and build completion: lock deployment before build.
	var status DeploymentStatus
	if err := tx.QueryRow(ctx, `select status from deployments where id=$1 for no key update`, claim.DeploymentID).Scan(&status); err != nil {
		return mapErr(err)
	}
	if status != DeployPending && status != DeployBuilding {
		return ErrNotFound
	}
	tag, err := tx.Exec(ctx, `update builds set status='queued', started_at=null, was_requeued = true, cache_status=null, cache_key_sha256=null
		where id=$1 and deployment_id=$2 and status='running' and started_at=$3`, claim.ID, claim.DeploymentID, claim.StartedAt)
	if err != nil {
		return fmt.Errorf("state: requeue interrupted build: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	// The internal event is a pending projection, not a user-published
	// event. It has no fanout; projection consumes it transactionally.
	if _, err := tx.Exec(ctx, `insert into events (actor, kind, subject, data)
		values ('builderd', $1, $2, jsonb_build_object('build_id', $3::text, 'notice', $4::text))`,
		buildInterruptionNoticeKind, claim.DeploymentID, claim.ID, notice); err != nil {
		return fmt.Errorf("state: record interrupted build receipt: %w", err)
	}
	return tx.Commit(ctx)
}

func (m *MemStore) RequeueInterruptedBuild(ctx context.Context, claim Build, notice string) error {
	if notice == "" {
		return ErrInvalidArgument
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	b, ok := m.builds[claim.ID]
	if !ok || b.Status != BuildRunning || b.DeploymentID != claim.DeploymentID || !b.StartedAt.Equal(claim.StartedAt) {
		return ErrNotFound
	}
	d, ok := m.deployments[claim.DeploymentID]
	if !ok || (d.Status != DeployPending && d.Status != DeployBuilding) {
		return ErrNotFound
	}
	b.requeue()
	m.putBuildLocked(claim.ID, b)
	m.appendDeploymentLogLocked(claim.DeploymentID, "build", notice)
	return nil
}

// Only builderd writes this kind; customer events use the fixed event.published
// kind. Deleting this internal receipt does not consume an audit or user event.
const buildInterruptionNoticeKind = "internal.build_interruption_notice_pending"
const buildInterruptionNoticeLimit = 32

// BuildInterruptionNoticeProjector materializes bounded durable receipts into
// normal build logs. An empty deployment ID drains across all deployments.
type BuildInterruptionNoticeProjector interface {
	ProjectBuildInterruptionNotices(ctx context.Context, deploymentID string) error
}

func (s *PgStore) ProjectBuildInterruptionNotices(ctx context.Context, deploymentID string) error {
	// Close the discovery cursor before opening transactions; a failed
	// projection cannot prevent attempts for other receipts in this batch.
	rows, err := s.pool.Query(ctx, `select id, subject::text from events
		where kind=$1 and actor='builderd' and subject is not null
		  and ($2::uuid is null or subject=$2::uuid)
		order by at, id limit $3`, buildInterruptionNoticeKind, optionalInterruptionDeployment(deploymentID), buildInterruptionNoticeLimit)
	if err != nil {
		return err
	}
	type pending struct {
		id           int64
		deploymentID string
	}
	var batch []pending
	for rows.Next() {
		var item pending
		if err := rows.Scan(&item.id, &item.deploymentID); err != nil {
			rows.Close()
			return err
		}
		batch = append(batch, item)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	var result error
	for _, item := range batch {
		if err := ctx.Err(); err != nil {
			return errors.Join(result, err)
		}
		result = errors.Join(result, s.projectBuildInterruptionNotice(ctx, item.deploymentID, item.id))
	}
	return result
}

func optionalInterruptionDeployment(deploymentID string) *string {
	if deploymentID == "" {
		return nil
	}
	return &deploymentID
}

func (s *PgStore) projectBuildInterruptionNotice(ctx context.Context, deploymentID string, eventID int64) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	// Match ordinary build-log writers. Allocate log sequence values only
	// after holding the deployment lock, so forward readers cannot skip one.
	var exists int
	lockErr := tx.QueryRow(ctx, `select 1 from deployments where id=$1 for no key update`, deploymentID).Scan(&exists)
	if lockErr != nil && !errors.Is(lockErr, pgx.ErrNoRows) {
		return lockErr
	}
	var notice string
	var occurredAt time.Time
	err = tx.QueryRow(ctx, `delete from events where id=$1 and kind=$2
		and actor='builderd' and subject=$3 returning data->>'notice', at`,
		eventID, buildInterruptionNoticeKind, deploymentID).Scan(&notice, &occurredAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // Another projector delivered it.
	}
	if err != nil {
		return err
	}
	if lockErr == nil {
		if _, err := tx.Exec(ctx, `insert into deployment_logs (deployment_id, stream, line, written_at)
			values ($1, 'build', $2, $3)`, deploymentID, notice, occurredAt); err != nil {
			return err // Rollback restores the pending receipt.
		}
	}
	// If the deployment was deleted, retire its orphan receipt.
	return tx.Commit(ctx)
}
