package emailverify_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/emailverify"
	"github.com/onebox-faas/faas/pkg/state"
)

const validToken = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA" // 43 chars, 32 bytes

func confirm(t *testing.T, c emailverify.Confirmer, body string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/auth/verify-email/confirm", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	c.ServeHTTP(rec, req, state.Account{ID: "acct-1", Email: "a@example.com"})
	return rec
}

// Only token refusals answer 403 or 410, the statuses the route's per-IP
// limiter counts: a store failure is a 500 and a store without token
// lookups a 501, neither of which charges the sign-in bucket.
func TestConfirmerStatuses(t *testing.T) {
	consumed := false
	consume := func(context.Context, []byte) (string, error) { consumed = true; return "acct-1", nil }
	owner := func(id string, err error) func(context.Context, []byte) (string, error) {
		return func(context.Context, []byte) (string, error) { return id, err }
	}
	body := `{"token":"` + validToken + `"}`
	for _, tc := range []struct {
		name   string
		lookup func(context.Context, []byte) (string, error)
		want   int
	}{
		{"own token", owner("acct-1", nil), http.StatusOK},
		{"other account", owner("acct-2", nil), http.StatusForbidden},
		{"dead token", owner("", state.ErrNotFound), http.StatusGone},
		{"store failure", owner("", errors.New("connection reset")), http.StatusInternalServerError},
		{"no token lookup", nil, http.StatusNotImplemented},
	} {
		consumed = false
		rec := confirm(t, emailverify.Confirmer{TokenAccount: tc.lookup, Consume: consume}, body)
		if rec.Code != tc.want {
			t.Errorf("%s = %d %s, want %d", tc.name, rec.Code, rec.Body.String(), tc.want)
		}
		if consumed != (tc.want == http.StatusOK) {
			t.Errorf("%s: token consumed = %v", tc.name, consumed)
		}
	}
}

// A link host is compared without case, a trailing dot or IPv6 brackets,
// and loopback names are one server.
func TestConfirmerLinkHosts(t *testing.T) {
	c := emailverify.Confirmer{
		TokenAccount: func(context.Context, []byte) (string, error) { return "acct-1", nil },
		Consume:      func(context.Context, []byte) (string, error) { return "acct-1", nil },
	}
	for _, tc := range []struct {
		hosts    []string
		linkHost string
		ok       bool
	}{
		{nil, "anything.example", true},
		{[]string{"example.test", "www.example.test", "[::1]"}, "::1", true},
		{[]string{"example.test", "[::1]"}, "localhost", true},
		{[]string{"example.test"}, "EXAMPLE.test.", true},
		{[]string{"example.test"}, "staging.example.test", false},
		{[]string{"example.test"}, "127.0.0.1", false},
	} {
		c.LinkHosts = tc.hosts
		rec := confirm(t, c, `{"token":"`+validToken+`","link_host":"`+tc.linkHost+`"}`)
		if got := rec.Code == http.StatusOK; got != tc.ok {
			t.Errorf("hosts %q link %q = %d %s, want ok=%v", tc.hosts, tc.linkHost, rec.Code, rec.Body.String(), tc.ok)
		}
		if !tc.ok && !strings.Contains(rec.Body.String(), api.CodeVerificationLinkOtherServer) {
			t.Errorf("hosts %q link %q: body %s lacks %s", tc.hosts, tc.linkHost, rec.Body.String(), api.CodeVerificationLinkOtherServer)
		}
	}
}
