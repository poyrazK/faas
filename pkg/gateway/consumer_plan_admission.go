package gateway

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// ConsumerPlanPolicy is what a consumer's current plan enforces (ADR-953).
// Zero limits mean unlimited; RouteWeights makes the monthly cap count the
// same weighted units as billing.
type ConsumerPlanPolicy struct {
	PlanID               string
	AppID                string
	MaxRequestsPerMinute int64
	MaxUnitsPerMonth     int64
	RouteWeights         map[string]int64
	// RouteLimits cap single billing routes, such as one MCP tool, per
	// consumer (ADR-20261123192254).
	RouteLimits map[string]api.APIConsumerPlanRouteLimit
	// AlertThresholdsPercent travel to admission, which records crossings
	// and enqueues consumer.usage_threshold webhooks (ADR-849).
	AlertThresholdsPercent []int32
	// SpendCapped holds, on any plan, while apid's last check found the
	// month's amount due past the consumer's spend cap (ADR-1306).
	SpendCapped        bool
	SpendCapMillicents int64
	SpendDueMillicents int64
	SpendCurrency      string
	// OverdueBlocked holds, on any plan, while apid finds an exported
	// invoice of the consumer overdue under its app's policy (ADR-1315).
	OverdueBlocked bool
	OverdueDueAt   time.Time
	// Members are the consumer's active team members by ID; nil without a
	// team (ADR-20261209184216 §5).
	Members map[string]ConsumerPlanMember
	// MemberID and MemberMonthlyUnitCap are the request's member (named in
	// a usage alert it crosses) and its own monthly unit cap (0 = none),
	// set per request by forMember.
	MemberID             string
	MemberMonthlyUnitCap int64
}

// ConsumerPlanMember is an active team member as admission sees it.
type ConsumerPlanMember struct {
	MonthlyUnitCap int64
	// Manager is an owner or admin.
	Manager bool
}

// forMember returns the policy for one request by memberID: a member with
// a cap is admitted against it as well as the team's plan.
func (p ConsumerPlanPolicy) forMember(memberID string) ConsumerPlanPolicy {
	p.MemberID, p.MemberMonthlyUnitCap = "", 0
	if m, ok := p.Members[memberID]; ok {
		p.MemberID, p.MemberMonthlyUnitCap = memberID, max(m.MonthlyUnitCap, 0)
	}
	return p
}

// offersUpgrade reports whether a refusal shows the team's upgrade link to
// memberID: only owners and admins of a team see it (ADR-20261209184216 §5).
func (p ConsumerPlanPolicy) offersUpgrade(memberID string) bool {
	if p.Members == nil || memberID == "" {
		return true
	}
	return p.Members[memberID].Manager
}

// limits reports whether route needs a counter: the plan has a plan-wide
// limit, or caps this route. A plan that caps only some routes costs other
// routes one cached lookup and no counter write.
func (p ConsumerPlanPolicy) limits(route string) bool {
	if p.MaxRequestsPerMinute > 0 || p.MaxUnitsPerMonth > 0 || p.MemberMonthlyUnitCap > 0 {
		return true
	}
	_, ok := p.RouteLimits[route]
	return ok
}

// units is what a request counts toward the monthly cap: its route weight,
// 1 by default, and 0 for MCP protocol overhead, which is not billed
// (ADR-20261123192254).
func (p ConsumerPlanPolicy) units(r *http.Request) int64 {
	if mcpProtocolOverheadFrom(r) {
		return 0
	}
	if weight, ok := p.RouteWeights[planRouteFrom(r)]; ok && weight > 0 {
		return weight
	}
	return 1
}

// ConsumerPlanDecision is one admission outcome; Scope is "minute" or
// "month" when a limit denied the request.
type ConsumerPlanDecision struct {
	Allowed           bool
	Scope             string
	Limit             int64
	Observed          int64
	RetryAfterSeconds int64
}

// ConsumerPlanStore resolves a consumer's plan policy and admits requests
// against one cross-replica counter row. Like tenant budgets, it never falls
// back to a replica-local allowance.
type ConsumerPlanStore interface {
	ConsumerPlanPolicy(ctx context.Context, accountID, appID, consumerID string) (ConsumerPlanPolicy, error)
	AdmitConsumerPlanRequest(ctx context.Context, accountID, consumerID string, policy ConsumerPlanPolicy, route string, units int64) (ConsumerPlanDecision, error)
}

// consumerPlanPolicyTTL bounds how stale a cached policy can be: a plan
// change or limit update takes effect at the gateway within this window.
const consumerPlanPolicyTTL = 15 * time.Second

type cachedConsumerPlanPolicy struct {
	policy  ConsumerPlanPolicy
	expires time.Time
}

type consumerPlanPolicyCache struct{ entries sync.Map } // consumerID → cachedConsumerPlanPolicy

// WithConsumerPlanStore arms plan enforcement for consumer-attributed
// traffic.
func (h *Handler) WithConsumerPlanStore(store ConsumerPlanStore) *Handler {
	h.consumerPlanStore = store
	h.consumerPlanPolicies = &consumerPlanPolicyCache{}
	return h
}

func (h *Handler) consumerPlanPolicy(ctx context.Context, app App, consumerID string) (ConsumerPlanPolicy, error) {
	now := time.Now()
	if v, ok := h.consumerPlanPolicies.entries.Load(consumerID); ok {
		if cached := v.(cachedConsumerPlanPolicy); now.Before(cached.expires) {
			return cached.policy, nil
		}
	}
	policy, err := h.consumerPlanStore.ConsumerPlanPolicy(ctx, app.AccountID, app.ID, consumerID)
	if err != nil {
		return ConsumerPlanPolicy{}, err
	}
	h.consumerPlanPolicies.entries.Store(consumerID, cachedConsumerPlanPolicy{policy: policy, expires: now.Add(consumerPlanPolicyTTL)})
	return policy, nil
}

// enforceConsumerPlan admits a consumer's request against its plan's
// per-minute request limit and monthly weighted-unit cap. Plans, spend caps
// and overdue holds are API monetization, so it admits everything while
// monetization is off (ADR-20261018090210). Denied and
// unverifiable requests never become billable. Consumers on unlimited plans
// cost one cached lookup and no counter write.
func (h *Handler) enforceConsumerPlan(w http.ResponseWriter, r *http.Request, rec *statusRecorder, app App, deploymentSmoke bool) bool {
	auth := authenticatedFrom(r.Context())
	consumerID := auth.ConsumerID
	// A stage's consumers are not metered against consumer plans
	// (ADR-20261104120000 amendment 2026-11-22).
	if deploymentSmoke || h.consumerPlanStore == nil || consumerID == "" || auth.StageConsumer || !h.APIMonetizationEnabledFor(app.AccountID) {
		return true
	}
	policy, err := h.consumerPlanPolicy(r.Context(), app, consumerID)
	if err == nil && policy.SpendCapped {
		h.denySpendCapped(w, r, rec, app, policy)
		return false
	}
	if err == nil && policy.OverdueBlocked {
		h.denyOverdue(w, r, rec, app, policy)
		return false
	}
	if err == nil {
		policy = policy.forMember(auth.ConsumerMemberID)
	}
	route := planRouteFrom(r)
	if err == nil && !policy.limits(route) {
		return true
	}
	var decision ConsumerPlanDecision
	if err == nil {
		decision, err = h.consumerPlanStore.AdmitConsumerPlanRequest(r.Context(), app.AccountID, consumerID, policy, route, policy.units(r))
	}
	if err != nil {
		if h.log != nil {
			h.log.Error("consumer plan admission unavailable", "err", err, "consumer_id", consumerID)
		}
		suppressFinancialUsage(r)
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeConsumerPlanLimitUnavailable,
			"Plan limit unavailable", "request admission could not be verified"))
		h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
		return false
	}
	if decision.Allowed {
		return true
	}
	suppressFinancialUsage(r)
	w.Header().Set("Retry-After", strconv.FormatInt(max(1, decision.RetryAfterSeconds), 10))
	w.Header().Set("X-Faas-Rate-Limit-Scope", "consumer-plan-"+strings.ReplaceAll(decision.Scope, "_", "-"))
	problem := consumerPlanProblem(decision, route)
	// A member's own cap is the team's choice, not the plan's: no upgrade
	// lifts it, and only owners and admins see the team's upgrade link.
	if decision.Scope != "member_month" && policy.offersUpgrade(auth.ConsumerMemberID) {
		problem.UpgradeURL = h.consumerUpgradeURL(r.Context(), app, consumerID)
	}
	// ADR-20261125230541: an MCP client reads a JSON-RPC answer, not the 429.
	if !h.writeMCPPlanRefusal(w, r, mcpPlanRefusal{code: problem.Code, message: mcpPlanRefusalMessage(decision, route),
		upgradeURL: problem.UpgradeURL, retryAfter: max(1, decision.RetryAfterSeconds),
		limit: problem.Limit, observed: problem.Observed, docsURL: problem.DocsURL}) {
		api.WriteProblem(w, problem)
	}
	h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
	return false
}

// consumerPlanProblem is the 429 for a denied admission.
func consumerPlanProblem(decision ConsumerPlanDecision, route string) *api.Problem {
	if decision.Scope == "member_month" {
		return api.NewProblem(http.StatusTooManyRequests, api.CodeConsumerMemberLimitExceeded, "Member limit exceeded",
			consumerPlanDenialDetail(decision, route)).WithLimit(decision.Limit, decision.Observed).
			WithDocs("https://gregale.dev/docs/api-monetization#consumer-teams")
	}
	problem := api.NewProblem(http.StatusTooManyRequests, api.CodeConsumerPlanLimitExceeded, "Plan limit exceeded", consumerPlanDenialDetail(decision, route))
	if strings.HasPrefix(decision.Scope, "route_") {
		problem = problem.WithLimit(decision.Limit, decision.Observed).WithDocs("https://gregale.dev/docs/api-monetization#route-limits")
	}
	return problem
}

func consumerPlanDenialDetail(decision ConsumerPlanDecision, route string) string {
	limit, observed := strconv.FormatInt(decision.Limit, 10), strconv.FormatInt(decision.Observed, 10)
	switch decision.Scope {
	case "member_month":
		return "your team allows you " + limit + " units per month; " + observed + " are used"
	case "month":
		return "the consumer's plan allows " + limit + " units per month; " + observed + " are used"
	case "route_minute":
		return "the consumer's plan allows " + limit + " requests per minute on " + route
	case "route_month":
		return "the consumer's plan allows " + limit + " requests per month on " + route + "; " + observed + " are used"
	}
	return "the consumer's plan allows " + limit + " requests per minute"
}

// denyOverdue refuses a consumer with an overdue invoice with a 402; the
// request is never billed.
func (h *Handler) denyOverdue(w http.ResponseWriter, r *http.Request, rec *statusRecorder, app App, policy ConsumerPlanPolicy) {
	suppressFinancialUsage(r)
	w.Header().Set("X-Faas-Rate-Limit-Scope", "consumer-invoice-overdue")
	detail := "an invoice due " + policy.OverdueDueAt.UTC().Format(time.DateOnly) + " is unpaid; requests resume once it is paid"
	api.WriteProblem(w, api.NewProblem(http.StatusPaymentRequired, api.CodeConsumerInvoiceOverdue, "Invoice overdue", detail).
		WithDocs("https://gregale.dev/docs/api-monetization#overdue-invoices"))
	h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
}

// denySpendCapped refuses a consumer past its monthly spend cap with a 402
// carrying the cap and the amount due; the request is never billed.
func (h *Handler) denySpendCapped(w http.ResponseWriter, r *http.Request, rec *statusRecorder, app App, policy ConsumerPlanPolicy) {
	suppressFinancialUsage(r)
	w.Header().Set("X-Faas-Rate-Limit-Scope", "consumer-spend-cap")
	detail := "the consumer's monthly spend cap is " + strconv.FormatInt(policy.SpendCapMillicents, 10) + " " + policy.SpendCurrency +
		" millicents; " + strconv.FormatInt(policy.SpendDueMillicents, 10) + " are due this month after prepaid credit"
	api.WriteProblem(w, api.NewProblem(http.StatusPaymentRequired, api.CodeConsumerSpendCapReached, "Spend cap reached", detail).
		WithLimit(policy.SpendCapMillicents, policy.SpendDueMillicents).WithDocs("https://gregale.dev/docs/api-monetization#spend-caps"))
	h.observe(r, rec.status, app.ID, string(app.Plan), false, Target{})
}
