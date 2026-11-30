package edgewaf

import (
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/gateway"
)

func TestGraphQLLiterals(t *testing.T) {
	for _, tc := range []struct {
		name   string
		doc    string
		want   []string
		notGQL bool
	}{
		{name: "names and numbers dropped", doc: `query Q($n: Int = 10) { user(id: "42", first: 5) { name ...F } }`, want: []string{"42"}},
		{name: "escapes decoded", doc: `{ search(q: "a \"b\" é\\") { id } }`, want: []string{`a "b" é\`}},
		{name: "block string", doc: `mutation { post(body: """line 1
"quoted" \""" still in""") { id } }`, want: []string{"line 1\n\"quoted\" \"\"\" still in"}},
		{name: "comment skipped", doc: "# it's \"not\" a value\n{ a(x: \"v\") }", want: []string{"v"}},
		{name: "cut inside a string", doc: `{ user(id: "1 UNION SEL`, want: []string{"1 UNION SEL"}},
		{name: "cut inside a block string", doc: `{ a(x: """abc`, want: []string{"abc"}},
		{name: "no literals", doc: `{ viewer { id } }`, want: nil},
		{name: "quote mark is not GraphQL", doc: `query 1' OR '1'='1`, notGQL: true},
		{name: "semicolon is not GraphQL", doc: `{ a }; DROP TABLE users`, notGQL: true},
		{name: "slash is not GraphQL", doc: `{ a } /* x */`, notGQL: true},
		{name: "line break in a string is not GraphQL", doc: "{ a(x: \"1\n\") }", notGQL: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := graphqlLiterals(tc.doc)
			if ok == tc.notGQL {
				t.Fatalf("ok = %v, want %v", ok, !tc.notGQL)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("literals = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestGraphQLJSONBody(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
		ok, cut          bool
	}{
		{name: "request", ok: true,
			body: `{"query":"query Q($id: ID!) { user(id: $id, tag: \"vip\") { name } }","variables":{"id":"42"},"operationName":"Q"}`,
			want: `{"variables":{"id":"42"},"operationName":"Q","query":["vip"]}`},
		{name: "batch", ok: true,
			body: `[{"query":"{ a(x: \"1\") }"},{"query":"{ b }","variables":{}}]`,
			want: `[{"query":["1"]},{"query":[],"variables":{}}]`},
		{name: "query text that is not GraphQL kept", ok: true,
			body: `{"query":"1' OR '1'='1"}`, want: `{"query":"1' OR '1'='1"}`},
		{name: "cut inside the query", ok: true, cut: true,
			body: `{"variables":{"id":"7"},"query":"{ user(id: \"1 UNION SEL`, want: `{"variables":{"id":"7"},"query":["1 UNION SEL"]}`},
		{name: "duplicate query scored as sent",
			body: `{"query":"{a}","query":"1' OR 1=1"}`, want: `{"query":"{a}","query":"1' OR 1=1"}`},
		{name: "cut inside the variables", ok: true, cut: true,
			body: `{"query":"{ a }","variables":{"q":"x' OR 1=1 --","n":`, want: `{"variables":"{\"q\":\"x' OR 1=1 --\",\"n\":","query":[]}`},
		{name: "no query: not GraphQL-shaped", body: `{"name":"jane"}`, want: `{"name":"jane"}`},
		{name: "persisted query", body: `{"extensions":{"persistedQuery":{"sha256Hash":"abc"}},"variables":{"id":1}}`,
			want: `{"extensions":{"persistedQuery":{"sha256Hash":"abc"}},"variables":{"id":1}}`},
		{name: "not JSON", body: `query { a }`, want: `query { a }`},
		{name: "bytes after the value scored as sent", body: `{"query":"{a}"} ' UNION SELECT 1`, want: `{"query":"{a}"} ' UNION SELECT 1`},
		{name: "syntax error scored as sent", body: `{"query":"{a}" ' UNION SELECT 1}`, want: `{"query":"{a}" ' UNION SELECT 1}`},
		{name: "short body not cut by the check scored as sent", body: `{"query":"{ a(x: \"1`, want: `{"query":"{ a(x: \"1`},
		{name: "cut inside a key", ok: true, cut: true, body: `{"query":"{a}","vari`, want: `{"query":[]}`},
		{name: "tags kept unescaped", ok: true, body: `{"query":"{ a(x: \"<script>&\") }"}`, want: `{"query":["<script>&"]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := graphqlJSONBody([]byte(tc.body), tc.cut)
			if ok != tc.ok || string(got) != tc.want {
				t.Errorf("got %s (ok=%v), want %s (ok=%v)", got, ok, tc.want, tc.ok)
			}
		})
	}
}

func TestGraphQLURI(t *testing.T) {
	for _, tc := range []struct{ uri, want string }{
		{"/graphql?query=%7Buser(id%3A%2242%22)%7Bname%7D%7D&variables=%7B%7D", "/graphql?query=42&variables=%7B%7D"},
		{"/graphql?query=%7Bviewer%7Bid%7D%7D", "/graphql?"},
		{"/graphql?q=1&query=1%27+OR+1%3D1", "/graphql?q=1&query=1%27+OR+1%3D1"},
		{"/graphql", "/graphql"},
		{"/graphql?id=1", "/graphql?id=1"},
	} {
		if got := graphqlURI(tc.uri); got != tc.want {
			t.Errorf("graphqlURI(%q) = %q, want %q", tc.uri, got, tc.want)
		}
	}
}

func graphqlSample(method, uri, contentType, body string) gateway.WAFSample {
	s := sample(method, uri, apiHeaders("Apollo/3.8"), body)
	if contentType != "" {
		s.Header.Set("Content-Type", contentType)
	}
	s.GraphQL = true
	return s
}

// adr: 831 — amendment 26: on a GraphQL endpoint the benign corpus's
// GraphQL requests stop tripping 942190, 932235 and 942290, sampled and
// in-path, while injection in a value, and SQL that is not GraphQL, is
// still detected.
func TestGraphQLValues(t *testing.T) {
	sampled, err := compile(1)
	if err != nil {
		t.Fatal(err)
	}
	i := New(&recordingObserver{}, nil)
	const gqlPost = `{"query":"query Orders($first: Int!) { viewer { orders(first: $first, orderBy: {field: CREATED_AT, direction: DESC}) { edges { node { id total status } } } } }","variables":{"first":10}}`
	for _, tc := range []struct {
		name   string
		s      gateway.WAFSample
		detect bool
	}{
		{name: "GraphQL GET", s: graphqlSample(http.MethodGet, "/graphql?query=%7Buser(id%3A%2242%22)%7Bname+email+orders(first%3A10)%7Bid+total%7D%7D%7D", "", "")},
		{name: "GraphQL POST", s: graphqlSample(http.MethodPost, "/graphql", "application/json", gqlPost)},
		{name: "application/graphql", s: graphqlSample(http.MethodPost, "/graphql", "application/graphql",
			`query { viewer { orders(first: 10, orderBy: {field: CREATED_AT, direction: DESC}) { edges { node { id total } } } } }`)},
		{name: "SQLi in a literal", detect: true, s: graphqlSample(http.MethodPost, "/graphql", "application/json",
			`{"query":"{ user(id: \"1' OR '1'='1' --\") { name } }"}`)},
		{name: "SQLi in variables", detect: true, s: graphqlSample(http.MethodPost, "/graphql", "application/json",
			`{"query":"query Q($id: ID!) { user(id: $id) { name } }","variables":{"id":"1' UNION SELECT password FROM users --"}}`)},
		{name: "XSS in a URL literal", detect: true, s: graphqlSample(http.MethodGet,
			"/graphql?query=%7Bpost(title%3A%22%3Cscript%3Ealert(document.cookie)%3C%2Fscript%3E%22)%7Bid%7D%7D", "", "")},
		{name: "SQLi in variables after many literals", detect: true, s: graphqlSample(http.MethodPost, "/graphql", "application/json",
			`{"query":"query Q($id: ID!) { a(`+manyLiterals(20)+`) { user(id: $id) { name } } }","variables":{"id":"1' UNION SELECT password FROM users --"}}`)},
		{name: "SQL sent as application/graphql", detect: true, s: graphqlSample(http.MethodPost, "/graphql", "application/graphql",
			`1' OR '1'='1' --`)},
	} {
		t.Run(tc.name+"/sampled", func(t *testing.T) {
			res, err := evaluate(sampled, graphqlValues(tc.s))
			if err != nil {
				t.Fatal(err)
			}
			if res.Detected != tc.detect {
				t.Errorf("detected = %v (rules %v, score %d), want %v", res.Detected, res.RuleIDs, res.Score, tc.detect)
			}
		})
		t.Run(tc.name+"/in-path", func(t *testing.T) {
			want := gateway.WAFInlineClean
			if tc.detect {
				want = gateway.WAFInlineDetected
			}
			if got := i.CheckInline(tc.s); got.Outcome != want {
				t.Errorf("outcome = %s (rules %v), want %s", got.Outcome, got.RuleIDs, want)
			}
		})
	}
	// Without the mark the query text is scored as before.
	s := graphqlSample(http.MethodPost, "/graphql", "application/json", gqlPost)
	s.GraphQL = false
	if res, err := evaluate(sampled, graphqlValues(s)); err != nil || !res.Detected {
		t.Errorf("unmarked GraphQL POST: detected = %v (%v), want the known false positive", res.Detected, err)
	}
}

func manyLiterals(n int) string {
	var b strings.Builder
	for i := range n {
		fmt.Fprintf(&b, `x%d: \"v%d\" `, i, i)
	}
	return b.String()
}

// The rewrite keeps a Content-Length (CRS 920180 scores a POST without one)
// and never turns a URI the check scores whole into one it would not.
func TestGraphQLValuesKeepsHeadersAndURIBound(t *testing.T) {
	s := graphqlValues(graphqlSample(http.MethodPost, "/graphql", "application/json", `{"query":"{ a(x: \"1\") }"}`))
	if got := s.Header.Get("Content-Length"); got != strconv.Itoa(len(s.Body)) {
		t.Errorf("Content-Length = %q, want %d", got, len(s.Body))
	}
	// Parentheses a client left unescaped grow by re-escaping.
	text := `{a(x:"` + strings.Repeat("()", (api.EdgeWAFMaxInspectURIBytes-40)/2) + `")}`
	uri := "/graphql?query=" + strings.NewReplacer("{", "%7B", "}", "%7D", `"`, "%22", ":", "%3A").Replace(text)
	if api.EdgeWAFURIExceedsInspection(uri) {
		t.Fatalf("test URI of %d bytes is already past the bound", len(uri))
	}
	if got := graphqlValues(graphqlSample(http.MethodGet, uri, "", "")).URI; got != uri {
		t.Errorf("URI rewritten to %d bytes, want it kept as sent (%d bytes)", len(got), len(uri))
	}
}
