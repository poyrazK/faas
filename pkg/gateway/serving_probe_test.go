package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apihostingreceipt"
	"github.com/onebox-faas/faas/pkg/hostidentity"
	"github.com/onebox-faas/faas/pkg/routeprobe"
	"github.com/onebox-faas/faas/pkg/wire"
)

type servingProbeTestBackend struct {
	*fakeBackend
	challenges *PGBackend
}

func (b servingProbeTestBackend) ValidateServingRouteProbe(app, token string) bool {
	return b.challenges.ValidateServingRouteProbe(app, token)
}

func (b servingProbeTestBackend) ValidateRouteProbe(app, deployment, token string) bool {
	return b.challenges.ValidateRouteProbe(app, deployment, token)
}

func (b servingProbeTestBackend) RouteProbeComparisonPath(app, deployment, token string) string {
	return b.challenges.RouteProbeComparisonPath(app, deployment, token)
}

func TestServingProbeUsesCanonicalRouting(t *testing.T) {
	app := App{ID: uuid.NewString(), AccountID: uuid.NewString(), Slug: "production-check", Plan: api.PlanPro, MaxConcurrency: 2}
	host := app.Slug + "." + hostidentity.Configured().Apps
	token := strings.Repeat("a", 64)
	stableID, candidateID := uuid.NewString(), uuid.NewString()
	externalRequestID := wire.NewRequestID()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get(routeprobe.ServingTokenHeader) != "" || r.Host != host || r.URL.Path != "/healthz" {
			t.Error("production request reached the app with the wrong host, path, or control headers")
		}
		w.Header().Set(api.DeploymentIDHeader, candidateID)
		w.Header().Set(apihostingreceipt.ServedResponseHeader, "guest-supplied")
		w.Header().Set(routeprobe.ServingRequestHeader, "guest-supplied")
		w.Header().Set("Cache-Control", "public, max-age=100")
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer upstream.Close()
	backend := &fakeBackend{app: app, host: host}
	backend.AddTarget(Target{AppID: app.ID, NodeID: upstream.Listener.Addr().String(), InstanceID: "stable", DeploymentID: stableID})
	challenges := NewPGBackend(nil, nil, nil)
	challenges.AuthorizeServingRouteProbe(app.ID, token, time.Now().Add(time.Minute))
	if challenges.ValidateRouteProbe(app.ID, servingProbeBucket, token) || challenges.ValidateDeploymentSmoke(app.ID, servingProbeBucket, token) {
		t.Fatal("serving challenge granted access to a pinned probe")
	}
	handler := NewHandlerWith(servingProbeTestBackend{backend, challenges}, NewMetrics(), nil).
		WithRequireAuthn(&fakeRequireAuthnAuthn{}, nil)
	handler.requestTelemetry = makeTestRecorder()
	get := func(token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "https://"+host+"/healthz", nil)
		if token != "" {
			r.Header.Set(routeprobe.ServingTokenHeader, token)
			r.Header.Set(api.RequestIDHeader, externalRequestID)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
	got := get(token)
	requestID, _, _ := strings.Cut(got.Header().Get(routeprobe.ServingRequestHeader), ".")
	if got.Code != 503 || got.Header().Get(api.DeploymentIDHeader) != stableID ||
		got.Header().Get(apihostingreceipt.ServedResponseHeader) != apihostingreceipt.CandidateResponseProof(stableID, token) ||
		requestID == externalRequestID || !api.ValidPromotionServingRequestID(requestID) ||
		got.Header().Get(routeprobe.ServingRequestHeader) != routeprobe.ServingRequestEvidence(stableID, requestID, token) ||
		!strings.Contains(got.Header().Get("Cache-Control"), "no-store") {
		t.Fatalf("production response = %d %v", got.Code, got.Header())
	}
	rows := handler.requestTelemetry.DrainBatch(10)
	if len(rows) != 1 || !rows[0].preserveExact || rows[0].PublicRequestID != requestID || rows[0].DeploymentID.String() != stableID || rows[0].Status != 503 {
		t.Fatalf("serving response and retained request evidence disagree: %+v", rows)
	}
	got = get("")
	if got.Header().Get(apihostingreceipt.ServedResponseHeader) != "" || got.Header().Get(api.DeploymentIDHeader) != "" || got.Header().Get(routeprobe.ServingRequestHeader) != "" {
		t.Fatalf("guest-supplied evidence reached the public: %v", got.Header())
	}
	if got = get(strings.Repeat("b", 64)); got.Code != http.StatusForbidden {
		t.Fatalf("invalid challenge status = %d", got.Code)
	}
	backend.app.PublicAuth.Mode = publicAuthModeBearer
	got = get(token)
	if got.Code != http.StatusUnauthorized || got.Header().Get(apihostingreceipt.ServedResponseHeader) != "" {
		t.Fatalf("probe bypassed public auth: %d %v", got.Code, got.Header())
	}
}
