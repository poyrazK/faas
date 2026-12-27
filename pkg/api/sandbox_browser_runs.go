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

// SandboxBrowserRunRequest is POST /v1/browser-runs (§6): a run and the
// browser session Gregale opens for it and closes when it ends. The session
// fields are CreateSandboxRequest's.
type SandboxBrowserRunRequest struct {
	SandboxDesktopRunRequest
	// StartURL is the page the run starts at.
	StartURL           string                      `json:"start_url"`
	BrowserProfile     *SandboxBrowserProfileRef   `json:"browser_profile,omitempty"`
	Network            *SandboxNetwork             `json:"network,omitempty"`
	Device             string                      `json:"device,omitempty"`
	Locale             string                      `json:"locale,omitempty"`
	Timezone           string                      `json:"timezone,omitempty"`
	RequestRules       []SandboxBrowserRequestRule `json:"request_rules,omitempty"`
	BlockResourceTypes []string                    `json:"block_resource_types,omitempty"`
	Record             bool                        `json:"record,omitempty"`
	SignedRequests     bool                        `json:"signed_requests,omitempty"`
	LifetimeS          int                         `json:"lifetime_s,omitempty"`
	Labels             map[string]string           `json:"labels,omitempty"`
	// Credentials are typed ones only (use type): the run signs in with
	// them by name and never reads their values (§3).
	Credentials []SandboxCredential `json:"credentials,omitempty"`
}

// ValidateSandboxBrowserRunSession says why r's own fields do not open a
// session a run can work, or "". It fills the network mode.
func ValidateSandboxBrowserRunSession(r *SandboxBrowserRunRequest) string {
	if !ValidSandboxBrowseURL(r.StartURL) {
		return "start_url must be an http or https URL of a public site on port 80 or 443"
	}
	if r.Network == nil {
		r.Network = &SandboxNetwork{}
	}
	if r.Network.Mode == "" {
		r.Network.Mode = SandboxNetworkWeb
	}
	if r.Network.Mode != SandboxNetworkWeb {
		return "network.mode must be web: a browser run works a public site"
	}
	for _, c := range r.Credentials {
		if !c.Typed() {
			return "a browser run's credentials are typed ones: set use to " + SandboxCredentialUseType
		}
	}
	return ""
}

// ErrSandboxBrowserRunUnavailable refuses runs on browser sessions while
// they are switched off on this installation (§9).
func ErrSandboxBrowserRunUnavailable() *Problem {
	return NewProblem(http.StatusServiceUnavailable, CodeSandboxDesktopRunUnavailable, "Browser runs are not available",
		"hosted runs on browser sessions are not switched on for this installation yet").WithDocs(SandboxBrowserDocsURL)
}
