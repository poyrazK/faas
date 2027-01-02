// adr: 20261122132055 §8 amendment 2 — apid delivers the paused sandbox
// storage charge in steps under the overage cap, finishes it from the closed
// month, and sends nothing while the policy is shadow or off.
package sandboxes_test

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// deliveryStore is the agents store: billed hours, and closed months whose
// month-close step the progress ledger has not closed yet.
type deliveryStore struct {
	*fakeStorageBilling
	ledger *state.MemStore
}

func (f deliveryStore) SandboxStorageUndeliveredPeriods(ctx context.Context, provider, mode string, from time.Time) ([]agentstore.SandboxStorageBillingPeriod, error) {
	var out []agentstore.SandboxStorageBillingPeriod
	for _, p := range f.periods {
		if p.PeriodStart.Before(from) {
			continue
		}
		g, err := f.ledger.GetSandboxStorageBillingProgress(ctx, provider, p.AccountID, p.PeriodStart, mode)
		if err == nil && g.Closed {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}

// SandboxStorageBilledAccounts lists accounts only in the months that hold
// hours.
func (f deliveryStore) SandboxStorageBilledAccounts(ctx context.Context, from, to time.Time) ([]string, error) {
	for _, m := range f.months {
		if m.Equal(from) {
			return f.fakeStorageBilling.SandboxStorageBilledAccounts(ctx, from, to)
		}
	}
	return nil, nil
}

type recordingSink struct {
	mode  billing.MeterDeliveryMode
	from  time.Time
	steps []billing.SandboxStorageChargeStep
}

func (s *recordingSink) SandboxStorageLineItemPolicy() (billing.SandboxStorageLineItemPolicy, bool) {
	return billing.SandboxStorageLineItemPolicy{Provider: "polar", Mode: s.mode, EffectiveFrom: s.from}, s.mode != ""
}

func (s *recordingSink) PublishSandboxStorageCharge(_ context.Context, step billing.SandboxStorageChargeStep) error {
	s.steps = append(s.steps, step)
	return nil
}

func TestStorageBillingDeliversStepsAndClosesTheMonth(t *testing.T) {
	ctx := context.Background()
	nov := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	dec := nov.AddDate(0, 1, 0)
	ledger := state.NewMemStore()
	pro, err := ledger.CreateAccount(ctx, "sbx-deliver@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	ledger.SetOverageCapCentsForTest(pro.ID, 1000)
	// 60 GiB-months stored, 10 over Pro's 50: 30000 millicents.
	store := &fakeStorageBilling{periods: map[string]agentstore.SandboxStorageBillingPeriod{},
		months: []time.Time{nov}, byteHours: map[string]int64{pro.ID: 60 * gibMonth}}
	sink := &recordingSink{mode: billing.MeterDeliveryLive, from: nov}
	b := &sandboxes.StorageBilling{Store: deliveryStore{store, ledger}, Accounts: ledger, Sink: sink, Log: slog.New(slog.DiscardHandler)}

	// Mid-November: one step to the month-to-date charge.
	mid := nov.AddDate(0, 0, 14)
	if err := b.CloseDue(ctx, mid); err != nil {
		t.Fatal(err)
	}
	if len(sink.steps) != 1 || sink.steps[0].DeliveredMillicents != 0 || sink.steps[0].TargetMillicents != 30_000 || sink.steps[0].Record != nil {
		t.Fatalf("steps = %+v, want one step 0 → 30000", sink.steps)
	}
	// An hour later the step is not due again.
	if err := b.CloseDue(ctx, mid.Add(time.Hour)); err != nil || len(sink.steps) != 1 {
		t.Fatalf("stepped again within the interval: %d steps (%v)", len(sink.steps), err)
	}

	// Usage grows; month close finishes from the record, once.
	store.byteHours[pro.ID] = 75 * gibMonth
	if err := b.CloseDue(ctx, dec.Add(sandboxes.StorageBillingCloseDelay)); err != nil {
		t.Fatal(err)
	}
	last := sink.steps[len(sink.steps)-1]
	if last.Record == nil || last.DeliveredMillicents != 30_000 || last.TargetMillicents != 75_000 || last.Record.StorageMillicents != 75_000 {
		t.Fatalf("close step = %+v, want 30000 → 75000 with the record", last)
	}
	closed, err := ledger.GetSandboxStorageBillingProgress(ctx, "polar", pro.ID, nov, state.ObjectStorageDeliveryLive)
	if err != nil || !closed.Closed || closed.DeliveredMillicents != 75_000 {
		t.Fatalf("progress = %+v (%v), want closed at 75000", closed, err)
	}
	sent := len(sink.steps)
	if err := b.CloseDue(ctx, dec.Add(30*time.Hour)); err != nil || len(sink.steps) != sent {
		t.Fatalf("a closed month was stepped again (%v)", err)
	}
	if live, _, err := ledger.LiveSandboxStorageMillicents(ctx, pro.ID, nov); err != nil || live != 75_000 {
		t.Fatalf("the cap counts %d (%v), want 75000", live, err)
	}
}

func TestStorageBillingDeliveryHoldsUnderTheCapAndShadowSendsNothing(t *testing.T) {
	ctx := context.Background()
	dec := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	mid := dec.AddDate(0, 0, 10)
	for _, tc := range []struct {
		name     string
		mode     billing.MeterDeliveryMode
		capCents int64
		plan     api.Plan
		free     bool // a complimentary grant
		from     time.Time
		wantSent int
		want     int64 // delivered in the ledger, in the policy's mode
	}{
		{name: "the cap holds the step", mode: billing.MeterDeliveryLive, capCents: 20, plan: api.PlanPro, from: dec, wantSent: 1, want: 20_000},
		{name: "shadow records without sending", mode: billing.MeterDeliveryShadow, capCents: 1000, plan: api.PlanPro, from: dec, want: 30_000},
		{name: "an unpaid account is not stepped", mode: billing.MeterDeliveryLive, capCents: 1000, plan: api.PlanFree, from: dec},
		{name: "a complimentary account is not charged", mode: billing.MeterDeliveryLive, capCents: 1000, plan: api.PlanPro, free: true, from: dec},
		{name: "a month before activation is not stepped", mode: billing.MeterDeliveryLive, capCents: 1000, plan: api.PlanPro, from: dec.AddDate(0, 1, 0)},
		{name: "off records nothing", capCents: 1000, plan: api.PlanPro, from: dec},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ledger := state.NewMemStore()
			acct, err := ledger.CreateAccount(ctx, "sbx-cap@example.com", tc.plan)
			if err != nil {
				t.Fatal(err)
			}
			ledger.SetOverageCapCentsForTest(acct.ID, tc.capCents)
			if tc.free {
				if err := ledger.SetComplimentaryAccount(ctx, state.ComplimentaryAccount{AccountID: acct.ID, Plan: tc.plan, Reason: "test", GrantedAt: dec}); err != nil {
					t.Fatal(err)
				}
			}
			store := &fakeStorageBilling{periods: map[string]agentstore.SandboxStorageBillingPeriod{},
				months: []time.Time{dec}, byteHours: map[string]int64{acct.ID: 60 * gibMonth}}
			sink := &recordingSink{mode: tc.mode, from: tc.from}
			b := &sandboxes.StorageBilling{Store: deliveryStore{store, ledger}, Accounts: ledger, Sink: sink, Log: slog.New(slog.DiscardHandler)}
			if err := b.CloseDue(ctx, mid); err != nil {
				t.Fatal(err)
			}
			if len(sink.steps) != tc.wantSent {
				t.Fatalf("sent %d steps, want %d", len(sink.steps), tc.wantSent)
			}
			mode := state.ObjectStorageDeliveryLive
			if tc.mode == billing.MeterDeliveryShadow {
				mode = state.ObjectStorageDeliveryShadow
			}
			p, err := ledger.GetSandboxStorageBillingProgress(ctx, "polar", acct.ID, dec, mode)
			if got := p.DeliveredMillicents; err == nil && got != tc.want || err != nil && tc.want != 0 {
				t.Fatalf("delivered = %d (%v), want %d", got, err, tc.want)
			}
		})
	}
}

// A month stored under a complimentary grant stays free after the grant ends.
func TestStorageBillingNeverChargesAComplimentaryMonthLater(t *testing.T) {
	ctx := context.Background()
	nov := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	dec := nov.AddDate(0, 1, 0)
	ledger := state.NewMemStore()
	acct, err := ledger.CreateAccount(ctx, "sbx-grant@example.com", api.PlanPro)
	if err != nil {
		t.Fatal(err)
	}
	ledger.SetOverageCapCentsForTest(acct.ID, 1000)
	if err := ledger.SetComplimentaryAccount(ctx, state.ComplimentaryAccount{AccountID: acct.ID, Plan: api.PlanPro, Reason: "test", GrantedAt: nov}); err != nil {
		t.Fatal(err)
	}
	store := &fakeStorageBilling{periods: map[string]agentstore.SandboxStorageBillingPeriod{},
		months: []time.Time{nov}, byteHours: map[string]int64{acct.ID: 60 * gibMonth}}
	sink := &recordingSink{mode: billing.MeterDeliveryLive, from: nov}
	b := &sandboxes.StorageBilling{Store: deliveryStore{store, ledger}, Accounts: ledger, Sink: sink, Log: slog.New(slog.DiscardHandler)}
	if err := b.CloseDue(ctx, dec.Add(sandboxes.StorageBillingCloseDelay)); err != nil {
		t.Fatal(err)
	}
	if len(store.periods) != 1 {
		t.Fatalf("closed months = %d, want November recorded", len(store.periods))
	}
	if err := ledger.ClearComplimentaryAccount(ctx, acct.ID); err != nil {
		t.Fatal(err)
	}
	if err := b.CloseDue(ctx, dec.AddDate(0, 0, 10)); err != nil || len(sink.steps) != 0 {
		t.Fatalf("charged %+v (%v) for a month under the grant", sink.steps, err)
	}
}

func TestStorageBillingBillable(t *testing.T) {
	dec := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	now := func() time.Time { return dec.AddDate(0, 0, 14) }
	for name, tc := range map[string]struct {
		sink billing.SandboxStorageLineItemSink
		want bool
	}{
		"no sink":                 {nil, false},
		"off":                     {&recordingSink{}, false},
		"shadow":                  {&recordingSink{mode: billing.MeterDeliveryShadow, from: dec}, false},
		"live from a later month": {&recordingSink{mode: billing.MeterDeliveryLive, from: dec.AddDate(0, 1, 0)}, false},
		"live mid-month":          {&recordingSink{mode: billing.MeterDeliveryLive, from: dec.AddDate(0, 0, 3)}, false},
		"live this month":         {&recordingSink{mode: billing.MeterDeliveryLive, from: dec}, true},
		"live since earlier":      {&recordingSink{mode: billing.MeterDeliveryLive, from: dec.AddDate(0, -2, 0)}, true},
	} {
		b := &sandboxes.StorageBilling{Sink: tc.sink, Now: now}
		if got := b.Billable(); got != tc.want {
			t.Errorf("%s: Billable = %v, want %v", name, got, tc.want)
		}
	}
	if (*sandboxes.StorageBilling)(nil).Billable() {
		t.Error("a nil loop is billable")
	}
}
