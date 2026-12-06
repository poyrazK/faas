package agentd

import (
	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// sandboxDeviceToProto is a browser session's device on its start, nil for
// any other session or none set (ADR-20261205144118 §3).
func sandboxDeviceToProto(claim agentstore.SandboxClaim) *scheddpb.SandboxDevice {
	d := claim.Device
	if !claim.Browser || (d.Viewport == nil && d.UserAgent == "") {
		return nil
	}
	out := &scheddpb.SandboxDevice{UserAgent: d.UserAgent}
	if v := d.Viewport; v != nil {
		out.HasViewport, out.Width, out.Height, out.Scale, out.Mobile = true, int32(v.Width), int32(v.Height), v.Scale, v.Mobile //nolint:gosec // G115: at most 3840.
	}
	return out
}

// captureFrame is a capture read's fields on its action frame
// (ADR-20261206083500 §4), nil for every other kind.
func captureFrame(a agentstore.SandboxAction) *scheddpb.SandboxRunCaptureRead {
	if !api.IsSandboxBrowserCaptureKind(a.Kind) {
		return nil
	}
	c := a.Args.SandboxBrowserCapture
	return &scheddpb.SandboxRunCaptureRead{Limit: int32(c.Limit), After: c.After, UrlContains: c.URLContains, //nolint:gosec // G115: at most SandboxBrowserCaptureReadMax.
		ErrorsOnly: c.ErrorsOnly, Level: c.Level, Entry: c.Entry, Path: c.Path}
}
