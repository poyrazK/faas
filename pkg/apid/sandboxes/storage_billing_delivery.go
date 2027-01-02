package sandboxes

// Delivery of paused sandbox storage charges (ADR-20261122132055 §8
// amendment 2), as object storage's (ADR-20261027093220): apid steps each
// paid account's month-to-date charge to the billing provider during the
// month and finishes it from the closed month record. Every step is held
// under the account's overage cap and goes through a compare-and-set ledger,
// so concurrent apids never deliver it twice. Shadow records what live would
// bill without sending it.

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// storageDeliveryStore lists closed months still owed a month-close step.
type storageDeliveryStore interface {
	SandboxStorageUndeliveredPeriods(ctx context.Context, provider, mode string, from time.Time) ([]agentstore.SandboxStorageBillingPeriod, error)
}

type storageDelivery struct {
	b        *StorageBilling
	sink     billing.SandboxStorageLineItemSink
	policy   billing.SandboxStorageLineItemPolicy
	policies billing.MeterUsagePolicyProvider
	progress state.SandboxStorageBillingProgressStore
	closed   storageDeliveryStore
	mode     string
	now      time.Time
}

// deliver steps the open month and finishes closed ones. It does nothing
// while the sink is off.
func (b *StorageBilling) deliver(ctx context.Context, now time.Time) error {
	if b.Sink == nil {
		return nil
	}
	policy, on := b.Sink.SandboxStorageLineItemPolicy()
	if !on {
		return nil
	}
	if !policy.Valid() {
		return errors.New("sandbox storage billing: invalid delivery policy")
	}
	progress, ok := b.Accounts.(state.SandboxStorageBillingProgressStore)
	if !ok {
		return errors.New("sandbox storage billing: progress store is unavailable")
	}
	closed, ok := b.Store.(storageDeliveryStore)
	if !ok {
		return errors.New("sandbox storage billing: closed month store is unavailable")
	}
	d := storageDelivery{b: b, sink: b.Sink, policy: policy, progress: progress, closed: closed,
		mode: state.ObjectStorageDeliveryShadow, now: now.UTC()}
	if policy.Mode == billing.MeterDeliveryLive {
		d.mode = state.ObjectStorageDeliveryLive
	}
	d.policies, _ = b.Sink.(billing.MeterUsagePolicyProvider)
	return errors.Join(d.closeMonths(ctx), d.stepOpenMonth(ctx))
}

// closeMonths finishes every closed month from the policy's start whose
// month-close step is not done: a last step to the record's charge under
// the cap. An account no longer on a paid plan, or on a
// complimentary grant, gets no new charge.
func (d storageDelivery) closeMonths(ctx context.Context) error {
	records, err := d.closed.SandboxStorageUndeliveredPeriods(ctx, d.policy.Provider, d.mode, d.policy.EffectiveFrom)
	if err != nil {
		return err
	}
	var failures []error
	for _, rec := range records {
		if err := ctx.Err(); err != nil {
			return err
		}
		acct, err := d.b.Accounts.AccountByID(ctx, rec.AccountID)
		if errors.Is(err, state.ErrNotFound) {
			continue
		}
		if err != nil {
			failures = append(failures, fmt.Errorf("account %s: read account: %w", rec.AccountID, err))
			continue
		}
		free, err := state.IsComplimentaryAccount(ctx, d.b.Accounts, acct.ID)
		if err != nil {
			failures = append(failures, fmt.Errorf("account %s: read complimentary grant: %w", rec.AccountID, err))
			continue
		}
		target := rec.StorageMillicents
		if free || !acct.Plan.IsPaid() {
			// The month still closes: left open, the free months would all be
			// charged once the grant ends.
			target = 0
		}
		record := &billing.SandboxStorageMonthRecord{StoredByteHours: rec.StoredByteHours, IncludedByteHours: rec.IncludedByteHours,
			MillicentsPerGiBMonth: rec.MillicentsPerGiBMonth, StorageMillicents: rec.StorageMillicents}
		if err := d.step(ctx, acct, rec.PeriodStart, target, record, true); err != nil {
			failures = append(failures, fmt.Errorf("account %s %s: %w", rec.AccountID, rec.PeriodStart.Format("2006-01"), err))
		}
	}
	return errors.Join(failures...)
}

// stepOpenMonth steps every paid account with metered storage this month
// whose last step is at least api.ObjectStorageProgressInterval old toward
// its month-to-date charge.
func (d storageDelivery) stepOpenMonth(ctx context.Context) error {
	month := time.Date(d.now.Year(), d.now.Month(), 1, 0, 0, 0, 0, time.UTC)
	if month.Before(d.policy.EffectiveFrom) {
		return nil
	}
	end := month.AddDate(0, 1, 0)
	ids, err := d.b.Store.SandboxStorageBilledAccounts(ctx, month, end)
	if err != nil {
		return err
	}
	var failures []error
	for _, id := range ids {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := d.stepAccount(ctx, id, month, end); err != nil {
			failures = append(failures, fmt.Errorf("account %s: %w", id, err))
		}
	}
	return errors.Join(failures...)
}

func (d storageDelivery) stepAccount(ctx context.Context, id string, month, end time.Time) error {
	acct, err := d.b.Accounts.AccountByID(ctx, id)
	if errors.Is(err, state.ErrNotFound) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read account: %w", err)
	}
	if !acct.Plan.IsPaid() {
		return nil
	}
	// A complimentary account has no customer at the billing provider, so
	// there is nobody to charge (prod hunt r198).
	if free, err := state.IsComplimentaryAccount(ctx, d.b.Accounts, id); err != nil {
		return fmt.Errorf("read complimentary grant: %w", err)
	} else if free {
		return nil
	}
	if p, err := d.progress.GetSandboxStorageBillingProgress(ctx, d.policy.Provider, id, month, d.mode); err == nil && !storageStepDue(p, d.now) {
		return nil
	} else if err != nil && !errors.Is(err, state.ErrNotFound) {
		return fmt.Errorf("read progress: %w", err)
	}
	byteHours, err := d.b.Store.SandboxStorageByteHours(ctx, id, month, end)
	if err != nil {
		return err
	}
	spans, err := d.b.monthPlanSpans(ctx, acct, month, end, d.now)
	if err != nil {
		return err
	}
	included, err := billing.SandboxStorageMonthAllowance(spans, month)
	if err != nil {
		return err
	}
	charge, err := billing.SandboxStorageCharge(byteHours, included, api.SandboxStorageMillicentsPerGiBMonth)
	if err != nil {
		return err
	}
	return d.step(ctx, acct, month, charge, nil, false)
}

// storageStepDue reports an open month whose last step is an interval old,
// or whose reservation a failed step left behind for a retry interval.
func storageStepDue(p state.SandboxStorageBillingProgress, now time.Time) bool {
	if p.Closed {
		return false
	}
	age := now.Sub(p.UpdatedAt)
	return age >= api.ObjectStorageProgressInterval || p.PendingMillicents > 0 && age >= api.ObjectStorageProgressRetry
}

// step raises the account's delivered charge for the month starting at
// month toward chargeToDate under its overage cap, and with closing marks
// the month closed. It first reserves the most it can deliver, so meterd sees
// the reservation or this step sees every hour meterd billed without it.
func (d storageDelivery) step(ctx context.Context, acct state.Account, month time.Time, chargeToDate int64, record *billing.SandboxStorageMonthRecord, closing bool) error {
	p, err := d.progress.GetSandboxStorageBillingProgress(ctx, d.policy.Provider, acct.ID, month, d.mode)
	if errors.Is(err, state.ErrNotFound) {
		p = state.SandboxStorageBillingProgress{Provider: d.policy.Provider, AccountID: acct.ID, PeriodStart: month, Mode: d.mode}
	} else if err != nil {
		return fmt.Errorf("read progress: %w", err)
	}
	if p.Closed {
		return nil
	}
	if p.PendingFixed {
		// The step's delta is final and may already be published.
		if p, err = d.complete(ctx, p, record); err != nil {
			return err
		}
	}
	if chargeToDate <= p.DeliveredMillicents {
		if p.PendingMillicents > 0 || closing {
			_, err = d.save(ctx, p, 0, false, closing)
		}
		return err
	}
	reserved, err := d.save(ctx, p, chargeToDate-p.DeliveredMillicents, false, false)
	if err != nil {
		return err
	}
	target, err := billing.SandboxStorageChargeWithinCap(ctx, d.b.Accounts, d.policies, acct, month, month.AddDate(0, 1, 0), chargeToDate)
	if err != nil {
		if _, releaseErr := d.save(ctx, reserved, 0, false, false); releaseErr != nil {
			err = errors.Join(err, releaseErr)
		}
		return fmt.Errorf("spend cap: %w", err)
	}
	if target <= reserved.DeliveredMillicents {
		_, err = d.save(ctx, reserved, 0, false, closing)
		return err
	}
	fixed, err := d.save(ctx, reserved, target-reserved.DeliveredMillicents, true, false)
	if err != nil {
		return err
	}
	done, err := d.complete(ctx, fixed, record)
	if err != nil || !closing {
		return err
	}
	_, err = d.save(ctx, done, 0, false, true)
	return err
}

// complete publishes a fixed step when live and adds it to delivered.
func (d storageDelivery) complete(ctx context.Context, p state.SandboxStorageBillingProgress, record *billing.SandboxStorageMonthRecord) (state.SandboxStorageBillingProgress, error) {
	if p.Mode == state.ObjectStorageDeliveryLive {
		step := billing.SandboxStorageChargeStep{AccountID: p.AccountID, PeriodStart: p.PeriodStart,
			DeliveredMillicents: p.DeliveredMillicents, TargetMillicents: p.DeliveredMillicents + p.PendingMillicents,
			At: d.now, Record: record}
		if err := d.sink.PublishSandboxStorageCharge(ctx, step); err != nil {
			return p, fmt.Errorf("publish sandbox storage charge: %w", err)
		}
	}
	p.DeliveredMillicents += p.PendingMillicents
	return d.save(ctx, p, 0, false, false)
}

func (d storageDelivery) save(ctx context.Context, p state.SandboxStorageBillingProgress, pending int64, fixed, closed bool) (state.SandboxStorageBillingProgress, error) {
	p.PendingMillicents, p.PendingFixed, p.Closed = pending, fixed, closed
	saved, err := d.progress.SaveSandboxStorageBillingProgress(ctx, p)
	if err != nil {
		return p, fmt.Errorf("save progress: %w", err)
	}
	return saved, nil
}
