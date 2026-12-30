// adr: 20261225110748
package gregalemanifest

import (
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
		"no kind":          {api.PlanPro, "\n      - { name: a }", "outcome_checks.a: sql is required"},
		"value in query":   {api.PlanPro, "\n      - { name: a, sql: { database: main, query: \"SELECT '{{run.id}}'\", expect: { rows: 1 } } }", "put it in params"},
		"a long wait":      {api.PlanPro, "\n      - { name: a, within: 16m, sql: { database: main, query: SELECT 1, expect: { rows: 1 } } }", "within must be from 1s to 15m0s"},
		"not a duration":   {api.PlanPro, "\n      - { name: a, within: soon, sql: { database: main, query: SELECT 1, expect: { rows: 1 } } }", `outcome_checks[0].within "soon"`},
		"part of a second": {api.PlanPro, "\n      - { name: a, within: 1500ms, sql: { database: main, query: SELECT 1, expect: { rows: 1 } } }", "whole seconds"},
		"twice":            {api.PlanPro, fmt.Sprintf(good, 0) + fmt.Sprintf(good, 0), `outcome_checks: "a0" is declared twice`},
		"object, not yet":  {api.PlanPro, "\n      - { name: a, object: { bucket: reports, key: x } }", "object"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := outcomeAgent(t, tc.plan, tc.checks); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

// An app without a process has no database a check could read.
func TestAgentsOnlyRefusesSQLChecks(t *testing.T) {
	m, err := ParseBytes([]byte("agents_only: true" + fmt.Sprintf(outcomeManifest, "\n      - { name: a, sql: { database: main, query: SELECT 1, expect: { rows: 1 } } }")))
	if err == nil {
		err = m.ValidateForPlan(api.PlanPro)
	}
	if err == nil || !strings.Contains(err.Error(), "an app without a process has none") {
		t.Fatal(err)
	}
}
