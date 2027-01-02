// adr: 20261224162000
package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/agentfanout"
	"github.com/onebox-faas/faas/pkg/agentharness"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// A run that fans out (ADR-20261224162000) is a run without a VM. It keeps
// what the caller sees: the dedupe key, the workflow link, the deliveries
// and the finished webhook. Its members are ordinary runs that agentd
// claims; they deliver and announce nothing. AdvanceFanouts scores them and
// ends the run with the winner's outputs.

// ErrFanoutSold refuses a fan-out of a run charged under an offer.
var ErrFanoutSold = errors.New("agents: a run sold to a customer does not fan out")

// fanoutMember places a member run in its fan-out and says what it does
// differently from its version.
type fanoutMember struct {
	fanoutRunID string
	role        string
	ordinal     int
	override    RunOverride
}

// RunOverride is what a run does differently from its version.
type RunOverride struct {
	// Preset replaces the version's harness with a preset's defaults.
	Preset string
	// TestCommand makes the run a shell command without models or tools.
	TestCommand string
	// KeepWorkspace keeps the run's files for the fan-out's test, although
	// its version keeps none. Until the run wins they do not count as one of
	// the account's kept workspaces; the losers' expire
	// soon after the decision.
	KeepWorkspace bool
	// ModelsOnly takes the version's tools away.
	ModelsOnly bool
}

// Fanout is the state of a run that fans out.
type Fanout struct {
	Spec                          api.AgentFanout
	WinnerRunID, PickedBy, Reason string
	// ChosenRunID is the candidate a person chose in place of WinnerRunID.
	ChosenRunID string
	Members     []FanoutMember
}

// FanoutMember is one member run.
type FanoutMember struct {
	RunID, Role, Preset, State, Verdict, Reason string
	// OutcomeMessage is what went wrong in a run that did not succeed.
	OutcomeMessage  string
	Ordinal         int
	SpentMillicents int64
}

func encodeFanout(f *api.AgentFanout) ([]byte, error) {
	if f == nil {
		return nil, nil
	}
	raw, err := json.Marshal(f)
	if err != nil {
		return nil, fmt.Errorf("encode fan-out: %w", err)
	}
	return raw, nil
}

func decodeFanout(raw []byte) (*api.AgentFanout, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var f api.AgentFanout
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil, fmt.Errorf("decode fan-out: %w", err)
	}
	return &f, nil
}

// FanoutError is a run's fan-out that its version or plan does not allow. It
// wraps an *agentfanout.LimitError when the plan is the reason.
type FanoutError struct{ Err error }

func (e *FanoutError) Error() string { return e.Err.Error() }
func (e *FanoutError) Unwrap() error { return e.Err }

// WithRunFanout sets who the fan-outs that agent versions declare apply to
// (the agent_run_fanout platform flag). Without it, their runs run once.
func (s *Store) WithRunFanout(enabled func(accountID string, plan api.Plan) bool) *Store {
	s.runFanout = enabled
	return s
}

// admissionFanout is how a run of version v fans out, or nil for one run.
func (s *Store) admissionFanout(ctx context.Context, tx pgx.Tx, a Admission, v Version, offer Offer) (*api.AgentFanout, error) {
	if a.Fanout != nil {
		f, err := a.requestedFanout(v)
		if err != nil {
			return nil, &FanoutError{Err: err}
		}
		if f.Count < 2 {
			return nil, nil
		}
		if offer.Revision != 0 {
			return nil, ErrFanoutSold
		}
		return &f, nil
	}
	f := v.Fanout
	switch {
	case f == nil || f.Count < 2 || s.runFanout == nil:
		return nil, nil
	case offer.Revision != 0:
		// An offer promises the price and the most of one run
		// (ADR-20261224162000 §5).
		return nil, nil
	case a.Script != "":
		return nil, nil // its steps are fixed, so every try would be the same
	case a.ContinueFrom != "":
		return nil, nil // it goes on from one candidate's files
	case a.MissionTask != nil:
		return nil, nil // one run holds the task's claim, its tools and its budget
	case f.Test != "" && a.Context != nil:
		return nil, nil // it keeps no files to test
	}
	plan, err := s.q.AgentRunAccountPlan(ctx, tx, a.AccountID)
	if err != nil {
		return nil, fmt.Errorf("read plan: %w", err)
	}
	if !s.runFanout(a.AccountID, api.Plan(plan)) {
		return nil, nil
	}
	return f, nil
}

// requestedFanout checks the fan-out a run asks for against the version it
// runs, which only its admission knows: a released, pinned or offered version
// need not be the latest.
func (a Admission) requestedFanout(v Version) (api.AgentFanout, error) {
	f := *a.Fanout
	if f.Extend {
		f = agentfanout.Extend(f, v.Fanout)
	}
	f, err := agentfanout.Normalize(f, a.Limits.FanoutMax)
	if err != nil || f.Count < 2 {
		return f, err
	}
	if f.Test != "" && a.Context != nil {
		return f, errors.New("fanout.test needs the run's files, and a run with a context keeps none; use a checkout, or checks")
	}
	return f, agentfanout.Fits(f, v.Harness.Preset, v.Integrations)
}

// fanOut turns the admitted run id into a fan-out and queues its candidates
// in the admitting transaction, so agentd never claims id itself.
func (s *Store) fanOut(ctx context.Context, tx pgx.Tx, a Admission, agentID string, version Version, id string, f api.AgentFanout) error {
	raw, err := encodeFanout(&f)
	if err != nil {
		return err
	}
	row := sqlc.InsertAgentRunFanoutParams{RunID: id, AccountID: a.AccountID, Spec: raw, AiBudgetMillicents: optInt8(f.AIBudgetMillicents)}
	if a.Workflow != nil {
		row.WorkflowEvent = optText(a.Workflow.Event)
	}
	if err := s.q.InsertAgentRunFanout(ctx, tx, row); err != nil {
		return fmt.Errorf("insert fan-out: %w", err)
	}
	if err := s.q.StartAgentRunFanout(ctx, tx, id); err != nil {
		return fmt.Errorf("start fan-out: %w", err)
	}
	now := f.Count
	if f.Pick == api.AgentFanoutPickEscalate {
		now = 1 // AdvanceFanouts starts the others as they are needed
	}
	// What the caller waits for stays with the run that fans out.
	a.DedupeKey, a.Workflow, a.Callback, a.Issue, a.Failure, a.Fanout = "", nil, nil, nil, nil, nil
	for i := range now {
		if err := s.startCandidate(ctx, tx, a, agentID, version, id, f, i+1); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) startCandidate(ctx context.Context, tx pgx.Tx, a Admission, agentID string, version Version, runID string, f api.AgentFanout, ordinal int) error {
	a.member = &fanoutMember{fanoutRunID: runID, role: api.AgentFanoutCandidate, ordinal: ordinal,
		override: RunOverride{Preset: variantOverride(f, ordinal-1, version), KeepWorkspace: f.Test != "" && !version.KeepWorkspace}}
	if _, err := s.insertLinkedRun(ctx, tx, a, agentID, version, Offer{}); err != nil {
		return fmt.Errorf("fan-out candidate %d: %w", ordinal, err)
	}
	return nil
}

// startNextCandidate starts a later candidate on what the first one got: the
// run that fans out keeps the task, the checkout and the target as they were
// admitted. No fan-out has a source: dev runs and customers' runs run once.
func (s *Store) startNextCandidate(ctx context.Context, tx pgx.Tx, a Admission, agentID string, version Version, runID string, f api.AgentFanout, ordinal int) error {
	row, err := s.q.GetAgentRun(ctx, tx, sqlc.GetAgentRunParams{RunID: runID, AccountID: a.AccountID})
	if err != nil {
		return fmt.Errorf("read the task of the fan-out: %w", err)
	}
	from := runFrom(row)
	a.Prompt, a.Inputs, a.Checkout, a.GitHub = from.Prompt, from.Inputs, from.Checkout, from.GitHub
	if a.Context, err = s.runContext(ctx, tx, runID); err != nil {
		return err
	}
	if err := s.startCandidate(ctx, tx, a, agentID, version, runID, f, ordinal); err != nil || a.Context == nil {
		return err
	}
	if err := s.q.PinLaterCandidateContext(ctx, tx, sqlc.PinLaterCandidateContextParams{FanoutRunID: runID, Ordinal: int16(ordinal)}); err != nil {
		return fmt.Errorf("pin the context of candidate %d: %w", ordinal, err)
	}
	return nil
}

// variantOverride is the preset candidate i runs instead of its version's
// harness. A variant that names the version's own preset runs that harness
// as it is, with the command and models the version may have changed.
func variantOverride(f api.AgentFanout, i int, version Version) string {
	if name := agentfanout.Variant(f, i); name != version.Harness.Preset {
		return name
	}
	return ""
}

// linkFanout records a member's place and its overrides. A follow-up run
// keeps the harness of the run it continues.
func (s *Store) linkFanout(ctx context.Context, tx pgx.Tx, a Admission, runID string) error {
	var o RunOverride
	if m := a.member; m != nil {
		if err := s.q.InsertAgentRunFanoutMember(ctx, tx, sqlc.InsertAgentRunFanoutMemberParams{RunID: runID, FanoutRunID: m.fanoutRunID,
			AccountID: a.AccountID, Role: m.role, Ordinal: int16(m.ordinal)}); err != nil {
			return fmt.Errorf("link fan-out member: %w", err)
		}
		o = m.override
	} else if a.ContinueFrom != "" {
		from, err := s.override(ctx, tx, a.ContinueFrom)
		if err != nil {
			return err
		}
		o.Preset = from.Preset
	}
	if o == (RunOverride{}) {
		return nil
	}
	if err := s.q.InsertAgentRunOverride(ctx, tx, sqlc.InsertAgentRunOverrideParams{RunID: runID, AccountID: a.AccountID,
		HarnessPreset: optText(o.Preset), TestCommand: optText(o.TestCommand), KeepWorkspace: o.KeepWorkspace, ModelsOnly: o.ModelsOnly}); err != nil {
		return fmt.Errorf("record run override: %w", err)
	}
	return nil
}

func (s *Store) override(ctx context.Context, db sqlc.DBTX, runID string) (RunOverride, error) {
	row, err := s.q.GetAgentRunOverride(ctx, db, runID)
	if errors.Is(err, pgx.ErrNoRows) {
		return RunOverride{}, nil
	}
	if err != nil {
		return RunOverride{}, fmt.Errorf("read run override: %w", err)
	}
	return RunOverride{Preset: row.HarnessPreset, TestCommand: row.TestCommand, KeepWorkspace: row.KeepWorkspace, ModelsOnly: row.ModelsOnly}, nil
}

// member reads the fan-out a run belongs to; nil when it belongs to none.
func (s *Store) member(ctx context.Context, db sqlc.DBTX, runID string) (*api.AgentRunFanoutMember, error) {
	row, err := s.q.GetAgentRunFanoutMember(ctx, db, runID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read fan-out member: %w", err)
	}
	return &api.AgentRunFanoutMember{RunID: row.FanoutRunID, Role: row.Role}, nil
}

// readFanout reads a fan-out and its members; nil when runID is no fan-out.
func (s *Store) readFanout(ctx context.Context, db sqlc.DBTX, accountID, runID string) (*Fanout, error) {
	row, err := s.q.GetAgentRunFanout(ctx, db, sqlc.GetAgentRunFanoutParams{RunID: runID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read fan-out: %w", err)
	}
	spec, err := decodeFanout(row.Spec)
	if err != nil {
		return nil, err
	}
	members, err := s.q.ListAgentRunFanoutMembers(ctx, db, sqlc.ListAgentRunFanoutMembersParams{FanoutRunID: runID})
	if err != nil {
		return nil, fmt.Errorf("list fan-out members: %w", err)
	}
	out := &Fanout{Spec: *spec, WinnerRunID: row.WinnerRunID, PickedBy: row.PickedBy, Reason: row.Reason, ChosenRunID: row.ChosenRunID}
	for _, m := range members {
		preset := m.HarnessPreset
		if preset == "" && m.Role == api.AgentFanoutCandidate {
			preset = agentfanout.Variant(*spec, int(m.Ordinal)-1) // the version's own
		}
		out.Members = append(out.Members, FanoutMember{RunID: m.RunID, Role: m.Role, Preset: preset, State: m.State,
			Verdict: m.Verdict, Reason: m.Reason, OutcomeMessage: m.OutcomeMessage, Ordinal: int(m.Ordinal), SpentMillicents: m.SpentMillicents})
	}
	return out, nil
}

// continuable is the run whose files a follow-up of runID starts from: the
// winner when runID is a fan-out.
func (s *Store) continuable(ctx context.Context, tx pgx.Tx, accountID, runID string) (string, error) {
	if !isUUID(runID) {
		return "", ErrNotFound
	}
	row, err := s.q.GetAgentRunFanout(ctx, tx, sqlc.GetAgentRunFanoutParams{RunID: runID, AccountID: accountID})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return runID, nil
	case err != nil:
		return "", fmt.Errorf("read fan-out: %w", err)
	case row.ChosenRunID != "":
		return row.ChosenRunID, nil
	case row.WinnerRunID == "":
		return runID, nil // still running, or without a winner: continued says so
	}
	return row.WinnerRunID, nil
}

// FanoutEnd is a fan-out AdvanceFanouts ended.
type FanoutEnd struct {
	RunID, State, PickedBy string
}

// AdvanceFanouts moves up to limit open fan-outs on, from the skip-th
// oldest: it scores finished candidates, starts test runs and the judge, and
// ends a fan-out that has its winner. Each is its own transaction; one that
// fails is reported and does not hold back the others. seen is how many it
// looked at. deliver is false on a replica that cannot deliver, and check is
// Finish.OutcomeChecks.
func (s *Store) AdvanceFanouts(ctx context.Context, skip, limit int, deliver, check bool) (ends []FanoutEnd, seen int, err error) {
	rows, err := s.q.ListOpenAgentRunFanouts(ctx, s.pool, sqlc.ListOpenAgentRunFanoutsParams{MaxRows: int32(limit), Skip: int32(skip)})
	if err != nil {
		return nil, 0, fmt.Errorf("list open fan-outs: %w", err)
	}
	var failed []error
	for _, row := range rows {
		var end *FanoutEnd
		err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			// The lock apid admits and cancels under; like a claim, never waited for.
			locked, err := s.q.TryLockAccountAgents(ctx, tx, row.AccountID)
			if err != nil || !locked {
				return err
			}
			end, err = s.advanceFanout(ctx, tx, row.AccountID, row.RunID, deliver, check)
			return err
		})
		if err != nil {
			failed = append(failed, fmt.Errorf("advance fan-out %s: %w", row.RunID, err))
		} else if end != nil {
			ends = append(ends, *end)
		}
	}
	return ends, len(rows), errors.Join(failed...)
}

func (s *Store) advanceFanout(ctx context.Context, tx pgx.Tx, accountID, runID string, deliver, check bool) (*FanoutEnd, error) {
	f, err := s.q.LockOpenAgentRunFanout(ctx, tx, runID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil // another replica has it, or it was decided
	}
	if err != nil {
		return nil, fmt.Errorf("lock fan-out: %w", err)
	}
	spec, err := decodeFanout(f.Spec)
	if err != nil {
		return nil, err
	}
	members, err := s.q.ListAgentRunFanoutMembers(ctx, tx, sqlc.ListAgentRunFanoutMembersParams{WithResults: true, FanoutRunID: runID})
	if err != nil {
		return nil, fmt.Errorf("list members: %w", err)
	}
	if f.CancelRequested {
		live, err := s.cancelMembers(ctx, tx, accountID, members)
		if err != nil || live > 0 {
			return nil, err
		}
		return s.endFanout(ctx, tx, accountID, runID, nil, Finish{State: StateCancelled, OutcomeCode: "cancelled"})
	}
	candidates, judge := fanoutRuns(members)
	step := agentfanout.Next(*spec, candidates, judge)
	if len(step.Test) > 0 || step.Judge || step.Start > 0 {
		// Like every run, a member does not start at the spend cap.
		if _, capped, err := s.spendCapReachedIn(ctx, tx, accountID); err != nil {
			return nil, err
		} else if capped {
			step = agentfanout.AtSpendCap(*spec, candidates)
		}
	}
	switch {
	case step.Start == 0:
	case f.ContextDeleted:
		step = step.WithoutStart("the run's context was deleted")
	case f.TooLateForAnother:
		step = step.WithoutStart("the workflow step stops waiting before another run could end")
	}
	for _, v := range step.Verdicts {
		verdict := api.AgentFanoutFailed
		switch {
		case v.Passed:
			verdict = api.AgentFanoutPassed
		case v.Stopped:
			verdict = api.AgentFanoutStopped
		}
		if err := s.q.JudgeAgentRunFanoutCandidate(ctx, tx, sqlc.JudgeAgentRunFanoutCandidateParams{Verdict: verdict,
			Reason: optText(v.Reason), RunID: v.CandidateRunID}); err != nil {
			return nil, fmt.Errorf("record verdict: %w", err)
		}
	}
	switch {
	case step.Winner != nil:
		return s.winFanout(ctx, tx, accountID, runID, *step.Winner, members, deliver, check)
	case step.Lost:
		message := fmt.Sprintf("none of the %d runs passed; see fanout.candidates for the reasons", len(candidates))
		if step.LostReason != "" {
			message += fmt.Sprintf(". %d of %d were started: %s", len(candidates), spec.Count, step.LostReason)
		}
		return s.endFanout(ctx, tx, accountID, runID, nil, Finish{State: StateFailed, OutcomeCode: "no_candidate_passed", OutcomeMessage: message})
	}
	if len(step.Stop) > 0 {
		dearer := slices.DeleteFunc(slices.Clone(members), func(m sqlc.ListAgentRunFanoutMembersRow) bool { return !slices.Contains(step.Stop, int(m.Ordinal)) })
		if _, err := s.cancelMembers(ctx, tx, accountID, dearer); err != nil {
			return nil, err
		}
	}
	if len(step.Test) == 0 && !step.Judge && step.Start == 0 {
		return nil, nil
	}
	version, err := s.version(ctx, tx, accountID, f.AgentID, int(f.AgentVersion))
	if err != nil {
		return nil, err
	}
	// Members of an admitted fan-out are not refused by the queue's limits.
	base := Admission{AccountID: accountID, TenantID: f.TenantID, Trigger: f.Trigger, Inputs: json.RawMessage(`{}`),
		AIBudgetMillicents: f.AiBudgetMillicents.Int64}
	for _, ordinal := range step.Test {
		if err := s.startTest(ctx, tx, base, f.AgentID, version, runID, *spec, candidates, ordinal); err != nil {
			return nil, err
		}
	}
	if step.Start > 0 {
		base.InputUntrusted, base.versionFixed = f.InputUntrusted, f.VersionFixed
		if agentfanout.Feedback(*spec) {
			ids := make([]string, len(candidates))
			for i, c := range candidates {
				ids[i] = c.ID
			}
			if base.InputUntrusted, err = s.anyTainted(ctx, tx, accountID, ids, base.InputUntrusted); err != nil {
				return nil, err
			}
		}
		return nil, s.startNextCandidate(ctx, tx, base, f.AgentID, version, runID, *spec, step.Start)
	}
	if step.Judge {
		return nil, s.startJudge(ctx, tx, base, f.AgentID, version, runID, *spec, append(candidatesPassed(candidates), step.Verdicts...))
	}
	return nil, nil
}

// anyTainted reports whether a candidate has read what an outsider may have
// written, or untrusted already holds. The next one reads what they left, so
// it starts tainted as a follow-up of theirs would.
func (s *Store) anyTainted(ctx context.Context, tx pgx.Tx, accountID string, runIDs []string, untrusted bool) (bool, error) {
	for _, runID := range runIDs {
		if untrusted {
			break
		}
		var err error
		if untrusted, err = s.q.RunTainted(ctx, tx, sqlc.RunTaintedParams{RunID: runID, AccountID: accountID}); err != nil {
			return false, fmt.Errorf("read the taint of candidate %s: %w", runID, err)
		}
	}
	return untrusted, nil
}

// earlierTries is what runID hears of the candidates before it: nil unless
// it is a later candidate of an escalation that passes that on.
func (s *Store) earlierTries(ctx context.Context, tx pgx.Tx, accountID, runID string) ([]agentfanout.EarlierTry, error) {
	m, err := s.q.GetAgentRunFanoutMember(ctx, tx, runID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read fan-out member: %w", err)
	}
	if m.Role != api.AgentFanoutCandidate || m.Ordinal < 2 {
		return nil, nil
	}
	f, err := s.readFanout(ctx, tx, accountID, m.FanoutRunID)
	if err != nil || f == nil || !agentfanout.Feedback(f.Spec) {
		return nil, err
	}
	// An agentd without feedback may have queued runID untainted after a
	// tainted try. It must not read what that one left.
	var before []string
	for _, c := range f.Members {
		if c.Role == api.AgentFanoutCandidate && c.Ordinal < int(m.Ordinal) {
			before = append(before, c.RunID)
		}
	}
	own, err := s.anyTainted(ctx, tx, accountID, []string{runID}, false)
	if err != nil {
		return nil, err
	}
	if tainted, err := s.anyTainted(ctx, tx, accountID, before, own); err != nil || tainted && !own {
		return nil, err
	}
	var tries []agentfanout.EarlierTry
	tests := map[int]string{}
	for _, c := range f.Members {
		if c.Role == api.AgentFanoutTest {
			tests[c.Ordinal] = c.RunID
		}
	}
	for _, c := range f.Members {
		if c.Role != api.AgentFanoutCandidate || c.Ordinal >= int(m.Ordinal) {
			continue
		}
		try := agentfanout.EarlierTry{Ordinal: c.Ordinal, Reason: c.Reason}
		out, err := s.outputs(ctx, tx, accountID, c.RunID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		try.Result = out.Result
		if c.State != StateSucceeded {
			try.Detail, try.RunOutput = c.OutcomeMessage, out.LogTail
		}
		if test := tests[c.Ordinal]; test != "" {
			out, err := s.outputs(ctx, tx, accountID, test)
			if err != nil && !errors.Is(err, ErrNotFound) {
				return nil, err
			}
			try.TestCommand, try.TestOutput = f.Spec.Test, out.LogTail
		}
		tries = append(tries, try)
	}
	return tries, nil
}

// startTest queues the test command on a copy of a candidate's files.
func (s *Store) startTest(ctx context.Context, tx pgx.Tx, a Admission, agentID string, version Version, runID string, spec api.AgentFanout, candidates []agentfanout.Candidate, ordinal int) error {
	i := slices.IndexFunc(candidates, func(c agentfanout.Candidate) bool { return c.Ordinal == ordinal })
	from, err := s.continued(ctx, tx, a.AccountID, agentID, candidates[i].ID)
	if err != nil {
		return err
	}
	if !from.available {
		// It expired between the run's end and now, or was pushed out by newer ones.
		if err := s.q.JudgeAgentRunFanoutCandidate(ctx, tx, sqlc.JudgeAgentRunFanoutCandidateParams{Verdict: api.AgentFanoutFailed,
			Reason: optText("the run's files are no longer kept for the test"), RunID: candidates[i].ID}); err != nil {
			return fmt.Errorf("record verdict: %w", err)
		}
		return nil
	}
	a.ContinueFrom, a.Checkout, a.InputUntrusted = candidates[i].ID, from.checkout, true
	a.member = &fanoutMember{fanoutRunID: runID, role: api.AgentFanoutTest, ordinal: ordinal, override: RunOverride{TestCommand: spec.Test}}
	if _, err := s.insertLinkedRun(ctx, tx, a, agentID, version, Offer{}); err != nil {
		return fmt.Errorf("start test of candidate %d: %w", ordinal, err)
	}
	return nil
}

// startJudge queues the run that compares the candidates that passed.
// agentd adds their files when it claims it. What they wrote may repeat
// what an outsider wrote, so the judge starts tainted.
func (s *Store) startJudge(ctx context.Context, tx pgx.Tx, a Admission, agentID string, version Version, runID string, spec api.AgentFanout, verdicts []agentfanout.Verdict) error {
	var ordinals []int
	for _, v := range verdicts {
		if v.Passed {
			ordinals = append(ordinals, v.Ordinal)
		}
	}
	slices.Sort(ordinals)
	judge := api.AgentFanoutJudge{}
	if spec.Judge != nil {
		judge = *spec.Judge
	}
	if judge.Preset == "" {
		// The preset's own command: the version's may be made for its task.
		judge.Preset = version.Harness.Preset
	}
	prompt := agentfanout.JudgePrompt(ordinals, judge.Instructions)
	a.Prompt, a.InputUntrusted = &prompt, true
	a.member = &fanoutMember{fanoutRunID: runID, role: api.AgentFanoutJudgeRun, override: RunOverride{Preset: judge.Preset, ModelsOnly: true}}
	if _, err := s.insertLinkedRun(ctx, tx, a, agentID, version, Offer{}); err != nil {
		return fmt.Errorf("start judge: %w", err)
	}
	return nil
}

func candidatesPassed(candidates []agentfanout.Candidate) []agentfanout.Verdict {
	var out []agentfanout.Verdict
	for _, c := range candidates {
		if c.Verdict == api.AgentFanoutPassed {
			out = append(out, agentfanout.Verdict{Ordinal: c.Ordinal, Passed: true, CandidateRunID: c.ID})
		}
	}
	return out
}

// winFanout cancels what still runs, and ends the run with the winner's
// outputs, which are then delivered as any run's are.
func (s *Store) winFanout(ctx context.Context, tx pgx.Tx, accountID, runID string, w agentfanout.Winner, members []sqlc.ListAgentRunFanoutMembersRow, deliver, check bool) (*FanoutEnd, error) {
	if _, err := s.cancelMembers(ctx, tx, accountID, members); err != nil {
		return nil, err
	}
	out, err := s.outputs(ctx, tx, accountID, w.RunID)
	if err != nil {
		return nil, err
	}
	exit := 0
	return s.endFanout(ctx, tx, accountID, runID, &w, Finish{State: StateSucceeded, ExitCode: &exit, Result: out.Result, Files: out.Files,
		LogTail: out.LogTail, LogTruncated: out.LogTruncated, DeliveriesOff: !deliver, OutcomeChecks: check})
}

func (s *Store) endFanout(ctx context.Context, tx pgx.Tx, accountID, runID string, w *agentfanout.Winner, f Finish) (*FanoutEnd, error) {
	decision := sqlc.DecideAgentRunFanoutParams{RunID: runID}
	end := &FanoutEnd{RunID: runID, State: f.State}
	if w != nil {
		decision.WinnerRunID, decision.PickedBy, decision.Reason = optText(w.RunID), optText(w.PickedBy), optText(w.Reason)
		end.PickedBy = w.PickedBy
	}
	if n, err := s.q.DecideAgentRunFanout(ctx, tx, decision); err != nil || n != 1 {
		return nil, fmt.Errorf("decide fan-out: %w", fenced(n, err, "decide"))
	}
	if err := s.q.ExpireFanoutWorkspaces(ctx, tx, sqlc.ExpireFanoutWorkspacesParams{FanoutRunID: runID,
		Choosable: f.State != StateCancelled, LoserHours: int32(api.AgentFanoutLoserWorkspaceHours)}); err != nil {
		return nil, fmt.Errorf("expire the workspaces of the losers: %w", err)
	}
	if err := s.q.ExpireFanoutCheckpoints(ctx, tx, runID); err != nil {
		return nil, fmt.Errorf("expire the checkpoints of the losers: %w", err)
	}
	outputs, err := outputRow(accountID, runID, f)
	if err != nil {
		return nil, err
	}
	enter := enterRun{
		verifying: func() (int64, error) {
			return s.q.EnterAgentRunFanoutVerifying(ctx, tx, sqlc.EnterAgentRunFanoutVerifyingParams{ExitCode: optPtrInt(f.ExitCode), RunID: runID})
		},
		delivering: func() (int64, error) {
			return s.q.EnterAgentRunFanoutDelivering(ctx, tx, sqlc.EnterAgentRunFanoutDeliveringParams{ExitCode: optPtrInt(f.ExitCode), RunID: runID})
		},
	}
	delivering, err := s.beginDelivering(ctx, tx, accountID, runID, f, outputs, enter)
	if err != nil || delivering {
		return end, err
	}
	n, err := s.q.FinishAgentRunFanout(ctx, tx, sqlc.FinishAgentRunFanoutParams{State: f.State, OutcomeCode: optText(f.OutcomeCode),
		OutcomeMessage: optText(f.OutcomeMessage), ExitCode: optPtrInt(f.ExitCode), RunID: runID})
	if err := fenced(n, err, "finish fan-out"); err != nil {
		return nil, err
	}
	if err := s.q.InsertAgentRunOutputs(ctx, tx, outputs); err != nil {
		return nil, fmt.Errorf("store outputs: %w", err)
	}
	return end, s.notifyFinished(ctx, tx, accountID, runID)
}

// cancelMembers stops the members that still run and reports how many of
// them agentd has yet to end.
func (s *Store) cancelMembers(ctx context.Context, tx pgx.Tx, accountID string, members []sqlc.ListAgentRunFanoutMembersRow) (live int, err error) {
	for _, m := range members {
		if terminalState(m.State) {
			continue
		}
		n, err := s.q.CancelQueuedAgentRun(ctx, tx, sqlc.CancelQueuedAgentRunParams{RunID: m.RunID, AccountID: accountID})
		if err != nil {
			return 0, fmt.Errorf("cancel queued member: %w", err)
		}
		if n > 0 {
			continue
		}
		if n, err = s.q.RequestAgentRunCancel(ctx, tx, sqlc.RequestAgentRunCancelParams{RunID: m.RunID, AccountID: accountID}); err != nil {
			return 0, fmt.Errorf("cancel member: %w", err)
		}
		live += int(n)
	}
	return live, nil
}

// fanoutRuns turns the members into what the decision reads.
func fanoutRuns(members []sqlc.ListAgentRunFanoutMembersRow) (candidates []agentfanout.Candidate, judge *agentfanout.Run) {
	tests := map[int16]*agentfanout.Run{}
	for _, m := range members {
		run := agentfanout.Run{ID: m.RunID, Finished: terminalState(m.State), Succeeded: m.State == StateSucceeded,
			Outcome: m.OutcomeCode.String, Result: m.Result}
		if run.Outcome == "" && !run.Succeeded && m.State != StateFailed {
			run.Outcome = m.State
		}
		if m.ExitCode.Valid {
			code := int(m.ExitCode.Int32)
			run.ExitCode = &code
		}
		switch m.Role {
		case api.AgentFanoutTest:
			tests[m.Ordinal] = &run
		case api.AgentFanoutJudgeRun:
			judge = &run
		default:
			c := agentfanout.Candidate{Run: run, Ordinal: int(m.Ordinal), Verdict: m.Verdict, Reason: m.Reason,
				SpentMillicents: m.SpentMillicents, HeldMillicents: m.HeldMillicents, BudgetMillicents: m.BudgetMillicents, FinishedAt: m.FinishedAt.Time}
			if m.RunningAt.Valid && m.FinishedAt.Valid {
				c.Took = m.FinishedAt.Time.Sub(m.RunningAt.Time)
			}
			if m.WorkspaceStatus != "kept" {
				c.NoFiles = "not_kept"
				if m.WorkspaceReason != "" {
					c.NoFiles = m.WorkspaceReason
				}
			}
			candidates = append(candidates, c)
		}
	}
	for i := range candidates {
		candidates[i].Test = tests[int16(candidates[i].Ordinal)]
	}
	return candidates, judge
}

// JudgeInputs is what a judge compares: the task as the candidates got it,
// and the outputs of those that passed, by ordinal.
type JudgeInputs struct {
	Task       string
	Candidates map[int]Outputs
}

// JudgeInputs reads what the judge runID compares.
func (s *Store) JudgeInputs(ctx context.Context, accountID, runID string) (JudgeInputs, error) {
	m, err := s.member(ctx, s.pool, runID)
	if err != nil {
		return JudgeInputs{}, err
	}
	if m == nil || m.Role != api.AgentFanoutJudgeRun {
		return JudgeInputs{}, ErrNotFound
	}
	run, err := s.Run(ctx, accountID, m.RunID)
	if err != nil {
		return JudgeInputs{}, err
	}
	version, err := s.version(ctx, s.pool, accountID, run.AgentID, run.AgentVersion)
	if err != nil {
		return JudgeInputs{}, err
	}
	in := JudgeInputs{Task: agentharness.RenderPrompt(version.PromptTemplate, run.Prompt, run.Inputs), Candidates: map[int]Outputs{}}
	for _, c := range run.Fanout.Members {
		if c.Role != api.AgentFanoutCandidate || c.Verdict != api.AgentFanoutPassed {
			continue
		}
		if in.Candidates[c.Ordinal], err = s.outputs(ctx, s.pool, accountID, c.RunID); err != nil {
			return JudgeInputs{}, err
		}
	}
	return in, nil
}

// outputRow is the row that stores a finished run's outputs.
func outputRow(accountID, runID string, f Finish) (sqlc.InsertAgentRunOutputsParams, error) {
	files, err := json.Marshal(nonNilFiles(f.Files))
	if err != nil {
		return sqlc.InsertAgentRunOutputsParams{}, fmt.Errorf("encode output files: %w", err)
	}
	var result []byte
	if len(f.Result) > 0 {
		result = f.Result
	}
	return sqlc.InsertAgentRunOutputsParams{RunID: runID, AccountID: accountID, Result: result, Files: files,
		LogTail: f.LogTail, LogTruncated: f.LogTruncated}, nil
}
