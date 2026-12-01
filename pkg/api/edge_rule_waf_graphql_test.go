package api

import (
	"slices"
	"strings"
	"testing"
)

// adr: 831 — amendment 26: graphql_paths are exact paths, normalized
// (trailing slash dropped, sorted, deduplicated) and bounded.
func TestEdgeRuleWAFActionGraphQLPaths(t *testing.T) {
	for _, tc := range []struct {
		name  string
		paths []string
		want  []string
		bad   bool
	}{
		{name: "normalized", paths: []string{"/query/", "/gql", "/query", "/q//"}, want: []string{"/gql", "/q", "/query"}},
		{name: "normalized like request paths", paths: []string{"/api//gql", "/api/./v1/../gql"}, want: []string{"/api/gql"}},
		{name: "percent-escape", paths: []string{"/my%20gql"}, bad: true},
		{name: "white space", paths: []string{"/my gql"}, bad: true},
		{name: "root kept", paths: []string{"/"}, want: []string{"/"}},
		{name: "relative", paths: []string{"query"}, bad: true},
		{name: "wildcard", paths: []string{"/api/*"}, bad: true},
		{name: "query string", paths: []string{"/q?x=1"}, bad: true},
		{name: "too long", paths: []string{"/" + strings.Repeat("a", MaxEdgeWAFGraphQLPathBytes)}, bad: true},
		{name: "too many", paths: slices.Repeat([]string{"/q"}, MaxEdgeWAFGraphQLPaths+1), bad: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := EdgeRuleWAFAction{GraphQLPaths: slices.Clone(tc.paths)}
			p := a.Validate()
			if (p != nil) != tc.bad {
				t.Fatalf("Validate = %v, want error %v", p, tc.bad)
			}
			if !tc.bad && !slices.Equal(a.GraphQLPaths, tc.want) {
				t.Errorf("graphql_paths = %q, want %q", a.GraphQLPaths, tc.want)
			}
		})
	}
	if !EdgeWAFGraphQLPath("/api/graphql/", nil) || EdgeWAFGraphQLPath("/q", nil) || !EdgeWAFGraphQLPath("/q/", []string{"/q"}) {
		t.Error("EdgeWAFGraphQLPath does not match the default and configured paths")
	}
}
