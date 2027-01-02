package state

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
)

var _ OutboundAIStore = (*PgStore)(nil)

// outboundAIUsageItemsMax bounds one day's rollup read. outboundd caps
// distinct models per day, and callers are bound apps plus "runs".
const outboundAIUsageItemsMax = 5000

// SetOutboundAIPolicy replaces a customer integration's AI gateway settings
// (ADR-988, ADR-990). Bumping updated_at gives outboundd a new policy
// revision.
func (s *PgStore) SetOutboundAIPolicy(ctx context.Context, accountID, integrationID string, policy OutboundAIPolicy) error {
	if !policy.valid() {
		return ErrInvalidArgument
	}
	var judge *pgtype.UUID
	if policy.OnlineEvalPercent != nil {
		// ADR 20261021171712: the judge is one of the account's enabled AI
		// integrations, as for evaluations (ADR-1431).
		if _, err := uuid.Parse(policy.OnlineEvalJudgeIntegrationID); err != nil {
			return ErrInvalidArgument
		}
		id := mustPgUUID(policy.OnlineEvalJudgeIntegrationID)
		var exists bool
		if err := s.pool.QueryRow(ctx, `
			SELECT EXISTS (SELECT 1 FROM outbound_integrations integration
			                WHERE integration.account_id = $1 AND integration.id = $2 AND integration.enabled
			                  AND integration.ai_provider IS NOT NULL AND integration.owner_kind = 'customer')`,
			mustPgUUID(accountID), id).Scan(&exists); err != nil {
			return mapErr(err)
		}
		if !exists {
			return ErrInvalidArgument
		}
		judge = &id
	}
	semantic, err := s.checkOutboundAISemanticCache(ctx, accountID, integrationID, policy)
	if err != nil {
		return err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return mapErr(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if policy.Provider != "" {
		if err := checkOutboundAIAgentConversion(ctx, tx, accountID, integrationID); err != nil {
			return err
		}
	}
	command, err := tx.Exec(ctx, `
		UPDATE outbound_integrations
		   SET ai_provider = NULLIF($3, ''), ai_daily_token_limit = $4,
		       ai_daily_cost_limit_millicents = $5, ai_monthly_cost_limit_millicents = $6,
		       ai_request_log_enabled = $7, ai_user_daily_token_limit = $8,
		       ai_user_daily_cost_limit_millicents = $9, ai_request_log_content = $10, ai_log_export = $11,
		       ai_allow_unmetered = $12, ai_auto_prompt_cache = $13,
		       ai_trace_max_calls = $14, ai_trace_max_cost_millicents = $15, ai_trace_max_repeated_tool_calls = $16,
		       ai_online_eval_percent = $17, ai_online_eval_judge_integration_id = $18,
		       ai_online_eval_model = NULLIF($19, ''), ai_online_eval_rubric = NULLIF($20, ''), ai_quality_alerts = $21,
		       ai_semantic_cache = $22::jsonb,
		       -- A request that does not name them keeps the customer limits
		       -- (an older client); turning AI off clears them.
		       ai_customer_daily_token_limit = CASE WHEN $3 = '' THEN NULL WHEN $25 THEN ai_customer_daily_token_limit ELSE $23 END,
		       ai_customer_daily_cost_limit_millicents = CASE WHEN $3 = '' THEN NULL WHEN $25 THEN ai_customer_daily_cost_limit_millicents ELSE $24 END,
		       -- ADR-997: turning AI handling off also clears the content policy,
		       -- its moderation check (ADR-1340) and its response checks (ADR-1435).
		       ai_moderation_action = CASE WHEN $3 = '' THEN 'off' ELSE ai_moderation_action END,
		       ai_moderation_kind = CASE WHEN $3 = '' THEN NULL ELSE ai_moderation_kind END,
		       ai_moderation_integration_id = CASE WHEN $3 = '' THEN NULL ELSE ai_moderation_integration_id END,
		       ai_moderation_model = CASE WHEN $3 = '' THEN NULL ELSE ai_moderation_model END,
		       ai_moderation_categories = CASE WHEN $3 = '' THEN '{}'::text[] ELSE ai_moderation_categories END,
		       ai_content_email = CASE WHEN $3 = '' THEN 'off' ELSE ai_content_email END,
		       ai_content_payment_card = CASE WHEN $3 = '' THEN 'off' ELSE ai_content_payment_card END,
		       ai_content_iban = CASE WHEN $3 = '' THEN 'off' ELSE ai_content_iban END,
		       ai_content_secret = CASE WHEN $3 = '' THEN 'off' ELSE ai_content_secret END,
		       ai_content_blocked_terms = CASE WHEN $3 = '' THEN '{}'::text[] ELSE ai_content_blocked_terms END,
		       ai_response_email = CASE WHEN $3 = '' THEN 'off' ELSE ai_response_email END,
		       ai_response_payment_card = CASE WHEN $3 = '' THEN 'off' ELSE ai_response_payment_card END,
		       ai_response_iban = CASE WHEN $3 = '' THEN 'off' ELSE ai_response_iban END,
		       ai_response_secret = CASE WHEN $3 = '' THEN 'off' ELSE ai_response_secret END,
		       ai_response_blocked_terms = CASE WHEN $3 = '' THEN 'off' ELSE ai_response_blocked_terms END,
		       ai_response_moderation = CASE WHEN $3 = '' THEN 'off' ELSE ai_response_moderation END,
		       updated_at = now()
		 WHERE account_id = $1 AND id = $2 AND owner_kind = 'customer'
		   AND provider_auth_mode = 'managed' AND enabled
		   -- Gregale's own models only speak the OpenAI format.
		   AND (credential_source <> 'gregale' OR $3 = 'openai')`,
		mustPgUUID(accountID), mustPgUUID(integrationID), policy.Provider, policy.DailyTokenLimit,
		policy.DailyCostLimit, policy.MonthlyCostLimit, policy.RequestLogEnabled,
		policy.UserDailyTokenLimit, policy.UserDailyCostLimit, policy.RequestLogContent, policy.LogExport,
		policy.AllowUnmetered, policy.AutoPromptCache, policy.TraceMaxCalls, policy.TraceMaxCost, policy.TraceMaxRepeatedToolCalls,
		policy.OnlineEvalPercent, judge, policy.OnlineEvalModel, policy.OnlineEvalRubric, policy.QualityAlerts, semantic,
		policy.CustomerDailyTokenLimit, policy.CustomerDailyCostLimit, policy.KeepCustomerLimits)
	if err != nil {
		return mapErr(err)
	}
	if command.RowsAffected() != 1 {
		_ = tx.Rollback(ctx) // the lookup below takes its own connection
		return s.refusedOutboundAIUpdate(ctx, accountID, integrationID)
	}
	return mapErr(tx.Commit(ctx))
}

// checkOutboundAIAgentConversion holds an ordinary integration that becomes
// an AI one to the rules of a new AI integration. The account lock is the one
// CreateOutboundIntegration takes, so the two cannot pass each other.
func checkOutboundAIAgentConversion(ctx context.Context, tx pgx.Tx, accountID, integrationID string) error {
	account, integration := mustPgUUID(accountID), mustPgUUID(integrationID)
	var plan string
	if err := tx.QueryRow(ctx, `SELECT plan FROM accounts WHERE id = $1`, account).Scan(&plan); err != nil {
		return mapErr(err)
	}
	if _, ok := api.OutboundAIAgentAllowanceForPlan(api.Plan(plan)); !ok {
		return nil
	}
	if err := tx.QueryRow(ctx, `SELECT plan FROM accounts WHERE id = $1 FOR UPDATE`, account).Scan(&plan); err != nil {
		return mapErr(err)
	}
	var origin string
	var isAI bool
	var others int
	if err := tx.QueryRow(ctx, `
		SELECT integration.origin, integration.ai_provider IS NOT NULL,
		       (SELECT count(*) FROM outbound_integrations other
		         WHERE other.account_id = $1 AND other.id <> $2 AND other.owner_kind = 'customer'
		           AND other.enabled AND other.ai_provider IS NOT NULL)
		  FROM outbound_integrations integration
		 WHERE integration.account_id = $1 AND integration.id = $2 AND integration.owner_kind = 'customer'`,
		account, integration).Scan(&origin, &isAI, &others); err != nil {
		return mapErr(err)
	}
	if isAI {
		return nil
	}
	return outboundAIAgentConversion(api.Plan(plan), origin, others)
}

// refusedOutboundAIUpdate tells an integration that refused the values from
// one that is not there.
func (s *PgStore) refusedOutboundAIUpdate(ctx context.Context, accountID, integrationID string) error {
	var exists bool
	if err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM outbound_integrations
		                WHERE account_id = $1 AND id = $2 AND owner_kind = 'customer'
		                  AND provider_auth_mode = 'managed' AND enabled)`,
		mustPgUUID(accountID), mustPgUUID(integrationID)).Scan(&exists); err != nil {
		return mapErr(err)
	}
	if exists {
		return ErrInvalidArgument
	}
	return ErrNotFound
}

// checkOutboundAISemanticCache returns the stored JSON of the policy's
// semantic cache (nil when off) after checking that the integration has the
// response cache on and that the embedding integration is one of the
// account's enabled OpenAI or Gemini integrations (ADR 20261112194947).
func (s *PgStore) checkOutboundAISemanticCache(ctx context.Context, accountID, integrationID string, policy OutboundAIPolicy) ([]byte, error) {
	semantic := policy.semanticCache()
	if semantic == nil {
		return nil, nil
	}
	if _, err := uuid.Parse(semantic.EmbeddingIntegrationID); err != nil {
		return nil, ErrInvalidArgument
	}
	var ok bool
	if err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM outbound_integrations integration
		                WHERE integration.account_id = $1 AND integration.id = $2 AND integration.response_cache_ttl_seconds > 0)
		   AND EXISTS (SELECT 1 FROM outbound_integrations embedding
		                WHERE embedding.account_id = $1 AND embedding.id = $3 AND embedding.enabled
		                  AND embedding.owner_kind = 'customer' AND embedding.provider_auth_mode = 'managed'
		                  AND embedding.ai_provider = ANY($4::text[]))`,
		mustPgUUID(accountID), mustPgUUID(integrationID), mustPgUUID(semantic.EmbeddingIntegrationID),
		api.OutboundAISemanticCacheEmbeddingProviders).Scan(&ok); err != nil {
		return nil, mapErr(err)
	}
	if !ok {
		return nil, ErrInvalidArgument
	}
	encoded, err := json.Marshal(semantic)
	if err != nil {
		return nil, err
	}
	return encoded, nil
}

// GetOutboundAIUsage reads one UTC day of the rollups outboundd writes, plus
// the settled cost of that day's calendar month through the day.
// usageDate is YYYY-MM-DD inside the retention window; empty means today.
func (s *PgStore) GetOutboundAIUsage(ctx context.Context, accountID, integrationID, usageDate string) (OutboundAIUsage, error) {
	now := time.Now().UTC()
	if usageDate == "" {
		usageDate = now.Format("2006-01-02")
	}
	day, ok := validOutboundAIUsageDate(usageDate, now)
	if !ok {
		return OutboundAIUsage{}, ErrInvalidArgument
	}
	usage := OutboundAIUsage{UsageDate: usageDate, Month: day.Format("2006-01"), ResetsAt: day.AddDate(0, 0, 1), Items: make([]OutboundAIUsageItem, 0)}
	var dailyTokenLimit, dailyCostLimit, monthlyCostLimit pgtype.Int8
	var liveTokenCount int64
	var isToday bool
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(integration.ai_provider, ''), integration.ai_daily_token_limit,
		       integration.ai_daily_cost_limit_millicents, integration.ai_monthly_cost_limit_millicents,
		       CASE WHEN admission.daily_usage_date = $3::date THEN admission.daily_ai_token_count ELSE 0 END,
		       (now() AT TIME ZONE 'UTC')::date = $3::date,
		       COALESCE((SELECT sum(rollup.cost_millicents) FROM outbound_ai_usage_daily rollup
		                  WHERE rollup.integration_id = integration.id
		                    AND rollup.usage_date BETWEEN date_trunc('month', $3::date)::date AND $3::date), 0)
		  FROM outbound_integrations integration
		  LEFT JOIN outbound_admission_state admission ON admission.integration_id = integration.id
		 WHERE integration.account_id = $1 AND integration.id = $2
		   AND integration.provider_auth_mode = 'managed'`,
		mustPgUUID(accountID), mustPgUUID(integrationID), usageDate).
		Scan(&usage.AIProvider, &dailyTokenLimit, &dailyCostLimit, &monthlyCostLimit, &liveTokenCount, &isToday, &usage.MonthlyCostMillicents)
	if errors.Is(err, pgx.ErrNoRows) {
		return OutboundAIUsage{}, ErrNotFound
	}
	if err != nil {
		return OutboundAIUsage{}, mapErr(err)
	}
	usage.DailyTokenLimit = outboundAITokenLimit(dailyTokenLimit)
	usage.DailyCostLimit = outboundAITokenLimit(dailyCostLimit)
	usage.MonthlyCostLimit = outboundAITokenLimit(monthlyCostLimit)
	rows, err := s.pool.Query(ctx, `
		SELECT caller, model, requests, error_requests, usage_unknown_requests,
		       input_tokens, cached_input_tokens, cache_write_tokens, output_tokens, cost_millicents,
		       images, audio_seconds, characters, video_seconds, web_searches, file_searches, code_session_gb,
		       cached_requests, cache_saved_millicents, prompt_cache_saved_millicents, input_audio_tokens, output_audio_tokens,
		       truncated_requests, refused_requests, empty_requests, invalid_json_requests, tool_error_requests,
		       good_feedback, bad_feedback, evaluated_requests, evaluation_score_sum, evaluation_errors, free_requests
		  FROM outbound_ai_usage_daily
		 WHERE integration_id = $1 AND usage_date = $2::date
		 ORDER BY caller, model
		 LIMIT $3`, mustPgUUID(integrationID), usageDate, outboundAIUsageItemsMax)
	if err != nil {
		return OutboundAIUsage{}, mapErr(err)
	}
	defer rows.Close()
	var rollupTokens int64
	for rows.Next() {
		var item OutboundAIUsageItem
		if err := rows.Scan(&item.Caller, &item.Model, &item.Requests, &item.ErrorRequests, &item.UsageUnknownRequests,
			&item.InputTokens, &item.CachedInputTokens, &item.CacheWriteTokens, &item.OutputTokens, &item.CostMillicents,
			&item.Images, &item.AudioSeconds, &item.Characters, &item.VideoSeconds, &item.WebSearches, &item.FileSearches,
			&item.CodeSessionGB, &item.CachedRequests, &item.CacheSavedMillicents, &item.PromptCacheSavedMillicents,
			&item.InputAudioTokens, &item.OutputAudioTokens, &item.TruncatedRequests, &item.RefusedRequests, &item.EmptyRequests,
			&item.InvalidJSONRequests, &item.ToolErrorRequests, &item.GoodFeedback, &item.BadFeedback, &item.EvaluatedRequests,
			&item.EvaluationScoreSum, &item.EvaluationErrors, &item.FreeRequests); err != nil {
			return OutboundAIUsage{}, mapErr(err)
		}
		rollupTokens += item.InputTokens + item.OutputTokens
		usage.DailyCostMillicents += item.CostMillicents
		usage.Items = append(usage.Items, item)
	}
	if err := rows.Err(); err != nil {
		return OutboundAIUsage{}, mapErr(err)
	}
	usage.DailyTokenCount = rollupTokens
	if isToday {
		usage.DailyTokenCount = liveTokenCount
	}
	if err := s.addOutboundAIUsageEstimates(ctx, integrationID, usageDate, usage.Items); err != nil {
		return OutboundAIUsage{}, err
	}
	return usage, nil
}

// addOutboundAIUsageEstimates fills the items' estimated calls by reason.
func (s *PgStore) addOutboundAIUsageEstimates(ctx context.Context, integrationID, usageDate string, items []OutboundAIUsageItem) error {
	byKey := make(map[[2]string]*OutboundAIUsageItem, len(items))
	for i := range items {
		byKey[[2]string{items[i].Caller, items[i].Model}] = &items[i]
	}
	rows, err := s.pool.Query(ctx, `
		SELECT caller, model, reason, requests, cost_millicents
		  FROM outbound_ai_usage_estimates_daily
		 WHERE integration_id = $1 AND usage_date = $2::date
		 ORDER BY caller, model, array_position($3::text[], reason)`, mustPgUUID(integrationID), usageDate, api.OutboundAIEstimates)
	if err != nil {
		return mapErr(err)
	}
	defer rows.Close()
	for rows.Next() {
		var key [2]string
		var estimate api.OutboundAIUsageEstimate
		if err := rows.Scan(&key[0], &key[1], &estimate.Reason, &estimate.Requests, &estimate.CostMillicents); err != nil {
			return mapErr(err)
		}
		if item := byKey[key]; item != nil {
			item.Estimates = append(item.Estimates, estimate)
		}
	}
	return mapErr(rows.Err())
}

// SetOutboundBindingAITokenLimit sets or clears one app's daily AI token
// limit on its binding (ADR-990).
func (s *PgStore) SetOutboundBindingAITokenLimit(ctx context.Context, accountID, appID, integrationID string, limit *int64) error {
	if limit != nil && (*limit < 1 || *limit > api.MaxOutboundAITokensPerDay) {
		return ErrInvalidArgument
	}
	command, err := s.pool.Exec(ctx, `
		UPDATE outbound_app_bindings binding
		   SET ai_daily_token_limit = $4
		  FROM outbound_integrations integration
		 WHERE binding.account_id = $1 AND binding.app_id = $2 AND binding.integration_id = $3
		   AND integration.id = binding.integration_id AND integration.account_id = $1
		   AND integration.ai_provider IS NOT NULL`,
		mustPgUUID(accountID), mustPgUUID(appID), mustPgUUID(integrationID), limit)
	if err != nil {
		return mapErr(err)
	}
	if command.RowsAffected() != 1 {
		return ErrNotFound
	}
	return nil
}

// GetOutboundAIPrices returns the price list currently in effect.
func (s *PgStore) GetOutboundAIPrices(ctx context.Context, accountID, integrationID string) (OutboundAIPriceList, error) {
	var exists bool
	if err := s.pool.QueryRow(ctx, `
		SELECT true FROM outbound_integrations
		 WHERE account_id = $1 AND id = $2 AND provider_auth_mode = 'managed'`,
		mustPgUUID(accountID), mustPgUUID(integrationID)).Scan(&exists); errors.Is(err, pgx.ErrNoRows) {
		return OutboundAIPriceList{}, ErrNotFound
	} else if err != nil {
		return OutboundAIPriceList{}, mapErr(err)
	}
	list := OutboundAIPriceList{Entries: make([]api.OutboundAIPriceEntry, 0)}
	var listID pgtype.UUID
	var effectiveFrom time.Time
	err := s.pool.QueryRow(ctx, `
		SELECT id, effective_from FROM outbound_ai_price_lists
		 WHERE integration_id = $1 AND effective_from <= now()
		 ORDER BY effective_from DESC, created_at DESC
		 LIMIT 1`, mustPgUUID(integrationID)).Scan(&listID, &effectiveFrom)
	if errors.Is(err, pgx.ErrNoRows) {
		return list, nil
	}
	if err != nil {
		return OutboundAIPriceList{}, mapErr(err)
	}
	list.EffectiveFrom = &effectiveFrom
	rows, err := s.pool.Query(ctx, `
		SELECT model_prefix, input_millicents_per_mtok, cached_input_millicents_per_mtok,
		       cache_write_millicents_per_mtok, output_millicents_per_mtok,
		       input_image_millicents_per_mtok, output_image_millicents_per_mtok, millicents_per_image,
		       millicents_per_audio_minute, millicents_per_million_characters, millicents_per_video_second,
		       millicents_per_web_search, millicents_per_file_search, millicents_per_code_session_gb,
		       input_audio_millicents_per_mtok, cached_input_audio_millicents_per_mtok, output_audio_millicents_per_mtok,
		       cache_write_1h_millicents_per_mtok, long_context_above_input_tokens, long_context_input_percent,
		       long_context_output_percent
		  FROM outbound_ai_price_entries WHERE price_list_id = $1
		 ORDER BY model_prefix`, listID)
	if err != nil {
		return OutboundAIPriceList{}, mapErr(err)
	}
	defer rows.Close()
	for rows.Next() {
		var entry api.OutboundAIPriceEntry
		var above, inputPercent, outputPercent *int64
		if err := rows.Scan(&entry.ModelPrefix, &entry.InputMillicentsPerMTok, &entry.CachedInputMillicentsPerMTok,
			&entry.CacheWriteMillicentsPerMTok, &entry.OutputMillicentsPerMTok, &entry.InputImageMillicentsPerMTok,
			&entry.OutputImageMillicentsPerMTok, &entry.MillicentsPerImage, &entry.MillicentsPerAudioMinute,
			&entry.MillicentsPerMillionCharacters, &entry.MillicentsPerVideoSecond, &entry.MillicentsPerWebSearch,
			&entry.MillicentsPerFileSearch, &entry.MillicentsPerCodeSessionGB, &entry.InputAudioMillicentsPerMTok,
			&entry.CachedInputAudioMillicentsPerMTok, &entry.OutputAudioMillicentsPerMTok, &entry.CacheWrite1hMillicentsPerMTok,
			&above, &inputPercent, &outputPercent); err != nil {
			return OutboundAIPriceList{}, mapErr(err)
		}
		entry.LongContext = api.OutboundAILongContextFromColumns(above, inputPercent, outputPercent)
		list.Entries = append(list.Entries, entry)
	}
	return list, mapErr(rows.Err())
}

// SetOutboundAIPrices writes a new, immutable price list effective now.
// Earlier lists stay so past rollups keep the prices they were charged.
func (s *PgStore) SetOutboundAIPrices(ctx context.Context, accountID, integrationID string, entries []api.OutboundAIPriceEntry) error {
	if !api.ValidOutboundAIPriceEntries(entries) {
		return ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return mapErr(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var locked pgtype.UUID
	if err := tx.QueryRow(ctx, `
		SELECT id FROM outbound_integrations
		 WHERE account_id = $1 AND id = $2 AND owner_kind = 'customer' AND provider_auth_mode = 'managed'
		 FOR UPDATE`, mustPgUUID(accountID), mustPgUUID(integrationID)).Scan(&locked); errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	} else if err != nil {
		return mapErr(err)
	}
	listID := uuid.New()
	if _, err := tx.Exec(ctx, `INSERT INTO outbound_ai_price_lists (id, integration_id) VALUES ($1, $2)`,
		listID, mustPgUUID(integrationID)); err != nil {
		return mapErr(err)
	}
	for _, entry := range entries {
		above, inputPercent, outputPercent := entry.LongContext.Columns()
		if _, err := tx.Exec(ctx, `
			INSERT INTO outbound_ai_price_entries
			    (price_list_id, model_prefix, input_millicents_per_mtok, cached_input_millicents_per_mtok,
			     cache_write_millicents_per_mtok, output_millicents_per_mtok, input_image_millicents_per_mtok,
			     output_image_millicents_per_mtok, millicents_per_image, millicents_per_audio_minute,
			     millicents_per_million_characters, millicents_per_video_second, millicents_per_web_search,
			     millicents_per_file_search, millicents_per_code_session_gb, input_audio_millicents_per_mtok,
			     cached_input_audio_millicents_per_mtok, output_audio_millicents_per_mtok,
			     cache_write_1h_millicents_per_mtok, long_context_above_input_tokens, long_context_input_percent,
			     long_context_output_percent)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22)`,
			listID, entry.ModelPrefix, entry.InputMillicentsPerMTok,
			entry.CachedInputMillicentsPerMTok, entry.CacheWriteMillicentsPerMTok, entry.OutputMillicentsPerMTok,
			entry.InputImageMillicentsPerMTok, entry.OutputImageMillicentsPerMTok, entry.MillicentsPerImage,
			entry.MillicentsPerAudioMinute, entry.MillicentsPerMillionCharacters, entry.MillicentsPerVideoSecond,
			entry.MillicentsPerWebSearch, entry.MillicentsPerFileSearch, entry.MillicentsPerCodeSessionGB,
			entry.InputAudioMillicentsPerMTok, entry.CachedInputAudioMillicentsPerMTok, entry.OutputAudioMillicentsPerMTok,
			entry.CacheWrite1hMillicentsPerMTok, above, inputPercent, outputPercent); err != nil {
			return mapErr(err)
		}
	}
	return mapErr(tx.Commit(ctx))
}

var _ OutboundAIContentPolicyStore = (*PgStore)(nil)

// SetOutboundAIContentPolicy replaces a customer AI integration's content
// guardrails (ADR-997), moderation check (ADR-1340) and response checks
// (ADR-1435). An active policy needs an AI provider, and a moderation check
// that requests or responses use names one of the account's own enabled
// customer AI integrations: the customer's own OpenAI one for
// openai_moderation, which Gregale's models do not serve. Bumping
// updated_at gives outboundd a new policy revision.
func (s *PgStore) SetOutboundAIContentPolicy(ctx context.Context, accountID, integrationID string, policy api.OutboundAIContentPolicy) error {
	if !policy.Valid() {
		return ErrInvalidArgument
	}
	policy = policy.Normalized()
	var hasProvider bool
	err := s.pool.QueryRow(ctx, `
		UPDATE outbound_integrations
		   SET ai_content_email = $3, ai_content_payment_card = $4, ai_content_iban = $5, ai_content_secret = $6,
		       ai_content_blocked_terms = $7, ai_moderation_action = $9, ai_moderation_kind = NULLIF($10, ''),
		       ai_moderation_integration_id = $11, ai_moderation_model = NULLIF($12, ''),
		       ai_moderation_categories = $13, ai_moderation_on_error = $14, ai_response_email = $15,
		       ai_response_payment_card = $16, ai_response_iban = $17, ai_response_secret = $18,
		       ai_response_blocked_terms = $19, ai_response_moderation = $20, updated_at = now()
		 WHERE account_id = $1 AND id = $2 AND owner_kind = 'customer' AND provider_auth_mode = 'managed' AND enabled
		   AND (ai_provider IS NOT NULL OR NOT $8)
		   AND (($9 = 'off' AND $20 = 'off') OR EXISTS (
		        SELECT 1 FROM outbound_integrations moderator
		         WHERE moderator.id = $11 AND moderator.account_id = $1 AND moderator.owner_kind = 'customer'
		           AND moderator.provider_auth_mode = 'managed' AND moderator.enabled AND moderator.ai_provider IS NOT NULL
		           AND ($10 <> 'openai_moderation' OR (moderator.ai_provider = 'openai' AND moderator.credential_source <> 'gregale'))))
		RETURNING ai_provider IS NOT NULL`,
		mustPgUUID(accountID), mustPgUUID(integrationID), policy.Email, policy.PaymentCard, policy.IBAN, policy.Secret,
		policy.BlockedTerms, policy.Active() || policy.Moderation.Active() || policy.Response.Active(), policy.Moderation.Action,
		policy.Moderation.Kind, mustPgUUID(policy.Moderation.IntegrationID), policy.Moderation.Model, policy.Moderation.Categories,
		policy.Moderation.OnError, policy.Response.Email, policy.Response.PaymentCard, policy.Response.IBAN, policy.Response.Secret,
		policy.Response.BlockedTerms, policy.Response.Moderation).Scan(&hasProvider)
	if errors.Is(err, pgx.ErrNoRows) {
		return s.refusedOutboundAIUpdate(ctx, accountID, integrationID)
	}
	return mapErr(err)
}
