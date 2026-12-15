package dashboard

// EnvironmentChangePageData is the /dashboard/changes/{id} page
// (ADR-20261205155648). It carries the change's id and the API path that
// reads and decides it; the page loads everything else through the API under
// the signed-in session, so the organization role, MFA and self-approval
// checks decide what the person may see and do.
type EnvironmentChangePageData struct {
	ChangeID string
	// APIPath is the held change's API path, without a trailing slash.
	APIPath string
}
