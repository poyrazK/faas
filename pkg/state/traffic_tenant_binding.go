// adr: 570
package state

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/state/sqlc"
)

type trafficTenantBindingTx struct {
	pgx.Tx
	before       trafficBindingClaims
	beforeViews  map[string]trafficHostAnalysis
	globalBefore trafficHostAnalysis
	accounts     []string
	hosts        []string
	account      string
	appsSuffix   string
	writer       string
	scope        trafficBindingScope
	// scoped binding writes lock and analyse only scope; routes is nil for
	// the fleet-wide guard (ADR-20261027163626). They read only the claims
	// lookup reaches, and only its reservations unless an empty-scope route
	// needs them all (reservations nil; ADR-20261029190349).
	scoped       bool
	routes       *trafficRouteScope
	appID        string
	lookup       trafficScopeLookup
	reservations *trafficScopeLookup
	release      func(context.Context)
}

func trafficBindingAffectedHosts(claims trafficBindingClaims, account string, requested []string, appID string) []string {
	hosts := append([]string(nil), requested...)
	for _, claim := range claims.Tenants {
		if claim.Account == account || claim.AppAccount == account {
			hosts = append(hosts, claim.Host)
		}
	}
	for _, claim := range claims.Domains {
		if claim.Account == account || claim.RedirectAccount == account || appID != "" && claim.RedirectApp == appID {
			hosts = append(hosts, claim.Domain)
		}
	}
	for _, named := range [][]trafficNamedHostClaim{claims.Aliases, claims.Primaries} {
		for _, claim := range named {
			if claim.Account == account {
				hosts = append(hosts, claim.Host)
			}
		}
	}
	for i := range hosts {
		hosts[i] = strings.ToLower(hosts[i])
	}
	sort.Strings(hosts)
	return slices.Compact(hosts)
}

func trafficTenantOverlappingOwners(ctx context.Context, claims trafficBindingClaims, hosts []string, account string) (map[string]bool, error) {
	owners := map[string]bool{account: true}
	exact, wildcard := make(map[string][]string), make(map[string][]string)
	for _, claim := range claims.Domains {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if suffix, found := WildcardDomainSuffix(claim.Domain); found {
			wildcard[strings.ToLower(suffix)] = append(wildcard[strings.ToLower(suffix)], claim.Account)
		} else {
			exact[strings.ToLower(claim.Domain)] = append(exact[strings.ToLower(claim.Domain)], claim.Account)
		}
	}
	for _, claim := range claims.Tenants {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		exact[strings.ToLower(claim.Host)] = append(exact[strings.ToLower(claim.Host)], claim.Account)
	}
	for _, named := range [][]trafficNamedHostClaim{claims.Aliases, claims.Primaries} {
		for _, claim := range named {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			exact[strings.ToLower(claim.Host)] = append(exact[strings.ToLower(claim.Host)], claim.Account)
		}
	}
	for _, host := range hosts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, wild := WildcardDomainSuffix(host); wild {
			for _, claim := range claims.Domains {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if trafficDomainClaimsOverlap(host, claim.Domain) {
					owners[claim.Account] = true
				}
			}
			for _, claim := range claims.Tenants {
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				if trafficDomainClaimsOverlap(host, claim.Host) {
					owners[claim.Account] = true
				}
			}
			continue
		}
		for _, owner := range exact[host] {
			owners[owner] = true
		}
		for tail := host; strings.ContainsRune(tail, '.'); {
			tail = tail[strings.IndexByte(tail, '.')+1:]
			for _, owner := range wildcard[tail] {
				owners[owner] = true
			}
		}
	}
	return owners, nil
}

// A nil route scope joins every account with an enabled route.
func trafficTenantBindingOwners(ctx context.Context, reader sqlc.DBTX, claims trafficBindingClaims, hosts []string, account string, scope *trafficRouteScope) ([]string, error) {
	owners, err := trafficTenantOverlappingOwners(ctx, claims, hosts, account)
	if err != nil {
		return nil, err
	}
	routes, err := readTrafficRouteOwners(ctx, reader, scope)
	if err != nil {
		return nil, fmt.Errorf("state: read tenant global route owners: %w", mapErr(err))
	}
	for _, owner := range routes {
		owners[owner.String()] = true
	}
	delete(owners, "")
	if len(owners) > api.TrafficPolicyMaxAnalysisInputs {
		return nil, analysisLimit("inputs", "owners", api.TrafficPolicyMaxAnalysisInputs, int64(len(owners)))
	}
	accounts := make([]string, 0, len(owners))
	for owner := range owners {
		accounts = append(accounts, owner)
	}
	sort.Strings(accounts)
	return accounts, nil
}

func (s *PgStore) beginTrafficTenantBinding(ctx context.Context, account string, hosts []string) (*trafficTenantBindingTx, error) {
	return s.beginTrafficBinding(ctx, TrafficPolicyWriterTenantBinding, account, hosts, "")
}

func (s *PgStore) beginTrafficBinding(ctx context.Context, writer, account string, hosts []string, appID string, budgets ...string) (*trafficTenantBindingTx, error) {
	start := time.Now()
	for {
		attempt := time.Now()
		tx, retry, err := s.tryBeginTrafficBinding(ctx, writer, account, hosts, appID, budgets...)
		if err != nil || !retry {
			observeTrafficPolicyPhase(writer, TrafficPolicyPhaseLockWait, attempt.Sub(start))
			return tx, err
		}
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

func (s *PgStore) tryBeginTrafficBinding(ctx context.Context, writer, account string, requested []string, appID string, budgets ...string) (*trafficTenantBindingTx, bool, error) {
	var hosts, accounts []string
	var scope trafficBindingScope
	var routes *trafficRouteScope
	// Take the connection before the analysis bound starts, and keep it for
	// the session locks and the transaction below. apid's pool can be empty
	// for a second or two under concurrent writes, and that wait is not
	// analysis: it refused a deploy as traffic_policy_too_complex at 2001 ms
	// while the policy itself was small (Hunt 31 H31-11). A second wait for the
	// lock connection, inside the bound, refused deploys the same way during a
	// node activation (rc.322 canary), so an attempt takes one connection.
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, false, fmt.Errorf("state: acquire traffic binding connection: %w", err)
	}
	discover := time.Now()
	err = boundedTrafficPolicyAnalysis(ctx, func(bounded context.Context) error {
		var claims trafficBindingClaims
		var err error
		if s.trafficScopedBinding {
			if claims, scope, _, err = readTrafficBindingScopeClaims(bounded, conn, account, requested, appID, s.trafficAppsSuffix); err != nil {
				return err
			}
			routes = newTrafficRouteScope(scope.Hosts, scope.Subtrees)
		} else if claims, err = readTrafficBindingClaims(bounded, conn, s.trafficAppsSuffix); err != nil {
			return err
		}
		hosts = trafficBindingAffectedHosts(claims, account, requested, appID)
		accounts, err = trafficTenantBindingOwners(bounded, conn, claims, hosts, account, routes)
		return err
	})
	observeTrafficPolicyPhase(writer, TrafficPolicyPhaseDiscover, time.Since(discover))
	if err != nil {
		conn.Release()
		return nil, false, err
	}
	// The fleet-wide guard holds the root exclusively; a scoped write holds
	// it shared with the name locks of its declared scope.
	locks := []trafficSessionLock{{Key: globalTrafficRoutesLock}}
	if s.trafficScopedBinding {
		locks = trafficNameLocks(scope.Hosts, scope.Subtrees)
	}
	for _, owner := range accounts {
		locks = append(locks, trafficSessionLock{Key: "gregale.traffic.account.v1:" + owner})
	}
	for _, subject := range budgets {
		locks = append(locks, trafficSessionLock{Key: "gregale.traffic.domain-claims.v1:" + subject})
	}
	// The lock statements are try-locks, not analysis, so the bound does not
	// time them. They take the connection over and give it back when busy.
	release, busy, err := tryLockTrafficPolicySession(ctx, conn, locks)
	if err != nil || busy {
		return nil, busy, err
	}
	base, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead})
	if err != nil {
		release(ctx)
		return nil, false, fmt.Errorf("state: begin tenant binding change: %w", err)
	}
	tx := &trafficTenantBindingTx{Tx: base, beforeViews: make(map[string]trafficHostAnalysis), accounts: accounts, hosts: hosts, account: account,
		appsSuffix: s.trafficAppsSuffix, writer: writer, scoped: s.trafficScopedBinding, routes: routes, appID: appID, release: release}
	retry := false
	// The row locks and the access fence wait on other transactions, not on
	// analysis, so the bound times only the reads that follow. The capacity
	// and account locks are NOWAIT (a busy one retries the attempt). The
	// fence's FOR SHARE waits for a membership or credential change in flight.
	err = lockTrafficBindingRows(ctx, base, accounts)
	if err == nil {
		before := time.Now()
		err = boundedTrafficPolicyAnalysis(ctx, func(bounded context.Context) error {
			var err error
			if tx.scoped {
				tx.before, tx.scope, tx.lookup, err = readTrafficBindingScopeClaims(bounded, base, account, requested, appID, tx.appsSuffix)
			} else if tx.before, err = readTrafficBindingClaims(bounded, base, s.trafficAppsSuffix); err == nil {
				tx.scope, err = declareTrafficBindingScope(bounded, base, tx.before, account, requested, appID, tx.appsSuffix)
			}
			if err != nil {
				return err
			}
			freshHosts := trafficBindingAffectedHosts(tx.before, account, requested, appID)
			freshAccounts, err := trafficTenantBindingOwners(bounded, base, tx.before, freshHosts, account, routes)
			if err != nil {
				return err
			}
			// A scoped write must still declare exactly what it locked.
			retry = !slices.Equal(hosts, freshHosts) || !slices.Equal(accounts, freshAccounts) ||
				tx.scoped && !tx.scope.equal(scope)
			if retry {
				return nil
			}
			if tx.scoped {
				// An empty-scope route can match any unclaimed hostname, so its
				// candidates need every reservation (ADR-20261029190349).
				everywhere, err := sqlc.New().ReadTrafficEmptyScopeRoute(bounded, base)
				if err != nil {
					return err
				}
				if !everywhere {
					tx.reservations = &tx.lookup
				}
			}
			tx.globalBefore, err = readTrafficHostAnalysisFor(bounded, base, pgtype.UUID{}, tx.appsSuffix, tx.routes, tx.reservations)
			if err != nil {
				return err
			}
			for _, owner := range accounts {
				view, err := readTrafficHostAnalysis(bounded, base, uuidToPgtype(owner), tx.appsSuffix)
				if err != nil {
					return err
				}
				tx.beforeViews[owner] = view
			}
			return nil
		})
		if !retry {
			observeTrafficPolicyPhase(writer, TrafficPolicyPhaseBefore, time.Since(before))
		}
	}
	if err != nil || retry {
		_ = tx.Rollback(context.WithoutCancel(ctx))
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && (pgErr.Code == pgerrcode.LockNotAvailable || pgErr.Code == pgerrcode.SerializationFailure) {
			return nil, true, nil
		}
		return nil, retry, mapErr(err)
	}
	return tx, false, nil
}

// lockTrafficBindingRows takes the row locks a binding write holds from its
// first statement: the capacity writer lock, each owner's account lock and the
// request's access fence, in that order.
func lockTrafficBindingRows(ctx context.Context, tx pgx.Tx, accounts []string) error {
	if err := sqlc.New().LockTrafficCapacityWriter(ctx, tx); err != nil {
		return err
	}
	for _, owner := range accounts {
		if _, err := sqlc.New().LockTrafficPolicyAccount(ctx, tx, uuidToPgtype(owner)); err != nil {
			return err
		}
	}
	return guardOrgAccessTx(ctx, tx)
}

func (tx *trafficTenantBindingTx) validate(ctx context.Context, claims trafficBindingClaims, globalAfter trafficHostAnalysis, views map[string]trafficHostAnalysis) error {
	if err := globalTrafficPolicyError(checkTrafficHostAnalysis(ctx, tx.globalBefore, globalAfter)); err != nil {
		return err
	}
	for _, owner := range tx.accounts {
		if err := checkTrafficTenantBindingOwner(ctx, trafficPrimaryOwnerView(tx.beforeViews[owner], tx.before.Aliases), trafficPrimaryOwnerView(views[owner], claims.Aliases), tx.before.Domains, claims.Domains, tx.before.Tenants, claims.Tenants, owner, tx.globalBefore, globalAfter); err != nil {
			return err
		}
	}
	return nil
}

func (tx *trafficTenantBindingTx) Validate(ctx context.Context) error {
	defer func(start time.Time) {
		observeTrafficPolicyPhase(tx.writer, TrafficPolicyPhaseValidate, time.Since(start))
	}(time.Now())
	return boundedTrafficPolicyAnalysis(ctx, func(bounded context.Context) error {
		var claims trafficBindingClaims
		var globalAfter trafficHostAnalysis
		var err error
		if tx.scoped {
			if claims, globalAfter, err = tx.readScopedAfter(bounded); err != nil {
				return err
			}
		} else {
			if claims, err = readTrafficBindingClaims(bounded, tx.Tx, tx.appsSuffix); err != nil {
				return err
			}
			if globalAfter, err = readTrafficHostAnalysisScoped(bounded, tx.Tx, pgtype.UUID{}, tx.appsSuffix, tx.routes); err != nil {
				return err
			}
			changes := trafficBindingChanges(tx.before, claims, tx.globalBefore.Reservations, globalAfter.Reservations)
			auditTrafficBindingScope(tx.writer, tx.scope, changes)
			auditTrafficBindingCapture(bounded, tx.Tx, tx.writer, tx.appsSuffix, changes)
		}
		views := make(map[string]trafficHostAnalysis, len(tx.accounts))
		for _, owner := range tx.accounts {
			view, err := readTrafficHostAnalysis(bounded, tx.Tx, uuidToPgtype(owner), tx.appsSuffix)
			if err != nil {
				return err
			}
			views[owner] = view
		}
		return tx.validate(bounded, claims, globalAfter, views)
	})
}

// readScopedAfter refuses a change outside the declared scope, which the
// capture triggers recorded, then reads what the scope can see after the
// write. A write that touched no claim or reservation left the route view as
// it was, so the global check compares the before view with itself
// (ADR-20261029190349).
func (tx *trafficTenantBindingTx) readScopedAfter(ctx context.Context) (trafficBindingClaims, trafficHostAnalysis, error) {
	captured, err := readTrafficBindingCapture(ctx, tx.Tx, tx.appsSuffix)
	if err != nil {
		return trafficBindingClaims{}, trafficHostAnalysis{}, err
	}
	if missed := auditTrafficBindingScope(tx.writer, tx.scope, captured); len(missed) > 0 {
		// The scoped analysis cannot verify a hostname it did not lock or read.
		return trafficBindingClaims{}, trafficHostAnalysis{}, analysisLimit("binding_scope", "hostnames", 0, int64(len(missed)))
	}
	claims, err := readTrafficBindingClaimsScoped(ctx, tx.Tx, tx.appsSuffix, []string{tx.account}, tx.appID, tx.lookup)
	if err != nil || len(captured) == 0 {
		return claims, tx.globalBefore, err
	}
	globalAfter, err := readTrafficHostAnalysisFor(ctx, tx.Tx, pgtype.UUID{}, tx.appsSuffix, tx.routes, tx.reservations)
	return claims, globalAfter, err
}

func (tx *trafficTenantBindingTx) Commit(ctx context.Context) error {
	if err := tx.Validate(ctx); err != nil {
		// Validation still precedes the driver's COMMIT.
		return deliveryWriteFailure(ctx, err, false)
	}
	defer tx.release(ctx)
	return tx.Tx.Commit(ctx)
}

func (tx *trafficTenantBindingTx) Rollback(ctx context.Context) error {
	defer tx.release(ctx)
	return tx.Tx.Rollback(ctx)
}
