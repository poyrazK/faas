package api

import (
	"fmt"
	"slices"
	"strings"
)

// What a coding agent inside a sandbox session is told about the session and
// what it may do to it (ADR-20270101160500).

// Self-service actions a session's creator may allow (ADR-20270101160500 §5).
const (
	// SandboxSelfCheckpoint saves the session as a checkpoint.
	SandboxSelfCheckpoint = "checkpoint"
	// SandboxSelfExtend gives the session more time, within the plan.
	SandboxSelfExtend = "extend"
	// SandboxSelfPorts gives a guest port a private preview URL.
	SandboxSelfPorts = "ports"
)

// SandboxSelfServiceActions are every action, in the order they are shown.
var SandboxSelfServiceActions = []string{SandboxSelfCheckpoint, SandboxSelfExtend, SandboxSelfPorts}

const (
	// SandboxSelfPath is where a process in the session sends its own
	// session's actions: the outbound relay at SandboxSelfURL's address.
	SandboxSelfPath = "/v1/sandbox-self"
	// SandboxSelfActionsPath is apid's route for them. It is host-to-host:
	// the relay assertion vmmd signed for the session authenticates it, and
	// neither the assertion nor the route is the session's to use directly.
	SandboxSelfActionsPath = "/v1/sandbox-self/actions"

	// CodeSandboxSelfServiceDisabled: self-service is not switched on.
	CodeSandboxSelfServiceDisabled = "sandbox_self_service_disabled"
	// CodeSandboxSelfServiceNotAllowed: the session's creator did not allow
	// the action, or the key that allowed it may no longer.
	CodeSandboxSelfServiceNotAllowed = "sandbox_self_service_not_allowed"
)

// SandboxSelfRequest is one action of a session on itself. It names no
// session: the relay connection says which one is asking.
type SandboxSelfRequest struct {
	Action string `json:"action"`
	// Name names a checkpoint.
	Name string `json:"name,omitempty"`
	// ExtendSeconds is the time to add to the session's lifetime.
	ExtendSeconds int `json:"extend_s,omitempty"`
	// Port is the guest port to give a private URL.
	Port int `json:"port,omitempty"`
}

// Validate checks that the request has its action's field and no other.
func (r SandboxSelfRequest) Validate() *Problem {
	var ok bool
	switch r.Action {
	case SandboxSelfCheckpoint:
		ok = r.Name != "" && r.ExtendSeconds == 0 && r.Port == 0
	case SandboxSelfExtend:
		ok = r.ExtendSeconds > 0 && r.Name == "" && r.Port == 0
	case SandboxSelfPorts:
		ok = r.Port > 0 && r.Name == "" && r.ExtendSeconds == 0
	default:
		return ErrValidation("action must be one of " + strings.Join(SandboxSelfServiceActions, ", "))
	}
	if !ok {
		return ErrValidation("checkpoint takes name, extend takes extend_s and ports takes port")
	}
	return nil
}

// SandboxSelfResult answers an action.
type SandboxSelfResult struct {
	Action string `json:"action"`
	// Checkpoint is the checkpoint being saved.
	Checkpoint string `json:"checkpoint,omitempty"`
	// State is the checkpoint's state.
	State string `json:"state,omitempty"`
	// ExpiresAt is the session's new end, in RFC 3339.
	ExpiresAt string `json:"expires_at,omitempty"`
	// URL is the port's address. It is private: opening it takes a preview
	// token, which a session is never given.
	URL  string `json:"url,omitempty"`
	Port int    `json:"port,omitempty"`
}

// NormalizeSandboxSelfService returns the actions without repeats, in the
// order of SandboxSelfServiceActions.
func NormalizeSandboxSelfService(in []string) ([]string, *Problem) {
	for _, action := range in {
		if !slices.Contains(SandboxSelfServiceActions, action) {
			return nil, ErrValidation(fmt.Sprintf("self_service lists %s; got %q", strings.Join(SandboxSelfServiceActions, ", "), action))
		}
	}
	var out []string
	for _, action := range SandboxSelfServiceActions {
		if slices.Contains(in, action) {
			out = append(out, action)
		}
	}
	return out, nil
}
