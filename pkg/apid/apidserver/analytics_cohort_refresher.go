package apidserver

import (
	"context"
	"log/slog"
	"time"
)

// cohortRefreshPoll is how often a replica looks for due cohorts. Requested
// refreshes and new cohorts are picked up within it on every replica, and at
// once on the replica that took the request. Cohorts nobody asks for still
// refresh hourly (api.AnalyticsCohortRefreshInterval).
const cohortRefreshPoll = 15 * time.Second

// startCohortRefresher recomputes due cohorts (ADR 20261119102741 §3) apart
// from the experiment pass, whose 5-minute tick held a requested refresh for
// up to 5 minutes before a cohort rule could match.
func startCohortRefresher(ctx context.Context, s *server, log *slog.Logger) {
	if s == nil || s.store == nil {
		return
	}
	r := &flagExperimentReconciler{server: s, log: log}
	go func() {
		ticker := time.NewTicker(cohortRefreshPoll)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			case <-s.cohortWake:
			}
			r.refreshCohorts(ctx, time.Now())
		}
	}()
}

// wakeCohortRefresher asks this replica's refresher to look for due cohorts
// now. It never blocks: a wake already pending covers this one.
func (s *server) wakeCohortRefresher() {
	select {
	case s.cohortWake <- struct{}{}:
	default:
	}
}
