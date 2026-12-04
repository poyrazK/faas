package frameworkprofile

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"testing/fstest"
)

func TestProfileForFunctionRuntime(t *testing.T) {
	t.Parallel()
	for _, tt := range []struct {
		runtime   string
		framework string
	}{
		{runtime: "node22", framework: "node"},
		{runtime: "node24", framework: "node"},
		{runtime: "python312", framework: "python"},
		{runtime: "python313", framework: "python"},
		{runtime: "go124", framework: "go"},
		{runtime: "go124-alpine", framework: "go"},
		{runtime: "binary", framework: "docker"},
	} {
		t.Run(tt.runtime, func(t *testing.T) {
			profile, ok := ProfileForFunctionRuntime(tt.runtime)
			if !ok || profile.Framework != tt.framework {
				t.Fatalf("ProfileForFunctionRuntime(%q) = (%+v, %t), want framework=%q", tt.runtime, profile, ok, tt.framework)
			}
			if profile.Version != Version || profile.Inferred || profile.StartCommand != "" || profile.Port != 0 || profile.HealthPath != "" {
				t.Fatalf("runtime profile = %+v, want explicit framework-only metadata", profile)
			}
		})
	}
	if profile, ok := ProfileForFunctionRuntime("ruby"); ok || !reflect.DeepEqual(profile, Profile{}) {
		t.Fatalf("unsupported runtime profile = (%+v, %t), want zero profile and false", profile, ok)
	}
}

func TestAnalyzeProfilesCommonAPIs(t *testing.T) {
	tests := []struct {
		name      string
		files     fstest.MapFS
		framework string
		command   string
		port      int
	}{
		{
			name: "express",
			files: fstest.MapFS{
				"package.json": &fstest.MapFile{Data: []byte(`{"dependencies":{"express":"^5"},"scripts":{"start":"node server.js"}}`)},
				"server.js":    &fstest.MapFile{Data: []byte("app.listen(process.env.PORT);\n")},
			},
			framework: "express", command: "npm run start", port: 3000,
		},
		{
			name: "fastapi",
			files: fstest.MapFS{
				"requirements.txt": &fstest.MapFile{Data: []byte("fastapi==0.116.0\nuvicorn\n")},
				"app.py":           &fstest.MapFile{Data: []byte("from fastapi import FastAPI\napp=FastAPI()\n")},
			},
			framework: "fastapi", command: "uvicorn app:app --host 0.0.0.0 --port $PORT", port: 8000,
		},
		{
			name: "gin",
			files: fstest.MapFS{
				"go.mod":  &fstest.MapFile{Data: []byte("module example.com/api\ngo 1.24\nrequire github.com/gin-gonic/gin v1.10.0\n")},
				"main.go": &fstest.MapFile{Data: []byte(`package main\nimport _ "github.com/gin-gonic/gin"\n`)},
			},
			framework: "gin", command: "go run .", port: 8080,
		},
		{
			// Railpack runs the Procfile's web process (Hunt 12 H12-3).
			name: "flask with a Procfile",
			files: fstest.MapFS{
				"requirements.txt": &fstest.MapFile{Data: []byte("flask\ngunicorn\n")},
				"handler.py":       &fstest.MapFile{Data: []byte("from flask import Flask\napp = Flask(__name__)\n")},
				"Procfile":         &fstest.MapFile{Data: []byte("# web server\nworker: python jobs.py\nweb: gunicorn --workers 2 handler:app\n")},
			},
			framework: "flask", command: "gunicorn --workers 2 handler:app", port: 8000,
		},
		{
			name: "Procfile without a web process",
			files: fstest.MapFS{
				"requirements.txt": &fstest.MapFile{Data: []byte("flask\n")},
				"handler.py":       &fstest.MapFile{Data: []byte("from flask import Flask\napp = Flask(__name__)\n")},
				"Procfile":         &fstest.MapFile{Data: []byte("worker: python jobs.py\n")},
			},
			framework: "flask", command: "gunicorn handler:app --bind 0.0.0.0:$PORT", port: 8000,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Analyze(tt.files)
			if err != nil {
				t.Fatal(err)
			}
			if got.Framework != tt.framework || got.StartCommand != tt.command || got.Port != tt.port {
				t.Fatalf("profile = %+v, want framework=%q command=%q port=%d", got, tt.framework, tt.command, tt.port)
			}
			if !got.Inferred {
				t.Fatal("profile should be marked inferred")
			}
		})
	}
}

func TestAnalyzePythonIgnoresFrameworkNamesInRequirementsComments(t *testing.T) {
	tests := []struct {
		name         string
		requirements string
		want         string
	}{
		{"comment only", "# Functions do not pull Flask; the runner invokes the handler.\n", "python"},
		{"commented dependency", "# Flask==3.1\n", "python"},
		{"declared dependency", "Flask==3.1 # production server\n", "flask"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Analyze(fstest.MapFS{
				"requirements.txt": &fstest.MapFile{Data: []byte(tt.requirements)},
				"handler.py":       &fstest.MapFile{Data: []byte("async def handler(event, ctx): return {}\n")},
			})
			if err != nil {
				t.Fatal(err)
			}
			if got.Framework != tt.want {
				t.Fatalf("framework = %q, want %q (profile: %+v)", got.Framework, tt.want, got)
			}
		})
	}
}

func TestAnalyzeDockerfileUsesExposedPortAndDefersCommand(t *testing.T) {
	got, err := Analyze(fstest.MapFS{
		"Dockerfile": &fstest.MapFile{Data: []byte("FROM node:22\nEXPOSE 9000\nCMD [\"node\", \"server.js\"]\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Framework != "oci" || got.Port != 9000 || got.StartCommand != "" {
		t.Fatalf("profile = %+v, want oci/9000/no command", got)
	}
	if len(got.Warnings) != 1 || got.Warnings[0].Code != "container_command_deferred" {
		t.Fatalf("warnings = %+v, want container_command_deferred", got.Warnings)
	}
}

func TestAnalyzeDockerfileWarnsForRawTCPServer(t *testing.T) {
	tests := []struct {
		name       string
		dockerfile string
		want       bool
		mention    string
	}{
		{"redis inherits its port", "FROM redis:7-alpine\nCMD [\"redis-server\"]\n", true, "Upstash"},
		{"registry path and digest", "FROM --platform=linux/amd64 docker.io/library/postgres:16@sha256:abc\n", true, "gregale add postgres --app <app>"},
		{"own EXPOSE of a raw port", "FROM alpine:3.20\nEXPOSE 9092\n", true, "gregale deploy --image"},
		{"stateless TCP server", "FROM rabbitmq:3\n", true, "gregale deploy --image"},
		// apid refuses a datastore build whatever it exposes (2026-11-15 agent eval).
		{"datastore with HTTP sidecar", "FROM redis:7-alpine\nRUN apk add busybox-extras\nEXPOSE 8080\nCMD [\"/start.sh\"]\n", true, "Upstash"},
		{"final stage decides", "FROM redis:7 AS tools\nFROM node:22\nEXPOSE 3000\n", false, ""},
		{"http app", "FROM node:22\nEXPOSE 9000\n", false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Analyze(fstest.MapFS{"Dockerfile": &fstest.MapFile{Data: []byte(tt.dockerfile)}})
			if err != nil {
				t.Fatal(err)
			}
			var found *Warning
			for i := range got.Warnings {
				if got.Warnings[i].Code == "non_http_service" {
					found = &got.Warnings[i]
				}
			}
			if (found != nil) != tt.want {
				t.Fatalf("non_http_service = %v, want %v (warnings %+v)", found != nil, tt.want, got.Warnings)
			}
			// A raw TCP source build readies on TCP accept, so no message
			// predicts app_startup_timeout (ADR-079 amendment 2).
			if found != nil && (!strings.Contains(found.Message, tt.mention) || strings.Contains(found.Message, "app_startup_timeout")) {
				t.Fatalf("message = %q, want %q", found.Message, tt.mention)
			}
			// A datastore is refused as an image too; never suggest it.
			if found != nil && strings.Contains(found.Message, "Gregale does not run datastores") && strings.Contains(found.Message, "deploy --image") {
				t.Fatalf("datastore message suggests an image deploy: %q", found.Message)
			}
		})
	}
}

// Prod hunt r42: a loopback address that is not bound warned on every deploy
// of rest-api-postgres.
func TestLoopbackBindLine(t *testing.T) {
	for body, want := range map[string]bool{
		"app.listen(3000, '127.0.0.1')":                                     true,
		"const HOST = process.env.HOST || 'localhost'":                      true,
		"uvicorn.run(app, host=\"127.0.0.1\")":                              true,
		"server.bind(('localhost', 8080))":                                  true,
		"app.run('127.0.0.1', 8080)":                                        true,
		"uvicorn.run(app, \"127.0.0.1\")":                                   true,
		"web.run_app(app, \"127.0.0.1\")":                                   true,
		"if (![\"127.0.0.1\", \"::1\"].includes(req.socket.remoteAddress))": false,
		"const url = 'http://localhost:5432/db'":                            false,
		"// try it at http://localhost:8080":                                false,
	} {
		if got := loopbackBindLine(body); got != want {
			t.Errorf("loopbackBindLine(%q) = %v, want %v", body, got, want)
		}
	}
}

func TestAnalyzeUnknownAndLoopbackWarning(t *testing.T) {
	got, err := Analyze(fstest.MapFS{
		"server.js": &fstest.MapFile{Data: []byte("app.listen(3000, '127.0.0.1')\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.Framework != "unknown" || got.Inferred {
		t.Fatalf("profile = %+v, want unknown and not inferred", got)
	}
	seen := map[string]bool{}
	for _, warning := range got.Warnings {
		seen[warning.Code] = true
	}
	if !seen["framework_not_detected"] || !seen["loopback_bind_possible"] {
		t.Fatalf("warnings = %+v, want framework_not_detected and loopback_bind_possible", got.Warnings)
	}
}

// A deploy of the plain MCP starter printed four loopback warnings: its tests
// and a server.js that binds 0.0.0.0 on Gregale and 127.0.0.1 elsewhere.
func TestLoopbackWarningSkipsTestsAndChosenBinds(t *testing.T) {
	got := loopbackWarnings(fstest.MapFS{
		"server.js":                  &fstest.MapFile{Data: []byte("const host = onGregale ? '0.0.0.0' : '127.0.0.1'\n")},
		"test/http.test.js":          &fstest.MapFile{Data: []byte("fetch('http://127.0.0.1:1')\n")},
		"src/__tests__/a.js":         &fstest.MapFile{Data: []byte("localhost\n")},
		"main_test.go":               &fstest.MapFile{Data: []byte("localhost\n")},
		"test_server.py":             &fstest.MapFile{Data: []byte("localhost\n")},
		"web/app.spec.ts":            &fstest.MapFile{Data: []byte("localhost\n")},
		"api/listen.js":              &fstest.MapFile{Data: []byte("app.listen(3000, 'localhost')\n")},
		"contest/localhost_check.py": &fstest.MapFile{Data: []byte("bind('127.0.0.1')\n")},
	})
	var sources []string
	for _, warning := range got {
		sources = append(sources, warning.Sources...)
	}
	sort.Strings(sources)
	if want := []string{"api/listen.js", "contest/localhost_check.py"}; !slices.Equal(sources, want) {
		t.Fatalf("loopback warnings on %v, want %v", sources, want)
	}
}

func TestAnalyzeNodeUsesDeclaredPackageManagerAndHealthRoute(t *testing.T) {
	got, err := Analyze(fstest.MapFS{
		"package.json":   &fstest.MapFile{Data: []byte(`{"packageManager":"pnpm@9.12.0","dependencies":{"express":"^5"},"scripts":{"start":"node src/server.js"}}`)},
		"pnpm-lock.yaml": &fstest.MapFile{Data: []byte("lockfileVersion: 9\n")},
		"src/server.js":  &fstest.MapFile{Data: []byte(`app.get("/readyz", (_req, res) => res.send("ok")); app.listen(process.env.PORT);`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.PackageManager != "pnpm" || got.StartCommand != "pnpm run start" {
		t.Fatalf("profile = %+v, want pnpm start command", got)
	}
	if got.HealthPath != "/readyz" {
		t.Fatalf("health path = %q, want /readyz", got.HealthPath)
	}
}

// ADR-079 amendment 2: /healthz is marked defaulted, and so TCP readiness,
// only when neither the source nor gregale.yaml names a health route.
func TestAnalyzeMarksADefaultedHealthPath(t *testing.T) {
	express := `{"dependencies":{"express":"^5"},"scripts":{"start":"node server.js"}}`
	for _, tc := range []struct {
		name      string
		files     fstest.MapFS
		path      string
		defaulted bool
	}{
		{"plain express app", fstest.MapFS{"package.json": {Data: []byte(express)}, "server.js": {Data: []byte("app.listen(process.env.PORT);\n")}}, "/healthz", true},
		{"route in the source", fstest.MapFS{"package.json": {Data: []byte(express)}, "server.js": {Data: []byte(`app.get("/healthz", ok); app.listen(3000);`)}}, "/healthz", false},
		{"gregale.yaml health", fstest.MapFS{"package.json": {Data: []byte(express)}, "server.js": {Data: []byte("app.listen(3000);\n")},
			"gregale.yaml": {Data: []byte("hosting:\n  health: /healthz\n")}}, "/healthz", false},
		{"dockerfile", fstest.MapFS{"Dockerfile": {Data: []byte("FROM redis:7\n")}}, "/healthz", true},
		// Plain routers declare the route without a registration call
		// (journeys 2026-11-16 TestHealthGate).
		{"node:http switch", fstest.MapFS{"package.json": {Data: []byte(`{"scripts":{"start":"node server.js"}}`)},
			"server.js": {Data: []byte("switch (url.pathname) {\n  case \"/healthz\":\n    return ok(res);\n}\n")}}, "/healthz", false},
		{"pathname comparison", fstest.MapFS{"package.json": {Data: []byte(`{"scripts":{"start":"node server.js"}}`)},
			"server.js": {Data: []byte("if (req.url === '/ready') { res.end('ok'); }\n")}}, "/ready", false},
		{"go HandleFunc", fstest.MapFS{"go.mod": {Data: []byte("module x\n\ngo 1.22\n")},
			"main.go": {Data: []byte("package main\nfunc main() { http.HandleFunc(\"/healthz\", ok) }\n")}}, "/healthz", false},
		{"python http.server", fstest.MapFS{"requirements.txt": {Data: []byte("\n")},
			"main.py": {Data: []byte("class H(BaseHTTPRequestHandler):\n    def do_GET(self):\n        if self.path == \"/health\":\n            pass\n")}}, "/health", false},
		{"client call is not a route", fstest.MapFS{"package.json": {Data: []byte(express)},
			"server.js": {Data: []byte("await fetch(\"/healthz\"); app.listen(3000);\n")}}, "/healthz", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Analyze(tc.files)
			if err != nil {
				t.Fatal(err)
			}
			if got.HealthPath != tc.path || got.HealthDefaulted != tc.defaulted {
				t.Fatalf("health %q defaulted %v; want %q %v", got.HealthPath, got.HealthDefaulted, tc.path, tc.defaulted)
			}
		})
	}
}

func TestAnalyzeAppliesHostingOverrides(t *testing.T) {
	got, err := Analyze(fstest.MapFS{
		"package.json": &fstest.MapFile{Data: []byte(`{"dependencies":{"express":"^5"},"scripts":{"start":"node server.js"}}`)},
		"server.js":    &fstest.MapFile{Data: []byte("app.listen(process.env.PORT);\n")},
		"gregale.yaml": &fstest.MapFile{Data: []byte("hosting:\n  start: npm run serve\n  port: 8787\n  health: /ready\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.StartCommand != "npm run serve" || got.Port != 8787 || got.HealthPath != "/ready" || !got.HealthFromConfig {
		t.Fatalf("profile = %+v, want configured run contract", got)
	}
	if got.ConfigFile != "gregale.yaml" || !got.Inferred {
		t.Fatalf("profile metadata = %+v, want config_file and inferred=true", got)
	}
}

// hosting.health: / hides the app's home page behind the edge's health
// answer; only that exact path warns.
func TestAnalyzeWarnsForRootHealthPath(t *testing.T) {
	for _, tc := range []struct {
		health string
		want   bool
	}{{"/", true}, {"/healthz", false}, {"/ready", false}} {
		got, err := Analyze(fstest.MapFS{
			"package.json": &fstest.MapFile{Data: []byte(`{"dependencies":{"express":"^5"},"scripts":{"start":"node server.js"}}`)},
			"server.js":    &fstest.MapFile{Data: []byte("app.listen(process.env.PORT);\n")},
			"gregale.yaml": &fstest.MapFile{Data: []byte("hosting:\n  health: " + tc.health + "\n")},
		})
		if err != nil {
			t.Fatal(err)
		}
		warned := false
		for _, warning := range got.Warnings {
			if warning.Code == "health_path_root" {
				warned = true
				if len(warning.Sources) != 1 || warning.Sources[0] != "gregale.yaml" {
					t.Fatalf("health %q: sources = %v, want [gregale.yaml]", tc.health, warning.Sources)
				}
			}
		}
		if warned != tc.want {
			t.Fatalf("health %q: health_path_root warned = %v, want %v (%+v)", tc.health, warned, tc.want, got.Warnings)
		}
	}
}

func TestAnalyzePythonUsesNestedApplicationEntrypoint(t *testing.T) {
	got, err := Analyze(fstest.MapFS{
		"pyproject.toml": &fstest.MapFile{Data: []byte("[project]\ndependencies = ['fastapi', 'uvicorn']\n")},
		"uv.lock":        &fstest.MapFile{Data: []byte("version = 1\n")},
		"src/api.py":     &fstest.MapFile{Data: []byte("from fastapi import FastAPI\napi = FastAPI()\n@api.get('/health')\ndef health(): return {'ok': True}\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got.PackageManager != "uv" || got.StartCommand != "uvicorn src.api:api --host 0.0.0.0 --port $PORT" {
		t.Fatalf("profile = %+v, want uv + nested FastAPI entrypoint", got)
	}
	if got.HealthPath != "/health" || got.HealthFromConfig {
		t.Fatalf("health path = %q from config %v, want inferred /health", got.HealthPath, got.HealthFromConfig)
	}
}

func TestAnalyzeWarnsForDevelopmentNodeCommand(t *testing.T) {
	got, err := Analyze(fstest.MapFS{
		"package.json": &fstest.MapFile{Data: []byte(`{"dependencies":{"express":"^5"},"scripts":{"start":"next dev"}}`)},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, warning := range got.Warnings {
		if warning.Code == "development_start_command" {
			return
		}
	}
	t.Fatalf("warnings = %+v, want development_start_command", got.Warnings)
}

// Only gregale.yaml's hosting.start marks the start command explicit; an
// inferred command must not replace the built image's launcher (Hunt 12
// H12-29).
func TestAnalyzeMarksHostingStartExplicit(t *testing.T) {
	tests := []struct {
		name     string
		files    fstest.MapFS
		wantCmd  string
		explicit bool
	}{
		{
			name: "hosting.start",
			files: fstest.MapFS{
				"requirements.txt": {Data: []byte("flask\n")},
				"worker.py":        {Data: []byte("print('x')\n")},
				"gregale.yaml":     {Data: []byte("hosting:\n  start: python worker.py\n")},
			},
			wantCmd: "python worker.py", explicit: true,
		},
		{
			name: "hosting block without start",
			files: fstest.MapFS{
				"requirements.txt": {Data: []byte("flask\n")},
				"app.py":           {Data: []byte("from flask import Flask\napp = Flask(__name__)\n")},
				"gregale.yaml":     {Data: []byte("hosting:\n  port: 9000\n")},
			},
			explicit: false,
		},
		{
			name: "no manifest",
			files: fstest.MapFS{
				"requirements.txt": {Data: []byte("flask\n")},
				"app.py":           {Data: []byte("from flask import Flask\napp = Flask(__name__)\n")},
			},
			explicit: false,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			profile, err := Analyze(tt.files)
			if err != nil {
				t.Fatalf("Analyze: %v", err)
			}
			if profile.StartFromConfig != tt.explicit || (tt.wantCmd != "" && profile.StartCommand != tt.wantCmd) {
				t.Fatalf("start = %q explicit=%v; want %q explicit=%v", profile.StartCommand, profile.StartFromConfig, tt.wantCmd, tt.explicit)
			}
		})
	}
}

// The journey probe app (tests/journeys/testdata/probe-node) declares /healthz
// in a node:http switch; its readiness must stay strict HTTP so TestHealthGate
// can refuse a release whose /healthz answers 503.
func TestAnalyzeJourneyProbeKeepsStrictHealth(t *testing.T) {
	got, err := Analyze(os.DirFS(filepath.Join("..", "..", "tests", "journeys", "testdata", "probe-node")))
	if err != nil {
		t.Fatal(err)
	}
	if got.HealthPath != "/healthz" || got.HealthDefaulted {
		t.Fatalf("probe health %q defaulted %v; want /healthz declared", got.HealthPath, got.HealthDefaulted)
	}
}
