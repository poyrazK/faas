package mcpmanagement

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobMCPUsesSavedArtifact(t *testing.T) {
	const id = "0a095ba6-8793-476e-b0b2-9fb3dac80e34"
	const snapshot = "193cacae-17d5-41b7-a351-47e4a9d077cc"
	const archive = "/v1/sandbox-snapshots/" + snapshot + "/archive"
	receipt := api.PersistSandboxWorkspaceResponse{SnapshotID: snapshot, Bytes: 128, SHA256: strings.Repeat("ab", 32)}
	const buildID = "12340000-1111-4000-8000-abc000000123"
	job := api.SandboxJob{ID: id, State: api.SandboxJobSucceeded, Archive: &receipt,
		Template: "project-test", TemplateBuildID: buildID}
	control := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer account-token" {
			t.Error("sandbox job tool lost the account credential")
		}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandbox-jobs":
			var got api.CreateSandboxJobRequest
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil || got.Repository != "acme/api" || got.Template != job.Template ||
				len(got.Command) != 1 || got.Command[0] != "./scripts/test" || r.Header.Get("Idempotency-Key") != "run-one" {
				t.Errorf("unexpected job submission %+v, %v", got, err)
			}
			_ = json.NewEncoder(w).Encode(job)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandbox-jobs/"+id:
			_ = json.NewEncoder(w).Encode(job)
		case r.Method == http.MethodPost && r.URL.Path == archive+"-link":
			_ = json.NewEncoder(w).Encode(api.SandboxArchiveLink{SnapshotID: receipt.SnapshotID, Bytes: receipt.Bytes,
				SHA256: receipt.SHA256, URL: archive + "?" + api.SandboxFileLinkTokenParam + "=ticket"})
		default:
			t.Errorf("unexpected sandbox job tool route %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer control.Close()
	m := &management{client: api.NewClient(control.URL, "account-token"), opts: Options{APIBase: control.URL, LogsAPIBase: "https://api.example.test"}}
	result, err := m.startSandboxJob(t.Context(), startSandboxJobArgs{IdempotencyKey: "run-one", Repository: "acme/api",
		CreateSandboxJobRequest: api.CreateSandboxJobRequest{Template: job.Template, Command: []string{"./scripts/test"}, Artifact: "test-results"}})
	if got, ok := result.(api.SandboxJob); err != nil || !ok || got.ID != id || got.Template != job.Template || got.TemplateBuildID != buildID {
		t.Fatalf("start sandbox job = %+v, %v", result, err)
	}
	result, err = m.sandboxJobArtifact(t.Context(), sandboxJobArgs{JobID: id})
	if got, ok := result.(api.SandboxArchiveLink); err != nil || !ok || !strings.HasPrefix(got.URL, "https://api.example.test"+archive+"?") ||
		got.SHA256 != receipt.SHA256 {
		t.Fatalf("job archive link = %+v, %v", result, err)
	}
}
