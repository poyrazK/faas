package main

// `gregale sandbox session sync` (ADR-20261218140941 slice 1): push a local
// directory to a sandbox workspace directory, sending only what changed. It
// compares the local tree, the sandbox's manifest and the base both sides
// agreed on after the last sync: a path changed only locally is sent, one
// changed only in the sandbox is left (pull comes later), and one changed
// on both sides stops the sync unless --on-conflict=local.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"syscall"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/wsync"
)

const sandboxSyncUsage = "usage: gregale sandbox session sync <id> [local-directory] [--to WORKSPACE_DIRECTORY] [--on-conflict fail|local] [--dry-run]"

// sandboxSyncStateDir is where sync bases are kept; tests move it.
var sandboxSyncStateDir = func() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "gregale", "sync"), nil
}

// sandboxSyncBase is the manifest both sides agreed on after the last sync
// of one local directory to one sandbox directory.
type sandboxSyncBase struct {
	Version   int           `json:"version"`
	SandboxID string        `json:"sandbox_id"`
	Local     string        `json:"local"`
	Remote    string        `json:"remote"`
	Entries   []wsync.Entry `json:"entries"`
}

// sandboxSyncReport is the command's --json answer.
type sandboxSyncReport struct {
	SandboxID     string                    `json:"sandbox_id"`
	Local         string                    `json:"local"`
	Remote        string                    `json:"remote"`
	DryRun        bool                      `json:"dry_run,omitempty"`
	Applied       bool                      `json:"applied"`
	Written       int                       `json:"written"`
	Deleted       int                       `json:"deleted"`
	Bytes         int64                     `json:"bytes"`
	InSync        int                       `json:"in_sync"`
	Planned       []sandboxSyncPlannedOp    `json:"planned,omitempty"`
	Conflicts     []api.SandboxSyncConflict `json:"conflicts,omitempty"`
	RemoteChanges []string                  `json:"remote_changes,omitempty"`
}

type sandboxSyncPlannedOp struct {
	Op   string `json:"op"`
	Path string `json:"path"`
}

func cmdSandboxSessionSync(args []string) int {
	fs := newFlagSet("sandbox session sync", flag.ContinueOnError)
	to := fs.String("to", "/workspace", "directory inside the sandbox workspace to sync into")
	onConflict := fs.String("on-conflict", wsync.OnConflictFail, "fail (default) or local: overwrite the sandbox's version")
	dryRun := fs.Bool("dry-run", false, "print what would change without changing anything")
	flags, positional := splitArgsForFlags(args, "dry-run")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) < 1 || len(positional) > 2 ||
		(*onConflict != wsync.OnConflictFail && *onConflict != wsync.OnConflictLocal) {
		PrintUsage(os.Stderr, sandboxSyncUsage, "sandbox-sessions")
		return 1
	}
	rel, inside := sandboxproto.WorkspacePath("/workspace", *to)
	if !inside {
		return printErr("Invalid sync destination", errors.New("choose a directory inside /workspace"))
	}
	localDir := "."
	if len(positional) == 2 {
		localDir = positional[1]
	}
	localDir, err := filepath.Abs(localDir)
	if err != nil {
		return printErr("Invalid local directory", err)
	}
	client, err := authedClientWithDeployTimeout(api.SandboxDataTimeout)
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runSandboxSync(ctx, client, positional[0], localDir, rel, *onConflict, *dryRun)
}

func runSandboxSync(ctx context.Context, client *Client, id, localDir, rel, onConflict string, dryRun bool) int {
	root, err := os.OpenRoot(localDir)
	if err != nil {
		return printErr("Could not open the local directory", err)
	}
	defer func() { _ = root.Close() }()
	lines, err := wsync.RootIgnore(root, ".")
	if err != nil {
		return printErr("Could not read the ignore files", err)
	}
	matcher, err := wsync.NewMatcher(lines)
	if err != nil {
		return printErr("Invalid ignore pattern", err)
	}
	scanned, err := wsync.Scan(ctx, root, ".", wsync.ScanOptions{Matcher: matcher, ReadIgnoreFiles: true,
		Limits: wsync.ScanLimits{MaxEntries: api.SandboxArchiveEntriesMax, MaxBytes: sandboxTransferMaxBytes()}})
	if err != nil {
		return printErr("Could not read the local directory", err)
	}
	session, err := client.GetSandbox(ctx, id)
	if err == nil {
		session, err = sandboxReadyForCommands(ctx, client, session)
	}
	if err != nil {
		return printErr("Could not reach the sandbox session", err)
	}
	var remoteEntries []wsync.Entry
	_, err = client.ManifestSandboxFiles(ctx, session.ID, session.Token,
		api.SandboxManifestRequest{Path: rel, Ignore: matcher.Patterns()}, func(l api.SandboxManifestLine) error {
			remoteEntries = append(remoteEntries, wsync.Entry{Path: l.Path, Type: l.Type, Mode: l.Mode, Size: l.Size, Hash: l.Hash})
			return nil
		})
	if apiErrorCode(err) == api.CodeSandboxEntryNotFound {
		err = nil // a new directory: the sandbox holds nothing there yet
	}
	if err != nil {
		return printErr("Could not read the sandbox directory", err)
	}
	statePath, base := loadSandboxSyncBase(session.ID, localDir, rel)
	local, remote := wsync.NewIndex(scanned.Entries), wsync.NewIndex(remoteEntries)
	plan := wsync.PlanPush(base, local, remote, onConflict)
	report := sandboxSyncReport{SandboxID: session.ID, Local: localDir, Remote: "/workspace/" + rel, DryRun: dryRun,
		InSync: plan.InSync, RemoteChanges: plan.RemoteChanges}
	if rel == "." {
		report.Remote = "/workspace"
	}
	for _, c := range plan.Conflicts {
		report.Conflicts = append(report.Conflicts, api.SandboxSyncConflict(c))
	}
	for _, op := range plan.Ops {
		report.Planned = append(report.Planned, sandboxSyncPlannedOp{Op: op.Kind, Path: op.Path})
	}
	if len(plan.Conflicts) > 0 {
		return printSandboxSyncConflicts(report)
	}
	if dryRun {
		return printSandboxSyncReport(report)
	}
	if len(plan.Ops) > 0 {
		res, err := sendSandboxSync(ctx, client, session, rel, root, plan.Ops, onConflict == wsync.OnConflictLocal)
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Problem.Code == api.CodeSandboxSyncConflict {
			report.Conflicts = apiErr.Problem.SyncConflicts
			return printSandboxSyncConflicts(report)
		}
		if err != nil {
			return printErr("Could not sync the directory", err)
		}
		report.Applied, report.Written, report.Deleted, report.Bytes = res.Applied, res.Written, res.Deleted, res.Bytes
	} else {
		report.Applied = true
	}
	if err := saveSandboxSyncBase(statePath, sandboxSyncBase{Version: 1, SandboxID: session.ID, Local: localDir, Remote: rel,
		Entries: sortedEntries(plan.NextBase(base, local, remote))}); err != nil {
		_, _ = fmt.Fprintf(osStderr, "The sync finished, but its record could not be saved (%v); the next sync compares the trees afresh.\n", err)
	}
	return printSandboxSyncReport(report)
}

// sendSandboxSync streams the ops to the sandbox while they are read.
func sendSandboxSync(ctx context.Context, client *Client, session api.Sandbox, rel string, root *os.Root, ops []wsync.Op, force bool) (api.SandboxSyncResult, error) {
	pr, pw := io.Pipe()
	go func() {
		_ = pw.CloseWithError(wsync.WriteStream(&sandboxArchiveWriter{ctx: ctx, w: pw, left: sandboxproto.MaxArchiveBytes}, root, ops, force))
	}()
	res, err := client.SyncSandboxFiles(ctx, session.ID, session.Token, rel, pr)
	_ = pr.CloseWithError(errors.New("sync ended"))
	return res, err
}

func apiErrorCode(err error) string {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.Problem.Code
	}
	return ""
}

func sortedEntries(idx wsync.Index) []wsync.Entry {
	out := make([]wsync.Entry, 0, len(idx))
	for _, e := range idx {
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// sandboxSyncStatePath names the base file of one local and sandbox
// directory pair.
func sandboxSyncStatePath(sandboxID, localDir, rel string) (string, error) {
	dir, err := sandboxSyncStateDir()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(sandboxID + "\x00" + localDir + "\x00" + rel))
	return filepath.Join(dir, hex.EncodeToString(sum[:16])+".json"), nil
}

// loadSandboxSyncBase reads the pair's base; none, or one that does not
// match, is an empty base: every path both sides hold alike is in sync, and
// a path they hold differently is a conflict.
func loadSandboxSyncBase(sandboxID, localDir, rel string) (string, wsync.Index) {
	path, err := sandboxSyncStatePath(sandboxID, localDir, rel)
	if err != nil {
		return "", wsync.Index{}
	}
	//nolint:forbidigo // the CLI's own state file under the user cache directory
	data, err := os.ReadFile(path)
	if err != nil {
		return path, wsync.Index{}
	}
	var base sandboxSyncBase
	if json.Unmarshal(data, &base) != nil || base.Version != 1 || base.SandboxID != sandboxID || base.Local != localDir || base.Remote != rel {
		return path, wsync.Index{}
	}
	return path, wsync.NewIndex(base.Entries)
}

func saveSandboxSyncBase(path string, base sandboxSyncBase) error {
	if path == "" {
		return errors.New("no user cache directory")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(base)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".sync-*")
	if err != nil {
		return err
	}
	_, werr := tmp.Write(data)
	if err := errors.Join(werr, tmp.Close()); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func printSandboxSyncConflicts(report sandboxSyncReport) int {
	report.Applied = false
	if jsonOutput {
		p := api.NewProblem(409, api.CodeSandboxSyncConflict, "Sync conflict",
			"both sides changed these paths since they last agreed; nothing was changed")
		p.SyncConflicts = report.Conflicts
		_ = writeJSONProblemTo(osStderr, *p)
		return 1
	}
	_, _ = fmt.Fprintf(osStderr, "Sync conflict: %d path(s) changed both here and in the sandbox since the last sync. Nothing was changed.\n", len(report.Conflicts))
	for _, c := range report.Conflicts {
		_, _ = fmt.Fprintf(osStderr, "  %s (%s)\n", c.Path, sandboxSyncConflictKind(c))
	}
	_, _ = fmt.Fprintln(osStderr, "Resolve them, or run again with --on-conflict=local to keep your local versions.")
	return 1
}

func sandboxSyncConflictKind(c api.SandboxSyncConflict) string {
	switch {
	case c.Local == wsync.Absent:
		return "deleted here, changed in the sandbox"
	case c.Remote == wsync.Absent:
		return "changed here, deleted in the sandbox"
	case c.Base == wsync.Absent:
		return "added on both sides"
	}
	return "changed on both sides"
}

func printSandboxSyncReport(report sandboxSyncReport) int {
	if jsonOutput {
		return jsonOut(writeJSON(report))
	}
	switch {
	case report.DryRun:
		_, _ = fmt.Fprintf(osStdout, "Would sync %s → %s: %d change(s).\n", report.Local, report.Remote, len(report.Planned))
		for _, op := range report.Planned {
			_, _ = fmt.Fprintf(osStdout, "  %-6s %s\n", op.Op, op.Path)
		}
	case len(report.Planned) == 0:
		_, _ = fmt.Fprintf(osStdout, "Already in sync: %s → %s (%d files).\n", report.Local, report.Remote, report.InSync)
	default:
		_, _ = fmt.Fprintf(osStdout, "Synced %s → %s: %d written, %d deleted, %s sent.\n", report.Local, report.Remote,
			report.Written, report.Deleted, sandboxSessionBytes(report.Bytes))
	}
	if n := len(report.RemoteChanges); n > 0 {
		_, _ = fmt.Fprintf(osStdout, "%d path(s) changed only in the sandbox were left as they are.\n", n)
	}
	return 0
}
