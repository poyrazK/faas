package events

import (
	"encoding/json"
	"testing"
)

// adr: 20261231160000 §2 — $or takes any of a list of alternatives, and $has
// looks at the elements of a list.
func TestSubscriptionMatchAlternativesAndElements(t *testing.T) {
	event := testEnvelope(t, accountA, "gregale.github", "pull_request.opened",
		`{"base":"release/2.1","labels":["bug","urgent"],"files":[{"path":"db/schema.sql"}],"number":7}`)
	for name, tc := range map[string]struct {
		filter string
		want   bool
	}{
		"one alternative":          {`{"data":{"base":{"$or":["main",{"$prefix":"release/"}]}}}`, true},
		"no alternative":           {`{"data":{"base":{"$or":["main","dev"]}}}`, false},
		"numbers are compared":     {`{"data":{"number":{"$or":[6,7.0]}}}`, true},
		"an element":               {`{"data":{"labels":{"$has":"bug"}}}`, true},
		"an element of several":    {`{"data":{"labels":{"$has":{"$or":["docs","urgent"]}}}}`, true},
		"no element":               {`{"data":{"labels":{"$has":"docs"}}}`, false},
		"an object in the list":    {`{"data":{"files":{"$has":{"path":{"$prefix":"db/"}}}}}`, true},
		"not a list":               {`{"data":{"base":{"$has":"main"}}}`, false},
		"both operators must pass": {`{"data":{"labels":{"$has":"bug"},"base":{"$or":["main"]}}}`, false},
		"a field that is missing":  {`{"data":{"reviewers":{"$has":"ada"}}}`, false},
	} {
		s := Subscription{AccountID: accountA, Source: "gregale.github", Type: "*", Filter: json.RawMessage(tc.filter)}
		if got, err := s.Match(event); err != nil || got != tc.want {
			t.Errorf("%s: %v %v, want %v", name, got, err, tc.want)
		}
	}
	for _, bad := range []string{`{"data":{"$or":[]}}`, `{"data":{"$or":"main"}}`, `{"data":{"$or":[{"$regex":"x"}]}}`, `{"data":{"$has":{"$gt":"x"}}}`} {
		if err := ValidateFilter(json.RawMessage(bad)); err == nil {
			t.Errorf("%s is accepted", bad)
		}
	}
}
