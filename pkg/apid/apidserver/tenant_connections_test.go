package apidserver_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/apid/tenantconnections"
	"github.com/onebox-faas/faas/pkg/state"
	connectionstore "github.com/onebox-faas/faas/pkg/state/tenantconnections"
)

// noSignIns is a store in which no link or answer matches.
type noSignIns struct{ tenantconnections.Store }

func (noSignIns) OpenSignIn(context.Context, string) (connectionstore.SignIn, error) {
	return connectionstore.SignIn{}, connectionstore.ErrLinkUsed
}

func (noSignIns) RefuseSignIn(context.Context, string, string, string) (connectionstore.Returned, error) {
	return connectionstore.Returned{}, connectionstore.ErrLinkUsed
}

func TestTenantConnectionPagesAreLimitedPerAddress(t *testing.T) {
	srv := apidserver.NewServerWithDeps(state.NewMemStore(), slog.New(slog.NewTextHandler(io.Discard, nil)), "gregale.dev", apidserver.NoopNotifier{}, "", apidserver.NoopMailer{}, apidserver.StubGithubdClient{}, nil, nil, 0, "")
	srv.ConfigureTenantConnectionPagesForTest(noSignIns{}, true)
	h := srv.Handler()
	secret := strings.Repeat("A", 43)
	open := func(link, ip string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodGet, "/oauth/connect?link="+link, nil)
		r.RemoteAddr = ip + ":40000"
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	back := func(ip string) int {
		r := httptest.NewRequest(http.MethodGet, "/oauth/connections/callback?error=access_denied&state="+secret, nil)
		r.RemoteAddr = ip + ":40000"
		r.AddCookie(&http.Cookie{Name: "__Host-gregale_connect", Value: secret})
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	const office, elsewhere = "203.0.113.9", "203.0.113.10"
	// What cannot be a link costs no read, so another site's page cannot use
	// up a visitor's attempts with it.
	for range api.TenantConnectionPageMissesPerMinute + 1 {
		if code := open("x", office).Code; code != http.StatusBadRequest {
			t.Fatalf("a malformed link: %d, want 400", code)
		}
	}
	for i := range api.TenantConnectionPageMissesPerMinute {
		if code := open(secret, office).Code; code != http.StatusGone {
			t.Fatalf("used link %d: %d, want 410", i+1, code)
		}
	}
	w := open(secret, office)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") != "60" || !strings.HasPrefix(w.Header().Get("Content-Type"), "text/html") {
		t.Errorf("past the limit: %d %v", w.Code, w.Header())
	}
	if code := open(secret, elsewhere).Code; code != http.StatusGone {
		t.Errorf("another address: %d, want 410", code)
	}
	// Used links do not stop a customer who comes back from the provider.
	for range api.TenantConnectionPageMissesPerMinute {
		if code := back(office); code != http.StatusGone {
			t.Fatalf("an answer after too many links: %d, want 410", code)
		}
	}
	if code := back(office); code != http.StatusTooManyRequests {
		t.Errorf("too many answers: %d, want 429", code)
	}
}

// Off, a seller can still end what customers connected.
func TestTenantConnectionsSwitchedOff(t *testing.T) {
	for _, on := range []bool{true, false} {
		srv := apidserver.NewServerWithDeps(state.NewMemStore(), slog.New(slog.NewTextHandler(io.Discard, nil)), "gregale.dev", apidserver.NoopNotifier{}, "", apidserver.NoopMailer{}, apidserver.StubGithubdClient{}, nil, nil, 0, "")
		srv.ConfigureTenantConnectionPagesForTest(noSignIns{}, on)
		use, end := srv.TenantConnectionRoutesForTest()
		get := func(h http.Handler) int {
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/oauth/connect?link=x", nil))
			return w.Code
		}
		wantUse, wantPage := http.StatusOK, http.StatusBadRequest
		if !on {
			wantUse, wantPage = http.StatusNotFound, http.StatusNotFound
		}
		if u, e, p := get(use), get(end), get(srv.Handler()); u != wantUse || e != http.StatusOK || p != wantPage {
			t.Errorf("on=%v: use %d, end %d, page %d", on, u, e, p)
		}
	}
}
