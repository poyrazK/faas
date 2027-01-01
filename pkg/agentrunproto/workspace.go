package agentrunproto

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// A run's workspace (ADR-20261223080000) is what a follow-up run continues
// from: the working directory, the checkout as the run left it, and the
// harness's session files. When the request asks for it, guest-init sends
// it after the harness has exited, as one tar.gz over workspace frames; the
// follow-up run gets the same archive back on its input drive. Hosts store
// and return the archive without opening it.

// StreamWorkspace is the OutputReceiver stream name of workspace chunks.
const StreamWorkspace = "workspace"

// Top-level directories of a workspace archive.
const (
	WorkspaceWork = "work"
	WorkspaceRepo = "repo"
	WorkspaceHome = "home"
)

// maxWorkspaceHomePaths bounds a request's session paths.
const maxWorkspaceHomePaths = 8

// ReturnKeptOutputsEnv is "1" for a run that continues one that did not
// succeed: it also returns the files in output/ that it leaves as they were,
// because they were never delivered. It is not a request field, which a guest
// from before it would refuse.
const ReturnKeptOutputsEnv = "GREGALE_RETURN_KEPT_OUTPUTS"

// Reasons a run's workspace was not kept.
const (
	WorkspaceTooLarge = "too_large"
	WorkspaceTimeout  = "timeout"
	WorkspaceFailed   = "failed"
)

var (
	// ErrWorkspaceTooLarge means the workspace is past the run's limits.
	ErrWorkspaceTooLarge = errors.New("agentrunproto: workspace exceeds the run's limits")
	// ErrWorkspaceTimeout means the archive was not written in time.
	ErrWorkspaceTimeout = errors.New("agentrunproto: workspace took too long to save")
)

// KeepWorkspace asks the guest for the run's workspace and bounds it.
type KeepWorkspace struct {
	MaxBytes          int64 `json:"max_bytes"`
	MaxExtractedBytes int64 `json:"max_extracted_bytes"`
	MaxEntries        int   `json:"max_entries"`
	// HomePaths are the harness's session files, relative to its home.
	HomePaths []string `json:"home_paths,omitempty"`
}

// Validate checks the bounds and the session paths.
func (k KeepWorkspace) Validate() error {
	if k.MaxBytes < 1 || k.MaxBytes > InputDriveBytes-InputHeaderBytes || k.MaxExtractedBytes < 1 || k.MaxEntries < 1 {
		return fmt.Errorf("%w: workspace limits are out of range", ErrInvalidRequest)
	}
	if len(k.HomePaths) > maxWorkspaceHomePaths {
		return fmt.Errorf("%w: at most %d workspace home paths", ErrInvalidRequest, maxWorkspaceHomePaths)
	}
	for _, p := range k.HomePaths {
		if err := ValidRelativePath(p); err != nil {
			return fmt.Errorf("%w: workspace home path %q: %w", ErrInvalidRequest, p, err)
		}
	}
	return nil
}

// Workspace reports the archive the guest sent before its result, or why it
// sent none. With a Reason the chunks already received are not an archive.
type Workspace struct {
	SHA256 string `json:"sha256,omitempty"`
	Bytes  int64  `json:"bytes,omitempty"`
	// Session: the archive holds harness session files.
	Session bool `json:"session,omitempty"`
	// FromCheckout: the archive holds only what changed since the run's
	// checkout was unpacked.
	FromCheckout bool   `json:"from_checkout,omitempty"`
	Reason       string `json:"reason,omitempty"`
}

func (s Workspace) validate(k *KeepWorkspace) error {
	switch {
	case k == nil:
		return fmt.Errorf("%w: a workspace the request did not ask for", ErrInvalidResult)
	case s.Reason != "":
		if !failureCode.MatchString(s.Reason) {
			return fmt.Errorf("%w: workspace reason %q", ErrInvalidResult, safeText(s.Reason))
		}
		return nil
	case !sha256Digest.MatchString("sha256:"+s.SHA256) || s.Bytes < 1 || s.Bytes > k.MaxBytes:
		return fmt.Errorf("%w: workspace digest or size", ErrInvalidResult)
	}
	return nil
}

// WorkspaceDirs are where a workspace lives in the guest.
type WorkspaceDirs struct {
	Work, Repo, Home string
	// Upper is set when Repo and Home are overlays on a setup image
	// (ADR-20261231150500 §5): the folders that hold what the run itself wrote.
	// A workspace is read there, so the image's packages are not part of it, and
	// restored through the overlays. Those are fresh, so a restore does not
	// empty Repo: that would hide the packages.
	Upper *WorkspaceDirs
}

// Own returns the folders that hold the run's own files and nothing of a setup
// image.
func (d WorkspaceDirs) Own() WorkspaceDirs {
	if d.Upper != nil {
		return *d.Upper
	}
	return d
}

func (d WorkspaceDirs) at(top string) string {
	switch top {
	case WorkspaceWork:
		return d.Work
	case WorkspaceRepo:
		return d.Repo
	case WorkspaceHome:
		return d.Home
	}
	return ""
}

// WriteWorkspace writes the archive to w: regular files, directories and
// symlinks, with their permissions and times. skip names paths of the
// archive to leave out. A name that is not UTF-8 is left out too, as in a
// checkout. It reports whether any session file was written. It
// stops at the limits in k and at deadline.
func WriteWorkspace(w io.Writer, dirs WorkspaceDirs, k KeepWorkspace, skip map[string]bool, deadline time.Time) (session bool, err error) {
	gz, err := gzip.NewWriterLevel(w, gzip.BestSpeed)
	if err != nil {
		return false, err
	}
	dirs = dirs.Own()
	a := &workspaceWriter{tw: tar.NewWriter(gz), limits: k, skip: skip, deadline: deadline}
	if _, err := a.tree(dirs.Work, WorkspaceWork, "."); err != nil {
		return false, err
	}
	if _, err := a.tree(dirs.Repo, WorkspaceRepo, "."); err != nil {
		return false, err
	}
	for _, p := range k.HomePaths {
		files, err := a.tree(dirs.Home, WorkspaceHome, p)
		if err != nil {
			return false, err
		}
		session = session || files > 0
	}
	if err := errors.Join(a.tw.Close(), gz.Close()); err != nil {
		return false, fmt.Errorf("agentrunproto: finish workspace: %w", err)
	}
	return session, nil
}

type workspaceWriter struct {
	tw       *tar.Writer
	limits   KeepWorkspace
	skip     map[string]bool
	deadline time.Time
	entries  int
	bytes    int64
}

// tree archives dir's subtree at start under top, and returns how many
// regular files it wrote. A missing tree is empty. os.Root keeps every read
// inside dir and symlinks are stored, never followed.
func (a *workspaceWriter) tree(dir, top, start string) (files int, err error) {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("agentrunproto: open workspace %s: %w", top, err)
	}
	defer func() { _ = root.Close() }()
	err = fs.WalkDir(root.FS(), start, func(name string, entry fs.DirEntry, walkErr error) error {
		if errors.Is(walkErr, fs.ErrNotExist) {
			return nil // never written, or removed by a process still exiting
		}
		if walkErr != nil {
			return walkErr
		}
		full := path.Join(top, name)
		if name == "." {
			return nil
		}
		if a.skip[full] || !utf8.ValidString(name) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		wrote, err := a.entry(root, name, full)
		if wrote {
			files++
		}
		return err
	})
	if err != nil {
		return files, fmt.Errorf("agentrunproto: archive workspace %s: %w", top, err)
	}
	return files, nil
}

func (a *workspaceWriter) entry(root *os.Root, name, full string) (file bool, err error) {
	if !time.Now().Before(a.deadline) {
		return false, ErrWorkspaceTimeout
	}
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	hdr := &tar.Header{Name: full, Mode: int64(info.Mode().Perm()), ModTime: info.ModTime(), Format: tar.FormatPAX}
	switch {
	case info.IsDir():
		hdr.Typeflag, hdr.Name = tar.TypeDir, full+"/"
	case info.Mode()&fs.ModeSymlink != 0:
		hdr.Typeflag = tar.TypeSymlink
		if hdr.Linkname, err = root.Readlink(name); err != nil {
			return false, err
		}
	case info.Mode().IsRegular():
		hdr.Typeflag, hdr.Size = tar.TypeReg, info.Size()
	default:
		return false, nil // sockets, pipes and devices do not outlive the VM
	}
	a.entries++
	a.bytes += hdr.Size
	if a.entries > a.limits.MaxEntries || a.bytes > a.limits.MaxExtractedBytes {
		return false, ErrWorkspaceTooLarge
	}
	if hdr.Typeflag != tar.TypeReg {
		return false, a.tw.WriteHeader(hdr)
	}
	f, err := root.Open(name)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	if err := a.tw.WriteHeader(hdr); err != nil {
		return false, err
	}
	// The header fixed the size: a file still being written is cut there, or
	// filled with zeros when it shrank.
	_, err = io.CopyN(a.tw, io.MultiReader(&deadlineReader{f, a.deadline}, zeros{}), hdr.Size)
	return true, err
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { clear(p); return len(p), nil }

type deadlineReader struct {
	r        io.Reader
	deadline time.Time
}

func (d *deadlineReader) Read(p []byte) (int, error) {
	if !time.Now().Before(d.deadline) {
		return 0, ErrWorkspaceTimeout
	}
	return d.r.Read(p)
}

// ExtractWorkspace unpacks a workspace archive into dirs, giving everything
// it creates to uid. It replaces the working directory and the checkout: what
// the image ships there and the earlier run deleted stays deleted, but for a
// setup's packages, which come back. Writes stay inside each directory
// (os.Root); entry count and unpacked bytes are bounded by c. It stops at
// deadline. With c.Layers the archive is that many, each applied over the ones
// before it (ADR-20261224211500). With c.CheckoutBytes the checkout stays: it
// was just unpacked, and the archives change it.
func ExtractWorkspace(archive io.Reader, dirs WorkspaceDirs, uid int, c Checkout, deadline time.Time) error {
	in := bufio.NewReader(&deadlineReader{archive, deadline})
	gz, err := gzip.NewReader(in)
	if err != nil {
		return fmt.Errorf("agentrunproto: workspace is not gzip: %w", err)
	}
	defer func() { _ = gz.Close() }()
	replaced := []string{dirs.Work, dirs.Repo}
	if dirs.Upper != nil || c.CheckoutBytes > 0 {
		replaced = replaced[:1]
	}
	for _, dir := range replaced {
		if err := emptyDir(dir); err != nil {
			return fmt.Errorf("agentrunproto: empty %s: %w", dir, err)
		}
	}
	x := &workspaceReader{dirs: dirs, uid: uid, roots: map[string]*os.Root{}, limits: c, made: map[string]madeDir{}}
	defer x.close()
	layers := 0
	for ; err == nil; err = gz.Reset(in) {
		gz.Multistream(false)
		if layers++; layers > max(c.Layers, 1) {
			break
		}
		if err := x.layer(gz); err != nil {
			return err
		}
	}
	if err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("agentrunproto: read workspace: %w", err)
	}
	if layers != max(c.Layers, 1) {
		return fmt.Errorf("%w: the drive does not hold %d archives", ErrInputDrive, max(c.Layers, 1))
	}
	if c.CheckoutBytes > 0 && !x.overCheckout {
		return fmt.Errorf("%w: the archives do not start from the checkout", ErrInputDrive)
	}
	return x.finish()
}

// layer applies one archive. The limits hold for each: a later one replaces
// what earlier ones left. Removals count on their own, since they may come on
// top of as many new entries.
func (x *workspaceReader) layer(archive io.Reader) error {
	x.tr, x.bytes = tar.NewReader(archive), 0
	for entries, removed := 0, 0; ; {
		hdr, err := x.tr.Next()
		if errors.Is(err, io.EOF) {
			_, err := io.Copy(io.Discard, archive) // up to the next archive
			return err
		}
		if err != nil {
			return fmt.Errorf("agentrunproto: read workspace: %w", err)
		}
		if hdr.PAXRecords[checkoutRecord] != "" {
			if x.limits.CheckoutBytes == 0 {
				return fmt.Errorf("%w: the archive needs the checkout it starts from", ErrInputDrive)
			}
			x.overCheckout = true
			continue
		}
		if hdr.PAXRecords[removedRecord] != "" {
			removed++
		} else {
			entries++
		}
		if max(entries, removed) > x.limits.MaxEntries {
			return fmt.Errorf("%w: more than %d entries", ErrWorkspaceTooLarge, x.limits.MaxEntries)
		}
		if err := x.entry(hdr); err != nil {
			return fmt.Errorf("agentrunproto: restore workspace: %w", err)
		}
	}
}

// emptyDir removes what dir holds, and not dir itself. A missing dir is empty.
func emptyDir(dir string) error {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	d, err := root.Open(".")
	if err != nil {
		return err
	}
	names, err := d.Readdirnames(-1)
	_ = d.Close()
	if err != nil {
		return err
	}
	for _, name := range names {
		if err := root.RemoveAll(name); err != nil {
			return err
		}
	}
	return nil
}

type workspaceReader struct {
	tr     *tar.Reader
	dirs   WorkspaceDirs
	uid    int
	roots  map[string]*os.Root
	limits Checkout
	bytes  int64
	// overCheckout: an archive said it changes the checkout.
	overCheckout bool
	// made are the directories to finish last, by archive path: writing into
	// one changes its time, and its mode may forbid writes.
	made map[string]madeDir
}

type madeDir struct {
	root *os.Root
	name string
	hdr  *tar.Header
}

func (x *workspaceReader) close() {
	for _, r := range x.roots {
		_ = r.Close()
	}
}

func (x *workspaceReader) root(top string) (*os.Root, error) {
	if r := x.roots[top]; r != nil {
		return r, nil
	}
	dir := x.dirs.at(top)
	if dir == "" {
		return nil, fmt.Errorf("unknown directory %q", top)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	if err := os.Lchown(dir, x.uid, x.uid); err != nil {
		return nil, err
	}
	r, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	x.roots[top] = r
	return r, nil
}

func (x *workspaceReader) entry(hdr *tar.Header) error {
	if !utf8.ValidString(hdr.Name) {
		return nil // an older guest archived it; nothing can open it by name here
	}
	top, name, _ := strings.Cut(strings.TrimSuffix(hdr.Name, "/"), "/")
	if name == "" || !fs.ValidPath(name) {
		return fmt.Errorf("invalid path %q", hdr.Name)
	}
	root, err := x.root(top)
	if err != nil {
		return err
	}
	if hdr.PAXRecords[removedRecord] != "" {
		return x.removeEntry(root, top, name)
	}
	if x.dirs.Upper != nil {
		if err := makeWay(root, name, hdr.Typeflag == tar.TypeDir); err != nil {
			return err
		}
	}
	if err := x.mkdirAll(root, path.Dir(name)); err != nil {
		return err
	}
	switch hdr.Typeflag {
	case tar.TypeDir:
		x.made[path.Join(top, name)] = madeDir{root, name, hdr}
		return x.mkdirAll(root, name)
	case tar.TypeSymlink:
		if err := root.RemoveAll(name); err != nil { // the image may ship one
			return err
		}
		if err := root.Symlink(hdr.Linkname, name); err != nil {
			return err
		}
		return root.Lchown(name, x.uid, x.uid)
	case tar.TypeReg:
		return x.file(root, name, hdr)
	}
	return nil
}

func (x *workspaceReader) file(root *os.Root, name string, hdr *tar.Header) error {
	if x.bytes += hdr.Size; hdr.Size < 0 || x.bytes > x.limits.MaxExtractedBytes {
		return fmt.Errorf("%w: more than %d bytes", ErrWorkspaceTooLarge, x.limits.MaxExtractedBytes)
	}
	if err := root.RemoveAll(name); err != nil { // never write through what the image ships
		return err
	}
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.CopyN(f, x.tr, hdr.Size)
	if err := errors.Join(copyErr, f.Close()); err != nil {
		return err
	}
	return x.meta(root, name, hdr)
}

func (x *workspaceReader) meta(root *os.Root, name string, hdr *tar.Header) error {
	return errors.Join(root.Lchown(name, x.uid, x.uid), root.Chmod(name, fs.FileMode(hdr.Mode)&fs.ModePerm),
		root.Chtimes(name, hdr.ModTime, hdr.ModTime))
}

// mkdirAll creates name and its parents, each owned by uid.
func (x *workspaceReader) mkdirAll(root *os.Root, name string) error {
	if name == "." {
		return nil
	}
	if info, err := root.Stat(name); err == nil {
		if !info.IsDir() {
			return fmt.Errorf("%s is not a directory", filepath.ToSlash(name))
		}
		return nil
	}
	if err := x.mkdirAll(root, path.Dir(name)); err != nil {
		return err
	}
	if err := root.Mkdir(name, 0o755); err != nil {
		return err
	}
	return root.Lchown(name, x.uid, x.uid)
}

// finish sets the directories' modes and times, deepest first.
func (x *workspaceReader) finish() error {
	names := slices.Sorted(maps.Keys(x.made))
	for _, name := range slices.Backward(names) {
		d := x.made[name]
		if err := x.meta(d.root, d.name, d.hdr); err != nil {
			return fmt.Errorf("agentrunproto: restore workspace directory %s: %w", d.name, err)
		}
	}
	return nil
}

// sendWorkspace streams what save writes as workspace frames and reports
// it. Only a broken connection is an error: a workspace that cannot be
// saved never changes how the run ended.
func sendWorkspace(ctx context.Context, w *frameWriter, k KeepWorkspace, save func(io.Writer) (bool, error)) (*Workspace, error) {
	out := &workspaceStream{ctx: ctx, w: w, max: k.MaxBytes, hash: sha256.New(), buf: make([]byte, 0, workspaceChunkBytes)}
	session, err := save(out)
	if err == nil {
		err = out.flush()
	}
	switch {
	case out.sendErr != nil:
		return nil, fmt.Errorf("send workspace: %w", out.sendErr)
	case errors.Is(err, ErrWorkspaceTooLarge):
		return &Workspace{Reason: WorkspaceTooLarge}, nil
	case errors.Is(err, ErrWorkspaceTimeout):
		return &Workspace{Reason: WorkspaceTimeout}, nil
	case err != nil || out.sent == 0:
		//nolint:nilerr // reported as the reason: failing to save never fails the run.
		return &Workspace{Reason: WorkspaceFailed}, nil
	}
	return &Workspace{SHA256: hex.EncodeToString(out.hash.Sum(nil)), Bytes: out.sent, Session: session}, nil
}

// workspaceChunkBytes is one workspace frame.
const workspaceChunkBytes = 512 << 10

type hasher interface {
	io.Writer
	Sum([]byte) []byte
}

type workspaceStream struct {
	ctx       context.Context
	w         *frameWriter
	hash      hasher
	buf       []byte
	sent, max int64
	sendErr   error
}

func (s *workspaceStream) Write(p []byte) (int, error) {
	n := len(p)
	if s.sent+int64(len(s.buf))+int64(n) > s.max {
		return 0, ErrWorkspaceTooLarge
	}
	for len(p) > 0 {
		take := min(len(p), cap(s.buf)-len(s.buf))
		s.buf, p = append(s.buf, p[:take]...), p[take:]
		if len(s.buf) == cap(s.buf) {
			if err := s.flush(); err != nil {
				return 0, err
			}
		}
	}
	return n, nil
}

func (s *workspaceStream) flush() error {
	if len(s.buf) == 0 {
		return nil
	}
	if s.sendErr = s.w.write(s.ctx, FrameWorkspace, s.buf); s.sendErr != nil {
		return s.sendErr
	}
	_, _ = s.hash.Write(s.buf)
	s.sent += int64(len(s.buf))
	s.buf = s.buf[:0]
	return nil
}

// WorkspaceImageKey is the storage key of a run's kept workspace, an input
// image of its own.
func WorkspaceImageKey(accountID, runID string) string {
	return InputKeyPrefix + "workspaces/" + accountID + "/" + runID + ".img"
}

// WorkspaceChangesKey is the storage key of a kept workspace that holds only
// what changed since the run's commit. It is next to the run's checkpoints, and
// like them not under InputKeyPrefix: the image made from it, at
// WorkspaceImageKey, is.
func WorkspaceChangesKey(accountID, runID string) string {
	return "agents/checkpoints/" + accountID + "/" + runID + "/workspace.tar.gz"
}

// ValidWorkspaceKey reports whether key names one of the account's kept
// workspaces and nothing else.
func ValidWorkspaceKey(key, accountID string) bool {
	rest, ok := strings.CutPrefix(key, InputKeyPrefix+"workspaces/"+accountID+"/")
	id, isImage := strings.CutSuffix(rest, ".img")
	return ok && accountID != "" && !strings.Contains(accountID, "/") && isImage && uuidShape.MatchString(id)
}

// CheckpointKey is the storage key of one checkpoint's archive. It is not
// under InputKeyPrefix: no VM can be given a checkpoint on its own.
func CheckpointKey(accountID, runID string, attempt, step int) string {
	return "agents/checkpoints/" + accountID + "/" + runID + "/" + strconv.Itoa(attempt) + "/" + strconv.Itoa(step) + ".tar.gz"
}

// RewindImageKey is the storage key of the input image that takes a run back
// to step: the archives of its checkpoints up to there.
func RewindImageKey(accountID, runID string, step int) string {
	return InputKeyPrefix + "rewinds/" + accountID + "/" + runID + "/" + strconv.Itoa(step) + ".img"
}

// ValidRewindKey reports whether key names one of the account's rewind
// images and nothing else.
func ValidRewindKey(key, accountID string) bool {
	rest, ok := strings.CutPrefix(key, InputKeyPrefix+"rewinds/"+accountID+"/")
	id, file, _ := strings.Cut(rest, "/")
	digits, isImage := strings.CutSuffix(file, ".img")
	step, err := strconv.Atoi(digits)
	return ok && accountID != "" && !strings.Contains(accountID, "/") && isImage && uuidShape.MatchString(id) &&
		err == nil && step >= 0 && strconv.Itoa(step) == digits
}

// ValidInputKey reports whether key is what the run's input drive may hold:
// one of the account's checkouts for a run with a checkout, one of its kept
// workspaces for a run that continues another, one of its rewind images for
// one that goes back to a step, and nothing otherwise.
func (r Request) ValidInputKey(key, accountID string) bool {
	switch {
	case r.Checkout != nil:
		return ValidInputKey(key, accountID)
	case r.Restore != nil && r.Restore.Layers > 0:
		return ValidRewindKey(key, accountID)
	case r.Restore != nil:
		return ValidWorkspaceKey(key, accountID)
	}
	return key == ""
}
