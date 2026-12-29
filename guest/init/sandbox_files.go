package main

import (
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// sandboxFileMode is a file the files API creates without a mode.
const sandboxFileMode fs.FileMode = 0o644

// sandboxDirMode is a directory the files API or an archive creates.
const sandboxDirMode fs.FileMode = 0o755

// openWorkspace opens the workspace root and resolves p in it.
func (s *sandboxServer) openWorkspace(field, p string) (*os.Root, string, error) {
	rel, ok := sandboxproto.WorkspacePath(s.workspace, p)
	if !ok {
		return nil, "", sandboxError(sandboxproto.CodeOutsideWorkspace, "%s %q is outside %s", field, p, s.workspace)
	}
	root, err := os.OpenRoot(s.workspace)
	if err != nil {
		return nil, "", &sandboxproto.GuestError{Code: sandboxproto.CodeInternal, Message: "the workspace is unavailable"}
	}
	return root, rel, nil
}

// openArea opens an archive operation's area: the workspace, the browser
// profile's staging area or the browser recording's segments, each made
// owned by the session's user under a root-owned parent.
func (s *sandboxServer) openArea(req sandboxproto.Request) (*os.Root, string, error) {
	var dir, name string
	switch req.Area {
	case sandboxproto.AreaBrowserProfile:
		dir, name = s.profileArea, "browser profile"
	case sandboxproto.AreaBrowserRecording:
		dir, name = s.recordingArea, "browser recording"
	default:
		root, rel, err := s.openWorkspace("path", req.Path)
		if err != nil || s.workspaceArchiveExclude == "" {
			return root, rel, err
		}
		if archiveExcludes(s.workspaceArchiveExclude, rel) {
			_ = root.Close()
			return nil, "", sandboxError(sandboxproto.CodeOutsideWorkspace, "path %q is reserved for template state", req.Path)
		}
		if err := refuseWorkspaceSymlinks(root, rel, "archive"); err != nil {
			_ = root.Close()
			return nil, "", err
		}
		return root, rel, nil
	}
	rel, ok := sandboxproto.WorkspacePath(dir, req.Path)
	if !ok {
		return nil, "", sandboxError(sandboxproto.CodeOutsideWorkspace, "path %q is outside the %s area", req.Path, name)
	}
	unavailable := &sandboxproto.GuestError{Code: sandboxproto.CodeInternal, Message: "the " + name + " area is unavailable"}
	if err := s.ensureArea(dir); err != nil {
		return nil, "", unavailable
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, "", unavailable
	}
	return root, rel, nil
}

// ensureBrowserAreas makes the browser areas at boot. gregale-browser runs as
// the session's user and writes into them: a recording's segments
// (ADR-20261201081510 §4), and a profile save's copy (ADR-20261128180713
// §2), which a new profile with nothing loaded into it would otherwise have
// no area for. Without one it records or saves nothing and says so.
func (s *sandboxServer) ensureBrowserAreas(log *slog.Logger) {
	for _, area := range []struct{ dir, what string }{
		{s.recordingArea, "browser recording"},
		{s.profileArea, "browser profile"},
	} {
		if err := s.ensureArea(area.dir); err != nil {
			log.Warn("sandbox: "+area.what+" area unavailable", "err", err)
		}
	}
}

// ensureArea makes dir, a guest-init area under root-owned /run/faas, a
// directory (never a link) owned by the session's user.
func (s *sandboxServer) ensureArea(dir string) error {
	//nolint:forbidigo // a fixed guest path guest-init owns
	if err := os.MkdirAll(path.Dir(dir), 0o755); err != nil {
		return err
	}
	//nolint:forbidigo // a fixed guest path guest-init owns
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	//nolint:forbidigo // a fixed guest path guest-init owns
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return errors.New("not a directory")
	}
	if s.owner >= 0 {
		//nolint:forbidigo // a fixed guest path guest-init owns
		return os.Lchown(dir, s.owner, s.owner)
	}
	return nil
}

// fileOp runs a files operation.
func (s *sandboxServer) fileOp(req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	root, rel, err := s.openWorkspace("path", req.Path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	switch req.Op {
	case sandboxproto.OpFileRead, sandboxproto.OpFileRange:
		return s.fileRead(root, rel, req, call)
	case sandboxproto.OpFileWrite:
		return s.fileWrite(root, rel, req, call)
	case sandboxproto.OpFileList:
		return s.fileList(root, rel, req.Depth)
	case sandboxproto.OpFileStat:
		info, err := root.Lstat(rel)
		if err != nil {
			return nil, fileError(rel, err)
		}
		return s.fileInfo(root, rel, info), nil
	case sandboxproto.OpFileRemove:
		return s.fileRemove(root, rel, req.Recursive)
	case sandboxproto.OpFileMkdir:
		return s.fileMkdir(root, rel, req)
	case sandboxproto.OpFileRename:
		to, ok := sandboxproto.WorkspacePath(s.workspace, req.To)
		if !ok || to == "." || rel == "." {
			return nil, sandboxError(sandboxproto.CodeOutsideWorkspace, "a rename stays inside %s and leaves its root in place", s.workspace)
		}
		if err := renameInRoot(root, rel, to); err != nil {
			return nil, err
		}
		return struct{}{}, nil
	}
	return nil, sandboxError(sandboxproto.CodeUnsupported, "%s is not a files operation", req.Op)
}

// renameInRoot renames from to to as rename(2) does: a directory takes the
// place of an empty one, which a folder mount relies on (ADR-20261225190000).
// os.Root.Rename refuses every existing directory. The parents are opened
// through root, so a link cannot lead either name out of it.
func renameInRoot(root *os.Root, from, to string) error {
	open := func(name string) (*os.File, error) {
		f, err := root.OpenFile(path.Dir(name), os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return nil, fileError(name, err)
		}
		return f, nil
	}
	fromDir, err := open(from)
	if err != nil {
		return err
	}
	defer func() { _ = fromDir.Close() }()
	toDir, err := open(to)
	if err != nil {
		return err
	}
	defer func() { _ = toDir.Close() }()
	err = unix.Renameat(int(fromDir.Fd()), path.Base(from), int(toDir.Fd()), path.Base(to)) //nolint:gosec // file descriptors are small
	switch {
	case err == nil:
		return nil
	// POSIX lets a filesystem answer either for a directory with entries.
	case errors.Is(err, unix.ENOTEMPTY), errors.Is(err, unix.EEXIST):
		return sandboxError(sandboxproto.CodeNotEmpty, "%s is not empty", to)
	case errors.Is(err, unix.EISDIR):
		return sandboxError(sandboxproto.CodeExists, "%s already exists", to)
	}
	return fileError(from, err)
}

// fileRead opens once so metadata and bytes refer to the same file even
// during rotation. O_NONBLOCK lets us reject a FIFO without waiting on it.
func (s *sandboxServer) fileRead(root *os.Root, rel string, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	f, err := root.OpenFile(rel, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, fileError(rel, err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, fileError(rel, err)
	}
	if info.IsDir() {
		return nil, sandboxError(sandboxproto.CodeIsADirectory, "%s is a directory", rel)
	}
	if !info.Mode().IsRegular() {
		return nil, sandboxError(sandboxproto.CodeUnsupported, "%s is not a regular file", rel)
	}
	if req.Op == sandboxproto.OpFileRange {
		return readFileRange(f, info.Size(), req)
	}
	maxBytes := req.MaxBytes
	var r io.Reader = f
	if maxBytes > 0 {
		r = io.LimitReader(f, maxBytes)
	}
	n, err := io.Copy(call.Data(), r)
	if err != nil {
		return nil, err
	}
	return sandboxproto.TransferResult{Bytes: n, Truncated: maxBytes > 0 && info.Size() > n}, nil
}

// readFileRange reads only the selected bytes. Appends after Stat are left
// for the next call. A concurrent truncation must not silently skip bytes.
func readFileRange(f *os.File, size int64, req sandboxproto.Request) (sandboxproto.FileRange, error) {
	start := req.Offset
	if req.Tail {
		start = max(0, size-req.MaxBytes)
	}
	if start > size {
		return sandboxproto.FileRange{}, sandboxError(sandboxproto.CodeInvalidRequest, "offset exceeds the current file size of %d bytes", size)
	}
	data := make([]byte, min(req.MaxBytes, size-start))
	if _, err := f.ReadAt(data, start); err != nil {
		if errors.Is(err, io.EOF) {
			return sandboxproto.FileRange{}, sandboxError(sandboxproto.CodeInvalidRequest, "file shrank during the read; check the offset and retry")
		}
		return sandboxproto.FileRange{}, fileError(req.Path, err)
	}
	return sandboxproto.FileRange{Offset: start, NextOffset: start + int64(len(data)), Size: size, Data: data}, nil
}

// fileWrite replaces a file with the uploaded contents. With parents, the
// missing directories above it are created.
func (s *sandboxServer) fileWrite(root *os.Root, rel string, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	if rel == "." {
		return nil, sandboxError(sandboxproto.CodeIsADirectory, "the workspace root is a directory")
	}
	if req.Parents {
		if err := s.mkdirAll(root, path.Dir(rel)); err != nil {
			return nil, err
		}
	}
	mode := sandboxFileMode
	if req.Mode != 0 {
		mode = fs.FileMode(req.Mode)
	}
	f, err := root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
	if err != nil {
		return nil, fileError(rel, err)
	}
	limit := int64(sandboxproto.MaxWriteBytes)
	if req.MaxBytes > 0 {
		limit = req.MaxBytes
	}
	n, err := call.ReadUpload(f, limit)
	if closeErr := f.Close(); err == nil && closeErr != nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	if err := s.chown(root, rel); err != nil {
		return nil, fileError(rel, err)
	}
	return sandboxproto.TransferResult{Bytes: n}, nil
}

// fileList lists rel's entries, depth levels down (one when unset). Links
// are listed, never followed.
func (s *sandboxServer) fileList(root *os.Root, rel string, depth int) (any, error) {
	info, err := root.Stat(rel)
	if err != nil {
		return nil, fileError(rel, err)
	}
	if !info.IsDir() {
		return nil, sandboxError(sandboxproto.CodeNotADirectory, "%s is not a directory", rel)
	}
	if depth == 0 {
		depth = 1
	}
	out := sandboxproto.FileList{Entries: []sandboxproto.FileInfo{}}
	base := strings.Count(rel, "/") + 1
	if rel == "." {
		base = 0
	}
	err = fs.WalkDir(root.FS(), rel, func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if name == rel {
			return nil
		}
		level := strings.Count(name, "/") + 1 - base
		if len(out.Entries) == sandboxproto.MaxListEntries {
			out.Truncated = true
			return fs.SkipAll
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		out.Entries = append(out.Entries, s.fileInfo(root, name, info))
		if entry.IsDir() && level >= depth {
			return fs.SkipDir
		}
		return nil
	})
	if err != nil {
		return nil, fileError(rel, err)
	}
	return out, nil
}

func (s *sandboxServer) fileInfo(root *os.Root, name string, info fs.FileInfo) sandboxproto.FileInfo {
	out := sandboxproto.FileInfo{Path: name, Size: info.Size(), Mode: uint32(info.Mode().Perm()), ModUnixMs: info.ModTime().UnixMilli()}
	switch mode := info.Mode(); {
	case mode.IsRegular():
		out.Type = sandboxproto.TypeFile
	case mode.IsDir():
		out.Type = sandboxproto.TypeDir
	case mode&fs.ModeSymlink != 0:
		out.Type = sandboxproto.TypeSymlink
		out.LinkTarget, _ = root.Readlink(name)
	default:
		out.Type = sandboxproto.TypeOther
	}
	return out
}

func (s *sandboxServer) fileRemove(root *os.Root, rel string, recursive bool) (any, error) {
	if rel == "." {
		return nil, sandboxError(sandboxproto.CodeInvalidRequest, "the workspace root cannot be removed")
	}
	if _, err := root.Lstat(rel); err != nil {
		return nil, fileError(rel, err)
	}
	remove := root.Remove
	if recursive {
		remove = root.RemoveAll
	}
	if err := remove(rel); err != nil {
		return nil, fileError(rel, err)
	}
	return struct{}{}, nil
}

func (s *sandboxServer) fileMkdir(root *os.Root, rel string, req sandboxproto.Request) (any, error) {
	if req.Parents {
		if err := s.mkdirAll(root, rel); err != nil {
			return nil, err
		}
		return struct{}{}, nil
	}
	mode := sandboxDirMode
	if req.Mode != 0 {
		mode = fs.FileMode(req.Mode)
	}
	if err := root.Mkdir(rel, mode); err != nil {
		return nil, fileError(rel, err)
	}
	if err := s.chown(root, rel); err != nil {
		return nil, fileError(rel, err)
	}
	return struct{}{}, nil
}

// mkdirAll creates rel and its missing parents, each owned like the files
// the API writes.
func (s *sandboxServer) mkdirAll(root *os.Root, rel string) error {
	if rel == "." {
		return nil
	}
	parts := strings.Split(rel, "/")
	for i := range parts {
		name := strings.Join(parts[:i+1], "/")
		info, err := root.Stat(name)
		if err == nil {
			if !info.IsDir() {
				return sandboxError(sandboxproto.CodeNotADirectory, "%s is not a directory", name)
			}
			continue
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return fileError(name, err)
		}
		if err := root.Mkdir(name, sandboxDirMode); err != nil && !errors.Is(err, fs.ErrExist) {
			return fileError(name, err)
		}
		if err := s.chown(root, name); err != nil {
			return fileError(name, err)
		}
	}
	return nil
}

// chown gives name to the session's user, so commands that run as the user
// can change what the files API wrote.
func (s *sandboxServer) chown(root *os.Root, name string) error {
	if s.owner < 0 {
		return nil
	}
	return root.Lchown(name, s.owner, s.owner)
}
