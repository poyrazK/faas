package api_test

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestValidateSandboxBrowserForm(t *testing.T) {
	yes, no := true, false
	long := strings.Repeat("a", api.SandboxBrowserSelectorMaxChars+1)
	cases := []struct {
		name    string
		kind    string
		ref     int
		button  string
		waitFor string
		form    api.SandboxBrowserForm
		refusal string
	}{
		{"click by ref", "click", 3, "", "", api.SandboxBrowserForm{}, ""},
		{"click by selector", "click", 0, "", "", api.SandboxBrowserForm{Selector: "#buy"}, ""},
		{"double right click", "click", 3, "right", "", api.SandboxBrowserForm{ClickCount: 2}, ""},
		{"click with neither", "click", 0, "", "", api.SandboxBrowserForm{}, "needs the ref"},
		{"click with both", "click", 3, "", "", api.SandboxBrowserForm{Selector: "#buy"}, "not both"},
		{"bad button", "click", 3, "back", "", api.SandboxBrowserForm{}, "button must be"},
		{"too many clicks", "click", 3, "", "", api.SandboxBrowserForm{ClickCount: 4}, "click_count must be"},
		{"button on hover", "hover", 3, "left", "", api.SandboxBrowserForm{}, "go with click"},
		{"click count on type", "type", 3, "", "", api.SandboxBrowserForm{ClickCount: 2}, "go with click"},
		{"long selector", "hover", 0, "", "", api.SandboxBrowserForm{Selector: long}, "CSS selector of 1 to"},
		{"selector with a newline", "hover", 0, "", "", api.SandboxBrowserForm{Selector: "a\nb"}, "printable"},
		{"selector on navigate", "navigate", 0, "", "", api.SandboxBrowserForm{Selector: "a"}, "selector goes with"},
		{"select by selector", "select", 0, "", "", api.SandboxBrowserForm{Selector: "select[name=size]"}, ""},
		{"upload by selector", "upload", 0, "", "", api.SandboxBrowserForm{Selector: "input[type=file]"}, ""},
		{"drag ref to ref", "drag", 2, "", "", api.SandboxBrowserForm{ToRef: 5}, ""},
		{"drag selector to selector", "drag", 0, "", "", api.SandboxBrowserForm{Selector: ".card", ToSelector: ".done"}, ""},
		{"drag without target", "drag", 2, "", "", api.SandboxBrowserForm{}, "needs its target"},
		{"drag with both targets", "drag", 2, "", "", api.SandboxBrowserForm{ToRef: 5, ToSelector: ".done"}, "not both"},
		{"drag target out of range", "drag", 2, "", "", api.SandboxBrowserForm{ToRef: 10_001}, "out of range"},
		{"drag bad target selector", "drag", 2, "", "", api.SandboxBrowserForm{ToSelector: long}, "to_selector is a CSS selector"},
		{"to_ref on click", "click", 2, "", "", api.SandboxBrowserForm{ToRef: 5}, "go with drag"},
		{"check on", "check", 4, "", "", api.SandboxBrowserForm{Checked: &yes}, ""},
		{"check off by selector", "check", 0, "", "", api.SandboxBrowserForm{Selector: "#terms", Checked: &no}, ""},
		{"check without state", "check", 4, "", "", api.SandboxBrowserForm{}, "check needs checked"},
		{"checked on click", "click", 4, "", "", api.SandboxBrowserForm{Checked: &yes}, "goes with check"},
		{"wait for selector", "wait", 0, "", "selector", api.SandboxBrowserForm{Selector: ".results li"}, ""},
		{"wait for selector without one", "wait", 0, "", "selector", api.SandboxBrowserForm{}, "needs the CSS selector"},
		{"selector on another wait", "wait", 0, "", "text", api.SandboxBrowserForm{Selector: "a"}, "selector goes with"},
		{"wait for network idle", "wait", 0, "", "network_idle", api.SandboxBrowserForm{}, ""},
		{"plain snapshot", "snapshot", 0, "", "", api.SandboxBrowserForm{}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := api.ValidateSandboxBrowserForm(c.kind, c.ref, c.button, c.waitFor, c.form)
			if c.refusal == "" && got != "" || c.refusal != "" && !strings.Contains(got, c.refusal) {
				t.Fatalf("refusal = %q, want %q", got, c.refusal)
			}
		})
	}
}

func TestUsesSandboxBrowserFormActions(t *testing.T) {
	yes := true
	cases := []struct {
		name    string
		kind    string
		button  string
		waitFor string
		form    api.SandboxBrowserForm
		want    bool
	}{
		{"plain click", "click", "", "", api.SandboxBrowserForm{}, false},
		{"plain wait", "wait", "", "load", api.SandboxBrowserForm{}, false},
		{"right click", "click", "right", "", api.SandboxBrowserForm{}, true},
		{"double click", "click", "", "", api.SandboxBrowserForm{ClickCount: 2}, true},
		{"selector", "hover", "", "", api.SandboxBrowserForm{Selector: "a"}, true},
		{"drag", "drag", "", "", api.SandboxBrowserForm{}, true},
		{"check", "check", "", "", api.SandboxBrowserForm{Checked: &yes}, true},
		{"network idle", "wait", "", "network_idle", api.SandboxBrowserForm{}, true},
		{"selector wait", "wait", "", "selector", api.SandboxBrowserForm{}, true},
	}
	for _, c := range cases {
		if got := api.UsesSandboxBrowserFormActions(c.kind, c.button, c.waitFor, c.form); got != c.want {
			t.Errorf("%s: uses = %v, want %v", c.name, got, c.want)
		}
	}
}
