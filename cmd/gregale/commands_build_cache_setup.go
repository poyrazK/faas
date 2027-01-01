// adr: 20270101141700 — how to point each build tool at the shared build cache.
package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

const buildCacheSetupUsage = "usage: gregale build cache setup <turborepo|nx|go|sccache|ccache|gradle|bazel>"

// buildCacheTools are the settings of each build tool. URL is the tool's base
// address, and $KEY a shell variable with the API key; the output never holds
// a key.
var buildCacheTools = map[string]string{
	"turborepo": `export TURBO_API=URL
export TURBO_TEAM=gregale
export TURBO_TOKEN=$KEY

# With a read key, also:
export TURBO_CACHE=local:rw,remote:r`,

	"nx": `export NX_SELF_HOSTED_REMOTE_CACHE_SERVER=URL
export NX_SELF_HOSTED_REMOTE_CACHE_ACCESS_TOKEN=$KEY`,

	"go": `export FAAS_TOKEN=$KEY
export GOCACHEPROG="gregale build cache go"

# Results are shared between checkouts in different folders only with:
go build -trimpath ./...`,

	"sccache": `export RUSTC_WRAPPER=sccache
export CARGO_INCREMENTAL=0
export SCCACHE_WEBDAV_ENDPOINT=URL
export SCCACHE_WEBDAV_TOKEN=$KEY`,

	"ccache": `export CCACHE_REMOTE_STORAGE="URL|bearer-token=$KEY"`,

	"gradle": `# settings.gradle.kts
buildCache {
    remote<HttpBuildCache> {
        url = uri("URL/")
        isPush = true // false with a read key
        credentials {
            username = "gregale"
            password = System.getenv("KEY")
        }
    }
}

# Run with: gradle --build-cache build`,

	"bazel": `bazel build //... \\
  --remote_cache=URL \\
  --remote_header="Authorization=Bearer $KEY"

# With a read key, also: --remote_upload_local_results=false`,
}

func cmdBuildCacheSetup(args []string) int {
	fs := newFlagSet("build-cache setup", flag.ContinueOnError)
	if err := parseInterspersed(fs, args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	settings, ok := buildCacheTools[fs.Arg(0)]
	if fs.NArg() != 1 || !ok {
		PrintUsage(os.Stderr, buildCacheSetupUsage, "build-cache")
		return 1
	}
	tool := fs.Arg(0)
	url := strings.TrimRight(apiBase(), "/") + api.BuildCachePath(tool)
	if tool == "turborepo" {
		url = strings.TrimRight(apiBase(), "/") + api.BuildCacheTurboPath
	}
	settings = strings.ReplaceAll(settings, "URL", url)
	if jsonOutput {
		if err := writeJSON(map[string]string{"tool": tool, "url": url, "settings": settings}); err != nil {
			return printErr("Build cache", err)
		}
		return 0
	}
	_, _ = fmt.Fprintf(osStdout, `%s

Create the key for main's builds, sandboxes and laptops you trust:

  gregale key create build-cache --scopes build_cache:write

Pull requests get a key that cannot change what main reuses:

  gregale key create build-cache-pr --scopes build_cache:read
`, settings)
	return 0
}
