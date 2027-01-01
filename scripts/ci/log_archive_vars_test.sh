#!/usr/bin/env bash
# Hermetic tests for log_archive_vars.sh, and the CD contract that runs it in
# both control-plane converges.
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
script="$repo_root/scripts/ci/log_archive_vars.sh"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

stale() {
  cat > "$work/vars.yml" <<'YAML'
faas_box_role: control-plane
faas_log_archive_bucket: "old-bucket"
faas_log_archive_endpoint: https://old.example
faas_log_archive_region: old
faas_log_archive_credentials_src: /runner/keys.json
faas_log_archive_auth_mode: ""
YAML
}

# The manifest's routing wins; the keys and everything else stay.
stale
bash "$script" "$work/vars.yml" "$repo_root/deploy/manifest/production/ovh-live.template.yaml" > "$work/out"
[[ "$(cat "$work/vars.yml")" == "faas_box_role: control-plane
faas_log_archive_credentials_src: /runner/keys.json
faas_log_archive_auth_mode: \"\"" ]] || fail "routing kept or another variable lost: $(cat "$work/vars.yml")"
grep -q '^::notice::' "$work/out" || fail "the override was dropped silently"
! grep -q 'old-bucket' "$work/out" || fail "printed an operator variable"

# A manifest that names no bucket leaves the operator's.
for manifest in 'fleet: x' $'log_archive:\n  # bucket: b\n  region: r\nother:\n  bucket: b'; do
  stale
  cp "$work/vars.yml" "$work/before.yml"
  printf '%s\n' "$manifest" > "$work/manifest.yaml"
  bash "$script" "$work/vars.yml" "$work/manifest.yaml"
  cmp -s "$work/vars.yml" "$work/before.yml" || fail "changed the variables without a manifest bucket"
done

# Both control-plane converges run it on the manifest they converge.
workflow="$repo_root/.github/workflows/cd-controlplane.yml"
grep -qF 'bash scripts/ci/log_archive_vars.sh "$work/vars.yml" "$CANONICAL_ROOT/production-manifest.yaml"' "$workflow" || fail "the full converge does not run the script"
grep -qF 'bash scripts/ci/log_archive_vars.sh "$work/vars.yml" "$work/production-manifest.yaml"' "$workflow" || fail "the host configuration lane does not run the script"

echo "log_archive_vars: ok"
