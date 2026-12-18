package state

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
)

// SandboxStorageBillingProgress is the paused sandbox storage charge
// delivered so far for one account's UTC month (ADR-20261122132055 §8
// amendment 2). apid delivers it in steps during the month and finishes it at
// month close, as object storage does (ADR-20261027093220): a step first
// reserves the most it can deliver as PendingMillicents, then fixes
// PendingMillicents to its priced delta, publishes it, and adds it to
// DeliveredMillicents. meterd reserves live delivered and pending millicents
// under the account's overage cap.
type SandboxStorageBillingProgress struct {
	Provider            string
	AccountID           string
	PeriodStart         time.Time
	Mode                string
	DeliveredMillicents int64
	PendingMillicents   int64
	// PendingFixed marks a pending step whose delta is final and may already
	// be published; it is completed, never recomputed.
	PendingFixed bool
	// Closed marks the month-close step done; the month takes no more steps.
	Closed bool
	// Version increments on every write; zero means no row yet.
	Version   int64
	UpdatedAt time.Time
}

// SandboxStorageBillingProgressStore persists progress rows. Every write is a
// compare-and-set on Version, so concurrent apids never deliver one step twice.
type SandboxStorageBillingProgressStore interface {
	// GetSandboxStorageBillingProgress returns ErrNotFound when the month has
	// no row in that mode yet.
	GetSandboxStorageBillingProgress(ctx context.Context, provider, accountID string, periodStart time.Time, mode string) (SandboxStorageBillingProgress, error)
	// SaveSandboxStorageBillingProgress writes p if the stored row is still at
	// p.Version (zero inserts) and returns it at the next version. A lost race
	// returns ErrConflict.
	SaveSandboxStorageBillingProgress(ctx context.Context, p SandboxStorageBillingProgress) (SandboxStorageBillingProgress, error)
	SandboxStorageLiveChargeStore
}

// SandboxStorageLiveChargeStore reads the live sandbox storage charge the
// overage cap counts: delivered for the UTC month of periodStart, and pending
// in a step apid has not finished. The cap reserves both; only delivered
// counts as billed. A store without the ledger reports none.
type SandboxStorageLiveChargeStore interface {
	LiveSandboxStorageMillicents(ctx context.Context, accountID string, periodStart time.Time) (delivered, pending int64, err error)
}

func (p SandboxStorageBillingProgress) valid() bool {
	if p.Provider == "" || p.AccountID == "" || p.PeriodStart.IsZero() ||
		!p.PeriodStart.Equal(ObjectStoragePeriod(p.PeriodStart)) || p.Version < 0 ||
		p.DeliveredMillicents < 0 || p.PendingMillicents < 0 ||
		p.DeliveredMillicents > api.MaxObjectStoragePolicyValue-p.PendingMillicents ||
		p.PendingFixed && p.PendingMillicents == 0 || p.Closed && p.PendingMillicents > 0 {
		return false
	}
	return p.Mode == ObjectStorageDeliveryShadow || p.Mode == ObjectStorageDeliveryLive
}

func validateSandboxStorageBillingProgress(p SandboxStorageBillingProgress) (SandboxStorageBillingProgress, error) {
	p.PeriodStart = ObjectStoragePeriod(p.PeriodStart)
	if !p.valid() {
		return SandboxStorageBillingProgress{}, errors.New("state: invalid sandbox storage billing progress")
	}
	return p, nil
}

func (s *PgStore) GetSandboxStorageBillingProgress(ctx context.Context, provider, accountID string, periodStart time.Time, mode string) (SandboxStorageBillingProgress, error) {
	p := SandboxStorageBillingProgress{Provider: provider, AccountID: accountID, PeriodStart: ObjectStoragePeriod(periodStart), Mode: mode}
	err := s.pool.QueryRow(ctx, `
		select delivered_millicents, pending_millicents, pending_fixed, closed_at is not null, version, updated_at
		  from sandbox_storage_billing_progress
		 where provider = $1 and account_id = $2 and period_start = $3 and mode = $4`,
		provider, accountID, p.PeriodStart, mode).
		Scan(&p.DeliveredMillicents, &p.PendingMillicents, &p.PendingFixed, &p.Closed, &p.Version, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxStorageBillingProgress{}, ErrNotFound
	}
	if err != nil {
		return SandboxStorageBillingProgress{}, fmt.Errorf("state: read sandbox storage billing progress: %w", mapErr(err))
	}
	return p, nil
}

func (s *PgStore) SaveSandboxStorageBillingProgress(ctx context.Context, p SandboxStorageBillingProgress) (SandboxStorageBillingProgress, error) {
	p, err := validateSandboxStorageBillingProgress(p)
	if err != nil {
		return SandboxStorageBillingProgress{}, err
	}
	var row pgx.Row
	if p.Version == 0 {
		row = s.pool.QueryRow(ctx, `
			insert into sandbox_storage_billing_progress
			       (provider, account_id, period_start, mode, delivered_millicents, pending_millicents, pending_fixed,
			        closed_at, version)
			values ($1, $2, $3, $4, $5, $6, $7, case when $8::boolean then now() end, 1)
			on conflict (provider, account_id, period_start, mode) do nothing
			returning version, updated_at`,
			p.Provider, p.AccountID, p.PeriodStart, p.Mode, p.DeliveredMillicents, p.PendingMillicents, p.PendingFixed, p.Closed)
	} else {
		// Delivered millicents were billed and a closed month stays closed; a
		// write may never lower either.
		row = s.pool.QueryRow(ctx, `
			update sandbox_storage_billing_progress
			   set delivered_millicents = $5, pending_millicents = $6, pending_fixed = $7,
			       closed_at = case when $8::boolean then coalesce(closed_at, now()) end,
			       version = version + 1, updated_at = now()
			 where provider = $1 and account_id = $2 and period_start = $3 and mode = $4
			   and version = $9 and delivered_millicents <= $5 and (closed_at is null or $8::boolean)
			returning version, updated_at`,
			p.Provider, p.AccountID, p.PeriodStart, p.Mode, p.DeliveredMillicents, p.PendingMillicents, p.PendingFixed, p.Closed, p.Version)
	}
	if err := row.Scan(&p.Version, &p.UpdatedAt); errors.Is(err, pgx.ErrNoRows) {
		return SandboxStorageBillingProgress{}, ErrConflict
	} else if err != nil {
		return SandboxStorageBillingProgress{}, fmt.Errorf("state: save sandbox storage billing progress: %w", mapErr(err))
	}
	return p, nil
}

func (s *PgStore) LiveSandboxStorageMillicents(ctx context.Context, accountID string, periodStart time.Time) (int64, int64, error) {
	var delivered, pending int64
	err := s.pool.QueryRow(ctx, `
		select coalesce(sum(delivered_millicents), 0)::bigint, coalesce(sum(pending_millicents), 0)::bigint
		  from sandbox_storage_billing_progress
		 where account_id = $1 and period_start = $2 and mode = 'live'`,
		accountID, ObjectStoragePeriod(periodStart)).Scan(&delivered, &pending)
	if err != nil {
		return 0, 0, fmt.Errorf("state: read live sandbox storage charge: %w", mapErr(err))
	}
	return delivered, pending, nil
}

func sandboxStorageBillingProgressKey(provider, accountID string, periodStart time.Time, mode string) string {
	return provider + "\x00" + accountID + "\x00" + ObjectStoragePeriod(periodStart).Format(time.RFC3339) + "\x00" + mode
}

func (m *MemStore) GetSandboxStorageBillingProgress(_ context.Context, provider, accountID string, periodStart time.Time, mode string) (SandboxStorageBillingProgress, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.sandboxStorageBillingProgress[sandboxStorageBillingProgressKey(provider, accountID, periodStart, mode)]
	if !ok {
		return SandboxStorageBillingProgress{}, ErrNotFound
	}
	return p, nil
}

func (m *MemStore) SaveSandboxStorageBillingProgress(_ context.Context, p SandboxStorageBillingProgress) (SandboxStorageBillingProgress, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, err := validateSandboxStorageBillingProgress(p)
	if err != nil {
		return SandboxStorageBillingProgress{}, err
	}
	key := sandboxStorageBillingProgressKey(p.Provider, p.AccountID, p.PeriodStart, p.Mode)
	stored, exists := m.sandboxStorageBillingProgress[key]
	if stored.Version != p.Version || exists != (p.Version != 0) ||
		p.DeliveredMillicents < stored.DeliveredMillicents || stored.Closed && !p.Closed {
		return SandboxStorageBillingProgress{}, ErrConflict
	}
	if m.sandboxStorageBillingProgress == nil {
		m.sandboxStorageBillingProgress = map[string]SandboxStorageBillingProgress{}
	}
	p.Version++
	p.UpdatedAt = m.clock().UTC()
	m.sandboxStorageBillingProgress[key] = p
	return p, nil
}

func (m *MemStore) LiveSandboxStorageMillicents(_ context.Context, accountID string, periodStart time.Time) (int64, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	periodStart = ObjectStoragePeriod(periodStart)
	var delivered, pending int64
	for _, p := range m.sandboxStorageBillingProgress {
		if p.AccountID == accountID && p.Mode == ObjectStorageDeliveryLive && p.PeriodStart.Equal(periodStart) {
			delivered = boundedObjectAdd(delivered, p.DeliveredMillicents)
			pending = boundedObjectAdd(pending, p.PendingMillicents)
		}
	}
	return delivered, pending, nil
}
