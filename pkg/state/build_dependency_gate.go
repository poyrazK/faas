package state

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
)

// BuildDependencyGate freezes a migration's selected deployments. It is checked
// before cache lookup and slot allocation, independently of activation gates.
type BuildDependencyGate struct {
	Dependencies []DeploymentDependencyPin `json:"dependencies"`
	Status       string                    `json:"status"`
	Code         string                    `json:"code,omitempty"`
	Blocker      string                    `json:"blocker,omitempty"`
	DeadlineAt   time.Time                 `json:"deadline_at"`
	CheckAfter   time.Time                 `json:"check_after"`
}

type BuildDependencyGateStore interface {
	// CheckBuildDependencies also defers a pending, matching running claim back to
	// the queue in the same transaction. It never sleeps or occupies a VM slot.
	CheckBuildDependencies(context.Context, Build, time.Time) (*BuildDependencyGate, error)
}

func newBuildDependencyGate(candidate Deployment, pins []DeploymentDependencyPin, now time.Time) (*BuildDependencyGate, error) {
	if len(pins) == 0 {
		return nil, nil
	}
	// A migration's API pins wait in the default scope; image pins
	// (ADR-20261209221722) come from a project apply into any environment.
	imagesOnly := !slices.ContainsFunc(pins, func(p DeploymentDependencyPin) bool { return p.Kind != DependencyPinImage })
	if len(pins) > api.ProjectMigrationMaxServices || (!imagesOnly && (candidate.EnvironmentWorkloadHeld() || normalizedDeploymentScope(candidate.Scope) != api.DefaultEnvScope)) ||
		(candidate.Kind != DeploymentKindTarball && candidate.Kind != DeploymentKindDockerfile && candidate.Kind != DeploymentKindGitHub) {
		return nil, ErrInvalidArgument
	}
	seen := map[DeploymentDependencyPin]bool{}
	for _, p := range pins {
		key := DeploymentDependencyPin{Service: p.Service, Kind: p.Kind}
		if p.Service == "" || (p.Kind != "" && p.Kind != DependencyPinImage) || !validStandardResourceRead(p.AppID, p.DeploymentID) || p.AppID == candidate.AppID || p.DeploymentID == candidate.ID || seen[key] {
			return nil, ErrInvalidArgument
		}
		seen[key] = true
	}
	pins = slices.Clone(pins)
	slices.SortFunc(pins, func(a, b DeploymentDependencyPin) int {
		if c := strings.Compare(a.Service, b.Service); c != 0 {
			return c
		}
		return strings.Compare(a.Kind, b.Kind)
	})
	blocker := "Waiting for the selected API deployments before building."
	if imagesOnly {
		blocker = "Waiting for the services whose images this build reads."
	}
	gate := &BuildDependencyGate{Dependencies: pins, Status: "waiting", Code: "build_dependency_not_ready", Blocker: blocker, DeadlineAt: now.UTC().Add(api.ProjectMigrationBuildWaitTimeout)}
	raw, err := json.Marshal(gate)
	if err != nil || len(raw) > api.ProjectMigrationBuildGateMaxBytes {
		return nil, ErrInvalidArgument
	}
	return gate, nil
}

// BuildDependencyDigest partitions artifacts by the exact upstream deployment
// set. Empty gates preserve legacy cache identities.
func BuildDependencyDigest(gate *BuildDependencyGate) string {
	if gate == nil || len(gate.Dependencies) == 0 {
		return ""
	}
	raw, _ := json.Marshal(gate.Dependencies)
	digest := sha256.Sum256(raw)
	return hex.EncodeToString(digest[:])
}

// buildDependencyTarget is a pinned deployment as a build gate sees it.
type buildDependencyTarget struct {
	Deployment
	// Latest is false once a newer deployment of the app exists in the scope.
	Latest bool
	// Built reports a succeeded build of the deployment.
	Built bool
}

// buildDependencyTimeout fails a gate whose wait expired.
func buildDependencyTimeout(gate *BuildDependencyGate) {
	gate.Status, gate.Code, gate.Blocker = "failed", "build_dependency_timeout", "The API wait expired. Check the connected APIs, then retry the affected migration services."
	if !slices.ContainsFunc(gate.Dependencies, func(p DeploymentDependencyPin) bool { return p.Kind != DependencyPinImage }) {
		gate.Blocker = "The wait for the services whose images this build reads expired. Check their builds, then deploy the project again."
	}
}

// evaluateImagePin applies an image pin (ADR-20261209221722): ready once the
// pinned deployment's build has succeeded. The pin names the exact build, so
// a later deployment of that service does not change what this build reads.
// It reports whether the gate ended.
func evaluateImagePin(gate *BuildDependencyGate, pin DeploymentDependencyPin, target buildDependencyTarget) bool {
	switch {
	case target.ID == "":
		gate.Status, gate.Code, gate.Blocker = "failed", "build_dependency_failed", fmt.Sprintf("Service %q, whose image this build reads, is unavailable. Deploy the project again.", pin.Service)
	case target.Built:
		return false
	case target.Status.IsTerminal():
		gate.Status, gate.Code, gate.Blocker = "failed", "build_dependency_failed", fmt.Sprintf("Service %q did not build, so this build, which reads its image, did not run. Fix its build, then deploy the project again.", pin.Service)
	default:
		gate.Status, gate.Code, gate.Blocker = "waiting", "build_dependency_not_ready", fmt.Sprintf("Waiting for service %q to build the image this build reads.", pin.Service)
		return false
	}
	return true
}

func evaluateBuildDependencies(gate BuildDependencyGate, now time.Time, lookup func(DeploymentDependencyPin) (buildDependencyTarget, error)) (BuildDependencyGate, error) {
	if gate.Status == "failed" {
		return gate, nil
	}
	if gate.Status == "waiting" && !now.Before(gate.DeadlineAt) {
		buildDependencyTimeout(&gate)
		gate.CheckAfter = time.Time{}
		return gate, nil
	}
	gate.Status, gate.Code, gate.Blocker = "ready", "", ""
	for _, pin := range gate.Dependencies {
		target, err := lookup(pin)
		if err != nil {
			return gate, err
		}
		if pin.Kind == DependencyPinImage {
			if evaluateImagePin(&gate, pin, target) {
				return gate, nil
			}
			continue
		}
		dep, latest := target.Deployment, target.Latest
		if dep.ID == "" {
			gate.Status, gate.Code, gate.Blocker = "failed", "build_dependency_failed", fmt.Sprintf("API %q is unavailable. Fix it, then retry the affected migration services.", pin.Service)
			return gate, nil
		}
		if !latest {
			gate.Status, gate.Code, gate.Blocker = "failed", "build_dependency_changed", fmt.Sprintf("API %q changed outside this migration. Review its deployment before starting a new migration.", pin.Service)
			return gate, nil
		}
		if dep.Status.IsTerminal() || dep.ParkedReason != "" {
			gate.Status, gate.Code, gate.Blocker = "failed", "build_dependency_failed", fmt.Sprintf("API %q is unavailable. Fix it, then retry the affected migration services.", pin.Service)
			return gate, nil
		}
		if dep.Status != DeployLive || dep.TrafficPercent != 100 {
			gate.Status, gate.Code, gate.Blocker = "waiting", "build_dependency_not_ready", fmt.Sprintf("Waiting for API %q to be live with all traffic before building.", pin.Service)
		}
	}
	if gate.Status == "waiting" {
		if !now.Before(gate.DeadlineAt) {
			buildDependencyTimeout(&gate)
		} else {
			gate.CheckAfter = now.UTC().Add(api.ProjectMigrationBuildWaitPoll)
		}
	} else {
		gate.CheckAfter = time.Time{}
	}
	return gate, nil
}

func buildGateFromStages(raw json.RawMessage) (*BuildDependencyGate, error) {
	var stages StageState
	if len(raw) == 0 {
		return nil, nil
	}
	err := json.Unmarshal(raw, &stages)
	return stages.BuildDependencyGate, err
}

func projectBuildGate(raw json.RawMessage, gate *BuildDependencyGate) (json.RawMessage, error) {
	// Preserve all stage keys, including projections from newer workers.
	stages := map[string]json.RawMessage{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &stages); err != nil {
			return nil, err
		}
	}
	encoded, err := json.Marshal(gate)
	if err != nil {
		return nil, err
	}
	if stages == nil {
		stages = map[string]json.RawMessage{}
	}
	stages["build_dependency_gate"] = encoded
	return json.Marshal(stages)
}

func (m *MemStore) buildDependencyEligibleLocked(build Build, now time.Time) bool {
	gate, err := buildGateFromStages(m.deployments[build.DeploymentID].StageState)
	return err == nil && (gate == nil || !gate.CheckAfter.After(now)) && !m.buildWaitsForProducerLocked(build, now)
}

func (m *MemStore) CheckBuildDependencies(_ context.Context, claim Build, now time.Time) (*BuildDependencyGate, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	build, ok := m.builds[claim.ID]
	if !ok || build.Status != BuildRunning || build.DeploymentID != claim.DeploymentID || !build.StartedAt.Equal(claim.StartedAt) {
		return nil, ErrConflict
	}
	candidate := m.deployments[claim.DeploymentID]
	gate, err := buildGateFromStages(candidate.StageState)
	if err != nil || gate == nil {
		return gate, err
	}
	if candidate.Status.IsTerminal() {
		return nil, ErrConflict
	}
	owner := m.apps[candidate.AppID]
	updated, err := evaluateBuildDependencies(*gate, now, func(pin DeploymentDependencyPin) (buildDependencyTarget, error) {
		target, ok := m.apps[pin.AppID]
		dep, found := m.deployments[pin.DeploymentID]
		if !ok || !found || !buildDependencyTargetAllowed(owner, target, candidate, dep, pin) {
			return buildDependencyTarget{}, nil
		}
		out := buildDependencyTarget{Deployment: dep, Latest: true}
		for _, other := range m.deployments {
			if other.AppID == pin.AppID && normalizedDeploymentScope(other.Scope) == normalizedDeploymentScope(candidate.Scope) && other.Revision > dep.Revision {
				out.Latest = false
			}
		}
		for _, b := range m.builds {
			if b.DeploymentID == dep.ID && b.Status == BuildSucceeded {
				out.Built = true
			}
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	candidate.StageState, err = projectBuildGate(candidate.StageState, &updated)
	if err != nil {
		return nil, err
	}
	m.putDeploymentLocked(candidate.ID, candidate)
	if updated.Status == "waiting" {
		build.Status = BuildQueued
		build.StartedAt = time.Time{}
		m.putBuildLocked(build.ID, build)
	}
	return &updated, nil
}

func buildDependencyTargetAllowed(owner, target App, candidate, dep Deployment, pin DeploymentDependencyPin) bool {
	// An image pin reads only the build, so the target may be a job or held
	// by an environment; an API pin needs it to serve.
	serves := pin.Kind == DependencyPinImage ||
		(target.WorkloadClass != WorkloadClassJob && target.Manifest.ExecutionMode != api.ExecutionModeJob && !dep.EnvironmentWorkloadHeld())
	return owner.ProjectID != "" && target.AccountID == owner.AccountID && target.ProjectID == owner.ProjectID && target.Status != AppDeleted && target.WorkloadName == pin.Service && target.ID != owner.ID && target.PreviewOfSlug == "" && owner.PreviewOfSlug == "" && serves && dep.AppID == target.ID && normalizedDeploymentScope(dep.Scope) == normalizedDeploymentScope(candidate.Scope)
}
