package api

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/google/uuid"
)

const (
	SandboxEditHistoryLimit     = 4
	SandboxEditHistoryPaths     = 4
	SandboxEditHistoryPathBytes = 512
)

// Restart paths are literal workspace paths. A directory matches at a slash
// boundary, so "src" never selects "src-old" or "src.go".
func SandboxEditPathMatches(paths []string, name string) bool {
	for _, p := range paths {
		if name == p || strings.HasPrefix(name, p+"/") {
			return true
		}
	}
	return false
}

func validateEditRestartPolicy(paths []string, p *SandboxServiceRestartPolicy) *Problem {
	if len(paths) == 0 {
		if p != nil && p.Mode == "on_edit" {
			return ErrValidation("on_edit requires restart_on_edit paths")
		}
		return nil
	}
	if p == nil || p.Mode == "never" {
		return ErrValidation("restart_on_edit cannot be combined with restart mode never")
	}
	if len(paths) > 8 {
		return ErrValidation("restart_on_edit accepts up to eight paths")
	}
	for i, name := range paths {
		if !validWorkspaceChangePath(name) || strings.ContainsAny(name, "\\*?[]\r\n") || slices.Contains(paths[:i], name) {
			return ErrValidation("restart_on_edit requires distinct literal workspace-relative file or directory paths")
		}
	}
	if raw, _ := json.Marshal(paths); len(raw) > 1024 {
		return ErrValidation("encoded restart_on_edit paths exceed 1 KiB")
	}
	return nil
}

// Admission is immutable. Coalesced batches share the same restart ID.
// Older guests return notices and history without IDs.
type SandboxEditRestartNotice struct {
	Name      string `json:"name"`
	RestartID string `json:"restart_id,omitempty"`
	State     string `json:"state"`
	Reason    string `json:"reason,omitempty"`
}

func (out SandboxWorkspaceApplyResult) validServiceRestarts() bool {
	if len(out.ServiceRestarts) > 32 || (out.State != "applied" && len(out.ServiceRestarts) > 0) {
		return false
	}
	last := ""
	seen := make(map[string]bool)
	for _, r := range out.ServiceRestarts {
		if !ValidSandboxServiceName(r.Name) || r.Name <= last {
			return false
		}
		last = r.Name
		if r.RestartID != "" {
			if !validEditRestartID(r.RestartID) || seen[r.RestartID] {
				return false
			}
			seen[r.RestartID] = true
		}
		switch r.State {
		case "scheduled", "coalesced":
			if r.Reason != "" {
				return false
			}
		case "blocked":
			if r.Reason != "budget_exhausted" && r.Reason != "timeout" {
				return false
			}
		default:
			return false
		}
	}
	return out.ServiceVerification == nil || (out.State == "applied" && out.ServiceVerification.valid(out.ServiceRestarts))
}

func validEditRestartID(id string) bool {
	return len(id) == 36 && uuid.Validate(id) == nil
}

type SandboxServiceEditRestart struct {
	RestartID       string   `json:"restart_id,omitempty"`
	Operation       string   `json:"operation"`
	Paths           []string `json:"paths,omitempty"`
	Truncated       bool     `json:"truncated,omitempty"`
	Handle          string   `json:"handle"`
	Replacement     string   `json:"replacement,omitempty"`
	AtUnix          int64    `json:"at_unix_ms"`
	ScheduledAtUnix int64    `json:"scheduled_at_unix_ms,omitempty"`
	State           string   `json:"state"`
	Reason          string   `json:"reason,omitempty"`
}

func (s SandboxService) validEditRestarts() bool {
	if validateEditRestartPolicy(s.RestartOnEdit, s.RestartPolicy) != nil || len(s.EditRestartHistory) > SandboxEditHistoryLimit ||
		(len(s.EditRestartHistory) > 0 && len(s.RestartOnEdit) == 0) {
		return false
	}
	for i, h := range s.EditRestartHistory {
		if h.RestartID != "" && (!validEditRestartID(h.RestartID) || slices.ContainsFunc(s.EditRestartHistory[:i], func(prev SandboxServiceEditRestart) bool { return prev.RestartID == h.RestartID })) {
			return false
		}
		if !ValidSandboxCommandHandle(h.Handle) || h.AtUnix < 0 || h.ScheduledAtUnix < 0 ||
			(h.Operation != "apply" && h.Operation != "undo" && h.Operation != "mixed") ||
			len(h.Paths) > SandboxEditHistoryPaths || (len(h.Paths) == 0 && !h.Truncated) {
			return false
		}
		if raw, _ := json.Marshal(h.Paths); len(raw) > SandboxEditHistoryPathBytes {
			return false
		}
		for i, p := range h.Paths {
			if !validWorkspaceChangePath(p) || !SandboxEditPathMatches(s.RestartOnEdit, p) || slices.Contains(h.Paths[:i], p) {
				return false
			}
		}
		if h.Replacement != "" && (!ValidSandboxCommandHandle(h.Replacement) || h.Handle == h.Replacement) {
			return false
		}
		if !validEditOutcome(h.State, h.Reason, h.Replacement) ||
			((h.State == "scheduled" || h.State == "stopping" || h.State == "canceled") && h.ScheduledAtUnix == 0) {
			return false
		}
	}
	return true
}
