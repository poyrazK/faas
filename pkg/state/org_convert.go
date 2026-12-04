package state

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	movesql "github.com/onebox-faas/faas/pkg/state/orgmoves/sqlc"
)

// OrgConvertRequest converts an organization whose only member is the actor
// into the actor's personal account (ADR-20261204061753): every project and
// standalone app moves into PersonalOrgID in one transaction.
type OrgConvertRequest struct {
	OrgID          string
	PersonalOrgID  string
	ActorAccountID string
	PersonalLimits api.Limits
	DatabaseFit    func(plan api.Plan, held int, moving []OrgResourceMoveDatabase) error
	DryRun         bool
}

// OrgConvertedKey is an organization API key the conversion revoked.
type OrgConvertedKey struct {
	ID        string
	AccountID string
	Label     string
}

// OrgConversion is what a conversion moved and revoked.
type OrgConversion struct {
	Moves       []OrgResourceMove
	RevokedKeys []OrgConvertedKey
	DryRun      bool
}

// ErrOrgConvertOtherMembers refuses converting an organization that has an
// active member besides the actor.
var ErrOrgConvertOtherMembers = errors.New("state: the organization has other members")

// OrgConvertMoveError is a refusal of one of the conversion's moves, naming
// the project or app it was moving.
type OrgConvertMoveError struct {
	Kind OrgResourceMoveKind
	Name string
	Err  error
}

func (e *OrgConvertMoveError) Error() string {
	return fmt.Sprintf("state: convert: move %s %s: %v", e.Kind, e.Name, e.Err)
}
func (e *OrgConvertMoveError) Unwrap() error { return e.Err }

// Blocker kinds a conversion refuses with, besides those of a single move.
const (
	OrgConvertBlockerNamespace = "namespace"
	OrgConvertBlockerDatabase  = "unbound_database"
	OrgConvertBlockerBucket    = "unbound_bucket"
)

// OrgConvertStore converts an organization to its only member's personal
// account.
type OrgConvertStore interface {
	ConvertOrgToPersonal(ctx context.Context, req OrgConvertRequest) (OrgConversion, error)
}

var (
	_ OrgConvertStore = (*PgStore)(nil)
	_ OrgConvertStore = (*MemStore)(nil)
)

func validateOrgConvert(req OrgConvertRequest) error {
	for _, id := range []string{req.OrgID, req.PersonalOrgID, req.ActorAccountID} {
		if _, err := uuid.Parse(id); err != nil {
			return ErrInvalidArgument
		}
	}
	if req.OrgID == req.PersonalOrgID {
		return ErrInvalidArgument
	}
	return nil
}

// convertSubject is one project or standalone app the conversion moves.
type convertSubject struct {
	kind OrgResourceMoveKind
	id   string
	name string
}

func (req OrgConvertRequest) move(s convertSubject) OrgResourceMoveRequest {
	return OrgResourceMoveRequest{
		Kind: s.kind, SubjectID: s.id, FromOrgID: req.OrgID, ToOrgID: req.PersonalOrgID,
		ActorAccountID: req.ActorAccountID, PersonalLimits: req.PersonalLimits, DatabaseFit: req.DatabaseFit,
	}
}

// ConvertOrgToPersonal runs every move of a conversion in one transaction,
// so each fit check counts what the earlier moves added and either all move
// or none do. A dry run rolls everything back.
func (s *PgStore) ConvertOrgToPersonal(ctx context.Context, req OrgConvertRequest) (OrgConversion, error) {
	if err := validateOrgConvert(req); err != nil {
		return OrgConversion{}, err
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return OrgConversion{}, fmt.Errorf("state: convert org: %w", err)
	}
	defer rollbackOrgAccess(ctx, tx)
	out, err := convertOrgToPersonalTx(ctx, tx, req)
	if err != nil || req.DryRun {
		return out, err
	}
	if err := tx.Commit(ctx); err != nil {
		return OrgConversion{}, fmt.Errorf("state: commit org conversion: %w", mapOrgResourceMoveErr(err))
	}
	return out, nil
}

func convertOrgToPersonalTx(ctx context.Context, tx pgx.Tx, req OrgConvertRequest) (OrgConversion, error) {
	q := movesql.New()
	org, actor := mustPgUUID(req.OrgID), mustPgUUID(req.ActorAccountID)
	// Revoke the pending invitations before taking any lock on the
	// organization row. An accept locks its invitation, then the organization
	// (LockOrgInvitationTarget); taking the invitations first keeps the same
	// order, so the two cannot deadlock. An accept already holding its
	// invitation commits first and its member is counted below; a later one
	// waits and then finds the invitation revoked.
	if err := q.ConvertRevokeInvitations(ctx, tx, org); err != nil {
		return OrgConversion{}, fmt.Errorf("state: convert: revoke invitations: %w", mapOrgResourceMoveErr(err))
	}
	if err := convertOtherMembersTx(ctx, tx, req); err != nil {
		return OrgConversion{}, err
	}
	foreign, err := q.ConvertForeignNamespaces(ctx, tx, movesql.ConvertForeignNamespacesParams{OrgID: org, AccountID: actor})
	if err != nil {
		return OrgConversion{}, fmt.Errorf("state: convert: read namespaces: %w", err)
	}
	if len(foreign) > 0 {
		blocked := &OrgResourceMoveBlockedError{}
		for _, f := range foreign {
			blocked.Blockers = append(blocked.Blockers, OrgResourceMoveBlocker{Kind: OrgConvertBlockerNamespace, Name: f.Kind + " " + f.Name})
		}
		return OrgConversion{}, blocked
	}
	subjects, err := convertSubjectsTx(ctx, tx, org)
	if err != nil {
		return OrgConversion{}, err
	}
	out := OrgConversion{DryRun: req.DryRun, Moves: []OrgResourceMove{}, RevokedKeys: []OrgConvertedKey{}}
	for _, subject := range subjects {
		move, err := moveOrgResourcesTx(ctx, tx, req.move(subject))
		if err != nil {
			return OrgConversion{}, &OrgConvertMoveError{Kind: subject.kind, Name: subject.name, Err: err}
		}
		move.SubjectName = subject.name
		if req.DryRun {
			move.DryRun, move.ID, move.CreatedAt = true, "", time.Time{}
		}
		out.Moves = append(out.Moves, move)
	}
	leftover, err := q.ConvertLeftoverData(ctx, tx, org)
	if err != nil {
		return OrgConversion{}, fmt.Errorf("state: convert: read leftover data: %w", err)
	}
	if len(leftover) > 0 {
		blocked := &OrgResourceMoveBlockedError{}
		for _, l := range leftover {
			kind := OrgConvertBlockerBucket
			if l.Kind == "database" {
				kind = OrgConvertBlockerDatabase
			}
			blocked.Blockers = append(blocked.Blockers, OrgResourceMoveBlocker{Kind: kind, Name: l.Name})
		}
		return OrgConversion{}, blocked
	}
	// Lock the organization against memberships added any other way (a
	// membership insert's foreign key takes KEY SHARE, which FOR UPDATE
	// blocks), then count again: a member who joined during the moves is
	// seen here.
	if _, err := q.ConvertLockOrg(ctx, tx, org); err != nil {
		return OrgConversion{}, fmt.Errorf("state: convert: lock org: %w", mapOrgResourceMoveErr(err))
	}
	if err := convertOtherMembersTx(ctx, tx, req); err != nil {
		return OrgConversion{}, err
	}
	keys, err := q.ConvertRevokeKeys(ctx, tx, org)
	if err != nil {
		return OrgConversion{}, fmt.Errorf("state: convert: revoke keys: %w", err)
	}
	for _, k := range keys {
		out.RevokedKeys = append(out.RevokedKeys, OrgConvertedKey{ID: pgUUIDString(k.ID), AccountID: pgUUIDString(k.AccountID), Label: k.Label})
	}
	return out, nil
}

func convertOtherMembersTx(ctx context.Context, tx pgx.Tx, req OrgConvertRequest) error {
	others, err := movesql.New().ConvertOtherMembers(ctx, tx, movesql.ConvertOtherMembersParams{
		OrgID: mustPgUUID(req.OrgID), AccountID: mustPgUUID(req.ActorAccountID),
	})
	if err != nil {
		return fmt.Errorf("state: convert: count members: %w", err)
	}
	if others > 0 {
		return ErrOrgConvertOtherMembers
	}
	return nil
}

// convertSubjectsTx lists the projects, then the standalone apps, to move.
func convertSubjectsTx(ctx context.Context, tx pgx.Tx, org pgtype.UUID) ([]convertSubject, error) {
	q := movesql.New()
	projects, err := q.ConvertProjects(ctx, tx, org)
	if err != nil {
		return nil, fmt.Errorf("state: convert: list projects: %w", err)
	}
	apps, err := q.ConvertStandaloneApps(ctx, tx, org)
	if err != nil {
		return nil, fmt.Errorf("state: convert: list apps: %w", err)
	}
	out := make([]convertSubject, 0, len(projects)+len(apps))
	for _, p := range projects {
		out = append(out, convertSubject{kind: OrgResourceMoveProject, id: pgUUIDString(p.ID), name: p.Slug})
	}
	for _, a := range apps {
		out = append(out, convertSubject{kind: OrgResourceMoveApp, id: pgUUIDString(a.ID), name: a.Slug})
	}
	return out, nil
}
