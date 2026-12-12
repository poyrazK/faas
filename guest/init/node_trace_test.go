package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sharedruntime"
)

const nodeTracePlanFixture = `{"steps":[{"name":"build","commands":[{"cmd":"npm run build"}]}],"deploy":{"startCommand":"npm run start"}}`

// spec: §4.6
// ADR-20261130205742: the builder adds the trace to a Node app's plan in its
// workspace with the manifest's script, and leaves Next.js apps to Next.
func TestStampNodeTracePlan(t *testing.T) {
	dir := t.TempDir()
	plan := filepath.Join(dir, "plan.json")
	script, err := writeNodeTraceScript(plan, "// the trace\n")
	if err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("plan.json", nodeTracePlanFixture)
	write("package.json", `{"scripts":{"build":"react-router build","start":"react-router-serve ./build/server/index.js"}}`)
	if code := runNodeTrace([]string{plan, dir, script, "", "npx prisma migrate deploy"}); code != 0 {
		t.Fatalf("runNodeTrace = %d", code)
	}
	stamped, err := os.ReadFile(plan)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"// the trace", "npx prisma migrate deploy", "/tmp/gregale-node-trace.cjs"} {
		if !strings.Contains(string(stamped), want) {
			t.Fatalf("stamped plan lacks %q: %s", want, stamped)
		}
	}

	// A Next.js app is left to its standalone build.
	write("plan.json", nodeTracePlanFixture)
	write("package.json", `{"scripts":{"build":"next build","start":"next start"},"dependencies":{"next":"^16.0.0"}}`)
	if err := stampNodeTracePlan(plan, dir, script, "", ""); !errors.Is(err, sharedruntime.ErrNoNodeTrace) {
		t.Fatalf("Next.js app = %v, want ErrNoNodeTrace", err)
	}
	if got, _ := os.ReadFile(plan); string(got) != nodeTracePlanFixture {
		t.Fatalf("Next.js plan changed: %s", got)
	}
	// trace_dependencies: false in gregale.yaml leaves the plan alone.
	write("plan.json", nodeTracePlanFixture)
	write("package.json", `{"scripts":{"start":"node server.js"}}`)
	write("gregale.yaml", "release:\n  command: node migrate.js\ntrace_dependencies: false\n")
	if err := stampNodeTracePlan(plan, dir, script, "", ""); !errors.Is(err, sharedruntime.ErrNoNodeTrace) {
		t.Fatalf("opted out = %v, want ErrNoNodeTrace", err)
	}
	write("gregale.yaml", "trace_dependencies: true\n")
	if err := stampNodeTracePlan(plan, dir, script, "", ""); err != nil {
		t.Fatalf("trace_dependencies: true = %v", err)
	}
	// Without the script or the arguments, the build goes on as planned.
	if code := runNodeTrace([]string{plan, dir}); code != 0 {
		t.Fatalf("short args = %d", code)
	}
	if err := stampNodeTracePlan(plan, dir, filepath.Join(dir, "missing.cjs"), "", ""); err == nil {
		t.Fatal("missing script stamped the plan")
	}
}

func TestNodeTraceBuild(t *testing.T) {
	base := api.BuildManifest{NodeTrace: true, NodeTraceScript: "x", SharedRuntime: true, Framework: api.FrameworkRailpackNode}
	if !nodeTraceBuild(base) {
		t.Fatal("shared-runtime Railpack Node build not traced")
	}
	for name, m := range map[string]api.BuildManifest{
		"off":        func() api.BuildManifest { m := base; m.NodeTrace = false; return m }(),
		"no script":  func() api.BuildManifest { m := base; m.NodeTraceScript = ""; return m }(),
		"own base":   func() api.BuildManifest { m := base; m.SharedRuntime = false; return m }(),
		"function":   func() api.BuildManifest { m := base; m.Function = true; return m }(),
		"dev watch":  func() api.BuildManifest { m := base; m.DevWatchCommand = "npm run dev"; return m }(),
		"dockerfile": func() api.BuildManifest { m := base; m.Framework = api.FrameworkDockerfile; return m }(),
	} {
		if nodeTraceBuild(m) {
			t.Errorf("%s: traced", name)
		}
	}
}
