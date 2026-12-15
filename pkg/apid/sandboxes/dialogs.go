package sandboxes

// Browser session JavaScript dialogs (ADR-20261206152828): the session
// answers its pages' dialogs by its policy, and an action may answer one.

import (
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// validDialogs records a browser session's dialog policy (§2). Only a
// browser session (not a desktop one) takes it; "" is auto.
func validDialogs(a *agentstore.SandboxAdmission, dialogs string) *api.Problem {
	if dialogs == "" {
		return nil
	}
	if !api.ValidSandboxBrowserDialogs(dialogs) {
		return api.ErrValidation("dialogs must be one of " + strings.Join(api.SandboxBrowserDialogPolicies, ", ") + ", or unset for auto")
	}
	if !a.Browser || a.DesktopResolution != "" || a.Preset == api.SandboxPresetDesktop {
		return api.ErrValidation("dialogs goes with browser: true")
	}
	a.Dialogs = dialogs
	return nil
}
