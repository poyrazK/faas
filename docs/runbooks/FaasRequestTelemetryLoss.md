# FaasRequestTelemetryLoss

Source: `deploy/ansible/roles/prometheus/files/faas.rules.yml`.
Metrics: `gateway_request_telemetry_platform_dropped_total`,
`gateway_request_telemetry_overwritten_total` (gatewayd-internal, per node),
`apid_request_telemetry_recorded_total{outcome=~"db_error|invalid"}` (apid).
Severity: warn. Requests are served; only their telemetry is lost.

## Symptom

Request telemetry rows were lost in the last 15 minutes. The affected apps'
analytics windows read `telemetry_window_incomplete`, and the canary circuit
breaker and the 5xx rollback hold over windows that lost rows (they judge the
covered tail after a gateway restart, not a window with losses). Billing is
not affected: it reads the usage outbox, not request telemetry.

## Diagnose

1. Which side lost them:
   - `sum by (instance) (increase(gateway_request_telemetry_platform_dropped_total[15m]))`:
     the gateway publisher gave up on rows (retries exhausted with apid
     unreachable, slow, or answering errors; a full backlog; the shutdown
     deadline). `gateway_request_telemetry_dropped_total` also counts rows apid
     refused for their app (a customer's ingest quota), which do not alert. Check the node's
     `faas-gatewayd-internal` journal for `request telemetry` warnings.
   - `increase(gateway_request_telemetry_overwritten_total[15m])`: the ring was
     full before the publisher drained it; the publisher is behind or apid is
     slow. Look for the same warnings and for apid latency.
   - `sum by (outcome) (increase(apid_request_telemetry_recorded_total[15m]))`:
     `db_error` is an insert failure (check apid logs and Postgres);
     `invalid` is a row apid will never accept, logged at most once a minute as
     `request telemetry row refused` with `outcome=invalid` and its `reason` (`app_or_account_gone`
     right after an app or account deletion is expected and small).
2. Coverage per node: `SELECT node_name, healthy_since, received_at,
   unattributed_dropped_total, clean_stop_at FROM request_telemetry_coverage;`
   A `healthy_since` that keeps moving means the node keeps losing rows or
   restarting uncleanly.
3. Counted versus shipped across restarts: do not compare
   `gateway_requests_total` with `gateway_request_telemetry_shipped_total`
   over a window with gateway restarts. With
   `FAAS_REQUEST_TELEMETRY_MINUTE_COLLAPSE=1` a gateway ships a minute's rows
   up to about 65 s after counting them, and at a restart it ships them in
   its final drain, after its last scrape: every restart under load looks
   like a loss of up to a minute of traffic (load day 2026-11-23 read 26%).
   Compare apid's side, which a gateway restart does not reset, as totals:
   `sum(increase(apid_request_telemetry_received_requests_total[1h]))`
   against `sum(increase(gateway_requests_total{app!="-"}[1h]))`.
   - Leave out `app="-"`: requests for a hostname with no app (scanners'
     404s) are counted but get no telemetry. On prod over 7 days to
     2026-12-15 they were 4,382 of 39,775 requests.
   - Do not split by `node_id`. apid's `node_id` is the node of the instance
     that served the request, not the gateway that shipped the row: a request
     proxied to another node counts under that node, and one the gateway
     answered itself (an auth refusal, a 429, a preflight, a cache hit) counts
     under `node_id="unknown"`.
   - Do not use `gateway_request_telemetry_shipped_total` for this: rows
     shipped in a final drain land after the gateway's last scrape.
   - Received at or slightly above counted is healthy. `increase()` misses
     the first count of every `gateway_requests_total` series a restart
     creates again, so the gateway side reads low (prod, 7 days to 2026-12-15:
     36,041 received, 35,383 counted). Received below counted by more than
     about a minute of traffic per restart is loss.
     [FaasRequestTelemetryUnaccounted](FaasRequestTelemetryUnaccounted.md)
     alerts on this comparison.
   - Free plan rows count as received (outcome `not_retained`) although apid
     keeps none: compare against the counter, not against `request_telemetry`.

   Each stop logs its final drain in the node's journal: `request telemetry
   final drain` with `shipped_requests`, `lost_requests`, `refused_requests`,
   `elapsed` (nanoseconds) and `clean`.

## Resolve

Fix the cause (apid or Postgres health, a gateway restart loop). The loss
itself cannot be recovered; the gap ages out of analytics with the coverage
retention.
