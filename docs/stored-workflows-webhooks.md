# Start a stored workflow from a webhook or an event

A verified inbound webhook can start a published stored workflow for each
matching delivery, from Stripe or any sender that signs its requests. Platform
events, such as bucket notifications, can start one too.

## Bind a Stripe endpoint

Create a signed Stripe inbound endpoint (see [inbound
webhooks](inbound-webhooks.md)) and publish a stored workflow on the same app.
Then bind the endpoint to the workflow's name:

```http
PUT /v1/apps/billing/inbound-webhooks/ENDPOINT_ID/workflow-binding
Idempotency-Key: bind-paid-invoice
Content-Type: application/json

{
  "expected_version": 0,
  "take_over_delivery": true,
  "workflow_name": "paid-invoice",
  "event_type": "invoice.paid",
  "filter": {"data": {"data": {"object": {"amount_paid": {"$gt": 0}}}}}
}
```

- `event_type` accepts a wildcard at either edge, such as `invoice.*`, and
  `filter` uses the event filter language against the event envelope.
- Binding takes over the endpoint's delivery to your app. An endpoint with
  callback or managed-operation bindings must drop those first.
- Use the returned `version` to change the binding. GET at the same path shows
  it, and DELETE with `?expected_version=VERSION` restores ordinary delivery to
  your app for future events.

In the dashboard, **Connect a verified webhook** on a published workflow picks
an existing Stripe or generic endpoint on the same app and saves the same
binding with **Save webhook binding**. It does not create endpoints or rotate
secrets.

## Map the provider's data

The workflow's input is a CloudEvents envelope whose `data` is the complete
Stripe event, so a Stripe object ID maps as `{{input.data.data.object.id}}`.
The source is `gregale.inbound.stripe.ENDPOINT_UUID`, which only verified
deliveries can use, and `id` is Stripe's event ID. Signing secrets never reach
the input. The whole envelope must fit in 1 MiB; a larger delivery gets HTTP
413 with code `event_envelope_too_large`.

## Bind a generic signed endpoint

For any other sender, create an inbound endpoint with `provider: "generic"`
and a random secret of at least 32 bytes, then bind it with the same API. The
sender signs each JSON request with these headers:

```text
X-Gregale-Event-ID: order_123_paid
X-Gregale-Event-Type: order.paid
X-Gregale-Timestamp: <unix-seconds>
X-Gregale-Signature: sha256=<lowercase hex HMAC-SHA256>
```

```text
HMAC-SHA256(secret,
  timestamp + "\n" + event_id + "\n" + event_type + "\n" + raw_json_body)
```

The timestamp must be within five minutes of Gregale's clock. Event IDs are 1
to 256 visible ASCII bytes with no spaces, and event types match
`^[a-z][a-z0-9_.]{0,255}$`. Re-sign each retry with a fresh timestamp but the
same event ID and content; different content for a retained ID returns 409.
The workflow's input has source `gregale.inbound.generic.ENDPOINT_ID` and the
submitted JSON as `data`, so an order ID maps as `{{input.data.order_id}}`.

## Turn on automatic starts

Enable automatic starts on the workflow when you are ready. From then on, a
matching delivery can perform real actions immediately. While the workflow is
paused or unpublished, deliveries get an `ignored` receipt. A delivery that
does not match the filter gets `routing_status: filtered` and starts no run.
Editing or pausing the workflow affects only future deliveries.

## Check what happened to a delivery

```http
GET /v1/apps/billing/inbound-webhooks/ENDPOINT_ID/workflow-receipts/STRIPE_EVENT_ID
```

The receipt shows whether it was accepted or ignored and why, the routing
status and the `run_id`. In the dashboard, enter a **Provider event ID** for
the same information. Provider retries return the original receipt and never
start a second run, for the plan's [settled-receipt
window](events.md#settled-receipt-retention). Steps with side effects still
need to be safe to repeat.

## Start on a platform event

An `event` trigger starts a run for each matching event:

```json
{ "type": "event", "source": "gregale.storage", "event_type": "object.created" }
```

`source` and `event_type` accept a `*` wildcard at either edge, and `filter`
matches the event body. Sources under `gregale.` are platform events and work
on every plan that has workflows. Any other source is a custom event, which
needs custom events enabled for your account; without them, publishing is
refused with `stored_workflow_events_unavailable`.

## Related

- [Receive webhooks](inbound-webhooks.md)
- [Start from a Stripe webhook](stored-workflow-authoring.md#start-from-a-stripe-webhook)
- [Start on an event](stored-workflow-authoring.md#start-on-an-event)
