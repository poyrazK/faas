# FaasObjectStorage

Alerts: `FaasObjectStorageProviderRefusingCredentials`,
`FaasObjectStorageBucketOperationsStalled`, `FaasObjectStorageMultipartRecoveryBacklog`,
`FaasObjectStorageMultipartRecoveryObservationStale`, `FaasObjectStorageInventoryFailing`,
`FaasObjectStorageInventorySweepStopped`, `FaasObjectStorageInventoryBacklog`,
`FaasObjectStorageInventoryQuietBacklog`, `FaasObjectStorageInventoryDrift`,
`FaasS3GatewayErrorRateHigh`,
`FaasObjectStorageUsageExportStale`, `FaasObjectStorageRegionNearlyFull`,
`FaasObjectStorageRegionFull`, `FaasS3GatewayReadUsageFlushFailing`,
`FaasPublicObjectReadUsageFlushFailing`, `FaasS3GatewayPortShareSaturated`,
`FaasS3GatewayDown`, `FaasComputeObjectGatewayDown`,
`FaasComputeObjectGatewayConnectorDisconnected`, `FaasComputeObjectGatewayUnavailable`.
Sources: apid's inventory sweep (`pkg/apid/object/storage_accounting.go`),
`s3-gatewayd` (`pkg/s3gateway`), apid's provider usage exporter
(`pkg/apid/object/usage_export.go`), and public bucket reads in `gatewayd-public`
(`pkg/objectstorage/public_read.go`).
Metrics: `faas_object_storage_provider_refusing_credentials`,
`faas_object_storage_recovery_attempts_total{operation,outcome}`,
`faas_object_storage_inventory_scans_total{outcome}`,
`faas_object_storage_inventory_sweep_last_success_timestamp_seconds`,
`faas_object_storage_inventory_due_buckets`,
`faas_object_storage_inventory_oldest_observation_age_seconds{class}`,
`faas_object_storage_inventory_drift_total{direction}`,
`faas_object_storage_inventory_provider_requests_total`,
`s3_gateway_ops_total{op="s3_request",code}`,
`faas_object_storage_usage_export_last_success_timestamp_seconds{backend}`,
`faas_object_storage_backend_buckets{region,backend}`,
`faas_object_storage_backend_bucket_limit{region,backend}`,
`faas_object_storage_region_full{region}`,
`s3_gateway_read_admission_decisions_total{source}`,
`s3_gateway_read_usage_flushes_total{outcome}`,
`s3_gateway_org_access_checks_total{source}`,
`s3_gateway_credential_resolutions_total{source}`,
`gatewayd_public_object_read_admission_decisions_total{source}`,
`gatewayd_public_object_read_usage_flushes_total{outcome}`,
`s3_gateway_transfer_bytes_total{direction}`,
`s3_gateway_transfer_throttled_seconds_total{direction}`,
`s3_gateway_transfer_limit_bytes_per_second`,
`gatewayd_public_object_transfer_{bytes_total,throttled_seconds_total,limit_bytes_per_second}`,
`up{job="s3-gatewayd-compute"}`, `up{job="cloudflared-s3"}`,
`cloudflared_tunnel_ha_connections{job="cloudflared-s3"}`.
Decision records: [ADR 20261023223000](../adr/20261023223000-object-storage-bucket-scoped-availability.md),
[ADR 20261030100835](../adr/20261030100835-object-storage-resumable-inventory.md) (resumable inventory),
[ADR 20261110151628](../adr/20261110151628-object-inventory-follows-activity.md) (sweep scheduling, backlog, quiet buckets),
[ADR 20261029174627](../adr/20261029174627-object-storage-backend-pools.md) (bucket placement),
[ADR 20261030075301](../adr/20261030075301-object-storage-reads-off-the-database.md) (cached read admission),
[ADR 20261031122757](../adr/20261031122757-s3-gateway-on-compute-nodes.md) (gateway on compute nodes, port share).
Severity: warn, except `FaasComputeObjectGatewayUnavailable`, which pages.

## Roll out signed part downloads

Keep `FAAS_OBJECT_STORAGE_SIGNED_PART_DOWNLOADS_ENABLED` at its default of
`0` during a mixed-version rollout. Once every S3 gateway serving the public
endpoint and any owned nodes serving part reads are upgraded, set it to `1`
in an apid systemd drop-in on each API host and restart apid.
The download plan, single-part signing, and batch signing endpoints then
accept requests for eligible placements. Ordinary object downloads work while
the flag is off.

Before rolling a gateway back to a version that predates signed part downloads,
turn the flag off on every apid host and restart apid. Allow up to 15 minutes for
issued URLs to expire before the rollback.

## Multipart recovery backlog

Use the alert's `backend` label to filter the recorded metrics.

- `faas_object_storage_multipart_recovery:backend_due_uploads` counts uploads
  eligible for recovery.
- `faas_object_storage_multipart_recovery:backend_waiting_for_slot_uploads`
  counts due uploads waiting behind a live backend slot lease.
- `faas_object_storage_multipart_recovery:backend_slot_busy` reports whether
  the shared slot has a live lease.
- `faas_object_storage_multipart_recovery:backend_oldest_due_seconds` reports
  the oldest eligible upload's wait.

An old queue behind a busy slot points to slow or repeated recovery attempts.
For an old queue without an active worker, check the backend cooldown in the
operator queue and look for scheduling or claim failures in apid logs. The
backlog alert fires after the oldest wait exceeds five minutes for five
consecutive minutes.

The rules use the newest successful observation per backend across apid
replicas and omit samples older than two minutes. The stale observation alert
fires when the backend has no fresh observation for two consecutive minutes.
Check apid for `multipart recovery backlog observation failed` and verify its
PostgreSQL connection and database pool.

`FaasObjectStorageMultipartRecoveryRetryStalled` warns when the oldest
unresolved failure on a backend is over 15 minutes old for two consecutive
minutes. The age includes scheduled backoff and time spent in a retry. It is
measured from the current operation's first recorded failure. For uploads
already in backoff at rollout, the latest recorded failure supplies the
starting time.

The alert includes the operation and latest error code. Check apid logs for
`object storage multipart operation deferred` or
`object storage multipart completion deferred` and compare their error codes
and retry intervals. For `configuration`, check the backend registration and
provider configuration. For `cleanup_pending`, check whether outstanding
part transfers are still draining. The recorded
`faas_object_storage_multipart_recovery:backend_oldest_failure_seconds`
metric includes the same operation and error code.

Use an enrolled operator session to inspect the backend named in the alert.
The queue shows the Gregale upload ID, operation, first failure, next attempt,
and current upload lease. Use `--offset` with the returned `next_offset`
to see another page.

```sh
gregalectl object-storage multipart-recovery --backend "$BACKEND_ID"
```

After fixing a configuration or temporary provider failure, use the
operation and exact retry time from that output to advance one retry. Refresh
operator MFA step-up before making the change.

```sh
gregalectl object-storage retry-multipart --upload-id "$UPLOAD_ID" \
  --operation "$OPERATION" --expected-retry-at "$RETRY_AT" \
  --reason provider_config_repaired --yes
```

The worker takes the upload through its normal lease and settlement checks.
A changed retry schedule, an active upload lease, or outstanding part
transfers prevent the change. The successful schedule change records the
operator and reason in the audit log.

When a native S3 backend answers multipart recovery with `SlowDown`, the
queue shows `cooldown_until` and `cooldown_reason=provider_throttled`.
The recovery worker uses a 30-second cooldown when the response supplies no
usable retry interval and caps provider intervals at two minutes. The
deadline is shared across replicas. Advancing an individual upload's retry
time leaves the backend deadline in force. Once it expires, one worker can
claim the shared slot and try again.

## Symptom

- **Control-plane gateway down.** `FaasS3GatewayDown`: Prometheus cannot
  scrape `faas-s3-gatewayd` on the control plane (`127.0.0.1:9096`), and every
  request to `s3.<domain>` fails. Check `systemctl status faas-s3-gatewayd`
  and its journal, then restart it. Prometheus scrapes the gateway whenever
  its unit exists, managed by the manifest or not; before 2026-11-10 only a
  managed gateway was scraped, so production-us's gateway alerts never fired.
- **Provider refusing credentials.** A provider answered 401/403 to a bucket
  operation. apid withdraws object storage for an hour: capabilities report
  it off, `gregale feature list` shows it disabled, and bucket creates answer
  `503 object_storage_unavailable`. On 2026-11-02 the cause was a storage
  project billed to a closed billing account.
- **Bucket operations stalled.** Creates or deletes keep retrying and none
  succeed. Customers see buckets stuck in `provisioning` or `deleting`.
- **Inventory failing.** Customers see `503 Object storage accounting is
  temporarily unavailable` on one bucket while the account's other buckets
  work. A bucket needs a successful inventory every 900 s, or a listing that
  is still advancing and an inventory under an hour old.
- **Inventory sweep stopped.** No sweep has completed for 10 minutes, so
  every bucket heads for the 900 s limit together and reads and writes start
  answering 503. The sweep runs on its own loop, apart from billing; check
  apid is running and its database pool is not exhausted, then look for
  `object storage inventory sweep failed` in apid's log.
- **Inventory backlog.** Sweeps complete, but the oldest inventory that
  admission still needs is over 600 s old, so the sweep is falling behind:
  that bucket answers 503 at 900 s. Buckets held by a versioning, Object Lock
  or capacity change, and buckets listing within the 5-minute progress
  window, are left out of the age. Compare
  `faas_object_storage_inventory_due_buckets` with the sweep's rate
  (`rate(faas_object_storage_inventory_scans_total[5m])`) and its listing
  pages (`rate(faas_object_storage_inventory_provider_requests_total[5m])`):
  a growing backlog with steady scans means more buckets than one sweep
  keeps fresh; scans that slowed point at provider listing latency. One
  sweep keeps about 32,000 one-page buckets fresh at 200 ms per page
  ([evidence](../ops/evidence/20261110-object-inventory-capacity/REPORT.md)).
  With `object_inventory_quiet` on, the age counts an active bucket that was
  quiet on its observation from when it turned active.
- **Quiet bucket inventory.** The `object_inventory_quiet` runtime switch
  (`off`, `shadow`, `on`; gateway-safety accounting only) lets a quiet bucket
  keep its inventory for 24 h: nothing was admitted to it since its last
  listing started (`object_bucket_activity.mutated_at`, stamped by Postgres).
  The sweep verifies a quiet bucket once its observation is 23 h old.
  `FaasObjectStorageInventoryQuietBacklog` means that verification is past
  23.5 h, and the bucket answers 503 at 24 h; check the sweep as for the
  backlog above. `class="quiet"` reads 0 unless the switch is `on`.
  A bucket in all-version accounting is never quiet: every GCS bucket starts
  in it (ADR-20261107214517), so on a GCS-only platform the switch changes
  nothing and `shadow` has nothing to count.
- **Inventory drift.** A quiet bucket's listing counted different bytes or
  keys than the one before it, so something wrote to it without passing
  admission: root on a compute node using the gateway credential, an operator
  in the provider console, or a write path that does not journal itself
  (`object_bucket_mutations`). apid logs `object storage inventory drift on a
  quiet bucket` with the bucket and both counts. Counted with the switch
  `shadow` or `on`. Keep it out of `on` until the cause is understood (if it
  is already `on`, see Recover step 9 before switching back): a
  drifted bucket's capacity and storage bill lag by up to a day.
- **Gateway 5xx.** S3 clients get `ServiceUnavailable` (provider unreachable
  or accounting stale) or `SlowDown` (another delete or write of the same
  key, or an inventory scan of the bucket, is still settling). Both count as
  5xx.
- **Usage export stale.** With provider-report accounting, admission refuses
  transfers on every bucket of that backend once reports exceed
  `max_report_age_seconds`.
- **Read count flushes failing.** `s3-gatewayd`, and `gatewayd-public` for
  public bucket reads, admit `GET`/`HEAD` from a per-bucket decision they
  cache for 2 s and write read counts every second.
  While flushes fail, counts wait in memory; while the decisions cannot be
  refreshed, reads keep working for 30 s and then answer `503`.
- **Region nearly full or full.** Each customer bucket is its own provider
  bucket, and a provider project holds a limited number (OVH: 100, at most
  1,000 on request). Once every backend in a region's `pools` entry reaches
  its `max_buckets`, `CreateBucket` answers `503 object_storage_region_full`.
  Existing buckets keep working.
- **Port share saturated.** A gateway on a compute node paces transfers to
  its share of the node's port (`transfer.max_bytes_per_second`, one budget
  for uploads and downloads). Transfers get slower; none fail. With
  `object_storage.compute_public_reads`, the node's app edge serves public
  bucket reads within its own part of the share
  (`FAAS_PUBLIC_OBJECT_READ_MAX_BYTES_PER_SECOND`,
  `gatewayd_public_object_transfer_*`), and s3-gatewayd keeps the rest.
- **Compute gateway or s3 connector down.** On a cell that runs the gateway
  on its compute nodes, one node's `faas-s3-gatewayd-compute` stopped
  answering its control listener (port 9096), or its s3 tunnel connector
  `faas-cloudflared-s3` is down or holds no tunnel connections. The connector
  is bound to the gateway's unit and leaves the tunnel when it stops;
  Cloudflare sends the node's share to the other connectors. A node whose s3
  tunnel token is not staged keeps its connector inactive and stays in this
  alert.
- **No compute gateway serving (page).** After the cutover (ADR step 6),
  `s3.<domain>` resolves to the s3 tunnel, and no compute node has both its
  gateway answering and its connector connected. Every S3 request fails at
  Cloudflare. Prometheus labels the gateways `s3_endpoint_route="tunnel"`
  only while the control plane's `faas_object_gateway_endpoint_on_tunnel` is
  true, so the page stays silent during the load test pilot.

## Check

0. Provider refusal or stalled operations:
   `journalctl -u faas-apid | grep "object storage operation deferred"` gives
   each bucket's backend, operation and `error_code` (`configuration` is a
   401/403). Then check the provider account itself: credentials, project and
   billing (on GCP: `gcloud billing projects describe <project>`; a closed
   billing account returns 403 on every write).
1. Inventory failures: `journalctl -u faas-apid | grep "object storage inventory failed"`
   lists the bucket and backend IDs and how many pages its listing has. A
   large bucket is listed over several attempts (`outcome="partial"`); its
   progress is in the database:
   `SELECT bucket_id, started_at, progress_at, pages, complete FROM object_storage_inventory_scans ORDER BY started_at;`
   A listing whose `progress_at` is older than 5 minutes is not advancing,
   and its bucket refuses transfers once its last inventory is 900 s old. A
   listing that cannot finish within an hour, or one over 1M keys, starts
   again.
2. Gateway errors: `journalctl -u faas-s3-gatewayd` around the alert window.
   Compare with the provider's status page. Many `SlowDown` answers on one
   bucket mean customer concurrency on the same keys, or an uncertain delete
   holding its key, not an outage.
3. Usage export: `faas_object_storage_usage_exports_total{outcome}` by
   backend, and `journalctl -u faas-apid | grep "usage export"`. A last-success
   time of 0 means the export never ran: apid logs "object storage usage
   exports not configured" with the backend and the missing OVH application
   key, or "object storage usage report directory" when it cannot create the
   report's directory.
4. Read counts: `journalctl -u faas-s3-gatewayd | grep "read usage flush failed"`
   and `s3_gateway_read_admission_decisions_total{source="failed"|"stale"}`
   for database reachability from the gateway;
   `s3_gateway_org_access_checks_total{source="failed"}` for reads under
   organization-fenced credentials. For public reads:
   `journalctl -u faas-gatewayd-public | grep "public read usage flush failed"`
   and `gatewayd_public_object_read_admission_decisions_total`.
5. Capacity: `faas_object_storage_backend_buckets` against
   `faas_object_storage_backend_bucket_limit` per backend, and
   `journalctl -u faas-apid | grep "no backend with room"` for refusals.
6. Port share: `rate(s3_gateway_transfer_bytes_total[5m])` by direction
   against `s3_gateway_transfer_limit_bytes_per_second`, and whether one
   node or every node in the cell is at its share. Public reads served by
   the node's app edge have their own part:
   `gatewayd_public_object_transfer_bytes_total` against
   `gatewayd_public_object_transfer_limit_bytes_per_second`.
7. Compute gateway: on the node, `systemctl status faas-s3-gatewayd-compute
   faas-cloudflared-s3`, `curl -fsS http://127.0.0.1:9096/readyz` and
   `journalctl -u faas-s3-gatewayd-compute -u faas-cloudflared-s3`. A
   connector reported `inactive (dead)` with an unmet condition has no token
   at `/etc/faas/secrets/cloudflared/s3-tunnel-token`.

### Bucket placement headroom

Run `gregalectl object-storage headroom --db-env /etc/faas/sealed.env --json`
on the control plane using the same registry and DB connection as
`object-storage reconcile`. It reads the catalog and shows the configured limit,
used slots and remaining slots for each backend that receives new buckets.
A null limit means the registry has no cap. Compare the configured limit with
the provider quota before adding capacity. The provider can include buckets
outside Gregale's catalog. See [the restore and reconciliation runbook](ObjectStorageRestoreReconcile.md)
if the counts disagree.

For a provider loss or accidental deletion exercise, see the
[object backup and recovery pilot](S3BucketRecovery.md).

## Recover

0. Provider refusal: fix the account (credentials, billing link, project),
   then restart apid on releases before the one-hour refusal lapse, or wait
   up to an hour; the next retry clears the mark.
1. Provider outage: wait for the provider. Do not raise ceilings.
2. One bucket whose listing does not advance: check the provider for that
   bucket's backend first. A listing that fails every page keeps restarting;
   the bucket's transfers recover once one listing completes. A listing
   longer than an hour (about 1M keys at more than 1.5 s per page) never
   completes: ask the customer to split the bucket or delete keys.
3. Usage export: rotate or repair the provider usage credentials in the
   operator config, or move `usage_reports_path` into a directory apid can
   write, then restart `faas-apid`.
4. Read count flushes: restore the gateway's database connection. Counts
   held in memory are written by the next successful flush; a restart
   writes them once before exiting.
5. Region capacity: add a provider project to the region's pool.
   1. Create the OVH Public Cloud project, its two S3 users and keys (the
      bucket-admin user for apid and the gateway user with the policy in
      `deploy/ansible/roles/s3_gateway_service/README.md`), and ask OVH
      support for the project's 1,000-bucket quota.
   2. Add a backend to `/etc/faas/object-storage.json` with a new `id`, the
      project as `namespace`, its own admin and gateway key environment
      variables and `max_buckets` below the quota (950 for 1,000). Its driver, Object Lock,
      encryption algorithms and `allowed_origins` must match the pool's.
   3. Append its `id` to the region's `pools` list. Never reorder or remove
      a backend that still holds buckets; removing it from the pool only
      stops new placements.
   4. Put its keys in the provider environment file, then restart
      `faas-s3-gatewayd` and `faas-gatewayd-public` before `faas-apid`, so
      the gateways know the backend before apid places a bucket on it.
   5. Check `faas_object_storage_backend_bucket_limit` lists the backend and
      `faas_object_storage_region_full` is 0.
   Raising `max_buckets` above the provider's quota does not help: the
   provider then refuses the bucket and it stays in provisioning.
6. Port share: one node at its share while the others are not means
   Cloudflare is sending that node more of the tunnel's traffic; it clears
   as connections spread. Every node at its share means the cell has
   outgrown gateways on compute nodes: start the dedicated gateway machines
   ADR-20261031122757 §7 describes. Do not raise the share above
   `api.ObjectGatewayNodePortSharePercent` to clear the alert; app traffic
   needs the rest of the port.
7. Compute gateway: fix what its journal names (database reachability, the
   storage seal domain, the registry) and `systemctl restart
   faas-s3-gatewayd-compute`; the connector restarts with it. A missing
   token: stage the s3 tunnel's token (root, mode 0600) and `systemctl start
   faas-cloudflared-s3`. Never put the app tunnel's token there: that node
   would answer app hosts on the s3 tunnel.
8. No compute gateway serving: recover one node first, as in step 7; the
   page clears once any node serves. `up{job="s3-gatewayd-compute"}` and
   `cloudflared_tunnel_ha_connections{job="cloudflared-s3"}` show which
   half each node is missing. Every node at once points at what they share:
   the compute database, the storage seal domain, the s3 tunnel itself (its
   token, or the tunnel deleted in Cloudflare). While the control-plane
   gateway is still the fallback (one release after the cutover), point
   `s3.<domain>`'s record back at the control-plane origin and set
   `faas_object_gateway_endpoint_on_tunnel` back to false.
9. Quiet bucket inventory (ADR-20261110151628 step 4): set the runtime
   config `object_inventory_quiet` (operator console, Object storage) to
   `shadow`. apid applies it; a value apid has not applied reads as `off`
   everywhere. After a week, `sum(increase(faas_object_storage_inventory_drift_total[7d]))`
   must still be 0 before it moves to `on`, with the owner's go-ahead.
   Leaving `on` (for `shadow` or `off`) holds every bucket to 900 s again at
   once: each quiet bucket listed longer ago answers 503 until the sweep lists
   it, about 32,000 one-page buckets per 15 minutes. One drifting bucket does
   not need that: its capacity still bounds admitted writes, and only its
   bill lags by up to a day. Leave the switch `on` while you find the writer,
   and step back to `shadow` at a quiet hour only for widespread drift.


## Enroll a backend for guarded dashboard multipart uploads

Apply the fixed multipart conditions migration and upgrade the management API
and recovery workers. Before enabling `conditional_multipart` in a backend
entry of the object-storage registry, run the provider checks against an
isolated account for that backend. The qualification fixture creates and
cleans up disposable buckets.

```sh
FAAS_OBJECT_STORAGE_LIVE_TEST=1 \
FAAS_OBJECT_STORAGE_CONFIG=/path/to/qualification-object-storage.json \
go test ./pkg/objectstorage \
  -run '^TestLiveProviderQualification$/^conditional_writes$/^multipart_completion$' -count=1 -v
```

Check that the multipart subtest ran and passed. It verifies that existing data
survives create collisions and stale replacements, and that an absent key and
a matching ETag accept their respective guarded writes. Enroll the backend
only after those checks pass. Verify that its buckets report
`conditional_multipart: true` in the management bucket catalog.

## Workload credentials failing

`FaasWorkloadObjectCredentialsFailing` fires when apid could not answer more
than 5% of the `POST /v1/workload/object-storage/credentials` requests it
should have answered, for 10 minutes (ADR-20261210085843 amendment 1). The
ratio is `unavailable` over `issued` plus `unavailable`. These requests serve keyless bucket bindings and
`uses:` grants. An app keeps its current 30-minute credential, so nothing
breaks right away, but apps lose bucket access as their credentials expire.

Check:

- `sum by (grant, result) (rate(apid_workload_object_credentials_total[10m]))`.
  `unavailable` with grant `none` means apid could not read the store to
  check the calling instance (those requests answer 503
  `workload_caller_unavailable`); with grant `keyless` or `uses` it means
  apid could not store or seal the credential.
- apid logs for `workload` and `object storage` errors, and Postgres health.
  Issuing writes an `object_storage_workload_credentials` row.
- `canceled` is a client that gave up within 5 seconds; a hung store shows
  as `unavailable` once guest-init's 10-second wait runs past 5 seconds.
- `not_granted`, `bucket_required`, `bucket_not_found`, `limit` (which with
  grant `none` is the account's API request budget), `caller_refused` and
  `canceled` are customer state or callers going away.
  They are left out of the alert. A sudden jump in them after a release
  points at a binding, manifest or token regression rather than at storage.

Recover: fix the store or object-storage outage. Apps fetch a new credential
on their next refresh; nothing needs restarting.
