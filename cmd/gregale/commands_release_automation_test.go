package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestReleaseAutomationResumeUsesPausedGeneration(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/apps/shop/release-automation" {
			t.Errorf("unexpected route %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodGet {
			main.WriteJSONTest(w, api.ReleaseAutomation{Mode: api.ReleaseAutomationPaused, Generation: 3, Blocker: "rollback"})
			return
		}
		var request api.SetReleaseAutomationRequest
		if r.Method != http.MethodPut || json.NewDecoder(r.Body).Decode(&request) != nil ||
			request.Enabled == nil || !*request.Enabled || request.ExpectedGeneration == nil || *request.ExpectedGeneration != 3 {
			t.Errorf("resume did not use the reviewed policy generation: %+v", request)
			w.WriteHeader(400)
			return
		}
		main.WriteJSONTest(w, api.ReleaseAutomation{Mode: api.ReleaseAutomationEnabled, Generation: 4})
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	stdout, restore := main.CaptureStdout(t)
	defer restore()
	if code := main.Run([]string{"release", "automation", "resume", "--app", "shop"}); code != 0 || !strings.Contains(stdout.String(), "shop automatic promotion · enabled") {
		t.Fatalf("resume exit %d, output %s", code, stdout.String())
	}
}

func TestReleaseAutomationEnableBalancedRollout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/apps/shop/release-automation":
			main.WriteJSONTest(w, api.ReleaseAutomation{Mode: api.ReleaseAutomationDisabled})
		case "PUT /v1/apps/shop/release-automation":
			var request api.SetReleaseAutomationRequest
			if json.NewDecoder(r.Body).Decode(&request) != nil || request.Rollout != api.ReleaseAutomationBalanced ||
				request.Enabled == nil || !*request.Enabled {
				t.Errorf("wrong policy update: %+v", request)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			main.WriteJSONTest(w, api.ReleaseAutomation{Mode: api.ReleaseAutomationEnabled, Rollout: request.Rollout, Generation: 1})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	stdout, restore := main.CaptureStdout(t)
	defer restore()
	if code := main.Run([]string{"release", "automation", "enable", "--app", "shop", "--rollout", "balanced"}); code != 0 ||
		!strings.Contains(stdout.String(), "enabled · balanced") {
		t.Fatalf("enable exit %d, output %s", code, stdout.String())
	}
}

func TestReleaseAutomationStatusJSON(t *testing.T) {
	main.ResetJSONOut(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/apps/shop/release-automation" {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		main.WriteJSONTest(w, api.ReleaseAutomation{Mode: api.ReleaseAutomationEnabled, Generation: 2})
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	stdout, restore := main.CaptureStdout(t)
	defer restore()
	var policy api.ReleaseAutomation
	code := main.Run([]string{"--json", "release", "automation", "status", "--app", "shop"})
	if code != 0 || json.Unmarshal([]byte(stdout.String()), &policy) != nil || policy.Mode != api.ReleaseAutomationEnabled || policy.Generation != 2 {
		t.Fatalf("status --json exit %d, output %s", code, stdout.String())
	}
}

func TestReleaseOpenNotFoundJSON(t *testing.T) {
	main.ResetJSONOut(t)
	const link = "https://github.com/acme/shop/pull/7"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/releases/rebuild-lookup" || r.URL.Query().Get("url") != link {
			t.Errorf("unexpected %s", r.URL)
			http.NotFound(w, r)
			return
		}
		main.WriteJSONTest(w, api.ReleaseRebuildLookup{SourceURL: link, Choices: []api.ReleaseRebuildChoice{}})
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	stdout, restore := main.CaptureStdout(t)
	defer restore()
	var result struct {
		Status    string `json:"status"`
		SourceURL string `json:"source_url"`
	}
	code := main.Run([]string{"--json", "release", "open", link})
	if code != 1 || json.Unmarshal([]byte(stdout.String()), &result) != nil || result.Status != "not_found" || result.SourceURL != link {
		t.Fatalf("open --json exit %d, output %s", code, stdout.String())
	}
}
