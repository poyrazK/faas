package releasecause

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"golang.org/x/sync/errgroup"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/release"
	"github.com/onebox-faas/faas/pkg/apid/releasenotes"
	"github.com/onebox-faas/faas/pkg/githubd"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// Store is the request telemetry the service compares.
type Store interface {
	RequestTelemetryErrorsByRoute(ctx context.Context, arg sqlc.RequestTelemetryErrorsByRouteParams) ([]sqlc.RequestTelemetryErrorsByRouteRow, error)
	RequestTelemetryBaselineP95ByRoute(ctx context.Context, arg sqlc.RequestTelemetryBaselineP95ByRouteParams) ([]sqlc.RequestTelemetryBaselineP95ByRouteRow, error)
}

// GitHub reads the repository with an installation's token.
type GitHub struct {
	Compare    releasenotes.CompareFunc
	ReadCommit func(ctx context.Context, token, repository, commit string) (githubd.CommitChange, error)
	Revert     func(ctx context.Context, token, repository, branch, commit string) (githubd.Revert, error)
}

// LiveGitHub asks GitHub.
func LiveGitHub() GitHub {
	return GitHub{Compare: releasenotes.GitHubCompare, Revert: githubd.RevertCommit,
		ReadCommit: func(ctx context.Context, token, repository, commit string) (githubd.CommitChange, error) {
			return githubd.ReadCommitChange(ctx, githubd.NewHTTPClient(), token, repository, commit, api.ReleaseCauseFilesMax)
		}}
}

// Service looks for the change that broke a release.
type Service struct {
	Store Store
	// Issues and Rollbacks may be nil: an embedded store has neither.
	Issues    state.ReleaseCauseStore
	Rollbacks state.RollbackOutcomeStore
	GitHub    GitHub
	Now       func() time.Time
}

// Release is the one to judge and the one before it.
type Release struct {
	App      state.App
	From, To state.Deployment
	Diff     api.ReleaseDiff
}

// Source is the connected repository. Note says why there is none.
type Source struct {
	Repository, Note string
	Token            func(ctx context.Context) (string, error)
}

// Explain answers which change broke the release. An error means Gregale's
// own records could not be read; a problem with GitHub is part of the answer.
func (s Service) Explain(ctx context.Context, r Release, source Source) (api.ReleaseCause, error) {
	out := api.ReleaseCause{App: r.App.Slug, DeploymentID: r.To.ID, Revision: r.To.Revision, BaselineID: r.From.ID, BaselineRevision: r.From.Revision,
		Failures: []api.ReleaseCauseFailure{}, Suspects: []api.ReleaseCauseSuspect{}, OtherChanges: OtherChanges(r.Diff)}
	if err := s.rollback(ctx, r, &out); err != nil {
		return out, err
	}
	in := Inputs{Root: r.App.RootDir, OnlyCode: out.OtherChanges == ""}
	if err := s.failures(ctx, r, &out, &in); err != nil {
		return out, err
	}
	switch {
	case !out.RolledBack && len(out.Failures) == 0:
		out.Status = api.ReleaseCauseNoFailure
	case r.From.CommitSHA != "" && r.From.CommitSHA == r.To.CommitSHA:
		out.Status = api.ReleaseCauseNoCodeChange
	default:
		s.blame(ctx, r, source, &out, in)
	}
	out.Summary = Summary(out)
	return out, nil
}

// First is the answer for a release with none before it.
func First(app state.App, d state.Deployment) api.ReleaseCause {
	out := api.ReleaseCause{App: app.Slug, DeploymentID: d.ID, Revision: d.Revision, Status: api.ReleaseCauseFirstRelease,
		Failures: []api.ReleaseCauseFailure{}, Suspects: []api.ReleaseCauseSuspect{}}
	out.Summary = Summary(out)
	return out
}

// rollback reads whether, when and why traffic left the release.
func (s Service) rollback(ctx context.Context, r Release, out *api.ReleaseCause) error {
	d := r.To
	if s.Rollbacks != nil {
		record, err := s.Rollbacks.LatestRollbackFromDeployment(ctx, r.App.ID, d.ID)
		switch {
		case err == nil && record.Status == state.RollbackStatusComplete:
			out.RolledBack, out.RolledBackAt = true, record.FinishedAt
		case err != nil && !errors.Is(err, state.ErrNotFound):
			return fmt.Errorf("releasecause: read rollback: %w", err)
		}
	}
	if !out.RolledBack && (d.RolloutState == api.DebugRolloutAborted && d.Status != state.DeployCancelled || d.LastAutoRollbackReason != "") {
		out.RolledBack, out.RolledBackAt = true, d.RolloutAbortedAt
	}
	if decision := release.DecodeDecision(d.RolloutDecision); decision != nil && decision.Kind == api.RolloutDecisionAbort {
		out.Reason = decision.Summary
	}
	if out.Reason == "" && out.RolledBack {
		out.Reason = d.RolloutAbortedReason
	}
	return nil
}

// failures reads what the release did worse than the one before it.
func (s Service) failures(ctx context.Context, r Release, out *api.ReleaseCause, in *Inputs) error {
	if s.Issues != nil {
		issues, err := s.Issues.ReleaseCauseIssues(ctx, r.App.ID, r.To.ID, r.From.ID, api.ReleaseCauseIssuesMax)
		if err != nil {
			return fmt.Errorf("releasecause: read errors: %w", err)
		}
		for _, issue := range issues {
			e := NewError(issue)
			in.Errors = append(in.Errors, e)
			out.Failures = append(out.Failures, e.Failure)
		}
	}
	const window = api.ReleaseCauseWindowHours * time.Hour
	start := r.To.CreatedAt
	if r.To.RolloutStartedAt != nil {
		start = *r.To.RolloutStartedAt
	}
	end := start.Add(window)
	if out.RolledBackAt != nil && out.RolledBackAt.Before(end) {
		end = out.RolledBackAt.Add(time.Minute) // the last requests arrive late
	}
	if now := s.Now(); now.Before(end) {
		end = now
	}
	now, err := s.routes(ctx, r.App.ID, r.To.ID, start, end)
	if err != nil {
		return err
	}
	before, err := s.routes(ctx, r.App.ID, r.From.ID, start.Add(-window), start)
	if err != nil {
		return err
	}
	in.Routes = WorseRoutes(now, before)
	out.Failures = append(out.Failures, in.Routes...)
	return nil
}

func (s Service) routes(ctx context.Context, appID, deploymentID string, from, until time.Time) (map[string]RouteSample, error) {
	out := map[string]RouteSample{}
	if !until.After(from) {
		return out, nil
	}
	errs, err := s.Store.RequestTelemetryErrorsByRoute(ctx, sqlc.RequestTelemetryErrorsByRouteParams{AppID: pgUUID(appID),
		DeploymentID: pgUUID(deploymentID), ReceivedAt: pgTime(from), ReceivedAt_2: pgTime(until), Column5: true})
	if err != nil {
		return nil, fmt.Errorf("releasecause: read route errors: %w", err)
	}
	for _, row := range errs {
		out[row.Route] = RouteSample{Requests: row.Requests, ServerErrors: row.ErrorRequests}
	}
	p95, err := s.Store.RequestTelemetryBaselineP95ByRoute(ctx, sqlc.RequestTelemetryBaselineP95ByRouteParams{AppID: pgUUID(appID),
		DeploymentID: pgUUID(deploymentID), ReceivedAt: pgTime(from), ReceivedAt_2: pgTime(until), Column5: true})
	if err != nil {
		return nil, fmt.Errorf("releasecause: read route latency: %w", err)
	}
	for _, row := range p95 {
		if sample, ok := out[row.Route]; ok {
			sample.P95MS = int(row.P95Ms)
			out[row.Route] = sample
		}
	}
	return out, nil
}

// blame compares the failures with what each change touched.
func (s Service) blame(ctx context.Context, r Release, source Source, out *api.ReleaseCause, in Inputs) {
	ctx, cancel := context.WithTimeout(ctx, api.ReleaseCauseTimeoutSecs*time.Second)
	defer cancel()
	out.Status = api.ReleaseCauseUnavailable
	if out.Note = source.Note; out.Note != "" {
		return
	}
	token, err := source.Token(ctx)
	if err != nil {
		out.Note = releasenotes.GitHubUnavailable
		return
	}
	changes, all, behind, err := s.changes(ctx, token, source.Repository, r)
	if err != nil {
		out.Note = releasenotes.GitHubUnavailable
		if errors.Is(err, githubd.ErrCommitsNotFound) {
			out.Note = releasenotes.CommitsGone
		}
		return
	}
	out.TotalChanges = all
	if all == 0 {
		out.Status, out.Note = api.ReleaseCauseUnclear, "this release brought no new commits"
		if behind > 0 {
			out.Note = "this release went back to older code, so what broke may be missing from it"
		}
		return
	}
	in.Changes, in.Complete = s.readFiles(ctx, token, source.Repository, changes[:min(len(changes), api.ReleaseCauseCommitsMax)])
	for _, c := range in.Changes {
		if c.Files != nil {
			out.ChangesChecked++
		}
	}
	in.Complete = in.Complete && len(changes) == all
	out.Status, out.Suspects = Find(in)
	out.Note = blameNote(*out, in)
}

func blameNote(out api.ReleaseCause, in Inputs) string {
	switch {
	case out.ChangesChecked < out.TotalChanges:
		return fmt.Sprintf("only %d of %d changes were checked", out.ChangesChecked, out.TotalChanges)
	case len(in.Errors) == 0 && out.Status != api.ReleaseCauseLikely:
		return "no error with a stack trace was recorded for this release; turn on Issues to get them"
	}
	return ""
}

// changes lists the release's changes, newest first. all counts them, also
// those GitHub did not list; behind counts the commits it lost.
func (s Service) changes(ctx context.Context, token, repository string, r Release) (changes []githubd.ComparedCommit, all, behind int, err error) {
	compared, err := s.GitHub.Compare(ctx, token, repository, r.From.CommitSHA, r.To.CommitSHA)
	if err != nil {
		return nil, 0, 0, err
	}
	changes = Mainline(compared.Commits, r.To.CommitSHA)
	all = len(changes)
	// GitHub lists the newest 250. When there are more, the walk ends at one
	// it did not list and the older changes are unknown.
	if missing := compared.Total - len(compared.Commits); missing > 0 {
		all += missing
	}
	return changes, all, compared.Behind, nil
}

// readFiles reads what each commit changed. A commit that cannot be read
// stays without files; complete is false then.
func (s Service) readFiles(ctx context.Context, token, repository string, commits []githubd.ComparedCommit) ([]Change, bool) {
	out := make([]Change, len(commits))
	complete := make([]bool, len(commits))
	var reads errgroup.Group
	reads.SetLimit(api.ReleaseCauseReads)
	for i, c := range commits {
		out[i].Commit, out[i].Pull = releasenotes.Describe(repository, c)
		reads.Go(func() error {
			change, err := s.GitHub.ReadCommit(ctx, token, repository, c.SHA)
			if err == nil {
				out[i].Files, complete[i] = append([]githubd.CommitFile{}, change.Files...), !change.Truncated
			}
			return nil
		})
	}
	_ = reads.Wait()
	return out, !slices.Contains(complete, false)
}

// ErrNotInRelease means the commit is not one the release brought.
var ErrNotInRelease = errors.New("releasecause: the commit is not a change of this release")

// Revert reads what undoes one of the release's changes.
func (s Service) Revert(ctx context.Context, r Release, source Source, token, branch, commit string) (Change, githubd.Revert, error) {
	changes, _, _, err := s.changes(ctx, token, source.Repository, r)
	if err != nil {
		return Change{}, githubd.Revert{}, err
	}
	i := slices.IndexFunc(changes, func(c githubd.ComparedCommit) bool { return strings.EqualFold(c.SHA, commit) })
	if i < 0 {
		return Change{}, githubd.Revert{}, ErrNotInRelease
	}
	var change Change
	change.Commit, change.Pull = releasenotes.Describe(source.Repository, changes[i])
	revert, err := s.GitHub.Revert(ctx, token, source.Repository, branch, changes[i].SHA)
	return change, revert, err
}

func pgUUID(id string) pgtype.UUID {
	parsed, err := uuid.Parse(id)
	return pgtype.UUID{Bytes: parsed, Valid: err == nil}
}

func pgTime(t time.Time) pgtype.Timestamptz { return pgtype.Timestamptz{Time: t, Valid: true} }
