package dbvm

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/onebox-faas/faas/pkg/dbguest"
)

// A database VM that fails leaves only a stable error code behind: its jail
// goes with its console, which holds PostgreSQL's own words. teardown keeps
// the console's end on the node for an operator. PostgreSQL logs the
// statements it rejects, so the files are customer data: root only, never
// copied into vmmd's log, and deleted with the volume.
const (
	failureRoot = "failures"
	// failureTailBytes and failuresKept bound them per database.
	failureTailBytes = 256 << 10
	failuresKept     = 5
	// spareFailures names the files of spares no database had adopted.
	spareFailures = "spare"
	// consoleDrainTimeout bounds the wait for an exited VM's last output.
	consoleDrainTimeout = 2 * time.Second
	stopStatusTimeout   = 2 * time.Second
)

// failWith notes why the VM failed; the first reason stands.
func (vm *databaseVM) failWith(reason string) {
	vm.failure.CompareAndSwap(nil, &reason)
}

// stopReason reports why a VM about to be stopped counts as failed, or ""
// for one that serves.
func (r *Runtime) stopReason(ctx context.Context, vm *databaseVM) string {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), stopStatusTimeout)
	defer cancel()
	resp, err := Control(ctx, r.udsPath(vm), dbguest.Request{Op: dbguest.OpStatus})
	switch {
	case vm.hasExited():
		return "the VM exited on its own"
	case err != nil:
		return "the guest did not answer: " + err.Error()
	case resp.State == dbguest.StateFailed:
		return "the guest reported " + resp.Error
	case resp.State == dbguest.StateStarting:
		return "stopped before PostgreSQL was ready"
	}
	return ""
}

// FailureDir is where failed VMs' consoles are kept.
func (r *Runtime) FailureDir() string { return filepath.Join(r.cfg.VolumeRoot, failureRoot) }

// keepFailure saves a failed VM's console, once its process is gone and
// before its jail and cgroup are. It never fails the teardown.
func (r *Runtime) keepFailure(id string, vm *databaseVM) {
	reason := vm.failure.Load()
	if reason == nil {
		return
	}
	if vm.volume == "" {
		id = spareFailures
	}
	if vm.consoleDone != nil {
		select {
		case <-vm.consoleDone:
		case <-time.After(consoleDrainTimeout):
		}
	}
	details := vm.exitDetails(r.cfg.ParentCgroup)
	path, err := r.writeFailure(id, fmt.Sprintf("reason: %s\n%s", *reason, details), filepath.Join(vm.dir, "console.log"), time.Now().UTC())
	if err != nil {
		r.logWarn("dbvm: database VM failed; its console could not be kept", "database_id", id, "reason", *reason, "exit", details, "err", err)
		return
	}
	r.logWarn("dbvm: database VM failed", "database_id", id, "reason", *reason, "exit", details, "console", path)
}

// exitDetails says how the process ended and whether the kernel killed it
// for memory, which its console cannot show.
func (vm *databaseVM) exitDetails(parentCgroup string) string {
	var out []string
	if vm.cmd != nil && vm.hasExited() && vm.cmd.ProcessState != nil {
		out = append(out, "process: "+vm.cmd.ProcessState.String())
	}
	events, err := os.ReadFile(filepath.Join("/sys/fs/cgroup", parentCgroup, vm.jailID, "memory.events"))
	if err == nil {
		for _, line := range strings.Split(string(events), "\n") {
			if n, ok := strings.CutPrefix(line, "oom_kill "); ok && n != "0" {
				out = append(out, "oom_kill: "+n)
			}
		}
	}
	return strings.Join(out, ", ")
}

// writeFailure writes header and the console's end to a new file and drops
// the database's oldest ones.
func (r *Runtime) writeFailure(id, header, console string, now time.Time) (string, error) {
	if err := os.MkdirAll(r.FailureDir(), 0o700); err != nil {
		return "", err
	}
	tail, err := readTail(console, failureTailBytes)
	if err != nil {
		header += "\nno console: " + err.Error()
	}
	path := filepath.Join(r.FailureDir(), id+"-"+now.Format("20060102T150405.000000000Z")+".log")
	if err := os.WriteFile(path, append([]byte(header+"\n\n"), tail...), 0o600); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	kept, err := r.failures(id)
	if err != nil {
		return path, nil //nolint:nilerr // the file is written; the next failure trims
	}
	for _, old := range kept[:max(0, len(kept)-failuresKept)] {
		_ = os.Remove(old)
	}
	return path, nil
}

// failures lists a database's kept consoles, oldest first.
func (r *Runtime) failures(id string) ([]string, error) {
	paths, err := filepath.Glob(filepath.Join(r.FailureDir(), id+"-*.log"))
	slices.Sort(paths)
	return paths, err
}

// deleteFailures removes a deleted database's kept consoles.
func (r *Runtime) deleteFailures(id string) error {
	paths, err := r.failures(id)
	if err != nil {
		return err
	}
	for _, path := range paths {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("dbvm: delete kept console: %w", err)
		}
	}
	return nil
}

// readTail reads the end of a regular file. vmmd writes the console itself,
// above the jail; refusing links and pipes keeps that from mattering.
func readTail(path string, limit int64) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0) //nolint:gosec // vmmd's own file
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}
	if _, err := f.Seek(max(0, info.Size()-limit), io.SeekStart); err != nil {
		return nil, err
	}
	return io.ReadAll(io.LimitReader(f, limit))
}
