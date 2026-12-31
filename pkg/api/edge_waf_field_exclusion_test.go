package api

import (
	"slices"
	"strings"
	"testing"
)

// adr: 831 — amendment 30: an exclusion names one field, in the form
// detections report it; whole bodies, names and payload-like keys are not
// fields.
func TestEdgeWAFExclusionField(t *testing.T) {
	for in, want := range map[string]string{
		"ARGS:json.body":                  "ARGS:json.body",
		"ARGS_GET:q":                      "ARGS:q",
		"ARGS:json.items.12.note":         "ARGS:json.items.*.note",
		"ARGS:json.items.*.note":          "ARGS:json.items.*.note",
		"ARGS:7":                          "ARGS:7",
		"REQUEST_HEADERS:X-Api-Version":   "REQUEST_HEADERS:x-api-version",
		"REQUEST_COOKIES:prefs":           "REQUEST_COOKIES:prefs",
		"ARGS":                            "",
		"ARGS:":                           "",
		"ARGS_NAMES":                      "",
		"REQUEST_BODY":                    "",
		"REQUEST_URI":                     "",
		"ARGS:a b":                        "",
		"ARGS:a*":                         "",
		"ARGS:$(id)":                      "",
		"ARGS:" + strings.Repeat("a", 65): "",
	} {
		if got, ok := EdgeWAFExclusionField(in); got != want || ok != (want != "") {
			t.Errorf("EdgeWAFExclusionField(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
}

// adr: 831 — amendment 30: an exclusion with a path covers that path only,
// and no spelling of it that an app or proxy may route elsewhere.
func TestEdgeWAFFieldExclusionsForPath(t *testing.T) {
	onPath := func(path string) []EdgeWAFFieldExclusion {
		return []EdgeWAFFieldExclusion{{RuleID: 932230, Field: "ARGS:json.body", Path: path}}
	}
	for _, tc := range []struct {
		path, uri string
		want      bool
	}{
		{"", "/anything?x=1", true},
		{"", "/a%2fb", true},
		{"/api/posts", "/api/posts?draft=1", true},
		{"/api/posts", "/api/posts/", true},
		{"/caf\u00e9", "/caf%C3%A9", true},
		{"/orders/{id}/note", "/orders/17/note", true},
		{"/orders/{id}/note", "/orders/search/note", false},
		{"/orders/17", "/orders/18", false},
		{"/api/posts", "/api/posts/1", false},
		{"/api/posts", "/API/posts", false},
		{"/api/posts", "/admin/../api/posts", false},
		{"/api/posts", "/api//posts", false},
		{"/api/posts", "/api/%2e/posts", false},
		{"/api/posts", "/api%2fposts", false},
		{"/api/posts", `/api\posts`, false},
		{"/api/posts", "/api/posts;x=1", false},
		{"/api/posts", "/api/posts%00", false},
		{"/api/posts", "/api/posts%", false},
	} {
		if got := len(EdgeWAFFieldExclusionsFor(onPath(tc.path), tc.uri)) == 1; got != tc.want {
			t.Errorf("exclusion on %q covers %q = %v, want %v", tc.path, tc.uri, got, tc.want)
		}
	}
}

// adr: 831 — amendment 30: exclude_fields are validated, normalized, sorted
// and deduplicated.
func TestEdgeRuleWAFActionExcludeFields(t *testing.T) {
	a := EdgeRuleWAFAction{ExcludeFields: []EdgeWAFFieldExclusion{
		{RuleID: 942100, Field: "ARGS_POST:json.items.3.sql", Path: "/q/"},
		{RuleID: 932230, Field: "ARGS:json.body"},
		{RuleID: 942100, Field: "ARGS:json.items.*.sql", Path: "/q"},
	}}
	if p := a.Validate(); p != nil {
		t.Fatal(p.Detail)
	}
	want := []EdgeWAFFieldExclusion{{RuleID: 932230, Field: "ARGS:json.body"}, {RuleID: 942100, Field: "ARGS:json.items.*.sql", Path: "/q"}}
	if !slices.Equal(a.ExcludeFields, want) {
		t.Fatalf("exclude_fields = %+v, want %+v", a.ExcludeFields, want)
	}
	for name, xs := range map[string][]EdgeWAFFieldExclusion{
		"not a CRS rule": {{RuleID: 12, Field: "ARGS:q"}},
		"whole body":     {{RuleID: 932230, Field: "REQUEST_BODY"}},
		"no field":       {{RuleID: 932230}},
		"relative path":  {{RuleID: 932230, Field: "ARGS:q", Path: "api"}},
		"wildcard path":  {{RuleID: 932230, Field: "ARGS:q", Path: "/api/*"}},
		"escaped path":   {{RuleID: 932230, Field: "ARGS:q", Path: "/a%20b"}},
		"dot segment":    {{RuleID: 932230, Field: "ARGS:q", Path: "/a/../b"}},
		"over the cap":   make([]EdgeWAFFieldExclusion, MaxEdgeWAFExcludedFields+1),
	} {
		bad := EdgeRuleWAFAction{ExcludeFields: xs}
		if bad.Validate() == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// adr: 831 — amendment 30: the suggested command is safe to paste; the path
// comes from requests.
func TestEdgeWAFReviewExcludeCommand(t *testing.T) {
	g := EdgeWAFReviewGroup{RuleID: "r1", CRSRuleID: 932230}
	if got := g.ExcludeCommand(); got != "gregale edge rule waf update r1 --add 932230" {
		t.Errorf("whole rule: %s", got)
	}
	g.SuggestedExclusion = &EdgeWAFFieldExclusion{RuleID: 932230, Field: "ARGS:json.items.*.note", Path: "/a$(id)'"}
	want := `gregale edge rule waf update r1 --add 932230 --field 'ARGS:json.items.*.note' --path '/a$(id)'"'"''`
	if got := g.ExcludeCommand(); got != want {
		t.Errorf("command = %s, want %s", got, want)
	}
}
