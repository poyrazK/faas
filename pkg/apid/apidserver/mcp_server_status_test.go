package apidserver_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261209184217 — GET /v1/apps/{slug}/mcp-status is flag-gated, reads
// the app's recorded call hours over 1–90 UTC days and refuses other days.
func TestMCPServerStatusRoute(t *testing.T) {
	e := apidserver.Setup(t, api.PlanHobby)
	srv, store, acct := *e.S(), *e.Store(), *e.Acct()
	app, err := store.CreateApp(t.Context(), state.App{AccountID: acct.ID, Slug: "search", Type: state.AppTypeApp, Runtime: "node22", Status: state.AppActive})
	if err != nil {
		t.Fatal(err)
	}
	hour := time.Now().UTC().Truncate(time.Hour)
	hist := make([]int64, api.RequestAnalyticsLatencyBuckets)
	hist[5] = 30
	if err := store.AddAPIStatusHours(t.Context(), []state.APIStatusHour{{
		AppID: app.ID, AccountID: acct.ID, HourStart: hour,
		Calls: 40, AppErrors: 1, PlatformErrors: 1, Refusals: 8, LatencyHist: hist, LatencyMaxMS: 90,
	}}); err != nil {
		t.Fatal(err)
	}

	if res := e.Do(t, http.MethodGet, "/v1/apps/search/mcp-status", nil, nil); res.Code != http.StatusForbidden {
		t.Fatalf("flag off: %d %s", res.Code, res.Body)
	}
	srv.EnablePlatformFlagForAll(platformflags.MCPServerStatus)

	res := e.Do(t, http.MethodGet, "/v1/apps/search/mcp-status?days=2", nil, nil)
	if res.Code != http.StatusOK {
		t.Fatalf("status: %d %s", res.Code, res.Body)
	}
	var got api.MCPServerStatusResponse
	if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.App != "search" || got.Days != 2 || len(got.ByDay) != 2 {
		t.Fatalf("status = %+v", got)
	}
	if w := got.Window; w.Calls != 40 || w.Counted != 32 || w.PlatformErrors != 1 || w.AppErrors != 1 || w.P50MS == 0 {
		t.Fatalf("window = %+v", w)
	}
	if res := e.Do(t, http.MethodGet, "/v1/apps/search/mcp-status", nil, nil); res.Code != http.StatusOK {
		t.Fatalf("default days: %d %s", res.Code, res.Body)
	} else if err := json.Unmarshal(res.Body.Bytes(), &got); err != nil || got.Days != api.APIStatusDefaultDays {
		t.Fatalf("default days = %d, %v", got.Days, err)
	}
	for _, days := range []string{"0", "91", "x"} {
		if res := e.Do(t, http.MethodGet, "/v1/apps/search/mcp-status?days="+days, nil, nil); res.Code != http.StatusUnprocessableEntity {
			t.Errorf("days=%s: %d %s", days, res.Code, res.Body)
		}
	}
	if res := e.Do(t, http.MethodGet, "/v1/apps/missing/mcp-status", nil, nil); res.Code != http.StatusNotFound {
		t.Errorf("unknown app: %d", res.Code)
	}
}
