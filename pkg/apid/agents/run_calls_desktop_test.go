package agents_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/agenttools"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const runDesktopSession = "99999999-9999-9999-9999-999999999999"

// runDesktopFixture is a handler whose run may call gregale_desktop and has
// opened runDesktopSession, a 1920x1080 desktop whose action 4 kept the
// last screenshot, scaled. runBrowserSession is the run's too, opened with
// gregale_browser.
type runDesktopFixture struct {
	*runCallFixture
	sessions    *fakeBrowserSessions
	resolutions []string
	acts        []string
	shots       []string
	refuse      *api.Problem
}

func newRunDesktopFixture() *runDesktopFixture {
	f := &runDesktopFixture{runCallFixture: newRunCallFixture(), sessions: &fakeBrowserSessions{threads: map[string]agentstore.SandboxThread{
		runDesktopSession: {State: "ready", Desktop: true, DesktopResolution: "1920x1080", LastShot: true, LastShotScaleFrom: "1920x1080",
			LastShotSeq: 4, KeptShotSeq: 4, KeptShotScaleFrom: "1920x1080"},
		runBrowserSession: {State: "ready"}}}}
	f.runs.policy = &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: "gregale_desktop", Mode: api.AgentCapabilityAllow}}}
	f.runs.sessions = map[string]string{runDesktopSession: agenttools.NameDesktop, runBrowserSession: agenttools.NameBrowser}
	f.h.BrowserSessions = f.sessions
	f.h.RunDesktopOpen = func(_ context.Context, _ state.Account, resolution string, first agentstore.SandboxActionArgs,
		call agentstore.RunToolCall) (agentstore.Sandbox, bool, *api.Problem) {
		if f.refuse != nil {
			return agentstore.Sandbox{}, false, f.refuse
		}
		if !first.Screenshot {
			return agentstore.Sandbox{}, false, api.ErrValidation("open's first action is not a screenshot")
		}
		f.resolutions, f.admitted = append(f.resolutions, resolution), append(f.admitted, call)
		return agentstore.Sandbox{ID: runDesktopSession}, f.existing, nil
	}
	f.h.RunSessionAct = func(_ context.Context, _ state.Account, _ agentstore.RunToolCall, sessionID, kind string,
		args agentstore.SandboxActionArgs) (int, bool, *api.Problem) {
		if f.refuse != nil {
			return 0, false, f.refuse
		}
		raw, _ := json.Marshal(args)
		f.acts = append(f.acts, fmt.Sprintf("%s %s %s", sessionID, kind, raw))
		return 5, f.existing, nil
	}
	f.h.RunScreenshots = func(_ context.Context, acct state.Account, sandboxID string, seq int, fit, crop string) ([]byte, *api.Problem) {
		if f.refuse != nil {
			return nil, f.refuse
		}
		f.shots = append(f.shots, fmt.Sprintf("%s %s %d fit=%s crop=%s", acct.ID, sandboxID, seq, fit, crop))
		return []byte("\xff\xd8jpeg"), nil
	}
	return f
}

func runDesktopBody(arguments string) []byte {
	return runCallBody(func(r *api.AgentRunToolCallRequest) {
		r.Tool, r.Arguments = "gregale_desktop", json.RawMessage(arguments)
	})
}

func (f *runDesktopFixture) shot(edit func(*api.AgentRunScreenshotRequest)) *httptest.ResponseRecorder {
	req := api.AgentRunScreenshotRequest{Run: api.AgentRunToolCaller{AccountID: runCallAccount, RunID: runCallRun, LeaseToken: runCallLease,
		AgentID: runCallAgent, AgentVersion: 3}, SandboxID: runDesktopSession, Seq: 4, Fit: "1280x720"}
	if edit != nil {
		edit(&req)
	}
	body, _ := json.Marshal(req)
	w := httptest.NewRecorder()
	f.h.RunScreenshot(w, httptest.NewRequest(http.MethodPost, api.AgentRunScreenshotsPath, bytes.NewReader(body)))
	return w
}

// adr: 20261027090016 amendment 4 — open admits a desktop linked to the run
// and its call; its first action, a screenshot, is the call's result.
func TestRunCallOpensADesktop(t *testing.T) {
	f := newRunDesktopFixture()
	w := f.post(runDesktopBody(`{"action":"open","resolution":"1920x1080"}`))
	var got api.AgentRunToolCall
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK ||
		got != (api.AgentRunToolCall{SandboxID: runDesktopSession, ActionSeq: 1}) {
		t.Fatalf("open = %d %s", w.Code, w.Body)
	}
	if len(f.admitted) != 1 || f.admitted[0].Tool != "gregale_desktop" || f.admitted[0].CallID != "call-1" ||
		f.admitted[0].Run.RunID != runCallRun || f.resolutions[0] != "1920x1080" {
		t.Fatalf("admitted %+v at %v", f.admitted, f.resolutions)
	}
	if len(f.audits) != 1 || f.audits[0]["run_id"] != runCallRun || f.audits[0]["tool"] != "gregale_desktop" {
		t.Fatalf("audits %+v", f.audits)
	}
	if strings.Contains(w.Body.String(), runCallLease) {
		t.Fatalf("the lease token leaked: %s", w.Body)
	}
}

// An action's points are given on the scaled screenshot and recorded as
// the screen's; the route answers the action's sequence number.
func TestRunCallActsOnItsDesktop(t *testing.T) {
	f := newRunDesktopFixture()
	w := f.post(runDesktopBody(`{"action":"click","session_id":"` + runDesktopSession + `","x":640,"y":360}`))
	var got api.AgentRunToolCall
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK ||
		got != (api.AgentRunToolCall{SandboxID: runDesktopSession, ActionSeq: 5}) {
		t.Fatalf("click = %d %s", w.Code, w.Body)
	}
	if len(f.acts) != 1 || !strings.HasPrefix(f.acts[0], runDesktopSession+" desktop_click ") ||
		!strings.Contains(f.acts[0], `"x":960`) || !strings.Contains(f.acts[0], `"y":540`) ||
		!strings.Contains(f.acts[0], `"scale_from":"1920x1080"`) || !strings.Contains(f.acts[0], `"screenshot":true`) {
		t.Fatalf("recorded %v", f.acts)
	}
}

// zoom records no action: it answers at once with the kept screenshot's
// action and the region of it the gateway is to fetch, in screen pixels.
func TestRunCallZoomsItsDesktop(t *testing.T) {
	f := newRunDesktopFixture()
	w := f.post(runDesktopBody(`{"action":"zoom","session_id":"` + runDesktopSession + `","x":0,"y":0,"width":640,"height":360}`))
	var got api.AgentRunToolCall
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK || got.SandboxID != runDesktopSession ||
		got.ActionSeq != 4 || got.Crop != "0,0,960,540" || !strings.Contains(got.Result, `"action":"zoom"`) ||
		!strings.Contains(got.Result, `"screen_region":{"height":540,"width":960,"x":0,"y":0}`) || strings.Contains(got.Result, "_url") {
		t.Fatalf("zoom = %d %s", w.Code, w.Body)
	}
	if len(f.acts) != 0 {
		t.Fatalf("zoom recorded %v", f.acts)
	}

	// A session with no kept screenshot has nothing to zoom into.
	th := f.sessions.threads[runDesktopSession]
	th.KeptShotSeq = 0
	f.sessions.threads[runDesktopSession] = th
	w = f.post(runDesktopBody(`{"action":"zoom","session_id":"` + runDesktopSession + `","x":0,"y":0,"width":640,"height":360}`))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "take one first") {
		t.Fatalf("zoom without a screenshot = %d %s", w.Code, w.Body)
	}
}

func TestRunCallClosesItsDesktop(t *testing.T) {
	f := newRunDesktopFixture()
	w := f.post(runDesktopBody(`{"action":"close","session_id":"` + runDesktopSession + `"}`))
	var got api.AgentRunToolCall
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || w.Code != http.StatusOK || got.SandboxID != runDesktopSession ||
		got.Result != `{"action":"close","closed":true,"session_id":"`+runDesktopSession+`"}` {
		t.Fatalf("close = %d %s", w.Code, w.Body)
	}
	if len(f.sessions.closed) != 1 || f.sessions.closed[0] != runDesktopSession {
		t.Fatalf("closed %v", f.sessions.closed)
	}
}

// A run's desktop has none of the switched actions, takes no credentials,
// and acts only on a desktop this run opened.
func TestRunCallDesktopRefusals(t *testing.T) {
	session := `"session_id":"` + runDesktopSession + `"`
	for _, tc := range []struct {
		name, arguments, want string
	}{
		{"credentials", `{"action":"open","credentials":[{"name":"login","sites":["example.com"],"secret":{"group":"g","key":"k"}}]}`,
			"an agent run's desktop takes no credentials"},
		{"steps", `{"action":"steps",` + session + `,"steps":[{"action":"click","x":1,"y":1}]}`, "action must be one of"},
		{"a typed secret", `{"action":"type_secret",` + session + `,"name":"login"}`, "action must be one of"},
		{"help from a person", `{"action":"request_help",` + session + `,"reason":"captcha"}`, "action must be one of"},
		{"found text", `{"action":"find_text",` + session + `,"text":"Save"}`, "action must be one of"},
		{"a click by text", `{"action":"click",` + session + `,"text":"Save"}`, "takes x and y, not text"},
		{"a point off the screenshot", `{"action":"click",` + session + `,"x":1900,"y":10}`, "scale false"},
		{"the run's browser session", `{"action":"screenshot","session_id":"` + runBrowserSession + `"}`, "this run has no desktop session"},
		{"another run's session", `{"action":"screenshot","session_id":"` + otherRunsSession + `"}`, "this run has no desktop session"},
		{"an unknown argument", `{"action":"open","url":"https://example.com/"}`, "arguments must be an object"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRunDesktopFixture()
			w := f.post(runDesktopBody(tc.arguments))
			if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), tc.want) {
				t.Fatalf("= %d %s, want %q", w.Code, w.Body, tc.want)
			}
			if len(f.admitted)+len(f.acts)+len(f.sessions.closed) != 0 {
				t.Fatalf("a refused call admitted %v, recorded %v, closed %v", f.admitted, f.acts, f.sessions.closed)
			}
		})
	}

	// A control plane without desktops says so.
	f := newRunDesktopFixture()
	f.h.RunDesktopOpen = nil
	if w := f.post(runDesktopBody(`{"action":"open"}`)); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("without desktops = %d %s", w.Code, w.Body)
	}
}

// The gateway reads an action's screenshot under the run's lease, for a
// desktop this run opened.
func TestRunScreenshotServesTheRunsDesktop(t *testing.T) {
	f := newRunDesktopFixture()
	w := f.shot(nil)
	if w.Code != http.StatusOK || w.Header().Get("Content-Type") != "image/jpeg" || w.Body.String() != "\xff\xd8jpeg" ||
		w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("screenshot = %d %v %q", w.Code, w.Header(), w.Body)
	}
	if len(f.shots) != 1 || f.shots[0] != runCallAccount+" "+runDesktopSession+" 4 fit=1280x720 crop=" {
		t.Fatalf("read %v", f.shots)
	}
	f.refuse = api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Screenshot not found", "the action kept no screenshot")
	if w := f.shot(nil); w.Code != http.StatusNotFound {
		t.Fatalf("an action without a screenshot = %d %s", w.Code, w.Body)
	}
}

// Anyone else is answered like an unknown route, and reads nothing: a
// caller without the lease, a run whose policy does not name the tool, and
// a run asking for a session it did not open with gregale_desktop.
func TestRunScreenshotRefusesOtherCallers(t *testing.T) {
	for _, tc := range []struct {
		name string
		prep func(*runDesktopFixture)
		edit func(*api.AgentRunScreenshotRequest)
	}{
		{"a wrong lease", nil, func(r *api.AgentRunScreenshotRequest) { r.Run.LeaseToken = "guess" }},
		{"another run", nil, func(r *api.AgentRunScreenshotRequest) { r.Run.RunID = "77777777-7777-7777-7777-777777777777" }},
		{"the run's browser session", nil, func(r *api.AgentRunScreenshotRequest) { r.SandboxID = runBrowserSession }},
		{"another run's session", nil, func(r *api.AgentRunScreenshotRequest) { r.SandboxID = otherRunsSession }},
		{"a policy without the tool", func(f *runDesktopFixture) {
			f.runs.policy = &api.AgentCapabilityPolicy{Tools: []api.AgentCapabilityTool{{Name: "gregale_browser", Mode: api.AgentCapabilityAllow}}}
		}, nil},
		{"an account that is off", func(f *runDesktopFixture) {
			f.h.RunAccount = func(context.Context, string) (state.Account, bool) { return state.Account{}, false }
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newRunDesktopFixture()
			if tc.prep != nil {
				tc.prep(f)
			}
			w := f.shot(tc.edit)
			if w.Code != http.StatusNotFound || len(f.shots) != 0 || strings.Contains(w.Body.String(), runCallLease) {
				t.Fatalf("= %d %s, read %v", w.Code, w.Body, f.shots)
			}
		})
	}
	f := newRunDesktopFixture()
	if w := f.shot(func(r *api.AgentRunScreenshotRequest) { r.Seq = 0 }); w.Code != http.StatusBadRequest || len(f.shots) != 0 {
		t.Fatalf("seq 0 = %d %s", w.Code, w.Body)
	}
}
