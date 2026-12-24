package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Sign-in puts the principal on the request in place, and the metrics around
// the limiter read it there. A copy counted every request as anonymous.
func TestAuthLimitKeepsTheRequestItWasGiven(t *testing.T) {
	type principalKey struct{}
	h := AuthLimitWithLimiter(AuthLimitConfig{}, NewLimiter(AuthLimitConfig{}))(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		*r = *r.WithContext(context.WithValue(r.Context(), principalKey{}, "acct"))
	}))
	r := httptest.NewRequest(http.MethodGet, "/v1/account", nil)
	h.ServeHTTP(httptest.NewRecorder(), r)
	if r.Context().Value(principalKey{}) != "acct" {
		t.Fatal("the caller's request does not have the principal")
	}
}
