package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/objectreadprobe"
	"github.com/onebox-faas/faas/pkg/objectreadprobe/handoff"
)

func TestCmdBindingsVerifyRestoredObject(t *testing.T) {
	const deployment = "a21a0f00-0000-4000-9000-000000000001"
	sum := sha256.Sum256([]byte("restored object"))
	spec := objectreadprobe.Spec{Prefix: "ASSETS", Endpoint: "https://s3.gregale.dev", Region: "us-east-1",
		Bucket: "restored", Key: "reports/test + file.json", SHA256: base64.StdEncoding.EncodeToString(sum[:])}
	for _, code := range []string{"verified", "checksum_mismatch", "invalid_probe_report", "expired_probe_file", "conflicting_probe_flags"} {
		t.Run(code, func(t *testing.T) {
			rejectLocally := code == "expired_probe_file" || code == "conflicting_probe_flags"
			task := api.AppTaskResponse{
				ID: "task-1", AppID: "app-1", DeploymentID: deployment, DeploymentScope: "production",
				Kind: api.AppTaskKindManual, Command: spec.Args(), Status: api.AppTaskStatusQueued,
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if rejectLocally {
					t.Errorf("invalid probe flags or file reached the API: %s %s", r.Method, r.URL)
				}
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/api/bindings":
					if r.URL.Query().Get("deployment_id") != deployment {
						t.Errorf("binding inventory request missing deployment: %s", r.URL)
					}
					_ = json.NewEncoder(w).Encode(api.AppBindingInventory{App: "api", VerificationScope: "production",
						RequestedDeploymentID: deployment, VerificationDeploymentID: deployment})
				case r.Method == http.MethodPost && r.URL.Path == "/v1/apps/api/tasks":
					var request api.CreateAppTaskRequest
					if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.SmokeDeploymentID != deployment ||
						request.VerificationDeploymentID != "" || request.CommandShell || !slices.Equal(request.Command, spec.Args()) {
						t.Errorf("unexpected task request: %+v %v", request, err)
					}
					_ = json.NewEncoder(w).Encode(task)
				case r.Method == http.MethodGet && r.URL.Path == "/v1/apps/api/tasks/task-1":
					done := task
					guest := api.ObjectStorageReadProbeReport{Prefix: spec.Prefix, Code: "verified", Passed: true, SHA256: spec.SHA256, Bytes: 15}
					exit := 0
					done.Status = api.AppTaskStatusSucceeded
					if code == "checksum_mismatch" {
						exit, done.Status = 1, api.AppTaskStatusFailed
						guest.Passed, guest.Code, guest.SHA256 = false, code, ""
					}
					if code == "invalid_probe_report" {
						guest.SHA256 = "bad digest"
					}
					body, _ := json.Marshal(guest)
					done.StdoutTail, done.ExitCode = string(body), &exit
					_ = json.NewEncoder(w).Encode(done)
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			t.Setenv("FAAS_API", server.URL)
			t.Setenv("FAAS_TOKEN", "fp_live_test")
			var stdout, stderr bytes.Buffer
			oldOut, oldErr, oldJSON := osStdout, osStderr, jsonOutput
			osStdout, osStderr, jsonOutput = &stdout, &stderr, true
			t.Cleanup(func() { osStdout, osStderr, jsonOutput = oldOut, oldErr, oldJSON })
			args := []string{"app", "binding", "verify", "api", "--release", deployment,
				"--object-storage", spec.Prefix, "--poll-interval", "1ms", "--wait-timeout", "1s"}
			if code == "verified" || rejectLocally {
				now := time.Now().UTC()
				file := handoff.File{
					Version: handoff.Version, SnapshotID: "ABCDEFGHIJKLMNOPQRSTUVWXYZ", ManifestSHA256: spec.SHA256,
					VerifiedAt: now.Add(-2 * time.Hour), ExpiresAt: now.Add(time.Hour), Endpoint: spec.Endpoint,
					Region: spec.Region, Bucket: spec.Bucket, Key: spec.Key, SHA256: spec.SHA256, Bytes: 15,
				}
				if code == "expired_probe_file" {
					file.ExpiresAt = now.Add(-time.Hour)
				}
				body, err := json.Marshal(file)
				if err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(t.TempDir(), "probe.json")
				if err := os.WriteFile(path, body, 0600); err != nil {
					t.Fatal(err)
				}
				args = append(args, "--probe-file", path)
				if code == "conflicting_probe_flags" {
					args = append(args, "--expected-region", spec.Region)
				}
			} else {
				args = append(args, "--object-key", spec.Key, "--expected-sha256", spec.SHA256,
					"--expected-bucket", spec.Bucket, "--expected-endpoint", spec.Endpoint)
			}
			if rejectLocally {
				captured, restore := captureStderr(t)
				exit := run(args)
				restore()
				want := "restore probe file has expired"
				if code == "conflicting_probe_flags" {
					want = "cannot be combined with explicit object settings"
				}
				var problem api.Problem
				if err := json.Unmarshal([]byte(captured.String()), &problem); err != nil ||
					exit != 1 || problem.Code != "invalid_request" || !strings.Contains(problem.Detail, want) {
					t.Fatalf("exit=%d stdout=%s stderr=%s decode=%v", exit, &stdout, captured.String(), err)
				}
				return
			}
			exit := run(args)
			var report api.ObjectStorageReadProbeReport
			if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || report.Code != code ||
				report.DeploymentID != deployment || report.Passed != (code == "verified") || (exit == 0) != report.Passed {
				t.Fatalf("exit=%d stdout=%s stderr=%s decode=%v", exit, &stdout, &stderr, err)
			}
		})
	}
}
