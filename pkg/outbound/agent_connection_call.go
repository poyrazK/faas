package outbound

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"go.opentelemetry.io/otel/trace"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

// invoke makes the call. The text it returns is the gateway's own or the
// server's, never an error's: an error may quote a URL or a header.
//
// It is made a second time in one case: a provider answered 401, which a
// server does before it acts, and the grant could be renewed.
func (t *connectionTool) invoke(ctx context.Context, run AgentRunIdentity, target connectionTarget, raw json.RawMessage) (string, *CapabilityImage, bool) {
	got := t.once(ctx, run, target, raw)
	if target.grant != nil && got.unauthorized() {
		next, err := t.connections.renewed(ctx, run, target)
		if err != nil {
			return capabilityFailure(t.Name(), err), nil, true
		}
		target, got = next, t.once(ctx, run, next, raw)
	}
	switch {
	case got.err != nil:
		return capabilityFailure(t.Name(), got.err), nil, true
	case got.callErr != nil:
		return t.callFailure(got.callErr, got.sent, target), nil, true
	case got.result.NeedsInput():
		return t.Name() + ": the server asked for input, which cannot be given here; the call did not finish", nil, true
	}
	text, image := connectionResult(got.result, target.authorization)
	return text, image, got.result.IsError
}

// connectionAttempt is what one session came to: err when no call was made,
// callErr when the call has no result.
type connectionAttempt struct {
	result       *mcp.CallToolResult
	err, callErr error
	sent         connectionExchange
}

func (a connectionAttempt) unauthorized() bool {
	return errors.Is(a.err, errServerUnauthorized) || a.callErr != nil && a.sent.status == http.StatusUnauthorized
}

func (t *connectionTool) once(ctx context.Context, run AgentRunIdentity, target connectionTarget, raw json.RawMessage) connectionAttempt {
	arguments := json.RawMessage(bytes.TrimSpace(raw))
	if len(arguments) == 0 || string(arguments) == "null" {
		arguments = json.RawMessage("{}")
	}
	var got connectionAttempt
	got.err = t.connections.session(ctx, run, target, func(ctx context.Context, cs *mcp.ClientSession, transport *connectionTransport) error {
		// Admission and the handshake took time: check the run once more.
		if _, err := t.authorize(ctx, run, raw); err != nil {
			return err
		}
		transport.startCall()
		got.result, got.callErr = cs.CallTool(ctx, &mcp.CallToolParams{Name: t.tool, Arguments: arguments})
		got.sent = transport.call()
		return nil
	})
	return got
}

// callFailure says what the run may assume about a call without a result.
// Only a refusal the server sent proves that nothing happened.
func (t *connectionTool) callFailure(err error, sent connectionExchange, target connectionTarget) string {
	var refused *jsonrpc.Error
	switch {
	case !sent.sent:
		return t.Name() + ": the MCP server could not be reached; the call was not sent"
	case sent.status == http.StatusUnauthorized || sent.status == http.StatusForbidden:
		return fmt.Sprintf("%s: the MCP server refused %s (HTTP %d)", t.Name(), target.credential(), sent.status)
	case errors.As(err, &refused) && !clientErrorCode(refused.Code):
		return fmt.Sprintf("%s: the MCP server answered with an error (%d): %s", t.Name(), refused.Code,
			safetext.Truncate(withoutCredential(refused.Message, target.authorization), 1024))
	case sent.status >= 400 && sent.status < 500:
		return fmt.Sprintf("%s: the MCP server rejected the call (HTTP %d)", t.Name(), sent.status)
	}
	return t.Name() + ": the MCP server gave no usable reply. The call may have happened; check before making it again"
}

// clientErrorCode reports the codes the MCP library gives its own errors: the
// client or server is closing, or the transport failed. They look like a
// server's answer and are not one, so the call may have happened.
func clientErrorCode(code int64) bool { return code >= -32005 && code <= -32003 }

// clientContext keeps a request's deadline, cancellation, approval and tool
// call, and hides its other values. The MCP library keeps the protocol version of
// the run's request there, and its client would send that version to the
// seller's server in place of the one it negotiates.
type clientContext struct{ context.Context }

func (c clientContext) Value(key any) any {
	switch key.(type) {
	case runToolApprovalKey, toolCallKey:
		return c.Context.Value(key)
	}
	return nil
}

// session admits one use of the server's integration, connects, runs do and
// releases the admission. A returned error is a capabilityRefusal, one of
// the gateway's own errors or do's.
func (a *AgentConnections) session(ctx context.Context, run AgentRunIdentity, target connectionTarget,
	do func(context.Context, *mcp.ClientSession, *connectionTransport) error) error {
	//nolint:contextcheck // clientContext inherits ctx's deadline and cancellation; the linter does not follow a wrapper type.
	ctx, cancel := context.WithTimeout(trace.ContextWithSpan(clientContext{ctx}, trace.SpanFromContext(ctx)), api.TenantConnectionCallTimeoutSec*time.Second)
	defer cancel()
	transport := &connectionTransport{base: a.handler.Client.Transport, target: target, run: run,
		left: api.TenantConnectionResponseMaxBytes}
	lease, err := a.admit(ctx, target)
	if lease.id != "" {
		defer func() { a.release(ctx, target.integration, lease, transport.last()) }()
	}
	if err != nil {
		return err
	}
	ctx, stop := context.WithDeadline(ctx, lease.deadline)
	defer stop()
	client := mcp.NewClient(&mcp.Implementation{Name: "gregale-agent-gateway", Version: "1"}, &mcp.ClientOptions{
		// No sampling, elicitation or roots: nobody is there to answer.
		Capabilities:   &mcp.ClientCapabilities{},
		MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
	})
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: target.endpoint,
		HTTPClient: &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		// A reconnect could repeat a call whose reply was lost.
		MaxRetries: -1, DisableStandaloneSSE: true, MaxEventSize: api.TenantConnectionResponseMaxBytes}, nil)
	if err != nil {
		if status := transport.last().status; status == http.StatusUnauthorized || status == http.StatusForbidden {
			refusal := capabilityRefusal(fmt.Sprintf("the MCP server refused %s (HTTP %d); the call was not sent", target.credential(), status))
			if status == http.StatusUnauthorized {
				return errors.Join(refusal, errServerUnauthorized)
			}
			return refusal
		}
		return capabilityRefusal("could not connect to the MCP server; the call was not sent")
	}
	defer func() { _ = cs.Close() }()
	return do(ctx, cs, transport)
}

// errServerUnauthorized marks a 401: the credential was refused and the
// server did nothing.
var errServerUnauthorized = errors.New("the MCP server answered 401")

type connectionLease struct {
	id       string
	deadline time.Time
	decision Decision
}

// admit takes the integration's limits, cooldown and circuit breaker for one
// session. A lease with an ID must be released even with an error. A
// provider's calls have no integration to admit them: the run's tool-call
// budget and the provider's own limits bound them.
func (a *AgentConnections) admit(ctx context.Context, target connectionTarget) (connectionLease, error) {
	if target.grant != nil {
		return connectionLease{deadline: time.Now().Add(api.TenantConnectionCallTimeoutSec * time.Second)}, nil
	}
	h, i := a.handler, target.integration
	d, err := h.Backend.Admit(ctx, AdmissionSpec{IntegrationID: i.ID, AgentRun: true,
		RatePerSecond: i.RatePerSecond, Burst: i.Burst, MaxInFlight: i.MaxInFlight, DailyRequestLimit: i.DailyRequestLimit,
		LeaseTTL: i.RequestTimeout, PolicyRevision: i.PolicyRevision,
		CircuitBreakerFailureThreshold: i.CircuitBreakerFailureThreshold, CircuitBreakerOpenSeconds: i.CircuitBreakerOpenSeconds,
		RetryBudgetPerMinute: i.RetryBudgetPerMinute})
	if err != nil {
		return connectionLease{}, err
	}
	if !d.Granted {
		return connectionLease{}, connectionLimited(d.Reason, d.RetryAfter)
	}
	lease := connectionLease{id: d.LeaseID, deadline: d.LeaseDeadline, decision: d}
	if clock, ok := h.Backend.(interface{ leaseNow() time.Time }); ok {
		lease.deadline = time.Now().Add(d.LeaseDeadline.Sub(clock.leaseNow()))
	}
	if cooldown, ok := h.Backend.(ProviderCooldownBackend); ok {
		gate := d.ProviderGate
		if gate == nil {
			read, err := cooldown.AllowProviderRequest(ctx, i.ID, i.PolicyRevision)
			if err != nil {
				return lease, err
			}
			gate = &read
		}
		if !gate.Allowed {
			return lease, connectionLimited(ReasonProviderCooldown, gate.RetryAfter)
		}
	}
	if d.CircuitBreakerFailureThreshold > 0 && !d.CircuitClosed {
		circuit, ok := h.Backend.(CircuitBreakerBackend)
		if !ok {
			return lease, errors.New("the admission backend has no circuit breaker")
		}
		gate, err := circuit.AllowCircuit(ctx, i.ID, d.LeaseID, d.CircuitBreakerFailureThreshold, d.CircuitBreakerOpenSeconds)
		if err != nil {
			return lease, err
		}
		if !gate.Allowed {
			return lease, connectionLimited(ReasonCircuitOpen, gate.RetryAfter)
		}
	}
	return lease, nil
}

func connectionLimited(reason string, retryAfter time.Duration) error {
	text := "the integration's limits refused the call (" + reason + "); it was not sent"
	if retryAfter > 0 {
		text += "; try again in " + retryAfterSeconds(retryAfter) + " seconds"
	}
	return capabilityRefusal(text)
}

// release ends the admission with what the last exchange says about the
// server. Its writes must not depend on the call's context.
func (a *AgentConnections) release(ctx context.Context, i Integration, lease connectionLease, last connectionExchange) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), capabilityChargeTimeout)
	defer cancel()
	d := lease.decision
	if circuit, ok := a.handler.Backend.(CircuitBreakerBackend); ok && d.CircuitBreakerFailureThreshold > 0 && last.outcome != "" {
		_ = circuit.RecordCircuitOutcome(ctx, i.ID, lease.id, d.CircuitBreakerFailureThreshold, d.CircuitBreakerOpenSeconds, last.outcome)
	}
	if cooldown, ok := a.handler.Backend.(ProviderCooldownBackend); ok && last.retryAfter > 0 {
		_ = cooldown.RecordProviderCooldown(ctx, i.ID, i.PolicyRevision, last.retryAfter)
	}
	// An unreleased lease ends by itself at its deadline.
	_ = a.handler.Backend.Release(ctx, i.ID, lease.id)
}

// connectionExchange is what one HTTP request to the server came to.
type connectionExchange struct {
	sent       bool
	status     int
	retryAfter time.Duration
	outcome    CircuitBreakerOutcome
}

// connectionTransport sends one session's requests to exactly one URL, with
// the credential and the run's identity. The MCP client never holds either.
type connectionTransport struct {
	base   http.RoundTripper
	target connectionTarget
	run    AgentRunIdentity

	mu      sync.Mutex
	left    int64
	calling bool
	latest  connectionExchange
	called  *connectionExchange
}

// startCall marks the next POST as the tool call.
func (t *connectionTransport) startCall() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.calling = true
}

// call is the tool call's exchange, zero when it never started.
func (t *connectionTransport) call() connectionExchange {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.called == nil {
		return connectionExchange{}
	}
	return *t.called
}

func (t *connectionTransport) last() connectionExchange {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.latest
}

func (t *connectionTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.String() != t.target.endpoint {
		return nil, errors.New("a connection reaches only its own MCP endpoint")
	}
	if !t.target.allows(req.Method, req.URL.EscapedPath()) {
		// The client may end a session with DELETE. A server need not
		// support that, and an integration need not allow it.
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return &http.Response{StatusCode: http.StatusMethodNotAllowed, Status: "405 Method Not Allowed", Proto: "HTTP/1.1",
			ProtoMajor: 1, ProtoMinor: 1, Header: http.Header{}, Body: http.NoBody, Request: req}, nil
	}
	ctx := req.Context()
	req = req.Clone(ctx)
	req.Header.Set("Authorization", t.target.authorization)
	req.Header.Del(api.AgentConnectionRunHeader)
	req.Header.Del(api.AgentConnectionTenantHeader)
	req.Header.Del(api.SandboxMCPSandboxHeader)
	// Only the seller's own server learns whose run or session it is.
	switch {
	case t.target.grant != nil:
	case t.run.SandboxID != "":
		req.Header.Set(api.SandboxMCPSandboxHeader, t.run.SandboxID)
	default:
		setRunTrace(ctx, req.Header, t.run)
		req.Header.Set(api.AgentConnectionRunHeader, t.run.RunID)
	}
	if t.target.grant == nil && t.run.TenantID != "" {
		req.Header.Set(api.AgentConnectionTenantHeader, t.run.TenantID)
	}
	exchange := &connectionExchange{sent: true}
	t.mu.Lock()
	if req.Method == http.MethodPost && t.calling {
		t.calling, t.called = false, exchange
	}
	t.mu.Unlock()
	resp, err := t.base.RoundTrip(req)
	t.mu.Lock()
	defer t.mu.Unlock()
	var dial *net.OpError
	if errors.As(err, &dial) && dial.Op == "dial" {
		exchange.sent = false
	}
	exchange.outcome = outboundCircuitOutcome(resp, err)
	if resp != nil {
		exchange.status = resp.StatusCode
		if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusServiceUnavailable {
			if delay, ok := parseRetryAfter(resp.Header.Get("Retry-After"), time.Now()); ok {
				exchange.retryAfter = delay
			}
		}
		resp.Body = &connectionBody{ReadCloser: resp.Body, transport: t}
	}
	if req.Method == http.MethodPost {
		t.latest = *exchange
	}
	return resp, err
}

// connectionBody counts a response against the session's byte limit.
type connectionBody struct {
	io.ReadCloser
	transport *connectionTransport
}

func (b *connectionBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.transport.mu.Lock()
	defer b.transport.mu.Unlock()
	b.transport.left -= int64(n)
	if b.transport.left < 0 {
		return 0, errors.New("the MCP server's response is too large")
	}
	return n, err
}

// connectionResult is a result as text and its first picture. Structured
// content is used only when there is no text: servers repeat it there.
func connectionResult(result *mcp.CallToolResult, authorization string) (string, *CapabilityImage) {
	var (
		parts []string
		image *CapabilityImage
	)
	for _, content := range result.Content {
		switch c := content.(type) {
		case *mcp.TextContent:
			parts = append(parts, c.Text)
		case *mcp.ImageContent:
			if image == nil && strings.HasPrefix(c.MIMEType, "image/") && len(c.Data) <= api.AgentCapabilityImageMaxBytes {
				image = &CapabilityImage{MIMEType: c.MIMEType, Data: c.Data}
				continue
			}
			parts = append(parts, "[an image was left out]")
		case *mcp.ResourceLink:
			parts = append(parts, strings.TrimSpace(c.Name+" "+c.URI))
		case *mcp.EmbeddedResource:
			if c.Resource != nil && c.Resource.Text != "" {
				parts = append(parts, c.Resource.Text)
				continue
			}
			parts = append(parts, "[a file was left out]")
		default:
			parts = append(parts, "[content of an unsupported kind was left out]")
		}
	}
	if len(parts) == 0 && result.StructuredContent != nil {
		if raw, err := marshalPlain(result.StructuredContent); err == nil {
			parts = append(parts, string(raw))
		}
	}
	// Remove the credential before cutting, so that no part of it is left
	// at the end.
	text := withoutCredential(strings.Join(parts, "\n"), authorization)
	if len(text) > api.TenantConnectionResultMaxBytes {
		text = safetext.Truncate(text, api.TenantConnectionResultMaxBytes) + "\n[the rest was left out]"
	}
	return text, image
}

// withoutCredential removes exact echoes of an Authorization value and of
// the token inside it.
func withoutCredential(text, authorization string) string {
	const removed = "[credential removed]"
	text = strings.ReplaceAll(text, authorization, removed)
	if _, token, ok := strings.Cut(authorization, " "); ok && len(token) >= 6 {
		text = strings.ReplaceAll(text, token, removed)
	}
	return text
}

// marshalPlain encodes v without HTML escapes, which would hide an echoed
// credential from withoutCredential.
func marshalPlain(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSpace(b.Bytes()), nil
}
