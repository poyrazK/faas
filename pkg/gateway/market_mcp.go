package gateway

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// MCP services on the market host (ADR-20261224104108 §2). A buyer points
// its MCP client at the service's address. tools/call on a sold tool is paid
// for when it returns a result without isError; the handshake and the tool
// list are free. Everything that could hand out a paid result later, such as
// a resumed stream or a background task, is refused.

const (
	mcpMethodNotFound = -32601
	mcpInvalidParams  = -32602
)

// marketMCP is one request to an MCP service and what its answer said.
type marketMCP struct {
	id     json.RawMessage
	method string
	tool   string
	sold   []string
	// returned is set once the app returned the tool's result.
	returned bool
}

func (m *marketMCP) paid() bool { return m.method == "tools/call" }

// refuse is the JSON-RPC error for a request the marketplace does not carry.
func (m *marketMCP) refuse(code int, message string) []byte {
	id := m.id
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "error": map[string]any{"code": code, "message": message}})
	return raw
}

// readMarketMCP reads the buyer's request and leaves its exact bytes for the
// app. Refusal is a JSON-RPC answer; problem an HTTP one.
func readMarketMCP(r *http.Request, sold []string) (m *marketMCP, refusal []byte, problem *api.Problem) {
	m = &marketMCP{sold: sold}
	switch r.Method {
	case http.MethodDelete: // ends the session
		return m, nil, nil
	case http.MethodPost:
	default:
		// A GET stream could resume a paid answer.
		return nil, nil, marketMethodNotAllowed("an MCP service takes POST, and DELETE to end a session", "POST, DELETE")
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, api.MCPPolicyMaxRequestBytes+1))
	if err != nil {
		return nil, nil, api.ErrRequestBodyReadFailed()
	}
	if len(body) > api.MCPPolicyMaxRequestBytes {
		return nil, nil, api.NewProblem(http.StatusRequestEntityTooLarge, api.CodeValidation, "Request too large",
			"an MCP request may have at most "+strconv.Itoa(api.MCPPolicyMaxRequestBytes)+" bytes")
	}
	r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
	var envelope map[string]json.RawMessage
	if json.Unmarshal(body, &envelope) != nil || !mcpPolicyFieldsUnambiguous(body, "id", "method", "params", "result", "error") {
		return nil, nil, api.ErrValidation("expected one JSON-RPC message")
	}
	m.id = envelope["id"]
	if envelope["method"] == nil && (envelope["result"] != nil || envelope["error"] != nil) {
		return m, nil, nil // the client answers a question from the server
	}
	_ = json.Unmarshal(envelope["method"], &m.method)
	switch {
	case m.method == "initialize", m.method == "ping", m.method == "tools/list", strings.HasPrefix(m.method, "notifications/"):
		return m, nil, nil
	case m.method == "tools/call":
		return m, m.readTool(envelope["params"]), nil
	}
	return m, m.refuse(mcpMethodNotFound, "marketplace services support tools only"), nil
}

func (m *marketMCP) readTool(params json.RawMessage) []byte {
	var fields map[string]json.RawMessage
	if json.Unmarshal(params, &fields) != nil || !mcpPolicyFieldsUnambiguous(params, "name", "task") ||
		json.Unmarshal(fields["name"], &m.tool) != nil || !sameMCPID(m.id, m.id) {
		return m.refuse(mcpInvalidParams, "tools/call needs one tool name, and an id that is a string or a number")
	}
	if !slices.Contains(m.sold, m.tool) {
		return m.refuse(mcpInvalidParams, "this service does not sell the tool "+strconv.Quote(m.tool))
	}
	if fields["task"] != nil {
		return m.refuse(mcpInvalidParams, "marketplace services do not run tools as tasks")
	}
	return nil
}

// marketMCPHeaders are the protocol headers a buyer's client may send on.
// The gateway compares neither with the body, so Mcp-Method and Mcp-Name,
// which name the call again, stay behind.
var marketMCPHeaders = []string{"Mcp-Session-Id", "Mcp-Protocol-Version"}

// marketMCPWriter reads the app's answer on its way to the buyer. It settles
// a paid call before the message with the tool's result goes out.
type marketMCPWriter struct {
	call *marketCall
	mode int
	code int
	buf  bytes.Buffer
	err  error
}

const (
	mcpUndecided = iota
	mcpPassThrough
	mcpJSON
	mcpEvents
)

var (
	errMarketMCPAnswer  = errors.New("gateway: the MCP answer is too large to check")
	errMarketMCPUnnamed = errors.New("gateway: the MCP result does not name its call")
)

func (w *marketMCPWriter) Header() http.Header         { return w.call.Header() }
func (w *marketMCPWriter) Unwrap() http.ResponseWriter { return w.call }

func (w *marketMCPWriter) WriteHeader(code int) {
	if code < http.StatusOK {
		w.call.WriteHeader(code)
		return
	}
	if w.mode != mcpUndecided {
		return
	}
	w.code = code
	media, _, _ := mime.ParseMediaType(w.Header().Get("Content-Type"))
	checked := w.call.mcp.paid() || w.call.mcp.method == "tools/list"
	switch {
	case !checked || code > 299:
		w.mode = mcpPassThrough
		w.call.WriteHeader(code)
	case media == "text/event-stream":
		w.mode = mcpEvents
		w.Header().Del("Content-Length")
		w.call.WriteHeader(code)
	default:
		w.mode = mcpJSON
	}
}

func (w *marketMCPWriter) Write(b []byte) (int, error) {
	if w.mode == mcpUndecided {
		w.WriteHeader(http.StatusOK)
	}
	if w.mode == mcpPassThrough {
		return w.call.Write(b)
	}
	if w.err != nil {
		return 0, w.err
	}
	if w.buf.Len()+len(b) > api.MarketMCPAnswerMaxBytes {
		w.err = errMarketMCPAnswer
		return 0, w.err
	}
	w.buf.Write(b)
	if w.mode == mcpEvents {
		if w.err = w.sendEvents(); w.err != nil {
			return 0, w.err
		}
	}
	return len(b), nil
}

func (w *marketMCPWriter) Flush() {
	if w.mode == mcpPassThrough || w.mode == mcpEvents {
		w.call.Flush()
	}
}

// sendEvents forwards every complete event in the buffer.
func (w *marketMCPWriter) sendEvents() error {
	for {
		event, ok := cutEvent(&w.buf)
		if !ok {
			return nil
		}
		event, err := w.checkEvent(event)
		if err != nil {
			return err
		}
		if _, err := w.call.Write(event); err != nil {
			return err
		}
	}
}

// cutEvent takes one server-sent event, with the blank line that ends it.
func cutEvent(buf *bytes.Buffer) ([]byte, bool) {
	raw, end := buf.Bytes(), -1
	for _, blank := range []string{"\n\n", "\r\n\r\n", "\r\r", "\n\r\n"} {
		if i := bytes.Index(raw, []byte(blank)); i >= 0 && (end < 0 || i+len(blank) < end) {
			end = i + len(blank)
		}
	}
	if end < 0 {
		return nil, false
	}
	return bytes.Clone(buf.Next(end)), true
}

func (w *marketMCPWriter) checkEvent(event []byte) ([]byte, error) {
	var data [][]byte
	var other []byte
	for line := range bytes.Lines(bytes.ReplaceAll(bytes.ReplaceAll(event, []byte("\r\n"), []byte("\n")), []byte("\r"), []byte("\n"))) {
		line = bytes.TrimSuffix(line, []byte("\n"))
		if value, ok := bytes.CutPrefix(line, []byte("data:")); ok {
			data = append(data, bytes.TrimPrefix(value, []byte(" ")))
		} else if len(line) > 0 && !bytes.HasPrefix(line, []byte("id:")) {
			// Without event IDs a client does not try to resume.
			other = append(append(other, line...), '\n')
		}
	}
	if len(data) == 0 {
		return append(other, '\n'), nil
	}
	message, err := w.checkMessage(bytes.Join(data, []byte("\n")))
	if err != nil {
		return nil, err
	}
	out := other
	for line := range bytes.SplitSeq(message, []byte("\n")) {
		out = append(append(append(out, "data: "...), line...), '\n')
	}
	return append(out, '\n'), nil
}

// checkMessage settles a paid call when message is its result, and drops the
// tools a listing does not sell from a tool list. A buyer's client may accept a
// result that does not name its call exactly, so such a result is held back:
// passed on, it would be free.
func (w *marketMCPWriter) checkMessage(message []byte) ([]byte, error) {
	m := w.call.mcp
	var envelope map[string]json.RawMessage
	if json.Unmarshal(message, &envelope) != nil {
		if m.paid() && json.Valid(message) {
			return nil, errMarketMCPUnnamed // a batch, which MCP no longer has
		}
		return message, nil
	}
	if envelope["method"] != nil {
		return message, nil
	}
	if !m.paid() {
		return m.filterTools(message, envelope), nil
	}
	if !mcpResultComplete(envelope["result"]) {
		return message, nil
	}
	if !sameMCPID(envelope["id"], m.id) {
		return nil, errMarketMCPUnnamed
	}
	m.returned = true
	w.call.settle(true)
	return message, w.call.settleErr
}

// mcpResultComplete reports a tool result that is not an error and not a
// request for more input.
func mcpResultComplete(raw json.RawMessage) bool {
	var result struct {
		IsError    bool   `json:"isError"`
		ResultType string `json:"resultType"`
	}
	return len(raw) > 0 && string(raw) != "null" && json.Unmarshal(raw, &result) == nil && !result.IsError &&
		(result.ResultType == "" || result.ResultType == "complete")
}

// sameMCPID compares two JSON-RPC IDs by value, as clients do: an app may
// answer 1 to a call named 1.0. Only strings and numbers are IDs.
func sameMCPID(a, b json.RawMessage) bool {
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

func (m *marketMCP) filterTools(message []byte, envelope map[string]json.RawMessage) []byte {
	var result map[string]json.RawMessage
	var tools []json.RawMessage
	if json.Unmarshal(envelope["result"], &result) != nil || json.Unmarshal(result["tools"], &tools) != nil {
		return message
	}
	kept := make([]json.RawMessage, 0, len(tools))
	for _, tool := range tools {
		var named struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(tool, &named) == nil && slices.Contains(m.sold, named.Name) {
			kept = append(kept, tool)
		}
	}
	var err error
	if result["tools"], err = json.Marshal(kept); err != nil {
		return message
	}
	if envelope["result"], err = json.Marshal(result); err != nil {
		return message
	}
	out, err := json.Marshal(envelope)
	if err != nil {
		return message
	}
	return out
}

// end sends what the writer still holds, once the app has answered.
func (w *marketMCPWriter) end() {
	switch {
	case w.mode == mcpUndecided || w.mode == mcpPassThrough:
		return
	case w.err != nil && w.mode == mcpEvents:
		panic(http.ErrAbortHandler)
	case w.err != nil:
		w.fail(http.StatusBadGateway, "the service's answer is too large")
		return
	case w.mode == mcpEvents:
		// An event without its blank line is not one; clients drop it too.
		return
	}
	message, err := w.checkMessage(w.buf.Bytes())
	if errors.Is(err, errMarketMCPUnnamed) {
		w.fail(http.StatusBadGateway, "the service's result does not name this call, so it was withheld; the call is free")
		return
	}
	if err != nil {
		w.fail(http.StatusServiceUnavailable, "the charge could not be stored, so the result was withheld; the call is free")
		return
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(message)))
	w.call.WriteHeader(w.code)
	_, _ = w.call.Write(message)
}

func (w *marketMCPWriter) fail(status int, detail string) {
	w.Header().Del("Content-Length")
	api.WriteProblem(w.call, api.NewProblem(status, api.CodeCapacity, "No answer", detail))
}
