package main

// The local trash of a workspace sync (ADR-20261218140941 amendment 3).
// Before a pull replaces or deletes local files it keeps them under the
// user cache directory for a week (wsync.Trash), so `gregale sandbox session
// undo` can bring them back.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/wsync"
)

const sandboxSyncRestoreUsage = "usage: gregale sandbox session undo [local-directory] [--from ID|latest] [--path PATH] [--force]"

func sandboxSyncTrash() (wsync.Trash, error) {
	dir, err := sandboxSyncStateDir()
	if err != nil {
		return wsync.Trash{}, err
	}
	return wsync.OpenTrash(dir), nil
}

// keepSandboxSyncReplaced answers an Apply Preserve hook that keeps the
// local files of localDir it is about to replace (wsync.Trash.Preserve).
func keepSandboxSyncReplaced(root *os.Root, localDir, sandboxID string, id *string) func([]wsync.Replaced) error {
	return func(files []wsync.Replaced) error {
		trash, err := sandboxSyncTrash()
		if err != nil {
			return fmt.Errorf("keep the files this sync replaces: %w", err)
		}
		return trash.Preserve(root, localDir, sandboxID, id)(files)
	}
}

// sandboxSyncTrashListed is one run as undo lists it.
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
	fset := newFlagSet("sandbox session undo", flag.ContinueOnError)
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
	trash, err := sandboxSyncTrash()
	if err != nil {
		return printErr("Could not read the kept files", err)
	}
	runs, err := trash.Runs(localDir)
	if err != nil {
		return printErr("Could not read the kept files", err)
	}
	if *from == "" {
		return listSandboxSyncTrash(localDir, runs)
	}
	for _, r := range runs {
		if r.ID == *from || *from == "latest" {
			return restoreSandboxSyncTrash(localDir, trash, r, *only, *force)
		}
	}
	return printErr("Nothing to restore", fmt.Errorf("no sync of %s with ID %s is kept; run gregale sandbox session undo to list them", localDir, *from))
}

func listSandboxSyncTrash(localDir string, runs []wsync.TrashRun) int {
	listed := make([]sandboxSyncTrashListed, 0, len(runs))
	for _, r := range runs {
		l := sandboxSyncTrashListed{ID: r.ID, At: r.At, SandboxID: r.SandboxID, Bytes: r.Bytes()}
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

// restoreSandboxSyncTrash puts a run's files back, all or nothing: a file
// edited since is a conflict unless force.
func restoreSandboxSyncTrash(localDir string, trash wsync.Trash, run wsync.TrashRun, only string, force bool) int {
	res, undo, err := trash.Restore(context.Background(), run, only, force)
	if errors.Is(err, wsync.ErrNothingKept) {
		return printErr("Nothing to restore", err)
	}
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
