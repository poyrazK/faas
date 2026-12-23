package managedpostgres

import (
	"context"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// Replacement databases count immediately for new admissions. During a
// capacity sweep the live target instead inherits the original's rank.
// Compute, spend, class and account-status restrictions remain unchanged.
type replacementPair struct {
	source, target   string
	activated, until time.Time
	bound            bool
}
type replacementReader interface {
	replacements(context.Context, string) ([]replacementPair, error)
	replacedSource(context.Context, string) (bool, error)
}

// PlanExcess applies the same replacement and source grace rules used by the
// quota enforcer to customer-facing database status.
func (s *Service) PlanExcess(ctx context.Context, subject string, databases []Database, limits api.ManagedPostgresPlanLimits) (map[string]string, error) {
	store, _ := s.store.(replacementReader)
	return recoveryPlanExcess(ctx, store, subject, databases, limits, s.now().UTC())
}

func recoveryPlanExcess(ctx context.Context, store replacementReader, subject string, databases []Database, limits api.ManagedPostgresPlanLimits, now time.Time) (map[string]string, error) {
	excess := PlanExcess(databases, limits)
	if store == nil || len(excess) == 0 || limits.DatabasesMax <= 0 {
		return excess, nil
	}
	pairs, err := store.replacements(ctx, subject)
	if err != nil {
		return nil, err
	}
	eligible := make(map[string]bool)
	for _, d := range databases {
		if d.countsTowardDatabaseLimit() && capEnforceable(d) && d.RestoreSlotUntil.IsZero() && PlanAllowsClass(limits, d.Spec.Class) {
			eligible[d.ID] = true
		}
	}
	for _, p := range pairs {
		if !eligible[p.source] || !eligible[p.target] {
			continue
		}
		// A clock tie can rank the copy first. Exactly one member must
		// still fit. A further plan downgrade is not a recovery allowance.
		if (excess[p.source] == PlanExcessDatabaseLimit) == (excess[p.target] == PlanExcessDatabaseLimit) {
			continue
		}
		delete(excess, p.source)
		delete(excess, p.target)
		if !p.activated.IsZero() && !now.Before(p.until) && !p.bound {
			excess[p.source] = PlanExcessDatabaseLimit
		}
	}
	return excess, nil
}

func (s *MemoryStore) replacements(_ context.Context, subject string) ([]replacementPair, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var pairs []replacementPair
	for _, r := range s.switchRecoveries {
		if r.Subject != subject || r.Mode != "replacement" || !r.Released.IsZero() {
			continue
		}
		p := replacementPair{source: r.SourceID, target: r.TargetID, activated: r.Activated, until: r.Activated.Add(time.Duration(r.Grace) * time.Second)}
		for _, b := range s.bindings {
			if b.DatabaseID == r.SourceID && b.State != BindingStateDeleted {
				p.bound = true
				break
			}
		}
		pairs = append(pairs, p)
	}
	return pairs, nil
}
func (s *MemoryStore) replacedSource(_ context.Context, id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.switchRecoveries {
		if r.SourceID == id && r.Mode == "replacement" && !r.Activated.IsZero() {
			return true, nil
		}
	}
	return false, nil
}
func (s *PostgresStore) replacements(ctx context.Context, subject string) ([]replacementPair, error) {
	rows, err := s.catalog.Query(ctx, `SELECT source_id::text,target_id::text,activated_at,grace_seconds,
 EXISTS(SELECT FROM managed_postgres_bindings WHERE database_id=r.source_id AND state<>'deleted')
 FROM release_database_switch_recoveries r WHERE subject_id=$1 AND capacity_mode='replacement' AND released_at IS NULL`, subject)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var pairs []replacementPair
	for rows.Next() {
		var p replacementPair
		var activated *time.Time
		var seconds int64
		if err := rows.Scan(&p.source, &p.target, &activated, &seconds, &p.bound); err != nil {
			return nil, err
		}
		if activated != nil {
			p.activated = *activated
			p.until = activated.Add(time.Duration(seconds) * time.Second)
		}
		pairs = append(pairs, p)
	}
	return pairs, rows.Err()
}
func (s *PostgresStore) replacedSource(ctx context.Context, id string) (bool, error) {
	var replaced bool
	err := s.catalog.QueryRow(ctx, `SELECT EXISTS(SELECT FROM release_database_switch_recoveries
 WHERE source_id=$1 AND capacity_mode='replacement' AND activated_at IS NOT NULL)`, id).Scan(&replaced)
	return replaced, err
}
