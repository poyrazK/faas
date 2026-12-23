package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

var sandboxCommandHandle = regexp.MustCompile(`^c[0-9a-f]{16}$`)

// ValidSandboxCommandHandle recognizes a handle issued by background exec.
func ValidSandboxCommandHandle(handle string) bool {
	return sandboxCommandHandle.MatchString(handle)
}

// SandboxCommandReadyRequest selects a TCP connect or, with Path, an HTTP GET.
type SandboxCommandReadyRequest struct {
	Port           int    `json:"port" jsonschema:"Service TCP port on guest loopback, from 1 to 65535. Platform ports are reserved."`
	Path           string `json:"path,omitempty" jsonschema:"Optional literal HTTP GET path such as /health. Omit for a TCP connect."`
	ExpectedStatus int    `json:"expected_status,omitempty" jsonschema:"Exact HTTP status from 200 to 599, default 200. Requires path."`
	TimeoutMillis  int64  `json:"timeout_ms,omitempty" jsonschema:"Wait up to this many milliseconds, default 30000 and maximum 60000, subject to session limits."`
}

func (r SandboxCommandReadyRequest) Validate(handle string) *Problem {
	if !ValidSandboxCommandHandle(handle) {
		return ErrValidation("invalid background command handle")
	}
	return r.ValidateProbe()
}

// ValidateProbe checks the loopback target before a service has a handle.
func (r SandboxCommandReadyRequest) ValidateProbe() *Problem {
	if r.Port < 1 || r.Port > 65535 || slices.Contains(SandboxReservedPorts, r.Port) ||
		IsSandboxBrowserControlPort(r.Port) || IsSandboxDesktopControlPort(r.Port) ||
		r.Port == SandboxBrowserLivePort || r.Port == SandboxDockerMirrorGuestPort {
		return ErrValidation("port must be a non-reserved TCP port from 1 to 65535")
	}
	if r.TimeoutMillis < 0 || r.TimeoutMillis > SandboxReadyMaxTimeoutMillis {
		return ErrValidation("timeout_ms must be between 1 and 60000 when set")
	}
	if r.Path == "" {
		if r.ExpectedStatus != 0 {
			return ErrValidation("expected_status requires an HTTP path")
		}
		return nil
	}
	if len(r.Path) > 1024 || !utf8.ValidString(r.Path) || !strings.HasPrefix(r.Path, "/") ||
		strings.HasPrefix(r.Path, "//") || strings.ContainsAny(r.Path, `?#%\`) ||
		strings.IndexFunc(r.Path, func(c rune) bool { return unicode.IsSpace(c) || unicode.IsControl(c) }) >= 0 {
		return ErrValidation("path must be a literal HTTP path up to 1024 bytes, without a host, query or fragment")
	}
	if r.ExpectedStatus != 0 && (r.ExpectedStatus < 200 || r.ExpectedStatus > 599) {
		return ErrValidation("expected_status must be between 200 and 599")
	}
	return nil
}

func (r SandboxCommandReadyRequest) WithDefaults() SandboxCommandReadyRequest {
	if r.TimeoutMillis == 0 {
		r.TimeoutMillis = SandboxReadyDefaultTimeoutMillis
	}
	if r.Path != "" && r.ExpectedStatus == 0 {
		r.ExpectedStatus = http.StatusOK
	}
	return r
}

// SandboxCommandReadyResult describes one wait. Timeout and process exit are
// normal outcomes. ExitCode is present even when the command exited with zero.
type SandboxCommandReadyResult struct {
	Handle        string `json:"handle"`
	Port          int    `json:"port"`
	Ready         bool   `json:"ready"`
	Reason        string `json:"reason"`
	Attempts      int    `json:"attempts"`
	ElapsedMillis int64  `json:"elapsed_ms"`
	LastStatus    int    `json:"last_status,omitempty"`
	LastError     string `json:"last_error,omitempty"`
	ExitCode      *int   `json:"exit_code,omitempty"`
	Signal        int    `json:"signal,omitempty"`
}

// DecodeSandboxCommandReady checks the guest result before a caller relies on it.
func DecodeSandboxCommandReady(raw json.RawMessage, handle string, req SandboxCommandReadyRequest) (SandboxCommandReadyResult, error) {
	var out SandboxCommandReadyResult
	if len(raw) > 4096 || json.Unmarshal(raw, &out) != nil || !out.validFor(handle, req.WithDefaults()) {
		return SandboxCommandReadyResult{}, errors.New("invalid sandbox command readiness result")
	}
	return out, nil
}

func (r SandboxCommandReadyResult) validFor(handle string, req SandboxCommandReadyRequest) bool {
	if r.Handle != handle || r.Port != req.Port || r.ElapsedMillis < 0 || r.Attempts < 0 ||
		r.Ready != (r.Reason == "ready") || (r.Reason == "exited") != (r.ExitCode != nil) ||
		r.Signal < 0 || (r.Signal != 0 && r.ExitCode == nil) {
		return false
	}
	if r.Reason == "ready" {
		return r.Attempts > 0 && r.LastError == "" && r.LastStatus == req.ExpectedStatus
	}
	if r.Reason != "timeout" && r.Reason != "exited" {
		return false
	}
	switch r.LastError {
	case "":
		return r.LastStatus == 0 || (req.Path != "" && r.LastStatus == req.ExpectedStatus)
	case "connection_failed", "probe_timeout":
		return r.LastStatus == 0 && r.Attempts > 0
	case "http_error":
		return req.Path != "" && r.LastStatus == 0 && r.Attempts > 0
	case "unexpected_status":
		return req.Path != "" && r.Attempts > 0 && r.LastStatus >= 200 && r.LastStatus <= 599 && r.LastStatus != req.ExpectedStatus
	default:
		return false
	}
}

// WaitSandboxCommandReady waits for a service while its background command is alive.
func (c *Client) WaitSandboxCommandReady(ctx context.Context, id, token, handle string, req SandboxCommandReadyRequest) (SandboxCommandReadyResult, error) {
	if prob := req.Validate(handle); prob != nil {
		return SandboxCommandReadyResult{}, prob
	}
	raw, err := c.SandboxData(ctx, id, token, http.MethodPost, "/exec/"+url.PathEscape(handle)+"/ready", nil, req)
	if err != nil {
		return SandboxCommandReadyResult{}, err
	}
	return DecodeSandboxCommandReady(raw, handle, req)
}
