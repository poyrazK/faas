package apidserver

// handlers_triggers.go — HTTP surface for the unified Trigger primitive
// (issue #757 / ADR-0NN; commit #6 of feat-triggers-mega).
//
// Eleven routes registered in server.go:
//
//	POST   /v1/triggers                           createTrigger
//	GET    /v1/triggers                           listTriggers
//	GET    /v1/triggers/{id}                      getTrigger
//	PATCH  /v1/triggers/{id}                      updateTrigger
//	DELETE /v1/triggers/{id}                      deleteTrigger
//	POST   /v1/triggers/{id}/pause                pauseTrigger
//	POST   /v1/triggers/{id}/resume               resumeTrigger
//	GET    /v1/triggers/{id}/records              listTriggerRecords
//	POST   /v1/triggers/{id}/records/{rid}/retry  retryTriggerRecord
//	POST   /v1/triggers/{id}/records/{rid}/drop   dropTriggerRecord
//	GET    /v1/triggers/{id}/dlq                  listTriggerDeadLetter
//	GET    /v1/triggers/{id}/metrics              getTriggerMetrics
//	POST   /v1/triggers:batch_create              batchCreateTrigger
//
// Patterns reused from handlers_ext.go (cron family):
//
//   - Plan-tier gate (lines ~1683-1687) fires BEFORE AppByID so a
//     Free customer posting to /v1/triggers gets a clean 402 rather
//     than a 404 (the dashboard renders the upgrade prompt from the
//     402 copy).
//
//   - IDOR-safe two-step ownership check: resolve the trigger,
//     resolve its app, then compare account ids. Both fail branches
//     emit identical "no such trigger" 404 so a probe cannot
//     distinguish missing-from-cross-account.
//
//   - NotifyTriggerChanged fans to schedd (CREATE/UPDATE/DELETE/
//     PAUSE/RESUME) and the dashboard SSE channel; mirrors
//     NotifyCronChanged at handlers_ext.go:1714 (cron family).
//
//   - IAM-4 audit emit AFTER the plan-tier gate so a rejected Free
//     customer leaves no row in the audit feed.
//
// Differences from cron (intentional, see ADR-0NN):
//
//   - kind is immutable after create — PATCH does NOT accept it.
//     Switching kind = creating a new resource + deleting the old
//     one (audit-friendly).
//
//   - Five of six kinds share one UpdateTrigger shape (config blob
//     is opaque at the wire level). Only kind=cron accepts the
//     Schedule+Path partial patches; non-cron kinds reject those
//     fields.
//
//   - Pause/resume use a single UpdateTrigger call with Enabled=
//     false/true — they exist as separate routes because the
//     dashboard renders them as named buttons.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appevents"
	"github.com/onebox-faas/faas/pkg/apid/managedrealtime"
	"github.com/onebox-faas/faas/pkg/apid/queueaccess"
	"github.com/onebox-faas/faas/pkg/apid/triggerinput"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/gregalemanifest"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
	"github.com/onebox-faas/faas/pkg/triggerconfig"
)

// notifyTriggerChangedJSON mirrors db.NotifyCronChanged's payload
// shape so the schedd/dashboard listeners don't have to learn a new
// schema per-resource. op carries the verb (created|updated|deleted|
// paused|resumed) — same convention as the cron family at
// handlers_ext.go:1714 / :1777 / :1822.
func notifyTriggerChangedJSON(op, appID, triggerID string) string {
	if op == "deleted" {
		return `{"kind":"deleted","app_id":"` + appID + `","trigger_id":"` + triggerID + `"}`
	}
	return `{"kind":"` + op + `","app_id":"` + appID + `","trigger_id":"` + triggerID + `"}`
}

// triggerResponse mirrors pkg/state/sqlc.Trigger onto the wire shape.
//
// Two translations matter:
//
//   - Config is the raw jsonb blob from the row — re-emitted as
//     json.RawMessage so the SDK round-trip preserves unknown fields.
//   - CronID + Source are nullable columns — read them through the
//     pgtype.Valid / .String pair. Schedule + Path live on the
//     paired crons row (which commit #2 wires via cron_id FK); the
//     HTTP path doesn't expose them on Trigger because the cron
//     kind isn't created through POST /v1/triggers (use POST
//     /v1/crons).
func triggerResponse(t sqlc.Trigger) api.Trigger {
	resp := api.Trigger{
		ID:                   uuidFromPgtype(t.ID).String(),
		AccountID:            uuidFromPgtype(t.AccountID).String(),
		AppID:                uuidFromPgtype(t.AppID).String(),
		Kind:                 api.TriggerKind(t.Kind),
		Slug:                 t.Slug,
		Enabled:              t.Enabled,
		Config:               triggerconfig.Redact(api.TriggerKind(t.Kind), t.Config),
		BatchSizeMax:         int(t.BatchSizeMax),
		BatchWindowMs:        int(t.BatchWindowMs),
		MaxAttempts:          int(t.MaxAttempts),
		Delivery:             triggerDeliveryOrDefault(t.Delivery),
		RetryPolicy:          retryPolicyFromTriggerConfig(t.Config),
		PayloadMaxBytes:      int(t.PayloadMaxBytes),
		BrokerPoisonStrategy: t.BrokerPoisonStrategy,
		FilterCriteria:       triggerinput.StoredFilter(t.FilterCriteria),
		Agent:                t.Agent.String,
		CreatedAt:            t.CreatedAt.Time,
		UpdatedAt:            t.UpdatedAt.Time,
	}
	if t.CronID.Valid {
		resp.CronID = uuidFromPgtype(t.CronID).String()
	}
	if t.Source.Valid && t.Source.String != "" {
		s := t.Source.String
		resp.Source = &s
	}
	return resp
}

// uuidFromPgtype reads a pgtype.UUID into a uuid.UUID. A non-valid
// pgtype (NULL column) returns uuid.Nil — used by callers as a
// "missing" sentinel.
func uuidFromPgtype(p pgtype.UUID) uuid.UUID {
	if !p.Valid {
		return uuid.Nil
	}
	u, _ := uuid.FromBytes(p.Bytes[:])
	return u
}

// parseUUID hex-decodes a string UUID into its 16-byte big-endian
// representation. Used by the trigger store methods (which take
// pgtype.UUID) to bridge from the existing string-id AppByID.
//
//nolint:unused // reserved for the PATCH trigger handler path PR-B.
func parseUUID(s string) []byte {
	uid, err := uuid.Parse(s)
	if err != nil {
		return nil
	}
	b := uid[:]
	return b
}

// --- createTrigger ---------------------------------------------------------

// createTrigger handles POST /v1/triggers.
//
// Plan-tier gate is the FIRST check — a Free customer gets a 402
// with the upgrade-to-Hobby copy the dashboard renders, before any
// DB lookup. Same fail-closed pattern as createCron at
// handlers_ext.go:1683-1687.
//
// Kind-specific field gating is enforced here (NOT deferred to the
// gregalemanifest validator) because the HTTP path can decode the
// kind without re-running the YAML round-trip — the loop is small
// enough to keep inline. The manifest path uses the package
// validator instead; both paths reject the same malformed payloads.
//
// kind=cron POSTs are rejected here so the dashboard "Add cron"
// UI keeps using POST /v1/crons (ADR-090 PR-B wires cron triggers
// through the crons table; widening the cron-kind POST would couple
// the two storage paths in this commit).
func (s *server) createTrigger(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.CreateTriggerRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	if p := s.hiddenTriggerAgent(acct, req.Agent); p != nil {
		api.WriteProblem(w, p)
		return
	}
	if req.AppID == "" {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", "app_id is required"))
		return
	}
	// Unknown and cron kinds retain their request-shape errors even
	// on plans without external triggers. For a recognised external
	// kind, however, the plan gate runs before config validation so a
	// source the account cannot use always has one stable 403 shape.
	if !validTriggerKind(req.Kind) || req.Kind == api.TriggerKindCron {
		api.WriteProblem(w, validateCreateTriggerRequest(&req))
		return
	}
	limits, ok := api.LimitsFor(acct.Plan)
	if !ok || !limits.TriggersAllowed {
		api.WriteProblem(w, api.ErrPlanTriggersNotAllowed(acct.Plan))
		return
	}
	if !acct.Plan.AllowsTriggerKind(req.Kind) {
		api.WriteProblem(w, api.ErrTriggerKindNotAllowed(acct.Plan, req.Kind))
		return
	}
	if p := validateCreateTriggerRequest(&req); p != nil {
		api.WriteProblem(w, p)
		return
	}
	realtimeCfg, p := s.prepareRealtimeTrigger(r.Context(), acct, &req)
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	if p := applyTriggerRetryPolicy(&req); p != nil {
		api.WriteProblem(w, p)
		return
	}
	filter, p := triggerinput.Filter(req.Kind, req.FilterCriteria)
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	app, err := s.store.AppByID(r.Context(), req.AppID)
	if err != nil || app.AccountID != acct.ID {
		s.notFound(w, "no such app")
		return
	}
	if prob := s.authorizeNamedApp(r, acct, app); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	batchSizeMax, batchWindowMs, maxAttempts, payloadMaxBytes, brokerPoisonStrategy, p := enforceCreateTriggerCaps(&req, acct.Plan, limits)
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	delivery, p := s.requestedTriggerDelivery(appFlagSubject(acct, app), req.Kind, req.Delivery)
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	agent, p := s.requestedTriggerAgent(r.Context(), acct, req.Kind, delivery, req.Agent)
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	if realtimeCfg != nil {
		// The bound group owns attempts (ADR-1322); batch delivery may claim
		// several messages per invocation (ADR-1321).
		batchSizeMax, maxAttempts = managedrealtime.RealtimeTriggerBatchSize(delivery, req.BatchSizeMax), 1
	}
	sealedConfig, p := sealTriggerConfig(req.Kind, req.Config)
	if p != nil {
		api.WriteProblem(w, p)
		return
	}
	req.Config = sealedConfig
	source := triggerSourceForConfig(req.Kind, req.Config)
	// A realtime trigger is created disabled and enabled only once it is
	// bound, so no dispatcher polls a group it cannot consume.
	// A filter, batch delivery and an agent target are set before the trigger
	// is enabled, so no record is ever delivered in the wrong shape or place.
	enableAtCreate := enabled && realtimeCfg == nil && delivery == api.TriggerDeliveryRecord && agent == ""
	t, problem := s.persistCreatedTrigger(r.Context(), &req, acct, app.ID, enableAtCreate && filter == nil,
		source, batchSizeMax, batchWindowMs, maxAttempts, payloadMaxBytes, brokerPoisonStrategy, limits)
	if problem == nil {
		t, problem = s.applyTriggerFilter(r.Context(), t, filter, enableAtCreate)
	}
	if problem == nil && delivery != api.TriggerDeliveryRecord {
		t, problem = s.applyTriggerDelivery(r.Context(), t, delivery, enabled && realtimeCfg == nil)
	}
	if problem == nil && agent != "" {
		t, problem = s.applyTriggerAgent(r.Context(), t, agent, enabled)
	}
	if problem == nil && realtimeCfg != nil {
		t, problem = s.bindRealtimeTrigger(r.Context(), acct, t, *realtimeCfg, enabled)
	}
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, http.StatusCreated, triggerResponse(t))
}

// prepareRealtimeTrigger runs ADR-1322's pre-create checks for a
// kind=realtime trigger. It returns nil for every other kind.
func (s *server) prepareRealtimeTrigger(ctx context.Context, acct state.Account, req *api.CreateTriggerRequest) (*api.RealtimeTriggerConfig, *api.Problem) {
	if req.Kind != api.TriggerKindRealtime {
		return nil, nil
	}
	cfg, p := s.realtime.PrepareRealtimeTrigger(ctx, acct, req)
	if p != nil {
		return nil, p
	}
	return &cfg, nil
}

// bindRealtimeTrigger binds a just-created, disabled realtime trigger to its
// group and enables it when requested. A trigger that cannot be bound, for
// example because a concurrent create won the group, is deleted again.
func (s *server) bindRealtimeTrigger(ctx context.Context, acct state.Account, t sqlc.Trigger, cfg api.RealtimeTriggerConfig, enable bool) (sqlc.Trigger, *api.Problem) {
	triggerID, appID := uuidFromPgtype(t.ID).String(), uuidFromPgtype(t.AppID).String()
	p := s.realtime.BindRealtimeTrigger(ctx, acct, triggerID, cfg)
	if p == nil && enable {
		enabled, err := s.store.UpdateTrigger(ctx, triggerID, &enable, nil, nil, nil, nil, nil, nil, nil, nil)
		if err == nil {
			_ = s.notif.Notify(ctx, db.NotifyTriggerChanged, notifyTriggerChangedJSON("updated", appID, triggerID))
			return enabled, nil
		}
		p = api.ErrCapacity("could not enable realtime trigger")
	}
	if p == nil {
		return t, nil
	}
	if err := s.store.DeleteTrigger(ctx, triggerID, appID); err != nil {
		s.log.Warn("realtime trigger cleanup failed", "trigger", triggerID, "err", err)
	}
	_ = s.notif.Notify(ctx, db.NotifyTriggerChanged, notifyTriggerChangedJSON("deleted", appID, triggerID))
	return sqlc.Trigger{}, p
}

// persistCreatedTrigger runs the store call + audit emission that
// closes the createTrigger handler. PR #993 / issue #757 review
// MED-5: extracted from createTrigger so the handler body stays
// under the CLAUDE.md 50-line cap (the inline store call + quota-
// error switch + notify + log + audit emission was the remaining
// ~30 lines after validateCreateTriggerRequest + enforceCreateTriggerCaps
// were extracted). Returns the created Trigger + a non-nil Problem
// when the store refuses it; the caller writes the response.
//
// Cron-kind POSTs are rejected earlier in the chain (the ADR-090
// PR-B path, review finding #6), so persistCreatedTrigger only
// sees kinds that CreateTriggerIfUnderQuota accepts.
func (s *server) persistCreatedTrigger(
	ctx context.Context,
	req *api.CreateTriggerRequest,
	acct state.Account,
	appID string,
	enabled bool,
	source string,
	batchSizeMax, batchWindowMs, maxAttempts, payloadMaxBytes int32,
	brokerPoisonStrategy string,
	limits api.Limits,
) (sqlc.Trigger, *api.Problem) {
	t, err := s.store.CreateTriggerIfUnderQuota(ctx,
		appID,
		string(req.Kind), req.Slug, enabled, []byte(req.Config),
		source,
		batchSizeMax, batchWindowMs, maxAttempts, payloadMaxBytes,
		brokerPoisonStrategy, limits)
	if err != nil {
		var qe *state.TriggerQuotaError
		switch {
		case errors.As(err, &qe):
			return sqlc.Trigger{}, api.ErrPlanTriggerQuota(acct.Plan, string(qe.Scope), qe.Limit, qe.Observed)
		case errors.Is(err, state.ErrNotFound):
			return sqlc.Trigger{}, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such app")
		default:
			return sqlc.Trigger{}, triggerStoreProblem(err, "could not create trigger")
		}
	}
	triggerUUID := uuidFromPgtype(t.ID).String()
	appUUID := uuidFromPgtype(t.AppID).String()
	_ = s.notif.Notify(ctx, db.NotifyTriggerChanged,
		notifyTriggerChangedJSON("created", appUUID, triggerUUID))
	s.log.Info("trigger created", "trigger", triggerUUID, "app", appUUID, "account", acct.ID, "kind", logsanitize.Field(string(req.Kind)))
	s.audit.Emit(ctx, "trigger.created", &acct.ID, map[string]any{
		"trigger_id": triggerUUID,
		"app_id":     appUUID,
		"kind":       req.Kind,
		"slug":       req.Slug,
		"enabled":    enabled,
	})
	return t, nil
}

func triggerSourceForConfig(kind api.TriggerKind, config json.RawMessage) string {
	if kind != api.TriggerKindQueue {
		return ""
	}
	var shape struct {
		Mode string `json:"mode"`
	}
	if err := json.Unmarshal(config, &shape); err != nil {
		return ""
	}
	if shape.Mode == "queue" || shape.Mode == "delayed_task" {
		return shape.Mode
	}
	return ""
}

// validateCreateTriggerRequest walks the request shape + kind
// vocabulary. Returns nil on accept; an *api.Problem on reject.
// PR #993 / issue #757 review MED-5: extracted from createTrigger
// so the cap application (MED-4's two gates + the original four)
// lives in a separate helper, and the HTTP-shape validation stays
// in one place. Rejecting cron-kind POSTs early (review finding
// #6) keeps the AppByID roundtrip off the hot path for the
// already-rejected case.
func validateCreateTriggerRequest(req *api.CreateTriggerRequest) *api.Problem {
	// Review finding #6: reject cron-kind POSTs BEFORE the
	// plan-quota lookup. ADR-090 PR-B wires cron triggers
	// through the crons table (the dashboard "Add cron" UI is
	// POST /v1/crons); accepting them here would couple the
	// two storage paths in this commit. Rejecting early also
	// avoids the AppByID roundtrip + the per-plan
	// TriggerLimitPerApp / TriggerLimitPerAccount caps work
	// for a POST that would have been rejected a few lines
	// later — a Free-plan customer hitting POST /v1/triggers
	// with kind=cron gets a clean 400 rather than the 402
	// "triggers not allowed on plan free" response that
	// would be misleading.
	if req.Kind == api.TriggerKindCron {
		if problem := cronScheduleProblem(req.Schedule); problem != nil {
			return problem
		}
		// Path default kept here for parity with the cron table.
		if req.Path == "" {
			req.Path = "/"
		}
		return api.NewProblem(http.StatusBadRequest,
			"trigger_immutable",
			"kind=cron not supported on POST /v1/triggers — use POST /v1/crons",
			"")
	}
	switch req.Kind {
	case api.TriggerKindSQSCompat:
		// Delisted 2026-10-29: the poller speaks an invented wire protocol
		// with no SigV4, so it reaches neither AWS SQS nor Gregale queues.
		// Existing triggers keep their rows; no new one is created.
		return api.NewProblem(http.StatusUnprocessableEntity, "trigger_kind_unavailable", "Trigger kind unavailable",
			"sqs_compat triggers are not available; consume Gregale queues with kind=queue")
	case api.TriggerKindKafka, api.TriggerKindNATS, api.TriggerKindRedisStreams, api.TriggerKindQueue, api.TriggerKindRealtime:
		if problem := triggerinput.Slug(req.Slug); problem != nil {
			return problem
		}
		if len(req.Config) == 0 {
			return api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", "config is required for non-cron triggers")
		}
		if err := validateTriggerConfig(req.Kind, req.Config); err != nil {
			return api.NewProblem(http.StatusUnprocessableEntity, "trigger_invalid_config", "Invalid trigger config", err.Error())
		}
		return nil
	default:
		return api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request",
			"unknown kind: must be one of cron|kafka|nats|redis_streams|queue|realtime")
	}
}

// enforceCreateTriggerCaps applies every plan-cap gate the
// createTrigger handler enforces, in order, and returns the
// finalised (batchSizeMax, batchWindowMs, maxAttempts,
// payloadMaxBytes, brokerPoisonStrategy) tuple. A non-nil
// *api.Problem short-circuits the handler. PR #993 / issue #757
// review MED-5: extracted from createTrigger so the gate chain
// reads as a single declarative block. MED-4's BatchWindowMs +
// TLSSkipVerifyAllowed gates live here alongside the original
// batch_size_max / max_attempts / payload_max_bytes gates.
//
// Omitted delivery fields use the platform defaults capped to values
// legal for the caller's plan. Explicit values are never clamped: an
// over-cap request still returns the corresponding plan problem.
func enforceCreateTriggerCaps(req *api.CreateTriggerRequest, plan api.Plan, limits api.Limits) (
	batchSizeMax, batchWindowMs, maxAttempts, payloadMaxBytes int32,
	brokerPoisonStrategy string,
	problem *api.Problem,
) {
	batchSizeMax, batchWindowMs, maxAttempts, payloadMaxBytes = triggerDeliveryDefaults(limits)
	if problem = triggerSettingsProblem(req, plan, limits); problem != nil {
		return batchSizeMax, batchWindowMs, maxAttempts, payloadMaxBytes, brokerPoisonStrategy, problem
	}
	if v := intFrom(req.BatchSizeMax); v > 0 {
		batchSizeMax = int32(v)
	}
	if v := intFrom(req.BatchWindowMs); v > 0 {
		batchWindowMs = int32(v)
	}
	// PR #993 / issue #757 review MED-4: tls.skip_verify=true on
	// a Kafka trigger is gated by the plan's TLSSkipVerifyAllowed
	// flag (Hobby=false, Pro=true, Scale=true). Pre-MED-4 the
	// field went straight to the broker — a Hobby customer
	// could silently weaken hostname + cert verification on the
	// production broker.
	if !plan.TLSSkipVerifyAllowed() {
		skip, err := kafkaSkipVerifyRequested(req.Kind, req.Config)
		if err != nil {
			return batchSizeMax, batchWindowMs, maxAttempts, payloadMaxBytes, brokerPoisonStrategy,
				api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", "invalid trigger config: "+err.Error())
		}
		if skip {
			return batchSizeMax, batchWindowMs, maxAttempts, payloadMaxBytes, brokerPoisonStrategy,
				api.ErrTriggerTLSSkipVerifyNotAllowed(plan)
		}
	}
	if v := intFrom(req.MaxAttempts); v > 0 {
		maxAttempts = int32(v)
	}
	// Audit finding #7 (migration 00278): per-trigger broker
	// payload size cap. Default 6 MiB when the request omits
	// the field.
	if req.PayloadMaxBytes != nil && *req.PayloadMaxBytes > 0 {
		payloadMaxBytes = int32(*req.PayloadMaxBytes)
	}
	// Audit #10 (migration 00279): kafka-only broker-poison
	// handling strategy. nil → "commit" default.
	brokerPoisonStrategy = api.BrokerPoisonStrategyCommit
	if req.BrokerPoisonStrategy != nil && *req.BrokerPoisonStrategy != "" {
		brokerPoisonStrategy = *req.BrokerPoisonStrategy
	}
	return batchSizeMax, batchWindowMs, maxAttempts, payloadMaxBytes, brokerPoisonStrategy, nil
}

// triggerSettingsProblem refuses a setting over the plan's cap, then one out
// of the range every plan has. It compares the request's own numbers: narrowed
// to int32 first, 4294967297 attempts were stored as 1. Zero on a create is an
// omitted setting.
func triggerSettingsProblem(req *api.CreateTriggerRequest, plan api.Plan, limits api.Limits) *api.Problem {
	set := triggerinput.Settings{
		BatchSizeMax: nonZeroInt(req.BatchSizeMax), BatchWindowMs: nonZeroInt(req.BatchWindowMs),
		MaxAttempts: nonZeroInt(req.MaxAttempts), PayloadMaxBytes: nonZeroInt(req.PayloadMaxBytes),
		BrokerPoisonStrategy: req.BrokerPoisonStrategy,
	}
	for _, c := range []struct {
		name    string
		value   *int
		planCap int
	}{
		{"batch_size_max", set.BatchSizeMax, limits.TriggerBatchSizeMax},
		{"max_attempts", set.MaxAttempts, limits.TriggerMaxAttemptsMax},
		{"payload_max_bytes", set.PayloadMaxBytes, limits.TriggerPayloadMaxBytes},
	} {
		if c.planCap > 0 && intFrom(c.value) > c.planCap {
			return api.ErrPlanTriggerQuota(plan, c.name, c.planCap, *c.value)
		}
	}
	// TriggerBatchWindowMaxSec is 30 s on Hobby and 300 s on Pro and Scale.
	if window := intFrom(set.BatchWindowMs); limits.TriggerBatchWindowMaxSec > 0 && window > limits.TriggerBatchWindowMaxSec*1000 {
		return api.ErrTriggerBatchWindowTooLarge(plan, limits.TriggerBatchWindowMaxSec, (window-1)/1000+1)
	}
	return set.Validate()
}

func nonZeroInt(v *int) *int {
	if intFrom(v) == 0 {
		return nil
	}
	return v
}

func cappedTriggerDefault(platformDefault, planCap int) int32 {
	if planCap > 0 && planCap < platformDefault {
		return int32(planCap)
	}
	return int32(platformDefault)
}

func triggerDeliveryDefaults(limits api.Limits) (batchSize, batchWindow, attempts, payload int32) {
	return cappedTriggerDefault(64, limits.TriggerBatchSizeMax),
		cappedTriggerDefault(1000, limits.TriggerBatchWindowMaxSec*1000),
		cappedTriggerDefault(5, limits.TriggerMaxAttemptsMax),
		cappedTriggerDefault(6*1024*1024, limits.TriggerPayloadMaxBytes)
}

func enforceUpdateTriggerCaps(req *api.UpdateTriggerRequest, kind api.TriggerKind, plan api.Plan, limits api.Limits, config json.RawMessage) *api.Problem {
	// An explicit zero has no default to fall back on here.
	for _, v := range []*int{req.BatchSizeMax, req.BatchWindowMs, req.MaxAttempts, req.PayloadMaxBytes} {
		if v != nil && *v == 0 {
			return api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request",
				"batch_size_max, batch_window_ms, max_attempts and payload_max_bytes cannot be 0; leave a field out to keep its value")
		}
	}
	createShape := api.CreateTriggerRequest{
		Kind:                 kind,
		Config:               config,
		BatchSizeMax:         req.BatchSizeMax,
		BatchWindowMs:        req.BatchWindowMs,
		MaxAttempts:          req.MaxAttempts,
		PayloadMaxBytes:      req.PayloadMaxBytes,
		BrokerPoisonStrategy: req.BrokerPoisonStrategy,
	}
	_, _, _, _, _, problem := enforceCreateTriggerCaps(&createShape, plan, limits)
	return problem
}

// applyTriggerRetryPolicy validates and persists the optional retry policy
// inside the trigger's config object. Keeping the policy in the existing
// JSONB blob avoids a schema/sqlc migration while making it available to
// both API clients and the scheduler. Trigger.MaxAttempts remains the
// authoritative attempt cap; RetryPolicy.MaxAttempts is accepted as a
// convenience alias on create when the top-level cap is omitted.
func applyTriggerRetryPolicy(req *api.CreateTriggerRequest) *api.Problem {
	if req.RetryPolicy == nil {
		return nil
	}
	if problem := validateTriggerRetryPolicy(req.RetryPolicy); problem != nil {
		return problem
	}
	if req.MaxAttempts == nil && req.RetryPolicy.MaxAttempts > 0 {
		v := req.RetryPolicy.MaxAttempts
		req.MaxAttempts = &v
	}
	return setRetryPolicyInConfig(&req.Config, req.RetryPolicy)
}

func applyUpdateTriggerRetryPolicy(config *json.RawMessage, policy *api.RetryPolicyDTO) *api.Problem {
	if policy == nil {
		return nil
	}
	if problem := validateTriggerRetryPolicy(policy); problem != nil {
		return problem
	}
	return setRetryPolicyInConfig(config, policy)
}

func validateTriggerRetryPolicy(policy *api.RetryPolicyDTO) *api.Problem {
	if policy == nil {
		return nil
	}
	if policy.MaxAttempts < 0 || policy.MaxAttempts > 25 {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeTriggerInvalidRetryPolicy, "Invalid retry policy", "max_attempts must be between 1 and 25 when set")
	}
	if policy.BaseSeconds < 0 || math.IsNaN(policy.BaseSeconds) || math.IsInf(policy.BaseSeconds, 0) {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeTriggerInvalidRetryPolicy, "Invalid retry policy", "base_seconds must be finite and non-negative")
	}
	if policy.MaxSeconds < 0 || math.IsNaN(policy.MaxSeconds) || math.IsInf(policy.MaxSeconds, 0) {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeTriggerInvalidRetryPolicy, "Invalid retry policy", "max_seconds must be finite and non-negative")
	}
	if policy.MaxSeconds > 0 && policy.BaseSeconds > 0 && policy.MaxSeconds < policy.BaseSeconds {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeTriggerInvalidRetryPolicy, "Invalid retry policy", "max_seconds must be at least base_seconds")
	}
	if policy.JitterSeconds < 0 || policy.JitterSeconds > 1 || math.IsNaN(policy.JitterSeconds) || math.IsInf(policy.JitterSeconds, 0) {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeTriggerInvalidRetryPolicy, "Invalid retry policy", "jitter_seconds must be between 0 and 1")
	}
	return nil
}

func setRetryPolicyInConfig(config *json.RawMessage, policy *api.RetryPolicyDTO) *api.Problem {
	if config == nil || len(*config) == 0 {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeTriggerInvalidRetryPolicy, "Invalid retry policy", "config must be a JSON object")
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(*config, &top); err != nil || top == nil {
		detail := "config must be a JSON object"
		if err != nil {
			detail = fmt.Sprintf("config must be a JSON object: %v", err)
		}
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeTriggerInvalidRetryPolicy, "Invalid retry policy", detail)
	}
	b, err := json.Marshal(policy)
	if err != nil {
		return api.NewProblem(http.StatusInternalServerError, api.CodeCapacity, "Could not persist retry policy", "The retry policy could not be encoded.")
	}
	top["retry_policy"] = b
	merged, err := json.Marshal(top)
	if err != nil {
		return api.NewProblem(http.StatusInternalServerError, api.CodeCapacity, "Could not persist retry policy", "The trigger config could not be encoded.")
	}
	*config = merged
	return nil
}

func retryPolicyFromTriggerConfig(config []byte) *api.RetryPolicyDTO {
	var envelope struct {
		RetryPolicy *api.RetryPolicyDTO `json:"retry_policy"`
	}
	if len(config) == 0 || json.Unmarshal(config, &envelope) != nil || envelope.RetryPolicy == nil {
		return nil
	}
	if envelope.RetryPolicy.MaxAttempts == 0 && envelope.RetryPolicy.BaseSeconds == 0 && envelope.RetryPolicy.MaxSeconds == 0 && envelope.RetryPolicy.JitterSeconds == 0 {
		return nil
	}
	return envelope.RetryPolicy
}

func positiveIntPointer(value int) *int {
	if value <= 0 {
		return nil
	}
	return &value
}

func nonEmptyStringPointer(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func retryPolicyDTOFromManifest(policy *gregalemanifest.RetryPolicyConfig) *api.RetryPolicyDTO {
	if policy == nil {
		return nil
	}
	return &api.RetryPolicyDTO{
		MaxAttempts:   policy.MaxAttempts,
		BaseSeconds:   policy.BaseSeconds,
		MaxSeconds:    policy.MaxSeconds,
		JitterSeconds: policy.JitterSeconds,
	}
}

// --- listTriggers ----------------------------------------------------------

func validTriggerKind(kind api.TriggerKind) bool {
	switch kind {
	case api.TriggerKindCron, api.TriggerKindKafka, api.TriggerKindNATS,
		api.TriggerKindRedisStreams, api.TriggerKindSQSCompat, api.TriggerKindQueue, api.TriggerKindRealtime:
		return true
	default:
		return false
	}
}

// listTriggers handles GET /v1/triggers.
//
// Walks every app the account owns and unions their triggers. Optional
// app_id and kind query parameters are applied before the fan-out so
// the SDK's documented filters are real filters rather than a client-
// side hint. An app_id is resolved through the account-owned app lookup
// so a cross-account probe has the same not-found response as the
// item endpoint.
func (s *server) listTriggers(w http.ResponseWriter, r *http.Request, acct state.Account) {
	queueaccess.ListPersonalTriggers(s.store, triggerResponse)(w, r, acct)
}

// --- getTrigger ------------------------------------------------------------

// getTrigger handles GET /v1/triggers/{id}.
//
// Two-step IDOR check (resolve trigger, resolve app, compare
// account) — identical to getCron at handlers_ext.go:1848. Both
// fail branches emit "no such trigger" so a probe cannot
// distinguish missing-from-cross-account.
func (s *server) getTrigger(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id, ok := parseTriggerID(w, r)
	if !ok {
		return
	}
	t, err := s.store.TriggerByID(r.Context(), id)
	if err != nil {
		s.notFound(w, "no such trigger")
		return
	}
	app, err := s.store.AppByID(r.Context(), uuidFromPgtype(t.AppID).String())
	if err != nil || app.AccountID != acct.ID {
		s.notFound(w, "no such trigger")
		return
	}
	writeJSON(w, http.StatusOK, triggerResponse(t))
}

// --- updateTrigger ---------------------------------------------------------

// updateTrigger handles PATCH /v1/triggers/{id}.
//
// Partial update — every field except kind is optional. nil pointer
// means "leave unchanged". Kind is intentionally absent from
// UpdateTriggerRequest: switching kind means creating a new
// resource + deleting the old one (audit-friendly).
//
// Per-kind field gating mirrors createTrigger: kind=cron accepts
// Schedule/Path patches; non-cron kinds reject those. Schedule/path
// patches for cron rows are recorded by the *UpdateTrigger store
// method via the SQL (limited to schedule + path for cron rows;
// batch/config for non-cron rows; enabled for both).
func (s *server) updateTrigger(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id, ok := parseTriggerID(w, r)
	if !ok {
		return
	}
	t, err := s.store.TriggerByID(r.Context(), id)
	if err != nil {
		s.notFound(w, "no such trigger")
		return
	}
	app, err := s.store.AppByID(r.Context(), uuidFromPgtype(t.AppID).String())
	if err != nil || app.AccountID != acct.ID {
		s.notFound(w, "no such trigger")
		return
	}
	if !publicTriggerWritable(w, t) {
		return
	}
	var req api.UpdateTriggerRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	if t.Kind == string(api.TriggerKindRealtime) {
		if p := managedrealtime.CheckRealtimeTriggerUpdate(t.Config, triggerDeliveryOrDefault(t.Delivery), t.BatchSizeMax, &req); p != nil {
			api.WriteProblem(w, p)
			return
		}
	}
	if req.Delivery != nil {
		delivery, p := s.requestedTriggerDelivery(appFlagSubject(acct, app), api.TriggerKind(t.Kind), req.Delivery)
		if p == nil && t.Agent.Valid {
			if err := api.ValidateTriggerAgent(api.TriggerKind(t.Kind), delivery, t.Agent.String); err != nil {
				p = api.NewProblem(http.StatusUnprocessableEntity, "trigger_invalid_config", "Invalid trigger delivery", err.Error())
			}
		}
		if p != nil {
			api.WriteProblem(w, p)
			return
		}
	}
	if (req.Schedule != nil || req.Path != nil) && t.Kind != string(api.TriggerKindCron) {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request",
			"schedule/path patches are only valid for kind=cron triggers"))
		return
	}
	if req.RetryPolicy != nil && t.Kind == string(api.TriggerKindCron) {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request",
			"retry_policy is only valid for non-cron triggers"))
		return
	}
	if req.Schedule != nil {
		if problem := s.triggerScheduleProblem(r.Context(), app, acct.Plan, *req.Schedule); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	if problem := triggerKindEnableProblem(acct.Plan, t, req.Enabled); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if req.Path != nil {
		if problem := api.ValidateCronPath(*req.Path); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	// PR #993 / issue #757 review MED-4: mirror createTrigger's
	// plan gates for PATCH. A Hobby customer upgrading their
	// batch_window from 5s to 600s after the fact, or flipping
	// tls.skip_verify=true on an existing trigger, are the two
	// holes the create-time gate leaves open. LimitsFor returns
	// the (plan) entry; the unknown-plan fallback is Free which
	// short-circuits via TriggersAllowed (already enforced on
	// the lookup above when we AppByIDed).
	limits, ok := api.LimitsFor(acct.Plan)
	if !ok {
		limits, _ = api.LimitsFor(api.PlanFree)
	}
	var configBytes []byte
	var mergedConfig json.RawMessage
	if t.Kind != string(api.TriggerKindCron) && (req.Config != nil || req.RetryPolicy != nil) {
		mergedConfig = append(json.RawMessage(nil), t.Config...)
		if req.Config != nil {
			merged, problem := mergeTriggerConfigForUpdate(api.TriggerKind(t.Kind), t.Config, req.Config)
			if problem != nil {
				api.WriteProblem(w, problem)
				return
			}
			mergedConfig = merged
		}
		if problem := applyUpdateTriggerRetryPolicy(&mergedConfig, req.RetryPolicy); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		if err := validateTriggerConfig(api.TriggerKind(t.Kind), triggerconfig.ValidationView(api.TriggerKind(t.Kind), mergedConfig)); err != nil {
			api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, "trigger_invalid_config", "Invalid trigger config", err.Error()))
			return
		}
		if req.RetryPolicy != nil && req.MaxAttempts == nil && req.RetryPolicy.MaxAttempts > 0 {
			v := req.RetryPolicy.MaxAttempts
			req.MaxAttempts = &v
		}
	}
	if problem := enforceUpdateTriggerCaps(&req, api.TriggerKind(t.Kind), acct.Plan, limits, mergedConfig); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if mergedConfig != nil {
		sealed, problem := sealMergedTriggerConfig(api.TriggerKind(t.Kind), mergedConfig)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		configBytes = sealed
	}
	var batchSizeMax, batchWindowMs, maxAttempts, payloadMaxBytes *int32
	if req.BatchSizeMax != nil {
		v := int32(*req.BatchSizeMax)
		batchSizeMax = &v
	}
	if req.BatchWindowMs != nil {
		v := int32(*req.BatchWindowMs)
		batchWindowMs = &v
	}
	if req.MaxAttempts != nil {
		v := int32(*req.MaxAttempts)
		maxAttempts = &v
	}
	if req.PayloadMaxBytes != nil {
		v := int32(*req.PayloadMaxBytes)
		payloadMaxBytes = &v
	}
	// Audit #10 (migration 00279): the apid handler passes the
	// pointer straight through; nil = "leave unchanged" via the
	// SQL coalesce() in the pgstore UpdateTrigger path. Empty
	// string would be coerced to "commit" but is rejected at the
	// JSON decoder level (omitempty drops it before reaching
	// here).
	var brokerPoisonStrategy *string
	if req.BrokerPoisonStrategy != nil && *req.BrokerPoisonStrategy != "" {
		bps := *req.BrokerPoisonStrategy
		brokerPoisonStrategy = &bps
	}
	filterCriteriaBytes, filterProblem := triggerinput.FilterPatch(api.TriggerKind(t.Kind), req.FilterCriteria)
	if filterProblem != nil {
		api.WriteProblem(w, filterProblem)
		return
	}
	var source *string
	if mergedConfig != nil && t.Kind == string(api.TriggerKindQueue) {
		mode := triggerSourceForConfig(api.TriggerKindQueue, mergedConfig)
		source = &mode
	}
	// Review finding #4 (PR #910): for kind=cron rows the
	// schedule/path columns live on the `crons` table (the
	// triggers.cron_id FK points at it). The old code accepted
	// the schedule/path patch silently, validated the cron
	// expression, and then DROPPED it on the floor because
	// UpdateTrigger doesn't touch the crons table. Route cron
	// patches through UpdateCron via the cron_id FK.
	var updated sqlc.Trigger
	if t.Kind == string(api.TriggerKindCron) {
		if !t.CronID.Valid {
			api.WriteProblem(w, api.NewProblem(http.StatusInternalServerError, "trigger_inconsistent", "Trigger has no cron_id",
				"kind=cron trigger is missing the cron_id FK"))
			return
		}
		if _, err := s.store.UpdateCron(r.Context(), uuidFromPgtype(t.CronID).String(), req.Schedule, req.Path, req.Enabled, nil); err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not update cron schedule/path"))
			return
		}
		// Update the non-cron fields on the triggers row.
		updated, err = s.store.UpdateTrigger(r.Context(), id, req.Enabled, configBytes, batchSizeMax, batchWindowMs, maxAttempts, payloadMaxBytes, brokerPoisonStrategy, filterCriteriaBytes, source)
		if err != nil {
			api.WriteProblem(w, triggerStoreProblem(err, "could not update trigger"))
			return
		}
	} else {
		updated, err = s.store.UpdateTrigger(r.Context(), id, req.Enabled, configBytes, batchSizeMax, batchWindowMs, maxAttempts, payloadMaxBytes, brokerPoisonStrategy, filterCriteriaBytes, source)
		if err != nil {
			api.WriteProblem(w, triggerStoreProblem(err, "could not update trigger"))
			return
		}
		if req.Delivery != nil && *req.Delivery != triggerDeliveryOrDefault(updated.Delivery) {
			if updated, err = s.setTriggerDelivery(r.Context(), id, *req.Delivery); err != nil {
				api.WriteProblem(w, api.ErrCapacity("could not change trigger delivery"))
				return
			}
		}
	}
	triggerUUID := uuidFromPgtype(updated.ID).String()
	appUUID := uuidFromPgtype(updated.AppID).String()
	_ = s.notif.Notify(r.Context(), db.NotifyTriggerChanged,
		notifyTriggerChangedJSON("updated", appUUID, triggerUUID))
	oldT, newT := map[string]any{}, map[string]any{}
	if req.Enabled != nil {
		oldT["enabled"] = t.Enabled
		newT["enabled"] = updated.Enabled
	}
	if req.MaxAttempts != nil {
		oldT["max_attempts"] = t.MaxAttempts
		newT["max_attempts"] = updated.MaxAttempts
	}
	if req.Delivery != nil {
		oldT["delivery"] = triggerDeliveryOrDefault(t.Delivery)
		newT["delivery"] = triggerDeliveryOrDefault(updated.Delivery)
	}
	s.audit.Emit(r.Context(), "trigger.updated", &acct.ID, map[string]any{
		"trigger_id": triggerUUID,
		"app_id":     appUUID,
		"old":        oldT,
		"new":        newT,
	})
	writeJSON(w, http.StatusOK, triggerResponse(updated))
}

// --- deleteTrigger ---------------------------------------------------------

// deleteTrigger handles DELETE /v1/triggers/{id}.
//
// Cascades to trigger_records + trigger_dead_letter (SQL ON DELETE
// CASCADE at migrations/00267_triggers.sql). The dispatch tick
// (commit #14) reads trigger_records and ignores gone triggers.
func (s *server) deleteTrigger(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id, ok := parseTriggerID(w, r)
	if !ok {
		return
	}
	t, err := s.store.TriggerByID(r.Context(), id)
	if err != nil {
		s.notFound(w, "no such trigger")
		return
	}
	app, err := s.store.AppByID(r.Context(), uuidFromPgtype(t.AppID).String())
	if err != nil || app.AccountID != acct.ID {
		s.notFound(w, "no such trigger")
		return
	}
	if !publicTriggerWritable(w, t) {
		return
	}
	if err := s.store.DeleteTrigger(r.Context(), id, uuidFromPgtype(t.AppID).String()); err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not delete trigger"))
		return
	}
	triggerUUID := uuidFromPgtype(t.ID).String()
	appUUID := uuidFromPgtype(t.AppID).String()
	_ = s.notif.Notify(r.Context(), db.NotifyTriggerChanged,
		notifyTriggerChangedJSON("deleted", appUUID, triggerUUID))
	s.audit.Emit(r.Context(), "trigger.deleted", &acct.ID, map[string]any{
		"trigger_id": triggerUUID,
		"app_id":     appUUID,
	})
	w.WriteHeader(http.StatusNoContent)
}

func publicTriggerWritable(w http.ResponseWriter, trigger sqlc.Trigger) bool {
	if !trigger.QueueBindingID.Valid {
		return true
	}
	api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeValidation,
		"Queue consumer is binding-owned", "manage this consumer through its queue binding"))
	return false
}

// triggerKindEnableProblem refuses to enable a broker trigger the plan no
// longer includes, as after a downgrade: the scheduler would not poll it.
func triggerKindEnableProblem(plan api.Plan, t sqlc.Trigger, enable *bool) *api.Problem {
	kind := api.TriggerKind(t.Kind)
	if enable == nil || !*enable {
		return nil
	}
	switch kind {
	case api.TriggerKindKafka, api.TriggerKindNATS, api.TriggerKindRedisStreams:
		if !plan.AllowsTriggerKind(kind) {
			return api.ErrTriggerKindNotAllowed(plan, kind)
		}
	}
	return nil
}

// --- pause / resume --------------------------------------------------------

// pauseTrigger / resumeTrigger flip Enabled via UpdateTrigger.
// They exist as separate routes because the dashboard renders them
// as named buttons + the SDK uses the verb-first form.
func (s *server) pauseTrigger(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.setTriggerEnabled(w, r, acct, false, "paused")
}

func (s *server) resumeTrigger(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.setTriggerEnabled(w, r, acct, true, "resumed")
}

func (s *server) setTriggerEnabled(w http.ResponseWriter, r *http.Request, acct state.Account, enabled bool, op string) {
	id, ok := parseTriggerID(w, r)
	if !ok {
		return
	}
	t, err := s.store.TriggerByID(r.Context(), id)
	if err != nil {
		s.notFound(w, "no such trigger")
		return
	}
	app, err := s.store.AppByID(r.Context(), uuidFromPgtype(t.AppID).String())
	if err != nil || app.AccountID != acct.ID {
		s.notFound(w, "no such trigger")
		return
	}
	if !publicTriggerWritable(w, t) {
		return
	}
	if problem := triggerKindEnableProblem(acct.Plan, t, &enabled); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	updated, err := s.store.UpdateTrigger(r.Context(), id, &enabled, nil, nil, nil, nil, nil, nil, nil, nil)
	if err != nil {
		api.WriteProblem(w, triggerStoreProblem(err, "could not update trigger"))
		return
	}
	triggerUUID := uuidFromPgtype(updated.ID).String()
	appUUID := uuidFromPgtype(updated.AppID).String()
	_ = s.notif.Notify(r.Context(), db.NotifyTriggerChanged,
		notifyTriggerChangedJSON(op, appUUID, triggerUUID))
	s.audit.Emit(r.Context(), "trigger."+op, &acct.ID, map[string]any{
		"trigger_id": triggerUUID,
		"app_id":     appUUID,
		"enabled":    enabled,
	})
	writeJSON(w, http.StatusOK, triggerResponse(updated))
}

// --- records / dlq / metrics ----------------------------------------------

// listTriggerRecords handles GET /v1/triggers/{id}/records.
func (s *server) listTriggerRecords(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id, ok := parseTriggerID(w, r)
	if !ok {
		return
	}
	if !s.authoriseTriggerRead(w, r, acct, id) {
		return
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		n, perr := strconv.Atoi(v)
		if perr != nil || n < 1 || n > 200 {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad limit", "expected 1..200"))
			return
		}
		limit = n
	}
	recordState := r.URL.Query().Get("state")
	if problem := triggerinput.RecordState(recordState); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	rows, err := s.triggerRecords(r.Context(), id, recordState, int32(limit))
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("list trigger records"))
		return
	}
	out := make([]api.TriggerRecord, 0, len(rows))
	for _, rec := range rows {
		out = append(out, triggerRecordResponse(rec))
	}
	writeJSON(w, http.StatusOK, api.ListTriggerRecordsResponse{Records: out})
}

// triggerRecords lists a trigger's newest records, all of them or the ones in
// recordState.
func (s *server) triggerRecords(ctx context.Context, triggerID, recordState string, limit int32) ([]sqlc.TriggerRecord, error) {
	if recordState == "" {
		return s.store.ListTriggerRecordsForTrigger(ctx, triggerID, limit)
	}
	lister, ok := s.store.(state.TriggerRecordStateLister)
	if !ok {
		return nil, errors.New("trigger record state filter unavailable")
	}
	return lister.ListTriggerRecordsInState(ctx, triggerID, recordState, limit)
}

// retryTriggerRecord handles POST /v1/triggers/{id}/records/{rid}/retry.
//
// Forces a record back into pending with attempts=0. Operator
// verb — distinct from the dispatcher-initiated retry that the
// MarkTriggerRecordRetry store method issues. Until a dedicated
// store method lands (PR-B scope), we synthesize the write
// inline: this is a small one-line UPDATE that doesn't belong
// on the dispatcher's interface.
//
// The record must belong to the trigger in the URL: the store call is
// scoped by trigger and app, so another trigger's record is a 404.
func (s *server) retryTriggerRecord(w http.ResponseWriter, r *http.Request, acct state.Account) {
	trigger, recID, ok := s.triggerRecordForWrite(w, r, acct)
	if !ok {
		return
	}
	if err := s.store.RetryTriggerRecordByOperator(r.Context(), uuidFromPgtype(trigger.AppID).String(),
		uuidFromPgtype(trigger.ID).String(), recID); err != nil {
		if errors.Is(err, state.ErrDeadLetterNotReplayable) {
			api.WriteProblem(w, api.ErrDeadLetterNotReplayable())
			return
		}
		if errors.Is(err, state.ErrConflict) {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Record is being delivered", "retry after the active claim settles"))
			return
		}
		if errors.Is(err, state.ErrNotFound) {
			s.notFound(w, "no such record")
			return
		}
		if problem := appevents.QueueCapProblem(err); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		api.WriteProblem(w, api.ErrCapacity("could not retry record"))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// dropTriggerRecord handles POST /v1/triggers/{id}/records/{rid}/drop.
// Like retry, it acts only on a record of the trigger in the URL.
func (s *server) dropTriggerRecord(w http.ResponseWriter, r *http.Request, acct state.Account) {
	trigger, recID, ok := s.triggerRecordForWrite(w, r, acct)
	if !ok {
		return
	}
	if err := s.store.DropTriggerRecordByOperator(r.Context(), uuidFromPgtype(trigger.AppID).String(),
		uuidFromPgtype(trigger.ID).String(), recID); err != nil {
		if errors.Is(err, state.ErrNotFound) {
			s.notFound(w, "no such record")
			return
		}
		api.WriteProblem(w, api.ErrCapacity("could not drop record"))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// listTriggerDeadLetter handles GET /v1/triggers/{id}/dlq.
func (s *server) listTriggerDeadLetter(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id, ok := parseTriggerID(w, r)
	if !ok {
		return
	}
	if !s.authoriseTriggerRead(w, r, acct, id) {
		return
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		n, perr := strconv.Atoi(v)
		if perr != nil || n < 1 || n > 200 {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad limit", "expected 1..200"))
			return
		}
		limit = n
	}
	rows, err := s.store.ListTriggerDeadLetter(r.Context(), id, int32(limit))
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("list dead letter"))
		return
	}
	out := make([]api.TriggerDeadLetter, 0, len(rows))
	for _, dl := range rows {
		out = append(out, triggerDeadLetterResponse(dl))
	}
	writeJSON(w, http.StatusOK, api.ListTriggerDeadLetterResponse{Records: out})
}

// getTriggerMetrics handles GET /v1/triggers/{id}/metrics.
//
// Counts the trigger's records by state, each count stopping at
// api.TriggerMetricsCountLimit, and reports the scheduler's last
// observation of its broker consumer: liveness, the last error and the
// broker's lag (ADR-20261101104512). The Prometheus surface
// (`/v1/metrics`) is the authoritative counters path.
func (s *server) getTriggerMetrics(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id, ok := parseTriggerID(w, r)
	if !ok {
		return
	}
	if !s.authoriseTriggerRead(w, r, acct, id) {
		return
	}
	metrics, err := s.aggregateTriggerMetrics(r.Context(), id)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("metrics"))
		return
	}
	metrics.TriggerID = id
	if metrics.Consumer, err = s.triggerConsumerStatus(r.Context(), id); err != nil {
		api.WriteProblem(w, api.ErrInternal("could not load trigger consumer health"))
		return
	}
	writeJSON(w, http.StatusOK, metrics)
}

// triggerConsumerStatus is the scheduler's last observation of the
// trigger's consumer, nil before its first poll.
func (s *server) triggerConsumerStatus(ctx context.Context, id string) (*api.TriggerConsumerStatus, error) {
	healthStore, ok := s.store.(state.TriggerConsumerHealthStore)
	if !ok {
		return nil, nil
	}
	health, err := healthStore.TriggerConsumerHealth(ctx, id)
	if errors.Is(err, state.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("trigger consumer health: %w", err)
	}
	return &api.TriggerConsumerStatus{
		Liveness:      queueBindingConsumerLiveness(time.Now().UTC(), health),
		LastPollAt:    health.LastPollAt,
		LastSuccessAt: health.LastSuccessAt,
		LastErrorAt:   health.LastErrorAt,
		LastError:     health.LastError,
		LagMessages:   health.LagMessages,
		LagAgeSeconds: health.LagAgeSeconds,
	}, nil
}

// batchCreateTrigger handles POST /v1/triggers:batch_create.
//
// Inline-manifest path. Customers ship a gregale.yaml blob in the
// request body and the server fans it out through the same store
// helpers createTrigger uses. Distinct from POST /v1/triggers so
// the dashboard can differentiate "add one trigger" from "apply
// manifest".
//
// Per-trigger errors are accumulated into the response so a partial
// success is observable (vs fail-loud on the first 4xx).
func (s *server) batchCreateTrigger(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.CreateTriggerBatchRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	if req.AppID == "" {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", "app_id is required"))
		return
	}
	m, prob := validateManifestBytes([]byte(req.ManifestYAML), acct.Plan, s.manifestAgents(acct, requestOrgID(r)))
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if m == nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request",
			"manifest_yaml is empty"))
		return
	}
	if m.AsyncRoutes != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, CodeAppManifestInvalid,
			"Invalid manifest", "async_routes are applied by source deployments, not the trigger batch-create endpoint"))
		return
	}
	app, err := s.store.AppByID(r.Context(), req.AppID)
	if err != nil || app.AccountID != acct.ID {
		s.notFound(w, "no such app")
		return
	}
	if prob := s.authorizeNamedApp(r, acct, app); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	limits, ok := api.LimitsFor(acct.Plan)
	if !ok {
		// No entry for this plan (migrated stale plan string) — the
		// Free tier is the fail-closed default. TriggersAllowed is
		// false on Free, so the loop below rejects every entry
		// before it touches the store.
		limits, _ = api.LimitsFor(api.PlanFree)
	}
	out := make([]api.Trigger, 0, len(m.Triggers))
	errs := make([]batchError, 0)
	for _, t := range m.Triggers {
		if t.Kind == gregalemanifest.TriggerKindCron {
			errs = append(errs, batchError{Slug: t.Slug, Message: "kind=cron triggers must be created via POST /v1/crons"})
			continue
		}
		kind := api.TriggerKind(t.Kind)
		if !acct.Plan.AllowsTriggerKind(kind) {
			errs = append(errs, batchError{Slug: t.Slug, Message: api.ErrTriggerKindNotAllowed(acct.Plan, kind).Detail})
			continue
		}
		if t.Slug == "" {
			errs = append(errs, batchError{Slug: t.Slug, Message: "slug is required"})
			continue
		}
		config := marshalConfig(t.Config)
		createReq := api.CreateTriggerRequest{
			Kind:                 kind,
			Config:               config,
			RetryPolicy:          retryPolicyDTOFromManifest(t.RetryPolicy),
			BatchSizeMax:         positiveIntPointer(t.BatchSizeMax),
			BatchWindowMs:        positiveIntPointer(t.BatchWindowMs),
			MaxAttempts:          positiveIntPointer(t.MaxAttempts),
			PayloadMaxBytes:      positiveIntPointer(t.PayloadMaxBytes),
			BrokerPoisonStrategy: nonEmptyStringPointer(t.BrokerPoisonStrategy),
			Delivery:             nonEmptyStringPointer(t.Delivery),
		}
		if problem := applyTriggerRetryPolicy(&createReq); problem != nil {
			errs = append(errs, batchError{Slug: t.Slug, Message: problem.Detail})
			continue
		}
		delivery, problem := s.requestedTriggerDelivery(appFlagSubject(acct, app), kind, createReq.Delivery)
		if problem != nil {
			errs = append(errs, batchError{Slug: t.Slug, Message: problem.Detail})
			continue
		}
		config = createReq.Config
		filter, problem := triggerinput.Filter(kind, t.FilterCriteria.API())
		if problem != nil {
			errs = append(errs, batchError{Slug: t.Slug, Message: problem.Detail})
			continue
		}
		realtimeCfg, problem := s.prepareRealtimeTrigger(r.Context(), acct, &createReq)
		if problem != nil {
			errs = append(errs, batchError{Slug: t.Slug, Message: problem.Detail})
			continue
		}
		bsm, bwm, ma, pmb, bps, problem := enforceCreateTriggerCaps(&createReq, acct.Plan, limits)
		if problem != nil {
			errs = append(errs, batchError{Slug: t.Slug, Message: problem.Detail})
			continue
		}
		if realtimeCfg != nil {
			bsm, ma = managedrealtime.RealtimeTriggerBatchSize(delivery, createReq.BatchSizeMax), 1
		}
		sealedConfig, problem := sealTriggerConfig(kind, config)
		if problem != nil {
			errs = append(errs, batchError{Slug: t.Slug, Message: problem.Detail})
			continue
		}
		enableAtCreate := t.IsEnabled() && t.WorkPolicy == "" && realtimeCfg == nil
		initialEnabled := enableAtCreate && delivery == api.TriggerDeliveryRecord
		created, err := s.store.CreateTriggerIfUnderQuota(r.Context(),
			req.AppID,
			string(t.Kind), t.Slug, initialEnabled && filter == nil, sealedConfig,
			triggerSourceForConfig(kind, sealedConfig),
			bsm, bwm, ma, pmb, bps, limits)
		if err != nil {
			var qe *state.TriggerQuotaError
			switch {
			case errors.As(err, &qe):
				errs = append(errs, batchError{Slug: t.Slug, Message: "quota: " + string(qe.Scope)})
			case errors.Is(err, state.ErrNotFound):
				errs = append(errs, batchError{Slug: t.Slug, Message: "no such app"})
			default:
				message := "internal error"
				if problem := triggerinput.StoreProblem(err); problem != nil {
					message = problem.Detail
				}
				errs = append(errs, batchError{Slug: t.Slug, Message: message})
			}
			continue
		}
		if created, problem = s.applyTriggerFilter(r.Context(), created, filter, initialEnabled); problem != nil {
			errs = append(errs, batchError{Slug: t.Slug, Message: problem.Detail})
			continue
		}
		if delivery != api.TriggerDeliveryRecord {
			if created, problem = s.applyTriggerDelivery(r.Context(), created, delivery, enableAtCreate); problem != nil {
				errs = append(errs, batchError{Slug: t.Slug, Message: problem.Detail})
				continue
			}
		}
		if realtimeCfg != nil {
			bound, problem := s.bindRealtimeTrigger(r.Context(), acct, created, *realtimeCfg, t.IsEnabled())
			if problem != nil {
				errs = append(errs, batchError{Slug: t.Slug, Message: problem.Detail})
				continue
			}
			created = bound
		}
		if t.WorkPolicy != "" {
			bindings, ok := s.store.(state.TriggerWorkBindingStore)
			if !ok {
				_ = s.store.DeleteTrigger(r.Context(), created.ID.String(), req.AppID)
				errs = append(errs, batchError{Slug: t.Slug, Message: "trigger work bindings unavailable"})
				continue
			}
			if _, bindErr := bindings.SetTriggerWorkBinding(r.Context(), req.AppID, created.ID.String(),
				t.WorkPolicy, t.WorkKey, t.WorkFairnessKey); bindErr != nil {
				_ = s.store.DeleteTrigger(r.Context(), created.ID.String(), req.AppID)
				errs = append(errs, batchError{Slug: t.Slug, Message: "work binding: " + bindErr.Error()})
				continue
			}
			if t.IsEnabled() {
				enabled := true
				created, err = s.store.UpdateTrigger(r.Context(), created.ID.String(), &enabled,
					nil, nil, nil, nil, nil, nil, nil, nil)
				if err != nil {
					_ = s.store.DeleteTrigger(r.Context(), created.ID.String(), req.AppID)
					errs = append(errs, batchError{Slug: t.Slug, Message: triggerStoreProblem(err, "could not enable trigger").Detail})
					continue
				}
			}
		}
		out = append(out, triggerResponse(created))
	}
	if failed := s.applyBatchEventTriggers(r.Context(), acct, app, m.EventTriggers); failed != nil {
		errs = append(errs, *failed)
	}
	writeJSON(w, http.StatusOK, batchCreateResponse{Created: out, Errors: errs})
}

// batchCreateResponse is the per-trigger success/error list shape.
type batchCreateResponse struct {
	Created []api.Trigger `json:"created"`
	Errors  []batchError  `json:"errors,omitempty"`
}

type batchError struct {
	Slug    string `json:"slug,omitempty"`
	Message string `json:"message"`
}

// marshalConfig JSON-encodes a map[string]any manifest config into
// the bytes the store persists. nil / empty maps encode as "{}" so
// the SQL NOT NULL DEFAULT '{}' constraint always holds.
func marshalConfig(c map[string]any) []byte {
	if len(c) == 0 {
		return []byte("{}")
	}
	b, _ := json.Marshal(c)
	return b
}

// --- trigger response projections -----------------------------------------

// triggerRecordResponse mirrors sqlc.TriggerRecord onto the wire
// shape. JSON-blob fields (payload / headers / metadata) emit as
// raw strings rather than re-decoded — keeps the wire stable across
// broker library upgrades.
func triggerRecordResponse(rec sqlc.TriggerRecord) api.TriggerRecord {
	out := api.TriggerRecord{
		ID:             uuidFromPgtype(rec.ID).String(),
		TriggerID:      uuidFromPgtype(rec.TriggerID).String(),
		ItemIdentifier: rec.ItemIdentifier,
		Payload:        string(rec.Payload),
		Headers:        string(rec.Headers),
		Metadata:       string(rec.Metadata),
		State:          rec.State,
		Attempts:       int(rec.Attempts),
		NextFireAt:     rec.NextFireAt.Time,
		ReceivedAt:     rec.ReceivedAt.Time,
	}
	if rec.LastError.Valid && rec.LastError.String != "" {
		s := rec.LastError.String
		out.LastError = &s
	}
	if rec.LastDispatchedAt.Valid {
		t := rec.LastDispatchedAt.Time
		out.LastDispatchedAt = &t
	}
	return out
}

// triggerDeadLetterResponse mirrors sqlc.TriggerDeadLetter onto
// the wire shape. Detail is opaque JSON so the dashboard can
// decide per-reason rendering (a poison_record payload is rendered
// differently from a max_attempts one).
func triggerDeadLetterResponse(dl sqlc.TriggerDeadLetter) api.TriggerDeadLetter {
	return api.TriggerDeadLetter{
		RecordID:  uuidFromPgtype(dl.RecordID).String(),
		TriggerID: uuidFromPgtype(dl.TriggerID).String(),
		Reason:    dl.Reason,
		RoutedTo:  dl.RoutedTo,
		Detail:    string(dl.Detail),
		CreatedAt: dl.CreatedAt.Time,
	}
}

// --- helpers ---------------------------------------------------------------

// parseTriggerID is the shared {id} path-param decoder for trigger
// routes. Emits a 400 Problem on a malformed UUID and writes
// through the supplied ResponseWriter so the caller can `if !ok
// { return }` cleanly. Returns the canonical lowercase string form
// (uuid.Parse normalises), which is what the Store interface
// methods expect.
func parseTriggerID(w http.ResponseWriter, r *http.Request) (string, bool) {
	idStr := r.PathValue("id")
	uid, err := uuid.Parse(idStr)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Bad trigger id", err.Error()))
		return "", false
	}
	return uid.String(), true
}

// parseTriggerRecordID is the shared {rid} path-param decoder for
// the /records/{rid}/* routes.
func parseTriggerRecordID(w http.ResponseWriter, r *http.Request) (string, bool) {
	idStr := r.PathValue("rid")
	uid, err := uuid.Parse(idStr)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Bad record id", err.Error()))
		return "", false
	}
	return uid.String(), true
}

// triggerRecordForWrite authorises a record mutation. Its routes require the
// deploy-write scope (server.go), so a read-only key never gets here; the {id}
// trigger must be the caller's (ownedTrigger) and {rid} a well-formed record
// id. The store call that follows scopes the record by the returned trigger's
// id and app, so a record of another trigger, app or account answers 404.
func (s *server) triggerRecordForWrite(w http.ResponseWriter, r *http.Request, acct state.Account) (sqlc.Trigger, string, bool) {
	tID, ok := parseTriggerID(w, r)
	if !ok {
		return sqlc.Trigger{}, "", false
	}
	trigger, ok := s.ownedTrigger(w, r, acct, tID)
	if !ok {
		return sqlc.Trigger{}, "", false
	}
	recID, ok := parseTriggerRecordID(w, r)
	if !ok {
		return sqlc.Trigger{}, "", false
	}
	return trigger, recID, true
}

// authoriseTriggerRead resolves the trigger + app + account and
// emits a 404 (intentionally not 403 — see handlers_ext.go for
// precedent) if either step fails. Both fail branches use
// identical copy so a probe cannot distinguish "wrong id" from
// "someone else's trigger". Returns true when the caller is
// authorised; false when a response has already been written.
func (s *server) authoriseTriggerRead(w http.ResponseWriter, r *http.Request, acct state.Account, id string) bool {
	_, ok := s.ownedTrigger(w, r, acct, id)
	return ok
}

// ownedTrigger returns the trigger when its app belongs to acct, and
// otherwise writes the 404 authoriseTriggerRead documents.
func (s *server) ownedTrigger(w http.ResponseWriter, r *http.Request, acct state.Account, id string) (sqlc.Trigger, bool) {
	t, err := s.store.TriggerByID(r.Context(), id)
	if err != nil {
		s.notFound(w, "no such trigger")
		return sqlc.Trigger{}, false
	}
	app, err := s.store.AppByID(r.Context(), uuidFromPgtype(t.AppID).String())
	if err != nil || app.AccountID != acct.ID {
		s.notFound(w, "no such trigger")
		return sqlc.Trigger{}, false
	}
	return t, true
}

// intFrom returns *p when non-nil, 0 otherwise. Helper for the
// "default if 0" pattern on UpdateTriggerRequest's optional fields.
func intFrom(p *int) int {
	if p == nil {
		return 0
	}
	return *p
}

// validateTriggerConfig round-trips the request's Config blob
// through the per-kind validator in pkg/gregalemanifest. Used by
// createTrigger + updateTrigger + batchCreateTrigger so the HTTP
// path stays in lockstep with the manifest path.
//
// We construct a synthetic single-trigger Manifest, validate it,
// and return the wrapped error if non-nil. The package's
// per-kind validator is otherwise unexported (validateKindConfig).
func validateTriggerConfig(kind api.TriggerKind, raw json.RawMessage) error {
	var envelope struct {
		RetryPolicy *api.RetryPolicyDTO `json:"retry_policy"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &envelope); err != nil {
			return err
		}
		if problem := validateTriggerRetryPolicy(envelope.RetryPolicy); problem != nil {
			return errors.New(problem.Detail)
		}
	}
	probe := &gregalemanifest.Manifest{Triggers: []gregalemanifest.Trigger{{
		Kind: gregalemanifest.TriggerKind(kind),
		App:  "probe-app",
		Slug: "probe-trigger",
	}}}
	if raw != nil {
		var anyMap map[string]any
		if err := json.Unmarshal(raw, &anyMap); err != nil {
			return err
		}
		probe.Triggers[0].Config = anyMap
	}
	return probe.Validate()
}

// sealTriggerConfig seals a new trigger config's credentials to the
// delivery domain, which schedd opens them with (ADR 20261022111812).
func sealTriggerConfig(kind api.TriggerKind, raw json.RawMessage) (json.RawMessage, *api.Problem) {
	return sealTriggerConfigWith(triggerconfig.Seal, kind, raw)
}

// sealMergedTriggerConfig seals an updated config's new credentials and
// keeps the stored ciphertext the merge carried over.
func sealMergedTriggerConfig(kind api.TriggerKind, merged json.RawMessage) (json.RawMessage, *api.Problem) {
	return sealTriggerConfigWith(triggerconfig.SealMerged, kind, merged)
}

func sealTriggerConfigWith(seal func(api.TriggerKind, json.RawMessage, []*agekey.Recipient) (json.RawMessage, error), kind api.TriggerKind, raw json.RawMessage) (json.RawMessage, *api.Problem) {
	var recipients []*agekey.Recipient
	if setSecretRecipient != nil {
		// Without a recipient the seal fails only for a config that holds a
		// credential, as it always has.
		recipients, _ = triggerConfigRecipients()
	}
	sealed, err := seal(kind, raw, recipients)
	if err == nil {
		return sealed, nil
	}
	var problem *api.Problem
	if errors.As(err, &problem) {
		return nil, problem
	}
	return nil, api.ErrSecretStoreUnavailable()
}

// mergeTriggerConfigForUpdate merges an update into the stored config
// without opening it: apid holds no identity for trigger credentials.
func mergeTriggerConfigForUpdate(kind api.TriggerKind, stored, incoming json.RawMessage) (json.RawMessage, *api.Problem) {
	merged, err := triggerconfig.MergeForUpdate(kind, stored, incoming)
	if errors.Is(err, triggerconfig.ErrCredentialMove) {
		return nil, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation, "Credential required", err.Error())
	}
	if err != nil {
		return nil, api.ErrSecretStoreUnavailable()
	}
	return merged, nil
}

// kafkaSkipVerifyRequested returns true iff the trigger Config
// blob carries a kafka.tls.skip_verify=true leaf. Used by
// createTrigger + updateTrigger to gate the TLSSkipVerifyAllowed
// plan flag (PR #993 / issue #757 review MED-4). Non-kafka kinds
// always return false (the field is meaningless for them). A
// malformed Config blob returns (false, err) so the caller can
// surface the validator's error rather than silently allowing the
// gate to fall through.
//
// Mirrors validateTriggerConfig's permissive decode (the same
// json.Unmarshal into map[string]any), but extracts the single
// bool we care about. Re-decode rather than re-using
// gregalemanifest's typed KafkaConfig because we don't want the
// createTrigger handler to take on a hard dependency on the
// manifest package's exact field shape — the validator owns the
// shape contract, this helper just reads one leaf.
func kafkaSkipVerifyRequested(kind api.TriggerKind, raw json.RawMessage) (bool, error) {
	if kind != api.TriggerKindKafka {
		return false, nil
	}
	if len(raw) == 0 {
		return false, nil
	}
	var cfg struct {
		Brokers []string `json:"brokers"`
		TLS     *struct {
			SkipVerify bool `json:"skip_verify"`
		} `json:"tls"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return false, err
	}
	if cfg.TLS == nil {
		return false, nil
	}
	return cfg.TLS.SkipVerify, nil
}

// aggregateTriggerMetrics counts the trigger's records by state, each
// count stopping at api.TriggerMetricsCountLimit. A store without the
// counter (narrow test stores) counts the newest 1000 rows instead.
func (s *server) aggregateTriggerMetrics(ctx context.Context, id string) (api.TriggerMetricsResponse, error) {
	if counter, ok := s.store.(state.TriggerRecordStateCounter); ok {
		counts, err := counter.CountTriggerRecordsByState(ctx, id, api.TriggerMetricsCountLimit)
		if err != nil {
			return api.TriggerMetricsResponse{}, err
		}
		return api.TriggerMetricsResponse{
			PendingCount: int(counts.Pending), ClaimedCount: int(counts.Claimed),
			SucceededCount: int(counts.Succeeded), RetryCount: int(counts.Retry),
			DeadLetterCount: int(counts.DeadLetter), CountLimit: api.TriggerMetricsCountLimit,
		}, nil
	}
	rows, err := s.store.ListTriggerRecordsForTrigger(ctx, id, int32(1000))
	if err != nil {
		return api.TriggerMetricsResponse{}, err
	}
	var m api.TriggerMetricsResponse
	for _, rec := range rows {
		switch rec.State {
		case triggerRecordStatePending:
			m.PendingCount++
		case triggerRecordStateClaimed:
			m.ClaimedCount++
		case triggerRecordStateSucceeded:
			m.SucceededCount++
		case triggerRecordStateRetry:
			m.RetryCount++
		case triggerRecordStateDeadLetter:
			m.DeadLetterCount++
		}
	}
	return m, nil
}

// _ keeps go vet happy about the time import (used by the
// trigger_metrics response's CreatedAt formatting in the future).
var _ = time.Now

// trigger_records state-machine constants (match the CHECK on
// trigger_records.state in migrations/00297_triggers.sql). CI
// lint rule goconst would otherwise flag the per-record status
// comparisons in aggregateTriggerMetrics as duplicates.
const (
	triggerRecordStatePending    = "pending"
	triggerRecordStateClaimed    = "claimed"
	triggerRecordStateSucceeded  = "succeeded"
	triggerRecordStateRetry      = "retry"
	triggerRecordStateDeadLetter = "dead_letter"
)

// triggerScheduleProblem checks a cron trigger's new schedule: its syntax
// first, then the plan's frequency cap, as cron create and update do
// (ADR-20261130160000).
func (s *server) triggerScheduleProblem(ctx context.Context, app state.App, plan api.Plan, schedule string) *api.Problem {
	if problem := cronScheduleProblem(schedule); problem != nil {
		return problem
	}
	return s.cronFrequencyProblem(ctx, app, plan, schedule)
}
