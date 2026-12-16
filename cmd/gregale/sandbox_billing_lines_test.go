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
	for _, want := range []string{"Sandboxes:     1.500 GB-hours across 3 sessions (in Used)", "Sandboxes:     0.250 GB-hours would have been billed (not billed)"} {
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
