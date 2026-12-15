package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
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

func TestBucketSyncRepairsMissingDownloads(t *testing.T) {
	const (
		normalRead = iota
		unavailableRead
		differentBytes
		localArrival
		purgedVersion
	)
	for _, tc := range []struct {
		name, detail, finalBody, verifyStatus string
		mode                                  int32
		receipt, retry, changedLocal          bool
	}{
		{name: "only the missing file", finalBody: "saved", verifyStatus: "verified"},
		{name: "original digest survives retry", mode: differentBytes, detail: "original restore SHA-256", verifyStatus: "missing"},
		{name: "destination appears during repair", mode: localArrival, detail: "local destination conflicts", finalBody: "local", verifyStatus: "changed"},
		{name: "pinned version is purged", mode: purgedVersion, detail: "remote object changed", verifyStatus: "missing"},
		{name: "receipt repairs the missing file in a copy", receipt: true, finalBody: "saved", verifyStatus: "verified"},
		{name: "receipt repair resumes after a failed read", receipt: true, retry: true, finalBody: "saved", verifyStatus: "verified"},
		{name: "receipt repair preserves a changed file", receipt: true, changedLocal: true, detail: "local path differs", finalBody: "local", verifyStatus: "changed"},
		{name: "receipt repair rejects different bytes", receipt: true, retry: true, mode: differentBytes, detail: "original restore SHA-256", verifyStatus: "missing"},
		{name: "receipt repair reports a purged version", receipt: true, mode: purgedVersion, detail: "remote object changed", verifyStatus: "missing"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const etag, targetKey, keptKey = `"reviewed"`, "restore", "keep"
			bucket := uuid.NewString()
			bucketPath := "/v1/apps/demo/buckets/" + bucket
			destination := t.TempDir()
			target := filepath.Join(destination, targetKey)
			bodies := map[string]string{targetKey: "saved", keptKey: "other"}
			cutoff := time.Date(2024, 11, 2, 18, 0, 0, 0, time.UTC)
			versions := map[string]string{}
			if tc.mode == purgedVersion {
				versions[targetKey], versions[keptKey] = uuid.NewString(), uuid.NewString()
			}
			var mode, targetReads, keptReads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == bucketPath+"/objects" && len(versions) == 0:
					page := api.BucketObjectPage{}
					for key, body := range bodies {
						page.Items = append(page.Items, api.BucketObject{Key: key, ETag: etag, SizeBytes: int64(len(body))})
					}
					_ = json.NewEncoder(w).Encode(page)
				case r.Method == http.MethodGet && r.URL.Path == bucketPath+"/objects/versions" && len(versions) != 0:
					page := api.ObjectVersionList{}
					for _, key := range []string{keptKey, targetKey} {
						page.Items = append(page.Items, api.ObjectVersion{Key: key, VersionID: versions[key], ETag: etag,
							SizeBytes: int64(len(bodies[key])), LastModified: cutoff})
					}
					_ = json.NewEncoder(w).Encode(page)
				case r.Method == http.MethodPost && r.URL.Path == bucketPath+"/signed-url":
					var request api.ObjectSignRequest
					err := json.NewDecoder(r.Body).Decode(&request)
					wantMatch := etag
					if len(versions) != 0 {
						wantMatch = ""
					}
					if _, exists := bodies[request.Key]; err != nil || !exists || request.Method != http.MethodGet ||
						request.VersionID != versions[request.Key] || request.IfMatch != wantMatch {
						t.Errorf("unexpected signing request %+v (%v)", request, err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					signed := api.ObjectSignedRequest{
						URL: "http://" + r.Host + "/read/" + request.Key, Method: http.MethodGet, ExpiresAt: time.Now().Add(time.Minute),
					}
					if wantMatch != "" {
						signed.Headers = map[string]string{"If-Match": wantMatch}
					}
					_ = json.NewEncoder(w).Encode(signed)
				case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/read/"):
					key := strings.TrimPrefix(r.URL.Path, "/read/")
					body, ok := bodies[key]
					if !ok || len(versions) == 0 && r.Header.Get("If-Match") != etag {
						t.Error("unexpected data read", key, r.Header)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					if key == targetKey {
						targetReads.Add(1)
						switch mode.Load() {
						case unavailableRead:
							w.WriteHeader(http.StatusServiceUnavailable)
							return
						case differentBytes:
							body = "wrong"
						case localArrival:
							if err := os.WriteFile(target, []byte("local"), 0600); err != nil {
								t.Error(err)
							}
						case purgedVersion:
							w.WriteHeader(http.StatusNotFound)
							return
						}
					} else {
						keptReads.Add(1)
					}
					w.Header().Set("ETag", etag)
					if id := versions[key]; id != "" {
						w.Header().Set("X-Amz-Version-Id", id)
					}
					_, _ = io.WriteString(w, body)
				default:
					t.Error("unexpected repair request", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			stdout, stderr := captureBucketSyncPullCLI(t, server.URL)
			planPath := filepath.Join(t.TempDir(), "restore.json")
			plan := []string{"bucket", "sync", "plan", "demo", bucket, destination, "--direction", "pull", "--out", planPath, "--json"}
			if len(versions) != 0 {
				plan = append(plan, "--as-of", cutoff.Format(time.RFC3339))
			}
			if code := run(plan); code != 0 {
				t.Fatalf("plan exited %d. stdout %s, stderr %s", code, stdout, stderr)
			}
			apply := []string{"bucket", "sync", "apply", planPath, "--confirm", "--progress", "ndjson", "--json"}
			runBucketSyncPullReport(t, stdout, stderr, apply, 0)
			resume := append(slices.Clone(apply), "--resume")
			repair := append(slices.Clone(resume), "--repair-missing")
			verify := []string{"bucket", "sync", "verify", planPath, "--json"}
			repairTarget, copied, receiptPath := target, "", ""
			if tc.receipt {
				receiptPath = filepath.Join(filepath.Dir(planPath), "restore.receipt.json")
				stdout.Reset()
				stderr.Reset()
				if code := run(append(slices.Clone(verify), "--export-receipt", receiptPath)); code != 0 {
					t.Fatalf("could not export receipt: exit %d, stdout %s, stderr %s", code, stdout, stderr)
				}
				copied = filepath.Join(t.TempDir(), "copied-restore")
				if err := os.CopyFS(copied, os.DirFS(destination)); err != nil {
					t.Fatal(err)
				}
				repairTarget = filepath.Join(copied, targetKey)
				t.Setenv("XDG_STATE_HOME", t.TempDir())
				repair = append(slices.Clone(apply), "--repair-missing", "--receipt", receiptPath, "--directory", copied)
				resume = append(slices.Clone(repair), "--resume")
				verify = append(verify, "--receipt", receiptPath, "--directory", copied)
			}
			wantReads := int32(2)
			if tc.changedLocal {
				if err := os.WriteFile(repairTarget, []byte("local"), 0600); err != nil {
					t.Fatal(err)
				}
				wantReads = 1
			} else if err := os.Remove(repairTarget); err != nil {
				t.Fatal(err)
			}
			if !tc.receipt {
				runBucketSyncPullReport(t, stdout, stderr, resume, 0)
				if _, err := os.Lstat(repairTarget); !os.IsNotExist(err) || targetReads.Load() != 1 || keptReads.Load() != 1 {
					t.Fatalf("ordinary resume touched the restored files. Reads %d/%d, stat %v", targetReads.Load(), keptReads.Load(), err)
				}
			}
			if tc.retry || tc.mode == differentBytes {
				mode.Store(unavailableRead)
				attempt := runBucketSyncPullReport(t, stdout, stderr, repair, 1)
				if entry := attempt.Entries[1]; entry.Key != targetKey || entry.Status != "failed" {
					t.Fatalf("expected a failed repair %+v", entry)
				}
				repair = resume
				wantReads++
				if tc.receipt {
					otherDir := filepath.Join(filepath.Dir(copied), "other-restore")
					wrong := append(slices.Clone(resume), "--directory", otherDir)
					if code := run(wrong); code != 1 || targetReads.Load() != 2 || keptReads.Load() != 1 {
						t.Fatalf("resume reused a checkpoint for a different directory. Exit %d, reads %d/%d", code, targetReads.Load(), keptReads.Load())
					}
					if _, err := os.Lstat(otherDir); !os.IsNotExist(err) {
						t.Fatalf("resume created an unrelated restore directory: %v", err)
					}
				}
			}
			mode.Store(tc.mode)
			wantCode, wantStatus := 0, "completed"
			if tc.mode != normalRead || tc.changedLocal {
				wantCode, wantStatus = 1, "conflict"
			}
			report := runBucketSyncPullReport(t, stdout, stderr, repair, wantCode)
			if tc.receipt && report.Entries[0].Status != "skipped" {
				t.Fatalf("did not keep the verified local file %+v", report.Entries[0])
			}
			if entry := report.Entries[1]; entry.Key != targetKey || entry.Version != versions[targetKey] ||
				entry.Status != wantStatus || !strings.Contains(entry.Detail, tc.detail) {
				t.Fatalf("unexpected repair result %+v", entry)
			}
			if targetReads.Load() != wantReads || keptReads.Load() != 1 {
				t.Fatalf("read counts %d/%d, want %d/1", targetReads.Load(), keptReads.Load(), wantReads)
			}
			body, err := os.ReadFile(repairTarget)
			if tc.finalBody == "" && !os.IsNotExist(err) || tc.finalBody != "" && (err != nil || string(body) != tc.finalBody) {
				t.Fatalf("unexpected local repair result %q, %v", body, err)
			}
			t.Setenv("GREGALE_API_URL", "http://127.0.0.1:1")
			t.Setenv("GREGALE_TOKEN", "")
			stdout.Reset()
			stderr.Reset()
			if code := run(verify); code != wantCode {
				t.Fatalf("offline verify exited %d. stdout %s, stderr %s", code, stdout, stderr)
			}
			var verification bucketSyncRestoreVerification
			if err := json.Unmarshal(stdout.Bytes(), &verification); err != nil || verification.Verified != (wantCode == 0) ||
				len(verification.Entries) != 2 || verification.Entries[0].Status != "verified" ||
				verification.Entries[1].Key != targetKey || verification.Entries[1].Status != tc.verifyStatus {
				t.Fatalf("unexpected offline verification %+v (%v)", verification, err)
			}
		})
	}
}
