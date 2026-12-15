//go:build linux

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sharedruntime"
)

// miseRuntimeHelperValue selects the helper that keeps the mise binary out of
// Railpack app images (ADR-20261213190000).
const miseRuntimeHelperValue = "mise-runtime"

const (
	railpackMiseStep        = "packages:mise"
	railpackMiseRuntimeStep = sharedruntime.ToolchainRuntimeStep
	railpackMiseBinary      = "/usr/local/bin/mise"
	railpackMiseState       = "/root/.local/state/mise"
)

// railpackMiseShimCommand points every shim at the tool it stands for, so the
// image runs its tools without mise. It runs in a deploy-only step: build
// steps keep mise's shims and the environment mise gives the tools they run.
//
//   - The first bin directory that holds a name wins, as on PATH.
//   - A name whose resolved target is an ELF binary gets a link. Anything else
//     gets a two-line exec wrapper, so a script sees its real path: mise's
//     node bin/npm resolves itself with readlink when reached through a link,
//     and the runtime base has no readlink.
//   - A shim still left on mise (one mise bin-paths does not list, a link or a
//     file-mode script) runs through a copy of mise beside the shims, so only
//     an image with such a tool pays for the binary.
//
// Every step is best effort: a shim that cannot be rewritten falls through to
// the copy of mise, and the command never fails the build.
func railpackMiseShimCommand(shims string) string {
	q := shellQuote(shims)
	return "sh -c " + shellQuote(`elf=$(printf '\177ELF')
done_list=$(mktemp) || done_list=/tmp/mise-shims-done
: > "$done_list"
for d in $(mise bin-paths 2>/dev/null); do
  for f in "$d"/*; do
    [ -f "$f" ] && [ -x "$f" ] || continue
    n=${f##*/}
    grep -qxF "$n" "$done_list" 2>/dev/null && continue
    s=`+q+`/"$n"
    if [ "$(head -c 4 "$(readlink -f "$f")" 2>/dev/null)" = "$elf" ]; then
      ln -sfn "$f" "$s.tmp" && mv -f "$s.tmp" "$s" || continue
    else
      w=$(printf %s "$f" | sed "s/'/'\\\\''/g")
      printf '#!/bin/sh\nexec '"'"'%s'"'"' "$@"\n' "$w" > "$s.tmp" && chmod 0755 "$s.tmp" && mv -f "$s.tmp" "$s" || { rm -f "$s.tmp"; continue; }
    fi
    printf '%s\n' "$n" >> "$done_list"
  done
done
mise_real=$(readlink -f `+railpackMiseBinary+` 2>/dev/null)
for s in `+q+`/*; do
  n=${s##*/}
  grep -qxF "$n" "$done_list" 2>/dev/null && continue
  if [ -L "$s" ]; then
    [ "$(readlink -f "$s")" = "$mise_real" ] || continue
  elif [ -f "$s" ]; then
    grep -q mise "$s" 2>/dev/null || continue
  else
    continue
  fi
  if [ -e `+q+`/.mise ] || cp `+railpackMiseBinary+` `+q+`/.mise; then
    ln -sfn `+q+`/.mise "$s.tmp" && mv -f "$s.tmp" "$s"
  fi
done
rm -f "$done_list"
exit 0`)
}

// dropRailpackRuntimeMise rewrites a Railpack plan so the deployed image
// carries the installed tools but not mise itself. The shims are rewritten in
// a new deploy-only step taken from packages:mise, and the deploy input copies
// the shims and tools from it, without the mise binary or its state. Build
// steps still read packages:mise unchanged.
//
// It reports false, with the plan unchanged, when the plan is not the shape it
// knows: no packages:mise step, no shims directory, no mise install, no copy of
// the binary, another deploy input that copies the shims from a later step
// (corepack plans), or a start or release command that calls mise.
func dropRailpackRuntimeMise(data []byte, commands ...string) ([]byte, bool, error) {
	var plan map[string]any
	if err := json.Unmarshal(data, &plan); err != nil || plan == nil {
		return nil, false, fmt.Errorf("invalid Railpack plan")
	}
	deploy, ok := plan["deploy"].(map[string]any)
	if !ok {
		return data, false, nil
	}
	start, _ := deploy["startCommand"].(string)
	for _, command := range append([]string{start}, commands...) {
		if callsMise(command) {
			return data, false, nil
		}
	}
	steps, _ := plan["steps"].([]any)
	var miseStep map[string]any
	for _, raw := range steps {
		step, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		switch step["name"] {
		case railpackMiseStep:
			miseStep = step
		case railpackMiseRuntimeStep:
			return data, false, nil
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
	installs := false
	stepCommands, _ := miseStep["commands"].([]any)
	for _, raw := range stepCommands {
		if command, ok := raw.(map[string]any); ok && command["cmd"] == "mise install" {
			installs = true
		}
	}
	if !installs {
		return data, false, nil
	}
	inputs, _ := deploy["inputs"].([]any)
	var miseInput map[string]any
	for _, raw := range inputs {
		input, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if input["step"] == railpackMiseStep && miseInput == nil {
			miseInput = input
			continue
		}
		include, _ := input["include"].([]any)
		for _, entry := range include {
			if p, ok := entry.(string); ok && pathsOverlap(p, shims) {
				return data, false, nil
			}
		}
	}
	if miseInput == nil {
		return data, false, nil
	}
	include, _ := miseInput["include"].([]any)
	kept := make([]any, 0, len(include))
	dropped := false
	for _, entry := range include {
		if entry == railpackMiseBinary || entry == railpackMiseState {
			dropped = dropped || entry == railpackMiseBinary
			continue
		}
		kept = append(kept, entry)
	}
	if !dropped {
		return data, false, nil
	}
	miseInput["include"] = kept
	miseInput["step"] = railpackMiseRuntimeStep
	runtimeVariables := make(map[string]any, len(variables))
	for key, value := range variables {
		runtimeVariables[key] = value
	}
	plan["steps"] = append(steps, map[string]any{
		"name":      railpackMiseRuntimeStep,
		"inputs":    []any{map[string]any{"step": railpackMiseStep}},
		"variables": runtimeVariables,
		"commands": []any{map[string]any{
			"cmd":        railpackMiseShimCommand(shims),
			"customName": "point mise shims at installed tools",
		}},
	})
	out, err := json.Marshal(plan)
	if err != nil {
		return nil, false, err
	}
	return out, true, nil
}

// pathsOverlap reports whether one absolute path is the other or holds it.
func pathsOverlap(a, b string) bool {
	a, b = path.Clean(a), path.Clean(b)
	if !path.IsAbs(a) {
		a = path.Join("/app", a)
	}
	within := func(child, parent string) bool {
		return child == parent || parent == "/" || strings.HasPrefix(child, parent+"/")
	}
	return within(a, b) || within(b, a)
}

// callsMise reports whether a command runs mise directly, including through a
// quoted shell (`sh -c 'mise run start'`) or an env prefix.
func callsMise(command string) bool {
	for _, field := range strings.FieldsFunc(command, func(r rune) bool {
		return strings.ContainsRune(" \t\n;&|()'\"`=", r)
	}) {
		if path.Base(field) == "mise" {
			return true
		}
	}
	return false
}

// runMiseRuntime rewrites the plan at args[0] in place. args[1:] are the
// app's own start and release commands. Any failure leaves the plan as
// Railpack wrote it, so the image keeps mise.
func runMiseRuntime(args []string) int {
	if len(args) < 1 {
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
	out, changed, err := dropRailpackRuntimeMise(data, args[1:]...)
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
