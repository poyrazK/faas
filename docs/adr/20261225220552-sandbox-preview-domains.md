# ADR-20261225220552: Sandbox previews on a customer's own domain

- **Status:** proposed (owner decisions, 2026-12-26: a wildcard for every sandbox first, then chosen names)
- **Date:** 2026-12-26
- **Amends:**
  - ADR-20261027090013 §11: a preview host may sit under a customer's domain, not only the platform's preview domain.
  - ADR-520: adds the delegated DNS-01 path its Consequences name as the follow-up, for preview domains only.
- **Builds on:** ADR-20261103163954 §3 (edgednsd's ACME client and sealed certificates), ADR-20261224140700 (IP allowlists on ports), ADR-167 (wildcard names and their conflicts).

## Context

A preview's address is `<port>-<sandbox id>.<platform preview domain>`. A customer who builds an app builder or an agent product shows that address to their own users, with our name in it. They want `<port>-<sandbox id>.preview.theirs.com`.

App wildcards (ADR-167) cannot carry this. They belong to one app, and under on-demand TLS (ADR-520) each hostname gets its own certificate, at most 40 new ones per registered domain a week. Every sandbox is a new hostname, so 40 sandboxes would use up the week.

## Decision

### 1. A preview domain

An account registers a domain, such as `preview.theirs.com`. It covers every sandbox of the account: `https://<port>-<sandbox id>.preview.theirs.com`.

- `POST /v1/sandbox-preview-domains {"domain": "preview.theirs.com"}` registers it and returns the DNS records to publish. `GET` lists or reads them with their state, `POST /v1/sandbox-preview-domains/{domain}/verify` checks now, and `DELETE` removes one.
- The customer publishes three records:

  | Record | Name | Value | Why |
  |---|---|---|---|
  | TXT | `_faas-verify.preview.theirs.com` | the domain's token | proves ownership |
  | CNAME | `*.preview.theirs.com` | the custom-domain target | sends traffic to the edge |
  | CNAME | `_acme-challenge.preview.theirs.com` | `<domain id>.<challenge zone>` | lets us renew the certificate |

- State: `pending` (a record is missing), `issuing` (records right, no certificate yet), `active`, `failed` (the last order failed; the reason is shown).
- Limits: `SandboxPreviewDomainsMax` = 0/0/2/10 by plan. Pro and Scale, like app wildcards (`WildcardDomainsAllowed`).

### 2. Who may hold a name

- Registering proves nothing, so several accounts may have the same domain `pending`. One account at a time may hold it verified (a unique index on verified rows). The TXT token differs per account.
- Refused: a platform domain or a name under or above one, a public suffix and a wildcard.
- Names are not checked against other accounts' app domains. Routing needs the session's own account to hold the domain, only names of the form `<port>-<sandbox id>` are taken, and the TXT record proves control of the exact name, so neither side can take the other's traffic.
- apid checks the records again daily. A domain whose TXT record has been gone or wrong for 7 days loses its verification, so a domain that changes hands cannot keep serving the old owner.

### 3. Routing

- gatewayd-internal reads the first label of a host. If it has the form `<port>-<sandbox id>`, it reads that session's route, which now carries its account's verified preview domains. The host is a preview only if the rest of it is one of them. Otherwise the request continues to app routing, as today.
- So a domain never serves another account's sandbox, and no list of domains is loaded or cached on its own. A removed domain stops within the 5 s route cache.
- Everything after that is unchanged: the IP allowlist, the token or public visibility, the rate limit and resume. A preview cookie stays host-only.
- The platform address keeps working. A port's answer adds `custom_urls`, one per active domain.

### 4. One wildcard certificate per domain

- edgednsd orders `*.preview.theirs.com` from Let's Encrypt with DNS-01. It writes the challenge at `<domain id>.<challenge zone>` in our zone, which the customer's CNAME delegates. We never hold a credential for their DNS.
- It orders only for a verified domain whose challenge CNAME resolves to that domain's own name. The domain id is random, so nobody can point a delegation at another account's order.
- It uses the CA's default profile, not the 6-day one of the apps domains (ADR-20261108100000): this key is opened on the control-plane edge only, never on a compute node. It renews 30 days before expiry. A failed order is retried after 1 h, doubling to 24 h, and at most `SandboxPreviewCertOrdersPerHour` (20) are started fleet-wide and 5 for one account, below the shared account's limits.
- The key is sealed to a new seal domain, `preview-tls`, that only the control-plane gatewayd-public opens. It does not use `edge-tls`, whose identity every compute edge holds.

### 5. Serving it

- Caddy stays the TLS terminator (ADR-520). The on-demand site gains `get_certificate http http://127.0.0.1:9092/v1/internal/tls/certificate`. gatewayd-public answers with the wildcard's chain and key from memory for a host exactly one label below an active domain, and `204` for anything else, which leaves the existing on-demand path as it is.
- Only loopback peers are answered: the reply holds a private key. It is never logged.
- Caddy does not cache what a manager returns, so it asks on each full handshake. The answer reads memory only. Certificates load at start, on a notification, and every 10 minutes.
- The on-demand ask refuses `<port>-<sandbox id>` hosts below a preview domain, so a missing wildcard never falls back to one certificate per sandbox.

### 6. Chosen names (second slice)

`POST /v1/sandboxes/{id}/ports` takes `hostname`, one label under one of the account's verified preview domains, such as `demo.preview.theirs.com`. The wildcard certificate already covers it. Left out, the port keeps its name; `""` releases it.

- A name belongs to one port at a time, and a port has one name. It cannot have the `<port>-<sandbox id>` form. A second live port asking for it gets 409 `sandbox_preview_hostname_taken`, naming the holder.
- The name goes with its port, by foreign key. A session that ended no longer holds its name: the next claim takes it over. A paused session keeps it.
- Create does not take `hostname`: a session that fails to start would hold it for nothing.
- Every request for an app passes the gateway's preview match, so a chosen name must not cost those requests a read. Gateways keep the list of domains that have names, renewed in the background every 5 seconds, and read a name only for a host right under one of them. The port's token, IP list and plan gate apply as on any preview host.
- A chosen name wins over an app that uses the same hostname. Whoever verified the preview domain controls the DNS zone above it.

### 7. Rollout

`FAAS_SANDBOX_PREVIEW_DOMAINS` (apid) starts off and registering is refused until it is on. Turn it on after gatewayd-public, every gatewayd-internal, edgednsd and the Caddy site carry the release. An older gateway sends such a host to app routing, which answers 404: closed, not open.

## Consequences

- **Cookies.** A sandbox runs untrusted code. On `preview.theirs.com` it receives every cookie the customer set for `.theirs.com`, and it can set cookies there. The docs, the CLI and the API answer say to use a separate domain, as we do for our own previews.
- Renewal depends on the customer keeping the challenge CNAME. If they remove it, the state shows `pending` and names the record. An email before expiry is a follow-up.
- Certificates for the names are public in Certificate Transparency logs, but only as `*.preview.theirs.com`: sandbox ids are not exposed.
- Traffic for custom previews enters at the control-plane edge, as custom domains do, not at the nearest compute edge.

## Rejected alternatives

- **An app wildcard domain that also serves previews.** It belongs to one app and hits the 40-names budget.
- **Certificates uploaded by the customer.** They must then handle renewal and hand us keys. Possible later for customers whose CA policy requires it.
- **The customer's DNS API token.** A credential for their whole zone, to write one record.
- **Cloudflare for SaaS.** ADR-520 removed that dependency for customer domains.
