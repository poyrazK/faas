package main_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobCLIDefinitionMatchesFlags(t *testing.T) {
	const snapshotID = "f78dd533-0cc1-458e-9322-504aff526833"
	for _, tt := range []struct {
		name   string
		source api.SandboxCheckoutRequest
		snap   string
		flags  []string
	}{
		{
			name: "snapshot", snap: snapshotID, flags: []string{"--snapshot", snapshotID},
		},
		{
			name:   "repository",
			source: api.SandboxCheckoutRequest{Repository: "acme/service", Ref: "refs/heads/main", InstallationID: 17},
			flags:  []string{"--repo", "acme/service", "--ref", "refs/heads/main", "--install-id", "17"},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			argv := []string{"./scripts/integration-test", "sample input"}
			want := api.CreateSandboxJobRequest{
				SandboxCheckoutRequest: tt.source, SnapshotID: tt.snap,
				Command: argv, Template: "project-test", TimeoutSeconds: 45, Artifact: "reports",
				Network: &api.SandboxNetwork{Mode: api.SandboxNetworkWeb, Allow: []string{"example.com"}, Deny: []string{"admin.example.com"}},
				Secrets: []api.SandboxJobSecretRef{{Env: "TOKEN", Reference: "demo/test/TOKEN"}},
			}
			body, err := json.Marshal(struct {
				Version int `json:"version"`
				api.CreateSandboxJobRequest
			}{Version: 1, CreateSandboxJobRequest: want})
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(t.TempDir(), "sandbox-job.json")
			if err := os.WriteFile(path, body, 0o600); err != nil {
				t.Fatal(err)
			}
			var submits, checks atomic.Int32
			stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
				var got api.CreateSandboxJobRequest
				var reply any
				var err error
				switch {
				case r.Method == http.MethodPost && r.URL.Path == "/v1/sandbox-jobs":
					submits.Add(1)
					if r.Header.Get("Idempotency-Key") != "same-settings" {
						t.Error("file invocation lost the explicit submission key")
					}
					err = json.NewDecoder(r.Body).Decode(&got)
					reply = api.SandboxJob{ID: snapshotID, State: api.SandboxJobQueued}
				case r.Method == http.MethodPost && r.URL.Path == "/v1/sandbox-jobs/check":
					checks.Add(1)
					var check api.SandboxJobCheckRequest
					err = json.NewDecoder(r.Body).Decode(&check)
					got = check.CreateSandboxJobRequest
					if check.LocalSourceBytes != 0 {
						t.Error("preflight reported an unexpected local source")
					}
					reply = api.SandboxJobCheck{}
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
					return
				}
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Errorf("job request = %+v, %v, want %+v", got, err, want)
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(reply)
			})
			jobFlags := append([]string{
				"--template", "project-test", "--timeout", "45s", "--artifact", "reports",
				"--network", "web", "--allow-domain", "example.com", "--deny-domain", "admin.example.com",
				"--secret", "TOKEN=demo/test/TOKEN",
			}, tt.flags...)
			for _, mode := range [][]string{{"--detach", "--key", "same-settings"}, {"--check"}} {
				prefix := append([]string{"--json", "sandbox", "job", "run"}, mode...)
				flagArgs := slices.Concat(prefix, jobFlags, []string{"--"}, argv)
				fileArgs := append(prefix, "--file", path)
				for _, args := range [][]string{flagArgs, fileArgs} {
					stdout.Reset()
					stderr.Reset()
					if code := main.Run(args); code != 0 {
						t.Fatalf("sandbox job invocation exited %d: %s %s", code, stdout, stderr)
					}
				}
			}
			if submits.Load() != 2 || checks.Load() != 2 {
				t.Fatalf("submissions = %d, checks = %d", submits.Load(), checks.Load())
			}
		})
	}
}

func TestSandboxJobCLIRejectsMalformedDefinitionBeforeCallingAPI(t *testing.T) {
	const valid = `{"version":1,"source":".","command":["true"]}`
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("invalid definition reached %s %s", r.Method, r.URL.Path)
		http.NotFound(w, r)
	})
	for _, tt := range []struct {
		name, body, message string
		extra               []string
	}{
		{"typo", `{"version":1,"sorce":".","command":["true"]}`, `unknown field "sorce"`, nil},
		{"nested typo", `{"version":1,"source":".","network":{"mode":"web","alow":[]},"command":["true"]}`, `unknown field "alow"`, nil},
		{"duplicate", `{"version":1,"source":".","network":{"mode":"none","MODE":"web"},"command":["true"]}`, `duplicate sandbox job definition field "mode"`, nil},
		{"secret value", `{"version":1,"source":".","secrets":[{"env":"TOKEN","value":"example-value"}],"command":["true"]}`, `unknown field "value"`, nil},
		{"version", `{"version":2,"source":".","command":["true"]}`, "version must be 1", nil},
		{"trailing value", valid + "{}", "one valid JSON value", nil},
		{"conflicting sources", `{"version":1,"source":".","repository":"acme/service","command":["true"]}`, "mutually exclusive", nil},
		{"invalid mode", `{"version":1,"source":".","network":{"mode":"wev"},"command":["true"]}`, "network.mode must be", nil},
		{"empty flag override", valid, "--file cannot be combined with --template", []string{"--template="}},
		{"argv override", valid, "put the command in the file", []string{"--", "true"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "sandbox-job.json")
			if err := os.WriteFile(path, []byte(tt.body), 0o600); err != nil {
				t.Fatal(err)
			}
			stdout.Reset()
			stderr.Reset()
			args := append([]string{"sandbox", "job", "run", "--file", path}, tt.extra...)
			if code := main.Run(args); code == 0 || !strings.Contains(stdout.String()+stderr.String(), tt.message) {
				t.Fatalf("invalid definition exited %d: %s %s", code, stdout, stderr)
			}
		})
	}
}
