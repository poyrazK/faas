package outbound

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strconv"
)

// A supplier may read a nested object differently from the gateway: Go
// matches field names in any case and keeps the last repeated one. So every
// nested object is read with uniqueJSONObject, checked by exact name against
// a reviewed list, and written again from what was read.

type jsonCleaner func(json.RawMessage) (json.RawMessage, *aiCallRejection)

var suppliedChatObjects = map[string]jsonCleaner{
	"messages":        cleanList("messages", cleanSuppliedMessage),
	"tools":           cleanList("tools", cleanSuppliedTool),
	"tool_choice":     cleanSuppliedToolChoice,
	"response_format": cleanSuppliedResponseFormat,
	"stream_options": func(raw json.RawMessage) (json.RawMessage, *aiCallRejection) {
		return cleanFlat("stream_options", raw, suppliedStreamOptions)
	},
}

var (
	suppliedMessageFields = fieldSet("role", "content", "name", "tool_calls", "tool_call_id", "refusal", "reasoning_content")
	suppliedPartFields    = fieldSet("type", "text", "refusal")
	suppliedCallFields    = fieldSet("id", "type", "function", "index")
	suppliedToolFields    = fieldSet("type", "function")
	suppliedFunction      = fieldSet("name", "description", "parameters", "strict")
	suppliedCalled        = fieldSet("name", "arguments")
	suppliedFormatFields  = fieldSet("type", "json_schema")
	suppliedSchemaFields  = fieldSet("name", "description", "schema", "strict")
	suppliedStreamOptions = fieldSet("include_usage")
)

func jsonNull(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null"))
}

func jsonStartsWith(raw json.RawMessage, first byte) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && trimmed[0] == first
}

// containsJSONObject reports an object at any depth, or JSON it cannot read.
func containsJSONObject(raw json.RawMessage) bool {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	for {
		token, err := decoder.Token()
		if err != nil {
			return !errors.Is(err, io.EOF)
		}
		if token == json.Delim('{') {
			return true
		}
	}
}

// cleanObject reads one object. An unlisted field that is null or an empty
// list carries nothing and is dropped: SDKs send back an assistant message
// with "audio": null and "annotations": [].
func cleanObject(what string, raw json.RawMessage, allowed map[string]bool) (map[string]json.RawMessage, *aiCallRejection) {
	fields, ok := uniqueJSONObject(raw)
	if !ok {
		return nil, suppliedRequestInvalid(what + " must hold JSON objects without repeated fields")
	}
	for name, value := range fields {
		if allowed[name] {
			continue
		}
		var list []json.RawMessage
		if jsonNull(value) || (json.Unmarshal(value, &list) == nil && len(list) == 0) {
			delete(fields, name)
			continue
		}
		return nil, suppliedRequestInvalid("Gregale models do not support the " + what + " field " + strconv.QuoteToASCII(truncateField(name)))
	}
	return fields, nil
}

// cleanFlat cleans an object whose values need no check of their own.
func cleanFlat(what string, raw json.RawMessage, allowed map[string]bool) (json.RawMessage, *aiCallRejection) {
	fields, rejection := cleanObject(what, raw, allowed)
	if rejection != nil {
		return nil, rejection
	}
	return writeClean(what, fields)
}

// writeClean leaves out HTML escapes, which would make a "<" six bytes and a
// prompt of HTML or code look far longer than it is.
func writeClean(what string, value any) (json.RawMessage, *aiCallRejection) {
	raw, err := marshalPlain(value)
	if err != nil {
		return nil, suppliedRequestInvalid(what + " could not be read")
	}
	return raw, nil
}

func cleanList(what string, clean jsonCleaner) jsonCleaner {
	return func(raw json.RawMessage) (json.RawMessage, *aiCallRejection) {
		var items []json.RawMessage
		if json.Unmarshal(raw, &items) != nil || (what == "messages" && len(items) == 0) {
			return nil, suppliedRequestInvalid(what + " must be a list")
		}
		for i := range items {
			cleaned, rejection := clean(items[i])
			if rejection != nil {
				return nil, rejection
			}
			items[i] = cleaned
		}
		return writeClean(what, items)
	}
}

func cleanSuppliedMessage(raw json.RawMessage) (json.RawMessage, *aiCallRejection) {
	message, rejection := cleanObject("messages", raw, suppliedMessageFields)
	if rejection != nil {
		return nil, rejection
	}
	for name, value := range message {
		clean := jsonCleaner(nil)
		switch {
		case jsonNull(value) || jsonStartsWith(value, '"'):
			continue
		case name == "content":
			clean = cleanList("content", cleanSuppliedPart)
		case name == "tool_calls":
			clean = cleanList("tool_calls", cleanSuppliedToolCall)
		default:
			return nil, suppliedRequestInvalid("The message field " + name + " must be text")
		}
		cleaned, rejection := clean(value)
		if rejection != nil {
			return nil, rejection
		}
		message[name] = cleaned
	}
	return writeClean("messages", message)
}

func cleanSuppliedPart(raw json.RawMessage) (json.RawMessage, *aiCallRejection) {
	fields, ok := uniqueJSONObject(raw)
	if kind := jsonString(fields["type"]); !ok || (kind != "text" && kind != "refusal") {
		return nil, suppliedRequestInvalid("Gregale models take text content only")
	}
	return cleanFlat("content", raw, suppliedPartFields)
}

// cleanFunctionObject cleans an object naming a function: a tool, a call to
// one, or a choice of one.
func cleanFunctionObject(what string, raw json.RawMessage, allowed, function map[string]bool) (json.RawMessage, *aiCallRejection) {
	fields, ok := uniqueJSONObject(raw)
	if !ok || jsonString(fields["type"]) != "function" {
		return nil, suppliedRequestInvalid("Gregale models support function tools only")
	}
	fields, rejection := cleanObject(what, raw, allowed)
	if rejection != nil {
		return nil, rejection
	}
	if fields["function"], rejection = cleanFlat(what, fields["function"], function); rejection != nil {
		return nil, rejection
	}
	return writeClean(what, fields)
}

func cleanSuppliedTool(raw json.RawMessage) (json.RawMessage, *aiCallRejection) {
	return cleanFunctionObject("tools", raw, suppliedToolFields, suppliedFunction)
}

func cleanSuppliedToolCall(raw json.RawMessage) (json.RawMessage, *aiCallRejection) {
	return cleanFunctionObject("tool_calls", raw, suppliedCallFields, suppliedCalled)
}

func cleanSuppliedToolChoice(raw json.RawMessage) (json.RawMessage, *aiCallRejection) {
	if jsonStartsWith(raw, '"') {
		return raw, nil
	}
	return cleanFunctionObject("tool_choice", raw, suppliedToolFields, suppliedCalled)
}

func cleanSuppliedResponseFormat(raw json.RawMessage) (json.RawMessage, *aiCallRejection) {
	fields, rejection := cleanObject("response_format", raw, suppliedFormatFields)
	if rejection != nil {
		return nil, rejection
	}
	switch jsonString(fields["type"]) {
	case "text", "json_object", "json_schema":
	default:
		return nil, suppliedRequestInvalid("response_format must be text, json_object or json_schema")
	}
	if schema, ok := fields["json_schema"]; ok && !jsonNull(schema) {
		if fields["json_schema"], rejection = cleanFlat("response_format", schema, suppliedSchemaFields); rejection != nil {
			return nil, rejection
		}
	}
	return writeClean("response_format", fields)
}
