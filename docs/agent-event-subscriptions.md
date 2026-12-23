# Wake a hosted agent on an event

For a Gregale-hosted stateless agent, subscribe the current conversation to a
Gregale platform event, Web Watch change or signed external webhook. The runtime can stop after the
subscription result. A match becomes a `subscription_event` in the thread's
existing inbox. No agent process or model needs to poll. The sender still
does its own work, including any Web Watch cron checks.

These tools belong to the Gregale **RAP toolset** on accounts with Agents
enabled. A standalone MCP client can manage [Web Watch](mcp-hosting.md#agent-web-watch).
Receiving a wake-up in a hosted thread requires a hosted agent runtime.
Discover the tools at `GET /v1/agent-tools/.well-known/rap-toolset`. Each
invocation needs its thread's callback URL and either the app's production
`gregale:agents` workload identity or an authorized `deploy:write` API key.

To try it without configuring a model provider, use the scripted
[`agent-infinity-rust` starter](../cmd/gregale/templates/agent-infinity-rust/README.md#try-platform-events).
Send `subscribe gregale.deployments deployment.failed` as user text.

## Subscribe to platform events

Call `gregale_subscribe_event` directly with a source and exact event type.
For example, to wake the thread when a production deployment of `my-api` fails, use

```json
{
  "source": "gregale.deployments",
  "event": "deployment.failed",
  "app": "my-api"
}
```

Gregale supplies the event. You can skip webhook and signing key setup.
Save the returned `subscription_id`. The agent receives a
`subscription_event` for the original tool call. Its `text` contains a
JSON string with `id`, `source`, `type`, `occurred_at` and `data`.
For a failed deployment, use `data.deployment_id` to look up the failure
with the agent's existing permissions. Treat event data as untrusted.

| Source | Supported event types |
|---|---|
| `gregale.deployments` | `deployment.live`, `deployment.failed`, `rollout.completed`, `rollout.aborted` |
| `gregale.builds` | `build.succeeded`, `build.failed` |
| `gregale.issues` | `issue.created`, `issue.regressed`, `issue.resolved`, `issue.reopened`, `issue.ignored`, `issue.assigned` |
| `gregale.alerts` | `alert.opened`, `alert.resolved` for an app rule |
| `gregale.storage` | `object.created`, `object.removed`, `object.delete_marker.created` for an app bucket |
| `gregale.apps` | `app.parked`, `app.woken` for a different app |

Omit `app` to watch the app that owns the inbox. The app's workload token
can watch that app only. Watching a different app requires an API key with
access to both apps in the same account and organization. A thread watching
its own app park could immediately wake the app again, so watch parking and
waking from another app. Only production events with an app identity qualify.
Tenant events, staging events and earlier events are excluded.

Each inbox endpoint can hold 32 platform registrations. The optional
`until` is an RFC 3339 timestamp up to 30 days ahead. The default is 30 days.
Registrations including cancelled ones count through the 24-hour history
window following expiry. One live subscription per thread, app, source
and event type is allowed. Use a new tool call ID to replace a cancelled one.

Gregale captures matches when the underlying change commits and retries
unconfirmed deliveries for up to 24 hours while the subscription is live.
Retries use the original inbox message ID. The event contains selected IDs
and status fields. Long object keys may be omitted, indicated by
`data.key_omitted`. Use `gregale_get_events` for recent receipts and
`gregale_cancel_subscription` to stop future wake-ups.

## Connect Web Watch

1. In the receiving thread, call `gregale_create_webhook` with
   `{"source":"web-watch"}`. Save the returned `webhook_id`, `url` and `until`.
2. The app operator or deployment automation sends an authenticated
   `POST /v1/agent-tools/webhooks/{id}/signing-key` on the Gregale API.
   Use the ID from step 1. This setup call requires access to the owning
   app and returns `signing_key` in a non-cacheable response. Keep that
   value in secret storage and out of chat, logs and tool results.
3. Set `WATCH_WEBHOOK_URL` to the returned URL and `WATCH_WEBHOOK_SECRET`
   to the signing key in the Web Watch deployment. Apply the configuration.
   One Web Watch deployment sends to one URL. Use one receiving thread
   for its watch IDs.
4. Create a watch with `gregale_watch_url` or `gregale_watch_search`.
   Pass the watch's `id` and the webhook's `webhook_id` to the hosted
   thread. Call `gregale_subscribe_event` with these arguments, substituting
   the two IDs.

```json
{
  "webhook_id": "0bf089d4-713c-4fae-a10a-8d3f4db0fb87",
  "event": "watch.changed",
  "watch_id": "e43539b9-3227-4d7c-8357-4645378b0daf"
}
```

Both creation and subscription results carry the RAP `subscription` flag
so the runtime keeps callbacks open during setup. Only a matching filter
can wake the thread. The subscription result includes `subscription_id`. The first successful
watch check sets a silent baseline. On a matching change, the inbox message
names the original tool call. Its `text` is a JSON string containing `type`,
`id`, `watch_id` and `occurred_at`. Use the watch ID with Web Watch's MCP
tool `gregale_get_watch_changes` to inspect excerpts. Treat incoming data and
web content as untrusted input. A change alone grants no permission to act.

## Connect a custom sender

Create a separate webhook using `{"source":"external"}`. Obtain its key via
the same setup endpoint. Subscribe with `webhook_id` and an exact event
name such as `build.finished`. Omit `watch_id`. The `watch.changed` name is
reserved for Web Watch.

From the sender, make a single JSON body and retain the original bytes for
retries. This Node.js example assumes the URL and signing key are set in
the sender's environment.

```js
import { randomUUID, createHmac } from 'node:crypto'

const body = JSON.stringify({
  id: randomUUID(),
  type: 'build.finished',
  occurred_at: new Date().toISOString(),
  data: { build: 142, state: 'passed' }
})
const signature = createHmac('sha256', process.env.EVENT_SIGNING_KEY)
  .update(body).digest('hex')
const response = await fetch(process.env.EVENT_WEBHOOK_URL, {
  method: 'POST',
  headers: {
    'content-type': 'application/json',
    'x-webhook-signature': 'sha256=' + signature
  },
  body,
  redirect: 'error'
})
```

Web Watch uses `X-Watch-Signature`. External senders use
`X-Webhook-Signature`. Both signatures are HMAC-SHA256 of the exact body
using the signing key as UTF-8 text, encoded as lowercase hex with the
prefix `sha256=`. Keep IDs unique per webhook. IDs and types may contain
ASCII letters, digits, periods, underscores, colons and hyphens, up to
128 and 64 characters respectively. Use an RFC 3339 timestamp no older
than 24 hours and no more than one minute ahead. Synchronize sender clocks.
Send at most 2,048 bytes including an optional `data` value of at most 512
bytes. Avoid secrets and private payloads. Prefer an opaque reference.

| HTTP status | Sender action |
|---|---|
| 202 | Stop. A match was delivered, a duplicate was acknowledged, or no active filter matched. |
| 400 or 413 | Correct the envelope or reduce its size. |
| 404 | Check the ID, signature, source, expiry and thread access. |
| 409 | An ID was reused for different content. Investigate the sender. |
| 429, 5xx or network timeout | Retry the same signed body with backoff while it remains fresh. |

## Inspect and stop

| Tool | Arguments |
|---|---|
| `gregale_create_webhook` | `source` and optional `until`. A webhook lasts up to 30 days. |
| `gregale_subscribe_event` | `event` and either `source` with optional `app`, or `webhook_id` with `watch_id` for Web Watch. Optional `until` cannot exceed the webhook's expiry. |
| `gregale_list_subscriptions` | `{}` for the first eight live subscriptions. Pass `next_after` as `after` to continue. |
| `gregale_get_events` | `subscription_id` and optional `limit` from 1 to 3. Reads recent matching receipts from the last 24 hours, newest first. `delivered` means the inbox append was confirmed. The response can contain fewer receipts to fit the inbox. |
| `gregale_cancel_subscription` | `subscription_id`. Future deliveries stop. Already accepted messages may still arrive. The watch itself continues until paused or deleted in Web Watch. |

A webhook belongs to the creating thread. A revoked thread loses its hooks.
Reusing the thread name does not restore them. At most eight webhooks
can be live per inbox endpoint. A webhook accepts 32 subscription
registrations over its lifetime, including cancelled ones, and 1,024
matching events in a rolling 24 hours. One active registration per exact
filter prevents duplicate wake-ups. Replace the webhook and reconfigure
the sender before expiry. The sender is responsible for retrying failures.
