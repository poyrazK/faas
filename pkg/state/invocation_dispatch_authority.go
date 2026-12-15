// adr:1354 — dispatch membership comes from the durable ledger read.
package state

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// Private store capability: caller-controlled Invocation fields never certify
// canary membership or its absence. Read this with the existing environment owner.
type invocationDispatchAuthority struct {
	EnvironmentID, AppID, AccountID  string
	QueueBindingID, QueueName, Scope string
	QueueCanary                      bool
	RestoredWindow                   pgtype.UUID
	ReplayGeneration                 int64
	HandlerFixture                   bool
	// EdgeJWTIssuer and EdgeJWTSubject are the stored caller identity
	// (ADR-091 amendment 2026-11-04, round 11). Dispatch takes them only
	// from here, never from the transport that names the invocation.
	EdgeJWTIssuer, EdgeJWTSubject string
}
type invocationDispatchAuthorityReader interface {
	invocationDispatchAuthority(context.Context, string) (invocationDispatchAuthority, error)
}

func (s *PgStore) invocationDispatchAuthority(ctx context.Context, id string) (invocationDispatchAuthority, error) {
	return readInvocationDispatchAuthority(ctx, s.pool, id)
}

// ADR-570: the invocation version snapshot reads the ledger row in its own
// committed view, so the snapshot path keeps these checks.
func (s invocationVersionPolicyReader) invocationDispatchAuthority(ctx context.Context, id string) (invocationDispatchAuthority, error) {
	return readInvocationDispatchAuthority(ctx, s.tx, id)
}

func readInvocationDispatchAuthority(ctx context.Context, db sqlc.DBTX, id string) (invocationDispatchAuthority, error) {
	if !canonicalStateUUID(id) {
		return invocationDispatchAuthority{}, ErrInvalidArgument
	}
	row, err := sqlc.New().ReadInvocationDispatchAuthority(ctx, db, mustPgUUID(id))
	if err != nil {
		return invocationDispatchAuthority{}, mapErr(err)
	}
	return invocationDispatchAuthority{
		EnvironmentID: row.EnvironmentID, AppID: pgUUIDString(row.AppID), AccountID: pgUUIDString(row.AccountID),
		QueueCanary: row.QueueCanary, QueueBindingID: row.QueueBindingID, QueueName: row.QueueName, Scope: row.DeploymentScope,
		RestoredWindow: row.RestoredWindowID, ReplayGeneration: row.ReplayGeneration,
		HandlerFixture: row.HandlerFixture,
		EdgeJWTIssuer:  row.EdgeJwtIssuer, EdgeJWTSubject: row.EdgeJwtSubject,
	}, nil
}

func (s invocationVersionPolicyReader) releaseEventHandlerFixtureVersion(ctx context.Context, inv Invocation) (InvocationVersion, error) {
	q := sqlc.New()
	app, invocation := mustPgUUID(inv.AppID), mustPgUUID(inv.ID)
	row, err := q.ReadReleaseEventHandlerFixtureTarget(ctx, s.tx, sqlc.ReadReleaseEventHandlerFixtureTargetParams{AppID: app, InvocationID: invocation})
	if errors.Is(err, pgx.ErrNoRows) {
		hop, hopErr := q.ReadReleaseEventHandlerHopTarget(ctx, s.tx, sqlc.ReadReleaseEventHandlerHopTargetParams{AppID: app, InvocationID: invocation})
		if hopErr == nil {
			return InvocationVersion{DeploymentID: pgUUIDString(hop.ID), Scope: normalizedDeploymentScope(hop.Scope)}, nil
		}
		err = hopErr
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return InvocationVersion{}, fmt.Errorf("%w: the contained event handler check is unavailable or ended", ErrConflict)
	}
	if err != nil {
		return InvocationVersion{}, err
	}
	return InvocationVersion{DeploymentID: pgUUIDString(row.ID), Scope: normalizedDeploymentScope(row.Scope)}, nil
}

// Dispatch uses the same committed snapshot to resolve the restored window
// and validate the woken instance. This runs in schedd and gateway-internal.
func (s invocationVersionPolicyReader) releaseEventExecutionReplayVersion(ctx context.Context, app string, window pgtype.UUID) (InvocationVersion, error) {
	row, err := sqlc.New().ReleaseEventExecutionRecoveryServing(ctx, s.tx, sqlc.ReleaseEventExecutionRecoveryServingParams{
		AppID: mustPgUUID(app), WindowID: window,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return InvocationVersion{}, fmt.Errorf("%w: restored release stopped serving before event recovery dispatch", ErrConflict)
	}
	if err != nil {
		return InvocationVersion{}, err
	}
	return InvocationVersion{DeploymentID: pgUUIDString(row.ID), Scope: normalizedDeploymentScope(row.Scope)}, nil
}

func (m *MemStore) invocationDispatchAuthority(_ context.Context, id string) (invocationDispatchAuthority, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.invocationDispatchAuthorityLocked(id)
}

// The snapshot already holds the store lock.
func (s memInvocationVersionReader) invocationDispatchAuthority(_ context.Context, id string) (invocationDispatchAuthority, error) {
	return s.store.invocationDispatchAuthorityLocked(id)
}

func (m *MemStore) invocationDispatchAuthorityLocked(id string) (invocationDispatchAuthority, error) {
	inv, ok := m.invocations[id]
	if !ok {
		return invocationDispatchAuthority{}, ErrNotFound
	}
	_, canary := m.queueBindingCanaries[id]
	return invocationDispatchAuthority{EnvironmentID: inv.EnvironmentID, AppID: inv.AppID, AccountID: inv.AccountID, QueueCanary: canary, QueueBindingID: inv.QueueBindingID, QueueName: inv.QueueName, Scope: inv.DeploymentScope, EdgeJWTIssuer: inv.EdgeJWTIssuer, EdgeJWTSubject: inv.EdgeJWTSubject}, nil
}
