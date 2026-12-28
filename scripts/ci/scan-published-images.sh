#!/usr/bin/env bash
# Rescan the published platform images for the nightly CVE monitor (ADR-131).
#
# images.yml gates each image only when it is rebuilt, so an advisory
# published after the build stays invisible until the next rebuild. imaged
# stages the `:latest` tag of every image below (pkg/imaged/base.go), so that
# tag is what new deploys run on. Each report lands in OUTPUT_DIR/<image>.json
# for normalize-cve-results.sh. A pull or scanner error fails the run; an
# image that cannot be scanned is unknown exposure, not a clean result.

set -euo pipefail

output_dir=${1:?usage: scan-published-images.sh OUTPUT_DIR}
repo_root=$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)
grype_bin=${GRYPE_BIN:-grype}
registry=${CVE_MONITOR_IMAGE_REGISTRY:-ghcr.io/poyrazk}
platform=${CVE_MONITOR_IMAGE_PLATFORM:-linux/amd64}

# Keep in sync with the runtime matrix in .github/workflows/images.yml plus
# builder-base; scripts/ci/cve-monitor_test.sh fails when they drift.
images=(
  builder-base
  base-debian-parent
  base-minimal
  runner-node22
  runner-node24
  runner-python312
  runner-python313
  execution-python-data-v1
  runner-go124
  runner-go124-alpine
  agent-base
  sandbox-code-interpreter
  sandbox-ubuntu
  sandbox-desktop
)

mkdir -p "${output_dir}"
for image in "${images[@]}"; do
  config_args=()
  # An image's version-pinned exceptions live in images/<image>.grype.yaml
  # (ADR-053 for the Debian parent, ADR 20261024132405 for runtimes); an
  # image without one is reported unfiltered.
  if [[ -f ${repo_root}/images/${image}.grype.yaml ]]; then
    config_args=(-c "${repo_root}/images/${image}.grype.yaml")
  fi
  echo "scanning ${registry}/${image}:latest (${platform})"
  "${grype_bin}" "registry:${registry}/${image}:latest" \
    --platform "${platform}" \
    ${config_args[@]+"${config_args[@]}"} \
    -o json > "${output_dir}/${image}.json"
done

# The python-data-v1 run profile boots a digest pinned in group_vars, which no
# release moves, so a clean `:latest` says nothing about what nodes run.
pin_file=${CVE_MONITOR_CODE_RUNS_VARS:-${repo_root}/deploy/ansible/group_vars/compute_nodes/code_runs.yml}
pin_line=$(grep -E '^faas_code_runs_python_data_image:' "${pin_file}" || true)
pin=$(sed -nE 's/^faas_code_runs_python_data_image: "?([^" ]+@sha256:[0-9a-f]{64})"?$/\1/p' <<<"${pin_line}")
if [[ -n ${pin} ]]; then
  echo "scanning ${pin} (${platform})"
  "${grype_bin}" "registry:${pin}" \
    --platform "${platform}" \
    -c "${repo_root}/images/execution-python-data-v1.grype.yaml" \
    -o json > "${output_dir}/execution-python-data-v1-pinned.json"
elif [[ -n ${pin_line} && ${pin_line} != 'faas_code_runs_python_data_image: ""' ]]; then
  echo "cannot read the pinned run profile image from ${pin_file}: ${pin_line}" >&2
  exit 1
fi
