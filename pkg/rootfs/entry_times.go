package rootfs

import (
	"archive/tar"
	"fmt"
	"os"
	"time"
)

// layerTimes gives a layer's entries the modification times its archive
// declares. Without them every file carries the time of the import, and tools
// that compare times get wrong answers: apt asks the mirror only for package
// lists newer than its own, so an old image never refreshes them, and Python
// recompiles every module because its .pyc files record another source time.
type layerTimes struct {
	dirs []layerDirTime
}

type layerDirTime struct {
	name string
	at   time.Time
}

// entry dates the file or symlink just written at target. A directory waits
// for finish, because each later entry inside it changes its time again. A
// hard link has no time of its own.
func (t *layerTimes) entry(target, name string, hdr *tar.Header) error {
	switch hdr.Typeflag {
	case tar.TypeReg, tar.TypeSymlink:
		return setEntryTime(target, hdr.ModTime)
	case tar.TypeDir:
		t.dirs = append(t.dirs, layerDirTime{name: name, at: hdr.ModTime})
	}
	return nil
}

// finish dates the layer's directories. A later entry may have replaced one,
// or an ancestor, with a symlink that names a host path, so each name is
// resolved inside root again and only a real directory is dated.
func (t *layerTimes) finish(root string) error {
	for _, dir := range t.dirs {
		target, err := resolveEntryPath(root, dir.name)
		if err != nil {
			continue // whited out, or replaced by something without children
		}
		info, err := os.Lstat(target)
		if os.IsNotExist(err) || (err == nil && !info.IsDir()) {
			continue
		}
		if err != nil {
			return fmt.Errorf("rootfs: inspect directory %s: %w", target, err)
		}
		if err := setEntryTime(target, dir.at); err != nil {
			return err
		}
	}
	return nil
}
