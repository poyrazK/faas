package main

// Workspace persist and hydrate (ADR-20261027090013 §3): a directory of the
// workspace as one tar.gz stream, made and unpacked inside the guest. Links
// are stored and restored as links, never followed; other special files are
// skipped. Extraction stays inside its directory (os.Root) and is bounded in
// entries and unpacked bytes.

import (
	"archive/tar"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"strings"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
	"github.com/onebox-faas/faas/pkg/wsync"
)

// An image can declare the name of one top-level workspace directory for
// runtime state that stays on the volume but out of workspace archives.
const sandboxWorkspaceArchiveExcludeFile = "/etc/faas/workspace-archive-exclude"

func readWorkspaceArchiveExclude() (string, error) {
	//nolint:forbidigo // fixed path in the template image
	data, err := os.ReadFile(sandboxWorkspaceArchiveExcludeFile)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	name := strings.TrimSpace(string(data))
	if !fs.ValidPath(name) || name == "." || strings.ContainsAny(name, "/\x00") {
		return "", fmt.Errorf("%s must name one top-level workspace directory", sandboxWorkspaceArchiveExcludeFile)
	}
	return name, nil
}

func archiveExcludes(exclude, name string) bool {
	return exclude != "" && (name == exclude || strings.HasPrefix(name, exclude+"/"))
}

// An archive may store symlinks, but following one while selecting its
// source or writing a file could bypass the template state exclusion.
func refuseWorkspaceSymlinks(root *os.Root, name, operation string) error {
	prefix := "."
	for part := range strings.SplitSeq(name, "/") {
		prefix = path.Join(prefix, part)
		info, err := root.Lstat(prefix)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return fileError(prefix, err)
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return sandboxError(sandboxproto.CodeOutsideWorkspace, "%s path %q traverses a symlink", operation, prefix)
		}
	}
	return nil
}

// archiveGzipLevel trades a slightly larger archive for speed: on CSV text
// level 3 is about twice as fast as the default in a guest and 6% larger
// (ADR-20261218142233, as built slice 2).
const archiveGzipLevel = 3

// archiveCreate streams rel as a tar.gz of at most req.MaxBytes.
func (s *sandboxServer) archiveCreate(req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	root, rel, err := s.openArea(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	if info, err := root.Stat(rel); err != nil {
		return nil, fileError(rel, err)
	} else if !info.IsDir() {
		return nil, sandboxError(sandboxproto.CodeNotADirectory, "%s is not a directory", rel)
	}
	sum := sha256.New()
	out := &cappedWriter{w: io.MultiWriter(call.Data(), sum), max: req.MaxBytes}
	gz, err := gzip.NewWriterLevel(out, archiveGzipLevel)
	if err != nil {
		return nil, err
	}
	tw := tar.NewWriter(gz)
	entries := 0
	var unpackedBytes int64
	exclude := ""
	if req.Area == "" && rel == "." {
		exclude = s.workspaceArchiveExclude
	}
	walkErr := fs.WalkDir(root.FS(), rel, func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if name == rel {
			return nil
		}
		if archiveExcludes(exclude, name) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() && req.Area == "" && wsync.IsSyncState(name) {
			// A workspace sync's staging directory or chunk store: transient
			// state, not workspace content (ADR-20261218140941).
			return fs.SkipDir
		}
		size, archived, err := s.archiveEntry(root, tw, rel, name, entry)
		if archived {
			entries++
			unpackedBytes += size
		}
		return err
	})
	if err := errors.Join(walkErr, tw.Close(), gz.Close()); err != nil {
		if out.over {
			return nil, sandboxError(sandboxproto.CodeTooLarge, "the archive is over %d bytes", req.MaxBytes)
		}
		return nil, fileError(rel, err)
	}
	result := sandboxproto.ArchiveResult{Bytes: out.n, Entries: entries, SHA256: hex.EncodeToString(sum.Sum(nil))}
	if req.IncludeUnpackedBytes {
		result.UnpackedBytes = &unpackedBytes
	}
	return result, nil
}

// archiveEntry writes one entry, named relative to the archived directory.
func (s *sandboxServer) archiveEntry(root *os.Root, tw *tar.Writer, base, name string, entry fs.DirEntry) (int64, bool, error) {
	info, err := entry.Info()
	if err != nil {
		return 0, false, err
	}
	link := ""
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		if link, err = root.Readlink(name); err != nil {
			return 0, false, err
		}
	case !info.IsDir() && !info.Mode().IsRegular():
		return 0, false, nil
	}
	hdr, err := tar.FileInfoHeader(info, link)
	if err != nil {
		return 0, false, err
	}
	hdr.Name = strings.TrimPrefix(strings.TrimPrefix(name, base), "/")
	if base == "." {
		hdr.Name = name
	}
	if info.IsDir() {
		hdr.Name += "/"
	}
	hdr.Uname, hdr.Gname, hdr.Uid, hdr.Gid = "", "", 0, 0
	if err := tw.WriteHeader(hdr); err != nil {
		return 0, false, err
	}
	if !info.Mode().IsRegular() {
		return 0, true, nil
	}
	f, err := root.Open(name)
	if err != nil {
		return 0, false, err
	}
	defer func() { _ = f.Close() }()
	size, err := io.CopyN(tw, f, hdr.Size)
	return size, true, err
}

// cappedWriter fails once more than max bytes pass through it.
type cappedWriter struct {
	w    io.Writer
	max  int64
	n    int64
	over bool
}

func (c *cappedWriter) Write(p []byte) (int, error) {
	if c.n+int64(len(p)) > c.max {
		c.over = true
		return 0, errors.New("archive limit reached")
	}
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}

// archiveExtract unpacks the uploaded tar.gz into rel, which it creates.
func (s *sandboxServer) archiveExtract(req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	root, rel, err := s.openArea(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	if err := s.mkdirAll(root, rel); err != nil {
		return nil, err
	}
	return s.unpackArchive(root, rel, req, call, false)
}

// archiveInstall unpacks under an exclusive staging name and publishes the
// workspace directory only after the entire upload has been validated.
func (s *sandboxServer) archiveInstall(req sandboxproto.Request, call *sandboxproto.Call) (any, error) {
	root, rel, err := s.openWorkspace("path", req.Path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()
	if rel == "." {
		return nil, sandboxError(sandboxproto.CodeOutsideWorkspace, "the workspace root cannot be replaced")
	}
	parent, err := root.OpenRoot(path.Dir(rel))
	if err != nil {
		return nil, fileError(rel, err)
	}
	defer func() { _ = parent.Close() }()
	name := path.Base(rel)
	if _, err := parent.Lstat(name); err == nil {
		return nil, sandboxError(sandboxproto.CodeExists, "%s already exists", rel)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fileError(rel, err)
	}
	stage := ".gregale-import-" + uuid.NewString()
	if err := parent.Mkdir(stage, 0o700); err != nil {
		return nil, fileError(rel, err)
	}
	defer func() {
		if stage != "" {
			_ = parent.RemoveAll(stage)
		}
	}()
	result, err := s.unpackArchive(parent, stage, req, call, true)
	if err != nil {
		return nil, err
	}
	if err := errors.Join(s.chown(parent, stage), parent.Chmod(stage, sandboxDirMode)); err != nil {
		return nil, fileError(rel, err)
	}
	if err := workspacearchive.Publish(parent, stage, name); err != nil {
		return nil, fileError(rel, err)
	}
	stage = ""
	return result, nil
}

func (s *sandboxServer) unpackArchive(root *os.Root, rel string, req sandboxproto.Request, call *sandboxproto.Call, strict bool) (any, error) {
	dest, err := root.OpenRoot(rel)
	if err != nil {
		return nil, fileError(rel, err)
	}
	defer func() { _ = dest.Close() }()
	pr, pw := io.Pipe()
	uploaded := make(chan error, 1)
	go func() {
		_, err := call.ReadUpload(pw, sandboxproto.MaxArchiveBytes)
		_ = pw.CloseWithError(err)
		uploaded <- err
	}()
	exclude := ""
	if req.Area == "" && rel == "." {
		exclude = s.workspaceArchiveExclude
	}
	result, err := s.extract(dest, pr, req.MaxEntries, req.MaxBytes, strict, exclude)
	// Drain what the host still sends, so the upload ends cleanly.
	_, _ = io.Copy(io.Discard, pr)
	if uploadErr := <-uploaded; uploadErr != nil {
		return nil, uploadErr
	}
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (s *sandboxServer) extract(dest *os.Root, archive io.Reader, maxEntries int, maxBytes int64, strict bool, exclude string) (sandboxproto.ArchiveResult, error) {
	var result sandboxproto.ArchiveResult
	gz, err := gzip.NewReader(archive)
	if err != nil {
		return result, sandboxError(sandboxproto.CodeInvalidRequest, "the archive is not gzip")
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	entries := 0
	var excludedBytes int64
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			if strict && workspacearchive.FinishGzip(gz) != nil {
				return result, sandboxError(sandboxproto.CodeInvalidRequest, "the archive did not finish cleanly")
			}
			return result, nil
		}
		if err != nil {
			return result, sandboxError(sandboxproto.CodeInvalidRequest, "the archive is not a tar stream")
		}
		if strict && hdr.Typeflag != tar.TypeDir && hdr.Typeflag != tar.TypeReg {
			return result, sandboxError(sandboxproto.CodeInvalidRequest, "directory imports accept regular files and directories")
		}
		if hdr.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		if entries++; entries > maxEntries {
			return result, sandboxError(sandboxproto.CodeTooLarge, "the archive has more than %d entries", maxEntries)
		}
		name, ok := archiveName(hdr.Name)
		if !ok {
			return result, sandboxError(sandboxproto.CodeOutsideWorkspace, "archive entry %q leaves its directory", hdr.Name)
		}
		if archiveExcludes(exclude, name) {
			if hdr.Size > maxBytes-result.Bytes-excludedBytes {
				return result, sandboxError(sandboxproto.CodeTooLarge, "the archive unpacks to more than %d bytes", maxBytes)
			}
			excludedBytes += hdr.Size
			continue
		}
		if exclude != "" {
			target := name
			if hdr.Typeflag == tar.TypeSymlink {
				target = path.Dir(name)
			}
			if err := refuseWorkspaceSymlinks(dest, target, "archive"); err != nil {
				return result, err
			}
		}
		result.Entries++
		if err := s.extractEntry(dest, tr, hdr, name, &result, maxBytes-excludedBytes, strict); err != nil {
			return result, err
		}
	}
}

// archiveName is an entry's name inside the extracted directory, or false
// when it is absolute or climbs out.
func archiveName(name string) (string, bool) {
	name = strings.TrimSuffix(strings.TrimPrefix(name, "./"), "/")
	if name == "" || path.IsAbs(name) || !fs.ValidPath(name) {
		return "", false
	}
	return name, true
}

func (s *sandboxServer) extractEntry(dest *os.Root, tr *tar.Reader, hdr *tar.Header, name string, result *sandboxproto.ArchiveResult,
	maxBytes int64, strict bool) error {
	parent := path.Dir(name)
	switch hdr.Typeflag {
	case tar.TypeDir:
		return s.mkdirAll(dest, name)
	case tar.TypeReg:
		if hdr.Size < 0 || hdr.Size > maxBytes-result.Bytes {
			return sandboxError(sandboxproto.CodeTooLarge, "the archive unpacks to more than %d bytes", maxBytes)
		}
		result.Bytes += hdr.Size
		if err := s.mkdirAll(dest, parent); err != nil {
			return err
		}
		mode := fs.FileMode(hdr.Mode).Perm()
		flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
		if strict {
			flags = os.O_WRONLY | os.O_CREATE | os.O_EXCL
		}
		f, err := dest.OpenFile(name, flags, mode)
		if err != nil {
			return fileError(name, err)
		}
		_, copyErr := io.CopyN(f, tr, hdr.Size)
		if strict && copyErr == nil {
			copyErr = f.Chmod(mode)
		}
		if err := errors.Join(copyErr, f.Close()); err != nil {
			return fmt.Errorf("extract %s: %w", name, err)
		}
		if err := s.chown(dest, name); err != nil {
			return fileError(name, err)
		}
	case tar.TypeSymlink:
		if err := s.mkdirAll(dest, parent); err != nil {
			return err
		}
		_ = dest.Remove(name)
		if err := dest.Symlink(hdr.Linkname, name); err != nil {
			return fileError(name, err)
		}
		if err := s.chown(dest, name); err != nil {
			return fileError(name, err)
		}
	default:
		result.Entries--
	}
	return nil
}
