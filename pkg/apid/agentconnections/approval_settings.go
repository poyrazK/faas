package agentconnections

import (
	"context"
	"errors"
	"net/http"

	"github.com/onebox-faas/faas/pkg/agentapproval"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// Approvals are opt-in (ADR-20261104140058 amendment 2026-12-06): by default
// a connection asks a person only before billing changes. A person widens or
// narrows that for every connection of the account, or for one connection.
// The organization's floor and the agent's budget still apply either way.

// AccountApprovals is GET /v1/account/agent-approvals: what the account's
// connections that chose nothing themselves ask a person to approve.
func AccountApprovals(d Deps) httpkit.AccountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		d.writeAccountApprovals(w, r.Context(), acct.ID)
	}
}

// SetAccountApprovals is PUT /v1/account/agent-approvals.
func SetAccountApprovals(d Deps) httpkit.AccountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		store, categories, ok := d.approvalChange(w, r)
		if !ok {
			return
		}
		if err := store.SetAccountAgentApprovalDefault(r.Context(), acct.ID, categories); err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not save the approval setting"))
			return
		}
		d.auditApprovals(r.Context(), acct.ID, "", categories)
		d.writeAccountApprovals(w, r.Context(), acct.ID)
	}
}

// ResetAccountApprovals is DELETE /v1/account/agent-approvals: back to the
// platform default.
func ResetAccountApprovals(d Deps) httpkit.AccountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		store, ok := d.approvalSettingsStore(w, r)
		if !ok {
			return
		}
		if err := store.ClearAccountAgentApprovalDefault(r.Context(), acct.ID); err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not reset the approval setting"))
			return
		}
		d.auditApprovals(r.Context(), acct.ID, "", nil)
		d.writeAccountApprovals(w, r.Context(), acct.ID)
	}
}

// ConnectionApprovals is GET /v1/agent-connections/{id}/approvals; an agent
// reads only its own.
func ConnectionApprovals(d Deps) httpkit.AccountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		k, ok := d.budgetConnection(w, r, acct)
		if !ok {
			return
		}
		d.writeConnectionApprovals(w, r.Context(), k)
	}
}

// SetConnectionApprovals is PUT /v1/agent-connections/{id}/approvals.
func SetConnectionApprovals(d Deps) httpkit.AccountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		store, categories, ok := d.approvalChange(w, r)
		if !ok {
			return
		}
		k, ok := d.budgetConnection(w, r, acct)
		if !ok {
			return
		}
		if err := store.ReplaceAPIKeyApprovalCategories(r.Context(), k.ID, categories); err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not save the approval setting"))
			return
		}
		d.auditApprovals(r.Context(), acct.ID, k.ID, categories)
		d.writeConnectionApprovals(w, r.Context(), k)
	}
}

// ResetConnectionApprovals is DELETE /v1/agent-connections/{id}/approvals:
// the connection follows its account's default again.
func ResetConnectionApprovals(d Deps) httpkit.AccountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		store, ok := d.approvalSettingsStore(w, r)
		if !ok {
			return
		}
		k, ok := d.budgetConnection(w, r, acct)
		if !ok {
			return
		}
		if err := store.ClearAPIKeyApprovalCategories(r.Context(), k.ID); err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not reset the approval setting"))
			return
		}
		d.auditApprovals(r.Context(), acct.ID, k.ID, nil)
		d.writeConnectionApprovals(w, r.Context(), k)
	}
}

// approvalSettingsStore refuses agents, which never change what they must
// ask for, and stores without the settings.
func (d Deps) approvalSettingsStore(w http.ResponseWriter, r *http.Request) (state.AgentApprovalSettingsStore, bool) {
	if _, isAgent := agentKey(r); isAgent {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Agent key cannot change approvals", "a person chooses what an agent asks approval for"))
		return nil, false
	}
	store, ok := d.Store.(state.AgentApprovalSettingsStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("approval settings are unavailable"))
		return nil, false
	}
	return store, true
}

// approvalChange also decodes and checks the requested categories.
func (d Deps) approvalChange(w http.ResponseWriter, r *http.Request) (state.AgentApprovalSettingsStore, []string, bool) {
	store, ok := d.approvalSettingsStore(w, r)
	if !ok {
		return nil, nil, false
	}
	var req api.AgentApprovalSettingsRequest
	if err := httpkit.DecodeJSON(r, &req); err != nil || req.ApprovalCategories == nil {
		api.WriteProblem(w, api.ErrValidation("send approval_categories: a list of categories, [\"all\"] or [\"none\"]"))
		return nil, nil, false
	}
	categories, err := api.NormalizeAgentApprovalCategories(req.ApprovalCategories)
	if err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return nil, nil, false
	}
	return store, categories, true
}

func (d Deps) auditApprovals(ctx context.Context, accountID, keyID string, categories []string) {
	if d.Audit == nil {
		return
	}
	data := map[string]any{"reset": categories == nil}
	if categories != nil {
		data["approval_categories"] = categories
	}
	kind := "agent.approvals_default_set"
	if keyID != "" {
		kind = "agent.approvals_set"
		data["key_id"] = keyID
	}
	d.Audit(ctx, kind, accountID, data)
}

func (d Deps) writeAccountApprovals(w http.ResponseWriter, ctx context.Context, accountID string) {
	out := api.AgentApprovalSettingsResponse{ApprovalCategories: displayOrder(agentapproval.Effective(agentapproval.Settings{})), Source: api.AgentApprovalSourceDefault}
	if store, ok := d.Store.(state.AgentApprovalSettingsStore); ok {
		categories, set, err := store.AccountAgentApprovalDefault(ctx, accountID)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not load the approval setting"))
			return
		}
		if set {
			out.ApprovalCategories, out.Source = displayOrder(agentapproval.Effective(agentapproval.Settings{AccountDefault: categories, AccountChosen: true})), api.AgentApprovalSourceAccount
		}
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func (d Deps) writeConnectionApprovals(w http.ResponseWriter, ctx context.Context, k state.APIKey) {
	settings, err := d.approvalSettings(ctx, k)
	if errors.Is(err, state.ErrNotFound) {
		err = nil
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not load the approval setting"))
		return
	}
	out := api.AgentApprovalSettingsResponse{
		ConnectionID: k.ID, ApprovalCategories: displayOrder(agentapproval.Effective(settings)),
		Source: api.AgentApprovalSourceDefault,
	}
	switch {
	case settings.Chosen:
		out.Source = api.AgentApprovalSourceConnection
	case settings.AccountChosen:
		out.Source = api.AgentApprovalSourceAccount
	}
	if len(settings.Floor) > 0 {
		out.Floor = displayOrder(agentapproval.Effective(agentapproval.Settings{Chosen: true, Floor: settings.Floor}))
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

// displayOrder lists a category set in api.AgentApprovalCategories order.
func displayOrder(set map[string]bool) []string {
	out := []string{}
	for _, category := range api.AgentApprovalCategories {
		if set[category] {
			out = append(out, category)
		}
	}
	return out
}
