# ADR-20261129150000: Data API MCP tools, vector search and organization roles

- Status: Accepted
- Date: 2026-11-29
- Related: ADR-20261129120500 (Data API easy start path), ADR-650
  (schema-generated Data API), ADR-20261021180534 (server-key limits),
  ADR-20261117215858 (MCP PostgreSQL queries), ADR-1190 (application Auth),
  ADR-20261026140223 (RLS required), ADR-900 (allowlisted RPC)

## Context

After the easy start path, three customer problems were still open:

- Agents connected to Gregale's MCP server can query a managed database only
  through the read-only agent login (`gregale_query_postgres`), which ignores
  the application's row-level security and cannot write. Customers who build on
  the Data API want agents to read and change application data under the same
  policies as their users.
- Semantic search ("find similar documents") needs pgvector, an index, a
  column and an RLS-safe function. Customers write all of it by hand, and the
  release cannot grant EXECUTE on a function whose argument is `vector`.
- Team apps need "members read, admins write" within an organization. The
  Auth app can already put `org_id` and `org_role` in tokens
  (`gregale auth config NAME --org-claims on`), but `data-api policy add`
  defaults its tenant claim to `tenant` and has no role shape.

## Decision

Owner decisions (2026-11-29), second improvement batch:

1. **MCP data tools, opt-in per API.**
   `gregale data-api configure NAME --mcp on [--mcp-subject SUB] [--mcp-read-only]`
   - The CLI mints a server key in a dedicated slot `m`, stores its permissions
     and hash as app secrets, and sends the key to apid.
   - App secrets are sealed for the runtime only, so apid keeps its own copy
     in `data_api_mcp_keys`, sealed to the account and host recipients under
     namespace `data_api_mcp:<app>`.
   - `--mcp off` removes apid's copy first, then the hash, then the permissions.
   - apid relays each tool call to the API's public URL with
     `Authorization: Bearer <key>` and, when set, `X-Gregale-Subject`. So
     row-level security, server-key permissions, usage caps and request logs
     all apply as for any trusted backend.
   - Reads (`gregale_get_data_schema`, `gregale_query_data`,
     `gregale_call_data_function`) need `data:read` and app consent.
   - Writes (`gregale_insert_data`, `gregale_update_data`,
     `gregale_delete_data`, `gregale_call_data_write_function`) need
     `deploy:write`, are listed only on write-enabled connections, and go
     through the agent approval gate. Deletes are classified destructive;
     enabling is classified a credential change.
   - Update and delete require a filter.
   - Limits live in `pkg/api/limits.go`:
     - query string 4 KiB; body 256 KiB; response 1 MiB;
     - timeout 20 s; default limit 100, capped at 1000.
   - Writes are audited without row contents.
   - A read-only key refuses writes before any request (`data_api_mcp_read_only`).

2. **Bring-your-own-embedding vector search.**
   `gregale data-api search add SCHEMA.TABLE --dimensions N` writes the next
   numbered migration. The migration:
   - adds a `vector(N)` column (default `embedding`) and an HNSW index
     (`--distance cosine|l2|inner`);
   - creates `match_<table>(query_embedding double precision[], match_count integer DEFAULT 10)`,
     a STABLE, SECURITY INVOKER SQL function that returns the table's rows,
     nearest first, and skips rows without an embedding;
   - limits `match_count` to 1..100 and sets `hnsw.iterative_scan = strict_order`,
     so RLS filtering does not starve results;
   - is revoked from PUBLIC and annotated `@gregale:rpc`.

   The argument is `double precision[]` so the release grants EXECUTE through
   its existing type support. The migration finds pgvector's schema and fails
   with a hint when the database has not run
   `gregale postgres extensions enable DB vector`. It never creates the
   extension itself. Generating embeddings (`--embed-with MODEL` through the AI
   gateway and change hooks) is a follow-up.

3. **Organization roles in starter policies.**
   - `data-api policy add --tenant-column COLUMN` now compares the column with
     the `org_id` claim by default. `--tenant-claim` still overrides it.
   - `--write-roles owner,admin` (needs `--tenant-column`) splits the policy:
     - every member of the tenant reads;
     - only the listed `org_role` values insert, update and delete.
   - Each run drops both shapes' policy names, so switching shapes is a rerun.
   - The CLI reminds the owner that tokens carry these claims only with
     `--org-claims on`. The claims exist only when the Auth app uses
     organizations.

## Consequences

- An agent can work on application data with the same policies as users,
  and each write waits for a person to approve it. An owner who wants an agent
  to act for a user sets `--mcp-subject`. Without it, owner-only policies
  return no rows.
- apid holds one more credential per opted-in API. It is sealed at rest. It
  is never returned by the settings API. It is deleted with the app.
- The runtime accepts the `m` slot beside `a` and `b`. Request logs show
  `server_key_slot: m` for agent traffic.
- Changing the `--tenant-claim` default is a CLI change only. Already
  written migrations keep the claim they were rendered with.

## Alternatives considered

- **Use the read-only agent login for MCP data reads.** Rejected: it
  bypasses RLS and cannot write.
- **Let apid read the app's server-key secret.** Rejected: app secrets are
  sealed for the runtime, and widening that boundary affects every secret.
- **Take a `vector` argument in the match function.** Rejected until the
  release's type mapping supports pgvector. The array cast costs one
  conversion per call.
- **Always add org claims to tokens.** Rejected: most apps have no
  organizations, and the claims would be empty noise.

## Amendment 1 (2026-12-05): writes need data:read too

**Context.** The MCP bridge listed the write tools only when the connection's
capabilities held `deploy:write`. Hosted capabilities never hold it: they
carry data and other consent scopes, and write access arrives as the
connection's write grant (an agent key's `deploy:write`, an OAuth grant's
write scope). So hosted agents never saw the write tools. Separately, apid's
write and delete routes checked only `deploy:write`, yet insert, update and
delete return the rows they change, so a key without `data:read` could read
rows through an approved write.

**Decision.**

- The bridge lists `gregale_insert_data`, `gregale_update_data`,
  `gregale_delete_data`, `gregale_call_data_write_function` and
  `gregale_restore_data_history` on write connections that also hold
  `data:read`.
- `POST /v1/apps/{slug}/data-api/mcp/write` and `.../mcp/delete` require both
  `deploy:write` and `data:read` (admin keys and dashboard sessions pass both).
- The OAuth consent text for `data:read` says that with write access the
  agent may also ask to change rows, each change approved by a person.

**Consequences.** OAuth connections with write access and `data:read` now get
the write tools; every write still waits for a person's approval. An API key
with `deploy:write` but not `data:read` can no longer call the write or
delete routes.

## Amendment 2 (2026-12-07): reads never ask for approval

**Context.** `POST /v1/apps/{slug}/data-api/mcp/read` was not on the agent
approval safe list, so every MCP read (schema, rows, `GET` functions,
indexes, history, signed file links) counted as a production change and
waited for a person (prod journey on rc.398, 2026-12-06).

**Decision.**

- The read route is on the safe list as a whole. The Data API's row-level
  security and the agent's scope (ADR-20261205134954) decide what a read
  returns. Writes and deletes stay gated by the agent approval settings
  (ADR-20261104140058, amendment 2026-12-06).
- Signed file links (`sign_file`, up to 7 days) are part of the read route
  and so need no approval either. This follows the signed-link decision
  (ADR-20261021101510 amendment): anyone who can read the row may mint a
  link of any allowed length. A link is a bearer share of a file the agent
  could already download; each one is audited as `data_api.mcp_sign_file`.

**Consequences.** Agents read without waiting for anyone. An owner who wants
no long-lived links from agents gives the agent a read-only scope without
`storage_objects` in its `--tables` allowlist (ADR-20261205134954), not an
approval.
