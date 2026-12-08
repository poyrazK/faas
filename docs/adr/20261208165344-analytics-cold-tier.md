# ADR 20261208165344 · Analytics cold tier: 90 hot days in Postgres, the rest in the archive bucket

- **Status:** accepted
- **Date:** 2026-12-08
- **Amends:** ADR-20261117084505 (product analytics: raw events, §2
  retention), ADR-20261205221000 (analytics event sources and export, §5
  download)

This record has a date-and-time identifier because numbered ADRs collide
when parallel changes pick the next number.

## Context

Raw product analytics events live in `analytics_events` on the control
plane's Postgres for the plan's analytics retention: Hobby 30 days, Pro 90,
Scale 365. Measured on 1M synthetic events (2026-12-08), a row costs 437
bytes with its indexes (heap 221, indexes 216); the same events as gzipped
NDJSON cost 50 bytes. One Scale account that uses its 10M events a month for
a year holds ~52 GB in Postgres, more than ten times today's whole `faas`
database (4.2 GB) on a control plane disk that is shared with everything
else. A slimmer table only saves 18%.

Every query is already bounded to `api.AnalyticsQueryMaxDays` (90) of
range; only where that range may start depends on retention. So everything
older than 90 days is read by few paths: an events chart of an old window, a
download, and nothing else.

The owner chose (2026-12-08) to keep 90 days in Postgres and move older days
to object storage instead of shrinking the table or the retention.

## Decision

### 1. Hot window

`api.AnalyticsHotDays` (90) is how many days of raw events stay in
`analytics_events`. Plans whose retention is at most the hot window (Hobby,
Pro) are unchanged: the retention sweep deletes their events as before and
nothing is archived. Only a plan with a longer retention (Scale, 365) has a
cold tier.

### 2. Archive

apid's flag experiment reconciler archives, each pass (bounded to four
minutes), a bounded number of (environment, UTC day) pairs that are older
than the hot window, inside the plan's retention, not yet archived, of
accounts with no pending deletion:

- It first claims the day in `analytics_archive_days` (state `claimed`, a
  claim id). Every apid runs the reconciler, so a day another apid holds is
  skipped; a claim older than an hour, long past any pass, may be taken
  over.

- It reads the day's events in id order, writes them as NDJSON (one
  `AnalyticsExportRow` per line, the download shape), gzips the stream and
  seals it with age to the **account** seal domain (`accountRecipients`),
  whose reader is apid. Raw events carry customer ids and properties, so the
  archive is never stored in the clear.
- It puts the object at
  `faas-analytics/{account}/{environment}/{YYYY}/{MM}/{DD}.ndjson.gz.age` in
  the runtime-log archive bucket, with apid's existing read-write archive
  credentials (`FAAS_LOG_ARCHIVE_*`). No new bucket, credential or key.
- It marks the day `done` only if its claim is still live, writing the
  day's per-event summary (§3) in the same transaction, then deletes the
  day's rows from `analytics_events` in batches. Raw rows are deleted only
  from a done day, so every sealed object holds the whole day; a crash
  before done re-archives the same day under the same key.
- A day that fails waits an hour before it is tried again, and a failed
  expiry is skipped, so failures never stall the rest.
- A day is archived once. Events that arrive later for an archived day are
  already outside `FlagEventMaxAge`, so they cannot exist.

Without an archive bucket (dev, a control plane not yet unsealed) nothing is
archived and Scale keeps its full retention in Postgres, as today.

The retention sweep deletes archived objects, their rows and summaries once
a day leaves the plan's retention, and objects of an environment that no
longer exists. Account deletion erases the account's `faas-analytics/`
prefix before the account row goes (DPA §11), next to the runtime-log
erasure.

### 3. Daily summaries

`analytics_daily` keeps, per environment, event name and UTC day: events,
distinct customers, distinct subjects and the value sum. The archiver writes
it from the rows it is about to delete. An events chart whose range starts
before the hot window is answered from summaries for archived days and from
raw rows for the rest, and only in the shape summaries can answer: day
buckets, no breakdown, no property filter. Units of a day are that day's
distinct units. Any other query that reaches before the hot window is
refused with `analytics_range_archived`, which names the hot window and the
download. An apid without an archive bucket archives nothing and refuses
nothing.

### 4. Funnels, retention, cohorts, experiments

These read raw rows only and are bounded to the hot window. Experiments and
rollout metrics never read `analytics_events` past the hot window today.

### 5. Download

The download (`gregale insight export`, `GET .../analytics/export`) reads
archived days from the archive and newer days from Postgres, oldest first.
Its cursor is opaque: an archived page's cursor names the day and the last
id; a Postgres page's is the last id, as before. The Postgres part skips
rows of done days, which may still be being deleted, and keeps every other
day, so a day that failed to archive is still downloaded. An apid that
cannot read the archive answers 503 `analytics_archive_unavailable`. Bucket and webhook exports
read Postgres and are unchanged: they run daily, well inside the hot window.

## Consequences

- A fully used Scale account holds ~13 GB in Postgres instead of ~52 GB, and
  ~6 GB a year in the archive bucket.
- Old windows lose breakdowns, filters and sub-day buckets; the download
  still has every event.
- A day is sealed in apid's memory, and each download page re-reads its
  archived day from the start (stopping at the page's end). Both scale with
  the day's size; a day of millions of events wants per-day parts, a
  follow-up if one appears.
- The archive depends on the runtime-log archive bucket. An apid without one
  reports it already (`apid_log_archive_enabled`), and analytics simply stay
  hot.
- `apid_analytics_archive_days_total{status}` and
  `apid_analytics_archive_expired_days_total` count archive work; a failing
  day is retried next pass and its rows stay.
- A deleted end customer's events leave Postgres at once (foreign key) but
  stay in archived days until those days leave the retention.
