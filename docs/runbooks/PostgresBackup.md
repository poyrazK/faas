# PostgresBackup — Provider-neutral off-host Postgres backup

Spec §14 M8 + issue #250. Closes the "single-disk backup" gap that
the M8 restore drill (deploy/scripts/faas-m8-restore-drill.sh)
left open — the drill proves a local restore works, but a host
loss wipes both `/var/lib/pgsql/data/` AND `/var/lib/pgsql/archive/`
AND `/var/lib/pgsql/basebackup/`. A provider-neutral object store is the
off-host recovery source.

## Context

| Layer | Local path | Off-host replica |
|---|---|---|
| Cluster data | `/var/lib/pgsql/data` | n/a (live) |
| WAL archive | `/var/lib/pgsql/archive/` | `offhostbox:faas-pg-wal/` |
| Basebackup | `/var/lib/pgsql/basebackup/` | `offhostbox:faas-pg-basebackup/` |

- **Continuous WAL**: `archive_command` stores every WAL segment
  locally first, then best-effort sends it via `rclone copyto`; a
  transient remote failure cannot stall WAL recycling.
- **Nightly basebackup**: `faas-pg-basebackup.timer` fires at 03:00 UTC;
  `faas-pg-basebackup-push.timer` fires at 03:30 UTC, copies and verifies
  every completed backup, then keeps the newest two local recovery points.
  Remote retention is controlled by the object-store lifecycle policy:
  14 days of base backups, 16 of WAL (see "Remote retention").
- **Bounded local WAL**: `faas-pg-wal-prune.timer` runs hourly. It derives
  the recovery boundary from the oldest retained basebackup, copies every
  deletion candidate off-host, verifies the bytes, and only then removes
  local WAL preceding that boundary. The first run after each basebackup
  verifies a day of WAL (about 24 GB). The unit caps its reads at 16 MB/s
  and its page cache at 512 MB so it cannot starve PostgreSQL of the disk
  it shares; that run takes about 25 minutes.
- **RPO in steady state**: `archive_timeout = 60s` (ADR-1344) forces a
  WAL segment switch at least once a minute, so the off-host copy is at
  most about a minute plus the push time behind. Before that setting a
  quiet server could hold committed WAL in an unfinished segment
  indefinitely. A failed rclone push still produces a successful local
  archive, so PG WAL recycling is never blocked; the hourly prune copies
  the gap off-host later, and `PgWalOffHostPushStale` fires if no push
  has succeeded for 15 minutes.
- **Archiving health**: `faas-postgres-connection-metrics` exports
  `pg_stat_archiver` (`faas_postgres_wal_*`) and the time of the last
  successful off-host push
  (`faas_postgres_offhost_wal_last_success_timestamp_seconds`, from the
  `/var/lib/pgsql/archive/.offhost-last-success` marker that
  `archive_command` touches). `PgWalArchiveStalled` fires when no segment
  has been archived locally for ten minutes.
- **Encryption**: basebackups and WAL are a full copy of the control-plane
  database. `offhostbox` must be an rclone `crypt` remote, so both are
  encrypted on the host before upload; the object-store provider and anyone
  holding only the bucket credentials see ciphertext. See
  [Encrypting the off-host copy](#encrypting-the-off-host-copy).

## Preconditions

- `/etc/faas/secrets/storage-box/rclone.conf` exists, mode `0400
  root:root` (issue #250 fail-closed assert). It defines the
  provider-specific endpoint under the stable `offhostbox` alias.
- `rclone` is on PATH (`apt install rclone` — handled by the
  `postgres_backup` ansible role).
- The configured object-store identity has read+write to `faas-pg-wal/` and
  `faas-pg-basebackup/`.

Before a control-plane rollout, run the namespace contract preflight. It is
read-only and fails if the effective PostgreSQL archive command or either
systemd backup unit points at a different remote or logical path:

```bash
sudo /usr/local/lib/faas/faas-pg-backup-contract-preflight.sh
```

The checked-in sources can be audited without a host or credentials:

```bash
bash deploy/scripts/faas-pg-backup-contract-preflight.sh --static
```

## Procedure

### Immediate push (one-shot)

```bash
sudo systemctl start faas-pg-basebackup-push.service
sudo journalctl -u faas-pg-basebackup-push.service -n 100
```

### Scheduled push (timer)

```bash
systemctl list-timers --all | grep faas-pg-basebackup
# Expect:
#   Tue 2026-08-04 03:30:00 UTC  faas-pg-basebackup-push.timer
#   Tue 2026-08-04 03:00:00 UTC  faas-pg-basebackup.timer
```

### T-7 restore verify (issue #250 acceptance)

```bash
sudo bash deploy/scripts/pg-restore-verify.sh
```

Pulls the newest basebackup from the off-host store, restores it
into a throwaway PG instance under `/var/lib/pgsql/restore-test/`
on port 5433, replays WAL via `rclone cat`, and asserts
`count(*)` on `accounts` / `apps` / `instances` matches the live
cluster within 5%. Before recovery starts, the verifier copies PostgreSQL's
recovery-sensitive integer limits from the live primary into the throwaway
configuration. Its exit trap stops the isolated server and removes both the
staging and data directories after success or failure.

### Local round-trip (M8 baseline — still required)

```bash
sudo make backup-restore-drill-preflight
sudo make backup-restore-drill
```

The preflight validates the latest backup archive, PostgreSQL, the database
migration ledger, the role's active FaaS services, host-identity consistency,
and a configurable recovery app URL. It does not stop services or modify files.

The full command is destructive: it deliberately stops the FaaS daemons that
were active on this role, captures exact row counts, forces and waits for a
quiesced WAL archive boundary, stops PostgreSQL, and wipes the live
PostgreSQL data directory, extracts tar-format `base.tar.gz` and the optional
`pg_wal.tar.gz` member, replays archived WAL, checks promotion and schema
migrations, compares the `accounts`, `apps`, and healthy-instance row counts
with the quiesced pre-crash values, and probes the recovery app. Set
`FAAS_DRILL_APP_URL=https://<healthy-app>.gregale.dev/` for split deployments.
When the script is staged outside a Git checkout, also set
`FAAS_DRILL_COMMIT=<40-character-source-commit>` so the evidence identifies
the exact reviewed script.
This public probe measures full recovery only; it is outside the platform-only
snapshot restore SLO of p95 below 350 ms. The script writes a dated PASS or
FAIL record under `docs/drills/`; an M8 sign-off PR must carry the `m8-done`
label only when that record is a committed PASS from the last 30 days.

## Validation matrix

| Signal | Healthy value | How to read |
|---|---|---|
| `apid_pg_backup_last_pushed_seconds` | Unix timestamp within 26h | `curl -fsS http://127.0.0.1:9101/metrics \| grep '^apid_pg_backup_last_pushed_seconds'` |
| `apid_pg_wal_prune_last_success_timestamp_seconds` | Unix timestamp within 2h | same metrics endpoint |
| `apid_pg_wal_archive_oldest_age_seconds` | below 3 days (24–48 h with two retained basebackups) | same metrics endpoint |
| `apid_pg_wal_archive_bytes` | about 20 GiB per retained day (one-minute `archive_timeout`) | same metrics endpoint |
| `apid_pg_backup_offhost_encrypted` | `1` | same metrics endpoint; `0` = last push went out in plaintext |
| Remote basebackup count | at least local count | `rclone lsd offhostbox:faas-pg-basebackup --config /etc/faas/secrets/storage-box/rclone.conf \| wc -l` vs `ls /var/lib/pgsql/basebackup \| wc -l` |
| Remote `du` vs local `$PG_BB_ROOT` | ±10% | provider-side storage UI |
| `archive_command` line | local copy followed by best-effort `rclone copyto` to `offhostbox:` | `grep ^archive_command /etc/postgresql/15/main/postgresql.conf` |
| Bucket lifecycle | the rules in `deploy/backup-lifecycle/` | `gcloud storage buckets describe gs://<bucket> --format='json(lifecycle_config)'` or `aws s3api get-bucket-lifecycle-configuration` |

## Rollback

1. Stop the push timer: `sudo systemctl disable --now
   faas-pg-basebackup-push.timer`.
2. Revert `archive_command` to the local-only baseline:
   ```bash
   sudo sed -i "s|^archive_command = .*|archive_command = 'cp %p /var/lib/pgsql/archive/%f'|" \
     /etc/postgresql/15/main/postgresql.conf
   sudo systemctl reload postgresql
   ```
3. Disable local pruning: `sudo systemctl disable --now faas-pg-wal-prune.timer`.

The push is additive; reverting is two `systemctl` commands +
one `sed` rewrite.

## Escalation

| Symptom | Page? | First action |
|---|---|---|
| basebackup timestamp missing or older than 26h | warn (ADR-1236; review the warn route daily) | inspect `faas-pg-basebackup-push.service`; check the configured rclone identity and destination |
| WAL prune timestamp missing or older than 2h | warn | run the dry-run below and inspect `faas-pg-wal-prune.service` |
| oldest local WAL segment older than 3 days (`PgWalArchiveLarge`) | warn | verify off-host reachability, the basebackup push and the retained basebackup boundary |
| `PgBackupOffHostPlaintext` | warn | `offhostbox` is not a crypt remote; follow [Encrypting the off-host copy](#encrypting-the-off-host-copy) |
| push/prune log `not crypt; refusing` | via `PgBackupStale` / `PgWalPruneStale` | `off_host_backup_require_encryption` is on but the installed `rclone.conf` lost its crypt remote; reinstall the sealed envelope, never turn the requirement off to get a push through |
| `archive_command` line shows old `cp` | warn | the operator has not converged the PostgreSQL role; re-run the control-plane bootstrap target |
| T-7 row-count ratio < 0.95 | page | the restore is partial — check `rclone cat offhostbox:faas-pg-wal/` returns the right segment; check `recovery.signal` + `restore_command` are in the throwaway postgresql.conf |

## Acceptance

The standing gate for production Tier 1 is:

```bash
sudo systemctl start faas-pg-basebackup-push.service && \
  sudo bash deploy/scripts/pg-restore-verify.sh
```

Both must pass within 30 min wall-clock for the off-host backup to
be considered healthy.

## WAL retention operations

Preview exactly what is eligible without deleting anything:

```bash
sudo -u root /usr/local/lib/faas/faas-pg-wal-prune.sh
```

Apply the same calculation and deletion only after its off-host copy and
byte check pass:

```bash
sudo systemctl start faas-pg-wal-prune.service
sudo journalctl -u faas-pg-wal-prune.service -n 100 --no-pager
```

If remote verification fails, stop the timer and repair access to the remote.
Do not manually delete `/var/lib/pgsql/archive` files. The pruner deliberately
fails before the first unlink when any candidate is missing or differs.

## Remote retention

The bucket's lifecycle policy is the only thing that deletes off-host
recovery points (ADR-20261118203000). It expires:

- base backups (`faas-pg-basebackup/`) and control-plane state bundles
  (`faas-cp-state/`) after 14 days;
- WAL (`faas-pg-wal/`) after 16 days, two days after the oldest base
  backup it can replay onto;
- unfinished multipart uploads after 2 days.

The policy is checked in under `deploy/backup-lifecycle/`. The hosts
push with an append-only identity and cannot delete, so an operator
applies it with their own credentials whenever a backup bucket is
provisioned. A bucket without it grows by about 25 GB a day, almost all
of it WAL.

Before applying it to a bucket that already holds backups, confirm last
night's base backup was pushed and verified:
`apid_pg_backup_last_pushed_seconds` is within 26 hours and
`PgBaseBackupFailed` is not firing. Within about a day the policy
deletes everything outside the window and leaves 14 nightly recovery
points.

Apply on Google Cloud Storage:

```bash
gcloud storage buckets update gs://<bucket> --lifecycle-file=deploy/backup-lifecycle/gcs.json
```

Apply on an S3-compatible store (OVHcloud's endpoint is
`https://s3.<region>.io.cloud.ovh.net`):

```bash
aws s3api put-bucket-lifecycle-configuration --endpoint-url https://s3.bhs.io.cloud.ovh.net --bucket <bucket> --lifecycle-configuration file://deploy/backup-lifecycle/s3.json
```

OVHcloud refuses a lifecycle configuration while bucket versioning is
suspended. Leave versioning off or enabled.

Check that it is in place. Expect the rules from the checked-in file;
an empty result means nothing is ever deleted:

```bash
gcloud storage buckets describe gs://<bucket> --format='json(lifecycle_config)'
```

```bash
aws s3api get-bucket-lifecycle-configuration --endpoint-url https://s3.bhs.io.cloud.ovh.net --bucket <bucket>
```

**When backups stop.** If no new base backup has been verified for a
week, remove the policy until a fresh one is, so the last good recovery
points do not expire:

```bash
gcloud storage buckets update gs://<bucket> --clear-lifecycle
```

```bash
aws s3api delete-bucket-lifecycle --endpoint-url https://s3.bhs.io.cloud.ovh.net --bucket <bucket>
```

**Getting back an expired object.** On GCS, objects the lifecycle
deleted stay restorable for the bucket's soft-delete window (7 days on
production):

```bash
gcloud storage ls --soft-deleted 'gs://<bucket>/faas-pg-basebackup/**'
```

```bash
gcloud storage restore 'gs://<bucket>/<object>#<generation>'
```

An unversioned S3 bucket keeps nothing after expiry.

## Encrypting the off-host copy

The push and the WAL prune read the backend type of `[offhostbox]` in the
rclone config. With `type = crypt` they verify uploads with `rclone
cryptcheck` (plain `check` has no hash in common with a crypt remote and
would compare sizes only) and the push records `encrypted` for
`apid_pg_backup_offhost_encrypted`. With
`off_host_backup_require_encryption: true`
(`group_vars/control_plane/off_host_backup.yml`) both refuse any other
type before uploading anything. Restore (`pg-restore-verify.sh`, its
`restore_command`) already reads through `offhostbox`, so it decrypts
without changes.

The crypt keys are the only way to read the backups. Losing them loses
every off-host recovery point, so escrow them before the first encrypted
push.

1. **Generate the keys** on an operator machine, never on the fleet:

   ```bash
   pw="$(openssl rand -base64 48)"; salt="$(openssl rand -base64 48)"
   printf 'password=%s\npassword2=%s\n' "$pw" "$salt" \
     | age -r <recipient> [-r <recipient> ...] > pg-backup-crypt-keys.age
   ```

   Use the same operator recipients as `disk_encryption.recovery_recipients`
   in the manifest. Store `pg-backup-crypt-keys.age` off-fleet (operator
   password manager) and confirm one operator can decrypt it.

2. **Add the crypt layer** to the operator's copy of `rclone.conf`. Keep the
   S3 section under a new name and make `offhostbox` a crypt remote over the
   bucket root:

   ```ini
   [offhostbox-s3]
   type = s3
   # ... endpoint and credentials unchanged ...

   [offhostbox]
   type = crypt
   remote = offhostbox-s3:<bucket>
   filename_encryption = off
   directory_name_encryption = false
   password = <rclone obscure "$pw">
   password2 = <rclone obscure "$salt">
   ```

   Contents are encrypted (XSalsa20-Poly1305 per 64 KiB block). File names
   carry only WAL segment names and backup timestamps, so they stay readable
   and gain a `.bin` suffix (`filename_encryption = off`). Encrypted objects
   therefore stay under `faas-pg-basebackup/` and `faas-pg-wal/`, where the
   [lifecycle policy](#remote-retention) expires them. Through `offhostbox`
   rclone reads only `.bin` objects and skips the older plaintext files, but
   directory names pass through: an old plaintext basebackup directory still
   lists, and looks empty. `pg-restore-verify.sh` always restores the newest
   directory, which is encrypted once step 4's push has run; until then it
   fails with "no base.tar.gz" rather than testing an older backup.

   `cryptcheck` opens every object it verifies to read its nonce (a ranged
   GET each). On OVHcloud that is ordinary request volume. On the old GCS
   bucket it would trip `deploy/gcp/backup-bulk-read-alert.json` (more than
   100 reads in five minutes) on every push and prune; do not put a crypt
   remote in front of GCS without first deciding how that alert should treat
   the writer identity's verification reads.

3. **Install it**: seal the new `rclone.conf` to the host's `host.age`
   recipient, copy it to `/root/rclone.conf.age` and run
   `sudo gregalectl backup unseal-rclone --force`. Re-run the
   `postgres_backup` role (control-plane converge) so
   `/var/lib/pgsql/backup-rclone.conf` is refreshed from it.

   The control-plane state backup (`faas-cp-state-backup`) pushes through
   the same remote, so its bundles are encrypted too, and it verifies them
   with `cryptcheck`. A later key rotation with
   `deploy/ovh/install-s3-key.sh rclone` replaces only `[offhostbox-s3]` and
   keeps the crypt layer.

4. **Seed the encrypted copy** so it holds a complete chain on its own:

   ```bash
   sudo systemctl start faas-pg-basebackup.service
   sudo /usr/local/lib/faas/faas-rclone-backup-identity.py copy /var/lib/pgsql/archive offhostbox:faas-pg-wal \
     --config=/var/lib/pgsql/backup-rclone.conf --stats=0
   sudo systemctl start faas-pg-basebackup-push.service
   sudo journalctl -u faas-pg-basebackup-push.service -n 20 --no-pager   # "... encrypted backup(s) off-host"
   ```

   Check `apid_pg_backup_offhost_encrypted 1`, then prove a restore from the
   encrypted copy: `sudo bash deploy/scripts/pg-restore-verify.sh`.

5. **Require it**: set `off_host_backup_require_encryption: true`, converge,
   and run `sudo /usr/local/lib/faas/faas-pg-backup-contract-preflight.sh`.
   The converge refuses the requirement while the installed
   `/etc/faas/secrets/storage-box/rclone.conf` is not crypt, because
   withheld WAL would then grow the local archive (~20 GiB a day) until the
   disk fills. From then on the push and the prune refuse a non-crypt
   remote. When the runtime copy `/var/lib/pgsql/backup-rclone.conf` is
   still not crypt (a refresh that failed), the
   `postgres_backup` role writes `/var/lib/pgsql/offhost-wal-withheld` and
   `archive_command` keeps WAL local instead of uploading plaintext.
   `PgWalOffHostPushStale` fires within 15 minutes, the prune fails its
   refusal (`PgWalPruneStale`), and the push stops (`PgBackupStale`).
   Reinstall the crypt `rclone.conf` and converge; the role removes the
   marker. Never turn the requirement off to get WAL out.

6. **Let the plaintext copies expire.** The lifecycle policy removes the
   old plaintext base backups after 14 days and WAL after 16, the same as
   encrypted ones. Until then they are the bucket's only copy of older
   recovery points, readable only through `offhostbox-s3`. If the policy is
   not applied to the bucket, apply it first ([Remote retention](#remote-retention)).
   An unversioned S3 bucket keeps nothing after expiry.

## Refs

- Spec §14 M8 row.
- `deploy/scripts/faas-m8-restore-drill.sh` — local-disk sibling.
- `deploy/ansible/roles/postgres_backup/tasks/main.yml` — installer.
- `deploy/systemd/faas-pg-basebackup-push.{service,timer}` — push unit pair.
- `deploy/scripts/faas-pg-wal-prune.sh` — verified local WAL retention.
- `pkg/wire/metrics.go` — backup and WAL-retention gauges.
- ADR-056 — design rationale.
- ADR-20261118203000 and `deploy/backup-lifecycle/` — remote retention.
