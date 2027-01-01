package agentcontexts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agentcontext"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agentcontexts/sqlc"
)

// Agent contexts (ADR-20261027090019 §1–2). apid writes declarations and
// inserts build requests; agentd claims a request, pins every source and
// writes the version. A context has at most one open build at a time.

var (
	// ErrContextsLimit means the plan's context count is used up (or the
	// plan has none).
	ErrContextsLimit = errors.New("agentcontexts: context limit reached")
	// ErrContextExists means the account already has a context by that name.
	ErrContextExists = errors.New("agentcontexts: context exists")
	// ErrBuildLost means the build's resolve lease went to another replica.
	ErrBuildLost = errors.New("agentcontexts: build lease lost")
)

// CreateContext stores a normalized declaration and requests its first build.
func (s *Store) CreateContext(ctx context.Context, accountID string, plan api.Plan, req api.CreateAgentContextRequest) (api.AgentContext, error) {
	if err := agentcontext.CheckCustomerContextName(req.Name); err != nil {
		return api.AgentContext{}, err
	}
	limits, _ := api.LimitsFor(plan)
	var out api.AgentContext
	err := s.write(ctx, accountID, func(tx pgx.Tx, acct pgtype.UUID) error {
		n, err := s.q.CountContexts(ctx, tx, acct)
		if err != nil {
			return err
		}
		if int(n) >= limits.AgentContextsMax {
			return ErrContextsLimit
		}
		sources, perms, err := marshalSpec(req.Sources, req.Permissions)
		if err != nil {
			return err
		}
		row, err := s.q.InsertContext(ctx, tx, sqlc.InsertContextParams{AccountID: acct, Name: req.Name, Description: req.Description,
			Sources: sources, Permissions: perms, Refresh: req.Refresh})
		if isUnique(err) {
			return ErrContextExists
		}
		if err != nil {
			return err
		}
		if _, err := s.requestBuild(ctx, tx, row, api.AgentContextBuildCreate); err != nil {
			return err
		}
		out, err = s.contextView(ctx, tx, row)
		return err
	})
	return out, err
}

// PatchContext changes a declaration; a change of sources requests a build.
// sourcesMax is the plan's source limit, checked by the caller's normalize.
func (s *Store) PatchContext(ctx context.Context, accountID, name string, patch api.PatchAgentContextRequest, sourcesMax int) (api.AgentContext, error) {
	var out api.AgentContext
	err := s.write(ctx, accountID, func(tx pgx.Tx, acct pgtype.UUID) error {
		row, err := s.q.GetContext(ctx, tx, sqlc.GetContextParams{AccountID: acct, Name: name})
		if err != nil {
			return notFound(err)
		}
		cur, err := declaration(row)
		if err != nil {
			return err
		}
		next := cur
		if patch.Description != nil {
			next.Description = *patch.Description
		}
		if patch.Sources != nil {
			next.Sources = *patch.Sources
		}
		if patch.Permissions != nil {
			next.Permissions = *patch.Permissions
		}
		if patch.Refresh != nil {
			next.Refresh = *patch.Refresh
		}
		if next, err = agentcontext.NormalizeContext(next, sourcesMax); err != nil {
			return err
		}
		sources, perms, err := marshalSpec(next.Sources, next.Permissions)
		if err != nil {
			return err
		}
		row, err = s.q.UpdateContext(ctx, tx, sqlc.UpdateContextParams{ID: row.ID, Description: next.Description,
			Sources: sources, Permissions: perms, Refresh: next.Refresh})
		if err != nil {
			return notFound(err)
		}
		if !reflect.DeepEqual(cur.Sources, next.Sources) {
			if _, err := s.requestBuild(ctx, tx, row, api.AgentContextBuildUpdate); err != nil {
				return err
			}
		}
		out, err = s.contextView(ctx, tx, row)
		return err
	})
	return out, err
}

// DeleteContext deletes a context and fails its open build.
func (s *Store) DeleteContext(ctx context.Context, accountID, name string) error {
	return s.write(ctx, accountID, func(tx pgx.Tx, acct pgtype.UUID) error {
		row, err := s.q.GetContext(ctx, tx, sqlc.GetContextParams{AccountID: acct, Name: name})
		if err != nil {
			return notFound(err)
		}
		if err := s.q.CancelOpenBuilds(ctx, tx, row.ID); err != nil {
			return err
		}
		_, err = s.q.DeleteContext(ctx, tx, row.ID)
		return err
	})
}

// Context returns one context with its newest version and build.
func (s *Store) Context(ctx context.Context, accountID, name string) (api.AgentContext, error) {
	row, err := s.contextRow(ctx, accountID, name)
	if err != nil {
		return api.AgentContext{}, err
	}
	return s.contextView(ctx, s.pool, row)
}

// Contexts lists the account's contexts.
func (s *Store) Contexts(ctx context.Context, accountID string) ([]api.AgentContext, error) {
	acct, err := id(accountID)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListContexts(ctx, s.pool, acct)
	if err != nil {
		return nil, err
	}
	out := make([]api.AgentContext, 0, len(rows))
	for _, row := range rows {
		v, err := s.contextView(ctx, s.pool, row)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// RequestBuild asks agentd to resolve the context again. While a build is
// open it returns that build instead of queueing another.
func (s *Store) RequestBuild(ctx context.Context, accountID, name string) (api.AgentContextBuild, error) {
	var out api.AgentContextBuild
	err := s.write(ctx, accountID, func(tx pgx.Tx, acct pgtype.UUID) error {
		row, err := s.q.GetContext(ctx, tx, sqlc.GetContextParams{AccountID: acct, Name: name})
		if err != nil {
			return notFound(err)
		}
		b, err := s.requestBuild(ctx, tx, row, api.AgentContextBuildManual)
		if err != nil {
			return err
		}
		out, err = s.buildView(ctx, tx, b)
		return err
	})
	return out, err
}

// Builds lists a context's newest build requests.
func (s *Store) Builds(ctx context.Context, accountID, name string, limit int) ([]api.AgentContextBuild, error) {
	row, err := s.contextRow(ctx, accountID, name)
	if err != nil {
		return nil, err
	}
	if limit <= 0 || limit > api.AgentContextBuildsListMax {
		limit = api.AgentContextBuildsListMax
	}
	rows, err := s.q.ListBuilds(ctx, s.pool, sqlc.ListBuildsParams{ContextID: row.ID, Lim: int32(limit)})
	if err != nil {
		return nil, err
	}
	out := make([]api.AgentContextBuild, 0, len(rows))
	for _, b := range rows {
		v, err := s.buildView(ctx, s.pool, b)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, nil
}

// ContextVersions lists a context's versions, newest first.
func (s *Store) ContextVersions(ctx context.Context, accountID, name string) ([]api.AgentContextDriveVersion, error) {
	row, err := s.contextRow(ctx, accountID, name)
	if err != nil {
		return nil, err
	}
	rows, err := s.q.ListContextVersions(ctx, s.pool, row.ID)
	if err != nil {
		return nil, err
	}
	out := make([]api.AgentContextDriveVersion, 0, len(rows))
	for _, v := range rows {
		view, err := driveVersionView(v)
		if err != nil {
			return nil, err
		}
		out = append(out, view)
	}
	return out, nil
}

// SweepBuilds fails builds no replica resolved in time and deletes finished
// builds past retention.
func (s *Store) SweepBuilds(ctx context.Context, now time.Time) error {
	expire := pgtype.Timestamptz{Time: now.Add(-api.AgentContextBuildExpireMinutes * time.Minute), Valid: true}
	if _, err := s.q.ExpireBuilds(ctx, s.pool, expire); err != nil {
		return fmt.Errorf("expire context builds: %w", err)
	}
	keep := pgtype.Timestamptz{Time: now.AddDate(0, 0, -api.AgentContextBuildRetentionDays), Valid: true}
	if _, err := s.q.SweepBuilds(ctx, s.pool, keep); err != nil {
		return fmt.Errorf("sweep context builds: %w", err)
	}
	return nil
}

// BuildClaim is a build agentd holds the resolve lease of.
type BuildClaim struct {
	BuildID   string
	ContextID string
	AccountID string
	Plan      api.Plan
	Name      string
	Sources   []api.AgentContextSource
}

// ClaimBuild leases the oldest open build to owner.
func (s *Store) ClaimBuild(ctx context.Context, owner string) (BuildClaim, bool, error) {
	b, err := s.q.ClaimBuild(ctx, s.pool, sqlc.ClaimBuildParams{Owner: owner, LeaseSeconds: api.AgentContextResolveLeaseSeconds})
	if errors.Is(err, pgx.ErrNoRows) {
		return BuildClaim{}, false, nil
	}
	if err != nil {
		return BuildClaim{}, false, fmt.Errorf("claim context build: %w", err)
	}
	row, err := s.q.GetContextByID(ctx, s.pool, b.ContextID)
	if err != nil {
		return BuildClaim{}, false, fmt.Errorf("claimed context: %w", notFound(err))
	}
	decl, err := declaration(row)
	if err != nil {
		return BuildClaim{}, false, err
	}
	plan, err := s.q.AccountPlan(ctx, s.pool, b.AccountID)
	if err != nil {
		return BuildClaim{}, false, fmt.Errorf("claimed context account: %w", err)
	}
	return BuildClaim{BuildID: idString(b.ID), ContextID: idString(b.ContextID), AccountID: idString(b.AccountID),
		Plan: api.Plan(plan), Name: row.Name, Sources: decl.Sources}, true, nil
}

// Installation is the account's named GitHub installation, or its most
// recent one when named is 0. found is false when it has none.
func (s *Store) Installation(ctx context.Context, accountID string, named int64) (int64, bool, error) {
	acct, err := id(accountID)
	if err != nil {
		return 0, false, err
	}
	inst, err := s.q.ContextInstallation(ctx, s.pool, sqlc.ContextInstallationParams{AccountID: acct,
		InstallationID: pgtype.Int8{Int64: named, Valid: named != 0}})
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	return inst, err == nil, err
}

// PackageVersion pins a package reference: version 0 means live. found is
// false when the package or version does not exist (or has no live version).
func (s *Store) PackageVersion(ctx context.Context, accountID, name string, version int) (int, bool, error) {
	acct, err := id(accountID)
	if err != nil {
		return 0, false, err
	}
	if version == 0 {
		live, err := s.q.PackageLiveVersion(ctx, s.pool, sqlc.PackageLiveVersionParams{AccountID: acct, Name: name})
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !live.Valid) {
			return 0, false, nil
		}
		return int(live.Int32), err == nil, err
	}
	ok, err := s.q.PackageHasVersion(ctx, s.pool, sqlc.PackageHasVersionParams{AccountID: acct, Name: name, Version: int32(version)})
	return version, ok && err == nil, err
}

// ResolveBuild records a resolved build: it reuses the context's version
// with the same digest (building a failed or retired one again), or stores a new one
// as building. It returns the
// version and whether it was reused.
func (s *Store) ResolveBuild(ctx context.Context, claim BuildClaim, owner string, revisions []api.AgentContextRevision, baseImage string) (api.AgentContextDriveVersion, bool, error) {
	digest := agentcontext.VersionDigest(revisions, baseImage)
	body, err := json.Marshal(revisions)
	if err != nil {
		return api.AgentContextDriveVersion{}, false, err
	}
	ctxID, err := id(claim.ContextID)
	if err != nil {
		return api.AgentContextDriveVersion{}, false, err
	}
	buildID, err := id(claim.BuildID)
	if err != nil {
		return api.AgentContextDriveVersion{}, false, err
	}
	var row sqlc.AgentContextVersion
	var reused bool
	err = s.write(ctx, claim.AccountID, func(tx pgx.Tx, acct pgtype.UUID) error {
		row, err = s.q.ContextVersionByDigest(ctx, tx, sqlc.ContextVersionByDigestParams{ContextID: ctxID, Digest: digest})
		reused = err == nil
		if err == nil && (row.Status == api.AgentContextVersionFailed || row.Status == api.AgentContextVersionRetired) {
			// Asking again for a version that failed, or that retention
			// retired, builds it again.
			if row, err = s.q.RebuildContextVersion(ctx, tx, row.ID); err != nil {
				return fmt.Errorf("rebuild context version: %w", err)
			}
			reused = false
		}
		if errors.Is(err, pgx.ErrNoRows) {
			next, err := s.q.NextContextVersion(ctx, tx, ctxID)
			if err != nil {
				return err
			}
			row, err = s.q.InsertContextVersion(ctx, tx, sqlc.InsertContextVersionParams{ContextID: ctxID, AccountID: acct,
				Version: next, Digest: digest, BaseImage: baseImage, Revisions: body})
			if err != nil {
				return fmt.Errorf("insert context version: %w", err)
			}
		} else if err != nil {
			return err
		}
		n, err := s.q.ResolveBuild(ctx, tx, sqlc.ResolveBuildParams{ID: buildID, Owner: owner, VersionID: row.ID, Reused: reused})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrBuildLost
		}
		return s.q.SupersedePushVersions(ctx, tx, sqlc.SupersedePushVersionsParams{ContextID: ctxID, Version: row.Version, BuildID: buildID})
	})
	if err != nil {
		return api.AgentContextDriveVersion{}, false, err
	}
	v, err := driveVersionView(row)
	return v, reused, err
}

// RequestPushBuilds asks for a build of every context that reads the pushed
// branch and refreshes on push, in the accounts allowed admits, and returns
// how many. agentd reads the branch's head, so deliveries may arrive late or
// out of order.
func (s *Store) RequestPushBuilds(ctx context.Context, c GitChange, allowed func(accountID string, plan api.Plan) bool) (int64, error) {
	rows, err := s.q.PushBuildAccounts(ctx, s.pool, sqlc.PushBuildAccountsParams{InstallationID: c.InstallationID,
		Repository: c.Repository, Branch: c.Branch})
	if err != nil {
		return 0, fmt.Errorf("list accounts of context builds: %w", err)
	}
	var accounts []pgtype.UUID
	for _, r := range rows {
		if allowed(idString(r.ID), api.Plan(r.Plan)) {
			accounts = append(accounts, r.ID)
		}
	}
	if len(accounts) == 0 {
		return 0, nil
	}
	n, err := s.q.RequestPushBuilds(ctx, s.pool, sqlc.RequestPushBuildsParams{InstallationID: c.InstallationID,
		Repository: c.Repository, Branch: c.Branch, Accounts: accounts})
	if err != nil {
		return 0, fmt.Errorf("request context builds: %w", err)
	}
	return n, nil
}

// FailBuild records a build that can never resolve as it stands.
func (s *Store) FailBuild(ctx context.Context, claim BuildClaim, owner, code, message string) error {
	buildID, err := id(claim.BuildID)
	if err != nil {
		return err
	}
	if len(message) > 1024 {
		message = message[:1024]
	}
	n, err := s.q.FailBuild(ctx, s.pool, sqlc.FailBuildParams{ID: buildID, Owner: owner, ErrorCode: code, Error: message})
	if err != nil {
		return fmt.Errorf("fail context build: %w", err)
	}
	if n == 0 {
		return ErrBuildLost
	}
	return nil
}

func (s *Store) requestBuild(ctx context.Context, db sqlc.DBTX, row sqlc.AgentContext, reason string) (sqlc.AgentContextBuild, error) {
	b, err := s.q.InsertBuild(ctx, db, sqlc.InsertBuildParams{ContextID: row.ID, AccountID: row.AccountID, Reason: reason})
	if errors.Is(err, pgx.ErrNoRows) {
		return s.q.OpenBuild(ctx, db, row.ID)
	}
	return b, err
}

func (s *Store) contextRow(ctx context.Context, accountID, name string) (sqlc.AgentContext, error) {
	acct, err := id(accountID)
	if err != nil {
		return sqlc.AgentContext{}, err
	}
	row, err := s.q.GetContext(ctx, s.pool, sqlc.GetContextParams{AccountID: acct, Name: name})
	return row, notFound(err)
}

func (s *Store) contextView(ctx context.Context, db sqlc.DBTX, row sqlc.AgentContext) (api.AgentContext, error) {
	decl, err := declaration(row)
	if err != nil {
		return api.AgentContext{}, err
	}
	out := api.AgentContext{Name: row.Name, Description: row.Description, Sources: decl.Sources, Permissions: decl.Permissions,
		Refresh: row.Refresh, CreatedAt: row.CreatedAt.Time, UpdatedAt: row.UpdatedAt.Time}
	if v, err := s.q.LatestContextVersion(ctx, db, row.ID); err == nil {
		view, err := driveVersionView(v)
		if err != nil {
			return api.AgentContext{}, err
		}
		out.Latest = &view
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return api.AgentContext{}, err
	}
	if b, err := s.q.LatestBuild(ctx, db, row.ID); err == nil {
		view, err := s.buildView(ctx, db, b)
		if err != nil {
			return api.AgentContext{}, err
		}
		out.LastBuild = &view
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return api.AgentContext{}, err
	}
	return out, nil
}

func (s *Store) buildView(ctx context.Context, db sqlc.DBTX, b sqlc.AgentContextBuild) (api.AgentContextBuild, error) {
	out := api.AgentContextBuild{ID: idString(b.ID), Reason: b.Reason, State: b.State, Reused: b.Reused,
		ErrorCode: b.ErrorCode, Error: b.Error, RequestedAt: b.RequestedAt.Time}
	if b.FinishedAt.Valid {
		t := b.FinishedAt.Time
		out.FinishedAt = &t
	}
	if b.VersionID.Valid {
		v, err := s.q.ContextVersionByID(ctx, db, b.VersionID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return out, err
		}
		if err == nil {
			n := int(v.Version)
			out.Version = &n
		}
	}
	return out, nil
}

func driveVersionView(v sqlc.AgentContextVersion) (api.AgentContextDriveVersion, error) {
	out := api.AgentContextDriveVersion{Version: int(v.Version), Digest: v.Digest, Status: v.Status, BaseImage: v.BaseImage,
		SourceBytes: v.SrcBytes, DepsBytes: v.DepsBytes, PackagesBytes: v.PkgBytes, ErrorCode: v.ErrorCode, CreatedAt: v.CreatedAt.Time}
	if err := json.Unmarshal(v.Revisions, &out.Revisions); err != nil {
		return out, fmt.Errorf("context version revisions: %w", err)
	}
	if v.ReadyAt.Valid {
		t := v.ReadyAt.Time
		out.ReadyAt = &t
	}
	return out, nil
}

func declaration(row sqlc.AgentContext) (api.CreateAgentContextRequest, error) {
	out := api.CreateAgentContextRequest{Name: row.Name, Description: row.Description, Refresh: row.Refresh}
	if err := json.Unmarshal(row.Sources, &out.Sources); err != nil {
		return out, fmt.Errorf("context sources: %w", err)
	}
	if err := json.Unmarshal(row.Permissions, &out.Permissions); err != nil {
		return out, fmt.Errorf("context permissions: %w", err)
	}
	return out, nil
}

func marshalSpec(sources []api.AgentContextSource, perms api.AgentContextPermissions) ([]byte, []byte, error) {
	s, err := json.Marshal(sources)
	if err != nil {
		return nil, nil, err
	}
	p, err := json.Marshal(perms)
	return s, p, err
}

func isUnique(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}
