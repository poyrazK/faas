// adr: 20261110210000 — a managed job carries its app's secrets, so only the
// schedd of the app's owner node claims its tasks.

package state

import "testing"

func TestMemStoreJobTaskClaimBatchForNode(t *testing.T) {
	store := NewMemStore()
	store.apps = map[string]App{"app-1": {ID: "app-1", NodeID: "node-own"}, "app-2": {ID: "app-2"}}
	store.jobs, store.jobRuns, store.jobTasks = map[string]Job{}, map[string]JobRun{}, map[string]map[int]JobTask{}
	for _, name := range []string{"managed", "unowned", "plain"} {
		store.jobs[name] = Job{ID: name, ImageMaterializationStatus: "ready", ImageStorageKey: "jobs/x.ext4"}
		store.jobRuns[name] = JobRun{ID: name, JobID: name, ExecutionClass: "standard", FailurePolicy: "continue"}
		store.jobTasks[name] = map[int]JobTask{0: {RunID: name, Status: "queued"}}
	}
	store.appEnvironmentWorkloadIntents = map[environmentWorkloadIntentKey]EnvironmentWorkloadIntent{
		{AppID: "app-1", EnvironmentID: "env"}: {AppID: "app-1", JobID: "managed"},
		{AppID: "app-2", EnvironmentID: "env"}: {AppID: "app-2", JobID: "unowned"},
	}
	for node, want := range map[string]int{"node-own": 3, "node-peer": 2, "": 3} {
		tasks, err := store.JobTaskClaimBatchForNode(t.Context(), node, 10)
		if err != nil || len(tasks) != want {
			t.Errorf("node %q claims %d tasks, %v; want %d", node, len(tasks), err, want)
		}
		for _, task := range tasks {
			if node == "node-peer" && task.RunID == "managed" {
				t.Error("a peer claimed the managed job of an app another node owns")
			}
		}
	}
}
