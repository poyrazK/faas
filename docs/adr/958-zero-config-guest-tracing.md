# ADR-958: Zero-config in-guest tracing for the debugger

- **Status:** accepted for internal implementation; production acceptance pending
- **Date:** 2026-10-09
- **Amends:** [ADR-127](127-production-debugger.md) §5 (customer OTel ingest)
- **Related:** ADR-819 (continuous CPU profiling; same guest bridge and broker shape)
- **Decision:** An app opts in with `tracing: {enabled: true}`. guest-init runs
  an OTLP/HTTP receiver on the standard local endpoint `127.0.0.1:4318`, stamps
  the standard `OTEL_*` exporter environment, and preloads pinned Node and
  Python auto-instrumentation on managed runtimes. Export batches cross a
  dedicated vsock port; vmmd adds the host-owned identity without parsing them,
  and apid decodes, rate-limits and merges the spans into `request_telemetry`.

Migration `20261009183654862_debug_regression_suspected_dependency.sql` retains its published ADR-934 header to preserve migration bytes. This tracing decision is now ADR-958; ADR-934 remains the durable entity guest outbox decision.

## Context

ADR-127 made request telemetry, regressions, compare and the rules-based
evidence synthesis available, but the "why" behind a slow request depends on
spans from inside the VM. Today those arrive only from platform-owned
dependencies (managed bindings, outbound integrations) or from customers who
configure an OTel exporter against the public `/v1/otel/v1/traces` endpoint
with an API key. Nothing in the guest helps: a customer's own PostgreSQL,
Redis or third-party HTTP calls are invisible unless they wire OTel by hand
and put a credential into their app. The ADR-127 example ("PostgreSQL 82 ms →
191 ms") is therefore out of reach for most apps.

The gateway already injects a W3C `traceparent` into every guest-bound request
(`pkg/gateway/trace_propagation.go`) and keys `request_telemetry` rows on the
same trace ID. Any span the app emits under that context can be attached to
the row without new correlation machinery.

## Decision

### 1. Opt-in manifest setting

`api.TracingConfig{enabled, sample_ratio}` is accepted at the top level of
`gregale.yaml`/`gregale.toml`, in `lifecycle`, and on app create/update. It is
baked into the next image like `profiling`; changing it invalidates snapshots.
Enabling requires a plan with `DebugTelemetryEnabled`, and apid refuses it
until the operator turns the broker on with `FAAS_GUEST_TRACING_ENABLED=1`
(the same operator opt-in shape as `FAAS_PROFILING_ENABLED`). `sample_ratio`
defaults to 1 and must be in (0, 1].

### 2. Guest bridge

guest-init listens on `127.0.0.1:4318` — the OTLP/HTTP default, so SDKs that
are already present need no endpoint configuration — and accepts
`POST /v1/traces` with protobuf or JSON bodies, optionally gzip-encoded, up to
`TraceMaxFrameBytes`. It forwards the raw body with a one-byte codec header
over vsock port `TraceVsockPort` (1041) and waits for a one-byte ack. The
bridge holds no credential. A failed bind (the app already owns 4318) disables
tracing for that instance with a warning; it never fails boot.

An app that already configures its own trace exporter
(`OTEL_EXPORTER_OTLP_ENDPOINT`, `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT` or
`OTEL_TRACES_EXPORTER` in its environment) is left completely untouched.
Otherwise guest-init stamps:

- `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT=http://127.0.0.1:4318/v1/traces`,
  `OTEL_EXPORTER_OTLP_TRACES_PROTOCOL=http/protobuf`, `OTEL_TRACES_EXPORTER=otlp`
  and `FAAS_TRACING_ENABLED=1`, which gates the runtime bootstraps
- `OTEL_METRICS_EXPORTER=none`, `OTEL_LOGS_EXPORTER=none` unless the app set them
- `OTEL_TRACES_SAMPLER=always_on`, or `traceidratio` with the configured ratio,
  unless the app chose a sampler. The default deliberately ignores the
  parent's sampled flag: the gateway's own span is head-sampled for platform
  tracing, which must not suppress the customer's request spans.
- `NODE_OPTIONS=--require=/opt/gregale/tracing/node.cjs` and
  `PYTHONPATH=/opt/gregale/tracing/python:…` when those bootstrap assets exist.

guest-init does not know the app slug, so `OTEL_SERVICE_NAME` is left to the
SDK default; the debugger keys spans by trace, not service name.

### 3. Managed runtime auto-instrumentation

Runner images for Node 22/24 and Python 3.12/3.13 contain pinned OTel SDKs and
auto-instrumentation under `/opt/gregale/tracing`, installed from lockfiles
like the ADR-819 profiling collectors (Node: `@opentelemetry/sdk-node`
0.222.0 with `auto-instrumentations-node` 0.80.0; Python: SDK 1.45.1 with
0.66b1 instrumentations for WSGI/ASGI frameworks, PostgreSQL drivers,
SQLAlchemy, Redis, MongoDB and HTTP clients). Instrumentation loads before the
init snapshot, so restored instances pay no startup cost; only cold boots do.
Custom images, Dockerfile builds and Go apps still benefit from §2: any OTel
SDK the app ships exports to the local endpoint with no token.

Both bootstraps are diagnostics-only: a missing or incompatible package
leaves the app running untraced. The Node bootstrap installs no signal
handlers, because a SIGTERM listener would replace Node's default exit and
stall guest-init's graceful stop. OpenTelemetry Python is a namespace package,
so mixing versions across `sys.path` breaks imports (an app's library may pull
in an older `opentelemetry-api`). The image therefore installs the
OpenTelemetry distributions into `lib/`, which the bootstrap prepends as one
coherent set, and their third-party dependencies into `deps/`, which it
appends so the app's protobuf, requests or wrapt always win. An app that ships
its own `opentelemetry-sdk` configures tracing itself and is skipped.

Platform `sitecustomize` bootstraps (restore reseed, profiling, tracing) are
stacked on `PYTHONPATH`; each now chains only to entries after its own
directory. Excluding only its own directory, as before, found an earlier
bootstrap again: reseed and profiling together already recursed until
`RecursionError`, so a profiling-enabled app's own `sitecustomize` never ran.

### 4. Host path: vmmd brokers, apid parses

vmmd registers a stream handler on `TraceVsockPort`, bounds concurrency and
frame size, and resolves account, app and deployment from its live instance
map and the app row. It refuses frames for apps whose manifest does not enable
tracing. It never decompresses or decodes OTLP (ADR-819 broker rule: the root
daemon only bounds and stamps identity). It forwards the raw body and the
host-owned principal to apid's existing SpansWriter service via a new
`IngestGuestSpans` RPC. Single-box hosts use the local Unix socket. Split-box
compute nodes dial apid's private mTLS listener — the one gatewayd-internal
already uses for spans and request telemetry — with vmmd's existing
`vmmd/apid-client` leaf. That leaf carries the node identity
(`pkg/pki.RoleUsesNodeIdentity`: CN = `compute_nodes.name`), so apid's node
verifier admits it without new PKI. The `vmmd_service` role renders
`99-faas-spans-writer.conf` from the manifest-derived
`faas_gatewayd_app_errors_target`; vmmd refuses a remote target without
client TLS rather than sending spans in plaintext.

On that shared listener any active compute node can submit spans for any
account, exactly as gatewayd-internal on the same node already can through
`WriteSpansSummary`. Binding each export to an instance scheduled on the
authenticated node (via `NodeIdentityResolver`) would tighten both producers
together and is left to a follow-up. (Guest exports are bound since the
2026-10-28 amendment below.)

apid checks the account's plan (`DebugTelemetryEnabled`), takes from the
existing per-account `DebugTelemetryRequestsPerMinute` bucket, bounds buffered
traces, decodes with the same codec as the public endpoint (4 MiB decoded
bound), and adds spans to one process-wide `SpansAccumulator` shared by both
SpansWriter listeners. Its flush loop writes back through the receiver's own
`WriteSpansSummary`, so guest spans share that path's validation, rate cap and
outcome metrics; `UpdateSpansSummary` already merges by span identity across
producers, pins `account_id`, and keeps the slowest Scale-tier maximum.

### 5. Dependency attribution for app spans

Spans an app emits use OpenTelemetry semantic conventions, not the
platform-owned `gregale.dependency.type` attribute, so the debugger used to
treat them as anonymous `application` spans grouped by raw span name (every
HTTP client call is named `GET`). `pkg/debugger` now classifies them as
`app_dependency` with a kind and a bounded grouping name:

| Signal | Kind | Name |
|---|---|---|
| `db.system(.name)` | the database system (`postgresql`, `redis`, …) | operation and table/collection (`SELECT orders`); key-value stores report only the command |
| client span with `http.request.method` | `http` | destination host only |
| client span with `rpc.system` | the RPC system | `service/method` |
| client/producer span with `messaging.system` | the messaging system | operation and destination |

Names never carry literals, keys, paths, query strings, ports or userinfo;
the name is derived from the redacted statement's leading keyword and table
identifier. Platform-owned classifications keep precedence. The identity
reaches the API as `dependency_name` and keys every dependency and
critical-path rollup.

The dependency history gains `deployment_comparison` (newest deployment
versus the one before it) and each request's evidence gains
`dependency_comparison` for its route (its deployment versus the previous
one). Both reuse the history rollup with the previous deployment as baseline
and the same regression thresholds (≥ 5 calls each side, ≥ 1.5× and
≥ 25 ms p95). When a dependency regressed, the rules-based synthesis reports
diagnosis `dependency_regression` with a headline such as
`postgresql "SELECT orders" slowed from 82ms to 191ms p95 since the previous
deployment (v80)`.

The regression detector applies the same comparison when it opens or
re-confirms a route regression: it compares the route between the
detector's own current and baseline deployments and stores the top
regressed classified dependency (never an anonymous application span) in
`debug_regression_observations.suspected_dependency`, a bounded jsonb
object (≤ 1 KiB, CHECKed). The regressions API, `gregale debug regressions`
(SUSPECTED column), the live `debug_regression_changed` event and the
`debug.regression.detected`/`resolved` webhooks carry it, so the alert names
the dependency without anyone opening request evidence. A pass that cannot
compute a suspect keeps the previously stored one; span reads are bounded
and best-effort and never block recording the regression.

Customer-submitted spans (the public OTLP endpoint and the in-guest bridge)
have the platform-reserved `gregale.*` attributes stripped at ingest, so an
app cannot present its own spans as managed bindings, outbound integrations
or guest transport. Platform producers use the retained service-spans
exporter, which is not affected.

**Failure attribution (amendment, 2026-10-10).** Customer ingest now stores
span status in the platform exporter's vocabulary (`ok`, `error`, unset as
empty) instead of the raw OTLP enum name. Before this, the rollups compared
against `error` and counted no customer span as failed. The read path also
normalizes rows already stored as `STATUS_CODE_ERROR`. An error span keeps a
bounded failure class: `error.type`, else the first `exception.type` event
attribute, allowlisted to type-name characters and ≤ 96 bytes. Exception
messages and stack traces are never retained.

Rollup items gain `failure_regression`: ≥ 5 calls on each side, ≥ 3 failed
current calls, and a current error rate ≥ 5 percentage points and ≥ 2× above
baseline. They also gain `top_error_type`. The synthesis reports
`dependency_failure` in two cases:

- A failed request (HTTP ≥ 500 or a failed guest outcome) contains a failed
  classified dependency span. This is high confidence and outranks the
  generic `request_failure`.
- Only a failure regression is present. This is medium confidence, ranked
  after a latency `dependency_regression`.

The suspected dependency prefers a latency regression and otherwise names a
failure regression. It gains `reason` (`latency`/`failures`), error rates and
`error_type`. Route regression detection itself stays latency-only.

**Query patterns (amendment, 2026-10-14).** A database dependency's rollup
item carries `queries`: up to 5 normalized query patterns (16 tracked per
dependency), each with the same latency and failure comparison as the
dependency. Patterns are derived from the already-redacted statement with
placeholders, `IN` lists and multi-row `VALUES` folded, and are bounded to
256 bytes. The dependency identity used by rollups and critical paths is
unchanged. The suspected dependency gains `query`, the pattern that
regressed, and the synthesis names it.

**OTel logs (amendment, 2026-10-14).** The guest bridge also serves
`POST /v1/logs`. A log export is framed like a trace export, with
`TraceCodecLogsSignal` (0x20) set in the codec byte; a vmmd that predates
logs rejects that unknown codec, which SDKs do not retry. vmmd routes log
frames to `IngestGuestLogs` (same request message, logs bit cleared, same
host-owned identity and tracing gate). guest-init points OTel log export at
the bridge (`OTEL_LOGS_EXPORTER=otlp`, `OTEL_EXPORTER_OTLP_LOGS_ENDPOINT`,
http/protobuf) unless the app sets its own logs exporter or endpoint, which
also opts it out. Python's SDK configurator then attaches its logging handler
(`OTEL_PYTHON_LOGGING_AUTO_INSTRUMENTATION_ENABLED`), which the bootstrap
moves off the root logger and feeds from `Logger.callHandlers`: a root
handler would disable logging's last-resort stderr output and the implicit
`basicConfig()` of `logging.warning()`, dropping an unconfigured app's
console lines from its runtime logs. NodeSDK builds its log record processor
from the same `OTEL_LOGS_*` env (the bootstrap passes none of its own), so
the pino and bunyan instrumentations send records with the active trace
context. Plain `console.log` and winston (which needs a separate transport
package) are not forwarded. apid writes the records as ADR-213 runtime log
events.

## Consequences

- Opted-in managed-runtime apps get DB, cache and HTTP client spans on the
  debugger evidence view without code changes or credentials.
- Spans are attached only to traces that have a `request_telemetry` row.
  Collapsed rows keep one representative trace per bucket (ADR-127 §2), so
  spans for other traces in that bucket are discarded by the zero-row UPDATE.
  This is exemplar semantics, bounded by the existing rate limit.
- A guest can only attach spans within its own account: the account comes from
  vmmd, the accumulator rejects cross-account trace claims, and the SQL pins
  `account_id`. Within an account, a guest can annotate another app's trace,
  the same authority an account API key already has on the public endpoint.
- Background spans without an inbound request context have fresh trace IDs and
  match no row; they cost bridge and rate-limit budget only.
- OTel ID generators are not reseeded on restore. Request spans inherit the
  gateway's unique trace ID, so span ID reuse across restored instances cannot
  collide inside one trace's summary.
- Pre-fork servers (gunicorn) need the usual OTel post-fork initialization;
  the bootstrap does not attempt to patch worker models.

## Rejected alternatives

- **Inject an API key and use the public endpoint.** Puts a credential in every
  guest and routes span traffic through the public edge.
- **Decode OTLP in vmmd.** Adds an untrusted protobuf/gzip parser to the only
  root daemon, against the ADR-819 broker rule.
- **Infer dependency latency from egress flows.** The egress flow log records
  destinations only, and time-window attribution is wrong under concurrency.
- **Auto-instrument every app by default.** Startup and compatibility risk for
  bundled or unusual apps; revisit after the opt-in has native acceptance.

## Validation

Unit: manifest/plan validation, env stamping precedence, bridge size, codec
and ack handling, vmmd principal refusal, apid plan/rate/decoding outcomes and
accumulator merge. `make test-runtime-bootstraps` checks that both preloads
never block startup, that stacked `sitecustomize` files chain exactly once,
the Python `lib`/`deps` ordering, and that the Node preload keeps the default
SIGTERM exit.

Local end-to-end (pinned packages, outside a VM): a Node HTTP app and a Python
WSGI app, each calling a downstream HTTP dependency under the bootstraps with
an unsampled inbound `traceparent`, export server and client spans carrying
the gateway's trace ID; the Python run also passes with an older
`opentelemetry-api` already on the path.

Native (2026-10-09, `gregale-internal-test-1`, nested KVM — a functional
check, not a CLAUDE.md acceptance host): `TestGuestTracingMetal` passed twice.
A scratch image whose server carries an OTel SDK but no tracing configuration
was deployed with `tracing.enabled`, woken from its init snapshot by one
request with an unsampled `traceparent`, and its `SELECT orders` client span
appeared on `GET /v1/apps/{slug}/debug/requests/{id}/evidence`. This covers
guest-init env stamping, the bridge across snapshot restore, vsock 1041, the
vmmd broker, apid ingest and the flush into `spans_summary`. During the init
cold boot, before the instance is serving, the broker refuses exports
(`identity`); that is by design.

`TestGuestTracingNodePreloadMetal` (2026-10-10, same host) passed: a plain
`node:22-alpine` app with no tracing code, carrying the pinned
`/opt/gregale/tracing` bundle, was preloaded by guest-init's `NODE_OPTIONS`,
and its HTTP client span reached the evidence classified as
`app_dependency`/`http` after a snapshot-restore wake. Both scenarios left no
VM resources behind. The Node bundle adds about 111 MB (uncompressed) to the
shared read-only runner base; per-app layers are unaffected.

Still pending: the same checks on a dedicated native host and the Python
preload inside a VM (validated outside a VM only). The split-box mTLS path
is covered by the 2026-10-28 amendment's validation.

## Amendment (2026-10-22): a tracing package for Go apps

### Context

§3 instruments Node and Python by preloading OpenTelemetry before the app
starts. A Go app is a static binary: nothing can be loaded into it, so a Go
app reached the debugger only if it shipped and configured an OpenTelemetry
SDK itself, although Gregale offers Go runner images. The Go SDK
(`github.com/poyrazK/faas/sdk/go`) is deliberately standard-library only, and
the full OpenTelemetry Go SDK would add a large dependency tree to every app
that wants request evidence.

### Decision

The Go SDK gains `github.com/poyrazK/faas/sdk/go/tracing`, standard library
only:

- `Start()` is a no-op unless guest-init stamped `FAAS_TRACING_ENABLED=1`
  (§2). It honours the stamped `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`,
  `OTEL_TRACES_SAMPLER`/`_ARG` (the `TraceIDRatioBased` decision on the trace
  ID, ignoring the parent's sampled flag as §2 requires) and
  `OTEL_SERVICE_NAME`.
- `Handler` records a server span that continues the gateway's
  `traceparent`, named after the matched `ServeMux` pattern. `Transport`
  records an HTTP client span (`http.request.method`, `server.address`,
  `url.full` without query string or credentials) and injects `traceparent`.
  `Open`/`WrapConnector`/`WrapDriver` wrap any `database/sql` driver and
  record a client span per query (`db.system.name`, `db.operation.name`,
  `db.query.text` bounded to 1 KiB). These are the §5 attributes, so the
  spans classify as `app_dependency` with no debugger change.
- Spans are exported as standard OTLP/HTTP JSON to the bridge, which already
  accepts JSON (§2); apid decodes it with the public endpoint's codec. A
  batch goes out after 256 spans or one second; a full queue (2048) drops
  spans rather than blocking the app. Span and trace IDs come from
  `crypto/rand`, so instances restored from one snapshot do not repeat them.
- Spans are linked through `context.Context`; calls made without the
  request's context start their own trace.

### Consequences

- Go apps get request, HTTP and database evidence with one `Start` call and
  three wrappers, and the same binary runs unchanged outside Gregale.
- The package covers HTTP and `database/sql` only. Redis, gRPC and messaging
  clients still need an OpenTelemetry SDK (§2), or `StartSpan` with the §5
  attributes.
- Log correlation (ADR-213 runtime adapter) is not part of this package.
- The encoding is pinned by `sdk/go/tracing/testdata/otlp_export.json`, which
  `pkg/gateway`'s guest-ingest test decodes with the real codec.

### Validation

Unit: `sdk/go/tracing` (no-op without the stamp, gateway trace continuation,
client span and header, panics as 500s, sampler, `database/sql` context,
skip and legacy paths, argument checking kept, golden export) with `-race`;
`pkg/gateway` decodes the golden export. Metal (2026-10-23,
`gregale-internal-test-1`, nested KVM): `TestGuestTracingGoHelperMetal`
passed. A scratch image built only on the package, deployed with
`tracing.enabled` and woken from its init snapshot by one request with an
unsampled `traceparent`, put its `SELECT orders` (`postgresql`) and loopback
`http` client spans on the request evidence as `app_dependency`. The run left
no VM resources behind.

## Amendment (2026-10-28): guest exports are bound to the sending node

### Context

§4 left the shared mTLS listener unbound: a compute node's `vmmd/apid-client`
leaf could submit guest spans, and since the ADR-213 runtime adapter guest
log records, for any account. Guest logs land in the customer's log stream,
so a frame forged for another tenant would be visible in their dashboard and
log search. ADR-20261018083536 slice B already binds vmmd's runtime log lines
to the caller's node through `NodeIdentityResolver`.

### Decision

On the mTLS listener apid accepts an `IngestGuestSpans` or `IngestGuestLogs`
frame only when its instance belongs to the frame's app and deployment, the
app to the frame's account, and the instance runs on the node the caller's
certificate names, or ran there before it migrated
(`MigrationInstanceByID`). Otherwise:

- another node's, an unknown or a non-UUID instance, or a mismatched app,
  deployment or account, answers `invalid`, which vmmd turns into a permanent
  refusal so the SDK does not retry;
- a certificate that names no registered node answers `Unauthenticated`;
- a failed lookup answers `unavailable`, so the SDK retries.

Decisions are cached per node and principal: an accepted one for a minute, a
refusal for five seconds (a migrating instance's new node may export before
its row names it), at most 50,000 entries. A steady exporter therefore costs
no database read per frame. The local Unix socket (single box) and an apid
without a node resolver are unchanged. The code is
`pkg/apid/receivers/guest_ingest_binding.go`, wired in apidserver beside the
runtime log binding.

### Consequences

- No compute node certificate can write another node's apps' guest spans or
  logs.
- gatewayd-internal's `WriteSpansSummary` and request telemetry stay unbound
  by design: a gateway routes every app's traffic, so its telemetry is not
  tied to instances on its own node.
- Refused frames log a warning once per cache window, naming the node and
  instance.

### Validation

Unit (`pkg/apid/receivers`, `-race`): own and migrated instances accepted;
another node's instance, another deployment, app or account, an unknown and a
non-UUID instance refused, for spans and logs; an unregistered node
`Unauthenticated`; local socket and unbound apid unchanged; cache hit, expiry,
refusal expiry after migration, lookup errors not cached, and the bound.

Split-box path (2026-10-30, `gregale-internal-test-1`, nested KVM, revision
4195bf562a): `TestGuestTracingSplitBoxMetal` passed. apid opened its private
mTLS listener on loopback TCP with the node verifier on; vmmd had no local
spans socket and sent the guest exports with an `apid-client` leaf whose CN
is the instance's compute node. The app's `SELECT orders` span reached the
request evidence after a snapshot-restore wake. With real certificates, apid
then answered `invalid` to spans and logs from that leaf for an instance its
node does not run and for its running instance under another account, and
refused a leaf whose CN names no compute node. Leakcheck clean. This covers
§4's split-box mTLS path on one host; only the network distance differs from
two machines.

The run found that an apid started without `apid.toml` ignored
`FAAS_NODE_NAME`, so it never built the node verifier and the binding stayed
off. `LoadConfig` now applies it on that path too, as it already did the role
and the listener's TLS paths. Production apid reads a TOML file and was not
affected.

## Amendment (2026-11-01): vmmd bounds trace streams per VM

### Context

§4 says vmmd "bounds concurrency". It did so with one node-wide limit of
`TraceMaxConcurrentUploads` (4) slots, taken when a stream was accepted and
held while vmmd read the frame, for up to `TraceTransportTimeout` (2 s). A
guest that opened four streams to port 1041 and sent nothing held every slot,
so every other VM on the node had its exports refused as `limited` for as long
as it kept doing so (2026-10-31 logs/traces audit, T7). Each frame also read
the app row from Postgres.

### Decision

- A VM holds at most `TraceMaxConcurrentUploads` streams, counted from accept,
  the same bound guest-init's bridge applies. A stalled guest stalls only its
  own exports.
- vmmd reads the frame, within the unchanged size and time bounds, before it
  takes one of the node's `TraceMaxConcurrentForwards` (16) forward slots. The
  forward slot covers only the app check and the apid RPC. A refusal at either
  bound acks `limited`, as before.
- The app check (account and `tracing.enabled`) is cached per app for 10 s;
  lookup errors are not cached. Turning tracing off reaches the broker within
  that window.

Frames being read are not bounded node-wide: a VM can pin at most
4 × 512 KiB for 2 s, less than the 10 MiB log ring vmmd already keeps per
live instance. A node-wide read cap would bring back the cross-tenant stall at
a higher VM count.

### Validation

Unit (`cmd/vmmd`, `TestTraceBroker`): four stalled streams from one VM refuse
that VM's fifth while another VM's frame is forwarded; a full node refuses a
complete frame as `limited` without forwarding it; the app lookup is reused
until its entry expires and a failed lookup is retried.

## Amendment (2026-12-24): functions and apps with their own root filesystem

### Context

Two production functions with tracing on had 445 stored requests and no span.
§3 left two gaps:

- **Functions.** The runner hands each request to the Node or Python worker
  over stdin, so no HTTP instrumentation sees an inbound request. The handler's
  dependency spans each started a trace of their own and matched no
  `request_telemetry` row.
- **Apps with their own root filesystem.** Only runner images carry
  `/opt/gregale/tracing`. A Dockerfile build, an image or an upstream base has
  none, and guest-init skipped the preload without a word.

### Decision

- The bootstraps register a per-request hook:
  `globalThis[Symbol.for("gregale.tracing.functionRequest.v1")]` in Node and
  the module `_gregale_function_tracing` in Python. `pkg/fnadapter` serves every
  request, workflow call and streamed body inside it. The hook opens a server
  span under the request's `traceparent`. Without the hook, the adapters behave
  as before, so an adapter and a base image of different releases work together.
- guest-init embeds the Node bootstrap as one bundled file, about 0.6 MB
  compressed and 2.4 MB written to `/run`. It is written only when tracing is on
  and the image has no bootstrap of its own. `make tracing-bundle` builds it
  from the runner images' lockfile. A loader catches any failure to load it: a
  Node older than 18 cannot parse the bundle and runs untraced.
- Python on such apps is not covered. Its set is about 18 MB unpacked, with
  native wheels tied to one interpreter and libc; the docs say how to install
  OpenTelemetry in the app instead.

### Rejected

- **Add the bundle to each app layer from imaged.** The installed Node packages
  are 111 MB, close to the 130 MB fleet snapshot target.

### Validation

Unit: `pkg/fnadapter` serves requests inside the hook (Node; Python sync and
async; one and several requests per worker); `guest/init` starts the bundle with
no packages on disk and survives one that does not parse. Local end-to-end with
the pinned packages, outside a VM: function dependency and server spans carry
the request's trace ID and the failed request's span has error status; an
Express and `pg` app, as CommonJS and as an ES module, gets the same spans from
the bundle as from the installed packages.

Pending: both paths inside a microVM on the native KVM host, and on production
after a release.

## Amendment 2026-12-26: spans leave before the idle pause

The first production run of `TestAutomaticTracing` recorded no span for any of
its three apps. There were two causes:

- **Old runner images.** v0.1.18-rc.423 shipped the function adapters and
  guest-init of the amendment above with runner images from before it.
  `release.yml` finds the images by the newest commit that touched their inputs,
  and its list omitted `guest/tracing`. The list now has it, and
  `scripts/ci/release_runtime_inputs_test.py` fails when a runner Dockerfile
  copies a file the list omits.
- **The idle pause.** The idle ladder (ADR-20261107122928) stops a VM's vCPUs 1 s
  after its last request. OTel SDKs send spans every 5 s, so the newest requests
  had no spans until another request resumed the VM. guest-init now sets
  `OTEL_BSP_SCHEDULE_DELAY` and `OTEL_BLRP_SCHEDULE_DELAY` to
  `api.TraceFlushDelayMillis` (half the pause delay, 500 ms), unless the app sets
  them. With the bundled bootstrap, one request's spans left 485 ms after its
  response instead of 4,989 ms.

A busy instance sends at most 120 trace exports a minute, against 1,000 a minute
per account on Hobby. Metric exports keep the SDKs' 60 s interval: the SDK keeps
the values and sends them once the VM runs again.
