package journeys

import (
	"os"
	"strings"
	"testing"
	"time"
)

// TestIssueFix is the production journey of a drafted fix
// (ADR-20261226173000), on the app and issue of TestIssueExplain. The fix
// must change the table that lacks the entry, nothing may reach GitHub before
// its digest is named, and the pull request must be a draft. It spends the
// account's own model key, at most $1.50 and usually well under $0.50.
func TestIssueFix(t *testing.T) {
	tg := needs(t, tierFull, true)
	repo := needsFixtureRepo(t)
	t.Parallel()
	hidden := hiddenCapabilities(t, tg)
	for _, capability := range []string{"issues", "issue-ingest", "agents", "issue-explanations", "issue-fixes"} {
		skipHidden(t, hidden, capability)
	}
	app := &explainedApp{slug: tg.app(t, "issue-fix"), repo: repo, branch: "e2ej-fix-" + tg.runID}
	var fixBranch string
	// GitHub closes a pull request whose branch is deleted.
	t.Cleanup(func() {
		for _, branch := range []string{fixBranch, app.branch} {
			if branch != "" {
				ghQuiet("api", "-X", "DELETE", "repos/"+repo+"/git/refs/heads/"+branch)
			}
		}
	})
	s := newStory(t)
	app.report(t, tg, s)

	model := []string{}
	if integration := os.Getenv("GREGALE_E2E_MODEL_INTEGRATION"); integration != "" {
		model = []string{"--integration", integration}
	}
	branchExists := func(t *testing.T) bool {
		t.Helper()
		return strings.Contains(gh(t, "api", "repos/"+repo+"/git/matching-refs/heads/"+fixBranch, "--jq", ".[].ref"), fixBranch)
	}
	var fix map[string]any
	var fixID string
	s.step("explain", func(t *testing.T) {
		res := tg.run(t, 16*time.Minute, append([]string{"debug", "issue", "explain", app.issueID, "--app", app.slug, "--wait"}, model...)...)
		if len(res.stdout) == 0 {
			t.Fatalf("explain (exit %d): %s", res.exit, res.problem())
		}
		if e := object(t, res.stdout); str(e, "state") != "succeeded" || str(e, "source_commit") != app.commit {
			t.Fatalf("explanation: %s", compact(e))
		}
	})
	s.step("draft_a_fix", func(t *testing.T) {
		res := tg.run(t, 21*time.Minute, append([]string{"debug", "issue", "fix", "start", app.issueID, "--app", app.slug, "--wait"}, model...)...)
		if len(res.stdout) == 0 {
			t.Fatalf("fix (exit %d): %s", res.exit, res.problem())
		}
		fix = object(t, res.stdout)
		if fixID = str(fix, "id"); str(fix, "state") != "succeeded" || str(fix, "changes_sha256") == "" {
			t.Fatalf("fix: %s", compact(fix))
		}
		fixBranch = "gregale/agent/issue-fix-" + fixID
		t.Logf("spend %v millicents: %s", num(fix, "model_spend_millicents"), str(fix, "summary"))
	})
	s.check("diff_changes_the_cause", func(t *testing.T) {
		if files := compact(field(fix, "files")); !strings.Contains(files, "rates.js") && !strings.Contains(files, "invoice.js") {
			t.Fatalf("the fix changes neither the table nor its reader: %s", files)
		}
	})
	s.check("within_the_spend_cap", func(t *testing.T) {
		if spend := num(fix, "model_spend_millicents"); spend <= 0 || spend > 100_000 {
			t.Fatalf("the run spent %v millicents", spend)
		}
	})
	s.step("nothing_pushed_without_the_digest", func(t *testing.T) {
		res := tg.run(t, time.Minute, "debug", "issue", "fix", "open-pr", app.issueID, fixID, "--app", app.slug, "--yes", "--changes-sha256", strings.Repeat("0", 64))
		if res.exit == 0 || res.problemCode() != "issue_fix_changed" {
			t.Fatalf("a wrong digest (exit %d): %s", res.exit, res.problem())
		}
		if branchExists(t) {
			t.Fatalf("the branch %s exists before anyone asked for it", fixBranch)
		}
	})
	s.step("open_a_draft_pull_request", func(t *testing.T) {
		open := []string{"debug", "issue", "fix", "open-pr", app.issueID, fixID, "--app", app.slug, "--yes", "--changes-sha256", str(fix, "changes_sha256")}
		res := tg.run(t, 4*time.Minute, open...)
		if res.problemCode() == "issue_fix_pull_request_refused" && strings.Contains(res.problem(), "cannot have drafts") {
			// A private fixture repository on GitHub's free plan. The changes
			// must then be on the branch the answer names.
			if !strings.Contains(res.problem(), fixBranch) || !branchExists(t) {
				t.Fatalf("the refusal does not leave the changes on a branch: %s", res.problem())
			}
			t.Skipf("GitHub allows no drafts in %s; the changes are on %s", repo, fixBranch)
		}
		if res.exit != 0 {
			t.Fatalf("open-pr (exit %d): %s", res.exit, res.problem())
		}
		number := str(object(t, res.stdout), "pull_request.url")
		number = number[strings.LastIndex(number, "/")+1:]
		if got := strings.TrimSpace(gh(t, "api", "repos/"+repo+"/pulls/"+number, "--jq", `[.draft, .state, .head.ref, .base.ref] | map(tostring) | join(" ")`)); got != "true open "+fixBranch+" "+app.branch {
			t.Fatalf("pull request #%s: %s", number, got)
		}
		again := object(t, tg.ok(t, 4*time.Minute, open...).stdout)
		if url := str(again, "pull_request.url"); !strings.HasSuffix(url, "/"+number) {
			t.Fatalf("asking again answers %s, not #%s", url, number)
		}
	})
}
