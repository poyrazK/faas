package wsync

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	trashManifest = "manifest.json"
	trashFiles    = "files"
)

// Trash keeps the local files syncs replace or delete, so an undo can bring
// them back (ADR-20261218140941 amendment 3): under Dir, a run per sync.
// Files are hard-linked where the filesystem allows it, and copied where it
// does not.
type Trash struct {
	Dir string
	// Keep is how long a run stays (default 7 days) and MaxBytes how much
	// all of them hold (default 2 GiB).
	Keep     time.Duration
	MaxBytes int64
	Now      func() time.Time
}

// OpenTrash is the trash under a sync state directory.
func OpenTrash(stateDir string) Trash {
	return Trash{Dir: filepath.Join(stateDir, "trash"), Keep: 7 * 24 * time.Hour, MaxBytes: 2 << 30, Now: time.Now}
}

// TrashFile is one file or link kept: Entry is what it was and Now the
// version the sync left in its place.
type TrashFile struct {
	Entry
	Now string `json:"now"`
}

// TrashRun is what one sync, or one restore, replaced.
type TrashRun struct {
	Version   int         `json:"version"`
	ID        string      `json:"id"`
	At        time.Time   `json:"at"`
	SandboxID string      `json:"sandbox_id,omitempty"`
	Local     string      `json:"local"`
	Files     []TrashFile `json:"files"`
}

// Bytes is the size of the run's files.
func (r TrashRun) Bytes() (n int64) {
	for _, f := range r.Files {
		n += f.Size
	}
	return n
}

// Preserve answers an Apply Preserve hook that keeps the local files of
// localDir it is about to replace. The sync stops, with nothing changed,
// when they cannot be kept. id receives the run's ID; a second call adds its
// files to that run.
func (t Trash) Preserve(root *os.Root, localDir, sandboxID string, id *string) func([]Replaced) error {
	return func(files []Replaced) error {
		if len(files) == 0 {
			return nil
		}
		now := t.Now().UTC()
		var suffix [4]byte
		_, _ = rand.Read(suffix[:])
		run := TrashRun{Version: 1, ID: now.Format("20060102-150405") + "-" + hex.EncodeToString(suffix[:]), At: now,
			SandboxID: sandboxID, Local: localDir}
		if *id != "" {
			var err error
			if run, err = t.read(*id); err != nil {
				return fmt.Errorf("keep the files this sync replaces: %w", err)
			}
		}
		dir := filepath.Join(t.Dir, run.ID)
		// A failure leaves an earlier call's files as they were kept.
		undo := func() {
			if *id == "" {
				_ = os.RemoveAll(dir)
			}
		}
		for _, f := range files {
			if err := keepFile(root, localDir, dir, f.Entry); err != nil {
				undo()
				return fmt.Errorf("keep a copy of %s before replacing it: %w", f.Path, err)
			}
			run.Files = append(run.Files, TrashFile{Entry: f.Entry, Now: f.Now})
		}
		data, err := json.Marshal(run)
		if err == nil {
			// Written last: a run without it was cut short and is not listed.
			err = os.WriteFile(filepath.Join(dir, trashManifest), data, 0o600)
		}
		if err != nil {
			undo()
			return fmt.Errorf("keep the files this sync replaces: %w", err)
		}
		*id = run.ID
		t.prune(run.ID)
		return nil
	}
}

func keepFile(root *os.Root, localDir, runDir string, e Entry) error {
	to := filepath.Join(runDir, trashFiles, filepath.FromSlash(e.Path))
	if err := os.MkdirAll(filepath.Dir(to), 0o700); err != nil {
		return err
	}
	if e.Type == TypeSymlink {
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

func (t Trash) read(id string) (TrashRun, error) {
	run := TrashRun{}
	//nolint:forbidigo // the client's own state file under the user cache directory
	data, err := os.ReadFile(filepath.Join(t.Dir, id, trashManifest))
	if err != nil {
		return run, err
	}
	if err := json.Unmarshal(data, &run); err != nil {
		return run, err
	}
	if run.Version != 1 || run.ID != id {
		return run, fmt.Errorf("%s is not a kept sync", id)
	}
	return run, nil
}

// runs lists every kept run, newest first.
func (t Trash) runs() ([]TrashRun, error) {
	entries, err := os.ReadDir(t.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var runs []TrashRun
	for _, e := range entries {
		run, err := t.read(e.Name())
		if err != nil {
			continue
		}
		runs = append(runs, run)
	}
	sort.Slice(runs, func(i, j int) bool { return runs[i].At.After(runs[j].At) })
	return runs, nil
}

// Runs lists the kept runs of localDir, newest first.
func (t Trash) Runs(localDir string) ([]TrashRun, error) {
	all, err := t.runs()
	var runs []TrashRun
	for _, r := range all {
		if r.Local == localDir && t.Now().Sub(r.At) <= t.Keep {
			runs = append(runs, r)
		}
	}
	return runs, err
}

// prune removes runs past the keep time, then the oldest until the trash
// fits its size limit. The run just made always stays.
func (t Trash) prune(keep string) {
	runs, err := t.runs()
	if err != nil {
		return
	}
	known := map[string]bool{}
	var total int64
	for _, r := range runs {
		known[r.ID] = true
		total += r.Bytes()
		if r.ID != keep && (t.Now().Sub(r.At) > t.Keep || total > t.MaxBytes) {
			total -= r.Bytes()
			_ = os.RemoveAll(filepath.Join(t.Dir, r.ID))
		}
	}
	// Runs without a manifest were cut short; another sync may be writing
	// one now, so only old ones go.
	entries, _ := os.ReadDir(t.Dir)
	for _, e := range entries {
		if info, err := e.Info(); err == nil && !known[e.Name()] && t.Now().Sub(info.ModTime()) > 24*time.Hour {
			_ = os.RemoveAll(filepath.Join(t.Dir, e.Name()))
		}
	}
}

// ErrNothingKept is a Restore of a path its run kept nothing at.
var ErrNothingKept = errors.New("the sync kept nothing there")

// Restore puts run's files at only ("" for all) back in run.Local with the
// sync's own apply engine: all or nothing, each checked against what the
// sync left there, so a file edited since is a conflict unless force. What
// it replaces is kept as a run of its own, whose ID it answers.
func (t Trash) Restore(ctx context.Context, run TrashRun, only string, force bool) (ApplyResult, string, error) {
	only = strings.Trim(filepath.ToSlash(filepath.Clean(only)), "/")
	var ops []Op
	for _, f := range run.Files {
		if only == "." || f.Path == only || strings.HasPrefix(f.Path, only+"/") {
			ops = append(ops, Op{Kind: OpPut, Path: f.Path, Entry: f.Entry, Base: f.Now})
		}
	}
	if len(ops) == 0 {
		return ApplyResult{}, "", fmt.Errorf("sync %s, %s: %w", run.ID, only, ErrNothingKept)
	}
	kept, err := os.OpenRoot(filepath.Join(t.Dir, run.ID, trashFiles))
	if err != nil {
		return ApplyResult{}, "", err
	}
	defer func() { _ = kept.Close() }()
	root, err := os.OpenRoot(run.Local)
	if err != nil {
		return ApplyResult{}, "", err
	}
	defer func() { _ = root.Close() }()
	pr, pw := io.Pipe()
	go func() { _ = pw.CloseWithError(WriteStream(pw, kept, ops, force)) }()
	defer func() { _ = pr.Close() }()
	var undo string
	res, err := Apply(ctx, root, ".", pr, ApplyOptions{StagingDir: StagingPrefix + NewID(),
		MaxEntries: len(ops), MaxBytes: run.Bytes(), Preserve: t.Preserve(root, run.Local, run.SandboxID, &undo)})
	if err != nil || !res.Applied {
		return res, undo, err
	}
	// A sync carries only the executable bit; a file kept here gets its own
	// mode back (a private 0600 file stays private).
	for _, op := range ops {
		if op.Entry.Type == TypeFile {
			err = errors.Join(err, root.Chmod(op.Path, fs.FileMode(op.Entry.Mode).Perm()))
		}
	}
	return res, undo, err
}

// NewID is a random UUID, which a staging directory's name ends in.
func NewID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
}
