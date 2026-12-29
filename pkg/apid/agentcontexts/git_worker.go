package agentcontexts

// The git sync worker (ADR-20261218233807 amendment 10). For a branch it
// reads the newest commit and pushes the package as a version; for a pull
// request it compares the package with the one at the merge base and
// comments the difference and requests a check. A pull request never stores
// a version of the package.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	store "github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

// GitWorkStore is the store side of the worker.
type GitWorkStore interface {
	ClaimGitSync(ctx context.Context, owner string) (store.GitSyncWork, error)
	FinishGitSync(ctx context.Context, w store.GitSyncWork, r store.GitSyncResult) error
	RetryGitSync(ctx context.Context, w store.GitSyncWork, delay time.Duration, code, reason string) error
	PushGitSync(ctx context.Context, w store.GitSyncWork, b agentcontext.Bundle, note string) (int, error)
}

var _ GitWorkStore = (*store.Store)(nil)

// ChangedPaths are the paths that differ between two commits, a renamed
// file under both names, and the commit the comparison starts from.
type ChangedPaths struct {
	MergeBase string
	Paths     []string
}

// PullRequestHead is an open or closed pull request's branch to merge into
// and newest commit.
type PullRequestHead struct {
	Open       bool
	BaseBranch string
	Commit     string
}

// GitRepositories reads repositories through an account's installation.
type GitRepositories struct {
	Head func(ctx context.Context, accountID string, installationID int64, repository, branch string) (commit string, found bool, err error)
	// Archive streams the commit's tar.gz; truncated reports an archive
	// over max once the body is read.
	Archive func(ctx context.Context, accountID string, installationID int64, repository, commit string, max int64) (body io.ReadCloser, truncated func() bool, err error)
	// Changes fails on a comparison too large to be complete; MergeBase
	// answers for those too.
	Changes   func(ctx context.Context, accountID string, installationID int64, repository, base, head string) (ChangedPaths, error)
	MergeBase func(ctx context.Context, accountID string, installationID int64, repository, base, head string) (string, error)
	// PullRequest returns a pull request as it is now.
	PullRequest func(ctx context.Context, accountID string, installationID int64, repository string, number int64) (PullRequestHead, error)
	Comment     func(ctx context.Context, accountID string, installationID int64, repository string, number int64, marker, body string) error
}

// GitCheckStore is the store side of pull request checks (amendment 11).
type GitCheckStore interface {
	RequestCheck(ctx context.Context, w store.GitSyncWork, p store.PullRequestPackage) error
	CancelPullRequestChecks(ctx context.Context, w store.GitSyncWork) error
}

var _ GitCheckStore = (*store.Store)(nil)

// GitWorker syncs packages with their branches.
type GitWorker struct {
	Store GitWorkStore
	// Checks is nil on a host whose store has no pull request checks.
	Checks GitCheckStore
	Repos  GitRepositories
	// Allowed reports whether the account may use agent contexts now.
	Allowed func(ctx context.Context, accountID string) (bool, error)
	Log     *slog.Logger
	Owner   string
	TempDir string
}

// syncError ends a sync with a code its owner sees.
type syncError struct{ code, message string }

func (e *syncError) Error() string { return e.message }

const (
	gitSyncTimeout    = (api.AgentContextGitSyncLeaseSeconds - 60) * time.Second
	codeGitUnreadable = "agent_context_repository_unreadable"
	codeGitTooLarge   = "agent_context_repository_too_large"
)

// Run syncs until ctx ends: every due request, then a pause.
func (w *GitWorker) Run(ctx context.Context) {
	if w.Owner == "" {
		w.Owner = store.NewSuiteOwner()
	}
	ticker := time.NewTicker(api.AgentContextGitSyncPollSeconds * time.Second)
	defer ticker.Stop()
	for ctx.Err() == nil {
		w.sweepScratch(time.Now())
		for ctx.Err() == nil {
			if err := w.Step(ctx); err != nil {
				if !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrGitSyncLost) && ctx.Err() == nil && w.Log != nil {
					w.Log.WarnContext(ctx, "agent contexts: git sync failed", "err", err)
				}
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// scratch is the directory of the syncs' downloads.
func (w *GitWorker) scratch() string {
	dir := w.TempDir
	if dir == "" {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "faas-agent-context-git")
}

// sweepScratch removes downloads whose process ended before it could. No
// sync outlives its lease, so an older directory is nobody's.
func (w *GitWorker) sweepScratch(now time.Time) {
	entries, err := os.ReadDir(w.scratch())
	if err != nil {
		return // Nothing was downloaded yet.
	}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil || now.Sub(info.ModTime()) < api.AgentContextGitSyncLeaseSeconds*time.Second {
			continue
		}
		if err := os.RemoveAll(filepath.Join(w.scratch(), e.Name())); err != nil && w.Log != nil {
			w.Log.Warn("agent contexts: remove an old download", "err", err)
		}
	}
}

// Step runs one due sync. ErrNotFound means none is due.
func (w *GitWorker) Step(ctx context.Context) error {
	claimCtx, stop := context.WithTimeout(ctx, 5*time.Second)
	work, err := w.Store.ClaimGitSync(claimCtx, w.Owner)
	stop()
	if err != nil {
		return err
	}
	runCtx, cancel := context.WithTimeout(ctx, gitSyncTimeout)
	result, err := w.sync(runCtx, work)
	cancel()
	if ctx.Err() != nil {
		return ctx.Err() // The lease runs out and another worker continues.
	}
	if errors.Is(err, store.ErrGitSyncLost) {
		return err
	}
	saveCtx, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	if err == nil {
		return w.Store.FinishGitSync(saveCtx, work, result)
	}
	code, message, final := gitFailure(err)
	if !final && work.Attempts < api.AgentContextGitSyncAttemptsMax {
		delay := api.AgentContextGitSyncRetrySeconds * time.Second << (work.Attempts - 1)
		return errors.Join(err, w.Store.RetryGitSync(saveCtx, work, delay, code, message))
	}
	result.ErrorCode, result.Error = code, message
	if saveErr := w.Store.FinishGitSync(saveCtx, work, result); saveErr != nil || final {
		return saveErr
	}
	return err
}

// gitFailure names a failure for the package's owner and says whether
// trying again can help. Internal errors are not shown.
func gitFailure(err error) (code, message string, final bool) {
	var p *agentcontext.Problem
	var s *syncError
	switch {
	case errors.As(err, &p):
		return p.Code, p.Message, true
	case errors.As(err, &s):
		return s.code, s.message, true
	case errors.Is(err, store.ErrPackagesLimit), errors.Is(err, store.ErrStorageLimit):
		return "agent_context_quota_exceeded", "the plan's agent context package or storage limit is reached", true
	}
	return "agent_context_sync_unavailable", "the repository or the package store could not be reached", false
}

// refused turns githubd's permanent refusals into one the owner sees.
func refused(err error, format string, args ...any) error {
	final := false
	switch status.Code(err) {
	case codes.NotFound, codes.InvalidArgument, codes.PermissionDenied, codes.FailedPrecondition:
		final = true
	}
	var p *api.Problem
	if errors.As(err, &p) && p.Status >= 400 && p.Status < 500 && p.Status != http.StatusTooManyRequests {
		final = true
	}
	if final {
		return &syncError{codeGitUnreadable, fmt.Sprintf(format, args...)}
	}
	return fmt.Errorf(format+": %w", append(args, err)...)
}

func (w *GitWorker) sync(ctx context.Context, work store.GitSyncWork) (store.GitSyncResult, error) {
	if work.Attempts > api.AgentContextGitSyncAttemptsMax {
		return store.GitSyncResult{}, &syncError{"agent_context_sync_unavailable", "the sync was stopped repeatedly before it finished"}
	}
	allowed, err := w.Allowed(ctx, work.AccountID)
	if err != nil {
		return store.GitSyncResult{}, fmt.Errorf("check the account: %w", err)
	}
	if !allowed || !work.Plan.Valid() {
		return store.GitSyncResult{}, &syncError{"agent_contexts_unavailable", "agent contexts are not available to this account"}
	}
	src := work.Source
	head, found, err := w.Repos.Head(ctx, work.AccountID, src.InstallationID, src.Repository, src.Branch)
	if err != nil {
		return store.GitSyncResult{}, refused(err, "%s cannot be read; check that the Gregale GitHub App has access to it", src.Repository)
	}
	if !found {
		return store.GitSyncResult{}, &syncError{codeGitUnreadable, fmt.Sprintf("%s has no branch %s", src.Repository, src.Branch)}
	}
	if work.PullRequest > 0 {
		return w.pullRequest(ctx, work, head)
	}
	return w.branch(ctx, work, head)
}

func (w *GitWorker) branch(ctx context.Context, work store.GitSyncWork, head string) (store.GitSyncResult, error) {
	src := work.Source
	out := store.GitSyncResult{Commit: head, Kind: work.SyncedKind, Reads: work.SyncedReads, Version: src.SyncedVersion}
	if src.SyncedCommit != "" && src.SyncedCommit != head {
		// A forced push has another merge base, and the comparison would
		// miss what it dropped; an unavailable one just means reading it.
		c, err := w.Repos.Changes(ctx, work.AccountID, src.InstallationID, src.Repository, src.SyncedCommit, head)
		if err == nil && c.MergeBase == src.SyncedCommit && !touched(work, c.Paths) {
			return out, nil
		}
	}
	tree, err := w.read(ctx, work, head)
	if err != nil {
		return store.GitSyncResult{}, err
	}
	version, err := w.Store.PushGitSync(ctx, work, tree.Bundle, gitNote(src, head))
	if err != nil {
		return store.GitSyncResult{}, err
	}
	out.Kind, out.Reads, out.Version = tree.Kind, tree.Reads, &version
	if len(out.Reads) > api.AgentContextImportRefsMax {
		// Too many to keep: an unknown kind has every later change read.
		out.Kind, out.Reads = "", nil
	}
	return out, nil
}

// gitNote is the note of a synced version: the commit it came from.
func gitNote(src api.AgentContextGitSource, commit string) string {
	note := src.Repository + "@" + commit[:min(len(commit), 12)]
	if len(note) > api.AgentContextNoteMaxLen {
		return note[len(note)-api.AgentContextNoteMaxLen:]
	}
	return note
}

func touched(work store.GitSyncWork, paths []string) bool {
	for _, p := range paths {
		if agentcontext.TreeTouched(work.Source.Path, work.SyncedKind, work.SyncedReads, p) {
			return true
		}
	}
	return false
}

func (w *GitWorker) pullRequest(ctx context.Context, work store.GitSyncWork, base string) (store.GitSyncResult, error) {
	src := work.Source
	// The commit of the request may be an old one: deliveries are retried.
	pr, err := w.Repos.PullRequest(ctx, work.AccountID, src.InstallationID, src.Repository, int64(work.PullRequest))
	if err != nil {
		return store.GitSyncResult{}, refused(err, "pull request %d cannot be read", work.PullRequest)
	}
	if !pr.Open || pr.BaseBranch != src.Branch {
		if w.Checks == nil {
			return store.GitSyncResult{}, nil
		}
		return store.GitSyncResult{}, w.Checks.CancelPullRequestChecks(ctx, work)
	}
	work.Commit = pr.Commit
	c, err := w.Repos.Changes(ctx, work.AccountID, src.InstallationID, src.Repository, base, work.Commit)
	if err != nil {
		// A pull request with too many commits or files has no complete
		// list of paths. The packages at both ends are compared instead.
		c = ChangedPaths{}
		if c.MergeBase, err = w.Repos.MergeBase(ctx, work.AccountID, src.InstallationID, src.Repository, base, work.Commit); err != nil {
			return store.GitSyncResult{}, refused(err, "pull request %d cannot be compared with %s", work.PullRequest, src.Branch)
		}
	} else if !work.Commented && !touched(work, c.Paths) {
		// Once commented, a pull request that no longer touches the package
		// gets its comment corrected.
		return store.GitSyncResult{}, nil
	}
	before, err := w.read(ctx, work, c.MergeBase)
	var broken, p *agentcontext.Problem
	if err != nil && !errors.As(err, &broken) {
		return store.GitSyncResult{}, err
	}
	// A merge base without a readable package compares as an empty one.
	var body string
	check := store.PullRequestPackage{}
	if broken == nil {
		check.Before = &before.Bundle
	}
	after, err := w.read(ctx, work, work.Commit)
	switch {
	case errors.As(err, &p):
		if !work.Commented && broken != nil && broken.Code == p.Code && broken.Message == p.Message {
			return store.GitSyncResult{}, nil // It was broken before.
		}
		body = agentcontext.PullRequestProblem(src.Package, p)
		check.Problem = p
	case err != nil:
		return store.GitSyncResult{}, err
	default:
		change := agentcontext.CompareBundles(before.Bundle, after.Bundle)
		if change.Empty() && !work.Commented {
			return store.GitSyncResult{}, nil
		}
		body = agentcontext.PullRequestComment(src.Package, src.Path, src.Live, change, after.Bundle.Warnings)
		check.After = &after.Bundle
	}
	if w.Checks != nil {
		if err := w.Checks.RequestCheck(ctx, work, check); err != nil {
			return store.GitSyncResult{}, err
		}
	}
	err = w.Repos.Comment(ctx, work.AccountID, src.InstallationID, src.Repository, int64(work.PullRequest), "agent-context-"+src.Package, body)
	if err != nil {
		return store.GitSyncResult{}, refused(err, "the comment on pull request %d was refused", work.PullRequest)
	}
	return store.GitSyncResult{Commented: true}, nil
}

// read fetches a commit and reads the package from it.
func (w *GitWorker) read(ctx context.Context, work store.GitSyncWork, commit string) (agentcontext.Tree, error) {
	src := work.Source
	limit := api.AgentCheckoutArchiveMaxBytes[work.Plan.PlanIndex()]
	body, truncated, err := w.Repos.Archive(ctx, work.AccountID, src.InstallationID, src.Repository, commit, limit)
	if err != nil {
		return agentcontext.Tree{}, refused(err, "%s cannot be downloaded at %s", src.Repository, commit)
	}
	defer func() { _ = body.Close() }()
	if err := os.MkdirAll(w.scratch(), 0o700); err != nil {
		return agentcontext.Tree{}, fmt.Errorf("agent context sync: temp directory: %w", err)
	}
	dir, err := os.MkdirTemp(w.scratch(), "sync-*")
	if err != nil {
		return agentcontext.Tree{}, fmt.Errorf("agent context sync: temp directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	archive, err := os.Create(dir + "/archive.tar.gz")
	if err != nil {
		return agentcontext.Tree{}, fmt.Errorf("agent context sync: temp file: %w", err)
	}
	defer func() { _ = archive.Close() }()
	n, err := io.Copy(archive, io.LimitReader(body, limit+1))
	if err != nil {
		return agentcontext.Tree{}, fmt.Errorf("agent context sync: download: %w", err)
	}
	if n > limit || truncated() {
		return agentcontext.Tree{}, &syncError{codeGitTooLarge, fmt.Sprintf("the archive of %s exceeds %d bytes", src.Repository, limit)}
	}
	return readRepositoryArchive(ctx, archive, src.Package, strings.TrimSuffix(src.Path, "/"), dir+"/tree", api.AgentCheckoutExtractedMaxBytes[work.Plan.PlanIndex()])
}
