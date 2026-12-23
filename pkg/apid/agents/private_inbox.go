package agents

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// Only propagate the original authority, never the callback URL or its signature.
func privateInbox(ctx context.Context, g CallbackToken) context.Context {
	return state.WithPrivateAgentInbox(ctx, inboxGrant(g))
}

func privateInboxWithAccess(ctx context.Context, g CallbackToken, access state.AgentInboxAccess) context.Context {
	grant := inboxGrant(g)
	grant.Access = access
	return state.WithPrivateAgentInbox(ctx, grant)
}

func inboxGrant(g CallbackToken) state.AgentInboxGrant {
	return state.AgentInboxGrant{AccountID: g.AccountID, IssuedAt: g.IssuedAt,
		IssuerOrg: g.IssuerOrgID, IssuerAccount: g.IssuerAccountID, IssuerRevision: g.IssuerOrgVersion}
}

type inboxReader interface {
	AgentInboxPayload(context.Context, state.AgentInboxAddress, string) (state.AgentInboxPayload, error)
}

// ResolveInboxPayload serves the owning app. The opaque ID alone grants
// nothing. Check the actual endpoint, delivery lane and original issuer.
func (h *Handler) ResolveInboxPayload(w http.ResponseWriter, r *http.Request, caller CallbackCaller) {
	w.Header().Set("Cache-Control", "no-store")
	store, ok := h.Inbox.(inboxReader)
	if !ok || !h.callbacksConfigured() {
		api.WriteProblem(w, api.ErrCapacity("private inbox unavailable"))
		return
	}
	var req struct {
		ID         string `json:"gregale_inbox_payload"`
		EndpointID string `json:"endpoint_id"`
		ThreadID   string `json:"thread_id"`
		MessageID  string `json:"message_id"`
		Kind       string `json:"kind"`
	}
	if !httpkit.DecodeJSONLimit(w, r, &req, callbackRequestMaxBytes) {
		return
	}
	if !eventUUID(req.ID) || !eventUUID(req.EndpointID) || !ValidCallbackID(req.ThreadID, api.AgentCallbackThreadIDMaxBytes) ||
		!ValidCallbackID(req.MessageID, api.AgentCallbackMessageIDMaxBytes) ||
		(req.Kind != api.AgentCallbackKindToolResult && req.Kind != api.AgentCallbackKindEvent) {
		inboxGone(w, r)
		return
	}
	ep, problem := caller.endpoint(r.Context(), h.Inbox, req.EndpointID)
	if problem != nil {
		if problem.Status == http.StatusNotFound {
			inboxGone(w, r)
			return
		}
		writeCallbackProblem(w, r, problem)
		return
	}
	a := state.AgentInboxAddress{AccountID: caller.Account.ID, AppID: ep.AppID, EndpointID: req.EndpointID, ThreadID: req.ThreadID, MessageID: req.MessageID, Kind: req.Kind}
	payload, err := store.AgentInboxPayload(r.Context(), a, req.ID)
	if errors.Is(err, state.ErrNotFound) {
		inboxGone(w, r)
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not open inbox message"))
		return
	}
	g := payload.Grant
	access := g.Access
	if access == (state.AgentInboxAccess{}) && legacyPostgresInboxResult(payload.Data) {
		access.Scope = api.ScopeDataRead
	}
	if access.Scope != "" {
		if caller.AuthorizeInboxAccess == nil {
			inboxGone(w, r)
			return
		}
		if err := caller.AuthorizeInboxAccess(r.Context(), access); errors.Is(err, state.ErrNotFound) {
			inboxGone(w, r)
			return
		} else if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not verify inbox result access"))
			return
		}
	}
	_, err = h.liveToolOwner(r.Context(), agentstore.EventOwner{AccountID: a.AccountID, EndpointID: a.EndpointID, ThreadID: a.ThreadID,
		IssuerOrg: g.IssuerOrg, IssuerAccount: g.IssuerAccount, IssuerRevision: g.IssuerRevision}, g.IssuedAt)
	if errors.Is(err, agentstore.ErrNotFound) || errors.Is(err, state.ErrNotFound) {
		inboxGone(w, r)
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not verify inbox owner"))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, json.RawMessage(payload.Data))
}

// Older query results were sealed before the grant carried a data scope.
func legacyPostgresInboxResult(data []byte) bool {
	var envelope rapToolResultMessage
	var result struct {
		DatabaseID string          `json:"database_id"`
		Columns    json.RawMessage `json:"columns"`
		Rows       json.RawMessage `json:"rows"`
	}
	return json.Unmarshal(data, &envelope) == nil && envelope.Type == rapToolResult &&
		json.Unmarshal([]byte(envelope.Text), &result) == nil &&
		result.DatabaseID != "" && len(result.Columns) != 0 && len(result.Rows) != 0
}

// Distinguish a terminal lookup from a generic 404 during rolling upgrades.
// Return the same response for unavailable, revoked and mismatched references.
func inboxGone(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Gregale-Inbox-Status", "gone")
	http.NotFound(w, r)
}
