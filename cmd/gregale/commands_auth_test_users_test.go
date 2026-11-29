package main_test

import (
	"encoding/json"
	"net"
	"net/http"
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
