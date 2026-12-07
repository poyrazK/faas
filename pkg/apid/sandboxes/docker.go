package sandboxes

import (
	"fmt"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

// validDocker admits docker: true (ADR-20261207161113 §1) where the operator
// turned it on (FAAS_SANDBOX_DOCKER). Gregale's agent and Ubuntu bases ship
// the engine; an image or template brings its own, which guest-init checks
// at start. A session left at its default RAM is raised to
// SandboxDockerRAMMBMin when the plan allows it; an explicit smaller ram_mb
// is refused. It runs after validPreset.
func (h *Handler) validDocker(plan api.Plan, shape api.SandboxEphemeralShape, a *agentstore.SandboxAdmission, in api.CreateSandboxRequest) *api.Problem {
	switch {
	case !in.Docker:
		return nil
	case !h.Docker:
		return api.ErrSandboxUnsupported("docker", "Docker in sandboxes is not on for this control plane yet")
	case a.Kind == api.SandboxKindPersistent:
		// ADR-20261207161113 rollout slice 3: Docker data on the volume.
		return api.ErrSandboxUnsupported("docker", "Docker runs in ephemeral sessions for now; persistent sessions get it later")
	case a.Preset == api.SandboxPresetDesktop || a.Preset == api.SandboxPresetCodeInterpreter:
		return api.ErrValidation(fmt.Sprintf("docker goes with an agent, ubuntu, image or template session; the %s image has no Docker Engine", a.Preset))
	}
	if a.RAMMB < api.SandboxDockerRAMMBMin {
		max := shape.RAMMBMax
		if in.RAMMB != 0 || max < api.SandboxDockerRAMMBMin {
			return api.ErrValidation(fmt.Sprintf("docker needs ram_mb of at least %d; got %d", api.SandboxDockerRAMMBMin, a.RAMMB))
		}
		a.RAMMB = api.SandboxDockerRAMMBMin
	}
	a.Docker = true
	return nil
}
