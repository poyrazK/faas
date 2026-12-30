package apidserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/agentconnections"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	authmw "github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/mail"
	"github.com/onebox-faas/faas/pkg/platformflags"
	"github.com/onebox-faas/faas/pkg/state"
)

// agentPlanPurchaseRoute serves a plan mandate or agent upgrade route once
// the agent_plan_purchase flag is on for the account (ADR-20261225143614 §5).
func (s *server) agentPlanPurchaseRoute(next accountHandler) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		if !s.platformFlagFor(platformflags.AgentPlanPurchase, flagSubject(r, acct)) {
			api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "agent plan purchases are not available for this account"))
			return
		}
		next(w, r, acct)
	}
}

// postAgentPlanUpgrade is POST /v1/agent-connections/self/plan-upgrade: an
// agent moves its person's account to a higher plan (ADR-20261225143614 §2).
// A live mandate lets the request through; otherwise a person approves it,
// whatever the agent's approval categories. The change itself is the one
// PATCH /v1/account/plan makes, which stays closed to agents. The route
// replays an Idempotency-Key around the whole handler: a repeat of an accepted
// upgrade answers what the first one did even after the plan has changed.
func (s *server) postAgentPlanUpgrade(w http.ResponseWriter, r *http.Request, acct state.Account) {
	key, ok := s.planBuyingAgent(w, r)
	if !ok {
		return
	}
	var req api.AgentPlanUpgradeRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	if !slices.Contains(api.AgentMandatePlans, req.Plan) {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad plan", "plan must be hobby, pro or scale"))
		return
	}
	if !acct.Plan.IsUpgradeTo(req.Plan) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Not an upgrade",
			fmt.Sprintf("the account is on the %s plan; an agent can only move it to a higher one", acct.Plan)))
		return
	}
	// The approval and the plan change both see exactly this body.
	body, err := json.Marshal(req)
	if err != nil {
		api.WriteProblem(w, api.ErrInternal("could not read the plan"))
		return
	}
	setJSONBody(r, body)
	mandate, covered, err := s.agentPlanMandate(r.Context(), key, acct.Plan, req.Plan)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not check the agent's plan mandate; retry shortly"))
		return
	}
	if !covered {
		r.Header.Set(api.AgentReasonHeader, planUpgradeReason(acct.Plan, req.Plan))
		if s.authMw.RequireAgentApprovalForPlanUpgrade(w, r, acct, key) {
			// The answer changes when the person decides, so the same key
			// must ask again rather than replay it.
			httpkit.SkipIdempotentReplay(w)
			return
		}
		setJSONBody(r, body)
	}
	rec := &statusRecorder{ResponseWriter: w}
	s.changePlan(rec, r.WithContext(withoutBillingPortal(r.Context())), acct)
	if covered {
		s.notePlanMandateUse(r.Context(), acct, *key, mandate, req.Plan, rec.status)
	}
}

// planBuyingAgent returns the calling agent key, refusing a person's
// credential, an agent bound to one app, and an organization's key: only a
// person changes an organization's plan (requirePersonCredential).
func (s *server) planBuyingAgent(w http.ResponseWriter, r *http.Request) (*state.APIKey, bool) {
	_, key, ok := authmw.AccountFromContext(r)
	if !ok || key == nil || agentconnections.Kind(*key) == "" || key.AppID != "" {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Agent key required",
			"only an account's agent upgrades the plan here; people use PATCH /v1/account/plan or gregale billing plan"))
		return nil, false
	}
	return key, s.requirePersonCredential(w, r, "Changing the organization's plan")
}

// agentPlanMandate returns key's mandate and whether it covers the upgrade.
func (s *server) agentPlanMandate(ctx context.Context, key *state.APIKey, current, target api.Plan) (state.AgentPlanMandate, bool, error) {
	store, ok := s.store.(state.AgentPlanMandateStore)
	if !ok {
		return state.AgentPlanMandate{}, false, nil
	}
	mandate, err := store.AgentPlanMandate(ctx, key.ID)
	if errors.Is(err, state.ErrNotFound) {
		return state.AgentPlanMandate{}, false, nil
	}
	return mandate, err == nil && mandate.Covers(current, target, time.Now()), err
}

// notePlanMandateUse records a request a mandate let through and mails the
// account when the provider accepted the upgrade.
func (s *server) notePlanMandateUse(ctx context.Context, acct state.Account, key state.APIKey, mandate state.AgentPlanMandate, target api.Plan, status int) {
	s.audit.Emit(ctx, "agent_approval.plan_mandate", &acct.ID, map[string]any{
		"key_id": key.ID, "from": string(acct.Plan), "to": string(target), "status": status,
		"max_plan": string(mandate.MaxPlan), "expires_at": mandate.ExpiresAt.UTC().Format(time.RFC3339),
	})
	if status != http.StatusAccepted && status != http.StatusOK {
		return
	}
	subject, body := mail.AgentPlanUpgradeBody(key.Label, string(acct.Plan), string(target), planMonthlyPrice(target), time.Now())
	s.sendSecurityNotice(ctx, acct, agentPlanUpgradeNoticeKind, subject, body)
}

type withoutBillingPortalKey struct{}

// withoutBillingPortal marks a plan change an agent asked for. A provider's
// portal link is a signed-in session that changes the card and cancels the
// subscription, which only a person may do (GET /v1/billing/portal needs an
// administrator and a recent step-up), so no answer to an agent carries one.
func withoutBillingPortal(ctx context.Context) context.Context {
	return context.WithValue(ctx, withoutBillingPortalKey{}, true)
}

func billingPortalWithheld(ctx context.Context) bool {
	withheld, _ := ctx.Value(withoutBillingPortalKey{}).(bool)
	return withheld
}

// attachBillingPortal gives a payment problem its portal link, or tells an
// agent to hand that step to a person.
func (s *server) attachBillingPortal(ctx context.Context, problem *api.Problem, acct state.Account) {
	if billingPortalWithheld(ctx) {
		_ = problem.WithHint("Ask the account's owner to update the payment method in the billing portal (gregale billing portal), then repeat the same request. An agent cannot open the portal.")
		return
	}
	problem.BillingPortalURL = s.billingPortalURLForProvider(ctx, acct)
}

// clearAgentPlanMandates ends every mandate of a personal account when a
// person lowers or cancels its plan: the plan was too much, so no agent buys
// it back without asking. It answers 503 and reports false when it cannot.
func (s *server) clearAgentPlanMandates(w http.ResponseWriter, r *http.Request, acct state.Account) bool {
	if err := s.endAgentPlanMandates(r.Context(), acct); err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not end your agents' plan mandates, so the plan was not changed; try again"))
		return false
	}
	return true
}

// endAgentPlanMandates is clearAgentPlanMandates for a caller that answers
// with a page. An organization's plan has no mandates.
func (s *server) endAgentPlanMandates(ctx context.Context, acct state.Account) error {
	store, ok := s.store.(state.AgentPlanMandateStore)
	if !ok || acct.ResourceOrgID != "" {
		return nil
	}
	cleared, err := store.ClearAgentPlanMandates(ctx, acct.ID)
	if err != nil {
		return fmt.Errorf("end agent plan mandates: %w", err)
	}
	if cleared > 0 {
		s.audit.Emit(ctx, "agent.plan_mandates_cleared", &acct.ID, map[string]any{"count": cleared})
	}
	return nil
}

func planUpgradeReason(from, to api.Plan) string {
	return fmt.Sprintf("Upgrade the account from the %s plan to the %s plan: %s a month before tax, renewed every month.", from, to, planMonthlyPrice(to))
}

func planMonthlyPrice(plan api.Plan) string {
	return api.FormatBillingCents(api.MustLimitsFor(plan).PriceMillicents / api.MillicentsPerCent)
}

func setJSONBody(r *http.Request, body []byte) {
	r.Body = io.NopCloser(bytes.NewReader(body))
	r.ContentLength = int64(len(body))
	r.Header.Set("Content-Type", "application/json")
}
