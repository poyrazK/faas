// adr: 20261122132055

package sandboxdata_test

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway/sandboxdata"
)

// fakeSessions answers placements in order, repeating the last, and counts
// resume requests.
type fakeSessions struct {
	mu         sync.Mutex
	placements []sandboxdata.Placement
	reads      int
	resumes    int
	resumeErr  error
}

func (s *fakeSessions) SandboxPlacement(_ context.Context, accountID, sandboxID string) (sandboxdata.Placement, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if accountID != "acct-1" || sandboxID != "sbx-1" {
		return sandboxdata.Placement{}, sandboxdata.ErrSessionNotFound
	}
	p := s.placements[min(s.reads, len(s.placements)-1)]
	s.reads++
	return p, nil
}

func (s *fakeSessions) ResumeSandbox(context.Context, string, string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resumes++
	return s.resumeErr
}

func (s *fakeSessions) resumeCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.resumes
}

var (
	paused   = sandboxdata.Placement{State: "paused"}
	resuming = sandboxdata.Placement{State: "resuming"}
	running  = sandboxdata.Placement{State: "ready", NodeID: "node-a", InstanceID: "vm-1"}
)

func withSessions(s *fakeSessions, wait time.Duration) func(*sandboxdata.Handler) {
	return func(h *sandboxdata.Handler) { h.Sessions, h.ResumeWait = s, wait }
}

func TestImplicitResume(t *testing.T) {
	tests := []struct {
		name        string
		placements  []sandboxdata.Placement
		resumeErr   error
		wait        time.Duration
		unplaced    bool // a token minted while the session was paused
		wantStatus  int
		wantCode    string
		wantResumes int
	}{
		{name: "paused session resumes and runs the call", placements: []sandboxdata.Placement{paused, resuming, running},
			wantStatus: http.StatusOK, wantResumes: 1},
		{name: "token minted while paused", placements: []sandboxdata.Placement{paused, running}, unplaced: true,
			wantStatus: http.StatusOK, wantResumes: 1},
		{name: "session moved to another VM", placements: []sandboxdata.Placement{running}, wantStatus: http.StatusOK},
		{name: "resume outlasts the wait", placements: []sandboxdata.Placement{paused, resuming}, wait: 700 * time.Millisecond,
			wantStatus: http.StatusServiceUnavailable, wantCode: api.CodeSandboxNotReady, wantResumes: 1},
		{name: "plan without persistent sessions", placements: []sandboxdata.Placement{paused},
			resumeErr:  api.NewProblem(http.StatusForbidden, api.CodeAgentLimit, "Sandbox limit reached", "no persistent sessions"),
			wantStatus: http.StatusForbidden, wantCode: api.CodeAgentLimit, wantResumes: 1},
		{name: "ended session", placements: []sandboxdata.Placement{{State: "closed"}},
			wantStatus: http.StatusNotFound, wantCode: api.CodeSandboxNotFound},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			sessions := &fakeSessions{placements: tc.placements, resumeErr: tc.resumeErr}
			f := newFixture(t, withSessions(sessions, tc.wait))
			c := placed()
			c.InstanceID = "vm-old" // the VM the session ran on before its pause
			if tc.unplaced {
				c.NodeID, c.InstanceID = "", ""
			}
			rec := f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/files:rename", f.token(t, c), strings.NewReader(`{"from":"a","to":"b"}`))
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d; body %s", rec.Code, tc.wantStatus, rec.Body)
			}
			if tc.wantCode != "" && problemCode(t, rec) != tc.wantCode {
				t.Fatalf("code = %q, want %q", problemCode(t, rec), tc.wantCode)
			}
			if tc.wantCode == api.CodeSandboxNotReady && rec.Header().Get("Retry-After") == "" {
				t.Fatal("a call that outwaited the resume has no Retry-After")
			}
			if got := sessions.resumeCount(); got != tc.wantResumes {
				t.Fatalf("resumes = %d, want %d", got, tc.wantResumes)
			}
		})
	}
}

func TestImplicitResumeBeforeAnUpload(t *testing.T) {
	sessions := &fakeSessions{placements: []sandboxdata.Placement{paused, running}}
	f := newFixture(t, withSessions(sessions, 0))
	c := placed()
	c.InstanceID = "vm-old"
	rec := f.do(t, http.MethodPut, "/v1/sandboxes/sbx-1/files?path=a.txt", f.token(t, c), strings.NewReader("hello"))
	if rec.Code != http.StatusOK || rec.Body.String() != `{"bytes":5}` {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	if sessions.resumeCount() != 1 {
		t.Fatalf("resumes = %d, want 1", sessions.resumeCount())
	}
}

func TestPlacedCallsDoNotReadPlacement(t *testing.T) {
	sessions := &fakeSessions{placements: []sandboxdata.Placement{running}}
	f := newFixture(t, withSessions(sessions, 0))
	rec := f.do(t, http.MethodPost, "/v1/sandboxes/sbx-1/files:rename", f.token(t, placed()), strings.NewReader(`{"from":"a","to":"b"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	if sessions.reads != 0 {
		t.Fatalf("a call to a running VM read the placement %d times", sessions.reads)
	}
}
