// adr: 20261226014200 §1 — what a request rule may say, and that a path
// matches only when servers cannot read it in another way.
package api

import (
	"net/url"
	"strings"
	"testing"
)

func TestValidateSandboxRequestRules(t *testing.T) {
	ok := func() SandboxRequestRule {
		return SandboxRequestRule{Hosts: []string{"api.example.com"}, Action: SandboxRequestAllow}
	}
	for name, tc := range map[string]struct {
		mutate func(*SandboxRequestRule)
		want   string
	}{
		"plain": {func(*SandboxRequestRule) {}, ""},
		"everything": {func(r *SandboxRequestRule) {
			r.Methods = []string{"GET", "PROPFIND"}
			r.Path = "/repos/*/issues/**"
			r.SetHeaders = map[string]string{"X-Agent": "ci"}
		}, ""},
		"root":                     {func(r *SandboxRequestRule) { r.Path = "/" }, ""},
		"no hosts":                 {func(r *SandboxRequestRule) { r.Hosts = nil }, ".hosts"},
		"address":                  {func(r *SandboxRequestRule) { r.Hosts = []string{"10.0.0.1"} }, ".hosts"},
		"bare star":                {func(r *SandboxRequestRule) { r.Hosts = []string{"*"} }, ".hosts"},
		"lower-case method":        {func(r *SandboxRequestRule) { r.Methods = []string{"get"} }, ".methods"},
		"CONNECT":                  {func(r *SandboxRequestRule) { r.Methods = []string{"CONNECT"} }, ".methods"},
		"relative path":            {func(r *SandboxRequestRule) { r.Path = "repos" }, ".path"},
		"dot segment":              {func(r *SandboxRequestRule) { r.Path = "/a/../b" }, ".path"},
		"encoded path":             {func(r *SandboxRequestRule) { r.Path = "/a%2fb" }, ".path"},
		"query":                    {func(r *SandboxRequestRule) { r.Path = "/a?b=1" }, ".path"},
		"star inside a part":       {func(r *SandboxRequestRule) { r.Path = "/a*/b" }, ".path"},
		"double star not last":     {func(r *SandboxRequestRule) { r.Path = "/**/b" }, ".path"},
		"no action":                {func(r *SandboxRequestRule) { r.Action = "" }, ".action"},
		"forward without endpoint": {func(r *SandboxRequestRule) { r.Action = "forward" }, ".forward"},
		"block with headers":       {func(r *SandboxRequestRule) { r.Action = "block"; r.SetHeaders = map[string]string{"X-A": "1"} }, ".set_headers"},
		"Host header":              {func(r *SandboxRequestRule) { r.SetHeaders = map[string]string{"host": "x"} }, ".set_headers"},
		"override header":          {func(r *SandboxRequestRule) { r.SetHeaders = map[string]string{"x-http-method-override": "DELETE"} }, ".set_headers"},
		"header twice":             {func(r *SandboxRequestRule) { r.SetHeaders = map[string]string{"X-A": "1", "x-a": "2"} }, ".set_headers"},
		"header with CRLF":         {func(r *SandboxRequestRule) { r.SetHeaders = map[string]string{"X-A": "1\r\nX-B: 2"} }, ".set_headers"},
	} {
		r := ok()
		tc.mutate(&r)
		prob := ValidateSandboxRequestRules([]SandboxRequestRule{r}, 5)
		if (prob == nil) != (tc.want == "") || (prob != nil && !strings.Contains(prob.Detail, "network.request_rules[0]"+tc.want)) {
			t.Errorf("%s: %v, want %q", name, prob, tc.want)
		}
	}
	if prob := ValidateSandboxRequestRules([]SandboxRequestRule{ok(), ok()}, 1); prob == nil || !strings.Contains(prob.Detail, "at most 1") {
		t.Errorf("over the plan's count: %v", prob)
	}
	big := ok()
	big.SetHeaders = map[string]string{"X-A": strings.Repeat("a", SandboxRequestRuleHeaderValueMaxBytes)}
	many := make([]SandboxRequestRule, SandboxRequestRulesMaxBytes/SandboxRequestRuleHeaderValueMaxBytes+1)
	for i := range many {
		many[i] = big
	}
	if prob := ValidateSandboxRequestRules(many, len(many)); prob == nil || !strings.Contains(prob.Detail, "bytes together") {
		t.Errorf("over the byte limit: %v", prob)
	}
}

func TestSandboxRequestPath(t *testing.T) {
	for raw, want := range map[string]string{
		"/":             "/",
		"":              "/",
		"/a/b":          "/a/b",
		"/a/b/":         "/a/b",
		"/%61dmin":      "/admin",
		"/a%20b":        "/a b",
		"/a..b":         "/a..b",
		"/a//b":         "!",
		"//a":           "!",
		"/a/./b":        "!",
		"/a/../b":       "!",
		"/a/..":         "!",
		"/a/%2e%2e/b":   "!",
		"/a%2Fb":        "!",
		"/a%252fb":      "!",
		"/a%25252fb":    "!",
		"/a%5cb":        "!",
		`/a\b`:          "!",
		"/admin;x=1/b":  "!",
		"/admin%3bx":    "!",
		"/admin%00.txt": "!",
	} {
		u := &url.URL{Path: raw, RawPath: raw}
		if p, err := url.PathUnescape(raw); err == nil {
			u.Path = p
		}
		got, err := SandboxRequestPath(u)
		if err != nil {
			got = "!"
		}
		if got != want {
			t.Errorf("%q = %q, want %q", raw, got, want)
		}
	}
}

func TestSandboxRequestRuleMatchesPath(t *testing.T) {
	for _, tc := range []struct {
		rule, path string
		want       bool
	}{
		{"", "/x", true}, {"/**", "/", true}, {"/", "/", true}, {"/", "/x", false},
		{"/a", "/a", true}, {"/a/", "/a", true}, {"/a", "/A", false}, {"/a", "/a/b", false}, {"/a", "/ab", false},
		{"/a/*", "/a/b", true}, {"/a/*", "/a", false}, {"/a/*", "/a/b/c", false}, {"/a/*/c", "/a/b/c", true},
		{"/a/**", "/a", true}, {"/a/**", "/a/b/c", true}, {"/a/**", "/ab", false},
	} {
		if got := (SandboxRequestRule{Path: tc.rule}).MatchesPath(tc.path); got != tc.want {
			t.Errorf("rule %q on %q = %v", tc.rule, tc.path, got)
		}
	}
}
