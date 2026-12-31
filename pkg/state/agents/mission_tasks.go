package agents

// ADR-20261225073835 slice 1. A mission's tasks. A participant claims a
// ready task for a lease and settles it with the token the claim returned.
// Every write holds the mission's row lock, so two claimers never get the
// same task and message numbers have no gaps.
import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/executionworkflow"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Task states.
const (
	TaskWaiting   = "waiting"
	TaskReady     = "ready"
	TaskClaimed   = "claimed"
	TaskBlocked   = "blocked"
	TaskDone      = "done"
	TaskFailed    = "failed"
	TaskCancelled = "cancelled"
)

// Kinds of task messages.
const (
	TaskComment  = "comment"
	TaskProgress = "progress"
	TaskQuestion = "question"
	TaskAnswer   = "answer"
	TaskResult   = "result"
	TaskState    = "state"
)

var (
	// ErrTaskClaimLost refuses a holder whose lease ended or whose task
	// someone else holds now.
	ErrTaskClaimLost = errors.New("you no longer hold this task: its lease ended, it was taken back, or the claim token is wrong")
	// ErrTaskState refuses a change the task's state does not allow.
	ErrTaskState = errors.New("the task's state does not allow this")
	// ErrTaskNotYours refuses a change kept for the task's creator and people.
	ErrTaskNotYours = errors.New("only a person or the task's creator can do this")
)

// TaskResultError is a result that does not match the task's schema, or
// output files the task still needs. The claim is kept, so the holder can fix
// it.
type TaskResultError struct {
	Detail  string
	Missing []string
}

func (e *TaskResultError) Error() string {
	if len(e.Missing) > 0 {
		return "the task needs these files before it can be completed: " + strings.Join(e.Missing, ", ")
	}
	return "the result does not match the task's schema: " + e.Detail
}

// MissionTaskInput is one task to create. Needs name tasks by number, or by
// Key within the same call.
type MissionTaskInput struct {
	Key, Title, Brief string
	Labels, Needs     []string
	Assignee          string
	ResultSchema      json.RawMessage
	OutputFiles       []string
}

// The records are the API's own types: readers of a mission get all of it.
type (
	MissionTask        = api.AgentMissionTask
	MissionTaskMessage = api.AgentMissionTaskMessage
	MissionTaskClaim   = api.AgentMissionTaskClaim
	MissionTaskDetail  = api.AgentMissionTaskDetail
	MissionTaskHold    = api.AgentMissionTaskHold
	MissionFile        = api.AgentMissionFile
	MissionFeedItem    = api.AgentMissionFeedItem
)

func (a *missionAccess) task(r sqlc.AgentMissionTask) MissionTask {
	t := MissionTask{Number: int(r.Number), Title: r.Title, Brief: r.Brief, Labels: r.Labels, Needs: make([]int, len(r.Needs)),
		Assignee: a.name(r.AssigneeID), ResultSchema: r.ResultSchema, OutputFiles: r.OutputFiles, State: r.State, CreatedBy: r.CreatedByName,
		CreatedAt: r.CreatedAt.Time.UTC(), UpdatedAt: r.UpdatedAt.Time.UTC(), Attempts: int(r.Attempts), ClaimNumber: int(r.ClaimNumber),
		ClaimedBy: a.name(r.ClaimedBy), Result: r.Result}
	for i, n := range r.Needs {
		t.Needs[i] = int(n)
	}
	if r.LeaseUntil.Valid {
		t.LeaseUntil = r.LeaseUntil.Time.UTC()
	}
	if r.FinishedAt.Valid {
		t.FinishedAt = r.FinishedAt.Time.UTC()
	}
	teamFields(&t, r)
	return t
}

func taskMessage(r sqlc.AgentMissionTaskMessage) MissionTaskMessage {
	return MissionTaskMessage{Seq: r.Seq, Task: int(r.Number), Kind: r.Kind, State: r.State, Author: r.Author, AuthorKind: r.AuthorKind,
		Body: r.Body, At: r.CreatedAt.Time.UTC(), Redacted: r.RedactedAt.Valid}
}

func (s *Store) taskDetail(ctx context.Context, db sqlc.DBTX, acc *missionAccess, r sqlc.AgentMissionTask) (MissionTaskDetail, error) {
	out := MissionTaskDetail{AgentMissionTask: acc.task(r), Claims: []MissionTaskClaim{}, NeedResults: []MissionTask{}}
	claims, err := s.q.AgentMissionTaskClaims(ctx, db, sqlc.AgentMissionTaskClaimsParams{MissionID: r.MissionID, Number: r.Number})
	if err != nil {
		return out, err
	}
	for _, c := range claims {
		v := MissionTaskClaim{Number: int(c.ClaimNumber), Participant: c.Participant, ClaimedAt: c.ClaimedAt.Time.UTC(), Outcome: c.Outcome}
		if c.RunID.Valid {
			v.RunID = c.RunID.String()
		}
		if c.EndedAt.Valid {
			v.EndedAt = c.EndedAt.Time.UTC()
		}
		if c.ReportedMillicents.Valid {
			v.ReportedMillicents = &c.ReportedMillicents.Int64
		}
		out.Claims = append(out.Claims, v)
	}
	needed, related, err := s.related(ctx, db, r)
	if err != nil {
		return out, err
	}
	for _, n := range slices.Concat(r.Needs, needed) {
		need, err := s.q.AgentMissionTask(ctx, db, sqlc.AgentMissionTaskParams{MissionID: r.MissionID, Number: n})
		if err != nil {
			return out, err
		}
		v := acc.task(need)
		v.Brief, v.ResultSchema = "", nil
		out.NeedResults = append(out.NeedResults, v)
	}
	out.Files, err = s.missionFiles(ctx, db, r.MissionID, slices.Concat([]int32{r.Number}, r.Needs, related))
	return out, err
}

// message appends to a task's thread. By nobody means the platform.
func (t *missionTx) message(ctx context.Context, number int32, kind, state, body string, by *sqlc.AgentMissionParticipant) (MissionTaskMessage, error) {
	// A message that moves the task is always recorded, so held work can
	// finish and a question can be asked and answered.
	counted := state == ""
	if posts := t.m.Posts + t.m.TaskPosts; counted && posts >= api.AgentMissionPostsMax {
		return MissionTaskMessage{}, &LimitError{Limit: "AgentMissionPostsMax", Max: api.AgentMissionPostsMax, Observed: int(posts) + 1}
	}
	p := sqlc.InsertAgentMissionTaskMessageParams{MissionID: t.m.ID, Number: number, Kind: kind, State: state, Author: "gregale",
		AuthorKind: "platform", Body: body, CreatedAt: eventTime(t.now)}
	if by != nil {
		p.AuthorID, p.Author, p.AuthorKind = by.ID, by.Name, by.Kind
	}
	r, err := t.s.q.InsertAgentMissionTaskMessage(ctx, t.tx, p)
	if err == nil && counted {
		t.m.TaskPosts++
	}
	if err == nil && state != "" {
		err = t.changed(ctx, number, state, r.Seq)
	}
	return taskMessage(r), err
}

// taskChange moves a task to a state other than claimed, with one message.
type taskChange struct {
	state, kind, body string
	by                *sqlc.AgentMissionParticipant
	usedAttempts      int32
	reopen            bool
	result            json.RawMessage
}

func (t *missionTx) setState(ctx context.Context, number int32, c taskChange) (sqlc.AgentMissionTask, error) {
	r, err := t.s.q.SetAgentMissionTaskState(ctx, t.tx, sqlc.SetAgentMissionTaskStateParams{MissionID: t.m.ID, Number: number, State: c.state,
		Reopen: c.reopen, UsedAttempts: c.usedAttempts, Result: c.result, AsOf: eventTime(t.now)})
	if err != nil {
		return r, err
	}
	if c.kind == "" {
		c.kind = TaskState
	}
	if _, err := t.message(ctx, number, c.kind, c.state, c.body, c.by); err != nil {
		return r, err
	}
	switch c.state {
	case TaskDone:
		if err := t.readyDependents(ctx, r); err != nil {
			return r, err
		}
	case TaskCancelled:
	default:
		return r, nil
	}
	return r, t.finishTeam(ctx)
}

func (t *missionTx) readyDependents(ctx context.Context, r sqlc.AgentMissionTask) error {
	ready, err := t.s.q.ReadyAgentMissionDependents(ctx, t.tx, sqlc.ReadyAgentMissionDependentsParams{MissionID: t.m.ID, Number: r.Number, AddedByTask: r.AddedByTask.Int32})
	if err != nil {
		return err
	}
	for _, d := range ready {
		if _, err := t.setState(ctx, d.Number, taskChange{state: TaskReady, body: fmt.Sprintf("#%d is done", r.Number)}); err != nil {
			return err
		}
	}
	return nil
}

func (t *missionTx) endClaim(ctx context.Context, task sqlc.AgentMissionTask, outcome string, c taskChange) error {
	if err := t.s.q.EndAgentMissionTaskClaim(ctx, t.tx, sqlc.EndAgentMissionTaskClaimParams{MissionID: t.m.ID, Number: task.Number,
		ClaimNumber: task.ClaimNumber, Outcome: outcome, AsOf: eventTime(t.now)}); err != nil {
		return err
	}
	_, err := t.setState(ctx, task.Number, c)
	return err
}

// endStaleClaims ends the mission's claims whose lease ran out or whose
// holder may no longer take part. Only a lapsed lease uses an attempt.
func (t *missionTx) endStaleClaims(ctx context.Context) error {
	rows, err := t.s.q.AgentMissionStaleTaskClaims(ctx, t.tx, sqlc.AgentMissionStaleTaskClaimsParams{MissionID: t.m.ID, AsOf: eventTime(t.now)})
	if err != nil {
		return err
	}
	for _, r := range rows {
		task, c, outcome := r.AgentMissionTask, taskChange{state: TaskReady, body: "the holder may no longer work on this mission"}, "removed"
		if r.Lapsed {
			outcome, c = "expired", t.lostAttempt(task, "the lease ended")
		}
		if err := t.endClaim(ctx, task, outcome, c); err != nil {
			return err
		}
	}
	return nil
}

// lostAttempt returns a task to the others, or fails it after its last
// attempt.
func (t *missionTx) lostAttempt(task sqlc.AgentMissionTask, why string) taskChange {
	used := task.Attempts + 1
	c := taskChange{state: TaskReady, usedAttempts: 1, body: fmt.Sprintf("%s (attempt %d of %d)", why, used, api.AgentMissionTaskAttempts)}
	if used >= api.AgentMissionTaskAttempts {
		c.state = TaskFailed
	}
	return c
}

// sweepMissionTasks ends stale claims of every mission, so a task whose
// worker died is ready again without waiting for the next write.
func (s *Store) sweepMissionTasks(ctx context.Context, now time.Time) error {
	due, err := s.q.DueAgentMissionTaskClaims(ctx, s.pool, eventTime(now))
	if err != nil {
		return fmt.Errorf("due mission task claims: %w", err)
	}
	for _, id := range due {
		if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			m, err := s.q.LockAgentMission(ctx, tx, id)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			return (&missionTx{s: s, tx: tx, m: m, now: now}).endStaleClaims(ctx)
		}); err != nil {
			return fmt.Errorf("end stale mission task claims: %w", err)
		}
	}
	return nil
}

// refuse is a mission limit that refused a task.
func (t *missionTx) refuse(code, limit string, limitMax, observed int) *MissionRefusal {
	return &MissionRefusal{Code: code, Limit: limit, Max: limitMax, Observed: observed, mission: t.m.ID, app: t.acc.self.Name, peer: "task",
		full: code == MissionBudgetReached}
}

func (t *missionTx) budget() error {
	if t.m.BudgetReachedAt.Valid {
		return t.refuse(MissionBudgetReached, "budget_cents", int(t.m.BudgetCents), int(t.m.SpentMillicents/api.MillicentsPerCent))
	}
	return nil
}

// CreateMissionTasks creates tasks in one transaction, all or none, in the
// order given.
func (s *Store) CreateMissionTasks(ctx context.Context, id string, a MissionActor, in []MissionTaskInput, now time.Time) ([]MissionTask, error) {
	if len(in) == 0 || len(in) > api.AgentMissionTaskPlanMax {
		return nil, fmt.Errorf("%w: create 1 to %d tasks at a time", ErrMissionInput, api.AgentMissionTaskPlanMax)
	}
	keys, err := planKeys(in)
	if err != nil {
		return nil, err
	}
	var out []MissionTask
	err = s.workOn(ctx, id, a, now, func(t *missionTx) error {
		if err := t.budget(); err != nil {
			return err
		}
		c, err := s.q.AgentMissionWorkCounts(ctx, t.tx, sqlc.AgentMissionWorkCountsParams{MissionID: t.m.ID, RecentSince: eventTime(now.Add(-time.Minute))})
		if err != nil {
			return err
		}
		if units := int(c.Units) + len(in); units > int(t.m.MaxJobs) {
			return t.refuse("mission_job_limit", "max_jobs", int(t.m.MaxJobs), units)
		}
		if recent := int(c.RecentUnits) + len(in); recent > api.AgentMissionWorkPerMinute {
			return t.refuse("mission_rate_limited", "work_per_minute", api.AgentMissionWorkPerMinute, recent)
		}
		first := t.m.Tasks + 1
		for i, item := range in {
			r, err := t.create(ctx, item, first, keys, teamTask{})
			if err != nil {
				return fmt.Errorf("task %d: %w", i+1, err)
			}
			out = append(out, t.acc.task(r))
		}
		return nil
	})
	return out, err
}

func (t *missionTx) create(ctx context.Context, in MissionTaskInput, first int32, keys map[string]int, extra teamTask) (sqlc.AgentMissionTask, error) {
	p := sqlc.InsertAgentMissionTaskParams{MissionID: t.m.ID, Title: strings.TrimSpace(in.Title), Brief: in.Brief, Labels: nonNil(in.Labels), State: TaskReady,
		Needs: []int32{}, ResultSchema: in.ResultSchema, OutputFiles: nonNil(in.OutputFiles), CreatedBy: t.acc.self.ID, CreatedByName: t.acc.self.Name, CreatedAt: eventTime(t.now)}
	if err := extra.set(&p); err != nil {
		return sqlc.AgentMissionTask{}, err
	}
	planned := len(extra.needsPlans) > 0
	var existing []int32
	for _, need := range in.Needs {
		n, err := strconv.Atoi(strings.TrimPrefix(need, "#"))
		if i, ok := keys[need]; ok {
			n, err, planned = int(first)+i, nil, true
		} else if err == nil {
			existing = append(existing, int32(min(max(n, 0), 1<<30)))
		}
		if err != nil {
			return sqlc.AgentMissionTask{}, fmt.Errorf("%w: needs: %q is neither a task number nor a key in this plan", ErrMissionInput, need)
		}
		if n := int32(min(max(n, 0), 1<<30)); !slices.Contains(p.Needs, n) {
			p.Needs = append(p.Needs, n)
		}
	}
	unmet, err := t.s.q.AgentMissionUnmetNeeds(ctx, t.tx, sqlc.AgentMissionUnmetNeedsParams{MissionID: t.m.ID, Needs: nonNilInts(existing), Plans: []int32{}})
	if err != nil {
		return sqlc.AgentMissionTask{}, err
	}
	// Tasks of the same plan exist already or come later; only a number the
	// caller wrote must name a task from before.
	if unmet.Missing > 0 || slices.ContainsFunc(existing, func(n int32) bool { return n >= first }) {
		return sqlc.AgentMissionTask{}, fmt.Errorf("%w: needs: the mission has no such task", ErrMissionInput)
	}
	if planned || unmet.Open > 0 {
		p.State = TaskWaiting
	}
	if in.Assignee != "" {
		who := t.acc.find(func(p sqlc.AgentMissionParticipant) bool { return p.Name == in.Assignee })
		if who == nil {
			return sqlc.AgentMissionTask{}, fmt.Errorf("%w: assignee: %q does not take part in this mission", ErrMissionInput, in.Assignee)
		}
		p.AssigneeID = who.ID
	}
	r, err := t.s.q.InsertAgentMissionTask(ctx, t.tx, p)
	if err != nil {
		return r, err
	}
	_, err = t.message(ctx, r.Number, TaskState, r.State, "created", t.acc.self)
	return r, err
}

func nonNilInts(v []int32) []int32 {
	if v == nil {
		return []int32{}
	}
	return v
}

// planKeys checks every task and returns each key's position. A plan whose
// tasks need each other in a circle is refused.
func planKeys(in []MissionTaskInput) (map[string]int, error) {
	keys := map[string]int{}
	for i := range in {
		if err := checkTask(&in[i]); err != nil {
			return nil, fmt.Errorf("task %d: %w", i+1, err)
		}
		if k := in[i].Key; k != "" {
			if _, err := strconv.Atoi(k); err == nil || !participantName.MatchString(k) {
				return nil, fmt.Errorf("task %d: %w: key is 1-64 lowercase letters, digits, dots, underscores or hyphens, and not a number", i+1, ErrMissionInput)
			}
			if _, dup := keys[k]; dup {
				return nil, fmt.Errorf("task %d: %w: key %q is used twice", i+1, ErrMissionInput, k)
			}
			keys[k] = i
		}
	}
	const visiting, done = 1, 2
	seen := make([]int, len(in))
	var visit func(int) bool
	visit = func(i int) bool {
		if seen[i] != 0 {
			return seen[i] == done
		}
		seen[i] = visiting
		for _, need := range in[i].Needs {
			if j, ok := keys[need]; ok && !visit(j) {
				return false
			}
		}
		seen[i] = done
		return true
	}
	for i := range in {
		if !visit(i) {
			return nil, fmt.Errorf("task %d: %w: needs: these tasks need each other in a circle", i+1, ErrMissionInput)
		}
	}
	return keys, nil
}

func checkTask(in *MissionTaskInput) error {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%w: "+format, append([]any{ErrMissionInput}, args...)...)
	}
	if t := strings.TrimSpace(in.Title); t == "" || len(t) > api.AgentMissionTitleMaxBytes || !plainText(t) || strings.ContainsAny(t, "\r\n") {
		return bad("title must be one line of 1-%d bytes", api.AgentMissionTitleMaxBytes)
	}
	if len(in.Brief) > api.AgentMissionTaskBriefMaxBytes || !plainText(in.Brief) {
		return bad("brief must be text of at most %d bytes", api.AgentMissionTaskBriefMaxBytes)
	}
	if len(in.Needs) > api.AgentMissionTaskNeedsMax {
		return bad("a task needs at most %d others", api.AgentMissionTaskNeedsMax)
	}
	if err := checkLabels(in.Labels); err != nil {
		return err
	}
	if in.ResultSchema = omitNull(in.ResultSchema); in.ResultSchema != nil {
		if len(in.ResultSchema) > api.AgentMissionTaskSchemaMaxBytes {
			return bad("result_schema is over %d bytes", api.AgentMissionTaskSchemaMaxBytes)
		}
		if _, err := executionworkflow.CompileResultSchema(in.ResultSchema); err != nil {
			return bad("%v", err)
		}
	}
	if len(in.OutputFiles) > api.AgentMissionFilesPerTask {
		return bad("a task needs at most %d output_files", api.AgentMissionFilesPerTask)
	}
	for i, name := range in.OutputFiles {
		if err := checkFileName(name); err != nil {
			return err
		}
		if slices.Contains(in.OutputFiles[:i], name) {
			return bad("output_files names %q twice", name)
		}
	}
	return nil
}

func omitNull(raw json.RawMessage) json.RawMessage {
	if s := strings.TrimSpace(string(raw)); s == "" || s == "null" {
		return nil
	}
	return raw
}

func plainText(s string) bool { return utf8.ValidString(s) && !strings.ContainsRune(s, 0) }

func checkLabels(labels []string) error {
	if len(labels) > api.AgentMissionTaskLabelsMax {
		return fmt.Errorf("%w: at most %d labels", ErrMissionInput, api.AgentMissionTaskLabelsMax)
	}
	for _, l := range labels {
		k, v, ok := strings.Cut(l, "=")
		if !ok || k == "" || v == "" || len(l) > api.AgentMissionTaskLabelMaxBytes || !plainText(l) || strings.ContainsAny(l, " \t\r\n,") {
			return fmt.Errorf("%w: a label is key=value, without spaces or commas, of at most %d bytes", ErrMissionInput, api.AgentMissionTaskLabelMaxBytes)
		}
	}
	return nil
}

// TaskFilter picks tasks to list. After is the last number of the prior page.
type TaskFilter struct {
	State  string
	Labels []string
	After  int
	Limit  int
}

// MissionTasks pages a mission's tasks by number.
func (s *Store) MissionTasks(ctx context.Context, id string, a MissionActor, f TaskFilter) ([]MissionTask, error) {
	m, acc, err := s.readMission(ctx, a, id)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.AgentMissionTasks(ctx, s.pool, sqlc.AgentMissionTasksParams{MissionID: m.ID, After: int32(f.After), StateFilter: f.State,
		Labels: nonNil(f.Labels), MaxRows: int32(f.Limit)})
	if err != nil {
		return nil, err
	}
	out := make([]MissionTask, 0, len(rows))
	for _, r := range rows {
		out = append(out, acc.task(r))
	}
	return out, nil
}

// MissionTaskByNumber reads one task with its claims.
func (s *Store) MissionTaskByNumber(ctx context.Context, id string, a MissionActor, number int) (MissionTaskDetail, error) {
	m, acc, err := s.readMission(ctx, a, id)
	if err != nil {
		return MissionTaskDetail{}, err
	}
	r, err := s.q.AgentMissionTask(ctx, s.pool, sqlc.AgentMissionTaskParams{MissionID: m.ID, Number: int32(number)})
	if errors.Is(err, pgx.ErrNoRows) {
		return MissionTaskDetail{}, ErrNotFound
	}
	if err != nil {
		return MissionTaskDetail{}, err
	}
	return s.taskDetail(ctx, s.pool, &acc, r)
}

// MissionTaskMessages pages one task's thread.
func (s *Store) MissionTaskMessages(ctx context.Context, id string, a MissionActor, number int, after int64, limit int) ([]MissionTaskMessage, error) {
	m, _, err := s.readMission(ctx, a, id)
	if err != nil {
		return nil, err
	}
	if _, err := s.q.AgentMissionTask(ctx, s.pool, sqlc.AgentMissionTaskParams{MissionID: m.ID, Number: int32(number)}); errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	} else if err != nil {
		return nil, err
	}
	return s.taskMessages(ctx, m.ID, int32(number), after, limit)
}

func (s *Store) taskMessages(ctx context.Context, mission pgtype.UUID, number int32, after int64, limit int) ([]MissionTaskMessage, error) {
	rows, err := s.q.AgentMissionTaskMessages(ctx, s.pool, sqlc.AgentMissionTaskMessagesParams{MissionID: mission, Number: number, AfterSeq: after, MaxRows: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]MissionTaskMessage, 0, len(rows))
	for _, r := range rows {
		out = append(out, taskMessage(r))
	}
	return out, nil
}

// TaskClaimRequest asks for one task: by number, or the oldest ready one
// with every label.
type TaskClaimRequest struct {
	Number int
	Labels []string
	Lease  time.Duration
}

// ClaimMissionTask holds a task for the actor. It returns nil when no task
// matches now.
func (s *Store) ClaimMissionTask(ctx context.Context, id string, a MissionActor, in TaskClaimRequest, now time.Time) (*MissionTaskHold, error) {
	if err := checkLabels(in.Labels); err != nil {
		return nil, err
	}
	lease, err := taskLease(in.Lease)
	if err != nil {
		return nil, err
	}
	var out *MissionTaskHold
	err = s.workOn(ctx, id, a, now, func(t *missionTx) error {
		if err := t.budget(); err != nil {
			return err
		}
		next, err := s.q.NextAgentMissionTask(ctx, t.tx, sqlc.NextAgentMissionTaskParams{MissionID: t.m.ID, Number: int32(in.Number),
			Labels: nonNil(in.Labels), ParticipantID: t.acc.self.ID})
		if errors.Is(err, pgx.ErrNoRows) {
			if in.Number == 0 {
				return nil
			}
			return t.whyNotClaimable(ctx, in.Number)
		}
		if err != nil {
			return err
		}
		if err := t.joinThread(ctx); err != nil {
			return err
		}
		r, token, err := t.claim(ctx, next.Number, lease)
		if err != nil {
			return err
		}
		d, err := s.taskDetail(ctx, t.tx, &t.acc, r)
		out = &MissionTaskHold{Task: d, Token: token}
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// claim holds a ready task for the actor and returns the claim's token.
func (t *missionTx) claim(ctx context.Context, number int32, lease time.Duration) (sqlc.AgentMissionTask, string, error) {
	token, hash := newClaimToken()
	r, err := t.s.q.ClaimAgentMissionTask(ctx, t.tx, sqlc.ClaimAgentMissionTaskParams{MissionID: t.m.ID, Number: number, ParticipantID: t.acc.self.ID,
		ClaimHash: hash, LeaseUntil: eventTime(t.now.Add(lease)), AsOf: eventTime(t.now)})
	if err != nil {
		return r, "", err
	}
	if err := t.s.q.InsertAgentMissionTaskClaim(ctx, t.tx, sqlc.InsertAgentMissionTaskClaimParams{MissionID: t.m.ID, Number: r.Number, ClaimNumber: r.ClaimNumber,
		ParticipantID: t.acc.self.ID, Participant: t.acc.self.Name, ClaimedAt: eventTime(t.now)}); err != nil {
		return r, "", err
	}
	_, err = t.message(ctx, r.Number, TaskState, TaskClaimed, "", t.acc.self)
	return r, token, err
}

func taskLease(d time.Duration) (time.Duration, error) {
	if d == 0 {
		return api.AgentMissionTaskDefaultLease * time.Second, nil
	}
	if d < api.AgentMissionTaskMinLease*time.Second || d > api.AgentMissionTaskMaxLease*time.Second {
		return 0, fmt.Errorf("%w: lease_seconds must be between %d and %d", ErrMissionInput, api.AgentMissionTaskMinLease, api.AgentMissionTaskMaxLease)
	}
	return d, nil
}

func newClaimToken() (token string, hash []byte) {
	raw := make([]byte, 32)
	_, _ = rand.Read(raw) // never fails since Go 1.24
	token = "mtask_" + base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(token))
	return token, sum[:]
}

func (t *missionTx) task(ctx context.Context, number int) (sqlc.AgentMissionTask, error) {
	r, err := t.s.q.AgentMissionTask(ctx, t.tx, sqlc.AgentMissionTaskParams{MissionID: t.m.ID, Number: int32(number)})
	if errors.Is(err, pgx.ErrNoRows) {
		return r, ErrNotFound
	}
	return r, err
}

func (t *missionTx) whyNotClaimable(ctx context.Context, number int) error {
	r, err := t.task(ctx, number)
	if err != nil {
		return err
	}
	if r.State != TaskReady {
		return fmt.Errorf("%w: #%d is %s", ErrTaskState, number, r.State)
	}
	if r.AssigneeID.Valid && r.AssigneeID != t.acc.self.ID {
		return fmt.Errorf("%w: #%d is assigned to %s", ErrTaskState, number, t.acc.name(r.AssigneeID))
	}
	return fmt.Errorf("%w: #%d does not have these labels", ErrTaskState, number)
}

// Changes a participant makes to one task.
const (
	TaskDoRenew    = "renew"
	TaskDoComplete = "complete"
	TaskDoFail     = "fail"
	TaskDoBlock    = "block"
	TaskDoRelease  = "release"
	TaskDoComment  = "comment"
	TaskDoProgress = "progress"
	TaskDoAnswer   = "answer"
	TaskDoReopen   = "reopen"
	TaskDoCancel   = "cancel"
	// TaskDoAccept ends a check that used up its rounds, as if it approved.
	TaskDoAccept = "accept"
)

// TaskActions lists every change ChangeMissionTask makes. The first five
// need the claim token.
var TaskActions = []string{TaskDoRenew, TaskDoComplete, TaskDoFail, TaskDoBlock, TaskDoRelease, TaskDoComment, TaskDoProgress, TaskDoAnswer, TaskDoReopen, TaskDoCancel, TaskDoAccept}

// TaskHolderAction reports whether an action needs the claim token.
func TaskHolderAction(action string) bool { return slices.Contains(TaskActions[:5], action) }

// TaskChangeRequest is one change to a task.
type TaskChangeRequest struct {
	Number int
	Action string
	Token  string
	Text   string
	Result json.RawMessage
	Lease  time.Duration
	// CostMillicents is the claim's own total so far, as the holder reports
	// it; nil reports nothing.
	CostMillicents *int64
	// Question is the seq of the question an answer is for; 0 answers
	// whatever the task waits on.
	Question int64
}

// taskTextPrefix opens the message of a change that takes an optional text.
// It counts toward the message's length.
var taskTextPrefix = map[string]string{TaskDoRelease: "released. ", TaskDoReopen: "reopened. ", TaskDoCancel: "cancelled. ", TaskDoAccept: "accepted. "}

func (r *TaskChangeRequest) check() error {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%w: "+format, append([]any{ErrMissionInput}, args...)...)
	}
	if !slices.Contains(TaskActions, r.Action) {
		return bad("no such action")
	}
	if limit := api.AgentMissionTaskMessageMaxChars - len(taskTextPrefix[r.Action]); utf8.RuneCountInString(r.Text) > limit || !plainText(r.Text) {
		return bad("text must be at most %d characters", limit)
	}
	if strings.TrimSpace(r.Text) == "" && slices.Contains([]string{TaskDoBlock, TaskDoComment, TaskDoProgress, TaskDoAnswer, TaskDoFail}, r.Action) {
		return bad("%s needs text", r.Action)
	}
	if r.Result = omitNull(r.Result); r.Result != nil {
		if r.Action != TaskDoComplete {
			return bad("only complete takes a result")
		}
		if len(r.Result) > api.AgentMissionTaskMessageMaxChars || !json.Valid(r.Result) || !plainText(string(r.Result)) || strings.Contains(string(r.Result), `\u0000`) {
			return bad("result must be JSON of at most %d bytes", api.AgentMissionTaskMessageMaxChars)
		}
	}
	if c := r.CostMillicents; c != nil && (*c < 0 || *c > api.AgentMissionReportedMaxCents*api.MillicentsPerCent) {
		return bad("cost_usd must be between 0 and %d", api.AgentMissionReportedMaxCents/100)
	}
	if r.CostMillicents != nil && !TaskHolderAction(r.Action) {
		return bad("only the task's holder reports a cost")
	}
	return nil
}

// ChangeMissionTask applies one change and returns the task.
func (s *Store) ChangeMissionTask(ctx context.Context, id string, a MissionActor, in TaskChangeRequest, now time.Time) (MissionTask, error) {
	if err := in.check(); err != nil {
		return MissionTask{}, err
	}
	var out MissionTask
	err := s.workOn(ctx, id, a, now, func(t *missionTx) error {
		r, err := t.task(ctx, in.Number)
		if err != nil {
			return err
		}
		if TaskHolderAction(in.Action) {
			err = t.changeHeld(ctx, r, in)
		} else {
			err = t.changeOpen(ctx, r, in)
		}
		if err != nil {
			return err
		}
		r, err = t.task(ctx, in.Number)
		out = t.acc.task(r)
		return err
	})
	return out, err
}

func (t *missionTx) changeHeld(ctx context.Context, r sqlc.AgentMissionTask, in TaskChangeRequest) error {
	hash := sha256.Sum256([]byte(in.Token))
	if r.State != TaskClaimed || r.ClaimedBy != t.acc.self.ID || subtle.ConstantTimeCompare(hash[:], r.ClaimHash) != 1 {
		return ErrTaskClaimLost
	}
	if in.CostMillicents != nil {
		if err := t.reportCost(ctx, r, *in.CostMillicents); err != nil {
			return err
		}
	}
	by := t.acc.self
	switch in.Action {
	case TaskDoRenew:
		lease, err := taskLease(in.Lease)
		if err != nil {
			return err
		}
		if _, err = t.s.q.RenewAgentMissionTask(ctx, t.tx, sqlc.RenewAgentMissionTaskParams{MissionID: t.m.ID, Number: r.Number,
			LeaseUntil: eventTime(t.now.Add(lease)), AsOf: eventTime(t.now)}); err != nil || strings.TrimSpace(in.Text) == "" {
			return err
		}
		_, err = t.message(ctx, r.Number, TaskProgress, "", in.Text, by)
		return err
	case TaskDoComplete:
		return t.complete(ctx, r, in)
	case TaskDoFail:
		return t.endClaim(ctx, r, "failed", taskChange{state: TaskFailed, kind: TaskResult, body: in.Text, by: by})
	case TaskDoBlock:
		return t.endClaim(ctx, r, "blocked", taskChange{state: TaskBlocked, kind: TaskQuestion, body: in.Text, by: by})
	}
	return t.endClaim(ctx, r, "released", taskChange{state: TaskReady, body: strings.TrimSpace(taskTextPrefix[in.Action] + in.Text), by: by})
}

func (t *missionTx) complete(ctx context.Context, r sqlc.AgentMissionTask, in TaskChangeRequest) error {
	if len(r.ResultSchema) > 0 {
		schema, err := executionworkflow.CompileResultSchema(r.ResultSchema)
		if err != nil {
			return err
		}
		if in.Result == nil {
			return &TaskResultError{Detail: "a result is required"}
		}
		if detail := executionworkflow.ValidateResult(in.Result, schema); detail != "" {
			return &TaskResultError{Detail: detail}
		}
	}
	if err := t.checkOutputFiles(ctx, r); err != nil {
		return err
	}
	body := in.Text
	if strings.TrimSpace(body) == "" {
		body = string(in.Result)
	}
	if r.Reviews.Valid {
		if settled, err := t.settleCheck(ctx, r, in.Result, body); err != nil || settled {
			return err
		}
	}
	if len(r.Plan) > 0 {
		if err := t.addPlanned(ctx, r, in.Result); err != nil {
			return err
		}
	}
	return t.endClaim(ctx, r, "done", taskChange{state: TaskDone, kind: TaskResult, body: body, by: t.acc.self, result: in.Result})
}

// reportCost records the claim's reported total and adds what is new to the
// mission's spend, so a report that reaches the budget stops new work now.
func (t *missionTx) reportCost(ctx context.Context, r sqlc.AgentMissionTask, millicents int64) error {
	added, err := t.s.q.ReportAgentMissionTaskCost(ctx, t.tx, sqlc.ReportAgentMissionTaskCostParams{MissionID: t.m.ID, Number: r.Number,
		ClaimNumber: r.ClaimNumber, Millicents: millicents})
	if err != nil || added == 0 {
		return err
	}
	after, err := t.s.q.AddAgentMissionReportedSpend(ctx, t.tx, sqlc.AddAgentMissionReportedSpendParams{ID: t.m.ID, Added: added, AsOf: eventTime(t.now)})
	if err != nil || t.m.BudgetReachedAt.Valid || !after.BudgetReachedAt.Valid {
		return err
	}
	return t.s.q.InsertAgentMissionEvent(ctx, t.tx, sqlc.InsertAgentMissionEventParams{MissionID: t.m.ID, At: eventTime(t.now), Kind: "budget_reached",
		App: after.RootApp, Ref: fmt.Sprintf("%d/%d cents", after.SpentMillicents/api.MillicentsPerCent, after.BudgetCents)})
}

func (t *missionTx) changeOpen(ctx context.Context, r sqlc.AgentMissionTask, in TaskChangeRequest) error {
	by := t.acc.self
	if in.Action == TaskDoComment || in.Action == TaskDoProgress {
		_, err := t.message(ctx, r.Number, in.Action, "", in.Text, by)
		return err
	}
	if !t.a.Person && r.CreatedBy != by.ID {
		return ErrTaskNotYours
	}
	wrong := func(want string) error {
		return fmt.Errorf("%w: #%d is %s, not %s", ErrTaskState, r.Number, r.State, want)
	}
	switch in.Action {
	case TaskDoAnswer:
		if r.State != TaskBlocked {
			return wrong("blocked")
		}
		if in.Question != 0 {
			open, err := t.s.q.AgentMissionOpenQuestions(ctx, t.tx, t.m.ID)
			if err != nil {
				return err
			}
			if !slices.ContainsFunc(open, func(q sqlc.AgentMissionTaskMessage) bool { return q.Number == r.Number && q.Seq == in.Question }) {
				return fmt.Errorf("%w: #%d waits on another question", ErrTaskState, r.Number)
			}
		}
		if awaitsDecision(r) {
			// Each answer buys another round, so an agent can't give it.
			if !t.decides() {
				return ErrMissionPeopleOnly
			}
			return t.answerCheck(ctx, r, in.Text)
		}
		_, err := t.setState(ctx, r.Number, taskChange{state: TaskReady, kind: TaskAnswer, body: in.Text, by: by})
		return err
	case TaskDoReopen:
		if !r.FinishedAt.Valid {
			return wrong("done, failed or cancelled")
		}
		if err := t.reopenable(ctx, r); err != nil {
			return err
		}
		if err := t.recheck(ctx, r); err != nil {
			return err
		}
		unmet, err := t.s.q.AgentMissionUnmetNeeds(ctx, t.tx, sqlc.AgentMissionUnmetNeedsParams{MissionID: t.m.ID, Needs: r.Needs, Plans: r.NeedsPlans})
		if err != nil {
			return err
		}
		c := taskChange{state: TaskReady, reopen: true, body: strings.TrimSpace(taskTextPrefix[in.Action] + in.Text), by: by}
		if unmet.Open > 0 {
			c.state = TaskWaiting
		}
		_, err = t.setState(ctx, r.Number, c)
		return err
	}
	if in.Action == TaskDoAccept {
		if !t.decides() {
			return ErrMissionPeopleOnly
		}
		if !awaitsDecision(r) {
			return fmt.Errorf("%w: only a check that asks for a decision can be accepted", ErrTaskState)
		}
		if _, err := t.checkedWork(ctx, r); err != nil {
			return err
		}
		_, err := t.setState(ctx, r.Number, taskChange{state: TaskDone, body: strings.TrimSpace(taskTextPrefix[in.Action] + in.Text), by: by})
		return err
	}
	if r.FinishedAt.Valid {
		return wrong("open")
	}
	// Without its check a team would finish with work nobody approved.
	if r.Reviews.Valid && !t.decides() {
		return ErrMissionPeopleOnly
	}
	return t.endClaim(ctx, r, "cancelled", taskChange{state: TaskCancelled, body: strings.TrimSpace(taskTextPrefix[in.Action] + in.Text), by: by})
}

// RedactTaskMessage removes a message's text and keeps its record. Someone
// who may cancel the mission can, after it ended too.
func (s *Store) RedactTaskMessage(ctx context.Context, id string, a MissionActor, number int, seq int64, now time.Time) (MissionTaskMessage, error) {
	var out MissionTaskMessage
	err := s.lockedMission(ctx, id, a, now, func(t *missionTx) error {
		if !a.Person {
			return ErrMissionPeopleOnly
		}
		if !t.acc.manage {
			return ErrMissionManage
		}
		by := "owner"
		if t.acc.self != nil {
			by = t.acc.self.Name
		}
		r, err := s.q.RedactAgentMissionTaskMessage(ctx, t.tx, sqlc.RedactAgentMissionTaskMessageParams{MissionID: t.m.ID, Number: int32(number), Seq: seq,
			RedactedBy: by, AsOf: eventTime(now)})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out = taskMessage(r)
		if r.Kind == TaskResult {
			return s.q.ClearRedactedAgentMissionTaskResult(ctx, t.tx, sqlc.ClearRedactedAgentMissionTaskResultParams{MissionID: t.m.ID, Number: int32(number), Seq: seq})
		}
		return nil
	})
	return out, err
}

// MissionFeed reads events and task messages after a cursor, oldest first,
// and returns the cursor to continue from.
func (s *Store) MissionFeed(ctx context.Context, id string, a MissionActor, cursor string, limit int, now time.Time) ([]MissionFeedItem, string, Mission, error) {
	event, seq, err := feedCursor(cursor)
	if err != nil {
		return nil, "", Mission{}, err
	}
	m, _, err := s.readMission(ctx, a, id)
	if err != nil {
		return nil, "", Mission{}, err
	}
	settled := eventTime(now.Add(-api.AgentMissionFeedSettleSeconds * time.Second))
	if cursor == api.AgentMissionFeedLatest {
		event, err = s.q.AgentMissionFeedEnd(ctx, s.pool, sqlc.AgentMissionFeedEndParams{MissionID: m.ID, SettledBefore: settled})
		return nil, fmt.Sprintf("%d.%d", event, m.TaskSeq), missionRow(m, now), err
	}
	rows, err := s.q.AgentMissionFeedEvents(ctx, s.pool, sqlc.AgentMissionFeedEventsParams{MissionID: m.ID, AfterID: event, MaxRows: int32(limit), SettledBefore: settled})
	if err != nil {
		return nil, "", Mission{}, err
	}
	messages, err := s.taskMessages(ctx, m.ID, 0, seq, limit)
	if err != nil {
		return nil, "", Mission{}, err
	}
	events := missionEventRows(rows)
	out := make([]MissionFeedItem, 0, min(limit, len(events)+len(messages)))
	for len(out) < limit && len(events)+len(messages) > 0 {
		if len(messages) == 0 || len(events) > 0 && !events[0].At.After(messages[0].At) {
			e := api.AgentMissionEvent(events[0])
			out, event, events = append(out, MissionFeedItem{Event: &e}), e.Seq, events[1:]
			continue
		}
		out, seq, messages = append(out, MissionFeedItem{Message: &messages[0]}), messages[0].Seq, messages[1:]
	}
	return out, fmt.Sprintf("%d.%d", event, seq), missionRow(m, now), nil
}

func feedCursor(cursor string) (event, seq int64, err error) {
	if cursor == "" || cursor == api.AgentMissionFeedLatest {
		return 0, 0, nil
	}
	e, m, ok := strings.Cut(cursor, ".")
	event, err1 := strconv.ParseInt(e, 10, 64)
	seq, err2 := strconv.ParseInt(m, 10, 64)
	if !ok || err1 != nil || err2 != nil || event < 0 || seq < 0 {
		return 0, 0, fmt.Errorf("%w: after must be the next value of an earlier page", ErrMissionInput)
	}
	return event, seq, nil
}
