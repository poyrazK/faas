package apidserver

import (
	"testing"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/release"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestDatabaseRestorePreviewBindsExactMigrationTasks(t *testing.T) {
	start := time.Date(2026, 12, 1, 11, 0, 0, 100, time.UTC)
	runs := []state.ReleaseRun{
		{TaskID: "first", DeploymentID: "d2", Revision: 2, StartedAt: start},
		{TaskID: "second", DeploymentID: "d3", Revision: 3, StartedAt: start.Add(time.Hour)},
	}
	db := state.ReleaseDatabase{ID: "db", Name: "orders"}
	point, name := release.SwitchRestore(runs, db)
	sw := state.DatabaseSwitch{AppID: "shop", FromDeploymentID: "d3", TargetDeploymentID: "d1",
		SourceDatabaseID: db.ID, RestorePoint: point, TargetName: name}
	check := managedpostgres.SwitchRestorePlan{Source: managedpostgres.Database{Name: db.Name}}
	preview, err := databaseRestorePreview(sw, check, runs)
	if err != nil {
		t.Fatal(err)
	}
	prompt := (rollbackDatabaseRestore{intent: sw, preview: preview}).confirmationProblem()
	if len(prompt.RestorePoints) != 1 || prompt.RestorePoints[0].PointInTime != "2026-12-01T11:00:00Z" || len(prompt.CrossedReleases) != 2 {
		t.Fatalf("wrong restore scope: %+v", prompt)
	}
	verified := check
	verified.Readiness = &api.ManagedPostgresRestoreReadiness{Status: "available", Range: &api.ManagedPostgresRestoreRange{
		Earliest: point.Add(-time.Hour).Format(time.RFC3339), Latest: point.Add(time.Hour).Format(time.RFC3339)}}
	withHistory, err := databaseRestorePreview(sw, verified, runs)
	if err != nil || withHistory.RestorePlanHash == prompt.RestorePlanHash {
		t.Fatalf("losing verified history did not invalidate review: %v", err)
	}
	reuse := check
	reuse.ReusedDatabaseID = "copy"
	reused, err := databaseRestorePreview(sw, reuse, runs)
	if err != nil || reused.RestorePlanHash == prompt.RestorePlanHash {
		t.Fatalf("reusing an existing database did not invalidate review: %v", err)
	}
	// A retry can have the same public deployment ID, result and timestamp.
	runs[1].TaskID = "different-task"
	changed, err := databaseRestorePreview(sw, check, runs)
	if err != nil || changed.RestorePlanHash == prompt.RestorePlanHash {
		t.Fatalf("different task did not invalidate review: %v", err)
	}
}
