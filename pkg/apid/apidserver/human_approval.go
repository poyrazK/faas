package apidserver

import (
	"context"
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/claim"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/state"
)

// humanApprovalKeyLabels name the keys an interactive sign-in mints for a
// person at a terminal or browser: the dashboard sign-in key and the CLI
// login key. The MCP login key is left out on purpose: an agent holds it.
var humanApprovalKeyLabels = map[string]bool{signInKeyLabel: true, cliLoginKeyLabel: true}

// humanApprovalProblem refuses a protected-environment approval from an
// automation credential (bug hunt H70). The approval route needed only MFA
// and the deploy-write scope, which a CI key, an OIDC deploy bearer or an
// agent's MCP key all carry, so the credential that deploys could approve
// its own release to a protected environment. A browser session or an
// interactive sign-in key (a person who logged in with MFA) still approves;
// anything else is told to ask a person, who can use `gregale login` or the
// browser review (ADR-1242).
func humanApprovalProblem(r *http.Request) *api.Problem {
	p, ok := principalFrom(r)
	if !ok || p.Key == nil || humanApprovalKeyLabels[p.Key.Label] {
		return nil
	}
	return api.NewProblem(http.StatusForbidden, api.CodeForbidden,
		"A person must approve this environment",
		"protected environments are approved by a person signed in with MFA (the dashboard or `gregale login`), not by an API key, deploy token or agent key; ask an approver, or request a browser review")
}

// approvalPrincipal names the credential that gives an approval, for the
// approval row and its audit trail (bug hunt H70): "key:<id>" for an
// interactive sign-in key, "session:<id>" for a browser session, "" when the
// request carries neither (internal callers and tests).
func approvalPrincipal(ctx context.Context) string {
	if _, key, ok := middleware.AccountFromCtx(ctx); ok && key != nil && key.ID != "" {
		return "key:" + key.ID
	}
	if sess, ok := middleware.SessionFromCtx(ctx); ok && sess.ID != "" {
		return "session:" + sess.ID
	}
	return ""
}

// reservedKeyLabelProblem refuses a customer-chosen key label that names an
// interactive sign-in key. Those labels mark the keys a person's login
// minted, which protected-environment approvals and the sign-in revocation
// paths trust, so a CI key must not be able to take one.
func reservedKeyLabelProblem(label string) *api.Problem {
	switch strings.TrimSpace(label) {
	case signInKeyLabel, cliLoginKeyLabel, api.MCPLoginKeyLabel:
		return api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Reserved key label",
			"the labels "+signInKeyLabel+", "+cliLoginKeyLabel+" and "+api.MCPLoginKeyLabel+" are reserved for keys an interactive sign-in creates; choose another label")
	case claim.KeyLabel:
		// The claim revokes keys with this label and refuses them on a
		// claimed account (ADR-20261124080000), so no customer key may take it.
		return api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Reserved key label",
			"the label "+claim.KeyLabel+" is reserved for the key an anonymous deploy creates; choose another label")
	}
	return nil
}

// refuseSignInKeyRotation answers 403 when a request rotates an interactive
// sign-in key (signup, cli-login, mcp-login) through any other key.
// Rotation keeps the label, and a signup or cli-login key acts as its holder
// in company organizations (ADR-20261129100000 amendment 1), so a confined
// key (an agent's mcp-login key, a personal CI key) must not mint one. The
// key itself and a browser session may still rotate it.
func refuseSignInKeyRotation(w http.ResponseWriter, r *http.Request, target state.APIKey) bool {
	if !interactiveSignInKeyLabels[target.Label] {
		return false
	}
	if _, caller, _ := middleware.AccountFromContext(r); caller == nil || caller.ID == target.ID {
		return false
	}
	api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden, "Sign-in key rotation refused",
		"a sign-in key can be rotated only by itself or from the dashboard; sign in again to get a new one"))
	return true
}
