package outbound

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// Both the buffered Run broker and the streaming relay arrive here after
// grant and route authorization. A client declaration opts into wire
// formatting only. Never accept a map of provider headers from the guest.
func prepareRunMCP(req *http.Request) (bool, error) {
	if req.Method != http.MethodPost || req.ContentLength <= 0 || req.ContentLength > api.MCPProbeMaxRequestBytes ||
		!strings.EqualFold(strings.TrimSpace(strings.SplitN(req.Header.Get("Content-Type"), ";", 2)[0]), "application/json") {
		return false, nil
	}
	body, err := io.ReadAll(io.LimitReader(req.Body, req.ContentLength+1))
	_ = req.Body.Close()
	if err != nil || int64(len(body)) != req.ContentLength {
		return false, io.ErrUnexpectedEOF
	}
	// Preserve the original bytes and leave GetBody unset. This must not
	// turn a POST into a replayable request.
	req.Body = io.NopCloser(bytes.NewReader(body))
	if !bytes.Contains(body, []byte("gregale-agent-mcp")) {
		return false, nil
	}
	var rpc struct {
		JSONRPC, Method string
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
		return false, nil
	}
	meta := rpc.Params.Meta
	if meta.Protocol != api.MCPProtocolVersion || meta.Client.Name != "gregale-agent-mcp" || meta.Client.Version != "1" {
		return false, nil
	}
	switch rpc.Method {
	case "server/discover", "tools/list":
		req.Header.Del("Mcp-Name")
	case "tools/call":
		if !api.ValidMCPBillingName(rpc.Params.Name) {
			return false, nil
		}
		req.Header.Set("Mcp-Name", rpc.Params.Name)
	default:
		return false, nil
	}
	req.Header.Del("Accept-Encoding")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Method", rpc.Method)
	req.Header.Set("Mcp-Protocol-Version", api.MCPProtocolVersion)
	return true, nil
}
