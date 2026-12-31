// adr: 20261225110748
package outcomecheck

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/verifycontract"
)

func one() *int { n := 1; return &n }

func sqlCheck(query string, params ...string) api.AgentOutcomeCheck {
	return api.AgentOutcomeCheck{Name: "written", WithinSec: 60, SQL: &api.AgentOutcomeSQLCheck{Database: "main", Query: query, Params: params,
		Expect: api.AgentOutcomeSQLExpect{Rows: one()}}}
}

func TestValidate(t *testing.T) {
	const query = "SELECT 1 FROM invoices WHERE created_at >= $1"
	change := func(edit func(*api.AgentOutcomeCheck)) api.AgentOutcomeCheck {
		c := sqlCheck(query, "{{run.started_at}}")
		edit(&c)
		return c
	}
	for name, tc := range map[string]struct {
		check api.AgentOutcomeCheck
		want  string
	}{
		"valid":            {sqlCheck(query, "{{run.started_at}}"), ""},
		"mixed text":       {sqlCheck(query, "inv-{{ inputs.day }}-{{result.id}}"), ""},
		"no params":        {sqlCheck("SELECT count(*) FROM invoices"), ""},
		"name":             {change(func(c *api.AgentOutcomeCheck) { c.Name = "Written" }), "name must be"},
		"within zero":      {change(func(c *api.AgentOutcomeCheck) { c.WithinSec = 0 }), "within must be from 1s to 15m0s"},
		"within long":      {change(func(c *api.AgentOutcomeCheck) { c.WithinSec = 901 }), "within must be"},
		"no sql":           {change(func(c *api.AgentOutcomeCheck) { c.SQL = nil }), "set exactly one of sql, object and http"},
		"database":         {change(func(c *api.AgentOutcomeCheck) { c.SQL.Database = "" }), "database must name"},
		"nothing expected": {change(func(c *api.AgentOutcomeCheck) { c.SQL.Expect.Rows = nil }), "expect must assert"},
		"value in query":   {sqlCheck("SELECT 1 WHERE id = '{{inputs.id}}'"), "query cannot hold {{inputs.id}}"},
		"any braces":       {sqlCheck("SELECT 1 WHERE id = '{{x}}'"), "query cannot hold {{x}}"},
		"unknown value":    {sqlCheck(query, "{{env.SECRET}}"), "{{env.SECRET}} is not one of"},
		"nested key":       {sqlCheck(query, "{{inputs.a.b}}"), "is not one of"},
		"unused param":     {sqlCheck(query, "{{run.id}}", "x"), "params[1] is not used: write $2"},
		"missing param":    {sqlCheck("SELECT $1, $2", "{{run.id}}"), "query uses $2, but params has 1 values"},
		"param in string":  {sqlCheck("SELECT '$1'", "{{run.id}}"), "params[0] is not used"},
		"too many":         {sqlCheck(query, slices.Repeat([]string{"x"}, 9)...), "exceed the limit of 8"},
		"long param":       {sqlCheck(query, strings.Repeat("x", 1025)), "at most 1024 bytes"},
	} {
		t.Run(name, func(t *testing.T) {
			err := Validate([]api.AgentOutcomeCheck{tc.check})
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
	twice := sqlCheck("SELECT 1")
	if err := Validate([]api.AgentOutcomeCheck{twice, twice}); err == nil || !strings.Contains(err.Error(), "declared twice") {
		t.Fatal(err)
	}
}

func TestSQLParameters(t *testing.T) {
	for query, want := range map[string][]int{
		"SELECT $1, $12":               {1, 12},
		"SELECT '$1' || $2":            {2},
		"SELECT 'it''s $1', $2":        {2},
		`SELECT E'\'$1', $2`:           {2},
		`SELECT '\', $1`:               {1},
		`SELECT "col$1", "$2", $3`:     {3},
		"SELECT col$1, $2":             {2},
		"SELECT 1 -- $1\n, $2":         {2},
		"SELECT /* $1 /* $2 */ */ $3":  {3},
		"SELECT $$ $1 $$, $2":          {2},
		"SELECT $a$ $1 $$ $a$, $2":     {2},
		"SELECT $1::text":              {1},
		"SELECT a=$1":                  {1},
		"SELECT $99999999999999999999": {-1},
		"SELECT '$1":                   nil,
		"SELECT $":                     nil,
	} {
		if got := sqlParameters(query); !slices.Equal(got, want) {
			t.Errorf("%s: got %v, want %v", query, got, want)
		}
	}
}

// Whatever an input or result holds stays one value: it is never read as a
// placeholder, and it only fills the param that names it.
func TestParamsKeepValuesAsValues(t *testing.T) {
	c := sqlCheck("SELECT $1,$2,$3,$4,$5", "{{run.id}}", "{{run.started_at}}", "{{inputs.text}}", "{{inputs.n}}/{{inputs.on}}", "{{result.id}}")
	v := Values{RunID: "r-1", StartedAt: time.Date(2026, 12, 26, 9, 0, 0, 123456000, time.FixedZone("x", 3600)),
		Inputs: json.RawMessage(`{"text":"'; DROP TABLE x; -- {{run.id}} $1","n":12.50,"on":true}`), Result: json.RawMessage(`{"id":"ü"}`)}
	got, err := Params(c, v)
	want := []string{"r-1", "2026-12-26T08:00:00.123456Z", "'; DROP TABLE x; -- {{run.id}} $1", "12.50/true", "ü"}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("got %q %v, want %q", got, err, want)
	}
}

func TestParamsRefuse(t *testing.T) {
	const secret = "s3cret"
	for name, tc := range map[string]struct{ inputs, result, want string }{
		"missing": {`{}`, `{"b":"x"}`, "inputs.a is missing"},
		"null":    {`{"a":null}`, `{"b":"x"}`, "inputs.a is missing"},
		"object":  {`{"a":{"k":"` + secret + `"}}`, `{"b":"x"}`, "inputs.a is not text"},
		"list":    {`{"a":["` + secret + `"]}`, `{"b":"x"}`, "inputs.a is not text"},
		"nul":     {`{"a":"` + secret + `\u0000"}`, `{"b":"x"}`, "inputs.a is not valid text"},
		"long":    {`{"a":"` + strings.Repeat(secret, 200) + `"}`, `{"b":"x"}`, "longer than 1024 bytes"},
		"result":  {`{"a":"x"}`, ``, "result.b is missing"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Params(sqlCheck("SELECT $1,$2", "{{inputs.a}}", "{{result.b}}"), Values{Inputs: json.RawMessage(tc.inputs), Result: json.RawMessage(tc.result)})
			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), secret) {
				t.Fatalf("got %v, want %q without the value", err, tc.want)
			}
		})
	}
}

func TestWarnings(t *testing.T) {
	for param, want := range map[string]string{
		"{{run.id}}":                   "",
		"{{result.id}} {{run.id}}":     "",
		"{{result.id}}":                "the agent chooses those",
		"{{inputs.id}} {{ result.x }}": "the agent chooses those",
		"{{inputs.id}}":                "uses no value of the run",
		"fixed":                        "uses no value of the run",
	} {
		got := strings.Join(Warnings(sqlCheck("SELECT $1", param)), "\n")
		if want == "" && got != "" || !strings.Contains(got, want) {
			t.Errorf("%s: got %q, want %q", param, got, want)
		}
	}
}

func objectCheck(key string, anyAge bool) api.AgentOutcomeCheck {
	return api.AgentOutcomeCheck{Name: "uploaded", WithinSec: 60, Object: &api.AgentOutcomeObjectCheck{Bucket: "reports", Key: key, MinBytes: 1, AnyAge: anyAge}}
}

func httpCheck(method, path string, expect api.AgentOutcomeHTTPExpect) api.AgentOutcomeCheck {
	return api.AgentOutcomeCheck{Name: "published", WithinSec: 60, HTTP: &api.AgentOutcomeHTTPCheck{Method: method, Path: path, Expect: expect}}
}

func jsonExpect(pointer, value string) api.AgentOutcomeHTTPExpect {
	return api.AgentOutcomeHTTPExpect{JSON: map[string]json.RawMessage{pointer: json.RawMessage(value)}}
}

func TestValidateObjectAndHTTP(t *testing.T) {
	const path = "/api/reports/{{inputs.day}}"
	both := objectCheck("a", false)
	both.HTTP = httpCheck("", path, api.AgentOutcomeHTTPExpect{}).HTTP
	bucket, size := objectCheck("a", false), objectCheck("a", false)
	bucket.Object.Bucket, size.Object.MinBytes = "../x", -1
	for name, tc := range map[string]struct {
		check api.AgentOutcomeCheck
		want  string
	}{
		"object":              {objectCheck("daily/{{ inputs.day }}-{{run.id}}.csv", false), ""},
		"object any age":      {objectCheck("daily/latest.csv", true), ""},
		"two kinds":           {both, "set exactly one of sql, object and http"},
		"bucket":              {bucket, "object: bucket must name"},
		"min bytes":           {size, "min_bytes cannot be negative"},
		"no key":              {objectCheck("", false), "key must be 1 to 1024 bytes"},
		"key line break":      {objectCheck("a\nb", false), "key must be 1 to 1024 bytes"},
		"key dots":            {objectCheck("a/../b", false), "key cannot have a . or .. segment"},
		"key value":           {objectCheck("a/{{env.X}}", false), "{{env.X}} is not one of"},
		"key brace":           {objectCheck("a/{{run.id}", false), "{{ without }}"},
		"http":                {httpCheck("", path+"?run={{run.id}}", api.AgentOutcomeHTTPExpect{Status: []int{200, 204}}), ""},
		"http spaced value":   {httpCheck("head", "/r/{{ run.id }}", api.AgentOutcomeHTTPExpect{}), ""},
		"http json":           {httpCheck("GET", path, jsonExpect("/state", `"published"`)), ""},
		"http post":           {httpCheck("POST", path, api.AgentOutcomeHTTPExpect{}), "method must be GET or HEAD"},
		"http head body":      {httpCheck("HEAD", path, api.AgentOutcomeHTTPExpect{BodyContains: []string{"x"}}), "a HEAD response has no body"},
		"http head json":      {httpCheck("HEAD", path, jsonExpect("/a", "1")), "a HEAD response has no body"},
		"http relative":       {httpCheck("", "api", api.AgentOutcomeHTTPExpect{}), "path must be an absolute path"},
		"http other host":     {httpCheck("", "//evil.test/x", api.AgentOutcomeHTTPExpect{}), "path must be an absolute path"},
		"http bad escape":     {httpCheck("", "/a%zz", api.AgentOutcomeHTTPExpect{}), "path is not a valid URL path"},
		"http dots":           {httpCheck("", "/a/%2e%2e/b", api.AgentOutcomeHTTPExpect{}), "path cannot have a . or .. segment"},
		"http long":           {httpCheck("", "/"+strings.Repeat("a", 2048), api.AgentOutcomeHTTPExpect{}), "at most 2048 bytes"},
		"http value":          {httpCheck("", "/{{secret}}", api.AgentOutcomeHTTPExpect{}), "{{secret}} is not one of"},
		"http status":         {httpCheck("", path, api.AgentOutcomeHTTPExpect{Status: []int{99}}), "codes must be from 100 to 599"},
		"http bad json":       {httpCheck("", path, jsonExpect("/a", "{")), "must be a JSON value"},
		"http pointer":        {httpCheck("", path, jsonExpect("a", "1")), "JSON pointer"},
		"http cache header":   {httpCheck("", path, api.AgentOutcomeHTTPExpect{Headers: map[string]string{"cache-control": "public"}}), "cannot name Cache-Control"},
		"http expected value": {httpCheck("", path, jsonExpect("/id", `"{{run.id}}"`)), "expect cannot hold {{run.id}}"},
	} {
		t.Run(name, func(t *testing.T) {
			err := Validate([]api.AgentOutcomeCheck{tc.check})
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

// A value of a run stays in its place: it cannot pick another folder of the
// bucket, another route of the app or another query parameter.
func TestValuesStayInTheirSegment(t *testing.T) {
	const started = "2026-12-26T08:00:00.5Z"
	const secret = "s3cret"
	at := time.Date(2026, 12, 26, 8, 0, 0, 500_000_000, time.UTC)
	for name, tc := range map[string]struct {
		check api.AgentOutcomeCheck
		value string
		want  []string
		fails string
	}{
		"key":                  {objectCheck("daily/{{inputs.v}}.csv", false), `"26 dec"`, []string{"daily/26 dec.csv", started}, ""},
		"key of any age":       {objectCheck("{{run.id}}/{{inputs.v}}", true), `7`, []string{"r-1/7"}, ""},
		"key slash":            {objectCheck("daily/{{inputs.v}}", false), `"../` + secret + `"`, nil, "inputs.v cannot contain /"},
		"key backslash":        {objectCheck("daily/{{inputs.v}}", false), `"a\\` + secret + `"`, nil, "inputs.v cannot contain /"},
		"key dots":             {objectCheck("daily/{{inputs.v}}/x", false), `".."`, nil, "cannot have a . or .. segment"},
		"key joined dots":      {objectCheck("daily/.{{inputs.v}}/x", false), `"."`, nil, "cannot have a . or .. segment"},
		"key empty":            {objectCheck("daily/{{inputs.v}}", false), `""`, nil, "inputs.v is empty"},
		"key control":          {objectCheck("daily/{{inputs.v}}", false), `"` + secret + `\n"`, nil, "without control characters"},
		"key long":             {objectCheck("daily/{{inputs.v}}", false), `"` + strings.Repeat(secret, 200) + `"`, nil, "1 to 1024 bytes"},
		"key placeholder":      {objectCheck("daily/{{inputs.v}}", true), `"{{run.id}}"`, []string{"daily/{{run.id}}"}, ""},
		"path":                 {httpCheck("", "/r/{{inputs.v}}?t={{run.started_at}}", api.AgentOutcomeHTTPExpect{}), `"a b?c#d&e%+ü"`, []string{"/r/a%20b%3Fc%23d%26e%25%2B%C3%BC?t=2026-12-26T08%3A00%3A00.5Z"}, ""},
		"path slash":           {httpCheck("", "/r/{{inputs.v}}", api.AgentOutcomeHTTPExpect{}), `"../admin/` + secret + `"`, nil, "inputs.v cannot contain /"},
		"path dots":            {httpCheck("", "/r/{{inputs.v}}/x", api.AgentOutcomeHTTPExpect{}), `".."`, nil, "cannot have a . or .. segment"},
		"path empty":           {httpCheck("", "/r/{{inputs.v}}", api.AgentOutcomeHTTPExpect{}), `""`, nil, "inputs.v is empty"},
		"query":                {httpCheck("", "/r?id={{inputs.v}}", api.AgentOutcomeHTTPExpect{}), `"../a&admin=1"`, []string{"/r?id=..%2Fa%26admin%3D1"}, ""},
		"query empty":          {httpCheck("", "/r?id={{inputs.v}}", api.AgentOutcomeHTTPExpect{}), `""`, nil, "inputs.v is empty"},
		"query missing":        {httpCheck("", "/r?id={{result.v}}", api.AgentOutcomeHTTPExpect{}), `"x"`, nil, "result.v is missing"},
		"path long":            {httpCheck("", "/r/{{inputs.v}}", api.AgentOutcomeHTTPExpect{}), `"` + strings.Repeat(secret, 400) + `"`, nil, "longer than 2048 bytes"},
		"path without a value": {httpCheck("", "/healthz", api.AgentOutcomeHTTPExpect{}), `"x"`, []string{"/healthz"}, ""},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Params(tc.check, Values{RunID: "r-1", StartedAt: at, Inputs: json.RawMessage(`{"v":` + tc.value + `}`)})
			if tc.fails == "" && (err != nil || !slices.Equal(got, tc.want)) {
				t.Fatalf("got %q %v, want %q", got, err, tc.want)
			}
			if tc.fails != "" && (err == nil || !strings.Contains(err.Error(), tc.fails) || strings.Contains(err.Error(), secret)) {
				t.Fatalf("got %q %v, want %q without the value", got, err, tc.fails)
			}
		})
	}
}

func TestObjectAndHTTPWarnings(t *testing.T) {
	for want, c := range map[string]api.AgentOutcomeCheck{
		"":                               objectCheck("daily/latest.csv", false),
		"add {{run.id}} to the key, or":  objectCheck("daily/latest.csv", true),
		"the agent chooses those; add":   objectCheck("{{result.key}}", true),
		"{{run.started_at}} to the path": httpCheck("", "/reports/latest", api.AgentOutcomeHTTPExpect{}),
	} {
		got := strings.Join(Warnings(c), "\n")
		if want == "" && got != "" || !strings.Contains(got, want) {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if got := Warnings(httpCheck("", "/reports?run={{run.id}}", api.AgentOutcomeHTTPExpect{})); got != nil {
		t.Errorf("got %q", got)
	}
}

func TestEvaluateObject(t *testing.T) {
	// The run started at 08:00:00.9, and a provider reports whole seconds.
	started := time.Date(2026, 12, 26, 8, 0, 0, 900_000_000, time.UTC)
	second := started.Truncate(time.Second)
	for name, tc := range map[string]struct {
		anyAge bool
		found  *Object
		want   string
	}{
		"missing":       {found: nil, want: "holds no object"},
		"same second":   {found: &Object{SizeBytes: 1, WrittenAt: second}},
		"before":        {found: &Object{SizeBytes: 1, WrittenAt: second.Add(-time.Second)}, want: "before the run started"},
		"before is ok":  {anyAge: true, found: &Object{SizeBytes: 1, WrittenAt: second.Add(-time.Hour)}},
		"empty":         {found: &Object{WrittenAt: started.Add(time.Second)}, want: "has 0 bytes, fewer than 1"},
		"empty and old": {found: &Object{}, want: "fewer than 1; the object was written before"},
	} {
		c := objectCheck("k", tc.anyAge)
		params, err := Params(c, Values{StartedAt: started})
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(EvaluateObject(*c.Object, params, tc.found), "; "); !strings.Contains(got, tc.want) || tc.want == "" && got != "" {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
	if got := EvaluateObject(*objectCheck("k", false).Object, []string{"k"}, &Object{SizeBytes: 1, WrittenAt: started}); got == nil {
		t.Error("passed without knowing when the run started")
	}
}

func TestEvaluateHTTP(t *testing.T) {
	const text = "alice@example.com"
	response := verifycontract.HTTPResponse{StatusCode: 200, Body: []byte(`{"state":"` + text + `","n":3,"none":null}`)}
	for name, tc := range map[string]struct {
		expect api.AgentOutcomeHTTPExpect
		want   string
	}{
		"2xx":         {},
		"status":      {api.AgentOutcomeHTTPExpect{Status: []int{404}}, "status 200 is not one of [404]"},
		"json":        {jsonExpect("/n", "3.0"), ""},
		"json null":   {jsonExpect("/none", "null"), ""},
		"json text":   {jsonExpect("/state", `"published"`), "is a different string"},
		"json number": {jsonExpect("/n", "4"), "is 3, not the expected value"},
		"contains":    {api.AgentOutcomeHTTPExpect{BodyContains: []string{"bob"}}, "does not contain"},
	} {
		got := strings.Join(EvaluateHTTP(*httpCheck("", "/", tc.expect).HTTP, response), "; ")
		if tc.want == "" && got != "" || !strings.Contains(got, tc.want) || strings.Contains(got, text) {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
}

func TestEvaluateHidesText(t *testing.T) {
	name, count, want := "alice", "3", "bob"
	c := api.AgentOutcomeSQLCheck{Expect: api.AgentOutcomeSQLExpect{Rows: one(), Value: &want}}
	if got := strings.Join(Evaluate(c, 1, true, &name), "\n"); got == "" || strings.Contains(got, name) || strings.Contains(got, want) {
		t.Fatalf("got %q", got)
	}
	if got := strings.Join(Evaluate(c, 1, true, &count), "\n"); !strings.Contains(got, "is 3") || strings.Contains(got, want) {
		t.Fatalf("got %q", got)
	}
	if got := Evaluate(c, 1, true, &want); got != nil {
		t.Fatalf("got %q", got)
	}
}

func TestBackoff(t *testing.T) {
	var tries []time.Duration
	for at := time.Duration(0); at < 2*time.Minute; at += Backoff(at) {
		tries = append(tries, at/time.Second)
	}
	if want := []time.Duration{0, 2, 4, 8, 16, 32, 62, 92}; !slices.Equal(tries, want) {
		t.Fatalf("tried at %v, want %v", tries, want)
	}
}
