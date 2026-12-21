# Object storage versioned backend

Production runbook for
[ADR-20261220081023](../adr/20261220081023-always-versioned-object-storage-backend.md):
add `ovh-bhs-prod-versioned-v1`, the always-versioned backend that holds
buckets created with `versioning: true` or `object_lock: true`, and answer its
capacity alerts (`FaasObjectStorageVersionedPoolNearlyFull`,
`FaasObjectStorageVersionedPoolFull`).

The backend shares the OVH customer project, endpoint, S3 region and users of
`ovh-bhs-prod-v1` (project quota 1,000 buckets). It differs only in
`"versioning": "always"` and in creating Object Lock buckets. The existing
gateway and admin user policies already cover every versioning and Object
Lock action it uses (probe of 2026-12-19, 29/29 checks).

## Before you start

1. **Every daemon that loads the registry runs a release with
   ADR-20261220081023.** That is apid and its clone worker, `s3-gatewayd`
   and `gatewayd-public` on the control plane, `gregalectl`, and on any
   compute node that has `/etc/faas/object-storage.json` (only nodes with
   the optional `s3_gateway_compute_service` role enabled; none on
   2026-12-21) both `faas-s3-gatewayd-compute` and, when public reads are
   served there (the edge has the drop-in
   `faas-gatewayd-public-edge.service.d/50-faas-object-public-reads.conf`),
   `faas-gatewayd-public-edge`.
   An older binary refuses `versioned_pools` and `"versioning": "always"`
   (`invalid versioning mode`) and object storage goes down on it. Check
   with `sudo gregalectl release verify --json` on bhs-1, bhs-2 and bhs-3.
2. **The live registry still matches the operator copy:**
   `sudo cmp /operator/config/object-storage.json /etc/faas/object-storage.json`
   on bhs-1. If they differ, find out why before going on.
3. Note the live bucket count:
   `sudo gregalectl object-storage headroom` (17 on 2026-12-20).

## Add the backend

1. Back up the operator copy on bhs-1:
   `sudo cp -p /operator/config/object-storage.json /operator/config/object-storage.json.$(date -u +%Y%m%dT%H%M%SZ)`.
2. Edit `/operator/config/object-storage.json`:
   - add `"versioned_pools": {"us-east-1": ["ovh-bhs-prod-versioned-v1"]}`
     at the top level;
   - set `ovh-bhs-prod-v1`'s `max_buckets` to `750` (it was `95`, sized for
     the old 100-bucket quota);
   - append a copy of the `ovh-bhs-prod-v1` backend with `"id":
     "ovh-bhs-prod-versioned-v1"`, `"max_buckets": 200`, `"versioning":
     "always"` and `"object_lock": {"enabled": true, "creation_only": true}`.
     Keep its namespace, endpoint, S3 region, path style, key environment
     variable names and `allowed_origins` identical.

   `pkg/objectstorage/testdata/versioned-backend-production.json` is the
   resulting shape with the namespace left out, and
   `TestRunbookVersionedBackendRegistryLoads` proves it loads. The two
   ceilings total 950, leaving 50 of the quota for probes and operator
   buckets. Do not change anything else about `ovh-bhs-prod-v1`: its
   fingerprint must stay the same or its buckets are fenced.
3. Check the candidate with the new release before installing it:
   `sudo gregalectl object-storage headroom --config /operator/config/object-storage.json`
   must list `us-east-1 ovh-bhs-prod-v1` with a 750 limit and
   `us-east-1 (versioned) ovh-bhs-prod-versioned-v1` with a 200 limit and
   0 used. An error here means the file is wrong; nothing is installed yet.
   If it answers `database DSN not set`, add `--db-env` with apid's
   environment file.
4. Install it with a converge. The `s3_gateway_service` role copies the
   operator copy to `/etc/faas/object-storage.json` and restarts
   `faas-s3-gatewayd`, `faas-gatewayd-public` and apid, gateways first:
   `make ANSIBLE_INVENTORY=deploy/ansible/.generated/inventory/hosts.ini bootstrap-control-plane`,
   then `bootstrap-compute` if any compute node has
   `/etc/faas/object-storage.json`, so it gets the same file and restarts
   `faas-s3-gatewayd-compute` and, with public reads, `faas-gatewayd-public-edge`. The
   next release's converge would install it too; do not leave it for that,
   or the hosts run different registries in between.

   Without a converge, the same install by hand on bhs-1 (what was done on
   2026-12-21): `sudo install -o root -g faas -m 640
   /operator/config/object-storage.json /etc/faas/object-storage.json`,
   then restart `faas-s3-gatewayd`, `faas-gatewayd-public` and `faas-apid`
   in that order (and `faas-apid-clone-worker` if it is enabled). This is
   only safe when no compute node has the file.

## Verify

1. `faas_object_storage_versioned_backend_bucket_limit{backend="ovh-bhs-prod-versioned-v1"}`
   is 200, `faas_object_storage_versioned_pool_full` is 0, and
   `faas_object_storage_backend_bucket_limit{backend="ovh-bhs-prod-v1"}` is
   750 (apid metrics, port 9101 on bhs-1).
2. Existing buckets still work, and versioned buckets now work: run
   `scripts/e2e-journeys.sh --tier full --run '^(TestObjectStorage|TestVersionedBucket)$'`
   on an account with the versioning preview. Both are full-tier journeys:
   without `--tier full` they skip (the script ignores `GREGALE_E2E_TIER`).
3. `TestVersionedBucket` no longer skips; it creates a versioned
   bucket, checks versioning reads Enabled and cannot be suspended, keeps
   two versions of an overwritten key, and deletes everything it made.
4. A bucket created without `--versioning` still lands on `ovh-bhs-prod-v1`.

## Roll back

- **Before any customer bucket lands on the versioned backend** (its
  `faas_object_storage_backend_buckets` is 0): restore the backup from step
  1 and converge again.
- **After that,** keep the backend under `backends`: its buckets need it for
  life. Remove it from `versioned_pools` instead. New versioned creates are
  then refused with `409 object_storage_versioning_unavailable`, and
  existing versioned buckets keep working.
- Never roll a registry-loading daemon back to a release older than
  ADR-20261220081023 while the registry has the versioned backend. Remove
  it from the registry first, and only when it holds no buckets.

## Capacity alerts

`FaasObjectStorageVersionedPoolNearlyFull` (over 80% for 30 minutes) and
`FaasObjectStorageVersionedPoolFull` (no room, so versioned and Object Lock
creates answer `503 object_storage_region_full`) cover only the versioned
pool; plain buckets are unaffected. Raise `max_buckets` on the versioned
backend as long as the two backends together stay below the project quota
(1,000; keep about 50 spare), or move ceiling from `ovh-bhs-prod-v1` if it
has room. Past that, add a second always-versioned backend in a new OVH
project to `versioned_pools`; a pool with several backends needs
`max_buckets` on each and the same driver, Object Lock settings and origins.
