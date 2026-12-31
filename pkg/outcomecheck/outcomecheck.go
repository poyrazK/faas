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
	set := 0
	for _, given := range []bool{c.SQL != nil, c.Object != nil, c.HTTP != nil} {
		if given {
			set++
		}
	}
	if set != 1 {
		return errors.New("set exactly one of sql, object and http")
	}
	var err error
	switch {
	case c.SQL != nil:
		err = validateSQL(*c.SQL)
	case c.Object != nil:
		err = validateObject(*c.Object)
	case c.HTTP != nil:
		err = validateHTTP(*c.HTTP)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", c.Kind(), err)
	}
	return nil
}

// checkReferences refuses anything in double braces that names no value of a
// run.
func checkReferences(text string) error {
	for _, found := range placeholder.FindAllString(text, -1) {
		if !reference.MatchString(found) {
			return fmt.Errorf("%s is not one of %s", found, referenceHelp)
		}
	}
	return nil
}

// sample is a key or path with every value of a run replaced by x, which is
// what its fixed part must allow. A {{ left over is a mistyped value.
func sample(text string) (string, error) {
	if err := checkReferences(text); err != nil {
		return "", err
	}
	out := placeholder.ReplaceAllString(text, "x")
	if strings.Contains(out, "{{") {
		return "", fmt.Errorf("{{ without }}: write %s", referenceHelp)
	}
	return out, nil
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
		if err := checkReferences(p); err != nil {
			return fmt.Errorf("params[%d]: %w", i, err)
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
	var texts []string
	add := "add {{run.started_at}} or {{run.id}}"
	switch {
	case c.SQL != nil:
		texts = c.SQL.Params
	case c.Object != nil && !c.Object.AnyAge:
		return nil // it must have been written after the run started
	case c.Object != nil:
		texts, add = []string{c.Object.Key}, "add {{run.id}} to the key, or remove any_age"
	case c.HTTP != nil:
		texts, add = []string{c.HTTP.Path}, "add {{run.id}} or {{run.started_at}} to the path"
	}
	var run, result bool
	for _, text := range texts {
		for _, found := range placeholder.FindAllString(text, -1) {
			if m := reference.FindStringSubmatch(found); m != nil {
				run, result = run || m[1] != "", result || m[2] == "result"
			}
		}
	}
	switch {
	case run:
		return nil
	case result:
		return []string{"only values of result.json tie this check to the run, and the agent chooses those; " + add}
	}
	return []string{"this check uses no value of the run, so what an earlier run wrote could pass it; " + add}
}

// Values are what a run offers its checks.
type Values struct {
	RunID     string
	StartedAt time.Time
	// Inputs and Result are JSON objects; a run without one leaves it empty.
	Inputs json.RawMessage
	Result json.RawMessage
}

// Params are the run's values as the check uses them: the params of a
// statement; the key of an object and, unless its age does not matter, the
// time the run started; or the path of a request. The error is a sentence
// for the owner that holds no value.
func Params(c api.AgentOutcomeCheck, v Values) ([]string, error) {
	r := run{v: v, fields: map[string]map[string]json.RawMessage{"inputs": object(v.Inputs), "result": object(v.Result)}}
	switch {
	case c.SQL != nil:
		return sqlParams(*c.SQL, r)
	case c.Object != nil:
		return objectParams(*c.Object, r)
	case c.HTTP != nil:
		return httpParams(*c.HTTP, r)
	}
	return nil, nil
}

func sqlParams(c api.AgentOutcomeSQLCheck, r run) ([]string, error) {
	out := make([]string, len(c.Params))
	for i, p := range c.Params {
		var err error
		if out[i], err = r.fill(p, func(value string) (string, error) { return value, nil }); err != nil {
			return nil, err
		}
		if len(out[i]) > api.AgentOutcomeCheckParamMaxBytes {
			return nil, fmt.Errorf("params[%d] is longer than %d bytes with the run's values", i, api.AgentOutcomeCheckParamMaxBytes)
		}
	}
	return out, nil
}

// run is Values with the inputs and the result decoded.
type run struct {
	v      Values
	fields map[string]map[string]json.RawMessage
}

// fill puts the run's values into text. place turns each value into what
// stands in the text, or says why the value cannot. A value is never read as
// a placeholder itself.
func (r run) fill(text string, place func(value string) (string, error)) (string, error) {
	var failed error
	out := placeholder.ReplaceAllStringFunc(text, func(found string) string {
		m := reference.FindStringSubmatch(found)
		if m == nil {
			failed = fmt.Errorf("%s names no value of a run", found)
			return ""
		}
		name, value, err := "run."+m[1], "", error(nil)
		switch m[1] {
		case "id":
			value = r.v.RunID
		case "started_at":
			value = startedAt(r.v)
		default:
			name = m[2] + "." + m[3]
			value, err = scalar(r.fields[m[2]][m[3]])
		}
		if err == nil {
			value, err = place(value)
		}
		if err != nil {
			failed = fmt.Errorf("%s %w", name, err)
		}
		return value
	})
	if failed != nil {
		return "", failed
	}
	return out, nil
}

func startedAt(v Values) string { return v.StartedAt.UTC().Format(time.RFC3339Nano) }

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

// Evaluate returns why the result of an SQL check does not hold; nil when it does. It quotes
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
