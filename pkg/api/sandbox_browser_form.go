package api

import (
	"net/http"
	"slices"
	"strconv"
	"unicode/utf8"
)

// Browser form and page actions (ADR-20261211201414).
const (
	// SandboxBrowserActionDrag drags an element onto another (§3).
	SandboxBrowserActionDrag = "drag"
	// SandboxBrowserActionCheck ticks or unticks a checkbox, radio button or
	// switch (§4).
	SandboxBrowserActionCheck = "check"
	// SandboxBrowserWaitSelector waits until an element matching the
	// action's selector is rendered (§5).
	SandboxBrowserWaitSelector = "selector"
	// SandboxBrowserWaitNetworkIdle waits until the tab has had no request
	// in flight for SandboxBrowserNetworkIdleMS (§5).
	SandboxBrowserWaitNetworkIdle = "network_idle"

	// CodeSandboxBrowserFormActionsUnavailable refuses a form or page
	// action while FAAS_SANDBOX_BROWSER_FORM_ACTIONS is off (§8).
	CodeSandboxBrowserFormActionsUnavailable = "sandbox_browser_form_actions_unavailable"
)

// SandboxBrowserButtons are the mouse buttons a click presses (§2).
var SandboxBrowserButtons = []string{"left", "middle", "right"}

// sandboxBrowserTargetKinds are the kinds that act on one element, named by
// ref or selector (§1).
var sandboxBrowserTargetKinds = []string{"click", "hover", "type", "select", "upload",
	SandboxBrowserActionDrag, SandboxBrowserActionCheck, SandboxBrowserActionTypeSecret}

// SandboxBrowserForm holds the fields ADR-20261211201414 adds to a browser
// action: Selector names the element instead of a snapshot ref (§1), or
// what a selector wait waits for (§5); ClickCount is a click's count (§2);
// ToRef or ToSelector is a drag's target (§3); Checked is the state a check
// sets (§4). A click's button is the action's Button.
type SandboxBrowserForm struct {
	Selector   string `json:"selector,omitempty"`
	ClickCount int    `json:"click_count,omitempty"`
	ToRef      int    `json:"to_ref,omitempty"`
	ToSelector string `json:"to_selector,omitempty"`
	Checked    *bool  `json:"checked,omitempty"`
}

// IsSandboxBrowserTargetKind reports whether kind acts on one element,
// named by ref or selector.
func IsSandboxBrowserTargetKind(kind string) bool {
	return slices.Contains(sandboxBrowserTargetKinds, kind)
}

// UsesSandboxBrowserFormActions reports whether an action uses any part of
// ADR-20261211201414, which apid admits only behind its switch (§8).
func UsesSandboxBrowserFormActions(kind, button, waitFor string, f SandboxBrowserForm) bool {
	return kind == SandboxBrowserActionDrag || kind == SandboxBrowserActionCheck || button != "" ||
		f != (SandboxBrowserForm{}) || (kind == "wait" && (waitFor == SandboxBrowserWaitSelector || waitFor == SandboxBrowserWaitNetworkIdle))
}

// ValidateSandboxBrowserSelector says why sel is not a CSS selector a
// browser action takes as field, or "": 1 to SandboxBrowserSelectorMaxChars
// printable characters. The page decides whether it parses.
func ValidateSandboxBrowserSelector(field, sel string) string {
	if sel == "" || utf8.RuneCountInString(sel) > SandboxBrowserSelectorMaxChars || !printableLine(sel) {
		return field + " is a CSS selector of 1 to " + strconv.Itoa(SandboxBrowserSelectorMaxChars) + " printable characters"
	}
	return ""
}

// ValidateSandboxBrowserForm checks the ADR-20261211201414 fields of a
// browser action of kind with ref, button and waitFor: which kinds take
// them, a target that is a ref or a selector and never both, a click's
// button and count, a drag's target and a check's state. It returns why the
// action is refused, or "". apid, the store and vmmd all apply it.
func ValidateSandboxBrowserForm(kind string, ref int, button, waitFor string, f SandboxBrowserForm) string {
	if problem := validateSandboxBrowserFormFields(kind, button, waitFor, f); problem != "" {
		return problem
	}
	if ref < 0 || ref > 10_000 {
		return "ref is out of range"
	}
	switch {
	case IsSandboxBrowserTargetKind(kind):
		if ref != 0 && f.Selector != "" {
			return kind + " takes a ref or a selector, not both"
		}
		if ref == 0 && f.Selector == "" {
			return kind + " needs the ref of an element from the last snapshot, or a CSS selector"
		}
	case kind == "wait" && waitFor == SandboxBrowserWaitSelector:
		if f.Selector == "" {
			return "wait for selector needs the CSS selector to wait for"
		}
	}
	if f.Selector != "" {
		if problem := ValidateSandboxBrowserSelector("selector", f.Selector); problem != "" {
			return problem
		}
	}
	switch kind {
	case "click":
		if button != "" && !slices.Contains(SandboxBrowserButtons, button) {
			return "button must be left, middle or right"
		}
		if f.ClickCount < 0 || f.ClickCount > SandboxBrowserClickCountMax {
			return "click_count must be 1-" + strconv.Itoa(SandboxBrowserClickCountMax)
		}
	case SandboxBrowserActionDrag:
		switch {
		case f.ToRef != 0 && f.ToSelector != "":
			return "drag takes to_ref or to_selector, not both"
		case f.ToRef == 0 && f.ToSelector == "":
			return "drag needs its target: to_ref from the last snapshot, or to_selector"
		case f.ToRef < 0 || f.ToRef > 10_000:
			return "to_ref is out of range"
		case f.ToSelector != "":
			return ValidateSandboxBrowserSelector("to_selector", f.ToSelector)
		}
	case SandboxBrowserActionCheck:
		if f.Checked == nil {
			return "check needs checked: true to tick the element, false to untick it"
		}
	}
	return ""
}

// validateSandboxBrowserFormFields refuses a field on a kind that does not
// take it.
func validateSandboxBrowserFormFields(kind, button, waitFor string, f SandboxBrowserForm) string {
	switch {
	case f.Selector != "" && !IsSandboxBrowserTargetKind(kind) && (kind != "wait" || waitFor != SandboxBrowserWaitSelector):
		return "selector goes with click, hover, type, select, upload, drag, check, type_secret or a wait for selector"
	case (button != "" || f.ClickCount != 0) && kind != "click":
		return "button and click_count go with click"
	case (f.ToRef != 0 || f.ToSelector != "") && kind != SandboxBrowserActionDrag:
		return "to_ref and to_selector go with drag"
	case f.Checked != nil && kind != SandboxBrowserActionCheck:
		return "checked goes with check"
	}
	return ""
}

// ErrSandboxBrowserFormActionsUnavailable refuses a form or page action
// while FAAS_SANDBOX_BROWSER_FORM_ACTIONS is off (§8): an older vmmd would
// ignore a selector, button or click count rather than refuse it.
func ErrSandboxBrowserFormActionsUnavailable() *Problem {
	return NewProblem(http.StatusServiceUnavailable, CodeSandboxBrowserFormActionsUnavailable,
		"Browser form actions are not available",
		"drag, check, CSS selectors, click buttons and counts, and waits for a selector or network idle are not switched on for "+
			"this installation yet").WithDocs(SandboxBrowserDocsURL)
}
