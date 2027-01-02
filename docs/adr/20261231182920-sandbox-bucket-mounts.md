# ADR-20261231182920: Mount a bucket as a read-only folder in a sandbox

- **Status:** accepted (owner 2026-12-31); built, off behind
  `FAAS_SANDBOX_BUCKET_MOUNTS`
- **Date:** 2026-12-31
- **Builds on:** ADR-20261223130000 (private calls: the vsock relay and the
  identity vmmd adds), ADR-20261122191423 and ADR-20261208152756 (short-lived
  workload credentials), ADR-20261106114500 (key prefixes),
  ADR-20261031122757 (the storage gateway on compute nodes)
- **Fills:** "a bucket mounted in the guest", left out by
  ADR-20261209094558 §4 and ADR-20261227150000

## Context

A named volume has one writer, holds at most 10 GB and is read by others only
as a stored version. A sandbox that needs a dataset, model weights or another
sandbox's results from a bucket has two ways today: copy the objects in, which
costs the whole download and the disk for it, or put an access key in the
sandbox, where any code in it can read the key and send it away.

Owner decisions, 2026-12-31:

1. The first version is read-only. Writing comes later, in its own amendment.
2. Gregale buckets only. No customer S3, GCS or R2 buckets.

## Decision

### 1. API

`POST /v1/sandboxes` takes `buckets`, at most `SandboxBucketMountsMax`:

```json
{"buckets": [
  {"app": "research", "environment": "production", "bucket": "datasets",
   "prefix": "imagenet/", "mount_path": "/data"}
]}
```

- `app`, `environment` and `bucket` name the bucket, as its own index does. No
  environment means production. `prefix` is optional and ends with `/`; the
  folder's root is the prefix.
- `mount_path` follows the named volumes' rules, and no two mounts of a
  session, volumes included, are the same or nested. Those rules already refuse
  `/workspace` and paths inside it, which matters here: saving, watching and
  searching the workspace must never walk a bucket.
- The bucket must be `ready` and in the session's account. A platform tenant's
  session cannot mount one.
- It works in every network mode, `none` included, and opens no network.
- Mounts are fixed at create. A batch create gives each session the same ones.
- CLI: `gregale sandbox session create --bucket research/datasets/imagenet/:/data`.
  `research@staging/datasets:/data` names another environment than production, as
  `--private-app` does.

### 2. Who may mount, and who may enter

- Creating the session needs `apps:read` and `storage:read`, besides
  `sandboxes:write`. The app is a personal one of the account.
- **Entering it needs `storage:read` too:** connect, run, files, open ports,
  network changes. Otherwise a key with only `sandboxes:write` could read a
  bucket through a session somebody else made. It is
  checked where the session's identity is, from its mounts.
- The session is also marked `requires_app_read`, the existing mark for sessions
  that hold an app's data, instead of a second mark of its own. The mark follows
  the data: a workspace snapshot or volume version saved from the session has it,
  and so does a session that starts from one. Using such a copy therefore needs
  `apps:read` but not `storage:read`.
- A sandbox group does not lend the access: a marked session is reachable only
  from marked sessions.
- The grant follows its issuer. When the API key that made it is revoked,
  expires or loses `storage:read`, reads stop.
- Such a session cannot be published as a tool in the first version.

### 3. Data path

```
process -> kernel FUSE -> mount helper (guest) -> vsock -> vmmd
        -> unix socket -> gatewayd-internal -> s3-gatewayd (loopback)
```

- **No key in the guest.** The helper sends unsigned `GET` and `HEAD` requests
  that name a mount by its number. vmmd writes the session, account, node and
  instance from the VM's lease ahead of them, as for private calls. The guest
  cannot name a bucket, an account or a session.
- **gatewayd-internal** checks that the session is live on this node under that
  instance and still has the grant. It accepts an object `GET` or `HEAD` and
  `ListObjectsV2`, builds the upstream request itself, puts it under the
  mount's prefix, signs it and streams the answer. It copies only `Range` and
  `If-Match` from the guest. It does not parse object data or listings.
- **The credential** is a workload credential (`GRGW…`): `read`, limited to the
  prefix, 30 minutes, held in the gateway's memory. apid issues it. The gateway
  proves the session to apid with a one-time ticket it writes to Postgres, as
  for sandbox connectors. No new daemon holds a provider key.
- **s3-gatewayd** resolves it like any other and gains one branch: a
  credential with a `sandbox_id` is valid only while that session is live on
  that instance and its grant and issuer stand. Metering, limits, environment
  branch overlays and customer-key encryption are its own, unchanged.
- Revoking takes effect within the gateway's existing credential cache time.
  Bytes the guest has already read stay in its memory.

Every compute node already runs the storage gateway on loopback
(ADR-20261031122757), so schedd places these sessions like any other. Where it
does not answer, reads fail as "unavailable" and the session shows it.

### 4. The mount helper

- It is the guest-init binary started again as its own process, one per mount,
  before any customer command. If it dies, reads of that folder fail; PID 1 and
  the session go on, and guest-init unmounts the folder and mounts it anew. Files
  open at that moment fail, and a container that had bound the folder has to
  start again.
- guest kernels already have `CONFIG_FUSE_FS=y` and guest-init already makes
  `/dev/fuse` for builds.
- It uses a Go FUSE library rather than our own protocol code, subject to
  licence and binary-size review in slice 1.
- The mount is `ro,nosuid,nodev,allow_other,default_permissions`. Files are
  0444, directories 0555, owned by the sandbox user. Docker containers in the
  session can bind it.
- The file API reads the folder like any other path, each request in its own
  goroutine; a slow store holds up that request and not PID 1.

### 5. How it behaves as a filesystem

**Names.** `/` separates directories; there are no real ones in a bucket.

- An object `a/` makes the directory `a`. If both `a` and `a/…` exist, the
  directory is shown and the object `a` is not.
- A key that cannot be a path is not shown: an empty, `.` or `..` segment, a
  NUL byte, or a segment over 255 bytes. The helper logs the count.
- There are no links or custom modes. The time of a file is its
  `LastModified`.

**Freshness.** Names and sizes are cached for `SandboxBucketAttrCacheSec` (60
seconds), so a new object can take that long to appear, and so can a missing
one. Opening a file fetches its first block, which also gives its current ETag,
so a small file costs one request. Every later read of the open file sends `If-Match` with it: if the object is replaced or deleted meanwhile, the
read fails with `ESTALE`, never a mix of two versions. Opened again with the
same ETag, a file is served from the guest's page cache; within 60 seconds of the
last check it is opened without a request.

**Reads.** At least `SandboxBucketReadMinBytes` (1 MiB) per request. Sequential
reads grow to 8 MiB, with 4 at a time, once a program has read 256 KiB in a row:
looking at a header or a footer asks for one block. The helper keeps no cache of its own:
the kernel's page cache holds what was read, in the sandbox's RAM, and gives it
back under pressure. What open files hold in the helper is at most 64 MiB for a
folder; a read past that waits for another to end.

**Listings.** A directory listing takes names, sizes and times from the same
answer, 1,000 per request, so `ls -l` makes no request per file.

**Errors.**

| Cause | The program sees |
|---|---|
| No such object | `ENOENT` |
| Grant revoked, or the bucket is gone | `EACCES` |
| Object changed while open | `ESTALE` |
| Monthly storage limit reached | `EDQUOT` |
| Throttled, or the store is unavailable | retried for 60 s without progress, then `EIO` |
| The program was interrupted or killed | `EINTR`, at once, for reads, lookups and listings |
| Any write | `EROFS` |

`GET /v1/sandboxes/{id}` shows each mount's last error and when it happened.

### 6. Pause, fork and checkpoint

- **Pause and resume.** A restore resets vsock connections. The helper dials
  again and repeats the request, which is safe because every one is a read. The
  new node's vmmd supplies the new instance, so moving nodes needs nothing more.
  The attribute cache is dropped on resume, before the session's first command
  (a folder that does not confirm it in 5 seconds does not hold the session up).
  The folder of a bucket deleted during the pause stays, and refuses every read.
- **Disk-only pause.** The next boot mounts again from the session's row.
- **Fork.** The caller needs `storage:read` on the bucket. The fork gets its own
  grant, issued by that caller's key, a `gregale login` key included, so it ends
  when that key is revoked. Without it the fork is refused.
- **Checkpoint.** Refused with `sandbox_bucket_attached`. A checkpoint starts
  later, for other callers, with this session's data in memory. It can be
  allowed once a start names its own buckets.

### 7. Limits

In `pkg/api/limits.go`:

| Limit | Free / Hobby / Pro / Scale |
|---|---|
| `SandboxBucketMountsMax` per session | 0 / 2 / 3 / 4 |
| `SandboxBucketRequestsPerSecond` per session | 20, burst 40 |
| `SandboxBucketAccountRequestsPerSecond`, all sessions on a node | 50, burst 100 |
| `SandboxBucketReadsInFlight` per session | 16 |
| `SandboxBucketConnsPerAccount`, all sessions on a node | 512 |

An account has 100 object requests a second in all
(`ObjectStorageAccountRequestsPerSecond`), shared with the customer's own apps.
Without a lower limit here, one `grep -r` in a sandbox would throttle their
production traffic. Past the limit a read waits instead of failing. The account
limit is per node, so sessions on several nodes can still use all 100; a shared
count is worth its database cost only if that happens.

Streams are kept-alive connections. Past the account's limit, a session with
fewer streams takes one of the session that has the most, whose read goes on
over another.

**Billing.** Nothing new. Requests and bytes count against the bucket's
existing monthly limits, like any other reader's. The gateway reserves a read's
bytes before sending it and does not give them back when a program stops early,
so read-ahead costs egress.

### 8. Schema (expand only)

- `sandbox_bucket_mounts`: `sandbox_id`, `position`, `bucket_id`, `key_prefix`,
  `mount_path`, `issuer_key_id`, `issued_by_account_session`, `last_error_code`,
  `last_error_at`.
- `sandbox_bucket_tickets`: `ticket_sha256`, `sandbox_id`, `position`,
  `instance_id`, `expires_at`.
- `object_storage_workload_credentials.sandbox_id`, with its caller check
  extended to a third kind, added `NOT VALID` and validated separately.

### 9. Rollout

`FAAS_SANDBOX_BUCKET_MOUNTS` on apid, off by default. It goes on only once every
node's vmmd, schedd, agentd, gatewayd-internal and s3-gatewayd, and the runtime
release with the new guest-init, are out. An older guest-init refuses the new
operation, and the session ends as failed rather than starting with an empty
folder.

Slices:

1. **Measure first.** The helper against a test server on a real VM: sequential
   and random read speed, `ls -l` of 100,000 names, helper memory, and pause and
   resume in the middle of a read. Stop and return to the block-device
   alternative below if sequential reads are under 100 MB/s or resume loses a
   read.
2. Grants, the checks on entry, credential issue and resolve.
3. The vsock relay, gatewayd-internal, limits and metrics.
4. guest-init, forks, API, CLI and docs. The SDKs take `buckets` when the switch
   goes on, as for private calls.
5. A real-VM test, then a `sandbox_bucket_mount` journey.

Measured on 2026-12-31 (`TestMetalSandboxBucketFolder`: a 2 vCPU, 1 GB session on
a shared 4 vCPU nested-virtualization machine, against a bucket in the host's
memory, so without s3-gatewayd's time or the request limits): 104 and 264 MB/s
sequential, 4.4 and 1.5 ms for a random 4 KiB read, 12.4 and 4.1 s for 100,000 names
with sizes. The second run had a quieter machine and a larger memory target; its
helper peaked at 130 MB. A read interrupted by a pause finished with the right bytes.

Metrics: `gateway_sandbox_bucket_requests_total{op,result}`,
`gateway_sandbox_bucket_bytes_total`, `gateway_sandbox_bucket_request_seconds`
and `gateway_sandbox_bucket_throttled_total`.

## Alternatives

- **rclone or Mountpoint for S3 in the guest.** Needs a credential in the guest,
  a network mode that reaches the store, and the tool in every image.
- **Host-side mount shared with the guest.** Gregale shares no host directory
  with a guest, and Firecracker has no virtio-fs.
- **A block device filled on demand,** as for volumes. Fast, and it reuses the
  loader. But a bucket has to be turned into a disk image first, which goes
  stale with every write and needs disk on the node. It suits one fixed dataset,
  not a changing bucket.
- **An S3 endpoint on the session's loopback, without a mount.** Much less work,
  and a possible extra on the same relay. Programs that open files could not
  use it.
- **Copy at start.** Exists, and stays the better choice for many small files.

## Consequences

- Programs open bucket objects as files, and no storage key enters the sandbox.
- Everything in the session can read the mounted prefix, an agent included, and
  can send it wherever the network mode allows. Mount the narrowest prefix.
- Many small files are slow: at 20 requests a second, reading 10,000 of them
  takes over 8 minutes. The docs recommend an archive or a volume for that.
- Memory-mapped and random reads work, but each miss is a request to the store.
- The node's gateway carries the bytes, within its share of the node's port
  (`ObjectGatewayNodePortSharePercent`).

## Later: writing

Not decided here, but the read path must not rule it out. An object is written
whole, so a file would be uploaded on close; there is no append, locking or
atomic rename, and the last writer wins. It needs `storage:write`, its own
credential permission, and an answer for a pause during an upload.
