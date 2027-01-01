package wsync

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"
	"syscall"
)

// ApplyOptions configure Apply.
type ApplyOptions struct {
	// StagingDir is a new directory name, under StagingPrefix, made at the
	// top of the synced directory, where uploaded files wait until every op
	// is checked. Being inside the synced tree keeps it on the same
	// filesystem, so committing a file is one rename; scans skip it.
	StagingDir string
	// Reserved is a top-level name of the synced directory a sync never
	// writes (an image's template state); empty reserves nothing.
	Reserved   string
	MaxEntries int
	// MaxBytes bounds the uploaded files' total size.
	MaxBytes int64
	// Cache speeds up hashing what the tree holds now.
	Cache Cache
	// MkdirAll makes a directory and its missing parents, owned as the
	// receiver's files are; nil uses root.MkdirAll.
	MkdirAll func(root *os.Root, name string) error
	// Chown gives a written file or link to the receiver's user; nil skips.
	Chown func(root *os.Root, name string) error
	// Rename writes a stream path to another path (keep-both copies).
	Rename map[string]string
	// Expect sets the base of the op at a (renamed) path, overriding the
	// stream's: a pull checks the local tree against the versions it
	// planned on. A path not in it keeps the stream's base, or none.
	Expect map[string]string
	// OnOp sees each op as read, before it is staged; an error stops the
	// sync. A pull checks that the sandbox sent what was asked for.
	OnOp func(StreamOp) error
	// ConfineLinks refuses a link whose target is absolute or leaves the
	// synced directory, for a tree written from an untrusted side.
	ConfineLinks bool
	// Chunks finds the chunks of chunked files; nil refuses chunked files.
	Chunks ChunkSource
	// Deletes are delete ops applied with the stream's, as if it held them:
	// a pull's deletes, for which the sandbox has nothing to send. Applying
	// them together lets a file replace a directory the deletes empty, and
	// a directory replace a file they remove. They count toward MaxEntries.
	Deletes []Op
	// Preserve, when set, sees every file and link the sync is about to
	// replace or delete, once nothing can stop the sync but Preserve's own
	// error: nothing has changed yet.
	Preserve func([]Replaced) error
}

// Replaced is a file or link a sync replaces or deletes.
type Replaced struct {
	// Entry is what the path holds.
	Entry
	// Now is the version the sync leaves there, Absent for a delete.
	Now string
}

// ApplyResult answers Apply.
type ApplyResult struct {
	// Applied is false when conflicts stopped the sync; nothing changed.
	Applied   bool       `json:"applied"`
	Written   int        `json:"written"`
	Deleted   int        `json:"deleted"`
	Bytes     int64      `json:"bytes"`
	Conflicts []Conflict `json:"conflicts,omitempty"`
}

// ApplyError is a refusal Apply reports with the receiver's error code.
type ApplyError struct {
	Code    string // ApplyCode*
	Message string
}

func (e *ApplyError) Error() string { return e.Message }

// Apply error codes, which callers map to their own.
const (
	ApplyCodeInvalid    = "invalid"
	ApplyCodeTooLarge   = "too_large"
	ApplyCodeHash       = "hash_mismatch"
	ApplyCodeOutside    = "outside"
	ApplyCodeIsADir     = "is_a_directory"
	ApplyCodeNotADir    = "not_a_directory"
	ApplyCodeFilesystem = "filesystem"
	// ApplyCodeMissingChunk: a chunked file names a chunk the receiver
	// cannot find; send the missing chunks and apply again.
	ApplyCodeMissingChunk = "missing_chunk"
)

func applyErr(code, format string, args ...any) error {
	return &ApplyError{Code: code, Message: fmt.Sprintf(format, args...)}
}

type stagedOp struct {
	StreamOp
	stage string
}

// Apply reads an apply stream and changes dir, a directory inside root, to
// match. It stages every uploaded file first, then checks each op's base
// against what dir holds; any mismatch is a conflict and nothing changes.
// Otherwise each op is committed in turn: a file by one rename, so a reader
// never sees half a file. A write between the check and the commit is not
// detected; the window is the commit's own length.
func Apply(ctx context.Context, root *os.Root, dir string, r io.Reader, opts ApplyOptions) (ApplyResult, error) {
	var res ApplyResult
	if !strings.HasPrefix(opts.StagingDir, StagingPrefix) || strings.Contains(opts.StagingDir, "/") {
		return res, applyErr(ApplyCodeInvalid, "the staging directory must be a %s name", StagingPrefix)
	}
	mkdirAll := opts.MkdirAll
	if mkdirAll == nil {
		mkdirAll = func(root *os.Root, name string) error { return root.MkdirAll(name, 0o755) }
	}
	if err := refuseLinks(root, dir); err != nil {
		return res, err
	}
	if err := mkdirAll(root, dir); err != nil {
		return res, err
	}
	opts.StagingDir = path.Join(dir, opts.StagingDir)
	if err := root.Mkdir(opts.StagingDir, 0o700); err != nil {
		return res, applyErr(ApplyCodeFilesystem, "make the staging directory: %v", err)
	}
	defer func() { _ = root.RemoveAll(opts.StagingDir) }()
	ops, err := stage(ctx, root, r, opts, &res)
	if err != nil {
		return ApplyResult{}, err
	}
	ops, removeDirs, makeDirs := splitDirs(ops)
	// deleted are the targets this stream deletes: a directory they empty
	// may become a file, and a file they remove may become a directory.
	deleted := map[string]bool{}
	links := map[string]bool{}
	for _, op := range ops {
		switch {
		case op.Kind == OpDelete:
			deleted[path.Join(dir, op.Path)] = true
		case op.Type == TypeSymlink:
			links[path.Join(dir, op.Path)] = true
		}
	}
	if err := refusePutsBeneathPuts(ops); err != nil {
		return ApplyResult{}, err
	}
	if err := refuseCaseCollisions(root, opts.StagingDir, ops); err != nil {
		return ApplyResult{}, err
	}
	if opts.ConfineLinks {
		for _, op := range ops {
			if op.Kind == OpPut && op.Type == TypeSymlink && linkClimbsThroughLink(root, dir, op.Path, op.Target, links, deleted) {
				return ApplyResult{}, applyErr(ApplyCodeOutside, "%s links to %q, which climbs out of another link; a sync does not take such links", op.Path, op.Target)
			}
		}
	}
	// emptied are directories a put replaces: the stream deletes every file
	// in them, and what is left (empty subdirectories) is removed before
	// the puts commit.
	emptied := map[string]bool{}
	var replaced []Replaced
	for _, op := range ops {
		target := path.Join(dir, op.Path)
		if err := refuseLinksUnlessDeleted(root, path.Dir(target), deleted); err != nil {
			return ApplyResult{}, err
		}
		isDir := false
		if op.Kind == OpPut {
			if info, err := root.Lstat(target); err == nil && info.IsDir() {
				// A directory replaced by a file: the directory holds no
				// entry of its own, so it counts as absent when this stream
				// deletes every file in it. Checked for a forced put too,
				// which would otherwise fail halfway through the commit.
				if _, err := emptiedDirVersion(root, target, op.Path, deleted); err != nil {
					return ApplyResult{}, err
				}
				emptied[target], isDir = true, true
			}
		}
		if op.Force && opts.Preserve == nil {
			continue
		}
		cur := Absent
		if !isDir {
			e, err := currentEntry(root, target, opts.Cache)
			if err != nil {
				return ApplyResult{}, err
			}
			cur = entryVersion(e)
			if e != nil && op.Kind == OpPut && op.Base == Absent && !op.Force {
				held, err := heldName(root, target)
				if err != nil {
					return ApplyResult{}, err
				}
				if held != target && !deleted[held] {
					return ApplyResult{}, applyErr(ApplyCodeInvalid, "%s and %s have names this filesystem cannot hold apart (letter case or accents); rename one", strings.TrimPrefix(held, dir+"/"), op.Path)
				}
				if held != target {
					// A rename to another letter case: the file found here is
					// the one this stream deletes under its old name.
					e, cur = nil, Absent
				}
			}
			if e != nil && (e.Type == TypeFile || e.Type == TypeSymlink) && cur != op.Version() {
				e.Path = op.Path
				replaced = append(replaced, Replaced{Entry: *e, Now: op.Version()})
			}
		}
		if !op.Force && cur != op.Base {
			res.Conflicts = append(res.Conflicts, Conflict{Path: op.Path, Local: op.Version(), Remote: cur, Base: op.Base})
		}
	}
	if len(res.Conflicts) > 0 {
		return ApplyResult{Conflicts: res.Conflicts}, nil
	}
	if opts.Preserve != nil {
		if err := opts.Preserve(replaced); err != nil {
			return ApplyResult{}, err
		}
	}
	// Deletes go first, so a directory is empty (and pruned) before a file
	// takes its name, and a file is gone before a directory takes its name.
	for _, deletes := range []bool{true, false} {
		if !deletes {
			if err := renameHeldDirs(root, dir, opts.StagingDir, ops, deleted); err != nil {
				return res, err
			}
			for target := range emptied {
				if err := removeEmptyTree(root, target); err != nil {
					return res, err
				}
			}
		}
		for _, op := range ops {
			if (op.Kind == OpDelete) != deletes {
				continue
			}
			if err := commit(root, dir, op, mkdirAll, opts.Chown, &res); err != nil {
				return res, err
			}
		}
	}
	if err := ApplyDirs(root, dir, removeDirs, makeDirs, mkdirAll); err != nil {
		return res, err
	}
	res.Applied = true
	return res, nil
}

// splitDirs takes the directory ops out of a stream's.
func splitDirs(ops []stagedOp) (files []stagedOp, remove, mk []string) {
	for _, op := range ops {
		switch op.Kind {
		case OpRemoveDir:
			remove = append(remove, op.Path)
		case OpMakeDir:
			mk = append(mk, op.Path)
		default:
			files = append(files, op)
		}
	}
	return files, remove, mk
}

// refusePutsBeneathPuts refuses a stream that writes a path and another
// path beneath it. The checks that follow look at the tree as it is, where
// the first path is not there yet: were it a link, the second would be
// written through it, to wherever it points (.git, a reserved directory).
func refusePutsBeneathPuts(ops []stagedOp) error {
	puts := map[string]bool{}
	for _, op := range ops {
		if op.Kind == OpPut {
			puts[op.Path] = true
		}
	}
	for _, op := range ops {
		if op.Kind != OpPut {
			continue
		}
		for parent := path.Dir(op.Path); parent != "." && parent != "/"; parent = path.Dir(parent) {
			if puts[parent] {
				return applyErr(ApplyCodeInvalid, "%s is beneath %s, which the same sync writes as a file or link", op.Path, parent)
			}
		}
	}
	return nil
}

// refuseCaseCollisions refuses a stream that writes two paths differing
// only in letter case (README and readme, or Src/a and src/b) onto a
// filesystem that cannot hold them apart (macOS and Windows by default):
// the second would land on the first, and the next sync would push it over
// the other side's. A path that meets an existing one is already a
// conflict, since its version is not the one the op expects.
func refuseCaseCollisions(root *os.Root, staging string, ops []stagedOp) error {
	seen := map[string]string{}
	var a, b string
	for _, op := range ops {
		if op.Kind != OpPut {
			continue
		}
		for p := op.Path; p != "." && p != "/" && a == ""; p = path.Dir(p) {
			folded := strings.ToLower(p)
			if other, ok := seen[folded]; ok && other != p {
				a, b = other, p
			}
			seen[folded] = p
		}
	}
	if a == "" || !caseInsensitive(root, staging) {
		return nil
	}
	return applyErr(ApplyCodeInvalid, "%s and %s differ only in letter case, which this filesystem cannot hold apart; rename one", a, b)
}

// caseInsensitive reports whether the filesystem holding dir opens a name
// in another letter case as the same file.
func caseInsensitive(root *os.Root, dir string) bool {
	probe := path.Join(dir, "case-probe")
	f, err := root.OpenFile(probe, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return false
	}
	_ = f.Close()
	defer func() { _ = root.Remove(probe) }()
	_, err = root.Lstat(path.Join(dir, "CASE-PROBE"))
	return err == nil
}

// heldName is the name the filesystem holds the existing target under, which
// is another one where letter case or the way an accent is written does not
// tell names apart (macOS and Windows by default).
func heldName(root *os.Root, target string) (string, error) {
	held := "."
	for _, part := range strings.Split(target, "/") {
		name, err := heldPart(root, held, part)
		if err != nil {
			return "", err
		}
		held = path.Join(held, name)
	}
	return held, nil
}

// heldPart is heldName for the entry part of the directory dir.
func heldPart(root *os.Root, dir, part string) (string, error) {
	want, err := root.Lstat(path.Join(dir, part))
	if err != nil {
		return "", applyErr(ApplyCodeFilesystem, "read %s: %v", path.Join(dir, part), err)
	}
	entries, err := fs.ReadDir(root.FS(), dir)
	if err != nil {
		return "", applyErr(ApplyCodeFilesystem, "read %s: %v", dir, err)
	}
	// Two entries can be one file (hard links), so the name must be alike
	// too. Another way to write an accent has no ASCII form.
	name := part // when it is gone since, the commit finds out
	for _, e := range entries {
		if e.Name() == part {
			return part, nil
		}
		alike := strings.EqualFold(e.Name(), part)
		if e.IsDir() != want.IsDir() || !alike && (isASCII(part) || isASCII(e.Name()) || name != part) {
			continue
		}
		if info, err := e.Info(); err == nil && os.SameFile(info, want) {
			name = e.Name()
			if alike {
				return name, nil
			}
		}
	}
	return name, nil
}

// renameHeldDirs gives a directory whose files the stream moves to the same
// name in another letter case that name. The deletes leave it when it also
// holds files a sync skips, and the puts would land in it under its old name,
// which the next sync would take for a rename back.
func renameHeldDirs(root *os.Root, dir, staging string, ops []stagedOp, deleted map[string]bool) error {
	left := map[string]bool{}
	for p := range deleted {
		for p = path.Dir(p); p != "." && p != "/" && !left[p]; p = path.Dir(p) {
			left[p] = true
		}
	}
	if len(left) == 0 || !caseInsensitive(root, staging) {
		return nil
	}
	was := map[string]string{} // the name each directory seen had
	for _, op := range ops {
		if op.Kind != OpPut || !strings.Contains(op.Path, "/") {
			continue
		}
		at, old := dir, dir
		for _, part := range strings.Split(path.Dir(op.Path), "/") {
			next := path.Join(at, part)
			if o, seen := was[next]; seen {
				at, old = next, o
				continue
			}
			if info, err := root.Lstat(next); err != nil || !info.IsDir() {
				break
			}
			held, err := heldPart(root, at, part)
			if err != nil {
				return err
			}
			old = path.Join(old, held)
			if held != part && left[old] {
				if err := root.Rename(path.Join(at, held), next); err != nil {
					return applyErr(ApplyCodeFilesystem, "rename %s: %v", path.Join(at, held), err)
				}
			}
			was[next], at = old, next
		}
	}
	return nil
}

func isASCII(s string) bool {
	return strings.IndexFunc(s, func(r rune) bool { return r > 127 }) < 0
}

// removeEmptyTree removes a directory the deletes emptied of files,
// deepest directories first; a file written there meanwhile stops it.
func removeEmptyTree(root *os.Root, target string) error {
	var dirs []string
	err := fs.WalkDir(root.FS(), target, func(name string, d fs.DirEntry, err error) error {
		switch {
		case errors.Is(err, fs.ErrNotExist) && name == target:
			return fs.SkipAll // pruned with the deletes
		case err != nil:
			return err
		case !d.IsDir():
			return applyErr(ApplyCodeIsADir, "%s gained a file during the sync; run the sync again", name)
		}
		dirs = append(dirs, name)
		return nil
	})
	if err != nil {
		if ae := (*ApplyError)(nil); errors.As(err, &ae) {
			return err
		}
		return applyErr(ApplyCodeFilesystem, "read %s: %v", target, err)
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := root.Remove(dirs[i]); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return applyErr(ApplyCodeFilesystem, "remove %s: %v", dirs[i], err)
		}
	}
	return nil
}

// errNotEmptied stops emptiedDirVersion's walk at the first entry the
// stream does not delete.
var errNotEmptied = errors.New("wsync: the directory keeps an entry")

// emptiedDirVersion is the version a put to p meets at target, a directory:
// Absent when the stream deletes every file and link under it, which leaves
// it empty and pruned before the put commits. A directory that keeps an
// entry the sync does not track (an ignored file) is refused rather than
// reported as a conflict no policy could resolve.
func emptiedDirVersion(root *os.Root, target, p string, deleted map[string]bool) (string, error) {
	err := fs.WalkDir(root.FS(), target, func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !deleted[name] {
			return errNotEmptied
		}
		return nil
	})
	switch {
	case err == nil:
		return Absent, nil
	case errors.Is(err, errNotEmptied):
		return "", applyErr(ApplyCodeIsADir, "%s is a directory holding files the sync does not track; move them to sync the file %s", p, p)
	default:
		return "", applyErr(ApplyCodeFilesystem, "read %s: %v", p, err)
	}
}

// stage reads the stream, writing put files into the staging directory and
// checking their hashes.
func stage(ctx context.Context, root *os.Root, r io.Reader, opts ApplyOptions, res *ApplyResult) ([]stagedOp, error) {
	sr, err := NewStreamReader(r)
	if err != nil {
		return nil, applyErr(ApplyCodeInvalid, "%v", err)
	}
	defer func() { _ = sr.Close() }()
	var ops []stagedOp
	seen := map[string]bool{}
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		op, contents, err := sr.Next()
		if errors.Is(err, io.EOF) {
			return addDeletes(ops, seen, opts)
		}
		if err != nil {
			return nil, applyErr(ApplyCodeInvalid, "%v", err)
		}
		if opts.OnOp != nil {
			if err := opts.OnOp(op); err != nil {
				return nil, err
			}
		}
		if to, ok := opts.Rename[op.Path]; ok {
			if !ValidPath(to) {
				return nil, applyErr(ApplyCodeInvalid, "cannot write %s to %q", op.Path, to)
			}
			op.Path = to
		}
		if base, ok := opts.Expect[op.Path]; ok {
			op.Base, op.Force = base, false
		}
		if opts.ConfineLinks && op.Type == TypeSymlink && !linkStaysInside(op.Path, op.Target) {
			return nil, applyErr(ApplyCodeOutside, "%s links to %q, outside the synced directory", op.Path, op.Target)
		}
		key := op.Path
		if op.isDir() {
			key += "/" // a file deleted, then a directory made in its place
		}
		if seen[key] {
			return nil, applyErr(ApplyCodeInvalid, "%s appears twice in the sync stream", op.Path)
		}
		seen[key] = true
		if opts.Reserved != "" && (op.Path == opts.Reserved || strings.HasPrefix(op.Path, opts.Reserved+"/")) {
			return nil, applyErr(ApplyCodeOutside, "%s is reserved for the image's template state", op.Path)
		}
		if len(ops) >= opts.MaxEntries {
			return nil, applyErr(ApplyCodeTooLarge, "the sync has more than %d changes", opts.MaxEntries)
		}
		s := stagedOp{StreamOp: op}
		if len(op.Chunks) > 0 {
			if op.Size > opts.MaxBytes-res.Bytes {
				return nil, applyErr(ApplyCodeTooLarge, "the sync writes more than %d bytes", opts.MaxBytes)
			}
			res.Bytes += op.Size
			s.stage = path.Join(opts.StagingDir, strconv.Itoa(len(ops)))
			if err := stageChunks(root, s, opts.Chunks); err != nil {
				return nil, err
			}
		} else if contents != nil {
			if op.Size > opts.MaxBytes-res.Bytes {
				return nil, applyErr(ApplyCodeTooLarge, "the sync uploads more than %d bytes", opts.MaxBytes)
			}
			res.Bytes += op.Size
			s.stage = path.Join(opts.StagingDir, strconv.Itoa(len(ops)))
			if err := stageFile(root, s, contents); err != nil {
				return nil, err
			}
		}
		ops = append(ops, s)
	}
}

// addDeletes appends the caller's deletes (ApplyOptions.Deletes) to the
// stream's ops.
func addDeletes(ops []stagedOp, seen map[string]bool, opts ApplyOptions) ([]stagedOp, error) {
	for _, d := range opts.Deletes {
		if d.Kind != OpDelete || !ValidPath(d.Path) {
			return nil, applyErr(ApplyCodeInvalid, "%q is not a delete inside the sync root", d.Path)
		}
		if seen[d.Path] {
			return nil, applyErr(ApplyCodeInvalid, "%s appears twice in the sync stream", d.Path)
		}
		seen[d.Path] = true
		if opts.Reserved != "" && (d.Path == opts.Reserved || strings.HasPrefix(d.Path, opts.Reserved+"/")) {
			return nil, applyErr(ApplyCodeOutside, "%s is reserved for the image's template state", d.Path)
		}
		if len(ops) >= opts.MaxEntries {
			return nil, applyErr(ApplyCodeTooLarge, "the sync has more than %d changes", opts.MaxEntries)
		}
		op := StreamOp{Kind: OpDelete, Path: d.Path, Base: d.Base}
		if base, ok := opts.Expect[d.Path]; ok {
			op.Base = base
		}
		ops = append(ops, stagedOp{StreamOp: op})
	}
	return ops, nil
}

// stageChunks assembles a chunked file from its chunks.
func stageChunks(root *os.Root, op stagedOp, chunks ChunkSource) error {
	if chunks == nil {
		return applyErr(ApplyCodeInvalid, "%s was sent as chunks, which this receiver does not take", op.Path)
	}
	var missing []string
	for _, c := range op.Chunks {
		if _, ok := chunks(c.Hash); !ok {
			missing = append(missing, c.Hash)
		}
	}
	if len(missing) > 0 {
		return applyErr(ApplyCodeMissingChunk, "%s needs %d chunk(s) that have not arrived; run the sync again", op.Path, len(missing))
	}
	pr, pw := io.Pipe()
	go func() {
		for _, c := range op.Chunks {
			data, ok := chunks(c.Hash)
			if !ok || int64(len(data)) != c.Size {
				_ = pw.CloseWithError(applyErr(ApplyCodeMissingChunk, "%s: chunk %s went missing; run the sync again", op.Path, c.Hash))
				return
			}
			if _, err := pw.Write(data); err != nil {
				return
			}
		}
		_ = pw.Close()
	}()
	err := stageFile(root, op, pr)
	_ = pr.Close()
	return err
}

func stageFile(root *os.Root, op stagedOp, contents io.Reader) error {
	f, err := root.OpenFile(op.stage, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return applyErr(ApplyCodeFilesystem, "stage %s: %v", op.Path, err)
	}
	h := sha256.New()
	_, copyErr := io.CopyN(io.MultiWriter(f, h), contents, op.Size)
	if copyErr == nil {
		// Only the executable bit is synced: the rest of the sender's mode
		// (a file nobody can read, one anybody can write) stays there.
		mode := fs.FileMode(0o644)
		if op.Mode&0o111 != 0 {
			mode = 0o755
		}
		copyErr = f.Chmod(mode)
	}
	if err := errors.Join(copyErr, f.Close()); err != nil {
		return applyErr(ApplyCodeFilesystem, "stage %s: %v", op.Path, err)
	}
	if hex.EncodeToString(h.Sum(nil)) != op.Hash {
		return applyErr(ApplyCodeHash, "%s did not arrive as sent (its hash differs); run the sync again", op.Path)
	}
	return nil
}

// entryVersion is what currentEntry found, as Entry.Version names it; a
// directory or special file has a version no op expects.
func entryVersion(e *Entry) string {
	if e == nil || e.Type == TypeFile || e.Type == TypeSymlink {
		return e.Version()
	}
	return e.Type
}

// typeDir and typeOther are what currentEntry reports for entries a sync
// never writes; their versions match no op.
const (
	typeDir   = "d"
	typeOther = "other"
)

// currentEntry is what name holds now, nil when nothing.
func currentEntry(root *os.Root, name string, cache Cache) (*Entry, error) {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		// Missing, or a parent is a file: the path cannot exist.
		return nil, nil
	}
	if err != nil {
		return nil, applyErr(ApplyCodeFilesystem, "read %s: %v", name, err)
	}
	switch mode := info.Mode(); {
	case mode&fs.ModeSymlink != 0:
		target, err := root.Readlink(name)
		if err != nil {
			return nil, applyErr(ApplyCodeFilesystem, "read %s: %v", name, err)
		}
		return &Entry{Path: name, Type: TypeSymlink, Hash: HashLink(target)}, nil
	case mode.IsDir():
		return &Entry{Path: name, Type: typeDir}, nil
	case mode.IsRegular():
		key := statKey(name, info)
		h, ok := "", false
		if cache != nil {
			h, ok = cache.Get(key)
		}
		if !ok {
			if h, err = HashFile(root, name); err != nil {
				return nil, applyErr(ApplyCodeFilesystem, "read %s: %v", name, err)
			}
			if cache != nil {
				cache.Put(key, h)
			}
		}
		return &Entry{Path: name, Type: TypeFile, Mode: uint32(mode.Perm()), Size: info.Size(), Hash: h}, nil
	}
	return &Entry{Path: name, Type: typeOther}, nil
}

// refuseLinks refuses a directory path that passes through a symlink, so a
// link inside the tree cannot redirect a sync's writes. A missing component
// ends the check.
func refuseLinks(root *os.Root, name string) error {
	return refuseLinksUnlessDeleted(root, name, nil)
}

// refuseLinksUnlessDeleted is refuseLinks where a file or link the stream
// deletes ends the check, as a missing component does: it is gone before
// any put commits, and the put makes the directory in its place.
func refuseLinksUnlessDeleted(root *os.Root, name string, deleted map[string]bool) error {
	if name == "." {
		return nil
	}
	parts := strings.Split(name, "/")
	for i := range parts {
		prefix := strings.Join(parts[:i+1], "/")
		info, err := root.Lstat(prefix)
		if err != nil {
			return nil //nolint:nilerr // missing or unreadable: the write that follows reports it
		}
		if !info.IsDir() && deleted[prefix] {
			return nil
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return applyErr(ApplyCodeOutside, "%s is a symlink; a sync does not write through links", prefix)
		}
		if !info.IsDir() {
			return applyErr(ApplyCodeNotADir, "%s is not a directory", prefix)
		}
	}
	return nil
}

func commit(root *os.Root, dir string, op stagedOp, mkdirAll, chown func(*os.Root, string) error, res *ApplyResult) error {
	target := path.Join(dir, op.Path)
	if op.Kind == OpDelete {
		if err := root.Remove(target); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return applyErr(ApplyCodeFilesystem, "remove %s: %v", op.Path, err)
		}
		res.Deleted++
		pruneEmptyParents(root, dir, path.Dir(target))
		return nil
	}
	if err := mkdirAll(root, path.Dir(target)); err != nil {
		return err
	}
	if info, err := root.Lstat(target); err == nil && info.IsDir() {
		return applyErr(ApplyCodeIsADir, "%s is a directory on the sandbox side", op.Path)
	}
	switch op.Type {
	case TypeFile:
		if err := root.Rename(op.stage, target); err != nil {
			return applyErr(ApplyCodeFilesystem, "write %s: %v", op.Path, err)
		}
	case TypeSymlink:
		if err := root.Remove(target); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return applyErr(ApplyCodeFilesystem, "replace %s: %v", op.Path, err)
		}
		if err := root.Symlink(op.Target, target); err != nil {
			return applyErr(ApplyCodeFilesystem, "link %s: %v", op.Path, err)
		}
	}
	if chown != nil {
		if err := chown(root, target); err != nil {
			return applyErr(ApplyCodeFilesystem, "own %s: %v", op.Path, err)
		}
	}
	res.Written++
	return nil
}

// pruneEmptyParents removes directories a delete left empty, up to dir.
func pruneEmptyParents(root *os.Root, dir, name string) {
	for name != dir && name != "." {
		if err := root.Remove(name); err != nil {
			return // not empty, or gone
		}
		name = path.Dir(name)
	}
}

// linkClimbsThroughLink reports whether a link at p (under dir) reaches
// target through another link and then climbs with "..". linkStaysInside
// checks the target as text, but the kernel resolves ".." from where a link
// it passed through points, so a/l1 -> ../.. and l2 -> a/l1/../.. each look
// inside while l2 leaves the tree. Every link the stream writes is itself
// confined, so passing through one without climbing stays inside; links
// the tree already holds count too, unless the stream deletes them.
func linkClimbsThroughLink(root *os.Root, dir, p, target string, links, deleted map[string]bool) bool {
	at := path.Join(dir, path.Dir(p))
	passed := false
	for _, c := range strings.Split(target, "/") {
		switch c {
		case "", ".":
			continue
		case "..":
			if passed {
				return true
			}
			at = path.Dir(at)
			continue
		}
		at = path.Join(at, c)
		if links[at] {
			passed = true
		} else if !deleted[at] {
			if info, err := root.Lstat(at); err == nil && info.Mode()&fs.ModeSymlink != 0 {
				passed = true
			}
		}
	}
	return false
}

// linkStaysInside reports whether a link at p with target resolves inside
// the synced directory without leaving it.
func linkStaysInside(p, target string) bool {
	if path.IsAbs(target) {
		return false
	}
	return fs.ValidPath(path.Join(path.Dir(p), target))
}
