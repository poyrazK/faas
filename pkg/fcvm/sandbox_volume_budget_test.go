// adr: 20261230101742

package fcvm

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

const budgetGB = int64(1) << 30

func claimOf(key string, gb int) SandboxVolumeClaim {
	return SandboxVolumeClaim{AccountID: "acct", Key: key, SizeGB: gb}
}

func mustClaim(t *testing.T, v *SandboxVolumes, claims ...SandboxVolumeClaim) func() {
	t.Helper()
	release, err := v.Claim(claims)
	if err != nil {
		t.Fatal(err)
	}
	return release
}

func TestVolumeClaimsStayWithinTheNodeBudget(t *testing.T) {
	v := NewSandboxVolumes(t.TempDir())
	if err := v.SetNodeBudgetGB(api.LargestSandboxVolumeSessionGB()); err != nil {
		t.Fatal(err)
	}
	whole := api.LargestSandboxVolumeSessionGB()
	first := mustClaim(t, v, claimOf("a", whole-10), claimOf("b", 5))
	if _, err := v.Claim([]SandboxVolumeClaim{claimOf("c", 3), claimOf("d", 3)}); !errors.Is(err, ErrSandboxVolumeDiskFull) {
		t.Fatalf("a claim past the budget: %v", err)
	}
	if got := v.ClaimedBytes(); got != int64(whole-5)*budgetGB {
		t.Fatalf("a refused claim kept something: %d bytes claimed", got)
	}
	if v.RefusedClaims() != 1 {
		t.Fatalf("refused = %d, want 1", v.RefusedClaims())
	}
	second := mustClaim(t, v, claimOf("c", 5))
	first()
	first() // A second release gives nothing back twice.
	if got := v.ClaimedBytes(); got != 5*budgetGB {
		t.Fatalf("claimed %d bytes after a release, want 5 GB", got)
	}
	second()
	if got := v.ClaimedBytes(); got != 0 {
		t.Fatalf("claimed %d bytes with no session", got)
	}
}

func TestAVersionTwoSessionsReadCountsOnce(t *testing.T) {
	v := NewSandboxVolumes(t.TempDir())
	one, two := mustClaim(t, v, claimOf("ro-v1", 10)), mustClaim(t, v, claimOf("ro-v1", 10))
	if got := v.ClaimedBytes(); got != 10*budgetGB {
		t.Fatalf("claimed %d bytes, want 10 GB", got)
	}
	one()
	if got := v.ClaimedBytes(); got != 10*budgetGB {
		t.Fatalf("the first reader's end gave the second's back: %d bytes", got)
	}
	two()
	if got := v.ClaimedBytes(); got != 0 {
		t.Fatalf("claimed %d bytes with no reader", got)
	}
}

func TestVolumeClaimsLeaveTheFreeDiskFloor(t *testing.T) {
	v := NewSandboxVolumes(t.TempDir())
	free := 30 * budgetGB
	jailer := &JailerVMM{}
	jailer.CountVolumeDisk(v.UnwrittenBytes)
	v.budget.free, v.budget.floor = func(string) (int64, error) { return free, nil }, jailer.SandboxMinFreeDiskBytes // 20 GB
	release := mustClaim(t, v, claimOf("a", 6))
	if got, want := jailer.SandboxMinFreeDiskBytes(), int64(api.SandboxNodeMinFreeDiskGBDefault+6)*budgetGB; got != want {
		t.Fatalf("floor with a 6 GB volume promised = %d, want %d", got, want)
	}
	if _, err := v.Claim([]SandboxVolumeClaim{claimOf("b", 5)}); !errors.Is(err, ErrSandboxVolumeDiskFull) {
		t.Fatalf("30 GB free, 20 kept and 6 promised took 5 more: %v", err)
	}
	mustClaim(t, v, claimOf("b", 4))()
	release()
	mustClaim(t, v, claimOf("b", 5))()

	// Without a floor only the budget counts.
	if err := jailer.SetSandboxMinFreeDiskGB(0); err != nil {
		t.Fatal(err)
	}
	free = 0
	mustClaim(t, v, claimOf("b", 5))()
}

func TestWrittenVolumeBlocksAreNotPromisedAgain(t *testing.T) {
	v := NewSandboxVolumes(t.TempDir())
	path, err := v.Path("acct", "a")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, make([]byte, 8<<20), 0o600); err != nil {
		t.Fatal(err)
	}
	written := writtenBytes(path)
	if written < 8<<20 {
		t.Skipf("the test filesystem reports %d bytes of blocks", written)
	}
	defer mustClaim(t, v, claimOf("a", 1))()
	if got := v.UnwrittenBytes(); got != budgetGB-written {
		t.Fatalf("unwritten = %d, want %d", got, budgetGB-written)
	}
}

func TestAdoptedVolumesCountPastTheBudget(t *testing.T) {
	v := NewSandboxVolumes(t.TempDir())
	if err := v.SetNodeBudgetGB(api.LargestSandboxVolumeSessionGB()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(v.Root, "big.ext4")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	size := int64(api.LargestSandboxVolumeSessionGB()+10) * budgetGB
	if err := os.Truncate(path, size); err != nil {
		t.Fatal(err)
	}
	release := v.ClaimRunning([]string{path, filepath.Join(v.Root, "gone.ext4")})
	if got := v.ClaimedBytes(); got != size {
		t.Fatalf("claimed %d bytes, want the running VM's %d", got, size)
	}
	if _, err := v.Claim([]SandboxVolumeClaim{claimOf("b", 1)}); !errors.Is(err, ErrSandboxVolumeDiskFull) {
		t.Fatalf("a claim on a node past its budget: %v", err)
	}
	release()
	mustClaim(t, v, claimOf("b", 1))()
}

func TestConcurrentClaimsNeverPassTheBudget(t *testing.T) {
	v := NewSandboxVolumes(t.TempDir())
	var wg sync.WaitGroup
	var granted atomic.Int64
	for i := range 100 {
		wg.Go(func() {
			if _, err := v.Claim([]SandboxVolumeClaim{claimOf("v"+string(rune('a'+i/26))+string(rune('a'+i%26)), 1)}); err == nil {
				granted.Add(1)
			}
		})
	}
	wg.Wait()
	if granted.Load() != int64(api.SandboxVolumeNodeBudgetGBDefault) {
		t.Fatalf("granted %d GB, want the budget's %d", granted.Load(), api.SandboxVolumeNodeBudgetGBDefault)
	}
}
