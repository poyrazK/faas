# Add a web application firewall (WAF) to your app

A `waf` edge rule checks requests against the OWASP Core Rule Set before
they reach your app. It detects SQL injection, cross-site scripting, path
traversal, remote file inclusion, command injection, Log4Shell and
Spring4Shell style injection, prototype pollution, SSRF, scanners and header
injection. In block mode, a detected attack gets 403 and your app never
wakes. Every plan has WAF rules, on `*.gregale.app` and custom domains alike;
the plan sets [how many and how much traffic they check](#cost-and-speed).

## Start in observe mode

The `inspect-attacks` recipe adds one WAF rule on every path in observe mode,
which records detections and never blocks:

```sh
gregale edge rule recipe apply inspect-attacks --app my-api
```

Or create the rule yourself:

```sh
gregale edge rule create --app my-api --kind waf --match-host @app --match-path '/**'
```

Use `--match-host @app`. A WAF rule that names one host leaves the app's
other hosts, such as its `<slug>.gregale.app` address, unprotected.

## Review what it found

Let the rule run on real traffic for a while, then review its detections:

```sh
gregale edge rule waf review --app my-api
gregale edge rule events --app my-api --outcome detected
```

The review groups the last 7 days of detections by CRS rule and path, and
marks each group `likely_false_positive`, `likely_attack`, `excluded` or
`review`. Each event lists the request ID, method, path, client, user agent,
the CRS rule IDs that scored, the anomaly score and where in the request they
matched (`ARGS:q`, `REQUEST_HEADERS:x-api-version`, `REQUEST_BODY`). The
matched payload and the query string are never stored.

Exclude false positives before you block. See
[Fix WAF false positives](waf-false-positives.md).

## Switch to block

```sh
gregale edge rule update <rule-id> --kind waf --waf-mode block
```

Once a rule has run unchanged for a week, is at least 14 days old and its
review shows nothing that looks like a false positive,
`gregale edge rule suggest --app my-api` lists it under "WAF rules ready to
block". If the rule also covers your other apps or previews, their detections
count too.

| Mode | Headers and URL | Request body |
|---|---|---|
| `observe` (default) | sampled and reported | sampled and reported |
| `warn` | checked on every request; a detection adds `X-WAF-Warning: <rule id>` | sampled and reported |
| `block` | checked on every request; a detection gets 403 `waf_blocked` | sampled and reported, or checked in-path (below) |

Warn and block reach accounts one by one. Until they reach yours, setting
either mode returns 422 `edge_feature_unavailable`.

## What block mode covers

- The URL, query, headers and cookies of every matched request, up to 8 KiB
  of URL and 16 KiB of headers. A longer URL, a header value over 4 KiB or
  more than 16 KiB of headers counts as a detection.
- With in-path body checks, which reach accounts after strict inspection: the
  first 12 JSON values or form fields within the body's first 2 KiB. Until
  then, body detections are reported, not blocked.

An attack deeper in a body still reaches your app. Use parameterized queries
and output encoding in the app, and declare the body's shape with a
[`validate` rule](edge-request-validation.md), which checks the whole body.

## Cost and speed

Checks take about 1 ms of CPU per matched request, and more with a body. Each
app has a check budget per gateway, set by its plan:

| | Free | Hobby | Pro | Scale |
|---|---|---|---|---|
| WAF rules per app | 1 | 2 | 5 | 20 |
| `warn` and `block` checks, requests a second | about 25 | about 100 | about 500 | about 500 |
| Time for sampled checks, ms a second | 20 | 80 | 400 | 400 |
| Paranoia level 2 (observe) | No | No | Yes | Yes |

When the budget runs out, the rest pass unchecked and are counted as
`inline_skipped`: the WAF never slows your app down to keep up. A flood can
use up the budget on any plan, and soonest on Free, so a `block` rule is one
layer of protection, not the only one. Add a
[`throttle` rule](edge-rules.md) to limit how fast clients can send.

## Get alerts

On Pro and above, the `edge_waf_detections` alert preset notifies you of bursts of detections.
See [Alerts](alerts.md).

## Related

- [Fix WAF false positives](waf-false-positives.md)
- [Block bots and scrapers with a browser challenge](browser-challenge.md)
- [Security](security.md#web-application-firewall)
