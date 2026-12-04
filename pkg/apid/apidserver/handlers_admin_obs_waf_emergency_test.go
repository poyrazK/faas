package apidserver_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

// adr: 20261202210153 amendment 2 — the operator WAF emergency report. The
// test server has no Prometheus, so it is not_configured with its lists
// present and empty; the default window is 24h, and a bad window is a 400
// with the bound, the value and the docs.
func TestObsWAFEmergencyReport(t *testing.T) {
	e := apidserver.NewObsEnv(t, api.ScopesAdminOnly, "ops@faas.dev", "ops@faas.dev")
	rec := e.DoOperator(t, http.MethodGet, "/v1/admin/obs/waf-emergency", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d body=%s", rec.Code, rec.Body.String())
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q", cc)
	}
	var r api.ObsWAFEmergencyResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
		t.Fatal(err)
	}
	if r.Source != "not_configured" || r.Window != "24h0m0s" || r.Rules == nil || r.Checks.SkippedBy == nil {
		t.Fatalf("report = %+v", r)
	}
	for _, tc := range []struct {
		window          string
		limit, observed int64
	}{{"1m", 300, 60}, {"200h", 604800, 720000}, {"soon", 0, 0}} {
		rec := e.DoOperator(t, http.MethodGet, "/v1/admin/obs/waf-emergency?window="+tc.window, nil, nil)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("window=%s status %d", tc.window, rec.Code)
		}
		var p api.Problem
		if err := json.Unmarshal(rec.Body.Bytes(), &p); err != nil {
			t.Fatal(err)
		}
		if p.DocsURL != api.ObsWAFEmergencyDocsURL || !strings.Contains(p.Detail, `"`+tc.window+`"`) {
			t.Fatalf("window=%s problem = %+v", tc.window, p)
		}
		if tc.limit != 0 && (p.Limit == nil || *p.Limit != tc.limit || p.Observed == nil || *p.Observed != tc.observed) {
			t.Fatalf("window=%s limit/observed = %v/%v", tc.window, p.Limit, p.Observed)
		}
	}
}
