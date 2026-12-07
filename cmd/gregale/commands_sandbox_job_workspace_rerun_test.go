package main_test

import (
	"encoding/json"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobCLIWorkspaceRerunRetriesTheSameSource(t *testing.T) {
	const origin = "ad40fae0-683c-4124-bfec-a73efef8615d"
	const session = "4bb0a3a0-545f-4780-97fa-2d7e53fd23a7"
	const snapshot = "3bbac83c-378a-489d-9a30-9240f4f2457c"
	const child = "0cc3ceec-d43b-4075-ba95-546de6ee23de"
	const key = "edit-1"
	const workdir = "/workspace/project"
	var captures, submissions atomic.Int32
	check := func(t *testing.T, actual api.SandboxJobWorkspaceRerunRequest) {
		t.Helper()
		if actual.SandboxID != session || actual.Workdir != workdir ||
			len(actual.Secrets) != 1 || actual.Secrets[0] != (api.SandboxJobSecretRef{Env: "KEY", Reference: "project/test/KEY"}) {
			t.Errorf("workspace rerun request = %+v", actual)
		}
	}
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		checkSandboxDirectoryAuthorization(t, r, "Bearer fp_command_fixture")
		if r.Method != http.MethodPost || r.Header.Get("Idempotency-Key") != key {
			t.Errorf("invalid workspace rerun request %s %s", r.Method, r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/sandbox-jobs/" + origin + "/workspace-source":
			var req api.SandboxJobWorkspaceRerunRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
			}
			check(t, req)
			if r.Header.Get("Prefer") != api.SandboxWorkspaceCapturePreference {
				t.Error("workspace capture did not request an asynchronous response")
			}
			switch captures.Add(1) {
			case 1:
				w.WriteHeader(http.StatusAccepted)
				_ = json.NewEncoder(w).Encode(api.CaptureSandboxJobWorkspaceResponse{Pending: true})
				return
			case 2:
				if r.URL.Query().Get(api.SandboxWorkspaceCapturePollParam) != "1" {
					t.Error("the CLI did not poll the pending capture")
				}
			default:
				w.Header().Set("Idempotent-Replayed", "true")
			}
			_ = json.NewEncoder(w).Encode(api.CaptureSandboxJobWorkspaceResponse{SnapshotID: snapshot})
		case "/v1/sandbox-jobs/" + origin + "/rerun-workspace":
			var req api.SubmitSandboxJobWorkspaceRerunRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.SnapshotID != snapshot {
				t.Errorf("rerun submission = %+v, %v", req, err)
			}
			check(t, req.SandboxJobWorkspaceRerunRequest)
			if submissions.Add(1) == 1 {
				api.WriteProblem(w, api.NewProblem(http.StatusConflict, "fixture_no_capacity", "No capacity", "retry the submission"))
				return
			}
			_ = json.NewEncoder(w).Encode(api.SandboxJob{ID: child, RerunOf: origin, State: api.SandboxJobQueued,
				SandboxID: "new-sandbox", SourceSnapshot: &api.SandboxSnapshot{ID: snapshot}})
		default:
			t.Errorf("unexpected workspace rerun request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	})
	args := []string{"--json", "sandbox", "job", "rerun", origin, "--from-session", session,
		"--workdir", "./project/", "--secret", "KEY=project/test/KEY", "--key", key, "--detach"}
	if code := main.Run(args); code == 0 || stdout.Len() != 0 {
		t.Fatalf("failed admission exited %d, output %s %s", code, stdout, stderr)
	}
	for range 2 {
		stdout.Reset()
		stderr.Reset()
		code := main.Run(args)
		var result api.SandboxJob
		if code != 0 || json.Unmarshal(stdout.Bytes(), &result) != nil || result.ID != child ||
			result.RerunOf != origin || result.SourceSnapshot == nil || result.SourceSnapshot.ID != snapshot {
			t.Fatalf("workspace replay exited %d, output %s %s", code, stdout, stderr)
		}
	}
	if captures.Load() != 4 || submissions.Load() != 3 {
		t.Fatalf("captures requested %d, admissions requested %d", captures.Load(), submissions.Load())
	}
}
