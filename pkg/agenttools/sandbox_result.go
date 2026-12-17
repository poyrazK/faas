package agenttools

import (
	"bytes"
	"encoding/json"
	"fmt"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

// SandboxActionKinds maps gregale_sandbox's actions to the action kinds a
// session runs. open and close are not actions of a session.
var SandboxActionKinds = map[string]string{
	"exec": api.SandboxExecActionExec, "read_file": api.SandboxExecActionFileRead,
	"write_file": api.SandboxExecActionFileWrite, "list_files": api.SandboxExecActionFileList,
}

// sandboxActionName is the tool's name for an action kind.
func sandboxActionName(kind string) string {
	for name, k := range SandboxActionKinds {
		if k == kind {
			return name
		}
	}
	return ""
}

// SandboxUnreadable is the error of an action whose answer was not the
// JSON its kind writes.
const SandboxUnreadable = "the action's answer could not be read"

// SandboxResult is an ended gregale_sandbox action as the model reads it,
// the same behind every door. ResultURL is the RAP door's, whose caller
// holds a credential that reads it.
type SandboxResult struct {
	SessionID string `json:"session_id"`
	Action    string `json:"action"`
	Seq       int    `json:"seq"`
	// exec's
	ExitCode       *int   `json:"exit_code,omitempty"`
	Signal         int    `json:"signal,omitempty"`
	TimedOut       bool   `json:"timed_out,omitempty"`
	WallTimeMillis int64  `json:"wall_time_ms,omitempty"`
	Stdout         string `json:"stdout,omitempty"`
	Stderr         string `json:"stderr,omitempty"`
	// StdoutDropped and StderrDropped count the bytes the result left out
	// of each stream, from its middle, here or in the sandbox.
	StdoutDropped int64 `json:"stdout_dropped,omitempty"`
	StderrDropped int64 `json:"stderr_dropped,omitempty"`
	// read_file's and write_file's
	Path     string `json:"path,omitempty"`
	Bytes    *int64 `json:"bytes,omitempty"`
	Content  string `json:"content,omitempty"`
	Encoding string `json:"encoding,omitempty"`
	// list_files' (and open's)
	Entries   []json.RawMessage `json:"entries,omitempty"`
	Truncated bool              `json:"truncated,omitempty"`
	ResultURL string            `json:"result_url,omitempty"`
	Error     string            `json:"error,omitempty"`
}

// SandboxEnd reads what the action left: its JSON answer when it ran, and
// otherwise why it did not.
func SandboxEnd(end ActionEnd) SandboxResult {
	action := sandboxActionName(end.Kind)
	if end.Seq == 1 {
		action = "open"
	}
	result := SandboxResult{SessionID: end.SessionID, Action: action, Seq: end.Seq}
	switch {
	case end.ExitCode == nil && len(bytes.TrimSpace(end.Output)) > 0:
		// agentd's own end, such as a timeout: the session may still run.
		result.Error = string(bytes.ToValidUTF8(bytes.TrimSpace(end.Output), nil))
	case end.ExitCode == nil:
		result.Error = "the session ended before the action finished"
		if end.OutcomeCode != "" {
			result.Error += " (" + end.OutcomeCode + ")"
		}
	case *end.ExitCode != 0:
		result.Error = string(bytes.ToValidUTF8(bytes.TrimSpace(end.Output), nil))
		if result.Error == "" {
			result.Error = fmt.Sprintf("the action exited %d", *end.ExitCode)
		}
	default:
		if !readSandboxEnd(end.Kind, end.Output, &result) {
			result.Error = SandboxUnreadable
		}
	}
	return result
}

// readSandboxEnd fills result from an action kind's JSON answer.
func readSandboxEnd(kind string, output []byte, result *SandboxResult) bool {
	switch kind {
	case api.SandboxExecActionExec:
		var r api.SandboxExecResult
		if json.Unmarshal(output, &r) != nil {
			return false
		}
		code := r.ExitCode
		result.ExitCode, result.Signal, result.TimedOut, result.WallTimeMillis = &code, r.Signal, r.TimedOut, r.WallTimeMillis
		result.Stdout, result.Stderr, result.StdoutDropped, result.StderrDropped = r.Stdout, r.Stderr, r.StdoutDropped, r.StderrDropped
	case api.SandboxExecActionFileRead:
		var r api.SandboxExecFileRead
		if json.Unmarshal(output, &r) != nil {
			return false
		}
		n := r.Bytes
		result.Path, result.Bytes, result.Content, result.Encoding, result.Truncated = r.Path, &n, r.Content, r.Encoding, r.Truncated
	case api.SandboxExecActionFileWrite:
		var r api.SandboxExecFileWritten
		if json.Unmarshal(output, &r) != nil {
			return false
		}
		n := r.Bytes
		result.Path, result.Bytes = r.Path, &n
	case api.SandboxExecActionFileList:
		var r struct {
			Entries   []json.RawMessage `json:"entries"`
			Truncated bool              `json:"truncated"`
		}
		if json.Unmarshal(output, &r) != nil {
			return false
		}
		result.Entries, result.Truncated = r.Entries, r.Truncated
	default:
		return false
	}
	return true
}

// JSON is the result as the tool result's text.
func (r SandboxResult) JSON() string {
	text, _ := json.Marshal(r)
	return string(text)
}

// Shorter takes one step toward a smaller result: output keeps its end,
// where errors are, and a file its start; then the entries and the error.
// It reports false when nothing is left to drop.
func (r SandboxResult) Shorter() (SandboxResult, bool) {
	switch {
	case len(r.Stdout)+len(r.Stderr) > 0:
		if len(r.Stdout) >= len(r.Stderr) {
			r.Stdout, r.StdoutDropped = shortenTail(r.Stdout, r.StdoutDropped)
		} else {
			r.Stderr, r.StderrDropped = shortenTail(r.Stderr, r.StderrDropped)
		}
	case r.Content != "":
		n := len(r.Content) * 3 / 4
		if r.Encoding == "base64" {
			n -= n % 4
		}
		r.Content, r.Truncated = ShortenTo(r.Content, n), true
	case len(r.Entries) > 0:
		r.Entries, r.Truncated = r.Entries[:len(r.Entries)/2], true
	case r.Error != "":
		r.Error = Shorten(r.Error)
	default:
		return r, false
	}
	return r, true
}

// shortenTail drops a quarter of s from its start, keeping its end whole
// at a rune boundary, and adds what it dropped to dropped.
func shortenTail(s string, dropped int64) (string, int64) {
	n := len(s) / 4
	if n == 0 {
		return "", dropped + int64(len(s))
	}
	for n < len(s) && !utf8.RuneStart(s[n]) {
		n++
	}
	return s[n:], dropped + int64(n)
}
