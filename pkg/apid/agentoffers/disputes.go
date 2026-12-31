package agentoffers

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/agentcontent"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/state"
)

// Disputes of charges (ADR-20261230092924): a customer says once why a run
// should not cost it anything, and the seller accepts, which waives the
// charge, or rejects it with a reply.

const (
	disputeReasonMax = 1000
	// disputeReasonStoredMax bounds the redacted reason, which can be longer;
	// the table takes as much.
	disputeReasonStoredMax = 2 * disputeReasonMax
)

// OpenSelfDispute handles
// POST /v1/platform-tenant-self/agent-runs/{id}/dispute.
func (s *Service) OpenSelfDispute(w http.ResponseWriter, r *http.Request, acct state.Account) {
	c, ok := s.customer(w, r, acct)
	if !ok {
		return
	}
	charges, ok := s.Host.Charges()
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("agent charges are unavailable on this control-plane host"))
		return
	}
	run, ok := c.run(r.Context())
	if !ok {
		return
	}
	var body api.OpenAgentChargeDisputeRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	reason := strings.TrimSpace(body.Reason)
	if n := utf8.RuneCountInString(reason); n < 1 || n > disputeReasonMax || !utf8.ValidString(reason) {
		api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("reason must be 1 to %d characters", disputeReasonMax)))
		return
	}
	charge, err := charges.OpenAgentChargeDispute(r.Context(), acct.ID, c.tenantID, run.ID, firstRunes(agentcontent.Clean(reason), disputeReasonStoredMax))
	if err != nil {
		c.fail(r.Context(), "agent_charge.dispute", err)
		return
	}
	s.Host.Audit(r.Context(), "agent_charge.disputed", acct.ID, map[string]any{"tenant_id": c.tenantID, "run_id": charge.RunID,
		"amount_millicents": charge.AmountMillicents, "by": "tenant"})
	if run, ok = c.run(r.Context()); ok {
		c.write(http.StatusOK, customerRunJSON(run))
	}
}

func firstRunes(s string, n int) string {
	runes := []rune(s)
	return string(runes[:min(n, len(runes))])
}

// ListDisputes handles GET /v1/account/agent-charge-disputes: the disputes of
// all customers in one state, newest first.
func (s *Service) ListDisputes(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.Host.TenantsAllowed(w, acct) {
		return
	}
	charges, ok := s.Host.Charges()
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("agent charges are unavailable on this control-plane host"))
		return
	}
	disputeState, before, limit, prob := disputePage(r)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	list, err := charges.ListAgentChargeDisputes(r.Context(), acct.ID, disputeState, before, limit+1)
	if err != nil {
		s.fail(w, acct, "agent_charge_dispute.list", err)
		return
	}
	out := api.AgentChargeDisputeList{Currency: api.BillingCurrency, Items: make([]api.AgentChargeDispute, 0, len(list))}
	for i, d := range list {
		if i == limit {
			out.NextBefore = list[i-1].RunID
			break
		}
		out.Items = append(out.Items, api.AgentChargeDispute{RunID: d.RunID, TenantID: d.TenantID, Customer: d.TenantName, Agent: d.AgentName,
			AmountMillicents: d.AmountMillicents, ChargeReason: d.ChargeReason, FinishedAt: d.FinishedAt,
			AgentRunChargeDispute: disputeJSON(d.AgentRunChargeDispute)})
	}
	httpkit.WriteJSON(w, http.StatusOK, out)
}

func disputePage(r *http.Request) (disputeState, before string, limit int, prob *api.Problem) {
	query := r.URL.Query()
	disputeState, before, limit = query.Get("state"), query.Get("before"), chargePageDefault
	switch disputeState {
	case "":
		disputeState = state.AgentChargeDisputeOpen
	case state.AgentChargeDisputeOpen, state.AgentChargeDisputeAccepted, state.AgentChargeDisputeRejected:
	default:
		return "", "", 0, api.ErrValidation("state must be open, accepted or rejected")
	}
	if before != "" && uuid.Validate(before) != nil {
		return "", "", 0, api.ErrValidation("before must be the next_before of an earlier page")
	}
	if raw := query.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > chargePageMax {
			return "", "", 0, api.ErrValidation(fmt.Sprintf("limit must be 1 to %d", chargePageMax))
		}
		limit = n
	}
	return disputeState, before, limit, nil
}

// DecideDispute handles
// POST /v1/account/platform-tenants/{id}/agent-charges/{run_id}/dispute.
func (s *Service) DecideDispute(w http.ResponseWriter, r *http.Request, acct state.Account) {
	tenant, store, ok := s.charges(w, r, acct)
	if !ok {
		return
	}
	var body api.DecideAgentChargeDisputeRequest
	if !httpkit.DecodeJSONLimit(w, r, &body, requestMaxBytes) {
		return
	}
	reply := strings.TrimSpace(body.Reply)
	switch n := utf8.RuneCountInString(reply); {
	case body.Accept == nil:
		api.WriteProblem(w, api.ErrValidation("accept must be true or false"))
		return
	case n > waiverReasonMax:
		api.WriteProblem(w, api.ErrValidation(fmt.Sprintf("reply must be at most %d characters", waiverReasonMax)))
		return
	case n == 0 && !*body.Accept:
		api.WriteProblem(w, api.ErrValidation("reply must tell the customer why the charge stays"))
		return
	}
	charge, decided, err := store.DecideAgentChargeDispute(r.Context(), acct.ID, tenant.ID, r.PathValue("run_id"), *body.Accept, reply)
	if err != nil {
		s.fail(w, acct, "agent_charge.decide_dispute", err)
		return
	}
	if decided {
		fields := map[string]any{"tenant_id": tenant.ID, "run_id": charge.RunID, "accepted": *body.Accept, "amount_millicents": charge.AmountMillicents}
		if charge.Waiver != nil {
			fields["credit_grant_id"] = charge.Waiver.CreditGrantID
		}
		s.Host.Audit(r.Context(), "agent_charge.dispute_decided", acct.ID, fields)
	}
	httpkit.WriteJSON(w, http.StatusOK, chargeJSON(charge))
}

func disputeJSON(d state.AgentRunChargeDispute) api.AgentRunChargeDispute {
	return api.AgentRunChargeDispute{State: d.State, Reason: d.Reason, Reply: d.Reply, DisputedAt: d.OpenedAt, DecidedAt: d.DecidedAt}
}

// disputeProblem explains a refused dispute or decision, nil for any other
// error.
func disputeProblem(err error) *api.Problem {
	switch {
	case errors.Is(err, state.ErrAgentChargeDisputed):
		return api.NewProblem(http.StatusConflict, api.CodeAgentChargeDisputed, "Already disputed", "the run's charge can be disputed and decided once")
	case errors.Is(err, state.ErrAgentChargeNotDisputed):
		return api.NewProblem(http.StatusNotFound, api.CodeAgentChargeNotDisputed, "Not disputed", "the customer has not disputed the run's charge; waive it instead")
	case errors.Is(err, state.ErrAgentChargeDisputeLate):
		return api.NewProblem(http.StatusConflict, api.CodeAgentChargeDisputeLate, "Too late to dispute",
			fmt.Sprintf("a charge can be disputed within %d days of the run", api.AgentChargeDisputeDays))
	case errors.Is(err, state.ErrAgentChargeWaived):
		return api.NewProblem(http.StatusConflict, api.CodeAgentChargeFree, "Nothing to dispute", "the seller already waived the charge")
	}
	return nil
}
