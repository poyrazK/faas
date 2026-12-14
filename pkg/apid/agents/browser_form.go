package agents

import (
	"slices"

	"github.com/onebox-faas/faas/pkg/api"
)

// browserFormActions are gregale_browser's form and page actions
// (ADR-20261211201414 §6), taken once their switch is on.
var browserFormActions = map[string]bool{api.SandboxBrowserActionDrag: true, api.SandboxBrowserActionCheck: true}

// browserFormDescription tells the model about them.
const browserFormDescription = " drag (ref or selector, to_ref or to_selector) drags an element onto another; check (ref or " +
	"selector, checked) ticks or unticks a checkbox, radio button or switch, doing nothing when it already is; click takes " +
	"button (left, middle, right) and click_count (2 double-clicks); an element action takes a CSS selector in place of ref " +
	"for an element the snapshot did not number; wait takes wait_for selector (with selector) and network_idle."

// browserWaitFor is wait's conditions: the selector and network_idle waits
// only with the form actions on.
func browserWaitFor(form bool) []string {
	if form {
		return api.SandboxBrowserWaitFor
	}
	return slices.DeleteFunc(slices.Clone(api.SandboxBrowserWaitFor), func(c string) bool {
		return c == api.SandboxBrowserWaitSelector || c == api.SandboxBrowserWaitNetworkIdle
	})
}

// addBrowserFormActions lists the form and page actions and their fields
// on the tool.
func addBrowserFormActions(tool *rapTool) {
	tool.Description += browserFormDescription
	props := tool.InputSchema["properties"].(map[string]any) //nolint:forcetypeassert // browserTool builds it.
	action := props["action"].(map[string]any)               //nolint:forcetypeassert // browserTool builds it.
	kinds := action["enum"].([]string)                       //nolint:forcetypeassert // browserTool builds it.
	// close stays last.
	action["enum"] = append(append(kinds[:len(kinds)-1:len(kinds)-1], api.SandboxBrowserActionDrag, api.SandboxBrowserActionCheck),
		kinds[len(kinds)-1])
	props["selector"] = map[string]any{"type": "string", "maxLength": api.SandboxBrowserSelectorMaxChars,
		"description": "A CSS selector naming the element in place of ref (its first rendered match); or what wait for selector waits for"}
	props["button"] = map[string]any{"type": "string", "enum": api.SandboxBrowserButtons, "description": "click's mouse button; left when omitted"}
	props["click_count"] = map[string]any{"type": "integer", "minimum": 1, "maximum": api.SandboxBrowserClickCountMax,
		"description": "click's count: 2 double-clicks; 1 when omitted"}
	props["to_ref"] = map[string]any{"type": "integer", "minimum": 1, "description": "drag's target element, from the last snapshot"}
	props["to_selector"] = map[string]any{"type": "string", "maxLength": api.SandboxBrowserSelectorMaxChars,
		"description": "drag's target element as a CSS selector, in place of to_ref"}
	props["checked"] = map[string]any{"type": "boolean", "description": "check's state: true ticks, false unticks"}
}
