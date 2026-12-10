#!/usr/bin/env bash
# scripts/railpack-platform-layers.sh — print every upstream pin a Railpack
# bump needs (ADR-20261031103801), taken from the release itself:
#   - the mise that Railpack pins (its core/mise/version.txt) and that mise's
#     musl asset checksums: MISE_VERSION and MISE_SHA256_* in
#     images/builder-base.Dockerfile, railpackMiseSource/Target in
#     guest/init/main_linux.go, platformLayersMiseVersion;
#   - the railpack-frontend index digest: railpackFrontendRef;
#   - the amd64 layer digests of ghcr.io/railwayapp/railpack-builder:mise-<mise>,
#     the image every plan of that Railpack starts from: platformLayers in
#     pkg/builderd/platform_blobs.go. Only amd64 layers are listed:
#     production builders are amd64.
#
# Usage: scripts/railpack-platform-layers.sh 0.46.1
#
# The unit tests only check that these pins agree with each other, not with
# upstream, so copy them from this output rather than from a build log.
set -euo pipefail

version="${1:?usage: $0 <railpack version, e.g. 0.46.1>}"
version="${version#v}"
case "$version" in
  '' | *[!0-9.]*) echo "want a Railpack version like 0.46.1, got $1" >&2; exit 2 ;;
esac

mise="$(curl -fsS "https://raw.githubusercontent.com/railwayapp/railpack/v${version}/core/mise/version.txt" | tr -d '[:space:]')"
case "$mise" in
  '' | *[!0-9.]*) echo "Railpack ${version}: unexpected core/mise/version.txt ${mise:-(empty)}" >&2; exit 1 ;;
esac
shasums="$(curl -fsSL "https://github.com/jdx/mise/releases/download/v${mise}/SHASUMS256.txt")"
mise_sum() {
  awk -v want="mise-v${mise}-linux-$1-musl.tar.gz" '{f = $2; sub(/^\*?(\.\/)?/, "", f)} f == want {print $1; found = 1} END {exit !found}' <<<"$shasums" ||
    { echo "mise ${mise}: no checksum for linux-$1-musl" >&2; exit 1; }
}
mise_amd64="$(mise_sum x64)"
mise_arm64="$(mise_sum arm64)"

accept='application/vnd.oci.image.index.v1+json, application/vnd.docker.distribution.manifest.list.v2+json, application/vnd.oci.image.manifest.v1+json, application/vnd.docker.distribution.manifest.v2+json'
token() { curl -fsS "https://ghcr.io/token?scope=repository:$1:pull" | python3 -I -c 'import json,sys; print(json.load(sys.stdin)["token"])'; }
manifest() { curl -fsS -H "Authorization: Bearer $2" -H "Accept: ${accept}" "https://ghcr.io/v2/$1/manifests/$3"; }

frontend_repo=railwayapp/railpack-frontend
frontend_digest="$(manifest "$frontend_repo" "$(token "$frontend_repo")" "v${version}" | python3 -I -c 'import hashlib,sys; print(hashlib.sha256(sys.stdin.buffer.read()).hexdigest())')"

builder_repo=railwayapp/railpack-builder
builder_token="$(token "$builder_repo")"
amd64="$(manifest "$builder_repo" "$builder_token" "mise-${mise}" | python3 -I -c 'import json,sys
m = json.load(sys.stdin)
print(next(x["digest"] for x in m["manifests"] if x.get("platform", {}).get("architecture") == "amd64" and x.get("platform", {}).get("os") == "linux"))')"

cat <<EOF
# images/builder-base.Dockerfile and .github/workflows/images.yml
RAILPACK_VERSION=${version}
MISE_VERSION=${mise}
MISE_SHA256_AMD64=${mise_amd64}
MISE_SHA256_ARM64=${mise_arm64}

// guest/init/main_linux.go (railpackMiseSource/Target end in mise-${mise})
const railpackFrontendRef = "ghcr.io/${frontend_repo}:v${version}@sha256:${frontend_digest}"

// pkg/builderd/platform_blobs.go
const platformLayersRailpackVersion = "${version}"
const platformLayersMiseVersion = "${mise}"
// ghcr.io/${builder_repo}:mise-${mise}
EOF
manifest "$builder_repo" "$builder_token" "$amd64" | python3 -I -c 'import json,sys
for layer in json.load(sys.stdin)["layers"]:
    print("\t\"%s\": {}," % layer["digest"].removeprefix("sha256:"))'
