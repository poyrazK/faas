// adr: 20261225190100
package agents_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/state/agents"
)

// Only a running run is handed over, by its owner; the next agentd gets it
// once, under the same lease token, unless its time ran out.
func TestHandOverRun(t *testing.T) {
	pool, s := agentdFixture(t)
	ctx := context.Background()
	prompt := "go"
	run := admit(t, s, agents.Admission{Prompt: &prompt})
	if _, found, err := s.ClaimRun(ctx, "agentd-1", "tok-1", ttl, maxLive(5)); err != nil || !found {
		t.Fatalf("claim %v %v", found, err)
	}
	if err := s.HandOverRun(ctx, run.ID, "tok-1", time.Minute); !errors.Is(err, agents.ErrLeaseLost) {
		t.Fatalf("a starting run was handed over: %v", err)
	}
	if err := s.MarkRunning(ctx, run.ID, "tok-1", "agents-1", "agent-"+run.ID, 200_000); err != nil {
		t.Fatal(err)
	}
	if _, found, err := s.AdoptRun(ctx, "agentd-2", ttl); err != nil || found {
		t.Fatalf("adopted a run with an owner: %v %v", found, err)
	}
	if err := s.HandOverRun(ctx, run.ID, "tok-2", time.Minute); !errors.Is(err, agents.ErrLeaseLost) {
		t.Fatalf("a wrong token handed the run over: %v", err)
	}
	if err := s.HandOverRun(ctx, run.ID, "tok-1", time.Minute); err != nil {
		t.Fatal(err)
	}
	// Its model calls are fenced on the lease, which must stay valid.
	var valid bool
	if err := pool.QueryRow(ctx, `SELECT lease_token='tok-1' AND lease_expires_at > now() AND state='running' FROM agent_runs WHERE id=$1`,
		run.ID).Scan(&valid); err != nil || !valid {
		t.Fatalf("the lease between two agentds: %v %v", valid, err)
	}
	if expired, err := s.ExpireLeases(ctx, 1); err != nil || expired != (agents.Expired{}) {
		t.Fatalf("the sweep ended waiting runs: %+v %v", expired, err)
	}
	got, found, err := s.AdoptRun(ctx, "agentd-2", ttl)
	if err != nil || !found || got != (agents.HandedRun{RunID: run.ID, AccountID: account, LeaseToken: "tok-1"}) {
		t.Fatalf("adopted %+v %v %v", got, found, err)
	}
	if _, found, err := s.AdoptRun(ctx, "agentd-3", ttl); err != nil || found {
		t.Fatalf("adopted twice: %v %v", found, err)
	}

	if err := s.HandOverRun(ctx, run.ID, "tok-1", -time.Second); err != nil {
		t.Fatal(err)
	}
	if _, found, err := s.AdoptRun(ctx, "agentd-3", ttl); err != nil || found {
		t.Fatalf("adopted an expired run: %v %v", found, err)
	}
	if expired, err := s.ExpireLeases(ctx, 1); err != nil || expired.Failed != 1 {
		t.Fatalf("the sweep on an expired run: %+v %v", expired, err)
	}
}
