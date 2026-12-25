package agentcontexts

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

// BindingStore is the binding part of the store (ADR-20261218233807 §3);
// *agentcontexts.Store implements it.
type BindingStore interface {
	SetBinding(ctx context.Context, accountID, appID, integrationID, name string, version int) (api.AgentContextBinding, error)
	DeleteBinding(ctx context.Context, accountID, appID, integrationID string) error
	ListBindings(ctx context.Context, accountID string) ([]api.AgentContextBinding, error)
}

var _ BindingStore = (*store.Store)(nil)

func (h *Handler) bindingStore(w http.ResponseWriter) (BindingStore, bool) {
	s, ok := h.store(w)
	if !ok {
		return nil, false
	}
	b, ok := s.(BindingStore)
	if !ok || h.LoadApp == nil {
		problem(w, http.StatusServiceUnavailable, "agent_contexts_unavailable", "Context bindings are unavailable on this control-plane host")
		return nil, false
	}
	return b, true
}

// bindingTarget loads {slug} and {integration} of a binding route.
func (h *Handler) bindingTarget(w http.ResponseWriter, r *http.Request, acct state.Account) (BindingStore, state.App, string, bool) {
	s, ok := h.bindingStore(w)
	if !ok {
		return nil, state.App{}, "", false
	}
	integrationID := r.PathValue("integration")
	if _, err := uuid.Parse(integrationID); err != nil {
		problem(w, http.StatusNotFound, "agent_context_binding_not_found", "No such AI binding")
		return nil, state.App{}, "", false
	}
	app, ok := h.LoadApp(w, r, acct, r.PathValue("slug"))
	return s, app, integrationID, ok
}

// bindingRef reads the package a binding request names.
func bindingRef(w http.ResponseWriter, r *http.Request) (string, int, bool) {
	var req api.PutAgentContextBindingRequest
	if err := httpkit.DecodeJSONSized(r, &req, 4<<10); err != nil {
		problem(w, http.StatusBadRequest, api.CodeValidation, `The body must be {"context": "<name>@<version|live>", "inject"?: "pinned"}`)
		return "", 0, false
	}
	name, version, err := agentcontext.ParseInjectRef(req.Context)
	if err != nil || (req.Inject != "" && req.Inject != api.AgentContextInjectPinned) {
		problem(w, http.StatusBadRequest, api.CodeValidation, `context must be <name>@<version|live> and inject "pinned"`)
		return "", 0, false
	}
	return name, version, true
}

// AgentBindingStore is the hosted agent part of the bindings (amendment
// 10); *agentcontexts.Store implements it.
type AgentBindingStore interface {
	SetAgentBinding(ctx context.Context, accountID, agent, name string, version int) (api.AgentContextBinding, error)
	DeleteAgentBinding(ctx context.Context, accountID, agent string) error
}

var _ AgentBindingStore = (*store.Store)(nil)

func (h *Handler) agentBindingStore(w http.ResponseWriter) (AgentBindingStore, bool) {
	s, ok := h.store(w)
	if !ok {
		return nil, false
	}
	b, ok := s.(AgentBindingStore)
	if !ok {
		problem(w, http.StatusServiceUnavailable, "agent_contexts_unavailable", "Context bindings are unavailable on this control-plane host")
	}
	return b, ok
}

// PutAgentBinding answers PUT /v1/agent-context-agent-bindings/{agent}:
// every model call of the hosted agent's runs gets the package's pinned
// files injected.
func (h *Handler) PutAgentBinding(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, version, ok := bindingRef(w, r)
	if !ok {
		return
	}
	s, ok := h.agentBindingStore(w)
	if !ok {
		return
	}
	binding, err := s.SetAgentBinding(r.Context(), acct.ID, r.PathValue("agent"), name, version)
	if h.failBinding(w, r, "set agent context binding", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, binding)
}

// DeleteAgentBinding answers DELETE /v1/agent-context-agent-bindings/{agent}.
func (h *Handler) DeleteAgentBinding(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s, ok := h.agentBindingStore(w)
	if !ok || h.failBinding(w, r, "delete agent context binding", s.DeleteAgentBinding(r.Context(), acct.ID, r.PathValue("agent"))) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// PutBinding answers PUT /v1/agent-context-bindings/{slug}/{integration}:
// the app's calls through that AI integration get the context's pinned
// files injected, unless a call names its own context.
func (h *Handler) PutBinding(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, version, ok := bindingRef(w, r)
	if !ok {
		return
	}
	s, app, integrationID, ok := h.bindingTarget(w, r, acct)
	if !ok {
		return
	}
	binding, err := s.SetBinding(r.Context(), acct.ID, app.ID, integrationID, name, version)
	if h.failBinding(w, r, "set agent context binding", err) {
		return
	}
	binding.App = app.Slug
	httpkit.WriteJSON(w, http.StatusOK, binding)
}

// DeleteBinding answers DELETE /v1/agent-context-bindings/{slug}/{integration}.
func (h *Handler) DeleteBinding(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s, app, integrationID, ok := h.bindingTarget(w, r, acct)
	if !ok {
		return
	}
	if h.failBinding(w, r, "delete agent context binding", s.DeleteBinding(r.Context(), acct.ID, app.ID, integrationID)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ListBindings answers GET /v1/agent-context-bindings.
func (h *Handler) ListBindings(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s, ok := h.bindingStore(w)
	if !ok {
		return
	}
	list, err := s.ListBindings(r.Context(), acct.ID)
	if h.failBinding(w, r, "list agent context bindings", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.AgentContextBindingList{Bindings: list})
}

func (h *Handler) failBinding(w http.ResponseWriter, r *http.Request, operation string, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, store.ErrNotFound):
		problem(w, http.StatusNotFound, "agent_context_not_found", "No such agent context package or version, or the app has no binding to that AI integration, or no such agent")
		return true
	case errors.Is(err, store.ErrPinnedTooLarge):
		problem(w, http.StatusUnprocessableEntity, "agent_context_pinned_too_large",
			fmt.Sprintf("The context's pinned files exceed %d bytes; pin fewer files or read the rest on demand", api.AgentContextInjectMaxBytes))
		return true
	}
	return h.fail(w, r, operation, err)
}
