#!/usr/bin/env bash
# log_archive_vars.sh VARS_FILE MANIFEST_FILE
#
# Drops the log archive's routing (bucket, endpoint, region) from the operator
# variables when the signed production manifest names a log archive bucket.
# Operator variables are Ansible extra vars and outrank the manifest's
# host_vars: production's still named the bucket of the former provider, so
# each converge that ran the log_archive role wrote it back into apid's
# envelope, undoing the repair of 2026-12-21, and apid could not read or erase
# archived logs. The keys and their source stay with the operator.
set -euo pipefail

[[ $# -eq 2 ]] || {
  echo "usage: log_archive_vars.sh VARS_FILE MANIFEST_FILE" >&2
  exit 2
}
python3 - "$1" "$2" <<'PY'
import re
import sys

vars_path, manifest_path = sys.argv[1:]
with open(manifest_path, encoding="utf-8") as src:
    section = re.search(r"^log_archive:[^\n]*\n((?:[ \t#][^\n]*\n|\n)*)", src.read() + "\n", re.M)
if not section or not re.search(r"^[ \t]+bucket:[ \t]*[^\s#]", section.group(1), re.M):
    sys.exit(0)
routing = re.compile(r"^faas_log_archive_(?:bucket|endpoint|region)[ \t]*:")
with open(vars_path, encoding="utf-8") as src:
    lines = src.readlines()
kept = [line for line in lines if not routing.match(line)]
if len(kept) == len(lines):
    sys.exit(0)
with open(vars_path, "w", encoding="utf-8") as dst:
    dst.writelines(kept)
print("::notice::ignored the operator variables' log archive routing; the production manifest names it")
PY
