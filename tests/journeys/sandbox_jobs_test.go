package journeys

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestSandboxJobs runs multi-step sandbox jobs the way a customer's CI does
// (ADR-20261206154100): a versioned definition with two steps, a dependency
// cache and a structured output file, then the same job again to restore the
// cache, then three jobs in one FIFO concurrency group where the second
// waits for the first and the third is cancelled while it waits, then a job
// that reads a provisioned sandbox job secret, then a two-stage pipeline (a
// stored workflow of sandbox stages), then a job that boots a sandbox
// template's build. It skips where sandbox jobs, their steps, their queue,
// their secrets, pipelines or templates are not offered
// (FAAS_SANDBOX_JOB_STEPS, FAAS_SANDBOX_JOB_QUEUE, FAAS_SANDBOX_JOB_SECRETS,
// FAAS_SANDBOX_JOB_PIPELINES, FAAS_SANDBOX_JOB_TEMPLATES).
func TestSandboxJobs(t *testing.T) {
	tg := needs(t, tierFull, true)
	t.Parallel()
	j := &sandboxJobsJourney{tg: tg, key: tg.slug("sbxjob")}
	s := newStory(t)
	if !s.step("steps_outputs_cache_miss", j.stepsAndCacheMiss) {
		return
	}
	s.check("cache_hit", j.cacheHit)
	s.check("fifo_queue_and_cancel_waiting", j.fifoQueue)
	s.check("secret_reference", j.secretReference)
	s.check("pipeline", j.pipeline)
	s.check("template", j.template)
	s.check("saved_definition", j.savedDefinition)
}

type sandboxJobsJourney struct {
	tg  *target
	key string // unique per run: cache key, cache directory and group names
}

// sandboxJobView is the part of the job JSON the journey asserts on.
type sandboxJobView struct {
	ID          string                     `json:"id"`
	State       string                     `json:"state"`
	SandboxID   string                     `json:"sandbox_id"`
	Outputs     map[string]json.RawMessage `json:"outputs"`
	OutputError string                     `json:"output_error"`
	Steps       []struct {
		Name string `json:"name"`
	} `json:"steps"`
	Cache []struct {
		Status string `json:"status"`
		Saved  bool   `json:"saved"`
	} `json:"cache"`
	Queue *struct {
		Position int    `json:"position"`
		Reason   string `json:"reason"`
	} `json:"queue"`
	Template        string `json:"template"`
	TemplateBuildID string `json:"template_build_id"`
	Secrets         []struct {
		Env       string `json:"env"`
		Reference string `json:"reference"`
		BindingID string `json:"binding_id"`
		Version   int64  `json:"version"`
	} `json:"secrets"`
}

const sandboxJobWait = 12 * time.Minute

// definition writes a version 1 job definition beside a small source tree
// and returns its path. The steps share the source directory: the first
// writes a marker into the cached directory, the last reads it back and
// writes the structured output.
func (j *sandboxJobsJourney) definition(t *testing.T, body map[string]any) string {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "README.md"), []byte("sandbox jobs journey\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	def := map[string]any{"version": 1, "source": "src", "timeout_seconds": 300}
	for k, v := range body {
		def[k] = v
	}
	raw, err := json.Marshal(def)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "job.json")
	if err := os.WriteFile(path, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// runJob submits a definition and returns the job. With detach it returns
// as soon as the job is admitted; otherwise it waits for the job to end.
func (j *sandboxJobsJourney) runJob(t *testing.T, path string, detach bool) sandboxJobView {
	t.Helper()
	args := []string{"sandbox", "job", "run", "--json", "--file", path}
	if detach {
		args = append(args, "--detach")
	}
	res := j.tg.run(t, sandboxJobWait, args...)
	j.skipUnoffered(t, res)
	var job sandboxJobView
	if err := json.Unmarshal(res.stdout, &job); err != nil || job.ID == "" {
		t.Fatalf("sandbox job run exited %d: %s\n%s", res.exit, res.problem(), tail(string(res.stdout), 800))
	}
	if !detach && res.exit != 0 {
		t.Fatalf("sandbox job %s ended %s (exit %d): %s", job.ID, job.State, res.exit, tail(string(res.stdout), 800))
	}
	// Cancel only what may still be running when the test ends: cancelling
	// a finished job is refused or, worse, would race its archive cleanup.
	if detach {
		id := job.ID
		t.Cleanup(func() {
			if !j.get(t, id).Done() {
				j.tg.run(t, time.Minute, "sandbox", "job", "cancel", id, "--json")
			}
		})
	}
	return job
}

// skipUnoffered skips where this installation or plan does not offer jobs
// or the job option under test.
func (j *sandboxJobsJourney) skipUnoffered(t *testing.T, res cliResult) {
	t.Helper()
	switch code := jobProblemCode(res); {
	case code == "sandbox_unsupported":
		t.Skipf("this sandbox job option is not offered here: %s", res.problem())
	case code == "capacity" && strings.Contains(res.problem(), "jobs"):
		t.Skipf("sandbox jobs are not offered on this plan: %s", res.problem())
	}
}

func (j *sandboxJobsJourney) get(t *testing.T, id string) sandboxJobView {
	t.Helper()
	res := j.tg.run(t, time.Minute, "sandbox", "job", "get", id, "--json")
	var job sandboxJobView
	if res.exit != 0 || json.Unmarshal(res.stdout, &job) != nil {
		t.Fatalf("sandbox job get %s exited %d: %s", id, res.exit, res.problem())
	}
	return job
}

func (j *sandboxJobsJourney) wait(t *testing.T, id string) sandboxJobView {
	t.Helper()
	res := j.tg.run(t, sandboxJobWait, "sandbox", "job", "wait", id, "--json")
	var job sandboxJobView
	if json.Unmarshal(res.stdout, &job) != nil || job.ID == "" {
		t.Fatalf("sandbox job wait %s exited %d: %s", id, res.exit, res.problem())
	}
	return job
}

func (j *sandboxJobsJourney) cachedJob(steps []map[string]any) map[string]any {
	return map[string]any{
		"steps":       steps,
		"cache":       []map[string]any{{"key": j.key, "paths": []string{j.key}}},
		"output_file": j.key + ".json",
	}
}

func (j *sandboxJobsJourney) readStep() map[string]any {
	return map[string]any{"name": "read", "command": []string{"sh", "-ec",
		`cat "$1/marker"; echo '{"read":true}' > "$1.json"`, "journey", j.key}}
}

// The first run fills the cache: a miss that is saved on success.
func (j *sandboxJobsJourney) stepsAndCacheMiss(t *testing.T) {
	path := j.definition(t, j.cachedJob([]map[string]any{
		{"name": "write", "command": []string{"sh", "-ec", `mkdir -p "$1"; echo cache-ok > "$1/marker"`, "journey", j.key}},
		j.readStep(),
	}))
	job := j.runJob(t, path, false)
	if job.State != "succeeded" || len(job.Steps) != 2 {
		t.Fatalf("job %s: state %s, %d steps", job.ID, job.State, len(job.Steps))
	}
	if len(job.Cache) != 1 || job.Cache[0].Status != "miss" || !job.Cache[0].Saved {
		t.Errorf("job %s first cache result %+v, want a saved miss", job.ID, job.Cache)
	}
	if string(job.Outputs["read"]) != "true" || job.OutputError != "" {
		t.Errorf("job %s outputs %s, output error %q", job.ID, job.Outputs, job.OutputError)
	}
}

// The second run only reads: the marker must come from the restored cache,
// in a new sandbox.
func (j *sandboxJobsJourney) cacheHit(t *testing.T) {
	job := j.runJob(t, j.definition(t, j.cachedJob([]map[string]any{j.readStep()})), false)
	if job.State != "succeeded" || len(job.Cache) != 1 || job.Cache[0].Status != "hit" {
		t.Fatalf("job %s: state %s, cache %+v, want a hit", job.ID, job.State, job.Cache)
	}
	if string(job.Outputs["read"]) != "true" {
		t.Errorf("job %s outputs %s", job.ID, job.Outputs)
	}
}

// Three jobs in one FIFO group: the first runs, the second waits at
// position 1 and is released when the first ends, and the third is
// cancelled while it waits.
func (j *sandboxJobsJourney) fifoQueue(t *testing.T) {
	group := map[string]any{"group": j.key + "-fifo", "policy": "queue", "queue_timeout_seconds": 600}
	job := func(name, sleep string) map[string]any {
		return map[string]any{
			"steps":       []map[string]any{{"name": name, "command": []string{"sh", "-ec", "sleep " + sleep}}},
			"concurrency": group,
		}
	}
	first := j.runJob(t, j.definition(t, job("first", "45")), true)
	second := j.runJob(t, j.definition(t, job("second", "1")), true)
	third := j.runJob(t, j.definition(t, job("third", "1")), true)

	if got := j.get(t, second.ID); got.Done() || got.Queue == nil || got.Queue.Position != 1 {
		t.Errorf("second job while the first runs: state %s, queue %+v, want waiting at position 1", got.State, got.Queue)
	}
	res := j.tg.run(t, time.Minute, "sandbox", "job", "cancel", third.ID, "--json")
	var cancelled sandboxJobView
	if res.exit != 0 || json.Unmarshal(res.stdout, &cancelled) != nil || cancelled.State != "cancelled" ||
		cancelled.Queue == nil || cancelled.Queue.Reason != "cancelled" {
		t.Errorf("cancel the waiting job: exit %d, %s", res.exit, tail(string(res.stdout), 500))
	}
	if got := j.wait(t, first.ID); got.State != "succeeded" {
		t.Fatalf("first job ended %s", got.State)
	}
	got := j.wait(t, second.ID)
	if got.State != "succeeded" || got.Queue == nil || got.Queue.Reason != "released" {
		t.Errorf("second job: state %s, queue %+v, want succeeded after release", got.State, got.Queue)
	}
}

// secretReference provisions a sandbox job secret in a non-production
// environment of a project it deploys, runs a job whose command checks the value by
// its digest without printing it, and checks that a key without secrets:read
// cannot bind it and that a revoked secret binds no new job.
func (j *sandboxJobsJourney) secretReference(t *testing.T) {
	scope := j.secretEnvironment(t)
	key := strings.ToUpper(strings.NewReplacer("-", "_").Replace(j.key))
	ref := scope + "/" + key
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		t.Fatal(err)
	}
	value := hex.EncodeToString(raw)
	digest := sha256.Sum256([]byte(value))

	res := j.tg.execStdin(t, value+"\n", time.Minute, "sandbox", "job", "secret", "set", ref, "--from-stdin", "--json")
	j.skipUnoffered(t, res)
	if res.exit != 0 {
		t.Fatalf("sandbox job secret set %s exited %d: %s", ref, res.exit, res.problem())
	}
	revoked := false
	revoke := func() cliResult {
		revoked = true
		return j.tg.run(t, time.Minute, "sandbox", "job", "secret", "revoke", ref, "--json")
	}
	t.Cleanup(func() {
		if !revoked {
			revoke()
		}
	})
	if strings.Contains(string(res.stdout), value) {
		t.Fatalf("sandbox job secret set echoed the value")
	}

	path := j.definition(t, map[string]any{
		"command": []string{"sh", "-ec",
			`test "$(printf %s "$JOURNEY_SECRET" | sha256sum | cut -d' ' -f1)" = "$1"; echo secret-ok`,
			"journey", hex.EncodeToString(digest[:])},
		"secrets": []map[string]string{{"env": "JOURNEY_SECRET", "reference": ref}},
	})
	job := j.runJob(t, path, false)
	if job.State != "succeeded" {
		t.Fatalf("job %s with a secret reference ended %s", job.ID, job.State)
	}
	if len(job.Secrets) != 1 || job.Secrets[0].Reference != ref || job.Secrets[0].BindingID == "" || job.Secrets[0].Version != 1 {
		t.Errorf("job %s secret receipt %+v, want %s at version 1", job.ID, job.Secrets, ref)
	}
	if out := j.tg.run(t, time.Minute, "sandbox", "job", "get", job.ID, "--json"); strings.Contains(string(out.stdout), value) {
		t.Errorf("job %s read shows the secret value", job.ID)
	}

	// Binding a secret needs secrets:read as well as the job route's scope.
	limited := j.tg.scopedKey(t, "sbxjob-nosecret", "sandboxes:write", "sandboxes:read")
	if res := j.tg.runAs(t, limited, sandboxJobWait, "sandbox", "job", "run", "--json", "--file", path); res.exit == 0 ||
		jobProblemCode(res) != "insufficient_scope" {
		t.Errorf("job with a secret under a key without secrets:read: exit %d, code %q, want insufficient_scope: %s", res.exit, jobProblemCode(res), tail(string(res.stderr), 500))
	}

	if res := revoke(); res.exit != 0 {
		t.Fatalf("sandbox job secret revoke %s exited %d: %s", ref, res.exit, res.problem())
	}
	if res := j.tg.run(t, sandboxJobWait, "sandbox", "job", "run", "--json", "--file", path); res.exit == 0 ||
		jobProblemCode(res) != "sandbox_job_secret_unavailable" {
		t.Errorf("job after revoking its secret: exit %d, code %q, want sandbox_job_secret_unavailable: %s", res.exit, jobProblemCode(res), tail(string(res.stderr), 500))
	}
}

// secretEnvironment deploys a one-service project, adds a non-production
// environment and returns PROJECT/ENVIRONMENT. Sandbox job secrets live in a
// project environment, projects come only from deploys, and a parallel journey
// may delete its own project mid-step, so this journey makes one.
func (j *sandboxJobsJourney) secretEnvironment(t *testing.T) string {
	t.Helper()
	const environment = "sbxjob"
	project := j.key + "-proj"
	web := j.tg.app(t, "sbxweb")
	t.Cleanup(func() {
		if j.tg.keep && t.Failed() {
			return
		}
		j.tg.run(t, 2*time.Minute, "environment", "delete", project, environment, "--yes")
		res := j.tg.run(t, 2*time.Minute, "project", "delete", project, "--yes")
		if res.exit != 0 && !strings.Contains(res.problem(), "not_found") {
			t.Logf("warning: cleanup could not delete project %s (%s)", project, res.problem())
		}
	})
	dir := t.TempDir()
	if err := os.CopyFS(filepath.Join(dir, "web"), os.DirFS(probeSource(t, "v1"))); err != nil {
		t.Fatal(err)
	}
	compose := "services:\n  " + web + ":\n    build: ./web\n    ports: [\"8080:8080\"]\n"
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(compose), 0o644); err != nil {
		t.Fatal(err)
	}
	j.tg.deploySlots <- struct{}{}
	defer func() { <-j.tg.deploySlots }()
	res := j.tg.exec(t, j.tg.token, t.TempDir(), deployLimit+5*time.Minute, "deploy", "--project",
		"--project-slug", project, "--path", dir, "--wait", "--timeout", deployLimit.String(), "--yes")
	if res.exit != 0 {
		t.Fatalf("project deploy failed (exit %d): %s\noutput: %s", res.exit, j.tg.redact(res.problem()),
			j.tg.redact(tail(string(res.stdout), 2000)))
	}
	j.tg.ok(t, time.Minute, "environment", "create", project, environment)
	return project + "/" + environment
}

// template publishes a one-layer sandbox template, runs a job in its build
// and checks the job saw the template's file and records the pinned build.
func (j *sandboxJobsJourney) template(t *testing.T) {
	name := j.key + "-tpl"
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "e2b.Dockerfile"),
		[]byte("FROM ubuntu:24.04\nRUN echo template-ok > /opt/journey-marker\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res := j.tg.run(t, 25*time.Minute, "sandbox", "template", "publish", dir, "--name", name, "--wait-timeout", "20m", "--json")
	t.Cleanup(func() {
		if res := j.tg.run(t, time.Minute, "sandbox", "template", "delete", name); res.exit != 0 {
			t.Logf("warning: cleanup could not delete sandbox template %s: %s", name, res.problem())
		}
	})
	if res.exit != 0 || field(object(t, res.stdout), "ready") != true {
		t.Fatalf("sandbox template publish exited %d: %s", res.exit, res.problem())
	}
	job := j.runJob(t, j.definition(t, map[string]any{
		"template":    name,
		"command":     []string{"sh", "-ec", `printf '{"marker":"%s"}' "$(cat /opt/journey-marker)" > out.json`},
		"output_file": "out.json",
	}), false)
	if job.State != "succeeded" || string(job.Outputs["marker"]) != `"template-ok"` {
		t.Fatalf("template job %s: state %s, outputs %s", job.ID, job.State, job.Outputs)
	}
	if job.Template != name || job.TemplateBuildID == "" {
		t.Errorf("template job %s records template %q, build %q", job.ID, job.Template, job.TemplateBuildID)
	}
}

// jobProblemCode is the problem code of a refused sandbox job command. A job
// run prints the source snapshot and recovery key to stderr before the
// problem, so the problem is stderr's last line, not all of it.
func jobProblemCode(res cliResult) string {
	if code := res.problemCode(); code != "" {
		return code
	}
	lines := strings.Split(strings.TrimSpace(string(res.stderr)), "\n")
	var p struct {
		Code string `json:"code"`
	}
	if json.Unmarshal([]byte(lines[len(lines)-1]), &p) != nil {
		return ""
	}
	return p.Code
}

func (v sandboxJobView) Done() bool {
	return v.State == "succeeded" || v.State == "failed" || v.State == "cancelled"
}
