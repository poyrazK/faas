// adr: 20261225141924 — environments and promotions are beta; release sets,
// GitOps and full clones stay in preview, and the CLI shows a customer only
// the beta part.
package main_test

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestEnvironmentHelpShowsOnlyTheBeta(t *testing.T) {
	api := &capabilitiesAPI{}
	server := httptest.NewServer(api)
	defer server.Close()
	clearCapabilityReleaseAll(t)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	t.Setenv("FAAS_COMPLETION_CACHE_PATH", filepath.Join(t.TempDir(), "cache.json"))
	api.setHidden("environment-clones", "environment-gitops", "environment-release-sets", "native-postgres-operations")

	_, help, _ := runCLI(t, "environment", "--help")
	for _, verb := range []string{"create", "delete", "promote", "rollback", "history"} {
		if !listsCommand(help, verb) {
			t.Errorf("environment help lacks %q:\n%s", verb, help)
		}
	}
	for _, verb := range []string{"release-sets", "gitops", "qualify"} {
		if listsCommand(help, verb) {
			t.Errorf("environment help lists the preview verb %q", verb)
		}
	}
	_, help, _ = runCLI(t, "environment", "promote", "--help")
	if !strings.Contains(help, "--skip-release-command") {
		t.Fatalf("promote help lacks its beta flags:\n%s", help)
	}
	for _, flag := range []string{"--sync-config", "--verify", "--migrate", "--workers", "--release-secrets-file", "--postgres-schema-baselines"} {
		if strings.Contains(help, flag) {
			t.Errorf("promote help shows the preview flag %s", flag)
		}
	}
	code, _, stderr := runCLI(t, "environment", "promote", "shop", "--from", "staging", "--to", "production", "--sync-config")
	if code == 0 || !strings.Contains(stderr, "unknown flag --sync-config") {
		t.Errorf("promote --sync-config = %d %q, want an unknown flag", code, stderr)
	}
}

// A plan without promotions still reads its environments.
func TestEnvironmentGetWithoutPromotions(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/state") {
			_, _ = w.Write([]byte(`{"project_slug":"shop","environment":"staging","release_set_status":"none","workloads":[]}`))
			return
		}
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"status":404,"code":"not_found","title":"Not found"}`))
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	code, stdout, stderr := runCLI(t, "environment", "get", "shop", "staging", "--json")
	if code != 0 || strings.Contains(stdout, "promotion_history_unavailable") {
		t.Fatalf("environment get = %d %q %q", code, stdout, stderr)
	}
}
