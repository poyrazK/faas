package market

import (
	"bytes"
	"encoding/json"
)

// MCPResultComplete reports a tool result that is not an error and not a
// request for more input. Only such a result is paid for.
func MCPResultComplete(raw json.RawMessage) bool {
	var result struct {
		IsError    bool   `json:"isError"`
		ResultType string `json:"resultType"`
	}
	return len(raw) > 0 && string(raw) != "null" && json.Unmarshal(raw, &result) == nil && !result.IsError &&
		(result.ResultType == "" || result.ResultType == "complete")
}

// SameMCPID compares two JSON-RPC IDs by value, as clients do: an app may
// answer 1 to a call named 1.0. Only strings and numbers are IDs.
func SameMCPID(a, b json.RawMessage) bool {
	var x, y any
	if len(a) == 0 || len(b) == 0 || json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	switch x.(type) {
	case string, float64:
		return x == y
	}
	return false
}

// MCPAnswer finds the answer to the request id in a whole MCP response, which
// is one JSON message or a stream of events. One of result and refusal, the
// JSON-RPC error, is set if the response has the answer.
func MCPAnswer(response []byte, id json.RawMessage) (result, refusal json.RawMessage) {
	if json.Valid(response) {
		return mcpMessage(response, id)
	}
	lines := bytes.ReplaceAll(bytes.ReplaceAll(response, []byte("\r\n"), []byte("\n")), []byte("\r"), []byte("\n"))
	var data [][]byte
	for line := range bytes.Lines(lines) {
		line = bytes.TrimSuffix(line, []byte("\n"))
		if value, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			data = append(data, bytes.TrimPrefix(value, []byte(" ")))
			continue
		}
		if len(line) > 0 || len(data) == 0 {
			continue
		}
		if result, refusal = mcpMessage(bytes.Join(data, []byte("\n")), id); result != nil || refusal != nil {
			return result, refusal
		}
		data = nil
	}
	return nil, nil
}

func mcpMessage(raw []byte, id json.RawMessage) (result, refusal json.RawMessage) {
	var m struct {
		ID     json.RawMessage `json:"id"`
		Method *string         `json:"method"`
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if json.Unmarshal(raw, &m) != nil || m.Method != nil || !SameMCPID(m.ID, id) {
		return nil, nil
	}
	if len(m.Error) > 0 && string(m.Error) != "null" {
		return nil, m.Error
	}
	if string(m.Result) == "null" {
		return nil, nil
	}
	return m.Result, nil
}
