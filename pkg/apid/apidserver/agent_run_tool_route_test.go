package apidserver_test

import (
	"net/http/httptest"
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/apidserver"
)

// Only the gateway's own direct loopback connection skips the run-call
// routes' 404 limit. A request a local proxy relays is limited, even when
// its forwarding header is one the rate limiter cannot read and so falls
// back to the loopback peer.
func TestAgentRunToolRouteExemptsOnlyDirectLoopback(t *testing.T) {
	for name, tc := range map[string]struct {
		remote string
		header map[string]string
		want   bool
	}{
		"the gateway on this host":        {remote: "127.0.0.1:41000", want: true},
		"IPv6 loopback":                   {remote: "[::1]:41000", want: true},
		"another host":                    {remote: "203.0.113.7:41000"},
		"relayed by a local proxy":        {remote: "127.0.0.1:41000", header: map[string]string{"X-Forwarded-For": "203.0.113.7"}},
		"relayed with two forwarded hops": {remote: "127.0.0.1:41000", header: map[string]string{"X-Forwarded-For": "a, b"}},
		"relayed with Forwarded":          {remote: "127.0.0.1:41000", header: map[string]string{"Forwarded": "for=203.0.113.7"}},
		"relayed with X-Real-IP":          {remote: "127.0.0.1:41000", header: map[string]string{"X-Real-IP": "203.0.113.7"}},
		"an unparseable peer":             {remote: "nonsense"},
	} {
		r := httptest.NewRequest("POST", "/v1/agent-tools/run-calls", nil)
		r.RemoteAddr = tc.remote
		for k, v := range tc.header {
			r.Header.Set(k, v)
		}
		if got := apidserver.DirectLoopback(r); got != tc.want {
			t.Errorf("%s: directLoopback = %v, want %v", name, got, tc.want)
		}
	}
}
