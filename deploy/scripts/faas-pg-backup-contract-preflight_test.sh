#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PREFLIGHT="$SCRIPT_DIR/faas-pg-backup-contract-preflight.sh"
ROOT="$(cd "$SCRIPT_DIR/../.." && pwd)"

bash -n "$PREFLIGHT"
bash "$PREFLIGHT" --static "$ROOT" >/dev/null

TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

# A WAL prune unit that can read the archive disk unbounded fails the static
# contract: its daily run stalled the control-plane database.
for unbounded in IOReadBandwidthMax MemoryHigh; do
  copy="$TMP/static-$unbounded"
  for rel in deploy/ansible/group_vars/control_plane/off_host_backup.yml \
    deploy/ansible/roles/postgres/tasks/main.yml deploy/ansible/roles/postgres_backup/tasks/main.yml \
    deploy/scripts/pg-restore-verify.sh deploy/scripts/faas-pg-basebackup-push.sh \
    deploy/scripts/faas-pg-wal-prune.sh deploy/scripts/faas-rclone-backup-identity.py \
    deploy/systemd/faas-pg-basebackup-push.service deploy/systemd/faas-pg-wal-prune.service; do
    mkdir -p "$(dirname "$copy/$rel")"
    cp "$ROOT/$rel" "$copy/$rel"
  done
  grep -v "^${unbounded}=" "$ROOT/deploy/systemd/faas-pg-wal-prune.service" >"$copy/deploy/systemd/faas-pg-wal-prune.service"
  if bash "$PREFLIGHT" --static "$copy" >/dev/null 2>&1; then
    echo "expected a WAL prune unit without ${unbounded} to fail the static contract" >&2
    exit 1
  fi
done
BIN="$TMP/bin"
mkdir -p "$BIN"
IDENTITY_HELPER="$BIN/faas-rclone-backup-identity.py"
cat >"$BIN/uname" <<'EOF'
#!/usr/bin/env bash
printf 'Linux\n'
EOF
cat >"$BIN/systemctl" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
case "$2" in
  faas-pg-basebackup-push.service) printf 'OFF_HOST_BACKUP_REMOTE=offhostbox OFF_HOST_BACKUP_BASEBACKUP_PATH=faas-pg-basebackup FAAS_RCLONE_BIN=%s FAAS_OFF_HOST_BACKUP_REQUIRE_ENCRYPTION=%s\n' "${BACKUP_IDENTITY_HELPER:?}" "${MOCK_REQUIRE:-0}" ;;
  faas-pg-wal-prune.service) printf 'OFF_HOST_BACKUP_REMOTE=offhostbox OFF_HOST_BACKUP_WAL_PATH=faas-pg-wal FAAS_RCLONE_BIN=%s\n' "${BACKUP_IDENTITY_HELPER:?}" ;;
  *) exit 1 ;;
esac
EOF
cat >"$BIN/psql" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
gate='test ! -e /var/lib/pgsql/offhost-wal-withheld && '
[[ "${MOCK_UNGATED:-0}" == 1 ]] && gate=''
printf "if test ! -f /var/lib/pgsql/archive/%%f; then cp %%p /var/lib/pgsql/archive/%%f; fi; if %stest -r /var/lib/pgsql/backup-rclone.conf; then %s copyto offhostbox:faas-pg-wal/%%f; fi\n" "$gate" "${BACKUP_IDENTITY_HELPER:?}"
EOF
cat >"$BIN/runuser" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
while [[ "$1" != -- ]]; do shift; done
shift
exec "$@"
EOF
chmod +x "$BIN"/*
touch "$IDENTITY_HELPER"
chmod 0755 "$IDENTITY_HELPER"

CONF="$TMP/rclone.conf"
export BACKUP_RCLONE_CONFIGS="$CONF"
run_runtime() {
  PATH="$BIN:$PATH" SYSTEMCTL_BIN="$BIN/systemctl" RUNUSER_BIN="$BIN/runuser" PSQL_BIN="$BIN/psql" BACKUP_IDENTITY_HELPER="$IDENTITY_HELPER" BACKUP_CONTRACT_PREFLIGHT_TEST_MODE=1 \
    "$PREFLIGHT"
}

# Plaintext remote: a warning while encryption is optional, a failure once required.
printf '[offhostbox]\ntype = s3\n' >"$CONF"
run_runtime 2>&1 | grep -Fq 'not crypt; backups leave the host in plaintext'
if MOCK_REQUIRE=1 run_runtime >/dev/null 2>&1; then
  echo "expected required encryption to reject a plaintext remote" >&2
  exit 1
fi

# Crypt remote passes with the requirement on.
printf '[offhostbox-s3]\ntype = s3\n\n[offhostbox]\ntype = crypt\nremote = offhostbox-s3:bucket/enc\n' >"$CONF"
MOCK_REQUIRE=1 run_runtime | grep -Fq 'is a crypt remote'

# Required, crypt remote, but archive_command ignores the withheld gate.
if MOCK_UNGATED=1 MOCK_REQUIRE=1 run_runtime >/dev/null 2>&1; then
  echo "expected an ungated archive_command to fail when encryption is required" >&2
  exit 1
fi

# Required but nothing readable to inspect: not silently OK.
rm -f "$CONF"
if MOCK_REQUIRE=1 run_runtime >/dev/null 2>&1; then
  echo "expected required encryption with no readable config to fail" >&2
  exit 1
fi

cat >"$BIN/psql" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf "offhostbox:wrong-namespace/%%f\n"
EOF
if PATH="$BIN:$PATH" SYSTEMCTL_BIN="$BIN/systemctl" RUNUSER_BIN="$BIN/runuser" PSQL_BIN="$BIN/psql" BACKUP_IDENTITY_HELPER="$IDENTITY_HELPER" BACKUP_CONTRACT_PREFLIGHT_TEST_MODE=1 \
  "$PREFLIGHT" >/dev/null 2>&1; then
  echo "expected runtime namespace mismatch to fail" >&2
  exit 1
fi

echo "PASS: backup contract preflight catches static and effective namespace drift"
