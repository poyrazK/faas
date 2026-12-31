package main_test

import (
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"golang.org/x/text/unicode/norm"
)

// adr: 20261218140941

// syncStep is something a person does to a repository, or an agent in the
// sandbox does to its copy, between two syncs.
type syncStep struct {
	name string
	do   func(e syncEditor)
}

// syncEditor changes one of the two copies.
type syncEditor struct {
	t   *testing.T
	dir string
	git func(args ...string) string
}

func (e syncEditor) write(files map[string]string) {
	e.t.Helper()
	writeFiles(e.t, e.dir, files)
}

func (e syncEditor) must(err error) {
	e.t.Helper()
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e syncEditor) at(name string) string { return filepath.Join(e.dir, filepath.FromSlash(name)) }

func (e syncEditor) commit() {
	e.git("add", "-A")
	e.git("commit", "-qm", "step")
}

// syncSteps work in either copy.
var syncSteps = []syncStep{
	{"names of every kind", func(e syncEditor) {
		e.write(map[string]string{norm.NFD.String("café-ığ.txt"): "1", "日本/語.txt": "2", "sp ace & $x;'q'.txt": "3", "-dash": "4", "#hash": "5", "!bang": "6",
			"[a]*?.txt": "7", "trail ": "8", "deep/a/b/c/d/e/f": "9", ".hidden/.x": "10", "empty": ""})
	}},
	{"an executable and back", func(e syncEditor) {
		e.write(map[string]string{"run.sh": "#!/bin/sh\n", "plain": "x"})
		e.must(os.Chmod(e.at("run.sh"), 0o755))
	}},
	{"modes trade places", func(e syncEditor) {
		e.must(os.Chmod(e.at("run.sh"), 0o644))
		e.must(os.Chmod(e.at("plain"), 0o755))
	}},
	{"links", func(e syncEditor) {
		e.write(map[string]string{"dir/target": "t"})
		for name, target := range map[string]string{"in": "dir/target", "dirlink": "dir", "broken": "nowhere"} {
			e.must(os.Symlink(target, e.at(name)))
		}
	}},
	{"a link becomes a file, a file a link", func(e syncEditor) {
		e.must(os.Remove(e.at("in")))
		e.must(os.Remove(e.at("plain")))
		e.write(map[string]string{"in": "a file now"})
		e.must(os.Symlink("in", e.at("plain")))
	}},
	{"a file and a directory trade places", func(e syncEditor) {
		e.write(map[string]string{"file": "f", "folder/in": "i"})
	}},
	{"a file and a directory traded places", func(e syncEditor) {
		e.must(os.RemoveAll(e.at("file")))
		e.must(os.RemoveAll(e.at("folder")))
		e.write(map[string]string{"file/in": "i", "folder": "f"})
	}},
	{"names that differ in case", func(e syncEditor) { e.write(map[string]string{"Case/Foo.txt": "c", "Case/other": "o"}) }},
	{"a rename in case only", func(e syncEditor) {
		e.must(os.Rename(e.at("Case/Foo.txt"), e.at("Case/foo.txt")))
	}},
	{"a folder renamed in case only", func(e syncEditor) {
		e.must(os.Rename(e.at("Case"), e.at("case")))
	}},
	{"ignore rules", func(e syncEditor) {
		e.write(map[string]string{"rules/.gitignore": "*.tmp\nbuild/\n!pkg/build/\n/only-top\nlogs/**\n!logs/keep/\nsp\\ ace\n[!a-c]x\n**/deep/f\na/**/z\nfoo/*\n!foo/bar\n[\n.env\r\n",
			"rules/pkg/build/o": "1", "rules/build/o": "1", "rules/x/build/o": "1", "rules/only-top": "1", "rules/x/only-top": "1", "rules/sub/.gitignore": "!ok.tmp\nz\n",
			"rules/sub/ok.tmp": "1", "rules/sub/no.tmp": "1", "rules/sub/z": "1", "rules/z": "1", "rules/logs/keep/a": "1", "rules/logs/b": "1", "rules/sp ace": "1",
			"rules/ax": "1", "rules/dx": "1", "rules/q/deep/f": "1", "rules/a/b/c/z": "1", "rules/foo/x": "1", "rules/foo/bar": "1", "rules/.env": "secret"})
	}},
	{"a rewrite of everything", func(e syncEditor) {
		e.must(fs.WalkDir(os.DirFS(e.dir), "deep", func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			return os.WriteFile(e.at(p), []byte("again"), 0o644)
		}))
		e.must(os.RemoveAll(e.at("日本")))
	}},
}

// syncStepsHere change what only the local copy decides: the commits, and
// which files the ignore rules leave out.
var syncStepsHere = []syncStep{
	{"a commit", func(e syncEditor) { e.write(map[string]string{"one": "1"}); e.commit() }},
	{"a committed dependency folder", func(e syncEditor) {
		e.write(map[string]string{"node_modules/x/i.js": "x"})
		e.commit()
	}},
	{"a forced ignored file", func(e syncEditor) {
		e.write(map[string]string{"out/.gitignore": "*\n", "out/kept": "k", "out/not": "n"})
		e.git("add", "-f", "out/kept")
		e.git("commit", "-qm", "forced")
	}},
	{"a forced file removed again", func(e syncEditor) { e.git("rm", "-qf", "out/kept"); e.git("commit", "-qm", "gone") }},
	{"line endings from attributes", func(e syncEditor) {
		e.write(map[string]string{".gitattributes": "*.bat eol=crlf\n", "r.bat": "a\r\nb\r\n"})
		e.commit()
	}},
	{"another branch", func(e syncEditor) {
		e.git("switch", "-qc", "topic/x")
		e.write(map[string]string{"topic": "t"})
		e.commit()
	}},
	{"an amended commit", func(e syncEditor) {
		e.write(map[string]string{"topic": "t2"})
		e.git("commit", "-qa", "--amend", "-m", "amended")
	}},
	{"back on the first branch", func(e syncEditor) { e.git("switch", "-q", "main") }},
	{"a merge", func(e syncEditor) {
		e.write(map[string]string{"main-only": "m"})
		e.commit()
		e.git("merge", "-q", "--no-edit", "topic/x")
	}},
	{"a detached HEAD", func(e syncEditor) { e.git("switch", "-q", "--detach", "HEAD~1") }},
	{"a branch again, and a folder gone", func(e syncEditor) {
		e.git("switch", "-q", "main")
		e.git("rm", "-rq", "src")
		e.git("commit", "-qm", "no src")
	}},
	{"uncommitted work", func(e syncEditor) {
		e.write(map[string]string{"one": "edited", "new": "untracked"})
		e.must(os.Remove(e.at("topic")))
	}},
}

// TestSandboxSyncScenarios takes one repository through what people and agents
// do to it, with a sync after each step. After every one the sandbox must hold
// the files Git sees here, and nothing Git ignores, and Git must say the same
// in both copies.
func TestSandboxSyncScenarios(t *testing.T) {
	steps := func(t *testing.T, r syncedRepo, dir string, list []syncStep) {
		for _, s := range list {
			if !t.Run(s.name, func(t *testing.T) {
				s.do(syncEditor{t, dir, func(args ...string) string { return r.git(dir, args...) }})
				r.sync(t)
				r.looksTheSame(t)
			}) {
				return // the next step starts from this one's files
			}
		}
	}
	t.Run("here", func(t *testing.T) {
		r := newSyncedRepo(t, false)
		steps(t, r, r.local, slices.Concat(syncSteps, []syncStep{{"commit it all", syncEditor.commit}}, syncStepsHere))
	})
	t.Run("in the sandbox", func(t *testing.T) {
		r := newSyncedRepo(t, false)
		// What an agent adds under rules it wrote itself is ignored once the
		// rules are here, so they come first.
		rules := slices.IndexFunc(syncSteps, func(s syncStep) bool { return s.name == "ignore rules" })
		steps(t, r, r.app, slices.Delete(slices.Clone(syncSteps), rules, rules+1))
	})
}

// TestSandboxSyncKindsOfRepository: a linked worktree, a repository with a
// submodule and one that holds another repository sync like any other.
func TestSandboxSyncKindsOfRepository(t *testing.T) {
	for name, make := range map[string]func(t *testing.T, r *syncedRepo){
		"worktree": func(t *testing.T, r *syncedRepo) {
			tree := filepath.Join(t.TempDir(), "tree")
			r.git(r.local, "worktree", "add", "-qb", "feature", tree)
			tree, err := filepath.EvalSymlinks(tree)
			if err != nil {
				t.Fatal(err)
			}
			r.local = tree
			writeFiles(t, tree, map[string]string{"x.log": "ignored", "here": "h"})
		},
		"submodule": func(t *testing.T, r *syncedRepo) {
			lib := t.TempDir()
			r.git(lib, "init", "-q")
			writeFiles(t, lib, map[string]string{"lib.c": "c", ".gitignore": ".env\n"})
			r.git(lib, "add", "-A")
			r.git(lib, "commit", "-qm", "lib")
			r.git(r.local, "submodule", "--quiet", "add", lib, "lib")
			r.git(r.local, "commit", "-qm", "lib")
			writeFiles(t, r.local, map[string]string{"lib/.env": "secret"})
		},
		"repository inside": func(t *testing.T, r *syncedRepo) {
			writeFiles(t, r.local, map[string]string{"vendor/v": "v"})
			r.git(filepath.Join(r.local, "vendor"), "init", "-q")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newHandoffFixture(t)
			local, git := gitSyncRepos(t)
			local, err := filepath.EvalSymlinks(local)
			if err != nil {
				t.Fatal(err)
			}
			f.local = local
			r := syncedRepo{handedOffRepo{handedOff: handedOff{handoffFixture: f}, app: filepath.Join(f.remote, "app"), git: git}}
			make(t, &r)
			r.sync(t)
			r.looksTheSame(t)
			writeFiles(t, r.app, map[string]string{"a.txt": "theirs"})
			r.sync(t)
			r.looksTheSame(t)
		})
	}
}

// looksTheSame compares the sandbox's files with those Git sees here, and what
// Git says in both copies.
func (r syncedRepo) looksTheSame(t *testing.T) {
	t.Helper()
	want, got := map[string]string{}, map[string]string{}
	r.gitFiles(t, r.local, ".", want)
	err := filepath.WalkDir(r.app, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Name() == ".git" {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(r.app, p)
		got[fileKey(filepath.ToSlash(rel))] = fileState(t, p)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range slices.Sorted(maps.Keys(want)) {
		if got[name] != want[name] {
			t.Errorf("%q is %q in the sandbox, want %q", name, got[name], want[name])
		}
		delete(got, name)
	}
	for _, name := range slices.Sorted(maps.Keys(got)) {
		t.Errorf("the sandbox has %q, which Git ignores or does not have here", name)
	}
	for _, args := range [][]string{{"status", "--porcelain"}, {"rev-parse", "HEAD"}, {"rev-parse", "--abbrev-ref", "HEAD"}} {
		if here, there := r.git(r.local, args...), r.git(r.app, args...); here != there {
			t.Errorf("git %v\nhere:           %q\nin the sandbox: %q", args, here, there)
		}
	}
	if t.Failed() {
		t.Logf("the sync said: %s%s", r.stdout, r.stderr)
	}
}

// gitFiles adds the files Git tracks or would add in the repository at dir,
// and in those inside it.
func (r syncedRepo) gitFiles(t *testing.T, dir, rel string, out map[string]string) {
	t.Helper()
	for name := range strings.SplitSeq(r.git(dir, "ls-files", "-co", "--exclude-standard", "-z"), "\x00") {
		full := filepath.Join(dir, filepath.FromSlash(name))
		info, err := os.Lstat(full)
		switch {
		case name == "" || err != nil:
		case info.IsDir():
			r.gitFiles(t, full, path.Join(rel, name), out)
		default:
			out[fileKey(path.Join(rel, name))] = fileState(t, full)
		}
	}
}

// fileKey is a name as the file system tells names apart: Git may go on
// calling a file by the case it was added in.
func fileKey(name string) string {
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return strings.ToLower(norm.NFC.String(name))
	}
	return name
}

func fileState(t *testing.T, file string) string {
	t.Helper()
	info, err := os.Lstat(file)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		target, err := os.Readlink(file)
		if err != nil {
			t.Fatal(err)
		}
		return "-> " + target
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode()&0o100 != 0 {
		return "x " + string(data)
	}
	return string(data)
}
