package githubd

import (
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

// PreviewProductionRepairSummary links the verdict to both signed-in releases.
// The original request path and evidence stay on those pages.
func PreviewProductionRepairSummary(host string, prNumber int, proof state.PromotionRepairPreviewProof) string {
	failure := api.ProductionRolloutAttemptPath(proof.App, proof.AttemptID)
	fix := api.PreviewDeploymentReviewURL(host, proof.Response.RootSlug, proof.Response.DeploymentID)
	if failure == "" || fix == "" {
		return ""
	}
	verdict := "passed"
	if !proof.Response.Verified {
		verdict = "failed"
	}
	return fmt.Sprintf("\n\nPR #%d repair verification %s (HTTP %d). [Original rollout](https://%s%s) · [Exact fix deployment](%s).",
		prNumber, verdict, proof.Response.HTTPStatus, host, failure, fix)
}
