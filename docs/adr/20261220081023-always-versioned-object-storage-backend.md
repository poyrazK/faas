# ADR-20261220081023: An always-versioned backend holds buckets that ask for versioning

Date: 2026-12-20
Status: Accepted (owner 2026-12-20)
Related: [ADR-20261121150000](20261121150000-unversioned-s3-backends-read-the-null-version.md)
(unversioned S3 backends read the null version),
[ADR-20261029174627](20261029174627-object-storage-backend-pools.md) (a region
places new buckets across a pool of backends),
[ADR-20261119065000](20261119065000-object-lock-chosen-at-bucket-creation.md) (Object
Lock at bucket creation)

## Context

Production object storage runs on one OVH backend, `ovh-bhs-prod-v1`. It
declares `"versioning": "unsupported"` because OVH returns a version ID for
every object, even in a bucket whose versioning was never enabled
(ADR-20261121150000). The adapter therefore reads every ID as the `"null"`
version and refuses to enable versioning. Object versioning, Object Lock,
guarded deletes, replica recovery links, versioned backups and the
replication pilot all need a versioned bucket. On production none of them
can run.

ADR-20261121150000 also stated that Gregale could not version OVH buckets
because OVH's user policies have no `*Version*` object actions. That was
wrong: on OVH, `s3:GetObject` and `s3:DeleteObject` cover object versions,
and the gateway policy already grants the bucket versioning and Object Lock
actions.

On 2026-12-19 a probe created one bucket on the production OVH customer
project with Object Lock and versioning enabled. It used the admin key to
create and delete the bucket, and the gateway key for every object call. All
29 checks passed:

- Versioning reads `Enabled` from creation, and the Object Lock
  configuration reads back.
- Every write returns a distinct version ID, and the version listing is
  newest first with `IsLatest` correct.
- GET, HEAD, copy and tagging all address one version.
- A plain delete creates a delete marker, which lists as latest; the
  current GET then answers 404, while older versions stay readable.
- `If-None-Match: *` succeeds over a delete marker and answers 412 over a
  current object. `If-Match` checks the current ETag.
- A completed multipart upload returns a version ID.
- One version, or a delete marker, can be removed permanently.
- `GOVERNANCE` retention and legal hold work through the gateway key, and a
  retained version refuses permanent deletion until its retention lapses.
- A paged version listing returns both continuation markers.

OVH version IDs look like `1797713332.342393`, not UUIDs. Gregale stores
provider version IDs as opaque text and gives customers its own public
version UUIDs, so their shape does not matter.

Versioning cannot simply be switched on per bucket on `ovh-bhs-prod-v1`.
That backend must keep reading OVH's IDs as `"null"` for its unversioned
buckets. Trusting the IDs for some of its buckets would make the adapter's
reading depend on the bucket. It would also make the record of observed
versions, which decides whether a deletion is safe, ambiguous.

## Decision

1. **A backend may declare `"versioning": "always"`.** Every bucket on it is
   created with versioning `Enabled`, and the adapter trusts the provider's
   version IDs. Gregale never suspends versioning on such a backend: a
   request for `Suspended` is refused. `"always"` is valid only for an S3
   backend. It needs `object_lock.enabled` with `creation_only` when the
   provider accepts Object Lock only at creation, which is the case on OVH.

2. **A region lists its versioned backends in `versioned_pools`.** That list
   is ordered like `pools`. A backend in `versioned_pools` must declare
   `"versioning": "always"`. An `"always"` backend may not be a region's
   default or appear in `pools`, so plain buckets never land on it.

3. **Placement is opt-in.** A bucket created with `"versioning": true` (a
   new, optional field of the create request) or with `"object_lock": true`
   is placed on its region's versioned pool when the region has one.
   Otherwise placement is unchanged:
   - Without a versioned pool, `object_lock` keeps today's behavior.
   - Without a versioned pool, `versioning` is refused with
     `object_storage_versioning_unavailable` when the region's default
     backend is `"unsupported"`. On a backend that supports versioning
     (MinIO, AWS) it places the bucket as before and records the request.
   A retry of a create whose earlier attempt placed the bucket on an
   unversioned backend answers a conflict instead of returning the
   unversioned bucket.

4. **A bucket on an `"always"` backend is versioned before it is ready.**
   - The reservation transaction writes the bucket's versioning journal with
     `desired_status = 'Enabled'`, next to the Object Lock journal that
     `object_lock` already writes.
   - Provisioning creates the provider bucket with Object Lock when that was
     requested. Otherwise it creates the bucket and then enables versioning
     at the provider.
   - The bucket becomes `ready` only after the provider reports `Enabled`,
     so no object is ever written to it unversioned. The existing versioning
     worker then finishes the journal, including its capacity inventory, as
     for any bucket whose versioning was turned on.

5. **Existing buckets stay where they are.** Placement is fixed for a
   bucket's lifetime. Nothing moves or copies an existing bucket onto the
   versioned backend. A customer who wants versioning for existing data
   creates a versioned bucket and copies into it. Server-side copies between
   the two backends are refused, as between any two backends.

6. **Production uses one OVH project for both backends.** The owner raised
   the customer project's bucket quota to 1,000. The new backend,
   `ovh-bhs-prod-versioned-v1`, uses the same project, endpoint, region and
   users as `ovh-bhs-prod-v1`, with `"versioning": "always"`. The two
   backends' `max_buckets` together stay below the quota.
   - This amends ADR-20261029174627. A pool's backends still each need their
     own project when the goal is more buckets than one project's quota. Two
     backends that differ only in how Gregale versions their buckets may
     share a project.
   - Their fingerprints differ through the backend ID. A server-side copy
     between them is still refused, because the copy path keys on the
     backend, not the project.

This also amends ADR-20261121150000: its claim that OVH cannot version
buckets is withdrawn, and `"unsupported"` stays correct for the backend
that holds unversioned buckets.

## Consequences

- Versioning, Object Lock, guarded deletes, replica recovery links,
  versioned backups and the replication pilot become usable on production
  for new buckets that ask for them. Their preview flags stay off until each
  passes its journey against the versioned backend.
- Noncurrent versions and delete markers are billed as stored bytes, as on
  every versioned backend. Customers who opt in see those bytes on their
  bill.
- Existing buckets cannot gain versioning in place. `gregale bucket
  versioning enable` on a bucket of an `"unsupported"` backend keeps
  answering that versioning is unavailable, and the error names the create
  flag.
- The two backends share one project's quota and one set of credentials.
  A credential rotation or quota change affects both.
- The regions without a versioned pool behave exactly as before.

## Alternatives considered

- **Per-bucket versioning on `ovh-bhs-prod-v1`.** This would make the
  adapter's reading of version IDs depend on each bucket's history, and a
  bucket versioned once can never go back to `"null"`-only IDs. Refused
  (owner 2026-12-20).
- **A separate OVH project for the versioned backend.** It would have kept
  ADR-20261029174627 unamended and given each backend its own quota. The
  owner chose one project with a quota of 1,000 instead.
- **Versioning every new bucket on Hobby and up.** Customers would pay for
  versions they never asked for. Refused in favor of opt-in (owner
  2026-12-20).
- **A copy-based move for existing buckets.** Deferred: the replication pilot
  may provide it later.
