# ADR-20261224200000 · Sandbox names, expiry warnings, credential rules, model and npm credentials, request forwarding

- **Status:** proposed (owner decisions, 2026-12-24: names "Per account, reusable"; a request no rule allows "Refuse with a clear 403"; extend "Up to the plan's cap"; forwarding "Placeholder only")
- **Date:** 2026-12-24
- **Builds on:** ADR-20261027090013 (sandbox sessions), ADR-20261210083328 (sandbox events), ADR-20261208174206 (credential brokering), ADR-20261202083459 §1 (customer egress proxies)

## Context

A comparison with Vercel Sandbox (2026-12-24) found six things customers of a sandbox service expect and Gregale lacks. A client must store a session's id to find it again. Nothing says a session is about to end. A brokered credential opens everything its token opens on its hosts. An agent in a sandbox needs a model key and an npm token arranged by hand. A company cannot see or approve the requests an agent makes.

Changing a live session's lifetime within the plan already exists: `PATCH /v1/sandboxes/{id}` with `lifetime_s`. It is unchanged.

## Decision

### 1. Names

- `POST /v1/sandboxes` takes `name`: 1-63 lowercase letters, digits and inner hyphens. `GET /v1/sandboxes?name=` finds it.
- A name is unique among the account's **open** sessions: those that have not ended and were not asked to close. Closing a session frees its name at once, before its VM is gone.
- `get_or_create: true` answers `200` with the open session of the name and a fresh token, or creates it with `201`. The request's other fields shape only a new session; an existing one is returned as it is. A paused session is returned paused, and its next call resumes it.
- Without `get_or_create` a taken name is `409 sandbox_name_taken`.
- The lookup and the insert share the account's lock, so two creates at once make one session.
- A session of another platform tenant is never returned: the name is taken. A session linked to an app, or with an OIDC identity (ADR-20261223213000), needs the access its `GET` needs, because the answer carries its token; stored idempotent answers are kept apart by that access. A request that names an identity is never answered with a session that has another one, or none: the name is taken.
- A batch, a fork and a start from a checkpoint take a name, numbered for several sessions (amendment 2).

### 2. `sandbox.expiring`

- agentd publishes it when an ephemeral session's end is `SandboxExpiringWarnSec` (60 s) away, or half the idle timeout when that is shorter. The end is the lifetime, or the idle timeout when that comes first; `reason` says which (`lifetime` or `idle`), and `expires_at` when. A near idle end does not hold back the lifetime's warning, so a busy session with a short idle timeout still gets its minute.
- It is published once per end. A call, or a longer lifetime, moves the end, and the new one is warned about again.
- Persistent sessions pause rather than end, and are not warned about.
- It reaches the bus and account webhooks as the other sandbox events do. Delivery is not guaranteed before the end.

### 3. Request rules on a credential

- A brokered credential takes `allow`, up to 16 rules of `methods`, `paths`, `query` and `headers`. Every part a rule sets must match. A path is matched one decoded segment at a time: `*` is one whole segment and a final `**` the rest.
- A host is *ruled* when a credential for it has rules. A request to a ruled host goes out when a rule allows it, or when another credential of the host has no rules. A request that carries a ruled credential's placeholder goes out only when that credential's own rules allow it.
- Any other request is answered by the proxy: `403` with code `sandbox_request_not_allowed`, naming the request and what the credential's rules allow. It never repeats the query or a value.
- On a ruled host the proxy also refuses what a server could read as another request: empty, dot or doubly encoded segments, backslashes, an encoded slash under a wildcard, and method or URL override headers. A `headers` rule is checked against what the host receives, without the headers `Connection` names or the proxy drops. Port 80 to such a host is closed.
- `use: rules` puts rules on hosts with no credential (amendment 1). It has `hosts` and `allow` and no value. On such a host a request goes out only when these rules or a ruled credential's own allow it: a credential without rules, or an npm token, does not open it. A ruled credential's placeholder still goes only where its own rules say. Forwards are chosen first.
- Rules guard what the credential's hosts are asked by name. They do not inspect bodies (a GraphQL `POST` is one path) and do not replace the session's domain rules.

### 4. npm tokens (`use: npm`)

- The proxy adds `Authorization: Bearer <token>` to `GET` and `HEAD` requests to the registry that carry none. The guest gets no variable, no `.npmrc` and no placeholder, so npm, pnpm, yarn and bun work unchanged.
- Other methods go out without the token: `npm audit` works, and nothing in the sandbox can publish.
- `hosts` defaults to `registry.npmjs.org`. Another registry also needs the project's own `@scope:registry=` line, which holds no secret.

### 5. Model access (`use: model`)

- The credential names one AI integration of the account and an AI gateway access token (ADR-1431), from a secret group or inline. apid checks that the integration is the account's, enabled and an AI one.
- The session gets the provider SDK's base URL and key variables (`OPENAI_*`, `ANTHROPIC_*`, else `GREGALE_AI_<PROVIDER>_*`); the key is a placeholder. The token goes only to `ai.gregale.dev/i/<integration>/`, by an implied rule.
- The customer's provider key stays in the AI gateway, whose caps, logs and guardrails apply. Models Gregale supplies itself are out of scope here.
- apid does not mint the token: an app holds at most 20 live ones, fewer than an account's sessions.

### 6. Forwards (`use: forward`)

- Requests to `hosts` that `allow` names (all of them without it) go to the customer's own HTTPS `url` instead. `allow` takes methods and paths only, since the sandbox controls its query and headers.
- The service gets the request as the sandbox sent it: **placeholders, never a value**. The proxy adds `Gregale-Forward-Id`, `-Timestamp`, `-Url`, `-Host`, `-Sandbox-Id` and `-Signature`, and drops any `Gregale-Forward-*` header the sandbox sent, spelled with `_` too.
- The signature is `v1=` and the hex HMAC-SHA256, keyed with the forward's value, of `v1`, the ID, the timestamp, the session, the method and the URL, joined by newlines (amendment 1). The signed URL's path and query are the ones the service receives after its own base path, without query parameters the proxy cannot parse; the service compares them, and refuses a repeated ID. The value itself is never sent. The body is not signed: it streams, and TLS to the service protects it.
- Its answer is the sandbox's answer. A service that cannot be reached is a `502`; the request never falls back to the host.
- The service's name is resolved at each dial and must be a public address, on port 443, within the account's egress policy. A session with an egress proxy reaches it through that proxy.
- A path-matched forward errs toward the customer's service: a method or path that differs from the rule's only in case, a trailing slash or `;parameters` is forwarded too, and a path another server could read differently is refused as in §3. The proxy cannot know a server's own aliases (`/refunds.json`): a customer whose host has them leaves out `allow`, or names them.
- A network change is refused when it would deny a kept forward's service, as create is. The audit record of a credential change names each forward's `url`.
- An agent cannot ask for a forward through MCP or `gregale_sandbox`.

### 7. Rollout and version skew

- Names and `sandbox.expiring` need no switch: they are apid, agentd and Postgres only. An older agentd warns of nothing.
- §3-§6 need `FAAS_SANDBOX_CREDENTIAL_RULES=1` on apid, off by default, with `FAAS_SANDBOX_CREDENTIALS`. Turn it on once every agentproxyd and vmmd runs the release.
- An older node must not run such a session with its rules dropped. The sealed set, and vmmd's registration with agentproxyd, start with a marker (`requires: request_rules`) that has no placeholder. An older vmmd or agentproxyd refuses the set because of it, and the session fails closed with `credential_broker_unsupported`.

## Amendment 1 (2026-12-27): rules without a credential, signed forwards

Another branch built `network.request_rules` (ADR-20261226014200, never merged) beside this ADR's rules. Two ways to do one thing, with opposite answers for a request no rule names, would confuse customers. This ADR's API stays, and takes the two things it lacked:

- **`use: rules`** (§3). It is an entry of `credentials`, so sealing, live updates, forks and the refusal on older nodes work as they do for the other uses. Its hosts do not join the allow list as a credential's do: an allow rule opens every name below it too, which the rules do not guard, so a host the list leaves out is refused. An agent may set it through MCP: it can only narrow. The host is known by the name in the TLS hello, so a CDN that serves it under another name could be a way round for a host without a credential; the docs say to pair it with an allow list.
- **A signed forward** (§6) in place of the bearer token, which sent the key to the service on every request and said nothing about the request it came with.
- **A new broker cuts at the gateway.** A connection keeps the broker it was accepted under. When a VM's broker changes, agentproxyd closes the VM's open connections to every host the old or the new one brokers, and refuses one that raced the change. vmmd's conntrack cut (ADR-20261210094342 §4) knows only the addresses names were granted, and only the old credentials' hosts, so a connection opened before a host had rules could have gone on around them.

Not taken: `block` rules and first-match order (one rule list, one default), and rules that set headers.

Neither had been released, so nothing needs migrating.

## Amendment 2 (2026-12-27): names for forks, batches and checkpoint starts

The first version named only a plain create, so a client that forked or started from a checkpoint still had to store ids.

- **One field.** `POST /v1/sandboxes/{id}/fork`, `/v1/sandbox-checkpoints/{id}/start` and `/v1/sandboxes:batch_create` take `name`. One session gets the name itself; several get `name-1`, `name-2` and so on. The numbered names must be valid names too. A list of names was the alternative: more to type, and the count could disagree with it.
- **All or none.** The names are checked before the plan's caps, under the account's lock. If an open session has one of them, the request is `409 sandbox_name_taken` naming it, and no session starts.
- **`get_or_create`** finds one session, so it stays on `POST /v1/sandboxes`, now with `checkpoint` too. The session has the tenant of the checkpoint's source, so that tenant, not the request's, decides whether an open session is the one asked for. A fork copies a moment of its source; answering with an older fork would hide that, so forks have none.
- A fork does not take its source's name.
- The OpenAI Agents SDK client gets `getOrCreate(name, args)`. An open session keeps its files: the manifest is written into a new one only. The client fills the workspace after the create, so a second caller could get it half filled. A create with something to fill sets a label with a random value and writes that value to a file in the workspace when done; a caller that finds the label waits for the file. Its own value per create keeps a checkpoint's or snapshot's copy of the file from counting. The creator deletes the session when filling fails, since the others are still waiting, and leaves it when there was nothing to fill, since they may be working in it. The E2B-compatible SDKs do the same for envs, folders, ports and a storage state, with the same label and file, so the SDKs wait for each other. `sync` ignores the file. A client that is not an SDK (the CLI, MCP, the API itself) does not wait.
- An SDK `fork` in which one session fails to start closes all of that call's forks, as a batch does: the caller never gets their ids, and they would hold their names.
- No migration and no switch: an older apid refuses the request with 400, since it knows no such field or option there.

## Consequences

- An account can hold a session by name, but a session's name is not a hostname and is not a lock: two clients that get one session share it.
- A credential with rules turns a host the sandbox could freely ask into one it cannot. That is the owner's choice over letting the request out without the credential.
- An agent that uses `GET` for a change the server accepts on `GET` is not stopped by a method rule.

## Verification

Unit tests cover the store, the handlers, the proxy (over real TLS and HTTP/2) and vmmd's opening of the set. Before the switch goes on: `test-metal` with a ruled host, a private npm package, a model call and a forward on a native node.
