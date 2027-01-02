package main

// Sandbox session guests (ADR-20261027090013 §4) boot from the shared
// agent-base drive0 with a platform layer whose only workload file is
// /etc/faas/sandbox.json. Unlike an agent run, a session serves many
// operations: every command, file operation and workspace archive arrives
// over its own sandboxproto connection, after the resume hook, so nothing
// tenant-specific is in the image or a snapshot. The server runs until vmmd
// stops the VM.
//
// Commands run as the guest user (uid 1000) or as root (§10): the VM is the
// boundary. File and archive paths come from the host, so they stay inside
// the workspace whatever user asked (os.Root refuses symlink escapes).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/wsync"
)

const (
	sandboxManifestRelativePath = "etc/faas/sandbox.json"
	sandboxManifestKind         = "sandbox"
	sandboxManifestVersion      = 1
	// sandboxManifestVersionCommands carries a template's start and ready
	// commands (ADR-20261027090013 step 10); an older guest-init refuses it,
	// so only sessions that need the commands depend on this one.
	sandboxManifestVersionCommands = 2

	sandboxWorkspace = "/workspace"
	// sandboxBrowserProfileArea is the browser profile's staging area
	// (sandboxproto.AreaBrowserProfile): root-owned /run/faas holds it, so
	// the session's user can fill it but never point it elsewhere.
	sandboxBrowserProfileArea = "/run/faas/browser-profile"
	// sandboxBrowserRecordingArea is where gregale-browser writes a
	// recording's segments (sandboxproto.AreaBrowserRecording,
	// ADR-20261201081510 §4). guest-init makes it at start, because the
	// session's user cannot make a directory in /run/faas.
	sandboxBrowserRecordingArea = "/run/faas/browser-recording"
	sandboxHome                 = "/home/app"
	sandboxE2BHome              = "/home/user"
	// sandboxUID is the guest runtime user (spec §4.8), who owns the
	// workspace and what the files API writes.
	sandboxUID = 1000
	// sandboxReadyStage is the console stage vmmd waits for before it
	// captures a preset snapshot or forwards the first operation.
	sandboxReadyStage = "sandbox-ready"
	// sandboxMaxOperations bounds the operations one session runs at once.
	sandboxMaxOperations = 64
)

type sandboxManifest struct {
	Kind    string `json:"kind"`
	Version int    `json:"version"`
	// StartCmd, ReadyCmd and ReadyTimeoutMs are a template's commands
	// (version 2): the start command runs in the background at boot, and
	// the session serves once the ready command exits 0.
	StartCmd       string `json:"start_cmd,omitempty"`
	ReadyCmd       string `json:"ready_cmd,omitempty"`
	ReadyTimeoutMs int64  `json:"ready_timeout_ms,omitempty"`
}

// sandboxDockerBootRelativePath is sandbox-docker.json, staged beside
// sandbox.json when a docker session cold-boots with template commands
// (ADR-20261207161113 §1): Docker starts before them.
const sandboxDockerBootRelativePath = "etc/faas/sandbox-docker.json"

// sandboxEgressTrustBootRelativePath is sandbox-egress-trust.json, staged
// beside sandbox.json when a brokered session cold-boots with template
// commands (ADR-20261208174206 §5): the CA and placeholders are installed
// before Docker and the commands start. It holds no value.
const sandboxEgressTrustBootRelativePath = "etc/faas/sandbox-egress-trust.json"

// sandboxEgressTrustBoot is sandbox-egress-trust.json.
type sandboxEgressTrustBoot struct {
	EgressCA    string                    `json:"egress_ca"`
	Env         map[string]string         `json:"env,omitempty"`
	DockerAuths []sandboxproto.DockerAuth `json:"docker_auths,omitempty"`
}

// readSandboxEgressTrustBoot reads sandbox-egress-trust.json under root;
// ok is false when vmmd staged none.
func readSandboxEgressTrustBoot(root string) (sandboxEgressTrustBoot, bool, error) {
	var b sandboxEgressTrustBoot
	//nolint:forbidigo // the platform-staged file at a fixed guest path
	data, err := os.ReadFile(filepath.Join(root, sandboxEgressTrustBootRelativePath))
	if errors.Is(err, os.ErrNotExist) {
		return b, false, nil
	}
	if err != nil {
		return b, false, err
	}
	if err := json.Unmarshal(data, &b); err != nil {
		return b, false, fmt.Errorf("decode %s: %w", sandboxEgressTrustBootRelativePath, err)
	}
	return b, true, nil
}

// sandboxDockerBoot is sandbox-docker.json.
type sandboxDockerBoot struct {
	RegistryMirror bool `json:"registry_mirror,omitempty"`
}

// readSandboxDockerBoot reads sandbox-docker.json under root; ok is false
// when vmmd staged none. Unknown keys are ignored, so a newer vmmd can add
// them without failing this guest's boot.
func readSandboxDockerBoot(root string) (sandboxDockerBoot, bool, error) {
	var b sandboxDockerBoot
	//nolint:forbidigo // the platform-staged file at a fixed guest path
	data, err := os.ReadFile(filepath.Join(root, sandboxDockerBootRelativePath))
	if errors.Is(err, os.ErrNotExist) {
		return b, false, nil
	}
	if err != nil {
		return b, false, err
	}
	if err := json.Unmarshal(data, &b); err != nil {
		return b, false, fmt.Errorf("decode %s: %w", sandboxDockerBootRelativePath, err)
	}
	return b, true, nil
}

func validateSandboxManifest(data []byte) error {
	_, err := parseSandboxManifest(data)
	return err
}

func parseSandboxManifest(data []byte) (sandboxManifest, error) {
	var m sandboxManifest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&m); err != nil {
		return m, fmt.Errorf("decode sandbox manifest: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return m, errors.New("sandbox manifest has trailing data")
	}
	commands := m.StartCmd != "" || m.ReadyCmd != "" || m.ReadyTimeoutMs != 0
	switch {
	case m.Kind != sandboxManifestKind || m.Version != sandboxManifestVersion && m.Version != sandboxManifestVersionCommands:
		return m, fmt.Errorf("sandbox manifest must be kind %q version %d or %d", sandboxManifestKind, sandboxManifestVersion, sandboxManifestVersionCommands)
	case commands && m.Version != sandboxManifestVersionCommands:
		return m, fmt.Errorf("sandbox manifest commands need version %d", sandboxManifestVersionCommands)
	case m.ReadyTimeoutMs < 0 || m.ReadyCmd != "" && m.ReadyTimeoutMs == 0:
		return m, errors.New("sandbox manifest ready command needs a positive ready_timeout_ms")
	}
	return m, nil
}

// sandboxServer runs a session's operations.
type sandboxServer struct {
	workspace string
	home      string
	// workspaceArchiveExclude is the template's top-level runtime state
	// directory, when the image declares one.
	workspaceArchiveExclude string
	// profileArea is sandboxBrowserProfileArea and recordingArea
	// sandboxBrowserRecordingArea; tests move them.
	profileArea   string
	recordingArea string
	// owner owns the files and directories the files API and archive
	// extraction create; -1 leaves them as guest-init made them (tests that
	// do not run as root).
	owner    int
	runner   sandboxRunner
	commands *sandboxCommands
	ops      chan struct{}
	now      func() time.Time
	log      *slog.Logger
	// private is the session's private access (ADR-20261223130000).
	private privateAccess
	// templateStarted is set once a template's commands ran, at boot or by
	// template_start, so they never run twice.
	templateStarted atomic.Bool
	// watches counts the open file_watch operations.
	watches atomic.Int32
	// syncCache keeps workspace sync's file hashes between manifests
	// (ADR-20261218140941).
	syncCache *wsync.MemoryCache
	// namedVolumes are the volumes the session attached at boot.
	namedVolumes []namedVolume
	// chunkIndex finds chunks inside workspace files for chunked transfers.
	chunkIndex *wsync.ChunkIndex
	// searches bounds concurrent directory walks and their read buffers.
	searches atomic.Int32
	// readyWaits bounds active service probes, including their retry delays.
	readyWaits atomic.Int32
	// Existing mutations can run together. A conditional edit needs a
	// stable workspace from its first read through the final rename.
	workspaceWrites sync.RWMutex
	// baseline is replaced only after a complete scan under workspaceWrites.
	baseline *workspaceBaseline
	// Bounded, content-free write receipts for both batch operations.
	applyReceipts []workspaceApplyReceipt
	// Plan digests and expiry are protected by workspaceWrites.
	workspacePlans []workspacePlanRecord
	// startLog is where the start command's output goes.
	startLog string
	// env is the session's environment (session_env), in memory only.
	envMu sync.Mutex
	env   map[string]string
	// platformEnv is set by egress_trust (ADR-20261208174206 §5): the
	// credential placeholders and the CA variables, beneath env.
	platformEnv map[string]string
	// fsRoot prefixes the guest paths egress_trust writes; tests move it.
	fsRoot string
	// forkedFrom is the source session when this session is a fork
	// (forked); its commands get it as GREGALE_FORKED_FROM.
	forkedFrom string
	// code is the code interpreter's driver (step 14).
	code *codeDriver
	// docker is the session's Docker Engine, which docker_start starts
	// (ADR-20261207161113 §3).
	docker *dockerEngine
	// captureClock answers when the restored capture was taken, for a
	// fork's record of its workspace.
	captureClock func() (time.Time, bool)
	// briefer writes the coding agent's briefing (ADR-20270101160500 §3);
	// nil writes none.
	briefer *sandboxBriefer
}

func newSandboxServer(workspace, home string, owner int, runner sandboxRunner, log *slog.Logger) *sandboxServer {
	if log == nil {
		log = slog.Default()
	}
	s := &sandboxServer{workspace: workspace, home: home, profileArea: sandboxBrowserProfileArea, recordingArea: sandboxBrowserRecordingArea,
		owner: owner, runner: runner, ops: make(chan struct{}, sandboxMaxOperations),
		now: time.Now, captureClock: captureClock, log: log, startLog: sandboxStartLog,
		code: &codeDriver{path: sandboxCodeDriver, runtimeDir: sandboxCodeRuntimeDir}, docker: newDockerEngine(),
		syncCache: wsync.NewMemoryCache(sandboxSyncCacheEntries), chunkIndex: wsync.NewChunkIndex(sandboxChunkIndexEntries)}
	s.commands = newSandboxCommands(runner, sandboxproto.MaxBackgroundCommands, s.now)
	return s
}

// serve runs one operation's connection.
func (s *sandboxServer) serve(ctx context.Context, conn net.Conn) {
	select {
	case s.ops <- struct{}{}:
		defer func() { <-s.ops }()
	default:
		c := sandboxproto.NewConn(conn)
		_ = c.WriteJSON(ctx, sandboxproto.FrameError, sandboxproto.ErrorFrame{Code: sandboxproto.CodeLimit,
			Message: fmt.Sprintf("the session runs at most %d operations at once", sandboxMaxOperations)})
		_ = c.Close()
		return
	}
	if err := sandboxproto.Serve(ctx, conn, s.handle); err != nil && !errors.Is(err, context.Canceled) {
		s.log.Debug("sandbox: operation", "err", err)
	}
}

func (s *sandboxServer) handle(ctx context.Context, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	switch req.Op {
	case sandboxproto.OpExec, sandboxproto.OpServiceStart, sandboxproto.OpStackUp:
		s.briefer.before()
	}
	switch req.Op {
	case sandboxproto.OpWorkspaceApply, sandboxproto.OpWorkspaceUndo:
		return s.runWorkspaceBatch(ctx, req, call)
	case sandboxproto.OpFileEdit, sandboxproto.OpWorkspaceBaseline, sandboxproto.OpWorkspaceDiff, sandboxproto.OpWorkspaceRestore, sandboxproto.OpWorkspacePlan:
		// Never queue a conditional operation behind a long-running upload.
		if !s.workspaceWrites.TryLock() {
			return nil, sandboxError(sandboxproto.CodeFileConflict, "another workspace change is in progress")
		}
		defer s.workspaceWrites.Unlock()
		switch req.Op {
		case sandboxproto.OpFileEdit:
			return s.fileEdit(ctx, *req.Edit, call)
		case sandboxproto.OpWorkspaceRestore:
			return s.restoreWorkspaceFile(ctx, req.WorkspaceSession, *req.Restore, call)
		case sandboxproto.OpWorkspacePlan:
			return s.planWorkspace(ctx, req.WorkspaceSession, *req.Plan, call)
		default:
			return s.trackWorkspace(ctx, req, call)
		}
	case sandboxproto.OpFileWrite, sandboxproto.OpFileRemove, sandboxproto.OpFileRename, sandboxproto.OpFileMkdir,
		sandboxproto.OpArchiveExtract, sandboxproto.OpArchiveInstall, sandboxproto.OpFileApply:
		// A sync's file_apply changes the workspace like a write does, so a
		// conditional edit or workspace plan never runs across it.
		if req.Area == "" {
			s.workspaceWrites.RLock()
			defer s.workspaceWrites.RUnlock()
		}
	}
	switch req.Op {
	case sandboxproto.OpExec:
		return s.exec(ctx, req, call)
	case sandboxproto.OpExecList:
		return s.commands.list(), nil
	case sandboxproto.OpEvents:
		return s.commands.readEvents(ctx, *req.Events, call.Inbound())
	case sandboxproto.OpStackUp, sandboxproto.OpStackStatus, sandboxproto.OpStackDown, sandboxproto.OpStackWait, sandboxproto.OpStackRetry:
		return s.stack(ctx, req, call.Inbound())
	case sandboxproto.OpExecStats:
		return s.commands.stats(ctx, req)
	case sandboxproto.OpExecOutput:
		return s.commands.output(ctx, req, call)
	case sandboxproto.OpExecKill:
		return s.commands.kill(req)
	case sandboxproto.OpExecInput:
		return s.commands.input(req)
	case sandboxproto.OpExecReady:
		return s.execReady(ctx, req, call)
	case sandboxproto.OpServiceStart, sandboxproto.OpServiceList, sandboxproto.OpServiceGet,
		sandboxproto.OpServiceStop, sandboxproto.OpServiceRestart, sandboxproto.OpServiceDelete:
		return s.service(ctx, req, call)
	case sandboxproto.OpSessionEnv:
		return s.setSessionEnv(req.Env), nil
	case sandboxproto.OpForked:
		return s.forked(req.ForkedFrom), nil //nolint:contextcheck // recording the fork point outlives the request
	case sandboxproto.OpGrowWorkspace:
		return growSandboxLayer(ctx, s.log, req.DeviceBytes)
	case sandboxproto.OpEgressTrust:
		return s.egressTrust(req)
	case sandboxproto.OpPrivateStart:
		return s.privateStart(req) //nolint:contextcheck // the relay outlives the request
	case sandboxproto.OpDockerStart:
		return s.dockerStart(ctx, req)
	case sandboxproto.OpSessionState:
		return s.sessionState(), nil
	case sandboxproto.OpFsUsage:
		return sandboxFsUsage(sandboxWorkspace)
	case sandboxproto.OpAwakeWait:
		return s.commands.awakeWait(ctx, time.Duration(req.WaitMillis)*time.Millisecond, call.Inbound())
	case sandboxproto.OpSync:
		syscall.Sync()
		return sandboxproto.SyncResult{Synced: true}, nil
	case sandboxproto.OpCodeRun, sandboxproto.OpCodeRunStream:
		return s.codeRun(ctx, req, call)
	case sandboxproto.OpCodeContext:
		return s.codeContext(ctx, req)
	case sandboxproto.OpArchiveCreate:
		return s.archiveCreate(req, call)
	case sandboxproto.OpArchiveExtract:
		return s.archiveExtract(req, call)
	case sandboxproto.OpArchiveInstall:
		return s.archiveInstall(req, call)
	case sandboxproto.OpPortConnect:
		return portConnect(ctx, req, call)
	case sandboxproto.OpTemplateStart:
		return s.templateStart(ctx, req)
	case sandboxproto.OpFileWatch:
		return s.fileWatch(ctx, req, call)
	case sandboxproto.OpFileManifest:
		return s.fileManifest(ctx, req, call)
	case sandboxproto.OpFileApply:
		return s.fileApply(ctx, req, call)
	case sandboxproto.OpFileFetch:
		return s.fileFetch(req, call)
	case sandboxproto.OpChunksMissing:
		return s.chunksMissing(req, call)
	case sandboxproto.OpChunksPut:
		return s.chunksPut(req, call)
	case sandboxproto.OpChunksGet:
		return s.chunksGet(req, call)
	case sandboxproto.OpFileSearch:
		return s.fileSearch(ctx, *req.Search, call)
	}
	return s.fileOp(req, call)
}

// templateStart runs a restored template session's start and ready
// commands (ADR-20261027090013 §12): its warm snapshot was captured before
// them, so they run once, after the restore's reseed, as at a cold boot.
func (s *sandboxServer) templateStart(ctx context.Context, req sandboxproto.Request) (any, error) {
	if !s.templateStarted.CompareAndSwap(false, true) {
		return nil, sandboxError(sandboxproto.CodeExists, "the template's commands already ran")
	}
	//nolint:forbidigo // a fixed guest log path guest-init owns
	out, err := os.OpenFile(s.startLog, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, sandboxError(sandboxproto.CodeInternal, "open the start log: %v", err)
	}
	m := sandboxManifest{Kind: sandboxManifestKind, Version: sandboxManifestVersionCommands, StartCmd: req.StartCmd,
		ReadyCmd: req.ReadyCmd, ReadyTimeoutMs: req.TimeoutMillis}
	if err := runSandboxStartup(ctx, s.runner, m, s.workspace, s.home, s.commandEnv(nil), out, s.log); err != nil {
		return nil, sandboxError(sandboxproto.CodeStartFailed, "%v", err)
	}
	return struct{}{}, nil
}

// sandboxError is a refusal the host shows the caller.
func sandboxError(code, format string, args ...any) error {
	return &sandboxproto.GuestError{Code: code, Message: fmt.Sprintf(format, args...)}
}

// fileError maps a filesystem error on name to the code the host shows.
func fileError(name string, err error) error {
	var errno syscall.Errno
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return sandboxError(sandboxproto.CodeNotFound, "%s does not exist", name)
	// fs.ErrExist matches ENOTEMPTY too, so it is checked first.
	case errors.As(err, &errno) && errno == syscall.ENOTEMPTY:
		return sandboxError(sandboxproto.CodeNotEmpty, "%s is not empty", name)
	case errors.Is(err, fs.ErrExist):
		return sandboxError(sandboxproto.CodeExists, "%s already exists", name)
	case errors.As(err, &errno) && errno == syscall.ENOTDIR:
		return sandboxError(sandboxproto.CodeNotADirectory, "a parent of %s is not a directory", name)
	case errors.As(err, &errno) && errno == syscall.EISDIR:
		return sandboxError(sandboxproto.CodeIsADirectory, "%s is a directory", name)
	// os.Root does not export its escape error; a symlink that leaves the
	// workspace is the only way left to escape it, since names were
	// checked first.
	case strings.Contains(err.Error(), "path escapes from parent"):
		return sandboxError(sandboxproto.CodeOutsideWorkspace, "%s leads outside the workspace", name)
	}
	return &sandboxproto.GuestError{Code: sandboxproto.CodeInternal}
}
