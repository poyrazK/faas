# ADR-20261129074240 · The sign-up record keeps the visitor address the web tier vouches for

- **Status:** accepted; amendment 1 accepted (owner 2026-11-29); amendment 2
  accepted (owner 2026-12-25) and replaces decisions 1, 2 and 4 and the rollout
- **Date:** 2026-11-29
- **Amends:** ADR-20261113160000 decision 1 (the sign-up record's client
  address is `middleware.ClientIP`).
- **Relates to:** ADR-070 (the edge pins one trusted `X-Forwarded-For` hop),
  ADR-20261114174600 (held-account links by sign-up network).

## Context

The account abuse audit of 2026-11-29 found `account_signup_facts.signup_ip`,
and the `country`, `asn` and `asn_org` derived from it, useless for browser
sign-ups. Every browser sign-up (methods `password`, `github`, `google`)
records an Amazon address (AS16509) whose country follows the person's rough
region (DE, US, BR, GB, SG); the owner's own browser sign-ups from Turkey show
DE/Amazon. Sign-ups that reach apid directly (`anonymous` from the CLI,
`magic_link` opened from the email) record the real ISP (TurkNet, TR).

The dashboard (faas-web) is a static site on Vercel. Its `vercel.json`
proxies `/signup`, `/login`, `/auth/*`, `/v1/*` and the other auth paths to
`https://api.gregale.dev`, and the GitHub and Google callbacks are
`/v1/auth/{github,google}/callback`, so a browser sign-up travels
browser → Vercel → Cloudflare → gatewayd-public → apid. Cloudflare's
`CF-Connecting-IP` is Vercel's egress, which gatewayd-public pins as the one
`X-Forwarded-For` apid trusts. The address apid records is the Vercel region
nearest the visitor, never the visitor.

Vercel forwards the visitor's public address to an external origin in
`X-Real-IP`, but anyone can send `X-Real-IP` to `api.gregale.dev` directly.
A trusted-proxy address list cannot tell the two apart: Vercel's egress is
not a fixed list on our plan, and Cloudflare sits between Vercel and the
edge, so the peer is Cloudflare either way.

## Decision

1. **The web tier authenticates itself.** Every faas-web route that proxies
   to `api.gregale.dev` sets `X-Gregale-Web-Proxy-Secret` with a Vercel route
   transform whose value is the Vercel environment variable
   `GREGALE_WEB_PROXY_SECRET`. The transform's `set` replaces any value a
   visitor sends.
2. **apid believes `X-Real-IP` only with that secret.** apid reads the same
   secret from `FAAS_WEB_PROXY_SECRET` (`/etc/faas/sealed.env`, at least 32
   bytes; shorter is logged and ignored). Its outermost handler
   (`pkg/apid/webproxy`) removes `X-Gregale-Web-Proxy-Secret` from every
   request, matching or not, so the secret never reaches a handler, a log or
   a further hop. When the secret matches (constant-time) and `X-Real-IP`
   holds exactly one public unicast address, that address is the request's
   vouched visitor address. A missing, repeated, malformed, private,
   loopback or link-local value is ignored.
3. **Only the sign-up record uses it.** `account_signup_facts.signup_ip`, and
   so its country, network owner and the held-account network links that
   read it, take the vouched visitor address when there is one and
   `middleware.ClientIP` otherwise. Rate limits, the sign-up network caps,
   `sessions.issued_ip`, new-sign-in notices and audit rows keep
   `middleware.ClientIP` unchanged.
4. **Either side unset is today's behaviour.** Without the apid secret no
   forwarded address is believed; without the Vercel variable the header
   carries the unexpanded `$GREGALE_WEB_PROXY_SECRET`, which never matches.
   Rotating the secret leaves a window in which the two differ and sign-ups
   record the edge address, as before.

## Consequences

- New browser sign-ups record the visitor's address, country and network
  owner; abuse review and held-account linking see real networks. Before
  this, a held account that signed up in a browser linked every later
  browser sign-up that left Vercel from the same /24.
- Existing rows cannot be backfilled: no store kept the visitor address
  (`sessions.issued_ip` carries the same Vercel egress). Browser sign-ups
  recorded before the rollout keep AS16509 and a region-level country;
  abuse checks must not read those as VPN or cloud sign-ups.
- The web tier joins the hops whose forwarded client address apid believes,
  for this one purpose. Anyone holding the secret could choose the address
  their own sign-up records; nothing else reads it, so it grants no access
  and lifts no limit. The secret lives only in sealed.env and Vercel's
  encrypted environment.
- This relies on Vercel replacing a visitor-supplied `X-Real-IP`, which its
  rewrite documentation describes as the visitor's public address. Rollout
  checks it: a sign-up sent to `https://gregale.dev/v1/auth/signup` with a
  forged `X-Real-IP` must record the sender's real address.
- Follow-ups, each its own change: the sign-up network caps (browser
  sign-ups from one Vercel region share one address and network budget
  today), the auth failure limiter, `sessions.issued_ip` and new-sign-in
  notices could use the same vouched address.

## Rollout

Any order is safe; nothing changes until both sides hold the same secret.

1. Ship apid with this change.
2. Generate a secret (`openssl rand -hex 32`), add
   `FAAS_WEB_PROXY_SECRET=<secret>` to `/etc/faas/sealed.env` on the control
   plane and restart apid through the normal release path.
3. Set `GREGALE_WEB_PROXY_SECRET` to the same value in the faas-web Vercel
   project (Production), then deploy the faas-web `vercel.json` change.
4. Verify with one browser sign-up (the record shows the real ISP) and one
   forged-`X-Real-IP` sign-up through gregale.dev (the record shows the
   sender's real address), then delete both test accounts.

## Alternatives

- **A trusted-proxy address list.** Vercel's egress is not a fixed list
  without its Enterprise Secure Compute, and the edge's peer is Cloudflare.
- **Resolve the visitor in gatewayd-public for every apid request.** Changes
  every consumer of the client address at once (rate-limit buckets, sign-up
  caps, sign-in notices, audit), which is customer-visible. It can follow
  once the record has proved the header in production.
- **Send the browser to `api.gregale.dev` directly.** Moves session cookies
  and CORS for the whole dashboard, far beyond a data fix.

## Amendment 1 (2026-11-29): per-address limits behind a flag

The same egress problem bends every per-address limit. All browser sign-ups
leaving one Vercel region shared one daily sign-up budget per address and
per /24, all browser sign-in failures in a region shared one 10-a-minute
auth bucket, and one network's failed passwords against an email paused
that email's sign-ins for every browser in the region. One person could
exhaust a region's budget and lock out everyone behind the same egress,
while the limits never saw the visitor.

1. `FAAS_WEB_PROXY_TRUST_LIMITS=1` (with `FAAS_WEB_PROXY_SECRET`) makes the
   vouched visitor address also key per-address rate limits. The webproxy
   middleware records it with `middleware.WithRateLimitClientIP`, and
   `middleware.RateLimitClientIP` (the limiter's default key function)
   prefers it to `ClientIP`. That covers every `AuthLimit` limiter in apid
   (the shared API, dashboard and CLI auth buckets, sales intake, export
   and domain-create limits), the sign-up address and network caps, and
   the failed-password per-network budget.
2. The failed-login audit row (`EmitFailedLogin`) records the same address,
   so the rate-limit bucket and the audit surface stay in sync, as
   `middleware.ClientIP`'s contract requires. Every other audit row,
   `sessions.issued_ip`, session binding and new-sign-in notices keep
   `ClientIP`.
3. The flag is off by default. Rollout step 4's check, that Vercel
   replaces a visitor-supplied `X-Real-IP`, must pass first, because with
   the flag on a forged `X-Real-IP` that got through would also choose a
   rate-limit key. Without the secret nothing changes, flag or not.

Consequences: with the flag on, each browser visitor gets its own sign-up
and auth-failure budget, as a direct API caller already does. A signup farm
behind one Vercel region can no longer spend everyone's budget, but it is
also no longer throttled as one address; the per-network caps and the fleet
cap (`SignupAccountsPerDay`) still bound it. Turning the flag off restores
the edge keys at once; in-memory buckets simply start fresh under the new
keys.

## Amendment 2 (2026-12-25): Cloudflare vouches for the visitor, not Vercel

The secret was set on both sides on 2026-12-25 and the rollout check failed.
Two sign-ups through gregale.dev, one plain and one with forged address
headers, both recorded Amazon (AS16509); no forged value was recorded. The
headers that reached apid show two wrong assumptions:

- **`X-Real-IP` never arrives.** Cloudflare drops it in front of
  `api.gregale.dev`, on requests from Vercel and on direct ones alike.
- **Vercel does not know the visitor.** gregale.dev is itself proxied by
  Cloudflare, so a browser request travels browser → Cloudflare → Vercel →
  Cloudflare → apid. Vercel's peer, and so its `X-Vercel-Forwarded-For`, is
  a Cloudflare address. Only the first Cloudflare hop knows the visitor.

The check also showed that a header of our own name passes every hop, and
that Vercel answers for gregale.dev when addressed directly, past
Cloudflare. A client doing that had Vercel's transform add the secret next
to an address header the client chose. Vercel must therefore not add it.

1. **Cloudflare sets both headers.** A Request Header Transform Rule on the
   gregale.dev zone, for host `gregale.dev` and the paths Vercel proxies to
   apid, sets `X-Gregale-Visitor-IP` to `to_string(ip.src)` and
   `X-Gregale-Web-Proxy-Secret` to the shared secret. "Set" replaces
   whatever the visitor sent. Vercel forwards both unchanged.
2. **faas-web adds nothing.** Its `x-gregale-web-proxy-secret` transforms
   and the Vercel variable `GREGALE_WEB_PROXY_SECRET` go away. A client that
   reaches Vercel directly has no secret, and its record keeps the edge
   address. The one proxied route that leaves our systems (`/gust/*`, to
   PostHog) deletes both headers, in case the rule is ever widened.
3. **apid believes `X-Gregale-Visitor-IP` only with the secret.** The checks
   of decision 2 are otherwise unchanged. `X-Real-IP` is no longer read, and
   apid removes both headers from every request.
4. **A Cloudflare address list is not enough.** Accepting the address
   because Vercel's peer was Cloudflare would trust anyone who leaves
   through Cloudflare's own ranges, such as a WARP client.
5. **Amendment 1's flag waits for the new check** (step 5 below).

Consequences: the secret is readable by anyone who can view the zone's
rules, instead of sitting in Vercel's encrypted environment. Holding it
allows choosing the address of one's own sign-up record and, with the flag,
one's own rate-limit key; it grants no access. Without the rule, or with a
different secret, sign-ups record the edge address, as today.

Rollout, in this order:

1. Merge the faas-web change. From then on Vercel no longer adds the secret.
2. Release apid with this amendment.
3. Put a new secret in `/etc/faas/sealed.env` and restart apid. Older Vercel
   deployments still add the first one, so it must not be reused. Delete the
   Vercel variable.
4. Create the Cloudflare rule with the new secret. Expression:

   ```
   http.host eq "gregale.dev" and (
     starts_with(http.request.uri.path, "/v1/") or
     starts_with(http.request.uri.path, "/auth") or
     starts_with(http.request.uri.path, "/login") or
     starts_with(http.request.uri.path, "/signup") or
     starts_with(http.request.uri.path, "/oauth") or
     starts_with(http.request.uri.path, "/cli-auth") or
     starts_with(http.request.uri.path, "/dashboard/"))
   ```

5. Check three sign-ups: a plain one and one with a forged
   `X-Gregale-Visitor-IP`, both through gregale.dev, must record the sender's
   real address; a forged one sent to Vercel past Cloudflare must record the
   edge address. Only then consider `FAAS_WEB_PROXY_TRUST_LIMITS=1`.
