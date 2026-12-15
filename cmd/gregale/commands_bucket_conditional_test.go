package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 955
func TestBucketConditionalUploadDispatch(t *testing.T) {
	for _, c := range []api.ObjectWriteConditions{{IfMatch: `"old"`}, {IfNoneMatch: "*"}} {
		t.Run(c.IfMatch+c.IfNoneMatch, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Header().Set("ETag", `"new"`) }))
			defer server.Close()
			path := filepath.Join(t.TempDir(), "input")
			if err := os.WriteFile(path, []byte("abc"), 0600); err != nil {
				t.Fatal(err)
			}
			fixture := &transferFixture{url: server.URL}
			out, err := runBucketTransfer(context.Background(), fixture, bucketTransferOptions{action: "upload", app: "demo", bucket: uuid.NewString(), key: "key", path: path, conditions: c})
			if err != nil || out.Status != "completed" || fixture.request.IfMatch != c.IfMatch || fixture.request.IfNoneMatch != c.IfNoneMatch {
				t.Fatal("CLI dropped write condition", err, out)
			}
			if err := os.WriteFile(path, []byte("large"), 0600); err != nil {
				t.Fatal(err)
			}
			fixture.calls = 0
			if _, err := runBucketTransfer(t.Context(), fixture, bucketTransferOptions{action: "upload", app: "demo", bucket: uuid.NewString(), key: "key", path: path, conditions: c}); err == nil || fixture.calls != 0 || fixture.multipart {
				t.Fatal("conditional write silently became unconditional multipart", err, fixture.calls)
			}
		})
	}
}

// adr: 955
func TestBucketConditionalUploadFlags(t *testing.T) {
	base := []string{"upload", "demo", uuid.NewString(), "key", "input"}
	for _, tc := range []struct {
		flags []string
		valid bool
	}{
		{[]string{"--if-match", `"old"`}, true}, {[]string{"--if-none-match", "*"}, true},
		{[]string{"--if-match", `"old"`, "--if-none-match", "*"}, false},
		{[]string{"--if-none-match", `"etag"`}, false},
		{[]string{"--if-match", ""}, false}, {[]string{"--if-none-match", ""}, false},
		{[]string{"--if-match", "bad\nheader"}, false},
		{[]string{"--if-none-match", "*", "--resume", uuid.NewString()}, true},
	} {
		if _, err := parseBucketTransfer(append(append([]string{}, base...), tc.flags...)); (err == nil) != tc.valid {
			t.Fatal(tc, err)
		}
	}
}

func TestBucketConditionalMultipartResumesAfterCompetingWrite(t *testing.T) {
	const oldETag, winnerETag = `"original"`, `"winner"`
	const app, key, multipartBody, winnerBody = "demo", "report", "first!", "new"
	bucket := uuid.NewString()
	catalog := "/v1/apps/" + app + "/buckets"
	collection := catalog + "/" + bucket + "/multipart-uploads"
	session := api.ObjectMultipartUpload{
		ID: uuid.NewString(), Key: key, ContentType: "application/octet-stream", State: "active",
		SizeBytes: int64(len(multipartBody)), PartSizeBytes: 3, PartCount: 2, ExpiresAt: time.Now().Add(time.Hour),
	}
	upload := collection + "/" + session.ID
	destinationETag, destinationBody := oldETag, "original contents"
	pausing := true
	var mu sync.Mutex
	var creates, reads, lists, completions int
	var parts [2][]byte
	var writes [2]int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == catalog:
			_ = json.NewEncoder(w).Encode(api.ObjectBucketList{Enabled: true, MaxSinglePutBytes: 3, MaxUploadBytes: 32,
				Items: []api.ObjectBucket{{ID: bucket, ConditionalMultipart: true}},
			})
		case r.Method == http.MethodPost && r.URL.Path == collection:
			var req api.CreateObjectMultipartUploadRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Key != key || req.IfMatch != oldETag || req.IfNoneMatch != "" || req.SizeBytes != session.SizeBytes {
				t.Error("wrong multipart write condition", req, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			creates++
			session.IfMatch = req.IfMatch
			_ = json.NewEncoder(w).Encode(session)
		case r.Method == http.MethodGet && r.URL.Path == upload:
			reads++
			_ = json.NewEncoder(w).Encode(session)
		case r.Method == http.MethodGet && r.URL.Path == upload+"/parts":
			lists++
			_ = json.NewEncoder(w).Encode(api.ObjectMultipartPartList{Items: []api.ObjectMultipartPart{
				{PartNumber: 1, SizeBytes: int64(len(parts[0])), ETag: `"1"`},
			}})
		case r.Method == http.MethodPost && (r.URL.Path == upload+"/parts/1/signed-url" || r.URL.Path == upload+"/parts/2/signed-url"):
			part := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, upload+"/parts/"), "/signed-url")
			if part == "2" && pausing {
				pausing = false
				api.WriteProblem(w, &api.Problem{Status: http.StatusServiceUnavailable, Code: "upload_paused"})
				return
			}
			_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{URL: "http://" + r.Host + "/part/" + part, Method: http.MethodPut, ExpiresAt: time.Now().Add(time.Minute)})
		case r.Method == http.MethodPut && (r.URL.Path == "/part/1" || r.URL.Path == "/part/2"):
			i := r.URL.Path[len(r.URL.Path)-1] - '1'
			body, err := io.ReadAll(r.Body)
			if err != nil {
				t.Error(err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			parts[i] = body
			writes[i]++
			w.Header().Set("ETag", `"`+r.URL.Path[len(r.URL.Path)-1:]+`"`)
		case r.Method == http.MethodPost && r.URL.Path == upload+"/complete":
			var req api.CompleteObjectMultipartUploadRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Parts) != 2 ||
				req.Parts[0].PartNumber != 1 || req.Parts[0].ETag != `"1"` || req.Parts[1].PartNumber != 2 || req.Parts[1].ETag != `"2"` ||
				string(parts[0])+string(parts[1]) != multipartBody {
				t.Error("completion changed the saved parts", req, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			completions++
			if completions == 1 {
				session.State = "completing_conditional"
				api.WriteProblem(w, &api.Problem{Status: http.StatusConflict, Code: "object_storage_conflict"})
				return
			}
			if session.IfMatch != destinationETag {
				session.State, session.CompletionErrorCode = "aborting", "precondition_failed"
				api.WriteProblem(w, &api.Problem{Status: http.StatusPreconditionFailed, Code: "object_storage_precondition_failed"})
				return
			}
			t.Error("stale session attempted to publish over the winning write")
			w.WriteHeader(http.StatusBadRequest)
		case r.Method == http.MethodPost && r.URL.Path == catalog+"/"+bucket+"/signed-url":
			var req api.ObjectSignRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Key != key || req.Method != http.MethodGet && req.Method != http.MethodPut {
				t.Error("incorrect sign request", req, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{URL: "http://" + r.Host + "/object", Method: req.Method, ExpiresAt: time.Now().Add(time.Minute)})
		case r.Method == http.MethodPut && r.URL.Path == "/object":
			body, err := io.ReadAll(r.Body)
			if err != nil || string(body) != winnerBody {
				t.Error("incorrect winning write", string(body), err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			destinationBody, destinationETag = string(body), winnerETag
			w.Header().Set("ETag", destinationETag)
		case r.Method == http.MethodGet && r.URL.Path == "/object":
			w.Header().Set("ETag", destinationETag)
			_, _ = io.WriteString(w, destinationBody)
		default:
			t.Error("unexpected transfer request", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	dir := t.TempDir()
	source, winner, downloaded := filepath.Join(dir, "source"), filepath.Join(dir, "winner"), filepath.Join(dir, "downloaded")
	for path, body := range map[string]string{source: multipartBody, winner: winnerBody} {
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	transfer := func(action, path string, flags ...string) (bucketTransferResult, error) {
		t.Helper()
		o, err := parseBucketTransfer(append([]string{action, app, bucket, key, path}, flags...))
		if err != nil {
			t.Fatal(err)
		}
		return runBucketTransfer(t.Context(), api.NewClient(server.URL, "fixture-token"), o)
	}
	first, err := transfer("upload", source, "--if-match", oldETag)
	if err == nil || first.Status != "pending" || first.UploadID != session.ID {
		t.Fatal("guarded upload did not pause", first, err)
	}
	path, err := bucketUploadCheckpointPath(server.URL, first.UploadID)
	if err != nil {
		t.Fatal(err)
	}
	if cp, err := loadBucketUploadCheckpoint(path); err != nil || cp.IfMatch != oldETag || cp.Parts[0].ETag != `"1"` {
		t.Fatal("checkpoint did not preserve condition and confirmed part", cp, err)
	}
	if out, err := transfer("upload", winner); err != nil || out.ETag != winnerETag {
		t.Fatal("competing write failed", out, err)
	}
	if _, err := transfer("upload", source, "--resume", first.UploadID, "--if-match", winnerETag); err == nil || !strings.Contains(err.Error(), "condition differs") {
		t.Fatal("resume accepted a changed guard", err)
	}
	var problem *api.APIError
	if out, err := transfer("upload", source, "--resume", first.UploadID, "--if-match", oldETag); out.Status != "pending" ||
		!errors.As(err, &problem) || problem.Problem.Code != "object_storage_conflict" || !strings.Contains(problem.Problem.Hint, "Resume the same upload") {
		t.Fatal("ambiguous completion was not resumable", out, err)
	}
	for range 2 {
		out, err := transfer("upload", source, "--resume", first.UploadID)
		if out.Status != "rejected" || out.UploadID != first.UploadID || !errors.As(err, &problem) ||
			problem.Problem.Status != http.StatusPreconditionFailed || !strings.Contains(problem.Problem.Hint, "Review the destination") {
			t.Fatal("definitive rejection was reported as resumable", out, err)
		}
	}
	if out, err := transfer("download", downloaded); err != nil || out.ETag != winnerETag {
		t.Fatal("could not download the winning write", out, err)
	}
	if body, err := os.ReadFile(downloaded); err != nil || string(body) != winnerBody {
		t.Fatal("the guarded upload replaced the winning bytes", string(body), err)
	}
	mu.Lock()
	defer mu.Unlock()
	if creates != 1 || reads != 3 || lists != 1 || completions != 2 || writes != [2]int{1, 1} {
		t.Fatal("unexpected multipart retries or side effects", creates, reads, lists, completions, writes)
	}
}
