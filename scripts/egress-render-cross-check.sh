#!/usr/bin/env bash
# egress-render-cross-check + egress-render-matrix shared body.
#
# This script is invoked by the Makefile (which keeps the gate names
# ergonomic for `make help`) and contains the loop bodies that
# exercise every (public_iface, masquerade_cidr, overlay_cidrs,
# masquerade_cidr_v6) input shape the Ansible host_vars can carry.
#
# src root is the first CLI arg; the Go renderer is built from
# $SRC_ROOT/cmd/faas-nft-render and the Jinja2 template is at
# $SRC_ROOT/deploy/ansible/roles/nftables/templates/policy_nftables.conf.j2.
#
# Exit 0 = every (Go, Jinja2) pair byte-identical.
# Exit 1 = at least one pair diverged (the per-row diff is emitted).

set -euo pipefail

if [[ $# -lt 1 ]]; then
  echo "usage: $0 <src-root>" >&2
  exit 2
fi

SRC_ROOT="$1"
# FAAS_EGRESS_TEMPLATE: the script's own test passes a broken copy.
JINJA2="${FAAS_EGRESS_TEMPLATE:-$SRC_ROOT/deploy/ansible/roles/nftables/templates/policy_nftables.conf.j2}"
if [[ ! -f "$JINJA2" ]]; then
  echo "egress-render: template not found at $JINJA2" >&2
  exit 2
fi
if ! python3 -c 'import jinja2' 2>/dev/null; then
  echo "egress-render: python3 has no jinja2 (pip install jinja2); nothing was compared" >&2
  exit 2
fi

# One build for every row. A renderer that fails must say why: its stderr
# stays visible, and set -e stops the run.
RENDER_DIR="$(mktemp -d)"
trap 'rm -rf "$RENDER_DIR"' EXIT
(cd "$SRC_ROOT" && go build -o "$RENDER_DIR/faas-nft-render" ./cmd/faas-nft-render)

# render_go: dump the Go renderer's stdout for the given env.
# `overlay` may be a comma-separated list (matches the env var
# convention) or empty; the renderer handles both.
render_go() {
  local iface="$1"
  local cidr="$2"
  local overlay="$3"
  local v6="$4"
  local tenant="${5:-}"
  local svc_bridge="${6:-}"
  local svc_https="${7:-}"
  local db_bridge="${8:-}"
  local -a render_flags=()
  if [[ "${9:-}" == "1" ]]; then render_flags+=(--public-forwarding); fi
  if [[ "${10:-}" == "1" ]]; then
    render_flags+=(--public-ingress-cidrs "$(cat "$SRC_ROOT/deploy/ansible/roles/nftables/files/cloudflare-ips-v4.txt" "$SRC_ROOT/deploy/ansible/roles/nftables/files/cloudflare-ips-v6.txt" | paste -sd, -)")
  fi
  if [[ -n "${11:-}" ]]; then render_flags+=(--public-entry-addrs "${11}"); fi
  if [[ -n "${12:-}" ]]; then render_flags+=(--peer-entry-addrs "${12}"); fi
  local entry_http="${13:-${FAAS_PUBLIC_ENTRY_HTTP:-}}"
  local out
  out=$(FAAS_PUBLIC_ENTRY_HTTP="$entry_http" FAAS_PUBLIC_IFACE="$iface" FAAS_MASQUERADE_CIDR="$cidr" \
        FAAS_OVERLAY_CIDRS="$overlay" FAAS_MASQUERADE_CIDR_V6="$v6" \
        FAAS_TENANT_EGRESS_IFACE="$tenant" \
        FAAS_SERVICE_TCP_BRIDGE_IP="$svc_bridge" FAAS_SERVICE_TCP_HTTPS="$svc_https" \
        FAAS_DATABASE_ROUTE_BRIDGE_IP="$db_bridge" \
        "$RENDER_DIR/faas-nft-render" ${render_flags[@]+"${render_flags[@]}"})
  # Normalize trailing newline so the per-row diff is whitespace-
  # insensitive (Go's pkg/netns.Render emits a final \n; the python
  # `print(..., end="")` does not).
  printf '%s\n' "$out"
}

# render_jinja: dump the Jinja2 renderer's stdout for the given env.
# Mirrors the Go renderer's input shape via the template's variable
# names. The template's `if defined` guards keep the overlay + v6
# branches quiet when their variables are empty. trim_blocks=True matches
# ansible.builtin.template, which renders the production file: without it a
# `{#- #}` comment passed here and broke the rc.291 converge (2026-10-24).
render_jinja() {
  local iface="$1"
  local cidr="$2"
  local overlay="$3"
  local v6="$4"
  local tenant="${5:-}"
  local svc_bridge="${6:-}"
  local svc_https="${7:-}"
  local db_bridge="${8:-}"
  local public_forwarding="${9:-}"
  local cloudflare_origin="${10:-}"
  local entry_addrs="${11:-}"
  local peer_addrs="${12:-}"
  local entry_http="${13:-}"
  python3 -c "
from jinja2 import Template
overlay = '$overlay'
o_list = [c.strip() for c in overlay.split(',')] if overlay else []
cf = '$cloudflare_origin' == '1'
entry = '$entry_addrs'
peers = '$peer_addrs'
roles = '$SRC_ROOT/deploy/ansible/roles/nftables/files/'
cf_v4 = open(roles + 'cloudflare-ips-v4.txt').read().splitlines() if cf else []
cf_v6 = open(roles + 'cloudflare-ips-v6.txt').read().splitlines() if cf else []
print(Template(open('$JINJA2').read(), trim_blocks=True).render(
    public_iface='$iface',
    masquerade_cidr='$cidr',
    overlay_cidrs=o_list,
    masquerade_cidr_v6='$v6',
    tenant_egress_iface='$tenant',
    bridge_cidr='${svc_bridge:-$db_bridge}/16',
    faas_service_tcp_enabled=bool('$svc_bridge'),
    faas_service_tcp_https_enabled='$svc_https' == '1',
    faas_database_route_enabled=bool('$db_bridge'),
    faas_public_forwarding='$public_forwarding' == '1',
    faas_cloudflare_origin_only=cf,
    faas_cloudflare_ipv4_cidrs=cf_v4,
    faas_cloudflare_ipv6_cidrs=cf_v6,
    faas_edge_http_redirect='$entry_http' != 'off',
    faas_public_entry_addrs=[a.strip() for a in entry.split(',')] if entry else [],
    faas_peer_entry_addrs=[a.strip() for a in peers.split(',')] if peers else [],
), end='')
" | python3 -c "import sys; sys.stdout.write(sys.stdin.read().rstrip('\n') + '\n')"
}

# compare: print 'OK' or 'DIVERGE' for the named case.
# $1 = case label, $2 = go output, $3 = jinja output.
compare() {
  local label="$1" go_out="$2" jinja_out="$3"
  if [[ "$go_out" == "$jinja_out" ]]; then
    echo "egress-render: OK $label"
  else
    echo "egress-render: DIVERGE $label"
    diff <(echo "$go_out") <(echo "$jinja_out") || true
    return 1
  fi
}

check_cloudflare_origin_ingress() {
  local v4_file="$SRC_ROOT/deploy/ansible/roles/nftables/files/cloudflare-ips-v4.txt"
  local v6_file="$SRC_ROOT/deploy/ansible/roles/nftables/files/cloudflare-ips-v6.txt"
  local rendered
  rendered=$(python3 - "$JINJA2" "$v4_file" "$v6_file" <<'PY'
import pathlib
import sys
from jinja2 import Template

template, v4, v6 = map(pathlib.Path, sys.argv[1:])
print(Template(template.read_text()).render(
    public_iface='eth0',
    masquerade_cidr='10.100.0.0/16',
    overlay_cidrs=[],
    masquerade_cidr_v6='',
    faas_cloudflare_origin_only=True,
    faas_cloudflare_ipv4_cidrs=v4.read_text().splitlines(),
    faas_cloudflare_ipv6_cidrs=v6.read_text().splitlines(),
), end='')
PY
  )
  if grep -Fq 'tcp dport { 22,80,443 } accept' <<<"$rendered"; then
    echo "egress-render: DIVERGE cloudflare-origin retained broad public ingress"
    return 1
  fi
  while IFS= read -r cidr; do
    [[ -n "$cidr" ]] || continue
    grep -Fq "saddr $cidr tcp dport { 80,443 } accept" <<<"$rendered" || {
      echo "egress-render: DIVERGE cloudflare-origin missing $cidr"
      return 1
    }
  done < <(cat "$v4_file" "$v6_file")
  echo "egress-render: OK cloudflare-origin"
}

# check_public_entry_ingress: an edge with no proxy in front opens 443, and 80
# for the redirect to HTTPS, on its entry addresses only, behind a per-source
# connection limit, and drops everything else sent to them before sshd's
# accept (ADR-20261103163954 §2, §4; ADR-20261127170000). With
# FAAS_PUBLIC_ENTRY_HTTP=off (no redirect listener) 80 stays closed.
check_public_entry_ingress() {
  local rendered
  rendered=$(render_go eth0 10.100.0.0/16 "" "" "" "" "" "" "" "" "203.0.113.10,2001:db8::10")
  if grep -Fq 'tcp dport { 22,80,443 } accept' <<<"$rendered"; then
    echo "egress-render: DIVERGE public-entry retained broad public ingress"
    return 1
  fi
  local limit accept drop ssh
  limit=$(grep -n 'ip daddr 203.0.113.10 tcp dport { 80, 443 } ct state new add @public_entry_conns_v4 { ip saddr ct count over' <<<"$rendered" | cut -d: -f1 || true)
  accept=$(grep -n 'ip daddr 203.0.113.10 tcp dport { 80, 443 } accept' <<<"$rendered" | cut -d: -f1)
  drop=$(grep -n 'ip6 daddr 2001:db8::10 drop' <<<"$rendered" | cut -d: -f1)
  ssh=$(grep -n 'tcp dport 22 accept' <<<"$rendered" | head -1 | cut -d: -f1)
  if [[ -z "$accept" || -z "$drop" || -z "$ssh" ]] || (( accept > drop || drop > ssh )); then
    echo "egress-render: DIVERGE public-entry rules missing or out of order (443 accept, drop, then sshd)"
    return 1
  fi
  # The kernel's per-source backstop drops before the 443 accept.
  if [[ -z "$limit" ]] || (( limit > accept )); then
    echo "egress-render: DIVERGE public-entry per-source limit missing or after the 443 accept"
    return 1
  fi
  local closed
  closed=$(FAAS_PUBLIC_ENTRY_HTTP=off render_go eth0 10.100.0.0/16 "" "" "" "" "" "" "" "" "203.0.113.10,2001:db8::10")
  if ! grep -Fq 'ip daddr 203.0.113.10 tcp dport 443 accept' <<<"$closed" || grep -Fq '203.0.113.10 tcp dport { 80, 443 }' <<<"$closed"; then
    echo "egress-render: DIVERGE public-entry with FAAS_PUBLIC_ENTRY_HTTP=off still opens 80"
    return 1
  fi
  echo "egress-render: OK public-entry"
}

main() {
  local status=0
  # row format: "label|iface|cidr|overlay|v6"
  # FAAS_EGRESS_ROW_SELECTOR lets the Makefile targets pick a
  # subset vs. the full matrix:
  #   default  → full matrix (used by egress-render-matrix and egress-check,
  #              the canonical input space the Ansible host_vars
  #              can carry)
  #   default-local → the day-0 single-row smoke
  #              (used by egress-render-cross-check on every push,
  #              fast enough to gate a CI run)
  local rows=()
  case "${FAAS_EGRESS_ROW_SELECTOR:-all}" in
    default-local)
      rows=("default-local|eth0|10.100.0.0/16||")
      ;;
    all)
      rows=(
        # Default-local (every box ships this on day 0)
        "default-local|eth0|10.100.0.0/16||"
        # Multi-host mesh: overlay + v6 (the shape Mega-PR-C Commit 6
        # wires through host_vars/faas-fsn-{1,2}.yml). Use a public-range
        # overlay (TEST-NET-3 203.0.113.0/24 is RFC5737 documentation; the
        # §11 deny set excludes it) so HostPolicy.Render's panic gate
        # approves the input.
        "mesh-overlay|eth0|10.100.0.0/16|203.0.113.0/24|"
        "mesh-overlay-v6|eth0|10.100.0.0/16|203.0.113.0/24|fc00::/7"
        # Hetzner compute node on a renamed NIC
        "hetzner-ens5|ens5|10.101.0.0/16||"
        # Stress: multi-CIDR overlay (the spec's "two boxes share a
        # /24" future case). Both CIDRs are public-range.
        "multi-overlay|eth0|10.100.0.0/16|203.0.113.0/25,203.0.113.128/25|fc00::/7"
        # ADR-372: tenant egress through the WireGuard gateway; the v6
        # masquerade is withheld because the gateway is IPv4-only.
        "tenant-gateway|eth0|10.100.0.0/16|203.0.113.0/24|fc00::/7|wg-tenant"
        "service-tcp|eth0|10.100.0.0/16||||10.100.0.1|"
        "service-tcp-https|ens5|10.101.0.0/16|203.0.113.0/24|||10.101.0.1|1"
        # ADR-1027: the managed-database route, alone and beside ADR-576.
        "database-route|eth0|10.100.0.0/16||||||10.100.0.1|"
        "service-tcp-database-route|ens5|10.101.0.0/16|203.0.113.0/24|||10.101.0.1|1|10.101.0.1|"
        "public-forwarding|eth0|10.100.0.0/16|||||||1"
        # ADR-20261102081618: a compute edge Cloudflare reaches directly
        # keeps 80/443 Cloudflare-only across vmmd's runtime rebuilds.
        "cloudflare-origin|eth0|10.100.0.0/16||||||||1"
        # ADR-20261103163954: a compute edge with no proxy in front takes 443
        # from everyone on its entry addresses and nothing else on them.
        "public-entry|eth0|10.100.0.0/16|||||||||203.0.113.10"
        "public-entry-dual-stack|ens5|10.101.0.0/16|203.0.113.0/24|fc00::/7||10.101.0.1|1|10.101.0.1|1||198.51.100.7,2001:db8::10"
        # The vmmd drop-in sends Cloudflare's ranges beside the entry
        # addresses (for a vmmd that predates them); the entry rules win.
        "public-entry-over-cloudflare|eth0|10.100.0.0/16||||||||1|203.0.113.10"
        # ADR-20261123100000: guests' 443 calls to the other compute edges'
        # entry addresses hairpin to this node's own; alone and beside the
        # service/database NAT, and with an IPv6 entry address, which takes
        # no part in the hairpin.
        "peer-entry-hairpin|eth0|10.100.0.0/16|||||||||203.0.113.10|203.0.113.11"
        "peer-entry-hairpin-nat|ens5|10.101.0.0/16|203.0.113.0/24|||10.101.0.1|1|10.101.0.1|||198.51.100.7|198.51.100.8,198.51.100.9"
        "peer-entry-hairpin-dual-stack|eth0|10.100.0.0/16|||||||||2001:db8::10,203.0.113.10|203.0.113.11"
        # No IPv4 entry address, so only the v6 sets and no hairpin.
        "public-entry-v6-only|eth0|10.100.0.0/16|||||||||2001:db8::10|203.0.113.11"
        "public-entry-over-cloudflare-dual-stack|eth0|10.100.0.0/16||||||||1|203.0.113.10,2001:db8::10"
        # ADR-20261127170000: without the redirect listener 80 stays closed.
        "public-entry-no-http|eth0|10.100.0.0/16||||||||1|203.0.113.10,2001:db8::10||off"
      )
      ;;
    *)
      echo "unknown FAAS_EGRESS_ROW_SELECTOR: $FAAS_EGRESS_ROW_SELECTOR" >&2
      return 2
      ;;
  esac
  for row in "${rows[@]}"; do
    IFS='|' read -r label iface cidr overlay v6 tenant svc_bridge svc_https db_bridge public_forwarding cloudflare_origin entry_addrs peer_addrs entry_http <<< "$row"
    local go_out jinja_out
    go_out=$(render_go "$iface" "$cidr" "$overlay" "$v6" "$tenant" "$svc_bridge" "$svc_https" "$db_bridge" "$public_forwarding" "$cloudflare_origin" "$entry_addrs" "$peer_addrs" "$entry_http")
    jinja_out=$(render_jinja "$iface" "$cidr" "$overlay" "$v6" "$tenant" "$svc_bridge" "$svc_https" "$db_bridge" "$public_forwarding" "$cloudflare_origin" "$entry_addrs" "$peer_addrs" "$entry_http")
    if ! compare "$label" "$go_out" "$jinja_out"; then
      status=1
    fi
  done
  if ! check_cloudflare_origin_ingress; then
    status=1
  fi
  if ! check_public_entry_ingress; then
    status=1
  fi
  return $status
}

main
