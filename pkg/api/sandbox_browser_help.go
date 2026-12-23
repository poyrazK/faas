package api

import (
	"net/http"
	"slices"
	"strings"
)

// A browser agent asks a person for help (ADR-20261202083459 amendment 1):
// the desktop's request_help (ADR-20261124075005 amendment 27 §1) for a
// browser session, whose live view already hands control over and back.

const (
	// SandboxBrowserActionRequestHelp asks the account holder to help in the
	// live view and answers the page's snapshot. Its text is one of
	// SandboxBrowserHelpReasons.
	SandboxBrowserActionRequestHelp = "request_help"
	// SandboxHelpReasonPayment is a browser's own reason: agents do not type
	// into payment frames or a hosted checkout's card fields
	// (ADR-20261128180713 §4).
	SandboxHelpReasonPayment = "payment"
	// CodeSandboxBrowserHelpUnavailable refuses request_help while
	// FAAS_SANDBOX_BROWSER_HELP or the live view is off.
	CodeSandboxBrowserHelpUnavailable = "sandbox_browser_help_unavailable"
)

// SandboxBrowserHelpReasons are why a browser agent asks a person for help:
// a desktop's reasons, and payment. A reason is one of these words, never
// the model's own text: it reaches a person's email and channels.
var SandboxBrowserHelpReasons = append([]string{SandboxHelpReasonPayment}, SandboxDesktopHelpReasons...)

// ValidateSandboxBrowserHelp says why reason is not one request_help takes,
// or "". Store, apid and vmmd apply the same rule.
func ValidateSandboxBrowserHelp(reason string) string {
	if !slices.Contains(SandboxBrowserHelpReasons, reason) {
		return "request_help needs reason, one of " + strings.Join(SandboxBrowserHelpReasons, ", ")
	}
	return ""
}

// ErrSandboxBrowserHelpUnavailable refuses request_help while this control
// plane has it, or the live view a person helps in, switched off.
func ErrSandboxBrowserHelpUnavailable() *Problem {
	return NewProblem(http.StatusServiceUnavailable, CodeSandboxBrowserHelpUnavailable, "Asking for help is not available",
		"asking a person to help in the live view is not switched on for this installation yet").WithDocs(SandboxBrowserDocsURL)
}
