package api

import (
	"strings"
	"testing"
)

func TestValidateSandboxBrowserRequestRules(t *testing.T) {
	const ph = "gregale_ph_abcdefghijklmnopqrstuvwxyz234567"
	rule := func(f func(*SandboxBrowserRequestRule)) SandboxBrowserRequestRules {
		r := SandboxBrowserRequestRule{ID: "r1", URL: "*://api.example.com/**", Action: SandboxBrowserRequestRuleBlock}
		f(&r)
		return SandboxBrowserRequestRules{RequestRules: []SandboxBrowserRequestRule{r}}
	}
	many := SandboxBrowserRequestRules{BlockResourceTypes: []string{"image"}}
	for i := range SandboxBrowserRequestRulesMax {
		many.RequestRules = append(many.RequestRules, SandboxBrowserRequestRule{
			ID: "r" + strings.Repeat("x", i%60) + string(rune('a'+i/60)), URL: "*", Action: SandboxBrowserRequestRuleBlock})
	}
	for _, tc := range []struct {
		name string
		in   SandboxBrowserRequestRules
		code string // "" valid
		want string
	}{
		{name: "empty", in: SandboxBrowserRequestRules{}},
		{name: "preset only", in: SandboxBrowserRequestRules{BlockResourceTypes: []string{"image", "media", "font"}}},
		{name: "bad preset type", in: SandboxBrowserRequestRules{BlockResourceTypes: []string{"images"}}, code: "invalid_request", want: "block_resource_types"},
		{name: "block", in: rule(func(*SandboxBrowserRequestRule) {})},
		{name: "types without url", in: rule(func(r *SandboxBrowserRequestRule) { r.URL = ""; r.ResourceTypes = []string{"font"} })},
		{name: "no url or types", in: rule(func(r *SandboxBrowserRequestRule) { r.URL = "" }), code: "invalid_request", want: "url is required"},
		{name: "bad id", in: rule(func(r *SandboxBrowserRequestRule) { r.ID = "Has Space" }), code: "invalid_request", want: ".id"},
		{name: "preset id reserved", in: rule(func(r *SandboxBrowserRequestRule) { r.ID = "preset" }), code: "invalid_request", want: ".id"},
		{name: "lower method", in: rule(func(r *SandboxBrowserRequestRule) { r.Methods = []string{"get"} }), code: "invalid_request", want: "methods"},
		{name: "block with body", in: rule(func(r *SandboxBrowserRequestRule) { r.Body = "x" }), code: "invalid_request", want: "action block"},
		{name: "unknown action", in: rule(func(r *SandboxBrowserRequestRule) { r.Action = "drop" }), code: "invalid_request", want: "action is one of"},
		{name: "modify header", in: rule(func(r *SandboxBrowserRequestRule) {
			r.Action = SandboxBrowserRequestRuleModify
			r.SetHeaders = map[string]string{"X-Tenant": "acme"}
		})},
		{name: "modify nothing", in: rule(func(r *SandboxBrowserRequestRule) { r.Action = SandboxBrowserRequestRuleModify }), code: "invalid_request", want: "needs"},
		{name: "modify host", in: rule(func(r *SandboxBrowserRequestRule) {
			r.Action = SandboxBrowserRequestRuleModify
			r.SetHeaders = map[string]string{"host": "evil.example"}
		}), code: "invalid_request", want: "can't set Host"},
		{name: "remove content-length", in: rule(func(r *SandboxBrowserRequestRule) {
			r.Action = SandboxBrowserRequestRuleModify
			r.RemoveHeaders = []string{"Content-Length"}
		}), code: "invalid_request", want: "remove_headers"},
		{name: "literal secret", in: rule(func(r *SandboxBrowserRequestRule) {
			r.Action = SandboxBrowserRequestRuleModify
			r.SetHeaders = map[string]string{"Authorization": "Bearer sk-live-123"}
		}), code: CodeSandboxBrowserRequestRuleSecret, want: "placeholder"},
		{name: "secret word header", in: rule(func(r *SandboxBrowserRequestRule) {
			r.Action = SandboxBrowserRequestRuleModify
			r.SetHeaders = map[string]string{"X-Bypass-Token": "abc"}
		}), code: CodeSandboxBrowserRequestRuleSecret},
		{name: "placeholder secret", in: rule(func(r *SandboxBrowserRequestRule) {
			r.Action = SandboxBrowserRequestRuleModify
			r.SetHeaders = map[string]string{"Authorization": "Bearer " + ph}
		})},
		{name: "header newline", in: rule(func(r *SandboxBrowserRequestRule) {
			r.Action = SandboxBrowserRequestRuleModify
			r.SetHeaders = map[string]string{"X-A": "a\r\nX-B: b"}
		}), code: "invalid_request", want: "line breaks"},
		{name: "redirect", in: rule(func(r *SandboxBrowserRequestRule) {
			r.Action = SandboxBrowserRequestRuleModify
			r.RedirectURL = "https://staging.example.com/api"
		})},
		{name: "redirect file", in: rule(func(r *SandboxBrowserRequestRule) {
			r.Action = SandboxBrowserRequestRuleModify
			r.RedirectURL = "file:///etc/passwd"
		}), code: "invalid_request", want: "redirect_url"},
		{name: "mock json", in: rule(func(r *SandboxBrowserRequestRule) {
			r.Action = SandboxBrowserRequestRuleMock
			r.Status = 200
			r.Headers = map[string]string{"Content-Type": "application/json", "Set-Cookie": "a=b"}
			r.Body = `{"ok":true}`
		})},
		{name: "mock empty", in: rule(func(r *SandboxBrowserRequestRule) { r.Action = SandboxBrowserRequestRuleMock })},
		{name: "mock status", in: rule(func(r *SandboxBrowserRequestRule) { r.Action = SandboxBrowserRequestRuleMock; r.Status = 700 }), code: "invalid_request", want: "status"},
		{name: "mock two bodies", in: rule(func(r *SandboxBrowserRequestRule) {
			r.Action = SandboxBrowserRequestRuleMock
			r.Body = "a"
			r.BodyPath = "/workspace/a.json"
		}), code: "invalid_request", want: "exclusive"},
		{name: "mock bad base64", in: rule(func(r *SandboxBrowserRequestRule) { r.Action = SandboxBrowserRequestRuleMock; r.BodyBase64 = "!!" }), code: "invalid_request", want: "base64"},
		{name: "mock big body", in: rule(func(r *SandboxBrowserRequestRule) {
			r.Action = SandboxBrowserRequestRuleMock
			r.Body = strings.Repeat("a", SandboxBrowserRequestRuleMockBodyMaxBytes+1)
		}), code: "invalid_request", want: "body_path"},
		{name: "mock path outside workspace", in: rule(func(r *SandboxBrowserRequestRule) {
			r.Action = SandboxBrowserRequestRuleMock
			r.BodyPath = "/etc/shadow"
		}), code: "invalid_request", want: "/workspace"},
		{name: "mock with set_headers", in: rule(func(r *SandboxBrowserRequestRule) {
			r.Action = SandboxBrowserRequestRuleMock
			r.SetHeaders = map[string]string{"X-A": "b"}
		}), code: "invalid_request", want: "action mock"},
		{name: "duplicate id", in: SandboxBrowserRequestRules{RequestRules: []SandboxBrowserRequestRule{
			{ID: "a", URL: "*", Action: "block"}, {ID: "a", URL: "*", Action: "block"}}}, code: "invalid_request", want: "twice"},
		{name: "too many with preset", in: many, code: "invalid_request", want: "at most"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ValidateSandboxBrowserRequestRules(tc.in)
			if tc.code == "" {
				if p != nil {
					t.Fatalf("got %+v, want valid", p)
				}
				return
			}
			if p == nil || p.Code != tc.code || !strings.Contains(p.Detail, tc.want) {
				t.Fatalf("got %+v, want code %s containing %q", p, tc.code, tc.want)
			}
		})
	}
}

func TestSandboxBrowserRequestRulesEffective(t *testing.T) {
	r := SandboxBrowserRequestRules{
		RequestRules:       []SandboxBrowserRequestRule{{ID: "a", URL: "*", Action: "block"}},
		BlockResourceTypes: []string{"image", "font"},
	}
	got := r.Effective()
	if len(got) != 2 || got[0].ID != "a" || got[1].ID != SandboxBrowserRequestRulePresetID ||
		got[1].Action != SandboxBrowserRequestRuleBlock || len(got[1].ResourceTypes) != 2 {
		t.Fatalf("Effective = %+v", got)
	}
	if (SandboxBrowserRequestRules{}).Effective() != nil && len((SandboxBrowserRequestRules{}).Effective()) != 0 {
		t.Fatal("empty rules have an effective rule")
	}
}

// adr: 20261214102716 §2 — a secret header is one placeholder, after at
// most a scheme word or a cookie name; nothing literal rides beside it.
func TestSandboxBrowserSecretHeaderTakesOnlyAPlaceholder(t *testing.T) {
	const ph = "gregale_ph_abcdefghijklmnopqrstuvwxyz234567"
	set := func(name, value string) SandboxBrowserRequestRules {
		return SandboxBrowserRequestRules{RequestRules: []SandboxBrowserRequestRule{{ID: "h", URL: "**",
			Action: SandboxBrowserRequestRuleModify, SetHeaders: map[string]string{name: value}}}}
	}
	for _, v := range []string{ph, "Bearer " + ph, "Basic " + ph} {
		if p := ValidateSandboxBrowserRequestRules(set("Authorization", v)); p != nil {
			t.Errorf("%q refused: %s", v, p.Detail)
		}
	}
	if p := ValidateSandboxBrowserRequestRules(set("Cookie", "sid="+ph)); p != nil {
		t.Errorf("a cookie refused: %s", p.Detail)
	}
	for _, v := range []string{"Bearer sk-live-REAL " + ph, ph + " sk-live-REAL", "Bearer sk-live-REAL", "x" + ph} {
		if p := ValidateSandboxBrowserRequestRules(set("Authorization", v)); p == nil || p.Code != CodeSandboxBrowserRequestRuleSecret {
			t.Errorf("%q = %v, want a secret refusal", v, p)
		}
	}
}

// adr: 20261214102716 §3 — the preset rule in an action is the one Effective
// builds: last, block, resource_types only.
func TestSandboxBrowserRequestRulesActionPresetIsStrict(t *testing.T) {
	ok := SandboxBrowserRequestRules{RequestRules: []SandboxBrowserRequestRule{{ID: "a", URL: "**/ads/**", Action: SandboxBrowserRequestRuleBlock}},
		BlockResourceTypes: []string{"image"}}
	if p := ValidateSandboxBrowserRequestRulesAction(&SandboxBrowserRequestRulesAction{Revision: 1, Rules: ok.Effective()}); p != "" {
		t.Fatalf("effective list refused: %s", p)
	}
	if p := ValidateSandboxBrowserRequestRulesAction(&SandboxBrowserRequestRulesAction{Revision: 1, Rules: ok.Effective(), Resync: true}); p != "" {
		t.Fatalf("resync refused: %s", p)
	}
	preset := SandboxBrowserRequestRulePresetID
	for name, rules := range map[string][]SandboxBrowserRequestRule{
		"no types":    {{ID: preset, Action: SandboxBrowserRequestRuleBlock}},
		"a mock":      {{ID: preset, Action: SandboxBrowserRequestRuleMock, ResourceTypes: []string{"image"}}},
		"a url":       {{ID: preset, Action: SandboxBrowserRequestRuleBlock, URL: "**", ResourceTypes: []string{"image"}}},
		"a header":    {{ID: preset, Action: SandboxBrowserRequestRuleModify, ResourceTypes: []string{"image"}, SetHeaders: map[string]string{"Authorization": "x"}}},
		"not last":    {{ID: preset, Action: SandboxBrowserRequestRuleBlock, ResourceTypes: []string{"image"}}, {ID: "a", URL: "**", Action: SandboxBrowserRequestRuleBlock}},
		"two presets": {{ID: preset, Action: SandboxBrowserRequestRuleBlock, ResourceTypes: []string{"image"}}, {ID: preset, Action: SandboxBrowserRequestRuleBlock, ResourceTypes: []string{"font"}}},
	} {
		if p := ValidateSandboxBrowserRequestRulesAction(&SandboxBrowserRequestRulesAction{Revision: 1, Rules: rules}); p == "" {
			t.Errorf("%s was taken", name)
		}
	}
}
