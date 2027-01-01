//go:build go1.25

package sandboxsync

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/gregale-dev/gregale-go/internal/wsync"
)

// KeptSync is one sync, or undo, whose replaced local files are kept.
type KeptSync struct {
	ID        string    `json:"id"`
	At        time.Time `json:"at"`
	SandboxID string    `json:"sandbox_id,omitempty"`
	Replaced  int       `json:"replaced"`
	Deleted   int       `json:"deleted"`
	Bytes     int64     `json:"bytes"`
	Paths     []string  `json:"paths"`
}

// Kept lists the syncs of localDir in the last 7 days that replaced or
// deleted local files, newest first. stateDir is Options.StateDir.
func Kept(localDir, stateDir string) ([]KeptSync, error) {
	_, runs, err := keptRuns(localDir, stateDir)
	var out []KeptSync
	for _, r := range runs {
		k := KeptSync{ID: r.ID, At: r.At, SandboxID: r.SandboxID, Bytes: r.Bytes()}
		for _, f := range r.Files {
			if f.Now == wsync.Absent {
				k.Deleted++
			} else {
				k.Replaced++
			}
			k.Paths = append(k.Paths, f.Path)
		}
		out = append(out, k)
	}
	return out, err
}

// UndoOptions says what to bring back.
type UndoOptions struct {
	// From is a Result.KeptAs or KeptSync.ID; "" is the latest sync.
	From string
	// Path restores only this file or directory.
	Path string
	// Force restores files that changed since that sync too; what they
	// replace is kept as well.
	Force bool
	// StateDir is Options.StateDir.
	StateDir string
}

// UndoResult is what an undo did.
type UndoResult struct {
	// Applied is false when files changed since that sync: nothing was
	// restored, and Conflicts lists them.
	Applied   bool       `json:"applied"`
	From      string     `json:"from"`
	Restored  int        `json:"restored"`
	Conflicts []Conflict `json:"conflicts,omitempty"`
	// KeptAs names what this undo replaced: undoing it brings that back.
	KeptAs string `json:"kept_as,omitempty"`
}

// Undo brings back the local files a sync of localDir replaced or deleted,
// all or nothing. It needs no sandbox; the next sync sends the restored
// files to it.
func Undo(ctx context.Context, localDir string, o UndoOptions) (UndoResult, error) {
	trash, runs, err := keptRuns(localDir, o.StateDir)
	if err != nil {
		return UndoResult{}, err
	}
	for _, r := range runs {
		if o.From != "" && o.From != "latest" && o.From != r.ID {
			continue
		}
		applied, keptAs, err := trash.Restore(ctx, r, o.Path, o.Force)
		res := UndoResult{Applied: applied.Applied, From: r.ID, Restored: applied.Written, KeptAs: keptAs}
		res.Conflicts = localConflicts(applied.Conflicts)
		return res, err
	}
	return UndoResult{}, fmt.Errorf("no such sync of %s is kept", localDir)
}

func keptRuns(localDir, stateDir string) (wsync.Trash, []wsync.TrashRun, error) {
	local, err := filepath.Abs(localDir)
	if err != nil {
		return wsync.Trash{}, nil, err
	}
	if stateDir, err = stateDirOr(stateDir); err != nil {
		return wsync.Trash{}, nil, err
	}
	trash := wsync.OpenTrash(stateDir)
	runs, err := trash.Runs(local)
	return trash, runs, err
}

// stateDirOr is dir, or the gregale CLI's state directory.
func stateDirOr(dir string) (string, error) {
	if dir != "" {
		return dir, nil
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(cache, "gregale", "sync"), nil
}

// localConflicts are the conflicts of an Apply to the local tree: what it
// calls local is the version it was to write, and remote what the tree
// holds.
func localConflicts(conflicts []wsync.Conflict) []Conflict {
	var out []Conflict
	for _, c := range conflicts {
		out = append(out, Conflict{Path: c.Path, Local: c.Remote, Remote: c.Local, Base: c.Base})
	}
	return out
}
