// adr: 20261128195037
package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/api"
)

// secretHistoryServer fakes the undo, restart and history purge routes and
// records every request as "METHOD path?query".
func secretHistoryServer(t *testing.T) *[]string {
	t.Helper()
	t.Chdir(t.TempDir())
	var mu sync.Mutex
	calls := []string{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch path := r.URL.Path; {
		case r.Method == http.MethodPost && strings.HasSuffix(path, "/undo"):
			_ = json.NewEncoder(w).Encode(api.ConfigRollbackResponse{RestoredRevision: 7, SecretsRestored: []string{"STRIPE_KEY"}})
		case r.Method == http.MethodPost && path == "/v1/apps/api/restart":
			_ = json.NewEncoder(w).Encode(api.AppRestartResponse{WakeID: "wake-1"})
		case r.Method == http.MethodDelete && strings.HasPrefix(path, "/v1/apps/api/secrets/") && strings.HasSuffix(path, "/versions"):
			key := strings.TrimSuffix(strings.TrimPrefix(path, "/v1/apps/api/secrets/"), "/versions")
			_ = json.NewEncoder(w).Encode(api.SecretHistoryPurgeResponse{Key: key, Scope: r.URL.Query().Get("scope"), Purged: 2})
		case r.Method == http.MethodDelete && strings.HasSuffix(path, "/versions"):
			key := strings.TrimSuffix(path[strings.LastIndex(path, "/values/")+len("/values/"):], "/versions")
			_ = json.NewEncoder(w).Encode(api.SecretHistoryPurgeResponse{Group: "stripe-live", Key: key})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("FAAS_API", srv.URL)
	t.Setenv("FAAS_TOKEN", "test-token")
	return &calls
}

// `env rotate --undo KEY --restart` used to accept --restart and drop it:
// the restored value reached running instances only at their next cold wake.
func TestEnvRotateUndoRestarts(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		want     []string
		wantText string
	}{
		{"restart", []string{"--restart"}, []string{"POST /v1/apps/api/secrets/STRIPE_KEY/undo?scope=default", "POST /v1/apps/api/restart?fresh=true"}, "wake_id=wake-1"},
		{"no restart", nil, []string{"POST /v1/apps/api/secrets/STRIPE_KEY/undo?scope=default"}, "gregale app restart api --fresh"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			main.ResetJSONOut(t)
			calls := secretHistoryServer(t)
			args := append([]string{"env", "rotate", "--undo", "STRIPE_KEY", "--app", "api", "--scope", "default"}, tt.args...)
			code, out := runSecrets(t, args...)
			if code != 0 {
				t.Fatalf("exit %d: %s", code, out)
			}
			if !slices.Equal(*calls, tt.want) {
				t.Fatalf("requests %v, want %v", *calls, tt.want)
			}
			if !strings.Contains(out, tt.wantText) {
				t.Fatalf("output %q lacks %q", out, tt.wantText)
			}
		})
	}
}

// `env version purge` destroys each key's earlier values through the
// history route and never unsets the key.
func TestEnvPurgeHistory(t *testing.T) {
	main.ResetJSONOut(t)
	calls := secretHistoryServer(t)
	code, out := runSecrets(t, "env", "version", "purge", "STRIPE_KEY", "OLD_KEY", "--app", "api", "--scope", "default", "--yes")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	want := []string{"DELETE /v1/apps/api/secrets/STRIPE_KEY/versions?scope=default", "DELETE /v1/apps/api/secrets/OLD_KEY/versions?scope=default"}
	if !slices.Equal(*calls, want) {
		t.Fatalf("requests %v, want %v", *calls, want)
	}
	if !strings.Contains(out, "Destroyed 2 earlier values of STRIPE_KEY; its current value is unchanged.") {
		t.Fatalf("output %q", out)
	}
}

// Without a terminal and without --yes, nothing is destroyed.
func TestPurgeHistoryNeedsConfirmation(t *testing.T) {
	for _, args := range [][]string{
		{"env", "version", "purge", "STRIPE_KEY", "--app", "api", "--scope", "default"},
		{"secret-group", "version", "purge", "stripe-live", "STRIPE_KEY"},
	} {
		main.ResetJSONOut(t)
		calls := secretHistoryServer(t)
		if code, _ := runSecrets(t, args...); code == 0 {
			t.Fatalf("%v succeeded without --yes", args)
		}
		if len(*calls) != 0 {
			t.Fatalf("%v sent %v without confirmation", args, *calls)
		}
	}
}

func TestSecretGroupPurgeHistory(t *testing.T) {
	main.ResetJSONOut(t)
	calls := secretHistoryServer(t)
	code, out := runSecrets(t, "secret-group", "version", "purge", "stripe-live", "STRIPE_KEY", "--org", "acme", "--yes")
	if code != 0 {
		t.Fatalf("exit %d: %s", code, out)
	}
	want := []string{"DELETE /v1/orgs/acme/secret-groups/stripe-live/values/STRIPE_KEY/versions"}
	if !slices.Equal(*calls, want) {
		t.Fatalf("requests %v, want %v", *calls, want)
	}
	if !strings.Contains(out, "STRIPE_KEY had no earlier values kept; its current value is unchanged.") {
		t.Fatalf("output %q", out)
	}
}
