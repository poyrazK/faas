// adr: 20261211201414 §1–§5 — form and page actions reach gregale-browser act
// as validated flags: a selector base64 in place of --ref, a click's button
// and count, a drag's target and a check's state; the selector and
// network_idle waits. A field on a kind that does not take it, a target
// that is both a ref and a selector, and a check with no state are refused.

package vmmdgrpc_test

import (
	"encoding/base64"
	"slices"
	"strings"
	"testing"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
)

func formAction(kind string, set func(a *vmmdpb.RunSandboxAction)) *vmmdpb.RunSandboxAction {
	a := &vmmdpb.RunSandboxAction{ActionId: desktopActionID, Kind: kind, TimeoutMs: 30_000, MaxOutputBytes: 4096, MaxChars: 4000}
	set(a)
	return a
}

func TestFormActionCommands(t *testing.T) {
	web := fcvm.SandboxWakeRequest{Plan: api.PlanPro, Network: api.SandboxNetworkWeb, Browser: true}
	head := func(kind string) []string {
		return []string{"gregale-browser", "act", kind, "--max-chars", "4000", "--timeout", "30"}
	}
	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }
	yes, no := true, false
	for _, tc := range []struct {
		name string
		a    *vmmdpb.RunSandboxAction
		want []string
	}{
		{"a plain click", formAction("click", func(a *vmmdpb.RunSandboxAction) { a.Ref = 2 }), append(head("click"), "--ref", "2")},
		{"a double right click", formAction("click", func(a *vmmdpb.RunSandboxAction) { a.Ref, a.Button, a.ClickCount = 2, "right", 2 }),
			append(head("click"), "--ref", "2", "--button", "right", "--clicks", "2")},
		{"a left click names no button", formAction("click", func(a *vmmdpb.RunSandboxAction) { a.Ref, a.Button, a.ClickCount = 2, "left", 1 }),
			append(head("click"), "--ref", "2")},
		{"a click by selector", formAction("click", func(a *vmmdpb.RunSandboxAction) { a.Selector = "#buy -- now" }),
			append(head("click"), "--selector-b64", b64("#buy -- now"))},
		{"a hover by selector", formAction("hover", func(a *vmmdpb.RunSandboxAction) { a.Selector = "nav li" }),
			append(head("hover"), "--selector-b64", b64("nav li"))},
		{"type by selector", formAction("type", func(a *vmmdpb.RunSandboxAction) { a.Selector, a.Text = "input[name=q]", "shoes" }),
			append(head("type"), "--selector-b64", b64("input[name=q]"), "--", "shoes")},
		{"a drag ref to ref", formAction("drag", func(a *vmmdpb.RunSandboxAction) { a.Ref, a.ToRef = 1, 4 }),
			append(head("drag"), "--ref", "1", "--to-ref", "4")},
		{"a drag selector to selector", formAction("drag", func(a *vmmdpb.RunSandboxAction) { a.Selector, a.ToSelector = ".card", "#done" }),
			append(head("drag"), "--selector-b64", b64(".card"), "--to-selector-b64", b64("#done"))},
		{"a check", formAction("check", func(a *vmmdpb.RunSandboxAction) { a.Ref, a.Checked = 3, &yes }),
			append(head("check"), "--ref", "3", "--checked", "true")},
		{"an uncheck", formAction("check", func(a *vmmdpb.RunSandboxAction) { a.Selector, a.Checked = "#news", &no }),
			append(head("check"), "--selector-b64", b64("#news"), "--checked", "false")},
		{"a selector wait", formAction("wait", func(a *vmmdpb.RunSandboxAction) { a.WaitFor, a.Selector = "selector", ".results li" }),
			append(head("wait"), "--for", "selector", "--selector-b64", b64(".results li"))},
		{"a network idle wait", formAction("wait", func(a *vmmdpb.RunSandboxAction) { a.WaitFor = "network_idle" }),
			append(head("wait"), "--for", "network_idle")},
	} {
		argv, problem := vmmdgrpc.SessionActionCommand(tc.a, web)
		if problem != "" || !slices.Equal(argv, tc.want) {
			t.Errorf("%s = %q %q, want %q", tc.name, argv, problem, tc.want)
		}
	}
	for _, tc := range []struct {
		name string
		a    *vmmdpb.RunSandboxAction
		want string
	}{
		{"ref and selector", formAction("click", func(a *vmmdpb.RunSandboxAction) { a.Ref, a.Selector = 2, "#buy" }), "not both"},
		{"no target", formAction("hover", func(*vmmdpb.RunSandboxAction) {}), "needs the ref"},
		{"a button on hover", formAction("hover", func(a *vmmdpb.RunSandboxAction) { a.Ref, a.Button = 2, "right" }), "go with click"},
		{"a bad button", formAction("click", func(a *vmmdpb.RunSandboxAction) { a.Ref, a.Button = 2, "back" }), "button must be"},
		{"four clicks", formAction("click", func(a *vmmdpb.RunSandboxAction) { a.Ref, a.ClickCount = 2, 4 }), "click_count must be"},
		{"a drag with no target", formAction("drag", func(a *vmmdpb.RunSandboxAction) { a.Ref = 1 }), "needs its target"},
		{"a check with no state", formAction("check", func(a *vmmdpb.RunSandboxAction) { a.Ref = 1 }), "check needs checked"},
		{"a selector on navigate", formAction("navigate", func(a *vmmdpb.RunSandboxAction) { a.Url, a.Selector = "https://example.com", "a" }),
			"selector goes with"},
		{"a selector wait with none", formAction("wait", func(a *vmmdpb.RunSandboxAction) { a.WaitFor = "selector" }), "needs the CSS selector"},
		{"a selector with a newline", formAction("click", func(a *vmmdpb.RunSandboxAction) { a.Selector = "a\nb" }), "printable"},
	} {
		if argv, problem := vmmdgrpc.SessionActionCommand(tc.a, web); !strings.Contains(problem, tc.want) || problem == "" {
			t.Errorf("%s = %q %q, want %q", tc.name, argv, problem, tc.want)
		}
	}
}
