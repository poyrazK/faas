# Block bots and scrapers with a browser challenge

A `challenge` edge rule makes browsers solve a short proof of work before
they reach your pages. People barely notice it; scripts and scrapers that
cannot run it are refused at the edge, so they never wake your app. There is
no CAPTCHA and no third-party script, so it works the same on custom domains.

An app can have 3 challenge rules on Hobby, 10 on Pro and 25 on Scale. Free
has none.

## Add a challenge

Start in log mode to see what the rule would challenge. The condition keeps
verified search engine crawlers, such as Googlebot and Bingbot, unchallenged:

```sh
gregale edge rule create --app my-site --kind challenge --match-host @app \
  --match-path '/**' --match '{"field":"verified_bot","op":"missing"}' --mode log
gregale edge rule update <rule-id> --mode enforce
```

The `challenge-path` recipe does the same for one path, such as a sign-in
page and the form it posts to:

```sh
gregale edge rule recipe apply challenge-path --app my-site --set path=/login
```

Challenge rules reach accounts one by one. Until they reach yours, creating
or enabling one returns 422 `edge_feature_unavailable`.

## What visitors see

- A page load gets a short page that does a small calculation in the
  browser, tens to a few hundred milliseconds by default, then reloads the
  page with a signed pass cookie.
- Any other request without a pass (an API call, an image, a script) gets
  403 `challenge_required`.
- Requests with a verified API key, consumer key or JWT are never
  challenged, so API clients keep working.

Visitors need JavaScript. Without it, the page shows a reference (the request
ID) they can send you. Look it up to find their address:

```sh
gregale edge rule events --app my-site --request-id <reference>
```

## Set the difficulty and pass length

```sh
gregale edge rule update <rule-id> --kind challenge --challenge-difficulty 16 \
  --challenge-max-difficulty 20 --challenge-pass-ttl 3600
```

- `--challenge-difficulty` (10 to 22, default 16): each step doubles the
  work. At 16 a laptop solves it in a fraction of a second and an older phone
  in about a second; at 22 that phone takes 15 to 20 seconds.
- `--challenge-max-difficulty`: under a flood (more than four times the
  rule's usual rate, and more than 60 challenge pages a minute on one
  gateway), the difficulty rises by 2 a minute up to this cap, then falls
  back. Visitors who already hold a pass are not affected.
- `--challenge-pass-ttl` (300 to 86400 seconds, default 3600): how long a
  pass lasts.

An update replaces the whole challenge action, so pass every setting you
want to keep.

## What a pass proves

A pass is tied to the browser's address range (IPv4 /24 or IPv6 /48) and its
User-Agent. Until it expires, it works for any client in that range with the
same User-Agent, such as other machines behind one office NAT, or a bot farm
in one hosting range that solved once. A challenge raises the cost of
automation; it does not tell people apart. Keep passes short on paths under
attack, and add a [rate limit](edge-rate-limits.md) keyed by client IP when
one range keeps coming back.

## Paths to leave out

A cross-site call that relies on cookies cannot pass a challenge: the pass
cookie is not sent across sites, and the challenge page cannot load in a
frame on another site. Calls from other sites that carry a verified JWT, API
key or consumer key work. Leave cookie-based cross-site paths and webhook
endpoints out of the rule.

## See what it did

```sh
gregale edge rule events --app my-site --outcome rejected
```

Outcomes are `challenged` (the page was served), `rejected` (a request that
was not a page load got 403), `solved` (a browser earned a pass) and `failed`
(a solution was refused, such as a forged token or one carried to another
machine).

## Related

- [Add a web application firewall to your app](waf.md)
- [Rate limit an API without changing code](edge-rate-limits.md)
- [Security](security.md#browser-challenge)
