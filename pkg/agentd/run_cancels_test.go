package agentd_test

import (
	"context"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// stuckSource is a checkout that never arrives.
type stuckSource struct {
	asked func()
}

func (s stuckSource) StreamSourceRef(ctx context.Context, _ string, _ int64, _, _ string, _ int64) (*githubdgrpc.StreamSourceRefResult, error) {
	s.asked()
	<-ctx.Done()
	return nil, ctx.Err()
}

// adr: ADR-20261224213000 amendment 2. With a lease far from its renewal, a
// cancel still ends a run at once: while its VM works, and while its checkout
// is prepared.
func TestCancelDoesNotWaitForTheLease(t *testing.T) {
	for _, tc := range []struct {
		name     string
		script   string
		checkout *agentstore.Checkout
	}{
		{"running", "wait-cancel", nil},
		{"preparing its checkout", "ok", &agentstore.Checkout{Repository: "acme/app", InstallationID: 42, Commit: commit}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, store := openStore(t)
			ctx, stop := context.WithCancel(context.Background())
			defer stop()
			started := make(chan struct{}, 1)
			fake := &fakeSchedd{running: func(string) { started <- struct{}{} }}
			c, _ := checkouts(t, &fakeSource{})
			c.Source = stuckSource{asked: func() { started <- struct{}{} }}
			a := newAgentdWith(t, store, fake, func(cfg *agentd.Config) { cfg.LeaseTTL = time.Hour }).WithCheckouts(c)
			loop := make(chan error, 1)
			go func() { loop <- a.Run(ctx) }()
			time.Sleep(300 * time.Millisecond) // it listens before the run starts
			id := queueRunWith(t, store, tc.script, tc.checkout)
			select {
			case <-started:
			case <-time.After(10 * time.Second):
				t.Fatalf("the run is still %s", runState(t, store, id).State)
			}
			if _, err := store.CancelRun(ctx, account, id); err != nil {
				t.Fatal(err)
			}
			for deadline := time.Now().Add(10 * time.Second); runState(t, store, id).State != agentstore.StateCancelled; time.Sleep(10 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("the run is still %s", runState(t, store, id).State)
				}
			}
			stop()
			if err := <-loop; err != nil {
				t.Fatal(err)
			}
		})
	}
}
