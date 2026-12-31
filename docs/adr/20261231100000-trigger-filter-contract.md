# ADR-20261231100000: Trigger filters combine, and never lose a record

- Status: proposed 2026-12-31
- Date: 2026-12-31
- Amends: ADR-118 (trigger ops vocabulary, §6 FilterCriteria), ADR-20261101093512
  (broker trigger delivery)

## Context

A check of the broker trigger beta on production in December 2026 found that
filters lost records or did nothing:

- `POST /v1/triggers`, batch create and Git deployments dropped
  `filter_criteria` without a word, so the app received every record. Only
  `PATCH` stored it, without validation.
- In `gregale.yaml`, a filter `value` of any type failed the whole manifest.
- A clause that could not be evaluated made the scheduler acknowledge the
  record: it was neither delivered nor kept. An index into something that is
  no array counted as such an error, so records of a second shape disappeared.
- A matching `$or` skipped `$and` and `payload`.

The same routes answered a taken slug or an out-of-range number as "Briefly at
capacity", which clients retry, and stored 4294967297 attempts as 1.

## Decision

1. **One validator.** `api.FilterCriteria.Validate` serves the API, batch
   create, Git deployments and `gregale.yaml`. It refuses what the scheduler
   cannot evaluate: unknown ops, missing fields and values, and paths beyond
   `$`, `.key` and `[n]`.
2. **The filter comes first.** A trigger with a filter is created disabled,
   gets its filter, and is then enabled. A trigger whose filter cannot be stored
   is deleted. `PATCH` with `{}` clears the filter.
3. **Slots combine.** `$or`, `$and` and `payload` must all pass, when set.
4. **Missing is not an error.** A path that does not fit the record's shape is a
   missing value: `eq` and `exists` do not match it, `neq` does.
5. **Undecided records are dead-lettered.** When a clause fails and the others
   do not settle the result, or the stored filter does not decode, the record is
   dead-lettered as `poison_record` with its payload. A definite mismatch is
   still acknowledged and not kept. The record's columns hold JSON, so a payload
   that is not JSON is left out and its size noted.
6. **Off-plan triggers stop.** After a downgrade, the scheduler does not poll
   Kafka, NATS and Redis triggers. Records stay at the broker, the trigger's
   health carries the reason, and enabling one is refused.
7. **Refusals name their cause.** A taken slug or queue source is a 409, an
   out-of-range value a 400, each before the store is asked where it can be.

## Consequences

- A filter that `PATCH` accepted before and that the scheduler cannot evaluate
  now fills the dead-letter list instead of dropping records. Patch the filter,
  then replay them.
- A trigger with both `$or` and another slot may deliver fewer records than
  before.
- With Kafka's `seek-to-offset` strategy an undecided record holds its
  partition, as any poison record does.
- A filter given at creation before this change was never stored. Those
  triggers still deliver everything until the filter is patched in.
- The app dead-letter list refuses an invalid `limit`, as the account list does,
  and both refuse a cursor whose entry is gone instead of showing an empty page.
