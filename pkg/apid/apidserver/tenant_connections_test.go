package apidserver_test

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// The connection pages take no key, so each address gets a few links that
// are not valid. Another address, and the CLI's sign-in, are not affected.
func TestTenantConnectionPagesAreLimitedPerAddress(t *testing.T) {
	srv := apidserver.NewServerWithDeps(state.NewMemStore(), slog.New(slog.NewTextHandler(io.Discard, nil)), "gregale.dev", apidserver.NoopNotifier{}, "", apidserver.NoopMailer{}, apidserver.StubGithubdClient{}, nil, nil, 0, "")
	srv.ConfigureTenantConnectionPagesForTest()
	h := srv.Handler()
	fire := func(method, path, ip string) int {
		r := httptest.NewRequest(method, path, strings.NewReader("link=no"))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		r.RemoteAddr = ip + ":40000"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	pages := []struct{ method, path string }{
		{http.MethodGet, "/oauth/connect?link=no"}, {http.MethodPost, "/oauth/connect"}, {http.MethodGet, "/oauth/connections/callback?state=no"},
	}
	for i := range 10 {
		p := pages[i%len(pages)]
		if code := fire(p.method, p.path, "203.0.113.9"); code != http.StatusGone {
			t.Fatalf("attempt %d, %s %s: %d, want 410", i+1, p.method, p.path, code)
		}
	}
	for _, p := range pages {
		if code := fire(p.method, p.path, "203.0.113.9"); code != http.StatusTooManyRequests {
			t.Errorf("past the limit, %s %s: %d, want 429", p.method, p.path, code)
		}
	}
	if code := fire(http.MethodGet, pages[0].path, "203.0.113.10"); code != http.StatusGone {
		t.Errorf("another address: %d, want 410", code)
	}
	if code := fire(http.MethodPost, "/v1/cli-auth/exchange", "203.0.113.9"); code == http.StatusTooManyRequests {
		t.Error("the CLI's sign-in shares the limit")
	}
}
