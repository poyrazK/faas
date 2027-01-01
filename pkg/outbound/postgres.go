package outbound

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/onebox-faas/faas/pkg/api"
)

// PostgresBackend provides the cross-process admission boundary. The
// integration row is locked for the short transaction, so twenty gateway
// processes still consume one token bucket and one lease set.
type PostgresBackend struct {
	// ComparisonEnabled reads the live operator release gate for an
	// account and its plan. It must not touch the database: settlement calls
	// it while holding the integration row lock. Nil keeps all extensions dark.
	ComparisonEnabled func(accountID string, plan api.Plan) bool
	pool              *pgxpool.Pool
	plans             *AccountPlans
}

// comparisonEnabled decides the comparison extensions for a plan the
// caller already read.
func (b *PostgresBackend) comparisonEnabled(accountID string, plan api.Plan) bool {
	return b.ComparisonEnabled != nil && b.ComparisonEnabled(accountID, plan)
}

// comparisonEnabledFor looks the account's plan up first. Only callers that
// hold no row lock or transaction use it.
func (b *PostgresBackend) comparisonEnabledFor(ctx context.Context, accountID string) bool {
	return b.ComparisonEnabled != nil && b.comparisonEnabled(accountID, b.plans.Plan(ctx, accountID))
}

func NewPostgresBackend(pool *pgxpool.Pool) (*PostgresBackend, error) {
	if pool == nil {
		return nil, fmt.Errorf("outbound postgres pool is required")
	}
	return &PostgresBackend{pool: pool, plans: NewAccountPlans(pool)}, nil
}

// Admit decides one call in three pipelined round trips inside one
// transaction (ADR-1120): the policy reads, then the locked state reads, then
// the writes. The integration's admission-state row is locked from the second
// round trip to the commit, so every gateway process still consumes one token
// bucket and one lease set.
func (b *PostgresBackend) Admit(ctx context.Context, spec AdmissionSpec) (Decision, error) {
	if err := ctx.Err(); err != nil {
		return Decision{}, err
	}
	if spec.IntegrationID == "" || math.IsNaN(spec.RatePerSecond) || math.IsInf(spec.RatePerSecond, 0) || spec.RatePerSecond <= 0 || spec.Burst < 1 || spec.MaxInFlight < 1 {
		return Decision{}, fmt.Errorf("%w: invalid admission spec", ErrInvalidIntegration)
	}
	if spec.DailyRequestLimit != nil && (*spec.DailyRequestLimit < 1 || *spec.DailyRequestLimit > api.MaxOutboundRequestsPerDay) {
		return Decision{}, fmt.Errorf("%w: daily request limit is outside the supported range", ErrInvalidIntegration)
	}
	if spec.BindingDailyRequestLimit != nil && (*spec.BindingDailyRequestLimit < 1 || *spec.BindingDailyRequestLimit > api.MaxOutboundRequestsPerDay) {
		return Decision{}, fmt.Errorf("%w: binding daily request limit is outside the supported range", ErrInvalidIntegration)
	}
	if spec.BindingDailyRequestLimit != nil && spec.BindingAppID == "" {
		return Decision{}, fmt.Errorf("%w: binding daily request limit requires an app ID", ErrInvalidIntegration)
	}
	if spec.DailyAITokenLimit != nil && (*spec.DailyAITokenLimit < 1 || *spec.DailyAITokenLimit > api.MaxOutboundAITokensPerDay) {
		return Decision{}, fmt.Errorf("%w: daily token limit is outside the supported range", ErrInvalidIntegration)
	}
	if err := validateAIAdmissionSpec(spec); err != nil {
		return Decision{}, err
	}
	if !api.ValidOutboundCircuitBreakerPolicy(spec.CircuitBreakerFailureThreshold, spec.CircuitBreakerOpenSeconds) {
		return Decision{}, fmt.Errorf("%w: circuit-breaker policy is invalid", ErrInvalidIntegration)
	}
	if spec.RetryBudgetPerMinute < 0 || spec.RetryBudgetPerMinute > api.MaxOutboundRetryBudgetPerMinute {
		return Decision{}, fmt.Errorf("%w: retry-budget policy is invalid", ErrInvalidIntegration)
	}
	integrationID, err := uuid.Parse(spec.IntegrationID)
	if err != nil {
		return Decision{}, fmt.Errorf("%w: integration id must be a UUID", ErrInvalidIntegration)
	}
	var bindingAppID uuid.UUID
	if spec.BindingAppID != "" {
		if bindingAppID, err = uuid.Parse(spec.BindingAppID); err != nil {
			return Decision{}, fmt.Errorf("%w: binding app id must be a UUID", ErrInvalidIntegration)
		}
	}
	ttl := spec.LeaseTTL
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	// The lease runs from the transaction's start on the database's clock; a
	// deadline from here, on this host's, ends no later.
	started := time.Now()
	tx, err := b.pool.Begin(ctx)
	if err != nil {
		return Decision{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	policy, err := readAdmissionPolicy(ctx, tx, integrationID, bindingAppID, spec.AgentRun || spec.GatewayOwn, paidAICall(spec))
	if err != nil {
		return Decision{}, err
	}
	if spec.CustomerKey {
		policy.traceLimits.cost = 0
	}
	if policy.notAttached {
		return Decision{Reason: ReasonAppNotAttached}, nil
	}
	if policy.budgetHeld {
		return Decision{Reason: ReasonBudgetHeld}, nil
	}
	var bindingDailyRequestLimit *int64
	if policy.bindingDailyRequestLimit > 0 {
		maximum, ok := api.OutboundRequestsPerDayMaxForPlan(api.Plan(policy.plan))
		if !ok {
			return Decision{}, fmt.Errorf("%w: account plan has no outbound request budget ceiling", ErrInvalidIntegration)
		}
		limit := min(policy.bindingDailyRequestLimit, maximum)
		bindingDailyRequestLimit = &limit
	}
	// readAdmissionPolicy holds FOR SHARE until commit. A removed limit
	// cannot turn a previously bounded search into an unlimited request.
	if spec.RequireDailyLimit && policy.dailyRequestLimit <= 0 {
		return Decision{Reason: ReasonMissingDailyLimit}, nil
	}
	var dailyRequestLimit *int64
	if policy.dailyRequestLimit > 0 {
		maximum, ok := api.OutboundRequestsPerDayMaxForPlan(api.Plan(policy.plan))
		if !ok {
			return Decision{}, fmt.Errorf("%w: account plan has no outbound request budget ceiling", ErrInvalidIntegration)
		}
		limit := min(policy.dailyRequestLimit, maximum)
		dailyRequestLimit = &limit
	}
	if policy.ownerKind == "customer" {
		requestPolicy, ok := api.EffectiveOutboundRequestPolicyForPlan(api.Plan(policy.plan), policy.requestPolicy)
		if !ok {
			return Decision{}, fmt.Errorf("%w: customer outbound request policy is invalid", ErrInvalidIntegration)
		}
		spec.RatePerSecond = requestPolicy.RatePerSecond
		spec.Burst = requestPolicy.Burst
		spec.MaxInFlight = requestPolicy.MaxInFlight
		spec.CircuitBreakerFailureThreshold = requestPolicy.CircuitBreakerFailureThreshold
		spec.CircuitBreakerOpenSeconds = requestPolicy.CircuitBreakerOpenSeconds
		spec.RetryBudgetPerMinute = requestPolicy.RetryBudgetPerMinute
		ttl = time.Duration(requestPolicy.RequestTimeoutMS) * time.Millisecond
	}
	// The stored policy replaced the resolver's caps above, so the agent
	// allowance is applied again here, from the locked account and policy.
	allowance, onAllowance := policy.aiAgentAllowance()
	if onAllowance {
		spec.MaxInFlight = min(spec.MaxInFlight, allowance.OutboundAIAgentMaxInFlightMax)
	}
	now := policy.now
	utcNow := now.UTC()
	today := time.Date(utcNow.Year(), utcNow.Month(), utcNow.Day(), 0, 0, 0, 0, time.UTC)
	thisMonth := time.Date(utcNow.Year(), utcNow.Month(), 1, 0, 0, 0, 0, time.UTC)
	userLimited := spec.AIEndUser != "" && (policy.userTokenLimit > 0 || policy.userCostLimit > 0)
	var customer uuid.UUID
	if spec.AICustomer != "" {
		if customer, err = uuid.Parse(spec.AICustomer); err != nil {
			return Decision{}, fmt.Errorf("%w: AI customer must be a UUID", ErrInvalidIntegration)
		}
	}
	var supplierID uuid.UUID
	if spec.SupplierID != "" {
		if supplierID, err = uuid.Parse(spec.SupplierID); err != nil {
			return Decision{}, fmt.Errorf("%w: supplier must be a UUID", ErrInvalidIntegration)
		}
	}
	state, err := lockAdmissionState(ctx, tx, admissionLock{
		integrationID: integrationID, now: now, burst: spec.Burst, bindingAppID: bindingAppID, search: spec.RequireDailyLimit,
		today: today, minuteWindow: utcNow.Truncate(time.Minute), endUser: spec.AIEndUser, userLimited: userLimited, customer: customer,
		supplierID: supplierID, accountID: policy.accountID, plan: policy.plan, tags: spec.AITags, traceID: tracedForLimits(spec.AITraceID, policy.traceLimits),
		aiAgentAllowance: onAllowance,
	})
	if err != nil {
		return Decision{}, err
	}
	// Search has no app or AI sub-budgets. Use the same post-lock instant
	// for lease counts, retry hints, day boundaries and the cooldown gate.
	if spec.RequireDailyLimit {
		now = state.checkedAt
		utcNow = now.UTC()
		today = utcNow.Truncate(24 * time.Hour)
		thisMonth = time.Date(utcNow.Year(), utcNow.Month(), 1, 0, 0, 0, 0, time.UTC)
	}
	if state.circuitPolicyThreshold != spec.CircuitBreakerFailureThreshold || state.circuitPolicyOpenSeconds != spec.CircuitBreakerOpenSeconds {
		state.circuitFailureCount = 0
		state.circuitOpenUntil = pgtype.Timestamptz{}
		state.circuitProbeLeaseID = pgtype.UUID{}
		state.circuitPolicyThreshold = spec.CircuitBreakerFailureThreshold
		state.circuitPolicyOpenSeconds = spec.CircuitBreakerOpenSeconds
	}
	if state.circuitProbeLeaseID.Valid && !state.probeLeaseLive {
		// Expired admission-lease deletion clears the foreign key in SQL, but
		// the state row was read before that deletion.
		state.circuitProbeLeaseID = pgtype.UUID{}
	}
	if state.retryBudgetPolicyPerMinute != spec.RetryBudgetPerMinute {
		state.retryBudgetTokens = float64(spec.RetryBudgetPerMinute)
		state.retryBudgetRefilledAt = now
		state.retryBudgetPolicyPerMinute = spec.RetryBudgetPerMinute
	} else if elapsed := now.Sub(state.retryBudgetRefilledAt).Seconds(); elapsed > 0 {
		state.retryBudgetTokens += elapsed * float64(spec.RetryBudgetPerMinute) / 60
		state.retryBudgetRefilledAt = now
	}
	if state.retryBudgetTokens > float64(spec.RetryBudgetPerMinute) {
		state.retryBudgetTokens = float64(spec.RetryBudgetPerMinute)
	}
	// Admissions read the clock at different moments (a transaction's now()
	// before a lock wait, search's clock_timestamp() after it). Around UTC
	// midnight a writer with an earlier clock must not roll the shared day or
	// month back, which would reset the counters a second time.
	if stored := state.usageDate.UTC().Truncate(24 * time.Hour); stored.After(today) {
		// Treat this admission as at the start of the stored day, so
		// retry hints measure to the end of that day, not a day later.
		today = stored
		if utcNow.Before(today) {
			utcNow = today
		}
	}
	if stored := state.usageMonth.UTC(); stored.After(thisMonth) {
		thisMonth = stored
	}
	if !state.usageDate.UTC().Truncate(24 * time.Hour).Equal(today) {
		state.dailyRequestCount = 0
		state.dailyAITokenCount = 0
		state.dailyAICost = 0
	}
	if !state.usageMonth.UTC().Equal(thisMonth) {
		state.monthlyAICost = 0
	}
	if elapsed := now.Sub(state.lastRefill).Seconds(); elapsed > 0 {
		state.tokens += elapsed * spec.RatePerSecond
		state.lastRefill = now
	}
	if state.tokens > float64(spec.Burst) {
		state.tokens = float64(spec.Burst)
	}
	reserve := aiReservationFromSpec(spec)
	reason, retry, left, customerRefusal := admissionRejection(utcNow, today, ttl, spec, state, admissionLimits{
		daily: dailyRequestLimit, bindingDaily: bindingDailyRequestLimit, ai: aiBudgetLimits{
			dailyTokens: positiveLimit(policy.dailyAITokenLimit), bindingTokens: positiveLimit(policy.bindingAITokenLimit),
			dailyCost: positiveLimit(policy.dailyAICostLimit), monthlyCost: positiveLimit(policy.monthlyAICostLimit),
		},
		bindingRequestsPerMinute: positiveLimit(policy.bindingRequestsPerMinute),
		bindingTokensPerMinute:   positiveLimit(policy.bindingTokensPerMinute),
		aiAgentAllowance:         positiveLimit(allowance.OutboundAIAgentRequestsPerDayMax),
	}, userLimited, policy, reserve, bindingAppID != uuid.Nil)
	if reason == "" && spec.AITraceID != "" {
		// ADR 20261020202035: the trace's limits; a trace never resets.
		state.trace.named = spec.AITraceNamed
		reason = aiTraceRejection(state.trace, policy.traceLimits, reserve)
	}
	write := admissionWrite{integrationID: integrationID, today: today, thisMonth: thisMonth, state: state}
	if customerRefusal != nil {
		// ADR-20261212122309: the customer's first refused call of the day
		// publishes ai.customer_limit_reached, through the marker's trigger.
		// Later ones only move last_refused_at, once a minute: plans start on
		// the minute, so upgrade signals see which plan and limit refused it
		// (ADR-20261223121500 §2).
		if _, err := tx.Exec(ctx, `
			INSERT INTO outbound_ai_customer_limit_events AS marker
			    (integration_id, platform_tenant_id, usage_date, limit_kind, event, last_refused_at, limit_value)
			VALUES ($1, $2, $3::date, $4, 'reached', $5, $6)
			ON CONFLICT (integration_id, platform_tenant_id, usage_date, limit_kind, event) DO UPDATE
			    SET last_refused_at = EXCLUDED.last_refused_at, limit_value = EXCLUDED.limit_value
			  WHERE marker.last_refused_at IS NULL
			     OR date_trunc('minute', marker.last_refused_at) < date_trunc('minute', EXCLUDED.last_refused_at)
			     OR marker.limit_value IS DISTINCT FROM EXCLUDED.limit_value`,
			integrationID, customer, today, customerRefusal.Kind, now, customerRefusal.Limit); err != nil {
			return Decision{}, err
		}
	}
	if reason != "" {
		// Persist refill progress even when the request is rejected. This
		// prevents repeated callers from repeatedly receiving a stale
		// Retry-After value.
		if err := writeAdmission(ctx, tx, write); err != nil {
			return Decision{}, err
		}
		if err := tx.Commit(ctx); err != nil {
			return Decision{}, err
		}
		return Decision{RetryAfter: retry, Reason: reason, RequestTimeout: ttl, AIBudgetLeft: left, AICustomerLimit: customerRefusal}, nil
	}
	write.state.tokens--
	write.state.dailyRequestCount++
	write.lease = &admissionLease{id: uuid.New(), expiresAt: now.Add(ttl), bindingAppID: bindingAppID,
		reserve: reserve, endUser: spec.AIEndUser, customer: customer, tags: spec.AITags, traceID: spec.AITraceID, lost: spec.lost}
	if onAllowance {
		write.lease.allowanceAccount = policy.accountID
	}
	deadline := started.Add(ttl)
	if spec.RequireDailyLimit {
		// Start the search lease after lock waits. Starting the local timer
		// before the INSERT keeps it conservative even with DB clock skew.
		write.lease.searchTTL = ttl
		deadline = time.Now().Add(ttl)
	}
	if err := writeAdmission(ctx, tx, write); err != nil {
		return Decision{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return Decision{}, err
	}
	decision := Decision{
		LeaseDeadline: deadline,
		Granted:       true, LeaseID: write.lease.id.String(), RequestTimeout: ttl,
		CircuitBreakerFailureThreshold: spec.CircuitBreakerFailureThreshold,
		CircuitBreakerOpenSeconds:      spec.CircuitBreakerOpenSeconds,
		RetryBudgetPerMinute:           spec.RetryBudgetPerMinute,
		CircuitClosed:                  spec.CircuitBreakerFailureThreshold > 0 && !state.circuitOpenUntil.Valid,
	}
	if state.providerCooldownRevision == spec.PolicyRevision {
		gate := ProviderCooldownDecision{Allowed: true}
		if state.providerCooldownUntil.Valid && state.providerCooldownUntil.Time.After(now) {
			gate = ProviderCooldownDecision{RetryAfter: state.providerCooldownUntil.Time.Sub(now)}
		}
		decision.ProviderGate = &gate
	}
	return decision, nil
}

// admissionPolicy is what admission reads before it locks the integration's
// state row: the database clock, the account plan, and the stored limits of
// the integration and of the app's binding.
type admissionPolicy struct {
	now             time.Time
	aiProvider      string
	plan, ownerKind string
	accountID       uuid.UUID
	notAttached     bool
	// budgetHeld marks a paid AI call a pause_and_ask budget refuses.
	budgetHeld                                              bool
	bindingDailyRequestLimit, bindingAITokenLimit           int64
	bindingRequestsPerMinute, bindingTokensPerMinute        int64
	dailyRequestLimit                                       int64
	dailyAITokenLimit, dailyAICostLimit, monthlyAICostLimit int64
	userTokenLimit, userCostLimit                           int64
	requestPolicy                                           api.OutboundRequestPolicy
	// traceLimits are the integration's stored per-trace limits
	// (ADR 20261020202035).
	traceLimits aiTraceLimits
}

// readAdmissionPolicy reads the policy in one round trip. It locks the
// account first, then an explicit binding, then the integration, matching
// binding-policy writes and preventing a stale resolver snapshot from
// bypassing a completed update.
func readAdmissionPolicy(ctx context.Context, tx pgx.Tx, integrationID, bindingAppID uuid.UUID, unbound, paidAI bool) (admissionPolicy, error) {
	batch := &pgx.Batch{}
	batch.Queue(`
		SELECT now(), account.plan, integration.owner_kind, account.id
		  FROM accounts account
		  JOIN outbound_integrations integration ON integration.account_id = account.id
		 WHERE integration.id = $1
		 FOR SHARE OF account`, integrationID)
	if bindingAppID != uuid.Nil {
		batch.Queue(`
			SELECT COALESCE(daily_request_limit, 0), COALESCE(ai_daily_token_limit, 0),
			       COALESCE(ai_requests_per_minute, 0), COALESCE(ai_tokens_per_minute, 0)
			  FROM outbound_app_bindings
			 WHERE integration_id = $1 AND app_id = $2
			 FOR SHARE`, integrationID, bindingAppID)
	}
	batch.Queue(`
		SELECT COALESCE(daily_request_limit, 0), rate_per_second, burst,
		       max_in_flight, request_timeout_ms, max_retries, response_cache_ttl_seconds,
		       circuit_breaker_failure_threshold, circuit_breaker_open_seconds, retry_budget_per_minute, owner_kind,
		       COALESCE(ai_daily_token_limit, 0),
		       COALESCE(ai_daily_cost_limit_millicents, 0), COALESCE(ai_monthly_cost_limit_millicents, 0),
		       COALESCE(ai_user_daily_token_limit, 0), COALESCE(ai_user_daily_cost_limit_millicents, 0),
		       COALESCE(ai_trace_max_calls, 0), COALESCE(ai_trace_max_cost_millicents, 0),
		       COALESCE(ai_trace_max_repeated_tool_calls, 0), COALESCE(ai_provider, '')
		  FROM outbound_integrations
		 WHERE id = $1
		 FOR SHARE`, integrationID)
	if paidAI {
		queueBudgetHeld(batch, integrationID, bindingAppID)
	}
	results := tx.SendBatch(ctx, batch)
	policy, err := scanAdmissionPolicy(results, bindingAppID, unbound)
	if err == nil && paidAI && !policy.notAttached {
		if err = results.QueryRow().Scan(&policy.budgetHeld); err != nil {
			err = fmt.Errorf("read budget holds: %w", err)
		}
	}
	if closeErr := results.Close(); err == nil {
		err = closeErr
	}
	return policy, err
}

func scanAdmissionPolicy(results pgx.BatchResults, bindingAppID uuid.UUID, unbound bool) (admissionPolicy, error) {
	var policy admissionPolicy
	if err := results.QueryRow().Scan(&policy.now, &policy.plan, &policy.ownerKind, &policy.accountID); err != nil {
		return policy, err
	}
	// An app's call always names its binding, whose budget it must not
	// skip. An agent run's call has no binding: its run grant authorized it;
	// nor has the gateway's own call or a replay, which the handler checked
	// against the integration's account.
	if policy.ownerKind == "customer" && bindingAppID == uuid.Nil && !unbound {
		return policy, fmt.Errorf("%w: customer integration admission requires a binding app ID", ErrInvalidIntegration)
	}
	if bindingAppID != uuid.Nil {
		err := results.QueryRow().Scan(&policy.bindingDailyRequestLimit, &policy.bindingAITokenLimit,
			&policy.bindingRequestsPerMinute, &policy.bindingTokensPerMinute)
		if errors.Is(err, pgx.ErrNoRows) {
			policy.notAttached = true
			return policy, nil
		}
		if err != nil {
			return policy, err
		}
	}
	var ownerKind string
	request := &policy.requestPolicy
	if err := results.QueryRow().Scan(&policy.dailyRequestLimit, &request.RatePerSecond, &request.Burst,
		&request.MaxInFlight, &request.RequestTimeoutMS, &request.MaxRetries,
		&request.ResponseCacheTTLSeconds, &request.CircuitBreakerFailureThreshold,
		&request.CircuitBreakerOpenSeconds, &request.RetryBudgetPerMinute, &ownerKind,
		&policy.dailyAITokenLimit, &policy.dailyAICostLimit, &policy.monthlyAICostLimit,
		&policy.userTokenLimit, &policy.userCostLimit,
		&policy.traceLimits.calls, &policy.traceLimits.cost, &policy.traceLimits.repeats, &policy.aiProvider); err != nil {
		return policy, err
	}
	if ownerKind != policy.ownerKind {
		return policy, fmt.Errorf("%w: outbound integration owner changed during admission", ErrInvalidIntegration)
	}
	return policy, nil
}

// admissionLock names what the locked read needs.
type admissionLock struct {
	search        bool
	integrationID uuid.UUID
	now           time.Time
	burst         int
	bindingAppID  uuid.UUID
	today         time.Time
	minuteWindow  time.Time
	endUser       string
	userLimited   bool
	// customer is the call's platform tenant, whose limits and day
	// admission reads (ADR-20261212122309).
	customer uuid.UUID
	// supplierID is a Gregale-supplied model's supplier; plan decides the
	// account's monthly allowance.
	supplierID, accountID uuid.UUID
	plan                  string
	// tags are the call's usage tags, whose limits admission reads
	// (ADR-1436).
	tags []string
	// traceID is the call's trace when the integration limits traces
	// (ADR 20261020202035).
	traceID string
	// aiAgentAllowance reads the account's calls today against its plan's
	// agent allowance (ADR-20261223163000).
	aiAgentAllowance bool
}

// lockedAdmission is the integration's admission state as admission holds
// it locked, with the app's binding counters, the live leases and, for an
// end user with limits, that user's day.
type lockedAdmission struct {
	checkedAt                                           time.Time
	tokens                                              float64
	lastRefill, usageDate, usageMonth                   time.Time
	dailyRequestCount, dailyAITokenCount, dailyAICost   int64
	monthlyAICost                                       int64
	circuitFailureCount                                 int
	circuitOpenUntil                                    pgtype.Timestamptz
	circuitProbeLeaseID                                 pgtype.UUID
	circuitPolicyThreshold, circuitPolicyOpenSeconds    int
	retryBudgetTokens                                   float64
	retryBudgetRefilledAt                               time.Time
	retryBudgetPolicyPerMinute                          int
	providerCooldownUntil                               pgtype.Timestamptz
	providerCooldownRevision                            int64
	bindingDailyRequestCount, bindingAITokenCount       int64
	minute                                              aiMinuteState
	inFlight                                            int
	earliestExpiry                                      time.Time
	inflightTokens, inflightBindingTokens, inflightCost int64
	probeLeaseLive                                      bool
	user                                                aiBudgetState
	customer                                            aiCustomerState
	tags                                                []aiTagState
	trace                                               aiTraceState
	supplied                                            suppliedState
	allowance                                           aiAgentAllowanceState
}

// lockAdmissionState creates the state row on first use, locks it, and reads
// everything admission decides on in one round trip. Expired leases are
// deleted on the way and hold nothing (ADR-991), except an AI call's whose
// host died: it frees its slot, and its reservation counts until the call is
// settled (ADR-20261223121730 amendment 2).
func lockAdmissionState(ctx context.Context, tx pgx.Tx, lock admissionLock) (lockedAdmission, error) {
	batch := &pgx.Batch{}
	batch.Queue(`
		INSERT INTO outbound_admission_state (integration_id, tokens, last_refill)
		VALUES ($1, $2, $3) ON CONFLICT (integration_id) DO NOTHING`, lock.integrationID, float64(lock.burst), lock.now)
	batch.Queue(`
		SELECT tokens, last_refill, daily_usage_date, daily_request_count,
		       circuit_failure_count, circuit_open_until, circuit_probe_lease_id,
		       circuit_policy_failure_threshold, circuit_policy_open_seconds,
		       retry_budget_tokens, retry_budget_refilled_at, retry_budget_policy_per_minute,
		       daily_ai_token_count, daily_ai_cost_millicents, monthly_usage_month, monthly_ai_cost_millicents,
		       provider_cooldown_until, provider_cooldown_policy_revision
		  FROM outbound_admission_state
		 WHERE integration_id = $1
		 FOR UPDATE`, lock.integrationID)
	if lock.bindingAppID != uuid.Nil {
		batch.Queue(`
			INSERT INTO outbound_app_binding_usage (integration_id, app_id, daily_usage_date, daily_request_count, minute_window_start)
			VALUES ($1, $2, $3, 0, $4)
			ON CONFLICT (integration_id, app_id) DO UPDATE
			   SET daily_usage_date = EXCLUDED.daily_usage_date,
			       daily_request_count = CASE
			           WHEN outbound_app_binding_usage.daily_usage_date <> EXCLUDED.daily_usage_date THEN 0
			           ELSE outbound_app_binding_usage.daily_request_count
			       END,
			       daily_ai_token_count = CASE
			           WHEN outbound_app_binding_usage.daily_usage_date <> EXCLUDED.daily_usage_date THEN 0
			           ELSE outbound_app_binding_usage.daily_ai_token_count
			       END,
			       minute_request_count = CASE
			           WHEN outbound_app_binding_usage.minute_window_start IS DISTINCT FROM EXCLUDED.minute_window_start THEN 0
			           ELSE outbound_app_binding_usage.minute_request_count
			       END,
			       minute_ai_token_count = CASE
			           WHEN outbound_app_binding_usage.minute_window_start IS DISTINCT FROM EXCLUDED.minute_window_start THEN 0
			           ELSE outbound_app_binding_usage.minute_ai_token_count
			       END,
			       minute_window_start = EXCLUDED.minute_window_start
			RETURNING daily_request_count, daily_ai_token_count, minute_request_count, minute_ai_token_count`,
			lock.integrationID, lock.bindingAppID, lock.today, lock.minuteWindow)
	}
	// The DELETE runs whether or not the outer query reads it; the outer
	// query sees the leases as of the statement start, so it filters out the
	// expired ones itself.
	batch.Queue(`
		WITH cutoff AS MATERIALIZED (
		    SELECT CASE WHEN $4::boolean THEN clock_timestamp() ELSE $2::timestamptz END AS checked_at
		), expired AS (
		    DELETE FROM outbound_admission_leases
		     WHERE integration_id = $1 AND expires_at <= (SELECT checked_at FROM cutoff) AND ai_call IS NULL RETURNING lease_id)
		SELECT (SELECT checked_at FROM cutoff), (count(*) FILTER (WHERE live))::int,
		       COALESCE(min(expires_at) FILTER (WHERE live), (SELECT checked_at FROM cutoff)),
		       -- ADR-1431: a created batch's reservation counts until it settles.
		       (COALESCE(sum(ai_reserved_tokens), 0) +
		        (SELECT COALESCE(sum(reserved_tokens), 0) FROM outbound_ai_batches
		          WHERE integration_id = $1 AND state <> 'settled'))::bigint,
		       (COALESCE(sum(ai_reserved_tokens) FILTER (WHERE binding_app_id = $3), 0) +
		        (SELECT COALESCE(sum(reserved_tokens), 0) FROM outbound_ai_batches
		          WHERE integration_id = $1 AND state <> 'settled' AND binding_app_id = $3))::bigint,
		       (COALESCE(sum(ai_reserved_cost_millicents), 0) +
		        (SELECT COALESCE(sum(reserved_cost_millicents), 0) FROM outbound_ai_batches
		          WHERE integration_id = $1 AND state <> 'settled'))::bigint,
		       COALESCE(bool_or(lease_id = (SELECT circuit_probe_lease_id FROM outbound_admission_state
		                                     WHERE integration_id = $1)) FILTER (WHERE live), false)
		  FROM (SELECT *, expires_at > (SELECT checked_at FROM cutoff) AS live FROM outbound_admission_leases
		         WHERE integration_id = $1) lease
		 WHERE live OR ai_call IS NOT NULL`, lock.integrationID, lock.now, lock.bindingAppID, lock.search)
	if lock.userLimited {
		queueAIUserState(batch, lock.integrationID, lock.today, lock.endUser)
	}
	if lock.customer != uuid.Nil {
		queueAICustomerState(batch, lock.integrationID, lock.today, lock.now, lock.customer)
	}
	if len(lock.tags) > 0 {
		queueAITagState(batch, lock.integrationID, lock.today, lock.now, lock.tags)
	}
	if lock.traceID != "" {
		queueAITraceState(batch, lock.integrationID, lock.today, lock.now, lock.traceID)
	}
	if lock.supplierID != uuid.Nil {
		queueSuppliedState(batch, lock.integrationID, lock.supplierID, lock.accountID, lock.plan)
	}
	if lock.aiAgentAllowance {
		queueAIAgentAllowanceState(batch, lock.accountID, lock.today, lock.now)
	}
	results := tx.SendBatch(ctx, batch)
	state, err := scanLockedAdmission(results, lock)
	if closeErr := results.Close(); err == nil {
		err = closeErr
	}
	return state, err
}

func scanLockedAdmission(results pgx.BatchResults, lock admissionLock) (lockedAdmission, error) {
	var state lockedAdmission
	if _, err := results.Exec(); err != nil {
		return state, err
	}
	if err := results.QueryRow().Scan(&state.tokens, &state.lastRefill, &state.usageDate, &state.dailyRequestCount,
		&state.circuitFailureCount, &state.circuitOpenUntil, &state.circuitProbeLeaseID,
		&state.circuitPolicyThreshold, &state.circuitPolicyOpenSeconds,
		&state.retryBudgetTokens, &state.retryBudgetRefilledAt, &state.retryBudgetPolicyPerMinute,
		&state.dailyAITokenCount, &state.dailyAICost, &state.usageMonth, &state.monthlyAICost,
		&state.providerCooldownUntil, &state.providerCooldownRevision); err != nil {
		return state, err
	}
	if lock.bindingAppID != uuid.Nil {
		if err := results.QueryRow().Scan(&state.bindingDailyRequestCount, &state.bindingAITokenCount,
			&state.minute.requests, &state.minute.tokens); err != nil {
			return state, err
		}
	}
	if err := results.QueryRow().Scan(&state.checkedAt, &state.inFlight, &state.earliestExpiry, &state.inflightTokens,
		&state.inflightBindingTokens, &state.inflightCost, &state.probeLeaseLive); err != nil {
		return state, err
	}
	state.minute.inflightTokens = state.inflightBindingTokens
	if lock.userLimited {
		user, err := scanAIUserState(results)
		if err != nil {
			return state, err
		}
		state.user = user
	}
	if lock.customer != uuid.Nil {
		customer, err := scanAICustomerState(results)
		if err != nil {
			return state, err
		}
		state.customer = customer
	}
	if len(lock.tags) > 0 {
		tags, err := scanAITagState(results)
		if err != nil {
			return state, err
		}
		state.tags = tags
	}
	if lock.traceID != "" {
		trace, err := scanAITraceState(results)
		if err != nil {
			return state, err
		}
		state.trace = trace
	}
	if lock.supplierID != uuid.Nil {
		if err := scanSuppliedState(results, &state.supplied); err != nil {
			return state, err
		}
	}
	if lock.aiAgentAllowance {
		if err := scanAIAgentAllowanceState(results, &state.allowance); err != nil {
			return state, err
		}
	}
	return state, nil
}

// admissionLimits are the request and AI limits one admission enforces.
type admissionLimits struct {
	daily, bindingDaily                              *int64
	ai                                               aiBudgetLimits
	bindingRequestsPerMinute, bindingTokensPerMinute *int64
	aiAgentAllowance                                 *int64
}

// admissionRejection returns the first limit that refuses the call and when
// to retry, or an empty reason when the call is admitted. A refusal by the
// call's own AI reservation also returns the room the AI budgets leave.
func admissionRejection(utcNow, today time.Time, ttl time.Duration, spec AdmissionSpec, state lockedAdmission,
	limits admissionLimits, userLimited bool, policy admissionPolicy, reserve aiReservation, bound bool) (string, time.Duration, *AIBudgetLeft, *AICustomerLimitRefusal) {
	untilTomorrow := max(today.Add(24*time.Hour).Sub(utcNow), time.Millisecond)
	switch {
	case max(state.inFlight, state.allowance.inFlight) >= spec.MaxInFlight:
		retry := ttl
		if now := utcNow; state.earliestExpiry.After(now) && state.earliestExpiry.Sub(now) < retry {
			retry = state.earliestExpiry.Sub(now)
		}
		return ReasonConcurrency, max(retry, time.Millisecond), nil, nil
	case state.tokens < 1:
		return ReasonRate, max(time.Duration((1-state.tokens)/spec.RatePerSecond*float64(time.Second)), time.Millisecond), nil, nil
	case limits.daily != nil && state.dailyRequestCount >= *limits.daily:
		return ReasonDailyLimit, untilTomorrow, nil, nil
	case limits.bindingDaily != nil && state.bindingDailyRequestCount >= *limits.bindingDaily:
		return ReasonDailyLimit, untilTomorrow, nil, nil
	case limits.aiAgentAllowance != nil && state.allowance.requests >= *limits.aiAgentAllowance:
		return ReasonDailyLimit, untilTomorrow, nil, nil
	}
	if spec.SupplierID != "" && !state.supplied.open {
		return ReasonSupplierPaused, untilTomorrow, nil, nil
	}
	// Tokens and cost settle after each response (ADR-988, ADR-990); live
	// reservations make the stored limits hard caps (ADR-991).
	ai := limits.ai
	if userLimited {
		// ADR-994: the end user's settled day and live reservations.
		ai.userTokens, ai.userCost = positiveLimit(policy.userTokenLimit), positiveLimit(policy.userCostLimit)
	}
	budget := aiBudgetState{
		dailyTokens: state.dailyAITokenCount, bindingTokens: state.bindingAITokenCount,
		dailyCost: state.dailyAICost, monthlyCost: state.monthlyAICost,
		inflightTokens: state.inflightTokens, inflightBindingTokens: state.inflightBindingTokens, inflightCost: state.inflightCost,
		userTokens: state.user.userTokens, userCost: state.user.userCost,
		inflightUserTokens: state.user.inflightUserTokens, inflightUserCost: state.user.inflightUserCost,
		userUntracked: state.user.userUntracked,
		tags:          state.tags,
	}
	if spec.SupplierID != "" {
		ai.suppliedCredit = &state.supplied.available
	}
	if spec.AICustomer != "" {
		state.customer.applyCustomer(&budget, &ai)
	}
	if spec.CustomerKey {
		ai.dropCosts(&budget)
	}
	if reason, retry, left, limited := aiBudgetFit(utcNow, budget, ai, reserve); limited {
		return reason, retry, left, aiCustomerRefusal(reason, budget, ai)
	}
	if bound {
		if reason, retry, limited := aiMinuteExhausted(utcNow, state.minute, limits.bindingRequestsPerMinute,
			limits.bindingTokensPerMinute, reserve); limited {
			return reason, retry, nil, nil
		}
	}
	return "", 0, nil, nil
}

// admissionLease is the lease a granted admission inserts.
type admissionLease struct {
	id           uuid.UUID
	expiresAt    time.Time
	searchTTL    time.Duration
	bindingAppID uuid.UUID
	reserve      aiReservation
	endUser      string
	customer     uuid.UUID
	tags         []string
	traceID      string
	lost         *aiLostCall
	// allowanceAccount is the account whose agent allowance pays for the call.
	allowanceAccount uuid.UUID
}

// admissionWrite is the state an admission persists, and the lease it
// inserts when it grants the call.
type admissionWrite struct {
	integrationID    uuid.UUID
	today, thisMonth time.Time
	state            lockedAdmission
	lease            *admissionLease
}

// writeAdmission persists the state, and for a granted call its lease and
// the app's request counters, in one round trip.
func writeAdmission(ctx context.Context, tx pgx.Tx, write admissionWrite) error {
	state := write.state
	batch := &pgx.Batch{}
	batch.Queue(`UPDATE outbound_admission_state
		SET tokens = $2, last_refill = $3, daily_usage_date = $4, daily_request_count = $5,
		    circuit_failure_count = $6, circuit_open_until = $7, circuit_probe_lease_id = $8,
		    circuit_policy_failure_threshold = $9, circuit_policy_open_seconds = $10,
		    retry_budget_tokens = $11, retry_budget_refilled_at = $12, retry_budget_policy_per_minute = $13,
		    daily_ai_token_count = $14, daily_ai_cost_millicents = $15,
		    monthly_usage_month = $16, monthly_ai_cost_millicents = $17
		WHERE integration_id = $1`, write.integrationID, state.tokens, state.lastRefill, write.today, state.dailyRequestCount,
		state.circuitFailureCount, state.circuitOpenUntil, state.circuitProbeLeaseID,
		state.circuitPolicyThreshold, state.circuitPolicyOpenSeconds,
		state.retryBudgetTokens, state.retryBudgetRefilledAt, state.retryBudgetPolicyPerMinute,
		state.dailyAITokenCount, state.dailyAICost, write.thisMonth, state.monthlyAICost)
	lease := write.lease
	if lease != nil {
		var leaseBindingApp, leaseCustomer *uuid.UUID
		var lostCall []byte
		if lease.lost != nil {
			var err error
			if lostCall, err = json.Marshal(lease.lost); err != nil {
				return fmt.Errorf("encode the AI call of a lease: %w", err)
			}
		}
		if lease.bindingAppID != uuid.Nil {
			leaseBindingApp = &lease.bindingAppID
		}
		if lease.customer != uuid.Nil {
			leaseCustomer = &lease.customer
		}
		batch.Queue(`
			INSERT INTO outbound_admission_leases
			    (lease_id, integration_id, expires_at, binding_app_id, ai_reserved_tokens, ai_reserved_cost_millicents, ai_end_user,
			     ai_tags, ai_trace_id, ai_platform_tenant_id, ai_call)
			VALUES ($1, $2, CASE WHEN $11::bigint > 0 THEN clock_timestamp() + $11 * interval '1 microsecond'
			                     ELSE $3::timestamptz END,
			        $4, $5, $6, NULLIF($7, ''), $8, NULLIF($9, ''), $10, $12)`, lease.id, write.integrationID, lease.expiresAt,
			leaseBindingApp, lease.reserve.tokens, lease.reserve.cost, lease.endUser, nilIfEmpty(lease.tags), lease.traceID, leaseCustomer, lease.searchTTL.Microseconds(), lostCall)
		if lease.bindingAppID != uuid.Nil {
			batch.Queue(`UPDATE outbound_app_binding_usage
				SET daily_request_count = daily_request_count + 1, minute_request_count = minute_request_count + 1
				WHERE integration_id = $1 AND app_id = $2 AND daily_usage_date = $3`, write.integrationID, lease.bindingAppID, write.today)
		}
		if lease.allowanceAccount != uuid.Nil {
			queueAIAgentAllowanceCall(batch, lease)
		}
	}
	results := tx.SendBatch(ctx, batch)
	err := execAdmissionWrites(results, lease)
	if closeErr := results.Close(); err == nil {
		err = closeErr
	}
	return err
}

func execAdmissionWrites(results pgx.BatchResults, lease *admissionLease) error {
	if _, err := results.Exec(); err != nil {
		return err
	}
	if lease == nil {
		return nil
	}
	if _, err := results.Exec(); err != nil {
		return err
	}
	if lease.bindingAppID != uuid.Nil {
		tag, err := results.Exec()
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("outbound binding usage row disappeared during admission")
		}
	}
	if lease.allowanceAccount != uuid.Nil {
		tag, err := results.Exec()
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return fmt.Errorf("AI agent allowance row disappeared during admission")
		}
	}
	return nil
}

func (b *PostgresBackend) ConsumeRetryToken(ctx context.Context, integrationID string, retryBudgetPerMinute int) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if retryBudgetPerMinute < 1 || retryBudgetPerMinute > api.MaxOutboundRetryBudgetPerMinute {
		return false, fmt.Errorf("%w: invalid retry-budget request", ErrInvalidIntegration)
	}
	integrationUUID, err := uuid.Parse(integrationID)
	if err != nil {
		return false, fmt.Errorf("%w: integration id must be a UUID", ErrInvalidIntegration)
	}
	tx, err := b.pool.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&now); err != nil {
		return false, err
	}
	var tokens float64
	var refilledAt time.Time
	var policyPerMinute int
	err = tx.QueryRow(ctx, `
		SELECT retry_budget_tokens, retry_budget_refilled_at, retry_budget_policy_per_minute
		  FROM outbound_admission_state
		 WHERE integration_id = $1
		 FOR UPDATE`, integrationUUID).Scan(&tokens, &refilledAt, &policyPerMinute)
	if err != nil {
		return false, err
	}
	// The current admission may have captured an older policy. Never let it
	// spend from a bucket after a concurrent policy update resets that bucket.
	if policyPerMinute != retryBudgetPerMinute {
		if err := tx.Commit(ctx); err != nil {
			return false, err
		}
		return false, nil
	}
	if elapsed := now.Sub(refilledAt).Seconds(); elapsed > 0 {
		tokens += elapsed * float64(retryBudgetPerMinute) / 60
		refilledAt = now
	}
	if tokens > float64(retryBudgetPerMinute) {
		tokens = float64(retryBudgetPerMinute)
	}
	allowed := tokens >= 1
	if allowed {
		tokens--
	}
	if _, err := tx.Exec(ctx, `
		UPDATE outbound_admission_state
		   SET retry_budget_tokens = $2, retry_budget_refilled_at = $3
		 WHERE integration_id = $1`, integrationUUID, tokens, refilledAt); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return allowed, nil
}

func (b *PostgresBackend) AllowProviderRequest(ctx context.Context, integrationID string, policyRevision int64) (ProviderCooldownDecision, error) {
	if err := ctx.Err(); err != nil {
		return ProviderCooldownDecision{}, err
	}
	integrationUUID, err := uuid.Parse(integrationID)
	if err != nil {
		return ProviderCooldownDecision{}, fmt.Errorf("%w: integration id must be a UUID", ErrInvalidIntegration)
	}
	for range 3 {
		var now, updatedAt time.Time
		var cooldownUntil pgtype.Timestamptz
		var storedRevision int64
		if err := b.pool.QueryRow(ctx, `
			SELECT now(), s.provider_cooldown_until, s.provider_cooldown_policy_revision, i.updated_at
			  FROM outbound_admission_state s JOIN outbound_integrations i ON i.id = s.integration_id
			 WHERE s.integration_id = $1`, integrationUUID).Scan(&now, &cooldownUntil, &storedRevision, &updatedAt); err != nil {
			return ProviderCooldownDecision{}, err
		}
		// updated_at is a transaction timestamp, not a commit sequence.
		// A later commit can legitimately have a smaller revision.
		if updatedAt.UnixNano() != policyRevision {
			return ProviderCooldownDecision{}, staleCooldownPolicyError{current: updatedAt.UnixNano()}
		}
		if storedRevision == policyRevision {
			if cooldownUntil.Valid && cooldownUntil.Time.After(now) {
				return ProviderCooldownDecision{RetryAfter: cooldownUntil.Time.Sub(now)}, nil
			}
			return ProviderCooldownDecision{Allowed: true}, nil
		}
		// Policy revisions change rarely. Only lock/update the shared row when
		// resetting stale cooldown state; ordinary cache misses remain readers.
		err := b.pool.QueryRow(ctx, `
			UPDATE outbound_admission_state
			   SET provider_cooldown_until = NULL,
			       provider_cooldown_policy_revision = $2
			 WHERE integration_id = (SELECT id FROM outbound_integrations
			                          WHERE id = $1 AND updated_at = $4 FOR SHARE)
			   AND provider_cooldown_policy_revision = $3
			RETURNING now(), provider_cooldown_until`, integrationUUID, policyRevision, storedRevision, updatedAt).Scan(&now, &cooldownUntil)
		if err == nil {
			return ProviderCooldownDecision{Allowed: true}, nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return ProviderCooldownDecision{}, err
		}
	}
	return ProviderCooldownDecision{}, fmt.Errorf("outbound provider cooldown policy changed repeatedly during admission")
}

func (b *PostgresBackend) RecordProviderCooldown(ctx context.Context, integrationID string, policyRevision int64, delay time.Duration) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if delay <= 0 || delay > maxProviderCooldown {
		return fmt.Errorf("%w: provider cooldown is outside the supported range", ErrInvalidIntegration)
	}
	integrationUUID, err := uuid.Parse(integrationID)
	if err != nil {
		return fmt.Errorf("%w: integration id must be a UUID", ErrInvalidIntegration)
	}
	result, err := b.pool.Exec(ctx, `
		UPDATE outbound_admission_state
		   SET provider_cooldown_until = CASE
		       WHEN provider_cooldown_policy_revision = $2 THEN GREATEST(
		           COALESCE(provider_cooldown_until, '-infinity'::timestamptz),
		           now() + ($3::bigint * interval '1 microsecond'))
		       ELSE now() + ($3::bigint * interval '1 microsecond')
		   END,
		       provider_cooldown_policy_revision = $2
		 WHERE integration_id = (SELECT id FROM outbound_integrations
		                          WHERE id = $1 AND updated_at = $4 FOR SHARE)`,
		integrationUUID, policyRevision, delay.Microseconds(), time.Unix(0, policyRevision))
	if err != nil {
		return err
	}
	if result.RowsAffected() != 1 {
		var current time.Time
		if err := b.pool.QueryRow(ctx, `SELECT updated_at FROM outbound_integrations WHERE id = $1`, integrationUUID).Scan(&current); err != nil {
			return errStaleCooldownPolicy
		}
		return staleCooldownPolicyError{current: current.UnixNano()}
	}
	return nil
}

func (b *PostgresBackend) AllowCircuit(ctx context.Context, integrationID, leaseID string, threshold, openSeconds int) (CircuitBreakerDecision, error) {
	if err := ctx.Err(); err != nil {
		return CircuitBreakerDecision{}, err
	}
	if !api.ValidOutboundCircuitBreakerPolicy(threshold, openSeconds) {
		return CircuitBreakerDecision{}, fmt.Errorf("%w: circuit-breaker policy is invalid", ErrInvalidIntegration)
	}
	integrationUUID, err := uuid.Parse(integrationID)
	if err != nil {
		return CircuitBreakerDecision{}, fmt.Errorf("%w: integration id must be a UUID", ErrInvalidIntegration)
	}
	leaseUUID, err := uuid.Parse(leaseID)
	if err != nil {
		return CircuitBreakerDecision{}, fmt.Errorf("invalid outbound lease id: %w", err)
	}
	tx, err := b.pool.Begin(ctx)
	if err != nil {
		return CircuitBreakerDecision{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&now); err != nil {
		return CircuitBreakerDecision{}, err
	}
	var failures, storedThreshold, storedOpenSeconds int
	var openUntil pgtype.Timestamptz
	var probeLease pgtype.UUID
	err = tx.QueryRow(ctx, `
		SELECT circuit_failure_count, circuit_open_until, circuit_probe_lease_id,
		       circuit_policy_failure_threshold, circuit_policy_open_seconds
		  FROM outbound_admission_state
		 WHERE integration_id = $1
		 FOR UPDATE`, integrationUUID).
		Scan(&failures, &openUntil, &probeLease, &storedThreshold, &storedOpenSeconds)
	if err != nil {
		return CircuitBreakerDecision{}, err
	}
	if storedThreshold != threshold || storedOpenSeconds != openSeconds {
		return CircuitBreakerDecision{}, nil
	}
	if threshold == 0 || !openUntil.Valid {
		if err := tx.Commit(ctx); err != nil {
			return CircuitBreakerDecision{}, err
		}
		return CircuitBreakerDecision{Allowed: true}, nil
	}
	if openUntil.Time.After(now) {
		retry := openUntil.Time.Sub(now)
		if err := tx.Commit(ctx); err != nil {
			return CircuitBreakerDecision{}, err
		}
		return CircuitBreakerDecision{RetryAfter: retry}, nil
	}
	if probeLease.Valid {
		var probeExpiresAt time.Time
		probeErr := tx.QueryRow(ctx, `
			SELECT expires_at FROM outbound_admission_leases
			 WHERE integration_id = $1 AND lease_id = $2`, integrationUUID, uuid.UUID(probeLease.Bytes)).Scan(&probeExpiresAt)
		if probeErr == nil && probeExpiresAt.After(now) {
			retry := probeExpiresAt.Sub(now)
			if retry < time.Millisecond {
				retry = time.Millisecond
			}
			if err := tx.Commit(ctx); err != nil {
				return CircuitBreakerDecision{}, err
			}
			return CircuitBreakerDecision{RetryAfter: retry}, nil
		}
		if probeErr != nil && !errors.Is(probeErr, pgx.ErrNoRows) {
			return CircuitBreakerDecision{}, probeErr
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE outbound_admission_state SET circuit_probe_lease_id = $2 WHERE integration_id = $1`, integrationUUID, leaseUUID); err != nil {
		return CircuitBreakerDecision{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return CircuitBreakerDecision{}, err
	}
	return CircuitBreakerDecision{Allowed: true, Probe: true}, nil
}

func (b *PostgresBackend) RecordCircuitOutcome(ctx context.Context, integrationID, leaseID string, threshold, openSeconds int, outcome CircuitBreakerOutcome) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !api.ValidOutboundCircuitBreakerPolicy(threshold, openSeconds) ||
		(outcome != CircuitOutcomeSuccess && outcome != CircuitOutcomeFailure && outcome != CircuitOutcomeNeutral) {
		return fmt.Errorf("%w: circuit-breaker outcome is invalid", ErrInvalidIntegration)
	}
	integrationUUID, err := uuid.Parse(integrationID)
	if err != nil {
		return fmt.Errorf("%w: integration id must be a UUID", ErrInvalidIntegration)
	}
	leaseUUID, err := uuid.Parse(leaseID)
	if err != nil {
		return fmt.Errorf("invalid outbound lease id: %w", err)
	}
	var failures, storedThreshold, storedOpenSeconds int
	var openUntil pgtype.Timestamptz
	var probeLease pgtype.UUID
	// ADR-1120: most outcomes change nothing (a success with no failure
	// streak, or any outcome while another call holds the breaker open), so
	// read the state without its lock first. Skipping places the outcome at
	// this read, which is a valid order for concurrent calls.
	err = b.pool.QueryRow(ctx, `
		SELECT circuit_failure_count, circuit_open_until, circuit_probe_lease_id,
		       circuit_policy_failure_threshold, circuit_policy_open_seconds
		  FROM outbound_admission_state
		 WHERE integration_id = $1`, integrationUUID).
		Scan(&failures, &openUntil, &probeLease, &storedThreshold, &storedOpenSeconds)
	if err != nil {
		return err
	}
	if circuitOutcomeChangesNothing(failures, openUntil, probeLease, storedThreshold, storedOpenSeconds,
		threshold, openSeconds, leaseUUID, outcome) {
		return nil
	}
	tx, err := b.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var now time.Time
	if err := tx.QueryRow(ctx, `SELECT now()`).Scan(&now); err != nil {
		return err
	}
	err = tx.QueryRow(ctx, `
		SELECT circuit_failure_count, circuit_open_until, circuit_probe_lease_id,
		       circuit_policy_failure_threshold, circuit_policy_open_seconds
		  FROM outbound_admission_state
		 WHERE integration_id = $1
		 FOR UPDATE`, integrationUUID).
		Scan(&failures, &openUntil, &probeLease, &storedThreshold, &storedOpenSeconds)
	if err != nil {
		return err
	}
	// Ignore outcomes from in-flight requests that began under an older policy.
	if storedThreshold != threshold || storedOpenSeconds != openSeconds || threshold == 0 {
		return tx.Commit(ctx)
	}
	probe := probeLease.Valid && probeLease.Bytes == [16]byte(leaseUUID)
	if probe {
		probeLease = pgtype.UUID{}
		if outcome == CircuitOutcomeSuccess {
			failures = 0
			openUntil = pgtype.Timestamptz{}
		} else {
			// A failed or cancelled probe keeps the circuit open for a fresh
			// cool-down before another probe can be claimed.
			failures = 0
			openUntil = pgtype.Timestamptz{Time: now.Add(time.Duration(openSeconds) * time.Second), Valid: true}
		}
	} else {
		// An older in-flight request must not close or prolong a circuit after
		// another request has already tripped it.
		if openUntil.Valid {
			return tx.Commit(ctx)
		}
		switch outcome {
		case CircuitOutcomeSuccess:
			failures = 0
		case CircuitOutcomeFailure:
			failures++
			if failures >= threshold {
				failures = 0
				openUntil = pgtype.Timestamptz{Time: now.Add(time.Duration(openSeconds) * time.Second), Valid: true}
			}
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE outbound_admission_state
		   SET circuit_failure_count = $2, circuit_open_until = $3, circuit_probe_lease_id = $4
		 WHERE integration_id = $1`, integrationUUID, failures, openUntil, probeLease); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// circuitOutcomeChangesNothing reports whether recording the outcome would
// leave the breaker as it is: a stale policy, a disabled breaker, a call that
// is not the probe while the breaker is open, or a non-probe success or
// neutral outcome with no failure streak.
func circuitOutcomeChangesNothing(failures int, openUntil pgtype.Timestamptz, probeLease pgtype.UUID,
	storedThreshold, storedOpenSeconds, threshold, openSeconds int, lease uuid.UUID, outcome CircuitBreakerOutcome) bool {
	if storedThreshold != threshold || storedOpenSeconds != openSeconds || threshold == 0 {
		return true
	}
	if probeLease.Valid && probeLease.Bytes == [16]byte(lease) {
		return false
	}
	return openUntil.Valid || outcome == CircuitOutcomeNeutral || (outcome == CircuitOutcomeSuccess && failures == 0)
}

func (b *PostgresBackend) Release(ctx context.Context, integrationID, leaseID string) error {
	integrationUUID, err := uuid.Parse(integrationID)
	if err != nil {
		return fmt.Errorf("%w: integration id must be a UUID", ErrInvalidIntegration)
	}
	leaseUUID, err := uuid.Parse(leaseID)
	if err != nil {
		return fmt.Errorf("invalid outbound lease id: %w", err)
	}
	_, err = b.pool.Exec(ctx, `
		WITH allowance AS (DELETE FROM outbound_ai_agent_allowance_leases WHERE lease_id = $2)
		DELETE FROM outbound_admission_leases WHERE integration_id = $1 AND lease_id = $2`, integrationUUID, leaseUUID)
	return err
}

// RenewLease moves a live lease's expiry to ttl from now (ADR
// 20261027132936). An expired or released lease stays gone, except an AI
// call's: until it is settled its host may still be running it. Renewing a
// realtime session renews its open responses.
func (b *PostgresBackend) RenewLease(ctx context.Context, integrationID, leaseID string, ttl time.Duration) error {
	integrationUUID, err := uuid.Parse(integrationID)
	if err != nil {
		return fmt.Errorf("%w: integration id must be a UUID", ErrInvalidIntegration)
	}
	leaseUUID, err := uuid.Parse(leaseID)
	if err != nil {
		return fmt.Errorf("invalid outbound lease id: %w", err)
	}
	_, err = b.pool.Exec(ctx, `
		WITH allowance AS (
		    UPDATE outbound_ai_agent_allowance_leases SET expires_at = now() + make_interval(secs => $3) WHERE lease_id = $2)
		UPDATE outbound_admission_leases SET expires_at = now() + make_interval(secs => $3)
		 WHERE integration_id = $1 AND ((lease_id = $2 AND (expires_at > now() OR ai_call IS NOT NULL))
		                              OR ai_call->>'session' = $2::uuid::text)`,
		integrationUUID, leaseUUID, ttl.Seconds())
	return err
}

var _ Backend = (*PostgresBackend)(nil)
var _ LeaseRenewer = (*PostgresBackend)(nil)
var _ CircuitBreakerBackend = (*PostgresBackend)(nil)
var _ ProviderCooldownBackend = (*PostgresBackend)(nil)
