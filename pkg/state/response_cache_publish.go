package state

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	publishdb "github.com/onebox-faas/faas/pkg/state/responsecachepublicationdb"
)

type ResponseCachePublicationRoute struct {
	RuleID        string    `json:"rule_id"`
	Path          string    `json:"path"`
	RuleUpdatedAt time.Time `json:"rule_updated_at"`
}

type CachePublicationBatch struct {
	Members  []CachePublicationBatchMember `json:"members"`
	Recovery bool                          `json:"recovery,omitempty"`
}

type CachePublicationBatchMember struct {
	Path     string          `json:"path"`
	Response json.RawMessage `json:"response"`
}

type ResponseCachePublication struct {
	ID, AppID, RuleID, Host, Path        string
	AllowWake, WokeApp, RetainPrevious   bool
	State, Reason, FailedPath            string
	ExpectedReleaseID, ObservedReleaseID string
	RetryOfReceiptID                     string
	RetryAvailable                       bool
	RestoredFromReceiptID                string
	TargetDeploymentID                   string
	RollbackOperationID                  string
	DeployPlanUpdatedAt                  time.Time
	AdditionalRoutes                     []ResponseCachePublicationRoute
	Revision, BaselineRevision           int64
	CreatedAt, RuleUpdatedAt             time.Time
	FreshUntil, RetainUntil              time.Time
	PublishedAt, LeaseUntil, ConfirmedAt time.Time
	PreparedAt, CutoverAt                time.Time
}

func (p ResponseCachePublication) Routes() []ResponseCachePublicationRoute {
	return append([]ResponseCachePublicationRoute{{
		RuleID: p.RuleID, Path: p.Path, RuleUpdatedAt: p.RuleUpdatedAt,
	}}, p.AdditionalRoutes...)
}

func stateCachePublication(row publishdb.ResponseCachePublication, err error) (ResponseCachePublication, error) {
	if err != nil {
		return ResponseCachePublication{}, mapErr(err)
	}
	var additional []ResponseCachePublicationRoute
	if err := json.Unmarshal(row.AdditionalRoutes, &additional); err != nil {
		return ResponseCachePublication{}, err
	}
	// The queue uses separate states to keep jobs away from older workers.
	status := strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(row.State, "group_"), "verified_"), "deploy_")
	return ResponseCachePublication{
		AdditionalRoutes: additional, FailedPath: row.FailedPath,
		ExpectedReleaseID: row.ExpectedReleaseID, ObservedReleaseID: row.ObservedReleaseID,
		ID: uuidString(row.ID), AppID: uuidString(row.AppID), RuleID: uuidString(row.RuleID),
		Host: row.Host, Path: row.RequestPath, AllowWake: row.AllowWake, WokeApp: row.WokeApp, State: status, Reason: row.Reason,
		Revision: row.Revision.Int64, BaselineRevision: row.BaselineRevision, CreatedAt: row.CreatedAt.Time,
		RuleUpdatedAt: row.RuleUpdatedAt.Time, FreshUntil: row.FreshUntil.Time, RetainUntil: row.RetainUntil.Time,
		PublishedAt: row.PublishedAt.Time, LeaseUntil: row.LeaseUntil.Time, ConfirmedAt: row.ConfirmedAt.Time,
		RestoredFromReceiptID: uuidString(row.RestoredFrom), RetryOfReceiptID: uuidString(row.RetryOf),
		TargetDeploymentID: uuidString(row.TargetDeploymentID), RollbackOperationID: uuidString(row.RollbackOperationID), DeployPlanUpdatedAt: row.DeployPlanUpdatedAt.Time, CutoverAt: row.CutoverAt.Time,
	}, nil
}

func (s *PgStore) CreateResponseCachePublication(ctx context.Context, p ResponseCachePublication) (ResponseCachePublication, error) {
	if p.TargetDeploymentID != "" || p.RollbackOperationID != "" || p.ExpectedReleaseID != "" && !api.ValidCacheRefreshReleaseID(p.ExpectedReleaseID) ||
		p.RetainPrevious && p.ExpectedReleaseID == "" {
		return p, ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return p, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if err := publishdb.New().LockCachePublicationApp(ctx, tx, p.AppID); err != nil {
		return p, err
	}
	p, err = insertResponseCachePublication(ctx, tx, p)
	if err != nil {
		return p, err
	}
	return p, tx.Commit(ctx)
}

func insertResponseCachePublication(ctx context.Context, tx pgx.Tx, p ResponseCachePublication) (ResponseCachePublication, error) {
	appID, appErr := parsePgUUID(p.AppID)
	ruleID, ruleErr := parsePgUUID(p.RuleID)
	if appErr != nil || ruleErr != nil {
		return p, ErrInvalidArgument
	}
	routes := p.Routes()
	if len(routes) > api.CacheRefreshMaxRoutes {
		return p, ErrInvalidArgument
	}
	ids, paths := make([]pgtype.UUID, 0, len(routes)), make([]string, 0, len(routes))
	seenIDs, seenPaths := make(map[pgtype.UUID]bool, len(routes)), make(map[string]bool, len(routes))
	for _, route := range routes {
		id, err := parsePgUUID(route.RuleID)
		if err != nil || seenIDs[id] || seenPaths[route.Path] {
			return p, ErrInvalidArgument
		}
		seenIDs[id], seenPaths[route.Path] = true, true
		ids, paths = append(ids, id), append(paths, route.Path)
	}
	additional, err := json.Marshal(append([]ResponseCachePublicationRoute{}, p.AdditionalRoutes...))
	if err != nil {
		return p, err
	}
	q := publishdb.New()
	if err := q.ExpireCachePublications(ctx, tx, appID); err != nil {
		return p, err
	}
	params := publishdb.CachePublicationInProgressParams{
		AppID: appID, RuleIds: ids, RequestPaths: paths, Host: p.Host, IsDeploymentRefresh: p.TargetDeploymentID != "",
	}
	var deploymentID pgtype.UUID
	if p.TargetDeploymentID != "" {
		deploymentID, err = parsePgUUID(p.TargetDeploymentID)
		if err != nil {
			return p, err
		}
	}
	var rollbackID pgtype.UUID
	if p.RollbackOperationID != "" {
		rollbackID, err = parsePgUUID(p.RollbackOperationID)
		if err != nil || !deploymentID.Valid || p.CutoverAt.IsZero() {
			return p, ErrInvalidArgument
		}
		params.RollbackTarget, params.CutoverAt = deploymentID, pgtypeFromTime(p.CutoverAt)
	}
	var retryOf pgtype.UUID
	if p.RetryOfReceiptID != "" {
		retryOf, err = parsePgUUID(p.RetryOfReceiptID)
		if err != nil {
			return p, ErrInvalidArgument
		}
	}
	recent, err := q.CachePublicationInProgress(ctx, tx, params)
	if err != nil {
		return p, err
	}
	if recent {
		return p, ErrConflict
	}
	retainPrevious := p.RetainPrevious
	if retainPrevious {
		if err := q.LockCachePublicationLedger(ctx, tx); err != nil {
			return p, err
		}
	}
	p, err = stateCachePublication(q.CreateCachePublication(ctx, tx, publishdb.CreateCachePublicationParams{
		AppID: appID, RuleID: ruleID, RuleUpdatedAt: pgtypeFromTime(p.RuleUpdatedAt),
		Host: p.Host, RequestPath: p.Path, AllowWake: p.AllowWake, AdditionalRoutes: additional, ExpectedReleaseID: p.ExpectedReleaseID,
		TargetDeploymentID: deploymentID, DeployPlanUpdatedAt: pgtypeFromTime(p.DeployPlanUpdatedAt), RetryOf: retryOf, CutoverAt: pgtypeFromTime(p.CutoverAt), RollbackOperationID: rollbackID,
	}))
	if err != nil {
		return p, err
	}
	if retainPrevious {
		id, _ := parsePgUUID(p.ID)
		if err := q.CaptureCachePublicationUndo(ctx, tx, id); err != nil {
			return p, err
		}
	}
	return p, nil
}

func (s *PgStore) GetResponseCachePublication(ctx context.Context, app, rule, id string) (ResponseCachePublication, error) {
	appID, appErr := parsePgUUID(app)
	ruleID, ruleErr := parsePgUUID(rule)
	var receiptID pgtype.UUID
	var receiptErr error
	if id != "" {
		receiptID, receiptErr = parsePgUUID(id)
	}
	if appErr != nil || ruleErr != nil || receiptErr != nil {
		return ResponseCachePublication{}, ErrInvalidArgument
	}
	return stateCachePublication(publishdb.New().GetCachePublication(ctx, s.pool, publishdb.GetCachePublicationParams{
		AppID: appID, RuleID: ruleID, ReceiptID: receiptID,
	}))
}

func (s *PgStore) ClaimResponseCachePublication(ctx context.Context) (ResponseCachePublication, error) {
	return stateCachePublication(publishdb.New().ClaimCachePublication(ctx, s.pool))
}

func (s *PgStore) SetResponseCachePublicationOutcome(ctx context.Context, p ResponseCachePublication, state, reason string, woke bool) error {
	id, err := parsePgUUID(p.ID)
	if err != nil {
		return ErrInvalidArgument
	}
	return publishdb.New().SetCachePublicationOutcome(ctx, s.pool, publishdb.SetCachePublicationOutcomeParams{
		ID: id, LeaseUntil: pgtypeFromTime(p.LeaseUntil), State: state, Reason: reason, WokeApp: woke, FailedPath: p.FailedPath, ObservedReleaseID: p.ObservedReleaseID,
	})
}

func (s *PgStore) CompleteResponseCachePublication(ctx context.Context, p ResponseCachePublication, payload []byte, freshUntil, retainUntil time.Time, woke bool) error {
	id, idErr := parsePgUUID(p.ID)
	appID, appErr := parsePgUUID(p.AppID)
	group := len(p.AdditionalRoutes) > 0
	maxPayload := ResponseCachePublicationMaxPayloadBytes
	if group {
		maxPayload = CachePublicationBatchMaxPayloadBytes
	}
	if idErr != nil || appErr != nil || len(payload) == 0 || len(payload) > maxPayload {
		return ErrInvalidArgument
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := publishdb.New()
	if p.TargetDeploymentID != "" {
		// Promotion and release-graph writers lock this row before changing
		// traffic. Hold it until this publication is committed.
		if _, err := q.LockCacheDeployApp(ctx, tx, appID); err != nil {
			return mapErr(err)
		}
		if ok, err := cacheDeployTargetCurrent(ctx, q, tx, p); err != nil {
			return err
		} else if !ok {
			return ErrDeploymentSuperseded
		}
	}
	// The purge writer takes the same lock before allocating a revision.
	if err := q.LockCachePublicationLedger(ctx, tx); err != nil {
		return err
	}
	ready, err := readCachePublicationFleetProgress(ctx, q, tx)
	if err != nil {
		return err
	}
	if !ready.Ready || group && !ready.GroupReady {
		return ErrConflict
	}
	if err := cachePublicationRoutesCurrent(ctx, q, tx, appID, p); err != nil {
		return err
	}
	revision, err := q.AllocateCachePublicationRevision(ctx, tx, publishdb.AllocateCachePublicationRevisionParams{
		AppID: appID, PathGlob: p.Path,
	})
	if err != nil {
		return err
	}
	applied, err := q.CompleteCachePublication(ctx, tx, publishdb.CompleteCachePublicationParams{
		ID: id, LeaseUntil: pgtypeFromTime(p.LeaseUntil), Revision: revision, Payload: payload,
		FreshUntil: pgtypeFromTime(freshUntil), RetainUntil: pgtypeFromTime(retainUntil), WokeApp: woke,
	})
	if err != nil {
		return err
	}
	if applied != 1 {
		return ErrConflict
	}
	if err := q.DropSupersededCachePublicationBodies(ctx, tx, publishdb.DropSupersededCachePublicationBodiesParams{
		AppID: appID, Host: p.Host, Revision: revision,
	}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func cachePublicationRoutesCurrent(ctx context.Context, q *publishdb.Queries, db publishdb.DBTX, appID pgtype.UUID, p ResponseCachePublication) error {
	for _, route := range p.Routes() {
		ruleID, err := parsePgUUID(route.RuleID)
		if err != nil {
			return ErrInvalidArgument
		}
		current, err := q.CachePublicationPolicyCurrent(ctx, db, publishdb.CachePublicationPolicyCurrentParams{
			AppID: appID, RuleID: ruleID, RuleUpdatedAt: pgtypeFromTime(route.RuleUpdatedAt),
			BaselineRevision: p.BaselineRevision, Host: p.Host, RequestPath: route.Path,
		})
		if err != nil {
			return err
		}
		if !current.Bool {
			return ErrConflict
		}
	}
	return nil
}

func (s *PgStore) CachePublicationForRevision(ctx context.Context, revision int64) (bool, []byte, error) {
	q := publishdb.New()
	row, err := q.GetCachePublicationReplay(ctx, s.pool, revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil, nil
	}
	if err != nil {
		return false, nil, err
	}
	payload, err := s.cachePublicationReplay(ctx, q, row.ID, revision, row.Payload, row.State, row.AdditionalRoutes)
	return true, payload, err
}

func (s *PgStore) cachePublicationReplay(ctx context.Context, q *publishdb.Queries, id pgtype.UUID, revision int64, payload []byte, state string, additional []byte) ([]byte, error) {
	if len(payload) == 0 {
		return nil, nil
	}
	group := len(additional) > len("[]")
	if !group || state != "active" {
		current, err := q.ReadCurrentCachePublication(ctx, s.pool, revision)
		if err != nil || !current {
			return nil, err
		}
		return payload, nil
	}
	paths, err := q.ListCurrentCachePublicationRoutes(ctx, s.pool, id)
	if err != nil || len(paths) == 0 {
		return nil, err
	}
	var batch CachePublicationBatch
	if err := json.Unmarshal(payload, &batch); err != nil {
		return nil, err
	}
	live := make(map[string]bool, len(paths))
	for _, path := range paths {
		live[path] = true
	}
	replay := CachePublicationBatch{Recovery: true}
	for _, member := range batch.Members {
		if live[member.Path] {
			replay.Members = append(replay.Members, member)
		}
	}
	if len(replay.Members) == 0 {
		return nil, nil
	}
	return json.Marshal(replay)
}

func (s *PgStore) CachePublicationCurrent(ctx context.Context, revision int64) (bool, error) {
	return publishdb.New().ReadCurrentCachePublication(ctx, s.pool, revision)
}

func (s *PgStore) PruneResponseCachePublications(ctx context.Context) error {
	q := publishdb.New()
	if err := q.ClearExpiredCachePublicationBodies(ctx, s.pool); err != nil {
		return err
	}
	if err := q.PruneCachePublicationUndo(ctx, s.pool); err != nil {
		return err
	}
	if err := q.PruneCachePreparations(ctx, s.pool); err != nil {
		return err
	}
	if err := q.PruneCacheRefreshNotices(ctx, s.pool); err != nil {
		return err
	}
	// The operation marker must outlive its ledger entry so slow gateways
	// recognize an expired replacement as a no-op.
	if err := q.PruneCachePublicationReceipts(ctx, s.pool); err != nil {
		return err
	}
	if err := q.PruneCacheWakeRefillObservations(ctx, s.pool); err != nil {
		return err
	}
	_, err := s.pool.Exec(ctx, `DELETE FROM response_cache_check_grants WHERE expires_at <= clock_timestamp()`)
	return err
}

const (
	CachePublicationRecordVersion           = 1
	CachePublicationProductionRecordVersion = 2
	ResponseCachePublicationMaxBytes        = 128 << 10
	ResponseCachePublicationMaxPayloadBytes = 192 << 10
	CachePublicationBatchMaxPayloadBytes    = api.CacheRefreshMaxRoutes*ResponseCachePublicationMaxPayloadBytes + (8 << 10)
)

func (p ResponseCachePublication) Receipt() api.CacheRefreshReceipt {
	out := api.CacheRefreshReceipt{ID: p.ID, Host: p.Host, Path: p.Path, AllowWake: p.AllowWake,
		WokeApp: p.WokeApp, State: p.State, Reason: p.Reason, CreatedAt: p.CreatedAt, Revision: p.Revision}
	out.FailedPath = p.FailedPath
	out.RuleID, out.DeploymentID = p.RuleID, p.TargetDeploymentID
	out.ExpectedReleaseID, out.ObservedReleaseID = p.ExpectedReleaseID, p.ObservedReleaseID
	out.RestoredFromReceiptID = p.RestoredFromReceiptID
	out.RetryOfReceiptID, out.RetryAvailable = p.RetryOfReceiptID, p.RetryAvailable
	if len(p.AdditionalRoutes) > 0 {
		for _, route := range p.Routes() {
			out.Paths = append(out.Paths, route.Path)
		}
	}
	if p.Revision != 0 {
		out.PublishedAt, out.FreshUntil = &p.PublishedAt, &p.FreshUntil
	}
	if !p.PreparedAt.IsZero() {
		out.PreparedAt = &p.PreparedAt
	}
	if !p.CutoverAt.IsZero() {
		out.CutoverAt = &p.CutoverAt
	}
	if !p.ConfirmedAt.IsZero() {
		out.ConfirmedAt = &p.ConfirmedAt
	}
	return out
}

type CachePublicationReplay struct {
	AppID    string
	Revision int64
	Payload  []byte
	Err      error
}

func (s *PgStore) ListPendingCachePublications(ctx context.Context, epoch GatewayTrafficEpoch, after, through int64) ([]CachePublicationReplay, error) {
	var bootID pgtype.UUID
	if epoch.Generation > 0 {
		var err error
		bootID, err = parsePgUUID(epoch.BootID)
		if err != nil || epoch.NodeName == "" {
			return nil, ErrInvalidArgument
		}
	}
	q := publishdb.New()
	rows, err := q.ListPendingCachePublications(ctx, s.pool, publishdb.ListPendingCachePublicationsParams{
		AfterRevision: after, ThroughRevision: through, NodeName: epoch.NodeName, BootID: bootID, Generation: epoch.Generation,
	})
	if err != nil {
		return nil, err
	}
	out := make([]CachePublicationReplay, len(rows))
	for i, row := range rows {
		payload, err := s.cachePublicationReplay(ctx, q, row.ID, row.Revision.Int64, row.Payload, row.State, row.AdditionalRoutes)
		out[i] = CachePublicationReplay{AppID: uuidString(row.AppID), Revision: row.Revision.Int64, Payload: payload, Err: err}
	}
	return out, nil
}

func (s *PgStore) AcknowledgeCachePublication(ctx context.Context, epoch GatewayTrafficEpoch, revision int64) error {
	bootID, err := parsePgUUID(epoch.BootID)
	if err != nil || epoch.Generation <= 0 || epoch.NodeName == "" || revision <= 0 {
		return ErrInvalidArgument
	}
	return publishdb.New().AcknowledgeCachePublication(ctx, s.pool, publishdb.AcknowledgeCachePublicationParams{
		NodeName: epoch.NodeName, Generation: epoch.Generation, BootID: bootID, Revision: revision,
	})
}

func (s *PgStore) CachePublicationGatewayProgress(ctx context.Context, revision int64) (api.RuntimePolicyComponentStatus, error) {
	row, err := publishdb.New().ReadCachePublicationGatewayProgress(ctx, s.pool, publishdb.ReadCachePublicationGatewayProgressParams{
		Revision: revision, FreshnessSeconds: api.TrafficRuntimeObservationFreshness.Seconds(),
	})
	if err != nil {
		return api.RuntimePolicyComponentStatus{}, err
	}
	status := api.RuntimePolicyComponentStatus{
		Scope: "app", DesiredRevision: revision, State: "pending",
		ServingGateways: int(row.Serving), AppliedGateways: int(row.Applied),
		PendingGateways: int(row.Serving - row.Applied), StaleGateways: int(row.Stale),
	}
	if status.ServingGateways == 0 {
		status.State = "unverified"
	} else if status.PendingGateways == 0 {
		status.State = "active"
	}
	return status, nil
}

func (s *PgStore) ReportCachePublicationSupport(ctx context.Context, epoch GatewayTrafficEpoch) error {
	bootID, err := parsePgUUID(epoch.BootID)
	if err != nil {
		return ErrInvalidArgument
	}
	q := publishdb.New()
	if err := q.ReportCachePublicationSupport(ctx, s.pool, publishdb.ReportCachePublicationSupportParams{
		NodeName: epoch.NodeName, Generation: epoch.Generation, BootID: bootID,
	}); err != nil {
		return err
	}
	return q.ConfirmCachePublications(ctx, s.pool, api.TrafficRuntimeObservationFreshness.Seconds())
}

func (s *PgStore) CachePublicationFleetReady(ctx context.Context) (bool, error) {
	progress, err := readCachePublicationFleetProgress(ctx, publishdb.New(), s.pool)
	return progress.Ready, err
}

func (s *PgStore) CachePublicationGroupFleetReady(ctx context.Context) (bool, error) {
	progress, err := readCachePublicationFleetProgress(ctx, publishdb.New(), s.pool)
	return progress.Ready && progress.GroupReady, err
}

type cachePublicationFleetProgress struct {
	Ready, GroupReady, PreparedReady bool
}

func readCachePublicationFleetProgress(ctx context.Context, q *publishdb.Queries, db publishdb.DBTX) (cachePublicationFleetProgress, error) {
	row, err := q.ReadCachePublicationFleetProgress(ctx, db, api.TrafficRuntimeObservationFreshness.Seconds())
	return cachePublicationFleetProgress{Ready: row.Ready, GroupReady: row.GroupReady, PreparedReady: row.PreparedReady}, err
}
