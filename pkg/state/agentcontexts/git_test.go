package agentcontexts_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

const commitA = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

// adr: 20261218233807 amendment 10 — a package follows a branch.
func TestGitSourceSyncLifecycle(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	req := api.PutAgentContextGitSourceRequest{Repository: "acme/Shop", Branch: "main", Path: "ctx"}
	if _, err := s.PutGitSource(ctx, acct, api.PlanPro, "shop", req); !errors.Is(err, agentcontexts.ErrGitInstallation) {
		t.Fatalf("without an installation: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO github_installations (account_id, installation_id) VALUES ('`+acct+`', 7), ('`+free+`', 7)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutGitSource(ctx, free, api.PlanFree, "shop", req); !errors.Is(err, agentcontexts.ErrPackagesLimit) {
		t.Fatalf("free plan: %v", err)
	}
	src, err := s.PutGitSource(ctx, acct, api.PlanPro, "shop", req)
	if err != nil || src.State != api.AgentContextGitSyncPending || src.InstallationID != 7 {
		t.Fatalf("put: %+v, %v", src, err)
	}

	w, err := s.ClaimGitSync(ctx, "w1")
	if err != nil || w.PullRequest != 0 || w.Source.Repository != "acme/Shop" || w.Plan != api.PlanPro {
		t.Fatalf("claim: %+v, %v", w, err)
	}
	if _, err := s.ClaimGitSync(ctx, "w2"); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("a leased sync was claimed again: %v", err)
	}
	// A push during the sync runs it again; it is matched without case.
	if n, err := s.RequestGitSyncs(ctx, agentcontexts.GitChange{InstallationID: 7, Repository: "Acme/shop", Branch: "main", Commit: commitA}); err != nil || n != 1 {
		t.Fatalf("push: %d, %v", n, err)
	}
	for _, c := range []agentcontexts.GitChange{{InstallationID: 8, Repository: "acme/shop", Branch: "main"}, {InstallationID: 7, Repository: "acme/shop", Branch: "dev"}} {
		if n, err := s.RequestGitSyncs(ctx, c); err != nil || n != 0 {
			t.Fatalf("%+v matched %d, %v", c, n, err)
		}
	}
	version := 1
	done := agentcontexts.GitSyncResult{Commit: commitA, Kind: "package", Version: &version}
	if err := s.FinishGitSync(ctx, w, done); err != nil {
		t.Fatal(err)
	}
	if src, _ = s.GitSource(ctx, acct, "shop"); src.State != api.AgentContextGitSyncPending || src.SyncedCommit != commitA || *src.SyncedVersion != 1 {
		t.Fatalf("after a push during the sync: %+v", src)
	}
	if w, err = s.ClaimGitSync(ctx, "w2"); err != nil || w.SyncedKind != "package" {
		t.Fatalf("second claim: %+v, %v", w, err)
	}
	if err := s.RetryGitSync(ctx, w, time.Hour, "unavailable", strings.Repeat("é", 600)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ClaimGitSync(ctx, "w2"); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("a delayed sync was claimed: %v", err)
	}
	if src, err = s.RequestGitSync(ctx, acct, "shop"); err != nil || src.ErrorCode != "" {
		t.Fatalf("request: %+v, %v", src, err)
	}
	if w, err = s.ClaimGitSync(ctx, "w2"); err != nil || w.Attempts != 1 {
		t.Fatalf("claim after a request: %+v, %v", w, err)
	}
	if err := s.FinishGitSync(ctx, w, agentcontexts.GitSyncResult{ErrorCode: "agent_context_empty", Error: "no files"}); err != nil {
		t.Fatal(err)
	}
	if src, _ = s.GitSource(ctx, acct, "shop"); src.State != api.AgentContextGitSyncFailed || src.SyncedCommit != commitA {
		t.Fatalf("a failed sync forgot the last good one: %+v", src)
	}

	// A source pointed elsewhere drops the running sync's result.
	if _, err := s.RequestGitSync(ctx, acct, "shop"); err != nil {
		t.Fatal(err)
	}
	if w, err = s.ClaimGitSync(ctx, "w1"); err != nil {
		t.Fatal(err)
	}
	req.Branch = "dev"
	if src, err = s.PutGitSource(ctx, acct, api.PlanPro, "shop", req); err != nil || src.SyncedCommit != "" {
		t.Fatalf("move: %+v, %v", src, err)
	}
	if err := s.FinishGitSync(ctx, w, done); !errors.Is(err, agentcontexts.ErrGitSyncLost) {
		t.Fatalf("finish after a move: %v", err)
	}
	if _, err := s.GitSource(ctx, other, "shop"); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("another account read the source: %v", err)
	}
	if err := s.DeleteGitSource(ctx, acct, "shop"); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteGitSource(ctx, acct, "shop"); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("second delete: %v", err)
	}
}

func TestGitPullRequestSyncsAndSweep(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO github_installations (account_id, installation_id) VALUES ('`+acct+`', 7)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutGitSource(ctx, acct, api.PlanPro, "shop", api.PutAgentContextGitSourceRequest{Repository: "acme/shop", Branch: "main"}); err != nil {
		t.Fatal(err)
	}
	w, err := s.ClaimGitSync(ctx, "w")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishGitSync(ctx, w, agentcontexts.GitSyncResult{}); err != nil {
		t.Fatal(err)
	}
	pr := agentcontexts.GitChange{InstallationID: 7, Repository: "acme/shop", Branch: "main", PullRequest: 12, Commit: commitA}
	for range 2 {
		if n, err := s.RequestGitSyncs(ctx, pr); err != nil || n != 1 {
			t.Fatalf("pull request: %d, %v", n, err)
		}
		if w, err = s.ClaimGitSync(ctx, "w"); err != nil || w.PullRequest != 12 || w.Commit != commitA {
			t.Fatalf("claim: %+v, %v", w, err)
		}
		if err := s.FinishGitSync(ctx, w, agentcontexts.GitSyncResult{Commented: !w.Commented}); err != nil {
			t.Fatal(err)
		}
	}
	if !w.Commented {
		t.Fatal("the second sync does not know the first one commented")
	}
	later := time.Now().AddDate(0, 0, api.AgentContextGitSyncRetentionDays+1)
	if n, err := s.SweepGitSyncs(ctx, later, 10); err != nil || n != 1 {
		t.Fatalf("sweep removed %d, %v; want the pull request's row only", n, err)
	}
	if _, err := s.GitSource(ctx, acct, "shop"); err != nil {
		t.Fatalf("the source went with it: %v", err)
	}

	// Deleting the package stops it following the branch.
	if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "shop", map[string]string{"a.md": "A"}), "", false); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, acct, "shop"); err != nil {
		t.Fatal(err)
	}
	if n, err := s.RequestGitSyncs(ctx, pr); err != nil || n != 0 {
		t.Fatalf("a deleted package still follows its branch: %d, %v", n, err)
	}
}
