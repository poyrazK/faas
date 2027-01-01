# Broker triggers

A broker trigger consumes records from a message broker you run and invokes
your app with them: Kafka, NATS JetStream or Redis Streams. Create one with
`gregale trigger create --kind kafka|nats|redis_streams` or `POST /v1/triggers`.
Broker triggers are in beta on Pro and Scale; Hobby has the in-platform
`queue` and `realtime` kinds ([events](events.md), [realtime](realtime.md)).
They work for apps of a personal account; an app that belongs to a team
organization answers `404`.

A Git deployment also creates the `triggers:` entries of `gregale.yaml` that
name the app with `app:`. It does not change a trigger that already exists:
use `PATCH /v1/triggers/{id}` for that. `gregale deploy` refuses a manifest
with a broker trigger; pass `--no-triggers` and create it with
`gregale trigger create`.

After a downgrade to a plan without broker triggers, a trigger is no longer
polled. Its records stay at your broker, `gregale trigger metrics` shows the
reason, and an upgrade resumes it.

This page states what Gregale guarantees about the records it takes from
your broker.

## Delivery guarantee: at least once

Every record your broker hands Gregale reaches your app at least once, or
ends in the trigger's dead-letter store, unless the trigger's
[filter](#filters) rules it out. A record can reach your app more
than once: after a retry, after a scheduler restart, or when the broker
redelivers a record whose acknowledgement was lost. Make handlers
idempotent; each record carries a stable identity (`item_identifier`,
built from its place in your broker: Kafka topic, partition and offset, NATS
stream and sequence, Redis entry id) that is the same on every redelivery.

## Acknowledge after success

Gregale acknowledges a record at the broker only after your app has handled
it, never on receipt:

| Broker | On success | While it is retried | When it is dead-lettered |
|--------|------------|---------------------|--------------------------|
| Kafka | the group's offset is committed past it, once every earlier record of its partition has settled | kept and handed back first on the next poll; nothing after it in its partition is committed | committed past (or, with `broker_poison_strategy: seek-to-offset`, a poison record holds the partition until you act) |
| NATS JetStream | `Ack` | `Nak` with a delay | `Term` |
| Redis Streams | `XACK` | left pending in the group and read again | `XACK` |

With record delivery (the default) a 2xx response completes the record and
any other response, or no response, retries it. With batch delivery
(`delivery: batch`, a preview) a 2xx response completes the batch except
the records you list in `{"batchItemFailures": [{"itemIdentifier": "…"}]}`,
which are retried; an error or non-2xx response retries the whole batch.
The [realtime page](realtime.md) shows the batch body and the SDK helpers.

Deliveries arrive as `POST /_triggers/esm/<trigger-id>`. That path is
reserved: Gregale answers `404` to any request there it did not deliver
itself, and drops `X-Gregale-Batch-Size` from every other request, so a
public client cannot post records that look like a broker batch.

## What your app receives

The request body is the record's bytes as your broker holds them, whether they
are JSON, text, Avro or Protobuf. An empty record, such as a Kafka tombstone,
arrives with an empty body. Check the body before you parse it. With batch
delivery, a payload that is not JSON arrives as `data_base64`.

A record's headers become request headers. For Redis, the `payload` field is the
body and the other fields are headers; an entry without a `payload` field
arrives whole, as a JSON object. A header whose name or value HTTP cannot carry
is left out.

A Kafka record's key arrives in `X-Gregale-Record-Key`, or in
`X-Gregale-Record-Key-Base64` when it is not printable ASCII. With batch delivery
it is `key` or `key_base64` in the record's metadata.

A NATS message's subject arrives in `X-Gregale-Record-Subject`, unless it is not
printable ASCII. With batch delivery it is `subject` in the record's metadata.

`gregale trigger records` and the API show a payload that is not JSON as base64,
with `payload_encoding: base64` in the record's metadata.

## What a Kafka trigger reads

A trigger reads committed records only: those of an aborted transaction are not
delivered. A partition you add, or a topic you create after its trigger, is read
within about 30 seconds. Until the topic exists, the trigger's health is
`degraded` with the broker's error.

## Trimmed entries and deleted Redis streams

When your stream trims an entry whose record waits for a retry, Gregale retries
it from its own copy. An entry trimmed before Gregale could store it is
dead-lettered as `poison_record`, with `payload_missing` in its metadata.

If the stream or the consumer group is deleted, the trigger creates it again and
goes on after the last entry it had read.

## Records your broker no longer has

A record that waits for a retry can disappear from your broker: a stream limit or
topic retention removes it, or someone deletes it. Gregale then retries it from
its own copy, two to three minutes after it was due. A record under a work policy
is not retried this way.

## Existing and deleted NATS consumers

You can create the `durable` consumer yourself, for example to start with new
messages only. The trigger keeps its settings, except the subject filter, the ack
wait (30 seconds), the delivery limit (none) and the inactivity limit (none). Its
ack policy must be `explicit`: with any other one messages could be lost, so the
trigger refuses it and its health says why.

If the consumer is deleted, the trigger creates it again and goes on after the
last message it handled. If the stream was created again too, or the consumer was
deleted while Gregale's scheduler was restarting, it reads the stream from the
start.

If you restrict the trigger's NATS user, let it publish to
`$JS.API.CONSUMER.INFO.<stream>.<durable>` and `$JS.API.STREAM.INFO.<stream>`.
Without them the trigger still works, but it cannot use a consumer you created
with another start, show its backlog, or go on where a deleted consumer was.

## Filters

`filter_criteria` picks the records your app receives. Set it when you create
the trigger, or with `PATCH /v1/triggers/{id}`:

```yaml
filter_criteria:
  $or:
    - {op: eq, field: x-region, value: eu}
    - {op: eq, field: x-region, value: us}
  payload:
    - {op: eq, path: $.event.type, value: order.created}
    - {op: exists, path: "$.items[0].sku"}
```

- `$or` passes when any clause matches, `$and` and `payload` when all do.
  Every list you set must pass.
- In `$or` and `$and`, `eq`, `neq` and `exists` compare the header in `field`,
  and `jsonpath` compares the payload value at `path`. A clause may hold
  `clauses` instead, which must all match.
- In `payload`, `eq`, `neq`, `exists` and `jsonpath` (the same as `eq`) compare
  the value at `path`.
- A path uses `$`, `.key` and `[n]`. Wildcards, `..` and filter expressions are
  refused when you save the trigger.
- A header or value the record does not have never matches `eq` or `exists`,
  and always matches `neq`. A record without a payload matches no payload
  clause.

A record that does not match is acknowledged at the broker and not kept. A
record the filter cannot decide, such as one whose payload is not JSON when
the filter reads the payload, is dead-lettered as `poison_record` with
its payload.

A filter applies to records polled after you save it. Patch it to `{}` to
remove it.

## Retries and dead letters

A failed record is retried until it has had `max_attempts` deliveries (up
to 10 on Pro, 25 on Scale). Unless the trigger or the app sets a retry policy,
the first retry comes after about 1 second and each wait is twice the last, up
to 5 minutes, give or take 20%. When your app cannot be reached at all, the next
try comes after 2 seconds. Then it moves to the trigger's dead-letter store
with the reason, and is acknowledged at the broker as above. A record your
app cannot be given at all (larger than the trigger's `payload_max_bytes`,
without a stable identity under a work policy, or undecided by the trigger's
filter) is dead-lettered without a delivery.

Inspect and recover them with `gregale trigger records <id> --state
dead_letter`, `gregale trigger dlq <id>`, `gregale trigger retry <id>
<record-id>` and `gregale trigger drop <id> <record-id>`, or from the app's
[dead letters](dead-letters.md).

## Where a new trigger starts

A trigger resumes where its consumer group or durable consumer left off.
When the group or consumer is new:

| Broker | Starts at |
|--------|-----------|
| Kafka | the earliest offset still in the topic (`group` names the consumer group) |
| NATS JetStream | the start of the stream (`durable` names the consumer and is required) |
| Redis Streams | new entries only: the group is created at `$` if it does not exist |

Deleting a trigger does not delete its consumer group, durable consumer or
Redis group, so a trigger you recreate with the same name resumes where the
old one stopped instead of reading the whole topic or stream again. Kafka
removes an empty group's offsets after the broker's
`offsets.retention.minutes` (7 days by default); delete a NATS durable
(`nats consumer rm`) or a Redis group (`XGROUP DESTROY`) yourself when you no
longer want it.

## Ordering

One batch of a trigger is in flight at a time, so records reach your app in
the order the poll returned them: per partition for Kafka, per stream for
NATS and Redis. A retried record is redelivered in a later batch, after
records that followed it, so do not rely on order across a failure. Kafka
commits stay in order: nothing after a retried record is committed until it
settles. While a whole batch of Kafka records waits for retries, the trigger
reads no new ones, so choose a `batch_size_max` above the number of records you
expect to fail at once. NATS and Redis triggers go on with newer records.

## Throughput, fairness and limits

| Limit | Pro | Scale |
|-------|-----|-------|
| Triggers per app / per account | 10 / 50 | 50 / 200 |
| Records per batch (`batch_size_max`) | 500 | 5,000 |
| Largest record (`payload_max_bytes`) | 6 MiB | 16 MiB |
| Records per second per app | 1,000 | 10,000 |
| Broker egress per app | 50 Mbit/s | 200 Mbit/s |

Records over an app's per-second rate are not taken from the broker: they
wait there for a later poll and show as backlog, never as dead letters.

The scheduler that runs your app polls its triggers, each about once a
second. A node delivers up to 16 trigger batches at once and shares them
between accounts: each account with broker triggers on the node is owed an
even share, and accounts, and the triggers of one account, take turns. A
slow handler holds only its own trigger.

`batch_window_ms` is accepted but not applied: a batch is what one poll
returns, up to `batch_size_max`, without waiting for more records. Holding
records across polls would outlast the brokers' redelivery timers.

## Credentials and TLS

Broker credentials (Kafka SASL passwords and client keys, NATS URL
credentials, Redis passwords) are sealed when you save the trigger and
opened only by the scheduler that polls it. They never appear in API
responses or logs. Gregale connects to your broker from the platform's
egress addresses and refuses private, link-local and metadata addresses.

| Broker | TLS |
|--------|-----|
| Kafka | a `tls` block: `ca_cert`, `client_cert` and `client_key` for mutual TLS, `skip_verify` (Pro and Scale only). SASL `PLAIN`, `SCRAM-SHA-256` or `SCRAM-SHA-512` under `sasl`. |
| NATS JetStream | a `tls://` server URL |
| Redis Streams | `"tls": true`: TLS 1.2 or later, verified against public roots and the host name in `addr`, before `AUTH` is sent |

TLS is always at least version 1.2.

## Health and lag

`gregale trigger metrics <id>` (`GET /v1/triggers/{id}/metrics`) shows the
trigger's records by state and the scheduler's last view of its consumer:

- `consumer.liveness`: `healthy`; `degraded` when the last poll failed, with
  the broker's error in `last_error` (unreachable broker, rejected
  credentials, a topic that does not exist, a consumer group that cannot join); `stale` when no
  scheduler has polled it for 30 seconds.
- `consumer.lag_messages`: the backlog on the broker. For Kafka it is the
  topic's high watermark less the group's committed offset, summed over
  partitions, so a partition whose commit is held by a retried record shows
  its full backlog. For NATS it is the consumer's pending messages, for
  Redis the group's lag. Redis before version 7 does not report it, and later
  versions do not after an unread entry was deleted: Gregale then counts the
  unread entries, up to 1,000.

The same lag drives `queue_lag` autoscaling for worker pools
([scaling policy](scaling-policy.md)). Each count in the metrics stops at
100,000 (`count_limit`).
