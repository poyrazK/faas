// adr: 20261222135238 — retire a drain member without the native journal.
package fcvm

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"syscall"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/state"
)

// observedDrainGeneration namespaces the generation of an observed receipt. A
// version 5 UUID tells it apart from the native journal's random generations.
var observedDrainGeneration = uuid.MustParse("6f1d3a54-6a0e-5c1b-9d52-0b7f4c2e8a11")

// observedCgroupDepth covers faas.slice/faas-tenant.slice/<plan-slice>/<scope>
// (ParentCgroupFor) and the flat layout above it, with one level to spare.
const observedCgroupDepth = 5

// hostAbsence proves from the host itself that nothing of an instance is left.
// Anything it cannot read is an error, never absence.
type hostAbsence struct {
	procRoot, netnsRoot, jailBase, cgroupRoot string
	bootID                                    func() (string, error)
}

// WithObservedManagedPostgresDrain lets a vmmd without native process recovery
// retire drain members. Without this opt-in retirement fails closed.
func (m *Manager) WithObservedManagedPostgresDrain() *Manager {
	m.observedDrain = &hostAbsence{procRoot: "/proc", netnsRoot: "/run/netns", jailBase: JailChrootBase,
		cgroupRoot: cgroupRoot, bootID: nativeKernelBootID}
	return m
}

// retireObservedDrain stops the instance through the ordinary confirmed
// teardown, then checks the host. An instance this vmmd does not know is only
// checked: without its lease a teardown could remove a running VM's jail. The
// caller holds the SQL authority, whose fence refuses any later boot of the
// app, so what is absent here stays absent.
func (m *Manager) retireObservedDrain(ctx context.Context, frame state.ManagedPostgresDrainFrame) (proof state.ManagedPostgresDrainProof, err error) {
	if m.appAdmissionGuard == nil {
		return proof, fmt.Errorf("observed retirement needs the app admission guard: %w", state.ErrConflict)
	}
	stop, err := m.beginInstanceStop(ctx, frame.InstanceID)
	if err != nil {
		return proof, err
	}
	defer m.finishInstanceStop(frame.InstanceID, stop)
	if err := m.joinForTeardown(ctx, frame.InstanceID); err != nil {
		return proof, err
	}
	m.mu.Lock()
	live, qualification := m.live[frame.InstanceID], m.qualificationInstances[frame.InstanceID]
	m.mu.Unlock()
	if qualification != nil {
		return proof, fmt.Errorf("instance belongs to a qualification: %w", state.ErrConflict)
	}
	if live != nil && (live.AppID != frame.AppID || live.DeploymentID != frame.DeploymentID) {
		return proof, fmt.Errorf("live instance identity differs: %w", state.ErrConflict)
	}
	if m.teardownIdentity(frame.InstanceID) != nil {
		if _, err := m.destroyWithReservation(ctx, ctx, frame.InstanceID, ""); err != nil {
			return proof, err
		}
	}
	if m.teardownIdentity(frame.InstanceID) != nil {
		return proof, fmt.Errorf("instance is still tracked after teardown: %w", state.ErrConflict)
	}
	if owned, err := m.resourceJournal.Owns(frame.InstanceID); err != nil {
		return proof, err
	} else if owned {
		return proof, fmt.Errorf("instance still has a resource record: %w", state.ErrConflict)
	}
	boot, err := m.observedDrain.confirm(ctx, frame.InstanceID)
	if err != nil {
		return proof, err
	}
	proof = state.ManagedPostgresDrainProof{DrainID: frame.ID, KernelBootID: boot, ProcessesExited: true, ResourcesRemoved: true,
		NativeGeneration: uuid.NewSHA1(observedDrainGeneration, []byte(frame.InstanceID+"/"+frame.WakeID+"/"+boot)).String()}
	if !proof.ValidFor(frame) {
		return state.ManagedPostgresDrainProof{}, state.ErrConflict
	}
	return proof, nil
}

// confirm returns the kernel boot the absence was observed on.
func (h *hostAbsence) confirm(ctx context.Context, instance string) (string, error) {
	boot, err := h.bootID()
	if err != nil {
		return "", fmt.Errorf("read kernel boot: %w", err)
	}
	for _, check := range []func(context.Context, string) error{h.noProcess, h.noCgroup, h.noNamespace, h.noJail} {
		if err := check(ctx, instance); err != nil {
			return "", err
		}
	}
	return boot, nil
}

func survives(what, path string) error {
	return fmt.Errorf("%s survives at %s: %w", what, path, state.ErrConflict)
}

// noProcess looks for a jailer or Firecracker started with --id <instance>.
func (h *hostAbsence) noProcess(ctx context.Context, instance string) error {
	entries, err := os.ReadDir(h.procRoot)
	if err != nil {
		return err
	}
	seen := false
	for _, entry := range entries {
		if _, err := strconv.Atoi(entry.Name()); err != nil {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		seen = true
		path := filepath.Join(h.procRoot, entry.Name(), "cmdline")
		raw, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) {
			continue // The process exited during the scan.
		}
		if err != nil {
			return err
		}
		if commandNamesInstance(raw, instance) {
			return survives("process", path)
		}
	}
	if !seen {
		return errors.New("process inventory is empty")
	}
	return nil
}

func commandNamesInstance(cmdline []byte, instance string) bool {
	args := bytes.Split(cmdline, []byte{0})
	for i, arg := range args {
		if string(arg) == "--id="+instance || string(arg) == "--id" && i+1 < len(args) && string(args[i+1]) == instance {
			return true
		}
	}
	return false
}

// noCgroup covers processes that no longer carry the VM's command line: the
// kernel refuses to remove a cgroup that still has members.
func (h *hostAbsence) noCgroup(ctx context.Context, instance string) error {
	scope := PerInstanceScope(instance)
	var walk func(string, int) error
	walk = func(dir string, depth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := os.ReadDir(dir)
		if depth > 0 && (errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENODEV)) {
			return nil // Another instance's cgroup went away during the walk.
		}
		if err != nil {
			return err
		}
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			path := filepath.Join(dir, entry.Name())
			if entry.Name() == scope {
				return survives("cgroup", path)
			}
			if depth+1 < observedCgroupDepth {
				if err := walk(path, depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walk(h.cgroupRoot, 0)
}

func (h *hostAbsence) noNamespace(_ context.Context, instance string) error {
	return pathAbsent("network namespace", filepath.Join(h.netnsRoot, "fc-"+instance))
}

// noJail checks every Firecracker version's jails: an adopted VM keeps the
// version that started it.
func (h *hostAbsence) noJail(_ context.Context, instance string) error {
	versions, err := os.ReadDir(h.jailBase)
	if err != nil {
		return err
	}
	for _, version := range versions {
		if !version.IsDir() {
			continue
		}
		if err := pathAbsent("jail", filepath.Join(h.jailBase, version.Name(), instance)); err != nil {
			return err
		}
	}
	return nil
}

func pathAbsent(what, path string) error {
	switch _, err := os.Lstat(path); {
	case err == nil:
		return survives(what, path)
	case errors.Is(err, fs.ErrNotExist):
		return nil
	default:
		return err
	}
}
