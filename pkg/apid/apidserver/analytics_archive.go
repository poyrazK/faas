package apidserver

import (
	"context"
	"errors"
	"time"

	"filippo.io/age"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/analyticsarchive"
	"github.com/onebox-faas/faas/pkg/state"
)

// Analytics cold tier wiring (ADR 20261208165344). Archived days are sealed
// to the account seal domain, whose reader is apid.

// analyticsArchiveRecipients seals an archived day.
func analyticsArchiveRecipients() ([]age.Recipient, error) {
	recipients, err := accountRecipients(hostSecretRecipient())
	if err != nil {
		return nil, err
	}
	out := make([]age.Recipient, 0, len(recipients))
	for _, r := range recipients {
		if r != nil {
			out = append(out, r)
		}
	}
	return out, nil
}

// analyticsArchiveIdentities opens an archived day.
func analyticsArchiveIdentities() []age.Identity {
	ids := accountIdentities()
	out := make([]age.Identity, 0, len(ids))
	for _, id := range ids {
		out = append(out, id)
	}
	return out
}

// analyticsArchiveInterval is how often the archiver runs; a pass is
// bounded by analyticsarchive.PassTimeout.
const analyticsArchiveInterval = 5 * time.Minute

// startAnalyticsArchiver runs the cold tier (ADR 20261208165344) on its own
// ticker, so a slow upload never holds up the flag experiment reconciler.
// Without an archive bucket it does not start: Scale keeps every day in
// Postgres until retention.
func startAnalyticsArchiver(ctx context.Context, s *server) {
	if s == nil || s.analyticsArchive == nil {
		return
	}
	var metrics *analyticsarchive.Metrics
	if s.ops != nil {
		metrics = analyticsarchive.NewMetrics(s.ops.Registry())
	}
	st := &analyticsarchive.RunState{}
	go func() {
		ticker := time.NewTicker(analyticsArchiveInterval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				s.runAnalyticsArchivePass(ctx, time.Now(), metrics, st)
			}
		}
	}()
}

// runAnalyticsArchivePass archives, deletes and expires one pass's days.
func (s *server) runAnalyticsArchivePass(ctx context.Context, now time.Time, metrics *analyticsarchive.Metrics, st *analyticsarchive.RunState) {
	a := s.analyticsArchiver(metrics)
	a.State = st
	if err := a.Run(ctx, now, analyticsRetentionByPlan()); err != nil && s.log != nil && !errors.Is(err, context.Canceled) {
		s.log.WarnContext(ctx, "product analytics: archive pass failed", "err", err)
	}
}

// analyticsArchiver is nil-safe: without an archive bucket or an archive
// store its Run does nothing and Scale keeps every day in Postgres.
func (s *server) analyticsArchiver(metrics *analyticsarchive.Metrics) analyticsarchive.Archiver {
	a := analyticsarchive.Archiver{Objects: s.analyticsArchive, Recipients: analyticsArchiveRecipients, Metrics: metrics, Log: s.log}
	if store, ok := s.store.(state.AnalyticsArchiveStore); ok {
		a.Store = store
	}
	if events, ok := s.store.(analyticsarchive.Events); ok {
		a.Events = events
	}
	return a
}

// analyticsExport reads download pages: archived days through this apid's
// archive bucket, newer ones from sources.
func (s *server) analyticsExport(sources state.AnalyticsSourceStore) analyticsarchive.Export {
	x := analyticsarchive.Export{Events: sources,
		Reader: analyticsarchive.Reader{Objects: s.analyticsArchive, Identities: analyticsArchiveIdentities}}
	if store, ok := s.store.(state.AnalyticsArchiveStore); ok {
		x.Archive = store
	}
	return x
}

// analyticsColdTier reports whether this apid has an archive bucket, so
// ranges before the hot window may be archived (ADR 20261208165344).
func (s *server) analyticsColdTier() bool { return s.analyticsArchive != nil }

// analyticsRetentionByPlan is each plan's analytics retention in days.
func analyticsRetentionByPlan() map[string]int {
	retention := map[string]int{}
	for _, p := range []api.Plan{api.PlanFree, api.PlanHobby, api.PlanPro, api.PlanScale} {
		retention[string(p)] = p.AnalyticsRetentionDays()
	}
	return retention
}

// eraseAnalyticsArchive deletes a deleted account's archived analytics
// days before the account row goes (DPA §11).
func (s *server) eraseAnalyticsArchive(ctx context.Context, acct state.Account) error {
	n, err := analyticsarchive.EraseAccount(ctx, s.analyticsArchive, acct.ID)
	if err != nil {
		return err
	}
	if n > 0 && s.log != nil {
		s.log.InfoContext(ctx, "analytics archive erasure: complete", "account", acct.ID, "objects_deleted", n,
			"erased_at", time.Now().UTC().Format(time.RFC3339))
	}
	return nil
}
