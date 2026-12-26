package state

import (
	"context"
	"slices"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// AgentPlanMandate lets one agent key move its account to a higher plan, up
// to MaxPlan, without a person's approval (ADR-20261225143614 §2).
type AgentPlanMandate struct {
	KeyID     string
	MaxPlan   api.Plan
	ExpiresAt time.Time
	CreatedAt time.Time
	CreatedBy string
}

// Covers reports whether the mandate lets its key move from current to
// target at now: a live mandate, and an upgrade within its ceiling.
func (m AgentPlanMandate) Covers(current, target api.Plan, now time.Time) bool {
	return m.ExpiresAt.After(now) && current.IsUpgradeTo(target) &&
		(target == m.MaxPlan || target.IsUpgradeTo(m.MaxPlan))
}

// AgentPlanMandateStore keeps agent keys' plan mandates. apid is the only
// writer.
type AgentPlanMandateStore interface {
	// AgentPlanMandate returns the key's mandate, live or expired;
	// ErrNotFound when it has none.
	AgentPlanMandate(ctx context.Context, keyID string) (AgentPlanMandate, error)
	// SetAgentPlanMandate writes the key's mandate, replacing one it has.
	SetAgentPlanMandate(ctx context.Context, mandate AgentPlanMandate) (AgentPlanMandate, error)
	// DeleteAgentPlanMandate removes the key's mandate, if any.
	DeleteAgentPlanMandate(ctx context.Context, keyID string) error
	// ClearAgentPlanMandates removes every mandate of the account's keys and
	// returns how many there were.
	ClearAgentPlanMandates(ctx context.Context, accountID string) (int64, error)
}

func validAgentPlanMandate(m AgentPlanMandate, now time.Time) bool {
	return slices.Contains(api.AgentMandatePlans, m.MaxPlan) && m.ExpiresAt.After(now)
}

func agentPlanMandateFromRow(row sqlc.AgentPlanMandate) AgentPlanMandate {
	return AgentPlanMandate{KeyID: pgUUIDString(row.KeyID), MaxPlan: api.Plan(row.MaxPlan), ExpiresAt: row.ExpiresAt.Time,
		CreatedAt: row.CreatedAt.Time, CreatedBy: pgUUIDString(row.CreatedBy)}
}

func (s *PgStore) AgentPlanMandate(ctx context.Context, keyID string) (AgentPlanMandate, error) {
	row, err := sqlc.New().GetAgentPlanMandate(ctx, s.pool, mustPgUUID(keyID))
	if err != nil {
		return AgentPlanMandate{}, mapErr(err)
	}
	return agentPlanMandateFromRow(row), nil
}

func (s *PgStore) SetAgentPlanMandate(ctx context.Context, mandate AgentPlanMandate) (AgentPlanMandate, error) {
	if !validAgentPlanMandate(mandate, time.Now()) {
		return AgentPlanMandate{}, ErrConflict
	}
	var by pgtype.UUID
	if mandate.CreatedBy != "" {
		by = mustPgUUID(mandate.CreatedBy)
	}
	row, err := sqlc.New().UpsertAgentPlanMandate(ctx, s.pool, sqlc.UpsertAgentPlanMandateParams{
		KeyID: mustPgUUID(mandate.KeyID), MaxPlan: string(mandate.MaxPlan),
		ExpiresAt: pgtype.Timestamptz{Time: mandate.ExpiresAt, Valid: true}, CreatedBy: by,
	})
	if err != nil {
		return AgentPlanMandate{}, mapErr(err)
	}
	return agentPlanMandateFromRow(row), nil
}

func (s *PgStore) DeleteAgentPlanMandate(ctx context.Context, keyID string) error {
	return mapErr(sqlc.New().DeleteAgentPlanMandate(ctx, s.pool, mustPgUUID(keyID)))
}

func (s *PgStore) ClearAgentPlanMandates(ctx context.Context, accountID string) (int64, error) {
	n, err := sqlc.New().ClearAccountAgentPlanMandates(ctx, s.pool, mustPgUUID(accountID))
	return n, mapErr(err)
}

// --- MemStore ---------------------------------------------------------------

func (m *MemStore) AgentPlanMandate(_ context.Context, keyID string) (AgentPlanMandate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	mandate, ok := m.agentPlanMandates[keyID]
	if !ok || !m.hasKeyLocked(keyID) {
		return AgentPlanMandate{}, ErrNotFound
	}
	return mandate, nil
}

func (m *MemStore) SetAgentPlanMandate(_ context.Context, mandate AgentPlanMandate) (AgentPlanMandate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if !validAgentPlanMandate(mandate, now) {
		return AgentPlanMandate{}, ErrConflict
	}
	if !m.hasKeyLocked(mandate.KeyID) {
		return AgentPlanMandate{}, ErrNotFound
	}
	if m.agentPlanMandates == nil {
		m.agentPlanMandates = map[string]AgentPlanMandate{}
	}
	mandate.CreatedAt = now
	m.agentPlanMandates[mandate.KeyID] = mandate
	return mandate, nil
}

func (m *MemStore) DeleteAgentPlanMandate(_ context.Context, keyID string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.agentPlanMandates, keyID)
	return nil
}

func (m *MemStore) ClearAgentPlanMandates(_ context.Context, accountID string) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for _, key := range m.keys {
		if _, ok := m.agentPlanMandates[key.ID]; ok && key.AccountID == accountID {
			delete(m.agentPlanMandates, key.ID)
			n++
		}
	}
	return n, nil
}
