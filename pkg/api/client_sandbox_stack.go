package api

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

const (
	SandboxStackMaxServices   = 8
	SandboxStackMaxWaitMillis = 60_000
)

// A zero wait on up or retry admits the request without waiting.
func ValidateSandboxStackWait(ms int64) *Problem {
	if ms < 0 || ms > SandboxStackMaxWaitMillis {
		return ErrValidation("stack wait_ms must be between 0 and 60000")
	}
	return nil
}

type SandboxStackRetryRequest struct {
	Service        string `json:"service,omitempty" jsonschema:"Retry this member and its blocked dependents. Mutually exclusive with failed."`
	Failed         bool   `json:"failed,omitempty" jsonschema:"Retry all failed and blocked members."`
	IdempotencyKey string `json:"idempotency_key,omitempty" jsonschema:"Reuse this key to replay a retry without scheduling another attempt."`
	WaitMillis     int64  `json:"wait_ms,omitempty" jsonschema:"Wait up to 60000 ms for the stack after retry. Zero returns immediately."`
}

func (r SandboxStackRetryRequest) Validate() *Problem {
	if (r.Service != "") == r.Failed || (r.Service != "" && !ValidSandboxServiceName(r.Service)) {
		return ErrValidation("provide exactly one service name or failed=true")
	}
	if r.IdempotencyKey != "" && !ValidSandboxCommandKey(r.IdempotencyKey) {
		return ErrValidation("idempotency_key must contain 1 to 128 visible ASCII characters")
	}
	return ValidateSandboxStackWait(r.WaitMillis)
}

// SandboxStackRequest defines the session's one coordinated group. Each
// member is a normal named service with optional startup dependencies.
type SandboxStackRequest struct {
	Services   map[string]SandboxStackService `json:"services"`
	WaitMillis int64                          `json:"wait_ms,omitempty"`
}

type SandboxStackService struct {
	SandboxServiceStartRequest
	DependsOn map[string]string `json:"depends_on,omitempty" jsonschema:"Service name to running, ready, healthy or completed_successfully"`
}

// Order validates all definitions before admission and returns a stable
// dependency-first order. Reverse it for shutdown.
func (s SandboxStackRequest) Order() ([]string, *Problem) {
	if prob := ValidateSandboxStackWait(s.WaitMillis); prob != nil {
		return nil, prob
	}
	if len(s.Services) == 0 || len(s.Services) > SandboxStackMaxServices {
		return nil, ErrValidation("a sandbox stack needs 1 to 8 services")
	}
	for _, name := range slices.Sorted(maps.Keys(s.Services)) {
		d := s.Services[name]
		if !ValidSandboxServiceName(name) {
			return nil, ErrValidation("invalid stack service name")
		}
		if len(d.Command) == 0 || strings.TrimSpace(d.Command[0]) == "" || d.TimeoutMillis < 0 || d.MaxOutputBytes < 0 {
			return nil, ErrValidation("invalid command or limits for stack service " + name)
		}
		if prob := d.Limits.Validate(""); prob != nil {
			return nil, prob
		}
		if d.Readiness != nil {
			if prob := d.Readiness.ValidateProbe(); prob != nil {
				return nil, prob
			}
			if d.TimeoutMillis > 0 && d.Readiness.TimeoutMillis > d.TimeoutMillis {
				return nil, ErrValidation("readiness exceeds the lifetime of " + name)
			}
		}
		if _, _, prob := NormalizeSandboxServicePolicies(d.Readiness, d.HealthCheck, d.RestartPolicy, d.RestartOnEdit...); prob != nil {
			return nil, prob
		}
		if len(d.DependsOn) >= len(s.Services) {
			return nil, ErrValidation("too many dependencies or self-dependency for " + name)
		}
	}
	var order []string
	visiting := make(map[string]bool)
	var visit func(string) *Problem
	visit = func(name string) *Problem {
		if visiting[name] {
			return ErrValidation("stack dependency cycle at " + name)
		}
		if slices.Contains(order, name) {
			return nil
		}
		visiting[name] = true
		deps := s.Services[name].DependsOn
		for _, dep := range slices.Sorted(maps.Keys(deps)) {
			target, ok := s.Services[dep]
			if !ok {
				return ErrValidation("unknown stack dependency for " + name)
			}
			switch deps[dep] {
			case "running":
			case "ready":
				if target.Readiness == nil {
					return ErrValidation(dep + " needs readiness for a ready dependency")
				}
			case "healthy":
				if target.HealthCheck == nil {
					return ErrValidation(dep + " needs health_check for a healthy dependency")
				}
			case "completed_successfully":
				if target.RestartPolicy != nil && target.RestartPolicy.Mode == "always" {
					return ErrValidation(dep + " cannot complete successfully with restart mode always")
				}
			default:
				return ErrValidation("invalid dependency condition for " + name)
			}
			if prob := visit(dep); prob != nil {
				return prob
			}
		}
		delete(visiting, name)
		order = append(order, name)
		return nil
	}
	for _, name := range slices.Sorted(maps.Keys(s.Services)) {
		if prob := visit(name); prob != nil {
			return nil, prob
		}
	}
	return order, nil
}

// A pending or blocked member has no command handle. Launched members
// return the same sanitized receipt as GET /services/{name}.
type SandboxStackItem struct {
	Name          string          `json:"name"`
	State         string          `json:"state"`
	Service       *SandboxService `json:"service,omitempty"`
	BlockedBy     string          `json:"blocked_by,omitempty"`
	Condition     string          `json:"condition,omitempty"`
	Reason        string          `json:"reason,omitempty"`
	Attempt       int             `json:"attempt,omitempty"`
	StartupMillis *int64          `json:"startup_ms,omitempty"`
}

type SandboxStack struct {
	State       string             `json:"state"`
	Items       []SandboxStackItem `json:"items"`
	WaitOutcome string             `json:"wait_outcome,omitempty"`
	Replayed    bool               `json:"replayed,omitempty"`
}

// StartupState derives the aggregate from the same receipts that callers
// inspect. The guest can override this state during teardown.
func (s SandboxStack) StartupState() string {
	if len(s.Items) == 0 {
		return "stopped"
	}
	state := "running"
	for _, item := range s.Items {
		v := item.Service
		if item.State != "starting" && v != nil && v.Health != nil && v.Health.State == "unhealthy" {
			return "degraded"
		}
		switch item.State {
		case "pending", "starting", "restarting":
			state = "starting"
		case "running", "ready":
		case "exited":
			if v == nil || v.ExitCode == nil || *v.ExitCode != 0 || v.TimedOut {
				return "degraded"
			}
		default:
			return "degraded"
		}
	}
	return state
}

// WaitResult returns the outcome for a settled state, or an empty string
// while startup can still make progress.
func (s SandboxStack) WaitResult() string {
	switch s.State {
	case "running":
		return "ready"
	case "degraded", "stop_failed":
		return "failed"
	case "stopped", "stopping":
		return "stopped"
	}
	return ""
}

func DecodeSandboxStackResult(raw json.RawMessage, waiting bool) (SandboxStack, error) {
	out, err := DecodeSandboxStack(raw)
	if err == nil && waiting != (out.WaitOutcome != "") {
		return SandboxStack{}, errors.New("missing or unexpected sandbox stack wait outcome")
	}
	return out, err
}

func DecodeSandboxStack(raw json.RawMessage) (SandboxStack, error) {
	var out SandboxStack
	invalid := errors.New("invalid sandbox stack response")
	if len(raw) > 128<<10 || json.Unmarshal(raw, &out) != nil || out.Items == nil || len(out.Items) > SandboxStackMaxServices ||
		(out.State == "stopped") != (len(out.Items) == 0) {
		return SandboxStack{}, invalid
	}
	switch out.State {
	case "starting", "running", "degraded", "stopping", "stop_failed", "stopped":
	default:
		return SandboxStack{}, invalid
	}
	if out.WaitOutcome != "" && out.WaitOutcome != out.WaitResult() && !(out.WaitOutcome == "timeout" && out.State == "starting") {
		return SandboxStack{}, invalid
	}
	if out.WaitOutcome != "" && out.State != "stopping" && out.State != "stop_failed" && out.StartupState() != out.State {
		return SandboxStack{}, invalid
	}
	seen := make(map[string]bool)
	for _, item := range out.Items {
		if !ValidSandboxServiceName(item.Name) || seen[item.Name] || item.Attempt < 0 || (item.StartupMillis != nil && *item.StartupMillis < 0) {
			return SandboxStack{}, invalid
		}
		if item.BlockedBy != "" {
			if !seen[item.BlockedBy] || (item.State != "pending" && item.State != "blocked") {
				return SandboxStack{}, invalid
			}
			switch item.Condition {
			case "running", "ready", "healthy", "completed_successfully":
			default:
				return SandboxStack{}, invalid
			}
		} else if item.Condition != "" {
			return SandboxStack{}, invalid
		}
		seen[item.Name] = true
		if v := item.Service; v != nil {
			if !v.valid() || v.Name != item.Name || v.State != item.State || v.State == "removed" || item.Reason != "" || item.BlockedBy != "" {
				return SandboxStack{}, invalid
			}
			continue
		}
		switch item.State {
		case "pending":
			if item.Reason != "" {
				return SandboxStack{}, invalid
			}
		case "blocked":
			if item.BlockedBy == "" || item.Reason != "dependency_failed" {
				return SandboxStack{}, invalid
			}
		case "failed":
			if item.Reason != "start_failed" && item.Reason != "capacity" && item.Reason != "unsupported" {
				return SandboxStack{}, invalid
			}
		default:
			return SandboxStack{}, invalid
		}
	}
	return out, nil
}

func (c *Client) sandboxStack(ctx context.Context, id, token, method, path string, query url.Values, body any, waiting bool) (SandboxStack, error) {
	raw, err := c.SandboxData(ctx, id, token, method, path, query, body)
	if err != nil {
		return SandboxStack{}, err
	}
	return DecodeSandboxStackResult(raw, waiting)
}

func (c *Client) StartSandboxStack(ctx context.Context, id, token string, req SandboxStackRequest) (SandboxStack, error) {
	if _, prob := req.Order(); prob != nil {
		return SandboxStack{}, prob
	}
	return c.sandboxStack(ctx, id, token, http.MethodPut, "/stack", nil, req, req.WaitMillis > 0)
}

func (c *Client) GetSandboxStack(ctx context.Context, id, token string) (SandboxStack, error) {
	return c.sandboxStack(ctx, id, token, http.MethodGet, "/stack", nil, nil, false)
}

func (c *Client) StopSandboxStack(ctx context.Context, id, token string) (SandboxStack, error) {
	return c.sandboxStack(ctx, id, token, http.MethodDelete, "/stack", nil, nil, false)
}

// WaitSandboxStack waits for the current stack. A timeout returns a snapshot
// with WaitOutcome "timeout" and leaves startup running.
func (c *Client) WaitSandboxStack(ctx context.Context, id, token string, waitMillis int64) (SandboxStack, error) {
	if waitMillis == 0 {
		waitMillis = SandboxStackMaxWaitMillis
	}
	if prob := ValidateSandboxStackWait(waitMillis); prob != nil {
		return SandboxStack{}, prob
	}
	q := url.Values{"wait_ms": {strconv.FormatInt(waitMillis, 10)}}
	return c.sandboxStack(ctx, id, token, http.MethodGet, "/stack/wait", q, nil, true)
}

func (c *Client) RetrySandboxStack(ctx context.Context, id, token string, req SandboxStackRetryRequest) (SandboxStack, error) {
	if prob := req.Validate(); prob != nil {
		return SandboxStack{}, prob
	}
	return c.sandboxStack(ctx, id, token, http.MethodPost, "/stack/retry", nil, req, req.WaitMillis > 0)
}
