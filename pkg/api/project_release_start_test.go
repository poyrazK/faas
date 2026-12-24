package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type startTripper func(*http.Request) (*http.Response, error)

func (f startTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A start waits for cold boots inside the request, past the default timeout,
// also through a wrapped transport as the CLI has.
func TestStartProjectReleaseTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"release":{"id":"r1"}}`))
	}))
	defer server.Close()
	var deadline time.Duration
	var marked bool
	client := NewClient(server.URL, "token").WrapTransport(func(next http.RoundTripper) http.RoundTripper {
		return startTripper(func(r *http.Request) (*http.Response, error) {
			if at, ok := r.Context().Deadline(); ok {
				deadline = time.Until(at)
			}
			marked = r.Context().Value(projectReleaseStartKey{}) == true
			return next.RoundTrip(r)
		})
	})
	out, err := client.StartProjectRelease(context.Background(), "shop", StartProjectReleaseRequest{PlanHash: "h"})
	if err != nil || out.Release.ID != "r1" {
		t.Fatalf("start = %+v %v", out, err)
	}
	if !marked || deadline <= DefaultClientTimeout {
		t.Fatalf("start request: long header wait %v, deadline %s", marked, deadline)
	}
	transport, ok := newClientTransport().(agentReasonTransport)
	if !ok || transport.releaseStart.(*http.Transport).ResponseHeaderTimeout != ProjectReleaseStartTimeout {
		t.Fatal("the release start transport does not wait for cold boots")
	}
	if client.http.Timeout != DefaultClientTimeout {
		t.Fatalf("the start changed the client's timeout to %s", client.http.Timeout)
	}
}
