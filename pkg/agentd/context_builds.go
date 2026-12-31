package agentd

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts"
)

// Agent context versions (ADR-20261027090019 §2, rollout step 2). agentd
// claims a context's build request, pins each source (a branch to its head
// commit through githubd, a package reference to its exact version) and
// records the version whose digest those pins give. An existing version with
// the same digest is reused. The build job that publishes the version's
// images is rollout step 3; until then a new version stays building.

// ContextBuildStore is what the worker needs; *agentcontexts.Store
// implements it.
type ContextBuildStore interface {
	ClaimBuild(ctx context.Context, owner string) (agentcontexts.BuildClaim, bool, error)
	Installation(ctx context.Context, accountID string, named int64) (int64, bool, error)
	PackageVersion(ctx context.Context, accountID, name string, version int) (int, bool, error)
	ResolveBuild(ctx context.Context, claim agentcontexts.BuildClaim, owner string, revisions []api.AgentContextRevision, baseImage string) (api.AgentContextDriveVersion, bool, error)
	FailBuild(ctx context.Context, claim agentcontexts.BuildClaim, owner, code, message string) error
	SweepBuilds(ctx context.Context, now time.Time) error
}

// BranchResolver resolves a branch to its head commit;
// githubdgrpc.Client implements it.
type BranchResolver interface {
	GetBranchHead(ctx context.Context, accountID string, installationID int64, repoFullName, branch string) (sha string, found bool, err error)
}

// ContextBuilds resolves context build requests.
type ContextBuilds struct {
	Store  ContextBuildStore
	GitHub BranchResolver
	// Archives stores each pinned commit's archive for builderd's image
	// build (rollout step 3); nil skips it.
	Archives *ContextArchives
	// Images sweeps the images no version uses from Archives' store; nil
	// skips it.
	Images ContextImageSweeper
	// BaseImage is the digest-pinned agent base image versions are built
	// against; it is part of every version's digest.
	BaseImage string
	Owner     string
	Log       *slog.Logger
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// resolveError is a build that can never resolve as declared.
type resolveError struct {
	code string
	msg  string
}

func (e *resolveError) Error() string { return e.code + ": " + e.msg }

// Error codes of a failed build.
const (
	codeInstallationMissing = "agent_context_installation_missing"
	codeRefNotFound         = "agent_context_ref_not_found"
	codePackageNotFound     = "agent_context_package_not_found"
	codeArchiveTooLarge     = "agent_context_archive_too_large"
)

// Run resolves builds until ctx ends, sweeping expired and old builds once a
// minute.
func (b *ContextBuilds) Run(ctx context.Context) {
	poll := time.NewTicker(api.AgentContextBuildPollSeconds * time.Second)
	defer poll.Stop()
	var swept, sweptImages time.Time
	for {
		for {
			worked, err := b.Once(ctx)
			if err != nil && ctx.Err() == nil {
				b.Log.Warn("agentd: context build", "err", err)
			}
			if !worked || ctx.Err() != nil {
				break
			}
		}
		if now := b.now(); now.Sub(swept) >= time.Minute {
			swept = now
			if err := b.Store.SweepBuilds(ctx, now); err != nil && ctx.Err() == nil {
				b.Log.Warn("agentd: sweep context builds", "err", err)
			}
		}
		if now := b.now(); now.Sub(sweptImages) >= contextImageSweepEvery {
			sweptImages = now
			if err := b.SweepImages(ctx); err != nil && ctx.Err() == nil {
				b.Log.Warn("agentd: sweep context images", "err", err)
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-poll.C:
		}
	}
}

// Once claims and resolves one build. It reports whether there was one.
func (b *ContextBuilds) Once(ctx context.Context) (bool, error) {
	claim, ok, err := b.Store.ClaimBuild(ctx, b.Owner)
	if err != nil || !ok {
		return false, err
	}
	rctx, cancel := context.WithTimeout(ctx, (api.AgentContextResolveLeaseSeconds-60)*time.Second)
	defer cancel()
	revisions, err := b.pin(rctx, claim)
	var re *resolveError
	switch {
	case errors.As(err, &re):
		if ferr := b.Store.FailBuild(ctx, claim, b.Owner, re.code, re.msg); ferr != nil {
			return true, fmt.Errorf("context %s: record failed build: %w", claim.ContextID, ferr)
		}
		b.Log.Info("agentd: context build failed", "context", claim.ContextID, "build", claim.BuildID, "code", re.code)
		return true, nil
	case err != nil:
		// Transient: the lease lapses and a replica claims it again.
		return true, fmt.Errorf("context %s: resolve: %w", claim.ContextID, err)
	}
	v, reused, err := b.Store.ResolveBuild(ctx, claim, b.Owner, revisions, b.BaseImage)
	if err != nil {
		return true, fmt.Errorf("context %s: record version: %w", claim.ContextID, err)
	}
	b.Log.Info("agentd: context resolved", "context", claim.ContextID, "build", claim.BuildID, "version", v.Version, "reused", reused)
	return true, nil
}

// pin turns each declared source into a revision, in declaration order.
func (b *ContextBuilds) pin(ctx context.Context, claim agentcontexts.BuildClaim) ([]api.AgentContextRevision, error) {
	out := make([]api.AgentContextRevision, 0, len(claim.Sources))
	for _, s := range claim.Sources {
		r := api.AgentContextRevision{Source: s.Name, Kind: s.Kind}
		switch s.Kind {
		case api.AgentContextSourceGit:
			inst, found, err := b.Store.Installation(ctx, claim.AccountID, s.InstallationID)
			if err != nil {
				return nil, err
			}
			if !found {
				return nil, &resolveError{codeInstallationMissing, fmt.Sprintf("source %s: the account has no such GitHub installation; install the Gregale GitHub App on %s's owner", s.Name, s.Repository)}
			}
			commit, err := b.commit(ctx, claim.AccountID, inst, s)
			if err != nil {
				return nil, err
			}
			if b.Archives != nil {
				if err := b.Archives.ensure(ctx, claim, inst, s, commit); err != nil {
					return nil, err
				}
			}
			r.Repository, r.Ref, r.Commit, r.Path, r.InstallationID = s.Repository, s.Ref, commit, s.Path, inst
		case api.AgentContextSourceDeps:
			r.Command, r.In, r.Lockfiles = s.Command, s.In, s.Lockfiles
		case api.AgentContextSourcePackage:
			ref, err := agentcontext.ParseRef(s.Package)
			if err != nil {
				return nil, &resolveError{codePackageNotFound, fmt.Sprintf("source %s: %v", s.Name, err)}
			}
			v, found, err := b.Store.PackageVersion(ctx, claim.AccountID, ref.Name, ref.Version)
			if err != nil {
				return nil, err
			}
			if !found {
				return nil, &resolveError{codePackageNotFound, fmt.Sprintf("source %s: no context package version %s", s.Name, ref)}
			}
			r.Package, r.PackageVersion = ref.Name, v
		default:
			return nil, &resolveError{"agent_context_source_unsupported", fmt.Sprintf("source %s: kind %s is not supported", s.Name, s.Kind)}
		}
		out = append(out, r)
	}
	return out, nil
}

// commit pins a git source. A full SHA is taken as declared: the build job
// fetches it, and a commit that does not exist fails there.
func (b *ContextBuilds) commit(ctx context.Context, accountID string, inst int64, s api.AgentContextSource) (string, error) {
	if agentcontext.IsCommit(s.Ref) {
		return s.Ref, nil
	}
	if b.GitHub == nil {
		return "", errors.New("githubd is not configured")
	}
	sha, found, err := b.GitHub.GetBranchHead(ctx, accountID, inst, s.Repository, s.Ref)
	if err != nil {
		// githubd's refusals are final, as for checkouts; the rest retry.
		var cerr *CheckoutError
		if errors.As(classifyFetch(err), &cerr) {
			return "", &resolveError{codeRefNotFound, fmt.Sprintf("source %s: %s@%s cannot be read: %v", s.Name, s.Repository, s.Ref, err)}
		}
		return "", err
	}
	if !found || !agentcontext.IsCommit(sha) {
		return "", &resolveError{codeRefNotFound, fmt.Sprintf("source %s: %s has no branch %s", s.Name, s.Repository, s.Ref)}
	}
	return sha, nil
}

func (b *ContextBuilds) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}
