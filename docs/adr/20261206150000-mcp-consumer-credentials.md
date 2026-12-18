# ADR-20261206150000: Per-consumer upstream credentials for sold MCP servers

- Status: Proposed (dark behind the `mcp_consumer_credentials` platform flag
  and a per-app declaration)
- Date: 2026-12-06
- Related: ADR-120 (consumer keys), ADR-20261124094745 (self-serve MCP
  consumers), ADR-20261122194324 (MCP gateway auth), ADR-20261022111812 (seal
  domains), ADR-20261110210000 (customer secrets open only on the control
  plane; slice 3i, edge header values by reference), ADR-1141 (guest metadata
  endpoint)

## Context

A seller can price and cap an MCP server (ADR-20261123192254) and let
strangers sign up or sign in as consumers (ADR-20261124094745). Most useful
MCP servers wrap a third-party API: GitHub, Linear, a CRM, an LLM provider.
Today the server can call that API only with **the seller's own** key, so:

1. The seller pays for every customer's upstream usage and carries their
   rate limits.
2. The server can act only as the seller, never on a customer's own data
   (their repositories, their tickets).
3. Sellers who want per-customer keys put them in tool arguments. The key
   then goes through the model's context, the MCP client's logs and Gregale's
   request logs and insights.

The gateway already knows which consumer is calling
(`Authenticated.ConsumerID`, for both consumer keys and OAuth consumers).
It sends the app nothing about the consumer, and there is no place to keep a
consumer's secret.

## Decision

Owner choices (2026-12-06): deliver credentials by header **and** offer a
fetch API; consumers enter them on a hosted page, through MCP elicitation
and through the consumer API/CLI; the gateway refuses a call that misses a
required credential; all plans; a new seal domain.

### 1. Seller declares fields

`consumer_credential_fields` (app, name, label, help_url, pattern,
required, delivery, created_at), at most
`api.ConsumerCredentialFieldsMax` (8) per app:

- `name`: `[a-z][a-z0-9_]{0,31}`, unique per app.
- `label` (≤ 80 bytes) and `help_url` (HTTPS, ≤ 512 bytes) show on the
  entry page ("Create a token at https://github.com/settings/tokens").
- `pattern`: an optional RE2 regexp (≤ 256 bytes) that apid checks on entry,
  so a pasted value of the wrong kind is refused at once and not on the
  upstream call.
- `required`: the gateway refuses a call without it (section 4). An optional
  field is sent when present and the app decides.
- `delivery`: `header` (default) or `fetch` (section 5).

`gregale mcp credentials declare APP NAME --label … [--help-url …]
[--pattern …] [--optional] [--delivery fetch]`, `… list APP`,
`… remove APP NAME` (`PUT/GET/DELETE /v1/apps/APP/consumer-credential-fields`).
Removing a field deletes every consumer's stored value for it.

### 2. Consumers store values

`consumer_credentials` (account, app, consumer, field name, sealed value,
key id, created_at, updated_at), unique on (consumer, name). The row cascades
when the consumer or the field is deleted. Rotation overwrites the row;
revocation deletes it. A value is at most `api.ConsumerCredentialValueMaxBytes`
(4 KiB) and must be a valid HTTP header value.

- **Sealing.** apid seals each value to the new `consumer` seal domain
  (namespace `consumer-credential`), with a binding to the account, app,
  consumer and field name (`secretbox.Binding`). Only secretd holds the
  `consumer` identity; apid holds only the recipient. So no daemon that
  serves the seller (apid, gatewayd, vmmd, the guest) can open a value
  outside a call, and a value moved to another consumer's row fails the
  binding.
- **Nobody reads it back.** The APIs list names and `updated_at` only. The
  seller never sees values in any API, export or log; the seller sees only
  "set / not set" counts per field.

Three ways in, all through apid:

1. **Hosted page.** `/v1/consumer-signup/APP/credentials?token=…`, opened by
   a link token like the upgrade link's (ADR-20261124094745 §3): an HMAC
   over (consumer, app, purpose `credentials`, expiry), valid 1 hour. The
   page shows each field's label, help link and "set" state, and takes new
   values. After sign-up the key page links to it.
2. **MCP elicitation (URL mode).** Section 4's refusal is the MCP
   `URLElicitationRequiredError` (JSON-RPC `-32042`) and carries the hosted
   page's URL. Clients that support URL elicitation open it; others show the
   message and the URL. The value goes into a Gregale page, never through the
   MCP client or the model, which is what the MCP spec requires for secrets.
   Form-mode elicitation is not used.
3. **API/CLI.** With the consumer key: `PUT /v1/consumer-credentials/APP/NAME`
   (`{"value": "…"}`), `DELETE …/NAME`, `GET /v1/consumer-credentials/APP`
   (names and dates). CLI: `gregale consumer credentials set|unset|list`,
   which reads the value from stdin or a prompt, never an argument.
   OAuth consumers use the hosted page.

### 3. Delivery by reference (header mode)

The gateway never sees a value, the same as sealed edge header values
(ADR-20261110210000 slice 3i):

- After consumer auth and the MCP policy pass, for an app with declared
  fields, the gateway (1) removes every client-sent header named
  `Gregale-Consumer-*` or `Gregale-Credential-*`, (2) sets
  `Gregale-Consumer-Id`, and (3) for each `header` field the consumer has set
  (a metadata lookup, cached 60 s per consumer, invalidated by apid's
  `consumer_credentials` notify), records a reference
  `ConsumerCredentialHeader{name: "Gregale-Credential-<Name>", consumer_id,
  field}` in the forward's init frame.
- The instance's vmmd opens the references through secretd's new
  `OpenConsumerCredential(target_app_id, consumer_id, field)` with the
  node's leaf, and adds the headers after the request's own. A failed open
  refuses the request (503), the same as an edge header value: the app never
  gets a call that should have carried a credential.
- secretd authorizes like `OpenEdgeHeaderSecret`: the caller owns the app or
  holds a grant for it, the row belongs to that app, and the binding holds. It
  records each open in `secret_open_audit`.
- Header names are fixed (`Gregale-Credential-` + the field name with `_` as
  `-`), so one field cannot overwrite a platform header.

### 4. Missing required credential: the gateway refuses before wake

When a required field is not set for the consumer, the gateway answers a
`tools/call`, `prompts/get` or `resources/read` with HTTP 200 and the
JSON-RPC error `-32042` (`URLElicitationRequiredError`): message
"<Server> needs your <Label> before it can run this tool", and
`data.elicitations[0] = {mode: "url", url: <hosted page>, elicitationId}`.
Other MCP methods (initialize, tools/list) pass, so clients can still list
tools. Non-MCP requests get a `428 consumer_credential_required` problem
with `setup_url`.

The refusal happens before the app wakes and before billing, so it is not
billed and does not count toward plan caps. The URL comes from apid
(`Auth.ConsumerCredentialsLink`, cached by the gateway per consumer for
10 minutes). With apid unreachable the error still goes out, without the URL.

### 5. Fetch mode

For sellers who do not want the value in every request (an SDK that keeps
the key in a client object, or a field used only by some tools). For a
`fetch` field, vmmd puts a ticket in the request instead of the value:
`Gregale-Credential-Ticket`, 32 random bytes kept in vmmd memory for that
instance, app, consumer and set of fields, valid for the request plus 60 s.
The guest exchanges it on its instance-bound metadata endpoint
(`GET /v1/consumer-credentials/NAME`, ticket header), and vmmd opens it
through secretd only then. A ticket works only on the instance that got it,
only for that consumer, and only while the call is in flight. A seller
cannot use it to read a consumer's credential later.

### 6. Limits and plans

All plans. New entries in `pkg/api/limits.go`:
`ConsumerCredentialFieldsMax = 8`, `ConsumerCredentialValueMaxBytes = 4096`,
`ConsumerCredentialLabelMaxBytes = 80`,
`ConsumerCredentialHelpURLMaxBytes = 512`,
`ConsumerCredentialPatternMaxBytes = 256`,
`ConsumerCredentialLinkTTL = 1h`. Storage is not billed. A refused call
(section 4) is not billed.

### 7. Rollout

- The `mcp_consumer_credentials` platform flag gates declaration. Without
  it, apid refuses `PUT …/consumer-credential-fields`. Withdrawing the flag
  stops new declarations. The gateway still enforces existing ones,
  because removing a required-credential check would send calls the server
  cannot serve.
- The `consumer` domain is staged on the control plane only (secretd), like
  `runtime` after slice 3d. Until it is staged, apid refuses entry
  (`503 consumer_credentials_unavailable`). Values are never sealed to the
  fleet identity.
- Versions: the gateway sends references only to a vmmd that announces
  `consumer_credential_headers` in its capabilities. Otherwise it refuses
  the call (503), so an old node never forwards a call without its
  credential.

## Slices

1. Schema, seal domain, limits, state store.
2. apid: field declarations, consumer API, hosted page, link token; CLI.
3. secretd `OpenConsumerCredential`; vmmd references and injection; gateway
   strip/stamp/refuse with URL elicitation.
4. Fetch mode tickets and the metadata endpoint.
5. Journey `tests/journeys` (sign up, call → `-32042`, set on the page,
   call → tool sees `Gregale-Credential-*`), runbook, docs.

## Compatibility

Expand-only migration. New proto fields are optional. New pkg/api JSON keys
are `omitempty`. An app with no declared fields behaves as before, except
that the gateway also removes client-sent `Gregale-Consumer-*` and
`Gregale-Credential-*` headers, which no app could trust before.

## Consequences

- Sellers can sell servers that act on each customer's own upstream
  account, and stop paying for customers' upstream usage.
- Customer keys stay out of tool arguments, model context and logs, and
  open only on the control plane, per call, with an audit row.
- The cost: one more secretd open per call per credential, on the wake
  path for header mode. secretd's per-node distinct-app budget is
  unchanged (the app was already opened for its own secrets).
- Not addressed here: OAuth-to-upstream (a consumer connecting their GitHub
  through OAuth rather than pasting a token). It is the natural follow-up
  and reuses these rows with a refresh-token field type.
