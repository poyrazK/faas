package main

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"os/user"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
)

// Files outside the workspace (ADR-20270101094500). A request with
// Filesystem set names an absolute path anywhere in the guest. os.Root does
// not fit: it refuses the absolute links a root filesystem is full of. What
// keeps guest-init, which is root, from being led somewhere by a link the
// sandboxed code planted is the identity the call runs with: the session's
// user, unless the caller asked for root, as an exec does.

// fileOpAnywhere runs a files operation on absolute paths as the user it
// names.
func (s *sandboxServer) fileOpAnywhere(req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	uid := s.owner
	if req.RunAs == sandboxproto.RunAsRoot {
		uid = -1
	}
	return asFileUser(uid, func() (any, error) { return anywhere(req, call) })
}

//nolint:forbidigo // customer paths anywhere in the guest, opened with the calling user's identity
func anywhere(req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	p := path.Clean(req.Path)
	if p == "/" && req.Op != sandboxproto.OpFileList && req.Op != sandboxproto.OpFileStat {
		return nil, sandboxError(sandboxproto.CodeInvalidRequest, "/ cannot be written, removed or renamed")
	}
	switch req.Op {
	case sandboxproto.OpFileRead:
		f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NONBLOCK, 0)
		if err != nil {
			return nil, anywhereError(p, err)
		}
		defer func() { _ = f.Close() }()
		return sendFile(f, p, req, call)
	case sandboxproto.OpFileWrite:
		return writeAnywhere(p, req, call)
	case sandboxproto.OpFileList:
		return listAnywhere(p, max(req.Depth, 1))
	case sandboxproto.OpFileStat:
		info, err := os.Lstat(p)
		if err != nil {
			return nil, anywhereError(p, err)
		}
		return anywhereInfo(p, info, fileOwners{}), nil
	case sandboxproto.OpFileRemove:
		if _, err := os.Lstat(p); err != nil {
			return nil, anywhereError(p, err)
		}
		remove := os.Remove
		if req.Recursive {
			remove = os.RemoveAll
		}
		if err := remove(p); err != nil {
			return nil, anywhereError(p, err)
		}
		return struct{}{}, nil
	case sandboxproto.OpFileMkdir:
		mode := sandboxDirMode
		if req.Mode != 0 {
			mode = fs.FileMode(req.Mode)
		}
		mkdir := os.Mkdir
		if req.Parents {
			mkdir = os.MkdirAll
		}
		if err := mkdir(p, mode); err != nil {
			return nil, anywhereError(p, err)
		}
		return struct{}{}, nil
	case sandboxproto.OpFileRename:
		to := path.Clean(req.To)
		// os.Rename refuses an existing directory that rename(2) replaces.
		if err := syscall.Rename(p, to); err != nil {
			if errors.Is(err, syscall.EXDEV) {
				return nil, sandboxError(sandboxproto.CodeUnsupported, "%s and %s are on different filesystems; move it with a command", p, to)
			}
			return nil, anywhereError(p, err)
		}
		return struct{}{}, nil
	}
	return nil, sandboxError(sandboxproto.CodeUnsupported, "%s works inside the workspace only", req.Op)
}

//nolint:forbidigo // see anywhere
func writeAnywhere(p string, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	if req.Parents {
		if err := os.MkdirAll(path.Dir(p), sandboxDirMode); err != nil {
			return nil, anywhereError(path.Dir(p), err)
		}
	}
	mode := sandboxFileMode
	if req.Mode != 0 {
		mode = fs.FileMode(req.Mode)
	}
	// O_NONBLOCK: a FIFO nobody reads answers an error instead of holding the
	// call. The check comes before the truncation, so a device is left alone.
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|syscall.O_NONBLOCK, mode)
	if err != nil {
		return nil, anywhereError(p, err)
	}
	info, err := f.Stat()
	if err == nil && !info.Mode().IsRegular() {
		err = sandboxError(sandboxproto.CodeUnsupported, "%s is not a regular file", p)
	}
	if err == nil {
		err = f.Truncate(0)
	}
	if err != nil {
		_ = f.Close()
		return nil, anywhereError(p, err)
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
	return sandboxproto.TransferResult{Bytes: n}, nil
}

// listAnywhere lists dir's entries, depth levels down. A directory the user
// may not read below dir is listed without its entries, and an entry that
// goes away during the walk is left out, as /proc and /tmp need.
func listAnywhere(dir string, depth int) (any, error) {
	info, err := os.Stat(dir) //nolint:forbidigo // see anywhere
	if err != nil {
		return nil, anywhereError(dir, err)
	}
	if !info.IsDir() {
		return nil, sandboxError(sandboxproto.CodeNotADirectory, "%s is not a directory", dir)
	}
	// WalkDir does not follow a link it starts at; its entries keep the
	// caller's path.
	start := dir
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		start = resolved
	}
	out := sandboxproto.FileList{Entries: []sandboxproto.FileInfo{}}
	owners := fileOwners{}
	err = filepath.WalkDir(start, func(name string, entry fs.DirEntry, walkErr error) error {
		if name == start {
			return walkErr
		}
		if walkErr != nil {
			return nil //nolint:nilerr // listed already, or gone
		}
		if len(out.Entries) == sandboxproto.MaxListEntries {
			out.Truncated = true
			return fs.SkipAll
		}
		rel := strings.TrimPrefix(strings.TrimPrefix(name, start), "/")
		info, err := entry.Info()
		if err != nil {
			return nil //nolint:nilerr // gone since the directory was read
		}
		item := anywhereInfo(name, info, owners)
		item.Path = path.Join(dir, rel)
		out.Entries = append(out.Entries, item)
		if entry.IsDir() && strings.Count(rel, "/")+1 >= depth {
			return fs.SkipDir
		}
		return nil
	})
	if err != nil {
		return nil, anywhereError(dir, err)
	}
	return out, nil
}

// anywhereInfo describes the entry at p, with its owner's names.
func anywhereInfo(p string, info fs.FileInfo, owners fileOwners) sandboxproto.FileInfo {
	out := entryInfo(p, info)
	if out.Type == sandboxproto.TypeSymlink {
		out.LinkTarget, _ = os.Readlink(p) //nolint:forbidigo // see anywhere
	}
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		out.Owner = owners.name("u", st.Uid, func(id string) (string, error) {
			u, err := user.LookupId(id)
			if err != nil {
				return "", err
			}
			return u.Username, nil
		})
		out.Group = owners.name("g", st.Gid, func(id string) (string, error) {
			g, err := user.LookupGroupId(id)
			if err != nil {
				return "", err
			}
			return g.Name, nil
		})
	}
	return out
}

// fileOwners keeps the names a listing has looked up in /etc/passwd and
// /etc/group.
type fileOwners map[string]string

// name is id's name, or the number when it has none.
func (o fileOwners) name(kind string, id uint32, lookup func(string) (string, error)) string {
	n := strconv.FormatUint(uint64(id), 10)
	if known, ok := o[kind+n]; ok {
		return known
	}
	found, err := lookup(n)
	if err != nil || found == "" {
		found = n
	}
	o[kind+n] = found
	return found
}

// anywhereError is fileError, plus the refusals only these calls meet.
func anywhereError(name string, err error) error {
	var refusal *sandboxproto.GuestError
	switch {
	case errors.As(err, &refusal):
		return refusal
	case errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.EROFS), errors.Is(err, syscall.EBUSY):
		return sandboxError(sandboxproto.CodePermission, "%s: permission denied", name)
	case errors.Is(err, syscall.ENXIO):
		return sandboxError(sandboxproto.CodeUnsupported, "%s is not a regular file", name)
	case errors.Is(err, syscall.ELOOP), errors.Is(err, syscall.EINVAL), errors.Is(err, syscall.ENAMETOOLONG):
		return sandboxError(sandboxproto.CodeInvalidRequest, "%s: %s", name, rootError(err))
	}
	return fileError(name, err)
}

// rootError is the system's own words, without the path os puts before them.
func rootError(err error) string {
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno.Error()
	}
	return err.Error()
}

// sendFile streams an open file, refusing what is not a regular one.
func sendFile(f *os.File, name string, req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, fileError(name, err)
	}
	if info.IsDir() {
		return nil, sandboxError(sandboxproto.CodeIsADirectory, "%s is a directory", name)
	}
	if !info.Mode().IsRegular() {
		return nil, sandboxError(sandboxproto.CodeUnsupported, "%s is not a regular file", name)
	}
	if req.Op == sandboxproto.OpFileRange {
		return readFileRange(f, info.Size(), req)
	}
	var r io.Reader = f
	if req.MaxBytes > 0 {
		r = io.LimitReader(f, req.MaxBytes)
	}
	n, err := io.Copy(call.Data(), r)
	if err != nil {
		return nil, err
	}
	return sandboxproto.TransferResult{Bytes: n, Truncated: req.MaxBytes > 0 && info.Size() > n}, nil
}
