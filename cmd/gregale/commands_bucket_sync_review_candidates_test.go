package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestBucketSyncReviewsStagedCandidatesOffline(t *testing.T) {
	const readyKey, modifiedKey, unchangedKey, missingKey = "nested/ready", "modified", "unchanged", "missing"
	const etag = `"reviewed"`
	bucket := uuid.NewString()
	bodies := map[string]string{readyKey: "saved", modifiedKey: "original", unchangedKey: "", missingKey: "lost"}
	var reads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/apps/demo/buckets/"+bucket+"/signed-url":
			var request api.ObjectSignRequest
			err := json.NewDecoder(r.Body).Decode(&request)
			if err != nil || request.Key != readyKey && request.Key != modifiedKey ||
				request.IfMatch != etag || request.Method != http.MethodGet {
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
			if key != readyKey && key != modifiedKey || r.Header.Get("If-Match") != etag {
				t.Error("unexpected recovery read", r.URL)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			reads.Add(1)
			w.Header().Set("ETag", etag)
			_, _ = io.WriteString(w, bodies[key])
		default:
			t.Error("unexpected review fixture request", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	stdout, stderr := captureBucketSyncPullCLI(t, server.URL)
	bundle := t.TempDir()
	original, copied, candidates := filepath.Join(bundle, "original"), filepath.Join(bundle, "copied"), filepath.Join(bundle, "candidates")
	plan := bucketSyncPlan{App: "demo", Bucket: bucket, Direction: "pull", Directory: original}
	receipt := bucketSyncRestoreReceipt{Version: bucketSyncRestoreReceiptVersion}
	fingerprint := func(body string) bucketSyncFileFingerprint {
		digest := sha256.Sum256([]byte(body))
		return bucketSyncFileFingerprint{SizeBytes: int64(len(body)), SHA256: hex.EncodeToString(digest[:])}
	}
	for _, key := range []string{missingKey, modifiedKey, readyKey, unchangedKey} {
		expected := fingerprint(bodies[key])
		plan.Entries = append(plan.Entries, bucketSyncEntry{
			Key: key, Path: key, Action: "would_download",
			Remote: &bucketSyncRemoteObject{ETag: etag, SizeBytes: expected.SizeBytes},
		})
		receipt.Files = append(receipt.Files, bucketSyncLocalFile{Path: key, SizeBytes: expected.SizeBytes, SHA256: expected.SHA256})
	}
	planPath, receiptPath, reviewPath := filepath.Join(bundle, "restore.json"), filepath.Join(bundle, "receipt.json"), filepath.Join(bundle, "review.json")
	if err := saveBucketSyncPlan(context.Background(), server.URL, planPath, &plan); err != nil {
		t.Fatal(err)
	}
	_, digest, err := readSavedBucketSyncPlan(planPath)
	if err != nil {
		t.Fatal(err)
	}
	receipt.PlanSHA256 = digest
	if err := writeNewPrivateJSONFile(receiptPath, receipt); err != nil {
		t.Fatal(err)
	}
	write := func(dir, key, body string) {
		t.Helper()
		name := filepath.Join(dir, filepath.FromSlash(key))
		if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	localBodies := map[string]string{readyKey: "long local edit", modifiedKey: "local123", unchangedKey: ""}
	for key, body := range localBodies {
		write(copied, key, body)
	}
	stage := []string{"bucket", "sync", "apply", planPath, "--confirm", "--receipt", receiptPath, "--directory", copied,
		"--stage-changed", candidates, "--progress", "ndjson", "--json"}
	report := runBucketSyncPullReport(t, stdout, stderr, stage, 0)
	if reads.Load() != 2 || report.Entries[1].Status != "staged" || report.Entries[2].Status != "staged" {
		t.Fatalf("did not stage both candidates %+v", report)
	}

	server.Close()
	state := filepath.Join(bundle, "no-cli-state")
	t.Setenv("XDG_STATE_HOME", state)
	t.Setenv("GREGALE_API_URL", "http://127.0.0.1:1")
	t.Setenv("GREGALE_TOKEN", "")
	const tampered = "modified"
	write(candidates, modifiedKey, tampered)
	args := []string{"bucket", "sync", "review-candidates", planPath, "--receipt", receiptPath, "--directory", copied,
		"--candidates", candidates, "--json"}
	review := func(command []string) bucketSyncCandidateReview {
		t.Helper()
		stdout.Reset()
		stderr.Reset()
		if code := run(command); code != 1 {
			t.Fatalf("offline review exited %d. stdout %s, stderr %s", code, stdout, stderr)
		}
		var report bucketSyncCandidateReview
		if err := json.Unmarshal(stdout.Bytes(), &report); err != nil {
			t.Fatalf("invalid review output %s (%v)", stdout, err)
		}
		return report
	}
	got := review(append(slices.Clone(args), "--out", reviewPath))
	var saved bucketSyncCandidateReview
	data, err := os.ReadFile(reviewPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &saved); err != nil || !reflect.DeepEqual(got, saved) ||
		saved.PlanSHA256 != digest || saved.Ready != 1 || saved.NeedsAttention != 2 || len(saved.Entries) != 4 {
		t.Fatalf("unexpected saved review %+v (%v)", saved, err)
	}
	wantStatus := map[string]string{readyKey: "ready", modifiedKey: "candidate_changed", unchangedKey: "unchanged", missingKey: "local_missing"}
	for _, entry := range saved.Entries {
		if entry.Status != wantStatus[entry.Path] || entry.Expected != fingerprint(bodies[entry.Path]) {
			t.Fatalf("unexpected review entry %+v", entry)
		}
		if body, exists := localBodies[entry.Path]; exists {
			if entry.Local.Fingerprint == nil || *entry.Local.Fingerprint != fingerprint(body) {
				t.Fatalf("incorrect local fingerprint %+v", entry.Local)
			}
		} else if entry.Local.Fingerprint != nil {
			t.Fatalf("recorded a fingerprint for a missing file %+v", entry.Local)
		}
		if entry.Path == readyKey || entry.Path == modifiedKey {
			body := bodies[entry.Path]
			if entry.Path == modifiedKey {
				body = tampered
			}
			if entry.Candidate.Fingerprint == nil || *entry.Candidate.Fingerprint != fingerprint(body) {
				t.Fatalf("incorrect candidate fingerprint %+v", entry.Candidate)
			}
		}
	}
	modified := filepath.Join(candidates, modifiedKey)
	if err := os.Remove(modified); err != nil {
		t.Fatal(err)
	}
	if entry := review(args).Entries[1]; entry.Status != "candidate_missing" || entry.Candidate.Fingerprint != nil {
		t.Fatalf("missing candidate produced %+v", entry)
	}
	if err := os.Symlink(filepath.Join(candidates, filepath.FromSlash(readyKey)), modified); err != nil {
		t.Fatal(err)
	}
	if entry := review(args).Entries[1]; entry.Status != "unreadable" || entry.Candidate.Fingerprint != nil {
		t.Fatalf("unsafe candidate produced %+v", entry)
	}
	for _, path := range []string{state, original, filepath.Join(copied, missingKey)} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("review created %q (%v)", path, err)
		}
	}
}
