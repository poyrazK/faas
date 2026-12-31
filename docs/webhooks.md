# Send app events to your own URL (outbound webhooks)

An outbound webhook posts a signed HTTP request to a URL you choose when
something happens to your app: a deployment goes live or fails, a rollout
finishes, the app parks or wakes, background work you started ends. Use it to drive a status
page, a chat notification or your own release dashboard without polling.

Outbound webhooks are in beta on Hobby, Pro and Scale.

| Plan | Webhooks per app | Webhooks per account |
|---|---|---|
| Free | not available | not available |
| Hobby | 3 | 10 |
| Pro | 10 | 30 |
| Scale | 25 | 100 |

For events from every app in your account on one receiver, see
[account release webhooks](account-release-webhooks.md). To receive webhooks
*into* your app from Stripe, GitHub and others, see
[inbound webhooks](inbound-webhooks.md).

## Add a webhook

```sh
gregale webhook create --app my-api \
  --target-url https://hooks.example.com/gregale \
  --event deployment.live --event deployment.failed
```

The CLI makes a signing secret and prints it **once**; store it in your
receiver's secrets. To use your own, pass `--secret`. The target must be a
public `http` or `https` URL (use `https`); private and internal addresses are
refused.

| Flag | What it does |
|---|---|
| `--event` | an event to send; repeat it for more. Leave it out to get every event except `app.health.changed`, which you must name |
| `--retry-policy` | `default`, `aggressive` or `none`; see [Retries](#retries) |
| `--delivery-format` | `json` (the default) or `cloudevents` for CloudEvents 1.0 structured mode |
| `--secret` | your own signing secret instead of a generated one |

Over the API, `POST /v1/apps/{slug}/webhooks` takes `target_url`,
`webhook_secret`, `event_filter`, `retry_policy` and `delivery_format`. The
API never returns the secret after that.

## Events

The events most apps use:

| Event | Sent when |
|---|---|
| `deployment.live` | a deployment's status changes to live (not when a canary reaches 100%) |
| `deployment.failed` | a deployment's status changes to failed; carries the error code and fix when there is one |
| `rollout.completed` | a rollout finishes; includes `traffic_percent` |
| `rollout.aborted` | a live rollout is aborted, with its reason |
| `release.notes.ready` | a production release took over; carries its [release notes](release-notes.md#to-your-own-system). Only sent when you name it, and when delivery is on for the app |
| `rollout.outcome.recorded` | the result of the production check after a promotion is recorded |
| `app.parked`, `app.woken` | the app parks or wakes. These fire every time, which can be often for an app that idles |
| `app.health.changed` | the app's health changes; only sent when you name it |
| `job.finished` | an [async invocation](async-invocations.md) or [delayed task](delayed-tasks.md) that named this webhook as its destination ends |

A product's app can also send [Product Control events](product-control.md#webhooks-for-your-own-systems)
(`product.*`), which you must name.

`gregale webhook create --help` lists every event name. An event is sent once
per change: creating a webhook does not replay old events.

## What a delivery looks like

Each delivery is a `POST` with a JSON body:

```json
{
  "id": "51745b1a-75ab-4cbe-b3f1-ab98927c827b",
  "occurred_at": "2026-12-16T19:50:28.931698Z",
  "rule": "app.webhook",
  "rule_name": "deployment.live",
  "app_id": "a1d34fa5-7420-4f0b-b869-3f3728fef788",
  "payload": {
    "event": "deployment.live",
    "delivery_id": "51745b1a-75ab-4cbe-b3f1-ab98927c827b",
    "webhook_id": "be38cf6e-89c9-42db-883d-161a91c46814",
    "attempt": 0,
    "data": {
      "app_id": "a1d34fa5-7420-4f0b-b869-3f3728fef788",
      "deployment_id": "994ece47-5783-44a8-af43-8ce1cee309ea",
      "environment": "production",
      "status": "live"
    }
  }
}
```

and these headers:

| Header | Value |
|---|---|
| `X-Faas-Delivery-Id` | the delivery's ID; the same on every retry |
| `X-Faas-Webhook-Timestamp` | Unix time of this attempt |
| `X-Faas-Webhook-Signature` | `sha256=<hex>` |
| `X-Faas-Webhook-Signature-Previous` | the old secret's signature, for 24 hours after a rotation |
| `X-Faas-Webhook-Attempt` | which attempt this is, starting at 1 |

Delivery is at least once, so the same event can arrive twice. Deduplicate by
`X-Faas-Delivery-Id`.

## Verify the signature

The signature is an HMAC-SHA256, keyed with the webhook's secret, over the
exact bytes `<timestamp>.<delivery_id>.<raw body>`, using the timestamp and
delivery ID headers. Compare it with the hex after `sha256=` in constant time,
before you parse the JSON, and reject old timestamps. In Node.js:

```js
import crypto from 'node:crypto';

function verify(rawBody, headers, secret) {
  const ts = headers['x-faas-webhook-timestamp'];
  const id = headers['x-faas-delivery-id'];
  const want = crypto.createHmac('sha256', secret)
    .update(`${ts}.${id}.`).update(rawBody).digest('hex');
  const got = String(headers['x-faas-webhook-signature'] || '').replace(/^sha256=/, '');
  const fresh = Math.abs(Date.now() / 1000 - Number(ts)) < 300;
  return fresh && got.length === want.length &&
    crypto.timingSafeEqual(Buffer.from(got), Buffer.from(want));
}
```

The Go, Node.js and Python SDKs have verifiers that also accept the previous
secret during a rotation; see
[Verify outbound Gregale webhooks](webhook-receiver-verification.md).

## Retries

A delivery succeeds when your URL answers `2xx` within 10 seconds. A `408`,
`429` or `5xx` answer, a timeout or a network error is retried with a little
jitter. With the default policy Gregale tries a delivery up to 7 times, then
marks it `dead`. A `3xx` or any other `4xx` marks it `dead` at
once. Gregale does not follow redirects, so register the receiver's final URL.

| Policy | Waits between attempts | Attempts |
|---|---|---|
| `default` | 30 s, 2 min, 10 min, 20 min, 1 h, 6 h | 7 |
| `aggressive` | 15 s, 1 min, 5 min, 10 min, 30 min, 3 h | 7 |
| `none` | no retries | 1 |

If your receiver answers `429` or `503` with a `Retry-After` header, Gregale
waits that long (up to 24 hours) before trying that webhook again. A timeout
pauses the webhook for a minute.

## See deliveries and retry dead ones

```sh
gregale webhook list my-api
gregale webhook deliveries --app my-api WEBHOOK_ID
gregale webhook deliveries --app my-api WEBHOOK_ID --status dead
gregale webhook retry --app my-api WEBHOOK_ID DELIVERY_ID
```

Each delivery shows its event, attempts, status (`pending`, `in_flight`,
`succeeded`, `failed` or `dead`) and the last response code. Only `dead`
deliveries can be retried by hand; the retry keeps the delivery ID. Finished
deliveries are kept for 90 days.

## Change, pause or delete a webhook

```sh
gregale webhook update --app my-api WEBHOOK_ID --target-url https://hooks.example.com/v2
gregale webhook update --app my-api WEBHOOK_ID --disable
gregale webhook update --app my-api WEBHOOK_ID --enable
gregale webhook delete --app my-api WEBHOOK_ID
```

A disabled webhook gets no new deliveries. Deleting a webhook also deletes its
delivery history.

## Rotate the secret

```sh
gregale webhook secret rotate --app my-api --from-stdin WEBHOOK_ID
```

`--from-stdin` reads the new secret from standard input so it stays out of
your shell history. For 24 hours, each delivery is signed with both secrets:
the new one in `X-Faas-Webhook-Signature` and the old one in
`X-Faas-Webhook-Signature-Previous`. Install the new secret in your receiver
within that window.

## Related

- [Account release webhooks](account-release-webhooks.md)
- [Verify outbound Gregale webhooks](webhook-receiver-verification.md)
- [Run a request in the background (async invocations)](async-invocations.md)
- [Durable inbound webhooks](inbound-webhooks.md)
- [Verify and handle alert webhooks](alerts-webhooks.md)
