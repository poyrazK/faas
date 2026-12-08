package dataimport

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// Progress records the last line an import committed, so --resume can
// continue after it. It names the file by its size and a hash of its first
// bytes, so resuming against a different file is refused.
type Progress struct {
	Target        string `json:"target"`
	File          string `json:"file"`
	Size          int64  `json:"size"`
	HeadSHA256    string `json:"head_sha256"`
	CommittedLine int    `json:"committed_line"`
	CommittedRows int    `json:"committed_rows"`
}

const progressHeadBytes = 1 << 20

// Fingerprint returns the size and head hash Progress keeps for path.
func Fingerprint(path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return 0, "", err
	}
	sum := sha256.New()
	if _, err := io.CopyN(sum, f, progressHeadBytes); err != nil && !errors.Is(err, io.EOF) {
		return 0, "", err
	}
	return info.Size(), hex.EncodeToString(sum.Sum(nil)), nil
}

// ProgressPath is where an import of file into target keeps its progress:
// beside the file, so a resume from another directory finds it.
func ProgressPath(file, target string) string {
	sum := sha256.Sum256([]byte(target))
	return filepath.Join(filepath.Dir(file), fmt.Sprintf(".%s.gregale-import-%s.json", filepath.Base(file), hex.EncodeToString(sum[:6])))
}

// LoadProgress reads the progress for file into target. A missing file is
// zero progress. A file that changed since is an error.
func LoadProgress(file, target string) (Progress, error) {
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
	size, head, err := Fingerprint(file)
	if err != nil {
		return Progress{}, err
	}
	if p.Target != target || p.Size != size || p.HeadSHA256 != head {
		return Progress{}, fmt.Errorf("%s changed since the import that %s records; start again without --resume", file, ProgressPath(file, target))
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
