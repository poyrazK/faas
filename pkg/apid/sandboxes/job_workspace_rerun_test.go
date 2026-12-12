package sandboxes_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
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

func TestSandboxJobWorkspaceRerunCapturesEditsAndReusesChild(t *testing.T) {
	f := newFixture(t)
	captureStore := &workspaceCaptureOutcomeFault{WorkspaceCaptureStore: state.NewMemStore(), failed: make(chan struct{}, 1)}
	f.h.WorkspaceCaptures = captureStore
	origin, key := jobID, "edited-rerun"
	const sandboxID = "948972fe-b234-4374-9202-efa222e91fc2"
	const startingSnapshotID = "4144e4ac-a7a2-4fe9-ade2-5db14104186a"
	var snapshotID string
	const templateID = "28c9f53f-cdaf-4f39-bdf7-1c2ac137b58d"
	const buildID = "b8d15bc4-3a49-41be-b657-75cab9a13429"
	template := &agentstore.SandboxJobTemplateBuild{BuildID: buildID}
	original := agentstore.SandboxJob{ID: origin, AccountID: account, State: api.SandboxJobFailed, Request: agentstore.SandboxJobInput{
		CreateSandboxJobRequest: api.CreateSandboxJobRequest{
			SandboxCheckoutRequest: api.SandboxCheckoutRequest{Repository: "octocat/private", Ref: "main"},
			Command:                []string{"cat", "edited.txt"}, Artifact: "test-results", Template: "dev",
			Network: &api.SandboxNetwork{Mode: api.SandboxNetworkNone}, TimeoutSeconds: 60,
			Secrets: []api.SandboxJobSecretRef{{Env: "TEST_KEY", Reference: "demo/test/OLD_KEY"}},
		},
		TemplateID: templateID, TemplateBuild: template,
		SecretBindings: []api.SandboxJobSecretBinding{{BindingID: "old-binding"}},
	}, Progress: agentstore.SandboxJobProgress{TimeoutSeconds: 45}}
	jobs := &sandboxJobFixtureStore{sessions: f.store, job: original}
	f.h.Jobs, f.h.JobTemplates = jobs, true
	local, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.h.Files = local
	f.store.sessions = []agentstore.Sandbox{{
		ID: sandboxID, AccountID: account, Kind: api.SandboxKindEphemeral, WorkspaceSnapshotID: startingSnapshotID,
		State: agentstore.SandboxReady, ExpiresAt: f.now.Add(time.Hour),
	}}
	repo := checkoutTarball(t, "project/edited.txt")
	f.h.OpenCheckout = func(context.Context, state.Account, api.SandboxCheckoutRequest, int64) (sandboxes.CheckoutArchive, *api.Problem) {
		return checkoutSource(repo), nil
	}
	f.h.PublishCheckout = func(context.Context, string, string, string, io.Reader) error { return nil }
	var checkout api.SandboxCheckout
	if code := f.call(t, f.h.Checkout, pro(), http.MethodPost, "", checkoutRequest, sandboxID, &checkout); code != http.StatusOK {
		t.Fatalf("checkout returned %d", code)
	}
	workdir := checkout.Workdir

	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "edited.txt"), []byte("edited one\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	var captures atomic.Int32
	var archive bytes.Buffer
	captureStarted := make(chan struct{})
	finishCapture := make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/sandboxes/{id}/workspace:persist", func(w http.ResponseWriter, r *http.Request) {
		if captures.Add(1) != 1 {
			t.Error("the workspace was archived more than once")
			http.Error(w, "duplicate capture", http.StatusConflict)
			return
		}
		var req api.PersistSandboxWorkspaceRequest
		claims, err := f.signer.Verify(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), f.now)
		if err != nil || r.PathValue("id") != sandboxID || claims.SandboxID != sandboxID || claims.AccountID != account ||
			json.NewDecoder(r.Body).Decode(&req) != nil || req.Path != workdir {
			t.Errorf("unexpected capture request: path %q, claims %+v, err %v", req.Path, claims, err)
			http.Error(w, "capture failed", http.StatusBadRequest)
			return
		}
		attempt := r.Header.Get(api.SandboxJobArchiveAttemptHeader)
		if uuid.Validate(attempt) != nil {
			t.Errorf("invalid capture attempt: %q", attempt)
			http.Error(w, "missing capture attempt", http.StatusBadRequest)
			return
		}
		close(captureStarted)
		select {
		case <-finishCapture:
		case <-r.Context().Done():
			t.Error("ending the capture request interrupted the archive worker")
			return
		}
		snapshotID = sandboxproto.JobArchiveSnapshotID(sandboxID, attempt)
		if err := workspacearchive.Create(&archive, source, 1<<20, 10); err != nil {
			t.Errorf("capture edited workspace: %v", err)
			http.Error(w, "capture failed", http.StatusInternalServerError)
			return
		}
		receipt := api.PersistSandboxWorkspaceResponse{SnapshotID: snapshotID, Bytes: int64(archive.Len()),
			SHA256: fmt.Sprintf("%x", sha256.Sum256(archive.Bytes())), ExpiresAt: f.now.Add(time.Hour)}
		key := agentstore.SandboxSnapshotKey(account, snapshotID)
		if err := local.Put(r.Context(), key, bytes.NewReader(archive.Bytes())); err != nil {
			t.Errorf("save captured workspace: %v", err)
			http.Error(w, "capture failed", http.StatusInternalServerError)
			return
		}
		f.store.mu.Lock()
		f.store.snapshots = append(f.store.snapshots, agentstore.SandboxSnapshot{
			ID: snapshotID, SandboxID: sandboxID, AccountID: account, State: agentstore.SandboxSnapshotReady,
			StorageKey: key, Bytes: receipt.Bytes, SHA256: receipt.SHA256, ExpiresAt: receipt.ExpiresAt,
		})
		f.store.mu.Unlock()
		// The snapshot committed, but the worker never got its receipt.
		http.Error(w, "lost archive response", http.StatusBadGateway)
	})
	server := httptest.NewServer(mux)
	defer server.Close()
	f.h.JobClient = api.NewClient(server.URL, "fixture")

	choice := api.SandboxJobWorkspaceRerunRequest{SandboxJobWorkspaceSource: api.SandboxJobWorkspaceSource{
		SandboxID: sandboxID, Workdir: workdir,
	}}
	post := func(handler func(http.ResponseWriter, *http.Request, state.Account), requestKey string, body any) *httptest.ResponseRecorder {
		t.Helper()
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest(http.MethodPost, "/v1/sandbox-jobs/"+origin+"/workspace-test", bytes.NewReader(b))
		r.SetPathValue("id", origin)
		r.Header.Set("Idempotency-Key", requestKey)
		w := httptest.NewRecorder()
		handler(w, r, pro())
		return w
	}

	withSecret := choice
	withSecret.Secrets = []api.SandboxJobSecretRef{{Env: "TEST_KEY", Reference: "demo/test/NEW_KEY"}}
	if w := post(f.h.CaptureJobWorkspace, key, withSecret); w.Code != http.StatusForbidden || captures.Load() != 0 {
		t.Fatalf("a credential without secret access captured source: %d %s", w.Code, w.Body)
	}
	body, err := json.Marshal(choice)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	r := httptest.NewRequest(http.MethodPost, "/v1/sandbox-jobs/"+origin+"/workspace-source", bytes.NewReader(body)).WithContext(ctx)
	r.SetPathValue("id", origin)
	r.Header.Set("Idempotency-Key", key)
	r.Header.Set("Prefer", api.SandboxWorkspaceCapturePreference)
	pending := httptest.NewRecorder()
	f.h.CaptureJobWorkspace(pending, r, pro())
	cancel()
	// Release the fixture before any fatal assertion so the server can close.
	defer func() {
		select {
		case <-finishCapture:
		default:
			close(finishCapture)
		}
	}()
	var accepted api.CaptureSandboxJobWorkspaceResponse
	if pending.Code != http.StatusAccepted || json.Unmarshal(pending.Body.Bytes(), &accepted) != nil || !accepted.Pending || accepted.SnapshotID != "" {
		t.Fatalf("initial async capture = %d %s", pending.Code, pending.Body)
	}
	select {
	case <-captureStarted:
	case <-time.After(3 * time.Second):
		t.Fatal("capture did not continue after the request ended")
	}
	close(finishCapture)
	select {
	case <-captureStore.failed:
	case <-time.After(3 * time.Second):
		t.Fatal("expected the archive response and the outcome write to fail")
	}

	if w := post(f.h.CaptureJobWorkspace, key, choice); w.Code < 500 {
		t.Fatalf("a failed completion write returned %d %s", w.Code, w.Body)
	}
	var captured api.CaptureSandboxJobWorkspaceResponse
	w := post(f.h.CaptureJobWorkspace, key, choice)
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &captured) != nil || captured.SnapshotID != snapshotID {
		t.Fatalf("workspace capture = %d %s", w.Code, w.Body)
	}
	// A submission retry uses the already captured revision, even when the
	// file changes again before there is capacity for the new job.
	submit := api.SubmitSandboxJobWorkspaceRerunRequest{SandboxJobWorkspaceRerunRequest: choice, SnapshotID: captured.SnapshotID}
	otherCapture := f.store.snapshots[0]
	otherCapture.ID = uuid.NewString()
	otherCapture.StorageKey = agentstore.SandboxSnapshotKey(account, otherCapture.ID)
	f.store.snapshots = append(f.store.snapshots, otherCapture)
	wrong := submit
	wrong.SnapshotID = otherCapture.ID
	if w := post(f.h.SubmitWorkspaceRerun, key, wrong); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a different receipt from the same session was admitted: %d %s", w.Code, w.Body)
	}
	wrong = submit
	wrong.Workdir = "/workspace/another-directory"
	if w := post(f.h.SubmitWorkspaceRerun, key, wrong); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a different directory reused the capture receipt: %d %s", w.Code, w.Body)
	}
	f.store.err = &agentstore.LimitError{Limit: "AgentRunQueuedPerAccount", Max: 1, Observed: 1}
	if w := post(f.h.SubmitWorkspaceRerun, key, submit); w.Code < 400 {
		t.Fatalf("expected failed first admission, got %d %s", w.Code, w.Body)
	}
	f.store.err = nil
	// The checkout can expire before the longer-lived capture is submitted.
	captureStore.expiredCheckout.Store(true)
	if err := os.WriteFile(filepath.Join(source, "edited.txt"), []byte("edited two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w = post(f.h.SubmitWorkspaceRerun, key, submit)
	var child api.SandboxJob
	if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &child) != nil || child.ID == origin ||
		child.RerunOf != origin || child.SourceSnapshot == nil || child.SourceSnapshot.ID != snapshotID ||
		child.SourceSnapshot.SHA256 != fmt.Sprintf("%x", sha256.Sum256(archive.Bytes())) || child.TemplateBuildID != buildID ||
		len(child.Secrets) != 0 || child.Repository != "" {
		t.Fatalf("edited child = %d %s", w.Code, w.Body)
	}
	stored, err := jobs.SandboxJob(context.Background(), account, child.ID)
	if err != nil || !reflect.DeepEqual(stored.Request.Command, original.Request.Command) ||
		stored.Request.Artifact != original.Request.Artifact || stored.Request.TimeoutSeconds != 45 ||
		stored.Request.WorkspaceSource == nil || *stored.Request.WorkspaceSource != choice.SandboxJobWorkspaceSource ||
		stored.Request.WorkspaceCheckout == nil || *stored.Request.WorkspaceCheckout != checkout ||
		stored.Request.WorkspaceStartSnapshotID != startingSnapshotID ||
		stored.Request.EffectiveNetwork.Mode != api.SandboxNetworkNone {
		t.Fatalf("edited job inputs = %+v, %v", stored.Request, err)
	}
	old, err := jobs.SandboxJob(context.Background(), account, origin)
	if err != nil || !reflect.DeepEqual(old, original) {
		t.Fatalf("original job changed: %+v, %v", old, err)
	}
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := workspacearchive.Extract(bytes.NewReader(archive.Bytes()), root, 1<<20, 10); err != nil {
		t.Fatal(err)
	}
	if body, err := root.ReadFile("edited.txt"); err != nil || string(body) != "edited one\n" {
		t.Fatalf("rerun snapshot content = %q, %v", body, err)
	}

	f.store.sessions[1].State = agentstore.SandboxClosed
	w = post(f.h.CaptureJobWorkspace, key, choice)
	if w.Code != http.StatusCreated || json.Unmarshal(w.Body.Bytes(), &captured) != nil || captured.SnapshotID != snapshotID || captures.Load() != 1 {
		t.Fatalf("capture replay = %d %s, %d captures", w.Code, w.Body, captures.Load())
	}
	w = post(f.h.SubmitWorkspaceRerun, key, submit)
	var replay api.SandboxJob
	if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &replay) != nil || replay.ID != child.ID || len(f.store.sessions) != 2 {
		t.Fatalf("submission replay = %d %s, sessions %d", w.Code, w.Body, len(f.store.sessions))
	}
	changed := submit
	changed.Workdir = "/workspace/different"
	if w := post(f.h.SubmitWorkspaceRerun, key, changed); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a changed directory reused a job key: %d %s", w.Code, w.Body)
	}
	changed.Workdir, changed.SandboxID = workdir, "81dd6dc3-1968-40a2-a1e2-2067c0bc26d7"
	w = post(f.h.SubmitWorkspaceRerun, "different-source", changed)
	var problem api.Problem
	if w.Code != http.StatusNotFound || json.Unmarshal(w.Body.Bytes(), &problem) != nil || problem.Code != api.CodeSandboxSnapshotNotFound {
		t.Fatalf("a snapshot from another session was admitted: %d %s", w.Code, w.Body)
	}
}

type workspaceCaptureOutcomeFault struct {
	sandboxes.WorkspaceCaptureStore
	failed           chan struct{}
	failedCompletion atomic.Bool
	lostMarkerReply  atomic.Bool
	expiredCheckout  atomic.Bool
}

func (s *workspaceCaptureOutcomeFault) PutIdempotent(ctx context.Context, accountID, key string, status int, body []byte) error {
	if status == http.StatusCreated && s.failedCompletion.CompareAndSwap(false, true) {
		return errors.New("workspace capture completion write failed")
	}
	err := s.WorkspaceCaptureStore.PutIdempotent(ctx, accountID, key, status, body)
	if err == nil && status == http.StatusAccepted && strings.HasPrefix(key, "sandbox workspace dispatch\n") && s.lostMarkerReply.CompareAndSwap(false, true) {
		return errors.New("workspace capture marker response was lost")
	}
	return err
}

func (s *workspaceCaptureOutcomeFault) ReplaceIdempotentResponse(ctx context.Context, account, key string, status int, body []byte, nextStatus int, nextBody []byte) (bool, error) {
	if nextStatus >= 400 {
		select {
		case s.failed <- struct{}{}:
		default:
		}
		return false, errors.New("workspace capture outcome write failed")
	}
	return s.WorkspaceCaptureStore.ReplaceIdempotentResponse(ctx, account, key, status, body, nextStatus, nextBody)
}

func (s *workspaceCaptureOutcomeFault) GetIdempotent(ctx context.Context, account, key string) (int, []byte, error) {
	if s.expiredCheckout.Load() && strings.HasPrefix(key, agentstore.SandboxCheckoutReceiptPrefix) {
		return 0, nil, state.ErrNotFound
	}
	return s.WorkspaceCaptureStore.GetIdempotent(ctx, account, key)
}
