package main_test

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const (
	handoffID    = "0f7d3b52-6d0c-4c7e-9b51-2f0f6f0a1c11"
	handoffOlder = "0f7d3b52-6d0c-4c7e-9b51-2f0f6f0a1c12"
)

// handoffSandbox is devSandbox whose foreground commands really run, in a
// guest made of two directories: /workspace and the user's home.
type handoffSandbox struct {
	*devSandbox
	remote, home string
	creates      []api.CreateSandboxRequest
	// persistentLimit refuses persistent sessions with this plan limit.
	persistentLimit *int64
	parts           int
	failParts       int
	failReads       int
	failPlace       bool
	requests        int
}

func (h *handoffSandbox) handle(w http.ResponseWriter, r *http.Request) {
	h.requests++
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/v1/sandboxes":
		body, _ := io.ReadAll(r.Body)
		var req api.CreateSandboxRequest
		if err := json.Unmarshal(body, &req); err != nil {
			h.t.Errorf("create: %v", err)
		}
		h.creates = append(h.creates, req)
		if h.persistentLimit != nil && req.Kind == api.SandboxKindPersistent {
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeAgentLimit, "Sandbox limit reached", "persistent sessions").WithLimit(*h.persistentLimit, 1))
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		h.devSandbox.handle(w, r)
	case r.Method == http.MethodPut && r.URL.Path == commandSandbox+"/files":
		if h.failParts > 0 {
			h.failParts--
			http.Error(w, `{"status":503,"code":"unavailable"}`, http.StatusServiceUnavailable)
			return
		}
		h.parts++
		name := filepath.Join(h.remote, strings.TrimPrefix(r.URL.Query().Get("path"), "/workspace"))
		data, _ := io.ReadAll(r.Body)
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			h.t.Error(err)
		}
		if err := os.WriteFile(name, data, 0o600); err != nil {
			h.t.Error(err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("{}"))
	case r.Method == http.MethodGet && r.URL.Path == commandSandbox+"/files" && strings.Contains(r.URL.Query().Get("path"), "handoff-"):
		if h.failReads > 0 {
			h.failReads--
			http.Error(w, `{"status":503,"code":"unavailable"}`, http.StatusServiceUnavailable)
			return
		}
		http.ServeFile(w, r, filepath.Join(h.remote, strings.TrimPrefix(r.URL.Query().Get("path"), "/workspace")))
	case r.Method == http.MethodPost && r.URL.Path == commandSandbox+"/exec":
		var req struct {
			Cmd []string `json:"cmd"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			h.t.Errorf("exec: %v", err)
		}
		argv := []string{}
		for i, arg := range req.Cmd {
			if i > 2 && strings.HasPrefix(arg, "/workspace") {
				arg = filepath.Join(h.remote, strings.TrimPrefix(arg, "/workspace"))
			}
			argv = append(argv, arg)
		}
		if h.failPlace {
			argv[len(argv)-1] = "another-sum"
		}
		cmd := exec.CommandContext(r.Context(), argv[0], argv[1:]...)
		cmd.Env = append(os.Environ(), "HOME="+h.home)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		_ = cmd.Run()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"exit_code": cmd.ProcessState.ExitCode(), "stdout": stdout.String(), "stderr": stderr.String()})
	default:
		h.devSandbox.handle(w, r)
	}
}

type handoffFixture struct {
	*handoffSandbox
	url                  string
	local, conversations string
	stdout, stderr       *lockedBuffer
}

func (f handoffFixture) run(args ...string) int {
	return main.Run(append([]string{"sandbox", "handoff", f.local, "--to", "/workspace/app"}, args...))
}

// writeConversation saves a conversation last used age ago.
func (f handoffFixture) writeConversation(t *testing.T, project, id, data string, age time.Duration) {
	t.Helper()
	name := filepath.Join(f.conversations, project, id+".jsonl")
	if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	when := time.Now().Add(-age)
	if err := os.Chtimes(name, when, when); err != nil {
		t.Fatal(err)
	}
}

func (f handoffFixture) project() string { return main.ClaudeProjectKey(f.local) }

func newHandoffFixture(t *testing.T) handoffFixture {
	t.Helper()
	d, local, remote, _, _, stdout, stderr := devFixture(t, map[string]string{"a.txt": "a"})
	local, err := filepath.EvalSymlinks(local)
	if err != nil {
		t.Fatal(err)
	}
	h := &handoffSandbox{devSandbox: d, remote: remote, home: t.TempDir()}
	server := httptest.NewServer(http.HandlerFunc(h.handle))
	t.Cleanup(server.Close)
	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("CLAUDE_CODE_SESSION_ID", "")
	config := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", config)
	return handoffFixture{handoffSandbox: h, url: server.URL, local: local, conversations: filepath.Join(config, "projects"), stdout: stdout, stderr: stderr}
}

// TestSandboxHandoffSendsTheTask: the files and every complete line of the
// directory's newest conversation reach the sandbox, where Claude Code looks
// for them, and this computer remembers what it sent.
func TestSandboxHandoffSendsTheTask(t *testing.T) {
	f := newHandoffFixture(t)
	main.SetSandboxHandoffPartBytesForTest(t, 512)
	f.failParts = 2 // a part is sent again
	var lines strings.Builder
	for i := range 200 {
		_, _ = fmt.Fprintf(&lines, `{"type":"user","n":"%x"}`+"\n", sha256.Sum256([]byte{byte(i)}))
	}
	lines.WriteString(`{"type":"last-prompt","lastPrompt":"fix the \u001b[31mlogin"}` + "\n")
	whole := lines.String()
	f.writeConversation(t, f.project(), handoffOlder, "{}\n", time.Hour)
	f.writeConversation(t, f.project(), handoffID, whole+`{"type":"half a li`, 0)

	if code := f.run("--send-conversation", "--no-open"); code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr)
	}
	if got, err := os.ReadFile(filepath.Join(f.remote, "app/a.txt")); err != nil || string(got) != "a" {
		t.Fatalf("the files did not arrive: %q %v", got, err)
	}
	placed := filepath.Join(f.home, ".claude/projects/-workspace-app", handoffID+".jsonl")
	if got, err := os.ReadFile(placed); err != nil || string(got) != whole {
		t.Fatalf("the sandbox got %d of %d bytes: %v", len(got), len(whole), err)
	}
	if info, err := os.Stat(placed); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("conversation mode %v %v", info.Mode(), err)
	}
	if f.parts < 2 || f.failParts != 0 {
		t.Errorf("sent %d parts, %d failures left", f.parts, f.failParts)
	}
	if left, _ := filepath.Glob(filepath.Join(f.remote, ".gregale-sync-*")); len(left) > 0 {
		t.Errorf("staging files left: %v", left)
	}
	if len(f.creates) != 1 || f.creates[0].Kind != api.SandboxKindPersistent || f.creates[0].Preset != api.AgentPresetClaudeCode ||
		f.creates[0].Network == nil || f.creates[0].Network.Mode != api.SandboxNetworkWeb {
		t.Errorf("created %+v", f.creates)
	}
	if said := f.stderr.String(); !strings.Contains(said, "Last prompt: fix the [31mlogin") || strings.Contains(said, "\x1b") {
		t.Errorf("prompt not shown safely: %q", said)
	}
	if !strings.Contains(f.stdout.String(), "gregale sandbox handoff attach "+commandSandboxID) || f.closed {
		t.Errorf("closed %t, printed %s", f.closed, f.stdout)
	}
	record, err := main.LoadSandboxHandoff(commandSandboxID)
	if err != nil || record.Conversation != handoffID || record.Bytes != int64(len(whole)) || record.Workdir != "/workspace/app" || record.Local != f.local {
		t.Errorf("remembered %+v %v", record, err)
	}
}

// TestSandboxHandoffJSON: stdout holds the record and nothing else.
func TestSandboxHandoffJSON(t *testing.T) {
	f := newHandoffFixture(t)
	f.writeConversation(t, f.project(), handoffID, "{}\n", 0)
	old := *main.JsonOutput
	*main.JsonOutput = true
	t.Cleanup(func() { *main.JsonOutput = old })
	if code := main.CmdSandboxHandoff([]string{f.local, "--to", "/workspace/app", "--send-conversation", "--no-open"}); code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr)
	}
	var record main.SandboxHandoffRecord
	if err := json.Unmarshal([]byte(f.stdout.String()), &record); err != nil || record.SandboxID != commandSandboxID || record.Conversation != handoffID {
		t.Fatalf("printed %s: %v", f.stdout, err)
	}
}

// TestSandboxHandoffAsksFirst: nothing leaves this computer, and no sandbox
// starts, before the user agrees to send the conversation.
func TestSandboxHandoffAsksFirst(t *testing.T) {
	f := newHandoffFixture(t)
	f.writeConversation(t, f.project(), handoffID, "{}\n", 0)
	writeFiles(t, f.local, map[string]string{"gregale.yaml": "dev:\n  sandbox:\n    command: \"true\"\n"})
	if code := f.run("--no-open"); code == 0 || f.requests != 0 {
		t.Fatalf("exit %d after %d requests: %s", code, f.requests, f.stderr)
	}
	if said := f.stderr.String(); !strings.Contains(said, "CLAUDE.md and memory") {
		t.Errorf("did not say what is sent: %s", said)
	}
}

// TestSandboxHandoffRefusesEarly: a conversation that cannot be sent is
// refused before a sandbox starts.
func TestSandboxHandoffRefusesEarly(t *testing.T) {
	t.Run("too large", func(t *testing.T) {
		f := newHandoffFixture(t)
		f.writeConversation(t, f.project(), handoffID, "", 0)
		file, err := os.OpenFile(filepath.Join(f.conversations, f.project(), handoffID+".jsonl"), os.O_WRONLY, 0)
		if err != nil {
			t.Fatal(err)
		}
		// A sparse file: only its last line is written.
		_, err = file.WriteAt([]byte("{}\n"), api.SandboxHandoffConversationMaxBytes)
		if err := errors.Join(err, file.Close()); err != nil {
			t.Fatal(err)
		}
		if code := f.run("--send-conversation", "--no-open"); code == 0 || f.requests != 0 || !strings.Contains(f.stderr.String(), "over the limit") {
			t.Fatalf("exit %d after %d requests: %s", code, f.requests, f.stderr)
		}
	})
	t.Run("no complete line", func(t *testing.T) {
		f := newHandoffFixture(t)
		f.writeConversation(t, f.project(), handoffID, `{"type":"half`, 0)
		if code := f.run("--send-conversation", "--no-open"); code == 0 || f.requests != 0 {
			t.Fatalf("exit %d after %d requests: %s", code, f.requests, f.stderr)
		}
	})
	t.Run("long directory", func(t *testing.T) {
		f := newHandoffFixture(t)
		f.writeConversation(t, f.project(), handoffID, "{}\n", 0)
		if code := f.run("--send-conversation", "--no-open", "--to", "/workspace/"+strings.Repeat("a", 200)); code == 0 || f.requests != 0 {
			t.Fatalf("exit %d after %d requests: %s", code, f.requests, f.stderr)
		}
	})
}

// TestSandboxHandoffSaysWhatItMixes: another directory's conversation is
// named as such, this directory's is not.
func TestSandboxHandoffSaysWhatItMixes(t *testing.T) {
	for project, want := range map[string]bool{"": false, "-another": true} {
		f := newHandoffFixture(t)
		f.writeConversation(t, cmp.Or(project, f.project()), handoffID, "{}\n", 0)
		if code := f.run("--conversation", handoffID, "--no-open"); code == 0 {
			t.Fatal("sent without consent")
		}
		if got := strings.Contains(f.stderr.String(), "belongs to another directory"); got != want {
			t.Errorf("project %q: said %t: %s", project, got, f.stderr)
		}
	}
}

// TestSandboxHandoffSendsALostConversationAgain: a sandbox restarted from
// its files has no conversation. attach sends this computer's copy, up to
// what was sent before, if the user agrees and the copy still holds it.
func TestSandboxHandoffSendsALostConversationAgain(t *testing.T) {
	f := newHandoffFixture(t)
	const sent = `{"n":1}` + "\n"
	f.writeConversation(t, f.project(), handoffID, sent, 0)
	if code := f.run("--send-conversation", "--no-open"); code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr)
	}
	record, err := main.LoadSandboxHandoff(commandSandboxID)
	if err != nil {
		t.Fatal(err)
	}
	client, parts := api.NewClient(f.url, "fp_command_fixture"), f.parts
	if code := main.EnsureSandboxHandoffConversation(client, record, false); code != 0 || f.parts != parts {
		t.Fatalf("asked although the conversation is there: exit %d, %s", code, f.stderr)
	}
	placed := filepath.Join(f.home, ".claude/projects/-workspace-app", handoffID+".jsonl")
	if err := os.RemoveAll(filepath.Join(f.home, ".claude")); err != nil {
		t.Fatal(err)
	}
	if code := main.EnsureSandboxHandoffConversation(client, record, false); code == 0 || f.parts != parts {
		t.Fatalf("sent without consent: exit %d", code)
	}
	f.writeConversation(t, f.project(), handoffID, sent+`{"n":2}`+"\n", 0)
	if code := main.EnsureSandboxHandoffConversation(client, record, true); code != 0 {
		t.Fatalf("exit %d: %s", code, f.stderr)
	}
	if got, err := os.ReadFile(placed); err != nil || string(got) != sent {
		t.Fatalf("the sandbox got %q %v", got, err)
	}
	if err := os.RemoveAll(filepath.Join(f.home, ".claude")); err != nil {
		t.Fatal(err)
	}
	f.writeConversation(t, f.project(), handoffID, `{"n":9}`+"\n", 0)
	parts = f.parts
	if code := main.EnsureSandboxHandoffConversation(client, record, true); code == 0 || f.parts != parts || !strings.Contains(f.stderr.String(), "no longer holds what was sent") {
		t.Fatalf("a changed copy was sent: exit %d, %s", code, f.stderr)
	}
}

func TestSandboxHandoffWithoutPersistentSessions(t *testing.T) {
	t.Run("plan has none", func(t *testing.T) {
		f := newHandoffFixture(t)
		f.writeConversation(t, f.project(), handoffID, "{}\n", 0)
		f.persistentLimit = new(int64)
		if code := f.run("--send-conversation", "--no-open"); code != 0 {
			t.Fatalf("exit %d: %s", code, f.stderr)
		}
		if len(f.creates) != 2 || f.creates[1].Kind != api.SandboxKindEphemeral || !strings.Contains(f.stderr.String(), "ends, with the task in it, after 10 minutes") {
			t.Errorf("created %+v: %s", f.creates, f.stderr)
		}
	})
	t.Run("all in use", func(t *testing.T) {
		f := newHandoffFixture(t)
		f.writeConversation(t, f.project(), handoffID, "{}\n", 0)
		limit := int64(2)
		f.persistentLimit = &limit
		if code := f.run("--send-conversation", "--no-open"); code == 0 || len(f.creates) != 1 {
			t.Fatalf("exit %d, created %+v", code, f.creates)
		}
	})
}

// TestSandboxHandoffFailures: a sandbox that got no files is closed; one
// that has them is kept and named.
func TestSandboxHandoffFailures(t *testing.T) {
	t.Run("files", func(t *testing.T) {
		f := newHandoffFixture(t)
		f.writeConversation(t, f.project(), handoffID, "{}\n", 0)
		f.failSyncs = 100
		if code := f.run("--send-conversation", "--no-open"); code == 0 || !f.closed {
			t.Fatalf("exit %d, closed %t: %s", code, f.closed, f.stderr)
		}
	})
	t.Run("conversation", func(t *testing.T) {
		f := newHandoffFixture(t)
		f.writeConversation(t, f.project(), handoffID, "{}\n", 0)
		f.failPlace = true
		if code := f.run("--send-conversation", "--no-open"); code == 0 || f.closed {
			t.Fatalf("exit %d, closed %t: %s", code, f.closed, f.stderr)
		}
		if said := f.stderr.String(); !strings.Contains(said, "did not arrive whole") || !strings.Contains(said, "session delete "+commandSandboxID) {
			t.Errorf("said %s", said)
		}
		if left, _ := filepath.Glob(filepath.Join(f.home, ".claude/projects/*/*")); len(left) > 0 {
			t.Errorf("a broken conversation was left: %v", left)
		}
	})
}

func TestFindClaudeConversation(t *testing.T) {
	f := newHandoffFixture(t)
	const elsewhere = "0f7d3b52-6d0c-4c7e-9b51-2f0f6f0a1c13"
	if _, err := main.FindClaudeConversation(f.local, ""); err == nil || !strings.Contains(err.Error(), "--conversation") {
		t.Fatalf("no conversation: %v", err)
	}
	f.writeConversation(t, f.project(), handoffID, "{}\n", time.Minute)
	f.writeConversation(t, f.project(), handoffOlder, "{}\n", time.Hour)
	f.writeConversation(t, f.project(), "notes", "{}\n", 0)
	f.writeConversation(t, "-another", elsewhere, "{}\n", 0)
	for _, tc := range []struct{ name, id, current, want string }{
		{name: "newest", want: handoffID},
		{name: "named, of another project", id: elsewhere, want: elsewhere},
		{name: "run by Claude Code", current: handoffOlder, want: handoffOlder},
		{name: "run by Claude Code elsewhere", current: elsewhere, want: handoffID},
		{name: "named wins", id: handoffID, current: handoffOlder, want: handoffID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("CLAUDE_CODE_SESSION_ID", tc.current)
			if c, err := main.FindClaudeConversation(f.local, tc.id); err != nil || c.ID != tc.want {
				t.Fatalf("got %+v %v", c, err)
			}
		})
	}
	secret := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(secret, []byte("x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := "0f7d3b52-6d0c-4c7e-9b51-2f0f6f0a1c14"
	if err := os.Symlink(secret, filepath.Join(f.conversations, "-another", link+".jsonl")); err != nil {
		t.Fatal(err)
	}
	if c, err := main.FindClaudeConversation(f.local, link); err == nil {
		t.Errorf("a link was taken for a conversation: %+v", c)
	}
}

func TestClaudeProjectKey(t *testing.T) {
	for dir, want := range map[string]string{
		"/workspace":            "-workspace",
		"/Users/me/my_app.v2":   "-Users-me-my-app-v2",
		"/home/çalışma/🚀":       "-home--al--ma---",
		"/a/.claude/worktrees/": "-a--claude-worktrees-",
	} {
		if got := main.ClaudeProjectKey(dir); got != want {
			t.Errorf("%s: %s, want %s", dir, got, want)
		}
	}
}

// TestSandboxHandoffTerminal: the terminal resumes the conversation, and
// attach finds it again while it runs.
func TestSandboxHandoffTerminal(t *testing.T) {
	record := main.SandboxHandoffRecord{Version: 1, SandboxID: commandSandboxID, Workdir: "/workspace/my_app", Conversation: handoffID}
	state, running := "paused", true
	var argv []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.Method + " " + r.URL.Path {
		case "GET " + commandSandbox:
			_ = json.NewEncoder(w).Encode(api.Sandbox{ID: commandSandboxID, Token: "token", State: state})
		case "POST " + commandSandbox + "/resume", "POST " + commandSandbox + ":resume":
			state = "ready"
			_ = json.NewEncoder(w).Encode(api.Sandbox{ID: commandSandboxID, State: "resuming"})
		case "POST " + commandSandbox + "/exec":
			var req struct {
				Cmd     []string
				Workdir string
				TTY     bool
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !req.TTY || req.Workdir != record.Workdir {
				t.Errorf("started %+v: %v", req, err)
			}
			argv = req.Cmd
			_ = json.NewEncoder(w).Encode(sandboxproto.Command{Handle: commandHandle, TTY: true, Running: true})
		case "GET " + commandSandbox + "/exec/" + commandHandle:
			if !running {
				api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeSandboxNotFound, "Not found", "no such command"))
				return
			}
			_ = json.NewEncoder(w).Encode(sandboxproto.ExecOutput{Command: sandboxproto.Command{Handle: commandHandle, TTY: true, Running: true}})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	*main.SandboxSessionPoll = time.Millisecond
	client, ctx := api.NewClient(server.URL, "account"), context.Background()
	handle, err := main.StartSandboxHandoffTerminal(ctx, client, api.Sandbox{ID: commandSandboxID, Token: "token", State: "ready"}, record)
	if err != nil || handle != commandHandle || len(argv) != 5 || argv[4] != handoffID {
		t.Fatalf("started %q as %q: %v", argv, handle, err)
	}
	record.Terminal = handle
	if found, err := main.RunningSandboxHandoffTerminal(ctx, client, record); err != nil || !found || state != "ready" {
		t.Fatalf("running terminal found %t in %s sandbox: %v", found, state, err)
	}
	running = false
	if found, err := main.RunningSandboxHandoffTerminal(ctx, client, record); err != nil || found {
		t.Fatalf("ended terminal found %t: %v", found, err)
	}

	// The script itself, with stand-ins for node and claude.
	bin := t.TempDir()
	for name, script := range map[string]string{"node": "exit 0", "claude": `[ "$1" = auth ] || echo "claude $*"`} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.CommandContext(t.Context(), argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	if out, err := cmd.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "claude --resume "+handoffID {
		t.Fatalf("ran %q: %v", out, err)
	}
}
