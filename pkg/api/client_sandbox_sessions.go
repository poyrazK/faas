package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

// Sandbox session calls the management MCP makes (ADR-20261128213000):
// change and ports on the control plane, and the data plane
// (ADR-20261027090013 §3), which takes the session token instead of the
// account credential. The control-plane reads and create, pause, resume,
// fork and close are in client_sandboxes.go.

// UpdateSandbox changes a session's idle timeout, lifetime or volume size
// within the plan's limits.
func (c *Client) UpdateSandbox(ctx context.Context, id string, req UpdateSandboxRequest) (Sandbox, error) {
	var out Sandbox
	return out, c.do(ctx, http.MethodPatch, "/v1/sandboxes/"+url.PathEscape(id), req, &out)
}

// SandboxUsage reads a session's measured usage and its unbilled estimate
// (ADR-20261214155209 §1).
func (c *Client) SandboxUsage(ctx context.Context, id string) (SandboxUsage, error) {
	var out SandboxUsage
	return out, c.do(ctx, http.MethodGet, "/v1/sandboxes/"+url.PathEscape(id)+"/usage", nil, &out)
}

// SandboxUsageReport reads the account's billed sandbox running time, grouped
// by a label's values when groupBy is set. A zero from or to takes the
// server's default, the current UTC month so far.
func (c *Client) SandboxUsageReport(ctx context.Context, groupBy string, from, to time.Time) (SandboxUsageReport, error) {
	q := url.Values{}
	if groupBy != "" {
		q.Set("group_by", groupBy)
	}
	if !from.IsZero() {
		q.Set("from", from.UTC().Format(time.RFC3339))
	}
	if !to.IsZero() {
		q.Set("to", to.UTC().Format(time.RFC3339))
	}
	path := "/v1/sandbox-usage"
	if len(q) > 0 {
		path += "?" + q.Encode()
	}
	var out SandboxUsageReport
	return out, c.do(ctx, http.MethodGet, path, nil, &out)
}

// SandboxStats reads a running session's live CPU, memory, network and disk
// with its session token (ADR-20261214155209 §2).
func (c *Client) SandboxStats(ctx context.Context, id, token string) (SandboxStats, error) {
	var out SandboxStats
	raw, err := c.SandboxData(ctx, id, token, http.MethodGet, "/stats", nil, nil)
	if err != nil {
		return out, err
	}
	return out, json.Unmarshal(raw, &out)
}

// ExposeSandboxPort gives a guest port a preview URL; a private port's
// answer carries its preview token.
func (c *Client) ExposeSandboxPort(ctx context.Context, id string, req ExposeSandboxPortRequest) (SandboxPort, error) {
	var out SandboxPort
	return out, c.do(ctx, http.MethodPost, "/v1/sandboxes/"+url.PathEscape(id)+"/ports", req, &out)
}

// ListSandboxPorts lists a session's exposed ports.
func (c *Client) ListSandboxPorts(ctx context.Context, id string) (SandboxPortList, error) {
	var out SandboxPortList
	return out, c.do(ctx, http.MethodGet, "/v1/sandboxes/"+url.PathEscape(id)+"/ports", nil, &out)
}

// GetSandboxPort reads one exposed port; a private port's answer carries a
// fresh preview token.
func (c *Client) GetSandboxPort(ctx context.Context, id string, port int) (SandboxPort, error) {
	var out SandboxPort
	return out, c.do(ctx, http.MethodGet, "/v1/sandboxes/"+url.PathEscape(id)+"/ports/"+strconv.Itoa(port), nil, &out)
}

// CreateSandboxPreviewToken mints a private port's preview token carrying
// user data for the app on that port.
func (c *Client) CreateSandboxPreviewToken(ctx context.Context, id string, port int, req CreateSandboxPreviewTokenRequest) (SandboxPreviewToken, error) {
	var out SandboxPreviewToken
	return out, c.do(ctx, http.MethodPost, "/v1/sandboxes/"+url.PathEscape(id)+"/ports/"+strconv.Itoa(port)+"/tokens", req, &out)
}

// CloseSandboxPort stops a port's preview URL answering.
func (c *Client) CloseSandboxPort(ctx context.Context, id string, port int) error {
	return c.do(ctx, http.MethodDelete, "/v1/sandboxes/"+url.PathEscape(id)+"/ports/"+strconv.Itoa(port), nil, nil)
}

// SandboxForegroundExecResult answers a foreground sandbox command.
type SandboxForegroundExecResult struct {
	SandboxCommandTermination
	Stdout          string               `json:"stdout"`
	Stderr          string               `json:"stderr"`
	ExitCode        int                  `json:"exit_code"`
	Signal          int                  `json:"signal,omitempty"`
	TimedOut        bool                 `json:"timed_out,omitempty"`
	Killed          bool                 `json:"killed,omitempty"`
	OutputTruncated bool                 `json:"output_truncated,omitempty"`
	WallTimeSeconds float64              `json:"wall_time_s"`
	Usage           *SandboxCommandUsage `json:"usage,omitempty"`
}

// SandboxData makes one JSON data-plane call on a session with its session
// token: op is the path after /v1/sandboxes/{id} ("/exec", "/files:list").
// The answer is the guest's result as sent.
func (c *Client) SandboxData(ctx context.Context, id, token, method, op string, query url.Values, body any) (json.RawMessage, error) {
	if token == "" {
		return nil, errors.New("api: sandbox session token is required")
	}
	client := c
	if method == http.MethodPost && op == "/exec" && c.deployHTTP != nil {
		// Foreground exec can wait for a result longer than ordinary JSON calls.
		long := *c
		long.http = c.deployHTTP
		client = &long
	}
	session := client.sandboxSession(token)
	path := sandboxDataPath(id, op, query)
	var out json.RawMessage
	return out, session.doWithoutIdempotencyKey(ctx, method, path, body, &out)
}

// ReadSandboxFile reads at most max bytes of a workspace file; truncated
// reports that the file holds more.
func (c *Client) ReadSandboxFile(ctx context.Context, id, token, path string, max int64) (data []byte, truncated bool, err error) {
	if max <= 0 || max > maxResponseBodyBytes {
		return nil, false, fmt.Errorf("api: sandbox file read limit must be from 1 to %d bytes", maxResponseBodyBytes)
	}
	resp, err := c.sandboxRaw(ctx, id, token, http.MethodGet, "/files", url.Values{"path": {path}}, nil, "")
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err = io.ReadAll(io.LimitReader(resp.Body, max+1))
	if err != nil {
		return nil, false, fmt.Errorf("read sandbox file: %w", err)
	}
	if int64(len(data)) > max {
		return data[:max], true, nil
	}
	return data, false, nil
}

// WriteSandboxFile replaces a workspace file with data, creating missing
// parent directories when parents is set.
func (c *Client) WriteSandboxFile(ctx context.Context, id, token, path string, data []byte, parents bool) (json.RawMessage, error) {
	q := url.Values{"path": {path}}
	if parents {
		q.Set("parents", "true")
	}
	resp, err := c.sandboxRaw(ctx, id, token, http.MethodPut, "/files", q, bytes.NewReader(data), "application/octet-stream")
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	out, err := readBoundedResponse(resp, maxResponseBodyBytes)
	return json.RawMessage(out), err
}

// SandboxDataTimeout bounds one data-plane call. A foreground command
// answers only when it ends, so the bound is longer than
// DefaultClientTimeout; callers keep their commands shorter than it.
const SandboxDataTimeout = 90 * time.Second

// sandboxDataTransport is the default transport with SandboxDataTimeout as
// its response-header timeout, shared so data-plane calls pool connections.
var sandboxDataTransport = sync.OnceValue(func() http.RoundTripper {
	return newClientTransportWithHeaderTimeout(SandboxDataTimeout)
})

// sandboxSession is the client with the session token as its credential.
// Redirects are not followed, so the token never leaves the API origin.
func (c *Client) sandboxSession(token string) *Client {
	return c.sandboxSessionWithTimeout(token, SandboxDataTimeout, sandboxDataTransport)
}

func (c *Client) sandboxSessionWithTimeout(token string, timeout time.Duration, transport func() http.RoundTripper) *Client {
	session := *c
	session.token = token
	session.cache = nil
	cli := *c.http
	cli.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	if cli.Timeout != 0 && cli.Timeout < timeout {
		cli.Timeout = timeout
	}
	// Only the default transport is swapped; a caller's own transport
	// (tests, custom TLS) is kept as configured.
	if _, ok := cli.Transport.(agentReasonTransport); ok {
		cli.Transport = transport()
	}
	session.http = &cli
	return &session
}

// sandboxRaw sends a data-plane request whose body or answer is file bytes.
// A non-2xx answer comes back as an *APIError.
func (c *Client) sandboxRaw(ctx context.Context, id, token, method, op string, query url.Values, body io.Reader, contentType string) (*http.Response, error) {
	if token == "" {
		return nil, errors.New("api: sandbox session token is required")
	}
	session := c.sandboxSession(token)
	req, err := http.NewRequestWithContext(ctx, method, session.baseURL+sandboxDataPath(id, op, query), body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := session.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach the API: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer func() { _ = resp.Body.Close() }()
		data, err := readBoundedResponse(resp, maxResponseBodyBytes)
		if err != nil {
			return nil, err
		}
		return nil, apiErrorFromResponse(resp, data)
	}
	return resp, nil
}

func sandboxDataPath(id, op string, query url.Values) string {
	path := "/v1/sandboxes/" + url.PathEscape(id) + op
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	return path
}
