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

// TestSandboxJobTriggers runs saved sandbox jobs from every GitHub event but a
// plain pull request, which TestSandboxJobPullRequests covers: a push to a
// branch, a matrix, a schedule, a pipeline on a pull request, and secrets on a
// push (ADR-20261223224611 amendments 2 to 5 and 12). It reads the GitHub Checks they
// leave. It works on branches of its own in the fixture repository and skips
// where the feature is switched off.
func TestSandboxJobTriggers(t *testing.T) {
	tg := needs(t, tierFull, true)
	repo := os.Getenv("GREGALE_E2E_GITHUB_REPO")
	if repo == "" {
		t.Skip("no fixture repository: set GREGALE_E2E_GITHUB_REPO (scripts/e2e-journeys.sh --github-repo)")
	}
	if _, err := exec.LookPath("gh"); err != nil {
		t.Skip("the gh CLI is not installed")
	}
	t.Parallel()
	j := &sandboxJobTriggersJourney{
		sandboxJobsJourney: sandboxJobsJourney{tg: tg, key: tg.slug("sbxtrg")},
		repo:               repo, branch: "e2ej-trigger-" + tg.runID,
	}
	// The first three steps share this branch, so the whole journey owns it.
	j.base = strings.TrimSpace(gh(t, "api", "repos/"+j.repo+"/git/ref/heads/main", "--jq", ".object.sha"))
	j.createBranch(t, j.branch)
	s := newStory(t)
	if !s.step("push", j.push) {
		return
	}
	s.check("matrix", j.matrix)
	s.check("schedule", j.schedule)
	s.check("pipeline_on_pull_request", j.pullRequestPipeline)
	s.check("secrets", j.secrets)
}

type sandboxJobTriggersJourney struct {
	sandboxJobsJourney
	repo, branch   string
	base, head     string // main's commit, and the one pushed to branch
	installationID float64
}

// push starts every run but the pull request's: one commit on a new branch
// that the push, matrix and schedule triggers all name.
func (j *sandboxJobTriggersJourney) push(t *testing.T) {
	j.setDefinition(t, j.key+"-push", "test", "-f", "version.txt")
	j.installationID = num(j.setTrigger(t, j.key+"-push", "--no-pull-requests", "--push", j.branch), "installation_id")
	j.head = ghPutFile(t, j.repo, j.branch, "version.txt", "trigger-1\n", "e2e journeys sandbox triggers "+j.tg.runID)
	expectSandboxCheck(t, j.repo, j.head, j.key+"-push (push)", "success")
}

func (j *sandboxJobTriggersJourney) matrix(t *testing.T) {
	name := j.key + "-matrix"
	// The value reaches the command, so exactly one of the two jobs fails.
	j.setDefinition(t, name, "sh", "-c", `test "$SHARD" = 1`)
	j.setTrigger(t, name, "--no-pull-requests", "--push", j.branch, "--matrix", "SHARD=1,2")
	sha := ghPutFile(t, j.repo, j.branch, "version.txt", "trigger-2\n", "e2e journeys sandbox matrix "+j.tg.runID)
	j.head = sha
	expectSandboxCheck(t, j.repo, sha, name+" (push, SHARD=1)", "success")
	expectSandboxCheck(t, j.repo, sha, name+" (push, SHARD=2)", "failure")
}

// schedule waits for a slot about two minutes away and reads the Check on the
// branch's head commit.
func (j *sandboxJobTriggersJourney) schedule(t *testing.T) {
	name := j.key + "-schedule"
	j.setDefinition(t, name, "test", "-f", "version.txt")
	minute := time.Now().UTC().Add(2 * time.Minute).Minute()
	saved := j.setTrigger(t, name, "--no-pull-requests", "--schedule", strconv.Itoa(minute)+" * * * *", "--schedule-branch", j.branch)
	if str(saved, "schedule.next_run_at") == "" {
		t.Fatalf("the saved schedule names no next run: %s", compact(saved))
	}
	expectSandboxCheck(t, j.repo, j.head, name+" (schedule)", "success")
}

// pullRequestPipeline runs a two-stage pipeline on a pull request: the first
// stage checks the commit out, the second reads the file it hands over and
// knows the event (amendment 11).
func (j *sandboxJobTriggersJourney) pullRequestPipeline(t *testing.T) {
	slug, _ := j.tg.sharedProbe(t) // A workflow is published only on a deployed app.
	appID := str(object(t, j.tg.ok(t, time.Minute, "app", "get", slug, "--json").stdout), "id")
	build, verify, workflow := j.key+"-build", j.key+"-verify", j.key+"-pipe"
	j.setDefinitionFile(t, build, map[string]any{
		"workflow": map[string]any{"app_id": appID, "repository": j.repo, "ref": "main", "installation_id": j.installationID},
		"command":  []string{"sh", "-ec", "mkdir -p dist; cp version.txt dist/version.txt"}, "artifacts": []string{"dist"},
	})
	j.setDefinitionFile(t, verify, map[string]any{
		"workflow": map[string]any{"app_id": appID, "artifact": "dist"},
		"command":  []string{"sh", "-ec", `grep -q "pipeline-` + j.tg.runID + `" version.txt; test "$GITHUB_EVENT_NAME" = pull_request; test "$GITHUB_BASE_REF" = "` + j.branch + `-base"`},
	})
	j.applyWorkflow(t, slug, workflow, []map[string]any{
		{"name": "build", "sandbox": map[string]any{"definition": build}},
		{"name": "verify", "depends_on": []string{"build"}, "sandbox": map[string]any{"definition": verify}},
	})

	// The pull request targets a branch of its own, so it starts no other
	// journey's trigger on main.
	target, source := j.branch+"-base", j.branch+"-head"
	j.createBranch(t, target)
	j.createBranch(t, source)
	j.setTrigger(t, build, "--base", target, "--workflow", workflow)
	sha := ghPutFile(t, j.repo, source, "version.txt", "pipeline-"+j.tg.runID+"\n", "e2e journeys sandbox pipeline "+j.tg.runID)
	url := strings.TrimSpace(gh(t, "pr", "create", "--repo", j.repo, "--head", source, "--base", target,
		"--title", "e2e journeys sandbox pipeline "+j.tg.runID, "--body", "Opened and closed by the Gregale journey suite."))
	t.Cleanup(func() { ghQuiet("pr", "close", url) })
	expectSandboxCheck(t, j.repo, sha, build+" (pipeline "+workflow+")", "success")
}

// secrets gives a stored secret to a job, and to the last stage of a pipeline,
// that a push to a named branch starts (amendment 12).
func (j *sandboxJobTriggersJourney) secrets(t *testing.T) {
	ref, value := j.secretEnvironment(t)+"/TOKEN", j.key+"-value"
	res := j.tg.execStdin(t, value+"\n", time.Minute, "sandbox", "job", "secret", "set", ref, "--from-stdin", "--json")
	j.skipUnoffered(t, res)
	if res.exit != 0 {
		t.Fatalf("store the secret: %s", res.problem())
	}
	t.Cleanup(func() { j.tg.run(t, time.Minute, "sandbox", "job", "secret", "revoke", ref, "--json") })
	slug, _ := j.tg.sharedProbe(t)
	source := map[string]any{"app_id": str(object(t, j.tg.ok(t, time.Minute, "app", "get", slug, "--json").stdout), "id"),
		"repository": j.repo, "ref": "main", "installation_id": j.installationID}
	deploy := func() map[string]any {
		return map[string]any{"command": []string{"sh", "-c", `test "$TOKEN" = "$1"`, "deploy", value},
			"secrets": []map[string]string{{"env": "TOKEN", "reference": ref}}}
	}
	single, build, last, workflow := j.key+"-secret", j.key+"-sbuild", j.key+"-sdeploy", j.key+"-swf"
	j.setDefinitionFile(t, single, deploy())
	j.setDefinitionFile(t, build, map[string]any{"workflow": source, "command": []string{"sh", "-c", `test -z "$TOKEN"`}})
	stage := deploy()
	stage["workflow"] = source
	j.setDefinitionFile(t, last, stage)
	j.applyWorkflow(t, slug, workflow, []map[string]any{
		{"name": "build", "sandbox": map[string]any{"definition": build}},
		{"name": "deploy", "depends_on": []string{"build"}, "sandbox": map[string]any{"definition": last}},
	})

	branch := j.branch + "-secrets"
	j.createBranch(t, branch)
	saved := j.setTrigger(t, single, "--no-pull-requests", "--push", branch, "--allow-secrets")
	if !strings.Contains(compact(saved["unprotected_branches"]), branch) {
		t.Errorf("no warning about the unprotected branch: %s", compact(saved))
	}
	j.setTrigger(t, build, "--no-pull-requests", "--push", branch, "--allow-secrets", "--workflow", workflow)
	sha := ghPutFile(t, j.repo, branch, "version.txt", "secrets\n", "e2e journeys sandbox secrets "+j.tg.runID)
	expectSandboxCheck(t, j.repo, sha, single+" (push)", "success")
	expectSandboxCheck(t, j.repo, sha, build+" (push, pipeline "+workflow+")", "success")
}

func (j *sandboxJobTriggersJourney) createBranch(t *testing.T, name string) {
	t.Helper()
	gh(t, "api", "repos/"+j.repo+"/git/refs", "-f", "ref=refs/heads/"+name, "-f", "sha="+j.base)
	t.Cleanup(func() { ghQuiet("api", "-X", "DELETE", "repos/"+j.repo+"/git/refs/heads/"+name) })
}

// setTrigger connects a definition to the fixture repository and returns the
// saved trigger. It is deleted before its definition.
func (j *sandboxJobTriggersJourney) setTrigger(t *testing.T, name string, args ...string) map[string]any {
	t.Helper()
	res := j.tg.run(t, time.Minute, append([]string{"sandbox", "job", "trigger", "set", name, "--repo", j.repo, "--json"}, args...)...)
	j.skipUnoffered(t, res)
	if res.exit != 0 {
		t.Fatalf("set the trigger of %s: %s", name, res.problem())
	}
	t.Cleanup(func() {
		if res := j.tg.run(t, time.Minute, "sandbox", "job", "trigger", "delete", name, "--json"); res.exit != 0 {
			t.Logf("warning: cleanup could not delete the trigger of %s: %s", name, res.problem())
		}
	})
	return object(t, res.stdout)
}

func (j *sandboxJobsJourney) setDefinitionFile(t *testing.T, name string, spec map[string]any) {
	t.Helper()
	spec["version"], spec["timeout_seconds"] = 1, 120
	raw, err := json.Marshal(spec)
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

// expectSandboxCheck waits until the commit's one Check of that name has ended
// and returns its title. A Check that ended in another way never recovers, so it
// fails at once.
func expectSandboxCheck(t *testing.T, repo, sha, name, conclusion string) string {
	t.Helper()
	var title string
	eventually(t, "Check "+name+" ends as "+conclusion, 10*time.Minute, 15*time.Second, func() (bool, string) {
		got, err := ghTry("api", "repos/"+repo+"/commits/"+sha+"/check-runs?per_page=100",
			"--jq", `.check_runs[] | select(.name == "Gregale / `+name+`") | "\(.status)|\(.conclusion)|\(.output.title)"`)
		if err != nil {
			return false, err.Error()
		}
		got = strings.TrimSpace(got)
		ended, only := strings.CutPrefix(got, "completed|")
		if !only || strings.Contains(got, "\n") {
			return false, "Checks: " + got
		}
		var result string
		if result, title, _ = strings.Cut(ended, "|"); result != conclusion {
			t.Fatalf("Check %s ended as %s (%s), want %s", name, result, title, conclusion)
		}
		return true, ""
	})
	return title
}
