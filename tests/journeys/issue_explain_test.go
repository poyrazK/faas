package journeys

import (
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// explainFiles are deployed with the probe app. The stack names invoice.js;
// why it fails is only visible in rates.js, which has no "partner" entry.
var explainFiles = map[string]string{
	"lib/invoice.js": `import { DISCOUNT_RATES } from "./rates.js";

export function invoiceTotal(invoice) {
  const rate = DISCOUNT_RATES[invoice.customer.tier].percent;
  return invoice.lines.reduce((sum, line) => sum + line.cents, 0) * (1 - rate / 100);
}
`,
	"lib/rates.js": `// Every tier in the customers table needs an entry here.
export const DISCOUNT_RATES = {
  standard: { percent: 0 },
  volume: { percent: 10 },
};
`,
}

// explainedApp is an app deployed from the fixture repository and linked to
// it, with one reported issue whose cause is only in the source.
type explainedApp struct {
	slug, repo, branch string
	commit, deployment string
	issueID            string
}

// needsFixtureRepo returns the fixture repository, or skips.
func needsFixtureRepo(t *testing.T) string {
	t.Helper()
	repo := os.Getenv("GREGALE_E2E_GITHUB_REPO")
	if repo == "" {
		t.Skip("no fixture repository: set GREGALE_E2E_GITHUB_REPO (scripts/e2e-journeys.sh --github-repo)")
	}
	if _, err := exec.LookPath("gh"); err != nil {
		t.Skip("the gh CLI is not installed")
	}
	return repo
}

// report deploys the app and reports its exception.
func (a *explainedApp) report(top *testing.T, tg *target, s *story) {
	s.step("deploy_from_repository", func(t *testing.T) {
		// The branch holds only these files, so it needs the whole probe.
		files := map[string]string{"version.txt": "explain\n"}
		maps.Copy(files, explainFiles)
		src := filepath.Join("testdata", "probe-node")
		entries, err := os.ReadDir(src)
		if err != nil {
			t.Fatalf("read probe source: %v", err)
		}
		for _, e := range entries {
			b, err := os.ReadFile(filepath.Join(src, e.Name()))
			if err != nil {
				t.Fatalf("read probe source: %v", err)
			}
			files[e.Name()] = string(b)
		}
		a.commit = ghBranchWithFiles(t, a.repo, "main", a.branch, files, "e2e journeys explain "+tg.runID)
		if a.deployment = str(tg.deploy(t, a.slug, "--repo", a.repo, "--ref", a.branch), "id"); a.deployment == "" {
			t.Fatalf("the deploy receipt of %s names no deployment", a.slug)
		}
		tg.ok(t, 2*time.Minute, "github", "link", a.slug, "--repo", a.repo, "--branch", a.branch)
	})
	s.step("report_exception", func(t *testing.T) {
		token, _ := issueToken(t, top, tg, a.slug, a.deployment, "explain")
		event := issueEvent(t, "Cannot read properties of undefined (reading 'percent')", 0)
		event["exception_type"], event["route"] = "TypeError", "/invoices/:id"
		event["frames"] = []map[string]any{{"file": "lib/invoice.js", "function": "invoiceTotal", "line": 4, "in_app": true}}
		doc := issueIngestOK(t, tg.apiCall("POST", "/v1/apps/"+a.slug+"/issue-events", event, token))
		if a.issueID = str(doc, "issue_id"); a.issueID == "" {
			t.Fatalf("ingest answer: %s", compact(doc))
		}
	})
}

// TestIssueExplain is the production journey of "Explain this issue"
// (ADR-20261223090000). An app deployed from the fixture repository
// (GREGALE_E2E_GITHUB_REPO) and linked to it reports an exception whose cause
// is only in the source; the explanation must read the failing commit and
// find it. It spends the account's own model key, at most $0.50 and usually
// about $0.10. GREGALE_E2E_MODEL_INTEGRATION names the AI integration when
// the account has several.
func TestIssueExplain(t *testing.T) {
	tg := needs(t, tierFull, true)
	repo := needsFixtureRepo(t)
	t.Parallel()
	hidden := hiddenCapabilities(t, tg)
	for _, capability := range []string{"issues", "issue-ingest", "agents", "issue-explanations"} {
		skipHidden(t, hidden, capability)
	}
	slug := tg.app(t, "issue-explain")
	branch := "e2ej-explain-" + tg.runID
	t.Cleanup(func() { ghQuiet("api", "-X", "DELETE", "repos/"+repo+"/git/refs/heads/"+branch) })
	top := t
	s := newStory(t)

	var explanation map[string]any
	app := &explainedApp{slug: slug, repo: repo, branch: branch}
	app.report(top, tg, s)
	s.step("explain", func(t *testing.T) {
		args := []string{"debug", "issue", "explain", app.issueID, "--app", slug, "--wait"}
		if integration := os.Getenv("GREGALE_E2E_MODEL_INTEGRATION"); integration != "" {
			args = append(args, "--integration", integration)
		}
		res := tg.run(t, 16*time.Minute, args...)
		if res.problemCode() == "issue_explanation_integration" {
			t.Skipf("set GREGALE_E2E_MODEL_INTEGRATION: %s", res.problem())
		}
		if len(res.stdout) == 0 {
			t.Fatalf("explain (exit %d): %s", res.exit, res.problem())
		}
		explanation = object(t, res.stdout)
		if str(explanation, "state") != "succeeded" || str(explanation, "answer.summary") == "" {
			t.Fatalf("explanation: %s", compact(explanation))
		}
		t.Logf("spend %v millicents, confidence %s: %s", num(explanation, "model_spend_millicents"),
			str(explanation, "answer.confidence"), str(explanation, "answer.summary"))
	})
	s.check("read_the_failing_commit", func(t *testing.T) {
		if got := str(explanation, "source_commit"); got != app.commit {
			t.Fatalf("the run read commit %q, want %s", got, app.commit)
		}
	})
	s.check("found_the_cause_in_the_source", func(t *testing.T) {
		// The evidence never names the table, so naming it proves the read.
		if answer := compact(field(explanation, "answer")); !strings.Contains(answer, "DISCOUNT_RATES") && !strings.Contains(answer, "rates.js") {
			t.Fatalf("the answer does not name the discount table: %s", answer)
		}
	})
	s.check("within_the_spend_cap", func(t *testing.T) {
		if spend := num(explanation, "model_spend_millicents"); spend <= 0 || spend > 50_000 {
			t.Fatalf("the run spent %v millicents", spend)
		}
	})
	s.check("listed_on_the_issue", func(t *testing.T) {
		list := tg.ok(t, time.Minute, "debug", "issue", "explanation", "list", app.issueID, "--app", slug)
		if !strings.Contains(string(list.stdout), str(explanation, "id")) {
			t.Fatalf("explanation list: %s", tail(string(list.stdout), 500))
		}
	})
}
