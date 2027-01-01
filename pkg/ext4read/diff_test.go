package ext4read_test

// adr: 20261228053000 amendment 1 — two versions of a volume are compared by
// name: what was added, removed or changed is found, and nothing else is.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/ext4read"
)

func diff(t *testing.T, from, to *ext4read.FS, p string, scan, most int) (changes []string, whole bool) {
	t.Helper()
	whole, err := ext4read.Diff(context.Background(), from, to, p, scan, time.Now().Add(time.Minute), func(c ext4read.Change) bool {
		if len(changes) == most {
			return false
		}
		mark := "~"
		switch {
		case c.From == nil:
			mark = "+"
		case c.To == nil:
			mark = "-"
		}
		changes = append(changes, mark+c.Path)
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	return changes, whole
}

// edited copies img and runs a debugfs script on the copy.
func edited(t *testing.T, img, script string) string {
	t.Helper()
	data, err := os.ReadFile(img)
	if err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "edited.ext4")
	if err := os.WriteFile(out, data, 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, script, "debugfs", "-w", "-f", "-", out)
	return out
}

func TestDiff(t *testing.T) {
	src := t.TempDir()
	for _, p := range []string{"a", "dir/same", "dir/sub/x", "gone/deep/y", "mode", "kind", "z"} {
		write(t, filepath.Join(src, p), []byte(p))
	}
	if err := os.Symlink("a", filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	for i := range 2500 {
		write(t, filepath.Join(src, fmt.Sprintf("many/%05d", i)), nil)
	}
	img := mkfs(t, src, "64M")
	local := filepath.Join(t.TempDir(), "local")
	write(t, local, []byte("b"))
	before := open(t, img)
	after := open(t, edited(t, img, strings.Join([]string{
		"rm /a", "write " + local + " /a", "sif /a generation 7", // same size, maybe the same second and inode
		"rm /gone/deep/y", "rmdir /gone/deep", "rmdir /gone",
		"mkdir /new", "write " + local + " /new/one",
		"sif /mode mode 0100600", "rm /kind", "mkdir /kind",
		"rm /link", "symlink /link z", "ln /z /zz", "unlink /z",
		"rm /many/01234", "write " + local + " /many/01234x", "rm /dir/sub/x", ""}, "\n")))

	want := []string{"~/a", "-/dir/sub/x", "-/gone", "~/kind", "~/link", "-/many/01234", "+/many/01234x", "~/mode", "+/new", "-/z", "+/zz"}
	if got, whole := diff(t, before, after, "/", 1<<20, 1<<20); !slices.Equal(got, want) || !whole {
		t.Fatalf("changes = %v whole %v, want %v", got, whole, want)
	}
	if got, whole := diff(t, after, after, "/", 1<<20, 1<<20); len(got) != 0 || !whole {
		t.Fatalf("a version differs from itself: %v %v", got, whole)
	}
	for p, want := range map[string][]string{"/dir": {"-/dir/sub/x"}, "gone/": {"-/gone"}, "/gone/deep/y": {"-/gone/deep/y"}, "/a": {"~/a"}, "/dir/same": nil, "/new/one": {"+/new/one"}} {
		if got, whole := diff(t, before, after, p, 1<<20, 1<<20); !slices.Equal(got, want) || !whole {
			t.Fatalf("%s: %v whole %v, want %v", p, got, whole, want)
		}
	}
	// Cut short by changes, entries or time, it says so.
	if got, whole := diff(t, before, after, "/", 1<<20, 3); len(got) != 3 || whole {
		t.Fatalf("3 changes at most: %v %v", got, whole)
	}
	if got, whole := diff(t, before, after, "/", 100, 1<<20); len(got) == 0 || whole {
		t.Fatalf("100 entries at most: %v %v", got, whole)
	}
	if whole, err := ext4read.Diff(context.Background(), before, after, "/", 1<<20, time.Now().Add(-time.Second), func(ext4read.Change) bool { return true }); whole || err != nil {
		t.Fatalf("past the deadline: %v %v", whole, err)
	}
	if _, err := ext4read.Diff(context.Background(), before, after, "/nothing", 1, time.Now(), nil); !errors.Is(err, ext4read.ErrNotFound) {
		t.Fatalf("a path neither has: %v", err)
	}
}
