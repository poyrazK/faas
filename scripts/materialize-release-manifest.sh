#!/usr/bin/env bash
# Materialize the immutable release identity into a production manifest.
#
# The checked-in production manifest is a topology template. Release CI
# writes the tag commit into its release tuple and publishes the resulting
# bytes with the signed daemon bundle. Keeping this projection out of git
# avoids the impossible self-reference of a commit containing its own SHA.
set -euo pipefail

REPO_ROOT=$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)
# Default: the template deploy/manifest/production/release-template names.
TEMPLATE=""
GIT_SHA=""
OUTPUT=""
BUILDER_BASE_DIGEST=""
AGENT_BASE_DIGEST=""
RUNTIME_BASES_ENV=""
KERNEL_DIGEST=""
FIRECRACKER_DIGEST=""
SANDBOX_CODE_INTERPRETER_DIGEST=""
SANDBOX_UBUNTU_DIGEST=""
SANDBOX_DESKTOP_DIGEST=""

usage() {
  cat >&2 <<'USAGE'
usage: materialize-release-manifest.sh --git-sha SHA --output PATH --runtime-bases-env PATH [--template PATH (default: the one deploy/manifest/production/release-template names)] [--builder-base-digest DIGEST] [--agent-base-digest DIGEST] [--kernel-digest DIGEST] [--firecracker-digest DIGEST] [--sandbox-code-interpreter-digest DIGEST] [--sandbox-ubuntu-digest DIGEST] [--sandbox-desktop-digest DIGEST]
USAGE
}

while [[ $# -gt 0 ]]; do
  case "$1" in
    --template)
      [[ $# -ge 2 ]] || { usage; exit 2; }
      TEMPLATE=$2
      shift 2
      ;;
    --git-sha)
      [[ $# -ge 2 ]] || { usage; exit 2; }
      GIT_SHA=$2
      shift 2
      ;;
    --output)
      [[ $# -ge 2 ]] || { usage; exit 2; }
      OUTPUT=$2
      shift 2
      ;;
    --builder-base-digest)
      [[ $# -ge 2 ]] || { usage; exit 2; }
      BUILDER_BASE_DIGEST=$2
      shift 2
      ;;
    --agent-base-digest)
      [[ $# -ge 2 ]] || { usage; exit 2; }
      AGENT_BASE_DIGEST=$2
      shift 2
      ;;
    --runtime-bases-env)
      [[ $# -ge 2 ]] || { usage; exit 2; }
      RUNTIME_BASES_ENV=$2
      shift 2
      ;;
    --kernel-digest)
      [[ $# -ge 2 ]] || { usage; exit 2; }
      KERNEL_DIGEST=$2
      shift 2
      ;;
    --firecracker-digest)
      [[ $# -ge 2 ]] || { usage; exit 2; }
      FIRECRACKER_DIGEST=$2
      shift 2
      ;;
    --sandbox-code-interpreter-digest)
      [[ $# -ge 2 ]] || { usage; exit 2; }
      SANDBOX_CODE_INTERPRETER_DIGEST=$2
      shift 2
      ;;
    --sandbox-ubuntu-digest)
      [[ $# -ge 2 ]] || { usage; exit 2; }
      SANDBOX_UBUNTU_DIGEST=$2
      shift 2
      ;;
    --sandbox-desktop-digest)
      [[ $# -ge 2 ]] || { usage; exit 2; }
      SANDBOX_DESKTOP_DIGEST=$2
      shift 2
      ;;
    -h|--help)
      usage >&2
      exit 0
      ;;
    *)
      usage
      exit 2
      ;;
  esac
done

if [[ ! "$GIT_SHA" =~ ^[0-9a-f]{40}$ ]]; then
  echo "materialize-release-manifest: --git-sha must be a 40-character lowercase SHA" >&2
  exit 2
fi
if [[ -z "$OUTPUT" ]]; then
  echo "materialize-release-manifest: --output is required" >&2
  exit 2
fi
if [[ -z "$TEMPLATE" ]]; then
  TEMPLATE=$(bash "$REPO_ROOT/scripts/release-template.sh")
fi
if [[ ! -f "$TEMPLATE" ]]; then
  echo "materialize-release-manifest: template not found: $TEMPLATE" >&2
  exit 1
fi
# The materialized manifest is published as a release asset: refuse a
# template that carries a credential before any byte of it is copied.
bash "$REPO_ROOT/scripts/check-manifest-credentials.sh" "$TEMPLATE"
if [[ -n "$BUILDER_BASE_DIGEST" && ! "$BUILDER_BASE_DIGEST" =~ ^(sha256:)?[0-9a-f]{64}$ ]]; then
  echo "materialize-release-manifest: --builder-base-digest must be a sha256 digest" >&2
  exit 2
fi
BUILDER_BASE_DIGEST="${BUILDER_BASE_DIGEST#sha256:}"
# ADR-20261027090010 §2: the agent base the release was built with. The
# field is optional in the manifest, so a template without it gains one
# right after release.git_sha.
if [[ -n "$AGENT_BASE_DIGEST" && ! "$AGENT_BASE_DIGEST" =~ ^(sha256:)?[0-9a-f]{64}$ ]]; then
  echo "materialize-release-manifest: --agent-base-digest must be a sha256 digest" >&2
  exit 2
fi
AGENT_BASE_DIGEST="${AGENT_BASE_DIGEST#sha256:}"
if [[ -n "$KERNEL_DIGEST" && ! "$KERNEL_DIGEST" =~ ^(sha256:)?[0-9a-f]{64}$ ]]; then
  echo "materialize-release-manifest: --kernel-digest must be a sha256 digest" >&2
  exit 2
fi
KERNEL_DIGEST="${KERNEL_DIGEST#sha256:}"
# ADR-20261108170000: release CI builds the patched Firecracker VMM and
# anchors the manifest to the bytes it ships.
if [[ -n "$FIRECRACKER_DIGEST" && ! "$FIRECRACKER_DIGEST" =~ ^(sha256:)?[0-9a-f]{64}$ ]]; then
  echo "materialize-release-manifest: --firecracker-digest must be a sha256 digest" >&2
  exit 2
fi
FIRECRACKER_DIGEST="${FIRECRACKER_DIGEST#sha256:}"
# The sandbox preset images the release was built with (optional manifest
# keys). Each one given is written right after release.git_sha, replacing a
# line the template may already carry; an absent one leaves the template as
# it is, so group_vars' pin stays in force.
SANDBOX_KEYS=""
SANDBOX_LINES=""
for pair in \
  "sandbox_code_interpreter_digest=$SANDBOX_CODE_INTERPRETER_DIGEST" \
  "sandbox_ubuntu_digest=$SANDBOX_UBUNTU_DIGEST" \
  "sandbox_desktop_digest=$SANDBOX_DESKTOP_DIGEST"; do
  key=${pair%%=*}
  value=${pair#*=}
  [[ -n "$value" ]] || continue
  if [[ ! "$value" =~ ^(sha256:)?[0-9a-f]{64}$ ]]; then
    echo "materialize-release-manifest: --${key//_/-} must be a sha256 digest" >&2
    exit 2
  fi
  SANDBOX_KEYS+="$key "
  SANDBOX_LINES+="  $key: ${value#sha256:}"$'\n'
done
if [[ -z "$RUNTIME_BASES_ENV" || ! -f "$RUNTIME_BASES_ENV" ]]; then
  echo "materialize-release-manifest: --runtime-bases-env must name a generated runtime contract" >&2
  exit 2
fi

runtime_ref() {
  local key=$1
  awk -F= -v key="$key" '$1 == key { print substr($0, index($0, "=") + 1); found = 1; exit } END { if (!found) exit 1 }' "$RUNTIME_BASES_ENV"
}

MINIMAL_REF=$(runtime_ref FAAS_DEPLOY_BASE_REF_MINIMAL)
DEBIAN_PARENT_REF=$(runtime_ref FAAS_DEPLOY_BASE_REF_DEBIAN_PARENT)
NODE22_REF=$(runtime_ref FAAS_DEPLOY_BASE_REF_NODE22)
PYTHON312_REF=$(runtime_ref FAAS_DEPLOY_BASE_REF_PYTHON312)
GO124_REF=$(runtime_ref FAAS_DEPLOY_BASE_REF_GO124)
GO124_ALPINE_REF=$(runtime_ref FAAS_DEPLOY_BASE_REF_GO124_ALPINE)
NODE24_REF=$(runtime_ref FAAS_DEPLOY_BASE_REF_NODE24)
PYTHON313_REF=$(runtime_ref FAAS_DEPLOY_BASE_REF_PYTHON313)
for runtime_ref_value in "$MINIMAL_REF" "$DEBIAN_PARENT_REF" "$NODE22_REF" "$PYTHON312_REF" "$GO124_REF" "$GO124_ALPINE_REF" "$NODE24_REF" "$PYTHON313_REF"; do
  if [[ ! "$runtime_ref_value" =~ ^[^#[:space:]=]+@sha256:[0-9a-f]{64}$ ]]; then
    echo "materialize-release-manifest: runtime contract contains an invalid digest-pinned OCI reference" >&2
    exit 2
  fi
done

mkdir -p "$(dirname "$OUTPUT")"
tmp=$(mktemp "${OUTPUT}.tmp.XXXXXX")
trap 'rm -f "$tmp"' EXIT

release_id="pre-1.0-${GIT_SHA:0:8}"
# Whether the template's release section already pins an agent base: the
# override then replaces that line instead of inserting one.
template_has_agent_base=$(awk '
  /^release:[[:space:]]*$/ { in_release = 1; next }
  in_release && /^[^[:space:]#]/ { in_release = 0 }
  in_release && /^  agent_base_digest:[[:space:]]/ { n++ }
  END { print n + 0 }
' "$TEMPLATE")
SANDBOX_LINES="$SANDBOX_LINES" awk -v release_id="$release_id" -v release_sha="$GIT_SHA" \
  -v builder_base_digest="$BUILDER_BASE_DIGEST" \
  -v agent_base_digest="$AGENT_BASE_DIGEST" \
  -v template_has_agent_base="$template_has_agent_base" \
  -v kernel_digest="$KERNEL_DIGEST" \
  -v sandbox_keys="$SANDBOX_KEYS" \
  -v firecracker_digest="$FIRECRACKER_DIGEST" \
  -v minimal_ref="$MINIMAL_REF" \
  -v debian_parent_ref="$DEBIAN_PARENT_REF" \
  -v node22_ref="$NODE22_REF" \
  -v python312_ref="$PYTHON312_REF" \
  -v go124_ref="$GO124_REF" \
  -v go124_alpine_ref="$GO124_ALPINE_REF" \
  -v node24_ref="$NODE24_REF" \
  -v python313_ref="$PYTHON313_REF" '
  function fail(message) {
    print "materialize-release-manifest: " message > "/dev/stderr"
    exit 1
  }
  BEGIN {
    in_release = 0
    release_sections = 0
    release_ids = 0
    release_shas = 0
    builder_base_digests = 0
    agent_base_digests = 0
    runtime_base_refs = 0
    split(sandbox_keys, keys, " ")
    for (i in keys) {
      if (keys[i] != "") sandbox_override[keys[i]] = 1
    }
    sandbox_lines = ENVIRON["SANDBOX_LINES"]
  }
  /^release:[[:space:]]*$/ {
    if (in_release || release_sections != 0) {
      fail("template must contain exactly one release section")
    }
    in_release = 1
    release_sections++
    print
    next
  }
  in_release && /^  id:[[:space:]]/ {
    print "  id: " release_id
    release_ids++
    next
  }
  in_release && /^  git_sha:[[:space:]]/ {
    print "  git_sha: " release_sha
    release_shas++
    if (agent_base_digest != "" && !template_has_agent_base) {
      print "  agent_base_digest: " agent_base_digest
      agent_base_digests++
    }
    printf "%s", sandbox_lines
    next
  }
  in_release && /^  sandbox_[a-z_]+_digest:/ {
    key = $1
    sub(/:$/, "", key)
    if (key in sandbox_override) next
  }
  in_release && agent_base_digest != "" && /^  agent_base_digest:[[:space:]]/ {
    print "  agent_base_digest: " agent_base_digest
    agent_base_digests++
    next
  }
  in_release && builder_base_digest != "" && /^  builder_base_digest:[[:space:]]/ {
    print "  builder_base_digest: " builder_base_digest
    builder_base_digests++
    next
  }
  in_release && kernel_digest != "" && /^  kernel_digest:[[:space:]]/ {
    print "  kernel_digest: " kernel_digest
    kernel_digests++
    next
  }
  in_release && firecracker_digest != "" && /^  firecracker_digest:[[:space:]]/ {
    print "  firecracker_digest: " firecracker_digest
    firecracker_digests++
    next
  }
  in_release && /^    minimal:[[:space:]]/ {
    print "    minimal: " minimal_ref
    runtime_base_refs++
    next
  }
  in_release && /^    debian_parent:[[:space:]]/ {
    print "    debian_parent: " debian_parent_ref
    runtime_base_refs++
    next
  }
  in_release && /^    node22:[[:space:]]/ {
    print "    node22: " node22_ref
    runtime_base_refs++
    next
  }
  in_release && /^    python312:[[:space:]]/ {
    print "    python312: " python312_ref
    runtime_base_refs++
    next
  }
  in_release && /^    go124:[[:space:]]/ {
    print "    go124: " go124_ref
    runtime_base_refs++
    next
  }
  in_release && /^    go124_alpine:[[:space:]]/ {
    print "    go124_alpine: " go124_alpine_ref
    runtime_base_refs++
    next
  }
  in_release && /^    node24:[[:space:]]/ {
    print "    node24: " node24_ref
    runtime_base_refs++
    next
  }
  in_release && /^    python313:[[:space:]]/ {
    print "    python313: " python313_ref
    runtime_base_refs++
    next
  }
  in_release && /^[^[:space:]#]/ {
    in_release = 0
  }
  { print }
  END {
    if (release_sections != 1 || release_ids != 1 || release_shas != 1) {
      fail("template must contain one indented release.id and release.git_sha")
    }
    if (builder_base_digest != "" && builder_base_digests != 1) {
      fail("template must contain one indented release.builder_base_digest when an override is supplied")
    }
    if (agent_base_digest != "" && agent_base_digests != 1) {
      fail("template must contain at most one indented release.agent_base_digest")
    }
    if (kernel_digest != "" && kernel_digests != 1) {
      fail("template must contain one indented release.kernel_digest when an override is supplied")
    }
    if (firecracker_digest != "" && firecracker_digests != 1) {
      fail("template must contain one indented release.firecracker_digest when an override is supplied")
    }
    if (runtime_base_refs != 8) {
      fail("template must contain the eight runtime_base_refs entries")
    }
  }
' "$TEMPLATE" > "$tmp"

bash "$REPO_ROOT/scripts/check-manifest-credentials.sh" "$tmp"
mv "$tmp" "$OUTPUT"
trap - EXIT
chmod 0644 "$OUTPUT"
printf 'materialized %s from %s (release=%s, manifest hash computed by caller)\n' "$OUTPUT" "${TEMPLATE#"$REPO_ROOT"/}" "$release_id"
