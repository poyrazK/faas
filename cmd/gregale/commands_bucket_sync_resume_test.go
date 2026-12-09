package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestBucketSyncResumeAfterProcessExit(t *testing.T) {
	const done, large, competing, next, lost = "a-done", "b-large", "c-competing", "d-next", "e-lost"
	const oldETag, firstETag, secondETag = `"old"`, `"part-1"`, `"part-2"`
	bucket, receiptID := uuid.NewString(), uuid.NewString()
	catalog := "/v1/apps/demo/buckets"
	bucketPath := catalog + "/" + bucket
	collection := bucketPath + "/multipart-uploads"
	session := api.ObjectMultipartUpload{
		ID: uuid.NewString(), Key: large, SizeBytes: 6, PartSizeBytes: 3, PartCount: 2,
		State: "active", IfNoneMatch: "*", ContentType: "application/octet-stream", ExpiresAt: time.Now().Add(time.Hour),
	}
	upload := collection + "/" + session.ID
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	initialRequests := make(chan string, 5)
	releaseDone, nextStarted := make(chan struct{}), make(chan struct{})
	var firstApply atomic.Bool
	firstApply.Store(true)
	holdInitialRequest := func(r *http.Request, key string, release <-chan struct{}) bool {
		select {
		case initialRequests <- key:
		case <-r.Context().Done():
			return false
		case <-ctx.Done():
			return false
		}
		select {
		case <-release:
			return true
		case <-r.Context().Done():
		case <-ctx.Done():
		}
		return false
	}
	var mu sync.Mutex
	objects := map[string]string{competing: "former-value"}
	etags := map[string]string{competing: oldETag}
	signed := make(map[string]int)
	var parts [2][]byte
	var writes [2]int
	var creates, lists, completes, receiptReads int
	receiptStatus := "pending"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		initial := firstApply.Load()
		if initial && r.Method == http.MethodPost && r.URL.Path == upload+"/parts/2/signed-url" {
			holdInitialRequest(r, large, nil)
			return
		}
		key := r.URL.Query().Get("key")
		if initial && r.Method == http.MethodPut && r.URL.Path == "/single" && key == done && !holdInitialRequest(r, done, releaseDone) {
			return
		}
		signingSingle := r.Method == http.MethodPost && r.URL.Path == bucketPath+"/signed-url"
		var sign api.ObjectSignRequest
		if signingSingle {
			if err := json.NewDecoder(r.Body).Decode(&sign); err != nil || sign.Method != http.MethodPut || sign.Key == large {
				t.Error("unexpected single PUT", sign, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if initial && sign.Key != done {
				holdInitialRequest(r, sign.Key, nil)
				return
			}
			if !initial && sign.Key == next {
				close(nextStarted)
			}
		}
		if r.Method == http.MethodPost && r.URL.Path == upload+"/complete" {
			// The second worker reaches next only after recording the conflict.
			// Hold the earlier multipart entry so they finish out of plan order.
			select {
			case <-nextStarted:
			case <-r.Context().Done():
				return
			case <-ctx.Done():
				return
			}
		}
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == bucketPath+"/objects":
			_ = json.NewEncoder(w).Encode(api.BucketObjectPage{Items: []api.BucketObject{
				{Key: competing, SizeBytes: int64(len(objects[competing])), ETag: etags[competing]},
			}})
		case r.Method == http.MethodGet && r.URL.Path == catalog:
			_ = json.NewEncoder(w).Encode(api.ObjectBucketList{
				Enabled: true, MaxSinglePutBytes: 3, MaxUploadBytes: 32, MaxPartBytes: 3,
				Items: []api.ObjectBucket{{ID: bucket, ConditionalMultipart: true}},
			})
		case r.Method == http.MethodPost && r.URL.Path == collection:
			var req api.CreateObjectMultipartUploadRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Key != large || req.SizeBytes != 6 || req.IfNoneMatch != "*" {
				t.Error("multipart upload differs from the plan", req, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			creates++
			_ = json.NewEncoder(w).Encode(session)
		case r.Method == http.MethodGet && r.URL.Path == upload:
			_ = json.NewEncoder(w).Encode(session)
		case r.Method == http.MethodGet && r.URL.Path == upload+"/parts":
			lists++
			_ = json.NewEncoder(w).Encode(api.ObjectMultipartPartList{Items: []api.ObjectMultipartPart{
				{PartNumber: 1, SizeBytes: int64(len(parts[0])), ETag: firstETag},
			}})
		case r.Method == http.MethodPost && (r.URL.Path == upload+"/parts/1/signed-url" || r.URL.Path == upload+"/parts/2/signed-url"):
			part := r.URL.Path[len(upload+"/parts/")]
			_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{
				URL: "http://" + r.Host + "/part/" + string(part), Method: http.MethodPut, ExpiresAt: time.Now().Add(time.Minute),
			})
		case r.Method == http.MethodPut && (r.URL.Path == "/part/1" || r.URL.Path == "/part/2"):
			i := r.URL.Path[len(r.URL.Path)-1] - '1'
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			parts[i], writes[i] = body, writes[i]+1
			w.Header().Set("ETag", [2]string{firstETag, secondETag}[i])
		case r.Method == http.MethodPost && r.URL.Path == upload+"/complete":
			var req api.CompleteObjectMultipartUploadRequest
			expected := []api.ObjectMultipartCompletedPart{{PartNumber: 1, ETag: firstETag}, {PartNumber: 2, ETag: secondETag}}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || !reflect.DeepEqual(req.Parts, expected) || string(parts[0])+string(parts[1]) != "abcdef" {
				t.Error("multipart completion did not reuse the expected parts", req, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			completes++
			session.State, session.ETag = "completed", `"multipart-completed"`
			_ = json.NewEncoder(w).Encode(session)
		case signingSingle:
			signed[sign.Key]++
			headers := map[string]string{"If-None-Match": sign.IfNoneMatch, "If-Match": sign.IfMatch}
			_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{
				URL: "http://" + r.Host + "/single?key=" + sign.Key, Method: http.MethodPut,
				Headers: headers, ExpiresAt: time.Now().Add(time.Minute), UploadID: receiptID,
			})
		case r.Method == http.MethodPut && r.URL.Path == "/single":
			if key == competing {
				if r.Header.Get("If-Match") != oldETag || etags[key] == oldETag {
					t.Error("replacement lacked the saved ETag", r.Header.Get("If-Match"), etags[key])
				}
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			body, err := io.ReadAll(r.Body)
			if err != nil || objects[key] != "" || r.Header.Get("If-None-Match") != "*" {
				t.Error("single PUT repeated or lost its guard", key, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			objects[key], etags[key] = string(body), `"written"`
			if key == lost {
				conn, _, err := w.(http.Hijacker).Hijack()
				if err != nil {
					t.Error(err)
					return
				}
				_ = conn.Close()
				return
			}
			w.Header().Set("ETag", etags[key])
		case r.Method == http.MethodGet && r.URL.Path == bucketPath+"/write-receipts/"+receiptID:
			receiptReads++
			_ = json.NewEncoder(w).Encode(api.ObjectWriteReceipt{
				ID: receiptID, BucketID: bucket, Key: lost, Bytes: int64(len(objects[lost])),
				Operation: "put", Status: receiptStatus, ETag: etags[lost],
			})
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
	t.Setenv("GREGALE_TOKEN", "sync-resume-fixture-token")
	stateHome, source := t.TempDir(), t.TempDir()
	t.Setenv("XDG_STATE_HOME", stateHome)
	for name, body := range map[string]string{done: "abc", large: "abcdef", competing: "new", next: "def", lost: "ghi"} {
		if err := os.WriteFile(filepath.Join(source, name), []byte(body), 0600); err != nil {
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
	command := []string{"bucket", "sync", "apply", file, "--confirm", "--json"}
	initial := append(slices.Clone(command), "--parallel", "4", "--max-staging-bytes", "18B")
	child := exec.CommandContext(ctx, os.Args[0], append([]string{"-test.run=^TestBucketSyncApplyProcess$", "--"}, initial...)...)
	child.Env = append(os.Environ(), "GREGALE_TEST_SYNC_STATE_HOME="+stateHome)
	var childOutput bytes.Buffer
	child.Stdout, child.Stderr = &childOutput, &childOutput
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	wait := make(chan error, 1)
	go func() { wait <- child.Wait() }()
	resume := append(slices.Clone(command), "--resume", "--parallel", "2", "--max-staging-bytes", "12B")
	waitForRequest := func() string {
		t.Helper()
		select {
		case key := <-initialRequests:
			return key
		case err := <-wait:
			t.Fatal("parallel apply stopped before all workers started", err, childOutput.String())
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		return ""
	}
	var active []string
	for range 4 {
		active = append(active, waitForRequest())
	}
	slices.Sort(active)
	if !slices.Equal(active, []string{done, large, competing, next}) {
		t.Fatal("apply did not start the first four files", active)
	}
	select {
	case key := <-initialRequests:
		t.Fatal("a fifth transfer started while all four workers were busy", key)
	case err := <-wait:
		t.Fatal("apply stopped before releasing the first worker", err, childOutput.String())
	case <-time.After(100 * time.Millisecond):
	}
	close(releaseDone)
	if key := waitForRequest(); key != lost {
		t.Fatal("the next file did not start after the first completed", key)
	}
	if code := run(resume); code == 0 {
		t.Fatal("a second process resumed a locked plan")
	}
	if err := child.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	<-wait
	firstApply.Store(false)
	mu.Lock()
	objects[competing], etags[competing] = "winning value", `"winner"`
	mu.Unlock()
	if code := run(command); code == 0 {
		t.Fatal("apply started over without --resume")
	}
	checkReport := func(lostStatus string) {
		t.Helper()
		out.Reset()
		if code := run(resume); code != 1 {
			t.Fatal("the competing write should remain a conflict", code, out.String())
		}
		var report bucketSyncApplyReport
		if err := json.Unmarshal(out.Bytes(), &report); err != nil {
			t.Fatal(err, out.String())
		}
		statuses := make(map[string]string)
		var order []string
		for _, result := range report.Entries {
			statuses[result.Key] = result.Status
			order = append(order, result.Key)
		}
		want := map[string]string{done: "completed", large: "completed", competing: "conflict", next: "completed", lost: lostStatus}
		if !reflect.DeepEqual(statuses, want) || !slices.Equal(order, []string{done, large, competing, next, lost}) {
			t.Fatal("unexpected resumed outcomes", out.String())
		}
	}
	checkReport("pending")
	checkReport("pending")
	mu.Lock()
	receiptStatus = "completed"
	mu.Unlock()
	checkReport("completed")
	mu.Lock()
	defer mu.Unlock()
	if creates != 1 || lists != 1 || completes != 1 || writes != [2]int{1, 1} || receiptReads != 2 ||
		!reflect.DeepEqual(signed, map[string]int{done: 1, competing: 1, next: 1, lost: 1}) ||
		objects[competing] != "winning value" || objects[next] != "def" || objects[lost] != "ghi" {
		t.Fatal("resume repeated work or lost a guarded write", creates, lists, completes, writes, receiptReads, signed, objects)
	}
}

func TestBucketSyncApplyProcess(t *testing.T) {
	stateHome := os.Getenv("GREGALE_TEST_SYNC_STATE_HOME")
	if stateHome == "" {
		return
	}
	t.Setenv("XDG_STATE_HOME", stateHome)
	for i, arg := range os.Args {
		if arg == "--" {
			if code := run(os.Args[i+1:]); code != 0 {
				t.Fatalf("CLI returned %d", code)
			}
			return
		}
	}
	t.Fatal("missing CLI arguments")
}
