package fcvm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/jailsetup"
)

var errNativeNamespaceHeld = errors.New("native jail device cleanup: original namespace still has a task")

// nativeNamespaceHolderError is a task found in a namespace with a retired
// attempt's recorded identity, an nsfs device and inode number.
type nativeNamespaceHolderError struct {
	err       error
	PID       int
	StartTime uint64
	Task      string
	Comm      string
	Cgroup    string
}

func (e *nativeNamespaceHolderError) Error() string {
	return fmt.Sprintf("%v (process %d %q, task %s, cgroup %q)", e.err, e.PID, e.Comm, e.Task, e.Cgroup)
}

func (e *nativeNamespaceHolderError) Unwrap() error { return e.err }

// namespaceRemoved proves a retired attempt's mount namespace is gone. Linux
// reuses a namespace's inode number once the namespace is freed, so a task
// under the recorded identity can sit in a newer namespace that took the
// number (ADR-568 amendment 2026-10-31). When that task is the recorded VM
// process of another instance's live launch, its jail's namespace holds the
// number now. Two live namespaces never share one, so the retired attempt's
// namespace ended. Any other holder still refuses recovery.
func (j *nativeHostHelperJournal) namespaceRemoved(ctx context.Context, scope jailsetup.DeviceSetupScope, retired string) error {
	err := j.owner.jailDevices.NamespaceRemoved(ctx, scope)
	var holder *nativeNamespaceHolderError
	if errors.As(err, &holder) && j.owner.liveLaunchOfAnotherInstance(holder, retired) {
		return nil
	}
	return err
}

// liveLaunchOfAnotherInstance reports whether holder is the launched process of
// a live launch record for an instance other than retired. The holder's cgroup
// leaf names its instance, as native recovery reads it (nativeProcessCgroup);
// the record must name that same pid and start time.
func (j *nativeLaunchJournal) liveLaunchOfAnotherInstance(holder *nativeNamespaceHolderError, retired string) bool {
	instance := path.Base(holder.Cgroup)
	if holder.PID <= 0 || holder.StartTime == 0 || instance == retired || !validNativeInstanceName(instance) {
		return false
	}
	record, err := j.read(instance)
	return err == nil && record.Authorized && !record.Revoked && !record.ResourcesRemoved &&
		record.PID == holder.PID && record.StartTime == holder.StartTime
}

type nativeJailDeviceFrame struct {
	Scope        jailsetup.DeviceSetupScope    `json:"scope"`
	InputsClosed bool                          `json:"inputs_closed"`
	Receipt      *jailsetup.DeviceSetupReceipt `json:"receipt,omitempty"`
}

func (f *nativeJailDeviceFrame) UnmarshalJSON(data []byte) error {
	_, err := nativeJournalObjectFields(data, []string{"scope", "inputs_closed"})
	if err != nil {
		if _, err := nativeJournalObjectFields(data, []string{"scope", "inputs_closed", "receipt"}); err != nil {
			return err
		}
	}
	type plain nativeJailDeviceFrame
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	return decoder.Decode((*plain)(f))
}

type nativeJailDeviceInputs interface {
	Scope() jailsetup.DeviceSetupScope
	Files() []*os.File
	Close() error
}
type nativeJailDeviceBackend interface {
	Prepare(context.Context, nativeLaunchRecord, string, nativeTunSource) (nativeJailDeviceInputs, error)
	InputsRemoved(context.Context, jailsetup.DeviceSetupScope) error
	NamespaceRemoved(context.Context, jailsetup.DeviceSetupScope) error
}

func newNativeJailDeviceCommand(helper string) (*exec.Cmd, error) {
	command, err := newNativeHostHelperCommand(helper, []string{helper})
	if err != nil {
		return nil, err
	}
	command.Args = []string{"vmmd-host-helper", "--launch-jail-device-setup", "3"}
	return command, nil
}

func (j *nativeHostHelperJournal) prepareDeviceInputs(ctx context.Context, owner nativeLaunchRecord, helpers []nativeHostHelperRecord, binding *nativeTunBindRecord) (nativeJailDeviceInputs, error) {
	if j.owner.jailDevices == nil {
		return nil, errors.New("native jail device setup: native handoff backend unavailable")
	}
	for _, record := range helpers {
		if record.JailDevice != nil {
			return nil, errors.New("native jail device setup: original generation already retains a setup frame")
		}
	}
	if owner.Lease.Networkless {
		return j.owner.jailDevices.Prepare(ctx, owner, j.deviceRoot, nativeTunSource{})
	}
	if binding == nil || !sameNativeTunOwner(*binding, owner) || !binding.Ready || binding.Removed {
		return nil, errors.New("native jail device setup: original host TUN binding is absent")
	}
	if binding.Root != j.deviceRoot {
		return nil, errors.New("native jail device setup: original root differs from host TUN authority")
	}
	return j.owner.jailDevices.Prepare(ctx, owner, j.deviceRoot, binding.Source)
}

func (j *nativeHostHelperJournal) confirmDeviceReceipt(ctx context.Context, expected nativeLaunchRecord, data []byte) (err error) {
	if j.deviceTimings != nil {
		j.deviceTimings.receiptStart = time.Now()
	}
	var receipt jailsetup.DeviceSetupReceipt
	if err := json.Unmarshal(data, &receipt); err != nil {
		return err
	}
	lock, err := j.owner.lock(ctx, expected.Lease.Instance)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, lock.Close()) }()
	owner, err := j.owner.read(expected.Lease.Instance)
	if err != nil {
		return err
	}
	if owner.Generation != expected.Generation || owner.KernelBootID != expected.KernelBootID || !sameNativePhysicalLease(owner.Lease, expected.Lease) || owner.Revoked || !owner.Authorized || owner.ResourcesRemoved {
		return errors.New("native jail device receipt: original VM authority changed")
	}
	records, err := j.records(owner)
	if err != nil {
		return err
	}
	for _, record := range records {
		if record.JailDevice == nil {
			continue
		}
		if !record.JailDevice.InputsClosed || !record.Launch.Authorized || !record.Launch.ResourcesRemoved {
			return errors.New("native jail device receipt: producer retirement is incomplete")
		}
		if j.groups == nil {
			return errors.New("native jail device receipt: helper retirement backend unavailable")
		}
		if err := j.groups.Removed(record.Group); err != nil {
			return err
		}
		if err := receipt.Validate(record.JailDevice.Scope); err != nil {
			return err
		}
		record.JailDevice.Receipt = &receipt
		return j.write(owner, record)
	}
	return errors.New("native jail device receipt: original producer frame is absent")
}

func (j *nativeHostHelperJournal) requireDeviceReady(owner nativeLaunchRecord) error {
	records, err := j.records(owner)
	if err != nil {
		return err
	}
	for _, record := range records {
		if record.JailDevice != nil && (record.JailDevice.Receipt == nil || !record.JailDevice.InputsClosed || !record.Launch.ResourcesRemoved) {
			return errors.New("native jail device setup: original device readiness remains uncertain")
		}
	}
	return nil
}

func (j *nativeHostHelperJournal) requireDeviceNamespacesRemoved(ctx context.Context, owner nativeLaunchRecord) error {
	records, err := j.records(owner)
	if err != nil {
		return err
	}
	for _, record := range records {
		scope := nativeSnapshotNamespaceScope(record)
		if scope == nil {
			continue
		}
		inputsClosed := record.JailDevice != nil && record.JailDevice.InputsClosed || record.SnapshotOutput != nil && record.SnapshotOutput.InputsClosed
		if !record.Launch.ResourcesRemoved || !inputsClosed || j.owner.jailDevices == nil {
			return errors.New("native jail device cleanup: original producer has no descriptor retirement proof")
		}
		if err := j.namespaceRemoved(ctx, *scope, record.Launch.Lease.Instance); err != nil {
			return fmt.Errorf("%w; retired attempt: instance %s, generation %s, launch pid %d, purpose %q", err,
				record.Launch.Lease.Instance, record.Launch.Generation, record.Launch.PID, record.Purpose)
		}
	}
	return nil
}

// nativeDeviceTimings records where one native jail device setup spent its wall
// clock, so the native path reports the same bind_tun sub-phases as the legacy
// one. It is observation only: nothing reads it to decide anything.
type nativeDeviceTimings struct {
	// prepareStart is when the helper journal began waiting for the jailer's
	// namespace and root; zero when setup failed before it got there.
	prepareStart time.Time
	// waitMntns and waitChroot are the two jailer waits inside that window.
	waitMntns, waitChroot time.Duration
	// Parent-side boundaries, all recorded on the launch caller's goroutine.
	startCall, startDone, gateReleased, waitDone, receiptStart time.Time
}

// nativeSetupTimes subdivides SetupJailMs on successful native launches.
// Start measures cmd.Start only. The helper can initialize while the parent
// closes descriptors and journals authorization (Gate). Wait measures the
// remaining delay from gate release through observing the helper's exit.
type nativeSetupTimes struct {
	Prepare, Start, Gate, Wait, Retire, Receipt time.Duration
}

// nativeJailDeviceWaits is implemented by device inputs that measured how long
// they waited for the jailer.
type nativeJailDeviceWaits interface {
	JailWaits() (mntns, chroot time.Duration)
}

func (t *nativeDeviceTimings) notePrepare(start time.Time, inputs nativeJailDeviceInputs) {
	if t == nil {
		return
	}
	t.prepareStart = start
	if waits, ok := inputs.(nativeJailDeviceWaits); ok && inputs != nil {
		t.waitMntns, t.waitChroot = waits.JailWaits()
	}
}

// partition splits the setup window [started, ended] into the journal checks
// that precede the wait for the jailer, the two jailer waits, and the rest (the
// journaled helper process, its receipt, and descriptor handoff). The four
// parts add up to the window, as the legacy path's do.
func (t *nativeDeviceTimings) partition(started, ended time.Time) bindTunTimings {
	total := ended.Sub(started)
	if t == nil || t.prepareStart.IsZero() {
		return bindTunTimings{JournalChecks: total}
	}
	checks := min(max(t.prepareStart.Sub(started), 0), total)
	rest := max(total-checks-t.waitMntns-t.waitChroot, 0)
	var setup nativeSetupTimes
	if !t.waitDone.IsZero() && !t.receiptStart.IsZero() {
		setup = nativeSetupTimes{
			Prepare: max(t.startCall.Sub(t.prepareStart)-t.waitMntns-t.waitChroot, 0),
			Start:   t.startDone.Sub(t.startCall),
			Gate:    t.gateReleased.Sub(t.startDone),
			Wait:    t.waitDone.Sub(t.gateReleased),
			Retire:  t.receiptStart.Sub(t.waitDone),
			Receipt: ended.Sub(t.receiptStart),
		}
	}
	return bindTunTimings{
		NativeSetup:   setup,
		JournalChecks: checks,
		WaitMntnsMs:   t.waitMntns.Milliseconds(),
		WaitChrootMs:  t.waitChroot.Milliseconds(),
		SetupJailMs:   rest.Milliseconds(),
	}
}

func (v *JailerVMM) bindNativeJailDevices(ctx context.Context, expected nativeLaunchRecord, root, instance string, uid, gid int) (timings bindTunTimings, result error) {
	started := time.Now()
	var capture nativeDeviceTimings
	defer func() {
		timings = capture.partition(started, time.Now())
		timings.Native = true
	}()
	r := v.nativeRecovery
	if r == nil || expected.Generation != r.generation(instance) || expected.Lease.Instance != instance || expected.Lease.UID != uid || expected.Lease.GID != gid || root != v.chrootRoot(instance) {
		return timings, errors.New("native jail device setup: original local lease authority is unavailable")
	}
	if err := r.acquireDaemonOwnership(ctx); err != nil {
		return timings, err
	}
	helper := r.helper
	var err error
	if helper == "" {
		helper, err = v.ensureMountHelper()
		if err != nil {
			return timings, err
		}
	}
	command, err := newNativeJailDeviceCommand(helper)
	if err != nil {
		return timings, err
	}
	var output nativeHostHelperOutput
	command.Stdout, command.Stderr = &output, &output
	j := nativeHostHelperJournal{owner: r.journal, groups: r.helperGroups, startTime: r.startTime, purpose: nativeHostHelperJailDevices, deviceRoot: root, deviceTimings: &capture}
	if err := j.run(ctx, expected, command, v.nativeCleanupBudget()); err != nil {
		// The trusted setup helper emits bounded syscall/protocol diagnostics,
		// not guest output or runtime secrets. Preserve the original cause.
		return timings, fmt.Errorf("native jail device setup: original helper failed: %w (%s)", err, strings.TrimSpace(string(output.Bytes())))
	}
	return timings, j.confirmDeviceReceipt(ctx, expected, output.Bytes())
}

func (v *JailerVMM) nativeCleanupBudget() time.Duration {
	if v.destroyWait > 0 {
		return v.destroyWait
	}
	return 10 * time.Minute
}
