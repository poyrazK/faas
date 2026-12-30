package gateway

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/trafficrevocation"
)

// SandboxServiceCaller is the sandbox session, or the hosted agent run
// (ADR-20261230130000), behind a private call to an app (ADR-20261223130000
// §3). vmmd attested it and the caller of
// ServeSandboxCall checked its access; it never comes from the request.
type SandboxServiceCaller struct {
	SandboxID string
	// AgentRunID and AgentName are there instead of SandboxID for a run.
	AgentRunID, AgentName string
	AccountID             string
	// TenantID is the session's platform tenant, empty for the account's own.
	TenantID string
	// AppAccountID holds the app, another account than the session's for an
	// organization's app. Suspending either ends the call.
	AppAccountID string
}

// trustedSandboxCallerContextKey marks a request whose X-Faas-Caller-Sandbox,
// or agent run headers, the proxy set. Every other copy of the header stops at the guest boundary.
type trustedSandboxCallerContextKey struct{}

// ServeSandboxCall forwards a sandbox session's HTTP request to a deployment
// of an app both sides agreed on. It wakes a parked app and carries upgrades
// as any internal call does. The session is not an app, so per-app caller
// features (releases, assertions, wake-ahead, call scopes) do not apply.
func (p *ServiceProxy) ServeSandboxCall(w http.ResponseWriter, r *http.Request, caller SandboxServiceCaller, target ServiceTarget, deploymentID string) {
	w, finishGRPC := wrapGRPCPlatformErrors(w, r)
	defer finishGRPC()
	defer func() { cancelStampedRequestBudget(r.Context()) }() //nolint:contextcheck // release every timer on the final rebound request context.
	if p.provider == nil || p.forward == nil {
		serviceProxyProblem(w, http.StatusServiceUnavailable, "service proxy transport is not wired")
		return
	}
	r = withServiceWakeRecorder(r)
	r = r.WithContext(WithStartTime(r.Context(), p.now()))
	if trafficFenceOff(p.trafficFenceFlags, caller.AccountID) {
		markTrafficFenceOff(r, p.metrics, "managed_service")
	}
	scopes := []trafficrevocation.Scope{{Kind: "account", ID: caller.AccountID}, {Kind: "app", ID: target.AppID}, {Kind: "deployment", ID: deploymentID}}
	if caller.AppAccountID != "" && caller.AppAccountID != caller.AccountID {
		scopes = append(scopes, trafficrevocation.Scope{Kind: "account", ID: caller.AppAccountID})
	}
	if enrollTrafficScopes(w, r, p.trafficRevocations, scopes...) {
		return
	}
	if p.admitRuntime != nil {
		if err := p.admitRuntime(r.Context(), target.AppID, deploymentID); err != nil {
			var problem *api.Problem
			if errors.As(err, &problem) {
				api.WriteProblem(w, problem)
			} else {
				serviceProxyProblem(w, http.StatusServiceUnavailable, "budget admission is unavailable")
			}
			return
		}
	}
	endpoints, woken, served := p.routableEndpoints(w, r, target.AppID, deploymentID)
	if !served {
		return
	}
	targetPath := r.URL.Path
	if targetPath == "" {
		targetPath = "/"
	}
	p.dispatch(w, r, targetPath, target, ServiceCaller{AccountID: caller.AccountID, SandboxID: caller.SandboxID, SandboxTenantID: caller.TenantID,
		AgentRunID: caller.AgentRunID, AgentName: caller.AgentName}, endpoints, woken, deploymentID)
}

// attachSandboxCaller replaces any X-Faas-Caller-Sandbox and agent run headers
// with the attested caller's. applyServiceEndpointIdentity adds its platform tenant.
func attachSandboxCaller(ctx context.Context, h http.Header, caller ServiceCaller) context.Context {
	h.Del(api.SandboxCallerHeader)
	h.Del(api.AgentRunCallerHeader)
	h.Del(api.AgentCallerHeader)
	switch {
	case caller.SandboxID != "":
		h.Set(api.SandboxCallerHeader, caller.SandboxID)
	case caller.AgentRunID != "":
		h.Set(api.AgentRunCallerHeader, caller.AgentRunID)
		h.Set(api.AgentCallerHeader, caller.AgentName)
	default:
		return ctx
	}
	return context.WithValue(ctx, trustedSandboxCallerContextKey{}, true)
}
