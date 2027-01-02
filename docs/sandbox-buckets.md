# Read a bucket as a folder in a sandbox

A sandbox session can show one of your buckets as a read-only folder. Programs
open the objects as files. Nothing is copied first, and no storage key enters
the sandbox.

## Mount a bucket

```sh
gregale sandbox session create --bucket research/datasets/imagenet/:/data
```

This shows the objects under `imagenet/` in the bucket `datasets` of the app
`research` at `/data`. The parts are `APP[@ENV]/BUCKET[/PREFIX/]:/path`:

- Leave the environment out for production. `research@staging/datasets:/data`
  reads the staging bucket.
- Leave the prefix out for the whole bucket. A prefix ends with a slash.
- The path cannot be in `/workspace` or a system directory, or overlap a volume
  or another bucket.

Repeat `--bucket` for more than one. Over HTTP:

```json
{
  "preset": "codex",
  "buckets": [
    {"app": "research", "bucket": "datasets", "prefix": "imagenet/", "mount_path": "/data"}
  ]
}
```

It works in every network mode, `none` included. Mounts are fixed when you create
the session.

## Who can use it

Your API key needs `apps:read` and `storage:read` to create the session and to
enter it later: connect, run commands, read files, open ports or fork it. Without
`storage:read`, a key could read the bucket through somebody else's session.

If the key that created the session is revoked, expires or loses `storage:read`,
reads stop within about a minute. Files the session has already read stay in its
memory.

Everything in the session can read the folder, and can send what it reads
wherever the session's network mode allows. Mount the narrowest prefix you can.

The bucket must belong to an app in your personal account. Sessions of platform
tenants cannot mount one.

## What to expect

- **Read-only.** Writing gives `EROFS`. Upload results with `gregale bucket
  upload` or your own code.
- **New objects can take a minute to appear.** Names and sizes are remembered for
  60 seconds.
- **A file never mixes two versions.** If an object is replaced while a program
  has it open, reading on fails with `ESTALE`. Open it again to get the new one.
- **Some keys are not shown:** those with an empty, `.` or `..` part, or a part
  longer than 255 bytes. If both `a` and `a/b` exist, `a` is a directory.
- **Many small files are slow.** A session makes 20 requests a second, so 10,000
  small files take over 8 minutes. Store them as one archive, or use a
  [volume](sandbox-checkpoints-volumes.md).

| Cause | Error the program sees |
|---|---|
| No such object | `ENOENT` |
| Access was taken away, or the bucket is gone | `EACCES` |
| The object changed while it was open | `ESTALE` |
| The bucket reached a monthly limit | `EDQUOT` |
| Storage did not answer for 60 seconds | `EIO` |

`GET /v1/sandboxes/{id}` shows why a folder's last read failed in `last_error`:
`denied`, `limit` or `unavailable`.

## Pause, fork and checkpoint

- A paused session has its folders back when it resumes, and a read that the
  pause interrupted goes on.
- A fork gets the same folders. You need `storage:read` to fork.
- You cannot checkpoint such a session or publish it as a tool, because others
  would start with its data in memory.

If a folder cannot be mounted, the session ends as `failed` with
`bucket_unavailable`; a paused session stays paused and shows the reason.

## Limits and cost

| Limit | Value |
|---|---|
| Buckets per session | Hobby 2, Pro 3, Scale 4 |
| Requests per session | 20 a second, after a burst of 40 |
| Requests of all your sessions on one machine | 50 a second, after a burst of 100 |
| Reads at once per session | 16 |

A read past a limit waits. Reads count against the bucket's monthly requests and
egress like any other. Large files are read ahead, so a program that stops early
can use a little more egress than it read.
