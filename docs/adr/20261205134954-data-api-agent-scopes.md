# ADR-20261205134954: Per-agent scopes for Data API MCP tools

- Status: Accepted
- Date: 2026-12-05
- Related: ADR-20261129150000 (Data API MCP tools; amendment 1, writes need
  data:read), ADR-20261030133644 (connected agents), ADR-20261021180534
  (server-key limits), ADR-20261130180000 (row history)

## Context

An owner turns on MCP data tools per Data API with one setting for every
agent: an optional subject (`--mcp-subject`) and an optional read-only flag
(`--mcp-read-only`). Since amendment 1 of ADR-20261129150000, hosted agents
with write access get the write tools too. An owner with a support bot, a
reporting agent and a coding agent cannot give each of them different
tables, a different identity, or reads only.

## Decision

- **Named agent scopes on the Data API.** The owner adds a scope per
  connected agent:

  ```sh
  gregale data-api agents add shop-data support-bot --connection <id> \
    --tables orders,customers --functions refund_order --subject svc_support --read-only
  gregale data-api agents list shop-data
  gregale data-api agents remove shop-data support-bot
  gregale data-api agents mode shop-data only-listed   # or: all
  gregale data-api agents activity shop-data [--agent support-bot]
  ```

  `--connection` is the id `gregale mcp connection list` shows: the API key
  the agent uses. A hosted OAuth sign-in's mcp-login key keeps its id while
  apid slides it, so one scope covers agent keys and OAuth connections alike.
  App agents (deploy tokens) are connections too. A key minted by
  `gregale keys rotate` keeps its predecessor's scope: apid follows
  `rotated_from_id` (at most 8 keys back) and moves the scope to the new key
  on its first request, so an unlisted rotated key never falls back to the
  API-wide access.
- **What a scope limits.**
  - `--tables` and `--functions`: the agent may only read and write those
    relations and call those functions. Entries keep the form they were
    written in, because apid cannot see the API's `DATA_API_SCHEMAS`: a bare
    `orders` is `orders` in the API's first exposed schema and matches
    requests that name no schema; `app.orders` matches requests that name
    schema `app`. A mismatch is refused, never widened.
  - Relations a `select=` embeds (`select=*,customers(*)`, aliases, hints,
    spreads, nested) must be listed too, in the request's schema; a select
    apid cannot classify is refused. This mirrors the runtime's own reader
    for public reads.
  - `gregale_get_data_schema` shows only listed paths, definitions and
    named parameters (`rowFilter.<table>.*`, `body.<table>`). With an
    allowlist, signed file links need `storage_objects` in `--tables`, and
    index advice (the owner's inventory) is refused. No list at all means no
    limit; once either is given both are allowlists, so `--tables` alone
    allows no function calls (a security-definer function could read past
    the tables).
  - `--subject`: the agent acts as this `X-Gregale-Subject`, replacing the
    API-wide `--mcp-subject`.
  - `--read-only`: no writes for this agent, whatever its connection allows.
    The API-wide `--mcp-read-only` still applies to every agent.
  - Every request from a listed agent carries `X-Gregale-Agent: <name>`; the
    runtime turns it into the `gregale_agent` claim, so RLS policies can tell
    agents apart. The runtime reserves the claim: it never comes from a user's
    JWT, and only a server key may set it.
- **Unlisted agents.** By default (`mode all`) an agent with no scope keeps the
  API-wide settings, as before. `mode only-listed` refuses an unlisted agent
  credential (`data_api_mcp_agent_not_listed`). The owner's own keys and
  dashboard sessions are not agent credentials (`agentconnections.Kind`) and
  always use the API-wide settings.
- **Enforcement is in apid**, before the request leaves for the Data API, so
  no runtime change is needed for tables, subject or read-only. Only the
  claim needs the new runtime; an older runtime ignores the header.
- **Storage.** `data_api_mcp_agent_scopes` (one row per API and connection,
  name unique per API) references `data_api_mcp_keys`, so `--mcp off`
  forgets the scopes with the key. `data_api_mcp_keys.agents_only_listed`
  holds the mode. Limits live in `pkg/api/limits.go`: scopes per API,
  entries per list, name length.
- **Activity.** Write, delete and sign-file audit lines gain `agent` and
  `connection_id`; refusals are audited as `data_api.mcp_refused` with a
  reason (`not_listed`, `outside_scope`). Every Data API MCP audit line also
  carries `app_id`, so `/v1/audit-events?app_id=` and
  `gregale_list_audit_events` find them. `agents activity` and the MCP tool
  `gregale_get_data_agent_activity` (diagnose, `data:read`) read them from
  `/v1/audit-events`, with no new route, one app-filtered query per request
  kind so settings changes and other apps do not crowd them out. Reads stay
  unaudited.
- **Who may manage scopes.** The same as `--mcp on`: `deploy:write` with
  MFA. Agent credentials may not change scopes. An agent credential sees
  only its own scope in `GET .../agents` and only its own `data_api.mcp_*`
  lines in `/v1/audit-events`.

## Consequences

- An owner can give each agent the least access it needs, and RLS can use
  `gregale_agent`.
- Scopes are forgotten with `--mcp off`; turning the tools on again starts
  with none.
- A removed or revoked connection leaves its scope behind until the owner
  removes it; `agents list` marks scopes whose connection is gone.

## Alternatives considered

- **Scopes on the API key.** Rejected: data rules would live away from the
  API, changing them would need a new key, and one key could not have
  different scopes on different APIs.
- **A server key per agent.** Rejected: it multiplies sealed keys and slots,
  and the runtime's slot permissions cannot express a subject per agent.
- **Refuse unlisted agents by default.** Rejected: it would break existing
  MCP setups; strict mode is one command away.
