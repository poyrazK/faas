//go:build linux

package openat2

import (
	"errors"
	"strings"
	"sync/atomic"

	"golang.org/x/sys/unix"
)

// walkResolve is every resolve flag the walk implements.
const walkResolve = unix.RESOLVE_NO_SYMLINKS | unix.RESOLVE_NO_MAGICLINKS | unix.RESOLVE_BENEATH | unix.RESOLVE_NO_XDEV

var (
	// unavailable records that openat2 answered ENOSYS. A seccomp filter
	// (or a kernel without the syscall) answers the same way for the life
	// of the process, so Open stops asking.
	unavailable atomic.Bool
	// forceFallback makes Open skip openat2; see ForceFallbackForTest.
	forceFallback atomic.Bool
	// sysOpenat2 is the syscall. Tests replace it to stand in for a filter.
	sysOpenat2 = unix.Openat2 //nolint:forbidigo // the one reference to the raw syscall
)

// Open is unix.Openat2 with a userspace fallback when the syscall answers
// ENOSYS. Like unix.Openat2 it returns a new descriptor or a bare errno, so
// callers keep matching errors with errors.Is(err, unix.ENOENT) and the like.
func Open(dirfd int, path string, how *unix.OpenHow) (int, error) {
	if how == nil {
		return -1, unix.EFAULT
	}
	if !forceFallback.Load() && !unavailable.Load() {
		fd, err := sysOpenat2(dirfd, path, how)
		if !errors.Is(err, unix.ENOSYS) {
			return fd, err
		}
		unavailable.Store(true)
	}
	return walk(dirfd, path, how)
}

// ForceFallbackForTest makes Open skip openat2 until tb's cleanup runs, so a
// package's tests can run the walk that production units run. Both paths
// must give the same answers, so a parallel test that sees either one is
// still testing a supported path.
func ForceFallbackForTest(tb interface {
	Helper()
	Cleanup(func())
}) {
	tb.Helper()
	previous := forceFallback.Swap(true)
	tb.Cleanup(func() { forceFallback.Store(previous) })
}

// walk resolves path one component at a time. Each intermediate component is
// opened with O_PATH|O_NOFOLLOW relative to a descriptor the walk already
// holds and is inspected through the new descriptor, so a rename or a
// symlink swapped in between steps cannot redirect it. A symlink is refused
// with ELOOP, as RESOLVE_NO_SYMLINKS does (magic links are symlinks too), a
// non-directory with ENOTDIR, and with RESOLVE_NO_XDEV a component on another
// mount with EXDEV. ".." returns to the descriptor the walk came from, so
// with RESOLVE_BENEATH it can never climb above dirfd.
//
// Anything else openat2 can do (following symlinks, RESOLVE_IN_ROOT,
// RESOLVE_CACHED, O_CREAT, O_TMPFILE, O_PATH) is refused with ENOSYS rather
// than resolved more loosely than the kernel would.
func walk(dirfd int, path string, how *unix.OpenHow) (int, error) {
	flags := int(how.Flags)
	switch {
	case how.Resolve&^walkResolve != 0, how.Resolve&unix.RESOLVE_NO_SYMLINKS == 0:
		return -1, unix.ENOSYS
	case flags&unix.O_CREAT != 0, flags&unix.O_TMPFILE == unix.O_TMPFILE, flags&unix.O_PATH != 0, how.Mode != 0:
		return -1, unix.ENOSYS
	case path == "":
		return -1, unix.ENOENT
	}
	w := walker{
		beneath: how.Resolve&unix.RESOLVE_BENEATH != 0,
		noXDev:  how.Resolve&unix.RESOLVE_NO_XDEV != 0,
		cur:     -1,
	}
	defer w.close()
	absolute := path[0] == '/'
	if absolute && w.beneath {
		return -1, unix.EXDEV
	}
	if err := w.start(dirfd, absolute); err != nil {
		return -1, err
	}
	dirs, final := split(path)
	for _, name := range dirs {
		if err := w.step(name); err != nil {
			return -1, err
		}
	}
	if final == "" {
		// The path names the directory the walk reached ("/", ".", a
		// trailing "/" or ".."): open it again with the caller's flags.
		return unix.Openat(w.cur, ".", flags, 0)
	}
	return w.open(final, flags)
}

// split returns the components to walk through as directories and the final
// component to open with the caller's flags. A path that ends in "/", "." or
// ".." names a directory; then every component is walked and final is "".
// Empty components (repeated slashes) and "." resolve to where the walk is.
func split(path string) (dirs []string, final string) {
	raw := strings.Split(path, "/")
	for _, name := range raw {
		if name != "" && name != "." {
			dirs = append(dirs, name)
		}
	}
	last := raw[len(raw)-1]
	if last == "" || last == "." || last == ".." || len(dirs) == 0 {
		return dirs, ""
	}
	return dirs[:len(dirs)-1], dirs[len(dirs)-1]
}

type walker struct {
	beneath bool
	noXDev  bool
	mount   uint64 // mount id of dirfd (or the working directory), with noXDev
	cur     int    // the directory reached so far, or -1
	parents []int  // the directories cur was reached through, for ".."
}

func (w *walker) close() {
	if w.cur >= 0 {
		_ = unix.Close(w.cur)
	}
	for _, fd := range w.parents {
		_ = unix.Close(fd)
	}
}

// start takes hold of the directory resolution begins in. RESOLVE_NO_XDEV
// compares every component with the mount of dirfd, or of the working
// directory for AT_FDCWD, as openat2 does; an absolute path then starts by
// stepping to "/", which must be on that mount too.
func (w *walker) start(dirfd int, absolute bool) error {
	if !absolute || w.noXDev {
		cur, err := unix.Openat(dirfd, ".", unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
		if err != nil {
			return err
		}
		w.cur = cur
		if w.noXDev {
			id, err := inspect(cur, true)
			if err != nil {
				return err
			}
			w.mount = id.mount
		}
	}
	if !absolute {
		return nil
	}
	root, err := unix.Open("/", unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	if w.noXDev {
		id, err := inspect(root, true)
		if err == nil && id.mount != w.mount {
			err = unix.EXDEV
		}
		if err != nil {
			_ = unix.Close(root)
			return err
		}
	}
	if w.cur >= 0 {
		_ = unix.Close(w.cur)
	}
	w.cur = root
	return nil
}

// step moves the walk into the directory name.
func (w *walker) step(name string) error {
	if name == ".." {
		return w.up()
	}
	next, err := unix.Openat(w.cur, name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	id, err := inspect(next, w.noXDev)
	if err == nil {
		switch {
		case id.mode&unix.S_IFMT == unix.S_IFLNK:
			err = unix.ELOOP
		case id.mode&unix.S_IFMT != unix.S_IFDIR:
			err = unix.ENOTDIR
		case w.noXDev && id.mount != w.mount:
			err = unix.EXDEV
		}
	}
	if err != nil {
		_ = unix.Close(next)
		return err
	}
	w.parents = append(w.parents, w.cur)
	w.cur = next
	return nil
}

// up resolves "..". Within the walk it returns to the directory the walk came
// from, which is the parent because no component was a symlink. Above the
// starting directory RESOLVE_BENEATH refuses; otherwise it takes the real
// parent, which is never a symlink, and leaving a mount root counts as a
// crossing under RESOLVE_NO_XDEV.
func (w *walker) up() error {
	if n := len(w.parents); n > 0 {
		_ = unix.Close(w.cur)
		w.cur, w.parents = w.parents[n-1], w.parents[:n-1]
		return nil
	}
	if w.beneath {
		return unix.EXDEV
	}
	parent, err := unix.Openat(w.cur, "..", unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	if w.noXDev {
		id, err := inspect(parent, true)
		if err == nil && id.mount != w.mount {
			err = unix.EXDEV
		}
		if err != nil {
			_ = unix.Close(parent)
			return err
		}
	}
	_ = unix.Close(w.cur)
	w.cur = parent
	return nil
}

// open opens the final component with the caller's flags. It looks first
// through an O_PATH descriptor, which opens nothing, so a symlink or another
// mount is refused before the caller's flags could open a device or a FIFO
// there. The real open adds O_NOFOLLOW and must land on the object it
// inspected; a swap in between fails with EAGAIN, as openat2 does when it
// cannot resolve safely.
func (w *walker) open(name string, flags int) (int, error) {
	probe, err := unix.Openat(w.cur, name, unix.O_PATH|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return -1, err
	}
	want, err := inspect(probe, w.noXDev)
	_ = unix.Close(probe)
	if err != nil {
		return -1, err
	}
	switch {
	case want.mode&unix.S_IFMT == unix.S_IFLNK:
		return -1, unix.ELOOP
	case w.noXDev && want.mount != w.mount:
		return -1, unix.EXDEV
	}
	fd, err := unix.Openat(w.cur, name, flags|unix.O_NOFOLLOW, 0)
	if err != nil {
		return -1, err
	}
	got, err := inspect(fd, w.noXDev)
	if err == nil && got != want {
		err = unix.EAGAIN
	}
	if err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

// identity is what the walk compares between descriptors.
type identity struct {
	mode     uint32
	devMajor uint32
	devMinor uint32
	ino      uint64
	mount    uint64 // zero unless asked for
}

// inspect reads the identity of the object fd refers to without following
// it. With withMount it also needs the mount id; a kernel that cannot give
// one makes the walk refuse with ENOSYS instead of comparing only st_dev,
// which would miss a bind mount of the same filesystem.
func inspect(fd int, withMount bool) (identity, error) {
	mask := unix.STATX_TYPE | unix.STATX_INO
	if withMount {
		mask |= unix.STATX_MNT_ID
	}
	var stx unix.Statx_t
	if err := unix.Statx(fd, "", unix.AT_EMPTY_PATH|unix.AT_SYMLINK_NOFOLLOW, mask, &stx); err != nil {
		return identity{}, err
	}
	id := identity{mode: uint32(stx.Mode), devMajor: stx.Dev_major, devMinor: stx.Dev_minor, ino: stx.Ino}
	if withMount {
		if stx.Mask&unix.STATX_MNT_ID == 0 {
			return identity{}, unix.ENOSYS
		}
		id.mount = stx.Mnt_id
	}
	return id, nil
}
