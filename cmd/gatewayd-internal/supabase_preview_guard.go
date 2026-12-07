package main

import (
	"context"
	"errors"

	"github.com/onebox-faas/faas/pkg/apisupabase"
	"github.com/onebox-faas/faas/pkg/gateway"
	"github.com/onebox-faas/faas/pkg/state"
)

// CheckSupabasePreviewRoute is deliberately a fresh read, including when
// the gateway had a cached host route or already has a warm preview VM.
func (r pgRouter) CheckSupabasePreviewRoute(ctx context.Context, routed gateway.App) error {
	preview, err := r.store.AppByID(ctx, routed.ID)
	if err != nil {
		return err
	}
	if !state.IsPRPreviewApp(preview) {
		return nil
	}
	store, ok := r.store.(apisupabase.RuntimeReader)
	if !ok {
		return apisupabase.ErrProductionUnproven
	}
	if routed.PinnedDeploymentID != "" {
		return checkSupabasePreviewDeployment(ctx, store, preview, routed.PinnedDeploymentID)
	}
	live, err := store.LiveDeployments(ctx, preview.ID)
	if err != nil {
		return err
	}
	for _, dep := range state.ProductionRoutingDeployments(live) {
		if dep.TrafficPercent > 0 && dep.Status == state.DeployLive {
			if err := checkSupabasePreviewDeployment(ctx, store, preview, dep.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkSupabasePreviewDeployment(ctx context.Context, store apisupabase.RuntimeReader, preview state.App, deploymentID string) error {
	values, err := store.RuntimeAppValuesForDeployment(ctx, preview.AccountID, preview.ID, deploymentID)
	if err != nil {
		return err
	}
	if values.AppID != preview.ID || values.AccountID != preview.AccountID || values.DeploymentID != deploymentID {
		return errors.New("preview runtime selection changed")
	}
	return apisupabase.CheckBinding(ctx, store, preview, values)
}
