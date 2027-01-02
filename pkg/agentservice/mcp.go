package agentservice

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/onebox-faas/faas/pkg/api"
)

// replyMaxBytes bounds one answer of an MCP server.
const replyMaxBytes = 4 << 20

// readMCP lists the tools of an MCP server.
func readMCP(ctx context.Context, client *http.Client, source api.WebAgentServiceSource) (*Service, error) {
	u, err := Address(source.MCP)
	if err != nil {
		return nil, err
	}
	transport := &keyTransport{base: client.Transport, host: u.Host, authorization: source.Authorization}
	own := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return errors.New("the address leads to another one; use the address it ends at")
	}}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "gregale-web-agent", Version: "1"}, nil).
		Connect(ctx, &mcp.StreamableClientTransport{Endpoint: u.String(), HTTPClient: own, DisableStandaloneSSE: true, MaxRetries: -1, MaxEventSize: replyMaxBytes}, nil)
	if err != nil {
		return nil, transport.explain(err)
	}
	defer func() { _ = session.Close() }()
	started := session.InitializeResult()
	out := &Service{Kind: api.WebAgentServiceMCP, URL: u.String(), Protocol: started.ProtocolVersion}
	if info := started.ServerInfo; info != nil {
		if out.Title = line(info.Title, titleMaxChars); out.Title == "" {
			out.Title = line(info.Name, titleMaxChars)
		}
	}
	read := 0
	for tool, err := range session.Tools(ctx, nil) {
		if err != nil {
			return nil, transport.explain(err)
		}
		if read++; read > api.WebAgentServiceOffersMax+keepNamesMax {
			break
		}
		out.addTool(tool)
	}
	return out, nil
}

func (s *Service) addTool(tool *mcp.Tool) {
	if tool.Name == "" || len(tool.Name) > 128 || line(tool.Name, len(tool.Name)) != tool.Name {
		s.skip(tool.Name, errors.New("its name cannot be used"))
		return
	}
	action := Action{WebAgentServiceActionOffer: api.WebAgentServiceActionOffer{Name: tool.Name, Title: line(tool.Title, titleMaxChars), Description: prose(tool.Description, api.WebAgentServiceTextMaxChars)}}
	if hints := tool.Annotations; hints != nil {
		action.ReadOnly = hints.ReadOnlyHint
		if action.Title == "" {
			action.Title = line(hints.Title, titleMaxChars)
		}
	}
	root, _ := tool.InputSchema.(map[string]any)
	schema, err := newSchemas(root).object(root)
	if err != nil {
		s.skip(tool.Name, err)
		return
	}
	s.add(action, schema)
}

// keyTransport sends the key to the service only, and remembers a refusal:
// the MCP library reports one in words only.
type keyTransport struct {
	base          http.RoundTripper
	host          string
	authorization string
	refused       atomic.Bool
}

func (t *keyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if t.authorization != "" && req.URL.Scheme == "https" && req.URL.Host == t.host {
		req = req.Clone(req.Context())
		req.Header.Set("Authorization", t.authorization)
	}
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	res, err := base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		t.refused.Store(true)
	}
	res.Body = &limited{res.Body, replyMaxBytes}
	return res, nil
}

func (t *keyTransport) explain(err error) error {
	switch {
	case t.refused.Load() && t.authorization == "":
		return ErrNeedsKey
	case t.refused.Load():
		return ErrKeyRefused
	case errors.Is(err, context.DeadlineExceeded):
		return errors.New("the MCP server did not answer in time")
	}
	return fmt.Errorf("this address does not answer as an MCP server: %w", err)
}

// limited fails a body that is too large instead of ending it early.
type limited struct {
	io.ReadCloser
	left int64
}

func (l *limited) Read(p []byte) (int, error) {
	n, err := l.ReadCloser.Read(p)
	if l.left -= int64(n); l.left < 0 {
		return 0, errors.New("the service sent too much")
	}
	return n, err
}
