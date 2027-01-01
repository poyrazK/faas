package main_test

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/cmd/gregale/templates"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/deploydiff"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
)

// adr: 122
func TestDeployInvalidIntentFailsBeforeNetwork(t *testing.T) {
	var requests atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		http.Error(w, "unexpected request", http.StatusInternalServerError)
	}))
	defer srv.Close()
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_test")

	cases := []struct {
		name string
		args []string
	}{
		{"function missing runtime", []string{"--name", "valid-app", "--function", "--tarball", "missing.tgz"}},
		{"unsupported runtime", []string{"--name", "valid-app", "--function", "--runtime", "ruby3", "--tarball", "missing.tgz"}},
		{"app with function fields", []string{"--name", "valid-app", "--app", "--runtime", "node22", "--image", validDeployTestImage()}},
		{"invalid protocol", []string{"--name", "valid-app", "--app-protocol", "HTTP2", "--image", validDeployTestImage()}},
		{"invalid traffic", []string{"--name", "valid-app", "--traffic-percent", "101", "--image", validDeployTestImage()}},
		{"no traffic with traffic percent", []string{"--name", "valid-app", "--no-traffic", "--traffic-percent", "0", "--image", validDeployTestImage()}},
		{"no traffic with safe", []string{"--name", "valid-app", "--no-traffic", "--safe", "--image", validDeployTestImage()}},
		{"no traffic with canary", []string{"--name", "valid-app", "--no-traffic", "--canary-preset", "balanced", "--image", validDeployTestImage()}},
		{"unknown canary", []string{"--name", "valid-app", "--canary-preset", "mystery", "--image", validDeployTestImage()}},
		{"stages without custom", []string{"--name", "valid-app", "--canary-stages", "100@0s", "--image", validDeployTestImage()}},
		{"invalid image", []string{"--name", "valid-app", "--image", "registry.example/app:latest"}},
		{"invalid slug", []string{"--name", "Invalid_App", "--image", validDeployTestImage()}},
		{"conflicting tenant policy flags", []string{"--name", "valid-app", "--platform-tenant-required=false", "--no-platform-tenant-required=false", "--image", validDeployTestImage()}},
		{"create only deployment flags", []string{"--create-only", "--name", "valid-app", "--app", "--no-wait", "--reason", "release"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			before := requests.Load()
			if code := main.CmdDeployTarball(tc.args); code == 0 {
				t.Fatalf("cmdDeployTarball(%v) returned success", tc.args)
			}
			if got := requests.Load(); got != before {
				t.Fatalf("invalid deploy made %d HTTP request(s)", got-before)
			}
		})
	}
}

func validDeployTestImage() string {
	return "registry.example.com/team/app@sha256:" + fmt.Sprintf("%064x", 1)
}

// adr: 090
func TestValidateSingleAppManifestTargets(t *testing.T) {
	write := func(t *testing.T, body string) string {
		t.Helper()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "gregale.yaml"), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	if err := main.ValidateSingleAppManifestTargets(write(t, "triggers:\n  - kind: cron\n    app: typo-app\n    schedule: '* * * * *'\n    path: /tick\n"), "real-app"); err == nil {
		t.Fatal("mismatched trigger target was accepted")
	}
	if err := main.ValidateSingleAppManifestTargets(write(t, "triggers:\n  - kind: queue\n    app: real-app\n    slug: jobs\n    config: {mode: queue}\n"), "real-app"); err == nil {
		t.Fatal("non-cron trigger was silently accepted on the cron-only path")
	}
	if err := main.ValidateSingleAppManifestTargets(write(t, "async_routes:\n  - app: typo-app\n    name: create-report\n    match_host: reports.example.com\n    match_path: /reports\n"), "real-app"); err == nil {
		t.Fatal("mismatched async route target was accepted")
	}
	if err := main.ValidateSingleAppManifestTargets(write(t, "async_routes:\n  - app: real-app\n    name: create-report\n    match_host: reports.example.com\n    match_path: /reports\n"), "real-app"); err != nil {
		t.Fatalf("matching async route target: %v", err)
	}
	inbox := write(t, "triggers:\n  - kind: realtime\n    slug: inbox\n    config: {endpoint_id: 6f1c2a4e-1d9b-4c7a-9a39-0b8d6f0f4c11, channel: inbox, group: g}\n")
	if err := main.ValidateSingleAppManifestTargets(inbox, "real-app"); err != nil {
		t.Fatalf("realtime trigger without an app belongs to the deployed app: %v", err)
	}
	if err := main.ValidateProjectManifestConfig(inbox); err == nil || !strings.Contains(err.Error(), "names no app") {
		t.Fatalf("project deploy = %v, want a refusal: it would drop a realtime trigger without an app", err)
	}
	if err := main.ValidateProjectManifestConfig(write(t, "async_routes:\n  - app: reports\n    name: create-report\n    match_host: reports.example.com\n    match_path: /reports\n")); err != nil {
		t.Fatalf("project deploy async_routes: %v", err)
	}
}

// adr: 20261218143724 — every starter passes the manifest check of its own
// deploy. The agent starters' realtime triggers name no app, which this check
// refused.
func TestStarterManifestsPassTheDeployCheck(t *testing.T) {
	for _, name := range templates.Names {
		t.Run(name, func(t *testing.T) {
			dir, cleanup, err := templates.MaterializeForTest(name)
			if err != nil {
				t.Fatal(err)
			}
			defer cleanup()
			m, ok, err := gregalemanifest.Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			if !ok || len(m.Functions) > 0 {
				t.Skip("not a single app's manifest")
			}
			if err := main.ValidateSingleAppManifestTargets(dir, "real-app"); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// A project deploy attaches no gregale.yaml databases: entries; it used to
// drop them silently. Each one now names the command that attaches it.
func TestProjectManifestDatabaseWarnings(t *testing.T) {
	manifest := &gregalemanifest.Manifest{Databases: []gregalemanifest.DatabaseDependency{
		{Database: "shop", App: "api", EnvironmentKey: "MIGRATION_DATABASE_URL", Access: "migration"},
		{Database: "shop"},
	}}
	got := main.ProjectManifestDatabaseWarnings(manifest)
	want := []string{
		"databases: a project deploy does not attach shop; after it applies, run `gregale postgres attach shop api --env MIGRATION_DATABASE_URL --access migration` and redeploy that app",
		"databases: a project deploy does not attach shop; after it applies, run `gregale postgres attach shop <app>` and redeploy that app",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("warnings = %q\nwant %q", got, want)
	}
	if got := main.ProjectManifestDatabaseWarnings(&gregalemanifest.Manifest{}); len(got) != 0 {
		t.Fatalf("no databases warned %q", got)
	}
}

func TestValidateSingleAppManifestTargetsRejectsEveryUnifiedKindExplicitly(t *testing.T) {
	tests := []struct {
		kind   string
		config string
	}{
		{"kafka", "slug: orders\n    config: {brokers: ['broker:9092'], topic: orders, group: workers}"},
		{"nats", "slug: telemetry\n    config: {url: 'nats://nats:4222', stream: events, subject: 'events.>', durable: faas}"},
		{"redis_streams", "slug: cache\n    config: {addr: 'redis:6379', stream: events, group: workers}"},
		{"queue", "slug: internal\n    config: {mode: queue}"},
	}
	for _, test := range tests {
		t.Run(test.kind, func(t *testing.T) {
			dir := t.TempDir()
			body := "triggers:\n  - kind: " + test.kind + "\n    app: real-app\n    " + test.config + "\n"
			if err := os.WriteFile(filepath.Join(dir, "gregale.yaml"), []byte(body), 0o600); err != nil {
				t.Fatal(err)
			}
			err := main.ValidateSingleAppManifestTargets(dir, "real-app")
			if err == nil {
				t.Fatal("non-cron manifest trigger was accepted")
			}
			for _, want := range []string{test.kind, "--no-triggers", "gregale trigger create"} {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("error %q does not contain %q", err, want)
				}
			}
		})
	}
}

// adr: 122
func TestDiffAdaptersCarryDeploymentIntent(t *testing.T) {
	traffic := 25
	vcpu := 4
	workflow := api.WorkflowSpec{Name: "release", Steps: []api.WorkflowStepSpec{{Name: "ship", Run: "real-app"}}}
	opts := main.DiffCLIOptions{
		AppConfig:      deployDiffAppConfigWithVCPU(vcpu),
		TrafficPercent: &traffic,
		Canary:         nil,
		Workflows:      []api.WorkflowSpec{workflow},
		NoTriggers:     true,
	}
	req := main.DiffRequestFromCLI(opts)
	if req.AppConfig == nil || req.AppConfig.VCPU == nil || *req.AppConfig.VCPU != vcpu {
		t.Fatalf("server diff lost vcpu: %+v", req.AppConfig)
	}
	if req.TrafficPercent == nil || *req.TrafficPercent != traffic || len(req.Workflows) != 1 {
		t.Fatalf("server diff lost rollout/workflow intent: %+v", req)
	}
	pending := main.BuildPending(t.Context(), nil, opts, deployEmptyBaseline())
	if pending.Crons != nil {
		t.Fatalf("--no-triggers projected crons: %+v", pending.Crons)
	}
}

func deployDiffAppConfigWithVCPU(v int) (p deploydiff.AppConfigPatch) {
	p.VCPU = &v
	return p
}

func deployEmptyBaseline() deploydiff.Baseline { return deploydiff.Baseline{} }
