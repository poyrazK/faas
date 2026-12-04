// adr: 20261128180713 §3 — HTTP API actions posted at the same time to one
// session each get their own seq; none fails on the race.
package agents_test

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestConcurrentAPIActionsTakeDistinctSeqs(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{Browser: true, NetworkMode: "web"})
	const n = 4
	var wg sync.WaitGroup
	seqs, errs := make([]int, n), make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "snapshot", agents.SandboxActionArgs{MaxChars: 4000}, fmt.Sprintf("key-%d", i), 500)
			seqs[i], errs[i] = a.Seq, err
		}()
	}
	wg.Wait()
	seen := map[int]bool{}
	for i := range n {
		if errs[i] != nil || seen[seqs[i]] {
			t.Fatalf("action %d: seq %d, %v (seqs %v)", i, seqs[i], errs[i], seqs)
		}
		seen[seqs[i]] = true
	}
}

// Actions racing for a session's last free action record at most the cap;
// the rest are ErrSandboxActionsFull, never a seq past it.
func TestConcurrentAPIActionsStopAtTheCap(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{Browser: true, NetworkMode: "web"})
	const maxActions, n = 3, 6
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _, errs[i] = s.CreateSandboxAPIAction(ctx, account, sb.ID, "snapshot", agents.SandboxActionArgs{MaxChars: 4000},
				fmt.Sprintf("cap-%d", i), maxActions)
		}()
	}
	wg.Wait()
	recorded := 0
	for i, err := range errs {
		switch {
		case err == nil:
			recorded++
		case !errors.Is(err, agents.ErrSandboxActionsFull) && !errors.Is(err, agents.ErrSandboxActionBusy):
			t.Fatalf("action %d: %v", i, err)
		}
	}
	if recorded > maxActions {
		t.Fatalf("%d actions recorded past a cap of %d", recorded, maxActions)
	}
	if _, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "snapshot", agents.SandboxActionArgs{MaxChars: 4000}, "cap-late",
		recorded); !errors.Is(err, agents.ErrSandboxActionsFull) {
		t.Fatalf("an action on a full session = %v", err)
	}
}

// A key reused for the same kind with other arguments is refused; the same
// action again returns the first.
func TestAPIActionKeyComparesArgs(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{Browser: true, NetworkMode: "web"})
	first := agents.SandboxActionArgs{URL: "https://example.com/a", MaxChars: 4000}
	a, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "navigate", first, "k", 10)
	if err != nil {
		t.Fatal(err)
	}
	if again, existing, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "navigate", first, "k", 10); err != nil || !existing ||
		again.Seq != a.Seq {
		t.Fatalf("the same action again = %+v %v %v", again, existing, err)
	}
	other := agents.SandboxActionArgs{URL: "https://example.com/b", MaxChars: 4000}
	if _, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "navigate", other, "k", 10); !errors.Is(err, agents.ErrIdempotencyKeyReused) {
		t.Fatalf("the key with other args = %v", err)
	}
}
