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
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestBucketSyncAsOfAppliesReviewedRevisions(t *testing.T) {
	const prefix, tag = "reports/", `"listed"`
	cutoff := time.Date(2024, 11, 2, 18, 0, 0, 0, time.UTC)
	bucket := uuid.NewString()
	bucketPath := "/v1/apps/demo/buckets/" + bucket
	version := func(name string, at time.Time) api.ObjectVersion {
		return api.ObjectVersion{Key: prefix + name, VersionID: uuid.NewString(), ETag: tag, SizeBytes: 4, LastModified: at}
	}
	old := version("changed", cutoff)
	current := version("changed", cutoff.Add(time.Hour))
	replacedAfterPlan := version("changed", cutoff.Add(2*time.Hour))
	deleted := version("deleted", cutoff.Add(-time.Minute))
	deleted.DeleteMarker, deleted.ETag, deleted.SizeBytes = true, "", 0
	oldDeleted := version("deleted", cutoff.Add(-time.Hour))
	gone := version("gone", cutoff.Add(-time.Hour))
	wrong := version("wrong-version", cutoff.Add(-time.Hour))
	future := version("future", cutoff.Add(time.Hour))
	var mu sync.Mutex
	var pages int
	var signed, reads []string
	purged := false
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		encoder := json.NewEncoder(w)
		switch {
		case r.Method == http.MethodGet && r.URL.Path == bucketPath+"/objects/versions":
			pages++
			q := r.URL.Query()
			if q.Get("prefix") != prefix || q.Get("limit") != "1000" {
				t.Error("incorrect version listing scope", q)
			}
			switch q.Get("key_marker") {
			case "":
				_ = encoder.Encode(api.ObjectVersionList{
					Items: []api.ObjectVersion{current}, NextKeyMarker: current.Key, NextVersionIDMarker: current.VersionID,
				})
			case current.Key:
				if q.Get("version_id_marker") != current.VersionID {
					t.Error("version marker did not continue the same key", q)
				}
				_ = encoder.Encode(api.ObjectVersionList{
					Items: []api.ObjectVersion{deleted, old}, NextKeyMarker: deleted.Key, NextVersionIDMarker: deleted.VersionID,
				})
			case deleted.Key:
				if q.Get("version_id_marker") != deleted.VersionID {
					t.Error("delete marker did not continue the same key", q)
				}
				_ = encoder.Encode(api.ObjectVersionList{Items: []api.ObjectVersion{oldDeleted, future, gone, wrong}})
			default:
				t.Error("unexpected version cursor", q)
				w.WriteHeader(http.StatusBadRequest)
			}
		case r.Method == http.MethodPost && r.URL.Path == bucketPath+"/signed-url":
			var request api.ObjectSignRequest
			err := json.NewDecoder(r.Body).Decode(&request)
			signed = append(signed, request.VersionID)
			want, found := map[string]string{old.Key: old.VersionID, gone.Key: gone.VersionID, wrong.Key: wrong.VersionID}[request.Key]
			if err != nil || !found || want != request.VersionID || request.IfMatch != "" || request.Method != http.MethodGet {
				t.Errorf("read was not pinned to the reviewed revision: %+v (%v)", request, err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			_ = encoder.Encode(api.ObjectSignedRequest{
				URL: "http://" + r.Host + "/read?versionId=" + request.VersionID, Method: http.MethodGet, ExpiresAt: time.Now().Add(time.Minute),
			})
		case r.Method == http.MethodGet && r.URL.Path == "/read":
			id := r.URL.Query().Get("versionId")
			reads = append(reads, id)
			w.Header().Set("ETag", tag)
			switch id {
			case old.VersionID:
				w.Header().Set("X-Amz-Version-Id", id)
				_, _ = io.WriteString(w, "past")
			case gone.VersionID:
				if purged {
					w.WriteHeader(http.StatusNotFound)
					return
				}
				w.Header().Set("X-Amz-Version-Id", id)
				_, _ = io.WriteString(w, "gone")
			case wrong.VersionID:
				w.Header().Set("X-Amz-Version-Id", current.VersionID)
				_, _ = io.WriteString(w, "oops")
			default:
				t.Error("unexpected data read", id)
				w.WriteHeader(http.StatusBadRequest)
			}
		default:
			t.Errorf("unexpected history request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	stdout, stderr := captureBucketSyncPullCLI(t, server.URL)
	destination := t.TempDir()
	filename := filepath.Join(t.TempDir(), "restore.json")
	if code := run([]string{"bucket", "sync", "plan", "demo", bucket, destination, "--direction", "pull",
		"--prefix", prefix, "--as-of", "2024-11-02T20:00:00+02:00", "--out", filename, "--json"}); code != 0 {
		t.Fatalf("as-of plan exited %d. stdout %s, stderr %s", code, stdout, stderr)
	}
	plan, _, err := readSavedBucketSyncPlan(filename)
	if err != nil || plan.Version != bucketSyncHistoricalPullPlanVersion || !plan.AsOf.Equal(cutoff) || len(plan.Entries) != 4 {
		t.Fatalf("unexpected saved plan %+v (%v)", plan, err)
	}
	wanted := map[string]string{old.Key: old.VersionID, deleted.Key: deleted.VersionID, gone.Key: gone.VersionID, wrong.Key: wrong.VersionID}
	for _, entry := range plan.Entries {
		action := "would_download"
		if entry.Key == deleted.Key {
			action = "deleted_at_cutoff"
		}
		if entry.Action != action || entry.Remote.VersionID != wanted[entry.Key] {
			t.Fatalf("wrong revision at the cutoff %+v", entry)
		}
	}
	mu.Lock()
	current, purged = replacedAfterPlan, true
	mu.Unlock()
	args := []string{"bucket", "sync", "apply", filename, "--confirm", "--progress", "ndjson", "--json"}
	wantStatuses := map[string]string{old.Key: "completed", deleted.Key: "skipped", gone.Key: "conflict", wrong.Key: "conflict"}
	for _, args := range [][]string{args, append(slices.Clone(args), "--resume")} {
		report := runBucketSyncPullReport(t, stdout, stderr, args, 1)
		if !report.AsOf.Equal(cutoff) || len(report.Entries) != len(wanted) {
			t.Fatalf("unexpected historical apply report %+v", report)
		}
		for _, entry := range report.Entries {
			if entry.Status != wantStatuses[entry.Key] || entry.Version != wanted[entry.Key] {
				t.Fatalf("apply did not report the reviewed revision %+v", entry)
			}
		}
	}
	body, err := os.ReadFile(filepath.Join(destination, "changed"))
	if err != nil || string(body) != "past" {
		t.Fatalf("restored the wrong object contents %q (%v)", body, err)
	}
	for _, name := range []string{"deleted", "gone", "wrong-version", "future"} {
		if _, err := os.Lstat(filepath.Join(destination, name)); !os.IsNotExist(err) {
			t.Errorf("unexpected restore output %s (%v)", name, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if pages != 3 || !slices.Equal(signed, []string{old.VersionID, gone.VersionID, wrong.VersionID}) || !slices.Equal(reads, signed) {
		t.Fatalf("unexpected listing or read activity: %d pages, signed %v, read %v", pages, signed, reads)
	}
}

type bucketSyncVersionTestLister struct {
	page api.ObjectVersionList
}

func (c bucketSyncVersionTestLister) ListObjectBucketVersions(_ context.Context, _, _ string, request api.ObjectVersionListRequest) (api.ObjectVersionList, error) {
	if request.KeyMarker != "" {
		return api.ObjectVersionList{}, errors.New("test listing has no second page")
	}
	return c.page, nil
}

func TestBucketSyncAsOfRejectsAmbiguousHistory(t *testing.T) {
	cutoff := time.Date(2024, 11, 2, 18, 0, 0, 0, time.UTC)
	object := api.ObjectVersion{Key: "data", VersionID: uuid.NewString(), LastModified: cutoff}
	other := object
	other.VersionID = uuid.NewString()
	null := object
	null.VersionID = "null"
	for _, scenario := range []struct {
		want string
		page api.ObjectVersionList
	}{
		{"ambiguous retained history", api.ObjectVersionList{Items: []api.ObjectVersion{object, other}}},
		{"duplicate revision", api.ObjectVersionList{Items: []api.ObjectVersion{object, object}}},
		{"mutable null version", api.ObjectVersionList{Items: []api.ObjectVersion{null}}},
		{"invalid continuation", api.ObjectVersionList{Items: []api.ObjectVersion{object}, NextVersionIDMarker: object.VersionID}},
	} {
		plan := bucketSyncPlan{AsOf: cutoff}
		err := listBucketSyncHistory(t.Context(), bucketSyncVersionTestLister{scenario.page}, &plan)
		if err == nil || !strings.Contains(err.Error(), scenario.want) {
			t.Errorf("expected %q with no saved plan, got %v", scenario.want, err)
		}
	}
}
