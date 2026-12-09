package vmmdgrpc_test

// adr: 20261209094558 §2.4 — vmmd checks a session's named volumes before
// it prepares any: at most eight, each a UUID with a mode and size, a
// version only a reader's, never with a capture restore, a reattach or a
// task; a vmmd keeping no volumes refuses them.

import (
	"testing"

	"google.golang.org/grpc/codes"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/fcvm"
)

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
		{"a capture restore of a writer", func(s *vmmdpb.RunSandboxStart) {
			namedVolume(nil)(s)
			s.SessionCapture = true
		}},
		{"a capture restore of an empty reader", func(s *vmmdpb.RunSandboxStart) {
			namedVolume(func(v *vmmdpb.RunSandboxNamedVolume) { v.Mode = "ro" })(s)
			s.SessionCapture = true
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
	// A vmmd keeping no volumes refuses them before the boot.
	if got := startWithVolume(t, newVolumeClient(t, &sandboxRunVMM{}, nil), namedVolume(nil)); got != codes.Unimplemented {
		t.Fatalf("no volume keeper: code = %v", got)
	}
}
