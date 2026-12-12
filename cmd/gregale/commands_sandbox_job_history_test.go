package main_test

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobCLIHistoryAndRerun(t *testing.T) {
	const origin = "8897831e-a227-478c-bd48-d78994a431d6"
	const child = "958e6e22-e735-46af-9a18-c9f36b8ceece"
	old := api.SandboxJob{ID: origin, Repository: "acme/api", State: api.SandboxJobFailed}
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandbox-jobs":
			q := r.URL.Query()
			if q.Get("repo") != "acme/api" || q.Get("state") != "failed" || q.Get("limit") != "2" || q.Get("before") != origin {
				t.Errorf("unexpected history filters %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(api.SandboxJobList{Items: []api.SandboxJob{old}})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandbox-jobs/"+origin+"/rerun":
			if r.Header.Get("Idempotency-Key") != "retry-child" {
				t.Errorf("rerun lost its idempotency key")
			}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(api.SandboxJob{ID: child, RerunOf: origin, State: api.SandboxJobQueued})
		default:
			t.Errorf("unexpected request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	})
	args := []string{"--json", "sandbox", "job", "list", "--repo", "acme/api", "--state", "failed", "--limit", "2", "--before", origin}
	var page api.SandboxJobList
	if code := main.Run(args); code != 0 || json.Unmarshal(stdout.Bytes(), &page) != nil || len(page.Items) != 1 || page.Items[0].ID != origin {
		t.Fatalf("history exited %d: %s %s", code, stdout, stderr)
	}
	stdout.Reset()
	stderr.Reset()
	var result api.SandboxJob
	args = []string{"--json", "sandbox", "job", "rerun", origin, "--detach", "--key", "retry-child"}
	if code := main.Run(args); code != 0 || json.Unmarshal(stdout.Bytes(), &result) != nil || result.ID != child || result.RerunOf != origin {
		t.Fatalf("rerun exited %d: %s %s", code, stdout, stderr)
	}
}
