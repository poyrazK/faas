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
	"net/url"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// ApidAgentTools is the gateway's path to apid for catalog tools
// (ADR-20261027090016 amendment 4, owner decision 2): one HTTP call to
// api.AgentRunToolCallsPath, authenticated by the run's lease, which the
// request carries. The lease is internal capability material, so the base
// URL is loopback or https, and nothing here logs or returns the request.
type ApidAgentTools struct {
	base   string
	client *http.Client
	// RunLive says whether the run is still running under its lease, read
	// from this host's own view of the run. apid answers a run that is not
	// like an unknown route, so a 404 alone cannot tell that run from an
	// apid without the route (one older than this gateway). With RunLive, a
	// 404 for a live run is the gateway's fault, not the agent's. Nil keeps
	// every 404 an ended run.
	RunLive func(ctx context.Context, run api.AgentRunToolCaller) (bool, error)
}

// errApidNoRunCalls is a 404 for a run that is still running: apid does not
// serve the route, or does not admit for this account. Trying again does
// not help.
var errApidNoRunCalls = errors.New("apid answered 404 for a running run: it serves no agent run tool calls (is apid older than outboundd?)")

const (
	// apidAgentToolAttempts bounds the tries of one admission. A retry
	// carries the same call ID, so apid admits one session at most.
	apidAgentToolAttempts = 3
	apidAgentToolBackoff  = 200 * time.Millisecond
	apidAgentToolBodyMax  = 64 << 10
)

// NewApidAgentTools returns the client for apid at base, such as
// http://127.0.0.1:8081. It refuses plain http to a host that is not
// loopback: the lease would cross the network in the clear.
func NewApidAgentTools(base string) (*ApidAgentTools, error) {
	u, err := url.Parse(strings.TrimRight(strings.TrimSpace(base), "/"))
	if err != nil || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.User != nil {
		return nil, fmt.Errorf("apid agent tools: %q is not a base URL", base)
	}
	switch u.Scheme {
	case "https":
	case "http":
		if ip := net.ParseIP(u.Hostname()); ip == nil || !ip.IsLoopback() {
			return nil, fmt.Errorf("apid agent tools: plain http is for a loopback address only, not %q", u.Host)
		}
	default:
		return nil, fmt.Errorf("apid agent tools: scheme %q is not http or https", u.Scheme)
	}
	transport := &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 4, IdleConnTimeout: time.Minute,
		ResponseHeaderTimeout: api.RequestBudgetApidDefault + time.Second}
	return &ApidAgentTools{base: u.String(), client: &http.Client{Transport: transport,
		// The route never redirects; following one could carry the lease
		// to another host.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}, nil
}

// encodeRunToolCall is the body apid reads. The arguments go compact and
// otherwise as the agent wrote them: json.Marshal would also rewrite <, >
// and & inside them, and apid checks a call's approval against the digest of
// the arguments it received (approvalRequest hashes the same form).
func encodeRunToolCall(req api.AgentRunToolCallRequest) ([]byte, error) {
	var body bytes.Buffer
	enc := json.NewEncoder(&body)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(req); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(body.Bytes(), []byte("\n")), nil
}

// AdmitRunToolCall asks apid to admit the call. apid's answers below 500
// are final: 200 is the admission and anything else a refusal. A transport
// error or a 5xx is tried again with the same call ID.
func (c *ApidAgentTools) AdmitRunToolCall(ctx context.Context, req api.AgentRunToolCallRequest) (api.AgentRunToolCall, *api.Problem, error) {
	body, err := encodeRunToolCall(req)
	if err != nil {
		return api.AgentRunToolCall{}, nil, fmt.Errorf("encode run tool call: %w", err)
	}
	var last error
	for attempt := range apidAgentToolAttempts {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return api.AgentRunToolCall{}, nil, errors.Join(ctx.Err(), last)
			case <-time.After(time.Duration(attempt) * apidAgentToolBackoff):
			}
		}
		call, problem, err := c.admitOnce(ctx, req.Run, body)
		if err == nil || errors.Is(err, errApidNoRunCalls) {
			return call, problem, err
		}
		last = err
	}
	return api.AgentRunToolCall{}, nil, last
}

func (c *ApidAgentTools) admitOnce(ctx context.Context, run api.AgentRunToolCaller, body []byte) (api.AgentRunToolCall, *api.Problem, error) {
	ctx, cancel := context.WithTimeout(ctx, api.RequestBudgetApidDefault+time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+api.AgentRunToolCallsPath, bytes.NewReader(body))
	if err != nil {
		return api.AgentRunToolCall{}, nil, fmt.Errorf("build run tool call: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		// A *url.Error names the URL, which holds no secret; the body is
		// never part of it.
		return api.AgentRunToolCall{}, nil, fmt.Errorf("call apid: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, apidAgentToolBodyMax))
	if err != nil {
		return api.AgentRunToolCall{}, nil, fmt.Errorf("read apid's answer: %w", err)
	}
	switch {
	case resp.StatusCode == http.StatusOK:
		var call api.AgentRunToolCall
		if err := json.Unmarshal(raw, &call); err != nil || call.SandboxID == "" {
			return api.AgentRunToolCall{}, nil, errors.New("apid's admission names no session")
		}
		return call, nil, nil
	case resp.StatusCode == http.StatusNotImplemented:
		// A tool that is switched off in apid: a refusal the agent should
		// read, not a fault to retry.
	case resp.StatusCode >= http.StatusInternalServerError:
		return api.AgentRunToolCall{}, nil, fmt.Errorf("apid answered %d", resp.StatusCode)
	case resp.StatusCode == http.StatusNotFound && !apidRefusal(raw):
		// apid answers a run that is not running under this lease like an
		// unknown route: a bare 404, with no problem to pass on. A 404 that
		// says what was not found (a template, an egress proxy) is the
		// call's refusal and falls through.
		if err := c.runEnded(ctx, run); err != nil {
			return api.AgentRunToolCall{}, nil, err
		}
		return api.AgentRunToolCall{}, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Run not running",
			"this agent run is no longer running under its lease"), nil
	}
	problem := &api.Problem{}
	if json.Unmarshal(raw, problem) != nil || problem.Title == "" && problem.Detail == "" {
		problem = api.NewProblem(resp.StatusCode, "", http.StatusText(resp.StatusCode), "")
	}
	problem.Status = resp.StatusCode
	return api.AgentRunToolCall{}, problem, nil
}

// apidRefusal reports whether a 404's body is a problem that says what was
// not found. http.NotFound's plain text, and a problem with no detail, are
// not.
func apidRefusal(raw []byte) bool {
	var problem api.Problem
	return json.Unmarshal(raw, &problem) == nil && problem.Detail != ""
}

// runEnded checks apid's 404 against the run: nil when the run did end, or
// when there is no RunLive to ask, and errApidNoRunCalls when it is still
// running.
func (c *ApidAgentTools) runEnded(ctx context.Context, run api.AgentRunToolCaller) error {
	if c.RunLive == nil {
		return nil
	}
	live, err := c.RunLive(ctx, run)
	switch {
	case err != nil:
		return fmt.Errorf("apid answered 404, and the run could not be read: %w", err)
	case live:
		return errApidNoRunCalls
	}
	return nil
}

// RunScreenshot asks apid for the screenshot an action of the run's
// gregale_desktop session kept, as a JPEG of at most
// api.AgentCapabilityImageMaxBytes. apid's answers below 500 are final;
// a transport error or a 5xx is tried again, as the read changes nothing.
func (c *ApidAgentTools) RunScreenshot(ctx context.Context, req api.AgentRunScreenshotRequest) ([]byte, *api.Problem, error) {
	body, err := json.Marshal(req)
	if err != nil {
		return nil, nil, fmt.Errorf("encode run screenshot request: %w", err)
	}
	var last error
	for attempt := range apidAgentToolAttempts {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return nil, nil, errors.Join(ctx.Err(), last)
			case <-time.After(time.Duration(attempt) * apidAgentToolBackoff):
			}
		}
		shot, problem, err := c.screenshotOnce(ctx, body)
		if err == nil {
			return shot, problem, nil
		}
		last = err
	}
	return nil, nil, last
}

func (c *ApidAgentTools) screenshotOnce(ctx context.Context, body []byte) ([]byte, *api.Problem, error) {
	ctx, cancel := context.WithTimeout(ctx, api.RequestBudgetApidDefault+time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.base+api.AgentRunScreenshotsPath, bytes.NewReader(body))
	if err != nil {
		return nil, nil, fmt.Errorf("build run screenshot request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("call apid: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, int64(api.AgentCapabilityImageMaxBytes)+1))
	if err != nil {
		return nil, nil, fmt.Errorf("read apid's answer: %w", err)
	}
	switch {
	case resp.StatusCode == http.StatusOK && len(raw) > api.AgentCapabilityImageMaxBytes:
		return nil, api.NewProblem(http.StatusRequestEntityTooLarge, "", "Screenshot too large",
			fmt.Sprintf("the screenshot is over %d bytes (AgentCapabilityImageMaxBytes)", api.AgentCapabilityImageMaxBytes)), nil
	case resp.StatusCode == http.StatusOK && len(raw) > 0 && strings.HasPrefix(resp.Header.Get("Content-Type"), "image/jpeg"):
		return raw, nil, nil
	case resp.StatusCode == http.StatusOK:
		return nil, nil, errors.New("apid's answer is not a JPEG")
	case resp.StatusCode >= http.StatusInternalServerError:
		return nil, nil, fmt.Errorf("apid answered %d", resp.StatusCode)
	case resp.StatusCode == http.StatusNotFound:
		return nil, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Screenshot not found",
			"the action kept no screenshot this run can read"), nil
	}
	problem := &api.Problem{}
	if len(raw) > apidAgentToolBodyMax || json.Unmarshal(raw, problem) != nil || problem.Title == "" && problem.Detail == "" {
		problem = api.NewProblem(resp.StatusCode, "", http.StatusText(resp.StatusCode), "")
	}
	problem.Status = resp.StatusCode
	return nil, problem, nil
}

var (
	_ AgentToolAdmitter    = (*ApidAgentTools)(nil)
	_ AgentToolScreenshots = (*ApidAgentTools)(nil)
)
