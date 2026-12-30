//go:build metal

package fcvm

// adr: 20261228093500 §4 — a job reads stored volume versions and writes a
// private copy. What a successful one wrote, down to its last write, becomes
// the next version once its VM is gone. A failed one leaves nothing.

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/wire"
)

func TestMetalJobVolumes(t *testing.T) {
	work, err := os.MkdirTemp("/srv/fc", ".job-volumes-metal-")
	if err != nil {
		work = t.TempDir()
	} else {
		t.Cleanup(func() { _ = os.RemoveAll(work) })
	}
	kernel, base, layer := memoryShareMetalImages(t, work)
	ctx := context.Background()
	fcVersion, err := DetectFirecrackerVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	withCgroupRootAt(t, "/sys/fs/cgroup")
	store, err := storage.NewLocalStorageBackend(filepath.Join(work, "shared"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Put(ctx, wire.ScanKeyForBaseKey(base), bytes.NewReader([]byte(`{"image":"metal-job-volumes","findings":{"CRITICAL":0}}`))); err != nil {
		t.Fatal(err)
	}
	account, models, out, modelsV1 := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	storeAppVolumeVersion(t, store, work, account, models, modelsV1, "one")

	reads := NewVolumeReadCache(filepath.Join(work, "volume-reads"), 8<<30, NewSandboxVolumes(filepath.Join(work, "volumes")))
	reads.disk = roomyDisk
	jobs := NewSandboxVolumes(filepath.Join(work, "job-volumes"))
	m := NewManager(wire.ExecRunner{}, newMetalVMM(t, 60*time.Second).WithStorage(store), Paths{Kernel: kernel}, fcVersion, nil, nil)
	m.WithStorage(store)
	m.WithVolumeReads(reads).WithJobVolumes(jobs)

	// run boots a job, waits for its exit and stops its VM.
	run := func(command string, vols ...JobVolume) (string, JobExitPayload) {
		t.Helper()
		instance := uuid.NewString()
		if _, err := m.BootJob(ctx, JobBootRequest{Instance: instance, AccountID: account, RunID: uuid.NewString(), Plan: api.PlanPro,
			KernelKey: kernel, BaseKey: base, ImageRef: layer, Command: []string{"/bin/busybox", "sh", "-c", command},
			VcpuCount: 1, MemSizeMiB: 256, TaskTimeoutSec: 60, LeaseToken: uuid.NewString(), Volumes: vols}); err != nil {
			t.Fatalf("boot: %v", err)
		}
		t.Cleanup(func() { _ = m.Destroy(context.Background(), instance) })
		exit, err := m.WaitJobExit(ctx, instance, 90*time.Second)
		if err != nil {
			t.Fatalf("exit: %v", err)
		}
		if _, err := m.PublishJobVolume(ctx, JobVolumePublish{Instance: instance, AccountID: account, VolumeID: out, VersionID: uuid.NewString()}); !errors.Is(err, ErrJobVolumeInUse) {
			t.Fatalf("published with the VM alive: %v", err)
		}
		if err := m.Destroy(ctx, instance); err != nil {
			t.Fatal(err)
		}
		return instance, exit
	}
	publish := func(instance string) string {
		t.Helper()
		version := uuid.NewString()
		for range 2 { // The answer to the first may be lost.
			b, err := m.PublishJobVolume(ctx, JobVolumePublish{Instance: instance, AccountID: account, VolumeID: out, VersionID: version})
			if err != nil {
				t.Fatalf("publish: %v", err)
			}
			t.Logf("published %s: %d bytes sent", version, b.Stats.BytesUploaded)
		}
		return version
	}
	readModels := JobVolume{VolumeID: models, VersionID: modelsV1, MountPath: "/models"}
	writeOut := func(version string) JobVolume {
		return JobVolume{VolumeID: out, VersionID: version, MountPath: "/out", Write: true, SizeGB: 1}
	}

	// From an empty volume. The command ends right after its write, and a
	// process it leaves behind keeps the volume busy.
	first, exit := run(`(cd /out && exec sleep 300) & cat /models/note.txt > /out/a && ! touch /models/x 2>/dev/null`, readModels, writeOut(""))
	if exit.ErrorClass != "succeeded" {
		t.Fatalf("first job: %+v", exit)
	}
	v1 := publish(first)

	second, exit := run(`test "$(cat /out/a)" = one && echo two > /out/b`, writeOut(v1))
	if exit.ErrorClass != "succeeded" {
		t.Fatalf("second job: %+v", exit)
	}
	v2 := publish(second)

	// A failed job changes no version, and its copy goes.
	failed, exit := run(`rm /out/a; exit 3`, writeOut(v2))
	if exit.ErrorClass == "succeeded" || exit.ExitCode != 3 {
		t.Fatalf("failing job: %+v", exit)
	}
	if err := m.DropJobVolume(account, failed); err != nil {
		t.Fatal(err)
	}
	if _, err := m.PublishJobVolume(ctx, JobVolumePublish{Instance: failed, AccountID: account, VolumeID: out, VersionID: uuid.NewString()}); !errors.Is(err, ErrJobVolumeGone) {
		t.Fatalf("publish a dropped copy = %v", err)
	}
	for version, command := range map[string]string{
		v1: `test "$(cat /in/a)" = one && test ! -e /in/b`,
		v2: `test "$(cat /in/a)$(cat /in/b)" = onetwo`,
	} {
		if _, exit := run(command, JobVolume{VolumeID: out, VersionID: version, MountPath: "/in"}); exit.ErrorClass != "succeeded" {
			t.Fatalf("read back %s: %+v", version, exit)
		}
	}
	left, err := filepath.Glob(filepath.Join(work, "job-volumes", "*", "*"))
	if err != nil || len(left) != 0 || m.LeasedCount() != 0 || len(reads.readers) != 0 {
		t.Fatalf("left behind: files %v (%v), leases %d, readers %v", left, err, m.LeasedCount(), reads.readers)
	}
}
