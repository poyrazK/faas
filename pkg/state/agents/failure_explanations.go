package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// Explanations of failure groups (ADR-20261224201600 §3). Each is an agent
// run whose inputs hold the group's samples.

// FailureLink is the failure group a run explains.
type FailureLink struct {
	AgentID, GroupID string
	// Version is the one whose prompt the explanation reads.
	Version int
	// Untrusted: a sample read content an outsider may have written.
	// HadContent: a sample had recorded content.
	Untrusted, HadContent bool
	// PerDay bounds the account's explanations per UTC day.
	PerDay int
	// PromptFixID: the explanation reads the tests of that fix's first
	// prompt, for its second try.
	PromptFixID string
}

// FailureEvidence is what an explanation of a group reads.
type FailureEvidence struct {
	AgentID        string
	Version        int
	PromptTemplate string // of Version, the newest one that failed
	Samples        []FailureSample
}

// FailureSample is one failed run with its last events, oldest first.
type FailureSample struct {
	RunID          string               `json:"run_id"`
	Version        int                  `json:"version"`
	Trigger        string               `json:"trigger"`
	State          string               `json:"state"`
	OutcomeCode    string               `json:"outcome_code,omitempty"`
	OutcomeMessage string               `json:"outcome_message,omitempty"`
	FinishedAt     time.Time            `json:"finished_at"`
	Untrusted      bool                 `json:"untrusted"`
	Events         []FailureSampleEvent `json:"events"`
}

// FailureSampleEvent is a timeline event with its content, if recorded.
type FailureSampleEvent struct {
	Seq    int64           `json:"seq"`
	Type   string          `json:"type"`
	At     time.Time       `json:"at"`
	Data   json.RawMessage `json:"data,omitempty"`
	Input  string          `json:"input,omitempty"`
	Output string          `json:"output,omitempty"`
}

// FailureExplanation is one explanation with the raw result of its run.
type FailureExplanation struct {
	RunID, GroupID, State, OutcomeCode, OutcomeMessage string
	Untrusted, HadContent                              bool
	Result                                             json.RawMessage
	// Version was explained, and PromptTemplate is its prompt.
	Version              int
	PromptTemplate       string
	ModelSpendMillicents int64
	// ModelFailed: the run called a model and every call failed.
	ModelFailed           bool
	QueuedAt              time.Time
	RunningAt, FinishedAt *time.Time
}

// FailureEvidence reads a group's samples and the prompt they ran.
func (s *Store) FailureEvidence(ctx context.Context, accountID, agent string, group RunFailureGroup) (FailureEvidence, error) {
	a, err := s.activeAgent(ctx, s.pool, accountID, agent)
	if err != nil {
		return FailureEvidence{}, err
	}
	version, err := s.version(ctx, s.pool, accountID, a.ID, group.LastVersion)
	if err != nil {
		return FailureEvidence{}, err
	}
	out := FailureEvidence{AgentID: a.ID, Version: version.Version, PromptTemplate: version.PromptTemplate}
	if out.Samples, err = s.FailureSamples(ctx, accountID, group.RunIDs); err != nil {
		return FailureEvidence{}, err
	}
	return out, nil
}

// FailureSamples reads runs with their last events, newest run first.
func (s *Store) FailureSamples(ctx context.Context, accountID string, runIDs []string) ([]FailureSample, error) {
	rows, err := s.q.ListFailureSamples(ctx, s.pool, sqlc.ListFailureSamplesParams{AccountID: accountID, RunIds: runIDs})
	if err != nil {
		return nil, fmt.Errorf("read failed runs: %w", err)
	}
	out := make([]FailureSample, 0, len(rows))
	for _, r := range rows {
		sample := FailureSample{RunID: r.ID, Version: int(r.AgentVersion), Trigger: r.Trigger, State: r.State, OutcomeCode: r.OutcomeCode,
			OutcomeMessage: r.OutcomeMessage, FinishedAt: r.FinishedAt.Time, Untrusted: r.Tainted}
		if sample.Events, err = s.failureSampleEvents(ctx, r.ID); err != nil {
			return nil, err
		}
		out = append(out, sample)
	}
	return out, nil
}

// failureSampleEvents spends the sample's bytes on its last events: what a
// run did just before it failed says most.
func (s *Store) failureSampleEvents(ctx context.Context, runID string) ([]FailureSampleEvent, error) {
	rows, err := s.q.ListFailureSampleEvents(ctx, s.pool, sqlc.ListFailureSampleEventsParams{RunID: runID,
		RetentionDays: api.AgentRunContentRetentionDays, MaxRows: api.AgentInsightSampleEventsMax})
	if err != nil {
		return nil, fmt.Errorf("read a failed run's events: %w", err)
	}
	room := api.AgentInsightSampleMaxBytes
	take := func(text string, cut func(string, int) string) string {
		text = cut(text, min(room, api.AgentInsightPartMaxBytes))
		room -= len(text)
		return text
	}
	events := make([]FailureSampleEvent, 0, len(rows))
	for _, r := range rows {
		e := FailureSampleEvent{Seq: r.Seq, Type: r.Type, At: r.CreatedAt.Time, Data: r.Data}
		e.Output = take(r.Output, safetext.TruncateTail)
		e.Input = take(r.Input, safetext.Truncate)
		events = append(events, e)
	}
	slices.Reverse(events)
	return events, nil
}

// checkFailureRun returns the group's unfinished explanation, or enforces the
// day's limit. The account lock keeps two requests from both starting one.
func (s *Store) checkFailureRun(ctx context.Context, tx pgx.Tx, a Admission) (string, error) {
	active, err := s.q.ActiveFailureExplanation(ctx, tx, sqlc.ActiveFailureExplanationParams{AccountID: a.AccountID, AgentID: a.Failure.AgentID, GroupID: a.Failure.GroupID})
	if err == nil {
		return active, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", fmt.Errorf("find active failure explanation: %w", err)
	}
	today, err := s.q.CountFailureExplanationsToday(ctx, tx, a.AccountID)
	if err != nil {
		return "", fmt.Errorf("count failure explanations today: %w", err)
	}
	if int(today) >= a.Failure.PerDay {
		return "", &LimitError{Limit: "AgentInsightExplanationsPerDay", Max: a.Failure.PerDay, Observed: int(today)}
	}
	return "", nil
}

func (s *Store) linkFailure(ctx context.Context, tx pgx.Tx, a Admission, runID string) error {
	l := a.Failure
	if l == nil {
		return nil
	}
	if err := s.q.InsertFailureExplanation(ctx, tx, sqlc.InsertFailureExplanationParams{RunID: runID, AccountID: a.AccountID, AgentID: l.AgentID,
		GroupID: l.GroupID, Version: int32(l.Version), Untrusted: l.Untrusted, HadContent: l.HadContent}); err != nil {
		return fmt.Errorf("link failure explanation: %w", err)
	}
	if l.PromptFixID == "" {
		return nil
	}
	n, err := s.q.LinkPromptFixRetry(ctx, tx, sqlc.LinkPromptFixRetryParams{RunID: runID, ID: l.PromptFixID, AccountID: a.AccountID})
	if err != nil {
		return fmt.Errorf("link prompt fix retry: %w", err)
	}
	if n == 0 {
		return ErrFixNotReady // another worker started it, or the fix ended
	}
	return nil
}

// FailureExplanations lists a group's explanations, newest first.
func (s *Store) FailureExplanations(ctx context.Context, accountID, agent, groupID string) ([]FailureExplanation, error) {
	a, err := s.activeAgent(ctx, s.pool, accountID, agent)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListFailureExplanations(ctx, s.pool, sqlc.ListFailureExplanationsParams{AccountID: accountID, AgentID: a.ID, GroupID: groupID,
		MaxRows: api.AgentInsightExplanationsListMax})
	if err != nil {
		return nil, fmt.Errorf("list failure explanations: %w", err)
	}
	out := make([]FailureExplanation, 0, len(rows))
	for _, r := range rows {
		out = append(out, FailureExplanation{RunID: r.RunID, GroupID: r.GroupID, State: r.State, OutcomeCode: r.OutcomeCode, OutcomeMessage: r.OutcomeMessage,
			Untrusted: r.Untrusted, HadContent: r.HadContent, Result: r.Result, Version: int(r.Version), PromptTemplate: r.PromptTemplate, ModelSpendMillicents: r.SpendMillicents, ModelFailed: r.ModelFailed,
			QueuedAt: r.QueuedAt.Time, RunningAt: optTime(r.RunningAt), FinishedAt: optTime(r.FinishedAt)})
	}
	return out, nil
}
