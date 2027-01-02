package apidserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/appaccess"
	"github.com/onebox-faas/faas/pkg/apid/appwake"
	"github.com/onebox-faas/faas/pkg/apid/cronrun"
	"github.com/onebox-faas/faas/pkg/apid/edgerules"
	"github.com/onebox-faas/faas/pkg/apid/httpkit"
	"github.com/onebox-faas/faas/pkg/apid/object"
	"github.com/onebox-faas/faas/pkg/apid/orgbilling"
	"github.com/onebox-faas/faas/pkg/apid/release"
	"github.com/onebox-faas/faas/pkg/apid/releaseevents"
	"github.com/onebox-faas/faas/pkg/apid/trafficguard"
	"github.com/onebox-faas/faas/pkg/apid/trafficproblem"
	"github.com/onebox-faas/faas/pkg/auth/middleware"
	"github.com/onebox-faas/faas/pkg/billing"
	"github.com/onebox-faas/faas/pkg/billing/stripe"
	"github.com/onebox-faas/faas/pkg/cronexpr"
	"github.com/onebox-faas/faas/pkg/db"
	"github.com/onebox-faas/faas/pkg/events"
	"github.com/onebox-faas/faas/pkg/frameworkprofile"
	"github.com/onebox-faas/faas/pkg/logsanitize"
	"github.com/onebox-faas/faas/pkg/mail"
	"github.com/onebox-faas/faas/pkg/meter"
	"github.com/onebox-faas/faas/pkg/openapidiff"
	"github.com/onebox-faas/faas/pkg/safetext"
	"github.com/onebox-faas/faas/pkg/secretbox"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
	artifactstorage "github.com/onebox-faas/faas/pkg/storage"
	"github.com/onebox-faas/faas/pkg/webhook"
	"github.com/onebox-faas/faas/pkg/webhookdedupe"
	"github.com/onebox-faas/faas/pkg/wire"
	"github.com/onebox-faas/faas/pkg/workpolicy"
)

// dialFailureDetailMaxBytes bounds the error text folded into a dial-failure
// reason. The value can originate from a hostile DNS server, so it is both
// capped and normalized before it reaches a stored reason string.
const dialFailureDetailMaxBytes = 96

// --- apps CRUD --------------------------------------------------------------

// getApp returns one app by slug.
func (s *server) getApp(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	app, environment, problem := s.appEnvironmentSettings(w, r, acct, app, false)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	reads := s.readAppDetail(r, acct, app, environment.Slug)
	resp := reads.resp
	resp.Labels = reads.labels
	if environment.Slug != "" {
		resp.URL = projectEnvironmentWorkloadURL(environment.ID, app.ID)
		resp.CanonicalURL = resp.URL
		switch err := reads.liveErr; {
		case err == nil:
			resp.DeploymentAvailability = api.AppDeploymentAvailabilityLive
		case errors.Is(err, state.ErrNotFound):
			resp.DeploymentAvailability = api.AppDeploymentAvailabilityMissing
		default:
			api.WriteProblem(w, api.ErrCapacity("could not resolve environment deployment availability"))
			return
		}
		w.Header().Set(api.AppResourcePlanHeader, string(acct.Plan))
		writeJSON(w, http.StatusOK, resp)
		return
	}
	if err := reads.liveErr; err == nil {
		resp.DeploymentAvailability = api.AppDeploymentAvailabilityLive
	} else if errors.Is(err, state.ErrNotFound) {
		resp.DeploymentAvailability = api.AppDeploymentAvailabilityMissing
	} else {
		api.WriteProblem(w, api.ErrCapacity("could not resolve app deployment availability"))
		return
	}
	if err := reads.latestErr; errors.Is(err, state.ErrNotFound) && resp.Status == string(state.AppActive) {
		resp.Status = api.AppStatusUndeployed
	} else if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not resolve app deployment state"))
		return
	}
	if stats := reads.buildCache; stats.Eligible > 0 {
		resp.BuildCacheHitRatePct = float64(stats.Hits) * 100 / float64(stats.Eligible)
	}
	w.Header().Set(api.AppResourcePlanHeader, string(acct.Plan))
	writeJSON(w, http.StatusOK, withParkedDeployment(resp, reads.parked))
}

// appDetailReads are getApp's reads after authorization. Each needs only the
// app, so they run at once: one after another they cost the app page six
// round trips. An environment's view reads only the response, labels and its
// live deployment.
type appDetailReads struct {
	resp       api.AppResponse
	labels     map[string]string
	liveErr    error
	latestErr  error
	buildCache state.BuildCacheStats
	parked     state.Deployment
}

func (s *server) readAppDetail(r *http.Request, acct state.Account, app state.App, environment string) appDetailReads {
	ctx := r.Context()
	var out appDetailReads
	var wg sync.WaitGroup
	run := func(fn func()) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			fn()
		}()
	}
	run(func() { out.resp = s.appResponseWithContext(ctx, app, acct.Plan) })
	run(func() { out.labels = s.singleAppLabels(r, acct, app) })
	if environment != "" {
		_, out.liveErr = s.store.LiveDeploymentForScope(ctx, app.ID, environment)
		wg.Wait()
		return out
	}
	run(func() { _, out.liveErr = s.store.LiveDeployment(ctx, app.ID) })
	run(func() { _, out.latestErr = s.store.LatestDeployment(ctx, app.ID) })
	run(func() { out.parked = s.latestParkedDeployment(ctx, app) })
	if reader, ok := s.store.(interface {
		BuildCacheStatsForApp(context.Context, string, time.Time) (state.BuildCacheStats, error)
	}); ok {
		if stats, err := reader.BuildCacheStatsForApp(ctx, app.ID, time.Now().UTC().Add(-30*24*time.Hour)); err == nil {
			out.buildCache = stats
		}
	}
	wg.Wait()
	return out
}

// validateUpdateApp enforces the per-app cold-wake floor rules
// (ux_spec §6.5). Returns nil when the request is fine; otherwise a
// *Problem ready for api.WriteProblem. The gate runs before bounds
// checking because a 403 is the correct response on Free/Hobby
// regardless of the value the customer typed — the feature is
// tier-locked, not value-locked.
//
// Plan tier: only Pro/Scale may set MinInstances > 0 (403).
// Bounds: must be in [0, MaxConcurrency] (422).
//
// ADR-031 (tier-2 of the network roadmap): the egress allowlist is
// the second tier-locked knob. Same gate shape — only Pro/Scale may
// patch it (403 plan_egress_allowlist_not_allowed). Distinct
// failure modes warrant distinct codes so the CLI can branch:
//   - 403 plan_egress_allowlist_not_allowed  → Free/Hobby PATCH
//   - 400 egress_allowlist_too_long          → Pro/Scale but > cap
//   - 400 invalid_egress_allowlist           → a CIDR didn't parse,
//     or v6 (v1 is v4 only)
//
// The plan gate runs first (403 supersedes 400) so a Free account
// PATCHing a 64-entry list sees the plan error, not the size error.
//
// Returns *api.Problem instead of error to mirror cmd/apid/handlers.go
// buildApp, the established helper signature in this package.
// validateIdleTimeout keeps idle_timeout_s inside what the reaper applies:
// 0 means the plan default, otherwise [floor, plan default × 2] (spec
// §4.3). The reaper clamped out-of-range values silently, so the API
// stored and reported a timeout — -5, or 999999999 — that never took
// effect.
func validateIdleTimeout(v int, limits api.Limits) *api.Problem {
	if v == 0 {
		return nil
	}
	floor, ceiling := limits.IdleTimeoutBounds()
	if v < floor || v > ceiling {
		return api.ErrValidation(fmt.Sprintf("idle_timeout_s must be 0 (plan default) or %d..%d; got %d", floor, ceiling, v))
	}
	return nil
}

// validateWorkerPlan refuses a worker the plan cannot run
// (ADR-20261018101500 amendment 2026-10-31): a request that makes the app a
// worker on a plan without workers, or whose worker bounds pass the plan's
// running-worker cap. The pool would otherwise cap it silently, or on Free
// never start it.
func validateWorkerPlan(req *api.UpdateAppRequest, acct state.Account, limits api.Limits, app state.App) *api.Problem {
	mode := app.Manifest.ExecutionMode
	if req.ExecutionMode != nil {
		mode = *req.ExecutionMode
	}
	if mode != api.ExecutionModeWorker || (req.ExecutionMode == nil && req.WorkerReplicas == nil) {
		return nil
	}
	want := 1
	if req.WorkerReplicas != nil {
		// The package declares a float64 max (handlers_dashboard.go), so the
		// builtin is not reachable here.
		for _, n := range []int{req.WorkerReplicas.Min, req.WorkerReplicas.Max} {
			if n > want {
				want = n
			}
		}
	}
	if want > limits.WorkerReplicasMax {
		return api.ErrPlanWorkerReplicas(acct.Plan, limits.WorkerReplicasMax, want)
	}
	return nil
}

// validatePerInstanceConcurrency gates and bounds
// scaling_policy.per_instance_concurrency (ADR-20261022203523). Until the
// account is listed in FAAS_PER_INSTANCE_CONCURRENCY_ACCOUNTS the field is
// answered exactly like the unknown field it is to an N-1 apid. Keeping the
// stored value, or clearing it to 0, is always allowed, so a read-modify-write
// of another policy field never fails for an account that was delisted.
//
// A Data API app (its runtime's lifecycle hooks stored, or set by the same
// request) may declare up to the largest engine pool plus
// api.DataAPIPerInstanceHeadroom without the gate (ADR-20261022203523
// amendment 2): its instance's throughput is its pool's, so it scales out
// instead of shedding requests it cannot serve.
func validatePerInstanceConcurrency(requested int, acct state.Account, app state.App, req *api.UpdateAppRequest) *api.Problem {
	stored := 0
	if app.ScalingPolicy != nil {
		stored = app.ScalingPolicy.PerInstanceConcurrency
	}
	if requested != 0 && requested != stored && !api.PerInstanceConcurrencyEnabled(acct.ID) && !dataAPIPerInstanceAllowed(requested, app, req) {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
			"Invalid scaling policy", "unknown field(s): per_instance_concurrency")
	}
	return api.ValidatePerInstanceConcurrency(acct.Plan, requested)
}

// validateSpareInstances bounds scaling_policy.spare_instances
// (ADR-20261225153000). Keeping the stored value always works, so editing
// another policy field never fails after a downgrade; the scheduler caps what
// a stored value does.
func validateSpareInstances(sp *api.ScalingPolicy, plan api.Plan, app state.App, req *api.UpdateAppRequest) *api.Problem {
	if app.ScalingPolicy != nil && sp.SpareInstances == app.ScalingPolicy.SpareInstances {
		return nil
	}
	mode := app.Manifest.ExecutionMode
	if req.ExecutionMode != nil {
		mode = *req.ExecutionMode
	}
	if sp.SpareInstances > 0 && (app.WorkloadClass == state.WorkloadClassWorker || app.WorkloadClass == state.WorkloadClassJob ||
		(mode != "" && mode != api.ExecutionModeRequest)) {
		return api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
			"Invalid scaling policy",
			"spare_instances is for apps and functions that answer requests; use replicas or worker scaling for this app.")
	}
	maxInstances := api.MustLimitsFor(plan).MaxConcurrency
	configured := app.MaxConcurrency
	if req.MaxConcurrency != nil {
		configured = *req.MaxConcurrency
	}
	for _, bound := range []int{configured, sp.MaxInstances} {
		if bound > 0 {
			maxInstances = min(maxInstances, bound)
		}
	}
	return api.ValidateSpareInstances(plan, sp.SpareInstances, maxInstances)
}

// dataAPIPerInstanceAllowed reports whether a Data API app may declare
// requested without the per-instance concurrency gate.
func dataAPIPerInstanceAllowed(requested int, app state.App, req *api.UpdateAppRequest) bool {
	if requested < 1 || requested > api.DataAPIMaxPoolConnections+api.DataAPIPerInstanceHeadroom {
		return false
	}
	before, after := app.Manifest.BeforeCheckpoint, app.Manifest.AfterRestore
	if req != nil && req.BeforeCheckpoint != nil {
		before = req.BeforeCheckpoint
	}
	if req != nil && req.AfterRestore != nil {
		after = req.AfterRestore
	}
	return api.IsDataAPILifecycle(before, after)
}

func validateUpdateApp(req *api.UpdateAppRequest, acct state.Account, limits api.Limits, app state.App) *api.Problem {
	// An explicit min_instances is the floor even beside a scaling policy,
	// whose min_instances cannot say "not set". The store writes the policy's
	// floor over min_instances, so a policy copied from the app kept the old
	// floor: `app <slug> --min 0 --max-queue-depth 40` left 2 (PulseWatch F12).
	if req.MinInstances != nil && req.ScalingPolicy != nil {
		req.ScalingPolicy.MinInstances = *req.MinInstances
	}
	if app.Type == state.AppTypeAgents && req.ExecutionMode != nil && *req.ExecutionMode != api.ExecutionModeJob {
		return api.ErrValidation("this app only releases agents and has no process, so its execution mode cannot change")
	}
	if req.RetryPolicy != nil {
		if _, problem := marshalAppRetryPolicy(req.RetryPolicy); problem != nil {
			return problem
		}
	}
	if req.Visibility != nil {
		visibility := api.AppVisibility(*req.Visibility)
		if !visibility.Valid() {
			return api.ErrAppVisibilityInvalid(*req.Visibility)
		}
		if visibility == api.AppVisibilityInternal && !acct.Plan.InternalIngressAllowed() {
			return api.ErrPlanInternalIngressNotAllowed(acct.Plan)
		}
	}
	if req.IdleTimeoutS != nil {
		if prob := validateIdleTimeout(*req.IdleTimeoutS, limits); prob != nil {
			return prob
		}
	}
	if prob := validateWorkerPlan(req, acct, limits, app); prob != nil {
		return prob
	}
	// The app-wide edge bucket is a tightening-only runtime policy. Zero
	// restores the plan default; a positive override cannot exceed the plan
	// ceiling. Keep validation here so malformed direct store callers are still
	// protected by the database constraint as a second line of defense.
	if req.RequestRateLimitRPS != nil && (*req.RequestRateLimitRPS < 0 || *req.RequestRateLimitRPS > limits.RateLimitRPS) {
		return api.ErrValidation(fmt.Sprintf("request_rate_limit_rps must be 0..%d (0 restores the plan default); got %d", limits.RateLimitRPS, *req.RequestRateLimitRPS))
	}
	if req.RequestRateLimitBurst != nil && (*req.RequestRateLimitBurst < 0 || *req.RequestRateLimitBurst > limits.RateLimitBurst) {
		return api.ErrValidation(fmt.Sprintf("request_rate_limit_burst must be 0..%d (0 restores the plan default); got %d", limits.RateLimitBurst, *req.RequestRateLimitBurst))
	}
	if prob := oldTabProtectionProblem(app, req); prob != nil {
		return prob
	}
	if manifest, changed := mergedLifecycleManifest(app, req); changed {
		maxConcurrency := app.MaxConcurrency
		if req.MaxConcurrency != nil {
			maxConcurrency = *req.MaxConcurrency
		}
		if prob := lifecycleProblem(acct.Plan, manifest, maxConcurrency); prob != nil {
			return prob
		}
		if prob := lifecycleObserverLinkProblem(app.Slug, manifest); prob != nil {
			return prob
		}
	}
	if req.MinInstances == nil {
		// Lowering max_concurrency below the configured floor leaves a floor
		// the scheduler can never reach.
		if req.MaxConcurrency != nil && app.MinInstances > appMaxConcurrencyAfter(app, req, limits) {
			return minInstancesAboveMaxConcurrency(app.MinInstances, appMaxConcurrencyAfter(app, req, limits))
		}
	} else {
		if !acct.Plan.MinInstancesAllowed() {
			return api.ErrPlanMinInstancesNotAllowed(acct.Plan)
		}
		if *req.MinInstances < 0 || *req.MinInstances > limits.MaxConcurrency {
			return api.ErrInvalidMinInstances(*req.MinInstances, limits.MaxConcurrency)
		}
		if appMax := appMaxConcurrencyAfter(app, req, limits); *req.MinInstances > appMax {
			return minInstancesAboveMaxConcurrency(*req.MinInstances, appMax)
		}
		// ADR-071 §Decision 5: per-plan MaxMinInstances cap
		// (Hobby 1, Pro 3, Scale 10). Tighter than MaxConcurrency
		// to protect the §6.2-2 RAM ceiling from a single API
		// call pinning a large fraction of the box.
		if *req.MinInstances > acct.Plan.MaxMinInstances() {
			return api.ErrMaxMinInstancesExceeded(*req.MinInstances, acct.Plan.MaxMinInstances())
		}
	}
	// Issue #1056 / ADR-074: customer-facing paused warm-pool size.
	// Plan gate runs before shape validation for non-zero values so Free
	// customers receive the feature-gate response. The bound uses the
	// post-PATCH max_concurrency when both knobs are changed together.
	if req.WarmPoolSize != nil {
		if *req.WarmPoolSize > 0 && !acct.Plan.WarmPoolAllowed() {
			return api.NewProblem(http.StatusForbidden,
				api.CodePlanWarmPoolNotAllowed,
				"Warm-pool capacity is not allowed on this plan",
				"Free tier does not support per-app warm pools; upgrade to Hobby or higher.").WithDocs("https://gregale.dev/docs/plans")
		}
		effectiveMaxConcurrency := app.MaxConcurrency
		if req.MaxConcurrency != nil {
			effectiveMaxConcurrency = *req.MaxConcurrency
		}
		if *req.WarmPoolSize < 0 || *req.WarmPoolSize > effectiveMaxConcurrency {
			return api.NewProblem(http.StatusUnprocessableEntity,
				api.CodeInvalidWarmPoolSize,
				"Invalid warm_pool_size",
				fmt.Sprintf("warm_pool_size must be in [0, %d] (max_concurrency); got %d", effectiveMaxConcurrency, *req.WarmPoolSize)).
				WithLimit(int64(effectiveMaxConcurrency), int64(*req.WarmPoolSize))
		}
	} else if req.MaxConcurrency != nil && app.WarmPoolSize > *req.MaxConcurrency {
		// Keep the cross-column database CHECK customer-visible when a
		// max-concurrency reduction would strand the existing pool size.
		return api.NewProblem(http.StatusUnprocessableEntity,
			api.CodeInvalidWarmPoolSize,
			"Invalid max_concurrency for warm_pool_size",
			fmt.Sprintf("max_concurrency must be at least the current warm_pool_size (%d); got %d", app.WarmPoolSize, *req.MaxConcurrency)).
			WithLimit(int64(*req.MaxConcurrency), int64(app.WarmPoolSize))
	}
	if req.EgressAllowlist != nil {
		// Plan tier first: a Free PATCH must surface 403 even
		// if the request would otherwise be a malformed 400.
		if !acct.Plan.EgressAllowlistAllowed() {
			return api.ErrPlanEgressAllowlistNotAllowed(acct.Plan)
		}
		// Issue #679 / PR-B / ADR-082: per-account additive
		// budget widens the effective cap for THIS account only.
		// 0 (the default) = plan cap alone, preserves pre-PR-B
		// behaviour. The ceiling is enforced at the admin
		// handler (api.ErrAccountEgressAllowlistExtraOutOfRange);
		// the validator is the read side and trusts the
		// stored value.
		maxSize := acct.Plan.EgressAllowlistMaxSize() + acct.EgressAllowlistExtra
		if len(*req.EgressAllowlist) > maxSize {
			return api.ErrEgressAllowlistTooLong(len(*req.EgressAllowlist), maxSize)
		}
		// Per-entry shape: every CIDR must ParsePrefix as either v4
		// or v6 (ADR-032 — the v6 mirror), with a non-zero mask. The
		// Postgres cidr[] TRIGGER `apps_egress_allowlist_cidr`
		// (migration 00033) rejects families outside {4,6} and any
		// /0 at write time — catching it here just gives a more
		// operator-friendly error message naming the bad entry. The
		// `Bits() == 0` reject is shared with the DB trigger so a
		// future /0 rejection in either layer cannot quietly
		// disagree.
		//
		// PR-C (ADR-031+032 follow-up): beyond the bare shape check,
		// this loop now also (a) rewrites the v4-mapped v6 form
		// (RFC 4291 §2.5.5.2 — `::ffff:0:0/96` block) to its v4
		// form so the persisted row never carries a "::ffff:"
		// prefix and the read-back is consistent across plans, and
		// (b) de-duplicates entries AFTER canonicalisation so
		// `1.2.3.0/24` and `::ffff:1.2.3.0/120` collapse to one
		// entry. Insertion order is first-seen-wins — the surviving
		// entries keep the order they were submitted in. When the
		// canonicalised list differs from the input (rewrite OR
		// dedup), `req.EgressAllowlist` is replaced so the
		// downstream conversion at updateApp sees canonical strings
		// — without that replacement, the second parse would
		// silently resurrect the v4-mapped form on the wire.
		canonicalised := make([]netip.Prefix, 0, len(*req.EgressAllowlist))
		seen := make(map[string]struct{}, len(*req.EgressAllowlist))
		// dirty tracks whether ANY entry had its string form
		// changed (v4-mapped rewrite) OR was dropped (dedup). The
		// downstream `len(canonicalised) != len(input)` check
		// alone is not enough — a single-entry input that
		// canonicalises but doesn't dedup has the same length
		// before and after. Without this flag, the rewritten
		// string never replaces the original on req, and the
		// second parse at updateApp silently resurrects the
		// pre-canonical form on the wire.
		dirty := false
		for _, raw := range *req.EgressAllowlist {
			prefix, err := netip.ParsePrefix(raw)
			if err != nil {
				// Prod hunt r93: a hostname answered with Go's
				// netip.ParsePrefix error text.
				return api.ErrInvalidEgressAllowlist(raw, egressAllowlistParseError(raw))
			}
			if prefix.Bits() == 0 {
				// "parse failed" for a valid CIDR read as a typo (prod
				// hunt r58). /0 is every address: no allowlist at all.
				return api.ErrInvalidEgressAllowlist(raw, errors.New("a /0 entry allows every address; `gregale app <slug> egress-allowlist clear` removes the allowlist instead"))
			}
			// Allowlisted destinations skip the SMTP block, the port
			// policy and the DNS gate, so 0.0.0.0/1 plus 128.0.0.0/1
			// lifted every abuse control for the whole internet (bug hunt
			// 2026-10-28 H51). Entries may be at most a v4 /8 or v6 /32.
			if prefix.Addr().Is4() && prefix.Bits() < 8 || !prefix.Addr().Is4() && !prefix.Addr().Is4In6() && prefix.Bits() < 32 {
				return api.ErrInvalidEgressAllowlist(raw, errors.New("prefix is broader than a v4 /8 or v6 /32"))
			}
			// v4-mapped v6 → v4. RFC 4291 §2.5.5.2: ::ffff:0:0/96
			// is the v4-mapped block; any prefix inside that block
			// (bits >= 96) is a v4 prefix translated to v6 form.
			// Rewrite to the canonical v4 form. The DB trigger
			// holds the v4 /0 floor; the handler catches "wider
			// than /8" here so the operator gets a more actionable
			// message than a generic Postgres constraint error.
			if prefix.Addr().Is4In6() && prefix.Bits() >= 96 {
				v4Bits := prefix.Bits() - 96
				if v4Bits < 8 {
					return api.ErrInvalidEgressAllowlist(raw,
						errors.New("v4-mapped prefix maps to v4 /0..7"))
				}
				// Unmap() strips the ::ffff: prefix from the v6
				// representation so the resulting prefix is a true
				// v4 prefix (Is4() returns true, Is4In6() returns
				// false, prefix.String() renders without `::`).
				// Without the Unmap, Masked().Addr() returns the
				// v6 form (e.g. `::ffff:1.2.3.0`) and the rewrite
				// silently produces `::/24` instead of `1.2.3.0/24`.
				prefix = netip.PrefixFrom(prefix.Masked().Addr().Unmap(), v4Bits).Masked()
				dirty = true
			}
			// A range apps can never reach (RFC1918, link-local and the
			// rest of the platform denylist) was saved and reported as
			// "updated", though no allowlist opens it (prod hunt r58:
			// 10.0.0.0/8). Only new entries are refused, so an app that
			// already holds one can still change its list. Held entries
			// compare masked: 10.0.0.1/8 resubmits the stored 10.0.0.0/8.
			if blocked, ok := egressAllowlistBlockedRange(prefix); ok && !slices.ContainsFunc(app.EgressAllowlist, func(h netip.Prefix) bool { return h.Masked() == prefix.Masked() }) {
				return api.ErrInvalidEgressAllowlist(raw, fmt.Errorf("it is inside %s, which apps can never reach; an allowlist entry does not open it (see https://gregale.dev/docs/egress-denylist)", blocked))
			}
			key := prefix.String()
			if _, ok := seen[key]; ok {
				dirty = true // dedup drop counts as a change.
				continue
			}
			seen[key] = struct{}{}
			canonicalised = append(canonicalised, prefix)
		}
		if dirty {
			rewritten := make([]string, len(canonicalised))
			for i, p := range canonicalised {
				rewritten[i] = p.String()
			}
			req.EgressAllowlist = &rewritten
		}
	}
	// ADR-361: extra egress ports. Normalized in place so the store gets
	// the canonical form (sorted, no base ports).
	if req.EgressPorts != nil {
		normalized, problem := api.NormalizeEgressPorts(acct.Plan, *req.EgressPorts)
		if problem != nil {
			return problem
		}
		req.EgressPorts = &normalized
	}
	// Issue #169 / #172: per-app reactive scale-up trigger. Plan
	// gates run first (403 supersedes 422) so a Free account
	// PATCHing an invalid value surfaces the gate error, not the
	// bounds error. RPS is Hobby+ (Free is single-concurrency and
	// can't grow beyond 1); CPU is Pro+ (Hobby's cost band is too
	// tight for "scale on CPU without a min_instances floor").
	if req.AutoscaleTargetRPS != nil {
		if !acct.Plan.ScaleUpTargetRPSAllowed() {
			return api.NewProblem(http.StatusForbidden,
				api.CodePlanScaleUpNotAllowed,
				"Autoscale target RPS is not allowed on this plan",
				"Free tier does not support per-app autoscaling; upgrade to Hobby or higher.").WithDocs("https://gregale.dev/docs/plans")
		}
		// 0 is the explicit-disable form (the Set bit is set, so
		// the column gets overwritten to 0). Negative values are
		// still rejected — 422 invalid_autoscale_target_rps.
		if *req.AutoscaleTargetRPS < 0 {
			return api.NewProblem(http.StatusUnprocessableEntity,
				api.CodeInvalidAutoscaleTargetRPS,
				"Invalid autoscale target RPS",
				fmt.Sprintf("autoscale_target_rps must be >= 0 (0 = disable); got %d", *req.AutoscaleTargetRPS))
		}
	}
	if req.AutoscaleTargetCPUPct != nil {
		if !acct.Plan.ScaleUpTargetCPUAllowed() {
			return api.NewProblem(http.StatusForbidden,
				api.CodePlanScaleUpNotAllowed,
				"Autoscale target CPU%% is not allowed on this plan",
				"Autoscale target CPU%% requires Pro or Scale; upgrade to a paid tier.").WithDocs("https://gregale.dev/docs/plans")
		}
		// 0 is the explicit-disable form; values outside [1, 100]
		// are invalid (PG CHECK enforces this as a second-layer
		// defense).
		if *req.AutoscaleTargetCPUPct != 0 && (*req.AutoscaleTargetCPUPct < 1 || *req.AutoscaleTargetCPUPct > 100) {
			return api.NewProblem(http.StatusUnprocessableEntity,
				api.CodeInvalidAutoscaleTargetCPU,
				"Invalid autoscale target CPU%%",
				fmt.Sprintf("autoscale_target_cpu_pct must be 0 (disable) or in [1, 100]; got %d", *req.AutoscaleTargetCPUPct))
		}
	}
	// Issue #471 / ADR-047: per-app streaming flag. The plan gate
	// runs after the bounds checks above so a Free customer
	// PATCHing true receives a 403 plan_streaming_not_allowed
	// (the action is forbidden for this account), not a 422
	// bounds error. The plan default is applied at create time
	// (cmd/apid/handlers.go::buildApp), so a Hobby customer
	// PATCHing nil is a no-op (the Set bit is unset in updateApp's
	// UpdateAppParams call below).
	if req.StreamingEnabled != nil && *req.StreamingEnabled {
		if !acct.Plan.StreamingResponseAllowed() {
			return api.NewProblem(http.StatusForbidden,
				api.CodePlanStreamingNotAllowed,
				"Streaming responses are not allowed on this plan",
				"Free tier does not support per-app streaming; upgrade to Hobby or higher.").WithDocs("https://gregale.dev/docs/plans")
		}
	}
	// Issue #676 / ADR-080: per-app raw-bytes Upgrade bridge flag.
	// Same plan-gate shape as streaming — Free + true = 403
	// plan_websocket_not_allowed. Free is the abuse-floor tier where
	// a single long-lived WS would pin a wake past wake_idle_timeout,
	// so the gate is fail-closed at create AND PATCH time (no override
	// path). A Hobby/Pro/Scale customer may PATCH true → false to
	// opt out (a synchronous JSON API that does not want long-poll
	// pinning); the false direction needs no gate.
	if req.WebSocketEnabled != nil && *req.WebSocketEnabled {
		if !acct.Plan.WebSocketResponseAllowed() {
			return api.NewProblem(http.StatusForbidden,
				api.CodePlanWebSocketNotAllowed,
				"WebSocket / Upgrade traffic is not allowed on this plan",
				"Free tier does not support per-app WebSocket; upgrade to Hobby or higher.").WithDocs("https://gregale.dev/docs/plans")
		}
	}
	// ADR-093: per-route observability opt-in. Same plan-gate
	// shape as WebSocket above — Free + true = 403
	// plan_route_metrics_not_allowed. The per-app route cap (50)
	// + __route_other__ overflow bounds the cardinality regardless
	// of the customer's traffic shape, but Free is the abuse-floor
	// tier where per-route rollups would not have a budget
	// alongside the per-app rollups. Hobby+ customers may PATCH
	// true → false to opt out (a small app that does not want
	// per-route cardinality on the box); the false direction
	// needs no gate.
	if req.RouteMetricsEnabled != nil && *req.RouteMetricsEnabled {
		if !acct.Plan.RouteMetricsResponseAllowed() {
			return api.NewProblem(http.StatusForbidden,
				api.CodePlanRouteMetricsNotAllowed,
				"Per-route metrics are not allowed on this plan",
				"Free tier does not support per-route observability; upgrade to Hobby or higher.").WithDocs("https://gregale.dev/docs/plans")
		}
	}
	// Only-allow-declared-routes is deliberately plan-agnostic: the gateway
	// rejects invalid paths before wake, reducing work for every tier.
	// Validate explicit route declarations here so malformed patterns never
	// reach the matcher. An empty list means "use the imported OpenAPI document".
	if req.DeclaredRoutes != nil {
		routes := *req.DeclaredRoutes
		if len(routes) > 50 {
			return api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
				"Too many declared routes", "declared_routes may contain at most 50 entries")
		}
		validMethods := map[string]struct{}{"GET": {}, "POST": {}, "PUT": {}, "PATCH": {}, "DELETE": {}, "OPTIONS": {}, "HEAD": {}, "CONNECT": {}, "TRACE": {}}
		for _, route := range routes {
			path := strings.TrimSpace(route.Path)
			if path == "" || !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "?#") {
				return api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
					"Invalid declared route", fmt.Sprintf("declared route path %q must be an absolute path without query or fragment", route.Path))
			}
			if len(route.Methods) == 0 {
				return api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
					"Invalid declared route", fmt.Sprintf("declared route %q must include at least one HTTP method", path))
			}
			for _, rawMethod := range route.Methods {
				method := strings.ToUpper(strings.TrimSpace(rawMethod))
				if _, ok := validMethods[method]; !ok {
					return api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
						"Invalid declared route method", fmt.Sprintf("method %q on declared route %q is not supported", rawMethod, path))
				}
			}
		}
	}
	// Issue #470 / ADR-055: per-app two-tier-snapshot flag. Same
	// plan-gate shape as streaming — Free/Hobby + true = 403
	// plan_warm_snapshot_not_allowed. Out-of-range thresholds =
	// 422 invalid_warm_snapshot_min_* (the SQL CHECK rejects the
	// same range, but the apid layer catches it first so the
	// customer sees a clean validation error).
	if req.WarmSnapshotEnabled != nil && *req.WarmSnapshotEnabled {
		if !acct.Plan.WarmSnapshotAllowed() {
			return api.NewProblem(http.StatusForbidden,
				api.CodePlanWarmSnapshotNotAllowed,
				"Warm-tier snapshots are not allowed on this plan",
				"Free and Hobby tiers do not support per-app warm snapshots; upgrade to Pro or higher.").WithDocs("https://gregale.dev/docs/plans")
		}
	}
	// Issue #560: per-app require_authn opt-in. Same plan-gate
	// shape as the warm-snapshot / streaming gates — Free/Hobby +
	// true = 403 plan_require_authn_not_allowed. The default
	// stays false (column default + create-time default), so
	// every existing customer keeps being public-by-default and
	// a Free customer's PATCH-true surfaces as the gate error
	// before any SQL write. Cross-account token scope is
	// enforced by the gatewayd-internal authz branch, not here
	// — the PATCH endpoint only checks plan eligibility, not
	// future request authenticity.
	if req.RequireAuthn != nil && *req.RequireAuthn {
		if !acct.Plan.RequireAuthnAllowed() {
			return api.NewProblem(http.StatusForbidden,
				api.CodePlanRequireAuthnNotAllowed,
				"Per-deployment authentication is not allowed on this plan",
				"Free and Hobby tiers do not support per-app require_authn; upgrade to Pro or higher.").WithDocs("https://gregale.dev/docs/plans")
		}
	}
	if req.ConsumerAuthMode != nil {
		if *req.ConsumerAuthMode != api.ConsumerAuthModeOptional && *req.ConsumerAuthMode != api.ConsumerAuthModeRequired {
			return api.ErrInvalidConsumerAuthMode(*req.ConsumerAuthMode)
		}
		if *req.ConsumerAuthMode == api.ConsumerAuthModeRequired && acct.Plan.ConsumerKeysPerApp() == 0 {
			return api.ErrConsumerKeysNotAllowed(acct.Plan)
		}
	}
	if req.PlatformTenantRequired != nil && *req.PlatformTenantRequired && acct.Plan.ConsumerKeysPerApp() == 0 {
		return api.ErrPlanPlatformTenantRequiredNotAllowed(acct.Plan)
	}
	// ADR-124: per-app wire-protocol selector. Same plan-gate
	// shape as the streaming / require_authn gates above — Free +
	// "grpc" = 403 plan_app_protocol_grpc_not_allowed. The
	// closed-set CHECK apps_app_protocol_chk (migration 00382)
	// catches out-of-set values at the SQL layer; the apid
	// layer returns 400 app_protocol_invalid so the customer
	// sees a clean validation error before any SQL write.
	// http1 / http2 are universal and not gated here. The
	// default is "http1" (Plan.AppProtocolDefault) so a Free
	// customer PATCHing nil is a no-op (the Set bit is unset
	// in updateApp's UpdateAppParams call below).
	if req.AppProtocol != nil {
		if !api.IsValidAppProtocol(*req.AppProtocol) {
			return api.NewProblem(http.StatusBadRequest,
				api.CodeAppProtocolInvalid,
				"Invalid app_protocol",
				"app_protocol must be one of: http1, http2, grpc")
		}
		if *req.AppProtocol == api.AppProtocolGRPC &&
			!acct.Plan.AppProtocolAllowed(api.AppProtocolGRPC) {
			return api.NewProblem(http.StatusForbidden,
				api.CodePlanAppProtocolGrpcNotAllowed,
				"Per-app gRPC wire protocol is not allowed on this plan",
				"Free tier does not support app_protocol='grpc'; upgrade to Hobby or higher.")
		}
	}
	if req.WarmSnapshotMinRequests != nil {
		v := *req.WarmSnapshotMinRequests
		if v < 1 || v > 100 {
			return api.NewProblem(http.StatusUnprocessableEntity,
				api.CodeInvalidWarmSnapshotMinRequests,
				"Invalid warm_snapshot_min_requests",
				fmt.Sprintf("warm_snapshot_min_requests must be in [1, 100]; got %d", v)).WithDocs("https://gregale.dev/docs/scale-to-zero#warm-snapshots-opt-in-pro-and-scale")
		}
	}
	if req.WarmSnapshotMinMs != nil {
		v := *req.WarmSnapshotMinMs
		if v < 100 || v > 60000 {
			return api.NewProblem(http.StatusUnprocessableEntity,
				api.CodeInvalidWarmSnapshotMinMs,
				"Invalid warm_snapshot_min_ms",
				fmt.Sprintf("warm_snapshot_min_ms must be in [100, 60000]; got %d", v)).WithDocs("https://gregale.dev/docs/scale-to-zero#warm-snapshots-opt-in-pro-and-scale")
		}
	}
	// Issue #475: per-app eviction_priority tier. The validation
	// chain runs in this order so the customer sees the most
	// specific error first:
	//
	//  1. Bounds: only 'best_effort' and 'reserved' are legal.
	//     422 validation_failed for anything else (SQL CHECK
	//     catches the same closed set, but the apid layer
	//     intercepts so the customer sees a clean error).
	//  2. Plan gate: Free PATCH 'reserved' returns 403
	//     plan_eviction_priority_reserved_not_allowed. The plan
	//     DOES unlock 'best_effort' (the pre-#475 default), so
	//     PATCH 'best_effort' is always allowed (any plan may
	//     go in either direction once the cap is unlocked).
	//  3. Per-account cap: Hobby 1, Pro 2, Scale 4. 422
	//     plan_eviction_priority_reserved_quota when the cap is
	//     reached. Counts APPS (not instances) — a single
	//     reserved app with 5 concurrent instances counts as 1.
	//     The cap is computed against the post-PATCH state
	//     (existing reserved apps + 1 if the current app is
	//     flipping up, 0 if it's already reserved).
	//
	// The cap run is NOT under an apps-row FOR UPDATE lock here
	// (the existing warm-snapshot / streaming flags don't lock
	// either). The plan caps are advisory: a racing PATCH from
	// the same account could land one extra reserved app. The
	// financial model's per-account RAM cap (47,600 MB) is the
	// hard backstop so a cap race costs nothing on the box.
	if req.EvictionPriority != nil {
		v := *req.EvictionPriority
		if v != string(api.EvictionPriorityBestEffort) && v != string(api.EvictionPriorityReserved) {
			return api.NewProblem(http.StatusUnprocessableEntity,
				api.CodeValidation,
				"Invalid eviction_priority",
				fmt.Sprintf("eviction_priority must be 'best_effort' or 'reserved'; got %q", v))
		}
		if v == string(api.EvictionPriorityReserved) {
			if !acct.Plan.EvictionPriorityReservedAllowed() {
				return api.ErrPlanEvictionPriorityReservedNotAllowed(acct.Plan)
			}
			// Per-account cap. Skip the read when the value
			// is already 'reserved' on the current app — the
			// PATCH is a no-op and the cap is unchanged.
			// app is loaded later (loadApp); we read it once
			// here and pass it through to the audit-block.
		}
	}
	// CORS improvements D1: per-app default CORS opt-in.
	// Same grammar as EdgeRuleCORSAction.AllowOrigins
	// (literal origin, https://*.example.com subdomain
	// wildcard, https://host:* port wildcard, or '*' —
	// the latter rejected when AllowCredentials would be
	// true, which doesn't apply on the default path because
	// credentials are never set there). The validator
	// re-uses CorsOriginPattern so a PATCH can never land
	// a value that the gateway hot path would silently
	// reject on miss. Opting in with an empty / nil
	// origins list is a 422 — the customer's stated
	// intent (default-on) contradicts the empty allowlist
	// and a 200 there would be a confusing silent no-op.
	if req.CORSDefaultEnabled != nil && *req.CORSDefaultEnabled {
		if req.CORSDefaultOrigins == nil || len(*req.CORSDefaultOrigins) == 0 {
			return api.NewProblem(http.StatusUnprocessableEntity,
				api.CodeValidation,
				"Invalid cors_default_origins",
				"cors_default_origins must be a non-empty list when cors_default_enabled is true")
		}
		for _, o := range *req.CORSDefaultOrigins {
			if !api.CorsOriginPattern.MatchString(o) {
				return api.NewProblem(http.StatusUnprocessableEntity,
					api.CodeValidation,
					"Invalid cors_default_origins",
					fmt.Sprintf("cors_default_origins entry %q does not match the origin grammar (scheme://host[:port], '*', or 'scheme://*.host[:port]' / 'scheme://host:*')", o))
			}
		}
	}
	// Issue #477 / ADR-079 + ADR-118: per-app public_auth
	// (open|bearer|basic|ip_allowlist). Plan-gated upstream:
	// apid returns 403 plan_public_auth_{bearer,basic,
	//ip_allowlist}_not_allowed when the customer's plan
	// lacks the gate. The bearer path re-uses the
	// require_authn chain (apps:read scope on the app's
	// owning account) so the gate is Hobby+; basic adds a
	// secretbox seal + per-app unseal and is Pro+;
	// ip_allowlist is a per-app CIDR list (mirrors egress
	// schema) and is also Pro+ — Hobby/Free use edge rules
	// (kind='ip') for the abuse-floor posture (ADR-091).
	// 'open' is always allowed (the pre-#477 default).
	// Validation runs FIRST (closed-enum + length bounds)
	// so a Free customer who tries PATCH mode='weird' gets
	// a 422 invalid_public_auth_mode rather than a
	// confusing 403 plan_public_auth_*_not_allowed.
	if req.PublicAuth != nil {
		if prob := req.PublicAuth.Validate(); prob != nil {
			return prob
		}
		switch req.PublicAuth.Mode {
		case api.AppPublicAuthModeBearer:
			if !acct.Plan.PublicAuthBearerAllowed() {
				return api.ErrPlanPublicAuthBearerNotAllowed(acct.Plan)
			}
		case api.AppPublicAuthModeBasic:
			if !acct.Plan.PublicAuthBasicAllowed() {
				return api.ErrPlanPublicAuthBasicNotAllowed(acct.Plan)
			}
		case api.AppPublicAuthModeIPAllowlist:
			// ADR-118: plan tier first — Free/Hobby + non-pip
			// cap surfaces 403 even when the rest of the
			// body looks valid. The closed-enum validator in
			// dto.go already rejected unknown mode strings
			// (422 invalid_public_auth_mode) AND
			// mode='ip_allowlist' with an empty list (422
			// invalid_public_auth_mode — empty list is
			// not a valid ip_allowlist body).
			if !acct.Plan.PublicAuthIPAllowlistAllowed() {
				return api.ErrPlanPublicAuthIPAllowlistNotAllowed(acct.Plan)
			}
			// ADR-118 cap: enforce against the WIRE length
			// BEFORE dedup, in this same switch arm so
			// plan-gate → cap → parse → dedup run in source
			// order (a customer cannot submit cap+1 entries
			// with N-1 duplicates and have the deduped
			// result bypass the cap). Mirrors
			// handlers_ext.go:113-116 (egress cap before
			// egress dedup). Pro 16, Scale 64. Additive
			// per-account budget does NOT apply (per-app
			// cap only).
			maxEntries := acct.Plan.PublicAuthIPAllowlistMaxEntries()
			if len(req.PublicAuth.IPAllowlist) > maxEntries {
				return api.ErrPublicAuthIPAllowlistTooLong(
					len(req.PublicAuth.IPAllowlist), maxEntries)
			}
			// ADR-118 parse + dedup. Lives inside the
			// switch arm (rather than at the bottom of
			// validateUpdateApp) so the cap check above
			// runs against the wire form BEFORE this loop
			// rewrites it. NO v4-mapped-v6 rewrite — the
			// DB trigger rejects families outside {4,6}
			// outright. NO /8 floor — ingress is per-
			// customer-list, no operator-side abuse band
			// at the handler. Insertion order is first-
			// seen-wins. Empty-list mode flip (arm-then-
			// add) is the gateway's loud 500 posture
			// (operator misconfig), not a handler concern.
			if len(req.PublicAuth.IPAllowlist) > 0 {
				canonicalised := make([]string, 0, len(req.PublicAuth.IPAllowlist))
				seen := make(map[string]struct{}, len(req.PublicAuth.IPAllowlist))
				for _, raw := range req.PublicAuth.IPAllowlist {
					prefix, err := netip.ParsePrefix(raw)
					if err != nil || prefix.Bits() == 0 {
						return api.ErrInvalidPublicAuthIPAllowlist(raw,
							errOrZero("parse failed", err))
					}
					// Reject v4-mapped-v6 (RFC 4291
					// §2.5.5.2). The DB trigger would
					// 23514 this anyway — catching it
					// here gives the operator a friendlier
					// error name.
					if prefix.Addr().Is4In6() {
						return api.ErrInvalidPublicAuthIPAllowlist(raw,
							errors.New("v4-mapped prefix not allowed; use the v4 form"))
					}
					key := prefix.String()
					if _, ok := seen[key]; ok {
						continue
					}
					seen[key] = struct{}{}
					canonicalised = append(canonicalised, key)
				}
				// Always replace the wire form so the
				// audit + downstream conversion see
				// canonical strings. ParsePrefix can
				// canonicalise the textual form (e.g.
				// 10.0.0.5/8 → 10.0.0.0/8) even when
				// no dedup dropped entries.
				req.PublicAuth.IPAllowlist = canonicalised
			}
		}
	}
	// Issue #462 / ADR-058: per-app scaling policy (PR-A persists
	// + Hobby+ tier-up; PR-C wires the engine; PR-D carves out the
	// worker-class branch). The DTO uses value semantics so the
	// wire form allows `{}` (zero-value policy = "scale to zero,
	// the v1 contract"). The Set bit distinguishes "don't touch
	// the jsonb column" (nil pointer) from "explicit zero policy"
	// (non-nil with all-zero fields). The worker-class carve-out
	// runs separately in updateApp after loadApp surfaces the
	// per-app WorkloadClass.
	if req.ScalingPolicy != nil {
		sp := req.ScalingPolicy
		// Strict UnmarshalJSON: a typo on the wire (e.g. `min_instance`
		// vs `min_instances`) must surface as 422 validation_failed
		// rather than silently dropping the field. The unknown-field
		// check runs FIRST so a malformed shape doesn't drown in
		// downstream cooldown / bounds errors.
		if sp.HasUnknownFields() {
			return api.NewProblem(http.StatusUnprocessableEntity,
				api.CodeValidation,
				"Invalid scaling policy",
				fmt.Sprintf("unknown field(s): %s", strings.Join(sp.UnknownFields(), ", ")))
		}
		sp.ClearUnknownFields()
		if sp.ConcurrencyOverflow != "" &&
			sp.ConcurrencyOverflow != api.ConcurrencyOverflowQueue &&
			sp.ConcurrencyOverflow != api.ConcurrencyOverflowDrop {
			return api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
				"Invalid scaling policy",
				fmt.Sprintf("concurrency_overflow=%q must be %q or %q", sp.ConcurrencyOverflow, api.ConcurrencyOverflowQueue, api.ConcurrencyOverflowDrop))
		}
		if sp.MaxQueueWaitMS < 0 || sp.MaxQueueWaitMS > api.MaxConcurrencyQueueWaitMS {
			return api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
				"Invalid scaling policy",
				fmt.Sprintf("max_queue_wait_ms must be between 0 and %d", api.MaxConcurrencyQueueWaitMS))
		}
		if sp.MaxQueueDepth < 0 || (sp.MaxQueueDepth > 0 && sp.MaxQueueDepth > api.ConcurrencyQueueMaxDepthForPlan(acct.Plan)) {
			return api.NewProblem(http.StatusUnprocessableEntity,
				api.CodeValidation,
				"Invalid scaling policy",
				fmt.Sprintf("max_queue_depth must be between 0 and %d for the %s plan", api.ConcurrencyQueueMaxDepthForPlan(acct.Plan), acct.Plan))
		}
		if sp.WakeMaxQueueDepth < 0 || (sp.WakeMaxQueueDepth > 0 && sp.WakeMaxQueueDepth > api.WakeQueueMaxDepthForPlan(acct.Plan)) {
			return api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
				"Invalid scaling policy",
				fmt.Sprintf("wake_max_queue_depth must be between 0 and %d for the %s plan", api.WakeQueueMaxDepthForPlan(acct.Plan), acct.Plan))
		}
		if sp.WakeMaxQueueWaitSeconds < 0 || sp.WakeMaxQueueWaitSeconds > api.WakeQueueMaxWaitSeconds {
			return api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
				"Invalid scaling policy",
				fmt.Sprintf("wake_max_queue_wait_seconds must be between 0 and %d", api.WakeQueueMaxWaitSeconds))
		}
		if problem := validatePerInstanceConcurrency(sp.PerInstanceConcurrency, acct, app, req); problem != nil {
			return problem
		}
		if problem := validateSpareInstances(sp, acct.Plan, app, req); problem != nil {
			return problem
		}
		// Worker-class carve-out (PR-D): live here in the validator
		// (rather than at the call site in updateApp) so an
		// unknown-field error surfaces before the workload-class
		// error when the wire body has both. The signal source
		// (`pkg/vmmd/activity.ActivityTracker`) counts in-flight
		// HTTP requests; a worker has none, so the metric is
		// forever 0 and the engine would never admit. PR-D closes
		// the engine-side bypass.
		if sp.Target != nil {
			switch sp.Target.Metric {
			case "concurrent_requests":
				if app.WorkloadClass == state.WorkloadClassWorker {
					return api.ErrScalingTargetIncompatibleWithWorkloadClass("concurrent_requests")
				}
			case "queue_depth", "queue_lag":
				// A request that also makes the app a worker or job is judged
				// on that mode (ADR-20261018101500 amendment 2026-10-27).
				mode := app.Manifest.ExecutionMode
				if req.ExecutionMode != nil {
					mode = *req.ExecutionMode
				}
				if app.WorkloadClass != state.WorkloadClassWorker &&
					app.WorkloadClass != state.WorkloadClassJob &&
					mode != api.ExecutionModeWorker &&
					mode != api.ExecutionModeJob {
					return api.ErrScalingTargetIncompatibleWithWorkloadClass(sp.Target.Metric)
				}
			}
		}
		// ADR-198: schedules are validated BEFORE the plan gates so an
		// unparseable cron is a 422 about the cron rather than a 403
		// about a floor the customer cannot reach anyway.
		if problem := api.ValidateScalingSchedules("schedules", sp.Timezone, sp.Schedules); problem != nil {
			return problem
		}
		// ADR-198: every min_instances gate below reads the MAXIMUM
		// REACHABLE floor, not the static field. A schedule buys the
		// same warm capacity min_instances does, so gating only the
		// static value would let `min_instances: 0` plus a schedule of
		// `min_instances: 3` walk through the Free rejection and the
		// per-plan cap alike.
		reachableMin := sp.MaxReachableMinInstances()
		// Plan gates first (403 supersedes 422): a Free customer
		// patching a valid policy still sees the plan error.
		if reachableMin > 0 && !acct.Plan.MinInstancesAllowed() {
			return api.ErrPlanMinInstancesNotAllowed(acct.Plan)
		}
		if sp.MaxInstances > 0 && !acct.Plan.MaxInstancesAllowed() {
			return api.ErrPlanMaxInstancesNotAllowed(acct.Plan)
		}
		// Bounds on min_instances: still in [0, plan.MaxConcurrency].
		// 0 is the explicit "scale to zero" form below the engine
		// floor (1) — the engine applies the floor at wake time, so
		// the apid gate only rejects the negative / over-cap cases.
		if sp.MinInstances < 0 || reachableMin > limits.MaxConcurrency {
			return api.ErrInvalidMinInstances(reachableMin, limits.MaxConcurrency)
		}
		// ADR-071 §Decision 5: per-plan MaxMinInstances cap
		// (Hobby 1, Pro 3, Scale 10). Tighter than MaxConcurrency
		// to protect the §6.2-2 RAM ceiling from a single API
		// call pinning a large fraction of the box.
		if reachableMin > acct.Plan.MaxMinInstances() {
			return api.ErrMaxMinInstancesExceeded(reachableMin, acct.Plan.MaxMinInstances())
		}
		// Bounds on max_instances: must be in [MinInstances, plan.MaxConcurrency].
		// 0 means "use plan max_concurrency"; the engine reads the
		// resolved value at wake time. The bounds check uses the
		// customer-authored min_instances — if the customer
		// PATCHed min_instances=0, max_instances=0 is also valid
		// (the engine resolves to plan max_concurrency).
		if sp.MaxInstances < 0 {
			return api.ErrInvalidMaxInstances(sp.MaxInstances, sp.MinInstances, limits.MaxConcurrency)
		}
		if sp.MaxInstances > 0 && sp.MaxInstances > limits.MaxConcurrency {
			return api.ErrInvalidMaxInstances(sp.MaxInstances, sp.MinInstances, limits.MaxConcurrency)
		}
		// max_instances must sit above every floor the app can reach,
		// including a scheduled one — a window that demands 5 under a
		// max of 2 is a policy that contradicts itself at 08:00.
		if sp.MaxInstances > 0 && sp.MaxInstances < reachableMin {
			return api.ErrInvalidMaxInstances(sp.MaxInstances, reachableMin, limits.MaxConcurrency)
		}
		// Cooldown floors + ceilings. The plan allows a customer
		// to opt for a tighter cooldown (e.g. 5 s on Hobby) than
		// the engine default, but the floors prevent self-DoS via
		// `cooldown_s: 0`.
		if sp.ScaleOutCooldownS < api.MinScaleOutCooldownS ||
			sp.ScaleOutCooldownS > api.MaxScaleOutCooldownS {
			return api.ErrInvalidCooldown("scale_out_cooldown_s",
				sp.ScaleOutCooldownS, api.MinScaleOutCooldownS, api.MaxScaleOutCooldownS)
		}
		if sp.ScaleInCooldownS < api.MinScaleInCooldownS ||
			sp.ScaleInCooldownS > api.MaxScaleInCooldownS {
			return api.ErrInvalidCooldown("scale_in_cooldown_s",
				sp.ScaleInCooldownS, api.MinScaleInCooldownS, api.MaxScaleInCooldownS)
		}
		// Target metric surface: closed set. Empty Metric is the
		// "engine-derives from autoscale_target_rps" path (legacy
		// compat). The metric surface is the only field that
		// triggers the workload-class gate, but the actual reject
		// runs in updateApp after loadApp — the validator here
		//
		// ADR-194: the closed set and the per-metric value rules live in
		// pkg/api so this handler, the manifest loader and the deploy-diff
		// quota gate cannot drift apart again — they held three copies of
		// the set, and all three agreed on metrics the scheduler did not
		// implement.
		if sp.Target != nil && len(sp.Targets) > 0 {
			return api.ErrScalingTargetConflict()
		}
		if err := api.ValidateLegacyScalingTarget(sp.Target); err != nil {
			return err
		}
		if err := api.ValidateScalingTargets("targets", sp.Targets); err != nil {
			return err
		}
	}
	// Issue #472 / ADR-054: per-app cosign signature-enforcement flag
	// is NOT settable via the customer PATCH surface — the operator
	// controls it through PATCH /v1/apps/{slug}/security
	// (handlers_security.go) which mounts with the admin+MFA chain.
	// updateApp silently drops a customer-set RequireSigned; the
	// field stays on the wire shape (UpdateAppRequest) for SDK
	// stability but is honoured only on the admin route.
	return nil
}

// egressAllowlistBlockedRange reports the platform deny range that holds
// every address of p, if any.
func egressAllowlistBlockedRange(p netip.Prefix) (netip.Prefix, bool) {
	for _, cidr := range api.TenantEgressDenyCIDRs {
		d := netip.MustParsePrefix(cidr)
		if d.Addr().Is4() == p.Addr().Is4() && d.Bits() <= p.Bits() && d.Contains(p.Addr()) {
			return d, true
		}
	}
	// The service address block (ADR-576) is reached through bindings,
	// never the allowlist (prod hunt r93).
	if svc := api.ServiceAddressCIDR(); p.Addr().Is4() && svc.Bits() <= p.Bits() && svc.Contains(p.Addr()) {
		return svc, true
	}
	return netip.Prefix{}, false
}

// errOrZero shapes the error message in api.ErrInvalidEgressAllowlist.
// When ParsePrefix fails err is non-nil; the v4 / zero-bits branches
// fire without one, so we synthesise a stable suffix instead of
// relying on a nil-stringer that prints "<nil>".
func errOrZero(msg string, err error) error {
	if err != nil {
		return err
	}
	return errors.New(msg)
}

// countIPAllowlistAudit returns the integer count of CIDR entries
// after canonicalisation, or 0 when the mode is not ip_allowlist.
// ADR-118 audit redaction invariant: the audit payload carries this
// count, NEVER the CIDR strings. Defined here so a future contributor
// adding a second audit site (gatewayd-internal side, operator CLI
// replay, etc.) uses the same nil-or-empty shape and doesn't
// accidentally inline `len(ipAllowlist)` with the wrong context.
func countIPAllowlistAudit(mode string, ipAllowlist []string) int {
	if mode != api.AppPublicAuthModeIPAllowlist {
		return 0
	}
	return len(ipAllowlist)
}

func declaredRoutesState(routes *[]api.DeclaredRoute) *[]state.DeclaredRoute {
	if routes == nil {
		return nil
	}
	out := make([]state.DeclaredRoute, len(*routes))
	for i, route := range *routes {
		out[i] = state.DeclaredRoute{Path: strings.TrimSpace(route.Path), Methods: make([]string, len(route.Methods))}
		for j, method := range route.Methods {
			out[i].Methods[j] = strings.ToUpper(strings.TrimSpace(method))
		}
	}
	return &out
}

func hasDeclaredRouteSource(req *api.UpdateAppRequest, app state.App) bool {
	hasRoutes := len(app.DeclaredRoutes) > 0
	if req != nil && req.DeclaredRoutes != nil {
		hasRoutes = len(*req.DeclaredRoutes) > 0
	}
	return hasRoutes
}

func visibilityPtr(v *string) *api.AppVisibility {
	if v == nil {
		return nil
	}
	parsed := api.AppVisibility(*v)
	return &parsed
}

// updateApp is the PATCH /v1/apps/{slug} handler. User-tunable:
// RAM, idle_timeout_s, max_concurrency, min_instances, and lifecycle
// configuration (Pro/Scale only — validateUpdateApp gates the relevant
// features). Type and runtime are immutable. Plan caps are re-enforced when
// RAM, concurrency, or lifecycle settings change.
func (s *server) updateApp(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	app, environment, environmentProblem := s.appEnvironmentSettings(w, r, acct, app, true)
	if environmentProblem != nil {
		api.WriteProblem(w, environmentProblem)
		return
	}
	req, decodeErr := httpkit.DecodeUpdateAppRequest(r)
	if decodeErr != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", decodeErr.Error()))
		return
	}
	if state.IsAPISandbox(app) && (req.EgressAllowlist != nil || req.EgressPorts != nil) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Sandbox egress is fixed", "API sandboxes restrict outbound traffic to their dedicated database binding"))
		return
	}
	if problem := s.appUpdateSettingsProblem(r, acct, app, req); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := validateDeploySettingsCondition(req, environment); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if req.ExpectedServiceBindingFingerprint != nil {
		if problem := validateServiceBindingPlanRequest(req, environment.Slug); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		if *req.ExpectedServiceBindingFingerprint != state.ServiceBindingFingerprint(app) {
			api.WriteProblem(w, serviceBindingPlanConflictProblem())
			return
		}
	}
	allowedCallers, callerPolicySet, callerProblem := serviceCallersForPatch(req.AllowedServiceCallers)
	if callerProblem != nil {
		api.WriteProblem(w, callerProblem)
		return
	}
	sandboxLists := sandboxEnvironments{req.SandboxCallerEnvironments, req.TenantSandboxCallerEnvironments, req.SandboxTargetEnvironments, req.AgentCallerEnvironments}
	setSandboxEnvironments, sandboxProblem := sandboxLists.normalized(environment.Slug)
	if sandboxProblem != nil {
		api.WriteProblem(w, sandboxProblem)
		return
	}
	allowedCallScopes, callScopesSet, callScopesProblem := serviceCallScopesForPatch(req.AllowedServiceCallScopes)
	if callScopesProblem != nil {
		api.WriteProblem(w, callScopesProblem)
		return
	}
	if callerPolicySet && (app.ProjectID != "" || app.PreviewOfSlug != "") {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict,
			"Service caller policy is source-managed", "edit x-gregale-allow-callers in the project source; preview policies inherit from their source app"))
		return
	}
	if callScopesSet && (app.ProjectID != "" || app.PreviewOfSlug != "") {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict,
			"Service caller scopes are source-managed", "edit x-gregale-allow-call-scopes in the project source; preview policies inherit from their source app"))
		return
	}
	if (req.ServiceBindingTargets != nil || req.ServiceBindingPolicy != nil || req.ServiceBindingTransport != nil || len(req.ServiceReliability) > 0) && (app.ProjectID != "" || app.PreviewOfSlug != "") {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict,
			"Service bindings are source-managed", "edit depends_on or an x-gregale-service-* extension in the project source; preview bindings inherit from their source app"))
		return
	}
	if req.FunctionCallables != nil {
		if app.Type != state.AppTypeFunction {
			api.WriteProblem(w, api.ErrValidation("function_callables applies to function apps"))
			return
		}
		if err := api.ValidateFunctionCallables(*req.FunctionCallables, app.Slug); err != nil {
			api.WriteProblem(w, api.ErrValidation(err.Error()))
			return
		}
	}
	if req.FunctionImage != nil {
		if app.Type != state.AppTypeFunction {
			api.WriteProblem(w, api.ErrValidation("function_image applies to function apps"))
			return
		}
		if err := req.FunctionImage.Validate(app.Runtime); err != nil {
			api.WriteProblem(w, api.ErrValidation(err.Error()))
			return
		}
	}
	if req.FunctionInputSchema != nil {
		if app.Type != state.AppTypeFunction {
			api.WriteProblem(w, api.ErrValidation("function_input_schema applies to function apps"))
			return
		}
		if err := api.ValidateFunctionInputSchema(*req.FunctionInputSchema); err != nil {
			api.WriteProblem(w, api.ErrValidation(err.Error()))
			return
		}
	}
	bindings, bindingsProblem := standaloneServiceBindings(req.ServiceBindingTargets, app.Slug)
	if bindingsProblem != nil {
		api.WriteProblem(w, bindingsProblem)
		return
	}
	servicePolicy, servicePolicyProblem := standaloneServicePolicy(req.ServiceBindingPolicy)
	if servicePolicyProblem != nil {
		api.WriteProblem(w, servicePolicyProblem)
		return
	}
	serviceTransport, serviceTransportProblem := standaloneServiceTransport(req.ServiceBindingTransport)
	if serviceTransportProblem != nil {
		api.WriteProblem(w, serviceTransportProblem)
		return
	}
	if problem := api.PrivateServiceHTTPSTransportProblem(serviceTransport, s.privateServiceHTTPS(acct)); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	selectedBindings := app.Manifest.ServiceBindings
	if req.ServiceBindingTargets != nil {
		selectedBindings = bindings
	}
	serviceReliability, reliabilityProblem := serviceReliabilityForUpdate(req.ServiceReliability, app.Manifest.ServiceReliability, selectedBindings, req.ServiceBindingTargets != nil)
	if reliabilityProblem != nil {
		api.WriteProblem(w, reliabilityProblem)
		return
	}
	if prob := resolveUpdateResourceProfile(&req); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	limits := api.MustLimitsFor(acct.Plan)
	ram, mc := app.RAMMB, app.MaxConcurrency
	if req.RAMMB != nil {
		if *req.RAMMB < api.AppMinRAMMB {
			api.WriteProblem(w, api.ErrInvalidAppRAM(*req.RAMMB))
			return
		}
		ram = *req.RAMMB
	}
	if req.MaxConcurrency != nil {
		mc = *req.MaxConcurrency
	}
	if req.CPUMillicores != nil {
		if prob := api.ValidateAppCPUMillicores(*req.CPUMillicores); prob != nil {
			api.WriteProblem(w, prob)
			return
		}
	}
	if prob := api.ValidateAppConfig(limits, ram, mc); prob != nil {
		api.WriteProblem(w, acct.NamePlanOwner(prob))
		return
	}
	// Issue #462 / ADR-058 / PR-D carve-out (worker-class vs
	// `target.metric = concurrent_requests`) lives inside
	// validateUpdateApp below, where it runs AFTER the unknown-
	// fields check so a malformed wire body surfaces the wire-shape
	// error rather than the workload-class error. The signal source
	// is `pkg/vmmd/activity.ActivityTracker` (PR-B) which counts
	// in-flight HTTP requests; a worker has none, so the metric is
	// forever 0 and the engine would never admit.
	if req.Profiling != nil && req.Profiling.Enabled && s.profileBackend == nil {
		api.WriteProblem(w, api.ErrCapacity("CPU profiling is unavailable on this installation"))
		return
	}
	if req.Tracing != nil && req.Tracing.Enabled && !s.guestTracingFor(acct) {
		api.WriteProblem(w, api.ErrCapacity("request tracing is unavailable on this installation"))
		return
	}
	if prob := validateUpdateApp(&req, acct, limits, app); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := s.afterRestoreBudgetProblem(r.Context(), acct.ID, app.ID, req.AfterRestore); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := s.executionModeApprovalProblem(r.Context(), app, &req); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	// An enabled gate with no explicit route list requires an imported OpenAPI
	// document. Evaluate the post-PATCH state so clearing a list on an already
	// enabled app cannot leave the gateway with an unusable contract.
	declaredRoutesEnabled := app.OnlyAllowDeclaredRoutes
	if req.OnlyAllowDeclaredRoutes != nil {
		declaredRoutesEnabled = *req.OnlyAllowDeclaredRoutes
	}
	if declaredRoutesEnabled && !hasDeclaredRouteSource(&req, app) {
		if _, _, err := s.store.GetAppOpenAPIDoc(r.Context(), app.ID, acct.ID); err != nil {
			if errors.Is(err, state.ErrNotFound) {
				api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
					"OpenAPI document required", "import an OpenAPI document or provide declared_routes before enabling only_allow_declared_routes"))
				return
			}
			api.WriteProblem(w, api.ErrInternal("could not verify OpenAPI document"))
			return
		}
	}
	// Tier A10 / ADR-088: per-app overflow_node preference.
	// Resolve the wire name → UUID server-side before the
	// store call so the column carries the resolved UUID
	// (the column-shape integrity contract — uuid NULL, not
	// text). `strictEmpty=false` because PATCH allows `""` to
	// mean "clear the preference" (an explicit transition,
	// distinct from nil = "don't touch the column"). On any
	// 4xx we bail; on success the local var carries the
	// resolved UUID (or "" for clear).
	overflowUUID, prob := s.resolveOverflowNode(r.Context(), req.OverflowNode, false /*strictEmpty*/)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	// SetMinInstances: nil pointer means "don't touch"; non-nil
	// (even pointing at 0) means "explicit set" → scale to zero.
	//
	// ADR-031: EgressAllowlist follows the same convention — nil
	// pointer = "don't touch the column", non-nil = "atomic
	// full-overwrite of the list" (including the empty slice, which
	// clears the allowlist back to chain-default-accept). Validation
	// already proved the list is plan-sized and every CIDR is a
	// valid v4, so the state layer is a straightforward delegate.
	var allowPrefixes *[]netip.Prefix
	if req.EgressAllowlist != nil {
		in := *req.EgressAllowlist
		out := make([]netip.Prefix, len(in))
		for i, s := range in {
			// already validated by validateUpdateApp
			out[i], _ = netip.ParsePrefix(s)
		}
		allowPrefixes = &out
	}
	// Issue #475: per-account reserved-tier cap. The bounds + plan
	// gates ran earlier (above the loadApp call at the top of
	// updateApp), so when control reaches here req.EvictionPriority
	// is either nil, 'best_effort' (always allowed), or 'reserved'
	// (plan unlocked). The cap only triggers when the value is
	// 'reserved' AND the current app is not already reserved — a
	// no-op PATCH on a reserved app must not exhaust the cap. acct.Plan
	// is the app's billing subject's plan, so the count is that
	// subject's reserved apps (ADR-202610171904): a company's once it
	// adopted billing, whoever created them, else the creator's. With
	// ?environment= the app here carries that environment's settings and
	// the PATCH writes only its workload spec, so an app counts once
	// whether its row or any environment reserves it.
	//
	// The cap is advisory (no FOR UPDATE lock); a racing PATCH from
	// the same account could land one extra reserved app. The
	// financial model's per-account RAM cap (47,600 MB) is the
	// hard backstop, so a cap race costs nothing on the box.
	if req.EvictionPriority != nil && *req.EvictionPriority == string(api.EvictionPriorityReserved) && app.EvictionPriority != string(api.EvictionPriorityReserved) {
		cap := acct.Plan.ReservedConcurrencyPerAccount()
		if cap > 0 {
			n, err := s.store.CountOtherBillingSubjectAppsWithEvictionPriority(r.Context(), app.ID, string(api.EvictionPriorityReserved))
			if err != nil {
				writeCustomerInternalProblem(w, r, s.log, "count reserved applications",
					"Gregale could not check this account's reserved application limit.",
					"Retry the request in a moment; if it continues, contact support.", err)
				return
			}
			// n excludes the current app, which counts once after the
			// PATCH whether or not another environment already reserves it.
			if n+1 > cap {
				api.WriteProblem(w, api.ErrPlanEvictionPriorityReservedQuota(acct.Plan, n+1, cap))
				return
			}
		}
	}

	// Issue #477 / ADR-079: seal the basic-auth creds (if
	// the operator PATCHed mode='basic'). The seal happens
	// here, BEFORE the UpdateAppParams construction, so
	// the on-wire UpdateAppParams.PublicAuth.BasicSealed
	// is always ciphertext (the store layer never sees
	// plaintext). For mode='open' / 'bearer', the sealed
	// blob is cleared (nil) so a stale secretbox row from
	// a previous PATCH doesn't reach a fresh request.
	var publicAuthSealed []byte
	if req.PublicAuth != nil && req.PublicAuth.Mode == api.AppPublicAuthModeBasic {
		// ADR 20261022111812: sealed to the edge domain (and the fleet
		// recipient until it is in domain mode); gatewayd-internal opens it.
		recipients, recipientErr := edgeCredentialRecipients()
		if recipientErr != nil {
			api.WriteProblem(w, customerCapacityProblem(s.log, "update app public authentication", "App settings temporarily unavailable",
				"Gregale could not securely update these app settings.",
				"Retry in a few seconds; if it still fails, contact support.", nil))
			return
		}
		// Plaintext shape: "<basic_user>\n<basic_pass>" —
		// newline-delimited so neither field can contain
		// the other. The unsealer at
		// cmd/gatewayd-internal/public_auth_unsealer.go
		// splits on the first newline and treats both
		// halves as required.
		plaintext := []byte(req.PublicAuth.BasicUser + "\n" + req.PublicAuth.BasicPass)
		sealed, err := secretbox.SealBytesTo(recipients, api.AppPublicAuthBasicSealNamespace, plaintext, api.AppPublicAuthBasicMaxBytes)
		if err != nil {
			if prob := api.AsProblem(err); prob != nil {
				api.WriteProblem(w, prob)
				return
			}
			api.WriteProblem(w, api.ErrCapacity("could not seal public_auth credentials"))
			return
		}
		// ADR-20261110210000 slice 3h: the edge checks the credential
		// against a verifier keyed by this blob, never opening it. Written
		// before the app row, so no edge ever sees a blob without one.
		if err := s.putBasicAuthVerifier(r.Context(), sealed, req.PublicAuth.BasicUser, req.PublicAuth.BasicPass); err != nil {
			s.log.Error("apid: basic auth verifier", "app_id", app.ID, "err", err)
			api.WriteProblem(w, api.ErrCapacity("could not record public_auth credentials"))
			return
		}
		publicAuthSealed = sealed
	}
	// ADR-118: parse the canonicalised CIDR list into []netip.Prefix
	// for the store. Done between the seal step and UpdateAppParams
	// construction so the store sees []netip.Prefix directly. The
	// parse-and-dedup loop above already converted the wire form to
	// canonical strings; this is the second parse into the typed
	// shape. The closed-enum validator already rejected
	// len==0 mode='ip_allowlist', so reaching this branch with the
	// mode set means the wire form is non-empty.
	var publicAuthIPAllowlist []netip.Prefix
	if req.PublicAuth != nil && req.PublicAuth.Mode == api.AppPublicAuthModeIPAllowlist {
		publicAuthIPAllowlist = make([]netip.Prefix, 0, len(req.PublicAuth.IPAllowlist))
		for _, raw := range req.PublicAuth.IPAllowlist {
			// Already validated above (ParsePrefix succeeded,
			// Bits() != 0, not v4-mapped). A second parse
			// error here would mean a write-after-validate
			// race, which is impossible in a single
			// goroutine — so we tolerate err != nil as a
			// defensive fallback (drop the entry, the
			// canonicalised list is the source of truth).
			if prefix, err := netip.ParsePrefix(raw); err == nil && prefix.Bits() != 0 {
				publicAuthIPAllowlist = append(publicAuthIPAllowlist, prefix)
			}
		}
	}
	lifecycleManifest, lifecycleChanged := stateManifestForUpdate(app, &req)
	if callerPolicySet {
		if lifecycleManifest == nil {
			copyOfManifest := app.Manifest
			lifecycleManifest = &copyOfManifest
		}
		lifecycleManifest.AllowedServiceCallers = allowedCallers
	}
	if sandboxLists.set() {
		if lifecycleManifest == nil {
			copyOfManifest := app.Manifest
			lifecycleManifest = &copyOfManifest
		}
		setSandboxEnvironments(lifecycleManifest)
	}
	if callScopesSet {
		if lifecycleManifest == nil {
			copyOfManifest := app.Manifest
			lifecycleManifest = &copyOfManifest
		}
		lifecycleManifest.AllowedServiceCallScopes = allowedCallScopes
		lifecycleChanged = true
	}
	if req.FunctionCallables != nil {
		if lifecycleManifest == nil {
			copyOfManifest := app.Manifest
			lifecycleManifest = &copyOfManifest
		}
		lifecycleManifest.FunctionCallables = nonEmptyCallables(*req.FunctionCallables)
		lifecycleChanged = true
	}
	if req.FunctionImage != nil {
		if lifecycleManifest == nil {
			copyOfManifest := app.Manifest
			lifecycleManifest = &copyOfManifest
		}
		lifecycleManifest.FunctionImage = nonEmptyFunctionImage(req.FunctionImage)
		lifecycleChanged = true
	}
	if req.FunctionInputSchema != nil {
		if lifecycleManifest == nil {
			copyOfManifest := app.Manifest
			lifecycleManifest = &copyOfManifest
		}
		lifecycleManifest.FunctionInputSchema = nonEmptySchema(*req.FunctionInputSchema)
		lifecycleChanged = true
	}
	if req.ServiceBindingTargets != nil || req.ServiceBindingPolicy != nil || req.ServiceBindingTransport != nil || len(req.ServiceReliability) > 0 {
		if lifecycleManifest == nil {
			copyOfManifest := app.Manifest
			lifecycleManifest = &copyOfManifest
		}
		if req.ServiceBindingTargets != nil {
			lifecycleManifest.ServiceBindings = bindings
		}
		if req.ServiceBindingPolicy != nil {
			lifecycleManifest.ServiceBindingPolicy = servicePolicy
		}
		if req.ServiceBindingTransport != nil {
			lifecycleManifest.ServiceBindingTransport = serviceTransport
		}
		if req.ServiceBindingTargets != nil || len(req.ServiceReliability) > 0 {
			lifecycleManifest.ServiceReliability = serviceReliability
		}
		if req.ServiceBindingTargets != nil || req.ServiceBindingTransport != nil {
			selectedBindings := app.Manifest.ServiceBindings
			if req.ServiceBindingTargets != nil {
				selectedBindings = bindings
			}
			selectedTransport := app.Manifest.ServiceBindingTransport
			if req.ServiceBindingTransport != nil {
				selectedTransport = serviceTransport
			}
			lifecycleManifest.Env = api.ServiceBindingEnvForTransport(app.Manifest.Env, selectedBindings, selectedTransport)
		}
	}
	retryPolicyJSON, retryPolicyProblem := marshalAppRetryPolicy(req.RetryPolicy)
	if retryPolicyProblem != nil {
		api.WriteProblem(w, retryPolicyProblem)
		return
	}
	var retryPolicyPtr *[]byte
	if req.RetryPolicy != nil {
		retryPolicyPtr = &retryPolicyJSON
	}
	// ADR-20261111114059: an agent's added standing cost is charged to its
	// budget, after validation and before the write.
	commitBudget, answered := s.chargeAppUpdate(w, r, acct, app, req, ram)
	if answered {
		return
	}
	params := state.UpdateAppParams{
		Visibility:         visibilityPtr(req.Visibility),
		SetVisibility:      req.Visibility != nil,
		RAMMB:              req.RAMMB,
		CPUMillicores:      req.CPUMillicores,
		IdleTimeoutS:       req.IdleTimeoutS,
		SetIdleTimeout:     req.IdleTimeoutS != nil,
		MaxConcurrency:     req.MaxConcurrency,
		MinInstances:       req.MinInstances,
		SetMinInstances:    req.MinInstances != nil,
		EgressAllowlist:    allowPrefixes,
		SetEgressAllowlist: req.EgressAllowlist != nil,
		EgressPorts:        derefIntSlice(req.EgressPorts),
		SetEgressPorts:     req.EgressPorts != nil,
		// Issue #169 / #172: autoscale trigger targets. Set bits
		// distinguish "unset" from "explicit zero" (the disable
		// signal). Plain nil-with-Set=false leaves the column
		// untouched. Apid validation already gated the plan and
		// the bounds; the store is a plain column write.
		AutoscaleTargetRPS:       req.AutoscaleTargetRPS,
		SetAutoscaleTargetRPS:    req.AutoscaleTargetRPS != nil,
		AutoscaleTargetCPUPct:    req.AutoscaleTargetCPUPct,
		SetAutoscaleTargetCPUPct: req.AutoscaleTargetCPUPct != nil,
		// Issue #471 / ADR-047: per-app streaming flag. Set bit
		// distinguishes "unset" from "explicit false" (opt out of
		// streaming). Apid validation already gated the plan; the
		// store is a plain column write.
		StreamingEnabled:    req.StreamingEnabled,
		SetStreamingEnabled: req.StreamingEnabled != nil,
		// Issue #676 / ADR-080: per-app raw-bytes Upgrade bridge
		// flag. The setter bit distinguishes "unset" from "explicit
		// false" (opt out of websocket). Apid validation already
		// gated the plan; the store is a plain column write.
		WebSocketEnabled:    req.WebSocketEnabled,
		SetWebSocketEnabled: req.WebSocketEnabled != nil,
		// ADR-093: per-route observability opt-in. Same Set-bit
		// convention as WebSocketEnabled above; apid validation
		// already gated the plan (CodePlanRouteMetricsNotAllowed
		// for Free customers PATCHing true), so the store is a
		// plain column write.
		RouteMetricsEnabled:        req.RouteMetricsEnabled,
		SetRouteMetricsEnabled:     req.RouteMetricsEnabled != nil,
		OnlyAllowDeclaredRoutes:    req.OnlyAllowDeclaredRoutes,
		SetOnlyAllowDeclaredRoutes: req.OnlyAllowDeclaredRoutes != nil,
		DeclaredRoutes:             declaredRoutesState(req.DeclaredRoutes),
		SetDeclaredRoutes:          req.DeclaredRoutes != nil,
		// ADR-124: per-app wire-protocol selector. Same
		// Set*/optional-pointer convention as RouteMetricsEnabled
		// above — nil pointer means "don't touch the column"
		// (the SQL keeps the existing value via the
		// `app_protocol = case when $N then $M else
		// app_protocol end` pattern at pgstore.go); non-nil
		// pointer writes the value verbatim. The closed-set
		// CHECK apps_app_protocol_chk (migration 00382) admits
		// only {http1, http2, grpc}; the apid validator above
		// has already returned 400 app_protocol_invalid on any
		// other value, so the SQL never sees an illegal value.
		// Plan gate (Free + grpc → 403 plan_app_protocol_grpc_not_allowed)
		// is enforced above; by the time UpdateApp runs, the
		// value is authoritative.
		AppProtocol:    req.AppProtocol,
		SetAppProtocol: req.AppProtocol != nil,
		// ADR-091 amendment / §4.1.2.0: coarse-gate per-app
		// maintenance flag (apps.maintenance_mode). Same Set-bit
		// convention as RouteMetricsEnabled above — nil pointer
		// means "don't touch the column"; non-nil pointer writes
		// the boolean verbatim. No plan gate (Free and above
		// may opt in). The pg_notify trigger
		// apps_maintenance_mode_notify (migrations/00225) fires
		// pg_notify('app_changed', NEW.id::text) ONLY when this
		// column IS DISTINCT FROM old; the cmd-side listener
		// (cmd/gatewayd-internal/backend.go) calls
		// PGBackend.ResetApp(appID) so the apps LRU drops the
		// stale MaintenanceMode before the next request lands.
		MaintenanceMode:    req.MaintenanceMode,
		SetMaintenanceMode: req.MaintenanceMode != nil,
		// Issue #462 / ADR-058: per-app scaling policy. The
		// setter bit on UpdateAppParams distinguishes "don't
		// touch" (nil pointer) from "explicit zero policy"
		// (non-nil with all-zero fields = "scale to zero"). The
		// store layer writes the jsonb column `apps.scaling_policy`
		// and keeps the legacy `min_instances` column in sync so
		// legacy readers (the reaper + the SDK) see the same
		// floor.
		ScalingPolicy:    policyPtrFromReq(&req),
		SetScalingPolicy: req.ScalingPolicy != nil,
		RetryPolicyJSON:  retryPolicyPtr,
		SetRetryPolicy:   req.RetryPolicy != nil,
		// Issue #472 / ADR-054: per-app cosign signature-enforcement
		// flag is NOT settable via the customer PATCH surface.
		// Operators control it through PATCH /v1/apps/{slug}/security
		// (handlers_security.go), which mounts with the admin+MFA
		// chain. updateApp SILENTLY DROPS a customer-set
		// RequireSigned — the field is in UpdateAppRequest so the
		// SDK wire shape stays stable, but it's not honoured here.
		// imaged reads the column at buildImageLayer time regardless
		// of how it got set.
		//
		// Issue #470 / ADR-055: per-app warm-snapshot knobs ARE
		// settable via the customer PATCH surface. The plan gate
		// (Free/Hobby + true → 403 plan_warm_snapshot_not_allowed)
		// is enforced inside this handler before the store call so
		// the SQL never sees an illegal value. The min_request /
		// min_ms bounds are enforced at the JSON-decode layer.
		WarmSnapshotEnabled:        req.WarmSnapshotEnabled,
		SetWarmSnapshotEnabled:     req.WarmSnapshotEnabled != nil,
		WarmSnapshotMinRequests:    req.WarmSnapshotMinRequests,
		SetWarmSnapshotMinRequests: req.WarmSnapshotMinRequests != nil,
		WarmSnapshotMinMs:          req.WarmSnapshotMinMs,
		SetWarmSnapshotMinMs:       req.WarmSnapshotMinMs != nil,
		WarmPoolSize:               req.WarmPoolSize,
		SetWarmPoolSize:            req.WarmPoolSize != nil,
		// Issue #475: per-app eviction tier. The Set bit
		// distinguishes "don't touch" (nil pointer) from "explicit
		// best_effort" (opt out of reserved). The plan gate +
		// per-account cap run above the UpdateApp call so by
		// here the value is either 'best_effort' (always allowed)
		// or 'reserved' (plan unlocked, cap not exhausted).
		EvictionPriority:    req.EvictionPriority,
		SetEvictionPriority: req.EvictionPriority != nil,
		// Issue #560: per-app require_authn opt-in. Set bit
		// distinguishes "unset" (don't touch) from "explicit
		// false" (opt out — back to public-by-default). Plan
		// gate above has already rejected Free/Hobby + true
		// with 403 plan_require_authn_not_allowed, so the
		// SQL never sees an illegal value. Free/Hobby
		// customers may PATCH true → false to opt out on a
		// Pro-upgraded app; Hobby customers may opt back out
		// the same way.
		RequireAuthn:              req.RequireAuthn,
		SetRequireAuthn:           req.RequireAuthn != nil,
		ConsumerAuthMode:          req.ConsumerAuthMode,
		SetConsumerAuthMode:       req.ConsumerAuthMode != nil,
		PlatformTenantRequired:    req.PlatformTenantRequired,
		SetPlatformTenantRequired: req.PlatformTenantRequired != nil,
		// Issue #477 / ADR-079: per-app public_auth
		// (open|bearer|basic). Set bit distinguishes "unset"
		// (don't touch) from explicit mode flip. The sealed
		// blob is always ciphertext (the seal ran above for
		// mode='basic'; nil for mode='open'/'bearer' so a
		// stale secretbox row from a previous PATCH doesn't
		// leak creds). The plan gate ran above; the store
		// is a plain column write. The block builds the
		// AppPublicAuthUpdate *only* when req.PublicAuth is
		// non-nil; passing nil in the else case keeps the
		// SQL write a no-op (SetPublicAuth=false) so a
		// partial-PATCH (e.g. only flips RAM_MB) never
		// touches the public_auth column.
		SetPublicAuth: req.PublicAuth != nil,
		// ADR-118: per-app ingress IP allowlist. The Set bit
		// fires ONLY when the operator explicitly chose
		// ip_allowlist mode — a PATCH that flips an app from
		// 'open' → 'basic' must not silently clear an existing
		// allowlist that was stored under a previous
		// ip_allowlist-mode PATCH. The SetPublicAuth bit
		// above is permissive (any mode flip touches the
		// column family), but SetPublicAuthIPAllowlist is
		// narrow: it gates the column write, not the mode
		// write. The slice is empty-but-non-nil when the
		// operator PATCHed ip_allowlist with no CIDRs (the
		// canonical "arm the mode" form); nil when the
		// operator PATCHed a non-ip_allowlist mode.
		PublicAuthIPAllowlist:    &publicAuthIPAllowlist,
		SetPublicAuthIPAllowlist: req.PublicAuth != nil && req.PublicAuth.Mode == api.AppPublicAuthModeIPAllowlist,
		// Issue #695 / ADR-080: grand-father clear path. Set
		// whenever the customer made a deliberate choice on
		// require_authn OR public_auth — that's the signal
		// the dashboard banner looks for. A no-touch PATCH
		// (e.g. RAM_MB-only) leaves ClearAuthDefaultFlippedAt
		// false so the stamp stays and the banner keeps
		// re-rendering. New post-flip apps (column NULL on
		// create) are unaffected by the SET.
		ClearAuthDefaultFlippedAt: req.RequireAuthn != nil || req.PublicAuth != nil,
		// Tier A10 / ADR-088: per-app overflow_node preference.
		// `req.OverflowNode != nil` distinguishes "don't touch
		// the column" (nil pointer) from "explicit clear or
		// explicit set" (non-nil pointer; "" means clear,
		// non-empty means the resolved UUID). Resolution to
		// UUID ran above (resolveOverflowNode) so this
		// carries the canonical column value, never the
		// wire-format name.
		OverflowNode:    nilStringPtr(overflowUUID),
		SetOverflowNode: req.OverflowNode != nil,
		// CORS improvements D1: per-app default CORS opt-in.
		// The opt-out contract is asymmetric on purpose:
		// a customer who flips the flag to false (or
		// doesn't touch the flag) does NOT carry a
		// brand-new origins list — the "flip to off"
		// PATCH must never wipe a previously configured
		// allowlist as a side effect. So
		// SetCORSDefaultOrigins is true ONLY when the
		// customer is enabling (or staying enabled);
		// the validator already 422'd the
		// (enabled=true + nil/empty origins) case so
		// reaching this branch with enabled=true means
		// a valid non-empty list is in hand.
		CORSDefaultEnabled:       req.CORSDefaultEnabled,
		SetCORSDefaultEnabled:    req.CORSDefaultEnabled != nil,
		CORSDefaultOrigins:       req.CORSDefaultOrigins,
		SetCORSDefaultOrigins:    req.CORSDefaultEnabled != nil && *req.CORSDefaultEnabled,
		RequestRateLimitRPS:      req.RequestRateLimitRPS,
		SetRequestRateLimitRPS:   req.RequestRateLimitRPS != nil,
		RequestRateLimitBurst:    req.RequestRateLimitBurst,
		SetRequestRateLimitBurst: req.RequestRateLimitBurst != nil,
		Manifest:                 lifecycleManifest,
	}
	if req.PublicAuth != nil {
		// params.PublicAuth is unset when req.PublicAuth is
		// nil — the store reads SetPublicAuth below to skip
		// the column write. When the customer DID send a
		// public_auth block, build the AppPublicAuthUpdate
		// struct (mode + plaintext username/password that
		// the seal step buffered into publicAuthSealed).
		params.PublicAuth = &state.AppPublicAuthUpdate{
			Mode:     req.PublicAuth.Mode,
			Username: req.PublicAuth.BasicUser,
			Password: req.PublicAuth.BasicPass,
			Sealed:   publicAuthSealed,
		}
	}
	if req.ExpectedServiceBindingFingerprint != nil {
		params.ExpectedServiceBindingFingerprint = *req.ExpectedServiceBindingFingerprint
	}
	if environment.Slug != "" {
		s.updateEnvironmentAppSettings(w, r, acct, app, environment, params)
		return
	}
	if req.RAMMB != nil && req.ScalingPolicy == nil {
		if policy := s.dataAPIScalingAfterRAM(r.Context(), app, *req.RAMMB); policy != nil {
			params.ScalingPolicy, params.SetScalingPolicy = policy, true
		}
	}
	configActivityAtomic := false
	params.TouchDeploymentPolicies = req.Profiling != nil || req.Tracing != nil
	params = guardedDeploySettingsParams(req, acct, params)
	var configActivityOutboxID int64
	var updated state.App
	var err error
	if mutationStore, ok := s.store.(state.OrgActivityAppConfigMutationStore); ok {
		activity := newAppLifecycleActivity(r, acct, "app.config_updated", "app.config_updated", nil)
		prepared, prepareErr := s.prepareAppActivity(r.Context(), r, acct, app, activity)
		if prepareErr == nil {
			configActivityAtomic = true
			updated, configActivityOutboxID, err = mutationStore.UpdateAppWithActivity(r.Context(), app.ID, params, prepared,
				func(before, after state.App) (json.RawMessage, bool, error) {
					changes := appConfigActivityChangesForUpdate(req, before, after, acct.Plan, callerPolicySet, callScopesSet, lifecycleChanged)
					if len(changes) == 0 {
						return nil, false, nil
					}
					return activityData(map[string]any{"changes": changes}), true, nil
				})
		} else {
			if s.log != nil {
				s.log.Warn("activity: prepare app config update", "app", app.ID, "err", prepareErr)
			}
			updated, err = s.store.UpdateApp(r.Context(), app.ID, params)
		}
	} else {
		updated, err = s.store.UpdateApp(r.Context(), app.ID, params)
	}
	if err != nil {
		fallback := appUpdateUnavailable(err)
		if problem := deploySettingsUpdateProblem(err); problem != nil {
			fallback = problem
		} else if errors.Is(err, state.ErrServiceBindingPlanConflict) {
			fallback = serviceBindingPlanConflictProblem()
		} else if problem := state.ServiceCapacityProblem(err); problem != nil {
			fallback = problem
		} else if s.log != nil {
			// The caller only sees a generic 503; keep the cause. Under load,
			// h4-edge's no-op idle updates and one deploy's app update failed
			// intermittently here with nothing logged (production-us hunt #5,
			// H5-42).
			s.log.Error("app update failed", "app", app.ID, "slug", logsanitize.Field(app.Slug), "err", err)
		}
		api.WriteProblem(w, trafficproblem.Policy(err, fallback))
		return
	}
	commitBudget()
	if req.BeforeCheckpoint != nil || req.Profiling != nil || req.Tracing != nil {
		// Existing process snapshots were created with the previous hook
		// setting. The runtime-config stamp also retires live guests whose
		// baked manifest does not match this update.
		if _, err := state.InvalidateAppSnapshots(r.Context(), s.store, app.ID); err != nil {
			s.log.Error("invalidate snapshots after before_checkpoint update", "app", app.ID, "err", err)
			api.WriteProblem(w, api.ErrCapacity("could not invalidate application snapshots"))
			return
		}
	}
	_ = s.notif.Notify(r.Context(), db.NotifyAppChanged,
		fmt.Sprintf(`{"kind":"updated","slug":"%s","app_id":"%s","lifecycle_changed":%t}`, app.Slug, app.ID, lifecycleChanged))
	s.log.Info("app updated", "app", updated.ID, "slug", updated.Slug, "account", acct.ID)
	// IAM-4 (issue #291): record what the customer actually altered.
	// Mirrors cron.updated: only fields the caller touched (req.X != nil)
	// appear in old/new, so the audit row answers "what AND to what"
	// without re-derivation. EgressAllowlist is rendered in canonical
	// string form (the same form the API surfaces) rather than the
	// raw netip.Prefix so the JSON is stable across Go minor bumps.
	oldApp := map[string]any{}
	newApp := map[string]any{}
	if req.ResourceProfile != nil {
		oldApp["resource_profile"] = api.ResourceProfileForResources(app.RAMMB, effectiveAppCPUMillicores(app, acct.Plan))
		newApp["resource_profile"] = api.ResourceProfileForResources(updated.RAMMB, effectiveAppCPUMillicores(updated, acct.Plan))
	}
	if req.RAMMB != nil {
		oldApp["ram_mb"] = app.RAMMB
		newApp["ram_mb"] = updated.RAMMB
	}
	if req.CPUMillicores != nil {
		oldApp["cpu_millicores"] = effectiveAppCPUMillicores(app, acct.Plan)
		newApp["cpu_millicores"] = effectiveAppCPUMillicores(updated, acct.Plan)
	}
	if req.MaxConcurrency != nil {
		oldApp["max_concurrency"] = app.MaxConcurrency
		newApp["max_concurrency"] = updated.MaxConcurrency
	}
	if req.RequestRateLimitRPS != nil {
		oldRPS, _ := appRequestRateLimits(app, acct.Plan)
		newRPS, _ := appRequestRateLimits(updated, acct.Plan)
		oldApp["request_rate_limit_rps"] = oldRPS
		newApp["request_rate_limit_rps"] = newRPS
	}
	if req.RequestRateLimitBurst != nil {
		_, oldBurst := appRequestRateLimits(app, acct.Plan)
		_, newBurst := appRequestRateLimits(updated, acct.Plan)
		oldApp["request_rate_limit_burst"] = oldBurst
		newApp["request_rate_limit_burst"] = newBurst
	}
	if req.IdleTimeoutS != nil {
		oldApp["idle_timeout_s"] = app.IdleTimeoutS
		newApp["idle_timeout_s"] = updated.IdleTimeoutS
	}
	if req.MinInstances != nil {
		oldApp["min_instances"] = app.MinInstances
		newApp["min_instances"] = updated.MinInstances
	}
	if req.AutoscaleTargetRPS != nil {
		oldApp["autoscale_target_rps"] = app.AutoscaleTargetRPS
		newApp["autoscale_target_rps"] = updated.AutoscaleTargetRPS
	}
	if req.AutoscaleTargetCPUPct != nil {
		oldApp["autoscale_target_cpu_pct"] = app.AutoscaleTargetCPUPct
		newApp["autoscale_target_cpu_pct"] = updated.AutoscaleTargetCPUPct
	}
	if req.StreamingEnabled != nil {
		// Issue #471 / ADR-047: record what the customer altered on
		// the streaming flag. Same shape as the autoscale entries
		// above — only fields the caller touched appear in the audit.
		oldApp["streaming_enabled"] = app.StreamingEnabled
		newApp["streaming_enabled"] = updated.StreamingEnabled
	}
	if req.WebSocketEnabled != nil {
		// Issue #676 / ADR-080: record what the customer altered on
		// the websocket flag. Same shape as the streaming block
		// above — only fields the caller touched appear in the
		// audit. The plan gate already validated this is a legal
		// direction (Free + true is rejected upstream).
		oldApp["websocket_enabled"] = app.WebSocketEnabled
		newApp["websocket_enabled"] = updated.WebSocketEnabled
	}
	// Note: req.RequireSigned is intentionally NOT audited here —
	// it's silently dropped by updateApp (see above). The audit
	// path for the toggle lives on PATCH /v1/apps/{slug}/security
	// (handlers_security.go) where the admin+MFA chain guarantees
	// the operator-only posture.
	// Issue #470 / ADR-055: warm-snapshot toggles + threshold
	// overrides are recorded alongside the other app.updated
	// entries. The Set bit drives "what did the customer actually
	// change" — a `false` here means the audit row is unchanged
	// from the streaming block above.
	if req.WarmSnapshotEnabled != nil {
		oldApp["warm_snapshot_enabled"] = app.WarmSnapshotEnabled
		newApp["warm_snapshot_enabled"] = updated.WarmSnapshotEnabled
	}
	if req.WarmSnapshotMinRequests != nil {
		oldApp["warm_snapshot_min_requests"] = app.WarmSnapshotMinRequests
		newApp["warm_snapshot_min_requests"] = updated.WarmSnapshotMinRequests
	}
	if req.WarmSnapshotMinMs != nil {
		oldApp["warm_snapshot_min_ms"] = app.WarmSnapshotMinMs
		newApp["warm_snapshot_min_ms"] = updated.WarmSnapshotMinMs
	}
	if req.WarmPoolSize != nil {
		oldApp["warm_pool_size"] = app.WarmPoolSize
		newApp["warm_pool_size"] = updated.WarmPoolSize
	}
	// Issue #475: per-app eviction tier. Same shape as the
	// warm-snapshot entries above — only fields the caller touched
	// appear in the audit row, so a no-op PATCH (rare, but legal
	// for client-side retry idempotency) doesn't pollute the
	// audit stream.
	if req.EvictionPriority != nil {
		oldApp["eviction_priority"] = app.EvictionPriority
		newApp["eviction_priority"] = updated.EvictionPriority
	}
	// Issue #560: record what the customer altered on the
	// require_authn flag. Same shape as the warm-snapshot
	// entries above — only fields the caller touched appear
	// in the audit. The second-event row
	// (app.authn_disabled) below handles the true → false
	// transition as a single-purpose greppable signal, same
	// shape as app.warm_snapshot_disabled (PR #525 /
	// ADR-074).
	if req.RequireAuthn != nil {
		oldApp["require_authn"] = app.RequireAuthn
		newApp["require_authn"] = updated.RequireAuthn
	}
	// ADR-120: record the end-customer credential policy change. The
	// app.updated row carries only the mode values; no credential
	// material is involved in this setting.
	if req.ConsumerAuthMode != nil {
		oldApp["consumer_auth_mode"] = string(app.ConsumerAuthMode)
		newApp["consumer_auth_mode"] = string(updated.ConsumerAuthMode)
	}
	if req.PlatformTenantRequired != nil {
		oldApp["platform_tenant_required"] = app.PlatformTenantRequired
		newApp["platform_tenant_required"] = updated.PlatformTenantRequired
	}
	// Issue #477 / ADR-079: record the public_auth mode
	// flip. Only the mode (not the credentials) is mirrored
	// to the audit row — `has_basic_creds: bool` would
	// double up the second-event row below, so the
	// structured entry here is mode-only. The plaintext /
	// sealed blob is NEVER recorded (re-redaction invariant).
	if req.PublicAuth != nil {
		oldApp["public_auth"] = app.PublicAuthMode
		newApp["public_auth"] = updated.PublicAuthMode
	}
	if req.Visibility != nil {
		oldApp["visibility"] = string(api.NormalizeAppVisibility(app.Visibility))
		newApp["visibility"] = string(api.NormalizeAppVisibility(updated.Visibility))
	}
	if req.EgressAllowlist != nil {
		oldApp["egress_allowlist"] = egressStringList(app.EgressAllowlist)
		newApp["egress_allowlist"] = egressStringList(updated.EgressAllowlist)
	}
	if callerPolicySet {
		oldApp["allowed_service_callers"] = app.Manifest.AllowedServiceCallers
		newApp["allowed_service_callers"] = updated.Manifest.AllowedServiceCallers
	}
	sandboxLists.changes(app.Manifest, updated.Manifest, func(field string, before, after any) { oldApp[field], newApp[field] = before, after })
	if callScopesSet {
		oldApp["allowed_service_call_scopes"] = app.Manifest.AllowedServiceCallScopes
		newApp["allowed_service_call_scopes"] = updated.Manifest.AllowedServiceCallScopes
	}
	if req.ServiceBindingTargets != nil {
		oldApp["service_bindings"] = app.Manifest.ServiceBindings
		newApp["service_bindings"] = updated.Manifest.ServiceBindings
	}
	if req.ServiceBindingPolicy != nil {
		oldApp["service_binding_policy"] = app.Manifest.EffectiveServiceBindingPolicy()
		newApp["service_binding_policy"] = updated.Manifest.EffectiveServiceBindingPolicy()
	}
	if req.ServiceBindingTransport != nil {
		oldApp["service_binding_transport"] = app.Manifest.EffectiveServiceBindingTransport()
		newApp["service_binding_transport"] = updated.Manifest.EffectiveServiceBindingTransport()
	}
	if len(req.ServiceReliability) > 0 {
		oldApp["service_reliability"] = app.Manifest.ServiceReliability
		newApp["service_reliability"] = updated.Manifest.ServiceReliability
	}
	if lifecycleChanged {
		oldApp["lifecycle"] = apiManifestFromState(app.Manifest)
		newApp["lifecycle"] = apiManifestFromState(updated.Manifest)
	}
	s.audit.Emit(r.Context(), "app.updated", &acct.ID, map[string]any{
		"app_id": updated.ID,
		"slug":   updated.Slug,
		"old":    oldApp,
		"new":    newApp,
	})
	if changes := appConfigActivityChanges(oldApp, newApp); len(changes) > 0 && !configActivityAtomic {
		activity := newAppLifecycleActivity(r, acct, "app.config_updated", "app.config_updated", map[string]any{
			"changes": changes,
		})
		activity.ResourceID = updated.ID
		activity.ResourceLabel = updated.Slug
		s.recordAppActivity(r.Context(), r, acct, updated, activity)
	}
	if configActivityOutboxID > 0 {
		s.deliverOrgActivityOutbox(r.Context(), configActivityOutboxID)
	}
	// Issue #470 / PR C / ADR-074: emit a second audit row when the
	// warm-snapshot opt-in flips true → false. The app.updated
	// row already carries the old/new snapshot of warm_snapshot_
	// enabled; this row is a single-purpose, single-keyword-
	// greppable signal so operators can `gregale audit-events
	// --kind-prefix warm_snapshot` and see all three lifecycle
	// kinds (promoted/stale/disabled) in one stream. Not emitted
	// when the field was already false (no-op) or when the
	// operator left it unset (no intent to flip).
	if req.WarmSnapshotEnabled != nil && app.WarmSnapshotEnabled && !updated.WarmSnapshotEnabled {
		s.audit.Emit(r.Context(), "app.warm_snapshot_disabled", &acct.ID, map[string]any{
			"app_id": updated.ID,
			"slug":   updated.Slug,
			"old":    true,
			"new":    false,
		})
	}
	// Issue #475: emit a single-purpose audit row when the
	// per-app eviction tier changes. The app.updated row already
	// carries the old/new snapshot of eviction_priority; this row
	// is a single-purpose, single-keyword-greppable signal so
	// operators can `gregale audit-events --kind-prefix
	// eviction_priority` and see every tier change without parsing
	// the larger app.updated payload. Not emitted when the field
	// was already the same value (no-op PATCH) or when the
	// operator left it unset (no intent to flip).
	if req.EvictionPriority != nil && app.EvictionPriority != updated.EvictionPriority {
		s.audit.Emit(r.Context(), "app.eviction_priority_changed", &acct.ID, map[string]any{
			"app_id": updated.ID,
			"slug":   updated.Slug,
			"old":    app.EvictionPriority,
			"new":    updated.EvictionPriority,
		})
	}
	// Issue #1056 / ADR-074: emit a focused audit row when the desired
	// paused warm-pool size changes. The app.updated event retains the
	// complete before/after snapshot; this row makes operational searches
	// and billing investigations cheap without recording request data.
	if req.WarmPoolSize != nil && app.WarmPoolSize != updated.WarmPoolSize {
		s.audit.Emit(r.Context(), "app.warm_pool_size_changed", &acct.ID, map[string]any{
			"app_id": updated.ID,
			"slug":   updated.Slug,
			"old":    app.WarmPoolSize,
			"new":    updated.WarmPoolSize,
		})
	}
	// Issue #560: emit app.authn_required / app.authn_disabled
	// on require_authn transitions. Same single-purpose
	// single-keyword-greppable shape as
	// app.warm_snapshot_disabled above, so operators can
	// `gregale audit-events --kind-prefix authn` and see the
	// full lifecycle. On flips in either direction. The
	// app.updated row already carries the old/new snapshot
	// of require_authn; this row is a single-purpose
	// signal. Not emitted when the field was already in
	// the target state (no-op transition) or when the
	// operator left it unset (no intent to flip).
	switch {
	case req.RequireAuthn != nil && !app.RequireAuthn && updated.RequireAuthn:
		s.audit.Emit(r.Context(), "app.authn_required", &acct.ID, map[string]any{
			"app_id": updated.ID,
			"slug":   updated.Slug,
			"old":    false,
			"new":    true,
		})
	case req.RequireAuthn != nil && app.RequireAuthn && !updated.RequireAuthn:
		s.audit.Emit(r.Context(), "app.authn_disabled", &acct.ID, map[string]any{
			"app_id": updated.ID,
			"slug":   updated.Slug,
			"old":    true,
			"new":    false,
		})
	}
	// Issue #477 / ADR-079 + ADR-118: emit app.public_auth_changed on
	// mode transitions. Same single-purpose, single-keyword-greppable
	// shape as app.eviction_priority_changed above so operators
	// can `gregale audit-events --kind-prefix public_auth` and
	// see every mode flip without parsing the larger app.updated
	// payload. NOT emitted when the field was already in the
	// target state (no-op transition) or when the operator left
	// it unset (no intent to flip).
	//
	// Redaction posture (load-bearing — see ADR-079 §Decision
	// "re-redaction invariant"): the payload carries mode only
	// (open|bearer|basic|ip_allowlist) and a `has_basic_creds`
	// bool flag. Plaintext username / password / sealed blob are
	// NEVER recorded anywhere on the audit stream — neither this
	// row nor any future contributor adding logging in the
	// gatewayd-internal-side path. has_basic_creds answers "did
	// the customer rotate credentials on this PATCH?" without
	// revealing the value.
	//
	// ADR-118: `public_auth_ip_allowlist_entry_count` is the
	// INTEGER count of CIDRs after canonicalisation + dedup,
	// NEVER the CIDR strings themselves. Operators can answer
	// "did the customer change the size of the allowlist?" from
	// the count without seeing the contents. The CIDR strings
	// are not PII per se, but the allowlist can reveal
	// partner-customer ranges (an abuse-floor partner
	// allowlist like 198.51.100.0/24 + 203.0.113.0/24 would
	// tell an attacker which customer is behind the app); the
	// invariant is to record presence + size, never contents.
	if req.PublicAuth != nil && app.PublicAuthMode != updated.PublicAuthMode {
		s.audit.Emit(r.Context(), "app.public_auth_changed", &acct.ID, map[string]any{
			"app_id":          updated.ID,
			"slug":            updated.Slug,
			"old":             app.PublicAuthMode,
			"new":             updated.PublicAuthMode,
			"has_basic_creds": req.PublicAuth.Mode == api.AppPublicAuthModeBasic,
			"public_auth_ip_allowlist_entry_count": countIPAllowlistAudit(
				req.PublicAuth.Mode, req.PublicAuth.IPAllowlist),
		})
	}
	if req.Visibility != nil && api.NormalizeAppVisibility(app.Visibility) != api.NormalizeAppVisibility(updated.Visibility) {
		s.audit.Emit(r.Context(), "app.visibility_changed", &acct.ID, map[string]any{
			"app_id": updated.ID,
			"slug":   updated.Slug,
			"old":    string(api.NormalizeAppVisibility(app.Visibility)),
			"new":    string(api.NormalizeAppVisibility(updated.Visibility)),
		})
	}
	resp := s.appResponseWithContext(r.Context(), updated, acct.Plan)
	writeJSON(w, http.StatusOK, s.withParkedDeploymentRef(r.Context(), resp, updated))
}

// resolveUpdateResourceProfile expands a named profile into the existing
// RAM/CPU update fields before validation and persistence. Explicit values may
// accompany a profile only when they agree with its resolved shape; this keeps
// a typo or ambiguous request from silently selecting the wrong cgroup quota.
func resolveUpdateResourceProfile(req *api.UpdateAppRequest) *api.Problem {
	if req.ResourceProfile == nil {
		return nil
	}
	profile, ok := api.ResourceProfileSpecFor(*req.ResourceProfile)
	if !ok {
		return api.ErrInvalidResourceProfile(*req.ResourceProfile)
	}
	if req.RAMMB != nil && *req.RAMMB != profile.MemoryMB {
		return api.ErrResourceProfileConflict("ram_mb", profile.Name, profile.MemoryMB, *req.RAMMB)
	}
	if req.CPUMillicores != nil && *req.CPUMillicores != profile.CPUMillicores {
		return api.ErrResourceProfileConflict("cpu_millicores", profile.Name, profile.CPUMillicores, *req.CPUMillicores)
	}
	memory, cpu := profile.MemoryMB, profile.CPUMillicores
	req.RAMMB = &memory
	req.CPUMillicores = &cpu
	return nil
}

// deleteApp parks an app in the seven-day restore window. Child rows and the
// last live deployment remain intact until pkg/grace hard-deletes the expired
// tombstone.
func (s *server) deleteApp(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	// A PR preview is one workload of its PR environment. Deleted alone it
	// left its siblings serving to the end of their lease and stayed
	// restorable; delete tears down the whole environment, as
	// POST /v1/preview/{slug}/destroy does.
	if app.PreviewOfSlug != "" && app.PreviewPrNumber > 0 {
		if s.tearDownPreviewEnvironment(w, r, acct, app, "preview.destroyed_by_customer") {
			w.WriteHeader(http.StatusNoContent)
		}
		return
	}
	if st, ok := s.store.(state.ObjectBucketStore); ok {
		buckets, err := st.ListObjectBuckets(r.Context(), acct.ID, app.ID)
		if err != nil {
			object.BucketProblem(w, err)
			return
		}
		if len(buckets) != 0 {
			api.WriteProblem(w, appHasBucketsProblem(app.Slug, buckets))
			return
		}
	}
	if problem := s.appPostgresBindingsProblem(r.Context(), app); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := s.appBorrowedBindingsProblem(r.Context(), app); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := s.appDependentsProblem(r.Context(), app); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	// Read pending work before scheduling deletion, but cancel it only after
	// the intent transaction accepts the delete. A Git ownership rejection
	// must preserve the live app and its queued work.
	pending, err := s.store.ListInvocationsForApp(r.Context(), app.ID,
		state.InvocationPending, state.InvocationDispatching)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("list-inv"))
		return
	}
	graceUntil := time.Now().UTC().Add(state.AppDeleteGraceDuration())
	parked, err := s.scheduleAppDeletionWithActivity(r.Context(), r, acct, app, graceUntil)
	if err != nil {
		if writeEnvironmentGitOpsOwnershipProblem(w, err) {
			return
		}
		// The 503 alone left no trace of why a delete failed (Hunt 31 H31-13).
		s.log.Warn("apid: delete app failed", "app_id", app.ID, "account_id", acct.ID, "err", err)
		api.WriteProblem(w, trafficproblem.Policy(err, api.ErrCapacity("could not delete app")))
		return
	}
	for _, inv := range pending {
		if err := s.store.CancelInvocation(r.Context(), inv.ID); err != nil && !errors.Is(err, state.ErrNotFound) {
			// Don't fail the delete on a per-row cancel error; the
			// drain will surface the row as failed and the customer
			// sees it in the meter. Logging at warn so it's
			// observable.
			s.log.Warn("deleteApp: cancel invocation",
				"inv", inv.ID, "app", app.ID, "err", err)
		}
	}
	// NotifyAppDelete is the lifecycle cleanup signal consumed by schedd.
	// AppChanged is for app metadata/routing changes and is not subscribed
	// to by the VM teardown path; publishing the delete on that channel can
	// leave a running VM behind after the soft delete.
	_ = s.notif.Notify(r.Context(), db.NotifyAppDelete,
		fmt.Sprintf(`{"slug":"%s","app_id":"%s"}`, app.Slug, app.ID))
	s.log.Info("app deleted", "app", app.ID, "slug", app.Slug, "account", acct.ID)
	// IAM-4 (issue #291): record the soft delete. ADR-035 lists
	// `account.deletion_scheduled` / `account.deletion_restored`
	// for account-level churn; this is the per-app counterpart
	// (spec §9: row goes to AppDeleted, snapshot GC follows on
	// the grace sweeper). data carries the slug so the
	// audit row is searchable even after the row soft-deletes.
	deleted := map[string]any{
		"app_id":             parked.ID,
		"slug":               parked.Slug,
		"delete_grace_until": parked.DeleteGraceUntil,
	}
	s.audit.EmitAs(r.Context(), requestAuditActor(r, acct.ID, deleted), "app.deleted", &acct.ID, deleted)
	w.WriteHeader(http.StatusNoContent)
}

// --- deployments -----------------------------------------------------------

// getDeployment returns one deployment by id.
func (s *server) getDeployment(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	d, err := s.store.DeploymentByID(r.Context(), id)
	if err != nil {
		s.notFound(w, "no such deployment")
		return
	}
	app, err := s.store.AppByID(r.Context(), d.AppID)
	if err != nil || app.AccountID != acct.ID {
		s.notFound(w, "no such deployment")
		return
	}
	if app.Status == state.AppDeleted {
		// The configuration read below excludes deleted apps; answer the
		// final state instead of a 503 that a deploy wait retries forever.
		api.WriteProblem(w, api.ErrAppDeleted(app.Slug))
		return
	}
	response := s.withRolloutHold(r.Context(), s.deploymentResponseWithBuild(r.Context(), d, app))
	response.TaskRolloutsEnabled = s.outboundAI.CanRollout(acct)
	response.CanaryCachePreparation = s.canaryCachePreparationView(r.Context(), d)
	if store, ok := s.store.(canaryCachePreflightStore); ok && d.CanaryTotalSteps >= 2 && state.IsProductionRoutingScope(d.Scope) {
		preflight, err := store.ReadCanaryCachePreflight(r.Context(), d.ID)
		if err != nil && !errors.Is(err, state.ErrNotFound) {
			s.log.Warn("read early canary cache check", "deployment", d.ID, "err", err)
		}
		response.CanaryCachePreflight = preflight
	}
	if store, ok := s.store.(state.DeploymentConfigurationStore); ok {
		configuration, err := store.DeploymentConfiguration(r.Context(), acct.ID, d.ID)
		if errors.Is(err, state.ErrNotFound) {
			s.notFound(w, "no such deployment")
			return
		}
		if err != nil {
			s.log.Error("read deployment configuration status", "deployment_id", d.ID, "err", err)
			api.WriteProblem(w, api.ErrCapacity("could not read deployment configuration status"))
			return
		}
		response.Configuration = &configuration
	}
	response = s.withRelease(r.Context(), response, d)
	writeJSON(w, http.StatusOK, s.withDeploymentFailureEvidence(r.Context(), response))
}

// updateDeploymentMinInstances (issue #557 closure / ADR-074) is the
// PATCH /v1/deployments/{id} handler. The only mutable field on a
// deployment post-create is the cold-wake floor (min_instances);
// image / digest / overrides / sidecars stay immutable (a new
// deployment is the canonical way to change them).
//
// Validation:
//   - 404 on a missing deployment or a deployment that belongs to a
//     different account (IDOR-safe).
//   - 403 on a Free account — Free plans cannot set the per-deployment
//     min_instances floor. Plan tier first (same as the per-app gate
//     at validateUpdateApp) so a Free customer sees the plan error
//     rather than the value error. Pre-#557 / ADR-072 this branch
//     was missing: Free plans masked the bug accidentally because
//     `MaxMinInstances == 0` made `v > planMax` always true, but the
//     wrong error code (422 ErrMaxMinInstancesExceeded, "value") was
//     returned instead of the 403 "plan" code. Any future plan with
//     `MaxMinInstances > 0` and `MinInstancesAllowed = false` would
//     have opened a real bypass.
//   - 422 on a negative value or a value > plan.MaxMinInstances().
//     The plan cap applies to the EFFECTIVE floor per instance
//     (max(app, deployment)), not separately per axis — keeps the
//     Scale ceiling at 10 even when a customer pins both axes.
//   - 400 on a malformed body.
//
// Audit: emits a deployment.min_instances_changed row via the
// existing auditor (kind list frozen by ADR-074 §Decision 6).
func (s *server) updateDeploymentMinInstances(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	d, err := s.store.DeploymentByID(r.Context(), id)
	if err != nil {
		s.notFound(w, "no such deployment")
		return
	}
	app, err := s.store.AppByID(r.Context(), d.AppID)
	if err != nil || app.AccountID != acct.ID {
		s.notFound(w, "no such deployment")
		return
	}
	var req api.UpdateDeploymentRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	if req.MinInstances == nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"min_instances required",
			"min_instances must be present (use 0 to inherit from the parent app)"))
		return
	}
	// Plan tier gate (issue #557 / ADR-072). Must run BEFORE the
	// bounds check so a Free account PATCHing min_instances=1 sees
	// the 403 plan_min_instances_not_allowed rather than the 422
	// max_min_instances_exceeded (the value is legal; the plan is
	// locked). Mirrors the per-app gate at validateUpdateApp:81-87.
	if !acct.Plan.MinInstancesAllowed() {
		api.WriteProblem(w, api.ErrPlanMinInstancesNotAllowed(acct.Plan))
		return
	}
	v := *req.MinInstances
	if v < 0 {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeInvalidMinInstances,
			"min_instances must be >= 0",
			fmt.Sprintf("min_instances = %d; must be >= 0.", v)))
		return
	}
	planMax := planMaxFor(acct)
	if v > planMax {
		api.WriteProblem(w, api.ErrMaxMinInstancesExceeded(v, planMax))
		return
	}
	prev := d.MinInstances
	// ADR-20261111114059: an agent's raise of a deployment's floor is
	// charged to its budget before the write.
	commitBudget, answered := s.chargeDeploymentFloor(w, r, acct, app, d, v)
	if answered {
		return
	}
	updated, err := s.store.UpdateDeploymentMinInstances(r.Context(), id, v)
	if err == nil {
		commitBudget()
	}
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			s.notFound(w, "no such deployment")
			return
		}
		writeCustomerInternalProblem(w, r, s.log, "update deployment minimum instances",
			"Gregale could not update this deployment's minimum instance count.",
			"Retry the request in a moment; if it continues, contact support.", err)
		return
	}
	// Audit emit (issue #557 / ADR-072 §Decision 6). The kind
	// name is the same one the doc comment promised at the top of
	// this function; pre-#557 the emit was a doc-only contract
	// and no row was ever written. Operators correlate the bill
	// change with the PATCH by greppping for the kind. Best-effort:
	// a failure is logged but does not roll back the store write.
	if s.audit != nil {
		s.audit.Emit(r.Context(), "deployment.min_instances_changed", &acct.ID, map[string]any{
			"app":           app.ID,
			"deployment":    updated.ID,
			"min_instances": v,
			"prev":          prev,
		})
	}
	writeJSON(w, http.StatusOK, s.deploymentResponse(r.Context(), updated, app))
}

// updateDeploymentTraffic is the handler for
// PATCH /v1/deployments/{id}/traffic (issue #556 PR-A). The route
// is dedicated — NOT a sibling field on the existing
// /v1/deployments/{id} PATCH — because the request shape differs:
// TrafficPercent is mandatory (a no-field PATCH is meaningless on
// this route) and the pre-existing PATCH enforces min_instances
// presence. Splitting the routes keeps each handler's contract
// crisp and lets the gateway-side pg_notify payload differ without
// touching the min_instances path.
//
// Gate order (mirrors updateDeploymentMinInstances):
//  1. Resolve deployment + IDOR guard (deployment must belong to
//     this account).
//  2. Decode body; require traffic_percent in body.
//  3. Range check [0, 100] — 422 invalid_traffic_percent with
//     WithLimit(100, observed) so the CLI renders the cap.
//     Range-before-plan is intentional: a malformed value is loud
//     regardless of plan, and the plan gate only fires on a legal
//     value (so the operator sees the 403 "plan locked" not a 422
//     "value illegal").
//  4. Plan tier gate (Pro+ only) — 403 plan_traffic_split_not_allowed
//     for Hobby/Free.
//  5. Call store.UpdateDeploymentTraffic (atomic, with FOR UPDATE
//     lock on live rows + Σ = 100 invariant check via
//     RedistributeTraffic largest-remainder — issue #556 PR-C). An active
//     managed canary returns 409 before traffic, audit, or notify writes.
//  6. Audit emit deployment.traffic_percent_changed with
//     {app, deployment, traffic_percent, prev} payload.
//  7. pg_notify `deployment_changed` with kind="traffic" so the
//     PR-B gateway refresh subscriber (cmd/gatewayd-internal/
//     backend.go:298) reloads weights within ~1s. Pre-PR-C the
//     handler emitted no notify and the refresh was dead code on
//     this path.
//
// Audit: best-effort — a failure is logged but does not roll
// back the store write. Same contract as
// deployment.min_instances_changed above.
func (s *server) updateDeploymentTraffic(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	d, err := s.store.DeploymentByID(r.Context(), id)
	if err != nil {
		s.notFound(w, "no such deployment")
		return
	}
	app, err := s.store.AppByID(r.Context(), d.AppID)
	if err != nil || app.AccountID != acct.ID {
		s.notFound(w, "no such deployment")
		return
	}
	var req api.UpdateDeploymentTrafficRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	// Body presence rule: this route's contract is "must carry
	// traffic_percent". A 0 is a legal value (operator wants the
	// row to receive no traffic — used during rollback) and is
	// distinct from "field omitted". Reject the omit case at 400
	// before the plan gate so a malformed body is loud.
	if req.TrafficPercent < 0 || req.TrafficPercent > 100 {
		// Range check first (no plan context needed). 422 with the
		// WithLimit(100, observed) shape so the CLI renders the
		// cap. Distinct from the plan gate's 403 below — a 200/403
		// split keeps the operator UX consistent (legal value, plan
		// locked → 403; illegal value → 422).
		api.WriteProblem(w, api.ErrInvalidTrafficPercent(req.TrafficPercent))
		return
	}
	if err := req.ValidateExpectedTraffic(); err != nil {
		api.WriteProblem(w, api.ErrValidation(err.Error()))
		return
	}
	guardCtx, problem := trafficguard.Prepare(r.Context(), acct.ID, app.ID, &req)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	promotionID, promotionProblem := s.promotionAttempt(guardCtx, r, app, d, req)
	if promotionProblem != nil {
		api.WriteProblem(w, promotionProblem)
		return
	}
	_, supportsBackgroundCheck := s.store.(state.PromotionCheckStore)
	percent := req.TrafficPercent
	if (req.ComparisonRepair != nil && req.ComparisonRepair.Rollout == api.ReleaseAutomationBalanced) ||
		(req.StagedPreviewRoute != nil && req.StagedPreviewRoute.Rollout == api.ReleaseAutomationBalanced) {
		_, supported := s.store.(state.ComparisonCanaryStore)
		_, probes := s.routeProbes.(routeProbeStatusSender)
		if !supported || !probes || s.notif == nil || !s.canaryWorkerReady(r.Context()) {
			api.WriteProblem(w, automaticStagedCanaryWorkerProblem())
			return
		}
		percent = state.BalancedStagedRollout().FirstPercent
	}
	if !req.ValidQueuedRepair() {
		api.WriteProblem(w, api.ErrValidation("select one valid incident, comparison, or failed-promotion repair"))
		return
	}
	if repair := req.QueuedRepair(); repair != nil {
		if promotionID == "" || req.ExpectedReview == nil ||
			deploymentScope(d.Scope) != api.DefaultEnvScope || !supportsReleaseAutomation(app) {
			api.WriteProblem(w, api.ErrValidation("repair verification requires a reviewed default production promotion"))
			return
		}
		if !supportsBackgroundCheck {
			api.WriteProblem(w, api.ErrCapacity("durable repair verification is unavailable"))
			return
		}
		if repair.FromComparison != "" {
			check, problem := s.comparisonRepairPromotionCheck(r, acct, app, d.ID, *repair, *req.ExpectedReview)
			if problem != nil {
				api.WriteProblem(w, problem)
				return
			}
			guardCtx = state.ContextWithComparisonRepairCheck(guardCtx, check)
		} else if repair.FromPromotion != "" {
			check, _, problem := s.promotionRepairCheck(guardCtx, app, d, *repair)
			if problem != nil {
				api.WriteProblem(w, problem)
				return
			}
			guardCtx = state.ContextWithPromotionRepairCheck(guardCtx, check)
		} else if _, problem := s.regressionIncidentLimits(r, acct, app); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}

	checkPath := d.StagedResponsePath()
	if promotionID != "" && req.QueuedRepair() == nil && checkPath != "" && !api.ValidStagedProductionVerificationPath(checkPath) {
		api.WriteProblem(w, api.ErrValidation("stage this release with a concrete app-relative GET path without a query or fragment before verified promotion"))
		return
	}
	queueProductionCheck := supportsBackgroundCheck && req.QueuedRepair() == nil && promotionID != "" &&
		req.ExpectedReview != nil && deploymentScope(d.Scope) == api.DefaultEnvScope &&
		d.Kind == state.DeploymentKindGitHub && supportsReleaseAutomation(app) && api.ValidStagedProductionVerificationPath(checkPath)
	if selection := req.StagedPreviewRoute; selection != nil {
		if !queueProductionCheck || !selection.Valid() {
			api.WriteProblem(w, api.ErrValidation("a saved preview route requires a reviewed production promotion and the original GET path"))
			return
		}
		if problem := s.authorizeStagedPreviewPromotion(r, acct, app, d, *selection); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		checkPath = selection.Path
	}
	if queueProductionCheck {
		guardCtx = state.ContextWithReviewedProductionCheck(guardCtx, checkPath)
	}
	if promotionID != "" {
		guardCtx = state.ContextWithDeploymentPromotion(guardCtx, promotionID, req)
	}
	r = r.WithContext(guardCtx)
	// ADR-20261020085706: a release waiting for approval cannot gain traffic.
	if req.TrafficPercent > d.TrafficPercent {
		if p := s.releaseApprovalTrafficProblem(r, app, d); p != nil {
			api.WriteProblem(w, p)
			return
		}
	}
	// Plan tier gate (issue #556). Pro + Scale only. Hobby is
	// locked: the canary-rollout audience is more expensive
	// (RAM-billable per-running-second for two deployments) than
	// Hobby's "near-Free with a floor" value-prop.
	if !acct.Plan.TrafficSplitAllowed() {
		api.WriteProblem(w, api.ErrPlanTrafficSplitNotAllowed(acct.Plan))
		return
	}
	//nolint:contextcheck // r carries guardCtx, which derives from the request's own context.
	if p := s.trafficIngressProblem(r.Context(), app, d, percent); p != nil {
		api.WriteProblem(w, p)
		return
	}

	prev := d.TrafficPercent
	var updated state.Deployment
	if review := req.ExpectedReview; review != nil {
		scope := deploymentScope(d.Scope)
		if req.TrafficPercent != 100 || req.ExpectedServingDeploymentID == nil || review.AppID != app.ID ||
			review.Scope != scope || (review.EnvironmentID == "") != (scope == api.DefaultEnvScope) {
			api.WriteProblem(w, api.ErrValidation("reviewed promotion requires the exact app and environment at 100% traffic and a serving guard"))
			return
		}
		if scope == api.DefaultEnvScope && (promotionID == "" || !sameReleaseEvidenceID(review.LatestDeploymentID, d.ID)) {
			api.WriteProblem(w, api.ErrValidation("reviewed default production promotion requires an attempt ID and the reviewed candidate"))
			return
		}
	}
	guardCtx, eventLoss, problem := releaseevents.PrepareLossPromotion(guardCtx, s.store, acct.ID, d, req.TrafficPercent, req.EventLossPolicy)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	r = r.WithContext(guardCtx)
	// Each serving release needs its own instance; refuse a split the app
	// could not run whole.
	releaseLimit := api.TrafficSplitMaxReleases(app.MaxConcurrency, acct.Plan)
	var gateProblem *api.Problem
	gateProblem, err = s.withBindingReleaseTraffic(r, acct, app, d, percent, func(ctx context.Context) error {
		ctx = state.WithTrafficSplitReleaseLimit(ctx, releaseLimit)
		ctx = state.WithExpectedTrafficWeights(ctx, req.ExpectedTraffic)
		var writeErr error
		if req.ExpectedReview != nil {
			store, ok := s.store.(state.ReviewedTrafficStore)
			if !ok {
				return state.ErrReleaseReviewChanged
			}
			updated, writeErr = store.UpdateDeploymentTrafficReviewed(ctx, id, percent, *req.ExpectedServingDeploymentID, *req.ExpectedReview)
		} else if req.ExpectedServingDeploymentID != nil {
			updated, writeErr = s.store.UpdateDeploymentTraffic(ctx, id, req.TrafficPercent, *req.ExpectedServingDeploymentID)
		} else {
			updated, writeErr = s.store.UpdateDeploymentTraffic(ctx, id, req.TrafficPercent)
		}
		return writeErr
	})
	releaseevents.RecordLossPromotion(guardCtx, s.audit, acct, app, eventLoss)
	if problem := releaseevents.LossPromotionProblem(err, eventLoss); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if gateProblem != nil {
		api.WriteProblem(w, gateProblem)
		return
	}
	if err != nil {
		if writeReleaseReviewError(w, err) {
			return
		}
		var limitErr *state.TrafficSplitReleaseLimitError
		switch {
		case errors.Is(err, state.ErrNotFound):
			s.notFound(w, "no such deployment")
		case errors.Is(err, state.ErrInvalidTrafficPercent):
			// Store-layer backstop tripped (e.g. target row was
			// not 'live' at the moment of stamp). Translate to
			// the canonical 422 shape.
			api.WriteProblem(w, api.ErrInvalidTrafficPercent(req.TrafficPercent))
		case errors.Is(err, state.ErrDeploymentNotLive):
			status := string(d.Status)
			if current, readErr := s.store.DeploymentByID(guardCtx, id); readErr == nil {
				status = string(current.Status)
			}
			api.WriteProblem(w, api.ErrDeploymentNotLive(status))
		case errors.Is(err, state.ErrTrafficResidualUnassigned):
			api.WriteProblem(w, api.ErrTrafficResidualUnassigned(100-req.TrafficPercent))
		case errors.Is(err, state.ErrTrafficPercentSumInvalid):
			// Defensive 409 — unreachable in the live-siblings case
			// (largest-remainder redistribution is Σ=100 by
			// construction), but reachable when the caller asks
			// for target=0 on a sole live row (legitimate Σ=0 —
			// pinned by TestPg_UpdateDeploymentTraffic_SoleLiveRow).
			api.WriteProblem(w, api.ErrTrafficPercentSumInvalid(0))
		case errors.Is(err, state.ErrSafeReleaseLeaseUnavailable):
			api.WriteProblem(w, automaticStagedCanaryWorkerProblem())
		case trafficguard.PromotionProblem(err) != nil:
			api.WriteProblem(w, trafficguard.PromotionProblem(err))
		case promotionAttemptProblem(err) != nil:
			api.WriteProblem(w, promotionAttemptProblem(err))
		case errors.Is(err, state.ErrTrafficServingChanged) && req.ExpectedTraffic != nil:
			api.WriteProblem(w, api.ErrTrafficSplitChanged())
		case errors.Is(err, state.ErrTrafficServingChanged):
			api.WriteProblem(w, api.ErrTrafficServingChanged())
		case errors.Is(err, state.ErrStagedGitHubCheckRequired):
			api.WriteProblem(w, stagedGitHubCheckProblem("Refresh the release and retry promotion after its required job passes."))
		case errors.Is(err, state.ErrDeploymentCheckPolicyChanged):
			api.WriteProblem(w, deploymentCheckPolicyChangedProblem())
		case errors.Is(err, state.ErrStagedPreviewRouteRequired):
			api.WriteProblem(w, stagedPreviewRouteProblem("The saved preview route must pass on this exact staged release before it receives traffic."))
		case errors.Is(err, state.ErrStagedBrowserCheckRequired):
			api.WriteProblem(w, stagedBrowserGateProblem("The exact staged deployment must pass its browser check before it receives traffic."))
		case errors.Is(err, state.ErrTrafficChangeDuringCanary):
			api.WriteProblem(w, s.trafficChangeDuringCanaryProblem(guardCtx, app))
		case errors.As(err, &limitErr):
			api.WriteProblem(w, api.ErrTrafficSplitReleaseLimit(limitErr.Limit, limitErr.Requested))
		case errors.Is(err, state.ErrMCPTaskCompatibilityGate):
			api.WriteProblem(w, api.ErrMCPTaskCompatibilityGate(err.Error()))
		case errors.Is(err, state.ErrReleaseEventHandlerCheckRequired):
			api.WriteProblem(w, trafficproblem.Policy(err, nil))
		default:
			writeCustomerInternalProblem(w, r, s.log, "update deployment traffic split",
				"Gregale could not update this deployment's traffic split.",
				"Refresh the deployment status before retrying.", err)
		}
		return
	}
	if s.audit != nil {
		s.audit.Emit(guardCtx, "deployment.traffic_percent_changed", &acct.ID, map[string]any{
			"app":             app.ID,
			"deployment":      updated.ID,
			"traffic_percent": req.TrafficPercent,
			"prev":            prev,
		})
	}
	// Background checks publish the routing notification with the receipt.
	// For other requests, notify the gateway so the refresh subscriber reloads
	// weights within ~1s. Pre-PR-C (issue #556 PR-A) the handler
	// emitted no notify and `faas traffic set` was silently a no-op
	// for the running gateway until an unrelated `deployment_changed`
	// fired (new deploy, supersede, rollback). The kind="traffic"
	// discriminant lets the subscriber (and any future audit
	// pipeline) distinguish a weight change from a status change;
	// the existing subscriber ignores the field, so this is purely
	// additive. Failure is logged-and-continued — same contract as
	// the audit emit above.
	if s.notif != nil && req.QueuedRepair() == nil && !queueProductionCheck {
		if err := s.notif.Notify(guardCtx, db.NotifyDeploymentChanged,
			fmt.Sprintf(`{"kind":"traffic","app_id":"%s","deployment_id":"%s","traffic_percent":%d}`,
				app.ID, updated.ID, req.TrafficPercent)); err != nil {
			s.log.Warn("apid: notify deployment_changed (traffic) failed", "err", err)
		}
	}
	resp := s.deploymentResponse(guardCtx, updated, app)
	resp.EventLossPromotion = releaseevents.LossPromotionReceipt(eventLoss)
	writeJSON(w, http.StatusOK, resp)
}

// planMaxFor resolves the per-plan MaxMinInstances cap for the
// account. Falls back to 0 for unknown plans (fail-closed — Free
// plan cannot configure any floor).
func planMaxFor(acct state.Account) int {
	return acct.Plan.MaxMinInstances()
}

// rollbackApp re-primes the most recent superseded deployment per spec §9.
// The request starts an asynchronous readiness gate: the target is verified
// and queued for a real cold boot while the current release remains live.
// Imaged performs the eventual atomic cutover only after readiness and the
// public hosting smoke succeed.
//
// SAFE-RELEASES-G (issue #976) adds an optional request body field
// target_deployment_id. When set, the handler validates that the named
// deployment (a) belongs to this app and (b) is superseded or live with zero
// traffic, then prepares it. When omitted, the platform chooses the most-recent superseded
// deployment. The audit emit carries a `mode` field
// so the dashboard can render "latest" vs "specific" differently.
func (s *server) rollbackApp(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	// SAFE-RELEASES-G: optionally target a specific deployment by id.
	// Body is optional (legacy callers POST without a body); decodeJSON
	// returns an error on malformed input which we treat as 400, but an
	// empty body is fine (Decodable zero-value + no error).
	var req api.RollbackRequest
	if r.ContentLength != 0 {
		if err := decodeJSON(r, &req); err != nil {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid rollback request", err.Error()))
			return
		}
	}
	if seconds := req.CutoverWithinSeconds; seconds != nil && (*seconds <= 0 || req.RestoreDatabases || req.AlertRuleID != nil || req.TargetDeploymentID == nil || req.ExpectedCurrentDeploymentID == nil) {
		api.WriteProblem(w, api.ErrValidation("cutover_within_seconds requires a positive duration and an exact checked code rollback"))
		return
	}
	if req.Progressive || req.GuardRegressions || req.TrafficWindowSeconds != 0 || req.Verify || req.VerifyBeforeCutover || req.UndoOnHealthFailure || req.VerifyLiveTraffic || req.VerifyLatency || req.UndoOnLiveTrafficFailure || req.UndoOnLatencyFailure {
		if problem := s.requireRollbackHealth(app, &req); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	if req.HealthPolicy != nil {
		if !req.RestoreDatabases && !req.Verify {
			api.WriteProblem(w, api.ErrValidation("health_policy requires restore_databases or verify"))
			return
		}
		if err := req.HealthPolicy.Validate(); err != nil {
			api.WriteProblem(w, api.ErrValidation(err.Error()))
			return
		}
	}
	if req.RestorePlanHash != nil && (!req.RestoreDatabases || !req.AcknowledgeReleases || !api.ValidRollbackPlanHash(*req.RestorePlanHash)) {
		api.WriteProblem(w, api.ErrValidation("restore_plan_hash requires an acknowledged database restore and a lowercase SHA-256 digest"))
		return
	}
	if req.LastHealthy {
		pinned, problem := s.pinLastHealthy(r, app, &req)
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		r = pinned
	}
	attempt, problem := s.rollbackAttempt(r.Context(), r, acct, app, req)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if req.PromotionAttemptID != "" || req.RestoreLastPassing {
		mode := app.Manifest.ExecutionMode
		if !api.ValidDeploymentAttemptID(req.PromotionAttemptID) || attempt == "" ||
			(mode != "" && mode != api.ExecutionModeRequest) || !supportsReleaseAutomation(app) {
			api.WriteProblem(w, api.ErrValidation("rollback verification requires an exact checked rollback from a failed public HTTP promotion"))
			return
		}
		if _, ok := s.store.(state.RollbackCheckStore); !ok {
			api.WriteProblem(w, api.ErrCapacity("durable rollback verification is unavailable"))
			return
		}
		if req.ComparisonID != "" {
			r = r.WithContext(state.ContextWithComparisonRollbackVerification(r.Context(), req.PromotionAttemptID, req.ComparisonID))
		} else {
			r = r.WithContext(state.ContextWithRollbackVerification(r.Context(), req.PromotionAttemptID, req.RestoreLastPassing))
		}
	}
	if req.RestoreDatabases {
		// The switch belongs to database-rollbacks (ADR-20261023181931, split
		// from postgres-restore by ADR-20261031091607): while that capability
		// is off for the caller, the field answers as the unknown field it is
		// to them, like its hidden routes.
		if !s.capabilityEnabledFor("database-rollbacks", acct, app) {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid rollback request", `json: unknown field "restore_databases"`))
			return
		}
		s.startDatabaseSwitch(w, r, acct, app, req)
		return
	}
	if req.ExpectedCurrentDeploymentID != nil {
		checkedRequest := r
		if attempt != "" {
			checkedRequest = r.WithContext(state.ContextWithCheckedRollbackAttempt(r.Context(), attempt))
		}
		s.startCheckedRollback(w, checkedRequest, acct, app, req)
		return
	}
	if req.Reason != "" {
		api.WriteProblem(w, bindingPromotionValidation("reason requires an exact checked rollback"))
		return
	}

	trigger := state.RollbackTriggerManual
	if req.AlertRuleID != nil && *req.AlertRuleID != "" {
		trigger = state.RollbackTriggerAlert
	}
	if s.heldPlainRollback(w, r, acct, app, req) {
		return
	}
	target, operation, problem := s.rollbackAppCore(r, acct, app, req, trigger)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	response := s.deploymentResponse(r.Context(), target, app)
	response.RollbackOperation = operation
	s.revalidateRolledBackSignature(r.Context(), app)
	s.warnRollbackCrons(r.Context(), w, app, target)
	writeJSON(w, http.StatusAccepted, response)
}

// revalidateRolledBackSignature asks imaged to verify the app's live signed
// images again after a rollback (ADR-20261020085706 amendment 14). A rollback
// target was verified when it was built, against the trusted signers of the
// time; a signer removed since (a leaked key) or signing turned on since must
// not bring it back into service. imaged's revalidation reads the trust table
// and quarantines an image that no longer verifies; its periodic sweep is the
// durable fallback when this wake-up is lost.
func (s *server) revalidateRolledBackSignature(ctx context.Context, app state.App) {
	if s.notif == nil || (!app.RequireSigned && !app.SecurityPolicy.RequiresSignedImage()) {
		return
	}
	_ = s.notif.Notify(ctx, db.NotifyTrustedSignerChanged,
		fmt.Sprintf(`{"kind":"rollback","app_id":"%s"}`, app.ID))
}

// warnRollbackCrons tells the caller which crons outlive a rollback
// (cronrun.RollbackNotice); the CLI prints a Warning header as a notice.
func (s *server) warnRollbackCrons(ctx context.Context, w http.ResponseWriter, app state.App, target state.Deployment) {
	crons, err := s.store.ListCronsForApp(ctx, app.ID)
	if err != nil {
		return
	}
	if notice := cronrun.RollbackNotice(crons, target.CreatedAt); notice != "" {
		w.Header().Add("Warning", `299 - "`+notice+`"`)
	}
}

// zeroTrafficRollbackCandidates lists, newest first, the app's live
// deployments receiving 0% traffic: explicit rollback targets that the default
// rollback cannot choose between. A traffic split followed by `traffic
// promote` leaves the former production deployment in this state rather than
// superseded. The list is advisory; a read error just omits it.
func (s *server) zeroTrafficRollbackCandidates(ctx context.Context, appID string) []string {
	const scan = 50
	deployments, err := s.store.ListDeploymentsForApp(ctx, appID, scan, 0)
	if err != nil {
		return nil
	}
	var out []string
	for _, d := range deployments {
		if d.Status != state.DeployLive || d.TrafficPercent != 0 {
			continue
		}
		ref := d.ID
		if d.Revision > 0 {
			ref = fmt.Sprintf("v%d", d.Revision)
		}
		out = append(out, ref)
		if len(out) == 5 {
			break
		}
	}
	return out
}

// plainRollbackScope picks the environment a plain rollback restores. The
// request names no environment, so it is production whenever production
// serves, otherwise the app's only serving environment. A rollback chosen
// across environments rolled back staging while the bad production release
// kept serving. ok is false when several non-production environments serve
// and production does not: the caller must name the target.
func (s *server) plainRollbackScope(ctx context.Context, appID string) (string, bool) {
	rows, err := s.store.LiveDeployments(ctx, appID)
	if err != nil {
		return state.DefaultEnvScope, true
	}
	production := state.ProductionRoutingDeployments(rows)
	for _, d := range production {
		if d.TrafficPercent > 0 {
			return d.Scope, true
		}
	}
	others := map[string]bool{}
	for _, d := range rows {
		if d.TrafficPercent > 0 && !state.IsProductionScope(d.Scope) {
			others[d.Scope] = true
		}
	}
	switch {
	case len(others) == 1:
		for scope := range others {
			return scope, true
		}
	case len(others) > 1:
		return "", false
	case len(production) > 0:
		return production[0].Scope, true
	}
	return state.DefaultEnvScope, true
}

func rollbackEnvironmentAmbiguousProblem(appSlug string) *api.Problem {
	return api.NewProblem(http.StatusConflict, api.CodeNoRollbackTarget,
		"More than one environment serves this app",
		fmt.Sprintf("the app serves in several environments and none is production, so a plain rollback cannot tell which one to restore. Name the release: gregale rollback %s --to <deployment|vN>", appSlug)).
		WithDocs("https://gregale.dev/docs/deploys#revisions")
}

// trafficSplit describes a scope whose traffic more than one deployment
// shares: earlier is the oldest of them as a retypeable ref, and canary is
// set while a canary rollout owns the weights.
type trafficSplit struct {
	earlier string
	canary  bool
}

// trafficSplitEarlierRelease reports whether more than one deployment of the
// scope serves a share of traffic. A plain rollback then has no single
// previous release: the latest superseded row is one nobody serves, so
// `rollback` re-activated a release the customer had rolled away from while
// the split stayed in place (H10-10). A split in another environment does not
// block this one's rollback.
func (s *server) trafficSplitEarlierRelease(ctx context.Context, appID, scope string) (trafficSplit, bool) {
	deployments, err := s.store.LiveDeployments(ctx, appID)
	if err != nil {
		return trafficSplit{}, false
	}
	var rows []state.Deployment
	var split trafficSplit
	for _, d := range deployments {
		if d.Status != state.DeployLive || recoveryScope(d.Scope) != recoveryScope(scope) {
			continue
		}
		// The same test the store applies before refusing a traffic change
		// with ErrTrafficChangeDuringCanary.
		if d.CanaryTotalSteps > 0 && (d.RolloutState == "pending" || d.RolloutState == "rolling_out") {
			split.canary = true
		}
		if d.TrafficPercent > 0 && d.TrafficPercent < 100 {
			rows = append(rows, d)
		}
	}
	if len(rows) < 2 {
		return trafficSplit{}, false
	}
	earliest := rows[0]
	for _, d := range rows[1:] {
		if d.CreatedAt.Before(earliest.CreatedAt) {
			earliest = d
		}
	}
	split.earlier = earliest.ID
	if earliest.Revision > 0 {
		split.earlier = fmt.Sprintf("v%d", earliest.Revision)
	}
	return split, true
}

// rollbackDuringTrafficSplitProblem names the way back from a split. During a
// canary the traffic routes refuse every weight change, so promoting the
// earlier release is refused too; aborting the rollout is what hands its
// traffic back to the release it replaced.
func rollbackDuringTrafficSplitProblem(appSlug string, split trafficSplit) *api.Problem {
	if split.canary {
		return api.NewProblem(http.StatusConflict, api.CodeNoRollbackTarget,
			"A release is still rolling out",
			fmt.Sprintf("the newest release is still rolling out, so traffic is split and there is no single previous release to roll back to. Stop the rollout and return its traffic to the release it replaced: gregale rollouts recover %s --action abort", appSlug)).
			WithDocs("https://gregale.dev/docs/deploys#revisions")
	}
	return api.NewProblem(http.StatusConflict, api.CodeNoRollbackTarget,
		"Traffic is split between deployments",
		fmt.Sprintf("more than one deployment serves traffic, so there is no single previous release to roll back to. Return all traffic to the earlier release: gregale release traffic rollback %s --to %s", appSlug, split.earlier)).
		WithDocs("https://gregale.dev/docs/deploys#revisions")
}

// rollbackAppCore performs the shared rollback state transition for the REST
// and dashboard surfaces. The caller owns authentication and app lookup;
// this helper owns target selection, notifications, and audit records so the
// two entry points cannot drift. It also opens the ADR-1446 outcome ledger
// row; the returned receipt is nil only when that write failed, and the
// rollback itself still proceeds.
// rollbackTargetArtifactsReclaimed refuses a rollback whose target's layers
// were reclaimed: it could not cold boot, and its readiness prime would only
// fail later (Hunt 21 H21-1).
func rollbackTargetArtifactsReclaimed() *api.Problem {
	return api.ErrRollbackTargetIneligible("the rollback target's build artifacts were reclaimed, so it cannot start; redeploy that release instead")
}

func (s *server) rollbackAppCore(r *http.Request, acct state.Account, app state.App, req api.RollbackRequest, trigger string) (_ state.Deployment, _ *api.RollbackOperation, problem *api.Problem) {
	ctx := r.Context()
	alertRuleID := uuid.Nil
	if req.AlertRuleID != nil && *req.AlertRuleID != "" {
		if parsed, parseErr := uuid.Parse(*req.AlertRuleID); parseErr == nil {
			alertRuleID = parsed
		}
	}
	plan, problem := s.planRollback(r, acct, app, req)
	if problem != nil {
		return state.Deployment{}, nil, problem
	}
	if personRollbackTrigger(trigger) {
		use, p := s.useRollbackApproval(ctx, app, plan.target, plan.current.ID)
		if p != nil {
			return state.Deployment{}, nil, p
		}
		// An approval is used only by a rollback that applies.
		defer func() { s.settleRollbackApproval(ctx, use, problem == nil) }()
	}
	target, current, mode, crossed := plan.target, plan.current, plan.mode, plan.crossed
	var err error
	priorTargetStatus := target.Status
	if req.AcknowledgeReleases {
		ctx = state.WithRollbackReleaseReview(ctx, crossed)
	}
	target, err = s.store.PrepareDeploymentRollback(ctx, app.ID, target.ID)
	if err != nil {
		if errors.Is(err, state.ErrCheckedRollbackChanged) {
			return state.Deployment{}, nil, api.NewProblem(http.StatusConflict, "rollback_deployment_changed", "Serving release changed", "The release whose health was checked no longer serves all traffic; this rollback was not applied.")
		}
		if errors.Is(err, state.ErrLayerArtifactRetired) {
			return state.Deployment{}, nil, rollbackTargetArtifactsReclaimed()
		}
		if errors.Is(err, state.ErrNoRollbackTarget) || errors.Is(err, state.ErrRollbackTargetAlreadyLive) {
			return state.Deployment{}, nil, api.ErrRollbackTargetIneligible("rollback target changed state while the request was being validated; refresh deployments and retry")
		}
		return state.Deployment{}, nil, trafficproblem.Policy(err, api.ErrCapacity("could not prepare rollback target"))
	}
	primePayload, marshalErr := json.Marshal(map[string]string{
		"app_id": app.ID, "deployment_id": target.ID,
	})
	if marshalErr != nil {
		_ = s.store.UpdateDeploymentStatus(ctx, target.ID, priorTargetStatus, "")
		return state.Deployment{}, nil, api.ErrCapacity("could not encode rollback readiness request")
	}
	if err := s.notif.Notify(ctx, db.NotifySnapshotPrime, string(primePayload)); err != nil {
		// NotifySnapshotPrime is durable in production, so an error means no
		// handoff committed. Restore eligibility while leaving the current live
		// deployment untouched.
		_ = s.store.UpdateDeploymentStatus(ctx, target.ID, priorTargetStatus, "")
		return state.Deployment{}, nil, api.ErrCapacity("could not queue rollback readiness check")
	}
	s.log.Info("app rollback readiness requested", "app", app.ID, "from", current.ID, "to", target.ID, "account", acct.ID, "mode", mode)
	s.audit.Emit(ctx, "app.rollback_requested", &acct.ID, map[string]any{
		"app_id": app.ID, "from": current.ID, "to": target.ID, "mode": mode, "status": target.Status,
	})
	auditDeploymentID := current.ID
	if auditDeploymentID == "" {
		auditDeploymentID = target.ID
	}
	depUUID, parseErr := uuid.Parse(auditDeploymentID)
	if parseErr != nil {
		s.log.Warn("rollback: parse audit deployment_id failed", "deployment", auditDeploymentID, "err", parseErr.Error())
		depUUID = uuid.Nil
	}
	var acctUUID *uuid.UUID
	if parsed, parseErr := uuid.Parse(acct.ID); parseErr == nil {
		acctUUID = &parsed
	}
	auditEntry := state.DeploymentAudit{
		DeploymentID: depUUID, AccountID: acctUUID, Kind: state.DeployRolledBack,
		Actor: "apid:rollback", At: time.Now().UTC(),
		Data: json.RawMessage(safetext.JSONObject(struct {
			From            string   `json:"from"`
			To              string   `json:"to"`
			Mode            string   `json:"mode"`
			Phase           string   `json:"phase"`
			CrossedReleases []string `json:"crossed_releases,omitempty"`
		}{From: current.ID, To: target.ID, Mode: mode, Phase: "readiness_requested", CrossedReleases: crossedReleaseIDs(crossed)})),
	}
	if alertRuleID != uuid.Nil {
		auditEntry.AlertRuleID = &alertRuleID
	}
	if _, err := s.store.AppendDeploymentAudit(ctx, auditEntry); err != nil {
		s.log.Warn("rollback: append deployment_audit failed", "app", app.ID, "deployment", target.ID, "err", err.Error())
	}
	activity := state.OrgActivity{
		Kind: "deploy.rollback_requested", SourceType: "rollback.requested", SourceID: activitySourceID(r, target.ID),
		Data: activityData(map[string]any{"from": current.ID, "to": target.ID, "mode": mode, "phase": "readiness_requested"}),
	}
	if targetID, err := uuid.Parse(target.ID); err == nil {
		activity.DeploymentID = &targetID
	}
	s.recordAppActivity(ctx, r, acct, app, activity)
	if trigger != state.RollbackTriggerManual {
		s.freezeAfterAutomaticRollback(ctx, app, current.ID, automaticRollbackCause(trigger, current))
	}
	return target, s.plainRollbacks().Record(ctx, acct, app, target, current.ID, trigger), nil
}

// rollbackPlan is a checked rollback target: the deployment to restore, the
// one serving now in its scope, how it was chosen, and the release commands
// the rollback crosses (ADR-1448).
type rollbackPlan struct {
	target, current state.Deployment
	mode            string
	crossed         []state.ReleaseRun
}

// planRollback resolves and checks a rollback's target without changing
// anything. Plain rollbacks prepare the target next; a rollback that
// restores the database hands the plan to a database switch
// (ADR-20261023181931).
func (s *server) planRollback(r *http.Request, acct state.Account, app state.App, req api.RollbackRequest) (rollbackPlan, *api.Problem) {
	ctx := r.Context()
	var target state.Deployment
	var err error
	mode := "latest_superseded"
	if req.TargetDeploymentID != nil && *req.TargetDeploymentID != "" {
		mode = "explicit"
		// ADR-198 — accept the customer-facing `v42` handle (or a bare
		// `42`) in place of a uuid. Resolved here, inside the app scope,
		// so a revision can only ever address a deployment of the app
		// named in the request path; the IDOR posture is unchanged.
		// Every downstream error message keeps echoing the original
		// reference so the operator sees the string they typed.
		resolved, problem := s.resolveDeploymentRef(ctx, app.ID, *req.TargetDeploymentID)
		if problem != nil {
			return rollbackPlan{}, problem
		}
		req.TargetDeploymentID = &resolved
		target, err = s.store.GetDeploymentByIDScopedToSuperseded(ctx, app.ID, *req.TargetDeploymentID)
		if err != nil {
			switch {
			case errors.Is(err, state.ErrNoRollbackTarget):
				return rollbackPlan{}, api.ErrRollbackTargetNotFound(fmt.Sprintf("no rollback-eligible deployment with id %q belongs to app %q", *req.TargetDeploymentID, app.Slug))
			case errors.Is(err, state.ErrRollbackTargetAlreadyLive):
				candidate, readErr := s.store.DeploymentByID(ctx, *req.TargetDeploymentID)
				if readErr != nil {
					return rollbackPlan{}, customerCapacityProblem(s.log, "load rollback target state", "Deployment temporarily unavailable",
						"Gregale could not load the rollback target right now.",
						"Retry the request in a moment; if it continues, contact support.", readErr)
				}
				if candidate.Status == state.DeployLive {
					return rollbackPlan{}, api.ErrRollbackTargetAlreadyLive(fmt.Sprintf("deployment %q is already the current live deployment", *req.TargetDeploymentID))
				}
				return rollbackPlan{}, api.ErrRollbackTargetIneligible(fmt.Sprintf("deployment %q has status %q; only a superseded or zero-traffic live deployment can be rolled back", *req.TargetDeploymentID, candidate.Status))
			default:
				return rollbackPlan{}, customerCapacityProblem(s.log, "load rollback target", "Deployment temporarily unavailable",
					"Gregale could not load the rollback target right now.",
					"Retry the request in a moment; if it continues, contact support.", err)
			}
		}
	} else {
		scope, ok := s.plainRollbackScope(ctx, app.ID)
		if !ok {
			return rollbackPlan{}, rollbackEnvironmentAmbiguousProblem(app.Slug)
		}
		if split, ok := s.trafficSplitEarlierRelease(ctx, app.ID, scope); ok {
			return rollbackPlan{}, rollbackDuringTrafficSplitProblem(app.Slug, split)
		}
		target, err = s.store.LatestSupersededDeployment(ctx, app.ID, scope)
		if err != nil {
			return rollbackPlan{}, api.ErrNoRollbackTargetWithCandidates(app.Slug, s.zeroTrafficRollbackCandidates(ctx, app.ID))
		}
	}
	if problem := s.rollbackTargetApprovalProblem(ctx, app, target); problem != nil {
		return rollbackPlan{}, problem
	}
	if policies, ok := s.store.(state.BindingReleasePolicyStore); ok {
		policy, err := policies.GetBindingReleasePolicy(ctx, acct.ID, app.ID, target.Scope)
		if err != nil {
			return rollbackPlan{}, api.ErrCapacity("could not read rollback release policy")
		}
		if policy.Mode == "enforce" && !req.RestoreDatabases {
			return rollbackPlan{}, api.NewProblem(http.StatusConflict, api.CodeBindingReleaseRequired, "Exact rollback required", "Use target_deployment_id and expected_current_deployment_id to start a checked historical rollback.")
		}
	}
	// A database switch needs the replacing release as well. Defer its
	// acknowledgement until the full restore has been planned. The guard
	// still rejects targets invalidated by a previous database restore.
	crossed, problem := s.rollbackReleaseGuard(ctx, app, target, req.AcknowledgeReleases || req.RestoreDatabases)
	if problem != nil {
		return rollbackPlan{}, problem
	}

	if problem := s.verifyRollbackTargetArtifact(ctx, target); problem != nil {
		return rollbackPlan{}, problem
	}
	if problem := s.durable.ValidatorReleaseProblem(ctx, app, target); problem != nil {
		return rollbackPlan{}, problem
	}
	var current state.Deployment
	current, err = s.store.LiveDeploymentForScope(ctx, app.ID, target.Scope)
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return rollbackPlan{}, customerCapacityProblem(s.log, "load current deployment for rollback", "Deployment temporarily unavailable",
			"Gregale could not load the current deployment right now.",
			"Retry the request in a moment; if it continues, contact support.", err)
	}
	if api.ApiContractDiffEnabled() && openapidiff.IsProductionScope(target.Scope) {
		check, gateErr := openapidiff.CheckDeploymentRollback(ctx, s.store, app.ID, target.ID, current.ID, target.Scope)
		if gateErr != nil && !errors.Is(gateErr, openapidiff.ErrSnapshotBaselineMissing) {
			return rollbackPlan{}, api.ErrCapacity("could not evaluate API contract")
		}
		if check.Diff.Blocking() {
			problem := contractGateProblem(check.Diff)
			return rollbackPlan{}, problem
		}
	}
	return rollbackPlan{target: target, current: current, mode: mode, crossed: crossed}, nil
}

func (s *server) verifyRollbackTargetArtifact(ctx context.Context, target state.Deployment) *api.Problem {
	if strings.TrimSpace(target.RootfsKey) == "" {
		if app, err := s.store.AppByID(ctx, target.AppID); err == nil && app.Type == state.AppTypeAgents {
			return nil // no artifact to restore (ADR-20261223120000 §9)
		}
		return api.ErrRollbackTargetUnavailable(fmt.Sprintf("deployment %q has no immutable rootfs artifact key", target.ID))
	}
	return s.verifyRollbackArtifact(ctx, target.ID, target.RootfsKey)
}

func (s *server) verifyRollbackArtifact(ctx context.Context, deploymentID, storageKey string) *api.Problem {
	if s.rollbackArtifactVerifier == nil {
		return customerCapacityProblem(s.log, "verify rollback target", "Deployment temporarily unavailable",
			"Gregale could not verify this deployment right now.",
			"Retry in a few seconds; if it still fails, contact support.", nil)
	}
	err := s.rollbackArtifactVerifier.CheckPresent(ctx, storageKey, "sigs/"+storageKey+".sig")
	if err == nil {
		return nil
	}
	s.log.Warn("rollback artifact verification failed",
		"deployment", deploymentID,
		"rootfs_key", storageKey,
		"err", err)
	var problem *api.Problem
	if artifactstorage.IsNotFound(err) || (errors.As(err, &problem) && problem.Code == api.CodeSigInvalid) {
		return api.ErrRollbackTargetUnavailable(fmt.Sprintf("deployment %q does not have an accessible, attested cold-boot rootfs", deploymentID))
	}
	return api.ErrCapacity("could not verify rollback target artifact").WithHeader("Retry-After", "5")
}

// parkAppIfDeployment requires an atomic deployment comparison before parking.
func (s *server) parkAppIfDeployment(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.parkAppWithGuard(w, r, acct, true)
}

// parkApp marks the app evicted_cold; schedd tears down live instances.
func (s *server) parkApp(w http.ResponseWriter, r *http.Request, acct state.Account) {
	s.parkAppWithGuard(w, r, acct, false)
}

func (s *server) parkAppWithGuard(w http.ResponseWriter, r *http.Request, acct state.Account, required bool) {
	var input struct {
		ExpectedDeploymentID string `json:"expected_deployment_id"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&input); err != nil && !errors.Is(err, io.EOF) {
		api.WriteProblem(w, api.ErrValidation("invalid park request"))
		return
	}
	if required && input.ExpectedDeploymentID == "" {
		api.WriteProblem(w, api.ErrValidation("expected_deployment_id is required"))
		return
	}
	if required {
		var extra any
		if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
			api.WriteProblem(w, api.ErrValidation("invalid park request"))
			return
		}
	}
	if input.ExpectedDeploymentID != "" {
		if _, err := uuid.Parse(input.ExpectedDeploymentID); err != nil {
			api.WriteProblem(w, api.ErrValidation("expected_deployment_id must be a UUID"))
			return
		}
	}

	fresh := false
	if raw := r.URL.Query().Get("fresh"); raw != "" {
		parsed, err := strconv.ParseBool(raw)
		if err != nil {
			api.WriteProblem(w, api.ErrValidation("fresh must be true or false"))
			return
		}
		fresh = parsed
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	// A customer test needs to distinguish a real artifact boot from snapshot
	// restore. Keep this destructive snapshot invalidation scoped to expiring
	// previews; ordinary production park semantics stay unchanged.
	if fresh && app.PreviewOfSlug == "" {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
			"Preview required", "fresh park is available only for preview apps"))
		return
	}
	coldPreparation, err := s.beginScenarioColdPark(r.Context(), acct.ID, app.ID, fresh)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Cold-start preparation unavailable", "finish managed work and use a fresh preview park with one running instance per workload"))
		return
	}
	st := state.AppEvictedCold
	var (
		claimed        bool
		parkTransition state.AppParkTransition
		durablePark    state.AppParkTransitionStore
	)
	if input.ExpectedDeploymentID != "" {
		conditional, ok := s.store.(state.ConditionalAppParkTransitionStore)
		if !ok {
			api.WriteProblem(w, api.ErrCapacity("conditional parking is unavailable"))
			return
		}
		durablePark = conditional
		parkTransition, claimed, err = conditional.BeginAppParkTransitionIfDeployment(r.Context(), app.ID, app.Status, input.ExpectedDeploymentID)
	} else if transitionStore, ok := s.store.(state.AppParkTransitionStore); ok {
		durablePark = transitionStore
		parkTransition, claimed, err = transitionStore.BeginAppParkTransition(r.Context(), app.ID, app.Status)
	} else {
		claimed, err = transitionAppStatus(r.Context(), s.store, app.ID, app.Status, st)
	}
	if errors.Is(err, state.ErrConflict) {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict, "Deployment changed", "expected deployment is no longer the latest app deployment"))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not park app"))
		return
	}
	if !claimed {
		current, readErr := s.store.AppByID(r.Context(), app.ID)
		if readErr != nil || current.Status != state.AppEvictedCold {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict,
				"App lifecycle transition in progress", "retry after the current park or wake operation completes"))
			return
		}
	}
	_ = s.notif.Notify(r.Context(), db.NotifyAppChanged,
		fmt.Sprintf(`{"kind":"parked","slug":"%s","app_id":"%s"}`, app.Slug, app.ID))
	if err := waitForAppInstancesDrained(r.Context(), s.store, app.ID, appParkDrainTimeout, appParkDrainPoll); err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
			api.WriteProblem(w, api.ErrCapacity("app instances did not drain before the park deadline").WithHeader("Retry-After", "1"))
			return
		}
		api.WriteProblem(w, api.ErrCapacity("could not verify app instance drain"))
		return
	}
	if fresh {
		if _, err := state.InvalidateAppSnapshots(r.Context(), s.store, app.ID); err != nil {
			// The client sees only "capacity_unavailable"; without the cause a
			// failed cold scenario run cannot be traced (hunt #10).
			s.log.ErrorContext(r.Context(), "invalidate preview snapshots", "app", app.ID, "err", err)
			api.WriteProblem(w, api.ErrCapacity("could not invalidate preview snapshots"))
			return
		}
		s.audit.Emit(r.Context(), "preview.test_fresh_parked", &acct.ID, map[string]any{
			"app_id": app.ID, "slug": app.Slug,
		})
	}
	if coldPreparation {
		if err := s.completeScenarioColdPark(r.Context(), acct.ID, app.ID); err != nil {
			api.WriteProblem(w, api.ErrCapacity("cold-start preparation receipt is incomplete"))
			return
		}
	}
	if durablePark != nil {
		if _, err := durablePark.CompleteDrainedAppParkTransition(r.Context(), parkTransition.ID); err != nil {
			s.log.WarnContext(r.Context(), "complete drained app.parked webhook", slog.String("app", app.ID), slog.String("err", err.Error()))
		} else if outbox, ok := s.store.(state.AppWebhookEventOutboxStore); ok {
			if _, err := outbox.RelayAppWebhookEventOutboxSource(r.Context(), state.AppWebhookEventAppParked, parkTransition.ID); err != nil {
				s.log.WarnContext(r.Context(), "relay app.parked webhook", slog.String("app", app.ID), slog.String("err", err.Error()))
			}
		}
	} else if err := webhook.Emit(r.Context(), s.store, app.ID, state.AppWebhookEventAppParked, map[string]any{
		"app_id": app.ID, "slug": app.Slug, "status": st, "occurred_at": time.Now().UTC(),
	}); err != nil {
		s.log.WarnContext(r.Context(), "enqueue app.parked webhook", slog.String("app", app.ID), slog.String("err", err.Error()))
	}
	if app.Status != state.AppEvictedCold {
		s.audit.Emit(r.Context(), "app.parked", &acct.ID, map[string]any{
			"app_id": app.ID,
			"slug":   app.Slug,
			"status": st,
		})
	}
	s.log.Info("app parked", "app", app.ID, "account", acct.ID)
	w.WriteHeader(http.StatusNoContent)
}

// wakeApp unparks an evicted_cold app.
func (s *server) wakeApp(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !acct.Active() {
		api.WriteProblem(w, acct.InactiveProblem())
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	dep, problem := s.explicitWakeDeployment(r.Context(), app)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	// schedd makes a wake idempotent when a routable instance is running,
	// so a queued wake for a warm app was never stamped on any instance and
	// `gregale wake --wait` waited out its whole timeout. Report the
	// running instance instead of queueing a wake that cannot complete.
	if running, err := s.store.RunningInstanceForApp(r.Context(), app.ID); err == nil {
		writeJSON(w, http.StatusOK, api.AppWakeResponse{
			WakeID: running.WakeID, AlreadyRunning: true, InstanceID: running.ID,
		})
		return
	} else if !errors.Is(err, state.ErrNotFound) {
		api.WriteProblem(w, api.ErrCapacity("could not read the app's running instances"))
		return
	}
	// A frozen VM thaws under its own wake_id, so the new wake id never
	// reaches an instance. Name the VM so schedd thaws that one and the
	// caller can wait on it (#6639).
	resume := s.frozenInstanceToResume(r.Context(), app.ID, dep.ID)
	wakeID, err := s.enqueueExplicitAppWakeFor(r.Context(), acct, app, resume)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not queue app wake"))
		return
	}
	writeJSON(w, http.StatusAccepted, api.AppWakeResponse{WakeID: wakeID, InstanceID: resume})
}

func (s *server) validateExplicitAppWake(ctx context.Context, app state.App) *api.Problem {
	_, problem := s.explicitWakeDeployment(ctx, app)
	return problem
}

// explicitWakeDeployment returns the live deployment an explicit wake starts,
// or the problem that refuses the wake.
func (s *server) explicitWakeDeployment(ctx context.Context, app state.App) (state.Deployment, *api.Problem) {
	dep, err := s.store.LiveDeployment(ctx, app.ID)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			return state.Deployment{}, api.NewProblem(http.StatusConflict, api.CodeNoLiveDeployment,
				"App has no live deployment", "deploy the app before requesting a wake")
		}
		return state.Deployment{}, api.ErrCapacity("could not resolve the app's live deployment")
	}
	if dep.ParkedReason == string(state.ParkReasonSecurityScanRegressed) {
		return state.Deployment{}, api.NewProblem(http.StatusConflict, api.CodeSecurityPostureBlocked,
			"App is security quarantined",
			"the live deployment has blocking or unavailable image-scan evidence; remediate the image before requesting a wake")
	}
	if app.Status == state.AppEvictedCold {
		if err := waitForAppInstancesDrained(ctx, s.store, app.ID, 0, 0); err != nil {
			if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
				return state.Deployment{}, api.NewProblem(http.StatusConflict, api.CodeConflict,
					"App is still draining", "wait for the preceding park operation to finish before requesting a wake")
			}
			return state.Deployment{}, api.ErrCapacity("could not verify app instance drain")
		}
	}
	return dep, nil
}

// frozenInstanceToResume names the frozen VM of the live deployment that a
// queued wake resumes, or "". A failed read only drops the hint: schedd still
// thaws a frozen VM or boots one.
func (s *server) frozenInstanceToResume(ctx context.Context, appID, deploymentID string) string {
	instances, err := state.ListLiveInstancesForApp(ctx, s.store, appID)
	if err != nil {
		s.log.WarnContext(ctx, "app wake: list live instances", slog.String("app", appID), slog.String("err", err.Error()))
		return ""
	}
	frozen, ok := appwake.ResumableFrozenInstance(instances, deploymentID)
	if !ok {
		return ""
	}
	return frozen.ID
}

func (s *server) enqueueExplicitAppWake(ctx context.Context, acct state.Account, app state.App) (string, error) {
	return s.enqueueExplicitAppWakeFor(ctx, acct, app, "")
}

// enqueueExplicitAppWakeFor queues an explicit wake. instanceID, when set, is
// the frozen VM schedd should thaw for it.
func (s *server) enqueueExplicitAppWakeFor(ctx context.Context, acct state.Account, app state.App, instanceID string) (string, error) {
	wakeUUID, err := uuid.NewV7()
	if err != nil {
		wakeUUID = uuid.New()
		s.log.Warn("app wake: uuid.NewV7 failed, fell back to v4", "app", app.ID, "err", err)
	}
	wakeID := wakeUUID.String()
	request := map[string]string{"app_id": app.ID, "wake_id": wakeID}
	audit := map[string]any{"app_id": app.ID, "slug": app.Slug, "wake_id": wakeID}
	if instanceID != "" {
		request["instance_id"] = instanceID
		audit["instance_id"] = instanceID
	}
	payload, err := json.Marshal(request)
	if err != nil {
		return "", fmt.Errorf("marshal app wake: %w", err)
	}
	if err := s.notif.Notify(ctx, db.NotifyAppWake, string(payload)); err != nil {
		return "", err
	}
	s.audit.Emit(ctx, "app.wake_requested", &acct.ID, audit)
	s.log.Info("app wake requested", "app", app.ID, "account", acct.ID, "wake_id", wakeID, "instance", instanceID)
	return wakeID, nil
}

// restartApp queues either a normal snapshot restart or, with ?fresh=true, a
// rolling runtime-configuration refresh that boots replacements before
// withdrawing old VMs and never captures their old process environment. The
// fresh variant uses a durable notification so an accepted secret rotation
// cannot be lost across a LISTEN interruption.
// appRestartRefusal explains why a restart was refused. A parked app has
// nothing running to restart, and its next wake already boots with the
// current secrets and settings; `secrets set` pointed at restart --fresh and
// got only "only an active app can be restarted" (Hunt 14 H14-83).
func appRestartRefusal(app state.App) *api.Problem {
	if app.Status == state.AppEvictedCold {
		return api.NewProblem(http.StatusConflict, api.CodeConflict, "App is parked",
			fmt.Sprintf("%s is parked, so nothing is running to restart; its next request or wake boots it with the current secrets and settings", app.Slug)).
			WithHint("No restart is needed. To start it now, run gregale wake " + app.Slug + ".")
	}
	return api.NewProblem(http.StatusConflict, api.CodeConflict,
		"App is not active", "only an active app can be restarted")
}

func (s *server) restartApp(w http.ResponseWriter, r *http.Request, acct state.Account) {
	fresh, prob := restartFreshParam(r)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	refreshScope, prob := s.restartRefreshScope(r, app, fresh)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if app.Status != state.AppActive {
		api.WriteProblem(w, appRestartRefusal(app))
		return
	}
	if refreshScope != "" {
		running, err := s.scopeHasResidentInstances(r.Context(), app.ID, refreshScope)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not read the environment's instances"))
			return
		}
		if !running {
			writeJSON(w, http.StatusOK, api.AppRestartNotRunningResponse{NotRunning: true})
			return
		}
	}
	if prob := s.claimRestart(r.Context(), app.ID, fresh, refreshScope); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	wakeID := s.newRestartWakeID(app.ID)
	if prob := s.queueRestart(r.Context(), app, wakeID, fresh, refreshScope); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	s.auditRestart(r.Context(), acct, app, wakeID, fresh, refreshScope)
	writeJSON(w, http.StatusAccepted, api.AppRestartResponse{WakeID: wakeID})
}

func restartFreshParam(r *http.Request) (bool, *api.Problem) {
	raw := r.URL.Query().Get("fresh")
	if raw == "" {
		return false, nil
	}
	fresh, err := strconv.ParseBool(raw)
	if err != nil {
		return false, api.ErrValidation("fresh must be true or false")
	}
	return fresh, nil
}

// claimRestart takes the app's single-flight restart claim and, for a fresh
// restart, stamps the operation boundary in the API request, once. The
// durable scheduler handoff may replay; restamping there would make each
// retry's already-booted replacement look stale again. A scoped restart
// stamps and invalidates only its scope, so production keeps its snapshots
// when staging restarts.
func (s *server) claimRestart(ctx context.Context, appID string, fresh bool, scope string) *api.Problem {
	claimed, err := claimAppRestart(ctx, s.store, appID)
	if err != nil {
		return api.ErrCapacity("could not restart app")
	}
	if !claimed {
		return api.NewProblem(http.StatusConflict, api.CodeConflict,
			"Restart already in progress", "wait for the accepted restart to finish before retrying")
	}
	if !fresh {
		return nil
	}
	if scope != "" {
		_, err = state.InvalidateAppSnapshotsInScope(ctx, s.store, appID, scope)
	} else {
		_, err = state.InvalidateAppSnapshots(ctx, s.store, appID)
	}
	if err != nil {
		s.releaseRestartClaim(ctx, appID)
		return api.ErrCapacity("could not invalidate application snapshots")
	}
	return nil
}

func (s *server) releaseRestartClaim(ctx context.Context, appID string) {
	if err := releaseAppRestartClaim(ctx, s.store, appID); err != nil {
		s.log.Error("runtime config restart: release failed claim", "app", appID, "err", err)
	}
}

func (s *server) newRestartWakeID(appID string) string {
	wakeUUID, err := uuid.NewV7()
	if err != nil {
		wakeUUID = uuid.New()
		s.log.Warn("app restart: uuid.NewV7 failed, fell back to v4", "app", appID, "err", err)
	}
	return wakeUUID.String()
}

// queueRestart hands the claimed restart to schedd. A fresh restart is
// durably queued and releases the claim when it cannot be; the plain restart
// notification is a hint like the park/wake endpoints: the app remains safely
// parked and the reaper reconciles that state, so its failure is logged and
// the restart stays accepted.
func (s *server) queueRestart(ctx context.Context, app state.App, wakeID string, fresh bool, scope string) *api.Problem {
	channel := db.NotifyAppChanged
	payload := fmt.Sprintf(`{"kind":"restart","slug":"%s","app_id":"%s","wake_id":"%s"}`,
		app.Slug, app.ID, wakeID)
	if fresh {
		channel = db.NotifyRuntimeConfigRestart
		payload = runtimeConfigRestartPayload(app.ID, wakeID, scope)
	}
	err := s.notif.Notify(ctx, channel, payload)
	if err == nil {
		return nil
	}
	if fresh {
		s.releaseRestartClaim(ctx, app.ID)
		return api.ErrCapacity("could not queue runtime configuration restart")
	}
	s.log.Warn("app restart: notify schedd failed", "app", app.ID, "err", err)
	return nil
}

func (s *server) auditRestart(ctx context.Context, acct state.Account, app state.App, wakeID string, fresh bool, scope string) {
	auditKind := "app.restart_requested"
	if fresh {
		auditKind = "app.runtime_config_restart_requested"
	}
	s.audit.Emit(ctx, auditKind, &acct.ID, map[string]any{
		"app_id":  app.ID,
		"slug":    app.Slug,
		"wake_id": wakeID,
		"fresh":   fresh,
		"scope":   scope,
	})
	s.log.Info("app restart requested", "app", app.ID, "account", acct.ID, "wake_id", wakeID, "fresh", fresh, "scope", scope)
}

// restartRefreshScope resolves a fresh restart's optional ?scope= to the
// deployment scope schedd refreshes, the way a secret write resolves it, so
// `env set --env staging --restart` replaces staging's instances and leaves
// production running. "" refreshes every live deployment: no scope was
// named, or it names the default or preview lane, which a scoped refresh
// does not select (schedd scopes refreshes to project environments only).
func (s *server) restartRefreshScope(r *http.Request, app state.App, fresh bool) (string, *api.Problem) {
	if r.URL.Query().Get("scope") == "" {
		return "", nil
	}
	if !fresh {
		return "", api.ErrValidation("scope applies only to a fresh restart; add fresh=true")
	}
	scope, _, prob := s.appScopeFromQuery(r, app, false)
	if prob != nil {
		return "", prob
	}
	if !api.ValidProjectEnvironmentSlug(scope) {
		return "", nil
	}
	return scope, nil
}

// scopeHasResidentInstances reports whether a deployment of scope has an
// instance a scoped runtime-config refresh would replace (schedd's
// runtimeConfigResident states). With none, schedd's scoped refresh does no
// work and no instance ever carries the wake id a caller would wait on. It
// reads live rows only, not the app's retained wake history.
func (s *server) scopeHasResidentInstances(ctx context.Context, appID, scope string) (bool, error) {
	deployments, err := s.store.ListDeploymentsForApp(ctx, appID, 0, 0)
	if err != nil {
		return false, err
	}
	inScope := make(map[string]bool)
	for _, deployment := range deployments {
		if deployment.Scope == scope {
			inScope[deployment.ID] = true
		}
	}
	instances, err := state.ListLiveInstancesForApp(ctx, s.store, appID)
	if err != nil {
		return false, err
	}
	for _, instance := range instances {
		if !inScope[instance.DeploymentID] {
			continue
		}
		switch state.State(instance.State) {
		case state.StateWaking, state.StateColdBooting, state.StateRunning, state.StateWarm, state.StateFrozen, state.StateDraining:
			return true, nil
		}
	}
	return false, nil
}

func runtimeConfigRestartPayload(appID, wakeID, scope string) string {
	payload := map[string]string{"app_id": appID, "wake_id": wakeID}
	if scope != "" {
		payload["scope"] = scope
	}
	raw, _ := json.Marshal(payload)
	return string(raw)
}

type appStatusCompareAndSetter interface {
	CompareAndSetAppStatus(context.Context, string, state.AppStatus, state.AppStatus) (bool, error)
}

// appMaxConcurrencyAfter is the app's instance ceiling once this update
// applies: its own max_concurrency, bounded by the plan.
func appMaxConcurrencyAfter(app state.App, req *api.UpdateAppRequest, limits api.Limits) int {
	appMax := app.MaxConcurrency
	if req.MaxConcurrency != nil {
		appMax = *req.MaxConcurrency
	}
	if appMax <= 0 || appMax > limits.MaxConcurrency {
		appMax = limits.MaxConcurrency
	}
	return appMax
}

// minInstancesAboveMaxConcurrency rejects a floor above the app's own
// instance ceiling. The plan bound alone accepted min_instances=3 on an app
// with max_concurrency=1, and the CLI then promised three warm instances
// (production-us hunt #5, H5-38).
func minInstancesAboveMaxConcurrency(minInstances, appMax int) *api.Problem {
	return api.NewProblem(http.StatusUnprocessableEntity, api.CodeInvalidMinInstances,
		"Invalid min_instances",
		fmt.Sprintf("min_instances (%d) exceeds this app's max_concurrency (%d); raise max_concurrency or lower min_instances.", minInstances, appMax)).
		WithLimit(int64(appMax), int64(minInstances)).
		WithDocs("https://gregale.dev/docs/scale-to-zero#opting-out-keep-n-instances-warm-pro-scale")
}

func claimAppRestart(ctx context.Context, store state.Store, appID string) (bool, error) {
	if atomicStore, ok := store.(appStatusCompareAndSetter); ok {
		return atomicStore.CompareAndSetAppStatus(ctx, appID, state.AppActive, state.AppEvictedCold)
	}
	// Compatibility for focused handler test doubles. Production PgStore and
	// the integration MemStore always take the atomic branch above.
	parked := state.AppEvictedCold
	if _, err := store.UpdateApp(ctx, appID, state.UpdateAppParams{Status: &parked}); err != nil {
		return false, err
	}
	return true, nil
}

// restartClaimReleaseTimeout bounds the release write once it is detached from
// the request.
const restartClaimReleaseTimeout = 10 * time.Second

// releaseAppRestartClaim returns a claimed app to active. It runs detached
// from the caller's context: the release follows a failure, which is often
// the request's own deadline, and a release on that context fails too and
// leaves a live app parked; the reaper then stops every serving instance
// (production-us hunt #5, H5-35).
func releaseAppRestartClaim(ctx context.Context, store state.Store, appID string) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), restartClaimReleaseTimeout)
	defer cancel()
	if atomicStore, ok := store.(appStatusCompareAndSetter); ok {
		_, err := atomicStore.CompareAndSetAppStatus(ctx, appID, state.AppEvictedCold, state.AppActive)
		return err
	}
	active := state.AppActive
	_, err := store.UpdateApp(ctx, appID, state.UpdateAppParams{Status: &active})
	return err
}

// renameApp swaps an app's slug atomically (issue #63). Body is
// {"new_slug": "<slug>"}; the handler validates the new slug with the
// same validSlug regex CreateApp uses, then delegates to
// Store.RenameApp. The unique-slug constraint (Postgres) and MemStore's
// in-memory scan both surface collisions as state.ErrConflict; the
// handler maps that to 409 CodeAppRenameFailed so the CLI can render
// an actionable error.
//
// Validates oldSlug ownership via loadApp (returns 404 on unknown app,
// 403 on cross-account access — same as every other handler in this
// file).
func (s *server) renameApp(w http.ResponseWriter, r *http.Request, acct state.Account) {
	oldSlug := r.PathValue("slug")
	app, ok := s.loadApp(w, r, acct, oldSlug)
	if !ok {
		return
	}
	// A preview's slug is its identity (pr-<N>-<app>): renamed, the next
	// PR head no longer finds it and reserves a second preview while this
	// one holds its slot until the lease ends.
	if app.PreviewOfSlug != "" {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict,
			"Preview cannot be renamed", "a preview app's name is derived from its production app; rename the production app instead"))
		return
	}
	var req api.RenameAppRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Bad request", err.Error()))
		return
	}
	if api.IsReservedAppSlug(req.NewSlug) {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
			"Reserved slug", fmt.Sprintf("app slug %q is reserved for a Gregale service", req.NewSlug)))
		return
	}
	if !validSlug(req.NewSlug) {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid slug",
			"slug must be 3-40 chars, lowercase letters, digits, and hyphens"))
		return
	}
	if req.NewSlug == oldSlug {
		// Idempotent no-op: skip the DB round-trip and return the
		// current app shape so retries don't 4xx.
		resp := s.appResponseWithContext(r.Context(), app, acct.Plan)
		writeJSON(w, http.StatusOK, s.withParkedDeploymentRef(r.Context(), resp, app))
		return
	}
	if problem := s.blockedAppNameProblem(acct.ID, req.NewSlug); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	// Route rules name their target by slug, and host rules may name the
	// app's platform hostname: fence their hosts, rename, and point them at
	// the new slug and hostname before the fence lifts (ADR-091 amendments
	// 2026-10-30 and 2026-11-02).
	routeEdit := s.edgeRules.RenameEdit(acct.ID, oldSlug, req.NewSlug)
	convergences, release, prob := s.edgeRules.PrepareReferencedEdit(r.Context(), routeEdit)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	defer release(context.WithoutCancel(r.Context()))
	updated, err := s.store.RenameApp(r.Context(), acct.ID, oldSlug, req.NewSlug)
	if err != nil {
		edgerules.AbortEdgeRuleConvergences(r.Context(), convergences)
		api.WriteProblem(w, appRenameWriteProblem(err, req.NewSlug))
		return
	}
	s.retargetEdgeRulesAfterRename(w, r, acct, updated.ID, oldSlug, req.NewSlug)
	if prob := s.edgeRules.ApplyReferencedEdit(r.Context(), w, routeEdit, updated.ID, convergences); prob != nil {
		s.log.Warn("app renamed; its route rules' fleet convergence is incomplete", "app_id", updated.ID, "detail", prob.Detail)
	}
	s.notifyAppRenamed(r.Context(), acct, updated, oldSlug, req.NewSlug)
	// A rename moves the app's public hostname; the old slug stays held for
	// this account for api.AppSlugHoldDuration (app_slug_holds, bug hunt
	// 2026-10-28 H80). It belongs in the account's audit trail, not only the
	// daemon log (production-us hunt #9: four renames left no audit event).
	s.audit.Emit(r.Context(), "app.renamed", &acct.ID, map[string]any{"app_id": updated.ID, "from": oldSlug, "to": req.NewSlug})
	resp := s.appResponseWithContext(r.Context(), updated, acct.Plan)
	writeJSON(w, http.StatusOK, s.withParkedDeploymentRef(r.Context(), resp, updated))
}

// retargetEdgeRulesAfterRename moves the account's edge rules that name the
// old slug or its platform hostname. The rename itself has committed; rules
// that could not be moved are reported to the caller (a Warning header) and
// in the account's audit trail, not only the daemon log (ADR-091 amendment
// 2026-11-03, review round 9).
func (s *server) retargetEdgeRulesAfterRename(w http.ResponseWriter, r *http.Request, acct state.Account, appID, oldSlug, newSlug string) {
	err := s.edgeRules.RetargetAfterRename(r.Context(), acct.ID, oldSlug, newSlug)
	if err == nil {
		return
	}
	s.log.Error("app renamed but some edge rules still name its old slug or hostname", "app_id", appID, "from", oldSlug, "to", newSlug, "err", err)
	s.audit.Emit(r.Context(), "app.rename_edge_rules_incomplete", &acct.ID, map[string]any{"app_id": appID, "from": oldSlug, "to": newSlug})
	w.Header().Set("Warning", `299 - "the app was renamed, but some edge rules still name `+oldSlug+`; review them with gregale edge rule list `+newSlug+`"`)
}

// --- instances -------------------------------------------------------------

func (s *server) listInstances(w http.ResponseWriter, r *http.Request, acct state.Account) {
	app, ok := s.loadApp(w, r, acct, r.PathValue("slug"))
	if !ok {
		return
	}
	// The live set is not bounded by the app's current max_concurrency: a
	// lowered cap leaves running instances until the reaper parks them, and
	// a rollout overlap adds RolloutConcurrencyGrant. Capping the listing at
	// max_concurrency hid running, billed instances from `gregale ps`
	// (production-us hunt #9, H9-79). Only live rows match, so the history
	// bound is ample.
	limit := api.DefaultInstanceHistoryLimit
	var instances []state.Instance
	var err error
	if r.URL.Query().Get("history") == "true" {
		// History is explicit and still bounded for old, frequently-woken apps.
		instances, err = s.store.ListLatestInstancesForApp(r.Context(), app.ID, api.DefaultInstanceHistoryLimit)
	} else if activeStore, ok := s.store.(interface {
		ListActiveInstancesForApp(context.Context, string, int) ([]state.Instance, error)
	}); ok {
		instances, err = activeStore.ListActiveInstancesForApp(r.Context(), app.ID, limit)
	} else {
		instances, err = s.store.ListLatestInstancesForApp(r.Context(), app.ID, limit)
		instances = slices.DeleteFunc(instances, func(instance state.Instance) bool {
			return !state.State(instance.State).CountsForRAM()
		})
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list instances"))
		return
	}
	var resources map[string]*api.AppInstanceResources
	if r.URL.Query().Get("resources") == "true" {
		w.Header().Set("Cache-Control", "no-store")
		resources = s.appInstanceResources(r.Context(), app.ID, instances)
	}
	out := make([]api.InstanceResponse, 0, len(instances))
	for _, ins := range instances {
		response := instanceResponse(ins, app.EffectiveMinInstances())
		response.Resident = state.State(ins.State).CountsForRAM()
		response.Resources = resources[ins.ID]
		out = append(out, response)
	}
	writeJSON(w, http.StatusOK, out)
}

// --- custom domains --------------------------------------------------------

// domainOutsideForeignWildcard refuses a domain below another tenant's
// verified wildcard (state.ForeignVerifiedWildcard) and reports whether the
// create may continue.
func (s *server) domainOutsideForeignWildcard(ctx context.Context, w http.ResponseWriter, domain string, app state.App) bool {
	wildcard, err := state.ForeignVerifiedWildcard(ctx, s.store, domain, app)
	if err != nil {
		s.log.Warn("create domain: wildcard ownership check failed", "err", err)
		api.WriteProblem(w, api.ErrCapacity("could not check wildcard-domain ownership"))
		return false
	}
	if wildcard != "" {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeValidation, "Domain taken",
			fmt.Sprintf("%s is below the verified wildcard domain %s, which belongs to another account or organization", domain, wildcard)))
		return false
	}
	return true
}

func (s *server) createDomain(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.CreateCustomDomainRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	if req.Domain == "" || req.AppID == "" {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Bad request", "domain and app_id are required"))
		return
	}
	domain := strings.ToLower(strings.TrimSpace(req.Domain))
	if problem := s.domainSettingsProblem(r, acct, domain); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if err := state.ValidateCustomDomainClaim(domain); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid domain", err.Error()))
		return
	}
	if s.platformOwnedDomain(domain) {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid domain", domain+" belongs to Gregale; attach a domain you own"))
		return
	}
	// The public CLI documents --app as an app slug. Keep accepting IDs
	// for existing API clients, but resolve the documented slug form too.
	app, acct, prob := s.namedAppAs(r, acct, req.AppID, true)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	// A preview is torn down with its pull request or lease; a domain on it
	// would stop serving then and keep its slot until the purge.
	if app.PreviewOfSlug != "" {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict,
			"Previews cannot have custom domains", "attach the domain to the production app; a preview answers on its own pr-<N>-<app> host"))
		return
	}
	if problem := s.managedCacheDomainProblem(r.Context(), app); problem != nil {
		s.refuseRedis(w, r, problem, nil, "app_id", app.ID)
		return
	}
	if !s.domainOutsideForeignWildcard(r.Context(), w, domain, app) {
		return
	}
	environmentID := ""
	if req.Environment != "" {
		if !api.ValidProjectEnvironmentSlug(req.Environment) || app.ProjectID == "" {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Invalid environment", "environment must name an environment in the app's project"))
			return
		}
		environment, envErr := s.store.ProjectEnvironmentBySlug(r.Context(), acct.ID, app.ProjectID, req.Environment)
		if envErr != nil {
			if errors.Is(envErr, state.ErrNotFound) {
				api.WriteProblem(w, api.NewProblem(http.StatusNotFound, api.CodeNotFound,
					"Environment not found", "the app does not belong to the requested project environment"))
			} else {
				api.WriteProblem(w, api.ErrCapacity("could not load project environment"))
			}
			return
		}
		environmentID = environment.ID
	}
	limits, limitsOK := api.LimitsFor(acct.Plan)
	if !limitsOK {
		api.WriteProblem(w, api.ErrCapacity("unknown plan"))
		return
	}
	if state.IsWildcardCustomDomain(domain) {
		if !limits.WildcardDomainsAllowed {
			api.WriteProblem(w, api.ErrWildcardDomainsNotAllowed(acct.Plan))
			return
		}
		overlaps, hostname, err := s.wildcardTenantSurfaceOverlap(r.Context(), acct.ID, domain)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not check tenant-surface overlap"))
			return
		}
		if overlaps {
			api.WriteProblem(w, api.ErrWildcardDomainTenantSurfaceOverlap(domain, hostname))
			return
		}
	}
	token := randomToken(16)
	perApp, perAccount, _ := api.CustomDomainLimitsFor(acct.Plan)
	type quotaCreator interface {
		CreateCustomDomainIfUnderQuota(context.Context, string, string, string, int, int) (state.CustomDomain, error)
	}
	creator, ok := s.store.(quotaCreator)
	if !ok && environmentID == "" {
		api.WriteProblem(w, api.ErrCapacity("domain quota enforcement unavailable"))
		return
	}
	type environmentQuotaCreator interface {
		CreateCustomDomainInEnvironmentIfUnderQuota(context.Context, string, string, string, string, int, int) (state.CustomDomain, error)
	}
	environmentCreator, hasEnvironmentCreator := s.store.(environmentQuotaCreator)
	if environmentID != "" && !hasEnvironmentCreator {
		api.WriteProblem(w, api.ErrCapacity("environment-scoped domain storage unavailable"))
		return
	}
	claimCtx := state.WithPublicCustomDomainClaim(r.Context())
	createDomain := func(ctx context.Context) (state.CustomDomain, error) {
		if environmentID != "" {
			return environmentCreator.CreateCustomDomainInEnvironmentIfUnderQuota(ctx, domain, app.ID, environmentID, token, perApp, perAccount)
		}
		return creator.CreateCustomDomainIfUnderQuota(ctx, domain, app.ID, token, perApp, perAccount)
	}
	activity := state.OrgActivity{
		Kind: "domain.added", ResourceType: "domain", ResourceID: domain,
		ResourceLabel: domain, SourceType: "domain.added", SourceID: activitySourceID(r, domain),
		Data: activityData(map[string]any{"app_id": app.ID, "environment": req.Environment}),
	}
	var d state.CustomDomain
	var err error
	var activityOutboxID int64
	var activityMutationAtomic bool
	if mutationStore, ok := s.store.(state.OrgActivityDomainMutationStore); ok {
		prepared, prepareErr := s.prepareAppActivity(r.Context(), r, acct, app, activity)
		if prepareErr == nil {
			activityMutationAtomic = true
			if environmentID != "" {
				d, activityOutboxID, err = mutationStore.CreateCustomDomainInEnvironmentIfUnderQuotaWithActivity(claimCtx, domain, app.ID, environmentID, token, perApp, perAccount, prepared)
			} else {
				d, activityOutboxID, err = mutationStore.CreateCustomDomainIfUnderQuotaWithActivity(claimCtx, domain, app.ID, token, perApp, perAccount, prepared)
			}
		} else {
			d, err = createDomain(claimCtx)
		}
	} else {
		d, err = createDomain(claimCtx)
	}
	var wildcardConflict *state.CustomDomainWildcardConflictError
	var tenantOverlap *state.CustomDomainTenantOverlapError
	if errors.Is(err, state.ErrConflict) && !errors.As(err, &wildcardConflict) && !errors.As(err, &tenantOverlap) {
		// Another account's unverified claim yields to DNS proof
		// (ADR-20261020090500). The takeover records its activity below,
		// outside the create's activity transaction.
		if d, err = s.takeOverDomainClaim(claimCtx, acct, app, domain, environmentID, perApp, perAccount, err); err == nil {
			activityOutboxID, activityMutationAtomic = 0, false
		}
	}
	if err != nil {
		if errors.As(err, &tenantOverlap) {
			api.WriteProblem(w, api.ErrWildcardDomainTenantSurfaceOverlap(tenantOverlap.Wildcard, tenantOverlap.Hostname))
			return
		}
		if errors.Is(err, state.ErrCustomDomainQuotaExceeded) {
			api.WriteProblem(w, api.NewProblem(http.StatusTooManyRequests, api.CodeQuotaExhausted, "Custom domain quota reached", err.Error()))
			return
		}
		if errors.Is(err, state.ErrNotFound) {
			s.notFound(w, "no such app or project environment")
			return
		}
		if errors.Is(err, state.ErrConflict) {
			problem := api.NewProblem(http.StatusConflict, api.CodeValidation, "Domain taken", err.Error())
			var pending *claimPendingError
			if errors.As(err, &pending) {
				problem.Hint = pending.hint()
			} else if hint := ownDomainHolderHint(r.Context(), s.store, acct.ID, domain); hint != "" {
				problem.Detail, problem.Hint = hint, hint
			}
			api.WriteProblem(w, problem)
			return
		}
		api.WriteProblem(w, domainPublicationWriteProblem(err))
		return
	}
	if activityOutboxID > 0 {
		s.deliverOrgActivityOutbox(r.Context(), activityOutboxID)
	} else if !activityMutationAtomic {
		s.recordAppActivity(r.Context(), r, acct, app, activity)
	}
	_ = s.notif.Notify(r.Context(), db.NotifyDomainChanged, `{"kind":"created","domain":"`+d.Domain+`"}`)
	// d.Domain came in via the HTTP body (bearer-token authenticated).
	// Sanitize at the log sink — CodeQL go/log-injection (CWE-117).
	// The notify payload above is JSON-encoded so the pg_notify channel
	// can't be tricked into parsing an attacker-supplied structure, but
	// the structured log line is the unencoded sink.
	s.log.Info("domain created", "domain", logsanitize.Field(d.Domain), "app", app.ID, "account", acct.ID, "environment", logsanitize.Field(req.Environment))
	// IAM-4 (issue #291): record the domain attachment. data.domain
	// is the lowercased canonical form already stored on the row, so
	// the audit row and the row stay in sync — a dashboard that
	// joins events.domain with domains.domain gets no surprises.
	s.audit.Emit(r.Context(), "domain.added", &acct.ID, map[string]any{
		"app_id":      d.AppID,
		"domain":      d.Domain,
		"environment": req.Environment,
	})
	s.domainChecks.Wake()
	writeJSON(w, http.StatusAccepted, s.domainResponseWithDefault(r.Context(), d))
}

func (s *server) retryDomainVerification(w http.ResponseWriter, r *http.Request, acct state.Account) {
	domain := strings.ToLower(strings.TrimSpace(r.PathValue("domain")))
	d, ok := s.loadDomain(w, r, acct, domain)
	if !ok {
		return
	}
	if !d.Verified() && d.ClaimLive(time.Now()) {
		if checks, available := s.store.(state.CustomDomainManualCheckStore); available {
			allowed, err := checks.BeginCustomDomainManualCheck(r.Context(), d, time.Now(), api.DomainVerificationManualCooldown)
			if err != nil {
				s.manualDomainCheckProblem(w, err)
				return
			}
			if !allowed {
				w.Header().Set("Retry-After", strconv.Itoa(int(api.DomainVerificationManualCooldown/time.Second)))
				w.WriteHeader(http.StatusAccepted)
				return
			}
		}
	}
	type retrier interface {
		RetryCustomDomainVerification(context.Context, string) error
	}
	if x, ok := s.store.(retrier); !ok {
		api.WriteProblem(w, api.ErrCapacity("domain retry unavailable"))
		return
	} else if err := x.RetryCustomDomainVerification(r.Context(), domain); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeValidation, "Domain cannot be retried", err.Error()))
		return
	}
	s.domainChecks.Wake()
	w.WriteHeader(http.StatusAccepted)
}

// wildcardTenantSurfaceOverlap checks the non-deleted tenant-surface hostname
// set before a wildcard row is inserted. Hostnames are intentionally checked
// even while their TXT challenge is pending: the reservation must not become
// ambiguous when the hostname verifies later.
func (s *server) wildcardTenantSurfaceOverlap(ctx context.Context, accountID, domain string) (bool, string, error) {
	if hs, ok := s.store.(state.TenantSurfaceHostnameStore); ok {
		hostnames, err := hs.ListTenantSurfaceHostnames(ctx)
		if err != nil {
			return false, "", err
		}
		for _, hostname := range hostnames {
			if state.WildcardMatchesHost(domain, hostname) {
				return true, hostname, nil
			}
		}
		return false, "", nil
	}
	// Narrow adapters predating F4 may not expose the global read seam. Their
	// account-scoped listing still preserves the invariant for the local owner.
	surfaces, err := s.store.ListTenantSurfacesForAccount(ctx, accountID)
	if err != nil {
		return false, "", err
	}
	for _, surface := range surfaces {
		if surface.Status == state.SurfaceStatusDeleted {
			continue
		}
		hostnames, err := s.store.ListTenantHostnamesForSurface(ctx, surface.ID)
		if err != nil {
			return false, "", err
		}
		for _, hostname := range hostnames {
			if state.WildcardMatchesHost(domain, hostname.Hostname) {
				return true, hostname.Hostname, nil
			}
		}
	}
	return false, "", nil
}

func (s *server) listDomains(w http.ResponseWriter, r *http.Request, acct state.Account) {
	inventory, ok := s.store.(state.CustomDomainInventoryStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("domain inventory unavailable"))
		return
	}
	domains, err := inventory.ListDomainsForActor(r.Context(), actorAccount(r, acct).ID)
	if err == nil {
		domains, err = appaccess.VisibleResources(r, s.store, actorAccount(r, acct), domains, func(d state.CustomDomain) string { return d.AppID })
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list domains"))
		return
	}
	domains, problem := s.selectDomainsByLabels(r, acct, domains)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	out := make([]api.CustomDomainResponse, 0, len(domains))
	for _, d := range domains {
		out = append(out, s.domainResponseWithDefault(r.Context(), d))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) deleteDomain(w http.ResponseWriter, r *http.Request, acct state.Account) {
	domain := strings.ToLower(r.PathValue("domain"))
	d, ok := s.loadDomain(w, r, acct, domain)
	if !ok {
		return
	}
	app, err := s.store.AppByID(r.Context(), d.AppID)
	if err != nil || app.AccountID != acct.ID {
		s.notFound(w, "no such domain")
		return
	}
	activity := state.OrgActivity{
		Kind: "domain.removed", ResourceType: "domain", ResourceID: d.Domain,
		ResourceLabel: d.Domain, SourceType: "domain.removed", SourceID: activitySourceID(r, d.Domain),
		Data: activityData(map[string]any{"app_id": d.AppID}),
	}
	activityOutboxID, err := s.deleteDomainIntent(r, acct, app, domain, activity)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			s.notFound(w, "no such domain")
		} else {
			api.WriteProblem(w, trafficproblem.DomainRemoval(err))
		}
		return
	}
	if activityOutboxID > 0 {
		s.deliverOrgActivityOutbox(r.Context(), activityOutboxID)
	} else {
		s.recordAppActivity(r.Context(), r, acct, app, activity)
	}
	_ = s.notif.Notify(r.Context(), db.NotifyDomainChanged, `{"kind":"deleted","domain":"`+domain+`"}`)
	s.log.Info("domain deleted", "domain", domain, "account", acct.ID)
	// IAM-4 (issue #291): record the domain detachment in the legacy
	// audit log as well as the organization activity timeline. data
	// carries the low-cased canonical form for dashboard joins.
	s.audit.Emit(r.Context(), "domain.removed", &acct.ID, map[string]any{
		"app_id": d.AppID,
		"domain": domain,
	})
	w.WriteHeader(http.StatusNoContent)
}

// setDefaultDomain selects a verified custom domain as the app's canonical
// host. The store repeats the app/domain predicate so the write remains safe
// if a caller reaches it outside this HTTP handler.
func (s *server) setDefaultDomain(w http.ResponseWriter, r *http.Request, acct state.Account) {
	domain := strings.ToLower(strings.TrimSpace(r.PathValue("domain")))
	d, ok := s.loadDomain(w, r, acct, domain)
	if !ok {
		return
	}
	if !d.Verified() {
		api.WriteProblem(w, api.ErrDomainNotVerified(d.Domain))
		return
	}
	if d.EnvironmentID != "" {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
			"Environment domain cannot be default", "environment-bound domains route only to their environment and cannot become the app default"))
		return
	}
	if state.IsWildcardCustomDomain(d.Domain) {
		api.WriteProblem(w, api.NewProblem(http.StatusUnprocessableEntity, api.CodeValidation,
			"Wildcard domain cannot be default", "select a concrete verified custom domain as the app's default host"))
		return
	}
	type defaultSetter interface {
		SetDefaultCustomDomain(context.Context, string, string) error
	}
	setter, ok := s.store.(defaultSetter)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("default domain storage unavailable"))
		return
	}
	if err := setter.SetDefaultCustomDomain(s.defaultDomainContext(r.Context()), d.AppID, d.Domain); err != nil {
		if errors.Is(err, state.ErrCustomDomainNotRoutable) {
			api.WriteProblem(w, api.NewProblem(http.StatusConflict, api.CodeConflict,
				"Domain unavailable as default", "This hostname currently routes to another app or a suspended tenant."))
			return
		}
		if errors.Is(err, state.ErrNotFound) {
			api.WriteProblem(w, api.ErrDomainNotVerified(d.Domain))
			return
		}
		api.WriteProblem(w, api.ErrCapacity("could not set default domain"))
		return
	}
	s.audit.Emit(r.Context(), "domain.default_set", &acct.ID, map[string]any{
		"app_id": d.AppID,
		"domain": d.Domain,
	})
	resp := s.domainResponseWithDefault(r.Context(), d)
	resp.Default = true
	writeJSON(w, http.StatusOK, resp)
}

// verifyDomain runs a bounded, coalesced ownership and routing/TLS check.
// Readiness failures are reported as structured conditions, while unavailable
// probes and changed bindings return an HTTP problem.
func (s *server) verifyDomain(w http.ResponseWriter, r *http.Request, acct state.Account) {
	domain := strings.ToLower(strings.TrimSpace(r.PathValue("domain")))
	d, ok := s.loadDomain(w, r, acct, domain)
	if !ok {
		return
	}
	if err := s.checkDomainNow(r.Context(), d); err != nil {
		s.manualDomainCheckProblem(w, err)
		return
	}
	current, ok := s.loadDomain(w, r, acct, domain)
	if !ok {
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Retry-After", strconv.Itoa(int(api.DomainVerificationManualCooldown/time.Second)))
	writeJSON(w, http.StatusOK, s.domainResponseWithDefault(r.Context(), current))
}

// getDomain (issue #961 / Mega-A PR-3) is the GET /v1/domains/{domain}
// handler. Returns the durable domain row + the live cert chain
// (NotAfter, SANs, CertStatus). The cert dial is wrapped in
// dialCertFunc so tests inject a fake server.
//
// MED-4 fix: a failed dial does NOT abort the response. The handler
// returns the durable row + CertStatus="dial_failed:<reason>" so the
// customer can tell whether the cert is pending, missing, or
// refused by an upstream CDN.
func (s *server) getDomain(w http.ResponseWriter, r *http.Request, acct state.Account) {
	domain := strings.ToLower(r.PathValue("domain"))
	d, ok := s.loadDomain(w, r, acct, domain)
	if !ok {
		return
	}
	resp, _ := s.domainResponseWithCert(r.Context(), d)
	writeJSON(w, http.StatusOK, resp)
}

// loadDomain centralises the loadAccount + app-ownership check for
// the new per-domain routes. Returns false when the response was
// written (so the caller bails).
func (s *server) loadDomain(w http.ResponseWriter, r *http.Request, acct state.Account, domain string) (state.CustomDomain, bool) {
	d, err := s.store.DomainByName(r.Context(), domain)
	if err != nil {
		s.notFound(w, "no such domain")
		return d, false
	}
	if authorized, bound := state.CustomDomainProbe(r.Context()); bound && !state.SameCustomDomainClaim(authorized, d) {
		s.notFound(w, "no such domain")
		return state.CustomDomain{}, false
	}
	app, err := s.store.AppByID(r.Context(), d.AppID)
	if err != nil || app.AccountID != acct.ID {
		s.notFound(w, "no such domain")
		return d, false
	}
	*r = *r.WithContext(state.WithCustomDomainProbe(r.Context(), d))
	return d, true
}

// domainResponseWithCert serves the live certificate details used by show.
// It mirrors the existing domainResponse (line ~3309) but extends
// the wire with the live cert details. d is the loaded domain row
// (already ownership-checked).
//
// MED-4 fix: the cert dial error is returned alongside the response.
// On success the caller can write a 200 with CertStatus="issued".
// Show keeps a soft-fail response with CertStatus="dial_failed:<reason>".
// Manual verification uses the doctor and returns structured readiness.
func (s *server) domainResponseWithCert(ctx context.Context, d state.CustomDomain) (resp api.CustomDomainResponse, certErr error) {
	ctx = state.WithCustomDomainProbe(ctx, d)
	resp = s.domainResponseWithDefault(ctx, d)
	defer func() { s.decorateDomainResponse(ctx, d, &resp) }()
	if !d.Verified() {
		if d.CertStatus != state.CustomDomainCertDNSDrifted {
			resp.CertStatus = certStatusPending
		}
		return resp, nil
	}
	dialDomain, _ := state.WildcardProbeHost(d.Domain)
	points, routingProbe := checkDomainRouting(ctx, d.Domain)
	routingCheck := api.DomainDoctorCheck{Name: "points_to_gregale", Status: string(points.Status), Detail: points.Detail, Observed: points.Observed, Remediation: points.Remediation, CheckedAt: points.ObservedAt.UTC().Format(time.RFC3339Nano)}
	found := false
	for i := range resp.Checks {
		if resp.Checks[i].Name == routingCheck.Name {
			resp.Checks[i] = routingCheck
			found = true
		}
	}
	if !found {
		resp.Checks = append(resp.Checks, routingCheck)
	}
	if points.Status == probeFail {
		err := fmt.Errorf("%w: %w", errCertFailure, errCertRoutingMismatch)
		resp.CertStatus = classifyCertError(err)
		resp.CertLastError = errCertRoutingMismatch.Error()
		return resp, err
	}
	if routingProbe != dialDomain {
		resp.CertStatus = certStatusPending
		resp.CertLastError = ""
		return resp, nil
	}
	cert, err := dialCert(ctx, dialDomain)
	if err != nil {
		if !errors.Is(err, errCDNCert) && withinOnDemandIssuanceGrace(d, time.Now()) {
			// ADR-520: this handshake may be the one that makes the edge
			// obtain the certificate; report it as pending, not failed.
			resp.CertStatus = certStatusPending
			resp.CertLastError = ""
			return resp, nil
		}
		resp.CertStatus = classifyCertError(err)
		if resp.CertLastError == "" {
			resp.CertLastError = err.Error()
		}
		return resp, err
	}
	resp.CertNotAfter = cert.NotAfter.UTC().Format(time.RFC3339)
	resp.CertExpiresAt = resp.CertNotAfter
	resp.CertSANs = cert.DNSNames
	resp.CertStatus = certStatusIssued
	resp.CertLastError = ""
	_ = s.store.UpdateCustomDomainCertStatus(ctx, d.Domain, state.CustomDomainCertIssued, cert.NotAfter, "", d.DNSLastCheckedAt)
	return resp, nil
}

func (s *server) domainResponseWithDefault(ctx context.Context, d state.CustomDomain) api.CustomDomainResponse {
	resp := domainResponse(d)
	if d.EnvironmentID != "" {
		type environmentLookup interface {
			ProjectEnvironmentByID(context.Context, string) (state.ProjectEnvironment, error)
		}
		if lookup, ok := s.store.(environmentLookup); ok {
			if environment, err := lookup.ProjectEnvironmentByID(ctx, d.EnvironmentID); err == nil && environment.AccountID != "" {
				resp.Environment = environment.Slug
			}
		}
	}
	type defaultLookup interface {
		IsDefaultCustomDomain(context.Context, string, string) (bool, error)
	}
	if lookup, ok := s.store.(defaultLookup); ok {
		if isDefault, err := lookup.IsDefaultCustomDomain(s.defaultDomainContext(ctx), d.AppID, d.Domain); err == nil {
			resp.Default = isDefault
		}
	}
	s.decorateDomainResponse(ctx, d, &resp)
	return resp
}

// classifyCertError maps a dialCert error to the CertStatus string
// the CLI / dashboard renders. The shape is "dial_failed:<reason>"
// where reason is a stable token the customer can grep.
func classifyCertError(err error) string {
	switch {
	case errors.Is(err, errCDNCert):
		return "dial_failed:cdn_cert"
	case errors.Is(err, errCertFailure):
		if errors.Is(err, errCertAddressBlocked) {
			return "dial_failed:address_blocked"
		}
		if errors.Is(err, errCertRoutingMismatch) {
			return "dial_failed:routing_mismatch"
		}
		return "dial_failed:" + dialFailureReason(err)
	case errors.Is(err, context.DeadlineExceeded):
		return "dial_failed:dial_timeout"
	case errors.Is(err, context.Canceled):
		return "dial_failed:cancelled"
	default:
		// net.OpError (DNS, connection refused) etc. Fall back to
		// the wrapped error's message but cap the length so a
		// hostile DNS server can't blow up the wire.
		msg := safetext.Ellipsis(err.Error(), dialFailureDetailMaxBytes)
		return "dial_failed:" + msg
	}
}

// dialFailureReason extracts the inner-most non-errCertFailure
// error so the CertStatus surfaces the actual failure mode (e.g.
// "dial_refused", "handshake_failed"). Falls back to a generic
// "unknown" if the chain is empty.
func dialFailureReason(err error) string {
	for {
		next := errors.Unwrap(err)
		if next == nil {
			break
		}
		err = next
	}
	if err == nil || err.Error() == "" {
		return "unknown"
	}
	return safetext.Ellipsis(err.Error(), dialFailureDetailMaxBytes)
}

// --- domain doctor (ADR-120) --------------------------------------------

// getDomainDoctor is the GET /v1/domains/{domain}/doctor handler.
// Reuses loadDomain for the IDOR-safe load. The handler reads
// the latest observation row from domain_doctor_observations;
// if the row is older than FAAS_DOMAIN_DOCTOR_TTL_SECONDS or
// missing, it triggers a synchronous re-probe with a 5s budget.
// The re-probe path is the only place a live probe runs on a
// request — the dns_poller does the work for the 99% case.
//
// 503 CodeDoctorDisabled is returned when the operator hasn't
// set FAAS_DOMAIN_DOCTOR_ENABLED; the route stays registered
// so the CLI gets a deterministic error code (per the
// pre-#911 pattern in api/flags.go).
func (s *server) getDomainDoctor(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.runtimeBool(runtimeConfigDomainDoctor, api.DomainDoctorEnabled()) {
		api.WriteProblem(w, api.ErrDoctorDisabled())
		return
	}
	domain := strings.ToLower(r.PathValue("domain"))
	d, ok := s.loadDomain(w, r, acct, domain)
	if !ok {
		return
	}
	report, err := s.buildDoctorReport(r.Context(), d)
	if err != nil {
		if errors.Is(err, state.ErrStaleCustomDomainProbe) && !errors.Is(err, state.ErrStaleCustomDomainObservation) {
			s.notFound(w, "no such domain")
			return
		}
		logCustomerFailure(s.log, "build domain doctor report", err)
		api.WriteProblem(w, api.ErrDoctorUnavailable(d.Domain, "a probe could not run"))
		return
	}
	writeJSON(w, http.StatusOK, report)
}

// doctorTTL returns the hot runtime-configured doctor cache age. The
// environment remains the bootstrap fallback for local/dev compatibility;
// the operator database override is applied without restarting apid.
func (s *server) doctorTTL() time.Duration {
	return time.Duration(s.runtimeInt(runtimeConfigDomainDoctorTTL, 300)) * time.Second
}

// buildDoctorReport reads the cached observation row and
// decides whether to trigger a synchronous re-probe. The
// report is always rendered from the observation row (not
// the live re-probe) so the response shape is stable — the
// re-probe's only job is to refresh the row.
func (s *server) buildDoctorReport(ctx context.Context, d state.CustomDomain) (api.DomainDoctorReport, error) {
	ctx = state.WithCustomDomainProbe(ctx, d)
	obs, err := s.store.GetDoctorObservation(ctx, d.Domain)
	if err == nil {
		if time.Since(obs.ObservedAt) < s.doctorTTL() {
			return doctorReportFromObs(d, obs, false), nil
		}
		// Stale: fall through to a synchronous re-probe so
		// the next reader gets fresh data. The re-probe
		// shares the dns_poller's helper path (runDoctorForDomain
		// is the load-bearing engine). A refreshed observation
		// is fresh; only a failed refresh or reload reports the
		// old row as stale (issue #2659).
		if refreshErr := s.refreshDoctorObservation(ctx, d.Domain); errors.Is(refreshErr, state.ErrStaleCustomDomainProbe) {
			return api.DomainDoctorReport{}, refreshErr
		} else if refreshErr == nil {
			if fresh, reloadErr := s.store.GetDoctorObservation(ctx, d.Domain); reloadErr == nil {
				return doctorReportFromObs(d, fresh, false), nil
			}
		}
		return doctorReportFromObs(d, obs, true), nil
	}
	// ErrNotFound: poller hasn't written yet. Trigger a
	// synchronous re-probe (bounded by the request ctx so
	// a slow upstream doesn't blow past the request budget).
	if refreshErr := s.refreshDoctorObservation(ctx, d.Domain); refreshErr != nil {
		return api.DomainDoctorReport{}, refreshErr
	}
	obs, err = s.store.GetDoctorObservation(ctx, d.Domain)
	if err != nil {
		return api.DomainDoctorReport{}, err
	}
	return doctorReportFromObs(d, obs, false), nil
}

// refreshDoctorObservation is the synchronous re-probe
// path. Calls runProbesParallel + dialCertForDoctor
// (the same helpers the poller uses) and upserts the
// result. Errors are returned to the caller; the caller
// decides whether to fall through (the report's Stale
// flag is the visible degradation).
func (s *server) refreshDoctorObservation(ctx context.Context, domain string) error {
	rctx, cancel := context.WithTimeout(ctx, probeTimeout+2*time.Second)
	defer cancel()
	log := s.log
	if log == nil {
		log = slog.Default()
	}
	return s.runDoctorForDomain(rctx, log, domain)
}

// doctorReportFromObs translates the persistence struct
// into the wire shape. The translation is mechanical
// (5 checks, each with a stable name + status + detail +
// observed + remediation + checked_at) so the helper
// stays small and is exercised by the e2e suite.
func doctorReportFromObs(d state.CustomDomain, obs state.DomainDoctorObservation, stale bool) api.DomainDoctorReport {
	report := api.DomainDoctorReport{
		Domain:     d.Domain,
		AppID:      d.AppID,
		Stale:      stale,
		ObservedAt: obs.ObservedAt.UTC().Format(time.RFC3339),
		Checks:     []api.DomainDoctorCheck{},
		Healthy:    true,
	}
	// 1. DNS record found. The failing case used to keep the success
	// detail ("A or AAAA records present") and ask for an A/AAAA record,
	// while `domains add` and points_to_gregale both ask for the Gregale
	// CNAME. The address lookups follow CNAMEs, so that record satisfies
	// this check too (production-us, 2026-10-04).
	dnsStatus, dnsDetail, dnsRem := probeOK, "the domain resolves", ""
	if !obs.DNSRecordFound {
		dnsStatus, dnsDetail = probeFail, "no DNS record resolves at "+d.Domain
		if expected := customDomainTarget(); expected != "" && !strings.EqualFold(expected, d.Domain) {
			dnsRem = routingRemediation(d.Domain, expected)
		} else {
			dnsRem = "Publish the record shown by `gregale domains add` at " + d.Domain
		}
		report.Healthy = false
	}
	report.Checks = append(report.Checks, api.DomainDoctorCheck{
		Name: "dns_record", Status: string(dnsStatus), Detail: dnsDetail,
		Remediation: dnsRem, CheckedAt: obs.DNSCheckedAt.UTC().Format(time.RFC3339),
	})
	// 2. Points to Gregale.
	ptsStatus, ptsDetail, ptsRem, ptsObs := probeOK, "CNAME → Gregale", "", obs.ObservedTarget
	if !obs.PointsToGregale {
		ptsStatus = probeFail
		report.Healthy = false
		expected := customDomainTarget()
		if ptsObs != "" {
			ptsDetail = "CNAME does not point at Gregale (observed: " + ptsObs + ")"
		} else {
			ptsDetail = "no Gregale CNAME target was observed"
		}
		// The observed target is evidence of the misconfiguration, never a
		// remediation target. Using it here previously produced self-CNAME
		// instructions when the customer's record pointed back to itself.
		if expected != "" && !strings.EqualFold(expected, d.Domain) {
			ptsRem = routingRemediation(d.Domain, expected)
		} else {
			ptsRem = "Ask Gregale support for the configured application CNAME target"
		}
	}
	report.Checks = append(report.Checks, api.DomainDoctorCheck{
		Name: "points_to_gregale", Status: string(ptsStatus), Detail: ptsDetail,
		Observed: ptsObs, Remediation: ptsRem,
		CheckedAt: obs.DNSCheckedAt.UTC().Format(time.RFC3339),
	})
	// 3. TLS certificate.
	tlsStatus, tlsDetail, tlsRem := probeOK, "certificate issued", ""
	switch obs.CertState {
	case certStatusIssued:
		if !obs.CertNotAfter.IsZero() {
			tlsDetail = "certificate issued, expires " + obs.CertNotAfter.UTC().Format(time.RFC3339)
			if !obs.CertNotAfter.After(time.Now()) {
				tlsStatus, report.Healthy = probeFail, false
				tlsDetail = "certificate expired at " + obs.CertNotAfter.UTC().Format(time.RFC3339)
				tlsRem = "Check the cert engine renewal logs and restore a valid certificate."
			}
		}
	case certStatusPending:
		tlsStatus = probePending
		report.Healthy = false
		tlsDetail = "cert engine has not yet issued"
		tlsRem = "Wait for cert engine to mint (retry in 30s). If persistent, run `gregale domains show " + d.Domain + "` for cert_not_after + SANs."
	case certStatusFailed:
		tlsStatus = probeFail
		report.Healthy = false
		tlsDetail = "cert engine reported failure: " + obs.LastError
		tlsRem = "Check the cert engine logs; the renewal loop will retry automatically."
	case string(state.CustomDomainCertDNSDrifted):
		tlsStatus = probeFail
		report.Healthy = false
		tlsDetail = "DNS target drifted away from Gregale"
		tlsRem = "Restore the Gregale CNAME and publish the verification TXT record again."
	case certStatusDialFailed:
		tlsStatus = probeFail
		report.Healthy = false
		tlsDetail = "port-443 cert dial failed: " + obs.LastError
	case certStatusCDN:
		tlsStatus = probeFail
		report.Healthy = false
		tlsDetail = "port-443 cert is a CDN cert whose SANs do not include " + d.Domain
		tlsRem = "Update the edge to use the Gregale-issued cert, or wait for Gregale cert propagation."
	default:
		// "none" or empty. Two distinct cases:
		// (a) d.Verified() is false — the customer never
		//     published the _faas-verify TXT, so the cert
		//     engine has not started. Tell them so.
		// (b) d.Verified() is true but cert_state is still
		//     "none" — the first poll cycle after verification
		//     almost always hits this case (cert engine has not
		//     yet minted). The customer has verified; we
		//     should not contradict that reality. Tell them
		//     the cert is pending issuance, not that the
		//     domain is unverified.
		tlsStatus = probePending
		report.Healthy = false
		if !d.Verified() {
			tlsDetail = "domain not yet verified; cert not yet issued"
		} else {
			tlsDetail = "cert pending issuance; wait for cert engine (next poll cycle)"
		}
	}
	if detail, rem, ok := onDemandTLSAdvice(d, obs); ok {
		tlsDetail, tlsRem = detail, rem
	}
	// No certificate is issued, on demand or otherwise, until the
	// _faas-verify TXT record has been seen. The doctor checked only the
	// CNAME and promised a certificate "once the domain resolves", so a
	// customer who skipped the TXT record waited forever (prod hunt
	// 2026-11-21).
	if !d.Verified() && d.ChallengeToken != "" && (obs.CertState == "" || obs.CertState == "none" || obs.CertState == certStatusPending) {
		tlsStatus, report.Healthy = probePending, false
		tlsDetail = "ownership not verified: the _faas-verify TXT record has not been seen, and no certificate is issued until it is"
		tlsRem = fmt.Sprintf("Publish TXT _faas-verify.%s with the value %s.", d.Domain, d.ChallengeToken)
	}
	report.Checks = append(report.Checks, api.DomainDoctorCheck{
		Name: "tls_certificate", Status: string(tlsStatus), Detail: tlsDetail,
		Remediation: tlsRem, CheckedAt: obs.CertCheckedAt.UTC().Format(time.RFC3339),
	})
	// 4. CAA permits. caaStatus starts as ok with the
	// "no CAA published" detail, then each branch overrides
	// only when a CAA record is present OR a transient
	// failure was observed. The non-CAA-published case
	// (obs.CAAPermits == nil and no transient error) keeps
	// the initial ok assignment.
	caaStatus := probeOK
	caaDetail := "no CAA published (allowed by default)"
	caaRem := ""
	caaObs := obs.CAAObserved
	if obs.CAAPermits != nil {
		if *obs.CAAPermits {
			caaDetail = "CAA permits certificate issuance"
		} else {
			caaStatus = probeFail
			report.Healthy = false
			caaDetail = "CAA denies certificate issuance for this CA"
			caaRem = customDomainCAARemediation(d.Domain)
		}
	} else if obs.CAAObserved != "" {
		// A resolver failure or an unconfirmed issuer restriction remains
		// pending rather than being interpreted as permission to issue.
		caaStatus = probePending
		report.Healthy = false
		caaDetail = "CAA permission could not be confirmed: " + obs.CAAObserved
	}
	report.Checks = append(report.Checks, api.DomainDoctorCheck{
		Name: "caa_permits", Status: string(caaStatus), Detail: caaDetail,
		Observed: caaObs, Remediation: caaRem,
		CheckedAt: obs.DNSCheckedAt.UTC().Format(time.RFC3339),
	})
	// 5. IPv6 conflict.
	ipStatus, ipDetail, ipRem, ipObs := probeOK, "no stray AAAA at apex", "", obs.ObservedAAAA
	if obs.IPv6Conflict {
		ipStatus = probeFail
		report.Healthy = false
		ipDetail = "AAAA record at apex conflicts with CNAME"
		ipRem = "Remove AAAA record at " + d.Domain
	}
	report.Checks = append(report.Checks, api.DomainDoctorCheck{
		Name: "ipv6_conflict", Status: string(ipStatus), Detail: ipDetail,
		Observed: ipObs, Remediation: ipRem,
		CheckedAt: obs.DNSCheckedAt.UTC().Format(time.RFC3339),
	})
	if obs.DNSCheckedAt.IsZero() {
		// At least one DNS probe was inconclusive. The legacy row stores only
		// booleans, so conservatively mark all three DNS checks pending.
		for i := range report.Checks {
			check := &report.Checks[i]
			if check.Name == "caa_permits" {
				check.CheckedAt = obs.ObservedAt.UTC().Format(time.RFC3339)
			}
			if check.Name == "dns_record" || check.Name == "points_to_gregale" || check.Name == "ipv6_conflict" {
				check.Status = string(probePending)
				check.Detail = "DNS routing could not be confirmed; retry the check"
				check.Remediation = ""
				check.CheckedAt = obs.ObservedAt.UTC().Format(time.RFC3339)
			}
		}
		report.Healthy = false
	}
	return report
}

// --- crons -----------------------------------------------------------------

const defaultCronTimezone = "UTC"

func normalizeCronTimezone(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return defaultCronTimezone, nil
	}
	return cronexpr.NormalizeCustomerTimezone(raw)
}

func validCronRetryPolicy(retryMax, backoffSeconds int) bool {
	return retryMax >= 0 && retryMax <= state.CronRetryMaxLimit &&
		backoffSeconds >= 1 && backoffSeconds <= state.CronRetryBackoffSecondsLimit
}

func (s *server) createCron(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.CreateCronRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	if problem := validateWorkPolicies(req.SchedulePolicy, req.FailureRules); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if problem := cronScheduleProblem(req.Schedule); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	timezone, err := normalizeCronTimezone(req.Timezone)
	if err != nil {
		api.WriteProblem(w, api.ErrCronInvalid("timezone must be a valid IANA location (for example, America/New_York)"))
		return
	}
	if req.Path != "" {
		if problem := api.ValidateCronPath(req.Path); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	var cronCommand []string
	var commandShell bool
	var commandTimeoutSeconds, commandMaxOutputBytes int
	if len(req.Command) > 0 {
		if req.Path != "" {
			api.WriteProblem(w, api.ErrValidation("choose either --path for an HTTP cron or --command for a deployment command"))
			return
		}
		if !s.requireAppTaskAPI(w) {
			return
		}
		resolved, problem := (api.CreateAppTaskRequest{
			Command: req.Command, CommandShell: req.CommandShell,
			TimeoutSeconds: req.TimeoutSeconds, MaxOutputBytes: req.MaxOutputBytes,
		}).Resolve()
		if problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		cronCommand = resolved.Command
		commandShell = resolved.CommandShell
		commandTimeoutSeconds = resolved.TimeoutSeconds
		commandMaxOutputBytes = resolved.MaxOutputBytes
		backoffSeconds := req.RetryBackoffSeconds
		if backoffSeconds == 0 {
			backoffSeconds = state.DefaultCronRetryBackoffSeconds
		}
		if !validCronRetryPolicy(req.RetryMax, backoffSeconds) {
			api.WriteProblem(w, api.ErrValidation("retry_max must be 0..5 and retry_backoff_seconds must be 1..3600"))
			return
		}
	} else if req.CommandShell || req.TimeoutSeconds != 0 || req.MaxOutputBytes != 0 {
		api.WriteProblem(w, api.ErrValidation("command options require a non-empty command"))
		return
	} else if req.RetryMax != 0 || req.RetryBackoffSeconds != 0 {
		api.WriteProblem(w, api.ErrValidation("retry options require a deployment command cron"))
		return
	}
	// Plan-tier gate (spec §4.4 / paid-only event-shaped primitives).
	// Fires BEFORE AppByID so a Free customer gets a clean 402 rather
	// than a 404 (no app can be theirs anyway, but the wire shape
	// matters: the 402 carries the upgrade-to-Hobby copy the dashboard
	// renders). The store-level check still reads CronLimitPerApp==0
	// as a fail-closed defence in depth.
	//
	// Use LimitsFor (not MustLimitsFor) so an unknown acct.Plan — a
	// future tier that hasn't been added to pkg/api/limits.go yet, or
	// a migration that wrote a stale plan value — surfaces as a clean
	// 402 rather than a process panic → 500. Fail-closed: an unknown
	// plan is treated as if crons weren't unlocked.
	//
	// The plan is the app's resource account's (bug hunt 2026-10-28 B9): a
	// company app's crons follow the organization's plan, whoever adds them.
	// An app the caller cannot see is judged on the caller's own plan; a
	// member the organization refuses is told so first.
	app, acct, appProblem := s.namedAppAs(r, acct, req.AppID, true)
	if appProblem != nil && appProblem.Status != http.StatusNotFound {
		api.WriteProblem(w, appProblem)
		return
	}
	limits, ok := api.LimitsFor(acct.Plan)
	if !ok || limits.CronLimitPerApp == 0 {
		api.WriteProblem(w, acct.NamePlanOwner(api.ErrPlanCronsNotAllowed(acct.Plan)))
		return
	}
	if appProblem != nil {
		api.WriteProblem(w, appProblem)
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	path := req.Path
	if path == "" {
		path = "/"
	}
	scope, scopeProblem := s.cronEnvironmentScope(r.Context(), app, req.Environment)
	if scopeProblem != nil {
		api.WriteProblem(w, scopeProblem)
		return
	}
	skipIfRunning := false
	if req.SkipIfRunning != nil {
		skipIfRunning = *req.SkipIfRunning
	}
	commitBudget, answered := s.chargeAgentBudget(w, r, acct.Plan, 0,
		cronStandingMillicents(app, acct.Plan, req.Schedule, timezone, enabled, cronCommand, commandTimeoutSeconds, time.Now().UTC()))
	if answered {
		return
	}
	c, err := s.store.CreateCronIfUnderQuotaWithOptions(r.Context(), app.ID, req.Schedule, path, enabled, limits, state.CronOptions{
		SchedulePolicy: req.SchedulePolicy, FailureRules: req.FailureRules,
		Timezone: timezone, SkipIfRunning: skipIfRunning, Command: cronCommand,
		CommandShell: commandShell, CommandTimeoutSeconds: commandTimeoutSeconds,
		CommandMaxOutputBytes: commandMaxOutputBytes, RetryMax: req.RetryMax,
		RetryBackoffSeconds: req.RetryBackoffSeconds, DeploymentScope: scope,
	})
	if err != nil {
		var qe *state.CronQuotaError
		switch {
		case errors.As(err, &qe):
			api.WriteProblem(w, acct.NamePlanOwner(api.ErrPlanCronQuota(acct.Plan, string(qe.Scope), qe.Limit, qe.Observed)))
		case errors.Is(err, state.ErrNotFound):
			s.notFound(w, "no such app")
		case errors.Is(err, state.ErrConflict):
			api.WriteProblem(w, api.ErrCronConflict())
		default:
			api.WriteProblem(w, api.ErrCapacity("could not create cron"))
		}
		return
	}
	commitBudget()
	_ = s.notif.Notify(r.Context(), db.NotifyCronChanged, `{"kind":"created","app_id":"`+app.ID+`"}`)
	s.log.Info("cron created", "cron", c.ID, "app", app.ID, "account", acct.ID)
	// IAM-4 (issue #291): record the cron schedule so a stolen CI
	// token that adds a backend beacon is observable. Sits AFTER
	// the PR #340 plan-tier gate (lines above); a Free customer
	// gets a 402 and never reaches this line, so no audit row is
	// emitted for the rejected attempt.
	auditData := map[string]any{
		"cron_id":         c.ID,
		"app_id":          c.AppID,
		"schedule":        c.Schedule,
		"kind":            cronResponse(c).Kind,
		"enabled":         c.Enabled,
		"timezone":        c.Timezone,
		"skip_if_running": c.SkipIfRunning,
	}
	if len(c.Command) == 0 {
		auditData["path"] = c.Path
	} else {
		auditData["retry_max"] = c.RetryMax
		auditData["retry_backoff_seconds"] = c.RetryBackoffSeconds
	}
	s.audit.Emit(r.Context(), "cron.created", &acct.ID, auditData)
	writeJSON(w, http.StatusCreated, cronResponse(c))
}

func (s *server) listCrons(w http.ResponseWriter, r *http.Request, acct state.Account) {
	// ?slug= (an app slug or id, sent by `gregale crons list --app`) scopes
	// the list to one app; without it, every cron on the account's apps.
	// The filter used to be ignored, so `--app X` listed other apps' crons.
	ref := r.URL.Query().Get("slug")
	// deploy:write reads one app's crons, which a function-set deploy
	// reconciles and may already update; the account's whole list keeps
	// apps:read (ADR-20261031162858 amendment 1).
	if ref == "" && !middleware.HasScope(r, api.ScopesReadSurface...) {
		api.WriteProblem(w, api.NewProblem(http.StatusForbidden, api.CodeForbidden,
			"Insufficient scope", "listing every app's crons requires one of: admin,apps:read; deploy:write lists one app's with ?slug="))
		return
	}
	var apps []state.App
	if ref != "" {
		// A company app's members other than its creator read its crons too,
		// as they create and fire them; the creator-only lookup answered 404
		// and failed their gregale.yaml deploys (crons audit 2026-11-03).
		app, _, prob := s.namedAppAs(r, acct, ref, true)
		if prob != nil {
			api.WriteProblem(w, prob)
			return
		}
		apps = []state.App{app}
	} else {
		all, err := s.store.ListApps(r.Context(), acct.ID)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not list crons"))
			return
		}
		apps = all
	}
	apps, err := appaccess.VisibleApps(r, s.store, actorAccount(r, acct), apps)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not authorize cron inventory"))
		return
	}
	var crons []state.Cron
	for _, app := range apps {
		cs, err := s.store.ListCronsForApp(r.Context(), app.ID)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not list crons"))
			return
		}
		crons = append(crons, cs...)
	}
	out, problem := s.cronListResponse(r, acct, crons)
	if problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// cronListResponse applies ?selector= and labels to a cron list
// (ADR-20261031100025).
func (s *server) cronListResponse(r *http.Request, acct state.Account, crons []state.Cron) ([]api.CronResponse, *api.Problem) {
	ids := make([]string, len(crons))
	for i, c := range crons {
		ids[i] = c.ID
	}
	filter, problem := s.listLabels(r, acct, state.LabelKindCron, ids)
	if problem != nil {
		return nil, problem
	}
	out := make([]api.CronResponse, 0, len(crons))
	for _, c := range crons {
		if filter.keep(c.ID) {
			resp := cronResponse(c)
			resp.Labels = filter.labelsOf(c.ID)
			out = append(out, resp)
		}
	}
	return out, nil
}

func (s *server) updateCron(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	var req api.UpdateCronRequest
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	if problem := validateWorkPolicies(req.SchedulePolicy, req.FailureRules); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	if req.ClearSchedulePolicy && req.SchedulePolicy != nil || req.ClearFailureRules && req.FailureRules != nil {
		api.WriteProblem(w, api.ErrValidation("clear_schedule_policy and clear_failure_rules cannot be sent with the field they clear"))
		return
	}
	if req.Schedule != nil {
		if problem := cronScheduleProblem(*req.Schedule); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	var timezone string
	if req.Timezone != nil {
		var err error
		timezone, err = normalizeCronTimezone(*req.Timezone)
		if err != nil {
			api.WriteProblem(w, api.ErrCronInvalid("timezone must be a valid IANA location (for example, America/New_York)"))
			return
		}
	}
	c, err := s.store.CronByID(r.Context(), id)
	if err != nil {
		s.notFound(w, "no such cron")
		return
	}
	app, err := s.store.AppByID(r.Context(), c.AppID)
	if err != nil || app.AccountID != acct.ID {
		s.notFound(w, "no such cron")
		return
	}
	if req.Path != nil && len(c.Command) > 0 {
		api.WriteProblem(w, api.ErrValidation("command crons do not have an HTTP path; delete and recreate the cron to change its kind"))
		return
	}
	if req.Path != nil {
		if problem := api.ValidateCronPath(*req.Path); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	var retryOptions []state.CronOptions
	if req.RetryMax != nil || req.RetryBackoffSeconds != nil {
		if len(c.Command) == 0 {
			api.WriteProblem(w, api.ErrValidation("retry options require a deployment command cron"))
			return
		}
		retryMax, backoffSeconds := c.RetryMax, c.RetryBackoffSeconds
		if req.RetryMax != nil {
			retryMax = *req.RetryMax
		}
		if req.RetryBackoffSeconds != nil {
			backoffSeconds = *req.RetryBackoffSeconds
		}
		if !validCronRetryPolicy(retryMax, backoffSeconds) {
			api.WriteProblem(w, api.ErrValidation("retry_max must be 0..5 and retry_backoff_seconds must be 1..3600"))
			return
		}
	}
	if req.RetryMax != nil || req.RetryBackoffSeconds != nil || req.SchedulePolicy != nil || req.FailureRules != nil || req.ClearSchedulePolicy || req.ClearFailureRules {
		opts := state.CronOptions{RetryMax: c.RetryMax, RetryBackoffSeconds: c.RetryBackoffSeconds,
			SchedulePolicy: req.SchedulePolicy, FailureRules: req.FailureRules,
			ClearSchedulePolicy: req.ClearSchedulePolicy, ClearFailureRules: req.ClearFailureRules}
		if req.RetryMax != nil {
			opts.RetryMax = *req.RetryMax
		}
		if req.RetryBackoffSeconds != nil {
			opts.RetryBackoffSeconds = *req.RetryBackoffSeconds
		}
		retryOptions = append(retryOptions, opts)
	}
	if req.Schedule != nil {
		if problem := s.cronFrequencyProblem(r.Context(), app, acct.Plan, *req.Schedule); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
	}
	var timezonePatch *string
	if req.Timezone != nil {
		timezonePatch = &timezone
	}
	commitBudget, answered := s.chargeCronUpdate(w, r, acct.Plan, app, c, req, timezonePatch)
	if answered {
		return
	}
	updated, err := s.store.UpdateCronWithOptions(r.Context(), id, req.Schedule, req.Path, req.Enabled, timezonePatch, req.SkipIfRunning, nil, retryOptions...)
	if errors.Is(err, state.ErrConflict) {
		api.WriteProblem(w, api.ErrCronConflict())
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not update cron"))
		return
	}
	commitBudget()
	_ = s.notif.Notify(r.Context(), db.NotifyCronChanged, `{"kind":"updated","cron":"`+id+`"}`)
	// IAM-4 (issue #291): record what changed and to what. We
	// capture only the fields the caller actually sent (req.X != nil)
	// so a schedule-only patch does NOT carry a `path` key on either
	// side — the row answers "what did the customer alter on this
	// cron, with what value" without re-derivation from logs.
	oldCron := map[string]any{}
	newCron := map[string]any{}
	if req.Schedule != nil {
		oldCron["schedule"] = c.Schedule
		newCron["schedule"] = updated.Schedule
	}
	if req.Path != nil {
		oldCron["path"] = c.Path
		newCron["path"] = updated.Path
	}
	if req.Enabled != nil {
		oldCron["enabled"] = c.Enabled
		newCron["enabled"] = updated.Enabled
	}
	if req.Timezone != nil {
		oldCron["timezone"] = c.Timezone
		newCron["timezone"] = updated.Timezone
	}
	if req.SkipIfRunning != nil {
		oldCron["skip_if_running"] = c.SkipIfRunning
		newCron["skip_if_running"] = updated.SkipIfRunning
	}
	if req.RetryMax != nil {
		oldCron["retry_max"] = c.RetryMax
		newCron["retry_max"] = updated.RetryMax
	}
	if req.ClearSchedulePolicy {
		oldCron["schedule_policy"] = c.SchedulePolicy != nil
		newCron["schedule_policy"] = updated.SchedulePolicy != nil
	}
	if req.ClearFailureRules {
		oldCron["failure_rules"] = c.FailureRules != nil
		newCron["failure_rules"] = updated.FailureRules != nil
	}
	if req.RetryBackoffSeconds != nil {
		oldCron["retry_backoff_seconds"] = c.RetryBackoffSeconds
		newCron["retry_backoff_seconds"] = updated.RetryBackoffSeconds
	}
	s.audit.Emit(r.Context(), "cron.updated", &acct.ID, map[string]any{
		"cron_id": updated.ID,
		"app_id":  updated.AppID,
		"old":     oldCron,
		"new":     newCron,
	})
	writeJSON(w, http.StatusOK, cronResponse(updated))
}

func (s *server) deleteCron(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	c, err := s.store.CronByID(r.Context(), id)
	if err != nil {
		s.notFound(w, "no such cron")
		return
	}
	app, err := s.store.AppByID(r.Context(), c.AppID)
	if err != nil || app.AccountID != acct.ID {
		s.notFound(w, "no such cron")
		return
	}
	if err := s.store.DeleteCron(r.Context(), id, c.AppID); err != nil {
		api.WriteProblem(w, customerCapacityProblem(s.log, "delete cron", "Briefly at capacity", "could not delete cron", "Retry the delete; each attempt keeps the history it has already detached.", err))
		return
	}
	_ = s.notif.Notify(r.Context(), db.NotifyCronChanged, `{"kind":"deleted","cron":"`+id+`"}`)
	// IAM-4 (issue #291): record the cron removal so a teammate
	// removing a customer's alarm is observable in the audit feed.
	// Symmetric to cron.created; ADR-035's `key.*` / `secret.*`
	// already pair .created with .deleted, so this closes the
	// surface for the cron family.
	s.audit.Emit(r.Context(), "cron.deleted", &acct.ID, map[string]any{
		"cron_id": c.ID,
		"app_id":  c.AppID,
	})
	w.WriteHeader(http.StatusNoContent)
}

// getCron reads a single cron by id (issue #791 PR-E / ADR-090 closure).
//
// GET /v1/crons/{id}. Same IDOR-safe two-step as updateCron/deleteCron:
// resolve the cron, then resolve its app and compare account ids. Both
// failure branches emit the identical "no such cron" 404 so a probe
// cannot distinguish missing from cross-account.
//
// Distinct from listCrons: listCrons returns every cron owned by the
// account (or filtered by ?app_slug), while getCron answers the
// `gregale crons info <id>` question — what is this specific rule —
// with one row. The wire shape matches api.CronResponse (same
// projection as listCrons' per-row), so SDK clients can decode it
// with the existing CronResponse struct.
func (s *server) getCron(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	c, err := s.store.CronByID(r.Context(), id)
	if err != nil {
		s.notFound(w, "no such cron")
		return
	}
	app, err := s.store.AppByID(r.Context(), c.AppID)
	if err != nil || app.AccountID != acct.ID {
		s.notFound(w, "no such cron")
		return
	}
	resp := cronResponse(c)
	resp.Labels = s.resourceLabels(r, acct, state.LabelKindCron, c.ID)
	writeJSON(w, http.StatusOK, resp)
}

// listCronRuns is the per-cron execution history (issue #791):
// GET /v1/crons/{id}/runs.
//
// Answers "did my last N fires work, and how long did they take" —
// the question /v1/invocations cannot express, because it has no
// cron_id filter and no server-side duration.
//
// Ownership uses the same two-step as updateCron/deleteCron: resolve
// the cron, then resolve its app and compare account ids. Both
// failure branches emit the identical "no such cron" 404 so a probe
// cannot distinguish "wrong id" from "someone else's cron".
func (s *server) listCronRuns(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	c, err := s.store.CronByID(r.Context(), id)
	if err != nil {
		s.notFound(w, "no such cron")
		return
	}
	app, err := s.store.AppByID(r.Context(), c.AppID)
	if err != nil || app.AccountID != acct.ID {
		s.notFound(w, "no such cron")
		return
	}
	limit, perr := parseCronRunsLimit(r)
	if perr != nil {
		api.WriteProblem(w, perr)
		return
	}
	if len(c.Command) > 0 {
		commandRows, err := s.store.ListCronAppTaskRuns(r.Context(), id, limit, r.URL.Query().Get("before"))
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("list cron command runs"))
			return
		}
		commandRuns := make([]api.CronRun, 0, len(commandRows))
		for _, task := range commandRows {
			commandRuns = append(commandRuns, cronRunFromAppTask(task))
		}
		writeJSON(w, http.StatusOK, api.ListCronRunsResponse{Runs: commandRuns})
		return
	}
	rows, err := s.store.ListCronRunsForCron(r.Context(), id, limit, r.URL.Query().Get("before"))
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("list cron runs"))
		return
	}
	runs := make([]api.CronRun, 0, len(rows))
	for _, inv := range rows {
		runs = append(runs, cronRunFromInvocation(inv))
	}
	writeJSON(w, http.StatusOK, api.ListCronRunsResponse{Runs: runs})
}

// getCronCommandRun returns the full durable task receipt for one command
// cron run. List pages intentionally keep output tails out of the response;
// operators can fetch them only for the specific run they are inspecting.
func (s *server) getCronCommandRun(w http.ResponseWriter, r *http.Request, acct state.Account) {
	if !s.requireAppTaskAPI(w) {
		return
	}
	cronID := r.PathValue("id")
	if _, err := uuid.Parse(cronID); err != nil {
		s.notFound(w, "no such cron run")
		return
	}
	runID := r.PathValue("run_id")
	if _, err := uuid.Parse(runID); err != nil {
		s.notFound(w, "no such cron run")
		return
	}
	cron, err := s.store.CronByID(r.Context(), cronID)
	if err != nil {
		s.notFound(w, "no such cron run")
		return
	}
	app, err := s.store.AppByID(r.Context(), cron.AppID)
	if err != nil || app.AccountID != acct.ID || len(cron.Command) == 0 {
		s.notFound(w, "no such cron run")
		return
	}
	tasks, ok := s.store.(state.AppTaskStore)
	if !ok {
		api.WriteProblem(w, api.ErrCapacity("get cron command run"))
		return
	}
	task, err := tasks.AppTaskByID(r.Context(), acct.ID, app.ID, runID)
	if errors.Is(err, state.ErrNotFound) || (err == nil && (task.Kind != state.AppTaskKindCron || task.CronID != cron.ID)) {
		s.notFound(w, "no such cron run")
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("get cron command run"))
		return
	}
	writeJSON(w, http.StatusOK, appTaskResponse(task))
}

func cronRunFromAppTask(task state.AppTask) api.CronRun {
	run := api.CronRun{ID: task.ID, TaskID: task.ID, StartedAt: task.CreatedAt,
		Attempts: task.AttemptCount, Outcome: api.CronRunRunning}
	switch task.Status {
	case state.AppTaskSucceeded:
		run.Outcome = api.CronRunSuccess
	case state.AppTaskTimedOut:
		run.Outcome = api.CronRunTimeout
	case state.AppTaskFailed:
		run.Outcome = api.CronRunFailed
	case state.AppTaskCancelled:
		run.Outcome = api.CronRunCancelled
	}
	if task.FinishedAt != nil && !task.FinishedAt.IsZero() {
		finished := task.FinishedAt.UTC()
		run.CompletedAt = &finished
		duration := finished.Sub(task.CreatedAt).Milliseconds()
		if duration < 0 {
			duration = 0
		}
		run.DurationMs = &duration
	}
	if task.FailureMessage != nil {
		run.Error = *task.FailureMessage
	}
	return run
}

// cronRunFromInvocation projects an invocations row onto the narrow
// CronRun wire shape. Two translations matter:
//
//   - duration is computed here rather than by the client, so every
//     consumer agrees on the definition (completed_at - created_at,
//     i.e. enqueue-to-terminal, which includes wake time).
//   - a NULL outcome means the row is non-terminal, which the wire
//     reports as "running" rather than an empty string.
func cronRunFromInvocation(inv state.Invocation) api.CronRun {
	run := api.CronRun{
		ID:          inv.ID,
		StartedAt:   inv.CreatedAt,
		CompletedAt: inv.CompletedAt,
		Attempts:    inv.Attempts,
		InstanceID:  inv.InstanceID,
		Error:       inv.LastError,
		Outcome:     api.CronRunRunning,
	}
	if inv.Outcome != nil {
		run.Outcome = api.CronRunOutcome(*inv.Outcome)
	}
	if inv.CompletedAt != nil {
		ms := inv.CompletedAt.Sub(inv.CreatedAt).Milliseconds()
		// Clamp: a clock step between the insert default and the
		// terminal update can otherwise surface a negative duration.
		if ms < 0 {
			ms = 0
		}
		run.DurationMs = &ms
	}
	return run
}

// --- api keys --------------------------------------------------------------

func (s *server) createKey(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req api.CreateKeyRequest
	_ = decodeJSON(r, &req)
	if problem := reservedKeyLabelProblem(req.Label); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	scopes, err := api.NormalizeCreateKeyScopes(req.Scopes)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Invalid scopes", err.Error()))
		return
	}
	// IAM-5 (issue #189): cap check before mint. CountAPIKeys
	// excludes status='revoked' so the customer's history (revoked
	// keys left in the table for audit lineage) doesn't pin them
	// out of quota. rotateKey is quota-neutral and is always
	// permitted at the cap (the old key retired just before the
	// new one is minted — net 0).
	limits := api.MustLimitsFor(acct.Plan)
	if cur, cerr := s.store.CountAPIKeys(r.Context(), acct.ID); cerr == nil && cur >= limits.KeysMax {
		api.WriteProblem(w, api.ErrAPIKeyLimitExceeded(limits, cur))
		return
	} else if cerr != nil {
		api.WriteProblem(w, api.ErrCapacity("could not count keys"))
		return
	}
	plaintext, hash, err := api.GenerateAPIKey()
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not generate key"))
		return
	}
	expiresAt, err := api.RequestedAPIKeyExpiry(scopes, req.ExpiresInS, time.Now())
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid expiry", err.Error()))
		return
	}
	// PR 6 (issue #190 / IAM-6) dual-write: the legacy /v1/keys
	// POST persists the key against the caller's personal org
	// so api_keys.org_id is populated (the 00127 NOT NULL flip).
	// When the personal-org backfill (PR 3) hasn't run yet for
	// this account (very old test fixtures — PR 3 is a soft
	// migration, not a hard schema flip), fall back to the
	// legacy CreateAPIKeyWithExpiry so the customer is never
	// locked out of their own key mint. ErrNotFound is the
	// expected signal; any other error is a 500.
	//
	// IAM hardening mega-PR (logical change 2): stamp the
	// provenance columns (created_ip, created_ua) on the new row
	// so a SOC 2 auditor can answer "who minted this key from
	// which UA" without joining through Loki. parent_key_id is
	// nil for first-mints (the FK is reserved for an explicit
	// lineage path; rotation already uses rotated_from_id).
	bindIP := clientIPFromRequest(r)
	bindUA := logsanitize.Field(r.UserAgent())
	org, perr := s.store.OrgByPersonalAccount(r.Context(), acct.ID)
	projects, prob := s.keyProjects(r.Context(), acct, org.ID, scopes, req.Projects)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	approvals, approvalsSet, prob := keyApprovalCategories(scopes, req.ApprovalCategories)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	var k state.APIKey
	switch {
	case perr == nil:
		activityData := map[string]any{"scopes": scopes}
		if expiresAt != nil {
			activityData["expires_at"] = expiresAt.UTC().Format(time.RFC3339)
		}
		activity := newOrgAPIKeyActivity(r, acct, org.ID, "api_key.created", activityData)
		k, err = s.createOrgAPIKeyWithActivity(r.Context(), acct, org.ID, hash, req.Label, scopes, expiresAt, bindIP, bindUA, nil, activity)
	case errors.Is(perr, state.ErrNotFound):
		// Legacy fallback path (pre-00127 fixtures). The
		// 5-arg CreateAPIKeyWithExpiry is the production
		// handler we have here; the provenance variant
		// stamps the same audit-relevant columns so the
		// fallback path is the same shape as the org-bound
		// path.
		k, err = s.store.CreateAPIKeyWithExpiryAndProvenance(r.Context(), acct.ID, hash, req.Label, scopes, expiresAt, bindIP, bindUA, nil)
	default:
		api.WriteProblem(w, api.ErrCapacity("could not resolve personal org"))
		return
	}
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not create key"))
		return
	}
	if prob := s.limitKeyToProjects(r.Context(), acct, k, projects); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	if prob := s.setKeyApprovalCategories(r.Context(), acct, k, approvals, approvalsSet); prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	s.recordKeyDisplayPrefix(r.Context(), k.ID, plaintext)
	_ = s.notif.Notify(r.Context(), db.NotifyKeyChanged, `{"kind":"created","account":"`+acct.ID+`"}`)
	s.log.Info("key created", "key", k.ID, "account", acct.ID)
	// IAM-4 (ADR-035): record the key mint. subject = account_id (the
	// owner); data.scopes is the per-key permission set so the
	// audit row can answer "who minted which scopes today?".
	//
	// PR 6 dual-emit: the legacy `key.created` event stays byte-
	// identical (schema break would trip legacy dashboards) and
	// the new `api_key.created` event carries the org_id stamp
	// so PR 5+ dashboards can group by org. PR 9 drops the
	// legacy event.
	auditPayload := map[string]any{
		"key_id":     k.ID,
		"scopes":     scopes,
		"created_ip": bindIP,
		"created_ua": bindUA,
	}
	if k.ExpiresAt != nil {
		auditPayload["expires_at"] = k.ExpiresAt.UTC().Format(time.RFC3339)
	}
	s.audit.Emit(r.Context(), "key.created", &acct.ID, auditPayload)
	if perr == nil {
		newPayload := map[string]any{
			"key_id":     k.ID,
			"scopes":     scopes,
			"org_id":     k.OrgID,
			"created_ip": bindIP,
			"created_ua": bindUA,
		}
		if k.ExpiresAt != nil {
			newPayload["expires_at"] = k.ExpiresAt.UTC().Format(time.RFC3339)
		}
		s.audit.Emit(r.Context(), "api_key.created", &acct.ID, newPayload)
	}
	s.noticeCredentialCreated(r, acct, credentialAPIKey, k.Label)
	resp := api.APIKeyResponse{
		ID:        k.ID,
		OrgID:     k.OrgID,
		Prefix:    keyPrefix(plaintext),
		Label:     k.Label,
		Scopes:    k.Scopes,
		CreatedAt: k.CreatedAt.UTC().Format(time.RFC3339),
		Status:    k.Status,
	}
	if k.ExpiresAt != nil {
		resp.ExpiresAt = k.ExpiresAt.UTC().Format(time.RFC3339)
	}
	resp.Plaintext = plaintext
	if len(projects) > 0 {
		resp.Projects = projectSlugs(projects)
	}
	if approvalsSet {
		resp.ApprovalCategories = &approvals
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (s *server) listKeys(w http.ResponseWriter, r *http.Request, acct state.Account) {
	keys, err := s.store.ListAPIKeys(r.Context(), acct.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list keys"))
		return
	}
	out := make([]api.APIKeyResponse, 0, len(keys))
	prefixes := s.listedKeyPrefixes(r.Context(), keys)
	for _, k := range keys {
		resp := api.APIKeyResponse{
			ID:        k.ID,
			Prefix:    prefixes[k.ID],
			Label:     k.Label,
			Scopes:    k.Scopes,
			CreatedAt: k.CreatedAt.UTC().Format(time.RFC3339),
			Status:    k.Status,
		}
		if k.LastUsedAt != nil {
			resp.LastUsedAt = k.LastUsedAt.UTC().Format(time.RFC3339)
		}
		if k.ExpiresAt != nil {
			resp.ExpiresAt = k.ExpiresAt.UTC().Format(time.RFC3339)
		}
		if k.RevokedAt != nil {
			resp.RevokedAt = k.RevokedAt.UTC().Format(time.RFC3339)
		}
		if k.RotatedFromID != nil {
			resp.RotatedFromID = *k.RotatedFromID
		}
		out = append(out, resp)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *server) deleteKey(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	if _, err := s.revokeAPIKey(r, acct, id); err != nil {
		if errors.Is(err, state.ErrNotFound) {
			s.notFound(w, "no such key")
			return
		}
		api.WriteProblem(w, api.ErrCapacity("could not revoke key"))
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// revokeAPIKey is the shared mutation core for the REST and dashboard key
// revocation surfaces. Keeping notification and audit emission here ensures
// both entry points produce the same authentication-cache invalidation and
// key.revoked event.
func (s *server) revokeAPIKey(r *http.Request, acct state.Account, id string) (state.APIKey, error) {
	return s.revokeAPIKeyWithReason(r, acct, id, "manual")
}

// revokeAPIKeyWithReason is revokeAPIKey with the audit reason named:
// "manual" for the customer's own revocation, "password_change" and
// "sign_in_rotated" for keys apid retires on the customer's behalf.
func (s *server) revokeAPIKeyWithReason(r *http.Request, acct state.Account, id, reason string) (state.APIKey, error) {
	ctx := r.Context()
	prior, err := s.store.GetAPIKey(ctx, acct.ID, id)
	if err != nil {
		return state.APIKey{}, err
	}
	// IAM-5 (issue #189): DELETE is now a soft revoke. The row
	// stays in the table for audit lineage (rotated_from_id chain
	// preserves the predecessor's id; revoced_at marks the kill).
	// Repeated DELETE on a revoked key is idempotent — MarkAPIKeyRevoked
	// is a "update if not revoked" and returns the row either way.
	var updated state.APIKey
	if prior.OrgID != "" {
		activity := newOrgAPIKeyActivity(r, acct, prior.OrgID, "api_key.revoked", map[string]any{"reason": reason})
		updated, err = s.revokeOrgAPIKeyWithActivity(ctx, prior.OrgID, id, activity)
	} else {
		updated, err = s.store.MarkAPIKeyRevoked(ctx, acct.ID, id)
	}
	if err != nil {
		return state.APIKey{}, err
	}
	_ = s.notif.Notify(ctx, db.NotifyKeyChanged, `{"kind":"revoked","account":"`+acct.ID+`"}`)
	// ADR-20261209153953 §2: the key's sandbox sessions close with it; the
	// sandbox key guard retries any this misses.
	if st := s.sandboxKeyGuard(); st != nil {
		s.closeKeySandboxes(ctx, st, updated.ID, agentstore.SandboxOutcomeKeyRevoked, sandboxKeyRevokedMessage)
	}
	// IAM-4 + IAM-1 (ADR-034 rev2 / ADR-035): record the key
	// revocation carrying the dismissed scopes so an operator can
	// answer "what did this key allow before it died?" without
	// re-deriving it from logs. The `reason` field is "manual"
	// (this path) vs "rotation" (rotateKey) vs "expired" (lazy
	// auth-time gate). Dashboard filters by reason.
	s.audit.Emit(ctx, "key.revoked", &acct.ID, map[string]any{
		"key_id": updated.ID,
		"scopes": updated.Scopes,
		"reason": reason,
	})
	return updated, nil
}

// rotateKey mints a new key and demotes the old key in a single
// transaction (issue #189 / IAM-5). The new key inherits the
// old key's label + scopes so the rotation is a no-op for the
// customer's CI scripts. The old key's expires_at is overwritten
// to the grace deadline (now() + graceWindow), so a customer
// who wants to schedule the kill has a hard deadline instead of
// an open-ended "until someone deletes the row".
//
// Quota: rotation is quota-neutral (-1 +1 = 0 net). The cap
// check happens BEFORE the rotation so a customer ALREADY at the
// cap can still rotate (the old key retires just before the new
// one is minted). The CreateAPIKey cap check (Plan.KeysMax) does
// not run on the rotation path.
//
// Audit: key.rotated carries the linkage
// ({old_key_id, new_key_id, grace_window_days, old_key_expires_at}).
// When the rotation is non-atomic (graceWindow > 0), we do NOT
// also emit key.revoked — the old key is in 'grace', not
// 'revoked', and the audit row would mislead. When the rotation
// is atomic (graceWindow == 0), the underlying UPDATE flips
// status='revoked' directly; the key.rotated event is the
// only audit row the customer sees, and it carries the
// equivalent information.
//
// Response: {key, key_plaintext, old_key_id, old_key_expires_at}.
// The old plaintext is never returned — we only store the hash.
func (s *server) rotateKey(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")

	// Resolve grace window. Per-account override wins; nil = use
	// the plan default (api.DefaultAPIKeyGraceWindowDays = 7). The
	// cache keeps the per-rotation handler off a hot PG path;
	// admin updates invalidate the cache and propagate on the
	// next rotation.
	var req api.RotateKeyRequest
	_ = decodeJSON(r, &req)
	graceWindow, graceWindowDays, prob := s.rotationGraceWindow(r.Context(), acct.ID, req.GraceWindowDays)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}

	// Mint the new plaintext + hash BEFORE the rotation so the
	// store op can persist the real hash. The handler is the only
	// site that ever sees the plaintext in memory.
	plaintext, hash, err := api.GenerateAPIKey()
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not generate key"))
		return
	}

	// PR 6 (issue #190 / IAM-6) dual-write: discover the old key's
	// org_id before rotating so the RotateOrgAPIKey call can pin
	// the (id, org_id) lock predicate. GetAPIKey collapses
	// cross-account reads to ErrNotFound at the SQL level — the
	// same IDOR-safe shape the legacy MarkAPIKeyRevoked uses.
	oldKey, err := s.store.GetAPIKey(r.Context(), acct.ID, id)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			s.notFound(w, "no such key")
			return
		}
		api.WriteProblem(w, api.ErrCapacity("could not load key"))
		return
	}
	if refuseSignInKeyRotation(w, r, oldKey) {
		return
	}

	// Inherit the old label so the customer's CI config doesn't
	// need to chase a label change. The store layer reads the
	// old row's label in the transaction; the empty string tells
	// the store to use the old row's value as-is.
	//
	// IAM hardening mega-PR (logical change 2): stamp the
	// provenance columns on the new row. parent_key_id is the
	// explicit FK to the predecessor key — distinct from the
	// rotation-internal rotated_from_id column, but for
	// rotations both point to the same predecessor. This makes
	// the rotation lineage queryable from two angles: the
	// fast rotated_from_id index (the rotation-internal stamp)
	// and the parent_key_id FK (the provenance lineage).
	bindIP := clientIPFromRequest(r)
	bindUA := logsanitize.Field(r.UserAgent())
	parentID := oldKey.ID
	activity := newOrgAPIKeyActivity(r, acct, oldKey.OrgID, "api_key.rotated", map[string]any{
		"old_key_id": id, "grace_window_days": graceWindowDays,
	})
	newKey, oldKey, err := s.rotateOrgAPIKeyWithActivity(r.Context(), oldKey.OrgID, id, hash, "", graceWindow, bindIP, bindUA, &parentID, activity)
	if err != nil {
		if errors.Is(err, state.ErrNotFound) {
			s.notFound(w, "no such key")
			return
		}
		if errors.Is(err, state.ErrAPIKeyRevoked) {
			s.notFound(w, "key already revoked")
			return
		}
		if errors.Is(err, state.ErrAPIKeyExpired) {
			api.WriteProblem(w, api.ErrAPIKeyExpired())
			return
		}
		api.WriteProblem(w, api.ErrCapacity("could not rotate key"))
		return
	}

	s.recordKeyDisplayPrefix(r.Context(), newKey.ID, plaintext)
	_ = s.notif.Notify(r.Context(), db.NotifyKeyChanged, `{"kind":"rotated","account":"`+acct.ID+`"}`)
	auditPayload := map[string]any{
		"old_key_id":         oldKey.ID,
		"new_key_id":         newKey.ID,
		"grace_window_days":  graceWindowDays,
		"old_key_expires_at": oldKey.ExpiresAt.UTC().Format(time.RFC3339),
		"created_ip":         bindIP,
		"created_ua":         bindUA,
		"parent_key_id":      oldKey.ID,
	}
	s.audit.Emit(r.Context(), "key.rotated", &acct.ID, auditPayload)
	// PR 6 dual-emit: the new `api_key.rotated` carries org_id
	// so the PR 5+ dashboard can group rotations by org. PR 9
	// drops the legacy event.
	s.audit.Emit(r.Context(), "api_key.rotated", &acct.ID, map[string]any{
		"old_key_id":         oldKey.ID,
		"new_key_id":         newKey.ID,
		"grace_window_days":  graceWindowDays,
		"old_key_expires_at": oldKey.ExpiresAt.UTC().Format(time.RFC3339),
		"org_id":             oldKey.OrgID,
		"created_ip":         bindIP,
		"created_ua":         bindUA,
		"parent_key_id":      oldKey.ID,
	})
	s.noticeCredentialCreated(r, acct, credentialRotatedKey, newKey.Label)
	s.log.Info("key rotated",
		"old_key", oldKey.ID, "new_key", newKey.ID,
		"account", acct.ID, "grace_window_days", graceWindowDays)

	resp := api.RotateKeyResponse{
		Key: api.APIKeyResponse{
			ID:            newKey.ID,
			OrgID:         newKey.OrgID,
			Prefix:        keyPrefix(plaintext),
			Label:         newKey.Label,
			Scopes:        newKey.Scopes,
			CreatedAt:     newKey.CreatedAt.UTC().Format(time.RFC3339),
			Status:        newKey.Status,
			RotatedFromID: oldKey.ID,
		},
		KeyPlaintext: plaintext,
		OldKeyID:     oldKey.ID,
	}
	if oldKey.ExpiresAt != nil {
		resp.OldKeyExpiresAt = oldKey.ExpiresAt.UTC().Format(time.RFC3339)
	}
	writeJSON(w, http.StatusOK, resp)
}

// resolveGraceWindow reads the per-account grace override via the
// in-process cache, falling back to the store on a miss. The
// handler is the only caller; nil-safe when the cache is nil
// (legacy tests that pre-date the cache field).
// rotationGraceWindow is how long a rotated key keeps working: override when
// the caller set one for this rotation (0 revokes the old key at once), else
// the account's setting, else the plan default.
func (s *server) rotationGraceWindow(ctx context.Context, accountID string, override *int) (time.Duration, int, *api.Problem) {
	days := override
	if days != nil && (*days < 0 || *days > api.APIKeyGraceWindowMaxDays) {
		return 0, 0, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Invalid grace window",
			fmt.Sprintf("grace_window_days must be between 0 and %d; got %d", api.APIKeyGraceWindowMaxDays, *days))
	}
	if days == nil {
		gw, err := s.resolveGraceWindow(ctx, accountID)
		if err != nil {
			return 0, 0, api.ErrCapacity("could not resolve grace window")
		}
		days = gw
	}
	n := api.DefaultAPIKeyGraceWindowDays
	if days != nil {
		n = *days
	}
	return time.Duration(n) * 24 * time.Hour, n, nil
}

func (s *server) resolveGraceWindow(ctx context.Context, accountID string) (*int, error) {
	var days *int
	var err error
	if s.graceWindowCache == nil {
		days, err = s.store.GetAccountKeyGraceWindow(ctx, accountID)
	} else {
		days, err = s.graceWindowCache.resolveGraceWindow(ctx, s.store, accountID)
	}
	// A value saved before the cap existed is held to it (ADR 20261109120000).
	if err == nil && days != nil && *days > api.APIKeyGraceWindowMaxDays {
		capped := api.APIKeyGraceWindowMaxDays
		days = &capped
	}
	return days, err
}

// --- usage -----------------------------------------------------------------

// usageAppSlugs names each usage row's app (prod hunt r115): the account's
// live apps in one read, then AppByID, which also answers for a deleted app,
// only for the rows that read did not name. Best effort: a failed read leaves
// the row's slug empty.
func (s *server) usageAppSlugs(ctx context.Context, accountID string, rows []state.Usage) map[string]string {
	slugs := map[string]string{}
	if apps, err := s.store.ListApps(ctx, accountID); err == nil {
		for _, app := range apps {
			slugs[app.ID] = app.Slug
		}
	}
	for _, u := range rows {
		if _, ok := slugs[u.AppID]; ok {
			continue
		}
		if app, err := s.store.AppByID(ctx, u.AppID); err == nil {
			slugs[u.AppID] = app.Slug
		}
	}
	return slugs
}

func (s *server) getUsage(w http.ResponseWriter, r *http.Request, acct state.Account) {
	monthStr := r.URL.Query().Get("month")
	month, err := time.Parse("2006-01", orDefault(monthStr, time.Now().UTC().Format("2006-01")))
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Bad month", "expected YYYY-MM"))
		return
	}
	rows, err := s.store.UsageByMonth(r.Context(), acct.ID, month)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not load usage"))
		return
	}
	limits := api.MustLimitsFor(acct.Plan)
	out := make([]api.UsageResponse, 0, len(rows))
	slugs := s.usageAppSlugs(r.Context(), acct.ID, rows)
	for _, u := range rows {
		slug := slugs[u.AppID]
		out = append(out, api.UsageResponse{
			AppID:           u.AppID,
			AppSlug:         slug,
			MBSeconds:       u.MBSeconds,
			Requests:        u.Requests,
			IncludedGBHours: int64(limits.IncludedGBHours),
			// CPUUsageUsec is the informational per-app monthly
			// CPU-µs the meterd sampler accumulated in
			// usage_minutes.cpu_usec (issue #279 / PR-B). 0
			// when no CPU has been recorded yet (boot, or the
			// app has not been woken). Not billed.
			CPUUsageUsec: u.CPUUsec,
			// ADR-046 (step 10): per-app monthly egress
			// bytes — informational only, not billed.
			// The two columns are sourced independently
			// (TXBytes = gateway response bytes via
			// pkg/gateway statusRecorder;
			// NetTxBytes = root-side vethHost.rx_bytes
			// delta via vmmd netstats.Cache). The
			// gateway-side tx_bytes producer lands in
			// PR-2; both fields are 0 until then.
			TXBytes:    u.TXBytes,
			NetTxBytes: u.NetTxBytes,
			// ADR-048: ingress + cold-boot transition
			// count. Informational only — not billed.
			// Wire regen (PR-A commit #2 follow-up)
			// gates the live data path; today both stay
			// 0 from the meterd sampler.
			NetRxBytes:    u.NetRxBytes,
			ColdBootCount: u.ColdBootCount,
		})
	}
	s.labelSandboxUsageRows(r.Context(), acct.ID, out)
	writeJSON(w, http.StatusOK, out)
}

// --- plan changes ----------------------------------------------------------

// changePlan implements PATCH /v1/account/plan. Only the Free → Hobby
// upgrade is permitted via the dashboard in M5; everything else flows
// through Stripe (the webhook hits POST /v1/webhooks/stripe and calls
// into here with the network-trusted plan). M5 keeps this minimal —
// the table is wired, full dunning flow lands with M7 + meterd.
//
// Paid upgrades are provider-confirmed operations. Previously the handler
// accepted a valid paid plan from any authenticated bearer token, and the
// free → hobby exception also let a customer self-upgrade without payment.
// The gate below returns a hosted checkout for a new subscription, or a
// provider portal link for an existing subscription. The webhook remains the
// only legitimate path to land on a paid plan locally.
func (s *server) changePlan(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req struct {
		Plan            string `json:"plan"`
		SalespersonCode string `json:"salesperson_code"`
	}
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad request", err.Error()))
		return
	}
	plan := api.Plan(req.Plan)
	if !plan.Valid() {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Bad plan", "plan must be free|hobby|pro|scale"))
		return
	}
	if s.refuseOrgPlanThatDoesNotFit(w, r, acct, plan) {
		return
	}
	if !s.prepareSalesCheckout(w, r, acct, plan, req.SalespersonCode) {
		return
	}
	// Any paid tier increase must be confirmed by the billing provider. A
	// customer with an existing subscription is sent to the provider portal
	// so the provider can change the product without creating a duplicate
	// subscription; a customer without one gets a hosted checkout when the
	// active provider supports it.
	if acct.Plan.RequiresBillingUpgradeTo(plan) || (acct.ResourceOrgID != "" && plan != api.PlanFree && acct.StripeSubscriptionItem == "") {
		// CodeQL go/log-injection (CWE-117): plan was enum-validated
		// against the 4 Plan constants (free|hobby|pro|scale) by
		// plan.Valid() in this handler, but CodeQL's taint engine
		// doesn't model that branch. Wrap so a future relax of
		// plan.Valid() cannot smuggle CR/LF into the audit line.
		s.log.Info("plan change blocked",
			"account", acct.ID,
			"from", logsanitize.Field(string(acct.Plan)),
			"to", logsanitize.Field(string(plan)),
		)
		// ADR-20261103131742: the customer portal no longer switches plans,
		// so an existing subscription is upgraded through the provider API.
		if acct.Plan.RequiresBillingUpgradeTo(plan) && s.upgradeSubscription(w, r, acct, plan) {
			return
		}
		prob := &api.Problem{
			Status: http.StatusPaymentRequired,
			Code:   api.CodePayment,
			Title:  "Billing subscription required",
			Detail: "plan upgrades to " + string(plan) + " require billing confirmation; update the payment method in the billing portal or complete checkout to upgrade",
		}
		// Provider dispatch: if the active provider has a real checkout
		// path (Paddle or Polar) and there is no existing subscription,
		// call CreateUpgradeTransaction and surface the
		// hosted checkout URL + tx handle on the Problem. A provider
		// without checkout returns ("", "", nil) — apid reads txID == ""
		// to fall through to a provider session or the precomputed
		// FAAS_BILLING_PORTAL_URL template.
		//
		// A provider without checkout and a no-provider box land here with
		// the configured portal fallback.
		//
		// Capabilities() is the primary dispatch signal (added in
		// PR-P1 of the pluggable-billing rollout). The txID == "" check
		// stays as a defensive fallback for any provider wired before
		// the capability introspection was introduced.
		if s.hostedCheckoutAvailable(acct, plan) {
			// beginHostedCheckout (billing_checkout.go) owns the
			// customer-ensure + checkout-create pair and is shared with
			// POST /dashboard/upgrade. errNoHostedCheckout means the
			// provider answered with the no-checkout sentinel — fall
			// through to the portal URL; any other error is a provider
			// or store failure the customer should retry.
			txID, checkoutURL, err := s.beginHostedCheckout(r.Context(), acct, plan)
			if errors.Is(err, billing.ErrCustomerEmailInUse) {
				api.WriteProblem(w, api.ErrBillingEmailInUse(acct.ResourceOrgID != ""))
				return
			}
			if err != nil && !errors.Is(err, errNoHostedCheckout) {
				api.WriteProblem(w, api.ErrCapacity("upgrade unavailable"))
				return
			}
			if err == nil {
				prob.CheckoutURL = checkoutURL
				if providerName(s.billingProvider) != "polar" {
					// Keep the legacy field for existing hosted-checkout SDK
					// compatibility. New clients should consume the
					// provider-neutral checkout_url.
					prob.PaddleCheckoutURL = checkoutURL
				}
				prob.TxID = txID
				api.WriteProblem(w, prob)
				return
			}
		}
		s.attachBillingPortal(r.Context(), prob, acct)
		api.WriteProblem(w, prob)
		return
	}
	// A downgrade is a provider-side subscription mutation, not a local
	// entitlement mutation. Applying it locally first can leave a customer on
	// Free while Polar continues charging the previous paid subscription. The
	// provider webhook is the only source of truth for the eventual local plan.
	if acct.Plan != plan {
		if problem := s.planDowngradeProblem(r.Context(), acct, plan); problem != nil {
			api.WriteProblem(w, problem)
			return
		}
		billingAcct, identityErr := s.accountForActiveBillingProvider(r.Context(), acct)
		if identityErr != nil {
			api.WriteProblem(w, api.ErrCapacity("billing identity temporarily unavailable"))
			return
		}
		prob := &api.Problem{
			Status: http.StatusPaymentRequired,
			Code:   api.CodePayment,
			Title:  "Billing confirmation required",
			Detail: "plan downgrades must be scheduled with the billing provider; the current plan remains active until provider confirmation",
		}
		if s.billingProvider == nil || billingAcct.StripeSubscriptionItem == "" {
			prob.BillingPortalURL = s.billingPortalURLForProvider(r.Context(), billingAcct)
			api.WriteProblem(w, prob)
			return
		}
		changer, ok := s.billingProvider.(billing.SubscriptionPlanChangeProvider)
		if !ok {
			prob.Detail = "this billing provider does not support API plan downgrades; use the billing portal; the current plan remains active until provider confirmation"
			prob.BillingPortalURL = s.billingPortalURLForProvider(r.Context(), billingAcct)
			api.WriteProblem(w, prob)
			return
		}
		if s.clearAgentPlanMandates(w, r, acct) {
			s.scheduleProviderPlanChange(w, r, acct, billingAcct, changer, plan)
		}
		return
	}
	// Asking for the plan already paid for keeps the subscription: a
	// scheduled cancellation or downgrade is undone (ADR-20261103131742
	// amendment 1).
	if s.keepSubscriptionPlan(w, r, acct) {
		return
	}
	if err := s.setAccountPlan(r.Context(), acct, plan); err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not update plan"))
		return
	}
	updated, err := state.BillingResourceAccount(r.Context(), s.store, acct.ID)
	if err != nil {
		updated = acct
		updated.Plan = plan
	}
	// CodeQL go/log-injection (CWE-117): plan was enum-validated against
	// the 4 Plan constants (free|hobby|pro|scale) by plan.Valid() in this
	// handler — a bad value is rejected with 400 before reaching here,
	// but CodeQL's taint engine doesn't model that branch. Wrap so a
	// future relax of plan.Valid() cannot smuggle CR/LF into the audit
	// line.
	s.log.Info("plan changed", "account", acct.ID, "plan", logsanitize.Field(string(plan)))
	// IAM-4 (ADR-035): record the plan transition. data carries
	// the pre-change plan (acct.Plan) and post-change plan so the
	// audit row is self-describing — no need to walk the gdpr ledger
	// to find the prior state.
	s.audit.Emit(r.Context(), "account.plan_changed", &acct.ID, map[string]any{
		"from": string(acct.Plan),
		"to":   string(plan),
	})
	writeJSON(w, http.StatusOK, orgbilling.PlanResponse(updated, s.accountResponse(r.Context(), updated, r)))
}

// --- spend cap raise (issue #561) --------------------------------------------

// raiseOverageCap implements POST /v1/account/overage-cap. Body:
// {"overage_cap_cents": <int|null>}; *int64 so a missing/null field
// clears the cap (NULL). Account-self-scoped (the bearer key's
// account; PATs and session cookies both reach here via withAuth).
// No per-plan allowlist — Free/Pro/Scale customers may set the cap;
// Free's effective cap=0 was a defensive default from #279 PR-A and
// raising to a positive value is harmless (the workload gate then
// refuses at that ceiling). Returns 200 + a fresh account view.
//
// The service routine raiseOverageCapSvc is the shared code path
// also called by the dashboard /dashboard/raise-overage-cap form so
// the two surfaces stay in lock-step (validation + storage + audit
// row are identical).
func (s *server) raiseOverageCap(w http.ResponseWriter, r *http.Request, acct state.Account) {
	var req struct {
		OverageCapCents *int64 `json:"overage_cap_cents"`
	}
	if err := decodeJSON(r, &req); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Bad request", err.Error()))
		return
	}
	if problem := s.complimentaryRefusal(r.Context(), acct.ID); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	// ADR-20261105120000: a paid subject keeps a cap, at most its plan's
	// self-service ceiling.
	if problem := api.OverageCapProblem(acct.Plan, req.OverageCapCents); problem != nil {
		api.WriteProblem(w, problem)
		return
	}
	updated, err := s.raiseOverageCapSvc(r.Context(), acct, req.OverageCapCents)
	if err != nil {
		// PG write failure on a state mutation is a 500 (CodeInternal),
		// NOT a 503 ErrCapacity (which is reserved for schedd-side
		// admission back-pressure and would misroute alerts on the
		// gateway_* capacity dashboards). Review finding #1.
		api.WriteProblem(w, api.ErrInternal("could not update overage cap"))
		return
	}
	if acct.ResourceOrgID != "" {
		// POST /v1/orgs/{slug}/overage-cap: an organization has no account
		// body to return (ADR-20261030093512).
		writeJSON(w, http.StatusOK, api.AccountOverageCapResponse{OverageCapCents: req.OverageCapCents})
		return
	}
	writeJSON(w, http.StatusOK, s.accountResponse(r.Context(), updated, r))
}

// raiseOverageCapSvc is the shared validation-free mutation body used
// by both the v1 API endpoint (raiseOverageCap) and the dashboard
// form handler (handlers_dashboard.go). The cents argument is
// validated at the call site — this routine only stamps the row +
// emits the audit row. Returns the refreshed account view so the
// caller can render the post-update state without a second round-trip.
func (s *server) raiseOverageCapSvc(ctx context.Context, acct state.Account, cents *int64) (state.Account, error) {
	// Read old value for the audit row's "old_cents" field. If the
	// existing row is missing (test fixture or freshly-minted), the
	// old value reads back as (0, false) and we surface the actor as
	// "self" — the shape stays consistent for the audit reader.
	oldCents, _, _ := s.store.GetAccountOverageCapCents(ctx, acct.ID)
	if err := s.store.UpdateAccountOverageCapCents(ctx, acct.ID, cents); err != nil {
		return acct, err
	}
	updated, err := state.BillingResourceAccount(ctx, s.store, acct.ID)
	if err != nil {
		return acct, err
	}
	var newCents any
	if cents == nil {
		newCents = auditOverageCapNullSentinel
	} else {
		newCents = *cents
	}
	s.audit.Emit(ctx, "overage.cap_changed", &acct.ID, map[string]any{
		"old_cents": oldCents,
		"new_cents": newCents,
		"actor":     "self",
	})
	return updated, nil
}

type stripeWebhookEnvelope struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Data struct {
		Object stripeWebhookObject `json:"object"`
	} `json:"data"`
}

type stripeWebhookObject struct {
	ID             string          `json:"id"`
	Customer       string          `json:"customer"`
	Status         string          `json:"status"`
	Plan           json.RawMessage `json:"plan"`
	Subscription   json.RawMessage `json:"subscription"`
	Charge         json.RawMessage `json:"charge"`
	Number         string          `json:"number"`
	Currency       string          `json:"currency"`
	Subtotal       int64           `json:"subtotal"`
	Tax            int64           `json:"tax"`
	Total          int64           `json:"total"`
	AmountPaid     int64           `json:"amount_paid"`
	AmountRefunded int64           `json:"amount_refunded"`
	Refunded       bool            `json:"refunded"`
	Refunds        struct {
		Data []struct {
			ID       string `json:"id"`
			Amount   int64  `json:"amount"`
			Status   string `json:"status"`
			Currency string `json:"currency"`
		} `json:"data"`
	} `json:"refunds"`
	PeriodStart int64  `json:"period_start"`
	PeriodEnd   int64  `json:"period_end"`
	InvoicePDF  string `json:"invoice_pdf"`
}

// stripeWebhook accepts signed Stripe events. M7 enforces the v1 HMAC
// against s.stripeWebhookSecret (empty secret = verify disabled, dev
// only). It handles:
//
//   - customer.subscription.deleted → suspend the account
//   - invoice.payment_failed        → past_due (apps still serve, deploys blocked)
//   - invoice.payment_succeeded     → active (if the account was past_due)
//   - customer.subscription.updated with a plan → update plan
//
// Unknown event types return 200 with no side effect — Stripe expects
// 2xx for everything it didn't recognize so it doesn't retry forever.
// Returns 400 on bad payload / bad signature.
func (s *server) stripeWebhook(w http.ResponseWriter, r *http.Request) {
	if s.billingProvider != nil && providerName(s.billingProvider) != "stripe" {
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity,
			"stripe webhook not configured", "Stripe is not the active billing provider"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, api.WebhookMaxBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad webhook", err.Error()))
		return
	}
	// Fail closed (security review A2): refuse to process events when
	// STRIPE_WEBHOOK_SECRET is unset. Previously the handler accepted
	// unsigned bodies, letting anyone suspend any account. The 503
	// tells the operator (via journal/log scrape) that the secret
	// needs to be provisioned; dev-mode callers should set
	// STRIPE_WEBHOOK_SECRET to a fixed test secret to reach the
	// handler's success path.
	if s.stripeWebhookSecret == "" {
		s.log.Error("stripe_webhook.no_secret",
			"err", "STRIPE_WEBHOOK_SECRET is unset; refusing to process events")
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity,
			"stripe webhook not configured",
			"STRIPE_WEBHOOK_SECRET is unset; refusing to process events"))
		return
	}
	header := r.Header.Get("Stripe-Signature")
	if err := stripe.VerifySignature(body, header, s.stripeWebhookSecret, 5*time.Minute); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad signature", err.Error()))
		return
	}
	var ev stripeWebhookEnvelope
	if err := json.Unmarshal(body, &ev); err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad webhook", err.Error()))
		return
	}
	acct, err := s.lookupAccountByStripeID(r.Context(), ev.Data.Object.Customer)
	if err != nil {
		// Unknown customer: keep known billing events retryable. A 200 here
		// would permanently discard a payment/subscription transition when
		// the local customer binding is temporarily missing. Unknown no-op
		// events remain ACKed so an unsupported provider event cannot create
		// an endless retry loop.
		if mapStripeTypeToEventType(ev.Type) != billing.EventUnknown {
			s.log.Warn("stripe_webhook.unknown_customer", "customer_id", logsanitize.Field(ev.Data.Object.Customer), "event_type", logsanitize.Field(ev.Type))
			api.WriteProblem(w, api.ErrCapacity("billing webhook customer binding unavailable"))
			return
		}
		w.WriteHeader(http.StatusOK)
		return
	}
	normalized := normalizeStripeWebhook(ev, body)
	if err := s.persistBillingInvoice(r.Context(), string(webhookdedupe.ProviderStripe), acct, normalized.PlanID, normalized.Invoice); err != nil {
		s.log.Error("stripe webhook invoice persistence failed", "event_id", logsanitize.Field(ev.ID), "err", logsanitize.Field(err.Error()))
		api.WriteProblem(w, api.ErrCapacity("billing webhook temporarily unavailable"))
		return
	}
	// Issue #294: webhook replay dedupe. ev.ID is the Stripe
	// `event.id` (the delivery UUID). Consult the durable claim shared by all
	// apid replicas; a redelivery within the 5-minute TTL is
	// rejected with 200 (idempotent — Stripe stops retrying) and
	// the audit row webhook.replay_rejected is emitted. An empty event ID is
	// rejected because it cannot be replay-protected safely.
	//
	// The replay check runs AFTER the customer lookup so the audit
	// row carries the resolved account id as the subject (matching
	// the refund.processed precedent at spec §5.7 line 336).
	//
	if s.handleSubscriptionEndedOutbox(w, r, "stripe", normalized, acct) {
		return
	}
	if s.handleAccountRestoredOutbox(w, r, "stripe", normalized, acct) {
		return
	}
	if s.handlePaymentFailedOutbox(w, r, "stripe", normalized, acct) {
		return
	}
	if ev.ID == "" {
		api.WriteProblem(w, api.ErrValidation("stripe webhook event id is required"))
		return
	}
	claimed, err := s.claimWebhookDelivery(r.Context(), webhookdedupe.ProviderStripe, ev.ID)
	if err != nil {
		s.log.Error("stripe replay claim failed", "event_id", logsanitize.Field(ev.ID), "err", logsanitize.Field(err.Error()))
		api.WriteProblem(w, api.ErrCapacity("billing webhook replay protection unavailable"))
		return
	}
	if !claimed {
		acctID := acct.ID
		s.audit.Emit(r.Context(), "webhook.replay_rejected", &acctID, map[string]any{
			"provider":    webhookdedupe.ProviderStripe,
			"delivery_id": logsanitize.Field(ev.ID),
		})
		w.WriteHeader(http.StatusOK)
		return
	}
	// Map Stripe's event_type strings to the normalized billing.EventType
	// the dunning state machine dispatches on. The Paddle webhook (see
	// paddleWebhook) builds a billing.Event directly from the SDK's
	// VerifyWebhook return value, so both paths converge on
	// handleBillingEvent.
	if err := s.handleBillingEvent(r.Context(), normalized, acct); err != nil {
		s.log.Error("stripe webhook state application failed", "event_id", logsanitize.Field(ev.ID), "err", logsanitize.Field(err.Error()))
		s.releaseWebhookDelivery(r.Context(), webhookdedupe.ProviderStripe, ev.ID)
		api.WriteProblem(w, api.ErrCapacity("billing webhook temporarily unavailable"))
		return
	}
	w.WriteHeader(http.StatusOK)
}

func stripeExpandableID(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var id string
	if err := json.Unmarshal(raw, &id); err == nil {
		return id
	}
	var expanded struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &expanded); err == nil {
		return expanded.ID
	}
	return ""
}

func stripeUnixTime(value int64) time.Time {
	if value <= 0 {
		return time.Time{}
	}
	return time.Unix(value, 0).UTC()
}

func normalizedRefundStatus(status string) string {
	status = strings.ToLower(strings.TrimSpace(status))
	if status == "" {
		return "succeeded"
	}
	return status
}

func normalizeStripeWebhook(ev stripeWebhookEnvelope, raw []byte) billing.Event {
	obj := ev.Data.Object
	normalized := billing.Event{
		EventID:        ev.ID,
		Type:           mapStripeTypeToEventType(ev.Type),
		CustomerID:     obj.Customer,
		SubscriptionID: stripeExpandableID(obj.Subscription),
		PlanID:         stripeExpandableID(obj.Plan),
		Raw:            raw,
	}
	if strings.HasPrefix(ev.Type, "invoice.") && obj.ID != "" {
		amountPaid := obj.AmountPaid
		status := strings.ToLower(obj.Status)
		if ev.Type == "invoice.payment_succeeded" {
			status = "paid"
			if amountPaid <= 0 {
				amountPaid = obj.Total
			}
		}
		normalized.Invoice = &billing.InvoiceData{
			Details:           stripe.InvoiceDetailsFromWebhook(raw),
			ProviderInvoiceID: obj.ID,
			ProviderChargeID:  stripeExpandableID(obj.Charge),
			Number:            obj.Number,
			Status:            status,
			PeriodStart:       stripeUnixTime(obj.PeriodStart),
			PeriodEnd:         stripeUnixTime(obj.PeriodEnd),
			SubtotalCents:     obj.Subtotal,
			TaxCents:          stripe.InvoiceTaxCentsFromWebhook(raw, obj.Tax),
			TotalCents:        obj.Total,
			AmountPaidCents:   amountPaid,
			Currency:          strings.ToLower(obj.Currency),
			PDFAvailable:      obj.InvoicePDF != "",
		}
	}
	if ev.Type == "charge.refunded" && obj.ID != "" {
		normalized.ChargeID = obj.ID
		normalized.Currency = strings.ToLower(obj.Currency)
		if len(obj.Refunds.Data) > 0 {
			refund := obj.Refunds.Data[0]
			normalized.ProviderRefundID = refund.ID
			normalized.RefundStatus = strings.ToLower(refund.Status)
			normalized.AmountCents = refund.Amount
			if refund.Currency != "" {
				normalized.Currency = strings.ToLower(refund.Currency)
			}
		}
	}
	return normalized
}

// billingWebhookTolerance returns the configured replay-protection
// window for the active billing provider. PR-P4 introduced the
// operator knob (FAAS_PADDLE_WEBHOOK_TOLERANCE_SECONDS, default 300s);
// pre-PR-P4 the value was a literal 5*time.Minute at the call site.
// For Stripe the existing stripe.Config.ToleranceSeconds path is
// preserved; for Paddle the loader's BuildAPID closure calls
// SetWebhookTolerance after construction, and this helper queries
// the provider. On a non-Paddle deployment the helper returns the
// default (the only consumer — paddleWebhook — has already gated on
// the provider name before calling VerifyWebhook).
func (s *server) billingWebhookTolerance() time.Duration {
	if p, ok := s.billingProvider.(interface {
		WebhookTolerance() time.Duration
	}); ok {
		return p.WebhookTolerance()
	}
	return 5 * time.Minute
}

// paddleWebhook accepts signed Paddle events. Mirrors stripeWebhook
// (cmd/apid/handlers_ext.go:672) but the signature verify + JSON parse
// happen inside s.billingProvider.VerifyWebhook so apid never sees
// Paddle-shaped wire format. The dunning state machine is provider-
// neutral — handleBillingEvent is the shared dispatch.
//
// Returns 503 if FAAS_BILLING_PROVIDER != paddle (a misrouted POST from
// Paddle to a Stripe-only box should be visible in logs, not silently
// 200'd). Returns 400 on bad payload / bad signature. Unknown event
// types return 200 so Paddle stops retrying.
func (s *server) paddleWebhook(w http.ResponseWriter, r *http.Request) {
	if s.billingProvider == nil || providerName(s.billingProvider) != "paddle" {
		s.log.Error("paddle_webhook.no_provider",
			"provider", providerName(s.billingProvider),
			"err", "FAAS_BILLING_PROVIDER != paddle; refusing to process events")
		api.WriteProblem(w, api.NewProblem(http.StatusServiceUnavailable, api.CodeCapacity,
			"paddle webhook not configured",
			"FAAS_BILLING_PROVIDER != paddle; refusing to process events"))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, api.WebhookMaxBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad webhook", err.Error()))
		return
	}
	// The Paddle provider inspects the Paddle-Signature header inside
	// VerifyWebhook. Pass it as a one-entry map — the provider's
	// own keying is case-insensitive (paddle/provider.go:168-171
	// checks both casings).
	headers := map[string]string{
		"Paddle-Signature": r.Header.Get("Paddle-Signature"),
	}
	ev, err := s.billingProvider.VerifyWebhook(body, headers, s.billingWebhookTolerance())
	if err != nil {
		// PR-P4 — surface the verify failure to operators. Pre-PR-P4
		// the handler returned 400 with no log line, so an operator
		// debugging "wrong secret in the dashboard" had nothing to
		// grep for. The Counter is unlabelled — fleet-level signal,
		// not per-event detail (the per-event detail lives in the
		// audit row + the journal).
		s.log.Warn("paddle_webhook.verify_failed",
			"err", logsanitize.Field(err.Error()),
		)
		if s.ops != nil {
			s.ops.IncPaddleWebhookVerifyFailed()
		}
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation, "Bad signature", err.Error()))
		return
	}
	acct, err := s.lookupAccountByPaddleID(r.Context(), ev.CustomerID)
	if err != nil {
		// Keep known billing events retryable rather than silently dropping
		// an entitlement or invoice transition. Unknown no-op events are
		// acknowledged because there is no local side effect to recover.
		if ev.Type != billing.EventUnknown || ev.Invoice != nil {
			s.log.Warn("paddle_webhook.unknown_customer",
				"customer_id", ev.CustomerID,
				"event_type", ev.Type.Name(),
			)
			api.WriteProblem(w, api.ErrCapacity("billing webhook customer binding unavailable"))
			return
		}
		s.log.Info("paddle_webhook.unknown_customer_noop",
			"customer_id", ev.CustomerID,
			"event_type", ev.Type.Name(),
		)
		w.WriteHeader(http.StatusOK)
		return
	}
	if err := s.persistBillingInvoice(r.Context(), string(webhookdedupe.ProviderPaddle), acct, ev.PlanID, ev.Invoice); err != nil {
		s.log.Error("paddle webhook invoice persistence failed", "event_id", logsanitize.Field(ev.EventID), "err", err)
		api.WriteProblem(w, api.ErrCapacity("billing webhook temporarily unavailable"))
		return
	}
	// Issue #294: durable webhook replay claim. ev.EventID is the Paddle
	// `event_id` (the delivery UUID). Use the state-store claim rather than
	// the process-local helper so two apid instances cannot apply the same
	// delivery concurrently. Empty ev.EventID (older Paddle payloads) skips
	// the check — pre-#294 behaviour. Claim failures are retryable because
	// acknowledging without replay protection could duplicate money-related
	// audit/state side effects.
	if s.handleSubscriptionEndedOutbox(w, r, "paddle", ev, acct) {
		return
	}
	if s.handleAccountRestoredOutbox(w, r, "paddle", ev, acct) {
		return
	}
	if s.handlePaymentFailedOutbox(w, r, "paddle", ev, acct) {
		return
	}
	if ev.EventID != "" {
		now := time.Now().UTC()
		claimed, err := s.store.ClaimWebhookDelivery(
			r.Context(), webhookdedupe.ProviderPaddle, ev.EventID,
			now.Add(-webhookdedupe.TTL), now.Add(webhookdedupe.TTL),
		)
		if err != nil {
			s.log.Error("paddle webhook replay protection unavailable", "event_id", logsanitize.Field(ev.EventID), "err", err)
			api.WriteProblem(w, api.ErrCapacity("billing webhook temporarily unavailable"))
			return
		}
		if !claimed {
			acctID := acct.ID
			s.audit.Emit(r.Context(), "webhook.replay_rejected", &acctID, map[string]any{
				"provider":    webhookdedupe.ProviderPaddle,
				"delivery_id": logsanitize.Field(ev.EventID),
			})
			if s.ops != nil {
				s.ops.IncPaddleWebhookReplaySuppressed()
			}
			w.WriteHeader(http.StatusOK)
			return
		}
	}
	if err := s.handleBillingEvent(r.Context(), ev, acct); err != nil {
		s.log.Error("paddle webhook state application failed", "event_id", logsanitize.Field(ev.EventID), "err", err)
		if releaser, ok := s.store.(state.WebhookDeliveryReleaser); ok {
			if releaseErr := releaser.ReleaseWebhookDelivery(r.Context(), webhookdedupe.ProviderPaddle, ev.EventID); releaseErr != nil {
				s.log.Error("paddle webhook replay claim rollback failed", "event_id", logsanitize.Field(ev.EventID), "err", releaseErr)
			}
		}
		api.WriteProblem(w, api.ErrCapacity("billing webhook temporarily unavailable"))
		return
	}
	w.WriteHeader(http.StatusOK)
}

// handleBillingEvent is the provider-neutral dunning state machine.
// Stripe, Paddle, and Polar webhook handlers call it after their
// per-provider verification succeeds and the account is resolved. The four
// transitions (active / past_due / suspended / plan-change) and the
// associated dunning emails are the same for both providers — only
// the event source differs. Polar selects the async-mail variant so
// provider acknowledgement is not held up by the mail transport.
//
// ev.Type is the normalized billing.EventType. Stripe-shaped event
// strings ("invoice.payment_failed" etc.) are mapped to the normalized
// enum by the stripeWebhook handler before the call; Paddle's
// VerifyWebhook returns the normalized enum directly.
// persistBillingInvoice stores the provider-neutral invoice projection before
// a webhook delivery is claimed. Upserts make replay safe, while returning an
// error keeps provider delivery retryable when Postgres is unavailable.
func (s *server) persistBillingInvoice(ctx context.Context, provider string, acct state.Account, providerPlanID string, data *billing.InvoiceData) error {
	if data == nil || data.ProviderInvoiceID == "" {
		return nil
	}
	currency := data.Currency
	if currency == "" {
		currency = api.BillingCurrencyLower
	}
	plan := billingPlanFromProviderID(providerPlanID)
	if !plan.Valid() {
		plan = acct.Plan
	}
	return s.store.UpsertInvoice(ctx, state.Invoice{
		Details:           data.Details,
		AccountID:         acct.ID,
		Provider:          provider,
		ProviderInvoiceID: data.ProviderInvoiceID,
		ProviderChargeID:  data.ProviderChargeID,
		Number:            data.Number,
		Status:            data.Status,
		PeriodStart:       data.PeriodStart,
		PeriodEnd:         data.PeriodEnd,
		SubtotalCents:     data.SubtotalCents,
		TaxCents:          data.TaxCents,
		TotalCents:        data.TotalCents,
		AmountPaidCents:   data.AmountPaidCents,
		Plan:              plan,
		Currency:          currency,
		PDFAvailable:      data.PDFAvailable,
	})
}

func (s *server) handleBillingEvent(ctx context.Context, ev billing.Event, acct state.Account) error {
	return s.handleBillingEventWithOptions(ctx, ev, acct, false)
}

// handlePolarBillingEvent applies the same entitlement state machine as the
// legacy provider paths, but keeps best-effort email delivery off Polar's
// webhook acknowledgement path. Polar retries slow deliveries, so the
// provider-facing handler must finish after durable state has been written,
// not after an SMTP/API call completes.
func (s *server) handlePolarBillingEvent(ctx context.Context, ev billing.Event, acct state.Account) error {
	return s.handleBillingEventWithOptions(ctx, ev, acct, true)
}

// sendBillingTransitionMail keeps delivery errors observable without making
// them part of the billing state transition. Polar callers set async=true so
// a slow mail transport cannot consume the webhook provider's acknowledgement
// budget. Legacy callers stay synchronous for compatibility with their
// existing delivery semantics and tests.
//
//nolint:contextcheck // Polar mail deliberately outlives the acknowledged webhook request.
func (s *server) sendBillingTransitionMail(ctx context.Context, acct state.Account, subject, body string, async bool, operation string) {
	if s.mailer == nil {
		return
	}
	send := func(mailCtx context.Context) {
		if err := s.mailer.Send(mailCtx, Message{
			To: []string{acct.Email}, Subject: subject, TextBody: body,
		}); err != nil {
			s.log.Warn("apid: billing transition mail",
				"operation", operation, "account", acct.ID, "err", err)
		}
	}
	if !async {
		send(ctx)
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	mailCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	go func() {
		defer cancel()
		send(mailCtx)
	}()
}

func (s *server) handleBillingEventWithOptions(ctx context.Context, ev billing.Event, acct state.Account, asyncBillingMail bool) error {
	switch ev.Type {
	case billing.EventSubscriptionCreated:
		// The shared column retains its historical Stripe name, but for
		// Polar it stores the subscription UUID that cancel-at-period-end
		// and future provider operations use.
		if ev.SubscriptionID != "" {
			if err := s.stampActiveBillingSubscription(ctx, acct, ev.SubscriptionID); err != nil {
				return fmt.Errorf("store subscription id: %w", err)
			}
		}
		if plan := billingPlanFromProviderID(ev.PlanID); plan != "" {
			if err := s.setAccountPlan(ctx, acct, plan); err != nil {
				return fmt.Errorf("store plan: %w", err)
			}
		}
		// MFA is explicitly opt-in. Billing events must never change
		// an account's MFA policy or force an enrolled-session prompt.
	case billing.EventSubscriptionCanceled:
		// Spec §4.7 / §10: a cancelled subscription downgrades to Free
		// at period end. See applySubscriptionEnded
		// (billing_subscription_end.go) for the stale-event guard and
		// the dunning-status contract.
		if err := s.applySubscriptionEnded(ctx, ev, acct, asyncBillingMail); err != nil {
			return err
		}
	case billing.EventPaymentFailed:
		// Apps keep serving; deploys are blocked by admitAccountDeploy
		// and the githubd bridge (Account.MayDeploy). 7-day dunning timer
		// (M7 dunning state machine) lives in pkg/meter.Dunning.
		//
		// We route through MarkDunningStep(active → past_due) instead
		// of the unconditional UpdateAccountStatus we used to call, so
		// past_due_at is stamped on the webhook event itself (not on
		// the dunning timer's first-observation backfill, which could
		// be up to one DunningInterval later — spec §4.7). The
		// compare-and-flip guard rejects rows already in past_due
		// (provider redelivery) and rows in suspended/deleted_pending
		// (no business flipping state backwards), both of which we
		// swallow as no-ops.
		if acct.MovedToFreeForNonpayment() {
			// Already moved to Free for this unpaid balance (R9-1): the
			// old subscription's retries must not restart the ladder.
			return nil
		}
		if err := s.store.MarkDunningStep(ctx, acct.ID, state.AccountActive, state.AccountPastDue); err != nil {
			if errors.Is(err, state.ErrNotFound) {
				s.log.Debug("apid: payment_failed on already-advanced account",
					"account", acct.ID, "from_status", acct.Status)
			} else {
				s.log.Warn("apid: payment_failed MarkDunningStep", "account", acct.ID, "err", err)
				return fmt.Errorf("mark payment failed: %w", err)
			}
		} else {
			// First delivery — the CAS flip succeeded and past_due_at
			// was stamped. Send the entry-point email per spec §171
			// "All transitions emailed". Provider redelivery is
			// naturally silent here: MarkDunningStep returns
			// ErrNotFound on a second delivery (status already
			// past_due), which routes through the if branch above
			// and skips the mail.
			subject, body := mail.PaymentFailedBody(acct.Email, time.Now().UTC())
			s.sendBillingTransitionMail(ctx, acct, subject, body, asyncBillingMail, "payment_failed")
		}
	case billing.EventSubscriptionPastDue:
		// PR-P3: Paddle's `subscription.past_due` event lands here.
		// Stripe's path uses EventPaymentFailed (the
		// invoice.payment_failed webhook) for the same logical
		// transition; Paddle separates "payment failed" (the per-
		// charge transaction.failed) from "subscription is now in
		// past_due state" (the subscription-level ping). Both
		// flip active → past_due via the same CAS, so a Paddle
		// subscription.past_due arriving AFTER a Stripe
		// invoice.payment_failed on the same account collapses
		// safely (the second MarkDunningStep returns ErrNotFound
		// because status is already past_due).
		//
		// No email here: the past_due transition email is fired
		// exactly once on the first delivery (EventPaymentFailed
		// or this branch, whichever lands first). Emitting twice
		// would double-mail customers.
		if acct.MovedToFreeForNonpayment() {
			return nil // already on Free for this unpaid balance (R9-1)
		}
		if err := s.store.MarkDunningStep(ctx, acct.ID, state.AccountActive, state.AccountPastDue); err != nil {
			if errors.Is(err, state.ErrNotFound) {
				s.log.Debug("apid: subscription_past_due on already-advanced account",
					"account", acct.ID, "from_status", acct.Status)
			} else {
				s.log.Warn("apid: subscription_past_due MarkDunningStep",
					"account", acct.ID, "err", err)
				return fmt.Errorf("mark subscription past due: %w", err)
			}
		}
	case billing.EventPaymentSucceeded:
		return s.handleSuccessfulPayment(ctx, ev, acct, asyncBillingMail, providerName(s.billingProvider), s.accountRestoredRequested() && !orgBillingSubject(acct))
	case billing.EventSubscriptionUpdated:
		if acct.MovedToFreeForNonpayment() && ev.SubscriptionID == acct.StripeSubscriptionItem {
			// On Free for non-payment (R9-1): an update to the unpaid
			// subscription does not re-bind its paid plan; its payment
			// (EventPaymentSucceeded) restores the account.
			return nil
		}
		if ev.SubscriptionID != "" {
			if err := s.stampActiveBillingSubscription(ctx, acct, ev.SubscriptionID); err != nil {
				return fmt.Errorf("store updated subscription id: %w", err)
			}
		}
		if plan := billingPlanFromProviderID(ev.PlanID); plan != "" {
			if err := s.setAccountPlan(ctx, acct, plan); err != nil {
				return fmt.Errorf("store updated plan: %w", err)
			}
		}
	case billing.EventRefundProcessed:
		// Issue #279: a refund was issued against one of the account's
		// charges. The operator-initiated path runs through Provider.Refund
		// (POST /v1/admin/accounts/{id}/refunds), not this webhook — the
		// webhook is the asynchronous confirmation that the provider accepted
		// the refund. We emit an audit row so an operator can correlate the
		// audit log with the provider dashboard.
		//
		// Idempotent: a redelivered refund event hits the same
		// case and emits another audit row; auditors expect this
		// (it's a real "event happened" — the second delivery is a
		// different event in time). The dedupe happens upstream
		// (the ingress dedupe has provider-specific retry semantics).
		invoiceKnown := true
		if ev.ProviderRefundID != "" && ev.ChargeID != "" && ev.AmountCents > 0 {
			provider := providerName(s.billingProvider)
			inv, err := s.store.GetInvoiceByProviderID(ctx, acct.ID, provider, ev.ChargeID)
			switch {
			case errors.Is(err, state.ErrNotFound):
				// A refund for an order apid never projected is recorded in
				// the audit log and acknowledged: failing it would have the
				// provider retry it forever, and Polar disables an endpoint
				// after repeated failures (ADR-20261101143527).
				invoiceKnown = false
				s.log.Warn("apid: refund for an unknown invoice", "account", acct.ID,
					"charge_id", logsanitize.Field(ev.ChargeID), "provider_refund_id", logsanitize.Field(ev.ProviderRefundID))
			case err != nil:
				return fmt.Errorf("load refunded invoice: %w", err)
			default:
				if err := s.store.RecordInvoiceRefund(ctx, state.InvoiceRefund{
					InvoiceID:        inv.ID,
					ProviderRefundID: ev.ProviderRefundID,
					IdempotencyKey:   "webhook-" + ev.ProviderRefundID,
					AmountCents:      ev.AmountCents,
					Source:           "webhook",
					Status:           normalizedRefundStatus(ev.RefundStatus),
				}); err != nil {
					return fmt.Errorf("record refund webhook: %w", err)
				}
			}
		}
		s.audit.Emit(ctx, "refund.processed", &acct.ID, map[string]any{
			"actor":              acct.ID,
			"actor_email":        acct.Email,
			"provider_refund_id": ev.ProviderRefundID,
			"charge_id":          ev.ChargeID,
			"amount_cents":       ev.AmountCents,
			"currency":           ev.Currency,
			"invoice_known":      invoiceKnown,
		})
	}
	return nil
}

// billingPlanFromProviderID accepts canonical plan values from providers
// such as Polar and provider-shaped price handles emitted by legacy
// Stripe/Paddle events. Unknown handles are ignored rather than written into
// state.account.plan as an invalid plan.
func billingPlanFromProviderID(id string) api.Plan {
	value := strings.ToLower(strings.TrimSpace(id))
	if value == "" {
		return ""
	}
	if plan := api.Plan(value); plan.Valid() {
		return plan
	}
	for _, token := range strings.FieldsFunc(value, func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		for _, plan := range []api.Plan{api.PlanHobby, api.PlanPro, api.PlanScale} {
			if token == string(plan) {
				return plan
			}
		}
	}
	return ""
}

// mapStripeTypeToEventType translates Stripe's `type` strings into the
// normalized billing.EventType. Kept here (not in pkg/billing/stripe)
// because the mapping is apid's dunning-state-machine concern, not a
// provider-internal mapping. The Paddle path's pkg/billing/paddle
// already returns the normalized enum from its VerifyWebhook.
//
// Unknown types return EventUnknown so handleBillingEvent falls
// through to a 200 no-op (providers expect 2xx for everything they
// didn't recognize so they don't retry forever).
func mapStripeTypeToEventType(t string) billing.EventType {
	switch t {
	case "customer.subscription.created":
		return billing.EventSubscriptionCreated
	case "customer.subscription.updated":
		return billing.EventSubscriptionUpdated
	case "customer.subscription.deleted":
		return billing.EventSubscriptionCanceled
	case "customer.subscription.past_due":
		return billing.EventSubscriptionPastDue
	case "invoice.payment_failed":
		return billing.EventPaymentFailed
	case "invoice.payment_succeeded":
		return billing.EventPaymentSucceeded
	case "charge.refunded":
		return billing.EventRefundProcessed
	default:
		return billing.EventUnknown
	}
}

// lookupAccountByStripeID is a thin wrapper around
// state.Store.AccountByProviderCustomerID. The reverse index lives on the
// Store so the webhook stays O(1) regardless of account count (MemStore
// uses a map; PgStore uses a unique index).
func (s *server) lookupAccountByStripeID(ctx context.Context, stripeID string) (state.Account, error) {
	return s.lookupBillingAccount(ctx, "stripe", stripeID)
}

// lookupAccountByPaddleID is the Paddle counterpart to
// lookupAccountByStripeID. The accounts.provider_customer_id column is
// reused (ADR-025 — column rename is a separate migration PR), so the
// underlying store method is a 1-line pass-through; the dedicated
// helper name keeps the Paddle call sites self-documenting.
func (s *server) lookupAccountByPaddleID(ctx context.Context, paddleID string) (state.Account, error) {
	return s.lookupBillingAccount(ctx, "paddle", paddleID)
}

// --- response helpers ------------------------------------------------------

// deploymentDecorations are the per-deployment reads a deployment response
// carries: the worker drain summary (live and terminal deployments) and the
// MCP task promotion hold (deployments still on their way to live).
type deploymentDecorations struct {
	drain *state.DeploymentWorkerDrainStatus
	hold  *state.MCPTaskPromotionHold
}

// drainDecorated reports whether d's response carries a worker drain summary.
// Live worker deployments can also drain during scale-in. The audit summary
// survives instance deletion and scheduler restarts.
func drainDecorated(d state.Deployment) bool {
	return d.Status == state.DeployLive || d.Status.IsTerminal()
}

// readDeploymentDecorations reads one deployment's decorations; a failed read
// leaves its decoration out.
func (s *server) readDeploymentDecorations(parent context.Context, d state.Deployment) deploymentDecorations {
	var out deploymentDecorations
	if s.store == nil {
		return out
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	if drainDecorated(d) {
		drain, err := s.store.DeploymentWorkerDrainStatus(ctx, d.ID)
		if err != nil {
			s.log.Warn("load worker drain status", "deployment_id", d.ID, "err", err)
		}
		out.drain = drain
		return out
	}
	hold, err := s.store.MCPTaskPromotionHold(ctx, d.ID)
	if err != nil {
		s.log.Warn("load MCP task promotion hold", "deployment_id", d.ID, "err", err)
	}
	out.hold = hold
	return out
}

// readDeploymentListDecorations reads a list's decorations in one query of
// each kind instead of one per row (up to 200 round trips for a full page).
// ok is false when the store has no batch reads; callers then decorate row
// by row.
func (s *server) readDeploymentListDecorations(parent context.Context, rows []state.Deployment) (map[string]deploymentDecorations, bool) {
	reader, ok := s.store.(state.DeploymentListDecorationReader)
	if !ok {
		return nil, false
	}
	var drainIDs, holdIDs []string
	for _, d := range rows {
		if drainDecorated(d) {
			drainIDs = append(drainIDs, d.ID)
		} else {
			holdIDs = append(holdIDs, d.ID)
		}
	}
	ctx, cancel := context.WithTimeout(parent, 2*time.Second)
	defer cancel()
	var (
		drains            map[string]*state.DeploymentWorkerDrainStatus
		holds             map[string]*state.MCPTaskPromotionHold
		drainErr, holdErr error
		wg                sync.WaitGroup
	)
	if len(drainIDs) > 0 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			drains, drainErr = reader.DeploymentWorkerDrainStatuses(ctx, drainIDs)
		}()
	}
	if len(holdIDs) > 0 {
		holds, holdErr = reader.MCPTaskPromotionHolds(ctx, holdIDs)
	}
	wg.Wait()
	if drainErr != nil {
		s.log.Warn("load worker drain statuses", "deployments", len(drainIDs), "err", drainErr)
	}
	if holdErr != nil {
		s.log.Warn("load MCP task promotion holds", "deployments", len(holdIDs), "err", holdErr)
	}
	out := make(map[string]deploymentDecorations, len(rows))
	for _, d := range rows {
		out[d.ID] = deploymentDecorations{drain: drains[d.ID], hold: holds[d.ID]}
	}
	return out, true
}

// deploymentResponses renders a deployment list, reading its decorations in
// batch when the store can.
func (s *server) deploymentResponses(ctx context.Context, rows []state.Deployment, appFor func(state.Deployment) state.App) []api.DeploymentResponse {
	out := make([]api.DeploymentResponse, 0, len(rows))
	decorations, batched := s.readDeploymentListDecorations(ctx, rows)
	for _, d := range rows {
		if batched {
			out = append(out, s.decoratedDeploymentResponse(ctx, d, appFor(d), decorations[d.ID]))
			continue
		}
		out = append(out, s.deploymentResponse(ctx, d, appFor(d)))
	}
	return out
}

func (s *server) deploymentResponse(parent context.Context, d state.Deployment, app state.App) api.DeploymentResponse {
	return s.decoratedDeploymentResponse(parent, d, app, s.readDeploymentDecorations(parent, d))
}

func (s *server) decoratedDeploymentResponse(parent context.Context, d state.Deployment, app state.App, decorations deploymentDecorations) api.DeploymentResponse {
	var workerDrain *api.DeploymentWorkerDrainStatus
	if drain := decorations.drain; drain != nil {
		workerDrain = &api.DeploymentWorkerDrainStatus{Active: drain.Active, Completed: drain.Completed, TimedOut: drain.TimedOut, Failed: drain.Failed, Overdue: drain.Overdue, Deadline: drain.Deadline}
	}
	var promotionHold *api.DeploymentPromotionHold
	if hold := decorations.hold; hold != nil {
		promotionHold = &api.DeploymentPromotionHold{Code: api.CodeMCPTaskCompatibilityGate, Detail: hold.Detail, ObservedAt: hold.ObservedAt,
			HeldAt: hold.HeldAt, RecoveryAttempts: hold.RecoveryAttempts, NextRetryAt: hold.NextRetryAt, RecoveryInProgress: hold.RecoveryInProgress,
			LastRecoveryOutcome: hold.LastRecoveryOutcome, LastRecoveryAt: hold.LastRecoveryAt, LastRecoveryErrorCode: hold.LastRecoveryErrorCode}
	}
	// Issue #460 / ADR-053: echo the override_* columns on the
	// response. Env values are NEVER echoed (override_env_keys
	// carries only the key set). Env-secret refs ARE echoed
	// verbatim because "secret:NAME" is non-secret by design — the
	// customer needs to see which secret they bound to which env
	// var to debug a misconfigured deploy.
	hasOverrides := len(d.OverrideEntrypoint) > 0 ||
		len(d.OverrideCmd) > 0 ||
		len(d.OverrideEnv) > 0 ||
		len(d.OverrideEnvSecrets) > 0 ||
		d.OverridePort != 0 ||
		len(d.OverrideHealthcheck) > 0 ||
		len(d.OverrideReadinessProbe) > 0 ||
		len(d.OverrideMainDependsOn) > 0
	resp := api.DeploymentResponse{
		StartupProbeFailure: deploymentStartupProbeFailure(d),

		StagedReview:      d.StagedReview,
		PromotionHold:     promotionHold,
		WorkerDrain:       workerDrain,
		StageState:        append(json.RawMessage(nil), d.StageState...),
		ID:                d.ID,
		AppID:             d.AppID,
		Revision:          d.Revision, // ADR-198 — the `v42` handle.
		BuildID:           d.BuildID,
		ImageDigest:       d.ImageDigest,
		Kind:              string(d.Kind),
		Status:            string(d.Status),
		Error:             d.Error,
		ErrorCode:         d.ErrorCode,
		ErrorHint:         d.ErrorHint,
		ErrorWhy:          d.ErrorWhy,
		ErrorFix:          d.ErrorFix,
		ErrorRelevantLogs: d.ErrorRelevantLogs,
		CreatedAt:         d.CreatedAt.UTC().Format(time.RFC3339),
		SourceURL:         d.SourceURL,
		CommitSHA:         d.CommitSHA,
		SourceRoot:        d.SourceRoot,
		SourceSHA256:      d.SourceSHA256,
		HasOverrides:      hasOverrides,
		MinInstances:      d.MinInstances,
		// Issue #556 PR-A: traffic_percent echoes the per-deployment
		// split weight. Σ over live rows for the app is 100 by
		// construction (CreateDeployment zeros the prior row in the
		// same tx; UpdateDeploymentTraffic zeros siblings in its
		// tx). For the single-live-deployment case (the most common
		// shape today), Σ = 100 is trivially this one field.
		TrafficPercent: d.TrafficPercent,
		// ADR-091 / PR-D: per-deployment env scope echo. Always
		// written — even when scope == "default" — so dashboards
		// can branch on the literal value rather than treating
		// absent == "default" (the migration backfills the
		// column on every pre-PR-D deployment, so the field is
		// never empty in practice).
		Scope:                  d.Scope,
		DisableStartupCPUBoost: d.DisableStartupCPUBoost,
		// Issue #606 / SAFE-RELEASES-E.1: structured deployer
		// attribution. Mirrored verbatim from state.Deployment
		// — the four fields are server-stamped at handler entry
		// (cmd/apid/handlers.go::createDeployment, deploy_inputs.go,
		// handlers_source_ref.go, handlers_source_tarball.go, and
		// githubd_bridge.go) and stored via the migrations/00305
		// column set. The DTO json tags use `omitempty` so
		// pre-#606 rows render bit-identical JSON to the wire.
		DeployedByUserID: d.DeployedByUserID,
		DeployedVia:      d.DeployedVia,
		DeployedFromIP:   d.DeployedFromIP,
		PusherLogin:      d.PusherLogin,
		// Issue #977 / ADR-116: annotation echo. The four
		// columns stamped at create time are echoed verbatim so
		// the dashboard, CLI history, and SDK consumers can
		// render the annotation without an audit round-trip.
		// omitempty on each field keeps pre-feature rows
		// byte-identical to the pre-PR wire shape.
		Reason:     d.Reason,
		Tag:        d.Tag,
		DeployedBy: d.DeployedBy,
		PRNumber:   d.PRNumber,
		// Issue #976 / ADR-122 / SAFE-RELEASES-A: canary ladder echo.
		CanaryPreset:        d.CanaryPreset,
		CanaryStep:          d.CanaryStep,
		CanaryTotalSteps:    d.CanaryTotalSteps,
		CanaryStepStartedAt: d.CanaryStepStartedAt,
		CanaryAudience:      release.AudienceView(d),
		// Issue #976 / ADR-122 / SAFE-RELEASES-F: rollout state machine echo.
		RolloutState:         state.NormalizeRolloutState(d.RolloutState),
		RolloutStartedAt:     d.RolloutStartedAt,
		RolloutCompletedAt:   d.RolloutCompletedAt,
		PromotedAt:           d.PromotedAt,
		RolloutAbortedAt:     d.RolloutAbortedAt,
		RolloutAbortedReason: d.RolloutAbortedReason,
		RolloutDecision:      release.DecodeDecision(d.RolloutDecision),
		APIHostingReceipt:    deploymentHostingReceipt(d),
	}
	if d.ServiceRolloutHandoff.Action != "" {
		h := d.ServiceRolloutHandoff
		resp.ServiceRolloutHandoff = &api.ServiceRolloutHandoffResponse{
			BindingsCheck:           h.BindingsCheck,
			Action:                  h.Action,
			Phase:                   h.Phase,
			PredecessorDeploymentID: h.PredecessorDeploymentID,
			Generation:              h.Generation,
			ExpectedGateways:        append([]string(nil), h.ExpectedGateways...),
			AcknowledgedGateways:    append([]string(nil), h.AcknowledgedGateways...),
			MissingGateways:         append([]string(nil), h.MissingGateways...),
			RetryCount:              h.RetryCount,
			LastError:               h.LastError,
			Reason:                  h.Reason,
			StartedAt:               h.StartedAt,
			UpdatedAt:               h.UpdatedAt,
			AcknowledgedAt:          h.AcknowledgedAt,
			CompletedAt:             h.CompletedAt,
		}
	}
	if len(d.OverrideEntrypoint) > 0 {
		resp.OverrideEntrypoint = d.OverrideEntrypoint
	}
	if len(d.OverrideCmd) > 0 {
		resp.OverrideCmd = d.OverrideCmd
	}
	resp.ScheduledRelease = s.deploymentScheduleView(parent, d, app)
	resp.HeldChange = s.heldChangeView(parent, d, app)
	if len(d.OverrideEnv) > 0 {
		// Decode the jsonb map to surface the KEYS only. Values are
		// never echoed (ADR-053 §Decision 4). Stable order: sorted
		// alphabetically so two deploys with the same key set hash
		// to the same JSON body.
		var env map[string]string
		if err := json.Unmarshal(d.OverrideEnv, &env); err == nil {
			keys := make([]string, 0, len(env))
			for k := range env {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			resp.OverrideEnvKeys = keys
		}
	}
	if len(d.OverrideEnvSecrets) > 0 {
		// Decode the jsonb map to surface keys + refs. Refs are
		// non-secret; both keys and refs are safe to echo.
		var refs map[string]string
		if err := json.Unmarshal(d.OverrideEnvSecrets, &refs); err == nil {
			keys := make([]string, 0, len(refs))
			for k := range refs {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			resp.OverrideEnvSecretKeys = keys
			resp.OverrideEnvSecretRefs = refs
		}
	}
	if d.OverridePort != 0 {
		resp.OverridePort = d.OverridePort
	}
	if len(d.OverrideHealthcheck) > 0 {
		var hc api.DeploymentHealthcheck
		if err := json.Unmarshal(d.OverrideHealthcheck, &hc); err == nil {
			resp.OverrideHealthcheck = &hc
		}
	}
	if len(d.OverrideReadinessProbe) > 0 {
		var rp api.DeploymentReadinessProbe
		if err := json.Unmarshal(d.OverrideReadinessProbe, &rp); err == nil {
			resp.OverrideReadinessProbe = &rp
		}
	}
	if len(d.OverrideMainDependsOn) > 0 {
		var dependencies []api.WorkloadDependency
		if err := json.Unmarshal(d.OverrideMainDependsOn, &dependencies); err == nil {
			resp.OverrideMainDependsOn = dependencies
		}
	}
	// Liveness probe override (issue #554 / ADR-078). The
	// per-deployment override; cmd/vmmd's liveness_recv goroutine
	// picks this up at every BringUp via the resolved struct
	// (cmd/vmmd/liveness_recv.go::livenessProbeConfig).
	if len(d.OverrideLivenessProbe) > 0 {
		var lp api.DeploymentLivenessProbe
		if err := json.Unmarshal(d.OverrideLivenessProbe, &lp); err == nil {
			resp.OverrideLivenessProbe = &lp
		}
	}
	// Per-deploy grype scan (issue #464 / ADR-075 / PR-3).
	// Populate DeploymentResponse.Scan from the typed payload
	// written by imaged's deploy-complete hook (PR-3 commit 2).
	// The handler-side conversion from the on-disk jsonb shape
	// (state.Deployment.ScanResult []byte) into the wire DTO
	// (api.ScanResult) happens via s.scanResponse so this
	// handler and the /scan drill-down route (PR-4) emit
	// IDENTICAL typed payloads for a given row. The single
	// source of truth lives in cmd/apid/handlers_scan.go.
	//
	// scanResponse returns nil when the row has no scan_status
	// (mid-pipeline / pre-#464 row); the Scan field's omitempty
	// tag then drops the field from the wire response. The
	// dashboard renders "scan pending" on the absence.
	resp.Scan = s.scanResponse(d)
	// PR-A: per-deploy secret-scan audit row. Mirrors the
	// Scan field above — same single-source-of-truth pattern
	// (s.secretScanResponse is also used by
	// /v1/deployments/{id}/secret-scan). The handler-side
	// conversion from the on-disk jsonb shape
	// (state.Deployment.SecretFindings []byte) into the wire
	// DTO (api.SecretScanResult) happens here so this
	// endpoint and the /secret-scan drill-down route emit
	// IDENTICAL typed payloads for a given row.
	//
	// Returns nil when the row has SecretScannedAt == nil
	// (mid-pipeline / pre-PR-A row); the SecretScan field's
	// omitempty tag then drops the field from the wire
	// response. The dashboard renders "secret scan pending"
	// on the absence. A present-but-clean row has
	// SecretScan != nil with Findings = [].
	resp.SecretScan = s.secretScanResponse(d)
	// Issue #554 / ADR-079 follow-up (AC #3 wire): surface the
	// per-deployment parked_reason + parked_at columns from
	// migration 00157. omitempty on the DTO handles the "never
	// parked" branch — the field is absent on the wire for the
	// vast majority of deployments. The closed-set vocabulary
	// is enforced at the schema layer.
	resp.ParkedReason = d.ParkedReason
	resp.ParkedAt = d.ParkedAt
	// Issue #961 / Mega-A PR-2: surface the effective build plan from the
	// profile captured at enqueue time. The persisted profile is tied to the
	// exact source archive and remains available after the spool is cleaned up;
	// old rows without it retain the lazy marker-detection fallback.
	if d.SourcePath != "" || len(d.InferredProfile) > 0 {
		bp := &api.BuildPlan{
			Class:        string(app.Type),
			Runtime:      app.Runtime,
			Handler:      d.Handler,
			SourceSHA256: d.SourceSHA256,
		}
		var profile frameworkprofile.Profile
		profileLoaded := len(d.InferredProfile) > 0 && json.Unmarshal(d.InferredProfile, &profile) == nil && profile.Version != ""
		if profileLoaded {
			bp.Framework = buildPlanFramework(profile.Framework)
			bp.Version = profile.FrameworkVer
			bp.Entrypoint = frameworkprofile.DeployedStartCommand(profile)
			bp.Port = profile.Port
			bp.HealthPath = profile.HealthPath
			bp.ConfigFile = profile.ConfigFile
		}
		if !profileLoaded && d.SourcePath != "" {
			// Pre-profile deployments may still have a spool available. Keep
			// the existing compatibility behavior for those rows.
			fw, ver := getCachedBuildPlanAtRoot(d.SourcePath, d.SourceRoot)
			bp.Framework = string(fw)
			bp.Version = ver
		}
		if bp.Framework == "" {
			bp.Framework = "unknown"
		}
		if len(d.OverrideEntrypoint) > 0 {
			bp.Entrypoint = d.OverrideEntrypoint[0]
		}
		if d.OverridePort != 0 {
			bp.Port = d.OverridePort
		}
		resp.BuildPlan = bp
	}
	if len(d.Workflows) > 0 && string(d.Workflows) != "null" {
		_ = json.Unmarshal(d.Workflows, &resp.Workflows)
	}
	if len(d.Sidecars) > 0 && string(d.Sidecars) != "null" {
		// Environment values are sealed and never echoed; the summary
		// carries only identity, image, port and size.
		var companions api.Sidecars
		if json.Unmarshal(d.Sidecars, &companions) == nil {
			resp.Companions = companions.Summaries()
		}
	}
	return resp
}

// deploymentResponseWithBuild enriches the detail endpoint with the
// builderd-owned cache decision. Keeping the lookup here avoids an N+1 query
// on list surfaces while making GET /v1/deployments/{id} self-contained.
func (s *server) deploymentResponseWithBuild(ctx context.Context, d state.Deployment, app state.App) api.DeploymentResponse {
	resp := s.deploymentResponse(ctx, d, app)
	resp.DurableEntityValidator = s.durable.DeploymentValidatorInfo(ctx, d, app)
	if d.BuildID == "" {
		return resp
	}
	build, err := s.store.BuildByID(ctx, d.BuildID)
	if err != nil {
		return resp
	}
	resp.BuildCacheStatus = build.CacheStatus
	resp.CacheKeySHA256 = build.CacheKeySHA256
	return resp
}

// buildPlanFramework keeps the long-lived BuildPlan wire enum coarse while
// receipts retain the more specific framework-profile value (express, hono,
// fastapi, and so on). This preserves compatibility for clients that already
// branch on node/python/go/docker.
func buildPlanFramework(framework string) string {
	switch strings.ToLower(strings.TrimSpace(framework)) {
	case "node", "express", "hono", "fastify", "nestjs":
		return "node"
	case "python", "fastapi", "flask", "django":
		return "python"
	case "go", "gin", "go-net-http":
		return "go"
	case "docker", "oci":
		return "docker"
	default:
		return "unknown"
	}
}

// buildProvenanceResponse renders a state.BuildProvenance as the
// public DTO (ADR-038). Field-by-field mirror; timestamps render
// as RFC3339 UTC strings. Empty strings (cache-hit builds today;
// pre-Phase-3 builds once Phase 3 ships) pass through as-is so the
// customer can branch on <field> != "".
func (s *server) buildProvenanceResponse(p state.BuildProvenance) api.BuildProvenanceResponse {
	return api.BuildProvenanceResponse{
		ID:             p.ID,
		BuildID:        p.BuildID,
		BuildkitVer:    p.BuildkitVer,
		RailpackVer:    p.RailpackVer,
		BaseDigest:     p.BaseDigest,
		SourceSHA256:   p.SourceSHA256,
		SourceURL:      p.SourceURL,
		CommitSHA:      p.CommitSHA,
		Plan:           p.Plan,
		RunnerDigest:   p.RunnerDigest,
		BuilderNodeID:  p.BuilderNodeID,
		StartedAt:      p.StartedAt.UTC().Format(time.RFC3339),
		FinishedAt:     p.FinishedAt.UTC().Format(time.RFC3339),
		SBOMStorageKey: p.SBOMStorageKey,
		FrameworkVer:   p.FrameworkVer,
	}
}

// buildResponse projects a state.Build into the wire BuildResponse
// (DEPLOY-PROV-6 / ADR-089, issue #741). state.Build is the
// in-memory shape (string IDs, plain time.Time) — the sqlc
// pgtype.Timestamptz values are translated to time.Time by the
// store layer. We treat the zero time as "unset" (queued builds
// have no started_at; running builds have no finished_at) and
// rely on the omitempty tags on BuildResponse so the JSON stays
// minimal.
//
// duration_seconds is server-computed from StartedAt to either FinishedAt or
// CancelledAt. A cancelled queued build exposes cancelled_at but omits the
// duration because it never started.
func (s *server) buildResponse(b state.Build) api.BuildResponse {
	out := api.BuildResponse{
		ID:           b.ID,
		DeploymentID: b.DeploymentID,
		Kind:         string(b.Kind),
		SourceBytes:  b.SourceBytes,
		Status:       string(b.Status),
	}
	if b.FailureClass != "" {
		out.FailureClass = string(b.FailureClass)
	}
	if !b.StartedAt.IsZero() {
		out.StartedAt = b.StartedAt.UTC().Format(time.RFC3339)
	}
	if !b.FinishedAt.IsZero() {
		out.FinishedAt = b.FinishedAt.UTC().Format(time.RFC3339)
	}
	terminalAt := b.FinishedAt
	if b.CancelledAt != nil {
		terminalAt = *b.CancelledAt
		out.CancelledAt = b.CancelledAt.UTC().Format(time.RFC3339)
	}
	if !b.StartedAt.IsZero() && !terminalAt.IsZero() {
		out.DurationSeconds = int(terminalAt.Sub(b.StartedAt).Seconds())
	}
	if b.CacheStatus != "" {
		out.CacheStatus = b.CacheStatus
	}
	if b.CacheKeySHA256 != "" {
		out.CacheKeySHA256 = b.CacheKeySHA256
	}
	out.EnqueuedAt = b.EnqueuedAt.UTC().Format(time.RFC3339)
	return out
}

// instanceResponse projects a state.Instance into the wire
// InstanceResponse. The minInstancesTarget parameter carries the
// parent app's effective min_instances (issue #557 / ADR-071) so
// dashboards can verify the proactive floor is being met on a
// per-instance basis. Zero is omitted via the JSON `omitempty`
// contract — customers who never opted in see no field.
func instanceResponse(ins state.Instance, minInstancesTarget int) api.InstanceResponse {
	r := api.InstanceResponse{
		ID:                 ins.ID,
		AppID:              ins.AppID,
		DeploymentID:       ins.DeploymentID,
		State:              ins.State,
		HostIP:             ins.HostIP,
		RAMMB:              ins.RAMMB,
		WakeID:             ins.WakeID,
		MinInstancesTarget: minInstancesTarget,
	}
	if !ins.StartedAt.IsZero() {
		r.StartedAt = ins.StartedAt.UTC().Format(time.RFC3339)
	}
	if !ins.LastRequestAt.IsZero() {
		r.LastRequestAt = ins.LastRequestAt.UTC().Format(time.RFC3339)
	}
	if !ins.ParkedAt.IsZero() {
		r.ParkedAt = ins.ParkedAt.UTC().Format(time.RFC3339)
	}
	return r
}

func domainResponse(d state.CustomDomain) api.CustomDomainResponse {
	status := d.CertStatus
	if status == "" {
		status = state.CustomDomainCertPending
	}
	r := api.CustomDomainResponse{
		Domain:         d.Domain,
		AppID:          d.AppID,
		ChallengeToken: d.ChallengeToken,
		Verified:       d.Verified(),
		CertStatus:     string(status),
		CertLastError:  d.CertLastError,
	}
	if d.Verified() {
		r.VerifiedAt = d.VerifiedAt.UTC().Format(time.RFC3339)
	}
	if !d.VerificationExpiresAt.IsZero() {
		r.VerificationExpiresAt = d.VerificationExpiresAt.UTC().Format(time.RFC3339Nano)
	}
	if !d.Verified() && !d.VerificationNextCheckAt.IsZero() {
		r.VerificationNextCheckAt = d.VerificationNextCheckAt.UTC().Format(time.RFC3339Nano)
	}
	r.VerificationAttempts = d.VerificationAttempts
	r.VerificationExpired = r.VerificationExpiredAt(time.Now())
	if r.VerificationExpired {
		r.ChallengeToken = ""
		d.ChallengeToken = ""
	}
	if d.ChallengeToken != "" {
		r.TXTRecord = state.CustomDomainChallengeName(d.Domain) + `  TXT  "` + d.ChallengeToken + `"`
	}
	r.DNSRecords = customDomainDNSRecords(d)
	if !d.CertExpiresAt.IsZero() {
		r.CertExpiresAt = d.CertExpiresAt.UTC().Format(time.RFC3339)
		// CertNotAfter is the pre-F1 name retained for existing clients.
		r.CertNotAfter = r.CertExpiresAt
	}
	if !d.DNSLastCheckedAt.IsZero() {
		r.DNSLastCheckedAt = d.DNSLastCheckedAt.UTC().Format(time.RFC3339)
	}
	return r
}

func cronResponse(c state.Cron) api.CronResponse {
	if c.Timezone == "" {
		c.Timezone = defaultCronTimezone
	}
	resp := api.CronResponse{
		SchedulePolicy:  workpolicy.Clone(c.SchedulePolicy),
		FailureRules:    workpolicy.Clone(c.FailureRules),
		ID:              c.ID,
		AppID:           c.AppID,
		Kind:            "http",
		Schedule:        c.Schedule,
		Path:            c.Path,
		Enabled:         c.Enabled,
		SuspendedReason: c.SuspendedReason,
		Timezone:        c.Timezone,
		SkipIfRunning:   c.SkipIfRunning,
		CreatedAt:       c.CreatedAt.UTC().Format(time.RFC3339),
	}
	if len(c.Command) > 0 {
		resp.Kind = "command"
		resp.Path = ""
		resp.Command = append([]string(nil), c.Command...)
		resp.CommandShell = c.CommandShell
		resp.TimeoutSeconds = c.CommandTimeoutSeconds
		resp.MaxOutputBytes = c.CommandMaxOutputBytes
		resp.RetryMax = c.RetryMax
		resp.RetryBackoffSeconds = c.RetryBackoffSeconds
	}
	if !c.LastFiredAt.IsZero() {
		resp.LastFiredAt = c.LastFiredAt.UTC().Format(time.RFC3339)
	}
	resp.Environment = c.DeploymentScope
	resp.ClonePaused = c.ClonePaused
	return resp
}

// --- dashboard support endpoints (M7.5 slice 4) -----------------------------

// listDeployments serves GET /v1/deployments, newest first with ID ties.
func (s *server) listDeployments(w http.ResponseWriter, r *http.Request, acct state.Account) {
	requestCtx := r.Context()
	limit := 50
	if n, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && n > 0 {
		limit = min(n, 200)
	}
	history, snapshot, ok := s.deploymentHistory(w, r, acct.ID, "", "")
	if !ok {
		return
	}
	// Even adapters without snapshot history support the account export
	// keyset used by VisibleDeploymentPage. Keep ties across public pages.
	before, err := api.ParseDeploymentCursor(r.URL.Query().Get("before"))
	if err != nil {
		badDeploymentCursor(w)
		return
	}
	actor := actorAccount(r, acct)
	var rows, visible []state.Deployment
	var apps []state.App
	var appByID map[string]state.App
	var more bool
	// A final recheck can hide every row of a page with more after it, when
	// access changed mid-read. Never publish a cursor for a hidden row; read
	// the same page again instead, which now skips the revoked app.
	for attempt := 0; ; attempt++ {
		rows, more, err = appaccess.VisibleDeploymentPage(requestCtx, s.store, actor, acct.ID, history, before, limit)
		if errors.Is(err, appaccess.ErrDeploymentScanLimit) {
			api.WriteProblem(w, api.ErrValidation("Deployment visibility scan limit reached. List deployments for a specific app."))
			return
		}
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not list deployments"))
			return
		}
		// Recheck current ownership and visibility after reading history. Batch-load
		// app data for BuildPlan without an AppByID lookup per deployment.
		pageApps := make(map[string]bool, len(rows))
		for _, row := range rows {
			pageApps[row.AppID] = true
		}
		if len(rows) > 0 {
			apps, err = s.store.ListApps(requestCtx, acct.ID)
			if err == nil {
				apps = slices.DeleteFunc(apps, func(a state.App) bool { return !pageApps[a.ID] })
				apps, err = appaccess.VisibleApps(r, s.store, actor, apps)
			}
		}
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not authorize deployment inventory"))
			return
		}
		appByID = make(map[string]state.App, len(apps))
		for _, a := range apps {
			appByID[a.ID] = a
		}
		visible = make([]state.Deployment, 0, len(rows))
		for _, d := range rows {
			if _, ok := appByID[d.AppID]; ok {
				visible = append(visible, d)
			}
		}
		if !more || len(visible) > 0 || attempt == 2 {
			break
		}
		apps = nil
	}
	resp := api.DeploymentListResponse{
		Snapshot: snapshot,
		Items:    s.deploymentResponses(requestCtx, visible, func(d state.Deployment) state.App { return appByID[d.AppID] })}
	// Never publish a cursor for a row removed by the final visibility check.
	if more {
		if len(visible) == 0 {
			api.WriteProblem(w, api.ErrCapacity("deployment visibility changed during pagination"))
			return
		}
		setDeploymentBoundary(&resp, visible[len(visible)-1], true)
	}
	writeJSON(w, http.StatusOK, resp)
}

// parseBuildCursor parses the opaque tuple cursor used by
// GET /v1/builds. The wire format is "<started_at_rfc3339nano>|<id_hex>"
// (pipe-separated). An empty started_at segment means "queued tail"
// and the store falls back to id-only keyset in that branch.
//
// Returns (started_at, id, true) on success; (zero, "", false) on
// any malformed input. url.Query parses `|` verbatim — no
// encoding needed.
//
// The id is the Build.ID (uuid hex string). We do NOT re-parse
// it as a uuid here on purpose: the store uses string equality
// for the id tiebreaker so the wire shape doesn't need to be
// canonicalized.
func parseBuildCursor(v string) (time.Time, string, bool) {
	parts := strings.SplitN(v, "|", 2)
	if len(parts) != 2 {
		return time.Time{}, "", false
	}
	startedRaw, id := parts[0], parts[1]
	if id == "" {
		return time.Time{}, "", false
	}
	// Queued-tail cursor: started_at is empty, fall back to id-only.
	if startedRaw == "" {
		return time.Time{}, id, true
	}
	var t time.Time
	if parsed, err := time.Parse(time.RFC3339Nano, startedRaw); err == nil {
		t = parsed
	} else if parsed, err := time.Parse(time.RFC3339, startedRaw); err == nil {
		t = parsed
	} else {
		return time.Time{}, "", false
	}
	return t, id, true
}

// formatBuildCursorNano renders the opaque tuple cursor from
// the state.Build that the store returned. We use the SOURCE
// time.Time (sub-second precision preserved) rather than the
// wire BuildResponse.StartedAt (whole-second RFC3339 for back-
// compat with GET /v1/builds/{id}). Sub-second precision in the
// cursor segment is what makes the keyset's
// `(b.started_at = $4 AND b.id < $5)` clause reachable on rows
// whose sub-second started_at falls in the same wall-clock
// second as the last row on the page. Without sub-second, that
// clause's `=` match only fires on rows whose DB started_at is
// EQUAL to the cursor at whole-second precision — the in-between
// sub-second rows would slip past the strict-less-than and
// reappear on the next page as duplicates.
//
// The id is the Build.ID hex string. PostgreSQL text-casts uuid
// without reformatting, so it's stable across
// store → SDK → handler → CLI → cursor round-trip.
//
// Empty started_at (queued row) encodes as "|id" — the pgstore
// queued-tail branch handles the id-only keyset for the NULL
// zone.
func formatBuildCursorNano(b state.Build, id string) string {
	if b.StartedAt.IsZero() {
		return "|" + id
	}
	return b.StartedAt.UTC().Format(time.RFC3339Nano) + "|" + id
}

// listBuilds serves GET /v1/builds — every build the account owns,
// in started_at desc nulls last order (DEPLOY-PROV-6 follow-up /
// ADR-091, issue #741 close-out). Optional ?app=<slug> narrows
// to one app; optional ?status=<s> filters to the 4-value status
// enum. Cursor pagination via ?before=<opaque tuple cursor>;
// limit defaults to 50, capped at 200.
//
// IDOR: when ?app=<slug> is set, AppBySlug + App.AccountID == acct.ID
// gates the query (cross-account slug renders 404 app_not_found,
// same envelope as getApp). When ?app is omitted, the SQL itself
// filters on a.account_id = $1 so cross-account data never leaves
// the store.
//
// Filter validation: status must be one of queued|running|
// succeeded|failed (bad values → 400 CodeValidation). Cursor must
// parse as RFC3339Nano with RFC3339 fallback (bad → 400).
//
// Per ADR-089 §6 the route uses authLimited(requireScope(...))
// WITHOUT requireMFA — same shape as GET /v1/builds/{id} (this
// is intentional; GET /v1/deployments does use requireMFA but
// the builds family does not — see ADR-089 §6). The route mount
// in cmd/apid/server.go calls this out.
func (s *server) listBuilds(w http.ResponseWriter, r *http.Request, acct state.Account) {
	requestCtx := r.Context()
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			if n > 200 {
				n = 200
			}
			limit = n
		}
	}
	if v := r.URL.Query().Get("before"); v != "" {
		// Cursor is "<started_at_rfc3339nano>|<id_hex>" — opaque
		// token, pipe-separated so URL encoding stays simple.
		// started_at alone was insufficient because (a) queued
		// builds have NULL started_at (no cursor possible), and
		// (b) wire RFC3339 truncates sub-second DB precision so
		// rows whose sub-second started_at falls in the cursor's
		// wall-clock second were silently dropped past page 1.
		// The id tiebreaker solves both — see ADR-091 §3 + the
		// code-review follow-up.
		_, _, ok := parseBuildCursor(v)
		if !ok {
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Bad cursor", "expected '<rfc3339nano>|<id_hex>' (opaque)"))
			return
		}
	}
	statusFilter := r.URL.Query().Get("status")
	if statusFilter != "" {
		switch statusFilter {
		case api.BuildStatusQueued, api.BuildStatusRunning,
			api.BuildStatusSucceeded, api.BuildStatusFailed, api.BuildStatusCancelled:
			// ok
		default:
			api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Bad status filter",
				"expected one of queued|running|succeeded|failed|cancelled"))
			return
		}
	}
	appIDFilter := ""
	if slug := r.URL.Query().Get("app"); slug != "" {
		app, ok := s.loadApp(w, r, acct, slug)
		if !ok {
			return
		}
		appIDFilter = app.ID
	}
	rows, nextBefore, err := appaccess.VisiblePage(requestCtx, r.URL.Query().Get("before"), limit,
		func(cursor string) ([]state.Build, error) {
			var anchor time.Time
			var anchorID string
			if cursor != "" {
				var ok bool
				anchor, anchorID, ok = parseBuildCursor(cursor)
				if !ok {
					return nil, state.ErrInvalidArgument
				}
			}
			return s.store.ListBuildsForAccountPaged(requestCtx, acct.ID, statusFilter, appIDFilter, anchor, anchorID, limit)
		},
		func(rows []state.Build) ([]state.Build, error) {
			return appaccess.VisibleBuilds(r, s.store, actorAccount(r, acct), rows)
		},
		func(row state.Build) string { return formatBuildCursorNano(row, row.ID) })
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list builds"))
		return
	}
	resp := api.BuildListResponse{Items: make([]api.BuildResponse, 0, len(rows)), NextBefore: nextBefore}
	for _, b := range rows {
		resp.Items = append(resp.Items, s.buildResponse(b))
	}
	writeJSON(w, http.StatusOK, resp)
}

// usageSummary serves GET /v1/usage/summary — the aggregate
// current-month (or ?month=YYYY-MM) roll-up the dashboard's usage
// page renders. All money is integer cents; GB-h is float.
func (s *server) usageSummary(w http.ResponseWriter, r *http.Request, acct state.Account) {
	monthStr := r.URL.Query().Get("month")
	if monthStr == "" {
		monthStr = time.Now().UTC().Format("2006-01")
	}
	month, err := time.Parse("2006-01", monthStr)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Bad month", "expected YYYY-MM"))
		return
	}
	if writeFutureUsageMonth(w, month, monthStr) {
		return
	}
	summary, err := s.buildUsageSummary(r.Context(), acct, monthStr, month)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not load usage"))
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

func (s *server) buildUsageSummary(ctx context.Context, acct state.Account, monthStr string, month time.Time) (api.UsageSummaryResponse, error) {
	rows, err := s.store.UsageByMonth(ctx, acct.ID, month)
	if err != nil {
		return api.UsageSummaryResponse{}, err
	}
	dailyRows, err := s.store.UsageDailyForAccount(ctx, acct.ID)
	if err != nil {
		return api.UsageSummaryResponse{}, err
	}
	dailyRows = usageDailyRowsForMonth(dailyRows, month)
	var apps []state.App
	if len(dailyRows) > 0 {
		apps, err = s.store.ListApps(ctx, acct.ID)
		if err != nil {
			return api.UsageSummaryResponse{}, err
		}
	}
	daily := usageDailyPoints(dailyRows, apps)
	var mbSec, cpuUsec, egressBytes, netRxBytes, coldBoots int64
	for _, u := range rows {
		mbSec += u.MBSeconds
		cpuUsec += u.CPUUsec
		// Gateway TXBytes is an HTTP-payload subset of the canonical
		// host-interface counter; adding it would double-count responses.
		egressBytes += u.NetTxBytes
		netRxBytes += u.NetRxBytes
		coldBoots += u.ColdBootCount
	}
	usedGB := meter.GBHours(mbSec)
	// Quiet-paused time meterd did not bill (ADR-20261023171905); not part
	// of usedGB.
	var quietPausedMBSec int64
	if paused, ok := s.store.(state.QuietPausedUsageStore); ok {
		if quietPausedMBSec, err = paused.QuietPausedMBSecondsByMonth(ctx, acct.ID, month); err != nil {
			return api.UsageSummaryResponse{}, err
		}
	}
	// usedCPUHours is the per-month CPU-hours — informational only
	// (issue #279 / PR-B). Billing math is on usedGB (plan RAM +
	// 8 MB per running second). The conversion is the same shape
	// the SDK exposes via UsageResponse.CPUHours() / UsageExportResponse
	// .CPUHours() — keep them in lockstep by going through
	// meter.CPUHours.
	usedCPUHours := meter.CPUHours(cpuUsec)
	// The month's allowance and billed overage follow its plan history and
	// match the billing page and the provider (ADR-20261101113742): usage
	// above today's plan allowance overstated a month with an upgrade and
	// understated one with a downgrade. Cents are integer (spec §Conventions).
	compute, err := s.monthComputeView(ctx, acct, month, mbSec)
	if err != nil {
		return api.UsageSummaryResponse{}, err
	}
	included := compute.IncludedGBHours
	overage := compute.OverageGBHours
	overageCents := compute.OverageCents
	eligibleEgressBytes, err := egressUsageBytesForPolicy(ctx, s.store, s.billingProvider, acct, month)
	if err != nil {
		return api.UsageSummaryResponse{}, err
	}
	egressMode, egressFrom, includedEgress, egressOverage, egressPrice := egressUsagePolicyView(s.billingProvider, acct.Plan, eligibleEgressBytes)
	overageCents = combinedOverageCents(s.billingProvider, acct.Plan, eligibleEgressBytes, overageCents)
	var executionUsage *api.ExecutionUsageSummaryResponse
	if usageStore, ok := s.store.(state.ExecutionUsageStore); ok {
		usage, err := usageStore.ExecutionUsageByAccount(ctx, acct.ID, month)
		if err != nil {
			return api.UsageSummaryResponse{}, err
		}
		executionUsage = &api.ExecutionUsageSummaryResponse{
			Runs:         usage.Runs,
			WallTimeMS:   usage.WallTimeMS,
			CPUTimeMS:    usage.CPUTimeMS,
			PeakMemoryMB: usage.PeakMemoryMB,
			OutputBytes:  usage.OutputBytes,
			Succeeded:    usage.Succeeded,
			Failed:       usage.Failed,
			TimedOut:     usage.TimedOut,
			OutOfMemory:  usage.OutOfMemory,
			Cancelled:    usage.Cancelled,
		}
	}
	sandboxes, err := s.sandboxUsageSummary(ctx, acct, month)
	if err != nil {
		return api.UsageSummaryResponse{}, err
	}
	return api.UsageSummaryResponse{
		Sandboxes:             sandboxes,
		Month:                 monthStr,
		UsedGBHours:           usedGB,
		IncludedGBHours:       included,
		OverageGBHours:        overage,
		OverageCents:          overageCents,
		QuietPausedGBHours:    meter.GBHours(quietPausedMBSec),
		UsedCPUHours:          usedCPUHours,
		UsedEgressGB:          float64(egressBytes) / (1024 * 1024 * 1024),
		EgressBillingMode:     egressMode,
		EgressBillingFrom:     egressFrom,
		IncludedEgressGB:      includedEgress,
		EgressOverageGB:       egressOverage,
		EgressMillicentsPerGB: egressPrice,
		Executions:            executionUsage,
		// ADR-048: ingress Σ + cold-boot Σ across every
		// app on this account for the month. Both
		// informational, not billed.
		UsedIngressGB: float64(netRxBytes) / (1024 * 1024 * 1024),
		ColdBootTotal: coldBoots,
		Daily:         daily,
	}, nil
}

func egressUsagePolicyView(provider billing.Provider, plan api.Plan, usedBytes int64) (mode, effectiveFrom string, included, overage float64, millicentsPerUnit int64) {
	policyProvider, ok := provider.(billing.MeterUsagePolicyProvider)
	if !ok {
		return "", "", 0, 0, 0
	}
	policy, configured := policyProvider.MeterUsagePolicy(plan, state.BillingMeterEgress)
	if !configured || policy.UnitQuantity <= 0 {
		return "", "", 0, 0, 0
	}
	billableBytes := usedBytes - policy.IncludedQuantity
	if billableBytes < 0 {
		billableBytes = 0
	}
	return string(policy.Mode), policy.EffectiveFrom.UTC().Format(time.RFC3339),
		float64(policy.IncludedQuantity) / float64(policy.UnitQuantity),
		float64(billableBytes) / float64(policy.UnitQuantity),
		policy.MillicentsPerUnit
}

func egressUsageBytesForPolicy(ctx context.Context, store state.Store, provider billing.Provider, acct state.Account, month time.Time) (int64, error) {
	policyProvider, ok := provider.(billing.MeterUsagePolicyProvider)
	if !ok {
		return 0, nil
	}
	policy, configured := policyProvider.MeterUsagePolicy(acct.Plan, state.BillingMeterEgress)
	if !configured {
		return 0, nil
	}
	monthStart := time.Date(month.UTC().Year(), month.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	start := monthStart
	if policy.EffectiveFrom.After(start) {
		start = policy.EffectiveFrom
	}
	end := monthStart.AddDate(0, 1, 0)
	if !start.Before(end) {
		return 0, nil
	}
	rows, err := store.UsageByHour(ctx, acct.ID, start, end)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, row := range rows {
		if row.NetTxBytes > math.MaxInt64-total {
			return math.MaxInt64, nil
		}
		total += row.NetTxBytes
	}
	return total, nil
}

func combinedOverageCents(provider billing.Provider, plan api.Plan, usedEgressBytes, computeCents int64) int64 {
	policyProvider, ok := provider.(billing.MeterUsagePolicyProvider)
	if !ok {
		return computeCents
	}
	policy, configured := policyProvider.MeterUsagePolicy(plan, state.BillingMeterEgress)
	if !configured || policy.Mode != billing.MeterDeliveryLive {
		return computeCents
	}
	billableBytes := usedEgressBytes - policy.IncludedQuantity
	if billableBytes < 0 {
		billableBytes = 0
	}
	egressCents := billing.MeterUsageCents(policy, billableBytes)
	if egressCents > math.MaxInt64-computeCents {
		return math.MaxInt64
	}
	return computeCents + egressCents
}

// saturatingAddCents adds two non-negative cent amounts, saturating at
// math.MaxInt64.
func saturatingAddCents(a, b int64) int64 {
	if b > math.MaxInt64-a {
		return math.MaxInt64
	}
	return a + b
}

// accountUsage serves the account-level usage projection. Compute remains
// available when an optional service is not configured; configured service
// accounting failures fail the whole projection so callers do not mistake a
// missing meter for zero usage.
func (s *server) accountUsage(w http.ResponseWriter, r *http.Request, acct state.Account) {
	w.Header().Set("Cache-Control", "no-store")
	monthStr := r.URL.Query().Get("month")
	if monthStr == "" {
		monthStr = time.Now().UTC().Format("2006-01")
	}
	month, err := time.Parse("2006-01", monthStr)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Bad month", "expected YYYY-MM"))
		return
	}
	if writeFutureUsageMonth(w, month, monthStr) {
		return
	}
	compute, err := s.buildUsageSummary(r.Context(), acct, monthStr, month)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not load usage"))
		return
	}
	out := api.AccountUsageResponse{Month: monthStr, Compute: compute}
	now := time.Now().UTC()
	// Object storage and managed PostgreSQL expose current-month guardrail
	// snapshots. Do not attach them to a historical compute month and create a
	// response that appears to describe one period while mixing another.
	if monthStr != now.Format("2006-01") {
		writeJSON(w, http.StatusOK, out)
		return
	}

	if s.objectStorage != nil {
		st, ok := s.store.(state.ObjectStorageAccountingStore)
		if !ok {
			api.WriteProblem(w, api.ErrCapacity("object storage accounting is unavailable"))
			return
		}
		snapshot, err := st.ObjectUsage(r.Context(), acct.ID, now)
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not load object storage usage"))
			return
		}
		usage := state.SummarizeObjectUsage(snapshot, s.objectStorage.Accounting, now)
		charges, err := s.objectStorage.ChargeForUsage(usage, api.MustLimitsFor(acct.Plan).ObjectStorage.Allowance())
		if err != nil {
			api.WriteProblem(w, api.ErrCapacity("could not calculate object storage usage"))
			return
		}
		objectStorage := s.object.ObjectStorageUsageResponse(usage, charges, snapshot.PlanLimits)
		out.ObjectStorage = &objectStorage
	}

	if s.managedPostgres != nil {
		if limits, ok := api.ManagedPostgresLimitsFor(acct.Plan); ok && limits.DatabasesMax > 0 {
			overage, err := s.managedPostgresOverageOn(r.Context(), acct, acct.ID)
			if err != nil {
				managedPostgresProblem(w, err)
				return
			}
			usage, err := s.managedPostgres.UsageSummary(r.Context(), acct.ID, now, managedPostgresUsageCeilings(limits, overage))
			if err != nil {
				managedPostgresProblem(w, err)
				return
			}
			view := managedPostgresUsageView(usage, limits, s.managedPostgresCapMode, s.managedPostgresHistoryMode, overage)
			out.ManagedPostgres = &view
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// usageDaily serves GET /v1/usage/daily?day=YYYY-MM-DD — the
// per-app rollup row the meterd rollup loop has populated into
// usage_daily (ADR-048 §5, migration 00067). Distinct from
// usageSummary's per-month SUM: this is a single-day read for the
// dashboard hot path. All numeric fields are informational per ADR-048.
//
// day is required; without it we 400 to keep the dashboard
// unambiguously anchored. A future ?month= query can layer on
// top if needed.
func (s *server) usageDaily(w http.ResponseWriter, r *http.Request, acct state.Account) {
	dayStr := r.URL.Query().Get("day")
	if dayStr == "" {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Missing day", "expected ?day=YYYY-MM-DD"))
		return
	}
	day, err := time.Parse("2006-01-02", dayStr)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Bad day", "expected YYYY-MM-DD"))
		return
	}
	rows, err := s.store.UsageDaily(r.Context(), acct.ID, day)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not load daily usage"))
		return
	}
	resp := api.DailyUsageListResponse{Items: make([]api.DailyUsageResponse, 0, len(rows))}
	for _, u := range rows {
		resp.Items = append(resp.Items, api.DailyUsageResponse{
			AppID:          u.AppID,
			Day:            u.Day.UTC().Format("2006-01-02"),
			MBSeconds:      u.MBSeconds,
			Requests:       u.Requests,
			CPUUsageUsec:   u.CPUUsec,
			TXBytes:        u.TXBytes,
			NetTxBytes:     u.NetTxBytes,
			NetRxBytes:     u.NetRxBytes,
			ColdBootCount:  u.ColdBootCount,
			BuilderSeconds: u.BuilderSeconds,
		})
	}
	writeJSON(w, http.StatusOK, resp)
}

// usageStorage serves GET /v1/usage/storage?day=YYYY-MM-DD — the
// per-(app, day) snapshot+layer byte rollup (ADR-049 §B.3,
// migration 00070). Distinct from /v1/usage which reports billable
// compute; this route reports storage footprint. Informational
// only today — the future "Pro plan 1 GB included" PR consumes
// this surface.
//
// day is required (same contract as /v1/usage/daily). All numeric
// fields are informational; not billed.
func (s *server) usageStorage(w http.ResponseWriter, r *http.Request, acct state.Account) {
	dayStr := r.URL.Query().Get("day")
	if dayStr == "" {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Missing day", "expected ?day=YYYY-MM-DD"))
		return
	}
	day, err := time.Parse("2006-01-02", dayStr)
	if err != nil {
		api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
			"Bad day", "expected YYYY-MM-DD"))
		return
	}
	rows, err := s.store.StorageUsage(r.Context(), acct.ID, day)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not load storage usage"))
		return
	}
	resp := api.StorageUsageListResponse{Items: make([]api.StorageUsageResponse, 0, len(rows))}
	for _, u := range rows {
		resp.Items = append(resp.Items, api.StorageUsageResponse{
			AppID:         u.AppID,
			Day:           u.Day.UTC().Format("2006-01-02"),
			SnapshotBytes: u.SnapshotBytes,
			LayerBytes:    u.LayerBytes,
		})
	}
	writeJSON(w, http.StatusOK, resp)
}

// getBillingPortal serves GET /v1/billing/portal — issue #253. It
// returns a provider-authenticated customer portal session when the active
// provider supports it, otherwise the operator-configured fallback URL. The
// URL itself does not mutate anything; customer-facing billing mutations
// remain inside the provider-hosted portal.
//
// Auth: standard /v1/* Bearer-or-cookie chain (server.go:703 cluster).
// We deliberately do NOT require MFA — viewing a portal link is a
// read; the mutations gated by the portal itself happen after the
// customer has authenticated to Stripe with 2FA on their side.
//
// Empty URL response means the box has FAAS_BILLING_PORTAL_URL unset.
// We return 200 with `{"url":""}` (omitempty) rather than 404 because
// the request itself succeeded; the absence is conveyed in the
// payload, not the status. The CLI branches on the empty string to
// print a friendly "portal not configured" hint.
func (s *server) getBillingPortal(w http.ResponseWriter, r *http.Request, acct state.Account) {
	writeJSON(w, http.StatusOK, api.BillingPortalResponse{
		URL:           s.billingPortalURLForProvider(r.Context(), acct),
		PaymentMethod: s.paymentMethodSummary(r.Context(), acct),
	})
}

// paymentMethodSummary asks the active provider for the card on file, so
// `gregale billing payment-method` and the dashboard can show it (issues
// #279, #280); nothing called Provider.PaymentMethodSummary before. No card,
// a provider that keeps card details in its own portal (Polar), or a
// provider error leaves the field out, and the portal URL still answers.
func (s *server) paymentMethodSummary(ctx context.Context, acct state.Account) *api.PaymentMethodSummary {
	if s.billingProvider == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	pm, err := s.billingProvider.PaymentMethodSummary(ctx, acct)
	if err != nil {
		s.log.Warn("billing: payment method summary unavailable", "account", acct.ID, "err", err)
		return nil
	}
	if pm.Brand == "" && pm.Last4 == "" {
		return nil
	}
	return &api.PaymentMethodSummary{Brand: pm.Brand, Last4: pm.Last4, ExpMonth: pm.ExpMonth, ExpYear: pm.ExpYear}
}

// listInvoices serves GET /v1/invoices — issue #259 invoice history.
// Account-scoped: the authenticated principal is the only source of
// accountID. Pagination is RFC3339Nano cursor (period_end DESC); month
// is an optional "YYYY-MM" filter (half-open UTC range). Empty history
// returns 200 with an empty items array, never 404.
func (s *server) listInvoices(w http.ResponseWriter, r *http.Request, acct state.Account) {
	monthPtr, before, limit, perr := parseInvoiceListParams(r)
	if perr != nil {
		api.WriteProblem(w, perr)
		return
	}
	rows, err := s.store.ListInvoicesForAccount(r.Context(), acct.ID, monthPtr, before, limit)
	if err != nil {
		api.WriteProblem(w, api.ErrCapacity("could not list invoices"))
		return
	}
	resp := api.InvoiceListResponse{Items: make([]api.Invoice, 0, len(rows))}
	for _, inv := range rows {
		resp.Items = append(resp.Items, invoiceResponse(inv))
	}
	if len(rows) == limit && len(resp.Items) > 0 {
		// Same emit convention as listDeployments: format the last
		// row's period_end as RFC3339Nano so the handler can hand
		// the value back unchanged as `before` on the next request.
		resp.NextBefore = resp.Items[len(resp.Items)-1].PeriodEnd.UTC().Format(time.RFC3339Nano)
	}
	writeJSON(w, http.StatusOK, resp)
}

// parseInvoiceListParams parses the GET /v1/invoices query string.
// Returns the structured (problem, nil) pair on validation failure so
// the handler can write through without duplicating the WriteProblem
// boilerplate. month filter is optional; limit is clamped 1..100
// (default 25). On bad limit we thread the limit + observed values
// into the Problem so RFC 7807 consumers can surface actionable
// guidance (CLAUDE.md "limit errors include limit + observed + docs").
func parseInvoiceListParams(r *http.Request) (month *time.Time, before time.Time, limit int, err *api.Problem) {
	const limitMax = 100
	limit = 25
	if v := r.URL.Query().Get("limit"); v != "" {
		n, perr := strconv.Atoi(v)
		if perr != nil || n < 1 || n > limitMax {
			observed := int64(0)
			if perr == nil {
				observed = int64(n)
			}
			return nil, time.Time{}, 0, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Bad limit", "expected 1..100").
				WithLimit(int64(limitMax), observed).
				WithDocs(wire.DocsBaseURL + "/billing#invoices")
		}
		limit = n
	}
	if v := r.URL.Query().Get("month"); v != "" {
		m, perr := time.Parse("2006-01", v)
		if perr != nil {
			return nil, time.Time{}, 0, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Bad month", "expected YYYY-MM")
		}
		month = &m
	}
	if v := r.URL.Query().Get("before"); v != "" {
		if t, perr := time.Parse(time.RFC3339Nano, v); perr == nil {
			before = t
		} else if t, perr := time.Parse(time.RFC3339, v); perr == nil {
			before = t
		} else {
			return nil, time.Time{}, 0, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Bad cursor", "expected RFC3339 timestamp")
		}
	}
	return month, before, limit, nil
}

// parseCronRunsLimit validates the ?limit= query string for
// GET /v1/crons/{id}/runs. Default 10; clamped 1..100. Bad input is
// surfaced as a 400 Problem with limit + observed + docs URL so
// clients see the misconfiguration instead of silently falling back
// to the default (which masks their bug). Mirrors the invoice
// helper above; kept as a separate function because cron's `before`
// is an invocation id, not a timestamp — that parsing belongs with
// the storage layer's cursor handling.
func parseCronRunsLimit(r *http.Request) (int, *api.Problem) {
	const limitMax = 100
	limit := 10
	if v := r.URL.Query().Get("limit"); v != "" {
		n, perr := strconv.Atoi(v)
		if perr != nil || n < 1 || n > limitMax {
			observed := int64(0)
			if perr == nil {
				observed = int64(n)
			}
			return 0, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
				"Bad limit", "expected 1..100").
				WithLimit(int64(limitMax), observed).
				WithDocs(wire.DocsBaseURL + "/crons#runs")
		}
		limit = n
	}
	return limit, nil
}

// invoiceResponse maps state.Invoice to the API DTO. Direct field
// pass-through — the state row is already in the on-the-wire shape,
// except HostedURL which is intentionally dropped (PR-B audit only).
func invoiceResponse(inv state.Invoice) api.Invoice {
	return api.Invoice{
		ID:                inv.ID,
		Provider:          inv.Provider,
		ProviderInvoiceID: inv.ProviderInvoiceID,
		Number:            inv.Number,
		Status:            inv.Status,
		PeriodStart:       inv.PeriodStart,
		PeriodEnd:         inv.PeriodEnd,
		SubtotalCents:     inv.SubtotalCents,
		TaxCents:          inv.TaxCents,
		TotalCents:        inv.TotalCents,
		AmountPaidCents:   inv.AmountPaidCents,
		Currency:          inv.Currency,
		PDFAvailable:      inv.PDFAvailable,
		CreatedAt:         inv.CreatedAt,
	}
}

// --- small helpers ---------------------------------------------------------

func randomToken(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// keyPrefix returns the first 16 chars of the plaintext key (matches the
// "fp_live_xxxxxxxx" prefix that shows up in dashboards).
func keyPrefix(plaintext string) string {
	if len(plaintext) < 16 {
		return plaintext
	}
	return plaintext[:16]
}

// recordKeyDisplayPrefix stores the prefix shown at mint so key listings show
// the same value. Best-effort: on failure the listing falls back to the
// hash-derived identifier, which is what every key showed before.
func (s *server) recordKeyDisplayPrefix(ctx context.Context, keyID, plaintext string) {
	store, ok := s.store.(state.APIKeyDisplayPrefixStore)
	if !ok {
		return
	}
	if err := store.SetAPIKeyDisplayPrefix(ctx, keyID, keyPrefix(plaintext)); err != nil {
		s.log.WarnContext(ctx, "record api key display prefix", slog.String("key", keyID), slog.String("err", err.Error()))
	}
}

// listedKeyPrefixes maps each key to the prefix a listing shows: the prefix
// printed when the key was minted, or the hash-derived identifier for keys
// minted before display prefixes were recorded.
func (s *server) listedKeyPrefixes(ctx context.Context, keys []state.APIKey) map[string]string {
	out := make(map[string]string, len(keys))
	ids := make([]string, 0, len(keys))
	for _, k := range keys {
		out[k.ID] = keyPrefixFromHash(k.Hash)
		ids = append(ids, k.ID)
	}
	store, ok := s.store.(state.APIKeyDisplayPrefixStore)
	if !ok {
		return out
	}
	recorded, err := store.APIKeyDisplayPrefixes(ctx, ids)
	if err != nil {
		s.log.WarnContext(ctx, "read api key display prefixes", slog.String("err", err.Error()))
		return out
	}
	for id, prefix := range recorded {
		out[id] = prefix
	}
	return out
}

// keyPrefixFromHash derives the display prefix from the stored hash. The hash
// itself is sha256(plaintext); the prefix is hex(sha256)[:12] so the customer
// can correlate the hash back to the plaintext key they were shown once.
func keyPrefixFromHash(hash []byte) string {
	if len(hash) < 6 {
		return api.APIKeyPrefix
	}
	return api.APIKeyPrefix + hex.EncodeToString(hash)[:12]
}

// cronScheduleProblem uses the exact parser schedd uses, keeping direct and
// project cron admission on the same five-field grammar, and says why a
// schedule is invalid with the parser's reason ("end of range (61) above
// maximum (59): 61", "never fires"). The handlers used to answer "expected
// 5-field cron expression" for every bad schedule, which read wrong for
// five-field input (H10-68).
func cronScheduleProblem(s string) *api.Problem {
	err := cronexpr.Validate(s)
	if err == nil {
		return nil
	}
	reason := strings.TrimPrefix(err.Error(), cronexpr.ErrInvalidSchedule.Error())
	reason = strings.ReplaceAll(strings.TrimLeft(reason, ":\n "), "\n", "; ")
	return api.ErrCronInvalid("expected a 5-field cron expression (m h dom mon dow): " + reason)
}

// cronFrequencyProblem refuses a schedule that fires more often than the
// app's plan allows (CronMaxRunsPerHour, ADR-20261130160000). The plan is the
// app's resource account's, as for the cron caps; fallback is used when that
// account cannot be read.
func (s *server) cronFrequencyProblem(ctx context.Context, app state.App, fallback api.Plan, schedule string) *api.Problem {
	owner, err := state.AppResourceAccount(ctx, s.store, app)
	if err != nil {
		owner = state.Account{Plan: fallback}
	}
	limits, ok := api.LimitsFor(owner.Plan)
	if !ok {
		return nil
	}
	return owner.NamePlanOwner(state.CronFrequencyProblem(owner.Plan, limits, schedule))
}

// streamDeploymentLogs serves the build log for a deployment as a
// real Server-Sent Event stream backed by the deployment_logs table
// (M7.5 slice 5; spec §14 + ADR-011). Two phases:
//
//  1. Initial page — `ListDeploymentLogs(deploymentID, before_seq,
//     limit)`, written out in order from oldest → newest (the table
//     returns DESC, the SSE client expects chronological).
//  2. Live tail — subscribe to the in-process broadcaster, write
//     every published log line until the context cancels or the
//     deployment reaches `live` or a terminal status (`status` then
//     `end` events are emitted). A deployment already there skips
//     the tail and ends straight after the initial page.
//
// ?before_seq=0 (default) opens with the oldest 50; pass ?before_seq=N
// to resume from seq N. ?limit= caps the initial page (default 50,
// max 500). ?follow=0 closes after the initial page (CLI-friendly
// "fetch once" mode).
//
//nolint:contextcheck // r.Context() === r.Context(); suppressed per-call to avoid line-by-line noise in a long SSE handler.
func (s *server) streamDeploymentLogs(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	d, err := s.store.DeploymentByID(r.Context(), id)
	if err != nil {
		s.notFound(w, "no such deployment")
		return
	}
	app, err := s.store.AppByID(r.Context(), d.AppID)
	if err != nil || app.AccountID != acct.ID {
		s.notFound(w, "no such deployment")
		return
	}
	beforeSeq := int64(0)
	if v := r.URL.Query().Get("before_seq"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil && n > 0 {
			beforeSeq = n
		}
	}
	limit := 50
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			if n > 500 {
				n = 500
			}
			limit = n
		}
	}
	if buildID := r.URL.Query().Get("build_id"); buildID != "" {
		s.streamExactBuildLogs(w, r, d.ID, buildID, beforeSeq, limit)
		return
	}
	follow := r.URL.Query().Get("follow") != "0"

	w, ctx, cancelStream := startSSEStream(w, r)
	defer cancelStream()
	flusher, _ := w.(http.Flusher)

	// Walk backwards: the table returns DESC by seq, the SSE stream
	// wants chronological. MemStore + PgStore both order DESC.
	page, _, err := s.store.ListDeploymentLogs(ctx, id, beforeSeq, limit)
	if err != nil {
		_, _ = fmt.Fprintf(w, "event: error\ndata: {\"error\":%q}\n\n", err.Error())
		if flusher != nil {
			flusher.Flush()
		}
		return
	}
	for i := len(page) - 1; i >= 0; i-- {
		writeLogEvent(w, flusher, page[i])
	}

	if !follow {
		_, _ = fmt.Fprint(w, "event: end\ndata: {}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		return
	}

	// ADR-117 §3: per-connection set of stages already announced so
	// the diff on each tick emits `event: stage` exactly once. The
	// closed 6-stage vocabulary is encoded in pkg/state.StageName
	// consts; `announced` is keyed by StageName so the jsonb row's
	// `current` field maps straight through without a string copy.
	announced := make(map[state.StageName]string)
	var lastStageStateRaw []byte
	lastLogSeq := initialDeploymentLogSeq(ctx, s.store, id, page, beforeSeq)

	// A deployment that already finished has nothing to tail. End now
	// rather than at the first status poll: the dashboard's release
	// dialog follows the build log of finished deployments too, and
	// each visit used to hold the connection for that 2 s poll.
	if deploymentLogTailDone(d.Status) {
		endDeploymentLogStream(w, flusher, d, announced, &lastStageStateRaw)
		return
	}

	// Live tail: subscribe to the broadcaster until deploy is done
	// or the client disconnects.
	sub, cancel := s.events.Subscribe(events.TopicDeploymentLog)
	defer cancel()

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	// Issue #64 D4: poll the deployment row cheaply while we tail so
	// we can emit `event: status` as soon as the build resolves
	// instead of waiting for the 10-min build timeout. imaged is a
	// separate process so the in-process TopicDeploymentLog pub/sub
	// can't see the transition; the store is the only shared source
	// of truth within the same apid process. One indexed lookup per
	// poll tick — negligible load compared to the build itself.
	statusTicker := time.NewTicker(2 * time.Second)
	defer statusTicker.Stop()

	// Move 3: one-shot backstop timer (replaces per-iteration
	// time.After(10*time.Minute), which was never reaping the timer
	// on a busy stream — the select arm would re-allocate a fresh
	// timer every pass and the 10-min cap was effectively a
	// "10-min-after-last-event" cap, not an absolute cap). Reset
	// only on terminal status / client disconnect; the busy
	// subscriber never resets, so a build that keeps emitting
	// never escapes the cap if the status poll ever flakes.
	backstop := time.NewTimer(10 * time.Minute)
	defer backstop.Stop()

	for {
		// Done status short-circuits the tail. deployment status flips
		// to live/failed via NotifyDeploymentChanged; the dashboard
		// already lives off that channel for the dashboard app
		// update. Slice 6 wires the full pg_notify fan-in. Slice 5
		// keeps it simple with a deadline: builds max out at 10
		// minutes; we cap the tail to that.
		select {
		case <-ctx.Done():
			return
		case e, ok := <-sub:
			if !ok {
				return
			}
			// payload is the marshalled LogEntry — write verbatim.
			_, _ = fmt.Fprintf(w, "event: log\ndata: %s\n\n", e.Payload)
			if flusher != nil {
				flusher.Flush()
			}
		case <-statusTicker.C:
			// Cheap status poll. Emits `event: status` and exits
			// when the deployment reaches a terminal state. The
			// 10-min backstop below still fires if something hangs.
			//
			// ADR-117 §3: same poll also diffs `stage_state` and
			// emits `event: stage` for any new entries. The
			// per-connection `announced` map dedupes across ticks;
			// the jsonb `current` is read every poll so we never
			// miss an in-flight stage flip even if the subscriber
			// raced ahead. The terminal `DeployFailed` flip is
			// covered by imaged's `markDeployFailed` (handler.go:
			// 2371) and builderd's `markFailed` (builderd.go:653)
			// — both call `AppendDeploymentStage(from==to, reason)`
			// which stamps the active row as failed before this
			// poll sees it. The terminal `DeployLive` flip is
			// covered by imaged's `MarkDeploymentLive` (handler.go:
			// 2240) which appends `snapshot_prepare → readiness`.
			// Every terminal status ends the stream. Cancelled and
			// superseded rows used to keep it open until the 10-min
			// backstop, so a waiting `gregale deploy` sat on a
			// cancelled build for minutes (H10-48).
			lastLogSeq = tailDeploymentLogs(ctx, w, flusher, s.store, id, lastLogSeq)
			if d2, err := s.store.DeploymentByID(ctx, id); err == nil {
				if deploymentLogTailDone(d2.Status) {
					// Rows written between the tail above and the
					// terminal flip.
					_ = tailDeploymentLogs(ctx, w, flusher, s.store, id, lastLogSeq)
					endDeploymentLogStream(w, flusher, d2, announced, &lastStageStateRaw)
					return
				}
				emitStageDiff(w, flusher, d2.StageState, announced, &lastStageStateRaw)
			}
		case <-ticker.C:
			// heartbeat — keeps idle proxies from dropping the
			// connection. Doesn't carry data.
			_, _ = fmt.Fprint(w, ":\n\n")
			if flusher != nil {
				flusher.Flush()
			}
		case <-backstop.C:
			_, _ = fmt.Fprint(w, "event: end\ndata: {\"reason\":\"timeout\"}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			return
		}
	}
}

// stage emission status enum. Same shape as the wire JSON
// payload (cmd/apid/handlers_ext.go::emitStageFrame) and the
// CLI renderer (cmd/gregale/deploy_stages.go::stageStatus*).
// Local to this file so the goconst tripwire (3+ occurrences)
// stays under the threshold for the cross-file "completed"
// literal — every reference here is via the const.
const (
	stageStatusInProgress = "in_progress"
	stageStatusCompleted  = "completed"
	stageStatusFailed     = "failed"
)

// emitStageDiff diffs the jsonb stage_state against the per-connection
// `announced` set and writes one `event: stage` SSE frame for each
// stage that has not yet been emitted on this connection.
//
// ADR-117 §3 wire shape:
//
//	event: stage
//	data: {"name":"<StageName>","started_at":"<RFC3339Nano>","duration_ms":<int64>,"status":"in_progress"|"completed"|"failed"[,"reason":"<string>"]}
//
// `announced` is a 3-state tracking set:
//   - absent: never seen this stage
//   - "in_progress": emitted the in_progress frame for this stage
//   - "completed":   emitted the terminal frame (completed/failed) for
//     this stage
//
// We can't fold the two into one boolean — a stage needs both an
// in_progress frame and a terminal frame across the connection's
// lifetime, and conflating them drops the terminal one.
//
// `lastRaw` is an in-loop scratch buffer that lets us avoid a jsonb
// re-decode when the row hasn't changed since the last tick. The
// buffer is intentionally per-connection (not shared across SSE
// subscribers) because each subscriber needs its own dedup state;
// shared state would emit one subscriber's frames to all of them.
func emitStageDiff(w http.ResponseWriter, flusher http.Flusher, raw json.RawMessage, announced map[state.StageName]string, lastRaw *[]byte) {
	if len(raw) == 0 {
		return
	}
	// Cheap byte-equality short-circuit: identical row, no work.
	if *lastRaw != nil && string(*lastRaw) == string(raw) {
		return
	}
	*lastRaw = append((*lastRaw)[:0], raw...)
	var ss state.StageState
	if err := json.Unmarshal(raw, &ss); err != nil || ss.Current == "" {
		return
	}
	// 1) walk history for any terminal entries we haven't emitted yet.
	// History is append-only by AppendDeploymentStage so we never
	// replay an old row; the dedup is purely for late subscribers
	// who joined mid-deploy and for the case where imaged stamps a
	// failure after the in_progress frame was already emitted.
	for _, item := range ss.History {
		if announced[item.Name] == stageStatusCompleted {
			continue
		}
		st := item.Status
		if st == "" {
			st = stageStatusCompleted
		}
		emitStageFrame(w, flusher, item, st, item.DurationMs, item.Reason)
		announced[item.Name] = stageStatusCompleted
	}
	// 2) in_progress frame for the active row, only the first time we
	// see it on this connection. imaged's transitionWithStage
	// appends the OUTGOING stage to history before flipping current;
	// the SSE consumer therefore sees the completed frame for the
	// prior stage AND the in_progress frame for the new stage on the
	// same tick — that ordering is intentional (the customer reads
	// "stage X finished 1.2s ago, stage Y is now in flight").
	if announced[ss.Current] == "" {
		startedAt := ss.CurrentStartedAt // already *time.Time
		emitStageFrame(w, flusher, state.StageStateItem{
			Name:      ss.Current,
			StartedAt: startedAt,
		}, "in_progress", 0, "")
		announced[ss.Current] = "in_progress"
	}
}

// emitStageFrame writes one `event: stage` SSE frame. Mirrors the
// fmt.Fprintf pattern used by the status arm at lines 4218-4221. The
// hand-format keeps the wire shape grep-able from cmd/gregale/sse
// decoder tests and avoids pulling in apislogs.WriteEvent (out of
// scope for ADR-117).
func emitStageFrame(w http.ResponseWriter, flusher http.Flusher, item state.StageStateItem, status string, durationMs int64, reason string) {
	startedAtStr := time.Now().UTC().Format(time.RFC3339Nano)
	if item.StartedAt != nil {
		startedAtStr = item.StartedAt.UTC().Format(time.RFC3339Nano)
	}
	payload := map[string]any{
		"name":        string(item.Name),
		"started_at":  startedAtStr,
		"duration_ms": durationMs,
		"status":      status,
	}
	if reason != "" {
		payload["reason"] = reason
	}
	encoded, _ := json.Marshal(payload)
	_, _ = fmt.Fprintf(w, "event: stage\ndata: %s\n\n", encoded)
	if flusher != nil {
		flusher.Flush()
	}
}

// writeLogEvent formats one LogEntry as a single SSE event. Used by
// both the initial-page path and the live tail.
func writeLogEvent(w http.ResponseWriter, flusher http.Flusher, e state.LogEntry) {
	payload, _ := json.Marshal(map[string]any{
		"seq":        e.Seq,
		"stream":     e.Stream,
		"line":       e.Line,
		"written_at": e.WrittenAt.UTC().Format(time.RFC3339Nano),
	})
	_, _ = fmt.Fprintf(w, "event: log\ndata: %s\n\n", payload)
	if flusher != nil {
		flusher.Flush()
	}
}

// deploymentLogTailDone reports whether a deployment's build log has
// stopped growing, so a follow stream has nothing left to wait for.
func deploymentLogTailDone(status state.DeploymentStatus) bool {
	return status == state.DeployLive || status.IsTerminal()
}

// endDeploymentLogStream closes a follow stream on a finished deployment:
// any stage frames not yet announced, the `status` frame the CLI's deploy
// wait reads, then `end`. EventSource clients (the dashboard) know only
// `end` as a clean close; without it they took the closed connection for
// a dropped one and reconnected every few seconds, replaying the log each
// time.
func endDeploymentLogStream(w http.ResponseWriter, flusher http.Flusher, d state.Deployment, announced map[state.StageName]string, lastStageStateRaw *[]byte) {
	emitStageDiff(w, flusher, d.StageState, announced, lastStageStateRaw)
	_, _ = fmt.Fprintf(w, "event: status\ndata: {\"status\":%q}\n\n", d.Status)
	_, _ = fmt.Fprint(w, "event: end\ndata: {}\n\n")
	if flusher != nil {
		flusher.Flush()
	}
}

// getBuild returns the lifecycle row for a build id (DEPLOY-PROV-6
// / ADR-089, issue #741). Companion to the ADR-038
// /v1/builds/{id}/provenance (post-mortem export) and
// /v1/builds/{id}/sbom (post-mortem blob) routes — this one is
// the LIFECYCLE surface (status, timestamps, failure_class,
// duration). CI scripts call this to fail-fast on build error
// without scraping SSE; the CLI's streamDeployLogs fallback
// (pollBuildStatus in commands2.go) also loops on it.
//
// IDOR chain mirrors getBuildProvenance: BuildByID →
// DeploymentByID → AppByID, comparing App.AccountID against the
// requesting account. Every negative path renders 404 with
// code=build_not_found so cross-account probes can't enumerate.
// The "no such build" envelope is shared with the other
// /v1/builds/{id}/* routes.
//
// Per ADR-034 rev2 the route is gated by api.ScopesReadSurface
// (the same chain as getBuildProvenance / getBuildSbom; see
// cmd/apid/server.go:803).
func (s *server) getBuild(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	build, err := s.store.BuildByID(r.Context(), id)
	if err != nil {
		api.WriteProblem(w, api.ErrBuildNotFound())
		return
	}
	dep, err := s.store.DeploymentByID(r.Context(), build.DeploymentID)
	if err != nil {
		api.WriteProblem(w, api.ErrBuildNotFound())
		return
	}
	app, err := s.store.AppByID(r.Context(), dep.AppID)
	if err != nil || app.AccountID != acct.ID {
		api.WriteProblem(w, api.ErrBuildNotFound())
		return
	}
	writeJSON(w, http.StatusOK, s.buildResponse(build))
}

// getBuildProvenance returns the ADR-038 provenance row for a build
// (Tier 3 / issue #197 B3.10-read half). Two-step ownership check:
// BuildByID → DeploymentByID → AppByID, comparing App.AccountID against
// the requesting account. A mismatch renders 404 with the same
// envelope getDeployment uses ("no such build") so IDOR probes
// can't enumerate cross-account build ids (security round-4 finding).
//
// A build with no provenance row (pre-PR build, or successful
// build whose populator INSERT failed and was logged at WARN
// inside builderd.recordProvenance) renders 404 with code
// build_provenance_not_found — distinct from "no such build"
// so the customer can branch on the difference.
// Per ADR-034 rev2 the route is gated by the same `build:read`
// scope the rest of the build surface uses.
func (s *server) getBuildProvenance(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	build, err := s.store.BuildByID(r.Context(), id)
	if err != nil {
		s.notFound(w, "no such build")
		return
	}
	dep, err := s.store.DeploymentByID(r.Context(), build.DeploymentID)
	if err != nil {
		s.notFound(w, "no such build")
		return
	}
	app, err := s.store.AppByID(r.Context(), dep.AppID)
	if err != nil || app.AccountID != acct.ID {
		s.notFound(w, "no such build")
		return
	}
	prov, err := s.store.BuildProvenanceByBuildID(r.Context(), build.ID)
	if err != nil {
		api.WriteProblem(w, api.ErrBuildProvenanceNotFound())
		return
	}
	writeJSON(w, http.StatusOK, s.buildProvenanceResponse(prov))
}

// getBuildSbom streams the CycloneDX SBOM for a build id (issue #299
// / ADR-038 Phase 3). `faas build sbom <id>` and the SDK's
// GetBuildsIdSbom surface route through here.
//
// IDOR-safe: every step mirrors getBuildProvenance — Build → Deployment
// → App → AccountID — so a customer cannot infer the existence of
// another customer's build id by timing the response. The 404 surface
// is "no such build" on every negative path so probing returns the
// same answer as a genuinely-missing id.
//
// Three different failure modes, each with its own code so the SDK can
// branch:
//
//   - 404 no such build — id never existed, no build_provenance row,
//     or the build belongs to another account. Standard path.
//   - 503 build_sbom_unavailable — the build row exists and belongs
//     to this account, but imaged's syft populator (pkg/imaged/loop.go)
//     did not land a build_provenance.sbom_storage_key (pre-Phase-3 build,
//     or the populator INSERT was best-effort WARNed). The CLI prints
//     "no SBOM for this build" and exits 1; the customer's branch is
//     "retry after operator rebuilds imaged" not "abort the audit".
//   - 503 with sbom_storage_key set but the file missing on disk —
//     same code (the populator exists in the schema but not on the
//     filesystem; recoverable by re-running imaged).
//
// The SBOM is served with `application/vnd.cyclonedx+json` so external
// tooling (cyclonedx-cli validate, jq's @cdx/manifest formatters) can
// route on the content-type without sniffing the body. The blob is
// streamed with io.Copy — sized SBOMs run to ~50 KB compressed JSON,
// well under the handler heap budget.
func (s *server) getBuildSbom(w http.ResponseWriter, r *http.Request, acct state.Account) {
	id := r.PathValue("id")
	sbomKey, prob := s.resolveSbomKey(r, id, acct)
	if prob != nil {
		api.WriteProblem(w, prob)
		return
	}
	f, err := s.openBuildSBOM(r.Context(), sbomKey)
	if errors.Is(err, errSBOMStorageUnset) {
		api.WriteProblem(w, api.ErrBuildSBOMUnavailable())
		return
	}
	if err != nil {
		if errors.Is(err, os.ErrNotExist) || artifactstorage.IsNotFound(err) {
			api.WriteProblem(w, api.ErrBuildSBOMUnavailable())
			return
		}
		api.WriteProblem(w, api.ErrCapacity("build SBOM unreadable"))
		return
	}
	defer func() { _ = f.Close() }()
	w.Header().Set("Content-Type", "application/vnd.cyclonedx+json")
	w.WriteHeader(http.StatusOK)
	_, _ = io.Copy(w, f)
}

// resolveSbomKey performs the IDOR-safe ownership chain and validates the
// database key before either a local or shared storage backend sees it.
func (s *server) resolveSbomKey(r *http.Request, buildID string, acct state.Account) (string, *api.Problem) {
	notFound := func() (string, *api.Problem) {
		return "", api.NewProblem(http.StatusNotFound, api.CodeNotFound, "Not found", "no such build")
	}
	build, err := s.store.BuildByID(r.Context(), buildID)
	if err != nil {
		return notFound()
	}
	dep, err := s.store.DeploymentByID(r.Context(), build.DeploymentID)
	if err != nil {
		return notFound()
	}
	app, err := s.store.AppByID(r.Context(), dep.AppID)
	if err != nil || app.AccountID != acct.ID {
		return notFound()
	}
	prov, err := s.store.BuildProvenanceByBuildID(r.Context(), build.ID)
	if err != nil || prov.SBOMStorageKey == "" {
		return "", api.ErrBuildSBOMUnavailable()
	}
	clean, ok := cleanSBOMKey(prov.SBOMStorageKey)
	if !ok {
		return "", api.ErrBuildSBOMUnavailable()
	}
	return clean, nil
}

// errSBOMStorageUnset means apid has neither SBOM storage nor a local root.
var errSBOMStorageUnset = errors.New("apid: SBOM storage is not configured")

// cleanSBOMKey validates a database SBOM key before any storage backend
// sees it: relative, inside the root.
func cleanSBOMKey(key string) (string, bool) {
	clean := filepath.Clean(key)
	if strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "..") || clean == "." {
		return "", false
	}
	return clean, true
}

// openBuildSBOM opens a validated SBOM key from shared storage, or from the
// local root on a single box.
func (s *server) openBuildSBOM(ctx context.Context, key string) (io.ReadCloser, error) {
	if s.sbomStorage != nil {
		return s.sbomStorage.Get(ctx, key)
	}
	if s.sbomRoot != "" {
		return os.Open(filepath.Join(s.sbomRoot, key)) //nolint:forbidigo // trusted root + validated database key; single-box compatibility fallback
	}
	return nil, errSBOMStorageUnset
}

// policyPtrFromReq converts the wire DTO `*api.ScalingPolicy` to the
// state-layer `*state.ScalingPolicy`. Returns nil when the DTO is
// nil (the "don't touch the column" case — UpdateAppParams.Set bit
// is the canonical signal). The conversion is a struct-by-struct
// copy because the two types must NOT alias. With the pointer-
// Target shape on both sides the inner field copies 1:1.
//
// `req.SetScalingPolicy` (the boolean bit on UpdateAppRequest) is
// the load-bearing signal: `req.ScalingPolicy == nil` with
// Set=false means "don't touch the column"; `req.ScalingPolicy ==
// nil` with Set=true means "explicit zero policy" (which is the
// canonical "scale to zero" form). The handler's caller contract
// pins Set=true whenever a non-nil policy is supplied; the
// validateUpdateApp gate ensures the in-memory state is consistent.
func policyPtrFromReq(req *api.UpdateAppRequest) *state.ScalingPolicy {
	if req == nil || req.ScalingPolicy == nil {
		return nil
	}
	sp := req.ScalingPolicy
	out := &state.ScalingPolicy{
		MinInstances:            sp.MinInstances,
		MaxInstances:            sp.MaxInstances,
		ScaleOutCooldownS:       sp.ScaleOutCooldownS,
		ScaleInCooldownS:        sp.ScaleInCooldownS,
		ConcurrencyOverflow:     sp.ConcurrencyOverflow,
		MaxQueueWaitMS:          sp.MaxQueueWaitMS,
		MaxQueueDepth:           sp.MaxQueueDepth,
		WakeMaxQueueDepth:       sp.WakeMaxQueueDepth,
		WakeMaxQueueWaitSeconds: sp.WakeMaxQueueWaitSeconds,
		PerInstanceConcurrency:  sp.PerInstanceConcurrency,
		SpareInstances:          sp.SpareInstances,
	}
	if sp.Target != nil {
		out.Target = &state.ScalingTarget{
			Metric: sp.Target.Metric,
			Value:  sp.Target.Value,
			Name:   sp.Target.Name,
			Labels: sp.Target.Labels,
		}
	}
	// ADR-194 targets, ADR-195 schedules. These were absent here for the
	// life of both features: the handler accepted them, validated them,
	// returned 200 — and dropped them on the floor, so a policy written
	// through PATCH /v1/apps/{slug} reached the scheduler with no
	// multi-signal targets and no schedules at all. Nothing caught it
	// because every unit test builds the state policy directly and the
	// store conformance case calls UpdateApp, both of which bypass this
	// function. See TestPolicyRoundTrip_CarriesEveryField below, which
	// fails if a field is added to either type without being copied here.
	for _, t := range sp.Targets {
		out.Targets = append(out.Targets, state.ScalingTarget{
			Metric: t.Metric, Value: t.Value, Name: t.Name, Labels: t.Labels,
		})
	}
	out.Timezone = sp.Timezone
	for _, sched := range sp.Schedules {
		out.Schedules = append(out.Schedules, state.ScalingSchedule{
			Cron: sched.Cron, DurationS: sched.DurationS, MinInstances: sched.MinInstances,
		})
	}
	return out
}

// derefIntSlice returns the pointed-to slice, or nil.
func derefIntSlice(p *[]int) []int {
	if p == nil {
		return nil
	}
	return *p
}

func appRenameWriteProblem(err error, newSlug string) *api.Problem {
	if errors.Is(err, state.ErrConflict) {
		return api.NewProblem(http.StatusConflict, api.CodeAppRenameFailed, "Slug taken", fmt.Sprintf("another app already uses slug %q", newSlug))
	}
	if errors.Is(err, state.ErrNotFound) {
		return api.NewProblem(http.StatusNotFound, api.CodeNotFound, "App not found", "no app with the given slug exists")
	}
	return trafficproblem.Policy(err, api.ErrCapacity("could not rename app"))
}

func (s *server) notifyAppRenamed(ctx context.Context, acct state.Account, updated state.App, oldSlug, newSlug string) {
	// F-04: renamed emit now carries app_id. The old appsRoot/<oldSlug>/
	// directory becomes orphan (renamed app is the new slug); the cleanup
	// is left to imaged's GC, which removes stale snapshot rows and their
	// files. We do NOT scrub the old slug directory on rename — that
	// race-conditions with concurrent deploys that still reference the
	// old slug in their deployment.app_id-to-slug lookup.
	_ = s.notif.Notify(ctx, db.NotifyAppChanged,
		string(safetext.JSONObject(struct {
			Kind  string `json:"kind"`
			AppID string `json:"app_id"`
			From  string `json:"from"`
			To    string `json:"to"`
		}{Kind: "renamed", AppID: updated.ID, From: oldSlug, To: newSlug})))
	// CodeQL go/log-injection (CWE-117): oldSlug came from the
	// apps.slug column (regex-validated at create) and newSlug
	// passed the same validSlug check on this request's body. Wrap
	// both so a future relax of validSlug (or a hostile migration)
	// cannot smuggle CR/LF into the audit line.
	s.log.Info("app renamed", "app", updated.ID, "from", logsanitize.Field(oldSlug), "to", logsanitize.Field(newSlug), "account", acct.ID)
}

// appUpdateUnavailable is the fallback refusal of an app update that failed
// for a reason the customer cannot fix. A control-plane database that did
// not answer in time gets its own detail and a Retry-After: Hunt 32 H32-56
// saw "Briefly at capacity — could not update app" for a deadline exceeded
// while the CP database was slow, which read like a quota.
func appUpdateUnavailable(err error) *api.Problem {
	if errors.Is(err, context.DeadlineExceeded) {
		return api.ErrCapacity("the control plane did not answer in time; the app was not changed, retry shortly").
			WithHeader("Retry-After", "5")
	}
	return api.ErrCapacity("could not update app")
}

// writeFutureUsageMonth refuses a month that has not started. `billing usage
// summary --month 2099-01` answered zero usage with "Included: 0 GB-hours",
// an allowance no plan has, because no plan history reaches that month
// (prod hunt r69).
func writeFutureUsageMonth(w http.ResponseWriter, month time.Time, monthStr string) bool {
	current := time.Now().UTC().Format("2006-01")
	if month.Format("2006-01") <= current {
		return false
	}
	api.WriteProblem(w, api.NewProblem(http.StatusBadRequest, api.CodeValidation,
		"Bad month", fmt.Sprintf("month %s has not started; the latest month with usage is %s", monthStr, current)))
	return true
}

// egressAllowlistParseError explains an entry that is not a CIDR prefix.
func egressAllowlistParseError(raw string) error {
	if addr, err := netip.ParseAddr(raw); err == nil {
		bits := 32
		if !addr.Is4() {
			bits = 128
		}
		return fmt.Errorf("entries are CIDR prefixes; write %s/%d for one address", addr, bits)
	}
	return errors.New("entries are CIDR prefixes such as 203.0.113.0/24, not hostnames; names your app resolves are already reachable on the allowed ports")
}
