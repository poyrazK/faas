package main_test

import (
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
)

// data-api keys stores the publishable key and the Auth URL as readable
// runtime variables, shows them, and restarts the API to apply a change
// (ADR-20261208120000).
func TestDataAPIKeysRotateAndAuthStoreReadableSettings(t *testing.T) {
	main.ResetJSONOut(t)
	t.Setenv("FAAS_APPLICATION_AUTH_ENABLED", "1")
	t.Setenv("HOME", t.TempDir())
	var mu sync.Mutex
	env := map[string]string{}
	secrets := map[string]string{}
	authSecrets := map[string]string{}
	var calls []string
	authIssuerServer(t, func(w http.ResponseWriter, r *http.Request) bool {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/apps/shop-data":
			main.WriteJSONTest(w, map[string]any{"id": "data-app", "slug": "shop-data", "type": "app", "url": "https://shop-data.gregale.app"})
		case r.Method == "GET" && (r.URL.Path == "/v1/apps/shop-auth/secrets" || r.URL.Path == "/v1/apps/shop-data/secrets"):
			stored := secrets
			if strings.Contains(r.URL.Path, "shop-auth") {
				stored = authSecrets
			}
			listed := []map[string]any{}
			for key := range stored {
				listed = append(listed, map[string]any{"key": key, "scope": "production"})
			}
			main.WriteJSONTest(w, map[string]any{"secrets": listed})
		case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/v1/apps/shop-auth/secrets/"):
			var body struct {
				Value string `json:"value"`
			}
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &body)
			authSecrets[strings.TrimPrefix(r.URL.Path, "/v1/apps/shop-auth/secrets/")] = body.Value
			w.WriteHeader(http.StatusNoContent)
		case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/v1/apps/shop-data/secrets/"):
			var body struct {
				Value string `json:"value"`
			}
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &body)
			secrets[strings.TrimPrefix(r.URL.Path, "/v1/apps/shop-data/secrets/")] = body.Value
			w.WriteHeader(http.StatusNoContent)
		case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/v1/apps/shop-data/env/"):
			var body struct {
				Value string `json:"value"`
			}
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &body)
			env[strings.TrimPrefix(r.URL.Path, "/v1/apps/shop-data/env/")] = body.Value
			w.WriteHeader(http.StatusNoContent)
		case r.Method == "GET" && r.URL.Path == "/v1/apps/shop-data/env":
			if r.URL.Query().Get("values") != "true" {
				t.Errorf("env read without values: %s", r.URL.RawQuery)
			}
			items := []map[string]any{}
			for key, value := range env {
				items = append(items, map[string]any{"key": key, "value": value})
			}
			main.WriteJSONTest(w, map[string]any{"env": items})
		case r.Method == "POST" && strings.Contains(r.URL.Path, "restart"):
			main.WriteJSONTest(w, map[string]any{"wake_id": "w1"})
		default:
			return false
		}
		return true
	})
	out, restore := main.CaptureStdout(t)
	defer restore()

	if code := main.CmdDataAPI([]string{"keys", "shop-data"}); code != 0 {
		t.Fatalf("show: exit %d: %s", code, out.String())
	}
	if !strings.Contains(out.String(), "Publishable key: none (create one with gregale data-api keys shop-data --rotate)") {
		t.Fatalf("show without a key: %s", out.String())
	}
	for _, call := range calls {
		if strings.Contains(call, "restart") || strings.HasPrefix(call, "PUT") {
			t.Fatalf("showing keys changed something: %v", calls)
		}
	}

	if code := main.CmdDataAPI([]string{"keys", "shop-data", "--rotate", "--auth", "shop-auth"}); code != 0 {
		t.Fatalf("rotate: exit %d: %s", code, out.String())
	}
	key := env["DATA_API_PUBLISHABLE_KEY"]
	if !regexp.MustCompile(`^gpk_[A-Za-z0-9_-]{43}$`).MatchString(key) {
		t.Fatalf("publishable key = %q", key)
	}
	if env["DATA_API_AUTH_URL"] != "https://shop-auth.gregale.app/auth/v1" {
		t.Fatalf("auth URL = %q", env["DATA_API_AUTH_URL"])
	}
	if secrets["DATA_API_ISSUER"] != "https://shop-auth.gregale.app/auth/v1" || secrets["DATA_API_JWKS_URL"] != "https://shop-auth.gregale.app/auth/v1/.well-known/jwks.json" || secrets["DATA_API_AUDIENCE"] == "" {
		t.Fatalf("the API should verify the Auth app it serves: %v", secrets)
	}
	if shared := secrets["DATA_API_AUTH_FORWARD_SECRET"]; len(shared) != 64 || authSecrets["AUTH_FORWARDER_SECRET_SHOP_DATA"] != shared {
		t.Fatalf("the Data API and its Auth app should share a forwarding secret: %v %v", secrets, authSecrets)
	}
	shown := out.String()
	if !strings.Contains(shown, "Publishable key: "+key) || !strings.Contains(shown, "URL/auth/v1 forwards to https://shop-auth.gregale.app/auth/v1") || !strings.Contains(shown, "createClient('https://shop-data.gregale.app', '"+key+"')") {
		t.Fatalf("rotate output: %s", shown)
	}
	if last := calls[len(calls)-1]; !strings.Contains(last, "restart") {
		t.Fatalf("a change must restart the API: %v", calls)
	}

	// Linking the same Auth app again keeps the secret and restarts nothing there.
	shared, before := secrets["DATA_API_AUTH_FORWARD_SECRET"], len(calls)
	if code := main.CmdDataAPI([]string{"keys", "shop-data", "--auth", "shop-auth", "--no-restart"}); code != 0 {
		t.Fatalf("relink: exit %d", code)
	}
	if secrets["DATA_API_AUTH_FORWARD_SECRET"] != shared || authSecrets["AUTH_FORWARDER_SECRET_SHOP_DATA"] != shared {
		t.Fatal("linking again replaced the forwarding secret")
	}
	for _, call := range calls[before:] {
		if strings.Contains(call, "shop-auth") && strings.Contains(call, "restart") {
			t.Fatalf("linking again restarted the Auth app: %v", calls[before:])
		}
	}

	// A second rotation replaces the key.
	if code := main.CmdDataAPI([]string{"keys", "shop-data", "--rotate", "--no-restart"}); code != 0 {
		t.Fatalf("second rotate: exit %d", code)
	}
	if env["DATA_API_PUBLISHABLE_KEY"] == key {
		t.Fatal("rotation kept the old key")
	}
	if !strings.Contains(out.String(), "Run gregale data-api refresh shop-data to apply the change.") {
		t.Fatalf("--no-restart must say how to apply: %s", out.String())
	}
	if code := main.CmdDataAPI([]string{"keys"}); code == 0 {
		t.Fatal("keys accepted no app")
	}
}
