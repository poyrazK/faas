package api

import "net/http"

// CodeSandboxBrowserSigningUnavailable refuses signed_requests while signing
// is switched off (ADR-20261226130000).
const CodeSandboxBrowserSigningUnavailable = "sandbox_browser_signing_unavailable"

// ErrSandboxBrowserSigningUnavailable is that refusal.
func ErrSandboxBrowserSigningUnavailable() *Problem {
	return NewProblem(http.StatusServiceUnavailable, CodeSandboxBrowserSigningUnavailable, "Signed browser requests are not available",
		"signed_requests is not switched on for this installation yet").WithDocs(SandboxBrowserDocsURL)
}
