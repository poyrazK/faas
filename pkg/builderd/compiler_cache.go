// adr: 20270102110000 — the builderd side of an app's kept compiler output.
package builderd

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// CompilerCacheEnv keeps an app's compiler output (Go's build cache, Cargo's
// target directory, the bundler caches of Node builds) between its builds,
// beside its dependency cache. Default off.
const CompilerCacheEnv = "FAAS_BUILD_COMPILER_CACHE"

// ParseCompilerCache parses a CompilerCacheEnv value. An unparsable value is
// an error so a typo fails startup.
func ParseCompilerCache(raw string) (bool, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false, nil
	}
	on, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s must be a boolean (got %q)", CompilerCacheEnv, raw)
	}
	return on, nil
}

// dropCompilerCache removes the compiler output from a staged dependency cache
// that came from another app of the account: an app only reuses its own.
func dropCompilerCache(staged string) error {
	archives, err := filepath.Glob(filepath.Join(staged, api.BuildCompilerCachePrefix+"*"))
	if err != nil {
		return err
	}
	for _, archive := range archives {
		if err := os.Remove(archive); err != nil {
			return fmt.Errorf("drop another app's compiler output: %w", err)
		}
	}
	return nil
}
