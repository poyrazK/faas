package agentconnections

import (
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261225143614 §2: a person lets one agent connection move the account
// to a higher plan, up to a ceiling, without asking.

// PlanMandate is GET /v1/agent-connections/{id}/plan-mandate. An agent key
// reads only its own, by id or as "self".
func PlanMandate(d Deps) httpkit.AccountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		if key, isAgent := agentKey(r); isAgent && r.PathValue("id") == "self" {
			d.writePlanMandate(w, r, *key)
			return
		}
		if k, ok := d.budgetConnection(w, r, acct); ok {
			d.writePlanMandate(w, r, k)
		}
	}
}

// SetPlanMandate is PUT /v1/agent-connections/{id}/plan-mandate.
func SetPlanMandate(d Deps) httpkit.AccountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		k, store, ok := d.mandateConnection(w, r, acct)
		if !ok {
			return
		}
		var req api.AgentPlanMandateRequest
		if err := httpkit.DecodeJSON(r, &req); err != nil {
			api.WriteProblem(w, api.ErrValidation("invalid plan mandate request"))
			return
		}
		days, problem := mandateDays(req, acct.Plan)
		if problem == nil {
			problem = d.mandateSubjectProblem(r, k)
		}
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		mandate, err := store.SetAgentPlanMandate(r.Context(), state.AgentPlanMandate{
			KeyID: k.ID, MaxPlan: req.MaxPlan, ExpiresAt: time.Now().UTC().AddDate(0, 0, days), CreatedBy: acct.ID,
		})
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not save the agent's plan mandate"))
			return
		}
		if d.Audit != nil {
			d.Audit(r.Context(), "agent.plan_mandate_set", acct.ID, map[string]any{"key_id": k.ID, "max_plan": string(mandate.MaxPlan), "expires_at": mandate.ExpiresAt.UTC().Format(time.RFC3339)})
		}
		httpkit.WriteJSON(w, http.StatusOK, planMandateResponse(mandate, time.Now()))
	}
}

// ClearPlanMandate is DELETE /v1/agent-connections/{id}/plan-mandate.
func ClearPlanMandate(d Deps) httpkit.AccountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		k, store, ok := d.mandateConnection(w, r, acct)
		if !ok {
			return
		}
		if err := store.DeleteAgentPlanMandate(r.Context(), k.ID); err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not remove the agent's plan mandate"))
			return
		}
		if d.Audit != nil {
			d.Audit(r.Context(), "agent.plan_mandate_cleared", acct.ID, map[string]any{"key_id": k.ID})
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// mandateConnection resolves the connection a person changes; an agent
// cannot change a mandate, its own included.
func (d Deps) mandateConnection(w http.ResponseWriter, r *http.Request, acct state.Account) (state.APIKey, state.AgentPlanMandateStore, bool) {
	if _, isAgent := agentKey(r); isAgent {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Agent key cannot change plan mandates", "a person decides which plan an agent may buy"))
		return state.APIKey{}, nil, false
	}
	store, ok := d.Store.(state.AgentPlanMandateStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("agent plan mandates are unavailable"))
		return state.APIKey{}, nil, false
	}
	k, ok := d.budgetConnection(w, r, acct)
	return k, store, ok
}

// mandateDays checks the request and returns the mandate's lifetime in days.
func mandateDays(req api.AgentPlanMandateRequest, current api.Plan) (int, *api.Problem) {
	if !slices.Contains(api.AgentMandatePlans, req.MaxPlan) {
		return 0, api.ErrValidation("max_plan must be hobby, pro or scale")
	}
	if !current.IsUpgradeTo(req.MaxPlan) {
		return 0, api.ErrValidation("max_plan must be above the account's " + string(current) + " plan")
	}
	if req.ExpiresInDays == nil {
		return api.AgentPlanMandateDefaultDays, nil
	}
	days := *req.ExpiresInDays
	if days < 1 || days > api.AgentPlanMandateMaxDays {
		return 0, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid plan mandate",
			"expires_in_days must be between 1 and the maximum").WithLimit(api.AgentPlanMandateMaxDays, int64(days))
	}
	return days, nil
}

// mandateSubjectProblem refuses a mandate for an agent that cannot buy a
// plan: one bound to a single app, or one that acts in an organization,
// whose plan only a person changes.
func (d Deps) mandateSubjectProblem(r *http.Request, k state.APIKey) *api.Problem {
	if k.AppID != "" {
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Agent bound to one app", "this agent acts for one app and cannot change the account's plan")
	}
	if k.OrgID == "" {
		return nil
	}
	org, err := d.Store.OrgByID(r.Context(), k.OrgID)
	if err != nil {
		return api.ErrCapacity("could not check the agent's organization")
	}
	if !org.Personal {
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "Agent acts in an organization", "only a person changes an organization's plan, so an agent that acts in one cannot have a plan mandate")
	}
	return nil
}

func (d Deps) writePlanMandate(w http.ResponseWriter, r *http.Request, k state.APIKey) {
	store, ok := d.Store.(state.AgentPlanMandateStore)
	if !ok {
		httpkit.WriteJSON(w, http.StatusOK, api.AgentPlanMandateResponse{})
		return
	}
	mandate, err := store.AgentPlanMandate(r.Context(), k.ID)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrCapacity("could not load the agent's plan mandate"))
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, planMandateResponse(mandate, time.Now()))
}

func planMandateResponse(m state.AgentPlanMandate, now time.Time) api.AgentPlanMandateResponse {
	if !m.ExpiresAt.After(now) {
		return api.AgentPlanMandateResponse{}
	}
	return api.AgentPlanMandateResponse{Active: true, MaxPlan: m.MaxPlan,
		MaxMonthlyPriceCents: api.MustLimitsFor(m.MaxPlan).PriceMillicents / api.MillicentsPerCent,
		ExpiresAt:            m.ExpiresAt.UTC().Format(time.RFC3339), CreatedAt: m.CreatedAt.UTC().Format(time.RFC3339)}
}
