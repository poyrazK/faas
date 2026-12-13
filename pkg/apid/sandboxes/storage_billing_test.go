// adr: 20261122132055 §8 amendment 2 — apid closes each month of paused
// sandbox storage into one record per account, priced at the object-storage
// rate above the plan's allowance.
package sandboxes_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type fakeStorageBilling struct {
	byteHours map[string]int64
	periods   map[string]agentstore.SandboxStorageBillingPeriod
	records   int
}

func (f *fakeStorageBilling) SandboxStorageBilledAccounts(_ context.Context, _, _ time.Time) ([]string, error) {
	var ids []string
	for id := range f.byteHours {
		ids = append(ids, id)
	}
	return ids, nil
}

func (f *fakeStorageBilling) SandboxStorageByteHours(_ context.Context, id string, _, _ time.Time) (int64, error) {
	return f.byteHours[id], nil
}

func (f *fakeStorageBilling) SandboxStorageBillingPeriod(_ context.Context, id string, _ time.Time) (agentstore.SandboxStorageBillingPeriod, bool, error) {
	p, ok := f.periods[id]
	return p, ok, nil
}

func (f *fakeStorageBilling) RecordSandboxStorageBillingPeriod(_ context.Context, p agentstore.SandboxStorageBillingPeriod) (agentstore.SandboxStorageBillingPeriod, error) {
	f.records++
	f.periods[p.AccountID] = p
	return p, nil
}

type fakeBillingAccounts map[string]api.Plan

func (f fakeBillingAccounts) AccountByID(_ context.Context, id string) (state.Account, error) {
	plan, ok := f[id]
	if !ok {
		return state.Account{}, state.ErrNotFound
	}
	return state.Account{ID: id, Plan: plan}, nil
}

func TestStorageBillingClosesAMonth(t *testing.T) {
	const gibMonth = int64(1<<30) * api.ObjectStorageBillingHoursPerMonth
	nov := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	store := &fakeStorageBilling{periods: map[string]agentstore.SandboxStorageBillingPeriod{}, byteHours: map[string]int64{
		"pro":     60 * gibMonth, // 10 GiB-months over Pro's 50
		"hobby":   4 * gibMonth,  // inside Hobby's 10
		"deleted": 99 * gibMonth,
	}}
	b := &sandboxes.StorageBilling{Store: store, Accounts: fakeBillingAccounts{"pro": api.PlanPro, "hobby": api.PlanHobby}}

	// The month stays open until agentd can no longer fill its last hour.
	if _, err := b.ClosePeriod(context.Background(), nov, nov.AddDate(0, 1, 0).Add(24*time.Hour)); err == nil {
		t.Fatal("closed a month inside the fill window")
	}
	now := nov.AddDate(0, 1, 0).Add(sandboxes.StorageBillingCloseDelay)
	n, err := b.ClosePeriod(context.Background(), nov, now)
	if err != nil || n != 2 {
		t.Fatalf("closed %d (%v), want 2 (the deleted account skipped)", n, err)
	}
	pro := store.periods["pro"]
	if pro.StorageMillicents != 10*api.SandboxStorageMillicentsPerGiBMonth || pro.IncludedByteHours != 50*gibMonth ||
		pro.MillicentsPerGiBMonth != api.SandboxStorageMillicentsPerGiBMonth || !pro.PeriodEnd.Equal(nov.AddDate(0, 1, 0)) {
		t.Fatalf("pro month = %+v, want 10 GiB-months billed over a 50 GiB allowance", pro)
	}
	if hobby := store.periods["hobby"]; hobby.StorageMillicents != 0 || hobby.StoredByteHours != 4*gibMonth {
		t.Fatalf("hobby month = %+v, want nothing billed", hobby)
	}
	// A second close, as from another apid replica, keeps the records.
	if _, err := b.ClosePeriod(context.Background(), nov, now); err != nil || store.records != 2 {
		t.Fatalf("second close wrote %d records (%v), want the 2 kept", store.records, err)
	}
}
