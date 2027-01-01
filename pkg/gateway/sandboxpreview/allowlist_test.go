// adr: 20261224140700 §4 — a port's IP allowlist is checked besides the
// preview token, before the rate limit and any resume; an address that is
// not on it, or is unknown, gets the 404 of a port that does not exist.
package sandboxpreview_test

import (
	"net/http"
	"net/netip"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestAllowlistOnPreviews(t *testing.T) {
	f := newFixture(t)
	office := []netip.Prefix{netip.MustParsePrefix("203.0.113.0/24")}
	f.routes.route.AllowedIPs = api.SandboxAllowlists{Account: office, Ports: map[int][]netip.Prefix{3000: office}}
	bearer := "Bearer " + f.token(t, sandboxID, 3000)
	for _, tc := range []struct {
		name   string
		port   int
		header []string
		want   int
	}{
		{"public, allowed", 8080, []string{"X-Forwarded-For", "203.0.113.7"}, http.StatusOK},
		{"public, elsewhere", 8080, []string{"X-Forwarded-For", "198.51.100.7"}, http.StatusNotFound},
		{"public, unknown client", 8080, nil, http.StatusNotFound},
		{"public, ambiguous client", 8080, []string{"X-Forwarded-For", "203.0.113.7", "X-Forwarded-For", "198.51.100.7"}, http.StatusNotFound},
		{"private, allowed with its token", 3000, []string{"X-Forwarded-For", "203.0.113.7", "Authorization", bearer}, http.StatusOK},
		{"private, allowed without a token", 3000, []string{"X-Forwarded-For", "203.0.113.7"}, http.StatusNotFound},
		{"private, elsewhere with its token", 3000, []string{"X-Forwarded-For", "198.51.100.7", "Authorization", bearer}, http.StatusNotFound},
	} {
		if rec := f.do(t, host(tc.port, sandboxID), "/", tc.header...); rec.Code != tc.want {
			t.Errorf("%s = %d, want %d", tc.name, rec.Code, tc.want)
		}
	}
}

func TestAllowlistComesBeforeTheResume(t *testing.T) {
	f := newFixture(t)
	resumer := &fakeResumer{}
	f.h.Resumer = resumer
	f.routes.route.Paused, f.routes.route.NodeID, f.routes.route.InstanceID = true, "", ""
	f.routes.route.AllowedIPs.Ports = map[int][]netip.Prefix{3000: {netip.MustParsePrefix("203.0.113.0/24")}}
	rec := f.do(t, host(3000, sandboxID), "/", "X-Forwarded-For", "198.51.100.7", "Authorization", "Bearer "+f.token(t, sandboxID, 3000))
	if rec.Code != http.StatusNotFound || len(resumer.tokens) != 0 {
		t.Fatalf("answer %d after %d resumes, want 404 and none", rec.Code, len(resumer.tokens))
	}
}
