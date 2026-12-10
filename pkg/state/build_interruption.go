package state

import (
	"context"
	"fmt"
	"time"
)

// BuildInterruptionRecoveryStore commits the claim-fenced requeue and its
// customer notice together. An error must not leave a silent requeue behind.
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
	// Holding this lock also serializes log sequence allocation.
	var status DeploymentStatus
	if err := tx.QueryRow(ctx, `select status from deployments where id=$1 for no key update`, claim.DeploymentID).Scan(&status); err != nil {
		return mapErr(err)
	}
	if status != DeployPending && status != DeployBuilding {
		return ErrNotFound
	}
	tag, err := tx.Exec(ctx, `update builds set status='queued', started_at=null
		where id=$1 and deployment_id=$2 and status='running' and started_at=$3`, claim.ID, claim.DeploymentID, claim.StartedAt)
	if err != nil {
		return fmt.Errorf("state: requeue interrupted build: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return ErrNotFound
	}
	if _, err := tx.Exec(ctx, `insert into deployment_logs (deployment_id, stream, line) values ($1, 'build', $2)`, claim.DeploymentID, notice); err != nil {
		return fmt.Errorf("state: record interrupted build notice: %w", err)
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
	b.Status = BuildQueued
	b.StartedAt = time.Time{}
	m.putBuildLocked(claim.ID, b)
	m.appendDeploymentLogLocked(claim.DeploymentID, "build", notice)
	return nil
}
