// adr: 590
package apidserver_test

import (
	"fmt"
	"testing"

	"github.com/onebox-faas/faas/pkg/apid/apidserver"
	"github.com/onebox-faas/faas/pkg/state"
)

// A clone that stops on a binding it cannot capture records why, not the
// generic fence rejection (ADR-590 amendment 2026-12-15).
func TestCloneCoordinatorNamesBindingRefusals(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{
		{&state.ProjectEnvironmentCloneBindingAccessError{EnvironmentKey: "DATA_API_URL", Access: "data_api"}, state.CloneBlockerPostgresAccessUnsupported},
		{fmt.Errorf("capture: %w", state.ErrProjectEnvironmentCloneBindingCapture), "binding_capture_refused"},
		{state.ErrProjectEnvironmentCloneRestoreWindowUnavailable, "binding_capture_refused"},
		{state.ErrConflict, "clone_fence_rejected"},
		{state.ErrProjectEnvironmentCloneBindingCapture, "binding_capture_refused"},
	} {
		if got := apidserver.CloneCoordinatorErrorCode(tc.err); got != tc.want {
			t.Errorf("code(%v) = %q, want %q", tc.err, got, tc.want)
		}
	}
}
