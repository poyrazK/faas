// adr: 20261128180713 §3 — HTTP API actions posted at the same time to one
// session each get their own seq; none fails on the race.
package agents_test

import (
	"context"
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
			a, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "snapshot", agents.SandboxActionArgs{MaxChars: 4000}, fmt.Sprintf("key-%d", i))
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
