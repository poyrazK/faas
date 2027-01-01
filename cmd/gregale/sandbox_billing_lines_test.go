package main_test

// adr: 20261214155209 amendment 1 — the CLI shows a session's charge, the
// month's sandbox running time and names sandbox usage rows.

import (
	"bytes"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxChargeText(t *testing.T) {
	rate := int64(api.OverageMillicentsPerGBHour)
	for _, tc := range []struct {
		name string
		u    api.SandboxUsage
		want string
	}{
		{"older apid: the estimate", api.SandboxUsage{Estimate: api.SandboxUsageEstimate{AmountMillicents: 15000, RateMillicentsPerGBHour: rate}},
			"$0.15 at $0.05/GB-hour, not billed"},
		{"included, shadow", api.SandboxUsage{Charge: api.SandboxUsageCharge{RateMillicentsPerGBHour: rate, Basis: "included"}},
			"$0, within your plan's included GB-hours (not billed yet)"},
		{"overage, live", api.SandboxUsage{Charge: api.SandboxUsageCharge{AmountMillicents: 25000, RateMillicentsPerGBHour: rate, Basis: "overage", Billed: true}},
			"$0.25 past your plan's included GB-hours, at $0.05/GB-hour"},
	} {
		if got := main.SandboxChargeText(tc.u); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestUsageSummaryShowsSandboxes(t *testing.T) {
	var buf bytes.Buffer
	main.RenderUsageSummary(&buf, api.UsageSummaryResponse{Month: "2026-12",
		Sandboxes: &api.SandboxUsageSummaryResponse{BillingMode: "live", Sessions: 3, GBHours: 1.5, ShadowGBHours: 0.25}})
	for _, want := range []string{"Sandboxes:    1.500 GB-hours across 3 sessions (in Used)", "Sandboxes:    0.250 GB-hours would have been billed (not billed)"} {
		if !strings.Contains(buf.String(), want) {
			t.Errorf("summary lacks %q:\n%s", want, buf.String())
		}
	}
	buf.Reset()
	main.RenderUsageSummary(&buf, api.UsageSummaryResponse{Month: "2026-12"})
	if strings.Contains(buf.String(), "Sandboxes:") {
		t.Errorf("summary without sandboxes shows them:\n%s", buf.String())
	}
}

func TestUsageRowNamesSandboxSessions(t *testing.T) {
	row := api.UsageResponse{AppID: "0b0e6a1c-2f6a-4c8e-9d43-000000000001", Kind: api.UsageKindSandbox}
	if got := main.UsageAppLabel(map[string]string{}, row); got != "sandbox 0b0e6a1c-2f6a-4c8e-9d43-000000000001" {
		t.Errorf("label = %q", got)
	}
}

// `gregale usage` totalled sandbox sessions as apps: "across 49 apps" on an
// account with no app (prod probe 2026-12-29).
func TestUsageTotalCountsSandboxSessionsApart(t *testing.T) {
	for _, tc := range []struct {
		apps, sandboxes int
		want            string
	}{
		{3, 0, "3 apps"},
		{1, 0, "1 app"},
		{0, 0, "0 apps"},
		{0, 49, "49 sandbox sessions"},
		{0, 1, "1 sandbox session"},
		{1, 2, "1 app and 2 sandbox sessions"},
		{2, 1, "2 apps and 1 sandbox session"},
	} {
		if got := main.UsageRowsCount(tc.apps, tc.sandboxes); got != tc.want {
			t.Errorf("UsageRowsCount(%d, %d) = %q, want %q", tc.apps, tc.sandboxes, got, tc.want)
		}
	}
}
