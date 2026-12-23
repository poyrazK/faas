package agentcontexts_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

const (
	runA = "aaaaaaaa-0000-4000-8000-000000000001"
	runB = "aaaaaaaa-0000-4000-8000-000000000002"
	runC = "aaaaaaaa-0000-4000-8000-000000000003"
)

// nameRun records that run names the shop context, as apid's admission does.
func nameRun(t *testing.T, pool *pgxpool.Pool, run string, version int) {
	t.Helper()
	var requested any
	if version > 0 {
		requested = version
	}
	if _, err := pool.Exec(context.Background(), `WITH r AS (INSERT INTO agent_runs (id) VALUES ($1))
		INSERT INTO agent_run_contexts (run_id, account_id, context_id, requested_version)
		SELECT $1, account_id, id, $3 FROM agent_contexts WHERE account_id = $2 AND name = 'shop'`, run, acct, requested); err != nil {
		t.Fatal(err)
	}
}

// buildVersion resolves a build of the shop context at commit and, when
// ready, publishes its images.
func buildVersion(t *testing.T, s *agentcontexts.Store, commit string, ready bool) {
	t.Helper()
	ctx := context.Background()
	if _, err := s.RequestBuild(ctx, acct, "shop"); err != nil {
		t.Fatal(err)
	}
	claim, ok, err := s.ClaimBuild(ctx, "agentd-a")
	if err != nil || !ok {
		t.Fatalf("ClaimBuild: %v %v", ok, err)
	}
	if _, _, err := s.ResolveBuild(ctx, claim, "agentd-a", revisions(commit), "base@sha256:1"); err != nil {
		t.Fatal(err)
	}
	if !ready {
		return
	}
	img, ok, err := s.ClaimImageBuild(ctx, "builder-a")
	if err != nil || !ok {
		t.Fatalf("ClaimImageBuild: %v %v", ok, err)
	}
	if err := s.FinishImageBuild(ctx, img, "builder-a", agentcontexts.Image{StorageKey: "src-" + commit[:4], Bytes: 4096},
		agentcontexts.Image{StorageKey: "deps-" + commit[:4], Bytes: 8192}, agentcontexts.Image{StorageKey: "pkg-" + commit[:4], Bytes: 1024}); err != nil {
		t.Fatal(err)
	}
}

func TestPinRunContext(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	if _, err := s.CreateContext(ctx, acct, api.PlanPro, shopRequest(t)); err != nil {
		t.Fatal(err)
	}
	nameRun(t, pool, runA, 0)

	// The first build is claimed but has no version yet, then is building:
	// nothing to attach.
	if _, err := s.PinRunContext(ctx, acct, runA); !errors.Is(err, agentcontexts.ErrRunContextUnavailable) {
		t.Fatalf("no version: %v", err)
	}
	claim, _, err := s.ClaimBuild(ctx, "agentd-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ResolveBuild(ctx, claim, "agentd-a", revisions(ctxCommit), "base@sha256:1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PinRunContext(ctx, acct, runA); !errors.Is(err, agentcontexts.ErrRunContextUnavailable) {
		t.Fatalf("building version: %v", err)
	}
	img, _, err := s.ClaimImageBuild(ctx, "builder-a")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishImageBuild(ctx, img, "builder-a", agentcontexts.Image{StorageKey: "src-1", Bytes: 4096}, agentcontexts.Image{}, agentcontexts.Image{}); err != nil {
		t.Fatal(err)
	}
	got, err := s.PinRunContext(ctx, acct, runA)
	if err != nil || got != (agentcontexts.RunImages{Version: 1, SrcKey: "src-1"}) {
		t.Fatalf("PinRunContext = %+v, %v", got, err)
	}

	// Version 2 becomes ready: a new run gets it, the pinned run keeps 1, and
	// a run that asked for version 1 gets 1.
	buildVersion(t, s, "fedcba9876543210fedcba9876543210fedcba98", true)
	nameRun(t, pool, runB, 0)
	nameRun(t, pool, runC, 1)
	if got, err := s.PinRunContext(ctx, acct, runB); err != nil || got.Version != 2 || got.SrcKey != "src-fedc" || got.DepsKey != "deps-fedc" || got.PkgKey != "pkg-fedc" {
		t.Fatalf("new run = %+v, %v", got, err)
	}
	if got, err := s.PinRunContext(ctx, acct, runA); err != nil || got.Version != 1 {
		t.Fatalf("pinned run = %+v, %v", got, err)
	}
	if got, err := s.PinRunContext(ctx, acct, runC); err != nil || got.Version != 1 {
		t.Fatalf("run asking for version 1 = %+v, %v", got, err)
	}

	// A newer version still building does not hide the newest ready one.
	buildVersion(t, s, "1111111111111111111111111111111111111111", false)
	const runD = "aaaaaaaa-0000-4000-8000-000000000004"
	nameRun(t, pool, runD, 0)
	if got, err := s.PinRunContext(ctx, acct, runD); err != nil || got.Version != 2 {
		t.Fatalf("with a build in flight = %+v, %v", got, err)
	}

	// Another account's run id finds nothing; so does a missing version.
	if _, err := s.PinRunContext(ctx, other, runA); !errors.Is(err, agentcontexts.ErrRunContextUnavailable) {
		t.Fatalf("another account: %v", err)
	}
	const runE = "aaaaaaaa-0000-4000-8000-000000000005"
	nameRun(t, pool, runE, 9)
	if _, err := s.PinRunContext(ctx, acct, runE); !errors.Is(err, agentcontexts.ErrRunContextUnavailable) {
		t.Fatalf("missing version: %v", err)
	}
}
