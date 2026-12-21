package state

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/google/uuid"
)

// PlatformTenantPlanChange is one change a tenant made to its own plan
// (ADR-20261219084814 §2). An upgrade or cancel is logged applied; a
// downgrade waits pending until EffectiveAt, the next UTC month, when an
// apid worker applies it. A tenant has at most one pending change.
type PlatformTenantPlanChange struct {
	ID          string
	AccountID   string
	TenantID    string
	PlanID      string
	Kind        string
	Via         string
	Status      string
	EffectiveAt time.Time
	ClaimedAt   *time.Time
	ResolvedAt  *time.Time
	CreatedAt   time.Time
}

// Plan change kinds, channels and states (ADR-20261219084814).
const (
	PlatformTenantPlanChangeUpgrade   = "upgrade"
	PlatformTenantPlanChangeDowngrade = "downgrade"
	PlatformTenantPlanChangeCancel    = "cancel"

	PlatformTenantPlanChangeViaAPI  = "api"
	PlatformTenantPlanChangeViaLink = "link"

	PlatformTenantPlanChangePending   = "pending"
	PlatformTenantPlanChangeApplied   = "applied"
	PlatformTenantPlanChangeCancelled = "cancelled"
)

// PlatformTenantPlanChangeStore keeps tenants' own plan changes.
type PlatformTenantPlanChangeStore interface {
	// CountPlatformTenantPlanChangesSince counts a tenant's changes made at
	// or after since.
	CountPlatformTenantPlanChangesSince(ctx context.Context, accountID, tenantID string, since time.Time) (int, error)
	// RecordPlatformTenantPlanChange cancels the tenant's pending change and
	// logs c: pending for a downgrade, applied otherwise.
	RecordPlatformTenantPlanChange(ctx context.Context, c PlatformTenantPlanChange) (PlatformTenantPlanChange, error)
	// PendingPlatformTenantPlanChange is ErrNotFound without one.
	PendingPlatformTenantPlanChange(ctx context.Context, accountID, tenantID string) (PlatformTenantPlanChange, error)
	// CancelPendingPlatformTenantPlanChange cancels the tenant's pending
	// change, if any.
	CancelPendingPlatformTenantPlanChange(ctx context.Context, accountID, tenantID string) error
	// ClaimDuePlatformTenantPlanChange leases one pending change due at now
	// whose lease is free or older than lease; ErrNotFound when none is.
	ClaimDuePlatformTenantPlanChange(ctx context.Context, now time.Time, lease time.Duration) (PlatformTenantPlanChange, error)
	// ResolvePlatformTenantPlanChange moves a pending change to applied or
	// cancelled; ErrNotFound when it is no longer pending.
	ResolvePlatformTenantPlanChange(ctx context.Context, id, status string) error
}

var (
	_ PlatformTenantPlanChangeStore = (*MemStore)(nil)
	_ PlatformTenantPlanChangeStore = (*PgStore)(nil)
)

func validatePlatformTenantPlanChange(c PlatformTenantPlanChange) error {
	if _, err := uuid.Parse(c.TenantID); err != nil {
		return fmt.Errorf("%w: tenant_id must be a UUID", ErrInvalidArgument)
	}
	switch c.Kind {
	case PlatformTenantPlanChangeUpgrade, PlatformTenantPlanChangeDowngrade, PlatformTenantPlanChangeCancel:
	default:
		return fmt.Errorf("%w: unknown plan change kind", ErrInvalidArgument)
	}
	if c.Via != PlatformTenantPlanChangeViaAPI && c.Via != PlatformTenantPlanChangeViaLink {
		return fmt.Errorf("%w: unknown plan change channel", ErrInvalidArgument)
	}
	if c.EffectiveAt.IsZero() {
		return fmt.Errorf("%w: a plan change needs effective_at", ErrInvalidArgument)
	}
	return nil
}

// --- MemStore ---

func (m *MemStore) CountPlatformTenantPlanChangesSince(_ context.Context, accountID, tenantID string, since time.Time) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for _, c := range m.platformTenantPlanChanges {
		if c.AccountID == accountID && c.TenantID == tenantID && !c.CreatedAt.Before(since) {
			n++
		}
	}
	return n, nil
}

func (m *MemStore) RecordPlatformTenantPlanChange(_ context.Context, c PlatformTenantPlanChange) (PlatformTenantPlanChange, error) {
	if err := validatePlatformTenantPlanChange(c); err != nil {
		return PlatformTenantPlanChange{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if t, ok := m.platformTenants[c.TenantID]; !ok || t.AccountID != c.AccountID {
		return PlatformTenantPlanChange{}, ErrNotFound
	}
	if p, ok := m.platformTenantPlans[c.PlanID]; !ok || p.AccountID != c.AccountID {
		return PlatformTenantPlanChange{}, ErrNotFound
	}
	now := time.Now().UTC()
	m.cancelPendingPlanChangeLocked(c.AccountID, c.TenantID, now)
	c.ID, c.CreatedAt, c.EffectiveAt, c.ClaimedAt = uuid.NewString(), now, c.EffectiveAt.UTC(), nil
	c.Status, c.ResolvedAt = PlatformTenantPlanChangeApplied, &now
	if c.Kind == PlatformTenantPlanChangeDowngrade {
		c.Status, c.ResolvedAt = PlatformTenantPlanChangePending, nil
	}
	m.platformTenantPlanChanges = append(m.platformTenantPlanChanges, c)
	return c, nil
}

func (m *MemStore) cancelPendingPlanChangeLocked(accountID, tenantID string, now time.Time) {
	for i, c := range m.platformTenantPlanChanges {
		if c.AccountID == accountID && c.TenantID == tenantID && c.Status == PlatformTenantPlanChangePending {
			resolved := now
			m.platformTenantPlanChanges[i].Status, m.platformTenantPlanChanges[i].ResolvedAt = PlatformTenantPlanChangeCancelled, &resolved
		}
	}
}

func (m *MemStore) PendingPlatformTenantPlanChange(_ context.Context, accountID, tenantID string) (PlatformTenantPlanChange, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, c := range m.platformTenantPlanChanges {
		if c.AccountID == accountID && c.TenantID == tenantID && c.Status == PlatformTenantPlanChangePending {
			return c, nil
		}
	}
	return PlatformTenantPlanChange{}, ErrNotFound
}

func (m *MemStore) CancelPendingPlatformTenantPlanChange(_ context.Context, accountID, tenantID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cancelPendingPlanChangeLocked(accountID, tenantID, time.Now().UTC())
	return nil
}

func (m *MemStore) ClaimDuePlatformTenantPlanChange(_ context.Context, now time.Time, lease time.Duration) (PlatformTenantPlanChange, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	idx := make([]int, 0, len(m.platformTenantPlanChanges))
	for i := range m.platformTenantPlanChanges {
		idx = append(idx, i)
	}
	sort.SliceStable(idx, func(a, b int) bool {
		return m.platformTenantPlanChanges[idx[a]].EffectiveAt.Before(m.platformTenantPlanChanges[idx[b]].EffectiveAt)
	})
	for _, i := range idx {
		c := &m.platformTenantPlanChanges[i]
		if c.Status != PlatformTenantPlanChangePending || c.EffectiveAt.After(now) ||
			(c.ClaimedAt != nil && c.ClaimedAt.After(now.Add(-lease))) {
			continue
		}
		claimed := now.UTC()
		c.ClaimedAt = &claimed
		return *c, nil
	}
	return PlatformTenantPlanChange{}, ErrNotFound
}

func (m *MemStore) ResolvePlatformTenantPlanChange(_ context.Context, id, status string) error {
	if status != PlatformTenantPlanChangeApplied && status != PlatformTenantPlanChangeCancelled {
		return errors.New("state: a plan change resolves to applied or cancelled")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, c := range m.platformTenantPlanChanges {
		if c.ID == id && c.Status == PlatformTenantPlanChangePending {
			now := time.Now().UTC()
			m.platformTenantPlanChanges[i].Status, m.platformTenantPlanChanges[i].ResolvedAt = status, &now
			return nil
		}
	}
	return ErrNotFound
}
