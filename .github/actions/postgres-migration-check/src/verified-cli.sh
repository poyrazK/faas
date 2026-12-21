#!/usr/bin/env bash
set -euo pipefail

deploy="$1"
# shellcheck source=/dev/null
source "$deploy/src/cli.sh" || exit 1
gregale_verified_cli "$deploy"
