// Package wsync is the shared core of workspace sync (ADR-20261218140941):
// the ignore rules that pick a tree's files, the manifest that hashes them,
// the three-way plan that decides what a sync sends, and the stream that
// carries it. The CLI and guest-init both use it, so a local directory and
// a sandbox workspace are selected and hashed the same way.
package wsync

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"time"
)

// StagingPrefix names guest-init's staging directories at the workspace
// root. They are never synced, whatever the patterns say.
const StagingPrefix = ".gregale-sync-"

// folderStagePrefix starts the name of a folder snapshot being unpacked
// (ADR-20261225190000).
const folderStagePrefix = ".gregale-folder-"

// FolderStageName names the workspace-root directory a folder snapshot is
// unpacked in before it is renamed into place. It holds the time the unpack
// began, so a later one can tell a stage that was left behind.
func FolderStageName(began time.Time, id string) string {
	return folderStagePrefix + strconv.FormatInt(began.Unix(), 10) + "-" + id
}

// FolderStageBegan reports whether name is one FolderStageName made, and
// when its unpack began.
func FolderStageBegan(name string) (time.Time, bool) {
	rest, ok := strings.CutPrefix(name, folderStagePrefix)
	if !ok {
		return time.Time{}, false
	}
	began, id, ok := strings.Cut(rest, "-")
	if !ok || !isUUID(id) {
		return time.Time{}, false
	}
	at, err := strconv.ParseInt(began, 10, 64)
	if err != nil || at < 0 {
		return time.Time{}, false
	}
	return time.Unix(at, 0), true
}

// DefaultIgnore are the patterns every sync starts from, before the tree's
// own .gitignore and .gregaleignore files: dependency installs and caches a
// sandbox rebuilds itself. A later negated pattern re-includes one. .git is
// not here: it is always excluded (the git fast path carries history).
var DefaultIgnore = []string{
	"node_modules/",
	".venv/",
	"__pycache__/",
	".pytest_cache/",
	".mypy_cache/",
	".DS_Store",
	// The SDKs' getOrCreate marks a filled workspace with it (ADR-20261224200000).
	".gregale-workspace",
}

// Limits of one pattern list. MaxPatternBytes bounds a pattern as written
// in an ignore file; rebasing a nested file's pattern to the root prefixes
// its directory (escaped, and "/**/"), so a list line may be up to
// MaxLineBytes. MaxPatternListBytes bounds the whole list, which a client
// sends with each manifest request (the gateway takes 1 MiB of JSON, where
// a backslash takes two bytes).
const (
	MaxPatterns         = 4096
	MaxPatternBytes     = 1024
	MaxLineBytes        = MaxPatternBytes + 2*4096 + 8
	MaxPatternListBytes = 448 << 10
)

// pattern is one parsed gitignore line.
type pattern struct {
	segments []string
	anchored bool
	dirOnly  bool
	negate   bool
}

// Matcher decides which paths a sync skips. Patterns use .gitignore
// grammar: '#' comments, '!' negation, a trailing '/' for directories only,
// a leading or inner '/' anchors to the sync root, '*', '?', '[...]' within
// a segment and '**' across segments. The last matching pattern decides.
type Matcher struct {
	patterns []pattern
	raw      []string
	reserved string
	// own are the patterns of .gregaleignore files, which hold for tracked
	// files too (KeepTracked).
	own []pattern
	// fold: ignore files the scan finds match in any letter case, as Git's
	// core.ignorecase makes them.
	fold bool
}

// Reserve skips the top-level name whatever the patterns say (an image's
// template state).
func (m *Matcher) Reserve(name string) { m.reserved = name }

// NewMatcher parses patterns, which are root-relative lines such as
// Patterns returns. Blank and comment lines are skipped.
func NewMatcher(lines []string) (*Matcher, error) {
	if len(lines) > MaxPatterns {
		return nil, fmt.Errorf("at most %d ignore patterns", MaxPatterns)
	}
	m := &Matcher{}
	total := 0
	for _, line := range lines {
		if len(line) > MaxLineBytes || strings.ContainsAny(line, "\x00\n\r") {
			return nil, fmt.Errorf("an ignore pattern is at most %d bytes on one line", MaxLineBytes)
		}
		if total += len(line); total > MaxPatternListBytes {
			return nil, fmt.Errorf("%w: the ignore patterns total more than %d bytes", ErrScanLimit, MaxPatternListBytes)
		}
		p, ok, err := parsePattern(line)
		if err != nil {
			return nil, err
		}
		if ok {
			m.patterns = append(m.patterns, p)
			m.raw = append(m.raw, line)
		}
	}
	return m, nil
}

// clone copies m, so patterns added to the copy leave m as it is.
func (m *Matcher) clone() *Matcher {
	return &Matcher{patterns: append([]pattern(nil), m.patterns...), raw: append([]string(nil), m.raw...), own: append([]pattern(nil), m.own...), reserved: m.reserved, fold: m.fold}
}

// Patterns are the matcher's lines, without blanks and comments, in the
// form NewMatcher reads: what a client sends the guest so both sides skip
// the same paths.
func (m *Matcher) Patterns() []string { return append([]string(nil), m.raw...) }

func parsePattern(line string) (pattern, bool, error) {
	line = trimPattern(line)
	if line == "" || strings.HasPrefix(line, "#") {
		return pattern{}, false, nil
	}
	var p pattern
	if strings.HasPrefix(line, "!") {
		p.negate = true
		line = line[1:]
	} else if strings.HasPrefix(line, `\`) && len(line) > 1 && (line[1] == '!' || line[1] == '#') {
		line = line[1:]
	}
	if strings.HasSuffix(line, "/") {
		p.dirOnly = true
		line = strings.TrimRight(line, "/")
	}
	if strings.HasPrefix(line, "/") {
		p.anchored = true
		line = strings.TrimLeft(line, "/")
	}
	if line == "" {
		return pattern{}, false, nil
	}
	if strings.Contains(line, "/") {
		// gitignore: a slash anywhere but the end anchors the pattern to
		// the directory of the file that holds it.
		p.anchored = true
	}
	p.segments = strings.Split(line, "/")
	for i, s := range p.segments {
		if s == "" {
			return pattern{}, false, fmt.Errorf("ignore pattern %q has an empty path segment", line)
		}
		s = canonicalSegment(s)
		p.segments[i] = s
		if _, err := path.Match(s, ""); err != nil {
			return pattern{}, false, fmt.Errorf("ignore pattern %q: %w", line, err)
		}
	}
	return p, true, nil
}

// trimPattern drops the blanks a line ends with. A last space written "\ " is
// part of the pattern and becomes "[ ]", which no reader trims.
func trimPattern(line string) string {
	cut := strings.TrimRight(line, " \t")
	escapes := len(cut) - len(strings.TrimRight(cut, `\`))
	if escapes%2 == 0 || len(cut) == len(line) || line[len(cut)] != ' ' {
		return cut
	}
	return cut[:len(cut)-1] + "[ ]"
}

// Ignored reports whether the slash-separated root-relative path rel is
// skipped: itself, or any directory above it. .git and guest staging
// directories always are.
func (m *Matcher) Ignored(rel string, isDir bool) bool {
	parts := strings.Split(rel, "/")
	for i := range parts {
		dir := i < len(parts)-1 || isDir
		if m.ignoredOne(parts[:i+1], dir) {
			return true
		}
	}
	return false
}

// IgnoredEntry is Ignored for an entry whose parents a walk already let
// through: only the entry's own name is tested.
func (m *Matcher) IgnoredEntry(rel string, isDir bool) bool {
	return m.ignoredOne(strings.Split(rel, "/"), isDir)
}

func (m *Matcher) ignoredOne(parts []string, isDir bool) bool {
	name := parts[len(parts)-1]
	// .git in any letter case: a case-insensitive filesystem opens .GIT as
	// .git, so a pull that kept it would write into the repository.
	if strings.EqualFold(name, ".git") || isStagingName(name) ||
		(len(parts) == 1 && (strings.HasPrefix(name, StagingPrefix) || (m.reserved != "" && name == m.reserved))) {
		return true
	}
	if _, stage := FolderStageBegan(name); stage && len(parts) == 1 {
		return true
	}
	ignored := false
	for _, p := range m.patterns {
		if p.dirOnly && !isDir {
			continue
		}
		if p.matches(parts) {
			ignored = !p.negate
		}
	}
	return ignored
}

// isStagingName reports whether name is one a sync makes for its own use
// in the directory it syncs: an Apply's staging directory or a git bundle
// on its way in. A sync of a directory above meets them at any depth.
func isStagingName(name string) bool {
	rest, ok := strings.CutPrefix(name, StagingPrefix)
	if !ok {
		return false
	}
	rest = strings.TrimPrefix(rest, "bundle-")
	return isUUID(rest)
}

func (p pattern) matches(parts []string) bool {
	if p.anchored {
		return globSegments(parts, p.segments)
	}
	// An unanchored pattern has one segment and matches the name at any
	// depth.
	ok, _ := path.Match(p.segments[0], parts[len(parts)-1])
	return ok
}

// globSegments matches path segments against pattern segments, '**'
// spanning zero or more segments.
func globSegments(parts, pat []string) bool {
	if len(pat) == 0 {
		return len(parts) == 0
	}
	if pat[0] == "**" {
		rest := pat[1:]
		if len(rest) == 0 {
			return len(parts) > 0
		}
		for skip := 0; skip <= len(parts); skip++ {
			if globSegments(parts[skip:], rest) {
				return true
			}
		}
		return false
	}
	if len(parts) == 0 {
		return false
	}
	if ok, _ := path.Match(pat[0], parts[0]); !ok {
		return false
	}
	return globSegments(parts[1:], pat[1:])
}

// escapeGlob escapes the glob characters of a literal path (a directory
// named app/[slug] or notes[), so a rebased pattern matches it as named.
func escapeGlob(p string) string {
	var b strings.Builder
	for _, r := range p {
		switch r {
		case '\\', '*', '?', '[':
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// ParseIgnoreFile reads an ignore file found in dir (root-relative, "." for
// the root) and returns its patterns rewritten relative to the root, as a
// nested .gitignore applies only beneath its own directory.
func ParseIgnoreFile(dir string, data []byte) ([]string, error) {
	return parseIgnoreFile(dir, data, false)
}

func parseIgnoreFile(dir string, data []byte, fold bool) ([]string, error) {
	patterns, err := readPatterns(data, fold)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path.Join(dir, ".gitignore"), err)
	}
	var out []string
	for _, p := range patterns {
		out = append(out, rebase(dir, p))
	}
	return out, nil
}

// readPatterns reads an ignore file's patterns, for letters in any case with
// fold.
func readPatterns(data []byte, fold bool) ([]pattern, error) {
	var out []pattern
	sc := bufio.NewScanner(bytes.NewReader(bytes.TrimPrefix(data, []byte("\ufeff"))))
	sc.Buffer(make([]byte, 0, 4096), MaxPatternBytes+1)
	for sc.Scan() {
		p, ok, err := parsePattern(strings.TrimRight(sc.Text(), "\r"))
		if err != nil || !ok {
			continue // git skips a line it cannot read; so does sync
		}
		for i, s := range p.segments {
			if fold {
				p.segments[i] = foldSegment(s)
			}
		}
		out = append(out, p)
	}
	if err := sc.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return nil, fmt.Errorf("an ignore line is over %d bytes", MaxPatternBytes)
		}
		return nil, err
	}
	return out, nil
}

// rebase writes p, read from an ignore file in dir, as a root-relative line.
func rebase(dir string, p pattern) string {
	dir = escapeGlob(dir)
	body := strings.Join(p.segments, "/")
	switch {
	case dir == "." && p.anchored:
		body = "/" + body
	case dir != "." && p.anchored:
		body = "/" + dir + "/" + body
	case dir != ".":
		body = "/" + dir + "/**/" + body
	}
	if p.dirOnly {
		body += "/"
	}
	if p.negate {
		body = "!" + body
	} else if strings.HasPrefix(body, "!") || strings.HasPrefix(body, "#") {
		body = `\` + body
	}
	return body
}
