package agentrunproto

import (
	"io/fs"
	"os"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// inodeAndChange is what the kernel keeps about a file that a program
// cannot set back.
func inodeAndChange(info fs.FileInfo) (ino, change int64) {
	switch st := info.Sys().(type) {
	case *unix.Stat_t:
		return int64(st.Ino), st.Ctim.Nano()
	case *syscall.Stat_t:
		return int64(st.Ino), st.Ctim.Nano()
	}
	return 0, info.ModTime().UnixNano()
}

// lstatIn is Lstat of child in the open directory dir.
func lstatIn(dir *os.File, _ *os.Root, _, child string) (fs.FileInfo, error) {
	st := new(unix.Stat_t)
	for {
		err := unix.Fstatat(int(dir.Fd()), child, st, unix.AT_SYMLINK_NOFOLLOW)
		if err == nil {
			return statInfo{child, st}, nil
		}
		if err != unix.EINTR {
			return nil, &fs.PathError{Op: "fstatat", Path: child, Err: err}
		}
	}
}

type statInfo struct {
	name string
	st   *unix.Stat_t
}

func (i statInfo) Name() string       { return i.name }
func (i statInfo) Size() int64        { return i.st.Size }
func (i statInfo) ModTime() time.Time { return time.Unix(i.st.Mtim.Unix()) }
func (i statInfo) IsDir() bool        { return i.Mode().IsDir() }
func (i statInfo) Sys() any           { return i.st }

func (i statInfo) Mode() fs.FileMode {
	mode := fs.FileMode(i.st.Mode & 0o777)
	switch i.st.Mode & unix.S_IFMT {
	case unix.S_IFDIR:
		mode |= fs.ModeDir
	case unix.S_IFLNK:
		mode |= fs.ModeSymlink
	case unix.S_IFREG:
	default:
		mode |= fs.ModeIrregular
	}
	return mode
}
