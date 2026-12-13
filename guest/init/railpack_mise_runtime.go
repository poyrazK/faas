//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// miseRuntimeHelperValue selects the helper that keeps the mise binary out of
// Railpack app images (ADR-20261213190000).
const miseRuntimeHelperValue = "mise-runtime"

const (
	railpackMiseStep   = "packages:mise"
	railpackMiseBinary = "/usr/local/bin/mise"
	railpackMiseState  = "/root/.local/state/mise"
)

// railpackMiseShimCommand points every shim at the tool it stands for, so the
// image runs its tools without mise. A tool that is a binary or already a link
// gets a link. A tool that is a script gets a two-line exec wrapper instead:
// mise's own wrappers (node's bin/npm) resolve their path with readlink when
// reached through a link, and the runtime base has no readlink. A shim mise
// cannot resolve keeps working through a copy of mise beside the shims; that
// copy costs the image the binary only when such a tool is present.
func railpackMiseShimCommand(shims string) string {
	q := shellQuote(shims)
	return "sh -c " + shellQuote(`set -e
elf=$(printf '\177ELF')
for d in $(mise bin-paths); do
  for f in "$d"/*; do
    [ -f "$f" ] && [ -x "$f" ] || continue
    s=`+q+`/"${f##*/}"
    if [ -L "$f" ] || [ "$(head -c 4 "$f")" = "$elf" ]; then
      ln -sfn "$f" "$s"
    else
      rm -f "$s"
      printf '#!/bin/sh\nexec %s "$@"\n' "'$(printf %s "$f" | sed "s/'/'\\\\''/g")'" > "$s"
      chmod 0755 "$s"
    fi
  done
done
for s in `+q+`/*; do
  [ -L "$s" ] || continue
  if [ "$(readlink -f "$s")" = "$(readlink -f `+railpackMiseBinary+`)" ]; then
    [ -e `+q+`/.mise ] || cp `+railpackMiseBinary+` `+q+`/.mise
    ln -sfn `+q+`/.mise "$s"
  fi
done`)
}

// dropRailpackRuntimeMise rewrites a Railpack plan so the deployed image
// carries the installed tools but not mise itself. It reports false, with the
// plan unchanged, when the plan is not the shape it knows: no packages:mise
// step, no shims directory, a start command that calls mise, or a deploy
// input that does not copy the binary.
func dropRailpackRuntimeMise(data []byte) ([]byte, bool, error) {
	var plan map[string]any
	if err := json.Unmarshal(data, &plan); err != nil || plan == nil {
		return nil, false, fmt.Errorf("invalid Railpack plan")
	}
	deploy, ok := plan["deploy"].(map[string]any)
	if !ok {
		return data, false, nil
	}
	if start, _ := deploy["startCommand"].(string); callsMise(start) {
		return data, false, nil
	}
	steps, _ := plan["steps"].([]any)
	var miseStep map[string]any
	for _, raw := range steps {
		if step, ok := raw.(map[string]any); ok && step["name"] == railpackMiseStep {
			miseStep = step
		}
	}
	if miseStep == nil {
		return data, false, nil
	}
	variables, _ := miseStep["variables"].(map[string]any)
	shims, _ := variables["MISE_SHIMS_DIR"].(string)
	if shims == "" || !path.IsAbs(shims) || path.Clean(shims) != shims || shims == "/" {
		return data, false, nil
	}
	commands, _ := miseStep["commands"].([]any)
	installs := false
	for _, raw := range commands {
		if command, ok := raw.(map[string]any); ok && command["cmd"] == "mise install" {
			installs = true
		}
	}
	if !installs {
		return data, false, nil
	}
	inputs, _ := deploy["inputs"].([]any)
	dropped := false
	for _, raw := range inputs {
		input, ok := raw.(map[string]any)
		if !ok || input["step"] != railpackMiseStep {
			continue
		}
		include, _ := input["include"].([]any)
		kept := make([]any, 0, len(include))
		for _, entry := range include {
			if entry == railpackMiseBinary || entry == railpackMiseState {
				dropped = dropped || entry == railpackMiseBinary
				continue
			}
			kept = append(kept, entry)
		}
		input["include"] = kept
	}
	if !dropped {
		return data, false, nil
	}
	miseStep["commands"] = append(commands, map[string]any{
		"cmd":        railpackMiseShimCommand(shims),
		"customName": "point mise shims at installed tools",
	})
	out, err := json.Marshal(plan)
	if err != nil {
		return nil, false, err
	}
	return out, true, nil
}

// callsMise reports whether a start command runs mise directly.
func callsMise(command string) bool {
	for _, field := range strings.FieldsFunc(command, func(r rune) bool {
		return r == ' ' || r == '\t' || r == ';' || r == '&' || r == '|' || r == '(' || r == ')'
	}) {
		if path.Base(field) == "mise" {
			return true
		}
	}
	return false
}

// runMiseRuntime rewrites the plan at args[0] in place. Any failure leaves
// the plan as Railpack wrote it, so the image keeps mise.
func runMiseRuntime(args []string) int {
	if len(args) != 1 {
		return 1
	}
	info, err := os.Lstat(args[0])
	if err != nil || !info.Mode().IsRegular() || info.Size() > api.PublicBuildPlanMaxBytes {
		return 1
	}
	data, err := os.ReadFile(args[0])
	if err != nil {
		return 1
	}
	out, changed, err := dropRailpackRuntimeMise(data)
	if err != nil || !changed {
		return 1
	}
	// Replace the plan whole: a partly written plan would fail the build
	// that an untouched one lets through.
	tmp := args[0] + ".mise-runtime"
	if err := os.WriteFile(tmp, out, info.Mode().Perm()); err != nil {
		_ = os.Remove(tmp)
		fmt.Fprintf(os.Stderr, "mise runtime: write plan: %v\n", err)
		return 1
	}
	if err := os.Rename(tmp, args[0]); err != nil {
		_ = os.Remove(tmp)
		fmt.Fprintf(os.Stderr, "mise runtime: replace plan: %v\n", err)
		return 1
	}
	return 0
}
