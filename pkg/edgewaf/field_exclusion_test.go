package edgewaf

import (
	"net/http"
	"slices"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// adr: 831 — amendment 30: a field exclusion leaves a CRS rule out of
// scoring only when all it matched is that field. The same text in another
// field, or in both, still scores, and so do other CRS rules in the field.
func TestEvaluateFieldExclusions(t *testing.T) {
	sampled, err := compile(1)
	if err != nil {
		t.Fatal(err)
	}
	inline, err := compileInline()
	if err != nil {
		t.Fatal(err)
	}
	const readme = `"Run this:\n` + "```sh\\ncd app && python3 manage.py migrate\\n```" + `\nThen open the page."`
	shell := func(field string) []api.EdgeWAFFieldExclusion {
		var out []api.EdgeWAFFieldExclusion
		for _, id := range []int{932125, 932230, 932235, 932250, 932260} {
			out = append(out, api.EdgeWAFFieldExclusion{RuleID: id, Field: field})
		}
		return out
	}
	const uri = "/api/posts"
	for _, tc := range []struct {
		name, body string
		uri        string
		exclude    []api.EdgeWAFFieldExclusion
		want       bool
	}{
		{name: "no exclusion", body: `{"body":` + readme + `}`, want: true},
		{name: "excluded field", body: `{"body":` + readme + `}`, exclude: shell("ARGS:json.body")},
		{name: "another field", body: `{"title":` + readme + `}`, exclude: shell("ARGS:json.body"), want: true},
		{name: "excluded and another field", body: `{"body":` + readme + `,"title":` + readme + `}`, exclude: shell("ARGS:json.body"), want: true},
		{name: "array item", body: `{"items":[{"note":"x"},{"note":` + readme + `}]}`, exclude: shell("ARGS:json.items.*.note")},
		{name: "attack in the query", body: `{"body":` + readme + `}`, uri: uri + "?q=1%27%20OR%201%3D1--", exclude: shell("ARGS:json.body"), want: true},
		{name: "another attack in the excluded field", body: `{"body":"1' OR 1=1--"}`, exclude: shell("ARGS:json.body"), want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.uri == "" {
				tc.uri = uri
			}
			s := benignSample(http.MethodPost, tc.uri, apiHeaders("Mozilla/5.0"), "application/json", tc.body)
			s.ExcludeFields = tc.exclude
			res, err := evaluate(sampled, s)
			if err != nil || res.Detected != tc.want {
				t.Fatalf("detected = %v (rules %v in %v), err %v; want %v", res.Detected, res.RuleIDs, res.Locations, err, tc.want)
			}
		})
	}

	// In-path, on a query argument.
	attack := benignSample(http.MethodGet, "/search?q=make+build+%26%26+make+test", browserHeaders(), "", "")
	base, err := evaluate(inline, attack)
	if err != nil || !base.Detected || !slices.Equal(base.RuleIDs, []int{932235}) {
		t.Fatalf("in-path baseline = %+v, %v", base, err)
	}
	attack.ExcludeFields = []api.EdgeWAFFieldExclusion{{RuleID: 932235, Field: "ARGS:q"}}
	if res, err := evaluate(inline, attack); err != nil || res.Detected {
		t.Fatalf("in-path, excluded: %+v, %v", res, err)
	}
}
