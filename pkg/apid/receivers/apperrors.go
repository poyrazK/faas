// apid-side gRPC handler for the AppErrors service (ADR-096).
// Wired by RegisterAppErrorsReceiver in cmd/apid/main.go onto a
// *grpc.Server that runAppErrorsServer owns.
//
// Direction: gatewayd-internal → apid. gatewayd-internal is the
// ONLY caller (CLAUDE.md ownership: apid is the sole writer to
// app_errors / app_error_requests; gatewayd-internal never opens
// a direct Postgres connection for this store).
//
// Wire discipline mirrors cmd/apid/advisory_receiver.go: errors
// map to gRPC codes (InvalidArgument / NotFound / ResourceExhausted
// / Internal), per-record outcomes ride on the response stream,
// transient DB failures do NOT abort the stream.

package receivers

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	apidpb "github.com/onebox-faas/faas/api/proto/onebox/faas/apid/v1"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/wire"
)

// Outcome strings ride on the IncrementAppErrorResponse stream
// from apid back to gatewayd-internal. The §12 metric
// faas_gateway_app_errors_recorded_total{outcome="..."} keys off
// these literals — they MUST stay aligned with the wire-side
// constants in pkg/wire/metrics.go (goconst-flagged so any drift
// breaks the lint gate).
const (
	OutcomeInserted        = "inserted"
	outcomeMerged          = "merged"
	outcomeRedactionFailed = "redaction_failed"
	outcomeRateLimited     = "rate_limited"
	OutcomeDBError         = "db_error"
)

// AppErrorsStore is the subset of pkg/state.Store the receiver
// needs (ADR-096 / IncrementAppError path). The interface is
// declared here so unit tests can substitute a fake without
// spinning a real Postgres pool.
type AppErrorsStore interface {
	IncrementAppError(ctx context.Context, arg sqlc.IncrementAppErrorParams) (bool, error)
	InsertAppErrorRequest(ctx context.Context, arg sqlc.InsertAppErrorRequestParams) error
}

// appErrorsReceiver is the in-package server implementation of
// apidpb.AppErrorsServer. Wired by RegisterAppErrorsReceiver
// onto a *grpc.Server.
//
// ops is the apid daemon's *wire.OpsMetrics; nil-safe so a unit
// test that doesn't wire metrics keeps building.
//
// enabled is the kill-switch (FAAS_APP_ERRORS_ENABLED). When
// false, IncrementAppError returns codes.Unavailable so the
// gateway stops sending. PR-A ships with this defaulting to
// false; PR-B flips it to true.
type appErrorsReceiver struct {
	apidpb.UnimplementedAppErrorsServer
	store              AppErrorsStore
	ops                *wire.OpsMetrics
	enabled            bool
	gate               IngestGate
	issueAppMu         sync.Mutex
	issueAppGates      map[string]*issueAppGate
	issueRetryMu       sync.Mutex
	issueRetryCount    int
	issueRetryApps     map[string]int
	issueRetryWaiting  int
	issueRetryWaitApps map[string]int
	issueRetryChanged  chan struct{}
	issueAttemptCount  int
	issueAttemptApps   map[string]int
	issuePending       []*apidpb.IncrementAppErrorRequest
	issuePendingApps   map[string]int
	// issueGrace holds HTTP 5xx records until this long after their request
	// so the app's exception report can claim them; zero records at once.
	issueGrace     time.Duration
	issueHeldCount int
	issueHeldApps  map[string]int
}

// NewAppErrorsReceiver wires a production receiver.
func NewAppErrorsReceiver(store AppErrorsStore, ops *wire.OpsMetrics, enabled bool) *appErrorsReceiver {
	return &appErrorsReceiver{store: store, ops: ops, enabled: enabled, issueAppGates: make(map[string]*issueAppGate), issueRetryApps: make(map[string]int), issueRetryWaitApps: make(map[string]int), issueRetryChanged: make(chan struct{}), issueAttemptApps: make(map[string]int), issuePendingApps: make(map[string]int)}
}

// IncrementAppError streams per-record error records from the
// gateway edge and writes each one via the dedupe-merge INSERT
// + the per-request row INSERT. The server commits each record
// inside its own transaction (per-record commit; load-bearing
// for the dedupe-merge semantics — see ADR-096 §3.5).
//
// Outcome ∈ {inserted, merged, redaction_failed, rate_limited,
// db_error}. The first two are success outcomes; the latter
// three are observability signals — the gateway MUST NOT retry
// on them (a retry would double-count).
func (a *appErrorsReceiver) IncrementAppError(stream apidpb.AppErrors_IncrementAppErrorServer) error {
	if !a.enabled {
		// Kill-switch: refuse the stream so the gateway stops
		// sending. Cancelling the context here drops any in-flight
		// records without committing them.
		return status.Error(codes.Unavailable, "app_errors disabled by FAAS_APP_ERRORS_ENABLED")
	}
	for {
		req, err := wire.RecvUntilDone(stream.Context(), stream.Recv)
		if err != nil {
			// io.EOF or context cancel: end of stream.
			//nolint:nilerr // io.EOF on stream.Recv is the canonical "client half-closed" signal — returning nil closes the stream cleanly without surfacing the EOF as an error.
			return nil
		}
		// A record already read is written and answered even once apid
		// starts stopping: the gateway must not retry a db_error, so a
		// drain-cancelled write would lose it.
		work := wire.StreamWorkContext(stream.Context())
		release, err := a.gate.acquire(work)
		if err != nil {
			return err
		}
		out := a.HandleOne(work, req)
		release()
		if err := stream.Send(out); err != nil {
			// Stream is broken; bail. The gateway will observe
			// the drop on its side.
			return err
		}
	}
}

// handleOne processes a single record and returns the per-record
// outcome. Never returns an error — every failure path maps to
// one of the closed outcome strings, with the matching metric
// increment.
//
// Returns a non-nil IncrementAppErrorResponse for every record;
// callers must Send() unconditionally.
func (a *appErrorsReceiver) HandleOne(ctx context.Context, req *apidpb.IncrementAppErrorRequest) *apidpb.IncrementAppErrorResponse {
	req = normalizeAppErrorSample(req)
	out := &apidpb.IncrementAppErrorResponse{Fingerprint: req.GetFingerprint()}

	// ---- 1. Validate ----
	if err := validateIncrementRequest(req); err != nil {
		// Treat as redaction_failed (it's not — but the gateway
		// MUST NOT retry on InvalidArgument, and the metric
		// signal belongs on the same counter).
		a.observe(outcomeRedactionFailed)
		out.Outcome = outcomeRedactionFailed
		return out
	}

	return a.handleValidatedAppError(ctx, req, out)
}

func normalizeAppErrorSample(req *apidpb.IncrementAppErrorRequest) *apidpb.IncrementAppErrorRequest {
	// Older gateways can send a redacted sample larger than the wire cap.
	// Preserve those bounded records and reserve the PostgreSQL text header.
	if req != nil && len(req.GetSampleMessage()) > api.AppErrorsSampleMessageCapBytes-4 && len(req.GetSampleMessage()) <= 8*1024 {
		req = proto.Clone(req).(*apidpb.IncrementAppErrorRequest)
		req.SampleMessage = safetext.Truncate(req.SampleMessage, api.AppErrorsSampleMessageCapBytes-4)
		found := false
		for _, name := range req.RedactionsApplied {
			if name == "truncated" {
				found = true
				break
			}
		}
		if !found {
			req.RedactionsApplied = append(req.RedactionsApplied, "truncated")
		}
	}
	return req
}

func (a *appErrorsReceiver) handleValidatedAppError(ctx context.Context, req *apidpb.IncrementAppErrorRequest, out *apidpb.IncrementAppErrorResponse) *apidpb.IncrementAppErrorResponse {
	// ---- 2. Resolve UUIDs ----
	accountID, err := uuid.Parse(req.GetAccountId())
	if err != nil {
		a.observe(outcomeRedactionFailed)
		out.Outcome = outcomeRedactionFailed
		return out
	}
	appID, err := uuid.Parse(req.GetAppId())
	if err != nil {
		a.observe(outcomeRedactionFailed)
		out.Outcome = outcomeRedactionFailed
		return out
	}
	var deploymentUUID state.UUID // NULL when empty
	if req.GetDeploymentId() != "" {
		deploymentID, err := uuid.Parse(req.GetDeploymentId())
		if err != nil {
			a.observe(outcomeRedactionFailed)
			out.Outcome = outcomeRedactionFailed
			return out
		}
		deploymentUUID = state.NewPgtypeUUID(deploymentID)
	}

	// ---- 3. Convert received_at ----
	receivedAtMS := req.GetReceivedAtUnixMs()
	receivedAt := state.NewPgtypeTime(msToTime(receivedAtMS))
	requestID := newRowID()
	if parsed, parseErr := uuid.Parse(req.GetRequestId()); parseErr == nil {
		requestID = parsed
	}

	// Issues have their own retention and quotas. Do not gate them on the
	// legacy aggregate or its optional per-request detail row.
	out.IssueHandoff = a.enqueueHTTPIssue(req) //nolint:contextcheck // Bounded issue delivery must outlive the request stream.

	// ---- 4. IncrementAppError (dedupe-merge INSERT) ----
	//
	// The SQL handles count + last_seen_at via ON CONFLICT DO
	// UPDATE; the params struct only carries the first_seen_at
	// fallback (used when the INSERT fires). See pkg/state/queries.sql
	// IncrementAppError for the full shape.
	//
	// inserted tells us whether the row was a fresh INSERT (true)
	// or an ON CONFLICT DO UPDATE (false) — Postgres exposes this
	// via the canonical (xmax = 0) trick on the RETURNING clause.
	// The wire-side outcome distinguishes "inserted" from
	// "merged" so the gateway can update its in-process LRU
	// freshness on the merge path.
	// A gateway folds an app's repeats of one error into a few records per
	// flush; count says how many requests this one stands for. An older
	// gateway sends 0 for its one request (bug hunt 2026-10-28 H41).
	count := req.GetCount()
	if count < 1 {
		count = 1
	}
	inserted, incErr := a.store.IncrementAppError(ctx, sqlc.IncrementAppErrorParams{
		Count:                   count,
		ID:                      state.NewPgtypeUUID(newRowID()),
		AccountID:               state.NewPgtypeUUID(accountID),
		AppID:                   state.NewPgtypeUUID(appID),
		DeploymentID:            deploymentUUID,
		Fingerprint:             req.GetFingerprint(),
		Route:                   req.GetRouteTemplate(),
		HttpStatus:              int32(req.GetHttpStatus()),
		ErrorClass:              req.GetErrorClass(),
		SampleMessage:           req.GetSampleMessage(),
		FirstSeenAt:             receivedAt,
		LastInstanceID:          req.GetInstanceId(),
		LastNodeID:              req.GetNodeId(),
		LastRegion:              req.GetRegion(),
		LastCommitSha:           req.GetCommitSha(),
		LastDeploymentTag:       req.GetDeploymentTag(),
		LastDeploymentCreatedAt: req.GetDeploymentCreatedAt(),
		LastImageDigest:         req.GetImageDigest(),
	})
	if incErr != nil {
		if isConstraintViolation(incErr) {
			a.observe(OutcomeDBError)
			out.Outcome = OutcomeDBError
			return out
		}
		if isPgNotFound(incErr) {
			// FK violation: app_id or account_id is gone.
			// Treat as a benign no-op so the gateway doesn't
			// retry forever.
			a.observe(outcomeRedactionFailed)
			out.Outcome = outcomeRedactionFailed
			return out
		}
		a.observe(OutcomeDBError)
		out.Outcome = OutcomeDBError
		return out
	}

	// ---- 5. Insert the per-request row ----
	//
	// app_error_requests is per-request; the INSERT takes the
	// request_id (RequestID), a fresh row id (ID), and the
	// route template as `Route` (the SQL column name in
	// migrations/00222_app_errors.sql is route_template).
	// app_error_requests.redactions is NOT NULL DEFAULT '{}', but an
	// empty proto repeated field decodes to nil, which pgx sends as NULL:
	// every error without a redaction (nearly all of them) failed this
	// insert, so the customer drill-down stayed empty.
	// A count-only record, or an error group already holding the plan's
	// request rows, stores no request row (bug hunt 2026-10-28 H41).
	if req.GetRequestRowOmitted() || a.requestRowsFull(ctx, accountID, appID, req.GetFingerprint()) {
		return a.finish(out, inserted)
	}
	redactions := req.GetRedactionsApplied()
	if redactions == nil {
		redactions = []string{}
	}
	reqErr := a.store.InsertAppErrorRequest(ctx, sqlc.InsertAppErrorRequestParams{
		ID:                  state.NewPgtypeUUID(newRowID()),
		AccountID:           state.NewPgtypeUUID(accountID),
		AppID:               state.NewPgtypeUUID(appID),
		Fingerprint:         req.GetFingerprint(),
		RequestID:           state.NewPgtypeUUID(requestID),
		ReceivedAt:          receivedAt,
		Route:               req.GetRouteTemplate(),
		HttpStatus:          int32(req.GetHttpStatus()),
		ErrorClass:          req.GetErrorClass(),
		SampleMessage:       "",
		DeploymentID:        deploymentUUID,
		HeadersSample:       headersSampleJSONB(req.GetHeadersSampleJson()),
		Redactions:          redactions,
		InstanceID:          req.GetInstanceId(),
		NodeID:              req.GetNodeId(),
		Region:              req.GetRegion(),
		CommitSha:           req.GetCommitSha(),
		DeploymentTag:       req.GetDeploymentTag(),
		DeploymentCreatedAt: req.GetDeploymentCreatedAt(),
		ImageDigest:         req.GetImageDigest(),
	})
	if reqErr != nil {
		// app_errors row was committed but the request row
		// failed. Count this as db_error; the next retention
		// purge will reconcile the count drift.
		a.observe(OutcomeDBError)
		out.Outcome = OutcomeDBError
		return out
	}

	return a.finish(out, inserted)
}

// requestRowsFull reports whether an error group already keeps the account
// plan's AppErrorsMaxRequestRowsPerFingerprint request rows. The cap was
// declared but never read, so each erroring request added a row for the
// retention window (bug hunt 2026-10-28 H41). A store that cannot count, or
// a failed read, keeps the row.
func (a *appErrorsReceiver) requestRowsFull(ctx context.Context, accountID, appID uuid.UUID, fingerprint string) bool {
	counter, ok := a.store.(state.AppErrorRequestCounter)
	if !ok {
		return false
	}
	owners, ok := a.store.(interface {
		state.AppOwnerReader
		AppByID(context.Context, string) (state.App, error)
	})
	if !ok {
		return false
	}
	// The cap is the app owner's plan (ADR-20261109153000): an app an
	// organization owns follows the organization's plan.
	app, err := owners.AppByID(ctx, appID.String())
	if err != nil {
		return false
	}
	acct, err := state.AppResourceAccount(ctx, owners, app)
	if err != nil {
		return false
	}
	rows, err := counter.CountAppErrorRequestsForFingerprint(ctx, sqlc.CountAppErrorRequestsForFingerprintParams{
		AccountID: state.NewPgtypeUUID(accountID), AppID: state.NewPgtypeUUID(appID), Fingerprint: fingerprint,
	})
	return err == nil && rows >= int64(acct.Plan.AppErrorsMaxRequestRowsPerFingerprint())
}

// finish records a written record's outcome.
func (a *appErrorsReceiver) finish(out *apidpb.IncrementAppErrorResponse, inserted bool) *apidpb.IncrementAppErrorResponse {
	a.observe("ok")
	if inserted {
		out.Outcome = OutcomeInserted
		out.DedupeMerged = false
	} else {
		out.Outcome = outcomeMerged
		out.DedupeMerged = true
		// Bump the unlabelled dedupe-merge counter so the §12
		// "dedupe-effectiveness" panel sees the split between
		// fresh inserts and ON CONFLICT hits.
		if a.ops != nil {
			a.ops.ObserveAppErrorsDedupeMerge()
		}
	}
	return out
}

// observe is a nil-safe wrapper around ObserveAppErrorsRecorded.
func (a *appErrorsReceiver) observe(outcome string) {
	if a.ops == nil {
		return
	}
	a.ops.ObserveAppErrorsRecorded(outcome)
}

// validateIncrementRequest enforces the wire invariants. Returns
// nil on success; a non-nil status error otherwise.
// headersSampleJSONB maps the gateway's headers sample onto the nullable
// jsonb column. The gateway sends an empty sample for every occurrence after
// a fingerprint's first (only the first sample is kept), and Postgres rejects
// an empty string as jsonb. That failed the per-request insert, so on
// production-us 479 of 486 5xx observations lost their drill-down row and
// never reached Issues (hunt #9). An empty sample is NULL.
func headersSampleJSONB(sample string) []byte {
	if sample == "" {
		return nil
	}
	return []byte(sample)
}

func validateIncrementRequest(req *apidpb.IncrementAppErrorRequest) error {
	if req == nil {
		return status.Error(codes.InvalidArgument, "nil request")
	}
	if req.GetAccountId() == "" {
		return status.Error(codes.InvalidArgument, "account_id required")
	}
	if req.GetAppId() == "" {
		return status.Error(codes.InvalidArgument, "app_id required")
	}
	if req.GetRouteTemplate() == "" {
		return status.Error(codes.InvalidArgument, "route_template required")
	}
	if req.GetFingerprint() == "" {
		return status.Error(codes.InvalidArgument, "fingerprint required")
	}
	if req.GetErrorClass() == "" {
		return status.Error(codes.InvalidArgument, "error_class required")
	}
	st := req.GetHttpStatus()
	if st < 400 || st > 599 {
		return status.Errorf(codes.InvalidArgument, "http_status %d out of range [400..599]", st)
	}
	if len(req.GetFingerprint()) != 64 {
		return status.Errorf(codes.InvalidArgument, "fingerprint must be 64 hex chars, got %d", len(req.GetFingerprint()))
	}
	if n := len(req.GetIssueTimeBuckets()); n != 0 && n != 1000 {
		return status.Error(codes.InvalidArgument, "HTTP time buckets must contain exactly 1,000 millisecond counters")
	}
	// sample_message cap matches limits.AppErrorsSampleMessageCapBytes.
	if len(req.GetSampleMessage()) > api.AppErrorsSampleMessageCapBytes {
		return status.Errorf(codes.InvalidArgument, "sample_message too large: %d > %d",
			len(req.GetSampleMessage()), api.AppErrorsSampleMessageCapBytes)
	}
	// headers_sample is a JSON object; cap at 8 KiB.
	if len(req.GetHeadersSampleJson()) > 8*1024 {
		return status.Errorf(codes.InvalidArgument, "headers_sample too large: %d > 8192",
			len(req.GetHeadersSampleJson()))
	}
	if req.GetHeadersSampleJson() != "" {
		// Cheap parse — reject anything that isn't an object.
		var raw map[string]any
		if err := json.Unmarshal([]byte(req.GetHeadersSampleJson()), &raw); err != nil {
			return status.Errorf(codes.InvalidArgument, "headers_sample not valid JSON object: %v", err)
		}
		if len(raw) > 8 {
			return status.Errorf(codes.InvalidArgument, "headers_sample has %d keys; max 8", len(raw))
		}
	}
	return nil
}

// isConstraintViolation returns true if err is a Postgres CHECK /
// UNIQUE / FK violation (sqlstate 23xxx). Used to distinguish
// "real bad input" from "transient DB blip".
func isConstraintViolation(err error) bool {
	if err == nil {
		return false
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return len(pgErr.Code) >= 2 && pgErr.Code[:2] == "23"
	}
	return false
}

// isPgNotFound is the cmd/apid-side helper for "row not found".
// Mirrors pkg/state.isStateNotFound. Kept local so we don't add a
// cross-package dependency for a single error string.
func isPgNotFound(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return true
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "P0002" // no_data_found (raise)
	}
	if errors.Is(err, state.ErrNotFound) {
		return true
	}
	return false
}

// RegisterAppErrorsReceiver binds the AppErrorsServer onto a gRPC
// server. Called from runAppErrorsServer in main.go alongside the
// other gRPC services (Advisory etc).
func RegisterAppErrorsReceiver(s *grpc.Server, store AppErrorsStore, ops *wire.OpsMetrics, enabled bool, gate ...IngestGate) {
	receiver := NewAppErrorsReceiver(store, ops, enabled)
	receiver.issueGrace = httpIssueExceptionGrace
	if len(gate) > 0 {
		receiver.gate = gate[0]
	}
	apidpb.RegisterAppErrorsServer(s, receiver)
}

// newRowID returns a fresh UUID for the row's id column.
// app_errors.id and app_error_requests.id are uuid PKs; the
// column type is uuid (NOT NULL DEFAULT gen_random_uuid()) so
// callers may also rely on the DB-side default. We pre-populate
// here so the dedupe-merge path can route via the same ID
// shape (idempotent retries).
func newRowID() uuid.UUID { return uuid.New() }

// msToTime converts a unix-ms timestamp (the proto wire format)
// into a time.Time. Negative or zero returns the zero time so
// the caller's pgtype.Timestamptz surfaces as NULL.
func msToTime(ms int64) (t time.Time) {
	if ms <= 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}
