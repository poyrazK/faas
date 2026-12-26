// adr: 20261122132055 amendment "adoption across a vmmd restart", step 3 —
// with EphemeralDetach an ephemeral session without a task whose stream is
// lost Unavailable is left for a reattach, as a persistent one is: the
// sweep keeps it within the grace and the next claim reattaches to its VM.
// Without the switch it fails as vm_lost.
package agentd_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentd"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func queueEphemeral(t *testing.T, s *agentstore.Store) string {
	t.Helper()
	sb, err := s.CreateSandbox(context.Background(), agentstore.SandboxAdmission{AccountID: account, Kind: "ephemeral", Preset: "codex",
		RAMMB: 1024, NetworkMode: "registries", IdleTimeoutSec: 600, ExpiresAt: time.Now().Add(time.Hour), QueuedMax: 100})
	if err != nil {
		t.Fatal(err)
	}
	return sb.ID
}

func TestEphemeralSandboxReattachesWithEphemeralDetach(t *testing.T) {
	_, store := openStore(t)
	store.WithSandboxEphemeralDetach(true)
	ctx := context.Background()
	id := queueEphemeral(t, store)
	fake := &fakeSandboxSchedd{scripts: map[string]string{id: "lose-vm"}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{EphemeralDetach: true})
	if found, err := sbx.ClaimOnce(ctx); err != nil || !found {
		t.Fatalf("claim = %v %v", found, err)
	}
	if sb := sandboxState(t, store, id); sb.State != agentstore.SandboxReady {
		t.Fatalf("after the lost stream: %s %s", sb.State, sb.OutcomeCode)
	}
	time.Sleep(400 * time.Millisecond)
	if err := sbx.SweepOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if sb := sandboxState(t, store, id); sb.State != agentstore.SandboxReady {
		t.Fatalf("swept a detached ephemeral session to %s %s", sb.State, sb.OutcomeCode)
	}
	done := holdSandbox(t, sbx)
	waitFor(t, "the reattach", func() bool {
		fake.mu.Lock()
		defer fake.mu.Unlock()
		return len(fake.starts) == 2
	})
	fake.mu.Lock()
	start := fake.starts[1]
	fake.mu.Unlock()
	if r := start.GetReattach(); r == nil || r.GetNodeId() != "agents-1" || r.GetInstance() != "sandbox-"+id || start.GetPersistent() {
		t.Fatalf("reattach start = %v", start)
	}
	if _, err := store.CloseSandbox(ctx, account, id); err != nil {
		t.Fatal(err)
	}
	<-done
	if sb := sandboxState(t, store, id); sb.State != agentstore.SandboxClosed {
		t.Fatalf("closed after the reattach: %s %s", sb.State, sb.OutcomeCode)
	}
}

func TestEphemeralSandboxEndsWithItsStreamWithoutEphemeralDetach(t *testing.T) {
	_, store := openStore(t)
	ctx := context.Background()
	id := queueEphemeral(t, store)
	fake := &fakeSandboxSchedd{scripts: map[string]string{id: "lose-vm"}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{})
	if found, err := sbx.ClaimOnce(ctx); err != nil || !found {
		t.Fatalf("claim = %v %v", found, err)
	}
	if sb := sandboxState(t, store, id); sb.State != agentstore.SandboxFailed || sb.OutcomeCode != "vm_lost" {
		t.Fatalf("after the lost stream: %s %q, want failed vm_lost", sb.State, sb.OutcomeCode)
	}
}

// A session whose VM ended has nothing to reattach to, so it fails at once
// where a lost stream would wait (ADR-20261116191801 amendment "headroom
// scales with RAM").
func TestDetachableSandboxFailsAtOnceWhenItsVMEnded(t *testing.T) {
	_, store := openStore(t)
	store.WithSandboxEphemeralDetach(true)
	id := queueEphemeral(t, store)
	fake := &fakeSandboxSchedd{scripts: map[string]string{id: "vm-ended"}}
	sbx := newSandboxes(t, store, fake, agentd.SandboxConfig{EphemeralDetach: true})
	if found, err := sbx.ClaimOnce(context.Background()); err != nil || !found {
		t.Fatalf("claim = %v %v", found, err)
	}
	if sb := sandboxState(t, store, id); sb.State != agentstore.SandboxFailed || sb.OutcomeCode != "vm_lost" {
		t.Fatalf("after the VM ended: %s %q, want failed vm_lost", sb.State, sb.OutcomeCode)
	}
}
