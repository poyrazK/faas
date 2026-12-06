package agentd

import (
	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"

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
