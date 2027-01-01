package agents

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/agents/sqlc"
)

// A seller's public page (ADR-20261227203000): strangers sign up on it by
// email and become platform tenants that get only free runs until they save a
// card or the seller approves them.

var (
	// ErrPublicPageNotFound means no seller has a page of that name.
	ErrPublicPageNotFound = errors.New("agents: no such public page")
	// ErrPublicPagePlan means the account has no such tenant plan.
	ErrPublicPagePlan = errors.New("agents: the account has no such tenant plan")
	// ErrPublicPageSlugTaken means another seller's page has the name.
	ErrPublicPageSlugTaken = errors.New("agents: another page has this name")
	// ErrSignupsClosed means the page takes no new customers.
	ErrSignupsClosed = errors.New("agents: the page takes no new customers")
	// ErrSignupsDayFull means the page took its new customers for today.
	ErrSignupsDayFull = errors.New("agents: the page took its new customers for today")
	// ErrSignupMailLimit means the address or the seller had its emails for a
	// day.
	ErrSignupMailLimit = errors.New("agents: too many sign-in emails in a day")
	// ErrSignupLink means the link does not exist, was used or expired.
	ErrSignupLink = errors.New("agents: the sign-in link is not valid")
	// ErrSignupMailbox means the address is new, but its mailbox already has a
	// customer under another tag.
	ErrSignupMailbox = errors.New("agents: the mailbox has a customer under another address")
)

// What a customer who signed up by itself may spend.
const (
	StandingTrial    = "trial"
	StandingCard     = "card"
	StandingApproved = "approved"
	// StandingHeld: the seller allows free runs only, card or not.
	StandingHeld = "held"
)

// PublicPage is how strangers reach a seller's agents.
type PublicPage struct {
	AccountID, Slug string
	// SignupPlanID is the tenant plan new customers start on, whose agents the
	// page lists. Empty: the page takes no new customers and lists nothing.
	SignupPlanID  string
	SignupsPerDay int
	// AuthApp is the Gregale Auth app that may also say who somebody is.
	AuthApp string
	// ShowRatings: the page shows what charged customers think of each agent.
	ShowRatings bool
	UpdatedAt   time.Time
}

// PublicPage reads an account's page; ErrPublicPageNotFound when it never had one.
func (s *Store) PublicPage(ctx context.Context, accountID string) (PublicPage, error) {
	return s.publicPage(ctx, s.pool, sqlc.GetAgentPublicPageParams{AccountID: optText(accountID)})
}

// PublicPageBySlug reads the page of that name.
func (s *Store) PublicPageBySlug(ctx context.Context, slug string) (PublicPage, error) {
	return s.publicPage(ctx, s.pool, sqlc.GetAgentPublicPageParams{Slug: optText(slug)})
}

func (s *Store) publicPage(ctx context.Context, db sqlc.DBTX, by sqlc.GetAgentPublicPageParams) (PublicPage, error) {
	row, err := s.q.GetAgentPublicPage(ctx, db, by)
	if errors.Is(err, pgx.ErrNoRows) {
		return PublicPage{}, ErrPublicPageNotFound
	}
	if err != nil {
		return PublicPage{}, fmt.Errorf("read the public page: %w", err)
	}
	return PublicPage{AccountID: row.AccountID, Slug: row.Slug, SignupPlanID: row.SignupPlanID, SignupsPerDay: int(row.SignupsPerDay),
		AuthApp: row.AuthApp, ShowRatings: row.ShowRatings, UpdatedAt: row.UpdatedAt.Time}, nil
}

// PutPublicPage opens the account's page to strangers.
func (s *Store) PutPublicPage(ctx context.Context, page PublicPage) error {
	n, err := s.q.PutAgentPublicPage(ctx, s.pool, sqlc.PutAgentPublicPageParams{Slug: page.Slug, SignupsPerDay: int32(page.SignupsPerDay),
		SignupPlanID: page.SignupPlanID, AccountID: page.AccountID, AuthApp: optText(page.AuthApp), ShowRatings: page.ShowRatings})
	var pg *pgconn.PgError
	if errors.As(err, &pg) && pg.ConstraintName == "agent_public_pages_slug_key" {
		return ErrPublicPageSlugTaken
	}
	if err != nil {
		return fmt.Errorf("save the public page: %w", err)
	}
	if n == 0 {
		return ErrPublicPagePlan
	}
	return nil
}

// ClosePublicPage stops new sign-ups. Customers who signed up still sign in.
func (s *Store) ClosePublicPage(ctx context.Context, accountID string) error {
	if err := s.q.CloseAgentPublicPage(ctx, s.pool, accountID); err != nil {
		return fmt.Errorf("close the public page: %w", err)
	}
	return nil
}

// SignupLink is a link to mint. Subject is the address without its case, which
// signs in as one customer. Mailbox is the subject without its +tag, which may
// have one customer: a tag is not proof of the same owner everywhere, so it
// only stops a second round of free runs.
type SignupLink struct {
	Secret, Email, Subject, Mailbox string
	TTL                             time.Duration
	// Vouched: the seller's Auth app verified the address, so the link goes to
	// the browser that asked, and no email limit applies.
	Vouched bool
}

// CreateSignupLink stores a link for an address that wants to sign up or in.
// The caller tells the person nothing about why it failed.
func (s *Store) CreateSignupLink(ctx context.Context, accountID string, link SignupLink) (expiresAt time.Time, err error) {
	subject, mailbox := pageSecretHash(link.Subject), pageSecretHash(link.Mailbox)
	err = s.lockedSignups(ctx, accountID, func(tx pgx.Tx) error {
		if err := s.q.DeleteOldAgentSignupLinks(ctx, tx); err != nil {
			return fmt.Errorf("delete old sign-up links: %w", err)
		}
		tenantID, err := s.signupTenant(ctx, tx, accountID, subject)
		if err != nil {
			return err
		}
		if tenantID == "" {
			if err := s.checkSignupsOpen(ctx, tx, accountID); err != nil {
				return err
			}
		}
		if !link.Vouched {
			if err := s.checkSignupMails(ctx, tx, accountID, subject, mailbox, tenantID == ""); err != nil {
				return err
			}
		}
		at, err := s.q.InsertAgentSignupLink(ctx, tx, sqlc.InsertAgentSignupLinkParams{AccountID: accountID, Email: link.Email, SubjectSha256: subject, MailboxSha256: mailbox,
			NewCustomer: tenantID == "", Emailed: !link.Vouched, LinkSha256: pageSecretHash(link.Secret), TtlSec: int32(link.TTL / time.Second)})
		if err != nil {
			return fmt.Errorf("insert sign-up link: %w", err)
		}
		expiresAt = at.Time
		return nil
	})
	return expiresAt, err
}

// checkSignupMails keeps strangers from filling a mailbox or using up the
// seller's emails. Anyone can ask for a customer's link, so past the day's
// limit a customer still gets one whenever it has none left to use.
func (s *Store) checkSignupMails(ctx context.Context, tx pgx.Tx, accountID, subject, mailbox string, newCustomer bool) error {
	sent, err := s.q.CountAgentSignupLinks(ctx, tx, sqlc.CountAgentSignupLinksParams{SubjectSha256: subject, MailboxSha256: mailbox, AccountID: accountID})
	if err != nil {
		return fmt.Errorf("count sign-up links: %w", err)
	}
	full := sent.Mailbox >= api.AgentSignupMailsPerAddressPerDay
	if (full && (newCustomer || sent.Usable > 0)) || (newCustomer && sent.NewCustomers >= api.AgentSignupMailsPerSellerPerDay) {
		return ErrSignupMailLimit
	}
	return nil
}

// PendingSignup is what an unused link leads to.
type PendingSignup struct {
	AccountID, Email string
	// TenantID is the address's customer; empty when the link will create one.
	TenantID string
	// PlanID is the plan a new customer starts on, and TenantRef its
	// external_ref: the same for every link of the mailbox.
	PlanID, TenantRef string
}

// PendingSignup reads a link without using it.
func (s *Store) PendingSignup(ctx context.Context, link string) (PendingSignup, error) {
	row, err := s.signupLink(ctx, s.pool, link)
	if err != nil {
		return PendingSignup{}, err
	}
	out := PendingSignup{AccountID: row.AccountID, Email: row.Email, TenantRef: "agent-signup:" + row.MailboxSha256[:32]}
	if out.TenantID, err = s.signupTenant(ctx, s.pool, row.AccountID, row.SubjectSha256); err != nil || out.TenantID != "" {
		return out, err
	}
	if err := s.checkNewMailbox(ctx, s.pool, row.AccountID, row.MailboxSha256); err != nil {
		return PendingSignup{}, err
	}
	if err := s.checkSignupsOpen(ctx, s.pool, row.AccountID); err != nil {
		return PendingSignup{}, err
	}
	page, err := s.PublicPage(ctx, row.AccountID)
	if err != nil {
		return PendingSignup{}, err
	}
	out.PlanID = page.SignupPlanID
	return out, nil
}

// SignupSession is the browser session a link becomes.
type SignupSession struct {
	// TenantID is the customer the caller created for a new address.
	TenantID, Secret, SellerName string
	// Site makes it a session of the widget there.
	Site   string
	Scopes []string
	TTL    time.Duration
}

// UseSignupLink uses a link up and signs its address in. A new address gets
// the tenant in session as its customer, on trial.
func (s *Store) UseSignupLink(ctx context.Context, link string, session SignupSession) (PageSession, error) {
	row, err := s.signupLink(ctx, s.pool, link)
	if err != nil {
		return PageSession{}, err
	}
	err = s.lockedSignups(ctx, row.AccountID, func(tx pgx.Tx) error {
		used, err := s.q.UseAgentSignupLink(ctx, tx, pageSecretHash(link))
		if err != nil {
			return fmt.Errorf("use sign-up link: %w", err)
		}
		if used == 0 {
			return ErrSignupLink
		}
		tenantID, err := s.signupTenant(ctx, tx, row.AccountID, row.SubjectSha256)
		if err != nil {
			return err
		}
		if tenantID == "" {
			tenantID = session.TenantID
			if err := s.addSignup(ctx, tx, tenantID, row); err != nil {
				return err
			}
		}
		if err := s.q.InsertPageSession(ctx, tx, sqlc.InsertPageSessionParams{AccountID: row.AccountID, TenantID: tenantID, SellerName: session.SellerName,
			Scopes: session.Scopes, SessionSha256: pageSecretHash(session.Secret), Site: optText(session.Site), TtlSec: int32(session.TTL / time.Second)}); err != nil {
			return fmt.Errorf("insert page session: %w", err)
		}
		return nil
	})
	if err != nil {
		return PageSession{}, err
	}
	return s.PageSession(ctx, session.Secret)
}

// addSignup makes a tenant the customer of an address. The caller holds the
// account's sign-up lock.
func (s *Store) addSignup(ctx context.Context, tx pgx.Tx, tenantID string, link sqlc.GetAgentSignupLinkRow) error {
	accountID := link.AccountID
	if err := s.checkNewMailbox(ctx, tx, accountID, link.MailboxSha256); err != nil {
		return err
	}
	if err := s.checkSignupsOpen(ctx, tx, accountID); err != nil {
		return err
	}
	if err := s.checkTenant(ctx, tx, accountID, tenantID); err != nil {
		return err
	}
	if err := s.q.InsertAgentCustomerLogin(ctx, tx, sqlc.InsertAgentCustomerLoginParams{AccountID: accountID, SubjectSha256: link.SubjectSha256,
		MailboxSha256: link.MailboxSha256, TenantID: tenantID}); err != nil {
		return fmt.Errorf("insert customer login: %w", err)
	}
	if err := s.q.StartAgentCustomerTrial(ctx, tx, sqlc.StartAgentCustomerTrialParams{TenantID: tenantID, AccountID: accountID}); err != nil {
		return fmt.Errorf("start the customer's trial: %w", err)
	}
	return nil
}

// checkNewMailbox refuses a new customer whose mailbox already has one.
func (s *Store) checkNewMailbox(ctx context.Context, db sqlc.DBTX, accountID, mailbox string) error {
	taken, err := s.q.AgentMailboxHasCustomer(ctx, db, sqlc.AgentMailboxHasCustomerParams{AccountID: accountID, MailboxSha256: mailbox})
	if err != nil {
		return fmt.Errorf("read the mailbox's customer: %w", err)
	}
	if taken {
		return ErrSignupMailbox
	}
	return nil
}

func (s *Store) signupLink(ctx context.Context, db sqlc.DBTX, link string) (sqlc.GetAgentSignupLinkRow, error) {
	row, err := s.q.GetAgentSignupLink(ctx, db, pageSecretHash(link))
	if errors.Is(err, pgx.ErrNoRows) {
		return row, ErrSignupLink
	}
	if err != nil {
		return row, fmt.Errorf("read sign-up link: %w", err)
	}
	return row, nil
}

// signupTenant is the address's customer, empty when it has none.
// ErrTenantInactive: the seller suspended it.
func (s *Store) signupTenant(ctx context.Context, db sqlc.DBTX, accountID, subject string) (string, error) {
	row, err := s.q.GetAgentCustomerLogin(ctx, db, sqlc.GetAgentCustomerLoginParams{AccountID: accountID, SubjectSha256: subject})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read customer login: %w", err)
	}
	if !row.Active {
		return "", ErrTenantInactive
	}
	return row.TenantID, nil
}

func (s *Store) checkSignupsOpen(ctx context.Context, db sqlc.DBTX, accountID string) error {
	page, err := s.publicPage(ctx, db, sqlc.GetAgentPublicPageParams{AccountID: optText(accountID)})
	if errors.Is(err, ErrPublicPageNotFound) || (err == nil && page.SignupPlanID == "") {
		return ErrSignupsClosed
	}
	if err != nil {
		return err
	}
	today, err := s.q.CountAgentSignupsToday(ctx, db, accountID)
	if err != nil {
		return fmt.Errorf("count today's sign-ups: %w", err)
	}
	if int(today) >= page.SignupsPerDay {
		return ErrSignupsDayFull
	}
	return nil
}

func (s *Store) lockedSignups(ctx context.Context, accountID string, fn func(pgx.Tx) error) error {
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.q.LockAccountSignups(ctx, tx, accountID); err != nil {
			return fmt.Errorf("lock account sign-ups: %w", err)
		}
		return fn(tx)
	})
}

// CustomerStanding is what a tenant may spend; empty for one the seller
// created, which has no such check.
func (s *Store) CustomerStanding(ctx context.Context, accountID, tenantID string) (string, error) {
	return s.customerStanding(ctx, s.pool, accountID, tenantID)
}

func (s *Store) customerStanding(ctx context.Context, db sqlc.DBTX, accountID, tenantID string) (string, error) {
	state, err := s.q.GetAgentCustomerStanding(ctx, db, sqlc.GetAgentCustomerStandingParams{TenantID: tenantID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("read the tenant's standing: %w", err)
	}
	return state, nil
}

// SetCustomerStanding sets what a customer who signed up may spend;
// ErrTenantNotFound for any other, which has no such check.
func (s *Store) SetCustomerStanding(ctx context.Context, accountID, tenantID, standing string) error {
	return s.locked(ctx, accountID, func(tx pgx.Tx) error {
		n, err := s.q.SetAgentCustomerStanding(ctx, tx, sqlc.SetAgentCustomerStandingParams{State: standing, TenantID: tenantID, AccountID: accountID})
		if err != nil {
			return fmt.Errorf("set the tenant's standing: %w", err)
		}
		if n == 0 {
			return ErrTenantNotFound
		}
		return nil
	})
}

// checkStanding refuses a run that may be charged while the tenant is on
// trial or held. The caller holds the account's admission lock.
func (s *Store) checkStanding(ctx context.Context, tx pgx.Tx, accountID, tenantID string) error {
	standing, err := s.customerStanding(ctx, tx, accountID, tenantID)
	if err != nil {
		return err
	}
	if standing == StandingTrial || standing == StandingHeld {
		return ErrCustomerPaymentRequired
	}
	return nil
}

// PublicAgents lists the agents a plan offers strangers, by name.
func (s *Store) PublicAgents(ctx context.Context, accountID, planID string) ([]Offer, error) {
	rows, err := s.q.ListPublicAgents(ctx, s.pool, sqlc.ListPublicAgentsParams{AccountID: accountID, PlanID: planID})
	if err != nil {
		return nil, fmt.Errorf("list public agents: %w", err)
	}
	offers := make([]*Offer, 0, len(rows))
	for _, r := range rows {
		offers = append(offers, &Offer{AgentName: r.AgentName, OfferSpec: OfferSpec{Title: r.Title, Description: r.Description, Version: int(r.AgentVersion),
			PricingModel: r.PricingModel, PriceMillicents: r.PriceMillicents, AIMarkupBasisPoints: int64(r.AiMarkupBasisPoints),
			ComputeMillicentsPerGBHour: r.ComputeMillicentsPerGbHour, ChargeFailedRuns: r.ChargeFailedRuns, FailedChecks: failedChecksFrom(r.ChargeFailedChecks), ModelKey: r.ModelKey, CustomerStart: true,
			TrialRuns: int(r.TrialRuns), Connections: string(r.Connections), Files: r.Files, Chat: r.Chat, ChatPricing: r.ChatPricing,
			ChatMessagesMax: int(r.ChatMessagesMax), ChatPerson: r.ChatPerson}})
	}
	if err := s.fillMaxRun(ctx, accountID, offers...); err != nil {
		return nil, err
	}
	out := make([]Offer, 0, len(offers))
	for _, o := range offers {
		out = append(out, *o)
	}
	return out, nil
}

// Signup is a customer who signed up by itself.
type Signup struct {
	TenantID, Name, Status, Standing string
	CreatedAt                        time.Time
}

// Signups lists an account's customers who signed up, newest first. standing
// narrows to one; empty lists all.
func (s *Store) Signups(ctx context.Context, accountID, standing string, limit int) ([]Signup, error) {
	rows, err := s.q.ListAgentSignups(ctx, s.pool, sqlc.ListAgentSignupsParams{AccountID: accountID, Standing: optText(standing), MaxRows: int32(limit)})
	if err != nil {
		return nil, fmt.Errorf("list sign-ups: %w", err)
	}
	out := make([]Signup, 0, len(rows))
	for _, r := range rows {
		out = append(out, Signup{TenantID: r.TenantID, Name: r.Name, Status: r.Status, Standing: r.Standing, CreatedAt: r.CreatedAt.Time})
	}
	return out, nil
}

// CustomerCard is where a customer who signed up keeps its card.
type CustomerCard struct {
	Standing, TenantName string
	// StripeCustomer is empty until the customer first asks to save a card.
	StripeCustomer string
	// OwnRef: the seller gave the tenant its own external reference, so
	// statements cannot bill a Stripe customer of ours.
	OwnRef bool
}

// CustomerCard reads it; ErrTenantNotFound for a customer the seller created,
// whose payment is the seller's own business.
func (s *Store) CustomerCard(ctx context.Context, accountID, tenantID string) (CustomerCard, error) {
	row, err := s.q.GetAgentCustomerCard(ctx, s.pool, sqlc.GetAgentCustomerCardParams{TenantID: tenantID, AccountID: accountID})
	if errors.Is(err, pgx.ErrNoRows) {
		return CustomerCard{}, ErrTenantNotFound
	}
	if err != nil {
		return CustomerCard{}, fmt.Errorf("read the customer's card: %w", err)
	}
	return CustomerCard{Standing: row.State, TenantName: row.Name, StripeCustomer: row.StripeCustomer, OwnRef: row.OwnRef}, nil
}

// SetStripeCustomer remembers the customer just made in the seller's Stripe.
// It has no card, so a card the tenant saved to an earlier one, which is gone,
// no longer counts.
func (s *Store) SetStripeCustomer(ctx context.Context, accountID, tenantID, customer string) error {
	return s.locked(ctx, accountID, func(tx pgx.Tx) error {
		n, err := s.q.SetAgentStripeCustomer(ctx, tx, sqlc.SetAgentStripeCustomerParams{StripeCustomer: customer, TenantID: tenantID, AccountID: accountID})
		if err != nil {
			return fmt.Errorf("save the customer's Stripe ID: %w", err)
		}
		if n == 0 {
			return ErrTenantNotFound
		}
		if err := s.q.UnbillTenantInStripe(ctx, tx, sqlc.UnbillTenantInStripeParams{TenantID: tenantID, AccountID: accountID}); err != nil {
			return fmt.Errorf("stop billing the earlier Stripe customer: %w", err)
		}
		return nil
	})
}

// CompleteCustomerCard opens paid runs to a customer whose card is saved, and
// makes its statements bill the Stripe customer that has the card.
func (s *Store) CompleteCustomerCard(ctx context.Context, accountID, tenantID, customer string) error {
	return s.locked(ctx, accountID, func(tx pgx.Tx) error {
		billed, err := s.q.BillTenantInStripe(ctx, tx, sqlc.BillTenantInStripeParams{StripeCustomer: customer, TenantID: tenantID, AccountID: accountID})
		if err != nil {
			return fmt.Errorf("bill the tenant in Stripe: %w", err)
		}
		n, err := s.q.SetAgentCustomerCard(ctx, tx, sqlc.SetAgentCustomerCardParams{TenantID: tenantID, AccountID: accountID})
		if err != nil {
			return fmt.Errorf("open paid runs: %w", err)
		}
		if billed == 0 || n == 0 {
			return ErrTenantNotFound
		}
		return nil
	})
}
