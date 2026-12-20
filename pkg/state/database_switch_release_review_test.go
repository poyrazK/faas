package state

import (
	"slices"
	"testing"
	"time"
)

func TestDatabaseSwitchReleaseReviewTracksDistinctTasksAndStatus(t *testing.T) {
	replacing := ReleaseRun{TaskID: "release-task", DeploymentID: "d42", StartedAt: time.Now().UTC(), Status: AppTaskSucceeded}
	schema := ReleaseRun{TaskID: "schema-task", DeploymentID: "d42", StartedAt: replacing.StartedAt.Add(time.Minute), Status: AppTaskRunning}
	runs, err := databaseSwitchReleaseRuns("d41", []ReleaseRun{schema}, replacing, true, nil)
	if err != nil || !slices.Equal(runs, []ReleaseRun{replacing, schema}) {
		t.Fatalf("restore tasks = %+v, %v", runs, err)
	}
	review := DatabaseSwitchReleaseReviewHash(runs)
	schema.Status = AppTaskSucceeded
	if got := DatabaseSwitchReleaseReviewHash([]ReleaseRun{replacing, schema}); got == review {
		t.Fatal("a different task status kept the same review digest")
	}
	schema.TaskID, schema.Status = "retry", AppTaskRunning
	if got := DatabaseSwitchReleaseReviewHash([]ReleaseRun{replacing, schema}); got == review {
		t.Fatal("a different task ID kept the same review digest")
	}
}
