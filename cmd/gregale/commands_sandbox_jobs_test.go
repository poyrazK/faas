package main_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxJobCLIReusesKeyAndReadsRetainedLogs(t *testing.T) {
	const id = "0a095ba6-8793-476e-b0b2-9fb3dac80e34"
	const job = "/v1/sandbox-jobs/" + id
	const ref = "demo/test/PROVIDER_TOKEN"
	const secretPath = "/v1/sandbox-job-secrets/" + ref
	const secretValue = "test-credential-from-stdin"
	argv := []string{"npm", "test", "--json", "argument with spaces"}
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fp_command_fixture" {
			t.Error("job does not use the account credential")
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPut && r.URL.Path == secretPath:
			var request api.PutSandboxJobSecretRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.Value != secretValue {
				t.Error("set did not send the stdin credential")
			}
			_ = json.NewEncoder(w).Encode(api.SandboxJobSecret{Reference: ref, Version: 1})
		case r.Method == http.MethodDelete && r.URL.Path == secretPath:
			w.WriteHeader(http.StatusNoContent)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandbox-jobs":
			var request api.CreateSandboxJobRequest
			err := json.NewDecoder(r.Body).Decode(&request)
			if err != nil || request.Repository != "acme/api" || request.Ref != "main" || request.Artifact != "test-results" ||
				request.TimeoutSeconds != 45 || !reflect.DeepEqual(request.Secrets, []api.SandboxJobSecretRef{{Env: "TOKEN", Reference: ref}}) ||
				!reflect.DeepEqual(request.Command, argv) || r.Header.Get("Idempotency-Key") != "same-run" {
				t.Errorf("unexpected job request %+v, %v", request, err)
			}
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(api.SandboxJob{ID: id, SandboxID: commandSandboxID, State: api.SandboxJobQueued, Repository: "acme/api"})
		case r.Method == http.MethodGet && r.URL.Path == job+"/logs":
			if r.URL.Query().Get("stdout_offset") != "2" || r.URL.Query().Get("stderr_offset") != "0" {
				t.Errorf("unexpected log cursor %s", r.URL.RawQuery)
			}
			_ = json.NewEncoder(w).Encode(api.SandboxJobLogs{Stdout: []byte("done\n"), StdoutOffset: 7, Done: true})
		default:
			t.Errorf("unexpected CLI request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	})
	oldStdin := *main.OsStdin
	*main.OsStdin = strings.NewReader(secretValue + "\r\n")
	t.Cleanup(func() { *main.OsStdin = oldStdin })
	if code := main.Run([]string{"sandbox", "job", "secret", "set", ref, "--from-stdin"}); code != 0 ||
		!strings.Contains(stdout.String(), "version 1") || strings.Contains(stdout.String()+stderr.String(), secretValue) {
		t.Fatal("sandbox job secret set failed or printed secret material")
	}
	args := append([]string{"--json", "sandbox", "job", "run", "--repo", "acme/api", "--ref", "main", "--artifact", "test-results",
		"--timeout", "45s", "--key", "same-run", "--detach", "--secret", "TOKEN=" + ref, "--"}, argv...)
	for range 2 {
		stdout.Reset()
		stderr.Reset()
		var receipt api.SandboxJob
		if code := main.Run(args); code != 0 || json.Unmarshal(stdout.Bytes(), &receipt) != nil || receipt.ID != id {
			t.Fatalf("sandbox job run exited %d, output %s %s", code, stdout, stderr)
		}
	}
	stdout.Reset()
	stderr.Reset()
	if code := main.Run([]string{"sandbox", "job", "logs", id, "--follow", "--stdout-offset", "2"}); code != 0 || stdout.String() != "done\n" {
		t.Fatalf("sandbox job logs exited %d, output %s %s", code, stdout, stderr)
	}
	stdout.Reset()
	stderr.Reset()
	if code := main.Run([]string{"sandbox", "job", "secret", "revoke", ref}); code != 0 || !strings.Contains(stdout.String(), "Revoked "+ref) {
		t.Fatalf("sandbox job secret revoke exited %d, output %s %s", code, stdout, stderr)
	}
}

func TestSandboxJobCLIReadsAllAvailableTextLogPages(t *testing.T) {
	const id = "0a095ba6-8793-476e-b0b2-9fb3dac80e34"
	first := strings.Repeat("x", api.SandboxMCPStreamMaxBytes)
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("stdout_offset") {
		case "0":
			_ = json.NewEncoder(w).Encode(api.SandboxJobLogs{Stdout: []byte(first), StdoutOffset: int64(len(first))})
		case strconv.Itoa(len(first)):
			_ = json.NewEncoder(w).Encode(api.SandboxJobLogs{Stderr: []byte("later error"), StdoutOffset: int64(len(first)), StderrOffset: 11, Done: true})
		default:
			t.Errorf("unexpected log cursor %s", r.URL.RawQuery)
			http.NotFound(w, r)
		}
	})
	args := []string{"sandbox", "job", "logs", id}
	if code := main.Run(args); code != 0 || stdout.String() != first || stderr.String() != "later error" {
		t.Fatalf("text logs exited %d, stdout length %d, stderr %q", code, stdout.Len(), stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	var page api.SandboxJobLogs
	if code := main.Run(append([]string{"--json"}, args...)); code != 0 || json.Unmarshal(stdout.Bytes(), &page) != nil ||
		page.StdoutOffset != int64(len(first)) || page.Done || stderr.Len() != 0 {
		t.Fatalf("JSON log page exited %d, cursor %d, stderr %q", code, page.StdoutOffset, stderr.String())
	}
}

// The sandbox job dispatcher honours --json: list prints the API's page as
// JSON (json_parity_test inventories this dispatcher by its call).
func TestSandboxJobListPrintsJSON(t *testing.T) {
	const id = "0a095ba6-8793-476e-b0b2-9fb3dac80e34"
	stdout, _ := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/sandbox-jobs" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(api.SandboxJobList{Items: []api.SandboxJob{{ID: id, State: api.SandboxJobQueued}}})
	})
	original := *main.JsonOutput
	*main.JsonOutput = true
	t.Cleanup(func() { *main.JsonOutput = original })
	if code := main.CmdSandboxJobs([]string{"list"}); code != 0 {
		t.Fatalf("sandbox job list --json exited %d", code)
	}
	var page api.SandboxJobList
	if err := json.Unmarshal(stdout.Bytes(), &page); err != nil || len(page.Items) != 1 || page.Items[0].ID != id {
		t.Fatalf("stdout %q is not the job page: %v", stdout.String(), err)
	}
}
