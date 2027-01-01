// apid-side gRPC handler for the RequestTelemetry service
// (ADR-127 PR-B). Wired by RegisterRequestTelemetryReceiver in
// main.go onto the same *grpc.Server runAppErrorsServer uses (or
// a sibling; the surface is independent).
//
// Direction: gatewayd-internal → apid. gatewayd-internal is the
// ONLY caller (CLAUDE.md ownership: apid is the sole writer to
// request_telemetry; gatewayd-internal never opens a direct
// Postgres connection for this store).
//
// Wire discipline mirrors grpc_server_apperrors.go: errors map to
// gRPC codes (InvalidArgument / ResourceExhausted / Internal),
// per-record outcomes ride on the response stream, transient
// failures do NOT abort the stream. PR-B adds a per-account
// token bucket so a sustained-overflow customer gets
// back-pressured without aborting the rest of the batch.

package receivers

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/ratelimit/peraccount"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/wire"
)

// Outcome strings for the IncrementRequestTelemetryResponse
// stream. The §12 metric
// `apid_request_telemetry_recorded_total{outcome="..."}` keys off
// these literals; the wire-side constants in pkg/wire/metrics.go
// must stay aligned (goconst-flagged so drift breaks the lint
// gate).
const (
	rtOutcomeAnalyticsBackpressure = "analytics_backpressure"
	RtOutcomeInserted              = "inserted"
	rtOutcomeRateLimited           = "rate_limited"
	rtOutcomeDBError               = "db_error"
	// rtOutcomeNotRetained answers a row whose app's plan keeps no request
	// telemetry. Its usage was recorded first, so the row is complete:
	// gateways accept it instead of retrying it or journaling it as a loss.
	// A gateway older than this outcome treats it as a rejection, as it did
	// rate_limited.
	rtOutcomeNotRetained = "not_retained"
	// rtOutcomeInvalid answers a row apid will never accept: a malformed
	// field or an app or account that no longer exists. It is final, so the
	// gateway drops and journals the row instead of retrying it three times
	// and then dropping its whole batch as a platform loss (prod 2026-11-23:
	// ~200 such batches in three days, the cause unlogged). A gateway older
	// than this outcome still retries it, as it retried db_error.
	rtOutcomeInvalid = "invalid"
)

// RequestTelemetryStore is the Store subset the receiver needs.
// Declared as an interface here so unit tests can substitute a
// fake without spinning a real Postgres pool.
type RequestTelemetryStore interface {
	AccountByID(ctx context.Context, id string) (state.Account, error)
	state.RequestTelemetryLogStore
}

// consumerUsageStore is the billing side of the receiver. PgStore and
// MemStore implement it. The receiver fails closed when it is absent so a
// rolling deployment cannot silently acknowledge requests without recording
// the financial usage fact.
type consumerUsageStore interface {
	RecordAPIConsumerUsage(context.Context, state.APIConsumerUsageEvent) (bool, error)
}

// memberUsageStore rolls team member usage up (ADR-20261209184216 §5): the
// one method of state.APIConsumerTeamStore the receiver needs.
type memberUsageStore interface {
	AddAPIConsumerMemberUsage(ctx context.Context, accountID string, u state.APIConsumerMemberUsageDay) error
}

// telemetryRateLimiter is an alias for *peraccount.Limiter, kept as
// a named type so the rest of the file (and any external callers
// from cmd/apid/main.go) compile without churn. The implementation
// moved to pkg/ratelimit/peraccount in ADR-127 PR-D so the
// gatewayd-public OTel spans writer (PR-D Stage 3) can share the
// same per-account bucket semantics.
type telemetryRateLimiter = peraccount.Limiter

// requestTelemetryReceiver is the in-package server implementation
// of apidpb.RequestTelemetryServer. Wired by
// RegisterRequestTelemetryReceiver onto a *grpc.Server.
//
// ops is the apid daemon's *wire.OpsMetrics; nil-safe.
//
// limiter is the per-account token bucket pool; nil disables rate
// limiting (testing seam).
//
// enabled is the kill-switch (FAAS_REQUEST_TELEMETRY_ENABLED).
// When false, IncrementRequestTelemetry returns codes.Unavailable
// so the gateway stops sending.
type requestTelemetryReceiver struct {
	apidpb.UnimplementedRequestTelemetryServer
	store   RequestTelemetryStore
	ops     *wire.OpsMetrics
	limiter *telemetryRateLimiter
	// plans resolves the plan of a row's app from its resource owner.
	plans *telemetryPlans
	// customerStages admits rows of a customer stage on plans that keep none.
	customerStages *customerStages
	enabled        bool
	gate           IngestGate
	// rollups, when set, counts every row a plan keeps into the analytics
	// rollups before the ingest cap (ADR-20261103113952).
	rollups *RequestAnalyticsRollups
	// routeResources, when set, stores gateway route minutes
	// (ADR-20261121170000).
	routeResources *RouteResources
	// apiStatus, when set, counts applied consumer usage events into apps'
	// call status (ADR-20261209184217).
	apiStatus *APIStatus
	// dbErrorLoggedAt throttles the db_error warning to one a minute.
	dbErrorLoggedAt atomic.Int64
	// invalidLoggedAt throttles the invalid-row warning to one a minute.
	invalidLoggedAt atomic.Int64
}

// RequestTelemetryOption configures RegisterRequestTelemetryReceiver.
// IngestGate and *RequestAnalyticsRollups are options.
type RequestTelemetryOption interface {
	applyRequestTelemetry(*requestTelemetryReceiver)
}

func (g IngestGate) applyRequestTelemetry(r *requestTelemetryReceiver) { r.gate = g }

// NewRequestTelemetryReceiver wires a production receiver.
func NewRequestTelemetryReceiver(store RequestTelemetryStore, ops *wire.OpsMetrics, limiter *telemetryRateLimiter, enabled bool) *requestTelemetryReceiver {
	if limiter == nil {
		limiter = peraccount.NewLimiter()
	}
	return &requestTelemetryReceiver{store: store, ops: ops, limiter: limiter, plans: newTelemetryPlans(store, limiter),
		customerStages: newCustomerStages(), enabled: enabled}
}

// RecordConsumerUsage acknowledges only after the idempotent event and both
// minute aggregates commit. It intentionally ignores the debugger kill switch
// and its plan/rate gates; accounting must not depend on debug entitlement.
// addMemberUsage rolls an applied consumer event into its team member's day
// (ADR-20261209184216 §5). Attribution only: a failure is logged and the
// consumer's own usage, already recorded, stays the bill.
func (r *requestTelemetryReceiver) addMemberUsage(ctx context.Context, req *apidpb.ConsumerUsageEvent) {
	if req.GetMemberId() == "" || req.GetConsumerId() == "" {
		return
	}
	team, ok := r.store.(memberUsageStore)
	if !ok {
		return
	}
	err := team.AddAPIConsumerMemberUsage(ctx, req.GetAccountId(), state.APIConsumerMemberUsageDay{
		ConsumerID: req.GetConsumerId(), MemberID: req.GetMemberId(),
		Day:      time.UnixMilli(req.GetWindowStartUnixMs()).UTC(),
		Requests: req.GetRequestCount(), Errors: req.GetErrorCount(), BillableUnits: req.GetBillableUnits()})
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		slog.WarnContext(ctx, "consumer member usage not recorded", "err", err, "app_id", req.GetAppId())
	}
}

func (r *requestTelemetryReceiver) RecordConsumerUsage(ctx context.Context, req *apidpb.ConsumerUsageEvent) (*apidpb.ConsumerUsageReceipt, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "consumer usage event is required")
	}
	consumerKey := req.GetConsumerId()
	if consumerKey == "" {
		consumerKey = state.AnonymousConsumerKey
	}
	event := state.APIConsumerUsageEvent{
		EventID: req.GetEventId(), AccountID: req.GetAccountId(), AppID: req.GetAppId(),
		ConsumerKey: consumerKey, PlatformTenantID: req.GetPlatformTenantId(),
		PlatformTenantSurfaceID:              req.GetPlatformTenantSurfaceId(),
		PlatformTenantJWTAuthorizationRuleID: req.GetPlatformTenantJwtAuthorizationRuleId(),
		SubjectHash:                          req.GetSubjectHash(),
		WindowStart:                          time.UnixMilli(req.GetWindowStartUnixMs()).UTC(),
		RequestCount:                         req.GetRequestCount(), ErrorCount: req.GetErrorCount(), BillableUnits: req.GetBillableUnits(),
		DiscoveredRoute:        req.GetDiscoveredRoute(),
		DiscoveredDeploymentID: req.GetDiscoveredDeploymentId(),
		BillingRoute:           req.GetBillingRoute(),
		ComputeMS:              req.GetComputeMs(),
		UnbilledComputeMS:      req.GetUnbilledComputeMs(),
		MeterUnits:             req.GetMeterUnits(),
		ResponseBytes:          req.GetResponseBytes(),
	}
	if req.GetDiscoveredAtUnixMs() != 0 {
		event.DiscoveredAt = time.UnixMilli(req.GetDiscoveredAtUnixMs()).UTC()
	}
	if audit := req.GetAudit(); audit != nil {
		event.Audit = &state.RequestAuditEvidence{
			RouteTemplate: audit.GetRouteTemplate(), Method: audit.GetMethod(),
			HTTPStatus: int(audit.GetHttpStatus()), LatencyMS: int(audit.GetLatencyMs()),
			TraceID: audit.GetTraceId(), DeploymentID: audit.GetDeploymentId(),
			CommitSHA: audit.GetCommitSha(), OccurredAt: time.UnixMilli(audit.GetOccurredAtUnixMs()).UTC(),
			RequestID: audit.GetRequestId(),
			SourceIP:  audit.GetSourceIp(),
		}
	}
	if err := state.ValidateAPIConsumerUsageEvent(event); err != nil {
		return nil, status.Errorf(codes.InvalidArgument, "invalid consumer usage event: %v", err)
	}
	usageStore, ok := r.store.(consumerUsageStore)
	if !ok {
		return nil, status.Error(codes.Unavailable, "consumer usage store unavailable")
	}
	applied, err := usageStore.RecordAPIConsumerUsage(ctx, event)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "record consumer usage: %v", err)
	}
	if applied {
		// A redelivered event is not applied again, so it is not counted
		// twice.
		r.apiStatus.add(req)
		r.addMemberUsage(ctx, req)
	}
	return &apidpb.ConsumerUsageReceipt{
		Applied:       applied,
		AuditRecorded: event.Audit != nil, DiscoveryRecorded: event.DiscoveredRoute != "",
		SurfaceAttributionSupported: true, JwtTenantAttributionSupported: true,
		ResourceUsageRecorded: true,
		MeterUsageRecorded:    true,
	}, nil
}

// RecordRequestIDJournal synchronously commits the public request ID before
// gatewayd-internal forwards an admitted request to the guest. It intentionally
// bypasses the optional telemetry kill switch and telemetry sampling/rate caps:
// otherwise the identity guarantee would silently degrade to best effort.
func (r *requestTelemetryReceiver) RecordRequestIDJournal(ctx context.Context, req *apidpb.RecordRequestIDJournalRequest) (*apidpb.RecordRequestIDJournalResponse, error) {
	entry, err := parseRequestIDJournalRecord(req, time.Now().UTC())
	if err != nil {
		return nil, err
	}
	account, err := r.store.AccountByID(ctx, entry.AccountID)
	if err != nil {
		return nil, status.Errorf(codes.Unavailable, "resolve request ID journal account: %v", err)
	}
	retention := requestIDJournalRetention(account.Plan)
	if retention <= 0 {
		return &apidpb.RecordRequestIDJournalResponse{Recorded: false}, nil
	}
	journal, ok := r.store.(state.RequestIDJournalWriter)
	if !ok {
		return nil, status.Error(codes.Unavailable, "durable request ID journal is unavailable")
	}
	entry.ExpiresAt = entry.ReceivedAt.Add(retention)
	if err := journal.RecordRequestIDJournal(ctx, entry); err != nil {
		return nil, status.Errorf(codes.Unavailable, "persist request ID journal: %v", err)
	}
	return &apidpb.RecordRequestIDJournalResponse{Recorded: true}, nil
}

// parseRequestIDJournalRecord validates one wire record into an entry without
// its expiry, which depends on the account's plan. Errors are InvalidArgument.
func parseRequestIDJournalRecord(req *apidpb.RecordRequestIDJournalRequest, now time.Time) (state.RequestIDJournalEntry, error) {
	if req == nil {
		return state.RequestIDJournalEntry{}, status.Error(codes.InvalidArgument, "request ID journal record is required")
	}
	recordID, err := uuid.Parse(req.GetRecordId())
	if err != nil {
		return state.RequestIDJournalEntry{}, status.Error(codes.InvalidArgument, "record_id must be a UUID")
	}
	accountID, err := uuid.Parse(req.GetAccountId())
	if err != nil {
		return state.RequestIDJournalEntry{}, status.Error(codes.InvalidArgument, "account_id must be a UUID")
	}
	appID, err := uuid.Parse(req.GetAppId())
	if err != nil {
		return state.RequestIDJournalEntry{}, status.Error(codes.InvalidArgument, "app_id must be a UUID")
	}
	requestID := req.GetRequestId()
	if len(requestID) == 0 || len(requestID) > 128 || strings.IndexFunc(requestID, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return state.RequestIDJournalEntry{}, status.Error(codes.InvalidArgument, "request_id must be 1..128 bytes without control characters")
	}
	traceID := req.GetTraceId()
	if traceID != "" {
		decoded, decodeErr := hex.DecodeString(traceID)
		if decodeErr != nil || len(traceID) != 32 || strings.ToLower(traceID) != traceID || allZeroBytes(decoded) {
			return state.RequestIDJournalEntry{}, status.Error(codes.InvalidArgument, "trace_id must be a non-zero lowercase W3C trace id")
		}
	}
	receivedAt := time.UnixMilli(req.GetReceivedAtUnixMs()).UTC()
	if req.GetReceivedAtUnixMs() <= 0 || receivedAt.After(now.Add(time.Minute)) {
		return state.RequestIDJournalEntry{}, status.Error(codes.InvalidArgument, "received_at must be a valid request timestamp")
	}
	return state.RequestIDJournalEntry{
		ID: recordID.String(), AccountID: accountID.String(), AppID: appID.String(),
		RequestID: requestID, TraceID: traceID, ReceivedAt: receivedAt,
	}, nil
}

// requestIDJournalRetention is the request-time debugger retention of plan;
// zero means the plan has no debugger entitlement.
func requestIDJournalRetention(plan api.Plan) time.Duration {
	limits := api.MustLimitsFor(plan)
	if !limits.DebugTelemetryEnabled || limits.DebugTelemetryRetentionDays <= 0 {
		return 0
	}
	return time.Duration(limits.DebugTelemetryRetentionDays) * 24 * time.Hour
}

func allZeroBytes(value []byte) bool {
	for _, b := range value {
		if b != 0 {
			return false
		}
	}
	return true
}

// IncrementRequestTelemetry streams per-record telemetry rows from the
// gateway edge, and answers each record with its own outcome, in order.
// Records that arrive together (a gateway sends a whole batch, then
// half-closes) are handled as one group: each record's checks (usage, plan,
// analytics rollups, ingest cap) run as before, and the group's rows to
// insert commit in one transaction (ADR-127 amendment, group commit). If
// that transaction fails, its rows are written one by one, so each still
// gets its own outcome and a bad or rate-limited row never costs the others
// theirs. A group ends when the client half-closes, at
// RequestTelemetryReceiveGroupMax records, or when no record arrives for
// RequestTelemetryReceiveGroupWait, so a client that waits for each outcome
// is still answered.
//
// Outcome ∈ {inserted, not_retained, rate_limited, db_error}. The first two
// are successes; rate_limited is final, and the gateway retries only
// db_error.
func (r *requestTelemetryReceiver) IncrementRequestTelemetry(stream apidpb.RequestTelemetry_IncrementRequestTelemetryServer) error {
	if !r.enabled {
		return status.Error(codes.Unavailable, "request_telemetry disabled by FAAS_REQUEST_TELEMETRY_ENABLED")
	}
	// A drain ends only the wait for the next record (RecvUntilDone below);
	// records already read are handed over, written and answered on the
	// work context, which ends only when the gateway goes away.
	drained := stream.Context()
	ctx := wire.StreamWorkContext(drained)
	recv := make(chan *apidpb.IncrementRequestTelemetryRequest, api.RequestTelemetryReceiveGroupMax)
	go func() {
		defer close(recv)
		for {
			// io.EOF (the client half-closed) or a cancelled stream ends it.
			req, err := wire.RecvUntilDone(drained, stream.Recv)
			if err != nil {
				return
			}
			select {
			case recv <- req:
			case <-ctx.Done():
				return
			}
		}
	}()
	group := make([]*apidpb.IncrementRequestTelemetryRequest, 0, api.RequestTelemetryReceiveGroupMax)
	for {
		req, ok := <-recv
		if !ok {
			return nil
		}
		group = append(group[:0], req)
		open := collectTelemetryGroup(recv, &group)
		if err := r.handleGroup(stream, group); err != nil {
			return err
		}
		if !open {
			return nil
		}
	}
}

// collectTelemetryGroup appends the records that follow without a
// RequestTelemetryReceiveGroupWait pause, up to the group bound. It reports
// whether the stream is still open.
func collectTelemetryGroup(recv <-chan *apidpb.IncrementRequestTelemetryRequest, group *[]*apidpb.IncrementRequestTelemetryRequest) bool {
	idle := time.NewTimer(api.RequestTelemetryReceiveGroupWait)
	defer idle.Stop()
	for len(*group) < api.RequestTelemetryReceiveGroupMax {
		select {
		case req, ok := <-recv:
			if !ok {
				return false
			}
			*group = append(*group, req)
			idle.Reset(api.RequestTelemetryReceiveGroupWait)
		case <-idle.C:
			return true
		}
	}
	return true
}

// handleGroup prepares every record of a group, inserts the rows the plans
// keep together, and sends the outcomes in record order. The group holds
// one ingest gate slot, as it uses one database connection at a time.
func (r *requestTelemetryReceiver) handleGroup(stream apidpb.RequestTelemetry_IncrementRequestTelemetryServer, group []*apidpb.IncrementRequestTelemetryRequest) error {
	ctx := wire.StreamWorkContext(stream.Context())
	release, err := r.gate.acquire(ctx)
	if err != nil {
		return err
	}
	outs := make([]*apidpb.IncrementRequestTelemetryResponse, len(group))
	var pending []state.RequestTelemetryInsert
	var pendingOuts []*apidpb.IncrementRequestTelemetryResponse
	for i, req := range group {
		out, insert := r.prepareOne(ctx, req)
		outs[i] = out
		if insert != nil {
			pending = append(pending, *insert)
			pendingOuts = append(pendingOuts, out)
		}
	}
	r.insertGroup(ctx, pending, pendingOuts)
	release()
	for i, out := range outs {
		if out.GetOutcome() == rtOutcomeAnalyticsBackpressure {
			return status.Error(codes.Unavailable, "analytics ingestion pending; retry batch")
		}
		if err := stream.Send(out); err != nil {
			return err
		}
		// Counted once answered: the gateway resends only unanswered rows.
		r.countReceived(group[i], out)
	}
	return nil
}

// insertGroup commits the rows in one transaction when the store can, and
// one by one otherwise or when that transaction fails, setting each row's
// outcome.
func (r *requestTelemetryReceiver) insertGroup(ctx context.Context, pending []state.RequestTelemetryInsert, outs []*apidpb.IncrementRequestTelemetryResponse) {
	if batch, ok := r.store.(state.RequestTelemetryBatchLogStore); ok && len(pending) > 1 {
		if batch.InsertRequestTelemetryBatchWithLogEvents(ctx, pending) == nil {
			for _, out := range outs {
				r.finishInsert(out, nil)
			}
			return
		}
	}
	for i := range pending {
		r.finishInsert(outs[i], r.insertTelemetry(ctx, pending[i]))
	}
}

func (r *requestTelemetryReceiver) insertTelemetry(ctx context.Context, row state.RequestTelemetryInsert) error {
	if row.PublicRequestID != "" {
		if batch, ok := r.store.(state.RequestTelemetryBatchLogStore); ok {
			return batch.InsertRequestTelemetryBatchWithLogEvents(ctx, []state.RequestTelemetryInsert{row})
		}
	}
	return r.store.InsertRequestTelemetryWithLogEvent(ctx, row.Params, row.EventID)
}

// HandleOne processes a single record and returns its outcome. Never
// returns an error: every failure path maps to one of the closed outcome
// strings, with the matching metric increment.
func (r *requestTelemetryReceiver) HandleOne(ctx context.Context, req *apidpb.IncrementRequestTelemetryRequest) *apidpb.IncrementRequestTelemetryResponse {
	out, pending := r.prepareOne(ctx, req)
	if pending != nil {
		r.finishInsert(out, r.insertTelemetry(ctx, *pending))
	}
	r.countReceived(req, out)
	return out
}

// countReceived adds a row's requests to the per-node received counter when
// apid is done with it: inserted, kept by no plan, or past the debugger's
// ingest cap (usage and analytics already counted). A row the gateway must
// resend, or one apid will never accept, is not received.
func (r *requestTelemetryReceiver) countReceived(req *apidpb.IncrementRequestTelemetryRequest, out *apidpb.IncrementRequestTelemetryResponse) {
	switch out.GetOutcome() {
	case RtOutcomeInserted, rtOutcomeNotRetained, rtOutcomeRateLimited:
	default:
		return
	}
	node := req.GetNodeId()
	if node != "" {
		if _, err := uuid.Parse(node); err != nil {
			node = "invalid"
		}
	}
	r.ops.AddRequestTelemetryReceivedRequests(node, int64(max(req.GetCount(), 1)))
}

// prepareOne validates a record and runs every step before its insert:
// usage, plan, analytics rollups and the ingest cap. A row to insert comes
// back as pending, its outcome set by finishInsert.
func (r *requestTelemetryReceiver) prepareOne(ctx context.Context, req *apidpb.IncrementRequestTelemetryRequest) (*apidpb.IncrementRequestTelemetryResponse, *state.RequestTelemetryInsert) {
	out := &apidpb.IncrementRequestTelemetryResponse{}

	// ---- 1. Validate UUIDs ----
	accountID, err := uuid.Parse(req.GetAccountId())
	if err != nil {
		return r.invalid(out, "account_id"), nil
	}
	appID, err := uuid.Parse(req.GetAppId())
	if err != nil {
		return r.invalid(out, "app_id"), nil
	}
	deploymentID, err := uuid.Parse(req.GetDeploymentId())
	if err != nil {
		return r.invalid(out, "deployment_id"), nil
	}
	var consumerID pgtype.UUID
	consumerKey := state.AnonymousConsumerKey
	if raw := req.GetConsumerId(); raw != "" {
		parsed, parseErr := uuid.Parse(raw)
		if parseErr != nil {
			return r.invalid(out, "consumer_id"), nil
		}
		consumerID = state.NewPgtypeUUID(parsed)
		consumerKey = parsed.String()
	}
	platformTenantID := ""
	var platformTenantUUID uuid.UUID
	platformTenantSurfaceID := ""
	platformTenantJWTAuthorizationRuleID := ""
	if raw := req.GetPlatformTenantSurfaceId(); raw != "" {
		parsed, parseErr := uuid.Parse(raw)
		if parseErr != nil || consumerKey != state.AnonymousConsumerKey {
			return r.invalid(out, "platform_tenant_surface_id"), nil
		}
		platformTenantSurfaceID = parsed.String()
	}
	if raw := req.GetPlatformTenantJwtAuthorizationRuleId(); raw != "" {
		parsed, parseErr := uuid.Parse(raw)
		if parseErr != nil || consumerKey != state.AnonymousConsumerKey || platformTenantSurfaceID != "" {
			return r.invalid(out, "platform_tenant_jwt_rule_id"), nil
		}
		platformTenantJWTAuthorizationRuleID = parsed.String()
	}
	if raw := req.GetPlatformTenantId(); raw != "" {
		parsed, parseErr := uuid.Parse(raw)
		if parseErr != nil || (consumerKey == state.AnonymousConsumerKey && platformTenantSurfaceID == "" && platformTenantJWTAuthorizationRuleID == "") {
			return r.invalid(out, "platform_tenant_id"), nil
		}
		platformTenantID = parsed.String()
		platformTenantUUID = parsed
	}

	count := int(req.GetCount())
	if count < 1 {
		count = 1
	}
	if req.GetHttpStatus() < 100 || req.GetHttpStatus() > 599 {
		return r.invalid(out, "http_status"), nil
	}
	windowStart := msToTime(req.GetReceivedAtUnixMs())
	if windowStart.IsZero() {
		windowStart = time.Now().UTC()
	}
	windowStart = windowStart.UTC().Truncate(time.Minute)
	eventID := req.GetEventId()
	if eventID == "" {
		// Compatibility for an older gateway during a rolling upgrade. The
		// fallback is deterministic for the same collapsed payload, so a
		// response-loss retry remains idempotent even before all gateways
		// carry event_id.
		eventID = uuid.NewSHA1(uuid.NameSpaceOID, []byte(fmt.Sprintf("%s/%s/%s/%s/%s/%s/%d/%d/%d/%s/%s/%d/%s/%s/%s", accountID, appID, consumerKey, platformTenantID, platformTenantSurfaceID, platformTenantJWTAuthorizationRuleID, windowStart.Unix(), req.GetHttpStatus(), count, req.GetRouteTemplate(), req.GetMethod(), req.GetLatencyMs(), req.GetTraceId(), req.GetWakeId(), req.GetInstanceId()))).String()
	}
	var errorCount int64
	if req.GetHttpStatus() >= 400 {
		errorCount = int64(count)
	}
	if !req.GetUsageOutboxed() {
		usageStore, ok := r.store.(consumerUsageStore)
		if !ok {
			r.observe(rtOutcomeDBError)
			out.Outcome = rtOutcomeDBError
			return out, nil
		}
		_, usageErr := usageStore.RecordAPIConsumerUsage(ctx, state.APIConsumerUsageEvent{
			EventID: eventID, AccountID: accountID.String(), AppID: appID.String(),
			ConsumerKey: consumerKey, WindowStart: windowStart,
			PlatformTenantID: platformTenantID, PlatformTenantSurfaceID: platformTenantSurfaceID,
			PlatformTenantJWTAuthorizationRuleID: platformTenantJWTAuthorizationRuleID,
			RequestCount:                         int64(count), ErrorCount: errorCount, BillableUnits: int64(count),
		})
		if usageErr != nil {
			r.observe(rtOutcomeDBError)
			out.Outcome = rtOutcomeDBError
			return out, nil
		}
	}

	// ---- 2. Resolve the app's plan and rate cap ----
	// The plan is the app's resource owner's (tracing tenancy T6): the
	// owner retention keeps the row for (app_resource_accounts), not the
	// creator whose namespace account_id is. Cached, so steady state does
	// no extra read.
	plan, planErr := r.plans.forApp(ctx, accountID, appID)
	if planErr != nil {
		// An app or account that is gone never accepts the row; any other
		// failure reading the plan is transient and stays retryable.
		if errors.Is(planErr, state.ErrNotFound) {
			return r.invalid(out, "app_or_account_gone"), nil
		}
		r.observe(rtOutcomeDBError)
		out.Outcome = rtOutcomeDBError
		return out, nil
	}
	limits := plan.Limits
	// A customer stage is judged on its rows, so they are kept while it runs
	// even where the plan keeps none (ADR-20261224150000).
	stageOnly := false
	if !limits.DebugTelemetryEnabled {
		if stageOnly, err = r.customerStages.active(ctx, r.store, appID); err != nil {
			r.observe(rtOutcomeDBError)
			out.Outcome = rtOutcomeDBError
			return out, nil
		}
	}
	if !limits.DebugTelemetryEnabled && !stageOnly {
		// The plan keeps no request telemetry. Usage is already durable
		// above, so the row is done; rate_limited here made every gateway
		// retry Free-plan rows with backoff and count them as lost.
		r.observe(rtOutcomeNotRetained)
		out.Outcome = rtOutcomeNotRetained
		return out, nil
	}

	// ---- 3. Analytics rollups ----
	// Every row the plan keeps counts toward analytics, including the rows
	// the debugger's ingest cap below turns away (ADR-20261103113952),
	// unless its gateway counted it into its own rollups (amendment 5).
	if !req.GetAnalyticsCounted() && !stageOnly {
		if err := r.addRollup(ctx, req, accountID, appID, deploymentID, eventID, count, consumerID); err != nil {
			if errors.Is(err, state.ErrNotFound) {
				// The app was purged after the gateway served this row; no
				// retry can record it, and a retryable answer dropped the
				// gateway's whole batch (prod hunt 2026-11-21).
				r.observe(rtOutcomeNotRetained)
				out.Outcome = rtOutcomeNotRetained
				return out, nil
			}
			r.observe(rtOutcomeDBError)
			out.Outcome = rtOutcomeAnalyticsBackpressure
			return out, nil
		}
	}

	// Custom methods are already counted; the raw debugger has a closed method CHECK.
	if req.GetMethod() != "" && api.NormalizeRequestAnalyticsMethod(req.GetMethod()) == "OTHER" {
		r.observe(rtOutcomeNotRetained)
		out.Outcome = rtOutcomeNotRetained
		return out, nil
	}

	// ---- 4. Per-account token bucket check ----
	// Each row is charged to its app as well, so one busy app cannot use
	// up its siblings' rows (ADR-20261026143210 amendment 1).
	limiter, subject, rowsPerMinute := r.limiter, plan.Subject, limits.DebugTelemetryRequestsPerMinute
	if stageOnly {
		limiter, subject, rowsPerMinute = r.customerStages.limiter, appID, api.CanaryAudienceTelemetryRowsPerMinute
	}
	taken, retryAfter := limiter.TakeForApp(subject, appID, rowsPerMinute)
	if !taken {
		out.Outcome = rtOutcomeRateLimited
		out.RetryAfterMs = retryAfter
		// Counter carries `rate_limited` as a label so dashboards
		// can split insert success vs bucket-overflow cleanly.
		r.observe(rtOutcomeRateLimited)
		return out, nil
	}

	// ---- 5. INSERT ----
	// Wire compatibility: older gateways do not send the additive dimension
	// fields. Map proto3 empty defaults to the database sentinels so a rolling
	// upgrade continues to insert rows while new gateways populate dimensions.
	uaFamily := requestTelemetryUAFamily(req.GetUaFamily())
	referrerHost := req.GetReferrerHost()
	if referrerHost == "" {
		referrerHost = "__none__"
	}
	country := req.GetCountry()
	if country == "" {
		country = "__unknown__"
	}
	guestRuntime := req.GetGuestRuntime()
	if guestRuntime == "" {
		guestRuntime = "__unknown__"
	}
	guestOutcome := req.GetGuestOutcome()
	if guestOutcome == "" {
		guestOutcome = "missing"
	}
	guestErrorClass := req.GetGuestErrorClass()
	if req.GetGuestDurationMs() < 0 || req.GetGuestDurationMs() > 86400000 ||
		req.GetGuestCpuTimeMs() < 0 || req.GetGuestCpuTimeMs() > 86400000 ||
		req.GetGuestPeakRssMb() < 0 || req.GetGuestPeakRssMb() > 65536 ||
		!validRequestTelemetryGuestRuntime(guestRuntime) ||
		!validRequestTelemetryGuestOutcome(guestOutcome) ||
		!validRequestTelemetryGuestErrorClass(guestErrorClass) {
		return r.invalid(out, "guest_fields"), nil
	}
	flagEvidence, flagErr := flags.CanonicalEvidence([]byte(req.GetFlagEvidenceJson()))
	if flagErr != nil {
		return r.invalid(out, "flag_evidence"), nil
	}
	// ADR-1188: an outcome this apid does not know is dropped, not the row.
	contentOutcome := req.GetContentOutcome()
	if !api.ValidContentOutcome(contentOutcome) {
		contentOutcome = ""
	}
	executionPath, executionWakeID, wakeWaitMS := requestExecutionEvidence(req)
	receivedAt := msToTime(req.GetReceivedAtUnixMs())
	var admittedMinute pgtype.Timestamptz
	if ms := req.GetAdmittedMinuteUnixMs(); ms > 0 {
		minute := msToTime(ms)
		if minute.Equal(minute.Truncate(time.Minute)) && !minute.After(receivedAt) {
			admittedMinute = state.NewPgtypeTime(minute)
		}
	}
	// The exact latency sum route request time reads; NULL when the
	// gateway sent none or one its bucket cannot hold.
	var latencySum pgtype.Int8
	if sumMS, _, ok := exactRowLatency(req, count); ok {
		latencySum = pgtype.Int8{Int64: sumMS, Valid: true}
	}
	publicRequestID := req.GetPublicRequestId()
	if _, minted := wire.RequestIDMintedAt(publicRequestID); !minted || len(publicRequestID) != 32 ||
		strings.ToLower(publicRequestID) != publicRequestID || count != 1 || req.GetPlatformRefusal() {
		publicRequestID = ""
	}
	return out, &state.RequestTelemetryInsert{EventID: eventID, PublicRequestID: publicRequestID, Params: sqlc.InsertRequestTelemetryParams{
		AccountID:                   state.NewPgtypeUUID(accountID),
		AppID:                       state.NewPgtypeUUID(appID),
		DeploymentID:                state.NewPgtypeUUID(deploymentID),
		Route:                       req.GetRouteTemplate(),
		Method:                      req.GetMethod(),
		Status:                      int32(req.GetHttpStatus()),
		LatencyMs:                   int32(req.GetLatencyMs()),
		ColdBoot:                    req.GetColdBoot(),
		TraceID:                     pgtype.Text{String: req.GetTraceId(), Valid: req.GetTraceId() != ""},
		ReceivedAt:                  state.NewPgtypeTime(receivedAt),
		AdmittedMinute:              admittedMinute,
		Count:                       int32(count),
		UaFamily:                    uaFamily,
		ReferrerHost:                referrerHost,
		Country:                     country,
		WakeID:                      pgtype.Text{String: req.GetWakeId(), Valid: req.GetWakeId() != ""},
		ExecutionPath:               executionPath,
		ExecutionWakeID:             executionWakeID,
		WakeWaitMs:                  wakeWaitMS,
		LatencySumMs:                latencySum,
		InstanceID:                  pgtype.Text{String: req.GetInstanceId(), Valid: req.GetInstanceId() != ""},
		TraceInferred:               req.GetTraceInferred() && req.GetTraceId() != "", // ADR-1138: only meaningful on a trace id
		PlatformRefusal:             req.GetPlatformRefusal() && req.GetHttpStatus() >= 500,
		DeploymentPinned:            req.GetDeploymentPinned(),
		LongLived:                   req.GetLongLived(),
		GuestDurationMs:             int32(req.GetGuestDurationMs()),
		GuestCpuTimeMs:              int32(req.GetGuestCpuTimeMs()),
		GuestPeakRssMb:              int32(req.GetGuestPeakRssMb()),
		GuestResourceUsageAvailable: req.GetGuestResourceUsageAvailable(),
		GuestRuntime:                guestRuntime,
		GuestOutcome:                guestOutcome,
		GuestErrorClass:             guestErrorClass,
		FlagEvidenceJson:            flagEvidence,
		ContentOutcome:              contentOutcome,
		ConsumerID:                  consumerID,
		PlatformTenantID:            pgtype.UUID{Bytes: platformTenantUUID, Valid: platformTenantID != ""},
		NodeID:                      req.GetNodeId(),
		Region:                      req.GetRegion(),
		CommitSha:                   req.GetCommitSha(),
		DeploymentTag:               req.GetDeploymentTag(),
		DeploymentCreatedAt:         req.GetDeploymentCreatedAt(),
		ImageDigest:                 req.GetImageDigest(),
		SubjectDigest:               r.subjectDigest(ctx, accountID.String(), platformTenantID, count, req.GetSubjectHash()),
	}}
}

// subjectDigest is the stored digest of an exact row's end user
// (ADR-20261209093623 slice 3c). It is nil for a row without a tenant, a
// collapsed row or a store that cannot digest; a failure drops only the user,
// never the row.
func (r *requestTelemetryReceiver) subjectDigest(ctx context.Context, accountID, tenantID string, count int, hash string) []byte {
	if tenantID == "" || count != 1 || !api.ValidSubjectHash(hash) {
		return nil
	}
	digester, ok := r.store.(state.SubjectDigester)
	if !ok {
		return nil
	}
	digest, err := digester.SubjectDigest(ctx, accountID, hash)
	if err != nil {
		slog.WarnContext(ctx, "request telemetry subject digest unavailable", "err", err)
		return nil
	}
	return digest
}

// Unrecognized evidence from a gateway must not invalidate the request row.
func requestExecutionEvidence(req *apidpb.IncrementRequestTelemetryRequest) (string, string, int32) {
	path := req.GetExecutionPath()
	switch path {
	case "warm":
		return path, "", 0
	case "fresh_boot", "snapshot_restore":
		id, err := uuid.Parse(req.GetExecutionWakeId())
		wait := req.GetWakeWaitMs()
		if err == nil && id != uuid.Nil && wait >= 0 && wait <= 86_400_000 {
			return path, id.String(), wait
		}
	}
	return "", "", 0
}

// finishInsert sets the outcome of a row the plan keeps from its insert.
func (r *requestTelemetryReceiver) finishInsert(out *apidpb.IncrementRequestTelemetryResponse, insertErr error) {
	if insertErr != nil {
		// A constraint or CHECK violation (count >= 1, status BETWEEN
		// 100..599, ...) or any other failure is a db_error.
		r.observe(rtOutcomeDBError)
		out.Outcome = rtOutcomeDBError
		// The error was dropped silently: a CHECK rejecting every platform
		// cron row ('gregale-cron' ua_family) reset telemetry coverage every
		// 15 minutes and held every canary on the fleet, and only the
		// Postgres log said why (deploy-path probe 2026-11-21, R2-1).
		// One line a minute names the cause without flooding the log.
		now := time.Now().UnixNano()
		if last := r.dbErrorLoggedAt.Load(); now-last >= int64(time.Minute) && r.dbErrorLoggedAt.CompareAndSwap(last, now) {
			slog.Warn("request telemetry: insert rejected; the row is dropped and coverage may reset", "err", insertErr)
		}
		return
	}
	r.observe(RtOutcomeInserted)
	out.Outcome = RtOutcomeInserted
}

func validRequestTelemetryGuestRuntime(value string) bool {
	switch value {
	case "node22", "node24", "python312", "python313", "go124", "binary", "__unknown__":
		return true
	default:
		return false
	}
}

func validRequestTelemetryGuestOutcome(value string) bool {
	switch value {
	case "ok", "http_error", "handler_error", "timeout", "canceled", "missing":
		return true
	default:
		return false
	}
}

func validRequestTelemetryGuestErrorClass(value string) bool {
	switch value {
	case "", "http_5xx", "handler_exec", "handler_protocol", "timeout", "canceled":
		return true
	default:
		return false
	}
}

// invalid answers a row apid will never accept and names the reason in the
// log, at most once a minute, so a rejected row is no longer silent.
func (r *requestTelemetryReceiver) invalid(out *apidpb.IncrementRequestTelemetryResponse, reason string) *apidpb.IncrementRequestTelemetryResponse {
	r.observe(rtOutcomeInvalid)
	out.Outcome = rtOutcomeInvalid
	now := time.Now().UnixNano()
	if last := r.invalidLoggedAt.Load(); now-last >= int64(time.Minute) && r.invalidLoggedAt.CompareAndSwap(last, now) {
		slog.Warn("request telemetry row refused", "outcome", rtOutcomeInvalid, "reason", reason, "effect", "the gateway drops it as the app's loss")
	}
	return out
}

// observe is a nil-safe wrapper around the recorded counter.
func (r *requestTelemetryReceiver) observe(outcome string) {
	if r.ops == nil {
		return
	}
	r.ops.IncrementRequestTelemetryRecorded(outcome)
}

// RegisterRequestTelemetryReceiver binds the RequestTelemetryServer
// onto a gRPC server. Called from runRequestTelemetryServer in
// main.go alongside the other gRPC services.
func RegisterRequestTelemetryReceiver(s *grpc.Server, store RequestTelemetryStore, ops *wire.OpsMetrics, limiter *telemetryRateLimiter, enabled bool, opts ...RequestTelemetryOption) {
	receiver := NewRequestTelemetryReceiver(store, ops, limiter, enabled)
	for _, opt := range opts {
		if opt != nil {
			opt.applyRequestTelemetry(receiver)
		}
	}
	apidpb.RegisterRequestTelemetryServer(s, receiver)
}
