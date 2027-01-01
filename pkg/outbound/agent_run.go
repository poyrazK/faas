package outbound

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Agent runs reach the gateway only through their VM's relay (ADR-20261027090010 §7).
// The relay names the run; every request then checks the run's lease and its
// agent version's integrations, attributes the call to the run's tenant, and
// holds the call's estimated cost against the run's model spend cap.

// AgentRunPrincipalPrefix starts an agent run's principal ID.
const AgentRunPrincipalPrefix = "agent_run:"

// Rejection reasons of agent run calls.
const (
	ReasonAgentRunBudget     = "agent_run_budget"
	ReasonAgentRunBudgetHeld = "agent_run_budget_held"
	ReasonAgentRunUnpriced   = "agent_run_unpriced"
)

// AgentRunSpendDecision answers one reservation against a run's cap.
type AgentRunSpendDecision struct {
	Granted bool
	// LeftMillicents is the cap less settled spend, and HeldMillicents is
	// what the run's other calls in flight hold of it. Both are set on a
	// refusal.
	LeftMillicents, HeldMillicents int64
}

// AgentRunSpendLedger holds an agent run's model spend: settled spend plus
// one reservation per admitted call, keyed by the call's admission lease.
// Implementations must fail closed on store errors.
type AgentRunSpendLedger interface {
	// ReserveAgentRunSpend holds reserve against the run's cap unless settled
	// spend, live reservations and reserve would pass it. expires bounds the
	// reservation if the call never settles or releases.
	ReserveAgentRunSpend(ctx context.Context, runID, accountID, leaseID string, budget, reserve int64, expires time.Time) (AgentRunSpendDecision, error)
	// SettleAgentRunSpend replaces the call's reservation with its cost.
	SettleAgentRunSpend(ctx context.Context, runID, leaseID string, cost int64) error
	// ReleaseAgentRunSpend drops a reservation that never settled.
	ReleaseAgentRunSpend(ctx context.Context, leaseID string) error
	// MarkAgentRunActed records a call that can act at the provider. live is
	// false when the run no longer runs under the identity's lease.
	MarkAgentRunActed(ctx context.Context, run AgentRunIdentity) (live bool, err error)
}

// noteAgentRunAction marks the run before a model call that can act outside
// it leaves the gateway, and refuses the call when it cannot.
func (h *Handler) noteAgentRunAction(ctx context.Context, w http.ResponseWriter, run AgentRunIdentity, acts bool) bool {
	if !acts {
		return true
	}
	live, err := h.AgentRunSpend.MarkAgentRunActed(ctx, run)
	if err != nil {
		writeProblem(w, http.StatusServiceUnavailable, "outbound_agent_run_authorization_unavailable", "Agent run outbound authorization is unavailable", "1")
		return false
	}
	if !live {
		writeProblem(w, http.StatusForbidden, "outbound_agent_run_not_authorized", "This agent run is not authorized for the outbound integration", "")
		return false
	}
	return true
}

// modelCallActs reports whether a run's provider call may do more than
// answer (ADR-20261224110000): the provider can call an MCP server itself,
// run a stored prompt with tools of its own, or change what the account
// keeps there. A body the gateway did not read may do any of these.
func modelCallActs(r *http.Request, plan *aiCallPlan, ai *aiRequest, deferred bool) bool {
	if deferred { // a batch or a realtime session: its tools are not in this request
		return true
	}
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return false
	}
	if plan == nil || plan.unmetered {
		return true
	}
	if !plan.endpoint.metered() {
		return !aiWriteOnlyAsks(plan.path)
	}
	if ai == nil {
		return plan.hasBody
	}
	return bodyActs(ai.body)
}

// aiWriteOnlyAsks reports a free write (aiWriteFree) that changes nothing at
// the provider: it counts tokens, moderates or polls. The others upload,
// cancel, or edit what the account keeps there.
func aiWriteOnlyAsks(path string) bool {
	switch _, verb := modelAndVerb(path); verb {
	case "countTokens", "computeTokens", "fetchPredictOperation":
		return true
	}
	return matchesAnySegments(apiSegments(path), [][]string{{"moderations"}, {"responses", "input_tokens"},
		{"messages", "count_tokens"}, {"model", "*", "count-tokens"}})
}

// bodyActs looks for what lets the provider do more than answer: MCP
// servers, OpenAI's stored prompts and conversations, which a call extends,
// and Gemini's cached content, which can hold tools the call does not show.
func bodyActs(body []byte) bool {
	var call map[string]json.RawMessage
	if json.Unmarshal(body, &call) != nil {
		return true
	}
	if anySet(call, "mcp_servers", "mcpServers", "conversation", "cachedContent", "cached_content") {
		return true
	}
	// OpenAI's stored prompt is an object; a completion's prompt is text.
	if bytes.HasPrefix(call["prompt"], []byte("{")) {
		return true
	}
	raw, ok := call["tools"]
	if !ok || string(raw) == "null" {
		return false
	}
	var tools []map[string]json.RawMessage
	if json.Unmarshal(raw, &tools) != nil {
		return true
	}
	for _, tool := range tools {
		if anySet(tool, "mcp_servers", "mcpServers") || bytes.HasPrefix(tool["type"], []byte(`"mcp`)) {
			return true
		}
	}
	return false
}

// anySet reports that object gives one of keys a value.
func anySet(object map[string]json.RawMessage, keys ...string) bool {
	return slices.ContainsFunc(keys, func(key string) bool {
		raw, ok := object[key]
		return ok && string(raw) != "null" && string(raw) != "[]" && string(raw) != `""`
	})
}

// authorizeAgentRun checks the run's lease and grant for this integration,
// then replaces the caller's end-user headers with the run's own: the tenant
// is the end user, and the run is the session (ADR-20261027090010 §7).
func (h *Handler) authorizeAgentRun(w http.ResponseWriter, r *http.Request, run AgentRunIdentity, integration Integration) (AgentRunGrant, bool) {
	if integration.OwnerKind != IntegrationOwnerCustomer || integration.ProviderAuthMode != ProviderAuthManaged ||
		integration.CredentialSource != CredentialSourceCustomerSealed || integration.AIProvider == "" {
		writeProblem(w, http.StatusForbidden, "outbound_agent_run_not_authorized", "Agent runs can use only the account's own AI integrations", "")
		return AgentRunGrant{}, false
	}
	if h.AgentRunAuthorizer == nil || h.AgentRunSpend == nil {
		writeProblem(w, http.StatusServiceUnavailable, "outbound_agent_run_authorization_unavailable", "Agent run outbound authorization is unavailable", "1")
		return AgentRunGrant{}, false
	}
	grant, allowed, err := h.AgentRunAuthorizer.AuthorizeAgentRun(r.Context(), run, integration.ID)
	if err != nil {
		writeProblem(w, http.StatusServiceUnavailable, "outbound_agent_run_authorization_unavailable", "Agent run outbound authorization is unavailable", "1")
		return AgentRunGrant{}, false
	}
	if !allowed || grant.AIBudgetMillicents < 1 {
		writeProblem(w, http.StatusForbidden, "outbound_agent_run_not_authorized", "This agent run is not authorized for the outbound integration", "")
		return AgentRunGrant{}, false
	}
	r.Header.Del(api.OutboundAIUserHeader)
	if grant.TenantID != "" {
		r.Header.Set(api.OutboundAIUserHeader, grant.TenantID)
	}
	r.Header.Set(api.OutboundAISessionHeader, run.RunID)
	return grant, true
}

// admittedAgentRunCall is one admitted call of a run, before its provider call.
type admittedAgentRunCall struct {
	run         AgentRunIdentity
	grant       AgentRunGrant
	integration Integration
	plan        *aiCallPlan
	ai          *aiRequest
	lost        *aiLostCall
	leaseID     string
	timeout     time.Duration
	metricID    string
}

// reserveAgentRunSpend holds the call's estimated cost against the run's cap
// (ADR-991 hard-cap semantics). A call whose longest answer does not fit what
// is left gets a lower output ceiling that does (ADR-20261224143815). A
// billable call the gateway cannot price is refused, because the cap could
// not bound it.
func (h *Handler) reserveAgentRunSpend(ctx context.Context, w http.ResponseWriter, r *http.Request, call admittedAgentRunCall) bool {
	var reserve int64
	if call.plan != nil {
		reserve = call.plan.reserve.cost
		if !agentRunCallPriced(call.integration, call.plan) {
			h.Metrics.ObserveRejection(call.metricID, ReasonAgentRunUnpriced)
			w.Header().Set(outboundRejectionHeader, ReasonAgentRunUnpriced)
			writeProblem(w, http.StatusForbidden, "outbound_agent_run_unpriced",
				"The gateway cannot price this model, so the agent run's spend cap cannot bound it; add a price to the integration", "")
			return false
		}
	}
	decision, err := h.holdAgentRunSpend(ctx, call, reserve)
	if err == nil && !decision.Granted {
		if ceiling, capped := capAgentRunOutput(r, call, decision); capped {
			if decision, err = h.holdAgentRunSpend(ctx, call, call.plan.reserve.cost); err == nil && decision.Granted {
				w.Header().Set(AIOutputCappedHeader, strconv.FormatInt(ceiling, 10))
				h.lowerLostReservation(ctx, call)
			}
		}
	}
	if err != nil {
		writeProblem(w, http.StatusServiceUnavailable, "outbound_agent_run_authorization_unavailable", "Agent run outbound authorization is unavailable", "1")
		return false
	}
	if !decision.Granted {
		h.refuseAgentRunSpend(w, r, call, decision)
	}
	return decision.Granted
}

func (h *Handler) holdAgentRunSpend(ctx context.Context, call admittedAgentRunCall, reserve int64) (AgentRunSpendDecision, error) {
	expires := time.Now().Add(max(call.timeout, 0) + api.AgentRunAIReservationSlackSec*time.Second)
	return h.AgentRunSpend.ReserveAgentRunSpend(ctx, call.run.RunID, call.run.AccountID, call.leaseID,
		call.grant.AIBudgetMillicents, reserve, expires)
}

// refuseAgentRunSpend answers a call that does not fit the run's cap. A call
// that would fit once the run's calls in flight settle gets a 429, which SDKs
// retry. Any other gets a 403: the cap never resets, so a retry could not
// succeed.
func (h *Handler) refuseAgentRunSpend(w http.ResponseWriter, r *http.Request, call admittedAgentRunCall, decision AgentRunSpendDecision) {
	if decision.HeldMillicents > 0 && decision.LeftMillicents > 0 && leastAgentRunReserve(r, call) <= decision.LeftMillicents {
		h.Metrics.ObserveRejection(call.metricID, ReasonAgentRunBudgetHeld)
		w.Header().Set("X-Gregale-Outbound-Rejection", ReasonAgentRunBudgetHeld)
		writeProblem(w, http.StatusTooManyRequests, "outbound_agent_run_budget_held",
			"The agent run's other model calls hold the rest of its spend cap; retry shortly", "1")
		return
	}
	h.Metrics.ObserveRejection(call.metricID, ReasonAgentRunBudget)
	w.Header().Set("X-Gregale-Outbound-Rejection", ReasonAgentRunBudget)
	writeProblem(w, http.StatusForbidden, "outbound_agent_run_budget_exhausted", "The agent run's model spend cap is reached", "")
}

// capAgentRunOutput lowers a call's output ceiling, named or not, to what the
// run's cap leaves. It takes a share of the room first, so the run's parallel
// calls find some too, and then all of it. An answer shorter than
// api.OutboundAIDefaultOutputReserveTokens is worth sending only when no call
// in flight can free more room.
func capAgentRunOutput(r *http.Request, call admittedAgentRunCall, decision AgentRunSpendDecision) (int64, bool) {
	room := decision.LeftMillicents - decision.HeldMillicents
	fit := func(cost, minimum int64) (int64, bool) {
		return fitOutputCeiling(r, call.integration, call.plan, call.ai, AIBudgetLeft{Tokens: -1, CostMillicents: cost}, minimum)
	}
	if room <= 0 {
		return 0, false
	}
	if ceiling, ok := fit(room/api.AgentRunAICappedCallShare, api.OutboundAIDefaultOutputReserveTokens); ok {
		return ceiling, true
	}
	if ceiling, ok := fit(room, api.OutboundAIDefaultOutputReserveTokens); ok {
		return ceiling, true
	}
	if decision.HeldMillicents > 0 {
		return 0, false
	}
	return fit(room, api.OutboundAIBudgetOutputCapMinTokens)
}

// leastAgentRunReserve is the least the call can reserve: its cost at the
// lowest ceiling the gateway writes, or its own reservation.
func leastAgentRunReserve(r *http.Request, call admittedAgentRunCall) int64 {
	if call.plan == nil {
		return 0
	}
	if !call.plan.takesOutputCeiling(call.ai) {
		return call.plan.reserve.cost
	}
	return min(call.plan.reserve.cost, reserveAtCeiling(r, call.integration, call.plan, call.ai, api.OutboundAIBudgetOutputCapMinTokens).cost)
}

// agentRunCallPriced reports a call whose whole cost the gateway can count,
// or one that costs nothing.
func agentRunCallPriced(integration Integration, plan *aiCallPlan) bool {
	if plan.endpoint.batch {
		return !plan.batchUnpriced
	}
	return !plan.endpoint.billable() || aiModelPriced(integration, plan.reserve.estimate)
}

// settleAgentRunSpend records a finished call's cost against its run. A
// store error leaves the reservation to lapse, so the run is under-counted
// by at most that call; it is counted as a usage-record event.
func (h *Handler) settleAgentRunSpend(ctx context.Context, leaseID string, cost int64, metricIntegrationID string) {
	run, ok := relayAgentRunFromContext(ctx)
	if !ok || h.AgentRunSpend == nil || leaseID == "" {
		return
	}
	if err := h.AgentRunSpend.SettleAgentRunSpend(context.WithoutCancel(ctx), run.RunID, leaseID, max(cost, 0)); err != nil {
		h.Metrics.ObserveAIUsageRecord(metricIntegrationID, "agent_run_spend_error")
	}
}

func (h *Handler) releaseAgentRunSpend(ctx context.Context, leaseID, metricIntegrationID string) {
	if h.AgentRunSpend == nil || leaseID == "" {
		return
	}
	if err := h.AgentRunSpend.ReleaseAgentRunSpend(ctx, leaseID); err != nil {
		h.Metrics.ObserveAIUsageRecord(metricIntegrationID, "agent_run_spend_error")
	}
}
