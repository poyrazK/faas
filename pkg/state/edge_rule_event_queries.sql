-- ADR-960/964 edge-rule events, read newest first for one app.

-- name: ListEdgeRuleEvents :many
-- rule_ids keeps only those rules' events and exclude_rule_ids leaves
-- those out (ADR-20261202210153: the WAF review reads the app's own rules
-- apart from the emergency rules); NULL does not filter.
SELECT id, rule_id::text AS rule_id, app_id::text AS app_id, occurred_at, outcome, request_id, method, host, path,
       coalesce(host(client_ip), '')::text AS client_ip, country, user_agent, waf_rule_ids, waf_categories, waf_score,
       waf_match_locations
FROM edge_rule_events
WHERE app_id = sqlc.arg(app_id)::text::uuid
  AND occurred_at >= sqlc.arg(since)::timestamptz
  AND (sqlc.narg(rule_id)::uuid IS NULL OR rule_id = sqlc.narg(rule_id)::uuid)
  AND (sqlc.narg(outcome)::text IS NULL OR outcome = sqlc.narg(outcome)::text)
  AND (sqlc.narg(before_at)::timestamptz IS NULL OR (occurred_at, id) < (sqlc.narg(before_at)::timestamptz, sqlc.arg(before_id)::bigint))
  AND (sqlc.narg(request_id)::text IS NULL OR request_id = sqlc.narg(request_id)::text)
  AND (sqlc.narg(rule_ids)::text[] IS NULL OR rule_id::text = ANY(sqlc.narg(rule_ids)::text[]))
  AND (sqlc.narg(exclude_rule_ids)::text[] IS NULL OR rule_id::text <> ALL(sqlc.narg(exclude_rule_ids)::text[]))
ORDER BY occurred_at DESC, id DESC
LIMIT sqlc.arg(row_limit)::int;

-- name: ListEdgeRuleEventsForRules :many
-- The rules' newest events whichever app served the request: a rule with a
-- host pattern also applies to the account's other apps, and a preview
-- applies its production app's rules (ADR-20261020105000 amendment 4). Reads
-- edge_rule_events_rule_time_idx.
SELECT id, rule_id::text AS rule_id, app_id::text AS app_id, occurred_at, outcome, request_id, method, host, path,
       coalesce(host(client_ip), '')::text AS client_ip, country, user_agent, waf_rule_ids, waf_categories, waf_score,
       waf_match_locations
FROM edge_rule_events
WHERE rule_id = ANY(sqlc.arg(rule_ids)::text[]::uuid[])
  AND occurred_at >= sqlc.arg(since)::timestamptz
  AND (sqlc.narg(outcome)::text IS NULL OR outcome = sqlc.narg(outcome)::text)
ORDER BY occurred_at DESC, id DESC
LIMIT sqlc.arg(row_limit)::int;

-- name: ListEdgeRuleEventRuleIDs :many
-- The distinct rules with events for one app since a time.
SELECT DISTINCT rule_id::text AS rule_id
FROM edge_rule_events
WHERE app_id = sqlc.arg(app_id)::text::uuid
  AND occurred_at >= sqlc.arg(since)::timestamptz
ORDER BY 1;
