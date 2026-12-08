package workspacearchive

import (
	"archive/tar"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
)

const (
	DefaultFilePageLimit = 50
	MaxFilePageLimit     = 100
	// Leave room for JSON-escaped paths and entry metadata in the MCP result.
	maxFilePagePathBytes = 16 << 10
)

type FileEntry struct {
	Path      string `json:"path"`
	SizeBytes int64  `json:"size_bytes"`
}

type FilePage struct {
	Files      []FileEntry `json:"files"`
	NextOffset int         `json:"next_offset,omitempty"`
}

// ListFiles lists a page of regular files in archive order and validates the
// entire archive. Only regular files advance the offset.
func ListFiles(r io.Reader, offset, limit int, maxBytes int64, maxEntries int) (FilePage, error) {
	if offset < 0 || offset > maxEntries || limit < 1 || limit > MaxFilePageLimit {
		return FilePage{}, fs.ErrInvalid
	}
	page := FilePage{Files: make([]FileEntry, 0, limit)}
	skip, pathBytes := offset, 0
	err := walkArchive(r, maxBytes, maxEntries, true, func(_ *tar.Reader, h *tar.Header, name string) error {
		if h.Typeflag != tar.TypeReg || page.NextOffset != 0 {
			return nil
		}
		if skip > 0 {
			skip--
			return nil
		}
		path := filepath.ToSlash(name)
		if len(page.Files) == limit || len(path) > maxFilePagePathBytes-pathBytes {
			if len(page.Files) == 0 {
				return errors.New("workspace archive path exceeds the file page limit")
			}
			page.NextOffset = offset + len(page.Files)
			return nil
		}
		page.Files = append(page.Files, FileEntry{Path: path, SizeBytes: h.Size})
		pathBytes += len(path)
		return nil
	})
	if err != nil {
		return FilePage{}, err
	}
	return page, nil
}
