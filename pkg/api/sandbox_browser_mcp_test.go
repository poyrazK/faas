// adr: 20261202083459 §4
package api

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCanonicalSandboxBrowserMCPArguments(t *testing.T) {
	for _, tc := range []struct{ in, want, err string }{
		{"", "{}", ""},
		{"null", "{}", ""},
		{`{ "target": "e1",  "element":"Go" }`, `{"element":"Go","target":"e1"}`, ""},
		{`{"time": 1.50}`, `{"time":1.50}`, ""},
		{`[1]`, "", "JSON object"},
		{`"x"`, "", "JSON object"},
		{`{"a":1} {"b":2}`, "", "JSON object"},
	} {
		got, err := CanonicalSandboxBrowserMCPArguments(json.RawMessage(tc.in))
		if tc.err != "" {
			if err == nil || !strings.Contains(err.Error(), tc.err) {
				t.Errorf("%q: %q %v, want an error naming %q", tc.in, got, err, tc.err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Errorf("%q = %q %v, want %q", tc.in, got, err, tc.want)
		}
	}
}

func TestValidateSandboxBrowserMCPCall(t *testing.T) {
	long := strings.Repeat("a", SandboxBrowserTypeMaxChars+1)
	for _, tc := range []struct {
		tool, args, network, want string
	}{
		{"browser_navigate", `{"url":"https://example.com/"}`, SandboxNetworkWeb, ""},
		{"browser_navigate", `{"url":"http://localhost:3000/"}`, SandboxNetworkNone, ""},
		{"browser_snapshot", "", SandboxNetworkWeb, ""},
		{"browser_click", `{"target":"e3","doubleClick":true,"modifiers":["Shift"]}`, SandboxNetworkWeb, ""},
		{"browser_type", `{"target":"e3","text":"hi","submit":true}`, SandboxNetworkWeb, ""},
		{"browser_tabs", `{"action":"list"}`, SandboxNetworkWeb, ""},
		{"browser_file_upload", `{"paths":["/workspace/a.pdf"]}`, SandboxNetworkWeb, ""},
		{"browser_file_upload", `{}`, SandboxNetworkWeb, ""},
		{"browser_drag", `{"startTarget":"e3","endTarget":"e9","startElement":"card","endElement":"done column"}`, SandboxNetworkWeb, ""},
		{"browser_take_screenshot", `{}`, SandboxNetworkWeb, ""},
		{"browser_evaluate", `{}`, SandboxNetworkWeb, "tool must be one of"},
		{"browser_run_code_unsafe", `{}`, SandboxNetworkWeb, "tool must be one of"},
		{"browser_take_screenshot", `{"filename":"x.png"}`, SandboxNetworkWeb, "takes only fullPage"},
		{"browser_take_screenshot", `{"fullPage":true}`, SandboxNetworkWeb, ""},
		{"browser_take_screenshot", `{"fullPage":"yes"}`, SandboxNetworkWeb, "fullPage must be"},
		{"browser_snapshot", `{"filename":"x.md"}`, SandboxNetworkWeb, "takes only"},
		{"browser_navigate", `{}`, SandboxNetworkWeb, "url must be"},
		{"browser_navigate", `{"url":1}`, SandboxNetworkWeb, "url must be a string"},
		{"browser_navigate", `{"url":"file:///etc/passwd"}`, SandboxNetworkWeb, "url must be"},
		{"browser_navigate", `{"url":"https://example.com/"}`, SandboxNetworkRegistries, "localhost"},
		{"browser_tabs", `{"action":"new","url":"http://127.0.0.1:9222/json"}`, SandboxNetworkWeb, "url must be"},
		{"browser_type", `{"target":"e1"}`, SandboxNetworkWeb, "browser_type needs text"},
		{"browser_type", `{"target":"e1","text":"` + long + `"}`, SandboxNetworkWeb, "browser_type needs text"},
		{"browser_select_option", `{"target":"e1","values":[]}`, SandboxNetworkWeb, "takes 1-"},
		{"browser_select_option", `{"target":"e1","values":"a"}`, SandboxNetworkWeb, "array of strings"},
		{"browser_file_upload", `{"paths":["/workspace/../etc/passwd"]}`, SandboxNetworkWeb, "/workspace"},
		{"browser_drag", `{"startTarget":"e3"}`, SandboxNetworkWeb, "needs endTarget"},
		{"browser_drag", `{"startTarget":1,"endTarget":"e9"}`, SandboxNetworkWeb, "startTarget must be a string"},
		{"browser_drag", `{"startTarget":"e3","endTarget":"e9","modifiers":["Shift"]}`, SandboxNetworkWeb, "takes only"},
		{"browser_click", `[]`, SandboxNetworkWeb, "JSON object"},
		{"browser_click", `{"target":"` + strings.Repeat("x", SandboxBrowserMCPArgumentsMaxBytes) + `"}`, SandboxNetworkWeb, "larger than"},
	} {
		got := ValidateSandboxBrowserMCPCall(tc.tool, tc.args, tc.network)
		if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
			t.Errorf("%s %s (%s) = %q, want %q", tc.tool, tc.args, tc.network, got, tc.want)
		}
	}
	for tool := range SandboxBrowserMCPTools {
		if strings.Contains(tool, "evaluate") || strings.Contains(tool, "run_code") || strings.Contains(tool, "install") {
			t.Errorf("%s runs code and must not be an mcp action's tool", tool)
		}
	}
}
