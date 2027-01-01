// adr: 20270101161500 — a live move pauses every kind of session and resumes
// it at once on the node its capture was carried to; an ephemeral session
// keeps its lifetime and never stays paused.
package agentd_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentd"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestMovedSandboxResumesOnTheNextNode(t *testing.T) {
	for _, kind := range []string{agentstore.SandboxPersistent, agentstore.SandboxEphemeral} {
		t.Run(kind, func(t *testing.T) {
			_, store := openStore(t)
			var id string
			if kind == agentstore.SandboxPersistent {
				id = queuePersistent(t, store, time.Hour)
			} else {
				id = queueSandbox(t, store, 600)
			}
			fake := &fakeSandboxSchedd{scripts: map[string]string{id: "move"}}
			sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: &memStore{blob: map[string][]byte{}}})
			if !<-holdSandbox(t, sbx) {
				t.Fatal("nothing was claimed")
			}
			moving := sandboxState(t, store, id)
			if moving.State != agentstore.SandboxPaused || moving.ResumeRequestedAt == nil {
				t.Fatalf("moving session = %s, resume asked %v", moving.State, moving.ResumeRequestedAt)
			}
			// An implicit resume for a waiting call changes nothing.
			if _, err := store.ResumeSandbox(context.Background(), account, id); err != nil {
				t.Fatalf("resume of a moving session: %v", err)
			}
			done := holdSandbox(t, sbx)
			waitFor(t, "resumed", func() bool { return sandboxState(t, store, id).State == agentstore.SandboxReady })
			fake.mu.Lock()
			resume := fake.starts[len(fake.starts)-1].GetResume()
			fake.mu.Unlock()
			if resume == nil || !resume.GetRequireNode() || resume.GetNodeId() != "agents-2" {
				t.Fatalf("resume = %v, want it on the node that holds the capture", resume)
			}
			sb := sandboxState(t, store, id)
			if sb.NodeID != "agents-2" {
				t.Fatalf("resumed on %q", sb.NodeID)
			}
			if kind == agentstore.SandboxEphemeral && !sb.ExpiresAt.Equal(moving.ExpiresAt) {
				t.Fatalf("the move changed the lifetime from %v to %v", moving.ExpiresAt, sb.ExpiresAt)
			}
			if _, err := store.CloseSandbox(context.Background(), account, id); err != nil {
				t.Fatal(err)
			}
			<-done
		})
	}
}

// A moved ephemeral session whose capture cannot be restored ends: a VM
// booted afresh is not the session the customer had.
func TestMovedEphemeralSandboxNeverStartsOver(t *testing.T) {
	_, store := openStore(t)
	id := queueSandbox(t, store, 600)
	fake := &fakeSandboxSchedd{scripts: map[string]string{id: "move-cold"}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{})
	if !<-holdSandbox(t, sbx) || !<-holdSandbox(t, sbx) {
		t.Fatal("the session was not claimed twice")
	}
	sb := sandboxState(t, store, id)
	if sb.State != agentstore.SandboxFailed || sb.OutcomeCode != "node_evacuated" {
		t.Fatalf("session = %s %s", sb.State, sb.OutcomeCode)
	}
}

// A close asked while an ephemeral session moves ends it instead.
func TestMovingEphemeralSandboxCloses(t *testing.T) {
	_, store := openStore(t)
	id := queueSandbox(t, store, 600)
	fake := &fakeSandboxSchedd{scripts: map[string]string{id: "move"}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{})
	if !<-holdSandbox(t, sbx) {
		t.Fatal("nothing was claimed")
	}
	if _, err := store.CloseSandbox(context.Background(), account, id); err != nil {
		t.Fatal(err)
	}
	if found, err := sbx.ClaimOnce(context.Background()); err != nil || found {
		t.Fatalf("a closing session was claimed: %v %v", found, err)
	}
}
