package main_test

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	main "github.com/onebox-faas/faas/cmd/gregale"
	"github.com/onebox-faas/faas/pkg/authdev"
)

func TestAuthConfigTestUsersStayOutOfProduction(t *testing.T) {
	t.Setenv("FAAS_APPLICATION_AUTH_ENABLED", "1")
	cases := []struct {
		name    string
		testApp bool
		args    []string
		want    map[string]string
	}{
		{name: "default scope refused", args: []string{"--test-users", "on", "--test-code", "424242"}},
		{name: "production scope refused", args: []string{"--scope", "production", "--test-users", "on", "--test-code", "424242"}},
		{name: "needs the code", args: []string{"--scope", "staging", "--test-users", "on"}},
		{name: "short code", args: []string{"--scope", "staging", "--test-users", "on", "--test-code", "4242"}},
		{name: "staging", args: []string{"--scope", "staging", "--test-users", "on", "--test-code", "424242"},
			want: map[string]string{"AUTH_TEST_USERS": "1", "AUTH_TEST_CODE": "424242", "AUTH_TEST_SCOPE": "staging"}},
		{name: "marked in the same change", args: []string{"--test-app", "on", "--test-users", "on", "--test-code", "1234567890"},
			want: map[string]string{"AUTH_TEST_USERS": "1", "AUTH_TEST_CODE": "1234567890", "AUTH_TEST_SCOPE": "default", "AUTH_TEST_APP": "1"}},
		{name: "already a test app", testApp: true, args: []string{"--test-users", "on", "--test-code", "424242"},
			want: map[string]string{"AUTH_TEST_USERS": "1", "AUTH_TEST_CODE": "424242", "AUTH_TEST_SCOPE": "default"}},
		{name: "production scope is not marked by the default scope", testApp: true, args: []string{"--scope", "production", "--test-users", "on", "--test-code", "424242"}},
		{name: "off anywhere", args: []string{"--test-users", "off"}, want: map[string]string{"AUTH_TEST_USERS": "0"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetJSONEnv(t)
			running := map[string]any{"app": "shop", "site_url": "https://shop.example.com", "keys": map[string]any{"signing": "0A1B2C3D", "verifying": []string{}}, "test_users": map[string]any{"enabled": false, "test_app": tc.testApp}}
			sealed, _, restarts := authSettingsWorld(t, nil, running)
			captureAuthStdout(t)
			code := main.CmdAuth(append([]string{"config", "shop-auth"}, tc.args...))
			if tc.want == nil {
				if code == 0 || len(sealed) != 0 || *restarts != 0 {
					t.Fatalf("accepted: exit %d, sealed %v", code, sealed)
				}
				return
			}
			if code != 0 || !reflect.DeepEqual(sealed, tc.want) {
				t.Fatalf("exit %d, sealed %v, want %v", code, sealed, tc.want)
			}
		})
	}
}

// localAuthApp serves the emulator on a loopback port.
func localAuthApp(t *testing.T) int {
	t.Helper()
	srv, err := authdev.New(authdev.Options{Origin: "http://localhost", StatePath: filepath.Join(t.TempDir(), "state.json"), TestCode: "424242", SiteURL: "http://localhost:3000"})
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: srv}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return listener.Addr().(*net.TCPAddr).Port
}

func TestAuthTestSessionSignsATestAddressIn(t *testing.T) {
	t.Setenv("FAAS_APPLICATION_AUTH_ENABLED", "1")
	resetJSONEnv(t)
	port := strconv.Itoa(localAuthApp(t))
	out := captureAuthStdout(t)
	if code := main.Run([]string{"auth", "test-session", "--local", "--port", port, "ci@shop.test", "--access-token"}); code != 0 {
		t.Fatalf("test-session = %d", code)
	}
	if token := strings.TrimSpace(out.String()); strings.Count(token, ".") != 2 {
		t.Fatalf("not an access token: %q", token)
	}
	out.Reset()
	if code := main.Run([]string{"auth", "test-session", "--local", "--port", port, "+1 555 555 0142"}); code != 0 {
		t.Fatalf("phone test-session = %d", code)
	}
	var session struct {
		AccessToken string `json:"access_token"`
		User        struct {
			Phone string `json:"phone"`
		} `json:"user"`
	}
	if err := json.Unmarshal(out.Bytes(), &session); err != nil || session.AccessToken == "" || session.User.Phone != "15555550142" {
		t.Fatalf("session %s: %v", out.String(), err)
	}
	for _, args := range [][]string{
		{"--local", "--port", port, "ann@example.com"},
		{"--local", "--port", port, "+12025550142"},
		{"ci@shop.test"},
		{"shop-auth", "--local", "ci@shop.test"},
		{"--url", "http://shop-auth.example.com", "ci@shop.test"},
	} {
		if code := main.Run(append([]string{"auth", "test-session"}, args...)); code == 0 {
			t.Errorf("test-session %v was accepted", args)
		}
	}
}

func TestAuthConfigTestUsersRefusedInAProtectedEnvironment(t *testing.T) {
	t.Setenv("FAAS_APPLICATION_AUTH_ENABLED", "1")
	resetJSONEnv(t)
	writes := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/apps/shop-auth":
			main.WriteJSONTest(w, map[string]any{"id": "auth-app", "slug": "shop-auth", "type": "app", "url": "https://shop-auth.gregale.app", "project_id": "p1"})
		case r.Method == "GET" && r.URL.Path == "/v1/projects":
			main.WriteJSONTest(w, []map[string]any{{"id": "p1", "slug": "shop"}})
		case r.Method == "GET" && r.URL.Path == "/v1/projects/shop/environments/live":
			main.WriteJSONTest(w, map[string]any{"id": "e1", "project_id": "p1", "slug": "live", "protected": true})
		case r.Method == "GET" && r.URL.Path == "/v1/projects/shop/environments/qa":
			w.WriteHeader(http.StatusNotFound)
			main.WriteJSONTest(w, map[string]any{"status": 404, "code": "not_found"})
		default:
			writes++
			main.WriteJSONTest(w, map[string]any{})
		}
	}))
	t.Cleanup(server.Close)
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "fp_live_x")
	captureAuthStdout(t)
	var stderr bytes.Buffer
	old := *main.OsStderr
	*main.OsStderr = &stderr
	t.Cleanup(func() { *main.OsStderr = old })
	// "live" is not named production, but the project protects it.
	// --env is the spelling the refusal hints give.
	if code := main.Run([]string{"auth", "config", "shop-auth", "--env", "live", "--test-users", "on", "--test-code", "424242"}); code == 0 || writes != 0 {
		t.Fatalf("protected environment accepted: exit %d, %d writes", code, writes)
	}
	// Refused by the environment check, not by an earlier error.
	if !strings.Contains(stderr.String(), "may serve real users") {
		t.Fatalf("not refused by the environment check:\n%s", stderr.String())
	}
	// An environment the project does not register is not production.
	if code := main.CmdAuth([]string{"config", "shop-auth", "--scope", "qa", "--test-users", "on", "--test-code", "424242"}); code != 0 || writes == 0 {
		t.Fatalf("unregistered environment refused: exit %d, %d writes", code, writes)
	}
	// Unmarking a test app must say whether test users stay on, so the
	// environment is checked again.
	before := writes
	if code := main.Run([]string{"auth", "config", "shop-auth", "--env", "live", "--test-app", "off"}); code == 0 || writes != before {
		t.Fatalf("--test-app off alone accepted: exit %d, %d writes", code, writes-before)
	}
	if !strings.Contains(stderr.String(), "--test-app off needs") {
		t.Fatalf("not refused for leaving test users unsaid:\n%s", stderr.String())
	}
}

func TestAuthConfigTestUsersSaysWhenSettingsCannotBeRead(t *testing.T) {
	t.Setenv("FAAS_APPLICATION_AUTH_ENABLED", "1")
	resetJSONEnv(t)
	sealed, _, _ := authSettingsWorld(t, nil, nil)
	captureAuthStdout(t)
	var stderr bytes.Buffer
	old := *main.OsStderr
	*main.OsStderr = &stderr
	t.Cleanup(func() { *main.OsStderr = old })
	if code := main.CmdAuth([]string{"config", "shop-auth", "--test-users", "on", "--test-code", "424242"}); code == 0 || len(sealed) != 0 {
		t.Fatalf("accepted without reading the settings: exit %d", code)
	}
	if !strings.Contains(stderr.String(), "pass --test-app on") {
		t.Errorf("the refusal does not say how to mark a test app:\n%s", stderr.String())
	}
}
