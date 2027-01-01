// Package agentpurchases serves what people set and see of the purchases that
// hosted agents make with the customer's own wallet (ADR-20261231203032 §9):
// wallets, purchase policies and the purchases themselves. outboundd makes the
// purchases; nothing here moves money.
package agentpurchases

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/purchase"
	"github.com/onebox-faas/faas/pkg/purchase/x402"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/purchases"
)

// Store is what the handlers need of purchases.Store.
type Store interface {
	Connect(ctx context.Context, c purchases.NewConnection) (purchases.Connection, error)
	Connection(ctx context.Context, org, id uuid.UUID) (purchases.Connection, error)
	Connections(ctx context.Context, org uuid.UUID) ([]purchases.Connection, error)
	SetConnectionState(ctx context.Context, org, id uuid.UUID, state string) error
	Resume(ctx context.Context, org, id uuid.UUID) error
	SetPolicy(ctx context.Context, account uuid.UUID, scope purchases.Scope, p purchase.Policy, by uuid.NullUUID, now time.Time) (uuid.UUID, error)
	ClearPolicyByID(ctx context.Context, org, id uuid.UUID) error
	Policies(ctx context.Context, org uuid.UUID, now time.Time) ([]purchases.PolicyUse, error)
	AgentInOrg(ctx context.Context, account, org uuid.UUID, agent string) (uuid.UUID, error)
	HasTenant(ctx context.Context, account, tenant uuid.UUID) (bool, error)
	Purchase(ctx context.Context, org, id uuid.UUID) (purchases.Purchase, error)
	Purchases(ctx context.Context, org uuid.UUID, f purchases.Filter) ([]purchases.Purchase, error)
}

// Handler serves the routes.
type Handler struct {
	Store Store
	// Org is the organization the request acts for. To change something the
	// caller has to be its owner or an admin. state.ErrNotFound refuses.
	Org   func(r *http.Request, acct state.Account, change bool) (string, error)
	Audit func(ctx context.Context, action, accountID string, fields map[string]any)
	Log   *slog.Logger
	Now   func() time.Time
}

type caller struct {
	account, org uuid.UUID
	accountID    string
}

func (c caller) by() uuid.NullUUID { return uuid.NullUUID{UUID: c.account, Valid: true} }

// caller resolves who asks. A change is a person's: an agent's key is refused,
// whatever scopes it has.
func (h *Handler) caller(w http.ResponseWriter, r *http.Request, acct state.Account, change bool) (caller, bool) {
	if _, agent := httpkit.AgentKey(r); change && agent {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "A person sets what agents may buy", "an agent's key cannot change wallets or purchase policies"))
		return caller{}, false
	}
	if h.Store == nil {
		api.WriteProblem(w, api.ErrCapacity("agent purchases are unavailable"))
		return caller{}, false
	}
	org, err := h.Org(r, acct, change)
	if errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Not allowed", "only an owner or an admin of the organization can do this"))
		return caller{}, false
	}
	if err != nil {
		h.fail(w, r, acct, "organization", err)
		return caller{}, false
	}
	c := caller{accountID: acct.ID}
	if c.account, err = uuid.Parse(acct.ID); err == nil {
		c.org, err = uuid.Parse(org)
	}
	if err != nil {
		h.fail(w, r, acct, "organization", err)
		return caller{}, false
	}
	return c, true
}

func (h *Handler) fail(w http.ResponseWriter, r *http.Request, acct state.Account, operation string, err error) {
	h.Log.ErrorContext(r.Context(), "agent purchases", "operation", operation, "account_id", acct.ID, "error", err)
	api.WriteProblem(w, api.ErrCapacity("agent purchases are unavailable; retry shortly"))
}

func (h *Handler) audit(r *http.Request, c caller, action string, fields map[string]any) {
	if h.Audit != nil {
		fields["org_id"] = c.org.String()
		h.Audit(r.Context(), action, c.accountID, fields)
	}
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now()
	}
	return time.Now()
}

func notFound(w http.ResponseWriter, code, what string) {
	api.WriteProblem(w, api.NewProblem(http.StatusNotFound, code, "Not found", "no such "+what))
}

// ListConnections is GET /v1/payment-connections.
func (h *Handler) ListConnections(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := h.caller(w, r, acct, false)
	if !ok {
		return
	}
	rows, err := h.Store.Connections(r.Context(), c.org)
	if err != nil {
		h.fail(w, r, acct, "connections.list", err)
		return
	}
	out := api.PaymentConnectionList{Items: make([]api.PaymentConnection, 0, len(rows))}
	for _, row := range rows {
		out.Items = append(out.Items, connectionJSON(row))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// CreateConnection is POST /v1/payment-connections. Only the fake provider
// exists until slice 3: a wallet on a test network, without money or a key.
func (h *Handler) CreateConnection(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := h.caller(w, r, acct, true)
	if !ok {
		return
	}
	var req api.CreatePaymentConnectionRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, api.AgentRequestMaxBytes) {
		return
	}
	if req.Provider != api.PaymentProviderFake {
		api.WriteProblem(w, api.ErrValidation(`provider must be "fake": a wallet without money, on a test network`))
		return
	}
	tenant, ok := h.tenant(w, r, acct, c, req.Tenant)
	if !ok {
		return
	}
	address := make([]byte, 20)
	_, _ = rand.Read(address) // never fails
	row, err := h.Store.Connect(r.Context(), purchases.NewConnection{Account: c.account, Org: c.org, Tenant: tenant, By: c.by(), Provider: req.Provider,
		Wallet: "0x" + hex.EncodeToString(address), Network: x402.NetworkBaseSepolia})
	if err == nil {
		err = h.Store.SetConnectionState(r.Context(), c.org, row.ID, purchases.ConnectionActive)
	}
	if errors.Is(err, purchases.ErrTooMany) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Too many wallets", "remove a wallet first").
			WithLimit(api.AgentPurchaseConnectionsMax, api.AgentPurchaseConnectionsMax))
		return
	}
	if err != nil {
		h.fail(w, r, acct, "connections.create", err)
		return
	}
	row.State = purchases.ConnectionActive
	h.audit(r, c, "agent_purchases.wallet_connected", map[string]any{"connection_id": row.ID.String(), "provider": row.Provider, "tenant": req.Tenant})
	httpkit.WriteJSON(w, http.StatusCreated, connectionJSON(row))
}

// PauseConnection is POST /v1/payment-connections/{id}/pause.
func (h *Handler) PauseConnection(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.moveConnection(w, r, acct, "agent_purchases.wallet_paused", func(ctx context.Context, org, id uuid.UUID) error {
		return h.Store.SetConnectionState(ctx, org, id, purchases.ConnectionPaused)
	})
}

// ResumeConnection is POST /v1/payment-connections/{id}/resume.
func (h *Handler) ResumeConnection(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.moveConnection(w, r, acct, "agent_purchases.wallet_resumed", h.Store.Resume)
}

// DeleteConnection is DELETE /v1/payment-connections/{id}.
func (h *Handler) DeleteConnection(w http.ResponseWriter, r *http.Request, acct state.Account) {
	h.moveConnection(w, r, acct, "agent_purchases.wallet_removed", func(ctx context.Context, org, id uuid.UUID) error {
		return h.Store.SetConnectionState(ctx, org, id, purchases.ConnectionRemoved)
	})
}

func (h *Handler) moveConnection(w http.ResponseWriter, r *http.Request, acct state.Account, action string, move func(ctx context.Context, org, id uuid.UUID) error) {
	c, ok := h.caller(w, r, acct, true)
	if !ok {
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err == nil {
		err = move(r.Context(), c.org, id)
	} else {
		err = purchases.ErrNotFound
	}
	if errors.Is(err, purchases.ErrNotFound) {
		notFound(w, api.CodePaymentConnectionNotFound, "wallet, or it was removed")
		return
	}
	if err != nil {
		h.fail(w, r, acct, action, err)
		return
	}
	h.audit(r, c, action, map[string]any{"connection_id": id.String()})
	if r.Method == http.MethodDelete {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	row, err := h.Store.Connection(r.Context(), c.org, id)
	if err != nil {
		h.fail(w, r, acct, action, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, connectionJSON(row))
}

func connectionJSON(c purchases.Connection) api.PaymentConnection {
	return api.PaymentConnection{ID: c.ID.String(), Provider: c.Provider, Tenant: text(c.PlatformTenantID), WalletAddress: c.WalletAddress, Network: c.Network,
		Livemode: c.Livemode, State: c.State, CreatedAt: c.CreatedAt.UTC(), UpdatedAt: c.UpdatedAt.UTC()}
}

func text(id uuid.NullUUID) string {
	if !id.Valid {
		return ""
	}
	return id.UUID.String()
}

// tenant reads the account's own platform tenant; "" is none.
func (h *Handler) tenant(w http.ResponseWriter, r *http.Request, acct state.Account, c caller, raw string) (uuid.NullUUID, bool) {
	if raw == "" {
		return uuid.NullUUID{}, true
	}
	id, err := uuid.Parse(raw)
	has := false
	if err == nil {
		if has, err = h.Store.HasTenant(r.Context(), c.account, id); err != nil {
			h.fail(w, r, acct, "tenant.get", err)
			return uuid.NullUUID{}, false
		}
	}
	if !has {
		api.WriteProblem(w, api.ErrValidation("tenant is not one of the account's platform tenants"))
		return uuid.NullUUID{}, false
	}
	return uuid.NullUUID{UUID: id, Valid: true}, true
}
