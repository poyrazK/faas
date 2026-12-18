package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestBucketSyncStreamsMultipartAndRejectsChangedParts(t *testing.T) {
	t.Run("file larger than budget", func(t *testing.T) {
		testBucketSyncStreamMultipart(t, false)
	})
	t.Run("in-place edit and resume", func(t *testing.T) {
		testBucketSyncStreamMultipart(t, true)
	})
}

func testBucketSyncStreamMultipart(t *testing.T, edit bool) {
	t.Helper()
	const key, body = "data.bin", "abcdefghi"
	const partSize = 3
	source := t.TempDir()
	filename := filepath.Join(source, key)
	if err := os.WriteFile(filename, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	bucket := uuid.NewString()
	catalog := "/v1/apps/demo/buckets"
	bucketPath := catalog + "/" + bucket
	collection := bucketPath + "/multipart-uploads"
	session := api.ObjectMultipartUpload{
		ID: uuid.NewString(), Key: key, SizeBytes: int64(len(body)), PartSizeBytes: partSize, PartCount: 3,
		State: "active", IfNoneMatch: "*", ContentType: "application/octet-stream", ExpiresAt: time.Now().Add(time.Hour),
	}
	upload := collection + "/" + session.ID
	partETag := func(part int) string { return fmt.Sprintf(`"part-%d"`, part) }
	var mu sync.Mutex
	var signed, sent []int
	var creates, completes int
	payloads := make(map[int]string)
	editAfterFirst := edit
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == bucketPath+"/objects":
			_ = json.NewEncoder(w).Encode(api.BucketObjectPage{Items: []api.BucketObject{}})
		case r.Method == http.MethodGet && r.URL.Path == catalog:
			_ = json.NewEncoder(w).Encode(api.ObjectBucketList{
				Enabled: true, MaxSinglePutBytes: partSize, MaxPartBytes: partSize, MaxUploadBytes: 32,
				Items: []api.ObjectBucket{{ID: bucket, ConditionalMultipart: true}},
			})
		case r.Method == http.MethodPost && r.URL.Path == collection:
			var req api.CreateObjectMultipartUploadRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Key != key || req.SizeBytes != int64(len(body)) || req.IfNoneMatch != "*" {
				t.Error("multipart request differs from the plan", req, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			creates++
			_ = json.NewEncoder(w).Encode(session)
		case r.Method == http.MethodGet && r.URL.Path == upload:
			_ = json.NewEncoder(w).Encode(session)
		case r.Method == http.MethodGet && r.URL.Path == upload+"/parts":
			page := api.ObjectMultipartPartList{Items: []api.ObjectMultipartPart{}}
			for i := 1; i <= int(session.PartCount); i++ {
				if part, ok := payloads[i]; ok {
					page.Items = append(page.Items, api.ObjectMultipartPart{PartNumber: int32(i), SizeBytes: int64(len(part)), ETag: partETag(i)})
				}
			}
			_ = json.NewEncoder(w).Encode(page)
		case r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, upload+"/parts/"):
			raw := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, upload+"/parts/"), "/signed-url")
			part, err := strconv.Atoi(raw)
			if err != nil || part < 1 || part > int(session.PartCount) {
				t.Error("unexpected part signing", r.URL.Path)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			signed = append(signed, part)
			_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{
				URL: "http://" + r.Host + "/part/" + raw, Method: http.MethodPut, ExpiresAt: time.Now().Add(time.Minute),
			})
		case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/part/"):
			part, err := strconv.Atoi(strings.TrimPrefix(r.URL.Path, "/part/"))
			if err != nil || part < 1 || part > int(session.PartCount) {
				t.Error("unexpected part upload", r.URL.Path)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			data, err := io.ReadAll(r.Body)
			if err != nil || string(data) != body[(part-1)*partSize:part*partSize] {
				t.Error("upload sent bytes outside the saved plan", part, string(data), err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			sent = append(sent, part)
			payloads[part] = string(data)
			if editAfterFirst && part == 1 {
				editAfterFirst = false
				if err := os.WriteFile(filename, []byte("abcDEFghi"), 0600); err != nil {
					t.Error(err)
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
			}
			w.Header().Set("ETag", partETag(part))
		case r.Method == http.MethodPost && r.URL.Path == upload+"/complete":
			var req api.CompleteObjectMultipartUploadRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Parts) != int(session.PartCount) {
				t.Error("completion lacks planned parts", req, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			for i, part := range req.Parts {
				if part.PartNumber != int32(i+1) || part.ETag != partETag(i+1) || payloads[i+1] == "" {
					t.Error("completion refers to an unverified part", part)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
			}
			completes++
			session.State, session.ETag = "completed", `"stored"`
			_ = json.NewEncoder(w).Encode(session)
		default:
			t.Error("unexpected sync request", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("GREGALE_TOKEN", "sync-stream-fixture-token")
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	var out bytes.Buffer
	previous := osStdout
	osStdout = &out
	t.Cleanup(func() { osStdout = previous })
	plan := filepath.Join(t.TempDir(), "plan.json")
	if code := run([]string{"bucket", "sync", "plan", "demo", bucket, source, "--out", plan, "--json"}); code != 0 {
		t.Fatal("could not create plan", code, out.String())
	}
	command := []string{"bucket", "sync", "apply", plan, "--confirm", "--stream-multipart", "--max-staging-bytes", "3B", "--json"}
	apply := func(args []string, wantCode int, wantStatus string) {
		t.Helper()
		out.Reset()
		if code := run(args); code != wantCode {
			t.Fatal("unexpected apply exit", code, out.String())
		}
		var report bucketSyncApplyReport
		if err := json.Unmarshal(out.Bytes(), &report); err != nil || len(report.Entries) != 1 ||
			report.Entries[0].Status != wantStatus || report.Entries[0].UploadID != session.ID {
			t.Fatal("unexpected stream outcome", out.String(), err)
		}
		if wantStatus == "source_changed" && !report.Entries[0].Resumable {
			t.Fatal("edited source lost its multipart checkpoint", out.String())
		}
	}
	if edit {
		apply(command, 1, "source_changed")
		mu.Lock()
		onlyFirst := slices.Equal(signed, []int{1}) && slices.Equal(sent, []int{1}) && completes == 0
		mu.Unlock()
		if !onlyFirst {
			t.Fatal("stream signed a changed part or committed the upload")
		}
		if err := os.WriteFile(filename, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		command = append(command, "--resume")
	}
	apply(command, 0, "completed")
	mu.Lock()
	defer mu.Unlock()
	if creates != 1 || completes != 1 || !slices.Equal(signed, []int{1, 2, 3}) || !slices.Equal(sent, []int{1, 2, 3}) {
		t.Fatal("stream failed to preserve the multipart session and parts", creates, completes, signed, sent)
	}
}
