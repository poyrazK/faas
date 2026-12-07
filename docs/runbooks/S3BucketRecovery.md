# S3 versioning and bucket recovery pilot

## Qualify native versioning in BHS

Use a disposable OVH Public Cloud project in BHS. Give its two users the
[customer storage policies](../../deploy/ovh/customer-object-storage-policies/README.md).
Set up separate AWS CLI profiles for the bucket administrator and the gateway
user, with path-style addressing. Use the same BHS endpoint family and storage
tier as the backend you intend to qualify.

```sh
OVH_S3_ENDPOINT=https://s3.bhs.io.cloud.ovh.net \
OVH_S3_ADMIN_PROFILE=bhs-qualification-admin \
OVH_S3_GATEWAY_PROFILE=bhs-qualification-gateway \
  deploy/scripts/ovh-s3-versioning-qualify.sh
```

The probe creates a random disposable bucket. The gateway principal enables
versioning, overwrites an object, reads both the version history and an old
version, creates and removes a delete marker, and permanently deletes one exact
version. The administrator removes the fixture on exit. Record the endpoint,
result and any cleanup evidence. See the
[OVH compatibility matrix](https://docs.ovhcloud.com/en/guides/storage-and-backup/object-storage/s3-s3-compliancy)
for the documented native API.

Before enrolling a separate versioning-enabled Gregale placement, also exercise
the branded gateway on that placement. Confirm retained versions and delete
markers affect capacity, exact deletion releases capacity after reconciliation,
and lost acknowledgments survive a gateway restart. The GA backend's
`versioning: unsupported` setting preserves its current accounting contract.
See [the versioning decision](../adr/20261121150000-unversioned-s3-backends-read-the-null-version.md).

## Back up an opted-in bucket

Set up a vault bucket in a separate provider account and region, within the
agreed data residency. Use private bucket settings, encrypted vault storage,
and a retention policy that covers snapshot bytes and manifests together.
Use a backup credential scoped to the snapshot prefix with read and create
permissions. Keep delete and retention administration with a separate
principal. Enforce create-only writes in the vault policy.
[Amazon S3 conditional-write policies](https://docs.aws.amazon.com/AmazonS3/latest/userguide/conditional-writes-enforce.html)
provide an example. For recovery, use a read-only vault credential and a Gregale
read-write credential scoped to the new destination bucket. Keep credential
values in the environment or a secret store.

By default, backup copies current object bytes, content headers, and user metadata.
It supports objects up to 1 GiB. Objects above 64 MiB use 16 MiB range
reads and multipart uploads. For these objects, use a vault and a restore
placement that support SHA-256 part checksums and create-only multipart
completion. Gregale exposes these placement capabilities as
`multipart_checksum_sha256` and `conditional_multipart`.
Each backup or restore is bounded by the configured object count, total byte
count and deadline. Tags, notifications, grants, and bucket settings are
outside this pilot. For a backup of current objects, pause writes for a
consistent recovery point. The command reads source objects with their
listed ETags and compares a second inventory before publishing the manifest.

Build the command and set `GREGALE_S3_PRIMARY_ACCESS_KEY_ID`,
`GREGALE_S3_PRIMARY_SECRET_ACCESS_KEY`, `GREGALE_S3_VAULT_ACCESS_KEY_ID` and
`GREGALE_S3_VAULT_SECRET_ACCESS_KEY`. Each pair also supports a
`SESSION_TOKEN` suffix for temporary credentials.

```sh
go build ./cmd/s3-bucket-recovery
./s3-bucket-recovery backup \
  --primary-endpoint https://s3.gregale.dev --primary-bucket SOURCE \
  --vault-endpoint https://s3.ca-central-1.amazonaws.com \
  --vault-region ca-central-1 --vault-bucket VAULT
```

The command uses create-only writes, requests SSE-S3 and verifies the vault
copy before publishing the manifest. New backups write version 4
manifests with a digest of the source endpoint, signing region, and bucket
name, plus per-object SHA-256 fingerprints for the bytes and restored
metadata. The metadata fingerprint covers content type, disposition,
encoding, language, cache control, and user metadata as read back from
the vault. Use the updated recovery CLI for version 4 snapshots. Each new
backup gets a unique snapshot prefix.

Add `--prefix 'reports/'` to back up a literal, case-sensitive source
prefix. Both inventory passes list that prefix, and the object and byte
limits apply to its matching keys. The manifest records the captured
`source_prefix` and keeps each original object key. Snapshot listings and
verification reports include `source_prefix` for scoped snapshots.

Backup copies one object at a time by default. Add `--workers 4` to
overlap single-PUT transfers, with up to eight workers and 64 MiB of
combined object sizes in flight. Multipart objects use one upload at a
time. The manifest lists objects in source inventory order and is
published after every vault copy is verified and the final inventory matches.

### Preview a backup

Use `backup --dry-run` with a read-only credential for the source bucket.

```sh
./s3-bucket-recovery backup --dry-run --prefix 'reports/' \
  --primary-endpoint https://s3.gregale.dev --primary-bucket SOURCE
```

Add `--as-of` to preview the retained versions at a specific cutoff.
The command applies the backup inventory's object count, byte, per-object,
and version-history checks. Its JSON report includes the selected object
count and total bytes, the largest object's key and size, and the number
of objects that would use multipart transfer.

The preview uses source listing metadata. It needs no vault credentials
and reads no object contents. You can leave vault, checkpoint, receipt,
and signing-key options in an existing command when adding `--dry-run`.

### Save and run a backup plan

Save the reviewed source inventory with `backup --dry-run --save-plan`.

```sh
./s3-bucket-recovery backup --dry-run --save-plan backup.json \
  --primary-endpoint https://s3.gregale.dev --primary-bucket SOURCE \
  --prefix 'reports/'
```

The private plan records the source bucket fingerprint, prefix, optional
`--as-of` cutoff, and a checksum of the selected keys, sizes, ETags,
modification times, and version IDs. An identical preview can reuse the
plan path. For a changed inventory, save a new plan at a new path.

```sh
./s3-bucket-recovery backup --from-plan backup.json \
  --primary-endpoint https://s3.gregale.dev --primary-bucket SOURCE \
  --vault-endpoint https://s3.ca-central-1.amazonaws.com \
  --vault-region ca-central-1 --vault-bucket VAULT
```

Use the same source endpoint, region, and bucket. The plan supplies the
prefix and cutoff. Supply the vault configuration and any custom transfer
limits at execution. The backup checks the selected inventory against the
plan before transferring objects. If it has changed, run a fresh preview
before attempting the backup. You can add `--checkpoint` and retry with
the original plan to resume an interrupted backup.

### Back up retained versions at a cutoff

Add `--as-of` to reconstruct the data visible at an RFC 3339 timestamp
in an Enabled versioned source bucket.

```sh
./s3-bucket-recovery backup --as-of 2026-11-26T02:00:00Z \
  --primary-endpoint https://s3.gregale.dev --primary-bucket SOURCE \
  --vault-endpoint https://s3.ca-central-1.amazonaws.com \
  --vault-region ca-central-1 --vault-bucket VAULT
```

The source credential needs permission to read bucket versioning, list
retained versions, and read selected versions. [S3 version listing permissions](https://docs.aws.amazon.com/AmazonS3/latest/API/API_ListObjectVersions.html)

Use a cutoff after versioning was enabled and keep the history needed for
that time, including delete markers, until backup completes. A version
permanently removed before the first scan may be invisible to the backup.
Keep versioning enabled during the run.

The CLI selects the newest retained entry at or before the cutoff for
each key. It omits keys where that entry is a delete marker and stops if
the selected version is mutable or tied with another entry at the same
timestamp. A second scan checks that the selected inventory still matches
before publication. Each scan can read up to 100 pages of retained
versions. The usual transfer limits apply to the selected objects. Use
`--prefix` to focus the scan on part of the bucket.

The manifest records `as_of` separately from `finished_at` and includes
each selected source version ID. Use the updated recovery CLI to verify
and restore this manifest. Use `prepare-restore --as-of` to prepare a
restore for a specific cutoff, or use the snapshot ID or receipt directly.

### Sign snapshot manifests

Generate a dedicated Ed25519 key pair in a private directory on the backup
runner.

```sh
(umask 077; openssl genpkey -algorithm ED25519 -out snapshot-signing.pem)
openssl pkey -in snapshot-signing.pem -pubout -out snapshot-public.pem
```

Add `--signing-key /private/path/snapshot-signing.pem` to the backup
command. It accepts an unencrypted PKCS#8 PEM private key and publishes
the manifest and signature in a single create-only vault object. Keep the
private key off the vault and distribute the PKIX PEM public key to
recovery operators through a trusted channel. Use the updated recovery
CLI for signed snapshots.

### Resume a backup

To make a backup resumable, add `--checkpoint /private/path/backup.db`.
The checkpoint saves the snapshot ID and source inventory before the first
vault write. Repeat the backup command with the same checkpoint, bucket
pair, and source selection after an interruption. For a planned backup, pass
the original plan with `--from-plan`. The command checks the saved inventory
and verifies existing vault objects before reusing them. The manifest is
published after the final source check. Repeating the command after a lost
manifest acknowledgment recovers the same published snapshot. For a signed
backup, use the same signing key on each retry. The checkpoint stores its
public key fingerprint and the exact signed manifest prepared for publication.
Backups started with an older checkpoint finish using their original
manifest version.

For multipart objects, the checkpoint keeps the upload ID and confirmed
parts. A retry compares their SHA-256 checksums with the provider's part
listing and the source ranges. The vault credential needs permission to list
parts on the backup prefix. If initiation fails before returning an upload
ID, vault lifecycle rules can clean up the untracked upload. The completed
object is verified against its whole-object SHA-256 and metadata.

A failed run can leave uncommitted object keys. An authorized vault operator can
identify them by the missing manifest and expire them under the vault's
retention policy. Record the successful snapshot ID and take into account the
maximum observed age of the last usable snapshot when picking a schedule.

### Keep an off-vault backup receipt

Add `--receipt /trusted/receipts/backup-2026-12-02.json` to the backup
command. After confirming publication, it creates a private receipt with
the snapshot ID, the vault identity digest, the finish time, and the
SHA-256 of the exact published manifest. Use a fresh path for each backup
and retain the receipt in a trusted location outside the vault. A checkpoint
retry can create a missing receipt or reuse an identical one at the same path.

To verify or restore a known backup, select it with
`--from-receipt /trusted/receipts/backup-2026-12-02.json`. Use the original
vault endpoint, region, and bucket. The command checks the configured
vault and the exact manifest bytes before reading any snapshot objects
or contacting the restore destination. For a signed manifest, also pass
`--trusted-public-key` to check its signature.

## Find a vault snapshot

Use `list-snapshots` with a vault reader that can list the
`gregale-snapshots/` prefix and read the manifests under it.

```sh
./s3-bucket-recovery list-snapshots \
  --vault-endpoint https://s3.ca-central-1.amazonaws.com \
  --vault-region ca-central-1 --vault-bucket VAULT
```

Each JSON page includes the valid manifests' snapshot IDs, finish times,
object and byte counts, and metadata coverage. `incomplete` lists IDs with
a missing manifest. `invalid` lists IDs with an invalid manifest. Pass
`next_cursor` verbatim as `--cursor` to continue, including after a page
without valid snapshots. Use `--page-size` to set the page size, up to 100.

Add `--latest` to scan all pages and return the valid manifest with the
most recent finish time. The scan exits with an error if it cannot reach the
final page within 1,000 pages or `--timeout`. Listing reads manifests only.

Use `--finished-by '2026-12-03T10:30:00+03:00'` to select snapshots that
finished at or before a cutoff. Supply an RFC 3339 timestamp with a time
zone. Combine the cutoff with source, coverage, and signature filters.
Repeat it on continuation pages. With `--latest`, the CLI returns the
newest eligible snapshot or exits nonzero with an empty `snapshots`
array. Add `--save-receipt` to pin the selection for verification and
restore.

Use `--as-of '2026-11-26T02:00:00Z'` to find point-in-time backups with
that exact recovery cutoff. Equivalent time zone offsets match the same
instant. Repeat the filter on continuation pages, which can be empty.
You can also filter by `--finished-by` or combine with source, coverage,
key, and signature filters. With `--latest`, the CLI picks the newest
completion among matching snapshots. If none qualify, it exits nonzero
with an empty `snapshots` array.

Use `--latest --max-age 24h` to require a snapshot that finished within
the previous 24 hours. The window ends at discovery start, or at
`--finished-by` when supplied. Both endpoints count. If no eligible
snapshot finished within the window, the CLI returns an empty
`snapshots` array and exits nonzero.

Use `--covers-prefix 'reports/'` to list snapshots that cover all of that
literal prefix. Whole-bucket snapshots, snapshots captured at that prefix,
and snapshots captured at a broader prefix qualify. Use `--covers-prefix ''`
to select whole-bucket snapshots. Repeat the filter with each continuation
cursor, even when a page has no matching snapshots. With `--latest`, a
coverage filter returns the newest eligible snapshot and exits nonzero
with an empty `snapshots` array if the scan finds no match.

Use `--contains-key 'reports/december.csv'` to require an exact original
key in the manifest. Repeat the flag to require every requested key in the
same snapshot. Keys are case-sensitive and duplicates count once. Repeat
the filters on continuation pages. With `--latest`, a scan with no match
returns an empty `snapshots` array and exits nonzero.

Use `--keys-from keys.json` to require keys from a nonempty JSON array,
including one exported by `diff-snapshots --format restore-keys`. The CLI
validates the file before contacting the vault and combines its keys with
any `--contains-key` flags. With `--latest --save-receipt snapshot.json`,
you can reuse the receipt and key file in
`restore --from-receipt snapshot.json --keys-from keys.json`.

Add `--source-endpoint https://s3.gregale.dev --source-bucket SOURCE` to
filter discovery by the source bucket recorded in the manifest. Set
`--source-region` to the backup's signing region. It defaults to
`us-east-1`. Combine this filter with `--latest` and `--covers-prefix` to
find the newest eligible backup for a bucket and prefix. Source filtering
requires a recorded bucket identity and uses vault credentials. Repeat
the source flags on continuation pages.

Add `--trusted-public-key /trusted/path/snapshot-public.pem` to require
manifest authentication for listings and `--latest`. Unsigned manifests and
manifests whose signatures fail appear in `invalid`. Use the same trusted
key with each continuation cursor. If `--latest` completes its scan without
an authenticated manifest, it prints the report with an empty `snapshots`
array and exits with an error.

Add `--save-receipt snapshot.json` to `list-snapshots --latest` to save
the selected snapshot after the scan completes. The receipt pins the vault
and exact manifest bytes read during discovery. The JSON report includes
the saved path in `receipt`. Repeat the same selection to reuse an
identical receipt, or use a fresh path for a different selection.

Pass `--from-receipt snapshot.json` to verification and restore to use
the same snapshot selected during discovery.

Use `verify-snapshot` with the same key to check the selected snapshot's bytes
and metadata before restore.

### List the objects in a snapshot

Use `list-snapshot-objects` to find the original keys for `restore --key`.
The command reads the vault manifest and returns keys, byte counts,
SHA-256 checksums, and any recorded metadata fingerprints in manifest order.

```sh
./s3-bucket-recovery list-snapshot-objects --snapshot SNAPSHOT_ID \
  --prefix 'reports/' --page-size 50 \
  --vault-endpoint https://s3.ca-central-1.amazonaws.com \
  --vault-region ca-central-1 --vault-bucket VAULT
```

Use `--from-receipt` to select a snapshot by receipt, and
`--trusted-public-key` to authenticate a signed manifest. The optional
`--prefix` matches keys case-sensitively. Page size is limited to 100.
Pass `next_cursor` verbatim as `--cursor` to continue. The cursor is
bound to the vault, exact manifest bytes, and prefix.

### Compare two snapshots

Use `diff-snapshots` to identify keys that were added, removed, or changed
between two snapshots in the same vault. The command reads the two manifests
and returns JSON ordered by key. Added and removed entries are original
keys. Changed entries include `data_changed` and `metadata_changed`.
The report sets `metadata_compared` when both manifests record metadata
fingerprints.

```sh
./s3-bucket-recovery diff-snapshots --from-snapshot OLD_ID --to-snapshot NEW_ID \
  --prefix 'reports/' \
  --vault-endpoint https://s3.ca-central-1.amazonaws.com \
  --vault-region ca-central-1 --vault-bucket VAULT
```

Select either side by ID or receipt with `--from-receipt` and
`--to-receipt`. Use `--trusted-public-key` to authenticate both manifests
with the same key. The optional `--prefix` matches keys case-sensitively.

Snapshots with the same captured prefix can be compared directly. For
different capture scopes, set `--prefix` to a prefix that both snapshots
cover. For example, use `--prefix 'reports/'` when comparing a whole-bucket
snapshot with a backup scoped to `reports/`.

Use `--allow-cross-source` for intentional comparisons between snapshots
with different recorded source bucket identities. The JSON diff includes
the recorded digests for each side.

Add `--format restore-keys` to the comparison command and redirect the
output to `keys.json`. The output is a sorted JSON array of keys removed
since the baseline or changed in contents or recorded metadata. An empty
array means there are no baseline keys to recover in the selected scope.

Use `restore --preflight-only --snapshot OLD_ID --keys-from keys.json`
with the endpoint and bucket flags for your restore. If you selected the
baseline by receipt, pass that receipt with `--from-receipt`. Pass the
same key file to the restore and to `verify-restore`.

## Audit vault recovery coverage

Define the buckets and prefixes you need to recover in a JSON policy.
Each target has a unique name, a source HTTPS endpoint and bucket, and a
positive `max_age` duration. The source region defaults to `us-east-1`.
Omit `prefix` or set it to an empty string to require whole-bucket coverage.

```json
{
  "targets": [
    {
      "name": "reports",
      "source_endpoint": "https://s3.gregale.dev",
      "source_bucket": "assets",
      "prefix": "reports/",
      "max_age": "24h"
    },
    {
      "name": "billing",
      "source_endpoint": "https://s3.gregale.dev",
      "source_bucket": "billing",
      "max_age": "12h"
    }
  ]
}
```

```sh
./s3-bucket-recovery audit-vault --policy recovery-policy.json \
  --vault-endpoint https://s3.ca-central-1.amazonaws.com \
  --vault-region ca-central-1 --vault-bucket VAULT
```

Use a vault credential with permission to list snapshot prefixes and
read manifests. Add `--trusted-public-key` to require a valid manifest
signature. The audit scans the vault once and picks the latest recovery
point for each target from snapshots completed by the audit start.
Coverage requires a recorded source bucket identity, available in manifest
version 4 and later. A snapshot of a broader prefix can cover the target.
The recovery point is the `as_of` cutoff for a point-in-time backup and the
start time for a current-object backup. Later finish times break ties
between identical recovery points.

The JSON report includes `checked_at`, `complete`, and a result per
target. A complete scan labels each target `fresh`, `stale`, or `missing`.
Results with a snapshot include its ID and recovery point. Missing and
stale coverage cause a nonzero exit. Missing and invalid manifests are
listed separately. If the scan fails, `complete` is false and target
coverage is `unknown`.

By default, the audit reads manifests only. Add `--verify-objects` to
verify the contents and metadata of every selected snapshot, including
stale snapshots. Each distinct snapshot is checked once, even when it
covers several targets. The audit checks the manifest checksum again
before reading that snapshot's objects.

```sh
./s3-bucket-recovery audit-vault --policy recovery-policy.json \
  --verify-objects --max-objects 4000 --max-bytes 4294967296 --workers 4 \
  --vault-endpoint https://s3.ca-central-1.amazonaws.com \
  --vault-region ca-central-1 --vault-bucket VAULT
```

By default, verification checks the entire selected snapshot. Add
`--verify-scope targets` alongside `--verify-objects` to check only keys
under the policy prefixes. When targets share a snapshot, the audit
combines their prefixes and checks each matching key once. A whole-bucket
target selects every object in its snapshot.

The object and byte limits apply to the combined selection. For target
scope, the audit checks the selected manifest checksums and calculates
the combined budget before reading any snapshot objects. If the
selection is over budget, the audit exits nonzero before object reads.
Reads can incur vault request, retrieval, and transfer charges.

The JSON `verification` report is separate from target freshness. It
includes the expected object and byte counts, an overall status, and
the results for each checked snapshot. Target-scoped results include
`verification_prefixes` for each snapshot. An integrity failure causes a
nonzero exit even when every target is fresh. If verification is
skipped, the report includes the reason. You can also check one
reported snapshot ID with `verify-snapshot`.

With `--verify-objects`, each target also has an `integrity` result for
objects under its own prefix. It reports `expected_objects` when the
selection is known and `verified_objects` for successful checks.
Overlapping targets share the object reads.

- `verified` means every expected object for the target passed.
- `failed` means verification confirmed an object was missing or differed
  from the manifest.
- `incomplete` means an error or interruption prevented a conclusive
  result.
- `skipped` means the target was outside the verification run, for example
  because it had no selected snapshot or the combined budget was exceeded.

The `complete` field indicates whether all expected objects reached a
conclusive result. A target can be `failed` with `complete: false` when
the audit confirms a problem and an interruption leaves other objects
unchecked. If present, `issue_indices` are zero-based references to
`verification.snapshots[].issues` for the target's snapshot ID. This
keeps one copy of each issue even when several targets include its key.

Add `--checkpoint-dir ./audit-checkpoints` alongside `--verify-objects`
to reuse completed checks on later runs. The CLI creates a private
directory if needed and keeps a separate checkpoint for each vault,
snapshot ID, and exact manifest checksum.

Reuse requires a fresh HEAD response with the saved immutable version ID,
ETag, size, and metadata fingerprint. The audit downloads and hashes
objects whose identity changed or whose versions are mutable. Repeat
the command with the same directory to resume an interrupted audit.
The `verification` report includes total `reused_objects` and
`reused_bytes` as well as the counts for each snapshot. The combined
limits count the entire selection, including reused results.

## Verify a vault snapshot

Use the vault read credential to check a snapshot before a recovery drill.

```sh
./s3-bucket-recovery verify-snapshot --snapshot SNAPSHOT_ID \
  --vault-endpoint https://s3.ca-central-1.amazonaws.com \
  --vault-region ca-central-1 --vault-bucket VAULT
```

The command validates the manifest and streams each listed object to check
its length and SHA-256. For version 2 and newer snapshots, it also checks the metadata
fingerprint and reports changes as `metadata_mismatch`. The JSON report
includes expected and verified object and byte counts. Check `verified` for
the result and `issues` for the keys and reasons for failures. Version 1
snapshots remain usable with byte verification. Their reports show
`metadata_in_manifest: false`. The command returns a nonzero exit code
on failure, with counts for the objects it verified. Set
`--max-objects`, `--max-bytes`, and `--timeout` to bound the check.
Verification reads the snapshot from the vault and can incur vault
request, retrieval, and transfer charges.

Use repeatable `--key` flags, `--keys-from keys.json`, or both to verify
exact original keys. The CLI validates the full manifest and confirms that
every requested key is present before reading object data. The object
and byte limits and the report counts apply to the selected keys. Use
`--from-receipt` with the key file from discovery to check the same vault
objects before a targeted restore.

Verification checks one object at a time by default. Add `--workers 4`
to overlap vault reads across objects. The command accepts 1 to 8 workers,
keeps range reads within each large object sequential, and lists issues
in manifest order. Checkpoint reuse works with any worker count.

Add `--trusted-public-key /trusted/path/snapshot-public.pem` to require a
valid signature from that key before any snapshot object is checked. Use
the flag on every retry, including runs that use a checkpoint. To verify
bytes and metadata for a legacy unsigned snapshot, run without the flag.

Add `--checkpoint /private/path/verify.db` to resume verification. The
checkpoint is bound to the exact vault manifest and bucket. It saves a
verified object's version ID, ETag, size, and metadata fingerprint. On
retry, a HEAD request must match all four before the command reuses that
result. Changed objects and objects without an immutable version are read
and hashed again. The report includes `reused_objects` and `reused_bytes`.
Run without a checkpoint to read and hash every selected object again.

## Verify a restore

Create a fresh Gregale bucket with enough byte and request allowance and set
the primary credentials to its read-write S3 key. Switch the vault credentials
to the separately scoped reader.

```sh
./s3-bucket-recovery restore --snapshot SNAPSHOT_ID \
  --primary-endpoint https://s3.gregale.dev --primary-bucket RESTORE_TARGET \
  --vault-endpoint https://s3.ca-central-1.amazonaws.com \
  --vault-region ca-central-1 --vault-bucket VAULT
```

For a signed snapshot, add `--trusted-public-key /trusted/path/snapshot-public.pem`
to authenticate the manifest before any snapshot object reads, preflight
checks, or destination writes.

Restore verifies each snapshot object's SHA-256 before publishing it. For
version 2 and newer snapshots it also checks the metadata fingerprint. It then checks
the destination bytes and metadata. It can resume against
the same restore bucket when an existing destination object matches. A
mismatch fails without replacing the destination. Record the printed
duration, object count and byte count. Check that an application can read
the restored data from the new bucket before counting the drill as complete.

Add `--preflight` to check the vault snapshot and destination keys before
the first write. The JSON report includes the counts of missing and matching
keys, any conflicting keys, and whether preflight passed. If preflight
finds a vault error or a destination conflict, the command stops before
writing. The restore reads the vault objects again during the write phase
and uses create-only requests to guard against competing destination writes.

Use `--preflight-only` to run the same checks with read-only credentials
for both buckets. The command exits after printing the preflight report,
with a nonzero status on conflicts or read errors. It accepts the same
snapshot selector, trusted public key, and worker count as restore. Use
`--checkpoint` for the subsequent restore.

### Save a restore plan

Add `--save-plan restore.json` to a `restore --preflight-only` run. A
successful preflight saves the snapshot ID, manifest checksum, bucket
pair, selected original keys, and prefix mapping to a private JSON file.
Repeating the preflight can reuse the path when the plan is identical.

Use `restore --from-plan restore.json` to apply the plan and
`verify-restore --from-plan restore.json` to audit it. Pass the same
bucket endpoint, region, and name flags, along with any custom object or
byte limits. The plan supplies the snapshot selector, keys, and prefixes.
Keep using `--trusted-public-key` when you want to verify the manifest
signature on each run.

Both commands check that the configured bucket pair and manifest match
the plan before reading snapshot or destination objects. Restore runs
preflight again and uses create-only writes. Use the same plan on retries
with a restore checkpoint.

### Rehearse a restore

Prepare a restore plan for a dedicated, empty rehearsal bucket using a
snapshot that records its source bucket. Give the rehearsal credential
permission to list the entire destination bucket. Use read-only
credentials for the preview and the vault reader for both runs.

```sh
./s3-bucket-recovery rehearse-restore --from-plan rehearsal-plan.json \
  --primary-endpoint https://s3.gregale.dev --primary-bucket REHEARSAL_BUCKET \
  --vault-endpoint https://s3.ca-central-1.amazonaws.com \
  --vault-region ca-central-1 --vault-bucket VAULT
```

The preview checks the plan, vault objects, and destination. It reports
missing and matching objects and flags unexpected keys anywhere in the
bucket. Pass `--trusted-public-key` on both invocations to enforce
manifest signature verification.

To run the rehearsal, switch to the rehearsal bucket's read-write
credential and repeat the command with these flags.

```text
--execute --checkpoint rehearsal.db --save-receipt rehearsal-receipt.json --max-duration 15m
```

The command restores the selected objects with create-only writes and
independently audits their bytes and metadata. It lists the entire
destination again after the restore. For CI, the private JSON receipt
records `snapshot_id`, `recovery_point`, `as_of` when available,
verified `objects` and `bytes`, `duration_ms`, `verified`, and `passed`. A verified rehearsal
that exceeds `--max-duration` still saves its receipt, sets `passed` to
`false`, and exits nonzero. Omit the flag to measure elapsed time without
a budget. `--timeout` limits each invocation.

When retrying, keep the same plan, bucket and checkpoint. The command
saves the first execution's start time when preflight passes, before any
restore write. Elapsed time includes time between subsequent
invocations. Use a fresh path for each published receipt.

Add `--probe-key ORIGINAL_KEY --save-probe rehearsal-probe.json` to save
a checked probe after a passing rehearsal. Choose a selected object of
at most 64 KiB. The file uses the mapped destination key and can be
passed to the live-read release checks below. It expires after 24 hours
by default. Use `--probe-max-age` to set a different lifetime and a fresh
path for each published probe. If the requested probe cannot be saved,
the rehearsal exits nonzero and the receipt records a failed verdict.

### Check rehearsal evidence in CI

Use a saved rehearsal receipt and its restore plan from a trusted artifact
store. Pass the vault and rehearsal bucket settings from the original run.
The check runs offline and needs no S3 credentials.
When the rehearsal requested a live-read probe, the check also requires that
probe file. Use `--probe PATH` if the file moved when you collected the
artifacts. The receipt records the checksum of the published probe so an
interrupted rehearsal cannot pass before the probe exists. Use a checker from
the same release as the rehearsal tool for receipts that record a probe checksum.

```sh
./s3-bucket-recovery check-restore-rehearsal \
  --from-plan rehearsal-plan.json --receipt rehearsal-receipt.json \
  --max-age 168h --max-duration 15m --max-recovery-point-age 24h \
  --primary-endpoint https://s3.gregale.dev --primary-bucket REHEARSAL_BUCKET \
  --vault-endpoint https://s3.ca-central-1.amazonaws.com \
  --vault-region ca-central-1 --vault-bucket VAULT
```

The receipt must match the planned bucket pair, manifest and key selection.
It must record a passing live rehearsal that verified bytes, metadata and
unexpected keys across the destination bucket. All three limits are required.

- `--max-age` measures elapsed time since verification completed.
- `--max-duration` measures the restore and verification time, including
  pauses between retries on the same checkpoint.
- `--max-recovery-point-age` measures how old the recovery point was when
  the rehearsal began. Point-in-time snapshots use their `as_of` cutoff.
  Current-object snapshots use the backup start time as a freshness estimate.

Older receipts with an `as_of` cutoff can still pass. Rerun the rehearsal
if an older receipt lacks both `recovery_point` and `as_of`. The JSON
verdict includes the observed measurements and a `code`. Success returns
`restore_rehearsal_passed`. Policy failures exit nonzero with codes such
as `restore_rehearsal_stale`, `restore_rehearsal_duration_exceeded`, or
`restore_rehearsal_recovery_point_too_old`.

### Prepare a restore from the latest eligible snapshot

Use `prepare-restore` to discover a snapshot and check the selected
vault objects and mapped destination keys with read-only credentials.

```sh
./s3-bucket-recovery prepare-restore --save-plan restore.json \
  --source-endpoint https://s3.gregale.dev --source-bucket SOURCE \
  --as-of 2026-11-26T02:00:00Z \
  --prefix 'reports/' --destination-prefix 'recovery/' \
  --primary-endpoint https://s3.gregale.dev --primary-bucket RESTORE_TARGET \
  --vault-endpoint https://s3.ca-central-1.amazonaws.com \
  --vault-region ca-central-1 --vault-bucket VAULT
```

The command scans the vault listing for the latest completed snapshot
that meets the supplied filters. When `--as-of` is set, a candidate must
record the exact recovery cutoff. If no candidate qualifies, the command
exits before preflight and plan creation. Use `--source-region` when the
original source signing region differs from `us-east-1`. You can also set
`--finished-by` and `--max-age` to filter by completion time and require a
signature with `--trusted-public-key`.

`--prefix` requires the snapshot to cover that prefix and selects keys
under it for preflight. Add `--key` or `--keys-from` to require particular
keys and check only those keys. An exact-key selection without a prefix
can use any matching snapshot that contains every requested key. With
neither a prefix nor exact keys, discovery requires whole-bucket coverage.

Preflight rechecks the selected manifest checksum and reports the
snapshot ID, selected object and byte counts, and destination readiness.
`--save-plan` writes the plan after preflight passes. Review the report
and use `restore --from-plan restore.json` with the same destination and
vault flags to apply it.

### Prepare a restore from a vault audit

Save the JSON output of an object-verifying audit from the updated CLI.
The report records the vault identity and the exact manifest checksum
for each selected snapshot.

```sh
./s3-bucket-recovery audit-vault --policy recovery-policy.json \
  --verify-objects --verify-scope targets \
  --vault-endpoint https://s3.ca-central-1.amazonaws.com \
  --vault-region ca-central-1 --vault-bucket VAULT > audit.json
```

Pass a trusted audit file and the name of a target that was fresh and
passed its complete integrity check. A target can qualify when the
audit exited nonzero because another target failed.

```sh
./s3-bucket-recovery prepare-restore --from-audit audit.json --target reports \
  --save-plan restore.json --destination-prefix 'recovery/' \
  --primary-endpoint https://s3.gregale.dev --primary-bucket RESTORE_TARGET \
  --vault-endpoint https://s3.ca-central-1.amazonaws.com \
  --vault-region ca-central-1 --vault-bucket VAULT
```

Use the same vault endpoint, signing region, and bucket as the audit.
Preparation uses the target's recorded prefix and checks that the
recovery point is still within its `max_age`. It loads the pinned manifest
directly and checks the selected vault objects and mapped destination
keys before saving the plan. Use `--key` or `--keys-from` to narrow the
selection within the audited prefix. Add `--trusted-public-key` to
authenticate the pinned manifest during preparation.

### Select and map restore keys

Add `--prefix 'reports/'` to restore or preflight only keys that start
with that literal, case-sensitive prefix. The CLI validates the entire
manifest before selecting objects and applies `--max-objects` and
`--max-bytes` to the selected keys. The report includes the prefix.
A prefix with zero matches exits with an error. Repeat the same prefix
when resuming with a restore checkpoint.

Use `--key 'reports/a.csv' --key 'reports/b.csv'` to select exact original
keys for restore, preflight, or destination verification. Every requested
key must exist in the snapshot and start with `--prefix` when that flag is
set. The JSON report includes the requested keys, and the object and byte
limits apply to that selection. Checkpoint retries accept the same key
set in any order.

Use `--keys-from ./keys.json` to read exact original keys from a file of
up to 16 MiB. The file must contain a nonempty JSON array of strings such
as `["reports/a.csv", "reports/monthly report.csv"]`. You can combine it
with `--key`. Duplicate keys count once, and a checkpoint retry accepts
the same key set from either source.

Use `--prefix 'reports/' --destination-prefix 'recovery/run-123/'`
to restore `reports/a.csv` as `recovery/run-123/a.csv`. With the source
prefix omitted, the destination prefix is added to the entire original
key. The CLI validates the mapped keys before reading any snapshot
objects. Preflight checks and reports conflicts at the mapped keys.
Repeat both prefixes when resuming from a checkpoint.

Restore processes one object at a time by default. Add `--workers 4` to
overlap preflight checks and single-PUT transfers, with a limit of eight
workers and 64 MiB of combined object sizes in flight. Preflight lists
conflicts in manifest order and completes before the write phase. Large
objects are checked and restored one at a time.
If a parallel restore stops with an error, retry against the same
destination to verify and reuse matching objects.

Add `--checkpoint /private/path/restore.db` to resume a multipart restore.
The checkpoint binds the upload ID and confirmed parts to the exact vault
manifest and bucket pair. Repeat the same restore command with the same
checkpoint to verify saved parts against the provider's listing and the
vault ranges before reusing them. The restore credential needs permission
to list parts on the target upload. You can use `--preflight` with a
checkpoint to check both buckets before resuming writes.

Use `verify-restore` to audit the destination after a restore. Use
read-only keys for both buckets and pass the same snapshot selector,
trusted key, key selection, `--prefix`, and `--destination-prefix` as the restore.
The command fetches the manifest from the vault and checks the selected
destination objects against their recorded sizes, SHA-256 checksums,
and any metadata fingerprints. The JSON report lists issues by destination
key, and the command exits nonzero on failure. Add `--workers 4` to check
objects concurrently.

Add `--check-extra-keys` when the restore destination should contain
exactly the selected keys. The audit lists `--destination-prefix` when
set, the original `--prefix` for keys restored in place, or the whole
bucket when both prefixes are empty. The same scope applies when
verification uses a saved restore plan.

The destination credential also needs bucket-list permission for the
audited scope. Extra keys appear as `unexpected_key` issues alongside
the usual object checks. The audit exits nonzero on extra keys or an
incomplete listing and reports up to 10,000 extra keys.

### Save a restore verification receipt

Add `--save-receipt restore-verified.json` to `verify-restore` to keep a
private record of a successful destination audit. The receipt records
the snapshot ID, exact manifest checksum, vault and destination bucket
fingerprints, prefix mapping, verified object and byte counts, and
verification completion time. It indicates whether manifest metadata
fingerprints were available and whether the extra-key check ran.

`selection_sha256` is the Base64-encoded SHA-256 of the compact JSON
object containing `prefix`, `destination_prefix`, and `keys` in that
order. The keys are the verified original snapshot keys in sorted order.

The CLI publishes the receipt after every requested check passes and
includes the path in the verification report's `receipt` field. Give
each verification run a fresh receipt path to preserve its completion
time and results.

### Check restore evidence before cutover

Run the receipt check in CI before switching an application to the
restored bucket. Use the saved restore plan and the same bucket flags
used for verification. Set a positive maximum verification age such as
`24h`. Add `--require-extra-keys` if the audit must have used
`verify-restore --check-extra-keys`.

```sh
./s3-bucket-recovery check-restore-receipt \
  --from-plan restore.json --receipt restore-verified.json \
  --max-age 24h --require-extra-keys \
  --primary-endpoint https://s3.gregale.dev --primary-bucket RESTORE_TARGET \
  --vault-endpoint https://s3.ca-central-1.amazonaws.com \
  --vault-region ca-central-1 --vault-bucket VAULT
```

The command checks the configured buckets, snapshot ID, manifest
checksum, exact selected keys, and prefix mapping. For a passing check
it exits zero with `passed: true` and `code: "restore_receipt_fresh"`.
Missing, invalid, stale, mismatched, or insufficient evidence returns
an explanation with a nonzero exit status.

Use the plan and receipt from a trusted artifact store. The check runs
offline, needs no S3 credentials, and compares records of the completed
audit. Rerun `verify-restore` if you need a new check of the live data.

### Read a restored object from the candidate deployment

Bind the restored bucket to the candidate deployment. Choose an object of
at most 64 KiB. When running `verify-restore` with the saved plan, pass its
original snapshot key to `--probe-key` alongside
`--save-receipt restore-verified.json`. The successful receipt records the
selected key, mapped destination key and SHA-256 from the checked manifest.

Add `--save-probe probe.json` to the `check-restore-receipt` command above.
It creates a private file after the receipt passes, using a fresh path.
The file expires at the verification time plus the configured `--max-age`.
Pass it between jobs through the same trusted artifact store.

```sh
gregale app binding verify my-api --release v12 --object-storage GREGALE_S3_ASSETS \
  --probe-file probe.json --json
```

The release job needs Gregale access to the selected app and deployment.
The check uses the deployment's injected S3 read credentials. It checks
the endpoint, region, and bucket before issuing a read-only S3 GET. A
successful check returns `verified`. Failure codes include
`wrong_bucket`, `access_denied`, `object_missing`, and
`checksum_mismatch`. Each failed check exits nonzero. The CLI, control
plane, task runtime, and deployment guest image need to support this check.

For a manual check, pass `--object-key` with the mapped destination key,
`--expected-sha256` with the Base64 checksum from `list-snapshot-objects`,
and `--expected-bucket` and `--expected-endpoint` with the restore destination.
Set `--expected-region` for a signing region other than `us-east-1`.

### Require the restored read before moving traffic

Set an enforced release policy from the checked probe file. Use the
current policy revision and include any other storage and queue
requirements you want to retain.

```sh
gregale app binding release-policy set my-api --scope production \
  --mode enforce --expected-revision 0 --max-age 10m \
  --object-storage-probe GREGALE_S3_ASSETS=probe.json
gregale app binding verify my-api --release v12 --object-storage GREGALE_S3_ASSETS \
  --probe-file probe.json --json
gregale app binding check my-api --release v12 --scope production --release-policy --json
```

The policy requires the approved destination, mapped key, and checksum
for that binding. Run the read against the candidate that will gain
traffic. Promotion and traffic changes enforce the same requirement at
the traffic write. An expired probe file, changed binding credentials,
or failed latest restored-object read blocks the change. Renew the policy
with a freshly checked probe file when it expires.

`--object-storage-probe` sets one requirement per binding and participates
in the policy's complete storage requirement update. Other prefixes can
use `--object-storage-require` in the same command. Apply the database
migration before using the policy on a server.

To collect the restored read as part of single-app release verification,
give the checked file to the durable runner.

```sh
gregale app binding verify my-api --release v12 --release-policy --durable \
  --object-storage-probe GREGALE_S3_ASSETS=probe.json --json
```

Add `--dry-run` to inspect the plan before creating a run. The runner checks
the file against the stored policy, reuses current evidence, and otherwise
admits one exact read for the binding. Repeat `--object-storage-probe` for
other prefixes that need a read. A run collecting restored-object evidence
expires no later than the approved probe deadline. Use
`gregale app binding verification resume my-api RUN_ID` to resume from the
stored inputs.

### Require restored reads for a managed environment release

Before qualifying a GitOps environment graph, set the scoped policy for
each app that needs a restored-object check. Use the app's current policy
revision and include any other requirements to retain.

```sh
gregale app binding release-policy set my-api --scope production \
  --mode enforce --expected-revision 0 \
  --environment-object-storage-probe GREGALE_S3_ASSETS=probe.json
```

The flag approves the checked file and sets the exact-object requirement
in the same policy update. Repeat it for each relevant binding. Gregale
stores the probe inputs privately. The policy response shows the
fingerprint and deadline.

Qualification waits until all required probe inputs are available. It reads
each expected object using the candidate's sealed S3 credential deliveries
and checks its SHA-256. At activation, Gregale requires current evidence
for every member and verifies that the captured and restored deployments
used the same delivery versions. A failed read, expired probe, changed
policy, or credential rotation blocks activation. Clear failures before
retrying. Use a fresh probe file and a new qualification when the approved
policy changes.

### Repair missing destination objects

Add `--save-repair-plan repair.json` to `verify-restore` to save the
original snapshot keys for objects confirmed missing in a complete
audit. The plan keeps the checked manifest checksum, bucket pair, and
prefix mapping. The JSON report includes `repair_plan` when the file is
available for this run. The audit still reports every issue and exits
nonzero when it finds drift.

Apply the plan with `restore --from-plan repair.json` using the same
bucket flags. Restore reruns preflight and uses create-only writes for
the missing objects. Rerun the original verification to check the full
destination scope.

Backup costs include vault storage, object requests, checks and transfer.
Restore tests also use destination capacity and may incur retrieval and egress
charges. Select retention and cadence using measured per-bucket usage and
the vault provider's billing terms.
