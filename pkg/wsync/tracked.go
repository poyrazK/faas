package wsync

import (
	"path"
	"strings"
)

// KeepTracked answers m with patterns added that keep those of files m skips:
// the repository's tracked files, which Git carries whatever its ignore files
// say. One that .gregaleignore names stays skipped, for that is what the file
// is for. It answers m itself when there is nothing to keep.
//
// Everything else beneath a skipped directory stays skipped, so for
// "dist/" and a tracked dist/app.js the lines are !/dist/, /dist/* and
// !/dist/app.js: a sandbox reads them like any others.
func (m *Matcher) KeepTracked(files []string) (*Matcher, error) {
	var lines []string
	opened := map[string]bool{}
	own := &Matcher{patterns: m.own}
	for _, file := range files {
		if !ValidPath(file) || !m.Ignored(file, false) || own.Ignored(file, false) {
			continue
		}
		parts := strings.Split(file, "/")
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
	more, err := NewMatcher(lines)
	if err != nil {
		return nil, err
	}
	out := m.clone()
	return out, out.add(more)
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
