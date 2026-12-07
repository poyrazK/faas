package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
