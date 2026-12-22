package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// ValidSandboxServiceName uses the same naming rules as sandbox volumes.
func ValidSandboxServiceName(name string) bool { return ValidSandboxTemplateName(name) }

// SandboxServiceStartRequest defines a session-local background process.
// Command is an argument vector. Use []string{"/bin/sh", "-c", line} for a shell.
type SandboxServiceStartRequest struct {
	Command        []string                     `json:"cmd"`
	Workdir        string                       `json:"workdir,omitempty"`
	Env            map[string]string            `json:"env,omitempty"`
	TimeoutMillis  int64                        `json:"timeout_ms,omitempty"`
	MaxOutputBytes int64                        `json:"max_output_bytes,omitempty"`
	Limits         *SandboxCommandLimits        `json:"limits,omitempty"`
	Readiness      *SandboxCommandReadyRequest  `json:"readiness,omitempty"`
	HealthCheck    *SandboxServiceHealthCheck   `json:"health_check,omitempty"`
	RestartPolicy  *SandboxServiceRestartPolicy `json:"restart_policy,omitempty"`
	RestartOnEdit  []string                     `json:"restart_on_edit,omitempty" jsonschema:"Up to eight literal workspace-relative file or directory paths. Successful workspace apply and undo can restart this service."`
}

// SandboxService exposes the current handle, startup probe and optional live health.
// Command arguments and environment variables stay in the guest.
type SandboxService struct {
	SandboxCommandTermination
	Name                 string                       `json:"name"`
	Handle               string                       `json:"handle"`
	State                string                       `json:"state"`
	StartedAtUnix        int64                        `json:"started_at_unix_ms"`
	ExitCode             *int                         `json:"exit_code,omitempty"`
	Signal               int                          `json:"signal,omitempty"`
	TimedOut             bool                         `json:"timed_out,omitempty"`
	Readiness            *SandboxCommandReadyResult   `json:"readiness,omitempty"`
	HealthCheck          *SandboxServiceHealthCheck   `json:"health_check,omitempty"`
	Health               *SandboxServiceHealth        `json:"health,omitempty"`
	Limits               *SandboxCommandLimits        `json:"limits,omitempty"`
	RestartPolicy        *SandboxServiceRestartPolicy `json:"restart_policy,omitempty"`
	RestartOnEdit        []string                     `json:"restart_on_edit,omitempty"`
	EditRestartHistory   []SandboxServiceEditRestart  `json:"edit_restart_history,omitempty"`
	RestartCount         int                          `json:"restart_count,omitempty"`
	RestartHistory       []SandboxServiceRun          `json:"restart_history,omitempty"`
	NextRestartAtUnix    int64                        `json:"next_restart_at_unix_ms,omitempty"`
	RestartBlockedReason string                       `json:"restart_blocked_reason,omitempty"`
}

type SandboxServiceList struct {
	Items []SandboxService `json:"items"`
}

func (s SandboxService) valid() bool {
	if !s.validRestartStatus() || !s.validEditRestarts() || !s.validHealthStatus() || !s.validTermination(s.ExitCode == nil, s.Signal, s.TimedOut) {
		return false
	}
	if !ValidSandboxServiceName(s.Name) || !ValidSandboxCommandHandle(s.Handle) || s.Signal < 0 || s.StartedAtUnix < 0 || s.Limits.Validate("") != nil {
		return false
	}
	if r := s.Readiness; r != nil {
		if r.Handle != s.Handle || r.Port < 1 || r.Port > 65535 || r.ElapsedMillis < 0 || r.Attempts < 0 || r.Ready != (r.Reason == "ready") {
			return false
		}
		switch r.Reason {
		case "ready", "timeout", "exited":
		default:
			return false
		}
		switch r.LastError {
		case "", "connection_failed", "probe_timeout", "http_error", "unexpected_status":
		default:
			return false
		}
	}
	switch s.State {
	case "stopped", "exited", "failed", "removed", "restarting":
		return s.ExitCode != nil
	case "starting", "running", "ready", "unready", "stopping":
		if s.ExitCode != nil || s.Signal != 0 || s.TimedOut {
			return false
		}
		if s.State == "ready" {
			return s.Readiness != nil && s.Readiness.Ready
		}
		return s.State != "unready" || s.Readiness == nil || !s.Readiness.Ready
	}
	return false
}

// DecodeSandboxService checks a receipt before a caller uses its command handle.
func DecodeSandboxService(raw json.RawMessage, name string) (SandboxService, error) {
	var out SandboxService
	if len(raw) > 12<<10 || json.Unmarshal(raw, &out) != nil || out.Name != name || !out.valid() {
		return SandboxService{}, errors.New("invalid sandbox service response")
	}
	return out, nil
}

func DecodeSandboxServiceList(raw json.RawMessage) (SandboxServiceList, error) {
	var out SandboxServiceList
	invalid := errors.New("invalid sandbox service list")
	if len(raw) > 384<<10 || json.Unmarshal(raw, &out) != nil || out.Items == nil {
		return SandboxServiceList{}, invalid
	}
	seen := make(map[string]bool, len(out.Items))
	for _, item := range out.Items {
		if !item.valid() || seen[item.Name] || item.State == "removed" {
			return SandboxServiceList{}, invalid
		}
		seen[item.Name] = true
	}
	return out, nil
}

func (c *Client) ListSandboxServices(ctx context.Context, id, token string) (SandboxServiceList, error) {
	raw, err := c.SandboxData(ctx, id, token, http.MethodGet, "/services", nil, nil)
	if err != nil {
		return SandboxServiceList{}, err
	}
	return DecodeSandboxServiceList(raw)
}

func (c *Client) sandboxService(ctx context.Context, id, token, name, method, suffix string, body any) (SandboxService, error) {
	if !ValidSandboxServiceName(name) {
		return SandboxService{}, ErrValidation("invalid sandbox service name")
	}
	raw, err := c.SandboxData(ctx, id, token, method, "/services/"+name+suffix, nil, body)
	if err != nil {
		return SandboxService{}, err
	}
	return DecodeSandboxService(raw, name)
}

func (c *Client) StartSandboxService(ctx context.Context, id, token, name string, req SandboxServiceStartRequest) (SandboxService, error) {
	health, policy, prob := NormalizeSandboxServicePolicies(req.Readiness, req.HealthCheck, req.RestartPolicy, req.RestartOnEdit...)
	if prob != nil {
		return SandboxService{}, prob
	}
	req.HealthCheck, req.RestartPolicy = health, policy
	if prob := req.Limits.Validate(""); prob != nil {
		return SandboxService{}, prob
	}
	if len(req.Command) == 0 || strings.TrimSpace(req.Command[0]) == "" || req.TimeoutMillis < 0 || req.MaxOutputBytes < 0 {
		return SandboxService{}, ErrValidation("invalid sandbox service command or limits")
	}
	if req.Readiness != nil {
		if prob := req.Readiness.ValidateProbe(); prob != nil {
			return SandboxService{}, prob
		}
	}
	return c.sandboxService(ctx, id, token, name, http.MethodPut, "", req)
}

func (c *Client) GetSandboxService(ctx context.Context, id, token, name string) (SandboxService, error) {
	return c.sandboxService(ctx, id, token, name, http.MethodGet, "", nil)
}

func (c *Client) StopSandboxService(ctx context.Context, id, token, name string) (SandboxService, error) {
	return c.sandboxService(ctx, id, token, name, http.MethodPost, "/stop", nil)
}

func (c *Client) RestartSandboxService(ctx context.Context, id, token, name string) (SandboxService, error) {
	return c.sandboxService(ctx, id, token, name, http.MethodPost, "/restart", nil)
}

func (c *Client) DeleteSandboxService(ctx context.Context, id, token, name string) (SandboxService, error) {
	return c.sandboxService(ctx, id, token, name, http.MethodDelete, "", nil)
}
