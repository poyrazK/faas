package imaged

import (
	"context"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state"
)

func (h *Handler) verifyCleanRebuild(ctx context.Context, dep state.Deployment) error {
	build, err := h.store.BuildByDeployment(ctx, dep.ID)
	if err != nil {
		return fmt.Errorf("imaged: read clean rebuild evidence: %w", err)
	}
	if build.Status == state.BuildSucceeded && build.CacheStatus == api.BuildCacheBypassed {
		return nil
	}
	detail := "The builder did not record a successful build with its cache bypassed. Review the deployment and start a new clean rebuild."
	if _, err := h.store.SetDeploymentFailed(ctx, dep.ID, api.CodeCapacity, detail); err != nil {
		return fmt.Errorf("imaged: record clean rebuild verification failure: %w", err)
	}
	return fmt.Errorf("imaged: clean rebuild %s lacks build cache bypass evidence", dep.ID)
}
