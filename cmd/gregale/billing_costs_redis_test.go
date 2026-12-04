package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/financial"
)

// billing costs marks the account's Redis caches and totals them, so a
// cache's cost is visible on its own line (ADR-20261116192126 amendment 4).
func TestBillingCostsMarksRedisCaches(t *testing.T) {
	report := api.FinancialCostsResponse{
		Currency: "USD", KnownUsageMillicents: 150_000, InvoiceReconciliation: "not_reconciled",
		RedisCacheAppIDs: []string{"cache-1"},
		Meters: []api.FinancialMeterCosts{{Meter: "compute", Accrued: financial.ContractCosts{Contracts: []financial.MeterCost{{
			Price: financial.Price{Unit: "gb_hour"},
			Allocations: []financial.Allocation{
				{Attribution: financial.Attribution{AppID: "app-1", Name: "web"}, Quantity: 20, NetMillicents: 100_000},
				{Attribution: financial.Attribution{AppID: "cache-1", Name: "sessions"}, Quantity: 10, NetMillicents: 50_000},
			},
		}}}}},
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/billing/costs" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(report)
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	stdout, restore := main.CaptureStdout(t)
	defer restore()
	stderr, restoreErr := main.CaptureStderr(t)
	defer restoreErr()
	if code := main.CmdBilling([]string{"costs", "--month", "2026-09"}); code != 0 {
		t.Fatalf("exit=%d stderr=%s", code, stderr)
	}
	out := stdout.String()
	if !strings.Contains(out, "sessions (Redis cache)") || strings.Contains(out, "web (Redis cache)") {
		t.Fatalf("cache rows not marked:\n%s", out)
	}
	if !strings.Contains(out, "Redis caches: USD 0.50 of the known usage") {
		t.Fatalf("no cache subtotal:\n%s", out)
	}
}
