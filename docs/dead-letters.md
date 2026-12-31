# Dead letters

Work that keeps failing ends in one dead-letter ledger per app, whatever
produced it. You can inspect each entry, replay it once you have fixed the
cause, or purge it. Dead letters are in beta on Hobby, Pro and Scale.

| Source | What lands there | Shown as |
|---|---|---|
| `invocation` | async invocations (including async routes), inbound webhook deliveries, queue messages, delayed tasks and event subscription deliveries whose handler failed on every attempt, or refused its input with a 4xx | `origin` is `event_subscription` for event deliveries |
| `trigger` | broker trigger records (Kafka, NATS, Redis Streams) that exhausted their attempts, had no stable identity, were too large or that the trigger's [filter](broker-triggers.md#filters) could not decide | the trigger's id |
| `webhook` | outbound webhook deliveries that exhausted their retries | the webhook's id |
| `event_route` | published events that could not be routed to a subscription | not replayable; see [routing failures](events.md#routing-failures-in-the-dead-letter-queue) |

An event delivery is retried with backoff before it is dead-lettered; see
[Internal event subscriptions](events.md#internal-event-subscriptions).
Entries are kept for 30 days.

## From the CLI

```bash
gregale dlq list my-api                     # newest first, every source
gregale dlq list my-api --source trigger    # only one source
gregale dlq get my-api <event-id>           # payload, headers and the last error
gregale dlq replay my-api <event-id>        # put one entry back to work
gregale dlq replay my-api --all             # replay up to --limit pending entries
gregale dlq purge my-api <event-id>         # delete one entry
gregale dlq purge my-api --all              # delete every entry (asks first)
```

A replay keeps the original payload and identity, so a handler that is
idempotent for the first attempt is idempotent for the replay. An entry
is marked replayed and is not replayed twice. If a replayed message fails
again, the same entry reopens with the new failure so you can replay it
again; `gregale dlq get` then shows `replays: N (last <time>)` (API:
`replay_count`, `last_replayed_at`) so you can tell a repeat failure from a
first one.

## From the API

| Method and path | What it does |
|---|---|
| `GET /v1/apps/{slug}/dlq` | list an app's dead letters (`limit`, `before`) |
| `GET /v1/apps/{slug}/dlq/{id}` | inspect one |
| `POST /v1/apps/{slug}/dlq/{id}/replay` | replay one |
| `POST /v1/apps/{slug}/dlq:replay_all` | replay up to `limit` pending entries |
| `DELETE /v1/apps/{slug}/dlq/{id}` | purge one |
| `DELETE /v1/apps/{slug}/dlq` | purge up to `limit` entries (200 by default) |
| `GET /v1/account/dlq`, `/v1/account/dlq/{id}` | the same across every app you can see |
| `POST /v1/account/dlq/{id}/replay`, `POST /v1/account/dlq:replay_all` | replay across apps |
| `DELETE /v1/account/dlq/{id}`, `DELETE /v1/account/dlq` | purge one, or up to `limit` entries (20 by default), across apps |

`limit` is at most 200. To purge everything, repeat the `DELETE` until it
answers `"purged": 0`; `gregale dlq purge --all` does that for you.

Page through a list by passing its `next_before` as `before`. If the entry it
names has been purged since, the list answers `400`: start again from the first
page.

Reading needs a key with read scope. Replaying and purging need
`deploy:write`.

## In the dashboard

The dashboard pages in this section are a preview; the CLI and API above are
in beta.

**Failed events** lists the dead letters of every app you can see, newest
first. Filter it to one app, replay or discard one entry, a selection, or
everything shown.

For an internal event, open **View event receipt** to see which subscriptions
were considered, each routing outcome and any recorded reason, and the retained
handler attempts. **Find an event by source and ID** looks up other receipts
from the same dashboard. Receipts and attempt history follow their retention
windows.

For an eligible dead-lettered handler, open **Recover this recipient**, review
the app and subscription, and select **Replay handler**. **Replay queued**
confirms the request was accepted. Follow the handler state and attempt history
on the receipt to see the outcome.

For an eligible routing failure on a recipient captured at publish time, open
**Retry routing** on the receipt, review the app and subscription, and select
**Queue routing retry**. The retry affects that recipient and uses its original
delivery deadline. **View routing attempts** shows recorded failures and retries
for the same event acceptance.

The receipt and routing history explain when an event failed the content filter,
its schema version was unsupported, or its subscription was disabled or removed
after acceptance. The receipt shows **Detailed filter reason unavailable** when
the reason was never recorded.
