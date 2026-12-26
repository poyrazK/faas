package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

const waitSourceSHA = "b752ee8f17ee16c4567035020a8c148730a142dc"

// A release waits for the image jobs it needs, not for the whole images.yml
// run: rc.423's build (2026-12-26) timed out while only the run's closing gate
// job was still queued.
func TestWaitImageJobs(t *testing.T) {
	run := func(status string) string {
		return `{"workflow_runs":[{"id":7,"head_sha":"` + waitSourceSHA + `","status":"` + status + `","html_url":"https://run/7"}]}`
	}
	job := func(id, name, status, conclusion string) string {
		return `{"id":` + id + `,"name":"` + name + `","status":"` + status + `","conclusion":` + conclusion + `,"html_url":"https://job/` + id + `"}`
	}
	jobs := func(items ...string) string { return `{"jobs":[` + strings.Join(items, ",") + `]}` }
	builderDone := job("1", "builder-base (linux/amd64)", "completed", `"success"`)
	agentDone := job("2", "agent-base (linux/amd64)", "completed", `"success"`)
	agentRunning := job("2", "agent-base (linux/amd64)", "in_progress", "null")
	gateQueued := job("3", "runtime-contract-gate", "queued", "null")

	for _, tc := range []struct {
		name string
		// Successive answers of the runs and jobs API; the last one repeats.
		// "ERROR" makes that call fail.
		runs, jobs []string
		env        []string
		wantExit   int
		wantText   string
	}{
		{name: "needed jobs done while the run still waits for its gate", runs: []string{run("in_progress")},
			jobs:     []string{jobs(builderDone, agentDone, gateQueued)},
			wantText: "images.yml published: builder-base (linux/amd64), agent-base (linux/amd64)"},
		{name: "waits for a job that is still running", runs: []string{run("in_progress")},
			jobs:     []string{jobs(builderDone, agentRunning), jobs(builderDone, agentDone)},
			wantText: "waiting for agent-base (linux/amd64)"},
		{name: "a job on a later page counts", runs: []string{run("in_progress")},
			jobs:     []string{jobs(builderDone) + "\n" + jobs(agentDone)},
			wantText: "images.yml published"},
		{name: "a failed job fails at once", runs: []string{run("in_progress")},
			jobs:     []string{jobs(builderDone, job("2", "agent-base (linux/amd64)", "completed", `"failure"`))},
			wantExit: 1, wantText: "did not publish every image for " + waitSourceSHA + ": agent-base (linux/amd64): failure https://job/2"},
		{name: "a skipped job published nothing", runs: []string{run("completed")},
			jobs:     []string{jobs(builderDone, job("2", "agent-base (linux/amd64)", "completed", `"skipped"`))},
			wantExit: 1, wantText: "agent-base (linux/amd64): skipped"},
		{name: "a finished run without the job fails", runs: []string{run("completed")},
			jobs:     []string{jobs(builderDone)},
			wantExit: 1, wantText: "ended without: agent-base (linux/amd64)"},
		{name: "no run for the commit fails", runs: []string{`{"workflow_runs":[]}`}, env: []string{"IMAGE_RUN_WAIT_MINUTES=0"},
			wantExit: 1, wantText: "images.yml has no push run on main for " + waitSourceSHA},
		{name: "the wait ends", runs: []string{run("in_progress")}, env: []string{"IMAGE_WAIT_MINUTES=0"},
			jobs:     []string{jobs(builderDone, agentRunning)},
			wantExit: 1, wantText: "timed out after 0 minutes in all waiting for images.yml to publish agent-base (linux/amd64)"},
		{name: "a later wait keeps the first one's deadline", runs: []string{run("in_progress")}, env: []string{"IMAGE_WAIT_UNTIL=1"},
			jobs:     []string{jobs(builderDone, agentRunning)},
			wantExit: 1, wantText: "timed out"},
		{name: "a finished image passes after the deadline", runs: []string{run("in_progress")}, env: []string{"IMAGE_WAIT_UNTIL=1"},
			jobs:     []string{jobs(builderDone, agentDone)},
			wantText: "images.yml published"},
		{name: "one failed API call is retried", runs: []string{"ERROR", run("in_progress")},
			jobs:     []string{"ERROR", jobs(builderDone, agentDone)},
			wantText: "images.yml published"},
		{name: "a dead API fails", runs: []string{"ERROR"},
			wantExit: 1, wantText: "10 failed attempts in a row"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			temp := t.TempDir()
			for kind, answers := range map[string][]string{"runs": tc.runs, "jobs": tc.jobs} {
				for i, answer := range answers {
					name := filepath.Join(temp, kind+"."+string(rune('1'+i)))
					if err := os.WriteFile(name, []byte(answer), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}
			fakeGH := `#!/usr/bin/env bash
kind=runs; [[ "$*" == */jobs?* ]] && kind=jobs
n=$(( $(cat "$FAKE_DIR/$kind.count" 2>/dev/null || echo 0) + 1 ))
echo "$n" > "$FAKE_DIR/$kind.count"
while [[ "$n" -gt 1 && ! -f "$FAKE_DIR/$kind.$n" ]]; do n=$(( n - 1 )); done
[[ "$(cat "$FAKE_DIR/$kind.$n")" == ERROR ]] && { echo "HTTP 502" >&2; exit 1; }
cat "$FAKE_DIR/$kind.$n"
`
			if err := os.WriteFile(filepath.Join(temp, "gh"), []byte(fakeGH), 0o755); err != nil { //nolint:gosec // an executable test stub
				t.Fatal(err)
			}
			command := exec.Command("bash", filepath.Join("..", "..", "scripts", "ci", "wait_image_jobs.sh"),
				waitSourceSHA, "builder-base (linux/amd64)", "agent-base (linux/amd64)")
			command.Env = append(os.Environ(), "PATH="+temp+":"+os.Getenv("PATH"), "FAKE_DIR="+temp,
				"GITHUB_REPOSITORY=o/r", "IMAGE_WAIT_SECONDS=0", "IMAGE_WAIT_UNTIL=", "GITHUB_ENV="+filepath.Join(temp, "env"))
			command.Env = append(command.Env, tc.env...)
			output, _ := command.CombinedOutput()
			if got := command.ProcessState.ExitCode(); got != tc.wantExit {
				t.Fatalf("exit = %d, want %d; output:\n%s", got, tc.wantExit, output)
			}
			if !strings.Contains(string(output), tc.wantText) {
				t.Fatalf("output missing %q:\n%s", tc.wantText, output)
			}
			shared, _ := os.ReadFile(filepath.Join(temp, "env"))
			given := slices.Contains(tc.env, "IMAGE_WAIT_UNTIL=1")
			if got := strings.HasPrefix(string(shared), "IMAGE_WAIT_UNTIL="); got == given {
				t.Fatalf("deadline shared with later steps = %v, want %v", got, !given)
			}
		})
	}
}

// The jobs release.yml waits for are named after images.yml's jobs; a renamed
// job would hold every release until the wait ends.
func TestReleaseWaitsForExistingImageJobs(t *testing.T) {
	read := func(name string) string {
		body, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", name))
		if err != nil {
			t.Fatal(err)
		}
		return string(body)
	}
	release, images := read("release.yml"), read("images.yml")
	if strings.Contains(release, "IMAGE_RUN_SUCCEEDED") {
		t.Error("release.yml waits for a whole images.yml run again")
	}
	if got := strings.Count(release, "\n          scripts/ci/wait_image_jobs.sh "); got != 3 {
		t.Errorf("release.yml waits for image jobs in %d steps, want 3 (builder, agent and runtime bases)", got)
	}

	const builder = "linux/amd64 + linux/arm64"
	if !strings.Contains(release, `"builder-base (`+builder+`)"`) ||
		!strings.Contains(images, `name: builder-base (${{ github.event_name == 'pull_request' && 'linux/amd64' || '`+builder+`' }})`) {
		t.Error("release.yml and images.yml name the builder-base job differently")
	}
	if !strings.Contains(images, "name: ${{ matrix.image }} (linux/amd64)") {
		t.Error("images.yml renamed its runtime base jobs")
	}
	list := regexp.MustCompile(`(?s)declare -a RUNTIME_IMAGES=\((.*?)\n +\)`).FindStringSubmatch(release)
	if list == nil {
		t.Fatal("release.yml has no RUNTIME_IMAGES list")
	}
	needed := []string{"agent-base"}
	for _, item := range regexp.MustCompile(`"[A-Z0-9_]+ ([a-z0-9-]+)"`).FindAllStringSubmatch(list[1], -1) {
		needed = append(needed, item[1])
	}
	if len(needed) < 2 {
		t.Fatal("found no runtime image in RUNTIME_IMAGES")
	}
	for _, image := range needed {
		if !strings.Contains(images, "- image: "+image+"\n") {
			t.Errorf("images.yml has no job for %s", image)
		}
	}
}
