package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestBucketObjectsListCLIPreservesKeysAndCursor(t *testing.T) {
	const prefix, cursor = "目录 +%/", " opaque+%=/末页 "
	bucket := uuid.NewString()
	modified := time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC)
	first := api.BucketObjectPage{
		Items:      []api.BucketObject{{Key: prefix + "quarter one +%.pdf", ETag: `"abc"`, SizeBytes: 42, LastModified: modified}},
		NextCursor: cursor,
	}
	second := api.BucketObjectPage{
		Items: []api.BucketObject{{Key: prefix + "café 空格 +%.png", ETag: `"def"`, SizeBytes: 128, LastModified: modified.Add(time.Second)}},
	}
	var lists, catalogs atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer listing-test-token" {
			t.Error("listing used an unexpected method or credential", r.Method)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		switch r.URL.Path {
		case "/v1/apps/demo/buckets":
			catalogs.Add(1)
			_ = json.NewEncoder(w).Encode(api.ObjectBucketList{Items: []api.ObjectBucket{{ID: bucket, Name: "reports"}}})
		case "/v1/apps/demo/buckets/" + bucket + "/objects":
			lists.Add(1)
			q := r.URL.Query()
			if q.Get("prefix") != prefix || q.Get("limit") != "1" {
				t.Error("wrong object listing query", r.URL.RawQuery)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			switch q.Get("cursor") {
			case "":
				_ = json.NewEncoder(w).Encode(first)
			case cursor:
				_ = json.NewEncoder(w).Encode(second)
			default:
				t.Error("cursor changed in transit", q.Get("cursor"))
				w.WriteHeader(http.StatusBadRequest)
			}
		default:
			t.Error("wrong object listing route", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("GREGALE_TOKEN", "listing-test-token")
	var out bytes.Buffer
	previousOut, previousJSON := osStdout, jsonOutput
	osStdout, jsonOutput = &out, false
	t.Cleanup(func() { osStdout, jsonOutput = previousOut, previousJSON })
	list := func(bucketRef string, extra ...string) api.BucketObjectPage {
		t.Helper()
		out.Reset()
		args := append([]string{"bucket", "objects", "list", "demo", bucketRef, "--json", "--prefix", prefix, "--limit", "1"}, extra...)
		if code := run(args); code != 0 {
			t.Fatal("object listing failed", code, out.String())
		}
		var page api.BucketObjectPage
		if err := json.Unmarshal(out.Bytes(), &page); err != nil {
			t.Fatal("invalid listing JSON", err, out.String())
		}
		return page
	}
	got := list(bucket)
	if !reflect.DeepEqual(got, first) || lists.Load() != 1 || catalogs.Load() != 0 {
		t.Fatal("first call changed the page or fetched additional results", got, lists.Load(), catalogs.Load())
	}
	if got := list("reports", "--cursor", got.NextCursor); !reflect.DeepEqual(got, second) || lists.Load() != 2 || catalogs.Load() != 1 {
		t.Fatal("second call did not return the exact next page", got, lists.Load(), catalogs.Load())
	}
}

func TestBucketObjectsListBoundsAndTextOutput(t *testing.T) {
	bucket := uuid.NewString()
	base := []string{"list", "demo", bucket}
	if o, err := parseBucketObjects(base); err != nil || o.limit != 100 || o.cursor != "" || o.prefix != "" {
		t.Fatal("wrong default listing options", o, err)
	}
	for _, flags := range [][]string{
		{"--limit", "0"}, {"--limit", "1001"},
		{"--prefix", strings.Repeat("界", 342)}, {"--prefix", "\xff"},
		{"--cursor", strings.Repeat("x", api.MaxObjectS3ListCursorBytes+1)},
		{"additional"},
	} {
		if _, err := parseBucketObjects(append(base, flags...)); err == nil {
			t.Fatal("admitted invalid listing options", flags[0])
		}
	}
	var out bytes.Buffer
	modified := time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC)
	page := api.BucketObjectPage{Items: []api.BucketObject{{Key: "line\nbreak\t目录 +%", SizeBytes: 12, LastModified: modified, ETag: "tag"}}, NextCursor: "opaque +%"}
	if err := renderBucketObjects(&out, page); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"line\nbreak\t目录 +%"`, "12", "2026-12-06T08:00:00Z", `"tag"`, `Next cursor: "opaque +%"`} {
		if !strings.Contains(out.String(), want) {
			t.Fatal("listing text omits", want, out.String())
		}
	}
	out.Reset()
	if err := renderBucketObjects(&out, api.BucketObjectPage{}); err != nil || out.String() != "No objects on this page.\n" {
		t.Fatal("wrong empty listing", out.String(), err)
	}
}
