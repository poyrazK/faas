# ADR-20261220183129: Data API engine batching

- **Status:** accepted 2026-12-20 (owner decisions: build our own batching
  proxy instead of waiting for PostgREST; batch the whole transaction; run it
  inside the runtime; on by default: new APIs at once, existing ones on their
  next deploy, with a setting to turn it off)
- **Date:** 2026-12-20
- **Related:** ADR-20261209125254 (the Data API joins beta, and its
  production load evidence); ADR-20261021180534 (engine pool size);
  ADR-20261022203523 amendment 2 (scale-out); ADR-20261026140223 (row-level
  security is required)

## Context

A Data API request is one PostgREST transaction. PostgREST sends it as
separate statements and waits for each answer before it sends the next. A
wire trace of PostgREST 14.3 on 2026-12-20 shows the same four waits for every
kind of request, reads and writes alike:

1. `BEGIN ISOLATION LEVEL READ COMMITTED READ ONLY` (or `READ WRITE`)
2. `select set_config('search_path', …), set_config('role', …), set_config('request.jwt.claims', …), …`
3. the query
4. `COMMIT`

An API with the SQL deadline or the coordinated-refresh fence waits a fifth
time, for the pre-request check between 2 and 3.

The database is a network away. From the compute nodes a round trip to a
managed database is about 16 ms, so a request spends about 64 ms waiting for
answers whose content it does not need, and one engine connection serves at
most about 15 requests a second. The production measurements of 2026-12-09
and 2026-12-10 agree: the limit of one instance is these round trips, not
CPU, the engine pool or the database.

PostgREST merged a `db-pipeline-mode` setting that sends the transaction in
one round trip (PostgREST #5253, 2026-11-26) and reverted it on 2026-12-18
(#5489) for a reason unrelated to how it worked. It was never in a release and
has no date.

The owner ruled out more instances and more memory (2026-12-10).

## Decision

The runtime puts a PostgreSQL wire proxy on loopback between PostgREST and the
database, in the runtime's own Node process (`engine-batching.mjs`). It
answers the statements whose answer is known in advance itself, holds them
back, and sends them together with the query. The database receives the same
statements in the same order, in one round trip.

| Statement | What the proxy does |
|---|---|
| `BEGIN …` | answers `BEGIN` itself, holds the statement |
| `select set_config(…)` | answers one row of NULLs itself, holds the statement |
| pre-request check (`gregale_data_api.check_request`, `check_deadline_request`, `check_pipeline_request`) | answers one NULL row itself, holds the statement |
| the query | sends everything held and the query as one batch with one Sync; drops the answers to the held statements; passes on the query's answer |
| `COMMIT` of a `READ ONLY` transaction | answers `COMMIT` itself and sends it without waiting |
| `COMMIT` of a `READ WRITE` transaction | sends it and passes on the answer |
| `ROLLBACK` | answers itself and sends it without waiting |
| anything else | passes through unchanged |

A read is one wait instead of four. A write is two.

Rules that keep it correct:

- **Only exact shapes are answered here.** A statement is held only when it is
  one unnamed statement run through the unnamed portal (Parse, Bind, Describe
  portal, Execute, Sync) and its SQL text matches. PostgREST runs with
  prepared statements off, so this is every request statement. Anything else
  passes through, and held statements are sent ahead of it.
- **An error in a held statement stops the query.** Held statements lose their
  own Sync, so they and the query are one implicit unit: when one fails, the
  database skips the rest up to the Sync. The engine receives that error as the
  query's answer and reports it as it would have. The row-security settings
  and the query can therefore never be separated: a query never runs unless
  the role and claims that precede it in the same batch were set.
- **A write is acknowledged only after its COMMIT.** Only a `READ ONLY`
  transaction's COMMIT is not waited for: it has nothing to make durable. Its
  answer, and any error in it, is dropped and counted.
- **Order on a connection is kept.** The background COMMIT and the next
  request's batch are sent on the same connection in order, and answers are
  matched to them in order.
- **The engine cannot tell.** The answers given here are the ones PostgreSQL
  gives, except that the values of `set_config` are NULL; PostgREST does not
  read them.
- **TLS is unchanged in strength.** The proxy opens the database connection
  with TLS verified by name against the same roots the runtime uses
  (`NODE_EXTRA_CA_CERTS` included) and refuses a database that will not speak
  TLS. PostgREST connects to the proxy on loopback without TLS, as it already
  reaches the runtime's gateway. The password never crosses in the clear:
  authentication is SCRAM, passed through.
- **Snapshots hold no SQL session.** `before_checkpoint` stops the engine and
  then closes every proxy connection.

### Setting

The runtime batches unless `DATA_API_ENGINE_BATCHING=0`. A new API has it from
its first deploy; an existing API gets it with the runtime, on its next
`gregale data-api deploy`. `gregale data-api configure <api> --engine-batching
off` stores the opt-out and `on` removes it. No plan limit changes.

The proxy stands in only for a connection it can reproduce exactly: a TCP host
reached in the clear (a local database) or with `sslmode=verify-full` (every
remote one, which the runtime already forces). Another TLS mode, a client
certificate or a Unix socket keeps the engine's direct connection.

## Evidence

Local harness, 2026-12-20: PostgREST 14.3, PostgreSQL 16, the runtime's
gateway, a delay of 8 ms each way on the database connection, engine pool 4,
single runs of the prototype this module was written from.

| | read p50 | write p50 | requests a second, 4 callers, 75% reads |
|---|---|---|---|
| without batching | 80 ms | 78 ms | 47.7 |
| with batching | 23 ms | 44 ms | 155.4 |

`tests/data-api/engine-batching.test.mjs` runs the pinned PostgREST against
PostgreSQL with and without the proxy: the same script of reads, writes,
row-security refusals and errors answers the same; a request makes 2 database
writes instead of 4 (5 with a pre-request check); 40 callers over three
connections each see only their own claims and rows; a refusing pre-request
check stores nothing; a cut connection is replaced; TLS is verified by name.
With `DATA_API_PGBOUNCER_BIN` set, the same script and the 40 callers also
pass through PgBouncer 1.26 in transaction mode with SCRAM logins and two
server connections under four engine connections, which is how hosted
bindings reach their database. `test/engine-batching.test.mjs` in the runtime
checks the proxy's own answers and what the database is sent against a
scripted database.

Not yet measured: a production API. The beta's load journey
(`TestDataAPILoad`) is the check, and needs the owner's approval to run.

### Amendment 1 (2026-12-21): channel binding, and a hosted database

The first run against a hosted database failed to connect. Over TLS a
PostgreSQL server offers `SCRAM-SHA-256-PLUS`; the proxy holds that TLS
session and passes authentication through, so the engine, on plain loopback,
was offered channel binding it cannot use, and libpq refuses that ("server
offered SCRAM-SHA-256-PLUS authentication over a non-SSL connection"). Every
hosted Data API would have failed to start on its next deploy. The local tests
used trust authentication, and the pooler test SCRAM without TLS.

The proxy now removes `SCRAM-SHA-256-PLUS` from the mechanisms it relays, and
the engine authenticates with `SCRAM-SHA-256`, which a server accepts from a
client that does not support binding. Binding would tie the login to the TLS
session the proxy holds, not to anything the engine sees, so nothing is lost:
the proxy still verifies the database by name. A server that offers only
binding still refuses the engine, as before.

Measured after the fix, 2026-12-21, from a VM in BHS (the production
geometry) to a disposable development database in us-east-1 through its
pooler, with the app's `data_api` credential, TLS verified by name, PostgREST
14.3, pool 4, pre-request check on, 40 sequential requests then 4 callers for
15 s at 3 reads to 1 write:

| | read p50 | write p50 | requests a second |
|---|---|---|---|
| without batching | 80.2 ms | 81.4 ms | 50.6 |
| with batching | 16.7 ms | 35.1 ms | 189.9 |

The same 16-step script (reads, writes, RLS refusals, errors, a refusing
pre-request check, a 1,000-row read) answered the same both ways, 40 callers
at once each saw only their own claims and rows, and none of 2,235 background
commits failed.

### Amendment 2 (2026-12-22): measured on production

On rc.417 one 512 MB instance served 146 reads a second to 32 closed-loop
callers with batching (p50 193 ms from a Mac) and 55 without (p50 674 ms).
Batching was not full at 32 callers, so its maximum is higher. The database
transaction p50 was 16.9 ms against 63.8 ms, and batching held through two
snapshot restores with no refused commit (both measured by hand). Evidence:
[load run and hand measurements](../ops/evidence/20261222-data-api-batching-load/README.md).

## Consequences

- One more component in the request path of every API that has not turned it off. It is a
  few hundred lines with no dependency, and an API can turn it off.
- A statement that fails among the held ones is reported at the query's
  position. PostgREST maps a database error to a response by its SQLSTATE, not
  its position, so the response is the same.
- A read's COMMIT error is not reported to the request. The request has its
  rows by then.
- Engine connections stay as they are (`DATA_API_POOL`): batching shortens how
  long a request holds one, it does not open more.
- When PostgREST releases its own pipeline mode, this proxy can be turned off
  per API and then removed. That needs no data change.

## Alternatives considered

- **A larger engine pool.** Doubles the requests an instance serves and leaves
  every request as slow as it is.
- **A development build of PostgREST with the reverted pipeline mode.**
  An unreleased engine two major versions ahead, carrying code its authors
  withdrew.
- **Waiting for PostgREST.** No date.
- **Holding only BEGIN and ending reads in the background.** Measured at 80
  requests a second and 39 ms a read: half the gain.
