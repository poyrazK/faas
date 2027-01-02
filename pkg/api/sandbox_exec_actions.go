package api

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// Exec sessions (ADR-20261207200000): gregale_sandbox gives a stateless
// agent a sandbox session it drives one action per call, as gregale_browser
// drives a browser. An action is a sandbox_actions row of one of these
// kinds; vmmd runs it over the guest's sandbox protocol, so it works on any
// image, and returns its end as JSON (SandboxExecResult, or the guest's file
// list or read) with exit code 0. Exit code -1 is an action that could not
// run, its output the reason.
const (
	SandboxExecActionExec           = "exec"
	SandboxExecActionFileRead       = "file_read"
	SandboxExecActionFileWrite      = "file_write"
	SandboxExecActionFileList       = "file_list"
	SandboxExecActionCheckpoint     = "workspace_checkpoint"
	SandboxExecActionArtifactSave   = "artifact_save"
	SandboxExecActionArtifactImport = "artifact_import"
)

// SandboxExecActionKinds are the exec session's action kinds.
var SandboxExecActionKinds = []string{SandboxExecActionExec, SandboxExecActionFileRead, SandboxExecActionFileWrite, SandboxExecActionFileList, SandboxExecActionCheckpoint,
	SandboxExecActionArtifactSave, SandboxExecActionArtifactImport}

func IsArtifactTransfer(kind string) bool {
	return kind == SandboxExecActionArtifactSave || kind == SandboxExecActionArtifactImport
}

// AgentArtifactReceipt is the full transfer result. File bytes never enter the action row.
type AgentArtifactReceipt struct {
	Bytes  int64  `json:"bytes"`
	SHA256 string `json:"sha256"`
}

// IsSandboxExecActionKind reports whether kind is an exec session's action.
func IsSandboxExecActionKind(kind string) bool { return slices.Contains(SandboxExecActionKinds, kind) }

// SandboxExecAction is an exec session action's fields: exec's argv (or
// shell, run as sh -c), workdir, env and timeout_s; file_read's path;
// file_write's path, content and mode; file_list's path and depth.
type SandboxExecAction struct {
	Argv     []string          `json:"argv,omitempty"`
	Shell    string            `json:"shell,omitempty"`
	Workdir  string            `json:"workdir,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
	TimeoutS int               `json:"timeout_s,omitempty"`
	Path     string            `json:"path,omitempty"`
	Content  []byte            `json:"content,omitempty"`
	Mode     uint32            `json:"mode,omitempty"`
	Depth    int               `json:"depth,omitempty"`
}

// Command is the argv exec runs: argv as given, or sh -c with shell.
func (a SandboxExecAction) Command() []string {
	if a.Shell != "" {
		return []string{"sh", "-c", a.Shell}
	}
	return a.Argv
}

// SandboxExecResult is an exec action's end: the command's exit code, and
// each stream's kept bytes. A stream over its cap keeps its head and tail
// with the bytes between dropped; *_dropped counts them.
type SandboxExecResult struct {
	ExitCode       int    `json:"exit_code"`
	Signal         int    `json:"signal,omitempty"`
	TimedOut       bool   `json:"timed_out,omitempty"`
	WallTimeMillis int64  `json:"wall_time_ms"`
	Stdout         string `json:"stdout"`
	Stderr         string `json:"stderr"`
	StdoutDropped  int64  `json:"stdout_dropped,omitempty"`
	StderrDropped  int64  `json:"stderr_dropped,omitempty"`
	// Hint is SandboxCommandHint's next step after a failure.
	Hint string `json:"hint,omitempty"`
}

// SandboxExecFileRead is a file_read action's end: the file's text, or its
// bytes in base64 when they are not UTF-8.
type SandboxExecFileRead struct {
	Path      string `json:"path"`
	Bytes     int64  `json:"bytes"`
	Content   string `json:"content"`
	Encoding  string `json:"encoding,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

// SandboxExecFileWritten is a file_write action's end.
type SandboxExecFileWritten struct {
	Path  string `json:"path"`
	Bytes int64  `json:"bytes"`
}

var sandboxExecEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

// ValidateSandboxExecAction checks an exec session action for kind with the
// plan's limits, and returns why it is refused, or "". apid checks it before
// the row is written and vmmd again before it runs.
func ValidateSandboxExecAction(plan Plan, kind string, a SandboxExecAction) string {
	text := func(v string, limit int) bool {
		return len(v) <= limit && utf8.ValidString(v) && !strings.ContainsRune(v, 0)
	}
	path := func(required bool) string {
		if a.Path == "" {
			if required {
				return kind + " needs a path"
			}
			return ""
		}
		if !text(a.Path, SandboxExecPathMaxBytes) {
			return fmt.Sprintf("path must be at most %d bytes of UTF-8 without NUL", SandboxExecPathMaxBytes)
		}
		return ""
	}
	execOnly := len(a.Argv) > 0 || a.Shell != "" || a.Workdir != "" || len(a.Env) > 0 || a.TimeoutS != 0
	switch kind {
	case SandboxExecActionArtifactSave, SandboxExecActionArtifactImport:
		if execOnly || len(a.Content) > 0 || a.Mode != 0 || a.Depth != 0 {
			return "an artifact transfer takes one workspace path"
		}
		return path(true)
	case SandboxExecActionCheckpoint:
		if execOnly || a.Path != "" || len(a.Content) > 0 || a.Mode != 0 || a.Depth != 0 {
			return "checkpoint takes only session_id"
		}
		return ""
	case SandboxExecActionExec:
		if a.Path != "" || len(a.Content) > 0 || a.Mode != 0 || a.Depth != 0 {
			return "exec takes argv or shell, and workdir, env and timeout_s"
		}
		if (len(a.Argv) == 0) == (a.Shell == "") {
			return "exec needs argv or shell, not both"
		}
		if len(a.Argv) > SandboxExecArgvMax || len(a.Argv) > 0 && a.Argv[0] == "" {
			return fmt.Sprintf("argv must have 1-%d entries and a command first", SandboxExecArgvMax)
		}
		for _, arg := range a.Argv {
			if !text(arg, SandboxExecWriteMaxBytes) {
				return "argv entries must be UTF-8 without NUL"
			}
		}
		if !text(a.Shell, SandboxExecWriteMaxBytes) {
			return "shell must be UTF-8 without NUL"
		}
		if !text(a.Workdir, SandboxExecPathMaxBytes) {
			return fmt.Sprintf("workdir must be at most %d bytes of UTF-8 without NUL", SandboxExecPathMaxBytes)
		}
		if len(a.Env) > SandboxExecEnvMax {
			return fmt.Sprintf("env takes at most %d variables", SandboxExecEnvMax)
		}
		for k, v := range a.Env {
			if !sandboxExecEnvName.MatchString(k) || !text(v, SandboxExecWriteMaxBytes) {
				return "env names must be letters, digits and underscores, not starting with a digit, and values UTF-8 without NUL"
			}
		}
		if limit := SandboxExecActionTimeoutSec[plan.PlanIndex()]; a.TimeoutS < 0 || a.TimeoutS > limit {
			return fmt.Sprintf("timeout_s must be 1-%d on this plan (SandboxExecActionTimeoutSec), or 0 for that", limit)
		}
		return ""
	case SandboxExecActionFileRead:
		if execOnly || len(a.Content) > 0 || a.Mode != 0 || a.Depth != 0 {
			return "file_read takes a path"
		}
		return path(true)
	case SandboxExecActionFileWrite:
		if execOnly || a.Depth != 0 {
			return "file_write takes path, content and mode"
		}
		if len(a.Content) > SandboxExecWriteMaxBytes {
			return fmt.Sprintf("content is at most %d bytes per call; append larger files in parts with exec", SandboxExecWriteMaxBytes)
		}
		if a.Mode&^0o777 != 0 {
			return "mode must be permission bits, such as 420 (0644) or 493 (0755)"
		}
		return path(true)
	case SandboxExecActionFileList:
		if execOnly || len(a.Content) > 0 || a.Mode != 0 {
			return "file_list takes path and depth"
		}
		if a.Depth < 0 || a.Depth > SandboxExecListDepthMax {
			return fmt.Sprintf("depth must be 1-%d levels; 1 by default", SandboxExecListDepthMax)
		}
		return path(false)
	}
	return "unknown exec session action " + kind
}

// SandboxExecTimeout is how long an exec session action may run: exec's
// timeout_s, else the plan's SandboxExecActionTimeoutSec; file actions the
// browser's action timeout.
func SandboxExecTimeout(plan Plan, kind string, timeoutS int) int {
	if IsArtifactTransfer(kind) {
		return AgentArtifactTransferSeconds
	}
	if kind == SandboxExecActionCheckpoint {
		return SandboxPersistTimeoutSec
	}
	limit := SandboxExecActionTimeoutSec[plan.PlanIndex()]
	if kind != SandboxExecActionExec {
		return min(SandboxBrowserActionTimeoutSec[plan.PlanIndex()], limit)
	}
	if timeoutS > 0 && timeoutS < limit {
		return timeoutS
	}
	return limit
}
