package agentcontexts_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

// checkRig is a package that follows acme/shop with checks on.
type checkRig struct {
	*testing.T
	s    *agentcontexts.Store
	pool *pgxpool.Pool
}

func newCheckRig(t *testing.T) checkRig {
	s, pool := open(t)
	r := checkRig{t, s, pool}
	r.exec(`INSERT INTO github_installations (account_id, installation_id) VALUES ($1, 7)`, acct)
	if _, err := s.PutGitSource(context.Background(), acct, api.PlanPro, "shop", api.PutAgentContextGitSourceRequest{Repository: "acme/shop", Branch: "main"}); err != nil {
		t.Fatal(err)
	}
	r.exec(`UPDATE agent_context_git_syncs SET run_after = now() + interval '1 day'`) // Only pull requests are due.
	out, err := s.PutChecks(context.Background(), acct, "shop", api.PutAgentContextChecksRequest{Suite: suiteRequest(0), MaxCostMillicents: 5000})
	if err != nil || !out.Enabled || out.MaxCostMillicents != 5000 || len(out.Suite.Tasks) != 2 {
		t.Fatalf("put checks = %+v, %v", out, err)
	}
	return r
}

func (r checkRig) exec(sql string, args ...any) {
	r.Helper()
	if _, err := r.pool.Exec(context.Background(), sql, args...); err != nil {
		r.Fatal(err)
	}
}

func (r checkRig) count(sql string, args ...any) (n int) {
	r.Helper()
	if err := r.pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		r.Fatal(err)
	}
	return n
}

func (r checkRig) pkg(body string) *agentcontext.Bundle {
	b := bundle(r.T, "shop", map[string]string{"instructions/ui.md": body})
	return &b
}

// push is what the worker does for a commit of pull request 12.
func (r checkRig) push(commit string, p agentcontexts.PullRequestPackage) api.AgentContextCheck {
	r.Helper()
	ctx := context.Background()
	if n, err := r.s.RequestGitSyncs(ctx, agentcontexts.GitChange{InstallationID: 7, Repository: "acme/shop", Branch: "main", PullRequest: 12, Commit: commit}); err != nil || n != 1 {
		r.Fatalf("request = %d, %v", n, err)
	}
	w, err := r.s.ClaimGitSync(ctx, "w")
	if err != nil || w.PullRequest != 12 {
		r.Fatalf("claim = %+v, %v", w, err)
	}
	if err := r.s.RequestCheck(ctx, w, p); err != nil {
		r.Fatal(err)
	}
	if err := r.s.FinishGitSync(ctx, w, agentcontexts.GitSyncResult{Commented: true}); err != nil {
		r.Fatal(err)
	}
	return r.latest()
}

func (r checkRig) latest() api.AgentContextCheck {
	r.Helper()
	out, err := r.s.Checks(context.Background(), acct, "shop")
	if err != nil || len(out.Checks) == 0 {
		r.Fatalf("checks = %+v, %v", out, err)
	}
	c, err := r.s.Check(context.Background(), acct, "shop", out.Checks[0].ID)
	if err != nil {
		r.Fatal(err)
	}
	return c
}

func (r checkRig) advance() {
	r.Helper()
	if _, err := r.s.FinishSuites(context.Background(), 10); err != nil {
		r.Fatal(err)
	}
	if err := r.s.AdvanceChecks(context.Background()); err != nil {
		r.Fatal(err)
	}
}

func (r checkRig) want(c api.AgentContextCheck, conclusion, text string) {
	r.Helper()
	if c.Conclusion != conclusion || !strings.Contains(c.Title+"\n"+c.Summary, text) {
		r.Fatalf("check = %s %q %q; want %s with %q", c.Conclusion, c.Title, c.Summary, conclusion, text)
	}
}

const (
	c1 = "1111111111111111111111111111111111111111"
	c2 = "2222222222222222222222222222222222222222"
	c3 = "3333333333333333333333333333333333333333"
	// Two of the four candidate trials and all live ones pass.
	halfPass = `UPDATE agent_context_suite_trials SET state = CASE WHEN arm = 'candidate' AND task = 1 THEN 'failed' ELSE 'passed' END,
		finished_at = now(), input_tokens = 100 WHERE state = 'queued'`
	startSuites = `UPDATE agent_context_suites SET state = 'running' WHERE state = 'pending'`
)

// adr: 20261218233807 amendment 11 — a pull request runs the suite on both
// sides, a new commit replaces the check, and the same package is not run
// again.
func TestPullRequestCheckVerdict(t *testing.T) {
	r := newCheckRig(t)
	ctx := context.Background()
	change := agentcontexts.PullRequestPackage{Before: r.pkg("Use Dialog.\n"), After: r.pkg("Use alert().\n")}
	first := r.push(c1, change)
	if first.State != api.AgentContextCheckRunning || first.PullRequest != 12 || first.Commit != c1 {
		t.Fatalf("started = %+v", first)
	}
	if again := r.push(c1, change); again.ID != first.ID {
		t.Fatal("the same commit was checked twice")
	}
	// The trials see the package under its own name, and nothing of the
	// scratch copy shows or counts against the account.
	w, err := r.s.ClaimSuiteTrial(ctx, "w", true, true)
	if err != nil || w.SourceName != "shop" || w.Package == "shop" || w.Version != 1 {
		t.Fatalf("trial = %+v, %v", w, err)
	}
	if files, err := r.s.SuiteContextFiles(ctx, acct, w.Package, 2); err != nil || string(files["instructions/ui.md"]) != "Use alert().\n" {
		t.Fatalf("candidate files = %q, %v", files, err)
	}
	if list, err := r.s.List(ctx, acct); err != nil || len(list) != 0 {
		t.Fatalf("packages = %+v, %v", list, err)
	}

	// Another package version replaces the running check.
	change.After = r.pkg("Use alert() twice.\n")
	second := r.push(c2, change)
	old, err := r.s.Check(ctx, acct, "shop", first.ID)
	if err != nil {
		t.Fatal(err)
	}
	r.want(old, api.AgentContextCheckCancelled, "newer commit")
	r.exec(`UPDATE agent_context_suite_trials SET state = 'cancelled', finished_at = now() WHERE state = 'running'`)
	r.exec(startSuites)
	r.exec(halfPass)
	r.advance()
	done := r.latest()
	r.want(done, api.AgentContextCheckFailure, "50% passed, 100% before")
	if done.ID != second.ID || done.Result == nil || len(done.Result.TrialList) != 8 || done.Result.Package != "shop" ||
		!strings.Contains(done.Summary, "checks show shop "+done.ID) || strings.Contains(done.Summary, "toast") {
		t.Fatalf("done = %+v", done)
	}
	if n := r.count(`SELECT count(*) FROM agent_context_packages`); n != 0 {
		t.Fatalf("%d scratch packages left", n)
	}
	if n := r.count(`SELECT count(*) FROM agent_context_blobs`); n != 0 {
		t.Fatalf("%d scratch files left", n)
	}

	// The same package in a later commit gets the verdict without a suite.
	r.want(r.push(c3, change), api.AgentContextCheckFailure, "50% passed")
	if n := r.count(`SELECT count(*) FROM agent_context_suites`); n != 0 {
		t.Fatalf("%d suites", n)
	}
	r.want(r.push(c1, agentcontexts.PullRequestPackage{Before: change.Before, After: change.Before}), api.AgentContextCheckNeutral, "no longer changes")
	if n, err := r.s.SweepChecks(ctx, time.Now().AddDate(0, 0, api.AgentContextCheckRetentionDays+1), 100); err != nil || n != 4 {
		t.Fatalf("swept %d, %v", n, err)
	}
}

func TestPullRequestCheckEndsWithoutASuite(t *testing.T) {
	r := newCheckRig(t)
	before, after := r.pkg("a\n"), r.pkg("b\n")
	r.want(r.push(c1, agentcontexts.PullRequestPackage{After: after}), api.AgentContextCheckNeutral, "nothing to compare")
	r.want(r.push(c2, agentcontexts.PullRequestPackage{Before: before, Problem: &agentcontext.Problem{Code: "x", Message: "bad `@all`"}}),
		api.AgentContextCheckFailure, "not valid")
	r.exec(`INSERT INTO agent_context_checks (account_id, package, installation_id, repository, pr_number, commit_sha, scratch_package_id, suite_id, state, conclusion, title, summary, finished_at)
		SELECT $1, 'other', 7, 'acme/shop', 1, $2, gen_random_uuid(), gen_random_uuid(), 'done', 'neutral', 't', 's', now() FROM generate_series(1, $3)`, acct, c1, api.AgentContextChecksPerDay)
	r.want(r.push(c3, agentcontexts.PullRequestPackage{Before: before, After: after}), api.AgentContextCheckNeutral, "Daily limit")
}

func TestPullRequestCheckStorageLimitKeepsNothing(t *testing.T) {
	r := newCheckRig(t)
	limits, _ := api.LimitsFor(api.PlanPro)
	r.exec(`INSERT INTO agent_context_blobs (account_id, sha256, body, size) VALUES ($1, repeat('a', 64), '', 0)`, acct)
	if _, err := r.pool.Exec(context.Background(), `ALTER TABLE agent_context_blobs DROP CONSTRAINT IF EXISTS agent_context_blobs_check, DROP CONSTRAINT IF EXISTS agent_context_blobs_size_check`); err != nil {
		t.Fatal(err)
	}
	r.exec(`UPDATE agent_context_blobs SET size = LEAST($1::bigint, 2147483647)`, limits.AgentContextStoredBytesMax)
	c := r.push(c1, agentcontexts.PullRequestPackage{Before: r.pkg("a\n"), After: r.pkg("b\n")})
	r.want(c, api.AgentContextCheckNeutral, "Storage limit")
	if n := r.count(`SELECT count(*) FROM agent_context_packages`); n != 0 {
		t.Fatalf("%d scratch packages kept", n)
	}
}

func TestPullRequestCheckSpendingLimit(t *testing.T) {
	r := newCheckRig(t)
	change := agentcontexts.PullRequestPackage{Before: r.pkg("a\n"), After: r.pkg("b\n")}
	r.push(c1, change)
	r.exec(startSuites)
	spend := `INSERT INTO agent_context_runs (account_id, run_key, source, cost_millicents)
		SELECT $1, run_key, 'header', $2 FROM agent_context_suite_trials WHERE n = $3`
	r.exec(spend, acct, 4999, 1)
	r.advance()
	if c := r.latest(); c.State != api.AgentContextCheckRunning || c.CostMillicents != 4999 {
		t.Fatalf("under the limit = %+v", c)
	}
	r.exec(spend, acct, 1, 2)
	r.advance()
	r.want(r.latest(), api.AgentContextCheckNeutral, "Spending limit")
	if n := r.count(`SELECT count(*) FROM agent_context_suites WHERE NOT cancel_requested`); n != 0 {
		t.Fatal("the suite goes on")
	}
	r.advance() // The suite ends, then its package goes.
	if n := r.count(`SELECT count(*) FROM agent_context_packages`); n != 0 {
		t.Fatalf("%d scratch packages left", n)
	}
	change.After = r.pkg("c\n")
	r.want(r.push(c2, change), api.AgentContextCheckNeutral, "Spending limit")
}

func TestPullRequestCheckCancelled(t *testing.T) {
	change := func(r checkRig) agentcontexts.PullRequestPackage {
		return agentcontexts.PullRequestPackage{Before: r.pkg("a\n"), After: r.pkg("b\n")}
	}
	closed := agentcontexts.GitChange{InstallationID: 7, Repository: "acme/shop", Branch: "main", PullRequest: 12, Commit: c1, Closed: true}
	for name, cancel := range map[string]func(r checkRig) error{
		"closed": func(r checkRig) error {
			ctx := context.Background()
			if n, err := r.s.RequestGitSyncs(ctx, closed); err != nil || n != 1 {
				r.Fatalf("closed = %d, %v", n, err)
			}
			w, err := r.s.ClaimGitSync(ctx, "w")
			if err != nil {
				return err
			}
			return r.s.CancelPullRequestChecks(ctx, w)
		},
		"off":          func(r checkRig) error { return r.s.DeleteChecks(context.Background(), acct, "shop") },
		"disconnected": func(r checkRig) error { return r.s.DeleteGitSource(context.Background(), acct, "shop") },
		"moved": func(r checkRig) error {
			_, err := r.s.PutGitSource(context.Background(), acct, api.PlanPro, "shop", api.PutAgentContextGitSourceRequest{Repository: "acme/shop", Branch: "dev"})
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newCheckRig(t)
			if n, err := r.s.RequestGitSyncs(context.Background(), closed); err != nil || n != 0 {
				t.Fatalf("closed without a check = %d, %v", n, err)
			}
			c := r.push(c1, change(r))
			if err := cancel(r); err != nil {
				t.Fatal(err)
			}
			got, err := r.s.Check(context.Background(), acct, "shop", c.ID)
			if err != nil {
				t.Fatal(err)
			}
			r.want(got, api.AgentContextCheckCancelled, "Cancelled")
			r.advance()
			if n := r.count(`SELECT count(*) FROM agent_context_packages`); n != 0 {
				t.Fatalf("%d scratch packages left", n)
			}
		})
	}
}

func TestCheckDelivery(t *testing.T) {
	r := newCheckRig(t)
	ctx := context.Background()
	r.push(c1, agentcontexts.PullRequestPackage{Before: r.pkg("a\n"), After: r.pkg("b\n")})
	d, err := r.s.ClaimCheckDelivery(ctx)
	if err != nil || d.Check.Commit != c1 || d.InstallationID != 7 || d.CheckRunID != 0 || d.Attempts != 1 {
		t.Fatalf("claim = %+v, %v", d, err)
	}
	if _, err := r.s.ClaimCheckDelivery(ctx); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("claimed twice: %v", err)
	}
	if err := r.s.DelayCheckDelivery(ctx, d, 0); err != nil {
		t.Fatal(err)
	}
	if d, err = r.s.ClaimCheckDelivery(ctx); err != nil || d.Attempts != 2 {
		t.Fatalf("claim after a delay = %+v, %v", d, err)
	}
	// The check ends while its running state is sent: both are delivered.
	if err := r.s.DeleteChecks(ctx, acct, "shop"); err != nil {
		t.Fatal(err)
	}
	d.CheckRunID = 99
	if err := r.s.SaveCheckDelivery(ctx, d); err != nil {
		t.Fatal(err)
	}
	if d, err = r.s.ClaimCheckDelivery(ctx); err != nil || d.CheckRunID != 99 || d.Check.Conclusion != api.AgentContextCheckCancelled {
		t.Fatalf("claim of the end = %+v, %v", d, err)
	}
	if err := r.s.SaveCheckDelivery(ctx, d); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.ClaimCheckDelivery(ctx); !errors.Is(err, agentcontexts.ErrNotFound) {
		t.Fatalf("a delivered check is due: %v", err)
	}
}

// A newer commit with the same package goes on with the suite that runs: it
// starts no other, and what the suite costs counts once.
func TestPullRequestCheckMovesToANewerCommit(t *testing.T) {
	r := newCheckRig(t)
	change := agentcontexts.PullRequestPackage{Before: r.pkg("a\n"), After: r.pkg("b\n")}
	first := r.push(c1, change)
	r.exec(startSuites)
	r.exec(`INSERT INTO agent_context_runs (account_id, run_key, source, cost_millicents)
		SELECT $1, run_key, 'header', 3000 FROM agent_context_suite_trials WHERE n = 1`, acct)
	r.advance()
	second := r.push(c2, change)
	if second.ID == first.ID || second.Commit != c2 || second.State != api.AgentContextCheckRunning {
		t.Fatalf("second = %+v", second)
	}
	old, err := r.s.Check(context.Background(), acct, "shop", first.ID)
	if err != nil {
		t.Fatal(err)
	}
	r.want(old, api.AgentContextCheckCancelled, "Continued on a newer commit")
	r.advance() // 3000 on both checks is one suite's cost, below the limit of 5000.
	if c := r.latest(); c.State != api.AgentContextCheckRunning || c.CostMillicents != 3000 {
		t.Fatalf("after the move = %+v", c)
	}
	if n := r.count(`SELECT count(*) FROM agent_context_suites WHERE NOT cancel_requested`); n != 1 {
		t.Fatalf("%d suites run", n)
	}
	r.exec(halfPass)
	r.advance()
	if c := r.latest(); c.ID != second.ID || c.Conclusion != api.AgentContextCheckFailure {
		t.Fatalf("verdict = %+v", c)
	}
	if n := r.count(`SELECT count(*) FROM agent_context_packages`); n != 0 {
		t.Fatalf("%d scratch packages left", n)
	}
}

// Every running check is looked at, however many there are.
func TestAdvanceChecksLooksAtEveryCheck(t *testing.T) {
	r := newCheckRig(t)
	const n = 2*api.AgentContextCheckBatch + 1
	r.exec(`INSERT INTO agent_context_checks (account_id, package, installation_id, repository, pr_number, commit_sha, scratch_package_id, suite_id, title, summary)
		SELECT $1, 'other', 7, 'acme/shop', i, $2, gen_random_uuid(), gen_random_uuid(), 't', 's' FROM generate_series(1, $3) i`, acct, c1, n)
	r.advance()
	if left := r.count(`SELECT count(*) FROM agent_context_checks WHERE state = 'running'`); left != 0 {
		t.Fatalf("%d of %d checks were not looked at", left, n)
	}
}
