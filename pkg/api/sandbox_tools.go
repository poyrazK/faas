package api

import (
	"encoding/json"
	"regexp"
	"time"
)

// Sandbox tools (ADR-20261218142233): a sandbox session published as a
// versioned tool. A version keeps the session's disk only; calls restore a
// clean, idle boot of it, run the version's command with the input on stdin
// and read a JSON object back.

// Sandbox tool version states.
const (
	SandboxToolPublishing = "publishing"
	SandboxToolReady      = "ready"
	SandboxToolFailed     = "failed"
)

// Publish pipeline steps (ADR-20261218142233 §4), in order.
const (
	SandboxToolStepSourceCheckpoint = "source_checkpoint"
	SandboxToolStepCleanBoot        = "clean_boot"
	SandboxToolStepReadyCheckpoint  = "ready_checkpoint"
	SandboxToolStepExamples         = "examples"
	SandboxToolStepCleanup          = "cleanup"
	SandboxToolStepDone             = "done"
)

// Version failure codes (ADR-20261218142233 §4).
const (
	SandboxToolErrSourceCheckpoint = "source_checkpoint_failed"
	SandboxToolErrCleanBoot        = "clean_boot_failed"
	SandboxToolErrReadyCheckpoint  = "ready_checkpoint_failed"
	SandboxToolErrExample          = "example_failed"
	SandboxToolErrTimeout          = "publish_timeout"
	SandboxToolErrDeleted          = "deleted"
)

// Problem codes of the sandbox tool routes.
const (
	CodeSandboxToolInvalid    = "sandbox_tool_invalid"
	CodeSandboxToolPublishing = "sandbox_tool_publishing"
	CodeSandboxToolUnsafe     = "sandbox_tool_unsafe"
	CodeSandboxToolNotFound   = "sandbox_tool_not_found"
	// CodeSandboxToolInputInvalid: a call's input fails the version's
	// input schema (422).
	CodeSandboxToolInputInvalid = "sandbox_tool_input_invalid"
	// CodeSandboxToolNotReady: the tool has no ready version, or the one
	// named is not ready (409).
	CodeSandboxToolNotReady = "sandbox_tool_not_ready"
)

// SandboxToolIODir is the guest directory a call's input and result use:
// input.json is the command's stdin, output.json (when the command writes
// it) its result.
const (
	SandboxToolIODir      = "/workspace/.gregale"
	SandboxToolInputPath  = SandboxToolIODir + "/input.json"
	SandboxToolOutputPath = SandboxToolIODir + "/output.json"
	// SandboxToolFilesDir is where a call's command leaves files; they come
	// back as one archive with a signed download link.
	SandboxToolFilesDir = SandboxToolIODir + "/out"
)

var sandboxToolName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)

// ValidSandboxToolName reports a tool name an account may publish.
func ValidSandboxToolName(name string) bool { return sandboxToolName.MatchString(name) }

// SandboxToolExample is one input the publish pipeline runs, and that the
// version's description shows.
type SandboxToolExample struct {
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// PublishSandboxToolRequest is POST /v1/sandbox-tools: the session's disk
// becomes the next version of the account's tool Name.
type PublishSandboxToolRequest struct {
	SandboxID string `json:"sandbox_id"`
	Name      string `json:"name"`
	// Command is the argv a call runs in /workspace. Entrypoint is the
	// short form: a file under /workspace whose extension picks the
	// interpreter. Exactly one is set.
	Command      []string             `json:"command,omitempty"`
	Entrypoint   string               `json:"entrypoint,omitempty"`
	Description  string               `json:"description"`
	InputSchema  json.RawMessage      `json:"input_schema"`
	OutputSchema json.RawMessage      `json:"output_schema,omitempty"`
	Examples     []SandboxToolExample `json:"examples"`
	TimeoutSec   int                  `json:"timeout_sec,omitempty"`
}

// SandboxToolExampleResult is one example's outcome at publish.
type SandboxToolExampleResult struct {
	Name       string          `json:"name"`
	Passed     bool            `json:"passed"`
	ExitCode   *int            `json:"exit_code,omitempty"`
	Output     json.RawMessage `json:"output,omitempty"`
	Error      string          `json:"error,omitempty"`
	StderrTail string          `json:"stderr_tail,omitempty"`
	DurationMS int64           `json:"duration_ms"`
}

// SandboxToolVersion is one version of a sandbox tool.
type SandboxToolVersion struct {
	N            int                        `json:"n"`
	State        string                     `json:"state"`
	Step         string                     `json:"step,omitempty"`
	Command      []string                   `json:"command"`
	Description  string                     `json:"description"`
	InputSchema  json.RawMessage            `json:"input_schema"`
	OutputSchema json.RawMessage            `json:"output_schema,omitempty"`
	Examples     []SandboxToolExample       `json:"examples"`
	TimeoutSec   int                        `json:"timeout_sec"`
	SourceID     string                     `json:"source_sandbox_id"`
	Results      []SandboxToolExampleResult `json:"example_results,omitempty"`
	Error        *SandboxToolError          `json:"error,omitempty"`
	CreatedAt    time.Time                  `json:"created_at"`
	ReadyAt      *time.Time                 `json:"ready_at,omitempty"`
}

// SandboxToolError says why a version failed.
type SandboxToolError struct {
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
}

// SandboxTool is one tool: its newest ready version, and on a single
// tool's read every version, newest first.
type SandboxTool struct {
	ID        string               `json:"id"`
	Name      string               `json:"name"`
	LatestN   int                  `json:"latest_version,omitempty"`
	CreatedAt time.Time            `json:"created_at"`
	Versions  []SandboxToolVersion `json:"versions,omitempty"`
}

// PublishSandboxToolResponse answers a publish: the tool and the version
// now publishing.
type PublishSandboxToolResponse struct {
	Tool    SandboxTool        `json:"tool"`
	Version SandboxToolVersion `json:"version"`
}

// ListSandboxToolsResponse is GET /v1/sandbox-tools.
type ListSandboxToolsResponse struct {
	Tools []SandboxTool `json:"tools"`
}

// Sandbox tool call states (ADR-20261218142233 §6).
const (
	SandboxToolCallQueued    = "queued"
	SandboxToolCallRunning   = "running"
	SandboxToolCallSucceeded = "succeeded"
	SandboxToolCallFailed    = "failed"
)

// Call failure codes. SandboxToolCallErrTool is the command's own failure
// (a non-zero exit, a timeout, a result that is not a JSON object or fails
// the output schema), an MCP tool error; the rest are the platform's.
const (
	SandboxToolCallErrTool     = "tool_error"
	SandboxToolCallErrStart    = "start_failed"
	SandboxToolCallErrDispatch = "dispatch_failed"
	SandboxToolCallErrTimeout  = "call_timeout"
	SandboxToolCallErrDeleted  = "deleted"
	SandboxToolCallErrFiles    = "files_failed"
)

// CallSandboxToolRequest is POST /v1/sandbox-tools/{name}/calls: Input
// for the tool's newest ready version, or Version when set. An
// Idempotency-Key header makes a repeated request answer with the call the
// first made.
type CallSandboxToolRequest struct {
	Input   json.RawMessage `json:"input"`
	Version int             `json:"version,omitempty"`
}

// SandboxToolCall is one call of a sandbox tool. Output is the result once
// succeeded; a failed call has Error, and its exit code and stderr tail
// when its command ran.
type SandboxToolCall struct {
	ID         string            `json:"id"`
	Tool       string            `json:"tool"`
	Version    int               `json:"version"`
	State      string            `json:"state"`
	Output     json.RawMessage   `json:"output,omitempty"`
	ExitCode   *int              `json:"exit_code,omitempty"`
	StderrTail string            `json:"stderr_tail,omitempty"`
	Error      *SandboxToolError `json:"error,omitempty"`
	// Files is the archive of the files the command left under
	// SandboxToolFilesDir, with a download link signed for this read.
	Files      *SandboxToolCallFiles `json:"files,omitempty"`
	CreatedAt  time.Time             `json:"created_at"`
	StartedAt  *time.Time            `json:"started_at,omitempty"`
	FinishedAt *time.Time            `json:"finished_at,omitempty"`
	DurationMS int64                 `json:"duration_ms,omitempty"`
}

// Done reports a call that will not change again.
func (c SandboxToolCall) Done() bool {
	return c.State == SandboxToolCallSucceeded || c.State == SandboxToolCallFailed
}

// SandboxToolCallFiles is a call's file archive (a tar of
// SandboxToolFilesDir). URL is a download link signed for one read, empty
// once the archive expired.
type SandboxToolCallFiles struct {
	SnapshotID string    `json:"snapshot_id"`
	Bytes      int64     `json:"bytes"`
	SHA256     string    `json:"sha256"`
	Entries    int64     `json:"entries,omitempty"`
	ExpiresAt  time.Time `json:"expires_at"`
	URL        string    `json:"url,omitempty"`
}
