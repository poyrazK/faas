package main_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobCLIDebugPreparesPinnedSource(t *testing.T) {
	const jobID = "686fd02a-eb9e-45dc-837b-2a6593c751b7"
	const sandboxID = "960490ea-94e4-415d-82e3-3ae5eaa89616"
	const sourceSnapshot = "5573b543-8125-4d8e-ad29-aef6eb78a0d3"
	const commit = "0123456789012345678901234567890123456789"
	const repoWorkdir = "/workspace/checkout-fixture/acme-repo-0123456"
	for _, snapshot := range []bool{false, true} {
		name := "repository"
		if snapshot {
			name = "workspace snapshot"
		}
		t.Run(name, func(t *testing.T) {
			debug := api.SandboxJobDebugSession{
				JobID: jobID, SandboxID: sandboxID, State: "queued", TemplateBuildID: "pinned-build",
				ExpiresAt: time.Now().Add(15 * time.Minute), MaxCommandSeconds: 300,
			}
			workdir := repoWorkdir
			if snapshot {
				debug.SnapshotID, workdir = sourceSnapshot, "/workspace"
			} else {
				debug.Checkout = &api.SandboxCheckoutRequest{Repository: "acme/repo", Ref: commit, InstallationID: 14}
			}
			stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
				checkSandboxDirectoryAuthorization(t, r, "Bearer fp_command_fixture")
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/v1/sandbox-jobs/"+jobID+"/debug":
					if r.Header.Get("Idempotency-Key") != "repeat-debug" {
						t.Error("debug admission lost the caller's idempotency key")
					}
					w.WriteHeader(http.StatusCreated)
					_ = json.NewEncoder(w).Encode(debug)
				case r.Method == http.MethodGet && r.URL.Path == "/v1/sandboxes/"+sandboxID:
					_ = json.NewEncoder(w).Encode(api.Sandbox{ID: sandboxID, State: "ready", SnapshotID: debug.SnapshotID, ExpiresAt: debug.ExpiresAt, Token: "session-token-canary"})
				case !snapshot && r.Method == http.MethodPost && r.URL.Path == "/v1/sandboxes/"+sandboxID+"/checkout":
					var checkout api.SandboxCheckoutRequest
					if err := json.NewDecoder(r.Body).Decode(&checkout); err != nil || checkout != *debug.Checkout ||
						r.Header.Get("Idempotency-Key") != "job-debug-checkout-"+sandboxID {
						t.Errorf("debug checkout = %+v, %v", checkout, err)
					}
					_ = json.NewEncoder(w).Encode(api.SandboxCheckout{SandboxID: sandboxID, Repository: "acme/repo", CommitSHA: commit, Workdir: repoWorkdir})
				default:
					t.Errorf("unexpected debug request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
			})
			for range 2 {
				stdout.Reset()
				args := []string{"--json", "sandbox", "job", "debug", jobID, "--key", "repeat-debug"}
				code := main.Run(args)
				var result api.SandboxJobDebugSession
				if code != 0 || json.Unmarshal(stdout.Bytes(), &result) != nil || result.SandboxID != sandboxID ||
					result.Workdir != workdir || !result.Ready || result.TemplateBuildID != "pinned-build" ||
					strings.Contains(stdout.String(), "session-token-canary") {
					t.Fatalf("debug exited %d, output %s %s", code, stdout, stderr)
				}
			}
		})
	}
}
