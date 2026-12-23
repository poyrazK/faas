package s3replication

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/onebox-faas/faas/pkg/s3replication/metricsdb"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var (
	metricPolicyEnabled            = replicationMetric("policy_enabled", "Whether the replication policy is enabled")
	metricLeaseActive              = replicationMetric("lease_active", "Whether the replication worker lease is active")
	metricLeaseExpires             = replicationMetric("lease_expires_timestamp_seconds", "Replication lease expiry, or zero when released")
	metricProgress                 = replicationMetric("last_progress_timestamp_seconds", "Last verified or superseded operation observed since metrics collection was installed")
	metricVerified                 = replicationMetric("last_verified_timestamp_seconds", "Last destination verification observed since metrics collection was installed")
	metricQueue                    = replicationMetric("queue_items", "Outstanding replication work by first admission and queue state", "origin", "state")
	metricOldest                   = replicationMetric("oldest_outstanding_seconds", "Age of oldest pending or blocked work by first admission, or zero", "origin")
	metricReadyAge                 = replicationMetric("oldest_ready_seconds", "Time the oldest ready operation could have run, or zero")
	metricScanStarted              = replicationMetric("backfill_started", "Whether a backfill page has been checkpointed")
	metricScanComplete             = replicationMetric("backfill_enumeration_completed", "Whether backfill enumeration has reached its final page")
	metricScanPages                = replicationMetric("backfill_pages_total", "Backfill inventory pages checkpointed")
	metricScanVersions             = replicationMetric("backfill_versions_scanned_total", "Source version listings examined during backfill")
	metricCopyLatency              = replicationMetric("verification_seconds", "Seconds from queue admission to verified destination", "operation")
	metricRecovery                 = replicationMetric("recovery_attempts_total", "Claims of work with a saved destination attempt or multipart checkpoint", "operation")
	metricRepairQueue              = replicationMetric("repair_queue_items", "Outstanding replication repairs by queue state", "state")
	metricRepairReadyAge           = replicationMetric("repair_oldest_ready_seconds", "Time since the oldest runnable repair became due, or zero")
	metricRepairVerified           = replicationMetric("repair_last_verified_timestamp_seconds", "Last verified repair, or zero")
	metricRepairProgress           = replicationMetric("repair_last_progress_timestamp_seconds", "Last verified or superseded repair, or zero")
	metricRepairLatency            = replicationMetric("repair_verification_seconds", "Seconds from repair admission to verified destination", "operation")
	metricAuditScheduled           = replicationMetric("audit_schedule_enabled", "Whether scheduled replica audits are configured")
	metricAuditActive              = replicationMetric("audit_active", "Whether a replication audit has an unfinished scan")
	metricAuditDeadline            = replicationMetric("audit_freshness_deadline_timestamp_seconds", "Deadline for a fresh completed audit, or zero when scheduling is disabled")
	metricAuditCompleted           = replicationMetric("audit_last_completed_timestamp_seconds", "Last completed replication audit, or zero")
	metricAuditReviewed            = replicationMetric("audit_keys_reviewed", "Number of keys reviewed during the last completed audit")
	metricAuditFindings            = replicationMetric("audit_findings", "Findings by code from the last completed audit", "finding")
	metricSourceAuditCompleted     = replicationMetric("source_audit_last_completed_timestamp_seconds", "Last completed source coverage audit, or zero")
	metricSourceAuditAfterBackfill = replicationMetric("source_audit_after_backfill", "Whether the last completed source coverage audit started after backfill enumeration")
	metricSourceAuditScheduled     = replicationMetric("source_audit_schedule_enabled", "Whether a source coverage audit cadence is configured")
	metricSourceAuditDeadline      = replicationMetric("source_audit_freshness_deadline_timestamp_seconds", "Deadline for a fresh source coverage audit, or zero when waiting for backfill or disabled")
	metricSourceAuditKeys          = replicationMetric("source_audit_keys", "Source keys by coverage state from the last completed audit, including unresolved gaps from earlier audits", "state")
	metricScrubCompleted           = replicationMetric("scrub_last_completed_timestamp_seconds", "Last completed replica checksum scrub, or zero")
	metricScrubBytes               = replicationMetric("scrub_bytes_read", "Bytes read during the last completed replica checksum scrub")
	metricScrubObjects             = replicationMetric("scrub_objects", "Replica objects by outcome from the last completed checksum scrub", "outcome")
	metricScrubScheduled           = replicationMetric("scrub_schedule_enabled", "Whether scheduled replica checksum scrubs are configured")
	metricScrubDeadline            = replicationMetric("scrub_freshness_deadline_timestamp_seconds", "Deadline for a fresh replica checksum scrub, or zero when scheduling is disabled")
	metricScrubBudget              = replicationMetric("scrub_schedule_batch_budget_bytes", "Payload byte limit for each scheduled scrub batch")
	metricScrubActive              = replicationMetric("scrub_active", "Whether a replica checksum scrub is unfinished")
	metricScrubActiveBytes         = replicationMetric("scrub_active_bytes_read", "Payload bytes checkpointed in the active replica checksum scrub")
	metricScrubActiveObjects       = replicationMetric("scrub_active_objects_reviewed", "Objects checkpointed in the active replica checksum scrub")
	metricScrubNextRead            = replicationMetric("scrub_next_read_bytes", "Required batch bytes when a replica exceeds its configured scrub budget, or zero")
	metricScrubConfirmed           = replicationMetric("scrub_confirmed_mismatches", "Maximum confirmed checksum mismatches in the active or most recent completed scrub")
	metricIntegrityOpen            = replicationMetric("integrity_open_findings", "Confirmed checksum mismatches on current replica versions")
	metricIntegrityOldest          = replicationMetric("integrity_oldest_open_timestamp_seconds", "First detection time of the oldest open checksum finding, or zero")
)

func replicationMetric(name, help string, more ...string) *prometheus.Desc {
	labels := append([]string{"policy_id", "source_backend", "target_backend"}, more...)
	return prometheus.NewDesc("faas_s3_replication_"+name, help, labels, nil)
}

type replicationCollector struct {
	store Store
}

func (replicationCollector) Describe(ch chan<- *prometheus.Desc) {
	for _, desc := range []*prometheus.Desc{
		metricPolicyEnabled, metricLeaseActive, metricLeaseExpires, metricProgress, metricVerified,
		metricQueue, metricOldest, metricReadyAge, metricScanStarted, metricScanComplete,
		metricScanPages, metricScanVersions, metricCopyLatency, metricRecovery,
		metricRepairQueue, metricRepairReadyAge, metricRepairVerified, metricRepairProgress, metricRepairLatency,
		metricAuditScheduled, metricAuditActive, metricAuditDeadline, metricAuditCompleted, metricAuditReviewed, metricAuditFindings,
		metricSourceAuditCompleted, metricSourceAuditAfterBackfill, metricSourceAuditKeys,
		metricSourceAuditScheduled, metricSourceAuditDeadline,
		metricScrubCompleted, metricScrubBytes, metricScrubObjects,
		metricScrubScheduled, metricScrubDeadline, metricScrubBudget, metricScrubActive, metricScrubActiveBytes,
		metricScrubActiveObjects, metricScrubNextRead, metricScrubConfirmed, metricIntegrityOpen, metricIntegrityOldest,
	} {
		ch <- desc
	}
}

func (c replicationCollector) Collect(ch chan<- prometheus.Metric) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := c.collect(ctx, ch); err != nil {
		ch <- prometheus.NewInvalidMetric(metricPolicyEnabled, err)
	}
}

func (c replicationCollector) collect(ctx context.Context, ch chan<- prometheus.Metric) error {
	// One read-only snapshot ties queue, lease, inventory and completion
	// observations to the same database time, even while workers commit.
	tx, err := c.store.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return fmt.Errorf("begin replication metrics snapshot: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck
	q := metricsdb.New()
	policies, err := q.ReplicationMetricPolicies(ctx, tx)
	if err != nil {
		return fmt.Errorf("read replication policies: %w", err)
	}
	queue, err := q.ReplicationMetricQueue(ctx, tx)
	if err != nil {
		return fmt.Errorf("read replication queue: %w", err)
	}
	operations, err := q.ReplicationMetricOperations(ctx, tx)
	if err != nil {
		return fmt.Errorf("read replication observations: %w", err)
	}
	repairs, err := q.ReplicationRepairQueue(ctx, tx, "")
	if err != nil {
		return fmt.Errorf("read replication repair queue: %w", err)
	}
	repairOperations, err := q.ReplicationRepairMetricOperations(ctx, tx)
	if err != nil {
		return fmt.Errorf("read replication repair observations: %w", err)
	}
	audits, err := q.ReplicationMetricAudits(ctx, tx, "")
	if err != nil {
		return fmt.Errorf("read replication audit metrics: %w", err)
	}
	sourceAudits, err := q.ReplicationMetricSourceAudits(ctx, tx, "")
	if err != nil {
		return fmt.Errorf("read replication source coverage metrics: %w", err)
	}
	scrubs, err := q.ReplicationMetricScrubs(ctx, tx, "")
	if err != nil {
		return fmt.Errorf("read replication checksum scrub metrics: %w", err)
	}
	canReadIntegrity, err := q.CanReadReplicationIntegrity(ctx, tx)
	if err != nil {
		return fmt.Errorf("check replication integrity metrics access: %w", err)
	}
	var integrity []metricsdb.ReplicationMetricIntegrityRow
	if canReadIntegrity {
		integrity, err = q.ReplicationMetricIntegrity(ctx, tx, "")
		if err != nil {
			return fmt.Errorf("read replication integrity metrics: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("close replication metrics snapshot: %w", err)
	}

	policyLabels := make(map[string][]string, len(policies))
	policyQueues := make(map[string]map[queueLabels]metricsdb.ReplicationMetricQueueRow, len(policies))
	for _, p := range policies {
		policyLabels[p.PolicyID] = []string{p.PolicyID, p.SourceBackend, p.TargetBackend}
		policyQueues[p.PolicyID] = make(map[queueLabels]metricsdb.ReplicationMetricQueueRow)
	}
	for _, entry := range queue {
		if policyQueues[entry.PolicyID] != nil {
			policyQueues[entry.PolicyID][queueLabels{entry.Origin, entry.QueueState}] = entry
		}
	}
	for _, p := range policies {
		collectPolicy(ch, p, policyLabels[p.PolicyID], policyQueues[p.PolicyID])
	}
	for _, op := range operations {
		if err := collectOperation(ch, op, policyLabels[op.PolicyID]); err != nil {
			return err
		}
	}
	for _, repair := range repairs {
		collectRepairQueue(ch, repair, policyLabels[repair.PolicyID])
	}
	for _, op := range repairOperations {
		labels := append(policyLabels[op.PolicyID], op.Operation)
		if err := collectVerificationLatency(ch, metricRepairLatency, op.VerifiedCount, op.VerifiedSeconds, op.BucketBounds, op.LatencyBuckets, labels); err != nil {
			return err
		}
	}
	for _, audit := range audits {
		collectAudit(ch, audit, policyLabels[audit.PolicyID])
	}
	for _, audit := range sourceAudits {
		collectSourceAudit(ch, audit, policyLabels[audit.PolicyID])
	}
	for _, scrub := range scrubs {
		collectScrub(ch, scrub, policyLabels[scrub.PolicyID])
	}
	for _, findings := range integrity {
		labels := policyLabels[findings.PolicyID]
		ch <- prometheus.MustNewConstMetric(metricIntegrityOpen, prometheus.GaugeValue, float64(findings.OpenFindings), labels...)
		ch <- prometheus.MustNewConstMetric(metricIntegrityOldest, prometheus.GaugeValue, metricTimestamp(findings.OldestOpenAt), labels...)
	}
	return nil
}

type queueLabels struct {
	origin, state string
}

func collectPolicy(ch chan<- prometheus.Metric, p metricsdb.ReplicationMetricPoliciesRow, labels []string, queue map[queueLabels]metricsdb.ReplicationMetricQueueRow) {
	gauge := func(desc *prometheus.Desc, value float64, labelValues ...string) {
		ch <- prometheus.MustNewConstMetric(desc, prometheus.GaugeValue, value, labelValues...)
	}
	gauge(metricPolicyEnabled, metricBool(p.Enabled), labels...)
	gauge(metricLeaseActive, metricBool(p.LeaseActive), labels...)
	gauge(metricLeaseExpires, p.LeaseExpires, labels...)
	gauge(metricProgress, p.LastProgress, labels...)
	gauge(metricVerified, p.LastVerified, labels...)
	gauge(metricScanStarted, metricBool(p.BackfillStarted), labels...)
	gauge(metricScanComplete, metricBool(p.BackfillEnumerated), labels...)
	ch <- prometheus.MustNewConstMetric(metricScanPages, prometheus.CounterValue, float64(p.BackfillPages), labels...)
	ch <- prometheus.MustNewConstMetric(metricScanVersions, prometheus.CounterValue, float64(p.BackfillVersions), labels...)

	var oldestReady float64
	for _, origin := range [...]string{"live", "backfill"} {
		var oldest float64
		for _, state := range [...]string{"ready", "delayed", "key_wait", "blocked"} {
			entry := queue[queueLabels{origin, state}]
			gauge(metricQueue, float64(entry.WorkItems), append(labels, origin, state)...)
			oldest = max(oldest, entry.Oldest)
			if state == "ready" {
				oldestReady = max(oldestReady, entry.OldestDue)
			}
		}
		gauge(metricOldest, oldest, append(labels, origin)...)
	}
	gauge(metricReadyAge, oldestReady, labels...)
}

func collectRepairQueue(ch chan<- prometheus.Metric, repair metricsdb.ReplicationRepairQueueRow, labels []string) {
	gauge := func(desc *prometheus.Desc, value float64, labelValues ...string) {
		ch <- prometheus.MustNewConstMetric(desc, prometheus.GaugeValue, value, labelValues...)
	}
	gauge(metricRepairQueue, float64(repair.Ready), append(labels, "ready")...)
	gauge(metricRepairQueue, float64(repair.Delayed), append(labels, "delayed")...)
	gauge(metricRepairQueue, float64(repair.KeyWait), append(labels, "key_wait")...)
	gauge(metricRepairQueue, float64(repair.Blocked), append(labels, "blocked")...)
	gauge(metricRepairReadyAge, repair.OldestReadySeconds, labels...)
	gauge(metricRepairProgress, repair.LastProgress, labels...)

	gauge(metricRepairVerified, metricTimestamp(repair.LastVerifiedAt), labels...)
}

func collectAudit(ch chan<- prometheus.Metric, audit metricsdb.ReplicationMetricAuditsRow, labels []string) {
	gauge := func(desc *prometheus.Desc, value float64, labelValues ...string) {
		ch <- prometheus.MustNewConstMetric(desc, prometheus.GaugeValue, value, labelValues...)
	}
	gauge(metricAuditScheduled, metricBool(audit.IntervalSeconds > 0), labels...)
	gauge(metricAuditActive, metricBool(audit.Active), labels...)
	gauge(metricAuditDeadline, metricTimestamp(audit.FreshnessDeadline), labels...)
	gauge(metricAuditCompleted, metricTimestamp(audit.LastCompletedAt), labels...)
	gauge(metricAuditReviewed, float64(audit.KeysReviewed), labels...)
	gauge(metricAuditFindings, float64(audit.Missing), append(labels, "missing")...)
	gauge(metricAuditFindings, float64(audit.HeadChanged), append(labels, "head_changed")...)
	gauge(metricAuditFindings, float64(audit.Unverified), append(labels, "unverified")...)
	gauge(metricAuditFindings, float64(audit.Deferred), append(labels, "deferred")...)
}

func collectSourceAudit(ch chan<- prometheus.Metric, audit metricsdb.ReplicationMetricSourceAuditsRow, labels []string) {
	ch <- prometheus.MustNewConstMetric(metricSourceAuditCompleted, prometheus.GaugeValue, metricTimestamp(audit.CompletedAt), labels...)
	ch <- prometheus.MustNewConstMetric(metricSourceAuditAfterBackfill, prometheus.GaugeValue, metricBool(audit.AfterBackfill), labels...)
	ch <- prometheus.MustNewConstMetric(metricSourceAuditScheduled, prometheus.GaugeValue, metricBool(audit.IntervalSeconds > 0), labels...)
	ch <- prometheus.MustNewConstMetric(metricSourceAuditDeadline, prometheus.GaugeValue, metricTimestamp(audit.FreshnessDeadline), labels...)
	for _, result := range []struct {
		state string
		count int64
	}{
		{"replicated", audit.Replicated}, {"queued", audit.Queued}, {"blocked", audit.Blocked},
		{"gap", audit.Gaps}, {"deferred", audit.Deferred}, {"unverified", audit.Unverified}, {"skipped", audit.CurrentSkipped},
	} {
		ch <- prometheus.MustNewConstMetric(metricSourceAuditKeys, prometheus.GaugeValue, float64(result.count), append(labels, result.state)...)
	}
}

func collectScrub(ch chan<- prometheus.Metric, scrub metricsdb.ReplicationMetricScrubsRow, labels []string) {
	ch <- prometheus.MustNewConstMetric(metricScrubCompleted, prometheus.GaugeValue, metricTimestamp(scrub.CompletedAt), labels...)
	ch <- prometheus.MustNewConstMetric(metricScrubBytes, prometheus.GaugeValue, float64(scrub.BytesRead), labels...)
	gauge := func(desc *prometheus.Desc, value float64) {
		ch <- prometheus.MustNewConstMetric(desc, prometheus.GaugeValue, value, labels...)
	}
	gauge(metricScrubScheduled, metricBool(scrub.IntervalSeconds > 0))
	gauge(metricScrubDeadline, metricTimestamp(scrub.FreshnessDeadline))
	gauge(metricScrubBudget, float64(scrub.BatchBytes))
	gauge(metricScrubActive, metricBool(scrub.Active))
	gauge(metricScrubActiveBytes, float64(scrub.ActiveBytesRead))
	gauge(metricScrubActiveObjects, float64(scrub.ActiveObjectsReviewed))
	gauge(metricScrubNextRead, float64(scrub.NextReadBytes))
	gauge(metricScrubConfirmed, float64(scrub.ConfirmedMismatches))
	for _, result := range []struct {
		outcome string
		count   int64
	}{
		{"verified", scrub.Verified}, {"checksum_mismatch", scrub.Mismatches}, {"unverified", scrub.Unverified},
		{"deferred", scrub.Deferred}, {"unproven", scrub.Unproven},
	} {
		ch <- prometheus.MustNewConstMetric(metricScrubObjects, prometheus.GaugeValue, float64(result.count), append(labels, result.outcome)...)
	}
}

func metricTimestamp(timestamp pgtype.Timestamptz) float64 {
	if !timestamp.Valid {
		return 0
	}
	return float64(timestamp.Time.Unix()) + float64(timestamp.Time.Nanosecond())/float64(time.Second)
}

func collectOperation(ch chan<- prometheus.Metric, op metricsdb.ReplicationMetricOperationsRow, labels []string) error {
	labels = append(labels, op.Operation)
	if err := collectVerificationLatency(ch, metricCopyLatency, op.VerifiedCount, op.VerifiedSeconds, op.BucketBounds, op.LatencyBuckets, labels); err != nil {
		return err
	}
	ch <- prometheus.MustNewConstMetric(metricRecovery, prometheus.CounterValue, float64(op.RecoveryAttempts), labels...)
	return nil
}

func collectVerificationLatency(ch chan<- prometheus.Metric, metric *prometheus.Desc, count int64, seconds float64, bounds []float64, counts []int64, labels []string) error {
	if len(bounds) != len(counts) {
		return fmt.Errorf("invalid stored histogram for replication policy %s", labels[0])
	}
	buckets := make(map[float64]uint64, len(bounds))
	for i, bound := range bounds {
		buckets[bound] = uint64(counts[i])
	}
	histogram, err := prometheus.NewConstHistogram(metric, uint64(count), seconds, buckets, labels...)
	if err != nil {
		return err
	}
	ch <- histogram
	return nil
}

func metricBool(value bool) float64 {
	if value {
		return 1
	}
	return 0
}

// NewMetricsHandler exports replication metrics using PostgreSQL snapshots.
// The caller serves it on an operator-only listener.
func NewMetricsHandler(store Store) http.Handler {
	registry := prometheus.NewRegistry()
	registry.MustRegister(replicationCollector{store: store})
	mux := http.NewServeMux()
	mux.Handle("GET /metrics", promhttp.HandlerFor(registry, promhttp.HandlerOpts{
		ErrorHandling: promhttp.HTTPErrorOnError, MaxRequestsInFlight: 1,
	}))
	return mux
}
