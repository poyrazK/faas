//go:build metal && linux

// adr: 20261209094558 §2.3–§2.5 — a session that writes a named volume and
// then idles is quiet-paused (ADR-1151) with its last writes still in the
// guest's page cache. Every version vmmd takes of it must hold them: one asked
// for, a pause's, and the close's. Production lost them twice, because the
// sync before the version dialed a guest whose vCPUs were stopped. The
// session runs through vmmd's own RunSandbox and SandboxCall RPCs, which is
// where the guest is resumed; fcvm's own test calls SyncSandbox directly.
package fcvm_test

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/fcvm/activity"
	"github.com/onebox-faas/faas/pkg/sandboxproto"
	"github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/vmmdgrpc"
)

func TestMetalSandboxNamedVolumeIdleWriter(t *testing.T) {
	kernel := os.Getenv("FAAS_TEST_KERNEL")
	base := os.Getenv("FAAS_TEST_AGENT_RUN_BASE")
	if kernel == "" || base == "" {
		t.Skip("set FAAS_TEST_KERNEL and FAAS_TEST_AGENT_RUN_BASE")
	}
	fcvm.WithCgroupRootAtForTest(t, "/sys/fs/cgroup")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	tracker := activity.NewWithDefaults()
	m := tcpPublicManager(t, kernel, base).
		WithQuietPause(fcvm.QuietPauseConfig{Activity: tracker, Tick: 20 * time.Millisecond})
	go m.RunQuietPause(ctx)

	// Volumes live on the node's /srv/fc (XFS, reflinks) as in production.
	volumeRoot, err := os.MkdirTemp("/srv/fc", ".sbx-idle-writer-metal-")
	if err != nil {
		volumeRoot = t.TempDir()
	} else {
		t.Cleanup(func() { _ = os.RemoveAll(volumeRoot) })
	}
	store, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &idleWriter{m: m, store: store, volumes: fcvm.NewSandboxVolumes(volumeRoot),
		account: uuid.NewString(), volumeID: uuid.NewString(), base: base, layer: fcvm.SandboxRootLayerForTest(t)}
	w.client = serveVmmdServer(t, vmmdgrpc.NewWithCPUAndNetAndActivity(acceptanceSignalAdapter{m}, nil,
		os.Getenv("FAAS_TEST_FC_VERSION"), slog.Default(), nil, nil, tracker).
		WithAgentRuns(true).WithSandboxWorkspaces(store).WithSandboxVolumes(w.volumes))

	w.start(ctx, t, "sbx-idle-writer-a", "")
	w.writeThenIdle(ctx, t, "one")
	w.send(t, &vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_VolumeVersion{VolumeVersion: &vmmdpb.RunSandboxVolumeVersion{}}})
	version := w.nextVersion(t)
	if !version.GetRequested() {
		t.Error("the version asked for is not marked requested: the guest was not synced")
	}
	w.wantNote(ctx, t, version.GetBackupId(), "one")

	w.writeThenIdle(ctx, t, "two")
	w.send(t, &vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Pause{Pause: &vmmdpb.RunSandboxPause{CaptureId: uuid.NewString()}}})
	if version = w.nextVersion(t); !version.GetPause() {
		t.Errorf("the pause's version is not marked pause: %v", version)
	}
	w.wantNote(ctx, t, version.GetBackupId(), "two")
	w.recv(t, func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetPaused() != nil })
	w.end(t)

	// The volume's next writer starts from the pause's version.
	recorded := version.GetBackupId()
	w.start(ctx, t, "sbx-idle-writer-b", version.GetBackupId())
	if out := w.exec(ctx, t, "cat /data/note.txt"); out != "two\n" {
		t.Errorf("the next writer reads %q, want %q", out, "two\n")
	}
	w.writeThenIdle(ctx, t, "three")
	w.send(t, &vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Close{Close: &vmmdpb.RunSandboxClose{}}})
	if version = w.nextVersion(t); !version.GetFinal() {
		t.Errorf("the close's version is not marked final: %v", version)
	}
	w.wantNote(ctx, t, version.GetBackupId(), "three")
	w.end(t)

	// Another session is promised the whole budget, so the copy goes: the
	// close's version holds all of it (ADR-20261231023000).
	budget := api.LargestSandboxVolumeSessionGB()
	if err := w.volumes.SetNodeBudgetGB(budget); err != nil {
		t.Fatal(err)
	}
	release, err := w.volumes.Claim([]fcvm.SandboxVolumeClaim{{AccountID: w.account, Key: uuid.NewString(), SizeGB: budget}})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("the closed copy shares every block with its version: %v", fcvm.SharesBackupForTest(w.volumes, w.account, w.volumeID))
	got, err := w.volumes.ReclaimIdle(ctx, store)
	release()
	if err != nil || got.Evicted != 1 || got.Kept != 0 || w.volumes.Exists(w.account, w.volumeID) {
		t.Fatalf("reclaim after the close = %+v, %v; the idle copy must go", got, err)
	}
	// agentd never recorded the close's version: the next writer still
	// starts from it, as it would have from the copy.
	w.start(ctx, t, "sbx-idle-writer-c", recorded)
	if out := w.exec(ctx, t, "cat /data/note.txt"); out != "three\n" {
		t.Errorf("after its copy went, the next writer reads %q, want %q", out, "three\n")
	}
	// A copy a session has open never goes.
	if got, err := w.volumes.ReclaimIdle(ctx, store); err != nil || got.Evicted != 0 || !w.volumes.Exists(w.account, w.volumeID) {
		t.Errorf("reclaim under a live session = %+v, %v", got, err)
	}
	w.send(t, &vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Close{Close: &vmmdpb.RunSandboxClose{}}})
	w.end(t)
}

// idleWriter is a session writing one named volume at /data, and what the
// test reads its versions with.
type idleWriter struct {
	m                              *fcvm.Manager
	client                         vmmdpb.VmmdClient
	store                          storage.StorageBackend
	volumes                        *fcvm.SandboxVolumes
	account, volumeID, base, layer string
	instance, sandboxID            string
	stream                         vmmdpb.Vmmd_RunSandboxClient
}

func (w *idleWriter) start(ctx context.Context, t *testing.T, instance, latest string) {
	t.Helper()
	w.instance, w.sandboxID = instance, uuid.NewString()
	stream, err := w.client.RunSandbox(ctx)
	if err != nil {
		t.Fatal(err)
	}
	w.stream = stream
	t.Cleanup(func() { _ = w.m.Destroy(context.Background(), instance) })
	w.send(t, &vmmdpb.RunSandboxRequest{Frame: &vmmdpb.RunSandboxRequest_Start{Start: &vmmdpb.RunSandboxStart{
		Instance: instance, SandboxId: w.sandboxID, AccountId: w.account, Plan: string(api.PlanPro), BaseKey: w.base, LayerKey: w.layer,
		VcpuCount: 1, MemSizeMib: int32(fcvm.MetalSandboxMemMiBForTest(t)), CpuMillicores: 1000,
		NetworkMode: api.SandboxNetworkNone, QuietPauseAfterMs: 200,
		NamedVolumes: []*vmmdpb.RunSandboxNamedVolume{{VolumeId: w.volumeID, Mode: "rw", MountPath: "/data", SizeGb: 1, LatestVersionId: latest}},
	}}})
	w.recv(t, func(ev *vmmdpb.RunSandboxEvent) bool { return ev.GetBooted() != nil })
}

func (w *idleWriter) send(t *testing.T, req *vmmdpb.RunSandboxRequest) {
	t.Helper()
	if err := w.stream.Send(req); err != nil {
		t.Fatalf("send %T: %v", req.GetFrame(), err)
	}
}

// recv reads events until want accepts one.
func (w *idleWriter) recv(t *testing.T, want func(*vmmdpb.RunSandboxEvent) bool) *vmmdpb.RunSandboxEvent {
	t.Helper()
	for {
		ev, err := w.stream.Recv()
		if err != nil {
			t.Fatalf("the session's stream ended: %v", err)
		}
		if r := ev.GetPauseRefused(); r != nil {
			t.Fatalf("the pause was refused: %s", r.GetReason())
		}
		if want(ev) {
			return ev
		}
	}
}

// nextVersion waits for the volume's next stored version.
func (w *idleWriter) nextVersion(t *testing.T) *vmmdpb.RunSandboxVolumeBackup {
	t.Helper()
	return w.recv(t, func(ev *vmmdpb.RunSandboxEvent) bool {
		return ev.GetVolumeBackup().GetNamedVolumeId() == w.volumeID
	}).GetVolumeBackup()
}

// end drains the stream, so vmmd has destroyed the VM when it returns.
func (w *idleWriter) end(t *testing.T) {
	t.Helper()
	for {
		if _, err := w.stream.Recv(); err != nil {
			return
		}
	}
}

// exec runs script in the session through SandboxCall, as a customer's
// command does.
func (w *idleWriter) exec(ctx context.Context, t *testing.T, script string) string {
	t.Helper()
	req, err := json.Marshal(sandboxproto.Request{Op: sandboxproto.OpExec, Argv: []string{"/bin/sh", "-c", script},
		TimeoutMillis: 30_000, MaxOutputBytes: 1 << 16})
	if err != nil {
		t.Fatal(err)
	}
	call, err := w.client.SandboxCall(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := call.Send(&vmmdpb.SandboxCallRequest{Message: &vmmdpb.SandboxCallRequest_Start{Start: &vmmdpb.SandboxCallStart{
		Instance: w.instance, SandboxId: w.sandboxID, Request: req}}}); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for {
		ev, err := call.Recv()
		if err != nil {
			t.Fatalf("exec %q: %v", script, err)
		}
		switch f := ev.GetFrame(); f.GetType() {
		case sandboxproto.FrameStdout, sandboxproto.FrameStderr:
			out.Write(f.GetBody())
		case sandboxproto.FrameError:
			t.Fatalf("exec %q: %s", script, f.GetBody())
		case sandboxproto.FrameResult:
			var result sandboxproto.ExecResult
			if err := sandboxproto.DecodeStrict(f.GetBody(), &result); err != nil || result.ExitCode != 0 {
				t.Fatalf("exec %q: exit %d, %v\n%s", script, result.ExitCode, err, out.String())
			}
			return out.String()
		}
	}
}

// writeThenIdle writes note to the volume without a sync and waits for the
// guest to be quiet-paused, well before its kernel writes back dirty pages.
func (w *idleWriter) writeThenIdle(ctx context.Context, t *testing.T, note string) {
	t.Helper()
	w.exec(ctx, t, "echo "+note+" > /data/note.txt")
	for deadline := time.Now().Add(4 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if paused, _ := w.m.QuietPauseState(w.instance); paused {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the idle writer was never quiet-paused")
		}
	}
}

// wantNote restores a stored version on the host, as a reader's start does,
// and checks what its note.txt holds.
func (w *idleWriter) wantNote(ctx context.Context, t *testing.T, versionID, note string) {
	t.Helper()
	key := "ro-" + versionID
	path, err := w.volumes.RestoreBackupFrom(ctx, w.store, w.account, w.volumeID, key, versionID)
	if err != nil {
		t.Fatalf("restore version %s: %v", versionID, err)
	}
	if err := w.volumes.ReplayJournal(ctx, w.account, key); err != nil {
		t.Fatalf("replay version %s's journal: %v", versionID, err)
	}
	out, err := exec.CommandContext(ctx, "debugfs", "-R", "cat /note.txt", path).Output()
	if err != nil {
		t.Fatalf("read version %s: %v", versionID, err)
	}
	if string(out) != note+"\n" {
		t.Errorf("the version holds %q, want %q: the idle writer's last write is missing", out, note+"\n")
	}
}
