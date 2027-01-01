package apidserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/managedpg"
	managedpostgresapi "github.com/onebox-faas/faas/pkg/apid/managedpostgres"
	"github.com/onebox-faas/faas/pkg/apid/postgresaccess"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/redact"
	"github.com/onebox-faas/faas/pkg/state"
)

func managedPostgresProblem(w http.ResponseWriter, err error) {
	if problem := managedpg.LimitProblem(err); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if managedpostgresapi.WriteCapacityProblem(w, err) {
		return
	}
	status, code, title := http.StatusInternalServerError, "managed_postgres_error", "Managed PostgreSQL error"
	detail := err.Error()
	switch {
	case errors.Is(err, managedpostgres.ErrProvisioningClosed):
		status, code, title, detail = http.StatusServiceUnavailable, "managed_postgres_provisioning_not_enabled", "Managed PostgreSQL provisioning is closed", managedpostgres.ProvisioningClosedDetail
	case errors.Is(err, managedpostgres.ErrFleetFreePaused):
		status, code, title, detail = http.StatusServiceUnavailable, "managed_postgres_new_databases_paused", "New managed PostgreSQL databases are paused", managedpostgres.FleetFreePausedDetail
	case errors.Is(err, managedpostgres.ErrFleetPaused):
		status, code, title, detail = http.StatusServiceUnavailable, "managed_postgres_new_databases_paused", "New managed PostgreSQL databases are paused", managedpostgres.FleetPausedDetail
	case errors.Is(err, managedpostgres.ErrUnavailable):
		status, code, title, detail = http.StatusServiceUnavailable, "managed_postgres_unavailable", "Managed PostgreSQL unavailable", managedpostgres.UnavailableDetail
	case errors.Is(err, managedpostgres.ErrNotFound):
		status, code, title = http.StatusNotFound, "managed_postgres_not_found", "Managed PostgreSQL resource not found"
	case errors.Is(err, managedpostgres.ErrRestoreDrillQueueFull):
		status, code, title = http.StatusConflict, "restore_drill_queue_full", "Restore drill queue is full"
	case errors.Is(err, managedpostgres.ErrConflict):
		status, code, title = http.StatusConflict, "managed_postgres_conflict", "Managed PostgreSQL resource conflict"
	case errors.Is(err, managedpostgres.ErrInvalid):
		status, code, title = http.StatusBadRequest, "managed_postgres_invalid", "Invalid managed PostgreSQL request"
	case errors.Is(err, managedpostgres.ErrUnsupported):
		status, code, title = http.StatusUnprocessableEntity, "managed_postgres_unsupported", "Managed PostgreSQL feature unsupported"
	case errors.Is(err, managedpostgres.ErrQuotaExceeded):
		status, code, title = managedpostgres.QuotaProblem(err)
	case errors.Is(err, managedpostgres.ErrUsageStale):
		status, code, title, detail = http.StatusServiceUnavailable, "managed_postgres_usage_stale", "Managed PostgreSQL usage is stale", managedpostgres.UsageStaleDetail
	}
	if status >= 500 {
		// The customer sees a generic detail, so the cause must reach the
		// log: a branch create answered "temporarily unavailable" yet
		// succeeded, and a restore failed generically, with no trace in
		// apid's log (Hunt 33 H33-57). Provider errors carry no credentials;
		// redact anyway.
		cause, _ := redact.New(4096).Apply(err.Error())
		slog.Default().Warn("managed postgres request failed", "status", status, "code", code, "err", cause)
	}
	if status >= 500 && !errors.Is(err, managedpostgres.ErrUsageStale) && !errors.Is(err, managedpostgres.ErrUnavailable) {
		detail = "The managed PostgreSQL operation could not be completed."
	}
	problem := api.NewProblem(status, code, title, detail)
	if errors.Is(err, managedpostgres.ErrUnavailable) {
		problem = problem.WithDocs("https://gregale.dev/docs/managed-postgres")
	}
	// Without a server hint the CLI fell back to its generic 403 advice to
	// check credentials, which cannot help with a plan entitlement or quota.
	switch {
	case errors.Is(err, managedpostgres.ErrProvisioningClosed):
		// Without a hint the CLI's *_not_enabled fallback said "ask its
		// operator to enable it", beside a detail saying "retry later or
		// contact support" (prod hunt 2026-11-21).
		problem = problem.WithHint("Existing databases keep working. Provisioning is opened per account; contact support to ask for it, and `gregale postgres capabilities` shows provisioning_enabled once it is open.")
	case errors.Is(err, managedpostgres.ErrNotInPlan):
		problem = problem.WithHint("Choose what your plan includes (gregale postgres capabilities) or upgrade the plan.").WithDocs("https://gregale.dev/docs/plans")
	case errors.Is(err, managedpostgres.ErrBranchLimit):
		problem = problem.WithHint("Delete a branch (gregale postgres branch delete), wait for one to expire, or upgrade the plan.").WithDocs("https://gregale.dev/docs/postgres#branches")
	case errors.Is(err, managedpostgres.ErrUsageLimitReached):
		problem = problem.WithHint(managedpostgres.UsageLimitHint).WithDocs("https://gregale.dev/docs/managed-postgres")
	case errors.Is(err, managedpostgres.ErrQuotaExceeded):
		problem = problem.WithHint("Delete a database you no longer need or upgrade the plan.").WithDocs("https://gregale.dev/docs/plans")
	}
	api.WriteProblem(w, problem)
}

func managedPostgresNotConfiguredProblem(w http.ResponseWriter) {
	api.WriteProblem(w, api.NewProblem(
		http.StatusServiceUnavailable,
		"managed_postgres_unavailable",
		"Managed PostgreSQL unavailable",
		"Managed PostgreSQL is not configured for this environment. The platform operator must configure a provider before this command can be used.",
	).WithDocs("https://gregale.dev/docs/managed-postgres"))
}

// managedPostgresNotInPlan reports whether the owner's plan includes no
// managed PostgreSQL: Free (ADR-20261110184700), or an unknown plan. Every
// create path checks it: the create route, Compose and dev databases here,
// and the service's admission for the rest, restores and pipeline mirrors
// included (bug hunt 33 H1).
func managedPostgresNotInPlan(plan api.Plan) bool {
	return !api.ManagedPostgresIncluded(plan)
}

func managedPostgresPlanDenied(w http.ResponseWriter, owner state.Account, detail string) {
	problem := managedPostgresPlanProblem(owner.Plan, detail)
	if managedPostgresNotInPlan(owner.Plan) {
		problem = problem.WithPlanUpgrade(owner.Plan, func(next api.Limits) bool { return api.ManagedPostgresIncluded(next.Plan) })
	}
	api.WriteProblem(w, owner.NamePlanOwner(problem))
}

// managedPostgresSpecDenied refuses a database the plan includes but not at
// this size, and offers the lowest plan whose allowance fits it.
func managedPostgresSpecDenied(w http.ResponseWriter, owner state.Account, detail string, fits func(api.ManagedPostgresPlanLimits) bool) {
	api.WriteProblem(w, owner.NamePlanOwner(managedPostgresPlanProblem(owner.Plan, detail).WithPlanUpgrade(owner.Plan, func(next api.Limits) bool {
		limits, ok := api.ManagedPostgresLimitsFor(next.Plan)
		return ok && api.ManagedPostgresIncluded(next.Plan) && fits(limits)
	})))
}

func managedPostgresPlanProblem(plan api.Plan, detail string) *api.Problem {
	return api.NewProblem(http.StatusForbidden, "managed_postgres_not_in_plan", "Managed PostgreSQL is not included in this plan", fmt.Sprintf("plan %q: %s", plan, detail))
}

// managedPostgresSpecFits reports whether a plan's allowance holds spec.
func managedPostgresSpecFits(spec managedpostgres.Spec) func(api.ManagedPostgresPlanLimits) bool {
	return func(limits api.ManagedPostgresPlanLimits) bool { return managedPostgresSpecWithinPlan(limits, spec) }
}

// managedPostgresSpecWithinPlan is the plan check a restore or an undelete
// makes of an existing database's spec, after a downgrade among others.
func managedPostgresSpecWithinPlan(limits api.ManagedPostgresPlanLimits, spec managedpostgres.Spec) bool {
	return managedPostgresPlanAllows(limits, spec) && (spec.ScaleToZero || limits.AlwaysOnAllowed) &&
		spec.StorageLimitBytes <= limits.StorageLimitBytes && spec.RestoreWindowSeconds <= limits.RestoreWindowSeconds
}

func managedPostgresPlanAllows(limits api.ManagedPostgresPlanLimits, spec managedpostgres.Spec) bool {
	return managedpg.PlanAllowsClass(limits, spec.Class)
}

// decodeManagedPostgresCreate reads a create request. Placement is the
// operator's choice: a create without a region lands in the platform
// default, as dev sessions and manifests do.
func (s *server) decodeManagedPostgresCreate(w http.ResponseWriter, r *http.Request) (api.CreateManagedPostgresDatabaseRequest, bool) {
	var req api.CreateManagedPostgresDatabaseRequest
	if err := decodeJSON(r, &req); err != nil {
		managedPostgresProblem(w, managedpostgres.ErrInvalid)
		return req, false
	}
	if strings.TrimSpace(req.Region) == "" {
		req.Region = s.managedPostgres.DefaultRegion()
	}
	return req, true
}

func managedPostgresSpecFromRequest(req api.CreateManagedPostgresDatabaseRequest, limits api.ManagedPostgresPlanLimits) (managedpostgres.Spec, error) {
	class := managedpostgres.ServiceClass(req.ServiceClass)
	if class == "" {
		class = managedpostgres.ClassDevelopment
	}
	availability := managedpostgres.Availability(req.Availability)
	if availability == "" {
		availability = managedpostgres.AvailabilitySingleZone
	}
	scaleToZero := true
	if req.ScaleToZero != nil {
		scaleToZero = *req.ScaleToZero
	}
	if !scaleToZero && !limits.AlwaysOnAllowed {
		return managedpostgres.Spec{}, managedpostgres.ErrNotInPlan
	}
	storage := req.StorageLimitBytes
	if storage == 0 {
		storage = limits.StorageLimitBytes
	}
	restoreWindow := req.RestoreWindowSeconds
	if restoreWindow == 0 {
		restoreWindow = limits.RestoreWindowSeconds
	}
	spec := managedpostgres.Spec{Region: req.Region, PostgresMajor: req.PostgresMajor, Class: class, Availability: availability, ScaleToZero: scaleToZero, StorageLimitBytes: storage, RestoreWindowSeconds: restoreWindow}
	if spec.PostgresMajor == 0 {
		spec.PostgresMajor = api.ManagedPostgresDefaultMajor
	}
	// Name the entitlement that refused the request; a bare "quota exceeded"
	// read like usage and sent customers to check credentials (hunt #10).
	switch {
	case !managedPostgresPlanAllows(limits, spec):
		return managedpostgres.Spec{}, managedpostgres.ErrNotInPlan
	case storage > limits.StorageLimitBytes:
		return managedpostgres.Spec{}, fmt.Errorf("%w: storage limit %d bytes is over the plan's %d", managedpostgres.ErrQuotaExceeded, storage, limits.StorageLimitBytes)
	case restoreWindow > limits.RestoreWindowSeconds:
		return managedpostgres.Spec{}, fmt.Errorf("%w: restore window %d s is over the plan's %d s", managedpostgres.ErrQuotaExceeded, restoreWindow, limits.RestoreWindowSeconds)
	}
	if err := spec.Validate(); err != nil {
		return managedpostgres.Spec{}, err
	}
	return spec, nil
}

func managedPostgresView(database managedpostgres.Database) api.ManagedPostgresDatabase {
	out := api.ManagedPostgresDatabase{
		ID: database.ID, Name: database.Name, Region: database.Spec.Region, PostgresMajor: database.Spec.PostgresMajor,
		ServiceClass: string(database.Spec.Class), Availability: string(database.Spec.Availability), ScaleToZero: database.Spec.ScaleToZero,
		StorageLimitBytes: database.Spec.StorageLimitBytes, RestoreWindowSeconds: database.Spec.RestoreWindowSeconds,
		RestoreSourceDatabaseID: database.RestoreSourceDatabaseID, MaskedBranch: database.IsMaskedBranch(), State: string(database.State), LastErrorCode: database.LastErrorCode,
		CreatedAt: database.CreatedAt.UTC().Format(time.RFC3339Nano), UpdatedAt: database.UpdatedAt.UTC().Format(time.RFC3339Nano),
	}
	if !database.RestorePointInTime.IsZero() {
		out.RestorePointInTime = database.RestorePointInTime.UTC().Format(time.RFC3339Nano)
	}
	if database.Health != nil {
		out.Health = managedPostgresHealthView(*database.Health)
	}
	if database.DeletedAt != nil {
		out.DeletedAt = database.DeletedAt.UTC().Format(time.RFC3339Nano)
	}
	if managedPostgresDeleteScheduled(database) {
		out.RestorableUntil = database.PurgeAfter.UTC().Format(time.RFC3339Nano)
	}
	if !database.ExpiresAt.IsZero() && database.State != managedpostgres.StateDeleted {
		out.ExpiresAt = database.ExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	if !database.RestoreSlotUntil.IsZero() && database.State != managedpostgres.StateDeleted {
		out.RestoreSlotUntil = database.RestoreSlotUntil.UTC().Format(time.RFC3339Nano)
	}
	if earliest, latest, ok := database.RestoreRange(time.Now().UTC()); ok {
		out.RestoreRange = &api.ManagedPostgresRestoreRange{Earliest: earliest.UTC().Format(time.RFC3339Nano), Latest: latest.UTC().Format(time.RFC3339Nano)}
	}
	if database.Previews != "" && database.Previews != managedpostgres.PreviewsOff {
		out.Previews = string(database.Previews)
	}
	if !database.Preview.IsZero() {
		out.Preview = &api.ManagedPostgresPreviewOwner{SourceDatabaseID: database.Preview.SourceDatabaseID, PRNumber: database.Preview.PRNumber}
	}
	return out
}

// recordManagedPostgresRestoreSlotExpired audits a copy whose delete the
// restore slot sweep scheduled (ADR-20261031123259); the system, not the
// customer, deleted it.
func (s *server) recordManagedPostgresRestoreSlotExpired(ctx context.Context, database managedpostgres.Database) {
	if s.audit == nil {
		return
	}
	accountID := database.AccountID
	s.audit.Emit(ctx, "managed_postgres.database.restore_slot_expired", &accountID, map[string]any{
		"database_id": database.ID, "source_database_id": database.RestoreSourceDatabaseID,
		"restorable_until": database.PurgeAfter.UTC().Format(time.RFC3339Nano),
	})
}

// recordManagedPostgresBranchExpired records a branch whose purge started
// because its TTL ended (ADR-20261106103654).
func (s *server) recordManagedPostgresBranchExpired(ctx context.Context, database managedpostgres.Database) {
	if s.audit == nil {
		return
	}
	accountID := database.AccountID
	s.audit.Emit(ctx, "managed_postgres.database.expired", &accountID, map[string]any{
		"database_id": database.ID, "source_database_id": database.RestoreSourceDatabaseID,
		"expires_at": database.ExpiresAt.UTC().Format(time.RFC3339Nano), "state": database.State,
	})
}

// managedPostgresDeleteScheduled reports a customer delete still in its undo
// window (ADR-20261029174950); a purge clears PurgeAfter.
func managedPostgresDeleteScheduled(database managedpostgres.Database) bool {
	return database.State == managedpostgres.StateDeleting && !database.PurgeAfter.IsZero()
}

func managedPostgresBindingView(binding managedpostgres.Binding) api.ManagedPostgresBinding {
	return api.ManagedPostgresBinding{ID: binding.ID, DatabaseID: binding.DatabaseID, AppID: binding.AppID, Scope: binding.Scope, EnvironmentKey: binding.EnvironmentKey, Access: string(binding.Access), CredentialGeneration: binding.CredentialGeneration, RotationPending: binding.RotationPreviousGeneration > 0, State: string(binding.State), LastErrorCode: binding.LastErrorCode, CreatedAt: binding.CreatedAt.UTC().Format(time.RFC3339Nano), UpdatedAt: binding.UpdatedAt.UTC().Format(time.RFC3339Nano)}
}

func (s *server) listManagedPostgresDatabases(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if s.managedPostgres == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	databases, err := s.managedPostgres.List(r.Context(), acct.ID)
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	ids := make([]string, len(databases))
	for i, database := range databases {
		ids[i] = database.ID
	}
	filter, problem := s.listLabels(r, acct, state.LabelKindDatabase, ids)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	excess := s.managedPostgresPlanExcess(r.Context(), acct, databases)
	in, holdOK := s.managedPostgresHoldInputsOrLog(r.Context(), acct)
	timeouts := s.managedPostgresSuspendTimeoutsOrLog(r.Context(), databases)
	wakeWithApp := s.managedPostgresWakeWithAppOrLog(r.Context(), databases)
	items := make([]api.ManagedPostgresDatabase, 0, len(databases))
	for _, database := range databases {
		if filter.keep(database.ID) {
			view := managedPostgresView(database)
			view.Labels = filter.labelsOf(database.ID)
			view.PlanExcess = excess[database.ID]
			s.withManagedPostgresHold(&view, database, in, holdOK)
			managedpg.ApplySuspendTimeout(&view, timeouts)
			managedpg.ApplyWakeWithApp(&view, wakeWithApp)
			items = append(items, view)
		}
	}
	writeJSON(w, http.StatusOK, api.ManagedPostgresDatabaseList{Items: items})
}

// managedPostgresUsageView projects the internal normalized usage summary to
// the customer-safe API shape. In particular, it never serializes policy
// rates, provider cost, backend IDs, or credential material.
func managedPostgresUsageView(summary managedpostgres.UsageSummary, limits api.ManagedPostgresPlanLimits, capMode, historyMode managedpostgres.CapEnforcementMode, overage bool) api.ManagedPostgresUsageResponse {
	storageLimit := managedPostgresUsageCeilings(limits, false).MaxMonthlyStorageByteSeconds
	remaining := int64(0)
	if storageLimit > summary.Snapshot.StorageByteSeconds {
		remaining = storageLimit - summary.Snapshot.StorageByteSeconds
	}
	state := "disabled"
	if summary.PolicyEnabled {
		switch {
		case !summary.Fresh:
			state = "stale"
		case summary.Exceeded:
			state = "reached"
		default:
			state = "healthy"
		}
	}
	view := api.ManagedPostgresUsageResponse{
		PeriodStart: summary.Snapshot.PeriodStart, PolicyEnabled: summary.PolicyEnabled,
		Fresh: summary.Fresh, GuardrailState: state,
		ReadyDatabases: summary.Snapshot.ReadyDatabases, DatabaseLimit: summary.EnforcedDatabaseLimit(limits.DatabasesMax),
		StorageLimitBytes:       limits.StorageLimitBytes,
		ComputeUnitSeconds:      summary.Snapshot.ComputeUnitSeconds,
		StorageByteSeconds:      summary.Snapshot.StorageByteSeconds,
		StorageByteSecondsLimit: storageLimit, StorageByteSecondsRemaining: remaining,
		HistoryByteSeconds: summary.Snapshot.HistoryByteSeconds, EgressBytes: summary.Snapshot.EgressBytes,
		SnapshotByteSeconds:  summary.Snapshot.SnapshotByteSeconds,
		IncludedHistoryBytes: api.ManagedPostgresIncludedHistoryBytes(limits.StorageLimitBytes),
		HistoryState:         managedPostgresHistoryState(summary.Snapshot, limits, historyMode, overage),
	}
	if limits.MonthlyComputeUnitSeconds > 0 {
		view.ComputeAllowanceUnitSeconds = limits.MonthlyComputeUnitSeconds
		if summary.PolicyEnabled {
			view.ComputeCeilingUnitSeconds = summary.EffectivePolicy.MaxMonthlyComputeUnitSeconds
		}
		view.OverageEnabled = overage
		view.ComputeCapState = managedPostgresComputeCapState(summary, view.ComputeAllowanceUnitSeconds, view.ComputeCeilingUnitSeconds, capMode, overage)
	}
	if !summary.Snapshot.LastObservedAt.IsZero() {
		observed := summary.Snapshot.LastObservedAt.UTC()
		view.ObservedAt = &observed
	}
	return view
}

// managedPostgresHistoryState (ADR-20261123062111 D2) is judged from the
// ledger the history pass reads, and reported only while the pass is on, so
// shadow mode never tells a customer their restore window shrank.
func managedPostgresHistoryState(snapshot managedpostgres.UsageSnapshot, limits api.ManagedPostgresPlanLimits, mode managedpostgres.CapEnforcementMode, overage bool) string {
	switch {
	case mode != managedpostgres.CapEnforcementOn || managedpostgres.HistoryLimitByteSeconds(limits.StorageLimitBytes) <= 0:
		return ""
	case managedpostgres.HistoryLimited(snapshot, limits.StorageLimitBytes, overage):
		return "limited"
	default:
		return "normal"
	}
}

// managedPostgresComputeCapState (ADR-20261025094915 decision 8). Suspension
// is reported only while caps are enforced, so shadow mode never tells a
// customer a running database is stopped; it is judged from the ledger, which
// can trail the provider by up to two hours.
func managedPostgresComputeCapState(summary managedpostgres.UsageSummary, allowance, ceiling int64, capMode managedpostgres.CapEnforcementMode, overage bool) string {
	used := summary.Snapshot.ComputeUnitSeconds
	switch {
	case capMode == managedpostgres.CapEnforcementOn && ceiling > 0 && used >= ceiling:
		return api.ManagedPostgresComputeCapSuspended
	case overage && used >= allowance:
		return api.ManagedPostgresComputeCapOverage
	case used >= allowance-allowance/5:
		return api.ManagedPostgresComputeCapWarning
	default:
		return api.ManagedPostgresComputeCapHealthy
	}
}

// managedPostgresUsageFor reads subject's usage with the ceilings its overage
// choice implies.
func (s *server) managedPostgresUsageFor(ctx context.Context, account state.Account, subject string, limits api.ManagedPostgresPlanLimits) (managedpostgres.UsageSummary, bool, error) {
	overage, err := s.managedPostgresOverageOn(ctx, account, subject)
	if err != nil {
		return managedpostgres.UsageSummary{}, false, err
	}
	summary, err := s.managedPostgres.UsageSummary(ctx, subject, time.Now().UTC(), managedPostgresUsageCeilings(limits, overage))
	return summary, overage, err
}

func (s *server) getManagedPostgresUsage(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if s.managedPostgres == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	limits, ok := api.ManagedPostgresLimitsFor(acct.Plan)
	if !ok {
		managedPostgresPlanDenied(w, acct, "managed PostgreSQL usage is not available for this plan")
		return
	}
	subject := acct.ResourceOwnerID()
	summary, overage, err := s.managedPostgresUsageFor(r.Context(), acct, subject, limits)
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	view := managedPostgresUsageView(summary, limits, s.managedPostgresCapMode, s.managedPostgresHistoryMode, overage)
	in, err := s.managedPostgresHoldInputsFrom(r.Context(), acct, subject, summary)
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	managedPostgresUsageHoldView(&view, in)
	if view.ComputeCapState == api.ManagedPostgresComputeCapSuspended {
		if view.ComputeSuspendedAt, err = s.managedPostgres.CapSuspendedAt(r.Context(), subject, time.Now().UTC()); err != nil {
			managedPostgresProblem(w, err)
			return
		}
	}
	view.Databases = s.managedPostgresDatabaseUsageOrLog(r.Context(), acct, view.PeriodStart)
	writeJSON(w, http.StatusOK, view)
}

func managedPostgresUsageOperatorView(accountID string, summary managedpostgres.UsageSummary, limits api.ManagedPostgresPlanLimits, capMode, historyMode managedpostgres.CapEnforcementMode, overage bool) (api.ManagedPostgresUsageOperatorResponse, error) {
	customer := managedPostgresUsageView(summary, limits, capMode, historyMode, overage)
	lineItems, err := summary.EffectivePolicy.LineItems(summary.Snapshot)
	if err != nil {
		return api.ManagedPostgresUsageOperatorResponse{}, err
	}
	storageLimit := summary.EffectivePolicy.MaxMonthlyStorageByteSeconds
	remaining := int64(0)
	if storageLimit > summary.Snapshot.StorageByteSeconds {
		remaining = storageLimit - summary.Snapshot.StorageByteSeconds
	}
	items := make([]api.ManagedPostgresUsageLineItem, 0, len(lineItems))
	for _, item := range lineItems {
		items = append(items, api.ManagedPostgresUsageLineItem{
			Code: item.Code, Meter: string(item.Meter), Unit: item.Unit,
			Quantity: item.Quantity, CostMillicents: item.CostMillicents,
		})
	}
	return api.ManagedPostgresUsageOperatorResponse{
		AccountID: accountID, PeriodStart: customer.PeriodStart, ObservedAt: customer.ObservedAt,
		PolicyEnabled: customer.PolicyEnabled, Fresh: customer.Fresh, GuardrailState: customer.GuardrailState,
		ReadyDatabases: customer.ReadyDatabases, DatabaseLimit: customer.DatabaseLimit,
		StorageLimitBytes: customer.StorageLimitBytes, ComputeUnitSeconds: customer.ComputeUnitSeconds,
		StorageByteSeconds: customer.StorageByteSeconds, StorageByteSecondsLimit: storageLimit,
		StorageByteSecondsRemaining: remaining, HistoryByteSeconds: customer.HistoryByteSeconds, SnapshotByteSeconds: customer.SnapshotByteSeconds,
		EgressBytes: customer.EgressBytes, CostMillicents: summary.Snapshot.CostMillicents,
		MaxMonthlyCostMillicents:     summary.EffectivePolicy.MaxMonthlyCostMillicents,
		MaxMonthlyComputeUnitSeconds: summary.EffectivePolicy.MaxMonthlyComputeUnitSeconds,
		MaxMonthlyStorageByteSeconds: summary.EffectivePolicy.MaxMonthlyStorageByteSeconds,
		MaxMonthlyHistoryByteSeconds: summary.EffectivePolicy.MaxMonthlyHistoryByteSeconds,
		MaxMonthlyEgressBytes:        summary.EffectivePolicy.MaxMonthlyEgressBytes,
		LineItems:                    items,
	}, nil
}

func (s *server) getManagedPostgresUsageOperator(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	if allowed, problem := s.adminAllows(acct); !allowed {
		api.WriteProblem(w, problem)
		return
	}
	if s.managedPostgres == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	targetID := strings.TrimSpace(r.PathValue("account_id"))
	if _, err := uuid.Parse(targetID); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid account_id", "account_id must be a UUID"))
		return
	}
	target, err := state.BillingResourceAccount(r.Context(), s.store, targetID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Account not found", "the target account does not exist"))
			return
		}
		api.WriteProblem(w, api.ErrCapacity("could not load target account"))
		return
	}
	limits, ok := api.ManagedPostgresLimitsFor(target.Plan)
	if !ok {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, "managed_postgres_plan_unknown", "Managed PostgreSQL plan unknown", "the target account uses an unsupported plan"))
		return
	}
	summary, overage, err := s.managedPostgresUsageFor(r.Context(), target, target.ID, limits)
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	view, err := managedPostgresUsageOperatorView(target.ID, summary, limits, s.managedPostgresCapMode, s.managedPostgresHistoryMode, overage)
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (s *server) createManagedPostgresDatabase(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if s.managedPostgres == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	limits, _ := api.ManagedPostgresLimitsFor(acct.Plan)
	if managedPostgresNotInPlan(acct.Plan) {
		managedPostgresPlanDenied(w, acct, "upgrade to a paid plan to create a database")
		return
	}
	req, ok := s.decodeManagedPostgresCreate(w, r)
	if !ok {
		return
	}
	spec, err := managedPostgresSpecFromRequest(req, limits)
	if err != nil {
		if errors.Is(err, managedpostgres.ErrQuotaExceeded) {
			managedPostgresSpecDenied(w, acct, "requested storage, restore window, or service class exceeds the plan allowance", func(next api.ManagedPostgresPlanLimits) bool {
				_, nextErr := managedPostgresSpecFromRequest(req, next)
				return nextErr == nil
			})
		} else {
			managedPostgresProblem(w, err)
		}
		return
	}
	commitBudget, answered := s.chargePostgresCreate(w, r, acct, req.RequestID, spec)
	if answered {
		return
	}
	request := managedpostgres.CreateRequest{AccountID: acct.ID, Name: req.Name, Spec: spec}
	var database managedpostgres.Database
	if req.RequestID != "" {
		id, parseErr := uuid.Parse(req.RequestID)
		if parseErr != nil || id == uuid.Nil {
			managedPostgresProblem(w, managedpostgres.ErrInvalid)
			return
		}
		database, err = s.managedPostgres.CreateWithID(r.Context(), request, id.String())
	} else {
		database, err = s.managedPostgres.Create(r.Context(), request)
	}
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	commitBudget()
	s.audit.Emit(r.Context(), "managed_postgres.database.created", &acct.ID, map[string]any{
		"database_id": database.ID, "name": database.Name, "state": database.State,
		"service_class": database.Spec.Class, "storage_limit_bytes": database.Spec.StorageLimitBytes,
	})
	writeJSON(w, http.StatusCreated, managedPostgresView(database))
}

func (s *server) getManagedPostgresDatabase(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if s.managedPostgres == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	database, err := s.managedPostgres.Get(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	view := managedPostgresView(database)
	readiness := s.managedPostgres.ReadRestoreReadiness(r.Context(), database)
	view.RestoreReadiness = &readiness
	if readiness.Status != "unknown" || readiness.EffectiveWindowSeconds != nil {
		view.RestoreRange = readiness.Range
	}
	verification := s.managedPostgres.ReadLatestRestoreVerification(r.Context(), database)
	view.LatestRestoreVerification = &verification
	view.LatestRestoreDrillAttempt, view.LatestRestoreDrill = s.managedPostgres.ReadRestoreDrillSummary(r.Context(), database)
	w.Header().Set("Cache-Control", "no-store")
	view.Labels = s.resourceLabels(r, acct, state.LabelKindDatabase, database.ID)
	view.PlanExcess = s.managedPostgresPlanExcessOf(r.Context(), acct, database.ID)
	in, holdOK := s.managedPostgresHoldInputsOrLog(r.Context(), acct)
	s.withManagedPostgresHold(&view, database, in, holdOK)
	managedpg.ApplySuspendTimeout(&view, s.managedPostgresSuspendTimeoutsOrLog(r.Context(), []managedpostgres.Database{database}))
	managedpg.ApplyWakeWithApp(&view, s.managedPostgresWakeWithAppOrLog(r.Context(), []managedpostgres.Database{database}))
	writeJSON(w, http.StatusOK, view)
}

func (s *server) deleteManagedPostgresDatabase(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if s.managedPostgres == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	// A customer's delete keeps the database for the grace period;
	// purge=true deletes at once, as internal deletes do (ADR-20261029174950).
	purge, err := managedPostgresPurgeParam(r)
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	var database managedpostgres.Database
	if previewDatabase, ok := s.previewDatabase(r.Context(), acct, r.PathValue("id")); ok {
		// A PR preview environment's database has no undo window
		// (ADR-20261102123523); the next preview build sets it up again.
		purge = true
		database, err = s.previewDatabaseManager().Purge(r.Context(), acct.ID, previewDatabase.ID)
	} else {
		database, err = s.deleteCustomerManagedPostgresDatabase(r.Context(), acct, r.PathValue("id"), purge)
	}
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	if managedPostgresDeleteScheduled(database) {
		s.audit.Emit(r.Context(), "managed_postgres.database.delete_scheduled", &acct.ID, map[string]any{
			"database_id": database.ID, "restorable_until": database.PurgeAfter.UTC().Format(time.RFC3339Nano),
		})
	} else {
		s.audit.Emit(r.Context(), "managed_postgres.database.deleted", &acct.ID, map[string]any{
			"database_id": database.ID, "state": database.State, "purge": purge,
		})
	}
	writeJSON(w, http.StatusOK, managedPostgresView(database))
}

// deleteCustomerManagedPostgresDatabase deletes a customer's database, its
// PR preview copies first (ADR-20261102123523 decision 4).
func (s *server) deleteCustomerManagedPostgresDatabase(ctx context.Context, acct state.Account, id string, purge bool) (managedpostgres.Database, error) {
	if err := s.purgePreviewCopies(ctx, acct, id); err != nil {
		return managedpostgres.Database{}, err
	}
	if purge {
		return s.managedPostgres.Delete(ctx, acct.ID, id)
	}
	return s.managedPostgres.ScheduleDelete(ctx, acct.ID, id)
}

func managedPostgresPurgeParam(r *http.Request) (bool, error) {
	raw := r.URL.Query().Get("purge")
	if raw == "" {
		return false, nil
	}
	purge, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%w: purge must be true or false", managedpostgres.ErrInvalid)
	}
	return purge, nil
}

// undeleteManagedPostgresDatabase returns a scheduled database to ready while
// its restorable_until is in the future. The plan check a restore makes
// applies here too: a downgrade can leave the spec outside the plan.
func (s *server) undeleteManagedPostgresDatabase(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if s.managedPostgres == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	limits, ok := api.ManagedPostgresLimitsFor(acct.Plan)
	if !ok || limits.DatabasesMax == 0 {
		managedPostgresPlanDenied(w, acct, "upgrade to a paid plan to undelete a database")
		return
	}
	scheduled, err := s.managedPostgres.Get(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	if !managedPostgresSpecWithinPlan(limits, scheduled.Spec) {
		managedPostgresSpecDenied(w, acct, "the database exceeds the current plan allowance", managedPostgresSpecFits(scheduled.Spec))
		return
	}
	database, err := s.managedPostgres.Undelete(r.Context(), acct.ID, scheduled.ID)
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	s.audit.Emit(r.Context(), "managed_postgres.database.undeleted", &acct.ID, map[string]any{"database_id": database.ID})
	writeJSON(w, http.StatusOK, managedPostgresView(database))
}

func (s *server) restoreManagedPostgresDatabase(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if s.managedPostgres == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	limits, ok := api.ManagedPostgresLimitsFor(acct.Plan)
	if !ok || limits.DatabasesMax == 0 {
		managedPostgresPlanDenied(w, acct, "upgrade to a paid plan to restore a database")
		return
	}
	source, err := s.managedPostgres.Get(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	if !managedPostgresSpecWithinPlan(limits, source.Spec) {
		managedPostgresSpecDenied(w, acct, "the source database exceeds the current plan allowance", managedPostgresSpecFits(source.Spec))
		return
	}
	var req api.RestoreManagedPostgresDatabaseRequest
	if err := decodeJSON(r, &req); err != nil {
		managedPostgresProblem(w, managedpostgres.ErrInvalid)
		return
	}
	if req.Region != "" && !s.nativePostgresOperationsEnabled(flagSubject(r, acct)) {
		writeMissingRoute(w, r)
		return
	}
	restore, err := managedPostgresRestoreRequest(acct.ID, source.ID, req)
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	// The copy keeps the source's class and compute policy, so an
	// always-on source makes an always-on copy (ADR-20261111114059).
	commitBudget, answered := s.chargeAgentBudget(w, r, acct.Plan, 0, postgresStanding(source.Spec))
	if answered {
		return
	}
	database, err := s.managedPostgres.Restore(r.Context(), restore)
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	commitBudget()
	s.audit.Emit(r.Context(), "managed_postgres.database.restored", &acct.ID, managedPostgresRestoredEvent(database, restore.Latest))
	writeJSON(w, http.StatusCreated, managedPostgresView(database))
}

// managedPostgresRestoreRequest turns a restore body into a service request.
// No point_in_time restores from the latest point; ttl_seconds makes the copy
// a branch (ADR-20261106103654).
func managedPostgresRestoreRequest(accountID, sourceID string, req api.RestoreManagedPostgresDatabaseRequest) (managedpostgres.RestoreDatabaseRequest, error) {
	restore := managedpostgres.RestoreDatabaseRequest{AccountID: accountID, SourceDatabaseID: sourceID, Name: req.Name, RecoveryRegion: req.Region}
	if raw := strings.TrimSpace(req.PointInTime); raw == "" {
		restore.Latest = true
	} else {
		pit, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			return restore, managedpostgres.ErrInvalid
		}
		restore.PointInTime = pit
	}
	if req.TTLSeconds != 0 {
		if req.TTLSeconds < api.ManagedPostgresBranchTTLMinSeconds || req.TTLSeconds > api.ManagedPostgresBranchTTLMaxSeconds {
			return restore, fmt.Errorf("%w: ttl_seconds must be from %d to %d (got %d)", managedpostgres.ErrInvalid,
				api.ManagedPostgresBranchTTLMinSeconds, api.ManagedPostgresBranchTTLMaxSeconds, req.TTLSeconds)
		}
		restore.TTL = time.Duration(req.TTLSeconds) * time.Second
	}
	return restore, nil
}

func managedPostgresRestoredEvent(database managedpostgres.Database, latest bool) map[string]any {
	event := map[string]any{
		"database_id": database.ID, "source_database_id": database.RestoreSourceDatabaseID,
		"point_in_time": database.RestorePointInTime.UTC().Format(time.RFC3339Nano), "latest": latest,
	}
	if database.RestoreFromRecovery {
		event["recovery_region"] = database.Spec.Region
	}
	if !database.ExpiresAt.IsZero() {
		event["expires_at"] = database.ExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	return event
}

func (s *server) listManagedPostgresBindings(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if s.managedPostgresBindings == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	bindings, err := s.managedPostgresBindings.List(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	items := make([]api.ManagedPostgresBinding, 0, len(bindings))
	for _, binding := range bindings {
		items = append(items, managedPostgresBindingView(binding))
	}
	writeJSON(w, http.StatusOK, api.ManagedPostgresBindingList{Items: items})
}

func (s *server) createManagedPostgresBinding(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if s.managedPostgresBindings == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	var req api.CreateManagedPostgresBindingRequest
	if err := decodeJSON(r, &req); err != nil {
		managedPostgresProblem(w, managedpostgres.ErrInvalid)
		return
	}
	app, err := s.store.AppByID(r.Context(), req.AppID)
	if err != nil || !postgresaccess.CanBind(r.Context(), app, acct) {
		s.notFound(w, "app not found")
		return
	}
	// A PR preview runs unreviewed code: a binding would hand it the
	// database's credentials (ADR-20261105090226).
	if state.IsPRPreviewApp(app) {
		api.WriteProblem(w, api.ErrPRPreviewResourceUnsupported("managed PostgreSQL bindings"))
		return
	}
	if state.IsAPISandbox(app) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Sandbox database is fixed", "Gregale provisions a dedicated database for each API sandbox"))
		return
	}
	// Application Auth is a dark launch: without it the mode is unknown.
	if managedpostgres.CredentialAccess(req.Access) == managedpostgres.CredentialAuth && !s.applicationAuthEnabled(flagSubject(r, acct)) {
		managedPostgresProblem(w, managedpostgres.ErrInvalid)
		return
	}
	if managedpostgres.CredentialAccess(req.Access) == managedpostgres.CredentialReplicaOnly && !s.nativePostgresOperationsEnabled(flagSubject(r, acct)) {
		managedPostgresProblem(w, managedpostgres.ErrInvalid)
		return
	}
	if problem := s.dataAPIAccessProblem(appFlagSubject(acct, app), managedpostgres.CredentialAccess(req.Access), `access "data_api"`); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	// The binding's credentials are delivered as a secret in its scope, so a
	// project app's "production" binds into the lane production is served
	// from, as a secret write does (appValueScope).
	scope, prob := s.requestedAppScope(r.Context(), app, req.Scope)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	binding, err := s.managedPostgresBindings.Create(r.Context(), managedpostgres.CreateBindingRequest{AccountID: app.AccountID, DatabaseAccountID: acct.ID, DatabaseID: r.PathValue("id"), AppID: req.AppID, Scope: scope, EnvironmentKey: req.EnvironmentKey, Access: managedpostgres.CredentialAccess(req.Access)})
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	s.audit.Emit(r.Context(), "managed_postgres.binding.created", &acct.ID, map[string]any{
		"binding_id": binding.ID, "database_id": binding.DatabaseID, "app_id": binding.AppID,
		"scope": binding.Scope, "access": binding.Access,
	})
	// The project's first production release started meanwhile: its
	// deployments do not read the scope this binding landed in.
	now, prob := s.requestedAppScope(r.Context(), app, req.Scope)
	if prob != nil {
		api.WriteProblem(w, api.ErrCapacity("binding "+binding.ID+" was created, but its environment could not be confirmed; check that the app's running deployment reads it, or delete it and create it again"))
		return
	}
	if now != scope {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Production release started",
			"the project's first production release started while this binding was created, so production does not have it; create it again and delete binding "+binding.ID))
		return
	}
	writeJSON(w, http.StatusCreated, managedPostgresBindingView(binding))
}

func (s *server) getManagedPostgresBinding(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if s.managedPostgresBindings == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	binding, err := s.managedPostgresBindings.Get(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	writeJSON(w, http.StatusOK, managedPostgresBindingView(binding))
}

func (s *server) deleteManagedPostgresBinding(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if s.managedPostgresBindings == nil {
		managedPostgresNotConfiguredProblem(w)
		return
	}
	binding, err := s.managedPostgresBindings.Delete(r.Context(), acct.ID, r.PathValue("id"))
	if err != nil {
		managedPostgresProblem(w, err)
		return
	}
	s.audit.Emit(r.Context(), "managed_postgres.binding.deleted", &acct.ID, map[string]any{
		"binding_id": binding.ID, "database_id": binding.DatabaseID, "app_id": binding.AppID,
	})
	writeJSON(w, http.StatusOK, managedPostgresBindingView(binding))
}

// beforeAccountDelete removes an account's external resources before the
// grace sweep deletes its row: its billing subscription, object buckets, then
// the managed PostgreSQL databases its deletion includes (ADR-20261024150500).
func (s *server) beforeAccountDelete(ctx context.Context, acct state.Account) error {
	// The billing identity cascades with the account, so this is the last
	// chance to stop a renewal: a non-payment deletion, or one scheduled
	// before deletion cancelled subscriptions (Hunt 17 H17-2).
	if err := s.endSubscriptionForDeletion(ctx, acct); err != nil {
		return err
	}
	if err := s.object.CleanupExpiredAccountObjectBuckets(ctx, acct); err != nil {
		return err
	}
	if err := s.logArchiveErasure().BeforeAccountDelete(ctx, acct); err != nil {
		return err
	}
	if err := s.eraseAnalyticsArchive(ctx, acct); err != nil {
		return err
	}
	erasure := managedpostgresapi.AccountErasure{Audit: s.audit.Emit, Log: s.log}
	if s.managedPostgres != nil {
		erasure.Databases = s.managedPostgres
	}
	if s.managedPostgresBindings != nil {
		erasure.Bindings = s.managedPostgresBindings
	}
	return erasure.BeforeAccountDelete(ctx, acct)
}
