// adr: 20261223224611
package journeys

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestSandboxJobOptions covers what GitHub itself decides: which files a
// commit changes, what a merge gives, and which event it sends to a job that
// was imported from GitHub Actions (ADR-20261223224611 amendments 6, 7, 9 and
// 10). Fakes of GitHub's answers cannot find a change on its side: path
// filters once ran every job because its comparisons had got a new header.
func TestSandboxJobOptions(t *testing.T) {
	tg := needs(t, tierFull, true)
	repo := os.Getenv("GREGALE_E2E_GITHUB_REPO")
	if repo == "" {
		t.Skip("no fixture repository: set GREGALE_E2E_GITHUB_REPO (scripts/e2e-journeys.sh --github-repo)")
	}
	if _, err := exec.LookPath("gh"); err != nil {
		t.Skip("the gh CLI is not installed")
	}
	t.Parallel()
	j := &sandboxJobOptionsJourney{sandboxJobTriggersJourney: sandboxJobTriggersJourney{
		sandboxJobsJourney: sandboxJobsJourney{tg: tg, key: tg.slug("sbxopt")},
		repo:               repo, branch: "e2ej-options-" + tg.runID,
	}}
	j.base = strings.TrimSpace(gh(t, "api", "repos/"+j.repo+"/git/ref/heads/main", "--jq", ".object.sha"))
	j.start(t) // Not a step: a step's cleanup would remove the branches before the others read them.
	s := newStory(t)
	s.check("imported_job", j.importedJob)
	s.check("merge_result", j.mergeResult)
	s.check("merge_conflict", j.mergeConflict)
	s.check("paths", j.paths)
}

type sandboxJobOptionsJourney struct {
	sandboxJobTriggersJourney
	pushed, good, conflicting string // Commits of the base branch and of the two pull requests.
}

func (j *sandboxJobOptionsJourney) name(kind string) string { return j.key + "-" + kind }

// start saves the jobs, then moves the base branch on after two pull requests
// left it: only the merge of the good one holds both edits, and the other one
// conflicts.
func (j *sandboxJobOptionsJourney) start(t *testing.T) {
	good, conflicting := j.branch+"-good", j.branch+"-conflict"
	for _, name := range []string{j.branch, good, conflicting} {
		j.createBranch(t, name)
	}
	j.importDefinition(t)
	j.setTrigger(t, j.name("import"), "--base", j.branch, "--push", j.branch)
	j.setDefinition(t, j.name("merge"), "sh", "-c", "grep -qx base README.md && grep -qx head package.json")
	j.setTrigger(t, j.name("merge"), "--base", j.branch, "--merge-result")
	// Both jobs fail if they run, so a success means that the paths kept it
	// from running, and a failure that they did not.
	for kind, pattern := range map[string]string{"skipped": "web/**", "matched": "package.*"} {
		j.setDefinition(t, j.name(kind), "false")
		j.setTrigger(t, j.name(kind), "--base", j.branch, "--paths", pattern)
	}

	message := "e2e journeys sandbox options " + j.tg.runID
	j.good = ghPutFile(t, j.repo, good, "package.json", "head\n", message)
	j.conflicting = ghPutFile(t, j.repo, conflicting, "version.txt", "conflict\n", message)
	ghPutFile(t, j.repo, j.branch, "version.txt", "options\n", message)
	j.pushed = ghPutFile(t, j.repo, j.branch, "README.md", "base\n", message)
	for _, head := range []string{good, conflicting} {
		url := strings.TrimSpace(gh(t, "pr", "create", "--repo", j.repo, "--head", head, "--base", j.branch,
			"--title", message, "--body", "Opened and closed by the Gregale journey suite."))
		t.Cleanup(func() { ghQuiet("pr", "close", url) })
	}
}

// importDefinition converts a workflow with a step output, a variable for
// later steps and conditions on the event, and saves the result.
func (j *sandboxJobOptionsJourney) importDefinition(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	workflow, out := filepath.Join(dir, "ci.yml"), filepath.Join(dir, "job.json")
	body := strings.ReplaceAll(`on:
  push: {branches: [BRANCH]}
  pull_request: {branches: [BRANCH]}
jobs:
  test:
    runs-on: ubuntu-latest
    timeout-minutes: 2
    steps:
      - uses: actions/checkout@v4
      - id: read
        run: |
          echo "version=$(cat version.txt)" >> "$GITHUB_OUTPUT"
          echo "WORDS=two words" >> "$GITHUB_ENV"
      - run: test -n "${{ steps.read.outputs.version }}" && test "$WORDS" = "two words"
      - if: github.event_name == 'push' && github.ref == 'refs/heads/BRANCH'
        run: touch pushed
      - if: github.event_name == 'pull_request'
        run: test "$GITHUB_BASE_REF" = BRANCH && touch pulled
      - run: test "$(ls pushed pulled 2>/dev/null)" = "$(test "$GITHUB_EVENT_NAME" = push && echo pushed || echo pulled)"
`, "BRANCH", j.branch)
	if err := os.WriteFile(workflow, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	name := j.name("import")
	j.tg.ok(t, time.Minute, "sandbox", "job", "definition", "import", name, "--file", workflow, "--out", out)
	res := j.tg.run(t, time.Minute, "sandbox", "job", "definition", "set", name, "--file", out, "--json")
	j.skipUnoffered(t, res)
	if res.exit != 0 {
		t.Fatalf("save the imported definition: %s", res.problem())
	}
	t.Cleanup(func() { j.deleteDefinition(t, name) })
}

func (j *sandboxJobOptionsJourney) importedJob(t *testing.T) {
	expectSandboxCheck(t, j.repo, j.pushed, j.name("import")+" (push)", "success")
	expectSandboxCheck(t, j.repo, j.good, j.name("import"), "success")
}

func (j *sandboxJobOptionsJourney) mergeResult(t *testing.T) {
	expectSandboxCheck(t, j.repo, j.good, j.name("merge"), "success")
}

func (j *sandboxJobOptionsJourney) mergeConflict(t *testing.T) {
	expectSandboxCheck(t, j.repo, j.conflicting, j.name("merge"), "failure")
	j.expectTitle(t, j.conflicting, j.name("merge"), "Merge conflict")
}

func (j *sandboxJobOptionsJourney) paths(t *testing.T) {
	expectSandboxCheck(t, j.repo, j.good, j.name("matched"), "failure")
	expectSandboxCheck(t, j.repo, j.good, j.name("skipped"), "success")
	j.expectTitle(t, j.good, j.name("skipped"), "Nothing to test")
}

func (j *sandboxJobOptionsJourney) expectTitle(t *testing.T, sha, name, want string) {
	t.Helper()
	got := strings.TrimSpace(gh(t, "api", "repos/"+j.repo+"/commits/"+sha+"/check-runs?per_page=100",
		"--jq", `[.check_runs[] | select(.name == "Gregale / `+name+`") | .output.title] | join(";")`))
	if got != want {
		t.Errorf("Check %s says %q, want %q", name, got, want)
	}
}
