package main

// `gregale sandbox session sync` (ADR-20261218140941 slices 1–3): keep a
// local directory and a sandbox workspace directory in step, sending only
// what changed. It compares the local tree, the sandbox's manifest and the
// base both sides agreed on after the last sync: a path changed on one side
// goes to the other (both ways by default; --direction push or pull is one
// way), and one changed on both sides is merged when it is text and the
// edits are apart (commands_sandbox_sync_merge.go), or follows --on-conflict
// (fail by default: nothing changes). Pulls run first and write locally the way the
// sandbox writes a push: staged, checked against the versions planned on,
// one rename per file. Large files travel as chunks, and only the chunks
// the other side lacks (commands_sandbox_sync_chunks.go).

import (
	"bytes"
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
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/wsync"
)

const sandboxSyncUsage = "usage: gregale sandbox session sync <id> [local-directory] [--to WORKSPACE_DIRECTORY] [--direction both|push|pull] [--on-conflict fail|local|remote|keep-both] [--merge=false] [--show-conflicts] [--resolved VERSION=PATH]... [--allow-deletes] [--dry-run] [--diff] [--only [VERSION=]PATH]... [--watch] [--git=false] [--commits] [[--timeout DURATION] -- <program> [args...]]"

// sandboxSyncStateDir is where sync bases are kept; tests move it.
var sandboxSyncStateDir = func() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "gregale", "sync"), nil
}

// sandboxSyncContext is the sync's base context; tests end a --watch with it.
var sandboxSyncContext = context.Background

// sandboxSyncBase is the manifest both sides agreed on after the last sync
// of one local directory to one sandbox directory.
type sandboxSyncBase struct {
	Version   int           `json:"version"`
	SandboxID string        `json:"sandbox_id"`
	Local     string        `json:"local"`
	Remote    string        `json:"remote"`
	Entries   []wsync.Entry `json:"entries"`
	// Dirs are the empty directories both sides had.
	Dirs []string `json:"dirs,omitempty"`
	// GitHead is the commit the sandbox repository's HEAD was left at by
	// the git fast path, empty when the sandbox holds no repository of ours.
	GitHead string `json:"git_head,omitempty"`
	// LocalID is the local directory's wsync.DirID, to know it again after it
	// was moved.
	LocalID string `json:"local_id,omitempty"`
	// Tracked are the files that synced although an ignore rule names them,
	// because Git tracks them.
	Tracked []string `json:"tracked,omitempty"`
	// SyncedAt is when the record was saved, in Unix milliseconds: a session
	// forked later holds what the record says.
	SyncedAt int64 `json:"synced_at_ms,omitempty"`
	// Sending is what was pushed since the last sync known to have ended well.
	Sending *wsync.Sending `json:"sending,omitempty"`
	// BasesFrom names the record whose kept contents (wsync.Bases) this one's
	// entries still need: the session's source, or the directory before it was
	// moved. A sync that ended well has kept its own.
	BasesFrom string `json:"bases_from,omitempty"`
}

// sandboxSyncSide counts one side's changes.
type sandboxSyncSide struct {
	Written int                    `json:"written"`
	Deleted int                    `json:"deleted"`
	Bytes   int64                  `json:"bytes"`
	Chunks  *sandboxSyncChunkStats `json:"chunks,omitempty"`
}

// sandboxSyncReport is the command's --json answer.
type sandboxSyncReport struct {
	SandboxID string          `json:"sandbox_id"`
	Local     string          `json:"local"`
	Remote    string          `json:"remote"`
	Direction string          `json:"direction"`
	DryRun    bool            `json:"dry_run,omitempty"`
	Applied   bool            `json:"applied"`
	Pushed    sandboxSyncSide `json:"pushed"`
	Pulled    sandboxSyncSide `json:"pulled"`
	// KeptAs names the local files the pull replaced or deleted, for
	// undo.
	KeptAs   string                 `json:"kept_as,omitempty"`
	InSync   int                    `json:"in_sync"`
	Planned  []sandboxSyncPlannedOp `json:"planned,omitempty"`
	KeptBoth []string               `json:"kept_both,omitempty"`
	// InheritedFrom is the session whose record this first sync of a fork
	// compared with.
	InheritedFrom string `json:"inherited_from,omitempty"`
	// Merged are files both sides edited, whose edits were joined.
	Merged     []string                  `json:"merged,omitempty"`
	Conflicts  []api.SandboxSyncConflict `json:"conflicts,omitempty"`
	LeftLocal  []string                  `json:"left_local,omitempty"`
	LeftRemote []string                  `json:"left_remote,omitempty"`
	// LeftOut are the paths --only did not pick that differ.
	LeftOut []string        `json:"left_out,omitempty"`
	Git     *sandboxSyncGit `json:"git,omitempty"`
	// Commits says how the sandbox's commits came here (--commits).
	Commits *sandboxHandoffCommits `json:"commits,omitempty"`
	// HeldDeletes are the sides whose deletes are over the bulk-delete
	// limit: nothing was deleted there.
	HeldDeletes []wsync.BulkDelete `json:"held_deletes,omitempty"`
	// Totals counts every entry of a list the JSON report cut to
	// sandboxSyncMaxListed, keyed by the list's JSON name.
	Totals map[string]int `json:"totals,omitempty"`
	// Skipped are local paths the rules keep but a sync cannot carry.
	Skipped []wsync.Skipped `json:"skipped,omitempty"`
	// scanned is the local tree the sync planned on, for --watch.
	scanned wsync.Index
}

// sandboxSyncMaxListed bounds each path list of a --json report, so a large
// sync still answers in a size its readers take (the MCP tool reads at most
// 1 MiB); Totals then counts the whole list.
const sandboxSyncMaxListed = 500

// capSandboxSyncLists cuts the report's path lists for JSON output.
func capSandboxSyncLists(r *sandboxSyncReport) {
	total := func(name string, n int) {
		if r.Totals == nil {
			r.Totals = map[string]int{}
		}
		r.Totals[name] = n
	}
	if n := len(r.Planned); n > sandboxSyncMaxListed {
		r.Planned = r.Planned[:sandboxSyncMaxListed]
		total("planned", n)
	}
	if n := len(r.Conflicts); n > sandboxSyncMaxListed {
		r.Conflicts = r.Conflicts[:sandboxSyncMaxListed]
		total("conflicts", n)
	}
	for i := range r.HeldDeletes {
		h := &r.HeldDeletes[i]
		if n := len(h.Paths); n > sandboxSyncMaxListed {
			h.Paths = h.Paths[:sandboxSyncMaxListed]
			total("held_deletes_"+h.Side, n)
		}
	}
	if n := len(r.Skipped); n > sandboxSyncMaxListed {
		r.Skipped = r.Skipped[:sandboxSyncMaxListed]
		total("skipped", n)
	}
	for name, list := range map[string]*[]string{"kept_both": &r.KeptBoth, "merged": &r.Merged, "left_local": &r.LeftLocal, "left_remote": &r.LeftRemote, "left_out": &r.LeftOut} {
		if n := len(*list); n > sandboxSyncMaxListed {
			*list = (*list)[:sandboxSyncMaxListed]
			total(name, n)
		}
	}
}

type sandboxSyncPlannedOp struct {
	Side string `json:"side"` // push or pull
	Op   string `json:"op"`
	Path string `json:"path"`
	// Version is the sandbox's version of a pulled file, for --only.
	Version string `json:"version,omitempty"`
}

var errSandboxSyncCommits = errors.New("--commits needs a whole sync that brings changes here: leave out --git=false, --direction push, --dry-run, --diff, --show-conflicts and --only")

// errSandboxChangedWhileSyncing stops a pull that met a newer file than it
// planned on.
var errSandboxChangedWhileSyncing = errors.New("the sandbox changed while syncing; run the sync again")

func cmdSandboxSessionSync(args []string) int {
	var command []string
	if end := slices.Index(args, "--"); end >= 0 {
		if command = args[end+1:]; len(command) == 0 {
			PrintUsage(os.Stderr, sandboxSyncUsage, "sandbox-sessions")
			return 1
		}
		args = args[:end]
	}
	fs := newFlagSet("sandbox session sync", flag.ContinueOnError)
	to := fs.String("to", "/workspace", "directory inside the sandbox workspace to sync with")
	direction := fs.String("direction", wsync.DirectionBoth, "both (default), push or pull")
	onConflict := fs.String("on-conflict", wsync.OnConflictFail, "fail (default), local, remote or keep-both")
	dryRun := fs.Bool("dry-run", false, "print what would change without changing anything")
	allowDeletes := fs.Bool("allow-deletes", false, "delete any number of files; without it a sync that would lose many stops")
	watch := fs.Bool("watch", false, "keep syncing as either side changes, until interrupted")
	gitFast := fs.Bool("git", true, "let the sandbox fetch a repository's history from origin instead of sending the whole tree")
	commits := fs.Bool("commits", false, "bring commits made in the sandbox to a branch here, and send the last commit when the sandbox cannot fetch origin")
	merge := fs.Bool("merge", true, "merge a text file edited on both sides when the edits are on different lines")
	show := fs.Bool("show-conflicts", false, "print the text of each conflict without changing anything")
	diff := fs.Bool("diff", false, "print what the sandbox would change here, as a diff, without changing anything")
	var onlyPaths multiFlag
	fs.Var(&onlyPaths, "only", "sync only this file or directory (repeatable); VERSION=PATH stops if the sandbox changed it since")
	timeout := fs.Duration("timeout", 0, "with a program: stop it after this long (default: the plan's longest)")
	var resolved multiFlag
	fs.Var(&resolved, "resolved", "the local file at PATH takes this sandbox version into account: VERSION=PATH from --show-conflicts (repeatable)")
	flags, positional := splitArgsForFlags(args, "allow-deletes", "dry-run", "watch", "git", "commits", "merge", "show-conflicts", "diff")
	if err := fs.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fs) || len(positional) < 1 || len(positional) > 2 {
		PrintUsage(os.Stderr, sandboxSyncUsage, "sandbox-sessions")
		return 1
	}
	if err := wsync.ValidPolicy(*direction, *onConflict); err != nil {
		return printErr("Invalid sync options", err)
	}
	if (*show || len(resolved) > 0) && (*watch || *onConflict != wsync.OnConflictFail || *direction == wsync.DirectionPull) {
		return printErr("Invalid sync options", errSandboxSyncResolve)
	}
	if err := checkSandboxSyncRun(command, *timeout, *direction, *watch || *dryRun || *show || *diff || len(onlyPaths) > 0); err != nil {
		return printErr("Invalid sync options", err)
	}
	if (*diff || len(onlyPaths) > 0) && (*watch || *show) || *diff && *dryRun {
		return printErr("Invalid sync options", errSandboxSyncReview)
	}
	if *commits && (!*gitFast || *direction == wsync.DirectionPush || *dryRun || *show || *diff || len(onlyPaths) > 0) {
		return printErr("Invalid sync options", errSandboxSyncCommits)
	}
	only, err := parseSandboxSyncOnly(onlyPaths)
	if err != nil {
		return printErr("Invalid sync options", err)
	}
	resolutions, err := parseSandboxSyncResolved(resolved)
	if err != nil {
		return printErr("Invalid sync options", err)
	}
	rel, inside := sandboxproto.WorkspacePath("/workspace", *to)
	if !inside {
		return printErr("Invalid sync destination", errors.New("choose a directory inside /workspace"))
	}
	localDir := "."
	if len(positional) == 2 {
		localDir = positional[1]
	}
	localDir, err = filepath.Abs(localDir)
	if err != nil {
		return printErr("Invalid local directory", err)
	}
	if *commits {
		if err := checkSandboxSyncCommits(localDir); err != nil {
			return printErr("Invalid sync options", err)
		}
	}
	client, err := authedClientWithDeployTimeout(api.SandboxDataTimeout)
	if err != nil {
		return printErr("Not logged in", err)
	}
	ctx, stop := signal.NotifyContext(sandboxSyncContext(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	opts := sandboxSyncOptions{ID: positional[0], Local: localDir, Rel: rel, Direction: *direction, OnConflict: *onConflict, DryRun: *dryRun || *show || *diff, Git: *gitFast, GitSnapshot: *commits, Commits: *commits, AllowDeletes: *allowDeletes, Merge: *merge,
		ShowConflicts: *show, Resolved: resolutions, Diff: *diff, Only: only}
	if len(command) > 0 {
		return runInSyncedSandbox(ctx, client, opts, command, *timeout)
	}
	if *watch {
		if *dryRun {
			return printErr("Invalid sync options", errors.New("--watch and --dry-run cannot be combined"))
		}
		return watchSandboxSync(ctx, client, opts)
	}
	return runSandboxSync(ctx, client, opts)
}

// sandboxSyncOptions are one sync's inputs.
type sandboxSyncOptions struct {
	ID, Local, Rel        string
	Direction, OnConflict string
	DryRun                bool
	// AllowDeletes makes deletes over the bulk-delete limit. Without it they
	// stop the sync, or, with HoldDeletes (--watch), wait while the rest
	// syncs.
	AllowDeletes, HoldDeletes bool
	// Resume resumes a paused session instead of refusing it (--watch).
	Resume bool
	// Hashes are the local hashes --watch keeps between its syncs; without
	// them a sync opens and saves the directory's own.
	Hashes *wsync.FileCache
	// Told, when set, is what the last sync said it skipped: --watch says it
	// again only when it changes.
	Told *string
	// Git allows the git fast path (--git, on by default). GitSnapshot sends
	// the local HEAD where the sandbox cannot fetch origin (handoff,
	// --commits). Commits brings the sandbox's commits to a branch here
	// after the files (--commits).
	Git, GitSnapshot, Commits bool
	// Merge joins edits of one text file made on both sides (--merge, on by
	// default), in a two-way sync that is not told which side wins.
	Merge bool
	// ShowConflicts prints the text of the conflicts and stops. Resolved are
	// the sandbox versions, by path, that the local files take into account.
	ShowConflicts bool
	Resolved      map[string]string
	// Diff prints what would change here and stops. Only picks the paths
	// the sync may change; nil picks all.
	Diff bool
	Only wsync.Selection
	// Brief reports a sync in one line on stderr, and one that changed
	// nothing not at all (sandbox dev, whose stdout is the command's).
	Brief bool
	// Report, when set, receives the sync's report. Quiet leaves a
	// finished sync's report to whoever set it, and QuietConflicts the
	// conflicts of one that stopped.
	Report                *sandboxSyncReport
	Quiet, QuietConflicts bool
	// Volume, when set, syncs into a named volume the session writes: Rel is
	// then an absolute path, no ignore file counts and no record is kept.
	Volume *sandboxVolumeSync
}

func runSandboxSync(ctx context.Context, client *Client, o sandboxSyncOptions) int {
	id, localDir, rel, direction, onConflict, dryRun := o.ID, o.Local, o.Rel, o.Direction, o.OnConflict, o.DryRun
	root, err := os.OpenRoot(localDir)
	if err != nil {
		return printErr("Could not open the local directory", err)
	}
	defer func() { _ = root.Close() }()
	var matcher *wsync.Matcher
	if o.Volume != nil {
		matcher, err = wsync.NewMatcher(nil)
	} else {
		matcher, err = wsync.LocalMatcher(ctx, localDir)
	}
	if err != nil {
		return printErr("Could not read the ignore files", err)
	}
	hashes := o.Hashes
	if hashes == nil {
		hashes = openSandboxSyncHashes(localDir)
	}
	// The session is read while the local tree is, which on a large tree or a
	// slow connection saves the shorter of the two.
	type sessionRead struct {
		session api.Sandbox
		err     error
	}
	reading := make(chan sessionRead, 1)
	go func() {
		s, err := client.GetSandbox(ctx, id)
		reading <- sessionRead{s, err}
	}()
	statePath, kept := loadSandboxSyncBase(id, localDir, rel)
	var scanned wsync.ScanResult
	var tracked []string
	var scanNote string
	if o.Volume != nil {
		scanned, err = scanSandboxVolumeFolder(ctx, root, matcher, hashes, o.Volume.MaxBytes)
	} else {
		scanned, tracked, scanNote, err = scanSandboxSyncLocal(ctx, root, localDir, matcher, hashes, kept)
	}
	if err != nil {
		return printErr("Could not read the local directory", err)
	}
	if o.Hashes == nil {
		saveSandboxSyncHashes(localDir, hashes)
	}
	// The scan's matcher holds the nested .gitignore patterns too: the
	// sandbox skips the same paths, and its manifest is checked against them.
	matcher = scanned.Matcher
	read := <-reading
	session, err := read.session, read.err
	if err == nil && o.Resume {
		session, err = resumeSandboxForSync(ctx, client, session)
	}
	if err == nil {
		session, err = sandboxReadyForCommands(ctx, client, session)
	}
	if err != nil {
		return printErr("Could not reach the sandbox session", err)
	}
	listed, err := readSandboxManifest(ctx, client, session, rel, matcher, scanned.Dirs)
	if err != nil {
		return printErr("Could not read the sandbox directory", err)
	}
	if session.ID != id {
		statePath, kept = loadSandboxSyncBase(session.ID, localDir, rel)
	}
	localID, sureID := wsync.DirID(root)
	inherited, movedFrom, basesFrom := "", "", kept.BasesFrom
	if kept.SandboxID == "" && len(listed.entries) > 0 && o.Volume == nil {
		kept, movedFrom = movedSandboxSyncBase(session.ID, localDir, localID, sureID, rel, scanned.Entries)
		basesFrom = wsync.RecordName(movedFrom)
	}
	if kept.SandboxID == "" && len(listed.entries) > 0 && o.Volume == nil {
		kept, inherited = inheritSandboxSyncBase(ctx, client, session, localDir, rel, listed)
		if inherited != "" {
			if from, err := sandboxSyncStatePath(inherited, localDir, rel); err == nil {
				basesFrom = wsync.RecordName(from)
			}
		}
	}
	firstSync := kept.SandboxID == ""
	saveBase := func(base sandboxSyncBase) error {
		base.Version, base.SandboxID, base.Local, base.LocalID, base.Remote, base.Tracked = 1, session.ID, localDir, localID, rel, tracked
		if err := saveSandboxSyncBase(statePath, base); err != nil {
			return err
		}
		if movedFrom != "" {
			// Left there, a directory moved back would start from it again.
			_ = os.Remove(movedFrom)
		}
		return nil
	}
	if firstSync && scanNote != "" {
		_, _ = fmt.Fprintf(osStderr, "%s.\n", scanNote)
	}
	base, baseDirs, gitHead := wsync.NewIndex(kept.Entries), kept.Dirs, kept.GitHead
	var repo localGitRepo
	isRepo := false
	if o.Git && !dryRun && o.Only == nil {
		repo, isRepo = openLocalGitRepo(localDir)
	}
	var gitReport *sandboxSyncGit
	if o.Git && !dryRun && o.Only == nil && !isRepo && firstSync {
		if top := sandboxSyncRepoTop(localDir); top != "" {
			gitReport = &sandboxSyncGit{Note: "the sandbox has the files but no history, because this folder is only a part of the repository " + top}
			if o.Brief {
				_, _ = fmt.Fprintf(osStderr, "Git: %s.\n", gitReport.Note)
			}
		}
	}
	if isRepo && len(base) == 0 && len(listed.entries) == 0 && direction != wsync.DirectionPull {
		commit, note, ran := sandboxGitFastPath(ctx, client, session, rel, repo)
		sent := ""
		if commit == "" && o.GitSnapshot {
			var why string
			var sentAny bool
			sent, why, sentAny = sendSandboxGitSnapshot(ctx, client, session, rel, repo, matcher)
			commit, ran = sent, ran || sentAny
			if note = why; why != "" {
				note += "; commits made in the sandbox will not come back, only files"
			}
		}
		if commit == "" && ran {
			// The fetch started and stopped (a timeout, a dropped connection):
			// plan on what the directory holds now, not on the empty one read
			// before it ran.
			listed, err = readSandboxManifest(ctx, client, session, rel, matcher, scanned.Dirs)
			if err != nil {
				return printErr("Could not read the sandbox directory", err)
			}
		}
		switch {
		case commit != "":
			// The sandbox now holds origin's commit: that is the base both
			// sides agree on, so only what differs from it is sent.
			listed, err = readSandboxManifest(ctx, client, session, rel, matcher, scanned.Dirs)
			if err != nil {
				return printErr("Could not read the sandbox directory", err)
			}
			base, gitHead = wsync.NewIndex(listed.entries), commit
			gitReport = &sandboxSyncGit{Fetched: commit, Head: commit}
			if sent != "" {
				gitReport.Fetched, gitReport.Sent = "", sent
			}
			// Keep that base now: a sync that stops after this point would
			// otherwise leave a sandbox full of origin's files and no base,
			// and the next one would report every local edit as a conflict.
			if err := saveBase(sandboxSyncBase{Entries: listed.entries, GitHead: commit}); err != nil {
				_, _ = fmt.Fprintf(osStderr, "The sandbox has the repository, but the sync's record could not be saved (%v).\n", err)
			}
		case note != "":
			if o.GitSnapshot {
				_, _ = fmt.Fprintf(osStderr, "Sending the files without Git: %s.\n", note)
			} else {
				_, _ = fmt.Fprintf(osStderr, "Git fast path skipped: %s.\n", note)
			}
			gitReport = &sandboxSyncGit{Note: note}
		}
	}
	local, remote := wsync.NewIndex(scanned.Entries), wsync.NewIndex(listed.entries)
	baseDirs = kept.Sending.Landed(base, baseDirs, remote, listed.dirs)
	if o.Volume != nil && o.Volume.Delete {
		// What the volume has counts as agreed on, so a file the folder
		// lacks is one it deleted.
		base, baseDirs = remote, listed.dirs.List()
	}
	base = resolveSandboxSyncConflicts(o, base, local, remote)
	unreadable := scanned.Unreadable()
	heldFiles := unreadable.Hold(base, local, remote)
	err = unreadable.Reviewed(o.Only)
	if err == nil {
		err = checkSandboxSyncReviewed(o.Only, remote)
	}
	if err != nil {
		return printErr("Could not sync the directory", err)
	}
	local, remote, leftOut := o.Only.Narrow(base, local, remote)
	agreed, before := base, local // as they are until the merges are written
	bases := wsync.OpenBases(statePath)
	bases.InheritRecord(statePath, basesFrom)
	merged, err := planSandboxSyncMerges(ctx, client, session, root, bases, o, base, local, remote)
	if err != nil {
		return printErr("Could not merge the edits of both sides", err)
	}
	base, local = merged.rebase(base, local, remote)
	plan := wsync.PlanSync(base, local, remote, direction, onConflict)
	held := heldSandboxSyncDeletes(plan, base, o, gitReport)
	if o.HoldDeletes {
		plan = plan.HoldDeletes(held)
	}
	report := sandboxSyncReport{HeldDeletes: held, SandboxID: session.ID, Local: localDir, Remote: "/workspace/" + rel, Direction: direction,
		DryRun: dryRun, InSync: plan.InSync - leftOut.Agreed - heldFiles, LeftOut: leftOut.Paths, KeptBoth: plan.KeepBoth, LeftLocal: plan.LeftLocal, LeftRemote: plan.LeftRemote, Merged: merged.paths(), InheritedFrom: inherited, Skipped: scanned.Skipped, scanned: scanned.Tree()}
	if rel == "." {
		report.Remote = "/workspace"
	} else if o.Volume != nil {
		report.Remote = rel
	}
	if o.Report != nil {
		defer func() { *o.Report = report }()
	}
	o.saySkipped(report.Skipped)
	for _, c := range plan.Conflicts {
		report.Conflicts = append(report.Conflicts, api.SandboxSyncConflict(c))
	}
	if o.ShowConflicts {
		return showSandboxSyncConflicts(ctx, client, session, rel, root, bases, report, base, local, remote)
	}
	for _, op := range plan.Pull {
		report.Planned = append(report.Planned, sandboxSyncPlannedOp{Side: wsync.DirectionPull, Op: op.Kind, Path: op.Path, Version: entryAt(remote, op.Path).Version()})
	}
	for _, p := range report.Merged {
		report.Planned = append(report.Planned, sandboxSyncPlannedOp{Side: wsync.DirectionPull, Op: "merge", Path: p, Version: entryAt(remote, p).Version()})
	}
	for _, p := range plan.KeepBoth {
		report.Planned = append(report.Planned, sandboxSyncPlannedOp{Side: wsync.DirectionPull, Op: wsync.OpPut, Path: wsync.ConflictCopy(p), Version: entryAt(remote, p).Version()})
	}
	for _, op := range plan.Push {
		report.Planned = append(report.Planned, sandboxSyncPlannedOp{Side: wsync.DirectionPush, Op: op.Kind, Path: op.Path})
	}
	dirs := wsync.DirPlan{Base: baseDirs}
	if listed.dirs != nil && o.Only == nil {
		localAfter, remoteAfter := plan.After(local, remote)
		dirs = wsync.PlanDirs(baseDirs, base, wsync.DirSide{Dirs: scanned.Dirs, Files: local, After: localAfter},
			wsync.DirSide{Dirs: listed.dirs, Files: remote, After: remoteAfter}, direction)
		unreadable.HoldDirs(&dirs, baseDirs)
	}
	for _, op := range dirs.PullOps() {
		report.Planned = append(report.Planned, sandboxSyncPlannedOp{Side: wsync.DirectionPull, Op: op.Kind, Path: op.Path})
	}
	for _, op := range dirs.PushOps() {
		report.Planned = append(report.Planned, sandboxSyncPlannedOp{Side: wsync.DirectionPush, Op: op.Kind, Path: op.Path})
	}
	if o.Diff {
		return showSandboxSyncReview(ctx, client, session, rel, root, report, merged, before, remote)
	}
	if len(plan.Conflicts) > 0 {
		return o.conflicts(report)
	}
	if dryRun {
		return o.print(report)
	}
	if len(held) > 0 && !o.HoldDeletes {
		return printSandboxSyncHeldDeletes(report)
	}
	preserve := keepSandboxSyncReplaced(root, localDir, session.ID, &report.KeptAs)
	// savePulled keeps a base that records what the pull changed, when the
	// sync stops after it: the next one would otherwise see those paths as
	// changed on both sides.
	sending := kept.Sending
	savePulled := func(base, local wsync.Index) {
		if report.Pulled.Written+report.Pulled.Deleted == 0 {
			return
		}
		pulledBase := wsync.SyncPlan{Pull: plan.Pull}.NextBase(base, local, remote)
		if err := saveBase(sandboxSyncBase{Entries: sortedEntries(pulledBase), Dirs: baseDirs, GitHead: gitHead, Sending: sending, BasesFrom: basesFrom}); err != nil {
			_, _ = fmt.Fprintf(osStderr, "The pulled files were written, but the sync's record could not be saved (%v).\n", err)
		}
	}
	if len(plan.Pull) > 0 || len(plan.KeepBoth) > 0 {
		pulled, chunks, err := pullSandboxSync(ctx, client, session, rel, root, plan, remote, preserve)
		if err != nil {
			return printErr("Could not sync the directory", err)
		}
		if !pulled.Applied {
			report.addLocalConflicts(pulled.Conflicts)
			return o.conflicts(report)
		}
		report.Pulled = sandboxSyncSide{Written: pulled.Written, Deleted: pulled.Deleted, Bytes: pulled.Bytes, Chunks: chunks}
	}
	if len(merged.entries) > 0 {
		wrote, err := merged.write(ctx, root, bases, before, preserve)
		if err != nil {
			savePulled(agreed, before)
			return printErr("Could not write the merged files", err)
		}
		if !wrote.Applied {
			savePulled(agreed, before)
			report.addLocalConflicts(wrote.Conflicts)
			report.Merged = nil
			return o.conflicts(report)
		}
		report.Pulled.Written += wrote.Written
	}
	if err := wsync.ApplyDirs(root, ".", dirs.PullRemove, dirs.PullMake, nil); err != nil {
		savePulled(base, local)
		return printErr("Could not sync the directory", err)
	}
	if o.Volume != nil {
		report.Pushed, err = sendSandboxVolumeSync(ctx, client, session, rel, root, append(plan.Push, dirs.PushOps()...), remote)
		if err != nil {
			return printErr("Could not upload the folder", err)
		}
		report.Applied = true
		return o.print(report)
	}
	if push := append(plan.Push, dirs.PushOps()...); len(push) > 0 {
		// Saved before the push, so that one whose answer is lost is known for
		// this sync's own.
		sending = sending.With(plan, dirs)
		sent := wsync.SyncPlan{Pull: plan.Pull}.NextBase(base, local, remote)
		err := saveBase(sandboxSyncBase{Entries: sortedEntries(sent), Dirs: baseDirs, GitHead: gitHead, Sending: sending, BasesFrom: basesFrom})
		if _, statErr := os.Stat(statePath); err != nil && (!firstSync || statErr == nil) {
			// The record there would be older than the sandbox's files.
			return printErr("Could not save the sync's record, so nothing was sent to the sandbox", err)
		}
		res, chunks, err := sendSandboxSync(ctx, client, session, rel, root, push, remote)
		var apiErr *APIError
		if errors.As(err, &apiErr) && apiErr.Problem.Code == api.CodeSandboxSyncConflict {
			report.Conflicts = apiErr.Problem.SyncConflicts
			savePulled(base, local)
			return o.conflicts(report)
		}
		if err != nil {
			return printErr("Could not sync the directory", err)
		}
		report.Pushed = sandboxSyncSide{Written: res.Written, Deleted: res.Deleted, Bytes: res.Bytes, Chunks: chunks}
	}
	report.Applied = true
	// The sandbox's HEAD follows the local one only when the local files went
	// with it: after a pull-only sync its tree still holds the old commit's
	// files, which a moved HEAD would show as uncommitted changes.
	if isRepo && gitHead != "" && direction != wsync.DirectionPull && len(plan.LeftLocal) == 0 && len(held) == 0 {
		moved := moveSandboxGitHead(ctx, client, session, rel, repo, gitHead)
		if gitReport != nil {
			moved.Fetched, moved.Sent = gitReport.Fetched, gitReport.Sent
		}
		gitHead, gitReport = moved.Head, &moved
	}
	report.Git = gitReport
	keeps := o.Merge && direction == wsync.DirectionBoth
	if keeps {
		basesFrom = ""
	}
	if err := saveBase(sandboxSyncBase{Entries: sortedEntries(plan.NextBase(base, local, remote)), Dirs: dirs.Base, GitHead: gitHead, BasesFrom: basesFrom}); err != nil {
		_, _ = fmt.Fprintf(osStderr, "The sync finished, but its record could not be saved (%v); the next sync checks again what both sides hold.\n", err)
	} else if keeps {
		bases.Keep(root, plan.NextBase(base, local, remote))
	}
	if o.Commits {
		return o.bringCommits(ctx, client, &report)
	}
	return o.print(report)
}

// addLocalConflicts adds what an apply to the local tree refused: what
// Apply calls the stream's version is the sandbox's, and what it found is
// ours.
func (r *sandboxSyncReport) addLocalConflicts(conflicts []wsync.Conflict) {
	for _, c := range conflicts {
		r.Conflicts = append(r.Conflicts, api.SandboxSyncConflict{Path: c.Path, Local: c.Remote, Remote: c.Local, Base: c.Base})
	}
}

// heldSandboxSyncDeletes answers the plan's deletes over the bulk-delete
// limit. A sandbox that just got the repository's commit holds nothing but its
// files, so what the local commits delete there is not held.
func heldSandboxSyncDeletes(plan wsync.SyncPlan, base wsync.Index, o sandboxSyncOptions, git *sandboxSyncGit) []wsync.BulkDelete {
	if o.AllowDeletes {
		return nil
	}
	var held []wsync.BulkDelete
	for _, b := range plan.BulkDeletes(base) {
		if b.Side != wsync.DirectionPush || git == nil || git.Fetched+git.Sent == "" {
			held = append(held, b)
		}
	}
	return held
}

// pullSandboxSync applies the plan's pulls to the local tree in one Apply:
// the files and links it fetches from the sandbox (keep-both copies
// renamed) and its deletes, so a directory the sandbox replaced with a file
// (or a file with a directory) converges. Every change expects the local
// version the plan saw, so a local edit made meanwhile is a conflict, and
// every fetched file must be the version the plan saw in the sandbox.
func pullSandboxSync(ctx context.Context, client *Client, session api.Sandbox, rel string, root *os.Root,
	plan wsync.SyncPlan, remote wsync.Index, preserve func([]wsync.Replaced) error) (wsync.ApplyResult, *sandboxSyncChunkStats, error) {
	var fetch []string
	var deletes []wsync.Op
	want := map[string]string{}
	expect := map[string]string{}
	rename := map[string]string{}
	for _, op := range plan.Pull {
		expect[op.Path] = op.Base
		if op.Kind == wsync.OpDelete {
			deletes = append(deletes, op)
			continue
		}
		fetch = append(fetch, op.Path)
		want[op.Path] = op.Entry.Version()
	}
	for _, p := range plan.KeepBoth {
		r := remote[p]
		fetch = append(fetch, p)
		want[p] = r.Version()
		rename[p] = wsync.ConflictCopy(p)
		expect[wsync.ConflictCopy(p)] = wsync.Absent
	}
	opts := wsync.ApplyOptions{StagingDir: wsync.StagingPrefix + uuid.NewString(), MaxEntries: len(fetch) + len(deletes),
		Rename: rename, Expect: expect, Deletes: deletes, Preserve: preserve}
	if len(fetch) == 0 {
		var none bytes.Buffer
		if err := wsync.WriteStream(&none, root, nil, false); err != nil {
			return wsync.ApplyResult{}, nil, err
		}
		res, err := wsync.Apply(ctx, root, ".", &none, opts)
		return res, nil, err
	}
	fetched, err := fetchSandboxChunked(ctx, client, session, rel, root, fetch)
	if err != nil {
		return wsync.ApplyResult{}, nil, err
	}
	defer fetched.Close()
	var stats *sandboxSyncChunkStats
	if fetched.stats.Files > 0 {
		stats = &fetched.stats
	}
	var used []string
	opts.MaxBytes, opts.ConfineLinks, opts.Chunks = sandboxTransferMaxBytes(), true, fetched.source
	opts.OnOp = func(op wsync.StreamOp) error {
		v, asked := want[op.Path]
		if !asked {
			return fmt.Errorf("the sandbox sent %s, which was not asked for", op.Path)
		}
		if op.Version() != v {
			return fmt.Errorf("%s: %w", op.Path, errSandboxChangedWhileSyncing)
		}
		delete(want, op.Path)
		for _, c := range op.Chunks {
			used = append(used, c.Hash)
		}
		return nil
	}
	res, err := wsync.Apply(ctx, root, ".", fetched.file, opts)
	if err != nil || !res.Applied {
		return res, stats, err
	}
	if len(want) > 0 {
		return res, stats, fmt.Errorf("the sandbox did not send every file asked for: %w", errSandboxChangedWhileSyncing)
	}
	if fetched.store != nil {
		fetched.store.Remove(used)
	}
	return res, stats, nil
}

// printSandboxSyncChunks reports how much of the large files travelled.
func printSandboxSyncChunks(c *sandboxSyncChunkStats, verb string) {
	if c == nil {
		return
	}
	_, _ = fmt.Fprintf(osStdout, "    %d large file(s): %d chunk(s), %d already there, %d %s (%s).\n",
		c.Files, c.Chunks, c.Reused, c.Moved, verb, sandboxSessionBytes(c.MovedBytes))
}

// sandboxSyncManifestMax is how many manifest lines a sync reads; tests
// lower it.
var sandboxSyncManifestMax = api.SandboxArchiveEntriesMax

// sandboxManifest is what a sandbox directory holds; dirs is nil when the
// session cannot sync empty directories.
type sandboxManifest struct {
	entries []wsync.Entry
	dirs    wsync.Dirs
}

// readSandboxManifest reads the sandbox directory's manifest; a directory
// that does not exist yet is empty. The sandbox is not trusted to have
// applied the patterns: an entry the local side would skip (.git, staging,
// ignored) or could not hold is dropped, so a pull never writes there, and
// a manifest longer than a scan may be is refused.
func readSandboxManifest(ctx context.Context, client *Client, session api.Sandbox, rel string, matcher *wsync.Matcher, localDirs wsync.Dirs) (sandboxManifest, error) {
	req := api.SandboxManifestRequest{Path: rel, Ignore: matcher.Patterns(), Dirs: true}
	m, err := readSandboxManifestOnce(ctx, client, session, req, matcher)
	if apiErrorCode(err) == api.CodeValidation {
		req.Dirs = false // a gateway from before directory lists
		m, err = readSandboxManifestOnce(ctx, client, session, req, matcher)
	}
	if apiErrorCode(err) != api.CodeSandboxEntryNotFound {
		return m, err
	}
	// A new directory: the sandbox holds nothing there yet.
	m = sandboxManifest{}
	if len(localDirs) > 0 {
		// Whether the session takes empty directories, its workspace tells.
		probe, err := readSandboxManifestOnce(ctx, client, session, api.SandboxManifestRequest{Path: ".", Ignore: []string{"*"}, Dirs: true}, matcher)
		if err == nil && probe.dirs != nil {
			m.dirs = wsync.Dirs{}
		}
	}
	return m, nil
}

func readSandboxManifestOnce(ctx context.Context, client *Client, session api.Sandbox, req api.SandboxManifestRequest, matcher *wsync.Matcher) (sandboxManifest, error) {
	m := sandboxManifest{dirs: wsync.Dirs{}}
	lines, kept := 0, matcher.Walk()
	end, err := client.ManifestSandboxFiles(ctx, session.ID, session.Token, req, func(l api.SandboxManifestLine) error {
		// The sandbox's own scan stops at this many entries; one that
		// sends more is not kept in memory.
		if lines++; lines > sandboxSyncManifestMax {
			return fmt.Errorf("the sandbox listed more than %d entries", sandboxSyncManifestMax)
		}
		if l.Type == wsync.TypeDir {
			if wsync.SyncableRemoteDir(l.Path, kept) {
				m.dirs[l.Path] = l.Size > 0
			}
			return nil
		}
		e := wsync.Entry{Path: l.Path, Type: l.Type, Mode: l.Mode, Size: l.Size, Hash: l.Hash}
		if wsync.SyncableRemoteEntry(e, kept) {
			m.entries = append(m.entries, e)
		}
		return nil
	})
	if !end.Dirs {
		m.dirs = nil
	}
	return m, err
}

// sendSandboxSync sends the large files' missing chunks first, then
// streams the ops to the sandbox while they are read. A chunk the sandbox
// dropped meanwhile (its store ages chunks out) costs one more round.
func sendSandboxSync(ctx context.Context, client *Client, session api.Sandbox, rel string, root *os.Root,
	ops []wsync.Op, remote wsync.Index) (api.SandboxSyncResult, *sandboxSyncChunkStats, error) {
	for attempt := 0; ; attempt++ {
		stats, err := prepareSandboxChunkedPush(ctx, client, session, rel, root, ops, remote)
		var out *sandboxSyncChunkStats
		if stats.Files > 0 {
			out = &stats
		}
		if apiErrorCode(err) == api.CodeSandboxUnsupported {
			for i := range ops {
				ops[i].Chunks = nil // a node from before chunks: send whole files
			}
			out, err = nil, nil
		}
		if err != nil {
			return api.SandboxSyncResult{}, out, err
		}
		pr, pw := io.Pipe()
		go func() {
			_ = pw.CloseWithError(wsync.WriteStream(&sandboxArchiveWriter{ctx: ctx, w: pw, left: sandboxproto.MaxArchiveBytes}, root, ops, false))
		}()
		res, err := client.SyncSandboxFiles(ctx, session.ID, session.Token, rel, pr)
		_ = pr.CloseWithError(errors.New("sync ended"))
		if apiErrorCode(err) == api.CodeSandboxSyncMissingChunks && attempt == 0 {
			continue
		}
		return res, out, err
	}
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
func loadSandboxSyncBase(sandboxID, localDir, rel string) (string, sandboxSyncBase) {
	path, err := sandboxSyncStatePath(sandboxID, localDir, rel)
	if err != nil {
		return "", sandboxSyncBase{}
	}
	//nolint:forbidigo // the CLI's own state file under the user cache directory
	data, err := os.ReadFile(path)
	if err != nil {
		return path, sandboxSyncBase{}
	}
	var base sandboxSyncBase
	if json.Unmarshal(data, &base) != nil || base.Version != 1 || base.SandboxID != sandboxID || base.Local != localDir || base.Remote != rel {
		return path, sandboxSyncBase{}
	}
	return path, base
}

func saveSandboxSyncBase(path string, base sandboxSyncBase) error {
	if path == "" {
		return errors.New("no user cache directory")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	base.SyncedAt = time.Now().UnixMilli()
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

// printSandboxSyncConflicts reports conflicts that stopped the sync. A
// conflict met by the push comes after the pull was applied: the pulled
// changes are kept, and the message says so.
func printSandboxSyncConflicts(report sandboxSyncReport) int {
	report.Applied = false
	changed := "nothing was changed"
	if n := report.Pulled.Written + report.Pulled.Deleted; n > 0 {
		changed = fmt.Sprintf("the %d change(s) pulled from the sandbox were kept (%d written, %d deleted) and nothing was pushed",
			n, report.Pulled.Written, report.Pulled.Deleted)
	}
	if jsonOutput {
		detail := "both sides changed these paths since they last agreed; " + changed
		if n := len(report.Conflicts); n > sandboxSyncMaxListed {
			detail += fmt.Sprintf("; %d conflicts, the first %d listed", n, sandboxSyncMaxListed)
			report.Conflicts = report.Conflicts[:sandboxSyncMaxListed]
		}
		p := api.NewProblem(409, api.CodeSandboxSyncConflict, "Sync conflict", detail)
		p.SyncConflicts = report.Conflicts
		_ = writeJSONProblemTo(osStderr, *p)
		return 1
	}
	_, _ = fmt.Fprintf(osStderr, "Sync conflict: %d path(s) changed both here and in the sandbox since the last sync. %s.\n",
		len(report.Conflicts), strings.ToUpper(changed[:1])+changed[1:])
	for _, c := range report.Conflicts {
		_, _ = fmt.Fprintf(osStderr, "  %s (%s)\n", c.Path, sandboxSyncConflictKind(c))
	}
	_, _ = fmt.Fprintln(osStderr, "See the conflicting lines with --show-conflicts, or run again with --on-conflict=local, remote or keep-both.")
	return 1
}

// sandboxSyncHeldListed is how many held paths a message names.
const sandboxSyncHeldListed = 5

// sandboxSyncHeldText says what one side's held deletes would lose.
func sandboxSyncHeldText(b wsync.BulkDelete) string {
	where := "in the sandbox"
	if b.Side == wsync.DirectionPull {
		where = "on this computer"
	}
	paths := b.Paths
	more := ""
	if n := len(paths) - sandboxSyncHeldListed; n > 0 {
		paths, more = paths[:sandboxSyncHeldListed], fmt.Sprintf(" and %d more", n)
	}
	return fmt.Sprintf("%d of %d synced files %s would be deleted: %s%s", b.Lost, b.Of, where, strings.Join(paths, ", "), more)
}

// printSandboxSyncHeldDeletes reports deletes over the limit, which stopped
// the sync before it changed anything.
func printSandboxSyncHeldDeletes(report sandboxSyncReport) int {
	var texts []string
	for _, b := range report.HeldDeletes {
		texts = append(texts, sandboxSyncHeldText(b))
	}
	if jsonOutput {
		_ = writeJSONProblemTo(osStderr, *api.NewProblem(409, api.CodeSandboxSyncBulkDelete, "Sync would delete many files",
			strings.Join(texts, "; ")+"; nothing was changed. Check that the files were meant to go, then sync with --allow-deletes"))
		return 1
	}
	_, _ = fmt.Fprintln(osStderr, "Sync stopped before deleting many files. Nothing was changed.")
	for _, t := range texts {
		_, _ = fmt.Fprintf(osStderr, "  %s\n", t)
	}
	_, _ = fmt.Fprintln(osStderr, "If those files were meant to go, run again with --allow-deletes.")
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

func (o sandboxSyncOptions) conflicts(report sandboxSyncReport) int {
	if o.QuietConflicts {
		return 1
	}
	return printSandboxSyncConflicts(report)
}

// bringCommits ends a finished sync with the sandbox's commits. The files
// are in place whatever happens to them.
func (o sandboxSyncOptions) bringCommits(ctx context.Context, client *Client, report *sandboxSyncReport) int {
	c := returnSandboxHandoffCommits(ctx, client, sandboxHandoffRecord{SandboxID: report.SandboxID, Local: o.Local, Workdir: sandboxWorkspaceDir(o.Rel)})
	report.Commits = &c
	code := o.print(*report)
	if c.Status == sandboxCommitsFailed {
		_, _ = fmt.Fprintf(osStderr, "The files are in sync, but the sandbox's commits did not come: %s. They are still in the sandbox; sync again to retry.\n", c.Reason)
		return 1
	}
	return code
}

func (o sandboxSyncOptions) print(report sandboxSyncReport) int {
	if o.Quiet {
		return 0
	}
	if !o.Brief || report.DryRun {
		code := printSandboxSyncReport(report)
		// Watching (HoldDeletes), commits already told are not told again.
		if c := report.Commits; c != nil && !jsonOutput && (!c.known || !o.HoldDeletes) {
			saySandboxHandoffCommits(osStdout, report.Local, *c, len(report.LeftRemote) == 0)
		}
		return code
	}
	if c := report.Commits; c != nil && c.Status == sandboxCommitsReturned && !c.known {
		defer saySandboxHandoffCommits(osStderr, report.Local, *c, len(report.LeftRemote) == 0)
	}
	var parts []string
	for _, side := range []struct {
		sandboxSyncSide
		name string
	}{{report.Pushed, "to the sandbox"}, {report.Pulled, "from the sandbox"}} {
		if side.Written+side.Deleted > 0 {
			parts = append(parts, fmt.Sprintf("%d written, %d deleted %s", side.Written, side.Deleted, side.name))
		}
	}
	if report.KeptAs != "" {
		parts = append(parts, fmt.Sprintf("undo with gregale sandbox session undo %q --from %s", report.Local, report.KeptAs))
	}
	if len(parts) > 0 {
		_, _ = fmt.Fprintf(osStderr, "[sync] %s\n", strings.Join(parts, "; "))
	}
	for _, p := range report.Merged {
		_, _ = fmt.Fprintf(osStderr, "[sync] merged your edits of %s with the sandbox's\n", p)
	}
	for _, p := range report.KeptBoth {
		_, _ = fmt.Fprintf(osStderr, "[sync] kept both versions of %s: the sandbox's is %s\n", p, wsync.ConflictCopy(p))
	}
	return 0
}

func printSandboxSyncReport(report sandboxSyncReport) int {
	if jsonOutput {
		capSandboxSyncLists(&report)
		return jsonOut(writeJSON(report))
	}
	pair := report.Local + " and " + report.Remote
	switch report.Direction {
	case wsync.DirectionPush:
		pair = report.Local + " to " + report.Remote
	case wsync.DirectionPull:
		pair = report.Remote + " to " + report.Local
	}
	switch {
	case report.DryRun:
		_, _ = fmt.Fprintf(osStdout, "Would sync %s: %d change(s).\n", pair, len(report.Planned))
		for _, op := range report.Planned {
			_, _ = fmt.Fprintf(osStdout, "  %-4s %-6s %s\n", op.Side, op.Op, op.Path)
		}
		for _, b := range report.HeldDeletes {
			_, _ = fmt.Fprintf(osStdout, "This sync needs --allow-deletes: %s.\n", sandboxSyncHeldText(b))
		}
	case len(report.Planned) == 0 && len(report.HeldDeletes) > 0:
		// Watching, with nothing but held deletes left: the watch says so.
	case len(report.Planned) == 0 && len(report.LeftOut) > 0:
		_, _ = fmt.Fprintln(osStdout, "The paths picked with --only are already in sync.")
	case len(report.Planned) == 0:
		_, _ = fmt.Fprintf(osStdout, "Already in sync: %s (%d files).\n", pair, report.InSync)
	default:
		_, _ = fmt.Fprintf(osStdout, "Synced %s.\n", pair)
		if p := report.Pushed; p.Written+p.Deleted > 0 {
			_, _ = fmt.Fprintf(osStdout, "  To the sandbox: %d written, %d deleted, %s sent.\n", p.Written, p.Deleted, sandboxSessionBytes(p.Bytes))
			printSandboxSyncChunks(p.Chunks, "sent")
		}
		if p := report.Pulled; p.Written+p.Deleted > 0 {
			_, _ = fmt.Fprintf(osStdout, "  From the sandbox: %d written, %d deleted, %s received.\n", p.Written, p.Deleted, sandboxSessionBytes(p.Bytes))
			printSandboxSyncChunks(p.Chunks, "received")
		}
		dirs := 0
		for _, op := range report.Planned {
			if op.Op == wsync.OpMakeDir || op.Op == wsync.OpRemoveDir {
				dirs++
			}
		}
		if dirs > 0 {
			_, _ = fmt.Fprintf(osStdout, "  Empty directories made or removed: %d.\n", dirs)
		}
		if report.KeptAs != "" {
			_, _ = fmt.Fprintf(osStdout, "  The local files it replaced or deleted are kept for 7 days: gregale sandbox session undo %q --from %s\n", report.Local, report.KeptAs)
		}
	}
	if n := len(report.LeftOut); n > 0 {
		_, _ = fmt.Fprintf(osStdout, "  %d other changed path(s) left for a later sync: %s", n, strings.Join(report.LeftOut[:min(n, sandboxSyncHeldListed)], ", "))
		if n > sandboxSyncHeldListed {
			_, _ = fmt.Fprintf(osStdout, " and %d more", n-sandboxSyncHeldListed)
		}
		_, _ = fmt.Fprintln(osStdout, ".")
	}
	if report.InheritedFrom != "" {
		_, _ = fmt.Fprintf(osStdout, "  First sync of this fork: compared with the last sync of %s.\n", report.InheritedFrom)
	}
	if g := report.Git; g != nil && !report.DryRun {
		switch {
		case g.Fetched != "":
			_, _ = fmt.Fprintf(osStdout, "  The sandbox fetched %s from origin; only local changes were sent.\n", g.Fetched[:12])
		case g.Sent != "":
			_, _ = fmt.Fprintf(osStdout, "  The sandbox could not fetch from origin, so it got commit %s from here, without older history.\n", g.Sent[:12])
		}
		if g.Note != "" {
			_, _ = fmt.Fprintf(osStdout, "  Git: %s.\n", g.Note)
		} else if g.Head != "" && g.Branch != "" {
			_, _ = fmt.Fprintf(osStdout, "  Sandbox Git HEAD: %s at %s.\n", g.Branch, g.Head[:12])
		}
	}
	if !report.DryRun {
		for _, p := range report.Merged {
			_, _ = fmt.Fprintf(osStdout, "Merged your edits of %s with the sandbox's.\n", p)
		}
	}
	for _, p := range report.KeptBoth {
		_, _ = fmt.Fprintf(osStdout, "Kept both versions of %s: the sandbox's is %s on both sides.\n", p, wsync.ConflictCopy(p))
	}
	if n := len(report.LeftRemote); n > 0 {
		_, _ = fmt.Fprintf(osStdout, "%d path(s) changed only in the sandbox were left as they are (pull them with --direction both or pull).\n", n)
	}
	if n := len(report.LeftLocal); n > 0 {
		_, _ = fmt.Fprintf(osStdout, "%d path(s) changed only here were left as they are (push them with --direction both or push).\n", n)
	}
	return 0
}
