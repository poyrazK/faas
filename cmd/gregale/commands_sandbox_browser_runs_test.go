package main_test

// adr: 20261223230500 §6 — `gregale sandbox browser run` sends a page and a
// goal in one request, waits for the run on the session it names and prints
// the answer; a request apid would refuse is refused before it is sent.

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

const testBrowserRunIntegration = "4f6c2a51-0b8e-4c55-9d7a-2f3e1c0b9a11"

type fakeBrowserRunsAPI struct {
	mu   sync.Mutex
	reqs []api.SandboxBrowserRunRequest
	gets int
}

func (f *fakeBrowserRunsAPI) serve(t *testing.T) {
	t.Helper()
	answer := "The blue mug costs $6."
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		run := api.SandboxDesktopRun{ID: "run-1", SandboxID: "sbx-1", State: api.SandboxDesktopRunQueued, Model: "m", MaxSteps: 40}
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/browser-runs":
			var req api.SandboxBrowserRunRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			f.reqs = append(f.reqs, req)
			w.WriteHeader(http.StatusAccepted)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sandboxes/sbx-1/runs/run-1":
			f.gets++
			run.State, run.Answer, run.Steps = api.SandboxDesktopRunSucceeded, &answer, 3
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sandboxes/sbx-1/runs/run-1/cancel":
			run.State = api.SandboxDesktopRunCancelled
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.Path, http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(run)
	}))
	t.Cleanup(srv.Close)
	main.ResetJSONOut(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "fp_test_x")
}

func TestSandboxBrowserRunWaitsAndPrintsTheAnswer(t *testing.T) {
	f := &fakeBrowserRunsAPI{}
	f.serve(t)
	t.Setenv("SHOP_PASSWORD", "hunter2")
	stdout, restore := main.CaptureStdout(t)
	code := main.Run([]string{"sandbox-browser", "run", "https://shop.example.com", "--goal", "Price of the blue mug", "--integration", testBrowserRunIntegration,
		"--model", "m", "--view", "screenshots", "--profile", "shop", "--record", "--label", "team=ops", "--lifetime", "90s",
		"--type-credential", "shop=shop/PASSWORD@login.example.com", "--type-credential-value", "code=SHOP_PASSWORD@login.example.com"})
	restore()
	if code != 0 || !strings.Contains(stdout.String(), "The blue mug costs $6.") || f.gets != 1 || len(f.reqs) != 1 {
		t.Fatalf("exit %d after %d reads and %d requests: %s", code, f.gets, len(f.reqs), stdout)
	}
	req := f.reqs[0]
	if req.StartURL != "https://shop.example.com" || req.Goal != "Price of the blue mug" || req.View != api.SandboxBrowserRunViewScreenshots ||
		req.Confirm != api.SandboxBrowserRunConfirmAsk || !req.Record || req.LifetimeS != 90 || req.Labels["team"] != "ops" ||
		req.BrowserProfile == nil || req.BrowserProfile.Name != "shop" {
		t.Errorf("sent %+v", req)
	}
	if len(req.Credentials) != 2 || !req.Credentials[0].Typed() || req.Credentials[0].Secret == nil || req.Credentials[1].Value != "hunter2" {
		t.Errorf("sent credentials %+v", req.Credentials)
	}
}

func TestSandboxBrowserRunRefusesBeforeSending(t *testing.T) {
	f := &fakeBrowserRunsAPI{}
	f.serve(t)
	for name, args := range map[string][]string{
		"no goal":              {"run", "https://shop.example.com", "--integration", testBrowserRunIntegration, "--model", "m"},
		"no page":              {"run", "--goal", "g", "--integration", testBrowserRunIntegration, "--model", "m"},
		"a private page":       {"run", "http://10.0.0.1/", "--goal", "g", "--integration", testBrowserRunIntegration, "--model", "m"},
		"an unknown view":      {"run", "https://shop.example.com", "--goal", "g", "--integration", testBrowserRunIntegration, "--model", "m", "--view", "video"},
		"a list of runs":       {"runs", "list", "sbx-1"},
		"mode with no profile": {"run", "https://shop.example.com", "--goal", "g", "--integration", testBrowserRunIntegration, "--model", "m", "--profile-mode", "read_only"},
	} {
		if code := main.Run(append([]string{"sandbox-browser"}, args...)); code == 0 {
			t.Errorf("%s: exit 0", name)
		}
	}
	if len(f.reqs) != 0 {
		t.Errorf("sent %d requests", len(f.reqs))
	}
}

func TestSandboxBrowserRunNoWaitAndCancel(t *testing.T) {
	f := &fakeBrowserRunsAPI{}
	f.serve(t)
	stdout, restore := main.CaptureStdout(t)
	started := main.Run([]string{"sandbox-browser", "run", "https://shop.example.com", "--goal", "g", "--integration", testBrowserRunIntegration, "--model", "m", "--no-wait"})
	cancelled := main.Run([]string{"sandbox-browser", "runs", "cancel", "sbx-1", "run-1"})
	restore()
	if started != 0 || cancelled != 0 || f.gets != 0 || !strings.Contains(stdout.String(), "queued") || !strings.Contains(stdout.String(), "cancelled") {
		t.Errorf("exits %d and %d after %d reads: %s", started, cancelled, f.gets, stdout)
	}
}
