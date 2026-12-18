//go:build linux

package openat2

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

const (
	readFile = unix.O_RDONLY | unix.O_NONBLOCK | unix.O_NOFOLLOW | unix.O_CLOEXEC
	readDir  = unix.O_RDONLY | unix.O_DIRECTORY | unix.O_NOFOLLOW | unix.O_CLOEXEC
	// noLinks and beneath are the two resolve sets the tree's callers use.
	noLinks = unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS
	beneath = unix.RESOLVE_BENEATH | unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS | unix.RESOLVE_NO_XDEV
	// resolveCached is RESOLVE_CACHED, which x/sys does not name on Linux.
	resolveCached = 0x20
)

type opener func(dirfd int, path string, how *unix.OpenHow) (int, error)

// openers returns the implementations every case must agree on: the walk,
// and the kernel's openat2 wherever this host lets the test call it.
func openers(t *testing.T) map[string]opener {
	t.Helper()
	impls := map[string]opener{"walk": walk}
	fd, err := sysOpenat2(unix.AT_FDCWD, "/", &unix.OpenHow{Flags: unix.O_PATH | unix.O_CLOEXEC})
	switch {
	case err == nil:
		_ = unix.Close(fd)
		impls["openat2"] = sysOpenat2
	case errors.Is(err, unix.ENOSYS):
		t.Log("openat2 is unavailable on this host; checking the walk alone")
	default:
		t.Fatalf("probe openat2: %v", err)
	}
	return impls
}

// tree is a scratch directory with every shape the walk must refuse or allow.
type tree struct {
	root string // absolute and free of symlinks
	fd   int    // O_PATH descriptor of root
}

func newTree(t *testing.T) tree {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"dir", "dir/sub"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o750); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{"dir/file", "dir/sub/inner"} {
		if err := os.WriteFile(filepath.Join(root, file), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := unix.Mkfifo(filepath.Join(root, "dir/fifo"), 0o600); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{
		"link-to-dir":    "dir",
		"link-to-file":   "dir/file",
		"dir/link-final": "file",
		"dangling":       "nowhere",
	} {
		if err := os.Symlink(target, filepath.Join(root, link)); err != nil {
			t.Fatal(err)
		}
	}
	fd, err := unix.Open(root, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(fd) })
	return tree{root: root, fd: fd}
}

type openCase struct {
	name    string
	from    string // "tree" (the tree's descriptor), "cwd", "/", "proc" or "file" (dir/file)
	path    string // $ROOT stands for the tree's absolute path
	flags   int
	resolve uint64
	want    error  // nil for success
	same    string // on success, the path the descriptor must refer to
	needs   string // "proc-mount": skip unless /proc is its own mount
}

func openCases() []openCase {
	return []openCase{
		{name: "file beneath", from: "tree", path: "dir/file", flags: readFile, resolve: beneath, same: "$ROOT/dir/file"},
		{name: "directory beneath", from: "tree", path: "dir/sub", flags: readDir, resolve: beneath, same: "$ROOT/dir/sub"},
		{name: "dot reopens the directory", from: "tree", path: ".", flags: readDir, resolve: beneath, same: "$ROOT"},
		{name: "final symlink", from: "tree", path: "dir/link-final", flags: readFile, resolve: beneath, want: unix.ELOOP},
		{name: "intermediate symlink", from: "tree", path: "link-to-dir/file", flags: readFile, resolve: beneath, want: unix.ELOOP},
		{name: "symlink to a file", from: "tree", path: "link-to-file", flags: readFile, resolve: beneath, want: unix.ELOOP},
		{name: "dangling symlink", from: "tree", path: "dangling", flags: readFile, resolve: beneath, want: unix.ELOOP},
		{name: "missing final component", from: "tree", path: "dir/missing", flags: readFile, resolve: beneath, want: unix.ENOENT},
		{name: "missing intermediate component", from: "tree", path: "missing/file", flags: readFile, resolve: beneath, want: unix.ENOENT},
		{name: "empty path", from: "tree", path: "", flags: readFile, resolve: beneath, want: unix.ENOENT},
		{name: "file used as a directory", from: "tree", path: "dir/file/x", flags: readFile, resolve: beneath, want: unix.ENOTDIR},
		{name: "O_DIRECTORY on a file", from: "tree", path: "dir/file", flags: readDir, resolve: beneath, want: unix.ENOTDIR},
		{name: "trailing slash on a file", from: "tree", path: "dir/file/", flags: readFile, resolve: beneath, want: unix.ENOTDIR},
		{name: "absolute path beneath", from: "tree", path: "/etc", flags: readDir, resolve: beneath, want: unix.EXDEV},
		{name: "dot-dot above the start", from: "tree", path: "../x", flags: readFile, resolve: beneath, want: unix.EXDEV},
		{name: "dot-dot above the start after a step", from: "tree", path: "dir/../../x", flags: readFile, resolve: beneath, want: unix.EXDEV},
		{name: "dot-dot that stays beneath", from: "tree", path: "dir/sub/../file", flags: readFile, resolve: beneath, same: "$ROOT/dir/file"},
		{name: "trailing dot-dot", from: "tree", path: "dir/sub/..", flags: readDir, resolve: beneath, same: "$ROOT/dir"},
		{name: "repeated slashes and dots", from: "tree", path: "dir//sub/./inner", flags: readFile, resolve: beneath, same: "$ROOT/dir/sub/inner"},
		{name: "fifo opens without blocking", from: "tree", path: "dir/fifo", flags: readFile, resolve: beneath, same: "$ROOT/dir/fifo"},
		{name: "absolute path", from: "cwd", path: "$ROOT/dir/file", flags: readFile, resolve: noLinks, same: "$ROOT/dir/file"},
		{name: "absolute directory", from: "cwd", path: "$ROOT/dir", flags: readDir, resolve: noLinks, same: "$ROOT/dir"},
		{name: "absolute path through a symlink", from: "cwd", path: "$ROOT/link-to-dir/file", flags: readFile, resolve: noLinks, want: unix.ELOOP},
		{name: "absolute path ignores a non-directory dirfd", from: "file", path: "$ROOT/dir/file", flags: readFile, resolve: noLinks, same: "$ROOT/dir/file"},
		{name: "relative path from a non-directory dirfd", from: "file", path: "x", flags: readFile, resolve: noLinks, want: unix.ENOTDIR},
		{name: "dot-dot at the root", from: "cwd", path: "/..", flags: readDir, resolve: noLinks, same: "/"},
		{name: "proc self is a symlink", from: "cwd", path: "/proc/self/status", flags: readFile, resolve: noLinks, want: unix.ELOOP, needs: "proc-mount"},
		{name: "mount crossing", from: "/", path: "proc", flags: readDir, resolve: beneath, want: unix.EXDEV, needs: "proc-mount"},
		{name: "absolute path may cross mounts without NO_XDEV", from: "cwd", path: "/proc", flags: readDir, resolve: noLinks, same: "/proc", needs: "proc-mount"},
		// openat2 ignores dirfd for an absolute path, mount included: with
		// NO_XDEV the root's mount is the one crossings are measured from.
		{name: "absolute path with NO_XDEV from a dirfd on another mount", from: "proc", path: "/", flags: readDir, resolve: noLinks | unix.RESOLVE_NO_XDEV, same: "/", needs: "proc-mount"},
		{name: "absolute path with NO_XDEV crossing from the root's mount", from: "proc", path: "/proc", flags: readDir, resolve: noLinks | unix.RESOLVE_NO_XDEV, want: unix.EXDEV, needs: "proc-mount"},
	}
}

// procIsOwnMount reports whether /proc is mounted apart from /, which the
// mount-crossing cases rely on.
func procIsOwnMount(t *testing.T) bool {
	t.Helper()
	mount := func(path string) uint64 {
		var stx unix.Statx_t
		if err := unix.Statx(unix.AT_FDCWD, path, unix.AT_SYMLINK_NOFOLLOW, unix.STATX_MNT_ID, &stx); err != nil || stx.Mask&unix.STATX_MNT_ID == 0 {
			return 0
		}
		return stx.Mnt_id
	}
	root, proc := mount("/"), mount("/proc")
	return root != 0 && proc != 0 && root != proc
}

func (c openCase) dirfd(t *testing.T, tr tree) int {
	t.Helper()
	switch c.from {
	case "tree":
		return tr.fd
	case "cwd":
		return unix.AT_FDCWD
	case "/", "proc", "file":
		path, flags := "/", unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC
		switch c.from {
		case "proc":
			path = "/proc"
		case "file":
			path, flags = filepath.Join(tr.root, "dir/file"), unix.O_PATH|unix.O_CLOEXEC
		}
		fd, err := unix.Open(path, flags, 0)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = unix.Close(fd) })
		return fd
	}
	t.Fatalf("unknown start %q", c.from)
	return -1
}

func checkOpened(t *testing.T, fd int, flags int, path string) {
	t.Helper()
	var got, want unix.Stat_t
	if err := unix.Fstat(fd, &got); err != nil {
		t.Fatal(err)
	}
	if err := unix.Lstat(path, &want); err != nil {
		t.Fatal(err)
	}
	if got.Dev != want.Dev || got.Ino != want.Ino {
		t.Fatalf("descriptor refers to dev %d ino %d, want %s (dev %d ino %d)", got.Dev, got.Ino, path, want.Dev, want.Ino)
	}
	status, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err != nil {
		t.Fatal(err)
	}
	if status&unix.O_ACCMODE != flags&unix.O_ACCMODE || status&unix.O_PATH != 0 {
		t.Fatalf("descriptor status flags %#x, want access mode of %#x without O_PATH", status, flags)
	}
	descriptor, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
	if err != nil {
		t.Fatal(err)
	}
	if flags&unix.O_CLOEXEC != 0 && descriptor&unix.FD_CLOEXEC == 0 {
		t.Fatal("descriptor lost close-on-exec")
	}
}

// TestOpenersAgree runs every case through the walk and, where the host
// allows it, the kernel's openat2: both must give the same answer.
func TestOpenersAgree(t *testing.T) {
	tr := newTree(t)
	procMount := procIsOwnMount(t)
	for name, open := range openers(t) {
		t.Run(name, func(t *testing.T) {
			for _, c := range openCases() {
				t.Run(c.name, func(t *testing.T) {
					if c.needs == "proc-mount" && !procMount {
						t.Skip("/proc is not a separate mount here")
					}
					path := strings.ReplaceAll(c.path, "$ROOT", tr.root)
					fd, err := open(c.dirfd(t, tr), path, &unix.OpenHow{Flags: uint64(c.flags), Resolve: c.resolve})
					if c.want != nil {
						if !errors.Is(err, c.want) || fd >= 0 {
							if fd >= 0 {
								_ = unix.Close(fd)
							}
							t.Fatalf("open %q = fd %d, %v; want %v", path, fd, err, c.want)
						}
						return
					}
					if err != nil {
						t.Fatalf("open %q: %v", path, err)
					}
					defer func() { _ = unix.Close(fd) }()
					checkOpened(t, fd, c.flags, strings.ReplaceAll(c.same, "$ROOT", tr.root))
				})
			}
		})
	}
}

// TestWalkClosesEveryDescriptor runs every case through the walk repeatedly
// and requires the process to hold no more descriptors afterwards.
func TestWalkClosesEveryDescriptor(t *testing.T) {
	tr := newTree(t)
	count := func() int {
		entries, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			t.Skipf("cannot count descriptors: %v", err)
		}
		return len(entries)
	}
	before := count()
	for range 3 {
		for _, c := range openCases() {
			if c.from != "tree" && c.from != "cwd" {
				continue // its dirfd is closed only at cleanup
			}
			path := strings.ReplaceAll(c.path, "$ROOT", tr.root)
			fd, err := walk(c.dirfd(t, tr), path, &unix.OpenHow{Flags: uint64(c.flags), Resolve: c.resolve})
			if err == nil {
				_ = unix.Close(fd)
			}
		}
	}
	if after := count(); after != before {
		t.Fatalf("descriptors before %d, after %d: the walk leaks", before, after)
	}
}

func TestWalkRefusesWhatItDoesNotImplement(t *testing.T) {
	tr := newTree(t)
	for _, c := range []struct {
		name string
		how  unix.OpenHow
	}{
		{"symlinks followed", unix.OpenHow{Flags: readFile, Resolve: unix.RESOLVE_BENEATH}},
		{"magic links refused but symlinks followed", unix.OpenHow{Flags: readFile, Resolve: unix.RESOLVE_NO_MAGICLINKS}},
		{"in root", unix.OpenHow{Flags: readFile, Resolve: unix.RESOLVE_IN_ROOT | unix.RESOLVE_NO_SYMLINKS}},
		{"cached", unix.OpenHow{Flags: readFile, Resolve: resolveCached | unix.RESOLVE_NO_SYMLINKS}},
		{"O_CREAT", unix.OpenHow{Flags: unix.O_CREAT | unix.O_WRONLY | unix.O_CLOEXEC, Mode: 0o600, Resolve: beneath}},
		{"O_TMPFILE", unix.OpenHow{Flags: unix.O_TMPFILE | unix.O_RDWR | unix.O_CLOEXEC, Mode: 0o600, Resolve: beneath}},
		{"O_PATH", unix.OpenHow{Flags: unix.O_PATH | unix.O_CLOEXEC, Resolve: beneath}},
		{"mode without O_CREAT", unix.OpenHow{Flags: readFile, Mode: 0o600, Resolve: beneath}},
	} {
		t.Run(c.name, func(t *testing.T) {
			how := c.how
			fd, err := walk(tr.fd, "dir/file", &how)
			if !errors.Is(err, unix.ENOSYS) || fd >= 0 {
				if fd >= 0 {
					_ = unix.Close(fd)
				}
				t.Fatalf("walk = fd %d, %v; want ENOSYS", fd, err)
			}
		})
	}
}

// stubOpenat2 replaces the syscall for one test and counts its calls.
func stubOpenat2(t *testing.T, answer func() (int, error)) *int {
	t.Helper()
	calls := 0
	previous, wasUnavailable := sysOpenat2, unavailable.Load()
	sysOpenat2 = func(int, string, *unix.OpenHow) (int, error) {
		calls++
		return answer()
	}
	unavailable.Store(false)
	t.Cleanup(func() {
		sysOpenat2 = previous
		unavailable.Store(wasUnavailable)
	})
	return &calls
}

func TestOpenFallsBackOnceAfterENOSYS(t *testing.T) {
	tr := newTree(t)
	calls := stubOpenat2(t, func() (int, error) { return -1, unix.ENOSYS })
	how := &unix.OpenHow{Flags: readFile, Resolve: beneath}
	for range 2 {
		fd, err := Open(tr.fd, "dir/file", how)
		if err != nil {
			t.Fatalf("open after ENOSYS: %v", err)
		}
		checkOpened(t, fd, readFile, filepath.Join(tr.root, "dir/file"))
		_ = unix.Close(fd)
	}
	if *calls != 1 {
		t.Fatalf("openat2 called %d times, want once: ENOSYS must stick", *calls)
	}
}

func TestOpenReturnsTheSyscallsOtherErrors(t *testing.T) {
	tr := newTree(t)
	calls := stubOpenat2(t, func() (int, error) { return -1, unix.EACCES })
	fd, err := Open(tr.fd, "dir/file", &unix.OpenHow{Flags: readFile, Resolve: beneath})
	if !errors.Is(err, unix.EACCES) || fd >= 0 {
		t.Fatalf("open = fd %d, %v; want the syscall's EACCES, not the walk", fd, err)
	}
	if *calls != 1 || unavailable.Load() {
		t.Fatalf("calls %d, unavailable %v: only ENOSYS may switch to the walk", *calls, unavailable.Load())
	}
}

func TestForceFallbackForTest(t *testing.T) {
	tr := newTree(t)
	calls := stubOpenat2(t, func() (int, error) { return -1, unix.EACCES })
	how := &unix.OpenHow{Flags: readFile, Resolve: beneath}
	t.Run("forced", func(t *testing.T) {
		ForceFallbackForTest(t)
		fd, err := Open(tr.fd, "dir/file", how)
		if err != nil {
			t.Fatalf("forced walk: %v", err)
		}
		_ = unix.Close(fd)
		if *calls != 0 {
			t.Fatalf("openat2 called %d times while forced off", *calls)
		}
	})
	if _, err := Open(tr.fd, "dir/file", how); !errors.Is(err, unix.EACCES) || *calls != 1 {
		t.Fatalf("after the forced test: %v with %d calls; want the syscall again", err, *calls)
	}
}

func TestOpenRejectsMissingHow(t *testing.T) {
	if fd, err := Open(unix.AT_FDCWD, "/", nil); !errors.Is(err, unix.EFAULT) || fd >= 0 {
		t.Fatalf("Open(nil how) = %d, %v; want EFAULT", fd, err)
	}
}
