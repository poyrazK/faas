package agentcontexts_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcontext"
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

// A sync stores nothing for a source that changed while it ran, and does not
// put back what a rollback or another push replaced.
func TestPushGitSync(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO github_installations (account_id, installation_id) VALUES ('`+acct+`', 7)`); err != nil {
		t.Fatal(err)
	}
	req := api.PutAgentContextGitSourceRequest{Repository: "acme/shop", Branch: "main", Live: true}
	put := func() {
		t.Helper()
		if _, err := s.PutGitSource(ctx, acct, api.PlanPro, "shop", req); err != nil {
			t.Fatal(err)
		}
	}
	claim := func() agentcontexts.GitSyncWork {
		t.Helper()
		w, err := s.ClaimGitSync(ctx, "w")
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	files := func(body string) agentcontext.Bundle { return bundle(t, "shop", map[string]string{"a.md": body}) }
	sync := func(body string, want int) {
		t.Helper()
		w := claim()
		got, err := s.PushGitSync(ctx, w, files(body), "n")
		if err != nil || got != want {
			t.Fatalf("sync of %q stored %d, %v; want %d", body, got, err, want)
		}
		if err := s.FinishGitSync(ctx, w, agentcontexts.GitSyncResult{Commit: commitA, Kind: "import", Reads: []string{"a.json"}, Version: &got}); err != nil {
			t.Fatal(err)
		}
		if _, err := s.RequestGitSync(ctx, acct, "shop"); err != nil {
			t.Fatal(err)
		}
	}
	live := func(want int) {
		t.Helper()
		p, err := s.Get(ctx, acct, "shop")
		if err != nil || p.LiveVersion == nil || *p.LiveVersion != want {
			t.Fatalf("live %+v, %v; want %d", p.LiveVersion, err, want)
		}
	}
	put()
	sync("one", 1)
	sync("two", 2)
	live(2)
	if _, err := s.Rollback(ctx, acct, "shop"); err != nil {
		t.Fatal(err)
	}
	sync("two", 2)
	live(1)
	// Connecting again the same way does not undo the rollback either.
	put()
	sync("two", 2)
	live(1)
	// A version pushed by hand on top stays the newest one too.
	if _, err := s.Push(ctx, acct, api.PlanPro, files("by hand"), "", true); err != nil {
		t.Fatal(err)
	}
	sync("two", 2)
	live(3)
	sync("three", 4)
	live(4)

	w := claim()
	if len(w.SyncedReads) != 1 || w.SyncedReads[0] != "a.json" {
		t.Fatalf("reads %v", w.SyncedReads)
	}
	lost := func(w agentcontexts.GitSyncWork, after string) {
		t.Helper()
		if v, err := s.PushGitSync(ctx, w, files("late"), "n"); !errors.Is(err, agentcontexts.ErrGitSyncLost) {
			t.Fatalf("after %s the sync stored %d, %v", after, v, err)
		}
	}
	req.Branch = "dev"
	put()
	lost(w, "a change of the source")
	w = claim()
	if err := s.DeleteGitSource(ctx, acct, "shop"); err != nil {
		t.Fatal(err)
	}
	lost(w, "a disconnect")
	live(4)
	put()
	w = claim()
	if err := s.Delete(ctx, acct, "shop"); err != nil {
		t.Fatal(err)
	}
	lost(w, "a delete")
	if _, err := s.Get(ctx, acct, "shop"); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("the deleted package came back: %v", err)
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

// Turning live on makes the branch's version live though it was synced as a
// draft, and keeps what is known about pull requests.
func TestPutGitSourceTurnsLiveOn(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO github_installations (account_id, installation_id) VALUES ('`+acct+`', 7)`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Push(ctx, acct, api.PlanPro, bundle(t, "shop", map[string]string{"a.md": "one"}), "", true); err != nil {
		t.Fatal(err)
	}
	req := api.PutAgentContextGitSourceRequest{Repository: "acme/shop", Branch: "main"}
	for _, live := range []bool{false, true} {
		req.Live = live
		if _, err := s.PutGitSource(ctx, acct, api.PlanPro, "shop", req); err != nil {
			t.Fatal(err)
		}
		w, err := s.ClaimGitSync(ctx, "w")
		if err != nil {
			t.Fatal(err)
		}
		v, err := s.PushGitSync(ctx, w, bundle(t, "shop", map[string]string{"a.md": "two"}), "n")
		if err != nil || v != 2 {
			t.Fatalf("live %t: version %d, %v", live, v, err)
		}
		if err := s.FinishGitSync(ctx, w, agentcontexts.GitSyncResult{Commit: commitA, Kind: "package", Version: &v}); err != nil {
			t.Fatal(err)
		}
		want := map[bool]int{false: 1, true: 2}[live]
		if p, err := s.Get(ctx, acct, "shop"); err != nil || *p.LiveVersion != want {
			t.Fatalf("live %t: live version %d, %v; want %d", live, *p.LiveVersion, err, want)
		}
		if live {
			break
		}
		pr := agentcontexts.GitChange{InstallationID: 7, Repository: "acme/shop", Branch: "main", PullRequest: 3, Commit: commitA}
		if _, err := s.RequestGitSyncs(ctx, pr); err != nil {
			t.Fatal(err)
		}
		if w, err = s.ClaimGitSync(ctx, "w"); err != nil {
			t.Fatal(err)
		}
		if err := s.FinishGitSync(ctx, w, agentcontexts.GitSyncResult{Commented: true}); err != nil {
			t.Fatal(err)
		}
	}
	var commented bool
	if err := pool.QueryRow(ctx, `SELECT commented FROM agent_context_git_syncs WHERE pr_number = 3`).Scan(&commented); err != nil || !commented {
		t.Fatalf("the pull request's comment was forgotten: %t, %v", commented, err)
	}
}

// Installing the GitHub App again makes a new installation. It takes over the
// account's sources only when their own is gone and it has the repository.
func TestNewInstallationTakesOverGitSources(t *testing.T) {
	s, pool := open(t)
	ctx := context.Background()
	exec := func(q string) {
		t.Helper()
		if _, err := pool.Exec(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO github_installations (account_id, installation_id) VALUES ('` + acct + `', 7), ('` + other + `', 9)`)
	for name, repo := range map[string]string{"shop": "Acme/shop", "docs": "acme/docs"} {
		if _, err := s.PutGitSource(ctx, acct, api.PlanPro, name, api.PutAgentContextGitSourceRequest{Repository: repo, Branch: "main", InstallationID: 7}); err != nil {
			t.Fatal(err)
		}
	}
	follows := func(name string, want int64) {
		t.Helper()
		if src, err := s.GitSource(ctx, acct, name); err != nil || src.InstallationID != want {
			t.Fatalf("%s follows through %d, %v; want %d", name, src.InstallationID, err, want)
		}
	}
	push := func(installation int64) int64 {
		t.Helper()
		n, err := s.RequestGitSyncs(ctx, agentcontexts.GitChange{InstallationID: installation, Repository: "acme/shop", Branch: "main"})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	exec(`INSERT INTO github_installations (account_id, installation_id) VALUES ('` + acct + `', 8)`)
	if n := push(8); n != 0 {
		t.Fatalf("a second installation took %d sources of a working one", n)
	}
	exec(`DELETE FROM github_installations WHERE installation_id = 7`)
	if n := push(9); n != 0 {
		t.Fatalf("another account's installation took %d sources", n)
	}
	if n := push(8); n != 1 {
		t.Fatalf("a push through the new installation matched %d sources", n)
	}
	follows("shop", 8)
	follows("docs", 7)
	if err := s.AdoptInstallation(ctx, 8, []string{"Acme/Docs"}); err != nil {
		t.Fatal(err)
	}
	follows("docs", 8)
}
