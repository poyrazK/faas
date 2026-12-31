// adr: 20261224162000
package agents_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents"
)

// endedFanout is a fan-out of two whose cheap candidate won and whose files
// are kept. The parent has delivered.
func (r fanoutRig) endedFanout() (run agents.Run, winner, loser string) {
	r.t.Helper()
	keeper := spec()
	keeper.KeepWorkspace = true
	keeper.Deliveries = []agents.Delivery{{Type: api.AgentDeliveryGitHubComment}, {Type: api.AgentDeliveryEmail}}
	version := r.addVersion("triage", keeper)
	run = admit(r.t, r.s, agents.Admission{Version: version.Version, GitHub: pr7, Fanout: &api.AgentFanout{Count: 2, Pick: "cheapest"}})
	cheap, dear := r.claim(), r.claim()
	r.finish(cheap, 100, `{"comment":"cheap","summary":"cheap"}`)
	r.finish(dear, 900, `{"comment":"dear","summary":"dear"}`)
	r.advance()
	r.deliverAll()
	return runState(r.t, r.s, run.ID), cheap.RunID, dear.RunID
}

// deliverAll ends what waits: comments here, emails as the mail outbox would.
// It returns the bodies of the comments.
func (r fanoutRig) deliverAll() (bodies []string) {
	r.t.Helper()
	ctx := context.Background()
	claims, _, err := r.s.ClaimDeliveries(ctx, uuid.NewString(), time.Minute, 10)
	if err != nil {
		r.t.Fatal(err)
	}
	for _, c := range claims {
		bodies = append(bodies, c.RunID+" "+c.Body)
		if _, err := r.s.EndDeliveryAttempt(ctx, c, agents.DeliveryResult{Outcome: agents.DeliveryDelivered, ExternalID: "1"}); err != nil {
			r.t.Fatal(err)
		}
	}
	r.exec(`UPDATE agent_deliveries SET deadline_at = now() WHERE destination = 'email' AND state = 'pending'`)
	if _, _, err := r.s.ClaimDeliveries(ctx, uuid.NewString(), time.Minute, 10); err != nil {
		r.t.Fatal(err)
	}
	return bodies
}

func (r fanoutRig) result(runID string) string {
	r.t.Helper()
	out, err := r.s.RunOutputs(context.Background(), account, runID)
	if err != nil {
		r.t.Fatal(err)
	}
	return string(out.Result)
}

func (r fanoutRig) workspaceLasts(runID string) time.Duration {
	r.t.Helper()
	run := runState(r.t, r.s, runID)
	if run.Workspace == nil {
		r.t.Fatalf("run %s has no workspace", runID)
	}
	return time.Until(run.Workspace.ExpiresAt)
}

// continuedBy is the run whose files a follow-up of runID goes on from.
func (r fanoutRig) continuedBy(runID string) string {
	r.t.Helper()
	prompt := "go on"
	next := admit(r.t, r.s, agents.Admission{ContinueFrom: runID, Prompt: &prompt})
	if _, err := r.s.CancelRun(context.Background(), account, next.ID); err != nil {
		r.t.Fatal(err)
	}
	return next.ContinuedFrom
}

// The run takes over the chosen candidate's outputs, a follow-up its files,
// and nothing is delivered or announced until that is asked for.
func TestChooseAnotherWinner(t *testing.T) {
	r := newFanoutRig(t)
	ctx := context.Background()
	run, winner, loser := r.endedFanout()
	const day = 24 * time.Hour
	if d := r.workspaceLasts(loser); d > day || d < 23*time.Hour {
		t.Errorf("the loser's files last %v, want a day", d)
	}

	got, err := r.s.ChooseFanoutWinner(ctx, account, run.ID, loser, false)
	if err != nil || got.Fanout.ChosenRunID != loser || got.Fanout.WinnerRunID != winner || got.State != run.State || !got.FinishedAt.Equal(*run.FinishedAt) {
		t.Fatalf("chosen: %v %+v %+v", err, got, got.Fanout)
	}
	if result := r.result(run.ID); !strings.Contains(result, "dear") {
		t.Errorf("the run's result is %s", result)
	}
	if from := r.continuedBy(run.ID); from != loser {
		t.Errorf("a follow-up continues %s, want the chosen %s", from, loser)
	}
	if d := r.workspaceLasts(loser); d < 6*day {
		t.Errorf("the chosen files last %v", d)
	}
	if d := r.workspaceLasts(winner); d > day {
		t.Errorf("the replaced winner's files last %v", d)
	}
	if sent := r.deliverAll(); len(sent) != 0 {
		t.Errorf("delivered %v without being asked", sent)
	}

	// Asked for, the comment is written again, as the candidate's delivery.
	if _, err := r.s.ChooseFanoutWinner(ctx, account, run.ID, loser, true); err != nil {
		t.Fatal(err)
	}
	if _, err := r.s.ChooseFanoutWinner(ctx, account, run.ID, loser, true); !errors.Is(err, agents.ErrDelivering) {
		t.Errorf("delivered twice at once: %v", err)
	}
	if sent := r.deliverAll(); len(sent) != 1 || sent[0] != loser+" dear" {
		t.Errorf("delivered %v", sent)
	}
	if _, err := r.s.ChooseFanoutWinner(ctx, account, run.ID, loser, true); err != nil {
		t.Errorf("a delivery that ended cannot be repeated: %v", err)
	}
	r.deliverAll()

	// The first winner again: the choice is taken back.
	got, err = r.s.ChooseFanoutWinner(ctx, account, run.ID, winner, false)
	if err != nil || got.Fanout.ChosenRunID != "" || !strings.Contains(r.result(run.ID), "cheap") || r.continuedBy(run.ID) != winner {
		t.Errorf("taken back: %v %+v", err, got.Fanout)
	}
	if after := runState(t, r.s, run.ID); after.State != run.State || after.OutcomeCode != run.OutcomeCode {
		t.Errorf("the run ended %s %s and is now %s %s", run.State, run.OutcomeCode, after.State, after.OutcomeCode)
	}
}

// A run where none passed keeps its state, and gets the chosen result.
func TestChooseAWinnerWhereNonePassed(t *testing.T) {
	r := newFanoutRig(t)
	ctx := context.Background()
	run := admit(t, r.s, agents.Admission{Fanout: &api.AgentFanout{Count: 2, Checks: []api.AgentTestExpect{{Pointer: "/ok", Equals: []byte(`true`)}}}})
	wrong, broken := r.claim(), r.claim()
	r.finish(wrong, 0, `{"ok":false}`)
	if _, err := r.s.ChooseFanoutWinner(ctx, account, run.ID, wrong.RunID, false); !errors.Is(err, agents.ErrFanoutOpen) {
		t.Errorf("chosen while it runs: %v", err)
	}
	r.finish(broken, 0, "")
	r.advance()
	single := admit(t, r.s, agents.Admission{})
	for name, tc := range map[string]struct {
		run, candidate string
		deliver        bool
		want           error
	}{
		"one that failed":    {run.ID, broken.RunID, false, agents.ErrNotCandidate},
		"another run":        {run.ID, single.ID, false, agents.ErrNotCandidate},
		"not an ID":          {run.ID, "2", false, agents.ErrNotCandidate},
		"of a single run":    {single.ID, wrong.RunID, false, agents.ErrNotFanout},
		"of an unknown run":  {uuid.NewString(), wrong.RunID, false, agents.ErrNotFound},
		"nowhere to deliver": {run.ID, wrong.RunID, true, agents.ErrNoDeliveries},
	} {
		if _, err := r.s.ChooseFanoutWinner(ctx, account, tc.run, tc.candidate, tc.deliver); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
	if got := runState(t, r.s, run.ID); got.Fanout.ChosenRunID != "" {
		t.Errorf("a refused choice stuck: %+v", got.Fanout)
	}
	if _, err := r.s.ChooseFanoutWinner(ctx, uuid.NewString(), run.ID, wrong.RunID, false); !errors.Is(err, agents.ErrNotFound) {
		t.Errorf("another account: %v", err)
	}
	got, err := r.s.ChooseFanoutWinner(ctx, account, run.ID, wrong.RunID, false)
	if err != nil || got.State != agents.StateFailed || got.OutcomeCode != "no_candidate_passed" || got.Fanout.ChosenRunID != wrong.RunID {
		t.Fatalf("%v %+v", err, got)
	}
	if !strings.Contains(r.result(run.ID), "false") {
		t.Errorf("result %s", r.result(run.ID))
	}
}

func TestCancelledFanoutHasNoWinnerToChoose(t *testing.T) {
	r := newFanoutRig(t)
	ctx := context.Background()
	run := admit(t, r.s, agents.Admission{Fanout: &api.AgentFanout{Count: 2}})
	done := r.claim()
	r.finish(done, 0, `{}`)
	if _, err := r.s.CancelRun(ctx, account, run.ID); err != nil {
		t.Fatal(err)
	}
	r.advance()
	if got := runState(t, r.s, run.ID); got.State != agents.StateCancelled {
		r.advance()
	}
	if _, err := r.s.ChooseFanoutWinner(ctx, account, run.ID, done.RunID, false); !errors.Is(err, agents.ErrFanoutOpen) {
		t.Errorf("chosen in a cancelled run: %v", err)
	}
}

// lateSuccess is a fan-out that picked its first candidate while the other
// was ending: that one succeeded although it had been asked to stop.
func (r fanoutRig) lateSuccess() (run agents.Run, winner, late string) {
	r.t.Helper()
	keeper := spec()
	keeper.KeepWorkspace = true
	keeper.Deliveries = []agents.Delivery{{Type: api.AgentDeliveryGitHubComment}}
	version := r.addVersion("triage", keeper)
	run = admit(r.t, r.s, agents.Admission{Version: version.Version, GitHub: pr7, Fanout: &api.AgentFanout{Count: 2, Pick: "first"}})
	first, second := r.claim(), r.claim()
	r.finish(first, 0, `{"comment":"first"}`)
	r.advance()
	r.finish(second, 0, `{"comment":"late"}`)
	r.deliverAll()
	return runState(r.t, r.s, run.ID), first.RunID, second.RunID
}

func TestChooseACandidateThatEndedLate(t *testing.T) {
	r := newFanoutRig(t)
	run, _, late := r.lateSuccess()
	if d := r.workspaceLasts(late); d > 24*time.Hour || d < 23*time.Hour {
		t.Errorf("the late candidate's files last %v, want a day", d)
	}
	if _, err := r.s.ChooseFanoutWinner(context.Background(), account, run.ID, late, true); err != nil {
		t.Fatal(err)
	}
	if sent := r.deliverAll(); len(sent) != 1 || sent[0] != late+" late" {
		t.Errorf("delivered %v, want the late candidate's comment", sent)
	}
	if from := r.continuedBy(run.ID); from != late {
		t.Errorf("a follow-up continues %s, want %s", from, late)
	}
}

// Another choice stops what waits of the earlier one, and is refused while
// that is being sent.
func TestChoosingAgainStopsTheEarlierDelivery(t *testing.T) {
	r := newFanoutRig(t)
	ctx := context.Background()
	run, winner, loser := r.endedFanout()
	choose := func(id string, deliver bool) error {
		_, err := r.s.ChooseFanoutWinner(ctx, account, run.ID, id, deliver)
		return err
	}
	if err := choose(loser, true); err != nil {
		t.Fatal(err)
	}
	if err := choose(winner, false); err != nil {
		t.Fatal(err)
	}
	if sent := r.deliverAll(); len(sent) != 0 {
		t.Errorf("delivered %v of the replaced choice", sent)
	}
	if err := choose(loser, true); err != nil {
		t.Fatal(err)
	}
	claims, _, err := r.s.ClaimDeliveries(ctx, uuid.NewString(), time.Minute, 10)
	if err != nil || len(claims) != 1 {
		t.Fatalf("claimed %v %v", claims, err)
	}
	if err := choose(winner, false); !errors.Is(err, agents.ErrDelivering) {
		t.Errorf("chosen while the other is being sent: %v", err)
	}
	if got := runState(t, r.s, run.ID); got.Fanout.ChosenRunID != loser {
		t.Errorf("a refused choice stuck: %+v", got.Fanout)
	}
}

// A chosen candidate's files are as new as the choice, so newer runs' files
// do not push them out.
func TestChosenFilesOutliveNewerRuns(t *testing.T) {
	r := newFanoutRig(t)
	run, _, loser := r.endedFanout()
	r.exec(`UPDATE agent_run_workspaces SET created_at = created_at - interval '1 hour'`)
	keeper := spec()
	keeper.KeepWorkspace = true
	version := r.addVersion("triage", keeper)
	limit := api.AgentRunWorkspacesKept[api.PlanPro.PlanIndex()]
	for range limit {
		admit(t, r.s, agents.Admission{Version: version.Version})
		r.finish(r.claim(), 0, `{}`)
	}
	if _, err := r.s.ChooseFanoutWinner(context.Background(), account, run.ID, loser, false); err != nil {
		t.Fatal(err)
	}
	if kept := r.kept(); !kept[loser] {
		t.Errorf("choosing the candidate deleted its files; %d kept", len(kept))
	}
	if from := r.continuedBy(run.ID); from != loser {
		t.Errorf("a follow-up continues %s, want %s", from, loser)
	}
}

// The checkpoints of the winner that a person replaced still count toward the
// plan's limit, so newer runs' push them out.
func TestReplacedWinnersCheckpointsStillCount(t *testing.T) {
	r := newFanoutRig(t)
	ctx := context.Background()
	run, winner, loser := r.endedFanout()
	r.checkpoint(winner, time.Hour)
	if _, err := r.s.ChooseFanoutWinner(ctx, account, run.ID, loser, false); err != nil {
		t.Fatal(err)
	}
	for range api.AgentRunWorkspacesKept[api.PlanPro.PlanIndex()] - 1 {
		r.checkpoint(uuid.NewString(), time.Minute)
	}
	admit(t, r.s, agents.Admission{GitHub: pr7})
	c := r.claim()
	if err := r.s.ReserveCheckpoint(ctx, account, c.RunID, c.LeaseToken, agents.SavedCheckpoint{Key: "k/new", SHA256: strings.Repeat("ab", 32), Bytes: 1}); err != nil {
		t.Fatal(err)
	}
	var live bool
	if err := r.pool.QueryRow(ctx, `SELECT expires_at > now() FROM agent_run_checkpoints WHERE run_id = $1`, winner).Scan(&live); err != nil || live {
		t.Errorf("the replaced winner's checkpoints stay beyond the plan's limit: %v", err)
	}
}

func (r fanoutRig) checkpoint(runID string, age time.Duration) {
	r.t.Helper()
	r.exec(`INSERT INTO agent_run_checkpoints (run_id, attempt, step, account_id, status, storage_key, sha256, size_bytes, created_at, expires_at)
		VALUES ($1, 1, 0, $2, 'kept', 'k', repeat('ab', 32), 1, now() - $3::interval, now() + interval '7 days')`, runID, account, age)
}
