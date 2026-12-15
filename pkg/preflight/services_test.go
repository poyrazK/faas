package preflight

import (
	"testing"
	"testing/fstest"

	"github.com/onebox-faas/faas/pkg/api"
)

func mapFS(files map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for name, body := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(body)}
	}
	return fsys
}

func serviceNamed(t *testing.T, services []Service, name string) Service {
	t.Helper()
	for _, s := range services {
		if s.Name == name {
			return s
		}
	}
	t.Fatalf("no service %q in %+v", name, services)
	return Service{}
}

// The shape of fastapi/full-stack-fastapi-template at a79cf1c: a bun
// workspace at the root, the API in backend/ built by compose, Postgres, and a
// Traefik proxy holding the Docker socket. Preflight called it a red Node app.
func TestAssess_FullStackTemplateIsAnsweredPerService(t *testing.T) {
	fsys := mapFS(map[string]string{
		"package.json": `{"name":"template","private":true,"workspaces":["frontend"],"scripts":{"dev":"bun run --filter frontend dev"}}`,
		"bun.lock":     "{}",
		"compose.yml": `services:
  proxy:
    image: traefik:v3.7
    volumes:
      - /var/run/docker.sock:/var/run/docker.sock:ro
  db:
    image: postgres:18
  backend:
    image: backend:latest
    build:
      context: .
      dockerfile: backend/Dockerfile
`,
		"backend/Dockerfile":     "FROM python:3.12\nCOPY backend /app\nEXPOSE 8000\nCMD [\"fastapi\", \"run\", \"app/main.py\", \"--port\", \"8000\"]\n",
		"backend/pyproject.toml": "[project]\nname = \"app\"\ndependencies = [\"fastapi\"]\n",
		"backend/app/main.py":    "from fastapi import FastAPI\napp = FastAPI()\n",
		"frontend/package.json":  `{"name":"frontend","scripts":{"build":"vite build"}}`,
	})

	verdict, err := Assess(fsys)
	if err != nil {
		t.Fatalf("Assess: %v", err)
	}
	if verdict.Level == LevelRed {
		t.Fatalf("Level = red; the proxy's Docker socket must not sink the repository: %+v", verdict)
	}
	if _, rootFinding := codeIn(verdict.Findings, "missing_start_command"); rootFinding {
		t.Errorf("root workspace's missing start command reported at the top: %+v", verdict.Findings)
	}

	backend := serviceNamed(t, verdict.Services, "backend")
	if backend.Kind != api.PreflightServiceBuild || backend.Path != "backend" || backend.Profile.DockerfilePath != "backend/Dockerfile" {
		t.Errorf("backend = %+v, want a build from backend/Dockerfile", backend)
	}
	if backend.Level == LevelRed {
		t.Errorf("backend level = red: %+v", backend.Findings)
	}

	proxy := serviceNamed(t, verdict.Services, "proxy")
	if proxy.Kind != api.PreflightServiceProxy || proxy.Level != LevelGreen {
		t.Errorf("proxy = %+v, want a green proxy the edge replaces", proxy)
	}
	if _, socket := codeIn(proxy.Findings, "docker_socket"); socket {
		t.Errorf("proxy charged with the Docker socket: %+v", proxy.Findings)
	}

	db := serviceNamed(t, verdict.Services, "db")
	if db.Kind != api.PreflightServiceDatastore || db.Level != LevelGreen {
		t.Errorf("db = %+v, want a green datastore", db)
	}
	if _, ok := codeIn(db.Findings, "managed_postgres"); !ok {
		t.Errorf("db findings = %+v, want managed_postgres", db.Findings)
	}
}

// A service that really needs the Docker socket, or privileged mode, is red,
// and only that service carries it.
func TestAssess_ComposeDisqualifiersBelongToTheirService(t *testing.T) {
	fsys := mapFS(map[string]string{
		"compose.yml": `services:
  web:
    build: ./web
  runner:
    image: ghcr.io/acme/runner:1
    privileged: true
    volumes:
      - type: bind
        source: /var/run/docker.sock
        target: /var/run/docker.sock
`,
		"web/package.json": `{"name":"web","scripts":{"start":"node server.js"}}`,
		"web/server.js":    "require('http').createServer().listen(process.env.PORT, '0.0.0.0')\n",
	})

	verdict, err := Assess(fsys)
	if err != nil {
		t.Fatalf("Assess: %v", err)
	}
	if verdict.Level != LevelRed {
		t.Fatalf("Level = %q, want red", verdict.Level)
	}
	runner := serviceNamed(t, verdict.Services, "runner")
	for _, code := range []string{"privileged_mode", "docker_socket"} {
		if f, ok := codeIn(runner.Findings, code); !ok || f.Sources[0] != "compose.yml: runner" {
			t.Errorf("runner %s = %+v, %v", code, f, ok)
		}
	}
	web := serviceNamed(t, verdict.Services, "web")
	if web.Level != LevelGreen || web.Path != "web" || web.Profile.StartCommand == "" {
		t.Errorf("web = %+v, want a green service built from web/", web)
	}
}

func TestAssess_ServiceDockerfileDisqualifiers(t *testing.T) {
	fsys := mapFS(map[string]string{
		"compose.yml": `services:
  api:
    build:
      context: api
  worker:
    build:
      context: .
      dockerfile: worker/Dockerfile.worker
`,
		"api/Dockerfile":           "FROM node:22\nVOLUME /data\nCMD [\"node\", \"server.js\"]\n",
		"worker/Dockerfile.worker": "FROM --platform=linux/arm64 python:3.12\n",
	})

	verdict, err := Assess(fsys)
	if err != nil {
		t.Fatalf("Assess: %v", err)
	}
	api := serviceNamed(t, verdict.Services, "api")
	if f, ok := codeIn(api.Findings, "durable_local_disk"); !ok || f.Sources[0] != "api/Dockerfile" {
		t.Errorf("api findings = %+v, want durable_local_disk from api/Dockerfile", api.Findings)
	}
	worker := serviceNamed(t, verdict.Services, "worker")
	if worker.Profile.DockerfilePath != "worker/Dockerfile.worker" {
		t.Errorf("worker profile = %+v", worker.Profile)
	}
	if _, ok := codeIn(worker.Findings, "unsupported_architecture"); !ok {
		t.Errorf("worker findings = %+v, want unsupported_architecture", worker.Findings)
	}
}

func TestAssess_DatastoresWithoutAManagedEquivalentNeedAHostedOne(t *testing.T) {
	fsys := mapFS(map[string]string{
		"Dockerfile": "FROM node:22\nCMD [\"node\", \"server.js\"]\n",
		"compose.yml": `services:
  app:
    build: .
  cache:
    image: redis:7
  docs:
    image: mongo:7
`,
	})

	verdict, err := Assess(fsys)
	if err != nil {
		t.Fatalf("Assess: %v", err)
	}
	if serviceNamed(t, verdict.Services, "cache").Level != LevelGreen {
		t.Errorf("redis should map to managed Redis: %+v", verdict.Services)
	}
	docs := serviceNamed(t, verdict.Services, "docs")
	if _, ok := codeIn(docs.Findings, "hosted_datastore"); !ok || docs.Level != LevelAmber {
		t.Errorf("mongo = %+v, want an amber hosted_datastore", docs)
	}
	if verdict.Level != LevelAmber {
		t.Errorf("Level = %q, want amber from the mongo service", verdict.Level)
	}
}

// One service at the root is what the root verdict already answers.
func TestAssess_SingleRootServiceHasNoServiceList(t *testing.T) {
	fsys := mapFS(map[string]string{
		"package.json": `{"name":"api","scripts":{"start":"node server.js"}}`,
		"server.js":    "require('http').createServer().listen(process.env.PORT, '0.0.0.0')\n",
	})
	verdict, err := Assess(fsys)
	if err != nil {
		t.Fatalf("Assess: %v", err)
	}
	if len(verdict.Services) != 0 {
		t.Fatalf("Services = %+v, want none for a root service", verdict.Services)
	}
}

func TestImageBasename(t *testing.T) {
	for in, want := range map[string]string{
		"traefik:v3.7":                       "traefik",
		"docker.io/library/traefik:v3.7":     "traefik",
		"nginxproxy/nginx-proxy@sha256:abcd": "nginx-proxy",
		"registry:5000/acme/api:1":           "api",
		"Traefik":                            "traefik",
	} {
		if got := imageBasename(in); got != want {
			t.Errorf("imageBasename(%q) = %q, want %q", in, got, want)
		}
	}
}

func codeIn(findings []Finding, code string) (Finding, bool) {
	for _, f := range findings {
		if f.Code == code {
			return f, true
		}
	}
	return Finding{}, false
}

// A library kept below the root still gets the node-entry check: answering per
// service must not skip what the root verdict would have said.
func TestAssess_ServiceThatOnlyExportsIsFlagged(t *testing.T) {
	fsys := mapFS(map[string]string{
		"compose.yml": `services:
  lib:
    build: ./packages/lib
  cache:
    image: redis:7
`,
		"packages/lib/package.json": `{"name":"lib","main":"index.js"}`,
		"packages/lib/index.js":     "module.exports = require('./lib/core');\n",
		"packages/lib/lib/core.js":  "module.exports = function core() {};\n",
	})
	verdict, err := Assess(fsys)
	if err != nil {
		t.Fatalf("Assess: %v", err)
	}
	lib := serviceNamed(t, verdict.Services, "lib")
	f, ok := codeIn(lib.Findings, "node_entry_exports_only")
	if !ok || lib.Level == LevelGreen || verdict.Level == LevelGreen {
		t.Fatalf("lib = %+v (verdict %q), want node_entry_exports_only and not green", lib, verdict.Level)
	}
	if f.Sources[0] != "packages/lib/index.js" {
		t.Errorf("sources = %v, want repository-relative", f.Sources)
	}
}

// reposcan reads only the first compose file present (compose.yaml first), so
// a stale docker-compose.yml's disqualifiers are not charged to the services.
func TestAssess_ComposeFindingsComeFromTheFileTheScanReads(t *testing.T) {
	fsys := mapFS(map[string]string{
		"compose.yaml": `services:
  web:
    build: ./web
  cache:
    image: redis:7
`,
		"docker-compose.yml": `services:
  web:
    build: ./web
    privileged: true
`,
		"web/package.json": `{"name":"web","scripts":{"start":"node server.js"}}`,
		"web/server.js":    "require('http').createServer().listen(process.env.PORT, '0.0.0.0')\n",
	})
	verdict, err := Assess(fsys)
	if err != nil {
		t.Fatalf("Assess: %v", err)
	}
	web := serviceNamed(t, verdict.Services, "web")
	if f, ok := codeIn(web.Findings, "privileged_mode"); ok {
		t.Errorf("web charged with %+v from the compose file reposcan does not read", f)
	}
}

// The automatic override is part of what the scan deploys, so a disqualifier
// it adds belongs to its service.
func TestAssess_ComposeOverrideDisqualifiersCount(t *testing.T) {
	fsys := mapFS(map[string]string{
		"compose.yaml": `services:
  web:
    build: ./web
  worker:
    image: ghcr.io/acme/worker:1
`,
		"compose.override.yaml": `services:
  worker:
    privileged: true
`,
		"web/package.json": `{"name":"web","scripts":{"start":"node server.js"}}`,
		"web/server.js":    "require('http').createServer().listen(process.env.PORT, '0.0.0.0')\n",
	})
	verdict, err := Assess(fsys)
	if err != nil {
		t.Fatalf("Assess: %v", err)
	}
	worker := serviceNamed(t, verdict.Services, "worker")
	f, ok := codeIn(worker.Findings, "privileged_mode")
	if !ok || worker.Level != LevelRed {
		t.Fatalf("worker = %+v, want privileged_mode from the override", worker)
	}
	if want := "compose.yaml + compose.override.yaml: worker"; f.Sources[0] != want {
		t.Errorf("source = %q, want %q", f.Sources[0], want)
	}
}
