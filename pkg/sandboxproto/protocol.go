// Package sandboxproto is the host/guest wire contract of a sandbox session
// (ADR-20261027090013 §4): the operations guest-init's sandbox server runs
// for vmmd, many per session.
//
// Every operation is one vsock connection to VsockPort. The host sends one
// request frame and, for an upload, data frames and a data-end frame; a
// command's stdin, resize and kill frames may follow while it runs. The
// guest answers with stdout, stderr or data frames and exactly one result
// or error frame, then closes. File paths are resolved inside the guest and
// confined to the workspace, unless a request sets Filesystem; no host
// component parses a guest filesystem.
//
// The frame header matches the other vsock protocols (agentrunproto,
// apptaskproto): a 4-byte big-endian type and a 4-byte big-endian length.
package sandboxproto

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

const (
	// VsockPort is the guest listener of a sandbox session. It is distinct
	// from resume (1024), job exit (1026) through agent runs (1033) and the
	// app task fork-exec helper (1034).
	VsockPort uint32 = 1035

	// Host to guest.
	FrameRequest  uint32 = 1
	FrameStdin    uint32 = 6
	FrameStdinEOF uint32 = 7
	FrameResize   uint32 = 8
	FrameKill     uint32 = 9
	FrameDataEnd  uint32 = 11
	// Guest to host.
	FrameStdout uint32 = 2
	FrameStderr uint32 = 3
	FrameResult uint32 = 4
	FrameError  uint32 = 5
	// Either way: file contents and workspace archives.
	FrameData uint32 = 10

	frameHeaderBytes = 8
	// ChunkBytes is the largest stream or data frame a side writes.
	ChunkBytes = 64 << 10
	// maxControlFrameBytes bounds request, result, error and resize frames.
	maxControlFrameBytes = 4 << 20
	maxFrameBytes        = max(maxControlFrameBytes, ChunkBytes)
)

// Operations.
const (
	OpExec        = "exec"
	OpExecList    = "exec_list"
	OpEvents      = "events"
	OpStackUp     = "stack_up"
	OpStackStatus = "stack_status"
	OpStackWait   = "stack_wait"
	OpStackRetry  = "stack_retry"
	OpStackDown   = "stack_down"
	OpExecOutput  = "exec_output"
	// OpExecStats reads optional live or final usage without argv or output.
	OpExecStats = "exec_stats"
	OpExecKill  = "exec_kill"
	// OpExecInput writes to a background command's stdin, ends its input,
	// or resizes its terminal (ADR-20261027090013 step 12). The request
	// carries the bytes, so a caller that cannot hold a stream open, such as
	// an HTTP client, can drive a terminal command between output polls.
	OpExecInput = "exec_input"
	// OpExecReady waits for a loopback service while a background command runs.
	OpExecReady      = "exec_ready"
	OpServiceStart   = "service_start"
	OpServiceList    = "service_list"
	OpServiceGet     = "service_get"
	OpServiceStop    = "service_stop"
	OpServiceRestart = "service_restart"
	OpServiceDelete  = "service_delete"
	// OpSessionEnv replaces the session's environment (ADR-20261027090013
	// step 13): variables every later command gets, under its own request's
	// env. guest-init keeps them in memory only; the result names them and
	// never carries their values.
	OpSessionEnv = "session_env"
	// OpCodeRun runs code in a code context's Jupyter kernel
	// (ADR-20261027090013 step 14). Its stdout and stderr stream as frames;
	// the result carries rich outputs, the error and the execution count.
	OpCodeRun = "code_run"
	// OpCodeRunStream is OpCodeRun whose rich outputs also stream, each as
	// an event frame carrying one CodeOutput as it comes; the result still
	// lists them all. A guest from before it answers "unknown op", so a host
	// falls back to OpCodeRun.
	OpCodeRunStream = "code_run_stream"
	// OpCodeContext creates, lists, restarts or removes code contexts.
	OpCodeContext = "code_context"
	OpFileRead    = "file_read"
	// OpFileRange returns a bounded FileRange in the result frame. A
	// distinct op prevents older guests from streaming the whole file.
	OpFileRange         = "file_range"
	OpFileSearch        = "file_search"
	OpFileEdit          = "file_edit"
	OpWorkspaceBaseline = "workspace_baseline"
	OpWorkspaceDiff     = "workspace_diff"
	OpWorkspaceRestore  = "workspace_restore"
	OpWorkspaceApply    = "workspace_apply"
	OpWorkspacePlan     = "workspace_plan"
	OpWorkspaceUndo     = "workspace_undo"
	OpFileWrite         = "file_write"
	OpFileList          = "file_list"
	OpFileStat          = "file_stat"
	OpFileRemove        = "file_remove"
	OpFileMkdir         = "file_mkdir"
	OpFileRename        = "file_rename"
	OpArchiveCreate     = "archive_create"
	OpArchiveExtract    = "archive_extract"
	OpArchiveInstall    = "archive_install"
	// OpPortConnect opens a TCP connection to a guest port on loopback and
	// splices it with the operation's data frames (ADR-20261027090013 §11):
	// the host's data frames go to the port, a data-end frame half-closes
	// it, and what the port sends comes back as data frames. The result
	// follows once both directions are done.
	OpPortConnect = "port_connect"
	// OpTemplateStart runs a template's start and ready commands in a
	// session restored from its warm snapshot (ADR-20261027090013 §12),
	// which was captured before them; it answers once the ready command
	// passes. Only vmmd sends it, once, right after the restore: callers'
	// requests that name it are refused (IsHostOnly).
	OpTemplateStart = "template_start"
	// OpForked tells a session restored from another session's fork capture
	// that it is a fork (ADR-20261122132055 §3): later commands get
	// GREGALE_FORKED_FROM, and running commands started with
	// reseed_on_fork get SIGUSR2 to reseed their own PRNG state. Only vmmd
	// sends it, once, right after the restore.
	OpForked = "forked"
	// OpGrowWorkspace grows an ephemeral session's drive1 filesystem online
	// to its drive's size, which vmmd extended to the plan's workspace
	// (SandboxWorkspaceMaxMB): the session's /workspace and every other
	// write live on it. Only vmmd sends it, right after the boot or restore.
	OpGrowWorkspace = "grow_workspace"
	// OpEgressTrust installs a session's broker CA in the guest's trust
	// stores and its credential placeholders in the platform environment
	// (ADR-20261208174206 §5). Only vmmd sends it.
	OpEgressTrust = "egress_trust"
	// OpDockerStart starts the session's Docker Engine (ADR-20261207161113
	// §3): guest-init puts /var/lib/docker on drive1 beside the root
	// overlay, enables the cgroup controllers, writes daemon.json and runs
	// dockerd until its socket answers, within TimeoutMillis. It answers
	// DockerStartResult. Only vmmd sends it, once, after grow_workspace.
	OpDockerStart = "docker_start"
	// OpPrivateStart turns on private access (ADR-20261223130000 §2):
	// guest-init resolves PrivateDomains and relays connections to them to
	// PrivateHostPort. Sent again, it replaces the names. Only vmmd sends
	// it, after the boot or restore and before docker_start.
	OpPrivateStart = "private_start"
	// OpBucketsMount shows the session's buckets as folders
	// (ADR-20261231182920 §4). Sent again after a restore, it keeps the
	// folders and forgets the names they remember. Only vmmd sends it,
	// before Docker and any command.
	OpBucketsMount = "buckets_mount"
	// OpSessionState reports what of the session would outlive a capture
	// other sessions restore (ADR-20261209094558 §1.2): how many session
	// environment variables are set, never their names or values. Only vmmd
	// sends it, before it captures a session as a checkpoint.
	OpSessionState = "session_state"
	// OpSync flushes the guest's filesystems to its drives (sync(2)), so a
	// host-side backup of a drive holds what the guest wrote
	// (ADR-20261209094558 §2.3). It needs no shell in the image. Only vmmd
	// sends it; a guest-init from before it answers an error, and vmmd runs
	// sync through /bin/sh instead.
	OpSync = "sync"
	// OpFsUsage reports how full the filesystem holding /workspace is
	// (ADR-20261214155209 §2), as FsUsageResult. Only vmmd sends it, for
	// a session's live stats; a guest-init from before it answers an error.
	OpFsUsage = "fs_usage"
	// OpAwakeWait answers once no keep_awake command holds the session
	// awake, or after wait_ms, as AwakeResult (ADR-20261227143703 amendment
	// 1). Only vmmd sends it; a guest-init from before it answers an error.
	OpAwakeWait = "awake_wait"
)

// ForkedFromEnv names the fork's source session in a fork's commands.
const ForkedFromEnv = "GREGALE_FORKED_FROM"

// IsHostOnly reports whether only vmmd may send op, never a caller.
func IsHostOnly(op string) bool {
	return op == OpTemplateStart || op == OpForked || op == OpGrowWorkspace || op == OpEgressTrust || op == OpDockerStart || op == OpPrivateStart || op == OpBucketsMount ||
		op == OpSessionState || op == OpSync || op == OpFsUsage || op == OpAwakeWait
}

// Command users (ADR-20261027090013 §10).
const (
	RunAsUser = "user"
	RunAsRoot = "root"
)

// Limits of one operation. The plan's own limits (pkg/api/limits.go
// SandboxExec*) are applied by the host and are never above these.
const (
	MaxArgv          = 1024
	MaxCommandBytes  = 256 << 10
	MaxEnvEntries    = 128
	MaxEnvValueBytes = 32 << 10
	// MaxEnvBytes bounds one env (names and values together), so a
	// command's env under the session's stays well inside execve's limit.
	MaxEnvBytes      = 256 << 10
	MaxPathBytes     = api.SandboxFilePathMaxBytes
	MaxTimeoutMillis = 3600 * 1000
	// MaxKeepAwakeMillis bounds a keep_awake command's timeout: the longest
	// run limit of a persistent session (SandboxPersistentRunMaxSec).
	MaxKeepAwakeMillis = 7 * 24 * 3600 * 1000
	// MaxAwakeWaitMillis bounds one awake_wait.
	MaxAwakeWaitMillis = 60 * 1000
	MaxOutputBytes     = 16 << 20
	MaxListDepth       = 16
	MaxListEntries     = 10_000
	MaxWriteBytes      = 1 << 30
	MaxArchiveEntries  = 1_000_000
	MaxArchiveBytes    = 64 << 30
	// MaxBackgroundCommands bounds a session's background commands, running
	// or finished and not yet forgotten.
	MaxBackgroundCommands = 32
	// MaxInputBytes bounds one exec_input's stdin bytes.
	MaxInputBytes = 1 << 20
	// MaxCodeBytes bounds one code_run's code.
	MaxCodeBytes = 1 << 20
	// StopGrace is how long a timed-out command has between SIGTERM and
	// SIGKILL.
	StopGrace = 2 * time.Second
)

// Error codes the guest reports.
const (
	CodeInvalidRequest   = "invalid_request"
	CodeNotFound         = "not_found"
	CodeExists           = "exists"
	CodeFileConflict     = "file_conflict"
	CodeOutsideWorkspace = "outside_workspace"
	CodePermission       = "permission_denied"
	CodeNotADirectory    = "not_a_directory"
	CodeIsADirectory     = "is_a_directory"
	CodeNotEmpty         = "not_empty"
	CodeTooLarge         = "too_large"
	CodeLimit            = "limit"
	CodeUnsupported      = "unsupported"
	CodeStartFailed      = "start_failed"
	CodeCommandConflict  = "command_conflict"
	CodeInternal         = "internal"
	// CodePortClosed: nothing listens on the guest port a port_connect
	// names.
	CodePortClosed = "port_closed"
	// CodeCommandEnded: exec_input named a command that has exited, or
	// whose input was already ended.
	CodeCommandEnded = "command_ended"
	// CodeInputStalled: exec_input's write timed out because the command
	// stopped reading. Part of the input may have been written, so a
	// client must not resend it whole.
	CodeInputStalled = "input_stalled"
)

var (
	ErrInvalidRequest  = errors.New("sandbox protocol: invalid request")
	ErrFrameTooLarge   = errors.New("sandbox protocol: frame too large")
	ErrUnexpectedFrame = errors.New("sandbox protocol: unexpected frame")
	// ErrDownloadMismatch is a file or archive whose result does not count
	// the bytes the guest sent.
	ErrDownloadMismatch = errors.New("sandbox protocol: the result does not match the bytes sent")
)

// Request is one operation. Fields an operation does not use must be empty.
type Request struct {
	Op string `json:"op"`

	// exec
	Argv       []string          `json:"argv,omitempty"`
	Workdir    string            `json:"workdir,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	TTY        bool              `json:"tty,omitempty"`
	Rows       uint16            `json:"rows,omitempty"`
	Cols       uint16            `json:"cols,omitempty"`
	Background bool              `json:"background,omitempty"`
	// CommandKey is a digest of the verified session ID and caller's
	// idempotency key. Only keyed background execs carry it.
	CommandKey     string                    `json:"command_key,omitempty"`
	TimeoutMillis  int64                     `json:"timeout_ms,omitempty"`
	MaxOutputBytes int64                     `json:"max_output_bytes,omitempty"`
	Limits         *api.SandboxCommandLimits `json:"limits,omitempty"`
	RunAs          string                    `json:"run_as,omitempty"`
	// ReseedOnFork asks for SIGUSR2 when the session this command runs in
	// is forked: the command runs on in each fork with the memory it had at
	// the fork, PRNG state included (ADR-20261122132055 §3).
	ReseedOnFork bool `json:"reseed_on_fork,omitempty"`
	// KeepAwake counts a background command as activity while it runs
	// (ADR-20261227143703 amendment 1). KeepAwakeQuietMillis stops counting
	// one that has neither printed nor been sent input for that long: the
	// session then pauses under it, and it counts again when a later call
	// finds that it printed or was sent input. 0 counts it until it exits.
	KeepAwake            bool  `json:"keep_awake,omitempty"`
	KeepAwakeQuietMillis int64 `json:"keep_awake_quiet_ms,omitempty"`
	// Service starts use the background exec fields and optional Ready.
	// Restarts carry only the current session's execution ceilings.
	ServiceName   string                           `json:"service_name,omitempty"`
	Events        *api.SandboxEventQuery           `json:"events,omitempty"`
	Stack         *api.SandboxStackRequest         `json:"stack,omitempty"`
	StackRetry    *api.SandboxStackRetryRequest    `json:"stack_retry,omitempty"`
	HealthCheck   *api.SandboxServiceHealthCheck   `json:"health_check,omitempty"`
	RestartPolicy *api.SandboxServiceRestartPolicy `json:"restart_policy,omitempty"`
	RestartOnEdit []string                         `json:"restart_on_edit,omitempty"`

	// exec_output, exec_kill, exec_input, exec_ready, exec_stats
	Handle       string                          `json:"handle,omitempty"`
	Live         bool                            `json:"live,omitempty"`
	Ready        *api.SandboxCommandReadyRequest `json:"ready,omitempty"`
	StdoutOffset int64                           `json:"stdout_offset,omitempty"`
	StderrOffset int64                           `json:"stderr_offset,omitempty"`
	WaitFor      string                          `json:"wait_for,omitempty"`
	WaitMillis   int64                           `json:"wait_ms,omitempty"`
	Signal       string                          `json:"signal,omitempty"`

	// exec_input. Rows and Cols, when set, resize the command's terminal;
	// then Input is written to its stdin, and CloseInput ends it.
	Input      []byte `json:"input,omitempty"`
	CloseInput bool   `json:"close_input,omitempty"`

	// files and archives
	Path      string `json:"path,omitempty"`
	To        string `json:"to,omitempty"`
	Recursive bool   `json:"recursive,omitempty"`
	Parents   bool   `json:"parents,omitempty"`
	Mode      uint32 `json:"mode,omitempty"`
	Depth     int    `json:"depth,omitempty"`
	MaxBytes  int64  `json:"max_bytes,omitempty"`
	// Filesystem lets a files operation's paths be anywhere in the guest
	// (ADR-20270101094500). They are absolute then, and RunAs is the user
	// whose permissions apply, as for exec. A guest from before it refuses
	// the field, so a path is never read as another one.
	Filesystem bool `json:"filesystem,omitempty"`
	// file_range starts at Offset unless Tail selects the final MaxBytes.
	Offset int64 `json:"offset,omitempty"`
	Tail   bool  `json:"tail,omitempty"`
	// Search contains the complete file_search request, including its path.
	Search *api.SandboxFileSearchRequest `json:"search,omitempty"`
	Edit   *api.SandboxFileEditRequest   `json:"edit,omitempty"`
	// The gateway binds guest memory to the verified session, even when
	// a checkpoint has been restored into a different sandbox.
	WorkspaceSession string                               `json:"workspace_session,omitempty"`
	Baseline         *api.SandboxWorkspaceBaselineRequest `json:"baseline,omitempty"`
	Diff             *api.SandboxWorkspaceDiffRequest     `json:"diff,omitempty"`
	Restore          *api.SandboxWorkspaceRestoreRequest  `json:"restore,omitempty"`
	Apply            *api.SandboxWorkspaceApplyRequest    `json:"apply,omitempty"`
	Plan             *api.SandboxWorkspacePlanRequest     `json:"plan,omitempty"`
	Undo             *api.SandboxWorkspaceUndoRequest     `json:"undo,omitempty"`
	// DeviceBytes is grow_workspace's drive size: the guest waits for its
	// block device to reach it before resizing, since after a restore the
	// kernel applies a rescanned capacity asynchronously.
	DeviceBytes int64 `json:"device_bytes,omitempty"`
	// MaxEntries bounds an extracted archive.
	MaxEntries int `json:"max_entries,omitempty"`
	// RegistryMirror tells docker_start that vmmd serves the node's
	// Docker Hub cache on DockerMirrorHostPort (ADR-20261207161113 §6).
	RegistryMirror bool `json:"registry_mirror,omitempty"`
	// PrivateDomains are private_start's names: <app>.internal,
	// <app>.<environment>.internal and api.SandboxPrivateGroupWildcard.
	PrivateDomains []string `json:"private_domains,omitempty"`
	// BucketMounts are buckets_mount's folders.
	BucketMounts []BucketMount `json:"bucket_mounts,omitempty"`
	// Chunked asks file_fetch to send large files as chunk lists.
	Chunked bool `json:"chunked,omitempty"`
	// Passive marks a file_watch that is not the session's activity
	// (ADR-20261218140941 slice 4): vmmd neither counts it as a call nor
	// thaws a frozen VM for it, so the session freezes and pauses as if it
	// were not open, and a pause ends it. vmmd reads it; the guest ignores it.
	Passive bool `json:"passive,omitempty"`
	// Ignore are file_manifest's ignore patterns, .gitignore lines relative
	// to Path (pkg/wsync), at most wsync.MaxPatterns.
	Ignore []string `json:"ignore,omitempty"`
	// Dirs asks file_manifest to list the directories that hold nothing
	// synced (wsync.TypeDir), and says the client can sync them.
	Dirs bool `json:"dirs,omitempty"`
	// IncludeUnpackedBytes opts in to the optional archive_create result field.
	IncludeUnpackedBytes bool `json:"include_unpacked_bytes,omitempty"`
	// Area names where an archive operation's path is: empty is the
	// workspace; AreaBrowserProfile is the browser profile's staging
	// directory (ADR-20261128180713 §2), outside the workspace so a
	// workspace persist never carries a profile. Only vmmd sets it.
	Area string `json:"area,omitempty"`

	// port_connect
	Port int `json:"port,omitempty"`

	// code_run and code_context. Context names a code context (empty: the
	// default one); Action is a CodeAction; Language and Workdir go with
	// create. TimeoutMillis and MaxOutputBytes bound a run.
	Code     string `json:"code,omitempty"`
	Context  string `json:"context,omitempty"`
	Action   string `json:"action,omitempty"`
	Language string `json:"language,omitempty"`
	// CodeEnv is one code run's environment, over the session's. It is not
	// Env, which a guest from before it would ignore rather than refuse.
	CodeEnv map[string]string `json:"code_env,omitempty"`

	// template_start; the ready timeout is TimeoutMillis.
	StartCmd string `json:"start_cmd,omitempty"`
	ReadyCmd string `json:"ready_cmd,omitempty"`

	// forked: the fork's source session.
	ForkedFrom string `json:"forked_from,omitempty"`

	// egress_trust: the session's broker CA, PEM; its placeholders are Env.
	EgressCA string `json:"egress_ca,omitempty"`
	// DockerAuths are egress_trust's registry logins for the session's
	// Docker Engine (ADR-20261207161113 §12): guest-init writes each
	// username and placeholder into the Docker config and trusts the CA
	// for each host in Docker's certs.d. A guest-init from before them
	// refuses the field, and the session does not run half logged in.
	DockerAuths []DockerAuth `json:"docker_auths,omitempty"`
}

// DockerAuth is one registry login egress_trust writes.
type DockerAuth struct {
	Registry    string   `json:"registry"`
	Username    string   `json:"username"`
	Placeholder string   `json:"placeholder"`
	Hosts       []string `json:"hosts"`
}

// EgressTrustMaxCABytes is api.SandboxEgressTrustCAMaxBytes.
var EgressTrustMaxCABytes = api.SandboxEgressTrustCAMaxBytes

// EgressTrustResult answers egress_trust: the system bundles the CA was
// added to.
type EgressTrustResult struct {
	Bundles []string `json:"bundles"`
}

// ForkedResult answers forked: how many running commands got SIGUSR2.
type ForkedResult struct {
	Signaled int `json:"signaled"`
}

// MaxDockerStartMillis bounds docker_start's wait for dockerd.
const MaxDockerStartMillis = 5 * 60 * 1000

const (
	// DockerMirrorHostPort is the host vsock port vmmd serves a Docker
	// session's Docker Hub cache on (ADR-20261207161113 §6).
	DockerMirrorHostPort uint32 = 1044
	// DockerMirrorGuestPort is the guest loopback port guest-init relays
	// to it; dockerd lists http://127.0.0.1:DockerMirrorGuestPort as its
	// Docker Hub mirror.
	DockerMirrorGuestPort = api.SandboxDockerMirrorGuestPort
)

// DockerStartResult answers docker_start: the engine's version, as dockerd
// reports it.
type DockerStartResult struct {
	Version string `json:"version"`
}

// GrowWorkspaceResult answers grow_workspace: the filesystem's size before
// and after, in bytes.
type GrowWorkspaceResult struct {
	FromBytes int64 `json:"from_bytes"`
	ToBytes   int64 `json:"to_bytes"`
}

// SessionStateResult answers OpSessionState.
type SessionStateResult struct {
	EnvCount int `json:"env_count"`
}

// FsUsageResult answers OpFsUsage: the bytes used and the filesystem's
// size, both as an unprivileged writer sees them.
type FsUsageResult struct {
	UsedBytes  int64 `json:"used_bytes"`
	TotalBytes int64 `json:"total_bytes"`
}

// AwakeResult answers OpAwakeWait: whether a command holds the session awake
// now, and how many keep_awake commands run, quiet ones included.
type AwakeResult struct {
	Awake    bool `json:"awake"`
	Commands int  `json:"commands"`
}

// SyncResult answers OpSync.
type SyncResult struct {
	Synced bool `json:"synced"`
}

var commandKeyRE = regexp.MustCompile(`^[0-9a-f]{64}$`)

// forkSourceRE is a session id as forked names it.
var forkSourceRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,127}$`)

// envNameRE is an environment variable name.
var envNameRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

// Validate checks a request before the guest acts on it.
func (r Request) Validate() error {
	var err error
	switch r.Op {
	case OpExec:
		err = r.validateExec()
	case OpExecList:
	case OpEvents:
		if r.Events == nil {
			err = errors.New("events requires an event query")
		} else if prob := r.Events.Validate(); prob != nil {
			err = errors.New(prob.Detail)
		}
	case OpServiceList:
	case OpStackUp:
		_, err = r.StackPlan()
	case OpStackWait:
		err = positive("wait_ms", r.WaitMillis, api.SandboxStackMaxWaitMillis)
		if r.TimeoutMillis != 0 || r.MaxOutputBytes != 0 || r.hasStackCommand() {
			err = errors.New("stack_wait takes only wait_ms")
		}
	case OpStackRetry:
		if r.StackRetry == nil || r.hasStackCommand() {
			err = errors.New("stack_retry requires a selector and execution ceilings")
		} else if prob := r.StackRetry.Validate(); prob != nil {
			err = errors.New(prob.Detail)
		} else {
			err = firstError(positive("timeout_ms", r.TimeoutMillis, MaxTimeoutMillis), positive("max_output_bytes", r.MaxOutputBytes, MaxOutputBytes))
		}
	case OpStackStatus, OpStackDown:
		if r.TimeoutMillis != 0 || r.MaxOutputBytes != 0 || r.hasStackCommand() {
			err = errors.New("stack status and down take no arguments")
		}
	case OpServiceStart, OpServiceGet, OpServiceStop, OpServiceRestart, OpServiceDelete:
		err = r.validateService()
	case OpExecStats:
		err = validHandle(r.Handle)
	case OpExecOutput:
		err = firstError(validHandle(r.Handle), nonNegative("stdout_offset", r.StdoutOffset), nonNegative("stderr_offset", r.StderrOffset),
			bounded("max_bytes", r.MaxBytes, MaxOutputBytes), r.validateExecWait())
	case OpExecKill:
		err = firstError(validHandle(r.Handle), validSignal(r.Signal))
	case OpExecInput:
		err = firstError(validHandle(r.Handle), r.validateInput())
	case OpExecReady:
		if r.Ready == nil || r.Port != 0 || r.Path != "" || r.TimeoutMillis != 0 {
			err = errors.New("exec_ready requires its probe settings in ready")
		} else if prob := r.Ready.Validate(r.Handle); prob != nil {
			err = errors.New(prob.Detail)
		}
	case OpSessionEnv:
		err = validEnv(r.Env)
	case OpCodeRun, OpCodeRunStream:
		err = r.validateCodeRun()
	case OpCodeContext:
		err = r.validateCodeContext()
	case OpFileRead:
		err = firstError(validPath("path", r.Path), bounded("max_bytes", r.MaxBytes, MaxWriteBytes))
	case OpFileRange:
		err = firstError(validPath("path", r.Path), nonNegative("offset", r.Offset),
			positive("max_bytes", r.MaxBytes, api.SandboxFileRangeMaxBytes))
		if r.Path == "" {
			err = errors.New("path is required")
		} else if r.Tail && r.Offset != 0 {
			err = errors.New("tail cannot be combined with an offset")
		}
	case OpFileSearch:
		if r.Search == nil || r.Path != "" {
			err = errors.New("file_search requires search with its own path")
		} else if prob := r.Search.Validate(); prob != nil {
			err = errors.New(prob.Detail)
		}
	case OpFileEdit:
		if r.Edit == nil || r.Path != "" {
			err = errors.New("file_edit requires edit with its own path")
		} else if prob := r.Edit.Validate(); prob != nil {
			err = errors.New(prob.Detail)
		}
	case OpWorkspaceBaseline, OpWorkspaceDiff, OpWorkspaceRestore, OpWorkspaceApply, OpWorkspacePlan, OpWorkspaceUndo:
		err = r.validateWorkspaceTracking()
	case OpFileWrite:
		err = firstError(validPath("path", r.Path), validMode(r.Mode), bounded("max_bytes", r.MaxBytes, MaxWriteBytes))
	case OpFileList:
		err = firstError(validPath("path", r.Path), boundedInt("depth", r.Depth, MaxListDepth))
	case OpFileStat, OpFileRemove:
		err = validPath("path", r.Path)
	case OpFileMkdir:
		err = firstError(validPath("path", r.Path), validMode(r.Mode))
	case OpFileRename:
		err = firstError(validPath("path", r.Path), validPath("to", r.To))
	case OpFileWatch:
		err = r.validateWatch()
	case OpFileManifest:
		err = r.validateManifest()
	case OpChunksMissing, OpChunksGet:
		err = validPath("path", r.Path)
	case OpChunksPut:
		err = firstError(validPath("path", r.Path), positive("max_bytes", r.MaxBytes, MaxArchiveBytes))
	case OpFileApply, OpFileFetch:
		err = firstError(validPath("path", r.Path), positive("max_bytes", r.MaxBytes, MaxArchiveBytes),
			positiveInt("max_entries", r.MaxEntries, MaxArchiveEntries))
	case OpArchiveCreate:
		err = firstError(validPath("path", r.Path), positive("max_bytes", r.MaxBytes, MaxArchiveBytes))
	case OpArchiveExtract, OpArchiveInstall:
		err = firstError(validPath("path", r.Path), positive("max_bytes", r.MaxBytes, MaxArchiveBytes),
			positiveInt("max_entries", r.MaxEntries, MaxArchiveEntries))
	case OpPortConnect:
		err = ValidPreviewPort(r.Port)
	case OpTemplateStart:
		err = r.validateTemplateStart()
	case OpForked:
		if !forkSourceRE.MatchString(r.ForkedFrom) {
			err = errors.New("forked_from must be a session id")
		}
	case OpEgressTrust:
		switch {
		case !strings.HasPrefix(r.EgressCA, "-----BEGIN CERTIFICATE-----") || len(r.EgressCA) > EgressTrustMaxCABytes:
			err = errors.New("egress_ca must be one PEM certificate")
		default:
			err = validEnv(r.Env)
		}
		if err == nil {
			err = validDockerAuths(r.DockerAuths)
		}
	case OpGrowWorkspace:
		if r.DeviceBytes < 0 {
			err = errors.New("device_bytes must not be negative")
		}
	case OpDockerStart:
		err = positive("timeout_ms", r.TimeoutMillis, MaxDockerStartMillis)
	case OpPrivateStart:
		if !validPrivateDomains(r.PrivateDomains) {
			err = errors.New("private_domains must be private names")
		}
	case OpBucketsMount:
		err = ValidBucketMounts(r.BucketMounts)
	case OpSessionState, OpFsUsage:
	case OpAwakeWait:
		err = positive("wait_ms", r.WaitMillis, MaxAwakeWaitMillis)
	default:
		err = fmt.Errorf("unknown op %q", r.Op)
	}
	if err == nil {
		err = r.validateArea()
	}
	if err == nil {
		err = r.validateFilesystem()
	}
	if err == nil && r.Chunked && r.Op != OpFileFetch {
		err = errors.New("only a files fetch is chunked")
	}
	if err == nil && len(r.CodeEnv) > 0 && r.Op != OpCodeRun && r.Op != OpCodeRunStream {
		err = errors.New("only a code run takes code_env")
	}
	if err == nil && r.Passive && r.Op != OpFileWatch {
		err = errors.New("only a files watch is passive")
	}
	if err == nil && r.Dirs && r.Op != OpFileManifest {
		err = errors.New("only a files manifest lists directories")
	}
	if err == nil && len(r.Ignore) > 0 && r.Op != OpFileManifest {
		err = errors.New("only a files manifest takes ignore patterns")
	}
	if err == nil && ((r.Baseline != nil && r.Op != OpWorkspaceBaseline) || (r.Diff != nil && r.Op != OpWorkspaceDiff) ||
		(r.Restore != nil && r.Op != OpWorkspaceRestore) || (r.Apply != nil && r.Op != OpWorkspaceApply) ||
		(r.Undo != nil && r.Op != OpWorkspaceUndo) || (r.Plan != nil && r.Op != OpWorkspacePlan) ||
		(r.WorkspaceSession != "" && r.Baseline == nil && r.Diff == nil && r.Restore == nil && r.Apply == nil && r.Undo == nil && r.Plan == nil)) {
		err = errors.New("workspace tracking fields require their corresponding operation")
	}
	if err == nil && r.CommandKey != "" && (r.Op != OpExec || !r.Background || !commandKeyRE.MatchString(r.CommandKey)) {
		err = errors.New("command_key must be a session-scoped digest for background exec")
	}
	if err == nil && (r.KeepAwake || r.KeepAwakeQuietMillis != 0) && r.Op != OpExec {
		err = errors.New("keep_awake requires exec")
	}
	if err == nil && r.Limits != nil {
		if r.Op != OpExec && r.Op != OpServiceStart {
			err = errors.New("limits require exec or service_start")
		} else if prob := r.Limits.Validate(r.RunAs); prob != nil {
			err = errors.New(prob.Detail)
		}
	}
	if err == nil && (r.WaitFor != "" || (r.WaitMillis != 0 && r.Op != OpStackWait && r.Op != OpAwakeWait)) && r.Op != OpExecOutput {
		err = errors.New("wait_for and wait_ms require exec_output")
	}
	if err == nil && r.ServiceName != "" && !isNamedServiceOp(r.Op) {
		err = errors.New("service_name requires a named service operation")
	}
	if err == nil && r.Events != nil && r.Op != OpEvents {
		err = errors.New("event query requires events")
	}
	if err == nil && r.Stack != nil && r.Op != OpStackUp {
		err = errors.New("stack definition requires stack_up")
	}
	if err == nil && r.StackRetry != nil && r.Op != OpStackRetry {
		err = errors.New("stack retry selector requires stack_retry")
	}
	if err == nil && (r.RestartPolicy != nil || r.HealthCheck != nil || r.RestartOnEdit != nil) {
		if r.Op != OpServiceStart {
			err = errors.New("health_check, restart_policy and restart_on_edit require service_start")
		} else if _, _, prob := api.NormalizeSandboxServicePolicies(r.Ready, r.HealthCheck, r.RestartPolicy, r.RestartOnEdit...); prob != nil {
			err = errors.New(prob.Detail)
		}
	}
	if err == nil && r.Ready != nil && r.Op != OpExecReady && r.Op != OpServiceStart {
		err = errors.New("ready requires exec_ready or service_start")
	}
	if err == nil && r.Live && r.Op != OpExecStats {
		err = errors.New("live requires exec_stats")
	}
	if err == nil && r.Edit != nil && r.Op != OpFileEdit {
		err = errors.New("edit requires file_edit")
	}
	if err == nil && r.Search != nil && r.Op != OpFileSearch {
		err = errors.New("search requires file_search")
	}
	if err == nil && (r.Offset != 0 || r.Tail) && r.Op != OpFileRange {
		err = errors.New("offset and tail require file_range")
	}
	if err == nil && r.IncludeUnpackedBytes && r.Op != OpArchiveCreate {
		err = errors.New("only archive creation can report unpacked size")
	}
	if err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidRequest, err)
	}
	return nil
}

func (r Request) validateWorkspaceTracking() error {
	if !forkSourceRE.MatchString(r.WorkspaceSession) || r.Path != "" {
		return errors.New("workspace tracking requires a session and a nested request")
	}
	var prob *api.Problem
	switch {
	case r.Op == OpWorkspaceBaseline && r.Baseline != nil:
		prob = r.Baseline.Validate()
	case r.Op == OpWorkspaceDiff && r.Diff != nil:
		prob = r.Diff.Validate()
	case r.Op == OpWorkspaceRestore && r.Restore != nil:
		prob = r.Restore.Validate()
	case r.Op == OpWorkspaceApply && r.Apply != nil:
		prob = r.Apply.ValidateForSession(r.WorkspaceSession)
	case r.Op == OpWorkspacePlan && r.Plan != nil:
		prob = r.Plan.Validate()
	case r.Op == OpWorkspaceUndo && r.Undo != nil:
		prob = r.Undo.Validate()
	default:
		return errors.New("missing workspace tracking request")
	}
	if prob != nil {
		return errors.New(prob.Detail)
	}
	return nil
}

// AreaBrowserProfile is the browser profile's staging area.
const AreaBrowserProfile = "browser_profile"

// AreaBrowserRecording is where gregale-browser writes a session
// recording's segments for vmmd to take (ADR-20261201081510 §4).
const AreaBrowserRecording = "browser_recording"

func (r Request) validateArea() error {
	switch {
	case r.Area == "":
		return nil
	case r.Area != AreaBrowserProfile && r.Area != AreaBrowserRecording:
		return fmt.Errorf("unknown area %q", r.Area)
	case r.Op != OpArchiveCreate && r.Op != OpArchiveExtract:
		return errors.New("only archive operations take an area")
	}
	return nil
}

// validateFilesystem checks a files operation that leaves the workspace.
func (r Request) validateFilesystem() error {
	if !r.Filesystem {
		return nil
	}
	paths := []string{r.Path}
	switch r.Op {
	case OpFileRead, OpFileWrite, OpFileList, OpFileStat, OpFileRemove, OpFileMkdir:
	case OpFileRename:
		paths = append(paths, r.To)
	default:
		return errors.New("only a files operation takes filesystem")
	}
	for _, p := range paths {
		if !path.IsAbs(p) {
			return errors.New("a path outside the workspace must be absolute")
		}
	}
	if r.RunAs != "" && r.RunAs != RunAsUser && r.RunAs != RunAsRoot {
		return fmt.Errorf("run_as must be %s or %s", RunAsUser, RunAsRoot)
	}
	return nil
}

// HostOnlyFields reports whether r sets a field only vmmd may set.
func (r Request) HostOnlyFields() bool { return r.Area != "" || r.IncludeUnpackedBytes }

// Code context actions (code_context).
const (
	CodeActionCreate  = "create"
	CodeActionList    = "list"
	CodeActionRestart = "restart"
	CodeActionRemove  = "remove"
)

// codeContextRE is a code context's ID: "default" or a driver-made hex ID.
var codeContextRE = regexp.MustCompile(`^[a-z0-9]{1,32}$`)

// codeLanguageRE is a code context's language name.
var codeLanguageRE = regexp.MustCompile(`^[a-z0-9_+-]{1,32}$`)

func validCodeContext(c string, required bool) error {
	if c == "" && !required {
		return nil
	}
	if !codeContextRE.MatchString(c) {
		return errors.New("context is not a code context ID")
	}
	return nil
}

func (r Request) validateCodeRun() error {
	if len(r.Code) > MaxCodeBytes || strings.IndexByte(r.Code, 0) >= 0 || !utf8.ValidString(r.Code) {
		return fmt.Errorf("code must be at most %d bytes of UTF-8 without NUL", MaxCodeBytes)
	}
	return firstError(validCodeContext(r.Context, false), positive("timeout_ms", r.TimeoutMillis, MaxTimeoutMillis),
		positive("max_output_bytes", r.MaxOutputBytes, MaxOutputBytes), validEnv(r.CodeEnv))
}

func (r Request) validateCodeContext() error {
	switch r.Action {
	case CodeActionCreate:
		if r.Language != "" && !codeLanguageRE.MatchString(r.Language) {
			return errors.New("language is not a language name")
		}
		if len(r.Workdir) > MaxPathBytes || strings.IndexByte(r.Workdir, 0) >= 0 {
			return errors.New("workdir is too long or holds NUL")
		}
		return nil
	case CodeActionList:
		return nil
	case CodeActionRestart, CodeActionRemove:
		return validCodeContext(r.Context, true)
	}
	return fmt.Errorf("action must be one of %s, %s, %s or %s", CodeActionCreate, CodeActionList, CodeActionRestart, CodeActionRemove)
}

// validEnv checks a command's or the session's environment.
// validDockerAuths checks egress_trust's registry logins: what guest-init
// writes into a Docker config and a certs.d path must be a plain host, a
// username without a colon and a placeholder.
func validDockerAuths(auths []DockerAuth) error {
	if len(auths) > api.SandboxRegistryCredentialsMax {
		return fmt.Errorf("docker_auths takes at most %d registries", api.SandboxRegistryCredentialsMax)
	}
	for _, a := range auths {
		if !api.ValidSandboxCredentialHost(a.Registry) || strings.HasPrefix(a.Registry, "*.") {
			return fmt.Errorf("docker_auths registry %q is not a host", a.Registry)
		}
		if !api.ValidBrokeredRegistryUsername(a.Username) {
			return fmt.Errorf("docker_auths %s: the username must be 1 to %d bytes without a colon or line break", a.Registry, MaxDockerAuthUsernameBytes)
		}
		if !api.ValidSandboxCredentialPlaceholder(a.Placeholder) {
			return fmt.Errorf("docker_auths %s: not a placeholder", a.Registry)
		}
		if len(a.Hosts) == 0 || len(a.Hosts) > api.SandboxCredentialHostsMax {
			return fmt.Errorf("docker_auths %s takes 1 to %d hosts", a.Registry, api.SandboxCredentialHostsMax)
		}
		for _, h := range a.Hosts {
			if !api.ValidSandboxCredentialHost(h) || strings.HasPrefix(h, "*.") {
				return fmt.Errorf("docker_auths %s: host %q is not a host", a.Registry, h)
			}
		}
	}
	return nil
}

// MaxDockerAuthUsernameBytes bounds a registry username in docker_auths,
// as the registry credential API bounds it.
const MaxDockerAuthUsernameBytes = api.MaxRegistryUsernameLen

func validEnv(env map[string]string) error {
	if len(env) > MaxEnvEntries {
		return fmt.Errorf("env takes at most %d entries", MaxEnvEntries)
	}
	total := 0
	for k, v := range env {
		if !envNameRE.MatchString(k) || len(v) > MaxEnvValueBytes || strings.IndexByte(v, 0) >= 0 {
			return fmt.Errorf("env %q is not a valid variable", k)
		}
		total += len(k) + len(v) + 2
	}
	if total > MaxEnvBytes {
		return fmt.Errorf("env takes at most %d bytes, got %d", MaxEnvBytes, total)
	}
	return nil
}

func (r Request) validateInput() error {
	switch {
	case len(r.Input) > MaxInputBytes:
		return fmt.Errorf("input must be at most %d bytes, got %d", MaxInputBytes, len(r.Input))
	case (r.Rows == 0) != (r.Cols == 0):
		return errors.New("rows and cols go together")
	case len(r.Input) == 0 && !r.CloseInput && r.Rows == 0:
		return errors.New("exec_input needs input, close_input, or rows and cols")
	}
	return nil
}

func (r Request) validateTemplateStart() error {
	if r.StartCmd == "" && r.ReadyCmd == "" {
		return errors.New("template_start needs a start or a ready command")
	}
	for _, cmd := range []string{r.StartCmd, r.ReadyCmd} {
		if len(cmd) > MaxCommandBytes || strings.IndexByte(cmd, 0) >= 0 || !utf8.ValidString(cmd) {
			return fmt.Errorf("a template command must be at most %d bytes of UTF-8 without NUL", MaxCommandBytes)
		}
	}
	if r.ReadyCmd != "" && r.TimeoutMillis <= 0 {
		return errors.New("a ready command needs a positive timeout_ms")
	}
	return bounded("timeout_ms", r.TimeoutMillis, MaxTimeoutMillis)
}

func isNamedServiceOp(op string) bool {
	switch op {
	case OpServiceStart, OpServiceGet, OpServiceStop, OpServiceRestart, OpServiceDelete:
		return true
	}
	return false
}

func (r Request) validateService() error {
	if !api.ValidSandboxServiceName(r.ServiceName) {
		return errors.New("invalid sandbox service name")
	}
	if r.Handle != "" || r.TTY || r.Rows != 0 || r.Cols != 0 || r.RunAs != "" || r.ReseedOnFork || r.CommandKey != "" {
		return errors.New("unexpected service command options")
	}
	if r.Op == OpServiceStart {
		if !r.Background {
			return errors.New("a service must run in the background")
		}
		if r.Ready != nil {
			if prob := r.Ready.ValidateProbe(); prob != nil {
				return errors.New(prob.Detail)
			}
			if r.Ready.TimeoutMillis == 0 || r.Ready.TimeoutMillis > r.TimeoutMillis {
				return errors.New("service readiness timeout must fit within the command timeout")
			}
		}
		return r.validateExec()
	}
	if r.Background || len(r.Argv) > 0 || len(r.Env) > 0 || r.Workdir != "" {
		return errors.New("only service_start accepts a command")
	}
	if r.Op == OpServiceRestart {
		return firstError(positive("timeout_ms", r.TimeoutMillis, MaxTimeoutMillis), positive("max_output_bytes", r.MaxOutputBytes, MaxOutputBytes))
	}
	if r.TimeoutMillis != 0 || r.MaxOutputBytes != 0 {
		return errors.New("unexpected service limits")
	}
	return nil
}

func (r Request) validateExec() error {
	if len(r.Argv) == 0 || len(r.Argv) > MaxArgv || r.Argv[0] == "" {
		return fmt.Errorf("argv must have 1-%d entries and a command", MaxArgv)
	}
	total := 0
	for _, arg := range r.Argv {
		if total += len(arg); total > MaxCommandBytes || strings.IndexByte(arg, 0) >= 0 || !utf8.ValidString(arg) {
			return fmt.Errorf("argv must be at most %d bytes of UTF-8 without NUL", MaxCommandBytes)
		}
	}
	if err := validEnv(r.Env); err != nil {
		return err
	}
	if len(r.Workdir) > MaxPathBytes || strings.IndexByte(r.Workdir, 0) >= 0 {
		return errors.New("workdir is too long or holds NUL")
	}
	if r.RunAs != "" && r.RunAs != RunAsUser && r.RunAs != RunAsRoot {
		return errors.New("run_as must be user or root")
	}
	// A background command may run on a terminal (step 12): exec_input
	// drives it between output polls.
	if !r.TTY && (r.Rows != 0 || r.Cols != 0) {
		return errors.New("rows and cols need tty")
	}
	if (r.Rows == 0) != (r.Cols == 0) {
		return errors.New("rows and cols go together")
	}
	if r.ReseedOnFork && !r.Background {
		return errors.New("reseed_on_fork needs background")
	}
	maxTimeout := int64(MaxTimeoutMillis)
	if r.KeepAwake {
		if !r.Background {
			return errors.New("keep_awake needs background")
		}
		maxTimeout = MaxKeepAwakeMillis
	} else if r.KeepAwakeQuietMillis != 0 {
		return errors.New("keep_awake_quiet_ms needs keep_awake")
	}
	return firstError(positive("timeout_ms", r.TimeoutMillis, maxTimeout), positive("max_output_bytes", r.MaxOutputBytes, MaxOutputBytes),
		bounded("keep_awake_quiet_ms", r.KeepAwakeQuietMillis, MaxKeepAwakeMillis))
}

// WorkspacePath returns p relative to the workspace root, or ok false when
// p names a place outside it. "", "." and the root itself are the root.
// Absolute paths must be under root; relative ones are under it already.
func WorkspacePath(root, p string) (string, bool) {
	if p == "" {
		return ".", true
	}
	if path.IsAbs(p) {
		rest, ok := strings.CutPrefix(path.Clean(p), root)
		if !ok || (rest != "" && rest[0] != '/') {
			return "", false
		}
		p = strings.TrimPrefix(rest, "/")
		if p == "" {
			return ".", true
		}
	}
	clean := path.Clean(p)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", false
	}
	return clean, true
}

func validPath(field, p string) error {
	if len(p) > MaxPathBytes || strings.IndexByte(p, 0) >= 0 || !utf8.ValidString(p) {
		return fmt.Errorf("%s must be at most %d bytes of UTF-8 without NUL", field, MaxPathBytes)
	}
	return nil
}

func validHandle(h string) error {
	if !api.ValidSandboxCommandHandle(h) {
		return errors.New("handle is not a command handle")
	}
	return nil
}

func validSignal(s string) error {
	if s != "" && s != "TERM" && s != "KILL" && s != "INT" {
		return errors.New("signal must be TERM, KILL or INT")
	}
	return nil
}

func validMode(mode uint32) error {
	if mode&^0o7777 != 0 {
		return errors.New("mode takes permission bits only")
	}
	return nil
}

func positive(field string, v, max int64) error {
	if v < 1 || v > max {
		return fmt.Errorf("%s must be 1-%d", field, max)
	}
	return nil
}

func positiveInt(field string, v, max int) error { return positive(field, int64(v), int64(max)) }

func bounded(field string, v, max int64) error {
	if v < 0 || v > max {
		return fmt.Errorf("%s must be 0-%d", field, max)
	}
	return nil
}

func boundedInt(field string, v, max int) error { return bounded(field, int64(v), int64(max)) }

func nonNegative(field string, v int64) error {
	if v < 0 {
		return fmt.Errorf("%s must not be negative", field)
	}
	return nil
}

func firstError(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

// CodeOutput is one rich output of a run: a display or the run's value
// (IsMainResult), as MIME type to value.
type CodeOutput struct {
	Data         map[string]json.RawMessage `json:"data"`
	IsMainResult bool                       `json:"is_main_result,omitempty"`
}

// CodeError is the exception a run raised.
type CodeError struct {
	Name      string `json:"name"`
	Value     string `json:"value"`
	Traceback string `json:"traceback"`
}

// CodeRunResult answers code_run. Its stdout and stderr came as frames.
type CodeRunResult struct {
	Results         []CodeOutput `json:"results"`
	Error           *CodeError   `json:"error,omitempty"`
	ExecutionCount  *int         `json:"execution_count,omitempty"`
	TimedOut        bool         `json:"timed_out,omitempty"`
	OutputTruncated bool         `json:"output_truncated,omitempty"`
}

// CodeContext is a code context: its own kernel, language and directory.
type CodeContext struct {
	ID       string `json:"id"`
	Language string `json:"language"`
	Cwd      string `json:"cwd"`
}

// CodeContextResult answers code_context: the created context, or the
// session's contexts for list; nothing for restart and remove.
type CodeContextResult struct {
	Context  *CodeContext  `json:"context,omitempty"`
	Contexts []CodeContext `json:"contexts,omitempty"`
}

// SessionEnvResult answers session_env: the names now set, sorted.
type SessionEnvResult struct {
	Names []string `json:"names"`
}

// ExecResult ends a command run in the foreground, or names a background
// one by its Handle.
type ExecResult struct {
	api.SandboxCommandTermination
	Handle          string                   `json:"handle,omitempty"`
	ExitCode        int                      `json:"exit_code"`
	Signal          int                      `json:"signal,omitempty"`
	TimedOut        bool                     `json:"timed_out,omitempty"`
	Killed          bool                     `json:"killed,omitempty"`
	OutputTruncated bool                     `json:"output_truncated,omitempty"`
	WallTimeMillis  int64                    `json:"wall_time_ms"`
	Usage           *api.SandboxCommandUsage `json:"usage,omitempty"`
}

// Command is a background command.
type Command struct {
	api.SandboxCommandTermination
	Handle  string   `json:"handle"`
	Argv    []string `json:"argv"`
	Running bool     `json:"running"`
	// TTY: the command runs on a terminal, whose output is all stdout.
	TTY bool `json:"tty,omitempty"`
	// ExitCode is set once the command has finished, 0 included: an int
	// with omitempty dropped a successful exit, so a client waiting for
	// exit_code beside running:false never saw one.
	ExitCode      *int                     `json:"exit_code,omitempty"`
	Signal        int                      `json:"signal,omitempty"`
	StartedAtUnix int64                    `json:"started_at_unix_ms"`
	TimedOut      bool                     `json:"timed_out,omitempty"`
	KeepAwake     bool                     `json:"keep_awake,omitempty"`
	Usage         *api.SandboxCommandUsage `json:"usage,omitempty"`
}

// Exited reports the command's exit code, and whether it has finished.
func (c Command) Exited() (int, bool) {
	if c.ExitCode == nil {
		return 0, false
	}
	return *c.ExitCode, true
}

// ExecList answers exec_list.
type ExecList struct {
	Commands []Command `json:"commands"`
}

const (
	ExecWaitOutput    = "output"
	ExecWaitExit      = "exit"
	MaxExecWaitMillis = 45_000
)

func (r Request) validateExecWait() error {
	if r.WaitFor == "" && r.WaitMillis == 0 {
		return nil
	}
	if r.WaitFor != ExecWaitOutput && r.WaitFor != ExecWaitExit {
		return errors.New("wait_for must be output or exit")
	}
	if r.WaitMillis < 1 || r.WaitMillis > MaxExecWaitMillis {
		return fmt.Errorf("wait_ms must be between 1 and %d", MaxExecWaitMillis)
	}
	return nil
}

// ExecOutput is a background command's output since the requested offsets.
// Older output than the guest keeps is reported as skipped.
type ExecOutput struct {
	Command
	Stdout        []byte `json:"stdout"`
	Stderr        []byte `json:"stderr"`
	StdoutOffset  int64  `json:"stdout_offset"`
	StderrOffset  int64  `json:"stderr_offset"`
	SkippedOutput bool   `json:"skipped_output,omitempty"`
	// WaitedFor echoes the accepted wait mode, even on timeout or immediate
	// completion. Its absence lets callers recognize an older server.
	WaitedFor string `json:"waited_for,omitempty"`
}

// File types.
const (
	TypeFile    = "file"
	TypeDir     = "dir"
	TypeSymlink = "symlink"
	TypeOther   = "other"
)

// FileRange carries one page of bytes, including its continuation offset.
type FileRange = api.SandboxFileRange

// FileInfo describes one workspace entry. Path is relative to the workspace
// root.
type FileInfo struct {
	Path       string `json:"path"`
	Type       string `json:"type"`
	Size       int64  `json:"size"`
	Mode       uint32 `json:"mode"`
	ModUnixMs  int64  `json:"mtime_unix_ms"`
	LinkTarget string `json:"link_target,omitempty"`
	// Owner and Group are names, or numbers without one, of an entry a
	// Filesystem request names.
	Owner string `json:"owner,omitempty"`
	Group string `json:"group,omitempty"`
}

// FileList answers file_list.
type FileList struct {
	Entries   []FileInfo `json:"entries"`
	Truncated bool       `json:"truncated,omitempty"`
}

// TransferResult ends a file read or write: the bytes moved.
type TransferResult struct {
	Bytes     int64 `json:"bytes"`
	Truncated bool  `json:"truncated,omitempty"`
}

// ArchiveResult ends an archive's creation or extraction.
type ArchiveResult struct {
	Bytes         int64  `json:"bytes"`
	Entries       int    `json:"entries"`
	SHA256        string `json:"sha256,omitempty"`
	UnpackedBytes *int64 `json:"unpacked_bytes,omitempty"`
}

// ErrorFrame is the guest's report that an operation failed.
type ErrorFrame struct {
	Code    string `json:"code"`
	Message string `json:"message,omitempty"`
}

// GuestError is an operation the guest refused or failed.
type GuestError struct {
	Code    string
	Message string
}

func (e *GuestError) Error() string {
	if e.Message == "" {
		return "sandbox guest: " + e.Code
	}
	return "sandbox guest: " + e.Code + ": " + e.Message
}

// UnknownOp reports a guest-init from before the operation: it refuses the
// request itself, unlike a guest that is busy or failed.
func (e *GuestError) UnknownOp() bool {
	return e.Code == CodeInvalidRequest && strings.HasPrefix(e.Message, "unknown op ")
}

// ResizeFrame resizes a command's terminal.
type ResizeFrame struct {
	Rows uint16 `json:"rows"`
	Cols uint16 `json:"cols"`
}

// Conn frames one operation's connection. Writes are safe from many
// goroutines; reads are not.
type Conn struct {
	conn net.Conn
	mu   sync.Mutex
}

// NewConn wraps conn.
func NewConn(conn net.Conn) *Conn { return &Conn{conn: conn} }

// Write sends one frame.
func (c *Conn) Write(ctx context.Context, frameType uint32, body []byte) error {
	if len(body) > maxFrameBytes {
		return ErrFrameTooLarge
	}
	var hdr [frameHeaderBytes]byte
	binary.BigEndian.PutUint32(hdr[0:4], frameType)
	binary.BigEndian.PutUint32(hdr[4:8], uint32(len(body)))
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if _, err := c.conn.Write(append(hdr[:], body...)); err != nil {
		return contextError(ctx, err)
	}
	return nil
}

// WriteJSON sends v as one frame.
func (c *Conn) WriteJSON(ctx context.Context, frameType uint32, v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(body) > maxControlFrameBytes {
		return ErrFrameTooLarge
	}
	return c.Write(ctx, frameType, body)
}

// Read receives one frame.
func (c *Conn) Read(ctx context.Context) (uint32, []byte, error) {
	var hdr [frameHeaderBytes]byte
	if _, err := io.ReadFull(c.conn, hdr[:]); err != nil {
		return 0, nil, contextError(ctx, err)
	}
	frameType := binary.BigEndian.Uint32(hdr[0:4])
	n := binary.BigEndian.Uint32(hdr[4:8])
	if int64(n) > maxFrameBytes {
		return 0, nil, fmt.Errorf("%w: %d bytes", ErrFrameTooLarge, n)
	}
	body := make([]byte, int(n))
	if _, err := io.ReadFull(c.conn, body); err != nil {
		return 0, nil, contextError(ctx, err)
	}
	return frameType, body, nil
}

// Close closes the connection.
func (c *Conn) Close() error { return c.conn.Close() }

// DecodeStrict decodes one JSON value and nothing after it, refusing unknown
// fields.
func DecodeStrict(data []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("trailing data")
	}
	return nil
}

func contextError(ctx context.Context, err error) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return ctxErr
	}
	return err
}

// errorCodeRE bounds a guest-supplied error code before it reaches a host
// error.
var errorCodeRE = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

// maxErrorMessageBytes bounds a guest-supplied message.
const maxErrorMessageBytes = 512

func guestError(e ErrorFrame) *GuestError {
	code := e.Code
	if !errorCodeRE.MatchString(code) {
		code = CodeInternal
	}
	message := strings.ToValidUTF8(e.Message, "")
	if len(message) > maxErrorMessageBytes {
		message = strings.ToValidUTF8(message[:maxErrorMessageBytes], "")
	}
	return &GuestError{Code: code, Message: message}
}

// ValidPreviewPort reports whether a guest port may be exposed: a TCP port
// that is not one of guest-init's own listeners.
func ValidPreviewPort(port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("port must be 1-65535; got %d", port)
	}
	if slices.Contains(api.SandboxReservedPorts, port) {
		return fmt.Errorf("port %d is reserved for the platform", port)
	}
	return nil
}

// PortResult ends a port connection: the bytes sent each way.
type PortResult struct {
	BytesIn  int64 `json:"bytes_in"`
	BytesOut int64 `json:"bytes_out"`
}
