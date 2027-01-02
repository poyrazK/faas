package api

// Live network updates (ADR-20261210094342): PATCH
// /v1/sandboxes/{id}/network replaces a running session's domain policy and,
// whole, its brokered credentials.

// UpdateSandboxNetworkRequest is PATCH /v1/sandboxes/{id}/network. Each
// field left out stays as it is; at least one must be given.
type UpdateSandboxNetworkRequest struct {
	// Network replaces the session's own allow and deny rules; the
	// account's policy is merged in as at create. Mode and egress_proxy
	// cannot change.
	Network *SandboxNetwork `json:"network,omitempty"`
	// Credentials replaces every brokered credential; an empty list
	// removes them all.
	Credentials *[]SandboxCredential `json:"credentials,omitempty"`
	// Packages replaces the session's own package rules; the account's are
	// merged in as at create (ADR-20270101150000). A session with credentials
	// needs them given again with it.
	Packages *SandboxPackages `json:"packages,omitempty"`
}

// When an update takes effect (ADR-20261210094342 §2).
const (
	// SandboxNetworkAppliedLive: the running VM applied it.
	SandboxNetworkAppliedLive = "live"
	// SandboxNetworkAppliedNextStart: no VM runs; the next start or resume
	// boots with it.
	SandboxNetworkAppliedNextStart = "next_start"
)

// SandboxNetworkUpdatePausing is vmmd's answer to a network frame that
// arrived while the session was being captured: the update is not lost,
// it applies at resume, and the session is not ended for it.
const SandboxNetworkUpdatePausing = "session_pausing"

// UpdateSandboxNetworkResponse answers PATCH /v1/sandboxes/{id}/network.
type UpdateSandboxNetworkResponse struct {
	SandboxID string `json:"sandbox_id"`
	// Revision is the session's network revision after the change.
	Revision int64 `json:"revision"`
	// Applied is SandboxNetworkAppliedLive or SandboxNetworkAppliedNextStart.
	Applied string `json:"applied"`
	// Network is the session's effective policy now.
	Network SandboxNetwork `json:"network"`
	// Credentials are the session's credentials now, with their new
	// placeholders when they were replaced; values are never returned.
	Credentials []SandboxCredentialView `json:"credentials"`
	// Packages are the session's package rules now; absent without any.
	Packages *SandboxPackages `json:"packages,omitempty"`
}
