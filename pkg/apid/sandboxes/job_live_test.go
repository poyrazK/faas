package sandboxes_test

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
)

// TestLiveSandboxJobSteps requires a dedicated staging account, a small
// source snapshot and apid running this branch. It admits one VM at a time.
func TestLiveSandboxJobSteps(t *testing.T) {
	base := os.Getenv("GREGALE_JOB_TEST_URL")
	if base == "" {
		t.Skip("set GREGALE_JOB_TEST_URL to opt in to two sequential staging jobs")
	}
	token, source := os.Getenv("GREGALE_JOB_TEST_TOKEN"), os.Getenv("GREGALE_JOB_TEST_SNAPSHOT")
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || token == "" || uuid.Validate(source) != nil {
		t.Fatal("set an HTTPS staging URL, GREGALE_JOB_TEST_TOKEN and GREGALE_JOB_TEST_SNAPSHOT")
	}
	client := api.NewClient(strings.TrimSuffix(base, "/"), token).SetCompletionCache(nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
	defer cancel()
	key := "smoke-" + uuid.NewString()
	req := api.CreateSandboxJobRequest{
		SnapshotID: source, TimeoutSeconds: 90,
		OutputFile:  key + ".json",
		Concurrency: &api.SandboxJobConcurrency{Group: key},
		Cache:       []api.SandboxJobCache{{Key: key, Paths: []string{key}}},
		Steps: []api.SandboxJobStep{
			{Name: "write", Command: []string{"sh", "-ec", `mkdir "$1"; echo cache-ok > "$1/marker"`, "smoke", key}},
			{Name: "read", Command: []string{"sh", "-ec", `cat "$1/marker"; echo '{"read":true}' > "$1.json"`, "smoke", key}},
		},
	}
	var firstID string
	for i, want := range []string{api.SandboxJobCacheMiss, api.SandboxJobCacheHit} {
		if i == 1 {
			req.Steps = req.Steps[1:]
		}
		job, err := client.CreateSandboxJob(ctx, uuid.NewString(), req)
		if err != nil {
			t.Fatal(err)
		}
		id := job.ID
		t.Cleanup(func() {
			if !job.Done() {
				cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
				defer stop()
				if _, err := client.CancelSandboxJob(cleanup, id); err != nil {
					t.Errorf("cancel %s: %v", id, err)
				}
			}
		})
		job, err = client.WaitSandboxJob(ctx, job)
		if err != nil {
			t.Fatal(err)
		}
		if job.State != api.SandboxJobSucceeded || len(job.Steps) != len(req.Steps) || firstID == job.SandboxID || len(job.Cache) != 1 || job.Cache[0].Status != want || i == 0 && !job.Cache[0].Saved {
			t.Fatalf("job %s: state %s, cache %+v", id, job.State, job.Cache)
		}
		firstID = job.SandboxID
		if string(job.Outputs["read"]) != "true" || job.OutputError != "" || job.Usage == nil {
			t.Fatalf("job %s output error %q, usage %+v", id, job.OutputError, job.Usage)
		}
		logs, err := client.ReadSandboxJobStepLogs(ctx, id, "read", 0, 0)
		if err != nil || string(logs.Stdout) != "cache-ok\n" || !logs.Done {
			t.Fatalf("job %s marker read failed: %v", id, err)
		}
	}
}
