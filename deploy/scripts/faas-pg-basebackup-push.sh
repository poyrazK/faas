#!/usr/bin/env bash
# Copy every completed basebackup off-host, verify the remote bytes, then
# keep only the newest local recovery points. The remote backend owns its
# longer lifecycle; local deletion never propagates back to it.
#
# Basebackups hold the whole control-plane database. When the remote is an
# rclone `crypt` remote the bytes are encrypted before they leave the host
# and `cryptcheck` verifies them; FAAS_OFF_HOST_BACKUP_REQUIRE_ENCRYPTION=1
# refuses any other remote type (docs/runbooks/PostgresBackup.md).

set -euo pipefail

src="${FAAS_PG_BASEBACKUP_ROOT:-/var/lib/pgsql/basebackup}"
state_root="${FAAS_PG_BACKUP_STATE_ROOT:-/var/lib/faas/backup-state}"
config="${FAAS_OFF_HOST_BACKUP_RCLONE_CONFIG:-/etc/faas/secrets/storage-box/rclone.conf}"
remote="${OFF_HOST_BACKUP_REMOTE:-offhostbox}"
path="${OFF_HOST_BACKUP_BASEBACKUP_PATH:-faas-pg-basebackup}"
keep="${FAAS_PG_LOCAL_BASEBACKUP_KEEP:-2}"
rclone_bin="${FAAS_RCLONE_BIN:-rclone}"
require_encryption="${FAAS_OFF_HOST_BACKUP_REQUIRE_ENCRYPTION:-0}"

fail() { echo "faas-pg-basebackup-push: $*" >&2; exit 1; }
# remote_type prints the backend `type` of section [$2] in rclone config $1.
remote_type() {
  awk -v want="[$2]" '
    /^[[:space:]]*\[/ { in_section = ($0 == want); next }
    in_section && /^[[:space:]]*type[[:space:]]*=/ {
      sub(/^[[:space:]]*type[[:space:]]*=[[:space:]]*/, ""); sub(/[[:space:]]+$/, ""); print; exit
    }' "$1"
}
# A disabled push uploads nothing, so it must not leave an earlier
# "encrypted" marker behind for apid_pg_backup_offhost_encrypted.
disabled() { rm -f -- "$state_root/basebackup-push-encryption"; echo "off-host backup disabled: $*" >&2; exit 0; }
[[ -r "$config" ]] || disabled "credential not installed"
grep -Fqx "[$remote]" "$config" || disabled "$remote remote not configured"
[[ -d "$src" ]] || fail "basebackup root missing: $src"
[[ "$keep" =~ ^[1-9][0-9]*$ ]] || fail "FAAS_PG_LOCAL_BASEBACKUP_KEEP must be >= 1"
[[ "$require_encryption" == 0 || "$require_encryption" == 1 ]] \
  || fail "FAAS_OFF_HOST_BACKUP_REQUIRE_ENCRYPTION must be 0 or 1"

# A crypt remote shares no hash with the local files, so plain `check`
# would compare sizes only; cryptcheck compares the uploaded ciphertext's
# hash with the local file encrypted under the same nonce. For a local
# source rclone computes the ciphertext MD5 before uploading and stores it
# as X-Amz-Meta-Md5chksum, so multipart objects have a hash too (checked
# with rclone v1.60.1, the production version).
type="$(remote_type "$config" "$remote")"
if [[ "$type" == crypt ]]; then
  encryption=encrypted
  verify=cryptcheck
else
  encryption=plaintext
  verify=check
  if [[ "$require_encryption" == 1 ]]; then
    rm -f -- "$state_root/basebackup-push-encryption"
    fail "remote [$remote] is type '${type:-unknown}', not crypt; refusing to upload a plaintext basebackup"
  fi
  echo "faas-pg-basebackup-push: WARNING: remote [$remote] is type '${type:-unknown}', not crypt; basebackups leave the host unencrypted" >&2
fi
# WAL leaves through archive_command and the postgres-readable copy of the
# config, which Ansible refreshes separately and can lag. If that copy is not
# crypt and WAL is not withheld, part of the off-host copy is plaintext even
# when this push encrypts, so the marker says so.
wal_config="${FAAS_PG_WAL_RCLONE_CONFIG:-/var/lib/pgsql/backup-rclone.conf}"
wal_withheld="${FAAS_PG_WAL_WITHHELD_MARKER:-/var/lib/pgsql/offhost-wal-withheld}"
if [[ -r "$wal_config" && ! -e "$wal_withheld" ]] && grep -Fqx "[$remote]" "$wal_config"; then
  wal_type="$(remote_type "$wal_config" "$remote")"
  if [[ "$wal_type" != crypt ]]; then
    encryption=plaintext
    echo "faas-pg-basebackup-push: WARNING: archive_command sends WAL through $wal_config, where [$remote] is type '${wal_type:-unknown}', not crypt; WAL leaves the host unencrypted" >&2
  fi
fi

# Record what is about to leave the host before uploading, so a copy that
# lands but fails verification still reports its encryption truthfully.
mkdir -p "$state_root"
printf '%s\n' "$encryption" >"$state_root/basebackup-push-encryption"
chmod 0644 "$state_root/basebackup-push-encryption"

backups=()
while IFS= read -r backup; do
  backups+=("$backup")
done < <(find "$src" -mindepth 1 -maxdepth 1 -type d -name 'basebackup-*' -print | sort)
((${#backups[@]} > 0)) || fail "$src has no completed basebackup"
for backup in "${backups[@]}"; do
  [[ -s "$backup/base.tar.gz" ]] || fail "base archive missing: $backup/base.tar.gz"
  [[ -s "$backup/backup_manifest" ]] || fail "backup manifest missing: $backup/backup_manifest"
done

# A host's private age identity never leaves the host. The M8 restore drill
# used to stamp host.age into the newest basebackup, and this push copied it
# off-host with the backup. Scrub any stamped copy, and keep the names out of
# the copy and its verification in case one appears between the two.
for backup in "${backups[@]}"; do
  rm -f -- "$backup/host.age" "$backup/host.age.pub" "$backup/host.age.sha256"
done
identity_exclude=(--exclude 'host.age' --exclude 'host.age.pub' --exclude 'host.age.sha256')

"$rclone_bin" copy "$src" "$remote:$path" "${identity_exclude[@]}" --config="$config" --stats=0 --quiet
"$rclone_bin" "$verify" "$src" "$remote:$path" "${identity_exclude[@]}" --config="$config" --one-way --checkers=16 --quiet \
  || fail "off-host verification failed; local basebackups left intact"

remove_count=$((${#backups[@]} - keep))
if ((remove_count > 0)); then
  for ((i = 0; i < remove_count; i++)); do
    rm -rf -- "${backups[$i]}"
  done
else
  remove_count=0
fi

mkdir -p "$state_root"
date -u +%FT%TZ >"$state_root/basebackup-push-success"
chmod 0644 "$state_root/basebackup-push-success"
echo "faas-pg-basebackup-push: verified ${#backups[@]} $encryption backup(s) off-host; pruned $remove_count local backup(s)"
