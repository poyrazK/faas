package sandboxes

// Browser session viewport and device emulation (ADR-20261205144118): a
// browser session names a preset or an explicit viewport, and a user agent;
// the resolved device is stored with the session and travels in its start
// command.

import (
	"fmt"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// sessionDeviceInput is what a create or a gregale_browser open names.
type sessionDeviceInput struct {
	Device    string
	Viewport  *api.SandboxViewport
	UserAgent string
}

// validDevice checks a browser session's device and resolves a preset into
// the admission's stored device.
func validDevice(a *agentstore.SandboxAdmission, in sessionDeviceInput) *api.Problem {
	if in.Device == "" && in.Viewport == nil && in.UserAgent == "" {
		return nil
	}
	desktop := a.DesktopResolution != "" || a.Preset == api.SandboxPresetDesktop
	switch {
	case !a.Browser || desktop:
		return api.ErrValidation("device, viewport and user_agent go with browser: true; a desktop's screen is its resolution")
	case in.Device != "" && in.Viewport != nil:
		return api.ErrValidation("name device or viewport, not both")
	case in.UserAgent != "" && !api.ValidSandboxUserAgent(in.UserAgent):
		return api.ErrValidation(fmt.Sprintf("user_agent must be 1 to %d printable ASCII characters", api.SandboxUserAgentMaxLen))
	}
	out := agentstore.SessionDevice{UserAgent: in.UserAgent}
	if in.Device != "" {
		p, ok := api.LookupSandboxDevice(in.Device)
		if !ok {
			return api.ErrValidation(fmt.Sprintf("device %q is not one of %s", in.Device, strings.Join(api.SandboxDeviceNames(), ", ")))
		}
		v := p.Viewport
		out.Device, out.Viewport = p.Name, &v
		if out.UserAgent == "" {
			out.UserAgent = p.UserAgent
		}
	}
	if in.Viewport != nil {
		if msg := api.ValidSandboxViewport(*in.Viewport); msg != "" {
			return api.ErrValidation(msg)
		}
		v := *in.Viewport
		if v.Scale == 0 {
			v.Scale = 1
		}
		out.Viewport = &v
	}
	a.Device = out
	return nil
}

// deviceView is a session's stored device as the API shows it.
func deviceView(d agentstore.SessionDevice) (device string, viewport *api.SandboxViewport, userAgent string) {
	if d.Viewport != nil {
		v := *d.Viewport
		viewport = &v
	}
	return d.Device, viewport, d.UserAgent
}
