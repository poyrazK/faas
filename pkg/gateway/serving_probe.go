package gateway

import (
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/hostidentity"
)

// This is a private challenge bucket, never a deployment ID accepted by the
// pinned probe. Serving proof follows normal auth and routing decisions.
const servingProbeBucket = ":serving"

type servingProbeAppKey struct{}

func (b *PGBackend) AuthorizeServingRouteProbe(appID, token string, expiresAt time.Time) {
	b.authorizeRouteProbe(appID, servingProbeBucket, routeProbeChallenge{token: token, expiresAt: expiresAt})
}

func (b *PGBackend) ValidateServingRouteProbe(appID, token string) bool {
	return b.validateProbeChallenge(appID, servingProbeBucket, token)
}

func (h *Handler) authorizeServingProbe(r *http.Request, app App, tokens []string) bool {
	if len(tokens) != 1 || len(tokens[0]) != 64 || r.Method != http.MethodGet || app.IsPreview ||
		app.PinnedDeploymentID != "" || hostname(r.Host) != app.Slug+"."+hostidentity.Configured().Apps {
		return false
	}
	validator, ok := h.backend.(interface{ ValidateServingRouteProbe(string, string) bool })
	return ok && validator.ValidateServingRouteProbe(app.ID, tokens[0])
}
