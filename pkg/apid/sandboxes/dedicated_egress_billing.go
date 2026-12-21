package sandboxes

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// DedicatedEgressBillingCloseDelay is how long into a new month the
// previous one stays open. The assignment log is written in the same
// transaction as the inventory, so this only absorbs clock skew between
// apid replicas and Postgres.
const DedicatedEgressBillingCloseDelay = time.Hour

// DedicatedEgressBilling closes each UTC month of dedicated sandbox egress
// addresses into one immutable record per account (ADR-20261220090000 §6):
// every UTC day an address was assigned to the account for any part of
// counts once, at SandboxDedicatedEgressCentsPerMonth divided by the days
// in that month. It only records; nothing is sent to the billing provider.
type DedicatedEgressBilling struct {
	Store state.SandboxDedicatedEgressBillingStore
	Log   *slog.Logger
	Now   func() time.Time

	mu            sync.Mutex
	closedThrough time.Time // the newest month every account was closed for
}

// DedicatedEgressCharge is the prorated charge for addressDays address-days
// in a month of daysInMonth days, rounded down to whole cents.
func DedicatedEgressCharge(addressDays, daysInMonth int, centsPerMonth int64) (int64, error) {
	if addressDays < 0 || daysInMonth < 28 || daysInMonth > 31 || centsPerMonth < 0 {
		return 0, fmt.Errorf("dedicated egress charge: bad input days=%d month=%d rate=%d", addressDays, daysInMonth, centsPerMonth)
	}
	return int64(addressDays) * centsPerMonth / int64(daysInMonth), nil
}

// dedicatedAddressDays counts, per account, the distinct (address, UTC day)
// pairs in [start, end) covered by an assignment. An address released and
// given back the same day counts that day once.
func dedicatedAddressDays(rows []state.SandboxDedicatedEgressAssignment, start, end time.Time) map[string]int {
	type key struct {
		account string
		ip      netip.Addr
		day     int
	}
	seen := map[key]bool{}
	out := map[string]int{}
	for _, a := range rows {
		from, to := a.AssignedAt.UTC(), a.ReleasedAt.UTC()
		if a.ReleasedAt.IsZero() || to.After(end) {
			to = end
		}
		if from.Before(start) {
			from = start
		}
		if !to.After(from) {
			continue
		}
		first := int(from.Sub(start) / (24 * time.Hour))
		last := int((to.Sub(start) - 1) / (24 * time.Hour)) // the day holding to's last instant
		for d := first; d <= last; d++ {
			k := key{a.AccountID, a.IP, d}
			if !seen[k] {
				seen[k] = true
				out[a.AccountID]++
			}
		}
	}
	return out
}

// ClosePeriod closes the month starting at periodStart for every account
// with a dedicated address in it and returns how many records it wrote or
// found. A month still open, or within the close delay of its end, is
// refused.
func (b *DedicatedEgressBilling) ClosePeriod(ctx context.Context, periodStart, now time.Time) (int, error) {
	start := time.Date(periodStart.UTC().Year(), periodStart.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	if now.UTC().Before(end.Add(DedicatedEgressBillingCloseDelay)) {
		return 0, fmt.Errorf("sandbox dedicated egress billing: %s is not ready to close", start.Format("2006-01"))
	}
	rows, err := b.Store.SandboxDedicatedEgressAssignments(ctx, start, end)
	if err != nil {
		return 0, err
	}
	daysInMonth := int(end.Sub(start) / (24 * time.Hour))
	rate := int64(api.SandboxDedicatedEgressCentsPerMonth)
	closed := 0
	var failures []error
	for account, days := range dedicatedAddressDays(rows, start, end) {
		if err := ctx.Err(); err != nil {
			return closed, err
		}
		if err := b.closeAccount(ctx, account, start, end, days, daysInMonth, rate); err != nil {
			failures = append(failures, fmt.Errorf("account %s: %w", account, err))
			continue
		}
		closed++
	}
	return closed, errors.Join(failures...)
}

func (b *DedicatedEgressBilling) closeAccount(ctx context.Context, account string, start, end time.Time, days, daysInMonth int, rate int64) error {
	if _, ok, err := b.Store.SandboxDedicatedEgressBillingPeriod(ctx, account, start); err != nil || ok {
		return err
	}
	amount, err := DedicatedEgressCharge(days, daysInMonth, rate)
	if err != nil {
		return err
	}
	_, err = b.Store.RecordSandboxDedicatedEgressBillingPeriod(ctx, state.SandboxDedicatedEgressBillingPeriod{
		AccountID: account, PeriodStart: start, PeriodEnd: end, AddressDays: int32(days),
		CentsPerMonth: rate, AmountCents: amount})
	return err
}

// readyDedicatedMonth is the newest month whose close delay has passed.
func readyDedicatedMonth(now time.Time) time.Time {
	thisMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	if now.Before(thisMonth.Add(DedicatedEgressBillingCloseDelay)) {
		return thisMonth.AddDate(0, -2, 0)
	}
	return thisMonth.AddDate(0, -1, 0)
}

// CloseDue closes every ready month not yet closed, oldest first, starting
// at the oldest assignment the first time, so a month missed while apid was
// down or the switch was off is caught up. Accounts already closed are not
// rewritten; a month with a failed account is retried on the next call.
func (b *DedicatedEgressBilling) CloseDue(ctx context.Context, now time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	now = now.UTC()
	ready := readyDedicatedMonth(now)
	if !b.closedThrough.IsZero() && !b.closedThrough.Before(ready) {
		return nil
	}
	month := b.closedThrough.AddDate(0, 1, 0)
	if b.closedThrough.IsZero() {
		oldest, ok, err := b.Store.OldestSandboxDedicatedEgressAssignment(ctx)
		if err != nil {
			return err
		}
		if !ok {
			b.closedThrough = ready
			return nil
		}
		month = time.Date(oldest.Year(), oldest.Month(), 1, 0, 0, 0, 0, time.UTC)
	}
	for ; !month.After(ready); month = month.AddDate(0, 1, 0) {
		stepCtx, cancel := context.WithTimeout(ctx, api.ObjectStorageBillingStepTimeout)
		n, err := b.ClosePeriod(stepCtx, month, now)
		cancel()
		if err != nil {
			return fmt.Errorf("%s: %w", month.Format("2006-01"), err)
		}
		b.closedThrough = month
		if n > 0 {
			b.Log.Info("sandbox dedicated egress billing period closed", "period", month.Format("2006-01"), "accounts", n)
		}
	}
	return nil
}

// Run calls CloseDue hourly.
func (b *DedicatedEgressBilling) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		if err := b.CloseDue(ctx, b.Now()); err != nil && ctx.Err() == nil {
			b.Log.Warn("sandbox dedicated egress billing close failed; retrying next hour", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
