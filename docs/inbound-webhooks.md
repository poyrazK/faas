# Durable inbound webhooks

Gregale can accept a webhook while your app is scaled to zero. It verifies the
provider request, writes it to the durable invocation queue, and returns `202
Accepted`. The scheduler then wakes the app and POSTs the provider JSON payload
to the configured path. Failed deliveries use the existing async retry and
dead-letter lifecycle. An explicitly bound workflow callback is completed
directly instead of creating an app invocation.

Use an inbound webhook endpoint to receive Stripe webhooks or any other signed
webhook. The providers are `stripe`, `generic`, `standard_webhooks` (Standard
Webhooks and Svix), `github` and `shopify`. Inbound webhooks are available on
the Hobby, Pro, and Scale plans.

## Generic provider

A `generic` endpoint accepts any sender that signs its requests the Gregale
way. Its `signing_secret` must be at least 32 bytes. Each request carries:

- `X-Gregale-Event-ID`: the sender's unique event id (repeats are accepted
  once and answered `"duplicate": true`)
- `X-Gregale-Event-Type`: the event type, for example `order.paid`
- `X-Gregale-Timestamp`: Unix seconds, within 5 minutes of Gregale's clock
- `X-Gregale-Signature`: `sha256=` and the hex HMAC-SHA256, keyed with the
  signing secret, of `timestamp + "\n" + event_id + "\n" + event_type + "\n"`
  followed by the raw body

```python
mac = hmac.new(secret, f"{ts}\n{event_id}\n{event_type}\n".encode() + body, hashlib.sha256)
headers["X-Gregale-Signature"] = "sha256=" + mac.hexdigest()
```

A function declares one in code with
`webhooks: [{ name: "generic", provider: "generic", signingSecretEnv: "GENERIC_WEBHOOK_SECRET" }]`
(`gregale add function NAME --trigger webhook` writes it); `gregale deploy`
prints the endpoint URL once.

## Standard Webhooks, GitHub and Shopify

These providers sign deliveries their own way. Gregale checks the signature
with the endpoint's signing secret, takes the event id and type from the
delivery, and rejects a bad signature with `400 inbound_webhook_bad_signature`
naming the signature header that did not verify.

| Provider | Signing secret | Event id (deduplicated) | Event type |
|---|---|---|---|
| `standard_webhooks` | The sender's `whsec_...` secret (the base64 of 24 to 64 bytes) | `webhook-id` | The payload's `type`, for example `invoice.paid` |
| `github` | The webhook's secret | `X-GitHub-Delivery` | `X-GitHub-Event`, plus `.` and the payload's `action` when it has one: `pull_request.opened`, `push` |
| `shopify` | The app's client secret | `X-Shopify-Webhook-Id` | `X-Shopify-Topic` with `/` as `.`: `orders/create` arrives as `orders.create` |

- **Standard Webhooks** checks `webhook-signature` (`v1,<base64>`; any of
  several space-separated signatures may match) over `id.timestamp.body`, and
  refuses a `webhook-timestamp` more than 5 minutes from Gregale's clock. Svix
  sends the same headers with an `svix-` prefix; both are accepted.
- **GitHub** checks `X-Hub-Signature-256`. Set the webhook's content type to
  `application/json`. GitHub's **Redeliver** keeps the
  `X-GitHub-Delivery`, so redelivering one Gregale already accepted is
  answered `"duplicate": true`; one Gregale refused is accepted.
- **Shopify** checks the base64 `X-Shopify-Hmac-Sha256`. A Shopify payload
  does not name the store it came from, so Gregale passes Shopify's delivery
  headers to your app under an `X-Gregale-Webhook-` prefix:

  | Shopify sends | Your app receives |
  |---|---|
  | `X-Shopify-Shop-Domain` | `X-Gregale-Webhook-Shopify-Shop-Domain` |
  | `X-Shopify-Topic` | `X-Gregale-Webhook-Shopify-Topic` |
  | `X-Shopify-API-Version` | `X-Gregale-Webhook-Shopify-Api-Version` |
  | `X-Shopify-Event-Id` | `X-Gregale-Webhook-Shopify-Event-Id` |
  | `X-Shopify-Triggered-At` | `X-Gregale-Webhook-Shopify-Triggered-At` |

  Read the store from `X-Gregale-Webhook-Shopify-Shop-Domain`. The signature
  header is not passed on. Shopify signs only the body, so these values are
  what the sender put on the delivery, as they are when Shopify calls an app
  directly. `X-Shopify-Webhook-Id` is the delivery's
  `X-Gregale-Webhook-Event-Id`.

GitHub and Shopify sign no timestamp, so a captured delivery could be sent
again. Its event id is already recorded, so Gregale answers it as a duplicate
and does not deliver it twice. They also sign only the body, not the delivery
id, so someone who has a signed delivery (for example from GitHub's delivery
log) can resend it under a new `X-GitHub-Delivery` or `X-Shopify-Webhook-Id`
and it is delivered again. Gregale does not deduplicate on the body, because
genuinely separate events can be byte-identical (Shopify's `shop/redact` is the
same on every uninstall). If a handler must not run twice for the same change,
make it idempotent on a field of the payload, such as the order id.

The event type is what a stored workflow binding's event type matches, so a
binding for `pull_request.*` starts a run for every pull request action.

## Create an endpoint

```http
POST /v1/apps/my-api/inbound-webhooks
Authorization: Bearer fp_live_...
Content-Type: application/json

{
  "name": "stripe-primary",
  "provider": "stripe",
  "signing_secret": "whsec_...",
  "delivery_path": "/internal/stripe"
}
```

The response contains `endpoint_url`. Copy that URL into Stripe when creating
the webhook destination. The URL is shown only in the create response; Gregale
stores only a hash of its token. The Stripe signing secret is sealed and never
returned.

```json
{
  "id": "...",
  "name": "stripe-primary",
  "provider": "stripe",
  "delivery_path": "/internal/stripe",
  "enabled": true,
  "signing_secret_masked": "***",
  "endpoint_url": "https://api.gregale.dev/v1/hooks/gwh_..."
}
```

To see what a sender's requests look like before you build the receiver,
point it at the free [webhook tester](https://gregale.dev/tools/webhook-tester) first.

## Delivery

After Stripe's signature verifies and the event is durable, Stripe receives:

```http
HTTP/1.1 202 Accepted
Content-Type: application/json

{
  "receipt_id": "...",
  "status": "accepted",
  "duplicate": false,
  "accepted_at": "2026-09-22T15:30:00Z"
}
```

Your app receives a `POST` at `delivery_path` with the Stripe JSON payload.
Gregale adds these headers:

- `X-Faas-Invocation-Source: inbound_webhook`
- `X-Gregale-Webhook-Provider: stripe`
- `X-Gregale-Webhook-Event-Id: evt_...`
- `X-Gregale-Webhook-Endpoint-Id: ...`
- `X-Gregale-Webhook-Event-Type: ...`, the event type as in the table above
- for Shopify, the `X-Gregale-Webhook-Shopify-*` headers above

The original `Stripe-Signature` is deliberately not forwarded because it may
have expired during a cold start or retry. `X-Faas-Invocation-Source` is
platform-owned and overwritten after queued headers are applied; use it to
distinguish a verified webhook delivery from ordinary public or async traffic.
Treat the `X-Gregale-*` fields as metadata only after checking that source.
Gregale drops `X-Gregale-Webhook-*` and `X-Gregale-Event-*` headers from public
requests, so a caller cannot send them to your app directly or through an
async route.

Stripe retries of the same event for the same endpoint return the same receipt
ID with `duplicate: true` and do not enqueue a second delivery.

Stripe sees `202` as soon as the event is accepted, so Gregale owns the retries
from then on. A handler that throws, or answers 408 or 429, is retried under the
app's `retry_policy`; when the attempts run out, or the handler refuses the
event with another 4xx, the delivery lands in the
[dead letters](dead-letters.md), where you replay it after a fix
(`gregale dlq replay`). Resending the event from Stripe does not deliver it
again: it is the same receipt.

## Backlog

Accepted deliveries wait in the app's queue under the plan's queue caps, the
same caps a queue send meets: pending messages per app and backlog bytes per
account (see [queue limits](event-driven.md#queue-limits)). While either is
full, a verified delivery gets `429 inbound_webhook_backlog_full` with
`Retry-After: 60` and nothing is accepted, so the provider retries the same
event later.

## Rate limit

An account's endpoints accept a bounded number of verified deliveries a
minute: Free 60, Hobby 1,200, Pro 3,000, Scale 6,000. Past it a delivery gets
`429 inbound_webhook_rate_limited` with `Retry-After`. Deliveries that fail
signature verification are limited separately, per client IP.

## Start a stored workflow

An endpoint can start a published stored workflow directly through its
`workflow-binding` resource. This opts into stored workflow delivery for that
endpoint. Signature verification, sealed secrets and endpoint ownership retain
their existing behavior. The durable receipt and captured workflow definition
commit before acknowledgement; no relay handler is needed. See
[stored workflow authoring](stored-workflow-authoring.md#start-from-a-stripe-webhook) for
binding, filters, provider retry behavior and receipt inspection.

## Complete a workflow callback

An account-authorized client can bind a `wait_for_callback` step to one
known Stripe object event:

```http
PUT /v1/workflows/runs/RUN_ID/callbacks/CALLBACK_ID/webhook-binding
Authorization: Bearer fp_live_...
Content-Type: application/json

{"endpoint_id":"ENDPOINT_ID","event_type":"payment_intent.succeeded","object_id":"pi_123"}
```

Use an existing endpoint owned by the same app. Gregale still verifies the
Stripe signature and extracts the event type and `data.object.id`. An exact
match writes the signed JSON as the callback result in the durable workflow
ledger and acknowledges with `{"callback_id":"...","status":"received","duplicate":false}`.
It does not enqueue an app invocation. A signed event that does not match a
binding follows the ordinary delivery path above. A matched event that arrives
after the callback closed is acknowledged with `status: "ignored"` to stop
provider retries. Bind before the event arrives.

The binding can be inspected with `GET` or revoked with `DELETE` at the same
path. The endpoint URL and Stripe secret remain managed through the existing
endpoint API; they are never returned by the binding API. Revocation affects
later deliveries; an already verified request may still finish its callback.

Failed-delivery alerts can use `failure_source: inbound_webhook`; the `any`
source aggregate includes webhook deliveries as well.

## Manage endpoints

```text
GET    /v1/apps/{slug}/inbound-webhooks
GET    /v1/apps/{slug}/inbound-webhooks/{id}
PATCH  /v1/apps/{slug}/inbound-webhooks/{id}
DELETE /v1/apps/{slug}/inbound-webhooks/{id}
```

`PATCH` can enable or disable ingress, change `delivery_path`, or rotate the
provider `signing_secret`. Changing the secret does not change the endpoint
URL. For 24 hours after a rotation, deliveries signed with the old secret
still verify, so you can update the provider after rotating. Deleting or disabling an endpoint affects only future ingress; already
accepted deliveries remain in the invocation queue.
