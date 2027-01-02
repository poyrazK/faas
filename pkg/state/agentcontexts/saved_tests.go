// adr: 20261218233807
package agentcontexts

// Saved tests (ADR-20261218233807 amendment 18): a package's own suite. A
// person writes its tasks from runs that failed, or it runs the test cases of
// a hosted agent. Once automatic it runs on every ready proposal and, in
// place of check settings, on pull requests. Its result blocks nothing.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts/sqlc"
)

var (
	// ErrSuiteAgent means the hosted agent a suite names cannot be tested:
	// it is gone, or its app has not released it.
	ErrSuiteAgent = errors.New("agentcontexts: the suite's hosted agent cannot run")
	// ErrNoCases means the hosted agent has no test case that must pass.
	ErrNoCases = errors.New("agentcontexts: the hosted agent has no required test case")
	// ErrNoSavedTests means the package has no saved tests to add a task to.
	ErrNoSavedTests = errors.New("agentcontexts: the package has no saved tests")
	// ErrTestTask means a task's name is taken, or the change leaves none.
	ErrTestTask = errors.New("agentcontexts: the saved tests cannot change so")
	// errProposalTaken means another pass decided the proposal's tests.
	errProposalTaken = errors.New("agentcontexts: the proposal's tests were decided")
)

const suiteSpendingLimit = "agent_context_suite_spending_limit"

// SuiteAgent is the version of a hosted agent that a suite runs, and its test
// cases.
type SuiteAgent struct {
	Version int
	Cases   []api.AgentTest
}

// WithSuiteAgents returns the store with the lookup of hosted agents, whose
// versions another store owns. An agent that cannot run is an ErrSuiteAgent.
func (s *Store) WithSuiteAgents(f func(ctx context.Context, accountID, agent string) (SuiteAgent, error)) *Store {
	s.suiteAgents = f
	return s
}

// suitePlan is a suite with what its hosted agent adds, as it will run.
type suitePlan struct {
	req  api.AgentContextSuiteRequest
	spec suiteSpec
	// automatic suites have a model cost limit.
	automatic bool
	maxCost   int64
}

// planSuite settles what a suite runs. A hosted agent without tasks runs its
// required test cases, copied so that a release meanwhile changes nothing.
func (s *Store) planSuite(ctx context.Context, accountID string, req api.AgentContextSuiteRequest) (suitePlan, error) {
	p := suitePlan{req: req.Normalized()}
	p.spec = suiteSpec{Run: req.Run, Agent: req.Agent, Tasks: req.Tasks}
	if req.Agent == "" {
		return p, nil
	}
	if s.suiteAgents == nil {
		if len(req.Tasks) == 0 {
			return p, fmt.Errorf("%w: hosted agents are unavailable on this host", ErrSuiteAgent)
		}
		return p, nil
	}
	a, err := s.suiteAgents(ctx, accountID, req.Agent)
	if err != nil {
		return p, err
	}
	p.spec.AgentVersion = a.Version
	if len(req.Tasks) > 0 {
		return p, nil
	}
	for _, c := range a.Cases {
		if !c.Advisory {
			p.spec.Cases = append(p.spec.Cases, c)
			p.spec.Tasks = append(p.spec.Tasks, api.AgentContextSuiteTask{Name: c.Name})
		}
	}
	if len(p.spec.Cases) == 0 {
		return p, ErrNoCases
	}
	if n := len(p.spec.Cases) * *p.req.Trials * 2; n > api.AgentContextSuiteTrialsMax {
		return p, invalid("", "%d test cases x trials x 2 versions is %d trials; a suite runs at most %d", len(p.spec.Cases), n, api.AgentContextSuiteTrialsMax)
	}
	return p, nil
}

func testsView(r sqlc.AgentContextSavedTest, name string) (api.AgentContextTests, error) {
	out := api.AgentContextTests{Package: name, Automatic: r.AutomaticSince.Valid, AutomaticSince: timePtr(r.AutomaticSince), MaxCostMillicents: r.MaxCostMillicents}
	if err := json.Unmarshal(r.Suite, &out.Suite); err != nil {
		return out, fmt.Errorf("decode saved tests of %s: %w", name, err)
	}
	return out, nil
}

// PutTests saves or replaces a package's tests. The caller has checked the
// suite's checkpoint or agent. Turning automatic off stops what started by
// itself.
func (s *Store) PutTests(ctx context.Context, accountID, name string, req api.PutAgentContextTestsRequest) (api.AgentContextTests, error) {
	if p := req.Problem(); p != "" {
		return api.AgentContextTests{}, invalid("", "%s", p)
	}
	settings := req.Checks()
	if _, err := s.planSuite(ctx, accountID, settings.Suite); err != nil {
		return api.AgentContextTests{}, err
	}
	raw, err := json.Marshal(settings.Suite)
	if err != nil {
		return api.AgentContextTests{}, fmt.Errorf("encode saved tests: %w", err)
	}
	err = s.write(ctx, accountID, func(tx pgx.Tx, _ pgtype.UUID) error {
		pkg, acct, err := s.pkg(ctx, tx, accountID, name)
		if err != nil {
			return err
		}
		if err := s.q.PutSavedTests(ctx, tx, sqlc.PutSavedTestsParams{PackageID: pkg.ID, Suite: raw, MaxCostMillicents: settings.MaxCostMillicents, Automatic: req.Automatic}); err != nil || req.Automatic {
			return err
		}
		return s.stopAutomatic(ctx, tx, acct, pkg)
	})
	if err != nil {
		return api.AgentContextTests{}, err
	}
	return s.Tests(ctx, accountID, name)
}

// Tests returns a package's saved tests.
func (s *Store) Tests(ctx context.Context, accountID, name string) (api.AgentContextTests, error) {
	pkg, _, err := s.pkg(ctx, s.pool, accountID, name)
	if err != nil {
		return api.AgentContextTests{}, err
	}
	row, err := s.q.SavedTests(ctx, s.pool, pkg.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return api.AgentContextTests{Package: name}, nil
	}
	if err != nil {
		return api.AgentContextTests{}, err
	}
	return testsView(row, name)
}

// DeleteTests removes a package's saved tests and stops what started by
// itself.
func (s *Store) DeleteTests(ctx context.Context, accountID, name string) error {
	return s.write(ctx, accountID, func(tx pgx.Tx, _ pgtype.UUID) error {
		pkg, acct, err := s.pkg(ctx, tx, accountID, name)
		if err != nil {
			return err
		}
		if n, err := s.q.DeleteSavedTests(ctx, tx, pkg.ID); err != nil || n == 0 {
			return err
		}
		return s.stopAutomatic(ctx, tx, acct, pkg)
	})
}

// stopAutomatic cancels a package's automatic suites, and the pull request
// checks that ran the saved tests because it has no settings for them.
func (s *Store) stopAutomatic(ctx context.Context, tx pgx.Tx, acct pgtype.UUID, pkg sqlc.AgentContextPackage) error {
	ids, err := s.q.OpenAutomaticSuites(ctx, tx, pkg.ID)
	if err != nil {
		return err
	}
	for _, sid := range ids {
		if err := s.stopSuite(ctx, tx, sid, pkg.ID); err != nil {
			return err
		}
	}
	own, err := s.q.GitChecks(ctx, tx, sqlc.GitChecksParams{AccountID: acct, Name: pkg.Name})
	if errors.Is(err, pgx.ErrNoRows) || err == nil && len(own) > 0 {
		return nil
	}
	if err != nil {
		return err
	}
	return s.cancelChecks(ctx, tx, acct, pkg.Name, 0, "Automatic tests were turned off for the package.")
}

// stopSuite asks an open suite to stop; one that ended stays as it is.
func (s *Store) stopSuite(ctx context.Context, tx pgx.Tx, suiteID, pkgID pgtype.UUID) error {
	if _, err := s.q.RequestSuiteCancel(ctx, tx, sqlc.RequestSuiteCancelParams{ID: suiteID, PackageID: pkgID}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		return err
	}
	return s.q.CancelQueuedSuiteTrials(ctx, tx, suiteID)
}

// AddTestTask adds a task to the saved tests of a package whose suite runs a
// command or tasks; the test cases of a hosted agent are in gregale.yaml.
func (s *Store) AddTestTask(ctx context.Context, accountID, name string, task api.AgentContextSuiteTask) (api.AgentContextTests, error) {
	return s.editTests(ctx, accountID, name, func(suite *api.AgentContextSuiteRequest) error {
		if suite.Agent != "" && len(suite.Tasks) == 0 {
			return fmt.Errorf("%w: they are the test cases of agent %s; add one with gregale agent capture", ErrTestTask, suite.Agent)
		}
		if slices.ContainsFunc(suite.Tasks, func(t api.AgentContextSuiteTask) bool { return t.Name == task.Name }) {
			return fmt.Errorf("%w: a task named %s is saved", ErrTestTask, task.Name)
		}
		suite.Tasks = append(suite.Tasks, task)
		return nil
	})
}

// RemoveTestTask removes a task from a package's saved tests.
func (s *Store) RemoveTestTask(ctx context.Context, accountID, name, task string) (api.AgentContextTests, error) {
	return s.editTests(ctx, accountID, name, func(suite *api.AgentContextSuiteRequest) error {
		i := slices.IndexFunc(suite.Tasks, func(t api.AgentContextSuiteTask) bool { return t.Name == task })
		if i < 0 {
			return ErrNotFound
		}
		if len(suite.Tasks) == 1 {
			return fmt.Errorf("%w: %s is the last task; remove the saved tests instead", ErrTestTask, task)
		}
		suite.Tasks = slices.Delete(suite.Tasks, i, i+1)
		return nil
	})
}

func (s *Store) editTests(ctx context.Context, accountID, name string, edit func(*api.AgentContextSuiteRequest) error) (api.AgentContextTests, error) {
	err := s.write(ctx, accountID, func(tx pgx.Tx, _ pgtype.UUID) error {
		pkg, _, err := s.pkg(ctx, tx, accountID, name)
		if err != nil {
			return err
		}
		row, err := s.q.SavedTests(ctx, tx, pkg.ID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoSavedTests
		}
		if err != nil {
			return err
		}
		t, err := testsView(row, name)
		if err != nil {
			return err
		}
		if err := edit(t.Suite); err != nil {
			return err
		}
		if p := (api.PutAgentContextTestsRequest{Suite: *t.Suite, MaxCostMillicents: row.MaxCostMillicents}).Problem(); p != "" {
			return invalid("", "%s", p)
		}
		raw, err := json.Marshal(t.Suite)
		if err != nil {
			return fmt.Errorf("encode saved tests: %w", err)
		}
		return s.q.SetSavedSuite(ctx, tx, sqlc.SetSavedSuiteParams{PackageID: pkg.ID, Suite: raw})
	})
	if err != nil {
		return api.AgentContextTests{}, err
	}
	return s.Tests(ctx, accountID, name)
}

// FailedRuns lists the newest failed runs of a package, for a person to write
// tests from.
func (s *Store) FailedRuns(ctx context.Context, accountID, name string) ([]api.AgentContextFailedRun, error) {
	pkg, acct, err := s.pkg(ctx, s.pool, accountID, name)
	if err != nil {
		return nil, err
	}
	tests, err := s.Tests(ctx, accountID, name)
	if err != nil {
		return nil, err
	}
	testedBy := map[string]string{}
	if tests.Suite != nil {
		for _, t := range tests.Suite.Tasks {
			testedBy[t.FromRun] = t.Name
		}
	}
	rows, err := s.q.FailedRuns(ctx, s.pool, sqlc.FailedRunsParams{AccountID: acct, PackageID: pkg.ID, Lim: api.AgentContextFailedRunsListMax})
	if err != nil {
		return nil, err
	}
	out := make([]api.AgentContextFailedRun, 0, len(rows))
	for _, r := range rows {
		out = append(out, api.AgentContextFailedRun{Run: r.RunKey, Version: int(r.RootVersion), At: r.LastAt.Time, Reason: r.Reason,
			Agent: r.Agent, TestedBy: testedBy[r.RunKey]})
	}
	return out, nil
}

// AdvanceTests starts the saved tests of up to limit proposals that wait for
// them and stops automatic suites over their cost limit. One that fails does
// not hold up the others.
func (s *Store) AdvanceTests(ctx context.Context, allowed func(ctx context.Context, accountID string) (bool, error), limit int) error {
	var failed []error
	rows, err := s.q.UntestedProposals(ctx, s.pool, int32(limit))
	failed = append(failed, err)
	for _, p := range rows {
		if err := s.testProposal(ctx, allowed, p); err != nil {
			failed = append(failed, fmt.Errorf("proposal %s: %w", idString(p.ID), err))
		}
	}
	over, err := s.q.SuitesOverLimit(ctx, s.pool, int32(limit))
	failed = append(failed, err)
	for _, o := range over {
		failed = append(failed, pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			if err := s.q.SetSuiteError(ctx, tx, sqlc.SetSuiteErrorParams{ID: o.ID, ErrorCode: suiteSpendingLimit}); err != nil {
				return err
			}
			return s.stopSuite(ctx, tx, o.ID, o.PackageID)
		}))
	}
	return errors.Join(failed...)
}

// testProposal starts a proposal's tests, or records why it gets none. The
// proposal is marked in the transaction that starts the suite, so two
// replicas never start two.
func (s *Store) testProposal(ctx context.Context, allowed func(ctx context.Context, accountID string) (bool, error), p sqlc.UntestedProposalsRow) error {
	accountID := idString(p.AccountID)
	ok, err := allowed(ctx, accountID)
	if err != nil {
		return err
	}
	if !ok {
		return s.skipTests(ctx, p.ID, "agent_contexts_unavailable")
	}
	var suite api.AgentContextSuiteRequest
	if err := json.Unmarshal(p.Suite, &suite); err != nil {
		return fmt.Errorf("decode saved tests of %s: %w", p.Package, err)
	}
	plan, err := s.planSuite(ctx, accountID, suite)
	if err == nil {
		plan.automatic, plan.maxCost = true, p.MaxCostMillicents
		_, err = s.createSuite(ctx, accountID, p.Package, int(p.Version), "", plan, func(tx pgx.Tx, base int32) error {
			if base != p.BaseVersion {
				return ErrProposalStale
			}
			n, err := s.q.SetProposalTests(ctx, tx, sqlc.SetProposalTestsParams{ID: p.ID, TestsState: "started"})
			if err == nil && n == 0 {
				err = errProposalTaken
			}
			return err
		})
	}
	var problem *agentcontext.Problem
	switch {
	case err == nil, errors.Is(err, errProposalTaken), errors.Is(err, ErrProposalStale):
		return nil // A stale proposal is not read again.
	case errors.Is(err, ErrSuiteAgent):
		return s.skipTests(ctx, p.ID, "agent_context_suite_agent_unavailable")
	case errors.Is(err, ErrNoCases):
		return s.skipTests(ctx, p.ID, "agent_context_suite_no_cases")
	case errors.Is(err, ErrSuitesLimit):
		return s.skipTests(ctx, p.ID, "agent_context_suites_limit")
	case errors.Is(err, ErrPinnedTooLarge):
		return s.skipTests(ctx, p.ID, "agent_context_pinned_too_large")
	case errors.Is(err, ErrCandidateIsLive), errors.Is(err, ErrNotFound), errors.Is(err, ErrFileGone):
		return s.skipTests(ctx, p.ID, "agent_context_test_version_gone")
	case errors.As(err, &problem):
		return s.skipTests(ctx, p.ID, problem.Code)
	}
	return err
}

func (s *Store) skipTests(ctx context.Context, proposal pgtype.UUID, code string) error {
	_, err := s.q.SetProposalTests(ctx, s.pool, sqlc.SetProposalTestsParams{ID: proposal, TestsState: "skipped", TestsError: code})
	return err
}

// addTests adds what a person should see before promoting a proposal: how the
// package's tasks went with its draft version.
func (s *Store) addTests(ctx context.Context, out *api.AgentContextProposal, p sqlc.AgentContextProposal, pkg sqlc.AgentContextPackage) error {
	out.TestsError = p.TestsError
	if p.Version.Valid {
		row, err := s.q.SuiteOfVersions(ctx, s.pool, sqlc.SuiteOfVersionsParams{PackageID: p.PackageID, BaseVersion: p.BaseVersion, CandidateVersion: p.Version.Int32})
		if err == nil {
			suite, err := s.suiteWithTrials(ctx, row, pkg.Name)
			if err != nil {
				return err
			}
			suite.TrialList = nil
			out.Tests, out.TestsError, out.TestsPending = &suite, "", !row.FinishedAt.Valid
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
	}
	waits := (out.Status == api.AgentContextProposalDrafting || out.Status == api.AgentContextProposalReady) && p.TestsState == "" &&
		pkg.LiveVersion.Valid && pkg.LiveVersion.Int32 == p.BaseVersion
	if !waits {
		return nil
	}
	saved, err := s.q.SavedTests(ctx, s.pool, p.PackageID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	out.TestsPending = err == nil && saved.AutomaticSince.Valid && !p.CreatedAt.Time.Before(saved.AutomaticSince.Time)
	return err
}

// createSuite records a planned suite of a candidate against the live
// version; then, if set, runs in its transaction with the live version.
func (s *Store) createSuite(ctx context.Context, accountID, name string, version int, proposal string, plan suitePlan, then func(tx pgx.Tx, base int32) error) (api.AgentContextSuite, error) {
	pkg, version, err := s.candidate(ctx, accountID, name, version, proposal)
	if err != nil {
		return api.AgentContextSuite{}, err
	}
	limit := int32(api.AgentContextSuitesPerDay)
	if plan.automatic {
		limit = api.AgentContextAutomaticSuitesPerDay
	}
	var out api.AgentContextSuite
	err = s.write(ctx, accountID, func(tx pgx.Tx, acct pgtype.UUID) error {
		if then != nil {
			if err := then(tx, pkg.LiveVersion.Int32); err != nil {
				return err
			}
		}
		n, err := s.q.CountSuitesSince(ctx, tx, sqlc.CountSuitesSinceParams{AccountID: acct, Automatic: plan.automatic,
			Since: pgtype.Timestamptz{Time: time.Now().Add(-24 * time.Hour), Valid: true}})
		if err != nil {
			return err
		}
		if n >= limit {
			return ErrSuitesLimit
		}
		row, err := s.insertSuite(ctx, tx, acct, pkg.ID, pkg.LiveVersion.Int32, int32(version), plan)
		if err != nil {
			return err
		}
		out, err = suiteView(row, name)
		return err
	})
	return out, err
}
