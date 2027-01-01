package agents

// ADR-20261225073835 slice 3. A hosted run agent can take a mission's tasks
// as a worker. The control plane claims a task for it, starts one run per
// claim, keeps the claim while the run is alive and settles the task from
// the run's result. A claim without its run is retried under the same
// dedupe key, so a crash between the two starts one run.
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ParticipantAgent is a hosted run agent that takes tasks as a worker.
const ParticipantAgent = "agent"

// MissionWorkerAdd adds a hosted agent as a worker, or changes its settings.
type MissionWorkerAdd struct {
	Agent, Name string
	Labels      []string
	MaxRuns     int
}

// AddMissionWorker lets a hosted agent take the mission's tasks. Its runs
// are billed to the mission's account, so only a person of that account can.
func (s *Store) AddMissionWorker(ctx context.Context, a MissionActor, id string, in MissionWorkerAdd, now time.Time) (MissionParticipant, error) {
	if in.MaxRuns == 0 {
		in.MaxRuns = 1
	}
	if in.MaxRuns < 1 || in.MaxRuns > api.AgentMissionWorkerRunsMax {
		return MissionParticipant{}, fmt.Errorf("%w: max_runs must be between 1 and %d", ErrMissionInput, api.AgentMissionWorkerRunsMax)
	}
	if err := checkLabels(in.Labels); err != nil {
		return MissionParticipant{}, err
	}
	var out MissionParticipant
	a.Profile = ""
	err := s.workOn(ctx, id, a, now, func(t *missionTx) error {
		if !a.Person {
			return ErrMissionPeopleOnly
		}
		// The release that declares a team agreed to its members' bills, so
		// whoever manages the mission may start them again.
		declared := false
		if t.acc.manage {
			var err error
			if declared, err = s.q.AgentMissionTeamDeclares(ctx, t.tx, sqlc.AgentMissionTeamDeclaresParams{MissionID: t.m.ID, Agent: in.Agent}); err != nil {
				return err
			}
		}
		if t.m.AccountID != eventID(a.AccountID) && !declared {
			return fmt.Errorf("%w: only the account that owns the mission can add its hosted agents", ErrMissionManage)
		}
		if _, err := s.q.AgentMissionWorkerAgent(ctx, t.tx, sqlc.AgentMissionWorkerAgentParams{AccountID: t.m.AccountID, Name: in.Agent}); errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%w: agent: this account has no hosted agent named %q", ErrMissionInput, in.Agent)
		} else if err != nil {
			return err
		}
		p, err := t.workerParticipant(ctx, in)
		if err != nil {
			return err
		}
		if err := s.q.UpsertAgentMissionWorker(ctx, t.tx, sqlc.UpsertAgentMissionWorkerParams{ParticipantID: p.ID, MissionID: t.m.ID, AccountID: t.m.AccountID,
			Agent: in.Agent, Labels: nonNil(in.Labels), MaxRuns: int32(in.MaxRuns), At: eventTime(now)}); err != nil {
			return err
		}
		out = t.acc.participant(p)
		out.Agent, out.Labels, out.MaxRuns = in.Agent, nonNil(in.Labels), in.MaxRuns
		return nil
	})
	return out, err
}

// workerParticipant finds the worker by name, or adds it.
func (t *missionTx) workerParticipant(ctx context.Context, in MissionWorkerAdd) (sqlc.AgentMissionParticipant, error) {
	name := in.Name
	if name == "" {
		name = in.Agent
	}
	if !participantName.MatchString(name) {
		return sqlc.AgentMissionParticipant{}, fmt.Errorf("%w: a name is 1-64 lowercase letters, digits, dots, underscores or hyphens", ErrMissionInput)
	}
	if p := t.acc.find(func(p sqlc.AgentMissionParticipant) bool { return p.Name == name && p.Kind == ParticipantAgent }); p != nil {
		return *p, nil
	}
	return t.add(ctx, sqlc.InsertAgentMissionParticipantParams{Name: name, Kind: ParticipantAgent, AccountID: t.m.AccountID, AddedBy: t.acc.self.Name})
}

// withWorkers fills in the settings of the mission's workers.
func (s *Store) withWorkers(ctx context.Context, mission pgtype.UUID, acc *missionAccess, out []MissionParticipant) error {
	if acc.find(func(p sqlc.AgentMissionParticipant) bool { return p.Kind == ParticipantAgent }) == nil {
		return nil
	}
	rows, err := s.q.AgentMissionWorkers(ctx, s.pool, mission)
	if err != nil {
		return err
	}
	for _, w := range rows {
		name := acc.name(w.ParticipantID)
		if i := slices.IndexFunc(out, func(p MissionParticipant) bool { return name != "" && p.Name == name }); i >= 0 {
			out[i].Agent, out[i].Labels, out[i].MaxRuns, out[i].Stopped = w.Agent, w.Labels, int(w.MaxRuns), w.StoppedReason
		}
	}
	return nil
}

// MissionWorker is a hosted agent that may take tasks now.
type MissionWorker struct {
	ID, MissionID, AccountID, Agent string
	Labels                          []string
	MaxRuns                         int
	// Version is the agent version a team started with; 0 runs the released
	// one. AssignedOnly takes no task that is for anyone.
	Version      int
	AssignedOnly bool
}

// DueMissionWorkers leases workers with a task to take or a run to start.
func (s *Store) DueMissionWorkers(ctx context.Context, now time.Time) ([]MissionWorker, error) {
	rows, err := s.q.DueAgentMissionWorkers(ctx, s.pool, sqlc.DueAgentMissionWorkersParams{AsOf: eventTime(now),
		HoldSeconds: api.AgentMissionWorkerHoldSeconds, MaxRows: api.AgentMissionWorkerBatch})
	if err != nil {
		return nil, fmt.Errorf("due mission workers: %w", err)
	}
	out := make([]MissionWorker, 0, len(rows))
	for _, w := range rows {
		out = append(out, MissionWorker{ID: w.ParticipantID.String(), MissionID: w.MissionID.String(), AccountID: w.AccountID.String(),
			Agent: w.Agent, Labels: w.Labels, MaxRuns: int(w.MaxRuns), Version: int(w.AgentVersion), AssignedOnly: w.AssignedOnly})
	}
	return out, nil
}

// PauseMissionWorker sets when a worker may next take tasks. A reason stops
// it until a person adds it again.
func (s *Store) PauseMissionWorker(ctx context.Context, workerID string, until time.Time, reason string) error {
	if utf8.RuneCountInString(reason) > 500 {
		reason = string([]rune(reason)[:500])
	}
	return s.q.SetAgentMissionWorkerAttempt(ctx, s.pool, sqlc.SetAgentMissionWorkerAttemptParams{ParticipantID: eventID(workerID),
		NextAttemptAt: eventTime(until), StoppedReason: strings.ReplaceAll(reason, "\x00", "")})
}

// MissionTaskRun is a claim whose run is to be started.
type MissionTaskRun struct {
	MissionID string
	// MissionTitle is empty when it would be the only untrusted text.
	MissionTitle string
	Claim        int
	Task         MissionTaskDetail
	// Thread is the task's newest messages, oldest first.
	Thread []MissionTaskMessage
	// ContinueRun asked the question this claim has the answer to.
	ContinueRun string
	// Untrusted is whether the run reads text Gregale can't vouch for.
	Untrusted bool
	// BudgetMillicents is what the mission has left.
	BudgetMillicents int64
	// Team is the team that started the mission, if one did, and Members
	// says what each agent a planner may choose does.
	Team    *api.AgentMissionTeam
	Members map[string]string
	// Delivers is what the team sends of its result task's result.
	Delivers []Delivery
	// Checkout and GitHub are the pull request that started the team, if one
	// did.
	Checkout *Checkout
	GitHub   *GitHubTarget
}

// ClaimWorkerTasks claims tasks for a worker while it has room and returns
// every claim of it that has no run yet.
func (s *Store) ClaimWorkerTasks(ctx context.Context, w MissionWorker, now time.Time) ([]MissionTaskRun, error) {
	var out []MissionTaskRun
	err := s.workerTx(ctx, w.MissionID, w.ID, now, func(t *missionTx) error {
		if t.acc.self == nil || missionRow(t.m, now).State != MissionOpen {
			return nil
		}
		if err := t.endStaleClaims(ctx); err != nil {
			return err
		}
		held, err := s.q.AgentMissionTasksClaimedBy(ctx, t.tx, sqlc.AgentMissionTasksClaimedByParams{MissionID: t.m.ID, ParticipantID: t.acc.self.ID})
		if err != nil {
			return err
		}
		for n := len(held); n < w.MaxRuns && !t.m.BudgetReachedAt.Valid; n++ {
			next, err := s.q.NextAgentMissionTask(ctx, t.tx, sqlc.NextAgentMissionTaskParams{MissionID: t.m.ID, Labels: nonNil(w.Labels), ParticipantID: t.acc.self.ID, AssignedOnly: w.AssignedOnly})
			if errors.Is(err, pgx.ErrNoRows) {
				break
			}
			if err != nil {
				return err
			}
			if _, _, err := t.claim(ctx, next.Number, api.AgentMissionWorkerLeaseSeconds*time.Second); err != nil {
				return err
			}
		}
		claims, err := s.q.AgentMissionClaimsWithoutRun(ctx, t.tx, sqlc.AgentMissionClaimsWithoutRunParams{MissionID: t.m.ID, ParticipantID: t.acc.self.ID})
		if err != nil {
			return err
		}
		for _, c := range claims {
			r, err := t.runFor(ctx, c)
			if err != nil {
				return err
			}
			out = append(out, r)
		}
		return nil
	})
	return out, err
}

// runFor gathers what a claim's run is told.
func (t *missionTx) runFor(ctx context.Context, c sqlc.AgentMissionTaskClaim) (MissionTaskRun, error) {
	out := MissionTaskRun{MissionID: t.m.ID.String(), MissionTitle: t.m.Title, Claim: int(c.ClaimNumber),
		BudgetMillicents: max(t.m.BudgetCents*api.MillicentsPerCent-t.m.SpentMillicents, 1)}
	task, err := t.task(ctx, int(c.Number))
	if err != nil {
		return out, err
	}
	if out.Task, err = t.s.taskDetail(ctx, t.tx, &t.acc, task); err != nil {
		return out, err
	}
	rows, err := t.s.q.AgentMissionTaskLatestMessages(ctx, t.tx, sqlc.AgentMissionTaskLatestMessagesParams{MissionID: t.m.ID, Number: c.Number, MaxRows: api.AgentMissionTaskPageSize})
	if err != nil {
		return out, err
	}
	for _, r := range slices.Backward(rows) {
		out.Thread = append(out.Thread, taskMessage(r))
	}
	_, related, err := t.s.related(ctx, t.tx, task)
	if err != nil {
		return out, err
	}
	if err := t.teamFor(ctx, &out); err != nil {
		return out, err
	}
	if out.Team != nil && out.Team.PullRequest != nil {
		pr := out.Team.PullRequest
		out.Checkout = &Checkout{Repository: pr.Repository, Commit: pr.Commit}
		out.GitHub = &GitHubTarget{Repository: pr.Repository, Number: pr.Number}
	}
	if out.Untrusted, err = t.s.q.AgentMissionTaskTaint(ctx, t.tx, sqlc.AgentMissionTaskTaintParams{MissionID: t.m.ID, Number: c.Number, Needs: slices.Concat([]int32{}, task.Needs, related)}); err != nil {
		return out, err
	}
	// An agent may have written the mission's title. It is worth less than a
	// trusted run, so only a run that is untrusted anyway reads it.
	if !out.Untrusted && (t.m.StartedKey.Valid || t.m.RootEndpoint.Valid) {
		out.MissionTitle = ""
	}
	asked, err := t.s.q.AgentMissionBlockedRun(ctx, t.tx, sqlc.AgentMissionBlockedRunParams{MissionID: t.m.ID, Number: c.Number, ClaimNumber: c.ClaimNumber, ParticipantID: c.ParticipantID})
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	if err == nil {
		out.ContinueRun = asked.String()
	}
	return out, nil
}

// workerTx is one write by the control plane for a worker. It holds the
// mission's row lock and acts as the worker's participant, which is nil
// once someone removed it.
func (s *Store) workerTx(ctx context.Context, missionID, workerID string, now time.Time, fn func(*missionTx) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		m, err := s.q.LockAgentMission(ctx, tx, eventID(missionID))
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		parts, err := s.q.AgentMissionParticipants(ctx, tx, m.ID)
		if err != nil {
			return err
		}
		t := &missionTx{s: s, tx: tx, m: m, now: now, acc: missionAccess{parts: parts}}
		t.acc.self = t.acc.find(func(p sqlc.AgentMissionParticipant) bool { return p.ID == eventID(workerID) })
		return fn(t)
	})
}

// MissionTaskLink ties a run to the claim it works on. Budget lowers the
// run's own model budget.
type MissionTaskLink struct {
	MissionID        string
	Task, Claim      int
	BudgetMillicents int64
	// Team is whether a team started the mission. Its runs deliver nothing.
	Team bool
}

// linkMissionTask records the run on its claim in the admitting transaction.
// A claim that ended meanwhile admits nothing.
func (s *Store) linkMissionTask(ctx context.Context, tx pgx.Tx, a Admission, runID string) error {
	l := a.MissionTask
	if l == nil {
		return nil
	}
	n, err := s.q.LinkAgentMissionTaskRun(ctx, tx, sqlc.LinkAgentMissionTaskRunParams{RunID: eventID(runID),
		BudgetMillicents: pgtype.Int8{Int64: max(l.BudgetMillicents, 1), Valid: true}, MissionID: eventID(l.MissionID), Number: int32(l.Task), ClaimNumber: int32(l.Claim)})
	if err != nil {
		return fmt.Errorf("link mission task: %w", err)
	}
	if n == 0 {
		return ErrTaskClaimLost
	}
	return nil
}

// ReleaseWorkerTask gives back a claim whose run could not be started. It
// uses no attempt.
func (s *Store) ReleaseWorkerTask(ctx context.Context, w MissionWorker, task, claim int, why string, now time.Time) error {
	return s.workerTx(ctx, w.MissionID, w.ID, now, func(t *missionTx) error {
		r, live, err := t.liveClaim(ctx, task, claim)
		if err != nil || !live {
			return err
		}
		return t.endClaim(ctx, r, "released", taskChange{state: TaskReady, body: clipMessage("released. " + why), by: t.acc.self})
	})
}

// liveClaim reads a task and reports whether the worker still holds it
// under this claim.
func (t *missionTx) liveClaim(ctx context.Context, number, claim int) (sqlc.AgentMissionTask, bool, error) {
	r, err := t.task(ctx, number)
	return r, err == nil && t.acc.self != nil && missionRow(t.m, t.now).State == MissionOpen &&
		r.State == TaskClaimed && r.ClaimedBy == t.acc.self.ID && int(r.ClaimNumber) == claim, err
}

// OpenTaskRun is a claim's run that needs attention: it ended, its claim
// ended, or the claim's lease runs out soon.
type OpenTaskRun struct {
	MissionID, WorkerID, RunID, AccountID string
	Task, Claim                           int
	State, OutcomeCode, OutcomeMessage    string
	// MissionRefusal is why the gateway refused the run's latest model call,
	// when a mission refused it.
	MissionRefusal string
	// ClaimEnded is whether the task was taken back while the run was going.
	ClaimEnded bool
	// FilesLeft names output files that could not be put on the task.
	FilesLeft []string
}

// stoppedByMission reports a run that ended after its own mission refused its
// latest model call. A harness may exit 0 after that. A run that ran out of
// memory or that Gregale lost ended for its own reason.
func (r OpenTaskRun) stoppedByMission() bool {
	return (r.MissionRefusal == api.CodeAgentMissionBudgetReached || r.MissionRefusal == api.CodeAgentMissionClosed) &&
		(r.State == StateSucceeded || r.OutcomeCode == api.AgentOutcomeBudgetExhausted || r.OutcomeCode == api.AgentOutcomeMissionClosed)
}

// Finished reports whether the run ended.
func (r OpenTaskRun) Finished() bool { return terminalState(r.State) }

// OpenTaskRuns lists runs that need attention.
func (s *Store) OpenTaskRuns(ctx context.Context, now time.Time) ([]OpenTaskRun, error) {
	rows, err := s.q.OpenAgentMissionTaskRuns(ctx, s.pool, sqlc.OpenAgentMissionTaskRunsParams{
		RenewBefore: eventTime(now.Add(api.AgentMissionWorkerLeaseSeconds * time.Second * 2 / 3)), MaxRows: api.AgentMissionWorkerRunBatch})
	if err != nil {
		return nil, fmt.Errorf("open mission task runs: %w", err)
	}
	out := make([]OpenTaskRun, 0, len(rows))
	for _, r := range rows {
		out = append(out, OpenTaskRun{MissionID: r.MissionID.String(), WorkerID: r.ParticipantID.String(), RunID: r.RunID.String(), AccountID: r.AccountID.String(),
			Task: int(r.Number), Claim: int(r.ClaimNumber), State: r.State, OutcomeCode: r.OutcomeCode, OutcomeMessage: r.OutcomeMessage, MissionRefusal: r.MissionRefusal, ClaimEnded: r.Ended})
	}
	return out, nil
}

// CloseTaskRun records that a claim's run needs no more attention.
func (s *Store) CloseTaskRun(ctx context.Context, runID string) error {
	return s.q.CloseAgentMissionTaskRun(ctx, s.pool, eventID(runID))
}

// RenewTaskRun keeps the claim of a run that is still going.
func (s *Store) RenewTaskRun(ctx context.Context, r OpenTaskRun, now time.Time) error {
	return s.workerTx(ctx, r.MissionID, r.WorkerID, now, func(t *missionTx) error {
		task, live, err := t.liveClaim(ctx, r.Task, r.Claim)
		if err != nil || !live {
			return err
		}
		_, err = s.q.RenewAgentMissionTask(ctx, t.tx, sqlc.RenewAgentMissionTaskParams{MissionID: t.m.ID, Number: task.Number,
			LeaseUntil: eventTime(now.Add(api.AgentMissionWorkerLeaseSeconds * time.Second)), AsOf: eventTime(now)})
		return err
	})
}

// SettleTaskRun settles the task of a finished run. A result that asks for
// input blocks the task; a failed run or a result that breaks the task's
// schema uses an attempt, unless the mission stopped the run's model calls:
// then the task goes back to ready.
func (s *Store) SettleTaskRun(ctx context.Context, r OpenTaskRun, result json.RawMessage, now time.Time) error {
	return s.workerTx(ctx, r.MissionID, r.WorkerID, now, func(t *missionTx) error {
		if err := s.q.CloseAgentMissionTaskRun(ctx, t.tx, eventID(r.RunID)); err != nil {
			return err
		}
		task, live, err := t.liveClaim(ctx, r.Task, r.Claim)
		if err != nil || !live {
			return err
		}
		lost := func(why string) error {
			if r.stoppedByMission() {
				// The mission's money ran out, not the task's tries. No worker
				// claims it again until a person raises the budget.
				return t.endClaim(ctx, task, "released", taskChange{state: TaskReady, by: t.acc.self,
					body: "released. The mission stopped the model calls of run " + r.RunID})
			}
			c := t.lostAttempt(task, clipMessage(why))
			c.by = t.acc.self
			return t.endClaim(ctx, task, "failed", c)
		}
		if r.State != StateSucceeded {
			return lost("run " + r.RunID + " ended " + strings.TrimSpace(r.State+". "+r.OutcomeMessage))
		}
		if len(r.FilesLeft) > 0 {
			_, err := t.message(ctx, task.Number, TaskComment, "", clipMessage("not attached: "+strings.Join(r.FilesLeft, ", ")), t.acc.self)
			if full := (*LimitError)(nil); err != nil && !errors.As(err, &full) {
				return err
			}
		}
		if question := neededInput(result); question != "" {
			return t.endClaim(ctx, task, "blocked", taskChange{state: TaskBlocked, kind: TaskQuestion, body: clipMessage(question), by: t.acc.self})
		}
		in := TaskChangeRequest{Number: r.Task, Action: TaskDoComplete, Result: result}
		if len(result) == 0 {
			if r.stoppedByMission() {
				return lost("")
			}
			in.Text = "run " + r.RunID + " succeeded without a result.json"
		}
		if err := in.check(); err != nil {
			return lost(fmt.Sprintf("result.json of run %s: %v", r.RunID, err))
		}
		err = t.complete(ctx, task, in)
		if mismatch := (*TaskResultError)(nil); errors.As(err, &mismatch) {
			return lost(fmt.Sprintf("run %s: %v", r.RunID, mismatch))
		}
		return err
	})
}

// neededInput is the question of a result.json that asks for input.
func neededInput(result json.RawMessage) string {
	var ask struct {
		NeedsInput string `json:"needs_input"`
	}
	if json.Unmarshal(result, &ask) != nil {
		return ""
	}
	return strings.TrimSpace(ask.NeedsInput)
}

// clipMessage makes text a task message can hold. A little room is left for
// the attempt count.
func clipMessage(text string) string {
	text = strings.ToValidUTF8(strings.ReplaceAll(text, "\x00", ""), "")
	if limit := api.AgentMissionTaskMessageMaxChars - 100; utf8.RuneCountInString(text) > limit {
		text = string([]rune(text)[:limit])
	}
	return text
}
