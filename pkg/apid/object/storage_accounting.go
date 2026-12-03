package object

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/objectstorage"
	"github.com/onebox-faas/faas/pkg/state"
)

// ValidateObjectStoragePricing refuses a registry rate card other than the
// published one. apid computes month-close charges and customer estimates
// from it whether or not billing is on, so a mistyped price or currency would
// otherwise become wrong invoices with no error (ADR-1430).
func ValidateObjectStoragePricing(registry *objectstorage.Registry) error {
	if registry == nil || registry.Pricing == nil {
		return nil
	}
	if want := api.PublishedObjectStoragePricing(); *registry.Pricing != want {
		return fmt.Errorf("apid: object storage pricing is not the published rate card (currency %s, storage_millicents_per_gib_month %d, request and egress prices 0); got currency %q, storage %d, requests %d, egress %d",
			want.Currency, want.StorageMillicentsPerGiBMonth, registry.Pricing.Currency, registry.Pricing.StorageMillicentsPerGiBMonth, registry.Pricing.RequestsMillicentsPerMillion, registry.Pricing.EgressMillicentsPerGiB)
	}
	return nil
}

// ErrObjectStorageOverageUnbilled refuses a production apid that bills
// customers while object storage, which lets paid plans store past their
// included amount up to the plan ceiling, would never bill that overage.
var ErrObjectStorageOverageUnbilled = errors.New("apid: object storage is configured but its overage is not billed; set the Polar object_storage_billing_mode to live (FAAS_POLAR_OBJECT_STORAGE_BILLING_MODE=live) before billing goes live in production")

// RequireBilledObjectStorage refuses production billing whose object storage
// overage would go unbilled. Paid plans store past their included storage up
// to the plan ceiling (Pro 250 GiB against 50 included) whatever the Polar
// object_storage_billing_mode says, so with the mode off or shadow that
// storage is free. It applies only in production (FAAS_ENVIRONMENT=production),
// with a provider that can bill object storage and a registry with a backend:
// a deployment without object storage, or one that has not turned billing on,
// is unaffected (billing launch review 2026-11-10, B3).
func RequireBilledObjectStorage(provider billing.Provider, registry *objectstorage.Registry, production bool) error {
	if !production || len(registry.Backends()) == 0 {
		return nil
	}
	sink, ok := provider.(billing.ObjectStorageLineItemSink)
	if !ok {
		return nil
	}
	if policy, enabled := sink.ObjectStorageLineItemPolicy(); !enabled || policy.Mode != billing.MeterDeliveryLive {
		return ErrObjectStorageOverageUnbilled
	}
	return nil
}

func ValidateObjectStorageBillingSetup(provider billing.Provider, registry *objectstorage.Registry) error {
	sink, ok := provider.(billing.ObjectStorageLineItemSink)
	if !ok {
		return nil
	}
	_, enabled := sink.ObjectStorageLineItemPolicy()
	if !enabled {
		return nil
	}
	if registry == nil || registry.Pricing == nil {
		return errors.New("apid: object storage billing requires object-storage pricing")
	}
	// Gateway safety bills Gregale's own storage meter, so only a
	// storage-only rate card can be charged (ADR-20261024132844).
	if registry.Accounting.GatewaySafety() && !registry.Pricing.StorageOnly() {
		return errors.New("apid: gateway safety accounting bills storage only; set request and egress prices to zero")
	}
	if !registry.Pricing.Valid() {
		return errors.New("apid: object storage billing requires a valid object-storage rate card")
	}
	// Every Gregale charge is in the billing currency (ADR-1430).
	if registry.Pricing.Currency != api.BillingCurrency {
		return fmt.Errorf("apid: object storage billing requires %s pricing, got %q", api.BillingCurrency, registry.Pricing.Currency)
	}
	return nil
}

func (s *Service) AdmitObjectURL(ctx context.Context, b state.ObjectBucket, r objectstorage.SignRequest) error {
	st, ok := s.Host.Store().(state.ObjectStorageAccountingStore)
	if !ok || s.Host.ObjectStorage() == nil {
		return state.ErrObjectUsageStale
	}
	size := int64(0)
	if r.SizeBytes != nil {
		size = *r.SizeBytes
	}
	return st.AdmitObjectURL(ctx, b.AccountID, b.ID, r.Key, size, r.Method == http.MethodPut, s.Host.ObjectStorage().Accounting)
}

func (s *Service) admitObjectMultipartPartURL(ctx context.Context, b state.ObjectBucket, key string) error {
	st, ok := s.Host.Store().(state.ObjectStorageAccountingStore)
	if !ok || s.Host.ObjectStorage() == nil {
		return state.ErrObjectUsageStale
	}
	// The complete object size is reserved at session creation. Every part URL
	// still consumes the monthly authorization budget and rechecks freshness,
	// provider spend, request, and egress ceilings before a capability escapes.
	return st.AdmitObjectURL(ctx, b.AccountID, b.ID, key, 0, false, s.Host.ObjectStorage().Accounting)
}

// GetObjectBucketUploadCapacity reads the admission ledger without issuing an
// authorization or contacting the provider.
func (s *Service) GetObjectBucketUploadCapacity(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	bucket, _, ok := s.loadBucketRecord(w, r, acct)
	if !ok || !s.AuthorizeBucketData(w, r, bucket, state.ObjectBucketPermissionWrite) {
		return
	}
	store, ok := s.Host.Store().(state.ObjectBucketUploadCapacityStore)
	registry := s.Host.ObjectStorage()
	if !ok || registry == nil {
		BucketProblem(w, state.ErrObjectUsageStale)
		return
	}
	capacity, err := store.ObjectBucketUploadCapacity(r.Context(), bucket.AccountID, bucket.ID, registry.Accounting, time.Now().UTC())
	if err != nil {
		BucketProblem(w, err)
		return
	}
	httpkit.WriteJSON(w, http.StatusOK, capacity)
}

func (s *Service) GetObjectStorageUsage(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	st, ok := s.Host.Store().(state.ObjectStorageAccountingStore)
	if !ok || s.Host.ObjectStorage() == nil {
		BucketProblem(w, state.ErrObjectUsageStale)
		return
	}
	now := time.Now().UTC()
	snapshot, err := st.ObjectUsage(r.Context(), acct.ResourceOwnerID(), now)
	if err != nil {
		BucketProblem(w, err)
		return
	}
	usage := state.SummarizeObjectUsage(snapshot, s.Host.ObjectStorage().Accounting, now)
	charges, err := s.Host.ObjectStorage().ChargeForUsage(usage, api.MustLimitsFor(acct.Plan).ObjectStorage.Allowance())
	if err != nil {
		BucketProblem(w, err)
		return
	}
	out := s.ObjectStorageUsageResponse(usage, charges, snapshot.PlanLimits)
	if out.OverCeiling, err = s.OverCeilingDeletion(r.Context(), acct.ResourceOwnerID()); err != nil {
		BucketProblem(w, err)
		return
	}
	httpkit.WriteJSON(w, 200, out)
}

// ObjectStorageUsageResponse reports the account's effective policy: the
// operator safety policy tightened by its plan's ceilings (ADR-1320),
// including the storage ceiling its spend cap pays for (ADR-20261101214152).
// limits are the plan limits the usage snapshot was read with.
func (s *Service) ObjectStorageUsageResponse(usage api.ObjectStorageUsage, charges *api.ObjectStorageCharge, limits api.ObjectStoragePlanLimits) api.ObjectStorageUsageResponse {
	out := api.ObjectStorageUsageResponse{
		Usage:       usage,
		Policy:      limits.Policy(s.Host.ObjectStorage().Accounting),
		Charges:     charges,
		BillingMode: "off",
	}
	if sink, ok := s.Host.BillingProvider().(billing.ObjectStorageLineItemSink); ok {
		if policy, enabled := sink.ObjectStorageLineItemPolicy(); enabled {
			out.BillingMode = string(policy.Mode)
			effectiveFrom := policy.EffectiveFrom
			out.BillingFrom = &effectiveFrom
		}
	}
	return out
}

func (s *Service) RecordObjectStorageUsage(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if allowed, problem := s.Host.AdminAllows(acct); !allowed {
		api.WriteProblem(w, problem)
		return
	}
	var report api.ObjectStorageUsageReport
	if !decodeBucketRequest(w, r, &report) {
		return
	}
	if _, err := uuid.Parse(report.AccountID); err != nil {
		BucketProblem(w, objectstorage.ErrInvalid)
		return
	}
	if _, err := s.Host.ObjectStorage().Resolve(report.BackendID, report.BackendFingerprint); err != nil {
		BucketProblem(w, err)
		return
	}
	st, ok := s.Host.Store().(state.ObjectStorageAccountingStore)
	if !ok {
		BucketProblem(w, state.ErrObjectUsageStale)
		return
	}
	if err := st.RecordObjectUsageReport(r.Context(), report); err != nil {
		BucketProblem(w, err)
		return
	}
	s.Host.EmitAudit(r.Context(), "object_storage.usage_reported", &report.AccountID, map[string]any{"actor_id": acct.ID, "backend_id": report.BackendID, "observed_at": report.ObservedAt})
	w.WriteHeader(http.StatusNoContent)
}

// ReconcileObjectInventories refreshes due bucket inventories. Periodic
// inventory listings are platform maintenance: they never count toward the
// account's request ceiling (ADR-20261023223000).
func (s *Service) ReconcileObjectInventories(ctx context.Context, observe func(string)) error {
	_, err := s.reconcileObjectInventories(ctx, observe, nil)
	return err
}

// reconcileObjectInventories runs one sweep: up to
// ObjectStorageInventorySweepConcurrency workers each take the next due
// bucket as soon as they finish one, until nothing is due or
// ObjectStorageInventorySweepBudget has passed. Short buckets then fill the
// time the attempts already in flight take under their own timeout
// (ADR-20261110151628 §1). It reports more when work
// was still due, or a long listing advanced without finishing, so the loop
// runs the next sweep at once. page, when set, counts each provider listing
// page.
func (s *Service) reconcileObjectInventories(ctx context.Context, observe func(string), page func()) (more bool, err error) {
	st, ok := s.Host.Store().(state.ObjectStorageAccountingStore)
	if !ok || s.Host.ObjectStorage() == nil {
		return false, nil
	}
	var observeMu sync.Mutex
	var advanced bool
	report := func(outcome string) {
		observeMu.Lock()
		defer observeMu.Unlock()
		if outcome == "partial" {
			advanced = true
		}
		if observe != nil {
			observe(outcome)
		}
	}
	q := newInventoryQueue(inventoryDue(st, s.Host.ObjectStorage().Accounting.GatewaySafety()), time.Now().Add(api.ObjectStorageInventorySweepBudget))
	stop := q.run(ctx)
	defer stop()
	var wg sync.WaitGroup
	for range api.ObjectStorageInventorySweepConcurrency {
		wg.Go(func() {
			for {
				take, ok := q.next(ctx)
				if !ok {
					return
				}
				err := s.reconcileObjectInventory(ctx, st, take.bucket, report, page)
				q.done(take)
				if err != nil {
					q.fail(err)
				}
			}
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := q.failure(); err != nil {
		return false, err
	}
	observeMu.Lock()
	defer observeMu.Unlock()
	return advanced || q.pending(), nil
}

func (s *Service) reconcileObjectInventory(ctx context.Context, st state.ObjectStorageAccountingStore, b state.ObjectBucket, report func(string), page func()) error {
	native, err := s.queueNativeObjectInventory(ctx, st, b)
	if err != nil || native {
		return err
	}
	if scans, ok := st.(state.ObjectInventoryScanStore); ok {
		return s.advanceObjectInventory(ctx, st, scans, b, report, page)
	}
	token := uuid.NewString()
	if err := st.ClaimObjectInventory(ctx, b.ID, token); err != nil {
		if errors.Is(err, state.ErrConflict) {
			return nil
		}
		return err
	}
	outcome := "success"
	err = awaitObjectDeletions(ctx, st, b, api.ObjectInventoryDeletionDrain)
	if err == nil {
		err = s.scanObjectInventory(ctx, st, b, token, page)
	}
	if err != nil {
		outcome = "failed"
		releaseObjectInventory(ctx, st, b.ID, token)
		s.Host.Logger().Warn("object storage inventory failed", "bucket_id", b.ID, "backend_id", b.BackendID)
	}
	report(outcome)
	return nil
}

var errObjectDeletionsUnsettled = errors.New("object deletions did not settle before inventory")

// awaitObjectDeletions waits up to drain for deletions admitted before the
// inventory claim to settle. New deletions wait for the claim, so the listing
// starts from a settled bucket (ADR-20261025115958).
func awaitObjectDeletions(ctx context.Context, st state.ObjectStorageAccountingStore, b state.ObjectBucket, drain time.Duration) error {
	deletions, ok := st.(state.ObjectDeletionActivityStore)
	if !ok {
		return nil
	}
	deadline := time.Now().Add(drain)
	for {
		active, err := deletions.HasActiveObjectDeletion(ctx, b.AccountID, b.AppID, b.ID)
		if err != nil || !active {
			return err
		}
		if !time.Now().Before(deadline) {
			return errObjectDeletionsUnsettled
		}
		timer := time.NewTimer(api.ObjectDeletionAdmissionMaxPoll)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// releaseObjectInventory gives up a claim that will not publish, so
// deletions waiting for it continue at once.
func releaseObjectInventory(ctx context.Context, st state.ObjectStorageAccountingStore, bucket, token string) {
	releaser, ok := st.(state.ObjectInventoryReleaser)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = releaser.ReleaseObjectInventory(ctx, bucket, token)
}

// ScanObjectInventory lists one claimed bucket and publishes its inventory.
// The listing is maintenance and is not charged to the account's requests.
func (s *Service) ScanObjectInventory(ctx context.Context, st state.ObjectStorageAccountingStore, b state.ObjectBucket, token string) error {
	return s.scanObjectInventory(ctx, st, b, token, nil)
}

func (s *Service) scanObjectInventory(ctx context.Context, st state.ObjectStorageAccountingStore, b state.ObjectBucket, token string, page func()) error {
	ctx, cancel := context.WithTimeout(ctx, api.ObjectCapacityInventoryTimeout)
	defer cancel()
	backend, err := s.Host.ObjectStorage().Resolve(b.BackendID, b.BackendFingerprint)
	if err != nil {
		return err
	}
	var record func(context.Context) error
	if page != nil {
		record = func(context.Context) error { page(); return nil }
	}
	bytes, objects, err := completeBucketInventory(ctx, backend.Provider, b.PhysicalName, record)
	if err != nil {
		return err
	}
	return st.FinishObjectInventory(ctx, b.ID, token, bytes, objects)
}

// completeBucketInventory lists a whole bucket in one attempt: from an owned
// node's usage counters when it has them, otherwise by listing.
func completeBucketInventory(ctx context.Context, p objectstorage.Provider, physical string, record func(context.Context) error) (bytes, objects int64, err error) {
	bytes, objects, counters, err := objectstorage.CompleteOwnedUsageCounters(ctx, p, physical, record)
	if !counters {
		bytes, objects, err = CompleteObjectInventory(ctx, p, physical, record)
	}
	return bytes, objects, err
}

func (s *Service) inventoryRequestRecorder(b state.ObjectBucket) func(context.Context) error {
	return func(ctx context.Context) error {
		metrics, ok := s.Host.Store().(state.ObjectStorageProviderUsageStore)
		if !ok {
			if s.Host.ObjectStorage().Accounting.GatewaySafety() {
				return state.ErrObjectUsageStale
			}
			return nil
		}
		return metrics.RecordObjectStorageProviderRequest(ctx, b.ID, time.Now().UTC())
	}
}

// Customer dispatch reserves gateway request usage atomically. Recovery uses
// inventoryRequestRecorder instead so ceilings cannot strand accepted work.
func (s *Service) CustomerObjectRequestRecorder(b state.ObjectBucket) func(context.Context) error {
	if !s.Host.ObjectStorage().Accounting.GatewaySafety() {
		metrics, _ := s.Host.Store().(state.ObjectStorageProviderUsageStore)
		return objectstorage.VersioningRequestRecorder(metrics, b.ID)
	}
	return func(ctx context.Context) error {
		metrics, ok := s.Host.Store().(state.ObjectStorageGatewayRequestStore)
		if !ok {
			return state.ErrObjectUsageStale
		}
		return metrics.ReserveObjectStorageGatewayRequest(ctx, b.ID, time.Now().UTC(), s.Host.ObjectStorage().Accounting)
	}
}

// RunObjectStorageAccounting runs the inventory sweep and the billing steps
// on separate loops. Gateway admission needs a bucket inventory no older than
// 900 s, so the sweep must never wait behind usage import, month close or
// progress delivery: a hung billing step used to stop every bucket's reads and
// writes once its inventory aged out.
func (s *Service) RunObjectStorageAccounting(ctx context.Context) {
	counter := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "faas_object_storage_inventory_scans_total", Help: "Object storage inventory attempts: success publishes, partial records progress of a listing that continues (ADR-20261030100835), failed does neither or keeps the pages listed before the failure."}, []string{"outcome"})
	pages := prometheus.NewCounter(prometheus.CounterOpts{Name: "faas_object_storage_inventory_provider_requests_total", Help: "Provider listing requests made by periodic inventory scans; platform maintenance, not charged to accounts."})
	swept := prometheus.NewGauge(prometheus.GaugeOpts{Name: "faas_object_storage_inventory_sweep_last_success_timestamp_seconds", Help: "Unix time of apid's last inventory sweep that completed without error; a stopped sweep shows as a growing age."})
	accruals := prometheus.NewCounterVec(prometheus.CounterOpts{Name: "faas_object_storage_gateway_storage_accruals_total", Help: "Gateway-metered stored byte-hour accruals (ADR-20261024132844)."}, []string{"outcome"})
	placement := newPlacementMetrics()
	backlog := newInventoryBacklogMetrics()
	drift := newInventoryDriftCounter()
	s.inventoryDrift.Store(drift)
	if s.Host.Ops() != nil {
		s.Host.Ops().Registry().MustRegister(counter, pages, swept, accruals, drift)
		s.Host.Ops().Registry().MustRegister(placement.collectors()...)
		s.Host.Ops().Registry().MustRegister(backlog.collectors()...)
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		s.runObjectInventorySweeps(ctx, func(outcome string) { counter.WithLabelValues(outcome).Inc() }, pages.Inc, func(at time.Time) {
			swept.Set(float64(at.Unix()))
			s.observeInventoryBacklog(ctx, backlog)
		})
	}()
	s.runObjectStorageBilling(ctx, accruals, placement)
	wg.Wait()
}

// runObjectInventorySweeps refreshes due bucket inventories every minute, or
// at once when bucket creation wakes it. A sweep that left work due is
// followed by the next one immediately (ADR-20261110151628 §1).
func (s *Service) runObjectInventorySweeps(ctx context.Context, observe func(string), page func(), succeeded func(time.Time)) {
	s.runInventorySweepLoop(ctx, func(ctx context.Context) (bool, error) {
		return s.reconcileObjectInventories(ctx, observe, page)
	}, succeeded)
}

func (s *Service) runInventorySweepLoop(ctx context.Context, sweep func(context.Context) (bool, error), succeeded func(time.Time)) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		more, err := sweep(ctx)
		if err != nil {
			if ctx.Err() == nil {
				s.Host.Logger().Warn("object storage inventory sweep failed")
			}
		} else {
			succeeded(time.Now())
		}
		if ctx.Err() != nil {
			return
		}
		if more && err == nil {
			continue
		}
		ticker.Reset(time.Minute)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.InventoryWake:
		}
	}
}

// runObjectStorageBilling runs usage import, gateway storage accrual, month
// close and progress delivery. Each step is bounded, so one slow account or
// provider call delays only the next billing tick.
func (s *Service) runObjectStorageBilling(ctx context.Context, accruals *prometheus.CounterVec, placement placementMetrics) {
	var finalizedPeriod, finalizeRetryAt, estimatedAt, progressAt, overCeilingAt time.Time
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		if now := time.Now().UTC(); now.Sub(estimatedAt) >= api.FinancialObjectStorageEstimateInterval {
			if err := s.RecordObjectStorageEstimates(ctx, now); err != nil && ctx.Err() == nil {
				s.Host.Logger().Warn("object storage budget estimates failed", "err", err)
			}
			estimatedAt = now
		}
		if now := time.Now().UTC(); now.Sub(overCeilingAt) >= api.ObjectStorageOverCeilingSweepInterval {
			stepCtx, cancel := context.WithTimeout(ctx, api.ObjectStorageBillingStepTimeout)
			sweep, err := s.SweepObjectStorageOverCeiling(stepCtx, now)
			cancel()
			if err != nil && ctx.Err() == nil {
				s.Host.Logger().Warn("object storage over-ceiling sweep failed", "err", err)
			} else if sweep.Over > 0 || sweep.Cleared > 0 {
				s.Host.Logger().Info("object storage over-ceiling sweep", "over", sweep.Over, "started", sweep.Started, "cleared", sweep.Cleared, "due", sweep.Due, "stale", sweep.Stale)
			}
			overCeilingAt = now
		}
		if s.Host.ObjectStorage() != nil {
			st, ok := s.Host.Store().(state.ObjectStorageAccountingStore)
			if ok {
				importCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
				err := s.Host.ObjectStorage().ImportUsageReports(importCtx, func(r api.ObjectStorageUsageReport) error { return st.RecordObjectUsageReport(importCtx, r) })
				cancel()
				if err != nil && ctx.Err() == nil {
					s.Host.Logger().Warn("object storage provider usage import failed")
				}
			}
		}
		if outcome := s.AccrueGatewayStorage(ctx); outcome != "" {
			accruals.WithLabelValues(outcome).Inc()
		}
		if err := s.observePlacement(ctx, placement); err != nil && ctx.Err() == nil {
			s.Host.Logger().Warn("object storage placement counts failed", "err", err)
		}
		if s.Host.ObjectStorage() != nil && s.Host.ObjectStorage().Pricing != nil {
			now := time.Now().UTC()
			period := state.ObjectStoragePeriod(now).AddDate(0, -1, 0)
			if !period.Equal(finalizedPeriod) && !now.Before(finalizeRetryAt) {
				stepCtx, cancel := context.WithTimeout(ctx, api.ObjectStorageBillingStepTimeout)
				records, err := s.finalizeObjectStorageBilling(stepCtx, *s.Host.ObjectStorage().Pricing, period, now)
				cancel()
				if err != nil {
					finalizeRetryAt = now.Add(api.ObjectStorageFinalizeRetry)
					if ctx.Err() == nil {
						s.Host.Logger().Warn("object storage billing finalization failed", "period", period.Format("2006-01"), "retry_at", finalizeRetryAt, "err", err)
					}
				} else {
					finalizedPeriod = period
					s.Host.Logger().Info("object storage billing period finalized", "period", period.Format("2006-01"), "accounts", len(records))
				}
			}
			if now.Sub(progressAt) >= api.ObjectStorageProgressSweepInterval {
				stepCtx, cancel := context.WithTimeout(ctx, api.ObjectStorageBillingStepTimeout)
				stepped, err := s.deliverObjectStorageProgress(stepCtx, *s.Host.ObjectStorage().Pricing, now)
				cancel()
				if err != nil {
					if ctx.Err() == nil {
						s.Host.Logger().Warn("object storage billing progress failed", "accounts", stepped, "err", err)
					}
				} else if stepped > 0 {
					s.Host.Logger().Info("object storage billing progress delivered", "accounts", stepped)
				}
				progressAt = now
			}
		}
		ticker.Reset(time.Minute)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// AccrueGatewayStorage meters stored bytes under gateway-safety accounting,
// where no provider usage report exists (ADR-20261024132844). It runs on the
// billing loop before month close, and returns "success",
// "failed", or "" when it does not apply.
func (s *Service) AccrueGatewayStorage(ctx context.Context) string {
	registry := s.Host.ObjectStorage()
	if registry == nil || !registry.Accounting.GatewaySafety() {
		return ""
	}
	st, ok := s.Host.Store().(state.ObjectStorageGatewayStorageStore)
	if !ok {
		return ""
	}
	accrueCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	if err := st.AccrueObjectStorageGatewayStorage(accrueCtx); err != nil {
		if ctx.Err() == nil {
			s.Host.Logger().Warn("object storage gateway storage accrual failed", "err", err)
		}
		return "failed"
	}
	return "success"
}

// finalizeObjectStorageBilling is the daemon-side month-close boundary. The
// generic accounting store owns durable idempotency; the optional sink is the
// only place that knows how to turn a finalized record into a provider invoice
// line item. A nil sink is valid during the opt-in preview and still records
// the immutable internal ledger.
func (s *Service) finalizeObjectStorageBilling(ctx context.Context, pricing api.ObjectStoragePricing, periodStart, now time.Time) ([]state.ObjectStorageBillingRecord, error) {
	runner, ok := s.Host.Store().(interface {
		state.ObjectStorageBillingStore
		billing.ObjectStorageAccountSource
	})
	if !ok {
		return nil, errors.New("object storage billing store is unavailable")
	}
	var sink billing.ObjectStorageLineItemSink
	if candidate, ok := s.Host.BillingProvider().(billing.ObjectStorageLineItemSink); ok {
		sink = candidate
	}
	return billing.FinalizeObjectStoragePeriods(ctx, storageBillingAccounts{store: runner}, runner, pricing, periodStart, now, sink)
}

// deliverObjectStorageProgress bills the open month's object storage in daily
// steps, so a subscription that ends mid-month is billed for its storage up
// to its last step (ADR-20261027093220). It does nothing while the sink is
// off.
func (s *Service) deliverObjectStorageProgress(ctx context.Context, pricing api.ObjectStoragePricing, now time.Time) (int, error) {
	sink, ok := s.Host.BillingProvider().(billing.ObjectStorageLineItemSink)
	if !ok {
		return 0, nil
	}
	runner, ok := s.Host.Store().(interface {
		state.ObjectStorageBillingStore
		billing.ObjectStorageAccountSource
	})
	if !ok {
		return 0, errors.New("object storage billing store is unavailable")
	}
	return billing.DeliverObjectStorageProgress(ctx, storageBillingAccounts{store: runner}, runner, pricing, now, sink)
}
