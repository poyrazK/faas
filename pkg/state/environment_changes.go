package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/onebox-faas/faas/pkg/api"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	envsql "github.com/onebox-faas/faas/pkg/state/envchanges/sqlc"
)

// Changes held in a protected project environment until an owner or admin
// decides them (ADR-20261205155648).

// EnvironmentChangeKind names what a held change does.
type EnvironmentChangeKind string

// EnvironmentChangeDeploy is a release staged without traffic that starts
// once approved.
const EnvironmentChangeDeploy EnvironmentChangeKind = "deploy"

// EnvironmentChangeRollback is a rollback to an earlier release that runs
// once approved, while the release it replaces still serves.
const EnvironmentChangeRollback EnvironmentChangeKind = "rollback"

// Held requests (amendment 6): a configuration, scaling or routing request
// that applies when its requester repeats it once approved.
const (
	EnvironmentChangeConfig  EnvironmentChangeKind = "config"
	EnvironmentChangeScaling EnvironmentChangeKind = "scaling"
	EnvironmentChangeRouting EnvironmentChangeKind = "routing"
)

// IsRequest reports whether k is a held request's kind.
func (k EnvironmentChangeKind) IsRequest() bool {
	return k == EnvironmentChangeConfig || k == EnvironmentChangeScaling || k == EnvironmentChangeRouting
}

// EnvironmentChangeState is a held change's stored state. A pending change
// past its expiry is expired; nothing rewrites the row.
type EnvironmentChangeState string

const (
	EnvironmentChangePending    EnvironmentChangeState = "pending"
	EnvironmentChangeApproved   EnvironmentChangeState = "approved"
	EnvironmentChangeRejected   EnvironmentChangeState = "rejected"
	EnvironmentChangeSuperseded EnvironmentChangeState = "superseded"
	// EnvironmentChangeExpired is never stored: Status reports it for a
	// pending change past ExpiresAt.
	EnvironmentChangeExpired EnvironmentChangeState = "expired"
)

// EnvironmentChange is one held change.
type EnvironmentChange struct {
	ID            string
	AccountID     string
	ProjectID     string
	EnvironmentID string
	Kind          EnvironmentChangeKind
	AppID         string
	DeploymentID  string
	// RollbackDeploymentID is a held rollback's target release. It is not
	// DeploymentID, so a held deploy's lookup never finds a rollback.
	RollbackDeploymentID string
	// RequestFingerprint identifies a held request: its method, path, query
	// and body digest. The body itself is never kept.
	RequestFingerprint string
	// AppliedAt is when the requester repeated an approved request.
	AppliedAt *time.Time
	// Summary is what the approver is shown: for a deploy, the release's
	// source and commit. It never holds a secret value.
	Summary              json.RawMessage
	RequestedByAccountID string
	RequestedByPrincipal string
	State                EnvironmentChangeState
	DecidedByAccountID   string
	DecidedByPrincipal   string
	DecisionComment      string
	ExpiresAt            time.Time
	CreatedAt            time.Time
	DecidedAt            *time.Time
}

// Release is the release a change is about: a held deploy's staged
// release, a held rollback's target.
func (c EnvironmentChange) Release() string {
	if c.DeploymentID != "" {
		return c.DeploymentID
	}
	return c.RollbackDeploymentID
}

// Status is the change's state at now: a pending change past its expiry
// is expired.
func (c EnvironmentChange) Status(now time.Time) EnvironmentChangeState {
	if c.State == EnvironmentChangePending && !now.Before(c.ExpiresAt) {
		return EnvironmentChangeExpired
	}
	return c.State
}

// EnvironmentChangeDecision approves or rejects a pending change.
type EnvironmentChangeDecision struct {
	ID                 string
	Approve            bool
	DecidedByAccountID string
	DecidedByPrincipal string
	Comment            string
	Now                time.Time
}

// ErrEnvironmentChangeNotPending refuses a decision on a change that was
// already decided, superseded or has expired.
var ErrEnvironmentChangeNotPending = errors.New("state: the held change is no longer pending")

// EnvironmentChangeListMax caps one listing.
const EnvironmentChangeListMax = api.ProtectedChangeListMax

// EnvironmentChangeStore keeps changes held in protected environments.
// Held deploys are created with their deployment through
// ContextWithDeploymentHold.
type EnvironmentChangeStore interface {
	EnvironmentChange(ctx context.Context, id string) (EnvironmentChange, error)
	// ListEnvironmentChanges lists an environment's held changes, newest
	// first.
	ListEnvironmentChanges(ctx context.Context, environmentID string, limit int) ([]EnvironmentChange, error)
	// DecideEnvironmentChange approves or rejects a pending change that has
	// not expired; any other returns ErrEnvironmentChangeNotPending.
	DecideEnvironmentChange(ctx context.Context, d EnvironmentChangeDecision) (EnvironmentChange, error)
	// EnvironmentChangeForDeployment returns the latest change recorded for
	// a staged release, in any state, or ErrNotFound.
	EnvironmentChangeForDeployment(ctx context.Context, deploymentID string) (EnvironmentChange, error)
	// HoldRollback records a pending rollback, superseding the app's older
	// pending rollback in the same environment. The caller fills every field
	// but ID, Kind, DeploymentID, State and the decision.
	HoldRollback(ctx context.Context, change EnvironmentChange) (DeploymentHoldResult, error)
	// ApprovedRollback returns the latest approved rollback of an app in an
	// environment to one release, or ErrNotFound.
	ApprovedRollback(ctx context.Context, appID, environmentID, targetDeploymentID string) (EnvironmentChange, error)
	// HoldRequest records a pending held request. The caller fills every
	// field but ID, DeploymentID, RollbackDeploymentID, State and the
	// decision; Kind must be a request kind.
	HoldRequest(ctx context.Context, change EnvironmentChange) (EnvironmentChange, error)
	// LatestRequestChange returns the latest held request a requester made
	// with fingerprint in an environment, or ErrNotFound.
	LatestRequestChange(ctx context.Context, environmentID, requesterAccountID, fingerprint string) (EnvironmentChange, error)
	// UseApprovedChange marks an approved held request or rollback used; it
	// returns ErrEnvironmentChangeNotPending when it was not approved or was
	// used.
	UseApprovedChange(ctx context.Context, id string, now time.Time) (EnvironmentChange, error)
	// ReleaseApprovedChange gives back a use made at appliedAt whose change
	// did not apply, so the approval can be used again.
	ReleaseApprovedChange(ctx context.Context, id string, appliedAt time.Time) error
	// EnvironmentChangePolicy returns an environment's own expiry and
	// channels for held changes; the zero policy when it set none.
	EnvironmentChangePolicy(ctx context.Context, environmentID string) (EnvironmentChangePolicy, error)
	// SetEnvironmentChangePolicy replaces an environment's policy; ErrNotFound
	// when the account has no such environment.
	SetEnvironmentChangePolicy(ctx context.Context, accountID, projectID, slug string, p EnvironmentChangePolicy) (EnvironmentChangePolicy, error)
	// ClaimExpiredEnvironmentChanges claims up to limit pending changes that
	// expired within api.ProtectedChangeExpiryNoticeWindow of now and whose
	// expiry was not announced, oldest first; each is claimed once.
	ClaimExpiredEnvironmentChanges(ctx context.Context, now time.Time, limit int) ([]EnvironmentChange, error)
}

// EnvironmentChangePolicy is a protected environment's own expiry for held
// changes and the channels told about them.
type EnvironmentChangePolicy struct {
	// TTL is 0 for api.ProtectedChangeTTLDefault.
	TTL              time.Duration
	NotifyChannelIDs []string
}

// TTLOrDefault is how long a change held under p stays pending.
func (p EnvironmentChangePolicy) TTLOrDefault() time.Duration {
	if p.TTL <= 0 {
		return api.ProtectedChangeTTLDefault
	}
	return p.TTL
}

func validateEnvironmentChangePolicy(p EnvironmentChangePolicy) error {
	if p.TTL != 0 && (p.TTL < api.ProtectedChangeTTLMin || p.TTL > api.ProtectedChangeTTLMax || p.TTL%time.Second != 0) {
		return ErrInvalidArgument
	}
	if len(p.NotifyChannelIDs) > api.ReleaseApprovalNotifyChannelsMax {
		return ErrInvalidArgument
	}
	for _, id := range p.NotifyChannelIDs {
		if _, err := uuid.Parse(id); err != nil {
			return ErrInvalidArgument
		}
	}
	return nil
}

func environmentChangePolicyFromRow(ttl pgtype.Int4, channels []pgtype.UUID) EnvironmentChangePolicy {
	p := EnvironmentChangePolicy{NotifyChannelIDs: []string{}}
	if ttl.Valid {
		p.TTL = time.Duration(ttl.Int32) * time.Second
	}
	for _, id := range channels {
		p.NotifyChannelIDs = append(p.NotifyChannelIDs, pgUUIDString(id))
	}
	return p
}

// EnvironmentChangePolicy returns an environment's policy for held changes.
func (s *PgStore) EnvironmentChangePolicy(ctx context.Context, environmentID string) (EnvironmentChangePolicy, error) {
	if _, err := uuid.Parse(environmentID); err != nil {
		return EnvironmentChangePolicy{}, ErrNotFound
	}
	row, err := envsql.New().ChangePolicy(ctx, s.pool, mustPgUUID(environmentID))
	if errors.Is(err, pgx.ErrNoRows) {
		return EnvironmentChangePolicy{}, ErrNotFound
	}
	if err != nil {
		return EnvironmentChangePolicy{}, fmt.Errorf("state: read held change policy: %w", err)
	}
	return environmentChangePolicyFromRow(row.ChangeTtlSeconds, row.ChangeNotifyChannelIds), nil
}

// SetEnvironmentChangePolicy replaces an environment's policy.
func (s *PgStore) SetEnvironmentChangePolicy(ctx context.Context, accountID, projectID, slug string, p EnvironmentChangePolicy) (EnvironmentChangePolicy, error) {
	if err := validateEnvironmentChangePolicy(p); err != nil {
		return EnvironmentChangePolicy{}, err
	}
	for _, id := range []string{accountID, projectID} {
		if _, err := uuid.Parse(id); err != nil {
			return EnvironmentChangePolicy{}, ErrNotFound
		}
	}
	ttl := pgtype.Int4{}
	if p.TTL > 0 {
		ttl = pgtype.Int4{Int32: int32(p.TTL / time.Second), Valid: true} //nolint:gosec // validated to at most 14 days
	}
	row, err := envsql.New().SetChangePolicy(ctx, s.pool, envsql.SetChangePolicyParams{
		TtlSeconds: ttl, ChannelIds: pgUUIDList(p.NotifyChannelIDs),
		AccountID: mustPgUUID(accountID), ProjectID: mustPgUUID(projectID), Slug: slug,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return EnvironmentChangePolicy{}, ErrNotFound
	}
	if err != nil {
		return EnvironmentChangePolicy{}, fmt.Errorf("state: set held change policy: %w", err)
	}
	return environmentChangePolicyFromRow(row.ChangeTtlSeconds, row.ChangeNotifyChannelIds), nil
}

// ClaimExpiredEnvironmentChanges claims expired, unannounced changes.
func (s *PgStore) ClaimExpiredEnvironmentChanges(ctx context.Context, now time.Time, limit int) ([]EnvironmentChange, error) {
	rows, err := envsql.New().ClaimExpiredChanges(ctx, s.pool, envsql.ClaimExpiredChangesParams{
		Now: pgTime(now.UTC()), NotBefore: pgTime(now.UTC().Add(-api.ProtectedChangeExpiryNoticeWindow)), RowLimit: int32(clampEnvironmentChangeLimit(limit)), //nolint:gosec // clamped to EnvironmentChangeListMax
	})
	if err != nil {
		return nil, fmt.Errorf("state: claim expired held changes: %w", err)
	}
	out := make([]EnvironmentChange, 0, len(rows))
	for _, r := range rows {
		out = append(out, environmentChangeFromRow(r))
	}
	return out, nil
}

var (
	_ EnvironmentChangeStore = (*PgStore)(nil)
	_ EnvironmentChangeStore = (*MemStore)(nil)
)

type deploymentHoldKey struct{}

type deploymentHoldIntent struct {
	change EnvironmentChange
	result *DeploymentHoldResult
}

// DeploymentHoldResult is populated once the deployment and its held change
// commit.
type DeploymentHoldResult struct {
	Created    EnvironmentChange
	Superseded []string
}

// ContextWithDeploymentHold records a held change in the deployment creation
// transaction: the release is staged without traffic and its change pending.
// The caller fills every field but ID, DeploymentID, State and the decision.
func ContextWithDeploymentHold(ctx context.Context, change EnvironmentChange) (context.Context, *DeploymentHoldResult) {
	result := &DeploymentHoldResult{}
	return context.WithValue(ctx, deploymentHoldKey{}, deploymentHoldIntent{change: change, result: result}), result
}

// deploymentHoldForCreate returns the hold to record with d, after checking
// that the release is staged without traffic.
func deploymentHoldForCreate(ctx context.Context, d Deployment) (deploymentHoldIntent, error) {
	intent, ok := ctx.Value(deploymentHoldKey{}).(deploymentHoldIntent)
	if !ok {
		return deploymentHoldIntent{}, nil
	}
	c := intent.change
	if c.AppID != d.AppID || d.TrafficPercent != 0 || !d.TrafficPercentExplicit || d.CanaryTotalSteps != 0 {
		return deploymentHoldIntent{}, ErrInvalidArgument
	}
	if err := validateEnvironmentChange(c); err != nil {
		return deploymentHoldIntent{}, err
	}
	return intent, nil
}

func validateEnvironmentChange(c EnvironmentChange) error {
	ids := []string{c.AccountID, c.ProjectID, c.EnvironmentID}
	if c.AppID != "" || !c.Kind.IsRequest() {
		ids = append(ids, c.AppID)
	}
	for _, id := range ids {
		if _, err := uuid.Parse(id); err != nil {
			return ErrInvalidArgument
		}
	}
	if c.RequestedByAccountID != "" {
		if _, err := uuid.Parse(c.RequestedByAccountID); err != nil {
			return ErrInvalidArgument
		}
	}
	principal := strings.TrimSpace(c.RequestedByPrincipal)
	if principal == "" || len(principal) > api.ProtectedChangePrincipalMax || c.ExpiresAt.IsZero() ||
		(len(c.Summary) != 0 && !json.Valid(c.Summary)) {
		return ErrInvalidArgument
	}
	return nil
}

func validateEnvironmentChangeDecision(d EnvironmentChangeDecision) error {
	if _, err := uuid.Parse(d.ID); err != nil {
		return ErrNotFound
	}
	if d.DecidedByAccountID != "" {
		if _, err := uuid.Parse(d.DecidedByAccountID); err != nil {
			return ErrInvalidArgument
		}
	}
	if p := strings.TrimSpace(d.DecidedByPrincipal); p == "" || len(p) > api.ProtectedChangePrincipalMax || len(d.Comment) > api.ProtectedChangeCommentMax || d.Now.IsZero() {
		return ErrInvalidArgument
	}
	return nil
}

// newHeldChange stamps the stored fields of a hold about to be inserted.
func newHeldChange(c EnvironmentChange, deploymentID string, now time.Time) EnvironmentChange {
	c.ID = uuid.NewString()
	c.Kind = EnvironmentChangeDeploy
	c.DeploymentID = deploymentID
	c.State = EnvironmentChangePending
	c.DecidedByAccountID, c.DecidedByPrincipal, c.DecisionComment, c.DecidedAt = "", "", "", nil
	c.RequestedByPrincipal = strings.TrimSpace(c.RequestedByPrincipal)
	c.CreatedAt = now.UTC()
	c.ExpiresAt = c.ExpiresAt.UTC()
	if len(c.Summary) == 0 {
		c.Summary = json.RawMessage(`{}`)
	}
	return c
}

// holdDeploymentTx records a held deploy, superseding the app's older
// pending deploys in the same environment.
func holdDeploymentTx(ctx context.Context, tx pgx.Tx, intent deploymentHoldIntent, deploymentID string) (DeploymentHoldResult, error) {
	q := envsql.New()
	now := time.Now().UTC()
	c := newHeldChange(intent.change, deploymentID, now)
	if !c.ExpiresAt.After(now) {
		return DeploymentHoldResult{}, ErrInvalidArgument
	}
	superseded, err := q.SupersedePendingDeploys(ctx, tx, envsql.SupersedePendingDeploysParams{
		Now: pgTime(now), AppID: mustPgUUID(c.AppID), EnvironmentID: mustPgUUID(c.EnvironmentID),
	})
	if err != nil {
		return DeploymentHoldResult{}, fmt.Errorf("state: supersede held deploys: %w", err)
	}
	row, err := q.InsertChange(ctx, tx, envsql.InsertChangeParams{
		ID: mustPgUUID(c.ID), AccountID: mustPgUUID(c.AccountID), ProjectID: mustPgUUID(c.ProjectID),
		EnvironmentID: mustPgUUID(c.EnvironmentID), Kind: string(c.Kind), AppID: mustPgUUID(c.AppID),
		DeploymentID: mustPgUUID(deploymentID), Summary: c.Summary,
		RequestedByAccountID: pgUUIDOrNull(c.RequestedByAccountID), RequestedByPrincipal: c.RequestedByPrincipal,
		ExpiresAt: pgTime(c.ExpiresAt), CreatedAt: pgTime(now),
	})
	if err != nil {
		return DeploymentHoldResult{}, fmt.Errorf("state: record held deploy: %w", err)
	}
	return DeploymentHoldResult{Created: environmentChangeFromRow(row), Superseded: pgUUIDStrings(superseded)}, nil
}

func environmentChangeFromRow(r envsql.EnvironmentChange) EnvironmentChange {
	return EnvironmentChange{
		ID: pgUUIDString(r.ID), AccountID: pgUUIDString(r.AccountID), ProjectID: pgUUIDString(r.ProjectID),
		EnvironmentID: pgUUIDString(r.EnvironmentID), Kind: EnvironmentChangeKind(r.Kind),
		AppID: pgUUIDString(r.AppID), DeploymentID: pgUUIDString(r.DeploymentID),
		RollbackDeploymentID: pgUUIDString(r.RollbackDeploymentID), RequestFingerprint: r.RequestFingerprint,
		AppliedAt: pgTimeUTCPtr(r.AppliedAt), Summary: json.RawMessage(r.Summary),
		RequestedByAccountID: pgUUIDString(r.RequestedByAccountID), RequestedByPrincipal: r.RequestedByPrincipal,
		State: EnvironmentChangeState(r.State), DecidedByAccountID: pgUUIDString(r.DecidedByAccountID),
		DecidedByPrincipal: r.DecidedByPrincipal, DecisionComment: r.DecisionComment,
		ExpiresAt: r.ExpiresAt.Time.UTC(), CreatedAt: r.CreatedAt.Time.UTC(), DecidedAt: pgTimeUTCPtr(r.DecidedAt),
	}
}

func pgTimeUTCPtr(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	v := t.Time.UTC()
	return &v
}

// EnvironmentChange reads one held change.
func (s *PgStore) EnvironmentChange(ctx context.Context, id string) (EnvironmentChange, error) {
	if _, err := uuid.Parse(id); err != nil {
		return EnvironmentChange{}, ErrNotFound
	}
	row, err := envsql.New().ChangeByID(ctx, s.pool, mustPgUUID(id))
	if errors.Is(err, pgx.ErrNoRows) {
		return EnvironmentChange{}, ErrNotFound
	}
	if err != nil {
		return EnvironmentChange{}, fmt.Errorf("state: read held change: %w", err)
	}
	return environmentChangeFromRow(row), nil
}

// ListEnvironmentChanges lists an environment's held changes, newest first.
func (s *PgStore) ListEnvironmentChanges(ctx context.Context, environmentID string, limit int) ([]EnvironmentChange, error) {
	if _, err := uuid.Parse(environmentID); err != nil {
		return nil, ErrInvalidArgument
	}
	rows, err := envsql.New().ListChanges(ctx, s.pool, envsql.ListChangesParams{
		EnvironmentID: mustPgUUID(environmentID), RowLimit: int32(clampEnvironmentChangeLimit(limit)), //nolint:gosec // clamped to EnvironmentChangeListMax
	})
	if err != nil {
		return nil, fmt.Errorf("state: list held changes: %w", err)
	}
	out := make([]EnvironmentChange, 0, len(rows))
	for _, r := range rows {
		out = append(out, environmentChangeFromRow(r))
	}
	return out, nil
}

func clampEnvironmentChangeLimit(limit int) int {
	if limit <= 0 || limit > EnvironmentChangeListMax {
		return EnvironmentChangeListMax
	}
	return limit
}

// DecideEnvironmentChange approves or rejects a pending change that has not
// expired.
func (s *PgStore) DecideEnvironmentChange(ctx context.Context, d EnvironmentChangeDecision) (EnvironmentChange, error) {
	if err := validateEnvironmentChangeDecision(d); err != nil {
		return EnvironmentChange{}, err
	}
	row, err := envsql.New().DecideChange(ctx, s.pool, envsql.DecideChangeParams{
		State: string(decisionState(d)), DecidedByAccountID: pgUUIDOrNull(d.DecidedByAccountID),
		DecidedByPrincipal: strings.TrimSpace(d.DecidedByPrincipal), DecisionComment: d.Comment,
		Now: pgTime(d.Now), ID: mustPgUUID(d.ID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		if _, readErr := s.EnvironmentChange(ctx, d.ID); readErr != nil {
			return EnvironmentChange{}, readErr
		}
		return EnvironmentChange{}, ErrEnvironmentChangeNotPending
	}
	if err != nil {
		return EnvironmentChange{}, fmt.Errorf("state: decide held change: %w", err)
	}
	return environmentChangeFromRow(row), nil
}

func decisionState(d EnvironmentChangeDecision) EnvironmentChangeState {
	if d.Approve {
		return EnvironmentChangeApproved
	}
	return EnvironmentChangeRejected
}

// EnvironmentChangeForDeployment returns the latest change recorded for a
// staged release, in any state.
func (s *PgStore) EnvironmentChangeForDeployment(ctx context.Context, deploymentID string) (EnvironmentChange, error) {
	if _, err := uuid.Parse(deploymentID); err != nil {
		return EnvironmentChange{}, ErrNotFound
	}
	row, err := envsql.New().ChangeForDeployment(ctx, s.pool, mustPgUUID(deploymentID))
	if errors.Is(err, pgx.ErrNoRows) {
		return EnvironmentChange{}, ErrNotFound
	}
	if err != nil {
		return EnvironmentChange{}, fmt.Errorf("state: read held change for release: %w", err)
	}
	return environmentChangeFromRow(row), nil
}
