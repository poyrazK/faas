package sandboxes_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

const jobID = "00000000-0000-4000-8000-000000000eec"

type sandboxJobFixtureStore struct {
	mu        sync.Mutex
	lastDelay time.Duration
	sessions  *fakeStore
	key       string
	job       agentstore.SandboxJob
	history   []sandboxJobFixtureEntry
}

type sandboxJobFixtureEntry struct {
	key string
	job agentstore.SandboxJob
}

func (s *sandboxJobFixtureStore) SandboxJobByKey(_ context.Context, account, key string) (agentstore.SandboxJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.jobByKey(account, key)
}

func (s *sandboxJobFixtureStore) jobByKey(account, key string) (agentstore.SandboxJob, error) {
	if key != "" && s.key == key && s.job.AccountID == account {
		return s.job, nil
	}
	for _, entry := range s.history {
		if entry.key == key && entry.job.AccountID == account {
			return entry.job, nil
		}
	}
	return agentstore.SandboxJob{}, agentstore.ErrNotFound
}

func (s *sandboxJobFixtureStore) CreateSandboxJob(ctx context.Context, a agentstore.SandboxAdmission, key string, req agentstore.SandboxJobInput, expiry time.Time) (agentstore.SandboxJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if job, err := s.jobByKey(a.AccountID, key); err == nil {
		if !job.SameRequest(req) {
			return agentstore.SandboxJob{}, agentstore.ErrSandboxJobKeyReused
		}
		return job, nil
	}
	sb, err := s.sessions.CreateSandbox(ctx, a)
	if err != nil {
		return agentstore.SandboxJob{}, err
	}
	if s.job.ID != "" {
		s.history = append(s.history, sandboxJobFixtureEntry{key: s.key, job: s.job})
	}
	s.key = key
	s.job = agentstore.SandboxJob{ID: uuid.NewString(), AccountID: a.AccountID, SandboxID: sb.ID, State: api.SandboxJobQueued,
		Request: req, CreatedAt: s.sessions.now(), UpdatedAt: s.sessions.now(), ExpiresAt: expiry}
	return s.job, nil
}

func (s *sandboxJobFixtureStore) SandboxJob(_ context.Context, account, id string) (agentstore.SandboxJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id == s.job.ID && s.job.AccountID == account {
		return s.job, nil
	}
	for _, entry := range s.history {
		if entry.job.ID == id && entry.job.AccountID == account {
			return entry.job, nil
		}
	}
	return agentstore.SandboxJob{}, agentstore.ErrNotFound
}

func (s *sandboxJobFixtureStore) CancelSandboxJob(_ context.Context, account, id string) (agentstore.SandboxJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if id != s.job.ID || s.job.AccountID != account {
		return agentstore.SandboxJob{}, agentstore.ErrNotFound
	}
	if !s.job.View().Done() && s.job.State != api.SandboxJobClosing {
		s.job.CancelRequested = true
	}
	return s.job, nil
}

func (s *sandboxJobFixtureStore) ClaimSandboxJob(context.Context) (agentstore.SandboxJob, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job.ID == "" || s.job.Lease != "" || s.job.View().Done() {
		return agentstore.SandboxJob{}, agentstore.ErrNotFound
	}
	s.job.Lease = "worker-token"
	return s.job, nil
}

func (s *sandboxJobFixtureStore) ClaimSandboxJobWithoutArchiving(ctx context.Context) (agentstore.SandboxJob, error) {
	return s.ClaimSandboxJob(ctx)
}

func (s *sandboxJobFixtureStore) RenewSandboxJobLease(_ context.Context, id, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job.ID != id || s.job.Lease != token || s.job.State != api.SandboxJobSavingArchive || s.job.CancelRequested {
		return agentstore.ErrSandboxJobLeaseLost
	}
	return nil
}

func (s *sandboxJobFixtureStore) SaveSandboxJob(_ context.Context, job agentstore.SandboxJob, delay time.Duration, release bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if job.Lease != s.job.Lease || job.CancelRequested != s.job.CancelRequested {
		return agentstore.ErrSandboxJobLeaseLost
	}
	if release {
		s.lastDelay = delay
		job.Lease = ""
	}
	s.job = job
	return nil
}

func (s *sandboxJobFixtureStore) ReleaseSandboxJob(_ context.Context, id, lease, _ string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.job.ID != id || s.job.Lease != lease {
		return agentstore.ErrSandboxJobLeaseLost
	}
	s.job.Lease = ""
	return nil
}

func (s *sandboxJobFixtureStore) ListSandboxJobs(context.Context, string, api.SandboxJobListParams) (api.SandboxJobList, error) {
	return api.SandboxJobList{}, errors.New("history is tested against Postgres")
}

func (s *sandboxJobFixtureStore) PruneSandboxJobs(context.Context) error { return nil }

func TestSandboxJobReconnectsDownloadsAndRerunsPinnedCommit(t *testing.T) {
	f := newFixture(t)
	jobs := &sandboxJobFixtureStore{sessions: f.store}
	f.h.Jobs = jobs
	workerAccount := pro()
	f.h.JobAccount = func(_ context.Context, id string) (state.Account, error) {
		if id != account {
			t.Fatalf("unexpected job account %q", id)
		}
		return workerAccount, nil
	}
	local, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.h.Files = local
	const repoRoot = "octocat-private-0123456"
	archive := checkoutTarball(t, repoRoot+"/README.md")
	workspace := t.TempDir()
	mainCommit := checkoutSHA
	var fetchedRefs []string
	f.h.OpenCheckout = func(_ context.Context, _ state.Account, req api.SandboxCheckoutRequest, _ int64) (sandboxes.CheckoutArchive, *api.Problem) {
		fetchedRefs = append(fetchedRefs, req.Ref)
		commit := req.Ref
		if commit == "main" {
			commit = mainCommit
		}
		src := checkoutSource(archive)
		src.Ref = req.Ref
		src.Receipt = func() (string, bool) { return commit, false }
		return src, nil
	}
	f.h.PublishCheckout = func(_ context.Context, _, _, dir string, body io.Reader) error {
		target := filepath.Join(workspace, dir)
		if err := os.Mkdir(target, 0o755); err != nil {
			return err
		}
		root, err := os.OpenRoot(target)
		if err != nil {
			return err
		}
		defer root.Close()
		return workspacearchive.Extract(body, root, 1<<20, 10)
	}
	const junit = `<testsuite tests="1" failures="1"><testcase name="fixture"><failure>intentional</failure></testcase></testsuite>`
	request := api.CreateSandboxJobRequest{
		WorkflowRunID:          uuid.NewString(),
		SandboxCheckoutRequest: api.SandboxCheckoutRequest{Repository: "octocat/private", Ref: "main"},
		Command:                []string{"sh", "-c", "mkdir -p test-results/reports && printf '%s\\n' '" + junit + "' > test-results/reports/junit.xml && echo covered > test-results/reports/coverage.txt && echo ran && exit 7"},
		Artifact:               "test-results",
	}
	var starts atomic.Int32
	var commandMu sync.Mutex
	var commandResult sandboxproto.ExecOutput
	mux := http.NewServeMux()
	control := func(handler func(http.ResponseWriter, *http.Request, state.Account)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { handler(w, r, pro()) }
	}
	mux.HandleFunc("POST /v1/sandbox-jobs", control(f.h.CreateJob))
	mux.HandleFunc("GET /v1/sandbox-jobs/{id}", control(f.h.GetJob))
	mux.HandleFunc("POST /v1/sandbox-jobs/{id}/rerun", control(f.h.RerunJob))
	mux.HandleFunc("GET /v1/sandbox-jobs/{id}/logs", control(f.h.JobLogs))
	mux.HandleFunc("POST /v1/sandbox-snapshots/{id}/archive-link", control(f.h.CreateArchiveLink))
	mux.HandleFunc("GET /v1/sandbox-snapshots/{id}/archive", f.h.DownloadArchive)
	sessionRoute := func(handler http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			claims, err := f.signer.Verify(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), f.now)
			if err != nil || claims.SandboxID != r.PathValue("id") || claims.AccountID != account {
				t.Errorf("sandbox data authorization = %+v, %v", claims, err)
				http.Error(w, "invalid session token", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			handler(w, r)
		}
	}
	mux.HandleFunc("POST /v1/sandboxes/{id}/exec", sessionRoute(func(w http.ResponseWriter, r *http.Request) {
		starts.Add(1)
		var body struct {
			Cmd        []string `json:"cmd"`
			Workdir    string   `json:"workdir"`
			Background bool     `json:"background"`
			TimeoutMS  int      `json:"timeout_ms"`
		}
		err := json.NewDecoder(r.Body).Decode(&body)
		dir, ok := sandboxproto.WorkspacePath("/workspace", body.Workdir)
		if err != nil || !ok || !body.Background || !reflect.DeepEqual(body.Cmd, request.Command) || filepath.Base(dir) != repoRoot ||
			body.TimeoutMS != api.SandboxExecTimeoutMaxSec[api.PlanPro.PlanIndex()]*1000 {
			t.Errorf("unexpected command %+v, %v", body, err)
			http.Error(w, "unexpected command", http.StatusBadRequest)
			return
		}
		cmd := exec.CommandContext(r.Context(), body.Cmd[0], body.Cmd[1:]...)
		cmd.Dir = filepath.Join(workspace, dir)
		var stdout, stderr bytes.Buffer
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err == nil || !errors.As(err, new(*exec.ExitError)) || cmd.ProcessState.ExitCode() != 7 {
			t.Errorf("fixture command: %v", err)
			http.Error(w, "unexpected command outcome", http.StatusBadRequest)
			return
		}
		commandMu.Lock()
		defer commandMu.Unlock()
		exitCode := 7
		commandResult = sandboxproto.ExecOutput{Command: sandboxproto.Command{Handle: "c0000000000000001", ExitCode: &exitCode},
			Stdout: stdout.Bytes(), Stderr: stderr.Bytes(), StdoutOffset: int64(stdout.Len()), StderrOffset: int64(stderr.Len())}
		_ = json.NewEncoder(w).Encode(sandboxproto.ExecResult{Handle: commandResult.Handle})
	}))
	mux.HandleFunc("GET /v1/sandboxes/{id}/exec/{handle}", sessionRoute(func(w http.ResponseWriter, r *http.Request) {
		commandMu.Lock()
		defer commandMu.Unlock()
		if r.PathValue("handle") != commandResult.Handle {
			t.Error("job polled a different command")
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(commandResult)
	}))
	mux.HandleFunc("POST /v1/sandboxes/{id}/workspace:persist", sessionRoute(func(w http.ResponseWriter, r *http.Request) {
		const snapshotID = "1809b15c-d0d6-40ad-85f7-164025a2a474"
		var req api.PersistSandboxWorkspaceRequest
		err := json.NewDecoder(r.Body).Decode(&req)
		dir, inside := sandboxproto.WorkspacePath("/workspace", req.Path)
		if err != nil || !inside || filepath.Base(dir) != request.Artifact {
			t.Errorf("invalid result directory: %q, %v", req.Path, err)
			http.Error(w, "invalid result directory", http.StatusBadRequest)
			return
		}
		var data bytes.Buffer
		if err := workspacearchive.Create(&data, filepath.Join(workspace, dir), 1<<20, 10); err != nil {
			t.Errorf("pack result directory: %v", err)
			http.Error(w, "could not pack results", http.StatusBadRequest)
			return
		}
		receipt := api.PersistSandboxWorkspaceResponse{SnapshotID: snapshotID, Bytes: int64(data.Len()), SHA256: fmt.Sprintf("%x", sha256.Sum256(data.Bytes())),
			Entries: 3, ExpiresAt: f.now.Add(time.Hour)}
		key := agentstore.SandboxSnapshotKey(account, snapshotID)
		if err := local.Put(r.Context(), key, &data); err != nil {
			t.Errorf("save result archive: %v", err)
			http.Error(w, "could not save results", http.StatusBadRequest)
			return
		}
		f.store.mu.Lock()
		f.store.snapshots = append(f.store.snapshots, agentstore.SandboxSnapshot{ID: snapshotID, AccountID: account,
			State: agentstore.SandboxSnapshotReady, StorageKey: key, Bytes: receipt.Bytes, SHA256: receipt.SHA256, ExpiresAt: receipt.ExpiresAt})
		f.store.mu.Unlock()
		_ = json.NewEncoder(w).Encode(receipt)
	}))
	server := httptest.NewServer(mux)
	defer server.Close()
	client := api.NewClient(server.URL, "account-token").SetCompletionCache(nil)
	f.h.JobClient = api.NewClient(server.URL, "").SetCompletionCache(nil)
	submission, disconnect := context.WithCancel(t.Context())
	job, err := client.CreateSandboxJob(submission, "recoverable-run", request)
	disconnect()
	if err != nil || job.State != api.SandboxJobQueued || job.WorkflowRunID != request.WorkflowRunID {
		t.Fatalf("queued job %+v, %v", job, err)
	}
	f.store.sessions[0].State = agentstore.SandboxReady
	step := func() {
		t.Helper()
		if err := f.h.ProcessJob(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	step() // checkout
	prepared, err := client.GetSandboxJob(t.Context(), job.ID)
	if err != nil || len(prepared.Timeline) != 3 || prepared.Timeline[1].Name != api.SandboxJobPhasePreparingSource ||
		prepared.Timeline[1].Outcome != api.SandboxJobSucceeded || prepared.Phase != api.SandboxJobPhaseCommand {
		t.Fatalf("source preparation timeline = %+v, %v", prepared, err)
	}
	step() // dispatch
	retry, err := client.CreateSandboxJob(t.Context(), "recoverable-run", request)
	if err != nil || retry.ID != job.ID || retry.State != api.SandboxJobRunning || len(f.store.sessions) != 1 {
		t.Fatalf("retried job %+v, %v", retry, err)
	}
	step() // logs and exit
	step() // archive
	step() // request close
	closing, err := client.GetSandboxJob(t.Context(), job.ID)
	if err != nil || closing.State != api.SandboxJobClosing || f.store.sessions[0].CloseRequestedAt == nil {
		t.Fatalf("before teardown %+v, %v", closing, err)
	}
	f.store.sessions[0].State = agentstore.SandboxClosed
	step() // observe teardown
	got, err := client.GetSandboxJob(t.Context(), job.ID)
	if err != nil || got.State != api.SandboxJobFailed || got.ExitCode == nil || *got.ExitCode != 7 ||
		got.Checkout == nil || got.Checkout.CommitSHA != checkoutSHA || got.Archive == nil || starts.Load() != 1 ||
		got.Failure == nil || got.Failure.Phase != api.SandboxJobPhaseCommand ||
		got.Failure.Code != api.SandboxJobFailureCommandExit || got.Failure.NextAction == "" ||
		got.Outcome == nil || *got.Outcome != (api.SandboxJobOutcome{Category: api.SandboxJobOutcomeCommand,
		CommandStatus: api.SandboxJobCommandCompleted, RetryDisposition: api.SandboxJobRetryReviewRequired}) {
		t.Fatalf("completed job %+v, %v, dispatch count %d", got, err, starts.Load())
	}
	logs, err := client.ReadSandboxJobLogs(t.Context(), got.ID, 0, 0)
	if err != nil || !logs.Done || string(logs.Stdout) != "ran\n" || logs.StdoutOffset != 4 {
		t.Fatalf("retained logs %+v, %v", logs, err)
	}
	link, err := client.CreateSandboxArchiveLink(t.Context(), got.Archive.SnapshotID)
	if err != nil || got.Archive.SHA256 != link.SHA256 {
		t.Fatalf("archive link %+v, %v", link, err)
	}
	download, err := client.OpenSandboxArchive(t.Context(), link)
	if err != nil {
		t.Fatal(err)
	}
	defer download.Close()
	destination, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer destination.Close()
	if err := workspacearchive.Extract(download, destination, 1<<20, 10); err != nil {
		t.Fatal(err)
	}
	if report, err := destination.ReadFile("reports/junit.xml"); err != nil || string(report) != junit+"\n" {
		t.Fatalf("report %q, %v", report, err)
	}
	assertSandboxJobReportFromMCP(t, server.URL, got.ID, junit+"\n")

	mainCommit = strings.Repeat("b", 40)
	workerAccount.Plan = api.PlanScale
	if _, err := client.RerunSandboxJob(t.Context(), job.ID, "recoverable-run"); err == nil {
		t.Fatal("rerun accepted the original submission key")
	}
	child, err := client.RerunSandboxJob(t.Context(), job.ID, "rerun-at-original")
	if err != nil || child.ID == job.ID || child.SandboxID == job.SandboxID || child.RerunOf != job.ID || child.WorkflowRunID != "" {
		t.Fatalf("rerun = %+v, %v", child, err)
	}
	retried, err := client.RerunSandboxJob(t.Context(), job.ID, "rerun-at-original")
	if err != nil || retried.ID != child.ID || len(f.store.sessions) != 2 {
		t.Fatalf("retried rerun = %+v, %v", retried, err)
	}
	f.store.sessions[0].State = agentstore.SandboxReady
	step() // fetch after main moved
	step() // dispatch with the original effective timeout
	replayed, err := client.GetSandboxJob(t.Context(), child.ID)
	if err != nil || replayed.Checkout == nil || replayed.Checkout.CommitSHA != checkoutSHA ||
		replayed.TimeoutSeconds != got.TimeoutSeconds || starts.Load() != 2 ||
		!reflect.DeepEqual(fetchedRefs, []string{"main", checkoutSHA}) ||
		jobs.job.Request.Artifact != request.Artifact {
		t.Fatalf("pinned rerun = %+v, refs = %v, starts = %d, error = %v", replayed, fetchedRefs, starts.Load(), err)
	}
}

func TestSandboxJobReclaimedDispatchClosesWithoutRepeating(t *testing.T) {
	f := newFixture(t)
	f.h.Jobs = &sandboxJobFixtureStore{sessions: f.store,
		job: agentstore.SandboxJob{ID: jobID, AccountID: account, State: api.SandboxJobStarting}}
	f.h.JobClient = api.NewClient("http://127.0.0.1:1", "")
	if err := f.h.ProcessJob(t.Context()); err != nil {
		t.Fatal(err)
	}
	job, err := f.h.Jobs.SandboxJob(t.Context(), account, jobID)
	if err != nil || job.State != api.SandboxJobClosing || job.Progress.FinishState != api.SandboxJobFailed {
		t.Fatalf("uncertain dispatch %+v, %v", job, err)
	}
}

func TestSandboxJobCancellationClosesItsSandbox(t *testing.T) {
	f := newFixture(t)
	sb, status := f.create(t, pro(), `{"preset":"codex"}`)
	if status != http.StatusCreated {
		t.Fatalf("create sandbox = %d", status)
	}
	f.h.Jobs = &sandboxJobFixtureStore{sessions: f.store,
		job: agentstore.SandboxJob{ID: jobID, AccountID: account, SandboxID: sb.ID, State: api.SandboxJobQueued}}
	f.h.JobClient = api.NewClient("http://127.0.0.1:1", "")
	var requested api.SandboxJob
	if code := f.call(t, f.h.CancelJob, pro(), http.MethodPost, "/v1/sandbox-jobs/"+jobID+"/cancel", "", jobID, &requested); code != http.StatusAccepted || !requested.CancelRequested {
		t.Fatalf("cancel = %d, %+v", code, requested)
	}
	for range 2 {
		if err := f.h.ProcessJob(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	job, err := f.h.Jobs.SandboxJob(t.Context(), account, jobID)
	if err != nil || job.State != api.SandboxJobCancelled || job.Progress.Failure != nil || f.store.sessions[0].State != agentstore.SandboxClosed {
		t.Fatalf("cancelled job %+v, %v", job, err)
	}
}

func TestSandboxJobCancellationWinsBeforeCompletionCheckpoint(t *testing.T) {
	f := newFixture(t)
	sb, status := f.create(t, pro(), `{"preset":"codex"}`)
	if status != http.StatusCreated {
		t.Fatalf("create sandbox = %d", status)
	}
	f.store.sessions[0].State = agentstore.SandboxReady
	const handle = "c0000000000000001"
	jobs := &sandboxJobFixtureStore{sessions: f.store, job: agentstore.SandboxJob{
		ID: jobID, AccountID: account, SandboxID: sb.ID, State: api.SandboxJobRunning,
		Progress: agentstore.SandboxJobProgress{Handle: handle},
	}}
	f.h.Jobs = jobs
	f.h.JobAccount = func(context.Context, string) (state.Account, error) { return pro(), nil }
	guest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cancelled, err := jobs.CancelSandboxJob(r.Context(), account, jobID)
		if err != nil || !cancelled.CancelRequested {
			t.Errorf("cancel = %+v, %v", cancelled, err)
		}
		exit := 0
		_ = json.NewEncoder(w).Encode(sandboxproto.ExecOutput{Command: sandboxproto.Command{Handle: handle, ExitCode: &exit}})
	}))
	defer guest.Close()
	f.h.JobClient = api.NewClient(guest.URL, "")
	for range 3 {
		if err := f.h.ProcessJob(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if f.store.sessions[0].CloseRequestedAt == nil {
		t.Fatal("cancellation did not request sandbox teardown")
	}
	// The sandbox agent completes teardown before the worker publishes the result.
	f.store.sessions[0].State = agentstore.SandboxClosed
	if err := f.h.ProcessJob(t.Context()); err != nil {
		t.Fatal(err)
	}
	job, err := jobs.SandboxJob(t.Context(), account, jobID)
	if err != nil || job.State != api.SandboxJobCancelled || f.store.sessions[0].State != agentstore.SandboxClosed {
		t.Fatalf("job = %+v, %v", job, err)
	}
}

func TestSandboxJobReplaysLocalSourceAfterSnapshotDeletion(t *testing.T) {
	f := newFixture(t)
	const sourceID = "954cf12d-9fca-43c7-9a30-edfa55af9177"
	const key = "local-source-retry"
	const oldDigest = "fb7a74e31893067c0b49a40d3fe2d716482eefe685be91e2a7da95f359906e15"
	command := api.CreateSandboxJobRequest{Command: []string{"cat", "file.txt"}}
	prior := agentstore.SandboxJob{ID: jobID, AccountID: account, State: api.SandboxJobSucceeded,
		Request: agentstore.SandboxJobInput{CreateSandboxJobRequest: command,
			SourceSnapshot: &api.SandboxSnapshot{ID: sourceID, Bytes: 32, SHA256: oldDigest, State: "ready"}}}
	prior.Request.SnapshotID = sourceID
	f.h.Jobs = &sandboxJobFixtureStore{sessions: f.store, key: key, job: prior}
	replay := func(replayKey string, request api.SandboxJobLocalSourceReplayRequest) *httptest.ResponseRecorder {
		t.Helper()
		body, err := json.Marshal(request)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "/v1/sandbox-jobs/replay-local-source", bytes.NewReader(body))
		r.Header.Set("Idempotency-Key", replayKey)
		w := httptest.NewRecorder()
		f.h.ReplayJobLocalSource(w, r, pro())
		return w
	}
	request := api.SandboxJobLocalSourceReplayRequest{CreateSandboxJobRequest: command, SourceSHA256: oldDigest, SourceBytes: 32}
	w := replay(key, request)
	var job api.SandboxJob
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &job) != nil || job.ID != prior.ID ||
		job.SourceSnapshot == nil || job.SourceSnapshot.ID != sourceID {
		t.Fatalf("replayed job = %d %s", w.Code, w.Body)
	}
	if w = replay("unknown-key", request); w.Code != http.StatusNotFound {
		t.Fatalf("unused key = %d %s", w.Code, w.Body)
	}
	request.SourceBytes++
	if w = replay(key, request); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("changed archive = %d %s", w.Code, w.Body)
	}
	request.SourceBytes--
	request.Command = []string{"ls"}
	if w = replay(key, request); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("changed command = %d %s", w.Code, w.Body)
	}
	if len(f.store.sessions) != 0 {
		t.Fatal("local source replay admitted a new session")
	}
}

func TestSandboxJobRecoversDurableArtifactWithoutGatewayReceipt(t *testing.T) {
	for _, scenario := range []string{"lost response", "reclaimed checkpoint", "late snapshot completion"} {
		t.Run(scenario, func(t *testing.T) {
			f := newFixture(t)
			sb, code := f.create(t, pro(), `{"preset":"codex"}`)
			if code != http.StatusCreated {
				t.Fatalf("sandbox creation = %d", code)
			}
			f.store.sessions[0].State = agentstore.SandboxReady
			exit := 0
			job := agentstore.SandboxJob{ID: jobID, AccountID: account, SandboxID: sb.ID, State: api.SandboxJobArchiving,
				Progress: agentstore.SandboxJobProgress{Checkout: &api.SandboxCheckout{Workdir: "/workspace/project"}, ExitCode: &exit, ExitCodeObserved: true}}
			job.Request.Artifact = "result"

			saveSnapshot := func(id, status string) {
				f.store.snapshots = []agentstore.SandboxSnapshot{{
					ID: id, AccountID: account, SandboxID: sb.ID, State: status,
					Bytes: 12, SHA256: strings.Repeat("ab", 32), ExpiresAt: f.now.Add(time.Hour),
					StorageKey: agentstore.SandboxSnapshotKey(account, id),
				}}
			}
			if scenario == "reclaimed checkpoint" {
				job.State = api.SandboxJobSavingArchive
				job.Progress.ArchiveAttemptSnapshotID = uuid.NewString()
				saveSnapshot(job.Progress.ArchiveAttemptSnapshotID, agentstore.SandboxSnapshotReady)
			}
			jobs := &sandboxJobFixtureStore{sessions: f.store, job: job}
			f.h.Jobs = jobs
			f.h.JobClient = api.NewClient("http://127.0.0.1:1", "")
			f.h.JobAccount = func(context.Context, string) (state.Account, error) { return pro(), nil }
			var persists int
			f.h.PersistJobWorkspace = func(_ context.Context, sandbox, _, _ string, attempt string) (api.PersistSandboxWorkspaceResponse, error) {
				persists++
				status := agentstore.SandboxSnapshotReady
				if scenario == "late snapshot completion" {
					status = agentstore.SandboxSnapshotPending
				}
				saveSnapshot(sandboxproto.JobArchiveSnapshotID(sandbox, attempt), status)
				return api.PersistSandboxWorkspaceResponse{}, io.ErrUnexpectedEOF
			}
			if err := f.h.ProcessJob(t.Context()); err != nil {
				t.Fatal(err)
			}
			if scenario == "late snapshot completion" {
				if jobs.job.State != api.SandboxJobSavingArchive || jobs.job.Progress.ArchiveAttemptDeadline == nil {
					t.Fatalf("pending archive lost its checkpoint: %+v", jobs.job)
				}
				saveSnapshot(jobs.job.Progress.ArchiveAttemptSnapshotID, agentstore.SandboxSnapshotReady)
				if err := f.h.ProcessJob(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			saved := jobs.job
			if saved.State != api.SandboxJobClosing || saved.Progress.FinishState != api.SandboxJobSucceeded ||
				saved.Progress.Archive == nil || saved.Progress.Archive.SnapshotID != saved.Progress.ArchiveAttemptSnapshotID ||
				saved.Progress.Archive.Bytes != 12 || !saved.Progress.Archive.EntriesUnknown || saved.Progress.Problem != nil {
				t.Fatalf("recovered job = %+v", saved)
			}
			wantPersists := 1
			if scenario == "reclaimed checkpoint" {
				wantPersists = 0
			}
			if persists != wantPersists {
				t.Fatalf("archive dispatches = %d, want %d", persists, wantPersists)
			}
		})
	}
}

func TestSandboxJobFailsPromptlyWhenArchiveRequestWasNotSent(t *testing.T) {
	f := newFixture(t)
	sb, status := f.create(t, pro(), `{"preset":"codex"}`)
	if status != http.StatusCreated {
		t.Fatalf("sandbox creation = %d", status)
	}
	f.store.sessions[0].State = agentstore.SandboxReady
	exit := 0
	job := agentstore.SandboxJob{ID: jobID, AccountID: account, SandboxID: sb.ID, State: api.SandboxJobArchiving,
		Progress: agentstore.SandboxJobProgress{Checkout: &api.SandboxCheckout{Workdir: "/workspace/project"}, ExitCode: &exit, ExitCodeObserved: true}}
	job.Request.Artifact = "result"
	jobs := &sandboxJobFixtureStore{sessions: f.store, job: job}
	f.h.Jobs = jobs
	f.h.JobClient = api.NewClient("http://127.0.0.1:1", "")
	f.h.JobAccount = func(context.Context, string) (state.Account, error) { return pro(), nil }
	f.h.PersistJobWorkspace = func(context.Context, string, string, string, string) (api.PersistSandboxWorkspaceResponse, error) {
		return api.PersistSandboxWorkspaceResponse{}, &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}
	}
	if err := f.h.ProcessJob(t.Context()); err != nil {
		t.Fatal(err)
	}
	if saved := jobs.job; saved.State != api.SandboxJobClosing || saved.Progress.FinishState != api.SandboxJobFailed ||
		saved.Progress.Problem == nil || !strings.Contains(saved.Progress.Problem.Detail, "reach a sandbox compute gateway") ||
		saved.Progress.Outcome == nil || *saved.Progress.Outcome != (api.SandboxJobOutcome{Category: api.SandboxJobOutcomeReport,
		CommandStatus: api.SandboxJobCommandCompleted, RetryDisposition: api.SandboxJobRetryReviewRequired}) {
		t.Fatalf("job waited after an unsent request: %+v", saved)
	}
}

func TestSandboxJobOutcomeFromStatusReceipt(t *testing.T) {
	for _, tc := range []struct {
		name, state, wantState, category, command, retry string
		pin, loseVM, omitExit                            bool
		startHook, readyHook                             string
		template                                         bool
	}{
		{"valid zero", api.SandboxJobRunning, api.SandboxJobSucceeded, api.SandboxJobOutcomeSuccess, api.SandboxJobCommandCompleted, api.SandboxJobRetryNotRecommended, true, false, false, "", "", false},
		{"lost before dispatch with pinned source", api.SandboxJobReady, api.SandboxJobFailed, api.SandboxJobOutcomeInfrastructure, api.SandboxJobCommandNotStarted, api.SandboxJobRetryIfSourceRetained, true, true, false, "", "", false},
		{"lost before dispatch without pinned source", api.SandboxJobQueued, api.SandboxJobFailed, api.SandboxJobOutcomeInfrastructure, api.SandboxJobCommandNotStarted, api.SandboxJobRetryReviewRequired, false, true, false, "", "", false},
		{"lost after acknowledged dispatch", api.SandboxJobRunning, api.SandboxJobFailed, api.SandboxJobOutcomeInfrastructure, api.SandboxJobCommandStarted, api.SandboxJobRetryReviewRequired, true, true, false, "", "", false},
		{"legacy success without exit evidence", api.SandboxJobRunning, api.SandboxJobSucceeded, api.SandboxJobOutcomeUnknown, api.SandboxJobCommandStarted, api.SandboxJobRetryReviewRequired, true, false, true, "", "", false},
		{"lost after template startup", api.SandboxJobReady, api.SandboxJobFailed, api.SandboxJobOutcomeInfrastructure, api.SandboxJobCommandNotStarted, api.SandboxJobRetryReviewRequired, true, true, false, "true", "", true},
		{"lost after template readiness hook", api.SandboxJobReady, api.SandboxJobFailed, api.SandboxJobOutcomeInfrastructure, api.SandboxJobCommandNotStarted, api.SandboxJobRetryReviewRequired, true, true, false, "", "true", true},
		{"lost with hookless pinned template", api.SandboxJobReady, api.SandboxJobFailed, api.SandboxJobOutcomeInfrastructure, api.SandboxJobCommandNotStarted, api.SandboxJobRetryIfSourceRetained, true, true, false, "", "", true},
		{"lost with unverified template hooks", api.SandboxJobReady, api.SandboxJobFailed, api.SandboxJobOutcomeInfrastructure, api.SandboxJobCommandNotStarted, api.SandboxJobRetryReviewRequired, true, true, false, "", "", true},
		{"dispatch acknowledgment missing", api.SandboxJobStarting, api.SandboxJobFailed, api.SandboxJobOutcomeUnknown, api.SandboxJobCommandUnknown, api.SandboxJobRetryReviewRequired, true, false, false, "", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			sb, code := f.create(t, pro(), `{"preset":"codex"}`)
			if code != http.StatusCreated {
				t.Fatalf("create sandbox: %d", code)
			}
			const handle = "c0000000000000001"
			session := &f.store.sessions[0]
			session.State = agentstore.SandboxReady
			if tc.loseVM {
				session.State = agentstore.SandboxFailed
				session.OutcomeCode = "vm_lost"
			}
			job := agentstore.SandboxJob{ID: jobID, AccountID: account, SandboxID: sb.ID, State: tc.state}
			if tc.pin {
				job.Request.SnapshotID = uuid.NewString()
			}
			if tc.template {
				job.Request.Template = "example"
				if tc.name != "lost with unverified template hooks" {
					job.Request.TemplateBuild = &agentstore.SandboxJobTemplateBuild{
						BuildID:             uuid.NewString(),
						SandboxTemplateSpec: agentstore.SandboxTemplateSpec{StartCmd: tc.startHook, ReadyCmd: tc.readyHook},
					}
				}
			}
			if tc.state == api.SandboxJobRunning {
				job.Progress.Handle = handle
			}
			f.h.Jobs = &sandboxJobFixtureStore{sessions: f.store, job: job}
			f.h.JobAccount = func(context.Context, string) (state.Account, error) { return pro(), nil }
			guest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.loseVM || tc.state != api.SandboxJobRunning || r.Method != http.MethodGet {
					t.Errorf("unexpected command request: %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				command := sandboxproto.Command{Handle: handle}
				if !tc.omitExit {
					exit := 0
					command.ExitCode = &exit
				}
				_ = json.NewEncoder(w).Encode(sandboxproto.ExecOutput{
					Command: command,
					Stdout:  []byte("{\"score\":0}\n"), StdoutOffset: int64(len("{\"score\":0}\n")),
				})
			}))
			defer guest.Close()
			f.h.JobClient = api.NewClient(guest.URL, "")
			if err := f.h.ProcessJob(t.Context()); err != nil {
				t.Fatal(err)
			}
			var closing api.SandboxJob
			if code := f.call(t, f.h.GetJob, pro(), http.MethodGet, "/v1/sandbox-jobs/"+jobID, "", jobID, &closing); code != http.StatusOK || closing.State != api.SandboxJobClosing || closing.Outcome != nil {
				t.Fatalf("published before cleanup: %d %+v", code, closing)
			}
			f.store.sessions[0].State = agentstore.SandboxClosed
			if err := f.h.ProcessJob(t.Context()); err != nil {
				t.Fatal(err)
			}
			var got api.SandboxJob
			want := api.SandboxJobOutcome{Category: tc.category, CommandStatus: tc.command, RetryDisposition: tc.retry}
			if code := f.call(t, f.h.GetJob, pro(), http.MethodGet, "/v1/sandbox-jobs/"+jobID, "", jobID, &got); code != http.StatusOK ||
				got.State != tc.wantState || got.Outcome == nil || *got.Outcome != want {
				t.Fatalf("receipt = %d %+v, outcome %+v; want %+v", code, got, got.Outcome, want)
			}
			if tc.template && tc.retry == api.SandboxJobRetryReviewRequired &&
				(got.Failure == nil || !strings.Contains(got.Failure.NextAction, "template startup effects")) {
				t.Fatalf("human retry guidance disagrees with receipt: %+v", got.Failure)
			}
			if tc.wantState == api.SandboxJobSucceeded {
				saved, err := f.h.Jobs.SandboxJob(t.Context(), account, jobID)
				if err != nil || saved.Progress.ExitCodeObserved == tc.omitExit || got.ExitCode == nil || *got.ExitCode != 0 || string(saved.Progress.Logs.Stdout) != "{\"score\":0}\n" {
					t.Fatalf("valid zero was lost: exit %v, stdout %q, error %v", got.ExitCode, saved.Progress.Logs.Stdout, err)
				}
			} else if got.ExitCode != nil {
				t.Fatalf("incomplete attempt received an exit code: %d", *got.ExitCode)
			}
		})
	}
}
