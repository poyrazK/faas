package rootfs

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// applyBaseSetuid sets the setuid bit on each path in the staged base tree.
// Layer extraction keeps only permission bits, so a platform base names the
// binaries that need setuid back (BaseBuildInput.SetuidPaths). Each must
// already be a regular file owned by ownerUID (0 in production) that no one
// but its owner can write: the bit is restored, never granted to a file the
// image did not ship as a root binary. A symlink, a missing file or a
// group- or world-writable file fails the build.
func applyBaseSetuid(staging string, paths []string, ownerUID uint32) error {
	for _, p := range paths {
		if !filepath.IsAbs(p) || filepath.Clean(p) != p || p == "/" {
			return fmt.Errorf("rootfs: base setuid path %q: want a clean absolute file path", p)
		}
		target := filepath.Join(staging, strings.TrimPrefix(p, "/"))
		if err := refuseSymlinkParents(staging, target); err != nil {
			return fmt.Errorf("rootfs: base setuid path %q: %w", p, err)
		}
		fi, err := os.Lstat(target)
		if err != nil {
			return fmt.Errorf("rootfs: base setuid path %q: %w", p, err)
		}
		if !fi.Mode().IsRegular() {
			return fmt.Errorf("rootfs: base setuid path %q: not a regular file (%s)", p, fi.Mode().Type())
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			return fmt.Errorf("rootfs: base setuid path %q: no owner information", p)
		}
		if st.Uid != ownerUID {
			return fmt.Errorf("rootfs: base setuid path %q: owned by uid %d, want %d", p, st.Uid, ownerUID)
		}
		perm := fi.Mode().Perm()
		if perm&0o022 != 0 {
			return fmt.Errorf("rootfs: base setuid path %q: mode %04o is group- or world-writable", p, perm)
		}
		if err := os.Chmod(target, perm|os.ModeSetuid); err != nil {
			return fmt.Errorf("rootfs: base setuid path %q: %w", p, err)
		}
	}
	return nil
}

// refuseSymlinkParents fails when any directory between staging and target
// is a symlink, so a layer cannot point the chmod outside the staged tree.
func refuseSymlinkParents(staging, target string) error {
	rel, err := filepath.Rel(staging, filepath.Dir(target))
	if err != nil {
		return err
	}
	if rel == "." {
		return nil
	}
	dir := staging
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		dir = filepath.Join(dir, part)
		fi, err := os.Lstat(dir)
		if err != nil {
			return err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("parent %s is a symlink", strings.TrimPrefix(dir, staging))
		}
	}
	return nil
}
