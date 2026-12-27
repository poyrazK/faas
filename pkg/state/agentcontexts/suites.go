package agentcontexts

// Suite evaluations (ADR-20261218233807 §7.3, amendment 8). A suite runs
// each task as trials in sandbox sessions started from one checkpoint, for
// the live version and a candidate; apid records it and works its trials.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts/sqlc"
)

// ErrSuitesLimit means the account started api.AgentContextSuitesPerDay
// suites in the last 24 hours.
var ErrSuitesLimit = errors.New("agentcontexts: suite limit reached")

// suiteSpec is the stored part of a request that the worker reads back.
type suiteSpec struct {
	Run   []string                    `json:"run,omitempty"`
	Agent string                      `json:"agent,omitempty"`
	Tasks []api.AgentContextSuiteTask `json:"tasks"`
}

// SuiteRunKey is the context-run key of a suite's trial; the trial's
// session gets it as GREGALE_CONTEXT_RUN.
func SuiteRunKey(suiteID string, n int) string {
	return fmt.Sprintf("suite-%s-%d", suiteID, n)
}

// CreateSuite records a suite evaluation of a candidate against the live
// version, with one queued trial per task, arm and repetition. The caller
// has checked that checkpoint names a ready checkpoint of the account.
func (s *Store) CreateSuite(ctx context.Context, accountID, name string, req api.AgentContextSuiteRequest) (api.AgentContextSuite, error) {
	if p := req.Problem(); p != "" {
		return api.AgentContextSuite{}, invalid("", "%s", p)
	}
	req = req.Normalized()
	pkg, version, err := s.candidate(ctx, accountID, name, req.Version, req.Proposal)
	if err != nil {
		return api.AgentContextSuite{}, err
	}
	var out api.AgentContextSuite
	err = s.write(ctx, accountID, func(tx pgx.Tx, acct pgtype.UUID) error {
		n, err := s.q.CountSuitesSince(ctx, tx, sqlc.CountSuitesSinceParams{AccountID: acct,
			Since: pgtype.Timestamptz{Time: time.Now().Add(-24 * time.Hour), Valid: true}})
		if err != nil {
			return err
		}
		if n >= api.AgentContextSuitesPerDay {
			return ErrSuitesLimit
		}
		row, err := s.insertSuite(ctx, tx, acct, pkg.ID, pkg.LiveVersion.Int32, int32(version), req)
		if err != nil {
			return err
		}
		out, err = suiteView(row, name)
		return err
	})
	return out, err
}

// insertSuite stores a normalized request's suite and queues its trials.
func (s *Store) insertSuite(ctx context.Context, tx pgx.Tx, acct, pkgID pgtype.UUID, base, candidate int32, req api.AgentContextSuiteRequest) (sqlc.AgentContextSuite, error) {
	spec, err := json.Marshal(suiteSpec{Run: req.Run, Agent: req.Agent, Tasks: req.Tasks})
	if err != nil {
		return sqlc.AgentContextSuite{}, fmt.Errorf("encode suite spec: %w", err)
	}
	row, err := s.q.InsertSuite(ctx, tx, sqlc.InsertSuiteParams{AccountID: acct, PackageID: pkgID,
		BaseVersion: base, CandidateVersion: candidate, Checkpoint: req.Checkpoint, Runner: req.Runner(),
		Spec: spec, Trials: int32(*req.Trials), TimeoutSeconds: int32(*req.TimeoutSeconds),
		MaxSuccessRateDrop: int32(*req.MaxSuccessRateDrop)})
	if err != nil {
		return row, err
	}
	return row, s.insertSuiteTrials(ctx, tx, row, len(req.Tasks))
}

// insertSuiteTrials queues the suite's trials. Arms alternate trial by
// trial, so a suite cancelled or failing part-way has run both about
// equally.
func (s *Store) insertSuiteTrials(ctx context.Context, tx pgx.Tx, suite sqlc.AgentContextSuite, tasks int) error {
	arms := []struct {
		arm     string
		version int32
	}{{api.AgentContextSuiteArmLive, suite.BaseVersion}, {api.AgentContextSuiteArmCandidate, suite.CandidateVersion}}
	n := 0
	for rep := 0; rep < int(suite.Trials); rep++ {
		for task := 0; task < tasks; task++ {
			for _, a := range arms {
				n++
				if err := s.q.InsertSuiteTrial(ctx, tx, sqlc.InsertSuiteTrialParams{SuiteID: suite.ID, N: int32(n), Task: int32(task),
					Arm: a.arm, Version: a.version, RunKey: SuiteRunKey(idString(suite.ID), n)}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func suiteView(r sqlc.AgentContextSuite, name string) (api.AgentContextSuite, error) {
	var spec suiteSpec
	if err := json.Unmarshal(r.Spec, &spec); err != nil {
		return api.AgentContextSuite{}, fmt.Errorf("decode suite %s spec: %w", idString(r.ID), err)
	}
	out := api.AgentContextSuite{ID: idString(r.ID), Package: name, BaseVersion: int(r.BaseVersion),
		CandidateVersion: int(r.CandidateVersion), Checkpoint: r.Checkpoint, Runner: r.Runner, Run: spec.Run, Agent: spec.Agent,
		Tasks: spec.Tasks, Trials: int(r.Trials), TimeoutSeconds: int(r.TimeoutSeconds),
		MaxSuccessRateDrop: int(r.MaxSuccessRateDrop), State: r.State, CancelRequested: r.CancelRequested,
		ErrorCode: r.ErrorCode, CreatedAt: r.CreatedAt.Time}
	if r.Pass.Valid {
		pass := r.Pass.Bool
		out.Pass = &pass
	}
	if r.FinishedAt.Valid {
		at := r.FinishedAt.Time
		out.FinishedAt = &at
	}
	return out, nil
}

// SuiteSuccessRate is passed trials in percent of those that passed or
// failed, and whether any did.
func SuiteSuccessRate(passed, failed int) (int, bool) {
	if passed+failed == 0 {
		return 0, false
	}
	return passed * 100 / (passed + failed), true
}

// SuitePasses is the suite's verdict: the candidate passes when both arms
// have trials that passed or failed and the candidate's success rate is not
// more than drop percentage points below live's.
func SuitePasses(live, candidate api.AgentContextSuiteArm, drop int) bool {
	l, lok := SuiteSuccessRate(live.Passed, live.Failed)
	c, cok := SuiteSuccessRate(candidate.Passed, candidate.Failed)
	return lok && cok && c >= l-drop
}

func timePtr(v pgtype.Timestamptz) *time.Time {
	if !v.Valid {
		return nil
	}
	return &v.Time
}

// addSuiteTrials fills a suite's trial list and both arms' totals.
func addSuiteTrials(out *api.AgentContextSuite, rows []sqlc.AgentContextSuiteTrial) {
	live := &api.AgentContextSuiteArm{Version: out.BaseVersion}
	candidate := &api.AgentContextSuiteArm{Version: out.CandidateVersion}
	for _, t := range rows {
		task := ""
		if int(t.Task) < len(out.Tasks) {
			task = out.Tasks[t.Task].Name
		}
		trial := api.AgentContextSuiteTrial{N: int(t.N), Task: task, Arm: t.Arm, Version: int(t.Version), State: t.State,
			RunKey: t.RunKey, RunExitCode: intPtr(t.RunExit), CheckExitCode: intPtr(t.CheckExit), InputTokens: t.InputTokens,
			CostMillicents: t.CostMillicents, Error: t.Error, StartedAt: timePtr(t.StartedAt), FinishedAt: timePtr(t.FinishedAt)}
		if t.SandboxID.Valid {
			trial.SandboxID = idString(t.SandboxID)
		}
		out.TrialList = append(out.TrialList, trial)
		arm := live
		if t.Arm == api.AgentContextSuiteArmCandidate {
			arm = candidate
		}
		switch t.State {
		case api.AgentContextSuiteTrialPassed:
			arm.Passed++
		case api.AgentContextSuiteTrialFailed:
			arm.Failed++
		case api.AgentContextSuiteTrialError:
			arm.Errors++
		default:
			continue
		}
		arm.Trials++
		arm.InputTokens += t.InputTokens
		arm.CostMillicents += t.CostMillicents
	}
	live.SuccessRate, _ = SuiteSuccessRate(live.Passed, live.Failed)
	candidate.SuccessRate, _ = SuiteSuccessRate(candidate.Passed, candidate.Failed)
	out.Live, out.Candidate = live, candidate
}

// ListSuites lists a package's suites, newest first, without their trials.
func (s *Store) ListSuites(ctx context.Context, accountID, name string) ([]api.AgentContextSuite, error) {
	p, _, err := s.pkg(ctx, s.pool, accountID, name)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListSuites(ctx, s.pool, sqlc.ListSuitesParams{PackageID: p.ID, Lim: api.AgentContextSuitesListMax})
	if err != nil {
		return nil, err
	}
	out := make([]api.AgentContextSuite, 0, len(rows))
	for _, r := range rows {
		v, err := suiteView(r, name)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// Suite returns one suite with its trials and both arms' totals.
func (s *Store) Suite(ctx context.Context, accountID, name, suiteID string) (api.AgentContextSuite, error) {
	p, _, err := s.pkg(ctx, s.pool, accountID, name)
	if err != nil {
		return api.AgentContextSuite{}, err
	}
	sid, err := id(suiteID)
	if err != nil {
		return api.AgentContextSuite{}, ErrNotFound
	}
	row, err := s.q.GetSuite(ctx, s.pool, sqlc.GetSuiteParams{ID: sid, PackageID: p.ID})
	if err != nil {
		return api.AgentContextSuite{}, notFound(err)
	}
	return s.suiteWithTrials(ctx, row, name)
}

func (s *Store) suiteWithTrials(ctx context.Context, row sqlc.AgentContextSuite, name string) (api.AgentContextSuite, error) {
	out, err := suiteView(row, name)
	if err != nil {
		return out, err
	}
	trials, err := s.q.SuiteTrials(ctx, s.pool, row.ID)
	if err != nil {
		return out, err
	}
	addSuiteTrials(&out, trials)
	return out, nil
}

// CancelSuite asks a pending or running suite to stop. A pending suite
// ends at once; a running one ends when its worker has closed the trials'
// sessions. A finished suite is not found.
func (s *Store) CancelSuite(ctx context.Context, accountID, name, suiteID string) (api.AgentContextSuite, error) {
	sid, err := id(suiteID)
	if err != nil {
		return api.AgentContextSuite{}, ErrNotFound
	}
	var row sqlc.AgentContextSuite
	err = s.write(ctx, accountID, func(tx pgx.Tx, acct pgtype.UUID) error {
		p, err := s.q.PackageByName(ctx, tx, sqlc.PackageByNameParams{AccountID: acct, Name: name})
		if err != nil {
			return notFound(err)
		}
		if row, err = s.q.RequestSuiteCancel(ctx, tx, sqlc.RequestSuiteCancelParams{ID: sid, PackageID: p.ID}); err != nil {
			return notFound(err)
		}
		return s.q.CancelQueuedSuiteTrials(ctx, tx, sid)
	})
	if err != nil {
		return api.AgentContextSuite{}, err
	}
	return s.suiteWithTrials(ctx, row, name)
}

// SweepSuites removes finished suites older than
// api.AgentContextSuiteRetentionDays, at most batch of them.
func (s *Store) SweepSuites(ctx context.Context, now time.Time, batch int) (int64, error) {
	return s.q.SweepSuites(ctx, s.pool, sqlc.SweepSuitesParams{
		Cutoff: pgtype.Timestamptz{Time: now.AddDate(0, 0, -api.AgentContextSuiteRetentionDays), Valid: true},
		Batch:  int32(batch)})
}
