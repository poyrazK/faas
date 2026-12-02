package main_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
)

func writeDevComposeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestDevComposeApplies(t *testing.T) {
	datastoresOnly := t.TempDir()
	writeDevComposeFile(t, filepath.Join(datastoresOnly, "compose.yaml"), "services:\n  db:\n    image: postgres:16\n")
	if main.DevComposeApplies(datastoresOnly) {
		t.Fatal("a Compose file of datastores keeps dev --local's single-app behaviour")
	}
	withDockerfile := t.TempDir()
	writeDevComposeFile(t, filepath.Join(withDockerfile, "compose.yaml"), "services:\n  api:\n    build: ./api\n  db:\n    image: postgres:16\n")
	writeDevComposeFile(t, filepath.Join(withDockerfile, "api", "Dockerfile"), "FROM scratch\n")
	if !main.DevComposeApplies(withDockerfile) {
		t.Fatal("a Dockerfile service runs the project with Docker")
	}
	if main.DevComposeApplies(t.TempDir()) {
		t.Fatal("no Compose file, no Compose run")
	}
	rootApp := t.TempDir()
	writeDevComposeFile(t, filepath.Join(rootApp, "compose.yaml"), "services:\n  db:\n    image: postgres:16\n")
	writeDevComposeFile(t, filepath.Join(rootApp, "Dockerfile"), "FROM scratch\n")
	if main.DevComposeApplies(rootApp) {
		t.Fatal("a root Dockerfile beside a Compose file of datastores is a single app, not a Compose service")
	}
}

// devComposeProject is the boot project (web → api → db) plus admin, a
// service Gregale builds from source that web and api's siblings reach.
func devComposeProject(t *testing.T, docker fakeComposeDocker) (project, adminEnv string) {
	t.Helper()
	project = writeComposeBootProject(t, docker)
	adminEnv = filepath.Join(t.TempDir(), "admin.env")
	writeDevComposeFile(t, filepath.Join(project, "compose.yaml"), `services:
  web:
    image: example.com/web:1
    ports: ["3000:3000"]
    depends_on: [api, admin]
  api:
    build: ./api
    ports: ["8080"]
    depends_on: [db]
  admin:
    build: ./admin
    depends_on: [api, db]
  db:
    image: postgres:16
    environment:
      POSTGRES_PASSWORD: pw
`)
	writeDevComposeFile(t, filepath.Join(project, "admin", "gregale.yaml"), "dev:\n  watch:\n    command: env > "+adminEnv+"; exec sleep 60\n")
	writeDevComposeFile(t, filepath.Join(project, "admin", "package.json"), `{"name":"admin","scripts":{"start":"node server.js"}}`)
	writeDevComposeFile(t, filepath.Join(project, "api", "main.go"), "package main\n")
	var cfg map[string]any
	if err := json.Unmarshal([]byte(docker.read(t, "compose.json")), &cfg); err != nil {
		t.Fatal(err)
	}
	services := cfg["services"].(map[string]any)
	services["admin"] = map[string]any{"build": map[string]any{"context": filepath.Join(project, "admin")}}
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	docker.write(t, "compose.json", string(b))
	return project, adminEnv
}

// freeDevPort is a loopback port nothing listens on, with the next few free
// too as far as a quick check can tell.
func freeDevPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

// syncBuffer is a bytes.Buffer safe for the run's concurrent writers.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestDevComposeRunsProject(t *testing.T) {
	docker := newFakeComposeDocker(t)
	docker.write(t, "addr", "127.0.0.1:55432\n")
	docker.write(t, "volumes", `{"/var/lib/postgresql/data":{}}`)
	project, adminEnvPath := devComposeProject(t, docker)
	envFile := filepath.Join(t.TempDir(), "dev.env")
	writeDevComposeFile(t, envFile, "DEV_ONLY=1\n")
	port := freeDevPort(t)
	base := main.DevComposeBase(project)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out, errOut syncBuffer
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- main.RunDevCompose(ctx, project, port, false, envFile, &out, &errOut, func() { close(ready) })
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("run ended early: %v\nstderr: %s", err, errOut.String())
	case <-time.After(30 * time.Second):
		t.Fatal("run did not start")
	}

	log := docker.read(t, "log")
	for _, want := range []string{
		"network create --label dev.gregale.dev=compose " + base,
		// The image's declared VOLUME gets the named volume, so no anonymous
		// volume (deleted with the container) holds the data.
		"--volume " + base + "-db:/var/lib/postgresql/data ",
		"--publish 127.0.0.1::5432",
		"compose -f compose.yaml build api",
	} {
		if !strings.Contains(log, want) {
			t.Fatalf("docker log lacks %q:\n%s", want, log)
		}
	}
	// api is the first service in start order; it is published at --port.
	if want := "--publish 127.0.0.1:" + strconv.Itoa(port) + ":8080"; !strings.Contains(log, want) {
		t.Fatalf("api is not published at --port (%s):\n%s", want, log)
	}

	apiEnv := docker.runEnv(t, "-api")
	for _, want := range []string{"DATABASE_URL=postgres://postgres:pw@db:5432/postgres?sslmode=disable", "DEV_ONLY=1"} {
		if !slices.Contains(apiEnv, want) {
			t.Fatalf("api env %v lacks %s", apiEnv, want)
		}
	}
	webEnv := docker.runEnv(t, "-web")
	if !slices.Contains(webEnv, "GREGALE_SERVICE_API_URL=http://api.svc.gregale:8080") {
		t.Fatalf("web reaches api on the project network: %v", webEnv)
	}
	adminURL := ""
	for _, kv := range webEnv {
		if v, ok := strings.CutPrefix(kv, "GREGALE_SERVICE_ADMIN_URL="); ok {
			adminURL = v
		}
	}
	if adminURL == "" || strings.Contains(adminURL, ".svc.gregale") {
		t.Fatalf("web reaches the source service admin through the host, got %q", adminURL)
	}

	// admin runs as a local process and reaches the datastore and api through
	// their loopback ports.
	waitFor(t, "admin to start", func() bool { b, err := os.ReadFile(adminEnvPath); return err == nil && len(b) > 0 })
	adminEnv, err := os.ReadFile(adminEnvPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"DATABASE_URL=postgres://postgres:pw@127.0.0.1:55432/postgres?sslmode=disable",
		"GREGALE_SERVICE_API_URL=http://127.0.0.1:" + strconv.Itoa(port),
		"DEV_ONLY=1",
	} {
		if !strings.Contains(string(adminEnv), want) {
			t.Fatalf("admin env lacks %s:\n%s", want, adminEnv)
		}
	}

	// A second run in the same project is refused instead of removing this
	// run's containers.
	var errOut2 syncBuffer
	if err := main.RunDevCompose(ctx, project, freeDevPort(t), false, "", &errOut2, &errOut2, func() {}); err == nil || !strings.Contains(err.Error(), "another gregale dev --local") {
		t.Fatalf("second run = %v", err)
	}

	// Saving api's source rebuilds it and restarts its container only.
	writeDevComposeFile(t, filepath.Join(project, "api", "main.go"), "package main\n\nfunc main() {}\n")
	waitFor(t, "api to restart", func() bool {
		return strings.Count(docker.read(t, "log"), "compose -f compose.yaml build api") >= 2 && strings.Count(docker.read(t, "runenv"), "run "+base+"-api") >= 2
	})
	if n := strings.Count(docker.read(t, "runenv"), "run "+base+"-web"); n != 1 {
		t.Fatalf("web restarted %d times on api's change", n)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("run did not stop")
	}
	log = docker.read(t, "log")
	for _, want := range []string{"rm --force --volumes " + base + "-api", "rm --force --volumes " + base + "-db", "network rm " + base} {
		if !strings.Contains(log, want) {
			t.Fatalf("teardown lacks %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "volume rm") {
		t.Fatalf("the datastore volume is kept without --reset:\n%s", log)
	}
	if !strings.Contains(out.String(), "http://localhost:"+strconv.Itoa(port)) {
		t.Fatalf("banner does not list api's address:\n%s", out.String())
	}
}

func TestDevComposeResetWipesDatastoreVolume(t *testing.T) {
	docker := newFakeComposeDocker(t)
	docker.write(t, "addr", "127.0.0.1:55432\n")
	project := writeComposeBootProject(t, docker)
	ctx, cancel := context.WithCancel(context.Background())
	var out, errOut syncBuffer
	if err := main.RunDevCompose(ctx, project, freeDevPort(t), true, "", &out, &errOut, cancel); err != nil {
		t.Fatalf("run: %v\n%s", err, errOut.String())
	}
	log := docker.read(t, "log")
	if want := "volume rm --force " + main.DevComposeBase(project) + "-db"; !strings.Contains(log, want) {
		t.Fatalf("--reset does not wipe the volume (%s):\n%s", want, log)
	}
	// An image without a declared VOLUME keeps its data in the kind's
	// data directory.
	if want := "--volume " + main.DevComposeBase(project) + "-db:/var/lib/postgresql "; !strings.Contains(log, want) {
		t.Fatalf("no data volume (%s):\n%s", want, log)
	}
}

func TestDevComposeFailedStartWaitsForAnEdit(t *testing.T) {
	docker := newFakeComposeDocker(t)
	docker.write(t, "addr", "127.0.0.1:55432\n")
	project := writeComposeBootProject(t, docker)
	writeDevComposeFile(t, filepath.Join(project, "api", "main.go"), "package main\n")
	base := main.DevComposeBase(project)
	docker.write(t, "runfail", "-api")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var out, errOut syncBuffer
	ready := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- main.RunDevCompose(ctx, project, freeDevPort(t), false, "", &out, &errOut, func() { close(ready) })
	}()
	select {
	case <-ready:
	case err := <-done:
		t.Fatalf("run ended early: %v\n%s", err, errOut.String())
	case <-time.After(30 * time.Second):
		t.Fatal("run did not start")
	}
	if !strings.Contains(errOut.String(), "api did not start") {
		t.Fatalf("the failed start is not reported:\n%s", errOut.String())
	}
	// The container a failed run created is removed, so the network can go.
	if !strings.Contains(docker.read(t, "log"), "rm --force --volumes "+base+"-api") {
		t.Fatalf("the failed container is not removed:\n%s", docker.read(t, "log"))
	}
	// Without an edit there is no rebuild loop.
	time.Sleep(2 * time.Second)
	if n := strings.Count(docker.read(t, "log"), "compose -f compose.yaml build api"); n != 1 {
		t.Fatalf("api built %d times without an edit", n)
	}
	// One edit is one rebuild, even when the start keeps failing.
	writeDevComposeFile(t, filepath.Join(project, "api", "main.go"), "package main\n\nfunc main() {}\n")
	waitFor(t, "api to rebuild", func() bool { return strings.Count(docker.read(t, "log"), "compose -f compose.yaml build api") >= 2 })
	time.Sleep(2 * time.Second)
	if n := strings.Count(docker.read(t, "log"), "compose -f compose.yaml build api"); n != 2 {
		t.Fatalf("api built %d times after one edit", n)
	}
	cancel()
	<-done
}

func TestDevComposeSessionPostgresOnlyForPostgres(t *testing.T) {
	session := map[string]string{"DATABASE_URL": "postgres://u:p@127.0.0.1:6000/app", "UPLOADS_BUCKET": "uploads"}
	for _, tc := range []struct {
		name, image, kind, want string
	}{
		{"mysql keeps its own URL", "mysql:8", "mysql", "mysql://root:pw@db:3306/shop"},
		{"postgres uses the session", "postgres:16", "postgres", "postgres://u:p@127.0.0.1:6000/app"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			env := "MYSQL_ROOT_PASSWORD: pw\n      MYSQL_DATABASE: shop"
			dsEnv := map[string]any{"MYSQL_ROOT_PASSWORD": "pw", "MYSQL_DATABASE": "shop"}
			if tc.kind == "postgres" {
				env, dsEnv = "POSTGRES_PASSWORD: pw", map[string]any{"POSTGRES_PASSWORD": "pw"}
			}
			writeDevComposeFile(t, filepath.Join(dir, "compose.yaml"), "services:\n  api:\n    build: ./api\n    depends_on: [db]\n  db:\n    image: "+tc.image+"\n    environment:\n      "+env+"\n")
			writeDevComposeFile(t, filepath.Join(dir, "api", "Dockerfile"), "FROM scratch\n")
			cfg, err := json.Marshal(map[string]any{"name": "shop", "services": map[string]any{
				"api": map[string]any{"build": map[string]any{"context": filepath.Join(dir, "api"), "dockerfile": "Dockerfile"}},
				"db":  map[string]any{"image": tc.image, "environment": dsEnv},
			}})
			if err != nil {
				t.Fatal(err)
			}
			got, err := main.DevComposeSessionEnv(dir, cfg, session, "DATABASE_URL", "api")
			if err != nil {
				t.Fatal(err)
			}
			if got["DATABASE_URL"] != tc.want {
				t.Fatalf("DATABASE_URL = %q, want %q", got["DATABASE_URL"], tc.want)
			}
			if got["UPLOADS_BUCKET"] != "uploads" {
				t.Fatalf("session bucket values reach every service: %v", got)
			}
		})
	}
}

func TestDevComposeRemovesLeftoversByName(t *testing.T) {
	docker := newFakeComposeDocker(t)
	docker.write(t, "addr", "127.0.0.1:55432\n")
	docker.write(t, "ps", "stale1\nstale2\n")
	project := writeComposeBootProject(t, docker)
	ctx, cancel := context.WithCancel(context.Background())
	var out, errOut syncBuffer
	if err := main.RunDevCompose(ctx, project, freeDevPort(t), false, "", &out, &errOut, cancel); err != nil {
		t.Fatalf("run: %v\n%s", err, errOut.String())
	}
	log := docker.read(t, "log")
	if !strings.Contains(log, "ps --all --quiet --filter name=^"+main.DevComposeBase(project)+"-\n") {
		t.Fatalf("leftovers are not found by name alone (app containers carry the boot label):\n%s", log)
	}
	for _, id := range []string{"stale1", "stale2"} {
		if !strings.Contains(log, "rm --force --volumes "+id) {
			t.Fatalf("leftover %s is not removed:\n%s", id, log)
		}
	}
}
