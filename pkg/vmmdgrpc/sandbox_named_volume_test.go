package vmmdgrpc_test

// adr: 20261209094558 §2.4 — vmmd checks a session's named volumes before
// it prepares any: at most eight, each a UUID with a mode and size, a
// version only a reader's, never with a reattach or a task; a capture
// restore carries pinned read-only versions, and a resume (no forked_from)
// its writer's volume too (§2.5); a vmmd keeping no volumes refuses them.

import (
	"testing"

	"google.golang.org/grpc/codes"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/fcvm"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/storagekey"
)

// fromCapture makes a start restore the session's own capture, a fork's
// when from is set.
func fromCapture(from string) func(*vmmdpb.RunSandboxStart) {
	return func(s *vmmdpb.RunSandboxStart) {
		key := state.SnapshotCaptureMemKey(storagekey.SandboxSessionSnapshotNamespace("acct-1"), "", testCaptureID)
		s.SessionCapture, s.ForkedFrom = true, from
		s.Snapshot = &vmmdpb.AgentRunSnapshot{StorageKey: key, VmstateStorageKey: state.SnapshotVMStateKey(state.Snapshot{StorageKey: key}),
			FcVersion: "1.10.0", MemBytes: 1 << 30}
	}
}

const namedVolumeID = "6f1c2d1e-8a4b-4c55-9d0e-1f2a3b4c5d6e"

func namedVolume(edit func(*vmmdpb.RunSandboxNamedVolume)) func(*vmmdpb.RunSandboxStart) {
	return func(s *vmmdpb.RunSandboxStart) {
		v := &vmmdpb.RunSandboxNamedVolume{VolumeId: namedVolumeID, Mode: "rw", MountPath: "/data", SizeGb: 1}
		if edit != nil {
			edit(v)
		}
		s.NamedVolumes = append(s.NamedVolumes, v)
	}
}

func TestRunSandboxNamedVolumesAreCheckedBeforeTheBoot(t *testing.T) {
	cli := newVolumeClient(t, &sandboxRunVMM{}, fcvm.NewSandboxVolumes(t.TempDir()))
	nine := func(s *vmmdpb.RunSandboxStart) {
		for range fcvm.SandboxNamedVolumesMax + 1 {
			namedVolume(func(v *vmmdpb.RunSandboxNamedVolume) { v.Mode = "ro" })(s)
		}
	}
	for _, tc := range []struct {
		name string
		edit func(*vmmdpb.RunSandboxStart)
	}{
		{"too many", nine},
		{"no UUID", namedVolume(func(v *vmmdpb.RunSandboxNamedVolume) { v.VolumeId = "data" })},
		{"no mode", namedVolume(func(v *vmmdpb.RunSandboxNamedVolume) { v.Mode = "" })},
		{"no size", namedVolume(func(v *vmmdpb.RunSandboxNamedVolume) { v.SizeGb = 0 })},
		{"a writer's version", namedVolume(func(v *vmmdpb.RunSandboxNamedVolume) { v.VersionId = namedVolumeID })},
		{"a version that is no UUID", namedVolume(func(v *vmmdpb.RunSandboxNamedVolume) { v.Mode, v.VersionId = "ro", "v1" })},
		{"a fork of a writer without its copy", func(s *vmmdpb.RunSandboxStart) {
			namedVolume(nil)(s)
			fromCapture("sbx-src")(s)
		}},
		{"a fork of an empty reader", func(s *vmmdpb.RunSandboxStart) {
			namedVolume(func(v *vmmdpb.RunSandboxNamedVolume) { v.Mode = "ro" })(s)
			fromCapture("sbx-src")(s)
		}},
		{"a resume of an empty reader", func(s *vmmdpb.RunSandboxStart) {
			namedVolume(func(v *vmmdpb.RunSandboxNamedVolume) { v.Mode = "ro" })(s)
			fromCapture("")(s)
		}},
		{"a task", func(s *vmmdpb.RunSandboxStart) {
			namedVolume(nil)(s)
			s.Task = &vmmdpb.RunSandboxTask{Kind: "browse", Url: "https://example.com"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := startWithVolume(t, cli, tc.edit); got != codes.InvalidArgument {
				t.Fatalf("code = %v, want InvalidArgument", got)
			}
		})
	}
	// A fork with a copy of what its source writes passes the checks; without
	// a store its volume cannot be prepared.
	if got := startWithVolume(t, cli, func(s *vmmdpb.RunSandboxStart) {
		namedVolume(func(v *vmmdpb.RunSandboxNamedVolume) { v.LatestVersionId = testCaptureID })(s)
		fromCapture("sbx-src")(s)
	}); got == codes.InvalidArgument || got == codes.OK {
		t.Fatalf("a fork of a writer: code = %v", got)
	}
	// A vmmd keeping no volumes refuses them before the boot.
	if got := startWithVolume(t, newVolumeClient(t, &sandboxRunVMM{}, nil), namedVolume(nil)); got != codes.Unimplemented {
		t.Fatalf("no volume keeper: code = %v", got)
	}
}
