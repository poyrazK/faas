package agents

// ADR-20261229103500 §5: what a team's tasks add to a mission. A planner's
// result adds tasks, and a check's result sends the work it checked back
// for a limited number of rounds before it asks a person.
import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agenttests"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// teamTask is what a team sets on a task besides MissionTaskInput.
type teamTask struct {
	addedBy    int32
	needsPlans []int32
	plan       *api.AgentTaskPlan
	reviews    int32
	approve    *api.AgentTestExpect
	maxRounds  int
}

func (x teamTask) set(p *sqlc.InsertAgentMissionTaskParams) (err error) {
	p.AddedByTask, p.Reviews = optInt(int(x.addedBy)), optInt(int(x.reviews))
	p.NeedsPlans, p.MaxRounds = nonNilInts(x.needsPlans), int32(x.maxRounds)
	if x.plan != nil {
		if p.Plan, err = json.Marshal(x.plan); err != nil {
			return err
		}
	}
	if x.approve != nil {
		p.Approve, err = json.Marshal(x.approve)
	}
	return err
}

// teamFields fills in what a team set on a task.
func teamFields(t *MissionTask, r sqlc.AgentMissionTask) {
	t.AddedBy, t.Reviews = int(r.AddedByTask.Int32), int(r.Reviews.Int32)
	t.MaxRounds, t.Round = int(r.MaxRounds), int(r.Round)
	for _, n := range r.NeedsPlans {
		t.NeedsPlans = append(t.NeedsPlans, int(n))
	}
	// The platform wrote both columns. One it can't read shows as absent.
	if len(r.Plan) > 0 {
		_ = json.Unmarshal(r.Plan, &t.Plan)
	}
	if len(r.Approve) > 0 {
		_ = json.Unmarshal(r.Approve, &t.Approve)
	}
}

// awaitsDecision is a check that used up its rounds and asked a person.
func awaitsDecision(r sqlc.AgentMissionTask) bool {
	return r.Reviews.Valid && r.State == TaskBlocked && r.Round > r.MaxRounds
}

// addPlanned creates the tasks a planner's result lists. What is wrong with
// them is a TaskResultError, so the planner can fix it.
func (t *missionTx) addPlanned(ctx context.Context, r sqlc.AgentMissionTask, result json.RawMessage) error {
	bad := func(format string, args ...any) error {
		return &TaskResultError{Detail: fmt.Sprintf(format, args...)}
	}
	var plan api.AgentTaskPlan
	if err := json.Unmarshal(r.Plan, &plan); err != nil {
		return fmt.Errorf("decode the task's plan: %w", err)
	}
	var out struct {
		Tasks *[]api.AgentPlannedTask `json:"tasks"`
	}
	if err := json.Unmarshal(result, &out); err != nil || out.Tasks == nil {
		return bad(`a plan is {"tasks": [{"key", "title", "brief", "agent", "needs"}]}`)
	}
	if len(*out.Tasks) > plan.MaxTasks {
		return bad("the plan has %d tasks; at most %d are allowed", len(*out.Tasks), plan.MaxTasks)
	}
	in := make([]MissionTaskInput, 0, len(*out.Tasks))
	for i, p := range *out.Tasks {
		if !slices.Contains(plan.Agents, p.Agent) {
			return bad("task %d: agent must be one of %s", i+1, strings.Join(plan.Agents, ", "))
		}
		if t.acc.find(func(o sqlc.AgentMissionParticipant) bool { return o.Name == p.Agent }) == nil {
			return bad("task %d: %s no longer takes part in this mission", i+1, p.Agent)
		}
		in = append(in, MissionTaskInput{Key: p.Key, Title: p.Title, Brief: p.Brief, Needs: p.Needs, Assignee: p.Agent})
	}
	keys, err := planKeys(in)
	if err != nil {
		return bad("%v", err)
	}
	for i, p := range in {
		for _, need := range p.Needs {
			if _, ok := keys[need]; !ok {
				return bad("task %d: needs: %q is not the key of a task in this plan", i+1, need)
			}
		}
	}
	// The plan's own limit is small, so it doesn't count as a burst of work.
	c, err := t.s.q.AgentMissionWorkCounts(ctx, t.tx, sqlc.AgentMissionWorkCountsParams{MissionID: t.m.ID, RecentSince: eventTime(t.now)})
	if err != nil {
		return err
	}
	if int(c.Units)+len(in) > int(t.m.MaxJobs) {
		return bad("the mission may have %d tasks and jobs; %d are left", t.m.MaxJobs, max(t.m.MaxJobs-c.Units, 0))
	}
	first := t.m.Tasks + 1
	for i, item := range in {
		// Everything a plan can get wrong is refused above: a TaskResultError
		// here would keep the tasks created so far.
		if _, err := t.create(ctx, item, first, keys, teamTask{addedBy: r.Number}); err != nil {
			return fmt.Errorf("create planned task %d: %w", i+1, err)
		}
	}
	t.m.Tasks += int32(len(in))
	return nil
}

// approved reports whether a check's result meets what the team asked for.
func approved(r sqlc.AgentMissionTask, result json.RawMessage) (bool, error) {
	var want api.AgentTestExpect
	if err := json.Unmarshal(r.Approve, &want); err != nil {
		return false, fmt.Errorf("decode the task's approve: %w", err)
	}
	return len(agenttests.Evaluate([]api.AgentTestExpect{want}, result)) == 0, nil
}

// settleCheck ends a check's claim. It answers false when the work is
// approved, and the check is done as any other task.
func (t *missionTx) settleCheck(ctx context.Context, r sqlc.AgentMissionTask, result json.RawMessage, said string) (bool, error) {
	// No verdict is a failed check, not rejected work.
	if len(result) == 0 {
		return false, &TaskResultError{Detail: "a check needs a result that says whether the work is approved"}
	}
	work, err := t.task(ctx, int(r.Reviews.Int32))
	if err != nil {
		return false, err
	}
	if work.State != TaskDone {
		return true, t.endClaim(ctx, r, "done", taskChange{state: TaskWaiting, reopen: true, by: t.acc.self,
			body: fmt.Sprintf("#%d was opened again during this check", work.Number)})
	}
	if ok, err := approved(r, result); err != nil || ok {
		return false, err
	}
	if r.Round >= r.MaxRounds {
		if err := t.setRound(ctx, r.Number, r.MaxRounds+1); err != nil {
			return true, err
		}
		question := fmt.Sprintf("#%d was sent back %d times and is not approved yet. Answer to send it back once more with your answer, or accept the work as it is. The last check: %s",
			work.Number, r.Round, said)
		return true, t.endClaim(ctx, r, "done", taskChange{state: TaskBlocked, kind: TaskQuestion, body: clipMessage(question), by: t.acc.self})
	}
	if err := t.setRound(ctx, r.Number, r.Round+1); err != nil {
		return true, err
	}
	round := fmt.Sprintf("(round %d of %d): ", r.Round+1, r.MaxRounds)
	if err := t.endClaim(ctx, r, "done", taskChange{state: TaskWaiting, reopen: true, kind: TaskResult, by: t.acc.self,
		body: clipMessage(fmt.Sprintf("sent #%d back %s%s", work.Number, round, said))}); err != nil {
		return true, err
	}
	return true, t.sendBack(ctx, work.Number, fmt.Sprintf("#%d sent this back %s%s", r.Number, round, said))
}

func (t *missionTx) sendBack(ctx context.Context, number int32, why string) error {
	_, err := t.setState(ctx, number, taskChange{state: TaskReady, reopen: true, body: clipMessage(why), by: t.acc.self})
	return err
}

func (t *missionTx) setRound(ctx context.Context, number, round int32) error {
	return t.s.q.SetAgentMissionTaskRound(ctx, t.tx, sqlc.SetAgentMissionTaskRoundParams{Round: round, MissionID: t.m.ID, Number: number})
}

// decides reports whether a person decides, and not an agent that acts under
// a profile of that person's login.
func (t *missionTx) decides() bool { return t.a.Person && t.a.Profile == "" }

// checkedWork is the work a check that waits for a decision is about. It must
// still be done.
func (t *missionTx) checkedWork(ctx context.Context, r sqlc.AgentMissionTask) (sqlc.AgentMissionTask, error) {
	work, err := t.task(ctx, int(r.Reviews.Int32))
	if err == nil && work.State != TaskDone {
		err = fmt.Errorf("%w: #%d is %s, not done", ErrTaskState, work.Number, work.State)
	}
	return work, err
}

// recheck prepares the check of a task that is opened again, so new work is
// never taken on an old verdict. A check that used up its rounds gets one
// more, because its next question is not that decision. Withdrawing a decision
// buys a round too, so only a person can.
func (t *missionTx) recheck(ctx context.Context, r sqlc.AgentMissionTask) error {
	if r.Reviews.Valid {
		return t.setRound(ctx, r.Number, min(r.Round, r.MaxRounds))
	}
	check, err := t.s.q.AgentMissionTaskCheck(ctx, t.tx, sqlc.AgentMissionTaskCheckParams{MissionID: t.m.ID, Number: optInt(int(r.Number))})
	if noRows(err) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read the task's check: %w", err)
	}
	if awaitsDecision(check) && !t.decides() {
		return ErrMissionPeopleOnly
	}
	if check.State == TaskWaiting || check.State == TaskCancelled {
		return nil
	}
	if err := t.setRound(ctx, check.Number, min(check.Round, check.MaxRounds)); err != nil {
		return err
	}
	c := taskChange{state: TaskWaiting, reopen: true, body: fmt.Sprintf("#%d was opened again", r.Number), by: t.acc.self}
	if check.State == TaskClaimed {
		// Its holder read the work as it was.
		return t.endClaim(ctx, check, "released", c)
	}
	_, err = t.setState(ctx, check.Number, c)
	return err
}

// answerCheck sends the work back once more with a person's answer.
func (t *missionTx) answerCheck(ctx context.Context, r sqlc.AgentMissionTask, answer string) error {
	work, err := t.checkedWork(ctx, r)
	if err != nil {
		return err
	}
	if err := t.setRound(ctx, r.Number, r.MaxRounds); err != nil {
		return err
	}
	if _, err := t.setState(ctx, r.Number, taskChange{state: TaskWaiting, reopen: true, kind: TaskAnswer, body: answer, by: t.acc.self}); err != nil {
		return err
	}
	return t.sendBack(ctx, work.Number, fmt.Sprintf("%s sent this back: %s", t.acc.self.Name, answer))
}

// finishTeam finishes a team's mission once nothing is left to do.
func (t *missionTx) finishTeam(ctx context.Context) error {
	done, err := t.s.q.AgentMissionTeamFinished(ctx, t.tx, t.m.ID)
	if err != nil || !done {
		return err
	}
	if t.m, err = t.s.closeMission(ctx, t.tx, t.m, MissionFinished, t.now); err != nil {
		return err
	}
	return t.s.deliverTeam(ctx, t.tx, t.m.ID)
}

// related lists the tasks r reads from besides its needs. Needed are the
// ones it waits for.
func (s *Store) related(ctx context.Context, db sqlc.DBTX, r sqlc.AgentMissionTask) (needed, all []int32, err error) {
	rows, err := s.q.AgentMissionRelatedTasks(ctx, db, sqlc.AgentMissionRelatedTasksParams{MissionID: r.MissionID, Number: r.Number})
	if err != nil {
		return nil, nil, fmt.Errorf("read related tasks: %w", err)
	}
	for _, o := range rows {
		if slices.Contains(r.Needs, o.Number) {
			continue
		}
		if all = append(all, o.Number); o.Needed {
			needed = append(needed, o.Number)
		}
	}
	return needed, all, nil
}

// teamOf reads the team that started a mission; nil for any other mission.
func (s *Store) teamOf(ctx context.Context, db sqlc.DBTX, mission pgtype.UUID) (*api.AgentMissionTeam, error) {
	r, err := s.q.AgentMissionTeam(ctx, db, mission)
	if noRows(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the mission's team: %w", err)
	}
	out := &api.AgentMissionTeam{App: r.App, Name: r.Name, Version: int(r.Version), Inputs: r.Inputs, ResultTask: int(r.ResultTask),
		Trigger: api.AgentTeamTriggerKind(r.Trigger.String)}
	if r.GithubRepository.Valid {
		out.PullRequest = &api.AgentTeamPullRequest{Repository: r.GithubRepository.String, Number: r.GithubNumber.Int64, Commit: r.CheckoutCommit.String}
	}
	task, err := s.q.AgentMissionTask(ctx, db, sqlc.AgentMissionTaskParams{MissionID: mission, Number: r.ResultTask})
	if err != nil {
		return nil, fmt.Errorf("read the team's result: %w", err)
	}
	if task.State == TaskDone {
		out.Result = task.Result
	}
	out.Deliveries, err = s.teamDeliveries(ctx, db, r)
	return out, err
}

func sameJSON(a, b json.RawMessage) bool {
	var x, y any
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	p, err1 := json.Marshal(x)
	q, err2 := json.Marshal(y)
	return err1 == nil && err2 == nil && bytes.Equal(p, q)
}

// reopenable refuses to plan twice: the first plan's tasks would stay.
func (t *missionTx) reopenable(ctx context.Context, r sqlc.AgentMissionTask) error {
	if len(r.Plan) == 0 {
		return nil
	}
	n, err := t.s.q.CountAgentMissionTasksAddedBy(ctx, t.tx, sqlc.CountAgentMissionTasksAddedByParams{MissionID: t.m.ID, AddedByTask: optInt(int(r.Number))})
	if err == nil && n > 0 {
		return fmt.Errorf("%w: #%d already added %d tasks; change those instead", ErrTaskState, r.Number, n)
	}
	return err
}

// teamFor adds what a team's run is told about its team.
func (t *missionTx) teamFor(ctx context.Context, out *MissionTaskRun) (err error) {
	if out.Team, err = t.s.teamOf(ctx, t.tx, t.m.ID); err != nil {
		return err
	}
	if out.Team != nil {
		d, err := t.s.teamDelivery(ctx, t.tx, t.m.ID)
		if err != nil {
			return err
		}
		for _, delivery := range d.declared {
			if out.Task.Number == out.Team.ResultTask && !d.needsMissingPullRequest(delivery) {
				out.Delivers = append(out.Delivers, delivery)
			}
		}
	}
	if out.Task.Plan == nil {
		return nil
	}
	out.Members = make(map[string]string, len(out.Task.Plan.Agents))
	for _, name := range out.Task.Plan.Agents {
		// An agent of this account may have the name of an outside role.
		if p := t.acc.find(func(p sqlc.AgentMissionParticipant) bool { return p.Name == name }); p != nil && p.Kind != ParticipantAgent {
			out.Members[name] = "an agent that runs elsewhere"
			continue
		}
		agent, err := t.s.activeAgent(ctx, t.tx, t.m.AccountID.String(), name)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return err
		}
		out.Members[name] = agent.Description
	}
	return nil
}
