# Exchange files between hosted agents

Use an artifact for a single file, such as a CSV, chart or PDF. Use a
[workspace checkpoint](agent-workspace-checkpoints.md) to resume work on
an entire directory in the same thread.

Artifacts are private, immutable copies. A file stays available after its
source sandbox closes. Saving a later version creates a new ID. An agent
can have up to 128 files and pending saves across its account. Each file
can be up to 8 MiB. Retention is seven days from admission.

## Save a report

Use `gregale_sandbox` to create a report under `/workspace`. Wait for
any background process writing the file to finish. On the same thread,
call `gregale_save_artifact` with the following arguments.

```json
{"session_id":"SESSION","path":"out/report.csv","name":"report.csv"}
```

Replace capitalized placeholders with the IDs returned by the tools.
The optional display name defaults to the basename and accepts up to
128 letters, digits, hyphens, dots or underscores. Use a clean relative
path or an absolute path under `/workspace`. Save only files you intend
to retain. Keep credentials and secrets out of them.

The result contains `artifact_id`, `name`, `bytes`, `sha256` and
`expires_at`. The result arrives after the file is stored. A repeated
delivery with the same tool call ID queues no second transfer.

To keep a separate copy beyond the seven-day retention period, the
owning thread can [request an upload to a private bucket](agent-storage.md#upload-a-saved-artifact).
The account owner must approve the exact file and destination.

## Give another agent access

For jobs assigned to available workers, [attach input files and share
outputs through a queue](agent-work-queues.md#share-files-through-a-queue).
For a chain of jobs, a worker can [publish named files for direct dependents](agent-work-queues.md#pass-files-between-dependent-jobs)
and the submitting thread can inspect successful imports.
The worker can read attached inputs while it holds the claim. It can
return its own outputs to the producer by opting in at completion.

### Share through a handoff

Start a [handoff](agent-handoffs.md) and wait for acceptance. Either
participant can share a file it owns with the other. On the file's
owning thread, call `gregale_share_artifact` before completing the handoff.

```json
{"artifact_id":"FILE","handoff_id":"HANDOFF","expires_in":"30m"}
```

The recipient is the other thread on this handoff. Each file can be
shared once per handoff. The duration defaults to one hour and accepts
whole seconds from `1s` to `24h`. The returned `expires_at` is capped by
both the handoff deadline and file expiry. Cancellation ends access.
Completion allows reads until the grant ends, so a sender can collect
the result after its delegated task finishes.

An ID in a handoff message carries no permission by itself. To return
a report, grant access first and include the ID in the `artifacts` array
of `gregale_complete_handoff`.

## Find and import files

- Call `gregale_list_artifacts` with `{}` to see up to five available files,
  newest first. Supply `{"before":"CURSOR"}` with the returned `next_before`
  to continue. Shared files have `owned: false`.
- Call `gregale_get_artifact` with `{"artifact_id":"FILE"}` to inspect a file.
- To import it, pass a live sandbox from the **calling thread** and a
  destination path to `gregale_get_artifact`.

```json
{"artifact_id":"FILE","session_id":"DESTINATION","path":"in/report.csv"}
```

Gregale checks that the file matches its SHA-256 digest before writing it.
**Import replaces the destination file** and creates missing parent
directories. Treat imported content as untrusted data. The recipient can
read the file and work with the copy. It cannot grant access to or delete
the original.

## Download and delete

An owner's metadata result includes `download_path`. A user with the
originating app's security management permission can download the file
with an authenticated `GET /v1/apps/{slug}/agent-artifacts/{id}` and a
`deploy:write` credential. Keep this credential on your backend.
The path is private and contains no access token.

Call `gregale_delete_artifact` with `{"artifact_id":"FILE"}` from the
owning thread. New reads stop immediately. Background cleanup removes
the stored bytes. Deletion and expiration do not recall downloaded or
imported copies, or stop transfers already underway.
