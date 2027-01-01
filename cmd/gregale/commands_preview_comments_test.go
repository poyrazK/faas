package main_test

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// adr: 20270101170000
func TestPreviewCommentsCommands(t *testing.T) {
	const comment = `{"id":"c1","app":"shop","pull_request":42,"state":"open","body":"Too red\u001b[31m","author":"Grace","external":true,"page":"/cart","selector":"#pay","element_text":"Pay","created_at":"2027-01-01T10:00:00Z"}`
	const link = `{"url":"https://1-pr-42-shop.example/x#t","pull_request":42,"deployment_id":"d","external":EXTERNAL,"author":"ada","expires_at":"2027-01-08T10:00:00Z"}`
	queries := []string{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		const comments, links = "/v1/apps/shop/preview-comments", "/v1/apps/shop/preview-comment-links"
		answer := ""
		switch r.Method + " " + r.URL.Path {
		case "GET " + comments:
			queries = append(queries, r.URL.RawQuery)
			answer = `{"comments":[` + comment + `]}`
			if r.URL.Query().Get("pull_request") == "7" {
				answer = `{"comments":[]}`
			}
		case "PATCH " + comments + "/c1":
			answer = strings.Replace(comment, `"open"`, `"resolved","resolved_by":"ada@example.com"`, 1)
		case "POST " + links:
			answer = strings.Replace(link, "EXTERNAL", "false", 1)
		case "POST " + links + "/external":
			answer = strings.Replace(link, "EXTERNAL", "true", 1)
		case "DELETE " + links:
			answer = `{"revoked":2}`
		default:
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(answer))
	}))
	defer server.Close()
	t.Setenv("FAAS_API", server.URL)
	t.Setenv("FAAS_TOKEN", "token-for-tests")
	for _, tc := range []struct {
		args string
		code int
		want string
	}{
		{"--app shop", 0, "Grace (invited): Too red"},
		{"list --app shop --all --pr 42", 0, "Element: #pay"},
		{"--app shop --pr 7", 0, "No open comments"},
		{"link --app shop", 1, "usage:"},
		{"link --app shop --pr 42", 0, "keep the link to yourself"},
		{"link --app shop --pr 42 --external", 0, "Everyone who has the link"},
		{"resolve c1 --app shop", 0, "Resolved by ada@example.com"},
		{"reopen --app shop", 1, "usage:"},
		{"revoke --app shop --pr 42", 0, "Revoked 2 comment links"},
		{"remove c1 --app shop", 1, "usage:"},
	} {
		code, stdout, stderr := runCLI(t, append([]string{"preview", "comments"}, strings.Fields(tc.args)...)...)
		if code != tc.code || !strings.Contains(stdout+stderr, tc.want) || strings.Contains(stdout, "\x1b[31m") {
			t.Errorf("%s: exit %d, want %d with %q:\n%s%s", tc.args, code, tc.code, tc.want, stdout, stderr)
		}
	}
	if got := strings.Join(queries, " "); got != "state=open pull_request=42 pull_request=7&state=open" {
		t.Errorf("asked for %q", got)
	}
}
