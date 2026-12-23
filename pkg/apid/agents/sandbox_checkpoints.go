package agents

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/onebox-faas/faas/pkg/api"
	agentstore "github.com/onebox-faas/faas/pkg/state/agents"
)

type workspaceCheckpointStore interface {
	WorkspaceCheckpoints(context.Context, string, agentstore.SandboxTaskCall, string, string) ([]agentstore.WorkspaceCheckpoint, error)
}

// workspaceAction never needs the original VM to be alive. Both ways of
// starting from a checkpoint use normal exec session admission and quotas.
func (h *Handler) workspaceAction(ctx context.Context, grant CallbackToken, inv rapInvocation, caller *CallbackCaller,
	args sandboxArguments, call agentstore.SandboxTaskCall) *api.Problem {
	store, ok := h.BrowserSessions.(workspaceCheckpointStore)
	if !ok {
		return h.answerTool(ctx, grant, inv, toolSandbox+": workspace checkpoints are unavailable")
	}
	rows, err := store.WorkspaceCheckpoints(ctx, caller.Account.ID, call, args.CheckpointID, args.Before)
	if errors.Is(err, agentstore.ErrSnapshotUnavailable) || (err == nil && args.CheckpointID != "" && len(rows) == 0) {
		return h.answerTool(ctx, grant, inv, toolSandbox+": no such ready checkpoint in this thread. Try list_checkpoints")
	}
	if err != nil {
		return h.problem(caller.Account, "read workspace checkpoints", err)
	}
	if args.Action == "list_checkpoints" {
		page := map[string]any{"action": args.Action}
		if len(rows) > api.SandboxCheckpointPageSize {
			rows = rows[:api.SandboxCheckpointPageSize]
			page["next_before"] = rows[len(rows)-1].ID
		}
		page["checkpoints"] = rows
		text, err := json.Marshal(page)
		if err != nil {
			return h.problem(caller.Account, "encode workspace checkpoints", err)
		}
		return h.answerTool(ctx, grant, inv, string(text))
	}
	if args.Action == "fork" {
		boot := rows[0].Boot
		args.Preset, args.Image, args.Template = boot.Preset, boot.Image, boot.Template
		args.Network, args.RAMMB = boot.Network, boot.RAMMB
	}
	return h.openSandbox(ctx, grant, inv, caller, args, call)
}
