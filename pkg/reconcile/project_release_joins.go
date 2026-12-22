package reconcile

// adr: 20261219113705 — amendment 4, pending members join an atomic release.

import (
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

// JoinProjectRelease returns a pending project member as the atomic release
// that first names it builds it: with the source's settings and the release's
// revision retention. Members of an atomic release otherwise change only
// their source, so a joining service must be a plain HTTP source service.
func JoinProjectRelease(app state.App, w reposcan.Workload, workloads []reposcan.Workload, ttlSeconds int) (state.App, error) {
	if workloadClassFromScan(w) != state.WorkloadClassHTTP || w.Image != "" || len(w.ReleaseCommand) > 0 || len(w.CronSchedules()) > 0 {
		return state.App{}, fmt.Errorf("service %q joins the project in this release, so it must be an HTTP service built from source, without a schedule or release command; deploy it once without --atomic", w.Name)
	}
	if w.Access != "" && w.Access != app.Manifest.DeclaredAccess {
		return state.App{}, fmt.Errorf("service %q joins the project in this release and declares access %q; deploy it once without --atomic to apply that", w.Name, w.Access)
	}
	joined := ApplyScannedWorkloadToApp(app, w, workloadNameSet(workloads))
	if mode := joined.Manifest.ExecutionMode; mode == api.ExecutionModeWorker || mode == api.ExecutionModeService {
		return state.App{}, fmt.Errorf("service %q runs as a %s; it cannot join the project in an atomic release, so deploy it once without --atomic", w.Name, mode)
	}
	// The mark stays until the release is active: if it fails, a deploy of the
	// previous source must not remove the app.
	joined.Manifest.AddedToProject = app.Manifest.AddedToProject
	joined.Manifest.RevisionPinTTLSeconds = max(joined.Manifest.RevisionPinTTLSeconds, ttlSeconds)
	return joined, nil
}
