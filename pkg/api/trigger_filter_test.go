// adr: 20261231100000
package api_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestFilterCriteriaValidate(t *testing.T) {
	nested := `{"op":"exists","field":"x"}`
	for range 9 {
		nested = `{"clauses":[` + nested + `]}`
	}
	cases := []struct {
		name, filter, want string // want is empty when the filter is valid
	}{
		{"header comparisons", `{"$or":[{"op":"eq","field":"x","value":"a"},{"op":"neq","field":"x","value":1},{"op":"exists","field":"x"}]}`, ""},
		{"payload ops", `{"payload":[{"op":"eq","path":"$.a","value":1},{"op":"neq","path":"$.a[0].b","value":{"c":[1]}},{"op":"exists","path":"$.a-b"},{"op":"jsonpath","path":"$","value":true}]}`, ""},
		{"nested group", `{"$and":[{"clauses":[{"op":"jsonpath","path":"$.a","value":"x"},{"op":"exists","field":"y"}]}]}`, ""},
		{"no clause", `{}`, "at least one of $or, $and, payload"},
		{"unknown op", `{"$or":[{"op":"regex","field":"x"}]}`, "not in {eq, neq, exists, jsonpath}"},
		{"unknown payload op", `{"payload":[{"op":"gt","path":"$.a","value":1}]}`, "not in {eq, neq, exists, jsonpath}"},
		{"header without field", `{"$and":[{"op":"eq","value":"a"}]}`, "non-empty field"},
		{"header with path", `{"$and":[{"op":"eq","field":"x","path":"$.a","value":"a"}]}`, "sets path"},
		{"header with object", `{"$and":[{"op":"eq","field":"x","value":{"a":1}}]}`, "a header is text"},
		{"missing value", `{"$and":[{"op":"eq","field":"x"}]}`, "requires a value"},
		{"null value", `{"payload":[{"op":"eq","path":"$.a","value":null}]}`, "cannot be null"},
		{"payload without path", `{"payload":[{"op":"eq","value":1}]}`, "non-empty path"},
		{"payload with field", `{"payload":[{"op":"eq","field":"a","path":"$.a","value":1}]}`, "sets field"},
		{"payload group", `{"payload":[{"clauses":[{"op":"exists","field":"x"}]}]}`, "cannot nest"},
		{"op and clauses", `{"$or":[{"op":"eq","field":"x","value":"a","clauses":[{"op":"exists","field":"x"}]}]}`, "pick one"},
		{"empty clause", `{"$or":[{}]}`, "neither op nor clauses"},
		{"bad child", `{"$or":[{"clauses":[{"op":"eq"}]}]}`, "$or[0].clauses[0]"},
		{"too deep", `{"$or":[` + nested + `]}`, "deep"},
		{"no root", `{"payload":[{"op":"exists","path":"a.b"}]}`, "unsupported jsonpath"},
		{"missing dot", `{"payload":[{"op":"exists","path":"$a"}]}`, "unsupported jsonpath"},
		{"dot before index", `{"payload":[{"op":"exists","path":"$.a.[0]"}]}`, "unsupported jsonpath"},
		{"wildcard index", `{"payload":[{"op":"exists","path":"$.a[*]"}]}`, "unsupported jsonpath"},
		{"wildcard key", `{"payload":[{"op":"exists","path":"$.*"}]}`, "unsupported jsonpath"},
		{"recursive descent", `{"payload":[{"op":"exists","path":"$..a"}]}`, "unsupported jsonpath"},
		{"filter expression", `{"payload":[{"op":"exists","path":"$.a[?(@.b>1)]"}]}`, "unsupported jsonpath"},
		{"trailing dot", `{"payload":[{"op":"exists","path":"$.a."}]}`, "unsupported jsonpath"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var f api.FilterCriteria
			if err := json.Unmarshal([]byte(c.filter), &f); err != nil {
				t.Fatal(err)
			}
			err := f.Validate()
			if c.want == "" && err != nil {
				t.Fatalf("Validate() = %v, want nil", err)
			}
			if c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)) {
				t.Fatalf("Validate() = %v, want %q", err, c.want)
			}
		})
	}
}
