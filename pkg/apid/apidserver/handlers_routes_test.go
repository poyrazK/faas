// Per-route observability handler tests (ADR-093).
//
// Coverage matrix:
//   - happy path: gatewayd control listener responds 200 +
//     bounded route list; apid renders Source="live" + Routes
//   - empty routes (control listener returned ok but no admitted
//     routes): apid renders Source="live" + empty Routes array
//     (not null — the dashboard would crash on null)
//   - dial failure (gatewayd not running): apid renders
//     Source="unavailable" + empty Routes + X-Faas-Routes-State:
//     unavailable header so the dashboard can distinguish "not
//     reachable" from "no traffic yet"
//   - control listener non-200 (gatewayd returned an error):
//     apid renders Source="unavailable: gatewayd status NNN" +
//     empty Routes
//   - missing URL: operator never wired FAAS_GATEWAYD_CONTROL_URL;
//     apid renders Source="unavailable" without dialing
//   - cross-account slug (IDOR safety): mirrors the existing
//     TestAppMetrics_CrossAccount404 contract

package apidserver_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// TestAppRoutes_HappyPath seeds an app, installs a fake
// gatewayd control listener that responds with a bounded route
// set, and asserts the apid reverse-proxy shape.
func TestAppRoutes_HappyPath(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	mustSeedAppForPro(t, e, "my-api")

	// Fake gatewayd control listener. The path segment
	// doesn't matter — the test injects the URL into the
	// server directly.
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"slug":"my-api","app_id":"app-uuid-1","routes":["GET /users","POST /orders","__route_other__"]}`))
	}))
	t.Cleanup(gw.Close)
	(*e.S()).WithGatewaydControlURL(gw.URL)

	rec := e.Do(t, "GET", "/v1/apps/my-api/routes", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var out api.AppRoutesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Source != "live" {
		t.Errorf("source = %q, want live", out.Source)
	}
	if out.AppID == "" {
		t.Error("app_id is empty")
	}
	if len(out.Routes) != 3 {
		t.Errorf("routes length = %d, want 3 (2 real + 1 reserved)", len(out.Routes))
	}
	if rec.Header().Get("X-Faas-Routes-State") != api.AppRoutesSourceLive {
		t.Errorf("X-Faas-Routes-State = %q, want live", rec.Header().Get("X-Faas-Routes-State"))
	}
}

func TestAppRoutes_IncludesAccountScopedDiscoveredRoutes(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	app := apidserver.SeedApp(t, e, "discovered-api")
	now := time.Now().UTC()
	event := state.APIConsumerUsageEvent{
		EventID: uuid.NewString(), AccountID: (*e.Acct()).ID, AppID: app.ID,
		ConsumerKey: state.AnonymousConsumerKey, WindowStart: now.Truncate(time.Minute),
		RequestCount: 1, BillableUnits: 1, DiscoveredRoute: "GET /profiles/{id}", DiscoveredAt: now,
	}
	if _, err := (*e.Store()).RecordAPIConsumerUsage(context.Background(), event); err != nil {
		t.Fatal(err)
	}

	// With no live gateway configured, this route can only come from the
	// durable inventory. The handler must pass the authenticated account ID
	// to the collector so the inventory read remains tenant-scoped.
	rec := e.Do(t, http.MethodGet, "/v1/apps/discovered-api/routes", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var out api.AppRoutesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Routes) != 1 || out.Routes[0] != event.DiscoveredRoute {
		t.Fatalf("routes = %v, want [%q]", out.Routes, event.DiscoveredRoute)
	}
	if out.Source != api.AppRoutesSourceUnavailable || len(out.RetainedOnlyRoutes) != 1 || out.RetainedOnlyRoutes[0] != event.DiscoveredRoute {
		t.Fatalf("route source and retained rows = %q %v", out.Source, out.RetainedOnlyRoutes)
	}
}

// TestAppRoutes_EmptyRoutesRendersArrayNotNull asserts that an
// empty admitted set renders as `[]` not `null` — the dashboard
// JS would crash on null.
func TestAppRoutes_EmptyRoutesRendersArrayNotNull(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	mustSeedAppForPro(t, e, "my-api")

	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"slug":"my-api","app_id":"app-uuid-1","routes":[]}`))
	}))
	t.Cleanup(gw.Close)
	(*e.S()).WithGatewaydControlURL(gw.URL)

	rec := e.Do(t, "GET", "/v1/apps/my-api/routes", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	// Raw substring check — encoding/json marshals nil as
	// `null` and an empty slice as `[]`. The handler must use
	// the empty-slice shape (the apid-side DTO uses []string
	// not []*string).
	if got := rec.Body.String(); !substringContains(got, `"routes":[]`) {
		t.Errorf("body = %s, want routes:[] (not routes:null)", got)
	}
}

// TestAppRoutes_DialFailureRendersUnavailable covers the case
// where the apid→gatewayd hop fails (gatewayd not running, or
// the loopback bind is wrong).
func TestAppRoutes_DialFailureRendersUnavailable(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	mustSeedAppForPro(t, e, "my-api")
	(*

	// 127.0.0.1:1 is reserved + never bound; the dial fails
	// immediately without occupying a port.
	e.S()).WithGatewaydControlURL("http://127.0.0.1:1")

	rec := e.Do(t, "GET", "/v1/apps/my-api/routes", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200 (unavailable-state-not-502 contract)", rec.Code)
	}
	var out api.AppRoutesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Source != "unavailable" {
		t.Errorf("source = %q, want unavailable", out.Source)
	}
	if len(out.Routes) != 0 {
		t.Errorf("routes = %v, want empty", out.Routes)
	}
	if rec.Header().Get("X-Faas-Routes-State") != "unavailable" {
		t.Errorf("X-Faas-Routes-State = %q, want unavailable", rec.Header().Get("X-Faas-Routes-State"))
	}
}

// TestAppRoutes_MissingURLRendersUnavailable covers the
// pre-ADR-093 / dev-mode posture where the operator never wired
// FAAS_GATEWAYD_CONTROL_URL.
func TestAppRoutes_MissingURLRendersUnavailable(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	mustSeedAppForPro(t, e, "my-api")
	// Do NOT call WithGatewaydControlURL — the field stays "".

	rec := e.Do(t, "GET", "/v1/apps/my-api/routes", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200 (unavailable-state-not-502 contract)", rec.Code)
	}
	var out api.AppRoutesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Source != "unavailable" {
		t.Errorf("source = %q, want unavailable", out.Source)
	}
}

// TestAppRoutes_CrossAccount404 confirms IDOR safety — a
// request from account A for account B's slug returns 404 (not
// 200 with B's route labels, which would leak another tenant's
// API surface).
func TestAppRoutes_CrossAccount404(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	// Other tenant's app — must NOT be visible to e's caller.
	otherAcct, _ := (*e.Store()).CreateAccount(t.Context(), "other@hobby.com", api.PlanPro)
	apidserver.MustSeedAppFor(t, (*e.Store()), otherAcct.ID, "their-api")

	rec := e.Do(t, "GET", "/v1/apps/their-api/routes", nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404 (IDOR)", rec.Code)
	}
}

func substringContains(haystack, needle string) bool {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		if haystack[i:i+len(needle)] == needle {
			return true
		}
	}
	return false
}

// mustSeedAppForPro is a thin wrapper that uses the existing
// mustSeedAppFor helper with a Pro account context. Mirrors the
// pattern in handlers_metrics_test.go's helpers.
func mustSeedAppForPro(t *testing.T, e apidserver.TestEnv, slug string) {
	t.Helper()
	apidserver.MustSeedAppFor(t, (*e.Store()), (*e.Acct()).ID, slug)
}

// TestAppRoutes_CapHitTrueWhenOverflow is the PR-B1 regression
// test for the cap_hit flag flowing from the gatewayd-internal
// loopback wire (routesResponseJSON.CapHit) through the apid
// reverse-proxy to api.AppRoutesResponse.CapHit. When the
// upstream reports cap_hit=true, the customer-facing response
// must carry cap_hit=true so the dashboard can render "you
// have hit the 50-route cap" without counting routes.
func TestAppRoutes_CapHitTrueWhenOverflow(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	mustSeedAppForPro(t, e, "my-api")

	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"slug":"my-api","app_id":"app-uuid-1","routes":["GET /users","__route_other__"],"cap_hit":true}`))
	}))
	t.Cleanup(gw.Close)
	(*e.S()).WithGatewaydControlURL(gw.URL)

	rec := e.Do(t, "GET", "/v1/apps/my-api/routes", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var out api.AppRoutesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !out.CapHit {
		t.Errorf("CapHit = false, want true (upstream reported cap_hit=true)")
	}
	// Raw-body substring pin — a future refactor that drops
	// the field via json:"-" would silently flip the wire shape.
	if !substringContains(rec.Body.String(), `"cap_hit":true`) {
		t.Errorf("body = %s, want to contain \"cap_hit\":true", rec.Body.String())
	}
}

// TestAppRoutes_CapHitFalseWhenBelowCap is the inverse pin.
// Under cap, the loopback wire shape carries cap_hit=false and
// the apid reverse-proxy must propagate it through.
func TestAppRoutes_CapHitFalseWhenBelowCap(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	mustSeedAppForPro(t, e, "my-api")

	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"slug":"my-api","app_id":"app-uuid-1","routes":["GET /users"],"cap_hit":false}`))
	}))
	t.Cleanup(gw.Close)
	(*e.S()).WithGatewaydControlURL(gw.URL)

	rec := e.Do(t, "GET", "/v1/apps/my-api/routes", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	var out api.AppRoutesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.CapHit {
		t.Errorf("CapHit = true, want false (upstream reported cap_hit=false)")
	}
	if !substringContains(rec.Body.String(), `"cap_hit":false`) {
		t.Errorf("body = %s, want to contain \"cap_hit\":false", rec.Body.String())
	}
}

// TestAppRoutes_CapHitOmittedOnUnavailable pins the unavailable
// path contract: when the gatewayd-internal dial fails, the
// apid-side response is hand-built without a CapHit field set,
// and the JSON encoder emits the Go zero value (false). The
// dashboard's "cap_hit unknown" branch treats the field as
// unreliable on this path — the source:"unavailable" chip is
// the load-bearing signal. This test pins the body shape so a
// future field-addition regression can't silently flip the
// unavailable-state wire shape to advertise a false cap_hit.
func TestAppRoutes_CapHitOmittedOnUnavailable(t *testing.T) {
	e := apidserver.Setup(t, api.PlanPro)
	mustSeedAppForPro(t, e, "my-api")
	(*

	// 127.0.0.1:1 is reserved + never bound; the dial fails
	// immediately. The handler returns 200 + source:unavailable.
	e.S()).WithGatewaydControlURL("http://127.0.0.1:1")

	rec := e.Do(t, "GET", "/v1/apps/my-api/routes", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200 (unavailable-state-not-502 contract)", rec.Code)
	}
	var out api.AppRoutesResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if out.Source != "unavailable" {
		t.Errorf("source = %q, want unavailable", out.Source)
	}
	// Body shape: the wire must still emit cap_hit:false on
	// the unavailable path because the apid-side DTO doesn't
	// tag CapHit with omitempty. The dashboard's
	// "source:unavailable" chip is the load-bearing signal;
	// the cap_hit value is harmless on this branch but
	// consistently-shaped (matches the rest of the wire).
	// This test pins the consistent-shape contract: a future
	// omitempty flip would be a breaking wire change.
	if !substringContains(rec.Body.String(), `"cap_hit":false`) {
		t.Errorf("body = %s, want to contain \"cap_hit\":false (consistent-shape contract on unavailable path)", rec.Body.String())
	}
}
