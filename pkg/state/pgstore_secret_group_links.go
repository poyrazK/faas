// adr: 20261130214124
package state

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var _ SecretGroupLinkStore = (*PgStore)(nil)

type secretGroupTargetArgs struct {
	ProjectID, AppID       pgtype.UUID
	EnvironmentSlug, Scope pgtype.Text
}

func secretGroupTargetArgsOf(t SecretGroupLinkTarget) secretGroupTargetArgs {
	return secretGroupTargetArgs{
		ProjectID: pgUUIDOrNull(t.ProjectID), AppID: pgUUIDOrNull(t.AppID),
		EnvironmentSlug: pgText(t.EnvironmentSlug), Scope: pgText(t.Scope),
	}
}

// LinkSecretGroup serializes with every other link and value write in the
// namespace (the owner lock, then the group row), so two groups never come to
// give one target the same key.
func (s *PgStore) LinkSecretGroup(ctx context.Context, name string, link SecretGroupLink, max int) (SecretGroupLink, bool, error) {
	link.Target = link.Target.canonical()
	if link.AccountID == "" || !link.Target.valid() || max < 1 {
		return SecretGroupLink{}, false, ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return SecretGroupLink{}, false, fmt.Errorf("state: begin secret group link: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q, account := sqlc.New(), mustPgUUID(link.AccountID)
	if err := q.LockSecretGroupOwner(ctx, tx, account); err != nil {
		return SecretGroupLink{}, false, mapErr(err)
	}
	groupID, err := q.LockSecretGroup(ctx, tx, sqlc.LockSecretGroupParams{AccountID: account, Name: name})
	if err != nil {
		return SecretGroupLink{}, false, mapErr(err)
	}
	args := secretGroupTargetArgsOf(link.Target)
	if link.Target.Kind == SecretGroupTargetEnvironment {
		_, err = q.SecretGroupEnvironmentTarget(ctx, tx, sqlc.SecretGroupEnvironmentTargetParams{
			ProjectID: args.ProjectID, AccountID: account, EnvironmentSlug: link.Target.EnvironmentSlug,
		})
	} else {
		_, err = q.SecretGroupAppTarget(ctx, tx, sqlc.SecretGroupAppTargetParams{AppID: args.AppID, AccountID: account})
	}
	if err != nil {
		return SecretGroupLink{}, false, mapErr(err)
	}
	if existing, ok, err := s.findSecretGroupLink(ctx, tx, groupID, link.AccountID, link.Target); err != nil || ok {
		return existing, false, err
	}
	count, err := q.CountSecretGroupLinks(ctx, tx, groupID)
	if err != nil {
		return SecretGroupLink{}, false, mapErr(err)
	}
	if count >= int64(max) {
		return SecretGroupLink{}, false, ErrSecretGroupLinkLimit
	}
	conflicts, err := q.SecretGroupLinkConflict(ctx, tx, sqlc.SecretGroupLinkConflictParams{
		TargetKind: link.Target.Kind, ProjectID: args.ProjectID, EnvironmentSlug: args.EnvironmentSlug,
		AppID: args.AppID, Scope: args.Scope, GroupID: groupID,
	})
	if err != nil {
		return SecretGroupLink{}, false, mapErr(err)
	}
	if len(conflicts) > 0 {
		return SecretGroupLink{}, false, &SecretGroupKeyConflict{Key: conflicts[0].Key, OtherGroup: conflicts[0].OtherGroup}
	}
	if _, err := q.InsertSecretGroupLink(ctx, tx, sqlc.InsertSecretGroupLinkParams{
		GroupID: groupID, AccountID: account, TargetKind: link.Target.Kind, ProjectID: args.ProjectID,
		EnvironmentSlug: args.EnvironmentSlug, AppID: args.AppID, Scope: args.Scope, CreatedBy: pgUUIDOrNull(link.CreatedBy),
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return SecretGroupLink{}, false, ErrConflict
		}
		return SecretGroupLink{}, false, mapErr(err)
	}
	created, _, err := s.findSecretGroupLink(ctx, tx, groupID, link.AccountID, link.Target)
	if err != nil {
		return SecretGroupLink{}, false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return SecretGroupLink{}, false, fmt.Errorf("state: commit secret group link: %w", err)
	}
	return created, true, nil
}

func (s *PgStore) findSecretGroupLink(ctx context.Context, db sqlc.DBTX, groupID pgtype.UUID, accountID string, target SecretGroupLinkTarget) (SecretGroupLink, bool, error) {
	links, err := s.secretGroupLinks(ctx, db, groupID, accountID)
	if err != nil {
		return SecretGroupLink{}, false, err
	}
	for _, link := range links {
		if link.Target.same(target) {
			return link, true, nil
		}
	}
	return SecretGroupLink{}, false, nil
}

func (s *PgStore) UnlinkSecretGroup(ctx context.Context, accountID, name string, target SecretGroupLinkTarget) error {
	target = target.canonical()
	if !target.valid() {
		return ErrNotFound
	}
	q, account := sqlc.New(), mustPgUUID(accountID)
	group, err := q.GetSecretGroup(ctx, s.pool, sqlc.GetSecretGroupParams{AccountID: account, Name: name})
	if err != nil {
		return mapErr(err)
	}
	args := secretGroupTargetArgsOf(target)
	deleted, err := q.DeleteSecretGroupLink(ctx, s.pool, sqlc.DeleteSecretGroupLinkParams{
		GroupID: group.ID, AccountID: account, TargetKind: target.Kind, ProjectID: args.ProjectID,
		EnvironmentSlug: args.EnvironmentSlug, AppID: args.AppID, Scope: args.Scope,
	})
	if err != nil {
		return mapErr(err)
	}
	if deleted == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PgStore) ListSecretGroupLinks(ctx context.Context, accountID, name string) ([]SecretGroupLink, error) {
	group, err := sqlc.New().GetSecretGroup(ctx, s.pool, sqlc.GetSecretGroupParams{AccountID: mustPgUUID(accountID), Name: name})
	if err != nil {
		return nil, mapErr(err)
	}
	return s.secretGroupLinks(ctx, s.pool, group.ID, accountID)
}

func (s *PgStore) secretGroupLinks(ctx context.Context, db sqlc.DBTX, groupID pgtype.UUID, accountID string) ([]SecretGroupLink, error) {
	rows, err := sqlc.New().ListSecretGroupLinks(ctx, db, sqlc.ListSecretGroupLinksParams{GroupID: groupID, AccountID: mustPgUUID(accountID)})
	if err != nil {
		return nil, mapErr(err)
	}
	links := make([]SecretGroupLink, 0, len(rows))
	for _, row := range rows {
		links = append(links, SecretGroupLink{
			ID: pgUUIDString(row.ID), GroupID: pgUUIDString(groupID), AccountID: accountID,
			Target: SecretGroupLinkTarget{
				Kind: row.TargetKind, ProjectID: pgUUIDString(row.ProjectID), EnvironmentSlug: row.EnvironmentSlug.String,
				AppID: pgUUIDString(row.AppID), Scope: row.Scope.String,
			},
			ProjectSlug: row.ProjectSlug, AppSlug: row.AppSlug, CreatedBy: pgUUIDString(row.CreatedBy),
			CreatedAt: timestamptzToTime(row.CreatedAt),
		})
	}
	return links, nil
}

func (s *PgStore) LinkedSecretGroupValues(ctx context.Context, accountID string, environment, app SecretGroupLinkTarget) ([]LinkedSecretGroupValue, error) {
	env, own := secretGroupTargetArgsOf(environment), secretGroupTargetArgsOf(app.canonical())
	rows, err := sqlc.New().LinkedSecretGroupValues(ctx, s.pool, sqlc.LinkedSecretGroupValuesParams{
		AccountID: mustPgUUID(accountID), ProjectID: env.ProjectID, EnvironmentSlug: env.EnvironmentSlug,
		AppID: own.AppID, Scope: own.Scope,
	})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]LinkedSecretGroupValue, 0, len(rows))
	for _, row := range rows {
		out = append(out, LinkedSecretGroupValue{Layer: row.Layer, Group: row.GroupName, Key: row.Key,
			SecretVersion: row.SecretVersion, ValueHash: row.ValueHash})
	}
	return out, nil
}

func (s *PgStore) SecretGroupReach(ctx context.Context, accountID, name string) ([]SecretGroupReach, error) {
	q, account := sqlc.New(), mustPgUUID(accountID)
	if _, err := q.GetSecretGroup(ctx, s.pool, sqlc.GetSecretGroupParams{AccountID: account, Name: name}); err != nil {
		return nil, mapErr(err)
	}
	rows, err := q.SecretGroupReach(ctx, s.pool, sqlc.SecretGroupReachParams{AccountID: account, Name: name})
	if err != nil {
		return nil, mapErr(err)
	}
	out := make([]SecretGroupReach, 0, len(rows))
	for _, row := range rows {
		out = append(out, SecretGroupReach{AppID: pgUUIDString(row.AppID), AppSlug: row.AppSlug, Scope: row.Scope,
			Booted: int(row.Booted), Stale: int(row.Stale), OverriddenKeys: row.OverriddenKeys})
	}
	return out, nil
}
