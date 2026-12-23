# S3 replication pilot

Run the operator pilot with two ready, private versioned buckets in the same
app and scope on different Gregale storage backends. Reserve the target bucket
for this policy and give the worker exclusive write access. Give its Gregale
token source read and destination read and write access. The destination
prefix starts empty. Pause source writes during enrollment to establish the
starting point, then resume them after enrollment returns.

The pilot queues new confirmed creates and overwrites. Each work record
identifies an exact public source version. The worker copies a version while
it is current, and marks delayed work for an older version as superseded.
Backfill queues existing current immutable versions. Keep source versions
available during the pilot so the scanner can resume from its saved boundary
and the worker can recognize source history that has moved backwards. Each
bucket can participate in one policy.

The pilot supports objects up to 1 GiB. On a destination that advertises
SHA-256 signed PUTs, copies use guarded signed PUT up to the lower of 64 MiB
and the destination's single-PUT limit. Other nonempty copies use conditional
multipart uploads with SHA-256 part checksums. Empty objects require a
destination that supports SHA-256 signed PUTs.
Both placements must return immutable public versions and verified object
headers, metadata, and tags. The worker uses the destination bucket's
normal write accounting, defaults, and tracked receipts.

## Enroll and run

Apply the normal database migrations. Set `GREGALE_REPLICATION_DATABASE_URL`
to the control database using the operator's private credential mechanism.
Set `GREGALE_REPLICATION_API_URL` to the management API base and
`GREGALE_REPLICATION_TOKEN` to the worker's scoped token. Keep credentials
in the environment or a secret store. Build from the repository root.

```sh
go build ./cmd/s3-bucket-replicator
./s3-bucket-replicator enroll --app demo --source SOURCE_BUCKET_UUID \
  --target TARGET_BUCKET_UUID --prefix reports/
./s3-bucket-replicator run --policy POLICY_UUID
```

Enrollment prints the policy UUID. Use `run --once` to process at most one
due row. The worker needs private scratch space for one staged object.
Concurrent workers coordinate through a database lease. The worker budgets time
for source staging, upload, and destination verification based on object size
and the minimum supported gateway transfer rate. It renews the lease during
longer transfers. If a worker stops, its lease expires within two minutes for a
single PUT or twelve minutes for multipart. PostgreSQL keeps the upload identity,
verified part checksums and ETags, and completion intent. A replacement worker
may reread the pinned source version into
scratch space and uploads only parts the destination has yet to confirm.
After completion the worker reads the exact destination version and verifies
its full SHA-256, headers, metadata, and tags before recording success.

## Backfill existing objects

After enrollment, run the backfill alongside the normal copy worker.

```sh
./s3-bucket-replicator backfill --policy POLICY_UUID
```

The scanner reads up to 100 source versions per request and commits each page's
work and continuation together in PostgreSQL. If a continuation key's current
version is absent from the page, the scanner checks that key before advancing.
Restart the same command after an interruption. Use `backfill --once` to
checkpoint at most one page per invocation.
A completed scan can be invoked again to read its status. Pausing the copy
worker still allows inventory and live writes to queue work.

The listing observes the source as it changes. Post-enrollment writes with
confirmed receipts enter the same queue even when a write happens behind
the scan cursor. A version found by both paths shares one work row. The worker
checks that a version is still current before copying it. Backfill skips
historical versions, current delete markers, and current objects with a mutable
`null` version ID. Live customer deletes can be captured after the policy opts in.

In `status`, `backfill.enumeration_completed_at` indicates the last page was
committed. The separate backfill counts show work awaiting copy, blocked by a
failure, verified at the destination, or superseded at the source. Check
both the enumeration timestamp and the copy counts when monitoring progress.
The policy-wide counts also include live writes outside the backfill.

## Replicate customer delete markers

Apply the marker migrations and upgrade the control API and operator worker.
With the copy worker stopped and its lease released, enable marker capture.

```sh
./s3-bucket-replicator enable-delete-markers --policy POLICY_UUID
./s3-bucket-replicator run --policy POLICY_UUID
```

Use versioned S3 placements that support creating and listing delete markers.
Keep the replica under the policy's exclusive write authority, including
native credentials. The journal verifies the exact expected destination
version under Gregale's key mutation fence before creating a marker. It
keeps the attempt ID through retries and reconciles ambiguous provider
responses by reading version history. Later writes can make the key visible
again while earlier versions stay available.

Capture applies to confirmed customer-created markers after activation. The
pilot skips lifecycle expirations, permanent version removals, and prior
markers found by backfill. Enable the option only after testing the target's
marker and recovery behavior. Use the status field `delete_markers_enabled`
to confirm enrollment.

## Qualify a staging placement pair

Deploy the candidate control API and build the worker from the same candidate
commit. Use two empty, private, disposable versioned buckets on different
backends in the same app and scope. The source needs guarded signed PUTs with
SHA-256 for the small fixtures. The command uses conditional SHA-256 multipart
uploads to seed the 65 MiB source fixture when it exceeds the signed PUT limit,
including on the proxied profile. The destination needs conditional SHA-256
multipart uploads, ordinary delete markers, and exact-version deletion of the
disposable fixtures. Use a multipart part limit of at least 5 MiB for the large
fixture. Supply the operator database using the variables above. Give the
staging token read and write access to both disposable buckets.

```sh
GREGALE_REPLICATION_LIVE_TEST=1 ./s3-bucket-replicator qualify \
  --app STAGING_APP --source SOURCE_BUCKET_UUID --target DESTINATION_BUCKET_UUID \
  --commit CANDIDATE_GIT_SHA --evidence replication-evidence.json
```

The command seeds an object history large enough to span inventory pages,
reconstructs the scanner after its first checkpoint, and writes an overwrite
behind that cursor. The worker intentionally stops after saving a multipart
part checkpoint and drops a successful destination marker response. Replacement
workers use the same journal, parts, and deletion receipt. The command verifies
both backfilled and live data, a retained destination version after deletion,
successful recreation, and rejection of a delayed delete targeting the older
destination version.

The command then removes the exact verified destination version of the
65 MiB fixture and confirms a completed audit finds that replica missing. It
enqueues a repair, hides the successful multipart completion from the worker,
and checks that a replacement worker recovers the same session and verifies
exactly one replacement version. A separate fixture gets a competing
destination write after its repair is queued. The command verifies that the
repair blocks before writing and that the competing version remains current.
The exact-version deletions are limited to objects copied under the run's
disposable prefix.

Passing evidence records the candidate commit, source and destination backend
IDs and fingerprints, and the audit, repair, and version IDs from the recovery
and conflict probes. Copy samples measure source queue admission to destination
verification. The repair sample measures repair admission to verified
replacement. Both include interruptions and scheduled retry delays. For
throughput or lag percentiles, repeat the qualification or run a sustained
load test on the qualified pair.

```sh
./s3-bucket-replicator qualify-check --evidence replication-evidence.json \
  --commit CANDIDATE_GIT_SHA \
  --source-backend SOURCE_BACKEND_ID --source-fingerprint SOURCE_FINGERPRINT \
  --target-backend DESTINATION_BACKEND_ID --target-fingerprint DESTINATION_FINGERPRINT
```

Supply the expected backend IDs and fingerprints from the candidate placement
records. Evidence is directional. The verifier requires version 2 evidence
with the repair outcomes and latency sample. The command pauses its policy and retains
the disposable fixtures for inspection. It prints the policy ID and prefix
so operators can locate fixtures after an interrupted or failed run. Retire
the disposable buckets through normal staging cleanup before provisioning the
next pair.

## Inspect and retry

```sh
./s3-bucket-replicator status --policy POLICY_UUID
./s3-bucket-replicator retry --policy POLICY_UUID --work WORK_ID
./s3-bucket-replicator pause --policy POLICY_UUID
./s3-bucket-replicator resume --policy POLICY_UUID
```

Status reports the oldest pending or blocked operation, the last verified
replication operation, and recent failures with work IDs. A pending failure
includes `next_retry_at`, the earliest time a worker can claim it. PostgreSQL
keeps this time across worker restarts. Other keys can continue while a key waits.

- `backing_off` means an operation hit a transient error or can safely retry
  after a confirmed write failure. Consecutive retries for the same reason
  start at 7.5–15 seconds and back off with jitter to a five-minute ceiling.
- `awaiting_receipt` means the worker is checking a saved attempt. Polls start
  at 2.5–5 seconds and back off with jitter to a 30-second ceiling. The worker
  keeps the upload, multipart, or deletion checkpoint while it reconciles.
- `conflict` means the destination has changed. `blocked` covers other
  conditions that require operator action. Both pause subsequent work on that key.

The worker blocks a row after eight confirmed failures that would otherwise
allow a fresh upload attempt. Receipt polling and transient lookups leave
`confirmed_failures` unchanged. Resolve the reported cause before using
`retry`. That command resets the budget and keeps any saved attempt and proof.

Pause after stopping the worker or waiting for its lease to end. The policy
continues capturing writes while paused. Resume starts draining the queue again.


## Audit destination replicas

Use a token that can read destination versioning, current versions, and retained
version metadata. The audit writes its checkpoints and findings to the operator
database. It can run on a paused policy or alongside the replication worker.

```sh
./s3-bucket-replicator audit --policy POLICY_UUID --once
./s3-bucket-replicator audit --policy POLICY_UUID
./s3-bucket-replicator audit --policy POLICY_UUID --report
```

`--once` checks and checkpoints up to 32 keys. A later invocation resumes
the active audit. After completion, an invocation without `--report` starts
a fresh audit. `status` shows the latest audit's coverage and the policy's
last completed audit time.

The scan checks previously verified destination keys up to the last recorded
key at audit start. It compares version IDs, ETags, and delete-marker states.
Keys added behind the cursor can appear in the next audit. Treat the report
as observations collected over the scan window. The audit only reads bucket
metadata, preserving both buckets and the replication queue.

- `missing` means the recorded destination version is absent.
- `head_changed` means the recorded version is retained and the current
  destination version or its recorded metadata differs.
- `unverified` means a provider lookup failed or the responses were inconsistent.
- `deferred` means the recorded head changed during the check or a saved copy
  attempt for the key is still pending. Check it in a later audit.

The report includes up to 100 findings per response. Pass the returned audit
`id` and `next_after` to continue.

```sh
./s3-bucket-replicator audit --policy POLICY_UUID --report --audit-id AUDIT_UUID --after 'LAST_KEY'
```

`--report` reads saved results using the operator database connection. Use
the report to investigate drift before starting any repair.

### Schedule replica audits

Configure an audit cadence for a pilot policy, then run a dedicated audit
worker with destination-read permissions. The worker uses the same database
and API environment variables as a manual audit.

```sh
./s3-bucket-replicator audit-schedule --policy POLICY_UUID --interval 24h
./s3-bucket-replicator audit --policy POLICY_UUID --scheduled --max-pages 4
```

The cadence accepts intervals from 1 hour through 30 days. A policy without a
completed audit is due immediately. A completed manual or scheduled audit
satisfies the cadence. The worker checks the schedule every minute between
batches. Each batch checks up to four pages by default, and each page checks
up to 32 keys. Use `--scheduled --once` to run one bounded batch from an
external timer. A replacement worker can resume the saved cursor when the
previous worker releases its lease or the lease expires.

A paused policy or disabled schedule stops scheduled work at the next page
boundary. A manual audit can still run on a paused policy. The disable
command preserves the saved audit reports.

```sh
./s3-bucket-replicator audit-schedule --policy POLICY_UUID --disable
```

The worker needs the same database permissions as a manual audit, plus
SELECT and UPDATE on `object_replication_audit_schedules`. The operator role
that configures schedules also needs INSERT on that table.

Grafana shows the last completed audit, its reviewed-key count and findings,
and the policy's freshness deadline. These results stay visible while the
next scan is in progress.

- **Audit overdue.** Enabled schedules alert 15 minutes after the freshness
  deadline. The deadline is one interval after the later of schedule
  configuration and the last audit completion. Check the audit worker and
  the policy's `audit` and `audit_schedule` status.
- **Destination drift.** Enabled schedules alert when the last completed audit
  reports missing replicas or changed heads. Read the saved report, then use
  a batch repair preview for eligible missing replicas. Review unverified and
  deferred counts to understand how much of the scan could be verified.

## Audit source coverage

Run this audit after backfill enumeration completes. It lists source versions
under the enrolled prefix and compares current immutable data versions up to
1 GiB with recorded replica heads and exact-version copy work. Use the usual
audit database and API environment variables with source version-list access
and versioning read access on both enrolled buckets.

```sh
./s3-bucket-replicator source-audit --policy POLICY_UUID --once
./s3-bucket-replicator source-audit --policy POLICY_UUID
./s3-bucket-replicator source-audit --policy POLICY_UUID --report
```

Each page lists up to 32 versions. Re-running the command resumes its saved
cursor. A full invocation runs to completion and can be called by a periodic
operator job. The audit reads object metadata and stores coverage checkpoints
and findings. Grafana uses the last completed scan while a new one is running.

- **Replicated** means the recorded destination head corresponds to that
  exact source version. The destination audit verifies that the replica
  still exists.
- **Queued** and **blocked** identify exact-version copy work already in the
  replication journal.
- **Gap** means the source version was confirmed current and had neither a
  matching replica head nor pending or blocked exact-version copy work when
  the page was checkpointed.
- **Deferred** means the source changed during the check or its recorded
  coverage changed before it could be confirmed. **Unverified** means the
  source lookup failed or returned inconsistent metadata.
- **Skipped** includes current delete markers, mutable null versions, and
  objects outside the replication pilot's supported size or key limits.

A scan records observations over its scan window. Each run stops at the
first page checkpoint after 24 hours or when it reaches the end of the
listing. If more pages remain, the next run continues from the saved cursor.
A report marked `partial` covers a segment of the listing. Its confirmed gaps
are available for replay, and readiness reports incomplete coverage. Once the
scan reaches the end, the next run starts at the beginning to pick up versions
created behind the cursor. If a page fails after the window expires, the worker
closes that audit as partial and retains the last committed cursor and findings. The report includes paginated key and
version details for gaps, deferred checks, and unverified checks. Use the
returned `id` and `next_after` with `--report --audit-id ID --after KEY` to
read more findings. Policy `status` includes the latest source audit summary.

Prometheus alerts after five minutes of confirmed gaps on an enabled policy
after backfill enumeration. A gap remains visible across audit segments until
a newer completed segment covers that key with conclusive evidence. The
following command lists outstanding findings and their replay audit IDs.

```sh
./s3-bucket-replicator source-audit --policy POLICY_UUID --open-gaps
```

The list includes findings from earlier audit segments, including observations
made before backfill completed. Only gaps confirmed after backfill qualify for
the coverage alert. Pass `next_after` with `--after KEY` to continue.

### Schedule source coverage audits

Opt in per policy and run a dedicated source audit worker with the same
read permissions as a manual source audit.

```sh
./s3-bucket-replicator source-audit-schedule --policy POLICY_UUID --interval 24h
./s3-bucket-replicator source-audit --policy POLICY_UUID --scheduled --max-pages 4
```

Scheduled source audits begin after backfill enumeration. A completed
manual or scheduled source audit that started after backfill satisfies
the cadence. The worker checks for due audits every minute between
batches and checkpoints up to four pages per batch by default. Use
`--scheduled --once` for one bounded batch from an external timer. A
replacement worker resumes the saved cursor when the lease expires.
The destination audit has its own cadence, lease, and freshness deadline.

Pause the policy to stop scheduled batches at the next page boundary.
Disable source scheduling with
`source-audit-schedule --policy POLICY_UUID --disable` and use
`source-audit --report` to inspect the saved results.

Give the source worker's database role SELECT and UPDATE on
`object_replication_source_audit_schedules` in addition to the permissions
for manual source audits. The database updates the open-gap projection as the
schema owner when an audit closes. Operators listing open gaps need SELECT on
`object_replication_policies` and `object_replication_source_open_gaps`. The role
that configures the schedule also needs INSERT on the schedules table.

The freshness deadline is one interval after the latest of schedule
configuration, backfill completion, and the most recent eligible source
audit completion. On an enabled policy, the overdue alert fires 15
minutes after that deadline. Grafana shows the deadline alongside the
last completed coverage scan. Use the policy's `source_audit` and
`source_audit_schedule` status to check progress and cadence.

### Replay confirmed source gaps

Use a finding's `audit_id` from `source-audit --open-gaps` to preview a batch
of confirmed gaps from that completed audit. Add `--apply` to enqueue eligible
versions in the normal copy queue. Applying a replay requires INSERT and UPDATE
on `object_replication_work` in addition to the permissions used by preview.

```sh
./s3-bucket-replicator source-replay --policy POLICY_UUID --audit-id AUDIT_UUID --limit 25
./s3-bucket-replicator source-replay --policy POLICY_UUID --audit-id AUDIT_UUID --limit 25 --apply
```

Each batch checks up to 25 findings by default and accepts a limit of 100.
Preview and apply both check that the audited immutable version still matches
the current source head and fits the pilot's size limit. The copy worker
handles conditional destination writes, verified completion, and retries.
Replay records the source audit ID in the work event ID.

- **Eligible** is a version that can be enqueued at the time of preview.
- **Enqueued** includes the work ID admitted by this batch. Replay can reuse a
  superseded work row when its exact source version is current again and the
  replica has no recorded head for that key. A saved multipart attempt can be
  replaced after its receipt confirms an abort or expiry without completion.
- **Existing** includes the work ID and state of a matching live, backfill,
  or replay item. Check policy status and use the ordinary work retry
  command for a blocked item after resolving its cause.
- **Skipped** includes a reason, such as a superseded source version or an
  already recorded replica head.

Pass the returned `next_after` as `--after 'LAST_KEY'` to continue. If a batch
stops on an error, it prints completed outcomes and a continuation just
before the unresolved finding. With an empty continuation, repeat the same
batch. Repeated applies return the existing work ID for each admitted version.
After the copy worker drains the replay items, the next completed source
audit updates coverage and clears resolved gaps. Run a manual scan for an
immediate check.

## Repair a missing replica

Choose a `missing` finding for a data object up to 1 GiB from a completed
audit. Preview the repair, then add `--apply` to enqueue it.

```sh
./s3-bucket-replicator repair --policy POLICY_UUID --audit-id AUDIT_UUID --key 'OBJECT_KEY'
./s3-bucket-replicator repair --policy POLICY_UUID --audit-id AUDIT_UUID --key 'OBJECT_KEY' --apply
```

The preview checks that the exact source version is still current and that
the destination has neither a current object nor a delete marker. At or below
the worker's single-PUT cutoff, it uses a create-only signed PUT and rechecks
the destination after obtaining the tracked upload. Larger repairs require
conditional multipart completion with SHA-256 on the destination. The control
plane checks the destination after taking custody of the key and before
dispatching completion, including a check for delete markers. Keep the pilot's
exclusive destination write access in place. [S3 conditional write behavior](https://docs.aws.amazon.com/AmazonS3/latest/userguide/conditional-writes.html#conditional-write-behavior)

Run the usual replication worker to drain the repair. Each missing destination
version has a durable repair ID shared by repeated apply requests. The worker
resumes multipart repairs from the saved session, verified parts, and completion
intent. After an uncertain response the worker uses the existing receipt or
session to recover and verifies the replacement before advancing the recorded
replica. `status` shows recent repairs
including their destination version, failure code, and next retry time.

If a repair blocks, investigate the cause before retrying it. A competing
destination version requires operator resolution.

```sh
./s3-bucket-replicator retry --policy POLICY_UUID --repair REPAIR_UUID
```

### Repair a page of missing replicas

Preview or apply one page from a completed audit. A page defaults to 25
missing findings and accepts limits from 1 through 100.

```sh
./s3-bucket-replicator repair --policy POLICY_UUID --audit-id AUDIT_UUID --batch --limit 25
./s3-bucket-replicator repair --policy POLICY_UUID --audit-id AUDIT_UUID --batch --limit 25 --apply
```

The report gives each key a disposition. `eligible` is a preview result,
`enqueued` is a newly admitted repair, and `existing` includes the earlier
repair ID and its current state. `skipped` includes a reason, such as a
competing destination, busy key, stale finding, or delete marker. Each key
uses the same rechecks and queue admission as a single repair.

Use the same command and cursor to apply the page you previewed. Pass the
returned `next_cursor` as `--cursor` to continue on the same policy and audit.
The limit counts findings examined, including skipped keys.

If a provider or database error interrupts the page, the command prints
completed outcomes, exits with an error, and returns a cursor just before the
unresolved key. With no returned cursor, rerun the page from its original
cursor or the beginning. An apply replay reuses repair IDs for keys already
admitted, and the usual replication worker drains the jobs.

## Scrub replica checksums

Run an operator scrub to verify the stored bytes of recorded destination
replicas. The scrub reads each exact destination version and compares its
full SHA-256 with the proof saved by the completed copy or repair that
produced that version. It uses the audit connection settings with permission
to read destination versioning and sign versioned GETs. For database roles
with explicit grants, give the scrub worker read access to replica heads,
copy work, and repairs, plus SELECT, INSERT, and UPDATE on
`object_replication_scrubs` and SELECT and INSERT on `object_replication_scrub_findings`.

```sh
./s3-bucket-replicator scrub --policy POLICY_UUID
./s3-bucket-replicator scrub --policy POLICY_UUID --report
```

Each invocation checks up to eight recorded data heads. The default read
budget is 64 MiB plus one byte. The scrub reserves each expected object size
plus one byte to detect oversize responses. The read stream feeds SHA-256
directly. Repeat the command to resume from its last committed object. If the
batch cannot fit the next object, it reports
`next_read_bytes`. Use that value with `--max-bytes` to admit the next read.
A scan has a single worker lease. Another process can resume after the
lease is released or expires.

The report includes checked bytes, object counts, and findings. A
`checksum_mismatch` means a complete, version-bound read returned a different
digest. An `unverified` result records a failed or inconsistent read.
The `unproven` count covers heads without usable proof for that version, and
`deferred` counts heads that changed before the checkpoint. Reported bytes
count reads through the last committed object.

Use `--report --scrub-id ID --after KEY` with the returned `id` and
`next_after` to read more findings. Policy status shows the latest scrub's
progress. Grafana shows the last completed scrub's bytes and outcomes.

### Repair a confirmed checksum mismatch

Use a completed scrub's `checksum_mismatch` finding to repair one current
replica up to 1 GiB. This path uses the pilot's private versioned buckets
and exclusive destination write access. Objects above the worker's single-PUT
cutoff require conditional multipart completion and SHA-256 part checksums.
Preview the exact key before adding `--apply`.

```sh
./s3-bucket-replicator repair --policy POLICY_UUID --scrub-id SCRUB_UUID --key 'OBJECT_KEY'
./s3-bucket-replicator repair --policy POLICY_UUID --scrub-id SCRUB_UUID --key 'OBJECT_KEY' --apply
```

Each preview or apply reads the pinned source and verifies its full SHA-256
against the completed copy or repair proof. The worker repeats that check
before preparing a replacement. For a single PUT, the worker rechecks the
exact damaged version after tracked write admission takes custody of the
key. For multipart, the control plane rechecks the exact native version
under key custody before dispatching conditional completion. Both paths
also require the damaged version's ETag.

The write creates a new destination version and retains the damaged
version in bucket history. The repair journal tracks the upload receipt
across restarts. Multipart repairs resume their saved session and verified
parts. The worker advances the recorded replica head after
verifying the replacement bytes, metadata, and tags. Repeated apply
requests for the same version return the existing repair ID.

If the source proof differs or another destination version is current,
the repair reports a conflict. Check the job in policy status before
retrying. Verification of the replacement clears its open integrity finding.
Another scrub can confirm the new version independently.

### Repair a page of checksum mismatches

Preview one page of confirmed mismatches from a completed scrub.

```sh
./s3-bucket-replicator repair --policy POLICY_UUID --scrub-id SCRUB_UUID --batch --limit 25
```

The report shows eligible repairs, existing repair IDs, and skipped keys
with reasons. The default batch limit is 25 findings, with a maximum of 100.
The default source read budget is 64 MiB plus one byte. Each attempted source
read reserves the object's size plus one byte. Existing repair IDs can be
returned without another source read.

To apply only the page you previewed, use the same starting cursor, set
`--limit` to the number of items returned by that preview, and add `--apply`.
The command rechecks the source checksum and exact destination version
before queueing each new repair. The replication worker drains the jobs.

Pass `next_cursor` as `--cursor` to continue with the same policy and scrub.
If the next object exceeds the remaining budget, the report includes
`next_read_bytes`. Use a budget of at least that size with `--max-bytes` for
the next invocation. If a provider or database error interrupts the page,
the report includes the outcomes so far and a cursor before the unresolved
key. Repeating an apply returns the existing IDs for any committed repairs.

### Schedule checksum repair previews

Enable one policy and run a dedicated preview worker. It checks confirmed
mismatches from the latest completed scrub, including scrubs run by hand.
The preview reports eligibility and conflicts without queueing repairs.

```sh
./s3-bucket-replicator repair-preview-schedule --policy POLICY_UUID --limit 25 --max-bytes 67108865
./s3-bucket-replicator repair-preview --policy POLICY_UUID
```

The worker claims at most one page per minute for the policy. It saves the
scrub ID, cursor, outcome counts, and reserved source read bytes after each
page. Restart the worker to resume. When a newer scrub completes, its
findings start a new preview. Use `repair-preview --once` for a single
scheduled batch from an external timer.

The `repair_preview` section in policy status shows eligible and existing
repair counts and skips by reason. A `budget_wait` state includes the bytes
required for the next object. Increase the configured budget to resume.
Pausing the replication policy or passing `--disable` to
`repair-preview-schedule` stops new preview batches and preserves the last
results.

With explicit table grants, give the preview worker SELECT and UPDATE on
`object_replication_repair_preview_schedules` and the read grants used for
scrubs and repair previews. The operator configuring the schedule also
needs INSERT on that table. Grant status readers SELECT on it to show the
preview section.

### Enable automatic checksum repairs

Opt in for a replication policy and set a rolling hourly cap on new
automatic jobs. The worker checks one page of confirmed mismatches from
the latest completed scrub at a time.

```sh
./s3-bucket-replicator auto-repair-schedule --policy POLICY_UUID --limit 25 --max-bytes 67108865 --max-repairs-per-hour 2
./s3-bucket-replicator auto-repair --policy POLICY_UUID
```

The worker verifies the source checksum and the exact damaged destination
version before admission. The policy, schedule lease, and hourly cap are
checked in the same transaction that creates the repair job. An existing
repair ID does not consume a slot. The replication worker drains the
queued jobs.

Policy status shows automatic repairs queued in the last hour, per-scrub
outcomes, and the next admission time when the cap is reached. Each recent
repair also identifies whether it was queued automatically. The automatic
worker saves its own cursor and can resume after a restart. Use
`auto-repair --once` to run one due page from an external timer.

Pause the policy or run `auto-repair-schedule --policy POLICY_UUID --disable`
to stop new automatic admissions. The repair journal retains jobs already
accepted. The automatic scheduler and the preview scheduler have separate
settings and progress.

With explicit table grants, give the automatic worker the grants used for
manual corruption repair and SELECT and UPDATE on
`object_replication_auto_repair_schedules`. The configuring operator also
needs INSERT on that table. Grant status readers SELECT on it to show the
automatic repair section.

### Schedule checksum scrubs

Opt in per policy, choose a cadence and byte budget, then run a dedicated
scrub worker. A completed manual or scheduled scrub satisfies the cadence.

```sh
./s3-bucket-replicator scrub-schedule --policy POLICY_UUID --interval 24h --max-bytes 67108865
./s3-bucket-replicator scrub --policy POLICY_UUID --scheduled
```

Each scheduled batch inherits the stored byte budget and the eight-head
limit. The database admits at most one scheduled batch start per minute
for each policy. Scrub budgets time for each read based on object size and
extends its lease for longer reads. Another worker can resume after the
lease expires.
Use `scrub --scheduled --once` for a single batch from an external timer.
Use `scrub-schedule --policy POLICY_UUID --disable` to disable the cadence.

If the next exact-version read exceeds the entire batch budget, Grafana
and `scrub_schedule` status show the bytes required to continue. An operator
can increase the configured budget or use one manual scrub batch with
the required `--max-bytes` to advance the saved cursor.

The freshness deadline is one interval after the later of schedule
configuration and the last scrub completion. On an enabled schedule and
policy, Prometheus alerts 15 minutes past that deadline. The integrity
alert follows open checksum findings separately.

Give the scheduled worker SELECT and UPDATE on
`object_replication_scrub_schedules` in addition to its manual scrub grants.
The operator role that configures schedules also needs INSERT on that table.

### Inspect open checksum findings

```sh
./s3-bucket-replicator integrity --policy POLICY_UUID
```

Policy status shows the open count and the first detection time of the oldest
finding. The integrity report lists each affected key and exact destination
version, with its first and latest detection times and whether it is awaiting
repair, queued, or blocked. Pass `next_after` as `--after` to continue the list.
Recent verified repairs include the original version, repair ID, and
replacement version. Older observations use their scrub start time when no
per-key detection time was recorded.

Prometheus alerts after two minutes of open findings on an enabled policy.
Repeated observations of the same damaged version count once. Queuing a
repair, blocking it, or getting an inconclusive read leaves the finding
open. The alert follows the published replica head and clears after verified
replacement of the last affected current version. Saved scrub reports retain
their individual findings. During rollout, exporters that lack the new
integrity series keep using the scheduled scrub mismatch signal.

Grant integrity report and metrics readers SELECT on
`object_replication_integrity_findings` when using explicit table grants.

## Check replica readiness and rehearse selected reads

Run the readiness command to capture the saved replication evidence even
when the source placement cannot be reached.

```sh
./s3-bucket-replicator readiness --policy POLICY_UUID
./s3-bucket-replicator readiness --policy POLICY_UUID --key reports/critical.json --receipt drill.json
```

The command reports backfill progress, pending and blocked copies, outstanding
repairs, open integrity findings, and the last completed source coverage audit
from one read-only database snapshot. Coverage is `unknown` if the audit is
missing, stale, partial, inconclusive, or predates completed backfill. A
`covered_at_audit` result describes the observed coverage, with the audit start
and completion times in the receipt. Set `--max-audit-age` if your rehearsal
uses a threshold other than the default of 24 hours. Age is measured from
the audit's start because a paginated audit observes different keys at
different times.

Repeat `--key` for up to 25 exact keys. The drill reads the recorded immutable
destination versions using a target read credential and checks their SHA-256
proofs. It reports current delete markers, missing replicas, changed heads,
and checksum mismatches. A known open checksum finding reports
`open_checksum_finding` for the affected version and skips its read. Before
finishing, the drill rechecks the recorded replica heads and any checksum
findings. If the drill is interrupted, it still checks the versions it finished
reading so those keys can be used for recovery.
Each attempted read reserves the object's size plus one byte from
`--max-bytes`, which defaults to 64 MiB plus one byte. Use a larger
budget for multipart objects. An unsuccessful selected read makes the
command exit with an error after it prints the result and saves the optional
receipt. A passing drill applies only to the keys and versions in the receipt.

The optional receipt is a private JSON file created at a new path. It records
the evidence snapshot, policy and bucket IDs, sampled versions, outcomes,
bytes read, and elapsed time. The readiness command uses read-only database
access and needs the same read grants as replication status. For selected
keys and recovery reads, grant SELECT on `object_replication_integrity_findings`
so the command can check open checksum findings. Also set the replication
management URL and a target read token.

## Retrieve selected replicas during recovery

Start recovery within 15 minutes of completing the readiness drill. Select
the exact keys you need. Each selected key must have passed that drill.

```sh
./s3-bucket-replicator recovery-read --policy POLICY_UUID --receipt drill.json \
  --key reports/critical.json --expires-in 60 --output recovery-links.json
```

The command rechecks the policy, recorded destination versions, and open
checksum findings. It reads and hashes the selected objects from the target
again within the `--max-bytes` budget. Each verification read has a deadline
based on the object size. Run a new drill if the recorded version changes.
The control plane checks the saved proof against the current recorded
head, rejects open checksum findings for that version, and records the
authenticated API key or dashboard account, policy, key, version, and
expiry before returning a link.

The private output file contains signed GET URLs pinned to the selected
versions, any required download headers, the expected SHA-256, and an audit
ID per link. The default lifetime is 60 seconds and the maximum is five
minutes. Treat the output file as a credential until the URLs expire.
If a later issuance fails, the command exits with an error and saves the
links already issued if they are all still valid. If any link expires
before publication, the command exits with an error and leaves the output
path available for a retry. Recovery reads use destination bucket read
authorization and work when the source placement is unavailable.

## Monitor replication

Run a separate operator exporter alongside the copy worker. Use a database
role with SELECT access to `object_buckets`, `object_replication_policies`,
`object_replication_work`, `object_replication_backfills`,
`object_replication_observations`, `object_replication_repairs`,
`object_replication_repair_observations`, `object_replication_audits`,
`object_replication_audit_schedules`, `object_replication_source_audits`,
`object_replication_source_audit_schedules`, `object_replication_scrubs`, and
`object_replication_scrub_schedules`. Set `GREGALE_REPLICATION_DATABASE_URL` for that process to the read-only role's
connection string. Scrapes use the gap count saved with the completed audit.
The exporter role needs access only to the listed tables.

If the copy worker uses explicit table grants, give its role SELECT, INSERT,
and UPDATE access to `object_replication_repair_observations`. Repair completion
records the sample in the same database transaction as the new replica head.

```sh
./s3-bucket-replicator metrics --listen 127.0.0.1:9416
```

The listener accepts a literal loopback address. Run one exporter per
replication database and scrape its `/metrics` endpoint from the same host.
For Gregale's Prometheus role, set `prom_s3_replication_metrics_enabled`
to true and use `prom_s3_replication_metrics_port` to match a custom port.
The **Gregale S3 Replication** dashboard is available in Grafana.

Queue origin identifies the path that first admitted a version. A work row
shared by live capture and backfill contributes to one queue. Ready rows
can run when the policy lease is available. Delayed rows are waiting
for their retry time, and key-wait rows are waiting behind earlier work on
the same key. Oldest live work includes blocked rows. Backfill pages and
scanned versions track enumeration independently of copy progress.

Verification latency measures queue admission to successful destination
verification in seconds. The histogram and the counts of claims that resume
a saved write, multipart upload, or delete receipt start when the metrics
migration is applied. They survive worker and exporter restarts.
Use the policy's existing `status` command to identify individual keys,
work IDs, and failure codes.

The `repair_queue` section in policy status counts the entire repair backlog.
Ready repairs are due and have no earlier write or delete attempt to settle on
the same key. Delayed repairs are waiting for their next scheduled attempt.
Key-wait repairs are due and waiting for a saved write or delete attempt on
the same key. Blocked repairs need operator attention. Oldest runnable age
is measured from the due time of the oldest ready repair. Status also shows
the timestamp of the latest verified repair and up to 20 repair records,
with blocked repairs first.

Grafana charts these repair states, runnable age, time since the last verified
repair, and verification latency for single-PUT and multipart repairs. Repair
latency measures time from admission to verification, including retries.
The histogram records repairs verified after the repair monitoring migration.
The latest verified repair timestamp also includes older retained repairs.

- **Live lag over five minutes.** Inspect ready, delayed, and blocked work.
  Check the source and destination before raising copy concurrency.
- **Blocked work for five minutes.** Open policy status, resolve the
  underlying conflict or provider error, then retry the reported work ID.
  If an unsupported source version blocked before any destination attempt,
  a later supported version of the same key can proceed. Verified replacement
  supersedes the earlier work. When multipart capability is unavailable on
  retry, the worker checks for a durable session before clearing its preparation.
- **Stalled runnable work.** Check the worker process and placement readiness
  when ready work is over five minutes old, progress has stopped, and the
  policy has no active lease. Grafana shows the policy state and whether the
  worker lease is active, expired, or released.
- **Blocked repairs for five minutes.** Find the repair ID and failure code in
  policy status. Resolve the cause before retrying the repair.
- **Stalled runnable repairs.** Check the worker when a runnable repair is over
  five minutes past due, no repair has completed or been superseded in the
  last five minutes, and the policy has no active lease. The alert fires when
  these conditions persist for two minutes.
- **Exporter unavailable.** Check the loopback listener, read-only database
  grants, and Prometheus target.

The queue alerts apply to enabled policies. Lag and stall conditions must
persist for two minutes. A drained queue clears them on the next rule
evaluation.
