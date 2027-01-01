package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

func writeBucketSyncVerifiedCatalog(w http.ResponseWriter, bucket string) {
	_ = json.NewEncoder(w).Encode(api.ObjectBucketList{Items: []api.ObjectBucket{{ID: bucket, VerifiedDownloadSHA256: true}}})
}

func TestBucketSyncPreflight(t *testing.T) {
	type remoteResponse struct {
		key, etag, size, status string
		headStatus              int
		purged, wrongVersion    bool
	}
	const planned = `"planned"`
	for _, scenario := range []struct {
		name       string
		historical bool
		responses  []remoteResponse
	}{
		{name: "empty object ready", responses: []remoteResponse{{key: "empty", etag: planned, size: "0", status: "ready"}}},
		{name: "current drift", responses: []remoteResponse{
			{key: "same-size", etag: `"different"`, size: "7", status: "changed"},
			{key: "different-size", etag: planned, size: "8", status: "changed"},
			{key: "gone", headStatus: http.StatusNotFound, status: "missing"},
			{key: "denied", headStatus: http.StatusForbidden, status: "unverified"},
			{key: "no-size", etag: planned, status: "unverified"},
			{key: "weak-tag", etag: `W/"planned"`, size: "7", status: "unverified"},
		}},
		{name: "retained revisions", historical: true, responses: []remoteResponse{
			{key: "retained", etag: planned, size: "7", status: "ready"},
			{key: "other-version", etag: planned, size: "7", status: "changed", wrongVersion: true},
			{key: "purged", status: "missing", purged: true},
			{key: "purged-at-provider", headStatus: http.StatusNotFound, status: "missing"},
		}},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			const prefix = "reports/"
			bucket, version, liveVersion := uuid.NewString(), "", uuid.NewString()
			plan := bucketSyncPlan{
				App: "demo", Bucket: bucket, Prefix: prefix, Direction: "pull",
				Directory: filepath.Join(t.TempDir(), "missing", "restore"),
				Entries: []bucketSyncEntry{{
					Key: prefix + "skip", Path: "skip", Action: "already_present", Remote: &bucketSyncRemoteObject{},
				}},
			}
			if scenario.historical {
				version = uuid.NewString()
				plan.AsOf = time.Now().Add(-time.Hour).UTC()
				plan.Entries[0].Remote.VersionID = version
				plan.Entries[0].Remote.LastModified = plan.AsOf
			}
			fixtures := make(map[string]remoteResponse)
			wantCode, wantHeads := 0, 0
			for _, remote := range scenario.responses {
				key := prefix + remote.key
				size := int64(7)
				if remote.key == "empty" {
					size = 0
				}
				plan.Entries = append(plan.Entries, bucketSyncEntry{
					Key: key, Path: remote.key, Action: "would_download",
					Remote: &bucketSyncRemoteObject{ETag: planned, SizeBytes: size, VersionID: version, LastModified: plan.AsOf},
				})
				fixtures[key] = remote
				if remote.status != "ready" {
					wantCode = 1
				}
				if !remote.purged {
					wantHeads++
				}
			}

			var heads, signs, batches atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case !scenario.historical && r.Method == http.MethodGet && r.URL.Path == "/v1/apps/demo/buckets":
					writeBucketSyncVerifiedCatalog(w, bucket)
				case r.Method == http.MethodPost && r.URL.Path == "/v1/apps/demo/buckets/"+bucket+"/objects/sync-head":
					batches.Add(1)
					problem := api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such API route")
					if scenario.historical {
						problem = api.NewProblem(http.StatusNotImplemented, "object_storage_unsupported", "Unsupported", "Use the gateway for branch reads.")
					}
					api.WriteProblem(w, problem)
				case r.Method == http.MethodPost && r.URL.Path == "/v1/apps/demo/buckets/"+bucket+"/signed-url":
					signs.Add(1)
					var request api.ObjectSignRequest
					err := json.NewDecoder(r.Body).Decode(&request)
					remote, ok := fixtures[request.Key]
					if err != nil || !ok || request.Method != http.MethodHead || request.VersionID != version || request.IfMatch != "" {
						t.Errorf("unexpected signing request %+v (%v)", request, err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					w.Header().Set("Content-Type", "application/json")
					if remote.purged {
						w.WriteHeader(http.StatusNotFound)
						_ = json.NewEncoder(w).Encode(api.Problem{Status: http.StatusNotFound, Code: "object_storage_not_found"})
						return
					}
					_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{
						URL:    "http://" + r.Host + "/object?key=" + url.QueryEscape(request.Key),
						Method: http.MethodHead, ExpiresAt: time.Now().Add(time.Minute),
					})
				case r.Method == http.MethodHead && r.URL.Path == "/object":
					heads.Add(1)
					remote, ok := fixtures[r.URL.Query().Get("key")]
					if !ok || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
						t.Error("unexpected metadata request", r.URL.Path, r.URL.Query())
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					if remote.headStatus != 0 {
						w.WriteHeader(remote.headStatus)
						return
					}
					tagVersion := version
					if tagVersion == "" || remote.wrongVersion {
						tagVersion = liveVersion
					}
					w.Header().Set("X-Amz-Version-Id", tagVersion)
					w.Header().Set("ETag", remote.etag)
					if remote.size != "" {
						w.Header().Set("Content-Length", remote.size)
					} else {
						// Prevent net/http from synthesizing a zero-length response.
						w.Header().Set("Transfer-Encoding", "chunked")
					}
				default:
					t.Error("unexpected request", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer server.Close()
			out, stderr := captureBucketSyncPullCLI(t, server.URL)
			filename := filepath.Join(t.TempDir(), "restore.json")
			if err := saveBucketSyncPlan(t.Context(), server.URL, filename, &plan); err != nil {
				t.Fatal(err)
			}
			args := []string{"bucket", "sync", "preflight", filename, "--json"}
			if code := run(args); code != wantCode {
				t.Fatalf("preflight exit %d, expected %d. stdout %s, stderr %s", code, wantCode, out, stderr)
			}
			var report bucketSyncPreflightReport
			if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.Ready != (wantCode == 0) ||
				!report.AsOf.Equal(plan.AsOf) || len(report.Entries) != len(fixtures) {
				t.Fatalf("unexpected report %s (%v)", out, err)
			}
			for i, row := range report.Entries {
				want := scenario.responses[i]
				if row.Status != want.status || row.Path != want.key || row.Key != prefix+want.key ||
					row.Expected != *plan.Entries[i+1].Remote {
					t.Errorf("unexpected result for %q %+v", want.key, row)
				}
				if row.Status == "ready" || row.Status == "changed" {
					size, _ := strconv.ParseInt(want.size, 10, 64)
					if row.Observed == nil || row.Observed.ETag != want.etag || row.Observed.SizeBytes != size {
						t.Errorf("unexpected observed metadata for %q %+v", want.key, row.Observed)
					}
				}
			}
			for _, path := range []string{filepath.Dir(plan.Directory), filepath.Join(os.Getenv("XDG_STATE_HOME"), "gregale", "object-sync")} {
				if _, err := os.Lstat(path); !os.IsNotExist(err) {
					t.Errorf("preflight touched %q (%v)", path, err)
				}
			}
			t.Setenv("GREGALE_API_URL", server.URL+"/mismatched")
			out.Reset()
			stderr.Reset()
			if code := run(args[:4]); code != 1 || !strings.Contains(stderr.String(), "different API endpoint") {
				t.Fatalf("expected endpoint mismatch, exit %d. stdout %s, stderr %s", code, out, stderr)
			}
			if batches.Load() != 1 || signs.Load() != int32(len(fixtures)) || heads.Load() != int32(wantHeads) {
				t.Errorf("unexpected request counts, batches %d signs %d HEADs %d", batches.Load(), signs.Load(), heads.Load())
			}
		})
	}
}

func TestBucketSyncPreflightReadCapability(t *testing.T) {
	const etag = "\"planned\""
	for _, tc := range []struct {
		name, want, capability string
		verified, noSpace      bool
		catalog, sign          int
	}{
		{name: "verified reads available", verified: true, want: "ready", capability: "supported"},
		{name: "bucket without provider checksums", want: "ready", capability: "supported"},
		{name: "bucket without provider checksums and insufficient space", noSpace: true, want: "insufficient_space", capability: "supported"},
		{name: "bucket without checksums or ETag-bound reads", sign: http.StatusNotImplemented, want: "read_unsupported", capability: "read_unsupported"},
		{name: "ETag-bound read not confirmed", sign: http.StatusInternalServerError, want: "unverified", capability: "unverified"},
		{name: "catalog unavailable", catalog: http.StatusServiceUnavailable, want: "unverified", capability: "unverified"},
		{name: "bucket absent from catalog", catalog: http.StatusNotFound, want: "unverified", capability: "unverified"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bucket := uuid.NewString()
			plan := bucketSyncPlan{App: "demo", Bucket: bucket, Direction: "pull", Directory: t.TempDir()}
			for _, key := range []string{"first", "second"} {
				plan.Entries = append(plan.Entries, bucketSyncEntry{
					Key: key, Path: key, Action: "would_download", Remote: &bucketSyncRemoteObject{ETag: etag, SizeBytes: 7},
				})
			}
			var catalogs, heads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/demo/buckets":
					catalogs.Add(1)
					if tc.catalog == http.StatusServiceUnavailable {
						api.WriteProblem(w, api.NewProblem(tc.catalog, "object_storage_unavailable", "", ""))
						return
					}
					// A different bucket's capabilities never authorize this restore.
					items := []api.ObjectBucket{{ID: uuid.NewString(), VerifiedDownloadSHA256: true}}
					if tc.catalog != http.StatusNotFound {
						items = append(items, api.ObjectBucket{ID: bucket, VerifiedDownloadSHA256: tc.verified})
					}
					_ = json.NewEncoder(w).Encode(api.ObjectBucketList{Items: items})
				case r.Method == http.MethodPost && r.URL.Path == "/v1/apps/demo/buckets/"+bucket+"/objects/sync-head":
					heads.Add(1)
					var request api.ObjectSyncHeadBatchRequest
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
						t.Error(err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					size := int64(7)
					response := api.ObjectSyncHeadBatch{}
					for _, target := range request.Entries {
						response.Entries = append(response.Entries, api.ObjectSyncHeadResult{
							ObjectSyncHeadTarget: target, Status: api.ObjectSyncHeadObserved, ETag: etag, SizeBytes: &size,
						})
					}
					_ = json.NewEncoder(w).Encode(response)
				case r.Method == http.MethodPost && r.URL.Path == "/v1/apps/demo/buckets/"+bucket+"/signed-url" && !tc.verified:
					var request api.ObjectSignRequest
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.IfMatch != etag || request.ChecksumMode != "" {
						t.Errorf("unexpected read probe %+v (%v)", request, err)
					}
					switch tc.sign {
					case 0:
						_ = json.NewEncoder(w).Encode(api.ObjectSignedRequest{URL: "https://objects.example/first", Method: request.Method,
							Headers: map[string]string{"If-Match": etag}, ExpiresAt: time.Now().Add(time.Minute)})
					case http.StatusNotImplemented:
						api.WriteProblem(w, api.NewProblem(tc.sign, "object_storage_unsupported", "", ""))
					default:
						api.WriteProblem(w, api.NewProblem(tc.sign, "internal", "", ""))
					}
				default:
					t.Errorf("unexpected preflight request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			out, stderr := captureBucketSyncPullCLI(t, server.URL)
			filename := filepath.Join(t.TempDir(), "restore.json")
			if err := saveBucketSyncPlan(t.Context(), server.URL, filename, &plan); err != nil {
				t.Fatal(err)
			}
			wantExit := 1
			if tc.want == "ready" {
				wantExit = 0
			}
			args := []string{"bucket", "sync", "preflight", filename}
			wantHeads := int32(1)
			if tc.noSpace {
				args = append(args, "--min-free-bytes", "9223372036854775807B")
				wantHeads = 0
			}
			if code := run(append(args, "--json")); code != wantExit {
				t.Fatalf("preflight exited %d, want %d. stdout %s, stderr %s", code, wantExit, out, stderr)
			}
			var report bucketSyncPreflightReport
			if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.Ready != (wantExit == 0) ||
				len(report.Entries) != len(plan.Entries) || report.ReadCapability == nil || report.ReadCapability.Status != tc.capability {
				t.Fatalf("unexpected preflight report %s (%v)", out, err)
			}
			for _, row := range report.Entries {
				if row.Status != tc.want || (row.Observed == nil) != tc.noSpace || wantExit == 1 && row.Detail == "" {
					t.Errorf("unexpected result %+v", row)
				}
			}
			if catalogs.Load() != 1 || heads.Load() != wantHeads {
				t.Errorf("unexpected request count: catalog %d, metadata %d", catalogs.Load(), heads.Load())
			}
			if tc.noSpace {
				out.Reset()
				stderr.Reset()
				if code := run(args); code != 1 || !strings.Contains(out.String(), "insufficient_space") ||
					!strings.Contains(out.String(), "Bucket read capability supported") {
					t.Fatalf("preflight should show the space blocker and the read capability. exit %d. stdout %s, stderr %s", code, out, stderr)
				}
			}
		})
	}
}

func TestBucketSyncPreflightBatches(t *testing.T) {
	const planned = `"planned"`
	for _, scenario := range []struct {
		name  string
		count int
	}{
		{name: "large mixed plan", count: 1000},
		{name: "denied batch", count: 1},
		{name: "mismatched response", count: 1},
		{name: "missing size", count: 1},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			plan := bucketSyncPlan{
				App: "demo", Bucket: uuid.NewString(), Direction: "pull",
				AsOf:      time.Now().Add(-time.Hour).UTC(),
				Directory: filepath.Join(t.TempDir(), "restore"),
			}
			for i := range scenario.count {
				key := fmt.Sprintf("object-%04d", i)
				plan.Entries = append(plan.Entries, bucketSyncEntry{
					Key: key, Path: key, Action: "would_download",
					Remote: &bucketSyncRemoteObject{ETag: planned, SizeBytes: 7, VersionID: uuid.NewString(), LastModified: plan.AsOf},
				})
			}
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.URL.Path != "/v1/apps/demo/buckets/"+plan.Bucket+"/objects/sync-head" {
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				offset := int(requests.Add(1)-1) * api.MaxObjectSyncHeadBatch
				if scenario.name == "denied batch" {
					api.WriteProblem(w, api.NewProblem(http.StatusForbidden, "object_storage_access_denied", "Forbidden", "Missing grant."))
					return
				}
				var request api.ObjectSyncHeadBatchRequest
				err := json.NewDecoder(r.Body).Decode(&request)
				if err != nil || len(request.Entries) != min(api.MaxObjectSyncHeadBatch, scenario.count-offset) {
					t.Errorf("unexpected batch at offset %d length %d error %v", offset, len(request.Entries), err)
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				response := api.ObjectSyncHeadBatch{}
				for i, entry := range request.Entries {
					plannedEntry := plan.Entries[offset+i]
					if entry.Key != plannedEntry.Key || entry.VersionID != plannedEntry.Remote.VersionID {
						t.Errorf("unexpected selector at offset %d %+v", offset+i, entry)
					}
					size := plannedEntry.Remote.SizeBytes
					row := api.ObjectSyncHeadResult{
						ObjectSyncHeadTarget: entry, Status: api.ObjectSyncHeadObserved, ETag: planned, SizeBytes: &size,
					}
					switch {
					case scenario.name == "mismatched response":
						row.VersionID = uuid.NewString()
					case scenario.name == "missing size":
						row.SizeBytes = nil
					case offset+i == 0:
						row.ETag = `"changed"`
					case offset+i == 1:
						row.Status, row.ETag, row.SizeBytes = api.ObjectSyncHeadMissing, "", nil
					case offset+i == 2:
						row.Status, row.ETag, row.SizeBytes = api.ObjectSyncHeadUnverified, "", nil
					}
					response.Entries = append(response.Entries, row)
				}
				_ = json.NewEncoder(w).Encode(response)
			}))
			defer server.Close()
			out, stderr := captureBucketSyncPullCLI(t, server.URL)
			filename := filepath.Join(t.TempDir(), "restore.json")
			if err := saveBucketSyncPlan(t.Context(), server.URL, filename, &plan); err != nil {
				t.Fatal(err)
			}
			if code := run([]string{"bucket", "sync", "preflight", filename, "--json"}); code != 1 {
				t.Fatalf("unexpected preflight exit %d. stdout %s, stderr %s", code, out, stderr)
			}
			var report bucketSyncPreflightReport
			if err := json.Unmarshal(out.Bytes(), &report); err != nil || report.Ready || len(report.Entries) != scenario.count {
				t.Fatalf("unexpected report entries %d, ready %t, error %v", len(report.Entries), report.Ready, err)
			}
			for i, entry := range report.Entries {
				want := "unverified"
				if scenario.count > 1 {
					want = "ready"
					if i < 3 {
						want = []string{"changed", "missing", "unverified"}[i]
					}
				}
				if entry.Status != want || entry.Key != plan.Entries[i].Key {
					t.Errorf("unexpected entry %d %+v", i, entry)
				}
			}
			if want := (scenario.count + api.MaxObjectSyncHeadBatch - 1) / api.MaxObjectSyncHeadBatch; int(requests.Load()) != want {
				t.Fatalf("preflight made %d API requests, expected %d", requests.Load(), want)
			}
			if _, err := os.Lstat(plan.Directory); !os.IsNotExist(err) {
				t.Fatalf("preflight touched the restore directory (%v)", err)
			}
		})
	}
}
