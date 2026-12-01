#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
PUSHER="$SCRIPT_DIR/faas-pg-basebackup-push.sh"
ROOT="$(mktemp -d)"
trap 'rm -rf "$ROOT"' EXIT
SRC="$ROOT/basebackup"
STATE="$ROOT/state"
BIN="$ROOT/bin"
CONF="$ROOT/rclone.conf"
mkdir -p "$SRC" "$BIN"
printf '[offhostbox]\ntype = memory\n' >"$CONF"

cat >"$BIN/rclone" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
printf '%s\n' "$1" >>"$MOCK_RCLONE_LOG"
if [[ ( "$1" == check || "$1" == cryptcheck ) && "${MOCK_RCLONE_FAIL:-0}" == 1 ]]; then
  exit 9
fi
EOF
cat >"$BIN/install" <<'EOF'
#!/usr/bin/env bash
set -euo pipefail
dest="${@: -1}"
mkdir -p "$dest"
EOF
chmod +x "$BIN/rclone" "$BIN/install" "$PUSHER"

for stamp in 2026-01-01T000000Z 2026-01-02T000000Z 2026-01-03T000000Z; do
  dir="$SRC/basebackup-$stamp"
  mkdir -p "$dir"
  printf archive >"$dir/base.tar.gz"
  printf manifest >"$dir/backup_manifest"
done

run_pusher() {
  PATH="$BIN:$PATH" \
    FAAS_PG_BASEBACKUP_ROOT="$SRC" \
    FAAS_PG_BACKUP_STATE_ROOT="$STATE" \
    FAAS_OFF_HOST_BACKUP_RCLONE_CONFIG="$CONF" \
    FAAS_PG_LOCAL_BASEBACKUP_KEEP=2 \
    MOCK_RCLONE_FAIL="${MOCK_RCLONE_FAIL:-0}" \
    MOCK_RCLONE_LOG="$ROOT/rclone.log" \
    FAAS_OFF_HOST_BACKUP_REQUIRE_ENCRYPTION="${REQUIRE_ENCRYPTION:-0}" \
    "$PUSHER"
}

if MOCK_RCLONE_FAIL=1 run_pusher >/dev/null 2>&1; then
  echo 'expected remote verification failure' >&2
  exit 1
fi
[[ "$(find "$SRC" -mindepth 1 -maxdepth 1 -type d | wc -l | tr -d ' ')" == 3 ]]

run_pusher >/dev/null
[[ ! -e "$SRC/basebackup-2026-01-01T000000Z" ]]
[[ -d "$SRC/basebackup-2026-01-02T000000Z" ]]
[[ -d "$SRC/basebackup-2026-01-03T000000Z" ]]
[[ -s "$STATE/basebackup-push-success" ]]
[[ "$(cat "$STATE/basebackup-push-encryption")" == plaintext ]]

# Encryption required + plaintext remote: refuse before any upload.
rm -rf "$STATE" "$ROOT/rclone.log"
if REQUIRE_ENCRYPTION=1 run_pusher >/dev/null 2>&1; then
  echo 'expected plaintext-remote refusal' >&2
  exit 1
fi
[[ ! -e "$ROOT/rclone.log" ]]
[[ ! -e "$STATE/basebackup-push-success" ]]

# Crypt remote: verified with cryptcheck and recorded as encrypted.
printf '[offhostbox-s3]\ntype = s3\n\n[offhostbox]\ntype = crypt\nremote = offhostbox-s3:bucket\n' >"$CONF"
REQUIRE_ENCRYPTION=1 run_pusher >/dev/null
grep -qx cryptcheck "$ROOT/rclone.log"
if grep -qx check "$ROOT/rclone.log"; then
  echo 'crypt remote must not be verified with plain check' >&2
  exit 1
fi
[[ "$(cat "$STATE/basebackup-push-encryption")" == encrypted ]]

# The section lookup reads only [offhostbox]: a crypt remote elsewhere does
# not make a plaintext offhostbox pass.
printf '[offhostbox]\ntype = s3\n\n[other]\ntype = crypt\n' >"$CONF"
if REQUIRE_ENCRYPTION=1 run_pusher >/dev/null 2>&1; then
  echo 'expected refusal when only another section is crypt' >&2
  exit 1
fi
echo "PASS: basebackup push verifies the remote (cryptcheck through crypt) before pruning, and refuses plaintext when encryption is required"
