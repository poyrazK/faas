// adr: 20261224104108

package api

import (
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Publishing waits for the example call, which may take longer than any other
// JSON request.
func TestPublishMarketListingOutlastsTheExampleCall(t *testing.T) {
	if MarketPublishTimeout <= MarketExampleWait {
		t.Fatalf("the client waits %s for an example call of up to %s", MarketPublishTimeout, MarketExampleWait)
	}
	c := NewClient("https://api.example.test", "fp_live_x")
	if got := c.operationHTTP(MarketPublishTimeout).Timeout; got != MarketPublishTimeout {
		t.Fatalf("timeout %s", got)
	}
	built, ok := c.http.Transport.(agentReasonTransport)
	if !ok {
		t.Fatal("not the client's own transport")
	}
	if long, ok := built.longAnswer.(*http.Transport); !ok || long.ResponseHeaderTimeout < max(MarketPublishTimeout, IssueFixClientTimeout) {
		t.Fatalf("header wait %+v", built.longAnswer)
	}
	c.http.Transport = agentReasonTransport{
		next: transportFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("sent with the 30 s header wait") }),
		longAnswer: transportFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusOK, ContentLength: -1, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"address":"acme/x"}`)), Request: r}, nil
		}),
	}
	if out, err := c.PublishMarketListing(t.Context(), "x", PublishMarketListingRequest{}); err != nil || out.Address != "acme/x" {
		t.Fatalf("published %+v, %v", out, err)
	}
}

// The SDKs parse a key's scopes into the specification's closed list, so one
// key with an unlisted scope would break listing all of them.
func TestMarketCallScopeIsInTheSpecification(t *testing.T) {
	raw, err := os.ReadFile("../../api/openapi.yaml")
	if err != nil {
		t.Fatal(err)
	}
	lists := 0
	for line := range strings.Lines(string(raw)) {
		if !strings.Contains(line, "enum: [admin, apps:read") {
			continue
		}
		lists++
		if !strings.Contains(line, " "+ScopeMarketCall+",") {
			t.Errorf("a scope list without %s: %.120s", ScopeMarketCall, line)
		}
	}
	if lists != 4 {
		t.Fatalf("found %d scope lists, want 4", lists)
	}
}
