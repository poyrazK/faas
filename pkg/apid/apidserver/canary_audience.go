package apidserver

import (
	"context"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/release"
	"github.com/onebox-faas/faas/pkg/state"
)

const canaryAudienceCapability = "canary-audience"

// prepareCanaryAudience resolves a deploy's audience into its ladder
// (ADR-20261224150000). The capability is checked only when one is asked for.
func (s *server) prepareCanaryAudience(ctx context.Context, acct state.Account, app state.App, req *api.CreateDeploymentRequest) *api.Problem {
	if p := s.canaryAudienceReleased(acct, app, req.Canary); p != nil {
		return p
	}
	return release.PrepareAudience(ctx, s.store, s.log, app, req)
}

func (s *server) canaryAudienceReleased(acct state.Account, app state.App, spec *api.CanaryPresetSpec) *api.Problem {
	if release.AudienceRequested(spec) && !s.capabilityEnabledFor(canaryAudienceCapability, acct, app) {
		return api.ErrValidation("canary audiences are a preview and are not turned on for this account")
	}
	return nil
}
