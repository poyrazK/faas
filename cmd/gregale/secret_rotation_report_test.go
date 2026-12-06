// adr: 20261205144951
package main_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func rotationReportServer(t *testing.T, report api.SecretRotationReportResponse) *[]string {
	t.Helper()
	paths := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.RequestURI())
		if !strings.HasSuffix(r.URL.Path, "/secrets/rotation") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(report)
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	return &paths
}

var overdueReport = api.SecretRotationReportResponse{Overdue: 1, DueSoon: 1, Items: []api.SecretRotationItem{
	{Kind: "group", SecretRotationTarget: api.SecretRotationTarget{Group: "stripe-live", Key: "STRIPE_KEY"}, EveryDays: 30,
		PolicySource: "key", DueAt: "2026-11-01T00:00:00Z", Status: "overdue", OverdueDays: 34},
	{Kind: "app", SecretRotationTarget: api.SecretRotationTarget{App: "api", Scope: "default", Key: "SENTRY_DSN"}, EveryDays: 90,
		PolicySource: "default", DueAt: "2026-12-08T00:00:00Z", Status: "due_soon"},
}}

// Without --older-than the audit reports from rotation policies and
// --fail-on-stale fails on an overdue key.
func TestSecretsAuditPolicyMode(t *testing.T) {
	paths := rotationReportServer(t, overdueReport)
	code, out := runSecrets(t, "secrets", "audit", "--org", "acme")
	if code != 0 || !strings.Contains(out, "2 key(s) with a rotation policy: 1 overdue, 1 due soon") ||
		!strings.Contains(out, "OVERDUE 34d  group stripe-live STRIPE_KEY  every 30d (key)") ||
		!strings.Contains(out, "due soon  app api (default) SENTRY_DSN  every 90d (default)") {
		t.Fatalf("audit = %d %q", code, out)
	}
	if got := (*paths)[len(*paths)-1]; got != "/v1/orgs/acme/secrets/rotation" {
		t.Fatalf("path = %s", got)
	}
	if code, _ := runSecrets(t, "secrets", "audit", "--fail-on-stale"); code == 0 {
		t.Fatal("--fail-on-stale with an overdue key exited 0")
	}
	if code, _ := runSecrets(t, "secrets", "audit", "--older-than", "90d", "--org", "acme"); code == 0 {
		t.Fatal("--org with --older-than was accepted")
	}
}

func TestRenderOverdueSecrets(t *testing.T) {
	paths := rotationReportServer(t, overdueReport)
	var stderr bytes.Buffer
	old := *main.OsStderr
	*main.OsStderr = &stderr
	t.Cleanup(func() { *main.OsStderr = old })
	main.RenderOverdueSecrets(t.Context(), main.NewClient(mustEnv(t, "FAAS_API"), "test-token"), "api", "staging")
	if got := (*paths)[0]; got != "/v1/apps/api/secrets/rotation?scope=staging" {
		t.Fatalf("path = %s", got)
	}
	if want := "1 secret is overdue for rotation: STRIPE_KEY (group stripe-live, 34 days over). See gregale secrets audit."; !strings.Contains(stderr.String(), want) {
		t.Fatalf("warning = %q, want %q", stderr.String(), want)
	}

	// Nothing overdue, or a server without the report: no warning.
	rotationReportServer(t, api.SecretRotationReportResponse{Items: []api.SecretRotationItem{}})
	stderr.Reset()
	main.RenderOverdueSecrets(t.Context(), main.NewClient(mustEnv(t, "FAAS_API"), "test-token"), "api", "")
	srv := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(srv.Close)
	main.RenderOverdueSecrets(t.Context(), main.NewClient(srv.URL, "test-token"), "api", "")
	if stderr.Len() != 0 {
		t.Fatalf("unexpected warning %q", stderr.String())
	}
}

func mustEnv(t *testing.T, name string) string {
	t.Helper()
	v := os.Getenv(name)
	if v == "" {
		t.Fatalf("%s unset", name)
	}
	return v
}
