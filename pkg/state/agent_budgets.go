package state

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// AgentKeyBudget is the budget an agent key chose for itself
// (ADR-20261111114059). Set false means the plan's default; Unlimited means
// no budget of its own (the organization's ceiling still applies).
type AgentKeyBudget struct {
	Set          bool
	Unlimited    bool
	MonthlyCents int64
}

// AgentBudgetStore keeps agent keys' budgets and the committed cost each
// added in a UTC month. apid is the only writer.
type AgentBudgetStore interface {
	// AgentKeyBudget returns the key's own budget.
	AgentKeyBudget(ctx context.Context, keyID string) (AgentKeyBudget, error)
	// SetAgentKeyBudget writes the key's budget; a budget with Set false
	// returns the key to its plan's default.
	SetAgentKeyBudget(ctx context.Context, keyID string, budget AgentKeyBudget, updatedBy string) error
	// AgentBudgetSpent is the always-on cost the key's changes keep running
	// (cost-control review 2026-11-19, N10), which does not reset, plus the
	// measured sandbox use its sessions had in at's UTC month
	// (ADR-20261209153953 §3).
	AgentBudgetSpent(ctx context.Context, keyID string, at time.Time) (int64, error)
	// AddAgentBudgetSpend adds a signed change to the key's standing cost: a
	// change that lowers cost gives budget back, never below zero.
	AddAgentBudgetSpend(ctx context.Context, keyID string, at time.Time, millicents int64) error
	// ReserveAgentBudget adds millicents (> 0) only while the standing cost
	// and this month's sandbox use stay within limitMillicents, atomically, so concurrent requests
	// cannot both pass a check of the same total (N9). ok false means the
	// change is past the budget and nothing was added.
	ReserveAgentBudget(ctx context.Context, keyID string, millicents, limitMillicents int64) (ok bool, err error)
}

// AgentBudgetView is the budget that applies to an agent key
// (ADR-20261111114059) and where it comes from.
type AgentBudgetView struct {
	Own    AgentKeyBudget
	OrgMax *int64
	// Cents is the monthly budget when Limited.
	Cents   int64
	Source  string
	Limited bool
}

// AgentBudgetFor combines the key's own budget, its organization's ceiling
// and plan's default. A store without budgets limits nothing.
func AgentBudgetFor(ctx context.Context, store any, plan api.Plan, key APIKey) (AgentBudgetView, error) {
	budgets, ok := store.(AgentBudgetStore)
	if !ok {
		return AgentBudgetView{Source: api.AgentBudgetSourceUnlimited}, nil
	}
	own, err := budgets.AgentKeyBudget(ctx, key.ID)
	if err != nil {
		return AgentBudgetView{}, err
	}
	view := AgentBudgetView{Own: own}
	if policies, ok := store.(interface {
		OrgAgentPolicy(ctx context.Context, orgID string) (OrgAgentPolicy, error)
	}); ok && key.OrgID != "" {
		policy, err := policies.OrgAgentPolicy(ctx, key.OrgID)
		if err != nil {
			return AgentBudgetView{}, err
		}
		view.OrgMax = policy.MaxAgentBudgetCents
	}
	view.Cents, view.Source, view.Limited = api.EffectiveAgentBudget(plan, own.Set, own.Unlimited, own.MonthlyCents, view.OrgMax)
	return view, nil
}

// BudgetMonth is the first day of at's UTC month: the month spend counts in.
func BudgetMonth(at time.Time) time.Time { return budgetMonth(at) }

// budgetMonth is the first day of at's UTC month.
func budgetMonth(at time.Time) time.Time {
	at = at.UTC()
	return time.Date(at.Year(), at.Month(), 1, 0, 0, 0, 0, time.UTC)
}

func validAgentKeyBudget(b AgentKeyBudget) bool {
	return !b.Set || b.Unlimited || (b.MonthlyCents >= 0 && b.MonthlyCents <= api.MaxAgentBudgetCents)
}

func pgInt8Ptr(v *int64) pgtype.Int8 {
	if v == nil {
		return pgtype.Int8{}
	}
	return pgtype.Int8{Int64: *v, Valid: true}
}

func int8Ptr(v pgtype.Int8) *int64 {
	if !v.Valid {
		return nil
	}
	out := v.Int64
	return &out
}

// budgetCostParam stores a budget request's cost; other categories store
// none.
func budgetCostParam(request AgentApproval) pgtype.Int8 {
	return pgtype.Int8{Int64: request.BudgetCostMillicents, Valid: request.Category == api.AgentApprovalBudget}
}

func cloneInt64Ptr(v *int64) *int64 {
	if v == nil {
		return nil
	}
	out := *v
	return &out
}

func (s *PgStore) AgentKeyBudget(ctx context.Context, keyID string) (AgentKeyBudget, error) {
	cents, err := sqlc.New().GetAgentKeyBudget(ctx, s.pool, mustPgUUID(keyID))
	if err != nil {
		if err = mapErr(err); errors.Is(err, ErrNotFound) {
			return AgentKeyBudget{}, nil
		}
		return AgentKeyBudget{}, err
	}
	return AgentKeyBudget{Set: true, Unlimited: !cents.Valid, MonthlyCents: cents.Int64}, nil
}

func (s *PgStore) SetAgentKeyBudget(ctx context.Context, keyID string, budget AgentKeyBudget, updatedBy string) error {
	if !validAgentKeyBudget(budget) {
		return ErrConflict
	}
	q := sqlc.New()
	if !budget.Set {
		return mapErr(q.DeleteAgentKeyBudget(ctx, s.pool, mustPgUUID(keyID)))
	}
	var by pgtype.UUID
	if updatedBy != "" {
		by = mustPgUUID(updatedBy)
	}
	return mapErr(q.UpsertAgentKeyBudget(ctx, s.pool, sqlc.UpsertAgentKeyBudgetParams{
		KeyID: mustPgUUID(keyID), MonthlyCents: pgtype.Int8{Int64: budget.MonthlyCents, Valid: !budget.Unlimited}, UpdatedBy: by,
	}))
}

func (s *PgStore) AgentBudgetSpent(ctx context.Context, keyID string, at time.Time) (int64, error) {
	spent, err := sqlc.New().GetAgentBudgetStanding(ctx, s.pool, mustPgUUID(keyID))
	if err != nil {
		if err = mapErr(err); !errors.Is(err, ErrNotFound) {
			return 0, err
		}
		spent = 0
	}
	sandbox, err := s.agentSandboxSpend(ctx, keyID, at)
	if err != nil {
		return 0, err
	}
	return spent + sandbox, nil
}

// agentSandboxSpend is the key's measured sandbox use in at's UTC month
// (ADR-20261209153953 §3).
func (s *PgStore) agentSandboxSpend(ctx context.Context, keyID string, at time.Time) (int64, error) {
	spent, err := sqlc.New().GetAgentSandboxSpend(ctx, s.pool, sqlc.GetAgentSandboxSpendParams{
		KeyID: mustPgUUID(keyID), Month: pgtype.Date{Time: budgetMonth(at), Valid: true},
	})
	return spent, mapErr(err)
}

func (s *PgStore) AddAgentBudgetSpend(ctx context.Context, keyID string, _ time.Time, millicents int64) error {
	if millicents == 0 {
		return nil
	}
	return mapErr(sqlc.New().AdjustAgentBudgetStanding(ctx, s.pool, sqlc.AdjustAgentBudgetStandingParams{
		KeyID: mustPgUUID(keyID), Millicents: millicents,
	}))
}

func (s *PgStore) ReserveAgentBudget(ctx context.Context, keyID string, millicents, limitMillicents int64) (bool, error) {
	if millicents <= 0 {
		return true, nil
	}
	sandbox, err := s.agentSandboxSpend(ctx, keyID, time.Now())
	if err != nil {
		return false, err
	}
	rows, err := sqlc.New().ReserveAgentBudgetStanding(ctx, s.pool, sqlc.ReserveAgentBudgetStandingParams{
		KeyID: mustPgUUID(keyID), Millicents: millicents, LimitMillicents: limitMillicents - sandbox,
	})
	if err != nil {
		return false, mapErr(err)
	}
	return len(rows) == 1, nil
}

// --- MemStore ---------------------------------------------------------------

// agentBudgetSpendKey keys a MemStore agent key's standing cost.
type agentBudgetSpendKey struct {
	keyID string
}

func (m *MemStore) AgentKeyBudget(_ context.Context, keyID string) (AgentKeyBudget, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.agentKeyBudgets[keyID], nil
}

func (m *MemStore) SetAgentKeyBudget(_ context.Context, keyID string, budget AgentKeyBudget, _ string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !validAgentKeyBudget(budget) {
		return ErrConflict
	}
	if !m.hasKeyLocked(keyID) {
		return ErrNotFound
	}
	if !budget.Set {
		delete(m.agentKeyBudgets, keyID)
		return nil
	}
	if budget.Unlimited {
		budget.MonthlyCents = 0
	}
	if m.agentKeyBudgets == nil {
		m.agentKeyBudgets = map[string]AgentKeyBudget{}
	}
	m.agentKeyBudgets[keyID] = budget
	return nil
}

func (m *MemStore) AgentBudgetSpent(_ context.Context, keyID string, _ time.Time) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.agentBudgetSpend[agentBudgetSpendKey{keyID: keyID}], nil
}

func (m *MemStore) AddAgentBudgetSpend(_ context.Context, keyID string, _ time.Time, millicents int64) error {
	if millicents == 0 {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.hasKeyLocked(keyID) {
		return ErrNotFound
	}
	if m.agentBudgetSpend == nil {
		m.agentBudgetSpend = map[agentBudgetSpendKey]int64{}
	}
	k := agentBudgetSpendKey{keyID: keyID}
	m.agentBudgetSpend[k] = max(m.agentBudgetSpend[k]+millicents, 0)
	return nil
}

func (m *MemStore) ReserveAgentBudget(_ context.Context, keyID string, millicents, limitMillicents int64) (bool, error) {
	if millicents <= 0 {
		return true, nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.hasKeyLocked(keyID) {
		return false, ErrNotFound
	}
	k := agentBudgetSpendKey{keyID: keyID}
	if m.agentBudgetSpend[k]+millicents > limitMillicents {
		return false, nil
	}
	if m.agentBudgetSpend == nil {
		m.agentBudgetSpend = map[agentBudgetSpendKey]int64{}
	}
	m.agentBudgetSpend[k] += millicents
	return true, nil
}
