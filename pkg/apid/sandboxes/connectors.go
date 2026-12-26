package sandboxes

// Sandbox connectors (ADR-20261226073706 §1): processes the customer runs in
// its own network, which let the sessions that name them reach the services
// they list. apid registers them and hands out each token once; bridged holds
// their tunnels.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/sandboxconnector"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// connectorStatusTimeout bounds the relay's answer in a list.
const connectorStatusTimeout = 2 * time.Second

// ConnectorStore keeps accounts' connectors; *agentstore.Store implements it.
type ConnectorStore interface {
	CreateSandboxConnector(ctx context.Context, accountID, name string, tokenSHA256 []byte, limit int) (agentstore.SandboxConnector, error)
	SandboxConnectors(ctx context.Context, accountID string) ([]agentstore.SandboxConnector, error)
	DeleteSandboxConnector(ctx context.Context, accountID, name string) error
}

func connectorsDisabled(field string) *api.Problem {
	return api.NewProblem(http.StatusUnprocessableEntity, api.CodeSandboxConnectorsDisabled, "Connectors are off",
		field+" is not on for this installation yet")
}

func connectorNotFound(name string) *api.Problem {
	return api.NewProblem(http.StatusNotFound, api.CodeSandboxConnectorNotFound, "Connector not found",
		fmt.Sprintf("the account has no sandbox connector named %q; list them with GET /v1/sandbox-connectors", name))
}

// connectors answers the connector store, or writes why there is none.
func (h *Handler) connectors(w http.ResponseWriter) (ConnectorStore, bool) {
	if !h.configured(w) {
		return nil, false
	}
	store, ok := h.Store.(ConnectorStore)
	switch {
	case !ok:
		api.WriteProblem(w, api.ErrCapacity("sandbox connectors are unavailable on this control-plane host"))
	case !h.Connectors:
		api.WriteProblem(w, connectorsDisabled("sandbox connectors"))
	default:
		return store, true
	}
	return nil, false
}

// CreateConnector handles POST /v1/sandbox-connectors. The answer holds the
// token, which is never shown again.
func (h *Handler) CreateConnector(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.connectors(w)
	if !ok {
		return
	}
	var body api.CreateSandboxConnectorRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	if !api.ValidSandboxPrivateName(body.Name) {
		api.WriteProblem(w, api.ErrValidation("name must be 1 to 63 lowercase letters, digits and inner hyphens"))
		return
	}
	limit := api.SandboxConnectorsMax[acct.Plan.PlanIndex()]
	if limit == 0 {
		api.WriteProblem(w, api.ErrAgentLimit(acct.Plan, "SandboxConnectorsMax", 0, 1))
		return
	}
	token, err := sandboxconnector.NewToken()
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.connector.token", err))
		return
	}
	c, err := store.CreateSandboxConnector(r.Context(), acct.ID, body.Name, sandboxconnector.Hash(token), limit)
	if errors.Is(err, agentstore.ErrSandboxConnectorExists) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeSandboxConnectorExists, "Connector exists",
			fmt.Sprintf("the account has a sandbox connector named %q; delete it first or use another name", body.Name)))
		return
	}
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.connector.create", err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.connector.created", acct.ID, map[string]any{"name": c.Name})
	}
	w.Header().Set("Cache-Control", "no-store")
	httpkit.WriteJSON(w, http.StatusCreated, api.SandboxConnector{Name: c.Name, State: api.SandboxConnectorDisconnected, CreatedAt: c.CreatedAt, Token: token})
}

// ListConnectors handles GET /v1/sandbox-connectors.
func (h *Handler) ListConnectors(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.connectors(w)
	if !ok {
		return
	}
	cs, err := store.SandboxConnectors(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.connector.list", err))
		return
	}
	open, known := h.connectorStatus(r.Context(), acct.ID)
	out := api.SandboxConnectorList{Connectors: make([]api.SandboxConnector, 0, len(cs))}
	for _, c := range cs {
		view := api.SandboxConnector{Name: c.Name, State: api.SandboxConnectorUnknown, CreatedAt: c.CreatedAt}
		if status, connected := open[c.ID]; connected {
			view.State, view.Services, view.Processes, view.ConnectedSince = api.SandboxConnectorConnected, status.Services, status.Connections, &status.Since
		} else if known {
			view.State = api.SandboxConnectorDisconnected
		}
		out.Connectors = append(out.Connectors, view)
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// connectorStatus asks the relay which connectors run, or reports that it did
// not answer.
func (h *Handler) connectorStatus(ctx context.Context, accountID string) (map[string]sandboxconnector.Status, bool) {
	if h.ConnectorStatus == nil {
		return nil, false
	}
	ctx, cancel := context.WithTimeout(ctx, connectorStatusTimeout)
	defer cancel()
	open, err := h.ConnectorStatus(ctx, accountID)
	return open, err == nil
}

// DeleteConnector handles DELETE /v1/sandbox-connectors/{name}. It works while
// sessions use the connector, so a leaked token can be shut off at once.
func (h *Handler) DeleteConnector(w http.ResponseWriter, r *http.Request, acct state.Account) {
	store, ok := h.connectors(w)
	if !ok {
		return
	}
	name := r.PathValue("name")
	err := store.DeleteSandboxConnector(r.Context(), acct.ID, name)
	if errors.Is(err, agentstore.ErrNotFound) {
		api.WriteProblem(w, connectorNotFound(name))
		return
	}
	if err != nil {
		api.WriteProblem(w, h.problem(acct, "sandbox.connector.delete", err))
		return
	}
	if h.Audit != nil {
		h.Audit(r.Context(), "sandbox.connector.deleted", acct.ID, map[string]any{"name": name})
	}
	w.WriteHeader(http.StatusNoContent)
}
