# Inject dependency faults into a scenario

Make a dependency fail, slow down or stop resolving inside an isolated test run,
then check how your app behaves. Faults only affect workloads registered in that
run.

Scenario tests are in beta on every plan. Check the [slot and naming
rules](scenario-tests.md#before-you-start) before a first run.

## How fault rules work

Real-VM scenarios can inject bounded faults into Gregale-managed HTTP service
calls, private service-name DNS lookups, and TCP connections between workloads
registered in the same test run. Rules are armed after
the selected warm, cold, or restored profile is prepared and before the
scenario trigger when declared as a top-level plan. Staged scenarios can arm
and clear plans between steps. Plans expire automatically, are removed with the
run namespace, and cannot select a production workload.

Declare repeatable rules in the scenario manifest:

```yaml
    chaos:
      duration: 5m
      rules:
        - from: worker
          to: inventory
          kind: http_status
          status_code: 503
          percent: 10
          seed: 17
        - from: worker
          to: payment
          kind: latency
          latency: 1500ms
          percent: 20
          seed: 23
```

Or run a single fault experiment without editing the manifest:

```sh
gregale test chaos --scenario customer-export --target inventory \
  --error 503 --percent 10 --duration 5m --from worker
gregale test chaos --scenario customer-export --target payment \
  --latency 1500ms --percent 20 --profile restored
```

`--target` and optional `--from` name workloads in the scenario: a service by
its `services` key and the primary app by its project name (not `app`, which
only restart steps use). A rule cannot use the same workload as source and
target. Add `--validate` to check the plan against the manifest without
deploying anything. `--error`
returns a synthetic 429 or 5xx response; `--latency` delays selected calls and then
forwards them. Selection is deterministic for a supplied trace ID and seed.
Reports include the installed rules and lease expiry, while service-call
metrics and traces identify injected requests. Fault plans last from one second
to five minutes; each delay is limited to 30 seconds, and each scenario may
declare at most 16 rules.

HTTP faults act at Gregale's internal HTTP service proxy after normal
identity, tenant, binding, and target authorization. They do not alter public
HTTP or external calls. TCP faults use the private TCP service proxy described
below. DNS faults apply only to `*.svc.gregale` lookups made by a verified
member of the same scenario run; public DNS and `.internal` aliases keep their
normal behavior. Chaos plans require the `real-vm` engine; local and simulated
runs reject them. Application assertions decide whether retries, circuit
breakers, rollbacks, and customer notifications match the expected policy.

## HTTP rate limiting and Retry-After

The existing `http_status` fault accepts 429 or 500–599. For 429 and 503,
optional `retry_after` emits the standard delta-seconds `Retry-After` header:

```yaml
chaos:
  duration: 30s
  rules:
    - to: inventory
      kind: http_status
      status_code: 429
      retry_after: 1s
      percent: 100
      min_matches: 3
```

`retry_after` must be whole seconds between 1s and 30s. It is invalid for other
statuses and for latency, TCP, or DNS faults. Omitting it emits no synthetic
retry header. The API uses `retry_after_seconds`, an integer from 1 to 30.
One-off experiments accept `--error 429 --retry-after 1s`. HTTP-date values,
arbitrary response headers, and custom/malformed response bodies are not part
of this parameter. The fault retains run isolation, selection, match evidence,
expiry and cleanup, and only affects managed internal HTTP dependency calls.

Updated API and gateway versions must be deployed before using this contract;
an updated CLI alone cannot inject it on an older fleet. JSON/JUnit receipts
retain the status and delay in the rule, and HTML shows both values.

The [HTTP retry example](../examples/scenario-http-retry/README.md) verifies
three attempts at most, two measured waits of at least one second, a controlled
failure while rate limited, and first-attempt success after fault clear. It
also tests success during retries, invalid headers, and deadline cancellation.

## Malformed and truncated HTTP bodies

Use `http_malformed_json` to return synthetic HTTP 200 with invalid JSON, or
`http_truncated_body` to return synthetic HTTP 200 with fewer bytes than its
declared `Content-Length`:

```yaml
chaos:
  duration: 30s
  rules:
    - to: inventory
      kind: http_truncated_body
      percent: 100
      min_matches: 3
```

These terminal faults use fixed small JSON prefixes and do not call the
upstream dependency. They accept the existing `from`, `to`, `percent`, `seed`,
and `min_matches` fields; status, delay, retry header, and TCP parameters must
be omitted. HEAD requests skip body faults and produce no match evidence.
HTTP/1 clients observe a short-body connection close; HTTP/2 clients detect a
content-length mismatch when the stream finishes. Both faults retain normal
scenario authorization, run isolation, expiry, metrics, and cleanup.

The [HTTP body suite](../examples/scenario-http-retry/README.md#malformed-and-truncated-response-bodies)
checks bounded read-only retries, controlled errors, body-read deadlines,
positive matches, and recovery after clear. These faults do not certify
idempotency of writes or simulate an upstream commit before losing its reply.
Native execution requires updated API and gateway deployments. One-off
experiments support `--malformed-json` and `--truncated-body`, mutually exclusive
with the other fault selectors.

## Lose an HTTP response after dependency execution

`http_response_lost` forwards the authorized request through the normal route,
wake and transport policy, drains a nonempty successful response, then makes
its entity incomplete while retaining the upstream 2xx status:

```yaml
chaos:
  duration: 30s
  rules:
    - to: payment
      kind: http_response_lost
      percent: 100
      min_matches: 3
```

Unlike the synthetic body faults, the dependency actually executes. The fault
adds no forwarding attempt and does not buffer the response body. Non-2xx,
204, 205, empty responses, HEAD and upgrades pass through and produce no loss
matches. Canceled requests are not counted as injections. An eligible response
gets `Content-Length: 1` and zero bytes, so HTTP/1 and HTTP/2 clients detect an
incomplete entity. Status, delay, retry-header and TCP parameters must be omitted.

Selection is latched for each authorized request; already-selected requests
can finish after clear. Clear and expiry stop new selections. Existing request
budgets and cancellation govern upstream draining. Match evidence and metrics
are recorded after draining an eligible response, not merely selecting a rule.
Updated API and gateway deployments are required. One-off experiments accept
`--response-lost`, mutually exclusive with other fault selectors.

The [committed-write example](../examples/scenario-http-write/README.md) checks
an independent durable provider ledger: one charge across retries with the same
idempotency key and payload, conflicts that remain visible during the fault,
and reconciliation without additional charges after clear. A successful HTTP
response alone is not proof of a durable commit; the application must supply
its own business evidence and idempotency contract before retrying writes.

## Private service DNS faults

DNS rules target the scenario workload named by the private service hostname.
They are useful for checking how a caller handles a dependency name that stops
resolving or resolves slowly:

```yaml
chaos:
  duration: 2m
  rules:
    - from: checkout
      to: cache
      kind: dns_servfail
      percent: 100
      min_matches: 1
```

| Kind | Parameters | Behavior |
| --- | --- | --- |
| `dns_latency` | `latency: 250ms` | Delay a matching private DNS response, then answer normally. |
| `dns_timeout` | No extra parameters | Drop a matching query so the guest resolver follows its normal timeout and retry behavior. |
| `dns_servfail` | No extra parameters | Return DNS `SERVFAIL`. |
| `dns_nxdomain` | No extra parameters | Return DNS `NXDOMAIN`. |

`to` must name a workload declared in the scenario; optional `from` limits the
fault to one caller. `percent` selects DNS queries, and seeded selection is
available as for HTTP and TCP rules. A fault affects new lookups only: guest
or library DNS caches can continue using answers resolved before the rule was
armed. Use `min_matches` to require evidence that a lookup actually reached the
resolver. Match counts are reported with the installed plan in JSON and HTML.

One-off DNS experiments use the same run-scoped policy:

```sh
gregale test chaos --scenario cache-resilience --target cache --dns-servfail --from checkout
gregale test chaos --scenario cache-resilience --target cache --dns-latency 250ms --percent 100
gregale test chaos --scenario cache-resilience --target cache --dns-timeout --duration 10s
gregale test chaos --scenario cache-resilience --target cache --dns-nxdomain --percent 100
```

## TCP dependencies

Declare private TCP listeners with `tcp_ports` on a scenario or service. These
listeners remain internal; the workload must start them itself. Built-in
`tcp-echo` and `tcp-relay` fixtures each provide one TCP listener plus an HTTP
health endpoint. `${service.cache.host}` resolves to `cache.svc.gregale` inside
the run. `${service.cache.port}` is available when exactly one TCP port is
specified; use a literal port for a service with multiple listeners.

```yaml
version: 1
scenarios:
  cache-resilience:
    project: checkout
    source: ./checkout
    secrets:
      CACHE_HOST: ${service.cache.host}
      CACHE_PORT: ${service.cache.port}
    services:
      cache:
        fixture: tcp-echo
        tcp_ports: [6379]
    chaos:
      duration: 2m
      rules:
        - from: checkout
          to: cache
          kind: tcp_bandwidth
          port: 6379
          direction: downstream
          rate_kib_per_second: 64
          percent: 100
          min_matches: 1
    command: [node, --test, test/cache-resilience.test.mjs]
```

| Kind | Parameters | Behavior |
| --- | --- | --- |
| `tcp_latency` | `latency: 200ms` | Delay each forwarded chunk, at most 30 seconds. |
| `tcp_bandwidth` | `rate_kib_per_second: 64` | Cap throughput per connection and direction, from 1 to 1,000,000 KiB/s. |
| `tcp_timeout` | No extra parameters | Stall forwarding until lease expiry or replacement; the application owns its timeout. |
| `tcp_reset` | Optional `reset_after: 1s` | Reset the application socket immediately or after up to 30 seconds. |
| `tcp_connect_timeout` | No extra parameters | Hold a new service connection before forwarding to its target; clear or expiry resets it. |
| `tcp_connect_refused` | No extra parameters | Reset a new service connection before it reaches or wakes the target. |

Every TCP rule requires `port`. Direction defaults to `both`; `upstream` means
application to dependency and `downstream` means dependency to application.
Reset and connect-phase rules require direction `both`. Percent selects connections, not queries or
requests. Seeded selection remains fixed for an individual connection, but
parallel connection ordering and node placement can change the selected set;
use 100 percent for reproducible assertions.

These connection faults act after the guest's TCP handshake with Gregale's
service proxy. The proxy skips dialing or waking the target and simulates the
failure on first use: timeout drains bytes until the lease is cleared or expires,
while refusal sends an immediate reset. An application may see `connect()`
succeed and then receive a reset on write or read; these faults do not emulate
SYN loss or a kernel-level `ECONNREFUSED` at the initial system call.

One-off experiments use a scenario without an existing chaos block:

```sh
gregale test chaos --scenario cache-resilience --target cache \
  --tcp-port 6379 --latency 200ms --direction downstream
gregale test chaos --scenario cache-resilience --target cache \
  --tcp-port 6379 --bandwidth 64
gregale test chaos --scenario cache-resilience --target cache \
  --tcp-port 6379 --timeout --duration 5s
gregale test chaos --scenario cache-resilience --target cache \
  --tcp-port 6379 --reset --reset-after 1s
gregale test chaos --scenario cache-resilience --target cache \
  --tcp-port 6379 --connect-timeout --duration 8s
gregale test chaos --scenario cache-resilience --target cache \
  --tcp-port 6379 --connect-refused
```

Active pooled connections refresh their policies every 250 ms. In-flight
lookups have a 1-second deadline. Allow for that propagation interval when
arming or replacing rules on an existing connection. Expiry releases pending
bytes without requiring a new connection; a reset connection must reconnect.
Removed runs, revoked authorization, or unavailable policy reads close the
affected test sockets. Node-wide active policy routes are capped at 256.
Production connections never consult test policies. Buffers remain bounded,
and normal stream byte and idle limits still apply during faults.

JSON and HTML reports show installed rules and their expiry, not a guarantee
that application traffic matched them. Add `min_matches` to a rule when the
scenario must prove the dependency was exercised:

```yaml
        - to: cache
          kind: tcp_timeout
          port: 6379
          percent: 100
          min_matches: 1
```

At the end of the scenario or staged step, Gregale records per-rule match
counts in JSON and HTML reports and fails the scenario when a minimum is not
met. A match means one HTTP request, DNS query, or TCP connection selected for
that rule; a TCP connection counts once even when the rule affects both directions.
Counts are scoped to the run and plan generation and include gateway nodes
across the run. The `GET /v1/dev/test-runs/{run_id}/chaos/matches` API returns
the same evidence. Warm lifecycle evidence for a dependency with `tcp_ports`
records whether a new wake occurred; TCP streams do not generate HTTP request
telemetry.

## External dependencies through a relay

A relay is an isolated test service with a fixed upstream; its private listener
is the fault target. For example:

```yaml
services:
  payment:
    fixture: tcp-relay
    tcp_ports: [16443]
    upstream: api.example.com:443
    # Optional IP allowlist, enforced by normal app policy:
    # egress_allowlist: [203.0.113.8/32]
```

Configure the application's connection endpoint with `${service.payment.host}`
and `${service.payment.port}`, and target `payment` port `16443` in TCP rules.
The relay forwards opaque bytes and declares only its upstream egress port.
Plan limits and forbidden destinations/ports still apply; nonstandard external
ports require a plan with that egress allowance. Upstream addresses cannot
contain credentials or manifest references. Managed database credentials and
bindings are not changed; configure an authorized test database endpoint and
application credentials separately.

For HTTPS or database TLS, keep verification enabled and explicitly set the
TLS server name to the original upstream hostname. Connecting to the relay's
service hostname must not change the certificate name being verified.

TCP scenarios require private service TCP routing on the compute nodes that run
the test; the runner does not turn it on. Ports 443, 10080 and 10081 are reserved for the
HTTP mesh; relay listeners must use another port. TCP faults model established
byte streams, not SYN loss, kernel-level connection refusal, or packet loss.
Private service DNS faults are handled separately by the node-local resolver;
UDP application traffic is outside the TCP proxy's scope.

## Related

- [Application scenario tests](scenario-tests.md), the overview
- [Stage faults and check recovery](scenario-tests-staged-faults.md)
- [Run real-VM lifecycle tests](scenario-tests-lifecycle.md)
- [Assert recovery during dependency faults](scenario-tests-recovery.md)
- [Beta notes](scenario-tests.md#beta-notes)
