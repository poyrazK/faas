//go:build linux

package main

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/onebox-faas/faas/pkg/api"
)

// prepareContainerOptions applies a Compose service's sysctls, shm_size and
// tmpfs before its app starts (ADR-20261213183620). It runs again on every
// restart of the app, so each step is idempotent. The kernel state and the
// mounts are part of the snapshot, so a restored guest keeps them.
func prepareContainerOptions(options *api.ContainerOptions, ramMB int, log *slog.Logger) error {
	if options.IsZero() {
		return nil
	}
	if err := api.ValidateContainerOptions(options); err != nil {
		return err
	}
	if ramMB <= 0 {
		ramMB = guestMemTotalMB()
	}
	for _, s := range options.Sysctls {
		if err := os.WriteFile(sysctlPath(s.Name), []byte(s.Value), 0); err != nil {
			return fmt.Errorf("sysctls: set %s=%s: %w", s.Name, s.Value, err)
		}
	}
	if options.ShmSizeBytes > 0 {
		size, lowered := tmpfsMountSize(options.ShmSizeBytes, ramMB)
		if lowered {
			log.Warn("guest-init: shm_size lowered to half the service's RAM", "requested_bytes", options.ShmSizeBytes, "bytes", size)
		}
		if err := unix.Mount("shm", guestShmDir, "tmpfs", unix.MS_REMOUNT|unix.MS_NOSUID|unix.MS_NODEV, tmpfsMountData(0o1777, size)); err != nil {
			return fmt.Errorf("shm_size: remount %s: %w", guestShmDir, err)
		}
	}
	for _, m := range options.Tmpfs {
		if err := mountServiceTmpfs(m, ramMB, log); err != nil {
			return fmt.Errorf("tmpfs %s: %w", m.Target, err)
		}
	}
	return nil
}

// mountServiceTmpfs mounts one tmpfs unless an earlier start already did.
// The target is resolved through the image's symlinks first: /var/run is a
// link to /run in most images, and mount(2) would follow it over the
// platform's own files.
func mountServiceTmpfs(m api.TmpfsMount, ramMB int, log *slog.Logger) error {
	target, err := resolveGuestPath(m.Target)
	if err != nil {
		return err
	}
	if problem := api.TmpfsTargetProblem(target); problem != "" {
		return fmt.Errorf("resolves to %s: %s", target, problem)
	}
	m.Target = target
	if err := os.MkdirAll(m.Target, 0o755); err != nil {
		return err
	}
	if mounted, err := isTmpfsMountpoint(m.Target); err != nil {
		return err
	} else if mounted {
		return nil
	}
	size, lowered := tmpfsMountSize(m.SizeBytes, ramMB)
	if lowered {
		log.Warn("guest-init: tmpfs size lowered to half the service's RAM", "target", m.Target, "requested_bytes", m.SizeBytes, "bytes", size)
	}
	flags := uintptr(unix.MS_NOSUID | unix.MS_NODEV)
	if m.NoExec {
		flags |= unix.MS_NOEXEC
	}
	return unix.Mount("tmpfs", m.Target, "tmpfs", flags, tmpfsMountData(m.EffectiveMode(), size))
}

// resolveGuestPath resolves the symlinks in the part of target that exists
// and appends the rest, so the path a mount would land on can be checked.
func resolveGuestPath(target string) (string, error) {
	existing, rest := filepath.Clean(target), ""
	for {
		resolved, err := filepath.EvalSymlinks(existing)
		if err == nil {
			return filepath.Join(resolved, rest), nil
		}
		if !errors.Is(err, os.ErrNotExist) || existing == "/" {
			return "", err
		}
		rest = filepath.Join(filepath.Base(existing), rest)
		existing = filepath.Dir(existing)
	}
}

// isTmpfsMountpoint reports whether dir is the root of a tmpfs mount: a
// tmpfs on another device than its parent.
func isTmpfsMountpoint(dir string) (bool, error) {
	var fs unix.Statfs_t
	if err := unix.Statfs(dir, &fs); err != nil {
		return false, err
	}
	if fs.Type != unix.TMPFS_MAGIC {
		return false, nil
	}
	var self, parent unix.Stat_t
	if err := unix.Stat(dir, &self); err != nil {
		return false, err
	}
	if err := unix.Stat(filepath.Dir(dir), &parent); err != nil {
		return false, err
	}
	return self.Dev != parent.Dev, nil
}

// guestLastCap is the guest kernel's highest capability number.
func guestLastCap() int {
	raw, err := os.ReadFile("/proc/sys/kernel/cap_last_cap")
	if err != nil {
		return capLastKnown
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || n < 0 || n > capLastKnown {
		return capLastKnown
	}
	return n
}

// applyAppCapabilities grants cap_add as ambient capabilities and routes the
// start through the exec helper when cap_drop must shrink the bounding set
// (ADR-20261213183620). It runs after applyAppUlimits, which may already have
// made cmd start through the helper.
func applyAppCapabilities(cmd *exec.Cmd, options *api.ContainerOptions, uid uint32) error {
	plan, err := planAppCapabilities(options, uid, guestLastCap())
	if err != nil {
		return err
	}
	if len(plan.Ambient) > 0 {
		if cmd.SysProcAttr == nil {
			cmd.SysProcAttr = &syscall.SysProcAttr{}
		}
		for _, number := range plan.Ambient {
			cmd.SysProcAttr.AmbientCaps = append(cmd.SysProcAttr.AmbientCaps, uintptr(number))
		}
	}
	if !plan.needsHelper() || cmd.Err != nil {
		return nil //nolint:nilerr // cmd.Start reports cmd.Err.
	}
	arg, err := plan.helperArg()
	if err != nil {
		return err
	}
	if cmd.Path == "/proc/self/exe" && len(cmd.Args) > 0 && cmd.Args[0] == appUlimitHelperArg0 {
		cmd.Args = append([]string{appUlimitHelperArg0, arg}, cmd.Args[1:]...)
		return nil
	}
	args, err := ulimitHelperArgs(nil, cmd.Path, cmd.Args)
	if err != nil {
		return err
	}
	cmd.Path, cmd.Args = "/proc/self/exe", append([]string{appUlimitHelperArg0, arg}, args[1:]...)
	return nil
}

// applyOwnCapabilities runs in the exec helper on the thread that then execs
// the app: the bounding set and ambient set are per thread.
func applyOwnCapabilities(plan appCapabilityPlan) error {
	runtime.LockOSThread()
	for _, number := range plan.Drop {
		if err := unix.Prctl(unix.PR_CAPBSET_DROP, uintptr(number), 0, 0, 0); err != nil && !errors.Is(err, unix.EINVAL) {
			return fmt.Errorf("drop capability %d: %w", number, err)
		}
	}
	for _, number := range plan.Lower {
		if err := unix.Prctl(unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_LOWER, uintptr(number), 0, 0); err != nil {
			return fmt.Errorf("lower ambient capability %d: %w", number, err)
		}
	}
	return nil
}

// writeEnvironmentConfigFiles writes the Compose configs declared with
// environment: or external: at their targets before the app starts
// (ADR-20261213183620), owned by root with the config's mode like a baked
// config. A variable without a value writes nothing and leaves a file the
// image has there; only its name is logged.
func writeEnvironmentConfigFiles(files []api.ConfigFile, env []string, secrets map[string]string, log *slog.Logger) error {
	for _, file := range files {
		if file.Environment == "" {
			continue
		}
		value, ok := environmentConfigValue(env, secrets, file.Environment)
		if !ok {
			log.Warn("guest-init: config file has no value; set the variable", "target", file.Target, "variable", file.Environment)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(file.Target), 0o755); err != nil {
			return fmt.Errorf("config %s: %w", file.Target, err)
		}
		tmp := file.Target + ".guest-init.tmp"
		if err := os.WriteFile(tmp, []byte(value), os.FileMode(file.EffectiveMode())); err != nil {
			return fmt.Errorf("config %s: %w", file.Target, err)
		}
		if err := os.Chmod(tmp, os.FileMode(file.EffectiveMode())); err != nil {
			_ = os.Remove(tmp)
			return fmt.Errorf("config %s: %w", file.Target, err)
		}
		if err := os.Rename(tmp, file.Target); err != nil {
			_ = os.Remove(tmp)
			return fmt.Errorf("config %s: %w", file.Target, err)
		}
	}
	return nil
}
