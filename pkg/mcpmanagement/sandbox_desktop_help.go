package mcpmanagement

// A desktop agent asks a person for help, or types a secret it never sees
// (ADR-20261124075005 amendment 27). Both go through the session's actions
// API, not exec: apid records the help request so the account holder is
// told, and vmmd opens the typed credential, so neither the reason's
// notification nor the secret passes through this server.

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
)

// desktopHeld is gregale-desktop's exit while a person has control after a
// help request; desktopHeldMessage says so when it printed nothing.
const (
	desktopHeld        = 75
	desktopHeldMessage = "a person is using this desktop after your help request; take a screenshot later and go on once they hand back"
)

// desktopActHelpNote is the act tool's word on request_help and
// type_secret.
const desktopActHelpNote = " When a page needs a person (a sign-in you have no credential for, a code sent to their phone, a CAPTCHA, a confirmation only they may give), request_help with a reason tells the account holder and returns at once; the desktop's input is theirs while they are connected, so check back with a screenshot later. type_secret types a typed credential the session was created with, by name, into the focused text or password field of a Chromium page on one of its sites; you never see the value."

// actSandboxDesktopBrokered runs request_help or type_secret as a
// session action and answers its result.
func (m *management) actSandboxDesktopBrokered(ctx context.Context, a actSandboxDesktopArgs) (any, error) {
	req := api.SandboxActionRequest{Kind: api.SandboxDesktopActionRequestHelp, Reason: a.Reason}
	switch {
	case a.Action == "request_help" && a.Name != "":
		return nil, invalid("invalid_argument", "name goes with type_secret")
	case a.Action == "request_help" && a.Reason == "":
		return nil, invalid("invalid_argument", "request_help needs a reason: "+strings.Join(api.SandboxDesktopHelpReasons, ", "))
	case a.Action == "type_secret" && a.Reason != "":
		return nil, invalid("invalid_argument", "reason goes with request_help")
	case a.Action == "type_secret" && a.Name == "":
		return nil, invalid("invalid_argument", "type_secret needs the typed credential's name")
	case a.Action == "type_secret":
		req = api.SandboxActionRequest{Kind: api.SandboxDesktopActionTypeSecret, Name: a.Name}
	}
	if a.Text != "" || len(a.Keys) > 0 || a.X != nil || a.Y != nil {
		return nil, invalid("invalid_argument", a.Action+" takes only "+map[string]string{"request_help": "reason", "type_secret": "name"}[a.Action])
	}
	accepted, err := m.client.CreateSandboxAction(ctx, a.SandboxID, req)
	if err != nil {
		return nil, err
	}
	res, err := m.waitBrowserAction(ctx, a.SandboxID, accepted.Seq)
	if err != nil {
		return nil, err
	}
	if err := desktopBrokeredEndStatus(res); err != nil {
		return nil, err
	}
	out := map[string]any{}
	if err := json.Unmarshal([]byte(strings.TrimSpace(res.Output)), &out); err != nil {
		out = map[string]any{}
	}
	out["sandbox_id"], out["action"], out["done"] = a.SandboxID, a.Action, true
	if a.Action == "request_help" {
		out["notice"] = "The account holder was asked (at most once every 15 minutes per reason). Their input holds yours while they are connected to the desktop's live view; take a screenshot later to see whether they are done."
	}
	return out, nil
}

// desktopBrokeredEndStatus is the error for a help or type-secret action
// that did not end well.
func desktopBrokeredEndStatus(res api.SandboxActionResult) error {
	output := strings.TrimSpace(res.Output)
	switch {
	case res.ExitCode == nil:
		return invalid("desktop_failed", nonEmpty(output, "the desktop action did not run"))
	case *res.ExitCode == desktopHeld:
		return invalid("sandbox_desktop_human_control", nonEmpty(output, desktopHeldMessage))
	case *res.ExitCode != 0:
		return invalid("desktop_failed", nonEmpty(output, "the desktop action failed"))
	}
	return nil
}
