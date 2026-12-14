package agentd

import (
	"encoding/json"
	"slices"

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

// dialogFrame is an action's answer to a JavaScript dialog on its frame
// (ADR-20261206152828 §3), nil when it carries none.
func dialogFrame(a agentstore.SandboxAction) *scheddpb.SandboxRunDialogAnswer {
	if a.Args.Dialog == nil {
		return nil
	}
	return &scheddpb.SandboxRunDialogAnswer{Accept: a.Args.Dialog.Accept, Text: a.Args.Dialog.Text}
}

// storageStateFrame is a storage state action's workspace file for schedd
// (ADR-20261206194509 §2), nil for other kinds.
func storageStateFrame(a agentstore.SandboxAction) *scheddpb.SandboxRunStorageState {
	if a.Args.StorageState == nil {
		return nil
	}
	return &scheddpb.SandboxRunStorageState{Path: a.Args.StorageState.Path, Remove: a.Args.StorageState.Remove}
}

// pdfFrame is a pdf action's file and print options for schedd as the JSON
// of api.SandboxBrowserPDF (ADR-20261208072512 §2), nil for other kinds and
// for a pdf action with the defaults.
func pdfFrame(a agentstore.SandboxAction) []byte {
	if a.Args.PDF == nil {
		return nil
	}
	b, err := json.Marshal(a.Args.PDF)
	if err != nil {
		return nil
	}
	return b
}

// extractSelector is an extract action's selector for the guest
// (ADR-20261210083758 §2); its integration, model and schema stay with
// agentd and outboundd.
// browserFormFrame puts a browser action's ADR-20261211201414 fields on its
// stream frame: the selector, click's button and count, drag's target and
// check's state. A desktop action's button travels in its desktop fields.
func browserFormFrame(a agentstore.SandboxAction, f *scheddpb.SandboxRunAction) {
	if !slices.Contains(api.SandboxBrowserActionKinds, a.Kind) {
		return
	}
	form := a.Args.SandboxBrowserForm
	f.Selector, f.Button, f.ToSelector, f.Checked = form.Selector, a.Args.Button, form.ToSelector, form.Checked
	f.ClickCount, f.ToRef = int32(form.ClickCount), int32(form.ToRef) //nolint:gosec // G115: validated by apid.
}

func extractSelector(a agentstore.SandboxAction) string {
	if a.Args.Extract == nil {
		return ""
	}
	return a.Args.Extract.Selector
}

// sandboxDialogs is a browser session's dialog policy on its start frame
// (ADR-20261206152828 §2), "" (auto) for any other session.
func sandboxDialogs(claim agentstore.SandboxClaim) string {
	if !claim.Browser {
		return ""
	}
	return claim.Dialogs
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

// sandboxRequestRules is a browser session's effective request rules and
// their revision on its start frame, as a request_rules action's JSON
// (ADR-20261214102716 §3), nil for none or any other session.
func sandboxRequestRules(claim agentstore.SandboxClaim) []byte {
	if !claim.Browser || len(claim.RequestRules) == 0 {
		return nil
	}
	b, err := json.Marshal(api.SandboxBrowserRequestRulesAction{Revision: max(claim.RequestRulesRevision, 1), Rules: claim.RequestRules})
	if err != nil {
		return nil
	}
	return b
}

// requestRulesFrame is a request_rules action's fields as JSON
// (ADR-20261214102716 §3), nil for every other kind.
func requestRulesFrame(a agentstore.SandboxAction) []byte {
	if a.Kind != api.SandboxBrowserActionRequestRules || a.Args.RequestRules == nil {
		return nil
	}
	b, err := json.Marshal(a.Args.RequestRules)
	if err != nil {
		return nil
	}
	return b
}
