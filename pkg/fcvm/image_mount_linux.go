//go:build linux

package fcvm

import (
	"errors"
	"os"
	"os/exec"
	"strconv"

	"golang.org/x/sys/unix"
)

func bindFileMount(source, target string) ([]byte, error) {
	return nil, unix.Mount(source, target, "", unix.MS_BIND, "")
}

// bindOpenedFile binds the file opened as source, whatever its name holds by
// now: the node cache can swap a file in under the same name (ADR-956,
// amendment 2026-12-27) or evict it between the open and the mount.
func bindOpenedFile(source *os.File, _, target string) ([]byte, error) {
	conn, err := source.SyscallConn()
	if err != nil {
		return nil, err
	}
	var output []byte
	var mountErr error
	err = conn.Control(func(fd uintptr) {
		output, mountErr = bindFileMount("/proc/self/fd/"+strconv.FormatUint(uint64(fd), 10), target)
	})
	return output, errors.Join(err, mountErr)
}

func makeFileMountReadOnly(target string) ([]byte, error) {
	// Change only the read-only attribute. A legacy bind remount assembled
	// from scratch could accidentally clear inherited nodev/nosuid/noexec.
	err := unix.MountSetattr(unix.AT_FDCWD, target, 0, &unix.MountAttr{Attr_set: unix.MOUNT_ATTR_RDONLY})
	if err == nil {
		return nil, nil
	}
	if errors.Is(err, unix.ENOSYS) || errors.Is(err, unix.EOPNOTSUPP) || errors.Is(err, unix.EINVAL) {
		// Preserve util-linux's mount-flag handling on older host kernels.
		return exec.Command("mount", "-o", "remount,bind,ro", target).CombinedOutput()
	}
	return nil, err
}
