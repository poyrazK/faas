package mcpmanagement

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/onebox-faas/faas/pkg/api"
	"github.com/onebox-faas/faas/pkg/safetext"
)

// contextUnfinishedLimit caps the unfinished items gregale_context passes to
// the agent; the server returns at most api.UnfinishedLimit.
const contextUnfinishedLimit = 10

// unfinishedWork is one deploy flow left in progress, with the listed tool
// and arguments that continue it (ADR-20261219224215).
type unfinishedWork struct {
	Kind         string    `json:"kind"`
	App          string    `json:"app,omitempty"`
	OperationID  string    `json:"operation_id,omitempty"`
	DeploymentID string    `json:"deployment_id,omitempty"`
	Status       string    `json:"status"`
	Summary      string    `json:"summary"`
	UpdatedAt    time.Time `json:"updated_at"`
	Next         Recovery  `json:"recovery"`
}

// unfinished adds the caller's unfinished deploy work to compact context.
// A connection without read access, or an older server, gets no list; a
// failed read is reported without failing the context.
func (m *management) unfinished(ctx context.Context, out map[string]any) {
	if !m.hasCapability(api.ScopeAppsRead) && !m.hasCapability(api.ScopeAdmin) {
		return
	}
	work, err := m.client.ListUnfinished(ctx)
	if err != nil {
		var native *api.APIError
		if !errors.As(err, &native) || native.Problem.Status != http.StatusNotFound {
			out["unfinished_unavailable"] = true
		}
		return
	}
	items := []unfinishedWork{}
	truncated := work.Truncated
	for _, item := range work.Items {
		if m.opts.AllowedApps != nil {
			if _, ok := m.opts.AllowedApps[item.App]; !ok {
				continue
			}
		}
		if len(items) == contextUnfinishedLimit {
			truncated = true
			break
		}
		items = append(items, unfinishedWork{
			Kind: item.Kind, App: item.App, OperationID: item.OperationID, DeploymentID: item.DeploymentID,
			Status: m.clean(item.Status), UpdatedAt: item.UpdatedAt,
			Summary: safetext.Truncate(m.clean(item.Summary), maxDiagnosticBytes),
			Next:    m.unfinishedRecovery(item),
		})
	}
	out["unfinished"] = items
	if truncated {
		out["unfinished_truncated"] = true
	}
}

// unfinishedRecovery maps the server's action to a tool of this catalog.
// Approval-gated steps still go through their plan or continue tool, which
// shows the review before anything changes.
func (m *management) unfinishedRecovery(item api.UnfinishedItem) Recovery {
	r := Recovery{Action: item.Next.Action}
	switch {
	case item.Kind == api.UnfinishedKindFirstGitPreview && item.OperationID != "":
		// Never apply: the continue tool shows the review first, and the
		// owner approves with apply (and, for activation, its review token).
		args := map[string]any{"operation_id": item.OperationID}
		for flag, on := range item.Next.Arguments {
			if on && flag != "apply" {
				args[flag] = true
			}
		}
		return m.recoveryTool(r, continueFirstGitPreviewTool, args)
	case item.Kind == api.UnfinishedKindRelease && item.DeploymentID != "" && item.App != "":
		switch item.Next.Action {
		case api.UnfinishedActionWait:
			return m.recoveryTool(r, "gregale_wait_deployment", map[string]any{"app": item.App, "deployment_id": item.DeploymentID})
		case api.UnfinishedActionPromote:
			// gregale_plan_promotion reviews a 0% stage only; a split is
			// finished or rolled back from the deployment itself.
			if item.Status == "staged" {
				return m.recoveryTool(r, "gregale_plan_promotion", map[string]any{"app": item.App, "deployment_id": item.DeploymentID})
			}
			return m.recoveryTool(Recovery{Action: api.UnfinishedActionInspect}, "gregale_get_deployment", map[string]any{"app": item.App, "deployment_id": item.DeploymentID})
		default:
			return m.recoveryTool(r, "gregale_get_deployment", map[string]any{"app": item.App, "deployment_id": item.DeploymentID})
		}
	}
	// A kind this server does not know yet: inspect, never act.
	return Recovery{Action: api.UnfinishedActionInspect}
}
