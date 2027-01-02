package fcvm

import (
	"strings"
	"testing"
)

// The guest kernel stops its tick when idle (TestGuestKernelIdlesWithoutTick
// in pkg/daemonunitspec checks its config). No boot argument may undo that.
func TestGuestBootArgsKeepTicklessIdle(t *testing.T) {
	for name, args := range map[string]string{
		"cold boot": withGuestTimer(coldBootArgs),
		"execution": withGuestTimer(executionBootArgs),
	} {
		for _, arg := range strings.Fields(args) {
			switch arg {
			case "nohz=off", "nohz=0", "highres=off", "highres=0", "idle=poll", "nolapic_timer":
				t.Errorf("the %s arguments contain %q, which keeps idle vCPUs running", name, arg)
			}
		}
	}
}
