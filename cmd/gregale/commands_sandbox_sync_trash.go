package main

// The local trash of a workspace sync (ADR-20261218140941 amendment 3).
// Before a pull replaces or deletes local files it keeps them under the
// user cache directory for a week, so `gregale sandbox session sync-restore`
// can bring them back. Files are hard-linked where the filesystem allows
// it, and copied where it does not.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wsync"
)

const sandboxSyncRestoreUsage = "usage: gregale sandbox session sync-restore [local-directory] [--from ID|latest] [--path PATH] [--force]"

// Trash limits; tests shorten them.
var (
	sandboxSyncTrashKeep           = 7 * 24 * time.Hour
	sandboxSyncTrashMaxBytes int64 = 2 << 30
	sandboxSyncTrashNow            = time.Now
)

const (
	sandboxSyncTrashDir      = "trash"
	sandboxSyncTrashManifest = "manifest.json"
	sandboxSyncTrashFiles    = "files"
)

// sandboxSyncTrashFile is one file or link kept: Entry is what it was and
// Now the version the sync left in its place.
type sandboxSyncTrashFile struct {
	wsync.Entry
	Now string `json:"now"`
}

// sandboxSyncTrashRun is what one sync, or one restore, replaced.
type sandboxSyncTrashRun struct {
	Version   int                    `json:"version"`
	ID        string                 `json:"id"`
	At        time.Time              `json:"at"`
	SandboxID string                 `json:"sandbox_id,omitempty"`
	Local     string                 `json:"local"`
	Files     []sandboxSyncTrashFile `json:"files"`

	dir string
}

func (r sandboxSyncTrashRun) bytes() (n int64) {
	for _, f := range r.Files {
		n += f.Size
	}
	return n
}

func sandboxSyncTrashRoot() (string, error) {
	dir, err := sandboxSyncStateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, sandboxSyncTrashDir), nil
}

// keepSandboxSyncReplaced answers an Apply Preserve hook that keeps the
// local files of localDir it is about to replace. The sync stops, with
// nothing changed, when they cannot be kept. id receives the run's ID; a
// second call adds its files to that run.
func keepSandboxSyncReplaced(root *os.Root, localDir, sandboxID string, id *string) func([]wsync.Replaced) error {
	return func(files []wsync.Replaced) error {
		if len(files) == 0 {
			return nil
		}
		trash, err := sandboxSyncTrashRoot()
		if err != nil {
			return fmt.Errorf("keep the files this sync replaces: %w", err)
		}
		now := sandboxSyncTrashNow().UTC()
		run := sandboxSyncTrashRun{Version: 1, ID: now.Format("20060102-150405") + "-" + uuid.NewString()[:8], At: now,
			SandboxID: sandboxID, Local: localDir}
		if *id != "" {
			if run, err = readSandboxSyncTrashRun(trash, *id); err != nil {
				return fmt.Errorf("keep the files this sync replaces: %w", err)
			}
		}
		run.dir = filepath.Join(trash, run.ID)
		// A failure leaves an earlier call's files as they were kept.
		undo := func() {
			if *id == "" {
				_ = os.RemoveAll(run.dir)
			}
		}
		for _, f := range files {
			if err := keepSandboxSyncFile(root, localDir, run.dir, f.Entry); err != nil {
				undo()
				return fmt.Errorf("keep a copy of %s before replacing it: %w", f.Path, err)
			}
			run.Files = append(run.Files, sandboxSyncTrashFile{Entry: f.Entry, Now: f.Now})
		}
		data, err := json.Marshal(run)
		if err == nil {
			// Written last: a run without it was cut short and is not listed.
			err = os.WriteFile(filepath.Join(run.dir, sandboxSyncTrashManifest), data, 0o600)
		}
		if err != nil {
			undo()
			return fmt.Errorf("keep the files this sync replaces: %w", err)
		}
		*id = run.ID
		pruneSandboxSyncTrash(trash, run.ID)
		return nil
	}
}

func keepSandboxSyncFile(root *os.Root, localDir, runDir string, e wsync.Entry) error {
	to := filepath.Join(runDir, sandboxSyncTrashFiles, filepath.FromSlash(e.Path))
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	if e.Type == wsync.TypeSymlink {
		target, err := root.Readlink(e.Path)
		if err != nil {
			return err
		}
		return os.Symlink(target, to)
	}
	// The sync replaces a file by rename and deletes it by unlink, so a
	// hard link keeps the contents without copying them.
	if os.Link(filepath.Join(localDir, filepath.FromSlash(e.Path)), to) == nil {
		return nil
	}
	in, err := root.Open(e.Path)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}

func readSandboxSyncTrashRun(trash, id string) (sandboxSyncTrashRun, error) {
	run := sandboxSyncTrashRun{}
	dir := filepath.Join(trash, id)
	//nolint:forbidigo // the CLI's own state file under the user cache directory
	data, err := os.ReadFile(filepath.Join(dir, sandboxSyncTrashManifest))
	if err != nil {
		return run, err
	}
	if err := json.Unmarshal(data, &run); err != nil {
		return run, err
	}
	if run.Version != 1 || run.ID != id {
		return run, fmt.Errorf("%s is not a kept sync", id)
	}
	run.dir = dir
	return run, nil
}

// sandboxSyncTrashRuns lists the kept runs, newest first.
func sandboxSyncTrashRuns(trash string) ([]sandboxSyncTrashRun, error) {
	entries, err := os.ReadDir(trash)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var runs []sandboxSyncTrashRun
	for _, e := range entries {
		run, err := readSandboxSyncTrashRun(trash, e.Name())
		if err != nil {
			continue
		}
		runs = append(runs, run)
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i].At.After(runs[j].At) })
	return runs, nil
}

// pruneSandboxSyncTrash removes runs past the keep time, then the oldest
// until the trash fits its size limit. The run just made always stays.
func pruneSandboxSyncTrash(trash, keep string) {
	runs, err := sandboxSyncTrashRuns(trash)
	if err != nil {
		return
	}
	known := map[string]bool{}
	var total int64
	for _, r := range runs {
		known[r.ID] = true
		total += r.bytes()
		if r.ID != keep && (sandboxSyncTrashNow().Sub(r.At) > sandboxSyncTrashKeep || total > sandboxSyncTrashMaxBytes) {
			total -= r.bytes()
			_ = os.RemoveAll(r.dir)
		}
	}
	// Runs without a manifest were cut short; another sync may be writing
	// one now, so only old ones go.
	entries, _ := os.ReadDir(trash)
	for _, e := range entries {
		if info, err := e.Info(); err == nil && !known[e.Name()] && sandboxSyncTrashNow().Sub(info.ModTime()) > 24*time.Hour {
			_ = os.RemoveAll(filepath.Join(trash, e.Name()))
		}
	}
}

// sandboxSyncTrashListed is one run as sync-restore lists it.
type sandboxSyncTrashListed struct {
	ID        string    `json:"id"`
	At        time.Time `json:"at"`
	SandboxID string    `json:"sandbox_id,omitempty"`
	Replaced  int       `json:"replaced"`
	Deleted   int       `json:"deleted"`
	Bytes     int64     `json:"bytes"`
	Paths     []string  `json:"paths"`
}

func cmdSandboxSessionSyncRestore(args []string) int {
	fset := newFlagSet("sandbox session sync-restore", flag.ContinueOnError)
	from := fset.String("from", "", "restore the files this sync replaced or deleted: an ID from the list, or latest")
	only := fset.String("path", "", "restore this file or directory only")
	force := fset.Bool("force", false, "restore files that changed since that sync too; what they replace is kept as well")
	flags, positional := splitArgsForFlags(args, "force")
	if err := fset.Parse(flags); err != nil {
		return 1
	}
	if rejectUnexpectedFlagArgs(fset) || len(positional) > 1 || (*from == "" && (*only != "" || *force)) {
		PrintUsage(os.Stderr, sandboxSyncRestoreUsage, "sandbox-sessions")
		return 1
	}
	localDir := "."
	if len(positional) == 1 {
		localDir = positional[0]
	}
	localDir, err := filepath.Abs(localDir)
	if err != nil {
		return printErr("Invalid local directory", err)
	}
	trash, err := sandboxSyncTrashRoot()
	if err != nil {
		return printErr("Could not read the kept files", err)
	}
	all, err := sandboxSyncTrashRuns(trash)
	if err != nil {
		return printErr("Could not read the kept files", err)
	}
	var runs []sandboxSyncTrashRun
	for _, r := range all {
		if r.Local == localDir && sandboxSyncTrashNow().Sub(r.At) <= sandboxSyncTrashKeep {
			runs = append(runs, r)
		}
	}
	if *from == "" {
		return listSandboxSyncTrash(localDir, runs)
	}
	for _, r := range runs {
		if r.ID == *from || *from == "latest" {
			return restoreSandboxSyncTrash(localDir, r, *only, *force)
		}
	}
	return printErr("Nothing to restore", fmt.Errorf("no sync of %s with ID %s is kept; run gregale sandbox session sync-restore to list them", localDir, *from))
}

func listSandboxSyncTrash(localDir string, runs []sandboxSyncTrashRun) int {
	listed := make([]sandboxSyncTrashListed, 0, len(runs))
	for _, r := range runs {
		l := sandboxSyncTrashListed{ID: r.ID, At: r.At, SandboxID: r.SandboxID, Bytes: r.bytes()}
		for _, f := range r.Files {
			if f.Now == wsync.Absent {
				l.Deleted++
			} else {
				l.Replaced++
			}
			if len(l.Paths) < sandboxSyncMaxListed {
				l.Paths = append(l.Paths, f.Path)
			}
		}
		listed = append(listed, l)
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"local": localDir, "runs": listed}))
	}
	if len(listed) == 0 {
		_, _ = fmt.Fprintf(osStdout, "No sync replaced or deleted files in %s in the last 7 days.\n", localDir)
		return 0
	}
	for _, l := range listed {
		_, _ = fmt.Fprintf(osStdout, "%s  %s  %d replaced, %d deleted, %s\n", l.ID, l.At.Local().Format("2006-01-02 15:04"), l.Replaced, l.Deleted, sandboxSessionBytes(l.Bytes))
		for i, p := range l.Paths {
			if i == sandboxSyncHeldListed {
				_, _ = fmt.Fprintf(osStdout, "    and %d more\n", l.Replaced+l.Deleted-i)
				break
			}
			_, _ = fmt.Fprintf(osStdout, "    %s\n", p)
		}
	}
	_, _ = fmt.Fprintln(osStdout, "Restore one with --from ID, or --from latest.")
	return 0
}

// restoreSandboxSyncTrash puts a run's files back with the sync's own apply
// engine: all or nothing, each checked against what the sync left there, so
// a file edited since is a conflict unless force. What it replaces is kept
// as a run of its own.
func restoreSandboxSyncTrash(localDir string, run sandboxSyncTrashRun, only string, force bool) int {
	only = strings.Trim(filepath.ToSlash(filepath.Clean(only)), "/")
	var ops []wsync.Op
	for _, f := range run.Files {
		if only == "." || f.Path == only || strings.HasPrefix(f.Path, only+"/") {
			ops = append(ops, wsync.Op{Kind: wsync.OpPut, Path: f.Path, Entry: f.Entry, Base: f.Now})
		}
	}
	if len(ops) == 0 {
		return printErr("Nothing to restore", fmt.Errorf("sync %s kept nothing at %s", run.ID, only))
	}
	res, undo, err := applySandboxSyncTrash(localDir, run, ops, force)
	if err != nil {
		return printErr("Could not restore the files", err)
	}
	if !res.Applied {
		paths := make([]string, 0, len(res.Conflicts))
		for _, c := range res.Conflicts {
			paths = append(paths, c.Path)
		}
		if jsonOutput {
			detail := fmt.Sprintf("%d file(s) changed since that sync; nothing was restored. Restore them anyway with --force: %s", len(paths), strings.Join(paths[:min(len(paths), sandboxSyncMaxListed)], ", "))
			_ = writeJSONProblemTo(osStderr, *api.NewProblem(409, api.CodeSandboxSyncConflict, "Files changed since", detail))
			return 1
		}
		_, _ = fmt.Fprintf(osStderr, "%d file(s) changed since that sync. Nothing was restored.\n", len(paths))
		for _, p := range paths {
			_, _ = fmt.Fprintf(osStderr, "  %s\n", p)
		}
		_, _ = fmt.Fprintln(osStderr, "Restore them anyway with --force; the current versions are kept too.")
		return 1
	}
	if jsonOutput {
		return jsonOut(writeJSON(map[string]any{"restored": res.Written, "from": run.ID, "undo": undo, "local": localDir}))
	}
	_, _ = fmt.Fprintf(osStdout, "Restored %d file(s) in %s. The next sync sends them to the sandbox.\n", res.Written, localDir)
	if undo != "" {
		_, _ = fmt.Fprintf(osStdout, "What they replaced is kept as %s.\n", undo)
	}
	return 0
}

func applySandboxSyncTrash(localDir string, run sandboxSyncTrashRun, ops []wsync.Op, force bool) (wsync.ApplyResult, string, error) {
	kept, err := os.OpenRoot(filepath.Join(run.dir, sandboxSyncTrashFiles))
	if err != nil {
		return wsync.ApplyResult{}, "", err
	}
	defer func() { _ = kept.Close() }()
	root, err := os.OpenRoot(localDir)
	if err != nil {
		return wsync.ApplyResult{}, "", err
	}
	defer func() { _ = root.Close() }()
	pr, pw := io.Pipe()
	go func() { _ = pw.CloseWithError(wsync.WriteStream(pw, kept, ops, force)) }()
	defer func() { _ = pr.Close() }()
	var undo string
	res, err := wsync.Apply(context.Background(), root, ".", pr, wsync.ApplyOptions{StagingDir: wsync.StagingPrefix + uuid.NewString(),
		MaxEntries: len(ops), MaxBytes: run.bytes(), Preserve: keepSandboxSyncReplaced(root, localDir, run.SandboxID, &undo)})
	if err != nil || !res.Applied {
		return res, undo, err
	}
	// A sync carries only the executable bit; a file kept here gets its own
	// mode back (a private 0600 file stays private).
	for _, op := range ops {
		if op.Entry.Type == wsync.TypeFile {
			err = errors.Join(err, root.Chmod(op.Path, fs.FileMode(op.Entry.Mode).Perm()))
		}
	}
	return res, undo, err
}
