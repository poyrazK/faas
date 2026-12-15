# Application scenario tests

By default, `gregale test` deploys source into expiring developer sessions and runs
declarative HTTP checks or repository-owned assertion commands through its
public Gregale URL. Each lifecycle
profile gets a distinct run and, when requested, isolated managed PostgreSQL
databases. The CLI destroys the sessions after the test, including after an
assertion failure. The server lease is a backstop if the CLI process disappears:
it lasts the scenario timeout plus 30 minutes (at least one hour), after which
the platform removes the sessions together with their PostgreSQL databases and
buckets.
Each run registers a private service namespace. A service call from a test app
can only resolve a workload in that run; a missing name cannot reach a
production app.
The runner opens the platform's account-key and public-URL auth gates on each
expiring workload before deployment. This prevents plan defaults from rejecting
customer test requests at the edge. The primary app can instead require
Gregale consumer keys with `consumer_auth_mode: required`; application-owned
authentication remains the application's responsibility.

### Before you start

- Scenario tests are in beta on every plan; no opt-in is needed. Beta notes
  are at the [end of this page](#beta-notes).
- Each workload in a run (the app plus every `services` entry) uses one
  developer app slot while the run is live: Free 1, Hobby 2, Pro 5, Scale 10.
  `gregale test --scenario NAME --preflight` reports whether the scenario fits
  and, when it does not, whether to stop existing sessions (`gregale dev list`,
  then `gregale dev --stop`) or remove services.
- The deploy output of each workload is collapsed to one line; a failed deploy
  prints its last 40 lines. Pass `--verbose` to stream the full output.
- `--report`, `--junit` and `--html` files are left out of the uploaded source,
  even when they are written inside the project directory.
- A failed run prints a `gregale test replay` command when you saved a
  `--report`; see [Replaying a failed isolated run](#replaying-a-failed-isolated-run).
- Secrets cannot set names the platform sets in every workload: `PORT` and the
  app identity variables such as `FAAS_APP_ID`.
- Service names must be valid workload slugs and cannot equal the project name.
  In a scenario with restart steps a service also cannot be named `app`, which
  restart steps use for the primary workload. Restart steps accept either `app`
  or the project name.

## Guides

- [Write HTTP and gRPC scenario steps](scenario-tests-http-steps.md)
- [Test a local app with gregale test](scenario-tests-local.md)
- [Load test an app with gregale test](scenario-tests-load.md)
- [Inject dependency faults into a scenario](scenario-tests-dependency-faults.md)
- [Stage faults and check recovery](scenario-tests-staged-faults.md)
- [Run named suites in CI](scenario-tests-suites.md)
- [Rehearse two revisions before you deploy](scenario-tests-rehearse.md)
- [Run real-VM lifecycle tests](scenario-tests-lifecycle.md)
- [Assert recovery during dependency faults](scenario-tests-recovery.md)
- [Limit retries and connection attempts](scenario-tests-retry-limits.md)
- [Diagnose and minimize a recovery failure](scenario-tests-minimize.md)
- [Compare recovery across runs, sweeps and repeated outages](scenario-tests-degradation.md)
- [Run seeded fault campaigns](scenario-tests-campaigns.md)
- [Gate CI on campaign coverage and recovery](scenario-tests-campaign-gates.md)

## Scenario-scoped chaos

Real-VM scenarios can inject bounded faults into Gregale-managed HTTP service
calls, private service-name DNS lookups and TCP connections between workloads
registered in the same test run. Rules arm after the selected lifecycle profile
is prepared, staged scenarios can arm and clear them between steps, and plans
expire automatically. See [Inject dependency faults into a
scenario](scenario-tests-dependency-faults.md).

### HTTP rate limiting and Retry-After

`http_status` accepts 429 or 500–599. For 429 and 503, `retry_after` (1s–30s)
adds a standard `Retry-After` header. See [HTTP rate limiting and
Retry-After](scenario-tests-dependency-faults.md#http-rate-limiting-and-retry-after).

### Malformed and truncated HTTP bodies

`http_malformed_json` and `http_truncated_body` return a synthetic HTTP 200 with
invalid JSON or a body shorter than its `Content-Length`, without calling the
dependency. See [Malformed and truncated HTTP
bodies](scenario-tests-dependency-faults.md#malformed-and-truncated-http-bodies).

### Lose an HTTP response after dependency execution

`http_response_lost` lets the dependency execute, then makes its successful
response incomplete. See [Lose an HTTP response after dependency
execution](scenario-tests-dependency-faults.md#lose-an-http-response-after-dependency-execution).

### Private service DNS faults

DNS rules make a private service name stop resolving or resolve slowly for new
lookups, optionally for one caller. See [Private service DNS
faults](scenario-tests-dependency-faults.md#private-service-dns-faults).

### TCP dependencies

Declare private TCP listeners with `tcp_ports`, use the built-in `tcp-echo` and
`tcp-relay` fixtures, and fault TCP connections between workloads. See [TCP
dependencies](scenario-tests-dependency-faults.md#tcp-dependencies).

### External dependencies through a relay

A relay is an isolated test service with a fixed upstream. Point the app at the
relay and target its private listener to fault an external dependency. See
[External dependencies through a
relay](scenario-tests-dependency-faults.md#external-dependencies-through-a-relay).

### Staged fault and recovery checks

Staged scenarios arm and clear faults between steps and check how the app
recovers. The [checkout resilience
starter](../examples/scenario-checkout/README.md) is a complete example. See
[Stage faults and check
recovery](scenario-tests-staged-faults.md#staged-fault-and-recovery-checks).

#### Restart a staged workload

A `restart` step cold-replaces the primary workload or a declared service after
baseline, waits for a durable completion receipt, then checks read-only probes.
See [Restart a staged
workload](scenario-tests-staged-faults.md#restart-a-staged-workload).

### Timed fault phases during one load run

`load.chaos_schedule` changes faults in timed phases while traffic keeps
running. A schedule starts and ends with a no-fault phase and has at most 20
phases. See [Timed fault phases during one load
run](scenario-tests-staged-faults.md#timed-fault-phases-during-one-load-run).

## Named suites

Declare `suites` to run a smoke or regression selection of 1–100 scenarios in
one command. Members run in order, each with its own engine, real-VM profile
and dataset. See [Run named suites in CI](scenario-tests-suites.md).

### Generate a GitHub Actions workflow

`gregale test ci init` creates `.github/workflows/gregale-test.yml` and a
comparison budget from a declared suite. See [Generate a GitHub Actions
workflow](scenario-tests-suites.md#generate-a-github-actions-workflow).

### Compare two saved reports offline

`gregale test compare` pairs two saved JSON reports by scenario, engine,
profile, case and attempt, and shows status, timing and load changes without
starting anything. See [Compare two saved reports
offline](scenario-tests-suites.md#compare-two-saved-reports-offline).

### Compare declared application behavior

Opt a scenario into `behavior` collection so `gregale test compare` can compare
application-reported outcomes across executions. See [Compare declared
application
behavior](scenario-tests-rehearse.md#compare-declared-application-behavior).

### Rehearse two Git revisions

`gregale test rehearse` runs one reviewed behavior scenario against two local
Git revisions, each resolved once to an immutable commit. See [Rehearse two Git
revisions](scenario-tests-rehearse.md#rehearse-two-git-revisions).

### Compare efficiency under the same load

A warm real-VM rehearsal can compare two revisions' efficiency under the same
open-loop load. See [Compare efficiency under the same
load](scenario-tests-rehearse.md#compare-efficiency-under-the-same-load).

#### Check a compute regression budget

An advisory compute budget first measures baseline-against-baseline variation,
then compares the candidate in alternating pairs. See [Check a compute
regression
budget](scenario-tests-rehearse.md#check-a-compute-regression-budget).

### Capture managed webhook actions

Declare `actions: {webhooks: capture}` to capture managed webhook intents in
real-VM scenarios, including `gregale test rehearse`. Local and simulated
engines reject it. See [Capture managed webhook
actions](scenario-tests-rehearse.md#capture-managed-webhook-actions).

### Contain serving-VM outbound traffic

Rehearsal containment version 1 is not available on Gregale's hosted platform
yet; a scenario that declares it is refused at registration:

```yaml
actions:
  webhooks: capture
  network: contained
```

Registration must echo `network_mode: contained`
before the runner deploys anything; every VM must also acknowledge the exact run
before the scheduler accepts its boot. An older runtime refuses the dedicated
boot methods. Policy read or firewall installation failures stop boot/resume.

This profile allows published app requests and private HTTP calls to active,
contained members of the same run through TCP 10081 (for example,
`http://worker.svc.gregale:10081/import`). Rehearsal DNS is transparently
redirected to a private-only resolver, including before the app becomes ready;
it never uses a public upstream. Direct HTTP/HTTPS, SMTP, public DNS, private-network
routes, direct service TCP, aliases, development tunnels and operator egress
exceptions are blocked. Host-mediated live outbound relay and federated identity
are refused as well; the IP firewall alone cannot contain those channels. Guest
event publishes are captured into the run (see above).

Queue sends and delayed tasks use a run-local platform API. The scheduler sets
`GREGALE_API_URL=http://api.svc.gregale:10081` for every contained boot and
command, so a client configured from that variable keeps working unchanged:

```js
const client = new FaaSClient(process.env.GREGALE_API_URL, { token: process.env.GREGALE_TOKEN });
```

`POST /v1/apps/{slug}/queues/send` and `POST /v1/apps/{slug}/delayed-tasks` are
validated like the public API. They answer `201` with
`X-Gregale-Rehearsal: captured`, and are recorded as run evidence instead of
being enqueued. The target is named by workload for a member of the same run and
by slug otherwise. A delayed task compares by its `delay_seconds`, or only as
`absolute` when it gives `scheduled_at`.

Sealed snapshots carry `queue_capture_version: 1` and `queue_messages`.
Requests compare as a multiset per workload, kind, target and queue, by
schedule and canonical request body, so a duplicate or missing send fails the
comparison. Captured messages are not delivered, even to a run member; drive a
consumer from the recipe.

More than 256 requests or a body over 64 KiB make the evidence incomplete.
Requests after sealing are refused with `409`. A customer *secret* named
`GREGALE_API_URL` overrides the platform value and stays blocked.

The inbox (`POST /v1/apps/{slug}/inbox`), asynchronous invokes
(`POST /v1/apps/{slug}/invoke/async`) and organization-scoped queue sends are
captured the same way; an async invoke compares by method, path, payload and
options, and a deadline only by its presence. The run can read back what it
captured, in the public API's shapes: `GET /v1/invocations/{id}`,
`/v1/delayed-tasks/{id}`, `/v1/workflows/runs/{id}` and
`/v1/events/receipt`. Captured work never runs, so it stays `pending` and an
event receipt has no recipients; anything the run did not capture is not found.

The same endpoint captures workflow calls:
`POST /v1/apps/{slug}/workflows/{name}/runs` and
`POST /v1/workflows/runs/{id}/events`. A start answers `201` with a run in
status `pending`; an event answers `200 received`. Neither runs anything.
Idempotency keys replay as in production. An event to a run the rehearsal
started is named by its starter, workflow and start order
(`run:primary/workload:billing/invoice#2`), so "the second invoice run" compares
across runs. Sealed snapshots carry `platform_capture_version: 1` and
`platform_calls`, compared per workload, kind, target and name by canonical
content. Workflow definitions, plan gates and run status are not checked; a
captured run reads back as `pending`.

Realtime channel publishes and backend signals are captured the same way:
`…/realtime/endpoints/{id}/channels/{channel}/publish`, `…/signals` and
`…/activity-scopes/{scope}/signals`. They are validated like the public API and
never delivered. A publish answers with no subscribers; a retained publish
gets no history sequence. A run member's endpoint is named by workload and
creation order (`workload:chat/endpoint#1`), so preview endpoint IDs never
compare. `publish-batch`, publisher-credential publishes and realtime reads are
not served.

Database and object-store access require future isolated adapters. Ordinary app tasks,
live migration, managed application-standard native admission and GitOps
qualification remain unsupported for contained apps. Explicit
[contained rehearsal commands](#execute-rehearsal-commands-in-microvms) extend the
boundary to deployment-attached command VMs. A candidate's own release command,
for example a database migration, runs the same way: it executes as the run's
pinned contained command against the isolated fixtures before the deployment
primes. Where contained commands are unavailable, the candidate fails with
`release_phase_unavailable` rather than waiting. Builds, other job VMs and standalone Runs remain outside this boundary.

The receipt records `actions.network: contained`; comparisons with a different
network policy are inconclusive. Blocked requests are not simulated or captured
as business intents. Without simulation fixtures, the sealed action snapshot
compares managed webhook intent. A passing result does not establish complete asynchronous drain
or coverage of every integration.

### Simulate HTTP and email actions

Contained serving apps can use declared fixtures through the managed outbound
relay. Simulation is not available on Gregale's hosted platform yet. Add this
to a scenario whose main workload is `import-api`:

```yaml
actions:
  webhooks: capture
  network: contained
  simulation:
    version: 1
    fixtures:
      - workload: import-api
        name: notification
        integration: email
        adapter: resend
        method: POST
        path: /emails
        capture_fields: [to, subject]
        responses:
          - fault: timeout
            delay_ms: 200
          - status: 200
            body: '{"id":"simulated-email-1"}'
      - workload: import-api
        name: import-service
        integration: imports
        adapter: http
        method: POST
        path: /imports
        capture_fields: [order_id]
        responses:
          - status: 429
            retry_after_seconds: 1
            body: '{"error":"rate_limit"}'
          - status: 200
            body: '{"ok":true}'
```

The application calls `GREGALE_OUTBOUND_URL + "/i/email/emails"` for the Resend
wire API, or configures a compatible integration client's base URL as
`GREGALE_OUTBOUND_URL + "/i/email"`. Supply fixture request content and a stable
`Idempotency-Key`. These logical integration names do not require a live provider
configuration. The simulator has no provider transport or credentials.

The HTTP adapter accepts bounded JSON-object requests at exact declared routes.
The Resend adapter requires `from`, `to`, `subject`, and `text` or `html` on
`POST /emails`. It returns the explicit JSON response in the fixture. Headers,
query strings, SMTP and direct calls to provider URLs are outside this adapter.
Other integrations can use declared HTTP fixtures within this contract; this is
not a claim of complete provider or SDK compatibility.

Response lists advance separately for each fixture and idempotency key; the
final response repeats. Without a key, calls share that fixture's sequence.
Timeout fixtures wait for the bounded delay then close the connection; the
application's deadline determines whether it observes timeout or connection
closure. Disconnect faults close immediately unless a delay is declared.

Registration negotiates action evidence version 2 and acknowledges the canonical
fixture digest before deployment. Reports use scope
`managed_webhooks_and_simulated_outbound` and keep webhook intents and simulated
attempts distinct. Every attempt retains its ordinal, hashed idempotency key,
canonical request digest, declared payload fields and injected outcome. Exact
request digests also compare fields excluded from payload display; no arbitrary
headers or unselected body content are stored. Selected nested fields are retained
in full. Runtime IDs and interleaving between independent groups are ignored.

Unknown or invalid relay calls make evidence incomplete. Storage errors refuse
admission; interrupted requests and protocol overflow cannot pass. Sealing waits
for pending simulations. Recipes must also wait for application completion:
arbitrary timers and external queues have no general drain guarantee, and late
calls are refused after sealing. An extra simulated attempt is evidence of an
extra request, not proof that a real provider delivered an email twice.

Simulation registration also requires `recorder_version: 1` acknowledgement
before deployment. The platform opens a durable recorder before each serving VM starts
and records each host relay request before contacting the broker. Sealing first
waits for supported managed work, then fences new relay admission and requires
the owning recorders to shut down their HTTP connections and acknowledge all
request receipts. A missing owner, rejected broker connection, or storage failure
cannot establish a passing empty inventory. Pending receipts exhaust the bounded
collector and produce inconclusive evidence; failed sessions make it incomplete.
The snapshot includes recorder version, session count and pending/incomplete
session counts. Keep the tested VM alive until collection completes; retiring
it before its closing acknowledgement currently makes the rehearsal incomplete.

This covers requests received by the host relay. Assert application and
integration outcomes in the recipe, including client failures before that
boundary and expected injected faults. General external queues and timers still
need application completion checks. Host shell commands and separate job/Run
executions do not acquire this serving-VM recorder coverage.

Bounds are 64 fixtures/64 KiB per plan, 16 responses per fixture, 8 KiB response
bodies, 2-second delays, 64 KiB request bodies, 256 attempts, 256 recorder
sessions and 256 request obligations per run. Existing
combined payload and snapshot bounds still apply.

### Execute rehearsal commands in microVMs

Opt in on a behavior scenario that already declares contained action simulation:

```yaml
command_execution:
  version: 1
  runtime: contained
  env: {IMPORT_MODE: fixture}
command: [node, tests/import-and-observe.mjs]
checks:
  - name: serving-app
    method: GET
    path: /status
    expect: {status: 200}
```

Use `--engine real-vm --profile warm`, or the separately qualified cold profile
below. Registration requires `command_version: 1`
before configuration or source deployment. Contained commands are not available
on Gregale's hosted platform yet.

Every `setup`, `trigger`, assertion `command` and `cleanup` runs in a fresh
app-task microVM pinned to that run's deployment. There is no host fallback.
The reviewed `behavior.fixtures` and `behavior.observers` are overlaid as regular
files beneath the app working directory. Each command starts with the deployment
filesystem; changes made by a preceding command do not persist. Supply the whole
observation document from the final observer command.

The command inherits the deployment-scoped environment and sealed secrets, plus
explicit `command_execution.env` values and generated `GREGALE_TEST_*` variables.
The CLI host environment and account token are not forwarded. Explicit values
and input files are retained in task intent; keep credentials in the existing
sealed deployment environment. `GREGALE_TEST_URL` and service URL variables name
same-run private HTTP services, for example `http://import-api.svc.gregale:10081`.
The behavior and trigger output variables point to guest-private files. Their
bounded contents return in the command receipt and feed the existing validators.
These observations retain application-reported provenance.

Version 1 supports warm and explicitly enrolled cold runs with a native HTTP request or check for serving-app
lifecycle evidence. Local/simulated engines, staged steps, resilience, load, TCP,
ordinary Postgres bindings, buckets, consumer credentials and token-bearing built-in fixtures are refused.
The explicit PostgreSQL fixture adapter below has its own containment and evidence
contract. The object fixture adapter below is also explicit. Restore/resume command
comparisons remain unsupported. Ordinary scheduler concurrency, RAM and account quotas apply to the
additional VM; the workload-minute estimate includes its capacity and cleanup.

Inputs are limited to 32 files/8 KiB and a 15 KiB command envelope. Combined
stdout/stderr is bounded to 8 KiB, behavior output to 24 KiB, trigger values to
4 KiB, and the receipt to 64 KiB. Overflow, malformed or foreign receipts, missing
completion, cancellation and timeout cannot pass. The JSON report's `commands`
list records each task, stage, deployment, input/receipt hashes, exit and bounded
output. Output hashes bind receipt bytes; they do not compare runtime identifiers
between revisions.

A leased command network identity enables private calls without making the task
VM a serving target. It is revoked before address release and on a host restart.
If revocation storage is unavailable, cleanup retains the address reservation.
Exit zero alone is insufficient: the host must stop relay admission, join handlers,
confirm VM cleanup and persist the exact command retirement receipt before the
command can succeed. Sealing also counts queued and failed commands, so a
missing recorder cannot become a passing empty action inventory. Behavior is
collected before cleanup commands; action sealing follows their completion.
Detached processes are terminated with the command VM. The explicit managed-worker
adapter below tracks supported async work; other delegation still needs recipe
completion checks and assertions for failures before the host relay.

### Observe isolated PostgreSQL effects

Add `postgres_fixture` to a warm, contained command scenario:

```yaml
postgres_fixture:
  version: 1
  fixture: tests/import-fixture.sql
  max_lock_wait_ms: 250
  tables:
    - schema: public
      name: imports
      columns: [external_id, state]
```

The SQL file is separate from `behavior.fixtures`; it is executed by the platform
under a generated, unprivileged database login. It is not uploaded as command
argv or executed on the CLI host. An example fixture is:

```sql
CREATE TABLE public.imports (external_id text NOT NULL, state text NOT NULL);
INSERT INTO public.imports VALUES ('seed-item', 'ready');
```

Gregale creates a fresh database and login for each revision before deployment,
captures the initial selected rows directly using the restricted login, and injects `DATABASE_URL` into the
deployment's sealed ephemeral secrets. Commands and serving instances of the
primary workload share this run's database. Explicit `DATABASE_URL` overrides
are refused; sibling services receive database credentials only through explicit
`managed_work` capabilities, described below.
The private PostgreSQL proxy accepts only a live same-run
execution and the generated database/login. It has no arbitrary destination,
production URL or managed-binding fallback. Fixture SQL must contain sanitized
data and no credentials. `test rehearse` pins the trusted SQL file alongside the
recipe and observer inputs; both sides must have the same fixture hash and the
same independently observed initial-data hash.

After commands finish and supported actions seal, the collector fences new
connections, disables the database, checks for unfinished SQL, terminates
retained connections, captures final committed rows and confirms database/login
deletion. Recipe `cleanup` commands are refused for this adapter; Gregale owns
fixture cleanup. A lost creation response still triggers cleanup. Durable
journals expire after 15 minutes and are reaped when the collector is running,
including with new fixture admission disabled. Journals pin the cluster and local endpoint; a changed backend cannot acknowledge cleanup of an older fixture. Active journals block owner purging until cleanup is confirmed. A new process can clean old
resources but cannot adopt their observations into a passing receipt.

The report's `postgres` section has `platform_postgres_collector` provenance,
run/app/deployment identities, fixture/contract/initial-data hashes, initial and
final rows, inserted/deleted row multisets, sampled lock waits and confirmed
cleanup. Duplicate rows retain their multiplicity. An update appears as one
deleted row and one inserted row. JSON, text, Markdown and HTML comparisons have
a separate PostgreSQL result; any changed row effects or exceeded lock budget
fails comparison. Missing evidence, different starting data, a failed command,
unfinished SQL, collector loss or unconfirmed cleanup is inconclusive.

Version 1 supports one fixture database per run on a dedicated, local PostgreSQL
16+ cluster, 1–16 ordinary persistent `public` tables, 1–32 selected columns per
table, and at most 1000 rows per table. Declared tables must be ordinary
persistent tables whose selected columns have built-in scalar types; other
relations (up to 64 in total) and columns appear in the schema inventory below.
Forced row-security filtering and additional extensions are refused. Select only stable, non-sensitive columns; omitted
columns, sequence counters, schema/index differences and intermediate statements
are outside the comparison scope. SQL fixtures are bounded to 64 KiB; each
snapshot to 256 KiB and the full evidence document to 1 MiB. Overflow cannot pass.
The collector samples lock waits approximately every 50ms; short waits may be
missed. A command or startup migration failure remains a failed execution with
its existing task/deployment diagnostics.

A deployment's release command runs against this fixture as the run's contained
release, before the candidate primes. Declared tables compare row by row.

The collector also seals a schema inventory. It covers every relation (with column types), index, constraint, user type, function and trigger, and a bounded row count for each undeclared table. A migration that creates tables, types or indexes is therefore compared as `schema_changes` rather than refused.

Two limits remain:
- Extensions, views replacing declared tables and forced row security are still refused.
- An intended migration still reports `failed`, with the exact schema differences listed. Arbitrary detached work and external
queues still require explicit recipe completion checks.

The adapter is **not available on Gregale's hosted platform yet**. Port 10083 is
private on the service bridge; plaintext PostgreSQL stays on the local fixture
path and inside the VM network boundary. TLS-required clients, protocol
cancellation packets and production snapshots are unsupported.

### Observe isolated object-storage effects

Add `objects_fixture` to a warm, contained command scenario that already has
behavior observations and action simulation:

```yaml
objects_fixture:
  version: 1
  bucket: imports
  fixtures:
    - key: customers/seed/source.csv
      file: tests/source.csv
      content_type: text/csv
      metadata: {owner: seed-customer}
```

Use `fixtures: []` for an empty starting bucket. Use sanitized files without
credentials; they may contain binary data.
They are read once before allocation, cannot traverse symlinks, and are separate
from the command input files and their 8 KiB bound. `test rehearse` captures the
trusted fixture bytes with the recipe and supplies them to both revisions.

Namespace creation waits for the qualified private gateway to acknowledge ownership
before deployment. Replacing or losing that collector makes an old capture window
inconclusive, including when no mutation rows were recorded. The initial rollout
requires a single qualified private gateway placement.

Each run receives a fresh namespace in dedicated rehearsal tables. This is an
S3 fixture simulator, with no connection to managed buckets or a production
provider. The primary app and its contained commands receive five sealed
ephemeral secrets: `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_REGION`,
`AWS_ENDPOINT_URL_S3`, and `S3_BUCKET`. Use the supplied endpoint explicitly if
your SDK does not read `AWS_ENDPOINT_URL_S3`, and enable path-style addressing.
These values cannot be overridden in the scenario or command environment.
Sibling services receive bindings only through explicit `managed_work` capabilities
below. Do not combine the
adapter with ordinary `buckets` or recipe cleanup commands; Gregale owns cleanup.
It can be combined with the isolated PostgreSQL fixture adapter.

The private bridge endpoint on port 10084 resolves the live caller and deployment
for every request, verifies the namespace's SigV4 credentials, and checks the
retained run policy under the action closing lock before admission. It never
forwards a request to another storage endpoint. Ordinary VMs gain no new port
permission. Customer object keys are names within the isolated namespace; they
are never host filesystem paths.

Supported operations are header-signed, path-style PutObject, GetObject,
HeadObject, DeleteObject, HeadBucket, and ListObjectsV2 with an optional prefix.
Listing returns the complete bounded inventory; pagination, delimiters, and
`max-keys` below 32 are unsupported. Use ordinary, nonstreaming request bodies.
For the AWS Go SDK, set `RequestChecksumCalculation` and
`ResponseChecksumValidation` to `WhenRequired` to avoid automatic streaming
trailers and checksum-mode requests. Content-MD5 and explicit SHA-256, CRC32 or
CRC32C upload checksums are verified. Multipart, copy, presigned URLs, versions,
tags, encryption controls, range/conditional requests, caching metadata, storage
notifications and other provider features are refused and make collection
incomplete. This scope does not qualify production-provider behavior or collect
arbitrary guest filesystem writes.

The platform durably admits each request before reading its upload body. A
successful mutation and its receipt commit together. Repeated PUTs and DELETEs
remain separate receipts, including writes whose final contents are identical.
At collection, new requests are fenced and admitted requests have at most five
seconds to finish. Mutation receipts use completion order, so concurrent writes
are replayed in the order they changed storage. The original collector must acknowledge the closed capture window before final
collection; a replacement cannot adopt it. The collector hashes every final
object directly and publishes evidence in the same transaction that removes all
object bodies. Lost requests, unsupported operations, changed deployments,
expired namespaces, exceeded bounds and failed cleanup cannot pass. Cleanup is
idempotent after an ambiguous response. Fixed 14-minute resource expiries and a
platform reaper bound abandoned resources; cleanup remains active when admission is
disabled. Active journals block owner purging until cleanup; terminal journals
follow owner retention.

The JSON report's `objects` evidence has `platform_object_collector` provenance,
run/app/deployment/resource/collector identity, its closing acknowledgement, fixture and contract hashes, initial/final
inventories, mutation receipts and confirmed cleanup. Inventories include keys,
sizes, SHA-256 digests, content types and bounded user metadata, without content
or credentials. JSON, text, Markdown and HTML comparisons report a separate
object-storage result. They compare the final inventory and the multiset of
mutation attempts. Thus a second identical upload fails comparison even if all
final objects match. Ordering across independent operations and intermediate
read timing are outside this comparison scope. Calls that never reach the private
listener need explicit application outcome assertions. Collector storage or identity
lookup errors make the listener incarnation fail closed until it is restarted.
General detached workers still
need explicit completion checks in the recipe.

Version 1 permits one bucket, 32 current objects, 64 KiB per object, 256 KiB of
current content, eight metadata entries per object and 256 requests per run.
Evidence is bounded to 1 MiB. These are format bounds; existing account and app
quotas still apply.

The adapter is **not available on Gregale's hosted platform yet**. No provider
credentials or customer endpoint are involved.

## Native HTTP workflows

Declare `requests` and `checks` directly for common API tests. They run in
order around `wait_for`, and `as` sends a short-lived consumer key. See [Native
HTTP workflows](scenario-tests-http-steps.md#native-http-workflows).

## gRPC steps

A request or check can call a gRPC method (`package.Service/Method`) using
`.proto` files or server reflection. See [gRPC
steps](scenario-tests-http-steps.md#grpc-steps).

## Local HTTP tests and case data

The `local` engine sends the same native requests and checks to an app on
`localhost`, either started from the manifest or reached with `--base-url`. It
needs no platform login and provisions nothing. See [Local HTTP tests and case
data](scenario-tests-local.md#local-http-tests-and-case-data).

### Rehearse managed async workers

Add `managed_work` to a contained-command scenario to share fixtures with declared
workers and collect durable completion evidence. The initial adapter supports
Gregale managed HTTP async routes. Each revision receives fresh resources with
identical pinned initial data; participants share resources within that revision.

For an existing behavior scenario named `import-api`, with the PostgreSQL and
object fixture adapters above, declare:

```yaml
services:
  worker:
    source: ./worker
    async_routes:
      - path: /import
        methods: [POST]
        retry_policy: {max_attempts: 3, base_seconds: 1, max_seconds: 2}
managed_work:
  version: 1
  primary: import-api
  participants:
    - workload: import-api
      postgres: read_write
      objects: read_write
    - workload: worker
      async: true
      postgres: read_write
      objects: read_write
```

List every enrolled workload, including services with no resource permissions.
The primary must own declared fixtures with `read_write`; at least one sibling
must have `async: true` and declared async routes. A service with no resource
capability gets no fixture credentials. PostgreSQL supports `read_write`,
`task_runtime` and `task_observer` on this fixture database. Object access
supports `read` and `read_write` on this fixture namespace. Declared workers
get distinct database logins and workload-bound object credentials. Ordinary
provider bindings and account tokens are never copied. Service secrets cannot
override these bindings.

For a Task fixture, seed the required Task tables in `public` using the
fixture SQL. Keep the primary on `read_write` as the sole migration owner.
Give a worker `postgres: task_runtime` and an observer workload
`postgres: task_observer`. Both receive their own `DATABASE_URL` for the
disposable fixture. The runtime can read its Task tables and write queue
state. The observer can only read the Task inspection tables. Neither
login is a member of the migration owner role or can create schema objects.
A Task role cannot be combined with another `read_write` participant or
with `postgres_fault`. These grants describe the seeded fixture. Recheck
permissions after any migration that changes them.

An authorized private call to `http://worker.svc.gregale:10081/import` now follows
the worker's enabled async route path/method/header rules and returns the ordinary
202 invocation receipt without waking the worker inline. The existing scheduler
then dispatches the admitted job and its configured retries. Admission strips
credential and platform headers using the existing async-route contract. Routes
with advanced match expressions, callbacks, release overrides or upgrades are
outside this adapter. Ordinary HTTP routes such as `/status` retain their serving
behavior. Public async admission also participates in the durable work journal.

Sealing closes admission to new jobs before checking completion. Admitted jobs
and retries retain fixture access while draining. The platform records each
job's workload, deployment, payload digest, dispatch instance and attempt outcome.
After work settles, recorder owners must acknowledge closing before database,
object and external-effect collectors can publish complete evidence. Each declared
async worker must execute at least one job; an idle queue alone is insufficient.

Admission during closing is durably cancelled and makes evidence incomplete; the
private ingress returns a conflict. New writes after sealing are rejected. A
cancelled job, an unknown or lost attempt, replacement deployment, missing worker,
missing recorder acknowledgement, journal loss or unfinished retry cannot pass.
Requests rejected before durable admission are outside the job inventory; assert
expected HTTP outcomes in the recipe. The existing collection deadline is ten
seconds after the recipe finishes. Use
explicit outcome assertions or invocation waits when the operation needs longer;
unsettled work at the deadline is inconclusive. New child work must be admitted
before collection starts. Arbitrary external queues, cron, trigger records,
customer timers and detached processes are outside this completion proof.

The action snapshot's `managed_work` section retains the participant plan and
resource bindings, plus jobs and retry outcomes. The CLI verifies these identities
against its own deployment and fixture receipts. Action comparisons include an
`async` group for each worker method/path, compare payload digests and attempt
outcomes, and preserve duplicate jobs. Generated app, deployment, resource and
instance IDs support inspection and do not become equality requirements between
revisions. Object mutation receipts also retain the responsible logical workload.

For example, two revisions can return the same API response and finish with
identical database rows and export contents while the candidate uploads the
export and simulates a notification twice after a retry. Their effect comparison
fails even though the final data matches. Missing completion evidence instead
makes comparison inconclusive.

The adapter is **not available on Gregale's hosted platform yet**. Cleanup
removes participant database roles and isolated object data. Contained cold
starts use the separate preparation and boot protocol below; snapshot restore
remains unsupported. The in-place suspend/resume checkpoint and the
worker-termination extension below use warm execution.

The v1 evidence bounds are 64 jobs per run, 32 attempts per job and 8 KiB of stored
JSON payload per job, in addition to each fixture adapter's limits.

### Rehearse worker termination and recovery

An optional `managed_work.worker_termination` exercises a single worker job's
retry after its VM is terminated at an explicit application checkpoint. It uses
the managed worker setup above and is not available on Gregale's hosted platform yet.

```yaml
managed_work:
  version: 1
  primary: import-api
  participants:
    - workload: import-api
      postgres: read_write
      objects: read_write
    - workload: worker
      async: true
      postgres: read_write
      objects: read_write
  worker_termination:
    workload: worker
    checkpoint: after-commit
actions:
  network: contained
  simulation:
    version: 1
    fixtures:
      - workload: worker
        name: after-commit
        integration: checkpoint
        adapter: http
        method: POST
        path: /after-commit
        responses:
          - status: 200
```

After its chosen operation, the worker awaits a POST with a JSON body to
`GREGALE_OUTBOUND_URL + "/i/checkpoint/after-commit"`, using the existing
outbound relay configuration. Allow at least 35 seconds for that checkpoint call.
The host relay receives the simulator's durable receipt and holds the response;
the platform then fences effects, joins collectors and destroys that VM. The
first checkpoint call ends with the VM's termination. The same call on a retry
receives the ordinary fixture response. Configure the managed async route's retry
policy and invocation deadline to allow this recovery, and use existing HTTP
checks/waits to confirm completion before collecting evidence.

V1 permits exactly one admitted job for the selected worker and terminates its
first dispatch only. Other declared workers may participate normally. This is a
cooperative checkpoint: the application must await it, and the receipt does not
assert that an earlier database commit actually happened. Database, object and
outbound evidence establish the resulting effects independently.

Reports retain the original VM, recorder, checkpoint and job identities alongside
the replacement VM's dispatch. Missing checkpoints, an early disconnect, uncertain
cleanup, unknown attempts or recovery on the old VM cannot pass. A declared fault
never excuses missing collector evidence. Cold/resume profiles, process-only
termination and dependency faults remain unsupported by this contract.

### Rehearse PostgreSQL disconnect and recovery

On a contained warm managed-worker scenario with an isolated `postgres_fixture`,
add this to `managed_work`:

```yaml
postgres_fault:
  workload: worker
  checkpoint: after-commit
  unavailable_ms: 1000
  recover_within_ms: 5000
```

Declare exactly two participants, primary and one async worker, both with
`postgres: read_write`. The matching simulation must use integration `checkpoint`,
adapter `http`, method `POST` and one undelayed HTTP 200 response. Await
`GREGALE_OUTBOUND_URL + "/i/checkpoint/after-commit"` with a JSON object body and
at least a 35-second deadline. Its response releases after independent confirmation
that existing sessions were terminated and new connections are refused.

The fence affects the generated database shared by both participants. Committed
rows survive; open transactions roll back. Restoration retains credentials and
checks a fresh connection and role privileges. The worker must handle idle pool
errors and use its real retry policy. Later attempts should resume after the
commit, rather than repeat the checkpoint. Allow backoff for collector scheduling
delay: the qualification fixture uses three seconds for a one-second outage.

V1 permits one warm job on its original worker. Additional jobs, replacement
workers, cold start, suspend/resume and worker termination cannot combine with
this fault. Unavailability accepts 100–30,000 ms and recovery 1–120,000 ms.
`outage_ms` records the confirmed active interval before restoration starts;
`recovery_ms` includes scheduling delay after the planned restore time through
the recovery probe. This models a
database connection fence; server crashes and arbitrary network faults need
their own adapters.

The receipt appears under
`actions.evidence.snapshot.managed_work.postgres_fault`. SQL, objects, retries and
simulated actions still compare independently. Missing activation/recovery,
interrupted checkpoints, owner loss or failed cleanup cannot pass. Confirmed
recovery over budget fails even if both revisions exceed it. Disabling enrollment
leaves recovery and expiry cleanup active.

This fault is **not available on Gregale's hosted platform yet**.

### Rehearse contained cold starts

Contained cold starts are **not available on Gregale's hosted platform yet**.

Reuse a contained command recipe and select `--profile cold`:

```yaml
command_execution:
  version: 1
  runtime: contained
  startup_within: 10s
```

`startup_within` bounds host-observed VM startup through guest readiness for
every declared serving workload. It accepts 1ms through 2m and defaults to 2m.
HTTP assertion deadlines still bound application readiness and operation outcomes.
For example, run the reviewed import recipe against both pinned revisions:

```sh
gregale test rehearse --base main --candidate HEAD --scenario import \
  --engine real-vm --profile cold --max-workload-minutes 60 \
  --report import-cold.json --html import-cold.html
```

Enrollment acknowledges the exact budget and workload inventory before deployment.
Cold-enrolled previews verify their deployment artifacts without the normal
serving warm-up boot. Application startup failures are exercised by the scenario
trigger. Commands still execute in separate contained task VMs; they cannot
supply serving lifecycle proof.

The existing preview-only fresh park prepares each workload. If setup started a
serving VM, its original relay owner must fence requests, join collectors, and
acknowledge normal physical teardown before the platform retires its instance.
After all old instances drain and snapshots are invalidated, preparation becomes
ready. The next serving boot rejects snapshot inputs and records its actual
`cold_boot` method, startup duration, deployment, instance, wake and recorder
identities. The runner matches these receipts to new completed wake timelines,
including operations triggered from command VMs through private service URLs.
All managed async job attempts must use the corresponding verified cold VM.

Reports retain receipts in `actions.evidence.snapshot.cold_start`, observed wake
correlation in `cold_wake`, and the existing command, database, object, job and
outbound evidence. Comparison ignores generated identities and timing jitter
within the declared budget. A complete boot that exceeds the budget fails;
missing retirement, boot, matching wake or collector proof remains inconclusive.
Uncertain retirement is never retried as another planned kill.

V1 permits one deployment, one preparation and one post-preparation serving VM
per declared workload. An optional setup VM must be the sole running VM with no
pending tail work or unsettled effects. Setup must not admit managed async jobs
before preparation; admit them from the trigger. Multiple replicas, standalone
job execution modes, snapshot restore, and combining cold start with suspend/resume or worker
termination remain unsupported. `--profile all` includes restored execution and
is therefore rejected for contained command recipes.

### Rehearse contained suspend/resume

Contained command recipes can declare one in-place pause per selected
HTTP-serving workload. This is not available on Gregale's hosted platform yet. Use the warm profile and add:

```yaml
suspend_resume:
  version: 1
  checkpoint: after_setup
  workloads: [api, worker]
  pause_for: 1s
  resume_within: 2s
```

`workloads` names existing logical workloads, including the scenario's project
name for its primary app. `pause_for` is 1ms–30s and `resume_within` is 1ms–2m.
The checkpoint runs after setup commands and warm preparation, before the trigger,
requests, checks and behavior observers. Keep setup synchronous; V1 refuses runs
that have already admitted managed jobs. Each selected workload needs one
request-serving VM, one deployment and its original live collector. Pending
commands, effects, tail work and active operations cannot cross the checkpoint.

```sh
gregale test --scenario customer-import --engine real-vm --profile warm \
  --report import-resume.json --html import-resume.html
```

Gregale removes the VM from routing, retains its full memory reservation and
fences new recorded outbound effects while it pauses the resident VM. It joins existing idle relay
connections, revalidates containment before resuming, runs the real guest resume
hook, then checks readiness. The same VM, lease and original recorder continue;
fixture credentials stay in memory and no persistent VM snapshot is written.
Declared async HTTP workers can execute their managed jobs after this checkpoint.
Those jobs must use the verified resumed instance for complete evidence.

The resume hook can reconnect to contained dependencies before the VM becomes a
serving target. Hooks must wait until the checkpoint completes before enqueueing
managed jobs. Existing isolated PostgreSQL sessions retain their transaction
semantics: pausing a VM does not pause its database. The fixture collector's SQL
completion checks and the object adapter's mutation receipts still define their
respective evidence boundaries.

Reports retain the observed checkpoint in `suspend_resume` and the sealed host
receipts in `actions.evidence.snapshot.suspend_resume`. Each receipt identifies
its run, workload, deployment, VM and original recorder, actual pause duration,
resume-readiness duration and scheduler acknowledgement. Comparison excludes
runtime IDs and raw timing jitter. Exceeding `resume_within` is a behavioral
failure even if both revisions exceed it. Missing physical receipts, collector
loss, an unsupported owner, changed configuration or uncertain cleanup remains
inconclusive. A lost reply can use a durable resume receipt; it cannot repeat an
uncertain pause or count a fresh VM as an in-place resume.

For example, the comparison can expose an unchanged import result accompanied by
a duplicate captured notification after resume. This is an illustrative result,
not a finding from an existing customer run.

V1 supports only `real-vm --profile warm` with contained commands and simulation.
Replicas, standalone worker/job lifecycle modes, private
network members, gRPC readiness, cold-start and worker-termination combinations,
persistent snapshot restore, and fixture credential rotation during the pause
remain outside this protocol. `restored` and `all` do not qualify it.

#### Pause a running managed job

Pausing a running job is not available on Gregale's hosted platform yet.
To pause inside an operation, use the same warm contained recipe with one declared
async HTTP worker and one managed job in the entire run:

```yaml
suspend_resume:
  version: 1
  checkpoint: managed_job
  workloads: [worker]
  worker_checkpoint: after-commit
  pause_for: 1s
  resume_within: 2s
```

Add an HTTP simulation fixture to the recipe's `actions.simulation.fixtures`:

```yaml
- workload: worker
  name: after-commit
  integration: checkpoint
  adapter: http
  method: POST
  path: /after-commit
  responses:
    - status: 200
```

The worker must await `POST /i/checkpoint/after-commit` through its existing
contained outbound relay at the application's chosen boundary. For an import,
commit the records, await this call, then send the notification. Its name does not
prove a SQL commit: the application chooses the location and the database collector
independently verifies final results and completion. Existing database sessions and
the fixture database keep their normal transaction semantics during the pause.

Gregale holds the successful simulated response locally before the guest can
receive it. The original relay arms the checkpoint; the CLI does not start it with
the after-setup POST endpoint. The VM pauses with that exact first dispatch and
response still open. All prior recorded effects must be settled; other relay
connections are joined. Ordinary freeze still refuses an active request. After
containment revalidation, the resume hook and readiness, the scheduler publishes
the same VM. Only then does the original relay release the response and let the
worker continue.

Setup must finish before admitting the job. A fast worker may reach its checkpoint
while the contained trigger command is still retiring; Gregale holds the response
and waits for that existing command to settle before making the pause eligible.
Additional jobs, other async workers,
concurrent forwards, replicas and termination/cold combinations are unsupported.
The checkpoint permits a bounded host hold of 170 seconds, covering the maximum
pause and readiness intervals plus coordination. Keep the application's request
and job deadlines long enough for the planned pause; Gregale does not extend them
or change lease renewal. New dispatch attempts remain fenced while the original
checkpoint is pending or uncertain; an actual retry can proceed after the
checkpoint completes. An expired lease, lost relay, early disconnect, changed
attempt or missing checkpoint leaves the rehearsal inconclusive.

Receipts additionally retain `invocation_id`, `invocation_attempt` and
`checkpoint_attempt_id`. Sealed comparison requires the matching independent job
journal and completed simulation receipt. A pause injects no retry. If the
application actually retries after release, that retry remains visible and can
produce a behavioral difference, including duplicate notifications or object
writes. This protocol retains the original worker VM and collector for the
operation, including retries. A retry that replaces that VM remains inconclusive
and needs a separate ownership protocol. The CLI polls this lifecycle while draining and sealing managed work;
JSON and HTML retain its identities for inspection. Missing evidence cannot be
replaced by a fresh VM or a reconstructed collector.

### Start and stop the app with the test

Declare the app command in `local` and the test starts it on a free loopback
port, passes `HOST`, `PORT` and `GREGALE_TEST_URL`, and stops it afterwards. See
[Start and stop the app with the
test](scenario-tests-local.md#start-and-stop-the-app-with-the-test).

### Run the same scenario for JSON or CSV rows

`--data` runs the same scenario once per row of a JSON or CSV file, with the
local and real-VM engines, through `${data.field}` references. See [Run the same
scenario for JSON or CSV
rows](scenario-tests-http-steps.md#run-the-same-scenario-for-json-or-csv-rows).

## Native local load tests

`--load` runs the same HTTP workflow under concurrent load without a separate
tool. Users share an iteration budget in a closed model, or you add a rate and
duration. See [Load test an app with gregale test](scenario-tests-load.md).

### Compare against a performance baseline

Save a successful local load report and pass it as `--baseline` to fail on
regressions. See [Compare against a performance
baseline](scenario-tests-load.md#compare-against-a-performance-baseline).

### Schedule a fixed arrival rate

`--rate` schedules journeys at a fixed arrival rate, independent of response
speed, and `vus` caps active journeys. See [Schedule a fixed arrival
rate](scenario-tests-load.md#schedule-a-fixed-arrival-rate).

### Ramp traffic, pace users, and follow progress

A stage schedule ramps users linearly between targets instead of using
`iterations` or `duration`. See [Ramp traffic, pace users, and follow
progress](scenario-tests-load.md#ramp-traffic-pace-users-and-follow-progress).

## Import a Postman collection

`gregale test import` creates a native scenario from a local Postman Collection
v2.1 export. Import never sends the collection's requests and needs no login.
See [Import a Postman
collection](scenario-tests-local.md#import-a-postman-collection).

### Supported conversion

Requests keep their order, structured headers and query parameters are copied,
and raw JSON bodies become native `json` bodies. See [Supported
conversion](scenario-tests-local.md#supported-conversion).

### Scripts and unsupported features

An enabled script stops the import unless you pass `--requests-only`. Scripts
are never executed. See [Scripts and unsupported
features](scenario-tests-local.md#scripts-and-unsupported-features).

## Real-VM lifecycle tests

Run the warm, cold and restored profiles, or select one. `--validate` and
`--preflight` check a scenario and your plan's capacity before anything is
deployed. See [Run real-VM lifecycle tests](scenario-tests-lifecycle.md).

### Repeated resilience runs

`runs` (2–20) repeats a staged resilience scenario and `min_pass_rate` sets how
many runs must pass. See [Repeated resilience
runs](scenario-tests-lifecycle.md#repeated-resilience-runs).

### Dependency fault matrices

`resilience.fault_matrix` repeats a staged scenario with 2–10 named sets of
replacement rules for one fault phase. See [Dependency fault
matrices](scenario-tests-lifecycle.md#dependency-fault-matrices).

### Baseline-relative recovery budgets

Recovery assertions can derive their limits from the fault-free phase before
the fault, such as p95 back within 20% of normal. See [Baseline-relative
recovery budgets](scenario-tests-recovery.md#baseline-relative-recovery-budgets).

### Recovery regressions between CI runs

Save a successful resilience report, then compare a later run with
`--recovery-baseline` and a `recovery_regression` budget. See [Recovery
regressions between CI
runs](scenario-tests-degradation.md#recovery-regressions-between-ci-runs).

### Retry amplification during HTTP faults

A timed HTTP fault phase can limit dependency traffic per named incoming
request. See [Retry amplification during HTTP
faults](scenario-tests-retry-limits.md#retry-amplification-during-http-faults).

### TCP connection-attempt budgets

A timed TCP fault phase can limit application connection attempts per named
incoming request. See [TCP connection-attempt
budgets](scenario-tests-retry-limits.md#tcp-connection-attempt-budgets).

### Circuit-breaker activity assertions

`circuit_breaker` checks that dependency traffic is suppressed, probes stay
within limits and traffic resumes after the fault clears. See [Circuit-breaker
activity
assertions](scenario-tests-retry-limits.md#circuit-breaker-activity-assertions).

### Bulkhead isolation with per-endpoint phase budgets

`step_thresholds` keeps unrelated endpoints within their latency and error
budgets while a dependency is impaired. See [Bulkhead isolation with
per-endpoint phase
budgets](scenario-tests-recovery.md#bulkhead-isolation-with-per-endpoint-phase-budgets).

### Independent concurrent load streams

`load.streams` runs independent journeys in one load step, such as health
probes alongside checkout calls. See [Independent concurrent load
streams](scenario-tests-lifecycle.md#independent-concurrent-load-streams).

### Per-endpoint recovery assertions

`step_recovery` requires each named request or check to recover independently
after a fault. See [Per-endpoint recovery
assertions](scenario-tests-recovery.md#per-endpoint-recovery-assertions).

### Automatic recovery failure diagnostics

A missed recovery assertion collects a redacted diagnostic bundle before the
isolated workloads are destroyed. See [Automatic recovery failure
diagnostics](scenario-tests-minimize.md#automatic-recovery-failure-diagnostics).

### Replaying a failed isolated run

Failed real-VM runs include a `replay` manifest, and `gregale test replay`
reruns the failed leaf from a saved report. See [Replaying a failed isolated
run](scenario-tests-minimize.md#replaying-a-failed-isolated-run).

### Minimizing a recovery failure's fault rules

`gregale test minimize` searches for fewer fault rules that still fail a
selected recovery assertion. See [Minimizing a recovery failure's fault
rules](scenario-tests-minimize.md#minimizing-a-recovery-failures-fault-rules).

### Minimizing HTTP or TCP latency

`--mode latency` reduces one `latency` or `tcp_latency` rule. See [Minimizing
HTTP or TCP latency](scenario-tests-minimize.md#minimizing-http-or-tcp-latency).

### Minimizing TCP bandwidth restrictions

`--mode bandwidth` raises one `tcp_bandwidth` rule's allowed rate until the
failure no longer reproduces. See [Minimizing TCP bandwidth
restrictions](scenario-tests-minimize.md#minimizing-tcp-bandwidth-restrictions).

### Minimizing a fault's selection percentage

`--mode percent` lowers one rule's selection percentage. See [Minimizing a
fault's selection
percentage](scenario-tests-minimize.md#minimizing-a-faults-selection-percentage).

### Finding a passing recovery deadline

`--mode recovery` finds the shortest tested deadline that a recovery assertion
meets. See [Finding a passing recovery
deadline](scenario-tests-minimize.md#finding-a-passing-recovery-deadline).

### Checking that recovery stays stable

`stability` keeps observing after the first sustained recovery to catch a
relapse. See [Checking that recovery stays
stable](scenario-tests-recovery.md#checking-that-recovery-stays-stable).

### Minimizing the observation needed to reproduce a relapse

`--mode stability` finds a shorter observation period that still detects a
relapse. See [Minimizing the observation needed to reproduce a
relapse](scenario-tests-minimize.md#minimizing-the-observation-needed-to-reproduce-a-relapse).

### Sweeping dependency degradation

`resilience.fault_sweep` repeats a scenario across a bounded list of settings
for one fault rule or a fault phase's duration. See [Sweeping dependency
degradation](scenario-tests-degradation.md#sweeping-dependency-degradation).

### Comparing a sweep with a saved baseline

`resilience.sweep_regression` compares a sweep with a saved baseline and limits
each setting's pass-rate drop. See [Comparing a sweep with a saved
baseline](scenario-tests-degradation.md#comparing-a-sweep-with-a-saved-baseline).

### Minimizing the outage duration that reproduces a recovery failure

`--mode duration` searches for a shorter outage that still reproduces a missed
recovery deadline. See [Minimizing the outage duration that reproduces a
recovery
failure](scenario-tests-minimize.md#minimizing-the-outage-duration-that-reproduces-a-recovery-failure).

### Repeating dependency outages in one run

`load.outage_cycles` repeats fault and recovery phases within one deployment.
See [Repeating dependency outages in one
run](scenario-tests-degradation.md#repeating-dependency-outages-in-one-run).

### Checking recovery degradation across outage cycles

`max_recovery_increase_percent` requires every cycle to recover within a
tolerance of cycle 1. See [Checking recovery degradation across outage
cycles](scenario-tests-degradation.md#checking-recovery-degradation-across-outage-cycles).

### Seeded fault campaigns

`load.fault_campaign` samples a reproducible sequence of TCP outages for one
dependency. See [Seeded fault
campaigns](scenario-tests-campaigns.md#seeded-fault-campaigns).

### Campaign coverage across multiple seeds

`resilience.campaign_coverage` runs an explicit seed list against a campaign,
each seed in its own deployment. See [Campaign coverage across multiple
seeds](scenario-tests-campaigns.md#campaign-coverage-across-multiple-seeds).

### Requiring fault-choice coverage

`min_exercised` requires a minimum number of exercised events for specific
fault choices. See [Requiring fault-choice
coverage](scenario-tests-campaigns.md#requiring-fault-choice-coverage).

### Automatic seed selection for campaign coverage

`seed_search` picks consecutive seeds that meet planned choice targets instead
of an explicit list. See [Automatic seed selection for campaign
coverage](scenario-tests-campaigns.md#automatic-seed-selection-for-campaign-coverage).

### Selecting additional seeds from a previous campaign report

`from_report` with a root `run_id` targets the gaps one earlier campaign batch
left. See [Selecting additional seeds from a previous campaign
report](scenario-tests-campaigns.md#selecting-additional-seeds-from-a-previous-campaign-report).

### Cumulative coverage across campaign batches

`seed_search.reports` closes coverage gaps across 2–10 earlier campaign
batches. See [Cumulative coverage across campaign
batches](scenario-tests-campaigns.md#cumulative-coverage-across-campaign-batches).

### Campaign coverage regression checks for CI

`campaign_coverage.regression` compares a batch with a baseline campaign to
catch fault choices that stop matching traffic. See [Campaign coverage
regression checks for
CI](scenario-tests-campaign-gates.md#campaign-coverage-regression-checks-for-ci).

### Per-choice coverage-drop tolerances

`max_drop_percentage_points` and `min_planned_events` catch partial coverage
drops for each choice. See [Per-choice coverage-drop
tolerances](scenario-tests-campaign-gates.md#per-choice-coverage-drop-tolerances).

### Offline campaign coverage trends

Chart exercised-event rates across application versions offline from two to
ten campaign reports. See [Offline campaign coverage
trends](scenario-tests-campaign-gates.md#offline-campaign-coverage-trends).

### Offline recovery performance trends

Compare recovery across application versions offline from compatible campaign
reports. See [Offline recovery performance
trends](scenario-tests-campaign-gates.md#offline-recovery-performance-trends).

### Campaign recovery regression gates for CI

`recovery_regression` fails a campaign when recovery gets worse than a saved
campaign baseline. See [Campaign recovery regression gates for
CI](scenario-tests-campaign-gates.md#campaign-recovery-regression-gates-for-ci).

### Pending requests during recovery

`max_pending_age` marks a recovery window unhealthy while any request stays
pending too long. See [Pending requests during
recovery](scenario-tests-recovery.md#pending-requests-during-recovery).

### Reusable route assertion profiles

Declare `assertion_profiles` once and reuse them across load chaos phases and
scenarios. See [Reusable route assertion
profiles](scenario-tests-recovery.md#reusable-route-assertion-profiles).

### Reusable dependency-attempt limits

An assertion profile can limit the average number of dependency attempts per
incoming request during a fault phase. See [Reusable dependency-attempt
limits](scenario-tests-retry-limits.md#reusable-dependency-attempt-limits).

### Per-request retry limits

Strict HTTP attribution fails individual requests that exceed a retry limit,
which an average can hide. See [Per-request retry
limits](scenario-tests-retry-limits.md#per-request-retry-limits).

### TCP faults in declaration order

`load.fault_campaign.order: declared` runs every choice once, in the listed
order. See [TCP faults in declaration
order](scenario-tests-campaigns.md#tcp-faults-in-declaration-order).

### Detect retained TCP connections

`load.connection_leaks` checks that the app releases TCP connections, using a
connection count the app reports. See [Detect retained TCP
connections](scenario-tests-retry-limits.md#detect-retained-tcp-connections).

### Exercise connection-pool exhaustion

`load.pool_exhaustion` stalls a dependency while callers compete for a small
connection pool, and checks that the app stays responsive. See [Exercise
connection-pool
exhaustion](scenario-tests-retry-limits.md#exercise-connection-pool-exhaustion).

### Bound the complete application response

`request_deadlines` bounds the complete response time of selected requests,
including the response body. See [Bound the complete application
response](scenario-tests-recovery.md#bound-the-complete-application-response).

## Beta notes

- **Every plan.** Scenario tests are on for Free, Hobby, Pro and Scale with no
  opt-in. Real-VM runs use your plan's developer app slots, one per workload
  (Free 1, Hobby 2, Pro 5, Scale 10), and its ordinary quotas. A scenario with
  more workloads than free slots is refused by `--preflight` before anything is
  deployed.
- **Not on the hosted platform yet.** Network containment, contained commands,
  action simulation, isolated PostgreSQL and object-storage fixtures, managed
  worker rehearsals, worker and PostgreSQL faults, contained cold starts and
  suspend/resume are refused when a run that declares them is registered.
  Everything else on this page, including `gregale test rehearse` with the local
  or simulated engine, works.
- **Cleanup.** The CLI destroys a run's environments when it ends. If the CLI is
  killed, the server lease removes them, with their databases and buckets, after
  the scenario timeout plus 30 minutes (at least one hour).
- **Failed releases.** When a test deploy's release command fails, the run error
  includes the command's last output lines, redacted, because the environment
  is gone by the time you read it.
