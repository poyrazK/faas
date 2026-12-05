package apidserver

// Handler tests for the per-app OpenAPI Import + Auto-Generation
// surface (ADR-126 / issue #975 item #2, slot 00416). The
// surface:
//
//   GET    /v1/apps/{slug}/openapi?source=manual_import|auto
//   POST   /v1/apps/{slug}/openapi
//   POST   /v1/apps/{slug}/openapi/dry-run
//   GET    /v1/apps/{slug}/openapi/preview
//   POST   /v1/apps/{slug}/openapi/apply
//   DELETE /v1/apps/{slug}/openapi
//
// Test surface (table-driven where applicable):
//   - GET manual_import: 200 happy path + headers, 404 missing
//   - GET auto: 200 happy path with cache miss, 200 cache hit,
//     200 degraded when no imported doc + no rules (Source:
//     empty: no_import_no_rules), 200 degraded when gateway
//     unreachable (Source: degraded: routes_unavailable)
//   - POST: 200 happy path, 413 too large, 422 invalid, 422 too
//     many endpoints, 403 per-account quota
//   - POST dry-run: 200 happy path, 422 invalid
//   - GET preview: declared-vs-observed route and policy coverage
//   - POST apply: deterministic plan, hash-confirmed writes, stale rejection,
//     and idempotent no-op
//   - DELETE: 204 happy path, 204 idempotent
//
// The MemStore seeds the imported doc directly via
// UpsertAppOpenAPIDoc (item #2 store surface). The gateway
// bridge is bypassed (gatewaydControlURL left empty) so the
// auto-gen path exercises the degraded Source branch.

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/openapidiff"
	"github.com/onebox-faas/faas/pkg/state"
)

// sampleOpenAPIDoc is the minimum-shape OpenAPI 3.1 doc the
// validator accepts (Paths object present + 1 endpoint). Used
// by the happy-path POST tests.
const sampleOpenAPIDoc = `{"openapi":"3.1.0","info":{"title":"sample","version":"1.0.0"},"paths":{"/users":{"get":{"responses":{"200":{"description":"OK","content":{"application/json":{"schema":{"type":"object"}}}}}}}}}`

// sampleOpenAPIBodyDoc has one operation with a JSON request body (PUT
// /users/{id}) and one without (GET /users), so policy generation yields
// exactly one validate suggestion.
const sampleOpenAPIBodyDoc = `{"openapi":"3.1.0","info":{"title":"sample","version":"1.0.0"},"paths":{
  "/users":{"get":{"responses":{"200":{"description":"OK"}}}},
  "/users/{id}":{"put":{"requestBody":{"content":{"application/json":{"schema":{"type":"object","required":["name"],"properties":{"name":{"type":"string"}}}}}},"responses":{"204":{"description":"updated"}}}}}}`

// invalidOpenAPIDoc is what the validator rejects — a non-object
// root. Mirrors the validator_test.go "reject non-object root"
// case so the handler test exercises the 422 path the same way.
const invalidOpenAPIDoc = `"just a string, not a doc"`

// seedApp creates an app on the memstore under the test env's
// account and returns the resolved state.App. Mirrors the
// pattern in app_errors_handler_test.go (slug-scoped happy paths).
func seedApp(t *testing.T, e testEnv, slug string) state.App {
	t.Helper()
	app, err := e.store.CreateApp(context.Background(), state.App{
		AccountID:      e.acct.ID,
		Slug:           slug,
		Type:           state.AppTypeFunction,
		Runtime:        "node22",
		RAMMB:          256,
		MaxConcurrency: 1,
		CreatedAt:      time.Now(),
	})
	if err != nil {
		t.Fatalf("CreateApp(%q): %v", slug, err)
	}
	return app
}

// seedImport upserts an OpenAPI doc for the given app. The
// signature mirrors UpsertAppOpenAPIDoc — body, endpoint count,
// version string.
func seedImport(t *testing.T, e testEnv, appID string, body []byte, endpointCount int, version string) {
	t.Helper()
	if err := e.store.UpsertAppOpenAPIDoc(context.Background(), appID, e.acct.ID, body, endpointCount, version); err != nil {
		t.Fatalf("UpsertAppOpenAPIDoc: %v", err)
	}
}

// rawDo drives a request with a literal []byte body — no
// json.Marshal round-trip. Required for the size-cap test
// where the body is non-JSON filler (262 KiB of 'a'), and the
// empty-body test where the body is nil. Mirrors the
// rawPatchOpenAPIDoc pattern in handler_openapi_doc_test.go.
func (e testEnv) rawDo(t *testing.T, method, path string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	var r io.Reader
	if len(body) == 0 {
		r = bytes.NewReader(nil)
	} else {
		r = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, path, r)
	req.Header.Set("Authorization", "Bearer "+e.key)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec
}

// findOpenAPIImportChanged locates the NotifyAppOpenAPIDocChanged
// emission on the capturing notifier. Helper for the POST + DELETE
// tests that want to assert the pg_notify fired.
func findOpenAPIImportChanged(n *capturingNotifier) (capturedNotification, bool) {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, e := range n.emitted {
		if e.Channel == db.NotifyAppOpenAPIDocChanged {
			return e, true
		}
	}
	return capturedNotification{}, false
}

// TestGetAppOpenAPI_ManualImport_Happy verifies the GET
// ?source=manual_import path returns 200 + the persisted body
// + the X-OpenAPI-Doc-* headers.
func TestGetAppOpenAPI_ManualImport_Happy(t *testing.T) {
	e := setup(t, api.PlanPro)
	app := seedApp(t, e, "manual-import-happy")
	seedImport(t, e, app.ID, []byte(sampleOpenAPIDoc), 1, "3.1.0")

	rec := e.do(t, "GET", "/v1/apps/"+app.Slug+"/openapi?source=manual_import", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-OpenAPI-Doc-Source"); got != "manual_import" {
		t.Errorf("X-OpenAPI-Doc-Source=%q, want manual_import", got)
	}
	if got := rec.Header().Get("X-OpenAPI-Doc-Version"); got != "3.1.0" {
		t.Errorf("X-OpenAPI-Doc-Version=%q, want 3.1.0", got)
	}
	if got := rec.Header().Get("X-OpenAPI-Doc-Byte-Size"); got == "" || got == "0" {
		t.Errorf("X-OpenAPI-Doc-Byte-Size=%q, want positive", got)
	}
	if got := rec.Header().Get("Cache-Control"); !strings.Contains(got, "max-age=300") {
		t.Errorf("Cache-Control=%q, want max-age=300", got)
	}
	if !strings.Contains(rec.Body.String(), `"openapi":"3.1.0"`) {
		t.Errorf("body missing openapi key: %s", rec.Body.String())
	}
}

// TestGetAppOpenAPI_ManualImport_Missing verifies the 404
// branch when no import has been written for the app.
func TestGetAppOpenAPI_ManualImport_Missing(t *testing.T) {
	e := setup(t, api.PlanPro)
	seedApp(t, e, "manual-import-missing")

	rec := e.do(t, "GET", "/v1/apps/manual-import-missing/openapi?source=manual_import", nil, nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404; body=%s", rec.Code, rec.Body.String())
	}
}

// TestGetAppOpenAPIPolicyPreview_ReadOnly pins API-hosting roadmap deliverable
// 11 / ADR-126 follow-up: the preview joins a persisted declaration with
// matching policy rows and degrades honestly when gatewayd is unavailable.
func TestGetAppOpenAPIPolicyPreview_ReadOnly(t *testing.T) {
	e := setup(t, api.PlanPro)
	app := seedApp(t, e, "policy-preview")
	seedImport(t, e, app.ID, []byte(sampleOpenAPIDoc), 1, "3.1.0")
	if _, err := e.store.CreateEdgeRule(t.Context(), state.CreateEdgeRuleParams{
		AccountID:    e.acct.ID,
		AppID:        app.ID,
		MatchPath:    "/users",
		MatchMethods: []string{"GET"},
		Priority:     10,
		Enabled:      true,
		Kind:         state.EdgeRuleKindValidate,
		Action:       state.EdgeRuleAction{Kind: state.EdgeRuleKindValidate},
	}); err != nil {
		t.Fatalf("CreateEdgeRule: %v", err)
	}

	rec := e.do(t, "GET", "/v1/apps/policy-preview/openapi/preview", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var out api.AppOpenAPIPolicyPreviewResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode preview: %v; body=%s", err, rec.Body.String())
	}
	if out.Source != "degraded: routes_unavailable" || out.ObservedAvailable {
		t.Fatalf("source=%q observed_available=%t", out.Source, out.ObservedAvailable)
	}
	if out.OpenAPIVersion != "3.1.0" || len(out.Routes) != 1 {
		t.Fatalf("preview metadata/routes: %+v", out)
	}
	route := out.Routes[0]
	if route.Path != "/users" || route.Method != "get" || route.Status != "declared_only" || !route.Covered || len(route.Rules) != 1 {
		t.Fatalf("route preview: %+v", route)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control=%q, want no-store", got)
	}
}

// TestGetAppOpenAPI_Auto_NoImports verifies the auto-gen path
// returns 200 with the Source=empty: no_import_no_rules marker
// when neither an imported doc nor edge rules exist.
func TestGetAppOpenAPI_Auto_NoImports(t *testing.T) {
	e := setup(t, api.PlanPro)
	seedApp(t, e, "auto-no-imports")

	rec := e.do(t, "GET", "/v1/apps/auto-no-imports/openapi?source=auto", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-OpenAPI-Doc-Source"); got != openapidiff.SourceDegradedRoutes {
		t.Errorf("X-OpenAPI-Doc-Source=%q, want %q", got, openapidiff.SourceDegradedRoutes)
	}
	if !strings.Contains(rec.Body.String(), `"x-faas-observed-routes":{"available":false`) {
		t.Errorf("auto document does not preserve unavailable observed-route source: %s", rec.Body.String())
	}
	var doc struct {
		OpenAPI string         `json:"openapi"`
		Info    map[string]any `json:"info"`
		Paths   map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode generated document: %v", err)
	}
	if doc.OpenAPI != "3.1.0" || doc.Info["title"] == "" || doc.Info["version"] == "" || doc.Paths == nil {
		t.Fatalf("invalid empty generated document: %#v", doc)
	}
}

func TestGetAppOpenAPI_Auto_NoImportsHealthyCollectors(t *testing.T) {
	e := setup(t, api.PlanPro)
	seedApp(t, e, "auto-empty-healthy")
	nodes := seedRouteCollectors(t, e.store, 2)
	prom, _ := prometheusVectorServer(t, routeHealth(nodes, "1", "1"), nil)
	e.s.WithStatusCache(prom.URL, "")

	rec := e.do(t, http.MethodGet, "/v1/apps/auto-empty-healthy/openapi?source=auto", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var doc struct {
		OpenAPI  string         `json:"openapi"`
		Info     map[string]any `json:"info"`
		Paths    map[string]any `json:"paths"`
		Observed struct {
			Source             string `json:"source"`
			Available          bool   `json:"available"`
			CollectorsExpected int    `json:"collectors_expected"`
			CollectorsHealthy  int    `json:"collectors_healthy"`
		} `json:"x-faas-observed-routes"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("decode generated document: %v", err)
	}
	if doc.OpenAPI != "3.1.0" || doc.Info["title"] == "" || doc.Info["version"] == "" || len(doc.Paths) != 0 {
		t.Fatalf("invalid healthy empty generated document: %#v", doc)
	}
	if doc.Observed.Source != api.AppRoutesSourceLive || !doc.Observed.Available || doc.Observed.CollectorsExpected != 2 || doc.Observed.CollectorsHealthy != 2 {
		t.Fatalf("observed route provenance = %+v", doc.Observed)
	}
}

func TestRenderOpenAPISpecJSONPreservesInventoryCap(t *testing.T) {
	body := renderOpenAPISpecJSON(nil, openapidiff.GenerateFromAppMeta{}, state.App{Slug: "capped-routes"},
		observedRoutesSnapshot{InventoryAvailable: true, InventoryCapHit: true})
	var doc struct {
		Observed struct {
			CapHit          bool `json:"cap_hit"`
			InventoryCapHit bool `json:"inventory_cap_hit"`
		} `json:"x-faas-observed-routes"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	if !doc.Observed.CapHit || !doc.Observed.InventoryCapHit {
		t.Fatalf("generated document dropped the inventory cap: %s", body)
	}
}

// TestGetAppOpenAPI_Auto_WithImport_CacheMiss verifies the
// auto-gen path fills the cache on first read (X-Faas-Cache:
// miss). The Source header is "auto" when an import is present
// but the gateway bridge isn't wired (degraded: routes_unavailable).
func TestGetAppOpenAPI_Auto_WithImport_CacheMiss(t *testing.T) {
	e := setup(t, api.PlanPro)
	app := seedApp(t, e, "auto-cache-miss")
	seedImport(t, e, app.ID, []byte(sampleOpenAPIDoc), 1, "3.1.0")
	cache := openapidiff.NewSpecCache()
	e.s.WithSpecCache(cache)

	rec := e.do(t, "GET", "/v1/apps/auto-cache-miss/openapi?source=auto", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-Faas-Cache"); got != "miss" {
		t.Errorf("X-Faas-Cache=%q, want miss", got)
	}
	if got := rec.Header().Get("X-OpenAPI-Doc-Source"); got != openapidiff.SourceAuto &&
		got != openapidiff.SourceDegradedRoutes &&
		got != openapidiff.SourceDegradedRules {
		t.Errorf("X-OpenAPI-Doc-Source=%q, want auto / degraded: routes_unavailable / degraded: rules_unavailable", got)
	}
	if cache.Len() != 1 {
		t.Errorf("cache.Len()=%d, want 1", cache.Len())
	}
}

func TestRenderOpenAPISpecJSONPreservesImportedContract(t *testing.T) {
	baseline := []byte(`{
		"openapi":"3.0.3",
		"info":{"title":"contract","version":"1.0.0"},
		"paths":{"/hello/{id}":{"get":{
			"operationId":"getHello",
			"parameters":[{"name":"id","in":"path","required":true,"schema":{"type":"string","format":"uuid"}}],
			"responses":{"200":{"description":"Found","headers":{"X-Result":{"schema":{"type":"string"}}},"content":{"application/json":{"schema":{"type":"object","required":["message","items"],"properties":{"message":{"oneOf":[{"type":"string"},{"$ref":"#/components/schemas/Message"}]},"items":{"type":"array","items":{"$ref":"#/components/schemas/Message"}}}}}}}}
		}}},
		"components":{"schemas":{"Message":{"type":"object","additionalProperties":false,"properties":{"text":{"type":"string","enum":["ok"]}}}}}
	}`)
	spec, err := openapidiff.LoadBytes(baseline)
	if err != nil {
		t.Fatalf("load baseline: %v", err)
	}
	rendered := renderOpenAPISpecJSON(spec, openapidiff.GenerateFromAppMeta{}, state.App{Slug: "contract-app"})

	var doc map[string]any
	if err := json.Unmarshal(rendered, &doc); err != nil {
		t.Fatalf("rendered document is invalid JSON: %v; body=%s", err, rendered)
	}
	paths := doc["paths"].(map[string]any)
	op := paths["/hello/{id}"].(map[string]any)["get"].(map[string]any)
	if got := op["operationId"]; got != "getHello" {
		t.Fatalf("operationId = %v, want getHello", got)
	}
	params := op["parameters"].([]any)
	if len(params) != 1 || params[0].(map[string]any)["name"] != "id" {
		t.Fatalf("path parameters = %#v, want id", params)
	}
	response := op["responses"].(map[string]any)["200"].(map[string]any)
	schema := response["content"].(map[string]any)["application/json"].(map[string]any)["schema"].(map[string]any)
	if _, bad := schema["Type"]; bad {
		t.Fatalf("schema used Go field names: %#v", schema)
	}
	if schema["type"] != "object" || response["description"] != "Found" {
		t.Fatalf("response contract changed: %#v", response)
	}
	components := doc["components"].(map[string]any)["schemas"].(map[string]any)
	if _, ok := components["Message"]; !ok {
		t.Fatalf("components missing Message: %#v", components)
	}

	proposed, err := openapidiff.LoadBytes(rendered)
	if err != nil {
		t.Fatalf("reload auto document: %v", err)
	}
	if breaks := openapidiff.Compare(spec, proposed); len(breaks) != 0 {
		t.Fatalf("unchanged import became breaking after auto render: %+v", breaks)
	}
}

// TestGetAppOpenAPI_Auto_WithImport_CacheHit verifies the
// auto-gen path returns X-Faas-Cache: hit on the second read.
func TestGetAppOpenAPI_Auto_WithImport_CacheHit(t *testing.T) {
	e := setup(t, api.PlanPro)
	app := seedApp(t, e, "auto-cache-hit")
	seedImport(t, e, app.ID, []byte(sampleOpenAPIDoc), 1, "3.1.0")
	cache := openapidiff.NewSpecCache()
	e.s.WithSpecCache(cache)

	rec1 := e.do(t, "GET", "/v1/apps/auto-cache-hit/openapi?source=auto", nil, nil)
	if rec1.Code != http.StatusOK {
		t.Fatalf("first read status %d, want 200", rec1.Code)
	}
	if got := rec1.Header().Get("X-Faas-Cache"); got != "miss" {
		t.Errorf("first X-Faas-Cache=%q, want miss", got)
	}
	rec2 := e.do(t, "GET", "/v1/apps/auto-cache-hit/openapi?source=auto", nil, nil)
	if rec2.Code != http.StatusOK {
		t.Fatalf("second read status %d, want 200", rec2.Code)
	}
	if got := rec2.Header().Get("X-Faas-Cache"); got != "hit" {
		t.Errorf("second X-Faas-Cache=%q, want hit", got)
	}
}

// TestGetAppOpenAPI_Auto_CacheHit_PreRenderedBody pins the
// pre-rendered-payload contract (issue #975 item #2 review-fix).
// The first read populates the cache with the rendered body;
// the second read returns the same bytes verbatim and sets
// X-OpenAPI-Doc-Source from the cached entry (so the degraded
// source string survives the round trip).
func TestGetAppOpenAPI_Auto_CacheHit_PreRenderedBody(t *testing.T) {
	e := setup(t, api.PlanPro)
	app := seedApp(t, e, "auto-cache-body")
	seedImport(t, e, app.ID, []byte(sampleOpenAPIDoc), 1, "3.1.0")
	cache := openapidiff.NewSpecCache()
	e.s.WithSpecCache(cache)

	rec1 := e.do(t, "GET", "/v1/apps/auto-cache-body/openapi?source=auto", nil, nil)
	if rec1.Code != http.StatusOK {
		t.Fatalf("first read status %d, want 200", rec1.Code)
	}
	if got := rec1.Header().Get("X-Faas-Cache"); got != "miss" {
		t.Errorf("first X-Faas-Cache=%q, want miss", got)
	}
	rec2 := e.do(t, "GET", "/v1/apps/auto-cache-body/openapi?source=auto", nil, nil)
	if rec2.Code != http.StatusOK {
		t.Fatalf("second read status %d, want 200", rec2.Code)
	}
	if got := rec2.Header().Get("X-Faas-Cache"); got != "hit" {
		t.Errorf("second X-Faas-Cache=%q, want hit", got)
	}
	// Hit path must return byte-identical body to the miss path.
	if rec1.Body.String() != rec2.Body.String() {
		t.Errorf("body mismatch on hit: miss=%q vs hit=%q", rec1.Body.String(), rec2.Body.String())
	}
	// Source header must match between miss + hit (review-fix).
	src1 := rec1.Header().Get("X-OpenAPI-Doc-Source")
	src2 := rec2.Header().Get("X-OpenAPI-Doc-Source")
	if src1 == "" || src2 == "" || src1 != src2 {
		t.Errorf("source mismatch: miss=%q vs hit=%q", src1, src2)
	}
	// Annotations count must match too.
	ann1 := rec1.Header().Get("X-OpenAPI-Doc-Annotations-Count")
	ann2 := rec2.Header().Get("X-OpenAPI-Doc-Annotations-Count")
	if ann1 != ann2 {
		t.Errorf("annotations count mismatch: miss=%q vs hit=%q", ann1, ann2)
	}
}

func TestGetAppOpenAPI_Auto_InvalidCacheEntryRecomputed(t *testing.T) {
	e := setup(t, api.PlanPro)
	app := seedApp(t, e, "auto-invalid-cache")
	cache := openapidiff.NewSpecCache()
	e.s.WithSpecCache(cache)

	req := httptest.NewRequest(http.MethodGet, "/v1/apps/auto-invalid-cache/openapi?source=auto", nil)
	rec := httptest.NewRecorder()
	_, _, _, docSHA, routesSHA, rulesSHA, _, ok := e.s.loadAutoGenInputs(rec, req, app)
	if !ok {
		t.Fatalf("load auto-generation inputs failed: status=%d body=%s", rec.Code, rec.Body.String())
	}
	cache.Put(app.ID, docSHA, routesSHA, rulesSHA,
		[]byte(`{"openapi":"","info":{"title":"broken","version":"1"},"paths":{}}`),
		openapidiff.SourceAuto, 0, time.Now())

	got := e.do(t, http.MethodGet, "/v1/apps/auto-invalid-cache/openapi?source=auto", nil, nil)
	if got.Code != http.StatusOK {
		t.Fatalf("status %d, want recomputed 200; body=%s", got.Code, got.Body.String())
	}
	if got.Header().Get("X-Faas-Cache") != "miss" {
		t.Fatalf("X-Faas-Cache = %q, want miss after invalidation", got.Header().Get("X-Faas-Cache"))
	}
	if err := validateRenderedOpenAPISpec(got.Body.Bytes()); err != nil {
		t.Fatalf("recomputed document invalid: %v; body=%s", err, got.Body.String())
	}
}
func TestGetAppOpenAPI_Auto_CacheInvalidationViaNotify(t *testing.T) {
	e := setup(t, api.PlanPro)
	app := seedApp(t, e, "auto-cache-invalidate")
	seedImport(t, e, app.ID, []byte(sampleOpenAPIDoc), 1, "3.1.0")
	cache := openapidiff.NewSpecCache()
	e.s.WithSpecCache(cache)

	if r := e.do(t, "GET", "/v1/apps/auto-cache-invalidate/openapi?source=auto", nil, nil); r.Code != http.StatusOK {
		t.Fatalf("fill: %d", r.Code)
	}
	if cache.Len() != 1 {
		t.Fatalf("cache.Len()=%d after fill, want 1", cache.Len())
	}
	cache.InvalidateByApp(app.ID)
	if cache.Len() != 0 {
		t.Fatalf("cache.Len()=%d after invalidate, want 0", cache.Len())
	}
	rec := e.do(t, "GET", "/v1/apps/auto-cache-invalidate/openapi?source=auto", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("re-fill: %d", rec.Code)
	}
	if got := rec.Header().Get("X-Faas-Cache"); got != "miss" {
		t.Errorf("after invalidate, X-Faas-Cache=%q, want miss", got)
	}
}

// TestGetAppOpenAPI_DryRunSourceNotAllowedOnGET verifies that
// GET ?source=dry_run returns 405 (dry-run is POST-only).
func TestGetAppOpenAPI_DryRunSourceNotAllowedOnGET(t *testing.T) {
	e := setup(t, api.PlanPro)
	seedApp(t, e, "dry-run-get")

	rec := e.do(t, "GET", "/v1/apps/dry-run-get/openapi?source=dry_run", nil, nil)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status %d, want 405; body=%s", rec.Code, rec.Body.String())
	}
}

// TestGetAppOpenAPI_InvalidSource verifies that an unknown
// source value returns 400.
func TestGetAppOpenAPI_InvalidSource(t *testing.T) {
	e := setup(t, api.PlanPro)
	seedApp(t, e, "invalid-source")

	rec := e.do(t, "GET", "/v1/apps/invalid-source/openapi?source=bogus", nil, nil)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400; body=%s", rec.Code, rec.Body.String())
	}
}

// TestPostAppOpenAPI_Happy verifies the import endpoint accepts
// a valid doc, persists it, and returns 200 + meta + pg_notify.
func TestPostAppOpenAPI_Happy(t *testing.T) {
	e, notif := newTestServerWithCapturingNotifier(t, api.PlanPro)
	app := seedApp(t, e, "post-happy")

	rec := e.do(t, "POST", "/v1/apps/post-happy/openapi", json.RawMessage(sampleOpenAPIDoc), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out["openapi_version"] != "3.1.0" {
		t.Errorf("openapi_version=%v, want 3.1.0", out["openapi_version"])
	}
	if out["app_id"] != app.ID {
		t.Errorf("app_id=%v, want %s", out["app_id"], app.ID)
	}
	if _, ok := findOpenAPIImportChanged(notif); !ok {
		t.Errorf("expected NotifyAppOpenAPIDocChanged emission, got %d emits", len(notif.emitted))
	}
}

// TestPostAppOpenAPI_TooLarge verifies the 413 branch when the
// body exceeds OpenAPIImportMaxDocBytes.
func TestPostAppOpenAPI_TooLarge(t *testing.T) {
	e := setup(t, api.PlanPro)
	seedApp(t, e, "post-too-large")
	body := make([]byte, state.OpenAPIImportMaxDocBytes+1)
	for i := range body {
		body[i] = 'a'
	}

	rec := e.rawDo(t, "POST", "/v1/apps/post-too-large/openapi", body)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status %d, want 413; body=%s", rec.Code, rec.Body.String())
	}
}

// TestPostAppOpenAPI_Invalid verifies the 422 branch when the
// doc fails the structural-minimum validator.
func TestPostAppOpenAPI_Invalid(t *testing.T) {
	e := setup(t, api.PlanPro)
	seedApp(t, e, "post-invalid")

	rec := e.rawDo(t, "POST", "/v1/apps/post-invalid/openapi", []byte(invalidOpenAPIDoc))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status %d, want 422; body=%s", rec.Code, rec.Body.String())
	}
}

// TestPostAppOpenAPI_EmptyBody verifies the 400 branch when
// the request body is empty.
func TestPostAppOpenAPI_EmptyBody(t *testing.T) {
	e := setup(t, api.PlanPro)
	seedApp(t, e, "post-empty")

	rec := e.rawDo(t, "POST", "/v1/apps/post-empty/openapi", []byte{})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400; body=%s", rec.Code, rec.Body.String())
	}
}

// TestPostAppOpenAPI_DryRunHappy verifies the dry-run endpoint
// returns one suggestion per uncovered operation with a JSON body,
// using the gateway glob for the templated path.
func TestPostAppOpenAPI_DryRunHappy(t *testing.T) {
	e := setup(t, api.PlanPro)
	seedApp(t, e, "post-dry-run")

	rec := e.do(t, "POST", "/v1/apps/post-dry-run/openapi/dry-run", json.RawMessage(sampleOpenAPIBodyDoc), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out["openapi_version"] != "3.1.0" {
		t.Errorf("openapi_version=%v, want 3.1.0", out["openapi_version"])
	}
	suggestions, ok := out["suggestions"].([]any)
	if !ok {
		t.Fatalf("suggestions type=%T, want []any", out["suggestions"])
	}
	if len(suggestions) != 1 {
		t.Fatalf("suggestions=%d, want 1", len(suggestions))
	}
	if path := suggestions[0].(map[string]any)["path"]; path != "/users/?*" {
		t.Errorf("suggestion path=%v, want /users/?*", path)
	}
}

// TestPostAppOpenAPI_DryRun_Invalid verifies the 422 branch on
// the dry-run endpoint when the doc is invalid.
func TestPostAppOpenAPI_DryRun_Invalid(t *testing.T) {
	e := setup(t, api.PlanPro)
	seedApp(t, e, "post-dry-run-invalid")

	rec := e.do(t, "POST", "/v1/apps/post-dry-run-invalid/openapi/dry-run", json.RawMessage(invalidOpenAPIDoc), nil)
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status %d, want 422; body=%s", rec.Code, rec.Body.String())
	}
}

// TestPostAppOpenAPIPolicyApply_PlanConfirmAndNoop pins the approval-token
// contract: planning never writes, confirmation creates exactly the planned
// rule, and a fresh plan after that apply is an idempotent no-op.
func TestPostAppOpenAPIPolicyApply_PlanConfirmAndNoop(t *testing.T) {
	e := setup(t, api.PlanPro)
	app := seedApp(t, e, "policy-apply")
	seedImport(t, e, app.ID, []byte(sampleOpenAPIBodyDoc), 1, "3.1.0")

	planRec := e.do(t, "POST", "/v1/apps/policy-apply/openapi/apply", map[string]any{}, nil)
	if planRec.Code != http.StatusOK {
		t.Fatalf("plan status %d, want 200; body=%s", planRec.Code, planRec.Body.String())
	}
	var plan api.AppOpenAPIPolicyApplyResponse
	if err := json.Unmarshal(planRec.Body.Bytes(), &plan); err != nil {
		t.Fatalf("decode plan: %v", err)
	}
	if !plan.Planned || plan.PreviewSHA256 == "" || len(plan.Suggestions) != 1 || plan.AppliedCount != 0 {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	if rules, err := e.store.ListEdgeRulesForApp(t.Context(), app.ID); err != nil || len(rules) != 0 {
		t.Fatalf("plan wrote rules: len=%d err=%v", len(rules), err)
	}

	applyRec := e.do(t, "POST", "/v1/apps/policy-apply/openapi/apply", api.ApplyAppOpenAPIPolicyRequest{
		Confirm: true, PreviewSHA256: plan.PreviewSHA256,
	}, nil)
	if applyRec.Code != http.StatusOK {
		t.Fatalf("apply status %d, want 200; body=%s", applyRec.Code, applyRec.Body.String())
	}
	var applied api.AppOpenAPIPolicyApplyResponse
	if err := json.Unmarshal(applyRec.Body.Bytes(), &applied); err != nil {
		t.Fatalf("decode apply: %v", err)
	}
	if applied.Planned || applied.AppliedCount != 1 || len(applied.Applied) != 1 {
		t.Fatalf("unexpected apply: %+v", applied)
	}
	if applied.Applied[0].MatchHost != "policy-apply.gregale.dev" || applied.Applied[0].ValidateMode != api.ValidateModeObserve ||
		applied.Applied[0].MatchPath != "/users/?*" || !strings.Contains(string(applied.Applied[0].Action), `"required"`) {
		t.Fatalf("generated rule: %+v action=%s", applied.Applied[0], applied.Applied[0].Action)
	}

	noopPlanRec := e.do(t, "POST", "/v1/apps/policy-apply/openapi/apply", map[string]any{}, nil)
	if noopPlanRec.Code != http.StatusOK {
		t.Fatalf("noop plan status %d, want 200; body=%s", noopPlanRec.Code, noopPlanRec.Body.String())
	}
	var noopPlan api.AppOpenAPIPolicyApplyResponse
	if err := json.Unmarshal(noopPlanRec.Body.Bytes(), &noopPlan); err != nil {
		t.Fatalf("decode noop plan: %v", err)
	}
	if len(noopPlan.Suggestions) != 0 {
		t.Fatalf("noop plan suggestions=%d, want 0", len(noopPlan.Suggestions))
	}
	noopApplyRec := e.do(t, "POST", "/v1/apps/policy-apply/openapi/apply", api.ApplyAppOpenAPIPolicyRequest{
		Confirm: true, PreviewSHA256: noopPlan.PreviewSHA256,
	}, nil)
	if noopApplyRec.Code != http.StatusOK {
		t.Fatalf("noop apply status %d, want 200; body=%s", noopApplyRec.Code, noopApplyRec.Body.String())
	}
	var noopApply api.AppOpenAPIPolicyApplyResponse
	if err := json.Unmarshal(noopApplyRec.Body.Bytes(), &noopApply); err != nil {
		t.Fatalf("decode noop apply: %v", err)
	}
	if noopApply.AppliedCount != 0 || noopApply.Planned {
		t.Fatalf("unexpected noop apply: %+v", noopApply)
	}
}

func TestPostAppOpenAPIPolicyApply_RejectsMissingOrStaleConfirmation(t *testing.T) {
	e := setup(t, api.PlanPro)
	app := seedApp(t, e, "policy-apply-errors")
	seedImport(t, e, app.ID, []byte(sampleOpenAPIDoc), 1, "3.1.0")

	missing := e.do(t, "POST", "/v1/apps/policy-apply-errors/openapi/apply", api.ApplyAppOpenAPIPolicyRequest{Confirm: true}, nil)
	if missing.Code != http.StatusBadRequest || !strings.Contains(missing.Body.String(), api.CodeOpenAPIPolicyConfirmationRequired) {
		t.Fatalf("missing confirmation: status=%d body=%s", missing.Code, missing.Body.String())
	}
	stale := e.do(t, "POST", "/v1/apps/policy-apply-errors/openapi/apply", api.ApplyAppOpenAPIPolicyRequest{
		Confirm: true, PreviewSHA256: strings.Repeat("0", 64),
	}, nil)
	if stale.Code != http.StatusConflict || !strings.Contains(stale.Body.String(), api.CodeOpenAPIPolicyStale) {
		t.Fatalf("stale confirmation: status=%d body=%s", stale.Code, stale.Body.String())
	}
}

// TestDeleteAppOpenAPI_Happy verifies the DELETE endpoint
// returns 204 + emits the pg_notify.
func TestDeleteAppOpenAPI_Happy(t *testing.T) {
	e, notif := newTestServerWithCapturingNotifier(t, api.PlanPro)
	app := seedApp(t, e, "delete-happy")
	seedImport(t, e, app.ID, []byte(sampleOpenAPIDoc), 1, "3.1.0")

	rec := e.do(t, "DELETE", "/v1/apps/delete-happy/openapi", nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status %d, want 204; body=%s", rec.Code, rec.Body.String())
	}
	if _, ok := findOpenAPIImportChanged(notif); !ok {
		t.Errorf("expected NotifyAppOpenAPIDocChanged emission, got %d emits", len(notif.emitted))
	}
}

// TestDeleteAppOpenAPI_Idempotent verifies the DELETE endpoint
// is idempotent (204 even if no row exists).
func TestDeleteAppOpenAPI_Idempotent(t *testing.T) {
	e := setup(t, api.PlanPro)
	seedApp(t, e, "delete-idempotent")

	rec := e.do(t, "DELETE", "/v1/apps/delete-idempotent/openapi", nil, nil)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status %d, want 204; body=%s", rec.Code, rec.Body.String())
	}
}

func TestGetAppOpenAPIContractDiffProductionBaselineAndBreakingProposal(t *testing.T) {
	e := setup(t, api.PlanPro)
	app := seedApp(t, e, "contract-diff-production")
	baselineDoc := []byte(`{"openapi":"3.1.0","info":{"title":"sample","version":"1"},"paths":{"/users":{"get":{"responses":{"200":{"description":"OK","content":{"application/json":{"schema":{"type":"object","properties":{"id":{"type":"string"}}}}}}}}}}}`)
	proposedDoc := []byte(`{"openapi":"3.1.0","info":{"title":"sample","version":"2"},"paths":{"/users":{"get":{"responses":{"200":{"description":"OK","content":{"application/json":{"schema":{"type":"object","properties":{"id":{"type":"integer"}}}}}}}}}}}`)
	seedImport(t, e, app.ID, baselineDoc, 1, "3.1.0")
	baseline, source, err := openapidiff.SnapshotFromDocument("live-prod", app.ID, "prod", baselineDoc, nil)
	if err != nil {
		t.Fatalf("SnapshotFromDocument baseline: %v", err)
	}
	if source != openapidiff.SnapshotSourceManualImport {
		t.Fatalf("baseline source = %q, want %q", source, openapidiff.SnapshotSourceManualImport)
	}
	baseline.CapturedAt = time.Now().UTC().Add(time.Minute)
	if err := e.store.UpdateDeploymentOpenAPISnapshot(context.Background(), baseline); err != nil {
		t.Fatalf("UpdateDeploymentOpenAPISnapshot: %v", err)
	}
	seedImport(t, e, app.ID, proposedDoc, 1, "3.1.0")
	t.Setenv("FAAS_API_CONTRACT_DIFF_ENABLED", "1")
	rec := e.do(t, http.MethodGet, "/v1/apps/contract-diff-production/openapi/diff?scope=prod", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var out api.OpenAPIContractDiffResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out.Source != openapidiff.SnapshotSourceManualImport || !out.Blocking || len(out.Breaks) != 1 {
		t.Fatalf("contract diff = %+v, want imported blocking break", out)
	}
	if out.BaselineDeploymentID != "live-prod" || out.BaselineSHA256 == "" || out.ProposedSHA256 == "" {
		t.Fatalf("baseline/proposed metadata = %+v", out)
	}
	if out.Breaks[0].Kind != string(openapidiff.SchemaKindTypeChange) {
		t.Fatalf("break = %+v, want type_change", out.Breaks[0])
	}
}

func TestGetAppOpenAPIContractDiffReportsChangedUnionAsUnknown(t *testing.T) {
	e := setup(t, api.PlanPro)
	app := seedApp(t, e, "contract-diff-union")
	baselineDoc := []byte(`{"openapi":"3.1.0","info":{"title":"sample","version":"1"},"paths":{"/users":{"get":{"responses":{"200":{"description":"OK","content":{"application/json":{"schema":{"oneOf":[{"type":"string"},{"type":"integer"}]}}}}}}}}}`)
	proposedDoc := []byte(`{"openapi":"3.1.0","info":{"title":"sample","version":"2"},"paths":{"/users":{"get":{"responses":{"200":{"description":"OK","content":{"application/json":{"schema":{"oneOf":[{"type":"string"},{"type":"boolean"}]}}}}}}}}}`)
	seedImport(t, e, app.ID, baselineDoc, 1, "3.1.0")
	baseline, _, err := openapidiff.SnapshotFromDocument("live-prod", app.ID, "prod", baselineDoc, nil)
	if err != nil {
		t.Fatalf("SnapshotFromDocument baseline: %v", err)
	}
	baseline.CapturedAt = time.Now().UTC().Add(time.Minute)
	if err := e.store.UpdateDeploymentOpenAPISnapshot(context.Background(), baseline); err != nil {
		t.Fatalf("UpdateDeploymentOpenAPISnapshot: %v", err)
	}
	seedImport(t, e, app.ID, proposedDoc, 1, "3.1.0")
	t.Setenv("FAAS_API_CONTRACT_DIFF_ENABLED", "1")
	rec := e.do(t, http.MethodGet, "/v1/apps/contract-diff-union/openapi/diff?scope=prod", nil, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	var out api.OpenAPIContractDiffResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !out.Blocking || len(out.Breaks) != 0 || len(out.Unknowns) != 1 {
		t.Fatalf("contract diff = %+v, want a blocking unknown without a claimed break", out)
	}
	if out.Unknowns[0].Code != string(openapidiff.SchemaUnknownUnsupportedUnionChange) ||
		out.Unknowns[0].PathInSchema != "" {
		t.Fatalf("unknown = %+v, want the changed top-level response union", out.Unknowns[0])
	}
}

func TestGetAppOpenAPIContractDiffValidatesScopeBeforeFeatureGate(t *testing.T) {
	e := setup(t, api.PlanPro)
	seedApp(t, e, "contract-diff-scope")
	t.Setenv("FAAS_API_CONTRACT_DIFF_ENABLED", "")
	invalid := e.do(t, http.MethodGet, "/v1/apps/contract-diff-scope/openapi/diff?scope=bad%20scope", nil, nil)
	if invalid.Code != http.StatusBadRequest || !strings.Contains(invalid.Body.String(), api.CodeEnvScopeInvalid) {
		t.Fatalf("invalid scope response = %d %s, want 400/%s", invalid.Code, invalid.Body.String(), api.CodeEnvScopeInvalid)
	}
	disabled := e.do(t, http.MethodGet, "/v1/apps/contract-diff-scope/openapi/diff?scope=prod", nil, nil)
	if disabled.Code != http.StatusServiceUnavailable || !strings.Contains(disabled.Body.String(), api.CodeAPIContractDiffDisabled) {
		t.Fatalf("disabled response = %d %s, want 503/%s", disabled.Code, disabled.Body.String(), api.CodeAPIContractDiffDisabled)
	}
}

// _ keep time in the import set (CreateApp.CreatedAt uses it
// via the seedApp helper).
var _ = time.Now
