# ADR-831: Edge WAF signatures, bot challenge, and client certificates

- **Status:** accepted (2026-10-22, amendment 9). `kind=waf` `observe`,
  `warn` and `block` at paranoia level 1 and `kind=challenge` are generally
  available (2026-10-23, amendment 11); paranoia level 2 stays in preview,
  in `observe` only.
- **Date:** 2026-10-09
- **Related:** ADR-091 (edge rules), ADR-104 (throttle keying), ADR-520
  (self-hosted custom-domain TLS), ADR-829 (pre-auth observe default),
  `docs/api-hosting-roadmap.md` ("What not to do next" §1)
- **Decided:** product owner, 2026-10-22 (amendment 9). Until then this
  ADR was a proposal, and steps were built as previews at the product
  owner's request.

## Context

The edge now covers authentication (`jwt`, consumer keys), source control
(`ip`, `geo`, ingress allowlist, `internal_only`), abuse limits (`throttle`
with per-IP keys, the pre-auth source limit), request shape (`validate` for
body, path, query, and headers; `limit`), and observability (per-app
rejection counters, the edge-protection summary, and three security alert
presets). Every one of those gates runs before a VM wakes.

Three protections are still missing:

1. **Attack-signature detection.** Nothing recognises SQL injection, XSS,
   path traversal, or protocol-abuse payloads. `validate` only checks a
   declared contract, and most apps declare none for most routes.
2. **Bot mitigation for browser routes.** Credential stuffing and scraping
   can only be slowed by rate limits; there is no way to make a client prove
   it is a browser.
3. **Client-certificate authentication (mTLS).** B2B, fintech, and
   regulated APIs often require it.

Two facts shape every option:

- **Not all traffic passes through a CDN.** `*.gregale.dev` app hosts are
  proxied by Cloudflare, but customer custom domains reach the platform's
  own Caddy edge directly (ADR-520). A Cloudflare-provided WAF or bot
  product would leave every custom domain uncovered, and the platform must
  not depend on Cloudflare for customer domains (ADR-520).
- **TLS terminates before Gregale code.** `gatewayd-public` serves plain
  HTTP behind Caddy and Cloudflare (ADR-070), so a client certificate is
  only visible to whichever layer terminates TLS.

The roadmap also says not to add more isolated edge-rule kinds before the
core API journeys are coherent. This ADR therefore proposes a sequence and
explicit gates rather than shipping all three.

## Proposal

### 1. `kind=waf`: OWASP Core Rule Set at the edge (first)

- **Engine:** [Coraza](https://coraza.io) (OWASP project, Go, Apache-2.0)
  embedded in `gatewayd-internal`, with the OWASP Core Rule Set v4 vendored
  at a pinned version and checksum. No runtime downloads.
- **Rule shape:** per-route like every edge rule. Action fields: paranoia
  level (1 or 2), inbound anomaly threshold (default 5), rule-ID exclusions
  for false positives, and an inspected-body cap (default 64 KiB; larger and
  streaming bodies are inspected up to the cap only). Modes reuse
  `validate_mode`: `observe` (default), `warn`, `block`.
- **Placement:** after `throttle` and the body limits, before `validate`. A
  flood is rate-limited before it costs signature-matching CPU, and a
  request rejected as an attack never wakes the app.
- **Cost controls:** one compiled ruleset per paranoia level shared by all
  apps; per-rule state is only the exclusion list. A latency budget is a
  gate for leaving preview: p95 added latency at PL1 ≤ 2 ms for an 8 KiB
  request on the reference node, measured before launch.
- **Signals:** `gateway_edge_rejections_total{kind="waf"}` for blocks,
  observe-mode matches in a per-app counter with a bounded rule-ID label,
  and the edge-protection summary and `edge_rejection_pressure` preset pick
  them up. Matched payload text is never logged or audited.
- **Plan gating (to decide):** Pro and above, because the CPU cost scales
  with traffic.

### 2. `kind=challenge`: proof-of-work interstitial (second, browser routes)

- **Mechanism:** for a matched route without a valid challenge cookie, the
  gateway serves a small HTML page that computes a proof of work in the
  browser and then sets a signed, short-lived cookie bound to the client
  address. No third-party script, so it works on custom domains and has no
  privacy or availability dependency.
- **Scope:** browser navigation routes only. Requests carrying a consumer
  key or a verified JWT, and non-HTML `Accept` headers, bypass it, so API
  clients are never challenged.
- **Rejected for now:** Cloudflare Turnstile. It needs a third-party script
  and site keys, and on custom domains it would make Gregale depend on
  Cloudflare after all.
- **Plan gating (to decide):** Hobby and above.

### 3. Client certificates: custom domains only, on demand (third)

- **Feasibility:** Gregale code never sees TLS, so client certificates can
  only be checked by the layer that terminates it. For custom domains that
  is Gregale's own Caddy (ADR-520), which can request and verify client
  certificates against a per-domain CA pool and forward the verified
  subject and fingerprint in a header that `gatewayd-public` strips from
  inbound requests and trusts only from Caddy. For `*.gregale.dev` hosts
  Cloudflare terminates TLS; client-certificate checks there would require a
  Cloudflare product and are out of scope.
- **Shape:** a per-domain trusted-CA upload plus a `kind=mtls` rule that
  requires a verified certificate (optionally matching a subject pattern)
  on matched routes.
- **Prerequisite:** ADR-520 must be accepted and running in production.
- **Recommendation:** do not build until a customer needs it; this section
  records the constraints so the design is not rediscovered.

## Sequencing and gates

1. `kind=waf` as a preview in `observe`-only mode, with the latency budget
   measured on the reference node and a false-positive review on real
   traffic before `block` is offered.
2. `kind=challenge` after `waf` reaches beta.
3. `kind=mtls` only on customer demand and after ADR-520.

Each step needs its own implementation ADR amendment with the measured
numbers, as required for leaving `preview`.

## Risks

- **False positives** block legitimate traffic: default `observe`, rule-ID
  exclusions, and a review gate before `block`.
- **CPU exhaustion through expensive payloads:** throttle and body limits
  run first, and the inspected-body cap bounds work per request.
- **Rule-set supply chain:** vendored, pinned, checksummed CRS; upgrades are
  reviewed changes, not runtime fetches.
- **Scope creep against the roadmap:** the sequence above adds one kind at a
  time behind measured gates instead of three at once.

## Rejected alternatives

- **Rely on Cloudflare WAF and Bot Management.** Leaves custom domains
  unprotected and contradicts ADR-520's independence from Cloudflare for
  customer domains.
- **A hand-written signature list.** Re-implements the maintained OWASP rule
  set with less coverage and no community review.
- **Ship all three at once.** Too much new surface before the first one has
  production evidence.

## Amendment 1: step 1 as built on `feat/edge-waf-observe` (2026-10-09)

Step 1 was implemented ahead of acceptance, as an observe-only preview for
review. This ADR is still `proposed`: the branch must not merge until the
product owner accepts it, including the plan gating below. Where the build
differs from the proposal:

- **Inspection is off the request path.** The gateway records the body
  prefix while the proxy streams it upstream, and hands headers and prefix to
  a node-wide pool of `EdgeWAFWorkers` (2) after the request finishes. Observe
  mode therefore adds no request latency; the cost to gate on is worker CPU
  and queue pressure (`gateway_waf_inspection_seconds`, the `dropped` and
  `sampled_out` outcomes). The p95 ≤ 2 ms latency gate still applies, to the
  in-path evaluation that `block` and `warn` will need; that needs its own
  amendment and measurement on the reference node.
- **Body cap: default 8 KiB, maximum 64 KiB** (`inspect_body_bytes`), not a
  64 KiB default, because body inspection dominates the cost (measured in
  amendment 2; an earlier estimate of ~3 µs per byte was wrong by 10-30x).
  Each app's inspections are budgeted in worker milliseconds (amendment 2,
  item 3), so a larger cap buys fewer inspections, not more CPU.
- **Signals.** `gateway_waf_inspections_total{app,outcome}`,
  `gateway_waf_detections_total{app,category}` and
  `gateway_waf_rule_matches_total{app,rule_id}`. `rule_id` is limited to CRS
  detection rules (911000–948999); the vendored CRS has 391, pinned by a
  test. The edge-protection summary gains a `waf` section (inspected,
  detected, not inspected, categories, top 10 rule IDs).
- **Alerting is a separate preset.** Observe-only detections are not
  rejections, so they are not added to `edge_rejection_pressure`. A new
  opt-in, webhook-only `edge_waf_detections` preset (more than 25 in 15
  minutes, Pro and above) covers them. Once `block` ships, its rejections go
  to `gateway_edge_rejections_total{kind="waf"}` and the existing preset
  counts them without changes.
- **Plan gating (still to decide):** built as Pro 5 rules per app, Scale 20,
  Free and Hobby 0, in `pkg/api/limits.go`.

## Amendment 2: measured inspection cost (2026-10-10)

Measured with `pkg/edgewaf` benchmarks (`BenchmarkEvaluate`,
`BenchmarkEvaluateBodyShape`, `TestInspectorLoad`) on
`gregale-internal-test-1`: one Intel Xeon 2.8 GHz vCPU per worker, CRS
v4.25 through Coraza, Go 1.26.9. That node is shared and not the reference
node; user CPU was 96% of wall time, and repeat runs varied by up to 1.6x.

| Request | PL1 | PL2 |
|---|---|---|
| headers only, no body | 2.1 ms | 4.0 ms |
| 1 KiB JSON body | 29 ms | 54 ms |
| 8 KiB body, one long string or text/plain | 52-58 ms | — |
| 8 KiB JSON, ~100 objects × 5 fields | 140-230 ms | 440-460 ms |
| 32-64 KiB JSON | ~0.57-0.59 s | 0.66-1.05 s |

Cost stops growing above ~32 KiB of many-field JSON, consistent with
Coraza's argument limit. Go's `regexp` engine is most of the CPU profile.

Pool behaviour with the shipped settings (2 workers, 20 inspections per
second per app, burst 40, queue 256), 20 apps each sending 50 matched
requests per second for 15 s:

- headers only: 452 inspections/s, 54.8% sampled out by the per-app
  budget, 0.03% dropped. The budget, not CPU, is the limit.
- 8 KiB JSON bodies: 16 inspections/s for the whole node (1.8% of matched
  requests), 75.5% sampled out, 22.2% dropped on a full queue.

Consequences:

1. **The in-path latency gate cannot be met as built.** A headers-only
   inspection at PL1 already takes ~2.1 ms of CPU against the ADR's
   p95 ≤ 2 ms budget, before any body. `warn` and `block` need a cheaper
   engine configuration (fewer rules, a faster regex backend, or
   headers/URI-only blocking) and a new measurement before they are offered.
2. **Observe mode on bodies is sampling, not coverage.** At 8 KiB a node
   inspects on the order of 10-20 body-carrying requests per second in
   total, so detection counts are a sample. The summary and docs already
   report `not_inspected`; the docs must say plainly that it is a sample.
3. **Budget pricing undercharged bodies.** An 8 KiB body costs 25-100x a
   headers-only inspection but was charged 2 tokens. Done (2026-10-10): the
   per-app budget is now worker time, 400 ms per second (20% of the
   2-worker pool) with a 2000 ms burst. A sample is admitted while the
   app's balance is positive, charged an estimate from the table above
   (2 ms plus 25 µs per body byte, doubled at PL2), and trued up to its
   measured time after inspection. Overruns become debt of up to one burst;
   dropped samples are refunded. Headers-only traffic gets ~200
   inspections/s per app and 8 KiB JSON ~2/s, instead of 20/s for both.

Items 1 and 2 are open decisions for the product owner before step 1
leaves preview.

## Amendment 3: cheaper engine configurations (spike, 2026-10-10)

Four configurations at PL1 on `gregale-internal-test-1` while it was idle
(load 0.0, one 2.8 GHz Xeon core, CRS v4.25, Coraza v3.8.1). Every
configuration detected all five probe attacks (SQLi in the query, XSS and
RCE in a JSON body, LFI in the query, SQLi inside 8 KiB of JSON) and none
flagged a benign 8 KiB JSON body. "RE2" registers the
`coraza-wasilibs` v0.2.0 operators (RE2, Aho-Corasick and libinjection
compiled to WebAssembly, run by wazero; pure Go, no cgo). "Trimmed" loads
only REQUEST-901 initialization and the LFI, RFI, RCE, XSS and SQLi files
(930, 931, 932, 941, 942).

| Configuration | headers+URI p50 / p95 / p99 | 8 KiB JSON | 8 KiB text | 64 KiB JSON |
|---|---|---|---|---|
| shipped (full CRS) | 1.27 / 1.46 / 3.30 ms | 134 ms | 59 ms | 326 ms |
| RE2 | 1.45 / 1.68 / 2.72 ms | 120 ms | 8.4 ms | 296 ms |
| trimmed | 0.76 / 0.89 / 1.78 ms | 97 ms | 38 ms | 243 ms |
| RE2 + trimmed | 0.86 / 1.08 / 1.69 ms | 91 ms | 5.3 ms | 233 ms |

Headers+URI latency is over 3000 requests across five realistic paths; body
columns are means. The 2.1 ms headers-only figure in amendment 2 was a mean
taken while the node was busy.

Findings:

- **In-path blocking on headers and URI meets the 2 ms p95 gate.** Even
  the full rule set has a 1.46 ms p95 on an idle core; the trimmed set has
  0.89 ms, leaving headroom for a loaded node. p99 is 1.7-3.3 ms.
- **Bodies cannot be blocked in-path with any of these.** Many-field JSON
  stays at 90-134 ms per 8 KiB. Its profile is 55% Go `regexp` calls on
  hundreds of short values and 30% hashing in Coraza's transformation
  cache: per-argument overhead, which RE2-in-WebAssembly does not reduce.
- **RE2 is a large win only for long text fields** (7x on 8 KiB of text)
  and costs ~0.2 ms on headers-only. Operator registration is process-wide,
  so a gateway cannot use RE2 for bodies and the Go engine for headers.
- **Trimming trades coverage for speed.** It drops scanner detection (913),
  protocol enforcement and attack (920, 921), multipart (922), PHP (933),
  generic (934), session fixation (943) and Java (944).

Proposed shape for the next step, for the product owner to decide:

1. `warn` and `block` evaluate headers and URI only, in-path, with the
   trimmed rule set plus 913 and 921 (see the addendum) at PL1, behind its own latency measurement on the
   reference node.
2. Bodies stay observe-only and sampled off-path, budgeted in worker time
   (amendment 2), with the full rule set.
3. Adopt RE2 only if body samples turn out to be mostly long text fields;
   for JSON APIs it adds a dependency without a gain.

### Amendment 3 addendum: which rule files a headers/URI blocker needs

The trimmed set drops the families that matter most for headers-and-URI
blocking, so each was added back and measured (same idle node, PL1, 3000
requests). Probes: sqlmap and Nikto user agents, CRLF injection in the
query, HTTP response splitting in the query, Transfer-Encoding plus
Content-Length, encoded path traversal, and two benign requests.

| Rule files | Scanners | CRLF / splitting | Traversal | TE+CL | p95 / p99 |
|---|---|---|---|---|---|
| full CRS | yes | yes | yes | 3 pts (below 5) | 1.63 / 3.52 ms |
| trimmed | no | no | yes | — | 0.99 / 1.94 ms |
| trimmed + 913 | yes | no | yes | — | 1.01 / 2.03 ms |
| trimmed + 913 + 921 | yes | yes | yes | — | 1.07 / 2.06 ms |
| trimmed + 913 + 920 + 921 | yes | yes | yes | 3 pts (below 5) | 1.19 / 2.59 ms |

No configuration flagged the benign requests, and the body probes from the
table above still detected in every configuration. Run-to-run variation
on this node is about 0.15 ms at p95 (the full set measured 1.46 ms
earlier).

Trimmed plus 913 and 921 catches every header and URI probe the full rule
set catches, at 1.07 ms p95 against 1.63 ms. 920 adds 0.12 ms p95 for one
protocol warning that scores below the threshold on its own, so it is
left out. The proposed in-path set is therefore: 901, 913, 921, 930, 931,
932, 941 and 942 at PL1.

## Amendment 4: warn and block on headers and URI (2026-10-10)

Built on `feat/edge-waf-observe`, still ahead of acceptance; the branch must
not merge until this ADR is accepted, including this amendment.

- **Modes.** `mode` is `observe` (default), `warn` or `block`. Every mode
  keeps the off-path sampling of amendment 2 (headers and body, full rule
  set, rule's paranoia level). `warn` and `block` add an in-path check of
  headers and URI with the amendment 3 rule set (901, 913, 921, 930, 931,
  932, 941, 942) at paranoia level 1, with request body access off so the
  body keeps streaming to the proxy. `warn` and `block` therefore require
  `paranoia_level` 1.
- **Verdicts.** `block` answers a detection with 403 (`forbidden` problem
  naming the edge rule, not the CRS rule, so a caller does not learn which
  signature fired), counted in `gateway_edge_rejections_total{kind="waf"}`;
  the app never wakes. `warn` sets `X-WAF-Warning: <edge rule id>` on the
  response and passes the request. A request detected in-path is not also
  sampled, so it is not counted twice. Bodies are never blocked.
- **Fail open.** In-path checks run on the request goroutine, at most
  `EdgeWAFInlineConcurrency` (2) per node at once, within a per-app budget
  of 500 worker-ms per second (burst 1000; a check is ~1 ms). A check with
  no free slot or budget is skipped and the request passes, counted as
  `outcome="skipped"`. An attacker can therefore exceed roughly 500 checked
  requests per second per app to push traffic through unchecked; throttle
  rules and the pre-auth limit are the defence against floods, not the WAF.
  `FAAS_EDGE_WAF_INLINE_DISABLED=1` on gatewayd-internal turns in-path
  checks off; warn and block rules then only observe.
- **Signals.** `gateway_waf_inline_checks_total{app,outcome}` (clean,
  warned, blocked, skipped, error) and `gateway_waf_inline_seconds`. The
  edge-protection summary reports `warned`, `blocked` and `inline_skipped`;
  `edge_waf_detections` counts sampled detections plus warned and blocked.
- **Before leaving preview:** measure `gateway_waf_inline_seconds` p95 on
  the reference node under production-like load against the 2 ms gate,
  and review false positives in `observe` on real traffic before
  recommending `block`.

## Amendment 5: detections as security events (2026-10-13)

Customers could only see WAF detections as aggregate metrics, which made
false-positive review (the gate before recommending `block`) impractical.
Detections are now ADR-964 security events:

- New event outcomes: `detected` (a detection in an off-path sample, any
  mode), `warned` and `blocked` (in-path verdicts of warn and block rules).
- A detection event carries the CRS rule IDs that scored (at most 32), their
  attack categories (at most 16) and the anomaly score, plus the usual
  request ID, method, host, path without query, client IP, country and user
  agent. Never the matched payload.
- Detections have their own sampling budget, 10 per rule per minute per
  gateway, separate from match sampling. A WAF rule's plain matches are
  still counted (ADR-960) but no longer sampled as events: every inspected
  request matches, and those events would bury the detections.
- Off-path detections resolve the client's country only when a detection is
  recorded, through the request's match context, so matched requests pay no
  extra GeoIP lookup.
- Retention and plan windows are ADR-964's (7 days; read window by plan).

## Amendment 6: preview gate evidence (2026-10-14)

Amendment 4 set two conditions for leaving preview: a false-positive review
and the in-path p95 under production-like load. Production traffic is too
thin for the review, so this amendment replays the CRS regression corpus
and a corpus of legitimate requests, and measures in-path latency on
`gregale-internal-test-1`. The detection events of amendment 5 make the
review possible once real traffic arrives.

### Detection: the CRS regression corpus

`TestCRSRegressionCorpus` (opt-in, `FAAS_WAF_FTW_DIR`) replays the go-ftw
corpus of CRS v4.25.0 (318 rule files). 4,621 single-stage tests replay;
53 are skipped (multi-stage, or raw and encoded requests the gateway's
HTTP server would reject first). Each test is checked two ways: did its
own rule fire (go-ftw's pass criterion), and did the request reach the
anomaly threshold of 5.

| Configuration | Attack tests | Own rule fired | Detected at 5 | Near-miss tests where the rule fired |
|---|---|---|---|---|
| sampled, PL1 | 2,056 | 99.4% | 97.9% | 2 of 539 |
| sampled, PL2 | 3,103 | 99.6% | 98.2% | 2 of 781 |
| in-path, PL1 (URI and header tests of its rule files) | 529 | 100% | 100% | 1 of 129 |

- At PL1 every attack family (913, 921, 922, 930-934, 941-944) is detected
  at 100%. Only protocol enforcement (920) is lower, 75 of 119: most 920
  rules score 2 or 3 points and need a second rule to reach the threshold.
- The 12 tests whose own rule did not fire cover CRS settings that are off
  by default (UTF-8 validation 920250, argument count and length limits
  920360-920410), a request without a Host header (920280), and an HTTP/0.9
  request line (920430). The gateway never forwards the last two.
- The near-miss failures (920181-1, 921140-1) expect Apache to rewrite or
  reject the request before CRS sees it, which the harness does not do.

### False positives: legitimate traffic

`TestBenignCorpus` runs in `make test`. It has 38 legitimate requests. 32
are ordinary traffic: browser page loads, REST calls with every method,
OAuth callbacks, Stripe and GitHub webhooks, GraphQL, form posts with
apostrophes, NDJSON, binary uploads, plain-text logs, and a body without a
Content-Type. 6 carry code-like content (a docs search for SQL, CMS rich
text). At PL1 the
test pins the exact rules that flag each request, so a CRS upgrade that
adds or removes a false positive fails the test.

CRS's defaults assume a website, and at PL1 they scored ordinary API
traffic as critical:

- every PUT, PATCH and DELETE (911100: only GET, HEAD, POST and OPTIONS are
  allowed);
- every body that is not form, multipart, XML or JSON, such as text/plain,
  octet-stream, NDJSON or `application/merge-patch+json` (920420);
- every body without a Content-Type (920340 and 920640), which is what
  Python's `requests.post(url, data=json.dumps(...))` sends;
- any multi-line body of another type without `=` (921150, CR/LF in an
  argument name). CRS parses such a body as URL-encoded so its other rules
  still see it, which makes the whole body one argument name.

The sampled engine now allows GET, HEAD, POST, OPTIONS, PUT, PATCH and
DELETE. It drops 920340, 920420 and 920640; 920470 still flags a
malformed Content-Type header. It also re-declares 921150 on query argument
names only, under the same ID, so `exclude_rule_ids` and the `rule_id`
metric label are unchanged. The in-path rule set loads none of 911 or 920
and never sees a body, so it is unchanged.

Known false positives that remain at PL1:

| Request | Sampled (headers and body) | In-path (headers and URI) |
|---|---|---|
| GraphQL query in the URL | 942190 | 942190 |
| GraphQL POST body | 932235, 942290 | — |
| Prose with SQL keywords after a semicolon | 942350 | — |
| Docs search for `SELECT * FROM users WHERE id = 1` | 942100 | 942100 |
| CMS rich text (HTML) | 941160 | — |
| SQL snippet in a JSON field | 942100 | — |

At PL2, 20 of the 38 requests are flagged. They include apostrophes in a
search (932240), any URL in a parameter such as an OAuth callback
(931130), filter syntax (942131) and a postal address (942200). The table
and its exclusions are in `docs/security.md`.

### In-path latency under load

`TestInlineLoad` (opt-in, `FAAS_WAF_INLINE_LOAD=1`) calls `CheckInline` on
one goroutine per request, as gatewayd-internal does. Requests arrive as a
Poisson process spread over 10 apps, 5% of them attacks, with the shipped
2 slots and per-app budget. It reports the times
`gateway_waf_inline_seconds` records, and process CPU per check.

The node was `gregale-internal-test-1`: 2 vCPUs (one physical core, Xeon
2.8 GHz), Go 1.26.9, GOMAXPROCS 2 unless noted, 10-20 s per rate, two
passes. Other sessions kept its load average at 3-3.6 throughout; it was
not idle as in amendment 3. Ranges cover both passes, which differed by
up to 2x.

| Run | Rate (req/s) | p50 | p95 | p99 | CPU per check | Skipped |
|---|---|---|---|---|---|---|
| near-sequential | 50 | 0.97-0.99 ms | 2.70-2.85 ms | 3.9-4.1 ms | 1.4 ms | 0-0.1% |
| default | 100 | 1.6-2.0 ms | 11.6-13.1 ms | 21-46 ms | 2.0 ms | 2.2-5.2% |
| default | 250 | 1.5-2.5 ms | 10.3-11.2 ms | 17-24 ms | 1.7-1.9 ms | 6.6-11.2% |
| default | 500 | 1.3-1.5 ms | 4.6-6.3 ms | 7.6-11.3 ms | 1.7-1.8 ms | 3.4-9.2% |
| default | 1000 | 1.3-1.8 ms | 5.1-9.9 ms | 9.1-23 ms | 1.8 ms | 18.7-46.4% |
| default | 2000 | 2.6-2.8 ms | 9.3-14.3 ms | 17.7-24 ms | 1.9 ms | 72-78% |
| one core busy in another process | 100-2000 | 3.0-4.8 ms | 14.5-18.3 ms | 25-31 ms | 1.9-2.0 ms | 5.8-82.9% |
| GOMAXPROCS=1 | 100 / 500 | 0.88 / 0.90 ms | 2.56 / 3.37 ms | 3.9 / 7.2 ms | 1.24 / 1.31 ms | 0 / 3.8% |
| GOGC=400 | 100 / 500 / 1000 | 1.42 / 1.13 / 1.27 ms | 6.48 / 4.04 / 3.75 ms | 10.9 / 6.5 / 5.6 ms | 1.5-1.7 ms | 0.5 / 1.5 / 8.6% |

No benign request was flagged in any run. Skipped checks let the request
through unchecked, attacks included: at 1000 requests per second, 273 of
495 and 411 of 498 attacks were detected.

Findings:

1. **The 2 ms p95 gate is not met on this node.** The check still costs
   about 1 ms (p50 0.88-0.99 ms when checks rarely overlap, as in amendment
   3). But p95 is 2.6-2.9 ms even at 50 requests per second, and 4.6-14 ms
   at 100-2000. The check is pure CPU, so its wall time absorbs every wait
   for a CPU: other processes, the other hyperthread, and Go's garbage
   collector.
2. **Two concurrent checks share one physical core here.** With GOMAXPROCS
   2 a check costs 1.7-2.0 ms of CPU; with 1, 1.24-1.31 ms. On a 2-vCPU
   node the two slots are hyperthread siblings.
3. **GC is a large part of the tail.** With the default GOGC the harness
   collected every 130-200 checks. GOGC=400 cut collections 4-5x, and
   p95 at 500-1000 requests per second fell to 3.75-4.0 ms. gatewayd-internal
   runs with the default GOGC under `MemoryMax=512M`. Its heap is larger
   than the harness's, so its collection rate per check has to be measured
   in the daemon itself.
4. **Fail-open starts well below amendment 4's estimate.** Skips appear at
   100 requests per second whenever tail latency keeps both slots busy, and
   reach 19-46% at 1000 (65% with a busy core). The effective ceiling on
   this node is a few hundred checked requests per second per node, not
   about 500 per app.
5. **Tenant CPU competes with the gateway as an equal.** `faas-cp.slice`
   and `faas-tenant.slice` both have the default CPUWeight, so a node with
   busy tenants behaves like the "one core busy" row.

### In-path latency inside gatewayd-internal

`TestEdgeWAFInlineLoad_E2E` (`cmd/e2e`, opt-in `FAAS_E2E_WAF_LOAD=1`)
runs apid and the real gatewayd-internal against Postgres. Each of four
preview apps has a `kind=waf` warn rule and a `kind=respond` rule on its
host, so every request is checked in-path and then answered at the edge
without waking a VM. The test reads `gateway_waf_inline_seconds` and the
check outcomes from the daemon's `/metrics`, and the daemon's CPU time
from `/proc`. Same node, 15 s per rate, variants interleaved and the
baseline repeated.

Other sessions' load rose from 4 to 13 during the run, so only 100 and 250
requests per second are usable. At 500 and above, the gateway, the load
generator, Postgres and other sessions saturated the node's 2 vCPUs, and
requests queued for seconds.

| Variant, at 100 req/s (250 req/s) | Gateway CPU per request | Check p50 | Check p95 | Skipped |
|---|---|---|---|---|
| no WAF rule | 1.13 ms (0.95) | — | — | — |
| warn, as built | 5.5-5.8 ms (5.3) | 1.8-2.3 ms (1.9-2.5) | 4.4-7.4 ms (5.1-8.9) | 0-0.1% (1.1-3.1%) |
| warn, bodiless requests not sampled | 3.0-3.1 ms (2.7-2.8) | 1.9-2.1 ms (2.5-2.7) | 4.4-5.0 ms (8.1-8.9) | 0% (0.2-0.4%) |
| not sampled, GOGC=400 and GOMEMLIMIT=384MiB | 3.05 ms (2.7) | 2.2 ms (2.5) | 5.5 ms (7.8) | 0% (0%) |
| not sampled, 1 check slot | 3.2 ms (3.0) | 2.2 ms (2.6) | 5.8 ms (8.3) | 10.2% (28.7%) |
| not sampled, a core busy at equal weight | 3.2 ms (2.7) | 2.7 ms (3.7) | 8.9 ms (10.5) | 0.1% (1.1%) |
| not sampled, a core busy at a quarter of the weight | 3.1 ms (2.8) | 2.6 ms (2.9) | 9.0 ms (9.3) | 0.1% (0.6%) |
| as built, a core busy at equal weight | 5.8 ms (4.4) | 3.8 ms (4.1) | 13.5 ms (19.5) | 1.0% (13.9%) |

No run warned on a benign request. The attacks that were not warned are in
line with the skipped fraction.

Findings:

1. **Inside the daemon a check costs about 2 ms of CPU**, not the 1 ms of
   the isolated benchmark: 3.0-3.1 ms per request with the check against
   1.0-1.1 ms without. Its median is 1.8-2.3 ms and its p95 4.4-7.4 ms at
   100 requests per second. No lever brought p95 under 2 ms on this node.
2. **As built, warn and block also sample every clean request off-path**
   with the full rule set. That costs another 2.5 ms of CPU per request,
   45% of what a warn rule costs, mostly to re-read headers the in-path
   check has just scored. With a busy core it turned 1.0% skipped checks
   into 13.9% at 250 requests per second and timed requests out; without
   it, 1.1%.

   **Changed:** a warn or block rule no longer samples a request that has
   no body when its in-path check ran clean. Requests with a body are
   still sampled, and so are requests whose check was skipped or failed.
   The cost is coverage. For bodiless requests under warn and block, the
   rule families the in-path set leaves out (911, 920, 933, 934, 943 and
   944, including Log4Shell in a header) are no longer reported. `observe`
   still runs the full rule set on every request it samples.
3. **GOGC=400 with GOMEMLIMIT=384MiB made no measurable difference** inside
   the daemon. Its heap is larger than the benchmark's, so it already
   collects less often per check. Not changed.
4. **One check slot instead of two** skipped 10-29% of checks at 100-250
   requests per second, with no latency gain. Not changed.
5. **CPU weight could not be measured here.** Giving the gateway four times
   the weight of a competing process changed little, because other
   sessions' processes, at full weight, were most of the competition. On a
   production node, `faas-cp-build.slice` (builder VMs) is a child of
   `faas-cp.slice`. Raising that slice's weight would therefore also let
   builds outrank tenants, which CLAUDE.md forbids. The lever would need a
   gateway slice of its own.

### Where an in-path check spends its time

Profiled with `BenchmarkInlinePrefilter` and `TestInlineRuleSetCost` on a
laptop (one current desktop-class core, load about 7). There the same check
takes 550-680 µs per benign header and URI request; on the test node it took
about 1 ms.

- **Regex evaluation is 56% of a check.** Coraza runs every CRS regex with
  capture tracking because almost every rule has the `capture` action, but
  matching without captures first saves only 10-15% of the regex time.
  Header and cookie parsing is 11%, variable lookups 8%, transformations 7%.
  A check makes about 1,800 allocations (106 KB).
- **By family**, removing it from the in-path set saves: 932 (RCE) 29-36%,
  942 (SQLi) 24%, 941 (XSS) 19%, 930/931 and 913/921 1-2% each. Coraza's
  per-request work is the remaining fifth.
- **Five overlapping unix command-injection rules** (932230, 932235, 932250,
  932260, 932340) cost 25% of every check. Without them the in-path set
  misses 19 of the 529 in-scope corpus attacks (3.6%). Without just the
  three largest (932230, 932250, 932260) it is 10% faster and misses 8.
- **Coraza has a regex pre-filter, off by default** (`SecRxPreFilter`). It
  skips a regex when the input lacks literals every match must contain.
  It cuts in-path checks by 19% (680 to 550 µs), header-only samples by
  17%, and 8 KiB JSON bodies by 34% (81 to 53 ms). **It is not safe in
  Coraza v3.8.1:** with it on, rule 942220 no longer matches
  `2.2250738585072011e-308` (a float-parsing DoS payload). That happens in
  all three engines, on 1 of the 4,621 corpus tests. The minimal pattern
  is `2(?:x|.2250)`: the pre-filter demands `22250` across the `.`. It
  stays off. `engineOptions` can switch it on, the corpus equivalence test
  compares the engines, and `TestRxPrefilterKnownFalseNegative` fails once
  the bug is fixed upstream.
- **The test node inflates every number.** Its 2 vCPUs are one physical
  core. Two concurrent checks cost 1.7-2.0 ms of CPU each against 1.24-1.31
  ms alone, which explains why the daemon's check costs about 2 ms. The
  2 ms gate has never been measured on dedicated cores.

Proposed, for the product owner to decide (only finding 2 is built):

1. `observe` at PL1 can leave preview: it adds no latency, it detects 98%
   of the corpus, and its false positives are known and documented.
2. `warn` and `block` stay in preview. The 2 ms target is not met on this
   shared 2-vCPU node, with or without the levers, and this node cannot
   give an uncontended number. Run `TestEdgeWAFInlineLoad_E2E` on an idle
   production compute node (n2-standard-4) before deciding.
3. Report the pre-filter false negative to Coraza with the minimal pattern.
   Once a fixed release passes `TestCRSRegressionCorpusEngineEquivalence`,
   turn the pre-filter on: 19% off every in-path check, a third off body
   inspection.
4. Consider dropping the largest unix command-injection rules from the
   in-path set: 10% faster for 8 missed corpus attacks (three rules), or
   25% for 19 (five). Since bodiless requests under warn and block are no
   longer sampled, those attacks would then go unreported, not just
   unblocked, for such requests.
5. Next experiment: memoize regex results across requests by rule and
   transformed value. User-Agent, cookie and most header values repeat
   between requests, and regex evaluation is the 56% ceiling. It needs a
   custom `@rx` operator. Loading CRS with `@rx` renamed would keep the
   stock engine alongside for the equivalence test. Its gain depends on
   real traffic's repetition, which production cannot show yet.
6. `warn` could run its check alongside the proxied request, since it only
   adds a response header; the check then hides behind the app's own
   response time. `block` cannot: it must decide before the app sees the
   request.
7. If p95 is still above 2 ms on a production node after these, restate
   the gate as p95 at most 5 ms with at most 1% skipped at the expected
   per-node rate. A check is still far cheaper than a wake, and the WAF
   fails open.
8. On that node, also try a CPUWeight for gatewayd-internal above the
   tenant slice, in a slice of its own so builder VMs keep their place
   below tenants.

## Amendment 7: `kind=challenge` as built (2026-10-15)

Built as a preview at the product owner's request, ahead of the sequencing
gate above (step 2 was to wait for `waf` beta). Section 2's mechanism
stands; this amendment fixes the details and changes one rule.

- **Action.** `difficulty` is the number of leading zero bits the browser
  must find in a SHA-256 hash: 10 to 22, default 16 (about 65,000 hashes,
  tens to a few hundred milliseconds in a browser). `pass_ttl_seconds` is
  how long a solved challenge lasts: 300 to 86,400, default 3,600. Both
  bounds live in `pkg/api/limits.go`.
- **Dry run.** A rule in log mode (ADR-960) records every request it would
  challenge and acts on none. There is no separate observe mode.
- **Placement.** After `require_authn` and `public_auth`, before `respond`
  and before any wake or admission. A request with a verified API key,
  consumer key or JWT subject bypasses the challenge. Unverified
  credentials do not: a bot could otherwise send a junk `Authorization`
  header to skip it.
- **No Accept bypass (changes section 2).** Section 2 let non-HTML `Accept`
  headers bypass the challenge. Any client can send `Accept:
  application/json` and still receive the page, so that bypass would void
  the protection. Instead a matched request without a valid pass gets:
  - for a navigation (GET or HEAD, with `Sec-Fetch-Mode: navigate` or an
    `Accept` naming `text/html`), a 403 HTML page that does the work;
  - for anything else, a 403 problem with code `challenge_required`.
  API clients are kept out by verified identity and by the rule's scope
  (host, path, methods and ADR-973 conditions), not by a header they
  choose.
- **Work.** The page carries a signed challenge token: app, random nonce,
  difficulty, pass lifetime and a five-minute expiry. The browser finds a
  counter for which `SHA-256(token + ":" + counter)` starts with
  `difficulty` zero bits, then posts the token, the counter and the page's
  path to `/.well-known/gregale-challenge` on the same host. The gateway
  checks the signature, expiry, binding, work and return path (a relative
  path on the same host), sets the pass and redirects back with 303. The
  endpoint acts only on hosts with a challenge rule; elsewhere the path
  belongs to the app. Without JavaScript the page says JavaScript is
  required.
- **Pass.** A cookie `gregale_challenge` (HttpOnly, Secure, SameSite=Lax,
  path `/`, host-only) holding the app and expiry, signed with HMAC-SHA256
  over those and the client's address prefix (/24 for IPv4, /48 for IPv6)
  and a hash of its User-Agent. One pass covers every challenge rule of
  the app on that host. The key is derived from the session key every
  gateway already shares (`FAAS_SESSION_KEY`); rotating it ends all
  passes.
- **Cost and state.** Checking a pass is one HMAC; checking a solution is
  one HMAC and one SHA-256. The gateway keeps no state. A token can be
  reused within its five minutes from the same address prefix and
  User-Agent, which only earns that client another pass.
- **Signals.** `gateway_edge_challenge_total{app,outcome}` with outcomes
  `passed`, `bypassed`, `issued`, `rejected`, `solved` and `invalid`. Both
  403 responses also count in `gateway_edge_rejections_total{kind="challenge"}`.
- **Plan gating.** Hobby and above, as section 2 proposed:
  `EdgeRulesChallengePerApp` is Free 0, Hobby 3, Pro 10, Scale 25.
- **Suggested rule.** Match the browser routes with `verified_bot missing`
  (ADR-973), so real search crawlers are never challenged.
- **Not in this step.** Security events (ADR-964) for challenge outcomes, a
  challenge section in the edge-protection summary, raising the difficulty
  under attack, and an alternative for clients without JavaScript.

### Amendment 7 follow-up (2026-10-21): visibility and adoption

- **Summary.** The edge-protection summary (`GET .../edge-protection`,
  dashboard, `gregale edge-rules summary`) gains a `challenge` section from
  `gateway_edge_challenge_total`: pages issued, solved, non-browser requests
  rejected, requests passed on an earlier solve, verified clients bypassed,
  and invalid or expired solutions. `challenge` joins the rejection gates.
- **Events.** Matches of challenge rules already record hit counts and
  sampled security events (ADR-960/964) through the shared match path, in
  both modes; outcomes beyond the match live in the summary.
- **Simulator.** The edge-rule trace evaluates `challenge` after `validate`
  and before `respond`, as the gateway does: a browser navigation shows the
  challenge page, anything else 403 `challenge_required`, both marked
  incomplete because a pass or verified credential is not collected. The
  navigation test is shared (`api.EdgeChallengeNavigation`).
- **Adoption.** Protection recipe `challenge-path` (ADR-986) and a
  challenge alternative on sign-in and `/admin` suggestions
  (ADR-20261020105000).
- **Still not in this step:** raising the difficulty under attack, and an
  alternative for clients without JavaScript.

### Amendment 7 follow-up (2026-10-21): challenge outcomes as security events

An enforced challenge rule's plain matches said only that a request
matched, not what the gateway did with it. Its outcomes are now ADR-964
security events, the way amendment 5 made WAF detections events. For
enforced rules this supersedes the **Events** bullet of the visibility
follow-up above:

- **Outcomes.** `challenged` (the page served to a browser navigation),
  `rejected` (a request that is not a navigation, answered 403
  `challenge_required`), `solved` (a solution that earned a pass) and
  `failed` (a solution answered 403: a forged, foreign or unreadable token,
  or work short of the difficulty). `solved` and `failed` events carry the
  rule named in the token once it opens, else the host's rule.
- **Not events.** A pass presented and a verified credential bypassed stay
  metric-only (`passed`, `bypassed`): every returning visitor would produce
  one. An expired token is not a failure; the browser is sent back for a
  fresh challenge, which records its own `challenged` event.
- **Matches.** An enforced challenge rule's matches are still counted
  (ADR-960) but no longer sampled as `matched` events, which the outcomes
  replace. A log-mode rule never acts, so its matches stay `logged` events:
  the dry run shows who would have been challenged.
- **Budget.** Outcome events draw on the per-rule budget WAF detections
  use, 10 per rule per minute per gateway, separate from match sampling.
- **Storage.** `edge_rule_events_outcome_check` gains the four outcomes in
  an online replacement that keeps its name (added NOT VALID under a
  temporary name, validated, swapped). The read API, `gregale edge-rules
  events --outcome` and the dashboard filter accept them.

## Amendment 8 (2026-10-22): raising the difficulty under attack, and visitors without JavaScript

The two items amendment 7 left open.

### Raising the difficulty under attack

A fixed difficulty is a trade-off made once: high enough to cost an
attacker who solves challenges with headless browsers, low enough for slow
phones. Under attack the right trade-off moves.

- **Opt-in cap.** `max_difficulty` (optional, from `difficulty` up to 22)
  on the challenge action. Omitted or equal to `difficulty` keeps the
  difficulty fixed, as before. CLI `--challenge-max-difficulty`.
- **Signal.** Challenge pages served by the rule, per gateway, per minute.
  A page is what an unsolved client gets, so a flood of them is the attack
  itself, whether or not the clients ever solve. Each gateway decides
  alone: no shared state, no extra round trip, and a token carries the
  difficulty it was issued at, so verifying a solution never depends on
  which gateway issued it or on what that gateway decided since.
- **Rule.** After a minute in which the gateway served the rule more than
  4 x its usual pages per minute, and never fewer than 60, the difficulty
  rises by 2 bits (4 x the work), up to `max_difficulty`. After each minute
  below half that threshold it falls by 2 bits, back to `difficulty`.
  Between the two it holds, so a rate near the threshold does not flap.
- **Usual rate.** An average over about 15 minutes, learned only from
  minutes at the rule's own difficulty, so a long attack does not become
  the norm. A rule newer than 15 minutes has no usual rate yet: it rises
  above a fixed 240 pages a minute and learns from every minute, so a rule
  created during an attack (for example by attack mode,
  ADR-20261021220456) is raised at once, and a busy rule raised by mistake
  falls back once its warm-up has learned its real traffic. A gateway
  restart, or two hours without a page, starts the rule over.
- **Bounds.** A gateway tracks at most 10,000 rules; a rule past that keeps
  its difficulty. The constants live in `pkg/api/limits.go`
  (`EdgeChallengeRaise*`, `EdgeChallengeBaselineMinutes`).
- **Signals.** `gateway_edge_challenge_raised_total{app}` counts pages
  served at a raised difficulty (a subset of `issued`); the edge-protection
  summary reports it as `challenge.raised`. Each step up or down is logged
  with the rule, the new difficulty and the bounds.

What it does not do: it does not raise the difficulty for clients that
already hold a pass (a pass is not re-checked against the difficulty), and
it does not help against clients that never solve, which the challenge
already stops at the page.

### Visitors without JavaScript

The challenge needs JavaScript; that stays. A no-JavaScript proof (a form
the visitor submits, a wait, an audio or image puzzle) is either trivial
for a bot or an accessibility barrier, and a third-party widget is what
section 2 rejected. Instead the ways through are the ones that already
exist, made findable:

- verified credentials (API key, consumer key, JWT) and verified bots
  (`verified_bot missing` in the suggested rule) are never challenged;
- the owner can exempt a client by a match condition on the rule, such as
  `{"not":{"field":"client_ip","op":"in_list","list":"..."}}` (ADR-963).

To make the second one usable, the page's no-JavaScript message now gives
the visitor the request ID as a reference to send the site's owner, and
the events API, `gregale edge-rules events --request-id` and the SDKs
filter by request ID, so the owner finds the `challenged` event with the
visitor's address and User-Agent. Events are sampled (10 per rule per
minute per gateway), so under heavy load the reference may not have been
kept; outside an attack it is.

The challenge stays a preview with `kind=waf` warn and block; leaving
preview is the product owner's call recorded under amendment 6.

## Amendment 9 (2026-10-22): accepted; `observe` leaves preview

The product owner's decisions on amendment 6's proposals:

- **Accepted.** This ADR moves from proposed to accepted. Everything in it
  that is built stays as built; what is still preview is named below.
- **`observe` at paranoia level 1 is generally available** (proposal 1).
  It adds no latency, detects 98% of the CRS regression corpus, and its
  known false positives are documented with their exclusions. Paranoia
  level 2 stays preview: it flagged 20 of the 38 legitimate requests.
- **`warn` and `block` stay in preview, and the gate stays p95 at most
  2 ms** (proposals 2 and 7). Restating it as 5 ms was declined. The
  production measurement below misses the gate, so the engine work below
  is the way out of preview, not a looser gate.
- **`kind=challenge` stays in preview** with them.
- **Coraza pre-filter** (proposal 3): reported upstream as
  [corazawaf/coraza#1790](https://github.com/corazawaf/coraza/issues/1790),
  with a reproducer on the public API and a patch verified against
  Coraza's own operator tests. The cause is the trie reconstruction joining
  a common prefix to a literal that is not adjacent to it
  (`2(?:x|.2250)` yields `"22250"`). The pre-filter stays off until a
  fixed release passes `TestCRSRegressionCorpusEngineEquivalence`; then it
  takes about 19% off every in-path check.
- **Open engineering options** toward the 2 ms gate, in order of expected
  gain: the pre-filter once fixed (19%); dropping the three largest unix
  command-injection rules from the in-path set (10%, 8 corpus attacks
  missed; proposal 4); a CPU weight for gatewayd-internal in a slice of
  its own (proposal 8); running `warn` alongside the proxied request
  (proposal 6); memoizing regex results (proposal 5).

### In-path latency on a production compute node

`TestEdgeWAFInlineLoad_E2E` on `gregale-compute-2` (n2-standard-4: 4 vCPUs,
two physical cores, Xeon 2.8 GHz; load average 0.04 before; two tenant
microVMs running), built from 54ddc924f3. apid, gatewayd-internal and a
throwaway Postgres ran in private mount and network namespaces, with empty
filesystems over `/run/faas`, `/var/lib/faas` and `/etc/faas` and loopback
only, so they could reach no production socket, state or network; all of
it was removed afterwards. The load generator shared the node. Five passes,
interleaved: no WAF rule twice, a `warn` rule three times, 15 s per rate.

| Rate (req/s) | Check p50 | Check p95 | Check p99 | Within 2 ms | Skipped | Gateway CPU per request (no WAF) | Client p95 (no WAF) |
|---|---|---|---|---|---|---|---|
| 100 | 1.87-1.96 ms | 4.01-4.36 ms | 4.9-7.1 ms | 53-58% | 1.6-2.3% | 3.9-4.1 ms (1.7) | 6.0-7.3 ms (2.9-3.3) |
| 250 | 1.90-1.96 ms | 4.23-4.46 ms | 5.8-6.8 ms | 52-56% | 7.0-7.9% | 3.6-3.7 ms (1.4) | 6.9-7.6 ms (3.0-3.5) |
| 500 | 2.00-2.23 ms | 4.78-6.48 ms | 8.8-9.9 ms | 43-50% | 19.5-22.8% | 3.4-3.6 ms (1.2) | 13-41 ms (3.2-3.6) |
| 1000 | 2.37-2.40 ms | 6.39-6.81 ms | 9.7-9.8 ms | 37-38% | 33.5-37.1% | 4.0 ms (1.0) | 8.7-9.0 s (7.5-10 ms) |

No benign request was warned in any pass; the attacks not warned match the
skipped checks.

Findings:

1. **The 2 ms gate is missed on a production node too.** The median check
   is about 1.9 ms and p95 4.0-4.5 ms at 100-250 requests per second, at
   the low end of what amendment 6 measured on the shared test node (p95
   4.4-7.4 ms). The test node's numbers were not inflated by its
   neighbours as much as amendment 6 feared: the check costs about 2 ms of
   CPU on this processor. Dedicated cores do not close the gap; a cheaper
   check has to.
2. **A `warn` rule adds about 2.2 ms of gateway CPU per request** (3.4-4.1
   against 1.0-1.75 ms without). At 1000 requests per second that is all
   four vCPUs: the gateway saturated, a third of checks were skipped, and
   clients waited seconds. With no WAF rule the same rate stayed under
   10 ms at p95. The load generator shared the node, so a dedicated node
   would saturate somewhat later, but a node's checked capacity is a few
   hundred requests per second, as amendment 6 found.
3. **Skips exceed 1% from 100 requests per second** (1.6-2.3%), so the
   two check slots are already contended at low rates.

The engine options listed above are therefore needed to leave preview:
the pre-filter (19%) and dropping the three largest unix
command-injection rules (10%) together would bring the median to about
1.4 ms, still short of a 2 ms p95, so memoizing regex results (proposal
5) or running `warn` alongside the request (proposal 6) is likely needed
as well.

## Amendment 10 (2026-10-22): `@grx`, a cheaper in-path check that keeps every verdict

Amendment 9 showed the check itself has to get cheaper. The product owner
chose to start with the changes that keep detection unchanged; dropping
rules stays a last resort.

### What changed

CRS is loaded with `@rx` renamed to `@grx`, the gateway's own operator
(`pkg/edgewaf/rxop.go`), registered through Coraza's operator plugin API.
No Coraza fork is carried. `@grx` matches exactly as `@rx` does (RE2 with
`(?sm)`, capture fields 0 to 8, the binary matcher for patterns that match
non-UTF-8 bytes) and adds three things that never change a verdict:

- **A sound pre-filter.** At load time each pattern yields a minimum input
  length and up to three clauses of literals; an input missing any clause
  skips the regex. Every literal is one whole literal node of the pattern,
  so no literal is ever made by joining nodes, the cause of
  corazawaf/coraza#1790. A single character counts when it is punctuation
  or a control character, such as the `(` every function-call pattern ends
  in. Case-insensitive literals are compared as ASCII only when the input is
  ASCII, since Unicode folding matches `k` with U+212A and `s` with U+017F.
  249 of the 316 CRS patterns get a pre-filter.
- **Match before capture.** Most values do not match, so the regex runs
  without capture tracking first and finds capture positions only for a
  match a capturing rule needs.
- **A result cache.** Results are cached by app, pattern and value, for
  values up to 256 bytes, in 64 shards of 512 entries (a full shard is
  emptied). The app is part of the key (the transaction ID carries it), so
  one app's requests can never be timed to learn what another app's
  requests contained. The value is kept only as two 64-bit hashes under
  seeds chosen at start, so the cache holds no request data such as
  cookies or tokens.

### Evidence

- **Same verdicts.** `TestCRSRegressionCorpusOwnRxEquivalence`: on the 4,621
  replayable CRS v4.25.0 regression tests, the sampled PL1 and PL2 engines
  and the in-path engine match the same rules with the same score with and
  without `@grx`, on a first pass and again from the cache.
  `TestGrxPrefilterSoundOnCRS`: across the 316 CRS patterns and 26,822
  values from that corpus and the package's samples, the pre-filter never
  skips a value its regex matches. The input Coraza's own pre-filter misses
  for rule 942220 is detected.
- **Cheaper check.** `BenchmarkInlinePrefilter` replays the in-path benign
  samples, the cache's best case; `BenchmarkInlineVaried` gives every
  request a unique session cookie and query value and draws User-Agents
  from a pool of eight. On a laptop under heavy load from other work, so
  ranges are wide:

  | Traffic | Stock `@rx` | `@grx` | `@grx` with cache |
  |---|---|---|---|
  | Repeated samples | 560-650 µs | 390-470 µs | 225-245 µs |
  | Varied | 615-725 µs | 450-535 µs | 320-355 µs |

  On varied traffic the check takes about half the time. The regex share of
  that traffic fell from about 0.9-1.1 s to 0.52 s per 6,000 values.

### On a production compute node

`TestEdgeWAFInlineLoad_E2E` on `gregale-compute-2` again, isolated as in
amendment 9 and removed afterwards, with two gatewayd-internal builds: stock
`@rx` (8f28696ef0) and `@grx` (20ee6792d7). The run waited until the node
was idle (load 0.42, three tenant microVMs), then ran one pass without a
WAF rule and six `warn` passes, interleaved stock, `@grx`, `@grx`, stock,
stock, `@grx`, so both saw the same node. Ranges cover the three passes of
each build.

| Rate (req/s) | Build | Check p50 | Check p95 | Check p99 | Within 2 ms | Skipped | Gateway CPU per request |
|---|---|---|---|---|---|---|---|
| 100 | stock | 1.89-1.91 ms | 3.93-4.10 ms | 4.9 ms | 56-57% | 1.8-2.1% | 4.0-4.1 ms |
| 100 | `@grx` | 1.06-1.10 ms | 1.55-1.76 ms | 1.95-2.64 ms | 98-99.5% | 0.1-1.0% | 3.0-3.1 ms |
| 250 | stock | 1.92-1.94 ms | 4.38-4.48 ms | 7.0-8.2 ms | 53-54% | 6.9-7.9% | 3.6-3.7 ms |
| 250 | `@grx` | 0.94-1.13 ms | 1.49-2.00 ms | 2.05-4.49 ms | 95-99% | 2.5-3.2% | 2.6-2.8 ms |
| 500 | stock | 2.00-2.12 ms | 4.78-6.04 ms | 8.9-9.8 ms | 46-50% | 19.1-21.6% | 3.4-3.6 ms |
| 500 | `@grx` | 0.90-0.96 ms | 1.67-1.98 ms | 2.79-4.30 ms | 95-98% | 6.7-7.7% | 2.4 ms |
| 1000 | stock | 2.36-2.42 ms | 6.39-7.09 ms | 9.7-9.9 ms | 36-39% | 33.9-35.3% | 4.0-4.1 ms |
| 1000 | `@grx` | 1.05-1.07 ms | 2.75-2.92 ms | 4.9-5.0 ms | 88-90% | 21.3-22.0% | 2.2 ms |

Without a WAF rule the gateway used 1.05-1.76 ms of CPU per request. No
benign request was warned in any pass; the attacks not warned match the
skipped checks.

Findings:

1. **The 2 ms gate is met at 100-500 requests per second.** `@grx`'s p95 is
   1.49-2.00 ms there in every pass, against 3.93-6.04 ms for stock on the
   same node minutes apart, and its median is about 1 ms. At 1000 requests
   per second, where the node is saturated, p95 is 2.75-2.92 ms.
2. **The WAF's added CPU falls by about 45%:** 1.3 ms per request at 100
   requests per second against 2.3 ms for stock. At 1000 requests per
   second stock saturated the node and clients waited 6-7.5 s (one pass
   lost 168 requests); with `@grx` clients saw p50 13-16 ms.
3. **Skips remain.** Checks are skipped from 250 requests per second (2.5-
   3.2%, 7-8% at 500), fewer than stock's (7-8%, 19-22%). A skipped check
   lets the request through unchecked, so under `block` a few percent of
   requests at those rates are not inspected. The two check slots are the
   limit; a slot count tied to the node's cores is the lever.

Whether `warn` and `block` leave preview on this evidence is the product
owner's decision. The largest remaining regex cost is rule 932237's list of
unix commands in request headers, which has no literal or punctuation every
match must contain; a sound keyword index for such lists is the next step
if more headroom is wanted. Dropping rules is not needed for the gate.

## Amendment 11 (2026-10-23): `warn`, `block` and `kind=challenge` are generally available

The product owner's decision, on amendment 10's production measurement:
`kind=waf` `warn` and `block` at paranoia level 1 and `kind=challenge`
(with amendment 8's escalation) leave preview. Paranoia level 2 stays in
preview, in `observe` only, as amendment 6 left it.

- **The gate is met.** With `@grx` the in-path check's p95 was 1.49-2.00 ms
  at 100-500 requests per second on a production compute node.
- **Known limits, accepted for GA and documented in `docs/security.md`:**
  - The WAF fails open. A check over the app's budget or without a free
    slot lets the request through unchecked and counts it as
    `inline_skipped`; at 250-500 requests per second a node skipped 2.5-8%
    of checks. Sizing the check slots to the node's cores is the follow-up.
  - Verdicts are validated on the CRS regression corpus and the benign
    corpus, not yet on production traffic, which has been too thin for the
    false-positive review amendment 4 asked for. The detection events of
    amendment 5 are the review's input as traffic arrives.
  - The challenge needs JavaScript (amendment 8).
- **Launch.** In production the features go live through the platform flags
  of ADR-20261023113721, `edge_waf_blocking` and `edge_challenge`, after the
  release carrying `@grx` (#5172) is deployed, so no account runs blocking
  checks on the slower stock engine: `flags enable`, then `default` for
  every account. The flags stay as kill switches until they retire, by
  2027-03-31.
- **Not part of this:** rule penalties (`edge_penalty_box`) keep their own
  launch decision, and attack mode and AI crawler controls are not merged.

## Amendment 12 (2026-10-24): check slots sized to the node, with a short wait

Amendment 10's third finding, which amendment 11 accepted for GA as a
known limit with slot sizing as the follow-up, is a queueing effect, not a
CPU limit. The
in-path pool had two slots and never waited: a check that arrived while two
were running was skipped at once, and its request passed unchecked. A
discrete-event model of that pool (Poisson arrivals, check times lognormal
with `@grx`'s production median of 1.0 ms and p95 of 1.7 ms) reproduces
every skip rate amendment 10 measured on `gregale-compute-2`:

| Rate (req/s) | Measured, 2 slots, no wait | Model, 2 slots, no wait | Model, 3 slots, 1 ms wait |
|---|---|---|---|
| 100 | 0.1-1.0% | 0.46% | 0.000% |
| 250 | 2.5-3.2% | 2.57% | 0.003% |
| 500 | 6.7-7.7% | 8.26% | 0.013% |
| 1000 | 21.3-22.0% | 21.15% | 0.221% |

The model lives in `pkg/edgewaf/slot_model_test.go` (`TestInlineSlotModel`);
it fails if it stops reproducing the measured column, or if the shipped
sizing for that node predicts more than 0.1% skipped up to 500 req/s. It
cannot model CPU contention, which lengthens checks as more overlap, so its
1000 req/s figure is optimistic: the node saturates there.

Decision:

1. **Slots follow the gateway's processors.** `api.EdgeWAFInlineSlots`
   gives one slot per `GOMAXPROCS` but one, at least 2 and at most 16.
   gatewayd-internal runs without a CPU quota, so an n2-standard-4 node
   gets 3 slots; the 2-vCPU test node keeps 2. A check is pure CPU, so
   leaving one processor keeps checks from ever taking the last one from
   proxying, garbage collection and the rest of the gateway. At 16, the
   per-app budgets bind first.
2. **A short wait before failing open.** A check that finds every slot busy
   waits up to `api.EdgeWAFInlineSlotWait` (1 ms, about one check) for one,
   then is skipped. A momentary pile-up clears within the wait; sustained
   overload still fails open, after at most 1 ms more latency for the
   skipped request.
3. **`gateway_waf_inline_seconds` includes the wait**: it is the latency
   the check added to the request. The app's inline budget is charged the
   check alone.
4. **Skips by reason.** `gateway_waf_inline_skips_total{app,reason}` counts
   `budget` (the app used its inline budget, as under a flood) apart from
   `busy` (no slot freed within the wait, a capacity shortfall). The
   summary's `inline_skipped` is still the total. gatewayd-internal logs
   the slot count and wait when in-path checks are armed.
5. **Unchanged:** the per-app inline budget (500 worker-ms per second, burst
   1000), and failing open. Throttle rules and the pre-auth limit remain the
   defence against floods, not the WAF.

At its peak the pool can now use 3 of an n2-standard-4's 4 vCPUs instead of
2, but it reaches that only when checks queue, which before this change
meant they were skipped.

### Measured on a workstation

`TestInlineLoad` (`FAAS_WAF_INLINE_SLOTS` and `FAAS_WAF_INLINE_WAIT_US` now
override the sizing) on an Apple M3 Pro with GOMAXPROCS 4, 8 s per rate,
two interleaved passes per sizing, while other work kept the load average
at 9-14. Checks cost about 0.3 ms of CPU there, a quarter of the production
Xeon's, so the times do not carry over; the skip comparison does, because
the skips come from bursts, and a busy machine makes bursts worse.

| Rate (req/s) | Sizing | Check p50 | Check p95 | Check p99 | Skipped | Attacks detected |
|---|---|---|---|---|---|---|
| 250 | 2 slots, no wait | 0.25-0.28 ms | 0.49-0.71 ms | 0.92-1.20 ms | 2.43-3.48% | 192/198 |
| 250 | 3 slots, 1 ms wait | 0.25-0.42 ms | 0.49-1.02 ms | 0.84-1.32 ms | 0.00% | 195/195 |
| 500 | 2 slots, no wait | 0.22-0.23 ms | 0.42-0.46 ms | 0.65-0.77 ms | 5.01-5.10% | 385/403 |
| 500 | 3 slots, 1 ms wait | 0.25-0.26 ms | 0.51-0.62 ms | 0.91-0.99 ms | 0.00% | 402/402 |
| 1000 | 2 slots, no wait | 0.21-0.29 ms | 0.42-0.80 ms | 0.65-1.07 ms | 7.18-9.20% | 735/799 |
| 1000 | 3 slots, 1 ms wait | 0.21-0.29 ms | 0.37-0.83 ms | 0.49-1.26 ms | 0.00-0.01% | 802/802 |

No benign request was flagged. The new sizing's p95 includes the wait and
stays within the old sizing's range.

Not yet measured on a production node. Rerun `TestEdgeWAFInlineLoad_E2E`
on `gregale-compute-2` as in amendment 10, with `FAAS_E2E_WAF_LOAD_GATE=1`
(ADR-20261024082000), and expect `busy` skips under 0.1% with p95 at most
2 ms at 100-500 req/s, which retires amendment 11's known limit. Measured
in amendment 14.

## Amendment 13 (2026-10-24): the false-positive review

Amendment 11 accepted verdicts validated on corpora but not on production
traffic, and ADR-20261024082000 criterion W4 asks for 14 days of traffic
with no false positive unexplained. The detection events of amendment 5
hold the evidence, but reading them one at a time does not scale, and
silencing a false positive meant restating a rule's whole WAF action
(`edge-rules update --kind waf` replaces it). Decision:

1. **A review groups the detections.** `GET
   /v1/apps/{slug}/edge-rules/waf-review` (`rule` and `since` optional;
   7 days by default, clamped to the plan's event window) reads the newest
   5,000 detections of each outcome (`detected`, `warned`, `blocked`) and
   groups them by edge rule, CRS rule and path, with id-like path segments
   (numbers, UUIDs, hex of 16 or more, mixed tokens of 20 or more) read as
   `{id}`. At most 50 groups are returned, largest first; `truncated` says
   when the window held more detections. No new table or store method: the
   review reads `edge_rule_events` through the events store.
2. **Each group is assessed**, in this order:
   - `excluded`: the rule already excludes the CRS rule;
   - `likely_attack`: at least half its detections came from clients
     flagged on 5 or more paths in the window, as scanners are;
   - `likely_false_positive`: a documented false positive
     (`api.EdgeWAFKnownFalsePositive`, the amendment 6 table, which
     `TestKnownFalsePositivesMatchBenignCorpus` keeps equal to the benign
     corpus), or at least 3 clients flagged on the path with none sending
     most of the detections;
   - `review`: too few clients to tell.
   Scanning beats the catalog: a scanner that trips a rule legitimate
   traffic also trips is still an attack. The thresholds are in
   `pkg/api/limits.go` (`EdgeWAFReview*`). Detections are sampled (10 per
   rule per minute per gateway), so counts are lower bounds, and an
   assessment is advice: the customer decides.
3. **Exclusions change in one step.** `POST
   /v1/edge-rules/{id}/waf-exclusions` takes `add` and `remove` lists of CRS
   rule IDs and updates `exclude_rule_ids` through the PATCH path (If-Match,
   versioning, audit, convergence), keeping the rest of the action and the
   rule's penalty.
4. **Surfaces.** `gregale edge-rules waf-review` and `gregale edge-rules
   waf-exclude <rule> --add|--remove IDS`; the dashboard's Edge rules page
   shows the review for apps with a kind=waf rule, with an Exclude button
   per group. The operator procedure for W4 is
   `docs/runbooks/edge-waf-false-positive-review.md`.

## Amendment 14 (2026-10-25): slot sizing measured on the reference node

Amendment 12's sizing, measured where amendment 10 measured the old one.
`TestEdgeWAFInlineLoad_E2E` with `FAAS_E2E_WAF_LOAD_GATE=1`, built from
main at c0b566da41, ran on `gregale-compute-2` (n2-standard-4, Intel Xeon
2.80 GHz, 4 vCPUs, so 3 check slots) on 2026-10-24 between 23:37 and
23:43 UTC. It ran in private mount and network namespaces with its own
Postgres in `/dev/shm`, beside the node's production daemons and up to
two tenant microVMs, starting at a load average of 0.13. Each pass ran
4 apps with a `warn` rule for 30 s per rate. There were three passes:

| Rate (req/s) | Requests per pass | Check p50 | Check p95 | Check p99 | Within 2 ms | Skipped | Attacks warned | gatewayd-internal CPU |
|---|---|---|---|---|---|---|---|---|
| 100 | 2,920-3,007 | 1.03-1.09 ms | 1.49-1.57 ms | 1.93-1.98 ms | 99.2-99.5% | 0.0% | 445/445 | 2.94-3.02 ms/request |
| 250 | 7,394-7,566 | 0.93-0.98 ms | 1.48-1.58 ms | 1.95-2.67 ms | 98.2-99.2% | 0.0% | 1,126/1,126 | 2.53-2.60 ms/request |
| 500 | 14,915-15,087 | 0.90-0.91 ms | 1.52-1.54 ms | 2.65-2.74 ms | 98.0-98.1% | 0.0% | 2,252/2,252 | 2.28 ms/request |

The test prints skips to one decimal, so 0.0% means under 0.05%. The gate
checks the exact fraction against 0.1%, and every rate in every pass met
both limits. No benign request was warned, every request was answered
(status 200), and no check errored.

Against amendment 10's run of the old sizing on the same node, skips fell
from 2.5-8% to under 0.05% at 250-500 req/s. The check p95, which now
includes the slot wait, is 1.48-1.58 ms, against 1.49-2.00 ms before.
p99 went over 2 ms at 250-500 req/s (2.65-2.74 ms), where checks now wait
for a slot instead of being skipped. The gate is set on p95.

Decision:

1. **ADR-20261024082000 criteria W1 and W2 are met.**
2. **The skip rate is no longer a known limit.** Amendment 11 listed it
   with slot sizing as the follow-up, and that follow-up is now measured.
   Failing open itself stays: a flood that spends an app's inline budget,
   or sustained overload, still lets requests through unchecked and counts
   them as `inline_skipped`, as `docs/security.md` says.
3. **Repeat this run** for any change that adds CPU to the in-path check:
   CRS or Coraza upgrades, more in-path rules, or a paranoia level 2
   in-path. Use the same node, rates and gate. The run kit is
   cross-compiled binaries, a portable Postgres and an `unshare` launcher.
   It refuses to start while `/var/lock/faas-deploy.lock` is held and waits
   for a 1-minute load at or under 0.6.

## Amendment 15 (2026-10-25): the challenge solver hashes the token once

ADR-20261024082000 criterion H3 asks that a 2020 mid-range Android phone
solve the challenge at the default difficulty within 2 s at the 95th
percentile. Before the device test, the page ran in headless Chrome under
CPU throttling (`docs/ops/evidence/20261025-edge-challenge-solve-time/`).
That run used the page the gateway serves, fresh 225-byte tokens, and a
local server that checked every solution. The solver needed 2.03 us of
renderer CPU per hash on an Apple M3 Pro. Geekbench 6 puts a 2020 mid-range
phone about 9x slower (11.5x on its slowest runs), which gives an estimated
p95 of 3.8-4.9 s. Chrome's own 10x throttle measured a p95 of 6.4 s. The
solver would have missed H3.

The cause is the solver, not the difficulty. `token + ":" + counter` spans
four 64-byte SHA-256 blocks, and only the last changes from one attempt to
the next. The solver hashed all four, and allocated a new buffer, on every
attempt.

Decision:

1. **The page hashes the token's whole blocks once.** `solve` computes the
   SHA-256 state after the whole 64-byte blocks of `token + ":"`, then for
   each counter pads and hashes only the last one or two blocks, in buffers
   it reuses. The message, the hash and the counter it finds are unchanged,
   so the gateway's check and old pages are unaffected.
   `TestChallengeSolverJS` checks against Go that `solve` returns the first
   valid counter, for token lengths 1-140 and starts where the counter
   gains a digit.
2. **Measured after the change**, on the same machine and method: 0.39 us
   per hash (5.2x faster), Chrome 10x throttle p95 0.68 s, and an estimated
   p95 of 0.88-1.12 s on a 2020 mid-range phone. The upper end of 2020
   mid-range (Pixel 4a class, about 5.5x slower than the M3 Pro) is about
   0.5 s.
3. **The default difficulty stays at 16.** Lowering it would also have met
   H3, but it would halve the work for every visitor, attackers included.
   At difficulty 22 (about 4 million hashes on average), such a phone needs
   about 15-20 s, which is acceptable only as a response to an attack.
4. **H3 stays open** until a real phone is measured and recorded in
   `docs/STATUS.md`. The estimate cannot see a phone's thermal state, or
   whether Chrome runs the page on a big or a little core.

## Amendment 16 (2026-10-26): a freed check slot goes first to an account below its share

The in-path check slots were one FIFO pool for the node, and each app's
inline budget (500 worker-ms per second, about half a slot) was the only
per-tenant bound. An account with many apps could keep every slot busy with
its own matching requests, so another account's checks waited out the 1 ms
slot wait and failed open as `busy`: its `block` rules stopped blocking while
the flood lasted.

Decision:

1. **The pool stays work-conserving.** A check takes any free slot, so one
   busy account still uses the whole pool while it is alone, and amendment
   12's skip rates for that case are unchanged.
2. **Waiting checks are served by share.** When every slot is busy, a check
   whose account holds and awaits fewer than
   `api.EdgeWAFInlineAccountSharePercent` (50%, at least one) of the node's
   slots queues ahead of checks from accounts at or above it. A freed slot
   goes straight to the first such waiter, then to the rest in arrival order.
   A check without an account counts against its app alone.
3. **Skips by reason.** A check that times out while its account was over its
   share is counted as `reason="account_share"`: that account's own load, not
   a node shortfall, so it does not fire `FaasEdgeWAFChecksSkipped`.
   `reason="busy"` now means a check below its share still found no slot.
4. **Unchanged:** failing open, the slot wait, the per-app budget. A flood on
   the protected app itself still spends that app's budget and then skips as
   `budget`; throttle rules, the pre-auth limit and the penalty box remain the
   defence there.

## Amendment 17 (2026-10-27): a challenge holds across gateways, routing gates and apps

An end-to-end review before releasing `edge_challenge` found three ways a
visitor could never pass the challenge:

1. **Gateways signed with different keys.** The signing key derived from
   each gateway's session key, and `gregalectl secrets init` writes a random
   `session.key` on every host, so the production compute nodes held
   different keys. gatewayd-public sends each request to the next compute
   gateway in turn, so a solution reached a gateway other than the page's
   about half the time and was refused, and a pass held only on the gateway
   that issued it.
2. **Routing gates took the solution.** The solution post met the redirect,
   rewrite and declared-route gates before the gateway checked it. On an app
   that allows only declared routes it was answered `404 undeclared_route`;
   under a rewrite of every path it no longer reached `ChallengeSolvePath`.
   Attack mode on such an app would have locked every browser out.
3. **Tokens and passes were bound to one app.** On a host whose paths route
   to several of the account's apps (`kind=route`), the page for a routed
   app was solved where the host's own app serves `ChallengeSolvePath`. The
   solve refused a token of another app, and the host's app does not load
   the routed app's `@app` rules, so it did not even own the post.

Decision:

1. **One fleet key.** `FAAS_EDGE_CHALLENGE_KEY_FILE` names a 32-byte hex key
   that Ansible installs on every gateway from the fleet vault
   (`gatewayd_edge_challenge_key`, through `LoadCredential`). The role fails
   when gateways in a play hold different keys, or, with
   `gatewayd_edge_challenge_key_required`, when one holds none. Without the
   variable a gateway still signs with its session key, which serves a single
   gateway. Each gateway exports `gateway_edge_challenge_key_info{key_id,
   source}`, a 12-hex-digit HMAC of the key, and `FaasEdgeChallengeKeyMismatch`
   warns while gateways report more than one `key_id`. It fires before any
   challenge is served, so the fleet is put right before the flag is
   released.
2. **The solution is the gateway's own request.** The page posts to
   `ChallengeSolvePath?token=<token>`. A post there that carries a current
   token in its query, or that reaches a host with an enforced challenge rule
   of the app's account, skips the redirect, rewrite and declared-route
   gates. It still meets the penalty box, maintenance, ingress, IP and geo
   gates before it is checked, so a blocked client cannot earn a pass.
3. **Tokens and passes bind the host and its account.** A token carries the
   host and account it was issued for, and the app whose rule challenged, for
   events and metrics. The solve accepts it on that host while the same
   account owns the host's app. The pass names the host and account, and
   every challenge rule of the account on that host honours it: a visitor
   solves once per site, whichever of the account's apps serves a path. A
   pass is never valid on another host or for another account.
4. **Version 2.** Tokens and passes are now `c2.` and `p2.`. A gateway of
   either version refuses the other's, which sends a visitor back to the
   challenge once. `edge_challenge` is off for every account, so no pass is
   in use while the release rolls out.

Releasing `edge_challenge` or `edge_attack_mode` on a fleet of more than one
gateway now requires the fleet key first, with `FaasEdgeChallengeKeyMismatch`
quiet (ADR-20261024082000 amendment 5). The tests walk a browser through
`ServeHTTP` with declared routes and a rewrite of every path
(`TestChallengeSolvePassesRouteGates`, which fails on the previous gate
order), solve a routed app's page where the host's app serves the solve
path (`TestChallengePassCoversTheHostForTheAccount`), refuse another host's
or account's token (`TestChallengeSolveRefusesForeignTokens`), and load the
key (`TestEdgeChallengeSecret`).

## Amendment 18 (2026-10-31): planted cookies and cross-origin calls

An edge-security review found three ways the challenge and the WAF failed
real visitors. Tenant apps share `gregale.dev`, which is not on the Public
Suffix List (ADR-20261026112500), so any tenant's page can set a cookie with
`Domain=gregale.dev`, and the visitor's browser then sends it to every app on
the domain. Browsers also send CORS preflights without cookies or
`Authorization`.

1. **A planted cookie hid the pass.** `gregale_challenge` was read with the
   first cookie of that name, and a browser lists an older cookie of the same
   path first. A tenant page that planted one left its visitors unable to pass
   any challenge or attack mode on the domain: each solve set a new pass that
   the planted cookie still shadowed. The pass is now
   `__Host-gregale_challenge`. A browser accepts a `__Host-` cookie only from
   the host itself (Secure, `Path=/`, no `Domain`), so no other host can set
   one. Every cookie of that name is tried, so one the app sets on a longer
   path cannot hide the pass either. A pass under the old name is no longer
   honoured; `edge_challenge` is off for every account, so none is in use.
2. **A planted cookie boxed visitors.** The in-path WAF scores every request
   header, cookies included, and the CRS SQL injection and XSS signatures
   inspect cookies at paranoia level 1. A tenant page could plant a cookie
   that looks like an attack: every `block` rule on the domain then refused
   the visitor, and a rule with a penalty boxed the visitor's address, which
   refuses everyone behind it before any other gate, API keys included.
   Cookie-borne attacks are real, so such a detection still blocks, but a
   detection whose every scoring match is in a request cookie's name or value
   (`CookiesOnly`) no longer counts toward a penalty. The planted cookie's
   blocks themselves end only when apps move to a registrable domain on the
   Public Suffix List (ADR-20261026100000 amendment 1); until then the docs
   name the risk and point to custom domains, which are not affected.
3. **Challenged preflights failed cross-origin calls.** Only a `kind=cors`
   rule answered preflights at the edge. On a challenged route the preflight
   of an app that handles CORS in its own code got 403 `challenge_required`
   with no CORS headers, so every non-simple cross-origin call failed, even
   from a browser holding a pass or sending a JWT the challenge would have let
   through; attack mode broke every single-page app served from another
   site. The challenge gate now answers a well-formed preflight (an `Origin`
   of http(s) scheme and host only, a token method, at most 32 token header
   names) with 204, echoing the origin, method and headers, without
   `Access-Control-Allow-Credentials`: the browser then sends the request
   itself without cookies, the challenge still decides it (a JWT, API key or
   consumer key passes; nothing else does), and the app's own response still
   decides whether the page may read it. The trace simulator predicts the
   answer (`challenge_preflight`); `gateway_edge_challenge_total` counts it as
   `outcome="preflight"`. A cross-site request that relies on cookies still
   cannot pass, because the pass is `SameSite=Lax`, and the challenge page
   may not be framed, so an app embedded in another site cannot pass either;
   the docs say so.

Tests: `TestChallengePassSurvivesAShadowingCookie`,
`TestWAFCookieOnlyDetectionBlocksWithoutBoxing`,
`TestCheckInlineMarksCookieOnlyDetections`,
`TestChallengedPreflightIsAnsweredAtTheEdge` and the trace's preflight case.

## Amendment 19 (2026-11-02): a check scores bounded headers

The cost of a WAF check grows faster than its input. Measured on a loaded
workstation, one in-path check took 0.29 ms with no extra header, 1.7 ms
with a 1 KiB cookie, 16 ms with 8 KiB, 307 ms with 32 KiB and 10 s with
512 KiB. The edge accepts 1 MiB of headers, a check cannot be stopped once it
holds a slot (three per production compute node), and the app's budget is
charged after the check. A few requests a second with large headers, to any
app with a `warn` or `block` rule, could hold every slot, so every other
app's checks on the node failed open as `busy`, and burn gateway CPU.

A check (in-path and sampled) now scores each header value up to
`api.EdgeWAFMaxInspectHeaderValueBytes` (4 KiB) and at most
`api.EdgeWAFMaxInspectHeaderBytes` (16 KiB) of header names and values in all,
taken in name order; a longer value is cut on a character boundary and
headers past the total are not scored. The URI and query are scored in full.
This bounds every check, so the per-app budget again bounds what one app's
traffic can take from the node. Like a body past its inspection limit,
header content past the bound is not inspected; the docs say so.

Tests: `TestBoundHeaders`.

## Amendment 20 (2026-11-07): headers past the bound are a detection

Amendment 19 bounded what a check scores (4 KiB per header value, 16 KiB of
headers in all, in name order) and let the rest pass unscored. A client
could pad its headers (four early-sorting 4 KiB headers, or 4 KiB of filler
before a payload in one value) and hide an attack in Cookie, User-Agent or
any later header from a `block` rule. A `warn` or `block` rule now counts a
request whose headers exceed either bound
(`api.EdgeWAFHeadersExceedInspection`) as a detection with category
`uninspected-headers`, without running the check: `block` answers 403, `warn`
adds `X-WAF-Warning`. Like a cookie-only detection it never boxes the client.
A Cookie header is measured and scored one cookie per value
(`api.EdgeWAFInspectHeaders`): browsers join every cookie into one header,
often past 4 KiB, while capping each cookie at 4 KiB.
`observe` is unchanged. Apps that legitimately receive larger headers keep
those paths in `observe`; the bound itself, and so the cost of a check, is
unchanged. Node.js already refuses more than 16 KiB of headers by default.

Tests: `TestWAFHeadersPastTheInspectionBoundAreADetection`.

## Amendment 21 (2026-11-26): a bounded URI, a wider in-path rule set, a stricter review

A WAF review on main 70cf597319 found three ways `block` protected less than
its docs said.

1. **A long URI emptied the app's check budget.** Amendment 19 bounded the
   headers a check scores but left the URI and query "scored in full". A
   check's cost grows faster than its input (measured on an M3 workstation:
   8 KiB of query 15 ms, 100 KiB 165 ms, 900 KiB 1.5 s), the edge accepts a
   1 MiB request line, and the app's inline budget (500 ms a second, burst
   1 s) is charged after the check. About 30 requests a second with 8 KiB
   URIs, or one very long URI every two seconds, kept the budget empty, so
   every other request to the app passed its `block` rule unchecked
   (`inline_skipped`, reason `budget`); long URIs also held check slots that
   other accounts' checks then skipped as `busy`. A check now scores at most
   `api.EdgeWAFMaxInspectURIBytes` (8 KiB) of URI. As amendment 20 does for
   headers, `warn` and `block` count a longer URI as a detection (category
   `uninspected-uri`) without running the check, and never box the client
   for it; a sampled check scores the first 8 KiB (`boundURI`). 8 KiB is
   nginx's default request-line buffer; Cloudflare allows 16 KiB, so apps
   with longer URLs keep those paths in `observe`.
2. **The in-path rule set missed whole attack families.** Amendment 3's
   addendum chose files 901, 913, 921, 930–932, 941 and 942 for cost, and
   the claim that it "catches what the full set catches" was measured on the
   corpus of those families only. `block` therefore passed Log4Shell in a
   header (944150), Spring4Shell (944130), prototype pollution (934130),
   Node.js injection (934100), PHP wrappers (933140) and `TRACE` (911100),
   all of which `observe` reported. The in-path set now adds 911, 933, 934,
   943 and 944, and applies the same platform policy and overrides as the
   sampled engine (REST methods allowed, no content-type allow-list), so a
   family both run gives the same verdict. On the CRS 4.25 regression
   corpus the in-path check now detects 862 of 862 in-scope attacks (529
   before, of a smaller scope); the benign corpus still flags only the two
   documented false positives, and the share of negative corpus tests
   scored at the threshold by other rules is about the same (22 of 224,
   was 10 of 129). Protocol enforcement (920) stays sampled only: it cost
   the most per added detection (about 12% of a check for 32 corpus
   attacks), and Go's HTTP server already refuses most of the malformed
   requests it scores. The widened set costs roughly 20–30% more CPU per
   check on a loaded workstation (`TestInlineRuleSetCost`, noisy);
   criterion W1 (p95 at most 2 ms) was measured again on 2026-11-26 with
   `TestEdgeWAFInlineLoad_E2E` (`FAAS_E2E_WAF_LOAD_GATE=1`, 4 apps, 20 s per
   rate, two passes each) on the 4-vCPU EC2 test host (m7i-flex.xlarge,
   comparable to the n2-standard-4 reference): in-path p95 0.96–0.98 ms with
   the baseline set and 1.02–1.34 ms with the wider set
   (`FAAS_E2E_WAF_LOAD_STRICT=1`) at 100–500 req/s, no check skipped, and
   gatewayd-internal CPU per request up about 10–13%. The gate passes for
   both sets. Every run also had about 19% of requests at 500 req/s refused
   with 404 at the host-ownership step (`ownership_response`), with either
   set and before any edge rule ran: a separate gateway issue, not the WAF.
3. **The review could be steered.** Amendment 13 called a group a likely
   false positive when three or more clients were flagged on one path and
   none sent most of the detections, and the dashboard offered Exclude.
   Three attacker addresses probing one endpoint met that bar. Counting how
   many CRS rules each detection tripped does not separate the two: above
   the default anomaly threshold every detection trips several rules, and
   catalogued content (SQL, HTML) trips several of its family. So spread
   alone now yields `review`, with a reason that says the group is spread
   like a false positive and asks for the example requests to be read
   first; only the catalog still yields `likely_false_positive`. Oversized
   detections (amendments 20 and 21) carry no CRS rule and no longer count
   toward a client's path breadth, so a client sending long queries to many
   paths is not taken for a scanner.
4. **Under `warn`, an oversized request was not sampled.** The request still
   reaches the app, so padding the query past the bound would have hidden a
   body payload from the report. Such a request with a body is now sampled
   (its first 8 KiB of URI and its body prefix); one without a body is not,
   as there is nothing more to find. `boundURI` cuts on bytes without
   `safetext.Clean`, and never inside a `%XX` escape, so a check scores only
   encodings the client sent.
5. **`observe` reported nothing past the cut.** A sampled check on a URI
   past the bound scored only the prefix and reported nothing about the
   rest. It now also reports the URI as `uninspected-uri`, as `warn` and
   `block` treat it, so `observe` predicts what `block` would refuse.

**Rollout: platform flag `edge_waf_strict_inspection`.** Items 1 and 2
would make rules already in `block` refuse URIs over 8 KiB and methods
outside GET, HEAD, POST, OPTIONS, PUT, PATCH and DELETE (911100), with no
change on the customer's side, so they are released per account by
their own flag (`gatewayd-internal`, off by default, `WAFSample.Strict`).
Under the flag: the wider in-path set, `uninspected-uri` detections in
`warn` and `block`, and `uninspected-uri` reports from sampled checks. Without
it: amendment 3's in-path set (`baselineInlineRuleFiles`) on the URI's
first 8 KiB, so the budget fix of item 1 holds for every account, at the
cost that a payload past 8 KiB of URI passes the in-path check, as
content past the header bound did before amendment 20. Turn the flag on for
an account after checking its `observe` detections; retire it once every
account runs it.

Request bodies are still never blocked (amendment 4); the docs now say so
first, not last, and point to `kind=validate` and the app's own handling.
Planted cookies on the shared apps domain still trip `block` until the
domain is on the Public Suffix List (ADR-20261026100000 amendment 1).

Tests: `TestCheckInline` (the added families and DELETE allowed),
`TestBoundURI`, `TestWAFURIPastTheInspectionBoundIsADetection`,
`TestWAFWarnOversizedRequestIsStillSampled`, `TestSampledCheckReportsUninspectedURI`, `TestCheckInlineWithoutStrictInspection`, `TestEdgeWAFStrictInspectionFlag`,
`TestWAFReviewSpreadIsNotAFalsePositive`, and `TestBenignCorpus`,
`TestCRSRegressionCorpus` and `TestInlineRuleSetCost` with
`FAAS_WAF_FTW_DIR` set.

## Amendment 22 (2026-11-27): warn and block check the body's first 2 KiB in-path

Amendment 4 kept request bodies out of the in-path check, and amendment 21
left that in place: `block` refused an attack in the URL or a header but let
the same payload through in a JSON or form body, which is where most API
injection arrives (review finding W3). Bodies were too costly to check
in-path at the sampled size: a check costs about 60–100 µs per parsed JSON or
form field (M3), so a full 8 KiB body of small fields took 20–50 ms and
would empty the app's check budget (500 ms a second) at a few requests a
second, turning `block` off for the app as amendment 21's long URIs did.

Warn and block rules now also score the first `api.EdgeWAFMaxInlineBodyBytes`
(2 KiB) of the body in-path. A typical API body of 10–30 fields adds 1–3 ms.

- **Read once, put back.** The gateway reads the prefix once per request,
  however many waf rules match, and puts the bytes back in front of the rest
  of the body, so the app and the off-path sample receive the body
  unchanged. A read error is left with the body for the proxy to report.
- **The cut is not an evasion hole of its own.** A prefix cut inside a JSON
  string or form field is processed as it is (`SecRequestBodyLimitAction
  ProcessPartial`), and the rules still score what was parsed; a truncated
  body does not fail as a parse error. A payload past 2 KiB passes the
  in-path check, as one past `inspect_body_bytes` passes the sampled one: the
  sampled check still scores the rule's whole `inspect_body_bytes` with every
  rule family and reports it. Counting a long body as a detection, as
  amendments 20 and 21 do for headers and URIs, would refuse most uploads and
  is not done; `kind=validate` bounds and shapes bodies.
- **Read only what admission reads anyway, under its deadlines.** Upload
  admission (`admitRequestBody`) reads every body to the end before the app
  wakes, except native gRPC to a gRPC app and upgrades, whose client may
  send one message and wait for the reply (`requestBodyStreams`). The gate
  reads only bodies admission would read, chunked ones included, so it
  never makes a request wait for bytes the request would not have waited
  for anyway. It reads under admission's deadlines on the connection (the
  size-derived total and the 15 s sliding idle deadline), so a client that
  sends its headers and stalls is held no longer than admission would hold
  it; on a timeout or other read error the bytes read and the error are put
  back, nothing is scored in-path, and admission answers as before. A
  connection that cannot take a read deadline is not read. One known gap:
  scoped local execution (the dev bridge) streams without admission, so a
  full-duplex dev request under a body-checked block rule waits for 2 KiB,
  the end of the body or the idle deadline.
- **What is not scored** (`api.EdgeWAFInlineBodyInspectable`): a compressed
  body (any `Content-Encoding` but `identity`), which carries no text the
  rules can read in-path or sampled. Every `Content-Type` is scored: an app
  may parse a body whatever type the client declares, so skipping by type
  would let a client hide a JSON payload behind `application/octet-stream`,
  and CRS parses an unknown type as one URL-encoded argument (901340),
  which is cheap. Skipping bodies without a `Content-Length` would let a
  client evade the check by sending chunked, so they are scored too.
- **Charged by size.** A check reserves the app's inline budget for its
  body before it runs (1 ms plus 6 µs a byte, the worst M3 rate), so a burst
  of body checks cannot admit far more work than the app's balance and
  hold check slots other accounts need; settle trues it up.
- **Warn still samples.** A warn detection on a request with a body now
  submits the off-path sample, so the body past the prefix is scored with
  every family and reported (it was dropped before).
- **Bounded twice.** The strict in-path engine sets `SecRequestBodyLimit` to
  2 KiB, and `CheckInline` cuts a longer sample, so no caller can make a
  check cost more than the prefix.

**Rollout: platform flag `edge_waf_inline_body`**, off by default, and only
for accounts `edge_waf_strict_inspection` also includes; the baseline in-path
set never reads the body. A separate flag, because rules already in `block`
would otherwise start refusing bodies `observe` only reported, including the
documented false positives on GraphQL bodies (932235, 942290) and prose with
SQL keywords (942350), with no change on the customer's side; and
`edge_waf_strict_inspection` is already on for every account. Turn it on per
account after checking its `observe` body detections; retire it with
`edge_waf_strict_inspection`.

**Addendum (2026-11-28): at most 6 body fields.** Criterion W1 (in-path
p95 at most 2 ms at 100-500 req/s) was measured with bodies on the 4-vCPU
EC2 test host (`TestEdgeWAFInlineLoad_E2E` with `FAAS_E2E_WAF_LOAD_BODY=1`:
JSON of 10-40 fields, an 8 KiB upload, form posts and body-only attacks;
two passes each, interleaved, runs with other work on the host discarded).
The 2 KiB prefix alone failed it: p95 4.8 / 5.0-6.8 / 8.3-8.9 ms at
100 / 250 / 500 req/s (no bodies: 1.35-1.41 ms), and 512 B or 1 KiB did not
fix it (2.7-3.7 and 4.6-6.8 ms). A profile showed why: CRS runs each body
rule once per parsed field, and Coraza 3.8.1 copies the whole argument list
for every rule (`collections.Map.FindAll`, 65% of a check's allocations),
so the cost grows with fields, not bytes. The in-path check therefore also
stops after `api.EdgeWAFMaxInlineBodyFields` (6) JSON leaf values or form
pairs (`boundBodyFields`; other types are one argument to CRS). Coraza's
`SecArgumentsLimit` is not used: it caps query arguments too, which would
let padding hide a URL attack. Measured p95 by field cap at 100 / 250 /
500 req/s:

| Cap | 100 req/s | 250 req/s | 500 req/s |
|---|---|---|---|
| 16 fields | 2.87 ms | 2.89-2.92 ms | 3.83-4.12 ms |
| 8 fields | 1.81-1.87 ms | 1.87-1.90 ms | 2.28-2.48 ms |
| 6 fields | 1.48 ms | 1.48 ms | 1.88-1.97 ms |
| 4 fields | 1.46-1.47 ms | 1.44-1.46 ms | 1.58-1.68 ms |

With 6 fields W1 passes with no check skipped; gatewayd-internal CPU per
request rises from about 2.3 to 3.5 ms at 100 req/s. An attack past the
sixth field (or past 2 KiB) passes the in-path check and is still scored
and reported by the sampled check. Amendment 23 raises the cap to 12 with
a patched Coraza.

Tests: `TestCheckInline` (XSS and SQLi in a JSON body, a benign body, body
headers without bytes), `TestCheckInlineBoundsBody`,
`TestCheckInlineWithoutStrictInspection` (the baseline set ignores the body),
`TestCheckInlineChargesBodyUpFront`, `TestEdgeWAFInlineBodyInspectable`,
`TestApplyEdgeRuleWAFInlineBody` (the app receives the body unchanged, read
under a deadline; compressed, native gRPC and flag-off bodies are not
scored), `TestApplyEdgeRuleWAFInlineBodyBlocks`,
`TestApplyEdgeRuleWAFInlineBodyStalledClient`,
`TestApplyEdgeRuleWAFInlineBodyNeedsReadDeadline`,
`TestApplyEdgeRuleWAFInlineBodyNotReadWithoutChecker`,
`TestApplyEdgeRuleWAFWarnDetectionWithBodyIsSampled` and
`TestApplyEdgeRuleWAFInlineBodyDoesNotWaitOnStreams`.

## Amendment 23 (2026-11-28): a patched Coraza checks 12 body fields in-path

**Context.** Amendment 22 caps the in-path body check at 6 fields because
Coraza 3.8.1 rebuilds every argument's match for every CRS rule
(`collections.Map.FindAll` and the `ARGS`/`ARGS_NAMES` concatenations): a
check costs rules × fields allocations. An attacker can put a payload in the
seventh field and pass the in-path check. The code is in Coraza's
`internal/collections` package, so it cannot be changed from outside the
module.

**Decision.** Gregale builds against a vendored Coraza v3.8.1 in
`third_party/coraza`, through a `replace` in `go.mod`, with one patch:
collections count their writes and `FindAll` reuses the matches it built
for the current count, handing each caller its own slice of pointers
(`Transaction.GetField` filters it in place). `ConcatKeyed` caches while
its parts report counts, and `replaceVariable` copies matches instead of
renaming them in place, so a part's cached matches keep their own variable.
`third_party/coraza/PATCHES.md` lists every local change and how to
upgrade. The same patch is offered upstream
(corazawaf/coraza#1889); when a Coraza release includes it, the `replace`
and the directory go.

`api.EdgeWAFMaxInlineBodyFields` rises from 6 to 12.

**Evidence.** `BenchmarkInlineBody` (M3, interleaved, median of 5): 12
fields 2.76 → 1.65 ms, 16 fields 4.33 → 1.91 ms, 32 fields 7.86 → 4.27 ms,
with 23-25% fewer allocations. Criterion W1 on the 4-vCPU EC2 test host
(same harness as amendment 22, two clean interleaved passes), in-path p95 at
100 / 250 / 500 req/s:

| Build | 100 req/s | 250 req/s | 500 req/s |
|---|---|---|---|
| Stock Coraza, 6 fields (control) | 1.48 ms | 1.47-1.48 ms | 1.82-1.93 ms |
| Patched, 12 fields | 1.63 ms | 1.58 ms | 1.90-1.91 ms |
| Patched, 16 fields | 1.88-1.90 ms | 1.92-1.94 ms | 1.99-2.19 ms |

12 fields passes with no check skipped and the same gatewayd-internal CPU
per request as the control (2.4-3.4 ms); 16 fields does not hold 2 ms at
500 req/s. Coraza's own unit tests and its CRS regression suite
(`testing/coreruleset`, go-ftw) pass with the patch, and its CRS benchmarks
on the same host improve too (`SimpleGET` −8%, `SimplePOST` −11%,
`LargePOST` −1%).

**Consequences.** We carry a fork until upstream ships the change: a
Coraza upgrade means replacing the directory and re-applying
`PATCHES.md`. An attack past the twelfth field (or past 2 KiB) still passes
the in-path check and is scored and reported by the sampled check.

Tests: `third_party/coraza/internal/collections/findall_cache_test.go`
(cache follows every write, caller-owned slices, concatenation does not
rename its parts), `TestCheckInlineBoundsBodyFields` (now at 12).

## Amendment 24 (2026-11-29): a block rule's sampled detections count toward its penalty

**Context.** A block rule refuses what its in-path check detects, and with a
penalty (ADR-20261022105846) each refusal counts toward boxing the client.
The in-path check is bounded: the first 12 fields of an uncompressed body
(amendment 23), and under load it can be skipped (amendment 12). An attacker
who puts the payload in the thirteenth field, compresses the body, or sends
while checks are being skipped gets through every time. The sampled check
still scores the rule's whole `inspect_body_bytes`, but only after the
request has been served, so until now its detections were reported and
nothing more.

**Decision.** When a block rule with an enforced penalty lets a request
through and the request is sampled, the gateway arms the sample with what a
penalty count needs, taken while the request is served: the penalty, the
client, and whether the request was cross-site. If the
off-path check then detects an attack, the inspector calls
`WAFSample.PenalizeDetection`, which counts one hit toward the rule's
penalty exactly like an in-path refusal: the same threshold and window, a
cross-site-only box capped at `api.EdgePenaltyCrossSiteMaxSeconds`, the same
`boxed` event and metric. The event is built only when a box is made, from
the request's match context (the country is looked up then), and stamped
with the time of the box, so a request that never boxes costs no GeoIP
lookup or event. The request itself was already served; the box refuses the
client's next requests.

Not counted: detections whose every match was in a cookie (amendment 18) or
that only an oversized URI made (amendment 21), which never box in-path
either. `Result.Oversized` now means the URI's length alone made the
detection: an attack scored in the URI prefix, headers or body of a request
with an oversized URI counts, in-path as well; warn and
observe rules; rules without a penalty; and requests the in-path check
refused, which already counted and are not sampled.

Released by the platform flag `edge_waf_sampled_penalty` (off by default),
on top of `edge_waf_blocking`, `edge_penalty_box`,
`edge_waf_strict_inspection` and `edge_waf_inline_body`. Without the last
two the in-path check reads no body and leaves out rule families the sampled
check runs, so a sample could box a client for what the rule never refuses.
Off by default because existing penalties start boxing clients they did not
box before.

**Consequences.** A client that keeps sending attacks past the in-path
bounds is boxed after the rule's threshold, as far as the sample sees it.
Under load fewer requests are sampled, so it may take more attempts, and a
backed-up queue counts a hit when it is inspected, not when the request
arrived. A rule's off-path false positives, past what the in-path check
reads, can now box a client: review a rule's sampled detections before
turning the flag on for its account.

Tests: `TestSampledWAFDetectionCountsTowardPenalty` (clean and skipped
in-path checks, cross-site, cookie-only, oversized, warn, observe, no
penalty, each of the five flags off),
`TestBlockedWAFRequestIsNotSampledForPenalty`, `TestInspectorPenalizesDetection`
(including an oversized URI alone and with a body attack).

## Amendment 25 (2026-11-29): a documented false positive needs evidence before the review offers to exclude it

**Context.** Amendment 21 stopped the review from calling a group a likely
false positive just because several clients sent it. One path remained: a
CRS rule in the documented false-positive catalog
(`api.EdgeWAFKnownFalsePositive`) made its group `likely_false_positive`
whatever sent it, unless most of it came from scanners (clients flagged on
`EdgeWAFReviewScannerPaths` or more paths). The CLI then printed an
`exclude` command and the dashboard showed an Exclude button. The catalog
includes 942100 (libinjection SQLi) and 941160 (XSS): one attacker sending
SQL injection to one endpoint got the owner told to switch off SQL-injection
detection for the whole rule. The dashboard also showed the Exclude button
on every group, `likely_attack` included.

**Decision.** The catalog says which signatures real traffic trips; it
cannot say that this traffic is real. A catalog group is
`likely_false_positive` only when its traffic also looks like real users:

- at least `api.EdgeWAFReviewMinClients` (3) clients,
- on at least `api.EdgeWAFReviewMinNetworks` (3) distinct /24 (IPv6 /48)
  networks,
- none sending more than half of the group's detections,
- spread over at least `api.EdgeWAFReviewMinSpan` (2 hours),
- and fewer than half of its clients flagged, in the review window, by a
  CRS rule outside the catalog or by catalog rules of more than one kind.
  The kinds are GraphQL (942190 in URLs, 932235 and 942290 in bodies, one
  client trips all three), SQL text (942100, 942350) and HTML (941160).
  Real users send one kind of legitimate content; an attacker's probes
  usually trip other rules, or mix SQL injection with XSS.

Otherwise the group is `review`, and its reason names the catalog entry,
what is missing and the `gregale edge rule waf update <rule> --add <crs>`
command that excludes it once the owner has read the examples. The response
gains `networks` and `other_signature_clients` per group. The dashboard
shows the Exclude button on `likely_false_positive` groups only (the view's
`CanExclude`), as the CLI already printed its command only for them.

**Consequences.** A real false positive from a small app (one office, one
afternoon) stays `review` until more traffic arrives, so its owner reads the
example requests and excludes it by hand. An attacker who wants a signature
excluded must now look like several unrelated users over hours, and still
only gets the owner shown the evidence; nothing is excluded without the
owner.

Tests: `TestWAFReviewFalsePositiveNeedsEvidence` (real users; IPv6 /48s; one
attacker; one /24; one IPv6 /48; one burst; one dominant client; clients
tripping other signatures; GraphQL's two catalog rules),
`TestWAFReviewGroupsAndAssesses`, `TestWAFReviewSpreadIsNotAFalsePositive`,
`TestEdgeWAFReviewAndExclusionsAPI`, `TestDashboardEdgeWAFReview`.

## Amendment 26 (2026-11-30): score a GraphQL request's values, not its query text

**Context.** GraphQL query text is the most common false positive in the
catalog (amendment 6): 942190 fires on `GET /graphql?query={...}`, and 932235
and 942290 on GraphQL request bodies. Under `block` the first refuses every
GraphQL GET, and the second is why `edge_waf_inline_body` (amendment 22)
cannot be widened: GraphQL bodies would start answering 403. The owner's
only fix was to exclude the three rules, which also stops them catching
SQL injection in that route's values.

**Decision.** On a GraphQL endpoint a check scores the request's values:

- Each query text (the `query` URL parameter, the `query` member of a JSON
  body or of each request in a batch array, or a whole `application/graphql`
  body) is replaced by the string literals it contains, quoted and block
  strings, decoded. Names, numbers, punctuation and comments are dropped.
  `variables`, `operationName` and `extensions` are kept as sent.
- A GraphQL endpoint is a path in `api.EdgeWAFGraphQLDefaultPaths`
  (`/graphql`, `/api/graphql`) or in the rule's new `graphql_paths` (exact
  decoded paths with no `%`-escapes or white space, at most
  `api.MaxEdgeWAFGraphQLPaths`, trailing slashes ignored; CLI
  `--waf-graphql-paths`). The user chose detection plus configuration
  (2026-11-30). The first draft also treated any `application/graphql`
  body as GraphQL; review dropped that, because a client picks its own
  `Content-Type`, and on a REST route it would have stopped the check
  scoring the `query` URL parameter's names and comments. The path decides;
  on a GraphQL path an `application/graphql` body is still read as a
  query.
- Dropping names loses no attack surface on a real GraphQL server, which
  rejects any name outside its schema before a resolver runs. A path that
  only looks like GraphQL is the risk, so query text holding a byte GraphQL
  has no token for (a quote mark `'`, a semicolon, a slash, a line break in a
  string) is not GraphQL and is scored as sent. SQL injection written in
  GraphQL's own alphabet on a path that is not GraphQL (`query x union
  select ...` to `/graphql` of a REST app) would be dropped; the auto paths
  are named for GraphQL, and other paths need the owner to say so.
- The rewrite applies to the in-path check (before the body field bound of
  amendment 22, so the literals and variables are what it counts) and to the
  sampled check alike, so a sampled detection and its penalty (amendment
  24) agree with what block would have done. A body cut by the check's
  prefix keeps what it holds: a cut query keeps its literals so far, and a
  member cut inside its value is kept as a string of its raw bytes. Only a
  body the check cut may end early: a body with bytes after its JSON value,
  or invalid JSON, is scored as sent, so nothing a lenient parser behind
  the gateway reads goes unscored, and so is a body with a second `query`
  key. Rewritten strings are not HTML-escaped, so rules reading the raw
  body see a tag as sent, and the rewritten body keeps a Content-Length
  (CRS 920180 scores a POST without one). The query's literals are written
  after `variables` and the other members, so the in-path field bound
  (amendment 22) reaches the variables before a long literal list. A URI
  past the inspection bound is left alone, so it is still reported as
  uninspected (amendment 21), and so is one the rewrite's re-escaping
  would push past it. `graphql_paths` are normalized like request paths
  (dot segments, duplicate slashes).
- Platform flag `edge_waf_graphql_values` (off by default) releases it per
  account, because it changes what existing rules score on those paths.

**Consequences.** The benign corpus's GraphQL GET and POST stop tripping
942190, 932235 and 942290, sampled and in-path, so `edge_waf_inline_body`
can be widened to GraphQL apps. SQL injection or XSS in a string literal or
in variables is still detected, and `application/graphql` on a REST path
changes nothing. Persisted queries (a hash, no query text) are
scored as before. The false-positive catalog keeps the three rules: they
still fire where the flag is off or on a GraphQL path the rule does not
know. Tests: `TestGraphQLLiterals`, `TestGraphQLJSONBody`, `TestGraphQLURI`,
`TestGraphQLValues` (pkg/edgewaf), `TestWAFGraphQLRequest` (pkg/gateway),
`TestEdgeRuleWAFActionGraphQLPaths` (pkg/api).

Release: `graphql_paths` is a new optional field. An N-1 apid beside N
rebuilds the action without it (an update, or accepting a review
exclusion), dropping paths an N apid stored, and an N-1 gateway ignores it.
Set `graphql_paths` only once every apid runs N; the default paths need no
configuration.

## Amendment 27 (2026-12-10): a detection event names where it matched

**Context.** A detection event names the CRS rules, categories and score
(amendment 5), but not which part of the request scored. To exclude a rule
on one route, or tell a JSON field from a header, an owner had to replay the
request. The same is true of a WAF emergency rule's events
(ADR-20261202210153).

**Decision.** A detection event, in-path or sampled, and an emergency rule's
event carry `waf_locations`: where the scoring rules matched, as `VARIABLE`
or `VARIABLE:key` (`ARGS:q`, `ARGS_POST:json.user.name`,
`REQUEST_HEADERS:x-api-version`, `REQUEST_BODY`).

- Only request variables count (`ARGS*`, `FILES*`, `MULTIPART_*`,
  `QUERY_STRING`, `REQUEST_*`, `XML`); variables the rules set themselves
  (`TX`, `MATCHED_VAR`) are not places in the request.
- Never the matched value. The key is left off when the variable is a
  `*_NAMES` one (its value is the key), when the key equals the value,
  when it is longer than `api.EdgeWAFMatchLocationKeyMaxBytes` (64), or
  when it has a character outside letters, digits and `._-[]/@`: such a
  key may be attack text (a JSON key holding `${jndi:...}`), and the
  location then names the variable alone.
- At most `api.EdgeWAFMatchLocationsMax` (8) distinct locations, sorted;
  `edge_rule_events.waf_match_locations` checks the count and 1 KiB in all.
- The CLI and dashboard summary append `· in ARGS:q, ...`.

**Consequences.** An owner can see a false positive's field and narrow the
rule or its path without replaying. Events stored before this have no
locations. Tests: `TestMatchLocation`, `TestMatchLocationsBounded`,
`TestEmergencyMatchLocations`, `TestOffPathDetectionsBecomeEvents`
(pkg/edgewaf).

Release: an expand migration adds the column with an empty default, so an
N-1 apid's inserts and reads keep working; an N-1 gateway sends no
locations.

## Amendment 28 (2026-12-22): score the bodies the checks still missed

**Context.** A review found three kinds of body an app parses but the WAF did
not score:

- The checks skipped the body of any request with `Connection: Upgrade`
  (amendment 22), because an upgraded client may wait for a reply. Any client
  can add that header, and a server that does not speak the named protocol
  runs the request as usual. `kind=validate` closed the same gap in
  ADR-20261103090000. On an app with WebSockets on (the default on paid
  plans) such a body reached the app past `kind=waf` rules and the WAF
  emergency rules' body checks alike.
- Decoding (ADR-20261202210153 amendment 9) was in-path only. The sampled
  check, which is all an `observe` rule runs, scored a compressed body's
  compressed bytes, so observe did not report what block would refuse.
- A multipart part can declare its own charset or
  `Content-Transfer-Encoding`, and multipart parsers undo it. Only the
  body's own `Content-Type` was read.

It also found that CRS rule 920450 (restricted headers) scored every request
with `Content-Encoding`, `Content-Range` or `Expect` as critical, so observe
reported ordinary compressed, resumable and large curl uploads as attacks.

**Decision.**

1. An upgrade request that declares a body has it read and sampled like any
   other, under the same deadlines and bounds, and put back. A handshake has
   no body, so WebSocket connections are not affected. Native gRPC to a gRPC
   app is still not read. Admission passes upgrades on, so one whose body
   fails to read in-path is answered there (upload timeout or read error).
   A chunked body on an upgrade request is refused with 411: the raw bridge
   sends the guest the bytes without their framing, and the guest would
   parse other content than the rules scored.
2. The sampled check decodes the body as the in-path check does, up to the
   rule's `inspect_body_bytes`, and scores it as sent when the decoded form
   is clean. The inspector's worker decodes, so the time is charged to the
   app's sampling budget and never to the request. A compressed sample is
   admitted at the estimate for the size it may inflate to, and the workers
   have brotli slots of their own.
3. Multipart parts are decoded by their own charset (the charsets of
   amendment 9, and `base64`, which busboy takes as one) and transfer
   encoding (`base64`, `quoted-printable`). Parsers disagree on repeated,
   folded or malformed declarations and on stray base64 padding, so a value
   is scored as every distinct reading of it, of the first and the last
   declaration. Delimiters are recognised as Go's `mime/multipart` (the
   engine's parser) does. Text that decodes into the body's delimiter has it
   replaced, so it cannot end the part early for the WAF alone. A charset on
   the multipart body itself is ignored, as multipart parsers do. As before,
   the bytes as sent are scored too.
4. `Content-Range`, `Expect` and a `Content-Encoding` the checks decode are
   not restricted headers. Any other `Content-Encoding` still is. The headers with
   a known abuse stay: `Proxy`, the method overrides,
   `x-middleware-subrequest`, `Lock-Token` and `If`.

**Consequences.** Observe and warn rules may report detections in compressed
bodies they did not before. Readings can
make a part longer, and what passes a check's bound is left out like the rest
of a long body. Zstandard bodies are still scored
as sent only. Tests: `TestApplyEdgeRuleWAFInlineBody`,
`TestSampledWAFBodyDecodes`, `TestDecodeWAFMultipart` (pkg/gateway),
`TestSampledCheckDecodesBody`, `TestRestrictedHeaders` (pkg/edgewaf).

## Amendment 29 (2026-12-29): shell commands in text are a known false positive

A block rule refused two kinds of legitimate request in a live test with 23
kinds: a GraphQL body with a `user(id: $id)` field (942190), and a JSON field
with Markdown that shows shell commands. It refused every attack sent.

- 932125, 932230, 932250 and 932260 join the false-positive catalog
  (amendment 6) as their own kind, "shell". A code block with everyday
  commands trips two to five of these and 932235, depending on the commands.
  932235 was in the catalog for GraphQL bodies; it now counts as either kind,
  and a client's other rules tell which. Less common commands trip further
  932 rules, which stay outside the catalog.
- The review never calls shell commands a likely false positive, whatever the
  spread (amendment 25), so it shows no Exclude button. A README and a command
  injection sent from several networks trip the same rules, and excluding them
  turns off most command-injection detection. The group stays `review`; its
  reason names the known cause and the exclude command.
- The catalog said 942190 fires on GraphQL in URLs. It fires on a field named
  like a SQL function followed by a parenthesis (`user(`), in a URL or a body.
  Value scoring (amendment 26) covers both.
- The benign corpus pins these requests.

## Amendment 30 (2026-12-30): an exclusion can cover one field on one path

**Context.** `exclude_rule_ids` turns a CRS rule off for every field and path
the WAF rule covers. An app that stores READMEs had to turn off most
command-injection detection (amendment 29), or split its WAF rule by path.
Detections already record where they matched (amendment 27).

**Decision.**

- A kind=waf action gets `exclude_fields`: up to
  `api.MaxEdgeWAFExcludedFields` entries of a CRS `rule_id`, a `field` in the
  form detections report (`ARGS:json.body`, `REQUEST_HEADERS:x-note`,
  `REQUEST_COOKIES:prefs`) and an optional exact `path`. `*` stands for an
  array index in a field, `{id}` for an id-like path segment, as in the review.
  A whole body, URL or name collection is not a field.
- A match is left out only when every part of the request the CRS rule matched
  is a field excluded for it. The same text in a second field still scores, and
  so does a match the engine cannot name. Sampled and in-path checks apply it
  alike; emergency rules never do.
- An exclusion with a path compares the path the client sent. A form apps and
  proxies may route differently (an encoded slash, a dot segment, `//`, a `;`
  parameter, another case) is not covered, so an excluded path cannot carry the
  exclusion to another route. This is the reverse of how a WAF rule's own
  `match_path` matches: there the wider reading protects, here the narrower one.
- The review groups by field as well as CRS rule and path, and each group with
  one known field carries `suggested_exclusion`. The CLI's printed command and
  the dashboard's Exclude button use it (owner's decision, 2026-12-30) and fall
  back to the whole rule when the field or path is not known.
- Shell commands may now be `likely_false_positive`, with a button, when every
  detection is in one query or body field on one path and amendment 25's
  evidence holds (owner's decision, 2026-12-30). In a header or cookie they
  stay `review`: Shellshock probes come that way, README text does not. A
  distributed attack on one field can still look like this; the exclusion then
  covers that field and path only.
- `POST /v1/edge-rules/{id}/waf-exclusions` takes `add_fields` and
  `remove_fields`; the CLI takes `--field` and `--path` with `--add` and
  `--remove`.

**Consequences.** An excluded field is unchecked for that CRS rule: an attack
sent in it is not blocked by that rule. Each CRS rule still needs its own
exclusion, so text that trips five rules takes five. Field names are compared
exactly, so an app that reads parameter names in any case needs one exclusion
per spelling.

Release: `exclude_fields` is a new optional field. An N-1 apid beside N
rebuilds the action without it, dropping stored entries, and an N-1 gateway
ignores it and keeps blocking. Use it once every apid and gateway runs N.
Tests: `TestEvaluateFieldExclusions` (pkg/edgewaf),
`TestWAFSampleFieldExclusions` (pkg/gateway), `TestEdgeWAFExclusionField`,
`TestEdgeWAFFieldExclusionsForPath`, `TestEdgeRuleWAFActionExcludeFields`
(pkg/api), `TestWAFReviewFieldSuggestions`, `TestWAFFieldExclusionsUpdate`
(pkg/apid/edgerules), `TestEdgeWAF` (tests/journeys).

## Amendment 31 (2027-01-01): WAF rules on every plan, with a budget per plan

**Context.** Step 1 kept WAF rules to Pro and above as a CPU decision, before
checks had budgets. Every app then got the same budget, so opening the kind as
it was would let a handful of busy Free apps crowd out paying ones: the node
has two sampled-check workers and one queue for all of them.

**Decision** (owner, 2026-12-31; the Hobby budget halved on 2027-01-01 after
its load test).

| | Free | Hobby | Pro | Scale |
|---|---|---|---|---|
| Rules per app | 1 | 2 | 5 | 20 |
| In-path ms/s (burst) | 25 (250) | 50 (500) | 500 (1000) | 500 (1000) |
| Sampled ms/s (burst) | 20 (250) | 40 (500) | 400 (2000) | 400 (2000) |
| Paranoia level | 1 | 1 | 2 | 2 |

- The budgets live in `Limits.EdgeWAF`. The gateway applies the app's current
  plan to each check, so an upgrade or downgrade needs no rule change. A
  level 2 rule kept through a downgrade runs at level 1 and keeps its stored
  level on updates, so its exclusions stay editable.
- A small sampled budget keeps the full budget's debt. One 64 KiB body can cost a
  second of worker time; with a debt of one Free burst most of that would be
  forgiven, and a few Free apps with large bodies could hold both workers. In-path debt
  stays one burst of the plan: those checks are bounded to 2 KiB, and while in
  debt a `block` rule lets requests through (10 s at most on Free).
- Rules stay opt-in, and no plan gets one by default. The offer to switch to
  `block` reads seven days of detections on every plan that gets suggestions,
  though Hobby can list only three.
- The `edge_waf_detections` alert preset stays on Pro and above.

**Evidence.** Four paying apps beside 130 quiet apps and a flood of 50
requests a second from each of 10 or 40 more, on the 4-vCPU test host, 8 s per
setup. The 50 / 40 row is from 2026-12-31 and an earlier version of
`TestMixedPlanLoad`; the others are from 2027-01-01. Both runs had the host to
themselves (the paid apps alone measured 1.4-2.0 ms p95):

| Budget of the quiet and flooding apps | Flooding | Paid in-path checks skipped | Paid sampled checks dropped | Paid in-path p95 |
|---|---|---|---|---|
| Full, 500 / 400 ms/s | 40 | 11.8% | 83.9% | 7.5 ms |
| 100 / 80 ms/s | 40 | 31.8% | 58.7% | 16.3 ms |
| 100 / 80 ms/s | 10 | 2.4% | 0% | 6.8 ms |
| Hobby, 50 / 40 ms/s | 40 | 3.0% | 0% | 6.5 ms |
| Free, 25 / 20 ms/s | 40 | 3.1% | 0% | 5.1 ms |

The Free and Hobby budgets protect paying apps against 40 flooding apps. Twice
the Hobby budget, the first choice, protected them against 10, not 40. Two more runs, which other work on
the host disturbed, gave the same order. Without a flood nothing was skipped
or dropped. Production gateways have 16 processors and were not measured.

**Rejected.** Holding Free checks to a quarter of the in-path slots: paying
apps skipped almost nothing, but quiet Free apps skipped 38-64% of theirs during the
flood. Budgets alone protected both.

**Consequences.** On Free, `block` is best effort: past roughly 25 requests a
second, fewer with bodies, requests pass unchecked and are counted as skipped.
More Free apps flooding at once than measured can still fill the sampled-check
workers; `gateway_waf_inspections_total{outcome="dropped"}` shows it.

Release: no schema change, usual deploy order. Between the control plane's
release and the gateways', an N-1 gateway gives a new Free or Hobby rule the
full budget; rolling the gateways back brings that back for as long as it
lasts.
Tests: `TestPlanBudgets`, `TestSmallPlanPaysForCostlyCheck`,
`TestDecodeUsesPlanBudget`, `TestInlineDebtIsOneBurst` (pkg/edgewaf), `TestEdgeWAFPlanLimits` (pkg/api),
`TestWAFSamplePlan` (pkg/gateway),
`TestEdgeWAFLevelTwoRuleAfterDowngrade` (pkg/apid/apidserver).
