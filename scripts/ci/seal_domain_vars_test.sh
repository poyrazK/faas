#!/usr/bin/env bash
# Hermetic tests for seal_domain_vars.sh (ADR 20261022111812).
set -euo pipefail

repo_root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
script="$repo_root/scripts/ci/seal_domain_vars.sh"
work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
fail() { echo "FAIL: $*" >&2; exit 1; }

key() { printf 'AGE-SECRET-KEY-1%s' "$(printf '%s' "$1" | tr '[:lower:]' '[:upper:]')"; }
pub() { printf 'age1%s' "$1"; }
run() { # ROLE CASE [VAR=VALUE...]; prints the vars file
  local role=$1 case=$2
  shift 2
  env -i PATH="$PATH" "$@" bash "$script" "$role" "$work/$case/out" "$work/$case/vars.yml"
}

# Nothing set: the vars file is left alone.
run control-plane none || fail "no secrets failed"
[[ ! -e "$work/none/vars.yml" ]] || fail "no secrets still wrote a vars file"

# Control plane: identities of outbound and source, recipients of everything.
all=(SEAL_DOMAIN_OUTBOUND_AGE_KEY="$(key outbound)" SEAL_DOMAIN_OUTBOUND_AGE_RECIPIENT="$(pub outbound)"
  SEAL_DOMAIN_SOURCE_AGE_KEY="$(key source)" SEAL_DOMAIN_SOURCE_AGE_RECIPIENT="$(pub source)"
  SEAL_DOMAIN_ALERTING_AGE_KEY="$(key alerting)" SEAL_DOMAIN_ALERTING_AGE_RECIPIENT="$(pub alerting)"
  SEAL_DOMAIN_STORAGE_AGE_KEY="$(key storage)" SEAL_DOMAIN_STORAGE_AGE_RECIPIENT="$(pub storage)"
  SEAL_DOMAIN_CONTROL_AGE_KEY="$(key control)" SEAL_DOMAIN_CONTROL_AGE_RECIPIENT="$(pub control)"
  SEAL_DOMAIN_DELIVERY_AGE_KEY="$(key delivery)" SEAL_DOMAIN_DELIVERY_AGE_RECIPIENT="$(pub delivery)"
  SEAL_DOMAIN_ACCOUNT_AGE_KEY="$(key account)" SEAL_DOMAIN_ACCOUNT_AGE_RECIPIENT="$(pub account)"
  SEAL_DOMAIN_RUNTIME_AGE_KEY="$(key runtime)" SEAL_DOMAIN_RUNTIME_AGE_RECIPIENT="$(pub runtime)"
  SEAL_DOMAIN_BUILD_AGE_KEY="$(key build)" SEAL_DOMAIN_BUILD_AGE_RECIPIENT="$(pub build)"
  SEAL_DOMAIN_EDGE_AGE_KEY="$(key edge)" SEAL_DOMAIN_EDGE_AGE_RECIPIENT="$(pub edge)"
  SEAL_DOMAIN_EDGE_TLS_AGE_KEY="$(key edgetls)" SEAL_DOMAIN_EDGE_TLS_AGE_RECIPIENT="$(pub edgetls)"
  SEAL_DOMAIN_PREVIEW_TLS_AGE_KEY="$(key previewtls)" SEAL_DOMAIN_PREVIEW_TLS_AGE_RECIPIENT="$(pub previewtls)")
mkdir -p "$work/cp"
printf 'faas_box_role: control-plane\n' > "$work/cp/vars.yml"
run control-plane cp "${all[@]}" || fail "control-plane staging failed"
vars="$(cat "$work/cp/vars.yml")"
[[ "$vars" == "faas_box_role: control-plane"* ]] || fail "existing variables were not kept: $vars"
for want in "faas_seal_domains_managed: true" \
  "faas_seal_domain_outbound_identity_src: \"$work/cp/out/outbound.age\"" \
  "faas_seal_domain_outbound_recipient_src: \"$work/cp/out/outbound.age.pub\"" \
  "faas_seal_domain_source_identity_src: \"$work/cp/out/source.age\"" \
  "faas_seal_domain_alerting_identity_src: \"$work/cp/out/alerting.age\"" \
  "faas_seal_domain_alerting_recipient_src: \"$work/cp/out/alerting.age.pub\"" \
  "faas_seal_domain_storage_identity_src: \"$work/cp/out/storage.age\"" \
  "faas_seal_domain_storage_recipient_src: \"$work/cp/out/storage.age.pub\"" \
  "faas_seal_domain_control_identity_src: \"$work/cp/out/control.age\"" \
  "faas_seal_domain_delivery_identity_src: \"$work/cp/out/delivery.age\"" \
  "faas_seal_domain_delivery_recipient_src: \"$work/cp/out/delivery.age.pub\"" \
  "faas_seal_domain_account_identity_src: \"$work/cp/out/account.age\"" \
  "faas_seal_domain_runtime_recipient_src: \"$work/cp/out/runtime.age.pub\"" \
  "faas_seal_domain_build_recipient_src: \"$work/cp/out/build.age.pub\"" \
  "faas_seal_domain_edge_recipient_src: \"$work/cp/out/edge.age.pub\"" \
  "faas_seal_domain_edge_tls_recipient_src: \"$work/cp/out/edge_tls.age.pub\"" \
  "faas_seal_domain_preview_tls_identity_src: \"$work/cp/out/preview_tls.age\"" \
  "faas_seal_domain_preview_tls_recipient_src: \"$work/cp/out/preview_tls.age.pub\""; do
  grep -qxF "$want" "$work/cp/vars.yml" || fail "control plane is missing: $want"$'\n'"$vars"
done
grep -qxF "# runtime recipient: $(pub runtime)" "$work/cp/vars.yml" || fail "the runtime recipient is not recorded for the contract hash"
for unwanted in runtime_identity_src build_identity_src edge_identity_src edge_tls_identity_src account_recipient_src; do
  ! grep -q "$unwanted" "$work/cp/vars.yml" || fail "control plane got $unwanted"
done
[[ ! -e "$work/cp/out/runtime.age" && ! -e "$work/cp/out/build.age" && ! -e "$work/cp/out/edge.age" ]] || fail "compute identities were written for the control plane"
[[ "$(cat "$work/cp/out/outbound.age")" == "$(key outbound)" ]] || fail "identity is not byte-exact"
[[ "$(wc -c < "$work/cp/out/outbound.age" | tr -d ' ')" == "$(printf '%s' "$(key outbound)" | wc -c | tr -d ' ')" ]] || fail "identity has a trailing newline"

# Compute: only the identities read there.
run compute compute "${all[@]}" || fail "compute staging failed"
for want in "faas_seal_domain_runtime_identity_src: \"$work/compute/out/runtime.age\"" \
  "faas_seal_domain_build_identity_src: \"$work/compute/out/build.age\"" \
  "faas_seal_domain_edge_identity_src: \"$work/compute/out/edge.age\"" \
  "faas_seal_domain_edge_tls_identity_src: \"$work/compute/out/edge_tls.age\"" \
  "faas_seal_domain_control_identity_src: \"$work/compute/out/control.age\"" \
  "faas_seal_domain_delivery_identity_src: \"$work/compute/out/delivery.age\""; do
  grep -qxF "$want" "$work/compute/vars.yml" || fail "compute is missing: $want"
done
! grep -vE '^#' "$work/compute/vars.yml" | grep -qE 'outbound|source|alerting|storage|account|recipient_src' || fail "compute got control-plane keys: $(cat "$work/compute/vars.yml")"

# Compute with the S3 gateway there (ADR-20261031122757): the storage
# identity too, never its recipient.
run compute gateway "${all[@]}" SEAL_DOMAIN_STORAGE_ON_COMPUTE=true || fail "compute gateway staging failed"
grep -qxF "faas_seal_domain_storage_identity_src: \"$work/gateway/out/storage.age\"" "$work/gateway/vars.yml" || fail "compute gateway is missing the storage identity: $(cat "$work/gateway/vars.yml")"
! grep -vE '^#' "$work/gateway/vars.yml" | grep -qE 'outbound|source|alerting|account|recipient_src' || fail "compute gateway got control-plane keys: $(cat "$work/gateway/vars.yml")"

# Control plane with secretd (ADR-20261110210000 §3): the runtime identity
# and recipient, still no other compute identity; --identities lists it.
mkdir -p "$work/secretd"
run control-plane secretd "${all[@]}" SEAL_DOMAIN_RUNTIME_ON_CONTROL_PLANE=true || fail "control-plane secretd staging failed"
grep -qxF "faas_seal_domain_runtime_identity_src: \"$work/secretd/out/runtime.age\"" "$work/secretd/vars.yml" || fail "secretd control plane is missing the runtime identity: $(cat "$work/secretd/vars.yml")"
grep -qxF "faas_seal_domain_runtime_recipient_src: \"$work/secretd/out/runtime.age.pub\"" "$work/secretd/vars.yml" || fail "secretd control plane lost the runtime recipient"
for unwanted in build_identity_src edge_identity_src edge_tls_identity_src; do
  ! grep -q "$unwanted" "$work/secretd/vars.yml" || fail "secretd control plane got $unwanted"
done
listed="$(env -i PATH="$PATH" "${all[@]}" SEAL_DOMAIN_RUNTIME_ON_CONTROL_PLANE=true bash "$script" --identities control-plane)"
grep -qxF runtime <<<"$listed" || fail "--identities control-plane omits runtime with secretd: $listed"
listed="$(env -i PATH="$PATH" "${all[@]}" bash "$script" --identities control-plane)"
! grep -qxF runtime <<<"$listed" || fail "--identities control-plane lists runtime without secretd: $listed"

# ADR-20261110210000 slice 3f: the edge identity reaches the control plane
# only with SEAL_DOMAIN_EDGE_ON_CONTROL_PLANE, for secretd's log drain headers.
run control-plane edgecp "${all[@]}" SEAL_DOMAIN_EDGE_ON_CONTROL_PLANE=true || fail "control-plane edge staging failed"
grep -qxF "faas_seal_domain_edge_identity_src: \"$work/edgecp/out/edge.age\"" "$work/edgecp/vars.yml" || fail "control plane is missing the edge identity for secretd"
grep -qxF "faas_seal_domain_edge_recipient_src: \"$work/edgecp/out/edge.age.pub\"" "$work/edgecp/vars.yml" || fail "control plane lost the edge recipient"
listed="$(env -i PATH="$PATH" "${all[@]}" SEAL_DOMAIN_EDGE_ON_CONTROL_PLANE=true bash "$script" --identities control-plane)"
grep -qxF edge <<<"$listed" || fail "--identities control-plane omits edge with secretd: $listed"
! grep -qxF edge <<<"$(env -i PATH="$PATH" "${all[@]}" bash "$script" --identities control-plane)" || fail "--identities control-plane lists edge without secretd"

# ADR-20261110210000 slice 3j: the build identity reaches the control plane
# only with SEAL_DOMAIN_BUILD_ON_CONTROL_PLANE, for secretd's registry pulls.
run control-plane buildcp "${all[@]}" SEAL_DOMAIN_BUILD_ON_CONTROL_PLANE=true || fail "control-plane build staging failed"
grep -qxF "faas_seal_domain_build_identity_src: \"$work/buildcp/out/build.age\"" "$work/buildcp/vars.yml" || fail "control plane is missing the build identity for secretd"
grep -qxF "faas_seal_domain_build_recipient_src: \"$work/buildcp/out/build.age.pub\"" "$work/buildcp/vars.yml" || fail "control plane lost the build recipient"
listed="$(env -i PATH="$PATH" "${all[@]}" SEAL_DOMAIN_BUILD_ON_CONTROL_PLANE=true bash "$script" --identities control-plane)"
grep -qxF build <<<"$listed" || fail "--identities control-plane omits build with secretd: $listed"
! grep -qxF build <<<"$(env -i PATH="$PATH" "${all[@]}" bash "$script" --identities control-plane)" || fail "--identities control-plane lists build without secretd"

# ADR-20261110210000 slice 3e: retired compute nodes get the runtime
# recipient alone, CD is not handed the runtime key, and the escrow list
# leaves runtime out.
no_runtime_key=()
for v in "${all[@]}"; do [[ "$v" == SEAL_DOMAIN_RUNTIME_AGE_KEY=* ]] || no_runtime_key+=("$v"); done
run compute retired "${no_runtime_key[@]}" SEAL_DOMAIN_RUNTIME_ON_CONTROL_PLANE=true SEAL_DOMAIN_RUNTIME_RETIRED_ON_COMPUTE=true ||
  fail "retired compute staging failed"
grep -qxF "faas_seal_domain_runtime_recipient_src: \"$work/retired/out/runtime.age.pub\"" "$work/retired/vars.yml" || fail "retired compute is missing the runtime recipient: $(cat "$work/retired/vars.yml")"
grep -qxF "faas_seal_domain_runtime_retired_on_compute: true" "$work/retired/vars.yml" || fail "retired compute is not told it is retired"
! grep -q "runtime_identity_src" "$work/retired/vars.yml" || fail "retired compute got the runtime identity"
[[ ! -e "$work/retired/out/runtime.age" ]] || fail "retired compute staged runtime.age"
grep -qxF "faas_seal_domain_build_identity_src: \"$work/retired/out/build.age\"" "$work/retired/vars.yml" || fail "retired compute lost the build identity"
listed="$(env -i PATH="$PATH" "${all[@]}" SEAL_DOMAIN_RUNTIME_ON_CONTROL_PLANE=true SEAL_DOMAIN_RUNTIME_RETIRED_ON_COMPUTE=true bash "$script" --identities compute)"
! grep -qxF runtime <<<"$listed" || fail "--identities compute lists runtime once retired: $listed"
if run compute retired_no_secretd "${all[@]}" SEAL_DOMAIN_RUNTIME_RETIRED_ON_COMPUTE=true 2>/dev/null; then
  fail "retired compute without secretd on the control plane was accepted"
fi
if run compute retired_bad "${all[@]}" SEAL_DOMAIN_RUNTIME_RETIRED_ON_COMPUTE=maybe 2>/dev/null; then
  fail "a malformed retirement switch was accepted"
fi
if run compute not_retired_no_key "${no_runtime_key[@]}" 2>/dev/null; then
  fail "a compute node that opens locally was staged without the runtime identity"
fi

# ADR-20261110210000 (retire compute identities): retired compute nodes get
# nothing of edge or delivery, CD is not handed those keys, the escrow list
# leaves them out, and the control plane keeps both.
no_edge_delivery_keys=()
for v in "${all[@]}"; do
  [[ "$v" == SEAL_DOMAIN_EDGE_AGE_KEY=* || "$v" == SEAL_DOMAIN_DELIVERY_AGE_KEY=* ]] || no_edge_delivery_keys+=("$v")
done
run compute ed_retired "${no_edge_delivery_keys[@]}" SEAL_DOMAIN_EDGE_ON_CONTROL_PLANE=true \
  SEAL_DOMAIN_EDGE_RETIRED_ON_COMPUTE=true SEAL_DOMAIN_DELIVERY_RETIRED_ON_COMPUTE=true ||
  fail "edge/delivery retired compute staging failed"
grep -qxF "faas_seal_domain_edge_retired_on_compute: true" "$work/ed_retired/vars.yml" || fail "retired compute is not told edge is retired"
grep -qxF "faas_seal_domain_delivery_retired_on_compute: true" "$work/ed_retired/vars.yml" || fail "retired compute is not told delivery is retired"
! grep -qE "faas_seal_domain_(edge|delivery)_(identity|recipient)_src" "$work/ed_retired/vars.yml" || fail "retired compute got an edge or delivery key: $(cat "$work/ed_retired/vars.yml")"
[[ ! -e "$work/ed_retired/out/edge.age" && ! -e "$work/ed_retired/out/delivery.age" ]] || fail "retired compute staged edge.age or delivery.age"
grep -qxF "faas_seal_domain_control_identity_src: \"$work/ed_retired/out/control.age\"" "$work/ed_retired/vars.yml" || fail "retired compute lost the control identity"
grep -qxF "faas_seal_domain_edge_tls_identity_src: \"$work/ed_retired/out/edge_tls.age\"" "$work/ed_retired/vars.yml" || fail "retired compute lost the edge_tls identity"
listed="$(env -i PATH="$PATH" "${all[@]}" SEAL_DOMAIN_EDGE_ON_CONTROL_PLANE=true SEAL_DOMAIN_EDGE_RETIRED_ON_COMPUTE=true SEAL_DOMAIN_DELIVERY_RETIRED_ON_COMPUTE=true bash "$script" --identities compute)"
! grep -qxE 'edge|delivery' <<<"$listed" || fail "--identities compute lists edge or delivery once retired: $listed"
grep -qxF edge_tls <<<"$listed" || fail "--identities compute dropped edge_tls: $listed"
run control-plane ed_retired_cp "${all[@]}" SEAL_DOMAIN_EDGE_ON_CONTROL_PLANE=true \
  SEAL_DOMAIN_EDGE_RETIRED_ON_COMPUTE=true SEAL_DOMAIN_DELIVERY_RETIRED_ON_COMPUTE=true || fail "control plane staging with compute retired failed"
grep -qxF "faas_seal_domain_delivery_identity_src: \"$work/ed_retired_cp/out/delivery.age\"" "$work/ed_retired_cp/vars.yml" || fail "control plane lost the delivery identity"
grep -qxF "faas_seal_domain_edge_identity_src: \"$work/ed_retired_cp/out/edge.age\"" "$work/ed_retired_cp/vars.yml" || fail "control plane lost the edge identity"
! grep -q "_retired_on_compute" "$work/ed_retired_cp/vars.yml" || fail "control plane was told a compute retirement"
if run compute edge_retired_no_secretd "${all[@]}" SEAL_DOMAIN_EDGE_RETIRED_ON_COMPUTE=true 2>/dev/null; then
  fail "edge retired without secretd holding the edge identity was accepted"
fi
# Slice 3k-2: a retired compute node gets nothing of control, CD is not
# handed the key, and the control plane keeps it for schedd and secretd.
no_control_key=()
for v in "${all[@]}"; do
  [[ "$v" == SEAL_DOMAIN_CONTROL_AGE_KEY=* ]] || no_control_key+=("$v")
done
run compute c_retired "${no_control_key[@]}" SEAL_DOMAIN_CONTROL_RETIRED_ON_COMPUTE=true ||
  fail "control retired compute staging failed"
grep -qxF "faas_seal_domain_control_retired_on_compute: true" "$work/c_retired/vars.yml" || fail "retired compute is not told control is retired"
! grep -qE "faas_seal_domain_control_(identity|recipient)_src" "$work/c_retired/vars.yml" || fail "retired compute got a control key: $(cat "$work/c_retired/vars.yml")"
[[ ! -e "$work/c_retired/out/control.age" ]] || fail "retired compute staged control.age"
listed="$(env -i PATH="$PATH" "${all[@]}" SEAL_DOMAIN_CONTROL_RETIRED_ON_COMPUTE=true bash "$script" --identities compute)"
! grep -qxF control <<<"$listed" || fail "--identities compute lists control once retired: $listed"
run control-plane c_retired_cp "${all[@]}" SEAL_DOMAIN_CONTROL_RETIRED_ON_COMPUTE=true || fail "control plane staging with control retired failed"
grep -qxF "faas_seal_domain_control_identity_src: \"$work/c_retired_cp/out/control.age\"" "$work/c_retired_cp/vars.yml" || fail "control plane lost the control identity"
! grep -q "_retired_on_compute" "$work/c_retired_cp/vars.yml" || fail "control plane was told a compute control retirement"
if run compute control_retired_bad "${all[@]}" SEAL_DOMAIN_CONTROL_RETIRED_ON_COMPUTE=yes 2>/dev/null; then
  fail "a malformed control retirement switch was accepted"
fi
if run compute control_not_retired_no_key "${no_control_key[@]}" 2>/dev/null; then
  fail "a compute node that signs locally was staged without its control identity"
fi
if run compute delivery_retired_bad "${all[@]}" SEAL_DOMAIN_DELIVERY_RETIRED_ON_COMPUTE=yes 2>/dev/null; then
  fail "a malformed delivery retirement switch was accepted"
fi
if run compute delivery_not_retired_no_key "${no_edge_delivery_keys[@]}" 2>/dev/null; then
  fail "a compute node that opens delivery locally was staged without its identity"
fi

# Slice 3g-3: retired compute nodes get nothing of build, CD is not handed
# the key, the escrow list leaves it out, and the control plane keeps it for
# secretd.
no_build_key=()
for v in "${all[@]}"; do
  [[ "$v" == SEAL_DOMAIN_BUILD_AGE_KEY=* ]] || no_build_key+=("$v")
done
run compute b_retired "${no_build_key[@]}" SEAL_DOMAIN_BUILD_ON_CONTROL_PLANE=true SEAL_DOMAIN_BUILD_RETIRED_ON_COMPUTE=true ||
  fail "build retired compute staging failed"
grep -qxF "faas_seal_domain_build_retired_on_compute: true" "$work/b_retired/vars.yml" || fail "retired compute is not told build is retired"
! grep -qE "faas_seal_domain_build_(identity|recipient)_src" "$work/b_retired/vars.yml" || fail "retired compute got a build key: $(cat "$work/b_retired/vars.yml")"
[[ ! -e "$work/b_retired/out/build.age" ]] || fail "retired compute staged build.age"
grep -qxF "faas_seal_domain_runtime_identity_src: \"$work/b_retired/out/runtime.age\"" "$work/b_retired/vars.yml" || fail "build retirement took the runtime identity"
listed="$(env -i PATH="$PATH" "${all[@]}" SEAL_DOMAIN_BUILD_ON_CONTROL_PLANE=true SEAL_DOMAIN_BUILD_RETIRED_ON_COMPUTE=true bash "$script" --identities compute)"
! grep -qxF build <<<"$listed" || fail "--identities compute lists build once retired: $listed"
run control-plane b_retired_cp "${all[@]}" SEAL_DOMAIN_BUILD_ON_CONTROL_PLANE=true SEAL_DOMAIN_BUILD_RETIRED_ON_COMPUTE=true ||
  fail "control plane staging with compute build retired failed"
grep -qxF "faas_seal_domain_build_identity_src: \"$work/b_retired_cp/out/build.age\"" "$work/b_retired_cp/vars.yml" || fail "control plane lost the build identity"
! grep -q "_retired_on_compute" "$work/b_retired_cp/vars.yml" || fail "control plane was told a compute retirement"
if run compute build_retired_no_secretd "${all[@]}" SEAL_DOMAIN_BUILD_RETIRED_ON_COMPUTE=true 2>/dev/null; then
  fail "build retired without secretd holding the build identity was accepted"
fi
if run compute build_retired_bad "${all[@]}" SEAL_DOMAIN_BUILD_ON_CONTROL_PLANE=true SEAL_DOMAIN_BUILD_RETIRED_ON_COMPUTE=1 2>/dev/null; then
  fail "a malformed build retirement switch was accepted"
fi
if run compute build_not_retired_no_key "${no_build_key[@]}" 2>/dev/null; then
  fail "a compute node that opens registry passwords locally was staged without the build identity"
fi

# Half a pair, a malformed key, and variables CD owns all refuse.
if run compute half SEAL_DOMAIN_RUNTIME_AGE_KEY="$(key runtime)" 2>/dev/null; then fail "half a pair was accepted"; fi
if run compute bad SEAL_DOMAIN_RUNTIME_AGE_KEY="not-a-key" SEAL_DOMAIN_RUNTIME_AGE_RECIPIENT="$(pub runtime)" 2>/dev/null; then
  fail "a malformed identity was accepted"
fi
mkdir -p "$work/owned"
printf 'faas_seal_domain_runtime_identity_src: /tmp/x\n' > "$work/owned/vars.yml"
mkdir -p "$work/owned_tls"
printf 'faas_seal_domain_edge_tls_identity_src: /tmp/x\n' > "$work/owned_tls/vars.yml"
if run compute owned_tls SEAL_DOMAIN_EDGE_TLS_AGE_KEY="$(key edgetls)" SEAL_DOMAIN_EDGE_TLS_AGE_RECIPIENT="$(pub edgetls)" 2>/dev/null; then
  fail "a vars file that already sets the edge-tls key variable was accepted"
fi
if run compute owned SEAL_DOMAIN_RUNTIME_AGE_KEY="$(key runtime)" SEAL_DOMAIN_RUNTIME_AGE_RECIPIENT="$(pub runtime)" 2>/dev/null; then
  fail "a vars file that already sets a key variable was accepted"
fi
if bash "$script" edge "$work/x" "$work/x.yml" 2>/dev/null; then fail "an unknown role was accepted"; fi

echo "seal_domain_vars: ok"
