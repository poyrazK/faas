package state

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// SandboxDedicatedEgressAssignment is one span during which a dedicated
// sandbox egress address belonged to an account (ADR-20261220090000 §6).
// ReleasedAt is zero while the address is still assigned.
type SandboxDedicatedEgressAssignment struct {
	IP         netip.Addr
	AccountID  string
	AssignedAt time.Time
	ReleasedAt time.Time
}

// SandboxDedicatedEgressBillingPeriod is one closed UTC month of an
// account's dedicated sandbox egress addresses.
type SandboxDedicatedEgressBillingPeriod struct {
	AccountID     string
	PeriodStart   time.Time
	PeriodEnd     time.Time
	AddressDays   int32
	CentsPerMonth int64
	AmountCents   int64
	FinalizedAt   time.Time
}

// SandboxDedicatedEgressBillingStore is the month-close surface of the
// assignment log, which a trigger on static_egress_addresses keeps.
type SandboxDedicatedEgressBillingStore interface {
	SandboxDedicatedEgressAssignments(ctx context.Context, from, to time.Time) ([]SandboxDedicatedEgressAssignment, error)
	// OldestSandboxDedicatedEgressAssignment reports false when no address
	// was ever assigned.
	OldestSandboxDedicatedEgressAssignment(ctx context.Context) (time.Time, bool, error)
	SandboxDedicatedEgressBillingPeriod(ctx context.Context, accountID string, periodStart time.Time) (SandboxDedicatedEgressBillingPeriod, bool, error)
	// RecordSandboxDedicatedEgressBillingPeriod returns the stored record; a
	// month already closed is kept as it is.
	RecordSandboxDedicatedEgressBillingPeriod(ctx context.Context, p SandboxDedicatedEgressBillingPeriod) (SandboxDedicatedEgressBillingPeriod, error)
}

func (s *PgStore) SandboxDedicatedEgressAssignments(ctx context.Context, from, to time.Time) ([]SandboxDedicatedEgressAssignment, error) {
	rows, err := sqlc.New().ListSandboxDedicatedEgressAssignments(ctx, s.pool, sqlc.ListSandboxDedicatedEgressAssignmentsParams{
		PeriodStart: pgTime(from), PeriodEnd: pgTime(to)})
	if err != nil {
		return nil, fmt.Errorf("state: list sandbox dedicated egress assignments: %w", err)
	}
	out := make([]SandboxDedicatedEgressAssignment, 0, len(rows))
	for _, r := range rows {
		a := SandboxDedicatedEgressAssignment{IP: r.Ip, AccountID: r.AccountID, AssignedAt: r.AssignedAt.Time.UTC()}
		if r.ReleasedAt.Valid {
			a.ReleasedAt = r.ReleasedAt.Time.UTC()
		}
		out = append(out, a)
	}
	return out, nil
}

func (s *PgStore) OldestSandboxDedicatedEgressAssignment(ctx context.Context) (time.Time, bool, error) {
	at, err := sqlc.New().OldestSandboxDedicatedEgressAssignment(ctx, s.pool)
	if errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, false, nil
	}
	if err != nil {
		return time.Time{}, false, fmt.Errorf("state: oldest sandbox dedicated egress assignment: %w", err)
	}
	return at.Time.UTC(), true, nil
}

func (s *PgStore) SandboxDedicatedEgressBillingPeriod(ctx context.Context, accountID string, periodStart time.Time) (SandboxDedicatedEgressBillingPeriod, bool, error) {
	account, err := parsePgUUID(accountID)
	if err != nil {
		return SandboxDedicatedEgressBillingPeriod{}, false, err
	}
	r, err := sqlc.New().GetSandboxDedicatedEgressBillingPeriod(ctx, s.pool, sqlc.GetSandboxDedicatedEgressBillingPeriodParams{
		AccountID: account, PeriodStart: pgTime(periodStart)})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxDedicatedEgressBillingPeriod{}, false, nil
	}
	if err != nil {
		return SandboxDedicatedEgressBillingPeriod{}, false, fmt.Errorf("state: read sandbox dedicated egress billing period: %w", err)
	}
	start := periodStart.UTC()
	return SandboxDedicatedEgressBillingPeriod{AccountID: accountID, PeriodStart: start, PeriodEnd: start.AddDate(0, 1, 0),
		AddressDays: r.AddressDays, CentsPerMonth: r.CentsPerMonth, AmountCents: r.AmountCents,
		FinalizedAt: r.FinalizedAt.Time.UTC()}, true, nil
}

func (s *PgStore) RecordSandboxDedicatedEgressBillingPeriod(ctx context.Context, p SandboxDedicatedEgressBillingPeriod) (SandboxDedicatedEgressBillingPeriod, error) {
	account, err := parsePgUUID(p.AccountID)
	if err != nil {
		return SandboxDedicatedEgressBillingPeriod{}, err
	}
	if err := sqlc.New().InsertSandboxDedicatedEgressBillingPeriod(ctx, s.pool, sqlc.InsertSandboxDedicatedEgressBillingPeriodParams{
		AccountID: account, PeriodStart: pgTime(p.PeriodStart), PeriodEnd: pgTime(p.PeriodEnd),
		AddressDays: p.AddressDays, CentsPerMonth: p.CentsPerMonth, AmountCents: p.AmountCents}); err != nil {
		return SandboxDedicatedEgressBillingPeriod{}, fmt.Errorf("state: record sandbox dedicated egress billing period: %w", err)
	}
	got, ok, err := s.SandboxDedicatedEgressBillingPeriod(ctx, p.AccountID, p.PeriodStart)
	if err != nil {
		return SandboxDedicatedEgressBillingPeriod{}, err
	}
	if !ok {
		return SandboxDedicatedEgressBillingPeriod{}, errors.New("state: record sandbox dedicated egress billing period: row missing after insert")
	}
	return got, nil
}

// --- MemStore ---------------------------------------------------------

// recordSandboxDedicatedAssignmentLocked does what the
// static_egress_addresses trigger does in Postgres: it closes the open
// assignment of an address that stops being an account's dedicated sandbox
// address and opens one when it becomes one.
func (m *MemStore) recordSandboxDedicatedAssignmentLocked(old, cur *StaticEgressAddress) {
	dedicated := func(a *StaticEgressAddress) bool {
		return a != nil && a.Kind == StaticEgressKindSandboxDedicated && a.AccountID != ""
	}
	was, is := dedicated(old), dedicated(cur)
	if was && is && old.IP == cur.IP && old.AccountID == cur.AccountID {
		return
	}
	now := time.Now().UTC()
	if was {
		for i := range m.sandboxDedicatedAssignments {
			a := &m.sandboxDedicatedAssignments[i]
			if a.IP == old.IP && a.ReleasedAt.IsZero() {
				a.ReleasedAt = now
			}
		}
	}
	if is {
		m.sandboxDedicatedAssignments = append(m.sandboxDedicatedAssignments,
			SandboxDedicatedEgressAssignment{IP: cur.IP, AccountID: cur.AccountID, AssignedAt: now})
	}
}

// SetSandboxDedicatedEgressAssignmentsForTest replaces the Mem assignment
// log, so tests can place spans in the past.
func (m *MemStore) SetSandboxDedicatedEgressAssignmentsForTest(rows []SandboxDedicatedEgressAssignment) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sandboxDedicatedAssignments = slices.Clone(rows)
}

func (m *MemStore) SandboxDedicatedEgressAssignments(ctx context.Context, from, to time.Time) ([]SandboxDedicatedEgressAssignment, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []SandboxDedicatedEgressAssignment{}
	for _, a := range m.sandboxDedicatedAssignments {
		if a.AssignedAt.Before(to) && (a.ReleasedAt.IsZero() || a.ReleasedAt.After(from)) {
			out = append(out, a)
		}
	}
	slices.SortFunc(out, func(a, b SandboxDedicatedEgressAssignment) int {
		return cmp.Or(cmp.Compare(a.AccountID, b.AccountID), a.IP.Compare(b.IP), a.AssignedAt.Compare(b.AssignedAt))
	})
	return out, nil
}

func (m *MemStore) OldestSandboxDedicatedEgressAssignment(ctx context.Context) (time.Time, bool, error) {
	if err := ctx.Err(); err != nil {
		return time.Time{}, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var oldest time.Time
	for _, a := range m.sandboxDedicatedAssignments {
		if oldest.IsZero() || a.AssignedAt.Before(oldest) {
			oldest = a.AssignedAt
		}
	}
	return oldest, !oldest.IsZero(), nil
}

type sandboxDedicatedPeriodKey struct {
	account string
	start   time.Time
}

func (m *MemStore) SandboxDedicatedEgressBillingPeriod(ctx context.Context, accountID string, periodStart time.Time) (SandboxDedicatedEgressBillingPeriod, bool, error) {
	if err := ctx.Err(); err != nil {
		return SandboxDedicatedEgressBillingPeriod{}, false, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.sandboxDedicatedPeriods[sandboxDedicatedPeriodKey{accountID, periodStart.UTC()}]
	return p, ok, nil
}

func (m *MemStore) RecordSandboxDedicatedEgressBillingPeriod(ctx context.Context, p SandboxDedicatedEgressBillingPeriod) (SandboxDedicatedEgressBillingPeriod, error) {
	if err := ctx.Err(); err != nil {
		return SandboxDedicatedEgressBillingPeriod{}, err
	}
	start := p.PeriodStart.UTC()
	if !start.Equal(time.Date(start.Year(), start.Month(), 1, 0, 0, 0, 0, time.UTC)) || !p.PeriodEnd.UTC().Equal(start.AddDate(0, 1, 0)) {
		return SandboxDedicatedEgressBillingPeriod{}, fmt.Errorf("state: sandbox dedicated egress period %s is not one UTC month", start)
	}
	if p.AddressDays < 0 || p.CentsPerMonth < 0 || p.AmountCents < 0 {
		return SandboxDedicatedEgressBillingPeriod{}, errors.New("state: sandbox dedicated egress period has a negative value")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	key := sandboxDedicatedPeriodKey{p.AccountID, start}
	if got, ok := m.sandboxDedicatedPeriods[key]; ok {
		return got, nil
	}
	if m.sandboxDedicatedPeriods == nil {
		m.sandboxDedicatedPeriods = map[sandboxDedicatedPeriodKey]SandboxDedicatedEgressBillingPeriod{}
	}
	p.PeriodStart, p.PeriodEnd, p.FinalizedAt = start, p.PeriodEnd.UTC(), time.Now().UTC()
	m.sandboxDedicatedPeriods[key] = p
	return p, nil
}
