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
