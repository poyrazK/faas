// adr: 847
package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/wire"
)

type routeProbeBackend struct {
	*fakeBackend
	deploymentID, token string
}

func (b *routeProbeBackend) ValidateRouteProbe(appID, deploymentID, token string) bool {
	return appID == b.app.ID && deploymentID == b.deploymentID && token == b.token
}

func TestRouteProbeChallengeIsASeparateKind(t *testing.T) {
	b := NewPGBackend(nil, nil, nil)
	b.AuthorizeRouteProbe("app-1", "dep-1", "probe-token", time.Now().Add(time.Minute))
	if !b.ValidateRouteProbe("app-1", "dep-1", "probe-token") {
		t.Fatal("matching probe challenge rejected")
	}
	if b.ValidateDeploymentSmoke("app-1", "dep-1", "probe-token") {
		t.Fatal("probe token authorized the smoke bypass")
	}
	b.AuthorizeDeploymentSmoke("app-1", "dep-1", "smoke-token", time.Now().Add(time.Minute))
	if b.ValidateRouteProbe("app-1", "dep-1", "smoke-token") {
		t.Fatal("smoke token authorized a route probe")
	}
	for _, m := range [][3]string{{"app-2", "dep-1", "probe-token"}, {"app-1", "dep-2", "probe-token"}, {"app-1", "dep-1", "forged"}} {
		if b.ValidateRouteProbe(m[0], m[1], m[2]) {
			t.Fatalf("mismatched probe accepted: %v", m)
		}
	}
	b.AuthorizeRouteProbe("app-1", "dep-old", "expired", time.Now().Add(-time.Second))
	if b.ValidateRouteProbe("app-1", "dep-old", "expired") {
		t.Fatal("expired probe accepted")
	}
}

type probeUpstream struct {
	mu      sync.Mutex
	hits    int
	headers http.Header
}

func newProbeUpstream(t *testing.T, p *probeUpstream, status int) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.hits++
		p.headers = r.Header.Clone()
		p.mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(server.Close)
	return server
}

func routeProbeHandler(t *testing.T, app App, stableStatus, candidateStatus int) (*Handler, *probeUpstream, *probeUpstream) {
	t.Helper()
	stable, candidate := &probeUpstream{}, &probeUpstream{}
	stableServer := newProbeUpstream(t, stable, stableStatus)
	candidateServer := newProbeUpstream(t, candidate, candidateStatus)
	fake := &fakeBackend{app: app, host: "demo.apps.dom", upstream: stableServer.Listener.Addr().String()}
	fake.AddTarget(Target{NodeID: stableServer.Listener.Addr().String(), InstanceID: "stable-1", DeploymentID: "dep-stable"})
	fake.AddTarget(Target{NodeID: candidateServer.Listener.Addr().String(), InstanceID: "candidate-1", DeploymentID: "dep-candidate"})
	h := NewHandlerWith(&routeProbeBackend{fakeBackend: fake, deploymentID: "dep-candidate", token: "probe-token"}, NewMetrics(), nil)
	return h, stable, candidate
}

func probeRequest(token string) *http.Request {
	req := httptest.NewRequest(http.MethodGet, "http://demo.apps.dom/reports/7", nil)
	req.Host = "demo.apps.dom"
	req.Header.Set(routeprobe.DeploymentHeader, "dep-candidate")
	req.Header.Set(routeprobe.TokenHeader, token)
	return req
}

func TestRouteProbePinsDeploymentProvesResponseAndStripsHeaders(t *testing.T) {
	app := App{ID: uuid.NewString(), AccountID: uuid.NewString(), Plan: api.PlanPro, MaxConcurrency: 2}
	h, stable, candidate := routeProbeHandler(t, app, http.StatusOK, http.StatusNoContent)
	h.requestTelemetry = makeTestRecorder()
	for i := 0; i < 3; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, probeRequest("probe-token"))
		if rec.Code != http.StatusNoContent {
			t.Fatalf("probe status = %d, want the candidate's 204; body=%s", rec.Code, rec.Body.String())
		}
		if got, want := rec.Header().Get(apihostingreceipt.ServedResponseHeader), apihostingreceipt.CandidateResponseProof("dep-candidate", "probe-token"); got != want {
			t.Fatalf("probe proof = %q, want %q", got, want)
		}
	}
	candidate.mu.Lock()
	defer candidate.mu.Unlock()
	if candidate.hits != 3 || stable.hits != 0 {
		t.Fatalf("hits candidate=%d stable=%d, want every probe pinned to the candidate", candidate.hits, stable.hits)
	}
	if candidate.headers.Get(routeprobe.TokenHeader) != "" || candidate.headers.Get(routeprobe.DeploymentHeader) != "" {
		t.Fatalf("probe headers reached the app: %v", candidate.headers)
	}
	if rows := h.requestTelemetry.DrainBatch(64); len(rows) != 0 {
		t.Fatalf("route probes wrote %d request telemetry rows", len(rows))
	}
}

func TestComparisonProbeRetainsOnlyAttestedFailure(t *testing.T) {
	app := App{ID: uuid.NewString(), AccountID: uuid.NewString(), Slug: "demo", Plan: api.PlanPro, MaxConcurrency: 2}
	candidate := uuid.NewString()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(routeprobe.ServingRequestHeader, "guest-supplied")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer upstream.Close()
	fake := &fakeBackend{app: app, host: "demo.apps.dom"}
	fake.AddTarget(Target{AppID: app.ID, NodeID: upstream.Listener.Addr().String(), InstanceID: "candidate", DeploymentID: candidate})
	challenges := NewPGBackend(nil, nil, nil)
	expires := time.Now().Add(time.Minute)
	challenges.AuthorizeComparisonRouteProbe(app.ID, candidate, "comparison-token", "/catalog", expires)
	challenges.AuthorizeRouteProbe(app.ID, candidate, "ordinary-token", expires)
	h := NewHandlerWith(servingProbeTestBackend{fake, challenges}, NewMetrics(), nil)
	h.requestTelemetry = makeTestRecorder()
	send := func(token, path, requestID string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "http://demo.apps.dom"+path, nil)
		r.Header.Set(routeprobe.TokenHeader, token)
		r.Header.Set(routeprobe.DeploymentHeader, candidate)
		if requestID != "" {
			r.Header.Set(api.RequestIDHeader, requestID)
		}
		got := httptest.NewRecorder()
		h.ServeHTTP(got, r)
		return got
	}
	for _, rec := range []*httptest.ResponseRecorder{
		send("ordinary-token", "/catalog", ""), send("comparison-token", "/other", ""),
		send("comparison-token", "/catalog?different=1", ""), send("comparison-token", "/catalog", wire.NewRequestID()),
		send("invalid-token", "/catalog", ""),
	} {
		if rec.Header().Get(routeprobe.ServingRequestHeader) != "" {
			t.Fatalf("a nonmatching probe exposed request evidence: %v", rec.Header())
		}
	}
	got := send("comparison-token", "/catalog", "")
	requestID := got.Header().Get(api.RequestIDHeader)
	if got.Code != http.StatusServiceUnavailable || got.Header().Get(api.DeploymentIDHeader) != candidate ||
		!api.ValidPromotionServingRequestID(requestID) ||
		got.Header().Get(routeprobe.ServingRequestHeader) != routeprobe.ServingRequestEvidence(candidate, requestID, "comparison-token") ||
		!strings.Contains(got.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("comparison probe failed to attest the real upstream response: %d %v", got.Code, got.Header())
	}
	rows := h.requestTelemetry.DrainBatch(10)
	if len(rows) != 1 || rows[0].PublicRequestID != requestID || rows[0].DeploymentID.String() != candidate ||
		rows[0].Route != "GET /catalog" || rows[0].Status != http.StatusServiceUnavailable ||
		!rows[0].preserveExact || !rows[0].UsageOutboxed || !rows[0].AnalyticsCounted || !rows[0].DeploymentPinned {
		t.Fatalf("comparison probe did not retain exactly one diagnostic request: %+v", rows)
	}
	longPath := "/catalog/" + strings.Repeat("a", 280)
	challenges.AuthorizeComparisonRouteProbe(app.ID, candidate, "long-path-token", longPath, expires)
	long := send("long-path-token", longPath, "")
	rows = h.requestTelemetry.DrainBatch(10)
	if len(rows) != 1 || len(rows[0].Route) > 256 ||
		long.Header().Get(routeprobe.ServingRequestHeader) != routeprobe.ServingRequestEvidence(candidate, rows[0].PublicRequestID, "long-path-token") {
		t.Fatalf("comparison probe could not retain a bounded route label for a long path: %+v", rows)
	}
}

// ADR-847 amendment 2026-11-19: a route probe proves the target alive to the
// gateway's cache but never resets the instance's idle timer, so a probed app
// still parks; an ordinary request to the same app does reset it.
func TestRouteProbeDoesNotResetIdleTimer(t *testing.T) {
	app := App{ID: uuid.NewString(), AccountID: uuid.NewString(), Plan: api.PlanPro, MaxConcurrency: 2}
	h, _, candidate := routeProbeHandler(t, app, http.StatusOK, http.StatusOK)
	sink := newFakeFlakySink()
	h.WithLastSeenSink(sink)
	for i := 0; i < 3; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, probeRequest("probe-token"))
		if rec.Code != http.StatusOK {
			t.Fatalf("probe status = %d; body=%s", rec.Code, rec.Body.String())
		}
	}
	candidate.mu.Lock()
	hits := candidate.hits
	candidate.mu.Unlock()
	if hits != 3 {
		t.Fatalf("candidate hits = %d, want 3 probes served", hits)
	}
	if n := sink.TouchCount("candidate-1") + sink.TouchCount("stable-1"); n != 0 {
		t.Fatalf("route probes touched the idle timer %d times, want 0", n)
	}

	req := httptest.NewRequest(http.MethodGet, "http://demo.apps.dom/reports/7", nil)
	req.Host = "demo.apps.dom"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("customer request status = %d; body=%s", rec.Code, rec.Body.String())
	}
	if n := sink.TouchCount("candidate-1") + sink.TouchCount("stable-1"); n != 1 {
		t.Fatalf("a customer request touched the idle timer %d times, want 1", n)
	}
}

func TestRouteProbeInvalidTokenIsRefusedWithoutTelemetry(t *testing.T) {
	app := App{ID: uuid.NewString(), AccountID: uuid.NewString(), Plan: api.PlanPro, MaxConcurrency: 2}
	h, stable, candidate := routeProbeHandler(t, app, http.StatusOK, http.StatusNoContent)
	h.requestTelemetry = makeTestRecorder()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, probeRequest("forged"))
	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get(apihostingreceipt.ServedResponseHeader) != "" {
		t.Fatalf("unauthorized probe = %d with proof %q, want a 503 refusal", rec.Code, rec.Header().Get(apihostingreceipt.ServedResponseHeader))
	}
	if candidate.hits != 0 || stable.hits != 0 {
		t.Fatalf("unauthorized probe reached the app: candidate=%d stable=%d", candidate.hits, stable.hits)
	}
	if rows := h.requestTelemetry.DrainBatch(64); len(rows) != 0 {
		t.Fatalf("unauthorized probe wrote %d telemetry rows", len(rows))
	}
}

// ADR-847 amendment 2: a validated probe passes the platform's own auth gate,
// so a protected app's canary gets evidence, and carries the deployment proof.
// An ordinary request without a credential, and a probe that does not read,
// are still refused before the app.
func TestRouteProbePassesPlatformAuthGates(t *testing.T) {
	app := App{ID: uuid.NewString(), AccountID: uuid.NewString(), Plan: api.PlanPro, MaxConcurrency: 2, RequireAuthn: true}
	h, stable, candidate := routeProbeHandler(t, app, http.StatusOK, http.StatusNoContent)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, probeRequest("probe-token"))
	if rec.Code != http.StatusNoContent || rec.Header().Get(apihostingreceipt.ServedResponseHeader) == "" {
		t.Fatalf("probe of a protected app = %d with proof %q, want the candidate's attributed answer", rec.Code, rec.Header().Get(apihostingreceipt.ServedResponseHeader))
	}

	plain := httptest.NewRecorder()
	h.ServeHTTP(plain, httptest.NewRequest(http.MethodGet, probeRequest("probe-token").URL.String(), nil))
	if plain.Code < http.StatusBadRequest {
		t.Fatalf("request without a credential passed require_authn: status %d", plain.Code)
	}

	write := probeRequest("probe-token")
	write.Method = http.MethodPost
	refused := httptest.NewRecorder()
	h.ServeHTTP(refused, write)
	if refused.Code < http.StatusBadRequest {
		t.Fatalf("POST probe passed require_authn: status %d", refused.Code)
	}
	candidate.mu.Lock()
	defer candidate.mu.Unlock()
	if candidate.hits != 1 || stable.hits != 0 {
		t.Fatalf("hits candidate=%d stable=%d, want only the validated probe to reach the candidate", candidate.hits, stable.hits)
	}
}

func TestProjectRouteProbeScopeBoundToToken(t *testing.T) {
	b := &PGBackend{}
	b.AuthorizeRouteProbeForScope("app", "candidate", "token", "production", time.Now().Add(time.Minute))
	if !b.ValidateRouteProbe("app", "candidate", "token") || b.RouteProbeScope("app", "candidate", "token") != "production" {
		t.Fatal("production probe scope was not retained")
	}
	if b.RouteProbeScope("app", "candidate", "wrong") != "" || b.RouteProbeScope("other", "candidate", "token") != "" {
		t.Fatal("scope leaked across challenges")
	}
}

type scopedRouteProbeBackend struct {
	*routeProbeBackend
	scope string
}

func (b *scopedRouteProbeBackend) RouteProbeScope(appID, deploymentID, token string) string {
	if b.ValidateRouteProbe(appID, deploymentID, token) {
		if b.scope != "" {
			return b.scope
		}
		return "production"
	}
	return ""
}
func TestProjectRouteProbeColdWakeUsesNamedProductionScope(t *testing.T) {
	upstream := newProbeUpstream(t, &probeUpstream{}, http.StatusNoContent)
	backend := &fakeBackend{app: App{ID: uuid.NewString(), AccountID: uuid.NewString(), Plan: api.PlanPro, MaxConcurrency: 2}, host: "demo.apps.dom", upstream: upstream.Listener.Addr().String()}
	probeBackend := &scopedRouteProbeBackend{routeProbeBackend: &routeProbeBackend{fakeBackend: backend, deploymentID: "dep-candidate", token: "probe-token"}}
	handler := NewHandlerWith(probeBackend, NewMetrics(), nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, probeRequest("probe-token"))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("cold probe=%d %s", rec.Code, rec.Body)
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if backend.lastAdmitScope != "production" || backend.lastAdmitDeployment != "dep-candidate" {
		t.Fatalf("cold target=%s scope=%s", backend.lastAdmitDeployment, backend.lastAdmitScope)
	}
	if rec.Header().Get(apihostingreceipt.ServedResponseHeader) != apihostingreceipt.CandidateResponseProof("dep-candidate", "probe-token") {
		t.Fatal("cold probe lost deployment attribution")
	}
}

func TestProjectRouteProbeColdWakeUsesDestinationScope(t *testing.T) {
	upstream := newProbeUpstream(t, &probeUpstream{}, http.StatusNoContent)
	backend := &fakeBackend{app: App{ID: uuid.NewString(), AccountID: uuid.NewString(), Plan: api.PlanPro, MaxConcurrency: 2}, host: "demo.apps.dom", upstream: upstream.Listener.Addr().String()}
	probeBackend := &scopedRouteProbeBackend{scope: "staging", routeProbeBackend: &routeProbeBackend{fakeBackend: backend, deploymentID: "dep-candidate", token: "probe-token"}}
	handler := NewHandlerWith(probeBackend, NewMetrics(), nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, probeRequest("probe-token"))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("cold probe=%d %s", rec.Code, rec.Body)
	}
	backend.mu.Lock()
	defer backend.mu.Unlock()
	if backend.lastAdmitScope != "staging" || backend.lastAdmitDeployment != "dep-candidate" {
		t.Fatalf("cold target=%s scope=%s", backend.lastAdmitDeployment, backend.lastAdmitScope)
	}
	if rec.Header().Get(apihostingreceipt.ServedResponseHeader) != apihostingreceipt.CandidateResponseProof("dep-candidate", "probe-token") {
		t.Fatal("cold probe lost deployment attribution")
	}
}
