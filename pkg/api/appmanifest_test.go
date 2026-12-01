package api

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestAppManifestRejectsCompanionOnlyGRPCHealthcheck(t *testing.T) {
	manifest := AppManifest{
		Entrypoint: []string{"/app"},
		Healthcheck: &AppManifestHealthcheck{
			GRPC: &SidecarGRPCProbe{Port: 50051, Service: "grpc.health.v1.Health"},
		},
	}
	if err := manifest.Validate(); err == nil || !strings.Contains(err.Error(), "only for companion probes") {
		t.Fatalf("Validate() = %v, want companion-only gRPC probe rejection", err)
	}
}

func TestManifestDefaults(t *testing.T) {
	m := AppManifest{Entrypoint: []string{"/app/server"}}
	if m.EffectivePort() != DefaultAppPort {
		t.Errorf("port default = %d, want %d", m.EffectivePort(), DefaultAppPort)
	}
	if m.EffectiveUser() != DefaultAppUser {
		t.Errorf("user default = %q, want %q", m.EffectiveUser(), DefaultAppUser)
	}
	if m.EffectiveWorkingDir() != "/" {
		t.Errorf("workdir default = %q, want /", m.EffectiveWorkingDir())
	}
	if got := m.EffectiveServiceBindingTransport(); got != ServiceBindingTransportHTTP {
		t.Errorf("service binding transport default = %q, want %q", got, ServiceBindingTransportHTTP)
	}
}

func TestAppManifestServiceBindingTransportValidation(t *testing.T) {
	manifest := AppManifest{Entrypoint: []string{"/app"}, ServiceBindingTransport: ServiceBindingTransportHTTPS}
	if got := manifest.EffectiveServiceBindingTransport(); got != ServiceBindingTransportHTTPS {
		t.Fatalf("effective service binding transport = %q, want %q", got, ServiceBindingTransportHTTPS)
	}
	if err := manifest.Validate(); err != nil {
		t.Fatalf("valid HTTPS service binding transport: %v", err)
	}
	manifest.ServiceBindingTransport = ServiceBindingTransport("cleartext")
	if err := manifest.Validate(); err == nil {
		t.Fatal("accepted unsupported service binding transport")
	}
}

func TestAppManifestWorkerMode(t *testing.T) {
	m := AppManifest{ExecutionMode: ExecutionModeWorker}
	if err := m.ValidateLifecyclePlan(PlanHobby); err != nil {
		t.Fatalf("worker lifecycle validation: %v", err)
	}
	if got := m.EffectiveRestartPolicy(); got != RestartPolicyAlways {
		t.Fatalf("worker restart policy = %q, want %q", got, RestartPolicyAlways)
	}
}

func TestManifestExplicitValuesWin(t *testing.T) {
	m := AppManifest{
		Entrypoint: []string{"/app/server"},
		Port:       8080,
		User:       "nobody",
		WorkingDir: "/srv",
	}
	if m.EffectivePort() != 8080 {
		t.Errorf("port override = %d, want 8080", m.EffectivePort())
	}
	if m.EffectiveUser() != "nobody" {
		t.Errorf("user override = %q", m.EffectiveUser())
	}
	if m.EffectiveWorkingDir() != "/srv" {
		t.Errorf("workdir override = %q", m.EffectiveWorkingDir())
	}
}

func TestManifestValidate(t *testing.T) {
	tests := []struct {
		name string
		m    AppManifest
		ok   bool
	}{
		{"valid", AppManifest{Entrypoint: []string{"node", "index.js"}}, true},
		{"crawler policy wake", AppManifest{Entrypoint: []string{"x"}, CrawlerPolicy: CrawlerPolicyWake}, true},
		{"crawler policy cached", AppManifest{Entrypoint: []string{"x"}, CrawlerPolicy: CrawlerPolicyCached}, true},
		{"crawler policy block", AppManifest{Entrypoint: []string{"x"}, CrawlerPolicy: CrawlerPolicyBlock}, true},
		{"crawler policy invalid", AppManifest{Entrypoint: []string{"x"}, CrawlerPolicy: "ignore"}, false},
		{"version cookie valid", AppManifest{Entrypoint: []string{"x"}, VersionAffinityCookie: "__Host-visitor.id"}, true},
		{"version cookie invalid", AppManifest{Entrypoint: []string{"x"}, VersionAffinityCookie: "visitor id"}, false},
		{"version cookie platform reserved", AppManifest{Entrypoint: []string{"x"}, VersionAffinityCookie: "gregale_affinity"}, false},
		{"managed cookie valid", AppManifest{Entrypoint: []string{"x"}, VersionAffinityManagedCookie: true}, true},
		{"managed cookie name reserved", AppManifest{Entrypoint: []string{"x"}, VersionAffinityCookie: ManagedVersionAffinityCookieName}, false},
		{"managed release cookie name reserved", AppManifest{Entrypoint: []string{"x"}, VersionAffinityCookie: ManagedReleaseContextCookieName}, false},
		{"managed cookie conflicts with source", AppManifest{Entrypoint: []string{"x"}, VersionAffinityCookie: "visitor_id", VersionAffinityManagedCookie: true}, false},
		{"empty entrypoint", AppManifest{}, false},
		{"empty argv0", AppManifest{Entrypoint: []string{""}}, false},
		{"bad port", AppManifest{Entrypoint: []string{"x"}, Port: 70000}, false},
		{"neg port", AppManifest{Entrypoint: []string{"x"}, Port: -1}, false},
		{"secret reload SIGHUP", AppManifest{Entrypoint: []string{"x"}, SecretReloadSignal: "SIGHUP"}, true},
		{"secret reload SIGUSR1", AppManifest{Entrypoint: []string{"x"}, SecretReloadSignal: "SIGUSR1"}, true},
		{"secret reload readiness without signal", AppManifest{Entrypoint: []string{"x"}, SecretReloadReadiness: true}, false},
		{"secret reload readiness", AppManifest{Entrypoint: []string{"x"}, SecretReloadSignal: "SIGHUP", SecretReloadReadiness: true}, true},
		{"secret reload invalid signal", AppManifest{Entrypoint: []string{"x"}, SecretReloadSignal: "SIGTERM"}, false},
		{"secret reload collides with stop signal", AppManifest{Entrypoint: []string{"x"}, SecretReloadSignal: "SIGHUP", StopSignal: "HUP"}, false},
		{"protocol ports", AppManifest{Entrypoint: []string{"x"}, Ports: []WorkloadPort{
			{Name: "http", Port: 8080, Protocol: WorkloadPortTCP},
			{Name: "dns", Port: 8080, Protocol: WorkloadPortUDP},
		}}, true},
		{"duplicate protocol port", AppManifest{Entrypoint: []string{"x"}, Ports: []WorkloadPort{
			{Name: "a", Port: 8080, Protocol: WorkloadPortTCP},
			{Name: "b", Port: 8080, Protocol: WorkloadPortTCP},
		}}, false},
		// Issue #460 / ADR-053 — env_secrets refs (PR-B wiring). Ref names
		// match ^[A-Z][A-Z0-9_]*$ (same grammar as pkg/api/dto.go's apid
		// validation, mirrored to keep the manifest contract self-contained).
		{"env_secrets well-formed", AppManifest{
			Entrypoint: []string{"x"},
			EnvSecrets: map[string]string{"DB_URL": "secret:DB_URL"},
		}, true},
		{"env_secrets missing prefix", AppManifest{
			Entrypoint: []string{"x"},
			EnvSecrets: map[string]string{"DB_URL": "plaintext"},
		}, false},
		{"env_secrets bad ref name (leading digit)", AppManifest{
			Entrypoint: []string{"x"},
			EnvSecrets: map[string]string{"DB_URL": "secret:1bad"},
		}, false},
		// Sealed keys take mixed case (ADR-20261128195037 §1.1).
		{"env_secrets lower-case ref name", AppManifest{
			Entrypoint: []string{"x"},
			EnvSecrets: map[string]string{"DB_URL": "secret:lowercase"},
		}, true},
		{"env_secrets empty value", AppManifest{
			Entrypoint: []string{"x"},
			EnvSecrets: map[string]string{"DB_URL": ""},
		}, false},
		{"env_secrets empty map", AppManifest{
			Entrypoint: []string{"x"},
			EnvSecrets: map[string]string{},
		}, true},
		// M-1 (ADR-136) — StopGracePeriod bounded at the manifest side
		// to keep the platform's tail-drain budget sane. M-2 commit
		// 10 tightens the cap per-plan via ValidatePlan; the
		// gross back-compat (5 min) is the absolute ceiling on
		// Scale's per-plan cap of 120 s. These tests pin
		// PlanScale's per-plan cap (DefaultStopGracePeriodS=120)
		// to surface regressions in the back-compat shim.
		{"stop_grace_period zero ok", AppManifest{
			Entrypoint: []string{"x"}, StopGracePeriod: 0,
		}, true},
		{"stop_grace_period under cap ok", AppManifest{
			Entrypoint: []string{"x"}, StopGracePeriod: 30 * time.Second,
		}, true},
		{"stop_grace_period at scale cap ok", AppManifest{
			// 2 min == exactly the Scale per-plan cap
			// (Limits.Scale.DefaultStopGracePeriodS = 120).
			Entrypoint: []string{"x"}, StopGracePeriod: 2 * time.Minute,
		}, true},
		{"stop_grace_period over per-plan cap rejected", AppManifest{
			// 2 min + 1 ns: still under the absolute 5-min
			// ceiling but over the Scale per-plan cap.
			Entrypoint: []string{"x"}, StopGracePeriod: 2*time.Minute + time.Second,
		}, false},
		{"stop_grace_period over absolute cap rejected", AppManifest{
			Entrypoint: []string{"x"}, StopGracePeriod: 10 * time.Minute,
		}, false},
		{"stop_grace_period negative rejected", AppManifest{
			Entrypoint: []string{"x"}, StopGracePeriod: -1 * time.Second,
		}, false},
		// M-2 (ADR-137) — ExecutionMode closed-set.
		{"execution_mode empty defaults to request", AppManifest{
			Entrypoint: []string{"x"},
		}, true},
		{"execution_mode=worker", AppManifest{
			Entrypoint: []string{"x"}, ExecutionMode: ExecutionModeWorker,
		}, true},
		{"execution_mode=job", AppManifest{
			Entrypoint: []string{"x"}, ExecutionMode: ExecutionModeJob,
		}, true},
		{"execution_mode=service with replicas", AppManifest{
			Entrypoint:      []string{"x"},
			ExecutionMode:   ExecutionModeService,
			ServiceReplicas: &ServiceReplicas{Min: 1, Max: 3, Desired: 2},
		}, true},
		{"execution_mode=bogus rejected", AppManifest{
			Entrypoint: []string{"x"}, ExecutionMode: "bogus",
		}, false},
		// M-2 (ADR-137 §Decision 2) — per-mode RestartPolicy defaults.
		{"restart_policy=always on job rejected", AppManifest{
			Entrypoint:    []string{"x"},
			ExecutionMode: ExecutionModeJob,
			RestartPolicy: RestartPolicyAlways,
		}, false},
		{"restart_policy=always on worker ok", AppManifest{
			Entrypoint:    []string{"x"},
			ExecutionMode: ExecutionModeWorker,
			RestartPolicy: RestartPolicyAlways,
		}, true},
		{"restart_policy=no on job ok", AppManifest{
			Entrypoint:    []string{"x"},
			ExecutionMode: ExecutionModeJob,
			RestartPolicy: RestartPolicyNo,
		}, true},
		{"restart_policy=bogus rejected", AppManifest{
			Entrypoint:    []string{"x"},
			RestartPolicy: "bogus",
		}, false},
		// M-2 (ADR-137/138, commit 10) — StartupDeadlineS /
		// MaxRetries per-plan caps. Tests pin PlanScale's
		// per-plan ceiling (120 s / 20 retries) so a regression
		// in the Limits table surfaces here. The gross
		// MaxAppManifest* constants remain as absolute ceilings
		// for the Scale plan and are pinned at the bottom of
		// the table.
		{"startup_deadline_s zero ok", AppManifest{
			Entrypoint: []string{"x"},
		}, true},
		// ADR-20261114120000: every cold boot gets the app's deadline, so
		// Scale accepts its 120 s startup window again (H12-10 capped it at
		// 30 s while only the deploy prime did).
		{"startup_deadline_s at scale cap ok", AppManifest{
			Entrypoint:       []string{"x"},
			StartupDeadlineS: 120,
		}, true},
		{"startup_deadline_s past the scale window rejected", AppManifest{
			Entrypoint:       []string{"x"},
			StartupDeadlineS: 121,
		}, false},
		{"startup_deadline_s over absolute cap rejected", AppManifest{
			Entrypoint:       []string{"x"},
			StartupDeadlineS: MaxAppManifestStartupDeadlineS + 1,
		}, false},
		{"startup_deadline_s negative rejected", AppManifest{
			Entrypoint:       []string{"x"},
			StartupDeadlineS: -1,
		}, false},
		{"max_retries at scale cap ok", AppManifest{
			Entrypoint: []string{"x"},
			MaxRetries: 20, // DefaultMaxRetries for Scale
		}, true},
		{"max_retries over per-plan cap rejected", AppManifest{
			Entrypoint: []string{"x"},
			MaxRetries: 21,
		}, false},
		{"max_retries over absolute cap rejected", AppManifest{
			Entrypoint: []string{"x"},
			MaxRetries: MaxAppManifestMaxRetries + 1,
		}, false},
		// ServiceReplicas shape (ADR-137 §Decision 3).
		{"service_replicas negative rejected", AppManifest{
			Entrypoint:      []string{"x"},
			ServiceReplicas: &ServiceReplicas{Min: -1, Max: 3, Desired: 2},
		}, false},
		{"service_replicas min>max rejected", AppManifest{
			Entrypoint:      []string{"x"},
			ServiceReplicas: &ServiceReplicas{Min: 5, Max: 3, Desired: 4},
		}, false},
		{"service_replicas desired<min rejected", AppManifest{
			Entrypoint:      []string{"x"},
			ServiceReplicas: &ServiceReplicas{Min: 2, Max: 5, Desired: 1},
		}, false},
		{"service_replicas desired>max rejected", AppManifest{
			Entrypoint:      []string{"x"},
			ServiceReplicas: &ServiceReplicas{Min: 1, Max: 5, Desired: 10},
		}, false},
		// WorkerReplicas shape
		{"worker_replicas requires worker mode", AppManifest{
			Entrypoint:     []string{"x"},
			ExecutionMode:  ExecutionModeRequest,
			WorkerReplicas: &WorkerScaling{Min: 0, Max: 5, Metric: "queue_lag", Target: 100},
		}, false},
		{"worker_replicas negative min rejected", AppManifest{
			Entrypoint:     []string{"x"},
			ExecutionMode:  ExecutionModeWorker,
			WorkerReplicas: &WorkerScaling{Min: -1, Max: 5, Metric: "queue_lag", Target: 100},
		}, false},
		{"worker_replicas min>max rejected", AppManifest{
			Entrypoint:     []string{"x"},
			ExecutionMode:  ExecutionModeWorker,
			WorkerReplicas: &WorkerScaling{Min: 10, Max: 5, Metric: "queue_lag", Target: 100},
		}, false},
		{"worker_replicas valid", AppManifest{
			Entrypoint:     []string{"x"},
			ExecutionMode:  ExecutionModeWorker,
			WorkerReplicas: &WorkerScaling{Min: 0, Max: 5, Metric: "queue_lag", Target: 100},
		}, true},
		{"worker_replicas custom valid", AppManifest{
			Entrypoint:     []string{"x"},
			ExecutionMode:  ExecutionModeWorker,
			WorkerReplicas: &WorkerScaling{Min: 1, Max: 5, Metric: ScalingMetricCustom, Name: "mcp_tasks_outstanding", Target: 4},
		}, true},
		{"worker_replicas scale-to-zero MCP tasks require observer", AppManifest{
			Entrypoint:     []string{"x"},
			ExecutionMode:  ExecutionModeWorker,
			WorkerReplicas: &WorkerScaling{Min: 0, Max: 5, Metric: ScalingMetricCustom, Name: "mcp_tasks_outstanding", Target: 4},
		}, false},
		{"worker_replicas scale-to-zero MCP tasks with observer valid", AppManifest{
			Entrypoint:     []string{"x"},
			ExecutionMode:  ExecutionModeWorker,
			WorkerReplicas: &WorkerScaling{Min: 0, Max: 5, Metric: ScalingMetricCustom, Name: "mcp_tasks_outstanding", Target: 4, ObserverAppSlug: "mcp-observer"},
		}, true},
		{"worker_replicas observer requires MCP task metric", AppManifest{
			Entrypoint:     []string{"x"},
			ExecutionMode:  ExecutionModeWorker,
			WorkerReplicas: &WorkerScaling{Min: 1, Max: 5, Metric: "queue_lag", Target: 4, ObserverAppSlug: "mcp-observer"},
		}, false},
		{"worker_replicas observer slug validated", AppManifest{
			Entrypoint:     []string{"x"},
			ExecutionMode:  ExecutionModeWorker,
			WorkerReplicas: &WorkerScaling{Min: 1, Max: 5, Metric: ScalingMetricCustom, Name: "mcp_tasks_outstanding", Target: 4, ObserverAppSlug: "invalid_slug"},
		}, false},
		{"worker_replicas custom requires name", AppManifest{
			Entrypoint:     []string{"x"},
			ExecutionMode:  ExecutionModeWorker,
			WorkerReplicas: &WorkerScaling{Min: 1, Max: 5, Metric: ScalingMetricCustom, Target: 4},
		}, false},
		{"worker_replicas name requires custom metric", AppManifest{
			Entrypoint:     []string{"x"},
			ExecutionMode:  ExecutionModeWorker,
			WorkerReplicas: &WorkerScaling{Min: 1, Max: 5, Metric: ScalingMetricQueueDepth, Name: "mcp_tasks_outstanding", Target: 4},
		}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.m.Validate()
			if (err == nil) != tt.ok {
				t.Errorf("Validate() err=%v, want ok=%v", err, tt.ok)
			}
		})
	}
}

func TestManifestRoundTrip(t *testing.T) {
	in := AppManifest{
		Entrypoint: []string{"node", "server.js"},
		Env:        map[string]string{"NODE_ENV": "production"},
		EnvSecrets: map[string]string{"DB_URL": "secret:DB_URL", "API_KEY": "secret:API_KEY"},
		Port:       3000,
		Ports:      []WorkloadPort{{Name: "http", Port: 3000, Protocol: WorkloadPortTCP}, {Name: "dns", Port: 53, Protocol: WorkloadPortUDP}},
		Healthz:    "/healthz",
	}
	var buf bytes.Buffer
	if err := WriteManifest(&buf, in); err != nil {
		t.Fatal(err)
	}
	out, err := ReadManifest(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if out.Entrypoint[1] != "server.js" || out.Port != 3000 || len(out.Ports) != 2 || out.Env["NODE_ENV"] != "production" {
		t.Errorf("round trip mismatch: %+v", out)
	}
	if out.EnvSecrets["DB_URL"] != "secret:DB_URL" || out.EnvSecrets["API_KEY"] != "secret:API_KEY" {
		t.Errorf("env_secrets round trip mismatch: %+v", out.EnvSecrets)
	}
}

func TestReadManifestRejectsInvalid(t *testing.T) {
	if _, err := ReadManifest(strings.NewReader(`{"port":3000}`)); err == nil {
		t.Error("manifest with no entrypoint should fail validation on read")
	}
}

func TestErrAppLayerTooLarge(t *testing.T) {
	l := MustLimitsFor(PlanFree) // 256 MB cap
	p := ErrAppLayerTooLarge(l, 300*1024*1024)
	if p.Code != CodeAppLayerTooBig {
		t.Errorf("code = %q", p.Code)
	}
	if p.Limit == nil || *p.Limit != 256*1024*1024 {
		t.Errorf("limit not set to plan cap bytes: %v", p.Limit)
	}
	if !strings.Contains(p.Detail, "256 MB") {
		t.Errorf("detail should name the cap: %q", p.Detail)
	}
}

// TestEffectiveExecutionModeAndRestartPolicy pins the per-mode defaults
// (ADR-137 §Decision 1 + §Decision 2). Existing manifests with neither
// ExecutionMode nor RestartPolicy set must default to "request" /
// "on-failure" — preserving today's behaviour for customers who haven't
// opted into the new fields. request → on-failure prevents the
// infinite-restart loop on clean-exit HTTP servers (the supervisor
// re-execs, MaxRetries trips, false crash_loop fires).
func TestEffectiveExecutionModeAndRestartPolicy(t *testing.T) {
	tests := []struct {
		name        string
		m           AppManifest
		wantMode    string
		wantRestart string
	}{
		{"empty → request/on-failure", AppManifest{Entrypoint: []string{"x"}}, ExecutionModeRequest, RestartPolicyOnFailure},
		{"explicit request", AppManifest{Entrypoint: []string{"x"}, ExecutionMode: "request"}, "request", RestartPolicyOnFailure},
		{"service → always", AppManifest{Entrypoint: []string{"x"}, ExecutionMode: "service"}, "service", RestartPolicyAlways},
		{"worker → always", AppManifest{Entrypoint: []string{"x"}, ExecutionMode: "worker"}, "worker", RestartPolicyAlways},
		{"job → no", AppManifest{Entrypoint: []string{"x"}, ExecutionMode: "job"}, "job", RestartPolicyNo},
		{"explicit restart overrides default", AppManifest{Entrypoint: []string{"x"}, ExecutionMode: "worker", RestartPolicy: "on-failure"}, "worker", RestartPolicyOnFailure},
		{"explicit job restart policy wins", AppManifest{Entrypoint: []string{"x"}, ExecutionMode: "job", RestartPolicy: "on-failure"}, "job", RestartPolicyOnFailure},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.m.EffectiveExecutionMode(); got != tt.wantMode {
				t.Errorf("EffectiveExecutionMode()=%q, want %q", got, tt.wantMode)
			}
			if got := tt.m.EffectiveRestartPolicy(); got != tt.wantRestart {
				t.Errorf("EffectiveRestartPolicy()=%q, want %q", got, tt.wantRestart)
			}
		})
	}
}

// TestManifestValidate_PerPlanTierTightening pins M-2 / ADR-138
// §Decision 4 / §Decision 5: each plan enforces its own
// StopGracePeriod / StartupDeadlineS / MaxRetries cap. The same
// manifest value that's accepted on Scale is rejected on Hobby
// and Free. A regression here means the per-plan tiers silently
// widened (or narrowed) — both are customer-trust bugs.
func TestManifestValidate_PerPlanTierTightening(t *testing.T) {
	// 45 s is bigger than Hobby's 30 s cap and Free's 15 s cap,
	// but smaller than Scale's 120 s cap. The expected matrix
	// is the core regression test for per-plan tightening.
	const at45s = 45 * time.Second
	cases := []struct {
		name string
		plan Plan
		ok   bool
	}{
		{"free_rejects_45s_stop_grace", PlanFree, false},
		{"hobby_rejects_45s_stop_grace", PlanHobby, false},
		{"pro_rejects_45s_stop_grace", PlanPro, true}, // Pro cap = 60s
		{"scale_accepts_45s_stop_grace", PlanScale, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := AppManifest{Entrypoint: []string{"x"}, StopGracePeriod: at45s}
			err := m.ValidatePlan(tc.plan)
			if (err == nil) != tc.ok {
				t.Errorf("plan=%q ValidatePlan=%v want ok=%v", tc.plan, err, tc.ok)
			}
		})
	}

	// StartupDeadlineS: table-driven per plan × value. The cap is the
	// plan's startup window (ADR-20261114120000): Free and Hobby 30 s,
	// Pro 60 s, Scale 120 s.
	startupCases := []struct {
		name string
		plan Plan
		val  int
		ok   bool
	}{
		{"free_accepts_30s_startup", PlanFree, 30, true},
		{"free_rejects_31s_startup", PlanFree, 31, false},
		{"hobby_rejects_60s_startup", PlanHobby, 60, false},
		{"pro_accepts_60s_startup", PlanPro, 60, true},
		{"pro_rejects_61s_startup", PlanPro, 61, false},
		{"scale_accepts_120s_startup", PlanScale, 120, true},
		{"scale_rejects_121s_startup", PlanScale, 121, false},
	}
	for _, tc := range startupCases {
		t.Run(tc.name, func(t *testing.T) {
			m := AppManifest{Entrypoint: []string{"x"}, StartupDeadlineS: tc.val}
			err := m.ValidatePlan(tc.plan)
			if (err == nil) != tc.ok {
				t.Errorf("plan=%q StartupDeadlineS=%d ValidatePlan=%v want ok=%v", tc.plan, tc.val, err, tc.ok)
			}
		})
	}

	// MaxRetries per-plan cap: Free=3, Hobby=5, Pro=10, Scale=20.
	retriesCases := []struct {
		name string
		plan Plan
		val  int
		ok   bool
	}{
		{"free_rejects_5_retries", PlanFree, 5, false},
		{"hobby_accepts_5_retries", PlanHobby, 5, true},
		{"pro_rejects_11_retries", PlanPro, 11, false},
		{"scale_accepts_20_retries", PlanScale, 20, true},
	}
	for _, tc := range retriesCases {
		t.Run(tc.name, func(t *testing.T) {
			m := AppManifest{Entrypoint: []string{"x"}, MaxRetries: tc.val}
			err := m.ValidatePlan(tc.plan)
			if (err == nil) != tc.ok {
				t.Errorf("plan=%q MaxRetries=%d ValidatePlan=%v want ok=%v", tc.plan, tc.val, err, tc.ok)
			}
		})
	}
}

// TestManifestValidate_ExecutionModeAllowlist pins the per-mode
// lock (ADR-137 §Decision 3, ADR-069 precedent). Free rejects
// every non-request ExecutionMode; paid plans accept the modes
// their replica cap allows. A regression here means a Free
// customer can smuggle a worker into their fleet.
func TestManifestValidate_ExecutionModeAllowlist(t *testing.T) {
	cases := []struct {
		name string
		plan Plan
		mode string
		ok   bool
	}{
		{"free_accepts_request", PlanFree, ExecutionModeRequest, true},
		{"free_rejects_worker", PlanFree, ExecutionModeWorker, false},
		{"free_rejects_service", PlanFree, ExecutionModeService, false},
		{"free_rejects_job", PlanFree, ExecutionModeJob, false},
		{"hobby_accepts_worker", PlanHobby, ExecutionModeWorker, true},
		{"hobby_accepts_service", PlanHobby, ExecutionModeService, true},
		{"hobby_accepts_job", PlanHobby, ExecutionModeJob, true},
		{"scale_accepts_worker", PlanScale, ExecutionModeWorker, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := AppManifest{Entrypoint: []string{"x"}, ExecutionMode: tc.mode}
			err := m.ValidatePlan(tc.plan)
			if (err == nil) != tc.ok {
				t.Errorf("plan=%q mode=%q ValidatePlan=%v want ok=%v", tc.plan, tc.mode, err, tc.ok)
			}
		})
	}
}

// TestManifestValidate_ServiceReplicasPerPlanCap pins the
// per-plan replica ceiling (ADR-137 §Decision 3). Hobby's
// cap (3) and Pro's cap (5) are the canonical anchors; a
// regression here means a Hobby customer can request more
// replicas than the plan grants.
func TestManifestValidate_ServiceReplicasPerPlanCap(t *testing.T) {
	cases := []struct {
		name        string
		plan        Plan
		desired     int
		maxReplicas int
		ok          bool
	}{
		{"hobby_desired_3_ok", PlanHobby, 3, 3, true}, // Hobby cap=3
		{"hobby_desired_4_over", PlanHobby, 4, 4, false},
		{"pro_desired_5_ok", PlanPro, 5, 5, true}, // Pro cap=5
		{"pro_desired_6_over", PlanPro, 6, 6, false},
		{"scale_desired_20_ok", PlanScale, 20, 20, true}, // Scale cap=20
		{"scale_desired_21_over", PlanScale, 21, 21, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := AppManifest{
				Entrypoint:      []string{"x"},
				ExecutionMode:   ExecutionModeService,
				ServiceReplicas: &ServiceReplicas{Min: 1, Max: tc.maxReplicas, Desired: tc.desired},
			}
			err := m.ValidatePlan(tc.plan)
			if (err == nil) != tc.ok {
				t.Errorf("plan=%q desired=%d ValidatePlan=%v want ok=%v", tc.plan, tc.desired, err, tc.ok)
			}
		})
	}
}

// TestLimits_M2DefaultsPerPlan locks the per-plan numbers in
// pkg/api/limits.go. A regression here is a financial-model
// divergence (§17 G-FinancialDoc-Drift): the limits table and
// docs/financial/M2_EXECUTION_MODE_ADDENDUM.md must agree.
func TestLimits_M2DefaultsPerPlan(t *testing.T) {
	cases := []struct {
		plan        Plan
		wantGrace   int
		wantStartup int
		wantRetries int
		wantWorker  int
		wantService int
		wantJob     int
	}{
		{PlanFree, 15, 15, 3, 0, 0, 0},
		{PlanHobby, 30, 30, 5, 1, 3, 300},
		// Startup deadlines stop at the 30 s cold-boot window (ADR-138
		// amendment, Hunt 12 H12-10).
		{PlanPro, 60, 30, 10, 3, 5, 1800},
		{PlanScale, 120, 30, 20, 10, 20, 3600},
	}
	for _, tc := range cases {
		t.Run(string(tc.plan), func(t *testing.T) {
			l, ok := LimitsFor(tc.plan)
			if !ok {
				t.Fatalf("LimitsFor(%q) not found", tc.plan)
			}
			if l.DefaultStopGracePeriodS != tc.wantGrace {
				t.Errorf("DefaultStopGracePeriodS = %d, want %d", l.DefaultStopGracePeriodS, tc.wantGrace)
			}
			if l.DefaultStartupDeadlineS != tc.wantStartup {
				t.Errorf("DefaultStartupDeadlineS = %d, want %d", l.DefaultStartupDeadlineS, tc.wantStartup)
			}
			if l.DefaultMaxRetries != tc.wantRetries {
				t.Errorf("DefaultMaxRetries = %d, want %d", l.DefaultMaxRetries, tc.wantRetries)
			}
			if l.WorkerReplicasMax != tc.wantWorker {
				t.Errorf("WorkerReplicasMax = %d, want %d", l.WorkerReplicasMax, tc.wantWorker)
			}
			if l.ServiceReplicasMax != tc.wantService {
				t.Errorf("ServiceReplicasMax = %d, want %d", l.ServiceReplicasMax, tc.wantService)
			}
			if l.JobMaxRuntimeS != tc.wantJob {
				t.Errorf("JobMaxRuntimeS = %d, want %d", l.JobMaxRuntimeS, tc.wantJob)
			}
		})
	}
}

func TestPreAuthRouteLimitValidation(t *testing.T) {
	base := PreAuthRateLimitConfig{
		Mode: PreAuthRateLimitEnforce, RequestsPerSecond: 5, Burst: 20,
		Routes: []PreAuthRouteLimit{{Method: "POST", Path: "/login", RequestsPerSecond: 2, Burst: 4}},
	}
	if err := base.Validate(PlanFree); err != nil {
		t.Fatalf("valid route limit: %v", err)
	}
	central := base
	central.Routes = []PreAuthRouteLimit{{Method: "POST", Path: "/login", RequestsPerSecond: 2, Burst: 4, Coordination: PreAuthCoordinationCentral}}
	if err := central.Validate(PlanFree); err != nil {
		t.Fatalf("valid central route limit: %v", err)
	}
	cases := []struct {
		name  string
		route PreAuthRouteLimit
	}{
		{"relative_path", PreAuthRouteLimit{Method: "POST", Path: "login", RequestsPerSecond: 2, Burst: 4}},
		{"dot_segment", PreAuthRouteLimit{Method: "POST", Path: "/a/../login", RequestsPerSecond: 2, Burst: 4}},
		{"encoded_path", PreAuthRouteLimit{Method: "POST", Path: "/%6cogin", RequestsPerSecond: 2, Burst: 4}},
		{"query", PreAuthRouteLimit{Method: "POST", Path: "/login?next=x", RequestsPerSecond: 2, Burst: 4}},
		{"unsupported_method", PreAuthRouteLimit{Method: "TRACE", Path: "/login", RequestsPerSecond: 2, Burst: 4}},
		{"rate_above_base", PreAuthRouteLimit{Method: "POST", Path: "/login", RequestsPerSecond: 6, Burst: 4}},
		{"burst_above_base", PreAuthRouteLimit{Method: "POST", Path: "/login", RequestsPerSecond: 2, Burst: 21}},
		{"invalid_coordination", PreAuthRouteLimit{Method: "POST", Path: "/login", RequestsPerSecond: 2, Burst: 4, Coordination: "fleet"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config := base
			config.Routes = []PreAuthRouteLimit{tc.route}
			if err := config.Validate(PlanFree); err == nil {
				t.Fatal("invalid route limit accepted")
			}
		})
	}
	duplicate := base
	duplicate.Routes = append(append([]PreAuthRouteLimit{}, base.Routes...), base.Routes[0])
	if err := duplicate.Validate(PlanFree); err == nil {
		t.Fatal("duplicate method/path accepted")
	}
	off := duplicate
	off.Mode = PreAuthRateLimitOff
	if err := off.Validate(PlanFree); err != nil {
		t.Fatalf("turning off a policy with saved overrides: %v", err)
	}
}

func TestPreAuthFailedResponseLimitValidation(t *testing.T) {
	base := PreAuthRateLimitConfig{
		Mode: PreAuthRateLimitObserve, RequestsPerSecond: 5, Burst: 20,
		Routes: []PreAuthRouteLimit{{
			Method: "POST", Path: "/login", RequestsPerSecond: 2, Burst: 4,
			FailedResponses: &PreAuthFailedResponseLimit{FailuresPerMinute: 5, Burst: 2},
		}},
	}
	if err := base.Validate(PlanFree); err != nil {
		t.Fatalf("default 401/403 statuses should be valid: %v", err)
	}
	valid := base
	valid.Routes = append([]PreAuthRouteLimit(nil), base.Routes...)
	valid.Routes[0].FailedResponses = &PreAuthFailedResponseLimit{FailuresPerMinute: 5, Burst: 2, Statuses: []int{400, 422}}
	if err := valid.Validate(PlanFree); err != nil {
		t.Fatalf("explicit application failure statuses should be valid: %v", err)
	}
	valid.Routes[0].FailedResponses.Coordination = PreAuthCoordinationCentral
	if err := valid.Validate(PlanFree); err != nil {
		t.Fatalf("central failed-response coordination should be valid: %v", err)
	}
	cases := []struct {
		name   string
		failed PreAuthFailedResponseLimit
	}{
		{"zero_rate", PreAuthFailedResponseLimit{Burst: 2}},
		{"rate_above_route", PreAuthFailedResponseLimit{FailuresPerMinute: 121, Burst: 2}},
		{"burst_above_route", PreAuthFailedResponseLimit{FailuresPerMinute: 5, Burst: 5}},
		{"rate_limit_status", PreAuthFailedResponseLimit{FailuresPerMinute: 5, Burst: 2, Statuses: []int{429}}},
		{"server_error_status", PreAuthFailedResponseLimit{FailuresPerMinute: 5, Burst: 2, Statuses: []int{500}}},
		{"duplicate_status", PreAuthFailedResponseLimit{FailuresPerMinute: 5, Burst: 2, Statuses: []int{401, 401}}},
		{"too_many_statuses", PreAuthFailedResponseLimit{FailuresPerMinute: 5, Burst: 2, Statuses: []int{400, 401, 403, 404, 422}}},
		{"invalid_coordination", PreAuthFailedResponseLimit{FailuresPerMinute: 5, Burst: 2, Coordination: "global"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config := base
			config.Routes = append([]PreAuthRouteLimit(nil), base.Routes...)
			config.Routes[0].FailedResponses = &tc.failed
			if err := config.Validate(PlanFree); err == nil {
				t.Fatal("invalid failure response budget accepted")
			}
		})
	}
}

func TestPreAuthTargetObservationValidation(t *testing.T) {
	config := PreAuthRateLimitConfig{Mode: PreAuthRateLimitObserve, RequestsPerSecond: 5, Burst: 20,
		Routes: []PreAuthRouteLimit{{Method: "POST", Path: "/login", RequestsPerSecond: 2, Burst: 4,
			Coordination: PreAuthCoordinationCentral, ObserveTargets: true,
			FailedResponses: &PreAuthFailedResponseLimit{FailuresPerMinute: 5, Burst: 2}}}}
	if err := config.Validate(PlanFree); err != nil {
		t.Fatalf("valid target observation: %v", err)
	}
	for _, change := range []func(*PreAuthRouteLimit){
		func(r *PreAuthRouteLimit) { r.Method = "GET" },
		func(r *PreAuthRouteLimit) { r.Coordination = PreAuthCoordinationLocal },
		func(r *PreAuthRouteLimit) { r.FailedResponses = nil },
	} {
		invalid := config
		invalid.Routes = append([]PreAuthRouteLimit(nil), config.Routes...)
		change(&invalid.Routes[0])
		if err := invalid.Validate(PlanFree); err == nil {
			t.Fatal("invalid target observation accepted")
		}
	}
}

func TestSuggestPreAuthEnforcement(t *testing.T) {
	quiet := []PreAuthPolicyObservation{{Kind: "app", WouldBlock: 3, Result4xx: 3}}
	succeeded := []PreAuthPolicyObservation{
		{Kind: "app", WouldBlock: 2, Result4xx: 2},
		{Kind: "route", WouldBlock: 5, Result2xx: 4, Result3xx: 1},
		{Kind: "failures", WouldBlock: 9, Result2xx: 9}, // not a decision policy
	}
	for _, tc := range []struct {
		name, rng, status string
		requests          int64
		policies          []PreAuthPolicyObservation
		wouldBlock, ok    int64
	}{
		{name: "short range", rng: "1h", requests: 1e6, policies: quiet, status: PreAuthSuggestionInsufficientData, wouldBlock: 3},
		{name: "too little traffic", rng: "24h", requests: PreAuthSuggestionMinRequests - 1, policies: quiet, status: PreAuthSuggestionInsufficientData, wouldBlock: 3},
		{name: "only failing requests would block", rng: "24h", requests: PreAuthSuggestionMinRequests, policies: quiet, status: PreAuthSuggestionReady, wouldBlock: 3},
		{name: "nothing would block", rng: "7d", requests: 5000, status: PreAuthSuggestionReady},
		{name: "successful requests would block", rng: "15d", requests: 5000, policies: succeeded, status: PreAuthSuggestionReview, wouldBlock: 7, ok: 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := SuggestPreAuthEnforcement(tc.rng, tc.requests, tc.policies)
			if got.Status != tc.status || got.Requests != tc.requests || got.WouldBlock != tc.wouldBlock ||
				got.WouldBlockSucceeded != tc.ok || got.Reason == "" {
				t.Fatalf("suggestion = %+v, want status %s would_block %d succeeded %d", got, tc.status, tc.wouldBlock, tc.ok)
			}
		})
	}
}

func TestDefaultPreAuthRateLimitObservesWithinEveryPlan(t *testing.T) {
	for _, plan := range []Plan{PlanFree, PlanHobby, PlanPro, PlanScale} {
		config := DefaultPreAuthRateLimit(plan)
		limits, _ := LimitsFor(plan)
		if config == nil || config.Mode != PreAuthRateLimitObserve || len(config.Routes) != 0 {
			t.Fatalf("%s default = %+v, want observe-only app-wide guard", plan, config)
		}
		if config.RequestsPerSecond != min(PreAuthDefaultRequestsPerSecond, limits.RateLimitRPS) ||
			config.Burst != min(PreAuthDefaultBurst, limits.RateLimitBurst) {
			t.Fatalf("%s default = %+v, want plan-clamped defaults", plan, config)
		}
		if err := config.Validate(plan); err != nil {
			t.Fatalf("%s default does not validate: %v", plan, err)
		}
	}
	if DefaultPreAuthRateLimit(Plan("unknown")) != nil {
		t.Fatal("unknown plan received a default guard")
	}
}
