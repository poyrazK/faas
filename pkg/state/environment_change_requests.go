package state

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	envsql "github.com/onebox-faas/faas/pkg/state/envchanges/sqlc"
)

// requestFingerprintMax bounds a held request's fingerprint.
const requestFingerprintMax = 128

// newHeldRequest stamps the stored fields of a held request about to be
// inserted.
func newHeldRequest(c EnvironmentChange, now time.Time) (EnvironmentChange, error) {
	if !c.Kind.IsRequest() || c.RequestFingerprint == "" || len(c.RequestFingerprint) > requestFingerprintMax {
		return EnvironmentChange{}, ErrInvalidArgument
	}
	if _, err := uuid.Parse(c.RequestedByAccountID); err != nil {
		return EnvironmentChange{}, ErrInvalidArgument
	}
	if err := validateEnvironmentChange(c); err != nil {
		return EnvironmentChange{}, err
	}
	kind, fingerprint := c.Kind, c.RequestFingerprint
	c = newHeldChange(c, "", now)
	c.Kind, c.RequestFingerprint, c.RollbackDeploymentID, c.AppliedAt = kind, fingerprint, "", nil
	if !c.ExpiresAt.After(now) {
		return EnvironmentChange{}, ErrInvalidArgument
	}
	return c, nil
}

// HoldRequest records a pending held request.
func (s *PgStore) HoldRequest(ctx context.Context, change EnvironmentChange) (EnvironmentChange, error) {
	now := time.Now().UTC()
	c, err := newHeldRequest(change, now)
	if err != nil {
		return EnvironmentChange{}, err
	}
	row, err := envsql.New().InsertChange(ctx, s.pool, envsql.InsertChangeParams{
		ID: mustPgUUID(c.ID), AccountID: mustPgUUID(c.AccountID), ProjectID: mustPgUUID(c.ProjectID),
		EnvironmentID: mustPgUUID(c.EnvironmentID), Kind: string(c.Kind), AppID: pgUUIDOrNull(c.AppID),
		Summary: c.Summary, RequestedByAccountID: mustPgUUID(c.RequestedByAccountID),
		RequestedByPrincipal: c.RequestedByPrincipal, ExpiresAt: pgTime(c.ExpiresAt), CreatedAt: pgTime(now),
		RequestFingerprint: c.RequestFingerprint,
	})
	if err != nil {
		return EnvironmentChange{}, fmt.Errorf("state: record held request: %w", err)
	}
	return environmentChangeFromRow(row), nil
}

// LatestRequestChange returns the latest held request a requester made with
// fingerprint in an environment.
func (s *PgStore) LatestRequestChange(ctx context.Context, environmentID, requesterAccountID, fingerprint string) (EnvironmentChange, error) {
	if _, err := uuid.Parse(environmentID); err != nil || fingerprint == "" {
		return EnvironmentChange{}, ErrNotFound
	}
	if _, err := uuid.Parse(requesterAccountID); err != nil {
		return EnvironmentChange{}, ErrNotFound
	}
	row, err := envsql.New().LatestRequestChange(ctx, s.pool, envsql.LatestRequestChangeParams{
		EnvironmentID: mustPgUUID(environmentID), RequestedByAccountID: mustPgUUID(requesterAccountID),
		RequestFingerprint: fingerprint,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return EnvironmentChange{}, ErrNotFound
	}
	if err != nil {
		return EnvironmentChange{}, fmt.Errorf("state: read held request: %w", err)
	}
	return environmentChangeFromRow(row), nil
}

// UseApprovedChange marks an approved held request or rollback used.
func (s *PgStore) UseApprovedChange(ctx context.Context, id string, now time.Time) (EnvironmentChange, error) {
	if _, err := uuid.Parse(id); err != nil {
		return EnvironmentChange{}, ErrNotFound
	}
	row, err := envsql.New().UseApprovedChange(ctx, s.pool, envsql.UseApprovedChangeParams{Now: pgTime(now.UTC()), ID: mustPgUUID(id)})
	if errors.Is(err, pgx.ErrNoRows) {
		return EnvironmentChange{}, ErrEnvironmentChangeNotPending
	}
	if err != nil {
		return EnvironmentChange{}, fmt.Errorf("state: use held request: %w", err)
	}
	return environmentChangeFromRow(row), nil
}

// ReleaseApprovedChange gives back a use whose change did not apply.
func (s *PgStore) ReleaseApprovedChange(ctx context.Context, id string, appliedAt time.Time) error {
	if _, err := uuid.Parse(id); err != nil {
		return ErrNotFound
	}
	if _, err := envsql.New().ReleaseApprovedChange(ctx, s.pool, envsql.ReleaseApprovedChangeParams{ID: mustPgUUID(id), AppliedAt: pgTime(appliedAt.UTC())}); err != nil {
		return fmt.Errorf("state: give back held change approval: %w", err)
	}
	return nil
}

// HoldRequest mirrors PgStore.HoldRequest.
func (m *MemStore) HoldRequest(_ context.Context, change EnvironmentChange) (EnvironmentChange, error) {
	c, err := newHeldRequest(change, time.Now().UTC())
	if err != nil {
		return EnvironmentChange{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.environmentChanges == nil {
		m.environmentChanges = map[string]EnvironmentChange{}
	}
	m.environmentChanges[c.ID] = c
	return cloneEnvironmentChange(c), nil
}

// LatestRequestChange mirrors PgStore.LatestRequestChange.
func (m *MemStore) LatestRequestChange(_ context.Context, environmentID, requesterAccountID, fingerprint string) (EnvironmentChange, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var best *EnvironmentChange
	for _, c := range m.environmentChanges {
		if fingerprint == "" || c.RequestFingerprint != fingerprint || c.EnvironmentID != environmentID || c.RequestedByAccountID != requesterAccountID {
			continue
		}
		if best == nil || c.CreatedAt.After(best.CreatedAt) || (c.CreatedAt.Equal(best.CreatedAt) && strings.Compare(c.ID, best.ID) > 0) {
			cc := c
			best = &cc
		}
	}
	if best == nil {
		return EnvironmentChange{}, ErrNotFound
	}
	return cloneEnvironmentChange(*best), nil
}

// UseApprovedChange mirrors PgStore.UseApprovedChange.
func (m *MemStore) UseApprovedChange(_ context.Context, id string, now time.Time) (EnvironmentChange, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.environmentChanges[strings.ToLower(id)]
	if !ok {
		return EnvironmentChange{}, ErrNotFound
	}
	if c.State != EnvironmentChangeApproved || c.Kind == EnvironmentChangeDeploy || c.AppliedAt != nil {
		return EnvironmentChange{}, ErrEnvironmentChangeNotPending
	}
	t := now.UTC()
	c.AppliedAt = &t
	m.environmentChanges[c.ID] = c
	return cloneEnvironmentChange(c), nil
}

// ReleaseApprovedChange mirrors PgStore.ReleaseApprovedChange.
func (m *MemStore) ReleaseApprovedChange(_ context.Context, id string, appliedAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.environmentChanges[strings.ToLower(id)]
	if !ok || c.AppliedAt == nil || !c.AppliedAt.Equal(appliedAt.UTC()) {
		return nil
	}
	c.AppliedAt = nil
	m.environmentChanges[c.ID] = c
	return nil
}
