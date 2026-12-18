package main

import (
	"context"
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
)

// manifestDeriveRuleClient replaces the derive rules a manifest set on a
// bucket (ADR-20261207225454).
type manifestDeriveRuleClient interface {
	PutObjectDeriveRules(context.Context, string, string, api.ObjectDeriveRulesRequest) (api.ObjectDeriveRules, error)
}

// reconcileManifestBucketRules applies a bucket entry's triggers and derive
// rules after its binding exists.
func reconcileManifestBucketRules(ctx context.Context, client manifestObjectStorageClient, slug string, plan manifestObjectStorageBindingPlan) error {
	if err := reconcileManifestComputeTriggers(ctx, client, slug, plan); err != nil {
		return err
	}
	return reconcileManifestDeriveRules(ctx, client, slug, plan)
}

// reconcileManifestDeriveRules makes the rules the manifest set match the
// entry's derive list. Rules set with `gregale bucket derive set` stay; a
// name clash with one fails the deploy instead of replacing it.
func reconcileManifestDeriveRules(ctx context.Context, client manifestObjectStorageClient, slug string, plan manifestObjectStorageBindingPlan) error {
	if plan.dependency.Derive == nil {
		return nil
	}
	st, ok := client.(manifestDeriveRuleClient)
	if !ok {
		return fmt.Errorf("derive rule reconciliation is unavailable")
	}
	rules := *plan.dependency.Derive
	if _, err := st.PutObjectDeriveRules(ctx, slug, plan.bucket.ID, api.ObjectDeriveRulesRequest{Rules: rules, ManagedBy: api.ObjectDeriveManagedByManifest}); err != nil {
		return fmt.Errorf("bucket %q: reconcile derive rules: %w", plan.bucket.Name, err)
	}
	if !jsonOutput && len(rules) > 0 {
		_, _ = fmt.Fprintf(osStdout, "  ✓ %s: bucket %s renders %d derive rule(s)\n", slug, plan.bucket.Name, len(rules))
	}
	return nil
}
