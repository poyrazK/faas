#!/usr/bin/env bash
set -euo pipefail

deploy="$1"
# shellcheck source=/dev/null
source "$deploy/src/cli.sh" || exit 1
sums="$deploy/../../../SHA256SUMS"
[[ -r "$sums" ]] || exit 1
expected="$(awk '$2 == "gregale" || $2 == "*gregale" { print $1; exit }' "$sums")" || exit 1
[[ "$expected" =~ ^[0-9a-f]{64}$ ]] || exit 1
cli="$(gregale_cli "$deploy")" || exit 1
actual="$(gregale_cli_sha256 "$cli")" || exit 1
[[ "$actual" == "$expected" ]] || exit 1
printf '%s\n' "$cli"
