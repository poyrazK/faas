# FaasRequestTelemetryUnaccounted

Source: `deploy/ansible/roles/prometheus/files/faas.rules.yml`.
Metrics: `gateway_requests_total{app!="-"}` (gatewayd-internal),
`apid_request_telemetry_received_requests_total` (apid).
Severity: warn. Requests are served; only their telemetry is missing.

## Symptom

Over the last hour, apid received more than 100 requests (and more than 5%)
fewer as request telemetry than the gateways counted for apps, for 30
minutes. No drop counter explains them: when one does,
[FaasRequestTelemetryLoss](FaasRequestTelemetryLoss.md) fires as well and is
the place to start. Analytics totals for the affected apps read low;
billing is not affected (it reads the usage outbox).

The comparison is over totals on purpose. apid's `node_id` is the node of
the instance that served the request, and requests the gateway answered
itself count under `node_id="unknown"`, so per-node numbers never match.
`app="-"` (requests for a hostname with no app) gets no telemetry and is
left out. Healthy reads received at or a little above counted.

## Diagnose

1. Is the gap still growing?
   `sum(increase(gateway_requests_total{app!="-"}[15m]))` against
   `sum(increase(apid_request_telemetry_received_requests_total[15m]))`.
   A gap that stopped growing is a one-off loss ageing out of the hour.
2. A gateway that stopped without its final drain loses its unshipped rows
   (up to about a minute of traffic with the minute collapse) and logs no
   drop. On each compute node:
   `journalctl -u faas-gatewayd-internal --since '-2h' --no-pager | grep -E 'request telemetry final drain|Started|Main process exited'`.
   A start with no `final drain` before it (OOM kill, SIGKILL, host crash)
   explains a one-off gap.
3. A gateway that is counting but not shipping:
   `sum by (instance) (increase(gateway_request_telemetry_shipped_total[15m]))`
   against `sum by (instance) (increase(gateway_requests_total{app!="-"}[15m]))`.
   An instance that counts and ships nothing has a stuck publisher; look for
   `request telemetry` warnings in its journal.
4. apid accepting rows but not counting them (a scrape or registry fault):
   `sum by (outcome) (increase(apid_request_telemetry_recorded_total[15m]))`.
   Recorded outcomes but no received growth points at apid's metrics, not
   at lost telemetry.
5. A new request path that the gateway counts but never records telemetry
   for: break the gap down by `code` and `app` with
   `sum by (app, code) (increase(gateway_requests_total{app!="-"}[1h]))`
   and compare with `SELECT app_id, sum(count) FROM request_telemetry WHERE
   received_at > now() - interval '1 hour' GROUP BY 1;` (Free plan apps keep
   no rows; their requests still count as received).

## Resolve

Fix the cause (a crash loop, a stuck publisher, a missing record call). Lost
rows cannot be recovered; the gap ages out of analytics with the coverage
retention.
