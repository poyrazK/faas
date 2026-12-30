// adr: 20261230101742

package api_test

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

// A session the plan allows but no node's default budget fits would wait for
// ever.
func TestDefaultVolumeBudgetFitsTheLargestSession(t *testing.T) {
	if !api.ValidSandboxVolumeNodeBudgetGB(api.SandboxVolumeNodeBudgetGBDefault) {
		t.Fatalf("the default budget, %d GB, does not fit a session with %d GB of volumes",
			api.SandboxVolumeNodeBudgetGBDefault, api.LargestSandboxVolumeSessionGB())
	}
	for i := range api.SandboxVolumeAttachMax {
		if api.SandboxVolumeAttachMax[i] > api.SandboxNamedVolumesMax[i] {
			t.Errorf("plan %d attaches %d volumes and holds %d", i, api.SandboxVolumeAttachMax[i], api.SandboxNamedVolumesMax[i])
		}
	}
}
