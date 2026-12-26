package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeAgentPageReader struct {
	hosts map[string]string
	err   error
}

func (f *fakeAgentPageReader) AgentPageHosts(context.Context, string) (map[string]string, error) {
	return f.hosts, f.err
}

// adr: 20261222164500 — a seller's agents page has its host to itself: the
// app behind the domain serves nothing there and never sees the session.
func TestControlPlaneProxyServesAgentPageHosts(t *testing.T) {
	t.Setenv("FAAS_APPS_DOMAIN", "gregale.dev")
	var got *http.Request
	controlPlane := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(r.Context())
		w.Header().Add("Set-Cookie", "__Host-gregale_agents=new; Path=/")
		w.Header().Add("Set-Cookie", "faas_session=platform; Path=/")
		_, _ = w.Write([]byte("control-plane"))
	}))
	defer controlPlane.Close()
	handler, err := newControlPlaneProxy(controlPlane.URL, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("app")) }), slog.Default())
	if err != nil {
		t.Fatal(err)
	}
	proxy := handler.(*controlPlaneProxy)
	reader := &fakeAgentPageReader{hosts: map[string]string{"agents.acme.com": "acct"}}
	proxy.agentPages = newAgentPageHosts(reader, slog.Default())
	call := func(host, path string) *httptest.ResponseRecorder {
		got = nil
		req := httptest.NewRequest(http.MethodGet, "http://"+host+path, nil)
		req.Header.Set("Cookie", "other=1; __Host-gregale_agents=session")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	// Until the hosts are known no app gets a page's session or paths, and
	// everything else goes on.
	reader.err = errors.New("database starting")
	proxy.agentPages.refresh(t.Context())
	if rec := call("agents.acme.com", "/"); rec.Code != http.StatusServiceUnavailable || got != nil {
		t.Fatalf("before the hosts are known = %d %q", rec.Code, rec.Body)
	}
	plain := httptest.NewRecorder()
	handler.ServeHTTP(plain, httptest.NewRequest(http.MethodGet, "http://www.acme.com/", nil))
	if plain.Body.String() != "app" {
		t.Fatalf("an app before the hosts are known = %d %q", plain.Code, plain.Body)
	}
	reader.err = nil
	proxy.agentPages.refresh(t.Context())
	reader.err = errors.New("database gone")
	proxy.agentPages.refresh(t.Context()) // the last set stands
	for _, tc := range []struct{ host, path, want, forwarded string }{
		{"agents.acme.com", "/", "control-plane", "/v1/customer-agents"},
		{"Agents.Acme.com:443", "/v1/customer-agents", "control-plane", "/v1/customer-agents"},
		{"agents.acme.com", "/v1/customer-agents.js", "control-plane", "/v1/customer-agents.js"},
		{"agents.acme.com", "/v1/customer-agents/self/agents", "control-plane", "/v1/customer-agents/self/agents"},
		{"agents.acme.com", "/v1/customer-agents-of-mine", "404", ""},
		{"agents.acme.com", "/v1/apps", "404", ""},
		{"agents.acme.com", "/.well-known/anything", "404", ""},
		{"agents.acme.com", "/index.html", "404", ""},
		{"www.acme.com", "/", "app", ""},
		{"www.acme.com", "/v1/customer-agents", "app", ""},
	} {
		rec := call(tc.host, tc.path)
		if tc.want == "404" {
			if rec.Code != http.StatusNotFound || got != nil {
				t.Errorf("%s%s = %d %s", tc.host, tc.path, rec.Code, rec.Body)
			}
			continue
		}
		if strings.TrimSpace(rec.Body.String()) != tc.want {
			t.Errorf("%s%s = %q, want %q", tc.host, tc.path, rec.Body, tc.want)
			continue
		}
		if tc.forwarded == "" {
			continue
		}
		if got.URL.Path != tc.forwarded || got.Header.Get("Cookie") != "__Host-gregale_agents=session" || !strings.EqualFold(got.Host, tc.host) {
			t.Errorf("%s%s reached the API as %s%s with cookie %q", tc.host, tc.path, got.Host, got.URL.Path, got.Header.Get("Cookie"))
		}
		if cookies := rec.Header().Values("Set-Cookie"); len(cookies) != 1 || !strings.HasPrefix(cookies[0], "__Host-gregale_agents=") {
			t.Errorf("%s%s set %q", tc.host, tc.path, cookies)
		}
	}
	// Handlers in front of the proxy, such as public bucket files, never see
	// a page host.
	root := proxy.agentPageFirst(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("bucket")) }))
	for target, want := range map[string]int{"http://agents.acme.com/assets/x.html": http.StatusNotFound, "http://www.acme.com/assets/x.html": http.StatusOK} {
		rec := httptest.NewRecorder()
		root.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		if rec.Code != want || (rec.Body.String() == "bucket") != (want == http.StatusOK) {
			t.Errorf("%s = %d %q", target, rec.Code, rec.Body)
		}
	}
	// A compute edge runs no API and passes the request on as it came.
	forwarded := ""
	proxy.agentPageForward = http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { forwarded = r.Host + r.URL.Path })
	if call("agents.acme.com", "/"); forwarded != "agents.acme.com/" || got != nil {
		t.Errorf("the compute edge forwarded %q", forwarded)
	}
	if call("agents.acme.com", "/admin").Code != http.StatusNotFound || forwarded != "agents.acme.com/" {
		t.Error("the compute edge forwarded a path the page has not")
	}
}
