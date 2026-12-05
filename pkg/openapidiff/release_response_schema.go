package openapidiff

import (
	"maps"
	"slices"
)

// A conjunction of disjoint property constraints is equivalent to a single
// declaration. Keep other compositions intact, especially keywords such as
// additionalProperties that depend on where properties were declared.
func flattenReleaseResponseObject(schema *Schema, spec *Spec) *Schema {
	if len(schema.allOf) == 0 || !responseObjectConjunct(schema) {
		return schema
	}
	properties := make(map[string]*Schema, len(schema.Properties))
	required := make(map[string]bool, len(schema.Required))
	if !collectResponseObjectConjunct(schema, schema, spec, properties, required, 0) {
		return schema
	}

	flat := *schema
	flat.Properties = properties
	flat.Required = slices.Sorted(maps.Keys(required))
	flat.Raw = maps.Clone(schema.Raw)
	delete(flat.Raw, "allOf")
	flat.allOf = nil
	return &flat
}

func collectResponseObjectConjunct(root, node *Schema, spec *Spec, properties map[string]*Schema, required map[string]bool, depth int) bool {
	if depth >= maxSchemaComparisonDepth {
		return false
	}
	node = resolveRef(node, spec)
	if !responseObjectConjunct(node) || schemaDialectsDiffer(root, node) {
		return false
	}
	// A branch type must be redundant with the root type.
	if node.Type == "object" && (root.Type != "object" || root.Nullable && !node.Nullable) {
		return false
	}
	for name, property := range node.Properties {
		if _, duplicate := properties[name]; duplicate {
			return false
		}
		properties[name] = property
	}
	for _, name := range node.Required {
		required[name] = true
	}
	for _, child := range node.allOf {
		if !collectResponseObjectConjunct(root, child, spec, properties, required, depth+1) {
			return false
		}
	}
	return true
}

func responseObjectConjunct(schema *Schema) bool {
	if schema == nil || schema.Ref != "" || schema.Raw == nil {
		return false
	}
	for key, raw := range schema.Raw {
		switch key {
		case "type":
			if schema.Type != "object" {
				return false
			}
		case "properties":
			if _, ok := raw.(map[string]any); !ok {
				return false
			}
		case "required":
			if items, ok := raw.([]any); !ok || len(items) != len(schema.Required) {
				return false
			}
		case "allOf":
			if len(schema.allOf) == 0 {
				return false
			}
		case "nullable", "title", "description":
		default:
			return false
		}
	}
	return true
}
