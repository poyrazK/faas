//go:build linux

package main

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/sys/unix"
)

// overlayfsMagic is OVERLAYFS_SUPER_MAGIC, statfs's f_type of an overlay.
const overlayfsMagic = 0x794c7630

// cgroup2Magic is CGROUP2_SUPER_MAGIC.
const cgroup2Magic = 0x63677270

// dockerCgroupControllers are what dockerd gives each container
// (ADR-20261207161113 §3).
var dockerCgroupControllers = []string{"cpu", "cpuset", "io", "memory", "pids"}

// prepareDockerHost readies the guest for dockerd: its data root on a real
// ext4 (the volume when onVolume, else drive1) and the cgroup controllers
// enabled for the root's children.
func prepareDockerHost(log *slog.Logger, onVolume bool) error {
	storage := prepareDockerStorage
	if onVolume {
		storage = prepareDockerVolumeStorage
	}
	if err := storage(log); err != nil {
		return fmt.Errorf("storage: %w", err)
	}
	if err := ensureCgroup2(cgroupRoot); err != nil {
		return fmt.Errorf("cgroups: %w", err)
	}
	if err := enableCgroupControllers(cgroupRoot, dockerCgroupControllers); err != nil {
		return fmt.Errorf("cgroups: %w", err)
	}
	return nil
}

// prepareDockerStorage puts /var/lib/docker on drive1's ext4 beside the
// root overlay's upper (§4): overlay2 cannot stack on an overlay. drive1 is
// mounted again on a private directory (the kernel hands back the same
// superblock), its docker directory is bind-mounted at the data root, and
// the private mount is detached, so the raw layer is never visible. A root
// that is not an overlay (a full-rootfs image) keeps the data root on it.
func prepareDockerStorage(log *slog.Logger) error {
	var st unix.Statfs_t
	if err := unix.Statfs("/", &st); err != nil {
		return fmt.Errorf("statfs /: %w", err)
	}
	//nolint:forbidigo // guest-init's own data root
	if err := os.MkdirAll(dockerDataRoot, 0o710); err != nil {
		return err
	}
	if int64(st.Type) != overlayfsMagic {
		log.Info("sandbox: docker data on the root filesystem", "fs_type", fmt.Sprintf("%#x", st.Type))
		return nil
	}
	//nolint:forbidigo // guest-init's own private mount point
	dir, err := os.MkdirTemp("/run", "faas-docker-layer-")
	if err != nil {
		return err
	}
	dev := layerDevice()
	if err := unix.Mount(dev, dir, "ext4", unix.MS_NOATIME|unix.MS_NODEV|unix.MS_NOSUID, ""); err != nil {
		//nolint:forbidigo // guest-init's own private mount point
		_ = os.Remove(dir)
		return fmt.Errorf("mount %s: %w", dev, err)
	}
	defer func() {
		if err := unix.Unmount(dir, unix.MNT_DETACH); err != nil {
			log.Warn("sandbox: detach docker layer mount", "dir", dir, "err", err)
		}
		//nolint:forbidigo // guest-init's own private mount point
		_ = os.Remove(dir)
	}()
	data := filepath.Join(dir, "docker")
	//nolint:forbidigo // a directory on guest-init's private mount of drive1
	if err := os.MkdirAll(data, 0o710); err != nil {
		return err
	}
	if err := unix.Mount(data, dockerDataRoot, "", unix.MS_BIND, ""); err != nil {
		return fmt.Errorf("bind %s at %s: %w", data, dockerDataRoot, err)
	}
	log.Info("sandbox: docker data on drive1", "device", dev)
	return nil
}

// prepareDockerVolumeStorage puts a persistent session's Docker data on its
// volume (§4): <workspace>/.gregale-docker, bind-mounted at the data root,
// so pulled images and stopped containers survive pause, resume and a cold
// restart, and a fork copies them. An empty read-only tmpfs then covers the
// directory, so the files API, workspace archives and exports, which all
// walk /workspace, see an empty directory instead of image layers.
func prepareDockerVolumeStorage(log *slog.Logger) error {
	data := filepath.Join(sandboxWorkspace, dockerVolumeDir)
	// The directory is the session's own, written by its earlier runs: it
	// must be a real directory, never a link that would point dockerd
	// elsewhere.
	//nolint:forbidigo // guest-init's own directory on the session's volume
	if err := os.Mkdir(data, 0o710); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	//nolint:forbidigo // guest-init's own directory on the session's volume
	info, err := os.Lstat(data)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory; move it away to use Docker", data)
	}
	if err := os.Chown(data, 0, 0); err != nil { //nolint:forbidigo // guest-init's own directory on the session's volume
		return err
	}
	//nolint:forbidigo // guest-init's own data root
	if err := os.MkdirAll(dockerDataRoot, 0o710); err != nil {
		return err
	}
	if err := unix.Mount(data, dockerDataRoot, "", unix.MS_BIND, ""); err != nil {
		return fmt.Errorf("bind %s at %s: %w", data, dockerDataRoot, err)
	}
	if err := unix.Mount("tmpfs", data, "tmpfs", unix.MS_RDONLY|unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, "size=4k,mode=0555"); err != nil {
		return fmt.Errorf("mask %s: %w", data, err)
	}
	log.Info("sandbox: docker data on the workspace volume", "dir", data)
	return nil
}

// ensureCgroup2 mounts cgroup2 at root unless it is there already. A sandbox
// guest boots without it (only app and builder guests mount it), and dockerd
// needs it. The guest is its own kernel, so its root cgroup is the VM's.
func ensureCgroup2(root string) error {
	// Docker and limited commands can race to mount the same hierarchy.
	cgroupMountMu.Lock()
	defer cgroupMountMu.Unlock()
	var st unix.Statfs_t
	if err := unix.Statfs(root, &st); err == nil && int64(st.Type) == cgroup2Magic {
		return nil
	}
	//nolint:forbidigo // the guest's own cgroup2 mount point
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	if err := unix.Mount("cgroup2", root, "cgroup2", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, ""); err != nil {
		return fmt.Errorf("mount cgroup2 at %s: %w", root, err)
	}
	return nil
}

var cgroupMountMu sync.Mutex

// startDockerMirrorRelay relays 127.0.0.1:guestPort to the host's vsock
// port, as builders reach their registry mirrors
// (build_registry_mirror_linux.go). It runs until the VM powers off.
func startDockerMirrorRelay(guestPort int, vsockPort uint32) error {
	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(guestPort)))
	if err != nil {
		return err
	}
	go forwardToVsock(ln, vsockPort)
	return nil
}

// enableCgroupControllers writes +<controller> to root's
// cgroup.subtree_control for each wanted controller root offers. The root
// cgroup may hold processes and still delegate (cgroup v2's
// no-internal-process rule exempts it).
func enableCgroupControllers(root string, want []string) error {
	//nolint:forbidigo // the guest's own cgroup2 mount
	offered, err := os.ReadFile(filepath.Join(root, "cgroup.controllers"))
	if err != nil {
		return err
	}
	have := map[string]bool{}
	for _, c := range strings.Fields(string(offered)) {
		have[c] = true
	}
	var errs []error
	for _, c := range want {
		if !have[c] {
			continue
		}
		//nolint:forbidigo // the guest's own cgroup2 mount
		if err := os.WriteFile(filepath.Join(root, "cgroup.subtree_control"), []byte("+"+c), 0o644); err != nil {
			errs = append(errs, fmt.Errorf("enable %s: %w", c, err))
		}
	}
	return errors.Join(errs...)
}
