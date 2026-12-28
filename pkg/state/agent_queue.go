package state

// ADR-20261214193800. Correlate a RAP call with the existing production
// queue transaction. No queue payload or bearer receipt goes in the call log.
import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agentinbox"
	"github.com/onebox-faas/faas/pkg/agentpayload"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/operations"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

const (
	AgentEnqueue                 = "enqueue"
	AgentEnqueueAfter            = "enqueue_after"
	AgentGetWorkDependencies     = "get_work_dependencies"
	AgentGetDependencyResults    = "get_dependency_results"
	AgentPublishWorkArtifact     = "publish_work_artifact"
	AgentListDependencyArtifacts = "list_dependency_artifacts"
	AgentGetArtifactLineage      = "get_artifact_lineage"
	AgentGetWorkContract         = "get_work_contract"
	AgentValidateWorkOutput      = "validate_work_output"
	AgentGetWorkValidationErrors = "get_work_validation_errors"
	AgentCancelWork              = "cancel_work"
	AgentClaimWork               = "claim_work"
	AgentExtendWork              = "extend_work"
	AgentCompleteWork            = "complete_work"
	AgentRetryWork               = "retry_work"
	AgentQueueStatus             = "queue_status"
	AgentEnqueueBatch            = "enqueue_batch"
	AgentGetWorkResult           = "get_work_result"
	AgentGetBatch                = "get_batch"
	AgentWaitForResults          = "wait_for_results"
	AgentCancelBatch             = "cancel_batch"
	AgentListFailedWork          = "list_failed_work"
	AgentGetWorkFailure          = "get_work_failure"
	AgentReplayWork              = "replay_work"
	AgentReplayFailedBatch       = "replay_failed_batch"
	AgentCheckpointWork          = "checkpoint_work"
	AgentGetWorkCheckpoint       = "get_work_checkpoint"
	AgentGetWorkProgress         = "get_work_progress"
	AgentClearWorkCheckpoint     = "clear_work_checkpoint"
)

var (
	ErrAgentQueueStale   = errors.New("claim expired, already settled or owned by a different thread")
	ErrAgentQueuePayload = errors.New("queue payload exceeds the agent result limit. Use a smaller JSON value or a native queue consumer")
	ErrAgentQueueCall    = errors.New("queue tool call ID already used with different arguments or authority")
)

type AgentQueueRequest struct {
	payloads                        agentpayload.Keys // supplied by the store, never serialized
	AccountID, EndpointID, ThreadID string
	IssuerOrg, IssuerAccount        string
	IssuerRevision                  int64
	IssuedAt                        time.Time `json:"-"`
	RevokedBefore                   time.Time `json:"-"`
	CallID                          string
	ProviderCallID                  *string
	Operation, Queue, ClaimID       string
	Payload                         json.RawMessage
	Visibility, Wait, Delay         int32
	Reason                          string
	// Omit new fields to preserve request hashes for existing queue calls.
	Items             []json.RawMessage `json:",omitempty"`
	Result            json.RawMessage   `json:",omitempty"`
	ResultSchema      json.RawMessage   `json:",omitempty"`
	RequiredArtifacts []string          `json:",omitempty"`
	ArtifactIDs       []string          `json:",omitempty"`
	OutputName        string            `json:",omitempty"`
	BatchID           string            `json:",omitempty"`
	MessageIDs        []string          `json:",omitempty"`
	Mode              string            `json:",omitempty"`
	After             int               `json:",omitempty"`
	InputArtifactIDs  [][]string        `json:",omitempty"`
	ShareArtifacts    bool              `json:",omitempty"`
	BeforeMessageID   string            `json:",omitempty"`
	BeforeAttemptID   int64             `json:",omitempty"`
	ReplayGeneration  *int64            `json:",omitempty"`
	Checkpoint        json.RawMessage   `json:",omitempty"`
	IfVersion         *int64            `json:",omitempty"`
	Completed         int32             `json:",omitempty"`
	Total             int32             `json:",omitempty"`
	// Set by the delivery worker only, from a previously parked call.
	ResumeID string `json:"-"`
	// MissionWorkID is an enqueue's reservation on the calling thread's
	// mission (ADR-20261218143724 slice 1b), or "".
	MissionWorkID string `json:"-"`
}

type AgentQueueResult struct {
	Queue               string                     `json:"queue"`
	Status              string                     `json:"status"`
	MessageID           string                     `json:"message_id,omitempty"`
	ClaimID             string                     `json:"claim_id,omitempty"`
	Payload             json.RawMessage            `json:"payload,omitempty"`
	Attempt             int                        `json:"attempt,omitempty"`
	ExpiresAt           *time.Time                 `json:"expires_at,omitempty"`
	RetainUntilUnix     int64                      `json:"retain_until_unix,omitempty"`
	RetryAt             *time.Time                 `json:"retry_at,omitempty"`
	Counts              *AgentQueueCounts          `json:"counts,omitempty"`
	BatchID             string                     `json:"batch_id,omitempty"`
	MessageIDs          []string                   `json:"message_ids,omitempty"`
	Summary             *AgentWorkSummary          `json:"summary,omitempty"`
	Items               []AgentWorkItem            `json:"items,omitempty"`
	NextAfter           int                        `json:"next_after,omitempty"`
	InputArtifactIDs    []string                   `json:"input_artifact_ids,omitempty"`
	Failures            []AgentWorkFailure         `json:"failures,omitempty"`
	History             []AgentWorkFailureAttempt  `json:"history,omitempty"`
	NextBeforeMessageID string                     `json:"next_before_message_id,omitempty"`
	NextBeforeAttemptID int64                      `json:"next_before_attempt_id,omitempty"`
	Skipped             int                        `json:"skipped,omitempty"`
	Progress            *AgentWorkProgress         `json:"progress,omitempty"`
	Checkpoint          json.RawMessage            `json:"checkpoint,omitempty"`
	Dependencies        []AgentWorkItem            `json:"dependencies,omitempty"`
	PublicationID       string                     `json:"publication_id,omitempty"`
	Artifacts           []AgentWorkPublication     `json:"artifacts,omitempty"`
	HasContract         bool                       `json:"has_contract,omitempty"`
	ResultSchema        json.RawMessage            `json:"result_schema,omitempty"`
	RequiredArtifacts   []string                   `json:"required_artifacts,omitempty"`
	ValidationErrors    *AgentWorkValidationErrors `json:"validation_errors,omitempty"`
}

type AgentQueueCounts struct {
	Pending        int64 `json:"pending"`
	Delayed        int64 `json:"delayed"`
	InFlight       int64 `json:"in_flight"`
	DeadLetter     int64 `json:"dead_letter"`
	MaxConcurrency int32 `json:"max_concurrency"`
}

func agentQueueTime(t time.Time) pgtype.Timestamptz {
	return pgtype.Timestamptz{Time: t.UTC(), Valid: true}
}

func agentQueueRoute(ctx context.Context, db sqlc.DBTX, in AgentQueueRequest) (sqlc.AgentQueueRouteRow, error) {
	// Pool assignment reads always use the current queue name. Only a
	// matching receipt in either call table can supply a prior binding.
	op := AgentQueueReceiptOperation(in.Operation)
	if in.ResumeID != "" || in.Operation == AgentClaimWork && strings.HasPrefix(in.ThreadID, poolThreadPrefix) {
		op = ""
	}
	row, err := sqlc.New().AgentQueueRoute(ctx, db, sqlc.AgentQueueRouteParams{
		ToolCallID: in.CallID, ReceiptOperation: op,
		AccountID: mustPgUUID(in.AccountID), EndpointID: mustPgUUID(in.EndpointID), QueueName: in.Queue,
		ThreadID: in.ThreadID, IssuedAt: agentQueueTime(in.IssuedAt)})
	return row, mapErr(err)
}

// WithAgentPayloadKeys returns an agent queue store sharing the same pool.
func (s *PgStore) WithAgentPayloadKeys(keys agentpayload.Keys) *PgStore {
	store := *s
	store.agentPayloads = keys
	return &store
}

func (s *PgStore) AgentQueue(ctx context.Context, in AgentQueueRequest) (AgentQueueResult, error) {
	in.payloads = s.agentPayloads
	var out AgentQueueResult
	if !canonicalStateUUID(in.AccountID) || !canonicalStateUUID(in.EndpointID) || !api.ValidQueueBindingName(in.Queue) ||
		in.ThreadID == "" || in.CallID == "" || !in.IssuedAt.After(in.RevokedBefore) {
		return out, ErrInvalidArgument
	}
	// Release resolution can take its own snapshot. Do it before taking a
	// connection for admission, then recheck the immutable binding identity.
	var prepared Invocation
	var err error
	if in.Operation == AgentEnqueue || in.Operation == AgentEnqueueBatch || in.Operation == AgentEnqueueAfter {
		if err = prepareWorkContract(&in); err != nil {
			return out, err
		}
		if err = validateAgentEnqueue(in); err != nil {
			return out, err
		}
		prepared, err = s.prepareAgentEnqueue(ctx, in)
		if err != nil {
			return out, err
		}
	} else if in.ResultSchema != nil || in.RequiredArtifacts != nil {
		return out, ErrInvalidArgument
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		q := sqlc.New()
		recoveryRead := in.Operation == AgentListFailedWork || in.Operation == AgentGetWorkFailure
		readOnly := recoveryRead || in.Operation == AgentQueueStatus || in.Operation == AgentGetWorkResult ||
			in.Operation == AgentGetBatch || in.Operation == AgentGetWorkProgress || in.Operation == AgentGetWorkDependencies ||
			in.Operation == AgentGetArtifactLineage
		if !readOnly {
			if err := q.LockAgentQueueCalls(ctx, tx, in.AccountID); err != nil {
				return err
			}
		}
		route, err := agentQueueRoute(ctx, tx, in)
		if err != nil {
			return err
		}
		account, err := queuePolicyAccountDB(ctx, tx, in.AccountID, route.AppID.String(), !readOnly)
		if err != nil {
			return err
		}
		limits, ok := api.LimitsFor(account.Plan)
		if !ok || !account.Active() || limits.MaxQueueDepth <= 0 {
			return ErrConflict
		}
		if in.Operation == AgentQueueStatus {
			out, err = agentQueueStatus(ctx, tx, in, route)
			return err
		}
		if recoveryRead {
			out, err = readAgentFailures(ctx, tx, in, route)
			return err
		}
		if in.Operation == AgentGetWorkDependencies {
			out, err = readWorkDependencies(ctx, tx, in, route)
			return err
		}
		if in.Operation == AgentGetArtifactLineage {
			out, err = readArtifactLineage(ctx, tx, in, route)
			return err
		}
		if readOnly {
			out, err = readAgentWork(ctx, tx, in, route)
			return err
		}
		binding, err := q.QueueLeaseLockBinding(ctx, tx, sqlc.QueueLeaseLockBindingParams{
			AccountID: mustPgUUID(in.AccountID), AppID: route.AppID, QueueName: route.QueueName})
		if err != nil {
			return mapErr(err)
		}
		if binding.ID != route.BindingID {
			return ErrNotFound
		}
		if in.Operation == AgentClaimWork && strings.HasPrefix(in.ThreadID, poolThreadPrefix) {
			out, err = assignedPoolWork(ctx, tx, in, route)
			return err
		}
		// Checkpoint reads need the same lease locks as writes. Never put
		// intermediate state in the queue call log or on a claim receipt.
		if in.Operation == AgentGetWorkCheckpoint {
			out, err = agentWorkCheckpoint(ctx, tx, in, route)
			return err
		}
		if in.Operation == AgentGetWorkContract || in.Operation == AgentGetWorkValidationErrors {
			out, err = readAgentWorkContract(ctx, tx, in, route)
			return err
		}
		if in.Operation == AgentGetDependencyResults {
			out, err = readClaimDependencies(ctx, tx, in, route)
			return err
		}
		if in.Operation == AgentListDependencyArtifacts {
			out, err = listDependencyArtifacts(ctx, tx, in, route)
			return err
		}
		switch in.Operation {
		case AgentReplayWork, AgentReplayFailedBatch:
			out, err = replayAgentFailures(ctx, tx, in, route, account)
		case AgentWaitForResults, AgentCancelBatch, AgentCancelWork:
			out, err = agentResultWrite(ctx, tx, in, route)
		default:
			out, err = s.agentQueueWrite(ctx, tx, in, route, account, prepared)
		}
		return err
	})
	return out, err
}

func agentQueueStatus(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, r sqlc.AgentQueueRouteRow) (AgentQueueResult, error) {
	stats, err := sqlc.New().AgentQueueDepth(ctx, tx, sqlc.AgentQueueDepthParams{
		AppID: r.AppID, AccountID: mustPgUUID(in.AccountID), BindingID: r.BindingID, QueueName: in.Queue})
	if err != nil {
		return AgentQueueResult{}, err
	}
	return AgentQueueResult{Queue: in.Queue, Status: "active", Counts: &AgentQueueCounts{
		Pending: stats.Pending, Delayed: stats.Delayed, InFlight: stats.InFlight, DeadLetter: stats.DeadLetter, MaxConcurrency: r.MaxConcurrency}}, nil
}

func (s *PgStore) prepareAgentEnqueue(ctx context.Context, in AgentQueueRequest) (Invocation, error) {
	r, err := agentQueueRoute(ctx, s.pool, in)
	if err != nil {
		return Invocation{}, err
	}
	// A committed submission needs no new release resolution. Keep the
	// original request untouched for the receipt hash. Under the account
	// lock, only a matching receipt can succeed without a prepared job.
	if r.ReceiptReplay {
		return Invocation{}, nil
	}
	headers, err := api.WithAsyncHop(nil, api.NextAsyncHop(""))
	if err != nil {
		return Invocation{}, err
	}
	inv := Invocation{AccountID: in.AccountID, AppID: r.AppID.String(), Source: InvocationQueue, QueueBindingID: r.BindingID.String(),
		QueueName: in.Queue, Headers: headers, Payload: in.Payload, AdmissionUnlocked: true}
	if in.Operation == AgentEnqueueBatch {
		inv.Payload = in.Items[0]
	}
	inv, _, err = ResolveInvocationVersion(ctx, s, inv)
	if err != nil {
		return Invocation{}, err
	}
	if err = validateInvocationWorkEnvironment(ctx, s, inv, false); err != nil {
		return Invocation{}, err
	}
	inv, _, err = resolveInvocationEnvironmentAdmission(ctx, s, inv)
	return inv, err
}

func enqueueAgentMessage(ctx context.Context, tx pgx.Tx, r sqlc.AgentQueueRouteRow, limits api.Limits, inv Invocation, now time.Time) (AgentQueueResult, error) {
	var out AgentQueueResult
	if inv.QueueBindingID != r.BindingID.String() || inv.AppID != r.AppID.String() || !invocationBoundQueueShape(inv) || invocationStageScope(inv.DeploymentScope) {
		return out, ErrNotFound
	}
	if len(inv.Payload) == 0 || len(inv.Payload) > api.AgentQueuePayloadBytes || len(inv.Payload) > int(limits.MaxSourceBytesPerInvocation) {
		return out, ErrAgentQueuePayload
	}
	policy := r.RetryPolicy
	if len(policy) == 0 || string(policy) == "{}" {
		policy = r.AppRetryPolicy
	}
	var retry api.RetryPolicyDTO
	if err := json.Unmarshal(policy, &retry); err != nil {
		return out, err
	}
	retry.MaxAttempts = api.EffectiveRetryMaxAttempts(retry.MaxAttempts, limits.MaxQueueAttempts)
	var err error
	inv.RetryPolicyJSON, err = json.Marshal(retry)
	if err != nil {
		return out, err
	}
	inv.DueAt = now
	inv.AdmissionMaxPending = limits.MaxQueueDepth
	inv.AdmissionMaxBacklogBytes = limits.MaxQueueBacklogBytesPerAccount
	if err := checkInvocationAdmissionDepthDB(ctx, tx, inv); err != nil {
		return out, err
	}
	msg, err := enqueueInvocationRow(ctx, tx, inv)
	if err != nil {
		var pg *pgconn.PgError
		if errors.As(err, &pg) && (pg.Code == "22P02" || pg.Code == "22P05" || pg.Code == "22003") {
			return out, ErrAgentQueuePayload
		}
		return out, err
	}
	// PostgreSQL can expand JSON exponents. Reject a message that would
	// block an agent consumer after normalization.
	if _, err := agentQueuePayload(msg.Payload); err != nil {
		return out, err
	}
	return AgentQueueResult{Queue: inv.QueueName, Status: "queued", MessageID: msg.ID}, nil
}

// Keep the typed envelope byte-compatible with older replicas. Only raw
// JSON fields retain the caller's key order. Work on a copy so hashing
// never rewrites queue payloads, validation inputs or stored results.
func canonicalQueueRequest(in AgentQueueRequest) ([]byte, error) {
	in.Items = slices.Clone(in.Items)
	fields := []*json.RawMessage{&in.Payload, &in.Result, &in.ResultSchema, &in.Checkpoint}
	for i := range in.Items {
		fields = append(fields, &in.Items[i])
	}
	for _, field := range fields {
		if *field == nil {
			continue
		}
		raw, err := operations.CanonicalJSON(*field)
		if err != nil {
			return nil, err
		}
		*field = raw
	}
	return json.Marshal(in)
}

func (s *PgStore) agentQueueWrite(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, r sqlc.AgentQueueRouteRow, acct Account, prepared Invocation) (AgentQueueResult, error) {
	var out AgentQueueResult
	q := sqlc.New()
	clock, err := q.QueueLeaseClock(ctx, tx)
	if err != nil {
		return out, err
	}
	now := clock.Time.UTC()
	raw, err := json.Marshal(in)
	if err != nil {
		return out, ErrInvalidArgument
	}
	// Retain the exact legacy fingerprint on read, including for older
	// receipts whose original JSON exceeded today's canonicalization limits.
	legacy := sha256.Sum256(raw)
	canonical, canonicalErr := canonicalQueueRequest(in)
	hash := sha256.Sum256(canonical)
	call, err := q.AgentQueueCallByKey(ctx, tx, sqlc.AgentQueueCallByKeyParams{EndpointID: mustPgUUID(in.EndpointID), ThreadID: in.ThreadID, ToolCallID: in.CallID})
	switch {
	case err == nil:
		if !sameAgentQueueRoute(call, r, in) || (!bytes.Equal(legacy[:], call.RequestHash) && (canonicalErr != nil || !bytes.Equal(hash[:], call.RequestHash))) {
			return out, ErrAgentQueueCall
		}
		if in.ResumeID != "" && (in.ResumeID != call.ID.String() || !call.NextAttemptAt.Valid) {
			return out, ErrNotFound
		}
		if len(call.Receipt) > 0 {
			return readAgentQueueReceipt(ctx, tx, in, call, false)
		}
		if in.ResumeID == "" {
			return AgentQueueResult{Status: "waiting"}, nil
		}
	case !errors.Is(err, pgx.ErrNoRows):
		return out, err
	case in.ResumeID != "" || r.ReceiptReplay:
		return out, ErrNotFound
	default:
		if canonicalErr != nil {
			return out, ErrInvalidArgument
		}
		call, err = insertAgentQueueCall(ctx, tx, in, r, now, hash[:])
		if err != nil {
			return out, err
		}
	}
	var fingerprint []byte
	switch in.Operation {
	case AgentEnqueue, AgentEnqueueBatch:
		out, err = enqueueAgentWork(ctx, tx, in, r, api.MustLimitsFor(acct.Plan), prepared, now, call.ID)
	case AgentEnqueueAfter:
		out, err = enqueueAfter(ctx, tx, in, r, api.MustLimitsFor(acct.Plan), prepared, now, call.ID)
	case AgentPublishWorkArtifact:
		out, err = stageWorkArtifact(ctx, tx, in, r)
	case AgentClaimWork:
		out, fingerprint, err = claimAgentMessage(ctx, tx, call, in, now)
	case AgentExtendWork, AgentCompleteWork, AgentRetryWork, AgentValidateWorkOutput:
		out, err = s.settleAgentMessage(ctx, tx, in, r, acct, now)
	case AgentCheckpointWork, AgentClearWorkCheckpoint:
		out, err = agentWorkCheckpoint(ctx, tx, in, r)
	default:
		return out, ErrInvalidArgument
	}
	if err == nil && in.MissionWorkID != "" && (out.MessageID != "" || len(out.MessageIDs) > 0) {
		err = recordMissionJobs(ctx, tx, in, out)
	}
	if err != nil {
		return out, err
	}
	// Let runtimes avoid revoking the producer or worker immediately after
	// answering. These timestamps never extend the underlying authority.
	switch out.Status {
	case "queued":
		out.RetainUntilUnix = call.CreatedAt.Time.Add(api.AgentQueueReplaySeconds * time.Second).Unix()
	case "claimed", "extended", "valid", "invalid":
		out.RetainUntilUnix = out.ExpiresAt.Unix()
	default:
		out.RetainUntilUnix = 0
	}
	return out, s.saveAgentQueueResult(ctx, tx, call, out, fingerprint, now)
}

// recordMissionJobs names an enqueue's jobs on its mission reservation
// before any worker can claim them.
func recordMissionJobs(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, out AgentQueueResult) error {
	switch in.Operation {
	case AgentEnqueue, AgentEnqueueBatch, AgentEnqueueAfter:
	default:
		return nil
	}
	refs := out.MessageIDs
	if len(refs) == 0 {
		refs = []string{out.MessageID}
	}
	if err := sqlc.New().RecordAgentMissionJobs(ctx, tx, sqlc.RecordAgentMissionJobsParams{ID: mustPgUUID(in.MissionWorkID),
		EndpointID: mustPgUUID(in.EndpointID), ThreadID: in.ThreadID, Refs: refs}); err != nil {
		return fmt.Errorf("record mission jobs: %w", err)
	}
	return nil
}

// Resolve the current name on admission. Existing jobs and claims follow
// the immutable binding, even if its old name now routes to another queue.
// A transport retry still needs the original arguments and request hash.
func sameAgentQueueRoute(call sqlc.AgentQueueCall, r sqlc.AgentQueueRouteRow, in AgentQueueRequest) bool {
	return call.AccountID.String() == in.AccountID && call.AppID == r.AppID && call.OrgID == r.OrgID &&
		call.BindingID == r.BindingID && call.IssuedAt.Time.After(in.RevokedBefore)
}

func insertAgentQueueCall(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, r sqlc.AgentQueueRouteRow, now time.Time, hash []byte) (sqlc.AgentQueueCall, error) {
	q := sqlc.New()
	account := mustPgUUID(in.AccountID)
	if _, err := poolCall(ctx, tx, in); err == nil {
		return sqlc.AgentQueueCall{}, ErrAgentQueueCall
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return sqlc.AgentQueueCall{}, err
	}
	if _, err := resultCallByKey(ctx, tx, in); err == nil {
		return sqlc.AgentQueueCall{}, ErrAgentQueueCall
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return sqlc.AgentQueueCall{}, err
	}
	deadline, err := agentQueueDeadline(ctx, tx, in, now)
	if err != nil {
		return sqlc.AgentQueueCall{}, err
	}
	// Failure recovery needs to distinguish a one-item batch after the
	// operation is normalized. Its public batch ID is the producer call ID.
	batch := in.Operation == AgentEnqueueBatch
	if batch || in.Operation == AgentEnqueueAfter {
		in.Operation = AgentEnqueue
		in.MessageIDs = nil // Ordered prerequisites live only on the job.
	}
	// An artifact sweep also removes its grant. Retain only the expected
	// number of inputs per job so recovery can still detect that loss.
	counts := make([]int, len(in.InputArtifactIDs))
	for i, files := range in.InputArtifactIDs {
		counts[i] = len(files)
	}
	in.Payload, in.Items, in.Result, in.ArtifactIDs = nil, nil, nil, nil
	in.ResultSchema, in.RequiredArtifacts = nil, nil
	in.InputArtifactIDs, in.ShareArtifacts = nil, false
	in.Checkpoint = nil
	in.OutputName = ""
	in.Reason = ""
	routing, err := json.Marshal(struct {
		AgentQueueRequest
		InputCounts []int `json:"input_counts,omitempty"`
		Batch       bool  `json:"batch,omitempty"`
	}{in, counts, batch})
	if err != nil || len(routing) > 2048 {
		return sqlc.AgentQueueCall{}, ErrInvalidArgument
	}
	return q.InsertAgentQueueCall(ctx, tx, sqlc.InsertAgentQueueCallParams{
		AccountID: account, AppID: r.AppID, OrgID: r.OrgID, EndpointID: mustPgUUID(in.EndpointID), ThreadID: in.ThreadID,
		ToolCallID: in.CallID, BindingID: r.BindingID, QueueName: in.Queue, Operation: in.Operation, IssuedAt: agentQueueTime(in.IssuedAt),
		RequestHash: hash, Routing: routing, WaitUntil: deadline})
}

func agentQueueDeadline(ctx context.Context, tx pgx.Tx, in AgentQueueRequest, now time.Time) (pgtype.Timestamptz, error) {
	var deadline pgtype.Timestamptz
	calls, err := sqlc.New().AgentQueueDailyCalls(ctx, tx, mustPgUUID(in.AccountID))
	if err != nil {
		return deadline, err
	}
	if calls >= api.AgentQueueCallsPerDay && in.Operation != AgentCompleteWork && in.Operation != AgentRetryWork {
		return deadline, ErrQuotaExceeded
	}
	if in.Wait > 0 {
		deadline = agentQueueTime(now.Add(time.Duration(in.Wait) * time.Second))
	}
	// A non-waiting write also commits its effects before publishing the
	// receipt. Reserve the normalized result key inside this transaction.
	if err := guardAgentInboxReply(ctx, tx, in.EndpointID, agentinbox.ReplyKey(in.ThreadID, in.CallID), true); err != nil {
		return deadline, err
	}
	return deadline, nil
}

func (s *PgStore) saveAgentQueueResult(ctx context.Context, tx pgx.Tx, call sqlc.AgentQueueCall, out AgentQueueResult, fingerprint []byte, now time.Time) error {
	// Internal pool polls have no caller waiting for an empty receipt.
	// Keep the queue maintenance that ran while looking for work.
	if out.Status == "empty" && call.ToolCallID == poolAssignmentCall && strings.HasPrefix(call.ThreadID, poolThreadPrefix) {
		n, err := sqlc.New().DeleteEmptyAgentPoolClaim(ctx, tx, call.ID)
		if err != nil {
			return err
		}
		if n != 1 {
			return ErrConflict
		}
		return nil
	}
	p := sqlc.SaveAgentQueueResultParams{ID: call.ID, LeaseFingerprint: fingerprint}
	if out.Status == "waiting" {
		next, err := nextAgentQueueWait(ctx, tx, call.AccountID, call.NextAttemptAt.Valid, now, call.WaitUntil.Time)
		if err != nil {
			return err
		}
		p.NextAttemptAt = next
	} else {
		out.Payload = nil
		raw, err := json.Marshal(out)
		if err != nil {
			return err
		}
		p.Receipt, err = s.agentPayloads.Seal("queue-receipt", raw, 1024, call.AccountID.String(), call.ID.String())
		if err != nil {
			return err
		}
		// A resumed claim remains deliverable across an inbox outage.
		if call.NextAttemptAt.Valid {
			p.NextAttemptAt = agentQueueTime(now.Add(10 * time.Second))
		}
	}
	return sqlc.New().SaveAgentQueueResult(ctx, tx, p)
}

// Both call tables park under the same account lock. A new waiter takes
// a slot only after checking for ready work. Resumes keep their slot.
func nextAgentQueueWait(ctx context.Context, tx pgx.Tx, account pgtype.UUID, resuming bool, now, deadline time.Time) (pgtype.Timestamptz, error) {
	if !resuming {
		waiting, err := sqlc.New().AgentQueueWaiters(ctx, tx, account)
		if err != nil {
			return pgtype.Timestamptz{}, err
		}
		if waiting >= api.AgentQueueMaxWaitersPerAccount {
			return pgtype.Timestamptz{}, ErrQuotaExceeded
		}
	}
	next := now.Add(3 * time.Second)
	if deadline.Before(next) {
		next = deadline
	}
	return agentQueueTime(next), nil
}
