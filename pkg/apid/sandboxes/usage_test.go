package sandboxes_test

// adr: 20261214155209 §1 — GET /v1/sandboxes/{id}/usage shows a session's
// measured use, its charge (amendment 1) and the deprecated estimate.

import (
	"context"
	"math"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestSandboxUsage(t *testing.T) {
	f := newFixture(t)
	sb, code := f.create(t, pro(), `{"preset":"codex"}`)
	if code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	target := "/v1/sandboxes/" + sb.ID + "/usage"
	var got api.SandboxUsage
	if code := f.call(t, f.h.Usage, pro(), http.MethodGet, target, "", sb.ID, &got); code != http.StatusOK ||
		got.SandboxID != sb.ID || got.MeasuredSeconds != 0 || got.GBHours != 0 || got.Final || got.UpdatedAt != nil ||
		got.Estimate != (api.SandboxUsageEstimate{RateMillicentsPerGBHour: api.OverageMillicentsPerGBHour, Basis: "overage_rate"}) {
		t.Fatalf("usage before a record = %d %+v", code, got)
	}

	// Two GiB held for 1.5 h running; 1 h paused, 40 min of it frozen.
	at := time.Date(2026, 12, 14, 16, 0, 0, 0, time.UTC)
	f.store.usage = map[string]agentstore.SandboxUsage{account + "/" + sb.ID: {
		Usage: agentstore.Usage{Method: 1, MeasuredMillis: 9_000_000, PausedMillis: 3_600_000,
			BillableMBMillis: 2048 * 5_400_000, PeakPrivateMB: 2100},
		FrozenMillis: 2_400_000, Final: true, UpdatedAt: at}}
	if code := f.call(t, f.h.Usage, pro(), http.MethodGet, target, "", sb.ID, &got); code != http.StatusOK {
		t.Fatalf("usage = %d", code)
	}
	if got.MeasuredSeconds != 9000 || got.RunningSeconds != 5400 || got.PausedSeconds != 3600 || got.FrozenSeconds != 2400 ||
		math.Abs(got.GBHours-3) > 1e-9 || got.PeakMemoryMB != 2100 || !got.Final || got.UpdatedAt == nil || !got.UpdatedAt.Equal(at) ||
		got.Estimate.AmountMillicents != 3*api.OverageMillicentsPerGBHour || got.Estimate.Billed {
		t.Fatalf("usage = %+v", got)
	}
	// Without a pricer the charge is every GB-hour at the overage rate.
	if got.Charge != (api.SandboxUsageCharge{AmountMillicents: 3 * api.OverageMillicentsPerGBHour,
		RateMillicentsPerGBHour: api.OverageMillicentsPerGBHour, Basis: "overage"}) {
		t.Fatalf("charge without a pricer = %+v", got.Charge)
	}
	// The pricer gets the session's billed MB-seconds and its answer is the charge.
	var priced int64
	want := api.SandboxUsageCharge{RateMillicentsPerGBHour: api.OverageMillicentsPerGBHour, Basis: "included", Billed: true}
	f.h.UsageCharge = func(_ context.Context, _ state.Account, mbSeconds int64) (api.SandboxUsageCharge, error) {
		priced = mbSeconds
		return want, nil
	}
	if code := f.call(t, f.h.Usage, pro(), http.MethodGet, target, "", sb.ID, &got); code != http.StatusOK ||
		got.Charge != want || priced != 2048*5400*api.AgentUsedRAMConversion {
		t.Fatalf("priced charge = %d %+v (priced %d MB-s)", code, got.Charge, priced)
	}
	f.h.UsageCharge = nil

	var p api.Problem
	other := state.Account{ID: "33333333-3333-3333-3333-333333333333", Plan: api.PlanPro}
	if code := f.call(t, f.h.Usage, other, http.MethodGet, target, "", sb.ID, &p); code != http.StatusNotFound {
		t.Fatalf("another account's session usage = %d %+v", code, p)
	}
}

func TestSandboxUsageEstimateMillicents(t *testing.T) {
	const gbh = 1024 * 3_600_000
	for _, tc := range []struct {
		name       string
		mbms, rate int64
		want       int64
	}{
		{"nothing", 0, 5000, 0},
		{"one GiB-hour", gbh, 5000, 5000},
		{"rounds down", gbh/5000 - 1, 5000, 0},
		{"one millicent", gbh / 5000, 5000, 1},
		{"no overflow on a huge record", math.MaxInt64, 5000, 12_509_998_964_918},
	} {
		if got := api.SandboxUsageEstimateMillicents(tc.mbms, tc.rate); got != tc.want {
			t.Errorf("%s: SandboxUsageEstimateMillicents(%d, %d) = %d, want %d", tc.name, tc.mbms, tc.rate, got, tc.want)
		}
	}
}
