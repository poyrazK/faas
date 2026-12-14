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
	// The shared app selector conveys this in the tool documentation.
	// Keep help that specifies a permission, scope or fallback.
	if app := schema.Properties["app"]; app != nil && (app.Description == "App slug" || app.Description == "app slug") {
		app.Description = ""
	}
	actual, _ := toolInputSchemas.LoadOrStore(key, schema)
	return actual.(*jsonschema.Schema)
}
