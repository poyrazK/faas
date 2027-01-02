package main

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

func sandboxTestSession() *sandboxproto.CLISession {
	return &sandboxproto.CLISession{Kind: api.SandboxKindEphemeral, Preset: "codex", RAMMB: 1024, Network: api.SandboxNetworkRegistries,
		ExpiresAt: time.Date(2027, 1, 1, 13, 0, 0, 0, time.UTC), IdleTimeoutS: 600, RefusedHosts: []string{"bad\x1b[2J.example"},
		PrivatePorts: []int32{8000}, MCPServers: []string{"docs"}, SelfService: []string{api.SandboxSelfCheckpoint}, Briefing: true}
}

// answerHost is a host that gives every CLI request the same reply.
func answerHost(t *testing.T, reply sandboxproto.CLIReply) func() (sandboxCLIConn, error) {
	t.Helper()
	return func() (sandboxCLIConn, error) {
		guest, host := net.Pipe()
		go func() {
			defer func() { _ = host.Close() }()
			if _, err := sandboxproto.ReadCLIRequest(host); err == nil {
				_ = json.NewEncoder(host).Encode(reply)
			}
		}()
		return guest, nil
	}
}

// insideServer serves the services socket as a process of the given user
// meets it.
func insideServer(srv *sandboxServer, root bool) func() (net.Conn, error) {
	return func() (net.Conn, error) {
		guest, host := net.Pipe()
		go func() {
			_ = sandboxproto.Serve(context.Background(), host, func(ctx context.Context, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
				return srv.servicesFromInside(ctx, req, call, root)
			})
		}()
		return guest, nil
	}
}

func testSandboxSelf(t *testing.T) (*sandboxSelf, *sandboxServer, *bytes.Buffer, *bytes.Buffer) {
	t.Helper()
	srv := newSandboxServer(t.TempDir(), t.TempDir(), -1, execRunner{uid: -1}, slog.New(slog.DiscardHandler))
	var stdout, stderr bytes.Buffer
	return &sandboxSelf{stdout: &stdout, stderr: &stderr, dialHost: answerHost(t, sandboxproto.CLIReply{SandboxID: "sb-1", Session: sandboxTestSession()}),
		dialServices: insideServer(srv, false), now: func() time.Time { return time.Date(2027, 1, 1, 12, 15, 0, 0, time.UTC) },
		local: func() sandboxLocal {
			return sandboxLocal{MemoryTotalMB: 980, MemoryAvailableMB: 300, OOMKills: 2, DiskUsedBytes: 1e9, DiskTotalBytes: 4e9}
		}}, srv, &stdout, &stderr
}

func TestSandboxInfo(t *testing.T) {
	self, _, stdout, stderr := testSandboxSelf(t)
	if code := self.run([]string{"info"}); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	for _, want := range []string{"sb-1", "980 MB, 300 MB available", "2 processes were killed", "3.0 GB free", "registries", "in 45m0s", "8000", "docs", "checkpoint"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("no %q in:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout.String(), "\x1b") {
		t.Errorf("a blocked host reached the terminal raw: %q", stdout)
	}
	// Without the host the guest still says what it sees.
	stdout.Reset()
	self.dialHost = answerHost(t, sandboxproto.CLIReply{Error: "unknown"})
	if code := self.run([]string{"info", "--json"}); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr)
	}
	var out sandboxInfoReply
	if err := json.Unmarshal(stdout.Bytes(), &out); err != nil || out.Session != nil || out.Note == "" || out.Local.MemoryTotalMB != 980 {
		t.Fatalf("local facts alone = %+v, %v", out, err)
	}
}

func TestSandboxSelfActions(t *testing.T) {
	var got api.SandboxSelfRequest
	status, reply := http.StatusOK, any(api.SandboxSelfResult{Action: api.SandboxSelfExtend, ExpiresAt: "2027-01-01T14:00:00Z"})
	relay := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != api.SandboxSelfPath || r.Method != http.MethodPost || r.Header.Get("Authorization") != "" {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		_ = json.NewDecoder(r.Body).Decode(&got)
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(reply)
	}))
	defer relay.Close()
	self, _, stdout, stderr := testSandboxSelf(t)
	self.relayURL = relay.URL
	if code := self.run([]string{"extend", "30m"}); code != 0 || got.Action != api.SandboxSelfExtend || got.ExtendSeconds != 1800 ||
		!strings.Contains(stdout.String(), "14:00") {
		t.Fatalf("extend = %d, %+v, %s%s", code, got, stdout, stderr)
	}
	status, reply = http.StatusForbidden, api.Problem{Detail: "not allowed here"}
	if code := self.run([]string{"checkpoint", "before"}); code != 1 || got.Name != "before" || !strings.Contains(stderr.String(), "not allowed here") {
		t.Fatalf("refused checkpoint = %d, %+v, %s", code, got, stderr)
	}
	got = api.SandboxSelfRequest{}
	for _, args := range [][]string{{"extend", "soon"}, {"extend", "-1m"}, {"expose", "0"}, {"checkpoint", "Bad Name"}, {"checkpoint"}, {"delete", "x"}, {"service"}, {"service", "start", "web"}} {
		if code := self.run(args); code != 2 || got.Action != "" {
			t.Errorf("%v = %d, sent %+v", args, code, got)
		}
	}
}

func TestSandboxServicesFromInside(t *testing.T) {
	self, srv, stdout, stderr := testSandboxSelf(t)
	defer srv.commands.closeServiceRestarts()
	if code := self.run([]string{"service", "start", "web", "--", "sh", "-c", "echo up; sleep 30"}); code != 0 {
		t.Fatalf("start = %d: %s", code, stderr)
	}
	deadline := time.Now().Add(5 * time.Second)
	for stdout.Reset(); !strings.Contains(stdout.String(), "up") && time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		self.run([]string{"service", "logs", "web"})
	}
	if !strings.Contains(stdout.String(), "up") {
		t.Fatalf("no output of the service: %s%s", stdout, stderr)
	}
	// A service of root's, started from outside, is not an ordinary
	// process's to manage or read.
	srv.commands.mu.Lock()
	srv.commands.services["web"].spec.RunAs = sandboxproto.RunAsRoot
	srv.commands.mu.Unlock()
	for _, verb := range []string{"stop", "restart", "rm", "logs"} {
		stderr.Reset()
		if code := self.run([]string{"service", verb, "web"}); code != 1 || !strings.Contains(stderr.String(), "outside") {
			t.Errorf("%s root's service = %d: %s", verb, code, stderr)
		}
	}
	self.dialServices = insideServer(srv, true)
	if code := self.run([]string{"service", "stop", "web"}); code != 0 {
		t.Fatalf("root could not stop it: %s", stderr)
	}
	for _, req := range []sandboxproto.Request{{Op: sandboxproto.OpSessionState}, {Op: sandboxproto.OpFileRead, Path: "/workspace/x"},
		{Op: sandboxproto.OpExecOutput, Handle: "0123456789abcdef"}} {
		if _, err := srv.servicesFromInside(t.Context(), req, nil, true); err == nil {
			t.Errorf("%s was allowed from inside", req.Op)
		}
	}
	asRoot := sandboxproto.Request{Op: sandboxproto.OpServiceStart, ServiceName: "x", RunAs: sandboxproto.RunAsRoot}
	if _, err := srv.servicesFromInside(t.Context(), asRoot, nil, false); err == nil {
		t.Error("an ordinary process started a service as root")
	}
}

func testBriefer(t *testing.T, reply *sandboxproto.CLIReply) (*sandboxBriefer, *int) {
	t.Helper()
	root, asked := t.TempDir(), 0
	catalog := filepath.Join(root, sandboxPresetCatalog)
	if err := os.MkdirAll(filepath.Dir(catalog), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(catalog, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	return &sandboxBriefer{root: root, memMB: func() int { return 980 }, log: slog.New(slog.DiscardHandler),
		ask: func() (sandboxproto.CLIReply, error) { asked++; return *reply, nil }}, &asked
}

func TestSandboxBriefing(t *testing.T) {
	reply := sandboxproto.CLIReply{Session: sandboxTestSession()}
	b, asked := testBriefer(t, &reply)
	read := func(name string) string {
		data, _ := os.ReadFile(filepath.Join(b.root, name))
		return string(data)
	}
	// The image's own file stays.
	own := filepath.Join(b.root, claudeBriefingFile)
	if err := os.MkdirAll(filepath.Dir(own), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(own, []byte("mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	b.before()
	b.before()
	if *asked != 1 {
		t.Errorf("asked %d times", *asked)
	}
	if got := read(claudeBriefingFile); got != "mine\n" {
		t.Errorf("replaced the image's file: %q", got)
	}
	text := read(sandboxBriefingFile)
	for _, want := range []string{"980 MB", "gregale sandbox info", "gregale sandbox checkpoint", "service start", api.SandboxMCPURL} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in:\n%s", want, text)
		}
	}
	// Names other people or the session chose are not instructions, and an
	// action that was not allowed is not offered.
	for _, never := range []string{"example", "docs", "sandbox extend", "sandbox expose"} {
		if strings.Contains(text, never) {
			t.Errorf("%q is in:\n%s", never, text)
		}
	}
	if n := strings.Count(text, "\n"); n > 20 {
		t.Errorf("%d lines", n)
	}
	if got := read(codexBriefingFile); !strings.HasPrefix(got, codexBriefingMark+"developer_instructions = '''\n") || !strings.HasSuffix(got, "'''\n") || strings.Count(got, "'''") != 2 {
		t.Errorf("codex file:\n%s", got)
	}
	if got := read(openCodeConfigFile); !json.Valid([]byte(got)) || !strings.Contains(got, "/"+sandboxBriefingFile) {
		t.Errorf("opencode file: %q", got)
	}
	// A fork's briefing says what the fork is, though its own row has none.
	fork := *sandboxTestSession()
	fork.Briefing, fork.Network, fork.SelfService = false, api.SandboxNetworkNone, nil
	reply.Session = &fork
	b.again()
	b.before()
	if got := read(sandboxBriefingFile); !strings.Contains(got, "nothing outside") || strings.Contains(got, "checkpoint") {
		t.Errorf("the fork kept its source's briefing:\n%s", got)
	}
}

func TestSandboxBriefingOffOrUnanswered(t *testing.T) {
	off := *sandboxTestSession()
	off.Briefing = false
	for name, tc := range map[string]struct {
		reply sandboxproto.CLIReply
		asked int
	}{
		"off":     {sandboxproto.CLIReply{Session: &off}, 1},
		"refused": {sandboxproto.CLIReply{Error: "busy"}, sandboxBriefingTries},
	} {
		b, asked := testBriefer(t, &tc.reply)
		for range 5 {
			b.before()
		}
		if *asked != tc.asked || b.written() {
			t.Errorf("%s: asked %d times, written %v", name, *asked, b.written())
		}
	}
	b, asked := testBriefer(t, &sandboxproto.CLIReply{Session: sandboxTestSession()})
	if err := os.Remove(filepath.Join(b.root, sandboxPresetCatalog)); err != nil {
		t.Fatal(err)
	}
	if b.before(); *asked != 0 || b.written() {
		t.Error("briefed an image without agent presets")
	}
	var none *sandboxBriefer
	none.before()
	none.again()
}
