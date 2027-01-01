// adr: 20261023115741 — help under a noun follows the capability of the
// command the path runs, not the capability of the noun's own command.
package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// `gregale sandbox` runs code runs on its own and holds sandbox sessions,
// which belong to another capability. An account with sessions and without
// code runs (the Free plan in the sandbox beta) got `unknown command
// "sandbox"` for every help request under the noun.
func TestSandboxHelpWithCodeRunsHidden(t *testing.T) {
	runs, sessions := main.CliPathCapability("runs"), main.CliPathCapability("sandbox-sessions")
	if runs == "" || sessions == "" || runs == sessions {
		t.Fatalf("capabilities of runs and sandbox-sessions = %q, %q; want two different ones", runs, sessions)
	}
	api := &capabilitiesAPI{}
	server := httptest.NewServer(api)
	defer server.Close()
	clearCapabilityReleaseAll(t)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	t.Setenv("FAAS_COMPLETION_CACHE_PATH", filepath.Join(t.TempDir(), "cache.json"))
	api.setHidden(runs)

	for _, args := range [][]string{
		{"sandbox", "--help"},
		{"sandbox"},
		{"help", "sandbox"},
		{"sandbox", "session", "--help"},
		{"sandbox", "session", "create", "--help"},
	} {
		_, stdout, stderr := runCLI(t, args...)
		out := stdout + stderr
		if strings.Contains(out, "unknown command") {
			t.Errorf("gregale %s = unknown command, want help:\n%s", strings.Join(args, " "), out)
		}
		if !strings.Contains(out, "session") {
			t.Errorf("gregale %s does not mention sessions:\n%s", strings.Join(args, " "), out)
		}
	}

	// A verb of the hidden command stays unknown under the noun.
	for _, args := range [][]string{{"sandbox", "list", "--help"}, {"help", "sandbox", "list"}} {
		if code, stdout, stderr := runCLI(t, args...); code == 0 || !strings.Contains(stderr, "unknown command") || strings.Contains(stdout, "List runs") {
			t.Errorf("gregale %s with code runs hidden = %d %q %q, want unknown command", strings.Join(args, " "), code, stdout, stderr)
		}
	}

	// With both hidden the noun is unknown, as before.
	api.setHidden(runs, sessions)
	t.Setenv("FAAS_COMPLETION_CACHE_PATH", filepath.Join(t.TempDir(), "cache.json"))
	for _, args := range [][]string{{"sandbox", "session", "--help"}, {"sandbox", "session", "create", "--help"}} {
		if code, _, stderr := runCLI(t, args...); code == 0 || !strings.Contains(stderr, "unknown command") {
			t.Errorf("gregale %s with sessions hidden = %d %q, want unknown command", strings.Join(args, " "), code, stderr)
		}
	}
}

// exec on a session that paused (its idle timeout, or `session pause`)
// answered "resume the sandbox before using its workspace" while the SDKs
// resume on their own. It resumes, says so on stderr, and runs.
func TestSandboxSessionExecResumesAPausedSession(t *testing.T) {
	var resumed atomic.Bool
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == commandSandbox:
			if resumed.Load() {
				_ = json.NewEncoder(w).Encode(api.Sandbox{ID: commandSandboxID, Token: "resumed-token", State: "ready"})
				return
			}
			_ = json.NewEncoder(w).Encode(api.Sandbox{ID: commandSandboxID, State: "paused"})
		case r.Method == http.MethodPost && r.URL.Path == commandSandbox+"/resume":
			resumed.Store(true)
			_ = json.NewEncoder(w).Encode(api.Sandbox{ID: commandSandboxID, State: "resuming"})
		case r.Method == http.MethodPost && r.URL.Path == commandSandbox+"/exec":
			if !resumed.Load() || r.Header.Get("Authorization") != "Bearer resumed-token" {
				t.Errorf("exec before the resume, or without the resumed session's token")
			}
			_ = json.NewEncoder(w).Encode(api.SandboxForegroundExecResult{Stdout: "hi\n"})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	})
	if code := main.Run([]string{"sandbox", "session", "exec", commandSandboxID, "--", "echo", "hi"}); code != 0 {
		t.Fatalf("exec on a paused session = %d: %s %s", code, stdout, stderr)
	}
	if stdout.String() != "hi\n" || !strings.Contains(stderr.String(), "is paused; resuming it") {
		t.Fatalf("stdout = %q, stderr = %q", stdout, stderr)
	}

	// --no-resume keeps the refusal, and the session paused.
	resumed.Store(false)
	stdout.Reset()
	stderr.Reset()
	if code := main.Run([]string{"sandbox", "session", "exec", commandSandboxID, "--no-resume", "--", "echo", "hi"}); code == 0 || resumed.Load() ||
		!strings.Contains(stderr.String(), "session resume "+commandSandboxID) {
		t.Fatalf("exec --no-resume on a paused session = %d, resumed %v: %s", code, resumed.Load(), stderr)
	}
}

// Only `exec` resumed a paused session; logs, services, files and the other
// session commands answered "run `gregale sandbox session resume` first".
// They resume too, say so on stderr, and reach the session only afterwards.
func TestSandboxSessionCommandsResumeAPausedSession(t *testing.T) {
	var resumed atomic.Bool
	var early atomic.Int32
	_, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == commandSandbox:
			if resumed.Load() {
				_ = json.NewEncoder(w).Encode(api.Sandbox{ID: commandSandboxID, Token: "resumed-token", State: "ready"})
				return
			}
			_ = json.NewEncoder(w).Encode(api.Sandbox{ID: commandSandboxID, State: "paused"})
		case r.Method == http.MethodPost && r.URL.Path == commandSandbox+"/resume":
			resumed.Store(true)
			_ = json.NewEncoder(w).Encode(api.Sandbox{ID: commandSandboxID, State: "resuming"})
		default:
			// The session's own data routes: reached only once it runs again.
			if !resumed.Load() || r.Header.Get("Authorization") != "Bearer resumed-token" {
				early.Add(1)
			}
			_, _ = w.Write([]byte(`{"exited":true}`))
		}
	})
	_ = main.Run([]string{"sandbox", "session", "logs", commandSandboxID, commandHandle})
	if !resumed.Load() || early.Load() != 0 || !strings.Contains(stderr.String(), "Resuming sandbox "+commandSandboxID) {
		t.Fatalf("logs on a paused session: resumed %v, calls before the resume %d, stderr %q", resumed.Load(), early.Load(), stderr)
	}
}
