package gregalemanifest

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/outcomecheck"
	"github.com/onebox-faas/faas/pkg/verifycontract"
)

// AgentOutcomeCheckConfig is what must be true after a run for it to succeed
// (ADR-20261225110748 §1). Gregale checks it itself, once the agent finished.
// Exactly one of SQL, Object and HTTP is set.
type AgentOutcomeCheckConfig struct {
	Name string `yaml:"name"`
	// Advisory reports the check without changing how the run ends.
	Advisory bool `yaml:"advisory,omitempty"`
	// Within is how long after the agent finished the check may take to hold,
	// as a Go duration; empty is one minute.
	Within string                  `yaml:"within,omitempty"`
	SQL    *AgentSQLCheckConfig    `yaml:"sql,omitempty"`
	Object *AgentObjectCheckConfig `yaml:"object,omitempty"`
	HTTP   *AgentHTTPCheckConfig   `yaml:"http,omitempty"`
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

// AgentObjectCheckConfig requires an object in one of the app's buckets,
// written after the run started unless AnyAge is set. Key may use values of
// the run.
type AgentObjectCheckConfig struct {
	Bucket   string `yaml:"bucket"`
	Key      string `yaml:"key"`
	MinBytes int64  `yaml:"min_bytes,omitempty"`
	AnyAge   bool   `yaml:"any_age,omitempty"`
}

// AgentHTTPCheckConfig is one GET or HEAD request to the app's released
// deployment. Path may use values of the run.
type AgentHTTPCheckConfig struct {
	Method string                `yaml:"method,omitempty"`
	Path   string                `yaml:"path"`
	Expect AgentHTTPExpectConfig `yaml:"expect,omitempty"`
}

// AgentHTTPExpectConfig asserts on the response as gregale.verify.yaml does;
// without Status it must be 2xx.
type AgentHTTPExpectConfig struct {
	Status       verifycontract.StatusSet `yaml:"status,omitempty"`
	Headers      map[string]string        `yaml:"headers,omitempty"`
	BodyContains []string                 `yaml:"body_contains,omitempty"`
	JSON         map[string]any           `yaml:"json,omitempty"`
}

func (c AgentHTTPCheckConfig) check() (*api.AgentOutcomeHTTPCheck, error) {
	expect := api.AgentOutcomeHTTPExpect{Status: c.Expect.Status, Headers: c.Expect.Headers, BodyContains: c.Expect.BodyContains}
	for pointer, value := range c.Expect.JSON {
		raw, err := json.Marshal(verifycontract.JSONCompatible(value))
		if err != nil {
			return nil, fmt.Errorf("http.expect.json %q: %w", pointer, err)
		}
		if expect.JSON == nil {
			expect.JSON = map[string]json.RawMessage{}
		}
		expect.JSON[pointer] = raw
	}
	return &api.AgentOutcomeHTTPCheck{Method: c.Method, Path: c.Path, Expect: expect}, nil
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
		if c.Object != nil {
			check.Object = (*api.AgentOutcomeObjectCheck)(c.Object)
		}
		if c.HTTP != nil {
			http, err := c.HTTP.check()
			if err != nil {
				return nil, fmt.Errorf("outcome_checks.%s: %w", c.Name, err)
			}
			check.HTTP = http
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
	checks, err := a.AgentOutcomeChecks()
	if err != nil {
		return err
	}
	for _, c := range checks {
		if c.Object != nil && a.delivers(*c.Object) {
			return fmt.Errorf("outcome_checks.%s: the run's bucket delivery writes this object, and only after the checks hold; the delivery has a receipt, so remove the check", c.Name)
		}
	}
	return nil
}

// delivers reports whether only the run's own bucket delivery can write the
// object a check names.
func (a *AgentConfig) delivers(c api.AgentOutcomeObjectCheck) bool {
	for _, d := range a.Deliver {
		if d.Type == api.AgentDeliveryBucket && d.Bucket == c.Bucket &&
			outcomecheck.InRunFolder(c.Key, cmp.Or(d.Prefix, api.AgentDeliveryDefaultPrefix)) {
			return true
		}
	}
	return false
}

// ErrAgentsOnlyCheck: an app without a process has no database bindings and
// no URL.
var ErrAgentsOnlyCheck = errors.New("agents_only: an sql or http outcome check needs the app's database or URL, and an app without a process has neither; use an object check, or remove agents_only")
