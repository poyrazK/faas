package main_test

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestBucketBackupScheduledRunResumesAndChecksFreshness(t *testing.T) {
	const first, second, third = "docs/first", "docs/second", "docs/third"
	const etag = `"current"`
	bucket := uuid.NewString()
	var listings, firstReads atomic.Int32
	var failSecond, expanded atomic.Bool
	failSecond.Store(true)
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "/v1/apps/demo/buckets/" + bucket
		switch {
		case r.Method == http.MethodGet && r.URL.Path == base+"/objects":
			listings.Add(1)
			if r.URL.Query().Get("prefix") != "docs/" {
				t.Error("source list omitted the configured prefix")
			}
			page := api.BucketObjectPage{Items: []api.BucketObject{
				{Key: first, SizeBytes: 4, ETag: etag}, {Key: second, SizeBytes: 4, ETag: etag},
			}}
			if expanded.Load() {
				page.Items = append(page.Items, api.BucketObject{Key: third, SizeBytes: 4, ETag: etag})
			}
			_ = json.NewEncoder(w).Encode(page)
		case r.Method == http.MethodPost && r.URL.Path == base+"/objects/sync-head":
			api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such API route"))
		case r.Method == http.MethodPost && r.URL.Path == base+"/signed-url":
			var request api.ObjectSignRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil ||
				!(request.Method == http.MethodGet && request.IfMatch == etag && request.ChecksumMode == "ENABLED" ||
					request.Method == http.MethodHead && request.IfMatch == "") {
				t.Errorf("scheduled run did not pin the source ETag: %+v (%v)", request, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			headers := map[string]string{}
			if request.Method == http.MethodGet {
				headers["If-Match"] = etag
			}
			_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{
				Method: request.Method, URL: "http://" + r.Host + "/payload?key=" + url.QueryEscape(request.Key),
				Headers: headers, ExpiresAt: time.Now().Add(time.Minute),
			})
		case r.Method == http.MethodHead && r.URL.Path == "/payload":
			w.Header().Set("ETag", etag)
			w.Header().Set("Content-Length", "4")
			w.Header().Set("Content-Type", "text/plain")
		case r.Method == http.MethodGet && r.URL.Path == "/payload":
			if r.Header.Get("If-Match") != etag || r.Header.Get("Authorization") != "" {
				t.Error("unexpected source payload credentials or ETag")
			}
			switch r.URL.Query().Get("key") {
			case first:
				firstReads.Add(1)
			case second:
				if failSecond.Load() {
					w.WriteHeader(http.StatusPreconditionFailed)
					return
				}
			case third:
				if !expanded.Load() {
					t.Error("unexpected third object before the new run")
				}
			default:
				t.Error("unexpected object key")
			}
			w.Header().Set("ETag", etag)
			_, _ = io.WriteString(w, "data")
		default:
			t.Errorf("unexpected source request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	t.Cleanup(source.Close)
	target, _ := serveBucketBackupTestStore(t)
	oldTransport := http.DefaultTransport
	http.DefaultTransport = target.Client().Transport
	t.Cleanup(func() { http.DefaultTransport = oldTransport })
	t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")
	t.Setenv("GREGALE_API_URL", source.URL)
	t.Setenv("GREGALE_TOKEN", "gregale-test-token")
	t.Setenv("GREGALE_BACKUP_ACCESS_KEY_ID", "backup-test-key")
	t.Setenv("GREGALE_BACKUP_SECRET_ACCESS_KEY", "backup-test-secret")
	t.Setenv("GREGALE_BACKUP_SESSION_TOKEN", "")
	firstRun, secondRun := uuid.NewString(), uuid.NewString()
	t.Setenv("GREGALE_RUN_ID", firstRun)

	options := []string{"--endpoint", target.URL, "--region", "test", "--destination", "backups"}
	run := append([]string{"bucket", "backup", "run", "nightly-docs", "demo", bucket, "--prefix", "docs/"}, options...)
	status := append([]string{"bucket", "backup", "status", "nightly-docs", "--json"}, options...)
	if code, _, stderr := runCLI(t, run...); code == 0 || !strings.Contains(stderr, "remote object changed") {
		t.Fatalf("failed backup run did not report the source conflict: %d %s", code, stderr)
	}
	if code, stdout, stderr := runCLI(t, append(slices.Clone(status), "--max-age", "24h")...); code != 1 ||
		!strings.Contains(stdout, `"status": "missing"`) {
		t.Fatalf("partial backup appears verified: %d %s %s", code, stdout, stderr)
	}

	failSecond.Store(false)
	// A new key appeared, but a retry must use the original remote snapshot.
	expanded.Store(true)
	firstReceipt := testBucketBackupRunResult(t, run)
	if firstReceipt.RunID != firstRun || firstReceipt.Objects != 2 || listings.Load() != 1 || firstReads.Load() != 1 {
		t.Fatalf("retry changed the snapshot or repeated a verified source read: %+v (%d lists, %d reads)",
			firstReceipt, listings.Load(), firstReads.Load())
	}
	t.Setenv("GREGALE_RUN_ID", secondRun)
	secondReceipt := testBucketBackupRunResult(t, run)
	if secondReceipt.RunID != secondRun || secondReceipt.ID == firstReceipt.ID || secondReceipt.Objects != 3 || listings.Load() != 2 {
		t.Fatalf("new job occurrence did not get its own backup: %+v", secondReceipt)
	}

	source.Close()
	t.Setenv("GREGALE_RUN_ID", firstRun)
	if receipt := testBucketBackupRunResult(t, run); receipt != firstReceipt {
		t.Fatalf("completed run was not idempotent: %+v vs %+v", receipt, firstReceipt)
	}
	t.Setenv("GREGALE_TOKEN", "")
	for _, tc := range []struct {
		age, verdict string
		exit         int
	}{{"24h", "fresh", 0}, {"1ns", "stale", 1}} {
		code, stdout, stderr := runCLI(t, append(slices.Clone(status), "--max-age", tc.age)...)
		var report struct {
			Status string                     `json:"status"`
			Latest bucketBackupTestRunReceipt `json:"latest"`
		}
		if err := json.Unmarshal([]byte(stdout), &report); err != nil || code != tc.exit ||
			report.Status != tc.verdict || report.Latest != secondReceipt {
			t.Fatalf("freshness check %s restored an older receipt or returned the wrong result: %d %s %s (%v)",
				tc.age, code, stdout, stderr, err)
		}
	}
}

type bucketBackupTestRunReceipt struct {
	ID              string `json:"backup_id"`
	RunID           string `json:"run_id"`
	SHA256          string `json:"manifest_sha256"`
	ManifestVersion string `json:"manifest_version_id"`
	Objects         int    `json:"object_count"`
}

func testBucketBackupRunResult(t *testing.T, args []string) bucketBackupTestRunReceipt {
	t.Helper()
	code, stdout, stderr := runCLI(t, append(slices.Clone(args), "--json")...)
	var receipt bucketBackupTestRunReceipt
	if err := json.Unmarshal([]byte(stdout), &receipt); err != nil || code != 0 ||
		receipt.ID == "" || len(receipt.SHA256) != 64 {
		t.Fatalf("could not complete backup run: %d %s %s (%v)", code, stdout, stderr, err)
	}
	return receipt
}
