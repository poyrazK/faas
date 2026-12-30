// Package migrationcheck finds the SQL migrations a release brings and the
// statements in them that can break the release serving meanwhile, or lock a
// table it uses (ADR-20261227090000).
package migrationcheck

import (
	"archive/tar"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"path"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/onebox-faas/faas/pkg/api"
)

// File is one SQL migration of a source archive.
type File struct {
	Path string // in the archive
	Hash string // of the whole file, shortened
	New  bool   // the serving release did not have it
	SQL  string // the statements a deploy runs; only of a new file
	// Old is the text of a file the serving release has. It is empty when it
	// was not kept; then OldUnread is set.
	Old       string
	OldUnread bool
	// Unread files are new and too large, or not text.
	Unread bool
}

// migrationDirs are the directories whose .sql files migration tools run.
var migrationDirs = []string{"migrations", "migration", "migrate", "drizzle"}

// skippedDirs hold other projects' files, or tests'.
var skippedDirs = []string{"node_modules", "vendor", "testdata", "test", "tests", "__tests__", "fixtures", "dist", "build"}

// isMigrationPath reports whether name, relative to the app's root, is a
// migration a deploy runs forward.
func isMigrationPath(name string) bool {
	lower := strings.ToLower(name)
	if !strings.HasSuffix(lower, ".sql") {
		return false
	}
	base := path.Base(lower)
	if strings.HasSuffix(base, ".down.sql") || base == "down.sql" || strings.HasSuffix(base, ".undo.sql") || flywayUndo(base) {
		return false
	}
	dirs := strings.Split(path.Dir(lower), "/")
	if slices.ContainsFunc(dirs, func(dir string) bool {
		return strings.HasPrefix(dir, ".") && dir != "." || slices.Contains(skippedDirs, dir)
	}) {
		return false
	}
	return slices.ContainsFunc(dirs, func(dir string) bool { return slices.Contains(migrationDirs, dir) })
}

// flywayUndo matches U1__name.sql, which a migrate never runs.
func flywayUndo(base string) bool {
	version, _, ok := strings.Cut(base, "__")
	return ok && len(version) > 1 && version[0] == 'u' && strings.Trim(version[1:], "0123456789._") == ""
}

// ErrTooManyFiles means the source holds more migrations than the check reads.
var ErrTooManyFiles = errors.New("too many migration files")

// ReadArchive returns the migrations of a .tar.gz source archive in the order
// tools run them: by path, with numbers in numeric order. They are the app root's, or the whole archive's
// when the root holds none, as in a monorepo with a shared database package.
// Files whose hash is in known are old; a nil known keeps no text.
func ReadArchive(ctx context.Context, r io.Reader, root string, known map[string]bool) ([]File, error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, fmt.Errorf("open source archive: %w", err)
	}
	defer func() { _ = gz.Close() }()
	prefix := strings.Trim(path.Clean("/"+root), "/")
	var own, others []File
	var size readSize
	for archive := tar.NewReader(gz); ; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read source archive: %w", err)
		}
		name := strings.TrimPrefix(path.Clean("/"+header.Name), "/")
		inRoot, isOwn := strings.CutPrefix(name, prefix+"/")
		if prefix == "" {
			inRoot, isOwn = name, true
		}
		if !isOwn {
			inRoot = name
		}
		if header.Typeflag != tar.TypeReg || !isMigrationPath(inRoot) || !api.ValidPostgresMigrationLockRiskPath(name) {
			continue
		}
		if len(own)+len(others) == api.MigrationCheckMaxFiles {
			return nil, ErrTooManyFiles
		}
		file, err := readFile(archive, name, known, &size)
		if err != nil {
			return nil, err
		}
		if isOwn {
			own = append(own, file)
		} else {
			others = append(others, file)
		}
	}
	if len(own) == 0 {
		own = others
	}
	slices.SortFunc(own, func(a, b File) int { return comparePaths(a.Path, b.Path) })
	return own, nil
}

// comparePaths orders 2_x.sql before 10_x.sql, as migration tools do.
func comparePaths(a, b string) int {
	for x, y := a, b; x != "" && y != ""; {
		m, n := digits(x), digits(y)
		if m > 0 && n > 0 {
			p, q := strings.TrimLeft(x[:m], "0"), strings.TrimLeft(y[:n], "0")
			if c := cmp.Or(cmp.Compare(len(p), len(q)), strings.Compare(p, q)); c != 0 {
				return c
			}
			x, y = x[m:], y[n:]
			continue
		}
		if x[0] != y[0] {
			return cmp.Compare(x[0], y[0])
		}
		x, y = x[1:], y[1:]
	}
	return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b))
}

// digits is how many digits s starts with.
func digits(s string) int {
	return len(s) - len(strings.TrimLeft(s, "0123456789"))
}

// readSize is how much text of new and of old files is kept.
type readSize struct{ added, old int }

// readFile hashes one file and keeps its text within the limits.
func readFile(r io.Reader, name string, known map[string]bool, size *readSize) (File, error) {
	hash := sha256.New()
	raw, err := io.ReadAll(io.LimitReader(io.TeeReader(r, hash), api.MigrationCheckMaxFileBytes+1))
	if err == nil {
		_, err = io.Copy(hash, r)
	}
	if err != nil {
		return File{}, fmt.Errorf("read %s: %w", name, err)
	}
	file := File{Path: name, Hash: hex.EncodeToString(hash.Sum(nil)[:16])}
	if known == nil {
		return file, nil
	}
	file.New = !known[file.Hash]
	total := &size.added
	if !file.New {
		total = &size.old
	}
	if len(raw) > api.MigrationCheckMaxFileBytes || *total+len(raw) > api.MigrationCheckMaxTotalBytes || !utf8.Valid(raw) {
		file.Unread, file.OldUnread = file.New, !file.New
		return file, nil
	}
	*total += len(raw)
	if !file.New {
		file.Old = string(raw)
		return file, nil
	}
	file.SQL = forwardSQL(string(raw))
	return file, nil
}

// forwardSQL blanks what a deploy does not run in files that hold both
// directions (goose, dbmate, sql-migrate), keeping the line numbers.
func forwardSQL(sql string) string {
	lines := strings.SplitAfter(sql, "\n")
	down, changed := false, false
	for i, line := range lines {
		marker := strings.ToLower(strings.Join(strings.Fields(line), " "))
		switch {
		case strings.HasPrefix(marker, "-- +goose down"), strings.HasPrefix(marker, "-- +migrate down"), strings.HasPrefix(marker, "-- migrate:down"):
			down = true
		case strings.HasPrefix(marker, "-- +goose up"), strings.HasPrefix(marker, "-- +migrate up"), strings.HasPrefix(marker, "-- migrate:up"):
			down = false
		}
		if down {
			changed = true
			lines[i] = ""
			if strings.HasSuffix(line, "\n") {
				lines[i] = "\n"
			}
		}
	}
	if !changed {
		return sql
	}
	return strings.Join(lines, "")
}
