package main_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/cmd/gregale"
)

func TestAuthLegacySetReplacesSecretsAndOffRemovesThem(t *testing.T) {
	resetJSONEnv(t)
	existing := []string{"AUTH_LEGACY_PROVIDER", "AUTH_LEGACY_AUTH0_DOMAIN", "AUTH_LEGACY_CLIENT_SECRET", "AUTH_SITE_URL"}
	sealed, removed, restarts := authSettingsWorld(t, existing, nil)
	out := captureAuthStdout(t)
	until := time.Now().AddDate(0, 2, 0).UTC().Format(time.DateOnly)
	if code := main.CmdAuth([]string{"legacy", "set", "shop-auth", "--provider", "cognito", "--region", "eu-west-1", "--client-id", "abc123", "--until", until}); code != 0 {
		t.Fatalf("set = %d\n%s", code, out.String())
	}
	want := map[string]string{"AUTH_LEGACY_PROVIDER": "cognito", "AUTH_LEGACY_UNTIL": until + "T00:00:00Z", "AUTH_LEGACY_CLIENT_ID": "abc123", "AUTH_LEGACY_COGNITO_REGION": "eu-west-1"}
	sort.Strings(*removed)
	if !reflect.DeepEqual(sealed, want) || !reflect.DeepEqual(*removed, []string{"AUTH_LEGACY_AUTH0_DOMAIN", "AUTH_LEGACY_CLIENT_SECRET"}) || *restarts != 1 {
		t.Fatalf("sealed = %v removed = %v restarts = %d", sealed, *removed, *restarts)
	}
	if !strings.Contains(out.String(), "ALLOW_USER_PASSWORD_AUTH") {
		t.Fatalf("output = %s", out)
	}
	*removed = nil
	if code := main.CmdAuth([]string{"legacy", "off", "shop-auth"}); code != 0 {
		t.Fatal("off failed")
	}
	if len(*removed) != 3 || slicesContain(*removed, "AUTH_SITE_URL") {
		t.Fatalf("off removed %v", *removed)
	}
}

func TestAuthLegacyOffWhenAlreadyOffDoesNotRestart(t *testing.T) {
	resetJSONEnv(t)
	_, removed, restarts := authSettingsWorld(t, []string{"AUTH_SITE_URL"}, nil)
	out := captureAuthStdout(t)
	if code := main.CmdAuth([]string{"legacy", "off", "shop-auth"}); code != 0 {
		t.Fatalf("off = %d\n%s", code, out.String())
	}
	if len(*removed) != 0 || *restarts != 0 || !strings.Contains(out.String(), "nothing to change") {
		t.Fatalf("removed = %v restarts = %d\n%s", *removed, *restarts, out.String())
	}
}

func slicesContain(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func TestAuthLegacySetRefusesBadSettingsBeforeAnyChange(t *testing.T) {
	resetJSONEnv(t)
	sealed, removed, _ := authSettingsWorld(t, nil, nil)
	captureAuthStdout(t)
	later := time.Now().AddDate(0, 1, 0).UTC().Format(time.DateOnly)
	for _, args := range [][]string{
		{"legacy", "set", "shop-auth", "--provider", "okta", "--client-id", "a", "--until", later},
		{"legacy", "set", "shop-auth", "--provider", "cognito", "--region", "169.254.169.254", "--client-id", "a", "--until", later},
		{"legacy", "set", "shop-auth", "--provider", "cognito", "--region", "us-east-1", "--client-id", "a", "--until", "2020-01-01"},
		{"legacy", "set", "shop-auth", "--provider", "cognito", "--region", "us-east-1", "--client-id", "a", "--until", time.Now().AddDate(2, 0, 0).Format(time.DateOnly)},
		{"legacy", "set", "shop-auth", "--provider", "auth0", "--domain", "shop.us.auth0.com", "--client-id", "a", "--until", later},
		{"legacy", "set", "shop-auth", "--provider", "auth0", "--domain", "localhost:8080", "--client-id", "a", "--client-secret-stdin", "--until", later},
		{"legacy", "frob", "shop-auth"},
	} {
		if code := main.CmdAuth(args); code == 0 {
			t.Fatalf("%v succeeded", args)
		}
	}
	if len(sealed) != 0 || len(*removed) != 0 {
		t.Fatalf("changed secrets: %v %v", sealed, *removed)
	}
}

func TestAuthLegacySendResetsPagesThenTurnsLegacyOff(t *testing.T) {
	resetJSONEnv(t)
	_, removed, restarts := authSettingsWorld(t, []string{"AUTH_LEGACY_PROVIDER", "AUTH_LEGACY_UNTIL", "AUTH_SITE_URL"}, nil)
	var bodies []map[string]any
	failing, noEmail := true, 0
	old := (*main.AuthAdminHTTPClient)
	(*main.AuthAdminHTTPClient) = &http.Client{Transport: authRoundTrip(func(r *http.Request) (*http.Response, error) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		recorder := httptest.NewRecorder()
		switch {
		case r.URL.Path != "/admin/v1/users/legacy-resets":
			recorder.WriteHeader(http.StatusNotFound)
		case failing && body["after"] == nil:
			main.WriteJSONTest(recorder, map[string]any{"users": 50, "sent": 49, "failed": []any{map[string]any{"id": "u1", "code": "user_not_found"}}, "next": "cursor-1"})
		default:
			main.WriteJSONTest(recorder, map[string]any{"users": 3, "sent": 3, "failed": []any{}, "next": nil, "no_email": noEmail})
		}
		return recorder.Result(), nil
	})}
	t.Cleanup(func() { (*main.AuthAdminHTTPClient) = old })
	oldStdin := (*main.OsStdin)
	(*main.OsStdin) = strings.NewReader("gaak_" + strings.Repeat("k", 43) + "\n")
	t.Cleanup(func() { (*main.OsStdin) = oldStdin })
	out := captureAuthStdout(t)
	stderr := captureAuthStderr(t)
	if code := main.CmdAuth([]string{"legacy", "send-resets", "shop-auth", "--provider", "cognito", "--admin-key-stdin"}); code != 1 {
		t.Fatalf("send-resets = %d (one user failed)\n%s", code, out.String())
	}
	if len(bodies) != 2 || bodies[0]["provider"] != "cognito" || bodies[1]["after"] != "cursor-1" {
		t.Fatalf("requests = %v", bodies)
	}
	for _, want := range []string{"Emailed a reset link to 52 of 53", "user u1: user_not_found"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("output lacks %q:\n%s", want, out.String())
		}
	}
	// A user whose email failed keeps the old provider's check.
	if len(*removed) != 0 || *restarts != 0 || !strings.Contains(stderr.String(), "1 emails failed, so passwords are still checked") {
		t.Fatalf("legacy turned off with a failure: removed = %v restarts = %d\n%s", *removed, *restarts, stderr.String())
	}
	// Every link sent, but the run was for one provider only, or some users
	// have no email: the check stays on for the users not reached.
	failing = false
	for _, run := range []struct {
		args    []string
		noEmail int
		warn    string
	}{
		{[]string{"--provider", "cognito"}, 0, "--provider sent links to cognito users only"},
		{nil, 2, "2 imported users have no email for a reset link"},
	} {
		noEmail = run.noEmail
		stderr.Reset()
		(*main.OsStdin) = strings.NewReader("gaak_" + strings.Repeat("k", 43) + "\n")
		if code := main.CmdAuth(append([]string{"legacy", "send-resets", "shop-auth", "--admin-key-stdin"}, run.args...)); code != 0 {
			t.Fatalf("send-resets %v = %d\n%s", run.args, code, out.String())
		}
		if len(*removed) != 0 || !strings.Contains(stderr.String(), run.warn) {
			t.Fatalf("send-resets %v: removed = %v\n%s", run.args, *removed, stderr.String())
		}
	}
	noEmail = 0
	(*main.OsStdin) = strings.NewReader("gaak_" + strings.Repeat("k", 43) + "\n")
	if code := main.CmdAuth([]string{"legacy", "send-resets", "shop-auth", "--admin-key-stdin"}); code != 0 {
		t.Fatalf("last send-resets = %d\n%s", code, out.String())
	}
	if !strings.Contains(out.String(), "Stopped checking passwords with the old provider") {
		t.Fatalf("output:\n%s", out.String())
	}
	sort.Strings(*removed)
	if !reflect.DeepEqual(*removed, []string{"AUTH_LEGACY_PROVIDER", "AUTH_LEGACY_UNTIL"}) || *restarts != 1 {
		t.Fatalf("removed = %v restarts = %d", *removed, *restarts)
	}
}
