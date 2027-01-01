package state

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/outbound/routepolicy"
)

var _ OutboundBindingStore = (*PgStore)(nil)
var _ OutboundRunsGrantStore = (*PgStore)(nil)

// outboundAITokenLimit maps the trailing ai_daily_token_limit column that
// every offer and binding projection selects after ai_provider.
func outboundAITokenLimit(limit pgtype.Int8) *int64 {
	if !limit.Valid || limit.Int64 < 1 {
		return nil
	}
	value := limit.Int64
	return &value
}

func scanOutboundOffer(row pgx.Row) (OutboundIntegrationOffer, error) {
	var id, accountID pgtype.UUID
	var dailyRequestLimit, aiDailyTokenLimit, aiDailyCostLimit, aiMonthlyCostLimit pgtype.Int8
	var aiUserDailyTokenLimit, aiUserDailyCostLimit pgtype.Int8
	var aiCustomerDailyTokenLimit, aiCustomerDailyCostLimit pgtype.Int8
	var traceMaxCalls, traceMaxCost, traceMaxRepeats pgtype.Int8
	var onlineEvalPercent pgtype.Int2
	var semanticCache []byte
	var accountPlan string
	var requestPolicy api.OutboundRequestPolicy
	var offer OutboundIntegrationOffer
	if err := row.Scan(&id, &accountID, &offer.Name, &offer.Origin, &offer.AllowedMethods, &offer.AllowedPathPrefixes,
		&offer.Enabled, &offer.RunsEnabled, &offer.CredentialSource, &offer.CredentialConfigured, &offer.OwnerKind, &dailyRequestLimit, &accountPlan,
		&requestPolicy.RatePerSecond, &requestPolicy.Burst, &requestPolicy.MaxInFlight, &requestPolicy.RequestTimeoutMS,
		&requestPolicy.MaxRetries, &requestPolicy.ResponseCacheTTLSeconds,
		&requestPolicy.CircuitBreakerFailureThreshold, &requestPolicy.CircuitBreakerOpenSeconds,
		&requestPolicy.RetryBudgetPerMinute, &offer.AIProvider, &aiDailyTokenLimit,
		&aiDailyCostLimit, &aiMonthlyCostLimit, &offer.AIRequestLogEnabled,
		&aiUserDailyTokenLimit, &aiUserDailyCostLimit, &offer.AIRequestLogContent,
		&offer.AIContentPolicy.Email, &offer.AIContentPolicy.PaymentCard, &offer.AIContentPolicy.IBAN,
		&offer.AIContentPolicy.Secret, &offer.AIContentPolicy.BlockedTerms, &offer.AILogExport,
		&offer.AIContentPolicy.Moderation.Action, &offer.AIContentPolicy.Moderation.Kind,
		&offer.AIContentPolicy.Moderation.IntegrationID, &offer.AIContentPolicy.Moderation.Model,
		&offer.AIContentPolicy.Moderation.Categories, &offer.AIContentPolicy.Moderation.OnError, &offer.AIAllowUnmetered,
		&offer.AIAutoPromptCache,
		&offer.AIContentPolicy.Response.Email, &offer.AIContentPolicy.Response.PaymentCard, &offer.AIContentPolicy.Response.IBAN,
		&offer.AIContentPolicy.Response.Secret, &offer.AIContentPolicy.Response.BlockedTerms,
		&offer.AIContentPolicy.Response.Moderation, &traceMaxCalls, &traceMaxCost, &traceMaxRepeats, &onlineEvalPercent,
		&offer.AIOnlineEvalJudgeIntegrationID, &offer.AIOnlineEvalModel, &offer.AIOnlineEvalRubric, &offer.AIQualityAlerts,
		&semanticCache, &aiCustomerDailyTokenLimit, &aiCustomerDailyCostLimit); err != nil {
		return OutboundIntegrationOffer{}, mapErr(err)
	}
	if len(semanticCache) > 0 {
		var semantic api.OutboundAISemanticCache
		if err := json.Unmarshal(semanticCache, &semantic); err == nil && semantic.Enabled {
			offer.AISemanticCache = &semantic
		}
	}
	offer.AITraceMaxCalls = outboundAITokenLimit(traceMaxCalls)
	offer.AITraceMaxCostMillicents = outboundAITokenLimit(traceMaxCost)
	offer.AITraceMaxRepeatedToolCalls = outboundAITokenLimit(traceMaxRepeats)
	if onlineEvalPercent.Valid {
		percent := int32(onlineEvalPercent.Int16)
		offer.AIOnlineEvalPercent = &percent
	}
	offer.AIUserDailyTokenLimit = outboundAITokenLimit(aiUserDailyTokenLimit)
	offer.AIUserDailyCostLimit = outboundAITokenLimit(aiUserDailyCostLimit)
	offer.AICustomerDailyTokenLimit = outboundAITokenLimit(aiCustomerDailyTokenLimit)
	offer.AICustomerDailyCostLimit = outboundAITokenLimit(aiCustomerDailyCostLimit)
	offer.AIDailyTokenLimit = outboundAITokenLimit(aiDailyTokenLimit)
	offer.AIDailyCostLimit = outboundAITokenLimit(aiDailyCostLimit)
	offer.AIMonthlyCostLimit = outboundAITokenLimit(aiMonthlyCostLimit)
	offer.DailyRequestLimit = effectiveOutboundDailyRequestLimit(dailyRequestLimit, accountPlan)
	offer.RequestPolicy = requestPolicy
	if offer.OwnerKind == "customer" {
		var ok bool
		offer.RequestPolicy, ok = api.EffectiveOutboundRequestPolicyForPlan(api.Plan(accountPlan), offer.RequestPolicy)
		if !ok {
			return OutboundIntegrationOffer{}, ErrInvalidArgument
		}
	}
	offer.ID, offer.AccountID = pgUUIDString(id), pgUUIDString(accountID)
	return offer, nil
}

func scanOutboundBinding(row pgx.Row) (OutboundAppBinding, error) {
	var id, accountID, appID pgtype.UUID
	var dailyRequestLimit, aiDailyTokenLimit, aiDailyCostLimit, aiMonthlyCostLimit pgtype.Int8
	var bindingDailyRequestLimit, bindingAITokenLimit pgtype.Int8
	var bindingRPM, bindingTPM, bindingMaxOutput pgtype.Int8
	var accountPlan string
	var requestPolicy api.OutboundRequestPolicy
	var binding OutboundAppBinding
	if err := row.Scan(&id, &accountID, &appID, &binding.Name, &binding.Origin,
		&binding.AllowedMethods, &binding.AllowedPathPrefixes, &binding.Enabled, &binding.RunsEnabled,
		&binding.CredentialSource, &binding.CredentialConfigured, &binding.CreatedAt,
		&binding.RouteMethods, &binding.RoutePathPrefixes, &binding.OwnerKind, &dailyRequestLimit, &bindingDailyRequestLimit, &accountPlan,
		&requestPolicy.RatePerSecond, &requestPolicy.Burst, &requestPolicy.MaxInFlight, &requestPolicy.RequestTimeoutMS,
		&requestPolicy.MaxRetries, &requestPolicy.ResponseCacheTTLSeconds,
		&requestPolicy.CircuitBreakerFailureThreshold, &requestPolicy.CircuitBreakerOpenSeconds,
		&requestPolicy.RetryBudgetPerMinute, &binding.AIProvider, &aiDailyTokenLimit,
		&aiDailyCostLimit, &aiMonthlyCostLimit, &bindingAITokenLimit, &binding.AIRequestLogEnabled,
		&bindingRPM, &bindingTPM, &binding.BindingAIAllowedModels, &bindingMaxOutput); err != nil {
		return OutboundAppBinding{}, mapErr(err)
	}
	binding.AIDailyTokenLimit = outboundAITokenLimit(aiDailyTokenLimit)
	binding.AIDailyCostLimit = outboundAITokenLimit(aiDailyCostLimit)
	binding.AIMonthlyCostLimit = outboundAITokenLimit(aiMonthlyCostLimit)
	binding.BindingAIDailyTokenLimit = outboundAITokenLimit(bindingAITokenLimit)
	binding.BindingAIRequestsPerMinute = outboundAITokenLimit(bindingRPM)
	binding.BindingAITokensPerMinute = outboundAITokenLimit(bindingTPM)
	binding.BindingAIMaxOutputTokens = outboundAITokenLimit(bindingMaxOutput)
	binding.DailyRequestLimit = effectiveOutboundDailyRequestLimit(dailyRequestLimit, accountPlan)
	binding.BindingDailyRequestLimit = effectiveOutboundDailyRequestLimit(bindingDailyRequestLimit, accountPlan)
	binding.RequestPolicy = requestPolicy
	if binding.OwnerKind == "customer" {
		var ok bool
		binding.RequestPolicy, ok = api.EffectiveOutboundRequestPolicyForPlan(api.Plan(accountPlan), binding.RequestPolicy)
		if !ok {
			return OutboundAppBinding{}, ErrInvalidArgument
		}
	}
	binding.ID, binding.AccountID, binding.AppID = pgUUIDString(id), pgUUIDString(accountID), pgUUIDString(appID)
	if binding.RouteMethods == nil && binding.RoutePathPrefixes == nil {
		binding.RouteMethods = append([]string(nil), binding.AllowedMethods...)
		binding.RoutePathPrefixes = append([]string(nil), binding.AllowedPathPrefixes...)
	}
	return binding, nil
}

func effectiveOutboundDailyRequestLimit(limit pgtype.Int8, plan string) *int64 {
	if !limit.Valid || limit.Int64 < 1 {
		return nil
	}
	effective := limit.Int64
	if maximum, ok := api.OutboundRequestsPerDayMaxForPlan(api.Plan(plan)); ok && effective > maximum {
		effective = maximum
	} else if !ok && effective > api.MaxOutboundRequestsPerDay {
		effective = api.MaxOutboundRequestsPerDay
	}
	return &effective
}

func (s *PgStore) ListOutboundIntegrationOffers(ctx context.Context, accountID string) ([]OutboundIntegrationOffer, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT integration.id, integration.account_id, integration.name, integration.origin,
		       integration.allowed_methods, integration.allowed_path_prefixes, integration.enabled,
		       integration.runs_enabled,
		       integration.credential_source,
		       (integration.credential_source IN ('operator_env', 'gregale') OR credential.integration_id IS NOT NULL),
		       integration.owner_kind, integration.daily_request_limit, account.plan,
		       integration.rate_per_second, integration.burst, integration.max_in_flight, integration.request_timeout_ms,
		       integration.max_retries, integration.response_cache_ttl_seconds,
		       integration.circuit_breaker_failure_threshold, integration.circuit_breaker_open_seconds,
		       integration.retry_budget_per_minute,
		       COALESCE(integration.ai_provider, ''), integration.ai_daily_token_limit,
		       integration.ai_daily_cost_limit_millicents, integration.ai_monthly_cost_limit_millicents,
		       integration.ai_request_log_enabled,
		       integration.ai_user_daily_token_limit, integration.ai_user_daily_cost_limit_millicents,
		       integration.ai_request_log_content, integration.ai_content_email, integration.ai_content_payment_card,
		       integration.ai_content_iban, integration.ai_content_secret, integration.ai_content_blocked_terms,
		       integration.ai_log_export, integration.ai_moderation_action, COALESCE(integration.ai_moderation_kind, ''),
		       COALESCE(integration.ai_moderation_integration_id::text, ''), COALESCE(integration.ai_moderation_model, ''),
		       integration.ai_moderation_categories, integration.ai_moderation_on_error, integration.ai_allow_unmetered,
		       integration.ai_auto_prompt_cache,
		       integration.ai_response_email, integration.ai_response_payment_card, integration.ai_response_iban,
		       integration.ai_response_secret, integration.ai_response_blocked_terms, integration.ai_response_moderation,
		       integration.ai_trace_max_calls, integration.ai_trace_max_cost_millicents,
		       integration.ai_trace_max_repeated_tool_calls, integration.ai_online_eval_percent,
		       COALESCE(integration.ai_online_eval_judge_integration_id::text, ''), COALESCE(integration.ai_online_eval_model, ''),
		       COALESCE(integration.ai_online_eval_rubric, ''), integration.ai_quality_alerts,
		       integration.ai_semantic_cache,
		       integration.ai_customer_daily_token_limit, integration.ai_customer_daily_cost_limit_millicents
		  FROM outbound_integrations integration
		  JOIN accounts account ON account.id = integration.account_id
		  LEFT JOIN outbound_integration_credentials credential
		    ON credential.integration_id = integration.id AND credential.account_id = integration.account_id
		 WHERE integration.account_id = $1 AND integration.provider_auth_mode = 'managed' AND integration.enabled
		   AND cardinality(integration.allowed_methods) > 0 AND cardinality(integration.allowed_path_prefixes) > 0
		 ORDER BY integration.name, integration.id`, mustPgUUID(accountID))
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := make([]OutboundIntegrationOffer, 0)
	for rows.Next() {
		offer, err := scanOutboundOffer(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, offer)
	}
	return out, mapErr(rows.Err())
}

func (s *PgStore) SetOutboundIntegrationRunsEnabled(ctx context.Context, accountID, integrationID string, enabled bool) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return mapErr(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var integrationEnabled bool
	var allowedMethods, allowedPaths []string
	err = tx.QueryRow(ctx, `
		SELECT integration.enabled, integration.allowed_methods, integration.allowed_path_prefixes
		  FROM outbound_integrations integration
		 WHERE integration.account_id = $1 AND integration.id = $2
		   AND integration.owner_kind = 'customer'
		   AND integration.provider_auth_mode = 'managed'
		   AND integration.credential_source = 'customer_sealed'
		 FOR UPDATE OF integration`, mustPgUUID(accountID), mustPgUUID(integrationID)).Scan(
		&integrationEnabled, &allowedMethods, &allowedPaths)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return mapErr(err)
	}
	if enabled {
		if !integrationEnabled || len(allowedMethods) == 0 || len(allowedPaths) == 0 {
			return ErrInvalidArgument
		}
		// Read credential presence in a separate statement after locking the
		// integration row. Credential writes and revocations take the same
		// row lock, so READ COMMITTED sees their committed ordering here.
		var credentialConfigured bool
		if err := tx.QueryRow(ctx, `
			SELECT EXISTS (
			    SELECT 1 FROM outbound_integration_credentials
			     WHERE integration_id = $1 AND account_id = $2
			)`, mustPgUUID(integrationID), mustPgUUID(accountID)).Scan(&credentialConfigured); err != nil {
			return mapErr(err)
		}
		if !credentialConfigured {
			return ErrInvalidArgument
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE outbound_integrations SET runs_enabled = $3, updated_at = now() WHERE account_id = $1 AND id = $2`,
		mustPgUUID(accountID), mustPgUUID(integrationID), enabled); err != nil {
		return mapErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return mapErr(err)
	}
	return nil
}

func (s *PgStore) ListOutboundAppBindings(ctx context.Context, accountID, appID string) ([]OutboundAppBinding, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT integration.id, integration.account_id, binding.app_id, integration.name,
		       integration.origin, integration.allowed_methods, integration.allowed_path_prefixes,
		       (integration.enabled AND integration.provider_auth_mode = 'managed'
		        AND cardinality(integration.allowed_methods) > 0
		        AND cardinality(integration.allowed_path_prefixes) > 0), integration.runs_enabled, integration.credential_source,
		       (integration.credential_source IN ('operator_env', 'gregale') OR credential.integration_id IS NOT NULL),
		       binding.created_at, binding.allowed_methods, binding.allowed_path_prefixes,
		       integration.owner_kind, integration.daily_request_limit, binding.daily_request_limit, account.plan,
		       integration.rate_per_second, integration.burst, integration.max_in_flight, integration.request_timeout_ms,
		       integration.max_retries, integration.response_cache_ttl_seconds,
		       integration.circuit_breaker_failure_threshold, integration.circuit_breaker_open_seconds,
		       integration.retry_budget_per_minute,
		       COALESCE(integration.ai_provider, ''), integration.ai_daily_token_limit,
		       integration.ai_daily_cost_limit_millicents, integration.ai_monthly_cost_limit_millicents,
		       binding.ai_daily_token_limit, integration.ai_request_log_enabled,
		       binding.ai_requests_per_minute::bigint, binding.ai_tokens_per_minute,
		       binding.ai_allowed_models, binding.ai_max_output_tokens::bigint
		  FROM outbound_app_bindings binding
		  JOIN outbound_integrations integration ON integration.id = binding.integration_id
		  JOIN accounts account ON account.id = integration.account_id
		  JOIN apps app ON app.id = binding.app_id
		  LEFT JOIN outbound_integration_credentials credential
		    ON credential.integration_id = integration.id AND credential.account_id = integration.account_id
		 WHERE binding.account_id = $1 AND binding.app_id = $2
		   AND integration.account_id = $1 AND app.account_id = $1 AND app.status <> 'deleted'
		 ORDER BY integration.name, integration.id`, mustPgUUID(accountID), mustPgUUID(appID))
	if err != nil {
		return nil, mapErr(err)
	}
	defer rows.Close()
	out := make([]OutboundAppBinding, 0)
	for rows.Next() {
		binding, err := scanOutboundBinding(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, binding)
	}
	return out, mapErr(rows.Err())
}

func (s *PgStore) CreateOutboundIntegration(ctx context.Context, offer OutboundIntegrationOffer) (OutboundIntegrationOffer, error) {
	if offer.RequestPolicy == (api.OutboundRequestPolicy{}) {
		offer.RequestPolicy = api.DefaultOutboundRequestPolicy()
	}
	if err := validateCustomerOutboundIntegration(offer); err != nil {
		return OutboundIntegrationOffer{}, err
	}
	accountID, integrationID := mustPgUUID(offer.AccountID), mustPgUUID(offer.ID)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return OutboundIntegrationOffer{}, mapErr(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var lockedAccount pgtype.UUID
	var plan string
	if err := tx.QueryRow(ctx, `SELECT id, plan FROM accounts WHERE id = $1 FOR UPDATE`, accountID).Scan(&lockedAccount, &plan); err != nil {
		return OutboundIntegrationOffer{}, mapErr(err)
	}
	if offer.DailyRequestLimit != nil {
		maximum, ok := api.OutboundRequestsPerDayMaxForPlan(api.Plan(plan))
		if !ok || *offer.DailyRequestLimit > maximum {
			return OutboundIntegrationOffer{}, ErrInvalidArgument
		}
	}
	if !api.OutboundRequestPolicyAllowedForPlan(api.Plan(plan), offer.RequestPolicy) {
		return OutboundIntegrationOffer{}, ErrInvalidArgument
	}
	var active int
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FROM outbound_integrations
		 WHERE account_id = $1 AND owner_kind = 'customer' AND enabled`, accountID).Scan(&active); err != nil {
		return OutboundIntegrationOffer{}, mapErr(err)
	}
	if active >= MaxCustomerOutboundIntegrations {
		return OutboundIntegrationOffer{}, ErrOutboundIntegrationLimit
	}
	// ADR-20261223163000 slice 3: a plan with only the agent allowance.
	if limits, ok := api.OutboundAIAgentAllowanceForPlan(api.Plan(plan)); ok && offer.AIProvider != "" {
		var ai int
		if err := tx.QueryRow(ctx, `
			SELECT count(*) FROM outbound_integrations
			 WHERE account_id = $1 AND owner_kind = 'customer' AND enabled AND ai_provider IS NOT NULL`, accountID).Scan(&ai); err != nil {
			return OutboundIntegrationOffer{}, mapErr(err)
		}
		if ai >= limits.OutboundAIAgentIntegrationsMax {
			return OutboundIntegrationOffer{}, ErrOutboundIntegrationLimit
		}
	}
	zeroTokenHash := make([]byte, 32) // Managed integrations authenticate with workload identity.
	_, err = tx.Exec(ctx, `
		INSERT INTO outbound_integrations
		    (id, account_id, name, origin, token_hash, rate_per_second, burst, max_in_flight,
		     request_timeout_ms, max_retries, response_cache_ttl_seconds, circuit_breaker_failure_threshold,
		     circuit_breaker_open_seconds, retry_budget_per_minute, enabled, provider_auth_mode, allowed_methods,
		     allowed_path_prefixes, credential_source, owner_kind, daily_request_limit, ai_provider, ai_daily_token_limit)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,true,'managed',$15,$16,'customer_sealed','customer',$17,NULLIF($18, ''),$19)`,
		integrationID, accountID, offer.Name, offer.Origin, zeroTokenHash,
		offer.RequestPolicy.RatePerSecond, offer.RequestPolicy.Burst, offer.RequestPolicy.MaxInFlight,
		offer.RequestPolicy.RequestTimeoutMS, offer.RequestPolicy.MaxRetries, offer.RequestPolicy.ResponseCacheTTLSeconds,
		offer.RequestPolicy.CircuitBreakerFailureThreshold, offer.RequestPolicy.CircuitBreakerOpenSeconds,
		offer.RequestPolicy.RetryBudgetPerMinute, offer.AllowedMethods, offer.AllowedPathPrefixes, offer.DailyRequestLimit,
		offer.AIProvider, offer.AIDailyTokenLimit)
	if err != nil {
		return OutboundIntegrationOffer{}, mapErr(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return OutboundIntegrationOffer{}, mapErr(err)
	}
	return offer, nil
}

// DeleteOutboundIntegration removes a customer integration. The one for
// Gregale-supplied models stays: a call still running when it went could not
// be charged. Unbinding it from an app ends that app's access.
func (s *PgStore) DeleteOutboundIntegration(ctx context.Context, accountID, integrationID string) error {
	command, err := s.pool.Exec(ctx, `
		DELETE FROM outbound_integrations
		 WHERE account_id = $1 AND id = $2 AND owner_kind = 'customer'
		   AND credential_source <> 'gregale'`,
		mustPgUUID(accountID), mustPgUUID(integrationID))
	if err != nil {
		return mapErr(err)
	}
	if command.RowsAffected() != 1 {
		return ErrNotFound
	}
	return nil
}

func (s *PgStore) SetOutboundDailyRequestLimit(ctx context.Context, accountID, integrationID string, limit *int64) error {
	if limit != nil && (*limit < 1 || *limit > api.MaxOutboundRequestsPerDay) {
		return ErrInvalidArgument
	}
	account, integration := mustPgUUID(accountID), mustPgUUID(integrationID)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return mapErr(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var plan string
	if err := tx.QueryRow(ctx, `SELECT plan FROM accounts WHERE id = $1 FOR SHARE`, account).Scan(&plan); err != nil {
		return mapErr(err)
	}
	if limit != nil {
		maximum, ok := api.OutboundRequestsPerDayMaxForPlan(api.Plan(plan))
		if !ok || *limit > maximum {
			return ErrInvalidArgument
		}
	}
	command, err := tx.Exec(ctx, `
		UPDATE outbound_integrations SET daily_request_limit = $3, updated_at = now()
		 WHERE account_id = $1 AND id = $2 AND owner_kind = 'customer'`, account, integration, limit)
	if err != nil {
		return mapErr(err)
	}
	if command.RowsAffected() != 1 {
		return ErrNotFound
	}
	return mapErr(tx.Commit(ctx))
}

func (s *PgStore) SetOutboundRequestPolicy(ctx context.Context, accountID, integrationID string, policy api.OutboundRequestPolicy) error {
	account, integration := mustPgUUID(accountID), mustPgUUID(integrationID)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return mapErr(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var plan string
	if err := tx.QueryRow(ctx, `SELECT plan FROM accounts WHERE id = $1 FOR SHARE`, account).Scan(&plan); err != nil {
		return mapErr(err)
	}
	if !api.OutboundRequestPolicyAllowedForPlan(api.Plan(plan), policy) {
		return ErrInvalidArgument
	}
	command, err := tx.Exec(ctx, `
		UPDATE outbound_integrations
		   SET rate_per_second = $3, burst = $4, max_in_flight = $5,
		       request_timeout_ms = $6, max_retries = $7, response_cache_ttl_seconds = $8,
		       circuit_breaker_failure_threshold = $9, circuit_breaker_open_seconds = $10,
		       retry_budget_per_minute = $11, updated_at = now()
		 WHERE account_id = $1 AND id = $2 AND owner_kind = 'customer'
		   AND provider_auth_mode = 'managed' AND enabled`,
		account, integration, policy.RatePerSecond, policy.Burst, policy.MaxInFlight, policy.RequestTimeoutMS,
		policy.MaxRetries, policy.ResponseCacheTTLSeconds,
		policy.CircuitBreakerFailureThreshold, policy.CircuitBreakerOpenSeconds, policy.RetryBudgetPerMinute)
	if err != nil {
		return mapErr(err)
	}
	if command.RowsAffected() != 1 {
		return ErrNotFound
	}
	return mapErr(tx.Commit(ctx))
}

func (s *PgStore) GetOutboundIntegrationUsage(ctx context.Context, accountID, integrationID string) (OutboundIntegrationUsage, error) {
	var usage OutboundIntegrationUsage
	var dailyRequestLimit int64
	var plan string
	var onAllowance bool
	var allowanceCount int64
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(integration.daily_request_limit, 0),
		       CASE WHEN admission.daily_usage_date = (now() AT TIME ZONE 'UTC')::date
		            THEN admission.daily_request_count ELSE 0 END,
		       to_char((now() AT TIME ZONE 'UTC')::date, 'YYYY-MM-DD'),
		       ((date_trunc('day', now() AT TIME ZONE 'UTC') + interval '1 day') AT TIME ZONE 'UTC'),
		       account.plan, integration.owner_kind = 'customer' AND integration.ai_provider IS NOT NULL,
		       COALESCE(allowance.request_count, 0)
		  FROM outbound_integrations integration
		  JOIN accounts account ON account.id = integration.account_id
		  LEFT JOIN outbound_admission_state admission ON admission.integration_id = integration.id
		  LEFT JOIN outbound_ai_agent_allowance_usage allowance
		    ON allowance.account_id = account.id AND allowance.usage_date = (now() AT TIME ZONE 'UTC')::date
		 WHERE integration.account_id = $1 AND integration.id = $2
		   AND integration.provider_auth_mode = 'managed'`,
		mustPgUUID(accountID), mustPgUUID(integrationID)).
		Scan(&dailyRequestLimit, &usage.DailyRequestCount, &usage.UsageDate, &usage.ResetsAt, &plan, &onAllowance, &allowanceCount)
	if errors.Is(err, pgx.ErrNoRows) {
		return OutboundIntegrationUsage{}, ErrNotFound
	}
	if err != nil {
		return OutboundIntegrationUsage{}, mapErr(err)
	}
	usage.DailyRequestLimit = effectiveOutboundDailyRequestLimit(pgtype.Int8{Int64: dailyRequestLimit, Valid: dailyRequestLimit > 0}, plan)
	if onAllowance {
		usage.DailyRequestCount, usage.DailyRequestLimit = outboundAIAgentUsage(api.Plan(plan), usage.DailyRequestCount, usage.DailyRequestLimit, allowanceCount)
	}
	return usage, nil
}

func (s *PgStore) BindOutboundIntegration(ctx context.Context, accountID, appID, integrationID string) (OutboundAppBinding, error) {
	account, app, integration := mustPgUUID(accountID), mustPgUUID(appID), mustPgUUID(integrationID)
	_, err := s.pool.Exec(ctx, `
		INSERT INTO outbound_app_bindings (account_id, app_id, integration_id)
		SELECT $1, app.id, integration.id
		  FROM apps app
		  JOIN outbound_integrations integration ON integration.id = $3
		 WHERE app.id = $2 AND app.account_id = $1 AND app.status <> 'deleted'
		   AND integration.account_id = $1 AND integration.provider_auth_mode = 'managed'
		   AND integration.enabled
		   AND cardinality(integration.allowed_methods) > 0
		   AND cardinality(integration.allowed_path_prefixes) > 0
		ON CONFLICT (app_id, integration_id) DO NOTHING`, account, app, integration)
	if err != nil {
		return OutboundAppBinding{}, mapErr(err)
	}
	return scanOutboundBinding(s.pool.QueryRow(ctx, `
		SELECT integration.id, integration.account_id, binding.app_id, integration.name,
		       integration.origin, integration.allowed_methods, integration.allowed_path_prefixes,
		       integration.enabled, integration.runs_enabled, integration.credential_source,
		       (integration.credential_source IN ('operator_env', 'gregale') OR credential.integration_id IS NOT NULL),
		       binding.created_at, binding.allowed_methods, binding.allowed_path_prefixes,
		       integration.owner_kind, integration.daily_request_limit, binding.daily_request_limit, account.plan,
		       integration.rate_per_second, integration.burst, integration.max_in_flight, integration.request_timeout_ms,
		       integration.max_retries, integration.response_cache_ttl_seconds,
		       integration.circuit_breaker_failure_threshold, integration.circuit_breaker_open_seconds,
		       integration.retry_budget_per_minute,
		       COALESCE(integration.ai_provider, ''), integration.ai_daily_token_limit,
		       integration.ai_daily_cost_limit_millicents, integration.ai_monthly_cost_limit_millicents,
		       binding.ai_daily_token_limit, integration.ai_request_log_enabled,
		       binding.ai_requests_per_minute::bigint, binding.ai_tokens_per_minute,
		       binding.ai_allowed_models, binding.ai_max_output_tokens::bigint
		  FROM outbound_app_bindings binding
		  JOIN outbound_integrations integration ON integration.id = binding.integration_id
		  JOIN accounts account ON account.id = integration.account_id
		  LEFT JOIN outbound_integration_credentials credential
		    ON credential.integration_id = integration.id AND credential.account_id = integration.account_id
		 WHERE binding.account_id = $1 AND binding.app_id = $2 AND binding.integration_id = $3
		   AND integration.account_id = $1
		   AND integration.provider_auth_mode = 'managed' AND integration.enabled
		   AND cardinality(integration.allowed_methods) > 0
		   AND cardinality(integration.allowed_path_prefixes) > 0`, account, app, integration))
}

func (s *PgStore) UnbindOutboundIntegration(ctx context.Context, accountID, appID, integrationID string) error {
	_, err := s.pool.Exec(ctx, `
		DELETE FROM outbound_app_bindings
		 WHERE account_id = $1 AND app_id = $2 AND integration_id = $3`,
		mustPgUUID(accountID), mustPgUUID(appID), mustPgUUID(integrationID))
	return mapErr(err)
}

func (s *PgStore) UpdateOutboundBindingPolicy(ctx context.Context, accountID, appID, integrationID string, methods, paths []string) error {
	account, app, integration := mustPgUUID(accountID), mustPgUUID(appID), mustPgUUID(integrationID)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return mapErr(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var ceilingMethods, ceilingPaths []string
	err = tx.QueryRow(ctx, `
		SELECT integration.allowed_methods, integration.allowed_path_prefixes
		  FROM outbound_app_bindings binding
		  JOIN outbound_integrations integration ON integration.id = binding.integration_id
		  JOIN apps app ON app.id = binding.app_id
		 WHERE binding.account_id = $1 AND binding.app_id = $2 AND binding.integration_id = $3
		   AND integration.account_id = $1 AND integration.enabled
		   AND integration.provider_auth_mode = 'managed'
		   AND app.account_id = $1 AND app.status <> 'deleted'
		 FOR UPDATE OF binding, integration`, account, app, integration).Scan(&ceilingMethods, &ceilingPaths)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return mapErr(err)
	}
	if err := routepolicy.ValidateSubset(
		routepolicy.Policy{AllowedMethods: ceilingMethods, AllowedPathPrefixes: ceilingPaths},
		routepolicy.Policy{AllowedMethods: methods, AllowedPathPrefixes: paths}); err != nil {
		return ErrInvalidArgument
	}
	_, err = tx.Exec(ctx, `
		UPDATE outbound_app_bindings SET allowed_methods = $4, allowed_path_prefixes = $5
		 WHERE account_id = $1 AND app_id = $2 AND integration_id = $3`,
		account, app, integration, methods, paths)
	if err != nil {
		return mapErr(err)
	}
	return mapErr(tx.Commit(ctx))
}

func (s *PgStore) SetOutboundBindingDailyRequestLimit(ctx context.Context, accountID, appID, integrationID string, limit *int64) error {
	account, app, integration := mustPgUUID(accountID), mustPgUUID(appID), mustPgUUID(integrationID)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return mapErr(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var plan string
	err = tx.QueryRow(ctx, `
		SELECT account.plan
		  FROM outbound_app_bindings binding
		  JOIN outbound_integrations integration ON integration.id = binding.integration_id
		  JOIN accounts account ON account.id = binding.account_id
		  JOIN apps app ON app.id = binding.app_id
		 WHERE binding.account_id = $1 AND binding.app_id = $2 AND binding.integration_id = $3
		   AND integration.account_id = $1 AND integration.provider_auth_mode = 'managed'
		   AND integration.enabled AND app.account_id = $1 AND app.status <> 'deleted'
		 FOR SHARE OF account FOR UPDATE OF binding`, account, app, integration).Scan(&plan)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return mapErr(err)
	}
	if limit != nil {
		maximum, ok := api.OutboundRequestsPerDayMaxForPlan(api.Plan(plan))
		if !ok || *limit < 1 || *limit > maximum {
			return ErrInvalidArgument
		}
	}
	if _, err := tx.Exec(ctx, `
		UPDATE outbound_app_bindings SET daily_request_limit = $4
		 WHERE account_id = $1 AND app_id = $2 AND integration_id = $3`, account, app, integration, limit); err != nil {
		return mapErr(err)
	}
	return mapErr(tx.Commit(ctx))
}

func (s *PgStore) GetOutboundBindingUsage(ctx context.Context, accountID, appID, integrationID string) (OutboundBindingUsage, error) {
	var usage OutboundBindingUsage
	var dailyRequestLimit int64
	var plan string
	var onAllowance bool
	var allowanceCount int64
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(binding.daily_request_limit, 0),
		       CASE WHEN counter.daily_usage_date = (now() AT TIME ZONE 'UTC')::date
		            THEN counter.daily_request_count ELSE 0 END,
		       to_char((now() AT TIME ZONE 'UTC')::date, 'YYYY-MM-DD'),
		       ((date_trunc('day', now() AT TIME ZONE 'UTC') + interval '1 day') AT TIME ZONE 'UTC'),
		       account.plan, integration.owner_kind = 'customer' AND integration.ai_provider IS NOT NULL,
		       COALESCE(allowance.request_count, 0)
		  FROM outbound_app_bindings binding
		  JOIN outbound_integrations integration ON integration.id = binding.integration_id
		  JOIN accounts account ON account.id = binding.account_id
		  JOIN apps app ON app.id = binding.app_id
		  LEFT JOIN outbound_app_binding_usage counter
		    ON counter.integration_id = binding.integration_id AND counter.app_id = binding.app_id
		  LEFT JOIN outbound_ai_agent_allowance_usage allowance
		    ON allowance.account_id = account.id AND allowance.usage_date = (now() AT TIME ZONE 'UTC')::date
		 WHERE binding.account_id = $1 AND binding.app_id = $2 AND binding.integration_id = $3
		   AND integration.account_id = $1 AND integration.provider_auth_mode = 'managed'
		   AND app.account_id = $1 AND app.status <> 'deleted'`,
		mustPgUUID(accountID), mustPgUUID(appID), mustPgUUID(integrationID)).
		Scan(&dailyRequestLimit, &usage.DailyRequestCount, &usage.UsageDate, &usage.ResetsAt, &plan, &onAllowance, &allowanceCount)
	if errors.Is(err, pgx.ErrNoRows) {
		return OutboundBindingUsage{}, ErrNotFound
	}
	if err != nil {
		return OutboundBindingUsage{}, mapErr(err)
	}
	usage.DailyRequestLimit = effectiveOutboundDailyRequestLimit(pgtype.Int8{Int64: dailyRequestLimit, Valid: dailyRequestLimit > 0}, plan)
	if onAllowance {
		usage.DailyRequestCount, usage.DailyRequestLimit = outboundAIAgentUsage(api.Plan(plan), usage.DailyRequestCount, usage.DailyRequestLimit, allowanceCount)
	}
	return usage, nil
}

func (s *PgStore) SetOutboundCredential(ctx context.Context, accountID, integrationID string, sealed []byte) error {
	return s.writeOutboundCredential(ctx, accountID, integrationID, sealed, false)
}

func (s *PgStore) CreateOutboundCredential(ctx context.Context, accountID, integrationID string, sealed []byte) error {
	return s.writeOutboundCredential(ctx, accountID, integrationID, sealed, true)
}

func (s *PgStore) writeOutboundCredential(ctx context.Context, accountID, integrationID string, sealed []byte, createOnly bool) error {
	if len(sealed) == 0 {
		return ErrNotFound
	}
	// Check eligibility and perform the conditional write in one statement.
	// The unique index arbitrates concurrent installations, even when both
	// callers saw the integration without a credential.
	var eligible, written bool
	err := s.pool.QueryRow(ctx, `
		WITH eligible AS (
			SELECT integration.id, integration.account_id
			  FROM outbound_integrations integration
			 WHERE integration.id = $2 AND integration.account_id = $1
			   AND integration.enabled AND integration.provider_auth_mode = 'managed'
			   AND integration.credential_source = 'customer_sealed'
			 FOR UPDATE OF integration
		), saved AS (
			INSERT INTO outbound_integration_credentials (integration_id, account_id, authorization_sealed)
			SELECT eligible.id, eligible.account_id, $3 FROM eligible
			ON CONFLICT (integration_id) DO UPDATE SET
			    authorization_sealed = EXCLUDED.authorization_sealed, updated_at = now()
			WHERE NOT $4::boolean AND outbound_integration_credentials.account_id = EXCLUDED.account_id
			RETURNING integration_id
		)
		SELECT EXISTS(SELECT FROM eligible), EXISTS(SELECT FROM saved)`,
		mustPgUUID(accountID), mustPgUUID(integrationID), sealed, createOnly).Scan(&eligible, &written)
	if err != nil {
		return mapErr(err)
	}
	if !eligible {
		return ErrNotFound
	}
	if !written {
		if createOnly {
			return ErrConflict
		}
		return ErrNotFound
	}
	return nil
}

func (s *PgStore) DeleteOutboundCredential(ctx context.Context, accountID, integrationID string) error {
	account, integration := mustPgUUID(accountID), mustPgUUID(integrationID)
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return mapErr(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var lockedIntegration pgtype.UUID
	err = tx.QueryRow(ctx, `
		SELECT id FROM outbound_integrations
		 WHERE id = $2 AND account_id = $1 AND provider_auth_mode = 'managed'
		   AND credential_source = 'customer_sealed'
		 FOR UPDATE`, account, integration).Scan(&lockedIntegration)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return mapErr(err)
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM outbound_integration_credentials
		 WHERE account_id = $1 AND integration_id = $2`, account, integration); err != nil {
		return mapErr(err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE outbound_integrations
		   SET runs_enabled = false, updated_at = now()
		 WHERE account_id = $1 AND id = $2`, account, integration); err != nil {
		return mapErr(err)
	}
	return mapErr(tx.Commit(ctx))
}
