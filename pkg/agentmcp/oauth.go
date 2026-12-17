// adr: 20261215203446
package agentmcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptrace"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/toolinvocation"
	"github.com/onebox-faas/faas/pkg/toolpublication"
)

var ErrUnavailable = errors.New("MCP provider unavailable")

// OAuthClient is confined to a single inspection or dispatch. The endpoint
// comes from the owner's immutable OAuth resource. Never follow redirects.
type OAuthClient struct {
	httpClient      http.Client
	endpoint, token string
	secrets         []string
	live            func(context.Context) bool
	id              int
}

func NewOAuthClient(client *http.Client, endpoint, token string, secrets []string, live func(context.Context) bool) *OAuthClient {
	c := &OAuthClient{httpClient: *client, endpoint: endpoint, token: token, secrets: append(slices.Clone(secrets), token), live: live}
	c.httpClient.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return c
}

type oauthPayload struct {
	io.ReadCloser
	allowed func() bool
}

func (p oauthPayload) Read(dst []byte) (int, error) {
	if !p.allowed() {
		return 0, ErrUnavailable
	}
	return p.ReadCloser.Read(dst)
}

func (c *OAuthClient) request(ctx context.Context, client *http.Client, method, name string, params map[string]any, allowed func() bool) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.id++
	params["_meta"] = map[string]any{
		"io.modelcontextprotocol/protocolVersion":    api.MCPProtocolVersion,
		"io.modelcontextprotocol/clientInfo":         map[string]string{"name": "gregale-agent-mcp", "version": "2"},
		"io.modelcontextprotocol/clientCapabilities": map[string]any{}}
	raw, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "method": method, "id": c.id, "params": params})
	if err != nil || len(raw) > api.MCPProbeMaxRequestBytes {
		return nil, ErrUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(raw))
	if err != nil || req.URL.Scheme != "https" || req.URL.User != nil || !c.live(ctx) {
		return nil, ErrUnavailable
	}
	req.GetBody = nil
	if allowed != nil {
		req.Body = oauthPayload{ReadCloser: req.Body, allowed: allowed}
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	req.Header.Set("Mcp-Protocol-Version", api.MCPProtocolVersion)
	req.Header.Set("Mcp-Method", method)
	if name != "" {
		req.Header.Set("Mcp-Name", name)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer func() { _ = resp.Body.Close() }()
	media, _, _ := strings.Cut(resp.Header.Get("Content-Type"), ";")
	if resp.StatusCode != http.StatusOK || !strings.EqualFold(strings.TrimSpace(media), "application/json") || len(resp.Header.Values("Mcp-Session-Id")) != 0 {
		return nil, ErrUnavailable
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, api.MCPProbeMaxResponseBytes+1))
	var reply struct {
		JSONRPC       string
		ID            int
		Error, Result json.RawMessage
	}
	if err != nil || len(body) > api.MCPProbeMaxResponseBytes || json.Unmarshal(body, &reply) != nil || reply.JSONRPC != "2.0" || reply.ID != c.id || reply.Error != nil || len(reply.Result) == 0 || reply.Result[0] != '{' {
		return nil, ErrUnavailable
	}
	return reply.Result, nil
}

type Tool struct {
	Name        string          `json:"name"`
	InputSchema json.RawMessage `json:"inputSchema"`
	Execution   struct {
		TaskSupport string `json:"taskSupport"`
	} `json:"execution"`
	Digest string `json:"-"`
}

// Inspect pins the complete provider definition. No annotation is allowed
// to turn an OAuth action into an unapproved call.
func (c *OAuthClient) Inspect(ctx context.Context, name string) (Tool, error) {
	raw, err := c.request(ctx, &c.httpClient, "server/discover", "", map[string]any{}, nil)
	var server struct {
		SupportedVersions []string
		Capabilities      struct{ Tools map[string]any }
	}
	if err != nil || json.Unmarshal(raw, &server) != nil || !slices.Contains(server.SupportedVersions, api.MCPProtocolVersion) || server.Capabilities.Tools == nil {
		return Tool{}, ErrUnavailable
	}
	params := map[string]any{}
	seen := map[string]bool{}
	var found Tool
	for range api.AgentMCPCatalogPages {
		raw, err = c.request(ctx, &c.httpClient, "tools/list", "", params, nil)
		var page struct {
			Tools      []json.RawMessage
			NextCursor json.RawMessage
		}
		if err != nil || json.Unmarshal(raw, &page) != nil || page.Tools == nil {
			return Tool{}, ErrUnavailable
		}
		for _, data := range page.Tools {
			var tool Tool
			if json.Unmarshal(data, &tool) != nil || tool.Name == "" {
				return Tool{}, ErrUnavailable
			}
			if tool.Name != name {
				continue
			}
			var schema struct{ Type string }
			if found.Name != "" || tool.Execution.TaskSupport == "required" || json.Unmarshal(tool.InputSchema, &schema) != nil || schema.Type != "object" {
				return Tool{}, ErrUnavailable
			}
			normalized, err := toolinvocation.CanonicalArguments(data)
			if err != nil || c.reflects(normalized) {
				return Tool{}, ErrUnavailable
			}
			found = tool
			found.Digest = toolpublication.Digest(normalized)
		}
		if page.NextCursor == nil && found.Name != "" {
			return found, nil
		}
		var cursor string
		if json.Unmarshal(page.NextCursor, &cursor) != nil || cursor == "" || len(cursor) > 1024 || seen[cursor] {
			return Tool{}, ErrUnavailable
		}
		seen[cursor] = true
		params = map[string]any{"cursor": cursor}
	}
	return Tool{}, ErrUnavailable
}

func (c *OAuthClient) reflects(raw []byte) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	for {
		token, err := d.Token()
		if errors.Is(err, io.EOF) {
			return false
		}
		if err != nil {
			return true
		}
		if s, ok := token.(string); ok {
			for _, secret := range c.secrets {
				if secret != "" && strings.Contains(s, secret) {
					return true
				}
			}
		}
	}
}

// CallBefore bounds connection and request writes by the send window. After
// the transport confirms the request was written, ctx bounds the response.
func (c *OAuthClient) CallBefore(ctx, sendCtx context.Context, name string, args json.RawMessage) api.ToolInvocationOutcome {
	requestCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stopSend := context.AfterFunc(sendCtx, cancel)
	defer stopSend()
	deadline, bounded := sendCtx.Deadline()
	windowClosed := func() bool {
		return sendCtx.Err() != nil || bounded && !time.Now().Before(deadline)
	}
	if windowClosed() {
		return api.ToolInvocationOutcome{Status: "failed"}
	}
	client := c.httpClient
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	transport, ok := base.(*http.Transport)
	if !ok {
		return api.ToolInvocationOutcome{Status: "failed"}
	}
	// Use a dedicated HTTP/1.1 connection for this write. HTTP/2 can queue
	// a body it has already read while waiting for flow control or its writer.
	writeTransport := transport.Clone()
	writeTransport.Protocols = new(http.Protocols)
	writeTransport.Protocols.SetHTTP1(true)
	writeTransport.TLSNextProto = nil
	if writeTransport.TLSClientConfig != nil {
		writeTransport.TLSClientConfig.NextProtos = []string{"http/1.1"}
	}
	writeTransport.DisableKeepAlives = true
	client.Transport = writeTransport
	defer writeTransport.CloseIdleConnections()

	trace := &httptrace.ClientTrace{
		GotConn: func(info httptrace.GotConnInfo) {
			// The HTTP/1.1 writer can report WroteRequest before its final
			// buffer flush. Keep the socket's write deadline through that flush.
			if windowClosed() || bounded && info.Conn.SetWriteDeadline(deadline) != nil {
				cancel()
			}
		},
		WroteRequest: func(result httptrace.WroteRequestInfo) {
			if result.Err == nil {
				if windowClosed() {
					cancel()
				} else {
					stopSend()
				}
			}
		},
	}
	// The HTTP/1.1 writer reads the body after acquiring the connection.
	// Only a request that passed this check may have reached the provider.
	var started atomic.Bool
	authorize := sync.OnceValue(func() bool {
		if windowClosed() || requestCtx.Err() != nil || !c.live(requestCtx) || windowClosed() || requestCtx.Err() != nil {
			cancel()
			return false
		}
		started.Store(true)
		return true
	})
	out := c.call(httptrace.WithClientTrace(requestCtx, trace), &client, name, args, authorize)
	if !started.Load() {
		return api.ToolInvocationOutcome{Status: "failed"}
	}
	return out
}

// Call is made once after a durable claim and a matching live catalog.
// Any unverifiable response is an unknown outcome. Never retry here.
func (c *OAuthClient) Call(ctx context.Context, name string, args json.RawMessage) api.ToolInvocationOutcome {
	return c.call(ctx, &c.httpClient, name, args, nil)
}

func (c *OAuthClient) call(ctx context.Context, client *http.Client, name string, args json.RawMessage, allowed func() bool) api.ToolInvocationOutcome {
	raw, err := c.request(ctx, client, "tools/call", name, map[string]any{"name": name, "arguments": args}, allowed)
	if err == nil {
		if out, e := toolinvocation.Result(raw, c.secrets...); e == nil && !c.reflects(out.Result) {
			return out
		}
	}
	return api.ToolInvocationOutcome{Status: "unknown"}
}
