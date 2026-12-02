# ADR-20261130140000: Change webhook value filters, test deliveries and search tuning tools

- Status: Accepted
- Date: 2026-11-30
- Related: ADR-20261129210000 (no-code change hook actions),
  ADR-20261022121642 (change hooks), ADR-20261129190000 (full-text and
  hybrid search), the Data API MCP data tools, outbound AI tag usage

## Context

No-code change webhooks (ADR-20261129210000) filter by table, operation and
changed columns. The common ask, "tell me when an order becomes paid", also
needs a value filter. Without a test delivery, an owner finds out the
receiver is broken only when real data changes.

Search (keyword, vector, hybrid) is set up with one command, but there is no
way to compare what the rankings return for a query, or to see which table's
embeddings cost what.

## Decision

Owner picked items 2 and 3 of the proposed list on 2026-11-30 and asked to
continue without further questions; the details below are the defaults
chosen.

1. **`when` value filters.** A `data_change` rule takes
   `"when": {"status": "paid"}`: up to 8 columns
   (`AppWebhookDataChangeWhenMax`), each a JSON scalar of at most 256 bytes
   (`AppWebhookDataChangeWhenValueMaxBytes`). A change matches when every
   column equals its value in the new row (insert, update) or the old row
   (delete). A missing row or column does not match. Numbers compare by
   value (`big.Rat`); strings, booleans and null compare exactly. No ranges
   or expressions: equality covers the stated need and keeps matching cheap
   and predictable. CLI: `hooks subscribe --where COL=VALUE` (repeatable; a value
   that parses as a JSON scalar keeps its type, anything else is a string).
   No migration: the rule lives in the existing `data_change_filter` jsonb.
2. **Test deliveries.** `POST /v1/apps/{slug}/webhooks/{id}/data-change-test`
   (`{table?, op?}`) builds a sample change that matches the chosen rule
   (the first rule and its first operation by default; a row of `id: 0` plus
   the rule's `when` values, and its changed columns), marked
   `"test": true`, and records it as a normal `data_api.change` delivery:
   signed, retried, logged and subject to the outbox caps. Deploy-write
   scope and MFA, like the other webhook writes. CLI:
   `data-api hooks test NAME --webhook URL [--table T] [--op OP]`.
3. **`data-api search test`.** The CLI calls `search_<t>`, `match_<t>` and
   `hybrid_search_<t>` through the existing MCP data tools read route (GET
   RPC with `query` and `match_count`), so results are what the MCP subject
   sees under RLS and the runtime embeds the query as for any caller. It
   needs the MCP data tools on; no apid route or runtime path is added.
   Missing functions show as not set up; vectors and tsvectors are never
   printed.
4. **`data-api search costs`.** The runtime adds `data_api_table=<table>` to
   the AI tags of every embedding call (indexing and queries). The CLI sums
   the tag usage exports of the app's AI integrations for that key over
   1–31 UTC days and prints calls, input tokens and cost per table (integer
   millicents).

## Consequences

- Value filters are evaluated in apid per change and webhook; at ≤16 rules
  × ≤8 columns per webhook this is negligible.
- Test deliveries take outbox room like real ones.
- `search test` spends AI tokens on the vector and hybrid queries; the docs
  and CLI help say so.
- Release order: apid N-1 ignores unknown JSON fields, so it would store a
  rule without its `when` and deliver every change of the table. apid must
  roll out before a CLI that sends `--where` (control plane before CLI
  release, the normal order). `search costs` shows nothing for runtimes
  deployed before this change; the output says to run `data-api deploy`.
