package apidserver

import (
	"net/http"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/ociref"
)

// validateJobImageDigest refuses an image reference whose @digest is not a
// sha256 digest. Prod hunt r87: `busybox@sha256:0000` was accepted, could
// never be pulled, and left its run queued so the job could not be deleted.
func validateJobImageDigest(ref string) *api.Problem {
	i := strings.LastIndex(ref, "@")
	if i < 0 {
		return nil
	}
	if err := ociref.ValidateDigest(ref[i+1:]); err != nil {
		return api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid image_ref",
			"the digest after @ must be sha256: followed by 64 lowercase hex characters (got "+ref[i+1:]+")")
	}
	return nil
}
