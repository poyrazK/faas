// adr: 20261207161113 §3 — docker_start writes daemon.json, refuses an
// image without dockerd, and waits until dockerd answers /_ping.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func TestDockerDaemonConfig(t *testing.T) {
	raw, err := dockerDaemonConfig(nil)
	if err != nil {
		t.Fatal(err)
	}
	var cfg map[string]any
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	for key, want := range map[string]any{"data-root": dockerDataRoot, "storage-driver": "overlay2", "userland-proxy": true,
		"bip": dockerBridgeIP, "live-restore": false, "group": "1000"} {
		if cfg[key] != want {
			t.Errorf("%s = %v, want %v", key, cfg[key], want)
		}
	}
	if _, ok := cfg["registry-mirrors"]; ok {
		t.Error("registry-mirrors set with no mirror")
	}
	raw, err = dockerDaemonConfig([]string{"127.0.0.1:15100"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"http://127.0.0.1:15100"`) || !strings.Contains(string(raw), `"insecure-registries"`) {
		t.Errorf("mirror config = %s", raw)
	}
}

func TestDockerMirrorsUseTheRelayOnlyWhenOffered(t *testing.T) {
	e := newDockerEngine()
	var relayed []string
	e.relay = func(guest int, host uint32) error {
		relayed = append(relayed, net.JoinHostPort("127.0.0.1", strconv.Itoa(guest))+"->"+strconv.Itoa(int(host)))
		return nil
	}
	log := slog.New(slog.DiscardHandler)
	if got := e.mirrors(log, false); got != nil || relayed != nil {
		t.Fatalf("not offered: mirrors %v, relays %v", got, relayed)
	}
	got := e.mirrors(log, true)
	if len(got) != 1 || got[0] != "127.0.0.1:15100" || len(relayed) != 1 || relayed[0] != "127.0.0.1:15100->1044" {
		t.Fatalf("offered: mirrors %v, relays %v", got, relayed)
	}
	e.relay = func(int, uint32) error { return errors.New("port taken") }
	if got := e.mirrors(log, true); got != nil {
		t.Fatalf("a relay that cannot listen still listed %v", got)
	}
}

func TestDockerStartRefusesAnImageWithoutDockerd(t *testing.T) {
	s := newSandboxServer(t.TempDir(), t.TempDir(), -1, nil, slog.New(slog.DiscardHandler))
	s.docker.find = func() string { return "" }
	s.docker.prepare = func(*slog.Logger, bool) error { t.Fatal("prepared Docker with no dockerd"); return nil }
	_, err := s.dockerStart(context.Background(), sandboxproto.Request{Op: sandboxproto.OpDockerStart, TimeoutMillis: 1000})
	var ge *sandboxproto.GuestError
	if !errors.As(err, &ge) || ge.Code != sandboxproto.CodeUnsupported || !strings.Contains(ge.Message, "no Docker Engine") {
		t.Fatalf("err = %v, want unsupported naming the missing engine", err)
	}
}

func TestDockerStartAnswersTheBootStart(t *testing.T) {
	// adr: 20261207161113 §3 — a cold boot with commands starts Docker
	// first; the host's docker_start then reads that outcome.
	s := newSandboxServer(t.TempDir(), t.TempDir(), -1, nil, slog.New(slog.DiscardHandler))
	s.docker.find = func() string { return "" }
	if s.startDockerAtBoot(context.Background(), false, time.Second) {
		t.Fatal("Docker came up at boot with no dockerd")
	}
	req := sandboxproto.Request{Op: sandboxproto.OpDockerStart, TimeoutMillis: 1000}
	_, err := s.dockerStart(context.Background(), req)
	var ge *sandboxproto.GuestError
	if !errors.As(err, &ge) || ge.Code != sandboxproto.CodeUnsupported {
		t.Fatalf("docker_start after a failed boot start = %v, want the boot's unsupported", err)
	}

	s = newSandboxServer(t.TempDir(), t.TempDir(), -1, nil, slog.New(slog.DiscardHandler))
	s.docker.atBoot, s.docker.started, s.docker.bootVersion = true, true, "29.10.1"
	res, err := s.dockerStart(context.Background(), req)
	if got, ok := res.(sandboxproto.DockerStartResult); err != nil || !ok || got.Version != "29.10.1" {
		t.Fatalf("docker_start after a boot start = %v, %v; want version 29.10.1", res, err)
	}
	s.docker.atBoot = false
	if _, err := s.dockerStart(context.Background(), req); !errors.As(err, &ge) || ge.Code != sandboxproto.CodeExists {
		t.Fatalf("a second docker_start = %v, want exists", err)
	}
}

func TestReadSandboxDockerBoot(t *testing.T) {
	// adr: 20261207161113 §1 — sandbox-docker.json is its own file, so
	// sandbox.json keeps the keys an older guest-init decodes.
	root := t.TempDir()
	if _, ok, err := readSandboxDockerBoot(root); ok || err != nil {
		t.Fatalf("no file: ok %v err %v", ok, err)
	}
	p := filepath.Join(root, sandboxDockerBootRelativePath)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"registry_mirror":true,"later":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	b, ok, err := readSandboxDockerBoot(root)
	if !ok || err != nil || !b.RegistryMirror {
		t.Fatalf("file: %+v ok %v err %v", b, ok, err)
	}
	if err := os.WriteFile(p, []byte(`{`), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readSandboxDockerBoot(root); err == nil {
		t.Fatal("a broken file read as no Docker")
	}
}

func TestAFailedDockerStartStopsDockerd(t *testing.T) {
	// A dockerd that never answers is stopped, and docker_start can be
	// asked again instead of answering "already started".
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pid")
	dockerd := filepath.Join(dir, "dockerd")
	if err := os.WriteFile(dockerd, []byte("#!/bin/sh\necho $$ > "+pidFile+"\nexec sleep 60\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	s := newSandboxServer(t.TempDir(), t.TempDir(), -1, execRunner{uid: -1}, slog.New(slog.DiscardHandler))
	e := s.docker
	e.find = func() string { return dockerd }
	e.prepare = func(*slog.Logger, bool) error { return nil }
	e.socket, e.configPath, e.logPath = filepath.Join(dir, "none.sock"), filepath.Join(dir, "daemon.json"), filepath.Join(dir, "dockerd.log")
	e.mu.Lock()
	_, err := e.startLocked(context.Background(), s, false, 500*time.Millisecond)
	e.mu.Unlock()
	if err == nil || e.started {
		t.Fatalf("start = %v, started %v; want a failure with started false", err, e.started)
	}
	raw, rerr := os.ReadFile(pidFile)
	if rerr != nil {
		t.Fatal(rerr)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(raw)))
	if pid <= 0 || syscall.Kill(pid, 0) == nil {
		t.Fatalf("dockerd (pid %d) still runs after a failed start", pid)
	}
}

func TestADockerdWhoseChildHoldsItsOutputStillEnds(t *testing.T) {
	// containerd can inherit dockerd's stdout and outlive it. The start
	// must still see dockerd exit instead of waiting for EOF forever.
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child")
	dockerd := filepath.Join(dir, "dockerd")
	script := "#!/bin/sh\nsetsid sh -c 'echo $$ > " + pidFile + "; exec sleep 30' &\nsleep 0.2\nexit 1\n"
	if err := os.WriteFile(dockerd, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if raw, err := os.ReadFile(pidFile); err == nil {
			if pid, _ := strconv.Atoi(strings.TrimSpace(string(raw))); pid > 0 {
				_ = syscall.Kill(pid, syscall.SIGKILL)
			}
		}
	})
	s := newSandboxServer(t.TempDir(), t.TempDir(), -1, execRunner{uid: -1}, slog.New(slog.DiscardHandler))
	e := s.docker
	e.find = func() string { return dockerd }
	e.prepare = func(*slog.Logger, bool) error { return nil }
	e.socket, e.configPath, e.logPath = filepath.Join(dir, "none.sock"), filepath.Join(dir, "daemon.json"), filepath.Join(dir, "dockerd.log")
	done := make(chan error, 1)
	go func() {
		e.mu.Lock()
		defer e.mu.Unlock()
		_, err := e.startLocked(context.Background(), s, false, 20*time.Second)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "exited before it was ready") {
			t.Fatalf("start = %v, want dockerd exited before it was ready", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the start waited on output a child of dockerd still holds")
	}
}

// fakeDockerd serves /_ping and /version on a unix socket.
func fakeDockerd(t *testing.T) string {
	t.Helper()
	//nolint:forbidigo // a test socket: t.TempDir is too long for a unix path on macOS
	dir, err := os.MkdirTemp("", "dk")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/_ping", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("OK")) })
	mux.HandleFunc("/version", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"Version":"29.10.1"}`)) })
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return sock
}

func TestDockerAwaitReady(t *testing.T) {
	e := &dockerEngine{socket: fakeDockerd(t)}
	version, err := e.awaitReady(context.Background(), make(chan struct{}))
	if err != nil || version != "29.10.1" {
		t.Fatalf("ready = %q, %v", version, err)
	}

	e = &dockerEngine{socket: filepath.Join(t.TempDir(), "none.sock")}
	exited := make(chan struct{})
	close(exited)
	if _, err := e.awaitReady(context.Background(), exited); err == nil || !strings.Contains(err.Error(), "exited") {
		t.Fatalf("exited dockerd: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := e.awaitReady(ctx, make(chan struct{})); err == nil || !strings.Contains(err.Error(), "did not answer") {
		t.Fatalf("silent dockerd: %v", err)
	}
}

func TestTailFileKeepsTheEnd(t *testing.T) {
	p := filepath.Join(t.TempDir(), "log")
	//nolint:forbidigo // a test file
	if err := os.WriteFile(p, []byte("first line\n"+strings.Repeat("x", 50)+"\nlast  line\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := tailFile(p, 13); got != "x last line" {
		t.Fatalf("tail = %q", got)
	}
	if got := tailFile(filepath.Join(t.TempDir(), "missing"), 10); got != "" {
		t.Fatalf("missing = %q", got)
	}
}
