package sandboxes

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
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
	SandboxStorageUnclosedMonths(ctx context.Context, before time.Time) ([]time.Time, error)
	SandboxStorageBilledAccounts(ctx context.Context, from, to time.Time) ([]string, error)
	SandboxStorageByteHours(ctx context.Context, accountID string, from, to time.Time) (int64, error)
	SandboxStorageBillingPeriod(ctx context.Context, accountID string, periodStart time.Time) (agentstore.SandboxStorageBillingPeriod, bool, error)
	RecordSandboxStorageBillingPeriod(ctx context.Context, p agentstore.SandboxStorageBillingPeriod) (agentstore.SandboxStorageBillingPeriod, error)
}

// StorageBillingAccounts looks up an account's plan and, when the store
// keeps it, its plan-change log.
type StorageBillingAccounts interface {
	AccountByID(ctx context.Context, id string) (state.Account, error)
}

// planActivations is the optional plan-change log (billing_plan_activations).
// Without it the account's current plan holds all month.
type planActivations interface {
	ListBillingPlanActivations(ctx context.Context, subject string, start, through time.Time) ([]state.BillingPlanActivation, error)
}

// StorageBilling closes each UTC month of paused sandbox storage into one
// immutable record per account (ADR-20261122132055 §8 amendment 2). It only
// records: nothing is sent to the billing provider yet.
type StorageBilling struct {
	Store    StorageBillingStore
	Accounts StorageBillingAccounts
	Log      *slog.Logger
	Now      func() time.Time
	// Sink delivers the charges to the billing provider under its policy;
	// nil, or a sink whose policy is off, only records the months.
	Sink billing.SandboxStorageLineItemSink

	mu      sync.Mutex
	scanned time.Time          // the newest ready month already searched for unclosed months
	pending map[time.Time]bool // ready months with an account still to close
}

// Billable reports whether paused sandbox storage is billed now: the loop
// runs and its sink delivers live for the current month. A nil receiver,
// shadow or off is not billable.
func (b *StorageBilling) Billable() bool {
	if b == nil || b.Sink == nil {
		return false
	}
	policy, on := b.Sink.SandboxStorageLineItemPolicy()
	if !on || policy.Mode != billing.MeterDeliveryLive || !policy.Valid() {
		return false
	}
	now := time.Now().UTC()
	if b.Now != nil {
		now = b.Now().UTC()
	}
	return !time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).Before(policy.EffectiveFrom)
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
		ok, err := b.closeAccount(ctx, id, start, end, now.UTC())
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
func (b *StorageBilling) closeAccount(ctx context.Context, id string, start, end, now time.Time) (bool, error) {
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
	spans, err := b.monthPlanSpans(ctx, acct, start, end, now)
	if err != nil {
		return false, err
	}
	included, err := billing.SandboxStorageMonthAllowance(spans, start)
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

// monthPlanSpans splits [start, end) at the account's plan changes
// (ADR-20261030093512). The plan-change log is read from the month's start
// up to now: a month closes after it ends, so the plan held at its end is
// the earliest later change's From, not the account's current plan.
func (b *StorageBilling) monthPlanSpans(ctx context.Context, acct state.Account, start, end, now time.Time) ([]state.PlanSpan, error) {
	history, ok := b.Accounts.(planActivations)
	if !ok {
		return []state.PlanSpan{{Plan: acct.Plan, Start: start, End: end}}, nil
	}
	through := now
	if through.Before(end) {
		through = end
	}
	acts, err := history.ListBillingPlanActivations(ctx, acct.ID, start, through)
	if err != nil {
		return nil, fmt.Errorf("read plan changes: %w", err)
	}
	return planSpans(acct.Plan, acts, start, end), nil
}

// planSpans replays plan changes in write order; a change whose clock ran
// behind its predecessor takes the predecessor's time, as meterd's replay
// does.
func planSpans(current api.Plan, acts []state.BillingPlanActivation, start, end time.Time) []state.PlanSpan {
	acts = slices.Clone(acts)
	slices.SortStableFunc(acts, func(a, b state.BillingPlanActivation) int { return cmp.Compare(a.Sequence, b.Sequence) })
	plan, at := current, start
	if len(acts) > 0 {
		plan = acts[0].From
	}
	var spans []state.PlanSpan
	add := func(p api.Plan, from, to time.Time) {
		if !to.After(from) {
			return
		}
		if n := len(spans); n > 0 && spans[n-1].Plan == p {
			spans[n-1].End = to
			return
		}
		spans = append(spans, state.PlanSpan{Plan: p, Start: from, End: to})
	}
	for _, a := range acts {
		when := a.At.UTC()
		if when.Before(at) {
			when = at
		}
		if !when.Before(end) {
			break
		}
		add(plan, at, when)
		plan, at = a.To, when
	}
	add(plan, at, end)
	return spans
}

// readyMonth is the newest month whose close delay has passed at now.
func readyMonth(now time.Time) time.Time {
	thisMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	prev := thisMonth.AddDate(0, -1, 0)
	if now.Before(thisMonth.Add(StorageBillingCloseDelay)) {
		return prev.AddDate(0, -1, 0)
	}
	return prev
}

// CloseDue closes every ready month that still has an account to close,
// oldest first. When a new month becomes ready (and on the first call) it
// searches all months for ones never closed, so a month missed while apid
// was down, the switch was off or a close kept failing is caught up. A month
// with an account that fails stays pending and is retried on the next call;
// the accounts already closed are not rewritten.
func (b *StorageBilling) CloseDue(ctx context.Context, now time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	now = now.UTC()
	if b.pending == nil {
		b.pending = map[time.Time]bool{}
	}
	var errs []error
	if ready := readyMonth(now); !ready.Equal(b.scanned) {
		months, err := b.Store.SandboxStorageUnclosedMonths(ctx, ready.AddDate(0, 1, 0))
		if err != nil {
			errs = append(errs, err)
		} else {
			for _, m := range months {
				b.pending[m.UTC()] = true
			}
			b.scanned = ready
		}
	}
	months := make([]time.Time, 0, len(b.pending))
	for m := range b.pending {
		months = append(months, m)
	}
	slices.SortFunc(months, time.Time.Compare)
	for _, m := range months {
		if ctx.Err() != nil {
			break
		}
		stepCtx, cancel := context.WithTimeout(ctx, api.ObjectStorageBillingStepTimeout)
		n, err := b.ClosePeriod(stepCtx, m, now)
		cancel()
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", m.Format("2006-01"), err))
			continue
		}
		delete(b.pending, m)
		b.Log.Info("sandbox storage billing period closed", "period", m.Format("2006-01"), "accounts", n)
	}
	if err := b.deliver(ctx, now); err != nil {
		errs = append(errs, fmt.Errorf("deliver: %w", err))
	}
	return errors.Join(errs...)
}

// Run calls CloseDue hourly.
func (b *StorageBilling) Run(ctx context.Context) {
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		if err := b.CloseDue(ctx, b.Now()); err != nil && ctx.Err() == nil {
			b.Log.Warn("sandbox storage billing close failed; retrying next hour", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
