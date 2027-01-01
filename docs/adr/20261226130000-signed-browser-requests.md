# ADR-20261226130000: A browser session can sign its requests

- **Status:** proposed
- **Date:** 2026-12-26
- **Related:** ADR-20261116182615 (browser sessions), ADR-20261214102716
  (request rules, whose request hook this uses), ADR-20261223213000 (sandbox
  identities, whose vsock command this copies)

## Context

A site that welcomes agents cannot tell a Gregale browser from anything that
copies its User-Agent, and bot protection refuses both. Web Bot Auth fixes the
first half: the browser signs its requests (RFC 9421) and the site, or the CDN
in front of it, checks the signature against a published key.

Owner decision, 2026-12-26: signing is opt-in per session, the key stays
outside the VM, and HTTPS is not decrypted to add the headers.

## Decision

1. **Opt-in.** `signed_requests: true` on `POST /v1/sandboxes` with
   `browser: true`, and on `POST /v1/browser-runs`. Reads show it; forks and
   resumed sessions keep it. Hobby, Pro and Scale have it
   (`SandboxBrowserSignedRequests`). Free does not: every signature speaks for
   the platform, and one abuser would cost every customer its standing.
2. **What is signed.** Each https page request, and what a page loads from its
   own origin (the request's `Referer` origin is its own). A header on a
   request to another origin would make the browser send a CORS preflight and
   break pages, so those go unsigned, as do plain http requests and requests
   that already carry a signature.
3. **Form.** `Signature-Agent`, `Signature-Input` and `Signature`, over
   `"@authority" "signature-agent"`, with `created`, `expires`, `keyid` (the
   JWK thumbprint), `alg="ed25519"`, a `nonce` and `tag="web-bot-auth"`.
   `Signature-Agent` is the bare string `"https://api.gregale.dev"`. The IETF
   draft has since moved to a dictionary, which Cloudflare, the verifier that
   matters today, does not accept yet.
4. **The key.** One Ed25519 key for the platform, on every vmmd and on apid.
   The browser asks for a signature with `gregale sign-request --authority
   HOST` on the session's vsock channel. vmmd takes the session from the
   channel and its opt-in from the database on each request, so a closed
   session or a held account gets no more. The guest never sees the key.
5. **The directory.** apid serves the public key at
   `/.well-known/http-message-signatures-directory` on the API host, signed
   with the key for that host only.
6. **Failure.** A request never fails for want of a signature. The browser
   waits up to 2 s for one, then sends the request unsigned, and asks that
   site's signature again after 10 s.

## Consequences

- A signature covers the site and not the path or the session, and is good for
  2 minutes. Code in the session, or the site itself, can reuse one on that
  site for that long. Covering the path would need a host round trip for every
  request.
- Everything a signed session does is done in Gregale's name. A site that
  blocks the key blocks every signed session, so an abusive account is held
  (ADR-20261223213000's account rule), and sessions that do not need signing
  should not ask for it.
- A signature says who is asking. It does not solve CAPTCHAs, and a site can
  still refuse.
- Chromium pauses each request of a signed session for the browser's helper,
  as it does with request rules.
- The key is shared by every compute node. Rotating it means installing a new
  one everywhere and registering again; requests are unsigned or unverified in
  between. A directory with two keys can come when that matters.

## Rollout

Dark behind `FAAS_SANDBOX_BROWSER_SIGNING` (apid). An older vmmd or schedd
drops the flag and the session browses unsigned. Turning it on needs the key on
every compute node and the control plane, and the owner to register the
directory with Cloudflare: docs/runbooks/SandboxSessionsSwitchOn.md, "Signed
browser requests".
