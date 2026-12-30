// adr: 20261230101742

package vmmdgrpc_test

import (
	"os"
	"testing"

	"google.golang.org/grpc/codes"

	vmmdpb "github.com/onebox-faas/faas/api/proto/onebox/faas/vmmd/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/fcvm"
)

// A session whose volumes do not fit the node's budget is refused for
// capacity before a VM boots or a volume is made, and holds nothing.
func TestSandboxRefusedWithoutVolumeDisk(t *testing.T) {
	root := t.TempDir()
	volumes := fcvm.NewSandboxVolumes(root)
	budget := api.LargestSandboxVolumeSessionGB()
	if err := volumes.SetNodeBudgetGB(budget); err != nil {
		t.Fatal(err)
	}
	release, err := volumes.Claim([]fcvm.SandboxVolumeClaim{{AccountID: "other", Key: "other", SizeGB: budget - 1}})
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	vmm := &sandboxRunVMM{}
	cli := newVolumeClient(t, vmm, volumes)
	named := func(mode string) func(*vmmdpb.RunSandboxStart) {
		return func(s *vmmdpb.RunSandboxStart) {
			s.NamedVolumes = []*vmmdpb.RunSandboxNamedVolume{{VolumeId: "33333333-3333-4333-8333-333333333333", MountPath: "/data", Mode: mode, SizeGb: 2}}
		}
	}
	for name, edit := range map[string]func(*vmmdpb.RunSandboxStart){
		"workspace volume": func(s *vmmdpb.RunSandboxStart) { s.VolumeGb = 2 },
		"written volume":   named("rw"),
		"read volume":      named("ro"),
	} {
		t.Run(name, func(t *testing.T) {
			if got := startWithVolume(t, cli, edit); got != codes.Unavailable && got != codes.ResourceExhausted {
				t.Fatalf("code = %s, want a capacity refusal", got)
			}
		})
	}
	if woken, _, _, _ := vmm.state(); woken != 0 {
		t.Fatalf("%d VMs booted without disk for their volumes", woken)
	}
	if got, want := volumes.ClaimedBytes(), int64(budget-1)<<30; got != want {
		t.Fatalf("claimed %d bytes after the refusals, want the other session's %d", got, want)
	}
	if volumes.RefusedClaims() != 3 {
		t.Fatalf("refused = %d, want 3", volumes.RefusedClaims())
	}
	if files, err := os.ReadDir(root); err != nil || len(files) != 0 {
		t.Fatalf("a refused session left files: %v %v", files, err)
	}
}
