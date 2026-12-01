// adr: 20261122132055 §1 — a data-plane call to a paused persistent session
// resumes it (once, audited as implicit); a running session answers a fresh
// token naming its node and instance; an ended, closing or foreign session
// takes no calls, and with persistent sessions off nothing resumes.
package sandboxes_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func persistentSession(t *testing.T, f *fixture) (api.Sandbox, *agentstore.Sandbox) {
	t.Helper()
	f.h.Persistent = true
	sb, code := f.create(t, pro(), `{"preset":"codex","tenant":"`+tenant+`","kind":"persistent"}`)
	if code != http.StatusCreated {
		t.Fatalf("create = %d", code)
	}
	for i := range f.store.sessions {
		if f.store.sessions[i].ID == sb.ID {
			return sb, &f.store.sessions[i]
		}
	}
	t.Fatal("session not stored")
	return sb, nil
}

func TestResumeForCallResumesAPausedSession(t *testing.T) {
	f := newFixture(t)
	sb, s := persistentSession(t, f)
	now := f.now
	s.State, s.PausedAt = agentstore.SandboxPaused, &now
	got, err := f.h.ResumeForCall(context.Background(), pro(), sb.ID)
	if err != nil || got.State != agentstore.SandboxPaused || got.Token != "" || s.ResumeRequestedAt == nil {
		t.Fatalf("ResumeForCall = %+v, %v; resume requested %v", got, err, s.ResumeRequestedAt)
	}
	if _, err := f.h.ResumeForCall(context.Background(), pro(), sb.ID); err != nil {
		t.Fatal(err)
	}
	resumes := 0
	for _, a := range f.audits {
		if a == "sandbox.resume_requested" {
			resumes++
		}
	}
	if resumes != 1 {
		t.Fatalf("audits %v, want one resume request", f.audits)
	}

	// Once it runs again the answer carries a token naming its new VM.
	s.State, s.ResumeRequestedAt, s.NodeID, s.InstanceID = agentstore.SandboxReady, nil, "node-b", "vm-2"
	got, err = f.h.ResumeForCall(context.Background(), pro(), sb.ID)
	if err != nil || got.Token == "" || got.TokenExpiresAt.IsZero() || got.NodeID != "node-b" || got.InstanceID != "vm-2" {
		t.Fatalf("ResumeForCall = %+v, %v", got, err)
	}
	c, err := f.signer.Verify(got.Token, f.now)
	if err != nil || c.SandboxID != sb.ID || c.NodeID != "node-b" || c.InstanceID != "vm-2" {
		t.Fatalf("token claims %+v, %v", c, err)
	}
}

// A resume agentd refused puts the session back to paused with no request.
// The gateway's next polls do not ask again within the wait window, so the
// refusal is neither retried in a loop nor audited per poll; after the
// window a call may ask once more.
func TestResumeForCallDoesNotLoopOnARefusedResume(t *testing.T) {
	f := newFixture(t)
	sb, s := persistentSession(t, f)
	now := f.now
	s.State, s.PausedAt = agentstore.SandboxPaused, &now
	if _, err := f.h.ResumeForCall(context.Background(), pro(), sb.ID); err != nil || s.ResumeRequestedAt == nil {
		t.Fatalf("first ask: %v, requested %v", err, s.ResumeRequestedAt)
	}
	// agentd refuses without retry.
	s.ResumeRequestedAt = nil
	for range 5 {
		f.now = f.now.Add(500 * time.Millisecond)
		got, err := f.h.ResumeForCall(context.Background(), pro(), sb.ID)
		if err != nil || got.State != agentstore.SandboxPaused || s.ResumeRequestedAt != nil {
			t.Fatalf("poll = %+v, %v; requested again %v", got, err, s.ResumeRequestedAt)
		}
	}
	f.now = f.now.Add(time.Duration(api.SandboxResumeWaitSec) * time.Second)
	if _, err := f.h.ResumeForCall(context.Background(), pro(), sb.ID); err != nil || s.ResumeRequestedAt == nil {
		t.Fatalf("after the window: %v, requested %v", err, s.ResumeRequestedAt)
	}
	resumes := 0
	for _, a := range f.audits {
		if a == "sandbox.resume_requested" {
			resumes++
		}
	}
	if resumes != 2 {
		t.Fatalf("audits %v, want one per request", f.audits)
	}
}

// A resume write that failed is not counted as asked: the next poll writes
// it. A plan without persistent sessions is refused on every ask, not only
// the first.
func TestResumeForCallRetriesAFailedWriteAndRefusesEveryAskOnFree(t *testing.T) {
	f := newFixture(t)
	sb, s := persistentSession(t, f)
	now := f.now
	s.State, s.PausedAt = agentstore.SandboxPaused, &now
	f.store.resumeErr = errors.New("postgres blip")
	if _, err := f.h.ResumeForCall(context.Background(), pro(), sb.ID); err == nil {
		t.Fatal("the failed write answered no error")
	}
	f.store.resumeErr = nil
	f.now = f.now.Add(500 * time.Millisecond)
	if _, err := f.h.ResumeForCall(context.Background(), pro(), sb.ID); err != nil || s.ResumeRequestedAt == nil {
		t.Fatalf("next poll: %v, requested %v", err, s.ResumeRequestedAt)
	}

	g := newFixture(t)
	gsb, gs := persistentSession(t, g)
	gs.State, gs.PausedAt = agentstore.SandboxPaused, &now
	free := state.Account{ID: account, Plan: api.PlanFree}
	for i := range 3 {
		g.now = g.now.Add(500 * time.Millisecond)
		if _, err := g.h.ResumeForCall(context.Background(), free, gsb.ID); !errors.Is(err, sandboxes.ErrResumePlan) {
			t.Fatalf("ask %d on Free = %v, want ErrResumePlan", i, err)
		}
	}
}

func TestResumeForCallRefusals(t *testing.T) {
	for name, tc := range map[string]struct {
		setup func(f *fixture, s *agentstore.Sandbox)
		acct  state.Account
		want  error
	}{
		"ended": {setup: func(_ *fixture, s *agentstore.Sandbox) { s.State = agentstore.SandboxClosed }, want: sandboxes.ErrCallGone},
		"closing": {setup: func(f *fixture, s *agentstore.Sandbox) {
			now := f.now
			s.State, s.CloseRequestedAt = agentstore.SandboxReady, &now
		}, want: sandboxes.ErrCallGone},
		"another account": {acct: state.Account{ID: "33333333-3333-3333-3333-333333333333", Plan: api.PlanPro}, want: sandboxes.ErrCallGone},
		"persistent off": {setup: func(f *fixture, s *agentstore.Sandbox) {
			s.State, f.h.Persistent = agentstore.SandboxPaused, false
		}, want: sandboxes.ErrResumeOff},
		"downgraded": {setup: func(f *fixture, s *agentstore.Sandbox) {
			s.State, f.store.resumeErr = agentstore.SandboxPaused, agentstore.ErrSandboxPlanNoPersistent
		}, want: sandboxes.ErrResumePlan},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			sb, s := persistentSession(t, f)
			if tc.setup != nil {
				tc.setup(f, s)
			}
			acct := pro()
			if tc.acct.ID != "" {
				acct = tc.acct
			}
			if _, err := f.h.ResumeForCall(context.Background(), acct, sb.ID); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if s.ResumeRequestedAt != nil {
				t.Fatal("a resume was requested")
			}
		})
	}
}

func TestResumeForCallOfAStartingSessionAnswersItsState(t *testing.T) {
	f := newFixture(t)
	sb, _ := persistentSession(t, f)
	got, err := f.h.ResumeForCall(context.Background(), pro(), sb.ID)
	if err != nil || got.State != agentstore.SandboxQueued || got.Token != "" {
		t.Fatalf("ResumeForCall = %+v, %v", got, err)
	}
}

// Two calls race to resume one paused session: the one whose resume finds
// it already resuming answers that state, not "gone"; one that finds it
// running again gets its token; only an ended one takes no calls.
func TestResumeForCallRaceAnswersTheStateNow(t *testing.T) {
	for _, tc := range []struct {
		name  string
		moved func(*agentstore.Sandbox)
		state string
		token bool
		gone  bool
	}{
		{"resuming", func(s *agentstore.Sandbox) { s.State = agentstore.SandboxResuming }, agentstore.SandboxResuming, false, false},
		{"running again", func(s *agentstore.Sandbox) {
			s.State, s.NodeID, s.InstanceID = agentstore.SandboxReady, "node-b", "vm-2"
		}, agentstore.SandboxReady, true, false},
		{"closed", func(s *agentstore.Sandbox) { s.State = agentstore.SandboxClosed }, "", false, true},
	} {
		f := newFixture(t)
		sb, s := persistentSession(t, f)
		now := f.now
		s.State, s.PausedAt = agentstore.SandboxPaused, &now
		f.store.resumeRace = tc.moved
		got, err := f.h.ResumeForCall(context.Background(), pro(), sb.ID)
		if tc.gone {
			if !errors.Is(err, sandboxes.ErrCallGone) {
				t.Errorf("%s: %+v, %v; want gone", tc.name, got, err)
			}
			continue
		}
		if err != nil || got.State != tc.state || (got.Token != "") != tc.token {
			t.Errorf("%s: %+v, %v", tc.name, got, err)
		}
	}
}

// A preview or file link needs the placement alone: no token is signed.
func TestResumeForPlacementSignsNoToken(t *testing.T) {
	f := newFixture(t)
	sb, s := persistentSession(t, f)
	s.State, s.NodeID, s.InstanceID = agentstore.SandboxReady, "node-b", "vm-2"
	got, err := f.h.ResumeForPlacement(context.Background(), pro(), sb.ID)
	if err != nil || got.Token != "" || got.NodeID != "node-b" || got.InstanceID != "vm-2" || got.State != agentstore.SandboxReady {
		t.Fatalf("ResumeForPlacement = %+v, %v", got, err)
	}
}
