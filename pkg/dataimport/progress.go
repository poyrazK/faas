package dataimport

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// Progress records the last line an import committed, so --resume can
// continue after it. It names the file by a hash of the lines up to that
// one: resuming against a file whose committed part changed is refused, and
// fixing a refused line after it is not a change.
type Progress struct {
	Target        string `json:"target"`
	File          string `json:"file"`
	PrefixSHA256  string `json:"prefix_sha256"`
	CommittedLine int    `json:"committed_line"`
	CommittedRows int    `json:"committed_rows"`
}

// PrefixHasher hashes a file's first lines, reading forward as an import
// commits further, so each save costs only the new lines.
type PrefixHasher struct {
	f    io.ReadCloser
	r    *bufio.Reader
	sum  hash.Hash
	line int
}

// Opener opens an import file. The CLI passes its customer-path guard,
// which refuses symlinks and non-regular files.
type Opener func(path string) (io.ReadCloser, error)

// NewPrefixHasher hashes the leading lines of f, which it closes on Close.
func NewPrefixHasher(f io.ReadCloser) *PrefixHasher {
	return &PrefixHasher{f: f, r: bufio.NewReaderSize(f, 64<<10), sum: sha256.New()}
}

// Through returns the hash of lines 1..line (each with its newline). It
// cannot go back to an earlier line.
func (h *PrefixHasher) Through(line int) (string, error) {
	if line < h.line {
		return "", fmt.Errorf("prefix hash already covers line %d", h.line)
	}
	for h.line < line {
		chunk, err := h.r.ReadSlice('\n')
		h.sum.Write(chunk)
		switch {
		case err == nil:
			h.line++
		case errors.Is(err, bufio.ErrBufferFull):
			continue // a long line: keep reading it
		case errors.Is(err, io.EOF):
			if len(chunk) > 0 {
				h.line++
			}
			if h.line < line {
				return "", fmt.Errorf("the file has %d lines, not %d", h.line, line)
			}
		default:
			return "", err
		}
	}
	return hex.EncodeToString(h.sum.Sum(nil)), nil
}

// Close closes the file.
func (h *PrefixHasher) Close() error { return h.f.Close() }

// ProgressPath is where an import of file into target keeps its progress:
// beside the file, so a resume from another directory finds it.
func ProgressPath(file, target string) string {
	sum := sha256.Sum256([]byte(target))
	return filepath.Join(filepath.Dir(file), fmt.Sprintf(".%s.gregale-import-%s.json", filepath.Base(file), hex.EncodeToString(sum[:6])))
}

// LoadProgress reads the progress for file into target. A missing file is
// zero progress. A file whose committed lines changed is an error.
func LoadProgress(file, target string, open Opener) (Progress, error) {
	raw, err := os.ReadFile(ProgressPath(file, target))
	if errors.Is(err, fs.ErrNotExist) {
		return Progress{}, nil
	}
	if err != nil {
		return Progress{}, err
	}
	var p Progress
	if err := json.Unmarshal(raw, &p); err != nil {
		return Progress{}, fmt.Errorf("read %s: %w", ProgressPath(file, target), err)
	}
	f, err := open(file)
	if err != nil {
		return Progress{}, err
	}
	h := NewPrefixHasher(f)
	defer func() { _ = h.Close() }()
	prefix, err := h.Through(p.CommittedLine)
	if p.Target != target || p.PrefixSHA256 == "" || err != nil || prefix != p.PrefixSHA256 {
		return Progress{}, fmt.Errorf("the first %d lines of %s, which the import committed, changed since %s was written; start again without --resume", p.CommittedLine, file, ProgressPath(file, target))
	}
	return p, nil
}

// SaveProgress writes p atomically.
func SaveProgress(p Progress) error {
	path := ProgressPath(p.File, p.Target)
	raw, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ClearProgress removes the progress file once an import finishes.
func ClearProgress(file, target string) error {
	err := os.Remove(ProgressPath(file, target))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}
