// adr: 958
package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestEnsureTracingNodeBundle(t *testing.T) {
	on := &api.TracingConfig{Enabled: true}
	image := filepath.Join(t.TempDir(), "node.cjs")
	if err := os.WriteFile(image, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, image string
		cfg         *api.TracingConfig
		want        bool
	}{
		{"built app without the runner's bootstrap", "/nonexistent/node.cjs", on, true},
		{"runner image keeps its own", image, on, false},
		{"tracing off", "/nonexistent/node.cjs", &api.TracingConfig{}, false},
		{"no tracing config", "/nonexistent/node.cjs", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target := filepath.Join(t.TempDir(), "gregale", "node-tracing.cjs")
			for range 2 { // a restart finds the file in place
				if err := ensureTracingNodeBundle(tc.cfg, tc.image, target); err != nil {
					t.Fatal(err)
				}
			}
			if pathExists(target) != tc.want {
				t.Fatalf("bundle written = %v, want %v", !tc.want, tc.want)
			}
			want := tc.image
			if tc.image != image {
				want = target
			}
			if got := tracingNodeBootstrap(pathExists, tc.image, target); got != want {
				t.Fatalf("bootstrap = %s, want %s", got, want)
			}
		})
	}
}

// The bundle must hold everything it needs: a build that still resolved a
// package from disk traced nothing in a customer's image. The hook for
// function requests is registered only after the SDK started.
func TestTracingNodeBundleStartsAlone(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	target := filepath.Join(t.TempDir(), "node-tracing.cjs")
	if err := ensureTracingNodeBundle(&api.TracingConfig{Enabled: true}, "/nonexistent", target); err != nil {
		t.Fatal(err)
	}
	run := func() string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, node, "--require", target, "-e",
			"console.log(typeof globalThis[Symbol.for('gregale.tracing.functionRequest.v1')]); process.exit(0)")
		cmd.Env = append(os.Environ(), "FAAS_TRACING_ENABLED=1", "OTEL_TRACES_EXPORTER=otlp", "OTEL_METRICS_EXPORTER=none", "OTEL_LOGS_EXPORTER=none")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("node: %v\n%s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if got := run(); got != "function" {
		t.Fatalf("SDK hook = %q, want function", got)
	}
	// An old Node cannot parse the bundle; the app still starts.
	broken := filepath.Join(filepath.Dir(target), "node-tracing-bundle.cjs")
	if err := os.Remove(broken); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(broken, []byte("this is not javascript {"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := run(); got != "undefined" {
		t.Fatalf("app with an unparsable bundle printed %q", got)
	}
}
