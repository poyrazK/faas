package sched

import (
	"context"
	"errors"

	"github.com/onebox-faas/faas/pkg/state"
)

func releaseIncludesApp(release state.ProjectReleaseSet, appID string) bool {
	for _, member := range release.Members {
		if member.AppID == appID {
			return true
		}
	}
	return false
}

// A live zero-traffic prime is qualification capacity, not a serving worker.
// Use the same graph that synthetic queue delivery resolves. No graph permits
// only the legacy weighted target; an incomplete graph never falls back.
func (e *Engine) projectWorkerTargets(ctx context.Context, app state.App, deployments []state.Deployment) (map[string]struct{}, map[string]struct{}, error) {
	targets := workerDeploymentTargets(deployments)
	held := map[string]struct{}{}
	if app.ProjectID == "" || app.PreviewOfSlug != "" {
		return targets, held, nil
	}
	reader, ok := e.store.(state.ProjectReleaseSetReader)
	if !ok {
		return nil, nil, state.ErrConflict
	}
	byScope := map[string][]state.Deployment{}
	for _, dep := range deployments {
		byScope[normalizedDeploymentScope(dep.Scope)] = append(byScope[normalizedDeploymentScope(dep.Scope)], dep)
	}
	targets = map[string]struct{}{}
	for scope, candidates := range byScope {
		graph, err := reader.ActiveProjectReleaseSet(ctx, app.AccountID, app.ProjectID, scope)
		if err == nil && scope == "production" && !releaseIncludesApp(graph, app.ID) {
			// A pending project member serves its own weighted deployment
			// (ADR-20261219113705 amendment 4).
			if outside, ok := e.store.(state.ProjectReleaseOutsideReader); ok {
				pending, readErr := outside.AppOutsideProductionRelease(ctx, app.ID)
				if readErr != nil {
					return nil, nil, readErr
				}
				if pending {
					err = state.ErrNotFound
				}
			}
		}
		if errors.Is(err, state.ErrNotFound) {
			weighted := []state.Deployment{}
			for _, dep := range candidates {
				if dep.TrafficPercent > 0 {
					weighted = append(weighted, dep)
				}
			}
			for id := range workerDeploymentTargets(weighted) {
				targets[id] = struct{}{}
			}
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		selected := ""
		for _, member := range graph.Members {
			if member.AppID == app.ID {
				selected = member.DeploymentID
			}
		}
		found := false
		for _, dep := range candidates {
			if dep.ID == selected && dep.Status == state.DeployLive {
				targets[dep.ID] = struct{}{}
				found = true
			}
		}
		if !found {
			return nil, nil, state.ErrConflict
		}
	}
	if store, ok := e.store.(state.ProjectReleaseWorkerStore); ok {
		candidates, err := store.HeldProjectReleaseWorkers(ctx, app.ID)
		if err != nil {
			return nil, nil, err
		}
		for _, id := range candidates {
			held[id] = struct{}{}
		}
	}
	return targets, held, nil
}
