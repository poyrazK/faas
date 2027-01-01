// adr: 20261231100000
package gregalemanifest

import (
	"encoding/json"
	"fmt"

	"gopkg.in/yaml.v3"

	"github.com/onebox-faas/faas/pkg/api"
)

// FilterValue is the value a filter clause compares with, as JSON.
type FilterValue json.RawMessage

// UnmarshalYAML reads any YAML value. A date without quotes stays the text of
// the file, since a record holds it as text.
func (v *FilterValue) UnmarshalYAML(node *yaml.Node) error {
	value, err := filterValueFromYAML(node)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("line %d: a filter value must be text, a number, true, false, a list or a map: %w", node.Line, err)
	}
	*v = raw
	return nil
}

func filterValueFromYAML(node *yaml.Node) (any, error) {
	switch node.Kind {
	case yaml.AliasNode:
		return nil, fmt.Errorf("line %d: a filter value cannot use a YAML alias", node.Line)
	case yaml.SequenceNode:
		out := make([]any, len(node.Content))
		for i, item := range node.Content {
			value, err := filterValueFromYAML(item)
			if err != nil {
				return nil, err
			}
			out[i] = value
		}
		return out, nil
	case yaml.MappingNode:
		out := make(map[string]any, len(node.Content)/2)
		for i := 0; i+1 < len(node.Content); i += 2 {
			value, err := filterValueFromYAML(node.Content[i+1])
			if err != nil {
				return nil, err
			}
			out[node.Content[i].Value] = value
		}
		return out, nil
	}
	if node.ShortTag() == "!!timestamp" {
		return node.Value, nil
	}
	var value any
	if err := node.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
}

// MarshalYAML writes the value as YAML, not as a list of bytes.
func (v FilterValue) MarshalYAML() (any, error) {
	if len(v) == 0 {
		return nil, nil
	}
	var value any
	if err := json.Unmarshal(v, &value); err != nil {
		return nil, fmt.Errorf("a filter value: %w", err)
	}
	return value, nil
}

// MarshalJSON writes the value as it is.
func (v FilterValue) MarshalJSON() ([]byte, error) { return json.RawMessage(v).MarshalJSON() }

// UnmarshalJSON keeps the value as it is.
func (v *FilterValue) UnmarshalJSON(raw []byte) error {
	return (*json.RawMessage)(v).UnmarshalJSON(raw)
}

// API converts the filter to the shape POST /v1/triggers takes; nil stays nil.
func (f *FilterCriteria) API() *api.FilterCriteria {
	if f == nil {
		return nil
	}
	return &api.FilterCriteria{OR: filterClausesAPI(f.OR), AND: filterClausesAPI(f.AND), Payload: filterClausesAPI(f.Payload)}
}

func filterClausesAPI(clauses []FilterClause) []api.FilterCriteriaClause {
	if len(clauses) == 0 {
		return nil
	}
	out := make([]api.FilterCriteriaClause, len(clauses))
	for i, c := range clauses {
		out[i] = api.FilterCriteriaClause{Op: api.FilterCriteriaOp(c.Op), Field: c.Field, Path: c.Path,
			Value: json.RawMessage(c.Value), Clauses: filterClausesAPI(c.Clauses)}
	}
	return out
}
