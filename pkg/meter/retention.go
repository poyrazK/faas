// Package meter — retention cron (ADR-049 §B.4 + §B.5).
//
// pkg/meter/retention.go enforces the financial-model 13-month
// retention window on public.usage_minutes. Every
// FAAS_RETENTION_INTERVAL (default 1 day, aligned with the §11
// Sunday 04:00 UTC reboot window) the cron DELETEs rows older
// than 13 months. The migration 00069 partial index
// `usage_minutes_minute_idx` keeps the per-batch DELETE cheap
// regardless of usage_minutes cardinality.
//
// The DELETE is BATCHED (PR #428 review blocker #4) —
// an unbounded DELETE on a 5 M+ rows table would either take a
// statement_timeout-sized lock or balloon WAL on the EX44.
// RetentionOnce runs the batched DELETE in a loop with a hard
// iteration cap (`MaxRetentionBatches = 1000`, ~10 M rows / day
// at 10 000 rows/batch) and returns the cumulative row count.
//
// This is the B.4.c shape (DELETE cron, not declarative
// partitioning). Partitioning lands in a follow-up PR after
// weekly DELETE behaviour is measured (vacuum cost on a 5 M
// rows/month table is non-trivial on the EX44).
//
// Synthetic-row recovery (B.5) is a scaffold-only this PR:
// pkg/meter/sampler.go detects a ≥ 2-tick gap and logs a
// warning. The synthetic column + backfill insert are deferred
// to a follow-up PR.
package meter

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// DefaultRetentionInterval is the cadence the retention cron
// runs at when the caller passes 0. 1 day matches the §11
// Sunday reboot window — the DELETE runs on a daily schedule
// even though the financial-model retention is 13 months, so a
// single missed tick is harmless.
const DefaultRetentionInterval = 24 * time.Hour

// RetentionBatchSize is the number of rows deleted per
// statement. 10 000 keeps a single DELETE under Postgres's
// default 1000 ms statement_timeout on the EX44's modest
// hardware while still being a meaningful chunk on a 5 M
// rows/month table. Tunable via FAAS_RETENTION_BATCH_SIZE if a
// future migration to partitioning raises the per-batch budget.
const RetentionBatchSize = 10_000

// MaxRetentionBatches caps the loop in RetentionOnce at 1000
// iterations = 10 M rows / call. Real-world retention at the
// 13-month cutoff will never touch 10 M rows in a single day;
// the cap is a safety belt against an accidental `interval '0'`
// typo or a buggy clock that pins the cutoff to "now()" and
// tries to nuke the entire table.
const MaxRetentionBatches = 1000

// ErrRetentionBatchCap is returned when the loop hits
// MaxRetentionBatches. The caller (RetentionLoop) logs and
// retries on the next tick; the next tick will pick up where
// this one left off because the WHERE predicate is unchanged.
var ErrRetentionBatchCap = errors.New("meter: retention DELETE hit batch cap; row count returned, retry next tick")

// retentionExecer is the minimal SQL surface the retention cron
// needs. *pgxpool.Pool satisfies it via the poolAdapter in
// cmd/meterd/main.go.
type retentionExecer interface {
	Exec(ctx context.Context, sql string, args ...any) (int64, error)
}

// retentionBatchSQL is the per-batch DELETE used by
// RetentionOnce. The sub-select on ctid + LIMIT N is the
// standard Postgres "bounded DELETE" pattern: it gives the
// planner an early-stop on the index scan instead of building a
// full visibility map entry set. The `WHERE ctid IN (SELECT
// ctid ...)` form keeps row-level locks short and avoids the
// "huge DELETE inflates the WAL" pathology the review surfaced.
const retentionBatchSQL = `DELETE FROM public.usage_minutes
                          WHERE ctid IN (
                              SELECT ctid FROM public.usage_minutes
                              WHERE minute < (now() - interval '13 months')
                              LIMIT $1
                          )`

// RetentionOnce runs one DELETE pass, bounded by
// RetentionBatchSize per statement and MaxRetentionBatches
// total iterations. Returns the cumulative row count across
// all batches. Safe to call concurrently — pgx serialises the
// DELETE at the row level and the WHERE predicate is stable
// across overlapping runs (a second run on the same day finds
// no rows to delete).
//
// If the cap is hit, returns (rows_deleted, ErrRetentionBatchCap)
// so the caller can decide to log-and-retry or escalate.
func RetentionOnce(ctx context.Context, db retentionExecer) (int64, error) {
	var total int64
	for i := 0; i < MaxRetentionBatches; i++ {
		tag, err := db.Exec(ctx, retentionBatchSQL, RetentionBatchSize)
		if err != nil {
			return total, fmt.Errorf("retention delete (batch %d, deleted so far %d): %w", i, total, err)
		}
		total += tag
		if tag < RetentionBatchSize {
			// Short read — fewer rows matched the predicate than the
			// batch ceiling, so the next batch would also be a no-op.
			return total, nil
		}
	}
	// Hit the cap. Return the cumulative count + sentinel so the
	// loop logs but doesn't panic. The next tick picks up.
	return total, ErrRetentionBatchCap
}

// retentionRealtimeUsageBatchSQL ages out realtime usage rows (ADR-1323) on
// the same 13-month window as usage_minutes. realtime_usage_hours_hour keeps
// the scan to expired rows.
const retentionRealtimeUsageBatchSQL = `DELETE FROM public.realtime_usage_hours
                          WHERE ctid IN (
                              SELECT ctid FROM public.realtime_usage_hours
                              WHERE hour < (now() - interval '13 months')
                              LIMIT $1
                          )`

// RetentionOnceRealtimeUsage is RetentionOnce for realtime_usage_hours.
func RetentionOnceRealtimeUsage(ctx context.Context, db retentionExecer) (int64, error) {
	var total int64
	for i := 0; i < MaxRetentionBatches; i++ {
		tag, err := db.Exec(ctx, retentionRealtimeUsageBatchSQL, RetentionBatchSize)
		if err != nil {
			return total, fmt.Errorf("realtime usage retention delete (batch %d, deleted so far %d): %w", i, total, err)
		}
		total += tag
		if tag < RetentionBatchSize {
			return total, nil
		}
	}
	return total, ErrRetentionBatchCap
}

// RetentionLoop is the free-function goroutine that calls
// RetentionOnce every Interval. Returns on ctx.Done(). Matches
// the cadence contract for the other meterd ticks.
//
// ErrRetentionBatchCap is logged at Warn (not Error) and the
// loop continues — the next tick picks up where this one left
// off because the WHERE predicate is unchanged. Only hard DB
// failures (network, FK violation, etc.) bubble up to Error.
func RetentionLoop(ctx context.Context, db retentionExecer, interval time.Duration, log *slog.Logger) {
	if interval <= 0 {
		interval = DefaultRetentionInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n, err := RetentionOnce(ctx, db)
			switch {
			case err == nil:
				if log != nil {
					log.Info("retention tick ok", "rows_deleted", n)
				}
			case errors.Is(err, ErrRetentionBatchCap):
				if log != nil {
					log.Warn("retention tick hit batch cap; will resume next tick", "rows_deleted", n, "err", err)
				}
			default:
				if log != nil {
					log.Error("retention tick failed", "err", err)
				}
			}
			if n, err := RetentionOnceRealtimeUsage(ctx, db); err != nil && log != nil {
				log.Warn("realtime usage retention tick incomplete; will resume next tick", "rows_deleted", n, "err", err)
			} else if log != nil {
				log.Info("realtime usage retention tick ok", "rows_deleted", n)
			}
		}
	}
}

// DefaultRequestTelemetryRetentionDays is the upper bound across
// plans (Scale=14, ADR-127 / pkg/api/limits.go). Hobby (3) and
// Pro (7) fall under it — over-retention by ≤ 14 days is the
// safe failure mode. PR-B's plan-aware sweep uses the per-plan
// cap from pkg/api.MustLimitsFor(plan).DebugTelemetryRetentionDays
// and falls back to DefaultRequestTelemetryRetentionDays for
// unknown plans.
const DefaultRequestTelemetryRetentionDays = 14

// RequestTelemetryRetentionInterval is the cron cadence for the
// request_telemetry sweep. Hourly matches the smaller per-plan
// retention caps (Hobby=3d) without a meaningful load cost —
// the DELETE is bounded and the index makes it cheap.
const RequestTelemetryRetentionInterval = 1 * time.Hour

// retentionRequestTelemetryPlanAwareBatchSQL is the per-app,
// plan-aware sweep (PR-B). Joins request_telemetry to apps to
// accounts and computes a per-app retention cutoff from the
// account's plan via the CASE ladder. The bounded ctid-IN-SELECT
// shape keeps the row-level locks short and avoids the
// unbounded-DELETE WAL pathology.
//
// Plan → retention ladder (mirrors pkg/api/MustLimitsFor):
//   - free   — 0 days (DebugTelemetryEnabled=false; pre-existing
//     rows pre-downgrade are swept on the next tick). Rows of a canary's
//     current stage stay until it ends: the circuit breaker judges the
//     stage on them, and a customer stage may need hours to collect its
//     requests (ADR-20261224150000).
//   - hobby  — 3 days
//   - pro    — 7 days
//   - scale  — 14 days
//   - other  — 1 day (safe failure mode for an unrecognised plan
//     name; over-retention is the wrong failure mode here)
//   - none   — 1 day: the LEFT JOIN keeps rows whose app or account is
//     gone. The inner join never matched them, so a deleted account's
//     telemetry stayed forever (bug hunt 2026-10-28 B11), as log_events
//     retention already handles.
//
// The CASE uses acct.plan as a TEXT (the column type) so the
// planner can short-circuit on the join key.
//
// request_telemetry is partitioned by month, and a ctid is unique only
// within one partition. Matching on ctid alone deleted, for every expired
// row, the rows at the same position in every other partition, retained or
// not and whoever's they were. The pair (tableoid, ctid) names one row.
const retentionRequestTelemetryPlanAwareBatchSQL = `DELETE FROM public.request_telemetry
                                                   WHERE (tableoid, ctid) IN (
                                                       SELECT rt.tableoid, rt.ctid FROM public.request_telemetry rt
                                                       LEFT JOIN public.app_resource_accounts ac ON ac.app_id = rt.app_id
                                                       WHERE rt.received_at < now() - (CASE ac.plan
                                                           WHEN 'free'  THEN interval '0 days'
                                                           WHEN 'hobby' THEN interval '3 days'
                                                           WHEN 'pro'   THEN interval '7 days'
                                                           WHEN 'scale' THEN interval '14 days'
                                                           ELSE              interval '1 day'
                                                       END)
                                                       AND NOT (ac.plan = 'free' AND EXISTS (
                                                           SELECT 1 FROM public.deployments d
                                                           WHERE d.app_id = rt.app_id AND d.status = 'live'
                                                             AND d.rollout_state IN ('pending', 'rolling_out') AND d.canary_step < d.canary_total_steps
                                                             AND rt.received_at >= date_trunc('minute', d.canary_step_started_at)))
                                                       LIMIT $1
                                                   )`

// RetentionOnceRequestTelemetry runs one DELETE pass against
// public.request_telemetry, bounded by RetentionBatchSize per
// statement and MaxRetentionBatches total iterations. Returns
// the cumulative row count. Same shape as RetentionOnce —
// additive free function, no shared state with the usage_minutes
// sweep.
//
// PR-B switched from the hardcoded 14-day sweep
// (PR-A's behavior) to a per-app, plan-aware sweep. The retention
// window is derived from the account's plan via the CASE ladder
// in retentionRequestTelemetryPlanAwareBatchSQL. Over-retention
// is impossible because the cap is the plan's own cap, not the
// fleet-wide Scale ceiling.
//
// On unknown plan names the sweep uses a 1-day fallback so an
// unrecognised plan doesn't accidentally retain 14 days of
// telemetry. PR-A's DefaultRequestTelemetryRetentionDays is
// retained as the constant other callers reference.
func RetentionOnceRequestTelemetry(ctx context.Context, db retentionExecer) (int64, error) {
	var total int64
	for i := 0; i < MaxRetentionBatches; i++ {
		tag, err := db.Exec(ctx, retentionRequestTelemetryPlanAwareBatchSQL, RetentionBatchSize)
		if err != nil {
			return total, fmt.Errorf("request telemetry retention delete (batch %d, deleted so far %d): %w", i, total, err)
		}
		total += tag
		if tag < RetentionBatchSize {
			return total, nil
		}
	}
	return total, ErrRetentionBatchCap
}

// retentionRequestAnalyticsMinutesBatchSQL sweeps minute rollups past
// api.RequestAnalyticsMinuteRetention (48 hours) on every plan, or sooner on
// a plan whose telemetry retention is shorter (ADR-20261103113952 amendment
// 3): windows reaching further back are read from the hourly tier. One
// cutoff for nearly every row also lets each batch take the oldest rows off
// the bucket index instead of walking past longer-lived plans' rows.
// request_analytics_minutes is not partitioned, so ctid is unique; a
// partitioned table needs (tableoid, ctid), as the request_telemetry sweep
// above uses.
const retentionRequestAnalyticsMinutesBatchSQL = `DELETE FROM public.request_analytics_minutes
                                                  WHERE ctid IN (
                                                      SELECT m.ctid FROM public.request_analytics_minutes m
                                                      LEFT JOIN public.app_resource_accounts ac ON ac.app_id = m.app_id
                                                      WHERE m.bucket_start < now() - LEAST(interval '48 hours', CASE ac.plan
                                                          WHEN 'free'  THEN interval '0 days'
                                                          WHEN 'hobby' THEN interval '3 days'
                                                          WHEN 'pro'   THEN interval '7 days'
                                                          WHEN 'scale' THEN interval '14 days'
                                                          ELSE              interval '1 day'
                                                      END)
                                                      ORDER BY m.bucket_start
                                                      LIMIT $1
                                                  )`

// retentionRequestAnalyticsHoursBatchSQL sweeps the hourly tier on the same
// ladder (ADR-20261103113952 amendment 2). An hour that starts before the
// cutoff is never wholly inside a retained window, so no reader asks for
// it. Not partitioned, so ctid is unique.
const retentionRequestAnalyticsHoursBatchSQL = `DELETE FROM public.request_analytics_hours
                                                WHERE ctid IN (
                                                    SELECT h.ctid FROM public.request_analytics_hours h
                                                    LEFT JOIN public.app_resource_accounts ac ON ac.app_id = h.app_id
                                                    WHERE h.bucket_start < now() - (CASE ac.plan
                                                        WHEN 'free'  THEN interval '0 days'
                                                        WHEN 'hobby' THEN interval '3 days'
                                                        WHEN 'pro'   THEN interval '7 days'
                                                        WHEN 'scale' THEN interval '14 days'
                                                        ELSE              interval '1 day'
                                                    END)
                                                    ORDER BY h.bucket_start
                                                    LIMIT $1
                                                )`

// RetentionOnceRequestAnalyticsMinutes runs one bounded sweep of the
// analytics rollups, in batches like RetentionOnceRequestTelemetry.
func RetentionOnceRequestAnalyticsMinutes(ctx context.Context, db retentionExecer) (int64, error) {
	var total int64
	for _, sweep := range []struct{ what, sql string }{
		{"rollup", retentionRequestAnalyticsMinutesBatchSQL},
		{"hourly rollup", retentionRequestAnalyticsHoursBatchSQL},
		{"rollup gap", retentionRequestAnalyticsRollupGapsBatchSQL},
		{"rollup batch ledger", retentionRequestAnalyticsRollupBatchesBatchSQL},
		{"instance resource minute", retentionInstanceResourceMinutesBatchSQL},
		{"instance route minute", retentionInstanceRouteMinutesBatchSQL},
	} {
		n, err := retentionBatches(ctx, db, sweep.sql)
		total += n
		if err != nil {
			return total, fmt.Errorf("request analytics %s retention delete (deleted so far %d): %w", sweep.what, total, err)
		}
	}
	return total, nil
}

// retentionRequestAnalyticsRollupBatchesBatchSQL sweeps the gateway rollup
// batch ledger past a day (ADR-20261103113952 amendment 5); a gateway
// resends a batch within seconds to minutes, so an older batch_id is never
// seen again. The table is not partitioned, so ctid is unique.
const retentionRequestAnalyticsRollupBatchesBatchSQL = `DELETE FROM public.request_analytics_rollup_batches
                                                        WHERE ctid IN (
                                                            SELECT ctid FROM public.request_analytics_rollup_batches
                                                            WHERE applied_at < now() - interval '1 day'
                                                            ORDER BY applied_at
                                                            LIMIT $1
                                                        )`

// retentionInstanceResourceMinutesBatchSQL and
// retentionInstanceRouteMinutesBatchSQL sweep route resource peaks' minutes
// past 14 days (ADR-20261121170000; api.RouteResourceRetention). Neither
// table is partitioned, so ctid is unique.
const retentionInstanceResourceMinutesBatchSQL = `DELETE FROM public.instance_resource_minutes
                                                  WHERE ctid IN (
                                                      SELECT ctid FROM public.instance_resource_minutes
                                                      WHERE minute < now() - interval '14 days'
                                                      ORDER BY minute
                                                      LIMIT $1
                                                  )`

const retentionInstanceRouteMinutesBatchSQL = `DELETE FROM public.instance_route_minutes
                                               WHERE ctid IN (
                                                   SELECT ctid FROM public.instance_route_minutes
                                                   WHERE minute < now() - interval '14 days'
                                                   ORDER BY minute
                                                   LIMIT $1
                                               )`

// retentionRequestAnalyticsRollupGapsBatchSQL sweeps lost-rollup markers
// past the longest telemetry retention (Scale's 14 days), which no analytics
// window can reach. The table is not partitioned, so ctid is unique.
const retentionRequestAnalyticsRollupGapsBatchSQL = `DELETE FROM public.request_analytics_rollup_gaps
                                                     WHERE ctid IN (
                                                         SELECT ctid FROM public.request_analytics_rollup_gaps
                                                         WHERE bucket_start < now() - interval '15 days'
                                                         ORDER BY bucket_start
                                                         LIMIT $1
                                                     )`

// retentionBatches runs a bounded batch DELETE until a batch comes back
// short, at most MaxRetentionBatches times.
func retentionBatches(ctx context.Context, db retentionExecer, sql string) (int64, error) {
	var total int64
	for i := 0; i < MaxRetentionBatches; i++ {
		tag, err := db.Exec(ctx, sql, RetentionBatchSize)
		if err != nil {
			return total, fmt.Errorf("batch %d: %w", i, err)
		}
		total += tag
		if tag < RetentionBatchSize {
			return total, nil
		}
	}
	return total, ErrRetentionBatchCap
}

const retentionRequestIDJournalBatchSQL = `DELETE FROM public.request_id_journal
                                          WHERE ctid IN (
                                              SELECT ctid FROM public.request_id_journal
                                              WHERE expires_at <= now()
                                              ORDER BY expires_at
                                              LIMIT $1
                                          )`

// RetentionOnceRequestIDJournal purges expired exact-ID mappings in bounded
// batches. Expiry is fixed when the request arrives, so plan downgrades cannot
// extend a mapping's original retention window.
func RetentionOnceRequestIDJournal(ctx context.Context, db retentionExecer) (int64, error) {
	var total int64
	for i := 0; i < MaxRetentionBatches; i++ {
		tag, err := db.Exec(ctx, retentionRequestIDJournalBatchSQL, RetentionBatchSize)
		if err != nil {
			return total, fmt.Errorf("request ID journal retention delete (batch %d, deleted so far %d): %w", i, total, err)
		}
		total += tag
		if tag < RetentionBatchSize {
			return total, nil
		}
	}
	return total, ErrRetentionBatchCap
}

// retentionDropExpiredPartitionsSQL drops monthly request_telemetry partitions
// whose upper bound is past the longest plan retention (Scale, 14 days). It
// runs as the schema owner in monthly_partitions_drop_expired (migration
// 20261118162630014): meterd's runtime login cannot DROP, which paged
// FaasDBPermissionDenied hourly on prod from 2026-11-17.
const retentionDropExpiredPartitionsSQL = `SELECT monthly_partitions_drop_expired('request_telemetry'::regclass)`

// DropExpiredRequestTelemetryPartitions (PR-B ADR-127) drops
// monthly partitions of request_telemetry whose month-suffix has an
// upper bound older than the longest plan retention cap (Scale=14 days).
//
// The DROP runs once per cron tick; the cron in
// pkg/meter/retention.go::RetentionLoopRequestTelemetry calls
// this AFTER RetentionOnceRequestTelemetry to keep the
// per-tick work concentrated. Errors are logged + skipped —
// a transient lock contention on one partition doesn't abort
// the rest of the drops.
//
// The DO block loops over partitions and DROPs each inside the
// same transaction; if one DROP fails the rest are skipped.
// The IF EXISTS clause makes each DROP idempotent — a second
// call finds nothing to drop.
func DropExpiredRequestTelemetryPartitions(ctx context.Context, db retentionExecer) (int64, error) {
	if _, err := db.Exec(ctx, retentionDropExpiredPartitionsSQL); err != nil {
		return 0, fmt.Errorf("drop expired partitions: %w", err)
	}
	// The DO block doesn't surface a row count via Exec;
	// return 0 to signal "ran" without claiming a count. The
	// caller logs at the call site if a positive count is
	// needed (pg_stat_user_tables provides the source-of-truth
	// for post-drop validation).
	return 0, nil
}

// RetentionLoopRequestTelemetry is the free-function goroutine
// that calls RetentionOnceRequestTelemetry every Interval.
// Returns on ctx.Done(). Mirrors RetentionLoop — same log posture
// (cap-hit is Warn, hard DB failure is Error).
//
// PR-B: also calls DropExpiredRequestTelemetryPartitions after
// the row-level sweep so monthly partitions whose entire row
// set is past retention are reclaimed in one DDL op instead of
// per-row ctid-IN-SELECT. The drop is best-effort — a transient
// failure is logged + the loop continues. Next tick retries.
func RetentionLoopRequestTelemetry(ctx context.Context, db retentionExecer, interval time.Duration, log *slog.Logger) {
	if interval <= 0 {
		interval = RequestTelemetryRetentionInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n, err := RetentionOnceRequestTelemetry(ctx, db)
			switch {
			case err == nil:
				if log != nil {
					log.Info("request telemetry retention tick ok", "rows_deleted", n)
				}
			case errors.Is(err, ErrRetentionBatchCap):
				if log != nil {
					log.Warn("request telemetry retention tick hit batch cap; will resume next tick", "rows_deleted", n, "err", err)
				}
			default:
				if log != nil {
					log.Error("request telemetry retention tick failed", "err", err)
				}
			}
			// PR-B: drop expired monthly partitions AFTER the
			// row-level sweep so a fresh partition doesn't lose
			// rows that haven't been touched yet (the per-row
			// sweep may have skipped rows whose plan-derived
			// cap is still in the future).
			if _, dropErr := DropExpiredRequestTelemetryPartitions(ctx, db); dropErr != nil {
				if log != nil {
					log.Warn("request telemetry partition drop tick failed", "err", dropErr)
				}
			}
			journalRows, journalErr := RetentionOnceRequestIDJournal(ctx, db)
			switch {
			case journalErr == nil:
				if journalRows > 0 && log != nil {
					log.Info("request ID journal retention tick ok", "rows_deleted", journalRows)
				}
			case errors.Is(journalErr, ErrRetentionBatchCap):
				if log != nil {
					log.Warn("request ID journal retention hit batch cap; will resume next tick", "rows_deleted", journalRows, "err", journalErr)
				}
			default:
				if log != nil {
					log.Error("request ID journal retention failed", "err", journalErr)
				}
			}
			if _, coverageErr := RetentionOnceAnalyticsCoverage(ctx, db); coverageErr != nil && log != nil {
				log.Error("analytics coverage retention failed", "err", coverageErr)
			}
			rollupRows, rollupErr := RetentionOnceRequestAnalyticsMinutes(ctx, db)
			switch {
			case rollupErr == nil:
				if rollupRows > 0 && log != nil {
					log.Info("request analytics rollup retention tick ok", "rows_deleted", rollupRows)
				}
			case errors.Is(rollupErr, ErrRetentionBatchCap):
				if log != nil {
					log.Warn("request analytics rollup retention hit batch cap; will resume next tick", "rows_deleted", rollupRows, "err", rollupErr)
				}
			default:
				if log != nil {
					log.Error("request analytics rollup retention failed", "err", rollupErr)
				}
			}
		}
	}
}

// DefaultDeploymentAuditRetentionDays is the upper bound for the
// deployment_audit table. SAFE-RELEASES production-leveling
// (Stream D, issue #976 / ADR-122 post-merge audit): the table
// has no GC today, so unbounded growth would fill disk + bloat
// the at_gc index on a long-lived cluster. 90 days is well past
// the longest plausible investigation window (operator
// post-incident review rarely extends past 30 days) and stays
// inside the financial-model retention envelope.
const DefaultDeploymentAuditRetentionDays = 90

// DefaultDeploymentAuditRetentionInterval is the cron cadence
// for the deployment_audit sweep. 6 h matches the usage_minutes
// sweep's "one pass per business-day quadrant" rhythm — a daily
// sweep would let the table accumulate up to ~1 extra day's
// worth of rows between ticks, which is fine for a 90-day
// retention window but misses shorter-detect signal.
const DefaultDeploymentAuditRetentionInterval = 6 * time.Hour

// retentionDeploymentAuditBatchSQL deletes rows in the bounded
// DELETE pattern (ctid + LIMIT N) — same shape as
// retentionBatchSQL above. The planner uses
// deployment_audit_at_gc_idx (single-column B-tree on `at`,
// migrations/00477) so the WHERE at < cutoff range-scan is
// index-backed.
const retentionDeploymentAuditBatchSQL = `DELETE FROM public.deployment_audit
                                       WHERE ctid IN (
                                           SELECT ctid FROM public.deployment_audit
                                           WHERE at < (now() - $1::interval)
                                           LIMIT $2
                                       )`

// RetentionOnceDeploymentAudit runs one DELETE pass against
// public.deployment_audit, bounded by RetentionBatchSize per
// statement and MaxRetentionBatches total iterations. Returns
// the cumulative row count. Same shape as RetentionOnce —
// additive free function, no shared state with the
// usage_minutes / request_telemetry sweeps.
//
// The retention window is DefaultDeploymentAuditRetentionDays
// (90 d). Operators can widen via a config knob in a follow-up
// ADR — today the constant matches the financial-model + on-
// call investigation envelope.
func RetentionOnceDeploymentAudit(ctx context.Context, db retentionExecer) (int64, error) {
	interval := fmt.Sprintf("%d days", DefaultDeploymentAuditRetentionDays)
	var total int64
	for i := 0; i < MaxRetentionBatches; i++ {
		tag, err := db.Exec(ctx, retentionDeploymentAuditBatchSQL, interval, RetentionBatchSize)
		if err != nil {
			return total, fmt.Errorf("deployment audit retention delete (batch %d, deleted so far %d): %w", i, total, err)
		}
		total += tag
		if tag < RetentionBatchSize {
			return total, nil
		}
	}
	return total, ErrRetentionBatchCap
}

// RetentionLoopDeploymentAudit is the free-function goroutine
// that calls RetentionOnceDeploymentAudit every Interval.
// Returns on ctx.Done(). Mirrors RetentionLoop /
// RetentionLoopRequestTelemetry — same log posture (cap-hit is
// Warn, hard DB failure is Error).
//
// onTickRows is invoked once per tick after a successful pass
// with the cumulative row count (only when n > 0 so idle
// passes don't tick up). Used by cmd/meterd to Inc the
// meterd_deployment_audit_gc_rows_deleted_total counter (SAFE-
// RELEASES Stream D). nil-allowed so test callers can wire the
// loop without a Prometheus registry.
func RetentionLoopDeploymentAudit(ctx context.Context, db retentionExecer, interval time.Duration, log *slog.Logger, onTickRows func(int64), onTickError func(error)) {
	if interval <= 0 {
		interval = DefaultDeploymentAuditRetentionInterval
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n, err := RetentionOnceDeploymentAudit(ctx, db)
			switch {
			case err == nil:
				if log != nil {
					log.Info("deployment audit retention tick ok", "rows_deleted", n)
				}
				if n > 0 && onTickRows != nil {
					onTickRows(n)
				}
			case errors.Is(err, ErrRetentionBatchCap):
				if log != nil {
					log.Warn("deployment audit retention tick hit batch cap; will resume next tick", "rows_deleted", n, "err", err)
				}
			default:
				if log != nil {
					log.Error("deployment audit retention tick failed", "err", err)
				}
				// SAFE-RELEASES-OBS PR-A: surface the failure
				// through the onTickError callback so cmd/meterd
				// can bump the deployment_audit_gc_failed_total
				// counter. Pre-PR the failure was journal-only —
				// operators had to grep logs to notice the prune
				// loop was down (disk-fill risk). PR-B's
				// deployment_audit_gc_failing alert queries the
				// counter's rate over a 1h window.
				if onTickError != nil {
					onTickError(err)
				}
			}
		}
	}
}

// retentionEgressFlowLogBatchSQL deletes one batch of ADR-371 egress flow
// log rows older than the retention window.
const retentionEgressFlowLogBatchSQL = `DELETE FROM egress_flow_log
                                        WHERE ctid IN (
                                            SELECT ctid FROM egress_flow_log
                                            WHERE observed_at < (now() - $1::interval)
                                            LIMIT $2
                                        )`

// RetentionOnceEgressFlowLog deletes egress flow log rows older than
// api.EgressFlowLogRetentionDays, in RetentionBatchSize batches up to
// MaxRetentionBatches. Same contract as RetentionOnceDeploymentAudit.
func RetentionOnceEgressFlowLog(ctx context.Context, db retentionExecer) (int64, error) {
	interval := fmt.Sprintf("%d days", api.EgressFlowLogRetentionDays)
	var total int64
	for i := 0; i < MaxRetentionBatches; i++ {
		tag, err := db.Exec(ctx, retentionEgressFlowLogBatchSQL, interval, RetentionBatchSize)
		if err != nil {
			return total, fmt.Errorf("egress flow log retention delete (batch %d, deleted so far %d): %w", i, total, err)
		}
		total += tag
		if tag < RetentionBatchSize {
			return total, nil
		}
	}
	return total, ErrRetentionBatchCap
}

// RetentionLoopEgressFlowLog runs RetentionOnceEgressFlowLog every interval
// until ctx is done. A batch-cap hit is logged at Warn and resumes next tick.
func RetentionLoopEgressFlowLog(ctx context.Context, db retentionExecer, interval time.Duration, log *slog.Logger) {
	if interval <= 0 {
		interval = time.Hour
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			n, err := RetentionOnceEgressFlowLog(ctx, db)
			switch {
			case err == nil:
				if log != nil && n > 0 {
					log.Info("egress flow log retention tick ok", "rows_deleted", n)
				}
			case errors.Is(err, ErrRetentionBatchCap):
				if log != nil {
					log.Warn("egress flow log retention hit batch cap; will resume next tick", "rows_deleted", n, "err", err)
				}
			default:
				if log != nil {
					log.Error("egress flow log retention tick failed", "err", err)
				}
			}
		}
	}
}
