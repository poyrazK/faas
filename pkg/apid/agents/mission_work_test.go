package agents_test

// ADR-20261218143724 slice 1b, against migrated Postgres: queued jobs count
// against the mission, a worker that claims one joins it, and ending the
// mission cancels the jobs it started.
import (
	"strings"
	"testing"
)

func TestMissionJobsJoinLimitAndCancel(t *testing.T) {
	f := newMissionFixture(t)
	bindAgentTestQueue(t, f)
	m := mission(t, f.call(t, "root", "start_mission", "start", map[string]any{"title": "Fan out", "max_depth": 1, "max_jobs": 2}), "open")
	if !strings.Contains(f.call(t, "root", "get_mission", "limits", map[string]any{}), `"max_jobs":2`) {
		t.Fatal("max_jobs not shown")
	}
	job := map[string]any{"queue": "jobs", "payload": map[string]any{"n": 1}}
	first := queueResult(t, f.call(t, "root", "enqueue", "one", job), "queued")
	// A replay is the same job, not a second one.
	queueResult(t, f.call(t, "root", "enqueue", "one", job), "queued")
	batch := map[string]any{"queue": "jobs", "items": []any{map[string]any{"n": 2}, map[string]any{"n": 3}}}
	if text := f.call(t, "root", "enqueue_batch", "two", batch); !strings.HasPrefix(text, "mission_job_limit: the mission's max_jobs is 2, observed 3") {
		t.Fatal(text)
	}
	second := queueResult(t, f.call(t, "root", "enqueue", "last", map[string]any{"queue": "jobs", "payload": map[string]any{"n": 4}}), "queued")
	// A job outside any mission is not limited by it.
	queueResult(t, f.call(t, "outsider", "enqueue", "free", job), "queued")

	claim := queueResult(t, f.call(t, "worker", "claim_work", "claim", map[string]string{"queue": "jobs"}), "claimed")
	if claim.MessageID != first.MessageID {
		t.Fatalf("claimed %s, want %s", claim.MessageID, first.MessageID)
	}
	worker := mission(t, f.call(t, "worker", "get_mission", "look", map[string]any{}), "open")
	if worker.ID != m.ID || worker.Depth != 1 || worker.Root {
		t.Fatalf("worker: %+v", worker)
	}
	// The worker's own jobs would be claimed below max_depth.
	if text := f.call(t, "worker", "enqueue", "deeper", job); !strings.HasPrefix(text, "mission_depth_exceeded") {
		t.Fatal(text)
	}

	mission(t, f.call(t, "root", "cancel_mission", "stop", map[string]any{}), "cancelled")
	f.deliverHandoff(t, 0)
	for _, id := range []string{first.MessageID, second.MessageID} {
		var cancelled bool
		if err := f.pool.QueryRow(t.Context(), `SELECT cancelled_at IS NOT NULL FROM agent_mission_work WHERE refs @> ARRAY[$1::text]`, id).Scan(&cancelled); err != nil || !cancelled {
			t.Fatalf("work for %s not cancelled: %v", id, err)
		}
	}
	if text := f.call(t, "worker", "complete_work", "done", map[string]string{"queue": "jobs", "claim_id": claim.ClaimID}); !strings.HasPrefix(text, "mission_closed") {
		t.Fatal(text)
	}
	status := queueResult(t, f.call(t, "outsider", "queue_status", "status", map[string]string{"queue": "jobs"}), "active")
	if status.Counts == nil || status.Counts.Pending != 1 {
		t.Fatalf("only the outsider's job stays pending: %+v", status.Counts)
	}
	got := strings.Join(f.timeline(t, "root"), ",")
	want := "started,work_started:job,refused:mission_job_limit,work_started:job,job_claimed:job,refused:mission_depth_exceeded,cancelled,work_cancelled:job,work_cancelled:job"
	if got != want {
		t.Fatalf("timeline\n got %s\nwant %s", got, want)
	}
}
