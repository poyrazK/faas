# Vector, full-text and hybrid search with a Data API

Store your own embeddings and find the nearest rows under RLS. Enable pgvector
on the database once, then add search to a table:

```sh
gregale postgres extensions enable shop-db vector
gregale data-api search add api.docs --dimensions 1536
```

`postgres extensions enable` works on native PostgreSQL. On other databases,
put `CREATE EXTENSION IF NOT EXISTS vector;` in a migration that runs before
the search migration.

`search add` writes the next numbered migration. The migration:

- adds an `embedding vector(1536)` column (`--embedding NAME`) and an HNSW
  index for cosine distance (`--distance l2|inner` for the others);
- creates `api.match_docs(query_embedding, match_count)` (`--function NAME`).
  It returns rows of `api.docs`, nearest first, and skips rows without an
  embedding.

The function runs as the caller, so RLS decides which rows match.
`match_count` defaults to 10 and is capped at 100. It is published as an
[RPC](data-api-reference.md#atomic-function-calls-rpc), so the release grants it to the API and
the typed client gets a method:

```ts
const { data } = await db.rpc('match_docs', {
  query_embedding: embedding,
  match_count: 5,
})
```

Compute embeddings with your model of choice when you write rows (set the
`embedding` column) and for each query. A query embedding with the wrong
number of dimensions is an error. If the database has no pgvector, the
migration fails and names the command that enables it.

## Let the Data API embed

Name a model and the text columns, and the Data API computes embeddings for
you through the app's AI integration:

```sh
gregale add ai --app shop-data
gregale data-api search add api.docs --embed-with text-embedding-3-small --source title,body
```

The migration also:

- queues every existing row for embedding, and queues a row again when it is
  inserted without an embedding or when a source column changes;
- lets `match_docs` take query text: `match_docs(query, query_embedding,
  match_count)`.

The table needs a primary key. `--embed-with` has no default. Dimensions come
from the model for `text-embedding-3-small` and `text-embedding-ada-002`
(1536) and `text-embedding-004` (768); pass `--dimensions` for other models.

Search with text, and the Data API embeds the query before it runs the
function:

```ts
const { data } = await db.rpc('match_docs', { query: 'refund policy', match_count: 5 })
```

The source columns are joined with blank lines and embedded together. The
runtime embeds while the API is awake, at most 600 rows a minute, and borrows
only free database slots, so client requests come first.

A parked API embeds nothing until something wakes it. To keep embedding rows
that other writers add while it is parked, give it a drain schedule:

```sh
gregale data-api search drain shop-data --every 10m
gregale data-api search drain shop-data --every off
```

(`search add ... --drain-every 10m --app shop-data` sets it when it writes the
migration.) Each wake embeds for up to 25 seconds at the same rate. Wakes are
billed run time and use one of the app's crons, so Free, which has none,
embeds only while the API is awake. [Change hooks](data-api-change-hooks.md) use the same
schedule: one cron wakes the API for both. Embedding calls are
AI usage on the app's AI integration (tagged `feature=data-api-index` and
`feature=data-api-search`). Without an AI integration the API still serves,
rows stay queued, and text queries answer 503.

A row that fails 8 times is marked failed and kept. Fix the cause (usually the
model name or the AI integration), then queue failed rows again in a
migration:

```sql
SELECT gregale_embed.retry_failed();
```

See progress without waking the API (needs usage reporting,
`gregale data-api configure shop-data --usage-reporting on`):

```sh
gregale data-api search status shop-data
```

It shows per table the rows waiting, the rows failed and the last failure
code, as the API last reported them (at most once a minute). As the database
owner you can also read the queue in SQL:

```sql
SELECT relation_name, count(*) FILTER (WHERE failed_at IS NULL) AS waiting,
       count(*) FILTER (WHERE failed_at IS NOT NULL) AS failed
FROM api.gregale_embed_jobs GROUP BY relation_name;
```

## Full-text search

Keyword search needs no pgvector. Name the columns, most important first:

```sh
gregale data-api search add api.docs --text title,body
```

The migration adds a generated `search_text` column (`--text-column NAME`)
that PostgreSQL keeps up to date on every write, a GIN index, and
`api.search_docs(query, match_count)`. Matches in the first column rank above
the second, and so on (weights A, B, C, then D). The function runs as the
caller, so RLS decides which rows match, and returns at most 100 rows:

```ts
const { data } = await db.rpc('search_docs', { query: '"refund policy" -draft', match_count: 10 })
```

Queries use web-search syntax: words match in any order, `"quoted phrases"`
match in order, `or` matches either side and `-word` excludes rows with that
word. Words are stemmed in English, so `refund` finds `refunds`; pass
`--language simple` for no stemming or another PostgreSQL configuration such
as `german`. Adding the column rewrites the table once, so apply the migration
to a large table in a quiet window. Running `search add --text` again with
other columns replaces the generated column.

## Hybrid search

Keywords find exact names and codes; embeddings find the same meaning in other
words. Hybrid search ranks by both. On a table the Data API embeds, add
`--text` and `--hybrid`:

```sh
gregale data-api search add api.docs --embed-with text-embedding-3-small \
  --source title,body --text title,body --hybrid
```

Besides `match_docs` and `search_docs`, the migration writes
`api.hybrid_search_docs(query, match_count)`. The Data API embeds the query
as it does for `match_docs`; each ranking offers its best candidates through
its index, and rows that rank well in either, and best in both, come first
(reciprocal rank fusion). Rerunning the command on a table that already has
embeddings is safe.

```ts
const { data } = await db.rpc('hybrid_search_docs', { query: 'how long do refunds take', match_count: 5 })
```

Hybrid search answers only through the Data API, because the query vector
comes from it.

## Compare rankings and see what search costs

To see which ranking answers a query best, run it through all three side by
side:

```sh
gregale data-api search test shop-data api.docs "how long do refunds take"
gregale data-api search test shop-data api.docs "refund" --show id,title --limit 10
```

It calls `search_docs`, `match_docs` and `hybrid_search_docs` through the
[MCP data tools](data-api-reference.md#agent-access-through-mcp), so turn them on first
(`gregale data-api configure shop-data --mcp on --mcp-read-only`). Results are
what the MCP subject can see under RLS; add `--mcp-subject USER` to search as
a user. A ranking the table does not have shows as not set up. Vectors and
tsvectors are never printed. The vector and hybrid queries are embedded, so
they count as AI usage.

Every embedding call, indexing rows and embedding queries alike, is tagged
with its table, so you can see where AI spend goes:

```sh
gregale data-api search costs shop-data            # last 7 days (UTC)
gregale data-api search costs shop-data --days 30
```

It sums the usage of the app's AI integrations by the `data_api_table` tag:
calls, input tokens and cost per table. Runtimes deployed before this release
do not tag their calls; `gregale data-api deploy` upgrades it.

## Related

- [Data API](data-api.md): the everyday tasks.
- [React to row changes with change hooks](data-api-change-hooks.md).
- [Querying a Data API](data-api/querying.md).
- [Agent access through MCP](data-api-reference.md#agent-access-through-mcp):
  let agents search under RLS.
