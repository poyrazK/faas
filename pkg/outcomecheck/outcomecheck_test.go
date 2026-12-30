// adr: 20261225110748
package outcomecheck

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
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
		"no sql":           {change(func(c *api.AgentOutcomeCheck) { c.SQL = nil }), "sql is required"},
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
