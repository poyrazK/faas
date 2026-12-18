package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestSandboxCheckoutCLI(t *testing.T) {
	const id = "a87c61e7-3597-4235-97f6-273e80c97e26"
	const route = "/v1/sandboxes/" + id
	selection := api.SandboxCheckoutRequest{Repository: "acme/private", Ref: "refs/tags/v1", InstallationID: 42}
	receipt := api.SandboxCheckout{SandboxID: id, Repository: selection.Repository, Ref: selection.Ref,
		CommitSHA: "0123456789abcdef0123456789abcdef01234567", Workdir: "/workspace/checkout-dir/acme-private-0123456"}
	keys := make(chan string, 2)
	var checkouts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fp_checkout_fixture" {
			t.Error("checkout request lacks the account credential")
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == route:
			_ = json.NewEncoder(w).Encode(api.Sandbox{ID: id, State: "ready", Token: "sandbox-only"})
		case r.Method == http.MethodPost && r.URL.Path == route+"/checkout":
			var req api.SandboxCheckoutRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req != selection || r.Header.Get("Idempotency-Key") == "" {
				t.Errorf("checkout request = %+v, %v", req, err)
			}
			keys <- r.Header.Get("Idempotency-Key")
			if checkouts.Add(1) == 1 {
				api.WriteProblem(w, api.ErrCapacity("checkout receipt unavailable"))
				return
			}
			_ = json.NewEncoder(w).Encode(receipt)
		default:
			t.Errorf("unexpected checkout request %s %s", r.Method, r.URL)
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("GREGALE_API_URL", server.URL)
	t.Setenv("GREGALE_TOKEN", "fp_checkout_fixture")
	t.Setenv("GREGALE_NO_AGENT_HINT", "1")
	oldOut, oldErr, oldJSON := *main.OsStdout, *main.OsStderr, *main.JsonOutput
	defer func() { *main.OsStdout, *main.OsStderr, *main.JsonOutput = oldOut, oldErr, oldJSON }()
	var out, stderr bytes.Buffer
	*main.OsStdout, *main.OsStderr = &out, &stderr
	args := []string{"sandbox", "session", "checkout", id, selection.Repository,
		"--ref", selection.Ref, "--install-id", "42"}
	if code := main.Run(args); code == 0 {
		t.Fatalf("first checkout succeeded: %s %s", out.String(), stderr.String())
	}
	select {
	case key := <-keys:
		if key == "" || !strings.Contains(stderr.String(), key) {
			t.Fatalf("checkout did not print its retry key: %s", stderr.String())
		}
		args = append(args, "--idempotency-key", key)
		t.Cleanup(func() {
			select {
			case retry := <-keys:
				if retry != key {
					t.Errorf("retry used key %q, want %q", retry, key)
				}
			default:
				t.Error("checkout retry did not reach the API")
			}
		})
	default:
		t.Fatal("first checkout did not reach the API")
	}
	out.Reset()
	stderr.Reset()
	if code := main.Run(append([]string{"--json"}, args...)); code != 0 {
		t.Fatalf("checkout exited %d: %s %s", code, out.String(), stderr.String())
	}
	var got api.SandboxCheckout
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got != receipt {
		t.Fatalf("checkout receipt = %+v, %v (%s)", got, err, out.String())
	}
}
