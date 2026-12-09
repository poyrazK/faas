package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestBucketSyncApplyStagingBudgetAndResume(t *testing.T) {
	const first, second, oversized = "a", "b", "c"
	files := map[string]string{first: "abcd", second: "efgh", oversized: "ijklmno"}
	bucket := uuid.NewString()
	catalog := "/v1/apps/demo/buckets"
	bucketPath := catalog + "/" + bucket
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	started, entered := make(chan string, len(files)), make(chan string, len(files))
	release := make(chan struct{})
	var mu sync.Mutex
	signed := make(map[string]int)
	var reads int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == bucketPath+"/objects":
			_ = json.NewEncoder(w).Encode(api.BucketObjectPage{Items: []api.BucketObject{}})
		case r.Method == http.MethodGet && r.URL.Path == catalog:
			mu.Lock()
			reads++
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(api.ObjectBucketList{Enabled: true, MaxSinglePutBytes: 8, MaxUploadBytes: 32})
		case r.Method == http.MethodPost && r.URL.Path == bucketPath+"/signed-url":
			var req api.ObjectSignRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.IfNoneMatch != "*" || req.Method != http.MethodPut {
				t.Error("unexpected signing request", req, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			signed[req.Key]++
			if signed[req.Key] != 1 {
				t.Error("apply signed a completed file again", req.Key)
			}
			mu.Unlock()
			select {
			case started <- req.Key:
			case <-ctx.Done():
				return
			}
			_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{
				URL: "http://" + r.Host + "/provider?key=" + req.Key, Method: http.MethodPut,
				Headers: map[string]string{"If-None-Match": "*"}, ExpiresAt: time.Now().Add(time.Minute),
			})
		case r.Method == http.MethodPut && r.URL.Path == "/provider":
			key := r.URL.Query().Get("key")
			body, err := io.ReadAll(r.Body)
			if err != nil || r.Header.Get("If-None-Match") != "*" || len(body) == 0 || string(body) != files[key] {
				t.Error("unexpected upload content or guard", key, string(body), err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			select {
			case entered <- key:
			case <-ctx.Done():
				return
			}
			select {
			case <-release:
				w.Header().Set("ETag", `"stored"`)
			case <-r.Context().Done():
			case <-ctx.Done():
			}
		default:
			t.Error("unexpected sync request", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer func() {
		cancel()
		server.Close()
	}()
	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("GREGALE_TOKEN", "sync-staging-fixture-token")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	source := t.TempDir()
	for key, body := range files {
		if err := os.WriteFile(filepath.Join(source, key), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(t.TempDir(), "plan.json")
	var out bytes.Buffer
	previous := osStdout
	osStdout = &out
	t.Cleanup(func() { osStdout = previous })
	if code := run([]string{"bucket", "sync", "plan", "demo", bucket, source, "--out", file, "--json"}); code != 0 {
		t.Fatal("could not create plan", code, out.String())
	}
	command := []string{"bucket", "sync", "apply", file, "--confirm", "--parallel", "2", "--json"}
	out.Reset()
	exited := make(chan struct{})
	var code int
	go func() {
		defer close(exited)
		code = run(append(slices.Clone(command), "--max-staging-bytes", "6B"))
	}()
	defer func() {
		cancel()
		<-exited
	}()
	var active string
	select {
	case active = <-started:
	case <-exited:
		t.Fatal("apply stopped before signing an eligible file", code, out.String())
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if active == oversized {
		t.Fatal("oversized file reached signing")
	}
	select {
	case key := <-entered:
		if key != active {
			t.Fatalf("unexpected staged file %q while %q held the budget", key, active)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	select {
	case key := <-started:
		t.Fatalf("file %q signed before %q released its staging reservation", key, active)
	case <-time.After(100 * time.Millisecond):
	}
	close(release)
	select {
	case <-exited:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	checkReport := func(wantCode int, oversizedStatus string) {
		t.Helper()
		if code != wantCode {
			t.Fatal("unexpected apply exit", code, out.String())
		}
		var report bucketSyncApplyReport
		if err := json.Unmarshal(out.Bytes(), &report); err != nil {
			t.Fatal(err, out.String())
		}
		got := make(map[string]string)
		for _, result := range report.Entries {
			got[result.Key] = result.Status
		}
		want := map[string]string{first: "completed", second: "completed", oversized: oversizedStatus}
		if !reflect.DeepEqual(got, want) {
			t.Fatal("unexpected staging outcomes", out.String())
		}
	}
	checkReport(1, bucketSyncStagingBudgetExceeded)
	mu.Lock()
	if signed[oversized] != 0 || reads != 1 {
		mu.Unlock()
		t.Fatal("budget rejection signed the oversized file or repeated catalog requests")
	}
	mu.Unlock()
	out.Reset()
	code = run(append(slices.Clone(command), "--resume", "--stream-multipart", "--max-staging-bytes", "8B"))
	checkReport(0, "completed")
	mu.Lock()
	defer mu.Unlock()
	want := map[string]int{first: 1, second: 1, oversized: 1}
	if !reflect.DeepEqual(signed, want) || reads != 2 {
		t.Fatal("resume did not preserve completed uploads", signed, reads)
	}
}

type bucketSyncStagingTestCatalog struct{ api.ObjectBucketList }

func (c bucketSyncStagingTestCatalog) ListObjectBuckets(context.Context, string) (api.ObjectBucketList, error) {
	return c.ObjectBucketList, nil
}

func TestBucketSyncStagingBudgetAccountsForMultipartPart(t *testing.T) {
	ctx := t.Context()
	c := bucketSyncStagingTestCatalog{api.ObjectBucketList{
		Enabled: true, MaxSinglePutBytes: 3, MaxUploadBytes: 32, MaxPartBytes: 3,
	}}
	budget := newBucketSyncStagingBudget(ctx, c, "demo", bucketSyncApplyOptions{stagingLimit: 8})
	var options bucketTransferOptions
	var tooLarge bucketStagingLimitError
	if _, err := budget.reserve(ctx, "", &options, bucketSyncLocalFile{SizeBytes: 6}); !errors.As(err, &tooLarge) || tooLarge.required != 9 {
		t.Fatal("multipart staging omitted its part reservation", err)
	}
	release, err := budget.reserve(ctx, "", &options, bucketSyncLocalFile{SizeBytes: 5})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if options.maxStagedPartBytes != 3 || budget.space.TryAcquire(1) {
		t.Fatal("multipart upload reserved fewer bytes than it can stage")
	}
	session := api.ObjectMultipartUpload{SizeBytes: 5, PartSizeBytes: 4, PartCount: 2}
	_, err = continueBucketMultipart(ctx, nil, options, nil, session, "", bucketUploadCheckpoint{}, nil)
	if !errors.As(err, &tooLarge) || tooLarge.required != 9 || tooLarge.allowed != 8 {
		t.Fatal("a larger negotiated part bypassed the staging reservation", err)
	}
}

func TestBucketSyncStagingBytes(t *testing.T) {
	if n, err := parseBucketSyncByteCount("8GiB"); err != nil || n != 8<<30 {
		t.Fatal("binary unit did not parse", n, err)
	}
	for _, bad := range []string{"", "0", "-1GiB", "1.5MiB", "9223372036854775807KiB"} {
		if n, err := parseBucketSyncByteCount(bad); err == nil {
			t.Errorf("accepted invalid staging budget %q as %d", bad, n)
		}
	}
}
