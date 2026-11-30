package mcphosting

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// ADR-20261129075023 §1: subset matching, exact matching and the path of
// the first difference.
func TestSmokeJSONMatch(t *testing.T) {
	cases := []struct {
		name, expected, actual string
		subset, ok             bool
		path                   string
	}{
		{"subset ignores extra members", `{"content":[{"type":"text","text":"ok"}]}`, `{"content":[{"type":"text","text":"ok","annotations":{}}],"_meta":{"t":1}}`, true, true, ""},
		{"exact refuses extra members", `{"content":[]}`, `{"content":[],"_meta":{}}`, false, false, "$._meta"},
		{"missing member", `{"structuredContent":{"count":2}}`, `{"content":[]}`, true, false, "$.structuredContent"},
		{"nested value differs", `{"structuredContent":{"items":[{"id":"a"},{"id":"b"}]}}`, `{"structuredContent":{"items":[{"id":"a"},{"id":"c"}]}}`, true, false, "$.structuredContent.items[1].id"},
		{"arrays keep their length", `{"a":[1]}`, `{"a":[1,2]}`, true, false, "$.a"},
		{"subset numbers compare by value", `{"n":1.0}`, `{"n":1}`, true, true, ""},
		{"exact numbers compare spelling", `{"n":1.0}`, `{"n":1}`, false, false, "$.n"},
		{"tool error never matches by omission", `{"content":[{"type":"text","text":"x"}]}`, `{"content":[{"type":"text","text":"x"}],"isError":true}`, true, false, "$.isError"},
		{"expected tool error matches", `{"isError":true}`, `{"content":[],"isError":true}`, true, true, ""},
		{"expected isError false matches its omission", `{"isError":false,"content":[]}`, `{"content":[]}`, true, true, ""},
		{"expected isError false refuses a tool error", `{"isError":false}`, `{"content":[],"isError":true}`, true, false, "$.isError"},
		{"quoted member names", `{"a b":1}`, `{"a b":2}`, true, false, `$["a b"]`},
		{"type differs", `{"a":{}}`, `{"a":[]}`, true, false, "$.a"},
	}
	for _, c := range cases {
		ok, path := smokeJSONMatch([]byte(c.expected), []byte(c.actual), c.subset)
		if ok != c.ok || path != c.path {
			t.Errorf("%s: got ok=%v path=%q, want ok=%v path=%q", c.name, ok, path, c.ok, c.path)
		}
	}
}

// ADR-20261129075023 §1: behavior checks default to subset, keep an
// explicit exact, and are capped.
func TestLoadBehaviorChecks(t *testing.T) {
	suite, canonical, sum, err := LoadBehaviorChecks([]byte(`{"version":1,"cases":[
		{"name":"search","kind":"tool","target":"search","arguments":{"q":"x"},"expected_result":{"isError":false}},
		{"name":"exact","kind":"tool","target":"search","expected_result":{"content":[]},"match":"exact"},
		{"name":"unauthenticated","kind":"auth","credential":"missing","expected_status":401}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if suite.Cases[0].Match != MatchSubset || suite.Cases[1].Match != MatchExact || suite.Cases[2].Match != "" {
		t.Fatalf("matches = %q %q %q", suite.Cases[0].Match, suite.Cases[1].Match, suite.Cases[2].Match)
	}
	if !strings.Contains(string(canonical), `"match":"subset"`) || len(sum) != 64 {
		t.Fatalf("canonical = %s sum = %s", canonical, sum)
	}
	if _, _, _, err := LoadBehaviorChecks([]byte(`{"version":1,"cases":[{"name":"a","kind":"tool","target":"t","expected_result":{},"match":"fuzzy"}]}`)); err == nil {
		t.Fatal("unknown match accepted")
	}
	var many []string
	for i := 0; i <= 20; i++ {
		many = append(many, fmt.Sprintf(`{"name":"c%d","kind":"tool","target":"t","expected_result":{}}`, i))
	}
	if _, _, _, err := LoadBehaviorChecks([]byte(`{"version":1,"cases":[` + strings.Join(many, ",") + `]}`)); err == nil {
		t.Fatal("21 checks accepted")
	}
}

// ADR-20261129075023 §2: publish refuses tool checks the gate must not run.
func TestCheckBehaviorAgainstContract(t *testing.T) {
	contract := Contract{Tools: []Tool{
		{Name: "search", Annotations: json.RawMessage(`{"readOnlyHint":true}`)},
		{Name: "refund"},
	}, Prompts: []Prompt{{Name: "summarize"}}}
	ok := SmokeSuite{Version: 1, Cases: []SmokeCase{
		{Name: "s", Kind: "tool", Target: "search", ExpectedResult: json.RawMessage(`{}`)},
		{Name: "p", Kind: "prompt", Target: "summarize", MessageRoles: []string{"user"}},
	}}
	if err := CheckBehaviorAgainstContract(ok, contract); err != nil {
		t.Fatal(err)
	}
	for _, c := range []SmokeCase{
		{Name: "r", Kind: "tool", Target: "refund", ExpectedResult: json.RawMessage(`{}`)},
		{Name: "m", Kind: "tool", Target: "missing", ExpectedResult: json.RawMessage(`{}`)},
		{Name: "q", Kind: "prompt", Target: "missing", MessageRoles: []string{"user"}},
		{Name: "a", Kind: "auth", Credential: "missing", ExpectedStatus: 401},
	} {
		if err := CheckBehaviorAgainstContract(SmokeSuite{Version: 1, Cases: []SmokeCase{c}}, contract); err == nil {
			t.Errorf("%s/%s accepted", c.Kind, c.Target)
		}
	}
}

// ADR-20261129075023 §4: the runner calls only read-only tools, reports a
// code and path per failed check, and never calls a tool that lost its
// read-only hint.
func TestRunBehaviorChecks(t *testing.T) {
	calls := map[string]int{}
	client := testClient(t, func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     int            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		var result string
		switch req.Method {
		case "tools/call":
			name, _ := req.Params["name"].(string)
			calls[name]++
			switch name {
			case "search":
				result = `{"content":[{"type":"text","text":"3 results"}],"structuredContent":{"count":3,"took_ms":17}}`
			case "broken":
				result = `{"content":[{"type":"text","text":"boom"}],"isError":true}`
			}
		default:
			w.WriteHeader(500)
			return
		}
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":%s}`, req.ID, result)
	})
	readOnly := json.RawMessage(`{"readOnlyHint":true}`)
	catalog := Catalog{Tools: []Tool{
		{Name: "search", InputSchema: map[string]any{"type": "object"}, Annotations: readOnly},
		{Name: "broken", InputSchema: map[string]any{"type": "object"}, Annotations: readOnly},
		{Name: "refund", InputSchema: map[string]any{"type": "object"}},
	}}
	suite := SmokeSuite{Version: 1, Cases: []SmokeCase{
		{Name: "count", Kind: "tool", Target: "search", ExpectedResult: json.RawMessage(`{"structuredContent":{"count":3}}`), Match: MatchSubset},
		{Name: "wrong count", Kind: "tool", Target: "search", ExpectedResult: json.RawMessage(`{"structuredContent":{"count":4}}`), Match: MatchSubset},
		{Name: "error", Kind: "tool", Target: "broken", ExpectedResult: json.RawMessage(`{"content":[{"type":"text","text":"boom"}]}`), Match: MatchSubset},
		{Name: "refund", Kind: "tool", Target: "refund", ExpectedResult: json.RawMessage(`{}`), Match: MatchSubset},
		{Name: "gone", Kind: "tool", Target: "gone", ExpectedResult: json.RawMessage(`{}`), Match: MatchSubset},
	}}
	report, err := RunBehaviorChecks(context.Background(), client, catalog, suite)
	if err != nil {
		t.Fatal(err)
	}
	if report.Passed != 1 || report.Failed != 4 {
		t.Fatalf("report = %+v", report)
	}
	want := []struct{ code, path string }{{"", ""}, {CaseResultMismatch, "$.structuredContent.count"}, {CaseToolError, ""}, {CaseToolNotReadOnly, ""}, {CaseToolNotFound, ""}}
	for i, w := range want {
		if got := report.Results[i]; got.Code != w.code || got.Path != w.path {
			t.Errorf("%s: code=%q path=%q, want %q %q", got.Name, got.Code, got.Path, w.code, w.path)
		}
	}
	if calls["refund"] != 0 {
		t.Fatal("a tool without readOnlyHint was called")
	}

	// A behavior check may expect a tool error; a local fixture never passes on one.
	expectsError := SmokeCase{Name: "expects error", Kind: "tool", Target: "broken", ExpectedResult: json.RawMessage(`{"content":[{"type":"text","text":"boom"}],"isError":true}`), Match: MatchExact}
	report, err = RunBehaviorChecks(context.Background(), client, catalog, SmokeSuite{Version: 1, Cases: []SmokeCase{expectsError}})
	if err != nil || report.Passed != 1 {
		t.Fatalf("behavior check expecting a tool error: %+v %v", report, err)
	}
	if runSmokeCase(context.Background(), client, catalog, expectsError) {
		t.Fatal("a local fixture passed on a tool error")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	report, _ = RunBehaviorChecks(ctx, client, catalog, suite)
	if report.Failed != len(suite.Cases) || report.Results[0].Code != CaseNotRun {
		t.Fatalf("cancelled run = %+v", report)
	}
}
