// adr: 20261223224611
package journeys

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// savedDefinition saves a job file as a definition, runs it by name on a
// workspace snapshot and deletes it, all with the CLI.
func (j *sandboxJobsJourney) savedDefinition(t *testing.T) {
	snapshot := j.sourceSnapshot(t)
	name := j.key + "-saved"
	j.setDefinition(t, name, "test", "-f", "README.md")
	res := j.tg.run(t, sandboxJobWait, "sandbox", "job", "definition", "run", name, "--snapshot", snapshot, "--json")
	j.skipUnoffered(t, res)
	var job sandboxJobView
	if err := json.Unmarshal(res.stdout, &job); err != nil || res.exit != 0 || job.State != "succeeded" {
		t.Fatalf("run definition %s exited %d: %s\n%s", name, res.exit, res.problem(), tail(string(res.stdout), 800))
	}
	j.tg.ok(t, time.Minute, "sandbox", "job", "definition", "delete", name)
	if res := j.tg.run(t, time.Minute, "sandbox", "job", "definition", "get", name); res.exit == 0 {
		t.Errorf("definition %s is still there after its delete", name)
	}
}

// setDefinition saves a one-command definition and deletes it at the end.
func (j *sandboxJobsJourney) setDefinition(t *testing.T, name string, command ...string) {
	t.Helper()
	// The daily run drives the published CLI. One without these commands
	// exits with no output and no problem.
	if res := j.tg.run(t, time.Minute, "sandbox", "job", "definition", "list", "--json"); res.exit != 0 && len(res.stdout) == 0 && jobProblemCode(res) == "" {
		t.Skip("this CLI has no sandbox job definition commands yet")
	}
	raw, err := json.Marshal(map[string]any{"version": 1, "command": command, "timeout_seconds": 120})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "job.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	res := j.tg.run(t, time.Minute, "sandbox", "job", "definition", "set", name, "--file", path, "--json")
	j.skipUnoffered(t, res)
	if res.exit != 0 {
		t.Fatalf("save definition %s: %s", name, res.problem())
	}
	t.Cleanup(func() { j.deleteDefinition(t, name) })
}

// deleteDefinition waits for the definition's last job: one an unfinished job
// uses cannot be deleted. What it leaves behind, a later run sweeps.
func (j *sandboxJobsJourney) deleteDefinition(t *testing.T, name string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Minute)
	for {
		res := j.tg.run(t, time.Minute, "sandbox", "job", "definition", "delete", name, "--json")
		code := jobProblemCode(res)
		if res.exit == 0 || code == "sandbox_job_definition_not_found" {
			return
		}
		if code != "sandbox_job_definition_in_use" || time.Now().After(deadline) {
			t.Logf("warning: cleanup could not delete definition %s: %s", name, res.problem())
			return
		}
		time.Sleep(5 * time.Second)
	}
}

// TestSandboxJobPullRequests runs saved sandbox jobs on a real pull request
// (ADR-20261223224611) and reads the GitHub Checks they leave: one that
// passes, one that fails, and a second push that gets Checks of its own. It
// needs the fixture repository and skips where the feature is switched off.
func TestSandboxJobPullRequests(t *testing.T) {
	tg := needs(t, tierFull, true)
	repo := os.Getenv("GREGALE_E2E_GITHUB_REPO")
	if repo == "" {
		t.Skip("no fixture repository: set GREGALE_E2E_GITHUB_REPO (scripts/e2e-journeys.sh --github-repo)")
	}
	if _, err := exec.LookPath("gh"); err != nil {
		t.Skip("the gh CLI is not installed")
	}
	t.Parallel()
	j := &sandboxJobsJourney{tg: tg, key: tg.slug("sbxpr")}
	pass, fail := j.key+"-pass", j.key+"-fail"
	j.setDefinition(t, pass, "test", "-f", "version.txt")
	j.setDefinition(t, fail, "false")
	for _, name := range []string{pass, fail} {
		res := tg.run(t, time.Minute, "sandbox", "job", "trigger", "set", name, "--repo", repo, "--base", "main", "--json")
		j.skipUnoffered(t, res)
		if res.exit != 0 {
			t.Fatalf("set the trigger of %s: %s", name, res.problem())
		}
		t.Cleanup(func() {
			if res := tg.run(t, time.Minute, "sandbox", "job", "trigger", "delete", name, "--json"); res.exit != 0 {
				t.Logf("warning: cleanup could not delete the trigger of %s: %s", name, res.problem())
			}
		})
	}

	branch := "e2ej-job-" + tg.runID
	base := strings.TrimSpace(gh(t, "api", "repos/"+repo+"/git/ref/heads/main", "--jq", ".object.sha"))
	gh(t, "api", "repos/"+repo+"/git/refs", "-f", "ref=refs/heads/"+branch, "-f", "sha="+base)
	t.Cleanup(func() { ghQuiet("api", "-X", "DELETE", "repos/"+repo+"/git/refs/heads/"+branch) })
	first := ghPutFile(t, repo, branch, "version.txt", "pr-job-1\n", "e2e journeys sandbox jobs "+tg.runID)
	url := strings.TrimSpace(gh(t, "pr", "create", "--repo", repo, "--head", branch, "--base", "main",
		"--title", "e2e journeys sandbox jobs "+tg.runID, "--body", "Opened and closed by the Gregale journey suite."))
	number, err := strconv.Atoi(url[strings.LastIndex(url, "/")+1:])
	if err != nil {
		t.Fatalf("gh pr create printed %q", url)
	}
	t.Cleanup(func() { ghQuiet("pr", "close", strconv.Itoa(number), "--repo", repo) })

	expect := func(sha, name, conclusion string) {
		t.Helper()
		eventually(t, "Check "+name+" ends as "+conclusion, 10*time.Minute, 15*time.Second, func() (bool, string) {
			got := strings.TrimSpace(gh(t, "api", "repos/"+repo+"/commits/"+sha+"/check-runs?per_page=100",
				"--jq", `[.check_runs[] | select(.name == "Gregale / `+name+`") | "\(.status)|\(.conclusion)"] | join(";")`))
			return got == "completed|"+conclusion, "Checks: " + got
		})
	}
	expect(first, pass, "success")
	expect(first, fail, "failure")
	second := ghPutFile(t, repo, branch, "version.txt", "pr-job-2\n", "e2e journeys sandbox jobs again "+tg.runID)
	expect(second, pass, "success")
	expect(second, fail, "failure")
}
