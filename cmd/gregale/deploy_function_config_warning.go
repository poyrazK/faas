package main

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

// warnIgnoredFunctionConfig names the settings a handler file declares that a
// deploy of one function does not apply: only the functions of a project read
// config from code (ADR-20261107193000).
func warnIgnoredFunctionConfig(w io.Writer, sourceDir, slug, runtime, handler string) {
	stem, _, _ := strings.Cut(handler, ".")
	if stem == "" {
		return
	}
	for _, ext := range []string{".js", ".mjs", ".py"} {
		config, found, err := gregalemanifest.ReadInlineConfig(sourceDir, stem+ext)
		if err != nil || !found {
			continue
		}
		keys := slices.DeleteFunc(slices.Clone(config.Keys), func(key string) bool {
			return key == "runtime" && config.Spec.Runtime == runtime
		})
		if len(keys) == 0 {
			return
		}
		hint := ""
		if slices.Contains(keys, "concurrency") {
			hint = fmt.Sprintf(" For concurrency alone, run `gregale app %s --function-concurrency N` and deploy again.", slug)
		}
		PrintWarn(w, "%s declares settings this deploy does not apply: %s. Move the function to functions/<name>/ or list it under functions: in gregale.yaml, then run `gregale deploy` from the project.%s",
			config.File, strings.Join(keys, ", "), hint)
		return
	}
}
