# Object storage

Store files in private buckets that belong to your app: uploads from your users,
generated reports, build artifacts, media. Your app reaches them through the
Gregale CLI and API, short-lived signed URLs, or any S3 SDK pointed at
`https://s3.gregale.dev`. Buckets are separate from your app's instances, which
stay stateless: a bucket is not a disk mounted into the VM.

> **Generally available:** buckets (private and public), uploads and
> downloads, signed URLs and upload routes, S3 credentials and the S3 endpoint,
> multipart uploads, app bindings (including key-scoped ones), and bucket
> notifications.
>
> **Preview, released per account:** versioning, Object Lock, lifecycle rules,
> bucket encryption settings, CORS rules, bucket grants for API keys and
> derived objects. The
> sections below mark them. Gregale's storage region does not support
> versioning or Object Lock yet.

## Guides

- [Use the S3 API with Gregale object storage](object-storage-s3-api.md)
- [Use boto3 with Gregale object storage](object-storage-boto3.md)
- [Use the AWS SDK for JavaScript with Gregale object storage](object-storage-aws-sdk-js.md)
- [Use the AWS CLI with Gregale object storage](object-storage-aws-cli.md)
- [Give an app access to a bucket](object-storage-app-access.md)
- [Limit an app to one key prefix of a bucket](object-storage-key-prefix.md)
- [Share and upload single objects with signed URLs](object-storage-signed-urls.md)
- [Accept uploads on your app's hostname with upload routes](object-storage-upload-routes.md)
- [Upload large objects with the multipart API](object-storage-multipart-uploads.md)
- [Upload and download large files with the Gregale CLI](object-storage-cli-transfers.md)
- [Sync a local directory to a bucket](object-storage-sync.md)
- [Run code when a file is uploaded to a bucket](object-storage-upload-triggers.md)
- [Serve static files from a public bucket](object-storage-public-buckets.md)
- [Copy objects between buckets](object-storage-copy-objects.md)
- [Fix common object storage errors](object-storage-troubleshooting.md)

## Plans and pricing

Object storage is available on every plan. Each plan includes an amount of
storage, measured as the average bytes you keep over the billing month, and
has a ceiling on what you can store:

| Plan | Included storage | Storage ceiling |
|---|---|---|
| Free | 1 GiB | 1 GiB |
| Hobby | 10 GiB | 20 GiB |
| Pro | 50 GiB | 250 GiB |
| Scale | 200 GiB | 1,000 GiB |

On a paid plan, storage beyond the included amount costs $0.03 per GiB-month,
up to the ceiling. Free storage is never billed: writes stop at 1 GiB.
Downloads (egress) and requests are not billed. Because storage is averaged,
20 GiB held for half a month uses 10 GiB of the allowance. A spend cap lowers
the ceiling to what it pays for, and support can raise a paid account's
ceiling. See [plans](plans.md).

A write past the ceiling is refused with `account_bytes`. While an account
stores more than its ceiling (for example after a downgrade to Free or a lower
spend cap), downloads are refused with `402 account_bytes`; listing, `HEAD` and
`DELETE` keep working so you can delete objects to get back under it.

When your account reaches its spend cap, existing buckets keep working within
your plan's limits. Retained object versions count toward stored bytes until
they are deleted.

## Region and durability

Buckets live in one region, served at `https://s3.gregale.dev` as region
`us-east-1`. Gregale stores objects on OVHcloud Object Storage and relies on
the provider's durability. There is no second region, and Gregale keeps no copy
of your objects outside the provider.

This region does not support versioning, so an overwrite or a delete cannot be
undone. Keep your own copy of data you cannot recreate.

## Create a bucket

Bucket names are unique within an app and an environment scope. Create one and
give an app access in one step:

```sh
gregale add bucket assets --app my-api --env production
gregale bucket list my-api
```

`add bucket` creates the bucket, waits until it is ready, and binds it to the
app with `read_write` access (`--permission read` or `write` to narrow it). It
is idempotent: running it again reuses the bucket and the binding.
`gregale bucket list` shows the bucket IDs that other commands take.
If a create or delete fails, Gregale keeps retrying it. While it does, the
bucket stays `provisioning` or `deleting`, and `bucket list` (and the API's
`retry` field) says why, how many attempts ran and when the next one starts.

With the API, `POST /v1/apps/{app}/buckets` creates a bucket:

```json
{"name": "assets", "scope": "production"}
```

`GET /v1/apps/{app}/buckets` lists your buckets with the limits and regions that
apply to your account.

Delete a bucket once it is empty, including any retained versions:

```sh
gregale bucket delete my-api BUCKET_ID
```

Deleting a non-empty bucket is refused. An app that still has buckets cannot be
deleted; delete its buckets first.

Full environment clones currently copy objects up to 5 GiB each on qualified
S3-compatible backends. A larger selected object is refused during capture with
`object_storage_copy_size_unsupported`, before object copying begins. Multipart
uploads keep their separate total object limit.

### Public buckets

A bucket created with `--public --serve-at /assets` serves its objects at
`https://<your-app-host>/assets/<key>` to anyone, without a signed URL, and
without waking your app. Responses are cacheable for five minutes, so a deleted
or replaced object disappears everywhere within that time. Anonymous reads may
use at most 75% of your account's monthly request and egress ceilings, and each
bucket serves at most 100 reads per second (bursts to 200), and one client
address at most 10 per second per bucket (bursts to 50); past any limit,
readers get `429`. A read of a key that does not exist answers `404` and does
not count against your ceilings. A public URL with a query string is
redirected (`301`) to the same path without it before anything is counted, so
query strings never reach your bucket: put an asset's version in its key, such
as `/assets/app.3f9c2e.js`, not in `?v=`. The mount path cannot change after
creation. Buckets are private unless created public.

A public bucket serves each object with the type it was stored with, on your
app's own hostname, so an HTML or SVG object runs as a page of your app. That
is what hosting a static site needs, but it also means anyone who can write to
the bucket can publish script on your origin. If your users upload files (for
example through upload URLs from `gregale bucket sign`), keep those uploads in a
private bucket and hand out signed download URLs, which always serve HTML and
SVG as attachments.

When public mount paths overlap, the longest matching path serves the request.
For example, `/assets/images/logo.png` uses the bucket mounted at
`/assets/images`, regardless of when the bucket at `/assets` was created.

Conditional public reads return `304` when unchanged and `412` when a
precondition fails. An unsatisfiable range returns `416` with `Content-Range`
when the provider supplies it. These failures do not expose provider error
documents and are not cached.

Resumed public downloads honor `If-Range`: a matching strong ETag or modification
date permits a partial response; a stale validator returns the full current
object. If the provider ignores the condition, the full-read fallback counts as
another request and must fit the remaining read and egress allowances.

Reads of a mount are served before your app's edge rules and access control:
`ip`, `jwt`, `geo`, `limit` and other rules, and the app's public auth mode
(Basic, bearer, IP allowlist), do not apply to them. Put anything that needs
those behind your app instead. SVG and XML objects are served with
`Content-Security-Policy: sandbox`, so opening one directly cannot run script
on your app's hostname.

### Derived objects (preview)

Derived objects are in preview, released per account, on Hobby and higher
plans: rendering runs your app's code.

A public bucket can render an object the first time someone asks for it,
through your app, and serve it from the bucket after that. Thumbnails, resized
or re-encoded images and document previews then cost one render per size, only
for the sizes people actually request, and your app sleeps on every later view.

Add a derive rule to a public bucket, such as one created with
`gregale add bucket media --app my-api --public --serve-at /img`:

```yaml
buckets:
  - bucket: media
    derive:
      - name: thumbs
        pattern: w{width}/{key...}   # the object key the rule renders
        route: /_derive/thumb        # the app path Gregale calls
        source: "{key}"              # the object it renders from
        values:
          width: ["100", "200", "400"]
```

Or with the CLI: `gregale bucket derive set my-api BUCKET_ID rules.json`,
where the file holds `{"rules": [...]}` with the same fields.

When `https://<your-app-host>/img/w200/cat.png` is requested and the bucket
(mounted at `/img`) has no `w200/cat.png`:

1. Gregale checks `width` against `values` and that the source `cat.png`
   exists. If either check fails, the viewer gets `404` without waking your app.
2. It calls your app with `GET /_derive/thumb?width=200&source=cat.png`. The
   request carries `X-Gregale-Derive-Rule`, `X-Gregale-Derive-Bucket`,
   `X-Gregale-Derive-Key` (`w200/cat.png`) and `X-Gregale-Derive-Source`
   headers, and none of the viewer's cookies or `Authorization`.
3. Your app reads the source through its bucket binding and answers `200` with
   the bytes and a `Content-Type`. Gregale stores them at `w200/cat.png` and
   serves them. Every later request is a plain public read.

In a pattern, `{name}` matches one path segment and `{name...}` matches the
rest of the key, at most once; literal text may surround both
(`{key...}.webp`). `source` is a reserved placeholder name. When several rules
match, the one with the longest text before its first placeholder wins.

What your app's answer does:

| App answers | Viewer gets | Stored |
|---|---|---|
| `200` with a `Content-Type` | the object, `X-Gregale-Derive: rendered` | yes |
| `200` with `Cache-Control: no-store` or `private` | the object, not cached | no |
| `404` or `410` | `404`, remembered for a minute | no |
| HTML, SVG, XML or JavaScript, no type, more than `max_bytes` (default 10 MiB, at most 32 MiB), or any other status | `502 object_derive_failed` | no |

- Rendered objects are ordinary objects: they count toward your storage,
  trigger `object.created` notifications, and you can delete them. Version
  the key (`w200/v2/…`) when your renderer changes, or delete what a rule
  rendered with `gregale bucket derive purge my-api BUCKET_ID thumbs
  [--source cat.png] [--dry-run]`. Purge only deletes an object while it is
  still the one the render stored: if you wrote your own object at that key,
  it is kept and counted as skipped.
- The app sees only what it needs to render: your app's host, the request ID
  and the client address. Viewer headers such as `Accept`,
  `Accept-Language`, `User-Agent` and cookies are not sent, because the
  result is stored for everyone; put choices like format or size in the key.
  Answer uncompressed: a response with `Content-Encoding` other than
  identity is refused.
- A served render is billed like any public read of the object (request and
  egress).
- Renders must be deterministic for their key: two requests at once may both
  render, and the last write wins.
- Each bucket renders at most 5 objects a second (bursts to 20), and one
  client address at most 1 a second (bursts to 5); past that, viewers get
  `429`. A full renderer answers `503` with `Retry-After`.
- A render runs through your app's normal routing, so your edge rules apply
  to it. A public auth mode on the app (Basic, bearer, IP allowlist) refuses
  renders.
- If storing fails, for example because the account is at its storage ceiling,
  the viewer still gets the rendered object once, with
  `X-Gregale-Derive: rendered-unstored`.
- Rules exist only on public buckets. `derive: []` removes the rules the
  manifest set; rules set with the CLI are kept, and a name used by both fails
  the deploy. A bucket holds up to 20 rules. A pattern, route or source is
  at most 512 bytes, and a placeholder's `values` list holds at most 64
  values of at most 128 bytes each.

## Browse objects

List current objects using a bucket name or ID. Each item includes its key,
size in bytes, last-modified time, and ETag when available.

```sh
gregale bucket objects list my-api BUCKET_ID --prefix reports/ --limit 100 --json
```

Each call fetches one page. For the next page, pass the returned `next_cursor`
as `--cursor` and keep the same bucket and prefix. Use `--json` to read the
exact keys and cursor in scripts.

## Preview a directory upload

`bucket sync plan` compares local file metadata with the current objects in
a bucket. Relative file paths become slash-separated object keys. A nonempty
prefix gets a trailing `/` if needed.

```sh
gregale bucket sync plan my-api BUCKET_ID ./reports --prefix reports/ --json
```

The read-only plan marks new objects as `would_upload`, and existing objects
with a different size as `would_replace`. Equal sizes leave content equality
unknown and are marked `needs_verification`. Objects found only in the bucket
appear as `remote_only`. Each remote entry includes its listed ETag when
available. The `skipped` section identifies symlinks and other non-regular
files that the planner encountered.

Add `--verify` to compare equal-size files using SHA-256 checksum metadata on
supported buckets. Matching files are marked `unchanged`. A checksum mismatch
is marked `would_replace`, including when the files have the same size.
Entries with unavailable checksum metadata or a changed ETag during planning
stay at `needs_verification`. Each verification uses metered metadata requests
and reads the local file. Remote object bodies are unnecessary.

Save a plan with `--out` to record SHA-256 fingerprints for the proposed
uploads and replacements. Review the saved JSON, then apply it explicitly.

```sh
gregale bucket sync plan my-api BUCKET_ID ./reports --prefix reports/ --verify --out plan.json
gregale bucket sync apply plan.json --confirm --json
```

Apply uses the original API endpoint and bucket. By default it stages each
candidate and checks its fingerprint before uploading. A new key uses `If-None-Match: *`.
A replacement uses the recorded ETag as `If-Match`.

Apply processes one file at a time by default. Use `--parallel 4` to stage
and transfer up to four files at once. Choose 1 to 16 file workers. Each
multipart transfer sends one part at a time, and temporary disk space must
fit the files and multipart parts staged by the active workers. The report
follows the order in the saved plan.

Use `--max-staging-bytes 8GiB` to cap the temporary upload data reserved by one
sync run. By default, each worker reserves the file size and room for one
potential multipart part before staging. Workers wait for space to become
available. A file whose reservation exceeds the budget reports
`staging_budget_exceeded`, and other files can continue. The flag accepts
positive byte counts or whole numbers with `KiB`, `MiB`, `GiB`, or `TiB`.

Use `--stream-multipart` to upload a multipart file that is larger than the
staging budget. Sync verifies the complete source against the plan, then checks
each part against its saved fingerprint before sending its staged bytes.
The multipart reservation covers one part per active file. Single PUTs
reserve and stage the full file.

```sh
gregale bucket sync apply plan.json --confirm --stream-multipart --max-staging-bytes 256MiB --json
```

Entries marked `unchanged`, `needs_verification` or `remote_only` appear as skipped.
A conflict, changed source, or pending upload produces a nonzero exit code
even when other files upload successfully.

Apply records progress in Gregale's private CLI state directory. To continue
an interrupted run, use the same plan JSON and CLI state directory.

```sh
gregale bucket sync apply plan.json --confirm --resume --json
```

Resume retains completed results, continues existing multipart sessions, and
starts files that were never dispatched. Every upload still uses the saved
source fingerprint and destination condition. If a single PUT was interrupted,
resume checks its write receipt. An unconfirmed outcome stays pending.
You can choose a different `--parallel` value or staging budget when resuming
the same plan. Include `--stream-multipart` on resume to keep staging one part
at a time. If an edit interrupts an upload, restore the planned source before
resuming.

Use `--progress plain` to watch an apply run or `--progress ndjson` to read
progress from a script. Progress is off by default and goes to stderr.
With `--json`, stdout contains the final apply report.

```sh
gregale bucket sync apply plan.json --confirm --parallel 4 --progress plain
gregale bucket sync apply plan.json --confirm --resume --progress ndjson --json
```

Progress shows file counts by phase, planned upload bytes, bytes confirmed by
storage, and bytes in completed objects. A resumed multipart upload counts
each part it verifies against storage once. Single PUTs contribute bytes when
their outcome is confirmed. NDJSON records have type `bucket_sync_progress`,
`schema_version` 1, and an `event` of `start`, `update`, `finished`, or
`stopped`. A phase absent from `files` has a count of zero. Check the final
report for each file's outcome.

## Restore a bucket prefix to a directory

Use `--direction pull` to plan a restore of missing files. A key such as
`reports/annual/2026.csv` under the prefix `reports/` maps to
`annual/2026.csv` in the destination directory. Review the saved plan before
applying it.

```sh
gregale bucket sync plan my-api BUCKET_ID ./restore --direction pull --prefix reports/ --out pull.json
gregale bucket sync apply pull.json --confirm --parallel 4 --progress plain
```

The plan records object sizes and ETags. It marks existing regular files as
`already_present` and flags unsafe paths, file and directory
collisions, and objects without a strong ETag as `blocked`. Case and Unicode
normalization aliases count as collisions for portability. Apply creates
missing directories and skips these entries. It uses a signed conditional
GET on buckets that support verified reads, then publishes each complete file
atomically. A changed or removed object, or a local file that appears after
planning, reports a conflict. Other files can still finish. Progress tracks
bytes received into staging and bytes published to the destination.

Add `--verify` to audit files already present on disk. The plan reports
`unchanged` for matching checksums, `differs` for different sizes or
checksums, and `needs_verification` when checksums are unavailable or the
listed revision changes during planning. Equal-size comparisons use local
file reads and ETag-guarded remote SHA-256 metadata, including multipart
checksums. Apply skips these audit findings and restores the missing files
listed in the plan.

```sh
gregale bucket sync plan my-api BUCKET_ID ./restore --direction pull --prefix reports/ --verify --json
```

Resume with the same plan and CLI state directory to keep completed results
and retry incomplete downloads. For objects with a verified multipart layout,
resume checks saved parts against the planned revision and fetches missing or
damaged parts. Progress counts parts once their checksums are verified.
Downloads without a verified layout restart from the beginning of the file.
When every part is already staged and the planner is unavailable, apply
compares the stage against a guarded whole-object read before publishing it.
If the stage differs, apply keeps it until a verified replacement is ready.
Replacing the stage requires space for a second copy. Before an online resume
starts downloads, apply removes interrupted replacements tracked by the run.
Apply checks any advertised full-object SHA-256 against the downloaded bytes.
Save a fresh plan to reconsider conflicts. Use `--max-staging-bytes` to limit
the bytes reserved by active downloads. The `--stream-multipart` flag applies
to uploads.

```sh
gregale bucket sync apply pull.json --confirm --resume --progress ndjson --json
```

### Restore from retained history

For buckets with version history, use `--as-of` with an RFC 3339 timestamp.
The plan selects the newest retained revision at or before the cutoff for
each key. A selected delete marker appears as `deleted_at_cutoff` and is
skipped on apply. Planning rejects tied timestamps for a selected revision
and mutable null versions. The results reflect the versions and delete
markers still present in the bucket's history.

```sh
gregale bucket sync plan my-api BUCKET_ID ./restore --direction pull --prefix reports/ \
  --as-of 2026-12-05T18:00:00Z --out restore.json
gregale bucket sync apply restore.json --confirm --progress plain
```

Apply and resume use the immutable version IDs in the plan. A removed
version reports a conflict. With `--verify`, historical pull plans compare
equal-size files against SHA-256 metadata for the selected version. Purged
versions and unavailable checksum metadata appear as `needs_verification`.
Verification requests metadata only.

### Preflight a saved restore plan

Run preflight before apply to check the remote objects selected for download.

```sh
gregale bucket sync check restore.json --json
```

Preflight compares ETags, sizes, and any pinned version IDs. Gregale checks
up to 50 revisions per API request using metered provider HEAD requests.
Older servers and environment branch buckets use individual signed HEAD
requests through the gateway. Preflight reports `ready` for matching
revisions, `missing` for unavailable revisions, `changed` for different
metadata, and `unverified` when the check cannot confirm a revision.
Preflight uses metadata only and leaves restore files and checkpoints
untouched. Apply checks the planned revisions again at transfer time.

For an interrupted restore, use the same saved plan and CLI state directory
as apply.

```sh
gregale bucket sync check restore.json --resume --json
```

Resume preflight uses the checkpoint SHA-256 to verify completed files and
reports matches as `already_restored`. It reports missing, changed, or
unreadable completed files as `local_missing`, `local_changed`, or
`local_unreadable`. Saved conflicts and unreadable entry checkpoints appear
as `conflict` and `checkpoint_unreadable`. Only pending downloads are
checked remotely. The command exits successfully when every entry is
`ready` or `already_restored`.

If verification finished before the restore stopped, resume preflight
rechecks the staged file against its saved SHA-256. A matching stage with
a missing destination reports `ready` when its file flags and directory
permissions allow publication. Preflight excludes it from download space
estimates and remote checks. A changed stage or a blocked publication
reports `local_conflict` and leaves the stage available for review.

Add `--check-destination` to inspect pending download paths before checking
their remote revisions. It works for a fresh plan and with `--resume`.

```sh
gregale bucket sync check restore.json --check-destination --json
```

Occupied destinations, unsafe parent paths, and permissions that prevent
creating files or missing directories appear as `local_conflict`. Paths that
cannot be inspected appear as `local_unreadable`. These entries skip remote
checks and make preflight exit nonzero. When resuming after an interrupted
publish, a destination that matches its verified staging file appears as
`already_restored`. Apply rechecks paths when it runs.

Use `--check-space` to check destination paths and estimate space for the
remaining downloads.

```sh
gregale bucket sync check restore.json --check-space --json
```

Preflight sums the bytes still needed by filesystem and uses the nearest
existing parent for a directory that apply will create. With `--resume`, it
excludes completed files that match their checkpoints. For staged multipart
downloads, it checks the pinned layout and part checksums and counts the
parts that still need to be fetched. When the layout is unavailable and apply
will restart an incomplete multipart download as a whole-object read, preflight
budgets the full planned size and estimates the space reclaimed by discarding
the stage. A failed planner request keeps the full space estimate and reports
`unverified` if the entry would otherwise be ready.
A complete stage of the expected size may be published in place
after apply verifies its bytes. If space is only sufficient for in-place
publication, preflight reports `space_unverified`. It also estimates
reclaimable space for incomplete single-stream downloads.
When resuming a retained multipart layout, preflight checks that the stage
can be opened for writing. Whole-object fallback can verify a complete stage
with read-only access and publish it in place. When its size already differs
from the plan, preflight checks whether apply can replace it. Apply checks
replacement permissions before downloading replacement data.
Preflight also estimates the space reclaimable from an interrupted replacement.
Preflight reads layout metadata and staged files without transferring object
data or updating checkpoints.

Set `--min-free-bytes` to include the same free-space floor you plan to use
with apply. This also enables the destination and space checks.

```sh
gregale bucket sync check restore.json --resume --min-free-bytes 2GiB --json
```

The JSON `filesystems` list reports `required_bytes` and `available_bytes`.
When obsolete stages can free space, it reports `reclaimable_bytes`. It also reports
`min_free_bytes` when a floor is set. Preflight checks each filesystem's
available space and the combined demand on any APFS container they share.
Shared capacity checks count downloads that fit on their own volume, so an
object over its volume's quota does not consume capacity in the estimate.
When download order determines which quota-limited files fit and can change the
shared result, preflight reports `space_unverified`. Interrupted replacements
reclaimed at startup can contribute shared space even when their volume is over
quota or their destination is occupied. Online resume preflight reports a
local conflict for a replacement that fails apply's cleanup checks.
Stages blocked by permissions, deletion ACLs, or immutable and append-only
flags contribute zero reclaimable bytes. Preflight reports a local conflict
when the selected download path would discard one.
Preflight also reports
`space_unverified` when cleanup on a sibling volume might make a currently
blocked download fit, or when capacity depends on when workers discard their
obsolete stages. A worker can discard an unverified stage when its own volume
quota blocks the download, the destination is occupied, or the multipart
planner rejects the saved revision or layout. A worker can also discard an
obsolete single-stream stage in a directory that allows deletion and blocks
creation of new files.
On macOS, preflight reads shared capacity through `diskutil` and counts unused
APFS reserves toward downloads and the free-space floor on the volumes that own
them. If a measurement is unavailable, preflight reports `space_unverified`
unless the remaining measurements establish sufficient space.

Space measurements are available on Linux and macOS. Filesystems with too
little space report `insufficient_space`. Where space cannot be measured,
preflight reports `space_unverified`. Both outcomes skip further remote
metadata checks for the affected downloads and make preflight exit nonzero.
The estimate reflects the space observed during preflight.

### Keep free disk space during apply

Set a free-space floor when applying a saved pull plan on Linux or macOS.

```sh
gregale bucket sync apply restore.json --confirm --min-free-bytes 2GiB
```

Before transferring object data, apply measures free space on its destination
filesystem and accounts for active downloads in the same apply run. For a
multipart resume, it checks the pinned layout and reads each checkpointed part
to verify its checksum. The guard reserves space for the parts that still
need to be fetched, including any that fail verification. It uses the full
planned size for fresh downloads and when the multipart layout is unavailable.
When active reservations or their staged writes leave too little space, apply
queues waiting downloads for another space check when a reservation in the
same pool clears. Discarding a failed transfer or publishing a replacement can
free space for those downloads. Eligible transfers can use the available
worker slots.
A download that would cross the floor reports
`insufficient_space`. A failed space measurement reports
`space_unverified`. Apply defers those files, keeps their checkpoints
available for `--resume`, and continues with eligible files on other
filesystems. Each admission uses the free space observed at that moment.

If a download runs out of disk space or hits a filesystem quota during apply,
it reports `insufficient_space`. Free space or increase the quota, then rerun
apply with `--resume`. Multipart restores recheck the
staged parts recorded in the last durable checkpoint and fetch the remaining
parts. Single-stream restores restart the download of the same pinned revision.
Apply publishes the destination file only after verifying the download.

On backends with signed part range reads, multipart restores also save a
SHA-256 checkpoint every 64 MiB within the current part. On resume, apply
rehashes the saved prefix and fetches the unread range from the same pinned
revision. A prefix that fails verification causes the affected part to be
downloaded from its start. Apply checks the complete part against its
verified SHA-256 before recording it as complete. Space checks count an
unfinished part at its full size.

### Publish verified staged files offline

Use the original saved pull plan and its local checkpoint to finish
publishing files whose downloads already passed verification.

```sh
gregale bucket sync check restore.json --resume --publish-only --json
```

The offline preview checks local paths and staged SHA-256 digests without
credentials or S3 requests. It reports `ready` for verified stages that can
be published, `deferred` for entries that still need a download, and
`local_conflict` for occupied or unsafe paths. It leaves files and
checkpoints intact and exits nonzero when entries still need attention.
Use online preflight for download space estimates.

```sh
gregale bucket sync apply restore.json --confirm --resume --publish-only --json
```

This mode works without credentials or network access. Apply rechecks each
staged file against its checkpoint SHA-256 and publishes it atomically.
If the destination is occupied by another file, apply reports a conflict
and preserves both files. Downloads that still need data report `deferred`
and retain their checkpoints and staged bytes. Apply exits nonzero while
the restore has deferred entries or conflicts. Run an online apply with
`--resume` to finish those downloads when the bucket is available.

### Compare saved restore plans

After saving a fresh pull plan, compare it with the reviewed plan before
applying it.

```sh
gregale bucket sync diff restore-old.json restore-new.json --json
```

Both plans must use the same API endpoint, app, bucket, prefix, destination,
and historical cutoff. The comparison reads the two plan files offline.
It reports changes by key in sorted order, with before and after metadata.

* `added` or `removed` means the key appears in just one plan.
* `revision_changed` means the ETag, size, version ID, or delete marker differs.
* `decision_changed` means the planned action, path, or reason differs. For
  example, a download may become `already_present` after a partial restore.

A key can have both a revision and a decision change. A successful
comparison exits zero even when it finds differences.

### Apply the exact plan you reviewed

Preflight reports the file's `plan_sha256`. Diff reports
`before_plan_sha256` and `after_plan_sha256`. Use the digest for the plan
you reviewed and intend to apply.

```sh
gregale bucket sync apply restore-new.json --confirm --plan-sha256 "$REVIEWED_SHA256"
```

Set `REVIEWED_SHA256` to the 64-character lowercase digest from that review.
Apply checks the exact saved file bytes, including JSON whitespace, before
it contacts the API or creates a destination or checkpoint.

### Check restored files offline

Use the saved pull plan and the same CLI state directory as apply.

```sh
gregale bucket sync verify restore.json --json
```

The command reads local restore checkpoints and compares downloaded files
against their recorded SHA-256 fingerprints. It reports `verified` for files
that match, `changed` for drift, `missing` for absent completed files, and
`not_restored` when a planned download has no completed checkpoint. A file or
checkpoint that cannot be read is reported as `unreadable`. Any unverified
download produces a nonzero exit code.

### Verify a copied restore with a receipt

Export a receipt from the original CLI state after restoring the files.

```sh
gregale bucket sync verify restore.json --export-receipt restore.receipt.json
```

The CLI writes a new receipt after all planned downloads pass verification.
It records the saved plan's SHA-256 and each restored file's relative path,
size, and original SHA-256. Keep the receipt and the exact plan file with
the backup.

On another machine, verify the copy offline without Gregale state or
credentials.

```sh
gregale bucket sync verify restore.json --receipt restore.receipt.json --directory ./copied-restore --json
```

Omit `--directory` to use the original directory from the plan. Verify uses
the trusted receipt as its checksum baseline and reports missing or changed
files by relative path.

### Repair missing restored files

Resume the saved pull plan with `--repair-missing` to restore previously
completed downloads whose local paths are now absent. Incomplete downloads
resume as usual.

```sh
gregale bucket sync apply restore.json --confirm --resume --repair-missing --progress plain
```

Repair reads the object pinned by the plan's ETag or version ID. The CLI
checks the original restore's SHA-256 before publishing to the absent path.
If the source changed, the version was removed, or a local file appeared
during the repair, apply reports a conflict. The original fingerprint remains
available for offline verification after a failed or interrupted repair.

### Repair a copied restore with a receipt

Use the saved pull plan and an exported receipt to repair missing files on
a replacement machine. Sign in to the same Gregale endpoint to read the
objects pinned by the plan.

```sh
gregale bucket sync apply restore.json --confirm --repair-missing \
  --receipt restore.receipt.json --directory ./copied-restore
```

Gregale checks existing files against the receipt locally and downloads
only absent files. It verifies the receipt's SHA-256 before publishing
each download. Changed local files, paths occupied during repair, and
unavailable source revisions are reported as conflicts.

The repair creates its own checkpoints. To continue an interrupted run,
repeat the command with `--resume` and the same plan, receipt, and directory.
Omit `--directory` to repair the original directory from the plan. Run
`bucket sync verify` with the receipt afterward to check the result offline.

### Stage recovery candidates for changed files

Use a saved pull plan and receipt to fetch verified copies of changed
regular files into a separate directory. Sign in to the same Gregale
endpoint to read the pinned revisions.

```sh
gregale bucket sync apply restore.json --confirm \
  --receipt restore.receipt.json --directory ./copied-restore \
  --stage-changed ./restore-candidates
```

Gregale checks the copied restore locally and skips matching or missing
files. It verifies each downloaded candidate against the receipt's
SHA-256 before publishing at the original relative path in the candidate
directory. Use the reported `staged` paths to compare the candidates with
the files in your restore. An occupied candidate path, an unsafe local
path, or an unavailable source revision reports a conflict.

Repeat the command with `--resume` and the same directories to continue
an interrupted staging run. Use `--repair-missing` in a separate run to
recover absent files.

### Review staged recovery candidates offline

Review the paths covered by a saved pull plan and receipt without an API
connection or CLI state.

```sh
gregale bucket sync recovery review restore.json \
  --receipt restore.receipt.json --directory ./copied-restore \
  --candidates ./restore-candidates --out recovery-review.json
```

A path is `ready` when the local file differs and the candidate matches
the receipt. A matching local file is `unchanged` when its candidate is
verified or absent.
Other findings include `candidate_missing`, `candidate_changed`,
`local_missing`, and `unreadable`. Review reports both files' statuses
by relative path.

Use `--json` for the structured report. With `--out`, Gregale saves a
new review containing the plan SHA-256 and the observed sizes and
SHA-256 hashes of readable files on both sides. The review is saved even
when a finding needs attention and the command exits nonzero. Omit
`--directory` to use the directory recorded in the plan.

### Apply a saved recovery review

Apply the `ready` candidates offline with the saved pull plan, receipt,
and recovery review.

```sh
gregale bucket sync recovery apply restore.json --confirm \
  --receipt restore.receipt.json --review recovery-review.json \
  --backup-directory ./restore-backup
```

Gregale checks the current file and candidate against their reviewed
SHA-256 fingerprints before replacement. A change to either file, an
occupied backup path, or another hard link to the file being replaced
reports a conflict. Other ready files can still
complete. Each completed replacement preserves its displaced file at
the same relative path in the backup directory.

Apply uses atomic file swaps on macOS and Linux. Choose a separate backup
directory on the same filesystem as the restore so Gregale can hard-link
each original before the swap. Repeat the command with `--resume` and
the same inputs and CLI state directory to reconcile an interrupted run.

### Roll back an applied recovery review

Use the saved pull plan, receipt, review, backups, and the same CLI state
directory as `gregale bucket sync recovery apply`. Rollback runs offline and uses the apply
journal to select completed replacements.

```sh
gregale bucket sync recovery rollback restore.json --confirm \
  --receipt restore.receipt.json --review recovery-review.json \
  --backup-directory ./restore-backup \
  --preserve-directory ./rolled-back-files
```

Gregale rechecks the installed file against the receipt and the backup
against the review. A changed file, missing backup, occupied preserve
path, or another hard link to the installed file reports a conflict.
A completed rollback restores the original
bytes and keeps the displaced replacement at the same relative path in
the preserve directory. The original backup remains available.

Choose a separate preserve directory on the same filesystem as the
restore. Rollback uses atomic swaps on macOS and Linux. Repeat the
command with `--resume` and the same inputs to continue an interrupted
rollback.

### Inspect recovery status offline

Use the saved plan, receipt, review, directories, and the same CLI state
directory as the recovery operation.

```sh
gregale bucket sync recovery status restore.json \
  --receipt restore.receipt.json --review recovery-review.json \
  --backup-directory ./restore-backup \
  --preserve-directory ./rolled-back-files --json
```

Status reads journal phases and checks the fingerprints and file links
needed for each recorded operation. It reports `not_started` before an
apply run exists, `apply_pending` or `rollback_pending` for work that can
continue, and `applied` or `rolled_back` for verified completions.
`apply_swapped` and `rollback_swapped` identify verified swaps that
finished before the journal was updated. The report names the command
to run with `--resume` for those swaps and for pending work.

Changed or missing files that an operation needs appear as `conflict`
and produce a nonzero exit code. Pass the preserve directory used by
`gregale bucket sync recovery rollback` to inspect that rollback. If a recovery operation is
active, retry status after it stops. Status leaves the recovery trees
and journals untouched.

### Clean up staging after recovery

An interruption after a recovery entry completes can leave its hidden
staging directory behind. Preview cleanup using the saved inputs and the
same CLI state directory as the recovery.

```sh
gregale bucket sync recovery prune restore.json \
  --receipt restore.receipt.json --review recovery-review.json \
  --backup-directory ./restore-backup \
  --preserve-directory ./rolled-back-files --json
```

Add `--confirm` to remove eligible staging links and their empty
directories. Gregale selects completed journal entries and checks that
each staging link refers to the same verified file at its expected
restore, backup, or preserve path. Include the preserve directory used
for rollback to check the links left by that rollback and its apply.

Pending entries remain available for resume. Cleanup reports a conflict
if a recovery file differs or the staging directory contains an
unrecognized file. It keeps conflicted staging directories for review.

## Back up a prefix to another S3 bucket

Create a pull plan for the prefix, then copy its selected objects to a private
S3 bucket you control in an independent storage location. Use short-lived
credentials when available. Set `GREGALE_BACKUP_ACCESS_KEY_ID`,
`GREGALE_BACKUP_SECRET_ACCESS_KEY` and optionally
`GREGALE_BACKUP_SESSION_TOKEN` for the backup bucket. Keep that bucket private,
set default encryption, and grant the backup identity access to
`gregale-backups/` for writes, readback and multipart abort. The provider must
support path-style requests and conditional PUT and multipart completion.

```sh
gregale bucket sync plan my-api BUCKET_ID ./restore --direction pull \
  --prefix reports/ --out backup-plan.json
gregale bucket backup create backup-plan.json --state ./backup-state \
  --endpoint https://s3.example.net --region us-east-1 --destination my-backups --json
```

The CLI fetches the selected source bytes, even when a matching local file
already exists. Current-key reads use the plan's ETag. To pin retained versions
on a versioned source, make the pull plan with `--as-of`. A missing or changed
object stops the backup before the manifest is published. A live prefix listing
can span several moments in time. Quiesce writers if your application needs a
coordinated snapshot across keys.

Keep the original plan and state directory to retry an interrupted backup.
Run the same create command with `--resume`. The CLI reads back completed
objects to confirm their SHA-256 and copies only objects still missing from
the destination. Backup requests and destination readback can incur storage,
request and transfer charges. Configure the destination to expire incomplete
multipart uploads after enough time for your longest run.

Keep the returned backup ID and manifest SHA-256 separately from the backup
bucket. With read-only credentials for the backup bucket, you can restore
without access to the source bucket or its Gregale account.

```sh
gregale bucket backup restore BACKUP_ID ./recovered \
  --endpoint https://s3.example.net --region us-east-1 --destination my-backups \
  --manifest-sha256 MANIFEST_SHA256
```

Restore verifies each object's size and SHA-256 before publishing its file.
Existing matching files are reused. An existing file with different content
stops the restore. The backup contains object bytes and their source
identities. It can restore keys that map to distinct local paths.

### Pin backup bucket versions

Enable S3 versioning on the backup bucket and pass `--versioned` to
`bucket backup create` or `bucket backup run`. The writer needs
`s3:GetBucketVersioning` to confirm versioning is enabled. Both backup
verification and recovery need `s3:GetObjectVersion` to fetch exact
versions. Keep the same flag when resuming a backup. The first versioned
incremental run copies any objects whose earlier backups lack version pins.

Pause unversioned writers and finish or abandon their incomplete runs before
enabling versioning on an existing destination. Keep versioning enabled after
the switch. Use `retention-plan --versioned` and the usual reviewed apply to
retire pre-versioning runs as they age out. The plan uses the explicit S3
`null` version for their original manifests and still-current payloads. Apply
checks the bytes against the recorded checksums and sends an ETag condition
with each null-version deletion. For large payloads, apply saves checksum
progress in its cleanup journal. Rerun the same reviewed plan after an
interruption to resume with an ETag-conditional range read. The destination
must support exact conditional deletes and conditional range reads for large
legacy payloads. Other versions and keys still needed by live backups are
preserved.

Keep the receipt's `manifest_version_id` with its backup ID and SHA-256.
Pass it as `--manifest-version-id` to `bucket backup restore` or
`bucket backup recovery plan`. The saved recovery plan carries
the ID into apply. Scheduled verification and restore drills use the
version in the policy receipt. Payloads are always read at their recorded
version and checked against the manifest's size and SHA-256.

Overwrites and delete markers leave retained versions recoverable.
Configure lifecycle rules to keep every version referenced by a retained
backup, including older versions reused by incremental runs. Give backup
workers write and readback access, and restrict access to policy records
and permanent version deletion. Stored versions can increase storage costs.
For versioned cleanup, [review an exact-version plan](#review-cleanup-for-a-versioned-backup) before applying it.

### Recover into a replacement Gregale bucket

Use an existing replacement bucket and the backup ID and manifest SHA-256
from the offsite backup receipt. The backup credentials need read access to
the offsite bucket. The selected Gregale connection reads the replacement
bucket during planning and needs read and write access when applying a plan.

```sh
gregale bucket backup recovery plan BACKUP_ID \
  --manifest-sha256 MANIFEST_SHA256 \
  --endpoint https://s3.example.net --region us-east-1 --destination my-backups \
  --target-app replacement-app --target-bucket REPLACEMENT_BUCKET_ID \
  --out recovery.json
```

Review the replacement bucket UUID, object keys, byte total, and conflicts
in the plan. Where provider metadata lookup is available, backups capture
`Content-Type`, `Cache-Control`, `Content-Disposition`,
`Content-Encoding`, `Content-Language`, and custom `x-amz-meta-*`
fields. Manifests store custom metadata with
lowercase keys and preserve empty values. Gregale's internal metadata is
excluded. An incremental backup records metadata changes even when it
reuses the existing payload. For an older API or a bucket that needs
gateway reads, backups capture the type through signed HEAD. Manifests
with captured metadata require a CLI and replacement bucket API that
support reading and restoring it. When `Content-Type` is absent, recovery infers the
type from the object key. Existing objects appear as conflicts in the plan
and are left in place during apply. Use an empty bucket for a full recovery.
The plan reports upload limits and requires conditional
multipart support for objects above the single-upload limit.

```sh
gregale bucket backup recovery apply recovery.json --confirm \
  --plan-sha256 REVIEWED_PLAN_SHA256 --state ./recovery-state --json
```

Apply verifies each offsite payload into private temporary storage before
upload, then uses a create-only write. A key created after review is
preserved. The command reads back each new object, checks its ETag and
SHA-256, verifies the recorded HTTP headers and custom metadata when
available, and saves the confirmed result in the state directory. A
multipart recovery carries the same metadata into its upload session and
checks it again on resume. Backups and restores hash stored bytes, including
gzip-encoded objects. The manifest distinguishes an absent encoding or
language header from one an older API could not verify.

On S3 placements that expose immutable version IDs, backup records the
tags observed for that version. Tags can change in place, so a retained
version's tags reflect the backup read time. The manifest distinguishes
a verified empty tag set from a source where tag capture is unavailable.
Each tag lookup counts as a provider request. Recovery requires tag
verification support when a tag set was captured. It sends tags with
the create-only upload, then checks them after upload and on resume.

Scratch space needs to fit the largest object being recovered. The default
per-object staging budget is 8 GiB. Use
`--scratch` and `--max-staging-bytes` to select a filesystem and adjust that
budget.

After an interruption, add `--resume` with the same reviewed plan, digest,
and state directory. A retry rechecks the destination ETag, payload, and
recorded metadata before skipping a verified object. It reconciles interrupted
writes through their receipts or multipart sessions. Use the same CLI state
home for multipart retries. Pending attempts or conflicts return nonzero with
per-object results. Retain the recovery state directory until recovery is
complete.

### Schedule and monitor a backup policy

`bucket backup run` takes a fresh inventory of one nonempty prefix with up to
10,000 current objects. A policy name binds that prefix and source bucket to the
destination. Use a new name when changing the source. The destination saves
each inventory page and its continuation cursor before the next list request.
It also keeps per-object SHA-256 checkpoints and a verified run receipt. A
retry on another worker can resume listing or copying with the same run ID.
Use a new ID for each new snapshot. A listing can span several moments in
time. Pause writers if the application needs a coordinated snapshot.

Backups above 1,000 objects have a manifest index that records the SHA-256 of
each page and its exact version ID when using `--versioned`. The latest
receipt advances after all manifest pages and referenced payloads have
been verified. Upgrade backup, restore, verification and retention workers
before scheduling larger prefixes. Existing backups remain readable.
Manifest page records stay available with their archived index so retention
can account for shared payloads.

Use a [scheduled Job](jobs.md#schedules) with an image containing the Gregale
CLI. Its entrypoint should obtain scoped source and destination credentials
from your secret provider and export the backup variables above at runtime.
Set `GREGALE_TOKEN` for the source API. Keep credentials out of image layers
and command arguments. The CLI uses the Job's `GREGALE_RUN_ID` automatically.
For a manual run outside Jobs, supply `--run-id UUID`.

```sh
gregale job create nightly-reports --image BACKUP_IMAGE \
  --schedule '0 3 * * *' --timezone UTC --retries 2 \
  --schedule-policy '{"version":1,"overlap":"skip","start_deadline_seconds":120,"missed_runs":"coalesce_latest"}' \
  -- /usr/local/bin/backup-entrypoint bucket backup run nightly-reports my-api BUCKET_ID \
  --prefix reports/ --endpoint https://s3.example.net --region us-east-1 \
  --destination my-backups --json
```

Here `backup-entrypoint` loads credentials and passes its arguments to
`gregale`. Use a destination that also supports conditional PUT with
`If-Match`. Grant the writer access to list the backup prefix so it can
distinguish missing records from access errors. Grant `s3:GetBucketVersioning`
so scheduled runs can check the destination before writing. Use `--versioned`
when versioning is enabled. Without it, the destination must never have had
versioning enabled and must have no MFA Delete configuration. Set a Job
timeout and scratch space budget for the full transfer. Completed runs print the backup ID
and manifest SHA-256 used by `bucket backup restore`.

Run the freshness check on a separate schedule with read-only destination
credentials. If the backup schedule is paused, skipped, or fails before
writing a receipt, this check still reports when the last verified snapshot is
too old.

```sh
gregale bucket backup status nightly-reports --max-age 26h \
  --endpoint https://s3.example.net --region us-east-1 --destination my-backups --json
```

The check returns a nonzero exit code for a missing or stale backup or when the
latest manifest cannot be verified. Age is measured from when the source
snapshot was captured, so a retry cannot make old data fresh. To receive an
alert, run this command periodically in a separate Job and scope a
[`job_failures` alert](alerts.md#boot-job-and-cron-failures) to that Job:

```sh
gregale job create reports-backup-check --image BACKUP_CHECK_IMAGE \
  --schedule '20 * * * *' --timezone UTC --retries 0 \
  -- /usr/local/bin/backup-entrypoint bucket backup status nightly-reports \
  --max-age 26h --endpoint https://s3.example.net --region us-east-1 \
  --destination my-backups --json

gregale alert create --app my-api --name 'Reports backup freshness check failed' \
  --metric job_failures --job reports-backup-check --comparison gt --threshold 0 \
  --window-spec 1h --channel OPS_SLACK_ID
```

The monitor image needs only read-only destination credentials. Run the same
status command from an external monitor if it also needs to detect a Gregale
scheduler outage.

#### Verify the latest backup's payloads

Run `bucket backup verify` with read-only destination credentials. The command
pins the latest verified manifest, streams every payload it references, and
checks the recorded size and SHA-256. This includes payloads reused from
earlier incremental backups. The CLI needs no source credentials or local
space for restored objects.

```sh
gregale bucket backup verify nightly-reports \
  --endpoint https://s3.example.net --region us-east-1 --destination my-backups \
  --timeout 1h --out ./verification.json --json
```

The report identifies the checked backup and manifest and includes object
counts, verified bytes, and per-object issues. Missing or mismatched payloads
fail the check. A deadline, interrupted scan, or unreadable destination returns
an incomplete result. Both results exit nonzero. A successful run can save
a private receipt at a new path. Keep receipts in a trusted location. To see
the most recent receipt you saved alongside the current freshness result, pass
it to `bucket backup status`.

```sh
gregale bucket backup status nightly-reports --max-age 26h \
  --endpoint https://s3.example.net --region us-east-1 --destination my-backups \
  --verification-receipt ./verification.json --json
```

The status report indicates whether the receipt matches the latest backup.
A backup can pass freshness checks before its payload verification has run.

Schedule verification separately from backup creation using a Job with
read-only backup credentials, a timeout large enough for a full read, and
overlap set to skip. Run it after the expected backup completion window.

```sh
gregale job create reports-backup-verify --image BACKUP_CHECK_IMAGE \
  --schedule '0 6 * * *' --timezone UTC --timeout 3600 --retries 0 \
  --schedule-policy '{"version":1,"overlap":"skip","start_deadline_seconds":120,"missed_runs":"skip"}' \
  -- /usr/local/bin/backup-entrypoint bucket backup verify nightly-reports \
  --endpoint https://s3.example.net --region us-east-1 --destination my-backups --json
```

The job can log the JSON report and publish the successful receipt through
the [Job artifact workflow](jobs.md#results-and-artifacts). Store the receipt
in a separate results location so the verifier keeps read-only access to the
backup destination. Use the Job's failure alert for failed or incomplete
scans. A full verification reads the entire snapshot and can incur transfer
and request charges.

#### Rehearse an offsite restore

`bucket backup drill run` selects the policy's latest verified snapshot
once, then restores its files to a private temporary directory. It uses
read-only backup credentials and the same checksum, file creation, and
publication checks as a regular restore. The CLI removes the drill workspace
after success, failure, or interruption.

```sh
gregale bucket backup drill run nightly-reports \
  --endpoint https://s3.example.net --region us-east-1 --destination my-backups \
  --scratch /var/tmp --max-bytes 1073741824 --timeout 20m \
  --out ./restore-drill.json --json
```

The default budget is 1 GiB of payload bytes. The CLI compares the manifest
size with that budget before it downloads any payload. Use `--scratch` to
select a filesystem with room for the full restore, including filesystem
overhead. The default timeout for reading and restoring the backup is 15 minutes.

The report includes the snapshot ID and manifest digest, snapshot age when
selected, objects and bytes restored, and elapsed time through workspace
cleanup. Exceeding the budget, a restore failure, a timeout, or a cleanup
failure returns a nonzero exit code. A passing drill can save a private
receipt to a new path.

Use a separate scheduled Job with a runtime limit long enough for the restore
and cleanup. Run this entrypoint with read-only backup credentials:

```sh
gregale job create reports-restore-drill --image BACKUP_DRILL_IMAGE \
  --schedule '0 7 * * 0' --timezone UTC --timeout 1800 --retries 0 \
  --schedule-policy '{"version":1,"overlap":"skip","start_deadline_seconds":120,"missed_runs":"skip"}' \
  -- /usr/local/bin/backup-drill-entrypoint bucket backup drill run nightly-reports \
  --endpoint https://s3.example.net --region us-east-1 --destination my-backups \
  --max-bytes 1073741824 --timeout 20m --out /tmp/restore-drill.json --json
```

Have the entrypoint upload the successful receipt to a separate results store
and publish its URI, size, and SHA-256 in the [Job artifact manifest](jobs.md#results-and-artifacts).
This keeps the results available outside the drill worker and the backup
destination read-only. Use the JSON report in the Job logs to diagnose
failed drills.

#### Reuse unchanged objects

Add `--incremental` to `bucket backup run` to use the policy's previous
verified backup as a base. Keep the same flag on retries of that run.
For each current object, Gregale asks for full-object SHA-256 metadata
bound to the ETag captured by the run. It reuses the previous payload only
when that checksum matches and a readback of the destination verifies the
payload. If the checksum is missing or composite, the bytes changed, or the
candidate payload fails verification, the run copies the object from the
source. If a payload is lost after the run has already checkpointed its reuse
decision, start a new run with a new run ID.

The receipt reports the objects and bytes copied or reused in the run. Reuse
skips the source download and destination upload, and still reads the existing
destination payload to verify it. Gregale reads the selected object's HTTP
headers and custom metadata before reusing a payload. A metadata-only
change updates the manifest and can reuse the same payload. Tag-only
changes can also reuse the payload. Every manifest lists the complete prefix and references each payload directly. Use a CLI
with incremental backup support to restore it. Preserve payloads referenced by retained manifests when setting
destination lifecycle rules.

Keep backup IDs and manifest digests outside the backup provider and run
periodic restores to verify recovery.

#### Abandon an unfinished scheduled run

If a run has a saved snapshot and can no longer complete, permanently stop
retries for its run ID and release its frozen base from retention protection.
Run this after the backup worker has stopped. The policy must use the
cleanup guard.

```sh
gregale bucket backup abandon nightly-reports --run-id RUN_UUID --confirm \
  --endpoint https://s3.example.net --region us-east-1 --destination my-backups
```

The command records the abandonment in the saved snapshot. Use retention
workers that support abandoned snapshots. The command leaves partially
written objects in place. Future backups can use a new run ID.

#### Preview backup retention

Use read-only destination credentials with list and read access under
`gregale-backups/` to inspect one scheduled policy:

```sh
gregale bucket backup retention review nightly-reports --keep-last 7 --keep-days 30 \
  --endpoint https://s3.example.net --region us-east-1 --destination my-backups --json
```

The preview keeps the newest seven verified backups, all snapshots captured
within the last 30 days, and the backup named by the latest receipt. Omit
`--keep-days` for a count-only policy. The preview lists payloads owned by
older runs and estimates their current stored bytes. It counts a payload as
protected when any retained manifest references it, or when it is reachable
from the frozen base of a resumable incremental run.

A missing manifest, incomplete listing, changing run inventory, or
unverifiable ownership suppresses reclaim candidates. The report shows
observed unverified bytes separately and exits nonzero when the inventory is
incomplete. A full preview is bounded to 4,096 active runs and 512,000
distinct payload proofs. A payload reused by several manifests counts once
when its key, version, size, and checksum agree. Cleanup planning checks all
live references to the selected backup's payload keys and inventories those
keys. A policy that exceeds the active-run or distinct-evidence limit for a
full preview can still plan cleanup for an individual eligible run. The preview uses destination
reads only and estimates payloads visible in the inventory. Versions,
delete markers, and provider retention policies affect the bytes that a
cleanup can reclaim.

#### Resume a large retention scan

To split a scan across invocations, give `bucket backup retention review`
a private state directory and a maximum number of new runs to inspect per batch.
Retired and abandoned run records do not count toward the active-run limit.
The command saves each completed observation locally. With `--state`, run the scan while the backup
policy guard is idle.

```sh
gregale bucket backup retention review nightly-reports --keep-last 7 \
  --state ./retention-state --batch-runs 128 \
  --endpoint https://s3.example.net --region us-east-1 --destination my-backups --json
```

Run the same command to continue after a partial batch or an interruption.
An unfinished scan reports the number of observed and total runs and exits
nonzero. It provides reclaim estimates only after observing all runs and
listing the current payloads. A change to the guard revision, latest receipt,
or run inventory starts fresh observations. Use one trusted state directory
per policy and destination.

Checkpoints require the guarded policy format so that backup writers and
cleanup can invalidate earlier observations. Existing policies can still run
a full scan without `--state`. After migrating a legacy policy through its first
reviewed cleanup, it can use checkpoints too. Pass the same `--state` to
`retention-plan` to reuse a completed scan. Apply rebuilds the inventory from
the destination under its guard before deleting reviewed objects. Versioned
apply records fully reclaimed runs in the policy's cleanup index after
confirming the original manifest version and all payload versions are gone.
Later scans reuse those records. A selected archive or a frozen base still
uses the archived manifest and its retirement receipt.

#### Preview retention in a versioned backup bucket

Use `--versioned` to show which exact payload versions a policy could reclaim
after its expired runs are retired.

```sh
gregale bucket backup retention review nightly-reports --versioned --keep-last 7 \
  --keep-days 30 --endpoint https://s3.example.net --region us-east-1 \
  --destination my-backups --json
```

The report includes each payload's `version_id`. It counts protected versions
across the policy, including those shared by incremental backups and needed by
resumable runs. Older manifests that identify a payload by key protect every
version of that key. Versions without matching ownership evidence are
unverified and contribute zero reclaimable bytes. Delete markers and manifest
metadata are excluded from the payload byte totals.

Missing protected versions, incomplete listings, or a policy change during
the scan suppress reclaimable estimates. The read-only scan needs permission
to list the destination's versions (`s3:ListBucketVersions`) and read pinned
manifests (`s3:GetObjectVersion`), along with read access to policy records.
Use the same `--versioned` flag and a private state directory when resuming
a checkpointed scan. Use a cleanup plan to review the exact changes for one backup.

#### Review cleanup for a versioned backup

Use `--versioned` with `retention-plan` to save a read-only plan for one older
backup. The plan lists the exact manifest and eligible payload versions, their
byte and SHA-256 evidence, and estimated reclaimable payload bytes. The command
prints a separate SHA-256 digest for the saved plan file.

```sh
gregale bucket backup retention plan nightly-reports --versioned \
  --backup-id BACKUP_ID --keep-last 7 --keep-days 30 --out versioned-cleanup.json \
  --endpoint https://s3.example.net --region us-east-1 --destination my-backups
```

The plan protects exact versions referenced by every other live backup, even
those outside retention. A backup used as the frozen base of a resumable run
cannot be selected for retirement. A version shared with a retired backup can
become eligible when its last live reference is selected, provided the retired
owner has a verified archived manifest. Apply the reviewed plan with
`retention-apply --confirm --plan-sha256 PLAN_SHA256`.

#### Qualify a backup provider for exact-version deletes

Run the opt-in probe from a Gregale source checkout against a dedicated,
disposable S3 bucket with versioning enabled. Configure the dedicated probe
variables below. Set `GREGALE_BACKUP_TEST_ACCESS_KEY_ID` and
`GREGALE_BACKUP_TEST_SECRET_ACCESS_KEY` through your credential environment,
with `GREGALE_BACKUP_TEST_SESSION_TOKEN` if the credentials are temporary.

```sh
export GREGALE_BACKUP_TEST_ENDPOINT=https://s3.example.net
export GREGALE_BACKUP_TEST_REGION=us-east-1
export GREGALE_BACKUP_TEST_DESTINATION=disposable-versioned-backups
GREGALE_BACKUP_TEST_VERSION_DELETE=1 \
  go test ./pkg/s3backup -run '^TestLiveBackupVersionDelete$' -count=1 -v
```

The probe creates two versions with identical bytes and a delete marker at
one random key under `gregale-backup-qualification/`. It deletes the first
version by ID and verifies that the second version is readable and the marker
still hides the key. It cleans up the exact version IDs it received. If a
provider omits an ID or leaves unexpected versions behind, the failure names
the probe key for inspection.

Use credentials scoped to that test prefix for object actions
(`s3:PutObject`, `s3:GetObject`, `s3:GetObjectVersion`, `s3:DeleteObject` and
`s3:DeleteObjectVersion`). The bucket actions are `s3:GetBucketVersioning`,
`s3:ListBucketVersions` and `s3:ListBucket`.

#### Qualify the versioned backup lifecycle

From a Gregale source checkout, run the backup lifecycle test against a local
versioned S3 fixture.

```sh
go test ./cmd/gregale -run '^TestBucketBackupVersionedLifecycle$' -count=1 -v
```

The test invokes the Gregale CLI to write one full and two incremental backups,
preview retention, apply two reviewed cleanup plans, and restore the surviving
backups byte for byte. It verifies that a pinned version remains readable
after an overwrite and the first retirement, becomes reclaimable after the
last reference is retired, and leaves the sibling version readable.

The test also applies a reviewed plan to recover the surviving snapshot into
an empty replacement Gregale bucket fixture. It lists the restored keys and
checks each object's size, bytes, and recorded metadata. The lifecycle
rehearses recovery across changes to a reused payload's cache policy,
download filename, custom metadata, and object tags. Another recovery drops
the response to a write of that payload, then resumes from its receipt, preserves an object created
after review, and restores the remaining object. The
`backup lifecycle report` log line contains JSON with backup receipts, exact
version deletion outcomes, restore digests, and the final test status. It
also records the snapshot age, elapsed time, verified bytes, object digests,
and per-attempt results for each replacement recovery.

To use a real S3 destination, set the same dedicated endpoint, bucket, region,
and credential variables as the provider probe above. Use a dedicated
disposable bucket with versioning enabled. The Gregale source and replacement
buckets remain local fixtures.

```sh
GREGALE_BACKUP_TEST_LIFECYCLE=1 \
  go test ./cmd/gregale -run '^TestLiveBucketBackupVersionedLifecycle$' -count=1 -v
```

The live test writes a unique policy and three backup namespaces under
`gregale-backups/`. Use credentials scoped to that test prefix with the
bucket and object permissions described above. The test verifies that
its namespaces are empty before writing, deletes exact test versions at
teardown, and reports any remaining version or delete marker for inspection.

#### Rehearse recovery on a staging placement

Use two distinct private, versioned Gregale buckets dedicated to staging and a
disposable versioned offsite bucket. The source placement needs signed PUT
and verified GET SHA-256. The replacement needs conditional multipart
uploads. Both buckets need stored header, metadata, and tag verification.
Give the staging credential read and write access to the two buckets,
including version listing, exact-version deletion, and multipart abort.
Configure the offsite bucket with the dedicated credentials above.

Set the staging token through the credential environment as
`GREGALE_BACKUP_REHEARSAL_TOKEN`. Set the remaining rehearsal variables,
using the release or commit identifier deployed to staging for the build.

```sh
export GREGALE_BACKUP_REHEARSAL_API_URL=https://gregale.staging.example.net
export GREGALE_BACKUP_REHEARSAL_BUILD=release-commit
export GREGALE_BACKUP_REHEARSAL_SOURCE_APP=rehearsal-source
export GREGALE_BACKUP_REHEARSAL_SOURCE_BUCKET=SOURCE_BUCKET_UUID
export GREGALE_BACKUP_REHEARSAL_REPLACEMENT_APP=rehearsal-replacement
export GREGALE_BACKUP_REHEARSAL_REPLACEMENT_BUCKET=REPLACEMENT_BUCKET_UUID
GREGALE_BACKUP_REHEARSAL=1 \
  go test ./cmd/gregale -run '^TestLiveBucketBackupStagingRehearsal$' -count=1 -timeout=16m -v
```

The rehearsal creates a unique prefix in each Gregale bucket and scoped
namespaces in offsite storage. It runs full and incremental backups,
checks payload reuse after a tag-only change, and applies a reviewed
recovery plan against the real API. A test transport lowers the CLI's
single-PUT cutoff for the replacement bucket so a small payload exercises
multipart recovery. The same transport discards one successful signed PUT
response. Resume must reconcile its receipt and preserve a competing
object written after review. The rehearsal checks stored bytes, gzip
decoding, HTTP headers, custom metadata, and tags.

The `backup staging rehearsal report` log line records the build, regions,
payload reuse, verified bytes and SHA-256, restore time, and cleanup outcome.
Use a passing report with verified cleanup for placement qualification.
Cleanup aborts rehearsal multipart sessions and removes exact object versions
within the run's namespaces.

#### Apply a reviewed backup cleanup plan

Select one backup outside retention. Plan creation uses destination reads and
writes a private local file. Review the policy, destination, manifest, and
payload identities, then use the printed SHA-256 to confirm the plan.

```sh
gregale bucket backup retention plan nightly-reports --backup-id BACKUP_ID \
  --keep-last 7 --keep-days 30 --out cleanup.json \
  --endpoint https://s3.example.net --region us-east-1 --destination my-backups
gregale bucket backup retention apply cleanup.json --confirm --plan-sha256 PLAN_SHA256
```

Apply needs permission to read bucket versioning and to read, list, write,
and delete the policy's backup records and payloads. It checks conditional
behavior on a temporary object. An unused plan expires an hour after it is issued.

For a versioned plan, apply probes exact-version deletion on a unique
temporary key before acquiring the policy guard. It rebuilds the inventory
under the guard, verifies an immutable manifest archive, and records that
archive's version before deleting the original. Each payload deletion
writes a request for the exact key and version ID before sending the delete.
Apply verifies absence with exact-version reads and inventory. Object Lock
and permission denials stop cleanup. Qualify the provider on a disposable
bucket before applying plans to backup data.

Versioned apply needs `s3:ListBucketVersions`, `s3:GetObjectVersion`, and
`s3:DeleteObjectVersion` in addition to the policy's ordinary record
permissions. The temporary probe also uses `s3:DeleteObject` to create
its delete marker.
If the inventory changes before apply, review a fresh plan.

Backup writers and cleanup share a destination guard. For an existing legacy
policy, pause and drain older backup workers before the first apply and pass
`--confirm-legacy-writers-stopped`. Once migrated, the policy uses the guarded
format. Apply archives the verified manifest under the policy before removing
the live manifest and unreferenced payloads. The archive keeps the ownership
evidence used by future previews and by resumable backup runs. Cleanup
preserves shared payloads referenced by any backup whose manifest is still live,
including a backup whose cleanup stopped after archiving its manifest.

Apply journals confirmed deletion outcomes. If cleanup stops partway through a
batch, the result includes the confirmed deletions from that batch. With
`--json`, cleanup writes the result to stdout and the error to stderr.
Retry an interrupted apply with the same file and SHA-256 to reconcile results
and recheck references.

For a large policy, pass `--state DIRECTORY` on the first and subsequent applies.
Apply uses verified manifest pages from this private cache during inventory and
archive verification. It reads current receipts and manifest roots and reuses a
page only when the destination still lists its exact version or ETag and its
bytes match the root SHA-256. Apply can continue with verified provider reads
if a cache entry cannot be saved.
If the reviewed plan expires before cleanup starts, use the same directory
with a freshly reviewed plan.
If a versioned manifest was removed before its retirement receipt was
published, apply verifies the journaled archive and finishes the receipt
during resume. A
crashed guard owner leaves its guard in place. Confirm that the original
worker and its requests have stopped, then release only the reported owner:

```sh
gregale bucket backup guard clear nightly-reports --owner GUARD_OWNER \
  --confirm-stopped --endpoint https://s3.example.net --region us-east-1 \
  --destination my-backups
```

## Upload and download files

From the CLI:

```sh
gregale bucket upload my-api BUCKET_ID reports/2026-10.pdf ./report.pdf --content-type application/pdf
gregale bucket download my-api BUCKET_ID reports/2026-10.pdf ./report.pdf
```

Large files upload in parts automatically. Add `--parallel 4` to send up to
four parts concurrently. Multipart uploads default to one worker and use
temporary disk space for one part per active worker. To continue an interrupted
upload, rerun it with `--resume UPLOAD_ID` and optionally choose a parallelism
level. The CLI sends only unconfirmed parts. `download` replaces an existing
file only with `--force`, and only after
the whole object has arrived. `--if-none-match '*'` creates the object only if
the key is free, and `--if-match '"ETAG"'` replaces it only if it is unchanged.

Buckets that advertise `conditional_multipart` also support both guards for
multipart uploads. The condition is checked when the object is committed.
Resume with `--resume UPLOAD_ID` to reuse the saved condition. If you repeat
the flag, pass the original value. If completion rejects the condition,
review the destination before starting a new upload.

Use `--checksum sha256` for files large enough for multipart upload on buckets
that advertise `multipart_checksum_sha256`.

```sh
gregale bucket upload my-api BUCKET_ID exports/data ./data --parallel 4 --checksum sha256
```

The CLI verifies each part and the completed object's composite checksum.
Resume with `--resume UPLOAD_ID` to reuse the saved checksum mode. If an
acknowledgment was lost, the CLI can reuse a stored part when its number,
size, and SHA-256 match the checkpoint. A checksum mismatch stops the upload
for inspection.

During a multipart upload, the CLI retries temporary signed URL capacity
limits and parts the gateway explicitly throttled before writing. A throttled
part can get up to two retries with fresh signed URLs, while respecting the
server's `Retry-After` and the upload deadline. If a checksum-protected PUT
loses its response, the CLI looks up that part and continues when storage
confirms the expected size and checksum. An unconfirmed outcome leaves the
upload pending for `--resume`.

### Signed URLs

To let a browser or another service move one object without credentials, ask
for a signed URL:

```http
POST /v1/apps/{app}/buckets/{bucket-id}/signed-url

{"method": "PUT", "key": "avatars/42.png", "size_bytes": 18231, "content_type": "image/png", "expires_in": 300}
```

From the CLI:

```sh
gregale bucket sign my-api BUCKET_ID v1/stream/segment.gz --expires 15m
gregale bucket sign my-api BUCKET_ID avatars/42.png --method PUT --size-bytes 18231 --content-type image/png
```

It prints the URL, its headers and a `curl` command to send it with; `--json`
prints the API response.

The response holds a `url`, a `method` and `headers`. Send the request with
exactly those headers and a body of exactly `size_bytes`. Use a plain HTTP
client, never one that adds your Gregale credentials. For a download, request
`{"method": "GET", "key": "avatars/42.png"}`.

- URLs last five minutes by default and at most fifteen.
- A PUT URL writes once: a retry of the same URL after success returns the
  saved result instead of writing again. A second PUT with a different size or
  content gets `409 OperationAborted`; request a new URL to write again.
- Each URL reserves storage when it is issued, so do not retry the issuing call
  automatically.
- Revoking the API key or its bucket grant stops URLs that have not been used.

If the dashboard loses the response to a signed PUT, it checks that upload's
receipt. For an unconfirmed upload, reopen **Upload files** in the same tab
and choose **Check status** for the object key. The receipt ID survives a page
reload, so you can check it without selecting the file again. A completed
receipt confirms that upload attempt committed.

The upload dialog shows the remaining bytes under the tighter bucket, account
or organization limit after reservations. Use **Unfinished uploads** in the
dialog to review or abort open uploads for that bucket. When accounting is
stale, the dialog says the estimate is unavailable.

API clients can read the same estimate with
`GET /v1/apps/{app}/buckets/{bucket-id}/upload-capacity`. The estimate is
read-only. Upload admission checks the current quota when it issues a signed
PUT URL or opens a multipart session. Quota errors include `limit_kind`
alongside the existing `limit` and `observed` values.

For files above the single-request limit, create a multipart upload with
`POST .../buckets/{bucket-id}/multipart-uploads`, sign each part with
`POST .../multipart-uploads/{upload-id}/parts/{part}/signed-url`, then complete
it with the parts' ETags in order. Uploads expire after 24 hours.

The dashboard sends up to two parts at a time and shows progress in confirmed
bytes. If a part response is lost, it checks storage for that part before
sending it again. If storage asks it to slow down, the dashboard waits before
sending more requests.

**Pause** lets parts already in flight settle. The session keeps its confirmed
parts, reserved capacity, and original overwrite condition. Select **Resume**
to continue. After a reload, select the same file, object key, and upload
settings in the same tab to continue. **Cancel upload** waits for active parts
to settle, then requests an abort. The dashboard checks the session when it
needs to verify cleanup or when completion is already underway.

Buckets advertising `multipart_checksum_sha256` use SHA-256 for new dashboard
multipart uploads. API clients can opt in with `checksum_algorithm: SHA256` at
creation. Send each part's base64 `checksum_sha256` when signing and send the
returned `x-amz-checksum-sha256` header verbatim with the PUT. A listed part's
checksum applies to its listed ETag. On resume the dashboard compares it with
the local file, and completion requires every part number, ETag, size and
checksum to agree with the provider. The dashboard checks the completed
object's composite checksum against the saved part manifest after completion
or recovery. The upload keeps its checksum mode when resumed. If a part cannot
be verified, check or cancel the unfinished session.

Buckets advertising `signed_put_checksum_sha256` also verify dashboard uploads
that fit in one PUT. To opt in through the API, pass the full file's base64
`checksum_sha256` when signing. The gateway verifies the request body before
contacting the provider. A completed write receipt includes the provider-verified
checksum for that exact upload ID, even after the key is overwritten. When a
provider acknowledgment is lost, recovery checks the receipt against provider
evidence before settling it.

For buckets advertising `verified_download_sha256`, the dashboard offers
**Verify download** for current files with a strong ETag and for immutable
versions. It checks the selected revision, file size and full-object SHA-256
before saving the file. Browsers with a file save picker can stage the download
on disk. Other browsers can verify files up to 64 MiB in memory.

To use it from code, request a signed GET with `checksum_mode: "ENABLED"` and
either the current object's exact `if_match` ETag or the immutable `version_id`.
Send the returned signed headers. Confirm the returned ETag or public version
ID and compare the streamed bytes with `x-amz-checksum-sha256`. A changed ETag
returns HTTP 412. The transfer requires the original bytes and a complete
response with no content encoding.

On backends advertising `verified_multipart_download_sha256`, the dashboard
also verifies objects with composite SHA-256 and a provider part manifest.
API clients can request the same proof with `verify_multipart: true` alongside
`checksum_mode: "ENABLED"`. When `multipart_checksum` is returned, require
the GET's composite SHA-256 to match it, hash the streamed bytes using
the ordered part sizes, and verify each part and the recomputed composite
before saving. This uses one data GET. The signing API meters each provider
metadata page. Inherited branch files can still use the full-object flow.

Use `--parallel` to download and verify parts of the current object on
Gregale-owned storage with verified multipart downloads enabled.

```sh
gregale bucket download my-api BUCKET_ID exports/data ./data --parallel 4
```

The object needs a retained composite SHA-256 multipart layout. Choose 1 to
16 concurrent parts. Each part uses its own signed URL and request budget.
A verified download plan gives the CLI the object's ETag, size and checksum
layout in one response. The CLI requests signed URLs for free download workers
and groups nearby completions into one request. Workers can start new parts
while earlier parts are still streaming. Signing these URLs requires no
additional provider metadata lookups. When fewer URL slots are free, the API
returns the parts it could sign in request order. If every URL slot is
occupied, the signing API returns a conflict with a `Retry-After` header. The
CLI retries with a short backoff for about a minute while it waits for a slot.
Each planned part URL admits one stream. Finishing or disconnecting frees its
bucket URL slot. On backends with verified range downloads enabled, the CLI
reuses bytes received during the current run and requests a fresh URL for the
unread bytes of the part. The CLI checks the full part's SHA-256 before accepting it.
When the control connection loses a signing response, the CLI can recover the
original batch as long as all its URLs are unclaimed and unexpired. Recovery
uses the same authorization charges and URL slots. When a download is
canceled or fails, the CLI asks Gregale to release unused URLs in outstanding
batches. Claimed streams release their slots through the gateway.
The CLI retries a part up to twice if its transfer is interrupted and
publishes the file after every part verifies. Use `--force` to replace an
existing destination.

Add `--resume` to keep verified parts across CLI restarts.

```sh
gregale bucket download my-api BUCKET_ID exports/data ./data --parallel 4 --resume
```

After an interruption, rerun the command for the same source and destination.
After checking the saved ETag and multipart layout, the CLI starts downloading
missing parts while it rehashes saved parts on disk. It queues damaged parts as
it finds them and verifies all parts before publishing. On backends with
verified range downloads enabled, the CLI also saves progress every 64 MiB
within a part. After a restart it rehashes that saved prefix, then requests the
remaining bytes. A damaged prefix restarts that part. A changed object stops
the resume. The CLI keeps partial data and progress in a private
`.gregale-download-*` directory beside the destination and removes it after
publication. To discard a saved download, remove the checkpoint directory
reported by the command after the transfer has stopped.

On S3 backends that support immutable versions and verified multipart downloads,
include the public version ID to resume the same revision after an overwrite.

```sh
gregale bucket download my-api BUCKET_ID exports/data ./data --version-id VERSION_ID --parallel 4 --resume
```

The CLI accepts parts only from that revision and stops if the selected version
has been removed. Each part's bytes are verified against the version's saved
SHA-256 manifest.

Backends advertising `resumable_verified_downloads` support same-tab retries
for verified multipart downloads using the browser file save picker. On a
disconnected or truncated transfer, the dashboard keeps the verified prefix
and requests a fresh signed URL. It allows two retries per download. If no part
verified, it requests a new full GET.

To retry from a completed part boundary, supply
`resume_range: {"offset": ..., "size_bytes": ...}` with the same exact ETag
or version ID, `checksum_mode: "ENABLED"`, and `verify_multipart: true`.
The offset is the start of the next part, and the size is the total object
size. Send the signed `Range` header and require a matching HTTP 206 and
`Content-Range`. Compare the returned part manifest with the original one,
and use it to verify the remaining bytes and final composite SHA-256.

In Files, **Keep progress on this device** saves completed SHA-256 multipart
parts in browser-private storage on browsers with a file save picker and Web
Locks support. **Saved downloads** offers **Resume** and **Discard** after
closing or reloading the tab. The dashboard scopes progress to the signed-in
account, bucket, and exact ETag or version. Resume rehashes the saved parts,
requests a fresh signed URL, and saves the destination only after composite
verification. It clears the saved parts after a successful export. Clearing
the site's browser data or browser storage eviction can remove saved progress.

Clients can bind an upload to a file by supplying a lowercase 64-character
`resume_fingerprint` when creating the session. Send the same fingerprint on
each retry and verify the response before reusing any parts. A mismatch,
including a fingerprint supplied for an older unbound session, returns
`409 object_multipart_resume_mismatch`. Use the original file to resume a
bound session. To replace the file or start over from an unbound session,
abort the unfinished upload first.

Dashboard uploads use a create-only condition for a new key. Replacing an
existing object requires confirming its current ETag. If another writer changes
that ETag before the upload commits, Gregale asks you to review the current
object before trying again.

For multipart uploads, check the bucket catalog for `conditional_multipart`.
On an enrolled bucket, set `if_none_match` to `*` at initiation to create a new
key, or set `if_match` to the current object's quoted ETag to replace it.
Gregale binds the condition to the session and applies it on every completion
attempt. It rejects changes to the condition when resuming. A failed condition
returns `412`, a competing provider write can return `409`, and a deleted
replacement target can return `404`. Review the current object before starting
a new guarded upload.

### Uploads from your users

An upload route accepts uploads on your app's own hostname and writes them
straight to a bucket, without waking your app:

```http
POST /v1/apps/{app}/upload-routes

{"name": "avatar", "bucket_id": "…", "key_prefix": "avatars", "max_bytes": 5242880, "allowed_content_types": ["image/*"]}
```

Clients then `POST /uploads/avatar` on your app's hostname with an API key that
has `storage:write`. The route itself authorizes writes to its bucket, so the key
needs no bucket grant; each key's uploads land under its own key ID below the
route's prefix. Send an `Idempotency-Key` header so retries cannot store a
file twice; `GET /uploads/avatar/receipts/{id}` reports an upload's status.
Organization-bound keys must match the app's organization, and project-limited
keys can upload and read receipts only for apps in their allowed projects.
Each request is one PUT and must fit the configured single-upload limit,
including when the route's stored byte policy is larger.

Active content (HTML, SVG, XML, XSL and JavaScript types) is accepted only when
the route lists the exact type: an empty list or a wildcard such as `image/*`
never admits it, so `image/*` does not admit `image/svg+xml`. A route on a
public bucket mount cannot list an active type at all, and such uploads are
refused with `415`, because the file would be served on your app's hostname.

Objects read through `s3.gregale.dev` never run as pages there, because every
customer shares that host. Every response carries
`X-Content-Type-Options: nosniff`, and an object without a type is served as
`application/octet-stream`. An active type keeps its `Content-Type` but is
served as an attachment (keeping a stored filename) with a sandboxing
`Content-Security-Policy`. To host pages, serve a public bucket on your app's own
hostname.

A presigned `GET` or `HEAD`, including one pinned to a `versionId`, may set the
download name with a signed `response-content-disposition` of `attachment` or
`inline` (for example `attachment; filename="Q4 report.txt"`). An active type
is still served as an attachment, keeping that name. Any other value answers
`400 InvalidArgument`. The other `response-*` overrides, such as
`response-content-type`, answer `501 NotImplemented`. Gregale-issued URL
capabilities take no extra query parameters.

## Use an S3 SDK

Each bucket can have S3 credentials that work with standard S3 tools:

- endpoint: `https://s3.gregale.dev`
- region: `us-east-1`
- path-style addressing: `https://s3.gregale.dev/{bucket}/{key}`
- Signature Version 4 only

Presigned PUT URLs from S3 SDKs can carry object metadata, tags and checksums in
their signed query parameters. Gregale preserves that metadata and validates
the checksum before writing; conflicting or duplicate values are rejected.

Create credentials for one bucket with
`POST /v1/apps/{app}/buckets/{bucket-id}/s3-credentials` and a body such as
`{"label": "laptop", "permission": "read_write"}`. The secret is shown once.
List credentials with `GET` on the same path and revoke one with
`DELETE .../s3-credentials/{credential-id}`; revocation takes effect on the next
request.

AWS CLI:

```sh
aws configure set profile.gregale.region us-east-1
aws configure set profile.gregale.s3.addressing_style path
aws --profile gregale --endpoint-url https://s3.gregale.dev s3 ls s3://assets/
```

Python (boto3). Set `signature_version` explicitly, or presigned URLs fail with
`403 SignatureDoesNotMatch`:

```python
import boto3
from botocore.config import Config

s3 = boto3.client(
    "s3",
    endpoint_url="https://s3.gregale.dev",
    region_name="us-east-1",
    config=Config(signature_version="s3v4", s3={"addressing_style": "path"}),
)
s3.upload_file("report.pdf", "assets", "reports/2026-10.pdf")
```

JavaScript (AWS SDK v3):

```js
import { S3Client, PutObjectCommand } from "@aws-sdk/client-s3";

const s3 = new S3Client({
  endpoint: "https://s3.gregale.dev",
  region: "us-east-1",
  forcePathStyle: true,
  // Required for presigned URLs that browsers upload to (see below).
  requestChecksumCalculation: "WHEN_REQUIRED",
  responseChecksumValidation: "WHEN_REQUIRED",
});
await s3.send(new PutObjectCommand({ Bucket: "assets", Key: "hello.txt", Body: "hello" }));
```

Two settings matter with AWS SDK v3 (and boto3 1.36 or later):

- `forcePathStyle: true`. Without it the SDK sends requests to
  `assets.s3.gregale.dev`, which does not exist.
- `requestChecksumCalculation: "WHEN_REQUIRED"` (boto3:
  `Config(request_checksum_calculation="when_required")`). Newer SDKs sign a
  CRC32 checksum into every presigned PUT and upload-part URL. When you
  presign before you have the file, that is the checksum of an empty body.
  Gregale validates signed checksums, so the browser's upload of the real
  file is then refused. Direct SDK uploads work either way.

What the endpoint does not support:

- A single request or upload part can be at most 64 MiB; larger objects need a
  multipart upload. SDK upload helpers such as `upload_file` do this for you.
- Creating or deleting buckets, ACLs and SigV4A requests return `NotImplemented`.
  Manage buckets with the CLI or API. An upload that sends `x-amz-acl: private`
  or `bucket-owner-full-control`, as many upload libraries do by default, is
  accepted: objects are always private to the bucket's credentials.
- Browser form uploads (presigned POST) are not supported; use a signed PUT URL.
- Keys containing `/./` or `/../` segments cannot be used.

The endpoint runs a few of an account's uploads and upload parts at a time.
Others wait up to 15 seconds for a turn, then answer `503 SlowDown`. S3
transfer managers send several parts at once (the AWS CLI and boto3 send 10),
so set yours to 4: `aws configure set default.s3.max_concurrent_requests 4`,
`TransferConfig(max_concurrency=4)` in boto3, or `queueSize: 4` (the default)
for `Upload` in `@aws-sdk/lib-storage`.

## Give your app access

`gregale add bucket` binds the bucket to your app. Your app then receives six
environment secrets: `<PREFIX>_ENDPOINT`, `_REGION`, `_BUCKET`,
`_ACCESS_KEY_ID`, `_SECRET_ACCESS_KEY` and `_ADDRESSING_STYLE`. The prefix
defaults to `GREGALE_S3_` and the bucket name in capitals, such as
`GREGALE_S3_ASSETS`; set another with `--prefix`. Pass them to your
S3 SDK. The credentials are sealed: they are never printed or returned by the
API. These six values, like a managed PostgreSQL `DATABASE_URL`, do not count
toward your plan's per-app secret limit, which covers only the secrets you set.

To keep the binding next to your code, declare it in `gregale.yaml`:

```yaml
buckets:
  - bucket: assets
    scope: production
    permission: read_write
    prefix: GREGALE_S3_ASSETS
```

`gregale deploy` creates or reuses the binding. It creates the bucket only when
the entry says `create: true` (or `create: {region: …}`) and no bucket with that
name exists; otherwise create it first with `gregale add bucket`. A deploy never
changes or deletes an existing bucket. To run your app when files land in the
bucket, add `triggers` to the same entry ([run code on upload](#run-code-on-upload)).
Rotate or revoke a binding's key with:

```sh
gregale app binding object-storage list my-api assets
gregale app binding object-storage rotate my-api assets BINDING_ID --wait
gregale app binding object-storage revoke my-api assets BINDING_ID
```

Rotation keeps the secret names; running instances move to the new key before
the old one is retired. Your app must be allowed to reach `s3.gregale.dev` under
its egress rules. See [object storage from compute workloads](object-storage-compute.md)
for SDK helpers.

### Limit a binding to part of a bucket

A binding can be limited to object keys under one prefix. Give each service
only the keys it needs, with its own secret-name prefix:

```yaml
buckets:
  - bucket: segments
    app: store
    permission: write
    key_prefix: v1/L0/
    prefix: GREGALE_S3_L0
  - bucket: segments
    app: query
    permission: read
    key_prefix: v1/
  - bucket: segments
    app: compactor
    permission: read_write
    key_prefix: v1/
```

Or `gregale add bucket segments --app store --permission write --key-prefix v1/L0/ --prefix GREGALE_S3_L0`.

- The prefix is literal and ends with `/`: `v1/L0/` matches `v1/L0/a.gz` but
  not `v1/L0x/a.gz`, and `tenant1` is refused so it cannot reach `tenant10/`.
  Patterns such as `v1/*/L0/` are refused.
- Object reads, writes, deletes and multipart uploads work only on keys under
  it. A copy's source must be in the same bucket and under it too.
- Listings must pass a `prefix` under it. `DeleteObjects` fails with 403 if any
  key is outside it, and then deletes nothing.
- Bucket-wide requests (versioning, lifecycle, notifications, encryption,
  Object Lock, listing every bucket) are refused.
- The key keeps its prefix through rotation and environment clones.
- Until key-scoped bindings are released to your account, a binding with
  `key_prefix` is refused with `403 object_storage_key_scopes_unavailable`.

### Keyless bindings (preview)

A keyless binding gives your app the same bucket, permission and key prefix
without a stored key. Your app trades its workload identity for a credential
that lasts 30 minutes, and only in the environment the binding was created in.
A leaked credential stops working within 30 minutes, and right away when you
revoke the binding or the instance stops.

```sh
gregale add bucket assets --app my-api --keyless
```

```yaml
buckets:
  - bucket: assets
    permission: read_write
    keyless: true
```

Your app receives `<PREFIX>_ENDPOINT`, `_REGION`, `_BUCKET`,
`_ADDRESSING_STYLE` and `_CREDENTIALS_URI`. The two key variables are not set.
The first keyless binding in an environment also sets
`AWS_CONTAINER_CREDENTIALS_FULL_URI`, `AWS_ENDPOINT_URL_S3` and `AWS_REGION`,
so a default AWS SDK client works with no settings beyond path-style
addressing:

```js
import { S3Client, PutObjectCommand } from "@aws-sdk/client-s3";

const s3 = new S3Client({ forcePathStyle: true });
await s3.send(new PutObjectCommand({ Bucket: process.env.GREGALE_S3_ASSETS_BUCKET, Key: "hello.txt", Body: "hi" }));
```

```python
import boto3, os
from botocore.config import Config

s3 = boto3.client("s3", config=Config(s3={"addressing_style": "path"}))
s3.put_object(Bucket=os.environ["GREGALE_S3_ASSETS_BUCKET"], Key="hello.txt", Body=b"hi")
```

The SDK reads credentials from the local endpoint and refreshes them before they
expire. If your app already sets any of those AWS variables (or
`AWS_DEFAULT_REGION`), the binding leaves them alone and `aws_sdk_defaults` is
false. In that case, point one client at `<PREFIX>_CREDENTIALS_URI` as its
container credentials URL and at `<PREFIX>_ENDPOINT`. With two keyless
bindings, the defaults belong to the first; name the bucket on the second's
`_CREDENTIALS_URI`, which already carries `?bucket=`.

- To switch an existing binding, run
  `gregale app binding object-storage convert my-api assets BINDING_ID --wait`.
  Instances roll onto the new variables, and the old key stops when the
  refresh finishes. To go back, bind again without `--keyless`.
- To find the bindings that still hold a stored key, run
  `gregale app binding object-storage audit` (every app you can see) or
  `gregale app binding object-storage audit my-api`. To switch all of one
  app's, run `gregale app binding object-storage convert my-api --all --wait`:
  it asks once (or pass `--yes`), switches each binding, keeps going past a
  refusal and exits 1 if any binding did not finish.
- A keyless binding has no key to rotate: `rotate` answers
  `409 object_storage_binding_keyless`.
- In one environment, an app cannot hold keyless bindings on two buckets with
  the same name (its own and a borrowed one):
  `409 object_storage_keyless_bucket_name_taken`.
- Code running outside Gregale cannot use a keyless binding; keep a keyed
  binding or an API key for it.
- An environment clone copies a keyless binding as keyless, with the AWS SDK
  defaults when the source binding set them.
- If gregale.yaml declares the bucket, set `keyless: true` on its entry after
  switching, or the next deploy refuses the mismatch.
- Until keyless bindings are released to your account, `keyless` is refused
  with `403 object_storage_keyless_unavailable`.

## API keys and bucket grants

Bucket management needs an API key with the `storage:manage` scope. Reading and
writing objects need `storage:read` and `storage:write`, and a key without the
`admin` scope also needs a grant on each bucket it uses. Bucket grants are in
preview: until they are released to your account, use an `admin` key, S3
credentials or an app binding.

```http
PUT /v1/apps/{app}/buckets/{bucket-id}/access-grants/{key-id}

{"permission": "read"}
```

`permission` is `read`, `write` or `read_write`. `storage:manage` alone does not
read or write objects.

## Versioning (preview)

Versioning is in preview, and Gregale's storage region does not support it yet.

With versioning on, overwriting or deleting an object keeps the previous
version, and you can read or restore it:

```sh
gregale bucket versioning enable my-api BUCKET_ID
gregale bucket versioning status my-api BUCKET_ID
gregale bucket download my-api BUCKET_ID notes.txt ./old.txt --version-id VERSION_ID
```

Turning versioning on takes at least fifteen minutes; writes to the bucket pause
until it is ready. Suspending it keeps the versions you have. Retained versions
count toward your stored bytes. S3 SDKs can also list versions
(`ListObjectVersions`) and read or delete a specific version.

### Create a versioned bucket

In a region with versioned storage, create the bucket versioned instead:

```sh
gregale add bucket media --app my-api --versioning
```

(API: `"versioning": true` on `POST /v1/apps/{app}/buckets`.) The bucket is
versioned before it is ready, so there is no fifteen-minute wait and no pause.
Its versioning is permanent: suspending it answers `409
object_storage_versioning_permanent`. A bucket created with `--object-lock`
in such a region is placed on versioned storage too.

In a region without versioned storage, the create answers `409
object_storage_versioning_unavailable` and no bucket is made. An existing
bucket stays where it is; to version its data, create a versioned bucket and
copy the objects into it.

## Lifecycle rules (preview)

Lifecycle rules are in preview.

Lifecycle rules delete objects for you: current objects after a number of days
or on a date, older versions, expired delete markers, and abandoned multipart
uploads. Rules can filter by prefix and tags.

In **Settings → Cleanup rules**, choose **Preview cleanup** while editing rules
that expire current objects or older versions, clear expired delete markers, or
abort unfinished multipart uploads. For object and marker rules, Gregale checks
up to 50 version listing entries and reports current matches and the effect of
versioning.
For older versions, it reports the matching rule, version timestamp, size,
and when the version became noncurrent. Active retention and holds appear
as **Protected**. Incomplete history or unavailable protection information
appears as **Couldn’t verify**. For delete markers, the report shows the
marker timestamp, matching rule, and whether it is eligible, older versions
remain, or the history could not be verified. A marker is eligible only when
it is the sole entry for its key.
For multipart abort rules, Gregale checks up to 32 active uploads in the bucket
and shows each match's start time, rule, and tracked part reservations. An upload
with an active session lease, undrained signed part URL, or pending part write
appears as **Busy**. Cleanup releases tracked
part reservations once it verifies the abort.
**Estimated space reclaimed** shows how many stored bytes eligible older
versions could release, with totals by cleanup rule. It also shows tracked
part reservations for uploads eligible to abort. Protected or unverified
versions and busy uploads stay outside the estimate. A retained version still
takes up space when a delete marker hides it. A partial preview limits the
results and estimates to the entries checked.
The control API accepts the same draft rules at
`POST /v1/apps/{slug}/buckets/{bucket}/lifecycle/preview`.
Preview leaves the bucket and its saved rules unchanged. Cleanup checks
eligibility again when it runs.

Open **Cleanup history** in the same settings panel to review recent runs by
rule revision. A scan can finish while object deletions or multipart aborts are
still pending. History shows permanent deletions, delete markers created and
removed, and deletions deferred by Object Lock. **Exact versions verified
absent** counts completed version or marker removals backed by an explicit
absence check. Older receipts can record a version removal without its type.
Capacity reconciliation updates stored object and version usage.
History also reports verified multipart aborts and tracked part reservation bytes
released during verification. Runs with missing release records show the total
as unavailable. The control API lists runs at
`GET /v1/apps/{slug}/buckets/{bucket}/lifecycle/scans`.

Choose **View affected objects** on a run to inspect its recorded object and
version deletions. Filter by literal key prefix or outcome to find pending,
completed, deferred, or unsuccessful attempts. Each receipt shows its key,
matching rule, and targeted version when available. **Verified** marks an exact
version absence check. The paginated control API is
`GET /v1/apps/{slug}/buckets/{bucket}/lifecycle/scans/{scan}/deletions` and
requires lifecycle management access plus both bucket read and write grants.

New Object Lock deferrals record the protection Gregale observed and when it
checked the version. Fixed retention includes the retain-until date. Cleanup
rechecks the version on a later scan. Older receipts show **Deferred by Object
Lock** when the original protection reason is unavailable.

```sh
gregale bucket lifecycle set my-api BUCKET_ID lifecycle.json
gregale bucket lifecycle get my-api BUCKET_ID
```

```json
{"rules": [
  {"id": "temporary", "status": "Enabled", "filter": {"prefix": "tmp/"},
   "expiration": {"days": 30}, "abort_incomplete_multipart_days": 7},
  {"id": "old-versions", "status": "Enabled", "filter": {},
   "noncurrent_version_expiration": {"noncurrent_days": 90}}
]}
```

`expiration.days` removes current objects that many days after upload, and
`noncurrent_version_expiration.noncurrent_days` removes older versions once
they have been noncurrent that long.

Rules are checked hourly. Storage-class transitions are not supported. S3 SDKs
can use `PutBucketLifecycleConfiguration` instead.
On GCS, older-version age starts when the generation becomes noncurrent.
Older-version rules continue to apply after the last live object is deleted.
Current-object age starts when the upload completes; changing tags does not
restart its expiration clock.

## Object Lock, retention and legal holds (preview)

Object Lock is in preview, and Gregale's storage region does not support it yet.

Where your region's storage supports it, Object Lock keeps chosen object versions
from being deleted or overwritten:

- **Retention** protects a version until a date, in `GOVERNANCE` or
  `COMPLIANCE` mode. Active retention cannot be shortened or cleared, and
  `COMPLIANCE` cannot be changed to `GOVERNANCE`.
- **A legal hold** protects a version until you turn it off.

Object Lock is included on paid plans, and retention is capped by plan:

| Plan | Longest retention | Legal holds |
|---|---|---|
| Free | Not included | Not included |
| Hobby | 90 days | Yes |
| Pro | 1 year (366 days) | Yes |
| Scale | 7 years (2,557 days) | Yes |

The cap applies to retention dates, event-hold durations and bucket default
retention, in both modes, measured from the time of the request. A longer one
is refused with `403 object_lock_plan_limit` (S3 SDKs: `AccessDenied`), naming
the limit and the days you asked for. Clearing a default and releasing a hold
always work. Retention set before these caps is kept as it was.

`GET /v1/apps/{app}/buckets/{bucket-id}/object-lock-capabilities` shows what
your bucket supports. Enabling Object Lock on a bucket is permanent, and the
bucket then keeps every object version.

Some storage accepts Object Lock only when a bucket is created.
Choose it then with `gregale add bucket NAME --app APP --object-lock` (API:
`"object_lock": true`). Enabling it later on a bucket created without it is
refused with `409 object_lock_requires_new_bucket` (S3 SDKs:
`InvalidBucketState`); create a new bucket with Object Lock and move the
objects there.

Each change takes an operation ID you choose, which makes retries safe:

```sh
gregale bucket protection legal-hold my-api BUCKET_ID notes.txt VERSION_ID ON OPERATION_ID
gregale bucket protection retention my-api BUCKET_ID notes.txt VERSION_ID GOVERNANCE 2027-01-01T00:00:00Z OPERATION_ID
```

A bucket or account holding protected versions cannot be deleted until the
protection ends. Run `gregale bucket object-lock set --help` for the bucket
defaults. (Object Lock is in preview, so the public CLI reference does not
list its commands.)

## Encryption

Objects are encrypted at rest by the storage provider. Bucket encryption
settings are in preview. Where they are released to your account, you can also
choose a bucket default (`gregale bucket encryption set AES256 my-api BUCKET_ID`)
or your own enrolled keys. Run `gregale bucket encryption set --help` for the
options.

Public asset GET and HEAD responses also validate provider encryption metadata.
An unknown or another account's KMS key, customer-supplied encryption, or ambiguous
encryption headers returns a temporary-unavailability response before object data
is served.

## Tags, copies and checksums

- Tag objects with `gregale bucket tags`, or with S3 tagging calls.
  On GCS, a concurrent object replacement or metadata change can return a
  conflict; retry the tag operation against the current object. Each GCS tag
  write uses two requests from the native request allowance.
- `CopyObject` copies within a bucket. To copy from another of your buckets, give
  the S3 credential a copy-source grant on it (`gregale bucket copy-source`) and
  name the source by its bucket ID, as `x-amz-copy-source: <source-bucket-id>/<key>`;
  a source named by its bucket name answers `NoSuchKey`. A project-limited API
  key may grant copy access only when both buckets' apps are in its allowed
  projects.
- Conditional writes (`If-None-Match: *`, `If-Match`) work on single uploads.
- Where your bucket's storage supports them, multipart uploads can carry CRC32,
  CRC32C, CRC64NVME, SHA1 or SHA256 checksums, validated on every part, and
  completing a multipart upload can be conditional. Otherwise the endpoint
  answers `NotImplemented`. Recent AWS CLI and SDK releases add a checksum to
  every multipart upload by default; where your storage lacks them, set
  `AWS_REQUEST_CHECKSUM_CALCULATION=when_required` (or
  `request_checksum_calculation = when_required` in `~/.aws/config`).

## Events and notifications

Every confirmed write emits an `object.created` event, and deletions emit
`object.removed`, from the `gregale.storage` source. That includes writes
through signed URLs, upload routes, multipart uploads and S3 SDKs. There are
three ways to act on them:

- **Run your app on upload:** `triggers` on a `gregale.yaml` bucket entry
  (below). Simplest; calls the app that owns the bucket.
- **Send to a queue, or to another app:** the bucket's notification rules.
- **Subscribe through the event router (preview):** `event_triggers` in
  `gregale.yaml` (see [events](events.md#internal-event-subscriptions)).

### Run code on upload

Declare the trigger next to the bucket binding. On each deploy Gregale makes
the bucket's notification rules match the list:

```yaml
buckets:
  - bucket: uploads
    permission: read_write
    triggers:
      - id: new-image          # stable name; renaming it replaces the rule
        prefix: incoming/      # optional
        suffix: .png           # optional
```

Each matching write sends one `POST /` to your app, as an asynchronous
invocation, with an S3-style body:

```json
{"Records": [{"eventVersion": "2.1", "eventSource": "aws:s3", "awsRegion": "…",
  "eventTime": "…", "eventName": "ObjectCreated:Put",
  "s3": {"configurationId": "…", "bucket": {"name": "uploads", "arn": "…"},
         "object": {"key": "incoming%2Fcat.png", "size": 18231, "eTag": "…"}}}]}
```

- The object key is URL-encoded, as in AWS S3 events; decode it before use.
- `events` defaults to every `ObjectCreated` event. Triggers do not fire on
  deletes; use a notification rule for those.
- Delivery is at least once. The `x-gregale-event-id` header stays the same
  across retries, so record it before applying side effects. Failed deliveries
  follow the async retry policy and end in the app's dead-letter queue
  (`gregale dlq list my-api`).
- The trigger always calls the app that owns the bucket. Leaving out `triggers`
  keeps the current rules; `triggers: []` removes the ones the manifest created.
  Rules you set by hand with `gregale bucket notifications` are kept, and a
  trigger whose `id` or filter clashes with one fails the deploy instead of
  overwriting it.
- `gregale dev` accepts the same `triggers` on `dev.buckets`; they call your dev
  workspace, not production.

**Browser uploads without a "complete" call.** Your backend issues a signed PUT
URL ([signed URLs](#signed-urls)) and returns it to the browser; the browser
uploads straight to `s3.gregale.dev`; the trigger then runs your processing
code. The browser never needs to call back to say the upload finished, and
your app sleeps while the upload is in flight.

### Notification rules: queues and other apps

To put work on a queue instead of calling the app directly, or to reach an app
other than the bucket's owner, set the bucket's notification rules:

```sh
gregale bucket notifications set my-api BUCKET_ID notifications.json
gregale bucket notifications get my-api BUCKET_ID
```

```json
{"rules": [{"id": "thumbnails", "events": ["s3:ObjectCreated:*"], "prefix": "incoming/",
  "destination": "arn:gregale:sqs:REGION:ACCOUNT_ID:APP_ID/thumbnail-jobs"}]}
```

A function destination is `arn:gregale:lambda:REGION:ACCOUNT_ID:function:APP_ID`.
`REGION` is the bucket's region (`gregale bucket list`), `ACCOUNT_ID` is the
`id` from `gregale whoami --json`, and `APP_ID` is the `id` from
`gregale app get APP --json`. Queue messages carry the same body as above.
Rules support `ObjectCreated:Put`, `:Copy`, `:CompleteMultipartUpload`,
`ObjectRemoved:Delete`, `:DeleteMarkerCreated` and the lifecycle expiration
events. Notification rules are not declared in `gregale.yaml` yet.

Notifications and compute triggers run app code, so they need a paid plan;
Free answers `402`, like other triggers. Company apps use the organization's
plan, including its queue depth limit, after resource ownership is adopted.
Queue destinations must have a unique enabled queue name across the app's
environments. Notifications enter the captured queue's environment and retain
that destination if the queue is renamed.

## Uploads from your own sites (preview)

Cross-origin bucket rules are in preview.

To let your own sites use signed URLs and upload routes from the browser, set
CORS rules on the bucket:

```sh
gregale bucket cors set my-api BUCKET_ID cors.json
gregale bucket cors get my-api BUCKET_ID
gregale bucket cors clear my-api BUCKET_ID
```

```json
{"rules": [{"allowed_origins": ["https://app.example.com"], "allowed_methods": ["PUT", "GET"], "allowed_headers": ["content-type"], "expose_headers": ["ETag"], "max_age_seconds": 3600}]}
```

A bucket holds up to 100 rules; the first rule matching the origin, method and
headers applies. An origin is `*` or an `http(s)` origin with at most one `*`,
such as `https://*.example.com`. CORS decides which pages may read responses; it
is not authorization, and every request still needs a signature or grant.

The [Node.js S3 uploader starter](../cmd/gregale/templates/s3-uploader/README.md#browser-multipart-uploads)
shows how to send signed parts directly from the browser, expose `ETag` and
resume using the provider-confirmed part list.

## Usage

Open **Capacity breakdown** in a bucket’s **Files** tab to see the stored bytes
from its last inventory, multipart part reservations, and the total counted
against the bucket limit. The panel shows the declared size of unfinished
fixed-size uploads separately. Upload admission accounts for those uploads
within write reservations, which may share capacity with an existing file
being replaced. The panel shows how much space remains under both the bucket
limit and the shared account or organization limit. When accounting is stale,
remaining capacity is unavailable and the last recorded inventory stays visible.

When the completed inventory can classify every version, the panel splits
its stored bytes into current files, retained versions and any delete marker
overhead. All three amounts use the inventory timestamp shown above them.
Use **Review all versions** to inspect retained files or **Open cleanup rules**
to preview cleanup from the rule editor.

```sh
gregale bucket usage
```

shows stored bytes, requests and egress for the current month, and marks any
meter that is not available yet as unknown.

## Limits

A request over a limit fails with an error that names the limit, its value and
what you used.

| Limit | Value |
|---|---|
| Buckets per app, object size, single upload and part size | `max_buckets_per_app`, `max_upload_bytes`, `max_single_put_bytes` and `max_part_bytes` in `GET /v1/apps/{app}/buckets` |
| Request or upload part through `s3.gregale.dev` | 64 MiB |
| Parts in one multipart upload | 10,000 |
| Unfinished multipart upload | expires after 24 hours |
| Signed URL lifetime | 5 minutes by default, at most 15 |
| Unused signed URLs per bucket | 1,024 |
| S3 credentials per bucket | 10 |
| Copy-source buckets per S3 credential | 32 |
| Lifecycle rules per bucket | 1,000 |
| Notification rules per bucket | 1,000 |
| Derive rules per bucket | 20 |
| CORS rules per bucket | 100 |
| Anonymous reads of a public bucket | 75% of the account's monthly request and egress ceilings; 100 per second per bucket; 10 per second per client address per bucket; missing keys not counted |
| Requests through `s3.gregale.dev` | 100 per second per account, bursts of 200; more answer `503 SlowDown`, which S3 SDKs retry with backoff |
| Requests each month | Free 50,000, Hobby 500,000, Pro 2,500,000, Scale 10,000,000 ([plans](plans.md#object-storage)). At the limit, every request is refused until the month ends |
| Uploads and upload parts in progress through `s3.gregale.dev` | A few per account; more wait up to 15 seconds for a turn, then answer `503 SlowDown` |
| Stored data | Free stops at 1 GiB, Hobby at 20 GiB, Pro at 250 GiB and Scale at 1,000 GiB. A lower spend cap lowers it to the included storage plus what the cap buys at $0.03 per GiB-month; a $0 cap stops at the included storage. Need more? Ask support to raise your account's ceiling; your spend cap still applies. At the ceiling, uploads are refused; while you store more than it, downloads answer `402` until you delete objects. Listing, `HEAD` and deletes keep working, and nothing is deleted for you. A downgrade is refused while your data does not fit the new plan |
| Objects per account, counting retained versions | 1,000,000 on every plan |
| Object Lock retention | Free not included, Hobby 90 days, Pro 366 days, Scale 2,557 days (`object_lock_plan_limit`) |
| Egress each month | 10 times your plan's included storage: Free 10 GiB, Hobby 100 GiB, Pro 500 GiB, Scale 2,000 GiB ([plans](plans.md#object-storage)). Public objects served from the CDN's cache do not count. At the limit, every request except deletes is refused until the month ends |

The platform also caps stored bytes, requests and egress per account; the
current values are in `GET /v1/account/object-storage-usage` under `policy`.

## Deleting data and accounts

- Deleting an object without versioning removes it. With versioning, it adds a
  delete marker and keeps the previous versions until you delete them.
- A bucket can be deleted only when it is empty, including retained versions.
- When an account is deleted, or after 21 days of non-payment, a 30-day grace
  period starts. During it, and while an account is suspended, no request can
  read or write its buckets. After the grace period, every bucket it owns is
  emptied and deleted. Gregale releases legal and event holds and deletes
  `GOVERNANCE` versions too; versions under `COMPLIANCE` retention, which no
  one can remove early, are kept until their retention ends and then deleted.
- A bucket created for an organization belongs to the organization, not to the
  member who created it.
