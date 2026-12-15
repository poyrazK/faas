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

// release automation and release open answer --json with the policy and
// the lookup, not their text.
func TestReleaseAutomationAndOpenJSON(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/apps/shop/release-automation":
			main.WriteJSONTest(w, api.ReleaseAutomation{Mode: api.ReleaseAutomationDisabled})
		case "PUT /v1/apps/shop/release-automation":
			main.WriteJSONTest(w, api.ReleaseAutomation{Mode: api.ReleaseAutomationEnabled, Generation: 1})
		case "GET /v1/releases/rebuild-lookup":
			main.WriteJSONTest(w, api.ReleaseRebuildLookup{SourceURL: r.URL.Query().Get("link")})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")

	stdout, restore := main.CaptureStdout(t)
	code := main.Run([]string{"--json", "release", "automation", "enable", "--app", "shop"})
	restore()
	var policy api.ReleaseAutomation
	if code != 0 || json.Unmarshal(stdout.Bytes(), &policy) != nil || policy.Mode != api.ReleaseAutomationEnabled {
		t.Fatalf("release automation --json exit %d, output %s", code, stdout.String())
	}

	stdout, restore = main.CaptureStdout(t)
	main.Run([]string{"--json", "release", "open", "https://github.com/acme/shop/pull/7"})
	restore()
	if !strings.Contains(stdout.String(), `"status"`) || !json.Valid(stdout.Bytes()) {
		t.Fatalf("release open --json output %s", stdout.String())
	}
}
