package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestBucketSyncStagesChangedRestoreFiles(t *testing.T) {
	for _, tc := range []struct {
		name, detail string
		occupied     bool
		wrongBytes   bool
		unavailable  bool
		symlink      bool
	}{
		{name: "only the changed regular file"},
		{name: "occupied candidate", occupied: true, detail: "local destination conflicts"},
		{name: "wrong bytes", wrongBytes: true, detail: "original restore SHA-256"},
		{name: "unavailable revision", unavailable: true, detail: "remote object changed"},
		{name: "unsafe source", symlink: true, detail: "local path is not a stable regular file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const changedKey, matchingKey, missingKey, etag = "nested/changed", "matching", "missing", `"reviewed"`
			bodies := map[string]string{changedKey: "saved", matchingKey: "same", missingKey: "absent"}
			bucket := uuid.NewString()
			bucketPath := "/v1/apps/demo/buckets/" + bucket
			var staging atomic.Bool
			var reads, changedReads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == bucketPath+"/objects":
					page := api.BucketObjectPage{}
					for key, body := range bodies {
						page.Items = append(page.Items, api.BucketObject{Key: key, ETag: etag, SizeBytes: int64(len(body))})
					}
					_ = json.NewEncoder(w).Encode(page)
				case r.Method == http.MethodPost && r.URL.Path == bucketPath+"/signed-url":
					var request api.ObjectSignRequest
					err := json.NewDecoder(r.Body).Decode(&request)
					if _, ok := bodies[request.Key]; err != nil || !ok || request.IfMatch != etag || request.Method != http.MethodGet ||
						staging.Load() && (request.Key != changedKey || tc.occupied || tc.symlink) {
						t.Errorf("unexpected signing request %+v (%v)", request, err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{
						URL: "http://" + r.Host + "/read?key=" + url.QueryEscape(request.Key), Method: http.MethodGet,
						Headers: map[string]string{"If-Match": etag}, ExpiresAt: time.Now().Add(time.Minute),
					})
				case r.Method == http.MethodGet && r.URL.Path == "/read":
					key := r.URL.Query().Get("key")
					body, ok := bodies[key]
					if !ok || r.Header.Get("If-Match") != etag {
						t.Error("unexpected data request", r.URL)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					reads.Add(1)
					if key == changedKey {
						changedReads.Add(1)
						if staging.Load() && tc.wrongBytes {
							body = "wrong"
						}
						if staging.Load() && tc.unavailable {
							w.WriteHeader(http.StatusPreconditionFailed)
							return
						}
					}
					w.Header().Set("ETag", etag)
					_, _ = io.WriteString(w, body)
				default:
					t.Error("unexpected stage request", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()

			stdout, stderr := captureBucketSyncPullCLI(t, server.URL)
			original := t.TempDir()
			planPath := filepath.Join(t.TempDir(), "restore.json")
			receiptPath := filepath.Join(filepath.Dir(planPath), "restore.receipt.json")
			planArgs := []string{"bucket", "sync", "plan", "demo", bucket, original, "--direction", "pull", "--out", planPath, "--json"}
			if code := run(planArgs); code != 0 {
				t.Fatalf("plan exited %d. stdout %s, stderr %s", code, stdout, stderr)
			}
			apply := []string{"bucket", "sync", "apply", planPath, "--confirm", "--progress", "ndjson", "--json"}
			runBucketSyncPullReport(t, stdout, stderr, apply, 0)
			if code := run([]string{"bucket", "sync", "verify", planPath, "--export-receipt", receiptPath}); code != 0 {
				t.Fatalf("receipt export exited %d. stdout %s, stderr %s", code, stdout, stderr)
			}
			workspace := t.TempDir()
			copyDir, candidateDir := filepath.Join(workspace, "copied"), filepath.Join(workspace, "candidates")
			if err := os.CopyFS(copyDir, os.DirFS(original)); err != nil {
				t.Fatal(err)
			}
			changed := filepath.Join(copyDir, filepath.FromSlash(changedKey))
			if err := os.WriteFile(changed, []byte("local"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Join(copyDir, missingKey)); err != nil {
				t.Fatal(err)
			}
			if tc.symlink {
				if err := os.Remove(changed); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(filepath.Join(copyDir, matchingKey), changed); err != nil {
					t.Fatal(err)
				}
			}
			candidate := filepath.Join(candidateDir, filepath.FromSlash(changedKey))
			if tc.occupied {
				if err := os.MkdirAll(filepath.Dir(candidate), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(candidate, []byte(bodies[changedKey]), 0600); err != nil {
					t.Fatal(err)
				}
			}
			t.Setenv("XDG_STATE_HOME", t.TempDir())
			staging.Store(true)
			args := append(slices.Clone(apply), "--receipt", receiptPath, "--directory", copyDir, "--stage-changed", candidateDir)
			wantCode, wantStatus := 0, "staged"
			wantReads := int32(4)
			if tc.detail != "" {
				wantCode, wantStatus = 1, "conflict"
			}
			if tc.occupied || tc.symlink {
				wantReads = 3
			}
			for _, command := range [][]string{args, append(slices.Clone(args), "--resume")} {
				report := runBucketSyncPullReport(t, stdout, stderr, command, wantCode)
				resolved, err := filepath.EvalSymlinks(candidateDir)
				if err != nil || report.CandidateDirectory != resolved || len(report.Entries) != 3 {
					t.Fatalf("unexpected staging report %+v (%v)", report, err)
				}
				for _, entry := range report.Entries {
					if entry.Path == changedKey {
						if entry.Status != wantStatus || !strings.Contains(entry.Detail, tc.detail) {
							t.Fatalf("unexpected changed-file result %+v", entry)
						}
					} else if entry.Status != "skipped" {
						t.Fatalf("staged an unchanged or missing file %+v", entry)
					}
				}
				if wantCode != 0 {
					break
				}
			}
			if reads.Load() != wantReads || changedReads.Load() != wantReads-2 {
				t.Fatalf("unexpected data fetch counts total=%d changed=%d", reads.Load(), changedReads.Load())
			}
			if tc.symlink {
				if linked, err := os.Readlink(changed); err != nil || linked != filepath.Join(copyDir, matchingKey) {
					t.Fatalf("local link changed to %q (%v)", linked, err)
				}
			} else if body, err := os.ReadFile(changed); err != nil || string(body) != "local" {
				t.Fatalf("original local edit changed to %q (%v)", body, err)
			}
			for _, key := range []string{matchingKey, missingKey} {
				if _, err := os.Lstat(filepath.Join(candidateDir, key)); !os.IsNotExist(err) {
					t.Fatalf("unexpected candidate for %s (%v)", key, err)
				}
			}
			if wantCode == 0 || tc.occupied {
				plan, digest, err := readSavedBucketSyncPlan(planPath)
				if err != nil {
					t.Fatal(err)
				}
				checksums, err := readBucketSyncRestoreReceipt(receiptPath, plan, digest)
				if err != nil {
					t.Fatal(err)
				}
				dir, err := os.OpenRoot(candidateDir)
				if err != nil {
					t.Fatal(err)
				}
				defer dir.Close()
				local := bucketSyncLocalFile{Path: changedKey, SizeBytes: int64(len(bodies[changedKey])), SHA256: checksums[changedKey]}
				if err := verifyBucketSyncRestoredFile(context.Background(), dir, local); err != nil {
					t.Fatalf("candidate differs from receipt: %v", err)
				}
			} else if _, err := os.Lstat(candidate); !os.IsNotExist(err) {
				t.Fatalf("published a failed candidate (%v)", err)
			}
		})
	}
}

func TestBucketSyncStageChangedRejectsOverlappingDirectories(t *testing.T) {
	parent := t.TempDir()
	restore := filepath.Join(parent, "restore")
	if err := os.Mkdir(restore, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(parent, "alias")
	if err := os.Symlink(restore, alias); err != nil {
		t.Fatal(err)
	}
	for _, candidate := range []string{restore, parent, filepath.Join(restore, "candidates"), filepath.Join(alias, "candidates")} {
		if _, err := resolveBucketSyncCandidateDirectory(restore, candidate); err == nil {
			t.Errorf("accepted overlapping recovery directory %q", candidate)
		}
	}
}
