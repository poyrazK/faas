#!/usr/bin/env bash
# The firewall comparison must fail, and say why, when the template drifts
# from the Go renderer or cannot be rendered. It once stopped at the first
# template error without a word. Run by `make egress-check`.
set -euo pipefail

SRC_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
TEMPLATE="$SRC_ROOT/deploy/ansible/roles/nftables/templates/policy_nftables.conf.j2"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

expect_failure() {
  local name="$1" edit="$2" want="$3" out
  sed "$edit" "$TEMPLATE" > "$TMP/template.j2"
  if cmp -s "$TEMPLATE" "$TMP/template.j2"; then
    echo "egress-render test: $name: the edit changed nothing" >&2
    exit 1
  fi
  if out=$(FAAS_EGRESS_TEMPLATE="$TMP/template.j2" FAAS_EGRESS_ROW_SELECTOR=default-local \
    bash "$SRC_ROOT/scripts/egress-render-cross-check.sh" "$SRC_ROOT" 2>&1); then
    echo "egress-render test: $name: the check passed" >&2
    exit 1
  fi
  if ! grep -Fq "$want" <<<"$out"; then
    printf 'egress-render test: %s: output lacks "%s":\n%s\n' "$name" "$want" "$out" >&2
    exit 1
  fi
}

expect_failure "changed rule" 's/iif lo accept/iif lo drop/' "DIVERGE default-local"
expect_failure "template error" 's/iif lo accept/{{ 1 | no_such_filter }}/' "no_such_filter"
echo "egress-render test: OK"
