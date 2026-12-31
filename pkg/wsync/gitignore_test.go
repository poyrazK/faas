package wsync

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// gitRepo makes a repository with files, away from the machine's own Git
// settings.
func gitRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_SYSTEM", os.DevNull)
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	top := t.TempDir()
	runGit(t, top, "init", "-q")
	runGit(t, top, "config", "core.ignorecase", "false")
	putFiles(t, top, files)
	return top
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return string(out)
}

func putFiles(t *testing.T, top string, files map[string]string) {
	t.Helper()
	for p, text := range files {
		p = filepath.Join(top, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// localTree lists what a sync of dir sends.
func localTree(t *testing.T, dir string) []string {
	t.Helper()
	m, err := LocalMatcher(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	res, err := Scan(context.Background(), openRoot(t, dir), ".", ScanOptions{Matcher: m, ReadIgnoreFiles: true})
	if err != nil {
		t.Fatal(err)
	}
	again, err := NewMatcher(res.Matcher.Patterns()) // what the sandbox gets
	if err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, e := range res.Entries {
		if out = append(out, e.Path); again.Ignored(e.Path, false) {
			t.Errorf("the sandbox would skip %s, which is synced here: %q", e.Path, res.Matcher.Patterns())
		}
	}
	return out
}

func gitTree(t *testing.T, dir string) []string {
	t.Helper()
	out := strings.Split(strings.TrimSuffix(runGit(t, dir, "ls-files", "-o", "--exclude-standard", "-z"), "\x00"), "\x00")
	out = slices.DeleteFunc(out, func(p string) bool { return p == "" })
	slices.Sort(out)
	return out
}

// TestLocalMatcher: a sync skips what Git skips there, whichever directory
// of the repository it starts in.
type localCase struct {
	name, dir string
	files     map[string]string
	config    map[string]string
	want      string // not Git's own answer, when given
}

// localCases are also written to the vectors, so the SDKs' ports run them.
var localCases = []localCase{
	{name: "ignore files above", dir: "apps/web", files: map[string]string{".gitignore": ".env\n/apps/web/local.db\n/apps/*/gen/\napps/**/deep.txt\n/README\nweb.txt\n",
		"apps/.gitignore": "cache/\n/web/one\n", "apps/web/.gitignore": "!keep.env\n", "apps/web/.env": "", "apps/web/x/.env": "", "apps/web/local.db": "", "apps/web/x/local.db": "",
		"apps/web/gen/a": "", "apps/web/x/gen/a": "", "apps/web/x/y/deep.txt": "", "apps/web/README": "", "apps/web/cache/a": "", "apps/web/one": "", "apps/web/x/one": "", "apps/web/a.js": ""}},
	{name: "a deeper file wins", dir: "apps/web", files: map[string]string{".gitignore": "*.gen\n", "apps/.gitignore": "!b.gen\n", "apps/web/.gitignore": "!ok.gen\n",
		"apps/web/ok.gen": "", "apps/web/b.gen": "", "apps/web/no.gen": ""}},
	{name: "everything but one directory", dir: "apps/web", files: map[string]string{".gitignore": "/*\n!/apps/\n/apps/*\n!/apps/web/\n/apps/web/*\n!/apps/web/src/\n", "apps/web/src/a": "", "apps/web/b": ""}},
	{name: "the user's and the repository's own lists", dir: "sub", files: map[string]string{"excludes": "*.mine\n/sub/top\n", ".git/info/exclude": "*.ours\n!a.mine\n",
		"sub/a.mine": "", "sub/b.mine": "", "sub/c.ours": "", "sub/top": "", "sub/x/top": ""}, config: map[string]string{"core.excludesFile": "excludes"}},
	{name: "Git's grammar", dir: ".", files: map[string]string{".gitignore": "\ufeff.env\r\n[!a-c]x\r\n[]q]y\n[a-]z\n[-b]w\ntrail\\ \nplain   \nin side\n[\nab//c\n",
		".env": "", "ax": "", "dx": "", "]y": "", "qy": "", "ry": "", "-z": "", "az": "", "bz": "", "-w": "", "aw": "", "trail ": "", "trail": "", "plain": "", "in side": ""}},
	{name: "letter case", dir: "Sub", files: map[string]string{".gitignore": "secrets/\n*.LOG\n/sub/top\n[a-c]lass\n[^d]not\n!KEEP.log\n",
		"Sub/Secrets/k": "", "Sub/a.log": "", "Sub/TOP": "", "Sub/Blass": "", "Sub/Dlass": "", "Sub/Dnot": "", "Sub/xnot": "", "Sub/keep.LOG": "", "Sub/n/.gitignore": "MINE\n", "Sub/n/mine": ""},
		config: map[string]string{"core.ignorecase": "true"}},
	{name: "a directory the user named although it is ignored", dir: "out/web", files: map[string]string{".gitignore": "out/\n*.key\n", "out/web/a": "", "out/web/b.key": "", "out/web/out/c": ""}, want: "a out/c"},
	{name: "only some files are kept", dir: "pkg/sub", files: map[string]string{".gitignore": "*\n!*/\n!*.go\n", "pkg/sub/.env": "", "pkg/sub/a.go": "", "pkg/sub/x/.env": "", "pkg/sub/x/b.go": ""}},
	{name: "only some files are kept, in an ignored directory the user named", dir: "vendor", files: map[string]string{".gitignore": "*\n!*/\n!*.go\nvendor/\n", "vendor/.env": "", "vendor/a.go": ""}, want: "a.go"},
	{name: "everything is ignored", dir: "code", files: map[string]string{".gitignore": "*\n.env\n", "code/a": "", "code/.env": ""}, want: "a"},
	{name: "gregaleignore, above and nested", dir: "apps/web", files: map[string]string{".gregaleignore": "big\n", "apps/web/big": "", "apps/web/x/.gregaleignore": "small\n!big\n", "apps/web/x/small": "", "apps/web/x/big": "", "apps/web/small": ""},
		want: "small x/.gregaleignore x/big"},
}

func TestLocalMatcher(t *testing.T) {
	for _, c := range localCases {
		t.Run(c.name, func(t *testing.T) {
			top := gitRepo(t, c.files)
			for k, v := range c.config {
				runGit(t, top, "config", k, v)
			}
			dir := filepath.Join(top, filepath.FromSlash(c.dir))
			want := gitTree(t, dir)
			if c.want != "" {
				want = strings.Split(c.want, " ")
			}
			if got := localTree(t, dir); !slices.Equal(got, want) {
				t.Fatalf("synced  %q\nwant    %q", got, want)
			}
		})
	}
}

// TestLocalMatcherWorktrees: a linked worktree and a submodule read the lists
// of their own repository, and a directory outside any is synced as before.
func TestLocalMatcherWorktrees(t *testing.T) {
	top := gitRepo(t, map[string]string{"a": "", ".git/info/exclude": "*.ours\n"})
	runGit(t, top, "add", "a")
	runGit(t, top, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "one")
	tree := filepath.Join(t.TempDir(), "tree")
	runGit(t, top, "worktree", "add", "-q", tree)
	putFiles(t, tree, map[string]string{"sub/x.ours": "", "sub/y": ""})
	if got := localTree(t, filepath.Join(tree, "sub")); !slices.Equal(got, []string{"y"}) {
		t.Errorf("worktree: %q", got)
	}
	putFiles(t, top, map[string]string{".gitignore": "y\n", "lib/y": "", "lib/z.ours": ""})
	if err := os.MkdirAll(filepath.Join(top, ".git/modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	runGit(t, filepath.Join(top, "lib"), "init", "-q", "--separate-git-dir", filepath.Join(top, ".git", "modules", "lib"))
	if got := localTree(t, filepath.Join(top, "lib")); !slices.Equal(got, []string{"y", "z.ours"}) {
		t.Errorf("submodule: %q", got)
	}
	plain := t.TempDir()
	putFiles(t, plain, map[string]string{".gitignore": "y\n", "lib/y": ""})
	if got := localTree(t, filepath.Join(plain, "lib")); !slices.Equal(got, []string{"y"}) {
		t.Errorf("no repository: %q", got)
	}
}

// TestLocalMatcherEmptyExcludesFile: an empty core.excludesFile names no file,
// so the default one is not read either.
func TestLocalMatcherEmptyExcludesFile(t *testing.T) {
	top := gitRepo(t, map[string]string{"a.foo": ""})
	putFiles(t, os.Getenv("XDG_CONFIG_HOME"), map[string]string{"git/ignore": "*.foo\n"})
	if got := localTree(t, top); len(got) != 0 {
		t.Fatalf("the default file is not read: %q", got)
	}
	runGit(t, top, "config", "core.excludesFile", "")
	if got, want := localTree(t, top), gitTree(t, top); !slices.Equal(got, want) || len(got) != 1 {
		t.Fatalf("synced %q, Git %q", got, want)
	}
}

// TestLocalMatcherUnreadable: a list that cannot be read stops the sync, for
// it may name a secret.
func TestLocalMatcherUnreadable(t *testing.T) {
	top := gitRepo(t, map[string]string{".gitignore": ".env\n", "sub/.env": ""})
	file := filepath.Join(top, ".gitignore")
	if err := os.Chmod(file, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := os.ReadFile(file); err == nil {
		t.Skip("this user reads every file")
	}
	if _, err := LocalMatcher(context.Background(), filepath.Join(top, "sub")); err == nil {
		t.Fatal("no error")
	}
}

// TestLocalMatcherLikeGit compares random trees and ignore files with Git.
func TestLocalMatcherLikeGit(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	pick := func(from ...string) string { return from[r.IntN(len(from))] }
	name := func() string { return pick("a", "b", "ab", "E", "c.o", "x y", "[d]") }
	segment := func() string {
		return pick("a", "b", "*", "?", "a*", "*.o", "[ab]", "[!a]", "[^b]", "[a-c]*", "**", "E", "e", "[d-f]", "[!d-f]", `\a`, `\[d]`, "x y", "*b", "[]a]")
	}
	for round := range 20 {
		fold := round%2 == 1
		files := map[string]string{}
		for range 14 {
			p := name()
			for range r.IntN(4) {
				p = path.Join(p, name())
			}
			files[p] = ""
		}
		// A path cannot be both a file and a directory.
		for p := range files {
			for q := range files {
				if strings.HasPrefix(strings.ToLower(q), strings.ToLower(p)+"/") {
					delete(files, p)
				}
			}
		}
		dirs := []string{"."}
		for p := range files {
			for d := path.Dir(p); d != "."; d = path.Dir(d) {
				dirs = append(dirs, d)
			}
		}
		slices.Sort(dirs)
		dirs = slices.Compact(dirs)
		for range 3 {
			var text strings.Builder
			for range 1 + r.IntN(4) {
				p := segment()
				for range r.IntN(3) {
					p += "/" + segment()
				}
				_, _ = fmt.Fprintf(&text, "%s%s%s%s\n", pick("", "", "!"), pick("", "/"), p, pick("", "", "/"))
			}
			files[path.Join(dirs[r.IntN(len(dirs))], ".gitignore")] = text.String()
		}
		top := gitRepo(t, files)
		runGit(t, top, "config", "core.ignorecase", fmt.Sprint(fold))
		for _, d := range dirs {
			dir := filepath.Join(top, filepath.FromSlash(d))
			if d != "." && exec.Command("git", "-C", top, "check-ignore", "-q", "--no-index", d).Run() == nil {
				continue // the user named it although it is ignored
			}
			if got, want := localTree(t, dir), gitTree(t, dir); !slices.Equal(got, want) {
				t.Errorf("round %d, fold %v, %s:\nsynced  %q\nGit     %q\nfiles   %q", round, fold, d, got, want, files)
				return
			}
		}
	}
}
