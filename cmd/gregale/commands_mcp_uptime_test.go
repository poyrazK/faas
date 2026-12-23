package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 20261209184217 — `mcp server uptime` reads mcp-status and prints the
// window and each day, with "-" for days too quiet to judge and the
// maintenance hours left out of availability.
func TestMCPUptimePrintsWindowAndDays(t *testing.T) {
	day := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	var gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/mcp-status") {
			http.NotFound(w, r)
			return
		}
		gotPath = r.URL.RequestURI()
		_ = json.NewEncoder(w).Encode(api.MCPServerStatusResponse{App: "search", Days: 2,
			Window: api.MCPServerStatusWindow{Calls: 210, Counted: 200, EnoughCalls: true, AvailabilityPercent: 99.5, ErrorPercent: 1.5, P50MS: 40, P95MS: 180, MaintenanceHours: 3},
			ByDay: []api.MCPServerStatusWindow{
				{Start: day, Calls: 5, Counted: 5},
				{Start: day.Add(24 * time.Hour), Calls: 205, Counted: 195, Refusals: 10, EnoughCalls: true, MaintenanceHours: 3, AvailabilityPercent: 99.49, ErrorPercent: 1.54, P50MS: 40, P95MS: 180},
			}})
	}))
	defer server.Close()
	clearCapabilityReleaseAll(t)
	t.Setenv("FAAS_API_MONETIZATION_ENABLED", "1")
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	t.Setenv("FAAS_COMPLETION_CACHE_PATH", filepath.Join(t.TempDir(), "cache.json"))

	code, out, stderr := runCLI(t, "mcp", "uptime", "--app", "search", "--days", "2")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if gotPath != "/v1/apps/search/mcp-status?days=2" {
		t.Errorf("path = %q", gotPath)
	}
	for _, want := range []string{
		"Uptime, last 2 days: 99.50% available, 1.50% errors, p50 40 ms, p95 180 ms over 210 calls (3 maintenance hours left out of availability)",
		"2026-12-09  5      -",
		"2026-12-10  205    99.49% (3h maint)",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if code, _, _ := runCLI(t, "mcp", "uptime", "--app", "search", "--days", "91"); code == 0 {
		t.Error("--days 91 accepted")
	}
}
