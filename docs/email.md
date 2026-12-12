# Email

> Preview. Email is available on Hobby, Pro and Scale once it is enabled for
> your account. The API and `gregale email` are the first release; SDK
> methods follow.

Gregale sends transactional email for your apps from your own domain:
sign-in links, receipts, notifications and other mail a user's action
triggers. Marketing and bulk mail (newsletters, broadcasts, imported lists)
are not allowed.

You don't need an email provider account, an API key from one, or an
egress allowlist entry. Gregale signs each message with your domain's DKIM
key and tracks delivery per recipient.

## Try it with the test domain

Every account has a test domain on `gregale.dev` that needs no DNS work:

```bash
curl -X POST https://api.gregale.dev/v1/email/test-domain \
  -H "Authorization: Bearer $GREGALE_API_KEY"
```

The response has the domain's `name`, already verified. Send from any
address on it, for example `hello@<name>`. Test mail goes only to your
account's own verified email address, at most 50 emails a day, and counts
toward your allowance. To email anyone else, add your own domain.

## Add and verify a domain

```bash
curl -X POST https://api.gregale.dev/v1/email/domains \
  -H "Authorization: Bearer $GREGALE_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"name": "shop.example"}'
```

The response lists the DNS records to publish at your DNS provider:

| Record | Type | Purpose |
| --- | --- | --- |
| `_gregale-mail.<domain>` | TXT | Proves you control the domain. |
| `<selector>._domainkey.<domain>` | CNAME | Points at the DKIM key Gregale hosts, so Gregale can rotate it without another DNS change. |
| `bounces.<domain>` | MX | Sends bounces back to Gregale. |
| `bounces.<domain>` | TXT | SPF for the bounce address. Your root SPF record is not touched. |
| `_dmarc.<domain>` | TXT | Optional. Recommended if you don't have a DMARC policy yet. |

Messages are signed with your domain's DKIM key and sent with a
`bounces.<domain>` return path, so they pass DMARC for your domain. When
the records are live, verify the domain:

```bash
curl -X POST https://api.gregale.dev/v1/email/domains/$DOMAIN_ID/verify \
  -H "Authorization: Bearer $GREGALE_API_KEY"
```

A domain sends only after it is verified. `GET /v1/email/domains` lists your
domains, and `DELETE /v1/email/domains/{id}` stops sending from one.

## Send a message

```bash
curl -X POST https://api.gregale.dev/v1/email/messages \
  -H "Authorization: Bearer $GREGALE_API_KEY" \
  -H "Content-Type: application/json" \
  -H "Idempotency-Key: order-1042-shipped" \
  -d '{
    "from": "Shop <orders@shop.example>",
    "to": ["buyer@example.org"],
    "subject": "Your order shipped",
    "text": "Order 1042 is on its way.",
    "html": "<p>Order 1042 is on its way.</p>"
  }'
```

- `from` must be an address on one of your verified domains.
- `to` takes up to 10 recipients. Each recipient is one email.
- `text` is required; `html` is optional. Text and HTML together may be up
  to 256 KiB.
- Send the same `Idempotency-Key` when you retry. Without one, every
  request is a new message.

The response (`202 Accepted`) has the message ID and each recipient's
status. `GET /v1/email/messages/{id}` returns the current status and
`GET /v1/email/messages/{id}/events` the delivery events.

### Send a batch

`POST /v1/email/batch` sends up to 100 messages in one request (4 MiB at
most). Each message needs its own `idempotency_key`, so retrying a whole
batch sends nothing twice:

```bash
curl -X POST https://api.gregale.dev/v1/email/batch \
  -H "Authorization: Bearer $GREGALE_API_KEY" \
  -H "Content-Type: application/json" \
  -d '{"messages": [
    {"idempotency_key": "order-1042-shipped", "from": "orders@shop.example",
     "to": ["buyer@example.org"], "subject": "Your order shipped", "text": "Order 1042 is on its way."},
    {"idempotency_key": "order-1043-shipped", "from": "orders@shop.example",
     "to": ["other@example.org"], "subject": "Your order shipped", "text": "Order 1043 is on its way."}
  ]}'
```

The response (`200 OK`) lists one result per message, in request order:
`message` when it was accepted, or `error` (a problem with the codes below)
when it was refused. A refused message doesn't stop the others.

## Send from an app without an API key

Bind email to an app and its instances send with their workload identity
instead of a stored API key:

```bash
gregale email binding create --app web                          # production
gregale email binding create --app web --env staging    # one more environment
```

The binding sets `GREGALE_EMAIL_URL` on the app; it applies from the next
deployment or restart. In the app, fetch a token for the `gregale:email`
audience from the workload identity endpoint and send with it:

```js
const id = await fetch(`${process.env.FAAS_WORKLOAD_IDENTITY_ENDPOINT}?audience=gregale:email`).then((r) => r.json());
await fetch(`${process.env.GREGALE_EMAIL_URL}/messages`, {
  method: "POST",
  headers: { Authorization: `Bearer ${id.access_token}`, "Content-Type": "application/json", "Idempotency-Key": `welcome-${user.id}` },
  body: JSON.stringify({ from: "hello@shop.example", to: [user.email], subject: "Welcome", text: "Thanks for signing up." }),
});
```

- A binding serves one environment. An instance of another environment, or
  of an app without a binding, is refused with `email_binding_missing`.
- The token sends single messages and batches, and reads the messages its
  own app sent: `GET $GREGALE_EMAIL_URL/messages` lists only those, and
  another app's message answers `404`. Domains, suppressions and usage need
  an API key.
- `from` can be any verified domain of the account.
- `gregale email binding list --app web` lists the bindings and
  `gregale email binding delete --app web` removes one. Removing it stops the
  app sending at once; `GREGALE_EMAIL_URL` stays set until you unset it.

### Send over SMTP

A bound app can also hand mail to a private SMTP server inside its own
instance, so frameworks and libraries that only speak SMTP work unchanged.
When `GREGALE_EMAIL_URL` is set, Gregale sets
`GREGALE_SMTP_URL=smtp://127.0.0.1:587`:

```js
import nodemailer from "nodemailer";
const smtp = nodemailer.createTransport(process.env.GREGALE_SMTP_URL);
await smtp.sendMail({ from: "hello@shop.example", to: user.email, subject: "Welcome", text: "Thanks.", html: "<p>Thanks.</p>" });
```

- The server listens on the instance's loopback only, without TLS. Any
  username and password are accepted, or none; the instance's identity
  sends the message.
- Each message goes through the same API send as above, with the same
  limits and checks, and shows in the message log. Without a binding for
  the environment the server answers `550 5.7.1 email_binding_missing`.
- Bodies are text, or text and HTML (`multipart/alternative`). A text part
  is required. Attachments and other parts are refused with `554`.
- Recipients come from the envelope, so Cc and Bcc work: at most 10 per
  message. From, Subject, Reply-To, In-Reply-To, References and
  List-Unsubscribe are taken from the headers; other headers are dropped.
- A retry of the same `Message-ID` does not send twice.
- Rate limits and outages answer `451`, which mailers retry.
- `binding create --no-env` leaves both variables unset and no SMTP server
  runs.

## Message log

`GET /v1/email/messages` lists your messages newest first, each with its
recipients' status. Page with `limit` (up to 100) and the `next` cursor as
`after`; `status` (for example `bounced`) keeps messages with a recipient in
that status.

## Delivery events

Delivery outcomes are published on your [event bus](events.md#platform-events)
as source `gregale.email`: `email.delivered`, `email.bounced`,
`email.complained`, `email.deferred`, `email.expired` and `email.suppressed`.
Subscribe to them, or start a workflow from them, like any other platform
event. They carry the message ID, recipient ID, sending domain and a status
code, never an address or content; they are kept only when something
receives them.

## Suppressions

Gregale stops sending to an address that hard-bounces (`bounced`) or
reports your email as spam (`complained`), and to addresses you suppress
yourself (`manual`), for example after an unsubscribe. Sends to a suppressed
address are skipped with status `suppressed`.

```bash
# List
curl https://api.gregale.dev/v1/email/suppressions -H "Authorization: Bearer $GREGALE_API_KEY"
# Suppress an address
curl -X POST https://api.gregale.dev/v1/email/suppressions \
  -H "Authorization: Bearer $GREGALE_API_KEY" -d '{"address": "someone@example.org"}'
# Send to it again (a fixed mailbox, a mistaken entry)
curl -X POST https://api.gregale.dev/v1/email/suppressions/release \
  -H "Authorization: Bearer $GREGALE_API_KEY" -d '{"address": "someone@example.org"}'
```

A spam complaint is never released (`409 email_suppression_protected`).
Releasing addresses that keep bouncing raises your bounce rate; see
[sending standing](#new-senders-and-sending-standing).

## From the CLI

`gregale email` covers the same API:

```bash
gregale email domain create --test
gregale email send --from you@your-test-domain --to you@example.org --subject "Hello" --text "It works."
gregale email domain create shop.example
gregale email domain verify DOMAIN_ID
gregale email message list --status bounced
gregale email message events MESSAGE_ID
gregale email suppression list
gregale email suppression create someone@example.org
gregale email usage
```

`gregale email send --batch messages.json` sends a JSON array of messages
(or `{"messages": [...]}`), each with its own `idempotency_key`. Add
`--json` before the command for machine-readable output.

## Allowance

| Plan | Emails included each month |
|---|---|
| Free | none |
| Hobby | 5,000 |
| Pro | 50,000 |
| Scale | 250,000 |

The month is the UTC calendar month. `GET /v1/email/usage` shows your plan's
allowance and how many emails you have sent this month and today. During
the preview a send past the allowance is refused with
`429 email_allowance_reached`. Extra emails at $0.40 per 1,000 come with
billing for email.

## New senders and sending standing

New senders start with a daily limit of 100 emails. It doubles on each
later day you send, up to the account's normal daily limit, as long as your
bounce and complaint rates stay low. `daily_limit` in `GET /v1/email/usage`
shows today's limit.

Gregale watches hard bounces and spam complaints over your last 1,000 emails
(or 7 days, whichever is fewer, once at least 100 were sent). `standing` in
`GET /v1/email/usage` shows the result:

| `standing.state` | When | Effect |
|---|---|---|
| `ok` | Rates are low. | None. |
| `warned` | 4% hard bounces or 0.08% complaints. | Gregale emails the account owner; the daily limit stops growing. |
| `paused` | 8% hard bounces or 0.3% complaints. | New sends are refused and queued email waits until Gregale reviews the account. |
| `suspended`, `held` | Gregale stopped sending, or the account is under review. | As `paused`. |

To recover from a warning, remove addresses that bounce, send only to people
who asked for your email, and include a working unsubscribe link where it
applies. Contact support to have a paused account reviewed.

## Limits and errors

| Status | Code | Meaning |
|---|---|---|
| 402 | `plan_feature_gated` | The Free plan doesn't include email. |
| 429 | `email_allowance_reached` | This send would pass the month's allowance. |
| 429 | `email_rate_limited` | The daily or pending limit is reached; retry later. |
| 429 | `email_daily_ramp` | A new sender's daily limit is reached; retry tomorrow. |
| 403 | `email_paused` | Sending is paused for this account; see `standing` in the usage. |
| 403 | `email_held` | Sending is held while the account is under abuse review. |
| 403 | `email_binding_missing` | The app sending with its workload identity has no email binding in its environment. |
| 400 | `email_batch_size` | A batch has no messages or more than 100. |
| 409 | `email_suppression_protected` | A spam complaint suppression can't be released. |
| 404 | `email_not_found` | No such domain, message or suppressed address in this account. |
| 400 | `email_refused` | The request was invalid, for example a `from` address on an unverified domain. |
| 503 | `email_unavailable` | Email is not available right now; retry later. |
