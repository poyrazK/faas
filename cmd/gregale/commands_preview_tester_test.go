package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// adr: 20270101160000
func TestPreviewTesterCommands(t *testing.T) {
	enabled, sent := false, map[string]any{}
	const done = `{"id":"t1","app":"shop","pull_request":42,"state":"problems","tasks":[],"created_at":"2027-01-01T10:00:00Z","report":{"summary":"Checkout fails.",
"tasks":[{"task":"Check out","result":"broken"}],"problems":[{"title":"No order","severity":"high","page":"/cart","steps":["Press Pay"],"picture":9}],"server_errors":[{"route":"POST /cart","errors":2}]}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const tests = "/v1/apps/shop/preview-tests"
		switch r.Method + " " + r.URL.Path {
		case "DELETE /v1/apps/shop/preview-tester":
			enabled = false
			w.WriteHeader(http.StatusNoContent)
		case "PUT /v1/apps/shop/preview-tester":
			enabled = true
			_ = json.NewDecoder(r.Body).Decode(&sent)
			fallthrough
		case "GET /v1/apps/shop/preview-tester":
			if !enabled {
				_, _ = w.Write([]byte(`{"app":"shop","enabled":false,"tasks":[],"automatic":"off"}`))
				return
			}
			_, _ = w.Write([]byte(`{"app":"shop","enabled":true,"model":"m","tasks":["Check out"],"automatic":"pull_request","max_steps":60}`))
		case "POST " + tests, "GET " + tests + "/t1":
			_, _ = w.Write([]byte(done))
		case "POST " + tests + "/t1/cancel":
			_, _ = w.Write([]byte(strings.Replace(done, `"problems","tasks"`, `"cancelled","tasks"`, 1)))
		case "GET " + tests:
			_, _ = w.Write([]byte(`{"tests":[` + done + `]}`))
		case "GET " + tests + "/t1/pictures/9":
			w.Header().Set("Content-Type", "image/jpeg")
			_, _ = w.Write([]byte("jpeg"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "token-for-tests")
	dir := filepath.Join(t.TempDir(), "pictures")
	tester, test := []string{"preview", "tester", "--app", "shop"}, []string{"preview", "test"}
	for _, tc := range []struct {
		args []string
		code int
		want string
	}{
		{tester, 0, "previews are not tested"},
		{append(tester, "--integration", "i", "--model", "m", "--task", "Check out", "--automatic", "pull-request", "--login", "buyer=test/PASSWORD:totp"), 0, "tested once"},
		{append(tester, "--off"), 0, "previews are not tested"},
		{append(tester, "--model", "m"), 1, "usage:"},
		{append(tester, "--off", "--model", "m"), 1, "usage:"},
		{append(tester, "--integration", "i", "--model", "m", "--login", "buyer"), 1, "NAME=GROUP/KEY"},
		{append(test, "--app", "shop"), 1, "usage:"},
		{append(test, "--app", "shop", "--pr", "42"), 1, "No order (high)"},
		{append(test, "list", "--app", "shop"), 0, "#42"},
		{append(test, "get", "t1", "--app", "shop", "--save", dir), 0, "POST /cart answered 5xx 2 times"},
		{append(test, "show", "--app", "shop"), 1, "usage:"},
		{append(test, "cancel", "t1", "--app", "shop"), 0, "was cancelled"},
	} {
		code, stdout, stderr := runCLI(t, tc.args...)
		if code != tc.code || !strings.Contains(stdout+stderr, tc.want) {
			t.Errorf("%v: exit %d, want %d with %q:\n%s%s", tc.args, code, tc.code, tc.want, stdout, stderr)
		}
	}
	if logins, _ := json.Marshal(sent["logins"]); sent["automatic"] != "pull_request" || string(logins) != `[{"name":"buyer","secret":{"group":"test","key":"PASSWORD"},"totp":true}]` {
		t.Errorf("sent %v", sent)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "problem-1.jpg")); err != nil || string(raw) != "jpeg" {
		t.Errorf("saved %q, %v", raw, err)
	}
}
