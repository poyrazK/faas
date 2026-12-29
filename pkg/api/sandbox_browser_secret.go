package api

import "net/http"

// A browser agent types a credential it only knows by name
// (ADR-20261202083459 amendment 2): the desktop's type_secret
// (ADR-20261124075005 amendment 27 §2) for a browser session.

const (
	// SandboxBrowserActionTypeSecret types one of the session's typed
	// credentials into the element its ref or selector names. Its text is
	// the credential's name, never its value.
	SandboxBrowserActionTypeSecret = "type_secret"
	// CodeSandboxBrowserTypeSecretUnavailable refuses type_secret while
	// FAAS_SANDBOX_BROWSER_TYPE_SECRET is off.
	CodeSandboxBrowserTypeSecretUnavailable = "sandbox_browser_type_secret_unavailable"
)

// ValidateSandboxBrowserTypeSecret says why name is not a typed
// credential's, or "". Store, apid and vmmd apply the same rule.
func ValidateSandboxBrowserTypeSecret(name string) string {
	if !ValidSandboxTypedCredentialName(name) {
		return "type_secret needs name, the name of one of the session's typed credentials"
	}
	return ""
}

// ErrSandboxBrowserTypeSecretUnavailable refuses type_secret while this
// control plane has it switched off.
func ErrSandboxBrowserTypeSecretUnavailable() *Problem {
	return NewProblem(http.StatusServiceUnavailable, CodeSandboxBrowserTypeSecretUnavailable, "Typing a secret is not available",
		"typing a session's credential into a page is not switched on for this installation yet").WithDocs(SandboxBrowserDocsURL)
}
