package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestBucketSyncPlanCLIComparesTwoPagesWithoutWriting(t *testing.T) {
	const prefix, cursor = "reports/", " next +%/目录 "
	bucket := uuid.NewString()
	directory := t.TempDir()
	if err := os.Mkdir(filepath.Join(directory, "nested"), 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"a new +%.txt": "", "nested/b replace.txt": "new data", "nested/目录.txt": "abc",
	} {
		if err := os.WriteFile(filepath.Join(directory, filepath.FromSlash(name)), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for name, target := range map[string]string{
		"ignored dir": t.TempDir(), "ignored file": filepath.Join(directory, "nested", "目录.txt"),
	} {
		if err := os.Symlink(target, filepath.Join(directory, name)); err != nil {
			t.Fatal(err)
		}
	}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != http.MethodGet || r.URL.Path != "/v1/apps/demo/buckets/"+bucket+"/objects" {
			t.Error("plan made an unexpected request", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		q := r.URL.Query()
		if q.Get("prefix") != prefix || q.Get("limit") != "1000" {
			t.Error("plan listed a different prefix or page size", r.URL.RawQuery)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch q.Get("cursor") {
		case "":
			_ = json.NewEncoder(w).Encode(api.BucketObjectPage{
				Items: []api.BucketObject{{Key: prefix + "0 remote only.txt", ETag: `"other"`}}, NextCursor: cursor,
			})
		case cursor:
			_ = json.NewEncoder(w).Encode(api.BucketObjectPage{Items: []api.BucketObject{
				{Key: prefix + "nested/b replace.txt", SizeBytes: 1, ETag: `"previous"`},
				{Key: prefix + "nested/目录.txt", SizeBytes: 3, ETag: `"multipart-etag-3"`},
			}})
		default:
			t.Error("plan changed the opaque cursor", q.Get("cursor"))
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer server.Close()
	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("GREGALE_TOKEN", "sync-plan-test-token")
	var out bytes.Buffer
	previousOut, previousJSON := osStdout, jsonOutput
	osStdout, jsonOutput = &out, false
	t.Cleanup(func() { osStdout, jsonOutput = previousOut, previousJSON })
	if code := run([]string{"bucket", "sync", "plan", "demo", bucket, directory, "--prefix", "reports", "--json"}); code != 0 {
		t.Fatal("sync plan failed", code, out.String())
	}
	var got bucketSyncPlan
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal("invalid plan JSON", err, out.String())
	}
	want := bucketSyncPlan{
		App: "demo", Bucket: bucket, Directory: directory, Prefix: prefix,
		Entries: []bucketSyncEntry{
			{Key: prefix + "0 remote only.txt", Action: "remote_only", Remote: &bucketSyncRemoteObject{ETag: `"other"`}},
			{Key: prefix + "a new +%.txt", Action: "would_upload", Local: &bucketSyncLocalFile{Path: "a new +%.txt"}},
			{Key: prefix + "nested/b replace.txt", Action: "would_replace", Local: &bucketSyncLocalFile{Path: "nested/b replace.txt", SizeBytes: 8}, Remote: &bucketSyncRemoteObject{SizeBytes: 1, ETag: `"previous"`}},
			{Key: prefix + "nested/目录.txt", Action: "needs_verification", Local: &bucketSyncLocalFile{Path: "nested/目录.txt", SizeBytes: 3}, Remote: &bucketSyncRemoteObject{SizeBytes: 3, ETag: `"multipart-etag-3"`}},
		},
		Skipped: []bucketSyncSkipped{{Path: "ignored dir", Reason: "symlink"}, {Path: "ignored file", Reason: "symlink"}},
	}
	if !reflect.DeepEqual(got, want) || requests.Load() != 2 {
		t.Fatal("sync plan did not classify the complete listing in key order", requests.Load(), out.String())
	}
	out.Reset()
	if err := renderBucketSyncPlan(&out, got); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"remote only", "would upload", "would replace", "needs verification", `Skipped "ignored dir" (symlink)`} {
		if !strings.Contains(out.String(), text) {
			t.Fatal("plan text omits", text, out.String())
		}
	}
}

type bucketSyncTestLister struct {
	pages []api.BucketObjectPage
}

func (c *bucketSyncTestLister) ListBucketObjects(context.Context, string, string, string, string, int) (api.BucketObjectPage, error) {
	if len(c.pages) == 0 {
		return api.BucketObjectPage{}, errors.New("listing interrupted")
	}
	page := c.pages[0]
	c.pages = c.pages[1:]
	return page, nil
}

func TestBucketSyncPlanRejectsIncompleteInventory(t *testing.T) {
	const prefix = "reports/"
	first := api.BucketObjectPage{Items: []api.BucketObject{{Key: prefix + "report.txt"}}, NextCursor: "one"}
	for _, tc := range []struct {
		name, want string
		pages      []api.BucketObjectPage
	}{
		{"duplicate key", "duplicate key", []api.BucketObjectPage{first, {Items: first.Items}}},
		{"repeated cursor", "repeated a continuation cursor", []api.BucketObjectPage{first, {NextCursor: "two"}, {NextCursor: "one"}}},
		{"missing page", "listing interrupted", []api.BucketObjectPage{first}},
		{"outside prefix", "invalid object", []api.BucketObjectPage{{Items: []api.BucketObject{{Key: "reports-old/other.txt"}}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			plan, err := planBucketSync(t.Context(), &bucketSyncTestLister{pages: tc.pages}, bucketSyncOptions{directory: t.TempDir(), prefix: prefix})
			if err == nil || !strings.Contains(err.Error(), tc.want) || len(plan.Entries) != 0 {
				t.Fatal("incomplete listing produced a plan", plan, err)
			}
		})
	}
}
