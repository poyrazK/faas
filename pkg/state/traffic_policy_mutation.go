// adr: 570
package state

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

// retryTrafficSerialization re-runs an attempt that a concurrent writer
// aborted with a serialization failure, e.g. an org plan change committed while
// app admission waited for its row lock. The failed attempt's deferred rollback
// has released every lock; the next one starts with a fresh snapshot.
func retryTrafficSerialization[T any](ctx context.Context, attempt func() (T, error)) (T, error) {
	for {
		result, err := attempt()
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != pgerrcode.SerializationFailure {
			return result, err
		}
		timer := time.NewTimer(api.TrafficPolicyMutationLockRetry)
		select {
		case <-ctx.Done():
			timer.Stop()
			var zero T
			return zero, ctx.Err()
		case <-timer.C:
		}
	}
}

// trafficPolicyWrite is what a policy write locks and reads.
type trafficPolicyWrite struct {
	// ruleOnly writes fire no fleet capacity trigger, so they skip the
	// capacity guard and prove it at commit (ADR-20261029150627).
	ruleOnly bool
	// globalRoutes writes check the fleet's route view; a scope limits it to
	// where their patterns can match.
	globalRoutes bool
	scope        *trafficBindingScope
}

// errTrafficRuleCapacityTrigger refuses a rule-only write that fired a
// capacity trigger: it ran without the guard that trigger needs.
var errTrafficRuleCapacityTrigger = errors.New("state: a traffic rule write fired a fleet capacity trigger")

// Session locks precede the repeatable-read snapshot, then the account row
// lock precedes app/FK/policy rows. Shared presets can affect several apps.
func (s *PgStore) beginTrafficPolicyMutation(ctx context.Context, account pgtype.UUID) (pgx.Tx, error) {
	return s.beginTrafficPolicyWrite(ctx, account, trafficPolicyWrite{})
}

// beginRuleOnlyTrafficPolicyMutation is beginTrafficPolicyMutation for a
// write that changes only edge rules, presets, route policy receipts or
// environment edge policies.
func (s *PgStore) beginRuleOnlyTrafficPolicyMutation(ctx context.Context, account pgtype.UUID) (pgx.Tx, error) {
	return s.beginTrafficPolicyWrite(ctx, account, trafficPolicyWrite{ruleOnly: true})
}

// patterns are the match hosts a route rule write leaves or takes.
func (s *PgStore) beginRuleTrafficPolicyMutation(ctx context.Context, account pgtype.UUID, kind EdgeRuleKind, patterns ...string) (pgx.Tx, error) {
	if kind != EdgeRuleKindRoute {
		return s.beginRuleOnlyTrafficPolicyMutation(ctx, account)
	}
	return s.beginRouteTrafficPolicyMutation(ctx, account, patterns)
}

// A route write changes only the hostnames its patterns can match. With the
// scoped guard it locks and reads their scope instead of every route in the
// fleet (ADR-20261027163626 decision 4).
func (s *PgStore) beginRouteTrafficPolicyMutation(ctx context.Context, account pgtype.UUID, patterns []string) (pgx.Tx, error) {
	write := trafficPolicyWrite{ruleOnly: true, globalRoutes: true}
	if s.trafficScopedBinding {
		scope, err := readTrafficRouteWriteScope(ctx, s.pool, patterns)
		if err != nil {
			return nil, err
		}
		write.scope = scope
	}
	return s.beginTrafficPolicyWrite(ctx, account, write)
}

// readTrafficRouteWriteScope is where route patterns can match: an exact
// pattern its host, any other pattern the subtree of its match_host_scope.
// No pattern, or an '@app' one, returns nil: the whole fleet, as before.
func readTrafficRouteWriteScope(ctx context.Context, reader sqlc.DBTX, patterns []string) (*trafficBindingScope, error) {
	if len(patterns) == 0 {
		return nil, nil
	}
	rows, err := sqlc.New().ReadTrafficRouteWriteScopes(ctx, reader, patterns)
	if err != nil {
		return nil, fmt.Errorf("state: read route write scope: %w", mapErr(err))
	}
	var scope trafficBindingScope
	for _, row := range rows {
		switch {
		case row.AppOnly:
			return nil, nil
		case row.Exact && row.Scope != "":
			scope.Hosts = append(scope.Hosts, row.Scope)
		default:
			scope.Subtrees = append(scope.Subtrees, row.Scope)
		}
	}
	scope.normalize()
	return &scope, nil
}

// With global routes, a nil scope locks and reads every route in the fleet;
// a scope takes its name locks, the root shared, and reads its candidates.
func (s *PgStore) beginTrafficPolicyWrite(ctx context.Context, account pgtype.UUID, write trafficPolicyWrite) (pgx.Tx, error) {
	writer, start := trafficPolicyMutationWriter(write.globalRoutes), time.Now()
	locks, routes := trafficPolicyMutationLocks(account, write.globalRoutes, write.scope)
	for {
		attempt := time.Now()
		conn, release, busy, err := s.tryAcquireTrafficPolicySessionLocks(ctx, locks)
		if err != nil {
			return nil, err
		}
		if !busy {
			tx, beginErr := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
			if beginErr != nil {
				release(ctx)
				return nil, fmt.Errorf("state: begin traffic policy mutation: %w", beginErr)
			}
			// The fleet trigger serializes cross-account resource writes. Acquire
			// its table guard before the first data query: waiting inside a
			// repeatable-read snapshot could miss the previous holder's reservation.
			// NOWAIT keeps the account/session lock order free of fleet deadlocks;
			// retry below releases everything and starts with a fresh snapshot.
			// A rule-only write fires no capacity trigger and skips the guard.
			if !write.ruleOnly {
				err = sqlc.New().LockTrafficCapacitySnapshot(ctx, tx)
			}
			if err == nil {
				_, err = sqlc.New().LockTrafficPolicyAccount(ctx, tx, account)
			}
			if err == nil {
				err = guardOrgAccessTx(ctx, tx)
			}
			if err == nil {
				observeTrafficPolicyPhase(writer, TrafficPolicyPhaseLockWait, attempt.Sub(start))
				guarded := &trafficPolicyMutationTx{Tx: tx, account: account, ruleOnly: write.ruleOnly, globalRoutes: write.globalRoutes, routes: routes, release: release, appsSuffix: s.trafficAppsSuffix}
				if err := guarded.readBefore(ctx); err != nil {
					_ = guarded.Rollback(context.WithoutCancel(ctx))
					return nil, err
				}
				return guarded, nil
			}
			_ = tx.Rollback(context.WithoutCancel(ctx))
			release(ctx)
			var pgErr *pgconn.PgError
			if !errors.As(err, &pgErr) || pgErr.Code != pgerrcode.LockNotAvailable && pgErr.Code != pgerrcode.SerializationFailure {
				return nil, fmt.Errorf("state: lock traffic policy account: %w", mapErr(err))
			}
		}
		// The holder may need ordinary pool reads; wait without a connection.
		timer := time.NewTimer(api.TrafficPolicyMutationLockRetry)
		select {
		case <-ctx.Done():
			timer.Stop()
			observeTrafficPolicyPhase(writer, TrafficPolicyPhaseLockWait, time.Since(start))
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}

// trafficPolicyMutationLocks are a policy write's session locks, root first,
// and the routes its global view reads (nil: every route).
func trafficPolicyMutationLocks(account pgtype.UUID, globalRoutes bool, scope *trafficBindingScope) ([]trafficSessionLock, *trafficRouteScope) {
	locks := []trafficSessionLock{{Key: "gregale.traffic.account.v1:" + account.String()}}
	switch {
	case globalRoutes && scope == nil:
		return append([]trafficSessionLock{{Key: globalTrafficRoutesLock}}, locks...), nil
	case globalRoutes:
		return append(trafficNameLocks(scope.Hosts, scope.Subtrees), locks...), newTrafficRouteScope(scope.Hosts, scope.Subtrees)
	}
	return locks, nil
}

// Keep the verdict and the saved intent inside the same account lock. Every
// caller already rolls back on a failed Commit, including its change ledger.
type trafficPolicyMutationTx struct {
	pgx.Tx
	account      pgtype.UUID
	before       trafficHostAnalysis
	ruleOnly     bool
	globalRoutes bool
	// routes limits the global view to a scoped route write's candidates;
	// nil reads every route.
	routes       *trafficRouteScope
	globalBefore trafficHostAnalysis
	appsSuffix   string
	release      func(context.Context)
}

func (tx *trafficPolicyMutationTx) readBefore(ctx context.Context) error {
	defer func(start time.Time) {
		observeTrafficPolicyPhase(trafficPolicyMutationWriter(tx.globalRoutes), TrafficPolicyPhaseBefore, time.Since(start))
	}(time.Now())
	if err := boundedTrafficPolicyAnalysis(ctx, func(bounded context.Context) error {
		var err error
		tx.before, err = readTrafficHostAnalysis(bounded, tx.Tx, tx.account, tx.appsSuffix)
		return err
	}); err != nil {
		return err
	}
	if tx.globalRoutes {
		return globalTrafficPolicyError(boundedTrafficPolicyAnalysis(ctx, func(bounded context.Context) error {
			var err error
			tx.globalBefore, err = readTrafficHostAnalysisScoped(bounded, tx.Tx, pgtype.UUID{}, tx.appsSuffix, tx.routes)
			return err
		}))
	}
	return nil
}

func (tx *trafficPolicyMutationTx) Commit(ctx context.Context) error {
	if err := tx.validate(ctx); err != nil {
		return err
	}
	defer tx.release(ctx)
	return tx.Tx.Commit(ctx)
}

func (tx *trafficPolicyMutationTx) validate(ctx context.Context) error {
	defer func(start time.Time) {
		observeTrafficPolicyPhase(trafficPolicyMutationWriter(tx.globalRoutes), TrafficPolicyPhaseValidate, time.Since(start))
	}(time.Now())
	if tx.ruleOnly {
		// Any capacity trigger this write fired would hold a capacity lock.
		held, err := sqlc.New().ReadTrafficCapacityLockHeld(ctx, tx.Tx)
		if err != nil {
			return fmt.Errorf("state: check traffic capacity lock: %w", err)
		}
		if held {
			return errTrafficRuleCapacityTrigger
		}
	}
	if err := boundedTrafficPolicyAnalysis(ctx, func(bounded context.Context) error {
		after, err := readTrafficHostAnalysis(bounded, tx.Tx, tx.account, tx.appsSuffix)
		if err != nil {
			return err
		}
		return checkTrafficHostAnalysis(bounded, tx.before, after)
	}); err != nil {
		return err
	}
	if tx.globalRoutes {
		if err := globalTrafficPolicyError(boundedTrafficPolicyAnalysis(ctx, func(bounded context.Context) error {
			after, err := readTrafficHostAnalysisScoped(bounded, tx.Tx, pgtype.UUID{}, tx.appsSuffix, tx.routes)
			if err != nil {
				return err
			}
			return checkTrafficHostAnalysis(bounded, tx.globalBefore, after)
		})); err != nil {
			return err
		}
	}
	return nil
}

func (tx *trafficPolicyMutationTx) Rollback(ctx context.Context) error {
	defer tx.release(ctx)
	return tx.Tx.Rollback(ctx)
}

// trafficAnalysisTimeoutAttempts bounds retries of a whole traffic mutation
// whose policy analysis ran out of time. The analysis normally takes 10-16 ms;
// it exceeds its 2 s budget only while the database stalls, and an app delete
// then failed outright (prod 2026-11-09 12:25 and 13:04).
const trafficAnalysisTimeoutAttempts = 3

// retryTrafficAnalysisTimeout reruns op, a complete transaction, when its
// traffic policy analysis exceeded a time budget. Any other error, including
// a policy the analysis rejected, returns at once.
func retryTrafficAnalysisTimeout(ctx context.Context, op func() error) error {
	return retryTrafficMutation(ctx, false, op)
}

// A deployment may race a previous release updating the app row. PostgreSQL
// aborts the entire transaction on 40001, including any outbox insert.
// Share the analysis retry budget so alternating errors cannot multiply it.
func retryDeploymentCreation(ctx context.Context, op func() error) error {
	return retryTrafficMutation(ctx, true, op)
}

func retryTrafficMutation(ctx context.Context, retrySerialization bool, op func() error) error {
	for attempt := 1; ; attempt++ {
		err := op()
		if err == nil || attempt == trafficAnalysisTimeoutAttempts {
			return err
		}
		var delay time.Duration
		var analysis *TrafficPolicyAnalysisError
		var pgErr *pgconn.PgError
		switch {
		case errors.As(err, &analysis) && (analysis.Scope == "time" || analysis.Scope == "database_time"):
			delay = time.Duration(attempt) * 500 * time.Millisecond
		case retrySerialization && errors.As(err, &pgErr) && pgErr.Code == pgerrcode.SerializationFailure:
			delay = api.TrafficPolicyMutationLockRetry
		default:
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(delay):
			if ctx.Err() != nil {
				return err
			}
		}
	}
}

func boundedTrafficPolicyAnalysis(ctx context.Context, analyze func(context.Context) error) error {
	start := time.Now()
	bounded, cancel := context.WithTimeout(ctx, api.TrafficPolicyAnalysisTimeout)
	defer cancel()
	err := analyze(bounded)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(bounded.Err(), context.DeadlineExceeded) {
		limit := api.TrafficPolicyAnalysisTimeout.Milliseconds()
		return analysisLimit("time", "milliseconds", limit, max(limit+1, time.Since(start).Milliseconds()))
	}
	return err
}

// retarget is the rule's new match host, when the write changes it.
func (s *PgStore) beginEdgeRuleTrafficMutation(ctx context.Context, id string, retarget *string) (pgx.Tx, error) {
	for {
		owner, err := sqlc.New().ReadEdgeRuleTrafficAccount(ctx, s.pool, uuidToPgtype(id))
		if err != nil {
			return nil, fmt.Errorf("state: read traffic policy owner: %w", mapErr(err))
		}
		patterns := []string{owner.MatchHost}
		if retarget != nil {
			patterns = append(patterns, *retarget)
		}
		tx, err := s.beginRuleTrafficPolicyMutation(ctx, owner.AccountID, EdgeRuleKind(owner.Kind), patterns...)
		if err != nil {
			return nil, err
		}
		// The account lock fences the rule's other writers, so this read is
		// final; a pattern changed before it took the lock is relocked.
		locked, err := sqlc.New().ReadEdgeRuleTrafficAccount(ctx, tx, uuidToPgtype(id))
		if err == nil && locked == owner {
			return tx, nil
		}
		_ = tx.Rollback(context.WithoutCancel(ctx))
		if err != nil {
			return nil, fmt.Errorf("state: read traffic policy owner: %w", mapErr(err))
		}
	}
}

func (s *PgStore) beginAppTrafficMutation(ctx context.Context, id string) (pgx.Tx, error) {
	account, err := sqlc.New().ReadAppTrafficAccount(ctx, s.pool, uuidToPgtype(id))
	if err != nil {
		return nil, fmt.Errorf("state: read app traffic owner: %w", mapErr(err))
	}
	return s.beginAccountAppTrafficMutation(ctx, account.String(), id)
}

func (s *PgStore) beginAppConfigMutation(ctx context.Context, id string, p UpdateAppParams) (pgx.Tx, error) {
	if appConfigChangesTrafficScope(p) {
		return s.beginAppTrafficMutation(ctx, id)
	}
	account, err := sqlc.New().ReadAppTrafficAccount(ctx, s.pool, uuidToPgtype(id))
	if err != nil {
		return nil, fmt.Errorf("state: read app config owner: %w", mapErr(err))
	}
	for attempt := 1; ; attempt++ {
		tx, err := s.lockAppConfigMutation(ctx, id, account)
		if !transientLockConflict(err) || attempt == appConfigLockAttempts {
			return tx, err
		}
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(time.Duration(attempt) * 50 * time.Millisecond):
		}
	}
}

// appConfigLockAttempts bounds how often the opening locks of an app config
// mutation are retried after Postgres aborts them as a deadlock victim. The
// account lock comes first, but a concurrent insert that references the
// account's namespace (a cron, for one) holds a key-share lock on it and then
// locks the account in a trigger. Two journeys of one account lost an app
// update to that cycle as a 503 (Hunt 31 H31-10). No work has happened yet,
// so starting the transaction again is safe.
const appConfigLockAttempts = 3

func (s *PgStore) lockAppConfigMutation(ctx context.Context, id string, account pgtype.UUID) (pgx.Tx, error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, fmt.Errorf("state: begin app config mutation: %w", err)
	}
	if _, err := sqlc.New().LockAppConfigAccount(ctx, tx, account); err != nil {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		return nil, fmt.Errorf("state: lock app config account: %w", lockErr(err))
	}
	owner, err := sqlc.New().LockTrafficAppAccount(ctx, tx, uuidToPgtype(id))
	if err != nil || owner != account {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		if err != nil {
			return nil, fmt.Errorf("state: lock app config owner: %w", lockErr(err))
		}
		return nil, ErrConflict
	}
	return tx, nil
}

// lockErr keeps a deadlock or serialization failure as the Postgres error, so
// the caller can retry it, and maps every other error as before.
func lockErr(err error) error {
	if transientLockConflict(err) {
		return err
	}
	return mapErr(err)
}

func appConfigChangesTrafficScope(p UpdateAppParams) bool {
	return p.SetVisibility || p.Status != nil
}

func (s *PgStore) compareAndSetAppTrafficStatus(ctx context.Context, id string, from, to AppStatus) (bool, error) {
	tx, err := s.beginAppTrafficMutation(ctx, id)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	changed, err := sqlc.New().CompareAndSetTrafficAppStatus(ctx, tx, sqlc.CompareAndSetTrafficAppStatusParams{
		AppID: uuidToPgtype(id), Prior: string(from), Next: string(to)})
	if err != nil || changed == 0 {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, err
	}
	return true, nil
}

func readBoundedEdgeRuleTrafficProjection(ctx context.Context, tx pgx.Tx, mutation pgx.Row) (EdgeRule, error) {
	var id string
	if err := mutation.Scan(&id); err != nil {
		return EdgeRule{}, mapErr(err)
	}
	row, err := sqlc.New().ReadBoundedTrafficEdgeRule(ctx, tx, sqlc.ReadBoundedTrafficEdgeRuleParams{
		RuleID: uuidToPgtype(id), MaxBytes: api.TrafficPolicyMaxHostBytes})
	if err != nil {
		return EdgeRule{}, fmt.Errorf("state: read edge rule traffic projection: %w", mapErr(err))
	}
	if err := checkTrafficProjectionLimit("edge_rule", row.Observed, api.TrafficPolicyMaxHostBytes); err != nil {
		return EdgeRule{}, err
	}
	var rule EdgeRule
	if err := json.Unmarshal(row.Data, &rule); err != nil {
		return EdgeRule{}, fmt.Errorf("state: decode edge rule traffic projection: %w", err)
	}
	// Preserve the existing store's nullable FK-to-action mirror.
	if rule.CorsPresetID != nil && rule.Action.CORS != nil {
		rule.Action.CORS.CorsPresetID = rule.CorsPresetID
	}
	return rule, nil
}

func validateMemEdgeRuleTrafficProjection(rule EdgeRule) error {
	observed, err := memEdgeRuleTrafficProjectionSize(rule)
	if err != nil {
		return err
	}
	// Reserve differing JSONB/Go timestamp punctuation and zone spellings.
	return checkTrafficProjectionLimit("edge_rule", observed+16, api.TrafficPolicyMaxHostBytes)
}

func memEdgeRuleTrafficProjectionSize(rule EdgeRule) (int64, error) {
	rule, schemaAllowance := compactMemTrafficRuleSchema(rule)
	// ReadPublicHostEdgeRules emits JSON null for absent manifest keys, but
	// empty arrays/objects for the non-null match fields.
	var manifest any
	if rule.ManifestKey != "" {
		manifest = rule.ManifestKey
	}
	headers := rule.MatchHeaders
	if headers == nil {
		headers = map[string]string{}
	}
	mode := rule.ValidateMode
	if mode == "" {
		mode = "block"
	}
	projection := []any{map[string]any{
		"ID": rule.ID, "AccountID": rule.AccountID, "AppID": rule.AppID,
		"MatchHost": rule.MatchHost, "MatchPath": rule.MatchPath, "MatchMethods": nilToEmpty(rule.MatchMethods),
		"MatchHeaders": headers, "Priority": rule.Priority, "Enabled": rule.Enabled,
		"Kind": rule.Kind, "Action": rule.Action, "CorsPresetID": rule.CorsPresetID,
		"ValidateMode": mode, "CreatedAt": rule.CreatedAt, "UpdatedAt": rule.UpdatedAt, "ManifestKey": manifest,
	}}
	size, err := memTrafficProjectionSize("edge_rule", projection)
	return size + schemaAllowance, err
}
