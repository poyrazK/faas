package release

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/api/canary"
	"github.com/onebox-faas/faas/pkg/state"
	"github.com/onebox-faas/faas/pkg/state/optional"
)

const audienceDocs = "https://gregale.dev/docs/rollouts#start-with-chosen-customers"

// audienceRefPrefix names a customer by its external reference.
const audienceRefPrefix = "ref:"

// AudienceRequested reports whether a canary asks for a customer stage.
func AudienceRequested(spec *api.CanaryPresetSpec) bool { return spec != nil && spec.Audience != nil }

// ReservedFieldsProblem refuses ladder fields only apid writes: a client that
// set them would skip the checks PrepareAudience makes.
func ReservedFieldsProblem(spec *api.CanaryPresetSpec) *api.Problem {
	if spec != nil && canary.ReservedStage(spec.Stages) {
		return audienceProblem("canary stages cannot set audience or min_duration; put the audience beside preset")
	}
	return nil
}

func audienceProblem(detail string) *api.Problem {
	return api.ErrValidation(detail).WithDocs(audienceDocs)
}

// PrepareAudience turns a requested audience into the ladder the deployment
// stores (ADR-20261224150000): a customer stage, then the chosen preset. It
// edits req in place, so every later step sees an ordinary custom canary.
func PrepareAudience(ctx context.Context, store any, log *slog.Logger, app state.App, req *api.CreateDeploymentRequest) *api.Problem {
	if p := ReservedFieldsProblem(req.Canary); p != nil || !AudienceRequested(req.Canary) {
		return p
	}
	if req.TrafficPercent != nil {
		return audienceProblem("traffic_percent and a canary audience are mutually exclusive rollout policies")
	}
	preset, p := audienceLadder(req.Canary)
	if p != nil {
		return p
	}
	duration, p := audienceDuration(req.Canary.Audience.Duration)
	if p != nil {
		return p
	}
	audience, p := cleanAudience(req.Canary.Audience.Audience)
	if p != nil {
		return p
	}
	lookups := audienceLookups{store: store, log: log, app: app}
	if p := lookups.eligible(ctx, req); p != nil {
		return p
	}
	if audience.Customers, p = lookups.customers(ctx, audience.Customers); p != nil {
		return p
	}
	if p := lookups.plans(ctx, audience.Plans); p != nil {
		return p
	}
	if p := lookups.cohorts(ctx, audience.Cohorts); p != nil {
		return p
	}
	req.Canary = &api.CanaryPresetSpec{Preset: "custom", Stages: canary.WithAudience(preset, audience, duration)}
	return nil
}

// audienceLadder resolves the ladder that follows the customer stage.
func audienceLadder(spec *api.CanaryPresetSpec) (canary.Preset, *api.Problem) {
	switch spec.Preset {
	case "none":
		return canary.Preset{}, audienceProblem("a canary audience needs a canary after it; choose a preset other than none")
	case "custom":
		preset, err := canary.LookupCustomPreset(spec.Stages)
		if err != nil {
			return canary.Preset{}, api.ErrInvalidCanaryPreset(err.Error())
		}
		if preset.Stages[0].Percent == 0 {
			return canary.Preset{}, audienceProblem("the first stage after a canary audience must be above 0%")
		}
		return preset, nil
	}
	name := spec.Preset
	if name == "" {
		name = api.DefaultReleaseCanaryPreset
	}
	preset, ok := canary.LookupPreset(name)
	if !ok {
		return canary.Preset{}, api.ErrInvalidCanaryPreset(name)
	}
	return preset, nil
}

func audienceDuration(raw string) (time.Duration, *api.Problem) {
	if raw == "" {
		return api.CanaryAudienceDefaultDuration, nil
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d < api.CanaryAudienceMinDuration || d > api.CanaryAudienceMaxDuration {
		return 0, audienceProblem(fmt.Sprintf("canary audience duration %q must be a duration from %s to %s, such as 1h",
			raw, api.CanaryAudienceMinDuration, api.CanaryAudienceMaxDuration))
	}
	return d, nil
}

// cleanAudience trims, de-duplicates and bounds the lists.
func cleanAudience(in canary.Audience) (canary.Audience, *api.Problem) {
	var out canary.Audience
	for _, list := range []struct {
		name string
		in   []string
		out  *[]string
		max  int
	}{
		{"customers", in.Customers, &out.Customers, api.CanaryAudienceMaxCustomers},
		{"plans", in.Plans, &out.Plans, api.CanaryAudienceMaxPlans},
		{"cohorts", in.Cohorts, &out.Cohorts, api.CanaryAudienceMaxCohorts},
	} {
		for _, value := range list.in {
			value = strings.TrimSpace(value)
			if value == "" {
				return out, audienceProblem("canary audience " + list.name + " must not contain an empty value")
			}
			if !slices.Contains(*list.out, value) {
				*list.out = append(*list.out, value)
			}
		}
		if len(*list.out) > list.max {
			return out, audienceProblem(fmt.Sprintf("a canary audience takes at most %d %s; got %d", list.max, list.name, len(*list.out)))
		}
	}
	if out.Empty() {
		return out, audienceProblem("a canary audience needs at least one customer, plan or cohort")
	}
	return out, nil
}

type audienceLookups struct {
	store any
	log   *slog.Logger
	app   state.App
}

func (l audienceLookups) unavailable(what string, err error) *api.Problem {
	l.log.Error("canary audience: "+what, "app_id", l.app.ID, "err", err)
	return api.ErrInternal("Gregale could not check this canary's audience.").WithHint("Retry in a moment.")
}

// eligible refuses releases a customer stage cannot work for.
func (l audienceLookups) eligible(ctx context.Context, req *api.CreateDeploymentRequest) *api.Problem {
	scope := policyScope(req)
	switch mode := l.app.Manifest.ExecutionMode; {
	case l.app.PreviewOfSlug != "" || !state.IsProductionScope(scope):
		return audienceProblem("a canary audience is for production releases")
	case mode != "" && mode != api.ExecutionModeRequest:
		return audienceProblem("a canary audience is for request apps; services, workers and jobs roll out behind readiness checks")
	}
	lookup, ok := l.store.(policyStore)
	if !ok {
		return l.unavailable("live deployments", errors.New("store has no deployment lookup"))
	}
	if _, err := lookup.LiveDeploymentForScope(ctx, l.app.ID, scope); errors.Is(err, state.ErrNotFound) {
		return audienceProblem("this is the app's first production release, so nobody else could be served during a customer stage; deploy it without an audience")
	} else if err != nil {
		return l.unavailable("read live deployment", err)
	}
	if l.app.ProjectID == "" {
		return nil
	}
	releases, ok := optional.As[state.ProjectReleaseSetReader](l.store)
	if !ok {
		return nil
	}
	_, err := releases.ActiveProjectReleaseSet(ctx, l.app.AccountID, l.app.ProjectID, "production")
	if err == nil {
		return audienceProblem("this app is served through a project release, whose apps switch together; a canary audience works on apps released on their own")
	}
	if !errors.Is(err, state.ErrNotFound) {
		return l.unavailable("read project release", err)
	}
	return nil
}

// customers resolves references to tenant IDs and checks that every customer
// is an active one of the app's account.
func (l audienceLookups) customers(ctx context.Context, names []string) ([]string, *api.Problem) {
	var out []string
	for _, name := range names {
		tenant, err := l.customer(ctx, name)
		if errors.Is(err, state.ErrNotFound) || err == nil && tenant.Status != state.PlatformTenantActive {
			return nil, audienceProblem(fmt.Sprintf("customer %s is not an active platform customer of this account", name))
		}
		if err != nil {
			return nil, l.unavailable("read customer", err)
		}
		if !slices.Contains(out, tenant.ID) {
			out = append(out, tenant.ID)
		}
	}
	return out, nil
}

func (l audienceLookups) customer(ctx context.Context, name string) (state.PlatformTenant, error) {
	if ref, ok := strings.CutPrefix(name, audienceRefPrefix); ok {
		resolver, ok := optional.As[state.PlatformTenantExternalRefResolver](l.store)
		if !ok {
			return state.PlatformTenant{}, errors.New("store has no customer reference lookup")
		}
		return resolver.ResolvePlatformTenantExternalRef(ctx, l.app.AccountID, ref)
	}
	id, err := uuid.Parse(name)
	if err != nil {
		return state.PlatformTenant{}, state.ErrNotFound
	}
	tenants, ok := optional.As[state.PlatformTenantStore](l.store)
	if !ok {
		return state.PlatformTenant{}, errors.New("store has no customer lookup")
	}
	return tenants.GetPlatformTenant(ctx, l.app.AccountID, id.String())
}

func (l audienceLookups) plans(ctx context.Context, names []string) *api.Problem {
	if len(names) == 0 {
		return nil
	}
	store, ok := optional.As[state.PlatformTenantPlanStore](l.store)
	if !ok {
		return l.unavailable("customer plans", errors.New("store has no customer plans"))
	}
	have, err := store.ListPlatformTenantPlans(ctx, l.app.AccountID)
	if err != nil {
		return l.unavailable("read customer plans", err)
	}
	for _, name := range names {
		if !slices.ContainsFunc(have, func(p state.PlatformTenantPlan) bool { return p.Name == name }) {
			return audienceProblem(fmt.Sprintf("this account has no customer plan named %q", name))
		}
	}
	return nil
}

func (l audienceLookups) cohorts(ctx context.Context, keys []string) *api.Problem {
	if len(keys) == 0 {
		return nil
	}
	if l.app.ProjectID == "" {
		return audienceProblem("cohorts belong to a project environment, and this app is in no project")
	}
	cohorts, ok := optional.As[state.AnalyticsCohortStore](l.store)
	environments, found := optional.As[environmentReader](l.store)
	if !ok || !found {
		return l.unavailable("cohorts", errors.New("store has no cohorts"))
	}
	env, err := environments.ProjectEnvironmentBySlug(ctx, l.app.AccountID, l.app.ProjectID, "production")
	if err != nil && !errors.Is(err, state.ErrNotFound) {
		return l.unavailable("read project environment", err)
	}
	for _, key := range keys {
		if err == nil {
			_, err = cohorts.GetAnalyticsCohort(ctx, env.ID, key)
		}
		if errors.Is(err, state.ErrNotFound) {
			return audienceProblem(fmt.Sprintf("the project's production environment has no cohort named %q", key))
		}
		if err != nil {
			return l.unavailable("read cohort", err)
		}
	}
	return nil
}

type environmentReader interface {
	ProjectEnvironmentBySlug(ctx context.Context, accountID, projectID, slug string) (state.ProjectEnvironment, error)
}

// AudienceAdvanceProblem refuses a worker's advance out of a customer stage
// without the requests the stage waits for, so an older meterd, which would
// advance on its timer, cannot end the stage early.
func AudienceAdvanceProblem(current canary.Stage, decision *api.RolloutDecision) *api.Problem {
	if current.Audience == nil || decision != nil && (decision.Rule == api.RolloutRuleAdvanceNoPredecessor ||
		decision.Rule == api.RolloutRuleAdvanceHealthy && decision.Candidate != nil && decision.Candidate.Requests >= api.CanaryAudienceMinRequests) {
		return nil
	}
	return audienceProblem(fmt.Sprintf("a customer stage ends after at least %d requests from the chosen customers", api.CanaryAudienceMinRequests))
}

// AudienceView is a deployment's audience for the API; nil without one.
func AudienceView(d state.Deployment) *canary.AudienceRequest {
	stage, ok := d.CanaryAudience()
	if !ok {
		return nil
	}
	return &canary.AudienceRequest{Audience: *stage.Audience, Duration: stage.Duration}
}
