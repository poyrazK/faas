package agentservice

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

const (
	schemaMaxDepth = 12
	schemaMaxNodes = 2000
	// propertyTextMaxChars is how much of a property's description is kept.
	propertyTextMaxChars = 500
)

// propertyName is what a model accepts as the name of an input.
var propertyName = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,64}$`)

// plainKeywords are kept as they are. Every other keyword is left out: a
// service then refuses what the model got wrong, which is better than a model
// that refuses the schema.
var plainKeywords = []string{"const", "enum", "default", "format", "pattern", "minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf",
	"minLength", "maxLength", "minItems", "maxItems", "uniqueItems", "minProperties", "maxProperties"}

var schemaTypes = []string{"string", "number", "integer", "boolean", "array", "object", "null"}

// schemas turns the schemas of a document into ones that stand alone.
type schemas struct {
	root  map[string]any
	nodes int
	open  map[string]bool // references being followed
}

func newSchemas(root map[string]any) *schemas { return &schemas{root: root, open: map[string]bool{}} }

// object returns a schema for an action's input, which is always an object. A
// model accepts no alternatives at the top.
func (s *schemas) object(in map[string]any) (map[string]any, error) {
	out, err := s.schema(in, 0)
	if err != nil {
		return nil, err
	}
	if kind, ok := out["type"]; ok && kind != "object" {
		return nil, errors.New("it does not take an object")
	}
	delete(out, "anyOf")
	out["type"] = "object"
	if out["properties"] == nil {
		out["properties"] = map[string]any{}
	}
	return out, nil
}

// resolve follows a reference inside the document. again is set when it leads
// into a schema that is being read.
func (s *schemas) resolve(value any) (out map[string]any, done func(), again bool, err error) {
	done = func() {}
	out, _ = value.(map[string]any)
	for range 10 {
		ref, ok := out["$ref"].(string)
		if !ok {
			return out, done, false, nil
		}
		if s.open[ref] {
			return nil, done, true, nil
		}
		target, err := s.find(ref)
		if err != nil {
			return nil, done, false, err
		}
		s.open[ref] = true
		before := done
		done = func() { delete(s.open, ref); before() }
		out = target
	}
	return nil, done, false, errors.New("its references lead to each other")
}

func (s *schemas) find(ref string) (map[string]any, error) {
	path, ok := strings.CutPrefix(ref, "#")
	if !ok {
		return nil, fmt.Errorf("it refers to %s, which is not in the file", line(ref, titleMaxChars))
	}
	var at any = s.root
	for _, step := range strings.Split(path, "/")[1:] {
		object, _ := at.(map[string]any)
		at = object[strings.ReplaceAll(strings.ReplaceAll(step, "~1", "/"), "~0", "~")]
	}
	if out, ok := at.(map[string]any); ok {
		return out, nil
	}
	return nil, fmt.Errorf("it refers to %s, which is not there", line(ref, titleMaxChars))
}

func (s *schemas) schema(value any, depth int) (map[string]any, error) {
	if s.nodes++; s.nodes > schemaMaxNodes {
		return nil, errors.New("what it takes is too large to describe")
	}
	in, done, again, err := s.resolve(value)
	defer done()
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if again || in == nil || depth > schemaMaxDepth { // anything goes
		return out, nil
	}
	for _, name := range plainKeywords {
		if v, ok := in[name]; ok {
			out[name] = v
		}
	}
	if text, ok := in["description"].(string); ok && text != "" {
		out["description"] = prose(text, propertyTextMaxChars)
	}
	fixBounds(out)
	setType(in, out)
	if err := s.children(in, out, depth); err != nil {
		return nil, err
	}
	return out, s.alternatives(in, out, depth)
}

// fixBounds spells the limits of OpenAPI 3.0 as JSON Schema does.
func fixBounds(out map[string]any) {
	for exclusive, bound := range map[string]string{"exclusiveMinimum": "minimum", "exclusiveMaximum": "maximum"} {
		if on, ok := out[exclusive].(bool); ok {
			delete(out, exclusive)
			if on && out[bound] != nil {
				out[exclusive] = out[bound]
				delete(out, bound)
			}
		}
	}
}

func setType(in, out map[string]any) {
	var types []any
	switch kind := in["type"].(type) {
	case string:
		types = []any{kind}
	case []any:
		types = slices.Clone(kind)
	default:
		if _, ok := in["properties"]; ok {
			types = []any{"object"}
		}
	}
	types = slices.DeleteFunc(types, func(v any) bool { name, _ := v.(string); return !slices.Contains(schemaTypes, name) })
	if in["nullable"] == true && len(types) > 0 && !slices.Contains(types, any("null")) {
		types = append(types, "null")
		if values, ok := out["enum"].([]any); ok && !slices.Contains(values, nil) {
			out["enum"] = append(slices.Clone(values), nil)
		}
	}
	switch len(types) {
	case 0:
	case 1:
		out["type"] = types[0]
	default:
		out["type"] = types
	}
}

func (s *schemas) children(in, out map[string]any, depth int) error {
	if items, ok := in["items"]; ok {
		schema, err := s.schema(items, depth+1)
		if err != nil {
			return err
		}
		out["items"] = schema
	}
	switch extra := in["additionalProperties"].(type) {
	case bool:
		out["additionalProperties"] = extra
	case map[string]any:
		schema, err := s.schema(extra, depth+1)
		if err != nil {
			return err
		}
		out["additionalProperties"] = schema
	}
	properties, ok := in["properties"].(map[string]any)
	if !ok {
		return nil
	}
	required := names(in["required"])
	kept := map[string]any{}
	for _, name := range slices.Sorted(maps.Keys(properties)) {
		if s.readOnly(properties[name]) { // only the service sets it
			required = slices.DeleteFunc(required, func(r string) bool { return r == name })
			continue
		}
		if !propertyName.MatchString(name) {
			if slices.Contains(required, name) {
				return fmt.Errorf("it needs %q, a name a model cannot use", line(name, titleMaxChars))
			}
			continue
		}
		schema, err := s.schema(properties[name], depth+1)
		if err != nil {
			return err
		}
		kept[name] = schema
	}
	out["properties"] = kept
	setRequired(out, required)
	return nil
}

func (s *schemas) readOnly(value any) bool {
	in, done, _, err := s.resolve(value)
	defer done()
	return err == nil && in["readOnly"] == true
}

func names(value any) []string {
	list, _ := value.([]any)
	out := make([]string, 0, len(list))
	for _, v := range list {
		if name, ok := v.(string); ok && !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	return out
}

// setRequired names the properties that must be there, among those that are.
func setRequired(out map[string]any, required []string) {
	properties, _ := out["properties"].(map[string]any)
	required = slices.DeleteFunc(slices.Clone(required), func(name string) bool { return properties[name] == nil })
	if len(required) == 0 {
		delete(out, "required")
		return
	}
	out["required"] = required
}

// alternatives reads anyOf and oneOf as anyOf, and makes one schema of allOf.
func (s *schemas) alternatives(in, out map[string]any, depth int) error {
	for _, keyword := range []string{"anyOf", "oneOf"} {
		list, _ := in[keyword].([]any)
		if len(list) == 0 || out["anyOf"] != nil {
			continue
		}
		options := make([]any, 0, len(list))
		for _, option := range list {
			schema, err := s.schema(option, depth+1)
			if err != nil {
				return err
			}
			options = append(options, schema)
		}
		out["anyOf"] = options
	}
	parts, _ := in["allOf"].([]any)
	for _, part := range parts {
		schema, err := s.schema(part, depth+1)
		if err != nil {
			return err
		}
		merge(out, schema)
	}
	return nil
}

// merge adds what part asks for to out.
func merge(out, part map[string]any) {
	required := append(stringsOf(out["required"]), stringsOf(part["required"])...)
	for name, value := range part {
		have, _ := out[name].(map[string]any)
		add, _ := value.(map[string]any)
		switch {
		case name == "required":
		case name == "properties" && have != nil && add != nil:
			maps.Copy(have, add)
		case out[name] == nil:
			out[name] = value
		}
	}
	slices.Sort(required)
	setRequired(out, slices.Compact(required))
}

func stringsOf(value any) []string {
	out, _ := value.([]string)
	return slices.Clone(out)
}

// Without returns an input schema without the inputs that fill sets, and
// refuses a name that is not one of them. body.NAME is an input in the body.
func Without(raw json.RawMessage, fill map[string]string) (json.RawMessage, error) {
	if len(fill) == 0 {
		return raw, nil
	}
	var schema map[string]any
	if err := json.Unmarshal(raw, &schema); err != nil {
		return nil, fmt.Errorf("read schema: %w", err)
	}
	for _, name := range slices.Sorted(maps.Keys(fill)) {
		at, key := schema, name
		if inner, ok := strings.CutPrefix(name, "body."); ok {
			properties, _ := schema["properties"].(map[string]any)
			at, _ = properties["body"].(map[string]any)
			key = inner
		}
		properties, _ := at["properties"].(map[string]any)
		if _, ok := properties[key]; !ok {
			return nil, fmt.Errorf("it takes no %s", line(name, titleMaxChars))
		}
		delete(properties, key)
		setRequired(at, slices.DeleteFunc(names(at["required"]), func(r string) bool { return r == key }))
	}
	return json.Marshal(schema)
}
