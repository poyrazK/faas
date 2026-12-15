// adr: 20261206152828 §2 — a session's dialog policy is in the browser's
// start command environment; auto, and anything that is not a policy, adds
// nothing.
package fcvm

import (
	"strings"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
)

func TestBrowserStartCommandCarriesDialogs(t *testing.T) {
	req := sandboxBrowserCommands(SandboxWakeRequest{Plan: api.PlanPro, Browser: true, Dialogs: "leave"})
	if !strings.HasPrefix(req.StartCmd, "GREGALE_BROWSER_DIALOGS=leave GREGALE_BROWSER_DOWNLOAD_MAX_MB=") {
		t.Errorf("start command %q does not carry the dialog policy", req.StartCmd)
	}
	for _, p := range []string{"", "auto", "leave; reboot"} {
		if req := sandboxBrowserCommands(SandboxWakeRequest{Plan: api.PlanPro, Browser: true, Dialogs: p}); strings.Contains(req.StartCmd, "DIALOGS") {
			t.Errorf("policy %q reaches the start command: %q", p, req.StartCmd)
		}
	}
}
