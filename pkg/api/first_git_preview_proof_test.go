package api_test

import (
	"strings"
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// A fresh probe may answer with a different 2xx than the saved proof.
func TestHasExactPreviewProofAcceptsAnySuccessfulFreshProbe(t *testing.T) {
	sha := strings.Repeat("c", 40)
	const dep = "4a4800c9-42e8-4050-a58a-98f5bf49ebaa"
	receipt := func(saved, fresh int) api.FirstGitPreview {
		return api.FirstGitPreview{
			PreviewApp: "preview", CommitSHA: sha, DeploymentID: dep, CheckPath: "/ready",
			Visibility: api.AppVisibilityInternal, Status: "verified", Verified: true,
			Proof:        &api.PreviewVerificationResponse{Verified: true, RootSlug: "preview", CommitSHA: sha, DeploymentID: dep, CheckedPath: "/ready", CheckedAt: time.Now(), HTTPStatus: saved},
			Verification: &api.DeploymentResponseCheckResult{DeploymentID: dep, HTTPStatus: fresh},
		}
	}
	if !receipt(200, 204).HasExactPreviewProof() {
		t.Fatal("a 204 fresh probe over a saved 200 proof was rejected")
	}
	if receipt(200, 500).HasExactPreviewProof() {
		t.Fatal("a failed fresh probe was accepted")
	}
	if receipt(500, 200).HasExactPreviewProof() {
		t.Fatal("a saved non-2xx proof was accepted")
	}
}
