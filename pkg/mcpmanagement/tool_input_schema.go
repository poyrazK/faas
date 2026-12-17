package mcpmanagement

import (
	"encoding/json"
	"fmt"
	"reflect"
	"sync"

	"github.com/google/jsonschema-go/jsonschema"
)

// toolInputTypeSchemas fixes the inferred schema of argument types the
// schema reader gets wrong. A json.RawMessage is a []byte, so the reader
// made it an array of integers and the SDK refused every object an agent
// sent: gregale_insert_data's rows, gregale_update_data's values and
// gregale_call_data_function's arguments failed on prod before reaching
// their handlers (journey run on rc.398, 2026-12-06). It carries any JSON
// value; the handler checks its shape.
var toolInputTypeSchemas = map[reflect.Type]*jsonschema.Schema{
	reflect.TypeFor[json.RawMessage](): {},
}

// toolInputSchemas holds one inferred schema per input type. Every hosted
// session builds a new server, and the SDK caches a provided schema by its
// pointer for the life of the process: a fresh schema per tool per session
// would grow that cache without bound and redo the reflection each time.
// One pointer per type keeps it at one entry per tool.
var toolInputSchemas sync.Map // reflect.Type -> *jsonschema.Schema

// toolInputSchema is In's input schema with toolInputTypeSchemas applied.
// It panics like mcp.AddTool does on a type no schema describes.
func toolInputSchema[In any]() *jsonschema.Schema {
	key := reflect.TypeFor[In]()
	if schema, ok := toolInputSchemas.Load(key); ok {
		return schema.(*jsonschema.Schema)
	}
	schema, err := jsonschema.For[In](&jsonschema.ForOptions{TypeSchemas: toolInputTypeSchemas})
	if err != nil {
		panic(fmt.Sprintf("mcpmanagement: input schema for %T: %v", *new(In), err))
	}
	switch key {
	case reflect.TypeFor[logSearchArgs]():
		limit := schema.Properties["limit"]
		limit.Minimum, limit.Maximum = new(1.0), new(100.0)
	case reflect.TypeFor[logDrainArgs]():
		window := schema.Properties["window"]
		for _, value := range logDrainWindows {
			window.Enum = append(window.Enum, value)
		}
	case reflect.TypeFor[verifyRecoveryArgs]():
		latency := schema.Properties["baseline"].Properties["latency"].Properties
		shareInputPair(schema, latency, "window", "before", "regressed")
		shareInputPair(schema, latency["request_samples"].Properties, "sample", "before", "regressed")
		shareInputPair(schema, latency["startup_breakdown"].Properties, "cohort", "warm", "cold_start")
	case reflect.TypeFor[previewArgs]():
		shareInputPair(schema, schema.Properties, "lookup", "failure_evidence", "fix_handoff")
	}
	// The shared app selector conveys this in the tool documentation.
	// Keep help that specifies a permission, scope or fallback.
	if app := schema.Properties["app"]; app != nil && (app.Description == "App slug" || app.Description == "app slug") {
		app.Description = ""
	}
	if env := schema.Properties["environment"]; env != nil && env.Description == "Requires project. Omit both for default." {
		env.Description = "Requires project"
	}
	actual, _ := toolInputSchemas.LoadOrStore(key, schema)
	return actual.(*jsonschema.Schema)
}

// Share large, identical constraints only within a single tool. Leave both
// fields inline if their constraints or descriptions ever diverge.
func shareInputPair(root *jsonschema.Schema, fields map[string]*jsonschema.Schema, name, a, b string) {
	if fields[a] == nil || !reflect.DeepEqual(fields[a], fields[b]) || root.Defs[name] != nil {
		return
	}
	if root.Defs == nil {
		root.Defs = make(map[string]*jsonschema.Schema)
	}
	root.Defs[name] = fields[a]
	fields[a] = &jsonschema.Schema{Ref: "#/$defs/" + name}
	fields[b] = &jsonschema.Schema{Ref: "#/$defs/" + name}
}
