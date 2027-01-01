package state

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// What an outreach email is about (ADR-20261224150000 §1).
const (
	CustomerOutreachTrialEnding      = "trial_ending"
	CustomerOutreachStatementOverdue = "statement_overdue"
	CustomerOutreachUpgrade          = "upgrade"
	CustomerOutreachHealthDrop       = "health_drop"
)

// CustomerOutreachTriggers is every trigger; when several fire, the first
// here is used.
var CustomerOutreachTriggers = []string{CustomerOutreachTrialEnding, CustomerOutreachStatementOverdue,
	CustomerOutreachUpgrade, CustomerOutreachHealthDrop}

// Modes of a trigger. One without a setting is off.
const (
	CustomerOutreachOff   = "off"
	CustomerOutreachDraft = "draft"
	CustomerOutreachAuto  = "auto"
)

// Statuses of a message. Draft, queued and sending are open.
const (
	CustomerOutreachStatusDraft     = "draft"
	CustomerOutreachStatusQueued    = "queued"
	CustomerOutreachStatusSending   = "sending"
	CustomerOutreachStatusSent      = "sent"
	CustomerOutreachStatusFailed    = "failed"
	CustomerOutreachStatusDismissed = "dismissed"
	CustomerOutreachStatusExpired   = "expired"
	CustomerOutreachStatusCanceled  = "canceled"
)

// Why a message failed or was canceled.
const (
	CustomerOutreachReasonCauseGone      = "cause_gone"
	CustomerOutreachReasonTooSoon        = "too_soon"
	CustomerOutreachReasonOptedOut       = "opted_out"
	CustomerOutreachReasonTriggerOff     = "trigger_off"
	CustomerOutreachReasonNoOrganization = "no_organization"
	CustomerOutreachReasonNoKey          = "no_key"
	CustomerOutreachReasonKeyRefused     = "key_refused"
	CustomerOutreachReasonRejected       = "rejected"
	CustomerOutreachReasonRetryExhausted = "retry_exhausted"
)

// Who stopped a customer's outreach emails.
const (
	CustomerOutreachStopCustomer = "customer"
	CustomerOutreachStopOwner    = "owner"
)

// CustomerOutreachBlock says why no message was created; empty when one was.
type CustomerOutreachBlock string

const (
	// CustomerOutreachBlockOff: the trigger is off.
	CustomerOutreachBlockOff CustomerOutreachBlock = "off"
	// CustomerOutreachBlockOptedOut: the customer's outreach is stopped.
	CustomerOutreachBlockOptedOut CustomerOutreachBlock = "opted_out"
	// CustomerOutreachBlockOpen: another message waits or is being sent.
	CustomerOutreachBlockOpen CustomerOutreachBlock = "open"
	// CustomerOutreachBlockTooSoon: the customer had an email within
	// api.CustomerOutreachInterval, or this trigger's within
	// api.CustomerOutreachTriggerInterval.
	CustomerOutreachBlockTooSoon CustomerOutreachBlock = "too_soon"
	// CustomerOutreachBlockFailed: this trigger's message failed within
	// api.CustomerOutreachFailedPause and no new key was saved since.
	CustomerOutreachBlockFailed CustomerOutreachBlock = "failed"
)

// CustomerOutreachSetting is one trigger's mode and the owner's text; an
// empty Title or Body uses the built-in one.
type CustomerOutreachSetting struct {
	Trigger   string
	Mode      string
	Title     string
	Body      string
	UpdatedAt time.Time
}

// CustomerOutreachKey is an Auth app whose admin key is stored. The key is
// never read back.
type CustomerOutreachKey struct {
	AppID     string
	AppSlug   string
	UpdatedAt time.Time
}

// CustomerOutreachTarget is where a tenant's mail goes: the organization it
// is in a linked Auth app. KeySealed is empty when that app has no key.
type CustomerOutreachTarget struct {
	CustomerName string
	Suspended    bool
	AppID        string
	OrgID        string
	KeySealed    []byte
}

// CustomerOutreachDraftMessage is a message to create. ExpiresAt must be
// after now.
type CustomerOutreachDraftMessage struct {
	AccountID string
	TenantID  string
	Trigger   string
	// PlanID is the plan an upgrade message suggests.
	PlanID string
	// CauseAt is when the trial ends or the statement was due.
	CauseAt   *time.Time
	ExpiresAt time.Time
}

// CustomerOutreachMessage is one email to a customer and its outcome.
type CustomerOutreachMessage struct {
	ID          string
	AccountID   string
	TenantID    string
	Trigger     string
	Status      string
	Reason      string
	PlanID      string
	CauseAt     *time.Time
	CreatedAt   time.Time
	ExpiresAt   time.Time
	Attempts    int
	ContactedAt *time.Time // when it was sent, or may have been
	FinishedAt  *time.Time
	// AppID and OrgID are where it goes, empty before the first attempt.
	AppID string
	OrgID string
	// CustomerName is set when messages are read, not when one changes.
	CustomerName string
}

// CustomerOutreachClaim is a message to send now, under a lease.
type CustomerOutreachClaim struct {
	CustomerOutreachMessage
	LeaseID string
	// PayloadSealed is the bytes of earlier attempts, empty on the first:
	// the sender renders them and calls SetCustomerOutreachPayload.
	PayloadSealed []byte
}

// CustomerOutreachPayload fixes a message's bytes and where they go.
// StopTokenSHA256 is the hash of the stop link's token.
type CustomerOutreachPayload struct {
	Sealed          []byte
	StopTokenSHA256 []byte
	AppID           string
	OrgID           string
}

// CustomerOutreachResult ends a send. Status is sent, failed or canceled.
// Unknown marks an attempt that may have been delivered, which counts as an
// email to the customer.
type CustomerOutreachResult struct {
	Status  string
	Reason  string
	Unknown bool
}

// CustomerOutreachFilter selects messages, newest first. The zero cursor
// starts at the newest.
type CustomerOutreachFilter struct {
	TenantID string
	Status   string
	BeforeAt time.Time
	BeforeID string
	Limit    int
}

// CustomerOutreachStop is the customer a stop link is for.
type CustomerOutreachStop struct {
	AccountID    string
	TenantID     string
	CustomerName string
	OptedOut     bool
}

// CustomerOutreachOptOut is a customer whose outreach emails are stopped.
type CustomerOutreachOptOut struct {
	TenantID   string
	Source     string
	OptedOutAt time.Time
}

// CustomerOutreachStore keeps outreach settings, messages and opt-outs. Only
// Postgres has it, as the Auth organizations it mails (AuthCustomerStore).
// The limits of ADR-20261224150000 §4 are checked when a message is created
// and again when it is claimed, under the tenant's lock.
type CustomerOutreachStore interface {
	// CustomerOutreachSettings lists every trigger in order; one never set
	// is off.
	CustomerOutreachSettings(ctx context.Context, accountID string) ([]CustomerOutreachSetting, error)
	// SaveCustomerOutreachSetting stores a trigger's setting. Turning it off
	// cancels its drafts and queued messages.
	SaveCustomerOutreachSetting(ctx context.Context, accountID string, setting CustomerOutreachSetting, now time.Time) error

	// SaveCustomerOutreachKey stores an Auth app's sealed admin key.
	// ErrNotFound: no such app in the account.
	SaveCustomerOutreachKey(ctx context.Context, accountID, appID string, sealed []byte, now time.Time) error
	// DeleteCustomerOutreachKey reports whether there was one.
	DeleteCustomerOutreachKey(ctx context.Context, accountID, appID string) (bool, error)
	CustomerOutreachKeys(ctx context.Context, accountID string) ([]CustomerOutreachKey, error)
	// CustomerOutreachTargets is where each tenant's mail goes, by tenant
	// ID; a tenant with no linked organization is absent. An empty tenantID
	// reads the whole account; appID, when set, only that app.
	CustomerOutreachTargets(ctx context.Context, accountID, tenantID, appID string) (map[string]CustomerOutreachTarget, error)

	// CreateCustomerOutreach stores a draft, or a queued message when the
	// trigger is automatic. A non-empty block says why there is none.
	// ErrNotFound: the tenant is gone.
	CreateCustomerOutreach(ctx context.Context, draft CustomerOutreachDraftMessage, now time.Time) (CustomerOutreachMessage, CustomerOutreachBlock, error)
	// ApproveCustomerOutreach queues a draft and DismissCustomerOutreach
	// drops it. ErrConflict: it is no longer an open draft.
	ApproveCustomerOutreach(ctx context.Context, accountID, id string, now time.Time) (CustomerOutreachMessage, error)
	DismissCustomerOutreach(ctx context.Context, accountID, id string, now time.Time) (CustomerOutreachMessage, error)
	CustomerOutreachMessage(ctx context.Context, accountID, id string) (CustomerOutreachMessage, error)
	ListCustomerOutreachMessages(ctx context.Context, accountID string, filter CustomerOutreachFilter) ([]CustomerOutreachMessage, error)

	// CustomerOutreachDueAccounts lists accounts with something to send,
	// after the account ID after.
	CustomerOutreachDueAccounts(ctx context.Context, after string, now time.Time, limit int) ([]string, error)
	// ClaimCustomerOutreach leases the account's next message for
	// api.CustomerOutreachLease, first ending those that may no longer be
	// sent. ErrNotFound: nothing is due.
	ClaimCustomerOutreach(ctx context.Context, accountID string, now time.Time) (CustomerOutreachClaim, error)
	// The next three are ErrConflict when the lease is lost.
	// SetCustomerOutreachPayload stores the bytes once, before the first
	// attempt.
	SetCustomerOutreachPayload(ctx context.Context, id, leaseID string, payload CustomerOutreachPayload) error
	// RetryCustomerOutreach queues the message again for at; unknown marks
	// an attempt that may have been delivered.
	RetryCustomerOutreach(ctx context.Context, id, leaseID string, at time.Time, unknown bool) error
	FinishCustomerOutreach(ctx context.Context, id, leaseID string, result CustomerOutreachResult, now time.Time) error

	// CustomerOutreachStop resolves a stop link and StopCustomerOutreach
	// follows it: it stops every trigger for the customer and cancels what
	// was not sent. ErrNotFound: no such link.
	CustomerOutreachStop(ctx context.Context, tokenSHA256 []byte) (CustomerOutreachStop, error)
	StopCustomerOutreach(ctx context.Context, tokenSHA256 []byte, now time.Time) (CustomerOutreachStop, error)
	// SetCustomerOutreachOptOut stops or allows a customer's emails for the
	// owner. ErrNotFound: no such tenant.
	SetCustomerOutreachOptOut(ctx context.Context, accountID, tenantID string, stopped bool, now time.Time) error
	// CustomerOutreachOptOuts lists stopped customers; an empty tenantID
	// reads the whole account.
	CustomerOutreachOptOuts(ctx context.Context, accountID, tenantID string) ([]CustomerOutreachOptOut, error)

	// ExpireCustomerOutreach ends unsent messages past their time and
	// PruneCustomerOutreach deletes those finished before before.
	ExpireCustomerOutreach(ctx context.Context, now time.Time) (int64, error)
	PruneCustomerOutreach(ctx context.Context, before time.Time) (int64, error)
}

var _ CustomerOutreachStore = (*PgStore)(nil)

func (s *PgStore) CustomerOutreachSettings(ctx context.Context, accountID string) ([]CustomerOutreachSetting, error) {
	rows, err := sqlc.New().ListCustomerOutreachSettings(ctx, s.pool, issueUUID(accountID))
	if err != nil {
		return nil, fmt.Errorf("customer outreach settings: %w", err)
	}
	out := make([]CustomerOutreachSetting, 0, len(CustomerOutreachTriggers))
	for _, trigger := range CustomerOutreachTriggers {
		setting := CustomerOutreachSetting{Trigger: trigger, Mode: CustomerOutreachOff}
		for _, r := range rows {
			if r.Trigger == trigger {
				setting = CustomerOutreachSetting{Trigger: r.Trigger, Mode: r.Mode, Title: r.Title, Body: r.Body, UpdatedAt: r.UpdatedAt.Time.UTC()}
			}
		}
		out = append(out, setting)
	}
	return out, nil
}

func (s *PgStore) SaveCustomerOutreachSetting(ctx context.Context, accountID string, setting CustomerOutreachSetting, now time.Time) error {
	account := issueUUID(accountID)
	if !account.Valid || !slices.Contains(CustomerOutreachTriggers, setting.Trigger) ||
		!slices.Contains([]string{CustomerOutreachOff, CustomerOutreachDraft, CustomerOutreachAuto}, setting.Mode) ||
		utf8.RuneCountInString(setting.Title) > api.CustomerOutreachMaxTitleChars || len(setting.Body) > api.CustomerOutreachMaxBodyBytes {
		return ErrInvalidArgument
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New()
		if err := q.UpsertCustomerOutreachSetting(ctx, tx, sqlc.UpsertCustomerOutreachSettingParams{AccountID: account,
			Trigger: setting.Trigger, Mode: setting.Mode, Title: setting.Title, Body: setting.Body, Now: issueTime(now.UTC())}); err != nil {
			return err
		}
		if setting.Mode != CustomerOutreachOff {
			return nil
		}
		_, err := q.CancelCustomerOutreachMessages(ctx, tx, sqlc.CancelCustomerOutreachMessagesParams{AccountID: account,
			Trigger: outreachText(setting.Trigger), Reason: CustomerOutreachReasonTriggerOff, Now: issueTime(now.UTC())})
		return err
	})
	if err != nil {
		return fmt.Errorf("save customer outreach setting: %w", err)
	}
	return nil
}

func (s *PgStore) SaveCustomerOutreachKey(ctx context.Context, accountID, appID string, sealed []byte, now time.Time) error {
	if len(sealed) == 0 {
		return ErrInvalidArgument
	}
	n, err := sqlc.New().UpsertCustomerOutreachKey(ctx, s.pool, sqlc.UpsertCustomerOutreachKeyParams{
		AppID: issueUUID(appID), AccountID: issueUUID(accountID), KeySealed: sealed, Now: issueTime(now.UTC())})
	if err != nil {
		return fmt.Errorf("save customer outreach key: %w", err)
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PgStore) DeleteCustomerOutreachKey(ctx context.Context, accountID, appID string) (bool, error) {
	n, err := sqlc.New().DeleteCustomerOutreachKey(ctx, s.pool, sqlc.DeleteCustomerOutreachKeyParams{
		AppID: issueUUID(appID), AccountID: issueUUID(accountID)})
	if err != nil {
		return false, fmt.Errorf("delete customer outreach key: %w", err)
	}
	return n > 0, nil
}

func (s *PgStore) CustomerOutreachKeys(ctx context.Context, accountID string) ([]CustomerOutreachKey, error) {
	rows, err := sqlc.New().ListCustomerOutreachKeys(ctx, s.pool, issueUUID(accountID))
	if err != nil {
		return nil, fmt.Errorf("customer outreach keys: %w", err)
	}
	out := make([]CustomerOutreachKey, 0, len(rows))
	for _, r := range rows {
		out = append(out, CustomerOutreachKey{AppID: issueID(r.AppID), AppSlug: r.Slug, UpdatedAt: r.UpdatedAt.Time.UTC()})
	}
	return out, nil
}

func (s *PgStore) CustomerOutreachTargets(ctx context.Context, accountID, tenantID, appID string) (map[string]CustomerOutreachTarget, error) {
	out := map[string]CustomerOutreachTarget{}
	if tenantID != "" && !issueUUID(tenantID).Valid || appID != "" && !issueUUID(appID).Valid {
		return out, nil
	}
	rows, err := sqlc.New().ListCustomerOutreachTargets(ctx, s.pool, sqlc.ListCustomerOutreachTargetsParams{
		AccountID: issueUUID(accountID), TenantID: issueUUID(tenantID), AppID: issueUUID(appID)})
	if err != nil {
		return nil, fmt.Errorf("customer outreach targets: %w", err)
	}
	for _, r := range rows {
		out[issueID(r.TenantID)] = CustomerOutreachTarget{CustomerName: r.TenantName, Suspended: r.Suspended,
			AppID: issueID(r.AppID), OrgID: issueID(r.OrgID), KeySealed: r.KeySealed}
	}
	return out, nil
}

func (s *PgStore) CreateCustomerOutreach(ctx context.Context, d CustomerOutreachDraftMessage, now time.Time) (CustomerOutreachMessage, CustomerOutreachBlock, error) {
	account, tenant, plan := issueUUID(d.AccountID), issueUUID(d.TenantID), issueUUID(d.PlanID)
	if !account.Valid || !tenant.Valid || d.PlanID != "" && !plan.Valid || !d.ExpiresAt.After(now) ||
		!slices.Contains(CustomerOutreachTriggers, d.Trigger) {
		return CustomerOutreachMessage{}, "", ErrInvalidArgument
	}
	var out CustomerOutreachMessage
	var block CustomerOutreachBlock
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New()
		if err := lockOutreachTenant(ctx, tx, account, tenant); err != nil {
			return err
		}
		mode, err := outreachMode(ctx, tx, account, d.Trigger)
		if err != nil {
			return err
		}
		if mode == CustomerOutreachOff {
			block = CustomerOutreachBlockOff
			return nil
		}
		if _, err := q.ExpireCustomerOutreachMessages(ctx, tx, sqlc.ExpireCustomerOutreachMessagesParams{TenantID: tenant, Now: issueTime(now.UTC())}); err != nil {
			return err
		}
		blocks, err := outreachBlocks(ctx, tx, tenant, pgtype.UUID{}, d.Trigger, now)
		if err != nil {
			return err
		}
		switch {
		case blocks.OptedOut:
			block = CustomerOutreachBlockOptedOut
		case blocks.Open:
			block = CustomerOutreachBlockOpen
		case blocks.Recent || blocks.TriggerRecent:
			block = CustomerOutreachBlockTooSoon
		case blocks.FailedRecent:
			block = CustomerOutreachBlockFailed
		}
		if block != "" {
			return nil
		}
		status := CustomerOutreachStatusDraft
		if mode == CustomerOutreachAuto {
			status = CustomerOutreachStatusQueued
		}
		row, err := q.InsertCustomerOutreachMessage(ctx, tx, sqlc.InsertCustomerOutreachMessageParams{AccountID: account, TenantID: tenant,
			Trigger: d.Trigger, Status: status, PlanID: plan, CauseAt: issueNullableTime(d.CauseAt),
			Now: issueTime(now.UTC()), ExpiresAt: issueTime(d.ExpiresAt.UTC())})
		if err != nil {
			return err
		}
		out = outreachMessage(row)
		return nil
	})
	if err != nil {
		return CustomerOutreachMessage{}, "", fmt.Errorf("create customer outreach: %w", err)
	}
	return out, block, nil
}

func (s *PgStore) ApproveCustomerOutreach(ctx context.Context, accountID, id string, now time.Time) (CustomerOutreachMessage, error) {
	row, err := sqlc.New().ApproveCustomerOutreachMessage(ctx, s.pool, sqlc.ApproveCustomerOutreachMessageParams{
		ID: issueUUID(id), AccountID: issueUUID(accountID), Now: issueTime(now.UTC())})
	return s.decidedOutreach(ctx, "approve", accountID, id, row, err)
}

func (s *PgStore) DismissCustomerOutreach(ctx context.Context, accountID, id string, now time.Time) (CustomerOutreachMessage, error) {
	row, err := sqlc.New().DismissCustomerOutreachMessage(ctx, s.pool, sqlc.DismissCustomerOutreachMessageParams{
		ID: issueUUID(id), AccountID: issueUUID(accountID), Now: issueTime(now.UTC())})
	return s.decidedOutreach(ctx, "dismiss", accountID, id, row, err)
}

// decidedOutreach tells a message that is not an open draft from none.
func (s *PgStore) decidedOutreach(ctx context.Context, op, accountID, id string, row sqlc.CustomerOutreachMessage, err error) (CustomerOutreachMessage, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		if _, err := s.CustomerOutreachMessage(ctx, accountID, id); err != nil {
			return CustomerOutreachMessage{}, err
		}
		return CustomerOutreachMessage{}, ErrConflict
	}
	if err != nil {
		return CustomerOutreachMessage{}, fmt.Errorf("%s customer outreach: %w", op, err)
	}
	return outreachMessage(row), nil
}

func (s *PgStore) CustomerOutreachMessage(ctx context.Context, accountID, id string) (CustomerOutreachMessage, error) {
	row, err := sqlc.New().GetCustomerOutreachMessage(ctx, s.pool, sqlc.GetCustomerOutreachMessageParams{
		ID: issueUUID(id), AccountID: issueUUID(accountID)})
	if errors.Is(err, pgx.ErrNoRows) {
		return CustomerOutreachMessage{}, ErrNotFound
	}
	if err != nil {
		return CustomerOutreachMessage{}, fmt.Errorf("get customer outreach: %w", err)
	}
	out := outreachMessage(row.CustomerOutreachMessage)
	out.CustomerName = row.TenantName
	return out, nil
}

func (s *PgStore) ListCustomerOutreachMessages(ctx context.Context, accountID string, f CustomerOutreachFilter) ([]CustomerOutreachMessage, error) {
	if f.Limit <= 0 || f.TenantID != "" && !issueUUID(f.TenantID).Valid || !f.BeforeAt.IsZero() && !issueUUID(f.BeforeID).Valid {
		return nil, ErrInvalidArgument
	}
	rows, err := sqlc.New().ListCustomerOutreachMessages(ctx, s.pool, sqlc.ListCustomerOutreachMessagesParams{
		AccountID: issueUUID(accountID), TenantID: issueUUID(f.TenantID), Status: outreachText(f.Status),
		BeforeAt: issueTime(f.BeforeAt), BeforeID: issueUUID(f.BeforeID), RowLimit: int32(min(f.Limit, 1000))})
	if err != nil {
		return nil, fmt.Errorf("list customer outreach: %w", err)
	}
	out := make([]CustomerOutreachMessage, 0, len(rows))
	for _, r := range rows {
		m := outreachMessage(r.CustomerOutreachMessage)
		m.CustomerName = r.TenantName
		out = append(out, m)
	}
	return out, nil
}

func (s *PgStore) CustomerOutreachDueAccounts(ctx context.Context, after string, now time.Time, limit int) ([]string, error) {
	if after == "" {
		after = uuid.Nil.String()
	}
	rows, err := sqlc.New().ListCustomerOutreachDueAccounts(ctx, s.pool, sqlc.ListCustomerOutreachDueAccountsParams{
		After: issueUUID(after), Now: issueTime(now.UTC()), RowLimit: int32(min(max(limit, 1), 1000))})
	if err != nil {
		return nil, fmt.Errorf("customer outreach due accounts: %w", err)
	}
	out := make([]string, 0, len(rows))
	for _, id := range rows {
		out = append(out, issueID(id))
	}
	return out, nil
}

func (s *PgStore) ClaimCustomerOutreach(ctx context.Context, accountID string, now time.Time) (CustomerOutreachClaim, error) {
	account := issueUUID(accountID)
	for {
		var claim CustomerOutreachClaim
		err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			var err error
			claim, err = claimOutreach(ctx, tx, account, now)
			return err
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return CustomerOutreachClaim{}, ErrNotFound
		}
		if err != nil {
			return CustomerOutreachClaim{}, fmt.Errorf("claim customer outreach: %w", err)
		}
		// Without an ID the candidate was ended, or taken meanwhile, and is
		// no longer due: look at the next one.
		if claim.ID != "" {
			return claim, nil
		}
	}
}

// claimOutreach leases the account's next message or ends it when it may no
// longer be sent. It is pgx.ErrNoRows when nothing is due.
func claimOutreach(ctx context.Context, tx pgx.Tx, account pgtype.UUID, now time.Time) (CustomerOutreachClaim, error) {
	q, at := sqlc.New(), issueTime(now.UTC())
	next, err := q.NextCustomerOutreachMessage(ctx, tx, sqlc.NextCustomerOutreachMessageParams{AccountID: account, Now: at})
	if err != nil {
		return CustomerOutreachClaim{}, err
	}
	mode, err := outreachMode(ctx, tx, account, next.Trigger)
	if err != nil {
		return CustomerOutreachClaim{}, err
	}
	msg, err := q.LockDueCustomerOutreachMessage(ctx, tx, sqlc.LockDueCustomerOutreachMessageParams{ID: next.ID, Now: at})
	if errors.Is(err, pgx.ErrNoRows) {
		return CustomerOutreachClaim{}, nil
	}
	if err != nil {
		return CustomerOutreachClaim{}, err
	}
	blocks, err := outreachBlocks(ctx, tx, next.TenantID, next.ID, next.Trigger, now)
	if err != nil {
		return CustomerOutreachClaim{}, err
	}
	status, reason := CustomerOutreachStatusCanceled, ""
	switch {
	case blocks.OptedOut:
		reason = CustomerOutreachReasonOptedOut
	case mode == CustomerOutreachOff:
		reason = CustomerOutreachReasonTriggerOff
	case !msg.ExpiresAt.Time.After(now):
		status = CustomerOutreachStatusExpired
	case blocks.Recent || blocks.TriggerRecent:
		reason = CustomerOutreachReasonTooSoon
	case msg.Attempts >= api.CustomerOutreachMaxAttempts:
		status, reason = CustomerOutreachStatusFailed, CustomerOutreachReasonRetryExhausted
	default:
		lease := uuid.New()
		row, err := q.ClaimCustomerOutreachMessage(ctx, tx, sqlc.ClaimCustomerOutreachMessageParams{ID: next.ID,
			LeaseID: pgtype.UUID{Bytes: lease, Valid: true}, LeaseUntil: issueTime(now.Add(api.CustomerOutreachLease).UTC()), Now: at})
		if err != nil {
			return CustomerOutreachClaim{}, err
		}
		return CustomerOutreachClaim{CustomerOutreachMessage: outreachMessage(row), LeaseID: lease.String(), PayloadSealed: row.PayloadSealed}, nil
	}
	return CustomerOutreachClaim{}, q.EndDueCustomerOutreachMessage(ctx, tx, sqlc.EndDueCustomerOutreachMessageParams{
		ID: next.ID, Status: status, Reason: reason, Now: at})
}

func (s *PgStore) SetCustomerOutreachPayload(ctx context.Context, id, leaseID string, p CustomerOutreachPayload) error {
	app, org := issueUUID(p.AppID), issueUUID(p.OrgID)
	if len(p.Sealed) == 0 || len(p.Sealed) > api.CustomerOutreachMaxSealedBytes || len(p.StopTokenSHA256) != 32 || !app.Valid || !org.Valid {
		return ErrInvalidArgument
	}
	n, err := sqlc.New().SetCustomerOutreachPayload(ctx, s.pool, sqlc.SetCustomerOutreachPayloadParams{
		ID: issueUUID(id), LeaseID: issueUUID(leaseID), PayloadSealed: p.Sealed,
		StopTokenHash: storedCredential(credTagOutreachStop, p.StopTokenSHA256), AppID: app, OrgID: org})
	return leasedOutreach("store customer outreach payload", n, err)
}

func (s *PgStore) RetryCustomerOutreach(ctx context.Context, id, leaseID string, at time.Time, unknown bool) error {
	n, err := sqlc.New().RetryCustomerOutreachMessage(ctx, s.pool, sqlc.RetryCustomerOutreachMessageParams{
		ID: issueUUID(id), LeaseID: issueUUID(leaseID), NextAttemptAt: issueTime(at.UTC()), Unknown: unknown})
	return leasedOutreach("retry customer outreach", n, err)
}

func (s *PgStore) FinishCustomerOutreach(ctx context.Context, id, leaseID string, r CustomerOutreachResult, now time.Time) error {
	if !slices.Contains([]string{CustomerOutreachStatusSent, CustomerOutreachStatusFailed, CustomerOutreachStatusCanceled}, r.Status) {
		return ErrInvalidArgument
	}
	n, err := sqlc.New().FinishCustomerOutreachMessage(ctx, s.pool, sqlc.FinishCustomerOutreachMessageParams{
		ID: issueUUID(id), LeaseID: issueUUID(leaseID), Status: r.Status, Reason: r.Reason, Unknown: r.Unknown, Now: issueTime(now.UTC())})
	return leasedOutreach("finish customer outreach", n, err)
}

func (s *PgStore) CustomerOutreachStop(ctx context.Context, tokenSHA256 []byte) (CustomerOutreachStop, error) {
	return outreachStop(ctx, s.pool, tokenSHA256)
}

func (s *PgStore) StopCustomerOutreach(ctx context.Context, tokenSHA256 []byte, now time.Time) (CustomerOutreachStop, error) {
	stop, err := outreachStop(ctx, s.pool, tokenSHA256)
	if err != nil {
		return CustomerOutreachStop{}, err
	}
	if err := s.stopOutreach(ctx, stop.AccountID, stop.TenantID, CustomerOutreachStopCustomer, now); err != nil {
		return CustomerOutreachStop{}, err
	}
	stop.OptedOut = true
	return stop, nil
}

func (s *PgStore) SetCustomerOutreachOptOut(ctx context.Context, accountID, tenantID string, stopped bool, now time.Time) error {
	if stopped {
		return s.stopOutreach(ctx, accountID, tenantID, CustomerOutreachStopOwner, now)
	}
	account, tenant := issueUUID(accountID), issueUUID(tenantID)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockOutreachTenant(ctx, tx, account, tenant); err != nil {
			return err
		}
		_, err := sqlc.New().DeleteCustomerOutreachOptOut(ctx, tx, sqlc.DeleteCustomerOutreachOptOutParams{TenantID: tenant, AccountID: account})
		return err
	})
	if err != nil {
		return fmt.Errorf("allow customer outreach: %w", err)
	}
	return nil
}

func (s *PgStore) stopOutreach(ctx context.Context, accountID, tenantID, source string, now time.Time) error {
	account, tenant := issueUUID(accountID), issueUUID(tenantID)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockOutreachTenant(ctx, tx, account, tenant); err != nil {
			return err
		}
		q := sqlc.New()
		if err := q.InsertCustomerOutreachOptOut(ctx, tx, sqlc.InsertCustomerOutreachOptOutParams{
			TenantID: tenant, AccountID: account, Source: source, Now: issueTime(now.UTC())}); err != nil {
			return err
		}
		_, err := q.CancelCustomerOutreachMessages(ctx, tx, sqlc.CancelCustomerOutreachMessagesParams{AccountID: account, TenantID: tenant,
			Reason: CustomerOutreachReasonOptedOut, Now: issueTime(now.UTC())})
		return err
	})
	if err != nil {
		return fmt.Errorf("stop customer outreach: %w", err)
	}
	return nil
}

func (s *PgStore) CustomerOutreachOptOuts(ctx context.Context, accountID, tenantID string) ([]CustomerOutreachOptOut, error) {
	if tenantID != "" && !issueUUID(tenantID).Valid {
		return nil, nil
	}
	rows, err := sqlc.New().ListCustomerOutreachOptOuts(ctx, s.pool, sqlc.ListCustomerOutreachOptOutsParams{
		AccountID: issueUUID(accountID), TenantID: issueUUID(tenantID)})
	if err != nil {
		return nil, fmt.Errorf("customer outreach opt-outs: %w", err)
	}
	out := make([]CustomerOutreachOptOut, 0, len(rows))
	for _, r := range rows {
		out = append(out, CustomerOutreachOptOut{TenantID: issueID(r.TenantID), Source: r.Source, OptedOutAt: r.OptedOutAt.Time.UTC()})
	}
	return out, nil
}

func (s *PgStore) ExpireCustomerOutreach(ctx context.Context, now time.Time) (int64, error) {
	n, err := sqlc.New().ExpireCustomerOutreachMessages(ctx, s.pool, sqlc.ExpireCustomerOutreachMessagesParams{Now: issueTime(now.UTC())})
	if err != nil {
		return 0, fmt.Errorf("expire customer outreach: %w", err)
	}
	return n, nil
}

func (s *PgStore) PruneCustomerOutreach(ctx context.Context, before time.Time) (int64, error) {
	n, err := sqlc.New().DeleteCustomerOutreachMessagesBefore(ctx, s.pool, issueTime(before.UTC()))
	if err != nil {
		return 0, fmt.Errorf("prune customer outreach: %w", err)
	}
	return n, nil
}

func lockOutreachTenant(ctx context.Context, tx pgx.Tx, account, tenant pgtype.UUID) error {
	_, err := sqlc.New().LockCustomerOutreachTenant(ctx, tx, sqlc.LockCustomerOutreachTenantParams{TenantID: tenant, AccountID: account})
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// outreachMode is the trigger's mode, held until tx ends.
func outreachMode(ctx context.Context, tx pgx.Tx, account pgtype.UUID, trigger string) (string, error) {
	mode, err := sqlc.New().GetCustomerOutreachModeForShare(ctx, tx, sqlc.GetCustomerOutreachModeForShareParams{AccountID: account, Trigger: trigger})
	if errors.Is(err, pgx.ErrNoRows) {
		return CustomerOutreachOff, nil
	}
	return mode, err
}

func outreachBlocks(ctx context.Context, tx pgx.Tx, tenant, message pgtype.UUID, trigger string, now time.Time) (sqlc.GetCustomerOutreachBlocksRow, error) {
	return sqlc.New().GetCustomerOutreachBlocks(ctx, tx, sqlc.GetCustomerOutreachBlocksParams{TenantID: tenant, MessageID: message, Trigger: trigger,
		RecentSince:  issueTime(now.Add(-api.CustomerOutreachInterval).UTC()),
		TriggerSince: issueTime(now.Add(-api.CustomerOutreachTriggerInterval).UTC()),
		FailedSince:  issueTime(now.Add(-api.CustomerOutreachFailedPause).UTC())})
}

func outreachStop(ctx context.Context, db sqlc.DBTX, tokenSHA256 []byte) (CustomerOutreachStop, error) {
	if len(tokenSHA256) != 32 {
		return CustomerOutreachStop{}, ErrNotFound
	}
	row, err := sqlc.New().GetCustomerOutreachStop(ctx, db, credentialLookups(credTagOutreachStop, tokenSHA256))
	if errors.Is(err, pgx.ErrNoRows) {
		return CustomerOutreachStop{}, ErrNotFound
	}
	if err != nil {
		return CustomerOutreachStop{}, fmt.Errorf("customer outreach stop link: %w", err)
	}
	return CustomerOutreachStop{AccountID: issueID(row.AccountID), TenantID: issueID(row.TenantID), CustomerName: row.Name, OptedOut: row.OptedOut}, nil
}

// leasedOutreach is ErrConflict when no row matched the lease.
func leasedOutreach(op string, n int64, err error) error {
	if err != nil {
		return fmt.Errorf("%s: %w", op, err)
	}
	if n == 0 {
		return ErrConflict
	}
	return nil
}

func outreachText(v string) pgtype.Text { return pgtype.Text{String: v, Valid: v != ""} }

func outreachMessage(r sqlc.CustomerOutreachMessage) CustomerOutreachMessage {
	return CustomerOutreachMessage{ID: issueID(r.ID), AccountID: issueID(r.AccountID), TenantID: issueID(r.TenantID), Trigger: r.Trigger,
		Status: r.Status, Reason: r.Reason, PlanID: issueID(r.PlanID), CauseAt: issueTimePtr(r.CauseAt),
		CreatedAt: r.CreatedAt.Time.UTC(), ExpiresAt: r.ExpiresAt.Time.UTC(), Attempts: int(r.Attempts),
		ContactedAt: issueTimePtr(r.ContactedAt), FinishedAt: issueTimePtr(r.FinishedAt), AppID: issueID(r.AppID), OrgID: issueID(r.OrgID)}
}
