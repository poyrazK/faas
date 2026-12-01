package gateway

// adr: 831 amendment 26 — a request to a GraphQL endpoint (a default path or
// the rule's graphql_paths) is marked GraphQL for the checks, under the
// platform flag edge_waf_graphql_values. A client's Content-Type alone never
// marks it.

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/platformflags"
)

func TestWAFGraphQLRequest(t *testing.T) {
	rule := &EdgeRuleWAFResolved{GraphQLPaths: []string{"/query"}}
	for _, tc := range []struct {
		path, contentType string
		want              bool
	}{
		{path: "/graphql", want: true},
		{path: "/graphql/", want: true},
		{path: "/api/graphql", want: true},
		{path: "/query", want: true},
		{path: "/query/", want: true},
		{path: "/api/search", contentType: "application/graphql; charset=utf-8"},
		{path: "/api/search", contentType: "application/json"},
		{path: "/graphqlx"},
		{path: "/GraphQL"},
		{path: "/v2/query"},
	} {
		r := httptest.NewRequest(http.MethodPost, "http://app.example.test"+tc.path, strings.NewReader("{}"))
		if tc.contentType != "" {
			r.Header.Set("Content-Type", tc.contentType)
		}
		if got := wafGraphQLRequest(r, rule); got != tc.want {
			t.Errorf("%s (%s): GraphQL = %v, want %v", tc.path, tc.contentType, got, tc.want)
		}
	}
}

func TestApplyEdgeRuleWAFMarksGraphQL(t *testing.T) {
	for _, tc := range []struct {
		name  string
		path  string
		flags *platformflags.Set
		want  bool
	}{
		{name: "GraphQL endpoint", path: "/graphql", want: true},
		{name: "other path", path: "/api/items"},
		{name: "flag off", path: "/graphql",
			flags: edgeFeatureSet("acct-1", platformflags.EdgeWAFBlocking, platformflags.EdgeWAFStrictInspection, platformflags.EdgeWAFInlineBody)},
		{name: "flag on", path: "/graphql", want: true,
			flags: edgeFeatureSet("acct-1", platformflags.EdgeWAFBlocking, platformflags.EdgeWAFStrictInspection, platformflags.EdgeWAFGraphQLValues)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inline := &fakeWAFInline{result: WAFInlineResult{Outcome: WAFInlineClean}}
			h := inlineBodyHandler(inline, api.EdgeWAFModeBlock)
			if tc.flags != nil {
				h.WithEdgeFeatureFlags(tc.flags)
			}
			r := httptest.NewRequest(http.MethodGet, "http://app.example.test"+tc.path+"?query=%7Ba%7D", nil)
			w := httptest.NewRecorder()
			rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK, request: r}
			h.applyEdgeRuleWAF(w, r, App{ID: "app-1", AccountID: "acct-1"}, rec)
			if inline.calls != 1 || inline.last.GraphQL != tc.want {
				t.Errorf("checks = %d, GraphQL = %v, want 1 check with GraphQL = %v", inline.calls, inline.last.GraphQL, tc.want)
			}
		})
	}
}
