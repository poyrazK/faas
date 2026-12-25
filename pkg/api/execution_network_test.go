package api

import (
	"fmt"
	"slices"
	"testing"
)

// adr: 20261224160000 §1 — an allowlist is 1 to 20 public domain names, never
// an address, a port, a wildcard or an internal name.
func TestNormalizeExecutionNetworkAllow(t *testing.T) {
	got, err := NormalizeExecutionNetworkAllow([]string{"pypi.org", "api.example.com", "pypi.org"})
	if err != nil || !slices.Equal(got, []string{"api.example.com", "pypi.org"}) {
		t.Fatalf("got %v, %v", got, err)
	}
	many := make([]string, ExecutionNetworkAllowMax+1)
	for i := range many {
		many[i] = fmt.Sprintf("h%d.example.com", i)
	}
	if _, err := NormalizeExecutionNetworkAllow(many[1:]); err != nil {
		t.Fatalf("the maximum was refused: %v", err)
	}
	for _, bad := range [][]string{nil, {}, many, {""}, {"*.example.com"}, {"Example.com"}, {"example.com."}, {"example.com:443"},
		{"https://example.com"}, {"203.0.113.7"}, {"203.0.113.0/24"}, {"localhost"}, {"db.internal"}, {"api.svc.gregale"}, {"com"}} {
		if got, err := NormalizeExecutionNetworkAllow(bad); err == nil {
			t.Errorf("%v accepted as %v", bad, got)
		}
	}
}
