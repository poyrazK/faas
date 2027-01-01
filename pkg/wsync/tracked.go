package wsync

import (
	"errors"
	"fmt"
	"os"
	"path"
	"strings"
)

// KeepTracked answers m with patterns added that keep those of files m skips:
// the repository's tracked files, which Git carries whatever its ignore files
// say. One that .gregaleignore names stays skipped, for that is what the file
// is for, also when the .gregaleignore stands in a directory m skips: those
// are read from root here, since a scan does not get there. It answers m
// itself when there is nothing to keep.
//
// Everything else beneath a skipped directory stays skipped, so for
// "dist/" and a tracked dist/app.js the lines are !/dist/, /dist/* and
// !/dist/app.js: a sandbox reads them like any others.
func (m *Matcher) KeepTracked(root *os.Root, files []string) (*Matcher, error) {
	var lines []string
	opened := map[string]bool{}
	own := &Matcher{patterns: append([]pattern(nil), m.own...)}
	read := map[string]bool{}
	for _, file := range files {
		if !ValidPath(file) || !m.Ignored(file, false) {
			continue
		}
		parts := strings.Split(file, "/")
		if err := m.readSkippedOwn(root, parts[:len(parts)-1], own, read); err != nil {
			return nil, err
		}
		if own.Ignored(file, false) {
			continue
		}
		skipped := false
		for i := 1; i < len(parts); i++ {
			dir := strings.Join(parts[:i], "/")
			if skipped = skipped || m.ignoredOne(parts[:i], true); skipped && !opened[dir] {
				opened[dir] = true
				lines = append(lines, "!/"+escapeGlob(dir)+"/", "/"+escapeGlob(dir)+"/*")
			}
		}
		lines = append(lines, "!/"+escapeLine(file))
	}
	if len(lines) == 0 {
		return m, nil
	}
	if len(lines) > MaxPatterns {
		return nil, fmt.Errorf("%w: more than %d ignore patterns", ErrScanLimit, MaxPatterns)
	}
	more, err := NewMatcher(lines)
	if err != nil {
		return nil, err
	}
	out := m.clone()
	out.own = own.patterns
	return out, out.add(more)
}

// readSkippedOwn adds to own the .gregaleignore files of dir and the
// directories above it that m skips, each once.
func (m *Matcher) readSkippedOwn(root *os.Root, dir []string, own *Matcher, read map[string]bool) error {
	skipped := false
	for i := range dir {
		at := strings.Join(dir[:i+1], "/")
		if skipped = skipped || m.ignoredOne(dir[:i+1], true); !skipped || read[at] {
			continue
		}
		read[at] = true
		data, err := readNestedIgnore(root, path.Join(at, OwnIgnoreFile))
		if err != nil && !errors.Is(err, errClosedDir) {
			return err
		}
		if data == nil {
			continue // missing, or in a directory whose files cannot be read either
		}
		lines, err := parseIgnoreFile(at, data, m.fold)
		if err != nil {
			return err
		}
		more, err := NewMatcher(lines)
		if err != nil {
			return fmt.Errorf("%s: %w", path.Join(at, OwnIgnoreFile), err)
		}
		own.patterns = append(own.patterns, more.patterns...)
	}
	return nil
}

// escapeLine is escapeGlob for the end of a line, whose blanks are trimmed.
func escapeLine(p string) string {
	dir, name := path.Split(p)
	name = escapeGlob(name)
	if cut := strings.TrimRight(name, " \t"); cut != name {
		last := len(name) - 1
		name = name[:last] + "[" + name[last:] + "]"
	}
	return escapeGlob(dir) + name
}
