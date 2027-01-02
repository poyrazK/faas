package agents

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/agenttests"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Prompt fixes (ADR-20261227160000 §3): a suggested prompt and the past runs
// it is tested on. apid's worker moves them on.

var (
	// ErrNoReplayableRuns: none of the failed runs can be run again.
	ErrNoReplayableRuns = errors.New("agents: none of the failed runs can be replayed")
	// ErrFixNotReady: only a ready fix that is no pull request is applied.
	ErrFixNotReady = errors.New("agents: the fix is not a ready draft")
	// ErrFixOutdated: the agent got another version since the fix was made.
	ErrFixOutdated = errors.New("agents: the agent has a newer version than the fix changes")
)

// NewPromptFix is a fix to test.
type NewPromptFix struct {
	AccountID, AgentID, ExplanationRunID, GroupID string
	BaseVersion                                   int
	Prompt                                        string
	Untrusted                                     bool
	BudgetMillicents                              int64
	// FailedRuns are the group's samples.
	FailedRuns []string
	PerDay     int
}

// PromptFix is a fix with its replays.
type PromptFix struct {
	ID, AccountID, AgentID, Agent, AppID string
	ExplanationRunID, GroupID            string
	BaseVersion                          int
	Prompt, State, Detail                string
	Untrusted                            bool
	BudgetMillicents                     int64
	PullRequestNumber                    int64
	PullRequestURL                       string
	AppliedVersion                       int
	CreatedAt                            time.Time
	// OpeningAt is when the tests ended and the pull request was due.
	OpeningAt  *time.Time
	FinishedAt *time.Time
	// RetryRunID is the explanation that read the first prompt's tests, and
	// FirstPrompt that prompt once Prompt is the second one.
	RetryRunID, FirstPrompt string
	RetrySpendMillicents    int64
	Replays                 []PromptFixReplay
}

// PromptFixReplay is one past run and its replay.
type PromptFixReplay struct {
	Position             int
	PastRunID, PastState string
	ReplayRunID          string
	Capped               bool
	Verdict, Detail      string
	Changes              int
	SpendMillicents      int64
	Attempt              int
}

// Attempt is the try that Prompt belongs to, 1 or 2.
func (f PromptFix) Attempt() int {
	if f.FirstPrompt != "" {
		return 2
	}
	return 1
}

// Current are the replays of the current try.
func (f PromptFix) Current() []PromptFixReplay {
	var out []PromptFixReplay
	for _, r := range f.Replays {
		if r.Attempt == f.Attempt() {
			out = append(out, r)
		}
	}
	return out
}

// SpendMillicents is the model spend of both tries: the replays, and the
// explanation between them.
func (f PromptFix) SpendMillicents() int64 {
	sum := f.RetrySpendMillicents
	for _, r := range f.Replays {
		sum += r.SpendMillicents
	}
	return sum
}

// Count is how many replays of the current try have the verdict.
func (f PromptFix) Count(verdict string) int {
	n := 0
	for _, r := range f.Current() {
		if r.Verdict == verdict {
			n++
		}
	}
	return n
}

// CreatePromptFix writes a fix with the past runs it is tested on: failed and
// successful ones in turn, so a budget that ends early has tested both. An
// agent tests one fix at a time; existing reports that one was returned.
func (s *Store) CreatePromptFix(ctx context.Context, in NewPromptFix) (fix PromptFix, existing bool, err error) {
	var id string
	err = s.locked(ctx, in.AccountID, func(tx pgx.Tx) error {
		active, err := s.q.ActivePromptFix(ctx, tx, sqlc.ActivePromptFixParams{AccountID: in.AccountID, AgentID: in.AgentID})
		if err == nil {
			id, existing = active, true
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("find active prompt fix: %w", err)
		}
		today, err := s.q.CountPromptFixesToday(ctx, tx, in.AccountID)
		if err != nil {
			return fmt.Errorf("count prompt fixes today: %w", err)
		}
		if int(today) >= in.PerDay {
			return &LimitError{Limit: "AgentPromptFixesPerDay", Max: in.PerDay, Observed: int(today)}
		}
		runs, err := s.replayableRuns(ctx, tx, in)
		if err != nil {
			return err
		}
		id, err = s.q.InsertPromptFix(ctx, tx, sqlc.InsertPromptFixParams{AccountID: in.AccountID, AgentID: in.AgentID,
			ExplanationRunID: in.ExplanationRunID, GroupID: in.GroupID, BaseVersion: int32(in.BaseVersion), Prompt: in.Prompt,
			Untrusted: in.Untrusted, BudgetMillicents: in.BudgetMillicents})
		if err != nil {
			return fmt.Errorf("write prompt fix: %w", err)
		}
		if err := s.q.InsertPromptFixReplays(ctx, tx, sqlc.InsertPromptFixReplaysParams{FixID: id, RunIds: runs}); err != nil {
			return fmt.Errorf("write prompt fix replays: %w", err)
		}
		return nil
	})
	if err != nil {
		return PromptFix{}, false, err
	}
	fix, err = s.PromptFix(ctx, in.AccountID, in.AgentID, id)
	return fix, existing, err
}

func (s *Store) replayableRuns(ctx context.Context, tx pgx.Tx, in NewPromptFix) ([]string, error) {
	failed, err := s.q.ReplayableRuns(ctx, tx, sqlc.ReplayableRunsParams{AccountID: in.AccountID, AgentID: in.AgentID, RunIds: in.FailedRuns,
		Succeeded: false, Outcomes: api.AgentRunPromptOutcomes(), Days: api.AgentInsightDaysMax, MaxRows: api.AgentPromptFixReplaysPerKind})
	if err != nil {
		return nil, fmt.Errorf("find failed runs to replay: %w", err)
	}
	if len(failed) == 0 {
		return nil, ErrNoReplayableRuns
	}
	succeeded, err := s.q.ReplayableRuns(ctx, tx, sqlc.ReplayableRunsParams{AccountID: in.AccountID, AgentID: in.AgentID, RunIds: []string{},
		Succeeded: true, Outcomes: []string{}, Days: api.AgentInsightDaysMax, MaxRows: api.AgentPromptFixReplaysPerKind})
	if err != nil {
		return nil, fmt.Errorf("find successful runs to replay: %w", err)
	}
	var out []string
	for i := range max(len(failed), len(succeeded)) {
		if i < len(failed) {
			out = append(out, failed[i])
		}
		if i < len(succeeded) {
			out = append(out, succeeded[i])
		}
	}
	return out, nil
}

// AgentPromptFix reads a fix of the named agent.
func (s *Store) AgentPromptFix(ctx context.Context, accountID, agent, id string) (PromptFix, error) {
	a, err := s.activeAgent(ctx, s.pool, accountID, agent)
	if err != nil {
		return PromptFix{}, err
	}
	return s.PromptFix(ctx, accountID, a.ID, id)
}

// PromptFix reads one fix with its replays.
func (s *Store) PromptFix(ctx context.Context, accountID, agentID, id string) (PromptFix, error) {
	if !isUUID(id) {
		return PromptFix{}, ErrNotFound
	}
	r, err := s.q.GetPromptFix(ctx, s.pool, sqlc.GetPromptFixParams{ID: id, AccountID: accountID, AgentID: agentID})
	if errors.Is(err, pgx.ErrNoRows) {
		return PromptFix{}, ErrNotFound
	}
	if err != nil {
		return PromptFix{}, fmt.Errorf("read prompt fix: %w", err)
	}
	fix := PromptFix{ID: r.ID, AccountID: r.AccountID, AgentID: r.AgentID, Agent: r.Agent, AppID: r.AppID, ExplanationRunID: r.ExplanationRunID,
		GroupID: r.GroupID, BaseVersion: int(r.BaseVersion), Prompt: r.Prompt, State: r.State, Detail: r.Detail, Untrusted: r.Untrusted,
		BudgetMillicents: r.BudgetMillicents, PullRequestNumber: r.PullRequestNumber, PullRequestURL: r.PullRequestUrl,
		AppliedVersion: int(r.AppliedVersion), CreatedAt: r.CreatedAt.Time, OpeningAt: optTime(r.OpeningAt), FinishedAt: optTime(r.FinishedAt),
		RetryRunID: r.RetryRunID, FirstPrompt: r.FirstPrompt, RetrySpendMillicents: r.RetrySpendMillicents}
	rows, err := s.q.ListPromptFixReplays(ctx, s.pool, id)
	if err != nil {
		return PromptFix{}, fmt.Errorf("list prompt fix replays: %w", err)
	}
	for _, p := range rows {
		fix.Replays = append(fix.Replays, PromptFixReplay{Position: int(p.Position), PastRunID: p.PastRunID, PastState: p.PastState,
			ReplayRunID: p.ReplayRunID, Capped: p.Capped, Verdict: p.Verdict, Detail: p.Detail, Changes: int(p.Changes), Attempt: int(p.Attempt), SpendMillicents: p.SpendMillicents})
	}
	return fix, nil
}

// PromptFixes lists the agent's newest fixes.
func (s *Store) PromptFixes(ctx context.Context, accountID, agent string) ([]PromptFix, error) {
	a, err := s.activeAgent(ctx, s.pool, accountID, agent)
	if err != nil {
		return nil, err
	}
	ids, err := s.q.ListPromptFixes(ctx, s.pool, sqlc.ListPromptFixesParams{AccountID: accountID, AgentID: a.ID, MaxRows: api.AgentPromptFixesListMax})
	if err != nil {
		return nil, fmt.Errorf("list prompt fixes: %w", err)
	}
	out := make([]PromptFix, 0, len(ids))
	for _, id := range ids {
		fix, err := s.PromptFix(ctx, accountID, a.ID, id)
		if err != nil {
			return nil, err
		}
		out = append(out, fix)
	}
	return out, nil
}

// ClaimPromptFixes takes fixes that are due, for lease; other workers skip
// them until then.
func (s *Store) ClaimPromptFixes(ctx context.Context, lease time.Duration, limit int) ([]PromptFix, error) {
	rows, err := s.q.ClaimPromptFixes(ctx, s.pool, sqlc.ClaimPromptFixesParams{LeaseSeconds: int32(lease / time.Second), MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("claim prompt fixes: %w", err)
	}
	out := make([]PromptFix, 0, len(rows))
	for _, r := range rows {
		fix, err := s.PromptFix(ctx, r.AccountID, r.AgentID, r.ID)
		if errors.Is(err, ErrNotFound) {
			continue // deleted since
		}
		if err != nil {
			return nil, err
		}
		out = append(out, fix)
	}
	return out, nil
}

// StartPromptFixReplay admits the replay of one past run with the fix's
// prompt, in one transaction with its link. It is a run of the hidden agent
// of dev runs: it delivers nothing, and has only the tools that read.
func (s *Store) StartPromptFixReplay(ctx context.Context, fix PromptFix, position int, a Admission, capped bool) error {
	return s.locked(ctx, fix.AccountID, func(tx pgx.Tx) error {
		if _, err := s.q.LockWaitingPromptFixReplay(ctx, tx, sqlc.LockWaitingPromptFixReplayParams{FixID: fix.ID, Position: int32(position)}); errors.Is(err, pgx.ErrNoRows) {
			return nil // another worker started it
		} else if err != nil {
			return fmt.Errorf("lock prompt fix replay: %w", err)
		}
		version, err := s.version(ctx, tx, fix.AccountID, fix.AgentID, fix.BaseVersion)
		if err != nil {
			return err
		}
		spec := version.VersionSpec
		spec.PromptTemplate = fix.Prompt
		spec.Deliveries, spec.Triggers, spec.Tests, spec.Rollout, spec.Memory = nil, nil, nil, nil, nil
		spec.KeepWorkspace, spec.Checkpoints = false, false
		spec.Fanout = nil
		spec.CapabilityPolicy = agenttests.Policy(spec.CapabilityPolicy, nil)
		row, err := s.q.UpsertDevAgent(ctx, tx, sqlc.UpsertDevAgentParams{AccountID: fix.AccountID, Name: fix.Agent})
		if err != nil {
			return fmt.Errorf("upsert dev agent: %w", err)
		}
		agent := agentFrom(sqlc.GetActiveAgentRow(row))
		number, err := s.deployedVersion(ctx, tx, fix.AccountID, agent, spec)
		if err != nil {
			return err
		}
		run, err := s.admitVersion(ctx, tx, a, agent.ID, number, Offer{})
		if err != nil {
			return err
		}
		if err := s.q.StartPromptFixReplay(ctx, tx, sqlc.StartPromptFixReplayParams{RunID: run, Capped: capped, FixID: fix.ID, Position: int32(position)}); err != nil {
			return fmt.Errorf("start prompt fix replay: %w", err)
		}
		return nil
	})
}

// JudgePromptFixReplay records what a replay showed.
func (s *Store) JudgePromptFixReplay(ctx context.Context, fixID string, position int, verdict string, changes int, detail string) error {
	if err := s.q.JudgePromptFixReplay(ctx, s.pool, sqlc.JudgePromptFixReplayParams{Verdict: verdict, Changes: int32(changes),
		Detail: truncateMessage(detail), FixID: fixID, Position: int32(position)}); err != nil {
		return fmt.Errorf("judge prompt fix replay: %w", err)
	}
	return nil
}

// RetryPromptFix replaces a prompt that did not help with a second one, to be
// tested on the same runs. It happens once.
func (s *Store) RetryPromptFix(ctx context.Context, id, prompt string, untrusted bool) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		n, err := s.q.RetryPromptFix(ctx, tx, sqlc.RetryPromptFixParams{Prompt: prompt, Untrusted: untrusted, ID: id})
		if err != nil {
			return fmt.Errorf("retry prompt fix: %w", err)
		}
		if n == 0 {
			return nil // another worker did it, or the fix ended
		}
		if err := s.q.InsertPromptFixRetryReplays(ctx, tx, id); err != nil {
			return fmt.Errorf("write prompt fix replays: %w", err)
		}
		return nil
	})
}

// WaitPromptFix looks at the fix again after delay.
func (s *Store) WaitPromptFix(ctx context.Context, id string, delay time.Duration, detail string) error {
	if err := s.q.WaitPromptFix(ctx, s.pool, sqlc.WaitPromptFixParams{DelaySeconds: int32(delay / time.Second), Detail: truncateMessage(detail), ID: id}); err != nil {
		return fmt.Errorf("wait prompt fix: %w", err)
	}
	return nil
}

// OpenPromptFix moves a tested fix on to its pull request.
func (s *Store) OpenPromptFix(ctx context.Context, id string) error {
	if err := s.q.OpenPromptFix(ctx, s.pool, id); err != nil {
		return fmt.Errorf("open prompt fix: %w", err)
	}
	return nil
}

// FinishPromptFix ends a fix; number and url are those of its pull request.
func (s *Store) FinishPromptFix(ctx context.Context, id, state, detail string, number int64, url string) error {
	if err := s.q.FinishPromptFix(ctx, s.pool, sqlc.FinishPromptFixParams{State: state, Detail: truncateMessage(detail), PullRequestNumber: number,
		PullRequestUrl: url, ID: id}); err != nil {
		return fmt.Errorf("finish prompt fix: %w", err)
	}
	return nil
}

// ApplyPromptFix makes a ready draft the agent's next version. It refuses an
// agent an app manages, whose prompt is in a repository, and one that has a
// newer version than the fix was tested with.
func (s *Store) ApplyPromptFix(ctx context.Context, accountID, agentName, id string, maxVersions int) (PromptFix, error) {
	fix, err := s.AgentPromptFix(ctx, accountID, agentName, id)
	if err != nil {
		return PromptFix{}, err
	}
	err = s.locked(ctx, accountID, func(tx pgx.Tx) error {
		n, err := s.q.LockReadyPromptFix(ctx, tx, id)
		if errors.Is(err, pgx.ErrNoRows) || err == nil && n != 0 {
			return ErrFixNotReady
		}
		if err != nil {
			return fmt.Errorf("lock prompt fix: %w", err)
		}
		agent, err := s.activeAgent(ctx, tx, accountID, agentName)
		if err != nil {
			return err
		}
		if managed, err := s.managingApp(ctx, tx, accountID, agent); err != nil {
			return err
		} else if managed != "" {
			return &ManagedError{Agent: agentName, App: managed}
		}
		switch {
		case agent.LatestVersion != fix.BaseVersion:
			return ErrFixOutdated
		case agent.LatestVersion >= maxVersions:
			return &LimitError{Limit: "AgentVersionsPerAgent", Max: maxVersions, Observed: agent.LatestVersion}
		}
		base, err := s.version(ctx, tx, accountID, agent.ID, fix.BaseVersion)
		if err != nil {
			return err
		}
		spec := base.VersionSpec
		spec.PromptTemplate = fix.Prompt
		_, version, err := s.addVersion(ctx, tx, accountID, agent, spec, "")
		if err != nil {
			return err
		}
		if err := s.q.ApplyPromptFix(ctx, tx, sqlc.ApplyPromptFixParams{AppliedVersion: int32(version.Version), ID: id}); err != nil {
			return fmt.Errorf("apply prompt fix: %w", err)
		}
		return nil
	})
	if err != nil {
		return PromptFix{}, err
	}
	return s.PromptFix(ctx, accountID, fix.AgentID, id)
}
