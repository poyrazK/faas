# FaasRequestTelemetryUnaccounted

Source: `deploy/ansible/roles/prometheus/files/faas.rules.yml`.
Metrics: `gateway_request_telemetry_recorded_total`,
`gateway_request_telemetry_unrecorded_total`,
`gateway_request_telemetry_dropped_total`,
`gateway_request_telemetry_overwritten_total` (gatewayd-internal),
`apid_request_telemetry_received_requests_total` (apid).
Recording rules: `faas_request_telemetry_expected_requests_1h`,
`faas_request_telemetry_unaccounted_requests_1h`.
Severity: warn. Requests are served; only their telemetry is missing.

## Symptom

Over the last hour, more than 100 requests (and more than 5%) that the
gateways meant to send as telemetry neither reached apid nor counted as
dropped or evicted, for 30 minutes:

    unaccounted = recorded + unrecorded − received − dropped − overwritten

Dropped and evicted rows are
[FaasRequestTelemetryLoss](FaasRequestTelemetryLoss.md)'s; this alert is the
loss nothing counted. Analytics totals for the affected apps read low;
billing is not affected (it reads the usage outbox).

The comparison is over totals on purpose. apid's `node_id` is the node of
the instance that served the request, and requests the gateway answered
itself count under `node_id="unknown"`, so per-node numbers never match.
Healthy reads at or below zero: a final drain ships rows after the
gateway's last scrape, and a row resent after a lost answer counts twice at
apid.

Do not rebuild the comparison from `gateway_requests_total`. Its per-app
series are born in bursts, deleted with their app, and `increase()`
extrapolates them to the window's edges: a 20-minute load run on two new
apps on 2026-12-17 read 9,695 404s where the counter held 8,631. The
recorded and unrecorded counters are one series per gateway for the
process's life, so `increase()` over them is exact.

## Diagnose

1. Requests counted for an app that recorded no row:
   `sum by (instance) (increase(gateway_request_telemetry_unrecorded_total[1h]))`.
   Anything above zero is a request path that reaches `observe` with an app
   but without its account or app ID on the context; find which with the
   gateway's request log for that app.
2. Recorded but not shipped:
   `sum by (instance) (increase(gateway_request_telemetry_recorded_total[15m]))`
   against
   `sum by (instance) (increase(gateway_request_telemetry_shipped_total[15m]))`.
   An instance that records and ships nothing has a stuck publisher; look
   for `request telemetry` warnings in its journal.
3. A gateway that stopped without its final drain loses its unshipped rows
   (up to about a minute of traffic with the minute collapse) and logs no
   drop. On each compute node:
   `journalctl -u faas-gatewayd-internal --since '-2h' --no-pager | grep -E 'request telemetry final drain|Started|Main process exited'`.
   A start with no `final drain` before it (OOM kill, SIGKILL, host crash)
   explains a one-off gap.
4. Shipped but not received:
   `sum(increase(gateway_request_telemetry_shipped_total[15m]))` against
   `sum(increase(apid_request_telemetry_received_requests_total[15m]))`.
   Shipped above received with no apid `db_error` points at apid's metrics
   (`sum by (outcome) (increase(apid_request_telemetry_recorded_total[15m]))`),
   not at lost telemetry.
5. To check one app by hand, use the gateway counter's raw values
   (`max_over_time(gateway_requests_total{app="<id>"}[1h])` for a series
   born in the hour), not `increase()`, against `SELECT status, sum(count)
   FROM request_telemetry WHERE app_id = '<id>' AND received_at > now() -
   interval '1 hour' GROUP BY 1;` (Free plan apps keep no rows; their
   requests still count as received).

## Resolve

Fix the cause (a crash loop, a stuck publisher, a missing record call). Lost
rows cannot be recovered; the gap ages out of analytics with the coverage
retention.
