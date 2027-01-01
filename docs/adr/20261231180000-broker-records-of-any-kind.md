# ADR-20261231180000: Broker triggers deliver any record, and follow the broker

- Status: proposed 2026-12-31
- Date: 2026-12-31
- Amends: ADR-118 (Kafka and Redis pollers), ADR-20261101093512 (broker trigger
  delivery), ADR-20261231100000 (undecided records)

## Context

Kafka and Redis Streams triggers were run against real brokers (Kafka 4.1,
Redis 8 and 6.2) for the first time in December 2026. The unit tests use fakes,
and the one Kafka test against a real broker could not pass. Plain JSON records
worked. These did not:

- A record that is not JSON (text, Avro, Protobuf, an empty body or tombstone,
  JSON with `\u0000`) failed its insert into `trigger_records`, whose columns
  are `jsonb`. It was never delivered, spent no attempt and never
  dead-lettered. A batch of them stopped a Kafka trigger, whose health stayed
  healthy.
- kafka-go's group reader never reads a partition added later, or a topic
  created after its trigger. It ignores the broker's list of aborted
  transactions, and returns transaction markers as records.
- A Redis entry trimmed from its stream before its retry left its record in
  `retry` forever. Trimmed before Gregale stored it, it reached the app as
  `null`.
- A batch of failing Redis entries held back every newer one, because pending
  entries are read oldest first.
- After a stream or group was deleted, every poll failed until the scheduler
  restarted.
- A Redis group's lag read 0 before Redis 7, and -1 after an unread entry was
  deleted. The health row refuses a negative lag, so it was not written.
- The Kafka message key never reached the app.

## Decision

1. **The app gets the broker's bytes.** A payload that `jsonb` cannot hold is
   stored as base64 in a JSON string, with `payload_encoding: base64` in the
   record's metadata, and is decoded for a delivery from storage. A NUL in a
   header value becomes U+FFFD. A header that HTTP cannot carry is left out of
   record delivery.
2. **The Kafka consumer is franz-go.** It reads committed records only, follows
   new topics and partitions within 30 seconds, and commits past transaction
   markers. It offers kafka-go's group assignors, so both can share a group
   during a rollout. When a partition moves to another consumer, the trigger
   forgets its records and does not commit it. kafka-go stays for the lag
   reader.
3. **A missing topic is an error.** The trigger's health says so until the topic
   exists.
4. **The key is delivered** as `X-Gregale-Record-Key`, or
   `X-Gregale-Record-Key-Base64` when it is not printable ASCII, and as `key` or
   `key_base64` in the metadata.
5. **A record its broker dropped goes on from storage.** It keeps its attempts
   and its due time. One that was never stored is dead-lettered as
   `poison_record`, with `payload_missing` in its metadata.
6. **A cooling Redis entry is passed over,** so newer ones are read. Reading
   stops while 10,000 entries wait.
7. **A deleted Redis stream or group is created again** where the group had
   read to, or from the start when the new stream's IDs are lower.
8. **Redis lag is counted** on the server when Redis does not know it, up to
   1,000 entries.
9. **The tests run on real brokers too.** `TestBrokerE2E*` uses in-process
   brokers in CI, and real ones when their addresses are set.

## Consequences

- An app that only parses JSON now sees records that used to vanish. They fail,
  retry and dead-letter like any other.
- A record the filter cannot decide keeps its payload, also when it is not JSON.
- A partition is read again from its committed offset after a rebalance.
  Records that had succeeded are recognised by their identity and not run again.
- Kafka still reads no new records while a full batch waits for retries, so that
  the payloads it holds stay bounded (ADR-20261101093512). The first dead letter
  or success frees a place.
