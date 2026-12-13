//go:build linux

package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The fixture is `railpack plan` (0.46.1) for a Node 22 app with no
// dependencies, minus the generated mise.toml asset.
func readRailpackNodePlan(t *testing.T) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "railpack-0.46.1-node-plan.json"))
	if err != nil {
		t.Fatal(err)
	}
	var plan map[string]any
	if err := json.Unmarshal(data, &plan); err != nil {
		t.Fatal(err)
	}
	return plan
}

func miseTestMarshal(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func miseDeployIncludes(t *testing.T, plan map[string]any) []string {
	t.Helper()
	for _, raw := range plan["deploy"].(map[string]any)["inputs"].([]any) {
		input := raw.(map[string]any)
		if input["step"] == railpackMiseStep {
			var out []string
			for _, entry := range input["include"].([]any) {
				out = append(out, entry.(string))
			}
			return out
		}
	}
	t.Fatal("no packages:mise deploy input")
	return nil
}

func TestDropRailpackRuntimeMise(t *testing.T) {
	out, changed, err := dropRailpackRuntimeMise(miseTestMarshal(t, readRailpackNodePlan(t)))
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	var plan map[string]any
	if err := json.Unmarshal(out, &plan); err != nil {
		t.Fatal(err)
	}
	includes := miseDeployIncludes(t, plan)
	if slices.Contains(includes, railpackMiseBinary) || slices.Contains(includes, railpackMiseState) {
		t.Fatalf("image still copies mise: %v", includes)
	}
	for _, want := range []string{"/mise/shims", "/mise/installs", "/etc/mise/config.toml"} {
		if !slices.Contains(includes, want) {
			t.Fatalf("image lost %s: %v", want, includes)
		}
	}
	var last map[string]any
	for _, raw := range plan["steps"].([]any) {
		if step := raw.(map[string]any); step["name"] == railpackMiseStep {
			commands := step["commands"].([]any)
			last = commands[len(commands)-1].(map[string]any)
		}
	}
	cmd, _ := last["cmd"].(string)
	if !strings.Contains(cmd, "mise bin-paths") || !strings.Contains(cmd, "/mise/shims") {
		t.Fatalf("shim command not appended after mise install: %v", last)
	}
}

func TestDropRailpackRuntimeMiseLeavesUnknownPlans(t *testing.T) {
	for name, edit := range map[string]func(map[string]any){
		"start command calls mise": func(p map[string]any) {
			p["deploy"].(map[string]any)["startCommand"] = "mise exec -- node index.js"
		},
		"no mise step": func(p map[string]any) {
			var kept []any
			for _, raw := range p["steps"].([]any) {
				if raw.(map[string]any)["name"] != railpackMiseStep {
					kept = append(kept, raw)
				}
			}
			p["steps"] = kept
		},
		"no shims dir": func(p map[string]any) {
			for _, raw := range p["steps"].([]any) {
				if step := raw.(map[string]any); step["name"] == railpackMiseStep {
					delete(step["variables"].(map[string]any), "MISE_SHIMS_DIR")
				}
			}
		},
		"binary not copied": func(p map[string]any) {
			for _, raw := range p["deploy"].(map[string]any)["inputs"].([]any) {
				if input := raw.(map[string]any); input["step"] == railpackMiseStep {
					input["include"] = []any{"/mise/installs"}
				}
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			plan := readRailpackNodePlan(t)
			edit(plan)
			in := miseTestMarshal(t, plan)
			out, changed, err := dropRailpackRuntimeMise(in)
			if err != nil || changed || string(out) != string(in) {
				t.Fatalf("changed=%v err=%v", changed, err)
			}
		})
	}
	if _, _, err := dropRailpackRuntimeMise([]byte("not json")); err == nil {
		t.Fatal("invalid plan accepted")
	}
}

func TestCallsMise(t *testing.T) {
	for command, want := range map[string]bool{
		"npm run start":                false,
		"node index.js":                false,
		"mise run start":               true,
		"/usr/local/bin/mise x -- bun": true,
		"cd app && mise exec -- node":  true,
		"node premise.js":              false,
	} {
		if got := callsMise(command); got != want {
			t.Errorf("callsMise(%q)=%v, want %v", command, got, want)
		}
	}
}

// The shim command must repoint shims at real binaries and keep any shim it
// cannot resolve working through a private copy of the mise stand-in.
func TestRailpackMiseShimCommand(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	root := t.TempDir()
	shims := filepath.Join(root, "shims")
	bin := filepath.Join(root, "installs", "node", "22", "bin")
	fakeBin := filepath.Join(root, "fakebin")
	for _, dir := range []string{shims, bin, fakeBin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeExec := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// node: a link, as node's corepack and npx are; npm: a script, as mise's
	// npm wrapper is.
	writeExec(filepath.Join(root, "real-node"), "echo node")
	if err := os.Symlink(filepath.Join(root, "real-node"), filepath.Join(bin, "node")); err != nil {
		t.Fatal(err)
	}
	writeExec(filepath.Join(bin, "npm"), "echo npm")
	// A stand-in mise: `mise bin-paths` lists the one install.
	mise := filepath.Join(fakeBin, "mise")
	writeExec(mise, "echo "+bin)
	for _, name := range []string{"node", "npm", "orphan"} {
		if err := os.Symlink(mise, filepath.Join(shims, name)); err != nil {
			t.Fatal(err)
		}
	}
	cmd := railpackMiseShimCommand(shims)
	cmd = strings.ReplaceAll(cmd, railpackMiseBinary, mise)
	run := exec.Command("sh", "-c", cmd)
	run.Env = append(os.Environ(), "PATH="+fakeBin+":/usr/bin:/bin")
	if out, err := run.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got, _ := os.Readlink(filepath.Join(shims, "node")); got != filepath.Join(bin, "node") {
		t.Fatalf("node shim -> %s", got)
	}
	npm := filepath.Join(shims, "npm")
	if info, err := os.Lstat(npm); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("npm shim is not a wrapper: %v %v", info, err)
	}
	if out, err := exec.Command(npm).CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "npm" {
		t.Fatalf("npm wrapper: %q %v", out, err)
	}
	if got, _ := os.Readlink(filepath.Join(shims, "orphan")); got != filepath.Join(shims, ".mise") {
		t.Fatalf("orphan shim -> %s", got)
	}
	if _, err := os.Stat(filepath.Join(shims, ".mise")); err != nil {
		t.Fatalf("mise copy missing: %v", err)
	}
}
