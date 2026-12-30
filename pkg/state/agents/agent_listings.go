package agents

// ADR-20261218143724 slice 3a: listings, allowances and held offers for
// handoffs to agents in other accounts. Slice 3c adds paid skills.
import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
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
	// ErrSoldSkill is an A2A task for a skill sold on the marketplace.
	ErrSoldSkill = errors.New("this skill is sold on the Gregale marketplace and takes handoffs only from Gregale agents")
	// ErrSkillRequired is a handoff to an agent with paid skills that
	// names no skill (slice 3c).
	ErrSkillRequired = errors.New("this agent charges for some skills; name the skill so the price is known")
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
	// OAuthIssuer is an external OAuth issuer whose tokens may call the
	// agent over A2A (slice 5a-2); OAuthAudience is the aud they must
	// carry (empty: the agent's A2A URL).
	OAuthIssuer   string `json:"oauth_issuer,omitempty"`
	OAuthAudience string `json:"oauth_audience,omitempty"`
	// MissionBudgetCents is the budget of each inbound A2A mission, one
	// per caller context (slice 5d).
	MissionBudgetCents int64 `json:"mission_budget_cents"`
}

type ListingIn struct {
	AccountID, App, CreatedBy string
	Skills                    []string
	Public                    bool
	Accounts                  []string
	MaxConcurrent             int
	ManualAccept              bool
	// OAuthJWKSURL is the issuer's key set, discovered by the caller.
	OAuthIssuer, OAuthAudience, OAuthJWKSURL string
	MissionBudgetCents                       int64
}

type Allowance struct {
	ID              string    `json:"id"`
	App             string    `json:"app"`
	ListingID       string    `json:"listing_id"`
	Approval        string    `json:"approval"`
	FirstApprovedAt time.Time `json:"first_approved_at,omitzero"`
	CreatedAt       time.Time `json:"created_at"`
	RevokedAt       time.Time `json:"revoked_at,omitzero"`
	// MonthlyLimitCents caps paid skills per UTC month (0: free skills
	// only); SpentCents is charged plus reserved this month (slice 3c).
	MonthlyLimitCents int64 `json:"monthly_limit_cents"`
	SpentCents        int64 `json:"spent_cents"`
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
		MaxConcurrent: int(r.MaxConcurrent), ManualAccept: r.ManualAccept, CreatedAt: r.CreatedAt.Time.UTC(), RevokedAt: r.RevokedAt.Time.UTC(),
		OAuthIssuer: r.OauthIssuer, OAuthAudience: r.OauthAudience, MissionBudgetCents: r.MissionBudgetCents}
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
	if in.MissionBudgetCents == 0 {
		in.MissionBudgetCents = api.AgentA2AMissionDefaultBudgetCents
	}
	r, err := s.q.InsertAgentListing(ctx, s.pool, sqlc.InsertAgentListingParams{Skills: nonNil(in.Skills), Public: in.Public, Accounts: accounts,
		MaxConcurrent: int32(in.MaxConcurrent), ManualAccept: in.ManualAccept, CreatedBy: eventID(in.CreatedBy), AccountID: eventID(in.AccountID), App: in.App,
		OauthIssuer: in.OAuthIssuer, OauthAudience: in.OAuthAudience, OauthJwksUrl: in.OAuthJWKSURL, MissionBudgetCents: in.MissionBudgetCents})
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
			Accounts: r.Accounts, MaxConcurrent: r.MaxConcurrent, ManualAccept: r.ManualAccept, CreatedAt: r.CreatedAt, RevokedAt: r.RevokedAt,
			MissionBudgetCents: r.MissionBudgetCents, OauthIssuer: r.OauthIssuer, OauthAudience: r.OauthAudience}, r.App))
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
		MonthlyLimitCents: r.MonthlyLimitCents, FirstApprovedAt: r.FirstApprovedAt.Time.UTC(), CreatedAt: r.CreatedAt.Time.UTC(), RevokedAt: r.RevokedAt.Time.UTC()}
}

// CreateAllowance lets an organization's agents hand work to a listed
// agent of another account. The listing must be visible to the account.
func (s *Store) CreateAllowance(ctx context.Context, accountID, orgID, agent, approval, createdBy string, monthlyLimitCents int64) (Allowance, error) {
	l, err := s.q.VisibleAgentListing(ctx, s.pool, sqlc.VisibleAgentListingParams{Agent: agent, AccountID: eventID(accountID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return Allowance{}, ErrNotFound
	}
	if err != nil {
		return Allowance{}, err
	}
	var r sqlc.AgentAllowance
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var e error
		r, e = s.q.InsertAgentAllowance(ctx, tx, sqlc.InsertAgentAllowanceParams{AccountID: eventID(accountID), OrgID: eventID(orgID),
			ListingID: l.ID, Approval: approval, CreatedBy: eventID(createdBy), MonthlyLimitCents: monthlyLimitCents})
		if e != nil {
			return e
		}
		// The organization shows up as an API consumer of the listed app
		// from the start, so the seller sees who may run paid skills.
		_, e = s.q.EnsureAgentCallerConsumer(ctx, tx, sqlc.EnsureAgentCallerConsumerParams{AppID: l.AppID, OrgID: eventID(orgID)})
		return e
	})
	if uniqueViolation(err) {
		return Allowance{}, ErrAllowanceExists
	}
	if err != nil {
		return Allowance{}, err
	}
	return allowanceRow(r, agent), nil
}

// Allowances returns an organization's allowances, newest first.
func (s *Store) Allowances(ctx context.Context, orgID string, now time.Time) ([]Allowance, error) {
	rows, err := s.q.ListAgentAllowances(ctx, s.pool, eventID(orgID))
	if err != nil {
		return nil, err
	}
	out := make([]Allowance, 0, len(rows))
	for _, r := range rows {
		out = append(out, allowanceRow(sqlc.AgentAllowance{ID: r.ID, AccountID: r.AccountID, OrgID: r.OrgID, ListingID: r.ListingID,
			Approval: r.Approval, FirstApprovedAt: r.FirstApprovedAt, CreatedAt: r.CreatedAt, RevokedAt: r.RevokedAt,
			MonthlyLimitCents: r.MonthlyLimitCents}, r.App))
		if r.MonthlyLimitCents > 0 && !r.RevokedAt.Valid {
			if out[len(out)-1].SpentCents, err = s.allowanceSpent(ctx, r.ID, now); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

func (s *Store) allowanceSpent(ctx context.Context, id pgtype.UUID, now time.Time) (int64, error) {
	return s.q.AgentAllowanceSpendCents(ctx, s.pool, sqlc.AgentAllowanceSpendCentsParams{AllowanceID: id,
		AsOf: eventTime(now), MonthStart: eventTime(monthStart(now))})
}

// monthStart is the start of now's UTC month, when allowance limits reset.
func monthStart(now time.Time) time.Time {
	u := now.UTC()
	return time.Date(u.Year(), u.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// AllowanceUpdate changes a live allowance; nil fields stay as they are.
type AllowanceUpdate struct {
	MonthlyLimitCents *int64
	Approval          *string
}

// UpdateAllowance changes a live allowance's monthly limit or approval.
// Lowering the limit below what is spent or reserved stops new paid
// handoffs; open ones run on.
func (s *Store) UpdateAllowance(ctx context.Context, orgID, id string, u AllowanceUpdate, now time.Time) (Allowance, error) {
	p := sqlc.UpdateAgentAllowanceParams{ID: eventID(id), OrgID: eventID(orgID)}
	if u.MonthlyLimitCents != nil {
		p.MonthlyLimitCents = pgtype.Int8{Int64: *u.MonthlyLimitCents, Valid: true}
	}
	if u.Approval != nil {
		p.Approval = pgtype.Text{String: *u.Approval, Valid: true}
	}
	r, err := s.q.UpdateAgentAllowance(ctx, s.pool, p)
	if errors.Is(err, pgx.ErrNoRows) {
		return Allowance{}, ErrNotFound
	}
	if err != nil {
		return Allowance{}, err
	}
	a := allowanceRow(r, "")
	a.SpentCents, err = s.allowanceSpent(ctx, r.ID, now)
	return a, err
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
		if sc.Hold == HoldCaller && r.A2aRemoteID.Valid {
			if err := s.q.ApproveAgentA2ARemoteFirst(ctx, tx, sqlc.ApproveAgentA2ARemoteFirstParams{ID: r.A2aRemoteID, At: eventTime(now)}); err != nil {
				return err
			}
		} else if sc.Hold == HoldCaller {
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

// AllowanceLimitError refuses a paid handoff that would take the
// allowance past its monthly limit. Open paid handoffs count as spent
// until they end.
type AllowanceLimitError struct {
	LimitCents, SpentCents, PriceCents int64
	Skill                              string
}

func (e *AllowanceLimitError) Error() string {
	if e.LimitCents == 0 {
		return fmt.Sprintf("skill %q costs %d cents and this organization's allowance only covers free skills; an owner or admin can set a monthly limit with `gregale agent allowance update --monthly-limit`", e.Skill, e.PriceCents)
	}
	return fmt.Sprintf("skill %q costs %d cents; %d of the allowance's %d cents monthly limit is spent or reserved; an owner or admin can raise it with `gregale agent allowance update --monthly-limit`", e.Skill, e.PriceCents, e.SpentCents, e.LimitCents)
}
