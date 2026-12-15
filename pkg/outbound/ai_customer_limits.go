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
}

// aiCustomerState is one customer's effective limits, settled UTC day and
// live reservations as admission reads them.
type aiCustomerState struct {
	tokenLimit, costLimit int64
	tokens, cost          int64
	heldTokens, heldCost  int64
}

// aiCustomerRefusal describes a refusal by one of the customer's limits
// once its settled use reached it; nil for any other reason, including a
// reservation that does not fit and a limit held by calls in flight, which
// is not reached and publishes no event (code review of #8792).
func aiCustomerRefusal(reason string, state aiBudgetState, limits aiBudgetLimits) *AICustomerLimitRefusal {
	switch {
	case reason == ReasonCustomerDailyTokenLimit && limits.customerTokens != nil && state.customerTokens >= *limits.customerTokens:
		return &AICustomerLimitRefusal{Kind: "tokens", Limit: *limits.customerTokens, Observed: state.customerTokens}
	case reason == ReasonCustomerDailyCostLimit && limits.customerCost != nil && state.customerCost >= *limits.customerCost:
		return &AICustomerLimitRefusal{Kind: "cost", Limit: *limits.customerCost, Observed: state.customerCost}
	}
	return nil
}

// writeAICustomerLimitRefusal answers a customer-limit refusal with the
// limit, the customer's observed use and the docs link.
func writeAICustomerLimitRefusal(w http.ResponseWriter, refusal *AICustomerLimitRefusal, retry string) {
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
	if retry != "" {
		p = p.WithHeader("Retry-After", retry)
	}
	api.WriteProblem(w, p)
}

// queueAICustomerState reads the customer's effective limits (its own, or
// the integration's), its settled UTC day and what its live leases and
// unsettled AI batches reserve. It joins the admission batch, so it adds
// no round trip.
func queueAICustomerState(batch *pgx.Batch, integrationID uuid.UUID, today, now time.Time, customer uuid.UUID) {
	batch.Queue(`
		SELECT COALESCE(own.daily_token_limit, integration.ai_customer_daily_token_limit, 0)::bigint,
		       COALESCE(own.daily_cost_limit_millicents, integration.ai_customer_daily_cost_limit_millicents, 0)::bigint,
		       COALESCE((SELECT usage.input_tokens + usage.output_tokens FROM outbound_ai_customer_usage_daily usage
		                  WHERE usage.integration_id = $1 AND usage.usage_date = $2::date AND usage.platform_tenant_id = $3), 0)::bigint,
		       COALESCE((SELECT usage.cost_millicents FROM outbound_ai_customer_usage_daily usage
		                  WHERE usage.integration_id = $1 AND usage.usage_date = $2::date AND usage.platform_tenant_id = $3), 0)::bigint,
		       (COALESCE((SELECT sum(lease.ai_reserved_tokens) FROM outbound_admission_leases lease
		                  WHERE lease.integration_id = $1 AND lease.expires_at > $4 AND lease.ai_platform_tenant_id = $3), 0) +
		        COALESCE((SELECT sum(ai_batch.reserved_tokens) FROM outbound_ai_batches ai_batch
		                  WHERE ai_batch.integration_id = $1 AND ai_batch.state <> 'settled' AND ai_batch.platform_tenant_id = $3), 0))::bigint,
		       (COALESCE((SELECT sum(lease.ai_reserved_cost_millicents) FROM outbound_admission_leases lease
		                  WHERE lease.integration_id = $1 AND lease.expires_at > $4 AND lease.ai_platform_tenant_id = $3), 0) +
		        COALESCE((SELECT sum(ai_batch.reserved_cost_millicents) FROM outbound_ai_batches ai_batch
		                  WHERE ai_batch.integration_id = $1 AND ai_batch.state <> 'settled' AND ai_batch.platform_tenant_id = $3), 0))::bigint
		  FROM outbound_integrations integration
		  LEFT JOIN outbound_ai_customer_limits own ON own.integration_id = integration.id AND own.platform_tenant_id = $3
		 WHERE integration.id = $1`, integrationID, today, customer, now)
}

func scanAICustomerState(results pgx.BatchResults) (aiCustomerState, error) {
	var state aiCustomerState
	err := results.QueryRow().Scan(&state.tokenLimit, &state.costLimit, &state.tokens, &state.cost, &state.heldTokens, &state.heldCost)
	return state, err
}

// applyCustomer adds the customer's day and limits to admission's AI
// budgets.
func (c aiCustomerState) applyCustomer(state *aiBudgetState, limits *aiBudgetLimits) {
	state.customerTokens, state.customerCost = c.tokens, c.cost
	state.inflightCustomerTokens, state.inflightCustomerCost = c.heldTokens, c.heldCost
	limits.customerTokens, limits.customerCost = positiveLimit(c.tokenLimit), positiveLimit(c.costLimit)
}

// memoryCustomerLimit is one customer's own limits in the memory backend.
type memoryCustomerLimit struct {
	tokens, cost *int64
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
	own := b.aiCustomerLimits[spec.IntegrationID+"/"+spec.AICustomer]
	tokens, cost := own.tokens, own.cost
	if tokens == nil {
		tokens = spec.CustomerDailyAITokenLimit
	}
	if cost == nil {
		cost = spec.CustomerDailyAICostLimit
	}
	day := state.customerUsage[spec.AICustomer]
	out := aiCustomerState{tokens: day.InputTokens + day.OutputTokens, cost: day.CostMillicents,
		heldTokens: inflight.customerTokens, heldCost: inflight.customerCost}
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
	own := b.aiCustomerLimits[integrationID+"/"+tenantID]
	day := state.customerUsage[tenantID]
	for _, check := range []struct {
		kind       string
		limit, own *int64
		used       int64
	}{
		{"tokens", state.customerDefaults.tokens, own.tokens, day.InputTokens + day.OutputTokens},
		{"cost", state.customerDefaults.cost, own.cost, day.CostMillicents},
	} {
		limit := check.limit
		if check.own != nil {
			limit = check.own
		}
		if limit == nil || check.used*100 < *limit*api.OutboundAICustomerThresholdPercent {
			continue
		}
		b.publishCustomerLimitEvent(AICustomerLimitEvent{IntegrationID: integrationID, TenantID: tenantID,
			UsageDate: utcNow.Format("2006-01-02"), Type: api.AIEventCustomerLimitThreshold, Limit: check.kind,
			Percent: min(check.used*100 / *limit, 1_000_000)})
	}
}
