// adr: 20261206083500 §4 — a capture read takes its own fields and no
// screenshot, checked where every browser action is.
package agents_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestValidateSandboxActionCaptureReads(t *testing.T) {
	for _, tc := range []struct {
		kind string
		a    agents.SandboxActionArgs
		want string
	}{
		{kind: "network"},
		{kind: "network", a: agents.SandboxActionArgs{SandboxBrowserCapture: api.SandboxBrowserCapture{Limit: 50, URLContains: "api", ErrorsOnly: true}}},
		{kind: "console", a: agents.SandboxActionArgs{SandboxBrowserCapture: api.SandboxBrowserCapture{Level: "warning"}}},
		{kind: "network_body", a: agents.SandboxActionArgs{SandboxBrowserCapture: api.SandboxBrowserCapture{Entry: 4}}},
		{kind: "har", a: agents.SandboxActionArgs{SandboxBrowserCapture: api.SandboxBrowserCapture{Path: "/workspace/a.har"}}},
		{kind: "network", a: agents.SandboxActionArgs{Screenshot: true}, want: "takes no screenshot"},
		{kind: "network", a: agents.SandboxActionArgs{SandboxBrowserCapture: api.SandboxBrowserCapture{Limit: 501}}, want: "limit must be"},
		{kind: "network_body", want: "needs the entry"},
		{kind: "har", a: agents.SandboxActionArgs{SandboxBrowserCapture: api.SandboxBrowserCapture{Path: "/etc/a.har"}}, want: "path must be"},
	} {
		got := agents.ValidateSandboxAction(tc.kind, tc.a, api.SandboxNetworkWeb, 30)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("ValidateSandboxAction(%s, %+v) = %q, want %q", tc.kind, tc.a, got, tc.want)
		}
	}
}
