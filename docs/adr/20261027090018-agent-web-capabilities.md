# ADR-20261027090018 · Agent web capabilities: better fetch, bring-your-own web-data providers and egress, and web monitors

- **Status:** proposed (owner decision D19, 2026-10-19).
- **Date:** 2026-10-19
- **Amends (when accepted):** ADR-20261027090014 §4.
  - §4.2 gains richer fetch results and a per-account cache.
  - Its search note and open question 2 are answered: bring-your-own providers only.
  - §4.3 and §4.4 gain a contract-only bring-your-own egress proxy.
  - §4.7 gains limits.
- **Builds on:**
  - ADR-20261027090016 (capability gateway: web tools become MCP tools there);
  - ADR-249 and ADR-253 (platform-held and customer-sealed credentials);
  - ADR-372 (dedicated egress gateway);
  - ADR-488, ADR-574 and ADR-575 (automations), the cron limits, and ADR-489 (outbound workflow steps).
- **Decision:**
  1. **Better results.** `web.fetch` returns clean Markdown with provenance (final URL, fetch time, content hash) and converts PDF and Office documents. `web.screenshot` renders a page through the tier 2 browser.
  2. **A per-account fetch cache** respects `Cache-Control` within bounds. It is never shared across accounts.
  3. **Bring-your-own web-data providers.**
     - A seller can register search, scrape or crawl APIs as `web_provider` integrations.
     - `web.search` and `web.fetch` route through them by policy, for example as a fallback when a site blocks Gregale's egress.
     - Gregale itself offers no search API in this release.
  4. **A bring-your-own egress proxy, by contract only.** For sellers who need their own IP reputation or geolocation:
     - tier 2 browser traffic, and tier 1 direct fetches, may leave through the seller's proxy;
     - Gregale's destination rules still apply first.
  5. **Web monitors.** A template watches pages or searches on a schedule and delivers changes. It runs with no model at all when nothing changed.
- **Why:**
  - **Agents need the live web, and the hard part is access.** Rate limits, bot checks and blocks are what keep agents from the live web. Companies now sell exactly that access as an API.
  - **Gregale must not run that arms race.** ADR-20261027090014 rejected address rotation as evasion, and the AUP forbids CAPTCHA bypass. Unmanaged agent traffic from Gregale's own addresses is what led to the 2026-09-24 suspension.
  - **The answer:** let sellers plug in the access providers they choose, outside the VM and under Gregale's policy and budgets. Gregale makes its own direct fetch good and polite.
  - **Change monitoring is a common job.** "Tell me when this changes" (prices, docs, competitors, filings) is a frequent agent use. It is mostly fetch and diff, so it should not pay for a model call when nothing changed.
- **Consequences:**
  - outboundd gains converters, the cache, provider routing and normalization.
  - The egress gateway gains a seller-proxy chain mode.
  - The automation catalog gains the monitor template.
- **Rejected alternatives:**
  - **A Gregale-run proxy network, CAPTCHA solving, or address rotation:** evasion, legal exposure, and egress reputation risk (ADR-20261027090014 §4.4, §4.5).
  - **Gregale reselling a search or scraping API:** that is not compute (the pricing principle), and it carries third-party terms that sellers can hold directly.
  - **Rendering JavaScript pages outside the VM in a Gregale browser pool, in this release:** it duplicates the tier 2 browser, and every render would leave from shared Gregale addresses. Reconsider after measuring.

## Decision

### 1. `web.fetch` results

The result is `{url, final_url, status, fetched_at, content_type, content_hash, title, markdown | text, links?, truncated}`.

- **HTML:** readability extraction to Markdown, keeping headings, lists, tables and links. Scripts and styles are dropped.
- **PDF, DOCX, XLSX and PPTX:** text extraction with page or sheet markers. It runs in outboundd's converter sandbox: a separate process with no network, CPU, memory and time limits, and a seccomp profile.
- **Provenance:** every result carries `final_url`, `fetched_at` and `content_hash`, so agents can cite and sellers can verify.
- **Unchanged from ADR-20261027090014 §4.2:** GET only, no credentials, robots.txt, per-domain politeness, the identifying user agent, message signatures and logging.

`web.screenshot {url, viewport}` is a tier 2 tool. It runs the run's own browser preset, so it is available only where `AgentBrowserAllowed` is on.

### 2. The per-account cache

- **Key:** URL, plus `Accept` and `Accept-Language`. The cache belongs to one account and is never shared.
- **TTL:** follows `Cache-Control` and `Expires`, clamped to `AgentWebCacheTTLSec` (minimum 60 s, maximum 24 h). `no-store` is honored.
- **Storage:** object storage, counted against the plan's included storage (ADR-1350). A result reports `cache: hit | miss`.
- **Cost:** a cache hit costs no fetch from the site and counts once against `AgentWebFetchesPerDay`.

### 3. Bring-your-own web-data providers

- **Integration kind.** `web_provider` is an outbound integration with a fixed origin and a customer-sealed key (ADR-253). It comes with presets for common search, scrape and crawl APIs, and a generic adapter.
- **Routing policy,** per agent version (ADR-20261027090016 §3):

| `web.search` | `web.fetch` |
|---|---|
| `provider:<integration>` (required: Gregale has no search of its own) | `direct` (the default: Gregale's polite fetch), `provider:<integration>`, or `direct_then_provider`, which uses the provider after a 403, 429 or block page |

- **Normalization.** Provider results map to the `web.fetch` and `web.search` result shapes, with `source: provider:<name>`, so harnesses see one schema.
- **Crawl.** `web.crawl {url, limits}` exists only through a provider. Gregale's direct path has no bulk crawler (ADR-20261027090014 §4.5).
- **Budgets and audit.** Provider calls count against ADR-20261027090016 budgets and appear in the audit. The provider bills the seller directly.
- **Compliance.** The seller is responsible for the provider's terms and for their own use of what it returns. Gregale's AUP still applies to the agent's behavior.

### 4. Bring-your-own egress proxy (contract only)

- **Who.** Sellers on a contract, with an AUP addendum.
- **Proxy.** They register an HTTP(S) proxy as a customer-sealed credential (`egress_proxy`).
- **Path.** For their tier 2 browser runs, and tier 1 direct fetches when chosen:
  1. the agent egress gateway (ADR-20261027090014 §4.4) first applies the ADR-361 deny ranges, the mail-port block and the complaint blocklist;
  2. it then chains the connection to the seller's proxy, rather than leaving from Gregale's address pool.
- **What stays:** logging (run, tenant, destination, bytes) and the politeness caps.
- **What it is not:** Gregale does not choose, rotate or operate the proxy's addresses. The traffic is the seller's, under their own provider's terms.
- **Failure.** If the proxy fails, the connection fails closed. It never falls back to Gregale's addresses.

### 5. Web monitors

- **Template.** `gregale agent create --template web-monitor` creates an automation (ADR-488) with:
  - a cron trigger, within the per-plan cron limits;
  - targets: URLs, searches or provider queries;
  - a change rule: content hash, CSS-selected region, or numeric field;
  - a delivery: webhook, Slack, email or PR comment.
- **No model when nothing changed.**
  1. The first step is an ADR-489 outbound workflow step. It fetches through `web.fetch` or the provider and compares the result with the last state, kept in object storage.
  2. Only when something changed does an agent step run (optional), to summarize or judge the change.
  3. The delivery then fires.
- **Quiet runs.** Unchanged checks cost one fetch and no VM.
- **Limits.** Monitors count against cron limits and `AgentWebFetchesPerDay`.

### 6. Security

- **The converter sandbox** parses hostile documents with no network and tight resource limits, and outside vmmd, the only root daemon.
- **Taint.** Every web result, direct or provider, is untrusted for taint (ADR-20261027090016 §4).
- **Cache isolation.** Cache entries never cross accounts, so the cache cannot be used as an oracle across tenants.
- **Seller proxies** cannot bypass Gregale's deny ranges, mail block or blocklist, because those are applied before the chain.

## Limits (`pkg/api/limits.go`, proposed; Free is 0)

| Name | Hobby / Pro / Scale |
|---|---|
| `AgentWebCacheTTLSec` | 60–86,400 (clamp) |
| `AgentWebFetchMaxBytes` | 5 MB / 20 MB / 50 MB |
| `AgentWebConvertTimeoutMs` | 10,000 |
| `AgentWebProvidersPerAccount` | 2 / 10 / 25 |
| `AgentWebMonitorsPerAccount` | 10 / 100 / 1,000 |
| `AgentEgressProxyAllowed` | no / no / by contract |

The ADR-20261027090014 §4.7 limits are unchanged.

## Metrics (§12 additions)

- `agent_web_fetch_total{source,cache,outcome}`
- `agent_web_convert_seconds{kind}`
- `agent_web_provider_calls_total{provider,outcome}`
- `agent_web_monitor_checks_total{changed}`
- `agent_egress_proxy_conns_total{outcome}`

## Rollout

All steps stay on local branches, behind the internal `agents` capability. Web access for customers still waits for ADR-20261027090014's egress gateway, AUP and an owner test on production.

1. This ADR, after ADR-20261027090016.
2. Fetch results with HTML-to-Markdown and provenance, then the converter sandbox for PDF and Office documents.
3. The per-account cache.
4. `web_provider` integrations, routing, normalization, and the first presets.
5. The web-monitor template and the no-model check step.
6. `web.screenshot` with the tier 2 browser.
7. The seller egress-proxy chain, for contract accounts only.

## Open questions

1. Which search, scrape and crawl providers get first-class presets.
2. A Gregale-run render pool for JavaScript pages, decided after measuring tier 2 cost.
3. Whether monitors may run more often than the cron minimum on Scale.

## Amendment · Opt-in web search for agent runs (2026-12-17)

**Status** — dark implementation of the search portion of §3. The remaining
proposal is unchanged. No deployment configuration turns this on.

The capability gateway exposes `web_search` to VM agent runs over their
existing relay. Presets discover it through the same MCP server as
`web_fetch`. Stateless RAP tools and the management MCP server are separate.
Search has no dependency on direct fetching. It does not open the returned URLs.

### Gates and rollback

- The existing internal agents entitlement and agent-run relay are prerequisites.
- `FAAS_AGENT_WEB_SEARCH=1` on apid admits a new agent or version with
  `web.search`. Other values leave the previous validation and discovery in place.
- The same switch on outboundd enables the tool and its metrics. An agent
  also needs a live lease, a usable integration and an explicit grant on its
  immutable version. Only `allow` and `approve` expose a tool.
- The CLI switch `GREGALE_EXPERIMENTAL_WEB_SEARCH=1` adds the setup command
  to CLI dispatch and discovery. It uses the existing outbound integration
  endpoints. The CLI switch alone can provision a generic integration,
  but cannot grant an agent access. Upgrade all apid instances before
  enabling the experimental CLI. The new CLI relies on the server honoring
  `If-None-Match: *` for initial credential installation.
- For an isolated test cell, restart outboundd with the switch first, then
  apid. To stop new provider requests, unset it on all outboundd instances
  and restart them, then disable admission on apid. In-flight calls may
  finish. Stored policies remain readable. The gateway keeps the disabled
  name internally to record a `disabled` decision for a saved grant without
  listing the tool or opening a key. Remove the CLI opt-in to hide
  setup. No production secrets, unit changes or migrations are required.

### Configure an integration

These examples are for an isolated test account with outbound integration
access and credential sealing enabled. Each invocation prints the policy
fragment to use in a new agent version. Pass `--json` for just that object.

```sh
export GREGALE_EXPERIMENTAL_WEB_SEARCH=1
gregale add search --provider brave --key-env BRAVE_API_KEY --daily-limit 500 --json
gregale add search --provider tavily --key-stdin
gregale add search --provider exa --key-file "$KEY_FILE"
gregale add search --provider searxng --endpoint https://search.example.org
gregale add search --provider custom --endpoint https://research.example.org --key-env RESEARCH_KEY
```

The hosted defaults read `BRAVE_API_KEY`, `TAVILY_API_KEY` or `EXA_API_KEY`.
Self-hosted adapters accept public HTTPS origins on the default port. Gregale
validates the destination on creation and on new connections. The service must
support POST to `/search`. SearXNG needs JSON enabled, accepts form data and
can run without a key. The custom adapter uses a bearer token, accepts JSON
`{"query":"example","limit":5}` and returns
`{"results":[{"title":"Example","url":"https://example.org/","snippet":"Example text"}]}`.

The search binding uses a dedicated customer integration named
`search-<provider>` or `search-<provider>-<suffix>` with `--name <suffix>`.
Its only route is POST to the adapter's path. Brave uses
`/res/v1/web/search`. Other providers use `/search`. The account owns the
key and pays the provider. No app binding or agent environment secret is
created. Rerun setup with a valid key after a failed upload to finish it.
Before creating an integration the CLI checks both the complete authorization
value and the 10 KiB limit on the encoded credential request. For an existing
integration with a stored key, omit the key flags to print the policy without
a local key. The CLI skips ambient keys in that case, including malformed
ones. This also retains authenticated SearXNG. An explicit key flag rotates
an existing key. Initial uploads are conditional. If another setup installs
a key first, apid returns HTTP 412 and keeps that key. Rerun without key
flags to reuse it. Use a different name for another origin or daily budget.

### Agent policy

Example value of `capability_policy` in a new agent version, replacing both
example IDs with the account's integration IDs. To keep queries with one
provider, omit `fallback`.

```json
{
  "tools": [{"name": "web_search", "mode": "approve"}],
  "budgets": {"tool_calls": 20},
  "web": {
    "search": {
      "provider": "brave",
      "integration_id": "11111111-1111-1111-1111-111111111111",
      "max_results": 5,
      "allow_domains": ["example.org"],
      "deny_domains": ["archive.example.org"],
      "fallback": {
        "provider": "searxng",
        "integration_id": "22222222-2222-2222-2222-222222222222",
        "anonymous": true
      }
    }
  }
}
```

- At version creation apid checks both account-owned integrations, fixed
  paths, origins, daily limits and key presence inside the version transaction.
  Discovery and pre-approval metadata checks have a two-second deadline.
  They check current key presence without opening a credential. A missing
  key or unavailable store hides the tool without recording a policy denial.
  Calls to other tools skip search lookups. Search validates input before
  approval. The approval transaction checks the run's remaining tool budget
  before creating a request or webhook, without charging the call.
  After approval outboundd checks
  the live run, resolves the integration and prepares the authenticated request
  before charging either budget. The atomic reservation uses the plan read
  after approval. After admission the gateway rechecks the integration and
  credential revisions, live lease and grant before each provider request.
  A changed binding or cancelled run stops dispatch, records the outcome
  and releases the admission lease.
  The run call and the admitted attempt still count toward their limits.
  Anonymous SearXNG requires no stored key.
- One logical call uses the existing atomic per-run tool budget. Admission
  rechecks the positive daily limit under the integration row lock. Each
  admitted attempt also consumes its integration's UTC-day quota, shared
  across all users of that integration. Use separate integrations for
  independent agent quotas. Default CLI limit is 500 per day, subject to
  plan ceilings. Ordinary rate, concurrency, circuit and cooldown gates apply.
  Search counts live leases and computes retry times using the database
  clock after acquiring the admission lock. The new lease starts after lock waits. Its remaining lifetime bounds
  dispatch and reading the response. An expired grant cannot start a request.
  A cooldown reset or write must match the currently stored policy revision.
  Concurrent policy changes can commit in a different order from when they began.
  For HTTP 429 and 503 the gateway honors a valid `Retry-After` in seconds
  or HTTP-date form, up to the shared one-hour cooldown ceiling. The tool
  returns a JSON error for rate limits, daily quota, concurrency, cooldown,
  open circuits and transient provider responses. It includes a bounded
  reason and, when known, a positive delay rounded up to seconds, for example
  `{"error":"web_search","reason":"provider_cooldown","retry_after_seconds":60}`.
  Calls refused by cooldown or an open circuit after admission still count
  against quota. They neither extend the cooldown nor trigger fallback.
- Only an explicit HTTP 429 or 5xx response can send the query to the one
  configured fallback. The gateway checks the lease again. Local limits,
  revocation, redirects, invalid bodies and transport errors do not trigger it.
  If both providers fail, retry guidance describes the primary because
  each call starts there. The delay reflects the time left after cleanup and
  fallback. An elapsed delay is omitted. An optional `fallback_reason` records the second
  failure. Authorization and audit failures take precedence.
  No automatic retries, result cache or model-provider fallback.
- The model supplies only `query` (1–512 Unicode code points, nonblank with
  no control characters) and optional `limit` (1–10, default 5). The gateway
  applies a conservative 400-character limit for Tavily and a 75-word limit
  for Brave. The query must satisfy the limits of both the primary and any
  fallback provider. The version may lower the result cap.
- Each attempt has a 10-second deadline including up to 500 ms for cleanup.
  A malformed or oversized response (over 1 MiB) counts as a circuit failure.
  A null item or a missing, relative or malformed URL invalidates the
  response, including entries beyond the result cap. Validation covers
  empty DNS labels and out-of-range ports. An empty list or a
  list entirely removed by domain filters is valid.
  Titles, URLs and snippets are bounded at 256, 2048 and 768 bytes
  respectively. Up to 32 combined domain rules filter
  returned citations including subdomains. Deny takes precedence. These rules
  neither limit the provider's underlying crawl nor authorize subsequent fetches.
- The MCP text result contains JSON with a `provider:<adapter>` source, the
  provider, result_count, untrusted, optional truncated and ranked results.
  If SearXNG reports unresponsive engines, even an empty result carries
  `"partial":true`. The gateway records a `partial` outcome, omits engine
  diagnostics and treats the result as neutral for circuit health.
  Treat all titles, links and snippets as untrusted. Send only public queries.
  The selected services receive the query, and approval mode retains the
  existing argument digest and bounded
  summary for operator review. Search latency metrics record adapter and outcome only.
  Use `outbound_agent_web_search_seconds_count` and the histogram buckets to
  track volume, rejection and latency. Integration usage reports admissions.
  Circuit, cooldown, lease release and audit writes have separate deadlines
  within the cleanup window. `outbound_agent_web_search_cleanup_errors_total`
  counts failed writes by provider and operation.
- Each primary or fallback admission attempt writes an `agent.web_search.attempt`
  event to the account's audit log with run ID, integration ID, provider,
  fallback status, duration in milliseconds, outcome and returned result count.
  The event excludes queries, credentials, lease tokens, URLs and response text.
  A failed write produces the `audit_error` metric outcome and stops fallback.
  A provider may already have received the query when this happens.

For dark verification use the adapter fixtures, mock HTTP transport, MCP
gateway tests and isolated Postgres grant tests. Confirm that an unflagged
CLI rejects setup, unflagged apid rejects policy writes, and an unflagged
gateway cannot list or invoke search even with a saved grant.
