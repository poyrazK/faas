package state

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/eventcontract"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

var ErrRoutingIncidentRecoveryNotRestored = errors.New("recovery requires a restored incident and its tested production route")

type ReleaseEventRoutingRecoveryStore interface {
	ReleaseEventRoutingRecoverySubscriber(ctx context.Context, account, app, deployment, incident string) (string, error)
	PreviewReleaseEventRoutingRecovery(ctx context.Context, account, app, deployment, incident, after string) (api.ReleaseEventRoutingRecoveryPreview, error)
	ReadReleaseEventRoutingRecoveryStatus(ctx context.Context, account, app, deployment, incident string, options api.ReleaseEventRoutingRecoveryStatusOptions) (api.ReleaseEventRoutingRecoveryStatus, error)
	RetryReleaseEventRoutingRecoveryItem(ctx context.Context, account, app, deployment, incident string, request api.ReleaseEventRoutingRecoveryRetryRequest, authorization RoutingRecoveryRetryAuthorization) (api.EventReplayBackfillRetryResponse, error)
	DeferReleaseEventRoutingRecoveryRetry(ctx context.Context, account, app, deployment, incident string, request api.ReleaseEventRoutingRecoveryRetryRequest, authorization RoutingRecoveryRetryAuthorization) (api.EventReplayBackfillRetryResponse, error)
	CreateReleaseEventRoutingRetryBatch(ctx context.Context, account, app, deployment, incident string, request api.ReleaseEventRoutingRetryBatchRequest, authorization RoutingRecoveryRetryAuthorization) (api.ReleaseEventRoutingRetryBatch, bool, error)
	ListReleaseEventRoutingRetryBatches(ctx context.Context, account, app, deployment, incident, after string) (api.ReleaseEventRoutingRetryBatchPage, error)
	ReadReleaseEventRoutingRetryBatch(ctx context.Context, account, app, deployment, incident, batch string) (api.ReleaseEventRoutingRetryBatch, error)
	CancelReleaseEventRoutingRetryBatch(ctx context.Context, account, app, deployment, incident, batch string, authorization RoutingRecoveryRetryAuthorization) (api.ReleaseEventRoutingRetryBatch, bool, error)
	RetryReleaseEventRoutingBatchHandler(ctx context.Context, account, app, deployment, incident, batch string, request api.ReleaseEventRoutingRetryBatchHandlerRequest, authorization RoutingRecoveryRetryAuthorization) (api.ReleaseEventRoutingRetryBatch, bool, error)
	CreateReleaseEventRoutingHandlerRetrySelection(ctx context.Context, account, app, deployment, incident, batch string, request api.ReleaseEventRoutingHandlerRetrySelectionRequest, authorization RoutingRecoveryRetryAuthorization) (api.ReleaseEventRoutingHandlerRetrySelection, bool, error)
	ListReleaseEventRoutingHandlerRetrySelections(ctx context.Context, account, app, deployment, incident, batch, after string) (api.ReleaseEventRoutingHandlerRetrySelectionPage, error)
	ListReleaseEventRoutingIncidentHandlerRetrySelections(ctx context.Context, account, app, deployment, incident, filter, after string) (api.ReleaseEventRoutingHandlerRetrySelectionPage, error)
	ReadReleaseEventRoutingHandlerRetrySelection(ctx context.Context, account, app, deployment, incident, batch, selection string) (api.ReleaseEventRoutingHandlerRetrySelection, error)
	PreviewReleaseEventRoutingHandlerFollowup(ctx context.Context, account, app, deployment, incident, batch, selection string) (api.ReleaseEventRoutingHandlerFollowupPreview, error)
	CreateReleaseEventRoutingHandlerFollowup(ctx context.Context, account, app, deployment, incident, batch, selection string, request api.ReleaseEventRoutingHandlerFollowupRequest, authorization RoutingRecoveryRetryAuthorization) (api.ReleaseEventRoutingHandlerRetrySelection, bool, error)
	CancelReleaseEventRoutingHandlerRetrySelection(ctx context.Context, account, app, deployment, incident, batch, selection string, authorization RoutingRecoveryRetryAuthorization) (api.ReleaseEventRoutingHandlerRetrySelection, bool, error)
	RecheckReleaseEventRoutingReceipt(ctx context.Context, account, app, deployment, incident string, query api.ReleaseEventRoutingReceiptQuery) (api.ReleaseEventRoutingReceiptEvidence, error)
	ApplyReleaseEventRoutingRecovery(ctx context.Context, account, app, deployment, incident, selection string) (api.EventReplayBackfillJobResponse, error)
}

type routingRecoverySelection struct {
	IncidentID     string  `json:"incident_id"`
	SubscriptionID string  `json:"subscription_id"`
	Revision       string  `json:"revision"`
	ReceiptIDs     []int64 `json:"receipt_ids"`
}

func (s routingRecoverySelection) key() string {
	// Revision belongs to validation. An already approved set keeps its
	// original job even when a subsequent preview sees a newer revision.
	s.Revision = ""
	body, _ := json.Marshal(s)
	return fmt.Sprintf("%x", sha256.Sum256(body))
}

func (s routingRecoverySelection) token() string {
	body, _ := json.Marshal(s)
	return base64.RawURLEncoding.EncodeToString(body)
}

func routingRecoveryScopeParams(account, app, deployment, incident string) sqlc.ReadReleaseEventRoutingRecoveryScopeParams {
	return sqlc.ReadReleaseEventRoutingRecoveryScopeParams{
		AccountID: mustPgUUID(account), AppID: mustPgUUID(app), DeploymentID: mustPgUUID(deployment), IncidentID: mustPgUUID(incident),
	}
}

func (s *PgStore) ReleaseEventRoutingRecoverySubscriber(ctx context.Context, account, app, deployment, incident string) (string, error) {
	scope, err := sqlc.New().ReadReleaseEventRoutingRecoveryScope(ctx, s.pool, routingRecoveryScopeParams(account, app, deployment, incident))
	return uuidString(scope.SubscriberAppID), mapErr(err)
}

// Acquire both app and namespace locks before the graph fence. Subscription
// writers may already hold row locks when they advance the graph revision.
func lockRoutingRecoveryScope(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, scope sqlc.ReadReleaseEventRoutingRecoveryScopeRow) error {
	owner, err := q.LockReleaseEventRoutingWatchOwners(ctx, tx, scope.WindowID)
	if err != nil {
		return mapErr(err)
	}
	if owner.AppID != scope.PublisherAppID || owner.AccountID != scope.AccountID {
		return ErrReleaseEventRecoveryChanged
	}
	if _, err := q.EventRoutingLockApp(ctx, tx, sqlc.EventRoutingLockAppParams{
		AppID: scope.SubscriberAppID, AccountID: scope.AccountID,
	}); err != nil {
		return mapErr(err)
	}
	_, err = q.LockReleaseEventRoutingRecoveryFence(ctx, tx, scope.AccountID)
	return mapErr(err)
}

func currentRoutingRecoveryScope(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, params sqlc.ReadReleaseEventRoutingRecoveryScopeParams) (sqlc.ReadReleaseEventRoutingRecoveryScopeRow, error) {
	scope, err := q.ReadReleaseEventRoutingRecoveryScope(ctx, tx, params)
	if err != nil {
		return scope, mapErr(err)
	}
	if !scope.Ready {
		return scope, ErrRoutingIncidentRecoveryNotRestored
	}
	passed, err := evaluateReleaseEventRouting(ctx, tx, q, scope.DeploymentID, scope.AccountID, false)
	if errors.Is(err, ErrReleaseEventHandlerCheckRequired) || (err == nil && !passed) {
		return scope, ErrRoutingIncidentRecoveryNotRestored
	}
	return scope, err
}

type routingRecoveryEvidence struct {
	sqlc.ReadReleaseEventRoutingImpactBaselineRow
	windowStart     time.Time
	start           time.Time
	end             time.Time
	now             time.Time
	coverageReasons []string
}

func readRoutingRecoveryEvidence(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, params sqlc.ReadReleaseEventRoutingRecoveryScopeParams) (routingRecoveryEvidence, error) {
	var out routingRecoveryEvidence
	baseline, err := q.ReadReleaseEventRoutingImpactBaseline(ctx, tx, sqlc.ReadReleaseEventRoutingImpactBaselineParams{
		IncidentID: params.IncidentID, AccountID: params.AccountID, AppID: params.AppID, DeploymentID: params.DeploymentID,
	})
	if err != nil {
		return out, mapErr(err)
	}
	out.ReadReleaseEventRoutingImpactBaselineRow = baseline
	out.windowStart, out.end, out.now = baseline.OpenedAt.Time.UTC(), baseline.WindowEnd.Time.UTC(), baseline.ObservedAt.Time.UTC()
	if baseline.LastHealthyAt.Valid {
		out.windowStart = baseline.LastHealthyAt.Time.UTC()
	} else {
		out.coverageReasons = append(out.coverageReasons, "incident_start_unverified")
	}
	if out.windowStart.Before(baseline.ReleaseOpenedAt.Time) {
		out.windowStart = baseline.ReleaseOpenedAt.Time.UTC()
	}
	if out.end.Before(out.windowStart) {
		out.windowStart = out.end
	}
	out.start = out.windowStart
	retention, err := eventSettledRetention(ctx, q, tx, uuidString(params.AccountID))
	if err != nil {
		return out, err
	}
	if minStart := out.now.Add(-retention); out.start.Before(minStart) {
		out.start = minStart
		out.coverageReasons = append(out.coverageReasons, "receipt_retention")
	}
	return out, nil
}

func routingRecoveryRows(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, scope sqlc.ReadReleaseEventRoutingRecoveryScopeRow,
	evidence routingRecoveryEvidence, selected []int64, cursor routingRecoveryCursor, limit int,
) ([]sqlc.ReadReleaseEventRoutingRecoveryReceiptsRow, error) {
	var beforeID pgtype.Int8
	if cursor.BeforeID > 0 {
		beforeID = pgtype.Int8{Int64: cursor.BeforeID, Valid: true}
	}
	return q.ReadReleaseEventRoutingRecoveryReceipts(ctx, tx, sqlc.ReadReleaseEventRoutingRecoveryReceiptsParams{
		BeforeAt: pgtypeFromTime(cursor.BeforeAt), BeforeID: beforeID,
		AccountID: scope.AccountID, PublisherAppID: scope.PublisherAppID, SubscriberAppID: scope.SubscriberAppID,
		WindowStart: pgtypeFromTime(evidence.start), WindowEnd: pgtypeFromTime(evidence.end), Ids: selected, PageLimit: int32(limit),
	})
}

func routingRecoveryTarget(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, scope sqlc.ReadReleaseEventRoutingRecoveryScopeRow,
	tested []string, event eventcontract.Envelope,
) (EventSubscription, error) {
	var target EventSubscription
	routes, err := q.ReadReleaseEventRoutingMatches(ctx, tx, sqlc.ReadReleaseEventRoutingMatchesParams{
		PublisherID: scope.PublisherAppID, Source: event.Source, EventType: event.Type,
	})
	if err != nil {
		return target, err
	}
	var selected string
	for _, route := range routes {
		predicate := eventcontract.Subscription{ID: uuidString(route.ID), AccountID: uuidString(scope.AccountID),
			Source: route.Source, Type: route.Type, Filter: route.Filter, SchemaVersions: route.SchemaVersions}
		matched, err := predicate.Match(event)
		if err != nil {
			return target, nil //nolint:nilerr // An unreadable matcher makes the route ambiguous.
		}
		if !matched {
			continue
		}
		if selected != "" || route.AppID != scope.SubscriberAppID || route.WorkBound {
			return target, nil
		}
		selected = uuidString(route.ID)
	}
	if selected == "" {
		return target, nil
	}
	row, err := q.EventReplayPreviewTarget(ctx, tx, sqlc.EventReplayPreviewTargetParams{
		AccountID: scope.AccountID, AppID: scope.SubscriberAppID, SubscriptionID: mustPgUUID(selected),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return target, nil
	}
	if err != nil {
		return target, err
	}
	target = eventReplayTargetSubscription(row)
	fingerprint, err := releaseEventSubscriptionFingerprint(api.EventSubscriptionSpec{Source: target.Source, Type: target.Type,
		Filter: target.Filter, SchemaVersions: target.SchemaVersions, RoutingRetryPolicy: target.RoutingRetryPolicy})
	if err != nil || !slices.Contains(tested, fingerprint) || !target.Enabled || row.WorkBound {
		return EventSubscription{}, nil //nolint:nilerr // Unverifiable targets are ineligible for recovery.
	}
	return target, nil
}

func routingRecoveryCandidate(row sqlc.ReadReleaseEventRoutingRecoveryReceiptsRow) sqlc.ReleaseEventRecoveryCandidatesRow {
	return sqlc.ReleaseEventRecoveryCandidatesRow{
		ID: row.ID, CreatedAt: row.CreatedAt, Payload: row.Payload, RecipientSnapshot: row.RecipientSnapshot,
		State: row.State, Source: row.Source, EventID: row.EventID, EventType: row.EventType,
		SchemaVersion: row.SchemaVersion, RecipientExists: row.RecipientExists,
	}
}

type routingRecoveryEligibility struct {
	target     EventSubscription
	failure    sqlc.ReadReleaseEventRoutingFailureProofRow
	unverified bool
}

func eligibleRoutingRecoveryReceipt(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, scope sqlc.ReadReleaseEventRoutingRecoveryScopeRow,
	evidence routingRecoveryEvidence, row sqlc.ReadReleaseEventRoutingRecoveryReceiptsRow,
) (routingRecoveryEligibility, error) {
	var eligible routingRecoveryEligibility
	if !row.FromPublisher || row.State != "delivered" || row.RecipientExists {
		return eligible, nil
	}
	event, err := decodeRetainedEvent(retainedEventCandidate{payload: row.Payload, acceptedAt: row.CreatedAt.Time}, uuidString(scope.AccountID))
	if err != nil || event.PlatformTenantID != "" || event.EnvironmentID != "" || event.ID != row.EventID || event.Source != row.Source || event.Type != row.EventType {
		return eligible, nil //nolint:nilerr // Unverifiable receipts are ineligible for recovery.
	}
	target, err := routingRecoveryTarget(ctx, q, tx, scope, evidence.TestedSubscriptions, event)
	if err != nil || target.ID == "" {
		return eligible, err
	}
	recipient := releaseEventRecoveryRecipient(target)
	switch releaseEventRecoverySkip(routingRecoveryCandidate(row), recipient, evidence.now) {
	case "":
		eligible.target = target
	case "already_captured":
		proof, unverified, err := previewRoutingRecoveryFailure(ctx, q, tx, row, recipient, event, evidence)
		if err != nil {
			return eligible, err
		}
		eligible.unverified = unverified
		if proof.ID > 0 {
			eligible.target, eligible.failure = target, proof
		}
	}
	return eligible, nil
}

func (s *PgStore) PreviewReleaseEventRoutingRecovery(ctx context.Context, account, app, deployment, incident, after string) (api.ReleaseEventRoutingRecoveryPreview, error) {
	ctx, cancel := context.WithTimeout(ctx, api.EventReplayPreviewReadTimeout)
	defer cancel()
	var out api.ReleaseEventRoutingRecoveryPreview
	params := routingRecoveryScopeParams(account, app, deployment, incident)
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := sqlc.New()
	scope, err := currentRoutingRecoveryScope(ctx, q, tx, params)
	if err != nil {
		return out, err
	}
	evidence, err := readRoutingRecoveryEvidence(ctx, q, tx, params)
	if err != nil {
		return out, err
	}
	cursor, err := resumeRoutingRecovery(evidence, after)
	if err != nil {
		return out, err
	}
	evidence.keepRetentionFloor(cursor.RetainedFrom)
	out = api.ReleaseEventRoutingRecoveryPreview{
		IncidentID: uuidString(scope.IncidentID), SubscriberApp: scope.SubscriberSlug,
		SubscriberDeployment: uuidString(scope.SubscriberDeploymentID), Groups: []api.ReleaseEventRoutingRecoveryGroup{},
		WindowStart: evidence.windowStart, WindowEnd: evidence.end, CoverageReasons: evidence.coverageReasons,
		Partial: len(evidence.coverageReasons) > 0,
	}
	upper := evidence.end
	if !cursor.BeforeAt.IsZero() {
		upper = cursor.BeforeAt
	}
	if !evidence.start.Before(evidence.end) || upper.Before(evidence.start) {
		return out, nil
	}
	rows, err := routingRecoveryRows(ctx, q, tx, scope, evidence, []int64{}, cursor, releaseRoutingImpactMaxReceipts+1)
	if err != nil {
		return out, err
	}
	out.ScannedThrough = &upper
	visited, err := collectRoutingRecoveryPage(ctx, q, tx, scope, evidence, rows, &out)
	if err != nil {
		return out, err
	}
	oldest := evidence.start
	if visited < len(rows) {
		last := rows[visited-1]
		oldest = last.CreatedAt.Time.UTC()
		out.NextCursor = encodeRoutingRecoveryCursor(evidence, oldest, last.ID)
	}
	out.ScannedFrom = &oldest
	out.Partial = out.Partial || out.NextCursor != "" || out.UnverifiedCount > 0
	return out, nil
}

func collectRoutingRecoveryPage(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, scope sqlc.ReadReleaseEventRoutingRecoveryScopeRow,
	evidence routingRecoveryEvidence, rows []sqlc.ReadReleaseEventRoutingRecoveryReceiptsRow, out *api.ReleaseEventRoutingRecoveryPreview,
) (int, error) {
	groupIndex := map[string]int{}
	var selections []routingRecoverySelection
	total, visited := 0, 0
	unverified := make(map[int64]bool)
	for _, row := range rows[:min(len(rows), releaseRoutingImpactMaxReceipts)] {
		visited++
		eligible, err := eligibleRoutingRecoveryReceipt(ctx, q, tx, scope, evidence, row)
		if err != nil {
			return 0, err
		}
		if eligible.unverified {
			unverified[row.ID] = true
		}
		target := eligible.target
		if target.ID == "" {
			continue
		}
		total++
		receipt := routingRecoveryReceiptSummary(row, eligible.failure)
		idx, ok := groupIndex[target.ID]
		if !ok {
			idx = len(out.Groups)
			groupIndex[target.ID] = idx
			out.Groups = append(out.Groups, api.ReleaseEventRoutingRecoveryGroup{Target: routingRecoveryTargetSummary(target)})
			selections = append(selections, routingRecoverySelection{IncidentID: out.IncidentID,
				SubscriptionID: target.ID, Revision: eventReplayPreviewRevision(target)})
		}
		out.Groups[idx].Receipts = append(out.Groups[idx].Receipts, receipt)
		selections[idx].ReceiptIDs = append(selections[idx].ReceiptIDs, row.ID)
		if total == api.EventReplayPreviewPageMax {
			break
		}
	}
	for i, selection := range selections {
		out.Groups[i].Selection = selection.token()
	}
	return visited, readRoutingRecoveryPageCoverage(ctx, q, tx, scope.AccountID, evidence, rows[:visited], unverified, out)
}

func (s *PgStore) ApplyReleaseEventRoutingRecovery(ctx context.Context, account, app, deployment, incident, selection string) (api.EventReplayBackfillJobResponse, error) {
	ctx, cancel := context.WithTimeout(ctx, api.EventReplayBackfillRequestTimeout)
	defer cancel()
	var out api.EventReplayBackfillJobResponse
	params := routingRecoveryScopeParams(account, app, deployment, incident)
	var picked routingRecoverySelection
	raw, err := base64.RawURLEncoding.DecodeString(selection)
	if len(selection) > 8<<10 || err != nil || json.Unmarshal(raw, &picked) != nil || mustPgUUID(picked.IncidentID) != params.IncidentID ||
		!params.IncidentID.Valid || !mustPgUUID(picked.SubscriptionID).Valid || len(picked.Revision) != 64 ||
		len(picked.ReceiptIDs) == 0 || len(picked.ReceiptIDs) > api.EventReplayPreviewPageMax {
		return out, ErrReleaseEventRecoveryQuery
	}
	picked.IncidentID = uuidString(params.IncidentID)
	picked.SubscriptionID = uuidString(mustPgUUID(picked.SubscriptionID))
	slices.Sort(picked.ReceiptIDs)
	if picked.ReceiptIDs[0] <= 0 || len(slices.Compact(picked.ReceiptIDs)) != len(picked.ReceiptIDs) {
		return out, ErrReleaseEventRecoveryQuery
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := sqlc.New()
	if _, err := q.ReadReleaseEventRoutingRecoveryScope(ctx, tx, params); err != nil {
		return out, mapErr(err)
	}
	if err := q.EventReplayBackfillLockAccountRange(ctx, tx, params.AccountID); err != nil {
		return out, err
	}
	key := picked.key()
	prior, err := q.ReadReleaseEventRoutingRecoveryApproval(ctx, tx, sqlc.ReadReleaseEventRoutingRecoveryApprovalParams{
		IncidentID: params.IncidentID, SelectionSha256: key,
	})
	if err == nil {
		return getEventReplayBackfill(ctx, q, tx, account, uuidString(prior))
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return out, err
	}
	scope, err := q.ReadReleaseEventRoutingRecoveryScope(ctx, tx, params)
	if err != nil {
		return out, mapErr(err)
	}
	if err := lockRoutingRecoveryScope(ctx, q, tx, scope); err != nil {
		return out, err
	}
	checked, err := currentRoutingRecoveryScope(ctx, q, tx, params)
	if err != nil {
		return out, err
	}
	if checked.SubscriberAppID != scope.SubscriberAppID {
		return out, ErrReleaseEventRecoveryChanged
	}
	if err := q.LockReleaseEventRecoveryReceipts(ctx, tx, sqlc.LockReleaseEventRecoveryReceiptsParams{
		AccountID: params.AccountID, Ids: picked.ReceiptIDs,
	}); err != nil {
		return out, err
	}
	out, err = stageRoutingRecovery(ctx, q, tx, checked, params, picked, key)
	if err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}

func stageRoutingRecovery(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, scope sqlc.ReadReleaseEventRoutingRecoveryScopeRow,
	params sqlc.ReadReleaseEventRoutingRecoveryScopeParams, picked routingRecoverySelection, key string,
) (api.EventReplayBackfillJobResponse, error) {
	var out api.EventReplayBackfillJobResponse
	evidence, err := readRoutingRecoveryEvidence(ctx, q, tx, params)
	if err != nil {
		return out, err
	}
	rows, err := routingRecoveryRows(ctx, q, tx, scope, evidence, picked.ReceiptIDs, routingRecoveryCursor{}, len(picked.ReceiptIDs))
	if err != nil {
		return out, err
	}
	if len(rows) != len(picked.ReceiptIDs) {
		return out, ErrReleaseEventRecoveryChanged
	}
	var target EventSubscription
	failures := make(map[int64]sqlc.ReadReleaseEventRoutingFailureProofRow)
	for _, row := range rows {
		eligible, err := eligibleRoutingRecoveryReceipt(ctx, q, tx, scope, evidence, row)
		if err != nil {
			return out, err
		}
		sub := eligible.target
		if sub.ID == "" || !sameMemUUID(sub.ID, picked.SubscriptionID) || eventReplayPreviewRevision(sub) != picked.Revision {
			return out, ErrReleaseEventRecoveryChanged
		}
		target = sub
		if eligible.failure.ID > 0 {
			failures[row.ID] = eligible.failure
		}
	}
	active, err := q.EventReplayBackfillActiveJobCount(ctx, tx, params.AccountID)
	if err != nil {
		return out, err
	}
	if active >= api.EventReplayBackfillActiveJobsMax {
		return out, ErrEventReplayBackfillQuota
	}
	recipient := releaseEventRecoveryRecipient(target)
	encoded, err := json.Marshal(recipient)
	if err != nil {
		return out, err
	}
	start, end := pgtypeFromTime(evidence.start), pgtypeFromTime(evidence.end)
	jobID, err := q.EventReplayBackfillCreate(ctx, tx, sqlc.EventReplayBackfillCreateParams{
		AccountID: params.AccountID, AppID: scope.SubscriberAppID, SubscriptionID: mustPgUUID(target.ID), SubscriptionRevision: picked.Revision,
		Recipient: encoded, ConsumerKind: "application", FromAt: start, UntilAt: end, CutoffAt: end, CursorAt: end,
		ReleaseEventWindowID: scope.WindowID,
	})
	if err != nil {
		if isUniqueViolation(err) {
			return out, ErrEventReplayBackfillQuota
		}
		return out, err
	}
	if err := q.RecordReleaseEventRoutingRecoveryApproval(ctx, tx, sqlc.RecordReleaseEventRoutingRecoveryApprovalParams{
		JobID: jobID, IncidentID: params.IncidentID, SelectionSha256: key,
	}); err != nil {
		return out, err
	}
	job := sqlc.EventReplayJob{ID: jobID, AccountID: params.AccountID}
	for _, row := range rows {
		if proof, ok := failures[row.ID]; ok {
			if err := stageRoutingRecoveryFailure(ctx, q, tx, jobID, row.ID, recipient, encoded, proof, evidence.now); err != nil {
				return out, err
			}
			continue
		}
		if err := stageEventReplayBackfillRecipient(ctx, q, tx, job, recipient, sqlc.EventReplayBackfillCandidatesRow{
			ID: row.ID, CreatedAt: row.CreatedAt, Source: row.Source, EventID: row.EventID, EventType: row.EventType, SchemaVersion: row.SchemaVersion,
		}, evidence.now); err != nil {
			return out, err
		}
	}
	if err := finishReleaseRecoveryStaging(ctx, q, tx, jobID, end, len(rows)); err != nil {
		return out, err
	}
	return getEventReplayBackfill(ctx, q, tx, uuidString(params.AccountID), uuidString(jobID))
}

func authorizeRoutingRecoveryAdmission(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, jobID pgtype.UUID, receipt *PublishedEventWork, plan *eventAdmissionPlan) error {
	linked, err := q.ReadReleaseEventRoutingRecoveryJobScope(ctx, tx, jobID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	unavailable := admissionError(EventFanoutFailureCodeTargetUnavailable, true, ErrRoutingIncidentRecoveryNotRestored)
	checked, err := lockAndCheckRoutingRecoveryJobScope(ctx, q, tx, linked)
	if errors.Is(err, ErrRoutingIncidentRecoveryNotRestored) {
		return unavailable
	}
	if err != nil {
		return err
	}
	if !plan.matched {
		return unavailable
	}
	if err := checkRoutingRecoveryRoute(ctx, q, tx, checked, linked, receipt, plan.recipient); err != nil {
		if errors.Is(err, ErrRoutingIncidentRecoveryNotRestored) {
			return unavailable
		}
		return err
	}
	var headers map[string]string
	if err := json.Unmarshal(plan.invocation.Headers, &headers); err != nil {
		return err
	}
	headers[api.RevisionHeader] = uuidString(checked.SubscriberDeploymentID)
	plan.invocation.Headers, err = json.Marshal(headers)
	if err != nil {
		return err
	}
	plan.routingRecovery = true
	return q.AuthorizeReleaseEventRoutingRecoveryAdmission(ctx, tx, sqlc.AuthorizeReleaseEventRoutingRecoveryAdmissionParams{
		JobID: jobID, OutboxID: receipt.ID,
	})
}

func lockAndCheckRoutingRecoveryJobScope(ctx context.Context, q *sqlc.Queries, tx pgx.Tx,
	linked sqlc.ReadReleaseEventRoutingRecoveryJobScopeRow,
) (sqlc.ReadReleaseEventRoutingRecoveryScopeRow, error) {
	params := sqlc.ReadReleaseEventRoutingRecoveryScopeParams{
		AccountID: linked.AccountID, AppID: linked.AppID, DeploymentID: linked.DeploymentID, IncidentID: linked.IncidentID,
	}
	scope, err := q.ReadReleaseEventRoutingRecoveryScope(ctx, tx, params)
	if errors.Is(err, pgx.ErrNoRows) {
		return scope, ErrRoutingIncidentRecoveryNotRestored
	}
	if err != nil {
		return scope, err
	}
	if err := lockRoutingRecoveryScope(ctx, q, tx, scope); err != nil {
		if errors.Is(err, ErrNotFound) || errors.Is(err, ErrReleaseEventRecoveryChanged) {
			return scope, ErrRoutingIncidentRecoveryNotRestored
		}
		return scope, err
	}
	checked, err := currentRoutingRecoveryScope(ctx, q, tx, params)
	if errors.Is(err, ErrRoutingIncidentRecoveryNotRestored) || errors.Is(err, ErrNotFound) {
		return checked, ErrRoutingIncidentRecoveryNotRestored
	}
	if err != nil {
		return checked, err
	}
	if checked.SubscriberAppID != scope.SubscriberAppID || checked.SubscriberAppID != linked.SubscriberAppID ||
		checked.AccountID != linked.ReplayAccountID || checked.WindowID != linked.ReleaseEventWindowID {
		return checked, ErrRoutingIncidentRecoveryNotRestored
	}
	return checked, nil
}

func checkRoutingRecoveryRoute(ctx context.Context, q *sqlc.Queries, tx pgx.Tx, checked sqlc.ReadReleaseEventRoutingRecoveryScopeRow,
	linked sqlc.ReadReleaseEventRoutingRecoveryJobScopeRow, receipt *PublishedEventWork, recipient PublishedEventRecipient,
) error {
	params := sqlc.ReadReleaseEventRoutingRecoveryScopeParams{
		AccountID: checked.AccountID, AppID: checked.PublisherAppID, DeploymentID: checked.DeploymentID, IncidentID: checked.IncidentID,
	}
	evidence, err := readRoutingRecoveryEvidence(ctx, q, tx, params)
	if err != nil {
		return err
	}
	event, err := decodeRetainedEvent(retainedEventCandidate{payload: receipt.Payload, acceptedAt: receipt.CreatedAt}, uuidString(linked.ReplayAccountID))
	kind, producer, appStamp := strings.Cut(event.Producer, ":")
	if err != nil || !appStamp || kind != "app" || mustPgUUID(producer) != checked.PublisherAppID || event.PlatformTenantID != "" ||
		receipt.CreatedAt.Before(evidence.start) || !receipt.CreatedAt.Before(evidence.end) ||
		receipt.CreatedAt.Before(linked.FromAt.Time) || !receipt.CreatedAt.Before(linked.CutoffAt.Time) {
		return ErrRoutingIncidentRecoveryNotRestored
	}
	target, err := routingRecoveryTarget(ctx, q, tx, checked, evidence.TestedSubscriptions, event)
	if err != nil {
		return err
	}
	if target.ID == "" || mustPgUUID(target.ID) != linked.SubscriptionID {
		return ErrRoutingIncidentRecoveryNotRestored
	}
	current, err := json.Marshal(releaseEventRecoveryRecipient(target))
	if err != nil {
		return err
	}
	staged, err := json.Marshal(recipient)
	if err != nil {
		return err
	}
	if !jsonEqual(current, staged) {
		return ErrRoutingIncidentRecoveryNotRestored
	}
	return nil
}
