//go:build linux && metal

package openat2

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/vmmdsandbox"
)

// TestWalkUnderVMMDUnit runs the walk's tests inside a service carrying
// faas-vmmd.service's sandbox. RestrictSUIDSGID's filter answers openat2
// with ENOSYS there, so the walk is the path those tests check, as it is
// for vmmd in production.
func TestWalkUnderVMMDUnit(t *testing.T) {
	out := vmmdsandbox.RunTests(t, "TestOpenersAgree", "TestWalkClosesEveryDescriptor", "TestWalkRefusesWhatItDoesNotImplement")
	if !strings.Contains(out, "openat2 is unavailable on this host") {
		// The tests still passed; they compared the walk with the kernel.
		t.Log("openat2 passed through the vmmd unit's filter on this host: the walk is not vmmd's path here")
	}
}
