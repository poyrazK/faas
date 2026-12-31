package mcphosting

import (
	"encoding/json"
	"fmt"
	"maps"
)

// EncodeRequest is one MCP request as a server without sessions takes it: its
// body and headers, for a caller that delivers it itself. Schema is the called
// tool's input schema, which can mirror arguments in headers; nil otherwise.
func EncodeRequest(version, id, method string, params, schema map[string]any) ([]byte, map[string]string, error) {
	params = maps.Clone(params)
	if params == nil {
		params = map[string]any{}
	}
	headers := map[string]string{"Content-Type": "application/json", "Accept": "application/json, text/event-stream", "Mcp-Protocol-Version": version}
	if version == ProtocolVersion {
		params["_meta"] = map[string]any{"io.modelcontextprotocol/protocolVersion": version, "io.modelcontextprotocol/clientCapabilities": map[string]any{},
			"io.modelcontextprotocol/clientInfo": map[string]string{"name": "gregale", "version": "1.0.0"}}
		headers["Mcp-Method"] = method
		if name, ok := params["name"].(string); ok {
			headers["Mcp-Name"] = encodeHeader(name)
		}
		if schema != nil {
			args, _ := params["arguments"].(map[string]any)
			mirrored, err := parameterHeaders(schema, args)
			if err != nil {
				return nil, nil, err
			}
			for name := range mirrored {
				headers[name] = mirrored.Get(name)
			}
		}
	}
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params})
	if err != nil {
		return nil, nil, fmt.Errorf("encode MCP request: %w", err)
	}
	return body, headers, nil
}
