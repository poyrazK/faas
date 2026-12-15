package billing

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// objectStorageCapStore is what month close reads to keep an object-storage
// charge under the account's overage cap (ADR-1320).
type objectStorageCapStore interface {
	UsageRangeStore
	GetAccountOverageCapCents(context.Context, string) (int64, bool, error)
}

// objectStorageChargeWithinCap returns the part of a cumulative object-storage
// charge for the month starting at start that the account's overage cap
// allows, reading compute and egress over [start, end) (ADR-1320). Compute
// and live egress keep their place under the cap (ADR-1162); object storage
// takes what remains after their billable cost is reserved. An uncapped
// account is charged in full. The record keeps the full priced usage; only
// the delivered charge is capped, and capped usage is never billed later.
//
// Paused sandbox storage, which apid steps under the same cap, keeps its live
// delivered and pending charge (ADR-20261122132055 §8 amendment 2), so the
// two loops never spend the same headroom.
func objectStorageChargeWithinCap(ctx context.Context, store state.ObjectStorageBillingStore, policies MeterUsagePolicyProvider, account state.Account, start, end time.Time, charge int64) (int64, error) {
	if charge == 0 {
		return 0, nil
	}
	sandboxes, err := liveChargeMillicents(ctx, store, account.ID, start, false, true, false)
	if err != nil {
		return 0, err
	}
	return chargeWithinCap(ctx, store, policies, account, start, end, charge, sandboxes)
}

// SandboxStorageChargeWithinCap returns the part of a cumulative paused
// sandbox storage charge for the month starting at start that the account's
// overage cap allows (ADR-20261122132055 §8 amendment 2). Compute and live
// egress keep their place under the cap, as for object storage, and so do
// the live object-storage and managed PostgreSQL charges, delivered and
// pending. An uncapped account is charged in full.
func SandboxStorageChargeWithinCap(ctx context.Context, store any, policies MeterUsagePolicyProvider, account state.Account, start, end time.Time, charge int64) (int64, error) {
	if charge == 0 {
		return 0, nil
	}
	others, err := liveChargeMillicents(ctx, store, account.ID, start, true, false, true)
	if err != nil {
		return 0, err
	}
	return chargeWithinCap(ctx, store, policies, account, start, end, charge, others)
}

// liveChargeMillicents sums the chosen live charges, delivered and pending,
// for the account's month of start. A store without a ledger adds nothing.
func liveChargeMillicents(ctx context.Context, store any, accountID string, start time.Time, objects, sandboxes, databases bool) (int64, error) {
	var total int64
	add := func(delivered, pending int64) {
		total = min(total+delivered+pending, api.MaxObjectStoragePolicyValue)
	}
	period := state.ObjectStoragePeriod(start)
	if s, ok := store.(state.ObjectStorageBillingProgressStore); ok && objects {
		d, p, err := s.LiveObjectStorageMillicents(ctx, accountID, period)
		if err != nil {
			return 0, fmt.Errorf("load live object storage charge: %w", err)
		}
		add(d, p)
	}
	if s, ok := store.(state.SandboxStorageLiveChargeStore); ok && sandboxes {
		d, p, err := s.LiveSandboxStorageMillicents(ctx, accountID, period)
		if err != nil {
			return 0, fmt.Errorf("load live sandbox storage charge: %w", err)
		}
		add(d, p)
	}
	if s, ok := store.(state.ManagedPostgresLiveChargeStore); ok && databases {
		d, p, err := s.LiveManagedPostgresMillicents(ctx, accountID, period)
		if err != nil {
			return 0, fmt.Errorf("load live managed postgres charge: %w", err)
		}
		add(d, p)
	}
	return total, nil
}

// chargeWithinCap caps a cumulative charge at what remains of the account's
// overage cap once the month's compute, live egress and reserved millicents
// of other live charges are taken out.
func chargeWithinCap(ctx context.Context, store any, policies MeterUsagePolicyProvider, account state.Account, start, end time.Time, charge, reserved int64) (int64, error) {
	caps, ok := store.(objectStorageCapStore)
	if !ok {
		return 0, errors.New("billing: overage cap store is unavailable")
	}
	capCents, capped, err := caps.GetAccountOverageCapCents(ctx, account.ID)
	if err != nil {
		return 0, fmt.Errorf("load overage cap: %w", err)
	}
	if !capped {
		return charge, nil
	}
	// The month's compute overage as meterd delivers it hour by hour, before
	// its own cap clamp.
	compute, err := OverageMBSecondsForRange(ctx, caps, account, start, end)
	if err != nil {
		return 0, err
	}
	egress, egressPolicy, err := monthBillableLiveEgress(ctx, caps, policies, account, start, end)
	if err != nil {
		return 0, err
	}
	remaining, ok := CapRemainingMillicents(capCents, compute, egress, egressPolicy, reserved)
	if !ok {
		return 0, errors.New("billing: invalid overage cap reservation")
	}
	return min(charge, FloorCapQuantity(remaining, 1, 1)), nil
}

// monthBillableLiveEgress is the period's egress above the plan's included
// quantity when egress is billed live, with the policy that prices it. Only
// egress sent in hours the subject's egress overage election covers is
// billed, so only that consumes the cap (ADR-20261104204500). Shadow or
// unconfigured egress never consumes the live cap.
func monthBillableLiveEgress(ctx context.Context, caps objectStorageCapStore, policies MeterUsagePolicyProvider, account state.Account, start, end time.Time) (int64, *MeterUsagePolicy, error) {
	if policies == nil {
		return 0, nil, nil
	}
	policy, configured := policies.MeterUsagePolicy(account.Plan, state.BillingMeterEgress)
	if !configured || policy.Mode != MeterDeliveryLive {
		return 0, nil, nil
	}
	election, err := EgressOverageElectionFor(ctx, caps, account.ID)
	if err != nil {
		return 0, nil, fmt.Errorf("load egress overage election: %w", err)
	}
	if election.EnabledAt == nil {
		return 0, &policy, nil
	}
	if policy.EffectiveFrom.After(start) {
		start = policy.EffectiveFrom
	}
	if !start.Before(end) {
		return 0, &policy, nil
	}
	rows, err := caps.UsageByHour(ctx, account.ID, start, end)
	if err != nil {
		return 0, nil, fmt.Errorf("load egress usage: %w", err)
	}
	for _, row := range rows {
		if row.NetTxBytes < 0 {
			return 0, nil, errors.New("billing: egress usage out of range")
		}
	}
	return ElectedEgressOverage(rows, policy.IncludedQuantity, election), &policy, nil
}
