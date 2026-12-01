package reposcan

import (
	"fmt"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/onebox-faas/faas/pkg/api"
)

// TestDetectCompose_ExtractsServices covers the canonical
// 5-service fixture: api + worker + web (build: contexts) plus
// db + cache (image: that hit the denylist).
func TestDetectCompose_ExtractsServices(t *testing.T) {
	t.Parallel()
	body := `version: "3.9"
services:
  api:
    build:
      context: ./services/api
      dockerfile: Dockerfile.api
    command: ["bundle", "exec", "rails", "s"]
    ports:
      - "8080:80"
    environment:
      RAILS_ENV: production
      DATABASE_URL: postgres://x
  worker:
    build: ./services/worker
    command: bundle exec sidekiq
    environment:
      - REDIS_URL
      - LOG_LEVEL
  web:
    build: ./apps/web
    environment:
      KEY: v
  db:
    image: postgres:15-alpine
  cache:
    image: redis:7
`
	fsys := fstest.MapFS{
		"compose.yaml":                &fstest.MapFile{Data: []byte(body)},
		"services/api/Dockerfile.api": &fstest.MapFile{Data: []byte("FROM scratch\n")},
	}
	seeds, managed, warnings, err := detectCompose(fsys)
	if err != nil {
		t.Fatalf("detectCompose: %v", err)
	}
	if got := names(seeds); !equalSet(got, []string{"api", "worker", "web"}) {
		t.Errorf("seed names = %v, want {api,worker,web}", got)
	}
	if got := sortManagedNames(managed); !equalSet(got, []string{"db", "cache"}) {
		t.Errorf("managed names = %v, want {db,cache}", got)
	}

	// Per-service assertions.
	for _, s := range seeds {
		switch s.name {
		case "api":
			if s.dockerfile != "Dockerfile.api" {
				t.Errorf("api dockerfile = %q, want Dockerfile.api", s.dockerfile)
			}
			if s.rootDir != "services/api" {
				t.Errorf("api rootDir = %q, want services/api", s.rootDir)
			}
			if len(s.command) != 4 || s.command[0] != "bundle" {
				t.Errorf("api command = %v, want [bundle exec rails s]", s.command)
			}
			if s.commandShell {
				t.Error("api sequence command marked as shell form")
			}
			// The container side of "8080:80" is the port the service
			// listens on (ADR-20261103112845).
			if len(s.ports) != 1 || s.ports[0] != 80 {
				t.Errorf("api ports = %v, want [80]", s.ports)
			}
			if !equalSet(s.envKeys, []string{"RAILS_ENV", "DATABASE_URL"}) {
				t.Errorf("api envKeys = %v, want {RAILS_ENV,DATABASE_URL}", s.envKeys)
			}
		case "worker":
			if s.rootDir != "services/worker" {
				t.Errorf("worker rootDir = %q", s.rootDir)
			}
			if !equalSet(s.envKeys, []string{"REDIS_URL", "LOG_LEVEL"}) {
				t.Errorf("worker envKeys = %v", s.envKeys)
			}
			if !s.commandShell {
				t.Error("worker string command lost shell-form semantics")
			}
		case "web":
			if s.rootDir != "apps/web" {
				t.Errorf("web rootDir = %q", s.rootDir)
			}
		}
	}
	for _, m := range managed {
		switch m.Name {
		case "db":
			if m.Kind != "postgres" {
				t.Errorf("db Kind = %q", m.Kind)
			}
			if m.EnvHint != "DATABASE_URL" {
				t.Errorf("db EnvHint = %q", m.EnvHint)
			}
		case "cache":
			if m.Kind != "redis" {
				t.Errorf("cache Kind = %q", m.Kind)
			}
			if m.EnvHint != "REDIS_URL" {
				t.Errorf("cache EnvHint = %q", m.EnvHint)
			}
		}
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %v, want none (all denylisted images)", warnings)
	}
}

func TestDetectCompose_AllowedServiceCallers(t *testing.T) {
	fsys := fstest.MapFS{
		"compose.yaml": &fstest.MapFile{Data: []byte(`services:
  billing:
    build: ./billing
    x-gregale-allow-callers: [Frontend, frontend, worker]
    x-gregale-allow-call-scopes:
      frontend:
        methods: [get, POST]
        path_prefixes: [/v1/orders/, /health]
  closed:
    build: ./closed
    x-gregale-allow-callers: []
  legacy:
    build: ./legacy
`)},
	}
	seeds, _, _, err := detectCompose(fsys)
	if err != nil {
		t.Fatal(err)
	}
	workloads := mergeByKey(seeds)
	if len(workloads) != 3 {
		t.Fatalf("merged workload count = %d, want 3", len(workloads))
	}
	for _, seed := range seeds {
		switch seed.name {
		case "billing":
			if seed.allowedServiceCallers == nil || strings.Join(*seed.allowedServiceCallers, ",") != "frontend,worker" {
				t.Fatalf("billing allowlist = %v", seed.allowedServiceCallers)
			}
			if seed.allowedServiceCallScopes == nil {
				t.Fatal("billing caller scopes are missing")
			}
			scope := (*seed.allowedServiceCallScopes)["frontend"]
			if strings.Join(scope.Methods, ",") != "GET,POST" || strings.Join(scope.PathPrefixes, ",") != "/health,/v1/orders" {
				t.Fatalf("billing caller scope = %#v", scope)
			}
		case "closed":
			if seed.allowedServiceCallers == nil || len(*seed.allowedServiceCallers) != 0 {
				t.Fatalf("closed allowlist = %v", seed.allowedServiceCallers)
			}
		case "legacy":
			if seed.allowedServiceCallers != nil {
				t.Fatalf("legacy allowlist = %v", seed.allowedServiceCallers)
			}
		}
	}
	for _, workload := range workloads {
		if workload.Name == "billing" && (workload.AllowedServiceCallers == nil || strings.Join(*workload.AllowedServiceCallers, ",") != "frontend,worker") {
			t.Fatalf("merged billing allowlist = %v", workload.AllowedServiceCallers)
		}
		if workload.Name == "billing" && (workload.AllowedServiceCallScopes == nil || (*workload.AllowedServiceCallScopes)["frontend"].Methods[0] != "GET") {
			t.Fatalf("merged billing scopes = %#v", workload.AllowedServiceCallScopes)
		}
	}
}

func TestDetectCompose_RejectsInvalidAllowedServiceCaller(t *testing.T) {
	fsys := fstest.MapFS{"compose.yaml": &fstest.MapFile{Data: []byte(`services:
  billing:
    build: ./billing
    x-gregale-allow-callers: ["../other"]
`)}}
	_, _, _, err := detectCompose(fsys)
	if err == nil || !strings.Contains(err.Error(), "x-gregale-allow-callers") {
		t.Fatalf("invalid caller error = %v", err)
	}
}

func TestNormalizeAllowedServiceCallersBoundsList(t *testing.T) {
	names := make([]string, api.AllowedServiceCallersMax+1)
	for i := range names {
		names[i] = fmt.Sprintf("caller-%d", i)
	}
	if _, err := normalizeAllowedServiceCallers(&names); err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("over-limit list error = %v", err)
	}
}

func TestDetectComposeRejectsInvalidAllowedServiceCallScope(t *testing.T) {
	fsys := fstest.MapFS{"compose.yaml": &fstest.MapFile{Data: []byte(`services:
  billing:
    build: ./billing
    x-gregale-allow-call-scopes:
      frontend:
        methods: [GET]
        path_prefixes: [/v1/../admin]
`)}}
	_, _, _, err := detectCompose(fsys)
	if err == nil || !strings.Contains(err.Error(), "x-gregale-allow-call-scopes") {
		t.Fatalf("invalid service caller scope error = %v", err)
	}
}

// adr: 678
func TestDetectCompose_PrebuiltWithoutBuild(t *testing.T) {
	t.Parallel()
	body := `services:
  web:
    image: nginx:1.25
`
	fsys := fstest.MapFS{
		"compose.yaml": &fstest.MapFile{Data: []byte(body)},
	}
	seeds, managed, warnings, err := detectCompose(fsys)
	if err != nil {
		t.Fatalf("detectCompose: %v", err)
	}
	if len(seeds) != 1 || seeds[0].image != "docker.io/library/nginx:1.25" {
		t.Fatalf("seeds = %+v, want normalized nginx image workload", seeds)
	}
	if len(managed) != 0 {
		t.Errorf("managed = %v, want none", sortManagedNames(managed))
	}
	if len(warnings) != 0 {
		t.Fatalf("warnings = %v, want none", warnings)
	}
}

func TestScanComposeMixedImageWorkloads(t *testing.T) {
	fsys := fstest.MapFS{
		"compose.yaml": {Data: []byte(`services:
  gateway:
    image: "nginx:${VERSION}"
    command: ["nginx", "-g", "daemon off;"]
    ports: ["8080:80"]
    expose: ["9090"]
    environment: {TOKEN: "not-for-the-plan"}
    depends_on: [worker, database]
    x-gregale-service-policy: declared
    x-gregale-service-transport: https
    x-gregale-preview-calls: deny
    x-gregale-allow-callers: [frontend]
    x-gregale-platform-tenant-required: true
  worker:
    image: ghcr.io/example/worker:v1
    command: "exec /app/worker --queue jobs"
  frontend:
    build: ./frontend
    image: example/frontend:output-tag
  database:
    image: postgres:17
`)},
		".env":                {Data: []byte("VERSION=1.27\n")},
		"frontend/Dockerfile": {Data: []byte("FROM scratch\n")},
	}
	result, err := Scan(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Workloads) != 3 || len(result.Managed) != 1 || result.Managed[0].Name != "database" {
		t.Fatalf("result = %+v", result)
	}
	byName := map[string]Workload{}
	for _, w := range result.Workloads {
		byName[w.Name] = w
	}
	w := byName["gateway"]
	if w.Image != "docker.io/library/nginx:1.27" || w.Class != ClassHTTP || w.RootDir != "" ||
		strings.Join(w.EnvKeys, ",") != "TOKEN" || strings.Join(w.DependsOn, ",") != "database,worker" ||
		len(w.Ports) != 1 || w.Ports[0] != 80 || len(w.InternalPorts) != 1 || w.InternalPorts[0].Port != 9090 ||
		w.ServiceBindingPolicy != "declared" || w.ServiceBindingTransport != "https" || w.PreviewServiceCallsPolicy != "deny" ||
		w.AllowedServiceCallers == nil || w.PlatformTenantRequired == nil || !*w.PlatformTenantRequired {
		t.Fatalf("gateway configuration = %+v", w)
	}
	if byName["worker"].Class != ClassWorker || !byName["worker"].CommandShell || byName["worker"].Image == "" {
		t.Fatalf("worker = %+v", byName["worker"])
	}
	// ADR-20261022131852: only a published service is public.
	if w.Unpublished || !byName["worker"].Unpublished || !byName["frontend"].Unpublished {
		t.Fatalf("unpublished = gateway %t, worker %t, frontend %t", w.Unpublished, byName["worker"].Unpublished, byName["frontend"].Unpublished)
	}
	if PlanWorkload(w).Visibility != "" || PlanWorkload(byName["frontend"]).Visibility != api.AppVisibilityInternal {
		t.Fatalf("plan visibility = %q, %q", PlanWorkload(w).Visibility, PlanWorkload(byName["frontend"]).Visibility)
	}
	if byName["frontend"].Image != "" || byName["frontend"].RootDir != "frontend" {
		t.Fatalf("build+image must build from source: %+v", byName["frontend"])
	}
	if order, err := DependencyOrder(result.Workloads, result.Managed); err != nil || strings.Join(order, ",") != "frontend,worker,gateway" {
		t.Fatalf("dependency order = %v, %v", order, err)
	}
}

func TestDetectComposeRejectsInvalidImageReference(t *testing.T) {
	for _, ref := range []string{"https://example.com/app:v1", "example.com/app:bad tag", "example.com/app@sha256:short", "example.com/app?token=secret", "nginx:", "example.com/a/../app:v1"} {
		t.Run(ref, func(t *testing.T) {
			fsys := fstest.MapFS{"compose.yaml": {Data: []byte(fmt.Sprintf("services:\n  gateway:\n    image: %q\n", ref))}}
			if _, _, _, err := detectCompose(fsys); err == nil || !strings.Contains(err.Error(), "invalid image reference") {
				t.Fatalf("error = %v", err)
			}
		})
	}
}

func TestParseImagePortsUsesContainerTargets(t *testing.T) {
	for _, tc := range []struct {
		name  string
		ports []any
		want  string
	}{
		{"short", []any{"8080:80"}, "[80]"},
		{"host address", []any{"127.0.0.1:8080:80/tcp"}, "[80]"},
		{"long", []any{map[string]any{"target": 3000, "published": 8080}}, "[3000]"},
		{"first declaration", []any{"9090:9000", "8080:80", "80"}, "[9000 80]"},
		{"unsupported and invalid", []any{"53/udp", "8000-8010", "0", "65536", map[string]any{"target": 53, "protocol": "udp"}}, "[]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := fmt.Sprint(parseImagePorts(tc.ports)); got != tc.want {
				t.Fatalf("container targets = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestDetectCompose_ExtractsDependsOn(t *testing.T) {
	t.Parallel()
	body := `services:
  api:
    build: ./api
    depends_on:
      db:
        condition: service_healthy
      cache: {}
  worker:
    build: ./worker
    depends_on: [db, api, db]
  db:
    build: ./db
`
	seeds, _, _, err := detectCompose(fstest.MapFS{
		"compose.yaml": &fstest.MapFile{Data: []byte(body)},
	})
	if err != nil {
		t.Fatalf("detectCompose: %v", err)
	}
	got := make(map[string][]string, len(seeds))
	for _, seed := range seeds {
		got[seed.name] = seed.dependsOn
	}
	if !equalSet(got["api"], []string{"cache", "db"}) {
		t.Fatalf("api depends_on = %v", got["api"])
	}
	if !equalSet(got["worker"], []string{"api", "db"}) {
		t.Fatalf("worker depends_on = %v", got["worker"])
	}
}

func TestDetectCompose_ExtractsServiceBindingPolicy(t *testing.T) {
	t.Parallel()
	body := `services:
  api:
    build: ./api
    depends_on: [billing]
    x-gregale-service-policy: DECLARED
    x-gregale-service-transport: HTTPS
  billing:
    build: ./billing
    x-gregale-preview-calls: DENY
`
	seeds, _, _, err := detectCompose(fstest.MapFS{
		"compose.yaml": &fstest.MapFile{Data: []byte(body)},
	})
	if err != nil {
		t.Fatalf("detectCompose: %v", err)
	}
	policies := make(map[string]ServiceBindingPolicy, len(seeds))
	transports := make(map[string]ServiceBindingTransport, len(seeds))
	for _, seed := range seeds {
		policies[seed.name] = seed.serviceBindingPolicy
		transports[seed.name] = seed.serviceBindingTransport
	}
	if policies["api"] != ServiceBindingPolicyDeclared {
		t.Fatalf("api policy = %q, want declared", policies["api"])
	}
	if policies["billing"] != "" {
		t.Fatalf("billing policy = %q, want empty account default", policies["billing"])
	}
	if transports["api"] != ServiceBindingTransportHTTPS || transports["billing"] != "" {
		t.Fatalf("service transports = %#v, want api=https and billing unset", transports)
	}
	for _, seed := range seeds {
		if seed.name == "billing" && seed.previewServiceCallsPolicy != PreviewServiceCallsDeny {
			t.Fatalf("billing preview policy = %q, want deny", seed.previewServiceCallsPolicy)
		}
	}
}

func TestDetectCompose_ServiceReliabilityFollowsDeclaredDependency(t *testing.T) {
	t.Parallel()
	body := `services:
  api:
    build: ./api
    depends_on: [billing]
    x-gregale-service-reliability:
      billing:
        timeout_ms: 1500
        max_attempts: 1
  billing:
    build: ./billing
`
	seeds, _, _, err := detectCompose(fstest.MapFS{"compose.yaml": &fstest.MapFile{Data: []byte(body)}})
	if err != nil {
		t.Fatalf("detectCompose: %v", err)
	}
	for _, seed := range seeds {
		if seed.name == "api" {
			got := seed.serviceReliability["billing"]
			if got.TimeoutMS != 1500 || got.MaxAttempts != 1 {
				t.Fatalf("api reliability = %+v", got)
			}
			return
		}
	}
	t.Fatal("api workload missing")
}

func TestDetectCompose_RejectsReliabilityForUndeclaredDependency(t *testing.T) {
	t.Parallel()
	body := `services:
  api:
    build: ./api
    depends_on: [billing]
    x-gregale-service-reliability:
      database:
        timeout_ms: 1500
`
	_, _, _, err := detectCompose(fstest.MapFS{"compose.yaml": &fstest.MapFile{Data: []byte(body)}})
	if err == nil || !strings.Contains(err.Error(), "must name a declared service binding") {
		t.Fatalf("detectCompose error = %v, want undeclared target rejection", err)
	}
}

func TestDetectCompose_RejectsUnknownServiceBindingTransport(t *testing.T) {
	t.Parallel()
	_, _, _, err := detectCompose(fstest.MapFS{
		"compose.yaml": &fstest.MapFile{Data: []byte(`services:
  api:
    build: ./api
    x-gregale-service-transport: opportunistic
`)},
	})
	if err == nil || !strings.Contains(err.Error(), "x-gregale-service-transport must be http or https") {
		t.Fatalf("detectCompose error = %v, want closed transport validation", err)
	}
}

func TestDetectCompose_RejectsUnknownServiceBindingPolicy(t *testing.T) {
	t.Parallel()
	_, _, _, err := detectCompose(fstest.MapFS{
		"compose.yaml": &fstest.MapFile{Data: []byte(`services:
  api:
    build: ./api
    x-gregale-service-policy: permissive
`)},
	})
	if err == nil || !strings.Contains(err.Error(), "must be project, declared or account") {
		t.Fatalf("detectCompose error = %v, want closed policy validation", err)
	}
}

func TestScanCompose_TopLevelServicePolicyIsTheProjectDefault(t *testing.T) {
	t.Parallel()
	result, err := Scan(fstest.MapFS{
		"compose.yaml": &fstest.MapFile{Data: []byte(`x-gregale-service-policy: ${POLICY:-project}
services:
  api:
    build: ./api
  web:
    build: ./web
    x-gregale-service-policy: declared
  db:
    image: postgres:17
`)},
		"api/Dockerfile": &fstest.MapFile{Data: []byte("FROM scratch\n")},
		"web/Dockerfile": &fstest.MapFile{Data: []byte("FROM scratch\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	policies := map[string]ServiceBindingPolicy{}
	for _, w := range result.Workloads {
		policies[w.Name] = w.ServiceBindingPolicy
	}
	if policies["api"] != ServiceBindingPolicyProject || policies["web"] != ServiceBindingPolicyDeclared || len(policies) != 2 {
		t.Fatalf("policies = %v, want api project (top level) and web declared (its own)", policies)
	}

	_, err = Scan(fstest.MapFS{
		"compose.yaml":   &fstest.MapFile{Data: []byte("x-gregale-service-policy: open\nservices:\n  api:\n    build: ./api\n")},
		"api/Dockerfile": &fstest.MapFile{Data: []byte("FROM scratch\n")},
	})
	if err == nil || !strings.Contains(err.Error(), "must be project, declared or account") {
		t.Fatalf("Scan error = %v, want closed validation of the top-level policy", err)
	}
}

func TestScanCompose_AcceptsProjectServiceBindingPolicy(t *testing.T) {
	t.Parallel()
	result, err := Scan(fstest.MapFS{
		"compose.yaml": &fstest.MapFile{Data: []byte(`services:
  api:
    build: ./api
    x-gregale-service-policy: Project
`)},
		"api/Dockerfile": &fstest.MapFile{Data: []byte("FROM scratch\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Workloads) != 1 || result.Workloads[0].ServiceBindingPolicy != ServiceBindingPolicyProject {
		t.Fatalf("workloads = %+v, want the project policy", result.Workloads)
	}
}

func TestDetectCompose_RejectsUnknownPreviewServiceCallsPolicy(t *testing.T) {
	t.Parallel()
	_, _, _, err := detectCompose(fstest.MapFS{
		"compose.yaml": &fstest.MapFile{Data: []byte(`services:
  billing:
    build: ./billing
    x-gregale-preview-calls: maybe
`)},
	})
	if err == nil || !strings.Contains(err.Error(), "must be allow or deny") {
		t.Fatalf("detectCompose error = %v, want closed policy validation", err)
	}
}

// TestDetectCompose_PrefersComposeYAML confirms the file-pick order:
// compose.yaml > compose.yml > docker-compose.yml > docker-compose.yaml.
func TestDetectCompose_PrefersComposeYAML(t *testing.T) {
	t.Parallel()
	fsys := fstest.MapFS{
		"compose.yaml": &fstest.MapFile{Data: []byte(`services:
  a:
    build: .
`)},
		"docker-compose.yml": &fstest.MapFile{Data: []byte(`services:
  b:
    build: .
`)},
	}
	seeds, _, _, err := detectCompose(fsys)
	if err != nil {
		t.Fatalf("detectCompose: %v", err)
	}
	if len(seeds) != 1 || seeds[0].name != "a" {
		t.Errorf("seeds = %v, want [{a …}] (compose.yaml wins over docker-compose.yml)", names(seeds))
	}
}

// TestDetectCompose_AbsentFile — quiet skip when no compose file is
// in the tarball. This is the common case (a tarball with only a
// Dockerfile; the Tier-4 root-floor fires later).
func TestDetectCompose_AbsentFile(t *testing.T) {
	t.Parallel()
	fsys := fstest.MapFS{
		"Dockerfile": &fstest.MapFile{Data: []byte("FROM scratch")},
	}
	seeds, managed, warnings, err := detectCompose(fsys)
	if err != nil {
		t.Fatalf("detectCompose: %v", err)
	}
	if len(seeds) != 0 || len(managed) != 0 || len(warnings) != 0 {
		t.Errorf("detectCompose = (%v, %v, %v), all want empty",
			names(seeds), sortManagedNames(managed), warnings)
	}
}

// TestDetectCompose_InvalidYAMLFailsClosed — an authoritative manifest must
// never be replaced by a root-floor workload.
func TestDetectCompose_InvalidYAMLFailsClosed(t *testing.T) {
	t.Parallel()
	fsys := fstest.MapFS{
		"compose.yaml": &fstest.MapFile{Data: []byte("services:\n  api: {build: .")},
	}
	seeds, _, warnings, err := detectCompose(fsys)
	if len(seeds) != 0 {
		t.Errorf("seeds = %v, want empty (broken compose)", names(seeds))
	}
	if len(warnings) != 0 || err == nil || !strings.Contains(err.Error(), "parse compose.yaml") {
		t.Errorf("warnings=%v err=%v, want a compose parse error", warnings, err)
	}
}

// TestDetectCompose_BuildContextDotPrefixStripped — a build.context
// of "./services/api" normalizes to "services/api" so the merge
// key (RootDir, Name) compares equal to a workspace-detected
// "services/api" path.
func TestDetectCompose_BuildContextDotPrefixStripped(t *testing.T) {
	t.Parallel()
	fsys := fstest.MapFS{
		"compose.yaml":   &fstest.MapFile{Data: []byte("services:\n  api:\n    build: {context: ./api, dockerfile: Dockerfile}\n")},
		"api/Dockerfile": &fstest.MapFile{Data: []byte("FROM scratch\n")},
	}
	seeds, _, _, err := detectCompose(fsys)
	if err != nil {
		t.Fatalf("detectCompose: %v", err)
	}
	if len(seeds) != 1 || seeds[0].rootDir != "api" {
		t.Errorf("rootDir = %q, want api", seeds[0].rootDir)
	}
}

func TestDetectCompose_InterpolationFromDotEnv(t *testing.T) {
	t.Parallel()
	fsys := fstest.MapFS{
		".env": &fstest.MapFile{Data: []byte("API_CONTEXT=./services/api\nAPI_PORT=9090\nMODE=production\n")},
		"compose.yaml": &fstest.MapFile{Data: []byte(`services:
  api:
    build: ${API_CONTEXT:-./fallback}
    command: ["node", "server.js", "${MODE:+--production}", "$$HOME"]
    ports: ["8080:${API_PORT:-8080}"]
`)},
	}
	seeds, _, _, err := detectCompose(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if len(seeds) != 1 {
		t.Fatalf("seeds = %v, want one", names(seeds))
	}
	got := seeds[0]
	if got.rootDir != "services/api" || len(got.ports) != 1 || got.ports[0] != 9090 {
		t.Fatalf("resolved root/ports = %q/%v, want services/api/[9090]", got.rootDir, got.ports)
	}
	if strings.Join(got.command, "|") != "node|server.js|--production|$HOME" || got.commandShell {
		t.Fatalf("resolved command = %v shell=%v", got.command, got.commandShell)
	}
}

func TestInterpolateComposeString_Operators(t *testing.T) {
	t.Parallel()
	values := map[string]string{"SET": "value", "EMPTY": ""}
	tests := map[string]string{
		"${UNSET:-fallback}":  "fallback",
		"${EMPTY:-fallback}":  "fallback",
		"${UNSET-fallback}":   "fallback",
		"${EMPTY-fallback}":   "",
		"${SET:+alternate}":   "alternate",
		"${EMPTY:+alternate}": "",
		"${SET+alternate}":    "alternate",
		"${EMPTY+alternate}":  "alternate",
		"$$SET":               "$SET",
	}
	for input, want := range tests {
		input, want := input, want
		t.Run(input, func(t *testing.T) {
			got, err := interpolateComposeString(input, values, "compose.yaml", "api", "command")
			if err != nil || got != want {
				t.Fatalf("interpolate = %q, %v; want %q", got, err, want)
			}
		})
	}
	for _, input := range []string{"${UNSET:?do not expose this}", "${UNSET?do not expose this}"} {
		_, err := interpolateComposeString(input, values, "compose.yaml", "api", "build")
		if err == nil || !strings.Contains(err.Error(), "api") || !strings.Contains(err.Error(), "build") ||
			!strings.Contains(err.Error(), "UNSET") || strings.Contains(err.Error(), "do not expose this") {
			t.Fatalf("required-variable error = %v", err)
		}
	}
}

// Gregale replaces a Compose datastore with a managed one and never runs its
// container, so a required variable only that container reads must not fail
// the scan (compose deploy, 2026-12-01). A deployed service still fails.
func TestDetectCompose_SkippedDatastoreIgnoresRequiredVariables(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		compose string
		wantErr bool
	}{
		{"datastore command", `services:
  api:
    build: ./api
  redis:
    image: redis:7-alpine
    command: redis-server --requirepass ${REDIS_PASSWORD:?set REDIS_PASSWORD}
    environment:
      REDIS_PASSWORD: ${REDIS_PASSWORD?}
`, false},
		{"deployed service", `services:
  api:
    build: ./api
    command: node server.js --secret ${API_SECRET:?set API_SECRET}
`, true},
		{"built datastore image", `services:
  redis:
    build: ./redis
    image: redis:7-alpine
    command: redis-server --requirepass ${REDIS_PASSWORD:?set REDIS_PASSWORD}
`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			seeds, managed, _, err := detectCompose(fstest.MapFS{"compose.yaml": &fstest.MapFile{Data: []byte(tc.compose)}})
			if tc.wantErr {
				if err == nil || !strings.Contains(err.Error(), "requires variable") {
					t.Fatalf("err = %v, want a required-variable error", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(seeds) != 1 || len(managed) != 1 || managed[0].Name != "redis" {
				t.Fatalf("seeds = %v, managed = %+v; want api and managed redis", names(seeds), managed)
			}
		})
	}
}

func TestDetectCompose_ProfiledServicesSkipped(t *testing.T) {
	t.Parallel()
	fsys := fstest.MapFS{
		"compose.yaml": &fstest.MapFile{Data: []byte(`services:
  api:
    build: ./api
  debug-console:
    profiles: [debug, tools]
    build: ./debug
`)},
	}
	seeds, _, warnings, err := detectCompose(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if got := names(seeds); !equalSet(got, []string{"api"}) {
		t.Fatalf("seeds = %v, want api", got)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], "debug-console") || !strings.Contains(warnings[0], "debug,tools") {
		t.Fatalf("warnings = %v, want profile skip explanation", warnings)
	}
}

func TestDetectCompose_AutomaticOverrides(t *testing.T) {
	t.Parallel()
	tests := []struct {
		base, override string
	}{
		{base: "compose.yaml", override: "compose.override.yaml"},
		{base: "docker-compose.yml", override: "docker-compose.override.yml"},
	}
	for _, test := range tests {
		test := test
		t.Run(test.base, func(t *testing.T) {
			fsys := fstest.MapFS{
				test.base: &fstest.MapFile{Data: []byte(`services:
  api:
    build:
      context: ./services/api
    command: ["node", "server.js"]
    ports: ["8080:8080"]
    environment:
      BASE: one
`)},
				test.override: &fstest.MapFile{Data: []byte(`services:
  api:
    build:
      dockerfile: Dockerfile.prod
    command: ["node", "server.js", "--production"]
    ports: ["9090:9090"]
    environment:
      EXTRA: two
  worker:
    build: ./services/worker
    command: ["node", "worker.js"]
`)},
				"services/api/Dockerfile.prod": &fstest.MapFile{Data: []byte("FROM scratch\n")},
			}
			seeds, _, _, err := detectCompose(fsys)
			if err != nil {
				t.Fatal(err)
			}
			if got := names(seeds); !equalSet(got, []string{"api", "worker"}) {
				t.Fatalf("seeds = %v", got)
			}
			for _, seed := range seeds {
				if !strings.Contains(seed.source, test.base+" + "+test.override) {
					t.Fatalf("source = %q, want both files", seed.source)
				}
				if seed.name == "api" {
					if seed.rootDir != "services/api" || seed.dockerfile != "Dockerfile.prod" {
						t.Fatalf("api build = %q/%q", seed.rootDir, seed.dockerfile)
					}
					if strings.Join(seed.command, " ") != "node server.js --production" || len(seed.ports) != 2 || seed.ports[0] != 8080 || seed.ports[1] != 9090 ||
						!equalSet(seed.envKeys, []string{"BASE", "EXTRA"}) {
						t.Fatalf("api merged fields = command %v ports %v env %v", seed.command, seed.ports, seed.envKeys)
					}
				}
			}
		})
	}
}

func TestDetectCompose_AutomaticOverrideNullResetsConsumedFields(t *testing.T) {
	t.Parallel()
	fsys := fstest.MapFS{
		"compose.yaml": &fstest.MapFile{Data: []byte(`services:
  api:
    build: ./api
    command: ["node", "server.js"]
    ports: ["8080:8080"]
    environment: ["MODE=production"]
`)},
		"compose.override.yaml": &fstest.MapFile{Data: []byte(`services:
  api:
    command: null
    ports: null
    environment: null
`)},
	}
	seeds, _, _, err := detectCompose(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if len(seeds) != 1 || len(seeds[0].command) != 0 || len(seeds[0].ports) != 0 || len(seeds[0].envKeys) != 0 {
		t.Fatalf("override reset seed = %#v", seeds)
	}
}

func TestDetectCompose_UnsupportedMergeDirectiveFailsClosed(t *testing.T) {
	t.Parallel()
	fsys := fstest.MapFS{
		"compose.yaml":          &fstest.MapFile{Data: []byte("services:\n  api:\n    build: .\n")},
		"compose.override.yaml": &fstest.MapFile{Data: []byte("services:\n  api:\n    ports: !reset []\n")},
	}
	_, _, _, err := detectCompose(fsys)
	if err == nil || !strings.Contains(err.Error(), "!reset") {
		t.Fatalf("error = %v, want unsupported !reset", err)
	}
}

func TestDetectCompose_RootBuildContextRemainsPresent(t *testing.T) {
	t.Parallel()
	for _, build := range []string{".", "{context: .}"} {
		t.Run(build, func(t *testing.T) {
			fsys := fstest.MapFS{
				"compose.yaml": &fstest.MapFile{Data: []byte("services:\n  api:\n    build: " + build + "\n")},
			}
			seeds, _, _, err := detectCompose(fsys)
			if err != nil {
				t.Fatal(err)
			}
			if len(seeds) != 1 || seeds[0].rootDir != "." {
				t.Fatalf("root build seed = %#v, want one workload rooted at .", seeds)
			}
		})
	}
}

func TestDetectCompose_InvalidOrEmptySelectedBuildFailsClosed(t *testing.T) {
	t.Parallel()
	for name, build := range map[string]string{
		"empty interpolation":  "${MISSING}",
		"directory Dockerfile": "{context: ./api, dockerfile: .}",
	} {
		t.Run(name, func(t *testing.T) {
			fsys := fstest.MapFS{
				"compose.yaml": &fstest.MapFile{Data: []byte("services:\n  api:\n    build: " + build + "\n")},
			}
			if _, _, _, err := detectCompose(fsys); err == nil {
				t.Fatal("invalid selected build was accepted")
			}
		})
	}
}

// helpers
func names(seeds []workloadSeed) []string {
	out := make([]string, len(seeds))
	for i, s := range seeds {
		out[i] = s.name
	}
	return out
}

func sortManagedNames(ms []Managed) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.Name
	}
	return out
}

func equalSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	aa := append([]string(nil), a...)
	bb := append([]string(nil), b...)
	sortStrings(aa)
	sortStrings(bb)
	for i := range aa {
		if aa[i] != bb[i] {
			return false
		}
	}
	return true
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j-1] > s[j]; j-- {
			s[j-1], s[j] = s[j], s[j-1]
		}
	}
}
