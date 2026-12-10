package apidserver_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/promql"
	"github.com/onebox-faas/faas/pkg/state"
)

// adr: 20261202210153 — decision 6 over HTTP: an app sees the active
// emergency rules (never their SecLang) and excludes or includes one; an
// unknown or malformed rule is refused and exclusions are idempotent.
func TestEdgeWAFEmergencyExclusionsAPI(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	slug := apidserver.MustSeedEdgeRuleApp(t, e, "wafemergency")
	raw, err := json.Marshal(api.EdgeWAFEmergencyRuleSet{Rules: []api.EdgeWAFEmergencyRule{
		{ID: "GM-0001", Title: "Log4Shell JNDI lookup", Reference: "CVE-2021-44228", Mode: api.EdgeWAFEmergencyModeBlock,
			Rule: `SecRule REQUEST_HEADERS "@contains ${jndi:" "id:10001,phase:1"`},
		{ID: "GM-0002", Title: "retired", Reference: "CVE-2020-0001", Mode: api.EdgeWAFEmergencyModeOff,
			Rule: `SecRule ARGS "@rx x" "id:10002,phase:1"`},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := (*(*e.S()).RuntimeConfig()).Apply(api.EdgeWAFEmergencyRulesKey, raw); err != nil {
		t.Fatalf("apply %s: %v", api.EdgeWAFEmergencyRulesKey, err)
	}

	view := func(method, path string, want int) api.EdgeWAFEmergencyAppResponse {
		t.Helper()
		rec := e.Do(t, method, path, nil, nil)
		var out api.EdgeWAFEmergencyAppResponse
		if rec.Code != want {
			t.Fatalf("%s %s = %d %s, want %d", method, path, rec.Code, rec.Body.String(), want)
		}
		if want == http.StatusOK {
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatal(err)
			}
		}
		return out
	}
	base := "/v1/apps/" + slug + "/edge-rules/waf-emergency"

	got := view("GET", base, http.StatusOK)
	if len(got.Rules) != 1 || got.Rules[0].ID != "GM-0001" || got.Rules[0].Excluded || got.Rules[0].Mode != "block" ||
		len(got.Exclusions) != 0 || got.MaxExclusions != api.EdgeWAFEmergencyRulesMax {
		t.Fatalf("view = %+v, want only the active rule", got)
	}
	if rec := e.Do(t, "GET", base, nil, nil); strings.Contains(rec.Body.String(), "SecRule") {
		t.Fatalf("view leaks SecLang: %s", rec.Body.String())
	}

	for range 2 {
		got = view("PUT", base+"/GM-0001/exclusion", http.StatusOK)
		if !got.Rules[0].Excluded || !slices.Equal(got.Exclusions, []string{"GM-0001"}) {
			t.Fatalf("after exclude = %+v", got)
		}
	}
	store := *e.Store()
	app, err := store.AppBySlug(t.Context(), slug)
	if err != nil {
		t.Fatal(err)
	}
	var exclusions state.WAFEmergencyExclusionStore = store
	if rows, err := exclusions.ListAppWAFEmergencyExclusions(t.Context(), app.ID); err != nil || len(rows) != 1 || rows[0].CreatedBy != app.AccountID {
		t.Fatalf("stored = %+v, %v", rows, err)
	}

	view("PUT", base+"/GM-0042/exclusion", http.StatusNotFound)
	view("PUT", base+"/CRS-942100/exclusion", http.StatusBadRequest)

	got = view("DELETE", base+"/GM-0001/exclusion", http.StatusOK)
	if got.Rules[0].Excluded || len(got.Exclusions) != 0 {
		t.Fatalf("after include = %+v", got)
	}
	view("DELETE", base+"/GM-0001/exclusion", http.StatusOK)

	// Customers see the rules the gateways run: once the gateways report
	// that they refused every stored version, the view lists no rule. A
	// customer may still exclude a stored rule ahead of the rollout.
	if err := store.RecordRuntimeConfigApplyReceipt(t.Context(), state.RuntimeConfigApplyReceipt{
		Key: api.EdgeWAFEmergencyRulesKey, Daemon: "gatewayd-internal", Instance: "gw-1", Version: 1,
		Status: state.RuntimeConfigReceiptFailed, Error: "compile WAF emergency rules: bad regex",
	}); err != nil {
		t.Fatal(err)
	}
	if got := view("GET", base, http.StatusOK); len(got.Rules) != 0 {
		t.Fatalf("view after the gateways refused the set = %+v, want no rules", got.Rules)
	}
	if got := view("PUT", base+"/GM-0001/exclusion", http.StatusOK); !slices.Equal(got.Exclusions, []string{"GM-0001"}) {
		t.Fatalf("exclude a stored rule the gateways do not run yet = %+v", got)
	}
	view("PUT", base+"/GM-0042/exclusion", http.StatusNotFound)
}

// adr: 20261202210153 amendment 3 — the list carries each active rule's
// matches on the app over ?window from the gateways' per-app counter; no
// metrics store leaves them unread (not_configured), and a window outside
// 1h|24h|7d is refused.
func TestEdgeWAFEmergencyListMatches(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	slug := apidserver.MustSeedEdgeRuleApp(t, e, "wafemergencym")
	raw, err := json.Marshal(api.EdgeWAFEmergencyRuleSet{Rules: []api.EdgeWAFEmergencyRule{
		{ID: "GM-0001", Title: "Log4Shell JNDI lookup", Reference: "CVE-2021-44228", Mode: api.EdgeWAFEmergencyModeBlock,
			Rule: `SecRule REQUEST_HEADERS "@contains ${jndi:" "id:10001,phase:1"`},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := (*(*e.S()).RuntimeConfig()).Apply(api.EdgeWAFEmergencyRulesKey, raw); err != nil {
		t.Fatal(err)
	}
	base := "/v1/apps/" + slug + "/edge-rules/waf-emergency"
	get := func(path string) api.EdgeWAFEmergencyAppResponse {
		t.Helper()
		rec := e.Do(t, "GET", path, nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s = %d %s", path, rec.Code, rec.Body.String())
		}
		var out api.EdgeWAFEmergencyAppResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := get(base); got.Window != "24h" || got.Matches != api.EdgeWAFEmergencyMatchesNotConfigured || got.Rules[0].Blocked != 0 {
		t.Fatalf("without Prometheus = %+v", got)
	}

	var query string
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		query = r.FormValue("query")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[` +
			`{"metric":{"rule":"GM-0001","action":"blocked"},"value":[1,"41.6"]},` +
			`{"metric":{"rule":"GM-0001","action":"observed"},"value":[1,"3"]},` +
			`{"metric":{"rule":"GM-0009","action":"blocked"},"value":[1,"7"]}]}}`))
	}))
	t.Cleanup(prom.Close)
	*(*e.S()).PromqlClient() = promql.NewClient(prom.URL, prom.Client())
	got := get(base + "?window=7d")
	if got.Window != "7d" || got.Matches != api.EdgeWAFEmergencyMatchesObserved || len(got.Rules) != 1 ||
		got.Rules[0].Blocked != 42 || got.Rules[0].Observed != 3 {
		t.Fatalf("with Prometheus = %+v", got)
	}
	app, err := (*e.Store()).AppBySlug(t.Context(), slug)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(query, `app="`+app.ID+`"`) || !strings.Contains(query, "[7d]") {
		t.Fatalf("query = %s", query)
	}

	if rec := e.Do(t, "GET", base+"?window=2d", nil, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("window=2d = %d", rec.Code)
	}
	// An exclude answers with the list, without reading the counts.
	if rec := e.Do(t, "PUT", base+"/GM-0001/exclusion", nil, nil); rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), `"matches"`) {
		t.Fatalf("exclude = %d %s", rec.Code, rec.Body.String())
	}
}
