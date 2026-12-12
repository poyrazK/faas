#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PRUNER="$SCRIPT_DIR/faas-pg-wal-prune.sh"
ROOT="$(mktemp -d)"
trap 'rm -rf "$ROOT"' EXIT

ARCHIVE="$ROOT/archive"
BACKUPS="$ROOT/basebackup"
STATE="$ROOT/state"
BIN="$ROOT/bin"
CONF="$ROOT/rclone.conf"
mkdir -p "$ARCHIVE" "$BACKUPS" "$BIN"
printf '[offhostbox]\ntype = memory\n' >"$CONF"

cat >"$BIN/pg_archivecleanup" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
[[ "$1" == -n ]]
root="$2"
boundary="$3"
for path in "$root"/*; do
  [[ -f "$path" ]] || continue
  name="$(basename "$path")"
  if [[ "$name" =~ ^[0-9A-F]{24}$ && "$name" < "$boundary" ]]; then
    printf '%s\n' "$path"
  fi
done
EOF

cat >"$BIN/rclone" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$1" >>"$MOCK_RCLONE_LOG"
if [[ ( "$1" == check || "$1" == cryptcheck ) && "${MOCK_RCLONE_FAIL:-0}" == 1 ]]; then
  exit 9
fi
[[ "$1" == copy || "$1" == check || "$1" == cryptcheck ]]
checkers=4
for arg in "$@"; do
  case "$arg" in
    --files-from=*) list="${arg#--files-from=}" ;;
    --checkers=*) checkers="${arg#--checkers=}" ;;
  esac
done
[[ -s "${list:-}" ]]
# check hashes every candidate from PostgreSQL's disk: a day of WAL after each
# basebackup. Parallel hashing saturated that disk and stalled the database.
if [[ "$1" == check ]] && ((checkers > 2)); then
  echo "rclone check with $checkers checkers" >&2
  exit 7
fi
EOF
cat >"$BIN/stat" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
[[ "$1" == -c && "$2" == '%s %Y %n' ]]
shift 2
for path in "$@"; do
  mtime=1704067200
  # Backup history files outlive the segments they describe.
  [[ "$path" == *.backup ]] && mtime=1700000000
  printf '%s %s %s\n' "$(wc -c <"$path" | tr -d ' ')" "$mtime" "$path"
done
EOF
chmod +x "$BIN/pg_archivecleanup" "$BIN/rclone" "$BIN/stat" "$PRUNER"

make_backup() {
  local name="$1" boundary="$2" with_manifest="${3:-true}"
  local dir="$BACKUPS/$name" payload="$ROOT/payload"
  rm -rf "$payload"
  mkdir -p "$dir" "$payload"
  printf 'START WAL LOCATION: 0/0 (file %s)\n' "$boundary" >"$payload/backup_label"
  # pg_basebackup writes backup_label first and the data directory after it.
  printf 'data' >"$payload/PG_VERSION"
  tar -czf "$dir/base.tar.gz" -C "$payload" backup_label PG_VERSION
  if [[ "$with_manifest" == true ]]; then
    printf '{}\n' >"$dir/backup_manifest"
  fi
}

run_pruner() {
  PATH="$BIN:$PATH" \
    FAAS_PG_WAL_ARCHIVE_ROOT="$ARCHIVE" \
    FAAS_PG_BASEBACKUP_ROOT="$BACKUPS" \
    FAAS_PG_BACKUP_STATE_ROOT="$STATE" \
    FAAS_OFF_HOST_BACKUP_RCLONE_CONFIG="$CONF" \
    OFF_HOST_BACKUP_REMOTE=offhostbox \
    OFF_HOST_BACKUP_WAL_PATH=bucket/wal \
    MOCK_RCLONE_FAIL="${MOCK_RCLONE_FAIL:-0}" \
    MOCK_RCLONE_LOG="$ROOT/rclone.log" \
    FAAS_OFF_HOST_BACKUP_REQUIRE_ENCRYPTION="${REQUIRE_ENCRYPTION:-0}" \
    "$PRUNER" "$@"
}

old=000000010000000000000010
boundary=000000010000000000000020
new=000000010000000000000030
printf old >"$ARCHIVE/$old"
printf boundary >"$ARCHIVE/$boundary"
printf new >"$ARCHIVE/$new"
# pg_archivecleanup (PostgreSQL 16) never removes backup history files.
printf label >"$ARCHIVE/$old.00000028.backup"
make_backup basebackup-2026-01-01T000000Z "$boundary"

out="$(run_pruner)"
grep -Fq 'dry-run verified 1 files' <<<"$out"
[[ -f "$ARCHIVE/$old" ]]

if MOCK_RCLONE_FAIL=1 run_pruner --apply >/dev/null 2>&1; then
  echo 'expected off-host verification failure' >&2
  exit 1
fi
[[ -f "$ARCHIVE/$old" ]]
[[ ! -e "$STATE/wal-prune-success" ]]

run_pruner --apply >/dev/null
[[ ! -e "$ARCHIVE/$old" ]]
[[ -e "$ARCHIVE/$boundary" ]]
[[ -e "$ARCHIVE/$new" ]]
[[ -s "$STATE/wal-prune-success" ]]
# Bytes cover the two remaining WAL files, "boundary" (8 bytes) + "new" (3),
# and the history file (5). Ages cover segments only: the older history file
# must not make the archive look like it reaches back further than its WAL.
[[ -e "$ARCHIVE/$old.00000028.backup" ]]
grep -Fqx 'bytes=16' "$STATE/wal-archive-stats"
grep -Fqx 'oldest_timestamp_seconds=1704067200' "$STATE/wal-archive-stats"

rm -rf "$BACKUPS" "$STATE"
mkdir -p "$BACKUPS"
make_backup basebackup-2026-01-01T000000Z "$boundary" false
if run_pruner --apply >/dev/null 2>&1; then
  echo 'expected missing-manifest failure' >&2
  exit 1
fi
[[ -e "$ARCHIVE/$boundary" ]]
[[ -e "$ARCHIVE/$new" ]]

# A plaintext remote is refused before any upload when encryption is required.
rm -rf "$BACKUPS" "$STATE" "$ROOT/rclone.log"
mkdir -p "$BACKUPS"
make_backup basebackup-2026-01-01T000000Z "$boundary"
printf old >"$ARCHIVE/$old"
if REQUIRE_ENCRYPTION=1 run_pruner --apply >/dev/null 2>&1; then
  echo 'expected plaintext-remote refusal' >&2
  exit 1
fi
[[ -f "$ARCHIVE/$old" ]]
[[ ! -e "$ROOT/rclone.log" ]]

# Through a crypt remote the copy is verified with cryptcheck, not check.
printf '[offhostbox-s3]\ntype = s3\n\n[offhostbox]\ntype = crypt\nremote = offhostbox-s3:bucket\n' >"$CONF"
REQUIRE_ENCRYPTION=1 run_pruner --apply >/dev/null
[[ ! -e "$ARCHIVE/$old" ]]
grep -qx cryptcheck "$ROOT/rclone.log"
if grep -qx check "$ROOT/rclone.log"; then
  echo 'crypt remote must not be verified with plain check' >&2
  exit 1
fi

echo 'PASS: WAL prune requires off-host verification and respects the oldest retained backup boundary'
