package api

import (
	"maps"
	"strings"
	"testing"
)

func TestCompileObjectDerivePatternMatches(t *testing.T) {
	for _, tc := range []struct {
		pattern, key string
		want         map[string]string
	}{
		{"w{width}/{key...}", "w200/cat.png", map[string]string{"width": "200", "key": "cat.png"}},
		{"w{width}/{key...}", "w200/a/b/cat.png", map[string]string{"width": "200", "key": "a/b/cat.png"}},
		{"thumbs/{size}/{key...}", "thumbs/sm/x.jpg", map[string]string{"size": "sm", "key": "x.jpg"}},
		{"{key...}.webp", "photos/cat.png.webp", map[string]string{"key": "photos/cat.png"}},
		{"previews/{id}.png", "previews/42.png", map[string]string{"id": "42"}},
		{"w{width}/{key...}", "w200/", nil},
		{"w{width}/{key...}", "h200/cat.png", nil},
		{"w{width}/{key...}", "w2/00/../cat.png", nil},
		{"previews/{id}.png", "previews/a/b.png", nil},
	} {
		p, err := CompileObjectDerivePattern(tc.pattern)
		if err != nil {
			t.Fatalf("%s: %v", tc.pattern, err)
		}
		got, ok := p.Match(tc.key)
		if ok != (tc.want != nil) || ok && !maps.Equal(got, tc.want) {
			t.Errorf("%s ~ %s = %v %v, want %v", tc.pattern, tc.key, got, ok, tc.want)
		}
	}
}

func TestCompileObjectDerivePatternRefuses(t *testing.T) {
	for _, pattern := range []string{"", "/w{w}/{k...}", "plain/key", "{a...}/{b...}", "{a}/{a}", "{A}", "{key...}/x", "a{b", "a}b{c}", "q?{k...}"} {
		if _, err := CompileObjectDerivePattern(pattern); err == nil {
			t.Errorf("CompileObjectDerivePattern(%q) succeeded", pattern)
		}
	}
}

func TestValidateObjectDeriveRule(t *testing.T) {
	ok := ObjectDeriveRule{Name: "thumbs", Pattern: "w{width}/{key...}", Route: "/_derive/thumb", Source: "{key}", Values: map[string][]string{"width": {"100", "200"}}}
	if _, err := ValidateObjectDeriveRule(ok); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*ObjectDeriveRule){
		"name":                     func(r *ObjectDeriveRule) { r.Name = "Thumbs" },
		"route query":              func(r *ObjectDeriveRule) { r.Route = "/x?y=1" },
		"route relative":           func(r *ObjectDeriveRule) { r.Route = "x" },
		"route dotdot":             func(r *ObjectDeriveRule) { r.Route = "/a/../b" },
		"route internal":           func(r *ObjectDeriveRule) { r.Route = "/v1/internal/realtime/internal/connections" },
		"route metrics":            func(r *ObjectDeriveRule) { r.Route = "/V1/Internal/metrics" },
		"route synth":              func(r *ObjectDeriveRule) { r.Route = "/v1/synthesize" },
		"source unknown":           func(r *ObjectDeriveRule) { r.Source = "{other}" },
		"source empty placeholder": func(r *ObjectDeriveRule) { r.Source = "orig/{}/{key}" },
		"source stray brace":       func(r *ObjectDeriveRule) { r.Source = "orig/{key}}" },
		"source open brace":        func(r *ObjectDeriveRule) { r.Source = "orig/{key" },
		"source self":              func(r *ObjectDeriveRule) { r.Source = r.Pattern },
		"values unknown":           func(r *ObjectDeriveRule) { r.Values = map[string][]string{"height": {"1"}} },
		"values empty":             func(r *ObjectDeriveRule) { r.Values = map[string][]string{"width": {}} },
		"max bytes":                func(r *ObjectDeriveRule) { r.MaxBytes = ObjectDeriveMaxBytes + 1 },
		"reserved":                 func(r *ObjectDeriveRule) { r.Pattern = "w{source}/{key...}"; r.Values = nil },
		"managed by":               func(r *ObjectDeriveRule) { r.ManagedBy = "someone" },
	} {
		r := ok
		mutate(&r)
		if _, err := ValidateObjectDeriveRule(r); err == nil {
			t.Errorf("%s: rule accepted", name)
		}
	}
}

func TestValidateObjectDeriveRulesSet(t *testing.T) {
	a := ObjectDeriveRule{Name: "a", Pattern: "a/{key...}", Route: "/r"}
	if err := ValidateObjectDeriveRules([]ObjectDeriveRule{a, a}); err == nil || !strings.Contains(err.Error(), "twice") {
		t.Fatalf("duplicate names: %v", err)
	}
	b := a
	b.Name = "b"
	if err := ValidateObjectDeriveRules([]ObjectDeriveRule{a, b}); err == nil || !strings.Contains(err.Error(), "same pattern") {
		t.Fatalf("duplicate patterns: %v", err)
	}
	many := make([]ObjectDeriveRule, MaxObjectDeriveRulesPerBucket+1)
	if err := ValidateObjectDeriveRules(many); err == nil {
		t.Fatal("too many rules accepted")
	}
}

func TestObjectDeriveRuleSetSelectsLongestLiteralPrefix(t *testing.T) {
	off := false
	set := CompileObjectDeriveRuleSet([]ObjectDeriveRule{
		{Name: "any", Pattern: "{dir}/{key...}", Route: "/any"},
		{Name: "thumb", Pattern: "thumbs/{key...}", Route: "/thumb"},
		{Name: "off", Pattern: "thumbs/x/{key...}", Route: "/off", Enabled: &off},
	})
	r, values, ok := set.Select("thumbs/x/cat.png")
	if !ok || r.Name != "thumb" || values["key"] != "x/cat.png" {
		t.Fatalf("Select = %v %v %v", r.Name, values, ok)
	}
	if r, _, ok := set.Select("other/cat.png"); !ok || r.Name != "any" {
		t.Fatalf("Select other = %v %v", r.Name, ok)
	}
	if _, _, ok := set.Select("flat.png"); ok {
		t.Fatal("flat key matched")
	}
	if !CompileObjectDeriveRuleSet(nil).Empty() {
		t.Fatal("empty set not empty")
	}
}

func TestObjectDeriveTemplateQueryAndAllowList(t *testing.T) {
	values := map[string]string{"width": "200", "key": "a b/cat.png"}
	source, err := ExpandObjectDeriveTemplate("originals/{key}", values)
	if err != nil || source != "originals/a b/cat.png" {
		t.Fatalf("expand = %q %v", source, err)
	}
	if q := ObjectDeriveQuery(values, source); q != "key=a+b%2Fcat.png&source=originals%2Fa+b%2Fcat.png&width=200" {
		t.Fatalf("query = %s", q)
	}
	r := ObjectDeriveRule{Values: map[string][]string{"width": {"100", "200"}}}
	if !ObjectDeriveAllowed(r, values) || ObjectDeriveAllowed(r, map[string]string{"width": "300"}) {
		t.Fatal("allow list")
	}
}

func TestObjectDeriveRouteReserved(t *testing.T) {
	for route, want := range map[string]bool{"/v1/internal": true, "/v1/internal/metrics": true, "/v1/invocations": true,
		"/v1/synthesize/x": true, "/v1/internals": false, "/_derive/thumb": false, "/v1/thumbs": false} {
		if got := ObjectDeriveRouteReserved(route); got != want {
			t.Errorf("ObjectDeriveRouteReserved(%q) = %v", route, got)
		}
	}
}
