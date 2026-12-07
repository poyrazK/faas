// adr: 20261206083500 §4 — a capture read takes its own fields and no
// screenshot, checked where every browser action is; amendment 1 — capture
// reads and other actions count against separate caps.
package agents_test

import (
	"context"
	"errors"
	"fmt"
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

func TestCaptureReadsCountApartFromActions(t *testing.T) {
	_, s := agentdFixture(t)
	ctx := context.Background()
	sb := admitSandbox(t, s, agents.SandboxAdmission{Browser: true, NetworkMode: "web"})
	snapshot := agents.SandboxActionArgs{MaxChars: 4000}
	for i := range 2 {
		if _, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "snapshot", snapshot, fmt.Sprintf("a-%d", i), 2); err != nil {
			t.Fatalf("action %d: %v", i, err)
		}
	}
	full := (*agents.SandboxActionsFullError)(nil)
	if _, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "snapshot", snapshot, "a-full", 2); !errors.As(err, &full) ||
		full.CaptureReads || full.Limit != 2 {
		t.Fatalf("an action past the cap = %v", err)
	}
	for i := range 3 {
		if _, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "network", agents.SandboxActionArgs{}, fmt.Sprintf("r-%d", i), 3); err != nil {
			t.Fatalf("a capture read on a session that ran its actions, %d: %v", i, err)
		}
	}
	if _, _, err := s.CreateSandboxAPIAction(ctx, account, sb.ID, "console", agents.SandboxActionArgs{}, "r-full", 3); !errors.As(err, &full) ||
		!full.CaptureReads || full.Limit != 3 {
		t.Fatalf("a capture read past its cap = %v", err)
	}
	th, err := s.BrowserSessionThread(ctx, account, sb.ID)
	if err != nil || th.Actions != 2 || th.CaptureReads != 3 {
		t.Fatalf("thread = %+v, %v", th, err)
	}
}
