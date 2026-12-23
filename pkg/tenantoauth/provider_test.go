package tenantoauth

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
)

type answer func(*http.Request) (int, string)

func (a answer) RoundTrip(r *http.Request) (*http.Response, error) {
	status, body := a(r)
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func preset(t *testing.T, id string) Provider {
	t.Helper()
	p, ok := ByID(id)
	if !ok {
		t.Fatalf("no preset %s", id)
	}
	return p
}

func TestPresets(t *testing.T) {
	for _, id := range IDs() {
		p := preset(t, id)
		for _, raw := range []string{p.AuthorizeURL, p.TokenURL, p.RevokeURL, p.MCPURL} {
			if u, err := url.Parse(raw); err != nil || u.Scheme != "https" || u.Host == "" {
				t.Errorf("%s: %q", id, raw)
			}
		}
		if len(p.Scopes) == 0 || p.scopeSeparator == "" {
			t.Errorf("%s has no scopes", id)
		}
		for _, s := range p.Scopes {
			if s.Allows == "" {
				t.Errorf("%s: a customer is not told what %s allows", id, s.Name)
			}
		}
	}
}

func TestAuthorizeAsksEachProviderInItsOwnWay(t *testing.T) {
	for _, tc := range []struct {
		provider string
		scopes   []string
		want     url.Values
	}{
		{"github", []string{"app_permissions"}, url.Values{"scope": nil}},
		{"github", []string{"repo", "read:org"}, url.Values{"scope": {"repo read:org"}}},
		{"slack", []string{"chat:write", "users:read"}, url.Values{"scope": {"chat:write,users:read"}}},
		{"gmail", []string{"https://www.googleapis.com/auth/gmail.readonly"}, url.Values{"access_type": {"offline"}, "prompt": {"consent"}}},
		{"notion", []string{"default"}, url.Values{"resource": {"https://mcp.notion.com/mcp"}, "scope": {"default"}}},
	} {
		p := preset(t, tc.provider)
		if err := p.CheckScopes(tc.scopes); err != nil {
			t.Error(err)
		}
		u, err := url.Parse(p.Authorize("client", "https://api.example/cb", "state", "challenge", tc.scopes))
		if err != nil || u.Query().Get("code_challenge_method") != "S256" || u.Query().Get("state") != "state" {
			t.Errorf("%s: %v %v", tc.provider, u, err)
		}
		for k, v := range tc.want {
			if got := u.Query()[k]; !slices.Equal(got, v) {
				t.Errorf("%s: %s is %q, want %q", tc.provider, k, got, v)
			}
		}
	}
	if err := preset(t, "github").CheckScopes([]string{"app_permissions", "repo"}); err == nil {
		t.Error("a GitHub App's permissions were mixed with scopes")
	}
}

func TestAnswersOfTokenEndpoints(t *testing.T) {
	for name, tc := range map[string]struct {
		provider, scope string
		status          int
		body            string
		want            error
	}{
		"github app":              {"github", "app_permissions", 200, `{"access_token":"ghu_1","refresh_token":"ghr_1","expires_in":28800,"scope":"","token_type":"bearer"}`, nil},
		"github oauth app":        {"github", "repo", 200, `{"access_token":"gho_1","scope":"repo,gist","token_type":"bearer"}`, nil},
		"github app, scope asked": {"github", "repo", 200, `{"access_token":"ghu_1","scope":"","token_type":"bearer"}`, errScopes},
		"github spent":            {"github", "repo", 200, `{"error":"bad_refresh_token"}`, errGrantOver},
		"github wrong secret":     {"github", "repo", 200, `{"error":"incorrect_client_credentials"}`, errRejected},
		"slack":                   {"slack", "chat:write", 200, `{"ok":true,"access_token":"xoxp-1","token_type":"Bearer","scope":"chat:write,users:read"}`, nil},
		"slack spent":             {"slack", "chat:write", 200, `{"ok":false,"error":"invalid_refresh_token"}`, errGrantOver},
		"slack wrong secret":      {"slack", "chat:write", 200, `{"ok":false,"error":"bad_client_secret"}`, errRejected},
		"google unticked a box":   {"gmail", "https://www.googleapis.com/auth/gmail.readonly", 200, `{"access_token":"ya29","scope":"openid"}`, errScopes},
		"notion without a scope":  {"notion", "default", 200, `{"access_token":"n","refresh_token":"r","token_type":"bearer","expires_in":28800}`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			client := &http.Client{Transport: answer(func(*http.Request) (int, string) { return tc.status, tc.body })}
			got, err := refresh(t.Context(), client, preset(t, tc.provider), "client", "secret", Tokens{Refresh: "old"}, []string{tc.scope})
			if !errors.Is(err, tc.want) || errors.Is(err, errGrantOver) != errors.Is(tc.want, errGrantOver) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
			if err == nil && (got.Access == "" || got.Refresh == "" || got.ClientID != "client") {
				t.Errorf("tokens lack something: refresh %v, client %q", got.Refresh != "", got.ClientID)
			}
			if keeps := got.ClientSecret != ""; err == nil && keeps != (tc.provider == "github" || tc.provider == "notion") {
				t.Errorf("the client secret is kept: %v", keeps)
			}
		})
	}
}

func TestRevokeSpeaksEachProvidersWay(t *testing.T) {
	tokens := Tokens{Access: "access", Refresh: "refresh", ClientID: "client", ClientSecret: "secret"}
	for _, tc := range []struct {
		provider, method, url, body, auth string
		done                              map[int]string
		failed                            map[int]string
	}{
		{"linear", "POST", "https://api.linear.app/oauth/revoke", "token=refresh&token_type_hint=refresh_token", "", map[int]string{200: "{}", 400: `{"error":"invalid_token"}`}, map[int]string{503: ""}},
		{"github", "DELETE", "https://api.github.com/applications/client/token", `{"access_token":"access"}`, "Basic Y2xpZW50OnNlY3JldA==", map[int]string{204: "", 404: `{"message":"Not Found"}`}, map[int]string{401: "", 422: ""}},
		{"slack", "POST", "https://slack.com/api/auth.revoke", "", "Bearer access", map[int]string{200: `{"ok":true,"revoked":true}`}, map[int]string{200: `{"ok":false,"error":"internal_error"}`}},
		{"gmail", "POST", "https://oauth2.googleapis.com/revoke", "token=refresh&token_type_hint=refresh_token", "", map[int]string{200: "{}"}, map[int]string{400: `{"error":"invalid_request"}`}},
		{"notion", "POST", "https://mcp.notion.com/token", "client_id=client&client_secret=secret&token=refresh&token_type_hint=refresh_token", "", map[int]string{200: ""}, map[int]string{400: `{"error":"unsupported_grant_type"}`, 404: ""}},
	} {
		try := func(status int, reply string) error {
			return revoke(t.Context(), &http.Client{Transport: answer(func(r *http.Request) (int, string) {
				body, _ := io.ReadAll(r.Body)
				if r.Method != tc.method || r.URL.String() != tc.url || string(body) != tc.body || r.Header.Get("Authorization") != tc.auth {
					t.Errorf("%s: %s %s %q", tc.provider, r.Method, r.URL, body)
				}
				return status, reply
			})}, preset(t, tc.provider), tokens)
		}
		for status, reply := range tc.done {
			if err := try(status, reply); err != nil {
				t.Errorf("%s: HTTP %d %s: %v", tc.provider, status, reply, err)
			}
		}
		for status, reply := range tc.failed {
			if err := try(status, reply); err == nil {
				t.Errorf("%s: HTTP %d %s counts as revoked", tc.provider, status, reply)
			}
		}
	}
	// Slack's words for a token that is gone already.
	client := &http.Client{Transport: answer(func(*http.Request) (int, string) { return 200, `{"ok":false,"error":"token_revoked"}` })}
	if err := revoke(t.Context(), client, preset(t, "slack"), tokens); err != nil {
		t.Error(err)
	}
}
