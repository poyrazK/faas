package apidserver

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/onebox-faas/faas/pkg/agekey"
	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/managedpg"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/internalmail"
	"github.com/onebox-faas/faas/pkg/managedpostgres"
	"github.com/onebox-faas/faas/pkg/meter"
	"github.com/onebox-faas/faas/pkg/state"
)

// managedPostgresOverageGate decides whether an account may run its databases
// past the compute allowance (plan and capability); nil means never.
type managedPostgresOverageGate func(state.Account) bool

// managedPostgresRelease decides production provisioning for one account
// (ADR-20261028103115); nil releases every account, for workers that only
// continue work apid already admitted.
type managedPostgresRelease func(context.Context, string) bool

// managedPostgresHooks connects the managed PostgreSQL loader to the rest of
// apid. Workers pass nil: no overage, every account released, and no cap email.
type managedPostgresHooks struct {
	Overage  managedPostgresOverageGate
	Released managedPostgresRelease
	// NotifyCap queues a compute cap email (ADR-20261025094915 decision 8).
	NotifyCap func(context.Context, managedpostgres.CapEvent) error
	// Charges returns the billing provider's managed PostgreSQL overage sink,
	// or nil (ADR-20261031110037). It is read at each sweep because apid
	// attaches the billing provider after loading managed PostgreSQL.
	Charges func() billing.ManagedPostgresChargeSink
	// RestoreSlotExpired records a copy whose delete was scheduled because
	// its restore slot ended without room (ADR-20261031123259).
	RestoreSlotExpired func(context.Context, managedpostgres.Database)
	// BranchExpired records a branch whose purge started because its TTL
	// ended (ADR-20261106103654).
	BranchExpired func(context.Context, managedpostgres.Database)
	// NotifyRestoreSlot queues a restore slot email (ADR-20261031123259).
	NotifyRestoreSlot func(context.Context, managedpostgres.RestoreSlotNotice) error
	// NotifyPlanExcess queues the email for a database suspended past its
	// plan (ADR-20261102125208).
	NotifyPlanExcess func(context.Context, managedpostgres.PlanExcessNotice) error
	// NotifyAwake queues the weekly awake email (ADR-20261125231222).
	NotifyAwake func(context.Context, managedpostgres.AwakeNotice) error
	// Egress reads a subject's plan egress allowance and its apps' egress
	// this month, shared with its databases (ADR-20261110160000).
	Egress managedpostgres.EgressAllowanceFunc
}

func (h *managedPostgresHooks) charges() billing.ManagedPostgresChargeSink {
	if h == nil || h.Charges == nil {
		return nil
	}
	return h.Charges()
}

func (h *managedPostgresHooks) restoreSlotExpired() func(context.Context, managedpostgres.Database) {
	if h == nil {
		return nil
	}
	return h.RestoreSlotExpired
}

func (h *managedPostgresHooks) branchExpired() func(context.Context, managedpostgres.Database) {
	if h == nil {
		return nil
	}
	return h.BranchExpired
}

func (h *managedPostgresHooks) notifyRestoreSlot() func(context.Context, managedpostgres.RestoreSlotNotice) error {
	if h == nil {
		return nil
	}
	return h.NotifyRestoreSlot
}

func (h *managedPostgresHooks) notifyAwake() func(context.Context, managedpostgres.AwakeNotice) error {
	if h == nil {
		return nil
	}
	return h.NotifyAwake
}

func (h *managedPostgresHooks) notifyPlanExcess() func(context.Context, managedpostgres.PlanExcessNotice) error {
	if h == nil {
		return nil
	}
	return h.NotifyPlanExcess
}

func (h *managedPostgresHooks) overage() managedPostgresOverageGate {
	if h == nil {
		return nil
	}
	return h.Overage
}

func (h *managedPostgresHooks) released() managedPostgresRelease {
	if h == nil {
		return nil
	}
	return h.Released
}

func (h *managedPostgresHooks) notifyCap() func(context.Context, managedpostgres.CapEvent) error {
	if h == nil {
		return nil
	}
	return h.NotifyCap
}

func (h *managedPostgresHooks) egress() managedpostgres.EgressAllowanceFunc {
	if h == nil {
		return nil
	}
	return h.Egress
}

func loadManagedPostgres(ctx context.Context, pool *pgxpool.Pool, getenv func(string) string, log *slog.Logger, hooks *managedPostgresHooks, registerers ...prometheus.Registerer) (*managedpostgres.Service, *managedpostgres.Reconciler, *managedpostgres.BindingService, *managedpostgres.BindingReconciler, *managedpostgres.UsageCollector, *managedpostgres.HealthCollector, error) {
	registry, err := managedpostgres.Load(getenv, managedPostgresFactories(pool))
	if err != nil || registry == nil {
		return nil, nil, nil, nil, nil, nil, err
	}
	store, err := managedpostgres.NewPostgresStore(pool)
	if err != nil {
		return nil, nil, nil, nil, nil, nil, err
	}
	accountStore := state.NewPgStore(pool)
	var metrics *managedpostgres.Metrics
	if len(registerers) > 0 {
		metrics, err = managedpostgres.NewMetrics(registerers[0], "apid", registry.UsagePolicy().Enabled)
		if err != nil {
			return nil, nil, nil, nil, nil, nil, err
		}
	}
	usageOptions := managedpostgres.UsageCollectorOptions{Logger: log, Exclusive: store.TryAcquireUsageSweep, NotifyAwake: hooks.notifyAwake()}
	if metrics != nil {
		usageOptions.Observe = metrics.ObserveUsage
		usageOptions.ObserveSweep = metrics.ObserveUsageSweep
		usageOptions.ObserveIdleTail = metrics.ObserveIdleTail
	}
	overage, released := hooks.overage(), hooks.released()
	capEnforcer, err := loadManagedPostgresCapEnforcer(registry, store, accountStore, getenv, log, hooks, registerers...)
	if err != nil {
		return nil, nil, nil, nil, nil, nil, err
	}
	var fleet *managedpostgres.Service
	billingAllowances := managedpg.OverageAllowances(managedPostgresCapLimits(store, accountStore, overage), accountStore, time.Now)
	usageOptions.AfterSweep = func(ctx context.Context) {
		if _, err := capEnforcer.Enforce(ctx); err != nil && ctx.Err() == nil {
			log.Warn("managed postgres compute cap sweep failed", "error", err)
		}
		deliverManagedPostgresOverage(ctx, store, hooks.charges(), billingAllowances, managedPostgresPlanSpans(accountStore), hooks.egress(), managedPostgresCapRoom(accountStore, hooks.charges()), log)
		observeManagedPostgresFleet(ctx, fleet, metrics, log)
	}
	usageCollector, err := managedpostgres.NewUsageCollector(registry, store, usageOptions)
	if err != nil {
		return nil, nil, nil, nil, nil, nil, err
	}
	baseProvisioningGate := managedpostgres.NewProvisioningGate(registry, getenv, time.Now)
	production := managedpostgres.ProductionEnvironmentActive(getenv)
	if production {
		logManagedPostgresProductionReadiness(registry, getenv, metrics, log)
		// A live policy (managed_postgres_policy) can change the approval
		// or the switches readiness reads: report again on each one.
		registry.OnPolicyChange(func() { logManagedPostgresProductionReadiness(registry, getenv, metrics, log) })
	}
	provisioningGate := func() bool {
		enabled := baseProvisioningGate()
		if metrics != nil {
			metrics.SetProvisioningEnabled(enabled)
		}
		return enabled
	}
	// Work on existing databases outlives a lapsed production approval
	// (ADR-20261103091657).
	operationsGate := managedpostgres.NewOperationsGate(registry, getenv, time.Now)
	canaryAccountGate := managedpostgres.NewStagingCanaryAccountGate(getenv)
	provisioningAllowed := func(ctx context.Context, accountID string) bool {
		// Production releases accounts by the capability flag, staging by
		// its canary allowlist.
		allowed := canaryAccountGate(accountID)
		if production {
			allowed = released == nil || released(ctx, accountID)
		}
		if metrics != nil {
			metrics.ObserveCanary(allowed)
		}
		return allowed
	}
	// Every new reservation passes admission. A restore is recovery, so late
	// usage readings do not refuse it (ADR-20261222122624).
	admission := func(restore bool) func(context.Context, string) error {
		return func(ctx context.Context, accountID string) error {
			usagePolicy := registry.UsagePolicy().Enabled
			account, lookupErr := state.BillingResourceAccount(ctx, accountStore, accountID)
			if lookupErr != nil {
				if metrics != nil {
					metrics.ObserveAdmission(lookupErr)
				}
				return lookupErr
			}
			// Every create and restore path admits here, so the plan
			// refusal the create route makes also covers Compose, dev,
			// pipeline mirrors and restores (bug hunt 33 H1,
			// ADR-20261110184700).
			if managedPostgresNotInPlan(api.Plan(account.Plan)) {
				if metrics != nil {
					metrics.ObserveAdmission(managedpostgres.ErrNotInPlan)
				}
				return managedpostgres.ErrNotInPlan
			}
			if !usagePolicy {
				return nil
			}
			limits, ok := api.ManagedPostgresLimitsFor(api.Plan(account.Plan))
			if !ok || limits.DatabasesMax <= 0 {
				admitErr := managedpostgres.ErrQuotaExceeded
				if metrics != nil {
					metrics.ObserveAdmission(admitErr)
				}
				return admitErr
			}
			overageOn, overageErr := managedPostgresStoredOverage(ctx, store, overage, account, accountID)
			if overageErr != nil {
				return overageErr
			}
			check := registry.UsagePolicy().AdmitWithCeilings
			if restore {
				check = registry.UsagePolicy().AdmitRestoreWithCeilings
			}
			admitErr := check(ctx, store, accountID, time.Now().UTC(), managedPostgresUsageCeilings(limits, overageOn))
			if metrics != nil {
				metrics.ObserveAdmission(admitErr)
			}
			return admitErr
		}
	}
	service, err := managedpostgres.NewService(registry, store, managedpostgres.ServiceOptions{
		ProvisioningEnabled: provisioningGate,
		OperationsEnabled:   operationsGate,
		ProvisioningAllowed: provisioningAllowed,
		MaxDatabasesPerAccount: func(ctx context.Context, accountID string) (int, error) {
			account, err := state.BillingResourceAccount(ctx, accountStore, accountID)
			if err != nil {
				return 0, err
			}
			limits, ok := api.ManagedPostgresLimitsFor(api.Plan(account.Plan))
			if !ok || limits.DatabasesMax <= 0 {
				return 0, managedpostgres.ErrQuotaExceeded
			}
			limit := limits.DatabasesMax
			if registry.MaxDatabasesPerAccount() < limit {
				limit = registry.MaxDatabasesPerAccount()
			}
			return limit, nil
		},
		// ADR-20261106103654 amendment 1: short-lived branches sit in their
		// own allowance, outside the database limit.
		MaxBranchesPerAccount: func(ctx context.Context, accountID string) (int, error) {
			account, err := state.BillingResourceAccount(ctx, accountStore, accountID)
			if err != nil {
				return 0, err
			}
			return api.ManagedPostgresBranchesMax(api.Plan(account.Plan)), nil
		},
		FreePlan: func(ctx context.Context, subjectID string) (bool, error) {
			account, err := state.BillingResourceAccount(ctx, accountStore, subjectID)
			if err != nil {
				return false, err
			}
			return api.Plan(account.Plan) == api.PlanFree, nil
		},
		AutoGrowAllowance: func(ctx context.Context, subject string) (int64, error) {
			account, err := state.BillingResourceAccount(ctx, accountStore, subject)
			if err != nil {
				return 0, err
			}
			limits, ok := api.ManagedPostgresLimitsFor(api.Plan(account.Plan))
			if !ok || !account.Active() {
				return 0, managedpostgres.ErrNotInPlan
			}
			return limits.StorageLimitBytes, nil
		},
		AdmitScheduledRestoreDrill: func(ctx context.Context, subject string, source managedpostgres.Database) error {
			account, err := state.AppResourceAccount(ctx, accountStore, state.App{AccountID: source.AccountID, OrgID: source.OrgID})
			if err != nil {
				return err
			}
			if account.ResourceOwnerID() != subject || !account.Active() || !restoreDrillWithinPlan(api.Plan(account.Plan), source) {
				return managedpostgres.ErrNotInPlan
			}
			return nil
		},
		AdmitResize: func(ctx context.Context, accountID string, target managedpostgres.Spec) error {
			account, err := state.BillingResourceAccount(ctx, accountStore, accountID)
			if err != nil {
				return err
			}
			limits, ok := api.ManagedPostgresLimitsFor(api.Plan(account.Plan))
			if !ok || limits.DatabasesMax <= 0 || !managedPostgresPlanAllows(limits, target) || (!target.ScaleToZero && !limits.AlwaysOnAllowed) {
				return managedpostgres.ErrNotInPlan
			}
			return nil
		},
		Admit:        admission(false),
		AdmitRestore: admission(true),
	})
	if err != nil {
		return nil, nil, nil, nil, nil, nil, err
	}
	// Opt-in start with a waking app (ADR-20261125105038); runs from
	// runManagedPostgresWakeStarter.
	service.NewWakeStarter(log, metrics.ObserveWakeStart)
	fleet = service
	reconciler, err := managedpostgres.NewReconciler(service, managedpostgres.ReconcilerOptions{
		IncludeProvisioning: operationsGate,
		Observe: func(ob managedpostgres.ReconcileObservation) {
			if metrics != nil {
				metrics.ObserveReconcile(ob)
			}
		},
		Logger: log,
	})
	if err != nil {
		return nil, nil, nil, nil, nil, nil, err
	}
	secretSink, err := newAppSecretCredentialSink(
		accountStore,
		func() *agekey.Recipient {
			if setSecretRecipient == nil {
				return nil
			}
			return runtimeSecretRecipient()
		},
		hostCredentialHMACKey,
	)
	if err != nil {
		return nil, nil, nil, nil, nil, nil, err
	}
	secretSink.identities = hostCredentialIdentities
	secretSink.probe = managedpostgres.VerifyCredentialSQL
	if err := configurePostgresCutoverVerifier(ctx, secretSink, getenv); err != nil {
		return nil, nil, nil, nil, nil, nil, err
	}
	// ADR-20261204214006 §4: a database task's login is sealed as binding
	// credentials are.
	service.SetConsoleLoginSealer(secretSink)
	bindingService, err := managedpostgres.NewBindingService(registry, store, store, secretSink, managedpostgres.BindingServiceOptions{
		Logger:              log,
		ProvisioningEnabled: operationsGate,
		ProvisioningAllowed: provisioningAllowed,
		// ADR-20261110120000: each binding issues a provider role, so the
		// plan bounds live bindings per app (PostgresBindingsPerAppMax).
		MaxBindingsPerApp: func(ctx context.Context, accountID string) (int, error) {
			account, err := state.BillingResourceAccount(ctx, accountStore, accountID)
			if err != nil {
				return 0, err
			}
			limits, ok := api.LimitsFor(api.Plan(account.Plan))
			if !ok || limits.PostgresBindingsPerAppMax <= 0 {
				return 0, managedpostgres.ErrNotInPlan
			}
			return limits.PostgresBindingsPerAppMax, nil
		},
		// ADR-20261110120000: a binding's app secret would be refused by the
		// release-secret trigger, leaving the binding retrying hourly.
		ReleaseSecretsPinned: accountStore.ReleaseSecretsPinned,
	})
	if err != nil {
		return nil, nil, nil, nil, nil, nil, err
	}
	restoreSlots, err := managedpostgres.NewRestoreSlotSweeper(service, bindingService, managedpostgres.RestoreSlotSweeperOptions{
		Expired: hooks.restoreSlotExpired(),
		Notify:  hooks.notifyRestoreSlot(),
		Logger:  log,
	})
	if err != nil {
		return nil, nil, nil, nil, nil, nil, err
	}
	reconciler.SetRestoreSlots(restoreSlots)
	// ADR-20261110184700: a database past its plan for 30 days loses its
	// bindings and enters the delete grace period.
	capEnforcer.SetPlanExcessDelete(func(ctx context.Context, database managedpostgres.Database) (bool, error) {
		return service.RetirePastPlan(ctx, bindingService, database)
	})
	branchExpiry, err := managedpostgres.NewBranchExpirySweeper(service, bindingService, managedpostgres.BranchExpirySweeperOptions{
		Purged: hooks.branchExpired(),
		Logger: log,
	})
	if err != nil {
		return nil, nil, nil, nil, nil, nil, err
	}
	reconciler.SetBranchExpiry(branchExpiry)
	bindingReconciler, err := managedpostgres.NewBindingReconciler(bindingService, managedpostgres.BindingReconcilerOptions{
		IncludeProvisioning: operationsGate,
		Observe: func(ob managedpostgres.BindingReconcileObservation) {
			if metrics != nil {
				metrics.ObserveBindingReconcile(ob)
			}
		},
		Logger: log,
	})
	if err != nil {
		return nil, nil, nil, nil, nil, nil, err
	}
	healthOptions := managedpostgres.HealthCollectorOptions{Logger: log}
	if len(registerers) > 0 {
		healthMetrics, metricsErr := managedpostgres.NewHealthMetrics(registerers[0], "apid", registry.HealthPolicy())
		if metricsErr != nil {
			return nil, nil, nil, nil, nil, nil, metricsErr
		}
		healthOptions.Observe, healthOptions.ObserveSweep = healthMetrics.Observe, healthMetrics.ObserveSweep
	}
	healthCollector, err := managedpostgres.NewHealthCollector(registry, store, healthOptions)
	if err != nil {
		return nil, nil, nil, nil, nil, nil, err
	}
	return service, reconciler, bindingService, bindingReconciler, usageCollector, healthCollector, nil
}

// managedPostgresUsageCeilings converts customer-facing entitlements into the
// canonical meters: the account's pooled storage held for a whole billing
// month, and its monthly compute units (ADR-1430). Restore history, egress and
// spend remain operator-configured COGS ceilings; the intersection is applied
// in managedpostgres so adapters never learn about Gregale plan names.
// hostCredentialHMACKey and hostCredentialIdentities are the host
// secret providers shared by the credential sink and candidate verification.
func hostCredentialHMACKey() []byte {
	if hostHMACKey == nil {
		return nil
	}
	return hostHMACKeyBytes()
}

func hostCredentialIdentities() []*agekey.Identity {
	if mfaIdentities != nil {
		if ids := mfaIdentities(); len(ids) > 0 {
			return ids
		}
	}
	if mfaIdentity != nil {
		if id := mfaIdentity(); id != nil {
			return []*agekey.Identity{id}
		}
	}
	return nil
}

// managedPostgresCapNoticeReady refuses compute cap enforcement while the
// cap notice email cannot be sent: enforcement suspends a subject's
// databases at its ceiling, and the threshold email is the customer's only
// warning (bug hunt H88). The notice goes through the internal mail
// producer outbox behind its own opt-in.
func managedPostgresCapNoticeReady(getenv func(string) string) error {
	if internalmail.ManagedPostgresCapOutboxEnabled(getenv) || managedPostgresCapNoticeWaived(getenv) {
		return nil
	}
	return fmt.Errorf("%s=on suspends databases at their ceiling, and customers are warned only by the cap notice email: "+
		"set %s=1 with the internal mail producer outbox enabled, set %s=1 to enforce without the email, or keep enforcement at shadow",
		managedpostgres.CapEnforcementEnv, internalmail.ManagedPostgresCapOutboxEnableEnv, managedpostgres.CapNoticeWaiverEnv)
}

// managedPostgresCapNoticeWaived reports that the owner waived the cap notice
// email (ADR-20261025094915 amendment 2026-11-22): enforcement runs although
// no email can be sent. Only an exact 1 counts. A working notice path wins.
func managedPostgresCapNoticeWaived(getenv func(string) string) bool {
	return getenv(managedpostgres.CapNoticeWaiverEnv) == "1" && !internalmail.ManagedPostgresCapOutboxEnabled(getenv)
}

// managedPostgresPlanExcessDeleteReady refuses deleting databases past their
// plan while the suspension email cannot be sent (ADR-20261110184700): the
// email is the owner's only notice of the deletion date, and the sweep
// deletes only on a date an email named, so without it nothing would ever be
// deleted while the logs claim deletion is on.
func managedPostgresPlanExcessDeleteReady(mode managedpostgres.CapEnforcementMode, getenv func(string) string) error {
	if mode != managedpostgres.CapEnforcementOn || internalmail.ManagedPostgresPlanExcessOutboxEnabled(getenv) {
		return nil
	}
	return fmt.Errorf("%s=on deletes databases past their plan, and owners learn the date only from the suspension email: "+
		"set %s=1 with the internal mail producer outbox enabled, or keep deletion at shadow",
		managedpostgres.PlanExcessDeleteEnv, internalmail.ManagedPostgresPlanExcessOutboxEnableEnv)
}

// loadManagedPostgresCapEnforcer builds the compute cap enforcer
// (ADR-20261025094915). Each subject's ceiling is its plan's monthly compute
// allowance, or twice it with overage on; the enforcer intersects it with the
// operator's usage cap.
func loadManagedPostgresCapEnforcer(registry *managedpostgres.Registry, store *managedpostgres.PostgresStore, accountStore state.AppOwnerReader, getenv func(string) string, log *slog.Logger, hooks *managedPostgresHooks, registerers ...prometheus.Registerer) (*managedpostgres.CapEnforcer, error) {
	mode, err := managedpostgres.ParseCapEnforcementMode(getenv(managedpostgres.CapEnforcementEnv))
	if err != nil {
		return nil, err
	}
	storageMode, err := managedpostgres.ParseStorageCapEnforcementMode(getenv(managedpostgres.StorageCapEnforcementEnv))
	if err != nil {
		return nil, err
	}
	planExcessMode, err := managedpostgres.ParsePlanExcessEnforcementMode(getenv(managedpostgres.PlanExcessEnforcementEnv))
	if err != nil {
		return nil, err
	}
	planExcessDeleteMode, err := managedpostgres.ParsePlanExcessDeleteMode(getenv(managedpostgres.PlanExcessDeleteEnv))
	if err != nil {
		return nil, err
	}
	if err := managedPostgresPlanExcessDeleteReady(planExcessDeleteMode, getenv); err != nil {
		return nil, err
	}
	historyMode, err := managedpostgres.ParseHistoryLimitMode(getenv(managedpostgres.HistoryLimitEnv))
	if err != nil {
		return nil, err
	}
	options := managedpostgres.CapEnforcerOptions{
		Mode:                 mode,
		StorageMode:          storageMode,
		PlanExcessMode:       planExcessMode,
		PlanExcessDeleteMode: planExcessDeleteMode,
		Logger:               log,
		Notify:               hooks.notifyCap(),
		NotifyPlanExcess:     hooks.notifyPlanExcess(),
		Ceiling:              managedPostgresCapLimits(store, accountStore, hooks.overage()),
		Egress:               hooks.egress(),
		// The egress overage election moves the databases' hold only while
		// their egress past the allowance is billed live (slice 3).
		EgressBillingLive: managedPostgresChargesLive(hooks.charges()),
		HistoryMode:       historyMode,
	}
	if mode == managedpostgres.CapEnforcementOn {
		if err := managedPostgresCapNoticeReady(getenv); err != nil {
			return nil, err
		}
		if managedPostgresCapNoticeWaived(getenv) {
			log.Warn("managed postgres compute caps are enforced without the cap notice email: a database reaching its ceiling is held without warning",
				"waiver", managedpostgres.CapNoticeWaiverEnv)
		}
		qualification, err := managedpostgres.LoadComputeCapQualification(getenv(managedpostgres.CapQualificationPathEnv))
		if err != nil {
			return nil, fmt.Errorf("%s=on needs a readable %s: %w", managedpostgres.CapEnforcementEnv, managedpostgres.CapQualificationPathEnv, err)
		}
		options.Qualification = &qualification
	}
	if storageMode == managedpostgres.CapEnforcementOn {
		qualification, err := managedpostgres.LoadStorageCapQualification(getenv(managedpostgres.StorageCapQualificationPathEnv))
		if err != nil {
			return nil, fmt.Errorf("%s=on needs a readable %s: %w", managedpostgres.StorageCapEnforcementEnv, managedpostgres.StorageCapQualificationPathEnv, err)
		}
		options.StorageQualification = &qualification
	}
	if len(registerers) > 0 {
		metrics, err := managedpostgres.NewCapMetrics(registerers[0], "apid", mode, storageMode)
		if err != nil {
			return nil, err
		}
		options.Observe = metrics.Observe
	}
	return managedpostgres.NewCapEnforcer(registry, store, options)
}

// managedPostgresCapLimits returns a subject's compute limits: its plan's
// monthly allowance, and the ceiling, twice it with overage on. A deleted
// subject is managedpostgres.ErrNotFound.
func managedPostgresCapLimits(store managedpostgres.OverageStore, accountStore state.AppOwnerReader, overage managedPostgresOverageGate) managedpostgres.CapCeiling {
	return func(ctx context.Context, subject string) (managedpostgres.CapLimits, error) {
		account, err := state.BillingResourceAccount(ctx, accountStore, subject)
		if errors.Is(err, state.ErrNotFound) {
			return managedpostgres.CapLimits{}, managedpostgres.ErrNotFound
		}
		if err != nil {
			return managedpostgres.CapLimits{}, err
		}
		limits, _ := api.ManagedPostgresLimitsFor(api.Plan(account.Plan))
		overageOn, err := managedPostgresStoredOverage(ctx, store, overage, account, subject)
		if err != nil {
			return managedpostgres.CapLimits{}, err
		}
		spendCapReached, err := managedPostgresSpendCapReached(ctx, accountStore, subject, time.Now())
		if err != nil {
			return managedpostgres.CapLimits{}, err
		}
		inactive, err := managedPostgresSubjectInactive(ctx, accountStore, account)
		if err != nil {
			return managedpostgres.CapLimits{}, err
		}
		return managedpostgres.CapLimits{Allowance: limits.MonthlyComputeUnitSeconds,
			Ceiling: managedPostgresComputeCeiling(limits, overageOn), Overage: overageOn,
			StoragePool: managedPostgresStoragePool(limits, overageOn), StorageAllowance: limits.StorageLimitBytes,
			Entitlement: limits, Inactive: inactive, SpendCapReached: spendCapReached}, nil
	}
}

// managedPostgresSpendCapReached reports whether subject's month is at its
// spend cap as meterd's hold records it: meterd prices every meter the cap
// counts, the managed PostgreSQL charge included (billing review
// 2026-11-13, R7-1). The hold applies only for the current month and the
// subject's current cap; a store without holds or caps reports none.
func managedPostgresSpendCapReached(ctx context.Context, store any, subject string, now time.Time) (bool, error) {
	holds, ok := store.(state.SpendCapHoldStore)
	if !ok {
		return false, nil
	}
	caps, ok := store.(interface {
		GetAccountOverageCapCents(context.Context, string) (int64, bool, error)
	})
	if !ok {
		return false, nil
	}
	capCents, capped, err := caps.GetAccountOverageCapCents(ctx, subject)
	if err != nil || !capped {
		return false, err
	}
	hold, found, err := holds.GetSpendCapHold(ctx, subject)
	if err != nil {
		return false, fmt.Errorf("managed postgres: read spend cap hold: %w", err)
	}
	return found && hold.Holds(capCents, now), nil
}

// quotaSuspensionReader reports a suspension that is only the plan's monthly
// quota stop (state.PgStore.QuotaSuspended).
type quotaSuspensionReader interface {
	QuotaSuspended(ctx context.Context, id string) (bool, error)
}

// managedPostgresSubjectInactive reports whether account's databases stop
// because the account is not active. The monthly quota stop (the Free
// compute allowance, or an app egress allowance a paid plan does not bill)
// parks the account's apps only: its databases keep their own allowances and
// keep running (ADR-20261103131742 amendment 2026-11-13). Payment, abuse and
// operator suspensions still stop them.
func managedPostgresSubjectInactive(ctx context.Context, store any, account state.Account) (bool, error) {
	if account.Active() {
		return false, nil
	}
	if account.Status != state.AccountSuspended || account.AbuseHeld() {
		return true, nil
	}
	reader, ok := store.(quotaSuspensionReader)
	if !ok {
		return true, nil
	}
	quota, err := reader.QuotaSuspended(ctx, account.ID)
	if err != nil {
		return true, fmt.Errorf("managed postgres: read quota suspension: %w", err)
	}
	return !quota, nil
}

// managedPostgresPlanSpans splits a subject's month through at at its
// recorded plan changes, each span with its plan's managed PostgreSQL compute
// allowance and storage pool, so the overage biller bills each span's usage
// against its own allowance (ADR-20261103131742 amendment 2). A deleted
// subject has no spans; the biller then skips it.
func managedPostgresPlanSpans(accountStore state.AppOwnerReader) func(context.Context, string, time.Time, time.Time) ([]managedpostgres.AllowanceSpan, error) {
	return func(ctx context.Context, subject string, month, at time.Time) ([]managedpostgres.AllowanceSpan, error) {
		account, err := state.BillingResourceAccount(ctx, accountStore, subject)
		if errors.Is(err, state.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		var snapshots []state.FinancialPriceSnapshot
		if history, ok := accountStore.(state.FinancialStore); ok {
			if snapshots, err = history.ListFinancialPriceSnapshots(ctx, subject, month); err != nil {
				return nil, err
			}
		}
		var out []managedpostgres.AllowanceSpan
		for _, span := range state.MonthPlanSpans(api.Plan(account.Plan), snapshots, month, at) {
			limits, _ := api.ManagedPostgresLimitsFor(span.Plan)
			out = append(out, managedpostgres.AllowanceSpan{End: span.End, Allowance: limits.MonthlyComputeUnitSeconds, StorageAllowance: limits.StorageLimitBytes})
		}
		return out, nil
	}
}

// deliverManagedPostgresOverage charges overage through the billing provider
// after a cap sweep (ADR-20261031110037). Without a provider, or with its
// managed PostgreSQL policy off, nothing is charged or recorded.
func deliverManagedPostgresOverage(ctx context.Context, store managedpostgres.UsageStore, sink billing.ManagedPostgresChargeSink, limits managedpostgres.OverageAllowance, spans func(context.Context, string, time.Time, time.Time) ([]managedpostgres.AllowanceSpan, error), egress managedpostgres.EgressAllowanceFunc, capRoom func(context.Context, string, time.Time, time.Time) (int64, bool, error), log *slog.Logger) {
	if sink == nil {
		return
	}
	policy, ok := sink.ManagedPostgresChargePolicy()
	if !ok {
		return
	}
	options := managedpostgres.OverageBillerOptions{Provider: policy.Provider, EffectiveFrom: policy.EffectiveFrom, HistoryFrom: policy.HistoryFrom,
		Allowance: limits, PlanSpans: spans, Egress: egress, CapRoom: capRoom, Logger: log}
	if policy.Live {
		options.Publish = func(ctx context.Context, step managedpostgres.OverageChargeStep) error {
			return sink.PublishManagedPostgresCharge(ctx, billing.ManagedPostgresChargeStep(step))
		}
	}
	biller, err := managedpostgres.NewOverageBiller(store, options)
	if err != nil {
		log.Warn("managed postgres overage billing misconfigured", "error", err)
		return
	}
	summary, err := biller.Deliver(ctx)
	if err != nil && ctx.Err() == nil {
		log.Warn("managed postgres overage delivery failed", "error", err, "subjects", summary.Subjects, "failed", summary.Failed)
	}
}

// managedPostgresCapRoom reads how much more a subject's spend cap lets its
// current month be charged, in millicents: the cap less the month's spending
// so far (meter.MonthToDateSpendCents: compute, live egress, object storage
// and the managed PostgreSQL charge already delivered). Only the current
// month is held: a closing month's last steps are what that month owed.
func managedPostgresCapRoom(store state.Store, sink billing.ManagedPostgresChargeSink) func(context.Context, string, time.Time, time.Time) (int64, bool, error) {
	provider, _ := sink.(billing.Provider)
	return func(ctx context.Context, subjectID string, month, at time.Time) (int64, bool, error) {
		now := at.UTC()
		if !monthStartUTC(now).Equal(monthStartUTC(month)) {
			return 0, false, nil
		}
		capCents, capped, err := store.GetAccountOverageCapCents(ctx, subjectID)
		if err != nil || !capped {
			return 0, false, err
		}
		account, err := state.BillingResourceAccount(ctx, store, subjectID)
		if errors.Is(err, state.ErrNotFound) {
			return 0, false, nil
		}
		if err != nil {
			return 0, false, err
		}
		spent, err := meter.MonthToDateSpendCents(ctx, store, provider, account, now)
		if err != nil {
			return 0, false, err
		}
		return max(capCents-spent, 0) * api.MillicentsPerCent, true, nil
	}
}

func monthStartUTC(t time.Time) time.Time {
	t = t.UTC()
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// managedPostgresChargesLive reports whether managed PostgreSQL overage
// charges are delivered live through sink, as database egress past the
// shared allowance is (ADR-20261110160000 slice 3).
func managedPostgresChargesLive(sink billing.ManagedPostgresChargeSink) bool {
	if sink == nil {
		return false
	}
	policy, ok := sink.ManagedPostgresChargePolicy()
	return ok && policy.Live
}

// configureManagedPostgresCapMode records the compute cap enforcement mode for
// the usage views, and whether databases past their plan are suspended
// (ADR-20261102125208). loadManagedPostgres already refused an invalid value.
func (s *server) configureManagedPostgresCapMode(getenv func(string) string) {
	s.managedPostgresCapMode, _ = managedpostgres.ParseCapEnforcementMode(getenv(managedpostgres.CapEnforcementEnv))
	planExcess, _ := managedpostgres.ParsePlanExcessEnforcementMode(getenv(managedpostgres.PlanExcessEnforcementEnv))
	s.managedPostgresPlanExcessOn = s.managedPostgresCapMode == managedpostgres.CapEnforcementOn && planExcess == managedpostgres.CapEnforcementOn
	s.managedPostgresHistoryMode, _ = managedpostgres.ParseHistoryLimitMode(getenv(managedpostgres.HistoryLimitEnv))
}

// managedPostgresPlanExcess maps the databases the caller's plan no longer
// includes to the reason, while the cap sweep suspends them; otherwise it is
// empty, because nothing is suspended.
func (s *server) managedPostgresPlanExcess(ctx context.Context, acct state.Account, databases []managedpostgres.Database) map[string]string {
	if !s.managedPostgresPlanExcessOn {
		return nil
	}
	limits, ok := api.ManagedPostgresLimitsFor(acct.Plan)
	if !ok {
		return nil
	}
	subject := managedpostgres.PolicySubject(ctx, acct.ResourceOwnerID())
	excess, err := s.managedPostgres.PlanExcess(ctx, subject, databases, limits)
	if err != nil {
		s.log.Warn("managed postgres plan excess: read recovery allowances", "subject", subject, "err", err)
		return nil
	}
	return excess
}

// managedPostgresPlanExcessOf is one database's plan excess reason. Ranking
// needs the caller's other databases; a failed read shows none rather than
// failing the read of the database.
func (s *server) managedPostgresPlanExcessOf(ctx context.Context, acct state.Account, databaseID string) string {
	if !s.managedPostgresPlanExcessOn {
		return ""
	}
	databases, err := s.managedPostgres.List(ctx, acct.ID)
	if err != nil {
		s.log.Warn("managed postgres plan excess: list databases", "account", acct.ID, "err", err)
		return ""
	}
	return s.managedPostgresPlanExcess(ctx, acct, databases)[databaseID]
}

// managedPostgresStoredOverage reads a subject's compute overage when the
// account may use overage at all: its stored choice, else its plan's default
// (on only for Scale, ADR-20261025094915 amendment 2026-11-11).
func managedPostgresStoredOverage(ctx context.Context, store managedpostgres.OverageStore, overage managedPostgresOverageGate, account state.Account, subject string) (bool, error) {
	if overage == nil || !overage(account) {
		return false, nil
	}
	enabled, chosen, err := store.OverageSetting(ctx, subject)
	if err != nil {
		return false, err
	}
	return api.ManagedPostgresOverageEffective(api.Plan(account.Plan), enabled, chosen), nil
}

func managedPostgresUsageCeilings(limits api.ManagedPostgresPlanLimits, overage bool) managedpostgres.UsageCeilings {
	if limits.DatabasesMax <= 0 {
		return managedpostgres.UsageCeilings{}
	}
	const secondsPerBillingMonth = int64(31 * 24 * time.Hour / time.Second)
	ceilings := managedpostgres.UsageCeilings{}
	if limits.MonthlyComputeUnitSeconds > 0 {
		ceilings.MaxMonthlyComputeUnitSeconds = managedPostgresComputeCeiling(limits, overage)
	}
	if limits.StorageLimitBytes > 0 && limits.StorageLimitBytes <= math.MaxInt64/secondsPerBillingMonth {
		ceilings.MaxMonthlyStorageByteSeconds = limits.StorageLimitBytes * secondsPerBillingMonth
	}
	return ceilings
}

// upgrades and storageResizes are read per request: apid tests build the
// handler first.
func (s *server) upgrades() managedpg.Rollout       { return s.postgresUpgrades }
func (s *server) storageResizes() managedpg.Rollout { return s.postgresStorage }

// managedPostgresResize serves a resize route with the service as
// configured when the request arrives.
func (s *server) managedPostgresResize(serve func(managedpg.Resizes, http.ResponseWriter, *http.Request, state.Account)) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		rs := managedpg.Resizes{Storage: s.storageResizes, Problem: managedPostgresProblem, NotConfigured: managedPostgresNotConfiguredProblem, Audit: s.audit}
		if s.managedPostgres != nil {
			rs.Service = s.managedPostgres
			rs.Charge = s.chargePostgresResize
		}
		serve(rs, w, r, acct)
	}
}

// managedPostgresUpgrade serves a major-upgrade route with the service as
// configured when the request arrives.
func (s *server) managedPostgresUpgrade(serve func(managedpg.Upgrades, http.ResponseWriter, *http.Request, state.Account)) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, acct state.Account) {
		u := managedpg.Upgrades{Problem: managedPostgresProblem, NotConfigured: managedPostgresNotConfiguredProblem, Audit: s.audit}
		if s.managedPostgres != nil {
			u.Service = s.managedPostgres
		}
		serve(u, w, r, acct)
	}
}

func (s *server) WithManagedPostgres(service *managedpostgres.Service, reconciler *managedpostgres.Reconciler, bindingService *managedpostgres.BindingService, bindingReconciler *managedpostgres.BindingReconciler, usageCollector *managedpostgres.UsageCollector, healthCollector *managedpostgres.HealthCollector) *server {
	s.managedPostgres = service
	s.managedPostgresReconciler = reconciler
	s.managedPostgresBindings = bindingService
	s.managedPostgresBindingReconciler = bindingReconciler
	s.managedPostgresCutovers = bindingReconciler.CutoverService()
	s.managedPostgresUsageCollector = usageCollector
	s.managedPostgresHealthCollector = healthCollector
	return s
}

func (s *server) runManagedPostgresUsageCollector(ctx context.Context) {
	if s.managedPostgresUsageCollector == nil {
		return
	}
	if err := s.managedPostgresUsageCollector.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		s.log.Error("managed postgres usage collector exited", "error", err)
	}
}

// runManagedPostgresSuspendTimeouts moves scale-to-zero databases onto their
// suspend timeout on its own loop, whether or not usage metering runs.
func (s *server) runManagedPostgresSuspendTimeouts(ctx context.Context) {
	if s.managedPostgres == nil {
		return
	}
	if err := s.managedPostgres.RunSuspendTimeoutSweeper(ctx, s.log); err != nil && !errors.Is(err, context.Canceled) {
		s.log.Error("managed postgres suspend timeout sweeper exited", "error", err)
	}
}

func (s *server) runManagedPostgresReconciler(ctx context.Context) {
	if s.managedPostgresReconciler == nil {
		return
	}
	if err := s.managedPostgresReconciler.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		s.log.Error("managed postgres reconciler exited", "error", err)
	}
}

func (s *server) runManagedPostgresBindingReconciler(ctx context.Context) {
	if s.managedPostgresBindingReconciler == nil {
		return
	}
	if err := s.managedPostgresBindingReconciler.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
		s.log.Error("managed postgres binding reconciler exited", "error", err)
	}
}
