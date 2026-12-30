// Package outcomecheck holds the rules of an agent's outcome checks
// (ADR-20261225110748): what a declared check may contain, how a run's values
// reach it, and how a check that does not hold yet is tried again. It reads
// no database.
package outcomecheck

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/verifycontract"
)

var (
	checkName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	// placeholder is anything in double braces; reference says which of them
	// name a value of the run.
	placeholder = regexp.MustCompile(`\{\{.*?\}\}`)
	reference   = regexp.MustCompile(`^\{\{\s*(?:run\.(id|started_at)|(inputs|result)\.([A-Za-z_][A-Za-z0-9_-]{0,63}))\s*\}\}$`)
)

const referenceHelp = "{{run.id}}, {{run.started_at}}, {{inputs.KEY}} or {{result.KEY}}"

// Validate checks the outcome checks one agent declares.
func Validate(checks []api.AgentOutcomeCheck) error {
	seen := map[string]bool{}
	for i, c := range checks {
		if !checkName.MatchString(c.Name) {
			return fmt.Errorf("[%d].name must be 1-63 characters of a-z, 0-9 and '-'", i)
		}
		if seen[c.Name] {
			return fmt.Errorf(": %q is declared twice", c.Name)
		}
		seen[c.Name] = true
		if err := validate(c); err != nil {
			return fmt.Errorf(".%s: %w", c.Name, err)
		}
	}
	return nil
}

func validate(c api.AgentOutcomeCheck) error {
	if c.WithinSec < 1 || c.WithinSec > api.AgentOutcomeCheckWithinMaxSec {
		return fmt.Errorf("within must be from 1s to %s", api.AgentOutcomeCheckWithinMaxSec*time.Second)
	}
	if c.SQL == nil {
		return errors.New("sql is required")
	}
	if err := validateSQL(*c.SQL); err != nil {
		return fmt.Errorf("sql: %w", err)
	}
	return nil
}

func validateSQL(c api.AgentOutcomeSQLCheck) error {
	if err := (verifycontract.SQLCheck{Database: c.Database, Query: c.Query, Expect: verifycontract.SQLExpect(c.Expect)}).Validate(); err != nil {
		return err
	}
	if !utf8.ValidString(c.Query) {
		return errors.New("query must be UTF-8 text")
	}
	if found := placeholder.FindString(c.Query); found != "" {
		return fmt.Errorf("query cannot hold %s: put it in params and write $1 in the query", found)
	}
	if len(c.Params) > api.AgentOutcomeCheckParamsMax {
		return fmt.Errorf("params: %d exceed the limit of %d", len(c.Params), api.AgentOutcomeCheckParamsMax)
	}
	for i, p := range c.Params {
		if len(p) > api.AgentOutcomeCheckParamMaxBytes || !utf8.ValidString(p) || strings.ContainsRune(p, 0) {
			return fmt.Errorf("params[%d] must be text of at most %d bytes without NUL", i, api.AgentOutcomeCheckParamMaxBytes)
		}
		for _, found := range placeholder.FindAllString(p, -1) {
			if !reference.MatchString(found) {
				return fmt.Errorf("params[%d]: %s is not one of %s", i, found, referenceHelp)
			}
		}
	}
	return validateParameters(c.Query, len(c.Params))
}

// validateParameters requires the statement to use every param and no other,
// which PostgreSQL would refuse at each run.
func validateParameters(query string, params int) error {
	used := sqlParameters(query)
	for _, n := range used {
		if n < 1 || n > params {
			return fmt.Errorf("query uses $%d, but params has %d values", n, params)
		}
	}
	for n := 1; n <= params; n++ {
		if !slices.Contains(used, n) {
			return fmt.Errorf("params[%d] is not used: write $%d in the query", n-1, n)
		}
	}
	return nil
}

// Warnings says how a check could hold without the run having done the work.
func Warnings(c api.AgentOutcomeCheck) []string {
	var run, result bool
	if c.SQL != nil {
		for _, p := range c.SQL.Params {
			for _, found := range placeholder.FindAllString(p, -1) {
				if m := reference.FindStringSubmatch(found); m != nil {
					run, result = run || m[1] != "", result || m[2] == "result"
				}
			}
		}
	}
	switch {
	case run:
		return nil
	case result:
		return []string{"only values of result.json tie this check to the run, and the agent chooses those; add {{run.started_at}} or {{run.id}}"}
	}
	return []string{"this check uses no value of the run, so what an earlier run wrote could pass it; add {{run.started_at}} or {{run.id}}"}
}

// Values are what a run offers its checks.
type Values struct {
	RunID     string
	StartedAt time.Time
	// Inputs and Result are JSON objects; a run without one leaves it empty.
	Inputs json.RawMessage
	Result json.RawMessage
}

// Params are the check's params with the run's values in place. The error is
// a sentence for the owner that holds no value.
func Params(c api.AgentOutcomeCheck, v Values) ([]string, error) {
	if c.SQL == nil {
		return nil, nil
	}
	objects := map[string]map[string]json.RawMessage{"inputs": object(v.Inputs), "result": object(v.Result)}
	out := make([]string, len(c.SQL.Params))
	for i, p := range c.SQL.Params {
		var failed error
		out[i] = placeholder.ReplaceAllStringFunc(p, func(found string) string {
			m := reference.FindStringSubmatch(found)
			switch {
			case m == nil:
				failed = fmt.Errorf("params[%d]: %s names no value of a run", i, found)
			case m[1] == "id":
				return v.RunID
			case m[1] == "started_at":
				return v.StartedAt.UTC().Format(time.RFC3339Nano)
			default:
				text, err := scalar(objects[m[2]][m[3]])
				if err != nil {
					failed = fmt.Errorf("%s.%s %w", m[2], m[3], err)
				}
				return text
			}
			return ""
		})
		if failed != nil {
			return nil, failed
		}
		if len(out[i]) > api.AgentOutcomeCheckParamMaxBytes {
			return nil, fmt.Errorf("params[%d] is longer than %d bytes with the run's values", i, api.AgentOutcomeCheckParamMaxBytes)
		}
	}
	return out, nil
}

func object(raw json.RawMessage) map[string]json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nil
	}
	return fields
}

// scalar is a JSON string, number or boolean as text.
func scalar(raw json.RawMessage) (string, error) {
	raw = bytes.TrimSpace(raw)
	switch {
	case len(raw) == 0 || bytes.Equal(raw, []byte("null")):
		return "", errors.New("is missing")
	case raw[0] == '{' || raw[0] == '[':
		return "", errors.New("is not text, a number or a boolean")
	case raw[0] != '"':
		return string(raw), nil
	}
	var text string
	if err := json.Unmarshal(raw, &text); err != nil || strings.ContainsRune(text, 0) {
		return "", errors.New("is not valid text")
	}
	return text, nil
}

// Evaluate returns why a result does not hold; nil when it does. It quotes
// row counts, numbers and booleans, never another value.
func Evaluate(c api.AgentOutcomeSQLCheck, rowCount int, hasFirst bool, first *string) []string {
	return verifycontract.EvaluateSQL(verifycontract.SQLExpect(c.Expect), rowCount, hasFirst, first)
}

// The wait between two tries grows with the time a check has been open, so
// a try that found the database busy does not slow the next ones down.
const (
	retryMin = 2 * time.Second
	retryMax = 30 * time.Second
)

// Backoff is the wait before a check that has been open for elapsed is tried
// again: at 2, 4, 8 and 16 seconds, and then every 30 seconds.
func Backoff(elapsed time.Duration) time.Duration { return min(max(elapsed, retryMin), retryMax) }
