package main_test

// adr: 20261230150000 — Remote Control keeps the session awake up to a spend
// limit, with no quiet time, and any computer finds the one that runs.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

type remoteControlSandbox struct {
	kind, preset string
	running      []sandboxproto.Command
	started      map[string]any
	killed       string
}

func (s *remoteControlSandbox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := "/v1/sandboxes/" + sessionID
	switch {
	case r.URL.Path == path:
		exp := time.Now().Add(10 * time.Minute)
		_ = json.NewEncoder(w).Encode(api.Sandbox{ID: sessionID, State: "ready", Kind: s.kind, Preset: s.preset, RAMMB: 1024, Token: "sbx", TokenExpiresAt: &exp})
	case r.URL.Path == path+"/exec" && r.Method == http.MethodGet:
		_ = json.NewEncoder(w).Encode(sandboxproto.ExecList{Commands: s.running})
	case r.URL.Path == path+"/exec" && r.Method == http.MethodPost:
		_ = json.NewDecoder(r.Body).Decode(&s.started)
		_ = json.NewEncoder(w).Encode(sandboxproto.Command{Handle: "c0123456789abcdef", Running: true, TTY: true})
	case strings.HasPrefix(r.URL.Path, path+"/exec/") && r.Method == http.MethodDelete:
		s.killed = strings.TrimPrefix(r.URL.Path, path+"/exec/")
		_, _ = w.Write([]byte("{}"))
	default:
		http.NotFound(w, r)
	}
}

func TestSandboxRemoteControl(t *testing.T) {
	other := sandboxproto.Command{Handle: "caaaaaaaaaaaaaaaa", Running: true, Argv: []string{"npm", "test"}}
	server := sandboxproto.Command{Handle: "cbbbbbbbbbbbbbbbb", Running: true, Argv: []string{"/bin/bash", "-c", "x", "gregale-remote-control", "n"}}
	ended := server
	ended.Running = false
	for _, tc := range []struct {
		name         string
		kind, preset string
		running      []sandboxproto.Command
		cents        int64
		handle, err  string
		starts       bool
	}{
		{"starts", "persistent", "claude-code", []sandboxproto.Command{other, ended}, 500, "c0123456789abcdef", "", true},
		{"finds the running one", "persistent", "claude-code", []sandboxproto.Command{other, server}, 0, server.Handle, "", false},
		{"needs a limit", "persistent", "claude-code", nil, 0, "", "--spend-limit", false},
		{"needs a persistent sandbox", "ephemeral", "claude-code", nil, 500, "", "persistent", false},
		{"needs Claude Code", "persistent", "ubuntu", nil, 500, "", "claude-code", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			guest := &remoteControlSandbox{kind: tc.kind, preset: tc.preset, running: tc.running}
			srv := httptest.NewServer(guest)
			defer srv.Close()
			handle, err := main.OpenSandboxRemoteControl(context.Background(), srv.URL, sessionID, tc.cents)
			if handle != tc.handle || (err == nil) != (tc.err == "") || (err != nil && !strings.Contains(err.Error(), tc.err)) {
				t.Fatalf("got %q, %v", handle, err)
			}
			if (guest.started != nil) != tc.starts {
				t.Fatalf("started = %v", guest.started)
			}
			if tc.starts {
				awake, _ := guest.started["keep_awake"].(map[string]any)
				if awake["spend_limit_cents"] != float64(500) || awake["quiet_ms"] != nil || guest.started["timeout_ms"] != float64(0) {
					t.Fatalf("start = %v", guest.started)
				}
			}
		})
	}
}

func TestStopSandboxRemoteControl(t *testing.T) {
	guest := &remoteControlSandbox{kind: "persistent", preset: "claude-code", running: []sandboxproto.Command{
		{Handle: "caaaaaaaaaaaaaaaa", Running: true, Argv: []string{"watch", "pgrep", "-f", "x", "gregale-remote-control"}},
		{Handle: "cbbbbbbbbbbbbbbbb", Running: true, Argv: []string{"/bin/bash", "-c", "x", "gregale-remote-control", "n"}},
	}}
	srv := httptest.NewServer(guest)
	defer srv.Close()
	if code := main.StopSandboxRemoteControl(context.Background(), srv.URL, sessionID); code != 0 || guest.killed != "cbbbbbbbbbbbbbbbb" {
		t.Fatalf("exit %d, stopped %q", code, guest.killed)
	}
}

func TestParseSandboxRemoteControl(t *testing.T) {
	for _, tc := range []struct {
		args []string
		ok   bool
	}{
		{[]string{"start", sessionID, "--spend-limit", "5", "--folder", "/workspace/app"}, true},
		{[]string{"start", sessionID}, true}, // goes back to a running one
		{[]string{"stop", sessionID}, true},
		{[]string{sessionID}, false},
		{[]string{"stop", sessionID, "--spend-limit", "5"}, false},
		{[]string{"start", sessionID, "--folder", "/etc"}, false},
		{[]string{"start", "x"}, false},
		{nil, false},
	} {
		if err := main.ParseSandboxRemoteControl(tc.args); (err == nil) != tc.ok {
			t.Errorf("%v: %v", tc.args, err)
		}
	}
}

// The preset's traffic setting and an API key both keep Remote Control from
// starting, so the shell must clear them before it runs Claude Code.
func TestSandboxRemoteControlShell(t *testing.T) {
	script := main.SandboxRemoteControlShell
	for _, name := range []string{"CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC", "ANTHROPIC_API_KEY", "ANTHROPIC_BASE_URL"} {
		if at := strings.Index(script, name); at < 0 || at > strings.Index(script, "claude remote-control") {
			t.Errorf("%s is not cleared first", name)
		}
	}
	if out, err := exec.Command("bash", "-n", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}
