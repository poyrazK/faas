package agentcontexts

// The store side of the suite worker (ADR-20261218233807 §7.3, amendment
// 8): apid claims a trial, steps it and records the step under a lease.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts/sqlc"
)

// ErrSuiteLeaseLost means another worker took the trial, or it was ended.
var ErrSuiteLeaseLost = errors.New("agentcontexts: suite trial lease lost")

// Suite trial phases. A trial's outcome is decided before its session is
// closed, so the close phase carries it.
const (
	SuitePhaseProvision = "provision"
	SuitePhaseDeliver   = "deliver"
	SuitePhaseRun       = "run"
	SuitePhaseCheck     = "check"
	SuitePhaseClose     = "close"
)

// SuiteDispatching is a trial's handle while its command is being
// dispatched; a worker that finds it did not see the dispatch answer.
const SuiteDispatching = "?"

// SuiteTrialWork is a claimed trial with what its worker needs of the suite.
type SuiteTrialWork struct {
	SuiteID, AccountID, Package, Checkpoint string
	// SourceName is the package's directory on a hosted agent's /context
	// drive: the package's name, also when a pull request check runs a
	// scratch copy of it.
	SourceName                 string
	N, Version, TimeoutSeconds int
	Arm, RunKey, Owner         string
	CancelRequested            bool
	Run                        []string
	// Agent is the hosted agent a trial runs instead of Run, AgentVersion its
	// version (0: the released one) and Case the test case of it that the
	// trial runs; nil when the trial's prompt is Task's.
	Agent        string
	AgentVersion int
	Case         *api.AgentTest
	Task         api.AgentContextSuiteTask
	// The step state the worker changes and saves.
	Phase, Outcome, SandboxID, Handle, Error string
	RunExit, CheckExit                       *int
}

func pgInt(v *int) pgtype.Int4 {
	if v == nil {
		return pgtype.Int4{}
	}
	return pgtype.Int4{Int32: int32(*v), Valid: true}
}

// ClaimSuiteTrial leases one trial to owner: a running one that is due, or
// a queued one of a suite running fewer than
// api.AgentContextSuiteConcurrentTrials. ErrNotFound means none is due.
func (s *Store) ClaimSuiteTrial(ctx context.Context, owner string, commands, agents bool) (SuiteTrialWork, error) {
	var out SuiteTrialWork
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.q.ClaimSuiteTrial(ctx, tx, sqlc.ClaimSuiteTrialParams{Owner: owner,
			LeaseSeconds: api.AgentContextSuiteLeaseSeconds, Concurrent: api.AgentContextSuiteConcurrentTrials,
			Commands: commands, Agents: agents})
		if err != nil {
			return notFound(err)
		}
		if err := s.q.StartSuite(ctx, tx, t.SuiteID); err != nil {
			return err
		}
		row, err := s.q.SuiteForWork(ctx, tx, t.SuiteID)
		if err != nil {
			return err
		}
		suite := row.AgentContextSuite
		var spec suiteSpec
		if err := json.Unmarshal(suite.Spec, &spec); err != nil || int(t.Task) >= len(spec.Tasks) {
			return fmt.Errorf("suite %s: unreadable spec for task %d: %w", idString(suite.ID), t.Task, err)
		}
		out = SuiteTrialWork{SuiteID: idString(suite.ID), AccountID: idString(suite.AccountID), Package: row.Name,
			SourceName: row.Name,
			Checkpoint: suite.Checkpoint, N: int(t.N), Version: int(t.Version), TimeoutSeconds: int(suite.TimeoutSeconds), Arm: t.Arm,
			RunKey: t.RunKey, Owner: owner, CancelRequested: suite.CancelRequested, Run: spec.Run, Agent: spec.Agent, Task: spec.Tasks[t.Task],
			Phase: t.Phase, Outcome: t.Outcome, Handle: t.Handle, Error: t.Error, RunExit: intPtr(t.RunExit), CheckExit: intPtr(t.CheckExit)}
		out.AgentVersion = spec.AgentVersion
		if int(t.Task) < len(spec.Cases) {
			out.Case = &spec.Cases[t.Task]
		}
		if row.CheckOf.Valid {
			out.SourceName = row.CheckOf.String
		}
		if t.SandboxID.Valid {
			out.SandboxID = idString(t.SandboxID)
		}
		return nil
	})
	return out, err
}

func (w SuiteTrialWork) key() (suite, sandbox pgtype.UUID, err error) {
	if suite, err = id(w.SuiteID); err != nil {
		return suite, sandbox, err
	}
	if w.SandboxID != "" {
		sandbox, err = id(w.SandboxID)
	}
	return suite, sandbox, err
}

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// SaveSuiteTrial records a trial's step; the trial is visited again after
// delaySeconds. ErrSuiteLeaseLost means the step is not recorded.
func (s *Store) SaveSuiteTrial(ctx context.Context, w SuiteTrialWork, delaySeconds int) error {
	suite, sandbox, err := w.key()
	if err != nil {
		return err
	}
	n, err := s.q.SaveSuiteTrial(ctx, s.pool, sqlc.SaveSuiteTrialParams{SuiteID: suite, N: int32(w.N), Owner: w.Owner, Phase: w.Phase,
		Outcome: w.Outcome, SandboxID: sandbox, Handle: w.Handle, RunExit: pgInt(w.RunExit), CheckExit: pgInt(w.CheckExit),
		Error: clip(w.Error, 512), DelaySeconds: int32(delaySeconds)})
	if err == nil && n == 0 {
		return ErrSuiteLeaseLost
	}
	return err
}

// FinishSuiteTrial ends a trial with w.Outcome and copies its context
// run's tokens and cost.
func (s *Store) FinishSuiteTrial(ctx context.Context, w SuiteTrialWork) error {
	suite, _, err := w.key()
	if err != nil {
		return err
	}
	n, err := s.q.FinishSuiteTrial(ctx, s.pool, sqlc.FinishSuiteTrialParams{SuiteID: suite, N: int32(w.N), Owner: w.Owner,
		State: w.Outcome, RunExit: pgInt(w.RunExit), CheckExit: pgInt(w.CheckExit), Error: clip(w.Error, 512)})
	if err == nil && n == 0 {
		return ErrSuiteLeaseLost
	}
	return err
}

// FinishSuites ends up to limit suites that have no trial left to run:
// cancelled when that was asked, else done with the verdict, or failed
// when an arm has no trial that passed or failed. It returns how many.
func (s *Store) FinishSuites(ctx context.Context, limit int) (int, error) {
	rows, err := s.q.SuitesToFinish(ctx, s.pool, int32(limit))
	if err != nil {
		return 0, err
	}
	done := 0
	for _, row := range rows {
		view, err := s.suiteWithTrials(ctx, row, "")
		if err != nil {
			return done, err
		}
		arg := sqlc.FinishSuiteParams{ID: row.ID, State: api.AgentContextSuiteDone}
		_, liveOK := SuiteSuccessRate(view.Live.Passed, view.Live.Failed)
		_, candidateOK := SuiteSuccessRate(view.Candidate.Passed, view.Candidate.Failed)
		switch {
		case row.CancelRequested:
			arg.State, arg.ErrorCode = api.AgentContextSuiteCancelled, row.ErrorCode
		case !liveOK || !candidateOK:
			arg.State, arg.ErrorCode = api.AgentContextSuiteFailed, "agent_context_suite_no_results"
		default:
			arg.Pass = pgtype.Bool{Bool: SuitePasses(*view.Live, *view.Candidate, int(row.MaxSuccessRateDrop)), Valid: true}
		}
		if row.Runner == api.AgentContextSuiteRunnerAgent {
			if err := s.deleteSuiteContexts(ctx, idString(row.AccountID), idString(row.ID)); err != nil {
				return done, err
			}
		}
		n, err := s.q.FinishSuite(ctx, s.pool, arg)
		if err != nil {
			return done, err
		}
		done += int(n)
	}
	return done, nil
}

// SuiteContextFiles is a package version's resolved files with the
// generated index, as a suite trial's session gets them.
func (s *Store) SuiteContextFiles(ctx context.Context, accountID, name string, version int) (map[string][]byte, error) {
	res, bodies, err := s.PackageFiles(ctx, accountID, name, version)
	if err != nil {
		return nil, err
	}
	out := make(map[string][]byte, len(res.Files)+1)
	for _, f := range res.Files {
		out[f.Path] = bodies[f.SHA256]
	}
	out["INDEX.md"] = []byte(agentcontext.RenderIndex(res))
	return out, nil
}

// NewSuiteOwner names a worker for trial leases.
func NewSuiteOwner() string { return uuid.NewString() }
