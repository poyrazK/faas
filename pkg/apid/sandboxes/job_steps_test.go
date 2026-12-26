package sandboxes_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

type stepFixture struct {
	*fixture
	jobs        *sandboxJobFixtureStore
	client      *api.Client
	request     api.CreateSandboxJobRequest
	commands    []string
	env         map[string]string // Of the last command.
	timeouts    []int
	dirs        []string
	firstOutput string
	failed      string
	lockfile    string
	output      string
	junit       string
	imports     []string
	inputs      []string
	signal      int
	omitExit    bool
}

func newStepFixture(t *testing.T) *stepFixture {
	t.Helper()
	f := &stepFixture{fixture: newFixture(t), firstOutput: "installed"}
	f.jobs = &sandboxJobFixtureStore{sessions: f.store}
	f.h.Jobs, f.h.JobSteps = f.jobs, true
	f.h.JobAccount = func(context.Context, string) (state.Account, error) { return pro(), nil }
	files, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.h.Files = files
	source := uuid.NewString()
	unpacked := int64(256)
	f.store.snapshots = []agentstore.SandboxSnapshot{{ID: source, AccountID: account, SandboxID: uuid.Nil.String(),
		State: agentstore.SandboxSnapshotReady, StorageKey: agentstore.SandboxSnapshotKey(account, source), Bytes: 128,
		UnpackedBytes: &unpacked, SHA256: strings.Repeat("a", 64), ExpiresAt: f.now.Add(time.Hour)}}
	f.request = api.CreateSandboxJobRequest{SnapshotID: source, TimeoutSeconds: 30, Steps: []api.SandboxJobStep{
		{Name: "install", Command: []string{"install", "dependencies"}, TimeoutSeconds: 5},
		{Name: "test", Command: []string{"test"}},
		{Name: "build", Command: []string{"build"}},
	}}
	f.h.PersistJobWorkspace = func(_ context.Context, id, _, dir, attempt string) (api.PersistSandboxWorkspaceResponse, error) {
		f.dirs = append(f.dirs, dir)
		return api.PersistSandboxWorkspaceResponse{SnapshotID: sandboxproto.JobArchiveSnapshotID(id, attempt), Bytes: 128}, nil
	}
	mux := http.NewServeMux()
	control := func(fn func(http.ResponseWriter, *http.Request, state.Account)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { fn(w, r, pro()) }
	}
	mux.HandleFunc("POST /v1/sandbox-jobs", control(f.h.CreateJob))
	mux.HandleFunc("PUT /v1/sandbox-job-definitions/{name}", control(f.h.PutJobDefinition))
	mux.HandleFunc("DELETE /v1/sandbox-job-definitions/{name}", control(f.h.DeleteJobDefinition))
	mux.HandleFunc("PUT /v1/sandbox-job-definitions/{name}/draft", control(f.h.PutJobDefinitionDraft))
	for _, method := range []string{"GET", "PUT", "DELETE"} {
		mux.HandleFunc(method+" /v1/sandbox-job-definitions/{name}/protection", control(f.h.JobDefinitionProtection))
		mux.HandleFunc(method+" /v1/sandbox-job-definitions/{name}/trigger", control(f.h.JobTrigger))
	}
	mux.HandleFunc("POST /v1/sandbox-job-definitions/{name}/preview-promotion", control(f.h.PreviewJobDefinitionPromotion))
	mux.HandleFunc("POST /v1/sandbox-job-definitions/{name}/promote", control(f.h.PromoteJobDefinition))
	mux.HandleFunc("POST /v1/sandbox-job-definitions/{name}/rollback", control(f.h.RollbackJobDefinition))
	mux.HandleFunc("GET /v1/sandbox-job-definitions", control(f.h.ListJobDefinitions))
	mux.HandleFunc("GET /v1/sandbox-job-definitions/{name}", control(f.h.GetJobDefinition))
	mux.HandleFunc("GET /v1/sandbox-job-definitions/{name}/history", control(f.h.JobDefinitionHistory))
	mux.HandleFunc("GET /v1/sandbox-job-definitions/{name}/reliability", control(f.h.JobReliability))
	mux.HandleFunc("GET /v1/sandbox-job-definitions/{name}/compare", control(f.h.CompareJobRevisions))
	mux.HandleFunc("POST /v1/sandbox-job-definitions/{name}/evaluate-gate", control(f.h.EvaluateJobDefinitionGate))
	mux.HandleFunc("POST /v1/sandbox-job-definitions/{name}/simulate-test-gate", control(f.h.SimulateJobTestGate))
	mux.HandleFunc("POST /v1/sandbox-job-definitions/{name}/simulate-retries", control(f.h.SimulateJobRetries))
	mux.HandleFunc("POST /v1/sandbox-job-definitions/{name}/simulate-timeouts", control(f.h.SimulateJobTimeouts))
	mux.HandleFunc("POST /v1/sandbox-job-definitions/{name}/check", control(f.h.CheckJobDefinition))
	mux.HandleFunc("POST /v1/sandbox-job-definitions/{name}/run", control(f.h.RunJobDefinition))
	mux.HandleFunc("POST /v1/sandbox-jobs/check", control(f.h.CheckJob))
	mux.HandleFunc("POST /v1/sandbox-pipelines/check", func(w http.ResponseWriter, r *http.Request) {
		acct := pro()
		acct.Status = state.AccountActive
		f.h.CheckPipeline(w, r, acct)
	})
	mux.HandleFunc("GET /v1/sandbox-jobs/{id}", control(f.h.GetJob))
	mux.HandleFunc("GET /v1/sandbox-jobs/{id}/insights", control(f.h.JobInsights))
	mux.HandleFunc("GET /v1/sandbox-pipelines/{id}/insights", control(f.h.PipelineInsights))
	mux.HandleFunc("GET /v1/sandbox-pipelines/{id}/compare", control(f.h.ComparePipelines))
	mux.HandleFunc("POST /v1/sandbox-pipelines/{id}/simulate-gate", control(f.h.SimulatePipelineGate))
	mux.HandleFunc("GET /v1/sandbox-storage/insights", control(f.h.StorageInsights))
	mux.HandleFunc("POST /v1/sandbox-storage/cleanup-preview", control(f.h.StorageInsights))
	mux.HandleFunc("PUT /v1/sandbox-storage/cache-policy", control(f.h.CachePolicy))
	mux.HandleFunc("DELETE /v1/sandbox-storage/cache-policy", control(f.h.CachePolicy))
	mux.HandleFunc("/v1/sandbox-pipelines/apps/{id}/daily-usage", control(f.h.PipelineDailyUsage))
	mux.HandleFunc("GET /v1/sandbox-jobs/{id}/logs", control(f.h.JobLogs))
	mux.HandleFunc("POST /v1/sandbox-jobs/{id}/rerun", control(f.h.RerunJob))
	mux.HandleFunc("POST /v1/sandbox-jobs/{id}/cancel", control(f.h.CancelJob))
	mux.HandleFunc("PUT /v1/sandboxes/{id}/files", func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil || r.URL.Query().Get("path") != "/workspace/.gregale-inputs.json" || len(f.commands) > 0 {
			t.Errorf("invalid workflow input write %v", err)
		}
		f.inputs = append(f.inputs, string(data))
		_, _ = io.WriteString(w, "{}")
	})
	mux.HandleFunc("GET /v1/sandboxes/{id}/files", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("path") == "/workspace/reports/junit.xml" && f.junit != "" {
			_, _ = io.WriteString(w, f.junit)
			return
		}
		if r.URL.Query().Get("path") == "/workspace/result.json" && f.output != "" {
			_, _ = io.WriteString(w, f.output)
			return
		}
		if r.URL.Query().Get("path") != "/workspace/go.sum" || f.lockfile == "" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, f.lockfile)
	})
	mux.HandleFunc("POST /v1/sandboxes/{id}/files:mkdir", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Path    string
			Parents bool
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Path != "/workspace/.cache" || !body.Parents {
			t.Errorf("cache parent %+v %v", body, err)
		}
		_, _ = io.WriteString(w, "{}")
	})
	mux.HandleFunc("POST /v1/sandboxes/{id}/workspace:import", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || string(body) != "archive" || len(f.commands) > 0 {
			t.Errorf("unexpected cache import %q %v", body, err)
		}
		f.imports = append(f.imports, r.URL.Query().Get("path"))
		_, _ = io.WriteString(w, "{}")
	})
	mux.HandleFunc("POST /v1/sandboxes/{id}/exec", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Cmd       []string          `json:"cmd"`
			Workdir   string            `json:"workdir"`
			TimeoutMS int               `json:"timeout_ms"`
			Env       map[string]string `json:"env"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Cmd) == 0 || req.Workdir != "/workspace" || r.PathValue("id") != f.jobs.job.SandboxID {
			t.Errorf("dispatch %+v %v", req, err)
			http.Error(w, "bad dispatch", 400)
			return
		}
		receipts := f.jobs.job.Progress.Steps
		if f.jobs.job.State != api.SandboxJobStarting || len(receipts) == 0 || receipts[len(receipts)-1].State != api.SandboxJobStarting || receipts[len(receipts)-1].Attempts < 1 {
			t.Errorf("missing durable dispatch checkpoint for %v", req.Cmd)
		}
		f.commands, f.env = append(f.commands, req.Cmd[0]), req.Env
		f.timeouts = append(f.timeouts, req.TimeoutMS)
		_ = json.NewEncoder(w).Encode(sandboxproto.ExecResult{Handle: fmt.Sprintf("c%016d", len(f.commands))})
	})
	mux.HandleFunc("GET /v1/sandboxes/{id}/exec/{handle}", func(w http.ResponseWriter, r *http.Request) {
		handle := r.PathValue("handle")
		idx, err := strconv.Atoi(handle[1:])
		if err != nil || idx < 1 || idx > len(f.commands) {
			t.Errorf("handle %s", handle)
			return
		}
		name := f.commands[idx-1]
		output := name + " done"
		if idx == 1 {
			output = f.firstOutput
		}
		offset, _ := strconv.Atoi(r.URL.Query().Get("stdout_offset"))
		if offset > len(output) || offset == 0 && r.URL.Query().Get("stderr_offset") != "0" {
			t.Errorf("offsets leaked into %s: %v", name, r.URL.Query())
			return
		}
		end := min(len(output), offset+api.SandboxMCPStreamMaxBytes)
		var stderr string
		if offset == 0 {
			stderr = name + " warning"
		}
		exit := 0
		if name == f.failed {
			exit = 7
		}
		exitCode := &exit
		if f.omitExit {
			exitCode = nil
		}
		_ = json.NewEncoder(w).Encode(sandboxproto.ExecOutput{
			Command: sandboxproto.Command{Handle: handle, ExitCode: exitCode, Signal: f.signal},
			Stdout:  []byte(output[offset:end]), Stderr: []byte(stderr), StdoutOffset: int64(end), StderrOffset: int64(len(name + " warning")),
		})
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	f.client = api.NewClient(server.URL, "fixture").SetCompletionCache(nil)
	f.h.JobClient = f.client
	return f
}

func (f *stepFixture) submit(t *testing.T) api.SandboxJob {
	t.Helper()
	job, err := f.client.CreateSandboxJob(t.Context(), "key", f.request)
	if err != nil || len(f.store.sessions) != 1 || len(job.Steps) != len(f.request.Steps) || job.Steps[0].State != "pending" {
		t.Fatalf("submit: %+v %v", job, err)
	}
	f.store.sessions[0].State = agentstore.SandboxReady
	return job
}

func (f *stepFixture) tick(t *testing.T) {
	t.Helper()
	f.now = f.now.Add(time.Second)
	if err := f.h.ProcessJob(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Every worker pass must survive a fresh read of the JSONB checkpoint.
	b, err := json.Marshal(f.jobs.job.Progress)
	if err != nil {
		t.Fatal(err)
	}
	f.jobs.job.Progress = agentstore.SandboxJobProgress{}
	if err := json.Unmarshal(b, &f.jobs.job.Progress); err != nil {
		t.Fatal(err)
	}
}

func (f *stepFixture) finish(t *testing.T) api.SandboxJob {
	t.Helper()
	for range 25 {
		if f.store.sessions[0].CloseRequestedAt != nil {
			f.store.sessions[0].State = agentstore.SandboxClosed
		}
		f.tick(t)
		if f.jobs.job.View().Done() {
			job, err := f.client.GetSandboxJob(t.Context(), f.jobs.job.ID)
			if err != nil || f.store.sessions[0].State != agentstore.SandboxClosed {
				t.Fatalf("cleanup %v %v", job, err)
			}
			return job
		}
	}
	t.Fatalf("job stuck in %s", f.jobs.job.State)
	return api.SandboxJob{}
}

func TestSandboxJobConditionalStepsAndRetries(t *testing.T) {
	for _, mode := range []string{"success", "recovered", "exhausted", "signal", "budget"} {
		t.Run(mode, func(t *testing.T) {
			f := newStepFixture(t)
			f.request.Steps = []api.SandboxJobStep{
				{Name: "skip", Command: []string{"skip"}, If: "failure"},
				{Name: "test", Command: []string{"test"}, Retries: 1},
				{Name: "build", Command: []string{"build"}},
				{Name: "inspect", Command: []string{"inspect"}, If: "failure"},
				{Name: "cleanup", Command: []string{"cleanup"}, If: "always"},
			}
			if mode != "success" {
				f.failed = "test"
			}
			if mode == "signal" {
				f.signal = 9
			}
			job := f.submit(t)
			for range 3 {
				f.tick(t)
			}
			f.signal = 0
			if mode == "recovered" || mode == "budget" {
				logs, err := f.client.ReadSandboxJobStepLogs(t.Context(), job.ID, "test", 0, 0)
				if err != nil || logs.Done {
					t.Fatalf("pending retry %+v %v", logs, err)
				}
				f.failed = ""
			}
			if mode == "budget" {
				f.now = f.now.Add(time.Minute)
			}
			done := f.finish(t)
			want := []string{"test", "build", "cleanup"}
			switch mode {
			case "recovered":
				want = []string{"test", "test", "build", "cleanup"}
			case "exhausted":
				want = []string{"test", "test", "inspect", "cleanup"}
			case "signal":
				want = []string{"test", "inspect", "cleanup"}
			case "budget":
				want = []string{"test"}
			}
			if !slices.Equal(f.commands, want) || done.Steps[0].State != "skipped" || len(f.store.sessions) != 1 {
				t.Fatalf("commands %v job %+v", f.commands, done)
			}
			if (mode == "recovered" || mode == "success") != (done.State == "succeeded") {
				t.Fatalf("outcome %+v", done)
			}
			if mode == "exhausted" && (done.ExitCode == nil || *done.ExitCode != 7 || done.Steps[1].Attempts != 2 || done.Steps[4].State != "succeeded") {
				t.Fatalf("cleanup masked failure %+v", done)
			}
			if mode == "signal" && done.Signal != 9 {
				t.Fatalf("lost signal %+v", done)
			}
			if mode == "recovered" {
				logs, err := f.client.ReadSandboxJobStepLogs(t.Context(), job.ID, "test", 0, 0)
				if err != nil || !logs.Done || string(logs.Stdout) != "installedtest done" {
					t.Fatalf("retry logs %+v %v", logs, err)
				}
			}
		})
	}
}

type cacheFixture struct {
	*sandboxJobFixtureStore
	key, id string
}

func (s *cacheFixture) LookupSandboxJobCache(_ context.Context, _ string, key string) (string, error) {
	s.key = key
	if s.id == "" {
		return "", agentstore.ErrNotFound
	}
	return s.id, nil
}

func TestSandboxJobCacheInvalidatesLockfile(t *testing.T) {
	f := newStepFixture(t)
	f.request.Cache = []api.SandboxJobCache{{Key: "go-${hashFiles(go.sum)}", Paths: []string{"deps"}}}
	cache := &cacheFixture{sandboxJobFixtureStore: f.jobs}
	f.h.Jobs = cache
	f.submit(t)
	f.tick(t)
	var first string
	for i, value := range []string{"version1", "version1", "version2"} {
		f.jobs.job.Progress.Cache = nil
		f.lockfile = value
		f.tick(t)
		if cache.key == "" || i == 1 && cache.key != first || i == 2 && cache.key == first {
			t.Fatalf("lockfile %q digest %s, first %s", value, cache.key, first)
		}
		if i == 0 {
			first = cache.key
		}
	}
}

func TestSandboxJobCacheLifecycle(t *testing.T) {
	for _, mode := range []string{"hit", "miss", "failed", "missing lock", "corrupt", "save error"} {
		t.Run(mode, func(t *testing.T) {
			f := newStepFixture(t)
			f.lockfile = "module-version"
			f.request.Cache = []api.SandboxJobCache{{Key: "go-${hashFiles(go.sum)}", Paths: []string{"deps"}}}
			f.request.Artifacts = []string{"dist"}
			cache := &cacheFixture{sandboxJobFixtureStore: f.jobs}
			f.h.Jobs = cache
			if mode == "missing lock" {
				f.lockfile = ""
			}
			if mode == "failed" {
				f.failed = "test"
			}
			if mode == "hit" || mode == "corrupt" {
				f.request.Cache[0].Paths = []string{".cache/deps"}
				cache.id = uuid.NewString()
				snap := agentstore.SandboxSnapshot{ID: cache.id, AccountID: account, SandboxID: uuid.NewString(), State: agentstore.SandboxSnapshotReady, StorageKey: agentstore.SandboxSnapshotKey(account, cache.id), Bytes: 7, SHA256: fmt.Sprintf("%x", sha256.Sum256([]byte("archive"))), ExpiresAt: f.now.Add(time.Hour)}
				if mode == "corrupt" {
					snap.SHA256 = strings.Repeat("f", 64)
				}
				f.store.snapshots = append(f.store.snapshots, snap)
				if err := f.h.Files.Put(t.Context(), snap.StorageKey, strings.NewReader("archive")); err != nil {
					t.Fatal(err)
				}
			}
			save := f.h.PersistJobWorkspace
			f.h.PersistJobWorkspace = func(ctx context.Context, id, token, dir, attempt string) (api.PersistSandboxWorkspaceResponse, error) {
				if dir == "/workspace/deps" && mode == "save error" {
					return api.PersistSandboxWorkspaceResponse{}, fmt.Errorf("storage unavailable")
				}
				return save(ctx, id, token, dir, attempt)
			}
			f.submit(t)
			done := f.finish(t)
			if (mode == "failed") != (done.State == "failed") || len(done.Cache) != 1 || len(done.Artifacts) != 1 || done.Artifacts[0].Path != "dist" {
				t.Fatalf("cache changed result %+v", done)
			}
			status := "miss"
			if mode == "hit" {
				status = "hit"
			}
			if mode == "missing lock" || mode == "corrupt" {
				status = "unavailable"
			}
			if done.Cache[0].Status != status || (mode == "hit") != (len(f.imports) == 1) || (mode == "miss") != (len(f.dirs) == 2) || (mode == "missing lock") != (cache.key == "") {
				t.Fatalf("cache %+v key %q imported %v saved %v", done.Cache, cache.key, f.imports, f.dirs)
			}
			if mode == "hit" && f.imports[0] != "/workspace/.cache/deps" {
				t.Fatalf("nested import %v", f.imports)
			}
			if mode == "miss" && (f.dirs[1] != "/workspace/deps" || f.jobs.job.Progress.Cache[0].SnapshotID == "") {
				t.Fatalf("save %+v", f.jobs.job.Progress.Cache)
			}
		})
	}
}

func TestSandboxJobStepsShareSessionAndBudget(t *testing.T) {
	f := newStepFixture(t)
	f.request.Artifacts = []string{"dist", "coverage"}
	ctx := t.Context()
	check, err := f.client.CheckSandboxJob(ctx, api.SandboxJobCheckRequest{CreateSandboxJobRequest: f.request})
	if err != nil || len(check.Steps) != 3 || len(f.store.sessions) != 0 {
		t.Fatalf("check %+v %v", check, err)
	}
	job := f.submit(t)
	f.tick(t)
	f.tick(t)
	f.tick(t)
	logs, err := f.client.ReadSandboxJobStepLogs(ctx, job.ID, "install", 2, 0)
	if err != nil || !logs.Done || string(logs.Stdout) != "stalled" || string(logs.Stderr) != "install warning" {
		t.Fatalf("first step logs %+v %v", logs, err)
	}
	same, err := f.client.CreateSandboxJob(ctx, "key", f.request)
	if err != nil || same.ID != job.ID || same.Steps[0].State != "succeeded" || same.Steps[1].State != "pending" || same.ExitCode != nil {
		t.Fatalf("replay %+v %v", same, err)
	}
	changed := f.request
	changed.Steps = slices.Clone(changed.Steps)
	changed.Steps[1].Command = []string{"different"}
	if _, err := f.client.CreateSandboxJob(ctx, "key", changed); err == nil {
		t.Fatal("accepted changed steps with same key")
	}
	done := f.finish(t)
	if done.State != "succeeded" || len(f.store.sessions) != 1 || !slices.Equal(f.commands, []string{"install", "test", "build"}) ||
		!slices.Equal(f.timeouts, []int{5000, 28000, 26000}) || !slices.Equal(f.dirs, []string{"/workspace/dist", "/workspace/coverage"}) ||
		len(done.Artifacts) != 2 || done.Archive == nil || done.Artifacts[0].Archive.SnapshotID != done.Archive.SnapshotID || done.Artifacts[1].Archive.SnapshotID == done.Archive.SnapshotID {
		t.Fatalf("job %+v commands %v timeouts %v paths %v", done, f.commands, f.timeouts, f.dirs)
	}
	for _, s := range done.Steps {
		if s.State != "succeeded" || s.DurationMS != 1000 || s.ExitCode == nil || *s.ExitCode != 0 || s.StartedAt == nil || s.FinishedAt == nil {
			t.Fatalf("receipt %+v", s)
		}
	}
	logs, err = f.client.ReadSandboxJobLogs(ctx, job.ID, 0, 0)
	if err != nil || !logs.Done || string(logs.Stdout) != "installedtest donebuild done" {
		t.Fatalf("aggregate logs %+v %v", logs, err)
	}
	if _, err = f.client.ReadSandboxJobStepLogs(ctx, job.ID, "missing", 0, 0); err == nil {
		t.Fatal("accepted unknown step")
	}
	rerun, err := f.client.RerunSandboxJob(ctx, job.ID, "rerun")
	if err != nil || len(rerun.Steps) != 3 || rerun.Steps[0].State != "pending" || len(f.jobs.job.Request.Artifacts) != 2 {
		t.Fatalf("rerun %+v %v", rerun, err)
	}
}

func TestSandboxJobCleanupPreservesSkippedDiagnostics(t *testing.T) {
	f := newStepFixture(t)
	f.request.Steps[2].If = api.SandboxJobIfFailure
	f.submit(t)
	done := f.finish(t)
	last := done.Steps[2]
	if done.State != api.SandboxJobSucceeded || last.State != api.SandboxJobStepSkipped ||
		last.StartedAt != nil || last.FinishedAt != nil || last.ExitCode != nil || last.Attempts != 0 {
		t.Fatalf("skipped diagnostics recorded as executed: %+v", last)
	}
}

func TestSandboxJobStepsStopAndSaveWorkspace(t *testing.T) {
	f := newStepFixture(t)
	f.failed = "test"
	f.firstOutput = strings.Repeat("x", api.SandboxTaskOutputMaxBytes)
	f.request.Artifacts = []string{"dist"}
	f.request.OnFailure = api.SandboxJobSaveWorkspace
	f.submit(t)
	done := f.finish(t)
	if done.State != "failed" || done.ExitCode == nil || *done.ExitCode != 7 || done.Steps[1].State != "failed" || done.Steps[2].State != "skipped" ||
		len(f.commands) != 2 || !done.LogsTruncated || !done.Steps[0].LogsTruncated || !slices.Equal(f.dirs, []string{"/workspace"}) ||
		len(done.Artifacts) != 1 || done.Artifacts[0].Path != "." || done.Outcome.Category != api.SandboxJobOutcomeCommand {
		t.Fatalf("job %+v dirs %v", done, f.dirs)
	}
	logs, err := f.client.ReadSandboxJobStepLogs(t.Context(), done.ID, "test", 0, 0)
	if err != nil || !logs.Done || logs.Truncated || string(logs.Stdout) != "test done" || string(logs.Stderr) != "test warning" {
		t.Fatalf("failure logs %+v %v", logs, err)
	}
}

func TestSandboxJobStepsBetweenDispatches(t *testing.T) {
	for _, reason := range []string{"cancel", "timeout", "vm_lost", "uncertain"} {
		t.Run(reason, func(t *testing.T) {
			f := newStepFixture(t)
			job := f.submit(t)
			for range 3 {
				f.tick(t)
			}
			switch reason {
			case "cancel":
				if _, err := f.client.CancelSandboxJob(t.Context(), job.ID); err != nil {
					t.Fatal(err)
				}
			case "timeout":
				f.now = f.now.Add(31 * time.Second)
			case "vm_lost":
				f.store.sessions[0].State = agentstore.SandboxFailed
				f.store.sessions[0].OutcomeCode = "vm_lost"
			case "uncertain":
				f.jobs.job.State = api.SandboxJobStarting
				f.jobs.job.Progress.Steps = append(f.jobs.job.Progress.Steps, api.SandboxJobStepResult{Name: "test", State: api.SandboxJobStarting, StartedAt: &f.now})
			}
			if reason == "vm_lost" {
				f.tick(t)
				f.store.sessions[0].State = agentstore.SandboxClosed
			}
			done := f.finish(t)
			if len(f.commands) != 1 || done.Outcome == nil || done.Outcome.RetryDisposition != api.SandboxJobRetryReviewRequired || done.Steps[0].State != "succeeded" || done.Steps[2].State != "skipped" {
				t.Fatalf("after %s: %+v starts %v", reason, done, f.commands)
			}
			if reason == "cancel" && done.State != "cancelled" || reason == "timeout" && (done.Failure == nil || done.Failure.Code != api.SandboxJobFailureTimeBudget) ||
				reason == "uncertain" && done.Steps[1].State != "failed" {
				t.Fatalf("unexpected result %+v", done)
			}
		})
	}
}

func TestSandboxJobStepsAdmission(t *testing.T) {
	f := newStepFixture(t)
	for _, disabled := range []bool{true, false} {
		f.h.JobSteps = !disabled
		if !disabled {
			f.request.TimeoutSeconds = 0
			f.request.Steps[0].TimeoutSeconds = api.SandboxExecTimeoutMaxSec[pro().Plan.PlanIndex()] + 1
		}
		_, checkErr := f.client.CheckSandboxJob(t.Context(), api.SandboxJobCheckRequest{CreateSandboxJobRequest: f.request})
		_, createErr := f.client.CreateSandboxJob(t.Context(), "k", f.request)
		if checkErr == nil || createErr == nil || len(f.store.sessions) != 0 {
			t.Fatalf("check=%v create=%v", checkErr, createErr)
		}
	}
}

func TestSandboxJobStepsRecoverSecondArchive(t *testing.T) {
	f := newStepFixture(t)
	f.request.Artifacts = []string{"dist", "coverage"}
	f.request.Steps = f.request.Steps[:1]
	f.submit(t)
	for range 4 {
		f.tick(t)
	}
	if f.jobs.job.State != api.SandboxJobArchiving || len(f.jobs.job.Progress.Artifacts) != 1 {
		t.Fatalf("first archive %+v", f.jobs.job.Progress)
	}
	// A different worker must reconcile the second save without issuing
	// either archive request again or confusing it with the first receipt.
	second := uuid.NewString()
	f.jobs.job.State = api.SandboxJobSavingArchive
	f.jobs.job.Progress.ArchiveAttemptSnapshotID = second
	f.store.snapshots = append(f.store.snapshots, agentstore.SandboxSnapshot{
		ID: second, AccountID: account, SandboxID: f.jobs.job.SandboxID, State: agentstore.SandboxSnapshotReady,
		StorageKey: agentstore.SandboxSnapshotKey(account, second), Bytes: 120, SHA256: strings.Repeat("b", 64), ExpiresAt: f.now.Add(time.Hour),
	})
	done := f.finish(t)
	if done.State != "succeeded" || len(done.Artifacts) != 2 || done.Artifacts[1].Path != "coverage" || done.Artifacts[1].Archive.SnapshotID != second || len(f.dirs) != 1 {
		t.Fatalf("recovery %+v saves %v", done, f.dirs)
	}
}

func TestSandboxJobStepsCancelRunningCommand(t *testing.T) {
	f := newStepFixture(t)
	f.request.OnFailure = api.SandboxJobSaveWorkspace
	job := f.submit(t)
	f.tick(t)
	f.tick(t)
	if _, err := f.client.CancelSandboxJob(t.Context(), job.ID); err != nil {
		t.Fatal(err)
	}
	done := f.finish(t)
	if done.State != "cancelled" || done.Steps[0].State != "cancelled" || done.Steps[1].State != "skipped" || len(f.dirs) != 0 || len(f.commands) != 1 {
		t.Fatalf("cancelled %+v saves %v", done, f.dirs)
	}
}
