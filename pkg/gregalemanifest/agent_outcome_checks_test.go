// adr: 20261225110748
package gregalemanifest

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

const outcomeManifest = `
schema_version: 1
agents:
  - name: nightly
    harness: { preset: codex }
    prompt: agents/nightly.md
    outcome_checks:
%s`

func outcomeAgent(t *testing.T, plan api.Plan, checks string) (*AgentConfig, error) {
	t.Helper()
	m, err := ParseBytes([]byte(fmt.Sprintf(outcomeManifest, checks)))
	if err != nil {
		return nil, err
	}
	return &m.Agents[0], m.ValidateForPlan(plan)
}

func TestAgentOutcomeChecks(t *testing.T) {
	agent, err := outcomeAgent(t, api.PlanPro, `
      - name: written
        sql:
          database: main
          query: SELECT 1 FROM invoices WHERE created_at >= $1
          params: ["{{run.started_at}}"]
          expect: { rows: 1 }
        within: 2m
      - name: total
        advisory: true
        sql: { database: main, query: "SELECT count(*) FROM invoices", expect: { value: "3" } }
`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := agent.AgentOutcomeChecks()
	if err != nil || len(got) != 2 {
		t.Fatalf("checks %+v %v", got, err)
	}
	if c := got[0]; c.WithinSec != 120 || c.Advisory || *c.SQL.Expect.Rows != 1 || c.SQL.Params[0] != "{{run.started_at}}" {
		t.Errorf("first %+v", c)
	}
	if c := got[1]; c.WithinSec != api.AgentOutcomeCheckWithinDefaultSec || !c.Advisory || *c.SQL.Expect.Value != "3" {
		t.Errorf("second %+v", c)
	}
}

func TestAgentOutcomeChecksRefuse(t *testing.T) {
	const good = "\n      - { name: a%d, sql: { database: main, query: SELECT 1, expect: { rows: 1 } } }"
	four := ""
	for i := range 4 {
		four += fmt.Sprintf(good, i)
	}
	for name, tc := range map[string]struct {
		plan         api.Plan
		checks, want string
	}{
		"free plan":        {api.PlanFree, fmt.Sprintf(good, 0), "plan's limit of 0"},
		"too many":         {api.PlanHobby, four, "4 exceed the hobby plan's limit of 3"},
		"no kind":          {api.PlanPro, "\n      - { name: a }", "outcome_checks.a: set exactly one of sql, object and http"},
		"value in query":   {api.PlanPro, "\n      - { name: a, sql: { database: main, query: \"SELECT '{{run.id}}'\", expect: { rows: 1 } } }", "put it in params"},
		"a long wait":      {api.PlanPro, "\n      - { name: a, within: 16m, sql: { database: main, query: SELECT 1, expect: { rows: 1 } } }", "within must be from 1s to 15m0s"},
		"not a duration":   {api.PlanPro, "\n      - { name: a, within: soon, sql: { database: main, query: SELECT 1, expect: { rows: 1 } } }", `outcome_checks[0].within "soon"`},
		"part of a second": {api.PlanPro, "\n      - { name: a, within: 1500ms, sql: { database: main, query: SELECT 1, expect: { rows: 1 } } }", "whole seconds"},
		"twice":            {api.PlanPro, fmt.Sprintf(good, 0) + fmt.Sprintf(good, 0), `outcome_checks: "a0" is declared twice`},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := outcomeAgent(t, tc.plan, tc.checks); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestObjectAndHTTPOutcomeChecks(t *testing.T) {
	agent, err := outcomeAgent(t, api.PlanPro, `
      - name: uploaded
        object: { bucket: reports, key: "daily/{{inputs.date}}.csv", min_bytes: 1 }
      - name: published
        http:
          path: "/api/reports/{{inputs.date}}"
          expect: { status: 200, headers: { content-type: json }, json: { /state: published, /totals: { 2026: [1, 2.5] } } }
      - name: listed
        http: { method: HEAD, path: /reports, expect: { status: [200, 304] } }
`)
	if err != nil {
		t.Fatal(err)
	}
	got, err := agent.AgentOutcomeChecks()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	const want = `[{"name":"uploaded","within_sec":60,"object":{"bucket":"reports","key":"daily/{{inputs.date}}.csv","min_bytes":1}},` +
		`{"name":"published","within_sec":60,"http":{"path":"/api/reports/{{inputs.date}}","expect":{"status":[200],"headers":{"content-type":"json"},"json":{"/state":"published","/totals":{"2026":[1,2.5]}}}}},` +
		`{"name":"listed","within_sec":60,"http":{"method":"HEAD","path":"/reports","expect":{"status":[200,304]}}}]`
	if string(raw) != want {
		t.Errorf("got  %s\nwant %s", raw, want)
	}
	if got[0].Kind() != api.AgentOutcomeCheckObject || got[1].Kind() != api.AgentOutcomeCheckHTTP {
		t.Errorf("kinds %s, %s", got[0].Kind(), got[1].Kind())
	}
}

// The delivery writes these files only after the checks, so such a check
// could never hold.
func TestOutcomeCheckOfTheRunsOwnDelivery(t *testing.T) {
	for name, tc := range map[string]struct {
		deliver, key string
		refused      bool
	}{
		"default prefix": {"{ type: bucket, bucket: reports }", "agent-runs/{{ run.id }}/report.csv", true},
		"own prefix":     {"{ type: bucket, bucket: reports, prefix: out/ }", "out/{{run.id}}/report.csv", true},
		"another folder": {"{ type: bucket, bucket: reports, prefix: out/ }", "agent-runs/{{run.id}}/report.csv", false},
		"another bucket": {"{ type: bucket, bucket: archive }", "agent-runs/{{run.id}}/report.csv", false},
		"another run":    {"{ type: bucket, bucket: reports }", "agent-runs/{{inputs.run}}/report.csv", false},
	} {
		_, err := outcomeAgent(t, api.PlanPro, fmt.Sprintf("\n      - { name: a, object: { bucket: reports, key: %q } }\n    deliver: [%s]", tc.key, tc.deliver))
		if tc.refused != (err != nil && strings.Contains(err.Error(), "outcome_checks.a: the run's bucket delivery writes this object")) || !tc.refused && err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// An app without a process has no database or URL a check could read, but it
// can have buckets.
func TestAgentsOnlyOutcomeChecks(t *testing.T) {
	for check, refused := range map[string]bool{
		"sql: { database: main, query: SELECT 1, expect: { rows: 1 } }": true,
		"http: { path: / }":                       true,
		"object: { bucket: reports, key: a.csv }": false,
	} {
		m, err := ParseBytes([]byte("agents_only: true" + fmt.Sprintf(outcomeManifest, "\n      - { name: a, "+check+" }")))
		if err == nil {
			err = m.ValidateForPlan(api.PlanPro)
		}
		if refused != errors.Is(err, ErrAgentsOnlyCheck) || !refused && err != nil {
			t.Errorf("%s: %v", check, err)
		}
	}
}
