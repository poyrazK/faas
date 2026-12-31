// adr: 20261231100000

package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// triggerFilterMaxDepth bounds how deep clauses may nest in a trigger filter.
const triggerFilterMaxDepth = 8

// triggerFilterPath is the path grammar pkg/sched evaluates: $ for the whole
// payload, .key for an object member and [n] for an array element.
var triggerFilterPath = regexp.MustCompile(`^\$(\.[^.\[\]\s]+|\[[0-9]{1,9}\])*$`)

// IsEmpty reports whether f holds no clause, so every record matches.
func (f *FilterCriteria) IsEmpty() bool {
	return f == nil || len(f.OR)+len(f.AND)+len(f.Payload) == 0
}

// Validate reports the first clause the scheduler could not evaluate. A
// filter that passes has an answer for every JSON record, so a typo fails
// the request instead of dead-lettering records (ADR-20261231100000).
func (f *FilterCriteria) Validate() error {
	if f.IsEmpty() {
		return errors.New("filter_criteria must declare at least one of $or, $and, payload")
	}
	for _, slot := range []struct {
		name    string
		clauses []FilterCriteriaClause
	}{{"$or", f.OR}, {"$and", f.AND}} {
		for i, c := range slot.clauses {
			if err := c.validate(fmt.Sprintf("filter_criteria.%s[%d]", slot.name, i), 1); err != nil {
				return err
			}
		}
	}
	for i, c := range f.Payload {
		if err := c.validatePayload(fmt.Sprintf("filter_criteria.payload[%d]", i)); err != nil {
			return err
		}
	}
	return nil
}

// validate checks a clause of $or or $and: a header comparison, a jsonpath
// comparison, or a group whose clauses must all match.
func (c FilterCriteriaClause) validate(at string, depth int) error {
	if len(c.Clauses) > 0 {
		return c.validateGroup(at, depth)
	}
	switch c.Op {
	case FilterCriteriaOpEq, FilterCriteriaOpNeq, FilterCriteriaOpExists:
		if c.Field == "" {
			return fmt.Errorf("%s requires non-empty field (op=%q compares a header; use op=jsonpath, or the payload list, for the payload)", at, c.Op)
		}
		if c.Path != "" {
			return fmt.Errorf("%s sets path, but op=%q compares the header %q", at, c.Op, c.Field)
		}
		if c.Op == FilterCriteriaOpExists {
			return nil
		}
		return validateFilterValue(at, c.Value, true)
	case FilterCriteriaOpJsonPath:
		return c.validatePath(at)
	case "":
		return fmt.Errorf("%s carries neither op nor clauses", at)
	}
	return unknownFilterOp(at, c.Op)
}

func (c FilterCriteriaClause) validateGroup(at string, depth int) error {
	if c.Op != "" {
		return fmt.Errorf("%s carries both op=%q and clauses; pick one", at, c.Op)
	}
	if depth >= triggerFilterMaxDepth {
		return fmt.Errorf("%s nests clauses more than %d deep", at, triggerFilterMaxDepth)
	}
	for i, child := range c.Clauses {
		if err := child.validate(fmt.Sprintf("%s.clauses[%d]", at, i), depth+1); err != nil {
			return err
		}
	}
	return nil
}

// validatePayload checks a clause of the payload list, where every op
// compares the value at path.
func (c FilterCriteriaClause) validatePayload(at string) error {
	if len(c.Clauses) > 0 {
		return fmt.Errorf("%s cannot nest clauses; group them under $or or $and", at)
	}
	switch c.Op {
	case FilterCriteriaOpEq, FilterCriteriaOpNeq, FilterCriteriaOpExists, FilterCriteriaOpJsonPath:
	default:
		return unknownFilterOp(at, c.Op)
	}
	if c.Field != "" {
		return fmt.Errorf("%s sets field, but payload clauses compare the value at path", at)
	}
	return c.validatePath(at)
}

func (c FilterCriteriaClause) validatePath(at string) error {
	if c.Path == "" {
		return fmt.Errorf("%s requires non-empty path (op=%q)", at, c.Op)
	}
	if !triggerFilterPath.MatchString(c.Path) || strings.Contains(c.Path, ".*") {
		return fmt.Errorf("%s has an unsupported jsonpath %q: use $, .key and [n], for example $.items[0].sku", at, c.Path)
	}
	if c.Op == FilterCriteriaOpExists {
		return nil
	}
	return validateFilterValue(at, c.Value, false)
}

// validateFilterValue checks the value a clause compares with. A header is
// text, so it only compares with a scalar.
func validateFilterValue(at string, raw json.RawMessage, scalar bool) error {
	if len(raw) == 0 {
		return fmt.Errorf("%s requires a value", at)
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return fmt.Errorf("%s value is not valid JSON: %w", at, err)
	}
	switch value.(type) {
	case nil:
		return fmt.Errorf("%s value cannot be null; use op=exists to test for presence", at)
	case map[string]any, []any:
		if scalar {
			return fmt.Errorf("%s value must be text, a number, true or false: a header is text", at)
		}
	}
	return nil
}

func unknownFilterOp(at string, op FilterCriteriaOp) error {
	return fmt.Errorf("%s op=%q not in {eq, neq, exists, jsonpath}", at, op)
}
