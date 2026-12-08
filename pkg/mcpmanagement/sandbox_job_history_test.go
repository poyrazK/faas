package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobMCPHistoryAndRerun(t *testing.T) {
	const origin = "8897831e-a227-478c-bd48-d78994a431d6"
	const child = "958e6e22-e735-46af-9a18-c9f36b8ceece"
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer account-token" {
			t.Error("sandbox job tools lost the account credential")
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandbox-jobs":
			if q := r.URL.Query(); q.Get("repo") != "acme/api" || q.Get("state") != "failed" || q.Get("before") != origin {
				t.Errorf("unexpected history filters %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(api.SandboxJobList{Items: []api.SandboxJob{{ID: origin}}})
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandbox-jobs/"+origin+"/rerun":
			if r.Header.Get("Idempotency-Key") != "new-rerun" {
				t.Error("rerun lost its idempotency key")
			}
			_ = json.NewEncoder(w).Encode(api.SandboxJob{ID: child, RerunOf: origin})
		default:
			t.Errorf("unexpected route %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer control.Close()
	m := &management{client: api.NewClient(control.URL, "account-token")}
	result, err := m.listSandboxJobs(t.Context(), api.SandboxJobListParams{Repository: "acme/api", State: "failed", Before: origin})
	if got, ok := result.(api.SandboxJobList); err != nil || !ok || len(got.Items) != 1 || got.Items[0].ID != origin {
		t.Fatalf("history = %+v, %v", result, err)
	}
	result, err = m.rerunSandboxJob(t.Context(), rerunSandboxJobArgs{JobID: origin, IdempotencyKey: "new-rerun"})
	if got, ok := result.(api.SandboxJob); err != nil || !ok || got.ID != child || got.RerunOf != origin {
		t.Fatalf("rerun = %+v, %v", result, err)
	}
}
