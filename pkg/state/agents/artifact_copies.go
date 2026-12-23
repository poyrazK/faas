package agents

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// ArtifactCopy is a read-only copy of one file, made for the other side of
// a handoff that crosses accounts (ADR-20261218143724 slice 3d). The copy
// lives in the reader's account prefix, so a sandbox there imports it like
// any other file; it counts against the sharer's artifact quota and ends
// with the share or the handoff, whichever is first.
type ArtifactCopy struct {
	ID, SourceID, HandoffID    string
	SourceAccount, DestAccount string
	api.AgentArtifactReceipt
	// Ready is set once the bytes are stored under the reader's prefix.
	Ready     bool
	ExpiresAt time.Time
}

// ArtifactCopyID is the copy's ID. It depends only on the handoff and the
// source file, so a retried share or completion names the same copy.
func ArtifactCopyID(handoffID, sourceID string) string {
	ns, err := uuid.Parse(handoffID)
	if err != nil {
		return ""
	}
	return uuid.NewSHA1(ns, []byte(sourceID)).String()
}

// ErrArtifactCopyRemoving is a copy whose expired predecessor is still being
// deleted.
var ErrArtifactCopyRemoving = errors.New("an earlier copy of this file expired and is being removed; share it again in a few minutes")

// CrossAccountHandoff reports whether id is a handoff to or from another
// account that account takes part in.
func (s *Store) CrossAccountHandoff(ctx context.Context, id, accountID string) (bool, error) {
	if _, err := uuid.Parse(id); err != nil {
		return false, nil //nolint:nilerr // an ID of another shape is no handoff
	}
	return s.q.IsCrossAccountHandoff(ctx, s.pool, sqlc.IsCrossAccountHandoffParams{ID: eventID(id), AccountID: eventID(accountID)})
}

// PrepareArtifactCopy records a copy of a file the calling thread owns for
// the other participant of an accepted cross-account handoff. The caller
// then stores the bytes and calls FinishArtifactCopy; no lock is held
// during that I/O. An existing copy is returned as it is.
func (s *Store) PrepareArtifactCopy(ctx context.Context, in ArtifactRequest) (ArtifactCopy, error) {
	o := in.Owner
	var out ArtifactCopy
	err := s.locked(ctx, o.AccountID, func(tx pgx.Tx) error {
		if _, err := s.q.AgentLockRoute(ctx, tx, sqlc.AgentLockRouteParams{EndpointID: eventID(o.EndpointID), AccountID: eventID(o.AccountID),
			ThreadID: o.ThreadID, IssuedAt: eventTime(in.IssuedAt)}); err != nil {
			return err
		}
		files, err := s.readArtifacts(ctx, tx, ArtifactRequest{Owner: o, Operation: "get", ID: in.ID})
		if err != nil {
			return err
		}
		f := files[0]
		if !f.Owned {
			return ErrNotFound
		}
		row, err := s.q.AgentCrossHandoffForCopy(ctx, tx, sqlc.AgentCrossHandoffForCopyParams{ID: eventID(in.HandoffID), AccountID: eventID(o.AccountID)})
		if err != nil {
			return err
		}
		if err := s.liveCrossRoute(ctx, tx, row); err != nil {
			return err
		}
		h := handoffRow(row)
		peer, peerApp := h.Sender, row.SenderAppID
		switch {
		case h.Sender.matches(o):
			peer, peerApp = h.Recipient, row.RecipientAppID
		case h.Recipient.matches(o):
		default:
			return ErrNotFound
		}
		pr, err := s.q.AgentLockRoute(ctx, tx, sqlc.AgentLockRouteParams{EndpointID: eventID(peer.EndpointID), AccountID: eventID(peer.AccountID),
			ThreadID: peer.ThreadID, IssuedAt: eventTime(peer.IssuedAt)})
		if err != nil {
			return err
		}
		if pr.AppID != peerApp {
			return ErrNotFound
		}
		out = ArtifactCopy{ID: ArtifactCopyID(h.ID, f.ID), SourceID: f.ID, HandoffID: h.ID, SourceAccount: o.AccountID,
			DestAccount: peer.AccountID, AgentArtifactReceipt: f.AgentArtifactReceipt}
		cur, err := s.q.AgentArtifactCopy(ctx, tx, eventID(out.ID))
		if errors.Is(err, pgx.ErrNoRows) {
			if err = s.insertArtifactCopy(ctx, tx, in, h, f, peer, pr, out.ID); err != nil {
				return err
			}
			cur, err = s.q.AgentArtifactCopy(ctx, tx, eventID(out.ID))
			if errors.Is(err, pgx.ErrNoRows) {
				if removing, e := s.q.AgentArtifactCopyRemoving(ctx, tx, eventID(out.ID)); e != nil || removing {
					return errors.Join(e, ErrArtifactCopyRemoving)
				}
			}
		}
		if err != nil {
			return err
		}
		if cur.CopyOf != eventID(f.ID) || cur.CopyHandoffID != row.ID || cur.CopiedByAccount != eventID(o.AccountID) {
			return ErrNotFound
		}
		out.Ready, out.ExpiresAt = cur.CopiedAt.Valid, cur.ExpiresAt.Time.UTC()
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return ArtifactCopy{}, ErrNotFound
	}
	return out, err
}

func (s *Store) insertArtifactCopy(ctx context.Context, tx pgx.Tx, in ArtifactRequest, h Handoff, f Artifact, peer HandoffParty,
	pr sqlc.AgentLockRoute, id string) error {
	count, err := s.q.CountAgentArtifacts(ctx, tx, eventID(in.Owner.AccountID))
	if err != nil {
		return err
	}
	if count >= api.AgentArtifactsPerAccount {
		return &LimitError{Limit: "AgentArtifactsPerAccount", Max: api.AgentArtifactsPerAccount, Observed: int(count) + 1}
	}
	clock, err := s.q.AgentLockTime(ctx, tx)
	if err != nil {
		return err
	}
	exp := clock.Time.Add(time.Duration(in.TTLSeconds) * time.Second)
	if exp.After(h.ExpiresAt) {
		exp = h.ExpiresAt
	}
	if exp.After(f.ExpiresAt) {
		exp = f.ExpiresAt
	}
	if !exp.After(clock.Time) {
		return ErrNotFound
	}
	return s.q.InsertAgentArtifactCopy(ctx, tx, sqlc.InsertAgentArtifactCopyParams{ID: eventID(id), AccountID: pr.AccountID, OrgID: pr.OrgID,
		AppID: pr.AppID, EndpointID: pr.EndpointID, ThreadID: peer.ThreadID, IssuerOrg: peer.IssuerOrg, IssuerAccount: peer.IssuerAccount,
		IssuerRevision: peer.IssuerRevision, Name: f.Name, ExpiresAt: eventTime(exp), CopyOf: eventID(f.ID),
		CopyHandoffID: eventID(h.ID), CopiedByAccount: eventID(in.Owner.AccountID)})
}

// liveCrossRoute checks that the listing and allowance a cross-account
// handoff was made under still stand. Pausing consumption does not stop
// work already accepted.
func (s *Store) liveCrossRoute(ctx context.Context, tx pgx.Tx, r sqlc.AgentHandoff) error {
	c, err := s.q.AgentCrossAccountRoute(ctx, tx, sqlc.AgentCrossAccountRouteParams{SenderEndpoint: r.SenderEndpoint,
		AccountID: r.AccountID, Agent: r.RecipientApp, AllowPaused: true})
	if err != nil {
		return err
	}
	if c.SenderID != r.SenderAppID || c.RecipientID != r.RecipientAppID || c.RecipientEndpoint != r.RecipientEndpoint ||
		c.OrgID != r.OrgID || c.ListingID != r.ListingID || c.AllowanceID != r.AllowanceID || c.RecipientAccount != r.RecipientAccountID {
		return ErrNotFound
	}
	return nil
}

// FinishArtifactCopy marks a stored copy readable. Finishing it twice is
// a no-op.
func (s *Store) FinishArtifactCopy(ctx context.Context, c ArtifactCopy) error {
	receipt, err := json.Marshal(c.AgentArtifactReceipt)
	if err != nil {
		return err
	}
	n, err := s.q.FinishAgentArtifactCopy(ctx, s.pool, sqlc.FinishAgentArtifactCopyParams{ID: eventID(c.ID), Receipt: receipt})
	if err != nil || n == 1 {
		return err
	}
	cur, err := s.q.AgentArtifactCopy(ctx, s.pool, eventID(c.ID))
	if errors.Is(err, pgx.ErrNoRows) || err == nil && !cur.CopiedAt.Valid {
		return ErrNotFound
	}
	return err
}

// checkHandoffCopies is shareHandoffFiles for a handoff to another
// account: each required file must already be copied to the sender.
func (s *Store) checkHandoffCopies(ctx context.Context, tx pgx.Tx, h Handoff, a HandoffAction) error {
	rows, err := s.q.AgentHandoffCopies(ctx, tx, sqlc.AgentHandoffCopiesParams{HandoffID: eventID(h.ID), AccountID: eventID(a.Actor.AccountID)})
	if err != nil {
		return err
	}
	copied := map[string]string{}
	for _, r := range rows {
		copied[r.SourceID] = r.CopyID
	}
	var errs []string
	for name, id := range a.Files {
		if copied[id] != ArtifactCopyID(h.ID, id) {
			errs = append(errs, "files: \""+name+"\" names no artifact this thread owns, or it could not be copied to the caller")
		}
	}
	if len(errs) > 0 {
		slices.Sort(errs)
		return &HandoffContractError{Errors: errs, ExpiresAt: h.ExpiresAt}
	}
	return nil
}
