# Security

Gregale isolates workloads in Firecracker-backed microVMs and applies tenant, network, and resource boundaries at the platform edge. You still own application authorization, dependency hygiene, and data classification.

Use scoped, expiring tokens; MFA for interactive accounts; secret storage for credentials; and digest-pinned images for production. Review [audit events](audit-log.md) after identity, billing, registry, or egress changes. Do not put secrets in source, logs, alert URLs, support tickets, or image layers.

## Guides

- [Add a web application firewall (WAF) to your app](waf.md)
- [Fix WAF false positives](waf-false-positives.md)
- [Block bots and scrapers with a browser challenge](browser-challenge.md)
- [Add security headers like HSTS and X-Frame-Options](security-headers.md)
- [Limit failed login attempts](login-rate-limits.md)
- [Block deploys that fail security checks](deploy-security-guard.md)
- [Read a deployment's vulnerability and secret scans](deploy-scans.md)

## App deploy guard

Every app exposes a read-only security posture report at
`GET /v1/apps/{slug}/security`. An administrator can set the deploy-time
policy through the same MFA-protected surface (or with
`gregale app <slug> security --security-policy=enforce`):

- `off` reports findings without affecting deploys (the default).
- `warn` keeps deploys flowing while making the policy explicit for staged
  rollout.
- `enforce` rejects new deploys while high-severity configuration findings
  remain, such as anonymous access or credentialed wildcard CORS.

The report also checks every currently live image for usable, digest-matched,
recent scanner evidence and flags missing, incomplete, stale, or blocking
results with `image_scan_*` finding codes.
These live-image findings stay visible during replacement deploys so a clean
image can be admitted to remediate the currently serving one.

For `enforce` apps, an image promotion also requires a fresh, complete scan
whose recorded image reference matches the deployment. Failed, incomplete,
unmatched, or high/critical/unknown-severity scan results fail the deployment
before snapshotting. This proves that the scanned artifact is the one being
promoted. Enforce mode also requires a trusted signature for OCI images, so a
clean image cannot be promoted when its publisher provenance is unknown. This
does not replace dependency patching or application review.

When a trusted publisher is removed or its key no longer validates a live
image, Gregale rechecks the active deployment and quarantines the enforce-mode
app instead of grandfathering the old provenance. A fresh image signed by an
active trusted publisher is required before recovery.

Use `gregale app <slug> security --posture` in CI before enabling enforcement.

## Optional pre-auth source limit

The gateway can rate-limit each client address after hostname routing and
before consumer-key lookup, JWT verification, body admission, or VM wake.

New apps start with this guard in `observe` mode at 10 requests/s and burst 20
per source, clamped to the plan's request rate and burst. Observe never rejects a
request, so check the recorded would-block traffic before switching to
`enforce`. `GET /v1/apps/{slug}/pre-auth-observations?range=24h` includes a
`suggestion` (`ready`, `review`, or `insufficient_data`), also shown on the
dashboard's pre-auth page. From the CLI:

```sh
gregale app my-api --pre-auth enforce                 # prints the 24h check first
gregale app my-api --pre-auth-rps 20 --pre-auth-burst 40
gregale app my-api --pre-auth off
```

To choose different values, or to opt out with `{"mode":"off"}`, set
`pre_auth_rate_limit` when creating the app or through
`PATCH /v1/apps/{slug}`:

```json
{"pre_auth_rate_limit":{"mode":"observe","requests_per_second":2,"burst":4}}
```

`observe` records requests that would exceed the source limit without
rejecting them. Change `mode` to `enforce` to return `429` with
`Retry-After: 1` and `x-faas-rate-limit-scope: pre-auth`. Set `mode` to `off`
to disable the guard. Apps created before the guard existed keep their stored
setting; on those apps the field is absent and the guard is disabled until set.
The rate and burst must be positive and no greater than the app plan's
request rate and burst.
If the app moves to a lower plan, the gateway clamps an existing setting to
the new plan ceiling.
To be notified when the guard blocks or would block a burst of requests,
enable the webhook-only [`pre_auth_pressure` alert preset](alerts.md).
`gregale edge rule summary --app my-api` shows pre-auth blocks alongside
validation failures and rejections by the other edge gates.

Up to 16 exact public method/path overrides can add stricter limits for
sensitive endpoints. For example, a login endpoint can allow fewer requests
from one source than the rest of the app:

```json
{"pre_auth_rate_limit":{"mode":"observe","requests_per_second":20,"burst":40,"routes":[{"method":"POST","path":"/login","requests_per_second":2,"burst":4}]}}
```

Each route has its own source bucket, while every request also consumes the
app-wide source bucket. Paths are matched before edge rewriting, after
normalizing the decoded URL path. Configure the path your public client sends;
route matching does not understand application route parameters. Route limits
return `x-faas-rate-limit-scope: pre-auth-route` when enforced. Shared NAT
addresses still share a bucket, so start in `observe` mode.

An exact route can opt into a fleet-wide request budget with
`"coordination":"central"`:

```json
{"pre_auth_rate_limit":{"mode":"observe","requests_per_second":20,"burst":40,"routes":[{"method":"POST","path":"/login","requests_per_second":2,"burst":4,"coordination":"central"}]}}
```

Central coordination uses one Postgres token consume per matching request.
The same trusted source and route map to the same bounded counter on every
replica. The gateway stores no raw IP address in that counter; it maps sources
to 1,024 deterministic shards per route. Colliding sources share allowance,
so an aggressive threshold can affect unrelated clients. Idle counters are
pruned after two hours. If the central store fails or is not configured, the
route falls back to its local source bucket and increments
`gateway_ratelimit_degraded_total{scope="preauth"}`. Other routes and the
app-wide source bucket remain local. Use the observe endpoint below before
enforcing a shared route budget.

For login or verification routes, a `failed_responses` budget can count only
application failures. Successful responses do not spend this budget:

```json
{"pre_auth_rate_limit":{"mode":"observe","requests_per_second":20,"burst":40,"routes":[{"method":"POST","path":"/login","requests_per_second":20,"burst":40,"failed_responses":{"failures_per_minute":5,"burst":3,"statuses":[401,403]}}]}}
```

The default counted statuses are `401` and `403`. Apps can select up to four
4xx codes except `429` to match their login response contract. Only proxied
application responses count: a gateway authentication denial, cached response,
or wake error does not. After the budget is spent, enforce mode returns a
`429` before authentication or VM wake, with
`x-faas-rate-limit-scope: pre-auth-failures` and a calculated `Retry-After`.
By default the budget is local to each gateway replica. Set
`failed_responses.coordination` to `"central"` for a fleet-wide budget on the
same exact route:

```json
{"pre_auth_rate_limit":{"mode":"observe","requests_per_second":20,"burst":40,"routes":[{"method":"POST","path":"/login","requests_per_second":20,"burst":40,"failed_responses":{"failures_per_minute":5,"burst":3,"coordination":"central"}}]}}
```

Central failure coordination checks one shared counter before compute on
each matching request, then records one token only after a selected proxied
application response. Concurrent failures can create bounded token debt, so
the next request remains blocked until it refills. The same verified source
and route map to one of 1,024 opaque source shards on every replica; no raw IP
is stored in the counter. Colliding sources and users behind a shared NAT
share allowance. Idle failure counters are pruned after seven days. A central
error falls back to the local source bucket, which continues recording
failures and remains active after recovery. This option is independent of the
route's request `coordination` setting. Observe mode records would-block
decisions while continuing to serve the route.

To observe distributed failures against the same application login target,
set `observe_targets: true` on a `POST` route with `failed_responses` and
`coordination: "central"`. On each selected failed response, the application
returns `X-Gregale-Abuse-Target` containing the 64-character lowercase hex
HMAC-SHA256 of the normalized submitted login identifier, using an app-owned
secret. Compute this for both existing and unknown users; conditioning the
header on account existence can create a timing-based account-enumeration
signal. Keep the HMAC key out of the request and response, and use the same
key across application replicas. The gateway removes this reserved response
header before it reaches the client. Gregale receives only an opaque digest;
it does not persist, log, or expose that digest or the raw identifier.
Responses without exactly one valid digest are counted as missing or invalid.
Successes and gateway-generated denials do not enter target counters.

The Node and Python SDKs provide `preAuthTargetDigest` and
`pre_auth_target_digest`, with `PRE_AUTH_TARGET_HEADER` for the header name.
Each helper accepts the app's already-normalized identifier and an app-owned
key of at least 32 bytes, then returns the required lowercase digest. Generate
the key randomly, keep it server-side, and share it across replicas. String
keys use UTF-8 bytes as supplied; a hex-encoded key is not decoded. Normalize
with the same rules used for account lookup, including unknown accounts. If
accounts are scoped by tenant, include the tenant in that normalized lookup
value, with an unambiguous encoding shared by every replica, so separate
tenants do not share a target signal. Attach the header
exactly once on selected failed login responses, regardless of whether the
account exists; never attach it to a successful response. Rotating the key
starts a new target history while old counters expire. See the
[Node](../sdk/node/README.md#login-target-observation) and
[Python](../sdk/python/README.md#login-target-observation) examples.

The gateway maps each valid target to two independent sets of 2,048 bounded
shared counters and spends one token per set on each selected failure. When
both sets exceed the configured `failed_responses` budget, it increments the
aggregate `target_threshold` observation. Collisions can produce false
signals, especially at high login volume; this is an approximate detection
signal, not an account-level quota. It never blocks or locks an account, even
when the pre-auth policy mode is `enforce`. Each valid failure uses two central
counter calls. If central coordination is unavailable, the signal uses
replica-local counters and records `target_fallback`.

Hobby and higher plans can opt into the `login_target_pressure` alert preset
after configuring `observe_targets`. The preset sends a signed webhook when
more than five aggregate `target_threshold` observations occur in 15 minutes;
its default cooldown is one hour. The app owner can adjust the cloned alert
rule's threshold and cooldown. The alert payload contains an
`observations_path` such as
`/v1/apps/my-app/pre-auth-observations?range=15m` for investigation. It never
contains the login identifier or its digest. The signal is approximate, so
review the observations and application login logs before changing policy.
The alert also includes `dashboard_path`, which opens the read-only pre-auth
protection view for the same app and window. The dashboard shows the current
policy, would-block response classes, target signals, and a distinct degraded
telemetry state. Select a window there to compare recent observations; a 2xx
response is only a possible false-positive signal.
This preset and metric support webhook notifications only; neither can run a
deployment action or lock an account. If Prometheus is unavailable, the alert
rule reports a degraded source and does not fire.

The optional `login_target_signal_health` alert watches for a missing or
invalid target digest after application changes. It evaluates the worst
observed route with at least 20 selected failures in 15 minutes and sends a
webhook when the gap exceeds 10%. Fewer failures leave the rule in `unknown`;
unavailable Prometheus data leaves it `degraded`. Neither case sends an alert
or establishes that the signal is healthy. It links to the same pre-auth
dashboard and cannot run a deployment action.

Before switching to `enforce`, read
`GET /v1/apps/{slug}/pre-auth-observations?range=1h` (available on every
plan). It returns one app policy, each configured route policy, each
configured failure budget, and each configured target observation.
`would_block` counts observe-mode requests that
crossed that policy's threshold; `result_2xx`, `result_3xx`, `result_4xx`,
`result_5xx`, and `result_unknown` classify those same requests' final gateway
responses. A `2xx` result is a possible false-positive signal, not proof of a
legitimate user. An app and its route can both register one request as a
would-block, so do not sum policy rows as unique requests. Route policy IDs
use fixed slots (`route_0` through `route_15`, with matching `failures_` and
`targets_` IDs),
so if routes are reordered or replaced during the requested time range, older
counts can refer to a previous configuration. Use a window after the last
policy edit. The response maps slots to the current configured paths; the Prometheus metric
`gateway_pre_auth_policy_shadow_total{app,policy,outcome}` uses only bounded
policy IDs, never client IPs or paths. Prometheus unavailability returns
`source: "degraded: ..."` and zero counts; these are unavailable data, not a
clean result. As with the limiter, measurements come from all gateway
replicas scraped by Prometheus. Enforcement is replica-local except for exact
routes that opt into central request or failed-response coordination.

The source is the client IP verified by the public gateway, which replaces
incoming `X-Forwarded-For` before passing the request to the internal gateway.
An enforce-mode app returns `403` when this trusted address is missing or
malformed. Source buckets are bounded to 1,024 per configured policy (the
app-wide policy, each route override, and each failure budget) and 65,536 per
gateway;
further addresses share that policy's overflow bucket until an inactive bucket can
be safely evicted.
The app-wide guard and default failed-response guard are local to each gateway
replica. Central failed-response coordination shares a bounded route budget
across replicas.
Existing app and account limits continue to cap aggregate request rates.
Shared corporate/NAT IPs also share a source bucket; use `observe` to choose
a suitable threshold.

`gateway_pre_auth_rate_limit_total{app,outcome}` reports `would_block`,
`blocked`, `route_would_block`, `route_blocked`, `failure_recorded`,
`failure_would_block`, `failure_blocked`, `central_fallback`,
`failure_central_fallback`, and `untrusted_source`
decisions without putting IP addresses or paths in metric labels.

## Security headers on your app

Your app controls its own security headers. When a response sets one of
the headers below, directly or through a `kind=headers` edge rule, Gregale
sends your value unchanged. When it sets none, Gregale adds a default:

| Header | Default on `<slug>.gregale.app` | Default on your custom domain |
|---|---|---|
| `Strict-Transport-Security` | `max-age=31536000; includeSubDomains` | `max-age=31536000` |
| `X-Content-Type-Options` | `nosniff` | `nosniff` |
| `Referrer-Policy` | `strict-origin-when-cross-origin` | `strict-origin-when-cross-origin` |
| `X-Frame-Options` | none | none |
| `Permissions-Policy` | none | none |

On a custom domain, HSTS does not include subdomains by default because
Gregale does not serve your other subdomains. Add `includeSubDomains` (and
`preload`) yourself once every subdomain serves HTTPS. Set `X-Frame-Options`
or a `Content-Security-Policy` `frame-ancestors` directive if your pages must
not be framed, and `Permissions-Policy` to restrict browser features.

```sh
gregale edge rule create --app my-api --kind headers --match-host @app --match-path '/**' \
  --headers-response-set 'X-Frame-Options:DENY'
```

`--match-path '/**'` applies the rule to every path; without it the rule
matches only the root path `/`. `--match-host @app` covers every host the app
serves, custom domains included.

Before 2026-10-09 these headers were fixed by the platform, including HSTS
with `includeSubDomains` on custom domains. Browsers that cached that HSTS
policy keep it until it expires (up to a year after their last visit).

## Web application firewall

A `kind=waf` edge rule checks matched requests against the
OWASP Core Rule Set for SQL injection, cross-site scripting, path traversal,
remote file inclusion, command injection, PHP, Node.js and Java injection
(Log4Shell, Spring4Shell), prototype pollution, SSRF, session fixation,
disallowed methods, scanners, and header injection. In `warn` and `block`
these check the URL, query and headers on every request. Protocol
enforcement (malformed requests) runs only on sampled requests, which under
`warn` and `block` means requests with a body or whose in-path check was
skipped, since the edge itself refuses most malformed requests. Methods other
than GET, HEAD, POST, OPTIONS, PUT, PATCH and DELETE (WebDAV's `PROPFIND`,
`PURGE`, `QUERY`) score as rule 911100, which `block` refuses: exclude 911100
on rules for apps that use them. It works the same on
`*.gregale.app` and on your custom domains. `observe`, `warn` and `block` at
paranoia level 1 are generally available on every plan; paranoia level 2 is in
preview on Pro and above and
runs in `observe` only. Warn and block reach accounts one by one as they
launch: until they reach yours, creating a rule in either mode, or switching
one to it, returns `422` with code `edge_feature_unavailable`, and existing
warn and block rules only observe.

The quickest start is the `inspect-attacks` recipe: one rule on every path
in `observe` mode, which records detections and never blocks.
`gregale edge rule suggest` (and the dashboard's "Suggested for this app")
offers it when your app takes POST, PUT, PATCH or DELETE requests or is being
probed by scanners. Once a WAF rule has run unchanged for a week, is at least
14 days old, and its review shows nothing that looks like a false positive,
the same places offer to switch it to block:

```
gregale edge rule recipe apply inspect-attacks --app my-site
gregale edge rule waf review --app my-site
gregale edge rule suggest --app my-site        # lists "WAF rules ready to block"
```

Strict inspection reaches accounts one by one too. It covers the in-path
PHP, Node.js, Java, prototype pollution, session fixation and method checks,
and URLs over 8 KiB counting as a detection (below). Until it reaches yours,
`warn` and `block` check SQL injection, cross-site scripting, path traversal,
remote file inclusion, command injection, scanners and header injection
in-path, on the first 8 KiB of the URL. The other families are still
sampled and reported. Once it does, a `block` rule may start refusing long
URLs and methods it passed before, so check your rule's `observe`
detections first.

The rule's `mode` decides what happens to a detection:

| Mode | Headers and URL | Request body |
|---|---|---|
| `observe` (default) | sampled and reported | sampled and reported |
| `warn` | checked on every request; a detection adds `X-WAF-Warning: <rule id>` to the response | sampled and reported; with in-path body checks, the first 12 fields are checked like headers |
| `block` | checked on every request; a detection is answered with `403` before your app wakes | sampled and reported; with in-path body checks, an attack in the first 12 fields is answered with `403` |

Checks include cookies. Apps on a `gregale.app` host share that domain with
every other customer's app, and any of their pages can set a cookie your
visitors' browsers then send to you, so an attack-shaped cookie planted that
way is blocked by a `block` rule like any other. A detection found only in
cookies never puts the client in a penalty box. Apps on a custom domain are
not affected.

A check scores up to 8 KiB of URL and query. A check's cost grows faster
than its input, so a longer one would let a few long requests a second use
up your app's check budget; `warn` and `block` count a URL over 8 KiB as a
detection (category `uninspected-uri`) without checking it, and it never puts
the client in a penalty box. Sampled checks, `observe` included, score its
first 8 KiB and report the URL as `uninspected-uri` too, so `observe` shows
what `block` would refuse. If your
app legitimately receives longer URLs, keep the rule in `observe` for those
paths, or send the data in a body.

A check also scores up to 16 KiB of request headers:
each header value up to 4 KiB, and headers in name order until the total is
reached. Header content past that is not inspected, which keeps one client's
oversized headers from slowing every other app's checks. Because a client
could pad its headers to hide an attack past that point, a `warn` or `block`
rule counts a request with a header value over 4 KiB, or more than 16 KiB of
headers, as a detection (category `uninspected-headers`). Cookies are measured
one by one, so a long `Cookie` header made of ordinary cookies is checked, not
refused: `block` answers
`403` and `warn` adds `X-WAF-Warning`. Such a request never puts the client in
a penalty box. If your app legitimately receives larger headers (very large
cookies or tokens), keep the rule in `observe` for those paths.

**`block` protects at most the first 12 fields of a request body.** In-path
body checks reach accounts one by one, after strict inspection. Until they
reach yours, an attack sent in a JSON or form body (how most API injection
arrives) reaches your app even under `block`: bodies are inspected off the
request path, after the request is served, and only a sample of them under
load, and body detections are reported, never blocked. Once they reach
yours, `warn` and `block` also check the body before your app wakes: its
first 12 JSON values or form fields, within its first 2 KiB. Your app still
receives the whole body. A gzip, deflate or br body is inflated and a
UTF-16 or other declared charset decoded before the check. Each checked field costs about 0.05 ms, so the
bound keeps the check within about 2 ms. Fields past the twelfth, content past
2 KiB,
gRPC streams to gRPC apps and WebSocket upgrades are still only sampled and
reported. A `block` rule with a penalty can box a client those sampled
detections name (see [Penalty box](#penalty-box)). Either way, protect body fields
in your app (parameterized queries, output encoding) and declare their shape
with a `kind=validate` rule, which the edge enforces on the whole body. In
`warn` and `block`, a request without a body is checked in-path only; it is
not also sampled. Checks on headers and the URL take about 1 ms of CPU
per matched request, and can add several milliseconds when the node is busy.
A node runs several checks at once, one per processor but one, and a check
that finds them all busy waits up to 1 ms for a free one. When your app's
check budget (roughly 25 requests per second on Free, 50 on Hobby and 500 on
Pro and Scale) runs out, or no check frees
within that wait, the rest pass unchecked and are counted as
`inline_skipped`; the WAF never slows your app down to keep up.

Start in `observe`, look for false positives, then switch to `block`. Use
`--match-host @app`: your app is always served at its own `<slug>.gregale.app`
address (and any companion hostnames) as well as its custom domains, and a
security rule that names one host leaves the others open. The CLI warns when a
WAF, challenge, IP, geo, JWT or other gate names a single host.

```sh
gregale edge rule create --app my-api --kind waf --match-host @app --match-path '/*'
gregale edge rule waf review --app my-api            # detections grouped by CRS rule and path, each assessed
gregale edge rule waf update <rule-id> --add 942100 --field ARGS:q --path /search  # silence a false positive in one field
gregale edge rule update <rule-id> --kind waf --waf-mode block --waf-exclude-rules 942100
```

`edge-rules waf-review` groups the last 7 days of detections (your plan's
event window caps it) by WAF rule, CRS rule, path and field, with IDs in paths
grouped together (`/orders/{id}`). Each group says `likely_false_positive`
(a known false positive from the table below, sent the way real users send
it: by at least 3 clients on 3 different networks, none of them sending most
of it, over at least 2 hours, and most of them tripping no other signature),
`likely_attack` (clients
flagged across many paths, as scanners are), `excluded`, or `review`. A
`review` group's reason says when several unrelated clients were flagged on
one path, which is how a false positive usually looks, but a few addresses
probing one endpoint look the same, so open its example requests before
excluding the rule. A known false positive without that evidence is also
`review`, and its reason says what is missing: one attacker sending SQL
injection to one endpoint trips the same signatures as a docs search. Each
group comes with an example request ID to look up. The dashboard's Edge rules
page shows the same review, with an Exclude button on `likely_false_positive`
groups only; exclude any other CRS rule with `gregale edge rule waf update`
after reading its example requests. `edge-rules waf-exclude` adds or removes
exclusions and keeps the rest of the rule. With `--field` and `--path` (the
button does this when the field is known) a CRS rule stays on for every other
field and path; without them it is off wherever the WAF rule applies. `edge-rules update --kind waf`
changes only the WAF settings whose flags you pass and keeps the rest; pass
a list flag empty (`--waf-exclude-rules ""`) to clear that list.

Each detection is also a security event, so you can see which request was
flagged and why. `gregale edge rule events --app my-api --outcome blocked`
(or `detected` for sampled requests, `warned` for warn rules) lists the
request ID, method, path, client and user agent, plus the CRS rule IDs that
scored, their attack categories, the anomaly score and where in the request
they matched (`ARGS:q`, `REQUEST_HEADERS:x-api-version`, `REQUEST_BODY`).
The matched payload and the query string are never stored; a field name
that may itself be attack text is shown as the variable alone (`ARGS`). Up to 10 detections per rule per
minute are kept, for 7 days; the Edge rules page in the dashboard shows the
same table. A WAF rule's ordinary matches are counted but not listed, since
every inspected request matches.

Some legitimate traffic is known to score as an attack at paranoia level 1.
Exclude these rule IDs on rules that match such routes, or narrow the rule's
`--match-path` so it skips them:

| Traffic | CRS rule IDs | Checked |
|---|---|---|
| GraphQL query in the URL with a field named like a SQL function (`user(id: 5)`) | 942190 | headers and URL, so `block` rejects it |
| GraphQL request bodies | 932235, 942290; 942190 for a field such as `user(id: 5)` | body (reported only, or refused by `block` with in-path body checks) |
| Prose with SQL keywords after a semicolon (`...; select one from the list`) | 942350 | body (reported only, or refused by `block` with in-path body checks) |
| Content that is SQL, HTML or code: a docs search, a CMS editor, a snippet tool | 942100, 941160 | URL and body |
| Text with shell commands: a README, a code snippet (`npm install && npm run build`) | 932125, 932230, 932235, 932250, 932260 | URL and body |

Exclude the shell command rules only for the field that takes such text
(`--field ARGS:json.body --path /api/posts`): excluding them everywhere turns
off most command-injection detection. A README and a command injection trip the
same rules, so the review marks a group `likely_false_positive` only when every
detection is in one query or body field on one path. Which of the five fire
depends on the commands shown, and less common commands can trip other 932
rules.

GraphQL endpoints can instead be scored by their values. On `/graphql`,
`/api/graphql` and any path in the rule's `graphql_paths`
(`--waf-graphql-paths /query`), the WAF replaces the query text (in the URL,
a JSON body or an `application/graphql` body) with the string values it
contains and keeps `variables` as sent, so the query's braces and field
names no longer score as SQL while an injection in a value still does.
Query text that is not valid GraphQL (a quote mark, a semicolon, a line
break inside a string), and a body with anything besides its JSON, are
scored as sent. The request's path decides, never its `Content-Type`. This is being rolled out per
account; until it reaches yours, exclude 942190, 932235 and 942290 on
GraphQL routes.

The WAF accepts any `Content-Type`, or none, and the methods GET, HEAD,
POST, OPTIONS, PUT, PATCH and DELETE; other methods score as rule 911100,
which `warn` and `block` check in-path (exclude it if your app serves
WebDAV or other methods).

`warn` and `block` run at paranoia level 1. Level 2 detects more and
produces more false positives; it is available in `observe` only. The
`edge_waf_detections` alert preset notifies you of bursts, and blocked
requests also count toward `edge_rejection_pressure`.

### Gregale emergency rules

When an exploit for widely used software is published, Gregale can add an
emergency rule (`GM-0001`, `GM-0002`, ...) that checks every app's requests
for it, on every plan and whether or not the app has a `waf` rule. A rule in
observe records its matches; a rule in block answers 403 naming the rule.
Gregale usually starts a rule in observe and blocks once it has checked the
rule does not catch normal traffic. The rules run before your app's own edge
rules. Rules that read the body check its first 64 KiB, however many fields
it has (unlike `kind=waf`'s 12 fields within 2 KiB above); content past
64 KiB is not checked. Both read the body as your app would: a gzip,
deflate or br body is inflated, and a body in another declared charset
(UTF-16, for example) is decoded, before it is checked; the bytes as sent
are checked too, in case your app does not decode them. A br body whose
window is over 4 MiB is checked only as sent, and decoding counts toward
your app's check budget. Your app still
receives the bytes the client sent.

Each client network (/24, IPv6 /48) gets a share of the checking time your
app has for these rules. While a rule in block applies to your app, a
network that sends more than its share gets 429
`waf_emergency_network_limited` with `Retry-After: 1`, so a flood cannot
carry an exploit past the check. During a flood, all the /48s of one IPv6
/32 share four networks' worth. If your own backend sends thousands of
requests a second to the app from one network, turn the rule off for that
app (below).

Matches appear in `gregale edge rule events` and the WAF review as
"Gregale emergency rule GM-NNNN". List the active rules, how often each
matched your app's requests (observed or blocked, over `--window` 1h, 24h or
7d) and what your app excludes:

```
gregale edge rule emergency list --app my-api --window 7d
```

Open a rule's example requests in the WAF review:

```
gregale edge rule waf review --app my-api --rule GM-0001
```

If a rule refuses requests your app needs, turn it off for that app; the
change reaches every gateway within seconds:

```
gregale edge rule emergency disable GM-0001 --app my-api
gregale edge rule emergency enable GM-0001 --app my-api
```

An app can turn off at most 50 rules; rules Gregale has since removed do
not count. A turned-off rule does not protect that app, so patch the
affected software instead. Turning a rule off or on also empties the app's
edge response cache.

The list shows the rules the gateways run. A new or changed rule reaches
every gateway within seconds; if the gateways cannot load a change, they keep
running the rules they had, and so does the list. A rule that reads
request bodies sees them only on accounts where in-path body inspection for
WAF rules has been released, as for your own `waf` rules.

## Browser challenge

A `kind=challenge` edge rule keeps scripts and scrapers off browser pages.
An app can have 3 on Hobby, 10 on Pro and 25 on Scale; Free has none.
Challenge rules reach accounts one by one as they launch: until they reach
yours, creating one or switching one on returns `422` with code
`edge_feature_unavailable`, and existing challenge rules challenge nobody.
A matched request without a valid pass never reaches your app:

- A page load gets a short page that does a small calculation in the
  browser (a proof of work, tens to a few hundred milliseconds by default),
  then reloads the page with a signed pass cookie. No third-party script is
  involved, so it works the same on custom domains.
- Any other request (an API call, an image, a script without the pass) gets
  `403` with code `challenge_required`.
- Requests with a verified API key, consumer key or JWT are never
  challenged, so API clients keep working.

The pass lasts an hour by default (`pass_ttl_seconds`, 5 minutes to 24
hours) and is tied to the browser's address range (the IPv4 /24 or IPv6 /48
it comes from) and its User-Agent. A pass copied out of the network it was
earned on is refused, but the gateway keeps no record of passes: until it
expires, a pass works for any client in the same address range that sends
the same User-Agent, such as other machines behind one office or carrier
NAT, or a bot farm in one hosting range that solved once. A challenge
raises the cost of automation; it does not tell people apart. Keep
`pass_ttl_seconds` short on paths under attack, and pair the rule with a
`throttle` rule keyed by client address when one range keeps coming back.
It covers
the whole host: one pass lets the browser through every challenge rule on
that host, including paths a route rule sends to another of your apps, but
not on your other hosts.

Calls from a page on another site work when they carry a verified JWT, API
key or consumer key: the gateway answers their CORS preflight itself, without
allowing cookies, so the browser sends the call, and your app's own CORS
headers still decide whether the page may read the answer. A cross-site call
that relies on cookies cannot pass a challenge, because the pass cookie is
not sent across sites, and the challenge page cannot load inside a frame on
another site. Leave such paths out of the rule.

Start in
log mode to see what the rule would challenge, and add a `verified_bot
missing` condition so search engine crawlers still reach your pages:

```sh
gregale edge rule create --app my-site --kind challenge --match-host @app \
  --match-path '/*' --match '{"field":"verified_bot","op":"missing"}' --mode log
gregale edge rule update <rule-id> --mode enforce
```

`--challenge-difficulty` (10 to 22, default 16) sets how much work a browser
does; each step doubles it. At the default, a laptop solves the page in a
fraction of a second, and an older mid-range phone in about a second. At
22, that phone takes 15-20 seconds, so keep high values for attacks.
`--challenge-pass-ttl` (300 to 86400 seconds) sets how long a pass lasts.

Under attack the difficulty can rise on its own. Set
`--challenge-max-difficulty` above the difficulty, and while the rule serves
far more challenge pages than usual (more than four times its usual rate,
and more than 60 a minute on one gateway) the difficulty rises by 2 bits a
minute, up to that cap, then falls back as the load eases. Visitors who
already hold a pass are not affected. The edge-protection summary shows how
many pages were served at a raised difficulty. An update replaces the
whole challenge action, so pass every setting you want to keep:

```sh
gregale edge rule update <rule-id> --kind challenge --challenge-difficulty 16 \
  --challenge-max-difficulty 20 --challenge-pass-ttl 3600
```

Visitors need JavaScript. Without it the page asks them to turn it on and
shows a reference (the request ID) to send you. Look it up to see their
address, then exempt it with a condition on the rule, such as
`{"not":{"field":"client_ip","op":"in_list","list":"office-ips"}}`:

```sh
gregale edge rule events --app my-site --request-id <reference>
```

An enforced challenge rule records what it did as security events, with
the client's address, country, User-Agent and path: `challenged` (the page
was served), `rejected` (a request that was not a page load got `403`),
`solved` (a browser earned a pass) and `failed` (a solution was refused: a
forged token, one carried to another machine, or too little work). Visitors
who already hold a pass or a verified credential are counted, not recorded.
In log mode the rule's matches appear as `logged` events instead.

```sh
gregale edge rule events --app my-site --outcome rejected
```

## Attack mode

Attack mode is one switch for when an app is flooded from too many
addresses for rules to keep up. While it is on, every request to every host
of the app is challenged the way a `kind=challenge` rule challenges it,
including requests a `route` rule serves on another app:

- Browsers solve the short check once and continue for an hour.
- Verified search crawlers and requests with a verified API key, consumer
  key or JWT pass straight through.
- Every other client gets `403` with code `challenge_required`. That
  includes scripts, uptime checks and webhooks from other services, so
  switch it off once the attack is over.

Attack mode is released account by account: until your account is
included, switching it on returns `422` with code `edge_feature_unavailable`
(switching it off always works), and an attack mode left on challenges
nobody. Once released, it is available on every plan, including Free, and does not count against
the app's edge-rule limits. It always ends on its own after the time you
choose, from 15 minutes to 24 hours (one hour by default). Switching it on
again while it is on moves the end.

```sh
gregale edge rule attack-mode set on --app my-site --for 1h
gregale edge rule attack-mode set --app my-site       # is it on, and until when
gregale edge rule attack-mode set off --app my-site
```

The dashboard's Edge protection panel has the same switch. Attack mode
appears in the rules list as an app-wide challenge rule managed by attack
mode. It cannot be edited there, a rule-set rollback leaves it alone, and
deleting it switches attack mode off. Its challenges are counted in the
edge protection summary and recorded as challenge security events. To keep
part of an app open during an attack, use a challenge rule on the paths
under attack instead.

## AI crawlers

AI companies crawl the web for three reasons, and edge rules can treat each
differently:

| Purpose | What it fetches for | Examples |
|---|---|---|
| `training` | pages to train models on | GPTBot, ClaudeBot, CCBot, Bytespider, meta-externalagent, Amazonbot |
| `search` | an AI search index | OAI-SearchBot, Claude-SearchBot, PerplexityBot |
| `assistant` | a page a user asked an assistant about | ChatGPT-User, Claude-User, Perplexity-User, MistralAI-User, DuckAssistBot |

The edge protection summary (`gregale edge rule summary`, or the Edge
protection panel) shows how many requests each AI crawler made, whatever
your rules did with them.

The summary counts requests that reach Gregale. A hosting front that blocks
crawlers before Gregale can prevent a per-app allow policy from taking effect;
those requests do not appear in the summary. A Cloudflare 403 without a
Gregale trace ID should be checked against the front's bot settings by the
operator.

AI crawler conditions are released account by account: until your
account is included, creating a rule that tests them returns `422` with
code `edge_feature_unavailable`, and existing ones never match. The
request counts above are shown either way.

The quickest control is the **Control AI crawlers** recipe. By default it
blocks training crawlers and leaves AI search, assistants, search engines
and people alone. Like every recipe it starts in log mode, so you see what
it would block first:

```sh
gregale edge rule recipe apply control-ai-crawlers --app my-site
gregale edge rule recipe apply control-ai-crawlers --app my-site --set purposes=all --set action=challenge
```

For your own rules, conditions can use three fields:

- `ai_crawler`: the AI crawler the User-Agent names, such as `gptbot` or
  `claudebot`.
- `ai_crawler_purpose`: `training`, `search` or `assistant`.
- `verified_ai_crawler`: the crawler, set only when the request comes from
  the IP ranges its operator publishes. OpenAI, Perplexity, DuckDuckGo and
  Mistral publish ranges. Crawlers that do not, such as ClaudeBot and CCBot,
  are never verified.

Anyone can send any User-Agent. Blocking by `ai_crawler` also blocks
scrapers that pretend to be a crawler, which is usually what you want. To
let a crawler through, or to block only impersonators, also test
`verified_ai_crawler`:

```sh
# Block anything that claims to be GPTBot but is not from OpenAI's ranges.
gregale edge rule create --app my-site --kind ip --match-host @app --match-path '/**' \
  --ip-deny 0.0.0.0/0 --ip-deny ::/0 \
  --match '{"all":[{"field":"ai_crawler","op":"eq","value":"gptbot"},{"field":"verified_ai_crawler","op":"missing"}]}'
```

Published ranges are refreshed every 12 hours and stop counting after 7
days without a refresh. The same ranges let Googlebot, Bingbot and
Applebot verify as `verified_bot` without a DNS lookup.

## Penalty box

An edge rule judges each request on its own: a scanner refused at
`/wp-login.php` simply tries `/.env` next. A **penalty** makes a rule keep
refusing a client after it has caught it. Once the rule has refused the
same client a number of times, every request from that client to your app
is refused for a while, whatever path it asks for.

Penalties work on rules that refuse clients: `ip` and `geo` rules,
`throttle` rules (a client that keeps hitting the limit) and `waf` rules in
block mode. They are released account by account: until your account is
included, adding a penalty, or switching on a rule that has one, returns
`422` with code `edge_feature_unavailable`, and existing penalties box
nobody while the rules themselves keep refusing.

```sh
# Block anyone who probes a scanner path from the whole app for 30 minutes.
gregale edge rule recipe apply block-scanner-paths --app my-site --set penalty_minutes=30 --enforce

# A sign-in throttle that boxes a client for 15 minutes after 5 refusals in a minute.
gregale edge rule update <rule-id> --penalty-for 15m --penalty-after 5 --penalty-within 1m

# Remove the penalty; clients it holds are let go on their next request.
gregale edge rule update <rule-id> --clear-penalty
```

A boxed client gets `403` with code `penalty_box`, naming the rule, and a
`Retry-After` header saying when it ends. Penalties last from 1 minute to
24 hours.

Some details to know:

- The client is its IP address. For IPv6 it is the whole /64, which one
  machine can rotate through.
- Many people can share one address (offices, mobile carriers). A threshold
  above 1 and a short penalty keep one of them from locking out the rest.
- A page on another site can make its visitors' browsers request your app,
  including URLs your rules refuse. A box made only from such cross-site
  requests lasts at most a minute, whatever the penalty says; one refusal
  that did not come from another site gives it the full penalty.
- A box made on one edge node holds on every node within about a second,
  and survives a restart. Each node counts refusals toward a box on its
  own, so a client spread over several nodes can be refused a few more
  times before its first box.
- Removing the penalty, disabling the rule, or switching it to log mode lets
  its clients go. A log-mode rule never boxes anyone.
- A `waf` rule in block mode refuses only what its in-path check sees: with
  in-path body checks, the first 12 fields of the (inflated) body. Once
  sampled detections are released to your account (after in-path body
  checks), an attack the rule let through (past those
  fields, or when the check was skipped under load)
  that the sampled check finds later also counts as a refusal, so a client
  that keeps sending one is boxed. Its request was already served; the box
  refuses the ones after it. Only sampled requests are checked, so under
  load this can take more attempts. Detections only in cookies or in an
  oversized URL never count.
- The edge protection summary shows how many clients were boxed and how many
  of their requests were refused.
- Each box is also an event, from the request that tipped the client in:
  `gregale edge rule events --app my-site --outcome boxed` lists the
  address, path and User-Agent, so you can tell a scanner from a customer.
  Events are sampled (up to 10 boxes per rule per minute on each edge node)
  and kept for 7 days.

## Outbound connections and DNS

Workloads reach the internet by name. Outbound TCP is allowed only to addresses
the workload resolved through the platform's DNS resolver in the last 10 to 60
minutes, depending on the record's TTL. To connect to a fixed IP address (for
example a database without a hostname), add it to the app's egress allowlist.
Lookups of known abuse infrastructure, such as mining pools, return NXDOMAIN.

## Abuse tooling

Every image build is scanned for abuse tooling before it runs. Images that
carry a cryptocurrency miner, a mass port scanner, a flood tool or a phishing kit
fail to deploy with `image_abuse_detected`, and the error names the rule and
file. Mining pool addresses and proxy or tunnel servers are recorded for review
but do not block the deploy.

## Quarantine recovery

When an enforce-policy app is parked after live security evidence regresses,
`GET /v1/apps/{slug}/security` reports the quarantined deployment and digest.
While it is quarantined, the deployment does not boot from any source: public
traffic, service-to-service calls, crons, warm floors, prewarm, warm pools and
app tasks are all refused with `security_posture_blocked`.
After deploying a newer image, use `POST /v1/apps/{slug}/security/recover` with
that deployment id. Recovery restores traffic only when every live canary has
fresh, complete, digest-matched scan evidence with zero high, critical, or
unknown findings. The operation requires deploy-write scope and MFA and emits
an audit event when the app returns to `active`.

After recovery, enforce-mode apps keep a bounded security-evidence lease. A
lightweight sweep checks the live deployment between full rescans and
parks the app if the evidence expires, the image digest changes, scanner
metadata becomes invalid, or the result contains a blocking finding. The
quarantine audit and notification include the specific evidence reason.

Report a suspected vulnerability through the security contact listed in [security.txt](security.txt). Include a minimal reproduction and affected resource ids, but never include live credentials or customer data. Gregale will acknowledge receipt and coordinate a safe disclosure window.
