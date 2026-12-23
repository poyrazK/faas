# ADR-20261214102716 · Sandbox browser sessions: request control

- **Status:** proposed (owner decisions, 2026-12-14: actions "block,
  modify request, mock response and resource-type presets", scope
  "session create plus live update", safety "egress rules still win")
- **Date:** 2026-12-14
- **Amends (when accepted):**
  - ADR-20261116182615 §1 (`browser` create options): `request_rules`.
  - ADR-20261128180713 §3 (browser actions): one action kind,
    `request_rules`, that a new route sends.
  - ADR-20261206083500 §4 (network capture): a request a rule handled
    says which rule and how.
- **Builds on:** ADR-20261206083500 §1 (the `start` process attaches to
  every page, iframe and worker, in every context, and serves a unix
  socket), ADR-20261206152828 §3 (an action talks to `start` over that
  socket), ADR-20261204171327 §3 (settings travel in the start command's
  environment), ADR-20261117091026 (web-mode egress is a domain policy
  the session's resolver enforces), ADR-20261208174206 §1 (brokered
  credentials reach the guest only as placeholders).

## Context

A browser session loads everything a page asks for, and an agent can only
watch it happen (network capture). Callers keep asking for the controls
Playwright's `page.route` gives a script:

1. **Speed and cost.** Images, video, fonts and ad or tracker scripts are
   most of a page's bytes and wall time, and an agent reading text needs
   none of them.
2. **Stubs.** Tests and agents want an API answered with a fixed
   response: a feature flag, a slow or flaky backend, a payment call that
   must not happen.
3. **Headers.** A site wants an API key, a tenant header or a bypass
   token on its own requests, or a header removed.

A caller can do all of this only by connecting Playwright over CDP and
keeping that connection open for the whole session. The agent tool, MCP,
the CLI and the SDKs' action calls cannot.

## Decision

### 1. Rules

A session has an ordered list of request rules. A request is matched
against them in order, and the first rule that matches handles it; a
request no rule matches goes ahead untouched. A rule is:

| field | meaning |
|---|---|
| `id` | the caller's name for it, unique in the list: 1–64 of `a-z0-9_-` |
| `url` | a URL glob, as Playwright's route globs: `**` matches any run of characters, `*` any run without a `/`, and everything else (`?` included) is literal. It matches the whole URL, query included, so `*://api.example.com/**` can't match `https://evil.test/?u=https://api.example.com/`. Optional when `resource_types` is set (then every URL). |
| `resource_types` | optional: any of `document`, `stylesheet`, `image`, `media`, `font`, `script`, `xhr`, `fetch`, `websocket`, `manifest`, `other` |
| `methods` | optional: HTTP methods, upper case |
| `action` | `block`, `modify` or `mock` |

`action: block` fails the request (`net::ERR_BLOCKED_BY_CLIENT`, the
error an ad blocker gives), so a page handles it the way it handles a
blocked ad.

`action: modify` sends the request on with changes:

- `set_headers` (name → value) adds or replaces request headers;
- `remove_headers` (names) drops them;
- `redirect_url` sends it to another `http`/`https` URL instead. The page
  still sees the URL it asked for (a transparent rewrite, as
  `route.continue({url})`); a page-visible redirect is a `mock` with
  status 302 and a `location` header.

`Host`, `Content-Length`, `Transfer-Encoding`, `Connection` and other
hop-by-hop headers can't be set or removed.

`action: mock` answers the request in the browser; nothing goes on the
network. It takes `status` (100–599, default 200), `headers` (name →
value) and one body source: `body` (text), `body_base64`, or `body_path`
(a file under `/workspace`, read when the mock first answers, so rules
set at create can name a file uploaded after the session is ready; until
the file can be read the mock answers with an empty body and a console
warning, and once read its body is kept). With no body source the body
is empty.

**Resource-type presets.** `block_resource_types` on create and on the
rules route is a shorthand: a list of resource types that becomes one
`block` rule, `id` `preset`, after the caller's rules. `["image",
"media", "font"]` is the usual one for reading pages. There is no ad or
tracker list: Gregale doesn't keep one, and a caller blocks known hosts
with `url` globs (`*://*.doubleclick.net/**`).

### 2. Egress still wins

Rules only shape traffic the session's network already allows:

- A `modify` request, a `redirect_url` included, goes out through the
  session's network as it would have. Its domain policy, network mode and
  egress proxy apply to where it actually goes, so redirecting to a
  refused host fails as the page asking for it would.
- A `mock` never leaves the VM, so egress can't refuse it on the way.
  `start` checks it instead: before answering, it resolves the
  request's host through the session's resolver, the one that enforces
  the domain policy (ADR-20261117091026). A name the resolver refuses
  fails the request (`net::ERR_NAME_NOT_RESOLVED`, what the page would
  have got), and the capture entry says the mock was refused. Results
  are cached per name for `SandboxBrowserRequestRuleResolveCacheSec`
  (30 s), so a live network update is honoured within that. An address
  host is refused unless it is the session's own loopback; the loopback
  is always allowed, as for actions. A session with network `none` can
  mock only its loopback.
- **Credentials stay brokered.** A header whose name the capture would
  redact (ADR-20261206083500 §2 and amendment 1: `authorization`,
  `cookie`, names containing `token`, `secret`, `key` and the rest) may
  be set only to a brokered credential's placeholder (ADR-20261208174206),
  alone or after a scheme word (`Bearer `) or a cookie name (`sid=`);
  nothing else may ride beside it. The egress gateway swaps the placeholder for the
  value on requests to that credential's hosts, as it does for a script.
  A literal secret is refused (`sandbox_browser_request_rule_secret`),
  so rules, which are stored and shown on reads, never hold one.
  Mock headers and bodies are the caller's own content and are not
  checked.

### 3. Where rules come from

- **Create:** `POST /v1/sandboxes` takes `request_rules` and
  `block_resource_types` on a browser session (not desktop). Stored as
  `sandbox_sessions.browser_request_rules` (jsonb, NULL when none), shown
  on reads, copied by forks and kept across resume. vmmd passes them to
  the guest as `GREGALE_BROWSER_REQUEST_RULES_B64`, so a page loaded
  before any action is already handled. The variable carries
  `{revision, rules}`, the stored revision with the list: the guest
  starts at that revision, so a live change older than the rules it
  booted with does not replace them. A fresh start, and a resume that
  had to cold boot, mark the stored revision applied; a resume from
  memory keeps the guest's rules and their applied revision. A fork or a
  session from a checkpoint restores another session's capture, whose
  browser holds the rules of the capture's time at whatever revision:
  as it becomes ready its applied revision is 0 and the store queues a
  `request_rules` resync action with the stored list, which `start`
  takes whatever revision it held; the stored revision is applied once
  that action ends cleanly.
- **Live:** `PUT /v1/sandboxes/{id}/browser/request-rules` replaces the
  whole list (`{request_rules, block_resource_types}`; an empty body
  clears it). apid stores it with a revision and queues a
  `request_rules` action carrying it in one transaction (a refused
  action leaves the stored list as it was), which hands it to `start`
  over the capture socket. `request_rules` actions count against the
  session's capture-read budget (`SandboxBrowserCaptureReadsMax`), not
  its action cap, so reading hits does not use up the page actions. The route answers 200 with the rules when the action
  ran within `SandboxBrowserRequestRulesWaitSec` (10 s), and 202
  `sandbox_browser_request_rules_pending` when it is still queued
  behind another action; it applies when its turn comes. A later PUT
  supersedes a queued one: the action carries a revision and `start`
  ignores an older one. `GET` on the same route returns the stored list
  and, on a `ready` session, each rule's hit count since the session
  started (from `start`, over the same action); a `frozen` session is
  not woken for a read and answers without hits. A session
  `gregale_browser` opened for an agent thread takes neither route (409
  `sandbox_agent_browser`), as for every other API action.
- Replacing rules affects requests that start after `start` has them. A
  request already paused under the old list finishes under it.
- The route changes a session whose browser is running (`ready`, or
  `frozen`, which an action wakes). Other states answer 409
  `sandbox_browser_request_rules_not_running`: a queued session hasn't
  read its rules yet, and a paused one resumes from memory with the
  rules its guest held, so changing the stored list then would make the
  two disagree. Create-time rules cover a session before it runs.

`start` keeps the list in its private state directory, so a Chromium
restart in place (a profile load) keeps it.

### 4. How the guest applies them

`start` already attaches to every page, iframe and worker
(ADR-20261206083500 §1). When the list is not empty, it turns on
`Fetch.enable` (request stage, all URLs) on each of them and answers each
`Fetch.requestPaused` with `failRequest`, `continueRequest` (with the
changes) or `fulfillRequest`; when the list is empty it turns `Fetch`
off, so a session without rules pays nothing. Matching runs in `start`
on the URL, resource type and method Chromium reports.

This covers every context, including contexts a CDP client created. A
client using `page.route` in the same session sees a request after
`start` let it go: a request `start` blocks or mocks never reaches the
client's route. A caller who wants only their own routes sets no rules.

A paused request `start` can't answer within 5 s (its connection
dropped, Chromium restarting) is let go untouched, so a rule never
hangs a page.

### 5. Reporting

- **Network capture:** a handled request's entry gets `rule` (the
  rule's `id`) and `handled` (`blocked`, `modified`, `mocked` or
  `mock_refused`). A mocked entry has the mock's status and headers and,
  with `capture_bodies`, its body. Headers are captured as the page sent
  them; a `modify` rule's header changes are not shown, so a placeholder
  is never logged next to the request it went on.
- **Hit counts:** `GET .../request-rules` (§3) and the `request_rules`
  action's result list each rule with `hits`.
- **Recording:** none. Rules change no pixels by themselves.

### 6. Surfaces

- API: `request_rules` and `block_resource_types` on create; the
  `GET`/`PUT /v1/sandboxes/{id}/browser/request-rules` route.
- CLI: `gregale sandbox session create --request-rules <file>` (JSON) and
  `--block <types>`; `gregale sandbox browser rule get|set|clear <id>`
  (`set --file` or `--block`).
- SDKs: agents-sandbox (TS) `requestRules` and `blockResourceTypes` on
  create, `browserRequestRules()` and `setBrowserRequestRules()`; the
  Python e2b shim `request_rules=` and `block_resource_types=`,
  `browser_request_rules()` and `set_browser_request_rules()`.
- `gregale_browser` agent tool: `request_rules` and
  `block_resource_types` on `open`. A live change from the agent tool
  (a `set_request_rules` operation) is left for later: the tool's
  actions run on the agent's own action path, and an agent that needs
  different rules opens a new session or uses the API.
- Hosted MCP: the create fields, and
  `gregale_sandbox_browser_request_rules` (get, or set when `rules` is
  given), as Playwright MCP's `browser_route` family.

### 7. Limits

In `pkg/api/limits.go`: `SandboxBrowserRequestRulesMax` (100 rules),
`SandboxBrowserRequestRuleGlobMaxChars` (2048),
`SandboxBrowserRequestRuleHeadersMax` (32 per rule),
`SandboxBrowserRequestRuleHeaderValueMaxChars` (4096),
`SandboxBrowserRequestRuleMockBodyMaxBytes` (16 KiB inline),
`SandboxBrowserRequestRuleMockFileMaxBytes` (5 MiB from `body_path`),
`SandboxBrowserRequestRulesMaxBytes` (64 KiB for the whole list as JSON,
which keeps it inside the start command's environment),
`SandboxBrowserRequestRulesWaitSec` (10) and
`SandboxBrowserRequestRuleResolveCacheSec` (30). Rules add no billing.

### 8. Storage and versions

`request_rules` is a new `sandbox_actions` kind (kind CHECK v15, after
v14 of ADR-20261211201414). The session column and the action kind ship
in one expand/contract migration pair. The feature is dark behind
`FAAS_SANDBOX_BROWSER_REQUEST_RULES=1` on apid: without it, create
refuses the fields and the route answers 503
`sandbox_browser_request_rules_unavailable`.

## Consequences

- Agents can make pages lighter and stub or decorate requests from every
  surface, with no CDP connection of their own.
- A mock costs one DNS lookup per name per 30 s.
- **Version skew:** units release independently.
  - An older guest ignores `GREGALE_BROWSER_REQUEST_RULES_B64` and
    refuses the `request_rules` action; the route answers 409
    `sandbox_browser_request_rules_unsupported` ("restart the session
    on a current image"), and create-time rules are not applied.
    Because the guest's capability is not known at create, apid turns
    the switch on only after the agent-base image with rules is the
    default.
  - An older vmmd, schedd or agentd drops the new proto fields: the
    session starts without rules and the action is refused, the same
    409.
  - An older apid never sends them.
- **Rollout:** migration → apid (switch off) → agentd/schedd/vmmd →
  agent-base image → CLI/SDKs → metal check → switch on.

## Rollout

1. Ship everything dark.
2. Metal check before the switch: a session created with
   `block_resource_types: [image]` loads a page whose image fails as
   blocked; a live `PUT` mocks a JSON API the page then shows; a
   `modify` rule's header reaches a local echo server; a mock for a host
   the session's domain policy refuses fails as `mock_refused`; a
   Chromium profile reload keeps the rules; leakcheck clean.
3. `FAAS_SANDBOX_BROWSER_REQUEST_RULES=1` on apid, with the owner's OK.

## Alternatives considered

- **Mocks bypass egress.** Nothing leaves the VM, so it would be safe on
  the wire, but a page could then load content for a host the account's
  policy refuses, and the domain log would not show it. Owner chose
  "egress still wins".
- **Apply rules in each action's process.** Rules would cover only
  requests made while an action runs; a page's background requests
  between actions would go untouched.
- **An HTTP proxy in the guest.** It would see HTTPS only by
  intercepting TLS inside the guest, and it duplicates what CDP's
  `Fetch` already does in Chromium.
- **Rules only at create.** Simpler, but an agent learns which requests
  to block or stub only after looking at a page. Owner chose live
  updates too.
- **Org-saved rule sets.** Left out for now; a caller keeps their own
  rule file and sends it.
