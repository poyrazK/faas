-- name: LockAccount :one
SELECT id FROM accounts WHERE id = @account_id FOR NO KEY UPDATE;

-- name: CountEndpoints :one
SELECT count(*) FROM gpu_endpoints WHERE account_id = @account_id AND state <> 'deleted';

-- name: InsertEndpoint :one
INSERT INTO gpu_endpoints (id, account_id, name, region, gpu_class, image, port, health_path, max_workers,
    idle_timeout_seconds, request_timeout_seconds, monthly_spend_cap_millicents, backend_id, backend_fingerprint,
    next_attempt_at, usage_through, created_at, updated_at)
VALUES (@id, @account_id, @name, @region, @gpu_class, @image, @port, @health_path, @max_workers,
    @idle_timeout_seconds, @request_timeout_seconds, @monthly_spend_cap_millicents, @backend_id, @backend_fingerprint,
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
  AND (@include_new::boolean OR provision_started_at IS NOT NULL OR state = 'deleting')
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
    desired_generation = desired_generation + 1, state = 'updating', updated_at = @now::timestamptz
WHERE id = @id AND lease_token = @token::uuid AND lease_until > @now::timestamptz AND state <> 'deleting'
RETURNING *;

-- name: AdvanceUsage :execrows
UPDATE gpu_endpoints SET usage_through = GREATEST(usage_through, @through::timestamptz)
WHERE id = @id AND lease_token = @token::uuid AND lease_until > @now::timestamptz;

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
    provider_resource_id = CASE WHEN @provider_resource_id::text = '' THEN provider_resource_id ELSE @provider_resource_id::text END,
    observed_generation = LEAST(desired_generation, GREATEST(observed_generation, @observed_generation::bigint)),
    state = CASE
        WHEN state = 'deleting' THEN state
        WHEN desired_generation <> @desired_generation::bigint THEN 'updating'
        ELSE @state::text END,
    last_error_code = @last_error_code,
    attempts = CASE WHEN @last_error_code::text = '' THEN 0 ELSE attempts + 1 END,
    next_attempt_at = CASE
        WHEN desired_generation <> @desired_generation::bigint OR state = 'deleting' AND @state::text <> 'deleting' THEN @now::timestamptz
        ELSE sqlc.narg('next_attempt_at')::timestamptz END,
    lease_token = NULL, lease_until = NULL, updated_at = @now::timestamptz
WHERE id = @id AND lease_token = @token::uuid AND lease_until > @now::timestamptz;

-- name: FinishDelete :execrows
UPDATE gpu_endpoints SET state = 'deleted', deleted_at = @now::timestamptz, next_attempt_at = NULL, last_error_code = '',
    lease_token = NULL, lease_until = NULL, updated_at = @now::timestamptz
WHERE id = @id AND lease_token = @token::uuid AND lease_until > @now::timestamptz AND state = 'deleting';
