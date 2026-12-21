package agentcontexts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts/sqlc"
)

// Image builds (ADR-20261027090019 §2, rollout step 3). agentd stores a
// version as building; builderd claims it under a renewable lease, builds or
// reuses its source and dependency images, and marks it ready or failed.
// agent_context_images remembers what builderd published, per account, so a
// later version with the same archive or lockfiles reuses it.

// Image kinds.
const (
	ImageSource   = "src"
	ImageDeps     = "deps"
	ImagePackages = "pkg"
)

// ImageClaim is a version builderd holds the build lease of.
type ImageClaim struct {
	VersionID string
	ContextID string
	AccountID string
	Plan      api.Plan
	Version   int
	BaseImage string
	Revisions []api.AgentContextRevision
}

// Image is a published image.
type Image struct {
	StorageKey string
	Bytes      int64
}

// ClaimImageBuild leases the oldest building version to owner.
func (s *Store) ClaimImageBuild(ctx context.Context, owner string) (ImageClaim, bool, error) {
	if _, err := s.q.FailExhaustedImageBuilds(ctx, s.pool, api.AgentContextImageBuildAttempts); err != nil {
		return ImageClaim{}, false, fmt.Errorf("fail exhausted context image builds: %w", err)
	}
	v, err := s.q.ClaimImageBuild(ctx, s.pool, sqlc.ClaimImageBuildParams{Owner: owner,
		LeaseSeconds: api.AgentContextImageLeaseSeconds, MaxAttempts: api.AgentContextImageBuildAttempts})
	if errors.Is(err, pgx.ErrNoRows) {
		return ImageClaim{}, false, nil
	}
	if err != nil {
		return ImageClaim{}, false, fmt.Errorf("claim context image build: %w", err)
	}
	plan, err := s.q.AccountPlan(ctx, s.pool, v.AccountID)
	if err != nil {
		return ImageClaim{}, false, fmt.Errorf("context image account: %w", err)
	}
	out := ImageClaim{VersionID: idString(v.ID), ContextID: idString(v.ContextID), AccountID: idString(v.AccountID),
		Plan: api.Plan(plan), Version: int(v.Version), BaseImage: v.BaseImage}
	if err := json.Unmarshal(v.Revisions, &out.Revisions); err != nil {
		return ImageClaim{}, false, fmt.Errorf("context image revisions: %w", err)
	}
	return out, true, nil
}

// ExtendImageBuild renews the lease; ErrBuildLost means another owner has it.
func (s *Store) ExtendImageBuild(ctx context.Context, claim ImageClaim, owner string) error {
	return s.imageRows(ctx, claim, "extend", func(v pgtype.UUID) (int64, error) {
		return s.q.ExtendImageBuild(ctx, s.pool, sqlc.ExtendImageBuildParams{ID: v, Owner: owner, LeaseSeconds: api.AgentContextImageLeaseSeconds})
	})
}

// FinishImageBuild marks the version ready with its images. deps and pkg
// may be zero when the context has no deps or package source.
func (s *Store) FinishImageBuild(ctx context.Context, claim ImageClaim, owner string, src, deps, pkg Image) error {
	return s.imageRows(ctx, claim, "finish", func(v pgtype.UUID) (int64, error) {
		return s.q.FinishImageBuild(ctx, s.pool, sqlc.FinishImageBuildParams{ID: v, Owner: owner, SrcImageKey: src.StorageKey,
			SrcBytes: src.Bytes, DepsImageKey: deps.StorageKey, DepsBytes: deps.Bytes,
			PkgImageKey: pkg.StorageKey, PkgBytes: pkg.Bytes})
	})
}

// FailImageBuild marks the version failed with code.
func (s *Store) FailImageBuild(ctx context.Context, claim ImageClaim, owner, code string) error {
	return s.imageRows(ctx, claim, "fail", func(v pgtype.UUID) (int64, error) {
		return s.q.FailImageBuild(ctx, s.pool, sqlc.FailImageBuildParams{ID: v, Owner: owner, ErrorCode: code})
	})
}

func (s *Store) imageRows(ctx context.Context, claim ImageClaim, op string, fn func(pgtype.UUID) (int64, error)) error {
	v, err := id(claim.VersionID)
	if err != nil {
		return err
	}
	n, err := fn(v)
	if err != nil {
		return fmt.Errorf("%s context image build: %w", op, err)
	}
	if n == 0 {
		return ErrBuildLost
	}
	return nil
}

// ContextImage returns a published image by kind and key.
func (s *Store) ContextImage(ctx context.Context, accountID, kind, key string) (Image, bool, error) {
	acct, err := id(accountID)
	if err != nil {
		return Image{}, false, err
	}
	row, err := s.q.ContextImage(ctx, s.pool, sqlc.ContextImageParams{AccountID: acct, Kind: kind, Key: key})
	if errors.Is(err, pgx.ErrNoRows) {
		return Image{}, false, nil
	}
	if err != nil {
		return Image{}, false, err
	}
	return Image{StorageKey: row.StorageKey, Bytes: row.Bytes}, true, nil
}

// RecordContextImage remembers a published image for reuse.
func (s *Store) RecordContextImage(ctx context.Context, accountID, kind, key string, img Image) error {
	acct, err := id(accountID)
	if err != nil {
		return err
	}
	return s.q.InsertContextImage(ctx, s.pool, sqlc.InsertContextImageParams{AccountID: acct, Kind: kind, Key: key,
		StorageKey: img.StorageKey, Bytes: img.Bytes})
}
