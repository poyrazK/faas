#!/usr/bin/env bash
# boot_contract_needed.sh — CHANGED_PATHS_FILE: exit 0 when a path in it can
# change how apid or imaged boots from production-rendered config, which
# TestBootContract_* checks (ADR-20261029121500, amendment 4). Route files
# count: conflicting routes panic at start.
set -euo pipefail

paths="${1:?changed-paths file}"
grep -vE '_test\.go$' "$paths" | grep -E \
  -e '^cmd/(apid|imaged)/' \
  -e '^pkg/apid/(.*/)?(routes|server|main|config)[^/]*\.go$' \
  -e '^pkg/(renderer|daemonunit|daemonunitspec|capdecl|imaged|db|agekey|cosign)/' \
  -e '^(deploy|migrations)/' \
  -e '^go\.(mod|sum)$' \
  -e '^scripts/ci/boot_contract_needed\.sh$' \
  -e '^\.github/workflows/ci-light\.yml$' && exit 0
grep -qE '^cmd/e2e/boot_contract[^/]*_test\.go$' "$paths"
