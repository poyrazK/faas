package sandboxes_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/sandboxes"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

func TestSandboxJobPatchReadsPinnedSources(t *testing.T) {
	const sourceSession = "21bf5f01-0dbd-4208-a155-524a59de1120"
	const editedID = "072f7cce-a7cb-43ab-bdca-8c8e06a4ce23"
	const baseID = "c2bfd783-f9f7-44a9-a4c9-1892b1262696"
	const childID = "e813fbf4-9b35-4fc3-9922-3f9cb094dd15"
	for _, snapshotBase := range []bool{false, true} {
		name := "repository commit"
		if snapshotBase {
			name = "workspace snapshot"
		}
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			store, err := storage.NewLocalStorageBackend(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			f.h.Files = store
			put := func(id string, raw []byte) *api.SandboxSnapshot {
				t.Helper()
				key := agentstore.SandboxSnapshotKey(account, id)
				if err := store.Put(t.Context(), key, bytes.NewReader(raw)); err != nil {
					t.Fatal(err)
				}
				digest := fmt.Sprintf("%x", sha256.Sum256(raw))
				f.store.snapshots = append(f.store.snapshots, agentstore.SandboxSnapshot{ID: id, AccountID: account,
					SandboxID: sourceSession, State: agentstore.SandboxSnapshotReady, StorageKey: key, Bytes: int64(len(raw)), SHA256: digest,
					ExpiresAt: f.now.Add(time.Hour)})
				return &api.SandboxSnapshot{ID: id, SHA256: digest, Bytes: int64(len(raw))}
			}
			parent := agentstore.SandboxJob{ID: jobID, AccountID: account}
			if snapshotBase {
				parent.Request.SnapshotID = baseID
				parent.Request.SourceSnapshot = put(baseID, jobPatchFixtureArchive(t, "", "baseline\n"))
			} else {
				parent.Request.SandboxCheckoutRequest = api.SandboxCheckoutRequest{Repository: "octocat/private", Ref: "moving-branch", InstallationID: 123}
				parent.Progress.Checkout = &api.SandboxCheckout{
					SandboxID: "48918f98-5139-4e3a-9712-9da8a1b89ee9", Workdir: "/workspace/checkout-original/repo-wrapper",
					Repository: "octocat/private", CommitSHA: checkoutSHA,
				}
			}
			baseArchive := jobPatchFixtureArchive(t, "repo-wrapper", "baseline\n")
			var fetches int
			f.h.OpenCheckout = func(_ context.Context, acct state.Account, req api.SandboxCheckoutRequest, _ int64) (sandboxes.CheckoutArchive, *api.Problem) {
				fetches++
				if acct.ID != account || req.Ref != checkoutSHA || req.Repository != "octocat/private" || req.InstallationID != 123 {
					t.Errorf("patch fetched the wrong Git revision: %+v", req)
				}
				return checkoutSource(baseArchive), nil
			}
			edited := jobPatchFixtureArchive(t, "", "retained edit\n")
			child := agentstore.SandboxJob{ID: childID, AccountID: account, State: api.SandboxJobSucceeded}
			child.Request.RerunOf = parent.ID
			workdir := "/workspace"
			if snapshotBase {
				child.Request.WorkspaceStartSnapshotID = baseID
			} else {
				workdir = "/workspace/checkout-debug/repo-wrapper"
				child.Request.WorkspaceCheckout = &api.SandboxCheckout{SandboxID: sourceSession, Workdir: workdir,
					Repository: "octocat/private", CommitSHA: checkoutSHA}
			}
			child.Request.WorkspaceSource = &api.SandboxJobWorkspaceSource{SandboxID: sourceSession, Workdir: workdir}
			child.Request.SnapshotID = editedID
			child.Request.SourceSnapshot = put(editedID, edited)
			jobs := &sandboxJobFixtureStore{sessions: f.store, job: child, history: []sandboxJobFixtureEntry{{job: parent}}}
			f.h.Jobs = jobs
			get := func() *httptest.ResponseRecorder {
				r := httptest.NewRequest(http.MethodGet, "/v1/sandbox-jobs/"+childID+"/patch", nil)
				r.SetPathValue("id", childID)
				w := httptest.NewRecorder()
				f.h.ReadJobPatch(w, r, pro())
				return w
			}
			var response api.SandboxJobPatch
			w := get()
			if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &response) != nil ||
				response.JobID != childID || response.ParentJobID != parent.ID || response.SourceSnapshotID != editedID ||
				response.SourceSHA256 != child.Request.SourceSnapshot.SHA256 || !response.Complete || response.ChangedFiles != 1 ||
				!strings.Contains(response.Patch, "-baseline\n+retained edit\n") {
				t.Fatalf("patch response = %d %s", w.Code, w.Body)
			}
			if snapshotBase {
				if response.BaseSnapshotID != baseID || response.BaseCommit != "" || fetches != 0 {
					t.Fatalf("snapshot baseline receipt = %+v, fetches %d", response, fetches)
				}
			} else if response.BaseCommit != checkoutSHA || response.BaseSnapshotID != "" || fetches != 1 {
				t.Fatalf("commit baseline receipt = %+v, fetches %d", response, fetches)
			}

			child.Request.WorkspaceSource.Workdir = workdir + "/nested"
			w = get()
			var problem api.Problem
			if w.Code != http.StatusConflict || json.Unmarshal(w.Body.Bytes(), &problem) != nil ||
				problem.Code != "sandbox_job_patch_root_mismatch" {
				t.Fatalf("nested capture result = %d %s", w.Code, w.Body)
			}
			child.Request.WorkspaceSource.Workdir = workdir
			if snapshotBase {
				jobs.job.Request.WorkspaceStartSnapshotID = editedID
				w = get()
				if w.Code != http.StatusConflict {
					t.Fatalf("unrelated snapshot baseline = %d %s", w.Code, w.Body)
				}
				jobs.job.Request.WorkspaceStartSnapshotID = ""
				w = get()
				if w.Code != http.StatusConflict {
					t.Fatalf("unknown starting snapshot = %d %s", w.Code, w.Body)
				}
				f.store.sessions = []agentstore.Sandbox{{ID: sourceSession, AccountID: account, WorkspaceSnapshotID: baseID}}
				w = get()
				if w.Code != http.StatusOK {
					t.Fatalf("older capture with known session = %d %s", w.Code, w.Body)
				}
				jobs.job.Request.WorkspaceStartSnapshotID = baseID
			} else {
				jobs.job.Request.WorkspaceCheckout = nil
				w = get()
				if w.Code != http.StatusConflict || fetches != 1 {
					t.Fatalf("unverified checkout result = %d %s, baseline reads = %d", w.Code, w.Body, fetches)
				}
				jobs.job.Request.WorkspaceCheckout = child.Request.WorkspaceCheckout
			}

			// A different gzip timestamp leaves the tar contents intact but
			// does not match the receipt. The route must not publish any diff.
			edited[4] ^= 1
			if err := store.Put(t.Context(), agentstore.SandboxSnapshotKey(account, editedID), bytes.NewReader(edited)); err != nil {
				t.Fatal(err)
			}
			w = get()
			if w.Code != http.StatusUnprocessableEntity || json.Unmarshal(w.Body.Bytes(), &problem) != nil ||
				problem.Code != "sandbox_job_patch_archive_invalid" || strings.Contains(w.Body.String(), "retained edit") {
				t.Fatalf("corrupt archive result = %d %s", w.Code, w.Body)
			}
		})
	}
}

func jobPatchFixtureArchive(t *testing.T, wrapper, content string) []byte {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, wrapper)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "edit.txt"), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	if err := workspacearchive.Create(&archive, root, 1<<20, 10); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}
