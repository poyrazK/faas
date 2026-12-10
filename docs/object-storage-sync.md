# Sync a local directory to a bucket

`gregale bucket sync` uploads a directory to a bucket in two steps: `plan`
compares the directory with the bucket and saves what it would change, and
`apply` uploads exactly that plan, after checking that no file changed since
you reviewed it. An interrupted run resumes from where it stopped.

Run `gregale update` first; `bucket sync` needs a current CLI.

## 1. Plan

```sh
gregale bucket sync plan my-api BUCKET_ID ./reports --prefix reports/ --json
```

Relative paths become slash-separated keys under the prefix:
`./reports/2026/12.csv` becomes `reports/2026/12.csv`. The plan is read-only
and sorts every file:

| Entry | Meaning |
|---|---|
| `would_upload` | New key |
| `would_replace` | The object exists with a different size, or a different checksum with `--verify` |
| `needs_verification` | Same size; content not compared |
| `unchanged` | Same SHA-256 (with `--verify`) |
| `remote_only` | Only in the bucket; sync never deletes it |
| `skipped` | Symlinks and other non-regular files |

Add `--verify` to compare equal-size files by SHA-256 checksum on buckets
that store one. It reads each local file and makes metered metadata
requests, but downloads no object bodies.

## 2. Save and review

```sh
gregale bucket sync plan my-api BUCKET_ID ./reports --prefix reports/ --verify --out plan.json
```

The saved plan records a SHA-256 fingerprint for every upload and
replacement. Read it, or pass it to a reviewer, before you apply it.

## 3. Apply

```sh
gregale bucket sync apply plan.json --confirm --parallel 4 --progress plain
```

- Each file is staged and checked against its fingerprint before upload. A
  file that changed since the plan is not uploaded.
- A new key is written only if it is still free (`If-None-Match: *`), and a
  replacement only if the object still has the ETag in the plan. Someone
  else's write in between becomes a conflict, not an overwrite.
- `--parallel` runs 1 to 16 files at once. The default is 1.
- Entries marked `unchanged`, `needs_verification` or `remote_only` are
  reported as skipped.

The command exits non-zero if any file conflicted, changed or is still
pending, even when the others uploaded.

## Resume

Apply records its progress in the CLI's private state directory. Run the
same plan again with `--resume`:

```sh
gregale bucket sync apply plan.json --confirm --resume --parallel 4
```

Completed files are kept, open multipart uploads continue, and files that
never started are sent. You can change `--parallel` when resuming. If you
edited a file mid-run, restore the planned version before resuming, or make
a new plan.

## Limit temporary disk space

Each file is staged before upload, so syncing large files needs free disk
space. Cap what one run reserves:

```sh
gregale bucket sync apply plan.json --confirm --max-staging-bytes 8GiB
```

Workers wait for space. A file that would not fit the budget on its own is
reported as `staging_budget_exceeded` while the others continue. To upload
files larger than the budget, add `--stream-multipart`: the CLI verifies the
whole file against the plan, then stages one part at a time.

```sh
gregale bucket sync apply plan.json --confirm --stream-multipart --max-staging-bytes 256MiB
```

## Progress for scripts

`--progress plain` prints progress for people; `--progress ndjson` prints
one JSON record per update for scripts. Progress goes to stderr. With
`--json`, stdout holds the final report, in the order of the plan.

```sh
gregale bucket sync apply plan.json --confirm --progress ndjson --json > report.json
```

Records have `type` `bucket_sync_progress` and an `event` of `start`,
`update`, `finished` or `stopped`.

## Sync in CI

Make the plan and apply it in separate steps, and keep the plan as a build
artifact:

```sh
gregale bucket sync plan my-api "$BUCKET_ID" ./dist --prefix site/ --verify --out plan.json
gregale bucket sync apply plan.json --confirm --parallel 4 --json
```

The CLI reads its token from `GREGALE_TOKEN` in CI; see
[Authentication](auth.md).

## Related

- [Upload and download large files with the Gregale CLI](object-storage-cli-transfers.md)
- [Serve static files from a public bucket](object-storage-public-buckets.md)
- [Object storage](object-storage.md)
