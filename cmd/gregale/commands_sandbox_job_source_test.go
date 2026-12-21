package main_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

func TestSandboxJobCLILocalDefinitionUploadsBeforeSubmitting(t *testing.T) {
	const snapshotID = "f78dd533-0cc1-458e-9322-504aff526833"
	const jobID = "0326dea6-1032-45f2-873f-844ba187247f"
	definitionDir := t.TempDir()
	source := filepath.Join(definitionDir, "workspace")
	if err := os.Mkdir(source, 0o755); err != nil {
		t.Fatal(err)
	}
	definition := filepath.Join(definitionDir, "sandbox-job.json")
	if err := os.WriteFile(definition, []byte(`{"version":1,"source":"workspace","command":["cat","message.txt"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(source, "message.txt"), []byte("local edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	destination, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer destination.Close()
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Header.Get("Authorization") != "Bearer fp_command_fixture" {
			t.Error("job source request lost the account credential")
		}
		// Older API versions have no separate source lookup route.
		if r.Method == http.MethodGet && r.URL.Path == "/v1/sandbox-snapshots/source/lookup" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		switch r.URL.Path {
		case "/v1/sandbox-snapshots/source":
			data, err := io.ReadAll(r.Body)
			digest := fmt.Sprintf("%x", sha256.Sum256(data))
			if err != nil || r.ContentLength != int64(len(data)) || r.Header.Get(api.SandboxSourceSHA256Header) != digest {
				t.Errorf("invalid source upload: bytes %d, error %v", len(data), err)
			}
			if err := workspacearchive.Extract(bytes.NewReader(data), destination, 1<<20, 10); err != nil {
				t.Errorf("unpack uploaded source: %v", err)
			}
			_ = json.NewEncoder(w).Encode(api.SandboxSnapshot{ID: snapshotID, State: "ready", Bytes: int64(len(data)), SHA256: digest})
		case "/v1/sandbox-jobs":
			var req api.CreateSandboxJobRequest
			err := json.NewDecoder(r.Body).Decode(&req)
			if err != nil || req.SnapshotID != snapshotID || req.Repository != "" || len(req.Command) != 2 || req.Command[1] != "message.txt" {
				t.Errorf("sandbox job submitted wrong source: %+v, %v", req, err)
			}
			_ = json.NewEncoder(w).Encode(api.SandboxJob{ID: jobID, State: api.SandboxJobQueued, SourceSnapshot: &api.SandboxSnapshot{ID: snapshotID}})
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	var job api.SandboxJob
	args := []string{"--json", "sandbox", "job", "run", "--file", definition, "--detach"}
	if code := main.Run(args); code != 0 || json.Unmarshal(stdout.Bytes(), &job) != nil || job.ID != jobID {
		t.Fatalf("local job exited %d: %s %s", code, stdout, stderr)
	}
	if got, err := destination.ReadFile("message.txt"); err != nil || string(got) != "local edit\n" {
		t.Fatalf("uploaded source file = %q, %v", got, err)
	}
}
