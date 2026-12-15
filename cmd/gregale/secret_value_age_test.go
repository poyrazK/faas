// adr: 20261205144951
package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestSecretValueAge(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	for _, tc := range []struct{ in, want string }{
		{"", ""},
		{"not-a-time", ""},
		{"2026-12-05T08:00:00Z", "today"},
		{"2026-12-04T11:00:00Z", "1 day ago"},
		{"2026-09-06T12:00:00Z", "90 days ago"},
		{"2026-12-06T12:00:00Z", "today"},
	} {
		if got := main.SecretValueAge(tc.in, now); got != tc.want {
			t.Errorf("SecretValueAge(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// The audit counts age from when the value last changed, falls back to
// updated_at for servers without it, and skips platform-managed credentials.
func TestSecretAuditUsesValueTimeAndSkipsManaged(t *testing.T) {
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	old, recent := "2026-08-01T00:00:00Z", "2026-12-01T00:00:00Z"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(api.ListSecretsForAccountResponse{Secrets: []api.AccountAppSecretResponse{
			// Set again recently with the same value: still old.
			{AppSlug: "api", Scope: "default", Key: "STRIPE_KEY", UpdatedAt: recent, ValueChangedAt: old},
			// Rotated recently.
			{AppSlug: "api", Scope: "default", Key: "SENTRY_DSN", UpdatedAt: recent, ValueChangedAt: recent},
			// An older server: no value time.
			{AppSlug: "api", Scope: "default", Key: "LEGACY", UpdatedAt: old},
			// Gregale rotates it.
			{AppSlug: "api", Scope: "default", Key: "DATABASE_URL", UpdatedAt: old, ValueChangedAt: old, Managed: true},
		}})
	}))
	defer srv.Close()
	stale, managed, err := main.AuditStaleSecrets(t.Context(), main.NewClient(srv.URL, "test-token"), 90*24*time.Hour, now)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"api/default/STRIPE_KEY", "api/default/LEGACY"}; !reflect.DeepEqual(stale, want) || managed != 1 {
		t.Fatalf("stale = %v, managed skipped = %d; want %v and 1", stale, managed, want)
	}
}
