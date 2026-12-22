package serviceadditions

// adr: 20261219113705 — amendment 4, pending members in atomic releases.

import (
	"context"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/reconcile"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

// JoinsUnsupported reports why the release cannot take in a pending member,
// or "" when it can.
func JoinsUnsupported(safe *api.ProjectSafeRelease) string {
	switch {
	case safe == nil:
		return ""
	case safe.AddServices:
		return "--add-services only creates new services"
	case safe.Configuration != nil:
		return "a release with paired configuration keeps its services unchanged"
	case safe.ReleaseCommand != nil:
		return "a release with --migrate keeps its services unchanged"
	case safe.Worker != nil:
		return "a release with --workers keeps its services unchanged"
	case safe.Verification != nil && safe.Verification.Progressive:
		return "a progressive release keeps its services unchanged"
	}
	return ""
}

// Joins returns the pending members this release's source names, with the
// settings they are built with, keyed by app ID; and the pending members it
// does not name, which the release leaves out and which keep serving their
// own deployment. adopted are standalone apps the deploy is about to move in.
func Joins(ctx context.Context, store any, project state.Project, safe *api.ProjectSafeRelease, apps []state.App, scan reposcan.Result, adopted []state.App) (joining map[string]state.App, left map[string]bool, err error) {
	pending := map[string]bool{}
	if reader, ok := store.(state.ProjectPendingMemberReader); ok {
		ids, err := reader.ProjectPendingMembers(ctx, project.ID)
		if err != nil {
			return nil, nil, err
		}
		for _, id := range ids {
			pending[id] = true
		}
	}
	for _, app := range adopted {
		pending[app.ID] = true
	}
	named := make(map[string]reposcan.Workload, len(scan.Workloads))
	for _, w := range scan.Workloads {
		named[w.Name] = w
	}
	joining, left = map[string]state.App{}, map[string]bool{}
	for _, app := range apps {
		if !pending[app.ID] {
			continue
		}
		w, ok := named[app.WorkloadName]
		if !ok {
			left[app.ID] = true
			continue
		}
		if reason := JoinsUnsupported(safe); reason != "" {
			return nil, nil, fmt.Errorf("service %q is not in a production release yet and cannot join this one: %s; deploy it first with a plain deploy or --atomic", w.Name, reason)
		}
		joined, err := reconcile.JoinProjectRelease(app, w, scan.Workloads, safe.TTLSeconds)
		if err != nil {
			return nil, nil, err
		}
		joining[app.ID] = joined
	}
	return joining, left, nil
}

// planJoins replaces the joining apps with their release settings and drops
// the pending ones the release leaves out.
func planJoins(ctx context.Context, store any, project state.Project, safe *api.ProjectSafeRelease, apps []state.App, scan reposcan.Result, adopted []state.App) ([]state.App, error) {
	all := append([]state.App(nil), apps...)
	for _, app := range adopted {
		app.ProjectID, app.WorkloadName = project.ID, app.Slug
		all = append(all, app)
	}
	joining, left, err := Joins(ctx, store, project, safe, all, scan, adopted)
	if err != nil {
		return nil, err
	}
	planned := all[:0]
	for _, app := range all {
		if left[app.ID] {
			continue
		}
		if joined, ok := joining[app.ID]; ok {
			app = joined
		}
		planned = append(planned, app)
	}
	return planned, nil
}
