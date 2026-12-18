package state

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// The policy and GET paths are captured at admission. Only the routing commit
// starts the verification clock. Health writes can never reopen that commit.
type rollbackHealthKey struct{}
type rollbackHealthConfig struct {
	policy                                           api.DatabaseSwitchHealthPolicy
	paths                                            []string
	beforeCutover                                    bool
	progressive                                      bool
	guardRegressions                                 bool
	trafficWindowSeconds                             int32
	undoOnHealthFailure                              bool
	undoOnLatencyFailure                             bool
	liveTraffic, verifyLatency, undoOnTrafficFailure bool
}

func WithRollbackHealth(ctx context.Context, policy api.DatabaseSwitchHealthPolicy, paths []string) context.Context {
	return WithVerifiedRollback(ctx, policy, paths, false)
}

func WithVerifiedRollback(ctx context.Context, policy api.DatabaseSwitchHealthPolicy, paths []string, beforeCutover bool) context.Context {
	return WithRollbackVerification(ctx, policy, paths, beforeCutover, false)
}

func WithRollbackVerification(ctx context.Context, policy api.DatabaseSwitchHealthPolicy, paths []string, beforeCutover, undoOnHealthFailure bool) context.Context {
	return context.WithValue(ctx, rollbackHealthKey{}, rollbackHealthConfig{policy: policy, paths: slices.Clone(paths), beforeCutover: beforeCutover, undoOnHealthFailure: undoOnHealthFailure})
}

// WithRollbackLiveTraffic adds a second gate to a verified app rollback.
func WithRollbackLiveTraffic(ctx context.Context, undo bool) context.Context {
	return WithRollbackTrafficChecks(ctx, false, undo)
}

// WithRollbackTrafficChecks keeps latency verification separate from
// permission to undo on a confirmed 5xx breach.
func WithRollbackTrafficChecks(ctx context.Context, latency, undoOn5xx bool) context.Context {
	cfg, _ := ctx.Value(rollbackHealthKey{}).(rollbackHealthConfig)
	cfg.liveTraffic, cfg.verifyLatency, cfg.undoOnTrafficFailure = true, latency, undoOn5xx
	return context.WithValue(ctx, rollbackHealthKey{}, cfg)
}

// WithProgressiveRollback requires prepared and production checks, plus both
// route budgets. It does not grant permission for a post-cutover undo.
func WithProgressiveRollback(ctx context.Context) context.Context {
	cfg, _ := ctx.Value(rollbackHealthKey{}).(rollbackHealthConfig)
	cfg.progressive, cfg.beforeCutover, cfg.liveTraffic, cfg.verifyLatency = true, true, true, true
	return context.WithValue(ctx, rollbackHealthKey{}, cfg)
}

// WithRollbackRegressionGuard requires a relative comparison at each partial split.
func WithRollbackRegressionGuard(ctx context.Context) context.Context {
	cfg, _ := ctx.Value(rollbackHealthKey{}).(rollbackHealthConfig)
	cfg.guardRegressions = true
	return context.WithValue(ctx, rollbackHealthKey{}, cfg)
}

// WithRollbackTrafficWindow pins the optional longer sampling window.
func WithRollbackTrafficWindow(ctx context.Context, seconds int32) context.Context {
	cfg, _ := ctx.Value(rollbackHealthKey{}).(rollbackHealthConfig)
	cfg.trafficWindowSeconds = seconds
	return context.WithValue(ctx, rollbackHealthKey{}, cfg)
}

// WithRollbackLatencyUndo opts a guarded progressive rollback into p95 recovery.
func WithRollbackLatencyUndo(ctx context.Context) context.Context {
	cfg, _ := ctx.Value(rollbackHealthKey{}).(rollbackHealthConfig)
	cfg.undoOnLatencyFailure = true
	return context.WithValue(ctx, rollbackHealthKey{}, cfg)
}

func bindRollbackHealth(ctx context.Context, r *api.RollbackOperation) error {
	cfg, ok := ctx.Value(rollbackHealthKey{}).(rollbackHealthConfig)
	if !ok {
		return nil
	}
	if r.Scope != api.DefaultEnvScope || cfg.policy.Validate() != nil || len(cfg.paths) == 0 || api.ValidateReleaseProbePaths(cfg.paths) != nil ||
		rollbackVerificationFrom(ctx).attempt != "" || cfg.guardRegressions && !cfg.progressive ||
		cfg.undoOnLatencyFailure && (!cfg.progressive || !cfg.guardRegressions) ||
		!api.ValidRollbackTrafficWindow(cfg.trafficWindowSeconds, cfg.progressive, cfg.guardRegressions) {
		return ErrInvalidArgument
	}
	r.Verification = &api.DatabaseSwitchVerification{Policy: cfg.policy}
	r.VerificationPaths = slices.Clone(cfg.paths)
	if cfg.progressive {
		if _, undo := ctx.Value(appRollbackUndoKey{}).(appRollbackUndo); undo || r.Service || !cfg.beforeCutover || !cfg.liveTraffic || !cfg.verifyLatency {
			return ErrInvalidArgument
		}
		r.Progressive = true
		r.GuardRegressions = cfg.guardRegressions
		r.TrafficWindowSeconds = cfg.trafficWindowSeconds
		r.UndoOnLatencyFailure = cfg.undoOnLatencyFailure
	}
	if cfg.undoOnHealthFailure || cfg.liveTraffic {
		_, project := projectRollbackAdmissionFrom(ctx)
		// Only a leased automatic undo can inherit traffic verification.
		// Its monitor revision is checked against the locked source receipt.
		undo, isUndo := ctx.Value(appRollbackUndoKey{}).(appRollbackUndo)
		if project || !standaloneCodeRollback(*r) ||
			isUndo && (undo.lease == nil || cfg.undoOnHealthFailure || cfg.undoOnTrafficFailure) {
			return ErrInvalidArgument
		}
		r.UndoOnHealthFailure = cfg.undoOnHealthFailure
		if cfg.liveTraffic {
			r.LiveTraffic = &api.RollbackLiveTraffic{Status: "pending", VerifyLatency: cfg.verifyLatency}
			r.UndoOnLiveTrafficFailure = cfg.undoOnTrafficFailure
		}
	}
	if cfg.beforeCutover {
		r.PreCutoverHealth = &api.RollbackPreCutoverHealth{Status: "pending"}
	}
	return nil
}

func startRollbackHealth(r *api.RollbackOperation) bool {
	if r.Status != "complete" || r.CompletedAt == nil || r.AuditID == "" || r.Verification == nil || r.Verification.Current != nil {
		return false
	}
	r.Verification.Current = &api.DatabaseSwitchVerificationRun{ID: r.ID, Status: "checking", StartedAt: *r.CompletedAt}
	return true
}
func (m *MemStore) startRollbackHealthLocked(r *api.RollbackOperation) {
	if !startRollbackHealth(r) {
		return
	}
	if m.rollbackHealthDue == nil {
		m.rollbackHealthDue = make(map[string]time.Time)
	}
	m.rollbackHealthDue[r.ID] = time.Now().UTC()
}

const rollbackHealthProbeLease = 3 * api.DatabaseSwitchCheckInterval

type RollbackHealthClaim struct {
	Operation        api.RollbackOperation
	AccountID        string
	LeaseUntil       time.Time
	ProbeLeaseToken  string
	GatewayTimeout   bool
	GatewayAppliedAt *time.Time
}

// CheckingProbes identifies the renewable GET lease. Traffic and undo jobs
// retain their longer, single-claim lease.
func (c RollbackHealthClaim) CheckingProbes() bool {
	v := c.Operation.Verification
	return !c.GatewayTimeout && v != nil && v.Current != nil && v.Current.Status == "checking"
}

type RollbackHealthStore interface {
	ClaimRollbackHealth(context.Context, int) ([]RollbackHealthClaim, error)
	RenewRollbackHealthProbe(context.Context, RollbackHealthClaim) (time.Time, error)
	FinishRollbackHealth(context.Context, RollbackHealthClaim, api.DatabaseSwitchVerificationRun) (api.RollbackOperation, error)
	FinishRollbackTraffic(context.Context, RollbackHealthClaim, RollbackTrafficObservation) (api.RollbackOperation, error)
	FinishRollbackLatencyConfirmation(context.Context, RollbackHealthClaim, RollbackTrafficObservation, error) (api.RollbackOperation, bool, error)
	StopRollbackAutoUndo(context.Context, RollbackHealthClaim, string) error
	RecheckRollbackHealth(context.Context, string, string, string, string) (api.RollbackOperation, error)
}

// Keep these jobs separate from the production verification queue used by
// older apid releases. Each claim leases just one round.
// The lease is checked again under the operation lock when recording evidence.
func (s *PgStore) ClaimRollbackHealth(ctx context.Context, limit int) ([]RollbackHealthClaim, error) {
	rows, err := s.pool.Query(ctx, `
  with due as (
   select op.id, gate.waiting and route.gateways_applied_at is null as gateway_timeout,
          op.receipt#>>'{verification,current,status}'='checking' as probing,
          case when gate.waiting and route.gateways_applied_at is not null then
            jsonb_build_object('generation',route.generation,'status','applied','applied_at',route.gateways_applied_at,
              'expected_gateways',route.gateway_count,'acknowledged_gateways',route.gateway_count)
          end as routing, greatest(gate.started_at,route.gateways_applied_at) as verification_started_at, route.gateways_applied_at
   from deployment_rollback_operations op
   cross join lateral (select coalesce(op.receipt->'stages'->1->'routing' is not null and not (op.receipt ? 'routing')
       and op.receipt->'verification'->'current'->>'status'='checking',false) as waiting,
       coalesce(op.receipt->'stages'->1->'routing' is not null and op.receipt->'verification'->'current'->>'status'='checking',false) as checking,
       (op.receipt#>>'{verification,current,started_at}')::timestamptz as started_at) gate
   left join lateral (
     select r.generation,r.gateways_applied_at, cardinality(gateways.expected) as gateway_count
     from project_rollback_http_recovery r
     cross join lateral (select `+projectRollbackPendingGateways+` as expected) gateways
     where r.rollback_id=op.id and r.target_percent is null and r.gateways_applied_at is not null
       and cardinality(gateways.expected)>0 and gateways.expected <@ `+projectRollbackValidGatewayAcks+`
       and `+projectRollbackRouteCurrent+`
   ) route on gate.checking
   where op.status='complete' and op.rollback_health_after<=now()
     and (op.receipt->'verification'->'current'->>'status'='checking' or op.receipt->>'auto_undo_status'='pending'
          or op.receipt->'live_traffic'->>'status'='checking')
     and (not gate.waiting or route.gateways_applied_at is not null
          or gate.started_at + interval '5 minutes' <= clock_timestamp())
   order by op.rollback_health_after,op.id limit $1 for update of op skip locked
  )
  update deployment_rollback_operations r
  set rollback_health_after=clock_timestamp() +
        case when not due.gateway_timeout and due.probing
             then $2::integer * interval '1 second' else interval '45 seconds' end,
      receipt=(case when due.routing is null then r.receipt else
        jsonb_set(r.receipt,'{verification,current,started_at}',to_jsonb(due.verification_started_at))
        || jsonb_build_object('routing',due.routing) end - 'rollback_health_probe_lease')
        || case when not due.gateway_timeout and due.probing
               then jsonb_build_object('rollback_health_probe_lease',$3::text) else '{}'::jsonb end
  from due, apps a where r.id=due.id and a.id=r.app_id
  returning r.receipt,a.account_id::text,r.rollback_health_after,
            coalesce(r.receipt->>'rollback_health_probe_lease',''),due.gateway_timeout,due.gateways_applied_at`,
		limit, int(rollbackHealthProbeLease/time.Second), uuid.NewString())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RollbackHealthClaim
	for rows.Next() {
		var c RollbackHealthClaim
		if err := rows.Scan(&c.Operation, &c.AccountID, &c.LeaseUntil, &c.ProbeLeaseToken, &c.GatewayTimeout, &c.GatewayAppliedAt); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (m *MemStore) ClaimRollbackHealth(_ context.Context, limit int) ([]RollbackHealthClaim, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []RollbackHealthClaim
	now := time.Now().UTC()
	for id, due := range m.rollbackHealthDue {
		if len(out) >= limit {
			break
		}
		if due.After(now) {
			continue
		}
		r := m.checkedRollbacks[id]
		claim := RollbackHealthClaim{Operation: cloneRollback(r), AccountID: m.apps[r.AppID].AccountID}
		lease := 45 * time.Second
		if claim.CheckingProbes() {
			lease = rollbackHealthProbeLease
			claim.ProbeLeaseToken = uuid.NewString()
			if m.rollbackHealthProbeLeases == nil {
				m.rollbackHealthProbeLeases = make(map[string]string)
			}
			m.rollbackHealthProbeLeases[id] = claim.ProbeLeaseToken
		} else {
			delete(m.rollbackHealthProbeLeases, id)
		}
		claim.LeaseUntil = now.Add(lease)
		m.rollbackHealthDue[id] = claim.LeaseUntil
		out = append(out, claim)
	}
	return out, nil
}

// The claim token stays stable across renewals. If a renewal commits but its
// reply is lost, the same worker can renew again and recover the new expiry.
func (s *PgStore) RenewRollbackHealthProbe(ctx context.Context, c RollbackHealthClaim) (time.Time, error) {
	var until time.Time
	if !c.CheckingProbes() || c.ProbeLeaseToken == "" {
		return until, ErrConflict
	}
	err := s.pool.QueryRow(ctx, `
	  update deployment_rollback_operations
	     set rollback_health_after=greatest(rollback_health_after, clock_timestamp()+$3::integer * interval '1 second')
	   where id=$1 and status='complete' and receipt->>'rollback_health_probe_lease'=$2
	     and $4::timestamptz>clock_timestamp() and rollback_health_after>=$4
	     and receipt#>>'{verification,current,status}'='checking'
	   returning rollback_health_after`, c.Operation.ID, c.ProbeLeaseToken, int(rollbackHealthProbeLease/time.Second), c.LeaseUntil).Scan(&until)
	if errors.Is(err, pgx.ErrNoRows) {
		return until, ErrConflict
	}
	return until, err
}

func (m *MemStore) RenewRollbackHealthProbe(ctx context.Context, c RollbackHealthClaim) (time.Time, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return time.Time{}, err
	}
	id := c.Operation.ID
	current := RollbackHealthClaim{Operation: m.checkedRollbacks[id]}
	until := m.rollbackHealthDue[id]
	now := time.Now().UTC()
	if !c.CheckingProbes() || current.Operation.Status != "complete" || !current.CheckingProbes() ||
		c.ProbeLeaseToken == "" || m.rollbackHealthProbeLeases[id] != c.ProbeLeaseToken ||
		!c.LeaseUntil.After(now) || until.Before(c.LeaseUntil) {
		return time.Time{}, ErrConflict
	}
	if next := now.Add(rollbackHealthProbeLease); next.After(until) {
		until = next
		m.rollbackHealthDue[id] = until
	}
	return until, nil
}

// RollbackHealthProbeDeadline caps fresh GET checks by any open traffic deadline.
func RollbackHealthProbeDeadline(r api.RollbackOperation) time.Time {
	v := r.Verification
	deadline := v.Current.StartedAt.Add(time.Duration(v.Policy.TimeoutSeconds) * time.Second)
	if g := r.LiveTraffic; g != nil && g.Deadline != nil && g.Deadline.Before(deadline) {
		return *g.Deadline
	}
	return deadline
}

type rollbackHealthWrite struct {
	traffic                                         *RollbackTrafficObservation
	latencyConfirmation                             *rollbackLatencyConfirmationWrite
	trafficChanged, monitorChanged, gatewaysChanged bool
	stopAutoUndo                                    string
	expected                                        string
	claim                                           *RollbackHealthClaim
	run                                             api.DatabaseSwitchVerificationRun
}

// Applying a round and requesting a retry use the same locked identity and
// traffic checks. A retry preserves the original result and the latest retries.
func (w rollbackHealthWrite) apply(r *api.RollbackOperation, due *time.Time, live bool, now time.Time) (*time.Time, error) {
	v := r.Verification
	if r.Status != "complete" || r.CompletedAt == nil || r.AuditID == "" || r.Scope != api.DefaultEnvScope || v == nil || v.Current == nil || v.Policy.Validate() != nil {
		return nil, ErrConflict
	}
	prev := v.Current
	if w.stopAutoUndo != "" || w.latencyConfirmation != nil {
		if w.claim == nil || due == nil || !due.Equal(w.claim.LeaseUntil) || !due.After(now) ||
			(!r.UndoOnHealthFailure && !r.UndoOnLiveTrafficFailure && !r.UndoOnLatencyFailure) || r.AutoUndoStatus != "pending" || r.UndoOperationID != "" || prev.ID != r.ID || prev.Status != "failed" {
			return nil, ErrConflict
		}
		if w.latencyConfirmation != nil {
			return w.applyLatencyConfirmation(r, live, now)
		}
		r.AutoUndoStatus, r.AutoUndoCode, r.UpdatedAt = "blocked", w.stopAutoUndo, now
		r.AutoUndoNextCheckAt = nil
		return nil, nil
	}
	if w.claim == nil {
		if prev.Status != "failed" || prev.ID != w.expected || !live || due != nil || r.UndoOperationID != "" {
			return nil, ErrConflict
		}
		v.History = append(v.History, *prev)
		// Keep the public receipt below its 16 KiB limit, including maximum-length paths.
		if len(v.History) > 3 {
			v.History = append(v.History[:1], v.History[len(v.History)-2:]...)
		}
		// Leave room for the next full round even with JSON-escaped paths.
		if (r.PreCutoverHealth != nil || r.LiveTraffic != nil) && len(v.History) == 3 {
			if raw, err := json.Marshal(r); err != nil || len(raw) > 13*1024 {
				v.History = []api.DatabaseSwitchVerificationRun{v.History[0], *prev}
			}
		}
		v.Current = &api.DatabaseSwitchVerificationRun{ID: uuid.NewString(), StartedAt: now, Status: "checking"}
		if g := r.LiveTraffic; g != nil {
			r.LiveTraffic = &api.RollbackLiveTraffic{Status: "pending", MonitorRevision: g.MonitorRevision, RouteGeneration: g.RouteGeneration, VerifyLatency: g.VerifyLatency}
		}
		r.UpdatedAt = now
		return &now, nil
	}
	c, run := w.claim, w.run
	if due == nil || !due.Equal(c.LeaseUntil) || !due.After(now) || c.Operation.TargetDeploymentID != r.TargetDeploymentID ||
		c.Operation.Verification == nil || c.Operation.Verification.Current == nil || c.Operation.Verification.Current.ID != prev.ID ||
		c.Operation.Verification.Current.Rounds != prev.Rounds || !slices.Equal(c.Operation.VerificationPaths, r.VerificationPaths) {
		return nil, ErrConflict
	}
	if w.traffic != nil {
		return w.applyTraffic(r, live, now)
	}
	if prev.Status != "checking" || run.ID != prev.ID || !run.StartedAt.Equal(prev.StartedAt) {
		return nil, ErrConflict
	}
	deadline := RollbackHealthProbeDeadline(*r)
	if !live {
		run.Status, run.Code, run.FinishedAt = "failed", "health_release_changed", &now
	} else if w.gatewaysChanged {
		run = *prev
		run.Probes, run.LastFailure, run.StableSince, run.Successes = nil, nil, nil, 0
		run.Code = "awaiting_gateways"
		if !now.Before(deadline) {
			run.Status, run.Code, run.FinishedAt = "failed", "rollback_gateway_timeout", &now
		}
	} else if !now.Before(deadline) && (run.Status == "checking" || run.Status == "passed") {
		run.Status, run.FinishedAt = "failed", &now
		// The deadline may have elapsed between evaluating a real round
		// and saving it. Keep an attributed failure eligible for recovery.
		if run.Code != "health_http_error" {
			run.Code = "health_timeout"
		}
	}
	v.Current = &run
	r.UpdatedAt = now
	switch run.Status {
	case "checking":
		next := now.Add(api.DatabaseSwitchCheckInterval)
		if next.After(deadline) {
			next = deadline
		}
		return &next, nil
	case "passed":
		if !r.VerifiedRollbackProbes() {
			return nil, ErrInvalidArgument
		}
		if g := r.LiveTraffic; g != nil {
			if g.Deadline == nil {
				until := run.FinishedAt.Add(5 * time.Minute)
				g.Deadline = &until
			}
			g.Status = "checking"
			return &now, nil
		}
	case "failed":
		if run.FinishedAt == nil || run.Code == "" {
			return nil, ErrInvalidArgument
		}
		if g := r.LiveTraffic; g != nil {
			g.Status, g.Reason = "skipped", "probe_verification_failed"
		}
		if r.UndoOnHealthFailure && run.ID == r.ID && len(v.History) == 0 && run.Code != "rollback_gateway_timeout" {
			return scheduleRollbackAutoUndo(r, now), nil
		}
	default:
		return nil, ErrInvalidArgument
	}
	return nil, nil
}

func (s *PgStore) writeRollbackHealth(ctx context.Context, account, app, id string, w rollbackHealthWrite) (api.RollbackOperation, error) {
	var r api.RollbackOperation
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return r, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	q := sqlc.New()
	if _, err = q.LockCheckedRollbackApp(ctx, tx, sqlc.LockCheckedRollbackAppParams{AppID: mustPgUUID(app), AccountID: mustPgUUID(account)}); err != nil {
		return r, mapErr(err)
	}
	var due *time.Time
	if err = tx.QueryRow(ctx, `select receipt,rollback_health_after from deployment_rollback_operations where id=$1 and app_id=$2 for update`, id, app).Scan(&r, &due); err != nil {
		return r, mapErr(err)
	}
	if _, err = q.LockCheckedRollbackScope(ctx, tx, sqlc.LockCheckedRollbackScopeParams{AppID: mustPgUUID(app), Scopes: servingLaneScopes(api.DefaultEnvScope)}); err != nil {
		return r, err
	}
	var live bool
	var now time.Time
	err = tx.QueryRow(ctx, `select count(*)=1 and count(*) filter (where id=$2 and traffic_percent=100
     and rollout_state='complete' and coalesce(greatest(promoted_at,rollout_completed_at)<=$3,true))=1,clock_timestamp()
  from deployments where app_id=$1 and scope='default' and status='live' and traffic_percent>0 and deleted_at is null`, app, r.TargetDeploymentID, r.CompletedAt).Scan(&live, &now)
	if err != nil {
		return r, err
	}
	if r.LiveTraffic != nil && (w.traffic != nil || w.claim == nil || w.latencyConfirmation != nil) {
		observation := w.traffic
		if c := w.latencyConfirmation; c != nil && c.readErr == nil {
			observation = &c.observation
		}
		gen := r.LiveTraffic.RouteGeneration
		if w.traffic != nil && gen == 0 {
			gen = w.traffic.Generation
		}
		err := checkRollbackTrafficRouteTx(ctx, tx, r, gen, observation)
		w.trafficChanged = errors.Is(err, ErrCheckedRollbackChanged)
		w.monitorChanged = errors.Is(err, ErrRollbackMonitorChanged)
		w.gatewaysChanged = errors.Is(err, errRollbackGatewayEvidencePending)
		if w.gatewaysChanged && w.latencyConfirmation != nil {
			w.latencyConfirmation.readErr = err
		}
		if w.claim == nil && (w.trafficChanged || w.monitorChanged) {
			return r, ErrConflict
		}
		if err != nil && !w.trafficChanged && !w.monitorChanged && !w.gatewaysChanged {
			return r, err
		}
	}
	if live && r.Progressive && r.Routing != nil && w.claim != nil && !w.claim.GatewayTimeout &&
		w.traffic == nil && w.latencyConfirmation == nil && w.stopAutoUndo == "" {
		applied, err := lockRollbackFinalGatewayConfirmation(ctx, tx, r, r.Routing.Generation)
		switch {
		case errors.Is(err, ErrCheckedRollbackChanged):
			live = false
		case err != nil:
			return r, err
		case applied == nil || w.claim.GatewayAppliedAt == nil || !applied.Equal(*w.claim.GatewayAppliedAt):
			w.gatewaysChanged = true
		default:
			if v := r.Verification; v != nil && v.Current != nil && v.Current.StableSince != nil && v.Current.StableSince.Before(*applied) {
				w.gatewaysChanged = true
			}
		}
	}
	next, err := w.apply(&r, due, live, now.UTC())
	if err != nil {
		return r, err
	}
	if w.latencyConfirmation != nil && w.latencyConfirmation.confirmed {
		return r, nil // Admission will consume the same lease.
	}
	if w.traffic != nil && r.AutoUndoStatus == "pending" && rollbackLatencyUndoTriggered(r) {
		code, err := rollbackLatencyPredecessorBlockerTx(ctx, tx, r)
		if err != nil {
			return r, err
		}
		if code != "" {
			r.AutoUndoStatus, r.AutoUndoCode, next = "skipped", code, nil
			r.AutoUndoNextCheckAt = nil
		}
	}
	// Merge the receipt so private admission metadata survives a health write.
	raw, err := json.Marshal(r)
	if err != nil {
		return r, err
	}
	_, err = tx.Exec(ctx, `update deployment_rollback_operations set rollback_health_after=$2,updated_at=$3,
  receipt=(receipt - 'auto_undo_next_check_at' - 'rollback_health_probe_lease') || $4::jsonb where id=$1`, id, next, r.UpdatedAt, raw)
	if err != nil {
		return r, err
	}
	if w.run.ID != "" || w.traffic != nil {
		if err := enqueueAppRollbackHealth(ctx, tx, checkedRollbackHealthDelivery(account, r)); err != nil {
			return r, err
		}
	}
	return r, tx.Commit(ctx)
}

func (m *MemStore) writeRollbackHealth(ctx context.Context, account, app, id string, w rollbackHealthWrite) (api.RollbackOperation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var zero api.RollbackOperation
	if err := m.checkOrgAccessLocked(ctx); err != nil {
		return zero, err
	}
	a, r := m.apps[app], cloneRollback(m.checkedRollbacks[id])
	if a.AccountID != account || a.Status == AppDeleted || r.AppID != app {
		return zero, ErrNotFound
	}
	d := m.deployments[r.TargetDeploymentID]
	live := d.AppID == app && d.Status == DeployLive && d.TrafficPercent == 100 && d.DeletedAt == nil && d.RolloutState == "complete" && r.CompletedAt != nil &&
		(d.PromotedAt == nil || !d.PromotedAt.After(*r.CompletedAt)) && (d.RolloutCompletedAt == nil || !d.RolloutCompletedAt.After(*r.CompletedAt))
	for _, other := range m.deployments {
		if other.AppID == app && other.ID != d.ID && other.Status == DeployLive && other.DeletedAt == nil && other.TrafficPercent > 0 && normalizedDeploymentScope(other.Scope) == api.DefaultEnvScope {
			live = false
		}
	}
	var due *time.Time
	if t, ok := m.rollbackHealthDue[id]; ok {
		due = &t
	}
	if r.LiveTraffic != nil && (w.traffic != nil || w.claim == nil || w.latencyConfirmation != nil) {
		observation := w.traffic
		if c := w.latencyConfirmation; c != nil && c.readErr == nil {
			observation = &c.observation
		}
		w.monitorChanged = checkRollbackMonitor(&r, m.routeMonitorConfigs[app], observation) != nil
		if w.claim == nil && w.monitorChanged {
			return zero, ErrConflict
		}
	}
	next, err := w.apply(&r, due, live, time.Now().UTC())
	if err != nil {
		return zero, err
	}
	if w.latencyConfirmation != nil && w.latencyConfirmation.confirmed {
		return r, nil
	}
	if w.traffic != nil && r.AutoUndoStatus == "pending" && rollbackLatencyUndoTriggered(r) {
		var comparison *api.RollbackStageComparison
		if len(r.Stages) == 2 {
			comparison = r.Stages[1].Comparison
		}
		if code := rollbackLatencyPredecessorBlocker(r, comparison); code != "" {
			r.AutoUndoStatus, r.AutoUndoCode, next = "skipped", code, nil
			r.AutoUndoNextCheckAt = nil
		}
	}
	m.checkedRollbacks[id] = cloneRollback(r)
	if w.run.ID != "" || w.traffic != nil {
		m.enqueueAppRollbackHealthLocked(checkedRollbackHealthDelivery(account, r))
	}
	delete(m.rollbackHealthProbeLeases, id)
	if next == nil {
		delete(m.rollbackHealthDue, id)
	} else {
		m.rollbackHealthDue[id] = *next
	}
	return r, nil
}

func (s *PgStore) FinishRollbackHealth(ctx context.Context, c RollbackHealthClaim, run api.DatabaseSwitchVerificationRun) (api.RollbackOperation, error) {
	return s.writeRollbackHealth(ctx, c.AccountID, c.Operation.AppID, c.Operation.ID, rollbackHealthWrite{claim: &c, run: run})
}
func (m *MemStore) FinishRollbackHealth(ctx context.Context, c RollbackHealthClaim, run api.DatabaseSwitchVerificationRun) (api.RollbackOperation, error) {
	return m.writeRollbackHealth(ctx, c.AccountID, c.Operation.AppID, c.Operation.ID, rollbackHealthWrite{claim: &c, run: run})
}
func (s *PgStore) RecheckRollbackHealth(ctx context.Context, account, app, id, expected string) (api.RollbackOperation, error) {
	return s.writeRollbackHealth(ctx, account, app, id, rollbackHealthWrite{expected: expected})
}
func (m *MemStore) RecheckRollbackHealth(ctx context.Context, account, app, id, expected string) (api.RollbackOperation, error) {
	return m.writeRollbackHealth(ctx, account, app, id, rollbackHealthWrite{expected: expected})
}
