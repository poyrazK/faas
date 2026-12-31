package guestdisk

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// adr: 20261228053000 amendment 1 — a volume's files are deleted and moved and
// directories made in its image, which e2fsck finds sound after each.

func editImage(t *testing.T) *Session {
	t.Helper()
	img := mkImage(t, func(root string) {
		write(t, filepath.Join(root, "a.txt"), "a")
		write(t, filepath.Join(root, "dir/sub/x"), "x")
		write(t, filepath.Join(root, "dir/y"), "y")
		if err := os.Mkdir(filepath.Join(root, "empty"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("dir", filepath.Join(root, "link")); err != nil {
			t.Fatal(err)
		}
	})
	return openSession(t, img)
}

func TestEdits(t *testing.T) {
	ctx := context.Background()
	remove := func(p string, recursive bool) func(*Session) error {
		return func(s *Session) error { return s.Remove(ctx, p, recursive) }
	}
	move := func(from, to string) func(*Session) error {
		return func(s *Session) error { return s.Move(ctx, from, to, 1000, 1000) }
	}
	mkdir := func(p string) func(*Session) error {
		return func(s *Session) error { return s.Mkdir(ctx, p, 1000, 1000) }
	}
	for _, tc := range []struct {
		name string
		edit func(*Session) error
		want error
		// after is what some paths name then.
		after map[string]Kind
	}{
		{"remove a file", remove("/a.txt", false), nil, map[string]Kind{"/a.txt": Missing}},
		{"remove a symlink, not its target", remove("/link", true), nil, map[string]Kind{"/link": Missing, "/dir/y": Regular}},
		{"remove an empty directory", remove("/empty", false), nil, map[string]Kind{"/empty": Missing}},
		{"remove a tree", remove("/dir", true), nil, map[string]Kind{"/dir": Missing, "/a.txt": Regular}},
		{"a full directory needs recursive", remove("/dir", false), ErrNotEmpty, map[string]Kind{"/dir/y": Regular}},
		{"nothing to remove", remove("/none", true), ErrMissing, nil},
		{"nothing beneath a file", remove("/a.txt/b", true), ErrMissing, nil},
		{"nothing through a symlink", remove("/link/y", true), ErrMissing, map[string]Kind{"/dir/y": Regular}},
		{"rename a file", move("/a.txt", "/b.txt"), nil, map[string]Kind{"/a.txt": Missing, "/b.txt": Regular}},
		{"move a file into new directories", move("/a.txt", "/new/deep/b"), nil, map[string]Kind{"/a.txt": Missing, "/new/deep/b": Regular}},
		{"move a symlink", move("/link", "/dir/l"), nil, map[string]Kind{"/link": Missing, "/dir/l": Symlink}},
		{"rename a directory", move("/dir/sub", "/dir/sub2"), nil, map[string]Kind{"/dir/sub": Missing, "/dir/sub2/x": Regular}},
		{"a directory keeps its parent", move("/dir/sub", "/sub"), ErrMoveDirectory, map[string]Kind{"/dir/sub/x": Regular}},
		{"a directory into itself", move("/dir", "/dir/sub/dir"), ErrMoveDirectory, nil},
		{"nothing is replaced", move("/a.txt", "/dir/y"), ErrExists, map[string]Kind{"/a.txt": Regular}},
		{"onto itself", move("/a.txt", "/a.txt"), ErrExists, map[string]Kind{"/a.txt": Regular}},
		{"nothing to move", move("/none", "/b"), ErrMissing, nil},
		{"move beneath a file", move("/dir/y", "/a.txt/y"), ErrNotDirectory, map[string]Kind{"/dir/y": Regular}},
		{"make directories", mkdir("/p/q/r"), nil, map[string]Kind{"/p/q/r": Directory}},
		{"a directory that is there", mkdir("/dir"), nil, map[string]Kind{"/dir/y": Regular}},
		{"a file is there", mkdir("/a.txt"), ErrExists, nil},
		{"make beneath a file", mkdir("/a.txt/z"), ErrNotDirectory, nil},
		{"make beneath a symlink", mkdir("/link/z"), ErrNotDirectory, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := editImage(t)
			if err := tc.edit(s); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			var paths []string
			for p := range tc.after {
				paths = append(paths, p)
			}
			got, err := s.Inspect(ctx, paths, nil)
			if err != nil {
				t.Fatal(err)
			}
			for p, kind := range tc.after {
				if got[p].Kind != kind {
					t.Errorf("%s is a %s, want %s", p, got[p].Kind, kind)
				}
			}
			fsckClean(t, s.image)
		})
	}
}

func TestMkdirOwner(t *testing.T) {
	s := editImage(t)
	if err := s.Mkdir(context.Background(), "/p/q", 1000, 1001); err != nil {
		t.Fatal(err)
	}
	got, err := s.Inspect(context.Background(), []string{"/p", "/p/q"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for p, e := range got {
		if e.UID != 1000 || e.GID != 1001 || e.Mode != 0o755 {
			t.Errorf("%s = %+v", p, e)
		}
	}
}

// A directory without room for one more name grows, indexed or not.
func TestMoveIntoAFullDirectory(t *testing.T) {
	for _, tc := range []struct {
		files   int
		indexed bool
	}{{15, false}, {200, false}, {200, true}} {
		t.Run(fmt.Sprintf("%d files, indexed %v", tc.files, tc.indexed), func(t *testing.T) {
			long := strings.Repeat("n", 240)
			img := mkImage(t, func(root string) {
				for i := range 40 {
					write(t, filepath.Join(root, fmt.Sprintf("m%d", i)), fmt.Sprint(i))
				}
				for i := range tc.files {
					write(t, filepath.Join(root, "full", fmt.Sprintf("%s%d", long, i)), "")
				}
			})
			if tc.indexed {
				if out, err := exec.Command(e2fsTool(t, "e2fsck"), "-fyD", img).CombinedOutput(); err != nil && !strings.Contains(string(out), "MODIFIED") {
					t.Fatalf("e2fsck -D: %v: %s", err, out)
				}
			}
			s := openSession(t, img)
			for i := range 40 {
				if err := s.Move(context.Background(), fmt.Sprintf("/m%d", i), fmt.Sprintf("/full/%s-%d", long, i), 0, 0); err != nil {
					t.Fatalf("move %d: %v", i, err)
				}
			}
			fsckClean(t, img)
		})
	}
}

func TestRemoveRefusesATreeItCannotRemove(t *testing.T) {
	img := mkImage(t, func(root string) {
		write(t, filepath.Join(root, "d/ok"), "")
		write(t, filepath.Join(root, "d/new\nline"), "")
	})
	s := openSession(t, img)
	if err := s.Remove(context.Background(), "/d", true); !errors.Is(err, ErrTree) {
		t.Fatalf("err = %v", err)
	}
}

// Directories a session made and emptied, or filled well within the limit, are
// removed: names debugfs still lists and long paths do not stop it.
func TestRemoveTrees(t *testing.T) {
	ctx := context.Background()
	fill := func(dir string, n int, made func(p string) string) func(root string) {
		return func(root string) {
			if err := os.MkdirAll(filepath.Join(root, dir), 0o755); err != nil {
				t.Fatal(err)
			}
			for i := range n {
				write(t, filepath.Join(root, made(fmt.Sprintf("%s/f%04d", dir, i))), "")
			}
		}
	}
	itself := func(p string) string { return p }
	t.Run("emptied", func(t *testing.T) {
		s := openSession(t, mkImage(t, fill("d", 2500, itself)))
		var files []string
		for i := range 2500 {
			files = append(files, fmt.Sprintf("/d/f%04d", i))
		}
		for some := range slices.Chunk(files, 100) {
			if err := s.RemoveAll(ctx, some); err != nil {
				t.Fatal(err)
			}
		}
		if got, err := s.List(ctx, []string{"/d", "/lost+found"}, 1); err != nil || len(got["/d"])+len(got["/lost+found"]) != 0 {
			t.Fatalf("an emptied directory lists %v, %v", got, err)
		}
		if err := s.Remove(ctx, "/d", false); err != nil {
			t.Fatal(err)
		}
		fsckClean(t, s.image)
	})
	for name, setup := range map[string]func(string){
		"long paths":       fill("d/"+strings.Repeat("a", 200)+"/"+strings.Repeat("b", 200), 3000, itself),
		"many directories": fill("d", 1500, func(p string) string { return p + "/x" }),
	} {
		t.Run(name, func(t *testing.T) {
			s := openSession(t, mkImage(t, setup))
			if err := s.Remove(ctx, "/d", false); !errors.Is(err, ErrNotEmpty) {
				t.Fatalf("not recursive: %v", err)
			}
			if err := s.Remove(ctx, "/d", true); err != nil {
				t.Fatal(err)
			}
			got, err := s.Inspect(ctx, []string{"/d"}, nil)
			if err != nil || got["/d"].Kind != Missing {
				t.Fatalf("/d is a %s, %v", got["/d"].Kind, err)
			}
			fsckClean(t, s.image)
		})
	}
}
