package oci

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
)

func TestResolveTagDigestUsesOneAuthorizedHead(t *testing.T) {
	const digest = "sha256:e437193896d8b7c122308dac597e6abea146d6b17166ed146dca4a498404b292"
	var srv *httptest.Server
	var methods []string
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token/":
			_, _ = w.Write([]byte(`{"token":"anon"}`))
		case "/v2/library/node/manifests/26-alpine":
			methods = append(methods, r.Method)
			if r.Header.Get("Authorization") != "Bearer anon" {
				w.Header().Set("Www-Authenticate", `Bearer realm="`+srv.URL+`/token/",service="registry",scope="repository:library/node:pull"`)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Docker-Content-Digest", digest)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	u, _ := url.Parse(srv.URL)
	c := NewRegistryClient(WithEndpoint("http", u.Host))

	got, err := c.ResolveTagDigest(t.Context(), u.Host+"/library/node:26-alpine")
	if err != nil || got != digest {
		t.Fatalf("ResolveTagDigest = %q %v, want %s", got, err, digest)
	}
	for _, m := range methods {
		if m != http.MethodHead {
			t.Fatalf("methods = %v, want HEAD only (a GET counts as a Docker Hub pull)", methods)
		}
	}
	if _, err := c.ResolveTagDigest(t.Context(), u.Host+"/library/node:missing"); !errors.Is(err, ErrImageNotFound) {
		t.Fatalf("missing tag = %v, want ErrImageNotFound", err)
	}
	if got, err := c.ResolveTagDigest(t.Context(), u.Host+"/library/node@"+digest); err != nil || got != digest {
		t.Fatalf("digest reference = %q %v", got, err)
	}
}
