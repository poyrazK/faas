package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
)

// ValidSandboxCommandKey uses the same 1-128 visible ASCII bytes as job keys.
func ValidSandboxCommandKey(key string) bool {
	return ValidSandboxJobKey(key)
}

// SandboxCommandStartRequest starts a background command. Supply either an
// argument vector or a shell line. Reuse the key only for the same start
// while its command handle is retained in this session.
type SandboxCommandStartRequest struct {
	Command        []string              `json:"-"`
	Shell          string                `json:"-"`
	IdempotencyKey string                `json:"idempotency_key,omitempty"`
	Workdir        string                `json:"workdir,omitempty"`
	Env            map[string]string     `json:"env,omitempty"`
	RunAs          string                `json:"run_as,omitempty"`
	TimeoutMillis  int64                 `json:"timeout_ms,omitempty"`
	MaxOutputBytes int64                 `json:"max_output_bytes,omitempty"`
	Limits         *SandboxCommandLimits `json:"limits,omitempty"`
	TTY            bool                  `json:"tty,omitempty"`
	Rows           uint16                `json:"rows,omitempty"`
	Cols           uint16                `json:"cols,omitempty"`
	ReseedOnFork   bool                  `json:"reseed_on_fork,omitempty"`
	KeepAwake      *SandboxKeepAwake     `json:"keep_awake,omitempty"`
}

// SandboxCommandStartResult describes the original process on a retry.
type SandboxCommandStartResult struct {
	Handle   string `json:"handle"`
	Replayed bool   `json:"replayed"`
	Running  bool   `json:"running"`
	ExitCode *int   `json:"exit_code,omitempty"`
	Signal   int    `json:"signal,omitempty"`
}

// DecodeSandboxCommandStart requires explicit acknowledgment of a keyed
// start. A legacy unkeyed start has only a handle and zero-valued exec fields.
func DecodeSandboxCommandStart(raw json.RawMessage, keyed bool) (SandboxCommandStartResult, error) {
	var wire struct {
		Handle   string `json:"handle"`
		Replayed *bool  `json:"replayed"`
		Running  *bool  `json:"running"`
		ExitCode *int   `json:"exit_code"`
		Signal   int    `json:"signal"`
	}
	invalid := errors.New("invalid sandbox command start result")
	if len(raw) > 4096 || json.Unmarshal(raw, &wire) != nil || !ValidSandboxCommandHandle(wire.Handle) {
		return SandboxCommandStartResult{}, invalid
	}
	if !keyed {
		return SandboxCommandStartResult{Handle: wire.Handle, Running: true}, nil
	}
	if wire.Replayed == nil || wire.Running == nil || *wire.Running == (wire.ExitCode != nil) ||
		(!*wire.Replayed && !*wire.Running) || wire.Signal < 0 || (*wire.Running && wire.Signal != 0) {
		return SandboxCommandStartResult{}, invalid
	}
	return SandboxCommandStartResult{Handle: wire.Handle, Replayed: *wire.Replayed, Running: *wire.Running, ExitCode: wire.ExitCode, Signal: wire.Signal}, nil
}

// StartSandboxCommand uses the session token to start a background process.
// With no IdempotencyKey each call starts a new process.
func (c *Client) StartSandboxCommand(ctx context.Context, id, token string, req SandboxCommandStartRequest) (SandboxCommandStartResult, error) {
	if prob := req.Limits.Validate(req.RunAs); prob != nil {
		return SandboxCommandStartResult{}, prob
	}
	if prob := req.KeepAwake.Validate(); prob != nil {
		return SandboxCommandStartResult{}, prob
	}
	if (len(req.Command) == 0) == (req.Shell == "") {
		return SandboxCommandStartResult{}, ErrValidation("provide exactly one of Command or Shell")
	}
	if req.IdempotencyKey != "" && !ValidSandboxCommandKey(req.IdempotencyKey) {
		return SandboxCommandStartResult{}, ErrValidation("idempotency_key must contain 1 to 128 visible ASCII characters")
	}
	body := struct {
		SandboxCommandStartRequest
		Cmd        any  `json:"cmd"`
		Background bool `json:"background"`
	}{SandboxCommandStartRequest: req, Cmd: req.Command, Background: true}
	if req.Shell != "" {
		body.Cmd = req.Shell
	}
	raw, err := c.SandboxData(ctx, id, token, http.MethodPost, "/exec", nil, body)
	if err != nil {
		return SandboxCommandStartResult{}, err
	}
	return DecodeSandboxCommandStart(raw, req.IdempotencyKey != "")
}
