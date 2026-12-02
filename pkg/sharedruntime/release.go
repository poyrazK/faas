package sharedruntime

import (
	"path"
	"slices"
	"strings"
)

// ReasonReleasePackageManager is the reason a build keeps its toolchain
// because its release command calls a package manager the runner base does
// not ship.
const ReasonReleasePackageManager = "release_package_manager"

var nodePackageManagers = map[string]bool{"npm": true, "npx": true, "yarn": true, "pnpm": true, "bun": true, "corepack": true, "mise": true}

// ReleaseNeedsPackageManager reports whether a deployment's release command
// calls a package manager the runtime's runner base does not ship. The runner
// bases strip npm and the Python package managers, so `release: npm run
// migrate` would exit 127 on an /app-only layer; such a build keeps the
// toolchain its image installed. A command counts when any of its words names
// one, since `cd db && npm run migrate` or `sh -c "npm run migrate"` calls it.
func ReleaseNeedsPackageManager(runtime string, command []string, shell bool) bool {
	if len(command) == 0 {
		return false
	}
	isManager := func(word string) bool { return nodePackageManagers[path.Base(word)] }
	if PythonRuntime(runtime) {
		isManager = PythonPackageManager
	}
	// Exec form is scanned word by word too: ["sh", "-c", "npm run x"] and
	// ["env", "A=1", "npx", ...] reach a package manager through a wrapper.
	// A false positive only keeps the toolchain; a miss exits 127. shell is
	// kept for callers that pass the deployment's form.
	for _, script := range command {
		for _, word := range strings.FieldsFunc(script, shellWordBreak) {
			if isManager(word) {
				return true
			}
		}
	}
	return false
}

func shellWordBreak(r rune) bool {
	switch r {
	case ' ', '\t', '\n', ';', '&', '|', '(', ')', '`', '"', '\'', '$', '{', '}', '<', '>':
		return true
	}
	return false
}

// npxQuietFlags are npx flags that change nothing when the binary is
// already installed in node_modules/.bin.
var npxQuietFlags = map[string]bool{"-y": true, "--yes": true, "--no-install": true, "--no": true, "--offline": true, "--prefer-offline": true, "-q": true, "--quiet": true, "--silent": true}

// ReleaseNpxBins returns the binaries a Node release command runs through
// npx, when npx is the only package manager it calls and each use names a
// bare binary: `npx prisma migrate deploy`, `npx -y drizzle-kit migrate`.
// Such a release runs on the runner base through NpxShim, which runs the
// app's own node_modules/.bin/<bin>, instead of keeping the toolchain
// (ADR-20261130205742 amendment 1). Any other package manager, another npx
// flag, or a versioned, scoped or path package (`npx pkg@1`) returns ok
// false. Exec form words run together: ["npx", "prisma", ...].
func ReleaseNpxBins(command []string) ([]string, bool) {
	var words []string
	for _, script := range command {
		words = append(words, strings.FieldsFunc(script, shellWordBreak)...)
	}
	var bins []string
	for i := 0; i < len(words); i++ {
		name := path.Base(words[i])
		if !nodePackageManagers[name] {
			continue
		}
		if name != "npx" {
			return nil, false
		}
		i++
		for i < len(words) && npxQuietFlags[words[i]] {
			i++
		}
		if i >= len(words) || !npxBinName(words[i]) {
			return nil, false
		}
		if !slices.Contains(bins, words[i]) {
			bins = append(bins, words[i])
		}
	}
	return bins, len(bins) > 0
}

func npxBinName(word string) bool {
	if word == "" || word[0] == '-' || word[0] == '.' {
		return false
	}
	for _, r := range word {
		letter := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
		if !letter && r != '-' && r != '_' && r != '.' {
			return false
		}
	}
	return true
}

// NpxShimPath is where a layer that drops npm puts NpxShim, as a tar name;
// the runner base's PATH reaches it after /app/node_modules/.bin.
const NpxShimPath = "usr/local/bin/npx"

// NpxShim stands in for npx on a layer without npm: it runs a binary the
// app installed, from the nearest node_modules/.bin at or above the working
// directory as npx does, and installs nothing.
const NpxShim = `#!/bin/sh
# Gregale: this app ships without npm (ADR-20261130205742 amendment 1).
# npx runs binaries the app installed; it cannot download packages here.
while [ $# -gt 0 ]; do
	case "$1" in
	-y|--yes|--no-install|--no|--offline|--prefer-offline|-q|--quiet|--silent) shift ;;
	-*) echo "npx: $1 is not available: this app ships without npm. Run the binary from node_modules/.bin instead." >&2; exit 127 ;;
	*) break ;;
	esac
done
if [ $# -eq 0 ]; then
	echo "npx: no command given" >&2
	exit 127
fi
case "$1" in
*/*|*@*) echo "npx: $1: this app ships without npm, so npx runs only binaries in node_modules/.bin" >&2; exit 127 ;;
esac
dir=$(pwd)
while :; do
	if [ -x "$dir/node_modules/.bin/$1" ]; then
		bin="$dir/node_modules/.bin/$1"
		shift
		exec "$bin" "$@"
	fi
	[ "$dir" = / ] && break
	dir=$(dirname "$dir")
done
echo "npx: $1 is not installed in node_modules/.bin, and this app ships without npm to download it. Add its package to dependencies." >&2
exit 127
`
