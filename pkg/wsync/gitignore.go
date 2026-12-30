package wsync

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// LocalMatcher is what a sync of the local directory dir skips before the
// scan adds the nested ignore files. In a Git repository that is what Git
// skips there too: the user's and the repository's own exclude lists and the
// ignore files of every directory above dir, up to the repository's top. Each
// later list wins: DefaultIgnore, those, then dir's own ignore files.
func LocalMatcher(ctx context.Context, dir string) (*Matcher, error) {
	dir, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return nil, err
	}
	lines := slices.Clone(DefaultIgnore)
	repo, inside := findRepo(dir)
	fold := false
	var ownLines []string // those of .gregaleignore files
	read := func(at, name string, below []string) (err error) {
		had := len(lines)
		if lines, err = appendIgnoreFile(lines, filepath.Join(at, name), below, fold); err == nil && name == OwnIgnoreFile {
			ownLines = append(ownLines, lines[had:]...)
		}
		return err
	}
	if repo.top != "" {
		fold = gitConfig(ctx, dir, "bool", "core.ignorecase") == "true"
		for _, file := range []string{gitExcludesFile(ctx, dir, repo.top), filepath.Join(repo.gitDir, "info", "exclude")} {
			if lines, err = appendIgnoreFile(lines, file, inside, fold); err != nil {
				return nil, err
			}
		}
		for i := range inside {
			at := filepath.Join(append([]string{repo.top}, inside[:i]...)...)
			for _, name := range RootIgnoreFiles {
				if err := read(at, name, inside[i:]); err != nil {
					return nil, err
				}
			}
		}
	}
	for _, name := range RootIgnoreFiles {
		if err := read(dir, name, nil); err != nil {
			return nil, err
		}
	}
	m, err := NewMatcher(lines)
	if err != nil {
		return nil, err
	}
	m.fold = fold
	own, err := NewMatcher(ownLines)
	if err != nil {
		return nil, err
	}
	m.own = own.patterns
	return m, nil
}

// appendIgnoreFile adds the patterns of file, which stands above the synced
// directory by the segments of below. One that is missing or no regular file
// adds none, as in Git. One that cannot be read is an error: what it would
// have kept here must not be sent.
func appendIgnoreFile(lines []string, file string, below []string, fold bool) ([]string, error) {
	if file == "" {
		return lines, nil
	}
	info, err := os.Stat(file)
	if errors.Is(err, fs.ErrNotExist) || err == nil && !info.Mode().IsRegular() {
		return lines, nil
	}
	var data []byte
	if err == nil {
		data, err = os.ReadFile(file)
	}
	if err != nil {
		return nil, fmt.Errorf("read the ignore file: %w", err)
	}
	patterns, err := readPatterns(data, fold)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", file, err)
	}
	for _, p := range patterns {
		for _, q := range p.beneath(below) {
			lines = append(lines, rebase(".", q))
		}
	}
	return lines, nil
}

// beneath are the patterns that do in the directory below what p does in the
// one above it. A pattern that ignores the directory itself, or one between,
// has none: the user named that directory to be synced.
func (p pattern) beneath(below []string) []pattern {
	if len(below) == 0 {
		return []pattern{p}
	}
	if !p.negate {
		for i := range below {
			if p.matches(below[:i+1]) {
				return nil
			}
		}
	}
	if !p.anchored {
		return []pattern{p}
	}
	var out []pattern
	for _, rest := range restBeneath(p.segments, below) {
		q := p
		q.segments = rest
		out = append(out, q)
	}
	return out
}

// restBeneath are the ways pat can go on once it matched all of dir.
func restBeneath(pat, dir []string) [][]string {
	switch {
	case len(pat) == 0:
		return nil
	case len(dir) == 0:
		return [][]string{pat}
	case pat[0] == "**":
		return append(restBeneath(pat, dir[1:]), restBeneath(pat[1:], dir)...)
	}
	if ok, _ := path.Match(pat[0], dir[0]); !ok {
		return nil
	}
	return restBeneath(pat[1:], dir[1:])
}

// localRepo is the repository a directory is in; gitDir is the one its
// worktrees share.
type localRepo struct{ top, gitDir string }

// findRepo walks up from dir, as Git does, and answers its repository and
// the segments from that one's top to dir. It does without Git, whose
// absence must not send what an ignore file keeps here.
func findRepo(dir string) (repo localRepo, inside []string) {
	for at := dir; ; {
		if gitDir := gitDirOf(at); gitDir != "" {
			return localRepo{top: at, gitDir: gitDir}, inside
		}
		up := filepath.Dir(at)
		if up == at {
			return localRepo{}, nil
		}
		inside = append([]string{filepath.Base(at)}, inside...)
		at = up
	}
}

// gitDirOf is the Git directory of a repository, worktree or submodule whose
// top is dir, or "".
func gitDirOf(dir string) string {
	gitDir := filepath.Join(dir, ".git")
	if data, err := os.ReadFile(gitDir); err == nil {
		target, ok := strings.CutPrefix(strings.TrimSpace(string(data)), "gitdir:")
		if !ok {
			return ""
		}
		gitDir = under(dir, strings.TrimSpace(target))
	}
	if _, err := os.Stat(filepath.Join(gitDir, "HEAD")); err != nil {
		return ""
	}
	if data, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
		return under(gitDir, strings.TrimSpace(string(data)))
	}
	return gitDir
}

func under(dir, p string) string {
	if filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(dir, p)
}

// gitExcludesFile is the user's own ignore file, or "".
func gitExcludesFile(ctx context.Context, dir, top string) string {
	if file := gitConfig(ctx, dir, "path", "core.excludesFile"); file != "" {
		return under(top, file)
	}
	config := os.Getenv("XDG_CONFIG_HOME")
	if config == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return ""
		}
		config = filepath.Join(home, ".config")
	}
	return filepath.Join(config, "git", "ignore")
}

// gitConfig reads one Git setting, or "" when it is not set.
func gitConfig(ctx context.Context, dir, kind, key string) string {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "config", "--type="+kind, "--get", key)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(string(out), "\n")
}

// canonicalSegment writes a pattern's segment, which may use Git's grammar,
// in path.Match's. Both sides of a sync read the result alike, a sandbox from
// before this function included.
func canonicalSegment(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\\':
			b.WriteByte(s[i])
			if i++; i < len(s) {
				b.WriteByte(s[i])
			}
		case '[':
			end := classEnd(s, i)
			if end < 0 {
				return s // not a pattern: the caller refuses it
			}
			b.WriteString(canonicalClass(s[i+1 : end]))
			i = end
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// classEnd is where the character class that opens at i closes: a ']' first
// in it stands for itself.
func classEnd(s string, i int) int {
	i++
	if i < len(s) && (s[i] == '!' || s[i] == '^') {
		i++
	}
	for first := true; i < len(s); i++ {
		switch {
		case s[i] == '\\':
			i++
		case s[i] == ']' && !first:
			return i
		}
		first = false
	}
	return -1
}

// canonicalClass writes a class's inside with '^' to negate it, and escapes
// a ']' and a '-' that stand for themselves.
func canonicalClass(in string) string {
	out := "["
	if in[0] == '!' || in[0] == '^' {
		out, in = "[^", in[1:]
	}
	for i := 0; i < len(in); i++ {
		switch c := in[i]; {
		case c == '\\' && i+1 < len(in):
			out += in[i : i+2]
			i++
		case c == ']', c == '-' && (i == 0 || i == len(in)-1):
			out += `\` + string(rune(c))
		default:
			out += in[i : i+1]
		}
	}
	return out + "]"
}

// foldSegment makes a canonical segment match its ASCII letters in either
// case, which the other side needs no switch for.
func foldSegment(s string) string {
	var b strings.Builder
	class := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case class:
			lo, next := patternChar(s, i)
			hi := lo
			if next < len(s) && s[next] == '-' {
				hi, next = patternChar(s, next+1)
			}
			b.WriteString(s[i:next])
			if other, ok := otherCase(lo); ok {
				if end, ok := otherCase(hi); ok && (lo < 'a') == (hi < 'a') {
					b.WriteByte(other)
					if hi != lo {
						b.WriteByte('-')
						b.WriteByte(end)
					}
				}
			}
			i = next - 1
			if next < len(s) && s[next] == ']' {
				b.WriteByte(']')
				class, i = false, next
			}
		case c == '[':
			b.WriteByte(c)
			if class = true; i+1 < len(s) && s[i+1] == '^' {
				b.WriteByte('^')
				i++
			}
		default:
			letter, next := patternChar(s, i)
			if other, ok := otherCase(letter); ok {
				b.Write([]byte{'[', letter, other, ']'})
			} else {
				b.WriteString(s[i:next])
			}
			i = next - 1
		}
	}
	return b.String()
}

// patternChar reads the character at i, escaped or not, and where the next one
// starts.
func patternChar(s string, i int) (byte, int) {
	if s[i] == '\\' && i+1 < len(s) {
		return s[i+1], i + 2
	}
	return s[i], i + 1
}

func otherCase(c byte) (byte, bool) {
	if 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' {
		return c ^ 0x20, true
	}
	return c, false
}
