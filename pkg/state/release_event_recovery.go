package state

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/eventcontract"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type ReleaseEventRecoveryStore interface {
	PreviewReleaseEventRecovery(context.Context, string, string, string, api.ReleaseEventRecoveryPreviewOptions) (api.ReleaseEventRecoveryPreview, error)
	ApplyReleaseEventRecovery(context.Context, string, string, string, string) (api.EventReplayBackfillJobResponse, error)
}

var (
	ErrReleaseEventRecoveryQuery   = errors.New("invalid release event recovery request")
	ErrReleaseEventRecoveryWindow  = errors.New("no recorded rollback to the serving predecessor's subscription set")
	ErrReleaseEventRecoveryChanged = errors.New("the release, subscription, or selected receipts changed; preview event recovery again")
)

const releaseEventRecoveryTokenMax = 4096

type releaseEventRecoveryToken struct {
	Window       string     `json:"window"`
	Subscription string     `json:"sub"`
	Revision     string     `json:"rev"`
	AfterAt      *time.Time `json:"at,omitempty"`
	AfterID      int64      `json:"after,omitempty"`
	Selected     []int64    `json:"ids,omitempty"`
}

func (t releaseEventRecoveryToken) encode() string {
	data, _ := json.Marshal(t)
	return "rer1." + base64.RawURLEncoding.EncodeToString(data)
}

func decodeReleaseEventRecoveryToken(token string) (releaseEventRecoveryToken, error) {
	var decoded releaseEventRecoveryToken
	if len(token) <= 5 || len(token) > releaseEventRecoveryTokenMax || token[:5] != "rer1." {
		return decoded, ErrReleaseEventRecoveryQuery
	}
	bytes, err := base64.RawURLEncoding.DecodeString(token[5:])
	if err != nil || json.Unmarshal(bytes, &decoded) != nil {
		return decoded, ErrReleaseEventRecoveryQuery
	}
	return decoded, nil
}

func (t releaseEventRecoveryToken) matches(window sqlc.ReleaseEventRecoveryWindowRow, sub EventSubscription) bool {
	return t.Window == uuidFromPgtype(window.ID).String() &&
		t.Subscription == sub.ID && t.Revision == eventReplayPreviewRevision(sub)
}

type releaseEventRecoveryScope struct {
	account, app, deployment pgtype.UUID
}

func newReleaseEventRecoveryScope(account, app, deployment string) (releaseEventRecoveryScope, error) {
	for _, id := range []string{account, app, deployment} {
		if _, err := uuid.Parse(id); err != nil {
			return releaseEventRecoveryScope{}, ErrReleaseEventRecoveryQuery
		}
	}
	return releaseEventRecoveryScope{mustPgUUID(account), mustPgUUID(app), mustPgUUID(deployment)}, nil
}

func (r releaseEventRecoveryScope) load(ctx context.Context, tx pgx.Tx) (sqlc.ReleaseEventRecoveryWindowRow, []EventSubscription, error) {
	q := sqlc.New()
	if _, err := q.LockCanaryRouteGateApp(ctx, tx, uuidFromPgtype(r.app).String()); err != nil {
		return sqlc.ReleaseEventRecoveryWindowRow{}, nil, mapErr(err)
	}
	window, err := q.ReleaseEventRecoveryWindow(ctx, tx, sqlc.ReleaseEventRecoveryWindowParams{
		AccountID: r.account, AppID: r.app, DeploymentID: r.deployment,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return window, nil, ErrReleaseEventRecoveryWindow
	}
	if err != nil {
		return window, nil, err
	}
	rows, err := q.ReleaseEventRecoveryTargets(ctx, tx, sqlc.ReleaseEventRecoveryTargetsParams{
		AccountID: r.account, AppID: r.app, Ids: window.DeclaredSubscriptionIds, RestoredAt: window.ClosedAt,
	})
	if err != nil {
		return window, nil, err
	}
	targets := make([]EventSubscription, 0, len(rows))
	for _, row := range rows {
		if !row.WorkBound {
			targets = append(targets, EventSubscription{
				ID: uuidFromPgtype(row.ID).String(), AccountID: uuidFromPgtype(row.AccountID).String(), AppID: uuidFromPgtype(row.AppID).String(),
				Source: row.Source, Type: row.Type, Filter: row.Filter, Enabled: true, SchemaVersions: row.SchemaVersions,
				RoutingRetryPolicy:         decodeEventRoutingRetryPolicy(row.RoutingRetryPolicy),
				AcknowledgmentLeaseSeconds: int(row.AcknowledgmentLeaseSeconds), CreatedAt: row.CreatedAt.Time, UpdatedAt: row.UpdatedAt.Time,
			})
		}
	}
	return window, targets, nil
}

func releaseEventRecoveryTarget(targets []EventSubscription, requested string) (EventSubscription, error) {
	if requested == "" {
		if len(targets) == 1 {
			return targets[0], nil
		}
		return EventSubscription{}, nil
	}
	id, err := uuid.Parse(requested)
	if err != nil {
		return EventSubscription{}, ErrReleaseEventRecoveryQuery
	}
	for _, sub := range targets {
		if sub.ID == id.String() {
			return sub, nil
		}
	}
	return EventSubscription{}, ErrReleaseEventRecoveryChanged
}

func releaseEventRecoveryRecipient(sub EventSubscription) PublishedEventRecipient {
	return PublishedEventRecipient{
		ID: sub.ID, AccountID: sub.AccountID, AppID: sub.AppID, Source: sub.Source, Type: sub.Type, Filter: sub.Filter,
		SchemaVersions: sub.SchemaVersions, WorkSnapshotCaptured: true, RoutingRetryPolicy: sub.RoutingRetryPolicy,
		AcknowledgmentLeaseSeconds: sub.AcknowledgmentLeaseSeconds,
	}
}

func releaseEventRecoveryMatch(recipient PublishedEventRecipient, event eventcontract.Envelope) (bool, error) {
	matcher := eventcontract.Subscription{
		ID: recipient.ID, AccountID: recipient.AccountID, Source: recipient.Source, Type: recipient.Type,
		Filter: recipient.Filter, SchemaVersions: recipient.SchemaVersions,
	}
	return matcher.Match(event)
}

func releaseEventRecoverySkip(row sqlc.ReleaseEventRecoveryCandidatesRow, target PublishedEventRecipient, now time.Time) string {
	event, err := decodeRetainedEvent(retainedEventCandidate{payload: row.Payload, acceptedAt: row.CreatedAt.Time}, target.AccountID)
	if err != nil || event.Source != row.Source || event.ID != row.EventID || event.Type != row.EventType {
		return "unverified"
	}
	if event.PlatformTenantID != "" || event.EnvironmentID != "" {
		return "unverified"
	}
	matched, err := releaseEventRecoveryMatch(target, event)
	if err != nil {
		return "unverified"
	}
	if !matched {
		return "filtered"
	}
	var captured []PublishedEventRecipient
	if row.RecipientSnapshot == nil || json.Unmarshal(row.RecipientSnapshot, &captured) != nil || captured == nil ||
		!eventReplayBackfillSnapshotSupported(captured) {
		return "unverified"
	}
	for _, recipient := range captured {
		if !sameMemUUID(recipient.AppID, target.AppID) {
			continue
		}
		if recipient.ID == target.ID {
			return "already_captured"
		}
		if recipient.ObjectNotification != nil {
			return "unverified"
		}
		matched, err := releaseEventRecoveryMatch(recipient, event)
		if err != nil {
			return "unverified"
		}
		if matched {
			return "already_captured"
		}
	}
	if row.RecipientExists {
		return "already_recovered"
	}
	if row.State != "delivered" {
		return "unsettled"
	}
	if EventDeliveryExpired(target, row.CreatedAt.Time, PublishedEventRecipientProgress{}, now) {
		return "expired"
	}
	return ""
}

func releaseEventRecoveryRows(ctx context.Context, tx pgx.Tx, scope releaseEventRecoveryScope, window sqlc.ReleaseEventRecoveryWindowRow, token releaseEventRecoveryToken, limit int) ([]sqlc.ReleaseEventRecoveryCandidatesRow, error) {
	after := window.OpenedAt
	if token.AfterAt != nil {
		after = pgtypeFromTime(*token.AfterAt)
	}
	ids := token.Selected
	if ids == nil {
		ids = []int64{}
	}
	return sqlc.New().ReleaseEventRecoveryCandidates(ctx, tx, sqlc.ReleaseEventRecoveryCandidatesParams{
		AccountID: scope.account, AppID: scope.app, SubscriptionID: token.Subscription,
		FromAt: window.OpenedAt, UntilAt: window.ClosedAt, AfterAt: after, AfterID: token.AfterID,
		Ids: ids, PageLimit: int32(limit),
	})
}

func (s *PgStore) PreviewReleaseEventRecovery(ctx context.Context, account, app, deployment string, opts api.ReleaseEventRecoveryPreviewOptions) (out api.ReleaseEventRecoveryPreview, err error) {
	scope, err := newReleaseEventRecoveryScope(account, app, deployment)
	if err != nil || opts.Limit < 0 || opts.Limit > api.EventReplayPreviewPageMax {
		return out, ErrReleaseEventRecoveryQuery
	}
	if opts.Limit == 0 {
		opts.Limit = api.EventReplayPreviewPageDefault
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	window, targets, err := scope.load(ctx, tx)
	if err != nil {
		return out, err
	}
	now := time.Now().UTC()
	retention, err := eventSettledRetention(ctx, sqlc.New(), tx, account)
	if err != nil {
		return out, err
	}
	earliest, err := sqlc.New().EventReplayPreviewEarliestRetained(ctx, tx, scope.account)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	out = api.ReleaseEventRecoveryPreview{
		DeploymentID: deployment, RestoredDeploymentID: uuidFromPgtype(window.RestoredDeploymentID).String(),
		CutoverAt: window.OpenedAt.Time, RollbackAt: window.ClosedAt.Time,
		RetentionGap: !earliest.Valid || earliest.Time.After(window.OpenedAt.Time) || window.OpenedAt.Time.Before(now.Add(-retention)),
		Targets:      []api.ReleaseEventRecoveryTarget{}, Receipts: []api.ReleaseEventRecoveryReceipt{}, Skipped: map[string]int{},
	}
	if earliest.Valid {
		out.EarliestRetainedAt = &earliest.Time
	}
	for _, sub := range targets {
		out.Targets = append(out.Targets, api.ReleaseEventRecoveryTarget{SubscriptionID: sub.ID, Source: sub.Source, Type: sub.Type})
	}
	sub, err := releaseEventRecoveryTarget(targets, opts.SubscriptionID)
	if err != nil {
		return out, err
	}
	if sub.ID == "" {
		if opts.After != "" {
			return out, ErrReleaseEventRecoveryQuery
		}
		return out, nil
	}
	out.SubscriptionID = sub.ID
	return scanReleaseEventRecovery(ctx, tx, scope, window, sub, opts, now, out)
}

func scanReleaseEventRecovery(ctx context.Context, tx pgx.Tx, scope releaseEventRecoveryScope, window sqlc.ReleaseEventRecoveryWindowRow, sub EventSubscription, opts api.ReleaseEventRecoveryPreviewOptions, now time.Time, out api.ReleaseEventRecoveryPreview) (api.ReleaseEventRecoveryPreview, error) {
	token := releaseEventRecoveryToken{Window: uuidFromPgtype(window.ID).String(), Subscription: sub.ID, Revision: eventReplayPreviewRevision(sub)}
	cursor := token
	if opts.After != "" {
		var err error
		cursor, err = decodeReleaseEventRecoveryToken(opts.After)
		if err != nil || cursor.AfterAt == nil || cursor.AfterID <= 0 || len(cursor.Selected) != 0 {
			return out, ErrReleaseEventRecoveryQuery
		}
		if !cursor.matches(window, sub) || cursor.AfterAt.Before(window.OpenedAt.Time) || !cursor.AfterAt.Before(window.ClosedAt.Time) {
			return out, ErrReleaseEventRecoveryChanged
		}
	}
	rows, err := releaseEventRecoveryRows(ctx, tx, scope, window, cursor, opts.Limit+1)
	if err != nil {
		return out, err
	}
	target := releaseEventRecoveryRecipient(sub)
	for _, row := range rows[:min(len(rows), opts.Limit)] {
		out.ExaminedCount++
		if reason := releaseEventRecoverySkip(row, target, now); reason != "" {
			out.Skipped[reason]++
			continue
		}
		out.Receipts = append(out.Receipts, api.ReleaseEventRecoveryReceipt{
			EventSource: row.Source, EventID: row.EventID, AcceptedAt: row.CreatedAt.Time, ReceiptURL: api.EventReceiptURL(row.Source, row.EventID),
		})
		token.Selected = append(token.Selected, row.ID)
	}
	if len(rows) > opts.Limit {
		last := rows[opts.Limit-1]
		cursor.AfterAt, cursor.AfterID = &last.CreatedAt.Time, last.ID
		out.NextCursor = cursor.encode()
	}
	if len(token.Selected) > 0 {
		out.Selection = token.encode()
	}
	return out, nil
}

func (s *PgStore) ApplyReleaseEventRecovery(ctx context.Context, account, app, deployment, selection string) (api.EventReplayBackfillJobResponse, error) {
	var out api.EventReplayBackfillJobResponse
	scope, err := newReleaseEventRecoveryScope(account, app, deployment)
	if err != nil {
		return out, err
	}
	token, err := decodeReleaseEventRecoveryToken(selection)
	if err != nil || token.AfterAt != nil || token.AfterID != 0 || len(token.Selected) == 0 || len(token.Selected) > api.EventReplayPreviewPageMax {
		return out, ErrReleaseEventRecoveryQuery
	}
	slices.Sort(token.Selected)
	if token.Selected[0] <= 0 || len(slices.Compact(token.Selected)) != len(token.Selected) {
		return out, ErrReleaseEventRecoveryQuery
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	// Both receipt and handler recovery take the account-range lock before
	// the app row so concurrent approvals cannot deadlock.
	if err := sqlc.New().EventReplayBackfillLockAccountRange(ctx, tx, scope.account); err != nil {
		return out, err
	}
	window, targets, err := scope.load(ctx, tx)
	if err != nil {
		return out, err
	}
	sub, err := releaseEventRecoveryTarget(targets, token.Subscription)
	if err != nil || sub.ID == "" || !token.matches(window, sub) {
		return out, ErrReleaseEventRecoveryChanged
	}
	out, err = createReleaseRecoveryJob(ctx, tx, scope, window, sub, token, time.Now().UTC())
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}

func createReleaseRecoveryJob(ctx context.Context, tx pgx.Tx, scope releaseEventRecoveryScope, window sqlc.ReleaseEventRecoveryWindowRow, sub EventSubscription, token releaseEventRecoveryToken, now time.Time) (api.EventReplayBackfillJobResponse, error) {
	var out api.EventReplayBackfillJobResponse
	q := sqlc.New()
	if err := q.LockReleaseEventRecoveryReceipts(ctx, tx, sqlc.LockReleaseEventRecoveryReceiptsParams{AccountID: scope.account, Ids: token.Selected}); err != nil {
		return out, err
	}
	rows, err := releaseEventRecoveryRows(ctx, tx, scope, window, token, len(token.Selected))
	if err != nil {
		return out, err
	}
	if len(rows) != len(token.Selected) {
		return out, ErrReleaseEventRecoveryChanged
	}
	target := releaseEventRecoveryRecipient(sub)
	for _, row := range rows {
		if releaseEventRecoverySkip(row, target, now) != "" {
			return out, ErrReleaseEventRecoveryChanged
		}
	}
	active, err := q.EventReplayBackfillActiveJobCount(ctx, tx, scope.account)
	if err != nil {
		return out, err
	}
	if active >= api.EventReplayBackfillActiveJobsMax {
		return out, ErrEventReplayBackfillQuota
	}
	recipient, err := json.Marshal(target)
	if err != nil {
		return out, err
	}
	earliest, err := q.EventReplayPreviewEarliestRetained(ctx, tx, scope.account)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	jobID, err := q.EventReplayBackfillCreate(ctx, tx, sqlc.EventReplayBackfillCreateParams{
		AccountID: scope.account, AppID: scope.app, SubscriptionID: mustPgUUID(target.ID), SubscriptionRevision: token.Revision,
		Recipient: recipient, ConsumerKind: "application", FromAt: window.OpenedAt, UntilAt: window.ClosedAt,
		CutoffAt: window.ClosedAt, CursorAt: window.ClosedAt, EarliestRetainedAt: earliest,
		ReleaseEventWindowID: window.ID,
	})
	if isUniqueViolation(err) {
		return out, ErrEventReplayBackfillQuota
	}
	if err != nil {
		return out, fmt.Errorf("create selected release event replay: %w", err)
	}
	if err := stageReleaseRecoveryJob(ctx, q, tx, jobID, scope.account, window, target, rows, now); err != nil {
		return out, err
	}
	return getEventReplayBackfill(ctx, q, tx, target.AccountID, uuidFromPgtype(jobID).String())
}

func stageReleaseRecoveryJob(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, jobID, accountID pgtype.UUID, window sqlc.ReleaseEventRecoveryWindowRow, target PublishedEventRecipient, rows []sqlc.ReleaseEventRecoveryCandidatesRow, now time.Time) error {
	job := sqlc.EventReplayJob{ID: jobID, AccountID: accountID}
	for _, row := range rows {
		candidate := sqlc.EventReplayBackfillCandidatesRow{
			ID: row.ID, CreatedAt: row.CreatedAt, Source: row.Source, EventID: row.EventID, EventType: row.EventType, SchemaVersion: row.SchemaVersion,
		}
		if err := stageEventReplayBackfillRecipient(ctx, q, tx, job, target, candidate, now); err != nil {
			return err
		}
	}
	return finishReleaseRecoveryStaging(ctx, q, tx, jobID, window.ClosedAt, len(rows))
}

func finishReleaseRecoveryStaging(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, jobID pgtype.UUID, cutoff pgtype.Timestamptz, count int) error {
	if err := q.EventReplayBackfillAdvance(ctx, tx, sqlc.EventReplayBackfillAdvanceParams{
		JobID: jobID, CursorAt: cutoff, ScannedDelta: int64(count), MatchedDelta: int64(count),
	}); err != nil {
		return err
	}
	return q.EventReplayBackfillMarkScanned(ctx, tx, jobID)
}
