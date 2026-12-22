package journeys

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// sourceSnapshotRe finds a job run's source snapshot, which the CLI prints to
// stderr before the job starts: "Source snapshot ID" when it uploads one,
// "Reusing source snapshot ID" when an earlier run left the same source.
var sourceSnapshotRe = regexp.MustCompile(`(?i)source snapshot ([0-9a-f-]{36})`)

// pipeline runs a stored workflow of two sandbox stages on the shared probe
// app (ADR-20261206154100, sequential sandbox workflows): build saves a dist
// artifact and structured outputs, verify starts from that artifact and reads
// build's outputs. It checks the pipeline preflight, the run and each stage's
// job, then that a definition a workflow names cannot be deleted and, once
// the workflow is gone, can. It skips where pipelines are not offered.
func (j *sandboxJobsJourney) pipeline(t *testing.T) {
	slug, _ := j.tg.sharedProbe(t)
	appID := str(object(t, j.tg.ok(t, time.Minute, "app", "get", slug, "--json").stdout), "id")
	if appID == "" {
		t.Fatalf("app get %s printed no id", slug)
	}
	snapshot := j.sourceSnapshot(t)
	key := j.tg.scopedKey(t, "sbxpipe", "deploy:write", "apps:read", "sandboxes:read")
	build, verify := j.key+"-build", j.key+"-verify"
	j.saveDefinition(t, key, build, map[string]any{
		"workflow":        map[string]any{"app_id": appID, "snapshot_id": snapshot},
		"command":         []string{"sh", "-ec", `mkdir -p dist; echo built > dist/app.txt; echo '{"stage":"build","files":1}' > out.json`},
		"artifacts":       []string{"dist"},
		"output_file":     "out.json",
		"timeout_seconds": 120,
	})
	j.saveDefinition(t, key, verify, map[string]any{
		"workflow": map[string]any{"app_id": appID, "artifact": "dist", "previous_outputs": true},
		"command": []string{"sh", "-ec", `test "$(cat app.txt)" = built; grep -q '"files":1' .gregale-inputs.json; ` +
			`echo '{"verified":true}' > out.json`},
		"output_file":     "out.json",
		"timeout_seconds": 120,
	})
	steps := []map[string]any{
		{"name": "build", "sandbox": map[string]any{"definition": build}},
		{"name": "verify", "depends_on": []string{"build"}, "sandbox": map[string]any{"definition": verify}},
	}
	workflow := j.key + "-pipe"

	check := j.tg.apiCall(http.MethodPost, "/v1/sandbox-pipelines/check", map[string]any{
		"app_id": appID, "workflow": map[string]any{"name": workflow, "steps": steps}}, key)
	if check.err == nil && check.status == http.StatusUnprocessableEntity && strings.Contains(string(check.body), "sandbox_unsupported") {
		t.Skipf("sandbox pipelines are not offered here: %s", tail(string(check.body), 300))
	}
	plan := jsonBody(t, check)
	if planned, _ := field(plan, "stages").([]any); check.status != http.StatusOK || len(planned) != 2 {
		t.Fatalf("pipeline check: %s", check)
	}

	j.applyWorkflow(t, slug, workflow, steps)
	res := j.tg.run(t, 15*time.Minute, "workflow", "run", workflow, "--app", slug, "--wait", "--timeout", "12m", "--json")
	run := object(t, res.stdout)
	if res.exit != 0 || str(run, "status") != "succeeded" || field(run, "output.outputs.verified") != true {
		t.Fatalf("pipeline run exited %d: status %q, output %s: %s", res.exit, str(run, "status"), compact(field(run, "output")), res.problem())
	}
	stages, err := decodeObjects(j.tg.ok(t, time.Minute, "workflow", "steps", str(run, "id"), "--json").stdout)
	if err != nil || len(stages) != 2 {
		t.Fatalf("workflow steps: %d stages, %v", len(stages), err)
	}
	first, second := stages[0], stages[1]
	if str(first, "output.state") != "succeeded" || str(first, "output.job_id") == "" ||
		num(first, "output.outputs.files") != 1 || str(first, "output.artifacts.0.path") != "dist" {
		t.Errorf("build stage %s", compact(first))
	}
	if str(second, "output.state") != "succeeded" || str(second, "output.job_id") == "" || str(second, "output.job_id") == str(first, "output.job_id") {
		t.Errorf("verify stage %s", compact(second))
	}

	// A definition the stored workflow names stays until the workflow goes.
	del := j.tg.apiCall(http.MethodDelete, "/v1/sandbox-job-definitions/"+build, nil, key)
	if del.status == http.StatusMethodNotAllowed {
		t.Logf("this control plane cannot delete sandbox job definitions yet: %s", del)
		return
	}
	if del.status != http.StatusConflict || !strings.Contains(string(del.body), "sandbox_job_definition_in_use") {
		t.Errorf("delete a definition the workflow names: %s", del)
	}
	j.deleteWorkflow(t, slug, workflow)
	for _, name := range []string{build, verify} {
		if del := j.tg.apiCall(http.MethodDelete, "/v1/sandbox-job-definitions/"+name, nil, key); del.status != http.StatusNoContent {
			t.Errorf("delete definition %s: %s", name, del)
		}
		if got := j.tg.apiCall(http.MethodGet, "/v1/sandbox-job-definitions/"+name, nil, key); got.status != http.StatusNotFound {
			t.Errorf("read deleted definition %s: %s", name, got)
		}
	}
}

// sourceSnapshot uploads a one-file source tree with a trivial job and
// returns its snapshot, which a workflow binding can name.
func (j *sandboxJobsJourney) sourceSnapshot(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("sandbox pipeline journey\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := j.tg.run(t, sandboxJobWait, "sandbox", "job", "run", "--json", "--source", dir, "--", "true")
	j.skipUnoffered(t, res)
	m := sourceSnapshotRe.FindStringSubmatch(string(res.stderr))
	if res.exit != 0 || m == nil {
		t.Fatalf("upload a source snapshot: exit %d: %s", res.exit, tail(string(res.stderr), 500))
	}
	return m[1]
}

// saveDefinition saves a definition and deletes it when the test ends; a
// workflow that names it must be deleted first, which the later-registered
// workflow cleanup does.
func (j *sandboxJobsJourney) saveDefinition(t *testing.T, key, name string, spec map[string]any) {
	t.Helper()
	res := j.tg.apiCall(http.MethodPut, "/v1/sandbox-job-definitions/"+name, spec, key)
	if res.err != nil || res.status != http.StatusOK {
		t.Fatalf("save definition %s: %s", name, res)
	}
	t.Cleanup(func() {
		if res := j.tg.apiCall(http.MethodDelete, "/v1/sandbox-job-definitions/"+name, nil, key); res.status != http.StatusNoContent &&
			res.status != http.StatusNotFound && res.status != http.StatusMethodNotAllowed {
			t.Logf("warning: cleanup could not delete definition %s: %s", name, res)
		}
	})
}

func (j *sandboxJobsJourney) applyWorkflow(t *testing.T, slug, name string, steps []map[string]any) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"name": name, "steps": steps})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "workflow.json")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	saved := object(t, j.tg.ok(t, time.Minute, "workflow", "stored", "apply", "--app", slug, "--file", path, "--expected-version", "0", "--json").stdout)
	t.Cleanup(func() { j.deleteWorkflow(t, slug, name) })
	version := strconv.FormatInt(int64(num(saved, "version")), 10)
	j.tg.ok(t, time.Minute, "workflow", "stored", "publish", "--app", slug, "--name", name, "--expected-version", version, "--json")
}

// deleteWorkflow deletes a stored workflow if it still exists.
func (j *sandboxJobsJourney) deleteWorkflow(t *testing.T, slug, name string) {
	t.Helper()
	got := j.tg.run(t, time.Minute, "workflow", "stored", "get", "--app", slug, "--name", name, "--json")
	if got.exit != 0 {
		return
	}
	version := strconv.FormatInt(int64(num(object(t, got.stdout), "version")), 10)
	if res := j.tg.run(t, time.Minute, "workflow", "stored", "delete", "--app", slug, "--name", name,
		"--expected-version", version, "--yes", "--json"); res.exit != 0 {
		t.Logf("warning: could not delete stored workflow %s: %s", name, res.problem())
	}
}
