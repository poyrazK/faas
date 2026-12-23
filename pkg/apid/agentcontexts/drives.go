package agentcontexts

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
	store "github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

// /v1/agent-contexts: the declared code and dependency contexts of
// ADR-20261027090019 (rollout step 2). apid stores the declaration and asks
// for builds; agentd pins sources and records versions.

// DriveStore is the agent context part of the store; *agentcontexts.Store
// implements it.
type DriveStore interface {
	CreateContext(ctx context.Context, accountID string, plan api.Plan, req api.CreateAgentContextRequest) (api.AgentContext, error)
	PatchContext(ctx context.Context, accountID, name string, patch api.PatchAgentContextRequest, sourcesMax int) (api.AgentContext, error)
	DeleteContext(ctx context.Context, accountID, name string) error
	Context(ctx context.Context, accountID, name string) (api.AgentContext, error)
	Contexts(ctx context.Context, accountID string) ([]api.AgentContext, error)
	RequestBuild(ctx context.Context, accountID, name string) (api.AgentContextBuild, error)
	Builds(ctx context.Context, accountID, name string, limit int) ([]api.AgentContextBuild, error)
	ContextVersions(ctx context.Context, accountID, name string) ([]api.AgentContextDriveVersion, error)
}

var _ DriveStore = (*store.Store)(nil)

const contextBodyMaxBytes = 64 << 10

func (h *Handler) driveStore(w http.ResponseWriter) (DriveStore, bool) {
	s, ok := h.store(w)
	if !ok {
		return nil, false
	}
	d, ok := s.(DriveStore)
	if !ok {
		problem(w, http.StatusServiceUnavailable, "agent_contexts_unavailable", "Agent contexts are unavailable on this control-plane host")
		return nil, false
	}
	return d, true
}

// failDrive maps agent context errors; anything else goes to fail.
func (h *Handler) failDrive(w http.ResponseWriter, r *http.Request, operation string, err error) bool {
	switch {
	case err == nil:
		return false
	case errors.Is(err, store.ErrNotFound):
		problem(w, http.StatusNotFound, "agent_context_not_found", "No such agent context")
	case errors.Is(err, store.ErrContextsLimit):
		problem(w, http.StatusForbidden, "agent_context_quota_exceeded", "The plan's agent context limit is reached; delete a context or upgrade the plan")
	case errors.Is(err, store.ErrContextExists):
		problem(w, http.StatusConflict, "agent_context_exists", "The account already has an agent context by that name")
	default:
		var p *agentcontext.Problem
		if errors.As(err, &p) && p.Code == "agent_context_too_many_sources" {
			problem(w, http.StatusForbidden, p.Code, p.Message)
			return true
		}
		return h.fail(w, r, operation, err)
	}
	return true
}

func sourcesMax(plan api.Plan) int {
	limits, _ := api.LimitsFor(plan)
	return limits.AgentContextSourcesMax
}

// CreateContext answers POST /v1/agent-contexts.
func (h *Handler) CreateContext(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.CreateAgentContextRequest
	if err := httpkit.DecodeJSONSized(r, &req, contextBodyMaxBytes); err != nil {
		problem(w, http.StatusBadRequest, api.CodeValidation, `The body must be {"name", "description"?, "sources": [...], "permissions"?, "refresh"?}`)
		return
	}
	req, err := agentcontext.NormalizeContext(req, sourcesMax(acct.Plan))
	if h.failDrive(w, r, "create agent context", err) {
		return
	}
	s, ok := h.driveStore(w)
	if !ok {
		return
	}
	out, err := s.CreateContext(r.Context(), acct.ID, acct.Plan, req)
	if h.failDrive(w, r, "create agent context", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusCreated, out)
}

// ListContexts answers GET /v1/agent-contexts.
func (h *Handler) ListContexts(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s, ok := h.driveStore(w)
	if !ok {
		return
	}
	list, err := s.Contexts(r.Context(), acct.ID)
	if h.failDrive(w, r, "list agent contexts", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.AgentContextDriveList{Contexts: list})
}

// GetContext answers GET /v1/agent-contexts/{name}.
func (h *Handler) GetContext(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, s, ok := h.driveName(w, r)
	if !ok {
		return
	}
	out, err := s.Context(r.Context(), acct.ID, name)
	if h.failDrive(w, r, "get agent context", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// PatchContext answers PATCH /v1/agent-contexts/{name}.
func (h *Handler) PatchContext(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, s, ok := h.driveName(w, r)
	if !ok {
		return
	}
	var patch api.PatchAgentContextRequest
	if err := httpkit.DecodeJSONSized(r, &patch, contextBodyMaxBytes); err != nil {
		problem(w, http.StatusBadRequest, api.CodeValidation, `The body must be {"description"?, "sources"?, "permissions"?, "refresh"?}`)
		return
	}
	out, err := s.PatchContext(r.Context(), acct.ID, name, patch, sourcesMax(acct.Plan))
	if h.failDrive(w, r, "update agent context", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// DeleteContext answers DELETE /v1/agent-contexts/{name}.
func (h *Handler) DeleteContext(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, s, ok := h.driveName(w, r)
	if !ok {
		return
	}
	if h.failDrive(w, r, "delete agent context", s.DeleteContext(r.Context(), acct.ID, name)) {
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// RequestBuild answers POST /v1/agent-contexts/{name}/builds.
func (h *Handler) RequestBuild(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, s, ok := h.driveName(w, r)
	if !ok {
		return
	}
	b, err := s.RequestBuild(r.Context(), acct.ID, name)
	if h.failDrive(w, r, "request agent context build", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusAccepted, b)
}

// ListBuilds answers GET /v1/agent-contexts/{name}/builds?limit=.
func (h *Handler) ListBuilds(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, s, ok := h.driveName(w, r)
	if !ok {
		return
	}
	limit := 0
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > api.AgentContextBuildsListMax {
			problem(w, http.StatusBadRequest, api.CodeValidation, "limit must be 1-"+strconv.Itoa(api.AgentContextBuildsListMax))
			return
		}
		limit = n
	}
	list, err := s.Builds(r.Context(), acct.ID, name, limit)
	if h.failDrive(w, r, "list agent context builds", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.AgentContextBuildList{Builds: list})
}

// ListContextVersions answers GET /v1/agent-contexts/{name}/versions.
func (h *Handler) ListContextVersions(w http.ResponseWriter, r *http.Request, acct state.Account) {
	name, s, ok := h.driveName(w, r)
	if !ok {
		return
	}
	list, err := s.ContextVersions(r.Context(), acct.ID, name)
	if h.failDrive(w, r, "list agent context versions", err) {
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, api.AgentContextDriveVersionList{Versions: list})
}

func (h *Handler) driveName(w http.ResponseWriter, r *http.Request) (string, DriveStore, bool) {
	name := r.PathValue("name")
	if !agentcontext.ValidName(name) {
		problem(w, http.StatusBadRequest, api.CodeValidation, "The context name must be a DNS label")
		return "", nil, false
	}
	s, ok := h.driveStore(w)
	return name, s, ok
}
