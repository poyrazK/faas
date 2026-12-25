package gregalemanifest

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestLoad_NoManifest(t *testing.T) {
	dir := t.TempDir()
	m, ok, err := Load(dir)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if ok {
		t.Errorf("ok = true, want false (no manifest present)")
	}
	if m != nil {
		t.Errorf("m = %+v, want nil", m)
	}
}

// adr: 231 — HTTP function queue bindings are push-only.
func TestQueueBindingHTTPRequiresPush(t *testing.T) {
	for _, tc := range []struct {
		mode    string
		wantErr bool
	}{
		{mode: "push"},
		{mode: "pull", wantErr: true},
	} {
		binding := QueueBinding{Name: "default", QueueName: "default", Mode: tc.mode, WorkloadClass: "http"}
		err := binding.Validate()
		if (err != nil) != tc.wantErr {
			t.Errorf("mode %q: Validate() = %v, want error = %t", tc.mode, err, tc.wantErr)
		}
	}
}

func TestLoad_YAMLPresent(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gregale.yaml"), []byte("triggers: []\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	m, ok, err := Load(dir)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if !ok {
		t.Fatalf("ok = false, want true")
	}
	if len(m.Triggers) != 0 {
		t.Errorf("triggers = %+v, want empty", m.Triggers)
	}
}

func TestAfterRestoreLifecycleYAML(t *testing.T) {
	m, err := ParseBytes([]byte("lifecycle:\n  after_restore:\n    path: /internal/restore\n    timeout_ms: 750\n"))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if m.Lifecycle == nil || m.Lifecycle.AfterRestore == nil {
		t.Fatalf("missing hook: %+v", m.Lifecycle)
	}
	if err := m.Lifecycle.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	got := m.Lifecycle.ToAPI().AfterRestore
	if got == nil || got.Path != "/internal/restore" || got.TimeoutMS != 750 {
		t.Fatalf("API hook = %+v", got)
	}
}

func TestBeforeCheckpointLifecycleYAML(t *testing.T) {
	m, err := ParseBytes([]byte("lifecycle:\n  before_checkpoint:\n    path: /internal/checkpoint\n    timeout_ms: 750\n"))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if m.Lifecycle == nil || m.Lifecycle.BeforeCheckpoint == nil {
		t.Fatalf("missing hook: %+v", m.Lifecycle)
	}
	if err := m.Lifecycle.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	got := m.Lifecycle.ToAPI().BeforeCheckpoint
	if got == nil || got.Path != "/internal/checkpoint" || got.TimeoutMS != 750 {
		t.Fatalf("API hook = %+v", got)
	}
}

// adr: 20261114153000
func TestWarmupLifecycleYAML(t *testing.T) {
	m, err := ParseBytes([]byte("lifecycle:\n  warmup:\n    path: /internal/warmup\n"))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if m.Lifecycle.Empty() {
		t.Fatal("lifecycle with only warmup reads as empty")
	}
	if err := m.Lifecycle.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if got := m.Lifecycle.ToAPI().Warmup; got == nil || got.Path != "/internal/warmup" {
		t.Fatalf("API warmup = %+v", got)
	}
	bad, err := ParseBytes([]byte("lifecycle:\n  warmup:\n    path: internal\n"))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if err := bad.Lifecycle.Validate(); err == nil {
		t.Fatal("relative warmup path validated")
	}
}

func TestManifestMainWorkloadDependencies(t *testing.T) {
	manifest, err := ParseBytes([]byte(`main_depends_on:
  - name: proxy
    condition: healthy
companions:
  - name: proxy
    image: registry.example.com/proxy@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
    startup_probe:
      tcp_socket:
        port: 8081
`))
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}
	if err := manifest.ValidateForPlan(api.PlanPro); err != nil {
		t.Fatalf("ValidateForPlan: %v", err)
	}
	dependencies := manifest.MainWorkloadDependencies()
	if len(dependencies) != 1 || dependencies[0].Name != "proxy" || dependencies[0].Condition != api.WorkloadDependencyHealthy {
		t.Fatalf("MainWorkloadDependencies = %+v, want proxy/healthy", dependencies)
	}
}

func TestManifestMainWorkloadDependenciesRejectInvalidGraph(t *testing.T) {
	manifest, err := ParseBytes([]byte(`main_depends_on:
  - name: missing
companions:
  - name: proxy
    image: registry.example.com/proxy@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
`))
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}
	if err := manifest.ValidateForPlan(api.PlanPro); err == nil || !strings.Contains(err.Error(), `unknown companion "missing"`) {
		t.Fatalf("ValidateForPlan = %v, want unknown dependency target", err)
	}
}

func TestParseTOMLMainWorkloadDependencies(t *testing.T) {
	manifest, err := ParseTOMLBytes([]byte(`main_depends_on = [{name = "proxy", condition = "healthy"}]

[[companions]]
name = "proxy"
image = "registry.example.com/proxy@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
`))
	if err != nil {
		t.Fatalf("ParseTOMLBytes: %v", err)
	}
	if err := manifest.ValidateForPlan(api.PlanPro); err != nil {
		t.Fatalf("ValidateForPlan: %v", err)
	}
	dependencies := manifest.MainWorkloadDependencies()
	if len(dependencies) != 1 || dependencies[0].Name != "proxy" || dependencies[0].Condition != api.WorkloadDependencyHealthy {
		t.Fatalf("MainWorkloadDependencies = %+v, want proxy/healthy", dependencies)
	}
}

func TestLoad_ReleaseCommand(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gregale.yaml"), []byte("release:\n  command: bundle exec rails db:migrate\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m, ok, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !ok || m.Release == nil || m.Release.Command != "bundle exec rails db:migrate" {
		t.Fatalf("release = %+v, want shell command", m.Release)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestReleaseCommandValidation(t *testing.T) {
	for _, tc := range []struct {
		name    string
		command string
		want    string
	}{
		{name: "empty", command: "  ", want: "executable is required"},
		{name: "nul", command: "echo\x00oops", want: "contains NUL"},
		{name: "too long", command: strings.Repeat("x", api.AppTaskMaxCommandArgBytes+1), want: "exceeds"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := &Manifest{Release: &ReleaseConfig{Command: tc.command}}
			if err := m.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate() = %v, want error containing %q", err, tc.want)
			}
		})
	}
}

func TestLoad_WorkflowDSL(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gregale.yaml"), []byte(`workflows:
  - name: process_order
    trigger:
      type: manual
    steps:
      - name: charge
        run: charge_stripe
        input:
          order_id: o-1
        retry:
          max_attempts: 3
          backoff: exponential
        timeout: 30s
      - name: wait_for_delivery
        wait_for_duration: 3d
        depends_on: [charge]
      - name: check_delivery
        run: check_delivery
        depends_on: [wait_for_delivery]
      - name: await_shipping
        wait_for_condition:
          run: check_shipping
          interval: 30m
          max_attempts: 100
        timeout: 3d
        depends_on: [check_delivery]
`), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}

	m, ok, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !ok || len(m.Workflows) != 1 {
		t.Fatalf("loaded manifest = %+v, want one workflow", m)
	}
	wf := m.Workflows[0]
	if wf.Trigger == nil || wf.Trigger.Type != "manual" {
		t.Fatalf("trigger = %+v, want manual", wf.Trigger)
	}
	step := wf.Steps[0]
	if step.Run != "charge_stripe" || string(step.Input) != `{"order_id":"o-1"}` {
		t.Fatalf("step = %+v, input = %s", step, step.Input)
	}
	if got := wf.Steps[1].WaitForDuration; got != 72*time.Hour {
		t.Fatalf("wait duration = %v, want 72h", got)
	}
	if condition := wf.Steps[3].WaitForCondition; condition == nil || condition.Run != "check_shipping" || condition.Interval != 30*time.Minute || condition.MaxAttempts != 100 {
		t.Fatalf("condition = %#v", condition)
	}
	if _, err := api.ValidateWorkflowDAG(wf, api.PlanHobby); err != nil {
		t.Fatalf("validate duration wait: %v", err)
	}
	if step.Timeout != 30*time.Second {
		t.Fatalf("timeout = %v, want 30s", step.Timeout)
	}
	if err := m.ValidateForPlan(api.PlanHobby); err != nil {
		t.Fatalf("ValidateForPlan: %v", err)
	}
}

func TestLoad_HostingOverrides(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gregale.yaml"), []byte(`hosting:
  start: "go run ./cmd/api"
  port: 9090
  health: /readyz
`), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	m, ok, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !ok || m.Hosting == nil {
		t.Fatalf("manifest = %+v, want hosting config", m)
	}
	if m.Hosting.Start != "go run ./cmd/api" || m.Hosting.Port != 9090 || m.Hosting.Health != "/readyz" {
		t.Fatalf("hosting = %+v, want configured values", *m.Hosting)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestLoad_HostingOverridesAreStrict(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gregale.yaml"), []byte("hosting:\n  command: node server.js\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	_, _, err := Load(dir)
	if err == nil || !strings.Contains(err.Error(), `unknown key "command" under hosting:`) {
		t.Fatalf("error = %v, want unknown hosting field", err)
	}
}

func TestLoad_DevProfile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gregale.yaml"), []byte(`dev:
  env_file: .env.dev
  service_override_file: .env.services.local
  postgres: true
  postgres_region: eu-central-1
  ttl: 72h
  postgres_seed: npm run seed
`), 0o644); err != nil {
		t.Fatal(err)
	}
	m, ok, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !ok || m.Dev == nil || m.Dev.EnvFile != ".env.dev" || m.Dev.ServiceOverrideFile != ".env.services.local" || m.Dev.Postgres == nil || !*m.Dev.Postgres || m.Dev.PostgresRegion != "eu-central-1" || m.Dev.TTL != "72h" || m.Dev.PostgresSeed != "npm run seed" {
		t.Fatalf("dev profile = %+v, want parsed developer defaults", m.Dev)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestLoad_DevProfileRejectsUnsafePathsAndOrphanedRegion(t *testing.T) {
	cases := []struct {
		name string
		body string
		want string
	}{
		{name: "absolute path", body: "dev:\n  env_file: /tmp/.env\n", want: "relative"},
		{name: "escape path", body: "dev:\n  env_file: ../.env\n", want: "inside"},
		{name: "orphaned region", body: "dev:\n  postgres_region: eu-central-1\n", want: "requires postgres"},
		{name: "unparseable ttl", body: "dev:\n  ttl: three days\n", want: "dev.ttl"},
		{name: "ttl below minimum", body: "dev:\n  ttl: 30m\n", want: "at least 1h0m0s"},
		{name: "fractional-second ttl", body: "dev:\n  ttl: 1h0.5s\n", want: "whole number of seconds"},
		{name: "orphaned seed", body: "dev:\n  postgres_seed: npm run seed\n", want: "postgres_seed requires postgres"},
		{name: "invalid seed", body: "dev:\n  postgres: true\n  postgres_seed: \"a\\0b\"\n", want: "postgres_seed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "gregale.yaml"), []byte(tc.body), 0o644); err != nil {
				t.Fatal(err)
			}
			m, _, err := Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			err = m.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate error = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestLoad_ScalingPolicy(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gregale.yaml"), []byte(`schema_version: 1
scaling:
  min_instances: 1
  max_instances: 4
  target:
    metric: concurrent_requests
    value: 2
  scale_in_cooldown_s: 90
  concurrency_overflow: drop
  max_queue_depth: 11
  max_queue_wait_ms: 1250
  per_instance_concurrency: 2
`), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	m, ok, err := Load(dir)
	if err != nil || !ok || m.Scaling == nil {
		t.Fatalf("Load = manifest=%+v ok=%v err=%v, want scaling block", m, ok, err)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	policy := m.Scaling.ToAPI()
	if policy.MinInstances != 1 || policy.MaxInstances != 4 || policy.Target == nil ||
		policy.Target.Metric != "concurrent_requests" || policy.Target.Value != 2 ||
		policy.ScaleOutCooldownS != defaultScaleOutCooldownS || policy.ScaleInCooldownS != 90 ||
		policy.ConcurrencyOverflow != api.ConcurrencyOverflowDrop || policy.MaxQueueDepth != 11 || policy.MaxQueueWaitMS != 1250 ||
		policy.PerInstanceConcurrency != 2 {
		t.Fatalf("policy = %+v, want manifest values plus default scale-out cooldown", policy)
	}
}

func TestScalingConfigValidation(t *testing.T) {
	min, max, cooldown := -1, 1, 0
	cases := []struct {
		name string
		cfg  *ScalingConfig
		want string
	}{
		{"negative min", &ScalingConfig{MinInstances: &min}, "min_instances"},
		{"max below min", &ScalingConfig{MinInstances: manifestIntPtr(2), MaxInstances: &max}, "max_instances"},
		// adr: 194 — "cpu" used to be this case's example of an invalid
		// metric. It is now a first-class target, so the case needs a name
		// that is genuinely outside the closed set.
		{"bad metric", &ScalingConfig{Target: &ScalingTarget{Metric: "memory"}}, "target.metric"},
		{"bad cooldown", &ScalingConfig{ScaleOutCooldownS: &cooldown}, "scale_out_cooldown_s"},
		{"bad overflow", &ScalingConfig{ConcurrencyOverflow: "reject"}, "concurrency_overflow"},
		{"bad queue depth", &ScalingConfig{MaxQueueDepth: -1}, "max_queue_depth"},
		// adr: 20261022203523 — the API applies the plan's upper bound.
		{"negative per-instance concurrency", &ScalingConfig{PerInstanceConcurrency: -1}, "per_instance_concurrency"},
		{"bad queue wait", &ScalingConfig{MaxQueueWaitMS: api.MaxConcurrencyQueueWaitMS + 1}, "max_queue_wait_ms"},
		{"zero queue target", &ScalingConfig{Target: &ScalingTarget{Metric: "queue_depth"}}, "target.value"},
		// adr: 194 — p99_latency_ms validated for releases with no source
		// behind it. The rejection must name the replacement.
		{"phantom latency metric", &ScalingConfig{Target: &ScalingTarget{Metric: "p99_latency_ms", Value: 250}}, "concurrent_requests"},
		{"phantom latency metric in list", &ScalingConfig{Targets: []ScalingTarget{{Metric: "p99_latency_ms", Value: 250}}}, "concurrent_requests"},
		{"target and targets both set", &ScalingConfig{
			Target:  &ScalingTarget{Metric: "cpu", Value: 70},
			Targets: []ScalingTarget{{Metric: "rps", Value: 50}},
		}, "not both"},
		{"duplicate metric in list", &ScalingConfig{Targets: []ScalingTarget{
			{Metric: "cpu", Value: 70}, {Metric: "cpu", Value: 80},
		}}, "more than once"},
		{"zero value in list", &ScalingConfig{Targets: []ScalingTarget{{Metric: "cpu", Value: 0}}}, "must be > 0"},
		{"cpu above 100", &ScalingConfig{Targets: []ScalingTarget{{Metric: "cpu", Value: 140}}}, "<= 100"},
		{"missing metric name", &ScalingConfig{Target: &ScalingTarget{Value: 5}}, "target.metric is required"},
		// adr: 195 — scheduled scaling floors.
		{"schedule bad cron", &ScalingConfig{Schedules: []ScalingSchedule{
			{Cron: "every morning", Duration: "1h", MinInstances: 1},
		}}, "not a valid five-field cron"},
		{"schedule bad duration", &ScalingConfig{Schedules: []ScalingSchedule{
			{Cron: "0 8 * * *", Duration: "half a day", MinInstances: 1},
		}}, "not a valid duration"},
		{"schedule duration too short", &ScalingConfig{Schedules: []ScalingSchedule{
			{Cron: "0 8 * * *", Duration: "10s", MinInstances: 1},
		}}, "duration_s must be between"},
		{"schedule zero floor", &ScalingConfig{Schedules: []ScalingSchedule{
			{Cron: "0 8 * * *", Duration: "1h", MinInstances: 0},
		}}, "must be > 0"},
		{"schedule bad timezone", &ScalingConfig{
			Timezone:  "Mars/Olympus_Mons",
			Schedules: []ScalingSchedule{{Cron: "0 8 * * *", Duration: "1h", MinInstances: 1}},
		}, "not a valid IANA zone"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.cfg.Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate = %v, want %q error", err, tc.want)
			}
		})
	}
}

func TestValidateForPlan_UnsupportedSchemaVersion(t *testing.T) {
	if err := (&Manifest{SchemaVersion: 2}).Validate(); err == nil || !strings.Contains(err.Error(), "schema_version") {
		t.Fatalf("Validate = %v, want unsupported schema version error", err)
	}
}

func TestValidateForPlan_WorkflowsArePaidOnly(t *testing.T) {
	m := &Manifest{Workflows: []api.WorkflowSpec{{
		Name:  "free-workflow",
		Steps: []api.WorkflowStepSpec{{Name: "main", Run: "do_work"}},
	}}}
	if err := m.ValidateForPlan(api.PlanFree); err == nil || !strings.Contains(err.Error(), "does not allow workflows") {
		t.Fatalf("error = %v, want paid-only workflow error", err)
	}
}

func TestLoad_YMLFallback(t *testing.T) {
	// .yml is the alternate extension. Both .yaml and .yml are
	// accepted; .yaml wins when both are present (load order).
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gregale.yml"), []byte("triggers: []\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	_, ok, err := Load(dir)
	if err != nil {
		t.Fatalf("err = %v", err)
	}
	if !ok {
		t.Errorf("ok = false, want true (yml is a valid fallback)")
	}
}

func TestLoad_TOMLEventSubscriptions(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gregale.toml"), []byte(`[[triggers.event]]
source = "billing.*"
type = "invoice.paid"
filter = '{ "data": { "amount": { "$gt": 100 } } }'
`), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	m, ok, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !ok || len(m.EventTriggers) != 1 {
		t.Fatalf("manifest = %+v, want one event trigger", m)
	}
	trigger := m.EventTriggers[0]
	if trigger.Source != "billing.*" || trigger.Type != "invoice.paid" || trigger.App != "" {
		t.Fatalf("event trigger = %+v", trigger)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	subscription, err := trigger.AsSubscription("00000000-0000-0000-0000-000000000001")
	if err != nil {
		t.Fatalf("AsSubscription: %v", err)
	}
	if subscription.Source != trigger.Source || string(subscription.Filter) != trigger.Filter {
		t.Fatalf("subscription = %+v, want source/filter from declaration", subscription)
	}
}

func TestLoad_YAMLEventSubscriptions(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gregale.yaml"), []byte(`event_triggers:
  - app: billing-api
    source: billing.*
    type: invoice.paid
    filter: '{"data":{"amount":{"$gt":100}}}'
`), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	m, ok, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !ok || len(m.EventTriggers) != 1 {
		t.Fatalf("manifest = %+v, want one event trigger", m)
	}
	trigger := m.EventTriggers[0]
	if trigger.App != "billing-api" || trigger.Source != "billing.*" || trigger.Type != "invoice.paid" {
		t.Fatalf("event trigger = %+v", trigger)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	subscription, err := trigger.AsSubscription("00000000-0000-0000-0000-000000000001")
	if err != nil {
		t.Fatalf("AsSubscription: %v", err)
	}
	if subscription.Source != trigger.Source || string(subscription.Filter) != trigger.Filter {
		t.Fatalf("subscription = %+v, want source/filter from declaration", subscription)
	}
}

func TestLoad_YAMLEventSubscriptionsAreStrict(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gregale.yaml"), []byte(`event_triggers:
  - source: billing.*
    typee: invoice.paid
`), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	_, _, err := Load(dir)
	if err == nil || !strings.Contains(err.Error(), `unknown key "typee" under event_triggers:`) {
		t.Fatalf("err = %v, want unknown event trigger field", err)
	}
}

func TestLoad_TOMLExtensionPreset(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gregale.toml"), []byte(`[[extensions]]
preset = "opentelemetry"
image = "registry.example.com/otel@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
env = { OTEL_EXPORTER_OTLP_ENDPOINT = "http://127.0.0.1:4318" }
`), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	m, ok, err := Load(dir)
	if err != nil || !ok {
		t.Fatalf("Load = manifest=%+v ok=%v err=%v", m, ok, err)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	sidecars, err := m.ToSidecars()
	if err != nil {
		t.Fatalf("ToSidecars: %v", err)
	}
	if len(sidecars) != 1 || sidecars[0].Name != "otel-collector" || sidecars[0].Port != 4318 {
		t.Fatalf("sidecars = %+v, want preset defaults", sidecars)
	}
	if sidecars[0].Env["OTEL_EXPORTER_OTLP_PROTOCOL"] != "http/protobuf" ||
		sidecars[0].Env["OTEL_EXPORTER_OTLP_ENDPOINT"] == "" {
		t.Fatalf("sidecar env = %+v, want preset and explicit values", sidecars[0].Env)
	}
}

func TestCompanionPresetMayUseManagedImage(t *testing.T) {
	m := &Manifest{Companions: []CompanionSpec{{Preset: string(ExtensionPresetSentry)}}}
	if err := m.Validate(); err != nil {
		t.Fatalf("Validate = %v, want managed preset accepted", err)
	}
	companions, err := m.ToSidecars()
	if err != nil {
		t.Fatal(err)
	}
	if len(companions) != 1 || companions[0].Preset != "sentry" || companions[0].Image != "" {
		t.Fatalf("companions = %+v, want unresolved managed sentry preset", companions)
	}
}

func TestManifestRejectsCompanionsAndExtensionsTogether(t *testing.T) {
	m := &Manifest{
		Companions: []CompanionSpec{{Preset: string(ExtensionPresetSentry)}},
		Extensions: []ExtensionSpec{{Preset: string(ExtensionPresetOpenTelemetry)}},
	}
	if err := m.Validate(); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Fatalf("Validate = %v, want alias conflict", err)
	}
}

func TestLoad_TOMLRejectsUnsupportedField(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gregale.toml"), []byte("[hosting]\nstart = \"go run ./cmd/api\"\n"), 0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	_, _, err := Load(dir)
	if err == nil || !strings.Contains(err.Error(), "unsupported TOML field") {
		t.Fatalf("err = %v, want unsupported TOML field error", err)
	}
}

func TestValidate_EventTriggerRejectsMalformedFilter(t *testing.T) {
	m := &Manifest{EventTriggers: []EventTrigger{{
		Source: "billing.*", Type: "invoice.paid", Filter: `{"data":{"amount":{"$wat":100}}}`,
	}}}
	if err := m.Validate(); err == nil || !strings.Contains(err.Error(), "unsupported operator") {
		t.Fatalf("Validate = %v, want unsupported operator error", err)
	}
}

func TestLoad_StrictUnknownField(t *testing.T) {
	// Typo'd `trigger:` (singular) under root. With KnownFields(true)
	// the decoder rejects the unknown top-level key, surfacing the
	// typo at load time instead of silently shipping a no-op.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gregale.yaml"),
		[]byte("trigger:\n  - kind: cron\n    app: my-api\n    schedule: \"0 3 * * *\"\n    path: /cleanup\n"),
		0o644); err != nil {
		t.Fatalf("write: %v", err)
	}
	_, _, err := Load(dir)
	if err == nil {
		t.Fatal("err = nil, want strict-decode error on unknown field")
	}
	if !strings.Contains(err.Error(), `unknown key "trigger"; did you mean "triggers"?`) {
		t.Errorf("err = %q, want strict-decode message", err)
	}
}

func TestValidate_HappyPath(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{
		{Kind: TriggerKindCron, App: "my-api", Schedule: "0 3 * * *", Path: "/cleanup"},
		{Kind: TriggerKindCron, App: "my-api", Schedule: "*/5 * * * *", Path: "/tick", Enabled: ptrBool(false)},
	}}
	if err := m.Validate(); err != nil {
		t.Errorf("err = %v, want nil", err)
	}
}

func TestValidate_UnknownKind(t *testing.T) {
	// amqp/rabbitmq are recognised but not available yet (see
	// TestValidate_AMQP_NotAvailable), so "pulsar" exercises the
	// unknown-kind rejection branch.
	m := &Manifest{Triggers: []Trigger{
		{Kind: "pulsar", App: "x", Schedule: "0 3 * * *", Path: "/y"},
	}}
	err := m.Validate()
	if err == nil || !strings.Contains(err.Error(), "unsupported trigger kind \"pulsar\"") {
		t.Errorf("err = %v, want unsupported-kind message", err)
	}
}

func TestValidate_MissingKind(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{
		{App: "x", Schedule: "0 3 * * *", Path: "/y"},
	}}
	err := m.Validate()
	if err == nil || !strings.Contains(err.Error(), "missing kind") {
		t.Errorf("err = %v, want missing-kind message", err)
	}
}

func TestValidate_BadSchedule(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{
		{Kind: TriggerKindCron, App: "x", Schedule: "not a cron", Path: "/y"},
	}}
	err := m.Validate()
	if err == nil || !strings.Contains(err.Error(), "bad schedule") {
		t.Errorf("err = %v, want bad-schedule message", err)
	}
}

func TestValidate_PathNoSlash(t *testing.T) {
	for _, path := range []string{"cleanup", "//evil.example/x", "/a b"} {
		m := &Manifest{Triggers: []Trigger{
			{Kind: TriggerKindCron, App: "x", Schedule: "0 3 * * *", Path: path},
		}}
		err := m.Validate()
		if err == nil || !strings.Contains(err.Error(), "path must start with a single /") {
			t.Errorf("%q: err = %v, want the cron path rule", path, err)
		}
	}
}

func TestValidate_MissingApp(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{
		{Kind: TriggerKindCron, Schedule: "0 3 * * *", Path: "/y"},
	}}
	err := m.Validate()
	if err == nil || !strings.Contains(err.Error(), "app is required") {
		t.Errorf("err = %v, want app-required message", err)
	}
}

// A realtime trigger with no app belongs to the app being deployed, as a
// realtime endpoint does. With several functions it must name one.
func TestValidateRealtimeTriggerWithoutApp(t *testing.T) {
	trigger := Trigger{Kind: TriggerKindRealtime, Slug: "agent-inbox",
		Config: map[string]any{"endpoint": "agent", "channel": "agent-inbox", "group": "slices"}}
	m := &Manifest{Triggers: []Trigger{trigger}, Realtime: &RealtimeConfig{Endpoints: []RealtimeEndpoint{{Slug: "agent", Auth: RealtimeAuthNone}}}}
	if err := m.Validate(); err != nil {
		t.Fatalf("validate = %v", err)
	}
	if !trigger.Targets("any-app") || (Trigger{Kind: TriggerKindRealtime, App: "other"}).Targets("any-app") || (Trigger{Kind: TriggerKindCron}).Targets("any-app") {
		t.Fatal("only a realtime trigger may leave out its app")
	}
	named := trigger
	named.App = "web"
	for _, both := range [][]Trigger{{trigger, named}, {named, trigger}} {
		m.Triggers = both
		if err := m.Validate(); err == nil || !strings.Contains(err.Error(), "duplicate realtime trigger") {
			t.Fatalf("validate = %v; want the deployed app's second trigger of one slug refused", err)
		}
	}
	named.Slug = "other-inbox"
	m.Triggers = []Trigger{trigger, named}
	if err := m.Validate(); err != nil {
		t.Fatalf("two slugs: validate = %v", err)
	}
	m.Triggers = []Trigger{trigger}
	m.Functions = []FunctionSpec{{Name: "a", Handler: "a.handler", Runtime: "node22"}, {Name: "b", Handler: "b.handler", Runtime: "node22"}}
	m.Realtime.Endpoints[0].App = "a"
	if err := m.Validate(); err == nil {
		t.Fatal("a trigger without an app passed in a manifest with several functions")
	}
}

func TestValidate_DuplicateTriple(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{
		{Kind: TriggerKindCron, App: "x", Schedule: "0 3 * * *", Path: "/y"},
		{Kind: TriggerKindCron, App: "x", Schedule: "0 3 * * *", Path: "/y"},
	}}
	err := m.Validate()
	if err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Errorf("err = %v, want duplicate-triple message", err)
	}
}

func TestIsEnabled(t *testing.T) {
	cases := []struct {
		name string
		t    Trigger
		want bool
	}{
		{"nil pointer defaults to true", Trigger{}, true},
		{"explicit true", Trigger{Enabled: ptrBool(true)}, true},
		{"explicit false", Trigger{Enabled: ptrBool(false)}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := c.t.IsEnabled(); got != c.want {
				t.Errorf("IsEnabled() = %v, want %v", got, c.want)
			}
		})
	}
}

// ptrBool returns a pointer to b — the YAML decoder distinguishes
// nil (absent) from explicit values via the pointer.
func ptrBool(b bool) *bool { return &b }

// Issue #757 / ADR-0NN: the manifest widens from kind=cron-only to a
// six-value closed vocabulary (cron, kafka, nats, redis_streams,
// sqs_compat, queue). The following table-driven fixtures pin the
// happy + sad paths for each of the five new kinds. The cron kind
// retains the existing TestValidate_* coverage above (no shape change).

// kafkaConfigs is the canonical happy-path config for kind=kafka.
var kafkaConfig = map[string]any{
	"brokers": []any{"broker1:9092", "broker2:9092"},
	"topic":   "orders.v1",
	"group":   "faas-orders",
}

func TestValidate_Kafka_Happy(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindKafka, App: "my-api", Slug: "orders",
		Config: kafkaConfig,
	}}}
	if err := m.Validate(); err != nil {
		t.Errorf("err = %v, want nil", err)
	}
}

func TestValidate_Kafka_MissingBrokers(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindKafka, App: "my-api", Slug: "orders",
		Config: map[string]any{"topic": "orders.v1", "group": "faas-orders"},
	}}}
	if err := m.Validate(); err == nil || !strings.Contains(err.Error(), "non-empty brokers") {
		t.Errorf("err = %v, want non-empty brokers message", err)
	}
}

func TestValidate_Kafka_MissingTopic(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindKafka, App: "my-api", Slug: "orders",
		Config: map[string]any{"brokers": []any{"b:9092"}, "group": "faas-orders"},
	}}}
	if err := m.Validate(); err == nil || !strings.Contains(err.Error(), "non-empty topic") {
		t.Errorf("err = %v, want non-empty topic message", err)
	}
}

func TestValidate_NATS_Happy(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindNATS, App: "my-api", Slug: "telemetry",
		Config: map[string]any{
			"url":     "nats://nats:4222",
			"stream":  "events",
			"subject": "events.>",
			"durable": "faas-telemetry",
		},
	}}}
	if err := m.Validate(); err != nil {
		t.Errorf("err = %v, want nil", err)
	}
}

func TestValidate_NATS_BadScheme(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindNATS, App: "my-api", Slug: "telemetry",
		Config: map[string]any{
			"url":     "http://nats:4222",
			"stream":  "events",
			"subject": "events.>",
			"durable": "faas-telemetry",
		},
	}}}
	if err := m.Validate(); err == nil || !strings.Contains(err.Error(), "nats:// or tls://") {
		t.Errorf("err = %v, want bad-scheme message", err)
	}
}

func TestValidate_RedisStreams_Happy(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindRedisStreams, App: "my-api", Slug: "cache-invalids",
		Config: map[string]any{
			"addr":   "redis:6379",
			"stream": "cacheinvalids",
			"group":  "faas-cache",
		},
	}}}
	if err := m.Validate(); err != nil {
		t.Errorf("err = %v, want nil", err)
	}
}

// sqs_compat is delisted (2026-10-29): a manifest declaring it is refused
// like amqp, as a trigger and as a worker source.
func TestValidate_SQSCompat_Unavailable(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindSQSCompat, App: "my-api", Slug: "ext-jobs",
		Config: map[string]any{
			"queue_url":      "http://faas-queue:9090/queues/ext-jobs",
			"long_poll_secs": 20,
		},
	}}}
	if err := m.Validate(); err == nil || !strings.Contains(err.Error(), "sqs_compat triggers are not available yet") {
		t.Errorf("err = %v, want the unavailable-kind refusal", err)
	}
}

func TestValidate_Queue_Happy(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindQueue, App: "my-api", Slug: "in-platform",
		Config: map[string]any{"mode": "queue"},
	}}}
	if err := m.Validate(); err != nil {
		t.Errorf("err = %v, want nil", err)
	}
}

func TestValidate_Queue_BadMode(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindQueue, App: "my-api", Slug: "in-platform",
		Config: map[string]any{"mode": "rabbit"},
	}}}
	if err := m.Validate(); err == nil || !strings.Contains(err.Error(), "mode") {
		t.Errorf("err = %v, want mode message", err)
	}
}

func TestValidate_Queue_RejectsReservedBindingIdentity(t *testing.T) {
	for _, value := range []any{nil, "00000000-0000-0000-0000-000000000001"} {
		m := &Manifest{Triggers: []Trigger{{Kind: TriggerKindQueue, App: "my-api", Slug: "forged",
			Config: map[string]any{"mode": "queue", "queue_binding_id": value}}}}
		if err := m.Validate(); err == nil || !strings.Contains(err.Error(), "queue_binding_id is reserved") {
			t.Fatalf("reserved ownership marker admitted: %v", err)
		}
	}
}

// apid's trigger API, plan allowlist and the triggers.kind CHECK accept no
// AMQP kind, so the manifest must reject it up front instead of letting the
// deploy fail later with "not available on the <plan> plan".
func TestValidate_AMQP_NotAvailable(t *testing.T) {
	for _, kind := range []TriggerKind{TriggerKindAMQP, TriggerKindRabbitMQ} {
		m := &Manifest{Triggers: []Trigger{{
			Kind: kind, App: "my-api", Slug: "rabbit-orders",
			Config: map[string]any{"url": "amqp://guest:guest@localhost:5672/", "queue": "orders"},
		}}}
		err := m.Validate()
		if err == nil || !strings.Contains(err.Error(), string(kind)+" triggers are not available yet") {
			t.Errorf("%s: err = %v, want not-available error", kind, err)
		}
		if err != nil && strings.Contains(err.Error(), "amqp, rabbitmq") {
			t.Errorf("%s: err = %v, must not list amqp/rabbitmq as supported", kind, err)
		}
		if validExclusiveBrokerKind(string(kind)) {
			t.Errorf("%s: exclusive broker bindings must not accept a kind no trigger can have", kind)
		}
	}
}

// Non-cron kinds must carry an explicit slug; cron derives its
// identity from (schedule, path) and continues to omit slug.
func TestValidate_NonCron_RequiresSlug(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindKafka, App: "my-api",
		Config: kafkaConfig,
	}}}
	if err := m.Validate(); err == nil || !strings.Contains(err.Error(), "slug is required") {
		t.Errorf("err = %v, want slug-required message", err)
	}
}

// Slug must be DNS-safe — lowercase + digits + dashes, starts with a
// letter. Caps / spaces / punctuation surface at `gregale deploy`
// rather than at apid-request time.
func TestValidate_SlugNotDNSSafe(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindKafka, App: "my-api", Slug: "Bad_Slug!",
		Config: kafkaConfig,
	}}}
	if err := m.Validate(); err == nil || !strings.Contains(err.Error(), "must match") {
		t.Errorf("err = %v, want DNS-safe-slug message", err)
	}
}

// Batch/window/attempts must respect the SQL CHECK range. A Hobby
// customer setting batch_size_max=500 should not get a "range" error
// here (that's per-plan and enforced server-side); the manifest
// validator only enforces the SQL CHECK envelope.
func TestValidate_BatchSizeOutOfRange(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindKafka, App: "my-api", Slug: "orders",
		Config: kafkaConfig, BatchSizeMax: 6000,
	}}}
	if err := m.Validate(); err == nil || !strings.Contains(err.Error(), "batch_size_max") {
		t.Errorf("err = %v, want batch_size_max range message", err)
	}
}

func TestValidate_MaxAttemptsOutOfRange(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindKafka, App: "my-api", Slug: "orders",
		Config: kafkaConfig, MaxAttempts: 30,
	}}}
	if err := m.Validate(); err == nil || !strings.Contains(err.Error(), "max_attempts") {
		t.Errorf("err = %v, want max_attempts range message", err)
	}
}

// Happy-path mixed manifest: cron + kafka + nats + redis_streams +
// queue. The combined Validate() runs every kind's
// validator in a single pass; the cron path keeps its (schedule,
// path) shape, the five new kinds carry (slug, config).
func TestValidate_AllSixKinds(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{
		{Kind: TriggerKindCron, App: "my-api", Schedule: "*/5 * * * *", Path: "/tick"},
		{Kind: TriggerKindKafka, App: "my-api", Slug: "orders", Config: kafkaConfig},
		{Kind: TriggerKindNATS, App: "my-api", Slug: "telemetry", Config: map[string]any{
			"url": "nats://nats:4222", "stream": "events", "subject": "events.>", "durable": "faas",
		}},
		{Kind: TriggerKindRedisStreams, App: "my-api", Slug: "cache", Config: map[string]any{
			"addr": "redis:6379", "stream": "s", "group": "g",
		}},
		{Kind: TriggerKindQueue, App: "my-api", Slug: "in", Config: map[string]any{"mode": "queue"}},
	}}
	if err := m.Validate(); err != nil {
		t.Errorf("err = %v, want nil", err)
	}
}

// Cron kind does NOT require a slug (its dedupe key is (app,
// schedule, path)) — pinning the backward-compat shape.
func TestValidate_Cron_NoSlug(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindCron, App: "my-api", Schedule: "0 3 * * *", Path: "/cleanup",
	}}}
	if err := m.Validate(); err != nil {
		t.Errorf("err = %v, want nil (cron path stays slug-free)", err)
	}
}

// ADR-118 / issue #757 §criterion 2 — TLS + SASL sub-objects on
// KafkaConfig. The validator surfaces the half-wired mTLS pair,
// the closed-vocab SASL mechanism, and the closed-vocab FilterOp
// at `gregale deploy` time rather than at the first broker dial.

// kafkaConfigWithTLS is the canonical happy-path config with TLS
// (system CA, no client cert, no skip-verify). Mirrors the
// managed-Kafka plaintext-on-public-TLS production shape.
var kafkaConfigWithTLS = map[string]any{
	"brokers": []any{"broker1:9092"},
	"topic":   "orders.v1",
	"group":   "faas-orders",
	"tls": map[string]any{
		"ca_cert": "-----BEGIN CERTIFICATE-----\nMIIB...\n-----END CERTIFICATE-----",
	},
}

func TestValidate_Kafka_TLS_Happy(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindKafka, App: "my-api", Slug: "orders",
		Config: kafkaConfigWithTLS,
	}}}
	if err := m.Validate(); err != nil {
		t.Errorf("err = %v, want nil (TLS with system CA is the default-on production shape)", err)
	}
}

func TestValidate_Kafka_TLS_MTLSPair(t *testing.T) {
	// mTLS with both cert + key round-trips. The two fields must
	// land together; the half-wired case is the next test.
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindKafka, App: "my-api", Slug: "orders",
		Config: map[string]any{
			"brokers": []any{"broker1:9092"},
			"topic":   "orders.v1",
			"group":   "faas-orders",
			"tls": map[string]any{
				"client_cert": "-----BEGIN CERTIFICATE-----\nMIIB...\n-----END CERTIFICATE-----",
				"client_key":  "-----BEGIN PRIVATE KEY-----\nMIIE...\n-----END PRIVATE KEY-----",
			},
		},
	}}}
	if err := m.Validate(); err != nil {
		t.Errorf("err = %v, want nil (mTLS pair is the documented production shape for Confluent Cloud cluster-scoped cert auth)", err)
	}
}

func TestValidate_Kafka_TLS_HalfWiredMTLS(t *testing.T) {
	// client_cert without client_key: a 0-byte handshake that
	// hangs at the first FetchMessage with no error. The
	// validator surfaces the typo at load time.
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindKafka, App: "my-api", Slug: "orders",
		Config: map[string]any{
			"brokers": []any{"broker1:9092"},
			"topic":   "orders.v1",
			"group":   "faas-orders",
			"tls": map[string]any{
				"client_cert": "-----BEGIN CERTIFICATE-----\nMIIB...\n-----END CERTIFICATE-----",
			},
		},
	}}}
	err := m.Validate()
	if err == nil || !strings.Contains(err.Error(), "client_cert and client_key") {
		t.Errorf("err = %v, want half-wired-mtls message", err)
	}
}

func TestValidate_Kafka_SASL_PlainHappy(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindKafka, App: "my-api", Slug: "orders",
		Config: map[string]any{
			"brokers": []any{"broker1:9092"},
			"topic":   "orders.v1",
			"group":   "faas-orders",
			"sasl": map[string]any{
				"mechanism": "PLAIN",
				"username":  "faas-svc",
				"password":  "redacted-at-rest",
			},
		},
	}}}
	if err := m.Validate(); err != nil {
		t.Errorf("err = %v, want nil (PLAIN is the canonical SASL mechanism for managed Kafka)", err)
	}
}

func TestValidate_Kafka_SASL_Scram256Happy(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindKafka, App: "my-api", Slug: "orders",
		Config: map[string]any{
			"brokers": []any{"broker1:9092"},
			"topic":   "orders.v1",
			"group":   "faas-orders",
			"sasl": map[string]any{
				"mechanism": "SCRAM-SHA-256",
				"username":  "faas-svc",
				"password":  "redacted-at-rest",
			},
		},
	}}}
	if err := m.Validate(); err != nil {
		t.Errorf("err = %v, want nil", err)
	}
}

func TestValidate_Kafka_SASL_BadMechanism(t *testing.T) {
	// "SCRAM-SHA256" (missing dash) is the most common typo
	// against the closed vocab. Silently accepted by the YAML
	// decoder; the validator surfaces the typo at load time.
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindKafka, App: "my-api", Slug: "orders",
		Config: map[string]any{
			"brokers": []any{"broker1:9092"},
			"topic":   "orders.v1",
			"group":   "faas-orders",
			"sasl": map[string]any{
				"mechanism": "SCRAM-SHA256",
				"username":  "faas-svc",
				"password":  "redacted-at-rest",
			},
		},
	}}}
	err := m.Validate()
	if err == nil || !strings.Contains(err.Error(), "sasl mechanism") {
		t.Errorf("err = %v, want sasl-mechanism message", err)
	}
}

func TestValidate_Kafka_SASL_MissingPassword(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindKafka, App: "my-api", Slug: "orders",
		Config: map[string]any{
			"brokers": []any{"broker1:9092"},
			"topic":   "orders.v1",
			"group":   "faas-orders",
			"sasl": map[string]any{
				"mechanism": "PLAIN",
				"username":  "faas-svc",
			},
		},
	}}}
	err := m.Validate()
	if err == nil || !strings.Contains(err.Error(), "non-empty password") {
		t.Errorf("err = %v, want sasl-password message", err)
	}
}

// ADR-118 / issue #757 §criterion 4 — FilterCriteria tree.

func TestValidate_FilterCriteria_Canonical(t *testing.T) {
	// The canonical happy-path: $or / $and / payload all set
	// with the closed-vocab ops. Pins the schema that
	// pkg/sched/filter.go (commit 5) will evaluate.
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindKafka, App: "my-api", Slug: "orders",
		Config: kafkaConfig,
		FilterCriteria: &FilterCriteria{
			OR: []FilterClause{
				{Op: FilterOpExists, Field: "x-event-id"},
			},
			AND: []FilterClause{
				{Op: FilterOpEq, Field: "x-tenant", Value: jsonRaw(`"acme"`)},
			},
			Payload: []FilterClause{
				{Op: FilterOpJsonPath, Path: "$.event.type", Value: jsonRaw(`"order.created"`)},
			},
		},
	}}}
	if err := m.Validate(); err != nil {
		t.Errorf("err = %v, want nil", err)
	}
}

func TestValidate_FilterCriteria_EmptyTreeRejected(t *testing.T) {
	// A zero-Clauses tree is match-anything at runtime but a
	// degenerate config at load time. Reject so the customer
	// sees the typo at `gregale deploy`.
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindKafka, App: "my-api", Slug: "orders",
		Config:         kafkaConfig,
		FilterCriteria: &FilterCriteria{},
	}}}
	err := m.Validate()
	if err == nil || !strings.Contains(err.Error(), "at least one of $or, $and, payload") {
		t.Errorf("err = %v, want empty-tree message", err)
	}
}

func TestValidate_FilterCriteria_UnknownOp(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindKafka, App: "my-api", Slug: "orders",
		Config: kafkaConfig,
		FilterCriteria: &FilterCriteria{
			OR: []FilterClause{
				{Op: "regex", Field: "x-event-id"},
			},
		},
	}}}
	err := m.Validate()
	if err == nil || !strings.Contains(err.Error(), "not in {eq, neq, exists, jsonpath}") {
		t.Errorf("err = %v, want unknown-op message", err)
	}
}

func TestValidate_FilterCriteria_JsonPathMissingPath(t *testing.T) {
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindKafka, App: "my-api", Slug: "orders",
		Config: kafkaConfig,
		FilterCriteria: &FilterCriteria{
			Payload: []FilterClause{
				{Op: FilterOpJsonPath, Value: jsonRaw(`"order.created"`)},
			},
		},
	}}}
	err := m.Validate()
	if err == nil || !strings.Contains(err.Error(), "non-empty path") {
		t.Errorf("err = %v, want missing-path message", err)
	}
}

func TestValidate_FilterCriteria_JsonPathShapeRejected(t *testing.T) {
	// Dot-then-bracket typo: "$.foo.[0]" is the most common
	// customer error against the strict JSONPath grammar. The
	// shape pre-check catches it at load time so the runtime
	// (commit 5) never sees it.
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindKafka, App: "my-api", Slug: "orders",
		Config: kafkaConfig,
		FilterCriteria: &FilterCriteria{
			Payload: []FilterClause{
				{Op: FilterOpJsonPath, Path: "$.foo.[0]"},
			},
		},
	}}}
	err := m.Validate()
	if err == nil || !strings.Contains(err.Error(), "jsonpath") {
		t.Errorf("err = %v, want jsonpath shape message", err)
	}
}

func TestValidate_FilterCriteria_NestedOrAnd(t *testing.T) {
	// Nested $or inside $and: the validator recurses and
	// accepts the well-formed tree. The runtime evaluator
	// (commit 5) preserves the nesting semantics.
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindKafka, App: "my-api", Slug: "orders",
		Config: kafkaConfig,
		FilterCriteria: &FilterCriteria{
			AND: []FilterClause{
				{
					Clauses: []FilterClause{
						{Op: FilterOpEq, Field: "x-tenant", Value: jsonRaw(`"acme"`)},
						{Op: FilterOpExists, Field: "x-event-id"},
					},
				},
			},
		},
	}}}
	if err := m.Validate(); err != nil {
		t.Errorf("err = %v, want nil (nested $or/$and is the documented superset shape)", err)
	}
}

func TestValidate_FilterCriteria_CronKindSkips(t *testing.T) {
	// FilterCriteria is meaningless for kind=cron (cron always
	// fires; no broker record to filter). The validator does
	// not run validateFilterCriteria for cron — a stray
	// filter_criteria on a cron trigger is silently ignored
	// (the runtime path doesn't read it for cron). Pin the
	// backward-compat contract: a cron trigger with a stray
	// filter_criteria still validates.
	m := &Manifest{Triggers: []Trigger{{
		Kind: TriggerKindCron, App: "my-api", Schedule: "0 3 * * *", Path: "/cleanup",
		FilterCriteria: &FilterCriteria{
			OR: []FilterClause{
				{Op: FilterOpExists, Field: "x-tenant"},
			},
		},
	}}}
	if err := m.Validate(); err != nil {
		t.Errorf("err = %v, want nil (cron ignores filter_criteria; pin the backward-compat contract)", err)
	}
}

func TestValidate_DatabaseDependencyDefaults(t *testing.T) {
	m := &Manifest{Databases: []DatabaseDependency{{Database: "orders"}}}
	if err := m.Validate(); err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	dependency := m.Databases[0]
	if dependency.EffectiveScope() != api.DefaultEnvScope {
		t.Fatalf("scope = %q, want %q", dependency.EffectiveScope(), api.DefaultEnvScope)
	}
	if dependency.EffectiveEnvironmentKey() != "DATABASE_URL" {
		t.Fatalf("environment key = %q, want DATABASE_URL", dependency.EffectiveEnvironmentKey())
	}
	if dependency.EffectiveAccess() != "read_write" {
		t.Fatalf("access = %q, want read_write", dependency.EffectiveAccess())
	}
}

func TestValidate_DatabaseDependencyMigrationAccess(t *testing.T) {
	m := &Manifest{Databases: []DatabaseDependency{{Database: "orders", Access: "migration", EnvironmentKey: "MIGRATION_DATABASE_URL"}}}
	if err := m.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestValidate_DatabaseDependencyRejectsInvalidShape(t *testing.T) {
	tests := []struct {
		name string
		deps []DatabaseDependency
		want string
	}{
		{name: "missing database", deps: []DatabaseDependency{{}}, want: "database is required"},
		{name: "invalid app", deps: []DatabaseDependency{{Database: "orders", App: "Bad_App"}}, want: "must match"},
		{name: "invalid scope", deps: []DatabaseDependency{{Database: "orders", Scope: "Production"}}, want: "scope"},
		{name: "invalid env", deps: []DatabaseDependency{{Database: "orders", EnvironmentKey: "database-url"}}, want: "env"},
		{name: "invalid access", deps: []DatabaseDependency{{Database: "orders", Access: "admin"}}, want: "access"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := (&Manifest{Databases: tt.deps}).Validate()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want substring %q", err, tt.want)
			}
		})
	}
}

func TestValidate_DatabaseDependencyRejectsDuplicate(t *testing.T) {
	m := &Manifest{Databases: []DatabaseDependency{
		{Database: "orders", App: "api"},
		{Database: "orders", App: "api"},
	}}
	if err := m.Validate(); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("err = %v, want duplicate dependency", err)
	}
}

func TestValidate_DatabaseDependencyRejectsDifferentDatabasesSameTarget(t *testing.T) {
	m := &Manifest{Databases: []DatabaseDependency{
		{Database: "orders", App: "api"},
		{Database: "analytics", App: "api"},
	}}
	if err := m.Validate(); err == nil || !strings.Contains(err.Error(), "duplicate (app, scope, env)") {
		t.Fatalf("err = %v, want duplicate target dependency", err)
	}
}

func TestValidate_BucketDependencyDefaults(t *testing.T) {
	m := &Manifest{Buckets: []BucketDependency{{Bucket: "assets"}}}
	if err := m.Validate(); err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	dependency := m.Buckets[0]
	if dependency.EffectiveScope() != api.DefaultEnvScope {
		t.Fatalf("scope = %q, want %q", dependency.EffectiveScope(), api.DefaultEnvScope)
	}
	if dependency.EffectivePermission() != api.ObjectBucketPermissionReadWrite {
		t.Fatalf("permission = %q, want read_write", dependency.EffectivePermission())
	}
	if dependency.EffectiveLabel() != "compute" {
		t.Fatalf("label = %q, want compute", dependency.EffectiveLabel())
	}
}

func TestValidate_BucketDependencyRejectsInvalidShape(t *testing.T) {
	tests := []struct {
		name string
		deps []BucketDependency
		want string
	}{
		{name: "missing bucket", deps: []BucketDependency{{}}, want: "bucket is required"},
		{name: "invalid app", deps: []BucketDependency{{Bucket: "assets", App: "Bad_App"}}, want: "must match"},
		{name: "invalid scope", deps: []BucketDependency{{Bucket: "assets", Scope: "Production"}}, want: "scope"},
		{name: "invalid permission", deps: []BucketDependency{{Bucket: "assets", Permission: "admin"}}, want: "permission"},
		{name: "invalid label", deps: []BucketDependency{{Bucket: "assets", Label: "\t"}}, want: "label"},
		{name: "invalid prefix", deps: []BucketDependency{{Bucket: "assets", Prefix: "assets"}}, want: "prefix"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := (&Manifest{Buckets: tt.deps}).Validate()
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want substring %q", err, tt.want)
			}
		})
	}
}

func TestValidate_BucketDependencyRejectsDuplicate(t *testing.T) {
	m := &Manifest{Buckets: []BucketDependency{
		{Bucket: "assets", App: "api", Scope: "production", Prefix: "GREGALE_S3_ASSETS"},
		{Bucket: "assets", App: "api", Scope: "production", Prefix: "GREGALE_S3_ASSETS"},
	}}
	if err := m.Validate(); err == nil || !strings.Contains(err.Error(), "duplicate") {
		t.Fatalf("err = %v, want duplicate dependency", err)
	}
}

// jsonRaw is a tiny helper that returns a json.RawMessage from a
// literal. Keeps the table-driven fixtures readable.
func jsonRaw(s string) json.RawMessage { return json.RawMessage(s) }

func manifestIntPtr(v int) *int { return &v }

func TestWorkerManifest_ParseAndValidate(t *testing.T) {
	dir := t.TempDir()
	content := `
worker:
  command: ./consumer
  drain_timeout: 45s
  stop_signal: SIGINT
  scale:
    min: 0
    max: 50
    metric: queue_lag
    target: 500
  source:
    kind: kafka
    config:
      brokers: ["localhost:9092"]
      topic: events
      group: worker-grp
`
	if err := os.WriteFile(filepath.Join(dir, "gregale.yaml"), []byte(content), 0o644); err != nil {
		t.Fatalf("write gregale.yaml: %v", err)
	}

	m, ok, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !ok || m.Worker == nil {
		t.Fatalf("Worker not parsed: %+v", m)
	}
	if m.Worker.Command != "./consumer" {
		t.Errorf("Command = %q, want ./consumer", m.Worker.Command)
	}
	if m.Worker.DrainTimeout != "45s" || m.Worker.DrainTimeoutSeconds() != 45 {
		t.Errorf("DrainTimeout = %q (%d s), want 45s (45 s)", m.Worker.DrainTimeout, m.Worker.DrainTimeoutSeconds())
	}
	if m.Worker.StopSignal != "SIGINT" {
		t.Errorf("StopSignal = %q, want SIGINT", m.Worker.StopSignal)
	}
	if m.Worker.Scale.Min != 0 || m.Worker.Scale.Max != 50 {
		t.Errorf("Scale min/max = %d/%d, want 0/50", m.Worker.Scale.Min, m.Worker.Scale.Max)
	}
	if m.Worker.Scale.Metric != "queue_lag" || m.Worker.Scale.Target != 500 {
		t.Errorf("Scale metric/target = %q/%v, want queue_lag/500", m.Worker.Scale.Metric, m.Worker.Scale.Target)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

// The CLI and apid's source deploys both apply LifecycleRequest, so the
// lifecycle hooks and worker settings it builds are the app update either
// path sends.
func TestManifestLifecycleRequest(t *testing.T) {
	for _, tc := range []struct {
		name, content string
		check         func(t *testing.T, req api.UpdateAppRequest, ok bool)
	}{
		{"no lifecycle or worker block", "release:\n  command: ./migrate\n", func(t *testing.T, _ api.UpdateAppRequest, ok bool) {
			if ok {
				t.Fatal("a manifest without lifecycle or worker asked for an app update")
			}
		}},
		{"lifecycle hooks", "lifecycle:\n  before_checkpoint:\n    path: /internal/before-checkpoint\n    timeout_ms: 2000\n  after_restore:\n    path: /internal/after-restore\n    timeout_ms: 1500\n",
			func(t *testing.T, req api.UpdateAppRequest, ok bool) {
				if !ok || req.BeforeCheckpoint == nil || req.BeforeCheckpoint.Path != "/internal/before-checkpoint" || req.BeforeCheckpoint.TimeoutMS != 2000 ||
					req.AfterRestore == nil || req.AfterRestore.Path != "/internal/after-restore" || req.AfterRestore.TimeoutMS != 1500 || req.ExecutionMode != nil {
					t.Fatalf("request = %+v, ok=%v", req, ok)
				}
			}},
		{"worker block", "worker:\n  command: ./consumer\n  drain_timeout: 45s\n  stop_signal: SIGINT\n  scale:\n    min: 0\n    max: 50\n    metric: queue_lag\n    target: 500\n",
			func(t *testing.T, req api.UpdateAppRequest, ok bool) {
				if !ok || req.ExecutionMode == nil || *req.ExecutionMode != api.ExecutionModeWorker || req.WorkerReplicas == nil ||
					req.StopGracePeriodS == nil || *req.StopGracePeriodS != 45 || req.StopSignal == nil || *req.StopSignal != "SIGINT" {
					t.Fatalf("request = %+v, ok=%v", req, ok)
				}
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, err := ParseBytes([]byte(tc.content))
			if err != nil {
				t.Fatal(err)
			}
			req, ok := m.LifecycleRequest()
			tc.check(t, req, ok)
		})
	}
}

func TestWorkerManifest_CustomMetricScaleParsesName(t *testing.T) {
	dir := t.TempDir()
	content := `
worker:
  command: ./consumer
  scale:
    min: 1
    max: 10
    metric: custom
    name: mcp_tasks_outstanding
    target: 4
    observer_app_slug: mcp-observer
`
	if err := os.WriteFile(filepath.Join(dir, "gregale.yaml"), []byte(content), 0o644); err != nil {
		t.Fatalf("write gregale.yaml: %v", err)
	}
	manifest, ok, err := Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if !ok || manifest.Worker == nil {
		t.Fatalf("Worker not parsed: %+v", manifest)
	}
	if err := manifest.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	got := manifest.Worker.Scale.ToAPI()
	if got.Metric != api.ScalingMetricCustom || got.Name != "mcp_tasks_outstanding" || got.Target != 4 || got.ObserverAppSlug != "mcp-observer" {
		t.Fatalf("worker scale API = %+v, want custom gauge target", got)
	}
}

func TestWorkerManifest_ValidationErrors(t *testing.T) {
	tests := []struct {
		name string
		spec WorkerSpec
		want string
	}{
		{
			name: "negative min",
			spec: WorkerSpec{Scale: WorkerScaleSpec{Min: -1, Max: 10, Metric: "queue_lag", Target: 100}},
			want: "cannot be negative",
		},
		{
			name: "max less than min",
			spec: WorkerSpec{Scale: WorkerScaleSpec{Min: 10, Max: 5, Metric: "queue_lag", Target: 100}},
			want: "cannot be less than min",
		},
		{
			name: "invalid metric",
			spec: WorkerSpec{Scale: WorkerScaleSpec{Min: 0, Max: 10, Metric: "cpu_percent", Target: 80}},
			want: "is not in the closed set",
		},
		{
			name: "queue_lag non-positive target",
			spec: WorkerSpec{Scale: WorkerScaleSpec{Min: 0, Max: 10, Metric: "queue_lag", Target: 0}},
			want: "value must be > 0 for queue_lag",
		},
		{
			name: "custom metric requires name",
			spec: WorkerSpec{Scale: WorkerScaleSpec{Min: 1, Max: 5, Metric: api.ScalingMetricCustom, Target: 4}},
			want: "is required for metric",
		},
		{
			name: "custom metric valid",
			spec: WorkerSpec{Scale: WorkerScaleSpec{Min: 1, Max: 5, Metric: api.ScalingMetricCustom, Name: "mcp_tasks_outstanding", Target: 4}},
		},
		{
			name: "MCP task scale-to-zero requires observer app",
			spec: WorkerSpec{Scale: WorkerScaleSpec{Min: 0, Max: 5, Metric: api.ScalingMetricCustom, Name: "mcp_tasks_outstanding", Target: 4}},
			want: "observer_app_slug is required",
		},
		{
			name: "observer app slug requires MCP task metric",
			spec: WorkerSpec{Scale: WorkerScaleSpec{Min: 1, Max: 5, Metric: "queue_lag", Target: 10, ObserverAppSlug: "mcp-observer"}},
			want: "requires the mcp_tasks_outstanding custom metric",
		},
		{
			name: "unsupported source kind",
			spec: WorkerSpec{
				Scale:  WorkerScaleSpec{Min: 0, Max: 10, Metric: "queue_lag", Target: 100},
				Source: &Trigger{Kind: "unsupported"},
			},
			want: "unsupported kind",
		},
		{
			name: "amqp source kind not available yet",
			spec: WorkerSpec{
				Scale:  WorkerScaleSpec{Min: 0, Max: 10, Metric: "queue_lag", Target: 100},
				Source: &Trigger{Kind: TriggerKindAMQP, Config: map[string]any{"url": "amqp://broker.example/", "queue": "orders"}},
			},
			want: "amqp triggers are not available yet",
		},
		{
			name: "negative drain_timeout_s",
			spec: WorkerSpec{
				DrainTimeoutS: -5,
				Scale:         WorkerScaleSpec{Min: 0, Max: 10, Metric: "queue_lag", Target: 100},
			},
			want: "cannot be negative",
		},
		{
			name: "invalid drain_timeout string",
			spec: WorkerSpec{
				DrainTimeout: "not-a-duration",
				Scale:        WorkerScaleSpec{Min: 0, Max: 10, Metric: "queue_lag", Target: 100},
			},
			want: "invalid drain_timeout",
		},
		{
			name: "unsupported stop signal",
			spec: WorkerSpec{
				StopSignal: "SIGKILL",
				Scale:      WorkerScaleSpec{Min: 0, Max: 10, Metric: "queue_lag", Target: 100},
			},
			want: "unsupported stop_signal",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := &Manifest{Worker: &tt.spec}
			err := m.Validate()
			if tt.want == "" {
				if err != nil {
					t.Fatalf("Validate error = %v, want nil", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("Validate error = %v, want substring %q", err, tt.want)
			}
		})
	}
}

// adr: 195 — a valid schedule must survive Validate and land on the wire
// shape with its duration converted to seconds.
func TestScalingConfig_SchedulesToAPI(t *testing.T) {
	cfg := &ScalingConfig{
		Timezone: "Europe/Istanbul",
		Schedules: []ScalingSchedule{
			{Cron: "0 8 * * 1-5", Duration: "12h", MinInstances: 3},
			{Cron: "0 2 * * *", Duration: "90m", MinInstances: 1},
		},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	out := cfg.ToAPI()
	if out.Timezone != "Europe/Istanbul" {
		t.Errorf("timezone = %q, want Europe/Istanbul", out.Timezone)
	}
	if len(out.Schedules) != 2 {
		t.Fatalf("schedules = %d, want 2", len(out.Schedules))
	}
	if out.Schedules[0].DurationS != 12*3600 {
		t.Errorf("12h -> %d seconds, want %d", out.Schedules[0].DurationS, 12*3600)
	}
	if out.Schedules[1].DurationS != 90*60 {
		t.Errorf("90m -> %d seconds, want %d", out.Schedules[1].DurationS, 90*60)
	}
	if out.Schedules[0].MinInstances != 3 || out.Schedules[0].Cron != "0 8 * * 1-5" {
		t.Errorf("schedule[0] = %+v, want the manifest values", out.Schedules[0])
	}
}

func TestAsyncRoutesManifestParseAndValidate(t *testing.T) {
	m, err := ParseBytes([]byte(`async_routes:
  - app: reports
    name: create-report
    match_host: reports.example.com
    match_path: /reports
    on_success: hook-success
    on_failure: hook-dead-letter
    retry_policy:
      max_attempts: 4
      base_seconds: 1
      max_seconds: 30
      jitter_seconds: 0.2
    max_age_seconds: 600
`))
	if err != nil {
		t.Fatalf("ParseBytes: %v", err)
	}
	if len(m.AsyncRoutes) != 1 {
		t.Fatalf("async_routes = %d, want 1", len(m.AsyncRoutes))
	}
	route := m.AsyncRoutes[0]
	if route.App != "reports" || route.Name != "create-report" || route.MatchPath != "/reports" || route.MaxAgeSeconds != 600 {
		t.Fatalf("route = %+v", route)
	}
	if err := m.Validate(); err != nil {
		t.Fatalf("Validate: %v", err)
	}
}

func TestAsyncRoutesManifestExplicitEmptyAndValidation(t *testing.T) {
	empty, err := ParseBytes([]byte("async_routes: []\n"))
	if err != nil {
		t.Fatalf("ParseBytes empty: %v", err)
	}
	if empty.AsyncRoutes == nil {
		t.Fatal("async_routes: [] decoded as nil; explicit empty must clear managed routes")
	}

	valid := AsyncRoute{App: "reports", Name: "create-report", MatchHost: "reports.example.com", MatchPath: "/reports"}
	for _, tc := range []struct {
		name   string
		routes []AsyncRoute
		want   string
	}{
		{name: "unsafe method", routes: []AsyncRoute{{App: "reports", Name: "read-report", MatchHost: "reports.example.com", MatchPath: "/reports", MatchMethods: []string{"GET"}}}, want: "only supports POST"},
		{name: "duplicate identity", routes: []AsyncRoute{valid, valid}, want: "duplicate name"},
		{name: "duplicate route match", routes: []AsyncRoute{valid, {App: "reports", Name: "create-report-v2", MatchHost: "reports.example.com", MatchPath: "/reports"}}, want: "duplicate route match"},
		{name: "invalid max age", routes: []AsyncRoute{{App: "reports", Name: "create-report", MatchHost: "reports.example.com", MatchPath: "/reports", MaxAgeSeconds: api.MaxAsyncRouteAgeSeconds + 1}}, want: "max_age_seconds"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := (&Manifest{AsyncRoutes: tc.routes}).Validate(); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate() = %v, want error containing %q", err, tc.want)
			}
		})
	}
}

// TestParseManifestErrorsNameKeysNotGoTypes reproduces production-us hunt
// #4: a typo'd key surfaced as "decode: yaml: unmarshal errors: line 4:
// field unknown_top_key not found in type gregalemanifest.Manifest".
func TestParseManifestErrorsNameKeysNotGoTypes(t *testing.T) {
	for _, tc := range []struct {
		yaml string
		want []string
	}{
		{yaml: "trigers: []\n", want: []string{`line 1: unknown key "trigers"`, `did you mean "triggers"?`}},
		{yaml: "function:\n  runtime: node22\n  memory_mb: 1\n", want: []string{`line 3: unknown key "memory_mb" under function:`}},
		// H10-76: the hosting section's type is hostingconfig.Config, outside
		// this package, so the error named the Go type with no suggestion.
		{yaml: "hosting:\n  health_path: /healthz\n", want: []string{`line 2: unknown key "health_path" under hosting:`, `did you mean "health"?`}},
		{yaml: "hosting:\n  prot: 8080\n", want: []string{`unknown key "prot" under hosting:`, `did you mean "port"?`}},
	} {
		_, err := ParseBytes([]byte(tc.yaml))
		if err == nil {
			t.Fatalf("ParseBytes(%q) succeeded, want an error", tc.yaml)
		}
		for _, want := range tc.want {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("ParseBytes(%q) error = %q, want it to contain %q", tc.yaml, err, want)
			}
		}
		if strings.Contains(err.Error(), "gregalemanifest.") || strings.Contains(err.Error(), "hostingconfig.") || strings.Contains(err.Error(), "unmarshal errors") {
			t.Errorf("error still names Go internals: %q", err)
		}
	}
}

func TestContractCommandManifest(t *testing.T) {
	for _, command := range []string{"node migrate.js contract", "echo\x00invalid", strings.Repeat("x", api.AppTaskMaxCommandArgBytes+1)} {
		config := &ReleaseConfig{Command: "node migrate.js expand", ContractCommand: command}
		err := config.Validate()
		if command == "node migrate.js contract" && err != nil {
			t.Fatal(err)
		}
		if command != "node migrate.js contract" && err == nil {
			t.Fatal("invalid cleanup command accepted")
		}
	}
	if err := (&ReleaseConfig{ContractCommand: "node migrate.js contract"}).Validate(); err != nil {
		t.Fatalf("Procfile expansion owner cannot declare cleanup: %v", err)
	}
}

// adr: 1036
func TestValidateBucketComputeTriggers(t *testing.T) {
	for _, decl := range []string{"", "    triggers: []\n", "    triggers:\n      - id: incoming\n        prefix: uploads/\n"} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "gregale.yaml"), []byte("buckets:\n  - bucket: assets\n"+decl), 0600); err != nil {
			t.Fatal(err)
		}
		m, _, err := Load(dir)
		if err != nil {
			t.Fatal(err)
		}
		if err = m.Validate(); err != nil {
			t.Fatal(err)
		}
		if (m.Buckets[0].Triggers != nil) != (decl != "") {
			t.Fatal("declaration intent lost", m.Buckets)
		}
	}
}

// ADR-20261018101500 amendment 2026-10-27: the CLI and apid's source deploys
// apply one scaling policy. A worker block's metric takes the bounds and
// target, and the cooldowns are never zero, which the API refuses.
func TestScalingPolicyRequest(t *testing.T) {
	parse := func(t *testing.T, content string) *Manifest {
		t.Helper()
		m, err := ParseBytes([]byte(content))
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	worker := parse(t, "worker:\n  scale:\n    min: 0\n    max: 3\n    metric: queue_depth\n    target: 100\n")
	policy := worker.ScalingPolicyRequest()
	if policy == nil || policy.MinInstances != 0 || policy.MaxInstances != 3 || policy.Target == nil ||
		policy.Target.Metric != api.ScalingMetricQueueDepth || policy.Target.Value != 100 ||
		policy.ScaleOutCooldownS != defaultScaleOutCooldownS || policy.ScaleInCooldownS != defaultScaleInCooldownS {
		t.Fatalf("worker block policy = %+v", policy)
	}

	both := parse(t, "worker:\n  scale:\n    min: 1\n    max: 4\n    metric: queue_depth\n    target: 20\n"+
		"scaling:\n  scale_in_cooldown_s: 120\n  targets:\n    - metric: cpu\n      value: 70\n")
	policy = both.ScalingPolicyRequest()
	if policy == nil || policy.MinInstances != 1 || policy.MaxInstances != 4 || len(policy.Targets) != 0 ||
		policy.Target == nil || policy.Target.Metric != api.ScalingMetricQueueDepth || policy.ScaleInCooldownS != 120 {
		t.Fatalf("worker over scaling block = %+v", policy)
	}

	scalingOnly := parse(t, "scaling:\n  min_instances: 0\n  max_instances: 2\n")
	if policy := scalingOnly.ScalingPolicyRequest(); policy == nil || policy.MaxInstances != 2 || policy.Target != nil {
		t.Fatalf("scaling block policy = %+v", policy)
	}
	noMetric := parse(t, "worker:\n  scale:\n    min: 1\n    max: 1\n")
	if policy := noMetric.ScalingPolicyRequest(); policy != nil {
		t.Fatalf("worker without a metric asked for a policy: %+v", policy)
	}
}
