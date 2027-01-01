package sandboxes

import (
	"context"
	"errors"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/apid/resourcelabels"
	"github.com/onebox-faas/faas/pkg/labels"
	"github.com/onebox-faas/faas/pkg/state"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

const repairSession = "gregale-internal-repair-patch"

func RepairSession(s agentstore.Sandbox) bool { return s.Labels[repairSession] == "true" }

// sessionLabels checks labels a customer sets on a session, or on a
// checkpoint a session starts from. The repair label hides a session from
// its account (every read answers 404), so no customer request may set it:
// a fork or a checkpoint start that did would leave a running session
// nobody can list or close.
func sessionLabels(set map[string]string) *api.Problem {
	if _, reserved := set[repairSession]; reserved {
		return api.ErrValidation("the label is reserved for Gregale")
	}
	return resourcelabels.Problem(labels.Change{Set: set}.Validate())
}

func (h *Handler) RepairReady() bool {
	return h != nil && h.Repair && h.Store != nil && h.Tokens != nil && (h.UbuntuBase || h.UbuntuImage != "")
}

func (h *Handler) AdmitRepair(ctx context.Context, acct state.Account) (string, error) {
	if !h.RepairReady() {
		return "", errors.New("repair sandbox unavailable")
	}
	body := createBody{CreateSandboxRequest: api.CreateSandboxRequest{
		Preset: api.SandboxPresetUbuntu, LifetimeS: 360, IdleTimeoutS: 360,
		Network: &api.SandboxNetwork{Mode: api.SandboxNetworkRegistries},
	}, platform: true}
	if problem := h.platformImage(nil, acct, &body); problem != nil {
		return "", problem
	}
	admission, problem := h.admission(ctx, acct, body)
	if problem == nil && body.Image != "" {
		problem = h.image(ctx, acct, api.SandboxImageSource{Image: body.Image}, &admission)
	}
	if problem != nil {
		return "", problem
	}
	admission.Labels = map[string]string{repairSession: "true"}
	sb, err := h.Store.CreateSandbox(ctx, admission)
	return sb.ID, err
}

func (h *Handler) WaitRepair(ctx context.Context, acct state.Account, id string) (string, error) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		sb, err := h.Store.Sandbox(ctx, acct.ID, id)
		if err != nil {
			return "", err
		}
		if !RepairSession(sb) || agentstore.SandboxTerminal(sb.State) || sb.CloseRequestedAt != nil {
			return "", errors.New("repair sandbox exited")
		}
		if sb.State == agentstore.SandboxReady && sb.InstanceID != "" && sb.NodeID != "" {
			token := h.view(acct, sb, true).Token
			if token == "" {
				return "", errors.New("could not authorize the repair sandbox")
			}
			return token, nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-ticker.C:
		}
	}
}
