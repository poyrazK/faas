package outbound

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// Both the buffered Run broker and the streaming relay arrive here after
// grant and route authorization. A client declaration opts into wire
// formatting only. Never accept a map of provider headers from the guest.
func prepareRunMCP(req *http.Request) (json.RawMessage, bool, error) {
	if req.Method != http.MethodPost || req.ContentLength <= 0 || req.ContentLength > api.MCPProbeMaxRequestBytes ||
		!strings.EqualFold(strings.TrimSpace(strings.SplitN(req.Header.Get("Content-Type"), ";", 2)[0]), "application/json") {
		return nil, false, nil
	}
	body, err := io.ReadAll(io.LimitReader(req.Body, req.ContentLength+1))
	_ = req.Body.Close()
	if err != nil || int64(len(body)) != req.ContentLength {
		return nil, false, io.ErrUnexpectedEOF
	}
	// Preserve the original bytes and leave GetBody unset. This must not
	// turn a POST into a replayable request.
	req.Body = io.NopCloser(bytes.NewReader(body))
	if !bytes.Contains(body, []byte("gregale-agent-mcp")) {
		return nil, false, nil
	}
	var rpc struct {
		JSONRPC, Method string
		ID              json.RawMessage
		Params          struct {
			Name string
			Meta struct {
				Protocol string                         `json:"io.modelcontextprotocol/protocolVersion"`
				Client   struct{ Name, Version string } `json:"io.modelcontextprotocol/clientInfo"`
			} `json:"_meta"`
		}
	}
	validEnvelope := json.Unmarshal(body, &rpc) == nil && rpc.JSONRPC == "2.0"
	if !validEnvelope {
		return nil, false, nil
	}
	meta := rpc.Params.Meta
	if meta.Protocol != api.MCPProtocolVersion || meta.Client.Name != "gregale-agent-mcp" || meta.Client.Version != "1" {
		return nil, false, nil
	}
	switch rpc.Method {
	case "server/discover", "tools/list":
		req.Header.Del("Mcp-Name")
	case "tools/call":
		if !api.ValidMCPBillingName(rpc.Params.Name) {
			return nil, false, nil
		}
		req.Header.Set("Mcp-Name", rpc.Params.Name)
	default:
		return nil, false, nil
	}
	req.Header.Del("Accept-Encoding")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Method", rpc.Method)
	req.Header.Set("Mcp-Protocol-Version", api.MCPProtocolVersion)
	return rpc.ID, true, nil
}

// readMCPEventStream reads a Streamable HTTP reply only up to the event that
// answers request id, so a server that keeps the stream open for later
// notifications cannot hold the Run until it times out. The bytes returned
// are the stream as received, ending with that event.
func readMCPEventStream(body io.Reader, id json.RawMessage, limit int64) ([]byte, error) {
	want, err := compactJSON(id)
	if err != nil || len(want) == 0 {
		return nil, io.ErrUnexpectedEOF
	}
	reader := bufio.NewReader(io.LimitReader(body, limit+1))
	var out, data []byte
	for {
		line, err := reader.ReadBytes('\n')
		out = append(out, line...)
		if int64(len(out)) > limit {
			return nil, errMCPStreamTooLarge
		}
		trimmed := bytes.TrimRight(line, "\r\n")
		if len(trimmed) == 0 && len(data) > 0 {
			if answersMCPRequest(data, want) {
				return out, nil
			}
			data = data[:0]
		} else if value, ok := bytes.CutPrefix(trimmed, []byte("data:")); ok {
			if len(data) > 0 {
				data = append(data, '\n')
			}
			data = append(data, bytes.TrimPrefix(value, []byte(" "))...)
		}
		if errors.Is(err, io.EOF) {
			// The server closed the stream: hand back what it sent and let
			// the Run decide whether it holds an answer.
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

var errMCPStreamTooLarge = errors.New("outbound: MCP stream exceeds the limit")

// answersMCPRequest reports whether an SSE event's data is the JSON-RPC
// response (not a notification or server request) to the request id.
func answersMCPRequest(data, want []byte) bool {
	var msg struct {
		Method string
		ID     json.RawMessage
	}
	if json.Unmarshal(data, &msg) != nil || msg.Method != "" {
		return false
	}
	got, err := compactJSON(msg.ID)
	return err == nil && bytes.Equal(got, want)
}

func compactJSON(raw json.RawMessage) ([]byte, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}
	var b bytes.Buffer
	if err := json.Compact(&b, raw); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// mediaType is a Content-Type without its parameters, lower-cased.
func mediaType(contentType string) string {
	return strings.ToLower(strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0]))
}
