package state

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	envsql "github.com/onebox-faas/faas/pkg/state/envchanges/sqlc"
)

// newHeldRollback stamps the stored fields of a held rollback about to be
// inserted.
func newHeldRollback(c EnvironmentChange, now time.Time) (EnvironmentChange, error) {
	if err := validateEnvironmentChange(c); err != nil {
		return EnvironmentChange{}, err
	}
	if _, err := uuid.Parse(c.RollbackDeploymentID); err != nil {
		return EnvironmentChange{}, ErrInvalidArgument
	}
	target := c.RollbackDeploymentID
	c = newHeldChange(c, "", now)
	c.Kind, c.RollbackDeploymentID = EnvironmentChangeRollback, target
	if !c.ExpiresAt.After(now) {
		return EnvironmentChange{}, ErrInvalidArgument
	}
	return c, nil
}

// HoldRollback records a pending rollback, superseding the app's older
// pending rollback in the same environment. Two holds made at once cannot
// see each other's pending row, so the later insert meets the one-pending
// index; it is tried once more, when it supersedes the other.
func (s *PgStore) HoldRollback(ctx context.Context, change EnvironmentChange) (DeploymentHoldResult, error) {
	out, err := s.holdRollbackOnce(ctx, change)
	if isUniqueViolation(err) {
		out, err = s.holdRollbackOnce(ctx, change)
	}
	return out, err
}

func (s *PgStore) holdRollbackOnce(ctx context.Context, change EnvironmentChange) (DeploymentHoldResult, error) {
	now := time.Now().UTC()
	c, err := newHeldRollback(change, now)
	if err != nil {
		return DeploymentHoldResult{}, err
	}
	var out DeploymentHoldResult
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := envsql.New()
		superseded, err := q.SupersedePendingRollbacks(ctx, tx, envsql.SupersedePendingRollbacksParams{
			Now: pgTime(now), AppID: mustPgUUID(c.AppID), EnvironmentID: mustPgUUID(c.EnvironmentID),
		})
		if err != nil {
			return fmt.Errorf("state: supersede held rollbacks: %w", err)
		}
		row, err := q.InsertChange(ctx, tx, envsql.InsertChangeParams{
			ID: mustPgUUID(c.ID), AccountID: mustPgUUID(c.AccountID), ProjectID: mustPgUUID(c.ProjectID),
			EnvironmentID: mustPgUUID(c.EnvironmentID), Kind: string(c.Kind), AppID: mustPgUUID(c.AppID),
			RollbackDeploymentID: mustPgUUID(c.RollbackDeploymentID), Summary: c.Summary,
			RequestedByAccountID: pgUUIDOrNull(c.RequestedByAccountID), RequestedByPrincipal: c.RequestedByPrincipal,
			ExpiresAt: pgTime(c.ExpiresAt), CreatedAt: pgTime(now),
		})
		if err != nil {
			return fmt.Errorf("state: record held rollback: %w", err)
		}
		out = DeploymentHoldResult{Created: environmentChangeFromRow(row), Superseded: pgUUIDStrings(superseded)}
		return nil
	})
	if err != nil {
		return DeploymentHoldResult{}, err
	}
	return out, nil
}

// ApprovedRollback returns the latest approved rollback of an app in an
// environment to one release.
func (s *PgStore) ApprovedRollback(ctx context.Context, appID, environmentID, targetDeploymentID string) (EnvironmentChange, error) {
	for _, id := range []string{appID, environmentID, targetDeploymentID} {
		if _, err := uuid.Parse(id); err != nil {
			return EnvironmentChange{}, ErrNotFound
		}
	}
	row, err := envsql.New().ApprovedRollback(ctx, s.pool, envsql.ApprovedRollbackParams{
		AppID: mustPgUUID(appID), EnvironmentID: mustPgUUID(environmentID),
		RollbackDeploymentID: mustPgUUID(targetDeploymentID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return EnvironmentChange{}, ErrNotFound
	}
	if err != nil {
		return EnvironmentChange{}, fmt.Errorf("state: read approved rollback: %w", err)
	}
	return environmentChangeFromRow(row), nil
}

// HoldRollback mirrors PgStore.HoldRollback.
func (m *MemStore) HoldRollback(_ context.Context, change EnvironmentChange) (DeploymentHoldResult, error) {
	now := time.Now().UTC()
	c, err := newHeldRollback(change, now)
	if err != nil {
		return DeploymentHoldResult{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.environmentChanges == nil {
		m.environmentChanges = map[string]EnvironmentChange{}
	}
	var superseded []string
	for id, old := range m.environmentChanges {
		if old.AppID == c.AppID && old.EnvironmentID == c.EnvironmentID && old.Kind == EnvironmentChangeRollback &&
			old.State == EnvironmentChangePending {
			old.State, old.DecidedAt = EnvironmentChangeSuperseded, &now
			m.environmentChanges[id] = old
			superseded = append(superseded, id)
		}
	}
	slices.Sort(superseded)
	m.environmentChanges[c.ID] = c
	return DeploymentHoldResult{Created: cloneEnvironmentChange(c), Superseded: superseded}, nil
}

// ApprovedRollback mirrors PgStore.ApprovedRollback.
func (m *MemStore) ApprovedRollback(_ context.Context, appID, environmentID, targetDeploymentID string) (EnvironmentChange, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var best *EnvironmentChange
	for _, c := range m.environmentChanges {
		if c.Kind != EnvironmentChangeRollback || c.State != EnvironmentChangeApproved || c.AppID != appID ||
			c.EnvironmentID != environmentID || c.RollbackDeploymentID != targetDeploymentID || c.DecidedAt == nil {
			continue
		}
		if best == nil || c.DecidedAt.After(*best.DecidedAt) {
			cc := c
			best = &cc
		}
	}
	if best == nil {
		return EnvironmentChange{}, ErrNotFound
	}
	return cloneEnvironmentChange(*best), nil
}
