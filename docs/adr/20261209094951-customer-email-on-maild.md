# ADR-20261209094951: Customer email on maild

- **Status:** accepted (owner decisions 2026-12-09).
- **Date:** 2026-12-09
- **Amends:** ADR-1737 (internal mail service). maild was built as an
  operator-only pilot for Gregale's own mail. Its purpose is now customer
  email: one service that sends transactional email for every customer.
- **Builds on:** ADR-115 and ADR-136 (mail transport and suppression), the
  ADR-1737 family (producers, scheduling, pacing, relay backpressure, DKIM
  rotation, suppression controls, encryption rotation, restore recovery),
  ADR-20261207230000 (platform events on the event bus), ADR-1141 (workload
  identity)

## Context

Apps on Gregale cannot send email on their own today:

- Port 25 is closed on every plan. Ports 465 and 587 reach allowlisted
  destinations only (`docs/networking.md`).
- Gregale Auth sends through the customer's own Resend or Postmark key
  (`pkg/authsettings/email.go`). An Auth app without one sends no mail.

So every customer who wants a sign-in link, receipt or notification must
sign up with a third-party provider, store its key as a secret and allowlist
its host.

maild (`cmd/maild`, `pkg/internalmail`, merged dark in #4868) already has
most of the hard parts of a sending service:

| maild today | Customer feature |
|---|---|
| Namespaces that scope every row, lock and suppression | One namespace per customer |
| Producers with their own credentials, daily and pending caps, fair turns, rotation and suspension | Per-customer send limits and a kill switch |
| Domain authorization, staged DKIM rotation, recurring re-checks | Customer sending domains |
| Bounce and complaint suppression with reviewed release | Per-customer suppression lists |
| Durable event feed | Delivery events and webhooks |
| `send_at`/`expires_at`, idempotency keys, text and HTML | Send API |
| Encrypted bodies, bounded retention | Message log |
| Per-domain pacing, relay backpressure, pause/drain/cancel | Protecting shared IP reputation |

maild has never sent a real message. Production has no `faas-maild` unit, no
relay and no secrets. It is single-namespace: the operator sets the namespace
(`platform`) and a request never chooses it. It accepts at most 25
allowlisted recipients and 100 sends a day. Bounce reports come only from
the local Postfix.

## Decision

### 1. One sending service for every customer

A single maild deployment on the control plane sends for all customers.
There is no per-customer mail server or per-app sending stack.

```
app (compute node)
  │ HTTPS /v1/email/*  (API key, or workload identity through a binding)
  │ or SMTP on the instance's loopback (guest-init → the same HTTPS send)
  ▼
apid: auth, plan allowance, abuse limits, verified domain, metering
  │ Unix socket; namespace = the customer's account or org
  ▼
maild: durable queue, encryption, suppression, pacing,
       DKIM signature with the customer's domain key
  ▼
Postfix relay (bhs-1, sending only from dedicated IPs)
  │ SMTP :25 to recipient MX
  ▼
bounces/complaints ─► inbound bounce MX ─► maild feedback
events ─► platform event bus ─► webhooks, queues, functions
       └► meterd (billing)
```

apid is the only caller that may name a customer namespace. It derives the
namespace from the authenticated account or org, never from the request
body. Customers never reach the maild socket.

### 2. Scope: transactional email only

Customers may send transactional email: mail triggered by a user action or
an account event, such as sign-in links, verification, receipts and
notifications. Marketing and bulk mail (newsletters, broadcasts, purchased
or imported lists) are not allowed. The acceptable use policy says so, and
the abuse controls in §7 enforce it. The first release has no lists,
audiences, campaigns or unsubscribe management. Customers add their own
`List-Unsubscribe` header when they need one.

### 3. Sending domains

- **Production mail requires a verified customer domain.** The customer
  adds the domain and publishes the records Gregale shows:
  - Ownership: a `_gregale-mail.<domain>` TXT verification token.
  - DKIM: a CNAME per selector, `<selector>._domainkey.<domain>` →
    `<selector>.<domain id>.<key zone>`, where maild publishes the TXT key
    itself through a Cloudflare token scoped to the key zone. Rotation
    needs no customer change.
  - Bounce subdomain: an MX and an SPF record (`include:` of Gregale's SPF
    record) for `bounces.<domain>`, the return path. Envelope senders are
    `bounce+<id>@bounces.<domain>`, so the customer's root SPF record is
    never touched; DMARC passes on the aligned DKIM signature and relaxed
    SPF alignment.
  - DMARC: recommended, not required.
  The key zone should be a Cloudflare zone of its own (for example a
  delegated `dkim.mail.gregale.dev`), because a Cloudflare token cannot be
  scoped below a zone and `gregale.dev` also serves the API. maild refuses
  to publish any name outside the key zone either way.
  Verification uses the existing domain authorization and re-check code,
  made self-serve. A domain is owned by one account or org. A domain that
  fails a re-check stops new admission and keeps queued mail held.
- **A shared test domain.** Each account can send from its own subdomain
  of a Gregale test zone under `gregale.dev` without DNS work, only to the account's own
  verified email address, at most 50 emails a day (org members'
  addresses are a follow-up). This lets a customer try the API before setting up DNS. It never
  reaches third parties, so it cannot be used for spam.

### 4. Sending IPs and relay

- Postfix runs on bhs-1. It sends only from additional OVH IPs bound to the
  relay, each with its own PTR record. The control plane's own address
  never sends customer mail, so a blocklisted sending IP cannot affect the
  API or dashboard. The relay can move to dedicated relay nodes later
  without changing maild.
- Shared pools only at launch, chosen by trust:
  - `new`: accounts in their first weeks, accounts with low sending
    history, and the test domain.
  - `established`: accounts with a clean sending record.
  Dedicated IPs are not offered yet.
- An account moves to `established` once it is at least 30 days old and
  has had at least 1,000 emails delivered in the last 30 days with a bounce
  rate under 4% and a complaint rate under 0.08% (the warn thresholds in
  §7). Everything else, and all test-domain mail, uses `new`.
- Each new IP warms up on a hot-configured daily volume schedule: 200 on
  day 1, doubling each day until 50,000 a day (about day 9). Admission
  beyond the pool's current warm-up volume is queued, not refused, and
  expires with the message's `expires_at`.
- maild submits each pool's mail to its own local Postfix listeners, one
  per sending IP, round-robin; each listener's transport binds its IP
  (`smtp_bind_address`). No header-based routing.
- **Inbound bounce MX (owner decision 2026-12-09).** Postfix on the relay
  host listens on port 25 on the customer-mail IPs only, never on the
  control plane's own address. It is the one public listener besides
  `gatewayd-public` on that node, and it is mail-only: it accepts nothing
  but `bounce+<recipient UUID>@bounces.<domain>`, relays nothing, offers no
  authentication, and hands each message to a pipe separate from the
  trusted local-DSN pipe. maild records a remote bounce only when it is a
  delivery status report whose returned headers carry the Message-ID and
  recipient ID Gregale sent to that same recipient and address, from the
  same customer domain (the provider-feedback correlation). Anything else is
  discarded. A forged bounce therefore needs the recipient's own copy of the
  message, which every recipient has: an inbound bounce's code is prefixed
  `inbound_` (for example `inbound_dsn_5.1.1`), so it suppresses that
  address but never counts toward the sender's bounce rate or domain
  reputation.
- **Gregale's own platform mail stays on Resend.** maild does not carry
  verification, password reset, billing or security mail for Gregale
  accounts, so customer abuse can never block those. The per-message outbox
  ADRs under ADR-1737 stay dark and are not on this product's path.

### 5. Many namespaces in one process

maild changes from one configured namespace to a namespace per request:

- apid enrolls one producer per customer namespace on first use, and
  passes the namespace with every call over its service credential.
- Every per-namespace control that exists today applies to each customer:
  suppressions, daily and pending budgets, pacing, holds and retention.
- Workers claim fairly across namespaces, using the existing producer
  scheduling, so one customer's backlog cannot starve others.
- The `platform` namespace keeps its current meaning, with no customer
  traffic.

### 6. Interfaces (all in the first release)

- **HTTP API, SDK and CLI.** `POST /v1/email/messages` (send one message, with
  idempotency key, up to 10 recipients, maild's existing per-message limit), `POST /v1/email/batch`,
  domain routes (`/v1/email/domains`: add, show records, verify, remove),
  suppression routes, and a message log (`/v1/email/messages`, status per
  recipient). `gregale email send|domains|suppressions|messages`. Go,
  TypeScript and Python SDKs. The SDKs are generated from `api/openapi.yaml`, which
  documents `/v1/email/*`; like every preview capability, its methods reach the
  published SDKs when email moves to beta (ADR-20261023115741). Until then Go
  callers use `pkg/api`'s client.
- **Gregale Auth provider.** `gregale` joins `resend` and `postmark` in
  `authsettings.EmailProviders`. With it, an Auth app sends through
  customer email with no API key. It uses the customer's verified domain,
  or the test domain while none is verified. Decided for slice 6: choosing
  it (CLI or dashboard) also creates the Auth app's email binding in its
  environment and removes a stored `AUTH_EMAIL_API_KEY`. The template keeps
  `AUTH_EMAIL_FROM`, fetches a `gregale:email` token from
  `FAAS_WORKLOAD_IDENTITY_ENDPOINT` (cached until a minute before expiry) and
  posts to `$GREGALE_EMAIL_URL/messages`, falling back to the
  platform-injected `$GREGALE_API_URL/v1/email`.
- **App binding (keyless).** An app binds email the way it binds other
  resources. The app gets `GREGALE_EMAIL_URL` and authenticates with a
  workload identity token for the `gregale:email` audience. No API key is
  stored in the app's environment. Decided for slice 6:
  - *Opt-in per app and environment.* A binding is a
    `customer_email_bindings` row (app, environment), written only by apid
    through `PUT|DELETE /v1/email/bindings/{app}/{environment}` and
    `gregale email binding create|delete`. Production scopes are stored as
    `production`. An app without a binding in the environment its
    deployment runs is refused (`email_binding_missing`), so no app sends
    mail its owner did not opt in. Unlike `uses:` grants, a binding serves
    stage environments too, like keyless bucket bindings
    (ADR-20261208152756).
  - *What a token may do.* Send (`POST /v1/email/messages`,
    `POST /v1/email/batch`) and read the messages its own app sent and their
    events. maild records the sending app on each message
    (`internal_mail_messages.sender_app`, NULL for API-key sends) and lists
    only that app's messages for a token; another app's message answers as
    missing. Domains, suppressions, usage and bindings stay API-key routes.
    Every idempotency key a token sends (the header and each batch item's)
    is scoped to the app, so two apps of one account never replay each
    other's sends.
  - *Sender.* Any verified domain of the account (or the test domain); a
    binding does not pin a From domain.
  - *Variable.* `gregale email binding create` sets `GREGALE_EMAIL_URL`
    (the API's `/v1/email`) in the binding's environment unless
    `--no-env`. The app fetches its token from
    `$FAAS_WORKLOAD_IDENTITY_ENDPOINT?audience=gregale:email`.
- **Private SMTP submission.** guest-init in each app instance serves SMTP
  on the instance's loopback (`127.0.0.1:587`, `GREGALE_SMTP_URL`). It is
  never reachable from another VM, the node or the internet. Port 25 stays
  closed to apps.
  - *Where.* guest-init, not outboundd: the instance already holds the
    identity that sends, and the HTTP send path already does every check.
    No new host listener, wire format or vsock port.
  - *Path.* Each message is parsed and posted to
    `$GREGALE_EMAIL_URL/messages` with the instance's `gregale:email`
    workload token, so SMTP gets the binding check, limits, metering and
    message log of the HTTP API. TLS to apid uses the image's system roots,
    as workload object credentials do.
  - *Who.* Bound apps only. The server starts only when the workload's
    environment carries `GREGALE_EMAIL_URL` (https), so an app without a
    binding keeps port 587 for itself. A deleted binding answers
    `550 5.7.1 email_binding_missing`.
  - *Protocol.* Plain SMTP on loopback, no STARTTLS. AUTH PLAIN and LOGIN
    accept any credentials. Recipients from the envelope, at most 10. Apid
    refusals map to SMTP: 429, 401 and 5xx to 451 (retry), 402 and 403 to
    550, the rest to 554.
  - *Content.* Text, or text and HTML (`multipart/alternative`); a text
    part is required. Attachments and other parts are refused with 554.
    UTF-8, US-ASCII and ISO-8859-1; quoted-printable and base64. Reply-To,
    In-Reply-To, References and List-Unsubscribe(-Post) pass through.
  - *Retries.* `Message-ID` becomes the Idempotency-Key (hashed, `smtp:`
    prefix), which apid scopes to the sending app.

### 7. Abuse controls

- Sending requires a paid plan (Hobby, Pro or Scale) and a verified account
  email. Free accounts cannot send.
- New accounts start with a low daily limit that rises with clean history.
  A hot setting holds the schedule.
- Per customer, maild computes bounce and complaint rates over the last
  1,000 sends or 7 days, whichever is fewer. At 4% bounces or 0.08%
  complaints it mails the owner. At 8% bounces or 0.3% complaints it pauses
  the customer's namespace with the existing pause control, and a person
  must review before it resumes. The thresholds are hot settings.
- Signup and fraud signals (the CPU-abuse strikes and signup facts) feed the
  trust decision in §4 and can hold a namespace.
- Operators have a per-customer kill switch: suspend the producer, which
  holds queued mail and refuses new admission.
- Messages are checked for size, header injection and attachments of
  executable types. Content scanning beyond that is out of scope for the
  first release.

Decided for slice 4 (2026-12-09):

- The new-sender limit starts at 100 recipients on the first sending day and
  doubles on each later sending day up to the account's daily limit. While
  the customer is warned it does not grow. `customer_email_policy.ramp`.
- Rates count hard bounces (5.x.x) and complaints; at least 100 sends are
  needed before a customer is judged. `customer_email_policy.abuse`.
- At the warn level maild records a `warned` standing; apid emails the owner
  through Gregale's own mail (Resend) and shows the standing in
  `/v1/email/usage`. maild never mails customers about their own sending.
- Any active CPU-abuse strike or held account makes apid hold the customer's
  namespace (`held`): sends are refused (`email_held`) and queued mail waits
  until an operator resumes it.
- The kill switch is `mailctl tenants suspend`; paused, suspended and held
  customers resume only through `mailctl tenants resume` at the reviewed
  revision.

### 8. Delivery events

maild's event feed publishes customer-facing events on the platform event
bus (ADR-20261207230000): `gregale.email.delivered`,
`gregale.email.bounced`, `gregale.email.complained`,
`gregale.email.deferred`, `gregale.email.expired` and
`gregale.email.suppressed`. They follow that ADR's rules: IDs and small
facts only (message ID, recipient ID, domain, status code), never addresses
or content, kept only when received. Customers consume them through
outbound webhooks, queues or functions like any other platform event.

### 9. Billing

Email is a paid-plan feature: Free accounts get no email, including the
test domain. Each month Hobby includes 5,000 emails, Pro 50,000 and Scale
250,000 (one recipient is one email). Above it, meterd bills overage at $0.40 per
1,000 emails, subject to the account's budgets and spend caps. Test-domain
mail counts against a separate small daily limit and is not billed. The product joins
`pkg/productcap/catalog.json` as `email` at `preview` maturity.

### 10. Capacity

Three limits decide how much mail Gregale can send:

- **maild code today.** One delivery loop per process hands over at most one
  recipient per second (`Service.Run` ticks every
  `api.InternalMailPollInterval` = 1 s and calls `DeliverOne`), so about
  86,000 emails a day for all customers together, fewer when an SMTP
  handoff takes longer than a second. Slice 1 adds a configurable worker
  pool that claims in batches (`FOR UPDATE SKIP LOCKED` already allows it),
  with a target of 50 handoffs a second (over 4 million a day) per process.
- **Domain pacing.** The pilot default is one submission per 5 s per
  recipient domain per namespace: at most 17,280 a day from one customer to
  `gmail.com`. For customers the interval becomes a per-pool hot setting
  with a short burst allowance, and Postfix's own per-destination
  concurrency limits take over the protection role.
- **IP reputation.** This is the real ceiling for the first months. A new
  IP starts at a few hundred emails a day and roughly doubles each day with
  clean results. It reaches tens of thousands to about 100,000 a day after
  4 to 6 weeks. Gregale starts with 4 sending IPs (2 for the `new` pool,
  2 for `established`). That gives a few thousand emails a day in week 1
  and a few hundred thousand a day once warm. More IPs are added when the
  warm pools run above 70% of their daily volume.

The relay host has room: Postfix on bhs-1 can hand over far more than the
IPs can warm into, and each email costs maild a handful of Postgres writes.
bhs-1 already runs near its CPU count (load about 11 on 12 cores on
2026-12-09), so the relay moves to its own node before sustained volume
passes about 1 million emails a day.

## Consequences

- maild leaves "internal experiment" status. `docs/ops/internal-mail.md`
  becomes the operator guide for customer email, and a customer guide
  `docs/email.md` is added.
- New public surface: `/v1/email/*`, `gregale email`, SDK methods, the
  `gregale:email` audience, the `gregale` Auth provider and the
  `gregale.email.*` events.
- New infrastructure: extra OVH IPs with PTR records, the relay on bhs-1,
  the inbound bounce MX, the DKIM key zone and test zone DNS, and the
  warm-up schedule.
- The single-namespace pilot allowlist (`FAAS_INTERNAL_MAIL_ALLOWED_RECIPIENTS`)
  and the 100-per-day ceiling are replaced by per-customer plan and trust
  limits.
- Compliance: the acceptable use policy gains a transactional-only email
  section. The DPA and subprocessor list are updated if a provider is added
  for the inbound MX or IPs.
- The relay is a single point of failure until it moves to dedicated relay
  nodes. maild's Postgres leases already allow a second maild instance.

## Delivery slices

1. maild multi-namespace, a parallel delivery worker pool,
   `POST /v1/email/messages` and allowance metering, all behind a default-off
   `customer_email` flag.
2. Self-serve domains (records, verification, per-domain DKIM) and the
   `gregale.dev` test subdomain.
3. Relay on bhs-1 with dedicated IPs, the inbound bounce MX, trust pools and
   warm-up.
4. Abuse controls: trust limits, rate thresholds, automatic pause, kill
   switch.
5. Events on the bus, the message log, SDKs and CLI.
6. The Gregale Auth `gregale` provider and the keyless app binding.
7. Private SMTP submission in guest-init.
8. Preview on production for the owner account only, then a beta ADR.

## Rejected alternatives

- **A mail server per customer or per app.** Every customer would need
  their own IPs, PTR records, warm-up and reputation, and Gregale would
  still have to open port 25. One shared service is how SES, Resend and
  Postmark work and how maild is already built.
- **Sending from the control plane's own IP.** One blocklisting would
  affect the API and dashboard.
- **Moving Gregale's own mail to maild now.** It ties password resets to
  the reputation of customer traffic. It can be revisited on a separate,
  Gregale-only pool once customer email is proven.
- **Marketing email in the first release.** It needs list management,
  unsubscribe handling and separate pools, and is the main source of spam
  complaints.
- **Reselling a provider (SES or Resend) behind a Gregale API.** Faster to
  launch, but it repeats the per-message cost and gives up control of
  reputation, suppression and events that maild already has.
- **Dedicated IPs at launch.** Needs per-IP warm-up tooling and enough
  volume per customer to keep the IP warm. Deferred.
