package agentpurchases

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/purchase"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/purchases"
)

// ListPolicies is GET /v1/purchase-policies.
func (h *Handler) ListPolicies(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := h.caller(w, r, acct, false)
	if !ok {
		return
	}
	rows, err := h.Store.Policies(r.Context(), c.org, h.now())
	if err != nil {
		h.fail(w, r, acct, "policies.list", err)
		return
	}
	out := api.PurchasePolicyList{Items: make([]api.PurchasePolicy, 0, len(rows))}
	for _, row := range rows {
		out.Items = append(out.Items, policyJSON(row))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// SetPolicy is PUT /v1/purchase-policies.
func (h *Handler) SetPolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := h.caller(w, r, acct, true)
	if !ok {
		return
	}
	var req api.SetPurchasePolicyRequest
	if !httpkit.DecodeJSONLimit(w, r, &req, api.AgentRequestMaxBytes) {
		return
	}
	scope, ok := h.scope(w, r, acct, c, req)
	if !ok {
		return
	}
	days := api.AgentPurchasePolicyDefaultDays
	if req.ExpiresInDays != nil {
		days = *req.ExpiresInDays
	}
	now := h.now()
	if days < 1 || days > api.AgentPurchasePolicyMaxDays {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodePurchasePolicyInvalid, "Invalid purchase policy", "expires_in_days must be between 1 and the maximum").
			WithLimit(api.AgentPurchasePolicyMaxDays, int64(days)))
		return
	}
	rule := purchase.Policy{MaxPerPurchase: req.MaxPerPurchaseMicroUSD, MaxPerDay: req.MaxPerDayMicroUSD, MaxPerMonth: req.MaxPerMonthMicroUSD,
		Sellers: req.Sellers, AskAbove: req.AskAboveMicroUSD, TrustListedSellers: req.TrustListedSellers, ExpiresAt: now.AddDate(0, 0, days)}
	id, err := h.Store.SetPolicy(r.Context(), c.account, scope, rule, c.by(), now)
	switch {
	case errors.Is(err, purchase.ErrPolicy):
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodePurchasePolicyInvalid, "Invalid purchase policy", err.Error()))
		return
	case errors.Is(err, purchases.ErrTooMany):
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Too many purchase policies", "clear a policy first").
			WithLimit(api.AgentPurchasePoliciesMax, api.AgentPurchasePoliciesMax))
		return
	case err != nil:
		h.fail(w, r, acct, "policies.set", err)
		return
	}
	h.audit(r, c, "agent_purchases.policy_set", map[string]any{"policy_id": id.String(), "agent": req.Agent, "tenant": req.Tenant,
		"max_per_purchase_microusd": rule.MaxPerPurchase, "max_per_day_microusd": rule.MaxPerDay, "max_per_month_microusd": rule.MaxPerMonth,
		"ask_above_microusd": rule.AskAbove, "sellers": rule.Sellers, "trust_listed_sellers": rule.TrustListedSellers})
	h.writePolicy(w, r, acct, c, id)
}

func (h *Handler) writePolicy(w http.ResponseWriter, r *http.Request, acct state.Account, c caller, id uuid.UUID) {
	rows, err := h.Store.Policies(r.Context(), c.org, h.now())
	if err != nil {
		h.fail(w, r, acct, "policies.get", err)
		return
	}
	for _, row := range rows {
		if row.ID == id {
			httpkit.WriteJSON(w, http.StatusOK, policyJSON(row))
			return
		}
	}
	notFound(w, api.CodePurchasePolicyNotFound, "purchase policy: it was cleared meanwhile")
}

func (h *Handler) scope(w http.ResponseWriter, r *http.Request, acct state.Account, c caller, req api.SetPurchasePolicyRequest) (purchases.Scope, bool) {
	scope := purchases.Scope{Org: c.org}
	tenant, ok := h.tenant(w, r, acct, c, req.Tenant)
	if !ok {
		return scope, false
	}
	scope.Tenant = tenant
	if req.Agent != "" {
		if scope.Agent, ok = h.agent(w, r, acct, c, req.Agent); !ok {
			return scope, false
		}
	}
	return scope, true
}

func (h *Handler) agent(w http.ResponseWriter, r *http.Request, acct state.Account, c caller, name string) (uuid.NullUUID, bool) {
	id, err := h.Store.AgentInOrg(r.Context(), c.account, c.org, name)
	if errors.Is(err, purchases.ErrNotFound) {
		api.WriteProblem(w, api.ErrValidation("agent is not an agent of this organization"))
		return uuid.NullUUID{}, false
	}
	if err != nil {
		h.fail(w, r, acct, "agent.get", err)
		return uuid.NullUUID{}, false
	}
	return uuid.NullUUID{UUID: id, Valid: true}, true
}

// ClearPolicy is DELETE /v1/purchase-policies/{id}. Without the
// organization's own policy nothing can be bought; clearing a narrower one
// allows more, so the route asks for what setting one does.
func (h *Handler) ClearPolicy(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := h.caller(w, r, acct, true)
	if !ok {
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err == nil {
		err = h.Store.ClearPolicyByID(r.Context(), c.org, id)
	} else {
		err = purchases.ErrNotFound
	}
	if errors.Is(err, purchases.ErrNotFound) {
		notFound(w, api.CodePurchasePolicyNotFound, "purchase policy")
		return
	}
	if err != nil {
		h.fail(w, r, acct, "policies.clear", err)
		return
	}
	h.audit(r, c, "agent_purchases.policy_cleared", map[string]any{"policy_id": id.String()})
	w.WriteHeader(http.StatusNoContent)
}

func policyJSON(p purchases.PolicyUse) api.PurchasePolicy {
	return api.PurchasePolicy{ID: p.ID.String(), Agent: text(p.AgentID), Tenant: text(p.PlatformTenantID),
		PurchasePolicyRules: api.PurchasePolicyRules{MaxPerPurchaseMicroUSD: p.MaxPerPurchaseMicrousd, MaxPerDayMicroUSD: p.MaxPerDayMicrousd,
			MaxPerMonthMicroUSD: p.MaxPerMonthMicrousd, AskAboveMicroUSD: p.AskAboveMicrousd, Sellers: p.Sellers, TrustListedSellers: p.TrustListedSellers},
		ExpiresAt: p.ExpiresAt.UTC(), UpdatedAt: p.UpdatedAt.UTC(), Used: p.Used, UsedTest: p.UsedTest}
}

// ListPurchases is GET /v1/agent-purchases.
func (h *Handler) ListPurchases(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := h.caller(w, r, acct, false)
	if !ok {
		return
	}
	f, ok := h.filter(w, r, acct, c)
	if !ok {
		return
	}
	page := f.Limit
	f.Limit++ // one more tells whether another page follows
	rows, err := h.Store.Purchases(r.Context(), c.org, f)
	if err != nil {
		h.fail(w, r, acct, "purchases.list", err)
		return
	}
	out := api.AgentPurchaseList{Items: make([]api.AgentPurchase, 0, len(rows))}
	if len(rows) > page {
		rows = rows[:page]
		out.NextBefore = rows[page-1].ID.String()
	}
	for _, row := range rows {
		out.Items = append(out.Items, purchases.View(row))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (h *Handler) filter(w http.ResponseWriter, r *http.Request, acct state.Account, c caller) (purchases.Filter, bool) {
	q := r.URL.Query()
	f := purchases.Filter{State: q.Get("state"), Limit: api.AgentPurchasesPageDefault}
	if f.State != "" && !purchase.State(f.State).Valid() {
		api.WriteProblem(w, api.ErrValidation("state is not a purchase state"))
		return f, false
	}
	for name, to := range map[string]*uuid.NullUUID{"run_id": &f.Run, "tenant": &f.Tenant, "before": &f.Before} {
		if raw := q.Get(name); raw != "" {
			id, err := uuid.Parse(raw)
			if err != nil {
				api.WriteProblem(w, api.ErrValidation(name+" must be a UUID"))
				return f, false
			}
			*to = uuid.NullUUID{UUID: id, Valid: true}
		}
	}
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > api.AgentPurchasesPageMax {
			api.WriteProblem(w, api.ErrValidation("limit must be between 1 and "+strconv.Itoa(api.AgentPurchasesPageMax)))
			return f, false
		}
		f.Limit = n
	}
	if name := q.Get("agent"); name != "" {
		id, err := uuid.Parse(name)
		if err != nil { // a deleted agent's purchases can still be listed by its ID
			var ok bool
			f.Agent, ok = h.agent(w, r, acct, c, name)
			return f, ok
		}
		f.Agent = uuid.NullUUID{UUID: id, Valid: true}
	}
	return f, true
}

// GetPurchase is GET /v1/agent-purchases/{id}.
func (h *Handler) GetPurchase(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := h.caller(w, r, acct, false)
	if !ok {
		return
	}
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		notFound(w, api.CodeAgentPurchaseNotFound, "purchase")
		return
	}
	row, err := h.Store.Purchase(r.Context(), c.org, id)
	if errors.Is(err, purchases.ErrNotFound) {
		notFound(w, api.CodeAgentPurchaseNotFound, "purchase")
		return
	}
	if err != nil {
		h.fail(w, r, acct, "purchases.get", err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, purchases.View(row))
}
