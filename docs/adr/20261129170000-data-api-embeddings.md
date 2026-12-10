# ADR-20261129170000: Embeddings done by the Data API

- Status: Accepted
- Date: 2026-11-29
- Related: ADR-20261129150000 (Data API vector search), ADR-20261022121642
  (change hooks: loopback relay claim, runtime reports), ADR-650
  (schema-generated Data API), ADR-20261026140223 (RLS required),
  ADR-900 (allowlisted RPC), AI gateway ADRs (`gregale add ai`)

## Context

`gregale data-api search add` (ADR-20261129150000) gives a table a pgvector
column, an HNSW index and an RLS-safe `match_<table>` RPC, but the customer
still computes every embedding: on every write, for every row already in the
table, and for every query. That puts an embedding model call in each client,
leaks the model choice into application code, and leaves new rows unsearchable
until the client remembers to fill them.

## Decision

Owner decisions (2026-11-29), third improvement batch, item 1:

1. **The Data API runtime embeds.** `search add --embed-with MODEL --source
   COLS` writes a migration that installs `embeddings.sql` (a queue table
   `gregale_embed_jobs`, a target table `gregale_embed_targets`, and owner
   functions in schema `gregale_embed`), triggers that queue a row when it is
   inserted without an embedding or when a source column changes, and a target
   row naming the model and dimensions. The runtime claims queued rows with the
   change hook pattern: it signs a loopback JWT carrying the gateway-owned
   claim `gregale_access: 'embed'`, RLS on the queue admits only that claim,
   and the embed functions refuse every other caller. It borrows free engine
   slots (`tryAcquire`) and never queues behind client requests.
2. **Through the app's AI integration.** The runtime calls the AI gateway's
   OpenAI-compatible `/v1/embeddings` at `GREGALE_AI_BASE_URL` (set when an AI
   integration is bound with `gregale add ai --app NAME`; operators may point
   `DATA_API_EMBED_BASE_URL` elsewhere). Requests are tagged
   `feature=data-api-index` or `feature=data-api-search`, so usage and spend
   appear under the AI integration like any other call. A Data API with
   embedding targets but no AI integration logs
   `data_api_embeddings_unconfigured` and still serves; rows stay queued.
3. **Text queries on the existing RPC.** The match function gains a `query
   text` argument (`match_docs(query, query_embedding, match_count)`). The
   runtime embeds `query` before it proxies the call and hands the vector to
   SQL in the gateway-set header `x-gregale-query-embedding`, bound to
   `sha256(model \n text)`; clients cannot set that header (the proxy forwards
   only allowlisted headers), and `gregale_embed_query` refuses a header that
   does not match the text. No new endpoint or SDK method; `query_embedding`
   still works for bring-your-own vectors. Query vectors are cached in memory
   (256 entries, 10 minutes).
4. **Automatic, bounded backfill.** The migration queues every existing row
   without an embedding. The runtime embeds at most 600 rows a minute per
   instance, 32 per call, and stores a vector only if the row's source has not
   changed since it was read (a version guard). A row that fails 8 times is
   marked failed with a code (`embedding_attempts_exhausted`, after
   `embedding_refused_<status>` or `embedding_dimensions_mismatch`) and kept
   until `SELECT gregale_embed.retry_failed()` in a migration.
5. **`--embed-with` is required; no default model.** Dimensions come from the
   model for known models (`text-embedding-3-small`, `text-embedding-ada-002`
   1536, `text-embedding-004` 768) and otherwise from `--dimensions`.
6. **Progress without waking the API.** With usage reporting on, the runtime
   reports per-table counts (waiting, failed, oldest queued, last failure code,
   last embedded) to `POST /v1/runtime/data-api/embedding-status` under its
   usage workload identity, at most once a minute plus a 10-minute heartbeat.
   apid keeps the latest report per app (`data_api_embedding_reports`, at most
   16 KiB, 64 tables) and returns it as `embeddings` in
   `GET /v1/apps/{slug}/data-api/status`. `gregale data-api search status NAME`
   prints it. Reports carry counts and codes, never row data.

## Consequences

- New rows become searchable without client code, and the model lives in one
  migration. Changing the model is a new migration (new target, re-queue).
- Embedding spend is AI-gateway usage on the customer's AI integration; the
  Data API adds no new meter. Billing of the Data API itself is unchanged.
- Embedding runs while the API is awake; a parked API resumes the queue on its
  next wake, or on its drain schedule (amendment 1). Backfill of a large table
  takes as long as the API is up at 600 rows a minute.
- The queue tables live in the exposed schema (RLS allows only the embed
  claim); the runtime hides them from paths, OpenAPI and generated types.
- Without usage reporting, progress is visible only in SQL: the owner reads
  `gregale_embed_jobs` directly (its RLS is not forced on the owner).

## Amendment 1 (2026-11-29): embed while parked

Owner decisions (all recommended): reuse the change hooks drain cron, opt in.

- The drain route (`POST /__gregale/hooks/drain`, platform cron requests
  only) also drains the embedding queue: the runtime embeds until a claim
  comes back empty or the 25 s drain wait passes (45 s before 2026-12-07; see the change hooks ADR), at the usual row rate and
  only with free engine slots, then reports progress. With change hooks off
  and embeddings installed it answers 200 with per-table counts instead of
  `data_api_change_hooks_off`.
- One cron per app serves both: `gregale data-api search drain NAME --every
  DURATION|off` and `search add --drain-every DURATION --app NAME` set the
  same cron as `hooks enable --drain-every`. `search drain --every off`
  refuses while change hooks are on (they own turning it off), and `hooks
  disable` keeps the cron while the API reports embedded tables.
- Each wake is billed run time and counts against the plan's cron limit, so
  Free (no crons) keeps embedding only while awake. Nothing is created unless
  asked.
- A journey (`TestDataAPIAgentsAndSearch`) covers search add, the backfill,
  text search through MCP, MCP reads and the approval gate on writes, and the
  drain schedule, against the shared probe's `/v1/embeddings` stand-in.
