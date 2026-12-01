package gateway

import (
	"net/http"
	"testing"
)

// Spec §4.1.2.16: an async route never persists credentials. Every header
// the mirror always strips stays out of the stored invocation too.
func TestAsyncRouteHeadersDropCredentials(t *testing.T) {
	in := http.Header{"X-Export-Format": []string{"csv"}}
	for _, name := range alwaysStrippedHeaders {
		in.Set(name, "secret")
	}
	in.Set("x-api-key", "secret")
	got := asyncRouteHeaders(in)
	if len(got) != 1 || got["X-Export-Format"] != "csv" {
		t.Fatalf("asyncRouteHeaders kept %v; want only X-Export-Format", got)
	}
}
