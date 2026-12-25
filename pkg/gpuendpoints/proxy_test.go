package gpuendpoints

import (
	"bufio"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type routeFunc func(endpointID, token string) (Route, error)

func (f routeFunc) Route(_ context.Context, endpointID, token string) (Route, error) {
	return f(endpointID, token)
}

func proxyFor(t *testing.T, upstream http.HandlerFunc, spec Spec) (*httptest.Server, *Proxy) {
	t.Helper()
	provider := httptest.NewTLSServer(upstream)
	t.Cleanup(provider.Close)
	proxy := NewProxy(routeFunc(func(id, token string) (Route, error) {
		if id != "ep" || token != "good" {
			return Route{}, ErrNotFound
		}
		return Route{Endpoint: Endpoint{ID: "ep", Spec: spec}, Target: Target{URL: provider.URL + "/base", Authorization: "Bearer provider-key", PrivateHeaders: "X-Provider-"}}, nil
	}), provider.Client().Transport, slog.New(slog.NewTextHandler(io.Discard, nil)))
	front := httptest.NewServer(proxy)
	t.Cleanup(front.Close)
	return front, proxy
}

func call(t *testing.T, url, token string) *http.Response {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, url, strings.NewReader("prompt"))
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	request.Header.Set("Cookie", "session=1")
	request.Header.Set("X-Provider-Worker-Id", "strict other")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	return response
}

func status(t *testing.T, url, token string) int {
	t.Helper()
	response := call(t, url, token)
	defer func() { _ = response.Body.Close() }()
	return response.StatusCode
}

func TestProxySwapsCredentialsAndStreams(t *testing.T) {
	release := make(chan struct{})
	front, _ := proxyFor(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer provider-key" || r.Header.Get("Cookie") != "" || r.Header.Get("X-Provider-Worker-Id") != "" {
			t.Errorf("headers at the provider: %v", r.Header)
		}
		if r.URL.EscapedPath() != "/base/v1/a%2Fb" || r.URL.RawQuery != "x=1" {
			t.Errorf("path at the provider: %s?%s", r.URL.EscapedPath(), r.URL.RawQuery)
		}
		w.Header().Set("Set-Cookie", "provider=1")
		w.Header().Set("X-Provider-Worker-Id", "w1")
		_, _ = io.WriteString(w, "first\n")
		w.(http.Flusher).Flush()
		<-release
		_, _ = io.WriteString(w, "second\n")
	}, testSpec())
	response := call(t, front.URL+"/gpu/ep/v1/a%2Fb?x=1", "good")
	defer func() { _ = response.Body.Close() }()
	reader := bufio.NewReader(response.Body)
	if line, err := reader.ReadString('\n'); err != nil || line != "first\n" {
		t.Fatalf("the first chunk was held back: %q %v", line, err)
	}
	close(release)
	if line, _ := reader.ReadString('\n'); line != "second\n" {
		t.Fatalf("second chunk %q", line)
	}
	if response.Header.Get("Set-Cookie") != "" || response.Header.Get("X-Provider-Worker-Id") != "" {
		t.Error("the provider's headers reached the caller")
	}
}

func TestProxyRefusals(t *testing.T) {
	front, _ := proxyFor(t, func(http.ResponseWriter, *http.Request) { t.Error("refused request reached the provider") }, testSpec())
	for name, test := range map[string]struct {
		path, token string
		want        int
	}{
		"no token": {"/gpu/ep/x", "", 401}, "wrong token": {"/gpu/ep/x", "bad", 401},
		"other endpoint": {"/gpu/other/x", "good", 401}, "no path": {"/gpu/ep", "good", 404},
	} {
		if got := status(t, front.URL+test.path, test.token); got != test.want {
			t.Errorf("%s: %d, want %d", name, got, test.want)
		}
	}
}

func TestProxyTimeoutAndFailureHideTheProvider(t *testing.T) {
	spec := testSpec()
	spec.RequestTimeoutSeconds = 1
	front, proxy := proxyFor(t, func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
	}, spec)
	if got := status(t, front.URL+"/gpu/ep/x", "good"); got != http.StatusGatewayTimeout {
		t.Fatalf("timeout answered %d", got)
	}
	proxy.transport = failingTransport{}
	response := call(t, front.URL+"/gpu/ep/x", "good")
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusBadGateway || strings.Contains(string(body), "provider.internal") {
		t.Fatalf("failure answered %d: %s", response.StatusCode, body)
	}
}

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("dial provider.internal: refused")
}

func TestTokensOpenOneEndpointUntilRevoked(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	first, second := f.create("chat", testSpec()), f.create("embed", testSpec())
	token, err := f.service.CreateToken(ctx, f.account, first.ID, "web")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.CreateToken(ctx, f.account, first.ID, "web"); !errors.Is(err, ErrConflict) {
		t.Errorf("same token name: %v", err)
	}
	if _, err := f.service.Route(ctx, first.ID, token); !errors.Is(err, errStarting) {
		t.Errorf("route before ready: %v", err)
	}
	f.sweep()
	if route, err := f.service.Route(ctx, first.ID, token); err != nil || route.Target.URL == "" {
		t.Fatalf("route: %v", err)
	}
	if _, err := f.service.Route(ctx, second.ID, token); !errors.Is(err, ErrNotFound) {
		t.Errorf("token opened another endpoint: %v", err)
	}
	if _, err := f.service.CreateToken(ctx, "11111111-1111-1111-1111-111111111111", first.ID, "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("token for another account's endpoint: %v", err)
	}
	if err := f.service.RevokeToken(ctx, f.account, first.ID, "web"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Route(ctx, first.ID, token); !errors.Is(err, ErrNotFound) {
		t.Errorf("revoked token: %v", err)
	}
}

func TestProxyCachesARouteOnlyBriefly(t *testing.T) {
	lookups := 0
	proxy := NewProxy(routeFunc(func(string, string) (Route, error) { lookups++; return Route{}, nil }), nil, slog.Default())
	now := time.Now()
	proxy.now = func() time.Time { return now }
	for _, step := range []time.Duration{0, routeTTL - 1, 1} {
		now = now.Add(step)
		if _, err := proxy.route(context.Background(), routeKey{"ep", "t"}); err != nil {
			t.Fatal(err)
		}
	}
	if lookups != 2 {
		t.Fatalf("%d lookups, want 2", lookups)
	}
}
