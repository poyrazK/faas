package wsync

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
)

// Unreadable are the paths a scan left out because they could not be read;
// a directory stands for everything beneath it.
type Unreadable map[string]bool

// Unreadable are the skipped paths that could not be read.
func (r ScanResult) Unreadable() Unreadable {
	u := Unreadable{}
	for _, s := range r.Skipped {
		if s.Reason == SkippedUnreadable {
			u[s.Path] = true
		}
	}
	return u
}

// Has reports whether p, or a directory it is in, could not be read.
func (u Unreadable) Has(p string) bool {
	if len(u) == 0 {
		return false
	}
	for i := range len(p) {
		if p[i] == '/' && u[p[:i]] {
			return true
		}
	}
	return u[p]
}

// Hold plans the unreadable paths as they were after the last sync, on both
// sides: nothing happens to them, and the next record still has them, so that
// once they can be read again a sync knows which side changed them. It
// answers how many files that are.
func (u Unreadable) Hold(base, local, remote Index) int {
	n := 0
	for p, e := range base {
		if u.Has(p) {
			local[p], remote[p] = e, e
			n++
		}
	}
	return n
}

// HoldDirs is Hold for the empty directories of the last record.
func (u Unreadable) HoldDirs(plan *DirPlan, base []string) {
	for _, d := range base {
		if u.Has(d) && !slices.Contains(plan.Base, d) {
			plan.Base = append(plan.Base, d)
		}
	}
	slices.Sort(plan.Base)
}

// Reviewed fails when a path picked at a reviewed version cannot be read.
func (u Unreadable) Reviewed(s Selection) error {
	for _, o := range s {
		if o.Version != "" && u.Has(o.Path) {
			return fmt.Errorf("%s cannot be read here, so its reviewed version cannot be synced", o.Path)
		}
	}
	return nil
}

// errClosedDir is a directory in which nothing can be read.
var errClosedDir = errors.New("the directory cannot be entered")

// readNestedIgnore reads an ignore file below the root. One that is missing or
// a directory answers nil. One that cannot be read is an error, as for the
// root's (LocalMatcher): it may name a secret, which would then be sent.
func readNestedIgnore(root *os.Root, name string) ([]byte, error) {
	data, err := root.ReadFile(name)
	if err == nil || !errors.Is(err, fs.ErrPermission) {
		return data, nil //nolint:nilerr // missing or a directory, which Git skips too
	}
	info, statErr := root.Lstat(name)
	switch {
	case errors.Is(statErr, fs.ErrPermission):
		return nil, errClosedDir
	case statErr != nil || info.IsDir():
		return nil, nil //nolint:nilerr // as above
	}
	return nil, fmt.Errorf("%s cannot be read, and a file it names could be sent by mistake; make it readable: %w", name, err)
}

// tooMany explains a list of ignore patterns that the unreadable
// paths made too long.
func (u Unreadable) tooMany(err error) error {
	paths := make([]string, 0, len(u))
	for p := range u {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	first := strings.Join(paths[:min(len(paths), 3)], ", ")
	return fmt.Errorf("%d files or directories cannot be read, such as %s; make them readable, or name them or their directory in %s: %w", len(paths), first, OwnIgnoreFile, err)
}
