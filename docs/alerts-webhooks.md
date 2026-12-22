# Verify and handle alert webhooks

An alert rule with a webhook URL sends a signed JSON POST each time it fires.
Check the signature before you act on it, deduplicate, and answer quickly.

## What arrives

The body is a JSON envelope. The delivery ID and the original event time are
at the top level; the rule's data, including `event` (`alert.fired`), is under
`payload`:

```json
{
  "id": "example-delivery-id",
  "occurred_at": "2026-12-05T16:12:00Z",
  "rule": "Checkout errors",
  "rule_name": "Checkout errors",
  "payload": {
    "event": "alert.fired",
    "rule_id": "example-rule-id",
    "metric": "error_rate_pct",
    "comparison": "gt",
    "threshold": 5,
    "observed": 7.5,
    "window": "5m"
  }
}
```

Four headers come with it:

| Header | Value |
|---|---|
| `X-Faas-Alert-Signature` | `sha256=` followed by a hex HMAC-SHA256 |
| `X-Faas-Alert-Timestamp` | The original event time, in Unix seconds |
| `X-Faas-Alert-Id` | The delivery ID, the same as the body's `id` |
| `X-Faas-Alert-Attempt` | The attempt number |

The signature covers `<timestamp>.<id>.<raw body>`, keyed with the rule's
webhook secret.

## Verify the signature

Compute the HMAC over the raw body bytes, before parsing the JSON, and compare
in constant time. A Node.js example:

```js
import { createHmac, timingSafeEqual } from "node:crypto";

export function verifyAlert(headers, rawBody, secret) {
  const ts = headers["x-faas-alert-timestamp"];
  const id = headers["x-faas-alert-id"];
  const sig = headers["x-faas-alert-signature"] ?? "";
  const mac = createHmac("sha256", secret)
    .update(`${ts}.${id}.`)
    .update(rawBody)
    .digest("hex");
  const expected = Buffer.from(`sha256=${mac}`);
  const got = Buffer.from(sig);
  return got.length === expected.length && timingSafeEqual(got, expected);
}
```

Reject a request that fails the check. Retries keep the original timestamp
and delivery ID, so a strict timestamp window can reject a genuine retry;
deduplicating by ID is what stops a delivery from being processed twice.

## Answer fast and deduplicate

Return a 2xx as soon as the delivery is verified, and do slow work after.
Each delivery gets 30 seconds, retries included. A 5xx, 408, 429 or network
error is retried with backoff within that time; any other status is final. A
retry can reach you after your first answer was lost, so store
`X-Faas-Alert-Id` and skip one you have handled.

A failing endpoint is not paused: each new fire is attempted again. To see
every fire and its outcome:

```bash
gregale alert deliveries --app shop ALERT_ID
```

## Get recoveries too

Recovery notices are opt-in for webhooks, because a receiver that ignores
`payload.event` would count every delivery as a fire. Once yours checks it,
turn them on:

```bash
gregale alert update --app shop --notify-resolved ALERT_ID
```

The rule then also sends a signed `alert.resolved` event when it recovers.
When a firing rule stops being evaluated (you disabled it, your plan no longer
covers it, or the app was deleted), the recovery carries a `payload.reason` of
`disabled`, `not_released` or `app_deleted` and a null `payload.observed`.

## Rotate the secret

```bash
printf '%s\n' "$NEW_ALERT_SECRET" | gregale alert secret rotate --app shop --from-stdin ALERT_ID
```

The change takes effect at once, so have the receiver accept the new secret
(and still the old one) before you rotate, then remove the old one.

Never put credentials in the webhook URL.

## Related

- [Turn on an alert with a preset](alerts-presets.md)
- [Send alerts to Slack, PagerDuty or email](alerts-channels.md) — no receiver needed
- [Alerts reference](alerts.md)
