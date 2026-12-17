package gateway

// adr: 20261124094745 — verified MCP OAuth callers become the app's API
// consumers through apid, cached; refusals fail closed.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apidgrpc"
)

type fakeOAuthEnroller struct {
	calls                int
	issuer, subject      string
	email                apidgrpc.OAuthEmail
	id                   string
	active, accountTools bool
	err                  error
}

func (f *fakeOAuthEnroller) EnrollOAuthConsumer(_ context.Context, _, _, issuer, subject string, email apidgrpc.OAuthEmail) (apidgrpc.OAuthConsumer, error) {
	f.calls++
	f.issuer, f.subject, f.email = issuer, subject, email
	return apidgrpc.OAuthConsumer{ID: f.id, Active: f.active, AccountTools: f.accountTools}, f.err
}

func TestMCPOAuthConsumerEnrollment(t *testing.T) {
	p := &api.MCPResourcePolicy{Resource: "https://app.example/mcp", Scopes: []string{"mcp:read"}, ToolScopes: map[string][]string{"read": {}}}
	rule := &EdgeRuleJWTResolved{Issuer: "https://issuer.example", MCP: p}
	app := App{ID: "app-1", AccountID: "acct-1"}
	call := func(h *Handler, subject string) (*httptest.ResponseRecorder, *http.Request, bool) {
		r := httptest.NewRequest("POST", "https://app.example/mcp", strings.NewReader(`{"method":"tools/call","params":{"name":"read"}}`))
		r.Header.Set("Authorization", "Bearer jwt")
		w := httptest.NewRecorder()
		return w, r, h.applyMCPResourcePolicy(w, r, app, rule)
	}
	handler := func(e *fakeOAuthEnroller, subject string) *Handler {
		h := &Handler{apiMonetization: monetizationOn, jwtVerifier: &countingJWTVerifier{onVerify: func(context.Context, string, *EdgeRuleJWTResolved) (*JWTClaims, error) {
			return &JWTClaims{Subject: subject, Exp: time.Now().Add(time.Minute), Custom: map[string]string{"scope": "mcp:read", "email": "ada@example.com",
				"email_verified": "true"}}, nil
		}}}
		return h.WithOAuthConsumers(e)
	}

	enroller := &fakeOAuthEnroller{id: "consumer-1", active: true}
	h := handler(enroller, "u1")
	for range 2 {
		w, r, handled := call(h, "u1")
		if handled || authenticatedFrom(r.Context()).ConsumerID != "consumer-1" {
			t.Fatalf("handled=%v consumer=%q body=%s", handled, authenticatedFrom(r.Context()).ConsumerID, w.Body)
		}
	}
	if enroller.calls != 1 || enroller.issuer != "https://issuer.example" || enroller.subject != "u1" || enroller.email != (apidgrpc.OAuthEmail{Address: "ada@example.com"}) {
		// The seller-run issuer's email_verified is not trusted (ADR-20261209184217 §5).
		t.Fatalf("enroller = %+v; want one cached call", enroller)
	}

	// An app that does not enroll callers serves them unattributed, and
	// is asked once for any caller.
	off := &fakeOAuthEnroller{err: apidgrpc.ErrOAuthConsumersOff}
	h = handler(off, "u1")
	for range 2 {
		if _, r, handled := call(h, "u1"); handled || authenticatedFrom(r.Context()).ConsumerID != "" {
			t.Fatal("off: caller refused or attributed")
		}
	}
	if off.calls != 1 {
		t.Fatalf("off asked %d times", off.calls)
	}

	for name, tc := range map[string]struct {
		enroller *fakeOAuthEnroller
		status   int
		code     string
	}{
		"revoked":     {&fakeOAuthEnroller{id: "consumer-1"}, http.StatusForbidden, "mcp_access_denied"},
		"daily limit": {&fakeOAuthEnroller{err: apidgrpc.ErrOAuthConsumerSignupLimit}, http.StatusTooManyRequests, api.CodeConsumerSignupDailyLimit},
		// A permanent refusal (free plan gone) is never served unattributed,
		// whether or not this gateway saw the app enroll anyone.
		"refused": {&fakeOAuthEnroller{err: apidgrpc.ErrOAuthConsumerRefused}, http.StatusForbidden, "mcp_access_denied"},
	} {
		w, _, handled := call(handler(tc.enroller, "u1"), "u1")
		if !handled || w.Code != tc.status || !strings.Contains(w.Body.String(), tc.code) {
			t.Errorf("%s: handled=%v status=%d body=%s", name, handled, w.Code, w.Body)
		}
	}

	// apid down: an app not known to enroll callers keeps serving them
	// unattributed; one that enrolled a caller fails closed.
	down := &fakeOAuthEnroller{err: errors.New("unavailable")}
	if _, r, handled := call(handler(down, "u1"), "u1"); handled || authenticatedFrom(r.Context()).ConsumerID != "" {
		t.Fatal("apid down: an app not known to enroll callers was refused")
	}
	known := &fakeOAuthEnroller{id: "consumer-1", active: true}
	h = handler(known, "u1")
	call(h, "u1")
	known.err = errors.New("unavailable")
	h.jwtVerifier = &countingJWTVerifier{onVerify: func(context.Context, string, *EdgeRuleJWTResolved) (*JWTClaims, error) {
		return &JWTClaims{Subject: "u2", Exp: time.Now().Add(time.Minute), Custom: map[string]string{"scope": "mcp:read"}}, nil
	}}
	if w, _, handled := call(h, "u2"); !handled || w.Code != http.StatusServiceUnavailable ||
		!strings.Contains(w.Body.String(), api.CodeConsumerEnrollmentUnavailable) {
		t.Fatalf("apid down for an enrolling app: handled=%v status=%d body=%s", handled, w.Code, w.Body)
	}

	// Without API monetization nothing is enrolled.
	quiet := &fakeOAuthEnroller{id: "consumer-1", active: true}
	h = handler(quiet, "u1")
	h.apiMonetization = func() bool { return false }
	if _, r, handled := call(h, "u1"); handled || authenticatedFrom(r.Context()).ConsumerID != "" || quiet.calls != 0 {
		t.Fatal("enrolled while monetization is off")
	}
}

// A revoked OAuth caller is refused about as fast as a plan change reaches
// the gateway, not minutes later: consumer keys are checked on every request.
// While apid cannot answer, the caller's last answer keeps serving for up to
// oauthConsumerStaleMax, so an apid restart does not refuse paying callers.
func TestMCPOAuthConsumerRevocationIsPrompt(t *testing.T) {
	if oauthConsumerTTL > consumerPlanPolicyTTL {
		t.Fatalf("oauthConsumerTTL = %s, want at most consumerPlanPolicyTTL (%s)", oauthConsumerTTL, consumerPlanPolicyTTL)
	}
	p := &api.MCPResourcePolicy{Resource: "https://app.example/mcp", Scopes: []string{"mcp:read"}, ToolScopes: map[string][]string{"read": {}}}
	rule := &EdgeRuleJWTResolved{Issuer: "https://issuer.example", MCP: p}
	app := App{ID: "app-1", AccountID: "acct-1"}
	key := oauthConsumerCacheKey(app.ID, rule.Issuer, "u1")
	call := func(h *Handler) (*httptest.ResponseRecorder, *http.Request, bool) {
		r := httptest.NewRequest("POST", "https://app.example/mcp", strings.NewReader(`{"method":"tools/call","params":{"name":"read"}}`))
		r.Header.Set("Authorization", "Bearer jwt")
		w := httptest.NewRecorder()
		return w, r, h.applyMCPResourcePolicy(w, r, app, rule)
	}
	// age moves the caller's entry past its TTL, fetched by apid ago.
	age := func(h *Handler, ago time.Duration) {
		c := h.oauthConsumerCache
		c.mu.Lock()
		defer c.mu.Unlock()
		e := c.entries[key]
		e.expires, e.fetched = time.Now().Add(-time.Second), time.Now().Add(-ago)
		c.entries[key] = e
	}
	tests := []struct {
		name        string
		ago         time.Duration
		active      bool
		err         error
		wantHandled bool
		wantStatus  int
		wantID      string
	}{
		{name: "revoked after the TTL is refused", ago: oauthConsumerTTL, active: false, wantHandled: true, wantStatus: http.StatusForbidden},
		{name: "apid down serves the last answer", ago: oauthConsumerTTL, active: true, err: errors.New("apid unreachable"), wantID: "consumer-1"},
		{name: "apid down past the stale limit fails closed", ago: oauthConsumerStaleMax, active: true, err: errors.New("apid unreachable"),
			wantHandled: true, wantStatus: http.StatusServiceUnavailable},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			enroller := &fakeOAuthEnroller{id: "consumer-1", active: true}
			h := (&Handler{apiMonetization: monetizationOn, jwtVerifier: &countingJWTVerifier{onVerify: func(context.Context, string, *EdgeRuleJWTResolved) (*JWTClaims, error) {
				return &JWTClaims{Subject: "u1", Exp: time.Now().Add(time.Minute), Custom: map[string]string{"scope": "mcp:read"}}, nil
			}}}).WithOAuthConsumers(enroller)
			if _, r, handled := call(h); handled || authenticatedFrom(r.Context()).ConsumerID != "consumer-1" {
				t.Fatalf("first call: handled=%v consumer=%q", handled, authenticatedFrom(r.Context()).ConsumerID)
			}
			enroller.active, enroller.err = tc.active, tc.err
			age(h, tc.ago)
			w, r, handled := call(h)
			if handled != tc.wantHandled || (tc.wantHandled && w.Code != tc.wantStatus) {
				t.Fatalf("handled=%v status=%d body=%s; want handled=%v status=%d", handled, w.Code, w.Body, tc.wantHandled, tc.wantStatus)
			}
			if !tc.wantHandled && authenticatedFrom(r.Context()).ConsumerID != tc.wantID {
				t.Fatalf("consumer = %q, want %q", authenticatedFrom(r.Context()).ConsumerID, tc.wantID)
			}
			if enroller.calls != 2 {
				t.Fatalf("enroll calls = %d, want 2 (one refresh after the TTL)", enroller.calls)
			}
		})
	}
}
