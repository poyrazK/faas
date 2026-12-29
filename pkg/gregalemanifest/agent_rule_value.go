// adr: 20261228090000
package gregalemanifest

import (
	"bytes"
	"encoding/json"
	"fmt"

	"gopkg.in/yaml.v3"
)

// AgentToolValue is the value a condition compares with, as JSON. Numbers and
// dates keep the text of the file: a rule that compares a rounded number, or
// a date that YAML rewrote as a time, would match other calls than the file
// says.
type AgentToolValue json.RawMessage

// UnmarshalYAML reads a scalar or a list of scalars.
func (v *AgentToolValue) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.AliasNode {
		node = node.Alias
	}
	if node.Kind != yaml.SequenceNode {
		raw, err := toolScalar(node)
		*v = raw
		return err
	}
	out := []byte{'['}
	for i, item := range node.Content {
		raw, err := toolScalar(item)
		if err != nil {
			return err
		}
		if i > 0 {
			out = append(out, ',')
		}
		out = append(out, raw...)
	}
	*v = append(out, ']')
	return nil
}

func toolScalar(n *yaml.Node) ([]byte, error) {
	if n.Kind == yaml.AliasNode {
		n = n.Alias
	}
	if n.Kind != yaml.ScalarNode {
		return nil, fmt.Errorf("line %d: a condition's value must be text, a number, true, false or a list of them", n.Line)
	}
	switch n.ShortTag() {
	case "!!str", "!!timestamp":
		return json.Marshal(n.Value)
	case "!!bool":
		var b bool
		if err := n.Decode(&b); err != nil {
			return nil, err
		}
		return json.Marshal(b)
	case "!!int", "!!float":
		if json.Valid([]byte(n.Value)) {
			return []byte(n.Value), nil
		}
		return nil, fmt.Errorf("line %d: write the number %s in plain decimal digits, or in quotes when it is text", n.Line, n.Value)
	}
	return nil, fmt.Errorf("line %d: a condition's value must be text, a number, true, false or a list of them", n.Line)
}

// MarshalYAML writes the value so that UnmarshalYAML reads the same JSON.
func (v AgentToolValue) MarshalYAML() (any, error) {
	dec := json.NewDecoder(bytes.NewReader(v))
	dec.UseNumber()
	var value any
	if err := dec.Decode(&value); err != nil {
		return nil, fmt.Errorf("a condition's value: %w", err)
	}
	list, ok := value.([]any)
	if !ok {
		return toolNode(value), nil
	}
	out := make([]any, len(list))
	for i, item := range list {
		out[i] = toolNode(item)
	}
	return out, nil
}

func toolNode(value any) any {
	if n, ok := value.(json.Number); ok {
		return &yaml.Node{Kind: yaml.ScalarNode, Value: n.String()}
	}
	return value
}
