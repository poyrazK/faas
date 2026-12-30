// adr: 20261218142233 §6 — a call is checked against the version's input
// schema before it is recorded, a repeated Idempotency-Key answers with the
// first call, and the call worker runs it once from the ready checkpoint:
// the result on success, a tool error with the exit code and stderr tail
// otherwise.
package sandboxes_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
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
	if s.capped && a.GrantID != "" {
		return agentstore.SandboxToolCall{}, false, agentstore.ErrSandboxToolSpendCap
	}
	c := &agentstore.SandboxToolCall{ID: s.nextID("call"), AccountID: a.AccountID, CallerAccountID: a.CallerAccountID,
		GrantID: a.GrantID, ToolID: s.version.ToolID, VersionID: a.VersionID,
		ToolName: s.version.ToolName, N: s.version.N, State: api.SandboxToolCallQueued, Input: a.Input,
		IdempotencyKey: a.IdempotencyKey, CreatedAt: s.version.CreatedAt, PriceMillicents: a.PriceMillicents}
	s.calls = append(s.calls, c)
	return *c, true, nil
}

func (s *toolStore) SandboxToolCallByKey(_ context.Context, caller, key string) (agentstore.SandboxToolCall, error) {
	s.tmu.Lock()
	defer s.tmu.Unlock()
	for _, c := range s.calls {
		if c.IdempotencyKey == key && c.CallerAccountID == caller {
			return *c, nil
		}
	}
	return agentstore.SandboxToolCall{}, agentstore.ErrNotFound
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
		if s.paced && time.Now().Before(s.nextAt[c.ID]) {
			continue
		}
		if c.State == api.SandboxToolCallQueued || c.State == api.SandboxToolCallRunning {
			out := *c
			out.Command, out.TimeoutSec, out.OutputSchema = s.version.Command, s.version.TimeoutSec, s.version.OutputSchema
			out.ReadyCheckpointID, out.Deleted, out.Lease = s.version.Progress.ReadyCheckpointID, s.version.Deleted, "lease"
			return out, nil
		}
	}
	return agentstore.SandboxToolCall{}, agentstore.ErrNotFound
}

func (s *toolStore) SaveSandboxToolCall(_ context.Context, c agentstore.SandboxToolCall, delay time.Duration, release bool) error {
	s.tmu.Lock()
	defer s.tmu.Unlock()
	if !release && s.fenceErr != nil {
		return s.fenceErr
	}
	if release && s.saveErr != nil {
		return s.saveErr
	}
	if c.Lease != "lease" {
		return agentstore.ErrSandboxToolCallLeaseLost
	}
	for i, old := range s.calls {
		if old.ID == c.ID {
			c.Command, c.OutputSchema, c.ReadyCheckpointID, c.Lease = nil, nil, "", ""
			s.calls[i] = &c
			if s.nextAt == nil {
				s.nextAt = map[string]time.Time{}
			}
			s.nextAt[c.ID] = time.Now().Add(delay)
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

// runToolCall steps the call worker until the call is done.
func runToolCall(t *testing.T, f *fixture, ts *toolStore, id string) agentstore.SandboxToolCall {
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

// The running workers take a short call from queued to done in well under the
// seconds their idle tick and slow pace would add: a new call wakes one, and
// a new run is looked at often.
func TestToolCallWorkersFinishAShortCallQuickly(t *testing.T) {
	f, ts := readyTool(t, &guest{stdout: `{"score":0.9}`})
	ts.tmu.Lock()
	ts.paced = true
	ts.tmu.Unlock()
	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan struct{})
	go func() { defer close(stopped); f.h.RunToolCalls(ctx) }()
	defer func() { cancel(); <-stopped }()
	time.Sleep(100 * time.Millisecond) // the workers found nothing and wait for a tick

	start := time.Now()
	var c api.SandboxToolCall
	if code := callTool(t, f, `{"input":{"ticker":"ACME"}}`, "k-fast", &c); code != http.StatusAccepted {
		t.Fatalf("call = %d", code)
	}
	for time.Since(start) < 10*time.Second {
		got, err := ts.SandboxToolCall(ctx, account, c.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.State == api.SandboxToolCallSucceeded {
			// The start, dispatch and read paces are 0.2 s each; the old ones
			// were 2 s, 1 s and up to a second's tick after each.
			if took := time.Since(start); took > 2*time.Second {
				t.Fatalf("the call took %s", took)
			}
			return
		}
		if got.Run.SessionID != "" {
			ts.setSession(got.Run.SessionID, agentstore.SandboxReady)
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("the call did not finish")
}

// An old run is looked at no more often than before.
func TestToolRunDelaySlowsDown(t *testing.T) {
	now := time.Now()
	h := &sandboxes.Handler{Now: func() time.Time { return now }}
	for _, tc := range []struct{ age, want time.Duration }{
		{0, 200 * time.Millisecond}, {3 * time.Second, 500 * time.Millisecond}, {10 * time.Second, 2 * time.Second}, {time.Minute, 2 * time.Second},
	} {
		started := now.Add(-tc.age)
		if got := h.ToolRunDelay(&agentstore.SandboxToolRun{StartedAt: &started}, 2*time.Second); got != tc.want {
			t.Errorf("a run started %s ago waits %s, want %s", tc.age, got, tc.want)
		}
	}
	if got := h.ToolRunDelay(&agentstore.SandboxToolRun{}, 2*time.Second); got != 2*time.Second {
		t.Errorf("a run with no start waits %s, want 2s", got)
	}
}

// A wait longer than the request has left answers with the unfinished call,
// not with nothing (which the request budget turns into an error).
func TestToolCallWaitAnswersWithinTheRequestBudget(t *testing.T) {
	f, ts := readyTool(t, &guest{stdout: `{"score":0.9}`})
	var first api.SandboxToolCall
	if code := callTool(t, f, `{"input":{"ticker":"ACME"}}`, "k-wait", &first); code != http.StatusAccepted {
		t.Fatalf("call = %d", code)
	}
	for _, tc := range []struct {
		name, method, path, body string
		serve                    func(http.ResponseWriter, *http.Request)
		want                     int
	}{
		{"get", http.MethodGet, "/v1/sandbox-tools/analyze-report/calls/" + first.ID, "",
			func(w http.ResponseWriter, r *http.Request) { f.h.GetToolCall(w, r, pro()) }, http.StatusOK},
		{"post", http.MethodPost, "/v1/sandbox-tools/analyze-report/calls", `{"input":{"ticker":"BETA"}}`,
			func(w http.ResponseWriter, r *http.Request) { f.h.CallTool(w, r, pro()) }, http.StatusAccepted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
			defer cancel()
			r := httptest.NewRequest(tc.method, tc.path+"?wait=20", strings.NewReader(tc.body)).WithContext(ctx)
			r.SetPathValue("name", "analyze-report")
			r.SetPathValue("id", first.ID)
			w := httptest.NewRecorder()
			tc.serve(w, r)
			var got api.SandboxToolCall
			if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != tc.want || got.State != api.SandboxToolCallQueued {
				t.Fatalf("answer = %d %q, want %d with the queued call", w.Code, w.Body, tc.want)
			}
			if ctx.Err() != nil {
				t.Fatal("the answer came after the request's budget ended")
			}
		})
	}
	if len(ts.calls) != 2 {
		t.Fatalf("%d calls, want 2", len(ts.calls))
	}
	if time.Duration(api.SandboxToolCallWaitMaxSec)*time.Second+time.Second > api.RequestBudgetMax {
		t.Fatalf("SandboxToolCallWaitMaxSec (%d) does not fit in RequestBudgetMax (%s)", api.SandboxToolCallWaitMaxSec, api.RequestBudgetMax)
	}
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
	c := runToolCall(t, f, ts, first.ID)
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
	// A retry of a lost reply answers with the call as it is now, even once
	// the version is no longer ready to call.
	ts.tmu.Lock()
	ts.version.State = api.SandboxToolFailed
	ts.tmu.Unlock()
	var retry api.SandboxToolCall
	if code := callTool(t, f, `{"input":{"ticker":"ACME"}}`, "k-1", &retry); code != http.StatusOK || retry.ID != first.ID ||
		retry.State != api.SandboxToolCallSucceeded {
		t.Fatalf("retry = %d %+v", code, retry)
	}
	// The same key on another tool is a client error, never that tool's call.
	r = httptest.NewRequest(http.MethodPost, "/v1/sandbox-tools/other-tool/calls", strings.NewReader(`{"input":{}}`))
	r.SetPathValue("name", "other-tool")
	r.Header.Set("Idempotency-Key", "k-1")
	w = httptest.NewRecorder()
	f.h.CallTool(w, r, pro())
	var reused api.Problem
	_ = json.Unmarshal(w.Body.Bytes(), &reused)
	if reused.Code != api.CodeIdempotencyKeyReused {
		t.Fatalf("key on another tool = %d %s", w.Code, w.Body)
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
	c := runToolCall(t, f, ts, call.ID)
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
		`{"input":{"ticker":"A\u0000"}}`:       api.CodeSandboxToolInputInvalid,
	} {
		p = api.Problem{}
		if callTool(t, f, body, "", &p); p.Code != want {
			t.Errorf("%s: %+v, want %s", body, p, want)
		}
	}
	if callTool(t, f, `{"input":{"ticker":"ACME"}}`, strings.Repeat("k", 256), &p); p.Code != api.CodeValidation {
		t.Errorf("a 256-byte Idempotency-Key = %+v, want %s", p, api.CodeValidation)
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
	c := runToolCall(t, f, ts, call.ID)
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
	c := runToolCall(t, f, ts, call.ID)
	if c.State != api.SandboxToolCallFailed || c.ErrorCode != api.SandboxToolCallErrFiles || c.ExitCode == nil || *c.ExitCode != 0 {
		t.Fatalf("call = %+v", c)
	}
}

// TestToolCallRecordsItsSessionBeforeStarting: no session starts before its
// id is recorded, and a worker that dies right after the start leaves one
// the next worker goes on with, or closes when the call ends instead.
func TestToolCallRecordsItsSessionBeforeStarting(t *testing.T) {
	for name, deleted := range map[string]bool{"resumed": false, "deleted": true} {
		t.Run(name, func(t *testing.T) {
			f, ts := readyTool(t, &guest{stdout: `{"score":0.9}`})
			var call api.SandboxToolCall
			callTool(t, f, `{"input":{"ticker":"ACME"}}`, "", &call)
			ts.fenceErr = errors.New("database restarting")
			starts := len(ts.starts)
			if err := f.h.ProcessToolCall(t.Context(), ts); err == nil || len(ts.starts) != starts {
				t.Fatalf("started %d sessions without a record: %v", len(ts.starts)-starts, err)
			}
			ts.fenceErr, ts.saveErr = nil, errors.New("worker killed")
			if err := f.h.ProcessToolCall(t.Context(), ts); err == nil {
				t.Fatal("the killed worker's step succeeded")
			}
			live := liveToolSessions(ts)
			c, _ := ts.SandboxToolCall(t.Context(), account, call.ID)
			if len(live) != 1 || c.Run.SessionID != live[0] || !c.Run.Starting {
				t.Fatalf("recorded %+v, live %v", c.Run, live)
			}
			ts.saveErr, ts.version.Deleted = nil, deleted
			if err := f.h.ProcessToolCall(t.Context(), ts); err != nil {
				t.Fatal(err)
			}
			c, _ = ts.SandboxToolCall(t.Context(), account, call.ID)
			again := liveToolSessions(ts)
			if deleted {
				if c.State != api.SandboxToolCallFailed || len(again) != 0 {
					t.Fatalf("call %+v left sessions %v", c, again)
				}
				return
			}
			if len(again) != 1 || again[0] != live[0] || c.Run.SessionID != live[0] || c.Run.Starting || c.Run.StartedAt == nil {
				t.Fatalf("resumed as %+v with sessions %v, want %v", c.Run, again, live)
			}
			if done := runToolCall(t, f, ts, call.ID); done.State != api.SandboxToolCallSucceeded {
				t.Fatalf("call = %+v", done)
			}
		})
	}
}

// TestToolCallJudgesAnExitedRunWhoseSessionEnded: a command that finished
// before its session ended is judged on its output, not failed as a start.
func TestToolCallJudgesAnExitedRunWhoseSessionEnded(t *testing.T) {
	f, ts := readyTool(t, &guest{stdout: `{"score":0.9}`})
	var call api.SandboxToolCall
	callTool(t, f, `{"input":{"ticker":"ACME"}}`, "", &call)
	for range 8 {
		if err := f.h.ProcessToolCall(t.Context(), ts); err != nil && !errors.Is(err, agentstore.ErrNotFound) {
			t.Fatal(err)
		}
		c, _ := ts.SandboxToolCall(t.Context(), account, call.ID)
		if c.Run.Exited {
			ts.setSession(c.Run.SessionID, agentstore.SandboxClosed)
			break
		}
		if c.Run.SessionID != "" {
			ts.setSession(c.Run.SessionID, agentstore.SandboxReady)
		}
	}
	c := runToolCall(t, f, ts, call.ID)
	if c.State != api.SandboxToolCallSucceeded || string(c.Output) != `{"score":0.9}` {
		t.Fatalf("call = %s %s %s", c.State, c.ErrorCode, c.ErrorMessage)
	}
}

// TestToolCallOverdue: a command not sent within the start allowance never
// starts; one that exited is judged even when its files take past the
// budget; only a call stuck past the collection slack times out then.
func TestToolCallOverdue(t *testing.T) {
	created := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	start := time.Duration(api.SandboxToolCallStartSec) * time.Second
	budget := start + 60*time.Second
	for name, tc := range map[string]struct {
		run     agentstore.SandboxToolRun
		elapsed time.Duration
		overdue bool
	}{
		"starting, in the allowance":     {elapsed: start - time.Second},
		"not sent past the allowance":    {elapsed: start + time.Second, overdue: true},
		"sent late in the allowance":     {run: agentstore.SandboxToolRun{Handle: "h"}, elapsed: budget - time.Second},
		"not yet polled past the budget": {run: agentstore.SandboxToolRun{Handle: "h"}, elapsed: budget + 10*time.Second},
		"running past the poll slack":    {run: agentstore.SandboxToolRun{Handle: "h"}, elapsed: budget + 31*time.Second, overdue: true},
		"exited, collecting past budget": {run: agentstore.SandboxToolRun{Handle: "h", Exited: true}, elapsed: budget + time.Minute},
		"exited, archiving past budget":  {run: agentstore.SandboxToolRun{Handle: "h", Exited: true}, elapsed: budget + 10*time.Minute},
		"exited, stuck past the slack":   {run: agentstore.SandboxToolRun{Handle: "h", Exited: true}, elapsed: budget + 13*time.Minute, overdue: true},
		"ended, output still draining":   {run: agentstore.SandboxToolRun{Handle: "h", Ended: true}, elapsed: budget + time.Minute},
		"dispatching past the allowance": {run: agentstore.SandboxToolRun{Dispatching: true}, elapsed: start + time.Second},
	} {
		c := &agentstore.SandboxToolCall{CreatedAt: created, TimeoutSec: 60, Run: tc.run}
		if code, msg := sandboxes.ToolCallOverdue(c, created.Add(tc.elapsed)); (code != "") != tc.overdue {
			t.Errorf("%s: overdue %q %q, want %v", name, code, msg, tc.overdue)
		}
	}
}

// A result is read whole across polls; only dropped stdout is an overflow.
func TestAppendRunOutput(t *testing.T) {
	full := bytes.Repeat([]byte("x"), api.SandboxMCPStreamMaxBytes)
	var run agentstore.SandboxToolRun
	if more := sandboxes.AppendRunOutput(&run, sandboxproto.ExecOutput{Stdout: full, StdoutOffset: int64(len(full))}); !more || run.Overflow {
		t.Fatalf("a full read: more %v overflow %v", more, run.Overflow)
	}
	if more := sandboxes.AppendRunOutput(&run, sandboxproto.ExecOutput{Stdout: []byte("}"), StdoutOffset: int64(len(full)) + 1}); more ||
		run.Overflow || len(run.Stdout) != len(full)+1 {
		t.Fatalf("the last read: more %v overflow %v len %d", more, run.Overflow, len(run.Stdout))
	}
	// Stderr the guest dropped leaves the result alone.
	run = agentstore.SandboxToolRun{}
	sandboxes.AppendRunOutput(&run, sandboxproto.ExecOutput{Stdout: []byte("{}"), StdoutOffset: 2, Stderr: []byte("log"),
		StderrOffset: 5 << 20, SkippedOutput: true})
	if run.Overflow {
		t.Fatal("dropped stderr marked the result overflowed")
	}
	// Stdout the guest dropped is an overflow.
	run = agentstore.SandboxToolRun{}
	sandboxes.AppendRunOutput(&run, sandboxproto.ExecOutput{Stdout: []byte("{}"), StdoutOffset: 5 << 20, SkippedOutput: true})
	if !run.Overflow {
		t.Fatal("dropped stdout was not an overflow")
	}
	// The guest keeps the last SandboxToolOutputMaxBytes of stdout, so a
	// result one byte longer, read as it is written, is an overflow too.
	run = agentstore.SandboxToolRun{}
	for range api.SandboxToolOutputMaxBytes / len(full) {
		sandboxes.AppendRunOutput(&run, sandboxproto.ExecOutput{Stdout: full, StdoutOffset: run.StdoutOffset + int64(len(full))})
	}
	rest := full[:api.SandboxToolOutputMaxBytes-len(run.Stdout)]
	sandboxes.AppendRunOutput(&run, sandboxproto.ExecOutput{Stdout: rest, StdoutOffset: run.StdoutOffset + int64(len(rest))})
	if run.Overflow || len(run.Stdout) != api.SandboxToolOutputMaxBytes {
		t.Fatalf("a result of the largest size: overflow %v len %d", run.Overflow, len(run.Stdout))
	}
	sandboxes.AppendRunOutput(&run, sandboxproto.ExecOutput{Stdout: []byte("x"), StdoutOffset: run.StdoutOffset + 1})
	if !run.Overflow {
		t.Fatal("a result one byte too long was not an overflow")
	}
}
