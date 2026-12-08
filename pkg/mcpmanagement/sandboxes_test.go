// adr: 20261128213000
package mcpmanagement

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

const testSessionToken = "sandbox-session-token-fixture"

// sandboxAPI fakes the sandbox control plane and data plane. Session
// sbx-ready is ready, sbx-paused is paused, and sbx-new starts on its
// second read.
type sandboxAPI struct {
	mu       sync.Mutex
	reads    map[string]int
	created  []api.CreateSandboxRequest
	execs    []map[string]any
	exposed  []api.ExposeSandboxPortRequest
	written  map[string]string
	gone     bool
	dataAuth []string
	// execAnswer, when set, answers foreground execs instead of "hello".
	execAnswer func(body map[string]any) (int, any)
	// actions are the browser actions posted; actionAnswer ends each one
	// (sandbox_browser_test.go), and shot is the screenshot it kept.
	actions      []api.SandboxActionRequest
	actionAnswer func(req api.SandboxActionRequest) api.SandboxActionResult
	shot         []byte
}

func newSandboxAPI() *sandboxAPI {
	return &sandboxAPI{reads: map[string]int{}, written: map[string]string{}}
}

func (f *sandboxAPI) session(id string) api.Sandbox {
	expires := time.Now().Add(10 * time.Minute)
	sb := api.Sandbox{ID: id, State: "ready", Kind: api.SandboxKindEphemeral, Preset: "codex", RAMMB: 1024, Token: testSessionToken, TokenExpiresAt: &expires}
	switch id {
	case "sbx-paused":
		sb.State, sb.Kind, sb.Token, sb.TokenExpiresAt = "paused", api.SandboxKindPersistent, "", nil
	case "sbx-desktop":
		sb.Preset, sb.Resolution = api.SandboxPresetDesktop, "1024x768"
	case "sbx-new":
		if f.reads[id] < 2 {
			sb.State, sb.Token, sb.TokenExpiresAt = "starting", "", nil
		}
	}
	return sb
}

func (f *sandboxAPI) serveHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	path := strings.TrimPrefix(r.URL.Path, "/v1/sandboxes")
	id, op, _ := strings.Cut(strings.TrimPrefix(path, "/"), "/")
	if op != "" {
		op = "/" + op
	}
	data := op == "/exec" || strings.HasPrefix(op, "/exec/") || op == "/files" || op == "/files:list" || op == "/files:remove" || op == "/code"
	if data {
		f.dataAuth = append(f.dataAuth, r.Header.Get("Authorization"))
		if r.Header.Get("Authorization") != "Bearer "+testSessionToken || f.gone {
			http.NotFound(w, r)
			return
		}
	} else if r.Header.Get("Authorization") != "Bearer "+testToken {
		http.Error(w, "account credential required", http.StatusUnauthorized)
		return
	}
	switch {
	case path == "" && r.Method == http.MethodPost:
		var req api.CreateSandboxRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.created = append(f.created, req)
		f.reads["sbx-new"]++
		_ = json.NewEncoder(w).Encode(f.session("sbx-new"))
	case path == "" && r.Method == http.MethodGet:
		_ = json.NewEncoder(w).Encode(api.SandboxList{Items: []api.Sandbox{f.session("sbx-ready"), f.session("sbx-paused")}, NextBefore: "cursor-1"})
	case op == "" && r.Method == http.MethodGet:
		f.reads[id]++
		_ = json.NewEncoder(w).Encode(f.session(id))
	case op == "" && r.Method == http.MethodDelete:
		sb := f.session(id)
		sb.State = "closed"
		_ = json.NewEncoder(w).Encode(sb)
	case op == "/resume":
		sb := f.session(id)
		sb.State = "resuming"
		_ = json.NewEncoder(w).Encode(sb)
	case op == "/ports" && r.Method == http.MethodPost:
		var req api.ExposeSandboxPortRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.exposed = append(f.exposed, req)
		port := api.SandboxPort{Port: req.Port, Visibility: req.Visibility, URL: "https://3000-" + id + ".preview.test"}
		if req.Visibility == "private" {
			expires := time.Now().Add(time.Hour)
			port.PreviewToken, port.PreviewTokenExpiresAt = "preview-token-fixture", &expires
		}
		_ = json.NewEncoder(w).Encode(port)
	case op == "/ports" && r.Method == http.MethodGet:
		_ = json.NewEncoder(w).Encode(api.SandboxPortList{Items: []api.SandboxPort{{Port: 3000, Visibility: "private", URL: "https://3000-x.preview.test", PreviewToken: "preview-token-fixture"}}})
	case op == "/exec" && r.Method == http.MethodPost:
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.execs = append(f.execs, body)
		if ms, _ := body["timeout_ms"].(float64); ms > 1_800_000 {
			api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeAgentLimit, "Sandbox limit reached", "timeout_ms over the plan").WithLimit(1_800_000, int64(ms)))
			return
		}
		if body["background"] == true {
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(map[string]any{"handle": "h1", "exit_code": 0, "wall_time_ms": 0})
			return
		}
		if f.execAnswer != nil {
			status, answer := f.execAnswer(body)
			if p, ok := answer.(*api.Problem); ok {
				api.WriteProblem(w, p)
				return
			}
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(answer)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"stdout": "hello\n", "stderr": "", "exit_code": 0, "wall_time_s": 0.01})
	case op == "/exec" && r.Method == http.MethodGet:
		_ = json.NewEncoder(w).Encode(sandboxproto.ExecList{Commands: []sandboxproto.Command{{Handle: "h1", Argv: []string{"/bin/sh", "-c", "npm run dev"}, Running: true, StartedAtUnix: 1_700_000_000_000}}})
	case op == "/exec/h1" && r.Method == http.MethodGet:
		_ = json.NewEncoder(w).Encode(sandboxproto.ExecOutput{Command: sandboxproto.Command{Handle: "h1", Argv: []string{"npm"}}, Stdout: []byte("ready on :3000\n"), StdoutOffset: 15})
	case op == "/files" && r.Method == http.MethodGet:
		_, _ = w.Write([]byte("package main\n"))
	case op == "/files" && r.Method == http.MethodPut:
		body, _ := io.ReadAll(r.Body)
		f.written[r.URL.Query().Get("path")] = string(body)
		_ = json.NewEncoder(w).Encode(sandboxproto.TransferResult{Bytes: int64(len(body))})
	case op == "/actions" && r.Method == http.MethodPost:
		var req api.SandboxActionRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.actions = append(f.actions, req)
		w.WriteHeader(http.StatusAccepted)
		_ = json.NewEncoder(w).Encode(api.SandboxActionAccepted{SandboxID: id, Seq: len(f.actions), Kind: req.Kind, State: "pending"})
	case strings.HasPrefix(op, "/actions/") && strings.HasSuffix(op, "/screenshot"):
		w.Header().Set("Content-Type", "image/jpeg")
		_, _ = w.Write(f.shot)
	case strings.HasPrefix(op, "/actions/") && f.actionAnswer != nil:
		seq, _ := strconv.Atoi(strings.TrimPrefix(op, "/actions/"))
		res := f.actionAnswer(f.actions[seq-1])
		res.SandboxID, res.Seq, res.Kind, res.State = id, seq, f.actions[seq-1].Kind, "done"
		_ = json.NewEncoder(w).Encode(res)
	case op == "/files:list":
		_ = json.NewEncoder(w).Encode(sandboxproto.FileList{Entries: []sandboxproto.FileInfo{{Path: "/workspace/main.go", Type: "file", Size: 13, Mode: 0o644}}})
	case op == "/code":
		_ = json.NewEncoder(w).Encode(map[string]any{"results": []any{map[string]any{"data": map[string]any{"text/plain": "2", "image/png": strings.Repeat("A", sandboxCodeValueMax+1)}, "is_main_result": true}}, "logs": map[string]any{"stdout": []string{"hi\n"}, "stderr": []string{}}, "execution_count": 1})
	default:
		http.NotFound(w, r)
	}
}

func connectSandboxClient(t *testing.T, f *sandboxAPI, opts Options, clientOpts *mcp.ClientOptions) (*mcp.ClientSession, context.Context) {
	t.Helper()
	backend := httptest.NewServer(http.HandlerFunc(f.serveHTTP))
	t.Cleanup(backend.Close)
	opts.APIBase, opts.Token = backend.URL, testToken
	s, err := NewServer(api.NewClient(backend.URL, testToken), opts)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	t.Cleanup(cancel)
	ct, st := mcp.NewInMemoryTransports()
	ss, err := s.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ss.Close() })
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "sandbox-test", Version: "1"}, clientOpts).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs, ctx
}

func toolErrorCode(t *testing.T, out map[string]json.RawMessage) string {
	t.Helper()
	var code string
	_ = json.Unmarshal(out["code"], &code)
	return code
}

func TestSandboxToolsAreTheirOwnToolsetForAccountConnections(t *testing.T) {
	f := newSandboxAPI()
	cs, ctx := connectSandboxClient(t, f, Options{AllowWrites: true}, nil)
	if listedTools(t, ctx, cs)["gregale_create_sandbox"] {
		t.Fatal("the default core catalog lists sandbox tools")
	}

	cs, ctx = connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	names := listedTools(t, ctx, cs)
	for _, name := range sandboxTools {
		if !names[name] {
			t.Fatalf("sandbox toolset misses %s: %v", name, names)
		}
	}

	cs, ctx = connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}}, nil)
	names = listedTools(t, ctx, cs)
	if names["gregale_create_sandbox"] || names["gregale_run_sandbox_command"] || !names["gregale_get_sandbox"] {
		t.Fatalf("read-only catalog = %v", names)
	}

	// ADR-20261208082038 §4: sandboxes:write lists the sandbox write tools
	// without app writes.
	cs, ctx = connectSandboxClient(t, f, Options{SandboxWrites: true, Toolsets: []string{ToolsetAll}}, nil)
	names = listedTools(t, ctx, cs)
	for _, name := range sandboxTools {
		if !names[name] {
			t.Fatalf("a sandboxes:write connection misses %s", name)
		}
	}
	if names["gregale_apply_deploy"] || names["gregale_apply_env_change"] {
		t.Fatal("a sandboxes:write connection lists app writes")
	}

	for name, opts := range map[string]Options{
		"app consent":          {AllowWrites: true, Toolsets: []string{ToolsetAll}, AllowedApps: map[string]string{"alpha": "app-1"}},
		"organization":         {AllowWrites: true, Toolsets: []string{ToolsetAll}, Org: "acme"},
		"no default writes":    {AllowWrites: true, Toolsets: []string{ToolsetAll}, Environments: &EnvironmentConsent{}},
		"read-only hosted all": {Toolsets: []string{ToolsetAll}, Environments: &EnvironmentConsent{DefaultWrite: true}},
	} {
		cs, ctx = connectSandboxClient(t, f, opts, nil)
		for tool := range listedTools(t, ctx, cs) {
			if slices.Contains(sandboxTools, tool) {
				t.Fatalf("%s lists %s", name, tool)
			}
		}
	}
}

func TestSandboxSessionLoopKeepsTheSessionTokenInTheServer(t *testing.T) {
	f := newSandboxAPI()
	cs, ctx := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)

	created := callTool(t, ctx, cs, "gregale_create_sandbox", map[string]any{"preset": "codex", "network": "web", "labels": map[string]string{"task": "t1"}}, false)
	if stringField(t, created, "id") != "sbx-new" || stringField(t, created, "state") != "ready" {
		t.Fatalf("create = %v", created)
	}
	if len(f.created) != 1 || f.created[0].Preset != "codex" || f.created[0].Network == nil || f.created[0].Network.Mode != "web" || f.created[0].Labels["task"] != "t1" {
		t.Fatalf("create request = %+v", f.created)
	}

	run := callTool(t, ctx, cs, "gregale_run_sandbox_command", map[string]any{"sandbox_id": "sbx-new", "shell": "echo hello", "run_as": "root"}, false)
	if stringField(t, run, "stdout") != "hello\n" {
		t.Fatalf("run = %v", run)
	}
	if got := f.execs[0]; got["cmd"] != "echo hello" || got["timeout_ms"] != float64(30000) || got["max_output_bytes"] != float64(sandboxOutputDefault) || got["run_as"] != "root" {
		t.Fatalf("exec body = %v", got)
	}

	bg := callTool(t, ctx, cs, "gregale_run_sandbox_command", map[string]any{"sandbox_id": "sbx-new", "command": []string{"npm", "run", "dev"}, "background": true}, false)
	if stringField(t, bg, "handle") != "h1" {
		t.Fatalf("background = %v", bg)
	}
	if len(f.execs) != 3 || f.execs[1]["timeout_ms"] != float64(3_600_000) || f.execs[2]["timeout_ms"] != float64(1_800_000) {
		t.Fatalf("a background command without a timeout must run to the plan maximum: %v", f.execs)
	}
	output := callTool(t, ctx, cs, "gregale_get_sandbox_command", map[string]any{"sandbox_id": "sbx-new", "handle": "h1"}, false)
	if stringField(t, output, "stdout") != "ready on :3000\n" || string(output["stdout_offset"]) != "15" || string(output["running"]) != "false" {
		t.Fatalf("output = %v", output)
	}
	if list := callTool(t, ctx, cs, "gregale_list_sandbox_commands", map[string]any{"sandbox_id": "sbx-new"}, false); !strings.Contains(string(list["items"]), "npm run dev") {
		t.Fatalf("commands = %v", list)
	}

	read := callTool(t, ctx, cs, "gregale_read_sandbox_file", map[string]any{"sandbox_id": "sbx-new", "path": "main.go"}, false)
	if stringField(t, read, "content") != "package main\n" || stringField(t, read, "encoding") != "utf-8" {
		t.Fatalf("read = %v", read)
	}
	callTool(t, ctx, cs, "gregale_write_sandbox_file", map[string]any{"sandbox_id": "sbx-new", "path": "a/b.txt", "content_base64": "aGk=", "parents": true}, false)
	if f.written["a/b.txt"] != "hi" {
		t.Fatalf("written = %v", f.written)
	}
	if files := callTool(t, ctx, cs, "gregale_list_sandbox_files", map[string]any{"sandbox_id": "sbx-new"}, false); !strings.Contains(string(files["items"]), `"0644"`) {
		t.Fatalf("files = %v", files)
	}

	code := callTool(t, ctx, cs, "gregale_run_sandbox_code", map[string]any{"sandbox_id": "sbx-new", "code": "1+1"}, false)
	if stringField(t, code, "stdout") != "hi\n" || !strings.Contains(string(code["results"]), "[omitted:") || strings.Contains(string(code["results"]), strings.Repeat("A", 100)) {
		t.Fatalf("code = %v", code)
	}

	port := callTool(t, ctx, cs, "gregale_expose_sandbox_port", map[string]any{"sandbox_id": "sbx-new", "port": 3000}, false)
	if stringField(t, port, "visibility") != "private" || stringField(t, port, "preview_token") != "preview-token-fixture" {
		t.Fatalf("port = %v", port)
	}
	if ports := callTool(t, ctx, cs, "gregale_list_sandbox_ports", map[string]any{"sandbox_id": "sbx-new"}, false); strings.Contains(string(ports["items"]), "preview-token-fixture") {
		t.Fatalf("port list repeats the preview token: %v", ports)
	}

	for _, out := range []map[string]json.RawMessage{created, run, bg, output, read, code} {
		if data, _ := json.Marshal(out); strings.Contains(string(data), testSessionToken) {
			t.Fatalf("a result exposed the session token: %s", data)
		}
	}
	for _, auth := range f.dataAuth {
		if auth != "Bearer "+testSessionToken {
			t.Fatalf("data-plane call carried %q", auth)
		}
	}
	// The session was read until ready, then its token was reused.
	if f.reads["sbx-new"] > 3 {
		t.Fatalf("session read %d times; the token is not cached", f.reads["sbx-new"])
	}
}

func TestSandboxDataCallsExplainSessionsThatAreNotReady(t *testing.T) {
	f := newSandboxAPI()
	cs, ctx := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)

	out := callTool(t, ctx, cs, "gregale_run_sandbox_command", map[string]any{"sandbox_id": "sbx-paused", "shell": "ls"}, true)
	if toolErrorCode(t, out) != "sandbox_paused" || len(f.execs) != 0 {
		t.Fatalf("paused = %v execs=%d", out, len(f.execs))
	}

	callTool(t, ctx, cs, "gregale_get_sandbox", map[string]any{"sandbox_id": "sbx-ready"}, false)
	f.mu.Lock()
	f.gone = true
	f.mu.Unlock()
	out = callTool(t, ctx, cs, "gregale_list_sandbox_files", map[string]any{"sandbox_id": "sbx-ready"}, true)
	if toolErrorCode(t, out) != "sandbox_unreachable" {
		t.Fatalf("gone = %v", out)
	}

	out = callTool(t, ctx, cs, "gregale_run_sandbox_command", map[string]any{"sandbox_id": "sbx-ready", "shell": "sleep 100", "timeout_seconds": 100}, true)
	if toolErrorCode(t, out) != "invalid_argument" || !strings.Contains(stringField(t, out, "message"), "background") {
		t.Fatalf("long foreground = %v", out)
	}
}

func TestSandboxPublicPortAsksTheUser(t *testing.T) {
	formClient := func(action string, confirm bool, asked *[]*mcp.ElicitParams) *mcp.ClientOptions {
		return &mcp.ClientOptions{
			Capabilities: &mcp.ClientCapabilities{Elicitation: &mcp.ElicitationCapabilities{Form: &mcp.FormElicitationCapabilities{}}},
			ElicitationHandler: func(_ context.Context, req *mcp.ElicitRequest) (*mcp.ElicitResult, error) {
				*asked = append(*asked, req.Params)
				return &mcp.ElicitResult{Action: action, Content: map[string]any{"confirm": confirm}}, nil
			},
		}
	}
	args := map[string]any{"sandbox_id": "sbx-ready", "port": 3000, "visibility": "public"}

	f := newSandboxAPI()
	var asked []*mcp.ElicitParams
	cs, ctx := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, formClient("accept", true, &asked))
	out := callTool(t, ctx, cs, "gregale_expose_sandbox_port", args, false)
	if stringField(t, out, "visibility") != "public" || len(asked) != 1 || asked[0].Mode != "form" || !strings.Contains(asked[0].Message, "port 3000") {
		t.Fatalf("accepted = %v asked=%+v", out, asked)
	}
	if len(f.exposed) != 1 || f.exposed[0].Visibility != "public" {
		t.Fatalf("exposed = %+v", f.exposed)
	}

	f = newSandboxAPI()
	asked = nil
	cs, ctx = connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, formClient("decline", false, &asked))
	out = callTool(t, ctx, cs, "gregale_expose_sandbox_port", args, true)
	if toolErrorCode(t, out) != "public_port_declined" || len(f.exposed) != 0 {
		t.Fatalf("declined = %v exposed=%+v", out, f.exposed)
	}

	f = newSandboxAPI()
	cs, ctx = connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	out = callTool(t, ctx, cs, "gregale_expose_sandbox_port", args, true)
	if toolErrorCode(t, out) != "public_port_needs_user" || len(f.exposed) != 0 {
		t.Fatalf("no elicitation = %v exposed=%+v", out, f.exposed)
	}
}
