// Package sandboxpatch compares archived source trees without extracting them.
package sandboxpatch

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"io/fs"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/workspacearchive"
)

var ErrLimit = errors.New("sandbox patch archive exceeds the comparison limits")

type Tree map[string]file

type file struct {
	kind         byte
	exec         bool
	binaryPrefix bool
	digest       [sha256.Size]byte
	data         []byte
}

// ReadTree indexes a bounded gzip tar. checkoutRoot is the single wrapper
// directory of a verified GitHub checkout, or empty for a workspace snapshot.
func ReadTree(ctx context.Context, r io.Reader, checkoutRoot string) (Tree, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, err
	}
	defer func() { _ = gz.Close() }()
	limit := &io.LimitedReader{R: gz, N: api.SandboxJobPatchArchiveMaxBytes + api.SandboxJobPatchMaxEntries*4096 + 1}
	tr := tar.NewReader(limit)
	seen := make(map[string]bool)
	files := make(Tree)
	remaining := int64(api.SandboxJobPatchArchiveMaxBytes)
	for n := 0; ; n++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if limit.N == 0 || n >= api.SandboxJobPatchMaxEntries {
			return nil, ErrLimit
		}
		if err != nil {
			return nil, err
		}
		if h.Size < 0 || h.Size > remaining {
			return nil, ErrLimit
		}
		remaining -= h.Size
		name, err := archiveName(h, checkoutRoot)
		if err != nil {
			return nil, err
		}
		if name == "" {
			continue
		}
		if seen[name] {
			return nil, errors.New("source archive contains duplicate paths")
		}
		seen[name] = true
		if h.Typeflag != tar.TypeDir {
			item, err := readFile(tr, h)
			if err != nil {
				return nil, err
			}
			files[name] = item
		}
	}
	if err := workspacearchive.FinishGzip(limit); err != nil {
		return nil, err
	}
	if limit.N == 0 {
		return nil, ErrLimit
	}
	for name := range seen {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if _, found := files[parent]; found {
				return nil, errors.New("source archive contains a file used as a directory")
			}
		}
	}
	return files, nil
}

func archiveName(h *tar.Header, checkoutRoot string) (string, error) {
	if h.Typeflag == tar.TypeXGlobalHeader && checkoutRoot != "" {
		return "", nil
	}
	name := strings.TrimSuffix(strings.TrimPrefix(h.Name, "./"), "/")
	if checkoutRoot != "" {
		if name == checkoutRoot && h.Typeflag == tar.TypeDir {
			return "", nil
		}
		var ok bool
		name, ok = strings.CutPrefix(name, checkoutRoot+"/")
		if !ok {
			return "", errors.New("repository archive has a path outside its root")
		}
	}
	if !fs.ValidPath(name) || name == "." || len(name) > api.SandboxJobPatchMaxPathBytes || strings.ContainsRune(name, '\\') {
		return "", errors.New("source archive contains an invalid path")
	}
	switch h.Typeflag {
	case tar.TypeDir, tar.TypeReg, tar.TypeSymlink:
		return name, nil
	default:
		return "", errors.New("source archive contains an unsupported entry type")
	}
}

func readFile(r io.Reader, h *tar.Header) (file, error) {
	f := file{kind: h.Typeflag, exec: h.Mode&0o100 != 0}
	if h.Typeflag == tar.TypeSymlink {
		f.digest = sha256.Sum256([]byte(h.Linkname))
		return f, nil
	}
	if h.Size <= api.SandboxJobPatchMaxFileBytes {
		data := make([]byte, int(h.Size))
		if _, err := io.ReadFull(r, data); err != nil {
			return file{}, err
		}
		f.digest = sha256.Sum256(data)
		f.data = data
		return f, nil
	}
	// Git detects binary data from NUL bytes in the first 8,000 bytes.
	var prefix [8000]byte
	if _, err := io.ReadFull(r, prefix[:]); err != nil {
		return file{}, err
	}
	f.binaryPrefix = bytes.IndexByte(prefix[:], 0) >= 0
	hash := sha256.New()
	_, _ = hash.Write(prefix[:])
	if _, err := io.CopyN(hash, r, h.Size-int64(len(prefix))); err != nil {
		return file{}, err
	}
	hash.Sum(f.digest[:0])
	return f, nil
}

func textFile(data []byte) bool {
	return utf8.Valid(data) && bytes.IndexFunc(data, func(r rune) bool {
		return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t'
	}) < 0
}
