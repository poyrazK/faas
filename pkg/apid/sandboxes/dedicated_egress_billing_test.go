package sandboxes_test

import (
	"context"
	"io"
	"log/slog"
	"net/netip"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestDedicatedEgressCharge(t *testing.T) {
	for _, tc := range []struct {
		days, month int
		want        int64
	}{
		{0, 30, 0},
		{30, 30, 500},
		{31, 31, 500},
		{62, 31, 1000}, // two addresses all month
		{1, 30, 16},    // 16.67 rounds down
		{15, 30, 250},
		{14, 28, 250},
	} {
		got, err := sandboxes.DedicatedEgressCharge(tc.days, tc.month, 500)
		if err != nil || got != tc.want {
			t.Errorf("DedicatedEgressCharge(%d, %d) = %d, %v; want %d", tc.days, tc.month, got, err, tc.want)
		}
	}
	if _, err := sandboxes.DedicatedEgressCharge(1, 27, 500); err == nil {
		t.Error("a 27-day month was accepted")
	}
}

func TestDedicatedEgressBillingClosesMonths(t *testing.T) {
	ctx := context.Background()
	store := state.NewMemStore()
	day := func(m time.Month, d, h int) time.Time { return time.Date(2026, m, d, h, 0, 0, 0, time.UTC) }
	a, b := netip.MustParseAddr("203.0.113.40"), netip.MustParseAddr("203.0.113.41")
	store.SetSandboxDedicatedEgressAssignmentsForTest([]state.SandboxDedicatedEgressAssignment{
		// acct-1: address a from Oct 30 12:00 to Nov 3 00:00 (Oct 30, 31; Nov 1, 2).
		{IP: a, AccountID: "acct-1", AssignedAt: day(10, 30, 12), ReleasedAt: day(11, 3, 0)},
		// Given back the same day: Nov 2 counts once.
		{IP: a, AccountID: "acct-1", AssignedAt: day(11, 2, 20), ReleasedAt: day(11, 2, 22)},
		// acct-2: address b from Nov 10, still assigned.
		{IP: b, AccountID: "acct-2", AssignedAt: day(11, 10, 5)},
	})
	billing := &sandboxes.DedicatedEgressBilling{Store: store, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}

	// Within the close delay of November's end only October is ready.
	if err := billing.CloseDue(ctx, day(12, 1, 0).Add(30*time.Minute)); err != nil {
		t.Fatal(err)
	}
	want := func(account string, month time.Month, days int32, amount int64) {
		t.Helper()
		p, ok, err := store.SandboxDedicatedEgressBillingPeriod(ctx, account, day(month, 1, 0))
		if err != nil || !ok {
			t.Fatalf("%s %s: ok=%v err=%v", account, month, ok, err)
		}
		if p.AddressDays != days || p.AmountCents != amount || p.CentsPerMonth != 500 {
			t.Fatalf("%s %s = %+v; want %d days %d cents", account, month, p, days, amount)
		}
	}
	none := func(account string, month time.Month) {
		t.Helper()
		if _, ok, _ := store.SandboxDedicatedEgressBillingPeriod(ctx, account, day(month, 1, 0)); ok {
			t.Fatalf("%s %s was closed", account, month)
		}
	}
	want("acct-1", 10, 2, 32) // 2*500/31
	none("acct-1", 11)
	none("acct-2", 11)

	if err := billing.CloseDue(ctx, day(12, 1, 2)); err != nil {
		t.Fatal(err)
	}
	want("acct-1", 11, 2, 33) // 2*500/30
	want("acct-2", 11, 21, 350)

	// A closed month is not rewritten.
	if _, err := billing.ClosePeriod(ctx, day(11, 1, 0), day(12, 2, 0)); err != nil {
		t.Fatal(err)
	}
	want("acct-2", 11, 21, 350)
	if _, err := billing.ClosePeriod(ctx, day(12, 1, 0), day(12, 2, 0)); err == nil {
		t.Fatal("an open month closed")
	}
}
