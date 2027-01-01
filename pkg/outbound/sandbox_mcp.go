package outbound

import (
	"context"
	"errors"
	"net/http"

	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/workloadidentity"
)

// A sandbox session's MCP gateway (ADR-20261231093237): the capability gateway
// with a store of its own. A session is offered the tools its creator listed
// from the account's own MCP servers and nothing else of the gateway: no
// built-in or catalog tools, approvals, limits, memory or timeline.

// SandboxIdentity is the session behind a relay connection, as vmmd signed it.
type SandboxIdentity struct {
	AccountID, SandboxID, InstanceID string
}

// SandboxRelayIdentityVerifier authenticates a session's relay assertion.
// Optional, like AgentRunRelayIdentityVerifier: without it a session's
// connections are refused.
type SandboxRelayIdentityVerifier interface {
	VerifySandboxRelay(rawToken string) (SandboxIdentity, error)
}

// VerifySandboxRelay accepts only the assertion vmmd attaches to a sandbox
// session's relay connection.
func (v *WorkloadIdentityVerifier) VerifySandboxRelay(rawToken string) (SandboxIdentity, error) {
	if v == nil || len(rawToken) == 0 || len(rawToken) > maxIdentityTokenBytes {
		return SandboxIdentity{}, ErrInvalidWorkloadIdentity
	}
	var claims workloadidentity.SandboxRelayClaims
	if err := v.signedClaims(rawToken, &claims); err != nil {
		return SandboxIdentity{}, err
	}
	audience := workloadidentity.OutboundRelayAudience
	if len(claims.Audience) != 1 || claims.Audience[0] != audience || claims.InstanceID == "" ||
		claims.Subject != workloadidentity.SandboxRelaySubjectPrefix+claims.SandboxID || claims.ID == "" ||
		claims.IssuedAt == nil || claims.NotBefore == nil || claims.Expiry == nil {
		return SandboxIdentity{}, ErrInvalidWorkloadIdentity
	}
	for _, id := range []string{claims.AccountID, claims.SandboxID} {
		if _, err := uuid.Parse(id); err != nil {
			return SandboxIdentity{}, ErrInvalidWorkloadIdentity
		}
	}
	if claims.Expiry.Time().Before(claims.IssuedAt.Time()) || claims.Expiry.Time().Sub(claims.IssuedAt.Time()) > maxIdentityTTL ||
		claims.NotBefore.Time().After(claims.IssuedAt.Time()) {
		return SandboxIdentity{}, ErrInvalidWorkloadIdentity
	}
	if err := claims.ValidateWithLeeway(jwt.Expected{Issuer: v.issuer, Subject: claims.Subject,
		AnyAudience: jwt.Audience{audience}, Time: v.now()}, identityClockSkew); err != nil {
		return SandboxIdentity{}, ErrInvalidWorkloadIdentity
	}
	return SandboxIdentity{AccountID: claims.AccountID, SandboxID: claims.SandboxID, InstanceID: claims.InstanceID}, nil
}

// relaySandboxFromContext returns the verified session of a relay request.
func relaySandboxFromContext(ctx context.Context) (SandboxIdentity, bool) {
	principal, ok := relayPrincipalFromContext(ctx)
	if !ok || principal.sandbox == nil {
		return SandboxIdentity{}, false
	}
	return *principal.sandbox, true
}

// serveSandbox answers a session's relay request: the MCP gateway and the
// session's own actions where they are on, and 404 for every other path, so a session reaches no integration,
// model or route of the account through the relay.
func (h *Handler) serveSandbox(w http.ResponseWriter, r *http.Request) {
	if h.SandboxSelf != nil && r.URL.EscapedPath() == api.SandboxSelfPath {
		h.SandboxSelf.ServeHTTP(w, r)
		return
	}
	if h.SandboxMCP == nil || r.URL.EscapedPath() != CapabilityMCPPath {
		writeProblem(w, http.StatusNotFound, "outbound_integration_not_found", "Outbound integration not found", "")
		return
	}
	h.SandboxMCP.ServeHTTP(w, r)
}

// SandboxMCPStore reads and counts what sessions may call.
type SandboxMCPStore interface {
	LiveSandboxMCP(ctx context.Context, c agentstore.SandboxMCPCaller) (agentstore.SandboxMCPGrant, bool, error)
	ReserveSandboxMCPCall(ctx context.Context, sandboxID string, budget int) (bool, error)
	CountRefusedSandboxMCPCall(ctx context.Context, sandboxID string) error
}

// NewSandboxMCPGateway returns the gateway for sandbox sessions. metrics may
// be the agent runs' gateway's: they count the same calls.
func NewSandboxMCPGateway(h *Handler, store SandboxMCPStore, metrics *CapabilityMetrics) (*CapabilityGateway, error) {
	if store == nil {
		return nil, errors.New("sandbox mcp gateway: a store is required")
	}
	callers := sandboxCallers{store: store}
	g, err := NewCapabilityGateway(callers, nil, metrics)
	if err != nil {
		return nil, err
	}
	g.sandboxes = true
	if g.Connections, err = NewAgentConnections(h, callers); err != nil {
		return nil, err
	}
	return g, nil
}

// sandboxCallers is the capability store of sessions. It implements none of
// the optional stores, so approvals, tool limits and the timeline stay off.
type sandboxCallers struct{ store SandboxMCPStore }

var _ AgentCapabilityStore = sandboxCallers{}

func (s sandboxCallers) AgentRunCapabilities(ctx context.Context, run AgentRunIdentity) (AgentRunCapabilities, bool, error) {
	grant, live, err := s.store.LiveSandboxMCP(ctx, agentstore.SandboxMCPCaller{AccountID: run.AccountID, SandboxID: run.SandboxID, InstanceID: run.InstanceID})
	if err != nil || !live {
		return AgentRunCapabilities{}, false, err
	}
	return AgentRunCapabilities{Policy: grant.MCP.Policy(grant.Plan), Plan: grant.Plan, tenantID: grant.TenantID}, true, nil
}

// ReserveToolCall counts the call in the session's UTC day. The connection
// checks the session again right before it sends the call.
func (s sandboxCallers) ReserveToolCall(ctx context.Context, run AgentRunIdentity, budget int, _ bool) (bool, error) {
	return s.store.ReserveSandboxMCPCall(ctx, run.SandboxID, budget)
}

func (s sandboxCallers) RecordDecision(ctx context.Context, run AgentRunIdentity, _, _ string) error {
	return s.store.CountRefusedSandboxMCPCall(ctx, run.SandboxID)
}

// MarkTainted has nothing to do: a session's policy has no tool that taint
// changes.
func (s sandboxCallers) MarkTainted(context.Context, AgentRunIdentity, string) (bool, error) {
	return false, nil
}
