// adr: 20270101161500 — a live move pauses every kind of session and resumes
// it at once on the node its capture was carried to; an ephemeral session
// keeps its lifetime and never stays paused.
package agentd_test

import (
	"context"
	"slices"
	"strings"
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

// Only a pause with a node ready cuts long calls: one through the shared
// store may take longer than they wait.
func TestOnlyALiveMoveCutsResumableCalls(t *testing.T) {
	for script, want := range map[string]bool{"move": true, "evacuate": false} {
		t.Run(script, func(t *testing.T) {
			_, store := openStore(t)
			id := queuePersistent(t, store, time.Hour)
			fake := &fakeSandboxSchedd{scripts: map[string]string{id: script}}
			sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: &memStore{blob: map[string][]byte{}}})
			if !<-holdSandbox(t, sbx) {
				t.Fatal("nothing was claimed")
			}
			fake.mu.Lock()
			defer fake.mu.Unlock()
			if !slices.Equal(fake.pauseMoves, []bool{want}) {
				t.Fatalf("pauses cut resumable calls %v, want %v", fake.pauseMoves, want)
			}
		})
	}
}

// A session that ends after its hand-over leaves nothing: its volume is
// deleted on the node it left and the node it went to, and its capture once
// neither node can still be uploading it.
func TestMovedSandboxThatEndsLeavesNothing(t *testing.T) {
	_, store := openStore(t)
	ctx := context.Background()
	id := queuePersistent(t, store, time.Hour)
	fake := &fakeSandboxSchedd{scripts: map[string]string{id: "move"}}
	blobs := &memStore{blob: map[string][]byte{}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{Workspaces: blobs})
	if !<-holdSandbox(t, sbx) {
		t.Fatal("nothing was claimed")
	}
	deleted := func(node string) bool {
		_, deletes := fake.volumeState()
		return slices.Contains(deletes, node+"/"+id)
	}
	waitFor(t, "the volume left behind is deleted", func() bool { return deleted("agents-1") })
	if deleted("agents-2") {
		t.Fatal("the moved volume was deleted")
	}
	fake.mu.Lock()
	capture := fake.pauses[0]
	fake.mu.Unlock()
	dir := "snap/sandbox-session-" + account + "/captures/" + capture + "/v2/"
	upload := func() {
		for _, object := range []string{"mem", "vmstate", "drive", "backing"} {
			blobs.blob[dir+object] = []byte("x")
		}
	}
	upload()
	if _, err := store.CloseSandbox(ctx, account, id); err != nil {
		t.Fatal(err)
	}
	sweep := func() {
		t.Helper()
		if err := sbx.SweepOnce(ctx); err != nil {
			t.Fatal(err)
		}
	}
	sweep()
	if !deleted("agents-2") {
		t.Fatal("the ended session's volume stays on the node it moved to")
	}
	if _, ok := blobs.blob[dir+"mem"]; !ok {
		t.Fatal("the capture was deleted while the other node may still upload it")
	}
	upload() // the other node's
	sbx.SetNow(func() time.Time { return time.Now().Add(26 * time.Hour) })
	sweep()
	for key := range blobs.blob {
		if strings.Contains(key, capture) {
			t.Fatalf("the ended session's %s was kept", key)
		}
	}
}
