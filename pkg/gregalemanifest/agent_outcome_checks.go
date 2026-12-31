package gregalemanifest

import (
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/outcomecheck"
)

// AgentOutcomeCheckConfig is what must be true after a run for it to succeed
// (ADR-20261225110748 §1). Gregale checks it itself, once the agent finished.
type AgentOutcomeCheckConfig struct {
	Name string `yaml:"name"`
	// Advisory reports the check without changing how the run ends.
	Advisory bool `yaml:"advisory,omitempty"`
	// Within is how long after the agent finished the check may take to hold,
	// as a Go duration; empty is one minute.
	Within string               `yaml:"within,omitempty"`
	SQL    *AgentSQLCheckConfig `yaml:"sql,omitempty"`
}

// AgentSQLCheckConfig is one read-only statement against a database bound to
// the app. Only Params may use a value of the run; the statement takes them
// as $1, $2, ...
type AgentSQLCheckConfig struct {
	Database string               `yaml:"database"`
	Query    string               `yaml:"query"`
	Params   []string             `yaml:"params,omitempty"`
	Expect   AgentSQLExpectConfig `yaml:"expect"`
}

// AgentSQLExpectConfig asserts on the row count, or on the first column of the
// first row in PostgreSQL's text form.
type AgentSQLExpectConfig struct {
	Rows  *int    `yaml:"rows,omitempty"`
	Value *string `yaml:"value,omitempty"`
	Null  bool    `yaml:"null,omitempty"`
}

// AgentOutcomeChecks are the checks as a version keeps them.
func (a *AgentConfig) AgentOutcomeChecks() ([]api.AgentOutcomeCheck, error) {
	var out []api.AgentOutcomeCheck
	for i, c := range a.OutcomeChecks {
		check := api.AgentOutcomeCheck{Name: c.Name, Advisory: c.Advisory, WithinSec: api.AgentOutcomeCheckWithinDefaultSec}
		if c.Within != "" {
			within, err := time.ParseDuration(c.Within)
			if err != nil || within%time.Second != 0 {
				return nil, fmt.Errorf("outcome_checks[%d].within %q must be a duration in whole seconds, such as 90s or 5m", i, c.Within)
			}
			check.WithinSec = int(within / time.Second)
		}
		if c.SQL != nil {
			check.SQL = &api.AgentOutcomeSQLCheck{Database: c.SQL.Database, Query: c.SQL.Query, Params: c.SQL.Params,
				Expect: api.AgentOutcomeSQLExpect(c.SQL.Expect)}
		}
		out = append(out, check)
	}
	if err := outcomecheck.Validate(out); err != nil {
		return nil, fmt.Errorf("outcome_checks%w", err)
	}
	return out, nil
}

func (a *AgentConfig) validateOutcomeChecks(plan api.Plan) error {
	limit := api.AgentOutcomeChecksMax[plan.PlanIndex()]
	if n := len(a.OutcomeChecks); n > limit {
		return fmt.Errorf("outcome_checks: %d exceed the %s plan's limit of %d per agent", n, plan, limit)
	}
	_, err := a.AgentOutcomeChecks()
	return err
}

// errAgentsOnlySQLCheck: an app without a process has no database bindings.
var errAgentsOnlySQLCheck = errors.New("agents_only: an sql outcome check reads a database bound to the app, and an app without a process has none; remove the check, or remove agents_only")
