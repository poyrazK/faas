// adr: 20261211201414 §8 — agentd puts a browser action's form fields on its
// stream frame; a desktop action's button stays in its desktop fields.
package agentd_test

import (
	"testing"

	scheddpb "github.com/onebox-faas/faas/api/proto/onebox/faas/schedd/v1"
	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

func TestBrowserFormFrame(t *testing.T) {
	yes := true
	click := agentstore.SandboxAction{Kind: "click", Args: agentstore.SandboxActionArgs{Button: "right",
		SandboxBrowserForm: api.SandboxBrowserForm{Selector: "#row", ClickCount: 2}}}
	f := &scheddpb.SandboxRunAction{}
	agentd.BrowserFormFrame(click, f)
	if f.GetSelector() != "#row" || f.GetButton() != "right" || f.GetClickCount() != 2 {
		t.Fatalf("click frame = %+v", f)
	}
	drag := agentstore.SandboxAction{Kind: api.SandboxBrowserActionDrag, Args: agentstore.SandboxActionArgs{Ref: 1,
		SandboxBrowserForm: api.SandboxBrowserForm{ToRef: 7, ToSelector: ""}}}
	f = &scheddpb.SandboxRunAction{}
	agentd.BrowserFormFrame(drag, f)
	if f.GetToRef() != 7 || f.GetSelector() != "" {
		t.Fatalf("drag frame = %+v", f)
	}
	check := agentstore.SandboxAction{Kind: api.SandboxBrowserActionCheck, Args: agentstore.SandboxActionArgs{Ref: 1,
		SandboxBrowserForm: api.SandboxBrowserForm{Checked: &yes}}}
	f = &scheddpb.SandboxRunAction{}
	agentd.BrowserFormFrame(check, f)
	if f.Checked == nil || !*f.Checked {
		t.Fatalf("check frame = %+v", f)
	}
	desktop := agentstore.SandboxAction{Kind: "desktop_click", Args: agentstore.SandboxActionArgs{Button: "right"}}
	f = &scheddpb.SandboxRunAction{}
	agentd.BrowserFormFrame(desktop, f)
	if f.GetButton() != "" {
		t.Fatalf("a desktop click's button reached the browser fields: %+v", f)
	}
}
