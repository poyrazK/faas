package sandboxes_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

type sandboxSourceFixtureStore struct{ *fakeStore }

func (f sandboxSourceFixtureStore) FindReadySandboxSourceSnapshot(_ context.Context, owner, digest string, size int64) (agentstore.SandboxSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, snapshot := range f.snapshots {
		if snapshot.AccountID == owner && snapshot.SandboxID == uuid.Nil.String() &&
			snapshot.State == agentstore.SandboxSnapshotReady && snapshot.DeleteRequestedAt == nil && f.now().Before(snapshot.ExpiresAt) &&
			snapshot.SHA256 == digest && snapshot.Bytes == size {
			return snapshot, nil
		}
	}
	return agentstore.SandboxSnapshot{}, agentstore.ErrNotFound
}

func (f sandboxSourceFixtureStore) CheckSandboxSourceSnapshot(_ context.Context, r agentstore.SnapshotReservation, digest string) (agentstore.SandboxSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.checkSourceReservation(r, digest)
}

func (f sandboxSourceFixtureStore) checkSourceReservation(r agentstore.SnapshotReservation, digest string) (agentstore.SandboxSnapshot, error) {
	var used int64
	for _, s := range f.snapshots {
		if s.AccountID != r.AccountID {
			continue
		}
		if s.SandboxID == uuid.Nil.String() && s.SHA256 == digest && s.DeleteRequestedAt == nil && f.now().Before(s.ExpiresAt) {
			return s, nil
		}
		if s.State == agentstore.SandboxSnapshotPending {
			used += s.ReservedBytes
		} else {
			used += s.Bytes
		}
	}
	if used+r.MaxBytes > r.QuotaBytes {
		return agentstore.SandboxSnapshot{}, &agentstore.LimitError{Limit: "SandboxSnapshotBytesPerAccount", Max: int(r.QuotaBytes), Observed: int(used + r.MaxBytes)}
	}
	return agentstore.SandboxSnapshot{}, nil
}

func (f sandboxSourceFixtureStore) ReserveSandboxSourceSnapshot(_ context.Context, r agentstore.SnapshotReservation, digest string) (agentstore.SandboxSnapshot, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	existing, err := f.checkSourceReservation(r, digest)
	if err != nil || existing.ID != "" {
		return existing, existing.ID != "", err
	}
	s := agentstore.SandboxSnapshot{ID: r.SnapshotID, AccountID: r.AccountID, SandboxID: uuid.Nil.String(), State: agentstore.SandboxSnapshotPending,
		SHA256: digest, StorageKey: agentstore.SandboxSnapshotKey(r.AccountID, r.SnapshotID), ReservedBytes: r.MaxBytes,
		ExpiresAt: r.ExpiresAt, CreatedAt: f.now()}
	f.snapshots = append(f.snapshots, s)
	return s, false, nil
}

func (f sandboxSourceFixtureStore) CompleteSandboxSourceSnapshot(_ context.Context, id, key string, size int64, digest string, unpacked int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, s := range f.snapshots {
		if s.ID == id && s.StorageKey == key && s.State == agentstore.SandboxSnapshotPending && s.DeleteRequestedAt == nil {
			f.snapshots[i].State, f.snapshots[i].Bytes, f.snapshots[i].SHA256 = agentstore.SandboxSnapshotReady, size, digest
			f.snapshots[i].UnpackedBytes = &unpacked
			return nil
		}
	}
	return agentstore.ErrNotFound
}

func (f sandboxSourceFixtureStore) RequestPendingSandboxSourceDelete(_ context.Context, id string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, snapshot := range f.snapshots {
		if snapshot.ID == id && snapshot.State == agentstore.SandboxSnapshotPending && snapshot.DeleteRequestedAt == nil {
			now := f.now()
			f.snapshots[i].DeleteRequestedAt = &now
			return true, nil
		}
	}
	return false, nil
}

func (f sandboxSourceFixtureStore) DeleteSandboxSnapshot(_ context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snapshots = slices.DeleteFunc(f.snapshots, func(s agentstore.SandboxSnapshot) bool { return s.ID == id })
	return nil
}

type interruptedSourceCompletion struct {
	sandboxSourceFixtureStore
	attempts atomic.Int32
}

func (s *interruptedSourceCompletion) CompleteSandboxSourceSnapshot(ctx context.Context, id, key string, size int64, digest string, unpacked int64) error {
	if s.attempts.Add(1) == 1 {
		return errors.New("database unavailable before commit")
	}
	return s.sandboxSourceFixtureStore.CompleteSandboxSourceSnapshot(ctx, id, key, size, digest, unpacked)
}

func TestSandboxSourceUploadRetryFinalizesTheSavedObject(t *testing.T) {
	f := newFixture(t)
	store := &interruptedSourceCompletion{sandboxSourceFixtureStore: sandboxSourceFixtureStore{f.store}}
	f.h.SourceSnapshots = store
	files, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.h.Files = files
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.h.UploadSource(w, r, pro())
	}))
	defer server.Close()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "source.txt"), []byte("source"), 0o600); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if err := workspacearchive.CreateSource(t.Context(), &archive, root, 1<<20, 10); err != nil {
		t.Fatal(err)
	}
	size := int64(archive.Len())
	digest := fmt.Sprintf("%x", sha256.Sum256(archive.Bytes()))
	client := api.NewClient(server.URL, "local-test-token")
	var uploadProblem *api.APIError
	if _, err := client.UploadSandboxSource(t.Context(), bytes.NewReader(archive.Bytes()), size, digest); !errors.As(err, &uploadProblem) || uploadProblem.Problem.Status < 500 {
		t.Fatalf("first upload = %v, want finalization failure", err)
	}
	f.store.mu.Lock()
	var pending agentstore.SandboxSnapshot
	if len(f.store.snapshots) == 1 {
		pending = f.store.snapshots[0]
	}
	f.store.mu.Unlock()
	if pending.State != agentstore.SandboxSnapshotPending {
		t.Fatalf("first upload left state %q", pending.State)
	}
	receipt, err := client.UploadSandboxSource(t.Context(), bytes.NewReader(archive.Bytes()), size, digest)
	if err != nil || receipt.ID != pending.ID || receipt.State != agentstore.SandboxSnapshotReady ||
		receipt.SHA256 != digest || receipt.Bytes != size || store.attempts.Load() != 2 {
		t.Fatalf("retry = %+v, completions %d, %v", receipt, store.attempts.Load(), err)
	}
	f.store.mu.Lock()
	defer f.store.mu.Unlock()
	if size := f.store.snapshots[0].UnpackedBytes; size == nil || *size != int64(len("source")) {
		t.Fatalf("recovered snapshot lost its unpacked size: %+v", f.store.snapshots[0])
	}
}

func TestSandboxJobRejectsSourceLargerThanItsDisk(t *testing.T) {
	f := newFixture(t)
	jobs := &sandboxJobFixtureStore{sessions: f.store}
	f.h.Jobs = jobs
	f.h.SourceSnapshots = sandboxSourceFixtureStore{f.store}
	files, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.h.Files = files
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/sandbox-snapshots/source", func(w http.ResponseWriter, r *http.Request) { f.h.UploadSource(w, r, pro()) })
	mux.HandleFunc("POST /v1/sandbox-jobs/check", func(w http.ResponseWriter, r *http.Request) { f.h.CheckJob(w, r, pro()) })
	mux.HandleFunc("POST /v1/sandbox-jobs", func(w http.ResponseWriter, r *http.Request) { f.h.CreateJob(w, r, pro()) })
	server := httptest.NewServer(mux)
	defer server.Close()
	client := api.NewClient(server.URL, "test")
	f.h.JobClient = client

	idx := pro().Plan.PlanIndex()
	unpacked := (int64(api.SandboxWorkspaceMaxMB[idx]) << 20) + 1
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	// The entry header is enough to reject the declared size without allocating the file.
	if err := tar.NewWriter(gz).WriteHeader(&tar.Header{Name: "oversized.txt", Mode: 0o644, Size: unpacked}); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	size, digest := int64(archive.Len()), fmt.Sprintf("%x", sha256.Sum256(archive.Bytes()))
	requireLimit := func(t *testing.T, err error) {
		t.Helper()
		var problem *api.APIError
		if !errors.As(err, &problem) || problem.Problem.Status != http.StatusRequestEntityTooLarge ||
			!strings.Contains(problem.Problem.Detail, "writable workspace limit") {
			t.Fatalf("expected job source size limit, got %v", err)
		}
	}
	check := api.SandboxJobCheckRequest{
		CreateSandboxJobRequest: api.CreateSandboxJobRequest{Command: []string{"true"}},
		LocalSourceBytes:        size, LocalSourceUnpackedBytes: &unpacked,
	}
	_, err = client.CheckSandboxJob(t.Context(), check)
	requireLimit(t, err)
	_, err = client.UploadSandboxSource(t.Context(), bytes.NewReader(archive.Bytes()), size, digest)
	requireLimit(t, err)
	if len(f.store.snapshots) != 0 {
		t.Fatal("oversized upload left a snapshot reservation")
	}

	// Previously uploaded receipts may omit the unpacked size, while a
	// receipt recorded on a larger plan can include an oversized value.
	id := uuid.NewString()
	key := agentstore.SandboxSnapshotKey(account, id)
	if err := files.Put(t.Context(), key, bytes.NewReader(archive.Bytes())); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name          string
		sandboxID     string
		unpackedBytes *int64
	}{
		{"legacy upload", uuid.Nil.String(), nil},
		{"upload with recorded size", uuid.Nil.String(), &unpacked},
		{"captured snapshot", uuid.NewString(), nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f.store.mu.Lock()
			f.store.snapshots = []agentstore.SandboxSnapshot{{
				ID: id, AccountID: account, SandboxID: tc.sandboxID, StorageKey: key, State: agentstore.SandboxSnapshotReady,
				Bytes: size, SHA256: digest, UnpackedBytes: tc.unpackedBytes, ExpiresAt: f.now.Add(time.Hour),
			}}
			f.store.mu.Unlock()
			req := api.CreateSandboxJobRequest{SnapshotID: id, Command: []string{"true"}}
			_, err := client.CheckSandboxJob(t.Context(), api.SandboxJobCheckRequest{CreateSandboxJobRequest: req})
			requireLimit(t, err)
			_, err = client.CreateSandboxJob(t.Context(), "oversized", req)
			requireLimit(t, err)
		})
	}
	if len(f.store.sessions) != 0 || jobs.job.ID != "" {
		t.Fatal("oversized source created a job or sandbox")
	}
}

func TestSandboxSourceUploadAndJobRerunKeepTheOriginalBytes(t *testing.T) {
	f := newFixture(t)
	f.h.Jobs = &sandboxJobFixtureStore{sessions: f.store}
	f.h.SourceSnapshots = sandboxSourceFixtureStore{f.store}
	f.h.JobAccount = func(_ context.Context, id string) (state.Account, error) {
		if id != account {
			t.Fatalf("unexpected job account %s", id)
		}
		return pro(), nil
	}
	files, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.h.Files = files

	var mu sync.Mutex
	restored := make(map[string]string)
	results := make(map[string]sandboxproto.ExecOutput)
	mux := http.NewServeMux()
	control := func(handler func(http.ResponseWriter, *http.Request, state.Account)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) { handler(w, r, pro()) }
	}
	mux.HandleFunc("POST /v1/sandbox-snapshots/source", control(f.h.UploadSource))
	mux.HandleFunc("GET /v1/sandbox-snapshots/source/lookup", control(f.h.LookupSource))
	mux.HandleFunc("POST /v1/sandbox-jobs", control(f.h.CreateJob))
	mux.HandleFunc("POST /v1/sandbox-jobs/{id}/rerun", control(f.h.RerunJob))
	mux.HandleFunc("GET /v1/sandbox-jobs/{id}", control(f.h.GetJob))
	mux.HandleFunc("GET /v1/sandbox-jobs/{id}/logs", control(f.h.JobLogs))
	mux.HandleFunc("POST /v1/sandboxes/{id}/exec", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		claims, err := f.signer.Verify(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), f.now)
		if err != nil || claims.SandboxID != id || claims.AccountID != account {
			t.Errorf("job command authorization %+v, %v", claims, err)
			http.Error(w, "invalid token", http.StatusUnauthorized)
			return
		}
		var body struct {
			Cmd        []string `json:"cmd"`
			Workdir    string   `json:"workdir"`
			Background bool     `json:"background"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Workdir != "/workspace" || !body.Background ||
			!slices.Equal(body.Cmd, []string{"cat", "message.txt"}) {
			t.Errorf("snapshot job exec request %+v, %v", body, err)
			http.Error(w, "invalid command", http.StatusBadRequest)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		message, err := os.ReadFile(filepath.Join(restored[id], "message.txt"))
		if err != nil {
			t.Errorf("read restored workspace: %v", err)
			http.Error(w, "workspace missing", http.StatusBadRequest)
			return
		}
		const handle = "c000000000000001f"
		results[id] = sandboxproto.ExecOutput{Command: sandboxproto.Command{Handle: handle}, Stdout: message, StdoutOffset: int64(len(message))}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(sandboxproto.ExecResult{Handle: handle})
	})
	mux.HandleFunc("GET /v1/sandboxes/{id}/exec/{handle}", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		out := results[r.PathValue("id")]
		if out.Handle != r.PathValue("handle") {
			t.Error("job polled a different command")
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	client := api.NewClient(server.URL, "account-token").SetCompletionCache(nil)
	f.h.JobClient = api.NewClient(server.URL, "").SetCompletionCache(nil)

	local := t.TempDir()
	pack := func(message string) ([]byte, string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(local, "message.txt"), []byte(message), 0o644); err != nil {
			t.Fatal(err)
		}
		var archive bytes.Buffer
		if err := workspacearchive.CreateSource(t.Context(), &archive, local, 1<<20, 10); err != nil {
			t.Fatal(err)
		}
		return archive.Bytes(), fmt.Sprintf("%x", sha256.Sum256(archive.Bytes()))
	}
	upload := func(data []byte, digest string) api.SandboxSnapshot {
		t.Helper()
		snap, err := client.UploadSandboxSource(t.Context(), bytes.NewReader(data), int64(len(data)), digest)
		if err != nil || snap.State != agentstore.SandboxSnapshotReady || snap.Bytes != int64(len(data)) || snap.SHA256 != digest || snap.SandboxID != "" {
			t.Fatalf("upload = %+v, %v", snap, err)
		}
		return snap
	}
	firstData, firstHash := pack("first edit\n")
	if _, found, err := client.LookupSandboxSource(t.Context(), int64(len(firstData)), firstHash); err != nil || found {
		t.Fatalf("lookup before upload = %v, %v", found, err)
	}
	first := upload(firstData, firstHash)
	if snapshot, found, err := client.LookupSandboxSource(t.Context(), first.Bytes, first.SHA256); err != nil || !found || snapshot.ID != first.ID {
		t.Fatalf("lookup after upload = %+v, %v, %v", snapshot, found, err)
	}
	if _, found, err := client.LookupSandboxSource(t.Context(), first.Bytes+1, first.SHA256); err != nil || found {
		t.Fatalf("lookup by wrong size = %v, %v", found, err)
	}
	if reused := upload(firstData, firstHash); reused.ID != first.ID {
		t.Fatalf("identical upload returned %s, want %s", reused.ID, first.ID)
	}
	for name, malformed := range map[string]struct {
		body   []byte
		digest string
	}{
		"checksum mismatch": {firstData, strings.Repeat("b", 64)},
		"truncated gzip":    {firstData[:len(firstData)-4], fmt.Sprintf("%x", sha256.Sum256(firstData[:len(firstData)-4]))},
		"symlink":           invalidSandboxSourceLink(t),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := client.UploadSandboxSource(t.Context(), bytes.NewReader(malformed.body), int64(len(malformed.body)), malformed.digest); err == nil {
				t.Fatal("invalid source was published")
			}
			f.store.mu.Lock()
			defer f.store.mu.Unlock()
			if len(f.store.snapshots) != 1 {
				t.Fatalf("invalid source left %d snapshot reservations", len(f.store.snapshots))
			}
		})
	}
	run := func(job api.SandboxJob, source api.SandboxSnapshot, want string) {
		t.Helper()
		if job.SourceSnapshot == nil || job.SourceSnapshot.ID != source.ID || job.SourceSnapshot.SHA256 != source.SHA256 {
			t.Fatalf("job did not record its source: %+v", job)
		}
		f.store.mu.Lock()
		if f.store.sessions[0].ID != job.SandboxID || f.store.sessions[0].WorkspaceSnapshotID != source.ID {
			t.Error("job's sandbox did not request the expected snapshot")
		}
		dir := t.TempDir()
		root, err := os.OpenRoot(dir)
		if err != nil {
			f.store.mu.Unlock()
			t.Fatal(err)
		}
		data, err := files.Get(t.Context(), agentstore.SandboxSnapshotKey(account, source.ID))
		if err == nil {
			err = workspacearchive.Extract(data, root, 1<<20, 10)
			_ = data.Close()
		}
		_ = root.Close()
		if err != nil {
			f.store.mu.Unlock()
			t.Fatal(err)
		}
		mu.Lock()
		restored[job.SandboxID] = dir
		mu.Unlock()
		f.store.sessions[0].State = agentstore.SandboxReady
		f.store.mu.Unlock()
		for range 4 {
			if err := f.h.ProcessJob(t.Context()); err != nil {
				t.Fatal(err)
			}
		}
		f.store.mu.Lock()
		f.store.sessions[0].State = agentstore.SandboxClosed
		f.store.mu.Unlock()
		if err := f.h.ProcessJob(t.Context()); err != nil {
			t.Fatal(err)
		}
		logs, err := client.ReadSandboxJobLogs(t.Context(), job.ID, 0, 0)
		if err != nil || !logs.Done || string(logs.Stdout) != want {
			t.Fatalf("job %s logs = %+v, %v", job.ID, logs, err)
		}
	}
	req := api.CreateSandboxJobRequest{SnapshotID: first.ID, Command: []string{"cat", "message.txt"}}
	original, err := client.CreateSandboxJob(t.Context(), "local-original", req)
	if err != nil {
		t.Fatal(err)
	}
	run(original, first, "first edit\n")

	secondData, secondHash := pack("second edit\n")
	second := upload(secondData, secondHash)
	if second.ID == first.ID {
		t.Fatal("a changed working tree reused the old snapshot ID")
	}
	f.store.mu.Lock()
	for i := range f.store.snapshots {
		if f.store.snapshots[i].ID == first.ID {
			f.store.snapshots[i].UnpackedBytes = nil // Simulate a receipt predating unpacked size metadata.
		}
	}
	f.store.mu.Unlock()
	rerun, err := client.RerunSandboxJob(t.Context(), original.ID, "local-rerun")
	if err != nil || rerun.RerunOf != original.ID || rerun.ID == original.ID {
		t.Fatalf("rerun = %+v, %v", rerun, err)
	}
	run(rerun, first, "first edit\n")
	req.SnapshotID = second.ID
	fresh, err := client.CreateSandboxJob(t.Context(), "local-changed", req)
	if err != nil {
		t.Fatal(err)
	}
	run(fresh, second, "second edit\n")
}

func invalidSandboxSourceLink(t *testing.T) (out struct {
	body   []byte
	digest string
}) {
	t.Helper()
	var archive bytes.Buffer
	gz := gzip.NewWriter(&archive)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "unsafe", Linkname: "../outside", Typeflag: tar.TypeSymlink}); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	out.body = archive.Bytes()
	out.digest = fmt.Sprintf("%x", sha256.Sum256(out.body))
	return
}

type sourceUploadDeadlines struct {
	*httptest.ResponseRecorder
	read, write time.Time
}

func (w *sourceUploadDeadlines) SetReadDeadline(deadline time.Time) error {
	w.read = deadline
	return nil
}

func (w *sourceUploadDeadlines) SetWriteDeadline(deadline time.Time) error {
	w.write = deadline
	return nil
}

func TestSandboxSourceUploadSetsBodyDeadline(t *testing.T) {
	f := newFixture(t)
	f.h.SourceSnapshots = sandboxSourceFixtureStore{f.store}
	files, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.h.Files = files
	archive := checkoutTarball(t, "source.txt")
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	deadline, _ := ctx.Deadline()
	request := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(archive)).WithContext(ctx)
	request.Header.Set("Content-Type", "application/gzip")
	request.Header.Set(api.SandboxSourceSHA256Header, fmt.Sprintf("%x", sha256.Sum256(archive)))
	writer := &sourceUploadDeadlines{ResponseRecorder: httptest.NewRecorder()}
	f.h.UploadSource(writer, request, pro())
	if writer.Code != http.StatusCreated || !writer.read.Equal(deadline) || !writer.write.After(deadline) {
		t.Fatalf("upload = %d %s, read deadline %v, write deadline %v", writer.Code, writer.Body, writer.read, writer.write)
	}
}
