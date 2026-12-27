package sandboxes

// Browser session network and console capture (ADR-20261206083500): every
// browser session keeps its last requests and console entries in the guest;
// capture_bodies keeps bodies too, and four read kinds of browser action
// return them.

import (
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// validCaptureBodies records a browser session's capture_bodies (§3). Only a
// browser session on a plan with a body budget takes it.
func validCaptureBodies(plan api.Plan, a *agentstore.SandboxAdmission, captureBodies bool) *api.Problem {
	if !captureBodies {
		return nil
	}
	if !a.Browser || a.DesktopResolution != "" || a.Preset == api.SandboxPresetDesktop {
		return api.ErrValidation("capture_bodies goes with browser: true")
	}
	if budget := api.SandboxBrowserCaptureBodiesMaxBytes[plan.PlanIndex()]; budget < 1 {
		return api.ErrAgentLimit(plan, "SandboxBrowserCaptureBodiesMaxBytes", 0, 1)
	}
	a.CaptureBodies = true
	return nil
}

// validPaymentFrames records a browser session's allow_payment_frames
// (ADR-20261128180713 §4): its agents may type into payment providers'
// frames. Only a browser session takes it.
func validPaymentFrames(a *agentstore.SandboxAdmission, allow bool) *api.Problem {
	if !allow {
		return nil
	}
	if !a.Browser || a.DesktopResolution != "" || a.Preset == api.SandboxPresetDesktop {
		return api.ErrValidation("allow_payment_frames goes with browser: true")
	}
	a.PaymentFrames = true
	return nil
}

// validSignedRequests records a browser session's signed_requests
// (ADR-20261226130000): its requests carry Gregale's signature.
func (h *Handler) validSignedRequests(plan api.Plan, a *agentstore.SandboxAdmission, signed bool) *api.Problem {
	switch {
	case !signed:
		return nil
	case !a.Browser || a.DesktopResolution != "" || a.Preset == api.SandboxPresetDesktop:
		return api.ErrValidation("signed_requests goes with browser: true")
	case !h.BrowserSigning:
		return api.ErrSandboxBrowserSigningUnavailable()
	case !api.SandboxBrowserSignedRequests[plan.PlanIndex()]:
		return api.ErrAgentLimit(plan, "SandboxBrowserSignedRequests", 0, 1)
	}
	a.SignedRequests = true
	return nil
}

// captureActionArgs records a capture read's fields (§4); other kinds take
// none of them.
func captureActionArgs(body api.SandboxActionRequest, args *agentstore.SandboxActionArgs) *api.Problem {
	if !api.IsSandboxBrowserCaptureKind(body.Kind) {
		if body.SandboxBrowserCapture != (api.SandboxBrowserCapture{}) {
			return api.ErrValidation("limit, after, url_contains, errors_only, level, entry and path go with kind network, console, network_body or har")
		}
		return nil
	}
	args.SandboxBrowserCapture = body.SandboxBrowserCapture
	return nil
}
