# Upload and download large files with the Gregale CLI

`gregale bucket upload` and `gregale bucket download` move files of any
size between your machine and a bucket. Large files go in parts, in
parallel if you ask, and an interrupted transfer resumes from the parts
already confirmed. No S3 credentials are needed: the CLI uses your login.

Run `gregale update` first; the commands below need a current CLI.

## Find the bucket

```sh
gregale bucket list my-api
```

Commands take the bucket ID from the first column.

## Upload

```sh
gregale bucket upload my-api BUCKET_ID reports/2026-12.pdf ./report.pdf --content-type application/pdf
```

The arguments are the app, the bucket, the object key and the local file.
Files above the single-upload limit go up as a multipart upload on their
own. Add `--parallel 4` to send up to four parts at a time (1 to 16; the
default is 1). Each active part uses temporary disk space for one part.

The transfer deadline is 30 minutes; raise it with `--timeout 2h` for very
large files on slow links.

### Resume an interrupted upload

A multipart upload prints its upload ID. If the transfer stops, run the
same command again with `--resume`:

```sh
gregale bucket upload my-api BUCKET_ID exports/data.parquet ./data.parquet --resume UPLOAD_ID --parallel 4
```

The CLI checks which parts storage has confirmed and sends only the rest.
You can pick a different `--parallel` value when resuming. Unfinished
uploads expire after 24 hours; `gregale bucket multipart list my-api BUCKET_ID`
shows the open ones.

### Create-only and replace-only uploads

- `--if-none-match '*'` writes only if the key is free.
- `--if-match '"ETAG"'` replaces the object only if it has not changed since
  you read that ETag.

Both work for single uploads. For multipart uploads they need a bucket that
supports conditional multipart; the condition is checked when the object is
committed, and `--resume` reuses it.

### Verify with SHA-256

```sh
gregale bucket upload my-api BUCKET_ID exports/data.parquet ./data.parquet --parallel 4 --checksum sha256
```

On buckets that support it, the CLI checks each part and the completed
object's SHA-256. If a part's response is lost, it looks the part up and
continues when storage confirms the expected size and checksum. A mismatch
stops the upload so you can look at it.

## Download

```sh
gregale bucket download my-api BUCKET_ID reports/2026-12.pdf ./report.pdf
```

The file is written only after the whole object has arrived, so a failed
download never leaves a half-written file at the destination. An existing
file is replaced only with `--force`.

### Download in parallel and resume

On buckets with verified downloads, an object uploaded in parts with SHA-256
checksums (such as with `--checksum sha256` above) can be downloaded part by
part, each part verified before the file is published:

```sh
gregale bucket download my-api BUCKET_ID exports/data.parquet ./data.parquet --parallel 4 --resume
```

`--resume` keeps verified parts in a private `.gregale-download-*` directory
beside the destination. After an interruption, run the same command again:
the CLI rehashes the saved parts, fetches the missing ones, and stops if the
object changed in the meantime. The directory is removed once the file is
published.

## Browse a bucket

```sh
gregale bucket objects list my-api BUCKET_ID --prefix reports/ --limit 100 --json
```

Each call returns one page. Pass the returned `next_cursor` as `--cursor`,
with the same bucket and prefix, for the next one.

## Delete many objects

```sh
gregale bucket purge my-api uploads --prefix tmp/
gregale bucket purge my-api uploads --prefix tmp/ --yes
```

Without `--yes`, `purge` only counts what it would delete. Deletes cannot be
undone.

## Related

- [Sync a local directory to a bucket](object-storage-sync.md)
- [Upload large objects with the multipart API](object-storage-multipart-uploads.md)
- [Use the AWS CLI with Gregale object storage](object-storage-aws-cli.md)
