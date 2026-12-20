package api

import (
	"bytes"
	"encoding/json"
	"math/big"
	"reflect"
	"strings"
)

type SandboxJobAssertion struct {
	Field    string          `json:"field" jsonschema:"Structured output key"`
	Operator string          `json:"operator" jsonschema:"eq or ne for matching scalar types, or lt, lte, gt, gte for numbers"`
	Value    json.RawMessage `json:"value" jsonschema:"Expected string, boolean or numeric value"`
}

type SandboxJobQuality struct {
	TestGate *SandboxJobTestGateResult    `json:"test_gate,omitempty"`
	Passed   bool                         `json:"passed"`
	Checked  int                          `json:"checked"`
	Failures []SandboxJobAssertionFailure `json:"failures,omitempty"`
}

// The assertion index points back to the saved plan. Never copy output
// values into history, which deliberately omits the output object.
type SandboxJobAssertionFailure struct {
	Index    int    `json:"index"`
	Field    string `json:"field"`
	Operator string `json:"operator"`
	Reason   string `json:"reason"`
}

func (r CreateSandboxJobRequest) validateAssertions() *Problem {
	if r.Assertions == nil {
		return nil
	}
	if r.OutputFile == "" || len(r.Assertions) == 0 || len(r.Assertions) > SandboxJobAssertionsMax {
		return ErrValidation("assertions require output_file and between 1 and 32 checks")
	}
	for _, a := range r.Assertions {
		if !ValidSandboxJobFieldName(a.Field) {
			return ErrValidation("invalid assertion field")
		}
		v := assertionScalar(a.Value)
		if v == nil {
			return ErrValidation("assertion value must be a bounded JSON number, boolean or string")
		}
		switch a.Operator {
		case "eq", "ne":
		case "lt", "lte", "gt", "gte":
			if _, ok := v.(*big.Rat); !ok {
				return ErrValidation("ordered assertions require a numeric value")
			}
		default:
			return ErrValidation("unknown assertion operator")
		}
	}
	return nil
}

// Compare decimal numbers exactly, including integers beyond 2^53. Bound
// exponent expansion before constructing a rational from untrusted JSON.
func assertionScalar(raw json.RawMessage) any {
	if !json.Valid(raw) {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	v, err := d.Token()
	if err != nil {
		return nil
	}
	switch x := v.(type) {
	case string:
		if !strings.ContainsRune(x, 0) {
			return x
		}
	case bool:
		return x
	case json.Number:
		s := x.String()
		if len(s) > 2*SandboxJobOutputNumberMaxBytes {
			return nil
		}
		if i := strings.IndexAny(s, "Ee"); i >= 0 && len(strings.TrimLeft(s[i+1:], "+-")) > 3 {
			return nil
		}
		if num, ok := new(big.Rat).SetString(s); ok {
			return num
		}
	}
	return nil
}

func (a SandboxJobAssertion) compare(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "missing"
	}
	expected, actual := assertionScalar(a.Value), assertionScalar(raw)
	if expected == nil || actual == nil || reflect.TypeOf(expected) != reflect.TypeOf(actual) {
		return "type_mismatch"
	}
	cmp := 0
	if n, ok := expected.(*big.Rat); ok {
		cmp = actual.(*big.Rat).Cmp(n)
	} else if expected != actual {
		cmp = 1
	}
	switch a.Operator {
	case "eq":
		if cmp == 0 {
			return ""
		}
	case "ne":
		if cmp != 0 {
			return ""
		}
	case "lt":
		if cmp < 0 {
			return ""
		}
	case "lte":
		if cmp <= 0 {
			return ""
		}
	case "gt":
		if cmp > 0 {
			return ""
		}
	case "gte":
		if cmp >= 0 {
			return ""
		}
	}
	return "condition_failed"
}

func EvaluateSandboxJobAssertions(checks []SandboxJobAssertion, outputs SandboxJobOutputs, outputError string) *SandboxJobQuality {
	if len(checks) == 0 {
		return nil
	}
	q := &SandboxJobQuality{Passed: true, Checked: len(checks)}
	for i, a := range checks {
		reason := a.compare(outputs[a.Field])
		if outputError != "" {
			reason = "output_" + outputError
		}
		if reason != "" {
			q.Passed = false
			q.Failures = append(q.Failures, SandboxJobAssertionFailure{Index: i, Field: a.Field, Operator: a.Operator, Reason: reason})
		}
	}
	return q
}

// PostgreSQL normalizes JSON numbers and string escapes on a round trip.
func (r CreateSandboxJobRequest) SamePlan(other CreateSandboxJobRequest) bool {
	left, right := r.Assertions, other.Assertions
	r.Assertions, other.Assertions = nil, nil
	if len(left) != len(right) || !reflect.DeepEqual(r, other) {
		return false
	}
	for i, a := range left {
		b := right[i]
		if a.Field != b.Field || a.Operator != b.Operator {
			return false
		}
		a.Operator = "eq"
		if a.compare(b.Value) != "" {
			return false
		}
	}
	return true
}
