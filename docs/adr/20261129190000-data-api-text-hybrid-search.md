# ADR-20261129190000: Data API full-text and hybrid search

- Status: Accepted
- Date: 2026-11-29
- Related: ADR-20261129150000 (vector search), ADR-20261129170000
  (embeddings done by the Data API), ADR-20261026140223 (RLS required),
  ADR-900 (allowlisted RPC)

## Context

`data-api search add` gives a table vector search, and with `--embed-with`
the Data API embeds rows and queries. Most "search my data" features also
need keyword search: exact names, codes and phrases that embeddings rank
poorly. Customers write a tsvector column, an index and a ranking function by
hand, and get the RLS and grant details wrong. Combining keyword and vector
rankings (hybrid search) is the common answer for quality, and is harder
still to write.

Counting rows was also on the list. Exact, planned and estimated counts
already pass through: the runtime forwards `Prefer` and `Range`, PostgREST
answers `Content-Range`, CORS exposes it, and the typed client's `page()`
uses it. It needed documentation and a test, not a feature.

## Decision

Owner decisions (2026-11-29, all recommended):

1. **`search add --text COLUMNS`** writes, in the next numbered migration:
   - a stored generated column `search_text tsvector` (`--text-column NAME`)
     over the columns, weighted A, B, C, then D in the order given. A
     generated column of that name is replaced, so a changed `--text` takes
     effect; any other column of that name stops the migration;
   - a GIN index;
   - `search_<table>(query text, match_count integer DEFAULT 10)`, SECURITY
     INVOKER (RLS filters every match), reading `websearch_to_tsquery`
     syntax (quoted phrases, `or`, `-word`) and ordering by `ts_rank_cd`,
     capped at 100 rows, annotated `@gregale:rpc`.
   It needs no pgvector and works with or without vector search.
2. **Language:** `english` by default; `--language` takes any text search
   configuration (`simple`, `german`, ...), cast to `regconfig` so an
   unknown one fails in the migration.
3. **`--hybrid`** (with `--text` and `--embed-with`) also writes
   `hybrid_search_<table>(query text, match_count integer DEFAULT 10)`: each
   ranking offers its best `3 × match_count` candidates through its index
   (GIN for keywords, HNSW for vectors, ordered by an InitPlan value so the
   index is used), and rows are ordered by reciprocal rank fusion,
   Σ 1/(60 + rank). The query vector is the one the Data API computed for
   this text: `gregale_embed_targets.hybrid_function` names the function, the
   runtime embeds `query` for it as for `match_<table>`, and
   `gregale_embed_query` checks the header against model and text. A later
   `search add` without `--hybrid` keeps an existing `hybrid_function`.
   Hybrid needs Data API embeddings; bring-your-own vectors are refused.
4. **Counts:** documented under "Counting rows" in `docs/data-api.md`
   (exact, planned, estimated; cost on large tables; the SQL deadline as the
   bound) with a runtime test that the preference and `Content-Range` pass
   through.

## Consequences

- Adding the generated column rewrites the table once under the migration's
  lock timeout; large tables should apply it in a quiet window.
- `search_text` is a real column, returned by `select=*` and in generated
  types, like the embedding column.
- Ranking is PostgreSQL's (`ts_rank_cd`); there is no typo tolerance.
  Hybrid search compensates for wording, not spelling.
- `hybrid_search_<table>` answers only through the Data API (it needs the
  gateway's query header), like text queries on `match_<table>`.
