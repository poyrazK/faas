// adr: 20261218142233 §6 — a call is checked against the version's input
// schema before it is recorded, a repeated Idempotency-Key answers with the
// first call, and the call worker runs it once from the ready checkpoint:
// the result on success, a tool error with the exit code and stderr tail
// otherwise.
package sandboxes_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func (s *toolStore) CreateSandboxToolCall(_ context.Context, a agentstore.SandboxToolCallCreate) (agentstore.SandboxToolCall, bool, error) {
	s.tmu.Lock()
	defer s.tmu.Unlock()
	for _, c := range s.calls {
		if a.IdempotencyKey != "" && c.IdempotencyKey == a.IdempotencyKey && c.CallerAccountID == a.CallerAccountID {
			return *c, false, nil
		}
	}
	if s.version == nil || s.version.ID != a.VersionID || s.version.State != api.SandboxToolReady {
		return agentstore.SandboxToolCall{}, false, agentstore.ErrNotFound
	}
	c := &agentstore.SandboxToolCall{ID: s.nextID("call"), AccountID: a.AccountID, CallerAccountID: a.CallerAccountID,
		GrantID: a.GrantID, ToolID: s.version.ToolID, VersionID: a.VersionID,
		ToolName: s.version.ToolName, N: s.version.N, State: api.SandboxToolCallQueued, Input: a.Input,
		IdempotencyKey: a.IdempotencyKey, CreatedAt: s.version.CreatedAt, PriceMillicents: a.PriceMillicents}
	s.calls = append(s.calls, c)
	return *c, true, nil
}

func (s *toolStore) SandboxToolCall(_ context.Context, accountID, id string) (agentstore.SandboxToolCall, error) {
	s.tmu.Lock()
	defer s.tmu.Unlock()
	for _, c := range s.calls {
		if c.ID == id && (c.AccountID == accountID || c.CallerAccountID == accountID) {
			return *c, nil
		}
	}
	return agentstore.SandboxToolCall{}, agentstore.ErrNotFound
}

func (s *toolStore) ClaimSandboxToolCall(context.Context) (agentstore.SandboxToolCall, error) {
	s.tmu.Lock()
	defer s.tmu.Unlock()
	for _, c := range s.calls {
		if c.State == api.SandboxToolCallQueued || c.State == api.SandboxToolCallRunning {
			out := *c
			out.Command, out.TimeoutSec, out.OutputSchema = s.version.Command, s.version.TimeoutSec, s.version.OutputSchema
			out.ReadyCheckpointID, out.Deleted, out.Lease = s.version.Progress.ReadyCheckpointID, s.version.Deleted, "lease"
			return out, nil
		}
	}
	return agentstore.SandboxToolCall{}, agentstore.ErrNotFound
}

func (s *toolStore) SaveSandboxToolCall(_ context.Context, c agentstore.SandboxToolCall, _ time.Duration, _ bool) error {
	s.tmu.Lock()
	defer s.tmu.Unlock()
	if c.Lease != "lease" {
		return agentstore.ErrSandboxToolCallLeaseLost
	}
	for i, old := range s.calls {
		if old.ID == c.ID {
			c.Command, c.OutputSchema, c.ReadyCheckpointID, c.Lease = nil, nil, "", ""
			s.calls[i] = &c
			return nil
		}
	}
	return agentstore.ErrNotFound
}

func (s *toolStore) PruneSandboxToolCalls(context.Context) error { return nil }

// readyTool publishes analyze-report and runs its pipeline to ready.
func readyTool(t *testing.T, g *guest) (*fixture, *toolStore) {
	t.Helper()
	f, ts := toolFixture(t, g)
	publishAndBoot(t, f, ts)
	if v := runExample(t, f, ts); v.State != api.SandboxToolReady {
		t.Fatalf("version = %+v", v)
	}
	return f, ts
}

// callTool posts one call with key as its Idempotency-Key.
func callTool(t *testing.T, f *fixture, body, key string, out any) int {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/v1/sandbox-tools/analyze-report/calls", strings.NewReader(body))
	r.SetPathValue("name", "analyze-report")
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	w := httptest.NewRecorder()
	f.h.CallTool(w, r, pro())
	_ = json.Unmarshal(w.Body.Bytes(), out)
	return w.Code
}

// runCall steps the call worker until the call is done.
func runCall(t *testing.T, f *fixture, ts *toolStore, id string) agentstore.SandboxToolCall {
	t.Helper()
	for range 8 {
		if err := f.h.ProcessToolCall(t.Context(), ts); err != nil && !errors.Is(err, agentstore.ErrNotFound) {
			t.Fatal(err)
		}
		c, _ := ts.SandboxToolCall(t.Context(), account, id)
		if c.Run.SessionID != "" {
			ts.setSession(c.Run.SessionID, agentstore.SandboxReady)
		}
		if c.State == api.SandboxToolCallSucceeded || c.State == api.SandboxToolCallFailed {
			return c
		}
	}
	c, _ := ts.SandboxToolCall(t.Context(), account, id)
	t.Fatalf("the call did not finish: %+v", c)
	return c
}

func TestToolCallRunsOnceFromTheReadyCheckpoint(t *testing.T) {
	g := &guest{stdout: `{"score":0.9}`}
	f, ts := readyTool(t, g)
	ready := ts.current().Progress.ReadyCheckpointID
	var first, again api.SandboxToolCall
	if code := callTool(t, f, `{"input":{"ticker":"ACME"}}`, "k-1", &first); code != http.StatusAccepted ||
		first.State != api.SandboxToolCallQueued || first.Version != 1 {
		t.Fatalf("call = %d %+v", code, first)
	}
	if code := callTool(t, f, `{"input":{"ticker":"ACME"}}`, "k-1", &again); code != http.StatusOK || again.ID != first.ID ||
		len(ts.calls) != 1 {
		t.Fatalf("repeat = %d %+v (%d calls)", code, again, len(ts.calls))
	}
	inputs := len(g.inputs)
	c := runCall(t, f, ts, first.ID)
	if c.State != api.SandboxToolCallSucceeded || string(c.Output) != `{"score":0.9}` || c.ExitCode == nil || *c.ExitCode != 0 {
		t.Fatalf("call = %+v", c)
	}
	last := ts.starts[len(ts.starts)-1]
	if last.Ref != ready || last.DiskOnly || len(g.inputs) != inputs+1 || g.inputs[inputs] != `{"ticker":"ACME"}` {
		t.Fatalf("start %+v inputs %q", last, g.inputs)
	}
	var read api.SandboxToolCall
	r := httptest.NewRequest(http.MethodGet, "/v1/sandbox-tools/analyze-report/calls/"+first.ID+"?wait=1", nil)
	r.SetPathValue("name", "analyze-report")
	r.SetPathValue("id", first.ID)
	w := httptest.NewRecorder()
	f.h.GetToolCall(w, r, pro())
	_ = json.Unmarshal(w.Body.Bytes(), &read)
	if w.Code != http.StatusOK || read.State != api.SandboxToolCallSucceeded || string(read.Output) != `{"score":0.9}` {
		t.Fatalf("read = %d %s", w.Code, w.Body)
	}
}

func TestToolCallFailsWithTheCommandsError(t *testing.T) {
	g := &guest{stdout: `{"score":0.9}`}
	f, ts := readyTool(t, g)
	g.mu.Lock()
	g.stdout, g.exit = "", 3
	g.mu.Unlock()
	var call api.SandboxToolCall
	callTool(t, f, `{"input":{"ticker":"ACME"}}`, "", &call)
	c := runCall(t, f, ts, call.ID)
	if c.State != api.SandboxToolCallFailed || c.ErrorCode != api.SandboxToolCallErrTool || c.ExitCode == nil || *c.ExitCode != 3 ||
		c.StderrTail != "analyzing\n" {
		t.Fatalf("call = %+v", c)
	}
}

func TestToolCallRefusesBadInputAndUnreadyTools(t *testing.T) {
	f, ts := toolFixture(t, &guest{stdout: `{"score":1}`})
	var p api.Problem
	publishAndBoot(t, f, ts)
	if callTool(t, f, `{"input":{"ticker":"ACME"}}`, "", &p); p.Code != api.CodeSandboxToolNotReady {
		t.Fatalf("publishing = %+v", p)
	}
	runExample(t, f, ts)
	for body, want := range map[string]string{
		`{"input":{"ticker":1}}`:               api.CodeSandboxToolInputInvalid,
		`{"input":{}}`:                         api.CodeSandboxToolInputInvalid,
		`{}`:                                   api.CodeSandboxToolInputInvalid,
		`{"input":{"ticker":"A"},"version":2}`: api.CodeSandboxToolNotFound,
	} {
		p = api.Problem{}
		if callTool(t, f, body, "", &p); p.Code != want {
			t.Errorf("%s: %+v, want %s", body, p, want)
		}
	}
	if len(ts.calls) != 0 {
		t.Fatalf("refused calls recorded %d", len(ts.calls))
	}
}

func TestToolCallReturnsTheFilesItLeft(t *testing.T) {
	g := &guest{stdout: `{"score":0.9}`}
	f, ts := readyTool(t, g)
	g.mu.Lock()
	g.files = true
	g.mu.Unlock()
	var persisted []string
	f.h.PersistJobWorkspace = func(_ context.Context, sandboxID, _, directory, attemptID string) (api.PersistSandboxWorkspaceResponse, error) {
		persisted = append(persisted, sandboxID+" "+directory+" "+attemptID)
		return api.PersistSandboxWorkspaceResponse{SnapshotID: "snap-1", Bytes: 2048, SHA256: strings.Repeat("a", 64), Entries: 2}, nil
	}
	var call api.SandboxToolCall
	callTool(t, f, `{"input":{"ticker":"ACME"}}`, "", &call)
	c := runCall(t, f, ts, call.ID)
	if c.State != api.SandboxToolCallSucceeded || len(persisted) != 1 || !strings.Contains(persisted[0], " "+api.SandboxToolFilesDir+" ") {
		t.Fatalf("call = %+v persisted %q", c, persisted)
	}
	var files api.PersistSandboxWorkspaceResponse
	if err := json.Unmarshal(c.Files, &files); err != nil || files.SnapshotID != "snap-1" || files.Entries != 2 {
		t.Fatalf("files = %s (%v)", c.Files, err)
	}
	var read api.SandboxToolCall
	r := httptest.NewRequest(http.MethodGet, "/v1/sandbox-tools/analyze-report/calls/"+call.ID, nil)
	r.SetPathValue("name", "analyze-report")
	r.SetPathValue("id", call.ID)
	w := httptest.NewRecorder()
	f.h.GetToolCall(w, r, pro())
	_ = json.Unmarshal(w.Body.Bytes(), &read)
	if read.Files == nil || read.Files.SnapshotID != "snap-1" || read.Files.Bytes != 2048 {
		t.Fatalf("read = %s", w.Body)
	}
}

func TestToolCallFailsWhenItsFilesDoNotSave(t *testing.T) {
	g := &guest{stdout: `{"score":0.9}`, files: true}
	f, ts := readyTool(t, g)
	f.h.PersistJobWorkspace = func(context.Context, string, string, string, string) (api.PersistSandboxWorkspaceResponse, error) {
		return api.PersistSandboxWorkspaceResponse{}, errors.New("gateway timeout")
	}
	var call api.SandboxToolCall
	callTool(t, f, `{"input":{"ticker":"ACME"}}`, "", &call)
	c := runCall(t, f, ts, call.ID)
	if c.State != api.SandboxToolCallFailed || c.ErrorCode != api.SandboxToolCallErrFiles || c.ExitCode == nil || *c.ExitCode != 0 {
		t.Fatalf("call = %+v", c)
	}
}
