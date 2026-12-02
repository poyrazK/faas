package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
)

// fakeComposeDocker is a Docker client stand-in for a Compose project boot:
// `compose config` prints dir/compose.json, `inspect` prints dir/dsstate for
// a datastore's health format and dir/state otherwise, `port` prints
// dir/addr. Every call is logged to dir/log, and every `run` logs its
// client environment to dir/runenv after a "run <name>" line.
type fakeComposeDocker struct{ dir string }

func newFakeComposeDocker(t *testing.T) fakeComposeDocker {
	t.Helper()
	dir := t.TempDir()
	script := `#!/bin/sh
d=` + dir + `
echo "$@" >> "$d/log"
case "$1" in
compose) case "$*" in *config*) cat "$d/compose.json" ;; esac ;;
run) name=""; prev=""; for a in "$@"; do if [ "$prev" = "--name" ]; then name="$a"; fi; prev="$a"; done
  if [ -f "$d/runfail" ] && case "$name" in *"$(cat "$d/runfail")") true ;; *) false ;; esac; then echo "port is already allocated" >&2; exit 1; fi
  echo "run $name" >> "$d/runenv"; env | grep -E '^(DATABASE_URL|REDIS_URL|GREGALE_SERVICE_|API_URL|SECRET_THING|POSTGRES_PASSWORD|BOOT_ONLY|DEV_ONLY)' | sort >> "$d/runenv"; echo cid ;;
inspect) case "$*" in *Health.Status*) cat "$d/dsstate" ;; *) cat "$d/state" ;; esac ;;
port) cat "$d/addr" ;;
logs) echo "FATAL: password authentication failed" ;;
network) case "$*" in *inspect*) echo "127.0.0.1" ;; esac ;;
ps) cat "$d/ps" 2>/dev/null ;;
image) case "$*" in *Config.Volumes*) cat "$d/volumes" 2>/dev/null || echo null ;; *) echo '{"Id":"sha256:abc","Os":"linux","Architecture":"amd64","Config":{"Cmd":["/server"],"ExposedPorts":{"8080/tcp":{}}}}' ;; esac ;;
esac
`
	bin := filepath.Join(dir, "docker")
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GREGALE_DOCKER", bin)
	main.SetDoctorBootTimings(t.Cleanup, 300*time.Millisecond, 200*time.Millisecond, 10*time.Millisecond)
	main.SetDoctorBootMemorySources(t.Cleanup, signedOut, nil)
	f := fakeComposeDocker{dir: dir}
	f.write(t, "state", "true 0 false")
	f.write(t, "dsstate", "true 0 healthy")
	return f
}

func (f fakeComposeDocker) write(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f fakeComposeDocker) read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(f.dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// runEnv is the environment the fake saw for the run of the container whose
// name ends with suffix.
func (f fakeComposeDocker) runEnv(t *testing.T, suffix string) []string {
	t.Helper()
	var out []string
	in := false
	for _, line := range strings.Split(f.read(t, "runenv"), "\n") {
		if strings.HasPrefix(line, "run ") {
			in = strings.HasSuffix(line, suffix)
			continue
		}
		if in && line != "" {
			out = append(out, line)
		}
	}
	return out
}

// writeComposeBootProject writes a web → api → db project and its resolved
// `docker compose config`.
func writeComposeBootProject(t *testing.T, docker fakeComposeDocker) string {
	t.Helper()
	project := t.TempDir()
	compose := `services:
  web:
    image: example.com/web:1
    ports: ["3000:3000"]
    depends_on: [api]
    environment:
      API_URL: http://api:8080
      SECRET_THING: local
  api:
    build: ./api
    ports: ["8080"]
    depends_on: [db]
  db:
    image: postgres:16
    environment:
      POSTGRES_PASSWORD: pw
`
	if err := os.WriteFile(filepath.Join(project, "compose.yaml"), []byte(compose), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(project, "api"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, "api", "Dockerfile"), []byte("FROM scratch\nEXPOSE 8080\nCMD [\"/server\"]\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := map[string]any{"name": "shop", "services": map[string]any{
		"web": map[string]any{"image": "example.com/web:1", "environment": map[string]any{"API_URL": "http://api:8080", "SECRET_THING": "local", "PORT": "9999"}},
		"api": map[string]any{"build": map[string]any{"context": filepath.Join(project, "api"), "dockerfile": "Dockerfile"}},
		"db":  map[string]any{"image": "postgres:16", "environment": map[string]any{"POSTGRES_PASSWORD": "pw"}, "healthcheck": map[string]any{"test": []string{"CMD-SHELL", "pg_isready"}}},
	}}
	b, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	docker.write(t, "compose.json", string(b))
	return project
}

func runComposeDoctorBoot(t *testing.T, args ...string) (int, main.DoctorReport) {
	t.Helper()
	var out, stderr bytes.Buffer
	oldOut, oldErr, oldJSON := *main.OsStdout, *main.OsStderr, *main.JsonOutput
	*main.OsStdout, *main.OsStderr, *main.JsonOutput = &out, &stderr, false
	defer func() { *main.OsStdout, *main.OsStderr, *main.JsonOutput = oldOut, oldErr, oldJSON }()
	code := main.CmdDoctorWithImageInspector(append([]string{"--boot", "--json"}, args...), bootInspector())
	var report main.DoctorReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil {
		t.Fatalf("invalid JSON: %v: %s (stderr %s)", err, out.String(), stderr.String())
	}
	return code, report
}

func serviceCheck(t *testing.T, report main.DoctorReport, service, name string) main.DoctorCheck {
	t.Helper()
	for _, c := range report.Checks {
		if c.Service == service && c.Name == name {
			return c
		}
	}
	t.Fatalf("no %s check for %s in %+v", name, service, report.Checks)
	return main.DoctorCheck{}
}

func TestDoctorBootComposeProject(t *testing.T) {
	docker := newFakeComposeDocker(t)
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	docker.write(t, "addr", strings.TrimPrefix(srv.URL, "http://")+"\n")
	project := writeComposeBootProject(t, docker)
	envFile := filepath.Join(t.TempDir(), "boot.env")
	if err := os.WriteFile(envFile, []byte("# boot only\nBOOT_ONLY=1\nPORT=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	code, report := runComposeDoctorBoot(t, "--env-file", envFile, project)
	if code != 0 {
		t.Fatalf("exit %d: %+v", code, report.Checks)
	}
	if c := serviceCheck(t, report, "db", "boot-datastore"); c.Status != "ok" || !strings.Contains(c.Detail, "throwaway") {
		t.Fatalf("db = %+v", c)
	}
	for _, svc := range []string{"api", "web"} {
		for _, name := range []string{"boot-start", "boot-http", "boot-stay-up"} {
			if c := serviceCheck(t, report, svc, name); c.Status != "ok" {
				t.Fatalf("%s %s = %+v", svc, name, c)
			}
		}
	}
	if c := serviceCheck(t, report, "web", "boot-listener"); !strings.Contains(c.Detail, "0.0.0.0:3000") {
		t.Fatalf("web listens on the first Compose ports: target: %+v", c)
	}
	if c := serviceCheck(t, report, "web", "boot-env"); c.Status != "warn" || !strings.Contains(c.Hint, "SECRET_THING") || strings.Contains(c.Hint, "API_URL") {
		t.Fatalf("boot-env names the values Gregale will not import, not sibling addresses: %+v", c)
	}

	// api reaches the throwaway Postgres through the conventional key, web
	// reaches api at its own port, and the boot env file wins over Compose.
	if env := docker.runEnv(t, "-api"); !slices.Contains(env, "DATABASE_URL=postgres://postgres:pw@db:5432/postgres?sslmode=disable") || !slices.Contains(env, "BOOT_ONLY=1") {
		t.Fatalf("api env = %v", env)
	}
	webEnv := docker.runEnv(t, "-web")
	for _, want := range []string{"GREGALE_SERVICE_API_URL=http://api.svc.gregale:8080", "GREGALE_SERVICE_API_HOST=api.svc.gregale", "API_URL=http://api:8080", "SECRET_THING=local"} {
		if !slices.Contains(webEnv, want) {
			t.Fatalf("web env %v lacks %s", webEnv, want)
		}
	}
	if env := docker.runEnv(t, "-db"); !slices.Contains(env, "POSTGRES_PASSWORD=pw") {
		t.Fatalf("db env = %v", env)
	}

	log := docker.read(t, "log")
	for _, secret := range []string{"SECRET_THING=local", "POSTGRES_PASSWORD=pw", "postgres://"} {
		if strings.Contains(log, secret) {
			t.Fatalf("env value %q reached the docker argv:\n%s", secret, log)
		}
	}
	for _, want := range []string{"compose -f compose.yaml build api", "network create --label dev.gregale.doctor=boot gregale-boot-", "--network-alias api.svc.gregale", "--env PORT=3000", "--health-cmd pg_isready", "network rm gregale-boot-"} {
		if !strings.Contains(log, want) {
			t.Fatalf("log lacks %q:\n%s", want, log)
		}
	}
	if strings.Contains(log, "PORT=9999") || strings.Contains(log, "PORT=1 ") {
		t.Fatalf("a Compose or env-file PORT replaced the serving port:\n%s", log)
	}
	if strings.Index(log, "-api --platform") > strings.Index(log, "-web --platform") {
		t.Fatalf("web started before api, which it depends on:\n%s", log)
	}
	removed := map[string]bool{}
	for _, line := range strings.Split(log, "\n") {
		if name, ok := strings.CutPrefix(line, "rm --force --volumes gregale-boot-"); ok {
			removed[name[strings.LastIndex(name, "-")+1:]] = true
		}
	}
	for _, svc := range []string{"db", "api", "web"} {
		if !removed[svc] {
			t.Fatalf("container %s was not removed:\n%s", svc, log)
		}
	}
}

func TestDoctorBootComposeDatastoreExits(t *testing.T) {
	docker := newFakeComposeDocker(t)
	docker.write(t, "dsstate", "false 1 ")
	docker.write(t, "addr", closedAddr(t)+"\n")
	docker.write(t, "state", "false 1 false")
	project := writeComposeBootProject(t, docker)

	code, report := runComposeDoctorBoot(t, project)
	if code != 1 {
		t.Fatalf("exit %d, want 1: %+v", code, report.Checks)
	}
	c := serviceCheck(t, report, "db", "boot-datastore")
	if c.Status != "error" || c.Code != "boot_datastore_exited" || !strings.Contains(c.Output, "password authentication failed") {
		t.Fatalf("db = %+v", c)
	}
	if !strings.Contains(docker.read(t, "log"), "network rm gregale-boot-") {
		t.Fatal("the boot network was not removed after a failure")
	}
}

func TestDoctorBootRefusesDirectoryWithoutCompose(t *testing.T) {
	newFakeComposeDocker(t)
	var stderr bytes.Buffer
	oldErr := *main.OsStderr
	*main.OsStderr = &stderr
	defer func() { *main.OsStderr = oldErr }()
	if code := main.CmdDoctorWithImageInspector([]string{"--boot", t.TempDir()}, bootInspector()); code != 1 {
		t.Fatalf("exit %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "has no Compose file") {
		t.Fatalf("stderr = %s", stderr.String())
	}
}

func TestDoctorBootComposeRefusesImageProbeFlags(t *testing.T) {
	for _, flag := range [][]string{{"--healthcheck-path", "/healthz"}, {"--healthcheck-grpc"}, {"--execution-mode", "worker"}} {
		var stderr bytes.Buffer
		oldErr := *main.OsStderr
		*main.OsStderr = &stderr
		code := main.CmdDoctorWithImageInspector(append([]string{"--boot", t.TempDir()}, flag...), bootInspector())
		*main.OsStderr = oldErr
		if code != 1 || !strings.Contains(stderr.String(), "per service") {
			t.Fatalf("%v: exit %d, stderr %s", flag, code, stderr.String())
		}
	}
}

func TestComposeBootDatastoreURL(t *testing.T) {
	for _, tc := range []struct {
		kind string
		env  map[string]string
		want string
	}{
		{"postgres", map[string]string{"POSTGRES_USER": "app", "POSTGRES_PASSWORD": "p@ss", "POSTGRES_DB": "shop"}, "postgres://app:p%40ss@db:5432/shop?sslmode=disable"},
		{"postgres", map[string]string{"POSTGRES_HOST_AUTH_METHOD": "trust"}, "postgres://postgres@db:5432/postgres?sslmode=disable"},
		{"mysql", map[string]string{"MYSQL_ROOT_PASSWORD": "root", "MYSQL_DATABASE": "shop"}, "mysql://root:root@db:3306/shop"},
		{"mariadb", map[string]string{"MARIADB_USER": "u", "MARIADB_PASSWORD": "p", "MARIADB_DATABASE": "d"}, "mysql://u:p@db:3306/d"},
		{"redis", nil, "redis://db:6379"},
		{"mongo", nil, ""},
	} {
		if got := main.ComposeBootDatastoreURL("db", tc.kind, tc.env); got != tc.want {
			t.Errorf("%s %v = %q, want %q", tc.kind, tc.env, got, tc.want)
		}
	}
}

func TestReadDockerEnvFile(t *testing.T) {
	t.Setenv("FROM_HOST", "h")
	path := filepath.Join(t.TempDir(), "boot.env")
	if err := os.WriteFile(path, []byte("# comment\n\nA=1\nB=x=y\nFROM_HOST\nUNSET_ON_HOST\n  C=spaced\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := main.ReadDockerEnvFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"A=1", "B=x=y", "FROM_HOST=h", "C=spaced"}; !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
