# ADR-20261231200000: NATS triggers follow the server, and no retry is stuck

- Status: proposed 2026-12-31
- Date: 2026-12-31
- Amends: ADR-20261101093512 (broker trigger delivery), ADR-20261231180000
  (records a broker dropped)

## Context

After Kafka and Redis Streams, NATS JetStream triggers were run against a real
server. Any payload was delivered, and failing messages did not block newer
ones. These did not work:

- A message the stream dropped while its record waited for a retry (deleted,
  aged out, discarded) never came back. The record stayed in `retry` forever.
  Kafka and Redis had the same gap when the scheduler restarted in between.
- The wrapper that shares connections hid the progress signal, so the server
  handed out a message again when its handler ran longer than 30 seconds.
- A poll on a lost connection returned nothing and no error, so the trigger of a
  server that was down looked healthy.
- A deleted consumer was created again at the start of the stream. Messages
  whose records were past their retention ran again.
- A durable consumer its owner had created to start elsewhere was refused,
  because the trigger tried to change its start.
- Record delivery did not name the message's subject, which a trigger on
  `orders.>` needs.
- Messages read before a fetch failed waited 30 seconds for the server to hand
  them out again.

## Decision

1. **Overdue records go on from storage.** Once a minute each Kafka, NATS or
   Redis trigger looks for unfinished records more than two minutes past due and
   delivers them from their stored copy. If the broker hands one over later, it
   is settled without running again. A record of a work policy may be waiting for
   its lane, so it is left alone.
2. **The progress signal passes through the wrapper.**
3. **A lost connection fails the poll,** with the connection's error.
4. **A deleted consumer goes on where it was.** The scheduler remembers the first
   message not settled while it runs, counting those an earlier poller left
   unsettled at the server. It starts from the beginning of the stream when it
   does not know the position, or when the stream was created again. If it cannot
   look the stream up it tries again later.
5. **An existing durable consumer keeps its settings,** except the subject, the
   ack wait, the delivery limit and the inactivity limit. A consumer that an old
   release created as ephemeral is replaced at its position, since the server
   removes it when idle even after it is made durable. One whose ack policy is not
   `explicit` is refused: `all` settles messages that are not stored yet, `none`
   forgets a message as it is sent.
6. **The subject is delivered** as `X-Gregale-Record-Subject`.
7. **Messages read before an error are delivered.** The next poll reports it.
8. **A NATS user that may not look up consumers or streams keeps working** the way
   it did before: the consumer is created or updated without a lookup.
9. **A record stored without its payload is never delivered.** If the scheduler
   stopped before such a record was dead-lettered, the replay dead-letters it.
10. **The tests embed the official NATS server,** so CI runs a real one.

## Consequences

- A record the broker lost is retried about two to three minutes late.
- If the consumer is deleted while the scheduler is not running, the stream is
  read from the start. Records still kept are not run again.
- The NATS server joins `go.mod` for tests only. Its version is held at one that
  builds with the Go release in use.
