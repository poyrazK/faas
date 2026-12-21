package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobMCPStartsFromSnapshot(t *testing.T) {
	const id = "f78dd533-0cc1-458e-9322-504aff526833"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != http.MethodPost || r.URL.Path != "/v1/sandbox-jobs" || r.Header.Get("Idempotency-Key") != "local-job-key" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		var req api.CreateSandboxJobRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.SnapshotID != id || req.Repository != "" {
			t.Errorf("snapshot job input %+v, %v", req, err)
		}
		_ = json.NewEncoder(w).Encode(api.SandboxJob{State: api.SandboxJobQueued, SourceSnapshot: &api.SandboxSnapshot{ID: id}})
	}))
	defer server.Close()
	m := &management{client: api.NewClient(server.URL, "account-token").SetCompletionCache(nil)}
	out, err := m.startSandboxJob(t.Context(), startSandboxJobArgs{
		IdempotencyKey: "local-job-key", CreateSandboxJobRequest: api.CreateSandboxJobRequest{SnapshotID: id, Command: []string{"npm", "test"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if job, ok := out.(api.SandboxJob); !ok || job.SourceSnapshot == nil || job.SourceSnapshot.ID != id {
		t.Fatalf("snapshot job receipt %+v", out)
	}
}
