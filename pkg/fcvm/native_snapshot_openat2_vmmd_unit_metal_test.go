//go:build linux && metal

package fcvm

import (
	"testing"

	"github.com/onebox-faas/faas/pkg/vmmdsandbox"
)

// TestNativeSnapshotPublicationUnderVMMDUnit runs this package's openat2
// tests inside a service carrying faas-vmmd.service's sandbox, where vmmd
// runs this code. There RestrictSUIDSGID answers openat2 with ENOSYS and
// ProtectSystem=strict gives a private, mostly read-only mount namespace;
// rc.411's vmmd failed its startup check on the first, which no test run
// outside the unit could see.
func TestNativeSnapshotPublicationUnderVMMDUnit(t *testing.T) {
	names := make([]string, 0, len(openat2Tests))
	for _, test := range openat2Tests {
		names = append(names, test.name)
	}
	vmmdsandbox.RunTests(t, names...)
}
