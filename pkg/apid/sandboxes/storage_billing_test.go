// adr: 20261122132055 §8 amendment 2 — apid closes each month of paused
// sandbox storage into one record per account, priced at the object-storage
// rate above the plan's allowance.
package sandboxes_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type fakeStorageBilling struct {
	byteHours map[string]int64 // per account, in every month of months
	months    []time.Time      // the months that hold metered hours
	periods   map[string]agentstore.SandboxStorageBillingPeriod
	records   int
}

func periodKey(id string, month time.Time) string { return id + "/" + month.UTC().Format("2006-01") }

func (f *fakeStorageBilling) SandboxStorageUnclosedMonths(_ context.Context, before time.Time) ([]time.Time, error) {
	var out []time.Time
	for _, m := range f.months {
		if !m.Before(before) {
			continue
		}
		for id := range f.byteHours {
			if _, ok := f.periods[periodKey(id, m)]; !ok {
				out = append(out, m)
				break
			}
		}
	}
	return out, nil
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

func (f *fakeStorageBilling) SandboxStorageBillingPeriod(_ context.Context, id string, start time.Time) (agentstore.SandboxStorageBillingPeriod, bool, error) {
	p, ok := f.periods[periodKey(id, start)]
	return p, ok, nil
}

func (f *fakeStorageBilling) RecordSandboxStorageBillingPeriod(_ context.Context, p agentstore.SandboxStorageBillingPeriod) (agentstore.SandboxStorageBillingPeriod, error) {
	f.records++
	f.periods[periodKey(p.AccountID, p.PeriodStart)] = p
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

// fakePlanHistory adds the plan-change log.
type fakePlanHistory struct {
	fakeBillingAccounts
	changes map[string][]state.BillingPlanActivation
}

func (f fakePlanHistory) ListBillingPlanActivations(_ context.Context, id string, start, through time.Time) ([]state.BillingPlanActivation, error) {
	var out []state.BillingPlanActivation
	for _, a := range f.changes[id] {
		if !a.At.Before(start) && !a.At.After(through) {
			out = append(out, a)
		}
	}
	return out, nil
}

const gibMonth = int64(1<<30) * api.ObjectStorageBillingHoursPerMonth

func TestStorageBillingClosesAMonth(t *testing.T) {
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
	pro := store.periods[periodKey("pro", nov)]
	if pro.StorageMillicents != 10*api.SandboxStorageMillicentsPerGiBMonth || pro.IncludedByteHours != 50*gibMonth ||
		pro.MillicentsPerGiBMonth != api.SandboxStorageMillicentsPerGiBMonth || !pro.PeriodEnd.Equal(nov.AddDate(0, 1, 0)) {
		t.Fatalf("pro month = %+v, want 10 GiB-months billed over a 50 GiB allowance", pro)
	}
	if hobby := store.periods[periodKey("hobby", nov)]; hobby.StorageMillicents != 0 || hobby.StoredByteHours != 4*gibMonth {
		t.Fatalf("hobby month = %+v, want nothing billed", hobby)
	}
	// A second close, as from another apid replica, keeps the records.
	if _, err := b.ClosePeriod(context.Background(), nov, now); err != nil || store.records != 2 {
		t.Fatalf("second close wrote %d records (%v), want the 2 kept", store.records, err)
	}
}

// A month that was never closed (apid down, the switch off, or a close that
// kept failing) is caught up later, and an account that fails is retried
// without holding back the others.
func TestStorageBillingCatchesUpMissedMonths(t *testing.T) {
	sep := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	oct, nov := sep.AddDate(0, 1, 0), sep.AddDate(0, 2, 0)
	store := &fakeStorageBilling{periods: map[string]agentstore.SandboxStorageBillingPeriod{},
		months: []time.Time{sep, oct, nov}, byteHours: map[string]int64{"pro": gibMonth, "legacy": gibMonth}}
	accounts := fakeBillingAccounts{"pro": api.PlanPro, "legacy": api.Plan("enterprise")}
	b := &sandboxes.StorageBilling{Store: store, Accounts: accounts, Log: slog.New(slog.DiscardHandler)}

	// Switched on Dec 1 00:30: November is not ready, but September and
	// October were never closed.
	if err := b.CloseDue(context.Background(), nov.AddDate(0, 1, 0).Add(30*time.Minute)); err == nil {
		t.Fatal("the legacy account's failure was not reported")
	}
	for _, m := range []time.Time{sep, oct} {
		if _, ok := store.periods[periodKey("pro", m)]; !ok {
			t.Fatalf("%s not closed for pro", m.Format("2006-01"))
		}
	}
	if _, ok := store.periods[periodKey("pro", nov)]; ok {
		t.Fatal("closed November inside its fill window")
	}

	// The legacy account's plan is fixed after the months rolled over: its
	// missed months still close, and pro's records are not rewritten.
	accounts["legacy"] = api.PlanHobby
	written := store.records
	if err := b.CloseDue(context.Background(), nov.AddDate(0, 1, 0).Add(sandboxes.StorageBillingCloseDelay)); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"pro", "legacy"} {
		for _, m := range []time.Time{sep, oct, nov} {
			if _, ok := store.periods[periodKey(id, m)]; !ok {
				t.Fatalf("%s not closed for %s", m.Format("2006-01"), id)
			}
		}
	}
	if store.records != written+4 {
		t.Fatalf("wrote %d records, want 4 (legacy Sep-Nov, pro Nov)", store.records-written)
	}
}

// The allowance follows the plan held during the month, not the plan at
// close time.
func TestStorageBillingUsesTheMonthsPlan(t *testing.T) {
	nov := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	dec := nov.AddDate(0, 1, 0)
	store := &fakeStorageBilling{periods: map[string]agentstore.SandboxStorageBillingPeriod{},
		months: []time.Time{nov}, byteHours: map[string]int64{"downgraded": 0, "upgraded": 0}}
	b := &sandboxes.StorageBilling{Store: store, Accounts: fakePlanHistory{
		fakeBillingAccounts: fakeBillingAccounts{"downgraded": api.PlanHobby, "upgraded": api.PlanScale},
		changes: map[string][]state.BillingPlanActivation{
			// Pro all November, Hobby from Dec 1 10:00.
			"downgraded": {{Sequence: 1, From: api.PlanPro, To: api.PlanHobby, At: dec.Add(10 * time.Hour)}},
			// Hobby, then Pro from Nov 16, then Scale after the month.
			"upgraded": {
				{Sequence: 2, From: api.PlanHobby, To: api.PlanPro, At: nov.AddDate(0, 0, 15)},
				{Sequence: 3, From: api.PlanPro, To: api.PlanScale, At: dec.Add(time.Hour)},
			},
		}}}
	if _, err := b.ClosePeriod(context.Background(), nov, dec.Add(sandboxes.StorageBillingCloseDelay)); err != nil {
		t.Fatal(err)
	}
	if got := store.periods[periodKey("downgraded", nov)].IncludedByteHours; got != 50*gibMonth {
		t.Fatalf("downgraded allowance = %d GiB-months, want Pro's 50", got/gibMonth)
	}
	if got := store.periods[periodKey("upgraded", nov)].IncludedByteHours; got != 30*gibMonth {
		t.Fatalf("upgraded allowance = %d GiB-months, want half Hobby + half Pro = 30", got/gibMonth)
	}
}
