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

	"github.com/onebox-faas/faas/pkg/sharedruntime"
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

func planStep(plan map[string]any, name string) map[string]any {
	for _, raw := range plan["steps"].([]any) {
		if step := raw.(map[string]any); step["name"] == name {
			return step
		}
	}
	return nil
}

func TestDropRailpackRuntimeMise(t *testing.T) {
	before := readRailpackNodePlan(t)
	miseCommands := miseTestMarshal(t, planStep(before, railpackMiseStep)["commands"])
	out, changed, err := dropRailpackRuntimeMise(miseTestMarshal(t, before), "", "")
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	var plan map[string]any
	if err := json.Unmarshal(out, &plan); err != nil {
		t.Fatal(err)
	}
	// Build steps keep mise: packages:mise is untouched and later steps still
	// read it.
	if got := miseTestMarshal(t, planStep(plan, railpackMiseStep)["commands"]); string(got) != string(miseCommands) {
		t.Fatalf("packages:mise changed:\n%s\nwant\n%s", got, miseCommands)
	}
	runtime := planStep(plan, railpackMiseRuntimeStep)
	if runtime == nil {
		t.Fatal("no deploy-only shim step")
	}
	if got := miseTestMarshal(t, runtime["inputs"]); string(got) != `[{"step":"packages:mise"}]` {
		t.Fatalf("shim step inputs: %s", got)
	}
	cmd := runtime["commands"].([]any)[0].(map[string]any)["cmd"].(string)
	if !strings.Contains(cmd, "mise bin-paths") || !strings.Contains(cmd, "/mise/shims") {
		t.Fatalf("shim step command: %s", cmd)
	}
	var includes []string
	for _, raw := range plan["deploy"].(map[string]any)["inputs"].([]any) {
		input := raw.(map[string]any)
		if input["step"] == railpackMiseStep {
			t.Fatalf("deploy still copies from packages:mise: %v", input)
		}
		if input["step"] == railpackMiseRuntimeStep {
			for _, entry := range input["include"].([]any) {
				includes = append(includes, entry.(string))
			}
		}
	}
	if slices.Contains(includes, railpackMiseBinary) || slices.Contains(includes, railpackMiseState) {
		t.Fatalf("image still copies mise: %v", includes)
	}
	for _, want := range []string{"/mise/shims", "/mise/installs", "/etc/mise/config.toml"} {
		if !slices.Contains(includes, want) {
			t.Fatalf("image lost %s: %v", want, includes)
		}
	}
	if _, again, _ := dropRailpackRuntimeMise(out); again {
		t.Fatal("rewrote an already rewritten plan")
	}
}

func TestDropRailpackRuntimeMiseLeavesUnknownPlans(t *testing.T) {
	type tc struct {
		edit     func(map[string]any)
		commands []string
	}
	for name, c := range map[string]tc{
		"start command calls mise": {edit: func(p map[string]any) {
			p["deploy"].(map[string]any)["startCommand"] = "mise exec -- node index.js"
		}},
		"quoted start command calls mise": {edit: func(p map[string]any) {
			p["deploy"].(map[string]any)["startCommand"] = "sh -c 'mise run start'"
		}},
		"app start command calls mise": {commands: []string{"mise run start", ""}},
		"release command calls mise":   {commands: []string{"", `bash -lc "mise x -- node migrate.js"`}},
		"later step copies the shims": {edit: func(p map[string]any) {
			d := p["deploy"].(map[string]any)
			d["inputs"] = append(d["inputs"].([]any), map[string]any{"step": "build", "include": []any{"/mise/shims", "/mise/installs"}})
		}},
		"later step copies all of /mise": {edit: func(p map[string]any) {
			d := p["deploy"].(map[string]any)
			d["inputs"] = append(d["inputs"].([]any), map[string]any{"step": "build", "include": []any{"/mise"}})
		}},
		"no mise step": {edit: func(p map[string]any) {
			var kept []any
			for _, raw := range p["steps"].([]any) {
				if raw.(map[string]any)["name"] != railpackMiseStep {
					kept = append(kept, raw)
				}
			}
			p["steps"] = kept
		}},
		"no shims dir": {edit: func(p map[string]any) {
			delete(planStep(p, railpackMiseStep)["variables"].(map[string]any), "MISE_SHIMS_DIR")
		}},
		"no mise install": {edit: func(p map[string]any) {
			planStep(p, railpackMiseStep)["commands"] = []any{map[string]any{"path": "/mise/shims"}}
		}},
		"binary not copied": {edit: func(p map[string]any) {
			for _, raw := range p["deploy"].(map[string]any)["inputs"].([]any) {
				if input := raw.(map[string]any); input["step"] == railpackMiseStep {
					input["include"] = []any{"/mise/installs"}
				}
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			plan := readRailpackNodePlan(t)
			if c.edit != nil {
				c.edit(plan)
			}
			in := miseTestMarshal(t, plan)
			out, changed, err := dropRailpackRuntimeMise(in, c.commands...)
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
		"":                                    false,
		"npm run start":                       false,
		"node index.js":                       false,
		"node premise.js":                     false,
		"mise run start":                      true,
		"/usr/local/bin/mise x -- bun":        true,
		"cd app && mise exec -- node":         true,
		"sh -c 'mise run start'":              true,
		`bash -lc "mise x -- node server.js"`: true,
		"FOO=1 mise run start":                true,
		"echo `mise current`":                 true,
	} {
		if got := callsMise(command); got != want {
			t.Errorf("callsMise(%q)=%v, want %v", command, got, want)
		}
	}
}

func TestPathsOverlap(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"/mise/shims", "/mise/shims", true},
		{"/mise", "/mise/shims", true},
		{"/", "/mise/shims", true},
		{"/mise/shims/node", "/mise/shims", true},
		{"/mise/installs", "/mise/shims", false},
		{"/mise/shimsx", "/mise/shims", false},
		{".", "/mise/shims", false},
	} {
		if got := pathsOverlap(c.a, c.b); got != c.want {
			t.Errorf("pathsOverlap(%q, %q)=%v, want %v", c.a, c.b, got, c.want)
		}
	}
}

// The shim command repoints shims at the first matching tool, links ELF
// binaries, wraps anything else, and keeps shims it cannot resolve (links and
// file-mode scripts) working through a private copy of mise.
func TestRailpackMiseShimCommand(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("no sh")
	}
	root := t.TempDir()
	shims := filepath.Join(root, "shims")
	first := filepath.Join(root, "installs", "node", "22", "bin")
	second := filepath.Join(root, "installs", "other", "1", "bin")
	fakeBin := filepath.Join(root, "fakebin")
	for _, dir := range []string{shims, first, second, fakeBin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeExec := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := func(target, name string) {
		t.Helper()
		if err := os.Symlink(target, name); err != nil {
			t.Fatal(err)
		}
	}
	// node: a link to an ELF binary (the test's own sh). npm: a script.
	// npx: a link to a script. Both bin dirs hold "tool"; the first must win.
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	link(sh, filepath.Join(first, "node"))
	writeExec(filepath.Join(first, "npm"), "#!/bin/sh\necho npm\n")
	writeExec(filepath.Join(root, "npx-cli.sh"), "#!/bin/sh\necho npx\n")
	link(filepath.Join(root, "npx-cli.sh"), filepath.Join(first, "npx"))
	writeExec(filepath.Join(first, "tool"), "#!/bin/sh\necho first\n")
	writeExec(filepath.Join(second, "tool"), "#!/bin/sh\necho second\n")
	// A stand-in mise: `mise bin-paths` lists both installs in PATH order.
	mise := filepath.Join(fakeBin, "mise")
	writeExec(mise, "#!/bin/sh\necho "+first+"\necho "+second+"\n")
	for _, name := range []string{"node", "npm", "npx", "tool", "orphan"} {
		link(mise, filepath.Join(shims, name))
	}
	writeExec(filepath.Join(shims, "filemode"), "#!/bin/sh\nexec mise x -- filemode \"$@\"\n")

	cmd := strings.ReplaceAll(railpackMiseShimCommand(shims), railpackMiseBinary, mise)
	run := exec.Command("sh", "-c", cmd)
	run.Env = append(os.Environ(), "PATH="+fakeBin+":/usr/bin:/bin")
	if out, err := run.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if got, _ := os.Readlink(filepath.Join(shims, "node")); got != filepath.Join(first, "node") {
		t.Fatalf("node shim -> %q, want a link to the binary", got)
	}
	for name, want := range map[string]string{"npm": "npm", "npx": "npx", "tool": "first"} {
		s := filepath.Join(shims, name)
		if info, err := os.Lstat(s); err != nil || !info.Mode().IsRegular() {
			t.Fatalf("%s shim is not a wrapper: %v %v", name, info, err)
		}
		if out, err := exec.Command(s).CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != want {
			t.Fatalf("%s wrapper: %q %v, want %q", name, out, err, want)
		}
	}
	for _, name := range []string{"orphan", "filemode"} {
		if got, _ := os.Readlink(filepath.Join(shims, name)); got != filepath.Join(shims, ".mise") {
			t.Fatalf("%s shim -> %q, want the mise copy", name, got)
		}
	}
	if _, err := os.Stat(filepath.Join(shims, ".mise")); err != nil {
		t.Fatalf("mise copy missing: %v", err)
	}
}

// A shim command that cannot write still exits 0: it never fails the build.
func TestRailpackMiseShimCommandNeverFails(t *testing.T) {
	cmd := strings.ReplaceAll(railpackMiseShimCommand("/nonexistent/shims"), railpackMiseBinary, "/nonexistent/mise")
	run := exec.Command("sh", "-c", cmd)
	run.Env = append(os.Environ(), "PATH=/usr/bin:/bin")
	if out, err := run.CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

// The guest classifies the shared runtime from the plan after this rewrite,
// so the deploy-only step must not cost an app its /app-only layer.
func TestDropRailpackRuntimeMiseKeepsSharedRuntimeVerdict(t *testing.T) {
	plan := readRailpackNodePlan(t)
	// The builder VM's shape: the platform runner base, no apt step.
	plan["deploy"].(map[string]any)["base"] = map[string]any{"image": "registry.gregale.dev/runner-node24@sha256:" + strings.Repeat("ab", 32)}
	before := miseTestMarshal(t, plan)
	after, changed, err := dropRailpackRuntimeMise(before, "", "")
	if err != nil || !changed {
		t.Fatalf("changed=%v err=%v", changed, err)
	}
	const pkg = `{"scripts":{"start":"node index.js"}}`
	want := sharedruntime.ClassifyNode(before, []byte(pkg))
	if !want.Eligible {
		t.Fatalf("fixture not eligible before the rewrite: %+v", want)
	}
	if got := sharedruntime.ClassifyNode(after, []byte(pkg)); got.Eligible != want.Eligible || got.Reason != want.Reason || !slices.Equal(got.Start, want.Start) {
		t.Fatalf("verdict after rewrite = %+v, want %+v", got, want)
	}
}
