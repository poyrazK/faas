// adr: 20261211201414 §1–§5 — form and page actions are checked where every
// browser action is: a target that is a ref or a selector, click's button
// and count, drag's target, check's state and the two new wait conditions.
package agents_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

func TestValidateSandboxActionFormActions(t *testing.T) {
	yes := true
	form := func(f api.SandboxBrowserForm) agents.SandboxActionArgs {
		return agents.SandboxActionArgs{SandboxBrowserForm: f}
	}
	for _, tc := range []struct {
		kind string
		a    agents.SandboxActionArgs
		want string
	}{
		{kind: "click", a: agents.SandboxActionArgs{Ref: 2, Button: "right"}},
		{kind: "click", a: agents.SandboxActionArgs{Ref: 2, SandboxBrowserForm: api.SandboxBrowserForm{ClickCount: 2}}},
		{kind: "click", a: form(api.SandboxBrowserForm{Selector: "#buy"})},
		{kind: "click", want: "needs the ref of an element from the last snapshot, or a CSS selector"},
		{kind: "click", a: agents.SandboxActionArgs{Ref: -1}, want: "ref is out of range"},
		{kind: "type", a: agents.SandboxActionArgs{Text: "hi", SandboxBrowserForm: api.SandboxBrowserForm{Selector: "input[name=q]"}}},
		{kind: "select", a: agents.SandboxActionArgs{Values: []string{"M"}, SandboxBrowserForm: api.SandboxBrowserForm{Selector: "select"}}},
		{kind: "select", a: agents.SandboxActionArgs{Values: []string{"M"}}, want: "needs the ref"},
		{kind: "upload", a: agents.SandboxActionArgs{Paths: []string{"/workspace/a.pdf"}, SandboxBrowserForm: api.SandboxBrowserForm{Selector: "input[type=file]"}}},
		{kind: "drag", a: agents.SandboxActionArgs{Ref: 1, SandboxBrowserForm: api.SandboxBrowserForm{ToRef: 2}}},
		{kind: "drag", a: agents.SandboxActionArgs{Ref: 1}, want: "needs its target"},
		{kind: "check", a: agents.SandboxActionArgs{Ref: 1, SandboxBrowserForm: api.SandboxBrowserForm{Checked: &yes}}},
		{kind: "check", a: agents.SandboxActionArgs{Ref: 1}, want: "check needs checked"},
		{kind: "wait", a: agents.SandboxActionArgs{WaitFor: "selector", SandboxBrowserForm: api.SandboxBrowserForm{Selector: ".done"}}},
		{kind: "wait", a: agents.SandboxActionArgs{WaitFor: "network_idle"}},
		{kind: "wait", a: agents.SandboxActionArgs{WaitFor: "selector"}, want: "needs the CSS selector"},
		{kind: "hover", a: agents.SandboxActionArgs{Ref: 1, Button: "left"}, want: "go with click"},
		{kind: "navigate", a: agents.SandboxActionArgs{URL: "https://example.com", SandboxBrowserForm: api.SandboxBrowserForm{Selector: "a"}},
			want: "selector goes with"},
	} {
		got := agents.ValidateSandboxAction(tc.kind, tc.a, api.SandboxNetworkWeb, 30)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("ValidateSandboxAction(%s, %+v) = %q, want %q", tc.kind, tc.a, got, tc.want)
		}
	}
}
