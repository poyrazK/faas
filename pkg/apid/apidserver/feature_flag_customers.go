package apidserver

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/flags"
	"github.com/onebox-faas/faas/pkg/state"
)

// ADR-20261217171317: flag rules name customers by ref:EXTERNAL_REF as well
// as UUID, resolved here so the stored configuration keeps UUIDs (§2), and
// gregale.tenant_plan conditions must name plans the account has (§1).

// prepareFlagCustomers resolves customer references in rules and groups and
// checks tenant plan names, for the configuration's owning account. It edits
// cfg in place.
func (s *server) prepareFlagCustomers(ctx context.Context, accountID string, cfg *flags.Config) *api.Problem {
	resolved := map[string]string{}
	resolve := func(id string) (string, *api.Problem) {
		ref, ok := strings.CutPrefix(id, "ref:")
		if !ok {
			return id, nil
		}
		if out, done := resolved[ref]; done {
			return out, nil
		}
		if len(resolved) >= api.FlagsMaxCustomerRefsPerUpdate {
			return "", api.ErrValidation(fmt.Sprintf("a flags update may name at most %d distinct ref: customers", api.FlagsMaxCustomerRefsPerUpdate))
		}
		resolver, ok := s.store.(state.PlatformTenantExternalRefResolver)
		if !ok {
			return "", api.ErrInternal("platform tenants are unavailable")
		}
		tenant, err := resolver.ResolvePlatformTenantExternalRef(ctx, accountID, ref)
		if errors.Is(err, state.ErrNotFound) || err == nil && tenant.Status != state.PlatformTenantActive {
			return "", api.ErrValidation(fmt.Sprintf("customer %s is not an active platform customer of this account", id))
		}
		if err != nil {
			return "", api.ErrInternal("platform tenants are unavailable")
		}
		resolved[ref] = tenant.ID
		return tenant.ID, nil
	}
	for i := range cfg.Flags {
		for j := range cfg.Flags[i].Rules {
			customers := cfg.Flags[i].Rules[j].Customers
			for k, id := range customers {
				var p *api.Problem
				if customers[k], p = resolve(id); p != nil {
					return p
				}
			}
		}
	}
	for name, members := range cfg.Groups {
		for k, id := range members {
			var p *api.Problem
			if members[k], p = resolve(id); p != nil {
				return p
			}
		}
		cfg.Groups[name] = members
	}
	return s.checkFlagTenantPlans(ctx, accountID, *cfg)
}

// checkFlagTenantPlans refuses gregale.tenant_plan values that name no plan
// of the account, so a typo does not silently match nobody.
func (s *server) checkFlagTenantPlans(ctx context.Context, accountID string, cfg flags.Config) *api.Problem {
	missing, p := s.missingTenantPlans(ctx, accountID, flags.TenantPlanPlans(cfg))
	if p != nil {
		return p
	}
	if len(missing) > 0 {
		return api.ErrValidation(fmt.Sprintf("gregale.tenant_plan names no tenant plan of this account: %s", strings.Join(missing, ", ")))
	}
	return nil
}

// missingTenantPlans returns the names that are no tenant plan of the
// account.
func (s *server) missingTenantPlans(ctx context.Context, accountID string, names []string) ([]string, *api.Problem) {
	if len(names) == 0 {
		return nil, nil
	}
	plans, ok := s.store.(state.PlatformTenantPlanStore)
	if !ok {
		return nil, api.ErrInternal("tenant plans are unavailable")
	}
	list, err := plans.ListPlatformTenantPlans(ctx, accountID)
	if err != nil {
		return nil, api.ErrInternal("tenant plans are unavailable")
	}
	have := make(map[string]bool, len(list))
	for _, p := range list {
		have[p.Name] = true
	}
	var missing []string
	for _, n := range names {
		if !have[n] {
			missing = append(missing, n)
		}
	}
	return missing, nil
}

// flagRulesNamingTenantPlan lists "project/environment: flag" for enabled
// flags whose rules name the plan, across the account's latest
// configurations; at most limit entries. ok is false when the store cannot
// say.
func (s *server) flagRulesNamingTenantPlan(ctx context.Context, accountID, plan string, limit int) ([]string, bool) {
	reader, ok := s.store.(state.FlagCustomerReader)
	if !ok {
		return nil, false
	}
	configs, err := reader.FeatureFlagLatestConfigs(ctx, accountID, api.FlagsMaxEnvironmentsScanned)
	if err != nil {
		return nil, false
	}
	var out []string
	for _, c := range configs {
		for _, f := range c.Version.Flags {
			// Disabled flags count too: saving any of the environment's flags
			// checks every rule, and enabling one does not re-check.
			if !flagNamesTenantPlan(f, plan) {
				continue
			}
			out = append(out, fmt.Sprintf("%s/%s: %s", c.ProjectSlug, c.EnvironmentSlug, f.Key))
			if len(out) >= limit {
				return out, true
			}
		}
	}
	return out, true
}

func flagNamesTenantPlan(f flags.Flag, plan string) bool {
	for _, name := range flags.TenantPlanPlans(flags.Config{Flags: []flags.Flag{f}}) {
		if name == plan {
			return true
		}
	}
	return false
}

// resolveFlagCustomerRef turns a ref:EXTERNAL_REF customer into its tenant
// UUID for inspect, request evidence and outcomes (ADR-20261217171317 §2);
// any other value passes through. It writes the problem and answers false
// when the reference is not a customer of the account.
func (s *server) resolveFlagCustomerRef(w http.ResponseWriter, r *http.Request, accountID, id string) (string, bool) {
	ref, isRef := strings.CutPrefix(id, "ref:")
	if !isRef {
		return id, true
	}
	resolver, ok := s.store.(state.PlatformTenantExternalRefResolver)
	if !ok {
		api.WriteProblem(w, api.ErrInternal("tenant store unavailable"))
		return "", false
	}
	tenant, err := resolver.ResolvePlatformTenantExternalRef(r.Context(), accountID, ref)
	if err != nil {
		writeFeatureFlagLookupError(w, err, fmt.Sprintf("customer %s is not a platform customer of this account", id))
		return "", false
	}
	return tenant.ID, true
}

// inspectCustomerAttributes adds what the gateway stamps for a verified
// customer, its tenant plan and cohorts now, to the attributes an inspect
// request simulates (ADR-20261217171317 amendment 1). A supplied value wins,
// and only attributes the configuration's rules use are read.
func (s *server) inspectCustomerAttributes(ctx context.Context, environmentID string, req inspectFeatureFlagRequest, defs []flags.Flag) (map[string]string, error) {
	reader, ok := s.store.(state.FlagCustomerReader)
	if req.CustomerID == "" || !ok {
		return req.Attributes, nil
	}
	needs := func(attribute string) bool {
		if _, supplied := req.Attributes[attribute]; supplied {
			return false
		}
		return slices.ContainsFunc(defs, func(f flags.Flag) bool {
			return slices.ContainsFunc(f.Rules, func(rule flags.Rule) bool {
				return slices.ContainsFunc(rule.Attributes, func(c flags.Condition) bool { return c.Attribute == attribute })
			})
		})
	}
	out := maps.Clone(req.Attributes)
	if out == nil {
		out = map[string]string{}
	}
	if needs(flags.AttributeTenantPlan) {
		plan, err := reader.FlagTenantPlanForCustomer(ctx, req.CustomerID)
		if err != nil {
			return nil, err
		}
		out[flags.AttributeTenantPlan] = cmp.Or(plan, flags.TenantPlanNone)
	}
	if needs(flags.AttributeCohort) {
		cohorts, err := reader.FlagCohortsForCustomer(ctx, environmentID, req.CustomerID)
		if err != nil {
			return nil, err
		}
		out[flags.AttributeCohort] = flags.FormatCohorts(cohorts)
	}
	return out, nil
}

// withFlagCustomerQuery resolves a ref: customer_id query parameter in place.
func (s *server) withFlagCustomerQuery(w http.ResponseWriter, r *http.Request, accountID string) (*http.Request, bool) {
	q := r.URL.Query()
	id, ok := s.resolveFlagCustomerRef(w, r, accountID, q.Get("customer_id"))
	if !ok || id == q.Get("customer_id") {
		return r, ok
	}
	q.Set("customer_id", id)
	r = r.Clone(r.Context())
	r.URL.RawQuery = q.Encode()
	return r, true
}
