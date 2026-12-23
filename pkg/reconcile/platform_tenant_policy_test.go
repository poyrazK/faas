package reconcile

import (
	"context"
	"errors"
	"testing"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/reposcan"
	"github.com/onebox-faas/faas/pkg/state"
)

func TestReconcilePlatformTenantPolicyLifecycle(t *testing.T) {
	ctx := context.Background()
	store := newFakeStore()
	_, project := seedProject(t, store, state.ProjectScanSourceCompose, "main")
	svc := NewService(store, newFakeAuditor(store), nil)
	for _, tc := range []struct {
		name    string
		policy  *bool
		command []string
		want    bool
	}{
		{name: "create protected", policy: reconcileTenantBool(true), want: true},
		{name: "omit on no-op", want: true},
		{name: "omit on update", command: []string{"serve"}, want: true},
		{name: "explicit disable", policy: reconcileTenantBool(false), command: []string{"serve"}},
		{name: "explicit enable", policy: reconcileTenantBool(true), command: []string{"serve"}, want: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scan := reposcan.Result{Tier: reposcan.TierCompose, Workloads: []reposcan.Workload{
				{Name: "customer-api", Class: reposcan.ClassHTTP, Tier: reposcan.TierCompose, Source: "compose.yaml: customer-api",
					Command: tc.command, PlatformTenantRequired: tc.policy},
			}}
			if _, err := svc.Reconcile(ctx, project, scan, "sha", "main", nil); err != nil {
				t.Fatal(err)
			}
			apps, err := store.AppsForProject(ctx, project.AccountID, project.ID)
			if err != nil || len(apps) != 1 {
				t.Fatalf("apps = %+v, err = %v", apps, err)
			}
			if apps[0].PlatformTenantRequired != tc.want {
				t.Fatalf("policy = %v, want %v", apps[0].PlatformTenantRequired, tc.want)
			}
		})
	}
}

// TestReconcilePlatformTenantPolicyOnFreePlan pins ADR-20261210122852
// amendment 3: Free registers flag customers, so a Free project may require
// a platform tenant; an unknown plan still may not.
func TestReconcilePlatformTenantPolicyOnFreePlan(t *testing.T) {
	scan := reposcan.Result{Tier: reposcan.TierCompose, Workloads: []reposcan.Workload{
		{Name: "customer-api", Tier: reposcan.TierCompose, Source: "compose.yaml: customer-api", PlatformTenantRequired: reconcileTenantBool(true)},
	}}
	if _, err := reconcilePlatformTenantPolicy(t, api.PlanFree, scan); err != nil {
		t.Fatalf("Free tenant policy: %v", err)
	}
	_, err := reconcilePlatformTenantPolicy(t, api.Plan("unknown"), scan)
	var problem *api.APIError
	if !errors.As(err, &problem) || problem.Problem.Status != 402 {
		t.Fatalf("unknown plan tenant policy: %v", err)
	}
}

func reconcilePlatformTenantPolicy(t *testing.T, plan api.Plan, scan reposcan.Result) (any, error) {
	t.Helper()
	store := newFakeStore()
	store.accountPlan = plan
	_, project := seedProject(t, store, state.ProjectScanSourceCompose, "main")
	return NewService(store, newFakeAuditor(store), nil).Plan(context.Background(), project, scan, "sha", "main", nil)
}

func reconcileTenantBool(v bool) *bool { return &v }
