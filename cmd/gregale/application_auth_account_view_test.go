package main_test

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

// Application Auth follows the account's capability view, like the realtime
// preview: an account the application_auth flag releases it to (and the
// hosted MCP tools acting for it) runs `gregale auth` without
// FAAS_APPLICATION_AUTH_ENABLED in its environment.
func TestApplicationAuthFollowsAccountView(t *testing.T) {
	t.Setenv("FAAS_APPLICATION_AUTH_ENABLED", "")
	if main.ApplicationAuthInView(true) {
		t.Fatal("tier defaults (logged out, unconfirmed) must hide application Auth")
	}
	if !main.ApplicationAuthInView(false) {
		t.Fatal("an account view that hides nothing must show application Auth")
	}
	if main.ApplicationAuthInView(false, "application-auth") {
		t.Fatal("an account apid hides application-auth from must not see it")
	}
}

func TestApplicationAuthRunsForReleasedAccount(t *testing.T) {
	api := &capabilitiesAPI{}
	server := httptest.NewServer(api)
	defer server.Close()
	clearCapabilityReleaseAll(t)
	t.Setenv("FAAS_APPLICATION_AUTH_ENABLED", "")
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	t.Setenv("FAAS_COMPLETION_CACHE_PATH", filepath.Join(t.TempDir(), "cache.json"))

	api.setHidden("application-auth")
	if code, stderr := runAuthStatus(t); code == 0 || !strings.Contains(stderr, `unknown command "auth"`) {
		t.Fatalf("unreleased auth status = %d %q, want unknown command", code, stderr)
	}

	main.ResetCapabilityView()
	t.Setenv("FAAS_COMPLETION_CACHE_PATH", filepath.Join(t.TempDir(), "cache.json"))
	api.setHidden()
	if _, stderr := runAuthStatus(t); strings.Contains(stderr, "unknown command") {
		t.Fatalf("released auth status must run: %q", stderr)
	}
}

// runAuthStatus runs `auth status` with os.Stderr captured: the dispatch
// refusal writes there directly.
func runAuthStatus(t *testing.T) (int, string) {
	t.Helper()
	stderr, restore := main.CaptureStderr(t)
	code, _, pkgErr := runCLI(t, "auth", "status", "shop-auth")
	restore()
	return code, stderr.String() + pkgErr
}
