package wsync

import (
	"context"
	"math/rand/v2"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// trackedTree is localTree with the repository's tracked files kept.
func trackedTree(t *testing.T, dir string) []string {
	t.Helper()
	m, err := LocalMatcher(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	opts := ScanOptions{Matcher: m, ReadIgnoreFiles: true}
	res, err := Scan(context.Background(), openRoot(t, dir), ".", opts)
	if err != nil {
		t.Fatal(err)
	}
	kept, err := res.Matcher.KeepTracked(openRoot(t, dir), strings.Split(strings.TrimSuffix(runGit(t, dir, "ls-files", "-z"), "\x00"), "\x00"))
	if err != nil {
		t.Fatal(err)
	}
	sent, err := NewMatcher(kept.Patterns()) // what the sandbox gets
	if err != nil {
		t.Fatal(err)
	}
	if res, err = Scan(context.Background(), openRoot(t, dir), ".", ScanOptions{Matcher: sent}); err != nil {
		t.Fatal(err)
	}
	out := []string{}
	for _, e := range res.Entries {
		out = append(out, e.Path)
	}
	return out
}

func TestKeepTracked(t *testing.T) {
	top := gitRepo(t, map[string]string{".gitignore": "dist/\n*.log\n[ab] \\ \n", ".gregaleignore": "secret.log\n",
		"dist/app.js": "", "dist/other.js": "", "dist/x/y/z.js": "", "dist/x/no.js": "", "a.log": "", "b.log": "", "secret.log": "",
		"src/.gitignore": "gen\n", "src/gen/kept": "", "src/gen/not": "", "src/main.go": "", "odd/dist/[a]*?.js": "", "odd/dist/a": "", "a  ": "", "b  ": "",
		"node_modules/m/i.js": "", "node_modules/m/no.js": "",
		"dist/.gregaleignore": "own.env\n", "dist/own.env": "", "dist/x/own.env": "", "dist/x/y/.gregaleignore": "/deep.env\n", "dist/x/y/deep.env": ""})
	runGit(t, top, "--literal-pathspecs", "add", "-f", "dist/app.js", "dist/x/y/z.js", "a.log", "secret.log", "src/gen/kept", "odd/dist/[a]*?.js", "a  ", "node_modules/m/i.js", "dist/own.env", "dist/x/own.env", "dist/x/y/deep.env")
	want := []string{".gitignore", ".gregaleignore", "a  ", "a.log", "dist/app.js", "dist/x/y/z.js", "node_modules/m/i.js", "odd/dist/[a]*?.js", "src/.gitignore", "src/gen/kept", "src/main.go"}
	if got := trackedTree(t, top); !slices.Equal(got, want) {
		t.Errorf("synced %q\nwant   %q", got, want)
	}
	if got := trackedTree(t, filepath.Join(top, "dist")); !slices.Equal(got, []string{".gregaleignore", "app.js", "other.js", "x/no.js", "x/y/.gregaleignore", "x/y/z.js"}) {
		t.Errorf("the ignored directory itself: %q", got)
	}
}

// TestKeepTrackedLikeGit: in random trees, a sync carries what Git tracks or
// would add.
func TestKeepTrackedLikeGit(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	pick := func(from ...string) string { return from[r.IntN(len(from))] }
	for range 12 {
		files := map[string]string{}
		var names []string
		for range 25 {
			parts := []string{}
			for range r.IntN(4) {
				parts = append(parts, pick("a", "b", "c d"))
			}
			name := strings.Join(append(parts, pick("e", "f", "g.o", "h[1]")+strconv.Itoa(r.IntN(3))), "/")
			files[name] = ""
			names = append(names, name)
		}
		for _, at := range []string{"", "a/", "b/"} {
			var lines []string
			for range r.IntN(4) {
				lines = append(lines, pick("", "", "!")+pick("a/", "b", "/a/*", "*.o?", "c d/", "h*", "**/e1", "a/b/"))
			}
			files[at+".gitignore"] = strings.Join(lines, "\n") + "\n"
		}
		top := gitRepo(t, files)
		slices.Sort(names)
		for _, n := range slices.Compact(names) {
			if r.IntN(4) == 0 {
				runGit(t, top, "--literal-pathspecs", "add", "-f", n)
			}
		}
		want := gitTree(t, top)
		want = append(want, strings.Split(strings.TrimSuffix(runGit(t, top, "ls-files", "-z"), "\x00"), "\x00")...)
		want = slices.DeleteFunc(want, func(p string) bool { return p == "" })
		slices.Sort(want)
		if got := trackedTree(t, top); !slices.Equal(got, want) {
			t.Fatalf("synced %q\nwant   %q\nfiles %q", got, want, files)
		}
	}
}
