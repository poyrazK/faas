# Email

> Preview. Email is available on Hobby, Pro and Scale once it is enabled for
> your account. The API below is the first release; the CLI, SDK methods
> and delivery webhooks follow.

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

## Limits and errors

| Status | Code | Meaning |
|---|---|---|
| 402 | `plan_feature_gated` | The Free plan doesn't include email. |
| 429 | `email_allowance_reached` | This send would pass the month's allowance. |
| 429 | `email_rate_limited` | The daily or pending limit is reached; retry later. |
| 400 | `email_refused` | The request was invalid, for example a `from` address on an unverified domain. |
| 503 | `email_unavailable` | Email is not available right now; retry later. |
