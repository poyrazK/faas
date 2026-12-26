package agentcontexts

// Packages that follow a branch (ADR-20261218233807 amendment 10). apid
// writes sources and works the sync requests; githubd only requests syncs,
// from push and pull request deliveries.

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts/sqlc"
)

var (
	// ErrGitInstallation means the account has no such GitHub installation.
	ErrGitInstallation = errors.New("agentcontexts: no such GitHub installation")
	// ErrGitSyncLost means another worker holds the sync, or its source
	// changed while it ran.
	ErrGitSyncLost = errors.New("agentcontexts: git sync lease lost")
)

func gitSourceOut(s sqlc.AgentContextGitSource, y sqlc.AgentContextGitSync) api.AgentContextGitSource {
	out := api.AgentContextGitSource{Package: s.Name, Repository: s.Repository, Branch: s.Branch, Path: s.Path,
		InstallationID: s.InstallationID, Live: s.Live, State: y.State, ErrorCode: y.ErrorCode, Error: y.Error,
		SyncedCommit: s.SyncedCommit, SyncedVersion: intPtr(s.SyncedVersion), Checks: len(s.Checks) > 0, CreatedAt: s.CreatedAt.Time}
	if s.SyncedAt.Valid {
		out.SyncedAt = &s.SyncedAt.Time
	}
	return out
}

// PutGitSource makes a package follow a branch and requests its first sync.
// The package itself is created by that sync's push.
func (s *Store) PutGitSource(ctx context.Context, accountID string, plan api.Plan, name string, req api.PutAgentContextGitSourceRequest) (api.AgentContextGitSource, error) {
	limits, _ := api.LimitsFor(plan)
	inst, found, err := s.Installation(ctx, accountID, req.InstallationID)
	if err != nil {
		return api.AgentContextGitSource{}, err
	}
	if !found {
		return api.AgentContextGitSource{}, ErrGitInstallation
	}
	err = s.write(ctx, accountID, func(tx pgx.Tx, acct pgtype.UUID) error {
		n, err := s.q.CountGitSources(ctx, tx, sqlc.CountGitSourcesParams{AccountID: acct, Name: name})
		if err != nil {
			return err
		}
		if int(n) >= limits.AgentContextPackagesMax {
			return ErrPackagesLimit
		}
		before, err := s.q.GitSourceBefore(ctx, tx, sqlc.GitSourceBeforeParams{AccountID: acct, Name: name,
			Repository: req.Repository, Branch: req.Branch, Path: req.Path, Live: req.Live})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		// Declared again as it was, a source keeps what it synced: forgetting
		// it would push the branch's version again and undo a rollback.
		reset := before.Moved || before.NowLive
		if before.Moved {
			if err := s.cancelChecks(ctx, tx, acct, name, 0, "The package follows another branch now."); err != nil {
				return err
			}
		}
		if err := s.q.UpsertGitSource(ctx, tx, sqlc.UpsertGitSourceParams{AccountID: acct, Name: name, InstallationID: inst,
			Repository: req.Repository, Branch: req.Branch, Path: req.Path, Live: req.Live, Reset: reset}); err != nil {
			return err
		}
		if reset {
			if err := s.q.DeleteGitSyncs(ctx, tx, sqlc.DeleteGitSyncsParams{AccountID: acct, Name: name, PullRequests: before.Moved}); err != nil {
				return err
			}
		}
		_, err = s.q.RequestGitSync(ctx, tx, sqlc.RequestGitSyncParams{AccountID: acct, Name: name})
		return err
	})
	if err != nil {
		return api.AgentContextGitSource{}, err
	}
	return s.GitSource(ctx, accountID, name)
}

// GitSource returns the branch a package follows.
func (s *Store) GitSource(ctx context.Context, accountID, name string) (api.AgentContextGitSource, error) {
	acct, err := id(accountID)
	if err != nil {
		return api.AgentContextGitSource{}, err
	}
	row, err := s.q.GetGitSource(ctx, s.pool, sqlc.GetGitSourceParams{AccountID: acct, Name: name})
	if err != nil {
		return api.AgentContextGitSource{}, notFound(err)
	}
	return gitSourceOut(row.AgentContextGitSource, row.AgentContextGitSync), nil
}

// DeleteGitSource stops a package following its branch; its versions stay.
func (s *Store) DeleteGitSource(ctx context.Context, accountID, name string) error {
	return s.write(ctx, accountID, func(tx pgx.Tx, acct pgtype.UUID) error {
		n, err := s.q.DeleteGitSource(ctx, tx, sqlc.DeleteGitSourceParams{AccountID: acct, Name: name})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrNotFound
		}
		return s.cancelChecks(ctx, tx, acct, name, 0, "The package no longer follows the branch.")
	})
}

// RequestGitSync asks for a sync of the branch's newest commit.
func (s *Store) RequestGitSync(ctx context.Context, accountID, name string) (api.AgentContextGitSource, error) {
	acct, err := id(accountID)
	if err != nil {
		return api.AgentContextGitSource{}, err
	}
	n, err := s.q.RequestGitSync(ctx, s.pool, sqlc.RequestGitSyncParams{AccountID: acct, Name: name})
	if err != nil {
		return api.AgentContextGitSource{}, err
	}
	if n == 0 {
		return api.AgentContextGitSource{}, ErrNotFound
	}
	return s.GitSource(ctx, accountID, name)
}

// GitChange is a push to a branch (PullRequest 0), or a pull request into
// one and its head commit.
type GitChange struct {
	InstallationID int64
	Repository     string
	Branch         string
	PullRequest    int
	Commit         string
	// Closed means the pull request was closed. It is only looked at for a
	// check that still runs.
	Closed bool
}

// RequestGitSyncs requests a sync of every package that follows the branch
// and returns how many. A push needs no commit: the worker reads the
// branch's head, so deliveries may arrive out of order.
func (s *Store) RequestGitSyncs(ctx context.Context, c GitChange) (int64, error) {
	if c.PullRequest == 0 {
		c.Commit = ""
	}
	var n int64
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) (err error) {
		if err := s.adopt(ctx, tx, c.InstallationID, []string{c.Repository}); err != nil {
			return err
		}
		n, err = s.q.RequestGitSyncs(ctx, tx, sqlc.RequestGitSyncsParams{PrNumber: int32(c.PullRequest), CommitSha: c.Commit,
			InstallationID: c.InstallationID, Repository: c.Repository, Branch: c.Branch, Closed: c.Closed})
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("request context package syncs: %w", err)
	}
	return n, nil
}

// AdoptInstallation moves an account's packages to an installation that has
// their repositories, when the one they were connected through is gone, and
// requests their syncs. Installing the GitHub App again makes a new one.
func (s *Store) AdoptInstallation(ctx context.Context, installationID int64, repositories []string) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return s.adopt(ctx, tx, installationID, repositories) })
	if err != nil {
		return fmt.Errorf("move context packages to installation %d: %w", installationID, err)
	}
	return nil
}

func (s *Store) adopt(ctx context.Context, tx pgx.Tx, installationID int64, repositories []string) error {
	names := make([]string, len(repositories))
	for i, r := range repositories {
		names[i] = strings.ToLower(r)
	}
	moved, err := s.q.AdoptGitSources(ctx, tx, sqlc.AdoptGitSourcesParams{InstallationID: installationID, Repositories: names})
	if err != nil {
		return err
	}
	for _, m := range moved {
		if _, err := s.q.RequestGitSync(ctx, tx, sqlc.RequestGitSyncParams(m)); err != nil {
			return err
		}
	}
	return nil
}

// GitSyncWork is one claimed sync request with its source.
type GitSyncWork struct {
	AccountID   string
	Plan        api.Plan
	Source      api.AgentContextGitSource
	SyncedKind  string
	SyncedReads []string
	PullRequest int
	Commit      string
	Attempts    int
	Commented   bool

	owner string
	seq   int64
}

// ClaimGitSync leases one due sync. ErrNotFound means none is due.
func (s *Store) ClaimGitSync(ctx context.Context, owner string) (GitSyncWork, error) {
	var out GitSyncWork
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		y, err := s.q.ClaimGitSync(ctx, tx, sqlc.ClaimGitSyncParams{Owner: owner, LeaseSeconds: api.AgentContextGitSyncLeaseSeconds})
		if err != nil {
			return notFound(err)
		}
		src, err := s.q.GitSourceForWork(ctx, tx, sqlc.GitSourceForWorkParams{AccountID: y.AccountID, Name: y.Name})
		if err != nil {
			return err
		}
		out = GitSyncWork{AccountID: idString(y.AccountID), Plan: api.Plan(src.Plan), Source: gitSourceOut(src.AgentContextGitSource, y),
			SyncedKind: src.AgentContextGitSource.SyncedKind, SyncedReads: src.AgentContextGitSource.SyncedReads, PullRequest: int(y.PrNumber), Commit: y.CommitSha,
			Attempts: int(y.Attempts), Commented: y.Commented, owner: owner, seq: y.Seq}
		return nil
	})
	return out, err
}

// GitSyncResult is how a sync ended. A branch sync that read the
// repository names the commit, kind and version it left the package at, and
// the files an import looked up.
type GitSyncResult struct {
	Commit    string
	Kind      string
	Reads     []string
	Version   *int
	Commented bool
	ErrorCode string
	Error     string
}

// PushGitSync stores what a branch sync read, unless the source was changed
// or removed, or the lease lost, while it ran (ErrGitSyncLost). A bundle
// equal to the version the last sync left is not pushed again, so a rollback
// or a version pushed another way stands until the branch changes the
// package.
func (s *Store) PushGitSync(ctx context.Context, w GitSyncWork, b agentcontext.Bundle, note string) (int, error) {
	version := 0
	err := s.write(ctx, w.AccountID, func(tx pgx.Tx, acct pgtype.UUID) error {
		held, err := s.q.HeldGitSync(ctx, tx, sqlc.HeldGitSyncParams{AccountID: acct, Name: w.Source.Package, Owner: w.owner})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrGitSyncLost
		}
		if err != nil {
			return err
		}
		if held.SyncedVersion.Valid && held.SyncedDigest.String == b.Digest {
			version = int(held.SyncedVersion.Int32)
			return nil
		}
		out, err := s.push(ctx, tx, acct, w.Plan, b, note, held.Live)
		version = out.Version.Version
		return err
	})
	return version, err
}

// FinishGitSync ends a sync, failed when the result has an error code.
func (s *Store) FinishGitSync(ctx context.Context, w GitSyncWork, r GitSyncResult) error {
	acct, err := id(w.AccountID)
	if err != nil {
		return err
	}
	state := api.AgentContextGitSyncDone
	if r.ErrorCode != "" {
		state = api.AgentContextGitSyncFailed
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		n, err := s.q.FinishGitSync(ctx, tx, sqlc.FinishGitSyncParams{AccountID: acct, Name: w.Source.Package, PrNumber: int32(w.PullRequest),
			Owner: w.owner, Seq: w.seq, State: state, ErrorCode: clip(r.ErrorCode, 64), Error: strings.ToValidUTF8(clip(r.Error, 1024), ""), Commented: r.Commented})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrGitSyncLost
		}
		if r.Commit == "" {
			return nil
		}
		return s.q.RecordGitSynced(ctx, tx, sqlc.RecordGitSyncedParams{AccountID: acct, Name: w.Source.Package,
			SyncedCommit: r.Commit, SyncedKind: r.Kind, SyncedReads: append([]string{}, r.Reads...), SyncedVersion: int4(r.Version)})
	})
}

// RetryGitSync leaves a sync for later after a failure that may pass.
func (s *Store) RetryGitSync(ctx context.Context, w GitSyncWork, delay time.Duration, code, reason string) error {
	acct, err := id(w.AccountID)
	if err != nil {
		return err
	}
	n, err := s.q.RetryGitSync(ctx, s.pool, sqlc.RetryGitSyncParams{AccountID: acct, Name: w.Source.Package, PrNumber: int32(w.PullRequest),
		Owner: w.owner, DelaySeconds: int32(delay / time.Second), ErrorCode: clip(code, 64), Error: strings.ToValidUTF8(clip(reason, 1024), "")})
	if err == nil && n == 0 {
		return ErrGitSyncLost
	}
	return err
}

// SweepGitSyncs removes finished pull request rows past their retention.
func (s *Store) SweepGitSyncs(ctx context.Context, now time.Time, batch int) (int64, error) {
	return s.q.SweepGitSyncs(ctx, s.pool, sqlc.SweepGitSyncsParams{Batch: int32(batch),
		Cutoff: pgtype.Timestamptz{Time: now.AddDate(0, 0, -api.AgentContextGitSyncRetentionDays), Valid: true}})
}
