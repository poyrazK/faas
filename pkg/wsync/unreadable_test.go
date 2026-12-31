package wsync

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// closeOff takes the permissions of name, for as long as the test runs.
func closeOff(t *testing.T, dir, name string, mode os.FileMode) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a user whose permissions count")
	}
	full := filepath.Join(dir, name)
	if err := os.Chmod(full, mode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(full, 0o700) })
}

// TestScanUnreadableIgnoreFile: a nested ignore file that cannot be read may
// name a secret, so the scan stops. In a directory that cannot be entered
// there is nothing to send, and it is skipped.
func TestScanUnreadableIgnoreFile(t *testing.T) {
	scan := func(dir string) (ScanResult, error) {
		return Scan(context.Background(), openRoot(t, dir), ".", ScanOptions{SkipUnreadable: true, ReadIgnoreFiles: true, Dirs: true})
	}
	for _, name := range RootIgnoreFiles {
		dir := t.TempDir()
		putFiles(t, dir, map[string]string{"svc/" + name: ".env\n", "svc/.env": "secret", "a": ""})
		closeOff(t, dir, "svc/"+name, 0)
		if _, err := scan(dir); err == nil || !strings.Contains(err.Error(), "svc/"+name) {
			t.Errorf("%s: %v", name, err)
		}
	}
	dir := t.TempDir()
	putFiles(t, dir, map[string]string{"listed/.gitignore": ".env\n", "listed/.env": "secret", "a": ""})
	if err := os.MkdirAll(filepath.Join(dir, "odd/.gitignore"), 0o755); err != nil {
		t.Fatal(err)
	}
	closeOff(t, dir, "listed", 0o400)
	res, err := scan(dir)
	if err != nil || len(res.Entries) != 1 || !slices.Equal(res.Skipped, []Skipped{{Path: "listed", Reason: SkippedUnreadable}}) {
		t.Errorf("%+v, %v", res, err)
	}
}

// TestKeepTrackedUnreadableIgnoreFile: the same for the .gregaleignore of a
// directory the scan does not enter.
func TestKeepTrackedUnreadableIgnoreFile(t *testing.T) {
	dir := t.TempDir()
	putFiles(t, dir, map[string]string{"dist/.gregaleignore": "key\n", "dist/key": "secret"})
	closeOff(t, dir, "dist/.gregaleignore", 0)
	m, err := NewMatcher([]string{"dist/"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.KeepTracked(openRoot(t, dir), []string{"dist/key"}); err == nil {
		t.Error("no error")
	}
}

func TestScanTooManyUnreadable(t *testing.T) {
	u := ScanResult{Rules: &Matcher{}}
	for i := range MaxPatterns + 1 {
		u.Skipped = append(u.Skipped, Skipped{Path: fmt.Sprintf("m/%d", i), Reason: SkippedUnreadable})
	}
	if err := u.excludeUnreadable(); err == nil || !strings.Contains(err.Error(), "cannot be read, such as m/0, ") {
		t.Error(err)
	}
}

func TestUnreadableHold(t *testing.T) {
	u := Unreadable{"f": true, "d": true}
	index := func(names ...string) Index {
		out := Index{}
		for _, p := range names {
			out[p] = Entry{Path: p, Type: TypeFile, Hash: HashLink(p)}
		}
		return out
	}
	base, local, remote := index("f", "d/a/b", "dd", "g"), index("dd"), index("g")
	if n := u.Hold(base, local, remote); n != 2 {
		t.Errorf("held %d", n)
	}
	plan := PlanSync(base, local, remote, DirectionBoth, OnConflictFail)
	if len(plan.Pull) != 1 || plan.Pull[0].Path != "dd" || len(plan.Push) != 1 || plan.Push[0].Path != "g" {
		t.Errorf("%+v", plan)
	}
	if next := plan.NextBase(base, local, remote); len(next) != 2 || next["f"].Hash == "" || next["d/a/b"].Hash == "" {
		t.Errorf("next record %v", next)
	}
	dirs := DirPlan{Base: []string{"x"}}
	u.HoldDirs(&dirs, []string{"d/empty", "gone", "x"})
	if !slices.Equal(dirs.Base, []string{"d/empty", "x"}) {
		t.Errorf("directories %q", dirs.Base)
	}
	if u.Reviewed(Selection{{Path: "f"}, {Path: "g", Version: "v"}}) != nil || u.Reviewed(Selection{{Path: "d/a", Version: "v"}}) == nil {
		t.Error("only a reviewed version of an unreadable path is refused")
	}
}
