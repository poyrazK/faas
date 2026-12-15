package state

import (
	"context"
	"time"
)

// A developer environment's build prefers the app's owner node
// (ADR-20261204195146 §1). The owner's schedd primes the app and verifies its
// layer from its own node's storage, and imaged hands a layer off before its
// upload only when it made the layer on that node. For the builders' affinity
// grace such a build is claimable only by the owner node's builderd, in place
// of the cache affinity other builds use; after the grace any node claims it.
//
// The preference applies only while dev_layer_upload_async_enabled is on: the
// caller opts in per claim with WithDeveloperBuildOwnerAffinity. Otherwise a
// developer build keeps the cache affinity, so a busy owner node never delays
// it.

type developerBuildOwnerAffinityKey struct{}

// WithDeveloperBuildOwnerAffinity makes the affinity claims under ctx prefer a
// developer build's owner node.
func WithDeveloperBuildOwnerAffinity(ctx context.Context, on bool) context.Context {
	return context.WithValue(ctx, developerBuildOwnerAffinityKey{}, on)
}

func developerBuildOwnerAffinity(ctx context.Context) bool {
	on, _ := ctx.Value(developerBuildOwnerAffinityKey{}).(bool)
	return on
}

// developerBuildOwnerSQL names the owner node of the build's app when $4 (the
// opt-in) is true and the build is a developer environment's own deployment
// (DeveloperPrimeEligible), and NULL otherwise. It is evaluated with b
// (builds) and d (deployments) in scope.
const developerBuildOwnerSQL = `(select cn.name
		     from apps da
		     join compute_nodes cn on cn.id = da.node_id
		    where $4::boolean
		      and da.id = d.app_id
		      and coalesce(da.preview_of_slug, '') <> ''
		      and coalesce(da.preview_pr_number, 0) = 0
		      and coalesce(d.reason, '') not in ('` + EnvironmentBranchSeedReason + `', '` + EnvironmentBranchDeploymentReason + `'))`

// developerBuildOwnerNodeLocked mirrors developerBuildOwnerSQL: the owner
// node's name, and whether the build is a developer build with an owner node.
func (m *MemStore) developerBuildOwnerNodeLocked(build Build) (string, bool) {
	dep, ok := m.deployments[build.DeploymentID]
	if !ok {
		return "", false
	}
	app, ok := m.apps[dep.AppID]
	if !ok || !DeveloperPrimeEligible(app, dep) || app.NodeID == "" {
		return "", false
	}
	node, ok := m.computeNodes[app.NodeID]
	if !ok || node.Name == "" {
		return "", false
	}
	return node.Name, true
}

// developerBuildEligibleOnNodeLocked reports whether nodeID may claim a
// developer build now, and whether the build is one (ok false leaves the
// decision to the cache affinity).
func (m *MemStore) developerBuildEligibleOnNodeLocked(ctx context.Context, build Build, nodeID string, affinityGrace time.Duration, now time.Time) (eligible, ok bool) {
	if !developerBuildOwnerAffinity(ctx) {
		return false, false
	}
	owner, ok := m.developerBuildOwnerNodeLocked(build)
	if !ok {
		return false, false
	}
	return owner == nodeID || !build.EnqueuedAt.After(now.Add(-affinityGrace)), true
}
