package main_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// devSandbox adds a session's create and close and one background command
// to syncSandbox.
type devSandbox struct {
	*syncSandbox
	mu      sync.Mutex
	create  api.CreateSandboxRequest
	command []string
	workdir string
	signals []string
	closed  bool
	// noUbuntu refuses the ubuntu preset, as a platform without its image does.
	noUbuntu bool
	exited   chan struct{}
	exitCode int
	// onTerm runs before a TERM ends the command.
	onTerm func()
}

func (d *devSandbox) handle(w http.ResponseWriter, r *http.Request) {
	d.mu.Lock()
	defer d.mu.Unlock()
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/v1/sandboxes":
		d.create = api.CreateSandboxRequest{}
		if err := json.NewDecoder(r.Body).Decode(&d.create); err != nil {
			d.t.Errorf("create: %v", err)
		}
		if d.noUbuntu && d.create.Preset == api.SandboxPresetUbuntu {
			api.WriteProblem(w, api.ErrSandboxUnsupported("preset", "the Ubuntu sandbox is not available on this platform yet"))
			return
		}
		// The API names no preset for the caller.
		if d.create.Preset == "" && d.create.Template == "" {
			api.WriteProblem(w, api.ErrValidation("preset must be one of codex, opencode, claude-code, or name an image"))
			return
		}
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(api.Sandbox{ID: commandSandboxID, State: "requested"})
	case r.Method == http.MethodDelete && r.URL.Path == commandSandbox:
		d.closed = true
		_ = json.NewEncoder(w).Encode(api.Sandbox{ID: commandSandboxID, State: "closed"})
	case r.Method == http.MethodPost && r.URL.Path == commandSandbox+"/exec":
		var req struct {
			Cmd     []string `json:"cmd"`
			Workdir string   `json:"workdir"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			d.t.Errorf("exec: %v", err)
		}
		d.command, d.workdir = req.Cmd, req.Workdir
		_ = json.NewEncoder(w).Encode(sandboxproto.Command{Handle: commandHandle, Argv: req.Cmd, Running: true})
	case r.Method == http.MethodGet && r.URL.Path == commandSandbox+"/exec/"+commandHandle:
		d.output(w, r)
	case r.Method == http.MethodDelete && r.URL.Path == commandSandbox+"/exec/"+commandHandle:
		d.signals = append(d.signals, r.URL.Query().Get("signal"))
		if d.onTerm != nil {
			d.onTerm()
		}
		close(d.exited)
		_, _ = w.Write([]byte("{}"))
	default:
		d.mu.Unlock()
		defer d.mu.Lock()
		d.syncSandbox.handle(w, r)
	}
}

// output answers one waiting read: a first line, then the exit.
func (d *devSandbox) output(w http.ResponseWriter, r *http.Request) {
	out := sandboxproto.ExecOutput{WaitedFor: sandboxproto.ExecWaitOutput, StdoutOffset: 8}
	out.Handle, out.Running = commandHandle, true
	if r.URL.Query().Get("stdout_offset") == "0" {
		out.Stdout = []byte("running\n")
	} else {
		d.mu.Unlock()
		select {
		case <-d.exited:
			out.Running, out.ExitCode = false, &d.exitCode
		case <-r.Context().Done():
		}
		d.mu.Lock()
	}
	_ = json.NewEncoder(w).Encode(out)
}

func devFixture(t *testing.T, localFiles map[string]string) (d *devSandbox, local, remote string, run func(...string) <-chan int, cancel func(), stdout, stderr *lockedBuffer) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	local, remote = t.TempDir(), t.TempDir()
	writeFiles(t, local, localFiles)
	root, err := os.OpenRoot(remote)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	d = &devSandbox{syncSandbox: &syncSandbox{t: t, root: root, watchEvents: make(chan string, 8)}, exited: make(chan struct{})}
	commandSandboxCLI(t, d.handle)
	stdout, stderr = &lockedBuffer{}, &lockedBuffer{}
	*main.OsStdout, *main.OsStderr = stdout, stderr
	ctx, stop := context.WithCancel(context.Background())
	t.Cleanup(stop)
	main.SetSandboxSyncWatchForTest(t, ctx, nil)
	run = func(extra ...string) <-chan int {
		done := make(chan int, 1)
		go func() {
			done <- main.Run(append([]string{"sandbox", "dev", local, "--to", "/workspace/app"}, extra...))
		}()
		return done
	}
	return d, local, remote, run, stop, stdout, stderr
}

func devExit(t *testing.T, done <-chan int, stderr *lockedBuffer) int {
	t.Helper()
	select {
	case code := <-done:
		return code
	case <-time.After(20 * time.Second):
		t.Fatalf("sandbox dev did not end: %s", stderr)
		return -1
	}
}

func devWait(t *testing.T, what string, stderr *lockedBuffer, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); !cond(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s: %s", what, stderr)
		}
	}
}

// TestSandboxDevCommandExits: dev starts a session, sends the directory,
// streams the command, answers its exit code, brings its files down and
// closes the session.
func TestSandboxDevCommandExits(t *testing.T) {
	d, local, remote, run, _, stdout, stderr := devFixture(t, map[string]string{"a.txt": "a"})
	d.exitCode = 3
	done := run("--", "npm", "test")
	devWait(t, "the command's output", stderr, func() bool { return stdout.String() == "running\n" })
	if got, err := os.ReadFile(filepath.Join(remote, "app/a.txt")); err != nil || string(got) != "a" {
		t.Fatalf("the command started before the directory arrived: %q %v", got, err)
	}
	// An edit saved while the command runs reaches the sandbox.
	writeFiles(t, local, map[string]string{"b.txt": "b"})
	devWait(t, "the edit", stderr, func() bool { got, _ := os.ReadFile(filepath.Join(remote, "app/b.txt")); return string(got) == "b" })
	writeFiles(t, remote, map[string]string{"app/report.txt": "passed"})
	close(d.exited)
	if code := devExit(t, done, stderr); code != 3 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if got, err := os.ReadFile(filepath.Join(local, "report.txt")); err != nil || string(got) != "passed" {
		t.Fatalf("the command's file did not come down: %q %v", got, err)
	}
	if !d.closed || d.create.Preset != api.SandboxPresetUbuntu || strings.Join(d.command, " ") != "npm test" || d.workdir != "/workspace/app" {
		t.Fatalf("closed %t, created %+v, ran %q in %q", d.closed, d.create, d.command, d.workdir)
	}
	if stdout.String() != "running\n" {
		t.Fatalf("stdout holds more than the command's output: %q", stdout)
	}
}

// TestSandboxDevInterrupted: Ctrl-C stops the command before the last
// sync, which carries what the command wrote while stopping.
// TestSandboxDevWithoutUbuntu: where the platform has no Ubuntu image, the
// default gives way to the standard preset, and one asked for does not.
func TestSandboxDevWithoutUbuntu(t *testing.T) {
	d, _, _, run, _, _, stderr := devFixture(t, map[string]string{"a.txt": "a"})
	d.noUbuntu = true
	close(d.exited)
	if code := devExit(t, run("--preset", "ubuntu", "--", "true"), stderr); code == 0 || !strings.Contains(stderr.String(), "not available") {
		t.Fatalf("an ubuntu session asked for: %d %s", code, stderr)
	}
	if code := devExit(t, run("--", "true"), stderr); code != 0 || d.create.Preset != api.AgentPresetCodex || !d.closed {
		t.Fatalf("%d, preset %q, closed %t: %s", code, d.create.Preset, d.closed, stderr)
	}
}

func TestSandboxDevInterrupted(t *testing.T) {
	d, local, remote, run, cancel, stdout, stderr := devFixture(t, map[string]string{"a.txt": "a"})
	d.onTerm = func() { writeFiles(t, remote, map[string]string{"app/saved.txt": "on the way out"}) }
	done := run("--", "server")
	devWait(t, "the command", stderr, func() bool { return stdout.String() == "running\n" })
	cancel()
	if code := devExit(t, done, stderr); code != 0 || !d.closed || strings.Join(d.signals, " ") != "TERM" {
		t.Fatalf("exit %d, closed %t, signals %v: %s", code, d.closed, d.signals, stderr)
	}
	if got, err := os.ReadFile(filepath.Join(local, "saved.txt")); err != nil || string(got) != "on the way out" {
		t.Fatalf("saved.txt = %q %v", got, err)
	}
}

// TestSandboxDevKeepsUnsyncedSession: a last sync that conflicts leaves
// the session running and says how to go on.
func TestSandboxDevKeepsUnsyncedSession(t *testing.T) {
	d, local, remote, run, cancel, stdout, stderr := devFixture(t, map[string]string{"a.txt": "a"})
	d.onTerm = func() {
		writeFiles(t, remote, map[string]string{"app/a.txt": "theirs"})
		writeFiles(t, local, map[string]string{"a.txt": "mine"})
	}
	done := run("--", "server")
	devWait(t, "the command", stderr, func() bool { return stdout.String() == "running\n" })
	cancel()
	if code := devExit(t, done, stderr); code != 1 || d.closed || !strings.Contains(stderr.String(), "gregale sandbox session sync "+commandSandboxID) {
		t.Fatalf("exit %d, closed %t: %s", code, d.closed, stderr)
	}
	if got, _ := os.ReadFile(filepath.Join(local, "a.txt")); string(got) != "mine" {
		t.Fatalf("a.txt = %q", got)
	}
}

// TestSandboxDevExistingSession: --session starts and closes nothing.
func TestSandboxDevExistingSession(t *testing.T) {
	d, _, remote, run, cancel, _, stderr := devFixture(t, map[string]string{"a.txt": "a"})
	done := run("--session", commandSandboxID)
	devWait(t, "the watch", stderr, func() bool { return strings.Contains(stderr.String(), "Press Ctrl-C") })
	cancel()
	if code := devExit(t, done, stderr); code != 0 || d.closed || d.create.Preset != "" {
		t.Fatalf("exit %d, closed %t, created %+v: %s", code, d.closed, d.create, stderr)
	}
	if _, err := os.Stat(filepath.Join(remote, "app/a.txt")); err != nil {
		t.Fatal(err)
	}
}

// TestSandboxDevManifest: gregale.yaml's dev.sandbox block names the program
// and the session's shape; flags win over it.
func TestSandboxDevManifest(t *testing.T) {
	const manifest = "dev:\n  sandbox:\n    command: npm ci && npm test\n    to: /workspace/app\n    preset: codex\n    network: web\n    ram_mb: 1024\n"
	for _, tc := range []struct {
		name    string
		args    []string
		command string
		preset  string
		ram     int
	}{
		{name: "defaults", command: "sh -c npm ci && npm test", preset: "codex", ram: 1024},
		{name: "flags win", args: []string{"--preset", "ubuntu", "--ram-mb", "512", "--", "make"}, command: "make", preset: "ubuntu", ram: 512},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, _, _, run, _, stdout, stderr := devFixture(t, map[string]string{"gregale.yaml": manifest})
			done := run(tc.args...)
			devWait(t, "the command", stderr, func() bool { return stdout.String() == "running\n" })
			close(d.exited)
			if code := devExit(t, done, stderr); code != 0 {
				t.Fatalf("exit %d: %s", code, stderr)
			}
			if got := strings.Join(d.command, " "); got != tc.command || d.create.Preset != tc.preset || d.create.RAMMB != tc.ram ||
				d.create.Network == nil || d.create.Network.Mode != "web" || d.workdir != "/workspace/app" {
				t.Fatalf("ran %q in %q with %+v", got, d.workdir, d.create)
			}
		})
	}
	t.Run("sync only", func(t *testing.T) {
		d, _, _, run, cancel, _, stderr := devFixture(t, map[string]string{"gregale.yaml": manifest})
		done := run("--sync-only")
		devWait(t, "the watch", stderr, func() bool { return strings.Contains(stderr.String(), "Press Ctrl-C") })
		cancel()
		if code := devExit(t, done, stderr); code != 0 || len(d.command) != 0 {
			t.Fatalf("exit %d, ran %q: %s", code, d.command, stderr)
		}
	})
}

func TestSandboxDevRefusesBadManifest(t *testing.T) {
	d, _, _, run, _, _, stderr := devFixture(t, map[string]string{"gregale.yaml": "dev:\n  sandbox:\n    ports: [70000]\n"})
	if code := devExit(t, run("--sync-only"), stderr); code == 0 || !strings.Contains(stderr.String(), "70000 is not a port") {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	if d.create.Preset != "" {
		t.Error("a session was started")
	}
}

func TestSandboxDevRefusesOptions(t *testing.T) {
	_, _, _, run, _, _, stderr := devFixture(t, nil)
	for _, args := range [][]string{
		{"--session", "nope"},
		{"--session", commandSandboxID, "--ram-mb", "512"},
		{"--port", "0"},
		{"--to", "/etc"},
		{"--on-conflict", "guess"},
		{"--preset", "codex", "--template", "t"},
		{"--"},
		{"--sync-only", "--", "make"},
	} {
		if code := devExit(t, run(args...), stderr); code == 0 {
			t.Errorf("%v was accepted", args)
		}
	}
}
