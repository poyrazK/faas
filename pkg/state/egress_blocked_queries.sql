-- name: SummarizeAppBlockedEgress :many
-- GET /v1/apps/{slug}/egress/blocked: one app's blocked egress attempts in
-- [since, until) grouped by destination, most recently blocked first, with
-- the number of destinations before the limit. egress_flow_log_app_blocked_idx
-- bounds the scan to the app's blocked rows.
SELECT host(remote_ip)::text   AS remote_ip,
       remote_port,
       protocol,
       count(*)::bigint        AS attempts,
       min(observed_at)::timestamptz AS first_seen,
       max(observed_at)::timestamptz AS last_seen,
       count(*) OVER ()::bigint AS total_destinations
  FROM egress_flow_log
 WHERE blocked
   AND account_id = sqlc.arg(account_id)::text
   AND app_id = sqlc.arg(app_id)::text
   AND observed_at >= sqlc.arg(since)::timestamptz
   AND observed_at < sqlc.arg(until)::timestamptz
 GROUP BY remote_ip, remote_port, protocol
 ORDER BY max(observed_at) DESC, host(remote_ip), remote_port
 LIMIT sqlc.arg(row_limit)::int;
