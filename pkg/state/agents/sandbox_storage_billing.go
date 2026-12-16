package agents

// Sandbox storage month close (ADR-20261122132055 §8 amendment 2): apid
// reads the metered hours agentd records and closes each UTC month into one
// immutable record per account. agentd stays the only writer of the hours.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// SandboxStorageBillingPeriod is one account's closed month of sandbox
// storage, with the rate and the allowance it was priced with.
type SandboxStorageBillingPeriod struct {
	AccountID             string
	PeriodStart           time.Time
	PeriodEnd             time.Time
	StoredByteHours       int64
	IncludedByteHours     int64
	MillicentsPerGiBMonth int64
	StorageMillicents     int64
	FinalizedAt           time.Time
}

func pgTime(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t.UTC(), Valid: true} }

// SandboxStorageBilledAccounts lists the accounts with metered sandbox
// storage in [from, to).
func (s *Store) SandboxStorageBilledAccounts(ctx context.Context, from, to time.Time) ([]string, error) {
	ids, err := s.q.SandboxStorageBilledAccounts(ctx, s.pool, sqlc.SandboxStorageBilledAccountsParams{
		FromHour: pgTime(from), ToHour: pgTime(to)})
	if err != nil {
		return nil, fmt.Errorf("list sandbox storage billed accounts: %w", err)
	}
	return ids, nil
}

// SandboxStorageByteHours sums an account's stored byte-hours in [from, to).
func (s *Store) SandboxStorageByteHours(ctx context.Context, accountID string, from, to time.Time) (int64, error) {
	n, err := s.q.SandboxStorageByteHours(ctx, s.pool, sqlc.SandboxStorageByteHoursParams{AccountID: accountID,
		FromHour: pgTime(from), ToHour: pgTime(to)})
	if err != nil {
		return 0, fmt.Errorf("sum sandbox storage byte-hours: %w", err)
	}
	return n, nil
}

// SandboxStorageUnclosedMonths lists, oldest first, the UTC months before
// `before` in which some account has metered sandbox storage and no closed
// record.
func (s *Store) SandboxStorageUnclosedMonths(ctx context.Context, before time.Time) ([]time.Time, error) {
	rows, err := s.q.SandboxStorageUnclosedMonths(ctx, s.pool, pgTime(before))
	if err != nil {
		return nil, fmt.Errorf("list unclosed sandbox storage months: %w", err)
	}
	months := make([]time.Time, 0, len(rows))
	for _, r := range rows {
		months = append(months, r.Time.UTC())
	}
	return months, nil
}

// SandboxStorageUndeliveredPeriods lists the closed months from `from` on
// whose month-close step has not been delivered under provider and mode,
// oldest first.
func (s *Store) SandboxStorageUndeliveredPeriods(ctx context.Context, provider, mode string, from time.Time) ([]SandboxStorageBillingPeriod, error) {
	rows, err := s.q.SandboxStorageUndeliveredPeriods(ctx, s.pool, sqlc.SandboxStorageUndeliveredPeriodsParams{
		FromPeriod: pgTime(from), Provider: provider, Mode: mode})
	if err != nil {
		return nil, fmt.Errorf("list undelivered sandbox storage periods: %w", err)
	}
	out := make([]SandboxStorageBillingPeriod, 0, len(rows))
	for _, r := range rows {
		start := r.PeriodStart.Time.UTC()
		out = append(out, SandboxStorageBillingPeriod{AccountID: r.AccountID, PeriodStart: start, PeriodEnd: start.AddDate(0, 1, 0),
			StoredByteHours: r.StoredByteHours, IncludedByteHours: r.IncludedByteHours,
			MillicentsPerGiBMonth: r.MillicentsPerGibMonth, StorageMillicents: r.StorageMillicents,
			FinalizedAt: r.FinalizedAt.Time.UTC()})
	}
	return out, nil
}

// SandboxStorageBillingPeriod returns the account's closed month starting
// at periodStart, and false when it is not closed yet.
func (s *Store) SandboxStorageBillingPeriod(ctx context.Context, accountID string, periodStart time.Time) (SandboxStorageBillingPeriod, bool, error) {
	r, err := s.q.GetSandboxStorageBillingPeriod(ctx, s.pool, sqlc.GetSandboxStorageBillingPeriodParams{
		AccountID: accountID, PeriodStart: pgTime(periodStart)})
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxStorageBillingPeriod{}, false, nil
	}
	if err != nil {
		return SandboxStorageBillingPeriod{}, false, fmt.Errorf("read sandbox storage billing period: %w", err)
	}
	return SandboxStorageBillingPeriod{AccountID: accountID, PeriodStart: periodStart.UTC(),
		PeriodEnd: periodStart.UTC().AddDate(0, 1, 0), StoredByteHours: r.StoredByteHours,
		IncludedByteHours: r.IncludedByteHours, MillicentsPerGiBMonth: r.MillicentsPerGibMonth,
		StorageMillicents: r.StorageMillicents, FinalizedAt: r.FinalizedAt.Time.UTC()}, true, nil
}

// RecordSandboxStorageBillingPeriod closes a month and returns the stored
// record. A month already closed (by another apid replica) is kept as it
// is and returned.
func (s *Store) RecordSandboxStorageBillingPeriod(ctx context.Context, p SandboxStorageBillingPeriod) (SandboxStorageBillingPeriod, error) {
	if err := s.q.InsertSandboxStorageBillingPeriod(ctx, s.pool, sqlc.InsertSandboxStorageBillingPeriodParams{
		AccountID: p.AccountID, PeriodStart: pgTime(p.PeriodStart), PeriodEnd: pgTime(p.PeriodEnd),
		StoredByteHours: p.StoredByteHours, IncludedByteHours: p.IncludedByteHours,
		MillicentsPerGibMonth: p.MillicentsPerGiBMonth, StorageMillicents: p.StorageMillicents}); err != nil {
		return SandboxStorageBillingPeriod{}, fmt.Errorf("record sandbox storage billing period: %w", err)
	}
	got, ok, err := s.SandboxStorageBillingPeriod(ctx, p.AccountID, p.PeriodStart)
	if err != nil {
		return SandboxStorageBillingPeriod{}, err
	}
	if !ok {
		return SandboxStorageBillingPeriod{}, errors.New("record sandbox storage billing period: row missing after insert")
	}
	return got, nil
}
