package api

import (
	"net/http"
	"slices"
	"strings"
)

// Hosted runs on a browser session (ADR-20261223230500): a desktop run's
// routes and states, with the page view and the rule for steps that are hard
// to undo.

const (
	// SandboxBrowserRunViewText gives the model pages as text with refs;
	// SandboxBrowserRunViewScreenshots gives it the computer tools (§2).
	SandboxBrowserRunViewText        = "text"
	SandboxBrowserRunViewScreenshots = "screenshots"
	// SandboxBrowserRunConfirmAsk has the model ask a person before a step
	// that is hard to undo; SandboxBrowserRunConfirmNever lets it go ahead
	// when the goal calls for it (§3).
	SandboxBrowserRunConfirmAsk   = "ask"
	SandboxBrowserRunConfirmNever = "never"

	// SandboxBrowserActionHelpStatus starts (text SandboxBrowserHelpArm) or
	// reads a browser run's wait for a person (§4). Only agentd sends it.
	SandboxBrowserActionHelpStatus = "browser_help_status"
	SandboxBrowserHelpArm          = "arm"
)

var (
	SandboxBrowserRunViews    = []string{SandboxBrowserRunViewText, SandboxBrowserRunViewScreenshots}
	SandboxBrowserRunConfirms = []string{SandboxBrowserRunConfirmAsk, SandboxBrowserRunConfirmNever}
)

// ValidateSandboxBrowserHelpStatus says why text is not one
// browser_help_status takes, or "".
func ValidateSandboxBrowserHelpStatus(text string) string {
	if text != "" && text != SandboxBrowserHelpArm {
		return SandboxBrowserActionHelpStatus + " takes no text but " + SandboxBrowserHelpArm
	}
	return ""
}

// ValidateSandboxBrowserRunRequest says why r is not a run a browser session
// takes, or "". It fills the defaults.
func ValidateSandboxBrowserRunRequest(r *SandboxDesktopRunRequest) string {
	if problem := ValidateSandboxDesktopRunRequest(r); problem != "" {
		return problem
	}
	if r.View == "" {
		r.View = SandboxBrowserRunViewText
	}
	if r.Confirm == "" {
		r.Confirm = SandboxBrowserRunConfirmAsk
	}
	switch {
	case !slices.Contains(SandboxBrowserRunViews, r.View):
		return "view must be one of " + strings.Join(SandboxBrowserRunViews, ", ")
	case !slices.Contains(SandboxBrowserRunConfirms, r.Confirm):
		return "confirm must be one of " + strings.Join(SandboxBrowserRunConfirms, ", ")
	}
	return ""
}

// ErrSandboxBrowserRunUnavailable refuses runs on browser sessions while
// they are switched off on this installation (§9).
func ErrSandboxBrowserRunUnavailable() *Problem {
	return NewProblem(http.StatusServiceUnavailable, CodeSandboxDesktopRunUnavailable, "Browser runs are not available",
		"hosted runs on browser sessions are not switched on for this installation yet").WithDocs(SandboxBrowserDocsURL)
}
