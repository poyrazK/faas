// Package workspacearchive encodes bounded directory transfers for sandboxes.
package workspacearchive

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// Create writes the contents of source as gzip-compressed tar. It keeps
// executable bits and only accepts directories and regular files.
func Create(w io.Writer, source string, maxBytes int64, maxEntries int) error {
	_, err := createArchive(w, source, maxBytes, maxEntries, nil, false)
	return err
}

func createArchive(w io.Writer, source string, maxBytes int64, maxEntries int, selected []string, sourceArchive bool) (int64, error) {
	info, err := os.Lstat(source)
	if err != nil {
		return 0, err
	}
	if !info.IsDir() {
		return 0, errors.New("the import source must be a directory")
	}
	root, err := os.OpenRoot(source)
	if err != nil {
		return 0, err
	}
	defer func() { _ = root.Close() }()
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	entries := 0
	var unpackedBytes int64
	visit := func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil || name == "." {
			return walkErr
		}
		if sourceArchive && strings.EqualFold(path.Base(name), ".git") {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		entries++
		if entries > maxEntries {
			return errors.New("workspace archive has too many entries")
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if info.Mode().IsRegular() {
			if info.Size() > maxBytes-unpackedBytes {
				return ErrUnpackedSize
			}
			unpackedBytes += info.Size()
		}
		return writeEntry(root, tw, name, info, sourceArchive)
	}
	if selected == nil {
		err = fs.WalkDir(root.FS(), ".", visit)
	} else {
		err = visitSelected(root, selected, visit)
	}
	return unpackedBytes, errors.Join(err, tw.Close(), gz.Close())
}

func writeEntry(root *os.Root, tw *tar.Writer, name string, info fs.FileInfo, stable bool) error {
	if !info.IsDir() && !info.Mode().IsRegular() {
		return fmt.Errorf("workspace entry %q is not a regular file or directory", name)
	}
	header, err := tar.FileInfoHeader(info, "")
	if err != nil {
		return err
	}
	header.Name, header.Mode = name, int64(info.Mode().Perm())
	header.Uid, header.Gid, header.Uname, header.Gname = 0, 0, "", ""
	if stable {
		header.ModTime, header.AccessTime, header.ChangeTime = time.Time{}, time.Time{}, time.Time{}
	}
	if err := tw.WriteHeader(header); err != nil || info.IsDir() {
		return err
	}
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	opened, err := f.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(info, opened) || opened.Size() != info.Size() {
		return fmt.Errorf("workspace entry %q changed during archive creation", name)
	}
	_, err = io.CopyN(tw, f, info.Size())
	return err
}

// Extract unpacks a bounded gzip-compressed tar into a private staging root.
func Extract(r io.Reader, root *os.Root, maxBytes int64, maxEntries int) error {
	return walkArchive(r, maxBytes, maxEntries, true, func(tr *tar.Reader, h *tar.Header, name string) error {
		return extractEntry(root, tr, h, name)
	})
}

func archiveLinkTarget(name, target string) (string, error) {
	if target == "" || path.IsAbs(target) || filepath.VolumeName(target) != "" || strings.ContainsAny(target, "\\\x00") {
		return "", fmt.Errorf("workspace link %q needs a relative target", name)
	}
	// Only leading parent segments have a meaning independent of other
	// links. Keep the original path spelling so resolution is unchanged.
	descended := false
	for part := range strings.SplitSeq(target, "/") {
		switch part {
		case "", ".":
		case "..":
			if descended {
				return "", fmt.Errorf("workspace link %q uses a parent segment after a target component", name)
			}
		default:
			descended = true
		}
	}
	if _, err := filepath.Localize(path.Join(path.Dir(filepath.ToSlash(name)), target)); err != nil {
		return "", fmt.Errorf("workspace link %q has a target outside its directory tree", name)
	}
	return filepath.FromSlash(target), nil
}

// ErrUnpackedSize is returned when archive entries exceed the byte budget.
var ErrUnpackedSize = errors.New("workspace archive exceeds the unpacked size limit")

// Validate checks regular files, directories, paths, limits, and gzip
// integrity for an archive being uploaded as local source.
func Validate(r io.Reader, maxBytes int64, maxEntries int) error {
	_, err := ValidatedSourceSize(r, maxBytes, maxEntries)
	return err
}

// ValidatedSourceSize returns the unpacked size of a validated local source archive.
func ValidatedSourceSize(r io.Reader, maxBytes int64, maxEntries int) (int64, error) {
	var size int64
	err := walkArchive(r, maxBytes, maxEntries, false, func(_ *tar.Reader, h *tar.Header, _ string) error {
		size += h.Size
		return nil
	})
	return size, err
}

// ValidateSnapshot checks a captured workspace archive against the unpacking
// limits. A captured workspace can include symbolic links.
func ValidateSnapshot(r io.Reader, maxBytes int64, maxEntries int) error {
	return walkArchive(r, maxBytes, maxEntries, true, func(_ *tar.Reader, _ *tar.Header, _ string) error { return nil })
}

// ReadFilePrefix reads up to prefixBytes from one regular file and checks
// the rest of the archive. The returned size is the complete file size.
func ReadFilePrefix(r io.Reader, name string, prefixBytes int64, maxBytes int64, maxEntries int) ([]byte, int64, error) {
	local, err := filepath.Localize(name)
	if err != nil || local == "." || prefixBytes < 0 {
		return nil, 0, fs.ErrInvalid
	}
	var data []byte
	var size int64
	var seen, regular bool
	err = walkArchive(r, maxBytes, maxEntries, true, func(tr *tar.Reader, h *tar.Header, entry string) error {
		if entry != local {
			return nil
		}
		if seen {
			return errors.New("workspace archive contains duplicate entries for the requested path")
		}
		seen = true
		if h.Typeflag != tar.TypeReg {
			return nil
		}
		regular, size = true, h.Size
		var err error
		data, err = io.ReadAll(io.LimitReader(tr, min(prefixBytes, size)))
		return err
	})
	if err != nil {
		return nil, 0, err
	}
	if !regular {
		return nil, 0, fs.ErrNotExist
	}
	return data, size, nil
}

func walkArchive(r io.Reader, maxBytes int64, maxEntries int, allowLinks bool, visit func(*tar.Reader, *tar.Header, string) error) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer func() { _ = gz.Close() }()
	tr := tar.NewReader(gz)
	for entries := 0; ; entries++ {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return FinishGzip(gz)
		}
		if err != nil {
			return err
		}
		if entries >= maxEntries || h.Size < 0 {
			return errors.New("workspace archive exceeds the unpacking limits")
		}
		if h.Size > maxBytes {
			return ErrUnpackedSize
		}
		maxBytes -= h.Size
		name, err := filepath.Localize(strings.TrimSuffix(strings.TrimPrefix(h.Name, "./"), "/"))
		if err != nil || name == "." {
			return fmt.Errorf("invalid workspace archive path %q", h.Name)
		}
		if h.Typeflag != tar.TypeDir && h.Typeflag != tar.TypeReg && (!allowLinks || h.Typeflag != tar.TypeSymlink) {
			return fmt.Errorf("workspace archive entry %q is not a regular file or directory", h.Name)
		}
		if err := visit(tr, h, name); err != nil {
			return err
		}
	}
}

func extractEntry(root *os.Root, tr *tar.Reader, h *tar.Header, name string) error {
	if h.Typeflag == tar.TypeDir {
		return makeArchiveDirectories(root, name)
	}
	if err := makeArchiveDirectories(root, filepath.Dir(name)); err != nil {
		return err
	}
	if h.Typeflag == tar.TypeSymlink {
		target, err := archiveLinkTarget(name, h.Linkname)
		if err != nil {
			return err
		}
		return root.Symlink(target, name)
	}
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, copyErr := io.CopyN(f, tr, h.Size)
	if copyErr != nil {
		return errors.Join(copyErr, f.Close())
	}
	return errors.Join(f.Chmod(fs.FileMode(h.Mode).Perm()), f.Close())
}

func makeArchiveDirectories(root *os.Root, directory string) error {
	if err := root.MkdirAll(directory, 0o755); err != nil {
		return err
	}
	// Root confines directory creation to the staging tree. Check the
	// parents before extracting anything through an archive symlink.
	for dir := directory; dir != "."; dir = filepath.Dir(dir) {
		info, err := root.Lstat(dir)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("workspace archive directory %q is a symlink", dir)
		}
	}
	return nil
}

// FinishGzip reads through the gzip checksum and checks for bounded zero
// padding after the tar end records. A valid-looking tar prefix is not enough.
func FinishGzip(r io.Reader) error {
	const maxPadding = 1 << 20
	padding, err := io.ReadAll(io.LimitReader(r, maxPadding+1))
	if err != nil {
		return err
	}
	if len(padding) > maxPadding {
		return errors.New("workspace archive contains excessive trailing padding")
	}
	for _, b := range padding {
		if b != 0 {
			return errors.New("workspace archive contains data after the tar end records")
		}
	}
	return nil
}
