# ADR-20261226103000 · Export sandbox metrics and lifecycle events over OpenTelemetry

- **Status:** proposed, dark (`FAAS_SANDBOX_TELEMETRY`, off)
- **Date:** 2026-12-26
- **Extends:** ADR-20261214155209 (usage and live stats), ADR-20261210083328 (sandbox events)

## Context

A customer sees a session's CPU, memory, disk and network only by polling
`GET /v1/sandboxes/{id}/stats` for each running session with that session's
token. Teams that already run Grafana, Datadog or an OpenTelemetry Collector
want the numbers there. E2B exports them over OTLP, for Enterprise customers,
set up by hand with its team.

## Decision

### 1. An account adds its own destinations

`/v1/sandbox-telemetry` (GET, POST; PATCH and DELETE on `/{name}`) keeps up to
`SandboxTelemetryDestinationsMax` destinations: 0/1/3/10 by plan. A destination
has a name, an https base `endpoint`, up to
`SandboxTelemetryHeadersMax` request headers and its `signals` (`metrics`,
`logs`; both by default). `/v1/metrics` and `/v1/logs` are appended to the
endpoint, as OTLP exporters do. The endpoint takes no userinfo, query or
fragment, so it holds no credential we would show back. Headers are sealed to
the alerting domain, bound to the destination's id, and never returned; reads
give their names. A changed endpoint needs its headers given again, so a stored
credential never goes to a host its owner did not give it to.

The routes take the `sandboxes:read` and `sandboxes:write` scopes.

### 2. Readings ride on the usage frame

vmmd already sends a cumulative usage frame per session every
`SandboxUsageReportSec` (60 s) through schedd to agentd. The frame gains
`reading`: average and peak CPU over the interval, private memory, the last disk
reading, and the VM's cumulative network bytes. No unit gains a connection, and
the reading is host-side, so it never thaws, resumes or bills a session.

agentd writes the reading to `sandbox_telemetry_outbox`, one row for each
enabled destination of the session's account that takes metrics. An account
without one stores nothing. The session's last usage frame carries a reading too.
A figure vmmd could not read is marked missing and not sent, never sent as zero.

### 3. Lifecycle events use the same outbox

`publish_sandbox_event` already runs in the transaction of each state change.
It now also adds the event to the outbox of each enabled destination that takes
logs. `sandbox.action.finished` is left out: a browser session runs thousands.
A webhook can still ask for it.

A destination that takes metrics gets a `start` row for each `sandbox.ready`.
meterd moves those rows into `started_total` before it sends, so the count does
not depend on events being delivered and never goes back.

The function skips a destination that is being deleted (`FOR KEY SHARE SKIP
LOCKED`), so an export never delays or fails a session's change. Everything else
that writes a destination and its rows locks the destination first.

### 4. meterd delivers

meterd already sends analytics exports and opens the alerting domain. Every
minute it claims due destinations under a lease, builds one OTLP/HTTP protobuf
request per signal (gzip), and sends it through the egress-guarded client,
without following redirects.

| Metric | Type | Unit |
|---|---|---|
| `gregale.sandbox.cpu.used` | gauge, average over the minute | `%` of the session's vCPUs |
| `gregale.sandbox.cpu.peak` | gauge, highest 5 s sample | `%` |
| `gregale.sandbox.cpu.total` | gauge | `{vcpu}` |
| `gregale.sandbox.ram.used`, `.ram.total` | gauge | `By` |
| `gregale.sandbox.disk.used`, `.disk.total` | gauge | `By` |
| `gregale.sandbox.network.received`, `.network.sent` | cumulative sum | `By` |
| `gregale.sandbox.running` | gauge, per account | `{sandbox}` |
| `gregale.sandbox.started` | cumulative sum, per account | `{sandbox}` |

- Session metrics carry `sandbox_id`, `sandbox_kind`, `sandbox_preset` and the
  session's labels as `label.<key>` on each data point, because many backends
  drop resource attributes. `service.name` is `gregale-sandbox`.
- The network sums start again with each VM, and their start time says so.
- Events are log records with `event.name` and flat attributes. A failed session is severity ERROR.
- `running` is sent every minute, even at zero, so a new destination shows
  within a minute whether it works.

### 5. Delivery is at least once, for an hour

| The endpoint answers | What happens |
|---|---|
| 2xx | The rows are deleted. Records a partial success rejects count as dropped and show in `last_error`; the delivery is still a success. |
| 413 | The request is halved and sent again, down to one record. A single record that is still too large is dropped and counted. |
| 400, 422 | The request can never be accepted: its records are dropped and counted. |
| Anything else, or no answer | The rows stay and the next pass sends them again. After ten minutes of failures a destination is tried every five minutes. |

Each signal has its own queue: one that fails holds back no other, and a
destination counts as failing only while nothing is accepted. A pass sends a
signal's queue in requests of up to 2,000 rows or 3 MB, for at most 64 requests or
90 seconds, so a backlog drains after an outage. Destinations that keep failing
are sent to by workers of their own, so their timeouts do not delay the rest. An
edit, a disable or a delete stops a delivery after the request in flight.

Rows older than `SandboxTelemetryRetentionSec` (one hour) are dropped and
counted. A destination shows `last_success_at`, `last_error` and
`dropped_total`. `last_error` never holds the response body, or the addresses and resolver names of
a transport error.

A blocked account's destinations are not claimed, and one whose plan no longer
includes export sends nothing.

## Not included

- OTLP over gRPC, and JSON encoding.
- Command output or anything a guest wrote.
- An MCP tool: a destination holds credentials.

## Compatibility and rollout

- The proto fields are new; an older vmmd or schedd sends no `reading`, and its
  sessions export events only.
- One expand-only migration: two tables and one function body. The function
  reads a table that is empty until the switch is on.
1. Release.
2. When meterd, agentd, schedd and vmmd run it, set `FAAS_SANDBOX_TELEMETRY=1` on apid.
- **Rollback:** unset the switch, which refuses new and changed destinations.
  Existing ones keep sending, and their owners can still list, disable and delete
  them; `UPDATE sandbox_telemetry_destinations SET enabled = false` stops them.
