// adr: 20261027090016 amendment 4 — a browser session an agent run opens
// through the capability gateway is admitted like any gregale_browser
// session, linked to the run and capped per run; only that run acts on it.
package sandboxes_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"net/http"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// runSessions is what the fake store keeps of runs' sessions: the call
// that opened each, and the error the next admission answers.
type runSessions struct {
	byCall      map[agentstore.RunToolCall]string
	owner       map[string]string
	maxSessions int
	// kind and first are the first action of the last session opened.
	kind  string
	first agentstore.SandboxActionArgs
	err   error
}

func (f *fakeStore) RunToolSessionRoom(_ context.Context, _ string, _ agentstore.RunToolCall, _ int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if errors.Is(f.runs.err, agentstore.ErrRunToolSessionsFull) {
		return f.runs.err
	}
	return nil
}

func (f *fakeStore) CreateRunActionSession(ctx context.Context, a agentstore.SandboxAdmission, kind string, args agentstore.SandboxActionArgs,
	call agentstore.RunToolCall, maxSessions int) (agentstore.Sandbox, bool, error) {
	f.mu.Lock()
	f.runs.maxSessions = maxSessions
	if err := f.runs.err; err != nil {
		f.mu.Unlock()
		return agentstore.Sandbox{}, false, err
	}
	if id, ok := f.runs.byCall[call]; ok {
		defer f.mu.Unlock()
		for _, sb := range f.sessions {
			if sb.ID == id {
				return sb, true, nil
			}
		}
	}
	f.openArgs, f.runs.kind, f.runs.first = args, kind, args
	f.mu.Unlock()
	sb, err := f.CreateSandbox(ctx, a)
	if err != nil {
		return sb, false, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.runs.byCall == nil {
		f.runs.byCall, f.runs.owner = map[agentstore.RunToolCall]string{}, map[string]string{}
	}
	f.runs.byCall[call], f.runs.owner[sb.ID] = sb.ID, call.Run.RunID
	return sb, false, nil
}

func (f *fakeStore) CreateRunSandboxAction(ctx context.Context, run agentstore.RunCaller, sessionID, kind string, args agentstore.SandboxActionArgs,
	callID string, maxActions int) (agentstore.SandboxAction, bool, error) {
	f.mu.Lock()
	owner, err := f.runs.owner[sessionID], f.runs.err
	f.mu.Unlock()
	if err != nil {
		return agentstore.SandboxAction{}, false, err
	}
	if owner != run.RunID {
		return agentstore.SandboxAction{}, false, agentstore.ErrNotFound
	}
	return f.CreateSandboxAPIAction(ctx, run.AccountID, sessionID, kind, args, "run-call:"+callID, maxActions)
}

func runCall(runID, callID string) agentstore.RunToolCall {
	return agentstore.RunToolCall{Run: agentstore.RunCaller{AccountID: account, RunID: runID, LeaseToken: "lease-1", AgentID: "agent-1",
		AgentVersion: 1}, CallID: callID, Tool: "gregale_browser"}
}

func TestAdmitRunBrowserSession(t *testing.T) {
	f := newFixture(t)
	f.h.PreviewDomain = previewDomain
	ctx := context.Background()
	open := agentstore.BrowserOpen{URL: "https://example.com/", MaxChars: 4000}
	if _, _, p := f.h.AdmitRunBrowserSession(ctx, pro(), open, runCall("run-1", "call-1")); p == nil || p.Code != api.CodeSandboxUnsupported {
		t.Fatalf("with the switches off = %+v", p)
	}
	f.h.Browser, f.h.WebNetwork = true, true
	if _, _, p := f.h.AdmitRunBrowserSession(ctx, pro(), agentstore.BrowserOpen{URL: "http://10.0.0.1/", MaxChars: 4000},
		runCall("run-1", "call-1")); p == nil || p.Status >= 500 || len(f.store.sessions) != 0 {
		t.Fatalf("a private host: %+v, %d sessions", p, len(f.store.sessions))
	}

	sb, existing, p := f.h.AdmitRunBrowserSession(ctx, pro(), open, runCall("run-1", "call-1"))
	a, idx := f.store.admitted, api.PlanPro.PlanIndex()
	if p != nil || existing || f.store.runs.kind != "navigate" || !a.Browser || a.NetworkMode != api.SandboxNetworkWeb || len(a.Ports) != 0 || a.Task != nil ||
		a.IdleTimeoutSec != api.SandboxBrowserIdleCloseSec[idx] || f.store.openArgs.URL != open.URL || f.store.openArgs.MaxChars != 4000 {
		t.Fatalf("admitted %+v, %v, %+v, args %+v", a, existing, p, f.store.openArgs)
	}
	if f.store.runs.maxSessions != api.AgentRunToolSessionsMax[idx] {
		t.Fatalf("the run's cap = %d, want the plan's AgentRunToolSessionsMax %d", f.store.runs.maxSessions, api.AgentRunToolSessionsMax[idx])
	}
	again, existing, p := f.h.AdmitRunBrowserSession(ctx, pro(), open, runCall("run-1", "call-1"))
	if p != nil || !existing || again.ID != sb.ID || len(f.store.sessions) != 1 {
		t.Fatalf("a retried open: %+v, %v, %+v, %d sessions", again, existing, p, len(f.store.sessions))
	}

	// The store's refusals: the run's cap is a limit error with its limit
	// and what was asked; a run that ended answers like an unknown route.
	f.store.runs.err = agentstore.ErrRunToolSessionsFull
	_, _, p = f.h.AdmitRunBrowserSession(ctx, pro(), open, runCall("run-1", "call-2"))
	limit := api.AgentRunToolSessionsMax[idx]
	if p == nil || p.Code != api.CodeAgentLimit || !strings.Contains(p.Detail, "AgentRunToolSessionsMax") {
		t.Fatalf("an open past the run's cap = %+v", p)
	}
	if want := api.ErrAgentLimit(api.PlanPro, "AgentRunToolSessionsMax", limit, limit+1); p.Detail != want.Detail || p.Status != want.Status {
		t.Fatalf("the limit error = %+v, want %+v", p, want)
	}
	f.store.runs.err = agentstore.ErrRunNotRunning
	if _, _, p = f.h.AdmitRunBrowserSession(ctx, pro(), open, runCall("run-1", "call-3")); p == nil || p.Status != http.StatusNotFound {
		t.Fatalf("an ended run's open = %+v", p)
	}
	f.store.runs.err = errors.New("connection refused")
	if _, _, p = f.h.AdmitRunBrowserSession(ctx, pro(), open, runCall("run-1", "call-4")); p == nil || p.Status < 500 ||
		strings.Contains(p.Detail, "connection refused") {
		t.Fatalf("a store failure = %+v", p)
	}
	if len(f.store.sessions) != 1 {
		t.Fatalf("a refused open created a session: %d", len(f.store.sessions))
	}
}

func TestRunSessionAction(t *testing.T) {
	f := newFixture(t)
	f.h.PreviewDomain = previewDomain
	// The HTTP API's browser actions switch is not the run's.
	f.h.Browser, f.h.WebNetwork = true, true
	ctx := context.Background()
	sb, _, p := f.h.AdmitRunBrowserSession(ctx, pro(), agentstore.BrowserOpen{URL: "https://example.com/", MaxChars: 4000},
		runCall("run-1", "call-1"))
	if p != nil {
		t.Fatal(p)
	}
	click := agentstore.SandboxActionArgs{Ref: 3, MaxChars: 4000}
	seq, existing, p := f.h.RunSessionAction(ctx, pro(), runCall("run-1", "call-2"), sb.ID, "click", click)
	if p != nil || existing || seq != 1 {
		t.Fatalf("an action = %d, %v, %+v", seq, existing, p)
	}
	if again, existing, p := f.h.RunSessionAction(ctx, pro(), runCall("run-1", "call-2"), sb.ID, "click", click); p != nil || !existing || again != seq {
		t.Fatalf("a retried action = %d, %v, %+v", again, existing, p)
	}

	// Another run, and a session that does not exist, get the same refusal.
	_, _, other := f.h.RunSessionAction(ctx, pro(), runCall("run-2", "call-3"), sb.ID, "click", click)
	_, _, missing := f.h.RunSessionAction(ctx, pro(), runCall("run-1", "call-3"), "sbx-none", "click", click)
	if other == nil || missing == nil || other.Code != api.CodeValidation || other.Status != missing.Status ||
		strings.ReplaceAll(other.Detail, sb.ID, "ID") != strings.ReplaceAll(missing.Detail, "sbx-none", "ID") {
		t.Fatalf("another run's session = %+v; a missing one = %+v", other, missing)
	}
	if len(f.store.apiActions) != 1 {
		t.Fatalf("a refused action was recorded: %d actions", len(f.store.apiActions))
	}

	// The session's cap is the plan's, and a capture read has its own.
	f.store.actionErr = agentstore.ErrSandboxActionsFull
	if _, _, p := f.h.RunSessionAction(ctx, pro(), runCall("run-1", "call-4"), sb.ID, "snapshot", click); p == nil || p.Code != api.CodeAgentLimit ||
		!strings.Contains(p.Detail, "SandboxBrowserActionsMax") {
		t.Fatalf("an action past the cap = %+v", p)
	}
	f.store.actionErr = agentstore.ErrSandboxNotLive
	if _, _, p := f.h.RunSessionAction(ctx, pro(), runCall("run-1", "call-5"), sb.ID, "snapshot", click); p == nil || p.Code != api.CodeValidation ||
		!strings.Contains(p.Detail, "ended") {
		t.Fatalf("an action on an ended session = %+v", p)
	}
}

// The HTTP API does not act on a session a run opened.
func TestAPIRefusesActionsOnARunsSession(t *testing.T) {
	f := actionsFixture(t)
	f.store.threads["sbx-web"] = agentstore.SandboxThread{RunOpened: true}
	w, _ := f.act(t, "sbx-web", `{"kind":"snapshot"}`, "key-1")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), api.CodeSandboxAgentBrowser) ||
		!strings.Contains(w.Body.String(), "agent run") || len(f.store.apiActions) != 0 {
		t.Fatalf("act = %d %s, %d actions", w.Code, w.Body, len(f.store.apiActions))
	}
}

// A run's gregale_sandbox session is admitted like an agent thread's, with
// the workspace listing as its first action, and never with credentials.
func TestAdmitRunExecSession(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	for name, tc := range map[string]struct {
		acct state.Account
		open agentstore.ExecOpen
	}{
		"a plan without it": {state.Account{ID: account, Plan: api.PlanFree}, agentstore.ExecOpen{}},
		"two sources":       {pro(), agentstore.ExecOpen{Preset: "ubuntu", Image: "alpine:3"}},
		"the desktop":       {pro(), agentstore.ExecOpen{Preset: api.SandboxPresetDesktop}},
		"credentials": {pro(), agentstore.ExecOpen{Credentials: []api.SandboxCredential{{Env: "TOKEN", Hosts: []string{"api.example.com"},
			Secret: &api.SandboxCredentialSecret{Group: "prod", Key: "token"}}}}},
	} {
		if _, _, p := f.h.AdmitRunExecSession(ctx, tc.acct, tc.open, runCall("run-1", "call-1")); p == nil || p.Status >= 500 {
			t.Errorf("%s: admitted, or %+v", name, p)
		}
	}
	if len(f.store.sessions) != 0 {
		t.Fatalf("a refused open created %d sessions", len(f.store.sessions))
	}

	sb, existing, p := f.h.AdmitRunExecSession(ctx, pro(), agentstore.ExecOpen{}, runCall("run-1", "call-1"))
	a, idx := f.store.admitted, api.PlanPro.PlanIndex()
	if p != nil || existing || a.Browser || a.DesktopResolution != "" || len(a.Ports) != 0 || a.Task != nil ||
		a.IdleTimeoutSec != api.SandboxExecIdleCloseSec[idx] || len(a.Credentials) != 0 {
		t.Fatalf("admitted %+v, %v, %+v", a, existing, p)
	}
	if f.store.runs.kind != api.SandboxExecActionFileList || f.store.runs.first.Exec == nil ||
		f.store.runs.maxSessions != api.AgentRunToolSessionsMax[idx] {
		t.Fatalf("the first action = %q %+v, under a cap of %d", f.store.runs.kind, f.store.runs.first, f.store.runs.maxSessions)
	}
	again, existing, p := f.h.AdmitRunExecSession(ctx, pro(), agentstore.ExecOpen{}, runCall("run-1", "call-1"))
	if p != nil || !existing || again.ID != sb.ID || len(f.store.sessions) != 1 {
		t.Fatalf("a retried open: %+v, %v, %+v, %d sessions", again, existing, p, len(f.store.sessions))
	}

	f.store.runs.err = agentstore.ErrRunToolSessionsFull
	if _, _, p = f.h.AdmitRunExecSession(ctx, pro(), agentstore.ExecOpen{}, runCall("run-1", "call-2")); p == nil || p.Code != api.CodeAgentLimit ||
		!strings.Contains(p.Detail, "AgentRunToolSessionsMax") {
		t.Fatalf("an open past the run's cap = %+v", p)
	}
	f.store.runs.err = agentstore.ErrRunNotRunning
	if _, _, p = f.h.AdmitRunExecSession(ctx, pro(), agentstore.ExecOpen{}, runCall("run-1", "call-3")); p == nil || p.Status != http.StatusNotFound {
		t.Fatalf("an ended run's open = %+v", p)
	}
	f.store.runs.err = errors.New("connection refused")
	if _, _, p = f.h.AdmitRunExecSession(ctx, pro(), agentstore.ExecOpen{}, runCall("run-1", "call-4")); p == nil || p.Status < 500 ||
		strings.Contains(p.Detail, "connection refused") {
		t.Fatalf("a store failure = %+v", p)
	}

	// An exec action counts against the exec session's cap, and names it.
	f.store.runs.err = nil
	exec := agentstore.SandboxActionArgs{Exec: &api.SandboxExecAction{Shell: "true", TimeoutS: 30}}
	if seq, _, p := f.h.RunSessionAction(ctx, pro(), runCall("run-1", "call-5"), sb.ID, api.SandboxExecActionExec, exec); p != nil || seq != 1 {
		t.Fatalf("an exec = %d, %+v", seq, p)
	}
	f.store.actionErr = agentstore.ErrSandboxActionsFull
	_, _, p = f.h.RunSessionAction(ctx, pro(), runCall("run-1", "call-6"), sb.ID, api.SandboxExecActionExec, exec)
	if want := api.ErrAgentLimit(api.PlanPro, "SandboxExecActionsMax", api.SandboxExecActionsMax[idx], api.SandboxExecActionsMax[idx]+1); p == nil ||
		p.Detail != want.Detail {
		t.Fatalf("an exec past the cap = %+v, want %+v", p, want)
	}
}

// A desktop an agent run opens through the gateway is admitted like any
// gregale_desktop session, without credentials, linked to the run and
// capped per run; its first action screenshots the desktop.
func TestAdmitRunDesktopSession(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	first := agentstore.SandboxActionArgs{Screenshot: true}
	if _, _, p := f.h.AdmitRunDesktopSession(ctx, pro(), "", first, runCall("run-1", "call-1")); p == nil || p.Code != api.CodeSandboxUnsupported {
		t.Fatalf("without the desktop base = %+v", p)
	}
	f.h.DesktopBase, f.h.WebNetwork = true, true
	for name, tc := range map[string]struct {
		acct       state.Account
		resolution string
	}{
		"a plan without desktops": {state.Account{ID: account, Plan: api.PlanFree}, ""},
		"a screen too large":      {pro(), "9000x9000"},
		"not a screen":            {pro(), "wide"},
	} {
		if _, _, p := f.h.AdmitRunDesktopSession(ctx, tc.acct, tc.resolution, first, runCall("run-1", "call-1")); p == nil || p.Status >= 500 {
			t.Errorf("%s: admitted, or %+v", name, p)
		}
	}
	if len(f.store.sessions) != 0 {
		t.Fatalf("a refused open created %d sessions", len(f.store.sessions))
	}

	sb, existing, p := f.h.AdmitRunDesktopSession(ctx, pro(), "1920x1080", first, runCall("run-1", "call-1"))
	a, idx := f.store.admitted, api.PlanPro.PlanIndex()
	if p != nil || existing || a.Preset != api.SandboxPresetDesktop || a.DesktopResolution != "1920x1080" || a.Browser || len(a.Ports) != 0 ||
		a.Task != nil || len(a.Credentials) != 0 || a.IdleTimeoutSec != api.SandboxBrowserIdleCloseSec[idx] {
		t.Fatalf("admitted %+v, %v, %+v", a, existing, p)
	}
	if f.store.runs.kind != "desktop_screenshot" || !f.store.runs.first.Screenshot || f.store.runs.maxSessions != api.AgentRunToolSessionsMax[idx] {
		t.Fatalf("the first action = %q %+v, under a cap of %d", f.store.runs.kind, f.store.runs.first, f.store.runs.maxSessions)
	}
	again, existing, p := f.h.AdmitRunDesktopSession(ctx, pro(), "1920x1080", first, runCall("run-1", "call-1"))
	if p != nil || !existing || again.ID != sb.ID || len(f.store.sessions) != 1 {
		t.Fatalf("a retried open: %+v, %v, %+v, %d sessions", again, existing, p, len(f.store.sessions))
	}

	f.store.runs.err = agentstore.ErrRunToolSessionsFull
	if _, _, p = f.h.AdmitRunDesktopSession(ctx, pro(), "", first, runCall("run-1", "call-2")); p == nil || p.Code != api.CodeAgentLimit ||
		!strings.Contains(p.Detail, "AgentRunToolSessionsMax") {
		t.Fatalf("an open past the run's cap = %+v", p)
	}
	f.store.runs.err = agentstore.ErrRunNotRunning
	if _, _, p = f.h.AdmitRunDesktopSession(ctx, pro(), "", first, runCall("run-1", "call-3")); p == nil || p.Status != http.StatusNotFound {
		t.Fatalf("an ended run's open = %+v", p)
	}
}

// The gateway reads a kept screenshot as the screenshot endpoint serves
// it: as kept, scaled into a box, or a region of it.
func TestRunActionScreenshot(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, p := f.h.RunActionScreenshot(ctx, pro(), "sbx", 2, "", ""); p == nil {
		t.Fatal("a screenshot was read without anywhere to read it from")
	}
	files, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.h.Files = files
	var shot bytes.Buffer
	if err := jpeg.Encode(&shot, image.NewRGBA(image.Rect(0, 0, 1920, 1080)), &jpeg.Options{Quality: 70}); err != nil {
		t.Fatal(err)
	}
	key := "sandbox-screenshots/a/s/big.jpg"
	if err := files.Put(ctx, key, bytes.NewReader(shot.Bytes())); err != nil {
		t.Fatal(err)
	}
	f.store.actionResults = map[string]agentstore.SandboxActionResult{
		"sbx/2": {Kind: "desktop_click", State: "done", Screenshot: agentstore.SandboxScreenshot{Key: key, Bytes: int64(shot.Len())}},
		"sbx/3": {Kind: "desktop_windows", State: "done"},
	}
	for name, tc := range map[string]struct {
		fit, crop string
		want      image.Point
	}{
		"as kept":  {"", "", image.Point{X: 1920, Y: 1080}},
		"scaled":   {"1280x720", "", image.Point{X: 1280, Y: 720}},
		"a region": {"", "0,0,960,540", image.Point{X: 960, Y: 540}},
	} {
		got, p := f.h.RunActionScreenshot(ctx, pro(), "sbx", 2, tc.fit, tc.crop)
		cfg, err := jpeg.DecodeConfig(bytes.NewReader(got))
		if p != nil || err != nil || cfg.Width != tc.want.X || cfg.Height != tc.want.Y || len(got) > api.AgentCapabilityImageMaxBytes {
			t.Errorf("%s = %+v, %v, %dx%d in %d bytes", name, p, err, cfg.Width, cfg.Height, len(got))
		}
	}
	if got, _ := f.h.RunActionScreenshot(ctx, pro(), "sbx", 2, "", ""); !bytes.Equal(got, shot.Bytes()) {
		t.Error("a screenshot read as kept was re-encoded")
	}
	for name, tc := range map[string]struct {
		seq       int
		fit, crop string
		status    int
	}{
		"an action that kept none": {3, "", "", http.StatusNotFound},
		"no such action":           {9, "", "", http.StatusNotFound},
		"a fit that is no size":    {2, "wide", "", http.StatusUnprocessableEntity},
		"a region off the screen":  {2, "", "1900,1000,400,400", http.StatusUnprocessableEntity},
	} {
		if got, p := f.h.RunActionScreenshot(ctx, pro(), "sbx", tc.seq, tc.fit, tc.crop); p == nil || got != nil ||
			p.Status != tc.status && p.Status != http.StatusBadRequest {
			t.Errorf("%s = %d bytes, %+v", name, len(got), p)
		}
	}
}
