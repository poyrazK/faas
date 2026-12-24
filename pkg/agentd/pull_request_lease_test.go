// adr: 20261027090010
package agentd_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/githubdgrpc"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// slowGitHub answers after several leases, and records whether the run's
// lease was still held then.
type slowGitHub struct {
	pool *pgxpool.Pool
	held bool
}

func (s *slowGitHub) GetPullRequestDiff(ctx context.Context, _ githubdgrpc.PullRequestDiffQuery) (githubdgrpc.PullRequestDiff, error) {
	time.Sleep(time.Second)
	err := s.pool.QueryRow(ctx, `SELECT lease_expires_at > now() FROM agent_runs`).Scan(&s.held)
	return githubdgrpc.PullRequestDiff{Title: "Fix it"}, err
}

// A slow GitHub must not cost a starting run its lease.
func TestPullRequestReadHoldsTheLease(t *testing.T) {
	pool, store := openStore(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO github_installations (account_id, installation_id) VALUES ($1, 42) ON CONFLICT DO NOTHING`, account); err != nil {
		t.Fatal(err)
	}
	id := queueRun(t, store, "ok")
	if _, err := pool.Exec(ctx, `UPDATE agent_runs SET github_repository='acme/app', github_number=7, github_installation_id=42 WHERE id=$1`, id); err != nil {
		t.Fatal(err)
	}
	github, fake := &slowGitHub{pool: pool}, &fakeSchedd{}
	if claimed, err := newAgentd(t, store, fake).WithPullRequests(github).ClaimOnce(ctx); err != nil || !claimed {
		t.Fatalf("claim %v %v", claimed, err)
	}
	if run := runState(t, store, id); run.State != agentstore.StateSucceeded || !github.held {
		t.Fatalf("lease held %v, run %+v", github.held, run)
	}
	if last := fake.run.Files[len(fake.run.Files)-1]; last.Path != "pull_request.diff" {
		t.Fatalf("the run got no diff: %s", last.Path)
	}
}
