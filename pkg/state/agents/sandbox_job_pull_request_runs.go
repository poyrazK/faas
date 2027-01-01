package agents

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ErrSandboxJobPullRequestRunLost means another worker claimed or finished
// the run.
var ErrSandboxJobPullRequestRunLost = errors.New("sandbox job pull request run was claimed again")

const (
	SandboxJobPullRequestWaiting = "waiting"
	SandboxJobPullRequestRunning = "running"

	SandboxJobPullRequestSuccess        = "success"
	SandboxJobPullRequestFailure        = "failure"
	SandboxJobPullRequestTimedOut       = "timed_out"
	SandboxJobPullRequestCancelled      = "cancelled"
	SandboxJobPullRequestActionRequired = "action_required"

	SandboxJobPullRequestSuperseded        = "superseded"
	SandboxJobPullRequestClosed            = "pull_request_closed"
	SandboxJobPullRequestDraft             = "pull_request_draft"
	SandboxJobPullRequestBaseBranch        = "base_branch"
	SandboxJobPullRequestTriggerRemoved    = "trigger_removed"
	SandboxJobPullRequestDisabled          = "disabled"
	SandboxJobPullRequestFork              = "fork"
	SandboxJobPullRequestDefinitionSecrets = "definition_secrets"
	SandboxJobPullRequestRunLimit          = "SandboxJobPullRequestRunsWaitingMax"
	SandboxJobPullRequestGitHubUnavailable = "github_unavailable"
	SandboxJobPullRequestNoCapacity        = "no_capacity"
	SandboxJobPullRequestBranchDeleted     = "branch_deleted"
	// SandboxJobPullRequestPathsUnchanged is the reason of a success that ran no
	// job: the commit changes none of the trigger's paths.
	SandboxJobPullRequestPathsUnchanged = "paths_unchanged"
	// SandboxJobPullRequestMergeConflict and SandboxJobPullRequestMergeUnknown
	// keep a trigger that tests the merge result from running.
	SandboxJobPullRequestMergeConflict = "merge_conflict"
	SandboxJobPullRequestMergeUnknown  = "merge_unknown"

	SandboxJobEventPullRequest = "pull_request"
	SandboxJobEventPush        = "push"
	SandboxJobEventSchedule    = "schedule"
)

// repeatablePullRequestReasons stopped a run before it tested the commit, so a
// later event for the same commit starts it over. A pull request's changes
// depend on its base branch, which an event may have changed.
var repeatablePullRequestReasons = []string{
	SandboxJobPullRequestSuperseded, SandboxJobPullRequestClosed, SandboxJobPullRequestDraft, SandboxJobPullRequestBaseBranch,
	SandboxJobPullRequestTriggerRemoved, SandboxJobPullRequestDisabled, SandboxJobPullRequestDefinitionSecrets,
	SandboxJobPullRequestRunLimit, SandboxJobPullRequestGitHubUnavailable, SandboxJobPullRequestNoCapacity,
	SandboxJobPullRequestBranchDeleted, SandboxJobPullRequestPathsUnchanged,
	SandboxJobPullRequestMergeConflict, SandboxJobPullRequestMergeUnknown,
}

// SandboxJobPullRequestEvent is a verified delivery for an account's
// repository. Runs trust it only as a hint: the worker reads the pull request
// again before it starts a job.
type SandboxJobPullRequestEvent struct {
	Repository     string
	RepositoryID   int64
	InstallationID int64
	Number         int64
	HeadSHA        string
	BaseBranch     string
	Fork           bool
	// PushBranch is the branch of a push, which has no pull request Number.
	PushBranch string
	// Start is false for events that only end runs, such as a closed one.
	Start bool
}

// SandboxJobPullRequestLink ties a job to the pull request run that started
// it. The number separates its cache from every branch's. A push or a schedule has none, and
// shares the cache of its Branch.
type SandboxJobPullRequestLink struct {
	RunID               string `json:"run_id"`
	Number              int64  `json:"number"`
	Generation          int    `json:"generation,omitempty"`
	InfrastructureRetry int    `json:"infrastructure_retry,omitempty"`
	// BaseBranch names the cache a job may read, never write, when its pull
	// request has none yet.
	BaseBranch string `json:"base_branch,omitempty"`
	Branch     string `json:"branch,omitempty"`
}

// Key holds spaces, which reserves it outside the public idempotency-key
// grammar.
func (l SandboxJobPullRequestLink) Key() string {
	key := "pull request sandbox " + l.RunID + " " + strconv.Itoa(l.Generation)
	if l.InfrastructureRetry > 0 {
		key += " retry " + strconv.Itoa(l.InfrastructureRetry)
	}
	return key
}

// SandboxJobPullRequestRun is one trigger's claimed run for one head commit of
// a pull request, or of a Branch that was pushed or is on a schedule.
type SandboxJobPullRequestRun struct {
	SandboxJobPullRequestLink
	Event                 string
	AccountID, Definition string
	Repository            string
	RepositoryID          int64
	InstallationID        int64
	HeadSHA               string
	// MergeSHA is the commit to test in place of HeadSHA, or empty. The worker
	// sets it before it starts a job; it is not stored.
	MergeSHA string
	// Matrix is the combination this run tests, or empty.
	Matrix string
	// Workflow is the stored workflow this run starts instead of one job, and
	// WorkflowRunID the run it started.
	Workflow, WorkflowRunID   string
	State, Reason, StopReason string
	JobID                     string
	// Recheck asks a running run to read its pull request again.
	Recheck bool
	// Forced is set for a run that a person started over.
	Forced   bool
	Attempts int
	Age      time.Duration
	claim    string
}

// RecordSandboxJobPullRequest notes a pull request event: live runs of the
// pull request read it again, and each matching trigger gets one run for the
// head commit. A redelivered event starts nothing twice.
func (s *Store) RecordSandboxJobPullRequest(ctx context.Context, account string, e SandboxJobPullRequestEvent) error {
	return s.locked(ctx, account, func(tx pgx.Tx) error {
		if err := s.q.RecheckSandboxJobPullRequestRuns(ctx, tx, sqlc.RecheckSandboxJobPullRequestRunsParams{
			AccountID: account, RepositoryID: e.RepositoryID, PullNumber: e.Number, Branch: e.PushBranch, HeadSha: e.HeadSHA,
		}); err != nil {
			return err
		}
		if !e.Start {
			return nil
		}
		event, triggers, err := s.matchSandboxJobTriggers(ctx, tx, account, e)
		if err != nil || len(triggers) == 0 {
			return err
		}
		waiting, err := s.q.CountWaitingSandboxJobPullRequestRuns(ctx, tx, account)
		if err != nil {
			return err
		}
		for _, trigger := range triggers {
			for _, combination := range trigger.combinations {
				var result, reason string
				switch {
				case e.Fork:
					result, reason = SandboxJobPullRequestActionRequired, SandboxJobPullRequestFork
				case int(waiting) >= api.SandboxJobPullRequestRunsWaitingMax:
					result, reason = SandboxJobPullRequestFailure, SandboxJobPullRequestRunLimit
				default:
					waiting++
				}
				if err := s.q.RecordSandboxJobPullRequestRun(ctx, tx, sqlc.RecordSandboxJobPullRequestRunParams{
					AccountID: account, Name: trigger.name, Repository: e.Repository, RepositoryID: e.RepositoryID, InstallationID: e.InstallationID,
					Event: event, PullNumber: e.Number, Branch: e.PushBranch, HeadSha: e.HeadSHA, Matrix: combination, Workflow: trigger.workflow,
					Result: result, Reason: reason, Repeatable: repeatablePullRequestReasons,
				}); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

// sandboxJobTriggerMatch is a trigger an event starts, with its matrix
// combinations, or one empty one.
type sandboxJobTriggerMatch struct {
	name, workflow string
	combinations   []string
}

func matchedSandboxJobTrigger(name, workflow string, raw []byte) (sandboxJobTriggerMatch, error) {
	var matrix api.SandboxJobMatrix
	if err := json.Unmarshal(raw, &matrix); err != nil {
		return sandboxJobTriggerMatch{}, fmt.Errorf("decode sandbox job trigger matrix: %w", err)
	}
	return sandboxJobTriggerMatch{name: name, workflow: workflow, combinations: matrix.Combinations()}, nil
}

func (s *Store) matchSandboxJobTriggers(ctx context.Context, tx pgx.Tx, account string, e SandboxJobPullRequestEvent) (string, []sandboxJobTriggerMatch, error) {
	var out []sandboxJobTriggerMatch
	add := func(name, workflow string, matrix []byte) error {
		match, err := matchedSandboxJobTrigger(name, workflow, matrix)
		out = append(out, match)
		return err
	}
	if e.PushBranch != "" {
		rows, err := s.q.MatchSandboxJobPushTriggers(ctx, tx, sqlc.MatchSandboxJobPushTriggersParams{
			AccountID: account, RepositoryID: e.RepositoryID, Branch: e.PushBranch,
		})
		for _, row := range rows {
			err = errors.Join(err, add(row.Name, row.Workflow, row.Matrix))
		}
		return SandboxJobEventPush, out, err
	}
	rows, err := s.q.MatchSandboxJobPullRequestTriggers(ctx, tx, sqlc.MatchSandboxJobPullRequestTriggersParams{
		AccountID: account, RepositoryID: e.RepositoryID, BaseBranch: e.BaseBranch,
	})
	for _, row := range rows {
		err = errors.Join(err, add(row.Name, row.Workflow, row.Matrix))
	}
	return SandboxJobEventPullRequest, out, err
}

// SandboxJobPullRequestRerun is a verified request from GitHub to run a commit
// again. Without a RunID it means every run of the commit.
type SandboxJobPullRequestRerun struct {
	Repository     string
	RepositoryID   int64
	InstallationID int64
	HeadSHA        string
	RunID          string
	// CheckNumber is the attempt the RunID's Check showed. A repeated request
	// names an old one and starts nothing.
	CheckNumber int
}

// RerunSandboxJobPullRequest starts ended runs over, also after a verdict, and
// returns how many. A live run keeps going.
func (s *Store) RerunSandboxJobPullRequest(ctx context.Context, account string, e SandboxJobPullRequestRerun) (int, error) {
	count := 0
	err := s.locked(ctx, account, func(tx pgx.Tx) error {
		ids, err := s.q.ListRerunnableSandboxJobPullRequestRuns(ctx, tx, sqlc.ListRerunnableSandboxJobPullRequestRunsParams{
			AccountID: account, RepositoryID: e.RepositoryID, HeadSha: e.HeadSHA, RunID: e.RunID, CheckNumber: int32(e.CheckNumber),
		})
		if err != nil || len(ids) == 0 {
			return err
		}
		waiting, err := s.q.CountWaitingSandboxJobPullRequestRuns(ctx, tx, account)
		if err != nil {
			return err
		}
		for _, id := range ids {
			var result, reason string
			if int(waiting) >= api.SandboxJobPullRequestRunsWaitingMax {
				result, reason = SandboxJobPullRequestFailure, SandboxJobPullRequestRunLimit
			} else {
				waiting++
			}
			if err := s.q.RerunSandboxJobPullRequestRun(ctx, tx, sqlc.RerunSandboxJobPullRequestRunParams{
				ID: id, Repository: e.Repository, InstallationID: e.InstallationID, Result: result, Reason: reason,
			}); err != nil {
				return err
			}
		}
		count = len(ids)
		return nil
	})
	return count, err
}

// ClaimSandboxJobPullRequestRun leases the next due run.
func (s *Store) ClaimSandboxJobPullRequestRun(ctx context.Context) (SandboxJobPullRequestRun, error) {
	row, err := s.q.ClaimSandboxJobPullRequestRun(ctx, s.pool, api.SandboxJobPullRequestClaimSeconds)
	if errors.Is(err, pgx.ErrNoRows) {
		return SandboxJobPullRequestRun{}, ErrNotFound
	}
	if err != nil {
		return SandboxJobPullRequestRun{}, err
	}
	return SandboxJobPullRequestRun{
		SandboxJobPullRequestLink: SandboxJobPullRequestLink{RunID: row.ID, Number: row.PullNumber, Branch: row.Branch, Generation: int(row.Generation), InfrastructureRetry: int(row.InfrastructureRetry)},
		Event:                     row.Event, AccountID: row.AccountID, Definition: row.Name, Repository: row.Repository, RepositoryID: row.RepositoryID,
		InstallationID: row.InstallationID, HeadSHA: row.HeadSha, Matrix: row.Matrix, Workflow: row.Workflow, WorkflowRunID: row.WorkflowRunID, State: row.State, Reason: row.Reason, StopReason: row.StopReason,
		JobID: row.JobID, Recheck: row.Recheck, Forced: row.Forced, Attempts: int(row.Attempts), Age: time.Duration(row.AgeSeconds) * time.Second, claim: row.Claim,
	}, nil
}

// SandboxJobPushBaseline returns the newest commit on a push's branch that
// passed the run's job with this revision of its definition, or an empty string.
func (s *Store) SandboxJobPushBaseline(ctx context.Context, run SandboxJobPullRequestRun, revision int) (string, error) {
	sha, err := s.q.GetSandboxJobPushBaseline(ctx, s.pool, sqlc.GetSandboxJobPushBaselineParams{ID: run.RunID, Revision: int32(revision)})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return sha, err
}

func pullRequestRunWrite(rows int64, err error) error {
	if err == nil && rows == 0 {
		return ErrSandboxJobPullRequestRunLost
	}
	return err
}

// DelaySandboxJobPullRequestRun hands the run back for a later claim. A
// non-empty reason counts an attempt and is kept as the run's last obstacle.
func (s *Store) DelaySandboxJobPullRequestRun(ctx context.Context, run SandboxJobPullRequestRun, delay time.Duration, reason string) error {
	attempt := int32(0)
	if reason != "" {
		attempt = 1
	}
	return pullRequestRunWrite(s.q.DelaySandboxJobPullRequestRun(ctx, s.pool, sqlc.DelaySandboxJobPullRequestRunParams{
		ID: run.RunID, Claim: run.claim, DelaySeconds: int32(delay / time.Second), Recheck: run.Recheck, Reason: reason, Attempt: attempt,
	}))
}

// StartSandboxJobPullRequestRun records the run's admitted job.
func (s *Store) StartSandboxJobPullRequestRun(ctx context.Context, run SandboxJobPullRequestRun, job SandboxJob) error {
	revision := 0
	if job.Request.Definition != nil {
		revision = job.Request.Definition.Revision
	}
	return pullRequestRunWrite(s.q.StartSandboxJobPullRequestRun(ctx, s.pool, sqlc.StartSandboxJobPullRequestRunParams{
		ID: run.RunID, Claim: run.claim, JobID: job.ID, Revision: optInt(revision),
	}))
}

// StopSandboxJobPullRequestRun makes the run cancel its job and finish.
func (s *Store) StopSandboxJobPullRequestRun(ctx context.Context, run SandboxJobPullRequestRun, reason string) error {
	return pullRequestRunWrite(s.q.StopSandboxJobPullRequestRun(ctx, s.pool, sqlc.StopSandboxJobPullRequestRunParams{ID: run.RunID, Claim: run.claim, StopReason: reason}))
}

// ReplaceSandboxJobPullRequestRuns stops the trigger's other live runs for the
// pull request or branch and reports how many have yet to finish. A push only
// stops runs that wait.
func (s *Store) ReplaceSandboxJobPullRequestRuns(ctx context.Context, run SandboxJobPullRequestRun) (int, error) {
	live, err := s.q.ReplaceSandboxJobPullRequestRuns(ctx, s.pool, sqlc.ReplaceSandboxJobPullRequestRunsParams{ID: run.RunID, Claim: run.claim})
	return int(live), err
}

// RetrySandboxJobPullRequestRun admits a new job after an infrastructure
// failure that ran no command.
func (s *Store) RetrySandboxJobPullRequestRun(ctx context.Context, run SandboxJobPullRequestRun, delay time.Duration) error {
	return pullRequestRunWrite(s.q.RetrySandboxJobPullRequestRun(ctx, s.pool, sqlc.RetrySandboxJobPullRequestRunParams{ID: run.RunID, Claim: run.claim, DelaySeconds: int32(delay / time.Second)}))
}

func (s *Store) FinishSandboxJobPullRequestRun(ctx context.Context, run SandboxJobPullRequestRun, result, reason string) error {
	return pullRequestRunWrite(s.q.FinishSandboxJobPullRequestRun(ctx, s.pool, sqlc.FinishSandboxJobPullRequestRunParams{ID: run.RunID, Claim: run.claim, Result: result, Reason: reason}))
}
