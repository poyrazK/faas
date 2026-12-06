package mcpmanagement

import (
	"encoding/json"
	"fmt"
	"reflect"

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

// toolInputSchema is In's input schema with toolInputTypeSchemas applied.
// It panics like mcp.AddTool does on a type no schema describes.
func toolInputSchema[In any]() *jsonschema.Schema {
	schema, err := jsonschema.For[In](&jsonschema.ForOptions{TypeSchemas: toolInputTypeSchemas})
	if err != nil {
		panic(fmt.Sprintf("mcpmanagement: input schema for %T: %v", *new(In), err))
	}
	return schema
}
