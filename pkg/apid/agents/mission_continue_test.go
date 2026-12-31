package agents

// adr: 20261225073835 slice 4
import (
	"testing"
	"time"

	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// A run goes on in the workspace of the one before it unless the task got
// files that workspace lacks. What the runs made themselves is in it.
func TestContinuedRunFiles(t *testing.T) {
	start := time.Now()
	task := agentstore.MissionTaskRun{Claim: 2}
	task.Task.Number = 3
	task.Task.Claims = []agentstore.MissionTaskClaim{{Number: 1, ClaimedAt: start}}
	file := func(number int, kind string, at time.Duration) agentstore.MissionFile {
		return agentstore.MissionFile{Task: number, Name: "f", AuthorKind: kind, CreatedAt: start.Add(at)}
	}
	for _, tc := range []struct {
		name    string
		file    agentstore.MissionFile
		changed bool
		path    string
	}{
		{"there from the start", file(3, "person", -time.Minute), false, "/input/repo/files/3/f"},
		{"added since", file(3, "person", time.Minute), true, "/input/repo/files/3/f"},
		{"made by the run", file(3, agentstore.ParticipantAgent, time.Minute), false, ""},
		{"made for another task", file(1, agentstore.ParticipantAgent, time.Minute), true, "/input/repo/files/1/f"},
	} {
		files := []agentstore.MissionFile{tc.file}
		if got := changedSince(task, files); got != tc.changed {
			t.Errorf("%s: changed %v", tc.name, got)
		}
		if got := promptFiles(files, 3, false)[0].Path; got != tc.path {
			t.Errorf("%s: path %q", tc.name, got)
		}
	}
}
