package agentmcp_test

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/agentmcp"
	"github.com/onebox-faas/faas/pkg/api"
)

func TestOAuthMCPBoundCalls(t *testing.T) {
	var calls atomic.Int32
	var mode atomic.Value
	mode.Store("ok")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     int
			Method string
			Params struct {
				Name      string
				Arguments json.RawMessage
			}
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil || r.Method != "POST" || r.URL.Path != "/mcp" || r.Header.Get("Authorization") != "Bearer private-access" ||
			r.Header.Get("Mcp-Method") != req.Method || r.Header.Get("Mcp-Protocol-Version") != api.MCPProtocolVersion || r.Header.Get("Mcp-Name") != req.Params.Name {
			t.Error("unexpected MCP request")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		var result any
		switch req.Method {
		case "server/discover":
			result = map[string]any{"supportedVersions": []string{api.MCPProtocolVersion}, "capabilities": map[string]any{"tools": map[string]any{}}}
		case "tools/list":
			tool := map[string]any{"name": "publish", "inputSchema": map[string]any{"type": "object"}}
			tools := []any{tool}
			switch mode.Load() {
			case "duplicate":
				tools = append(tools, tool)
			case "reflected":
				tool["description"] = "private-access"
			case "session":
				w.Header().Set("Mcp-Session-Id", "private")
			case "redirect":
				http.Redirect(w, r, "/another", 307)
				return
			}
			result = map[string]any{"tools": tools}
		case "tools/call":
			calls.Add(1)
			if req.Params.Name != "publish" || string(req.Params.Arguments) != `{"value":9007199254740993}` {
				t.Error("wrong action")
			}
			switch mode.Load() {
			case "lost":
				_, _ = io.WriteString(w, "{")
				return
			case "wrong_id":
				req.ID++
			}
			result = map[string]any{"content": []any{map[string]string{"type": "text", "text": "done private-access private-refresh"}}}
		default:
			t.Error("unexpected method")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}))
	defer server.Close()
	live := true
	client := agentmcp.NewOAuthClient(server.Client(), server.URL+"/mcp", "private-access", []string{"private-refresh"}, func(context.Context) bool { return live })
	tool, err := client.Inspect(t.Context(), "publish")
	if err != nil || tool.Digest == "" || calls.Load() != 0 {
		t.Fatal("inspect", err)
	}
	args := json.RawMessage(`{"value":9007199254740993}`)
	out := client.Call(t.Context(), "publish", args)
	if out.Status != "completed" || !out.Redacted || strings.Contains(string(out.Result), "private-") {
		t.Fatal("unsafe result")
	}
	for _, m := range []string{"lost", "wrong_id"} {
		mode.Store(m)
		if client.Call(t.Context(), "publish", args).Status != "unknown" {
			t.Fatal("ambiguous call marked successful")
		}
	}
	for _, m := range []string{"duplicate", "session", "reflected", "redirect"} {
		mode.Store(m)
		if _, err := client.Inspect(t.Context(), "publish"); err == nil {
			t.Error("accepted catalog", m)
		}
	}
	live = false
	if client.Call(t.Context(), "publish", args).Status != "unknown" || calls.Load() != 3 {
		t.Fatal("sent a revoked call or retried a write")
	}
}

func TestOAuthMCPResponseSurvivesSendCutoff(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	send, closeWindow := context.WithCancel(ctx)
	defer closeWindow()
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
			return
		}
		calls.Add(1)
		// The response can be delivered only after the send window closes.
		<-send.Done()
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"content":[{"type":"text","text":"confirmed"}]}}`)
	}))
	defer server.Close()
	client := agentmcp.NewOAuthClient(server.Client(), server.URL, "access-token", nil, func(context.Context) bool { return true })
	trace := &httptrace.ClientTrace{
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				closeWindow()
			}
		},
	}
	out := client.CallBefore(httptrace.WithClientTrace(ctx, trace), send, "publish", json.RawMessage(`{}`), nil)
	if out.Status != "completed" || calls.Load() != 1 {
		t.Fatalf("sent action lost its result: %s, requests %d", out.Status, calls.Load())
	}
	if late := client.CallBefore(ctx, send, "publish", json.RawMessage(`{}`), nil); late.Status != "failed" || calls.Load() != 1 {
		t.Fatalf("closed window reached provider: %s, requests %d", late.Status, calls.Load())
	}
}

func TestOAuthMCPRechecksBeforeWritingPayload(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var connected atomic.Bool
	var payloads atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if body, err := io.ReadAll(r.Body); err == nil && len(body) != 0 {
			payloads.Add(1)
		}
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()

	client := agentmcp.NewOAuthClient(server.Client(), server.URL, "test-access", nil, func(context.Context) bool {
		return !connected.Load()
	})
	trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { connected.Store(true) }}
	out := client.CallBefore(httptrace.WithClientTrace(ctx, trace), ctx, "reviewed", json.RawMessage("{}"), nil)
	if !connected.Load() || out.Status != "failed" || payloads.Load() != 0 {
		t.Fatalf("dispatch with withdrawn authorization: status %q, payloads %d", out.Status, payloads.Load())
	}
}

func TestOAuthMCPApprovedCallUsesHTTP1(t *testing.T) {
	type received struct {
		protocol int
		body     bool
	}
	requests := make(chan received, 2)
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct{ ID int }
		err := json.NewDecoder(r.Body).Decode(&req)
		requests <- received{protocol: r.ProtoMajor, body: err == nil}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%d,"result":{"content":[]}}`, req.ID)
	}))
	server.EnableHTTP2 = true
	server.TLS = &tls.Config{NextProtos: []string{"h2", "http/1.1"}}
	server.StartTLS()
	defer server.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	live := true
	client := agentmcp.NewOAuthClient(server.Client(), server.URL, "test-access", nil, func(context.Context) bool { return live })
	args := json.RawMessage(`{}`)
	if out := client.Call(ctx, "direct", args); out.Status != "completed" {
		t.Fatalf("base transport returned %q", out.Status)
	}
	if got := <-requests; got != (received{protocol: 2, body: true}) {
		t.Fatalf("base transport request %+v", got)
	}
	if out := client.CallBefore(ctx, ctx, "reviewed", args, nil); out.Status != "completed" {
		t.Fatalf("approved dispatch returned %q", out.Status)
	}
	if got := <-requests; got != (received{protocol: 1, body: true}) {
		t.Fatalf("approved request %+v", got)
	}

	live = false
	if out := client.CallBefore(ctx, ctx, "reviewed", args, nil); out.Status != "failed" {
		t.Fatalf("preflight refusal returned %q", out.Status)
	}
	if len(requests) != 0 {
		t.Fatal("preflight refusal contacted the provider")
	}
	live = true
	if out := client.CallBefore(ctx, ctx, "reviewed", args, func(context.Context) bool { return false }); out.Status != "failed" {
		t.Fatalf("final authority refusal returned %q", out.Status)
	}
}

func TestOAuthMCPInspectionChecksApprovalProtocol(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":1,"result":{"content":[]}}`)
	}))
	server.EnableHTTP2 = true
	server.Config.Protocols = new(http.Protocols)
	server.Config.Protocols.SetHTTP2(true)
	server.StartTLS()
	defer server.Close()

	client := agentmcp.NewOAuthClient(server.Client(), server.URL, "test-access", nil, func(context.Context) bool { return true })
	if out := client.Call(t.Context(), "direct", json.RawMessage(`{}`)); out.Status != "completed" {
		t.Fatal("HTTP/2 control request failed", out.Status)
	}
	if _, err := client.Inspect(t.Context(), "publish"); err == nil || requests.Load() != 1 {
		t.Fatalf("HTTP/2-only provider passed approval preflight: %v, requests %d", err, requests.Load())
	}
}

// Streamable HTTP servers may answer with a one-message event stream and end
// tools/list with "nextCursor": null.
func TestOAuthMCPStreamedRepliesAndNullCursor(t *testing.T) {
	var mode atomic.Value
	mode.Store("ok")
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			ID     int
			Method string
			Params struct{ Cursor string }
		}
		if json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Error("bad request")
			return
		}
		var result any
		switch req.Method {
		case "server/discover":
			result = map[string]any{"supportedVersions": []string{api.MCPProtocolVersion}, "capabilities": map[string]any{"tools": map[string]any{}}}
		case "tools/list":
			if req.Params.Cursor == "" {
				result = map[string]any{"tools": []any{map[string]any{"name": "other", "inputSchema": map[string]any{"type": "object"}}}, "nextCursor": "page-2"}
			} else {
				result = map[string]any{"tools": []any{map[string]any{"name": "publish", "inputSchema": map[string]any{"type": "object"}}}, "nextCursor": nil}
			}
		case "tools/call":
			result = map[string]any{"content": []any{map[string]string{"type": "text", "text": "done"}}}
		}
		reply, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "event: message\ndata: {\"jsonrpc\":\"2.0\",\"method\":\"notifications/progress\",\"params\":{}}\n\n")
		if mode.Load() == "no_response" && req.Method == "tools/call" {
			return
		}
		_, _ = fmt.Fprintf(w, "event: message\r\ndata: %s\r\n\r\n", reply)
	}))
	defer server.Close()
	client := agentmcp.NewOAuthClient(server.Client(), server.URL+"/mcp", "private-access", nil, func(context.Context) bool { return true })
	tool, err := client.Inspect(t.Context(), "publish")
	if err != nil || tool.Name != "publish" || tool.Digest == "" {
		t.Fatal("inspect streamed catalog:", err)
	}
	args := json.RawMessage(`{}`)
	if out := client.Call(t.Context(), "publish", args); out.Status != "completed" {
		t.Fatalf("streamed call status %q", out.Status)
	}
	mode.Store("no_response")
	if out := client.Call(t.Context(), "publish", args); out.Status != "unknown" {
		t.Fatalf("stream without a response: status %q", out.Status)
	}
}
