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
	Kind         string `json:"kind"`
	App          string `json:"app,omitempty"`
	OperationID  string `json:"operation_id,omitempty"`
	DeploymentID string `json:"deployment_id,omitempty"`
	ID           string `json:"id,omitempty"`
	Project      string `json:"project,omitempty"`
	Environment  string `json:"environment,omitempty"`
	// URL is the page where a person approves; an agent sends it to them.
	URL       string    `json:"url,omitempty"`
	Status    string    `json:"status"`
	Summary   string    `json:"summary"`
	UpdatedAt time.Time `json:"updated_at"`
	Next      Recovery  `json:"recovery"`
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
			// A connection limited to some apps sees their items and its
			// own approval requests, which name no app. A promotion moves
			// every workload of a project, so it stays hidden.
			if _, ok := m.opts.AllowedApps[item.App]; !ok && (item.App != "" || item.Kind != api.UnfinishedKindAgentApproval) {
				continue
			}
		}
		if len(items) == contextUnfinishedLimit {
			truncated = true
			break
		}
		items = append(items, unfinishedWork{
			Kind: item.Kind, App: item.App, OperationID: item.OperationID, DeploymentID: item.DeploymentID,
			ID: item.ID, Project: item.Project, Environment: item.Environment, URL: item.Next.URL,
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
	if next, ok := m.waitingRecovery(item); ok {
		return next
	}
	// A kind this server does not know yet: inspect, never act.
	return Recovery{Action: api.UnfinishedActionInspect}
}

// waitingRecovery maps the kinds of amendment 1. An agent never approves:
// approve means asking the person to open the item's url.
func (m *management) waitingRecovery(item api.UnfinishedItem) (Recovery, bool) {
	r := Recovery{Action: item.Next.Action}
	switch item.Kind {
	case api.UnfinishedKindReleaseApproval, api.UnfinishedKindScheduledRelease:
		if item.App == "" || item.DeploymentID == "" {
			return Recovery{}, false
		}
		return m.recoveryTool(r, "gregale_get_deployment", map[string]any{"app": item.App, "deployment_id": item.DeploymentID}), true
	case api.UnfinishedKindEnvironmentPromotion:
		if item.Project == "" || item.Environment == "" || item.ID == "" {
			return Recovery{}, false
		}
		return m.recoveryTool(r, "gregale_get_environment_promotion", map[string]any{"project": item.Project, "environment": item.Environment, "promotion_id": item.ID}), true
	case api.UnfinishedKindAgentApproval:
		return r, true
	}
	return Recovery{}, false
}
