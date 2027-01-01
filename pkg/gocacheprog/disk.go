package gocacheprog

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// The go command's own cache keeps files this long and looks this often.
const (
	keepUnused    = 5 * 24 * time.Hour
	trimInterval  = 24 * time.Hour
	touchInterval = time.Hour
)

// disk holds each output once under o/, named by its SHA-256, and one small
// file per action under a/ that names its output. Files appear by rename, so
// go commands can share it.
type disk struct{ dir string }

type entry struct {
	output string
	size   int64
	stored time.Time
}

var hexID = regexp.MustCompile(`^[0-9a-f]{64}$`)

func openDisk(dir string) (*disk, error) {
	dir, err := filepath.Abs(dir) // the go command wants absolute paths
	if err != nil {
		return nil, fmt.Errorf("find the go cache folder: %w", err)
	}
	for _, kind := range []string{"a", "o"} {
		for i := range 256 {
			if err := os.MkdirAll(filepath.Join(dir, kind, fmt.Sprintf("%02x", i)), 0o700); err != nil {
				return nil, fmt.Errorf("create the go cache folder: %w", err)
			}
		}
	}
	return &disk{dir: dir}, nil
}

func (d *disk) path(kind, id string) string { return filepath.Join(d.dir, kind, id[:2], id) }

func (d *disk) object(output string) string { return d.path("o", output) }

// find returns an action's entry if its file is here and whole.
func (d *disk) find(action string) (entry, bool) {
	if !hexID.MatchString(action) {
		return entry{}, false
	}
	raw, err := os.ReadFile(d.path("a", action))
	if err != nil {
		return entry{}, false
	}
	var e entry
	var stored int64
	if n, err := fmt.Sscanf(string(raw), "%s %d %d", &e.output, &e.size, &stored); n != 3 || err != nil || !hexID.MatchString(e.output) {
		return entry{}, false
	}
	e.stored = time.Unix(0, stored)
	info, err := os.Stat(d.object(e.output))
	if err != nil || info.Size() != e.size {
		return entry{}, false
	}
	if now := time.Now(); now.Sub(info.ModTime()) > touchInterval {
		_ = os.Chtimes(d.object(e.output), now, now)
		_ = os.Chtimes(d.path("a", action), now, now)
	}
	return e, true
}

// store keeps body as an action's output. It refuses a body whose SHA-256 is
// not the output ID or, unless size is negative, whose size is another.
func (d *disk) store(action, output string, body io.Reader, size int64) (entry, error) {
	if !hexID.MatchString(action) || !hexID.MatchString(output) {
		return entry{}, fmt.Errorf("%q and %q are not SHA-256 IDs", action, output)
	}
	sum := sha256.New()
	n, err := d.write(d.object(output), func(f io.Writer) (int64, error) {
		n, err := io.Copy(io.MultiWriter(f, sum), body)
		if err == nil && (hex.EncodeToString(sum.Sum(nil)) != output || size >= 0 && n != size) {
			err = fmt.Errorf("the file does not match its ID %s", output)
		}
		return n, err
	})
	if err != nil {
		return entry{}, err
	}
	e := entry{output: output, size: n, stored: time.Now()}
	_, err = d.write(d.path("a", action), func(f io.Writer) (int64, error) {
		_, err := fmt.Fprintf(f, "%s %d %d\n", output, n, e.stored.UnixNano())
		return 0, err
	})
	return e, err
}

// write creates or replaces a file in one step.
func (d *disk) write(path string, fill func(io.Writer) (int64, error)) (int64, error) {
	f, err := os.CreateTemp(filepath.Dir(path), "tmp-")
	if err != nil {
		return 0, fmt.Errorf("write go cache file: %w", err)
	}
	n, err := fill(f)
	if closed := f.Close(); err == nil {
		err = closed
	}
	if err == nil {
		err = os.Rename(f.Name(), path)
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return 0, fmt.Errorf("write go cache file: %w", err)
	}
	return n, nil
}

// trim removes files nothing used for a while, at most once a day.
func (d *disk) trim(now time.Time) {
	marker := filepath.Join(d.dir, "trimmed")
	info, err := os.Stat(marker)
	if err == nil && now.Sub(info.ModTime()) < trimInterval {
		return
	}
	if os.WriteFile(marker, nil, 0o600) != nil || os.Chtimes(marker, now, now) != nil {
		return
	}
	for _, kind := range []string{"a", "o"} {
		_ = filepath.WalkDir(filepath.Join(d.dir, kind), func(path string, e fs.DirEntry, err error) error {
			if err != nil || e.IsDir() {
				return nil //nolint:nilerr // another go command may have removed it
			}
			if info, err := e.Info(); err == nil && now.Sub(info.ModTime()) > keepUnused {
				_ = os.Remove(path)
			}
			return nil
		})
	}
}
