package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentpresets"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const testClaudeOAuth = "https://claude.com/cai/oauth/authorize?response_type=code&code_challenge_method=S256&code_challenge=sample&state=sample&redirect_uri=https%3A%2F%2Fplatform.claude.com%2Foauth%2Fcode%2Fcallback"

func TestSandboxClaudeLoginURL(t *testing.T) {
	for _, test := range []struct {
		name, terminal, want string
	}{
		{"official URL", "Open " + testClaudeOAuth + "\r\n", testClaudeOAuth},
		{"colored hyperlink", "\x1b]8;;" + testClaudeOAuth + "\x1b\\\x1b[1m" + testClaudeOAuth + "\x1b[0m\x1b]8;;\x1b\\\r\n", testClaudeOAuth},
		{"partial chunk", testClaudeOAuth, ""},
		{"lookalike host", strings.Replace(testClaudeOAuth, "claude.com/", "claude.com.example.org/", 1) + "\n", ""},
		{"credential in URL", strings.Replace(testClaudeOAuth, "//claude", "//foo:bar@claude", 1) + "\n", ""},
		{"unexpected callback", strings.Replace(testClaudeOAuth, "platform.claude.com", "example.org", 1) + "\n", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := sandboxClaudeLoginURL([]byte(test.terminal)); got != test.want {
				t.Fatalf("got %q, want %q", got, test.want)
			}
		})
	}
}

func TestSandboxTerminalReusesPublicCheckout(t *testing.T) {
	git, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is unavailable")
	}
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash is unavailable")
	}
	const repository = "gregale-test/terminal"
	const repoURL = "https://github.com/" + repository + ".git"
	source, checkout, bin := t.TempDir(), t.TempDir(), t.TempDir()
	env := append(os.Environ(),
		"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_ALLOW_PROTOCOL=file", "GIT_CONFIG_COUNT=1",
		"GIT_CONFIG_KEY_0=url.file://"+source+".insteadOf", "GIT_CONFIG_VALUE_0="+repoURL,
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	run := func(dir, program string, args ...string) (string, error) {
		cmd := exec.CommandContext(t.Context(), program, args...)
		cmd.Dir, cmd.Env = dir, env
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	mustRun := func(dir, program string, args ...string) string {
		t.Helper()
		out, err := run(dir, program, args...)
		if err != nil {
			t.Fatalf("%s %v: %v: %s", program, args, err, out)
		}
		return out
	}
	for name, script := range map[string]string{"node": "exit 0", "claude": "echo launched"} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	mustRun(source, git, "init", "-q", "-b", "main")
	if err := os.WriteFile(filepath.Join(source, "work.txt"), []byte("initial\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	mustRun(source, git, "add", "work.txt")
	mustRun(source, git, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "-qm", "initial")
	launch := func(dir, repo, ref string) (string, error) {
		return run(dir, bash, "-c", sandboxClaudeShell, "claude", repo, ref)
	}
	if out, err := launch(checkout, repository, "release"); err == nil || !strings.Contains(out, "couldn't find remote ref release") {
		t.Fatalf("missing ref: %v: %s", err, out)
	}
	if origin := mustRun(checkout, git, "config", "--local", "--get", "remote.origin.url"); origin != repoURL {
		t.Fatalf("saved origin = %q", origin)
	}
	mustRun(source, git, "branch", "release")
	if out, err := launch(checkout, repository, "release"); err != nil || !strings.HasSuffix(out, "launched") {
		t.Fatalf("retry: %v: %s", err, out)
	}
	mustRun(source, git, "branch", "-D", "release")
	file := filepath.Join(checkout, "work.txt")
	if err := os.WriteFile(file, []byte("local edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := launch(checkout, repository, "release"); err != nil || out != "launched" {
		t.Fatalf("reopen: %v: %s", err, out)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "local edit\n" {
		t.Fatalf("reopen changed the file: %q, %v", data, err)
	}
	mustRun(checkout, git, "-c", "user.name=Test", "-c", "user.email=test@example.invalid", "commit", "--allow-empty", "-qm", "different HEAD")
	head := mustRun(checkout, git, "rev-parse", "HEAD")
	if out, err := launch(checkout, repository, "release"); err == nil ||
		!strings.Contains(out, "HEAD differs from the commit recorded for --ref release") || strings.Contains(out, "launched") {
		t.Fatalf("different HEAD: %v: %s", err, out)
	}
	if got := mustRun(checkout, git, "rev-parse", "HEAD"); got != head {
		t.Fatalf("failed reopen changed HEAD from %s to %s", head, got)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "local edit\n" {
		t.Fatalf("failed reopen changed the file: %q, %v", data, err)
	}
	if out, err := launch(checkout, "gregale-test/different", "release"); err == nil || !strings.Contains(out, "different Git origin") {
		t.Fatalf("different origin: %v: %s", err, out)
	}
	unpinned := t.TempDir()
	for range 2 {
		if out, err := launch(unpinned, repository, ""); err != nil || !strings.HasSuffix(out, "launched") {
			t.Fatalf("unpinned checkout: %v: %s", err, out)
		}
	}
}

func TestSandboxTerminalLaunchDetachAndResume(t *testing.T) {
	const id = "sandbox-test"
	const handle = "c123456789abcdef0"
	base := "/v1/sandboxes/" + id
	sent := make(chan []byte, 1)
	timeouts := make(chan int64, 3)
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		httpPath := r.URL.Path
		switch httpPath {
		case base:
			if r.Header.Get("Authorization") != "Bearer account" {
				t.Error("refresh used the wrong credential")
			}
			until := time.Now().Add(10 * time.Minute)
			_ = json.NewEncoder(w).Encode(api.Sandbox{ID: id, State: "ready", Token: "sandbox", TokenExpiresAt: &until})
		case base + "/exec":
			if r.Header.Get("Authorization") != "Bearer sandbox" {
				t.Error("PTY start used the wrong credential")
			}
			var request struct {
				Cmd        []string
				Env        map[string]string
				Workdir    string
				Rows, Cols int
				Background bool
				TTY        bool
				Timeout    int64 `json:"timeout_ms"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Error(err)
			}
			if !request.Background || !request.TTY || request.Workdir != "/workspace" ||
				request.Rows != 27 || request.Cols != 96 || request.Env["DISABLE_AUTOUPDATER"] != "1" ||
				len(request.Cmd) != 6 || request.Cmd[4] != "octocat/Hello-World" || request.Cmd[5] != "master" {
				t.Errorf("unexpected terminal startup request: %+v", request)
			}
			timeouts <- request.Timeout
			if request.Timeout > 300_000 {
				api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeAgentLimit, "Sandbox limit reached", "command timeout").WithLimit(300_000, request.Timeout))
				return
			}
			_ = json.NewEncoder(w).Encode(sandboxproto.Command{Handle: handle, TTY: true, Running: true})
		case base + "/exec/" + handle + "/input":
			var input sandboxTerminalInput
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Error(err)
			}
			sent <- input.Data
			_ = json.NewEncoder(w).Encode(sandboxproto.Command{Handle: handle, TTY: true, Running: true})
		case base + "/exec/" + handle:
			command := sandboxproto.Command{Handle: handle, TTY: true}
			out := sandboxproto.ExecOutput{Command: command, StdoutOffset: 12}
			if r.URL.Query().Get("stdout_offset") == "0" {
				out.Stdout = []byte("same session")
			} else if r.URL.Query().Get("stdout_offset") != "12" {
				t.Error("output was polled with an incorrect offset")
			}
			_ = json.NewEncoder(w).Encode(out)
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer apiSrv.Close()
	ctx := context.Background()
	client := api.NewClient(apiSrv.URL, "account")
	preset, _ := agentpresets.Lookup(api.AgentPresetClaudeCode)
	start, err := startSandboxTerminal(ctx, client, api.Sandbox{ID: id, State: "queued"}, preset,
		sandboxTerminalInput{Rows: 27, Cols: 96}, 1500, "octocat/Hello-World", "master", "/workspace")
	if err != nil {
		t.Fatal(err)
	}
	if len(timeouts) != 2 {
		t.Fatalf("terminal starts = %d, want 2", len(timeouts))
	}
	if initial, negotiated := <-timeouts, <-timeouts; initial != 1_500_000 || negotiated != 300_000 {
		t.Fatalf("terminal timeouts = %d then %d", initial, negotiated)
	}
	if err := relaySandboxInput(ctx, start, strings.NewReader("abc\x1dignored")); err != nil {
		t.Fatal(err)
	}
	session, err := client.GetSandbox(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	attach := &sandboxTerminal{sandboxSessionConnection: &sandboxSessionConnection{client: client, session: session}, handle: start.handle}
	first, err := attach.read(ctx, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	code, err := followSandboxTerminal(ctx, attach, first, &output, nil)
	if code != 0 || err != nil || output.String() != "same session" {
		t.Fatalf("code=%d err=%v output=%q", code, err, output.String())
	}
	select {
	case data := <-sent:
		if string(data) != "abc" {
			t.Errorf("forwarded detach sequence: %q", data)
		}
	default:
		t.Error("no input reached the sandbox")
	}
}
