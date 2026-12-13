package sandboxes

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// StorageBillingCloseDelay is how long into a new month the previous one
// stays open: agentd fills hours it missed up to 24 back
// (ADR-20261122132055 §8 amendment 1), so a month closes only once its last
// hour can no longer be filled.
const StorageBillingCloseDelay = 25 * time.Hour

// StorageBillingStore is the agents store's month-close surface.
type StorageBillingStore interface {
	SandboxStorageBilledAccounts(ctx context.Context, from, to time.Time) ([]string, error)
	SandboxStorageByteHours(ctx context.Context, accountID string, from, to time.Time) (int64, error)
	SandboxStorageBillingPeriod(ctx context.Context, accountID string, periodStart time.Time) (agentstore.SandboxStorageBillingPeriod, bool, error)
	RecordSandboxStorageBillingPeriod(ctx context.Context, p agentstore.SandboxStorageBillingPeriod) (agentstore.SandboxStorageBillingPeriod, error)
}

// StorageBillingAccounts looks up an account's plan and, when the store
// keeps them, the month's plan changes.
type StorageBillingAccounts interface {
	AccountByID(ctx context.Context, id string) (state.Account, error)
}

// planHistory is the optional plan-change history of the month
// (ADR-20261030093512); without it the current plan holds all month.
type planHistory interface {
	ListFinancialPriceSnapshots(ctx context.Context, account string, start time.Time) ([]state.FinancialPriceSnapshot, error)
}

// StorageBilling closes each UTC month of paused sandbox storage into one
// immutable record per account (ADR-20261122132055 §8 amendment 2). It only
// records: nothing is sent to the billing provider yet.
type StorageBilling struct {
	Store    StorageBillingStore
	Accounts StorageBillingAccounts
	Log      *slog.Logger
	Now      func() time.Time
}

// ClosePeriod closes the month starting at periodStart for every account
// with metered storage in it and returns how many records it wrote or
// found. A month still open, or within StorageBillingCloseDelay of its end,
// is refused.
func (b *StorageBilling) ClosePeriod(ctx context.Context, periodStart, now time.Time) (int, error) {
	start := time.Date(periodStart.UTC().Year(), periodStart.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	if now.UTC().Before(end.Add(StorageBillingCloseDelay)) {
		return 0, fmt.Errorf("sandbox storage billing: %s is not ready to close", start.Format("2006-01"))
	}
	ids, err := b.Store.SandboxStorageBilledAccounts(ctx, start, end)
	if err != nil {
		return 0, err
	}
	closed := 0
	var failures []error
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return closed, err
		}
		ok, err := b.closeAccount(ctx, id, start, end)
		if err != nil {
			failures = append(failures, fmt.Errorf("account %s: %w", id, err))
			continue
		}
		if ok {
			closed++
		}
	}
	return closed, errors.Join(failures...)
}

// closeAccount closes one account's month; false means the account is gone.
func (b *StorageBilling) closeAccount(ctx context.Context, id string, start, end time.Time) (bool, error) {
	if _, ok, err := b.Store.SandboxStorageBillingPeriod(ctx, id, start); err != nil || ok {
		return ok, err
	}
	acct, err := b.Accounts.AccountByID(ctx, id)
	if errors.Is(err, state.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read account: %w", err)
	}
	var snapshots []state.FinancialPriceSnapshot
	if history, ok := b.Accounts.(planHistory); ok {
		if snapshots, err = history.ListFinancialPriceSnapshots(ctx, id, start); err != nil {
			return false, fmt.Errorf("read plan history: %w", err)
		}
	}
	included, err := billing.SandboxStorageMonthAllowance(state.MonthPlanSpans(acct.Plan, snapshots, start, end), start)
	if err != nil {
		return false, err
	}
	byteHours, err := b.Store.SandboxStorageByteHours(ctx, id, start, end)
	if err != nil {
		return false, err
	}
	rate := api.SandboxStorageMillicentsPerGiBMonth
	charge, err := billing.SandboxStorageCharge(byteHours, included, rate)
	if err != nil {
		return false, err
	}
	_, err = b.Store.RecordSandboxStorageBillingPeriod(ctx, agentstore.SandboxStorageBillingPeriod{AccountID: id,
		PeriodStart: start, PeriodEnd: end, StoredByteHours: byteHours, IncludedByteHours: included,
		MillicentsPerGiBMonth: rate, StorageMillicents: charge})
	return err == nil, err
}

// Run closes the previous month once it is ready, checking hourly, and
// retries a failed close on the next tick.
func (b *StorageBilling) Run(ctx context.Context) {
	var closed time.Time
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		now := b.Now().UTC()
		prev := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, -1, 0)
		if !prev.Equal(closed) && !now.Before(prev.AddDate(0, 1, 0).Add(StorageBillingCloseDelay)) {
			stepCtx, cancel := context.WithTimeout(ctx, api.ObjectStorageBillingStepTimeout)
			n, err := b.ClosePeriod(stepCtx, prev, now)
			cancel()
			if err != nil {
				if ctx.Err() == nil {
					b.Log.Warn("sandbox storage billing close failed", "period", prev.Format("2006-01"), "err", err)
				}
			} else {
				closed = prev
				b.Log.Info("sandbox storage billing period closed", "period", prev.Format("2006-01"), "accounts", n)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
