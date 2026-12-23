package api

import (
	"net/url"
	"strings"
	"time"
)

// FirstGitNextAction is guidance, never a grant. Reuse the receipt's
// operation_id. Only attach activation.review_token as activation_review
// after the owner confirms the exact target. Never copy tokens into labels.
type FirstGitNextAction struct {
	ID               string          `json:"id"`
	Label            string          `json:"label"`
	Actor            string          `json:"actor"`
	Tool             string          `json:"tool,omitempty"`
	Arguments        map[string]bool `json:"arguments,omitempty"`
	RequiresApproval bool            `json:"requires_approval"`
	TrafficEffect    string          `json:"traffic_effect"`
	DeploymentID     string          `json:"deployment_id,omitempty"`
	ExpiresAt        *time.Time      `json:"expires_at,omitempty"`
}

func (v FirstGitPreview) NextAction(id string) (FirstGitNextAction, bool) {
	for _, a := range v.NextActions {
		if a.ID == id {
			return a, true
		}
	}
	return FirstGitNextAction{}, false
}

// HasExactStageProof binds the private zero-traffic build to both release IDs.
func (v FirstGitPreview) HasExactStageProof(previewID string) bool {
	p := v.Production
	return p != nil && v.Activation == nil && v.Visibility == AppVisibilityInternal &&
		p.Scope == DefaultEnvScope && p.TrafficPercent == 0 && p.PreviewDeploymentID == previewID &&
		previewID != "" && v.DeploymentID != previewID && v.App != "" && v.CommitSHA != "" &&
		v.Verified && v.Status == "verified" && v.Proof != nil && v.Proof.Verified &&
		v.CheckPath != "" && v.Proof.CheckedPath == v.CheckPath && v.Proof.Matches(v.App, v.CommitSHA, v.DeploymentID)
}

// ActivationTarget checks the URL before presenting a release to the owner.
func (v FirstGitPreview) ActivationTarget() bool {
	a := v.Activation
	if a == nil || v.Production != nil || a.Visibility != AppVisibilityPublic || a.TrafficPercent != 100 ||
		v.App == "" || v.CheckPath == "" || !ValidDeploymentResponseCheckID(v.DeploymentID) {
		return false
	}
	u, err := url.Parse(a.ProductionURL)
	return err == nil && u.Scheme == "https" && u.User == nil && strings.HasPrefix(u.Hostname(), v.App+".") &&
		u.Port() == "" && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" && u.EscapedPath() == v.CheckPath
}

func (v FirstGitPreview) HasExactActivationProof() bool {
	if !v.ActivationTarget() || !v.Verified || v.Status != "verified" || v.Visibility != AppVisibilityPublic {
		return false
	}
	a := v.Activation
	proof := a.Proof
	return proof != nil && proof.Status == PromotionServingVerified && proof.URL == a.ProductionURL &&
		proof.ExpectedDeploymentID == v.DeploymentID && proof.VerifiesExpectedDeployment() && !proof.CheckedAt.IsZero()
}
