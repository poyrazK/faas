// adr: 570
package gateway

import (
	"context"
	"slices"
)

type publicDeploymentBurstAdmitter interface {
	AdmitDeploymentBurst(context.Context, string, string, string, string, int, int) (int, error)
}

type publicBurstAdmitter struct {
	backend    publicDeploymentBurstAdmitter
	deployment string
	healthy    func(string) int
}

func (b publicBurstAdmitter) HealthyCount(app string) int { return b.healthy(app) }

func (b publicBurstAdmitter) AdmitBurst(ctx context.Context, app, scope, trigger string, maximum, count int) (int, error) {
	return b.backend.AdmitDeploymentBurst(ctx, app, b.deployment, scope, trigger, maximum, count)
}

// Reuse the app's single capacity worker and pressure signal, while every
// admission in this generation carries the immutable selected deployment.
func (h *Handler) maybePublicRoutingBurst(ctx context.Context, app App, maximum, perVM int, routing PublicRoutingSnapshot) (bool, error) {
	if h == nil || h.burstPressure == nil || maximum <= 0 || perVM <= 0 || routing.SelectedDeploymentID == "" {
		return false, nil
	}
	backend, ok := h.backend.(publicDeploymentBurstAdmitter)
	if !ok || routing.SelectionReason != "weighted" && routing.SelectionReason != "version" && routing.SelectionReason != "session" && routing.SelectionReason != "audience" {
		return false, nil
	}
	if app.MaxConcurrency > 0 && app.MaxConcurrency < maximum {
		maximum = app.MaxConcurrency
	}
	// The selected deployment is admitted where its roster lives: a project
	// app still on the legacy default scope resolves in "production", and
	// schedd refused that scope as "no live deployment" (PulseWatch F11).
	app.Scope = routing.admissionScope()
	healthy := h.backend.HealthyCount
	if counter, ok := h.backend.(interface {
		HealthyCountForDeployments(string, []string) int
	}); ok {
		// Fresh host policy reads deliberately bypass the old weighted cache.
		// Count only the positive cohorts captured for this request; refreshing
		// that cache here would mix a later traffic policy into admission.
		deployments := make([]string, 0, len(routing.Weights))
		for _, weight := range routing.Weights {
			if weight.TrafficPercent > 0 {
				deployments = append(deployments, weight.ID)
			}
		}
		// A customer stage serves its audience at 0% of general traffic.
		if !slices.Contains(deployments, routing.SelectedDeploymentID) {
			deployments = append(deployments, routing.SelectedDeploymentID)
		}
		healthy = func(app string) int { return counter.HealthyCountForDeployments(app, deployments) }
	}
	return h.maybeBurstCapacityWithAdmitter(ctx, app, maximum, perVM, publicBurstAdmitter{backend: backend, deployment: routing.SelectedDeploymentID, healthy: healthy})
}
