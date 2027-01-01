// adr: 20261224211500
package agentd_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/onebox-faas/faas/pkg/agentd"
	"github.com/onebox-faas/faas/pkg/agentrunproto"
	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	"github.com/onebox-faas/faas/pkg/storage"
)

// checkpointFixture is a Claude Code agent that takes checkpoints.
type checkpointFixture struct {
	t       *testing.T
	pool    *pgxpool.Pool
	store   *agentstore.Store
	fake    *fakeSchedd
	backend storage.StorageBackend
	temp    string
	replica *agentd.Agentd
}

func newCheckpointFixture(t *testing.T) *checkpointFixture {
	pool, store := openStore(t)
	backend, err := storage.NewLocalStorageBackend(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &checkpointFixture{t: t, pool: pool, store: store, backend: backend, temp: t.TempDir(), fake: &fakeSchedd{workspace: []byte("the end"),
		steps: []fakeStep{{Checkpoint: agentrunproto.Checkpoint{Step: 0}, archive: "start"}, {Checkpoint: agentrunproto.Checkpoint{Step: 1, Session: true}, archive: "+one"},
			{Checkpoint: agentrunproto.Checkpoint{Step: 3, Session: true}, archive: "+three"}}}}
	f.replica = f.agentd(true)
	if _, _, err := store.CreateAgent(context.Background(), account, "coder", "", agentstore.VersionSpec{Harness: agentstore.Harness{Preset: "claude-code"},
		PromptTemplate: "{{prompt}}", TimeoutSec: 60, KeepWorkspace: true, Checkpoints: true}, 10); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *checkpointFixture) agentd(on bool) *agentd.Agentd {
	return newAgentdWith(f.t, f.store, f.fake, func(c *agentd.Config) { c.Checkpoints, c.SaveSinceCheckout = on, true }).
		WithWorkspaces(&agentd.Workspaces{Store: f.store, Storage: f.backend, TempDir: f.temp})
}

func (f *checkpointFixture) admit(from string, step *int) (string, error) {
	prompt := "go on"
	run, _, err := f.store.AdmitRun(context.Background(), agentstore.Admission{AccountID: account, Agent: "coder", Trigger: "api", Prompt: &prompt,
		ContinueFrom: from, FromStep: step, Limits: agentstore.AdmitLimits{RunsPerDay: 100, QueuedMax: 100, TimeoutMaxSec: 3600, RAMMBMax: 4096}})
	return run.ID, err
}

// run admits a run and drives it to its end.
func (f *checkpointFixture) run(a *agentd.Agentd, from string, step *int) agentstore.Run {
	f.t.Helper()
	id, err := f.admit(from, step)
	if err != nil {
		f.t.Fatal(err)
	}
	if claimed, err := a.ClaimOnce(context.Background()); err != nil || !claimed {
		f.t.Fatalf("claim %v %v", claimed, err)
	}
	if left, _ := os.ReadDir(f.temp); len(left) != 0 {
		f.t.Errorf("a spool was left behind: %v", left)
	}
	return runState(f.t, f.store, id)
}

func (f *checkpointFixture) count(sql string, args ...any) (n int) {
	f.t.Helper()
	if err := f.pool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		f.t.Fatal(err)
	}
	return n
}

func (f *checkpointFixture) kept(runID string) int {
	return f.count(`SELECT count(*) FROM agent_run_checkpoints WHERE run_id=$1 AND status='kept'`, runID)
}

func stepOf(n int) *int { return &n }

func TestRunGoesBackToACheckpoint(t *testing.T) {
	f := newCheckpointFixture(t)
	ctx := context.Background()
	first := f.run(f.replica, "", nil)
	asked := f.fake.run.Checkpoints
	if asked == nil || asked.MaxBytes != api.AgentRunCheckpointsMaxBytes[api.Plan(f.fake.start.GetPlan()).PlanIndex()] || asked.SessionResultKey != "tool_use_id" ||
		!slices.Contains(asked.ConversationHeaders, "X-Claude-Code-Agent-Id") {
		t.Fatalf("asked for %+v", asked)
	}
	if first.State != agentstore.StateSucceeded || f.kept(first.ID) != 3 {
		t.Fatalf("run %+v kept %d checkpoints", first, f.kept(first.ID))
	}
	if out, err := f.store.RunOutputs(ctx, account, first.ID); err != nil || out.LogTail != "working on "+f.fake.run.Command[1] {
		t.Errorf("a checkpoint reached the log: %q %v", out.LogTail, err)
	}
	for _, missing := range []int{-1, 2, 4} {
		if _, err := f.admit(first.ID, &missing); !errors.Is(err, agentstore.ErrCheckpointUnavailable) {
			t.Errorf("step %d: %v", missing, err)
		}
	}

	for _, tc := range []struct {
		step    int
		layers  int
		archive string
		resumed bool // the session of step 1 has no answer to resume
	}{{3, 3, "start+one+three", true}, {1, 2, "start+one", false}, {0, 1, "start", false}, {3, 3, "start+one+three", true}} {
		next := f.run(f.replica, first.ID, &tc.step)
		restore, key := f.fake.run.Restore, f.fake.start.GetInputKey()
		if next.State != agentstore.StateSucceeded || next.ContinuedFrom != first.ID || restore == nil || restore.Layers != tc.layers ||
			!f.fake.run.ValidInputKey(key, account) || slices.Contains(f.fake.run.Command, "--continue") != tc.resumed {
			t.Fatalf("step %d: run %+v restore %+v key %q command %v", tc.step, next, restore, key, f.fake.run.Command)
		}
		object, err := f.backend.Get(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		image, _ := io.ReadAll(object)
		_ = object.Close()
		archive, err := agentrunproto.OpenInputArchive(bytes.NewReader(image), *restore)
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := io.ReadAll(archive); string(got) != tc.archive {
			t.Errorf("step %d restored %q, want %q", tc.step, got, tc.archive)
		}
	}

	// A queued run that goes back to a step holds its checkpoints; once it
	// has run, every object goes.
	if _, err := f.admit(first.ID, stepOf(3)); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE agent_run_checkpoints SET expires_at=now() - interval '1 hour' WHERE run_id=$1`, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.admit(first.ID, stepOf(3)); !errors.Is(err, agentstore.ErrCheckpointUnavailable) {
		t.Errorf("went back to an expired step: %v", err)
	}
	if err := f.replica.PruneCheckpointsOnce(ctx); err != nil || f.kept(first.ID) != 3 {
		t.Fatalf("deleted checkpoints in use, %d left: %v", f.kept(first.ID), err)
	}
	if claimed, err := f.replica.ClaimOnce(ctx); err != nil || !claimed {
		t.Fatal(claimed, err)
	}
	if err := f.replica.PruneCheckpointsOnce(ctx); err != nil || f.kept(first.ID) != 0 {
		t.Fatalf("%d checkpoints left: %v", f.kept(first.ID), err)
	}
	for _, key := range []string{agentrunproto.CheckpointKey(account, first.ID, 1, 1), agentrunproto.RewindImageKey(account, first.ID, 3)} {
		if _, err := f.backend.Get(ctx, key); !errors.Is(err, storage.ErrNotFound) && !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is still there: %v", key, err)
		}
	}
}

// failingPut refuses one key.
type failingPut struct {
	storage.StorageBackend
	key string
}

func (b *failingPut) Put(ctx context.Context, key string, r io.Reader) error {
	if b.key != "" && key == b.key {
		return errors.New("no space")
	}
	return b.StorageBackend.Put(ctx, key, r)
}

// What goes wrong with checkpoints costs the run those after it, never its
// outcome, and a run whose node dies keeps those that arrived.
func TestCheckpointsNeverCostTheRun(t *testing.T) {
	f := newCheckpointFixture(t)
	stopped := func(id string) (reason string) {
		t.Helper()
		if err := f.pool.QueryRow(context.Background(), `SELECT coalesce(checkpoints_stopped, '') FROM agent_run_workspaces WHERE run_id=$1`, id).Scan(&reason); err != nil {
			t.Fatal(err)
		}
		return reason
	}

	if run := f.run(f.agentd(false), "", nil); run.State != agentstore.StateSucceeded || f.fake.run.Checkpoints != nil || f.kept(run.ID) != 0 {
		t.Errorf("with the switch off: %+v asked %+v", run, f.fake.run.Checkpoints)
	}

	whole := f.fake.steps
	f.fake.steps = append(append([]fakeStep{}, whole[:1]...), fakeStep{Checkpoint: agentrunproto.Checkpoint{Step: 1, SHA256: "00"}, archive: "bad"}, whole[2])
	run := f.run(f.replica, "", nil)
	if run.State != agentstore.StateSucceeded || !run.Workspace.Kept || f.kept(run.ID) != 1 || stopped(run.ID) != agentrunproto.CheckpointsFailed {
		t.Errorf("a damaged checkpoint: %+v kept %d, stopped %q", run, f.kept(run.ID), stopped(run.ID))
	}

	f.fake.steps = append(append([]fakeStep{}, whole[:2]...), whole[2])
	f.fake.steps[2].cut = true
	run = f.run(f.replica, "", nil)
	if run.State != agentstore.StateSucceeded || f.kept(run.ID) != 2 || stopped(run.ID) != agentrunproto.CheckpointsFailed {
		t.Errorf("a checkpoint that arrived in part: %+v kept %d, stopped %q", run, f.kept(run.ID), stopped(run.ID))
	}

	f.fake.steps = whole
	backend := &failingPut{StorageBackend: f.backend}
	replica := newAgentdWith(t, f.store, f.fake, func(c *agentd.Config) { c.Checkpoints = true }).
		WithWorkspaces(&agentd.Workspaces{Store: f.store, Storage: backend, TempDir: f.temp})
	f.fake.running = func(runID string) { backend.key = agentrunproto.CheckpointKey(account, runID, 1, 1) }
	run = f.run(replica, "", nil)
	f.fake.running = nil
	if run.State != agentstore.StateSucceeded || f.kept(run.ID) != 1 || stopped(run.ID) != agentrunproto.CheckpointsFailed {
		t.Errorf("storage refused step 1: %+v kept %d", run, f.kept(run.ID))
	}
	if _, err := f.admit(run.ID, stepOf(1)); !errors.Is(err, agentstore.ErrCheckpointUnavailable) {
		t.Errorf("went back to a step that was not stored: %v", err)
	}

	f.fake.lost = true
	lost := f.run(f.replica, "", nil)
	f.fake.lost = false
	if lost.State != agentstore.StateFailed || lost.OutcomeCode != "transport_failed" || f.kept(lost.ID) != 3 {
		t.Fatalf("a lost node: %+v kept %d", lost, f.kept(lost.ID))
	}
	if next := f.run(f.replica, lost.ID, stepOf(3)); next.State != agentstore.StateSucceeded || f.fake.run.Restore.Layers != 3 {
		t.Errorf("rewind of a lost run: %+v", next)
	}

	// A step whose object is gone fails the run before it boots.
	if err := f.backend.Delete(context.Background(), agentrunproto.CheckpointKey(account, lost.ID, 1, 0)); err != nil {
		t.Fatal(err)
	}
	if next := f.run(f.replica, lost.ID, stepOf(1)); next.State != agentstore.StateFailed || next.OutcomeCode != "workspace_unavailable" || next.RunningAt != nil {
		t.Errorf("a missing object: %+v", next)
	}
}

// The next agentd goes on storing a run's checkpoints. One that was half
// sent when the first stopped ends them, but not the run.
func TestCheckpointsSurviveAnAgentdRestart(t *testing.T) {
	for name, tc := range map[string]struct {
		before, after []string
		kept          int
	}{
		"between two": {before: []string{"head 0", "data 0"}, after: []string{"head 1", "data 1", "head 2", "data 2"}, kept: 3},
		"within one":  {before: []string{"head 0", "data 0", "head 1"}, after: []string{"data 1", "head 2", "data 2"}, kept: 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCheckpointFixture(t)
			runner := &stepRunner{print: make(chan string, 8), started: make(chan struct{}), ended: make(chan struct{}),
				stream: func(text string) (string, string) {
					kind, step, _ := strings.Cut(text, " ")
					switch kind {
					case "head":
						n, _ := strconv.Atoi(step)
						sum := sha256.Sum256([]byte("data " + step))
						head, _ := json.Marshal(agentrunproto.Checkpoint{Step: n, Bytes: int64(len("data " + step)), SHA256: hex.EncodeToString(sum[:])})
						return agentrunproto.StreamCheckpoint, string(head)
					case "data":
						return agentrunproto.StreamCheckpointData, text
					}
					return "stdout", text
				}}
			schedd := newSchedd(t, runner)
			replica := func(owner string) *agentd.Agentd {
				return handoverReplica(f.store, schedd, owner).WithWorkspaces(&agentd.Workspaces{Store: f.store, Storage: f.backend, TempDir: f.temp})
			}
			id := queueRun(t, f.store, "codex")
			startHandoverOn(t, replica("agentd-1"), runner, func(string) {
				for _, text := range tc.before {
					runner.print <- text
				}
				spools := len(tc.before) % 2
				for range 500 {
					if left, _ := os.ReadDir(f.temp); f.kept(id) == 1 && len(left) == spools {
						return
					}
					time.Sleep(10 * time.Millisecond)
				}
				t.Fatal("the first replica did not get the checkpoints")
			})
			for _, text := range tc.after {
				runner.print <- text
			}
			close(runner.print)
			if adopted, err := replica("agentd-2").AdoptOnce(context.Background()); err != nil || !adopted {
				t.Fatalf("adopt %v %v", adopted, err)
			}
			if run := runState(t, f.store, id); run.State != agentstore.StateSucceeded || f.kept(id) != tc.kept {
				t.Fatalf("run %+v kept %d checkpoints, want %d", run, f.kept(id), tc.kept)
			}
			if left, _ := os.ReadDir(f.temp); len(left) != 0 {
				t.Errorf("a spool was left behind: %v", left)
			}
		})
	}
}
