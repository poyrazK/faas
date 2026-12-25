-- name: LockAccount :one
SELECT id FROM accounts WHERE id = @account_id FOR NO KEY UPDATE;

-- name: CountEndpoints :one
SELECT count(*) FROM gpu_endpoints WHERE account_id = @account_id AND state <> 'deleted';

-- name: InsertEndpoint :one
INSERT INTO gpu_endpoints (id, account_id, name, region, gpu_class, image, port, health_path, max_workers,
    idle_timeout_seconds, request_timeout_seconds, monthly_spend_cap_millicents, secrets_sealed, secret_names, provider_rate_millicents, backend_id, backend_fingerprint,
    next_attempt_at, usage_through, created_at, updated_at)
VALUES (@id, @account_id, @name, @region, @gpu_class, @image, @port, @health_path, @max_workers,
    @idle_timeout_seconds, @request_timeout_seconds, @monthly_spend_cap_millicents, @secrets_sealed, @secret_names, @provider_rate_millicents, @backend_id, @backend_fingerprint,
    @now::timestamptz, @now::timestamptz, @now::timestamptz, @now::timestamptz)
RETURNING *;

-- name: GetEndpoint :one
SELECT * FROM gpu_endpoints WHERE account_id = @account_id AND id = @id AND state <> 'deleted';

-- name: GetEndpointByName :one
SELECT * FROM gpu_endpoints WHERE account_id = @account_id AND name = @name AND state <> 'deleted';

-- name: ListEndpoints :many
SELECT * FROM gpu_endpoints WHERE account_id = @account_id AND state <> 'deleted' ORDER BY name;

-- name: SetDesired :one
-- A raised cap lifts a spend_cap suspension; the next pass checks usage again
-- before it starts anything.
UPDATE gpu_endpoints SET
    image = @image, port = @port, health_path = @health_path, max_workers = @max_workers,
    idle_timeout_seconds = @idle_timeout_seconds, request_timeout_seconds = @request_timeout_seconds,
    suspended = CASE WHEN suspended = 'spend_cap' AND @monthly_spend_cap_millicents > monthly_spend_cap_millicents THEN '' ELSE suspended END,
    suspended_at = CASE WHEN suspended = 'spend_cap' AND @monthly_spend_cap_millicents > monthly_spend_cap_millicents THEN NULL ELSE suspended_at END,
    monthly_spend_cap_millicents = @monthly_spend_cap_millicents,
    secrets_sealed = CASE WHEN @replace_secrets::boolean THEN @secrets_sealed ELSE secrets_sealed END,
    secret_names = CASE WHEN @replace_secrets::boolean THEN @secret_names ELSE secret_names END,
    desired_generation = desired_generation + 1,
    state = CASE WHEN provider_resource_id = '' THEN 'provisioning' ELSE 'updating' END,
    last_error_code = '', attempts = 0, next_attempt_at = @now::timestamptz, updated_at = @now::timestamptz
WHERE account_id = @account_id AND id = @id AND state NOT IN ('deleting', 'deleted')
  AND desired_generation = @expected_generation
RETURNING *;

-- name: RequestDelete :one
UPDATE gpu_endpoints SET state = 'deleting',
    attempts = CASE WHEN state = 'deleting' THEN attempts ELSE 0 END,
    next_attempt_at = CASE WHEN state = 'deleting' THEN next_attempt_at ELSE @now::timestamptz END,
    updated_at = @now::timestamptz
WHERE account_id = @account_id AND id = @id AND state <> 'deleted'
RETURNING *;

-- name: DueEndpoints :many
SELECT id FROM gpu_endpoints
WHERE state <> 'deleted' AND next_attempt_at <= @now::timestamptz
  AND (lease_until IS NULL OR lease_until <= @now::timestamptz)
ORDER BY next_attempt_at LIMIT @batch;

-- name: ClaimEndpoint :one
UPDATE gpu_endpoints SET lease_token = @token::uuid, lease_until = @lease_until::timestamptz
WHERE id = @id AND state <> 'deleted' AND (lease_until IS NULL OR lease_until <= @now::timestamptz)
RETURNING *;

-- name: MarkProvisionStarted :execrows
UPDATE gpu_endpoints SET provision_started_at = @now::timestamptz
WHERE id = @id AND lease_token = @token::uuid AND lease_until > @now::timestamptz AND state <> 'deleting';

-- name: MarkComputeStopped :execrows
UPDATE gpu_endpoints SET compute_stopped_at = @now::timestamptz
WHERE id = @id AND lease_token = @token::uuid AND lease_until > @now::timestamptz AND state = 'deleting';

-- name: SetSuspended :one
UPDATE gpu_endpoints SET suspended = @suspended,
    suspended_at = CASE WHEN @suspended::text = '' THEN NULL ELSE @now::timestamptz END,
    desired_generation = desired_generation + 1,
    state = CASE WHEN provider_resource_id = '' THEN 'provisioning' ELSE 'updating' END, updated_at = @now::timestamptz
WHERE id = @id AND lease_token = @token::uuid AND lease_until > @now::timestamptz AND state <> 'deleting'
RETURNING *;

-- name: AdvanceUsage :execrows
UPDATE gpu_endpoints SET usage_through = GREATEST(usage_through, @through::timestamptz)
WHERE id = @id AND lease_token = @token::uuid AND lease_until > @now::timestamptz;

-- name: SetProviderRate :execrows
UPDATE gpu_endpoints SET provider_rate_millicents = @provider_rate_millicents
WHERE id = @id AND lease_token = @token::uuid AND lease_until > @now::timestamptz;

-- name: RaiseMonthCap :exec
INSERT INTO gpu_endpoint_months (endpoint_id, month, cap_millicents) VALUES (@endpoint_id, @month, @cap_millicents)
ON CONFLICT (endpoint_id, month) DO UPDATE
    SET cap_millicents = GREATEST(gpu_endpoint_months.cap_millicents, EXCLUDED.cap_millicents);

-- name: EnsureMonthCap :exec
-- Late usage of a past month must not raise that month's cap.
INSERT INTO gpu_endpoint_months (endpoint_id, month, cap_millicents) VALUES (@endpoint_id, @month, @cap_millicents)
ON CONFLICT (endpoint_id, month) DO NOTHING;

-- name: AccountStanding :one
SELECT status, deletion_requested_at FROM accounts WHERE id = @id;

-- name: BillableMonth :many
-- Deleted endpoints are included: their last hours are still owed.
SELECT e.id, e.name, e.gpu_class, e.region, sum(u.gpu_milliseconds)::bigint AS gpu_milliseconds,
       LEAST(sum(u.customer_cost_millicents), m.cap_millicents)::bigint AS charge_millicents
FROM gpu_endpoints e
JOIN gpu_endpoint_months m ON m.endpoint_id = e.id AND m.month = @month
JOIN gpu_endpoint_usage u ON u.endpoint_id = e.id AND u.hour >= @month AND u.hour < @next_month
WHERE e.account_id = @account_id
GROUP BY e.id, m.cap_millicents HAVING sum(u.gpu_milliseconds) > 0
ORDER BY e.name, e.id;

-- name: UpsertUsage :exec
INSERT INTO gpu_endpoint_usage (endpoint_id, hour, gpu_milliseconds, provider_rate_millicents, customer_rate_millicents)
VALUES (@endpoint_id, @hour, @gpu_milliseconds, @provider_rate_millicents, @customer_rate_millicents)
ON CONFLICT (endpoint_id, hour) DO UPDATE SET gpu_milliseconds = EXCLUDED.gpu_milliseconds;

-- name: CustomerCost :one
SELECT COALESCE(sum(customer_cost_millicents), 0)::bigint FROM gpu_endpoint_usage
WHERE endpoint_id = @endpoint_id AND hour >= @from_hour AND hour < @to_hour;

-- name: Commit :execrows
-- A customer change that arrived during the pass wins: its state and its
-- immediate next attempt stay.
UPDATE gpu_endpoints SET
    provider_resource_id = @provider_resource_id,
    provider_resource_ids = CASE
        WHEN @provider_resource_id = '' OR @provider_resource_id = ANY(provider_resource_ids) THEN provider_resource_ids
        ELSE array_append(provider_resource_ids, @provider_resource_id) END,
    observed_generation = LEAST(desired_generation, GREATEST(observed_generation, @observed_generation::bigint)),
    state = CASE
        WHEN state = 'deleting' THEN state
        WHEN desired_generation <> @desired_generation::bigint AND @provider_resource_id = '' THEN 'provisioning'
        WHEN desired_generation <> @desired_generation::bigint THEN 'updating'
        ELSE @state::text END,
    last_error_code = @last_error_code,
    attempts = CASE WHEN @last_error_code::text = '' THEN 0 ELSE attempts + 1 END,
    next_attempt_at = CASE
        WHEN desired_generation <> @desired_generation::bigint OR state = 'deleting' AND @state::text <> 'deleting' THEN @now::timestamptz
        ELSE sqlc.narg('next_attempt_at')::timestamptz END,
    verified_at = COALESCE(sqlc.narg('verified_at')::timestamptz, verified_at),
    lease_token = NULL, lease_until = NULL, updated_at = @now::timestamptz
WHERE id = @id AND lease_token = @token::uuid AND lease_until > @now::timestamptz;

-- name: FinishDelete :execrows
UPDATE gpu_endpoints SET state = 'deleted', deleted_at = @now::timestamptz, next_attempt_at = NULL, last_error_code = '',
    lease_token = NULL, lease_until = NULL, updated_at = @now::timestamptz
WHERE id = @id AND lease_token = @token::uuid AND lease_until > @now::timestamptz AND state = 'deleting';

-- name: InsertToken :one
-- One statement checks the owner, the limit and the name.
INSERT INTO gpu_endpoint_tokens (id, endpoint_id, name, token_hash, created_at)
SELECT @id, e.id, @name, @token_hash, @now::timestamptz FROM gpu_endpoints e
WHERE e.id = @endpoint_id AND e.account_id = @account_id AND e.state NOT IN ('deleting', 'deleted')
  AND (SELECT count(*) FROM gpu_endpoint_tokens t WHERE t.endpoint_id = e.id) < @token_limit::integer
RETURNING id;

-- name: ListTokens :many
SELECT t.id, t.name, t.created_at FROM gpu_endpoint_tokens t JOIN gpu_endpoints e ON e.id = t.endpoint_id
WHERE e.id = @endpoint_id AND e.account_id = @account_id ORDER BY t.name;

-- name: DeleteToken :execrows
DELETE FROM gpu_endpoint_tokens t USING gpu_endpoints e
WHERE e.id = t.endpoint_id AND e.id = @endpoint_id AND e.account_id = @account_id AND t.name = @name;

-- name: EndpointByToken :one
SELECT e.* FROM gpu_endpoints e JOIN gpu_endpoint_tokens t ON t.endpoint_id = e.id
WHERE e.id = @endpoint_id AND t.token_hash = ANY(@hashes::bytea[]) AND e.state <> 'deleted';

-- name: OwedMonths :many
-- Accounts whose capped total for the month is above what was delivered.
SELECT totals.account_id, totals.owed::bigint AS owed_millicents, COALESCE(c.delivered_millicents, 0)::bigint AS delivered_millicents
FROM (
    SELECT capped.account_id, sum(capped.charge) AS owed FROM (
        SELECT e.account_id, LEAST(sum(u.customer_cost_millicents), m.cap_millicents) AS charge
        FROM gpu_endpoint_usage u
        JOIN gpu_endpoints e ON e.id = u.endpoint_id
        JOIN gpu_endpoint_months m ON m.endpoint_id = e.id AND m.month = @month
        WHERE u.hour >= @month AND u.hour < @next_month
        GROUP BY e.id, e.account_id, m.cap_millicents
    ) capped GROUP BY capped.account_id
) totals
LEFT JOIN gpu_endpoint_charges c ON c.account_id = totals.account_id AND c.month = @month
WHERE totals.owed > COALESCE(c.delivered_millicents, 0)
ORDER BY totals.account_id;

-- name: RecordDelivered :execrows
INSERT INTO gpu_endpoint_charges (account_id, month, delivered_millicents, updated_at)
VALUES (@account_id, @month, @target_millicents, @now::timestamptz)
ON CONFLICT (account_id, month) DO UPDATE
    SET delivered_millicents = EXCLUDED.delivered_millicents, updated_at = EXCLUDED.updated_at
    WHERE gpu_endpoint_charges.delivered_millicents = @previous_millicents::bigint;

-- name: CountByState :many
-- unstopped counts deletes that failed 5 times and may still run GPUs.
SELECT state, suspended, count(*) AS endpoints,
    count(*) FILTER (WHERE state = 'deleting' AND compute_stopped_at IS NULL AND attempts >= 5) AS unstopped
FROM gpu_endpoints WHERE state <> 'deleted' GROUP BY state, suspended;
