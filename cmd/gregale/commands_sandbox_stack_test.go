package main_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxSessionStackCLI(t *testing.T) {
	file := filepath.Join(t.TempDir(), "stack.yaml")
	save := func(data string) {
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var calls []string
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if sandboxCommandRoute(t, w, r, "stack-token") {
			return
		}
		calls = append(calls, r.Method)
		if r.URL.Path != commandSandbox+"/stack" {
			t.Errorf("path %s", r.URL)
		}
		if r.Method == http.MethodPut {
			var req api.SandboxStackRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.Services["app"].DependsOn["db"] != "ready" || !slices.Equal(req.Services["app"].Command, []string{"node", "api.js"}) {
				t.Errorf("stack %+v", req)
			}
		}
		_ = json.NewEncoder(w).Encode(api.SandboxStack{State: "starting", Items: []api.SandboxStackItem{
			{Name: "db", State: "pending"}, {Name: "app", State: "pending", BlockedBy: "db", Condition: "ready"}}})
	})
	save(`services:
  db:
    cmd: ["redis-server"]
    readiness: {port: 6379}
  app:
    cmd: ["node", "api.js"]
    depends_on: {db: ready}
`)
	up := []string{"sandbox", "session", "stack", "up", commandSandboxID, "--file", file}
	if code := main.Run(up); code != 0 || !strings.Contains(stdout.String(), "requires db ready") {
		t.Fatal(code, stdout, stderr)
	}
	for _, verb := range []string{"status", "down"} {
		stdout.Reset()
		if code := main.Run([]string{"--json", "sandbox", "session", "stack", verb, commandSandboxID}); code != 0 || !json.Valid(stdout.Bytes()) {
			t.Fatal(code, stdout, stderr)
		}
	}
	for _, bad := range []string{"services: {}", "services: {db: {cmd: [run], extra: private-value}}", "services: {db: {cmd: [run], depends_on: {db: running}}}", "services: {db: {cmd: [run]}}\n---\nservices: {}"} {
		save(bad)
		if main.Run(up) == 0 || strings.Contains(stderr.String(), "private-value") {
			t.Fatal(bad, stderr)
		}
	}
	if !slices.Equal(calls, []string{"PUT", "GET", "DELETE"}) {
		t.Fatal(calls)
	}
}

func TestSandboxStackWaitRetryCLI(t *testing.T) {
	file := filepath.Join(t.TempDir(), "stack.yaml")
	if err := os.WriteFile(file, []byte("services: {api: {cmd: [app]}}"), 0600); err != nil {
		t.Fatal(err)
	}
	var calls int
	stdout, stderr := commandSandboxCLI(t, func(w http.ResponseWriter, r *http.Request) {
		if sandboxCommandRoute(t, w, r, "stack-token") {
			return
		}
		calls++
		ms := int64(142)
		out := api.SandboxStack{State: "starting", WaitOutcome: "timeout", Items: []api.SandboxStackItem{{Name: "api", State: "pending", Attempt: 2, StartupMillis: &ms}}}
		switch r.Method + " " + strings.TrimPrefix(r.URL.Path, commandSandbox) {
		case "PUT /stack":
			var req api.SandboxStackRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil || req.WaitMillis != 60000 {
				t.Errorf("up %+v", req)
			}
			out.State, out.WaitOutcome = "running", "ready"
			out.Items[0].State = "running"
			out.Items[0].Service = &api.SandboxService{Name: "api", State: "running", Handle: "c0123456789abcdef"}
		case "GET /stack/wait":
			if r.URL.RawQuery != "wait_ms=250" {
				t.Error(r.URL)
			}
		case "POST /stack/retry":
			var req api.SandboxStackRetryRequest
			if json.NewDecoder(r.Body).Decode(&req) != nil {
				t.Error("retry decode")
			}
			if req.Failed {
				if req.Service != "" || req.WaitMillis != 0 {
					t.Errorf("all %+v", req)
				}
				out.WaitOutcome = ""
			} else {
				if req.Service != "api" || req.WaitMillis != 5000 || req.IdempotencyKey != "try-1" {
					t.Errorf("one %+v", req)
				}
				out.State, out.WaitOutcome, out.Replayed = "degraded", "failed", true
				out.Items[0].State, out.Items[0].Reason = "failed", "start_failed"
			}
		default:
			t.Errorf("unexpected request %s", r.URL)
		}
		_ = json.NewEncoder(w).Encode(out)
	})
	run := func(op string, args ...string) int {
		stdout.Reset()
		stderr.Reset()
		return main.Run(append([]string{"sandbox", "session", "stack", op, commandSandboxID}, args...))
	}
	if run("up", "--wait", "--file", file) != 0 || !strings.Contains(stdout.String(), "wait=ready") || !strings.Contains(stdout.String(), "attempt=2 startup=142ms") {
		t.Fatal(stdout, stderr)
	}
	if run("wait", "--timeout", "250ms", "--json") == 0 || !json.Valid(stdout.Bytes()) || !strings.Contains(stdout.String(), "timeout") {
		t.Fatal(stdout, stderr)
	}
	if run("retry", "--service", "api", "--wait", "--timeout", "5s", "--idempotency-key", "try-1") == 0 || !strings.Contains(stdout.String(), "wait=failed replayed") {
		t.Fatal(stdout, stderr)
	}
	if run("retry", "--failed") != 0 {
		t.Fatal(stdout, stderr)
	}
	for _, args := range [][]string{{"retry"}, {"retry", "--service", "db", "--failed"}, {"retry", "--failed", "--timeout", "2s"}, {"wait", "--timeout", "0s"}, {"wait", "--timeout", "61s"}, {"wait", "--timeout", "1us"}} {
		if run(args[0], args[1:]...) == 0 {
			t.Fatal(args)
		}
	}
	if calls != 4 {
		t.Fatal(calls)
	}
}
