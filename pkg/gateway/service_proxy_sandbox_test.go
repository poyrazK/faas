// adr: 20261223130000
package gateway

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/trafficrevocation"
)

func TestServeSandboxCallNamesTheSession(t *testing.T) {
	provider := &serviceProxyProvider{snapshot: ServiceEndpointsSnapshot{AppID: "app-billing", Endpoints: []ServiceEndpoint{
		{InstanceID: "i-old", NodeID: "node-a", Port: 8080, DeploymentID: "dep-old"},
		{InstanceID: "i-new", NodeID: "node-a", Port: 8080, DeploymentID: "dep-new"},
	}}}
	var got *http.Request
	var instance string
	proxy := NewServiceProxy(ServiceProxyConfig{
		Provider: provider,
		ObserveCall: func(string, string, bool) {
			t.Error("a session's call taught app wake-ahead")
		},
		Forward: func(target Target) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				got, instance = r, target.InstanceID
				w.WriteHeader(http.StatusTeapot)
			})
		},
	})
	req := httptest.NewRequest(http.MethodGet, "http://billing.internal/invoices/7", nil)
	req.Header.Set(api.SandboxCallerHeader, "forged")
	req.Header.Set(api.PlatformTenantIDHeader, "forged")
	rec := httptest.NewRecorder()
	proxy.ServeSandboxCall(rec, req, SandboxServiceCaller{SandboxID: "sbx-1", AccountID: "acct", TenantID: "tenant-1"}, ServiceTarget{AppID: "app-billing"}, "dep-new")
	if rec.Code != http.StatusTeapot || got == nil {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
	if instance != "i-new" || got.URL.Path != "/invoices/7" {
		t.Fatalf("forwarded to %s %s", instance, got.URL.Path)
	}
	if v := got.Header.Values(api.SandboxCallerHeader); len(v) != 1 || v[0] != "sbx-1" {
		t.Fatalf("caller header = %v", v)
	}
	if v := got.Header.Values(api.PlatformTenantIDHeader); len(v) != 1 || v[0] != "tenant-1" || !guestReceivesFaasHeader(got.Context(), api.PlatformTenantIDHeader) {
		t.Fatalf("tenant header = %v", v)
	}
	req = httptest.NewRequest(http.MethodGet, "http://billing.internal/", nil)
	req.Header.Set(api.PlatformTenantIDHeader, "forged")
	proxy.ServeSandboxCall(httptest.NewRecorder(), req, SandboxServiceCaller{SandboxID: "sbx-1", AccountID: "acct"}, ServiceTarget{AppID: "app-billing"}, "dep-new")
	if v := got.Header.Values(api.PlatformTenantIDHeader); len(v) != 0 {
		t.Fatalf("the account's own session carries tenant %v", v)
	}
	if !guestReceivesFaasHeader(got.Context(), api.SandboxCallerHeader) {
		t.Fatal("the caller header stops at the guest boundary")
	}
}

// Suspending the account that holds an organization's app stops a member's
// session calling it, as suspending the member's own does.
func TestServeSandboxCallStopsForEitherAccount(t *testing.T) {
	for _, revoked := range []string{"", "member", "founder"} {
		store := &gatewaySecurityStore{}
		if revoked != "" {
			store.set(trafficrevocation.Scope{Kind: "account", ID: revoked}, 1, true)
		}
		reached := false
		proxy := NewServiceProxy(ServiceProxyConfig{
			Provider: &serviceProxyProvider{snapshot: ServiceEndpointsSnapshot{AppID: "app-billing", Endpoints: []ServiceEndpoint{
				{InstanceID: "i", NodeID: "node-a", Port: 8080, DeploymentID: "dep"}}}},
			TrafficRevocations: trafficrevocation.New(store),
			Forward: func(Target) http.Handler {
				return http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true })
			},
		})
		rec := httptest.NewRecorder()
		proxy.ServeSandboxCall(rec, httptest.NewRequest(http.MethodGet, "http://billing.internal/", nil),
			SandboxServiceCaller{SandboxID: "sbx", AccountID: "member", AppAccountID: "founder"}, ServiceTarget{AppID: "app-billing"}, "dep")
		if reached != (revoked == "") {
			t.Errorf("revoked %q: reached the app %v, answered %d %s", revoked, reached, rec.Code, rec.Body)
		}
	}
}

// adr: 20261230130000 §3 — an app sees which run and agent called; the run
// itself, a session and another app cannot set the headers.
func TestAgentRunCallerHeaders(t *testing.T) {
	forged := func() http.Header {
		return http.Header{api.AgentRunCallerHeader: {"forged"}, api.AgentCallerHeader: {"forged"}, api.SandboxCallerHeader: {"forged"}}
	}
	h := forged()
	ctx := attachSandboxCaller(context.Background(), h, ServiceCaller{AgentRunID: "run-1", AgentName: "triage"})
	if h.Get(api.AgentRunCallerHeader) != "run-1" || h.Get(api.AgentCallerHeader) != "triage" || h.Get(api.SandboxCallerHeader) != "" ||
		!guestReceivesFaasHeader(ctx, api.AgentRunCallerHeader) || !guestReceivesFaasHeader(ctx, api.AgentCallerHeader) {
		t.Errorf("a run's call carried %v", h)
	}
	for name, caller := range map[string]ServiceCaller{"a session": {SandboxID: "sbx"}, "an app": {AppID: "app-web"}} {
		h := forged()
		attachSandboxCaller(context.Background(), h, caller)
		if h.Get(api.AgentRunCallerHeader)+h.Get(api.AgentCallerHeader) != "" {
			t.Errorf("%s carried %v", name, h)
		}
	}
	if guestReceivesFaasHeader(context.Background(), api.AgentRunCallerHeader) || guestReceivesFaasHeader(context.Background(), api.AgentCallerHeader) {
		t.Error("a client-sent header reached the guest")
	}
}

// An app or a client cannot claim to be a sandbox session.
func TestSandboxCallerHeaderFromAnyoneElseIsDropped(t *testing.T) {
	if guestReceivesFaasHeader(context.Background(), api.SandboxCallerHeader) {
		t.Fatal("a client-sent header reached the guest")
	}
	h := http.Header{api.SandboxCallerHeader: {"forged"}}
	ctx := attachSandboxCaller(context.Background(), h, ServiceCaller{AppID: "app-web"})
	if h.Get(api.SandboxCallerHeader) != "" || guestReceivesFaasHeader(ctx, api.SandboxCallerHeader) {
		t.Fatal("an app's call carried the header")
	}
}
