package reconcile

import (
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

// ProjectSafeSourceApps is read-only. Safe source applies bypass reconciliation
// so a candidate failure cannot modify the serving app configuration.
func ProjectSafeSourceApps(existing []state.App, scan reposcan.Result, migration ...bool) ([]state.App, error) {
	production := make([]state.App, 0, len(existing))
	for _, app := range existing {
		if app.PreviewOfSlug == "" {
			production = append(production, app)
		}
	}
	existing = production

	if len(existing) == 0 || len(existing) != len(scan.Workloads) || len(scan.Managed) > 0 {
		return nil, fmt.Errorf("safe deploy requires unchanged project membership without managed resources")
	}
	byKey := map[string]state.App{}
	for _, app := range existing {
		byKey[app.RootDir+"\x00"+app.WorkloadName] = app
	}
	migrate := len(migration) > 0 && migration[0]
	workers := len(migration) > 1 && migration[1]
	names := workloadNameSet(scan.Workloads)
	var apps []state.App
	for _, w := range scan.Workloads {
		app, found := byKey[w.RootDir+"\x00"+w.Name]
		if !found {
			return nil, fmt.Errorf("safe deploy supports existing HTTP source workloads without release commands")
		}
		if err := safeSourceWorkload(app, w, names, migrate, workers); err != nil {
			return nil, err
		}
		delete(byKey, w.RootDir+"\x00"+w.Name)
		apps = append(apps, app)
	}
	return apps, nil
}

// localGoStart is the start command project deploys stored for a plain Go app
// before the scan left it to the image. An atomic release keeps it; the next
// plain deploy clears it.
const localGoStart = "go run ."

// safeSourceWorkload checks one source workload of an atomic release: an
// existing HTTP service (or a worker with --workers) whose source is all
// that changes, with a release command only under --migrate.
func safeSourceWorkload(app state.App, w reposcan.Workload, names map[string]struct{}, migrate, workers bool) error {
	worker := workers && app.Manifest.ExecutionMode == api.ExecutionModeWorker
	if !worker && (app.WorkloadClass != state.WorkloadClassHTTP || app.Manifest.ExecutionMode == api.ExecutionModeService || app.Manifest.ExecutionMode == api.ExecutionModeWorker) || w.Image != "" || len(w.ReleaseCommand) > 0 && !migrate {
		return fmt.Errorf("safe deploy supports existing HTTP source workloads without release commands")
	}
	start := startCommandFor(app, w)
	if start == "" && w.Source == "root-floor" && app.StartCommand == localGoStart {
		start = app.StartCommand
	}
	for _, field := range diffFieldsChanged(app, w, start, names) {
		if field != "source" {
			return fmt.Errorf("safe deploy cannot change workload configuration (%s)", field)
		}
	}
	return nil
}
