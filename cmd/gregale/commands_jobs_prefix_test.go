// adr: 20261211103408
package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

const (
	prefixTestAppID    = "11111111-1111-4111-8111-111111111111"
	prefixTestBucketID = "22222222-2222-4222-8222-222222222222"
	prefixTestRunID    = "33333333-3333-4333-8333-333333333333"
)

// `job run --prefix APP/BUCKET/PREFIX` resolves the app and bucket names to
// the obj:// URI and sends the filters as the run's input_prefix; `job
// update --input-prefix` stores one, with --incremental.
func TestJobRunPrefixSendsResolvedInputPrefix(t *testing.T) {
	main.SetupConnectionProfiles(t)
	main.SetFakeKeyring(t)
	main.ResetJSONOut(t)
	t.Chdir(t.TempDir())
	t.Setenv("FAAS_CAPABILITY_FLAGS_RELEASE_ALL", "1")
	t.Setenv("FAAS_JSON", "0")
	t.Setenv("FAAS_TOKEN", "fp_test_prefix")
	var mu sync.Mutex
	var runReq api.CreateJobRunRequest
	var updateReq api.UpdateJobRequest
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/media":
			_ = json.NewEncoder(w).Encode(api.AppResponse{ID: prefixTestAppID, Slug: "media"})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/media/buckets":
			_ = json.NewEncoder(w).Encode(api.ObjectBucketList{Items: []api.ObjectBucket{{ID: prefixTestBucketID, Name: "uploads"}}})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/jobs/thumbnails/runs":
			_ = json.NewDecoder(r.Body).Decode(&runReq)
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(api.JobRunResponse{ID: prefixTestRunID, JobID: "job", AccountID: "acct", AggregateStatus: api.JobRunStatusListing,
				InputListing: &api.JobRunInputListing{URI: "obj://" + prefixTestAppID + "/" + prefixTestBucketID + "/images/", Status: "listing"}})
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/jobs/thumbnails":
			_ = json.NewDecoder(r.Body).Decode(&updateReq)
			_ = json.NewEncoder(w).Encode(api.JobResponse{ID: "job", Name: "thumbnails"})
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)

	if code := main.Run([]string{"job", "run", "thumbnails", "--prefix", "media/uploads/images/", "--match", "**/*.jpg",
		"--skip-if-exists", "thumbs/{stem}.webp", "--output-prefix", "thumbs/", "--per-task", "4", "--min-size", "10",
		"--modified-after", "2026-12-01T00:00:00Z", "--presign"}); code != 0 {
		t.Fatalf("job run --prefix exit %d", code)
	}
	mu.Lock()
	in := runReq.InputPrefix
	mu.Unlock()
	want := "obj://" + prefixTestAppID + "/" + prefixTestBucketID + "/images/"
	if in == nil || in.URI != want || len(in.Include) != 1 || in.Include[0] != "**/*.jpg" || in.SkipIfExists != "thumbs/{stem}.webp" ||
		in.OutputPrefix != "thumbs/" || in.PerTask != 4 || in.MinSize == nil || *in.MinSize != 10 || in.MaxSize != nil || !in.Presign ||
		in.ModifiedAfter == nil || !in.ModifiedAfter.Equal(time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)) || runReq.Tasks != 0 {
		t.Fatalf("run request = %+v, input_prefix %+v", runReq, in)
	}

	if code := main.Run([]string{"job", "run", "thumbnails", "--prefix", "media/uploads/", "--tasks", "2"}); code == 0 {
		t.Fatal("--prefix with --tasks was accepted")
	}
	if code := main.Run([]string{"job", "run", "thumbnails", "--match", "*.jpg"}); code == 0 {
		t.Fatal("a prefix filter without --prefix was accepted")
	}

	if code := main.Run([]string{"job", "update", "thumbnails", "--input-prefix", "obj://" + prefixTestAppID + "/" + prefixTestBucketID + "/drops/", "--incremental"}); code != 0 {
		t.Fatalf("job update --input-prefix exit %d", code)
	}
	mu.Lock()
	defer mu.Unlock()
	if updateReq.InputPrefix == nil || !updateReq.InputPrefix.Incremental || updateReq.InputPrefix.URI != "obj://"+prefixTestAppID+"/"+prefixTestBucketID+"/drops/" {
		t.Fatalf("update request = %+v", updateReq)
	}
}
