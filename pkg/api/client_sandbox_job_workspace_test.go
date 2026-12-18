package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestRerunSandboxJobFromWorkspaceRetriesTransientPolling(t *testing.T) {
	const origin = "84b2c354-dc61-4963-8ccf-85eeb61cd443"
	const sandbox = "a80626d4-caf9-4bc8-b01a-6c5645754f24"
	const snapshot = "e373a77e-b890-43b2-9ecd-7fe9e7e1cceb"
	const child = "44ea133c-9d7b-4d15-b33a-acfc5ec6ca46"
	for _, tc := range []struct {
		name         string
		busy         bool
		captureFails bool
		submitFails  bool
		captures     int32
		submissions  int32
	}{
		{name: "temporary poll failure", captures: 3, submissions: 1},
		{name: "recorded capture failure", captureFails: true, captures: 2},
		{name: "busy poll preserves recorded failure", busy: true, captureFails: true, captures: 3},
		{name: "submission failure", submitFails: true, captures: 3, submissions: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var captures, submissions atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodPost || r.Header.Get("Idempotency-Key") != "edit-1" {
					t.Errorf("request = %s %s, idempotency key %q", r.Method, r.URL.Path, r.Header.Get("Idempotency-Key"))
				}
				switch r.URL.Path {
				case "/v1/sandbox-jobs/" + origin + "/workspace-source":
					request := captures.Add(1)
					polling := r.URL.Query().Get(api.SandboxWorkspaceCapturePollParam) == "1"
					if polling != (request != 1) {
						t.Errorf("capture request %d has poll=%t", request, polling)
					}
					if tc.busy && request == 2 {
						api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeSandboxWorkspaceCaptureBusy,
							"Workspace capture unavailable", "cleanup is in progress"))
						return
					}
					if tc.captureFails && request >= 2 {
						api.WriteProblem(w, api.ErrCapacity("archive write failed").
							WithHeader(api.SandboxWorkspaceCaptureOutcomeHeader, api.SandboxWorkspaceCaptureOutcomeFailed))
						return
					}
					switch request {
					case 1:
						w.WriteHeader(http.StatusAccepted)
						_ = json.NewEncoder(w).Encode(api.CaptureSandboxJobWorkspaceResponse{Pending: true})
					case 2:
						http.Error(w, "proxy temporarily unavailable", http.StatusServiceUnavailable)
					default:
						_ = json.NewEncoder(w).Encode(api.CaptureSandboxJobWorkspaceResponse{SnapshotID: snapshot})
					}
				case "/v1/sandbox-jobs/" + origin + "/rerun-workspace":
					submissions.Add(1)
					if tc.submitFails {
						http.Error(w, "submission temporarily unavailable", http.StatusServiceUnavailable)
						return
					}
					_ = json.NewEncoder(w).Encode(api.SandboxJob{ID: child})
				default:
					t.Errorf("unexpected route %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			job, err := api.NewClient(server.URL, "test-token").RerunSandboxJobFromWorkspace(ctx, origin, "edit-1",
				api.SandboxJobWorkspaceRerunRequest{SandboxJobWorkspaceSource: api.SandboxJobWorkspaceSource{SandboxID: sandbox, Workdir: "/workspace"}})
			switch {
			case tc.captureFails:
				if err == nil || !strings.Contains(err.Error(), "archive write failed") {
					t.Fatalf("recorded capture failure = %v", err)
				}
			case tc.submitFails:
				if err == nil || !strings.Contains(err.Error(), "503") {
					t.Fatalf("submission failure = %v", err)
				}
			default:
				if err != nil || job.ID != child {
					t.Fatalf("rerun = %q, %v", job.ID, err)
				}
			}
			if captures.Load() != tc.captures || submissions.Load() != tc.submissions {
				t.Fatalf("requests = %d captures, %d submissions", captures.Load(), submissions.Load())
			}
		})
	}
}
