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

The pilot copies current object bytes, content headers, and user metadata.
It limits each object to the branded single-request ceiling of 64 MiB.
Each backup or restore is bounded by the configured object count, total byte
count and deadline. Versions, tags, notifications, grants and bucket settings
are outside this pilot. Pause writes for a consistent recovery point. The
command reads source objects with their listed ETags and compares a second
inventory before publishing the manifest.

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
copy before publishing the manifest. Each run gets a unique snapshot prefix.
A failed run can leave uncommitted object keys. An authorized vault operator can
identify them by the missing manifest and expire them under the vault's
retention policy. Record the successful snapshot ID and take into account the
maximum observed age of the last usable snapshot when picking a schedule.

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

Restore verifies each snapshot object's SHA-256 before writing, then checks
the destination bytes and metadata. It can resume against the same restore
bucket when an existing destination object matches. A mismatch fails without
replacing the destination. Record the printed duration, object count and byte
count. Check that an application can read the restored data from the new
bucket before counting the drill as complete.

Backup costs include vault storage, object requests, checks and transfer.
Restore tests also use destination capacity and may incur retrieval and egress
charges. Select retention and cadence using measured per-bucket usage and
the vault provider's billing terms.
