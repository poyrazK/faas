package agents

// ADR-20261218143724 slice 3a: listings, allowances and held offers for
// handoffs to agents in other accounts. Pricing is slice 3c.
import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

const (
	ApprovalFirst  = "first"
	ApprovalAlways = "always"
	ApprovalNever  = "never"

	// HoldCaller waits for the calling organization's approval.
	HoldCaller = "caller"
	// HoldReceiver waits for the receiving account to accept by hand.
	HoldReceiver = "receiver"
)

var (
	// ErrListingExists is a second live listing for an app.
	ErrListingExists = errors.New("the app already has a live listing; revoke it first")
	// ErrAllowanceExists is a second live allowance for one agent.
	ErrAllowanceExists = errors.New("this organization already allows the agent; revoke it first")
	// ErrListingSkill is a handoff to a skill the listing does not offer.
	ErrListingSkill = errors.New("the listing does not offer this skill to other accounts")
	// ErrCrossAccountFiles refuses required files across accounts until
	// files can be shared across accounts.
	ErrCrossAccountFiles = errors.New("handoffs to another account cannot require files yet; ask for a result only")
	// ErrShareTopics refuses share_topics outside a mission handoff to
	// another account, or from an outside member.
	ErrShareTopics = errors.New("share_topics only works on a mission thread's handoff to another account; members of the mission's own organization already see every topic")
	// ErrTopicAccess refuses an outside member a topic not shared with it.
	ErrTopicAccess = errors.New("this thread can use only the mission topics its handoff shared with it")
)

type Listing struct {
	ID            string    `json:"id"`
	App           string    `json:"app"`
	Skills        []string  `json:"skills"`
	Public        bool      `json:"public"`
	Accounts      []string  `json:"accounts"`
	MaxConcurrent int       `json:"max_concurrent"`
	ManualAccept  bool      `json:"manual_accept"`
	CreatedAt     time.Time `json:"created_at"`
	RevokedAt     time.Time `json:"revoked_at,omitzero"`
}

type ListingIn struct {
	AccountID, App, CreatedBy string
	Skills                    []string
	Public                    bool
	Accounts                  []string
	MaxConcurrent             int
	ManualAccept              bool
}

type Allowance struct {
	ID              string    `json:"id"`
	App             string    `json:"app"`
	ListingID       string    `json:"listing_id"`
	Approval        string    `json:"approval"`
	FirstApprovedAt time.Time `json:"first_approved_at,omitzero"`
	CreatedAt       time.Time `json:"created_at"`
	RevokedAt       time.Time `json:"revoked_at,omitzero"`
}

func uuids(ids []string) ([]pgtype.UUID, bool) {
	out := make([]pgtype.UUID, 0, len(ids))
	for _, id := range ids {
		u := eventID(id)
		if !u.Valid {
			return nil, false
		}
		out = append(out, u)
	}
	return out, true
}

func uuidStrings(ids []pgtype.UUID) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, id.String())
	}
	return out
}

func listingRow(r sqlc.AgentListing, app string) Listing {
	return Listing{ID: r.ID.String(), App: app, Skills: nonNil(r.Skills), Public: r.Public, Accounts: uuidStrings(r.Accounts),
		MaxConcurrent: int(r.MaxConcurrent), ManualAccept: r.ManualAccept, CreatedAt: r.CreatedAt.Time.UTC(), RevokedAt: r.RevokedAt.Time.UTC()}
}

func uniqueViolation(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505"
}

// CreateListing lists one of the account's apps for other accounts.
func (s *Store) CreateListing(ctx context.Context, in ListingIn) (Listing, error) {
	accounts, ok := uuids(in.Accounts)
	if !ok {
		return Listing{}, ErrNotFound
	}
	r, err := s.q.InsertAgentListing(ctx, s.pool, sqlc.InsertAgentListingParams{Skills: nonNil(in.Skills), Public: in.Public, Accounts: accounts,
		MaxConcurrent: int32(in.MaxConcurrent), ManualAccept: in.ManualAccept, CreatedBy: eventID(in.CreatedBy), AccountID: eventID(in.AccountID), App: in.App})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return Listing{}, ErrNotFound
	case uniqueViolation(err):
		return Listing{}, ErrListingExists
	case err != nil:
		return Listing{}, err
	}
	return listingRow(r, in.App), nil
}

// Listings returns the account's listings, newest first.
func (s *Store) Listings(ctx context.Context, accountID string) ([]Listing, error) {
	rows, err := s.q.ListAgentListings(ctx, s.pool, eventID(accountID))
	if err != nil {
		return nil, err
	}
	out := make([]Listing, 0, len(rows))
	for _, r := range rows {
		out = append(out, listingRow(sqlc.AgentListing{ID: r.ID, AccountID: r.AccountID, AppID: r.AppID, Skills: r.Skills, Public: r.Public,
			Accounts: r.Accounts, MaxConcurrent: r.MaxConcurrent, ManualAccept: r.ManualAccept, CreatedAt: r.CreatedAt, RevokedAt: r.RevokedAt}, r.App))
	}
	return out, nil
}

// RevokeListing ends a listing. Open handoffs it admitted are cancelled on
// their next transition or read.
func (s *Store) RevokeListing(ctx context.Context, accountID, id string, now time.Time) (Listing, error) {
	r, err := s.q.RevokeAgentListing(ctx, s.pool, sqlc.RevokeAgentListingParams{At: eventTime(now), ID: eventID(id), AccountID: eventID(accountID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return Listing{}, ErrNotFound
	}
	return listingRow(r, ""), err
}

func allowanceRow(r sqlc.AgentAllowance, app string) Allowance {
	return Allowance{ID: r.ID.String(), App: app, ListingID: r.ListingID.String(), Approval: r.Approval,
		FirstApprovedAt: r.FirstApprovedAt.Time.UTC(), CreatedAt: r.CreatedAt.Time.UTC(), RevokedAt: r.RevokedAt.Time.UTC()}
}

// CreateAllowance lets an organization's agents hand work to a listed
// agent of another account. The listing must be visible to the account.
func (s *Store) CreateAllowance(ctx context.Context, accountID, orgID, agent, approval, createdBy string) (Allowance, error) {
	l, err := s.q.VisibleAgentListing(ctx, s.pool, sqlc.VisibleAgentListingParams{Agent: agent, AccountID: eventID(accountID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return Allowance{}, ErrNotFound
	}
	if err != nil {
		return Allowance{}, err
	}
	r, err := s.q.InsertAgentAllowance(ctx, s.pool, sqlc.InsertAgentAllowanceParams{AccountID: eventID(accountID), OrgID: eventID(orgID),
		ListingID: l.ID, Approval: approval, CreatedBy: eventID(createdBy)})
	if uniqueViolation(err) {
		return Allowance{}, ErrAllowanceExists
	}
	if err != nil {
		return Allowance{}, err
	}
	return allowanceRow(r, agent), nil
}

// Allowances returns an organization's allowances, newest first.
func (s *Store) Allowances(ctx context.Context, orgID string) ([]Allowance, error) {
	rows, err := s.q.ListAgentAllowances(ctx, s.pool, eventID(orgID))
	if err != nil {
		return nil, err
	}
	out := make([]Allowance, 0, len(rows))
	for _, r := range rows {
		out = append(out, allowanceRow(sqlc.AgentAllowance{ID: r.ID, AccountID: r.AccountID, OrgID: r.OrgID, ListingID: r.ListingID,
			Approval: r.Approval, FirstApprovedAt: r.FirstApprovedAt, CreatedAt: r.CreatedAt, RevokedAt: r.RevokedAt}, r.App))
	}
	return out, nil
}

// RevokeAllowance ends an allowance; open handoffs it admitted are
// cancelled on their next transition or read.
func (s *Store) RevokeAllowance(ctx context.Context, orgID, id string, now time.Time) (Allowance, error) {
	r, err := s.q.RevokeAgentAllowance(ctx, s.pool, sqlc.RevokeAgentAllowanceParams{At: eventTime(now), ID: eventID(id), OrgID: eventID(orgID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return Allowance{}, ErrNotFound
	}
	return allowanceRow(r, ""), err
}

// HoldScope names whose people decide a hold: the calling organization
// (HoldCaller) or the receiving account (HoldReceiver).
type HoldScope struct {
	Hold, OrgID, RecipientAccount string
}

// HeldHandoffs lists offers waiting for the scope's decision. A receiving
// account sees an offer only after the calling organization approved it.
func (s *Store) HeldHandoffs(ctx context.Context, sc HoldScope, now time.Time) ([]Handoff, error) {
	rows, err := s.q.AgentHandoffHolds(ctx, s.pool, sqlc.AgentHandoffHoldsParams{Hold: sc.Hold, AsOf: eventTime(now),
		OrgID: eventID(sc.OrgID), RecipientAccount: eventID(sc.RecipientAccount)})
	if err != nil {
		return nil, err
	}
	out := make([]Handoff, 0, len(rows))
	for _, r := range rows {
		h, err := s.openHandoff(ctx, r, handoffRow(r))
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, nil
}

// ReleaseHold approves a held offer. Approving the first offer under an
// allowance in "first" mode lets later offers through without approval.
func (s *Store) ReleaseHold(ctx context.Context, sc HoldScope, id string, now time.Time) (Handoff, error) {
	var out Handoff
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		r, err := s.q.ReleaseAgentHandoffHold(ctx, tx, sqlc.ReleaseAgentHandoffHoldParams{Hold: sc.Hold, AsOf: eventTime(now), ID: eventID(id),
			OrgID: eventID(sc.OrgID), RecipientAccount: eventID(sc.RecipientAccount)})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if sc.Hold == HoldCaller {
			if err := s.q.ApproveAgentAllowanceFirst(ctx, tx, sqlc.ApproveAgentAllowanceFirstParams{ID: r.AllowanceID, At: eventTime(now)}); err != nil {
				return err
			}
		}
		out, err = s.openHandoff(ctx, r, handoffRow(r))
		return err
	})
	return out, err
}

// RefuseHold ends a held offer: the calling organization cancels it, the
// receiving account declines it with a platform reason.
func (s *Store) RefuseHold(ctx context.Context, sc HoldScope, id string, now time.Time) (Handoff, error) {
	var r sqlc.AgentHandoff
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		cur, err := s.q.LockAgentHandoff(ctx, tx, eventID(id))
		if err != nil {
			return err
		}
		final, body := HandoffCancelled, []byte(nil)
		if sc.Hold == HoldReceiver {
			final = HandoffDeclined
			// Sealed for the sender, who reads the result.
			if body, err = s.payloads.Seal("handoff-result", []byte(`{"reason":"The receiving account declined this offer."}`), 1280,
				cur.AccountID.String(), cur.ID.String()); err != nil {
				return err
			}
		}
		r, err = s.q.RefuseAgentHandoffHold(ctx, tx, sqlc.RefuseAgentHandoffHoldParams{FinalState: final, ResultBody: body, AsOf: eventTime(now),
			ID: cur.ID, Hold: sc.Hold, OrgID: eventID(sc.OrgID), RecipientAccount: eventID(sc.RecipientAccount)})
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Handoff{}, ErrNotFound
	}
	if err != nil {
		return Handoff{}, err
	}
	return s.openHandoff(ctx, r, handoffRow(r))
}
