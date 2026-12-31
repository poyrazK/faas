package webagents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/webagents/sqlc"
)

var (
	// ErrNoTests means the agent has no questions to be asked.
	ErrNoTests = errors.New("webagents: no tests")
	// ErrRunActive means an earlier run is not finished.
	ErrRunActive = errors.New("webagents: a test run is active")
	// ErrTooManyRuns means the account started too many runs this hour.
	ErrTooManyRuns = errors.New("webagents: too many test runs this hour")
	// ErrRunOver means the run takes no more results, or was started before.
	ErrRunOver = errors.New("webagents: the test run is over")
)

// What a run says about itself when it could not end as asked.
const (
	detailStale   = "the agent stopped before it answered every question; run the tests again"
	detailChanged = "every test passed, but the settings changed meanwhile, so the tested ones were not published; run the tests again"
)

// Result is the outcome of one question.
type Result struct {
	State  string `json:"state"`
	Answer string `json:"answer,omitempty"`
	Reason string `json:"reason,omitempty"`
}

// Run is one run of an agent's tests.
type Run struct {
	ID       string
	State    string
	Revision int64
	Settings json.RawMessage
	Tests    []api.WebAgentTest
	// Results has the finished questions, by their position in Tests.
	Results           map[int]Result
	URL               string
	Publish           bool
	PublishedRevision int64
	InvocationID      string
	Detail            string
	CreatedAt         time.Time
	FinishedAt        time.Time // zero while it runs
}

// NewRun is a run to start.
type NewRun struct {
	AccountID, AppID, URL string
	// Change makes the settings to test from the current ones.
	Change  func(json.RawMessage) (json.RawMessage, error)
	Publish bool
}

func toRun(row sqlc.WebAgentTestRun) (Run, error) {
	out := Run{ID: row.ID.String(), State: row.State, Revision: row.Revision, Settings: row.Settings, URL: row.Url, Publish: row.Publish, PublishedRevision: row.PublishedRevision.Int64,
		InvocationID: row.InvocationID, Detail: row.Detail, CreatedAt: row.CreatedAt.Time, FinishedAt: row.FinishedAt.Time}
	if err := errors.Join(json.Unmarshal(row.Tests, &out.Tests), json.Unmarshal(row.Results, &out.Results)); err != nil {
		return Run{}, fmt.Errorf("webagents: test run: %w", err)
	}
	return out, nil
}

// Tests returns the agent's tests.
func (s *Store) Tests(ctx context.Context, appID string) ([]api.WebAgentTest, error) {
	id, err := parseID(appID)
	if err != nil {
		return nil, err
	}
	raw, err := s.q.Tests(ctx, s.pool, id)
	if err != nil {
		return nil, fmt.Errorf("webagents: tests: %w", notFound(err))
	}
	tests := []api.WebAgentTest{}
	if err := json.Unmarshal(raw, &tests); err != nil {
		return nil, fmt.Errorf("webagents: tests: %w", err)
	}
	return tests, nil
}

// SetTests replaces the agent's tests. An agent without settings here gets
// empty ones.
func (s *Store) SetTests(ctx context.Context, appID string, tests []api.WebAgentTest) error {
	id, err := parseID(appID)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(tests)
	if err != nil {
		return fmt.Errorf("webagents: tests: %w", err)
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.ensure(ctx, tx, id, false); err != nil {
			return err
		}
		if err := s.q.SetTests(ctx, tx, sqlc.SetTestsParams{AppID: id, Tests: raw}); err != nil {
			return fmt.Errorf("webagents: set tests: %w", err)
		}
		return nil
	})
}

// StartRun records a run of the agent's tests with changed settings. The
// agent still has to be told.
func (s *Store) StartRun(ctx context.Context, run NewRun, now time.Time) (Run, error) {
	id, err := parseID(run.AppID)
	if err != nil {
		return Run{}, err
	}
	account, err := parseID(run.AccountID)
	if err != nil {
		return Run{}, err
	}
	var out Run
	return out, pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.countRuns(ctx, tx, account, now); err != nil {
			return err
		}
		agent, err := s.q.Lock(ctx, tx, id)
		if err != nil {
			return fmt.Errorf("webagents: lock: %w", notFound(err))
		}
		if err := s.makeRoom(ctx, tx, id, now); err != nil {
			return err
		}
		tests, err := s.q.Tests(ctx, tx, id)
		if err != nil {
			return fmt.Errorf("webagents: tests: %w", err)
		}
		if string(tests) == "[]" {
			return ErrNoTests
		}
		settings, err := run.Change(agent.Settings)
		if err != nil {
			return err
		}
		row, err := s.q.AddRun(ctx, tx, sqlc.AddRunParams{AppID: id, Revision: agent.Revision, Settings: settings, Tests: tests, Url: run.URL, Publish: run.Publish})
		if err != nil {
			return fmt.Errorf("webagents: add test run: %w", err)
		}
		out, err = toRun(row)
		return err
	})
}

func (s *Store) countRuns(ctx context.Context, tx pgx.Tx, account pgtype.UUID, now time.Time) error {
	if err := s.q.LockAccountRuns(ctx, tx, account.String()); err != nil {
		return fmt.Errorf("webagents: lock test runs: %w", err)
	}
	used, err := s.q.AccountRuns(ctx, tx, sqlc.AccountRunsParams{AccountID: account, Since: stamp(now.Add(-time.Hour))})
	if err != nil {
		return fmt.Errorf("webagents: count test runs: %w", err)
	}
	if used >= api.WebAgentTestRunsPerHour {
		return ErrTooManyRuns
	}
	return nil
}

// makeRoom ends a run that nobody works on, and forgets old ones. Those of the
// last hour stay, because they count.
func (s *Store) makeRoom(ctx context.Context, tx pgx.Tx, id pgtype.UUID, now time.Time) error {
	if err := s.endStale(ctx, tx, id, now); err != nil {
		return err
	}
	active, err := s.q.ActiveRuns(ctx, tx, id)
	if err != nil {
		return fmt.Errorf("webagents: active test runs: %w", err)
	}
	if active > 0 {
		return ErrRunActive
	}
	if err := s.q.DropOldRuns(ctx, tx, sqlc.DropOldRunsParams{AppID: id, Before: stamp(now.Add(-time.Hour)), Kept: api.WebAgentTestRunsKept - 1}); err != nil {
		return fmt.Errorf("webagents: drop old test runs: %w", err)
	}
	return nil
}

func (s *Store) endStale(ctx context.Context, db sqlc.DBTX, id pgtype.UUID, now time.Time) error {
	if err := s.q.EndStaleRuns(ctx, db, sqlc.EndStaleRunsParams{AppID: id, Detail: detailStale, Before: stamp(now.Add(-api.WebAgentTestRunTimeout))}); err != nil {
		return fmt.Errorf("webagents: end stale test runs: %w", err)
	}
	return nil
}

func stamp(at time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: at, Valid: true} }

func parseRun(appID, runID string) (app, run pgtype.UUID, err error) {
	if app, err = parseID(appID); err != nil {
		return app, run, err
	}
	if err := run.Scan(runID); err != nil {
		return app, run, ErrNotFound // the caller names it
	}
	return app, run, nil
}

// SetRunInvocation records what told the agent about the run.
func (s *Store) SetRunInvocation(ctx context.Context, appID, runID, invocationID string) error {
	app, run, err := parseRun(appID, runID)
	if err != nil {
		return err
	}
	if err := s.q.SetRunInvocation(ctx, s.pool, sqlc.SetRunInvocationParams{AppID: app, ID: run, InvocationID: invocationID}); err != nil {
		return fmt.Errorf("webagents: set test run invocation: %w", err)
	}
	return nil
}

// Run returns one run.
func (s *Store) Run(ctx context.Context, appID, runID string, now time.Time) (Run, error) {
	app, run, err := parseRun(appID, runID)
	if err != nil {
		return Run{}, err
	}
	if err := s.endStale(ctx, s.pool, app, now); err != nil {
		return Run{}, err
	}
	row, err := s.q.Run(ctx, s.pool, sqlc.RunParams{AppID: app, ID: run})
	if err != nil {
		return Run{}, fmt.Errorf("webagents: test run: %w", notFound(err))
	}
	return toRun(row)
}

// Runs returns the latest runs, newest first.
func (s *Store) Runs(ctx context.Context, appID string, now time.Time) ([]Run, error) {
	id, err := parseID(appID)
	if err != nil {
		return nil, err
	}
	if err := s.endStale(ctx, s.pool, id, now); err != nil {
		return nil, err
	}
	rows, err := s.q.Runs(ctx, s.pool, sqlc.RunsParams{AppID: id, Kept: api.WebAgentTestRunsKept})
	if err != nil {
		return nil, fmt.Errorf("webagents: test runs: %w", err)
	}
	out := make([]Run, 0, len(rows))
	for _, row := range rows {
		run, err := toRun(row)
		if err != nil {
			return nil, err
		}
		out = append(out, run)
	}
	return out, nil
}

// ClaimRun gives a new run to the agent. Only the first call gets it.
func (s *Store) ClaimRun(ctx context.Context, appID, runID string) (Run, error) {
	app, run, err := parseRun(appID, runID)
	if err != nil {
		return Run{}, err
	}
	row, err := s.q.ClaimRun(ctx, s.pool, sqlc.ClaimRunParams{AppID: app, ID: run})
	if err == nil {
		return toRun(row)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return Run{}, fmt.Errorf("webagents: claim test run: %w", err)
	}
	if _, err := s.q.Run(ctx, s.pool, sqlc.RunParams{AppID: app, ID: run}); err != nil {
		return Run{}, fmt.Errorf("webagents: claim test run: %w", notFound(err))
	}
	return Run{}, ErrRunOver
}

// EndRun ends a run that the agent did not take.
func (s *Store) EndRun(ctx context.Context, appID, runID, detail string) error {
	app, run, err := parseRun(appID, runID)
	if err != nil {
		return err
	}
	if err := s.q.EndRun(ctx, s.pool, sqlc.EndRunParams{AppID: app, ID: run, Detail: detail}); err != nil {
		return fmt.Errorf("webagents: end test run: %w", err)
	}
	return nil
}

// Report keeps the outcome of one question. The last one finishes the run,
// and gives visitors the tested settings if that was asked for, every test
// passed and nobody changed the settings since the run began.
func (s *Store) Report(ctx context.Context, appID, runID string, index int, result Result) (Run, error) {
	app, id, err := parseRun(appID, runID)
	if err != nil {
		return Run{}, err
	}
	var out Run
	return out, pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// In the order StartRun takes them.
		agent, err := s.q.Lock(ctx, tx, app)
		if err != nil {
			return fmt.Errorf("webagents: lock: %w", notFound(err))
		}
		row, err := s.q.LockRun(ctx, tx, sqlc.LockRunParams{AppID: app, ID: id})
		if err != nil {
			return fmt.Errorf("webagents: lock test run: %w", notFound(err))
		}
		if out, err = toRun(row); err != nil {
			return err
		}
		if out.State != api.WebAgentTestRunning {
			return ErrRunOver
		}
		if index < 0 || index >= len(out.Tests) {
			return ErrNotFound
		}
		out.Results[index] = result
		if err := s.saveResults(ctx, tx, app, id, out.Results); err != nil {
			return err
		}
		if len(out.Results) < len(out.Tests) {
			return nil
		}
		return s.finish(ctx, tx, app, id, agent.Revision, &out)
	})
}

func (s *Store) saveResults(ctx context.Context, tx pgx.Tx, app, id pgtype.UUID, results map[int]Result) error {
	raw, err := json.Marshal(results)
	if err != nil {
		return fmt.Errorf("webagents: test results: %w", err)
	}
	if err := s.q.SetRunResults(ctx, tx, sqlc.SetRunResultsParams{AppID: app, ID: id, Results: raw}); err != nil {
		return fmt.Errorf("webagents: set test results: %w", err)
	}
	return nil
}

func (s *Store) finish(ctx context.Context, tx pgx.Tx, app, id pgtype.UUID, revision int64, run *Run) error {
	run.State = api.WebAgentTestPassed
	for _, result := range run.Results {
		if result.State == api.WebAgentTestFailed || result.State == api.WebAgentTestError && run.State == api.WebAgentTestPassed {
			run.State = result.State
		}
	}
	if run.State == api.WebAgentTestPassed && run.Publish {
		if revision != run.Revision {
			run.Detail = detailChanged
		} else {
			if err := s.change(ctx, tx, app, func(json.RawMessage) (json.RawMessage, error) { return run.Settings, nil }); err != nil {
				return err
			}
			now, err := s.q.Lock(ctx, tx, app)
			if err != nil {
				return fmt.Errorf("webagents: published revision: %w", err)
			}
			run.PublishedRevision = now.Revision
		}
	}
	if err := s.q.FinishRun(ctx, tx, sqlc.FinishRunParams{AppID: app, ID: id, State: run.State, PublishedRevision: pgtype.Int8{Int64: run.PublishedRevision, Valid: run.PublishedRevision != 0}, Detail: run.Detail}); err != nil {
		return fmt.Errorf("webagents: finish test run: %w", err)
	}
	return nil
}
