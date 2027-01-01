package outbound

import (
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
)

// Per-customer UTC-day AI limits (ADR-20261212122309 slice 4).
const (
	ReasonCustomerDailyTokenLimit = "customer_daily_token_limit"
	ReasonCustomerDailyCostLimit  = "customer_daily_cost_limit"
	// ReasonHeldSuffix marks a customer limit whose rest is held by the
	// customer's calls in flight: retry shortly, the limit is not reached.
	ReasonHeldSuffix = "_held"
)

// Customer limit refusal code and title; writeAdmissionRefusal passes them
// as constants so cmd/errorcodes-md lists them in docs/error-codes.md.
const (
	CodeAICustomerLimit  = "outbound_ai_customer_limit"
	titleAICustomerLimit = "The customer this AI call serves reached its daily limit on this integration"
	aiCustomerLimitDocs  = "https://gregale.dev/docs/ai-gateway#spend-per-customer"
	// CodeAICustomerLimitHeld refuses a call while the customer's calls in
	// flight hold the rest of its daily limit; it frees as they settle.
	CodeAICustomerLimitHeld  = "outbound_ai_customer_limit_held"
	titleAICustomerLimitHeld = "The customer's AI calls in flight hold the rest of its daily limit on this integration; retry shortly"
)

// AICustomerLimitRefusal is the limit and the customer's settled UTC-day
// use behind a customer-limit refusal. Kind is "tokens" or "cost"
// (millicents).
type AICustomerLimitRefusal struct {
	Kind            string
	Limit, Observed int64
	// FromPlan reports that the customer's tenant plan set the limit
	// (ADR-20261219084814 §5).
	FromPlan bool
}

// aiCustomerState is one customer's effective limits, settled UTC day and
// live reservations as admission reads them.
type aiCustomerState struct {
	tokenLimit, costLimit int64
	tokens, cost          int64
	heldTokens, heldCost  int64
	// tokenFromPlan and costFromPlan report that the tenant plan set the
	// limit, no own override above it.
	tokenFromPlan, costFromPlan bool
}

// aiCustomerRefusal describes a refusal by one of the customer's limits
// once its settled use reached it; nil for any other reason, including a
// reservation that does not fit and a limit held by calls in flight, which
// is not reached and publishes no event (code review of #8792).
func aiCustomerRefusal(reason string, state aiBudgetState, limits aiBudgetLimits) *AICustomerLimitRefusal {
	switch {
	case reason == ReasonCustomerDailyTokenLimit && limits.customerTokens != nil && state.customerTokens >= *limits.customerTokens:
		return &AICustomerLimitRefusal{Kind: "tokens", Limit: *limits.customerTokens, Observed: state.customerTokens,
			FromPlan: limits.customerTokensFromPlan}
	case reason == ReasonCustomerDailyCostLimit && limits.customerCost != nil && state.customerCost >= *limits.customerCost:
		return &AICustomerLimitRefusal{Kind: "cost", Limit: *limits.customerCost, Observed: state.customerCost,
			FromPlan: limits.customerCostFromPlan}
	}
	return nil
}

// writeAICustomerLimitRefusal answers a customer-limit refusal with the
// limit, the customer's observed use and the docs link.
func writeAICustomerLimitRefusal(w http.ResponseWriter, refusal *AICustomerLimitRefusal, retry, upgradeURL string) {
	w.Header().Del(AIOutputCappedHeader)
	limit, observed := refusal.Limit, refusal.Observed
	detail := "The customer's daily AI " + refusal.Kind + " limit is " + strconv.FormatInt(limit, 10) +
		" and it has used " + strconv.FormatInt(observed, 10) + " today (UTC)"
	if refusal.Kind == "cost" {
		detail += "; cost is in millicents"
	}
	p := api.NewProblem(http.StatusTooManyRequests, CodeAICustomerLimit, titleAICustomerLimit, detail)
	p.Type = "https://gregale.dev/docs/errors/" + CodeAICustomerLimit
	p.Limit, p.Observed, p.LimitKind, p.DocsURL = &limit, &observed, "ai_customer_daily_"+refusal.Kind, aiCustomerLimitDocs
	p.UpgradeURL = upgradeURL
	setRetryAfter(w, retry)
	noteRunProblem(w, p.Status, CodeAICustomerLimit, titleAICustomerLimit)
	api.WriteProblem(w, p)
}

// aiCustomerPlanLimitsJoin joins the AI limits of the customer's tenant
// plan in effect (ADR-20261218203421 §3): the plan of its latest assignment
// in the integration's account whose effective_from has passed, as flag
// targeting by plan reads it. Callers name the integration row
// "integration" and pass the customer as the given parameter.
func aiCustomerPlanLimitsJoin(customerParam string) string {
	return `
		  LEFT JOIN LATERAL (
		      SELECT plan.ai_customer_daily_token_limit AS tokens, plan.ai_customer_daily_cost_limit_millicents AS cost
		        FROM platform_tenant_plan_assignments assignment
		        JOIN platform_tenant_plans plan ON plan.id = assignment.plan_id AND plan.account_id = assignment.account_id
		       WHERE assignment.tenant_id = ` + customerParam + ` AND assignment.account_id = integration.account_id
		         AND assignment.effective_from <= now()
		       ORDER BY assignment.effective_from DESC, assignment.created_at DESC
		       LIMIT 1) tenant_plan ON true`
}

// queueAICustomerState reads the customer's effective limits (its own,
// else its tenant plan's, else the integration's: ADR-20261218203421 §4),
// its settled UTC day and what its live leases and unsettled AI batches
// reserve. It joins the admission batch, so it adds no round trip.
func queueAICustomerState(batch *pgx.Batch, integrationID uuid.UUID, today, now time.Time, customer uuid.UUID) {
	batch.Queue(`
		SELECT COALESCE(own.daily_token_limit, tenant_plan.tokens, integration.ai_customer_daily_token_limit, 0)::bigint,
		       COALESCE(own.daily_cost_limit_millicents, tenant_plan.cost, integration.ai_customer_daily_cost_limit_millicents, 0)::bigint,
		       (own.daily_token_limit IS NULL AND tenant_plan.tokens IS NOT NULL),
		       (own.daily_cost_limit_millicents IS NULL AND tenant_plan.cost IS NOT NULL),
		       COALESCE((SELECT usage.input_tokens + usage.output_tokens FROM outbound_ai_customer_usage_daily usage
		                  WHERE usage.integration_id = $1 AND usage.usage_date = $2::date AND usage.platform_tenant_id = $3), 0)::bigint,
		       COALESCE((SELECT usage.cost_millicents FROM outbound_ai_customer_usage_daily usage
		                  WHERE usage.integration_id = $1 AND usage.usage_date = $2::date AND usage.platform_tenant_id = $3), 0)::bigint,
		       (COALESCE((SELECT sum(lease.ai_reserved_tokens) FROM outbound_admission_leases lease
		                  WHERE lease.integration_id = $1 AND (lease.expires_at > $4 OR lease.ai_call IS NOT NULL) AND lease.ai_platform_tenant_id = $3), 0) +
		        COALESCE((SELECT sum(ai_batch.reserved_tokens) FROM outbound_ai_batches ai_batch
		                  WHERE ai_batch.integration_id = $1 AND ai_batch.state <> 'settled' AND ai_batch.platform_tenant_id = $3), 0))::bigint,
		       (COALESCE((SELECT sum(lease.ai_reserved_cost_millicents) FROM outbound_admission_leases lease
		                  WHERE lease.integration_id = $1 AND (lease.expires_at > $4 OR lease.ai_call IS NOT NULL) AND lease.ai_platform_tenant_id = $3), 0) +
		        COALESCE((SELECT sum(ai_batch.reserved_cost_millicents) FROM outbound_ai_batches ai_batch
		                  WHERE ai_batch.integration_id = $1 AND ai_batch.state <> 'settled' AND ai_batch.platform_tenant_id = $3), 0))::bigint
		  FROM outbound_integrations integration
		  LEFT JOIN outbound_ai_customer_limits own ON own.integration_id = integration.id AND own.platform_tenant_id = $3`+
		aiCustomerPlanLimitsJoin("$3")+`
		 WHERE integration.id = $1`, integrationID, today, customer, now)
}

func scanAICustomerState(results pgx.BatchResults) (aiCustomerState, error) {
	var state aiCustomerState
	err := results.QueryRow().Scan(&state.tokenLimit, &state.costLimit, &state.tokenFromPlan, &state.costFromPlan,
		&state.tokens, &state.cost, &state.heldTokens, &state.heldCost)
	return state, err
}

// applyCustomer adds the customer's day and limits to admission's AI
// budgets.
func (c aiCustomerState) applyCustomer(state *aiBudgetState, limits *aiBudgetLimits) {
	state.customerTokens, state.customerCost = c.tokens, c.cost
	state.inflightCustomerTokens, state.inflightCustomerCost = c.heldTokens, c.heldCost
	limits.customerTokens, limits.customerCost = positiveLimit(c.tokenLimit), positiveLimit(c.costLimit)
	limits.customerTokensFromPlan, limits.customerCostFromPlan = c.tokenFromPlan, c.costFromPlan
}

// memoryCustomerLimit is one customer's own limits in the memory backend.
type memoryCustomerLimit struct {
	tokens, cost *int64
}

// SetAICustomerPlanLimit gives a customer (tenant ID) the AI limits of its
// tenant plan in effect, in every integration (ADR-20261218203421); nil for
// both removes them. For tests and local development.
func (b *MemoryBackend) SetAICustomerPlanLimit(tenantID string, tokens, cost *int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if tokens == nil && cost == nil {
		delete(b.aiCustomerPlanLimits, tenantID)
		return
	}
	if b.aiCustomerPlanLimits == nil {
		b.aiCustomerPlanLimits = make(map[string]memoryCustomerLimit)
	}
	b.aiCustomerPlanLimits[tenantID] = memoryCustomerLimit{tokens: copyInt64Pointer(tokens), cost: copyInt64Pointer(cost)}
}

// effectiveCustomerLimits applies ADR-20261218203421 §4 per kind: the
// customer's own limit on the integration, else its plan's, else the
// integration default. Callers hold b.mu.
func (b *MemoryBackend) effectiveCustomerLimits(integrationID, tenantID string, defaults memoryCustomerLimit) memoryCustomerLimit {
	own := b.aiCustomerLimits[integrationID+"/"+tenantID]
	plan := b.aiCustomerPlanLimits[tenantID]
	pick := func(layers ...*int64) *int64 {
		for _, v := range layers {
			if v != nil {
				return v
			}
		}
		return nil
	}
	return memoryCustomerLimit{tokens: pick(own.tokens, plan.tokens, defaults.tokens), cost: pick(own.cost, plan.cost, defaults.cost)}
}

// SetAICustomerLimit gives a customer (tenant ID) its own limits on an
// integration, as outbound_ai_customer_limits does; nil for both removes
// them. For tests and local development.
func (b *MemoryBackend) SetAICustomerLimit(integrationID, tenantID string, tokens, cost *int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if tokens == nil && cost == nil {
		delete(b.aiCustomerLimits, integrationID+"/"+tenantID)
		return
	}
	if b.aiCustomerLimits == nil {
		b.aiCustomerLimits = make(map[string]memoryCustomerLimit)
	}
	b.aiCustomerLimits[integrationID+"/"+tenantID] = memoryCustomerLimit{tokens: copyInt64Pointer(tokens), cost: copyInt64Pointer(cost)}
}

// customerState reads the call's customer like the Postgres backend: its
// own limits over the spec's integration defaults, its day and its leases.
func (b *MemoryBackend) customerState(state *memoryState, spec AdmissionSpec, inflight memoryInflight) aiCustomerState {
	limits := b.effectiveCustomerLimits(spec.IntegrationID, spec.AICustomer,
		memoryCustomerLimit{tokens: spec.CustomerDailyAITokenLimit, cost: spec.CustomerDailyAICostLimit})
	tokens, cost := limits.tokens, limits.cost
	day := state.customerUsage[spec.AICustomer]
	own := b.aiCustomerLimits[spec.IntegrationID+"/"+spec.AICustomer]
	plan := b.aiCustomerPlanLimits[spec.AICustomer]
	out := aiCustomerState{tokens: day.InputTokens + day.OutputTokens, cost: day.CostMillicents,
		heldTokens: inflight.customerTokens, heldCost: inflight.customerCost,
		tokenFromPlan: own.tokens == nil && plan.tokens != nil, costFromPlan: own.cost == nil && plan.cost != nil}
	if tokens != nil {
		out.tokenLimit = *tokens
	}
	if cost != nil {
		out.costLimit = *cost
	}
	return out
}

// AICustomerLimitEvent is one gregale.ai customer limit event the memory
// backend published; Percent is set on a threshold event only.
type AICustomerLimitEvent struct {
	IntegrationID, TenantID, UsageDate string
	Type, Limit                        string
	Percent                            int64
}

// AICustomerLimitEvents lists the published customer limit events, for
// tests.
func (b *MemoryBackend) AICustomerLimitEvents() []AICustomerLimitEvent {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]AICustomerLimitEvent(nil), b.aiCustomerEvents...)
}

// publishCustomerLimitEvent keeps the first event of its integration,
// customer, day, limit kind and type, like the Postgres markers' key.
// Callers hold b.mu.
func (b *MemoryBackend) publishCustomerLimitEvent(event AICustomerLimitEvent) {
	for _, seen := range b.aiCustomerEvents {
		if seen.IntegrationID == event.IntegrationID && seen.TenantID == event.TenantID && seen.UsageDate == event.UsageDate &&
			seen.Limit == event.Limit && seen.Type == event.Type {
			return
		}
	}
	b.aiCustomerEvents = append(b.aiCustomerEvents, event)
}

// publishCustomerThresholdEvents marks the customer's day once its use
// reaches OutboundAICustomerThresholdPercent of an effective limit.
// Callers hold b.mu.
func (b *MemoryBackend) publishCustomerThresholdEvents(state *memoryState, integrationID, tenantID string, utcNow time.Time) {
	effective := b.effectiveCustomerLimits(integrationID, tenantID, state.customerDefaults)
	day := state.customerUsage[tenantID]
	for _, check := range []struct {
		kind  string
		limit *int64
		used  int64
	}{
		{"tokens", effective.tokens, day.InputTokens + day.OutputTokens},
		{"cost", effective.cost, day.CostMillicents},
	} {
		limit := check.limit
		if limit == nil || check.used*100 < *limit*api.OutboundAICustomerThresholdPercent {
			continue
		}
		b.publishCustomerLimitEvent(AICustomerLimitEvent{IntegrationID: integrationID, TenantID: tenantID,
			UsageDate: utcNow.Format("2006-01-02"), Type: api.AIEventCustomerLimitThreshold, Limit: check.kind,
			Percent: min(check.used*100 / *limit, 1_000_000)})
	}
}
