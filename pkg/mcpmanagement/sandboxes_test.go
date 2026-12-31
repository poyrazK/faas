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
	mu              sync.Mutex
	reads           map[string]int
	created         []api.CreateSandboxRequest
	checkouts       []api.SandboxCheckoutRequest
	checkoutKeys    []string
	checkoutProblem *api.Problem
	execs           []map[string]any
	exposed         []api.ExposeSandboxPortRequest
	written         map[string]string
	gone            bool
	// resumes are the resume bodies posted; refuseResume answers a plain
	// one with sandbox_volume_version_behind (ADR-20261209094558 amendment 1).
	resumes      []api.ResumeSandboxRequest
	refuseResume bool
	pauses       []api.PauseSandboxRequest
	updates      []api.UpdateSandboxRequest
	dataAuth     []string
	statsReads   int
	// execAnswer, when set, answers foreground execs instead of "hello".
	execAnswer   func(body map[string]any) (int, any)
	outputAnswer func(*http.Request) sandboxproto.ExecOutput
	// actions are the browser actions posted; actionAnswer ends each one
	// (sandbox_browser_test.go), and shot is the screenshot it kept.
	actions      []api.SandboxActionRequest
	actionAnswer func(req api.SandboxActionRequest) api.SandboxActionResult
	shot         []byte
	// syncRoutes, when set, serves the workspace sync routes.
	syncRoutes func(w http.ResponseWriter, r *http.Request, id string)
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
	if f.syncRoutes != nil && slices.Contains([]string{"/files:manifest", "/files:fetch", "/files:sync", "/files:transfer"}, op) {
		if r.Header.Get("Authorization") != "Bearer "+testSessionToken {
			http.NotFound(w, r)
			return
		}
		f.syncRoutes(w, r, id)
		return
	}
	data := op == "/exec" || strings.HasPrefix(op, "/exec/") || op == "/files" || op == "/files:range" || op == "/files:search" || op == "/files:edit" || op == "/files:list" || op == "/files:remove" || op == "/code" || op == "/stats"
	if data || op == "/stack" || strings.HasPrefix(op, "/stack/") || op == "/events" || op == "/services" || strings.HasPrefix(op, "/services/") || op == "/workspace:baseline" || op == "/workspace:diff" || op == "/workspace:restore" || op == "/workspace:apply" || op == "/workspace:undo" || op == "/workspace:plan" {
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
	case op == "/stack/wait" && r.Method == http.MethodGet:
		if r.URL.RawQuery != "wait_ms=125" {
			http.Error(w, "bad wait", 400)
			return
		}
		_ = json.NewEncoder(w).Encode(api.SandboxStack{State: "stopped", WaitOutcome: "stopped", Items: []api.SandboxStackItem{}})
	case op == "/stack/retry" && r.Method == http.MethodPost:
		var req api.SandboxStackRetryRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Service != "api" || req.WaitMillis != 200 || req.IdempotencyKey != "retry-1" {
			http.Error(w, "bad retry", 400)
			return
		}
		_ = json.NewEncoder(w).Encode(api.SandboxStack{State: "starting", WaitOutcome: "timeout", Items: []api.SandboxStackItem{{Name: "api", State: "pending"}}})
	case op == "/stack":
		if r.Method == http.MethodPut {
			var req api.SandboxStackRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.Services["api"].DependsOn["db"] != "ready" || !slices.Equal(req.Services["db"].Command, []string{"server"}) {
				http.Error(w, "invalid stack", 400)
				return
			}
		}
		_ = json.NewEncoder(w).Encode(api.SandboxStack{State: "stopped", Items: []api.SandboxStackItem{}})
	case op == "/events" && r.Method == http.MethodGet:
		if r.URL.RawQuery != "after=3&limit=4&service=api&type=service.ready&wait_ms=500" {
			http.Error(w, "bad event query", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(api.SandboxEventPage{NextAfter: 5, Items: []api.SandboxEvent{{Sequence: 5, AtUnix: 1234, Type: api.EventServiceReady, Service: "api", Handle: "c0123456789abcdef"}}})
	case op == "/services" && r.Method == http.MethodGet:
		_ = json.NewEncoder(w).Encode(api.SandboxServiceList{Items: []api.SandboxService{}})
	case op == "/services/api" || op == "/services/api/stop" || op == "/services/api/restart":
		item := api.SandboxService{Name: "api", Handle: "c0123456789abcdef", State: "running"}
		if r.Method == http.MethodPut {
			var req api.SandboxServiceStartRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || !slices.Equal(req.Command, []string{"/bin/sh", "-c", "npm run dev"}) ||
				req.Limits == nil || req.Limits.PIDs != 64 || req.Readiness == nil || req.Readiness.Port != 3000 {
				http.Error(w, "bad start", http.StatusBadRequest)
				return
			}
			if req.RestartPolicy == nil || req.RestartPolicy.Mode != "on_failure" || req.RestartPolicy.MaxRestarts != 2 || req.RestartPolicy.WindowMillis != 60000 {
				http.Error(w, "missing restart policy", http.StatusBadRequest)
				return
			}
			if req.HealthCheck == nil || req.HealthCheck.IntervalMillis != 15000 || req.HealthCheck.TimeoutMillis != 3000 || !req.RestartPolicy.RestartOnUnhealthy {
				http.Error(w, "missing health check", http.StatusBadRequest)
				return
			}
			item.RestartPolicy, item.RestartOnEdit = req.RestartPolicy, req.RestartOnEdit
			item.HealthCheck, item.Health = req.HealthCheck, &api.SandboxServiceHealth{State: "unknown"}
		}
		if strings.HasSuffix(op, "/stop") {
			item.State, item.ExitCode = "stopped", new(int)
		}
		if r.Method == http.MethodDelete {
			item.State, item.ExitCode = "removed", new(int)
		}
		_ = json.NewEncoder(w).Encode(item)
	case path == "" && r.Method == http.MethodPost:
		var req api.CreateSandboxRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.created = append(f.created, req)
		f.reads["sbx-new"]++
		created := f.session("sbx-new")
		created.Reused = req.GetOrCreate
		_ = json.NewEncoder(w).Encode(created)
	case path == "" && r.Method == http.MethodGet:
		_ = json.NewEncoder(w).Encode(api.SandboxList{Items: []api.Sandbox{f.session("sbx-ready"), f.session("sbx-paused")}, NextBefore: "cursor-1"})
	case op == "" && r.Method == http.MethodGet:
		f.reads[id]++
		_ = json.NewEncoder(w).Encode(f.session(id))
	case op == "" && r.Method == http.MethodDelete:
		sb := f.session(id)
		sb.State = "closed"
		_ = json.NewEncoder(w).Encode(sb)
	case op == "/egress" && r.Method == http.MethodGet:
		_ = json.NewEncoder(w).Encode(api.SandboxEgress{SandboxID: id, Mode: api.SandboxNetworkWeb})
	case op == "/checkout" && r.Method == http.MethodPost:
		var req api.SandboxCheckoutRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.checkouts = append(f.checkouts, req)
		f.checkoutKeys = append(f.checkoutKeys, r.Header.Get("Idempotency-Key"))
		if f.checkoutProblem != nil {
			api.WriteProblem(w, f.checkoutProblem)
			return
		}
		_ = json.NewEncoder(w).Encode(api.SandboxCheckout{SandboxID: id, Repository: req.Repository,
			Ref: req.Ref, CommitSHA: strings.Repeat("a", 40), Workdir: "/workspace/checkout-123/repo"})
	case op == "" && r.Method == http.MethodPatch:
		var req api.UpdateSandboxRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.updates = append(f.updates, req)
		_ = json.NewEncoder(w).Encode(f.session(id))
	case op == "/pause":
		var req api.PauseSandboxRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.pauses = append(f.pauses, req)
		sb := f.session(id)
		sb.State = "pausing"
		_ = json.NewEncoder(w).Encode(sb)
	case op == "/resume":
		var req api.ResumeSandboxRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.resumes = append(f.resumes, req)
		if f.refuseResume && !req.AcceptOlderVolumeVersions {
			api.WriteProblem(w, api.ErrSandboxVolumeVersionBehind())
			return
		}
		sb := f.session(id)
		sb.State = "resuming"
		_ = json.NewEncoder(w).Encode(sb)
	case op == "/ports" && r.Method == http.MethodPost:
		var req api.ExposeSandboxPortRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		f.exposed = append(f.exposed, req)
		port := api.SandboxPort{Port: req.Port, Visibility: req.Visibility, URL: "https://3000-" + id + ".preview.test"}
		if req.AllowedIPs != nil {
			port.AllowedIPs = *req.AllowedIPs
		}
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
			if body["idempotency_key"] == "start-api" {
				_ = json.NewEncoder(w).Encode(api.SandboxCommandStartResult{Handle: "c0123456789abcdef", Replayed: true, ExitCode: new(int)})
				return
			}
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
	case op == "/exec/c0123456789abcdef/stats" && r.Method == http.MethodGet:
		_ = json.NewEncoder(w).Encode(api.SandboxCommandStats{Handle: "c0123456789abcdef", ExitCode: new(int),
			SandboxCommandTermination: api.SandboxCommandTermination{TerminationReason: "exited", Diagnostics: &api.SandboxCommandDiagnostics{CPUThrottledMillis: new(uint64(55))}},
			SandboxCommandUsage:       &api.SandboxCommandUsage{WallTimeMillis: 90, CPUUserMillis: 7, CPUSystemMillis: 3, PeakMemoryBytes: 8192}})
	case op == "/exec/c1111111111111111/stats" && r.Method == http.MethodGet:
		if r.URL.RawQuery == "live=true" {
			_ = json.NewEncoder(w).Encode(api.SandboxCommandStats{Handle: "c1111111111111111", Running: true, Live: &api.SandboxCommandLiveStats{ProcessCount: 2, RSSBytes: 4096, Partial: true}})
			return
		}
		_ = json.NewEncoder(w).Encode(api.SandboxCommandStats{Handle: "c1111111111111111", Running: true})
	case op == "/exec/c0123456789abcdef/ready" && r.Method == http.MethodPost:
		var req api.SandboxCommandReadyRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Path != "/health" || req.Port != 3000 || req.ExpectedStatus != 204 || req.TimeoutMillis != 900 {
			http.Error(w, "bad probe", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(api.SandboxCommandReadyResult{Handle: "c0123456789abcdef", Port: 3000, Ready: true, Reason: "ready", LastStatus: 204, Attempts: 2})
	case op == "/exec/h1" && r.Method == http.MethodGet:
		if f.outputAnswer != nil {
			_ = json.NewEncoder(w).Encode(f.outputAnswer(r))
			return
		}
		_ = json.NewEncoder(w).Encode(sandboxproto.ExecOutput{Command: sandboxproto.Command{Handle: "h1", Argv: []string{"npm"}}, Stdout: []byte("ready on :3000\n"), StdoutOffset: 15})
	case op == "/files" && r.Method == http.MethodGet:
		if r.URL.Query().Get("path") == "log" {
			_, _ = w.Write([]byte("a☀b"))
			return
		}
		_, _ = w.Write([]byte("package main\n"))
	case op == "/files:range" && r.Method == http.MethodGet:
		var page api.SandboxFileRange
		switch r.URL.RawQuery {
		case "max_bytes=3&offset=1&path=log":
			page = api.SandboxFileRange{Offset: 1, NextOffset: 4, Size: 5, Data: []byte("☀")}
		case "max_bytes=1&offset=4&path=log", "max_bytes=1&path=log&tail=true":
			page = api.SandboxFileRange{Offset: 4, NextOffset: 5, Size: 5, Data: []byte("b")}
		case "max_bytes=2&offset=0&path=log":
			page = api.SandboxFileRange{Offset: 0, NextOffset: 2, Size: 5, Data: []byte("a\xe2")}
		case "max_bytes=1&offset=1&path=log":
			page = api.SandboxFileRange{Offset: 1, NextOffset: 2, Size: 5, Data: []byte{0xe2}}
		default:
			http.Error(w, "unexpected range", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(page)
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
	case op == "/files:edit" && r.Method == http.MethodPost:
		var edit api.SandboxFileEditRequest
		before := strings.Repeat("a", 64)
		if json.NewDecoder(r.Body).Decode(&edit) != nil || edit.Path != "main.go" || edit.OldText != "debug" ||
			edit.NewText == nil || *edit.NewText != "" || edit.ExpectedMatches != 2 || r.URL.RawQuery != "" {
			http.Error(w, "unexpected edit", http.StatusBadRequest)
			return
		}
		if !edit.DryRun && edit.ExpectedSHA256 != before {
			api.WriteProblem(w, api.NewProblem(409, api.CodeSandboxFileConflict, "File conflict", "file changed"))
			return
		}
		_ = json.NewEncoder(w).Encode(api.SandboxFileEditResult{Path: edit.Path, Applied: !edit.DryRun, Matches: 2,
			BeforeSHA256: before, AfterSHA256: strings.Repeat("b", 64), BeforeBytes: 20, AfterBytes: 10})
	case op == "/workspace:baseline" && r.Method == http.MethodPost:
		var req api.SandboxWorkspaceBaselineRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.Path != "src" || !req.RetainText || !slices.Equal(req.ExcludeDirs, []string{"vendor"}) || r.URL.RawQuery != "" {
			http.Error(w, "unexpected baseline", 400)
			return
		}
		_ = json.NewEncoder(w).Encode(api.SandboxWorkspaceBaseline{BaselineID: testWorkspaceBaselineID, Path: "src", Files: 1, Bytes: 4, RetainedBytes: 4, RetainedFiles: 1})
	case op == "/workspace:restore" && r.Method == http.MethodPost:
		serveSandboxRestore(w, r)
	case op == "/workspace:apply" && r.Method == http.MethodPost:
		serveWorkspaceApply(w, r)
	case op == "/workspace:plan" && r.Method == http.MethodPost:
		serveWorkspacePlan(w, r)
	case op == "/workspace:undo" && r.Method == http.MethodPost:
		serveWorkspaceUndo(w, r)
	case op == "/workspace:diff" && r.Method == http.MethodPost:
		var req api.SandboxWorkspaceDiffRequest
		if json.NewDecoder(r.Body).Decode(&req) != nil || req.BaselineID != testWorkspaceBaselineID || !req.IncludePatches || req.Limit != 1 || r.URL.RawQuery != "" {
			http.Error(w, "unexpected comparison", 400)
			return
		}
		_ = json.NewEncoder(w).Encode(api.SandboxWorkspaceDiff{BaselineID: testWorkspaceBaselineID, Added: []string{}, Modified: []string{"src/main.go"}, Deleted: []string{}, TotalChanges: 2, NextAfter: "src/main.go",
			Details: []api.SandboxWorkspaceChange{{Path: "src/main.go", Before: &api.SandboxWorkspaceFile{Bytes: 4, SHA256: strings.Repeat("a", 64)}, After: &api.SandboxWorkspaceFile{Bytes: 4, SHA256: strings.Repeat("b", 64)}, Patch: "-old\n+new\n"}}})
	case op == "/files:search" && r.Method == http.MethodPost:
		var req api.SandboxFileSearchRequest
		want := api.SandboxFileSearchRequest{Path: "src", Text: "func", NameGlob: "*.go", Limit: 1, MaxDepth: 2, IgnoreCase: true, IncludeHidden: true}
		if json.NewDecoder(r.Body).Decode(&req) != nil || req != want || r.URL.RawQuery != "" {
			http.Error(w, "unexpected search", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"items":[{"path":"src/main.go","line":1,"offset":0,"preview":"func main() {"}],"entries_scanned":2,"bytes_scanned":80,"truncated":true,"reason":"limit"}`))
	case op == "/usage" && r.Method == http.MethodGet:
		_ = json.NewEncoder(w).Encode(api.SandboxUsage{SandboxID: id, RunningSeconds: 60, GBHours: 0.5,
			Estimate: api.SandboxUsageEstimate{AmountMillicents: 2500, RateMillicentsPerGBHour: 5000, Basis: "overage_rate"}})
	case op == "/stats" && r.Method == http.MethodGet:
		f.statsReads++
		history := make([]api.SandboxStatsSample, 30)
		for i := range history {
			history[i] = api.SandboxStatsSample{At: time.Unix(int64(1_800_000_000+5*i), 0).UTC(), CPUPercent: float64(i)}
		}
		cur := history[29]
		_ = json.NewEncoder(w).Encode(api.SandboxStats{SandboxID: id, State: "running", VCPUs: 2, MemoryLimitMB: 1024,
			IntervalSeconds: 5, Current: &cur, History: history})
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
	// As on the hosted bridge, apid does not serve the data plane: only the
	// edge does.
	apid := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer "+testSessionToken {
			api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such API route"))
			return
		}
		f.serveHTTP(w, r)
	}))
	t.Cleanup(apid.Close)
	opts.APIBase, opts.LogsAPIBase, opts.Token = apid.URL, backend.URL, testToken
	s, err := NewServer(api.NewClient(apid.URL, testToken), opts)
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
	if !names["gregale_get_sandbox_storage_insights"] || !names["gregale_preview_sandbox_storage_cleanup"] ||
		names["gregale_put_sandbox_cache_policy"] || names["gregale_delete_sandbox_cache_policy"] {
		t.Fatalf("unexpected read-only storage tools: %v", names)
	}
	if names["gregale_put_sandbox_job_definition_draft"] || names["gregale_promote_sandbox_job_definition"] {
		t.Fatal("read-only sandbox catalog exposes draft writes")
	}
	if !names["gregale_get_sandbox_job_definition_protection"] || names["gregale_put_sandbox_job_definition_protection"] || names["gregale_delete_sandbox_job_definition_protection"] {
		t.Fatal("unexpected protection tools for a read-only connection")
	}
	if names["gregale_put_sandbox_job_definition"] || names["gregale_run_sandbox_job_definition"] || names["gregale_rollback_sandbox_job_definition"] || !names["gregale_get_sandbox_job_definition"] || !names["gregale_list_sandbox_job_definitions"] {
		t.Fatalf("unexpected read-only job definition tools: %v", names)
	}
	if names["gregale_create_sandbox"] || names["gregale_checkout_sandbox_repo"] || names["gregale_run_sandbox_command"] || names[readSandboxJobArtifactFileTool] || names[listSandboxJobArtifactFilesTool] || names[summarizeSandboxJobReportTool] || names[compareSandboxJobsTool] || names[openSandboxJobDebugTool] || names[rerunSandboxJobFromWorkspaceTool] || names[readSandboxJobPatchTool] || !names["gregale_get_sandbox"] {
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
	cs, ctx = connectSandboxClient(t, f, Options{SandboxWrites: true, Environments: &EnvironmentConsent{}, Toolsets: []string{ToolsetSandbox}}, nil)
	names = listedTools(t, ctx, cs)
	if !names["gregale_get_sandbox_job_definition_protection"] || names["gregale_put_sandbox_job_definition_protection"] || names["gregale_delete_sandbox_job_definition_protection"] {
		t.Fatal("unexpected protection tools for a hosted sandbox writer without admin access")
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
	if len(f.exposed) != 1 || f.exposed[0].AllowedIPs != nil {
		t.Fatalf("exposed %+v; a call without allowed_ips must keep the port's list", f.exposed)
	}
	port = callTool(t, ctx, cs, "gregale_expose_sandbox_port", map[string]any{"sandbox_id": "sbx-new", "port": 3000, "allowed_ips": []string{"203.0.113.0/24"}}, false)
	if string(port["allowed_ips"]) != `["203.0.113.0/24"]` {
		t.Fatalf("restricted port = %v", port)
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

// The wait reads the session again, and a read does not say it was reused.
func TestCreateSandboxSaysItWasReused(t *testing.T) {
	f := newSandboxAPI()
	cs, ctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}, AllowWrites: true}, nil)
	for _, reuse := range []bool{true, false} {
		out := callTool(t, ctx, cs, "gregale_create_sandbox", map[string]any{"preset": "codex", "name": "triage", "get_or_create": reuse, "wait_seconds": 5}, false)
		if got := string(out["reused"]) == "true"; got != reuse || stringField(t, out, "state") != "ready" {
			t.Errorf("get_or_create %v: %v", reuse, out)
		}
	}
}

const testWorkspaceBaselineID = "c980754a-e652-467f-8e5c-063fbbac977a"

func TestSandboxCommandStatsTool(t *testing.T) {
	f := newSandboxAPI()
	cs, ctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}}, nil)
	if !listedTools(t, ctx, cs)[sandboxCommandStatsTool] {
		t.Fatal("stats missing on read-only connection")
	}
	args := map[string]any{"sandbox_id": "sbx-ready", "handle": "../bad"}
	callTool(t, ctx, cs, sandboxCommandStatsTool, args, true)
	if len(f.reads) > 0 || len(f.dataAuth) > 0 {
		t.Fatal("invalid handle reached session")
	}
	args["handle"] = "c1111111111111111"
	active := callTool(t, ctx, cs, sandboxCommandStatsTool, args, false)
	if string(active["running"]) != "true" || active["cpu_user_ms"] != nil {
		t.Fatalf("active %v", active)
	}
	args["live"] = true
	sampled := callTool(t, ctx, cs, sandboxCommandStatsTool, args, false)
	var live api.SandboxCommandLiveStats
	if err := json.Unmarshal(sampled["live"], &live); err != nil || live.ProcessCount != 2 || live.RSSBytes != 4096 || !live.Partial {
		t.Fatalf("sample %+v: %v", live, err)
	}
	args["handle"] = "c0123456789abcdef"
	done := callTool(t, ctx, cs, sandboxCommandStatsTool, args, false)
	if string(done["exit_code"]) != "0" || string(done["peak_memory_bytes"]) != "8192" || string(done["cpu_user_ms"]) != "7" ||
		stringField(t, done, "termination_reason") != "exited" || !strings.Contains(string(done["diagnostics"]), `"cpu_throttled_ms":55`) ||
		len(f.execs) != 0 || len(f.dataAuth) != 3 {
		t.Fatalf("stats %v", done)
	}
}

func TestSandboxCommandKeyTool(t *testing.T) {
	f := newSandboxAPI()
	cs, ctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}, AllowWrites: true}, nil)
	const tool = "gregale_run_sandbox_command"
	args := map[string]any{"sandbox_id": "sbx-ready", "shell": "npm run dev", "idempotency_key": "start-api"}
	callTool(t, ctx, cs, tool, args, true)
	args["background"] = true
	for _, bad := range []string{"", "bad key", strings.Repeat("x", 129)} {
		args["idempotency_key"] = bad
		callTool(t, ctx, cs, tool, args, true)
	}
	if len(f.reads) != 0 || len(f.execs) != 0 {
		t.Fatal("invalid command looked up session")
	}
	args["idempotency_key"] = "start-api"
	args["limits"] = map[string]any{"cpu_millicores": 500}
	args["run_as"] = "root"
	callTool(t, ctx, cs, tool, args, true)
	if len(f.reads) != 0 {
		t.Fatal("limited root command looked up session")
	}
	delete(args, "run_as")
	out := callTool(t, ctx, cs, tool, args, false)
	if len(f.execs) != 2 || f.execs[0]["idempotency_key"] != "start-api" || f.execs[1]["idempotency_key"] != "start-api" {
		t.Fatal("plan limit retry lost the command key")
	}
	for _, req := range f.execs {
		if l, ok := req["limits"].(map[string]any); !ok || l["cpu_millicores"] != float64(500) {
			t.Errorf("missing limits: %v", req)
		}
	}
	if string(out["replayed"]) != "true" || string(out["running"]) != "false" || string(out["exit_code"]) != "0" || out["idempotency_key"] != nil {
		t.Fatalf("incorrect replay state: %v", out)
	}
}

func TestSandboxCommandWaits(t *testing.T) {
	f := newSandboxAPI()
	cs, ctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}}, nil)
	const tool = "gregale_get_sandbox_command"
	args := map[string]any{"sandbox_id": "sbx-ready", "handle": "h1", "stdout_offset": 10, "stderr_offset": 4, "wait_for": "output"}
	callTool(t, ctx, cs, tool, args, true)
	args["wait_for"], args["wait_seconds"] = "other", 3
	callTool(t, ctx, cs, tool, args, true)
	if len(f.reads) != 0 || len(f.dataAuth) != 0 {
		t.Fatal("invalid wait reached session lookup")
	}
	queries := make(chan string, 5)
	f.outputAnswer = func(r *http.Request) sandboxproto.ExecOutput {
		q := r.URL.Query()
		if q.Get("stdout_offset") != "10" || q.Get("stderr_offset") != "4" {
			t.Errorf("missing cursors: %v", q)
		}
		queries <- q.Get("wait_for") + "/" + q.Get("wait_ms")
		out := sandboxproto.ExecOutput{Command: sandboxproto.Command{Handle: "h1", Running: true}, WaitedFor: q.Get("wait_for"), StdoutOffset: 10, StderrOffset: 4}
		if out.WaitedFor == "output" {
			out.Stderr, out.StderrOffset = []byte("hi"), 6
		}
		return out
	}
	delete(args, "wait_for")
	page := callTool(t, ctx, cs, tool, args, false)
	if string(page["running"]) != "true" || <-queries != "exit/3000" || len(f.dataAuth) != 1 {
		t.Fatalf("completion wait should return one page on timeout: %v", page)
	}
	args["wait_for"] = "output"
	page = callTool(t, ctx, cs, tool, args, false)
	if stringField(t, page, "stderr") != "hi" || string(page["stderr_offset"]) != "6" || <-queries != "output/3000" || len(f.dataAuth) != 2 {
		t.Fatalf("output wait: %v", page)
	}
	delete(args, "wait_for")
	delete(args, "wait_seconds")
	callTool(t, ctx, cs, tool, args, false)
	if <-queries != "/" || len(f.dataAuth) != 3 {
		t.Fatal("immediate read sent wait parameters")
	}
}

func TestSandboxCommandWaitLegacyServer(t *testing.T) {
	f := newSandboxAPI()
	cs, ctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}}, nil)
	f.outputAnswer = func(r *http.Request) sandboxproto.ExecOutput {
		q := r.URL.Query()
		if len(f.dataAuth) == 1 {
			if q.Get("wait_for") != "exit" {
				t.Errorf("missing initial wait: %v", q)
			}
			return sandboxproto.ExecOutput{Command: sandboxproto.Command{Handle: "h1", Running: true}, Stdout: []byte("data"), StdoutOffset: 4}
		}
		if q.Has("wait_for") || q.Has("wait_ms") {
			t.Errorf("legacy poll repeated wait parameters: %v", q)
		}
		return sandboxproto.ExecOutput{Command: sandboxproto.Command{Handle: "h1", ExitCode: new(int)}, Stdout: []byte("data"), StdoutOffset: 4}
	}
	args := map[string]any{"sandbox_id": "sbx-ready", "handle": "h1", "wait_seconds": 3}
	page := callTool(t, ctx, cs, "gregale_get_sandbox_command", args, false)
	if len(f.dataAuth) != 2 || string(page["exit_code"]) != "0" || stringField(t, page, "stdout") != "data" {
		t.Fatalf("legacy wait: %v", page)
	}
}

func TestSandboxStackTools(t *testing.T) {
	for _, name := range []string{startSandboxStackTool, waitSandboxStackTool, retrySandboxStackTool} {
		if !sandboxForegroundTools[name] {
			t.Fatalf("%s must allow the full stack wait", name)
		}
	}
	f := newSandboxAPI()
	ro, rctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}}, nil)
	tools := listedTools(t, rctx, ro)
	if tools[startSandboxStackTool] || tools[stopSandboxStackTool] || tools[retrySandboxStackTool] || !tools[getSandboxStackTool] || !tools[waitSandboxStackTool] {
		t.Fatal("unexpected stack write permissions")
	}
	rw, ctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}, SandboxWrites: true}, nil)
	services := map[string]any{"api": map[string]any{"cmd": []string{"app"}, "depends_on": map[string]string{"db": "ready"}}}
	args := map[string]any{"sandbox_id": "sbx-ready", "services": services}
	callTool(t, ctx, rw, startSandboxStackTool, args, true)
	callTool(t, ctx, rw, retrySandboxStackTool, map[string]any{"sandbox_id": "sbx-ready", "service": "api", "failed": true}, true)
	callTool(t, rctx, ro, waitSandboxStackTool, map[string]any{"sandbox_id": "sbx-ready", "wait_ms": 60001}, true)
	if len(f.reads) > 0 {
		t.Fatal("invalid graph reached sandbox")
	}
	services["db"] = map[string]any{"cmd": []string{"server"}, "readiness": map[string]any{"port": 3000}}
	callTool(t, ctx, rw, startSandboxStackTool, args, false)
	key := map[string]any{"sandbox_id": "sbx-ready"}
	callTool(t, rctx, ro, getSandboxStackTool, key, false)
	callTool(t, rctx, ro, waitSandboxStackTool, map[string]any{"sandbox_id": "sbx-ready", "wait_ms": 125}, false)
	callTool(t, ctx, rw, retrySandboxStackTool, map[string]any{"sandbox_id": "sbx-ready", "service": "api", "idempotency_key": "retry-1", "wait_ms": 200}, false)
	callTool(t, ctx, rw, stopSandboxStackTool, key, false)
	if len(f.dataAuth) != 5 || len(f.execs) != 0 {
		t.Fatal(f.dataAuth)
	}
}

func TestSandboxEventsTool(t *testing.T) {
	f := newSandboxAPI()
	ro, ctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}}, nil)
	args := map[string]any{"sandbox_id": "sbx-ready", "after": 3, "limit": 4, "service": "api", "type": "service.ready", "wait_ms": 30001}
	callTool(t, ctx, ro, listSandboxEventsTool, args, true)
	if len(f.reads) > 0 || len(f.dataAuth) > 0 {
		t.Fatal("invalid request reached sandbox")
	}
	args["wait_ms"] = 500
	out := callTool(t, ctx, ro, listSandboxEventsTool, args, false)
	if string(out["next_after"]) != "5" || !strings.Contains(string(out["items"]), "service.ready") || len(f.dataAuth) != 1 || len(f.execs) > 0 {
		t.Fatal(out)
	}
}

func TestSandboxNamedServiceTools(t *testing.T) {
	f := newSandboxAPI()
	ro, rctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}}, nil)
	names := listedTools(t, rctx, ro)
	for _, tool := range []string{startSandboxServiceTool, stopSandboxServiceTool, restartSandboxServiceTool, deleteSandboxServiceTool} {
		if names[tool] {
			t.Errorf("write tool %s on read-only connection", tool)
		}
	}
	rw, ctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}, SandboxWrites: true}, nil)
	args := map[string]any{"sandbox_id": "sbx-ready", "name": "api", "shell": "npm run dev", "readiness": map[string]any{"port": 2773}}
	callTool(t, ctx, rw, startSandboxServiceTool, args, true)
	callTool(t, rctx, ro, getSandboxServiceTool, map[string]any{"sandbox_id": "sbx-ready", "name": "../bad"}, true)
	if len(f.reads) > 0 || len(f.dataAuth) > 0 {
		t.Fatal("invalid request reached sandbox")
	}
	args["readiness"] = map[string]any{"port": 3000, "path": "/health"}
	args["limits"] = map[string]any{"pids": 64}
	args["restart_policy"] = map[string]any{"mode": "on_failure", "max_restarts": 20}
	callTool(t, ctx, rw, startSandboxServiceTool, args, true)
	if len(f.reads) > 0 || len(f.dataAuth) > 0 {
		t.Fatal("invalid policy reached the sandbox")
	}
	args["restart_policy"] = map[string]any{"mode": "on_failure", "max_restarts": 2, "restart_on_unhealthy": true}
	callTool(t, ctx, rw, startSandboxServiceTool, args, true)
	args["health_check"] = map[string]any{"interval_ms": 500}
	callTool(t, ctx, rw, startSandboxServiceTool, args, true)
	if len(f.reads) > 0 || len(f.dataAuth) > 0 {
		t.Fatal("invalid health settings reached the sandbox")
	}
	args["health_check"] = map[string]any{"interval_ms": 15000}
	args["restart_on_edit"] = []string{"../bad"}
	callTool(t, ctx, rw, startSandboxServiceTool, args, true)
	if len(f.reads) > 0 || len(f.dataAuth) > 0 {
		t.Fatal("invalid edit path reached the sandbox")
	}
	args["restart_on_edit"] = []string{"src", "config/app.yml"}
	started := callTool(t, ctx, rw, startSandboxServiceTool, args, false)
	var paths []string
	if json.Unmarshal(started["restart_on_edit"], &paths) != nil || !slices.Equal(paths, []string{"src", "config/app.yml"}) {
		t.Fatal(started)
	}
	if started["restart_policy"] == nil || started["health"] == nil || started["health_check"] == nil {
		t.Fatal("missing service supervision status")
	}
	if stringField(t, started, "handle") != "c0123456789abcdef" {
		t.Fatal(started)
	}
	callTool(t, rctx, ro, listSandboxServicesTool, map[string]any{"sandbox_id": "sbx-ready"}, false)
	key := map[string]any{"sandbox_id": "sbx-ready", "name": "api"}
	callTool(t, rctx, ro, getSandboxServiceTool, key, false)
	for _, action := range []struct{ tool, state string }{{stopSandboxServiceTool, "stopped"}, {restartSandboxServiceTool, "running"}, {deleteSandboxServiceTool, "removed"}} {
		out := callTool(t, ctx, rw, action.tool, key, false)
		if stringField(t, out, "state") != action.state {
			t.Fatalf("%s %v", action.tool, out)
		}
	}
	if len(f.dataAuth) != 6 || len(f.execs) > 0 {
		t.Fatal("service actions must use the session data plane")
	}
}

func TestSandboxWaitServiceTool(t *testing.T) {
	f := newSandboxAPI()
	ro, rctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}}, nil)
	if listedTools(t, rctx, ro)[waitSandboxServiceTool] {
		t.Fatal("service check enabled in read-only mode")
	}
	rw, ctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}, AllowWrites: true}, nil)
	args := map[string]any{"sandbox_id": "sbx-ready", "handle": "c0123456789abcdef", "port": 2773, "path": "/health", "expected_status": 204, "timeout_ms": 900}
	callTool(t, ctx, rw, waitSandboxServiceTool, args, true)
	if len(f.reads) != 0 || len(f.dataAuth) != 0 {
		t.Fatal("reserved port reached session lookup")
	}
	args["port"] = 3000
	out := callTool(t, ctx, rw, waitSandboxServiceTool, args, false)
	if stringField(t, out, "reason") != "ready" || string(out["last_status"]) != "204" || len(f.execs) != 0 ||
		len(f.dataAuth) != 1 || f.dataAuth[0] != "Bearer "+testSessionToken {
		t.Fatalf("unexpected service check %+v", out)
	}
}

func TestSandboxWorkspaceTrackingTools(t *testing.T) {
	f := newSandboxAPI()
	ro, rctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}}, nil)
	names := listedTools(t, rctx, ro)
	if names[createWorkspaceBaselineTool] || !names[diffWorkspaceTool] {
		t.Fatal("unexpected read-only tracking tools")
	}
	rw, ctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}, AllowWrites: true}, nil)
	callTool(t, ctx, rw, createWorkspaceBaselineTool, map[string]any{"sandbox_id": "sbx-ready", "exclude_dirs": []string{"../x"}}, true)
	callTool(t, rctx, ro, diffWorkspaceTool, map[string]any{"sandbox_id": "sbx-ready", "baseline_id": "wrong"}, true)
	if len(f.reads) != 0 {
		t.Fatal("invalid arguments looked up a session")
	}
	base := callTool(t, ctx, rw, createWorkspaceBaselineTool, map[string]any{"sandbox_id": "sbx-ready", "path": "src", "exclude_dirs": []string{"vendor"}, "retain_text": true}, false)
	diff := callTool(t, rctx, ro, diffWorkspaceTool, map[string]any{"sandbox_id": "sbx-ready", "baseline_id": stringField(t, base, "baseline_id"), "include_patches": true, "limit": 1}, false)
	if stringField(t, diff, "next_after") != "src/main.go" || !strings.Contains(string(diff["details"]), "+new") || len(f.dataAuth) != 2 || len(f.execs) != 0 {
		t.Fatalf("unexpected diff: %v", diff)
	}
	if body, _ := json.Marshal([]any{base, diff}); strings.Contains(string(body), testSessionToken) {
		t.Fatal("exposed session token")
	}
}

func TestSandboxFileEditTool(t *testing.T) {
	const name = "gregale_edit_sandbox_file"
	f := newSandboxAPI()
	ro, ctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}}, nil)
	if listedTools(t, ctx, ro)[name] {
		t.Fatal("read-only connection lists the edit tool")
	}
	cs, ctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}, AllowWrites: true}, nil)
	args := map[string]any{"sandbox_id": "sbx-ready", "path": "main.go", "old_text": "debug", "new_text": "", "expected_matches": 2, "dry_run": true}
	preview := callTool(t, ctx, cs, name, args, false)
	if string(preview["applied"]) != "false" || string(preview["after_bytes"]) != "10" {
		t.Fatalf("preview: %v", preview)
	}
	args["dry_run"] = false
	args["expected_sha256"] = strings.Repeat("c", 64)
	if code := toolErrorCode(t, callTool(t, ctx, cs, name, args, true)); code != api.CodeSandboxFileConflict {
		t.Fatalf("conflict: %s", code)
	}
	args["expected_sha256"] = stringField(t, preview, "before_sha256")
	applied := callTool(t, ctx, cs, name, args, false)
	if string(applied["applied"]) != "true" || string(applied["matches"]) != "2" || len(f.execs) != 0 || len(f.dataAuth) != 3 {
		t.Fatalf("edit: %v", applied)
	}
	if body, _ := json.Marshal(applied); strings.Contains(string(body), testSessionToken) || strings.Contains(string(body), "debug") {
		t.Fatal("edit echoed the session token or file contents")
	}
}

func TestSandboxFileSearchTool(t *testing.T) {
	f := newSandboxAPI()
	cs, ctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}}, nil)
	const name = "gregale_search_sandbox_files"
	if !listedTools(t, ctx, cs)[name] {
		t.Fatal("search is missing from the read-only sandbox toolset")
	}
	callTool(t, ctx, cs, name, map[string]any{"sandbox_id": "sbx-ready", "name_glob": "["}, true)
	if len(f.dataAuth) != 0 || len(f.reads) != 0 {
		t.Fatal("invalid glob looked up the session")
	}
	out := callTool(t, ctx, cs, name, map[string]any{
		"sandbox_id": "sbx-ready", "name_glob": "*.go", "text": "func", "path": "src",
		"max_depth": 2, "limit": 1, "ignore_case": true, "include_hidden": true,
	}, false)
	if !strings.Contains(string(out["items"]), `"offset":0`) || stringField(t, out, "reason") != "limit" || string(out["truncated"]) != "true" {
		t.Fatalf("search result: %v", out)
	}
	if len(f.execs) != 0 || len(f.dataAuth) != 1 || f.dataAuth[0] != "Bearer "+testSessionToken {
		t.Fatal("expected one direct session search")
	}
}

func TestSandboxFileRangeTool(t *testing.T) {
	f := newSandboxAPI()
	cs, ctx := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	read := func(args map[string]any, fail bool) map[string]json.RawMessage {
		t.Helper()
		args["sandbox_id"], args["path"] = "sbx-ready", "log"
		return callTool(t, ctx, cs, "gregale_read_sandbox_file", args, fail)
	}
	read(map[string]any{"offset": -1}, true)
	read(map[string]any{"offset": 0, "tail": true}, true)
	if len(f.dataAuth) != 0 || len(f.reads) != 0 {
		t.Fatal("invalid ranges looked up the session")
	}
	for _, args := range []map[string]any{{"max_bytes": 2}, {"offset": 0, "max_bytes": 2}} {
		first := read(args, false)
		if stringField(t, first, "content") != "a" || string(first["next_offset"]) != "1" || string(first["truncated"]) != "true" {
			t.Fatalf("split rune: %v", first)
		}
	}
	middle := read(map[string]any{"offset": 1, "max_bytes": 3}, false)
	if stringField(t, middle, "content") != "☀" || string(middle["next_offset"]) != "4" || string(middle["size"]) != "5" {
		t.Fatalf("middle: %v", middle)
	}
	short := read(map[string]any{"offset": 1, "max_bytes": 1}, false)
	if stringField(t, short, "encoding") != "base64" || stringField(t, short, "content") != "4g==" || string(short["next_offset"]) != "2" {
		t.Fatalf("short: %v", short)
	}
	for _, args := range []map[string]any{{"offset": 4, "max_bytes": 1}, {"tail": true, "max_bytes": 1}} {
		last := read(args, false)
		if stringField(t, last, "content") != "b" || string(last["offset"]) != "4" || string(last["next_offset"]) != "5" || string(last["truncated"]) != "false" {
			t.Fatalf("last: %v", last)
		}
	}
	if len(f.execs) != 0 || len(f.dataAuth) != 6 {
		t.Fatalf("got %d execs, %d data calls", len(f.execs), len(f.dataAuth))
	}
}

// gregale_update_sandbox passes a paused retention on, 0 (the plan's) too
// (ADR-20261227171500).
func TestUpdateSandboxPausedRetention(t *testing.T) {
	f := newSandboxAPI()
	cs, ctx := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	callTool(t, ctx, cs, "gregale_update_sandbox", map[string]any{"sandbox_id": "sbx-paused", "paused_retention_s": 3153600000}, false)
	callTool(t, ctx, cs, "gregale_update_sandbox", map[string]any{"sandbox_id": "sbx-paused", "paused_retention_s": 0}, false)
	callTool(t, ctx, cs, "gregale_update_sandbox", map[string]any{"sandbox_id": "sbx-paused"}, true)
	if len(f.updates) != 2 || f.updates[0].PausedRetentionS == nil || *f.updates[0].PausedRetentionS != 3153600000 ||
		f.updates[1].PausedRetentionS == nil || *f.updates[1].PausedRetentionS != 0 {
		t.Fatalf("updates = %+v", f.updates)
	}
}

// gregale_pause_sandbox passes its mode on (ADR-20261224185300).
func TestPauseSandboxMode(t *testing.T) {
	f := newSandboxAPI()
	cs, ctx := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	callTool(t, ctx, cs, "gregale_pause_sandbox", map[string]any{"sandbox_id": "sbx-ready"}, false)
	callTool(t, ctx, cs, "gregale_pause_sandbox", map[string]any{"sandbox_id": "sbx-ready", "mode": "filesystem"}, false)
	callTool(t, ctx, cs, "gregale_pause_sandbox", map[string]any{"sandbox_id": "sbx-ready", "mode": "disk"}, true)
	if len(f.pauses) != 2 || f.pauses[0].Mode != "" || f.pauses[1].Mode != api.SandboxPauseFilesystem {
		t.Fatalf("pauses = %+v", f.pauses)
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

func TestSandboxCheckoutFromMCP(t *testing.T) {
	newClient := func(t *testing.T, f *sandboxAPI) (*mcp.ClientSession, context.Context) {
		return connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	}
	t.Run("existing session", func(t *testing.T) {
		f := newSandboxAPI()
		cs, ctx := newClient(t, f)
		args := map[string]any{
			"sandbox_id": "sbx-ready", "repository": "acme/private", "ref": "refs/tags/v1", "installation_id": 17,
			"idempotency_key": "recover-checkout",
		}
		want := api.SandboxCheckoutRequest{Repository: "acme/private", Ref: "refs/tags/v1", InstallationID: 17}
		for range 2 {
			out := callTool(t, ctx, cs, "gregale_checkout_sandbox_repo", args, false)
			if stringField(t, out, "workdir") != "/workspace/checkout-123/repo" || stringField(t, out, "commit_sha") != strings.Repeat("a", 40) {
				t.Fatalf("checkout = %v", out)
			}
		}
		if !slices.Equal(f.checkouts, []api.SandboxCheckoutRequest{want, want}) ||
			!slices.Equal(f.checkoutKeys, []string{"recover-checkout", "recover-checkout"}) || len(f.dataAuth) != 0 {
			t.Fatalf("API requests = %+v with keys %v", f.checkouts, f.checkoutKeys)
		}
	})
	for _, status := range []string{"ready", "needs_checkout", "failed"} {
		t.Run(status, func(t *testing.T) {
			f := newSandboxAPI()
			cs, ctx := newClient(t, f)
			wait := 5
			if status == "needs_checkout" {
				wait = 0
			}
			if status == "failed" {
				f.checkoutProblem = api.NewProblem(http.StatusForbidden, api.CodeGitHubRepoNotAccessible, "Repository is not accessible", "grant repository access")
			}
			out := callTool(t, ctx, cs, "gregale_create_sandbox", map[string]any{
				"preset": "codex", "wait_seconds": wait, "checkout": map[string]any{"repository": "acme/private"},
			}, false)
			if stringField(t, out, "id") != "sbx-new" || stringField(t, out, "checkout_status") != status {
				t.Fatalf("create with checkout = %v", out)
			}
			key := stringField(t, out, "checkout_idempotency_key")
			if !api.ValidSandboxJobKey(key) || status != "needs_checkout" && !slices.Equal(f.checkoutKeys, []string{key}) {
				t.Fatalf("create returned checkout key %q, sent keys %v", key, f.checkoutKeys)
			}
			switch status {
			case "ready":
				var receipt api.SandboxCheckout
				if err := json.Unmarshal(out["checkout"], &receipt); err != nil || receipt.SandboxID != "sbx-new" || receipt.Workdir == "" {
					t.Fatalf("receipt = %+v, %v", receipt, err)
				}
			case "failed":
				var problem api.Problem
				if err := json.Unmarshal(out["checkout_error"], &problem); err != nil || problem.Code != api.CodeGitHubRepoNotAccessible {
					t.Fatalf("checkout failure = %+v, %v", problem, err)
				}
			case "needs_checkout":
				if len(f.checkouts) != 0 {
					t.Fatalf("checkout called before sandbox was ready: %v", f.checkouts)
				}
			}
			if strings.Contains(string(out["token"]), testSessionToken) {
				t.Fatal("create with checkout exposed the session token")
			}
		})
	}
}

func TestSandboxDoctorToolsKeepInspectionAndProbeSeparate(t *testing.T) {
	f := newSandboxAPI()
	cs, ctx := connectSandboxClient(t, f, Options{Toolsets: []string{ToolsetSandbox}}, nil)
	names := listedTools(t, ctx, cs)
	if !names["gregale_sandbox_doctor"] || names["gregale_probe_sandbox_provider"] {
		t.Fatalf("unexpected diagnostic tools in read-only catalog: %v", names)
	}
	args := map[string]any{"sandbox_id": "sbx-ready"}
	out := callTool(t, ctx, cs, "gregale_sandbox_doctor", args, false)
	if len(out["probe"]) != 0 || !strings.Contains(string(out["egress"]), `"mode":"web"`) || len(f.execs) != 0 {
		t.Fatalf("passive report = %v, exec requests = %v", out, f.execs)
	}

	f.execAnswer = func(_ map[string]any) (int, any) {
		return http.StatusOK, api.SandboxForegroundExecResult{Stdout: `{"status":"reachable","http_status":401}`}
	}
	cs, ctx = connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	args["provider"] = "anthropic"
	out = callTool(t, ctx, cs, "gregale_probe_sandbox_provider", args, false)
	if !strings.Contains(string(out["probe"]), `"http_status":401`) || !strings.Contains(string(out["probe"]), `"status":"reachable"`) {
		t.Fatalf("unexpected Anthropic probe: %s", out["probe"])
	}
	for _, field := range out {
		if strings.Contains(string(field), testSessionToken) {
			t.Fatal("doctor exposed the session token")
		}
	}
}

func TestSandboxArtifactInspectionUsesTransferBudget(t *testing.T) {
	for _, name := range []string{
		listSandboxJobArtifactFilesTool, readSandboxJobArtifactFileTool,
		summarizeSandboxJobReportTool, compareSandboxJobsTool,
	} {
		got := managementToolTimeout(name, time.Second)
		if got < api.SandboxArchiveDownloadTimeout(1<<30) || got+15*time.Second > api.SandboxArchiveDownloadMaxTimeout {
			t.Errorf("%s uses %s, outside the intended artifact inspection budget", name, got)
		}
	}
}

func TestSandboxJobToolsCoverSnapshotAdmission(t *testing.T) {
	for name, work := range map[string]time.Duration{
		"gregale_start_sandbox_job":            0,
		"gregale_check_sandbox_job":            0,
		"gregale_check_sandbox_pipeline":       0,
		"gregale_check_sandbox_job_definition": 0,
		"gregale_run_sandbox_job_definition":   0,
		"gregale_rerun_sandbox_job":            0,
		openSandboxJobDebugTool:                sandboxMaxWait*time.Second + api.SandboxCheckoutTimeout,
		rerunSandboxJobFromWorkspaceTool:       api.SandboxWorkspaceCaptureTimeout,
	} {
		if got, want := managementToolTimeout(name, api.DefaultClientTimeout), api.SandboxJobSnapshotAdmissionTimeout+work; got <= want {
			t.Errorf("%s uses %s, want more than %s for admission and other work", name, got, want)
		}
	}
}

// TestResumeSandboxAcceptsOlderVolumeVersionsOnlyWhenAsked: the resume tool
// answers a refusal for a lost newer volume copy with its code and sends the
// acceptance only when the argument is set (ADR-20261209094558 amendment 1).
func TestResumeSandboxAcceptsOlderVolumeVersionsOnlyWhenAsked(t *testing.T) {
	f := newSandboxAPI()
	f.refuseResume = true
	cs, ctx := connectSandboxClient(t, f, Options{AllowWrites: true, Toolsets: []string{ToolsetSandbox}}, nil)
	out := callTool(t, ctx, cs, "gregale_resume_sandbox", map[string]any{"sandbox_id": "sbx-paused"}, true)
	if toolErrorCode(t, out) != api.CodeSandboxVolumeVersionBehind || !strings.Contains(stringField(t, out, "message"), "accept_older_volume_versions") {
		t.Fatalf("refused resume = %v", out)
	}
	callTool(t, ctx, cs, "gregale_resume_sandbox", map[string]any{"sandbox_id": "sbx-paused", "accept_older_volume_versions": true}, false)
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.resumes) != 2 || f.resumes[0].AcceptOlderVolumeVersions || !f.resumes[1].AcceptOlderVolumeVersions {
		t.Fatalf("resume bodies = %+v", f.resumes)
	}
}
